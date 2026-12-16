// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

type sharedFixture struct {
	t        *testing.T
	accounts *Accounts
	owner    *Store
	shared   *SharedPage
	service  *Service
	dir      string
	sessions map[string]*http.Cookie
}

// newSharedFixture has two named accounts: marcus (the admin, account key
// owner) and sam (a web-registered member).
func newSharedFixture(t *testing.T) *sharedFixture {
	t.Helper()
	accounts, owner, dir := testRegistration(t)
	if err := accounts.registration.setMode(t.Context(), joinOpen); err != nil {
		t.Fatal(err)
	}
	if err := accounts.joinAccount(t.Context(), "sam", registrationPassword, ""); err != nil {
		t.Fatal(err)
	}
	shared := openTestSharedPage(t, owner.settings)
	f := &sharedFixture{t: t, accounts: accounts, owner: owner, shared: shared, dir: dir,
		service: NewService(owner, Config{Accounts: accounts, Shared: shared})}
	f.sessions = map[string]*http.Cookie{"marcus": testSession(t, accounts, "marcus"), "sam": testSession(t, accounts, "sam")}
	return f
}

type requestOption func(*http.Request)

func withoutIntent(r *http.Request) { r.Header.Del("X-Dashboard-Request") }
func withHeader(name, value string) requestOption {
	return func(r *http.Request) { r.Header.Set(name, value) }
}

func (f *sharedFixture) do(user, method, path, body string, options ...requestOption) *httptest.ResponseRecorder {
	f.t.Helper()
	r := httptest.NewRequest(method, registrationOrigin+path, strings.NewReader(body))
	if method != http.MethodGet {
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Dashboard-Request", "1")
	}
	if cookie := f.sessions[user]; cookie != nil {
		r.AddCookie(cookie)
	}
	for _, option := range options {
		option(r)
	}
	w := httptest.NewRecorder()
	f.service.ServeHTTP(w, r)
	return w
}

func (f *sharedFixture) state(user string) sharedPageState {
	f.t.Helper()
	w := f.do(user, http.MethodGet, "/api/shared-page", "")
	if w.Code != http.StatusOK {
		f.t.Fatalf("shared page state: %d %s", w.Code, w.Body.String())
	}
	var state sharedPageState
	if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil {
		f.t.Fatal(err)
	}
	return state
}

func (f *sharedFixture) enable() {
	f.t.Helper()
	if w := f.do("marcus", http.MethodPut, "/api/shared-page/settings", `{"enabled":true,"name":"Fridge door"}`); w.Code != http.StatusOK {
		f.t.Fatalf("enable: %d %s", w.Code, w.Body.String())
	}
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestSharedPageRoutesExistOnlyWithNamedAccounts(t *testing.T) {
	f := newSharedFixture(t)
	for _, route := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/api/shared-page", "", 200},
		{"POST", "/api/shared-page/widgets", `{}`, 400},
		{"PUT", "/api/shared-page/widgets/x", `{}`, 400},
		{"DELETE", "/api/shared-page/widgets/x", `{"version":1}`, 404},
		{"PUT", "/api/shared-page/layout", `{}`, 400},
		{"PUT", "/api/shared-page/settings", `{"enabled":false,"name":"Household"}`, 403},
		{"GET", "/api/shared-page/export", "", 403},
		{"PUT", "/api/shared-page/restore", `{}`, 403},
		{"GET", "/api/shared-page/template", "", 404},
		{"PATCH", "/api/shared-page", "", 405},
		{"GET", "/api/shared-page/widgets", "", 405},
	} {
		t.Run(route.method+route.path, func(t *testing.T) {
			if w := f.do("sam", route.method, route.path, route.body); w.Code != route.status {
				t.Fatalf("got %d, want %d: %s", w.Code, route.status, w.Body.String())
			}
			if w := f.do("", route.method, route.path, route.body); w.Code != http.StatusUnauthorized {
				t.Fatalf("anonymous request got %d", w.Code)
			}
		})
	}

	// A single-owner password installation has one account, so no shared page,
	// even when the stored page is turned on.
	f.enable()
	store, err := openTestDashboard(t, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	single := NewService(store, Config{Password: "a single owner password", Shared: f.shared})
	for _, path := range []string{"/api/shared-page", "/api/shared-page/template", "/terminal/pages/shared"} {
		r := httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil)
		r.SetBasicAuth("owner", "a single owner password")
		w := httptest.NewRecorder()
		single.ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Fatalf("single-owner %s got %d", path, w.Code)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "http://localhost/", nil)
	r.SetBasicAuth("owner", "a single owner password")
	w := httptest.NewRecorder()
	single.ServeHTTP(w, r)
	if strings.Contains(w.Body.String(), "data-shared-page") {
		t.Fatal("single-owner dashboard offered the shared page")
	}
	if !strings.Contains(f.do("sam", "GET", "/", "").Body.String(), "data-shared-page") {
		t.Fatal("named account dashboard did not offer the shared page")
	}
}

