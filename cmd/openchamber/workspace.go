package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

type WorkspaceItem struct {
	WorkspaceID   string   `json:"workspaceId"`
	Path          string   `json:"path"`
	Title         string   `json:"title"`
	SessionIDs    []string `json:"sessionIds"`
	SessionsKnown bool     `json:"sessionsKnown"`
	CreatedAt     string   `json:"createdAt"`
	UpdatedAt     string   `json:"updatedAt"`
}

type WorkspaceValue struct {
	Items []WorkspaceItem `json:"items"`
}

type projectRecord struct {
	ID      string `json:"id"`
	Path    string `json:"path"`
	Label   string `json:"label"`
	AddedAt int64  `json:"addedAt"`
}

var (
	// Published slices are immutable. Use the service lock so a generation
	// change cannot race the final check and publication.
	workspaceValue  = WorkspaceValue{Items: []WorkspaceItem{}}
	workspaceEvents events
	wakeWorkspaceCh = make(chan struct{}, 1)
)

func GetWorkspaces() WorkspaceValue {
	state.mu.RLock()
	defer state.mu.RUnlock()
	return workspaceValue
}

func subscribeWorkspace() (<-chan struct{}, func()) {
	ch, cancel := workspaceEvents.subscribe()
	wake(wakeWorkspaceCh)
	return ch, cancel
}

func timestampText(milliseconds int64) string {
	if milliseconds <= 0 {
		return ""
	}
	return time.UnixMilli(milliseconds).UTC().Format(time.RFC3339)
}

func readProjects() ([]projectRecord, error) {
	data, err := os.ReadFile(filepath.Join(globalOpenChamberHome, "settings.json"))
	if os.IsNotExist(err) {
		return []projectRecord{}, nil
	}
	if err != nil {
		return nil, err
	}
	var settings struct {
		Projects []projectRecord `json:"projects"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, fmt.Errorf("项目配置格式无效: %w", err)
	}
	return settings.Projects, nil
}

// readProjectSessions 读取完整分页后才确认会话数量。
func readProjectSessions(directory string, generation uint64) ([]string, int64, error) {
	ctx, cancel := context.WithTimeout(appContext, 10*time.Second)
	defer cancel()
	endpoint := fmt.Sprintf("http://127.0.0.1:%d/api/session?", GetConfig().GetServerPort())
	query := url.Values{"directory": {directory}, "limit": {"100"}}
	ids := []string{}
	seenIDs, seenCursors := map[string]bool{}, map[string]bool{}
	cursor := ""
	var updated int64
	for page := 0; page < 100; page++ {
		if !state.currentGeneration(generation) {
			return nil, 0, context.Canceled
		}
		if cursor != "" {
			query.Set("cursor", cursor)
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+query.Encode(), nil)
		if err != nil {
			return nil, 0, err
		}
		response, err := workspaceClient.Do(request)
		if err != nil {
			return nil, 0, err
		}
		var payload struct {
			Data []struct {
				ID   string `json:"id"`
				Time struct {
					Updated  int64 `json:"updated"`
					Archived int64 `json:"archived"`
				} `json:"time"`
			} `json:"data"`
			Cursor struct {
				Next string `json:"next"`
			} `json:"cursor"`
		}
		if response.StatusCode == http.StatusOK {
			err = decodeSingleJSON(http.MaxBytesReader(nil, response.Body, 4<<20), &payload)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusOK || err != nil || payload.Data == nil {
			return nil, 0, fmt.Errorf("会话列表不可用")
		}
		for _, session := range payload.Data {
			if session.ID == "" || session.Time.Archived > 0 || seenIDs[session.ID] {
				continue
			}
			seenIDs[session.ID] = true
			ids = append(ids, session.ID)
			if session.Time.Updated > updated {
				updated = session.Time.Updated
			}
		}
		cursor = payload.Cursor.Next
		if cursor == "" {
			return ids, updated, nil
		}
		if seenCursors[cursor] {
			return nil, 0, fmt.Errorf("会话分页游标重复")
		}
		seenCursors[cursor] = true
	}
	return nil, 0, fmt.Errorf("会话分页超出读取上限")
}

var workspaceClient = &http.Client{Transport: localTransport, Timeout: 5 * time.Second}

func (s *ServiceState) currentGeneration(generation uint64) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return generation == s.generation && appContext.Err() == nil
}

func fetchWorkspaces() error {
	state.mu.RLock()
	status, generation := state.status, state.generation
	state.mu.RUnlock()
	if status == StatusSnapshotting || status == StatusBuilding {
		return nil
	}
	projects, err := readProjects()
	if err != nil {
		return err
	}
	items := make([]WorkspaceItem, 0, len(projects))
	seen := map[string]bool{}
	for _, project := range projects {
		if project.ID == "" || !filepath.IsAbs(project.Path) || seen[project.Path] {
			continue
		}
		seen[project.Path] = true
		item := WorkspaceItem{WorkspaceID: project.ID, Path: project.Path, Title: project.Label, SessionIDs: []string{}, CreatedAt: timestampText(project.AddedAt)}
		if item.Title == "" {
			item.Title = filepath.Base(project.Path)
		}
		items = append(items, item)
	}
	if status == StatusRunning {
		loadProjectSessions(items, generation)
	}
	if slices.EqualFunc(GetWorkspaces().Items, items, func(a, b WorkspaceItem) bool {
		return a.WorkspaceID == b.WorkspaceID && a.Path == b.Path && a.Title == b.Title &&
			a.CreatedAt == b.CreatedAt && a.UpdatedAt == b.UpdatedAt && a.SessionsKnown == b.SessionsKnown && slices.Equal(a.SessionIDs, b.SessionIDs)
	}) {
		return nil
	}
	state.mu.Lock()
	if generation != state.generation || appContext.Err() != nil {
		state.mu.Unlock()
		return nil
	}
	workspaceValue.Items = items
	state.mu.Unlock()
	workspaceEvents.notify()
	return nil
}

// Each worker owns a distinct slot. Publish the batch only after all pages have
// been read, preserving settings order even if the first project is slow.
func loadProjectSessions(items []WorkspaceItem, generation uint64) {
	jobs := make(chan *WorkspaceItem)
	var workers sync.WaitGroup
	for range min(4, len(items)) {
		workers.Go(func() {
			for item := range jobs {
				if ids, updated, err := readProjectSessions(item.Path, generation); err == nil {
					item.SessionIDs, item.SessionsKnown, item.UpdatedAt = ids, true, timestampText(updated)
				}
			}
		})
	}
	for i := range items {
		jobs <- &items[i]
	}
	close(jobs)
	workers.Wait()
}

func StartWorkspaceWatch() {
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		var lastError string
		for {
			select {
			case <-appContext.Done():
				return
			case <-ticker.C:
				if !workspaceEvents.active() {
					continue
				}
			case <-wakeWorkspaceCh:
			}
			if err := fetchWorkspaces(); err != nil {
				if err.Error() != lastError {
					LogWarning("[工作区] 读取失败: %s", err)
					lastError = err.Error()
				}
			} else {
				lastError = ""
			}
		}
	}()
}

func handleGetWorkspaces(c *gin.Context) {
	wake(wakeWorkspaceCh)
	OK(c, GetWorkspaces())
}
