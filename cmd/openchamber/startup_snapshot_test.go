package main

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestGatewayWaitsForReadiness(t *testing.T) {
	const splash = `<div id="initial-loading"></div><script>
// Fallback: hide loading screen after 10 seconds if React fails to load.
setTimeout(function() { document.getElementById('initial-loading')?.remove() }, 10000);
</script>`
	const csp = "frame-ancestors 'self'"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", csp)
		fmt.Fprint(w, `<html><head></head><body>`+splash+`</body></html>`)
	}))
	defer upstream.Close()
	useTestUpstream(t, upstream)
	oldState := state
	state = &ServiceState{status: StatusStarting}
	t.Cleanup(func() { state = oldState })
	router := gin.New()
	InitFnGateway(router.Group(basePath))
	request := func(method string) *httptest.ResponseRecorder {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		req := httptest.NewRequestWithContext(ctx, method, fnGatewayPrefix+"/", nil)
		req.Header.Set("Accept", "text/html")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		return res
	}
	page := request(http.MethodGet)
	if page.Code != http.StatusServiceUnavailable || !strings.Contains(page.Body.String(), "服务启动中") {
		t.Fatalf("expected startup page, got HTTP %d", page.Code)
	}
	probe := request(http.MethodHead)
	if probe.Code != http.StatusServiceUnavailable || probe.Header().Get("X-OpenChamber-Wait") != "1" || probe.Body.Len() != 0 {
		t.Fatalf("unexpected startup probe: %d, %v, %q", probe.Code, probe.Header(), probe.Body)
	}
	state.SetStatus(StatusRunning, "")
	probe = request(http.MethodHead)
	if probe.Code != http.StatusOK || probe.Header().Get("X-OpenChamber-Wait") != "" {
		t.Fatalf("probe not released after readiness: %d, %v", probe.Code, probe.Header())
	}
	page = request(http.MethodGet)
	if body := page.Body.String(); page.Code != http.StatusOK || !strings.Contains(body, splash) ||
		page.Header().Get("Content-Security-Policy") != csp || strings.Contains(body, "webui-startup.js") {
		t.Fatalf("gateway changed the upstream splash or CSP: %d, %v", page.Code, page.Header())
	}
}

func TestGatewayThemeBootstrapPrecedesUpstreamDetection(t *testing.T) {
	upstream := []byte(`<html><head><script>window.matchMedia('(prefers-color-scheme: dark)').matches</script></head><body></body></html>`)
	rewritten := string(rewriteFnGatewayHtml(upstream))
	bootstrapIndex := strings.Index(rewritten, string(gatewayBaseScript))
	detectionIndex := strings.Index(rewritten, "window.matchMedia('(prefers-color-scheme: dark)')")
	if bootstrapIndex < 0 || detectionIndex < 0 || bootstrapIndex > detectionIndex {
		t.Fatalf("theme bootstrap must run before upstream detection: bootstrap=%d detection=%d", bootstrapIndex, detectionIndex)
	}
}

func TestGatewayHintsOnlySharedModules(t *testing.T) {
	const list = `if(["openchamber-ui:"].indexOf(location.protocol)!==-1){["/assets/main-abcd1234.js","/assets/penDragRelay-abc_1234.js","/assets/useProjectsStore-latest.js"].forEach(load)}`
	page := string(rewriteFnGatewayHtml([]byte(`<head><script>` + list + `</script></head>`)))
	hint := `<link rel="modulepreload" crossorigin href="` + fnGatewayPrefix + `/assets/penDragRelay-abc_1234` + gatewayJSRevision + `.js">`
	if strings.Count(page, `rel="modulepreload"`) != 1 || !strings.Contains(page, hint) || !strings.Contains(page, string(versionGatewayJS([]byte(list)))) {
		t.Fatal("gateway should preload only fingerprinted shared modules and version their references")
	}
}

