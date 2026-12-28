// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/quick"
	"time"

	"github.com/airencracken/comfylib/connect"
	"github.com/airencracken/comfylib/suite"
	"github.com/airencracken/comfylib/token"
)

const hubSite = "https://overlook.example"

// fakeHubApp answers like Folkweave's, Songstead's, or Witmoot's API, as their docs/api.md
// describe it on branch big-release, for the keys it knows.
type fakeHubApp struct {
	t       *testing.T
	app     string // "folkweave", "songstead", or "witmoot"
	server  *httptest.Server
	mu      sync.Mutex
	scopes  map[string][]string // key -> scopes
	users   map[string]string   // key -> username
	revoked map[string]bool
	posts   int // timeline posts, songs in the queue, or unread conversations
	// personal puts a fake Witmoot in Personal mode, where members who are
	// not owners may not read.
	personal bool
	calls    atomic.Int32
	photos   atomic.Int32
	// override replaces the answer for a path when set.
	override func(w http.ResponseWriter, r *http.Request) bool
	photo    []byte
}

func newFakeHubApp(t *testing.T, app string) *fakeHubApp {
	f := &fakeHubApp{t: t, app: app, scopes: map[string][]string{}, users: map[string]string{}, revoked: map[string]bool{}, posts: 3,
		photo: testJPEG(t, 8, 6, []byte("camera serial 1234"))}
	f.server = httptest.NewServer(f)
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeHubApp) key(username string, scopes ...string) string {
	scheme := map[string]string{"folkweave": "fwk", "songstead": "sgs", "witmoot": "wit"}[f.app]
	key := token.NewPrefixed(scheme).Full
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scopes[key], f.users[key] = scopes, username
	return key
}

func (f *fakeHubApp) refuse(w http.ResponseWriter, status int, challenge, code string) {
	if challenge != "" {
		w.Header().Set("WWW-Authenticate", challenge)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code, "message": "refused"})
}

