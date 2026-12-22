package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/http/httputil"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

//go:embed templates/gateway_status.html
var gatewayStatusPageTplContent string

var gatewayStatusPageTpl = template.Must(template.New("gateway_status").Parse(gatewayStatusPageTplContent))

const fnGatewayPrefix = basePath + "/fngateway"

var cookiePathRegex = regexp.MustCompile(`(?i)\bpath\s*=\s*/(;|$)`)
var rootHTMLAttribute = regexp.MustCompile(`(?i)\b(src|href)=(["'])/([^/])`)
var fingerprintedAsset = regexp.MustCompile(`^/assets/[^/]+-[A-Za-z0-9_-]{8}\.[A-Za-z0-9]+$`)

// Gateway JS differs from the upstream bundle. Version its URLs (including
// transitive imports) so clients with cached upstream URLs get the new code.
const gatewayJSRevision = "-fnos-frames-3"

var gatewayJSReference = regexp.MustCompile(`(["'\x60])((?:` + fnGatewayPrefix + `/assets/|/assets/|assets/|\./)[\w.-]+-[\w-]{8})(\.m?js)(["'\x60])`)
var gatewayJSPath = regexp.MustCompile(`^(/assets/[\w.-]+-[\w-]{8})` + gatewayJSRevision + `(\.m?js)$`)

func versionGatewayJS(body []byte) []byte {
	return gatewayJSReference.ReplaceAll(body, []byte("${1}${2}"+gatewayJSRevision+"${3}${4}"))
}

//go:embed templates/gateway_base.js
var gatewayBaseScript string

// InitFnGateway 注册飞牛网关直连代理路由
func InitFnGateway(base *gin.RouterGroup) {
	base.Any("/fngateway", handleFnGateway)
	base.Any("/fngateway/*action", handleFnGateway)
}

// handleFnGateway 飞牛网关核心反向代理处理器
func handleFnGateway(c *gin.Context) {
	// 规范化裸路径为带末尾斜杠的重定向路径
	if c.Request.URL.Path == fnGatewayPrefix {
		target := fnGatewayPrefix + "/"
		if c.Request.URL.RawQuery != "" {
			target += "?" + c.Request.URL.RawQuery
		}
		c.Redirect(http.StatusMovedPermanently, target)
		return
	}

	targetURL := webUITarget(GetConfig().GetServerPort())
	gzipOK := acceptsGzip(strings.Join(c.Request.Header.Values("Accept-Encoding"), ","))

	proxy := &httputil.ReverseProxy{
		Transport:  localTransport,
		BufferPool: proxyBuffers{},
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(targetURL)
			pr.SetXForwarded()

			// 剥除网关前缀
			pr.Out.URL.Path = strings.TrimPrefix(pr.Out.URL.Path, fnGatewayPrefix)
			if pr.Out.URL.RawPath != "" {
				pr.Out.URL.RawPath = strings.TrimPrefix(pr.Out.URL.RawPath, fnGatewayPrefix)
			}
			if path := gatewayJSPath.ReplaceAllString(pr.Out.URL.Path, "${1}${2}"); path != pr.Out.URL.Path {
				pr.Out.URL.Path, pr.Out.URL.RawPath = path, ""
			}

			// 改写回环请求头与安全上下文
			pr.Out.Host = targetURL.Host
			rewriteOpenChamberOrigin(pr)
			pr.Out.Header.Set("Sec-Fetch-Site", "same-origin")
			if mayRewriteGatewayBody(pr.Out) {
				pr.Out.Header.Set("Accept-Encoding", "identity")
				for _, header := range []string{"If-None-Match", "If-Modified-Since", "Range", "If-Range"} {
					pr.Out.Header.Del(header)
				}
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			// 改写 Cookie 作用域路径
			if cookies := resp.Header.Values("Set-Cookie"); len(cookies) > 0 {
				resp.Header.Del("Set-Cookie")
				for _, ck := range cookies {
					resp.Header.Add("Set-Cookie", rewriteGatewayCookie(ck))
				}
			}

			if done, err := adaptWebUIResponse(resp, fnGatewayPrefix); done || err != nil {
				return err
			}
			contentType := strings.ToLower(resp.Header.Get("Content-Type"))
			if resp.StatusCode == http.StatusOK && strings.Contains(contentType, "manifest+json") && resp.Body != nil && mayRewriteGatewayBody(resp.Request) {
				body, err := io.ReadAll(resp.Body)
				resp.Body.Close()
				if err != nil {
					return err
				}
				setGatewayBody(resp, rewriteGatewayManifest(body))
				resp.Header.Set("Cache-Control", "no-store")
				return nil
			}
			if resp.Request.Method == http.MethodGet && resp.StatusCode == http.StatusOK && resp.Body != nil && isGatewayAsset(resp.Request.URL.Path, contentType) {
				return rewriteGatewayAsset(resp, gzipOK)
			}
			if fingerprintedAsset.MatchString(resp.Request.URL.Path) && (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNotModified || resp.StatusCode == http.StatusPartialContent) {
				makeGatewayCachePrivate(resp)
			}

			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if isWebUINavigation(r) {
				writeFnGatewayStatusPage(w, r, state.Status(), err)
				return
			}
			writeProxyError(w, err, true)
		},
	}

	webUI := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if state.Status() == StatusStarting && isWebUINavigation(r) {
			writeFnGatewayStatusPage(w, r, StatusStarting, nil)
			return
		}
		proxy.ServeHTTP(w, r)
	})
	proxyWithAuth(webUI, fnGatewayPrefix).ServeHTTP(c.Writer, c.Request)
	c.Abort()
}