func TestGatewayGuestFrameLoader(t *testing.T) {
	const entry = "main-abcd1234"
	const guest = "penDragRelay-abcdefgh"
	const loader = `const grant="/api/guests/x/frame-grant";throw new Error("Extension frame owner changed");const o=De(),i=z2();if(i){const u=async p=>p;await u(n)}const a=await LXe(t,n);`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprintf(w, `<head><script type="module" src="/assets/%s.js"></script></head>`, entry)
		case "/assets/" + entry + ".js":
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprintf(w, `import "./%s.js";`, guest)
		case "/assets/" + guest + ".js":
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprint(w, loader)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	useTestUpstream(t, upstream)
	router := gin.New()
	InitFnGateway(router.Group(basePath))
	get := func(path string) string {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		res := httptest.NewRecorder()
		router.ServeHTTP(res, httptest.NewRequestWithContext(ctx, http.MethodGet, fnGatewayPrefix+path, nil))
		if res.Code != http.StatusOK {
			t.Fatalf("%s returned HTTP %d", path, res.Code)
		}
		return res.Body.String()
	}
	entryPath := "/assets/" + entry + gatewayJSRevision + ".js"
	guestFile := guest + gatewayJSRevision + ".js"
	if !strings.Contains(get("/"), `src="`+fnGatewayPrefix+entryPath+`"`) {
		t.Fatal("the entry document must bypass the old module cache")
	}
	if got := get(entryPath); got != `import "./`+guestFile+`";` {
		t.Fatalf("the entry module must import the versioned extension loader: %s", got)
	}
	if got := get("/assets/" + guestFile); !strings.Contains(got, `location.pathname.startsWith("`+fnGatewayPrefix+`/")`) {
		t.Fatalf("the extension loader must use the host page for fnOS requests: %s", got)
	}
	if got := string(useHostForGuestFrames("/assets/"+guest+".js", []byte("/* a different upstream version */"))); got != "/* a different upstream version */" {
		t.Fatalf("the compatibility patch must leave unrecognized code alone: %s", got)
	}
	for name, loader := range map[string]string{
		"2.10":   `const src="/api/guests/x/frame-grant";throw new Error("Extension frame owner changed");const o=De(),i=z2();if(i){const u=async p=>p;await u(n)}const a=await LXe(t,n);`,
		"2.11":   `const src="/api/guests/x/frame-grant";throw new Error("Extension frame owner changed");const o=_e(),i=M0();if(i){const u=async p=>p;await u(n)}const a=await Net(t,n);`,
		"2.11.1": `const grant="/api/guests/x/frame-grant";throw new Error("Extension frame owner changed");const n=w(),a=I1(),s=async()=>{return{kind:"document",html:await load()}};if(a)return s();const i=await U4(e,r);if(i&&"inline"in i)return s();if(i)return{kind:"url",url:"/api/guest-files/"+i.grant};`,
		"future": `throw new Error("Extension frame owner changed");fetch("/frame-grant");let flag=relay();if(flag){const load=async signal=>loadDoc(signal)}`,
	} {
		patched := string(useHostForGuestFrames("/assets/open-extension-from-link-abcdefgh.js", []byte(loader)))
		want := `location.pathname.startsWith("` + fnGatewayPrefix + `/")`
		if !strings.Contains(patched, want) || strings.Contains(patched, "{if(i){const u=") {
			t.Fatalf("%s loader was not patched: %s", name, patched)
		}
		if name == "2.11.1" && !strings.Contains(patched, `if(a||location.pathname.startsWith("`+fnGatewayPrefix+`/"))return s();`) {
			t.Fatalf("2.11.1 inline guard was not patched: %s", patched)
		}
	}
}

func TestGatewayAssetDelivery(t *testing.T) {
	const script = `/assets/main-abcd1234.js`
	const unmodified = `/assets/font-abcd1234.woff2`
	const raw = "\"/assets/a\" '/assets/b' `/assets/c` url(/assets/d) https://cdn/assets/e\n"
	var revision atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		w.Header().Set("ETag", `"original"`)
		switch r.URL.Path {
		case script:
			if r.Header.Get("Accept-Encoding") != "identity" || r.Header.Get("If-None-Match") != "" || r.Header.Get("Range") != "" {
				t.Errorf("rewritten asset must be fetched in full: %v", r.Header)
			}
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprint(w, strings.Repeat(raw, 100), revision.Load())
		case unmodified:
			if r.Header.Get("Accept-Encoding") != "br, gzip" || r.Header.Get("If-None-Match") != `"original"` {
				t.Errorf("unmodified asset lost request headers: %v", r.Header)
			}
			w.WriteHeader(http.StatusNotModified)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	useTestUpstream(t, upstream)
	router := gin.New()
	InitFnGateway(router.Group(basePath))
	request := func(path, encoding string) *httptest.ResponseRecorder {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, fnGatewayPrefix+path, nil)
		req.Header.Set("Accept-Encoding", encoding)
		req.Header.Set("If-None-Match", `"original"`)
		if path == script {
			req.Header.Set("Range", "bytes=0-15")
		}
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		return res
	}
	want := strings.Repeat(strings.Replace(raw, "/assets/", fnGatewayPrefix+"/assets/", 4), 100)
	for _, tt := range []struct {
		encoding string
		gzip     bool
		revision int32
	}{{"br, gzip", true, 1}, {"GZip; q=0.8", true, 1}, {"gzip", true, 2}, {"br, gzip;q=0", false, 2}, {"identity", false, 2}} {
		revision.Store(tt.revision)
		res := request(script, tt.encoding)
		if res.Code != http.StatusOK || (res.Header().Get("Content-Encoding") == "gzip") != tt.gzip ||
			res.Header().Get("Vary") != "Accept-Encoding" || res.Header().Get("ETag") != "" ||
			!strings.Contains(res.Header().Get("Cache-Control"), "private, max-age=") {
			t.Fatalf("encoding %q: unexpected response %d %v", tt.encoding, res.Code, res.Header())
		}
		body := res.Body.String()
		if tt.gzip {
			reader, err := gzip.NewReader(res.Body)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(reader)
			reader.Close()
			if err != nil {
				t.Fatal(err)
			}
			body = string(data)
		}
		if body != fmt.Sprint(want, tt.revision) {
			t.Fatal("rewritten asset is incomplete or has the wrong prefix")
		}
	}
	res := request(unmodified, "br, gzip")
	if res.Code != http.StatusNotModified || res.Header().Get("ETag") != `"original"` ||
		res.Header().Get("Cache-Control") != "private, max-age=31536000, immutable" {
		t.Fatalf("unexpected unchanged asset response %d %v", res.Code, res.Header())
	}
}

