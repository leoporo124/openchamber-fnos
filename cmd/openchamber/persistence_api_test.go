package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

func TestWorkspaceSubscriptionAndLogSnapshot(t *testing.T) {
	oldSnapshotsDir, oldLogPath := globalSnapshotsDir, logFilePathVal
	globalSnapshotsDir = t.TempDir()
	logFilePathVal = filepath.Join(t.TempDir(), "openchamber.log")
	t.Cleanup(func() { globalSnapshotsDir, logFilePathVal = oldSnapshotsDir, oldLogPath })
	if err := os.WriteFile(logFilePathVal, []byte("first\nsecond\n"), 0600); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.GET("/ws", handleWS)
	router.GET("/logs", handleGetLogs)
	server := httptest.NewServer(router)
	defer server.Close()

	for _, query := range []string{"?workspace=on-demand", ""} {
		t.Run("ws"+query, func(t *testing.T) {
			conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/ws"+query, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			read := func(want string) map[string]json.RawMessage {
				t.Helper()
				var msg struct {
					Type string
					Data map[string]json.RawMessage
				}
				if err := conn.ReadJSON(&msg); err != nil || msg.Type != want {
					t.Fatalf("expected %s, got %s: %v", want, msg.Type, err)
				}
				return msg.Data
			}
			send := func(kind string) {
				t.Helper()
				if err := conn.WriteJSON(map[string]string{"type": kind}); err != nil {
					t.Fatal(err)
				}
			}
			read("status")
			if query == "" {
				read("workspace")
			}
			logs := read("log_snapshot")
			if logs["content"] != nil || string(logs["lines"]) != `["first\n","second\n"]` || logs["sequence"] == nil {
				t.Fatalf("unexpected log snapshot: %s", logs)
			}
			read("snapshot")
			read("snapshot_progress")
			if query != "" {
				send("workspace_subscribe")
				read("workspace")
				send("workspace_unsubscribe")
				send("ping")
				read("pong")
				workspaceEvents.notify()
				send("workspace_subscribe")
				read("workspace")
				send("ping")
				read("pong")
			}
		})
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/logs?limit=1", nil))
	var result struct{ Data struct{ Content string } }
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.Data.Content != "second\n" {
		t.Fatalf("HTTP log content missing: %s", response.Body)
	}
}

func TestWorkspaceBatch(t *testing.T) {
	oldHome, oldState, oldValue := globalOpenChamberHome, state, GetWorkspaces()
	globalOpenChamberHome, state = t.TempDir(), &ServiceState{status: StatusRunning}
	t.Cleanup(func() { globalOpenChamberHome, state, workspaceValue = oldHome, oldState, oldValue })
	const projects = `{"projects":[{"id":"1","path":"/slow"},{"id":"2","path":"/empty"},{"id":"3","path":"/failed"},{"id":"4","path":"/cycle"},{"id":"5","path":"/other"},{"id":"6","path":"/empty"}]}`
	if err := os.WriteFile(filepath.Join(globalOpenChamberHome, "settings.json"), []byte(projects), 0600); err != nil {
		t.Fatal(err)
	}
	var active, peak atomic.Int32
	var restart atomic.Bool
	gate := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := active.Add(1)
		defer active.Add(-1)
		for prev := peak.Load(); n > prev; prev = peak.Load() {
			if peak.CompareAndSwap(prev, n) {
				if n == 4 {
					close(gate)
				}
				break
			}
		}
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		}
		q := r.URL.Query()
		switch q.Get("directory") {
		case "/slow":
			if restart.Swap(false) {
				state.SetStatus(StatusSnapshotting, "")
				state.SetStatus(StatusRunning, "")
				fmt.Fprint(w, `{"data":[{"id":"stale"}]}`)
				return
			}
			if q.Get("cursor") == "next" {
				fmt.Fprint(w, `{"data":[{"id":"a"},{"id":"b","time":{"updated":2000}}]}`)
				return
			}
			fmt.Fprint(w, `{"data":[{"id":"a"},{"id":"old","time":{"archived":1}}],"cursor":{"next":"next"}}`)
		case "/failed":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/cycle":
			fmt.Fprint(w, `{"data":[{"id":"partial"}],"cursor":{"next":"again"}}`)
		default:
			fmt.Fprint(w, `{"data":[]}`)
		}
	}))
	defer upstream.Close()
	useTestUpstream(t, upstream)
	if err := fetchWorkspaces(); err != nil {
		t.Fatal(err)
	}
	items := GetWorkspaces().Items
	if peak.Load() != 4 || len(items) != 5 || !slices.Equal(items[0].SessionIDs, []string{"a", "b"}) || items[0].UpdatedAt != "1970-01-01T00:00:02Z" ||
		!items[1].SessionsKnown || items[1].SessionIDs == nil || len(items[1].SessionIDs) != 0 || items[2].SessionsKnown || items[3].SessionsKnown || len(items[3].SessionIDs) != 0 || items[4].Path != "/other" {
		t.Fatalf("peak=%d items=%+v", peak.Load(), items)
	}
	restart.Store(true)
	if err := fetchWorkspaces(); err != nil || !slices.Equal(GetWorkspaces().Items[0].SessionIDs, []string{"a", "b"}) {
		t.Fatalf("published pre-restore results: %v", err)
	}
}