func (f *fakeHubApp) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.calls.Add(1)
	if f.override != nil && f.override(w, r) {
		return
	}
	realm := `Bearer realm="` + f.app + `"`
	knownPaths := map[string]bool{"/api/v1/queue": f.app == "songstead", "/api/v1/me": f.app == "folkweave",
		"/api/v1/timeline": f.app == "folkweave", "/api/v1/unread": f.app == "witmoot"}
	isPhoto := f.app == "folkweave" && strings.HasPrefix(r.URL.Path, "/photos/")
	if !knownPaths[r.URL.Path] && !isPhoto {
		// Songstead and Witmoot answer unknown paths with plain text before
		// any key check.
		http.NotFound(w, r)
		return
	}
	scheme, key, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	f.mu.Lock()
	scopes, known := f.scopes[key]
	username, revoked := f.users[key], f.revoked[key]
	f.mu.Unlock()
	if isPhoto {
		f.photos.Add(1)
		if scheme != "Bearer" || !known || revoked || !slices.Contains(scopes, "read") || r.URL.Query().Get("width") != "320" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(f.photo)
		return
	}
	switch {
	case scheme != "Bearer" || key == "":
		f.refuse(w, http.StatusUnauthorized, realm, "unauthorized")
		return
	case !known || revoked:
		f.refuse(w, http.StatusUnauthorized, realm+`, error="invalid_token"`, "invalid_token")
		return
	case !slices.Contains(scopes, "read"):
		f.refuse(w, http.StatusForbidden, realm+`, error="insufficient_scope", scope="read"`, "insufficient_scope")
		return
	case f.personal:
		f.refuse(w, http.StatusForbidden, "", "forbidden")
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	limit, convErr := strconv.Atoi(query.Get("limit"))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	switch r.URL.Path {
	case "/api/v1/me":
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 3, "username": username, "name": "Alice", "scopes": scopes, "key": true})
	case "/api/v1/timeline":
		if err != nil || len(query) != 1 || convErr != nil || limit < 1 || limit > 20 {
			http.Error(w, `{"error":"Choose a limit from 1 to 20."}`, http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(f.timeline(username, limit))
	case "/api/v1/queue":
		if err != nil || len(query) != 1 || convErr != nil || limit < 1 || limit > 100 {
			http.Error(w, `{"error":"bad paging"}`, http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(f.queue(username, limit))
	case "/api/v1/unread":
		page, pageErr := strconv.Atoi(query.Get("page"))
		if err != nil || len(query) != 1 || len(query["page"]) != 1 || pageErr != nil || page < 1 || page > 10000 {
			f.refuse(w, http.StatusBadRequest, "", "invalid_request")
			return
		}
		_ = json.NewEncoder(w).Encode(f.unread(username, page))
	}
}

// unread answers one page of Witmoot's unread replies and mentions. Links
// name another origin, as WITMOOT_BASE_URL may, to show Overlook rebuilds
// them.
func (f *fakeHubApp) unread(username string, page int) map[string]any {
	replies, mentions := []map[string]any{}, []map[string]any{}
	start := (page - 1) * 20
	for i := start; i < min(f.posts, start+20); i++ {
		id := 12 + i
		replies = append(replies, map[string]any{"conversation_id": id, "title": username + " topic " + strconv.Itoa(i), "board_id": 1,
			"board": "The kitchen table", "unread": i + 1,
			"url": fmt.Sprintf("https://forum.example/base/topics/%d?page=2#post-%d", id, 300+i)})
		if i < 2 {
			mentions = append(mentions, map[string]any{"post_id": 400 + i, "conversation_id": id, "title": username + " topic " + strconv.Itoa(i),
				"board_id": 1, "board": "The kitchen table", "author": "sam", "created_at": "2026-12-09T18:04:00Z",
				"url": fmt.Sprintf("https://forum.example/base/topics/%d#post-%d", id, 400+i)})
		}
	}
	var next any
	if f.posts > start+20 {
		next = page + 1
	}
	total := 0
	for i := range f.posts {
		total += i + 1
	}
	return map[string]any{"page": page, "next_page": next,
		"counts":  map[string]any{"conversations": f.posts, "replies": total, "mentions": min(f.posts, 2)},
		"replies": replies, "mentions": mentions}
}

func (f *fakeHubApp) timeline(username string, limit int) map[string]any {
	posts := []map[string]any{}
	for i := range min(limit, f.posts) {
		post := map[string]any{
			"id": 40 + i, "url": "https://elsewhere.example/posts/" + strconv.Itoa(40+i), "kind": "post",
			"author":     map[string]any{"id": 3, "name": username + " Smith", "username": username},
			"created_at": "2026-12-09T18:00:00Z", "edited": false, "text": username + " post " + strconv.Itoa(i),
			"photos": 0, "clips": 0, "replies": i, "poll": false,
		}
		if i == 0 {
			post["photos"] = 2
			post["event"] = map[string]any{"title": "Picnic", "starts_at": "2026-12-12T12:00:00Z"}
			id := fmt.Sprintf("%032x", 0xabc)
			post["photo"] = map[string]any{"alt": "The jetty", "width": 1920, "height": 1280, "path": "/photos/" + id, "thumbnail": "/photos/" + id + "?width=320"}
		}
		if i == 1 {
			post["kind"], post["repost_of"] = "repost", "Bob"
		}
		posts = append(posts, post)
	}
	return map[string]any{"group": map[string]any{"title": "The Test Folks", "url": "https://elsewhere.example/"},
		"posts": posts, "generated_at": "2026-12-09T18:05:00Z"}
}

func (f *fakeHubApp) queue(username string, limit int) map[string]any {
	items := []map[string]any{}
	for i := range min(limit, f.posts) {
		status := "saved"
		if i == 1 {
			status = "revisit"
		}
		items = append(items, map[string]any{"position": i + 1, "title": username + " song " + strconv.Itoa(i), "artist": "Sigur Rós",
			"service": "youtube", "service_name": "YouTube", "link": "https://www.youtube.com/watch?v=" + strconv.Itoa(i), "status": status})
	}
	var next any
	if f.posts > limit {
		next = fmt.Sprintf("/api/v1/queue?limit=%d&offset=%d", limit, limit)
	}
	return map[string]any{"items": items, "total": f.posts, "offset": 0, "limit": limit, "next": next}
}

type hubHarness struct {
	t        *testing.T
	service  *Service
	hubs     *Hubs
	settings *Settings
	apps     map[string]*fakeHubApp
	accounts *Accounts
	cookies  map[string]*http.Cookie
	keys     map[string]string // "app/user" -> read-only key
	secrets  []string
}

func newHubHarness(t *testing.T) *hubHarness {
	t.Helper()
	h := &hubHarness{t: t, cookies: map[string]*http.Cookie{}, keys: map[string]string{}, apps: map[string]*fakeHubApp{}}
	h.accounts = &Accounts{users: map[string]account{}, sessions: make(map[string]accountSession)}
	for _, name := range []string{"alice", "guest"} {
		store := terminalStore(t, name+" notes")
		data := store.Snapshot()
		data.Pages[0].Widgets = append(data.Pages[0].Widgets,
			Widget{ID: "group", Kind: "folkweave", Title: "Group", Limit: 5},
			Widget{ID: "music", Kind: "songstead", Title: "Music", Limit: 2},
			Widget{ID: "forum", Kind: "witmoot", Title: "Forum", Limit: 2})
		if _, err := store.Save(data); err != nil {
			t.Fatal(err)
		}
		h.accounts.users[name] = account{key: name, store: store}
	}
	var apps []suite.App
	for _, app := range []string{"folkweave", "songstead", "witmoot"} {
		fake := newFakeHubApp(t, app)
		h.apps[app] = fake
		apps = append(apps, suite.App{ID: app, URL: fake.server.URL + "/"})
		for _, name := range []string{"alice", "guest"} {
			h.keys[app+"/"+name] = fake.key(name, "read")
			h.secrets = append(h.secrets, h.keys[app+"/"+name])
		}
	}
	h.settings = openTestSettings(t, t.TempDir())
	hubs, err := NewHubs(apps, h.settings.HubConnections(), connect.ThisMachine)
	if err != nil || hubs == nil {
		t.Fatalf("NewHubs: %v", err)
	}
	h.hubs = hubs
	h.service = NewService(h.accounts.users["alice"].store, Config{Accounts: h.accounts, Hubs: hubs})
	for _, name := range []string{"alice", "guest"} {
		w := httptest.NewRecorder()
		if !h.accounts.issue(w, httptest.NewRequest(http.MethodGet, hubSite+"/", nil), name) {
			t.Fatal("could not issue a session")
		}
		h.cookies[name] = w.Result().Cookies()[0]
	}
	return h
}

func (h *hubHarness) do(r *http.Request, user string) *httptest.ResponseRecorder {
	h.t.Helper()
	if user != "" {
		r.AddCookie(h.cookies[user])
	}
	w := httptest.NewRecorder()
	h.service.ServeHTTP(w, r)
	for _, secret := range h.secrets {
		if strings.Contains(w.Body.String(), secret) || strings.Contains(fmt.Sprint(w.Header()), secret) {
			h.t.Fatalf("%s %s exposed an API key", r.Method, r.URL.Path)
		}
	}
	return w
}

func (h *hubHarness) get(path, user string) *httptest.ResponseRecorder {
	h.t.Helper()
	return h.do(httptest.NewRequest(http.MethodGet, hubSite+path, nil), user)
}

func (h *hubHarness) connect(app, user, key string) *httptest.ResponseRecorder {
	h.t.Helper()
	form := url.Values{"csrf": {token.SessionCSRF(h.cookies[user].Value, hubCSRFPurpose+app)}, "key": {key}}
	r := httptest.NewRequest(http.MethodPost, hubSite+"/settings/"+app+"/connect", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return h.do(r, user)
}

func (h *hubHarness) stored(app, user string) (hubConnection, error) {
	return h.hubs.connections.get(h.t.Context(), user, app)
}

func TestHubConnectAcceptsOnlyReadOnlyKeys(t *testing.T) {
	h := newHubHarness(t)
	fw := h.apps["folkweave"]
	if w := h.get("/settings/folkweave", "alice"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Connect Folkweave") ||
		!strings.Contains(w.Body.String(), fw.server.URL+"/account/api-keys") {
		t.Fatalf("settings page: %d", w.Code)
	}
	write := fw.key("alice", "read", "write")
	none := fw.key("alice")
	unknown := fw.key("alice", "read", "export")
	capital := fw.key("alice", "Read")
	twice := fw.key("alice", "read", "read")
	for name, test := range map[string]struct {
		key, message string
	}{
		"write key":        {write, "can do more than read"},
		"no permission":    {none, "cannot read your group timeline"},
		"unknown scope":    {unknown, "can do more than read"},
		"capitalized read": {capital, "cannot read your group timeline"},
		"read twice":       {twice, "can do more than read"},
		"unknown key":      {token.NewPrefixed("fwk").Full, "did not accept that key"},
		"Songstead key":    {h.keys["songstead/alice"], "That is not a Folkweave API key"},
		"garbage":          {"fwk_short", "That is not a Folkweave API key"},
	} {
		w := h.connect("folkweave", "alice", test.key)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), test.message) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
		if _, err := h.stored("folkweave", "alice"); err != errHubNotConnected {
			t.Fatalf("%s was stored", name)
		}
	}
	if w := h.connect("folkweave", "alice", h.keys["folkweave/alice"]); w.Code != http.StatusSeeOther {
		t.Fatalf("read-only key refused: %d %s", w.Code, w.Body.String())
	}
	conn, err := h.stored("folkweave", "alice")
	if err != nil || conn.key != h.keys["folkweave/alice"] || conn.username != "alice" {
		t.Fatalf("stored %+v, %v", conn, err)
	}
	if w := h.get("/settings/folkweave", "alice"); !strings.Contains(w.Body.String(), "Connected as alice") {
		t.Fatal("settings do not show the connection")
	}
	// A failed replacement keeps the working key.
	if w := h.connect("folkweave", "alice", write); w.Code != http.StatusUnprocessableEntity {
		t.Fatal("a write key replaced a read-only one")
	}
	if conn, _ := h.stored("folkweave", "alice"); conn.key != h.keys["folkweave/alice"] {
		t.Fatal("a refused replacement changed the stored key")
	}
	form := url.Values{"csrf": {token.SessionCSRF(h.cookies["alice"].Value, hubCSRFPurpose+"folkweave")}}
	r := httptest.NewRequest(http.MethodPost, hubSite+"/settings/folkweave/disconnect", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if w := h.do(r, "alice"); w.Code != http.StatusSeeOther {
		t.Fatalf("disconnect: %d", w.Code)
	}
	if _, err := h.stored("folkweave", "alice"); err != errHubNotConnected {
		t.Fatal("disconnect kept the key")
	}
}

// TestSongsteadKeysAreCheckedByTheirDocumentedRefusals covers a Songstead
// without /api/v1/me: Overlook reads one queue item and follows its 401 and
// 403 answers. When Songstead adds /api/v1/me, its scopes decide instead.
func TestSongsteadKeysAreCheckedByTheirDocumentedRefusals(t *testing.T) {
	h := newHubHarness(t)
	sg := h.apps["songstead"]
	revoked := sg.key("alice", "read")
	sg.revoked[revoked] = true
	for name, test := range map[string]struct {
		key, message string
	}{
		"no permission":   {sg.key("alice"), "cannot read your listening queue"},
		"revoked":         {revoked, "did not accept that key"},
		"Folkweave key":   {h.keys["folkweave/alice"], "That is not a Songstead API key"},
		"unknown":         {token.NewPrefixed("sgs").Full, "did not accept that key"},
		"key in the form": {"Bearer " + h.keys["songstead/alice"], "That is not a Songstead API key"},
	} {
		if w := h.connect("songstead", "alice", test.key); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), test.message) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
	}
	if w := h.connect("songstead", "alice", h.keys["songstead/alice"]); w.Code != http.StatusSeeOther {
		t.Fatalf("read-only key refused: %d %s", w.Code, w.Body.String())
	}
	if conn, err := h.stored("songstead", "alice"); err != nil || conn.username != "" {
		t.Fatalf("stored %+v, %v", conn, err)
	}
	if w := h.get("/settings/songstead", "alice"); !strings.Contains(w.Body.String(), "<h2 id=\"connected\">Connected</h2>") {
		t.Fatal("settings do not show the connection")
	}
	// A future Songstead with /api/v1/me is held to exactly ["read"].
	write := sg.key("alice", "read", "write")
	sg.override = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/v1/me" {
			return false
		}
		_, key, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"username": "alice", "scopes": sg.scopes[key]})
		return true
	}
	if w := h.connect("songstead", "alice", write); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "can do more than read") {
		t.Fatalf("a write key passed a Songstead with /api/v1/me: %d", w.Code)
	}
}

