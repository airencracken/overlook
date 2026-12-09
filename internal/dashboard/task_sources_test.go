// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTaskSourceParsers(t *testing.T) {
	items, err := taskwarriorList([]byte(`[
		{"description":"Get <supplies>","status":"pending","project":"Prints","priority":"H","due":"20300102T121300Z","annotations":[{"description":"private"}]},
		{"description":"Later","status":"pending","wait":"20310102T121300Z"},
		{"description":"Already done","status":"completed"},
		{"description":"Still due","status":"pending","due":"bad"}
	]`), time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || len(items) != 2 || items[0] != (externalTask{"Get <supplies>", "Prints", "H", "2030-01-02T12:13:00Z"}) || items[1].Due != "" {
		t.Fatalf("Taskwarrior export parsed incorrectly: %+v, %v", items, err)
	}
	if _, err := taskwarriorList([]byte("null"), time.Now()); err == nil {
		t.Fatal("non-array Taskwarrior export accepted")
	}
	parsed := todoTextList([]byte("(B) Get books +reading due:2030-01-02\r\nx Completed\r\n"))
	if len(parsed) != 1 || parsed[0] != (externalTask{"Get books +reading", "", "B", "2030-01-02"}) {
		t.Fatalf("todo.txt parsed incorrectly: %+v", parsed)
	}
}

func TestTaskSourceAuthorizationAndReload(t *testing.T) {
	dir := t.TempDir()
	export := filepath.Join(dir, "tasks.json")
	if err := os.WriteFile(export, []byte(`[{"description":"One task","status":"pending"}]`), 0640); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(dir, "config.json")
	raw, _ := json.Marshal([]TaskSource{{ID: "taskwarrior", Name: "My tasks", Format: "taskwarrior", Path: export, Users: []string{"owner"}}})
	if err := os.WriteFile(configPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	sources, err := ReadTaskSources(configPath)
	if err != nil || len(sources) != 1 {
		t.Fatalf("could not load task source: %v", err)
	}
	store, err := openTestDashboard(t, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := store.Snapshot()
	snapshot.Pages[0].Widgets = append(snapshot.Pages[0].Widgets, Widget{ID: "task-list", Kind: "task-list", Title: "Tasks", Provider: "taskwarrior"})
	if _, err := store.Save(snapshot); err != nil {
		t.Fatal(err)
	}
	accounts := &Accounts{users: map[string]account{"owner": {store: store}, "guest": {store: store}}, sessions: map[string]accountSession{}}
	handler := NewHandler(store, Config{Accounts: accounts, TaskSources: sources})
	request := func(path, person string, status int, match string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil)
		if person != "" {
			session := httptest.NewRecorder()
			accounts.issue(session, req, person)
			req.AddCookie(session.Result().Cookies()[0])
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != status || !strings.Contains(w.Body.String(), match) || strings.Contains(w.Body.String(), export) {
			t.Fatalf("%s as %q: %d %s", path, person, w.Code, w.Body)
		}
		return w.Body.String()
	}
	request("/api/task-sources", "owner", 200, "My tasks")
	request("/api/task-sources", "guest", 200, "[]")
	request("/api/tasks/task-list", "", 401, "Sign in")
	request("/api/tasks/task-list", "guest", 404, "unavailable")
	request("/api/tasks/task-list?path=/etc/passwd", "owner", 200, "One task")
	if err := os.WriteFile(export, []byte(`[{"description":"Two tasks","status":"pending"}]`), 0640); err != nil {
		t.Fatal(err)
	}
	request("/api/tasks/task-list", "owner", 200, "Two tasks")
	if err := os.Chmod(export, 0644); err != nil {
		t.Fatal(err)
	}
	request("/api/tasks/task-list", "owner", 503, "export is unavailable")
	if err := os.WriteFile(configPath, []byte(strings.Replace(string(raw), export, "../untrusted", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTaskSources(configPath); err == nil {
		t.Fatal("relative task file accepted")
	}
}
