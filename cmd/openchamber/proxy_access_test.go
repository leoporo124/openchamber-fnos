package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

func TestProxyAuthCountsConcurrentFailures(t *testing.T) {
	const client = "test-concurrent-client"
	t.Cleanup(func() {
		authLockMu.Lock()
		delete(clientAuthRecord, client)
		authLockMu.Unlock()
	})
	const requests = 24
	release := make(chan struct{})
	var wg sync.WaitGroup
	attempts := make(chan int, requests)
	for range requests {
		wg.Go(func() {
			<-release
			accepted, locked, _, remaining := authenticateProxy(client, "wrong", "right")
			if accepted || locked != (remaining == 0) {
				t.Errorf("inconsistent login result: accepted=%t, locked=%t, remaining=%d", accepted, locked, remaining)
			}
			attempts <- remaining
		})
	}
	close(release)
	wg.Wait()
	close(attempts)
	counts := make(map[int]int)
	for remaining := range attempts {
		counts[remaining]++
	}
	if counts[2] != 1 || counts[1] != 1 || counts[0] != requests-2 {
		t.Fatalf("unexpected attempt counts: %v", counts)
	}
	if accepted, locked, _, _ := authenticateProxy(client, "right", "right"); accepted || !locked {
		t.Fatal("an active lockout must reject even the correct password")
	}
}

func TestProxyLoginFormWithJSONResponse(t *testing.T) {
	previous := GetConfig()
	configMu.Lock()
	globalConfig.AccessPassword = "test-form-password"
	configMu.Unlock()
	defer func() {
		configMu.Lock()
		globalConfig = previous
		configMu.Unlock()
	}()
	handler := proxyWithAuth(http.NotFoundHandler(), "")
	form := url.Values{"password": {"test-form-password"}}
	req := httptest.NewRequest(http.MethodPost, authLoginPath, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Header().Get("Set-Cookie") == "" || !strings.Contains(w.Body.String(), `"code":0`) {
		t.Fatalf("unexpected form login response: %d, %v, %s", w.Code, w.Header(), w.Body)
	}
}

func TestProxyListenAddress(t *testing.T) {
	for _, tt := range []struct {
		name string
		cfg  Config
		want string
	}{
		{"default", Config{}, "127.0.0.1:3001"},
		{"upgraded passwordless port mode", Config{ProxyPort: 4900, AccessMode: "port"}, "127.0.0.1:4900"},
		{"whitespace only password", Config{AccessPassword: "  "}, "127.0.0.1:3001"},
		{"password protected", Config{ProxyPort: 4900, AccessPassword: "test-password"}, "0.0.0.0:4900"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.cfg.proxyListenAddress(); got != tt.want {
				t.Fatalf("listen address = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestProxyWithAuthIndependentPortAndGateway(t *testing.T) {
	previous := GetConfig()
	t.Cleanup(func() {
		configMu.Lock()
		globalConfig = previous
		configMu.Unlock()
	})
	const password = "test-password"
	for _, tt := range []struct {
		name, prefix, peer, password string
		withCookie                   bool
		want                         int
	}{
		{"anonymous remote TCP", "", "192.168.1.8:1234", "", false, http.StatusForbidden},
		{"NAS reverse proxy", "", "127.0.0.1:1234", "", false, http.StatusNoContent},
		{"passwordless gateway after gateway auth", fnGatewayPrefix, "@", "", false, http.StatusNoContent},
		{"remote TCP requires login", "", "192.168.1.8:1234", password, false, http.StatusUnauthorized},
		{"remote TCP with session", "", "192.168.1.8:1234", password, true, http.StatusNoContent},
		{"gateway with additional password requires login", fnGatewayPrefix, "@", password, false, http.StatusUnauthorized},
	} {
		t.Run(tt.name, func(t *testing.T) {
			configMu.Lock()
			globalConfig.AccessPassword = tt.password
			configMu.Unlock()
			req := httptest.NewRequest(http.MethodGet, tt.prefix+"/api/dev-servers", nil)
			req.RemoteAddr = tt.peer
			req.Header.Set("X-Forwarded-For", "127.0.0.1")
			if tt.withCookie {
				req.AddCookie(&http.Cookie{Name: authCookieName, Value: getAuthToken(tt.password)})
			}
			res := httptest.NewRecorder()
			proxyWithAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}), tt.prefix).ServeHTTP(res, req)
			if res.Code != tt.want {
				t.Fatalf("status = %d, want %d: %s", res.Code, tt.want, res.Body)
			}
		})
	}
}

func TestSessionWriteOriginThroughProxies(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/session" {
			t.Errorf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
		}
		// Match OpenChamber 2.10.2's authority check for browser writes.
		authority := strings.ToLower(r.Header.Get("X-Forwarded-Host"))
		origin := r.Header.Get("Origin")
		if origin != "http://"+authority && origin != "https://"+authority {
			http.Error(w, "Cross-origin request denied", http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(upstream.Close)
	cfg := useTestUpstream(t, upstream)
	gateway := gin.New()
	InitRoutes(gateway)
	independent := independentProxyHandler(cfg)

	for _, tc := range []struct {
		name, host, origin string
		viaGateway         bool
		want               int
	}{
		{"fnOS gateway", "localhost", "https://nas.example.test:5667", true, http.StatusCreated},
		{"fnOS gateway foreign origin", "localhost", "https://other.example.test", true, http.StatusForbidden},
		{"independent port", "NAS.example.test:3001", "http://nas.example.test:3001", false, http.StatusCreated},
		{"independent port foreign origin", "nas.example.test:3001", "https://other.example.test", false, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := independent
			path := "/api/session"
			if tc.viaGateway {
				handler = gateway
				path = fnGatewayPrefix + path
			}
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, nil)
			req.Host = tc.host
			req.RemoteAddr = "127.0.0.1:1234"
			req.Header.Set("Origin", tc.origin)
			if tc.viaGateway {
				req = req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey, &net.UnixAddr{Net: "unix"}))
				req.Header.Set("X-Trim-Isadmin", "true")
				req.Header.Set("X-Trim-Userid", "1000")
				req.Header.Set("X-Forwarded-Host", "nas.example.test")
			}
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", res.Code, tc.want, res.Body)
			}
		})
	}
}