func (h *hubHarness) connectAll() {
	h.t.Helper()
	for _, app := range []string{"folkweave", "songstead", "witmoot"} {
		for _, user := range []string{"alice", "guest"} {
			if w := h.connect(app, user, h.keys[app+"/"+user]); w.Code != http.StatusSeeOther {
				h.t.Fatalf("connect %s for %s: %d %s", app, user, w.Code, w.Body.String())
			}
		}
	}
}

func jsonKeys(t *testing.T, raw any) []string {
	t.Helper()
	object, ok := raw.(map[string]any)
	if !ok {
		t.Fatalf("not an object: %v", raw)
	}
	return slices.Sorted(maps.Keys(object))
}

func TestFolkweaveWidgetContractAndPhotos(t *testing.T) {
	h := newHubHarness(t)
	h.connectAll()
	w := h.get("/api/folkweave/group", "alice")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("timeline: %d %s", w.Code, w.Body.String())
	}
	var raw map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if got := jsonKeys(t, raw); !slices.Equal(got, []string{"group", "posts", "url"}) {
		t.Fatalf("timeline keys %v", got)
	}
	posts := raw["posts"].([]any)
	if len(posts) != 3 {
		t.Fatalf("%d posts", len(posts))
	}
	if got := jsonKeys(t, posts[0]); !slices.Equal(got, []string{"author", "clips", "createdAt", "event", "kind", "mine", "photo", "photos", "replies", "text", "url", "username"}) {
		t.Fatalf("post keys %v", got)
	}
	first := posts[0].(map[string]any)
	photo := first["photo"].(map[string]any)
	if got := jsonKeys(t, photo); !slices.Equal(got, []string{"alt", "height", "thumbnail", "width"}) || photo["thumbnail"] != "/api/folkweave/group/photos/0" {
		t.Fatalf("photo %v", photo)
	}
	server := h.apps["folkweave"].server.URL
	if first["url"] != server+"/posts/40" || raw["url"] != server+"/" || raw["group"] != "The Test Folks" {
		t.Fatalf("links must come from the configured origin: %v %v", first["url"], raw["url"])
	}
	if posts[1].(map[string]any)["repostOf"] != "Bob" || first["author"] != "alice Smith" {
		t.Fatal("authors and reposts are missing")
	}
	tile := h.get("/api/folkweave/group/photos/0", "alice")
	if tile.Code != http.StatusOK || tile.Header().Get("Content-Type") != "image/jpeg" ||
		tile.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" || bytes.Contains(tile.Body.Bytes(), []byte("camera serial")) {
		t.Fatalf("photo: %d %v", tile.Code, tile.Header())
	}
	if _, err := jpeg.Decode(bytes.NewReader(tile.Body.Bytes())); err != nil {
		t.Fatal("the photo is not a JPEG")
	}
	for _, path := range []string{"/api/folkweave/group/photos/1", "/api/folkweave/group/photos/20", "/api/folkweave/group/photos/01",
		"/api/folkweave/group/photos/-1", "/api/folkweave/nothing/photos/0", "/api/folkweave/music/photos/0"} {
		if w := h.get(path, "alice"); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
	before := h.apps["folkweave"].photos.Load()
	h.get("/api/folkweave/group/photos/0", "alice")
	if h.apps["folkweave"].photos.Load() != before {
		t.Fatal("a cached photo was fetched again")
	}
}