func isWebUINavigation(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	return r.Header.Get("Sec-Fetch-Mode") == "navigate" || strings.Contains(r.Header.Get("Accept"), "text/html")
}

// Restrict identity encoding and forced full responses to representations we edit.
func mayRewriteGatewayBody(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	p := r.URL.Path
	if isDevServerDiscovery(r) || p == "/sw.js" || strings.HasSuffix(p, ".webmanifest") {
		return true
	}
	if strings.HasPrefix(p, "/assets/") {
		return mayRewriteAssetPath(p)
	}
	return !strings.HasPrefix(p, "/api/") && (p == "/" || isWebUINavigation(r) || strings.HasSuffix(p, ".html"))
}

func isGatewayAsset(path, contentType string) bool {
	return path == "/sw.js" || (mayRewriteAssetPath(path) &&
		(strings.Contains(contentType, "javascript") || strings.Contains(contentType, "text/css")))
}

func mayRewriteAssetPath(path string) bool {
	return strings.HasPrefix(path, "/assets/") && (strings.HasSuffix(path, ".js") || strings.HasSuffix(path, ".mjs") || strings.HasSuffix(path, ".css"))
}

func makeGatewayCachePrivate(resp *http.Response) {
	if cc := resp.Header.Get("Cache-Control"); strings.HasPrefix(cc, "public,") {
		resp.Header.Set("Cache-Control", "private,"+strings.TrimPrefix(cc, "public,"))
	}
}