func TestLogTailBoundaries(t *testing.T) {
	name := filepath.Join(t.TempDir(), "log")
	long := strings.Repeat("界", 40000)
	for _, tt := range []struct {
		text string
		want []string
	}{
		{"\n\n", []string{}},
		{"skip\n\n" + long + "\n\nlast", []string{long + "\n", "last\n"}},
		{strings.Repeat("x", 530000) + "\nlast\n", []string{"last\n"}},
	} {
		if err := os.WriteFile(name, []byte(tt.text), 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := readLastNLines(name, 2); err != nil || got == nil || !slices.Equal(got, tt.want) {
			t.Fatalf("%d bytes: got %d lines, err=%v", len(tt.text), len(got), err)
		}
	}
}

func TestLogResetAndOverflow(t *testing.T) {
	oldPath, oldFile, oldSize, oldRotation := logFilePathVal, logFile, currentLogSize, nextRotation
	logFilePathVal, logFile = filepath.Join(t.TempDir(), "openchamber.log"), nil
	t.Cleanup(func() {
		if logFile != nil {
			logFile.Close()
		}
		logFilePathVal, logFile, currentLogSize, nextRotation = oldPath, oldFile, oldSize, oldRotation
	})
	ch, cancel := SubscribeLog(1)
	defer cancel()
	if err := ClearLogs(); err != nil {
		t.Fatal(err)
	}
	LogInfo("first")
	LogInfo("second")
	reset := <-ch
	snapshot, err := readLogSnapshot(300)
	if err != nil || !reset.Reset || snapshot.Sequence != reset.Sequence || len(snapshot.Lines) != 2 {
		t.Fatalf("dropped logs must resync: %+v, %+v, %v", reset, snapshot, err)
	}
	if err := ClearLogs(); err != nil {
		t.Fatal(err)
	}
	if cleared := <-ch; !cleared.Reset || cleared.Sequence != snapshot.Sequence+1 {
		t.Fatal("clear did not reset the stream")
	}
	LogInfo("after clear")
	chunk := <-ch
	snapshot, err = readLogSnapshot(300)
	if err != nil || chunk.Reset || snapshot.Sequence != chunk.Sequence || !slices.Equal(snapshot.Lines, []string{chunk.Text}) {
		t.Fatalf("increment and file diverged: %+v, %+v, %v", chunk, snapshot, err)
	}
}

func TestWriteJSONFileUsesPrivateTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "config.json")
	other := filepath.Join(dir, "untouched")
	if err := os.WriteFile(other, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, target+".tmp"); err != nil {
		t.Fatal(err)
	}
	value := Config{AccessPassword: "example"}
	if err := writeJSONFile(target, value); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(other); err != nil || string(got) != "original" {
		t.Fatalf("unrelated file contents = %q, err = %v", got, err)
	}
	var saved Config
	if data, err := os.ReadFile(target); err != nil || json.Unmarshal(data, &saved) != nil || saved != value {
		t.Fatalf("stored contents = %q, err = %v", data, err)
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("stored file must be private; info = %v, err = %v", info, err)
	}
	destinationDir := filepath.Join(dir, "directory")
	if err := os.Mkdir(destinationDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeJSONFile(destinationDir, value); err == nil {
		t.Fatal("expected rename over an existing directory to fail")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 4 {
		t.Fatalf("unexpected temporary files after write: %v, %v", entries, err)
	}
}

func TestBindAdminJSON(t *testing.T) {
	for _, tt := range []struct {
		name, body string
		status     int
	}{
		{"valid", `{"action":"invalid"}`, http.StatusNoContent},
		{"invalid", `{"action":`, http.StatusBadRequest},
		{"trailing JSON", `{"action":"start"}{}`, http.StatusBadRequest},
		{"oversize", `{"action":"` + strings.Repeat("x", maxAdminJSONBytes) + `"}`, http.StatusRequestEntityTooLarge},
		{"oversize with valid prefix", `{"action":"start"}` + strings.Repeat(" ", maxAdminJSONBytes), http.StatusRequestEntityTooLarge},
	} {
		t.Run(tt.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(response)
			c.Request = httptest.NewRequest(http.MethodPost, basePath+"/api/action", strings.NewReader(tt.body))
			var target struct{ Action string }
			if bindAdminJSON(c, &target, "无效请求") {
				c.Status(http.StatusNoContent)
				c.Writer.WriteHeaderNow()
			}
			if response.Code != tt.status {
				t.Fatalf("status = %d, want %d", response.Code, tt.status)
			}
		})
	}
}

func TestConfigRevisionIgnoresRuntimeMetadata(t *testing.T) {
	cfg := Config{ServerPort: 3000, AccessPassword: "initial"}
	initial := configRevision(cfg)
	cfg.Version, cfg.BuildTime, cfg.LastRunState, cfg.DataLibraryPath = "2.7.3", "now", StatusRunning, "/private"
	if configRevision(cfg) != initial {
		t.Fatal("runtime metadata should not invalidate saved settings")
	}
	cfg.AccessPassword = "changed"
	if configRevision(cfg) == initial {
		t.Fatal("changing the password must invalidate the settings revision")
	}
}

func TestLineLogWriterBoundsUnterminatedOutput(t *testing.T) {
	writer := NewLogWriter()
	chunk := []byte(strings.Repeat("x", maxLogLineSize))
	for range 4 {
		if n, err := writer.Write(chunk); err != nil || n != len(chunk) {
			t.Fatalf("Write returned %d, %v", n, err)
		}
	}
	if writer.buf.Len() != maxLogLineSize || !writer.truncated {
		t.Fatalf("unexpected line buffer: len = %d, truncated = %t", writer.buf.Len(), writer.truncated)
	}
}