func TestSongsteadWidgetContract(t *testing.T) {
	h := newHubHarness(t)
	h.connectAll()
	h.apps["songstead"].posts = 5
	w := h.get("/api/songstead/music", "alice")
	if w.Code != http.StatusOK {
		t.Fatalf("queue: %d %s", w.Code, w.Body.String())
	}
	var raw map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if got := jsonKeys(t, raw); !slices.Equal(got, []string{"items", "total", "url"}) {
		t.Fatalf("queue keys %v", got)
	}
	items := raw["items"].([]any)
	if len(items) != 2 || raw["total"] != float64(5) || raw["url"] != h.apps["songstead"].server.URL+"/queue" {
		t.Fatalf("queue %v", raw)
	}
	if got := jsonKeys(t, items[0]); !slices.Equal(got, []string{"artist", "link", "position", "service", "serviceName", "status", "statusName", "title"}) {
		t.Fatalf("song keys %v", got)
	}
	if items[1].(map[string]any)["statusName"] != "Listen again" {
		t.Fatal("status names are missing")
	}
}

func TestHubWidgetsShowClearErrors(t *testing.T) {
	h := newHubHarness(t)
	if w := h.get("/api/folkweave/group", "alice"); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "Connect Folkweave in Settings") {
		t.Fatalf("not connected: %d %s", w.Code, w.Body.String())
	}
	h.connectAll()
	fw, sg := h.apps["folkweave"], h.apps["songstead"]
	fw.mu.Lock()
	fw.revoked[h.keys["folkweave/alice"]] = true
	fw.mu.Unlock()
	if w := h.get("/api/folkweave/group", "alice"); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "no longer accepts your key") {
		t.Fatalf("revoked: %d %s", w.Code, w.Body.String())
	}
	sg.mu.Lock()
	sg.scopes[h.keys["songstead/alice"]] = []string{}
	sg.mu.Unlock()
	if w := h.get("/api/songstead/music", "alice"); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "can no longer read your listening queue") {
		t.Fatalf("insufficient scope: %d %s", w.Code, w.Body.String())
	}
	sg.server.Close()
	if w := h.get("/api/songstead/music", "guest"); w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "Could not reach Songstead") {
		t.Fatalf("unreachable: %d %s", w.Code, w.Body.String())
	}
	fw.override = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api/v1/timeline" {
			http.NotFound(w, r)
			return true
		}
		return false
	}
	if w := h.get("/api/folkweave/group", "guest"); w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "Update Folkweave") {
		t.Fatalf("old Folkweave: %d %s", w.Code, w.Body.String())
	}
}