func TestWebSocketOriginThroughProxies(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool {
		// Match the upstream preference for X-Forwarded-Host over Host.
		return r.Header.Get("Origin") == "http://"+r.Header.Get("X-Forwarded-Host")
	}}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/terminal/ws" && r.URL.Path != "/api/global/event/ws" {
			http.NotFound(w, r)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.WriteMessage(websocket.TextMessage, []byte("ready"))
	}))
	t.Cleanup(upstream.Close)

	independent := testProxyEndpoints(t, upstream)

	socket, err := net.Listen("unix", filepath.Join(t.TempDir(), "web.sock"))
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	InitRoutes(router)
	server := &http.Server{Handler: router}
	go func() { _ = server.Serve(socket) }()
	t.Cleanup(func() { _ = server.Close() })
	gatewayDialer := websocket.Dialer{
		NetDialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket.Addr().String())
		},
		HandshakeTimeout: 3 * time.Second,
	}
	independentDialer := websocket.Dialer{HandshakeTimeout: 3 * time.Second}
	check := func(t *testing.T, dialer *websocket.Dialer, target string, headers http.Header, want int) {
		t.Helper()
		conn, resp, err := dialer.Dial(target, headers)
		if resp != nil {
			defer resp.Body.Close()
		}
		if conn != nil {
			defer conn.Close()
		}
		if resp == nil || resp.StatusCode != want {
			t.Fatalf("handshake response = %v, err = %v; want status %d", resp, err, want)
		}
		if conn != nil {
			_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			if _, data, err := conn.ReadMessage(); err != nil || string(data) != "ready" {
				t.Fatalf("read from upstream: %q, %v", data, err)
			}
		}
	}
	const terminal = "/api/terminal/ws"
	gateway := "ws://nas.example.test" + fnGatewayPrefix
	independentHost := independent.Listener.Addr().String()
	admin := http.Header{"X-Trim-Isadmin": {"true"}, "X-Trim-Userid": {"1000"}}
	sameGateway := admin.Clone()
	sameGateway.Set("Origin", "http://nas.example.test:5666")
	foreignGateway := admin.Clone()
	foreignGateway.Set("Origin", "http://other.example.test")

	t.Run("gateway terminal with stripped port", func(t *testing.T) {
		check(t, &gatewayDialer, gateway+terminal, sameGateway, http.StatusSwitchingProtocols)
	})
	t.Run("gateway event stream", func(t *testing.T) {
		check(t, &gatewayDialer, gateway+"/api/global/event/ws", sameGateway, http.StatusSwitchingProtocols)
	})
	t.Run("gateway cross-origin rejected", func(t *testing.T) {
		check(t, &gatewayDialer, gateway+terminal, foreignGateway, http.StatusForbidden)
	})
	t.Run("gateway without admin rejected", func(t *testing.T) {
		check(t, &gatewayDialer, gateway+terminal, http.Header{"Origin": {sameGateway.Get("Origin")}}, http.StatusForbidden)
	})
	t.Run("independent port terminal", func(t *testing.T) {
		check(t, &independentDialer, "ws://"+independentHost+terminal, http.Header{"Origin": {independent.URL}}, http.StatusSwitchingProtocols)
	})
	t.Run("independent port cross-origin rejected", func(t *testing.T) {
		check(t, &independentDialer, "ws://"+independentHost+terminal, http.Header{"Origin": {"http://other.example.test"}}, http.StatusForbidden)
	})
}

func useTestUpstream(t *testing.T, upstream *httptest.Server) Config {
	t.Helper()
	previous := GetConfig()
	cfg := Config{ServerPort: upstream.Listener.Addr().(*net.TCPAddr).Port}
	configMu.Lock()
	globalConfig = cfg
	configMu.Unlock()
	t.Cleanup(func() {
		configMu.Lock()
		globalConfig = previous
		configMu.Unlock()
	})
	return cfg
}

func testProxyEndpoints(t *testing.T, upstream *httptest.Server) *httptest.Server {
	t.Helper()
	independent := httptest.NewServer(independentProxyHandler(useTestUpstream(t, upstream)))
	t.Cleanup(independent.Close)
	return independent
}