func TestSharedPageAdminControlsAndJSONContract(t *testing.T) {
	f := newSharedFixture(t)
	if state := f.state("sam"); state.Enabled || state.Admin || state.Page != nil || state.Name != sharedPageName {
		t.Fatalf("unexpected initial member state %#v", state)
	}
	if !f.state("marcus").Admin {
		t.Fatal("the owner account is not the shared page admin")
	}
	if w := f.do("sam", "PUT", "/api/shared-page/settings", `{"enabled":true,"name":"Mine"}`); w.Code != http.StatusForbidden {
		t.Fatalf("a member changed the shared page settings: %d", w.Code)
	}
	for _, body := range []string{`{"enabled":true,"name":""}`, `{"enabled":true,"name":"` + strings.Repeat("x", 49) + `"}`,
		`{"enabled":true,"name":"line\nbreak"}`, `{"enabled":"yes","name":"x"}`} {
		if w := f.do("marcus", "PUT", "/api/shared-page/settings", body); w.Code != http.StatusBadRequest {
			t.Fatalf("invalid settings %s got %d", body, w.Code)
		}
	}
	f.enable()
	note := `{"id":"house-notes","kind":"notes","title":"House notes","text":"Bins go out Tuesday"}`
	if w := f.do("sam", "POST", "/api/shared-page/widgets", note); w.Code != http.StatusOK {
		t.Fatalf("member could not add a widget: %d %s", w.Code, w.Body.String())
	}
	w := f.do("marcus", "GET", "/api/shared-page", "")
	var contract map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &contract); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(contract))
	for key := range contract {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	if !reflect.DeepEqual(keys, []string{"admin", "enabled", "layout", "name", "page", "revision", "widgets"}) {
		t.Fatalf("unexpected shared page keys %v", keys)
	}
	var widgets map[string]map[string]any
	if err := json.Unmarshal(contract["widgets"], &widgets); err != nil {
		t.Fatal(err)
	}
	info := widgets["house-notes"]
	if len(info) != 3 || info["version"] != float64(1) || info["changedBy"] != "sam" || info["changedAt"] != "2026-12-09T14:03:27Z" {
		t.Fatalf("unexpected widget change contract %v", info)
	}
	var page map[string]any
	if err := json.Unmarshal(contract["page"], &page); err != nil {
		t.Fatal(err)
	}
	if page["id"] != sharedPageID || page["name"] != "Fridge door" || page["columns"] != float64(3) {
		t.Fatalf("unexpected page contract %v", page)
	}

	// Turning the page off hides it from members and keeps the widgets.
	if w := f.do("marcus", "PUT", "/api/shared-page/settings", `{"enabled":false,"name":"Fridge door"}`); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	if state := f.state("sam"); state.Enabled || state.Page != nil || state.Widgets != nil {
		t.Fatalf("a turned-off page is still shown: %#v", state)
	}
	if w := f.do("sam", "POST", "/api/shared-page/widgets", `{"id":"later","kind":"notes","title":"Later"}`); w.Code != http.StatusNotFound {
		t.Fatalf("a turned-off page accepted a widget: %d", w.Code)
	}
	f.enable()
	if state := f.state("sam"); len(state.Page.Widgets) != 1 || state.Page.Widgets[0].Text != "Bins go out Tuesday" {
		t.Fatal("turning the page back on lost its widgets")
	}
}