func TestHubWidgetsAdversarialReplies(t *testing.T) {
	timeline := func(change func(map[string]any)) string {
		f := &fakeHubApp{posts: 3}
		reply := f.timeline("alice", 5)
		change(reply)
		raw, _ := json.Marshal(reply)
		return string(raw)
	}
	post := func(change func(map[string]any)) string {
		return timeline(func(reply map[string]any) { change(reply["posts"].([]map[string]any)[0]) })
	}
	queue := func(change func(map[string]any)) string {
		f := &fakeHubApp{posts: 3}
		reply := f.queue("alice", 2)
		change(reply)
		raw, _ := json.Marshal(reply)
		return string(raw)
	}
	song := func(change func(map[string]any)) string {
		return queue(func(reply map[string]any) { change(reply["items"].([]map[string]any)[0]) })
	}
	cases := map[string]struct{ app, contentType, body string }{
		"timeline not JSON":        {"folkweave", "text/html", "<html>"},
		"timeline broken JSON":     {"folkweave", "application/json", "{"},
		"timeline too large":       {"folkweave", "application/json", timeline(func(map[string]any) {}) + strings.Repeat(" ", hubMaxJSON)},
		"no group":                 {"folkweave", "application/json", timeline(func(r map[string]any) { delete(r, "group") })},
		"null posts":               {"folkweave", "application/json", timeline(func(r map[string]any) { r["posts"] = nil })},
		"too many posts":           {"folkweave", "application/json", timeline(func(r map[string]any) { r["posts"] = (&fakeHubApp{posts: 9}).timeline("a", 9)["posts"] })},
		"control in title":         {"folkweave", "application/json", timeline(func(r map[string]any) { r["group"] = map[string]any{"title": "Folks\x1b[31m"} })},
		"repeated post":            {"folkweave", "application/json", timeline(func(r map[string]any) { r["posts"].([]map[string]any)[1]["id"] = 40 })},
		"odd kind":                 {"folkweave", "application/json", post(func(p map[string]any) { p["kind"] = "story" })},
		"long text":                {"folkweave", "application/json", post(func(p map[string]any) { p["text"] = strings.Repeat("a", 281) })},
		"text with escape":         {"folkweave", "application/json", post(func(p map[string]any) { p["text"] = "hi\x1b]8;;evil\x07" })},
		"no time":                  {"folkweave", "application/json", post(func(p map[string]any) { delete(p, "created_at") })},
		"negative count":           {"folkweave", "application/json", post(func(p map[string]any) { p["replies"] = -1 })},
		"photo off the origin":     {"folkweave", "application/json", post(func(p map[string]any) { p["photo"].(map[string]any)["path"] = "https://evil.example/photos/x" })},
		"photo traversal":          {"folkweave", "application/json", post(func(p map[string]any) { p["photo"].(map[string]any)["path"] = "/photos/../admin" })},
		"thumbnail elsewhere":      {"folkweave", "application/json", post(func(p map[string]any) { p["photo"].(map[string]any)["thumbnail"] = "/admin?width=320" })},
		"repost_of on a post":      {"folkweave", "application/json", post(func(p map[string]any) { p["repost_of"] = "Bob" })},
		"event without time":       {"folkweave", "application/json", post(func(p map[string]any) { p["event"] = map[string]any{"title": "Picnic"} })},
		"queue missing total":      {"songstead", "application/json", queue(func(r map[string]any) { delete(r, "total") })},
		"queue wrong offset":       {"songstead", "application/json", queue(func(r map[string]any) { r["offset"] = 5 })},
		"queue wrong limit":        {"songstead", "application/json", queue(func(r map[string]any) { r["limit"] = 50 })},
		"queue next elsewhere":     {"songstead", "application/json", queue(func(r map[string]any) { r["next"] = "https://evil.example/" })},
		"queue next at the end":    {"songstead", "application/json", queue(func(r map[string]any) { r["total"] = 2 })},
		"song out of order":        {"songstead", "application/json", song(func(s map[string]any) { s["position"] = 7 })},
		"queue redirect elsewhere": {"songstead", "redirect", "https://evil.example/api/v1/queue"},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHubHarness(t)
			h.connectAll()
			fake := h.apps[test.app]
			fake.override = func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/api/v1/timeline" && r.URL.Path != "/api/v1/queue" {
					return false
				}
				if test.contentType == "redirect" {
					http.Redirect(w, r, test.body, http.StatusFound)
					return true
				}
				w.Header().Set("Content-Type", test.contentType)
				_, _ = w.Write([]byte(test.body))
				return true
			}
			path := map[string]string{"folkweave": "/api/folkweave/group", "songstead": "/api/songstead/music"}[test.app]
			if w := h.get(path, "alice"); w.Code != http.StatusBadGateway {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestHubPhotosAreCheckedAndReencoded(t *testing.T) {
	for name, test := range map[string]struct {
		contentType string
		body        []byte
	}{
		"PNG declared":    {"image/png", testJPEG(t, 4, 4, nil)},
		"HTML":            {"text/html", []byte("<script>alert(1)</script>")},
		"not an image":    {"image/jpeg", []byte("GIF89a")},
		"huge dimensions": {"image/jpeg", testJPEG(t, 2049, 2, nil)},
		"too large":       {"image/jpeg", bytes.Repeat([]byte{0xff}, imvaultMaxTileBytes+1)},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHubHarness(t)
			h.connectAll()
			h.apps["folkweave"].override = func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.HasPrefix(r.URL.Path, "/photos/") {
					return false
				}
				w.Header().Set("Content-Type", test.contentType)
				_, _ = w.Write(test.body)
				return true
			}
			if w := h.get("/api/folkweave/group/photos/0", "alice"); w.Code != http.StatusBadGateway {
				t.Fatalf("%d", w.Code)
			}
		})
	}
}

func TestHubAccountsNeverSeeEachOthersData(t *testing.T) {
	h := newHubHarness(t)
	h.connectAll()
	for _, user := range []string{"alice", "guest"} {
		other := map[string]string{"alice": "guest", "guest": "alice"}[user]
		for _, path := range []string{"/api/folkweave/group", "/api/songstead/music", "/api/witmoot/forum"} {
			body := h.get(path, user).Body.String()
			if !strings.Contains(body, user+" ") || strings.Contains(body, other+" ") {
				t.Fatalf("%s at %s saw the wrong account: %s", user, path, body)
			}
		}
	}
	if w := h.get("/api/folkweave/group", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("signed out: %d", w.Code)
	}
}

func TestHubWidgetsStayOffTheSharedPage(t *testing.T) {
	for _, kind := range []string{"folkweave", "songstead", "witmoot"} {
		if sharedWidgetKind(kind) {
			t.Fatalf("%s may go on the shared page", kind)
		}
		if err := validateSharedWidget(Widget{ID: "x", Kind: kind, Title: "X", Limit: 3}); err == nil {
			t.Fatalf("the shared page accepted %s", kind)
		}
	}
	page := Page{ID: "shared", shared: true, Widgets: []Widget{{ID: "group", Kind: "folkweave", Title: "Group", Limit: 3}}}
	if _, status, _ := personalWidget(Dashboard{Pages: []Page{page}}, "group", "folkweave"); status != http.StatusForbidden {
		t.Fatal("a shared folkweave widget served photos")
	}
	h := newHubHarness(t)
	got := h.service.readWidget(t.Context(), viewer{key: "alice", Store: h.accounts.users["alice"].store}, Dashboard{}, page, page.Widgets[0], time.Now())
	if got.status != http.StatusForbidden {
		t.Fatalf("shared read: %d", got.status)
	}
}