func acceptsGzip(encoding string) bool {
	for _, value := range strings.Split(encoding, ",") {
		name, weight, _ := strings.Cut(value, ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		if strings.TrimSpace(weight) == "" {
			return true
		}
		key, q, _ := strings.Cut(strings.TrimSpace(weight), "=")
		n, err := strconv.ParseFloat(strings.TrimSpace(q), 64)
		return strings.EqualFold(strings.TrimSpace(key), "q") && err == nil && n > 0 && n <= 1
	}
	return false
}

// Cache only the expensive transformation, never the upstream HTTP response.
// A runtime switch, including same-name replacements, always sees current bytes.
var assetCache = struct {
	sync.Mutex
	compressed map[[sha256.Size]byte][]byte
	size       int
}{compressed: make(map[[sha256.Size]byte][]byte)}

const maxAssetCache = 16 << 20

var gzipWriters = sync.Pool{New: func() any { return gzip.NewWriter(io.Discard) }}

// Preserve the same four JS and CSS contexts without copying the entire file
// once per quoting style. Non-matching bundles keep their original buffer.
func prefixAssetPaths(body []byte) []byte {
	marker := []byte("/assets/")
	var out []byte
	last := 0
	for offset := 0; ; {
		i := bytes.Index(body[offset:], marker)
		if i < 0 {
			break
		}
		i += offset
		offset = i + len(marker) - 1
		if i == 0 || !(body[i-1] == '"' || body[i-1] == '\'' || body[i-1] == '`' || bytes.HasSuffix(body[:i], []byte("url("))) {
			continue
		}
		if out == nil {
			out = make([]byte, 0, len(body)+len(fnGatewayPrefix)*bytes.Count(body[i:], marker))
		}
		out = append(out, body[last:i]...)
		out = append(out, fnGatewayPrefix...)
		last = i
	}
	if out == nil {
		return body
	}
	return append(out, body[last:]...)
}

func rewriteGatewayAsset(resp *http.Response, gzipOK bool) error {
	defer resp.Body.Close()
	var source bytes.Buffer
	if resp.ContentLength > 0 && resp.ContentLength <= maxAssetCache {
		source.Grow(int(resp.ContentLength) + bytes.MinRead)
	}
	if _, err := source.ReadFrom(resp.Body); err != nil {
		return err
	}
	body := source.Bytes()
	path := resp.Request.URL.Path
	body = useHostForGuestFrames(path, body)
	cc := strings.ToLower(strings.Join(resp.Header.Values("Cache-Control"), ","))
	fingerprinted := fingerprintedAsset.MatchString(path)
	immutable := fingerprinted && strings.Contains(cc, "immutable") &&
		!strings.Contains(cc, "no-store") && !strings.Contains(cc, "no-cache") && !strings.Contains(cc, "private") &&
		len(resp.Header.Values("Set-Cookie")) == 0
	resp.Header.Add("Vary", "Accept-Encoding")
	if immutable {
		resp.Header.Set("Cache-Control", "private, max-age=86400")
	} else if fingerprinted {
		makeGatewayCachePrivate(resp)
	}
	cacheable := immutable && gzipOK && len(body) >= 1024
	var key [sha256.Size]byte
	if cacheable {
		key = sha256.Sum256(body)
		assetCache.Lock()
		cached := assetCache.compressed[key]
		assetCache.Unlock()
		if cached != nil {
			setGatewayBody(resp, cached)
			resp.Header.Set("Content-Encoding", "gzip")
			return nil
		}
	}
	body = prefixAssetPaths(body)
	if path == "/sw.js" {
		body = append([]byte(gatewayWorkerScript+"\n"), body...)
	}
	if strings.HasSuffix(path, ".js") || strings.HasSuffix(path, ".mjs") {
		body = versionGatewayJS(body)
	}
	if gzipOK && len(body) >= 1024 {
		var compressed bytes.Buffer
		writer := gzipWriters.Get().(*gzip.Writer)
		writer.Reset(&compressed)
		if _, err := writer.Write(body); err != nil {
			return err
		}
		if err := writer.Close(); err != nil {
			return err
		}
		writer.Reset(io.Discard)
		gzipWriters.Put(writer)
		body = compressed.Bytes()
		resp.Header.Set("Content-Encoding", "gzip")
		if cacheable && cap(body) <= maxAssetCache {
			assetCache.Lock()
			if assetCache.size+cap(body) > maxAssetCache || len(assetCache.compressed) >= 512 {
				clear(assetCache.compressed)
				assetCache.size = 0
			}
			assetCache.size += cap(body) - cap(assetCache.compressed[key])
			assetCache.compressed[key] = body
			assetCache.Unlock()
		}
	}
	setGatewayBody(resp, body)
	return nil
}

//go:embed templates/gateway_worker.js
var gatewayWorkerScript string

// rewriteGatewayLocation 重写重定向地址
func rewriteGatewayLocation(loc string) string {
	loc = stripLoopbackHost(loc)
	if !strings.HasPrefix(loc, "/") || strings.HasPrefix(loc, "//") {
		return loc
	}
	if loc == fnGatewayPrefix || strings.HasPrefix(loc, fnGatewayPrefix+"/") {
		return loc
	}
	return fnGatewayPrefix + loc
}

// rewriteGatewayCookie 重写 Cookie 作用域路径
func rewriteGatewayCookie(ck string) string {
	return cookiePathRegex.ReplaceAllString(ck, "Path="+fnGatewayPrefix+"/$1")
}

// 官方页面将桌面和移动版共用的大模块列在原生客户端的预加载清单中。
// 只提前加载清单里已有的带指纹路径，不执行模块，也不猜测其他版本的文件名。
var sharedModules = regexp.MustCompile(`"(/assets/(?:penDragRelay|runtimeEndpointReset|useProjectsStore)-[A-Za-z0-9_-]{8}\.js)"`)

// OpenChamber already fetches and embeds extension files in a sandbox when
// using its relay or inline frames. Use that path here too: fnOS authenticates
// the host page's requests but rejects requests originating in the opaque
// iframe. Find the branch next to its error text instead of matching minified
// local names or chunk filenames, which upstream renames across releases.
var guestFrameLoader = regexp.MustCompile(`if\(([A-Za-z_$][\w$]*)\)\{const ([A-Za-z_$][\w$]*)=async ([A-Za-z_$][\w$]*)=>`)
var guestFrameInlineGuard = regexp.MustCompile(`if\(([A-Za-z_$][\w$]*)\)return ([A-Za-z_$][\w$]*)\(\);`)

func useHostForGuestFrames(_ string, body []byte) []byte {
	if !bytes.Contains(body, []byte("Extension frame owner changed")) {
		return body
	}
	anchorText := []byte("Extension frame owner changed")
	for offset := 0; ; {
		rel := bytes.Index(body[offset:], anchorText)
		if rel < 0 {
			return body
		}
		anchor := offset + rel
		offset = anchor + 1
		before := anchor - 2000
		if before < 0 {
			before = 0
		}
		end := anchor + 5000
		if end > len(body) {
			end = len(body)
		}
		if !bytes.Contains(body[before:end], []byte("frame-grant")) {
			continue
		}
		window := body[anchor:end]
		if loc := guestFrameLoader.FindSubmatchIndex(window); loc != nil && bytes.Count(window, window[loc[0]:loc[1]]) == 1 {
			loader := fmt.Sprintf(`if(%s||location.pathname.startsWith(%q)){const %s=async %s=>`,
				window[loc[2]:loc[3]], fnGatewayPrefix+"/", window[loc[4]:loc[5]], window[loc[6]:loc[7]])
			start, stop := anchor+loc[0], anchor+loc[1]
			out := make([]byte, 0, len(body)+len(loader)-(stop-start))
			out = append(out, body[:start]...)
			out = append(out, loader...)
			return append(out, body[stop:]...)
		}
		if loc := guestFrameInlineGuard.FindSubmatchIndex(window); loc != nil && bytes.Count(window, window[loc[0]:loc[1]]) == 1 {
			loader := fmt.Sprintf(`if(%s||location.pathname.startsWith(%q))return %s();`,
				window[loc[2]:loc[3]], fnGatewayPrefix+"/", window[loc[4]:loc[5]])
			start, stop := anchor+loc[0], anchor+loc[1]
			out := make([]byte, 0, len(body)+len(loader)-(stop-start))
			out = append(out, body[:start]...)
			out = append(out, loader...)
			return append(out, body[stop:]...)
		}
	}
}

func rewriteFnGatewayHtml(body []byte) []byte {
	head := `<base href="` + fnGatewayPrefix + `/"><script>` + gatewayBaseScript + `</script>`
	if _, list, found := bytes.Cut(body, []byte(`if(["openchamber-ui:"].indexOf(location.protocol)!==-1){[`)); found {
		if list, _, ok := bytes.Cut(list, []byte(`].forEach(`)); ok {
			for _, match := range sharedModules.FindAllSubmatch(list, 3) {
				head += `<link rel="modulepreload" crossorigin href="` + fnGatewayPrefix + string(match[1]) + `">`
			}
		}
	}
	modified := rootHTMLAttribute.ReplaceAll(body, []byte("${1}=${2}"+fnGatewayPrefix+"/${3}"))
	modified = bytes.ReplaceAll(modified, []byte("const baseUrl = location.origin;"), []byte("const baseUrl = location.origin + "+strconv.Quote(fnGatewayPrefix)+";"))
	return versionGatewayJS(injectHtmlHead(modified, []byte(head)))
}

func setGatewayBody(resp *http.Response, body []byte) {
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
	for _, field := range []string{"Accept-Ranges", "ETag", "Last-Modified"} {
		resp.Header.Del(field)
	}
}

func rewriteGatewayManifest(body []byte) []byte {
	var manifest map[string]any
	if json.Unmarshal(body, &manifest) != nil {
		return body
	}
	for _, key := range []string{"id", "start_url", "scope"} {
		if value, ok := manifest[key].(string); ok {
			manifest[key] = rewriteGatewayLocation(value)
		}
	}
	for _, key := range []string{"icons", "shortcuts"} {
		if entries, ok := manifest[key].([]any); ok {
			rewriteGatewayManifestEntries(entries)
		}
	}
	result, err := json.Marshal(manifest)
	if err != nil {
		return body
	}
	return result
}

func rewriteGatewayManifestEntries(entries []any) {
	for _, entry := range entries {
		item, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		for _, field := range []string{"src", "url"} {
			if value, ok := item[field].(string); ok {
				item[field] = rewriteGatewayLocation(value)
			}
		}
		if icons, ok := item["icons"].([]any); ok {
			rewriteGatewayManifestEntries(icons)
		}
	}
}

// injectHtmlHead 将补丁脚本注入 HTML 的 head 头部
func injectHtmlHead(body, script []byte) []byte {
	lower := bytes.ToLower(body)
	idx := bytes.Index(lower, []byte("<head"))
	pos := 0
	if idx >= 0 {
		if end := bytes.IndexByte(lower[idx:], '>'); end >= 0 {
			pos = idx + end + 1
		}
	}
	result := make([]byte, 0, len(body)+len(script))
	result = append(result, body[:pos]...)
	result = append(result, script...)
	return append(result, body[pos:]...)
}

func writeFnGatewayStatusPage(w http.ResponseWriter, r *http.Request, currentStatus string, err error) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")

	data := struct {
		Title, Desc, BadgeClass, BadgeText, Details string
		IsStarting                                  bool
	}{BadgeClass: "badge-starting", IsStarting: true}
	switch currentStatus {
	case StatusStarting:
		data.Title, data.Desc, data.BadgeText = "服务启动中", "正在准备运行环境与初始化依赖", "启动中"
	case StatusBuilding:
		data.Title, data.Desc, data.BadgeText = "服务部署中", "正在部署与启动核心运行环境", "部署中"
	case StatusSnapshotting:
		data.Title, data.Desc, data.BadgeText = "快照维护中", "正在执行快照备份或还原操作", "快照中"
	case StatusStopped:
		data.Title, data.Desc = "服务未运行", "OpenChamber 服务当前处于停止状态"
		data.BadgeClass, data.BadgeText, data.IsStarting = "badge-stopped", "已停止", false
	default:
		data.Title, data.Desc = "无法连接到后端服务", "后端服务暂未响应"
		data.BadgeClass, data.BadgeText, data.IsStarting = "badge-err", "异常", false
	}
	if data.IsStarting {
		w.Header().Set("X-OpenChamber-Wait", "1")
		w.WriteHeader(http.StatusServiceUnavailable)
	} else {
		w.WriteHeader(http.StatusBadGateway)
	}
	if r != nil && r.Method == http.MethodHead {
		return
	}

	if err != nil && !data.IsStarting {
		if r != nil {
			data.Details = fmt.Sprintf("请求路径: %s %s\n发生时间: %s\n", r.Method, r.URL.Path, time.Now().Format(time.DateTime))
		}
		data.Details += err.Error()
	}

	if err := gatewayStatusPageTpl.Execute(w, data); err != nil {
		LogWarning("[网关] 输出状态页面失败: %s", err)
	}
}