func TestSnapshotCancellationRemainsVisibleUntilTaskFinishes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	snapshotProgressMu.Lock()
	previous, previousCancel := snapshotProgress, snapshotCancel
	snapshotCancel = cancel
	snapshotProgressMu.Unlock()
	t.Cleanup(func() {
		snapshotProgressMu.Lock()
		snapshotProgress, snapshotCancel = previous, previousCancel
		snapshotProgressMu.Unlock()
	})
	setSnapshotProgress(SnapshotProgress{Active: true, CanCancel: true, Action: "create", Stage: "正在打包持久化数据"})
	if err := CancelSnapshotCreation(); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != context.Canceled || CancelSnapshotCreation() == nil {
		t.Fatal("expected one cancellation")
	}
	setSnapshotProgress(SnapshotProgress{Active: true, CanCancel: true, Action: "create", Stage: "正在校验归档"})
	if got := GetCurrentSnapshotProgress(); !got.Active || got.CanCancel || got.Stage != "正在取消快照创建" {
		t.Fatalf("late stage overwrote cancellation: %+v", got)
	}
	finishSnapshotTask("create", ctx.Err())
	if got := GetCurrentSnapshotProgress(); got.Active || got.CanCancel || got.Error != "" || got.Stage != "快照创建已取消" {
		t.Fatalf("unexpected result: %+v", got)
	}
}

func TestSnapshotArchiveRoundTrip(t *testing.T) {
	previousData, previousSnapshots, previousRuntime := globalPkgVar, globalSnapshotsDir, runtimeDir
	previousProgress := GetCurrentSnapshotProgress()
	globalPkgVar = t.TempDir()
	globalSnapshotsDir = filepath.Join(globalPkgVar, "snapshots")
	runtimeDir = filepath.Join(globalPkgVar, "runtime")
	t.Cleanup(func() {
		globalPkgVar, globalSnapshotsDir, runtimeDir = previousData, previousSnapshots, previousRuntime
		setSnapshotProgress(previousProgress)
	})
	files := map[string]string{
		"config.json":                       `{"server_port":3000}`,
		"data/opencode/opencode.db":         "session data",
		"openchamber-data/cache/ignored.js": "cache data",
		"projects/example/main.go":          "project source",
	}
	for name, content := range files {
		target := filepath.Join(globalPkgVar, name)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	if err := createSnapshot(ctx, CreateSnapshotParams{Name: "round-trip", CompressionLevel: 1}); err != nil {
		t.Fatal(err)
	}
	summary, err := ListSnapshots()
	if err != nil || len(summary.Items) != 1 {
		t.Fatalf("expected one completed snapshot, got %+v: %v", summary.Items, err)
	}
	meta := summary.Items[0]
	archive := filepath.Join(globalSnapshotsDir, meta.ID, "data.tar.gz")
	if data, err := os.ReadFile(archive); err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != meta.ArchiveSHA256 {
		t.Fatalf("archive digest mismatch: %v", err)
	}
	stage := t.TempDir()
	if err := extractSnapshot(meta, stage); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"config.json", "data/opencode/opencode.db"} {
		if got, err := os.ReadFile(filepath.Join(stage, name)); err != nil || string(got) != files[name] {
			t.Fatalf("unexpected contents for %s: %q, %v", name, got, err)
		}
	}
	for _, name := range []string{"openchamber-data/cache/ignored.js", "projects/example/main.go"} {
		if _, err := os.Stat(filepath.Join(stage, name)); !os.IsNotExist(err) {
			t.Fatalf("unexpected archive entry %s: %v", name, err)
		}
	}
	t.Run("mismatched digest", func(t *testing.T) {
		modified := meta
		modified.ArchiveSHA256 = strings.Repeat("0", len(meta.ArchiveSHA256))
		if err := extractSnapshot(modified, t.TempDir()); err == nil || !strings.Contains(err.Error(), "完整性校验失败") {
			t.Fatalf("extractSnapshot error = %v, want digest mismatch", err)
		}
	})
	t.Run("mismatched size", func(t *testing.T) {
		modified := meta
		modified.SizeBytes++
		if err := extractSnapshot(modified, t.TempDir()); err == nil || !strings.Contains(err.Error(), "大小与元数据不一致") {
			t.Fatalf("extractSnapshot error = %v, want size mismatch", err)
		}
	})
	t.Run("reject linked archive", func(t *testing.T) {
		relocated := filepath.Join(t.TempDir(), "data.tar.gz")
		if err := os.Rename(archive, relocated); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(relocated, archive); err != nil {
			t.Fatal(err)
		}
		if err := extractSnapshot(meta, t.TempDir()); err == nil {
			t.Fatal("extractSnapshot accepted a symbolic link")
		}
	})
}