func TestSharedPageEditsDetectConflictsOverHTTP(t *testing.T) {
	f := newSharedFixture(t)
	f.enable()
	list := Widget{ID: "shopping", Kind: "tasks", Title: "Shopping", Tasks: []Task{{Text: "Milk"}}}
	if w := f.do("marcus", "POST", "/api/shared-page/widgets", mustJSON(t, list)); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	// Both people loaded version 1. Sam checks off milk first.
	list.Tasks[0].Done = true
	body := mustJSON(t, map[string]any{"version": 1, "widget": list})
	if w := f.do("sam", "PUT", "/api/shared-page/widgets/shopping", body); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	stale := Widget{ID: "shopping", Kind: "tasks", Title: "Shopping", Tasks: []Task{{Text: "Milk"}, {Text: "Eggs"}}}
	w := f.do("marcus", "PUT", "/api/shared-page/widgets/shopping", mustJSON(t, map[string]any{"version": 1, "widget": stale}))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Reload") {
		t.Fatalf("a stale edit was not reported: %d %s", w.Code, w.Body.String())
	}
	state := f.state("marcus")
	if got := state.Page.Widgets[0].Tasks; len(got) != 1 || !got[0].Done {
		t.Fatalf("a stale edit clobbered the list: %#v", got)
	}
	if info := state.Widgets["shopping"]; info.Version != 2 || info.ChangedBy != "sam" {
		t.Fatalf("unexpected change record %#v", info)
	}
	if w := f.do("marcus", "DELETE", "/api/shared-page/widgets/shopping", `{"version":1}`); w.Code != http.StatusConflict {
		t.Fatalf("a stale removal was accepted: %d", w.Code)
	}
	layout := mustJSON(t, map[string]any{"layout": state.Layout - 1, "columns": 2, "place": nil, "timeZone": "", "order": []string{"shopping"}})
	if w := f.do("marcus", "PUT", "/api/shared-page/layout", layout); w.Code != http.StatusConflict {
		t.Fatalf("a stale layout was accepted: %d", w.Code)
	}
	layout = mustJSON(t, map[string]any{"layout": state.Layout, "columns": 2, "place": nil, "timeZone": "Europe/Oslo", "order": []string{"shopping"}})
	if w := f.do("sam", "PUT", "/api/shared-page/layout", layout); w.Code != http.StatusOK {
		t.Fatalf("a member could not change the layout: %d %s", w.Code, w.Body.String())
	}
	// Widths travel with the order, and a stale width change conflicts too.
	state = f.state("sam")
	wide := mustJSON(t, map[string]any{"layout": state.Layout, "columns": 2, "place": nil, "timeZone": "Europe/Oslo", "order": []string{"shopping"}, "wide": []string{"shopping"}})
	if w := f.do("sam", "PUT", "/api/shared-page/layout", wide); w.Code != http.StatusOK || !f.state("marcus").Page.Widgets[0].Wide {
		t.Fatalf("a member could not make a widget wide: %d %s", w.Code, w.Body.String())
	}
	if w := f.do("marcus", "PUT", "/api/shared-page/layout", wide); w.Code != http.StatusConflict {
		t.Fatalf("a stale width change was accepted: %d", w.Code)
	}
	if w := f.do("sam", "DELETE", "/api/shared-page/widgets/shopping", `{"version":2}`); w.Code != http.StatusOK {
		t.Fatalf("a member could not remove a widget: %d", w.Code)
	}
}