func TestHubSettingsRequireIntentAndSignIn(t *testing.T) {
	h := newHubHarness(t)
	for _, app := range []string{"folkweave", "songstead", "witmoot"} {
		bad := url.Values{"csrf": {token.SessionCSRF(h.cookies["guest"].Value, hubCSRFPurpose+app)}, "key": {h.keys[app+"/alice"]}}
		r := httptest.NewRequest(http.MethodPost, hubSite+"/settings/"+app+"/connect", strings.NewReader(bad.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if w := h.do(r, "alice"); w.Code != http.StatusForbidden {
			t.Fatalf("%s accepted another session's CSRF: %d", app, w.Code)
		}
		other := map[string]string{"folkweave": "songstead", "songstead": "witmoot", "witmoot": "folkweave"}[app]
		cross := url.Values{"csrf": {token.SessionCSRF(h.cookies["alice"].Value, hubCSRFPurpose+other)}, "key": {h.keys[app+"/alice"]}}
		r = httptest.NewRequest(http.MethodPost, hubSite+"/settings/"+app+"/connect", strings.NewReader(cross.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if w := h.do(r, "alice"); w.Code != http.StatusForbidden {
			t.Fatalf("%s accepted the other app's CSRF: %d", app, w.Code)
		}
		if w := h.get("/settings/"+app, ""); w.Code != http.StatusSeeOther {
			t.Fatalf("%s settings signed out: %d", app, w.Code)
		}
		if w := h.connect(app, "alice", h.keys[app+"/alice"]+"\n"+h.keys[app+"/alice"]); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s accepted two keys in one: %d", app, w.Code)
		}
	}
}

func TestHubRoutesExist(t *testing.T) {
	h := newHubHarness(t)
	h.connectAll()
	for _, test := range []struct {
		method, path string
		status       int
	}{
		{http.MethodGet, "/settings/folkweave", 200},
		{http.MethodGet, "/settings/songstead", 200},
		{http.MethodPost, "/settings/folkweave/connect", 403},
		{http.MethodPost, "/settings/songstead/disconnect", 403},
		{http.MethodGet, "/api/folkweave/group", 200},
		{http.MethodGet, "/api/songstead/music", 200},
		{http.MethodGet, "/api/folkweave/group/photos/0", 200},
		{http.MethodGet, "/settings/witmoot", 200},
		{http.MethodPost, "/settings/witmoot/connect", 403},
		{http.MethodGet, "/api/witmoot/forum", 200},
		{http.MethodGet, "/api/witmoot/group", 404},
		{http.MethodGet, "/api/folkweave/missing", 404},
		{http.MethodDelete, "/api/folkweave/group", 405},
		{http.MethodPut, "/settings/songstead", 405},
	} {
		w := h.do(httptest.NewRequest(test.method, hubSite+test.path, nil), "alice")
		if w.Code != test.status {
			t.Errorf("%s %s: %d, want %d", test.method, test.path, w.Code, test.status)
		}
	}
	// Without the apps configured, the routes exist and answer 404.
	bare := NewService(h.accounts.users["alice"].store, Config{Accounts: h.accounts})
	for _, path := range []string{"/settings/folkweave", "/api/songstead/music"} {
		r := httptest.NewRequest(http.MethodGet, hubSite+path, nil)
		r.AddCookie(h.cookies["alice"])
		w := httptest.NewRecorder()
		bare.ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s without the app: %d", path, w.Code)
		}
	}
	home := h.get("/", "alice").Body.String()
	if !strings.Contains(home, `data-hubs="folkweave songstead witmoot"`) {
		t.Fatal("the dashboard does not offer the hub widgets")
	}
}

func TestHubReadsAreCachedAndShared(t *testing.T) {
	h := newHubHarness(t)
	h.connectAll()
	fw := h.apps["folkweave"]
	release := make(chan struct{})
	var started atomic.Int32
	fw.override = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api/v1/timeline" {
			started.Add(1)
			<-release
		}
		return false
	}
	before := fw.calls.Load()
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if w := h.get("/api/folkweave/group", "alice"); w.Code != http.StatusOK {
				t.Errorf("concurrent read: %d", w.Code)
			}
		})
	}
	for started.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	if got := fw.calls.Load() - before; got != 1 {
		t.Fatalf("16 concurrent reads made %d requests", got)
	}
	h.get("/api/folkweave/group", "alice")
	if got := fw.calls.Load() - before; got != 1 {
		t.Fatalf("a cached timeline was fetched again (%d requests)", got)
	}
	client := h.hubs.client("folkweave")
	client.cache.now = func() time.Time { return time.Now().Add(hubTTL + time.Second) }
	h.get("/api/folkweave/group", "alice")
	if got := fw.calls.Load() - before; got != 2 {
		t.Fatalf("an expired timeline was not fetched again (%d requests)", got)
	}
}

func TestHubClientIgnoresProxiesAndRedirects(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	h := newHubHarness(t)
	h.connectAll()
	if w := h.get("/api/songstead/music", "alice"); w.Code != http.StatusOK {
		t.Fatalf("the client used a proxy: %d", w.Code)
	}
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere.Add(1)
		if r.Header.Get("Authorization") != "" {
			t.Error("a key reached another host")
		}
	}))
	defer other.Close()
	h.apps["folkweave"].override = func(w http.ResponseWriter, r *http.Request) bool {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
		return true
	}
	if w := h.get("/api/folkweave/group", "guest"); w.Code != http.StatusBadGateway || elsewhere.Load() != 0 {
		t.Fatalf("a redirect was followed: %d, %d requests elsewhere", w.Code, elsewhere.Load())
	}
}

func TestNewHubsChecksTheConfiguredOrigins(t *testing.T) {
	settings := openTestSettings(t, t.TempDir())
	if hubs, err := NewHubs(nil, settings.HubConnections(), connect.ThisMachine); hubs != nil || err != nil {
		t.Fatal("hubs without apps")
	}
	if hubs, err := NewHubs([]suite.App{{ID: "folkweave", URL: "https://people.example"}}, nil, connect.ThisMachine); hubs != nil || err != nil {
		t.Fatal("hubs without a database")
	}
	hubs, err := NewHubs([]suite.App{
		{ID: "folkweave", URL: "http://people.example"},
		{ID: "songstead", URL: "https://music.example/songs"},
	}, settings.HubConnections(), connect.ThisMachine)
	if err == nil || !strings.Contains(err.Error(), "Folkweave address must use HTTPS") || hubs.client("folkweave") != nil || hubs.client("songstead") == nil {
		t.Fatalf("cleartext Folkweave: %v", err)
	}
	if transport := hubs.client("songstead").client.Transport.(*http.Transport); transport.Proxy != nil || transport.MaxResponseHeaderBytes != 64<<10 {
		t.Fatal("the client may use a proxy or read unbounded headers")
	}
	if got := hubs.client("songstead").base.JoinPath("queue").String(); got != "https://music.example/songs/queue" {
		t.Fatalf("path prefix lost: %s", got)
	}
	for _, address := range []string{"http://127.0.0.1:8080", "http://[::1]:9"} {
		if hubs, err := NewHubs([]suite.App{{ID: "folkweave", URL: address}}, settings.HubConnections(), connect.ThisMachine); err != nil || hubs.client("folkweave") == nil {
			t.Fatalf("loopback %s: %v", address, err)
		}
	}
	if hubs, err := NewHubs([]suite.App{{ID: "songstead", URL: "https://music.example/?x=1"}}, settings.HubConnections(), connect.ThisMachine); hubs != nil || err == nil {
		t.Fatal("an address with a query was accepted")
	}
}