func TestSharedPageRejectsAdversarialRequests(t *testing.T) {
	f := newSharedFixture(t)
	f.enable()
	valid := `{"id":"note","kind":"notes","title":"Note","text":"<script>alert(1)</script>"}`
	for _, attempt := range []struct {
		name, body string
		options    []requestOption
		status     int
	}{
		{"missing intent header", valid, []requestOption{withoutIntent}, 403},
		{"foreign origin", valid, []requestOption{withHeader("Origin", "https://evil.example")}, 403},
		{"cross-site fetch", valid, []requestOption{withHeader("Sec-Fetch-Site", "cross-site")}, 403},
		{"form post", valid, []requestOption{withHeader("Content-Type", "application/x-www-form-urlencoded")}, 415},
		{"malformed JSON", `{"id":"note",`, nil, 400},
		{"unknown field", `{"id":"note","kind":"notes","title":"Note","script":"x"}`, nil, 400},
		{"trailing value", valid + `{}`, nil, 400},
		{"wrong type", `{"id":7,"kind":"notes","title":"Note"}`, nil, 400},
		{"array", `[]`, nil, 400},
		{"oversized", `{"id":"note","kind":"notes","title":"Note","text":"` + strings.Repeat("a", maxStateBytes) + `"}`, nil, 413},
		{"oversized note", `{"id":"note","kind":"notes","title":"Note","text":"` + strings.Repeat("a", 5001) + `"}`, nil, 400},
		{"control characters in title", `{"id":"note","kind":"notes","title":"Bad\u001b[2J"}`, nil, 400},
		{"invalid widget ID", `{"id":"../x","kind":"notes","title":"Note"}`, nil, 400},
		{"page ID", `{"id":"shared","kind":"notes","title":"Note"}`, nil, 409},
		{"Tidings shelf", `{"id":"shelf","kind":"tidings","title":"Shelf","shelf":"unread","limit":5}`, nil, 400},
		{"task source", `{"id":"tasks","kind":"task-list","title":"Tasks","provider":"household"}`, nil, 400},
		{"private calendars", `{"id":"dates","kind":"agenda","title":"Dates","timeZone":"UTC","calendars":["00000000-0000-4000-8000-000000000000"]}`, nil, 400},
		{"javascript link", `{"id":"links","kind":"links","title":"Links","links":[{"label":"x","url":"javascript:alert(1)"}]}`, nil, 400},
		{"accepted", valid, nil, 200},
	} {
		t.Run(attempt.name, func(t *testing.T) {
			w := f.do("sam", "POST", "/api/shared-page/widgets", attempt.body, attempt.options...)
			if w.Code != attempt.status {
				t.Fatalf("got %d, want %d: %s", w.Code, attempt.status, w.Body.String())
			}
		})
	}
	// Layout changes check their values.
	state := f.state("sam")
	for _, layout := range []map[string]any{
		{"layout": state.Layout, "columns": 5, "place": nil, "timeZone": "", "order": []string{"note"}},
		{"layout": state.Layout, "columns": 2, "place": nil, "timeZone": "Mars/Base", "order": []string{"note"}},
		{"layout": state.Layout, "columns": 2, "place": map[string]any{"label": "x", "latitude": 99, "longitude": 0}, "timeZone": "", "order": []string{"note"}},
		{"layout": state.Layout, "columns": 2, "place": nil, "timeZone": "", "order": []string{"note"}, "wide": "note"},
		{"layout": state.Layout, "columns": 2, "place": nil, "timeZone": "", "order": []string{"note"}, "wide": []any{1}},
	} {
		if w := f.do("sam", "PUT", "/api/shared-page/layout", mustJSON(t, layout)); w.Code != http.StatusBadRequest {
			t.Fatalf("invalid layout %v got %d", layout, w.Code)
		}
	}
	// HTML in a note is stored as text and escaped in every JSON response.
	w := f.do("sam", "GET", "/api/shared-page", "")
	if strings.Contains(w.Body.String(), "<script>") || !strings.Contains(w.Body.String(), `\u003cscript\u003e`) {
		t.Fatalf("note HTML was not escaped in JSON: %s", w.Body.String())
	}
	text := f.do("sam", "GET", "/terminal/pages/shared?format=text", "")
	if !strings.Contains(text.Body.String(), "<script>alert(1)</script>") || text.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("plain text should show the note literally: %s", text.Body.String())
	}
}

func sharedTerminalFixture(t *testing.T) *sharedFixture {
	t.Helper()
	f := newSharedFixture(t)
	f.enable()
	for _, widget := range []Widget{
		{ID: "house-notes", Kind: "notes", Title: "House notes", Text: "Boiler service Monday"},
		{ID: "dates", Kind: "agenda", Title: "This week", TimeZone: "UTC", Events: []AgendaEvent{{Date: "2026-12-24", Label: "Dinner at Sam's", Yearly: true}}},
	} {
		if w := f.do("sam", "POST", "/api/shared-page/widgets", mustJSON(t, widget)); w.Code != http.StatusOK {
			t.Fatal(w.Body.String())
		}
	}
	return f
}