func TestHubKeysNeverReachTheLogs(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(previous)
	h := newHubHarness(t)
	h.connectAll()
	h.apps["folkweave"].server.Close()
	h.get("/api/folkweave/group", "alice")
	h.connect("folkweave", "alice", h.keys["folkweave/guest"])
	for _, secret := range h.secrets {
		if strings.Contains(logs.String(), secret) {
			t.Fatal("a key reached the logs")
		}
	}
}

func TestHubConnectionSchema(t *testing.T) {
	settings := openTestSettings(t, t.TempDir())
	insert := func(account, app, key, username string, at int64) error {
		_, err := settings.db.Exec("INSERT INTO hub_connections(account_key,app,api_key,username,connected_at) VALUES(?,?,?,?,?)", account, app, key, username, at)
		return err
	}
	fwk, sgs := token.NewPrefixed("fwk").Full, token.NewPrefixed("sgs").Full
	if err := insert("alice", "folkweave", fwk, "alice", 1); err != nil {
		t.Fatal(err)
	}
	if err := insert("alice", "songstead", sgs, "", 1); err != nil {
		t.Fatalf("an empty Songstead username was refused: %v", err)
	}
	if err := insert("alice", "folkweave", token.NewPrefixed("fwk").Full, "alice", 1); err == nil {
		t.Fatal("two Folkweave keys for one account")
	}
	for name, row := range map[string][]any{
		"unknown app":       {"b", "imvault", fwk, "bob", int64(1)},
		"wrong scheme":      {"b", "folkweave", sgs, "bob", int64(1)},
		"Songstead as fwk":  {"b", "songstead", fwk, "bob", int64(1)},
		"short key":         {"b", "folkweave", fwk[:48], "bob", int64(1)},
		"uppercase key":     {"b", "folkweave", "fwk_" + strings.ToUpper(fwk[4:]), "bob", int64(1)},
		"misplaced divider": {"b", "folkweave", fwk[:16] + "a" + fwk[17:], "bob", int64(1)},
		"NUL in key":        {"b", "folkweave", fwk[:20] + "\x00" + fwk[21:], "bob", int64(1)},
		"blank username":    {"b", "folkweave", fwk, "  ", int64(1)},
		"long username":     {"b", "folkweave", fwk, strings.Repeat("é", 129), int64(1)},
		"empty account":     {"", "folkweave", fwk, "bob", int64(1)},
		"no time":           {"b", "folkweave", fwk, "bob", int64(0)},
	} {
		if err := insert(row[0].(string), row[1].(string), row[2].(string), row[3].(string), row[4].(int64)); err == nil {
			t.Errorf("%s was stored", name)
		}
	}
}

func TestHubSettingsUpgradeFromVersionThree(t *testing.T) {
	dir := t.TempDir()
	settings := openTestSettings(t, dir)
	if err := settings.ImvaultConnections().save(t.Context(), "owner", imvaultConnection{key: token.NewPrefixed("imv").Full, username: "me"}); err != nil {
		t.Fatal(err)
	}
	if _, err := settings.db.Exec("DROP TABLE app_addresses; DROP TABLE tidings_connections; DROP TABLE today_visits; DROP TABLE hub_connections; PRAGMA user_version = 3"); err != nil {
		t.Fatal(err)
	}
	_ = settings.Close()
	upgraded := openTestSettings(t, dir)
	var version int
	if err := upgraded.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != settingsVersion {
		t.Fatalf("version %d: %v", version, err)
	}
	if _, err := upgraded.ImvaultConnections().get(t.Context(), "owner"); err != nil {
		t.Fatalf("the upgrade lost the Imvault key: %v", err)
	}
	if err := upgraded.HubConnections().save(t.Context(), "owner", "folkweave", hubConnection{key: token.NewPrefixed("fwk").Full, username: "me"}); err != nil {
		t.Fatalf("upgraded database refused a connection: %v", err)
	}
}

func TestHubSettingsUpgradeRollsBack(t *testing.T) {
	dir := t.TempDir()
	settings := openTestSettings(t, dir)
	if _, err := settings.db.Exec("DROP TABLE app_addresses; DROP TABLE tidings_connections; DROP TABLE today_visits; DROP TABLE hub_connections; CREATE VIEW hub_connections AS SELECT 1; PRAGMA user_version = 3"); err != nil {
		t.Fatal(err)
	}
	_ = settings.Close()
	if s, err := OpenSettings(t.Context(), dir); err == nil {
		_ = s.Close()
		t.Fatal("a failed upgrade was reported as successful")
	}
	db, err := openDashboardDB(dir, settingsFile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 3 {
		t.Fatalf("a failed upgrade moved the version to %d: %v", version, err)
	}
}

func TestValidateHubWidgets(t *testing.T) {
	for _, test := range []struct {
		kind  string
		limit int
		ok    bool
	}{
		{"folkweave", 1, true}, {"folkweave", 20, true}, {"folkweave", 0, false}, {"folkweave", 21, false}, {"folkweave", -3, false},
		{"songstead", 1, true}, {"songstead", 20, true}, {"songstead", 0, false}, {"songstead", 21, false},
	} {
		d := initial(nil)
		d.Pages[0].Widgets = append(d.Pages[0].Widgets, Widget{ID: "hub", Kind: test.kind, Title: "Hub", Limit: test.limit})
		if err := validate(d); (err == nil) != test.ok {
			t.Errorf("%s limit %d: %v", test.kind, test.limit, err)
		}
	}
	d := initial(nil)
	d.Pages[0].Widgets = append(d.Pages[0].Widgets, Widget{ID: "hub", Kind: "folkweave", Title: "Hub", NeedsSetup: true})
	if err := validate(d); err != nil {
		t.Fatalf("a template slot was refused: %v", err)
	}
}

func TestHubScopeProblemPropertyExactlyRead(t *testing.T) {
	client := &hubClient{app: folkweaveHub}
	property := func(scopes []string) bool {
		return (client.scopeProblem(scopes) == "") == (len(scopes) == 1 && scopes[0] == "read")
	}
	if err := quick.Check(property, nil); err != nil {
		t.Fatal(err)
	}
	for _, scopes := range [][]string{{"read"}, {"read", "write"}, {}, nil, {"write"}} {
		if (client.scopeProblem(scopes) == "") != slices.Equal(scopes, []string{"read"}) {
			t.Errorf("%v", scopes)
		}
	}
}

func TestHubTerminalLinesStayPlain(t *testing.T) {
	property := func(group, author, text, title, artist string, replies uint8) bool {
		// Publisher text may carry terminal escapes and controls.
		group, author, text, title, artist = "\x1b[2J"+group, author+"\x07", "\x1b]8;;evil\x07"+text, title+"\r\x00", "\u0085"+artist
		timeline := folkweaveTimeline{Group: group, URL: "https://people.example/", Posts: []folkweavePost{{
			URL: "https://people.example/posts/1", Author: author, Text: text, Replies: int(replies), Created: time.Unix(0, 0).UTC(),
			Event: &folkweaveEvent{Title: title, StartsAt: time.Unix(0, 0).UTC()}, RepostOf: artist,
		}}}
		queue := songsteadQueue{Total: 3, URL: "https://music.example/queue", Items: []songsteadSong{{
			Position: 1, Title: title, Artist: artist, ServiceName: author, Link: "https://example.org/", StatusName: "Listen later"}}}
		for _, out := range []string{folkweaveLines(timeline), songsteadLines(queue)} {
			if strings.ContainsFunc(out, func(r rune) bool { return r != '\n' && (r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0)) }) {
				return false
			}
		}
		return true
	}
	if err := quick.Check(property, nil); err != nil {
		t.Fatal(err)
	}
}

func TestHubWidgetsInTheTerminal(t *testing.T) {
	h := newHubHarness(t)
	h.connectAll()
	h.apps["songstead"].posts = 4
	if !strings.Contains(h.service.sshView(t, "alice"), "The Test Folks") {
		t.Fatal("the SSH dashboard leaves out the timeline")
	}
	v := viewer{key: "alice", Store: h.accounts.users["alice"].store, Name: "alice"}
	d := h.service.viewDashboard(v)
	view := terminalStyle{width: 200}.page(h.service.readPage(t.Context(), v, d, d.Pages[0]))
	for _, want := range []string{"The Test Folks", "alice Smith: alice post 0", "Event: Picnic", "2 photos", "alice Smith reposted Bob",
		"4 songs in your listening queue", "1. alice song 0 – Sigur Rós (YouTube) [Listen later]", "[Listen again]", "2 more in Songstead"} {
		if !strings.Contains(view, want) {
			t.Errorf("SSH view lacks %q", want)
		}
	}
	for _, format := range []string{"text", "json", "ansi"} {
		r := httptest.NewRequest(http.MethodGet, hubSite+"/terminal/widgets/group?format="+format, nil)
		w := h.do(r, "alice")
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "The Test Folks") {
			t.Errorf("terminal %s: %d", format, w.Code)
		}
	}
}

func TestTodayReadsPastTheCache(t *testing.T) {
	h := newHubHarness(t)
	h.connectAll()
	for app, widget := range map[string]string{"folkweave": "group", "songstead": "music", "witmoot": "forum"} {
		path := "/api/" + app + "/"
		h.get(path+todayID, "alice")
		before := h.apps[app].calls.Load()
		for range 2 {
			if w := h.get(path+todayID, "alice"); w.Code != http.StatusOK {
				t.Fatalf("%s: %d %s", app, w.Code, w.Body)
			}
		}
		if got := h.apps[app].calls.Load() - before; got != 2 {
			t.Errorf("%s: Today asked %d times, want 2", app, got)
		}
		if w := h.get(path+widget, "alice"); w.Code != http.StatusOK {
			continue // no such widget in the fixture
		}
		before = h.apps[app].calls.Load()
		h.get(path+widget, "alice")
		if got := h.apps[app].calls.Load() - before; got != 0 {
			t.Errorf("%s: a widget on a page skipped its cache", app)
		}
	}
}

func TestOnlyYourOwnPostsAreMine(t *testing.T) {
	h := newHubHarness(t)
	h.connectAll()
	h.apps["folkweave"].override = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/v1/timeline" {
			return false
		}
		reply := h.apps["folkweave"].timeline("alice", 3)
		for i, name := range []string{"ALICE", "alice2", "bob"} {
			post := reply["posts"].([]map[string]any)[i]
			post["author"] = map[string]any{"id": i + 1, "name": "alice", "username": name}
			post["text"] = "See https://nas.local/s/shr_secret"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reply)
		return true
	}
	w := h.get("/api/folkweave/"+todayID, "alice")
	var got folkweaveTimeline
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.Posts) != 3 {
		t.Fatalf("%v %d %s", err, w.Code, w.Body)
	}
	if !got.Posts[0].Mine || got.Posts[1].Mine || got.Posts[2].Mine {
		t.Errorf("the wrong posts are the reader's own: %+v", got.Posts)
	}
	if strings.Contains(w.Body.String(), "shr_") || got.Posts[2].Text != "See nas.local" {
		t.Errorf("a share link's key reached the page: %s", w.Body)
	}
}

func TestShortLinksKeepsShareKeysOut(t *testing.T) {
	for text, want := range map[string]string{
		"Album: https://nas.local:8443/s/shr_secret.":           "Album: nas.local.",
		"(HTTP://10.0.0.4/s/shr_secret) and\nhttps://a.example": "(10.0.0.4) and\na.example",
		"cut https://photos.example/s/shr_sec…":                 "cut photos.example…",
		"https://user:pw@h.example/x":                           "h.example",
		"https://%zz/s/shr_secret":                              "link",
		"http://":                                               "http://",
		"No links, just 1:2 // and http":                        "No links, just 1:2 // and http",
	} {
		if got := shortLinks(text); got != want {
			t.Errorf("%q became %q, want %q", text, got, want)
		}
	}
}

func FuzzShortLinks(f *testing.F) {
	f.Add("see https://a.example/s/shr_x")
	f.Fuzz(func(t *testing.T, text string) {
		if got := shortLinks("https://h.example/s/shr_KEY " + text); strings.Contains(got, "shr_KEY") && !strings.Contains(text, "shr_KEY") {
			t.Errorf("%q kept the key: %q", text, got)
		}
	})
}