func TestSharedPageInTerminalViewsAndWidgetRoutes(t *testing.T) {
	f := sharedTerminalFixture(t)
	for _, user := range []string{"marcus", "sam"} {
		index := f.do(user, "GET", "/terminal/index?format=json", "")
		if index.Code != 200 || !strings.Contains(index.Body.String(), "house-notes") || !strings.Contains(index.Body.String(), `"shared":true`) || strings.Contains(index.Body.String(), "Boiler service Monday") {
			t.Fatal("wrong shared directory", index.Body.String())
		}
		w := f.do(user, "GET", "/terminal/pages/shared?format=json", "")
		var page struct {
			ID      string `json:"id"`
			Title   string `json:"title"`
			Shared  bool   `json:"shared"`
			Pages   []pageLink
			Widgets []struct {
				ID      string        `json:"id"`
				Changed *widgetChange `json:"changed"`
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%s shared page JSON: %d %v", user, w.Code, err)
		}
		if page.ID != sharedPageID || page.Title != "Fridge door" || !page.Shared || len(page.Widgets) != 2 ||
			page.Widgets[0].Changed == nil || page.Widgets[0].Changed.By != "sam" {
			t.Fatalf("unexpected shared page for %s: %#v", user, page)
		}
		if last := page.Pages[len(page.Pages)-1]; last.ID != sharedPageID || !last.Shared {
			t.Fatalf("shared page is missing from the page list: %#v", page.Pages)
		}
	}
	text := f.do("marcus", "GET", "/terminal/pages/shared?format=text", "").Body.String()
	for _, want := range []string{"Fridge door", "Boiler service Monday", "Changed by sam on 2026-12-09 14:03 UTC", "Fridge door (shared, for everyone signed in)"} {
		if !strings.Contains(text, want) {
			t.Fatalf("plain text is missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "\x1b") {
		t.Fatal("a shared note injected a terminal escape")
	}
	ansi := f.do("sam", "GET", "/terminal/pages/shared?format=ansi", "").Body.String()
	if !strings.Contains(ansi, "Changed by sam") || strings.Contains(ansi, "\x1b[2J") {
		t.Fatal("ANSI view is missing the change note or passed an escape through")
	}
	widget := f.do("sam", "GET", "/terminal/widgets/house-notes?format=text", "")
	if widget.Code != http.StatusOK || !strings.Contains(widget.Body.String(), "Changed by sam") {
		t.Fatalf("shared widget view: %d %s", widget.Code, widget.Body.String())
	}
	agenda := f.do("marcus", "GET", "/api/agenda/dates", "")
	if agenda.Code != http.StatusOK || !strings.Contains(agenda.Body.String(), "Dinner at Sam") {
		t.Fatalf("shared agenda route: %d %s", agenda.Code, agenda.Body.String())
	}
	template := f.do("sam", "GET", "/api/shared-page/template", "")
	if template.Code != http.StatusOK || template.Body.String() != `{"version":1,"columns":3,"widgets":[{"kind":"notes"},{"kind":"agenda"}]}`+"\n" {
		t.Fatalf("shared page template: %d %s", template.Code, template.Body.String())
	}

	// Turning it off removes it from every terminal view.
	if w := f.do("marcus", "PUT", "/api/shared-page/settings", `{"enabled":false,"name":"Fridge door"}`); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	if w := f.do("sam", "GET", "/terminal/pages/shared?format=text", ""); w.Code != http.StatusNotFound {
		t.Fatalf("turned-off shared page is still in terminal views: %d", w.Code)
	}
	if w := f.do("sam", "GET", "/api/agenda/dates", ""); w.Code != http.StatusNotFound {
		t.Fatalf("turned-off shared widget is still served: %d", w.Code)
	}
}

func TestSharedPageNeverReadsPrivateConnectors(t *testing.T) {
	f := newSharedFixture(t)
	page := Page{shared: true, ID: sharedPageID, Name: "Household", Columns: 1}
	for _, kind := range []string{"tidings", "task-list"} {
		result := f.service.readWidget(t.Context(), viewer{Store: f.owner, Name: "marcus", key: "owner"}, f.owner.Snapshot(), page,
			Widget{ID: "x", Kind: kind, Title: "Private", Shelf: "unread", Limit: 1, Provider: "household"}, f.shared.now())
		if result.status != http.StatusForbidden || result.Data != nil {
			t.Fatalf("a shared %s widget read private data: %#v", kind, result)
		}
	}
}

func TestSharedPageBackupRestoreAndAccountRemoval(t *testing.T) {
	f := newSharedFixture(t)
	f.enable()
	widget := Widget{ID: "plans", Kind: "notes", Title: "This week", Text: "Pick up the cake"}
	if w := f.do("sam", "POST", "/api/shared-page/widgets", mustJSON(t, widget)); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	if w := f.do("sam", "GET", "/api/shared-page/export", ""); w.Code != http.StatusForbidden {
		t.Fatalf("a member downloaded the shared page backup: %d", w.Code)
	}
	backup := f.do("marcus", "GET", "/api/shared-page/export", "")
	if backup.Code != http.StatusOK || backup.Header().Get("Content-Disposition") != `attachment; filename="overlook-shared-page.json"` {
		t.Fatalf("shared page backup: %d %v", backup.Code, backup.Header())
	}
	var exported map[string]json.RawMessage
	if err := json.Unmarshal(backup.Body.Bytes(), &exported); err != nil || len(exported) != 3 ||
		string(exported["kind"]) != `"overlook-shared-page"` || string(exported["schema"]) != "1" {
		t.Fatalf("unexpected backup contract: %s", backup.Body.String())
	}
	if strings.Contains(backup.Body.String(), "member-") || strings.Contains(backup.Body.String(), "changes") {
		t.Fatal("the backup carries account keys")
	}
	// Personal backups do not include the shared page.
	if personal := f.do("sam", "GET", "/api/export", "").Body.String(); strings.Contains(personal, "Pick up the cake") {
		t.Fatal("a personal backup included the shared page")
	}
	state := f.state("marcus")
	if w := f.do("sam", "DELETE", "/api/shared-page/widgets/plans", `{"version":1}`); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	restore := func(user string, revision uint64, backup string) *httptest.ResponseRecorder {
		return f.do(user, "PUT", "/api/shared-page/restore", `{"revision":`+mustJSON(t, revision)+`,"backup":`+backup+`}`)
	}
	if w := restore("sam", state.Revision+1, backup.Body.String()); w.Code != http.StatusForbidden {
		t.Fatalf("a member restored the shared page: %d", w.Code)
	}
	if w := restore("marcus", state.Revision, backup.Body.String()); w.Code != http.StatusConflict {
		t.Fatalf("a restore over newer changes was accepted: %d", w.Code)
	}
	for _, bad := range []string{`{"kind":"other","schema":1,"page":{}}`, `{"kind":"overlook-shared-page","schema":2,"page":{}}`,
		`{"kind":"overlook-shared-page","schema":1,"page":{"id":"shared","name":"x","columns":1,"widgets":[{"id":"s","kind":"tidings","title":"s","shelf":"unread","limit":1}]}}`} {
		if w := restore("marcus", state.Revision+1, bad); w.Code != http.StatusBadRequest {
			t.Fatalf("invalid backup %s got %d", bad, w.Code)
		}
	}
	if w := restore("marcus", state.Revision+1, backup.Body.String()); w.Code != http.StatusOK {
		t.Fatalf("restore: %d %s", w.Code, w.Body.String())
	}
	if restored := f.state("sam"); len(restored.Page.Widgets) != 1 || restored.Page.Widgets[0].Text != "Pick up the cake" ||
		restored.Widgets["plans"].ChangedBy != "marcus" {
		t.Fatalf("restore did not bring back the page: %#v", restored)
	}

	// Removing sam keeps the shared page and the edit, without a name.
	if w := f.do("sam", "PUT", "/api/shared-page/widgets/plans", mustJSON(t, map[string]any{"version": 1, "widget": widget})); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	if err := f.accounts.registration.db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := RemoveRegisteredAccount(f.dir, "sam"); err != nil {
		t.Fatal(err)
	}
	owner, err := openTestDashboard(t, f.dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := OpenAccounts(filepath.Join(f.dir, "users-file"), owner, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.OpenRegistration(registrationOrigin, "", nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := accounts.findAccount("sam"); ok {
		t.Fatal("removed account is still enrolled")
	}
	shared := openTestSharedPage(t, owner.settings)
	f.accounts, f.owner, f.shared = accounts, owner, shared
	f.service = NewService(owner, Config{Accounts: accounts, Shared: shared})
	f.sessions = map[string]*http.Cookie{"marcus": testSession(t, accounts, "marcus")}
	after := f.state("marcus")
	if !after.Enabled || len(after.Page.Widgets) != 1 || after.Widgets["plans"].ChangedBy != "a former member" {
		t.Fatalf("account removal changed the shared page: %#v", after)
	}
	if _, err := os.Stat(filepath.Join(f.dir, settingsFile)); err != nil {
		t.Fatal(err)
	}
}
