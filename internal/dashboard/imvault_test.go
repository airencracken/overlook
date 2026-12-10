// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/airencracken/comfylib/suite"
	"github.com/airencracken/comfylib/token"
)

const imvaultSite = "https://overlook.example"

// fakeImvault answers like Imvault's API for the keys it knows.
type fakeImvault struct {
	t      *testing.T
	mu     sync.Mutex
	scopes map[string][]string // key -> scopes; nil slice means an Imvault without scopes
	users  map[string]string   // key -> username
	files  int                 // photos in the album and on this day
	calls  atomic.Int32
	tiles  atomic.Int32
	seen   []string // the keys presented, in order
	hosts  map[string]int
	// reply replaces the answer for a path when set.
	reply func(r *http.Request) *http.Response
	tile  []byte
}

func testJPEG(t testing.TB, width, height int, extra []byte) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for x := range width {
		for y := range height {
			img.Set(x, y, color.RGBA{uint8(x * 20), uint8(y * 30), 90, 255})
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, nil); err != nil {
		t.Fatal(err)
	}
	raw := out.Bytes()
	if extra == nil {
		return raw
	}
	// A comment segment right after the start marker, the way cameras and
	// editors add metadata, plus trailing bytes after the end marker.
	segment := append([]byte{0xFF, 0xFE, byte((len(extra) + 2) >> 8), byte(len(extra) + 2)}, extra...)
	withComment := append(append(append([]byte{}, raw[:2]...), segment...), raw[2:]...)
	return append(withComment, []byte("trailing "+string(extra))...)
}

func respond(r *http.Request, status int, contentType, body string) *http.Response {
	header := http.Header{}
	if contentType != "" {
		header.Set("Content-Type", contentType)
	}
	return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: r, ContentLength: int64(len(body))}
}

func (f *fakeImvault) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	if f.hosts == nil {
		f.hosts = map[string]int{}
	}
	f.hosts[r.URL.Host]++
	key, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	f.seen = append(f.seen, key)
	scopes, known := f.scopes[key]
	user, files, reply, tile := f.users[key], f.files, f.reply, f.tile
	f.mu.Unlock()
	if r.Header.Get("Cookie") != "" || r.Header.Get("Referer") != "" || r.Method != http.MethodGet {
		f.t.Error("Imvault request carried browser credentials or the wrong method")
	}
	if r.URL.Host != "photos.example" {
		f.t.Errorf("Overlook contacted %s, which is not the configured Imvault", r.URL.Host)
		return respond(r, http.StatusOK, "application/json", `{}`), nil
	}
	if reply != nil {
		if response := reply(r); response != nil {
			return response, nil
		}
	}
	if !known {
		return respond(r, http.StatusUnauthorized, "application/json", `{"error":"invalid API key"}`), nil
	}
	thumb := func(i int) string {
		return fmt.Sprintf("https://photos.example/vault/f/%s/thumb?v=0123456789abcdef", fileID(user, i))
	}
	switch {
	case r.URL.Path == "/vault/api/v1/me":
		f.calls.Add(1)
		body := map[string]any{"id": 1, "username": user}
		if scopes != nil {
			body["scopes"] = scopes
		}
		raw, _ := json.Marshal(body)
		return respond(r, http.StatusOK, "application/json; charset=utf-8", string(raw)), nil
	case r.URL.Path == "/vault/api/v1/albums/summer-2026/collage":
		f.calls.Add(1)
		var tiles []string
		for i := range min(files, 4) {
			tiles = append(tiles, `{"thumb_url":"`+thumb(i)+`"}`)
		}
		return respond(r, http.StatusOK, "application/json", fmt.Sprintf(`{"title":"%s summer","slug":"summer-2026","file_count":%d,"more":%d,"tiles":[%s]}`,
			user, files, max(files-4, 0), strings.Join(tiles, ","))), nil
	case strings.HasPrefix(r.URL.Path, "/vault/api/v1/albums/"):
		f.calls.Add(1)
		return respond(r, http.StatusNotFound, "application/json", `{"error":"album not found"}`), nil
	case r.URL.Path == "/vault/api/v1/on-this-day":
		f.calls.Add(1)
		var items []string
		for i := range files {
			items = append(items, fmt.Sprintf(`{"id":"%s","taken_at":"2024-12-09T10:00:00","years_ago":%d,"thumb_url":"%s"}`, fileID(user, i), 1+i%2*2, thumb(i)))
		}
		return respond(r, http.StatusOK, "application/json", `{"enabled":true,"date":"2026-12-09","items":[`+strings.Join(items, ",")+`]}`), nil
	case strings.HasPrefix(r.URL.Path, "/vault/f/") && strings.HasSuffix(r.URL.Path, "/thumb"):
		f.tiles.Add(1)
		if !strings.HasPrefix(r.URL.Path, "/vault/f/file") {
			return respond(r, http.StatusNotFound, "text/plain", "not found"), nil
		}
		if tile == nil {
			// Both accounts see the same file IDs, but each account's photo
			// has its own width, so a tile served to the wrong account shows.
			tile = testJPEG(f.t, tileWidth[user], 6, []byte(user+" GPS 51.5N"))
		}
		return respond(r, http.StatusOK, "image/jpeg", string(tile)), nil
	}
	return respond(r, http.StatusNotFound, "application/json", `{"error":"not found"}`), nil
}

var tileWidth = map[string]int{"alice": 9, "guest": 7}

// fileID is the same for every account, as it would be for a photo two people
// can both see, so caches must keep accounts apart by key.
func fileID(_ string, i int) string {
	return fmt.Sprintf("file%08d", i)
}

type imvaultHarness struct {
	t        *testing.T
	service  *Service
	imvault  *Imvault
	upstream *fakeImvault
	accounts *Accounts
	cookies  map[string]*http.Cookie
	read     map[string]string // username -> a read-only key
	full     string            // a key that can also upload and write
}

func newImvaultHarness(t *testing.T) *imvaultHarness {
	t.Helper()
	h := &imvaultHarness{t: t, cookies: map[string]*http.Cookie{}, read: map[string]string{}}
	h.accounts = &Accounts{users: map[string]account{}, sessions: make(map[string]accountSession)}
	for _, name := range []string{"alice", "guest"} {
		store := terminalStore(t, name+" notes")
		data := store.Snapshot()
		data.Pages[0].Widgets = append(data.Pages[0].Widgets,
			Widget{ID: "pics", Kind: "imvault", Title: "Summer", Mode: "album", Album: "summer-2026"},
			Widget{ID: "memories", Kind: "imvault", Title: "Memories", Mode: "on-this-day"},
			Widget{ID: "lost", Kind: "imvault", Title: "Lost", Mode: "album", Album: "nobodys-album"})
		if _, err := store.Save(data); err != nil {
			t.Fatal(err)
		}
		h.accounts.users[name] = account{key: name, store: store}
	}
	h.upstream = &fakeImvault{t: t, files: 5, scopes: map[string][]string{}, users: map[string]string{}}
	for _, name := range []string{"alice", "guest"} {
		key := token.NewPrefixed("imv").Full
		h.read[name] = key
		h.upstream.scopes[key], h.upstream.users[key] = []string{"read"}, name
	}
	h.full = token.NewPrefixed("imv").Full
	h.upstream.scopes[h.full], h.upstream.users[h.full] = []string{"read", "upload", "write"}, "alice"
	settings := openTestSettings(t, t.TempDir())
	imvault, err := NewImvault([]suite.App{{ID: "imvault", URL: "https://photos.example/vault"}}, settings.ImvaultConnections())
	if err != nil || imvault == nil {
		t.Fatalf("NewImvault: %v", err)
	}
	imvault.client.Transport = h.upstream
	h.imvault = imvault
	h.service = NewService(h.accounts.users["alice"].store, Config{Accounts: h.accounts, Imvault: imvault})
	for _, name := range []string{"alice", "guest"} {
		w := httptest.NewRecorder()
		if !h.accounts.issue(w, httptest.NewRequest(http.MethodGet, imvaultSite+"/", nil), name) {
			t.Fatal("could not issue a session")
		}
		h.cookies[name] = w.Result().Cookies()[0]
	}
	return h
}

func (h *imvaultHarness) secrets() []string {
	all := []string{h.full}
	for _, key := range h.read {
		all = append(all, key)
	}
	return all
}

func (h *imvaultHarness) do(r *http.Request, user string) *httptest.ResponseRecorder {
	h.t.Helper()
	if user != "" {
		r.AddCookie(h.cookies[user])
	}
	w := httptest.NewRecorder()
	h.service.ServeHTTP(w, r)
	for _, secret := range h.secrets() {
		if strings.Contains(w.Body.String(), secret) || strings.Contains(fmt.Sprint(w.Header()), secret) {
			h.t.Fatalf("%s %s exposed an Imvault key", r.Method, r.URL.Path)
		}
	}
	return w
}

func (h *imvaultHarness) get(path, user string) *httptest.ResponseRecorder {
	h.t.Helper()
	return h.do(httptest.NewRequest(http.MethodGet, imvaultSite+path, nil), user)
}

func (h *imvaultHarness) post(path, user string, form url.Values) *httptest.ResponseRecorder {
	h.t.Helper()
	r := httptest.NewRequest(http.MethodPost, imvaultSite+path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return h.do(r, user)
}

func (h *imvaultHarness) connect(user, key string) *httptest.ResponseRecorder {
	h.t.Helper()
	return h.post("/settings/imvault/connect", user, url.Values{
		"csrf": {token.SessionCSRF(h.cookies[user].Value, imvaultCSRFPurpose)}, "key": {key}})
}

func TestImvaultConnectAcceptsOnlyReadOnlyKeys(t *testing.T) {
	h := newImvaultHarness(t)
	if w := h.get("/settings/imvault", "alice"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Connect Imvault") ||
		!strings.Contains(w.Body.String(), "https://photos.example/vault/settings/api-keys") {
		t.Fatalf("settings page: %d", w.Code)
	}
	noScopes := token.NewPrefixed("imv").Full
	uploadOnly := token.NewPrefixed("imv").Full
	readUpload := token.NewPrefixed("imv").Full
	odd := token.NewPrefixed("imv").Full
	h.upstream.mu.Lock()
	h.upstream.scopes[noScopes], h.upstream.users[noScopes] = nil, "alice"
	h.upstream.scopes[uploadOnly], h.upstream.users[uploadOnly] = []string{"upload"}, "alice"
	h.upstream.scopes[readUpload], h.upstream.users[readUpload] = []string{"read", "upload"}, "alice"
	h.upstream.scopes[odd], h.upstream.users[odd] = []string{"admin", "read"}, "alice"
	h.upstream.mu.Unlock()
	for _, refused := range []struct {
		name, key, says string
	}{
		{"full access", h.full, "can also change or delete your photos and albums and upload photos"},
		{"read and upload", readUpload, "can also upload photos. Overlook only shows your photos"},
		{"upload only", uploadOnly, "cannot view your photos"},
		{"unknown scope", odd, "use a permission Overlook does not know"},
		{"no scopes reported", noScopes, "does not report what its keys may do"},
		{"revoked", token.NewPrefixed("imv").Full, "did not accept that key"},
	} {
		w := h.connect("alice", refused.key)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), refused.says) ||
			!strings.Contains(w.Body.String(), "Connect Imvault") {
			t.Errorf("%s: %d %q", refused.name, w.Code, w.Body.String())
		}
	}
	if _, err := h.imvault.connections.get(t.Context(), "alice"); err != errImvaultNotConnected {
		t.Fatalf("a refused key was stored: %v", err)
	}
	// Spaces around a pasted key are fine.
	if w := h.connect("alice", "  "+h.read["alice"]+"\n"); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/settings/imvault" {
		t.Fatalf("read-only key: %d %s", w.Code, w.Body.String())
	}
	page := h.get("/settings/imvault", "alice").Body.String()
	if !strings.Contains(page, "Connected as alice") || !strings.Contains(page, "Replace key") {
		t.Fatal("the settings page does not show the connection")
	}
	if w := h.get("/settings/imvault", "guest"); strings.Contains(w.Body.String(), "Connected as") {
		t.Fatal("another account sees alice's connection")
	}
	// The key stays out of the dashboard document and its export.
	for _, path := range []string{"/api/dashboard", "/api/export", "/", "/terminal?format=json"} {
		if w := h.get(path, "alice"); w.Code != http.StatusOK {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
	w := h.post("/settings/imvault/disconnect", "alice", url.Values{"csrf": {token.SessionCSRF(h.cookies["alice"].Value, imvaultCSRFPurpose)}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("disconnect: %d", w.Code)
	}
	if w := h.get("/api/imvault/pics", "alice"); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "Connect Imvault in Settings") {
		t.Fatalf("a disconnected widget still reads photos: %d %s", w.Code, w.Body.String())
	}
}

func TestImvaultRefusesForgedKeysWithoutContactingImvault(t *testing.T) {
	h := newImvaultHarness(t)
	valid := h.read["alice"]
	for _, key := range []string{
		"", "imv_", "imv_short_key", "tds_" + strings.Repeat("a", 64), strings.ToUpper(valid),
		strings.Replace(valid, "imv_", "imx_", 1), valid + "0", valid[:len(valid)-1], valid[:20] + " " + valid[21:],
		valid[:20] + "\x00" + valid[21:], valid[:10] + "é" + valid[12:], valid + "_extra", "Bearer " + valid,
		strings.Repeat("imv_", 40), "imv_" + strings.Repeat("A", 12) + "_" + strings.Repeat("b", 32),
		"imv_" + strings.Repeat("a", 12) + "-" + strings.Repeat("b", 32),
	} {
		before := h.upstream.calls.Load() + int32(len(h.upstream.seen))
		w := h.connect("alice", key)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "is not an Imvault API key") {
			t.Errorf("forged key %q: %d", key, w.Code)
		}
		if strings.Contains(w.Body.String(), key) && key != "" && key != "imv_" {
			t.Errorf("the page repeated the rejected key %q", key)
		}
		if after := h.upstream.calls.Load() + int32(len(h.upstream.seen)); after != before {
			t.Errorf("a malformed key %q was sent to Imvault", key)
		}
	}
	// Two key fields are refused rather than guessed between.
	form := url.Values{"csrf": {token.SessionCSRF(h.cookies["alice"].Value, imvaultCSRFPurpose)}, "key": {valid, h.full}}
	if w := h.post("/settings/imvault/connect", "alice", form); w.Code != http.StatusBadRequest {
		t.Fatalf("repeated key field: %d", w.Code)
	}
}

func TestImvaultSettingsRequireIntentAndSignIn(t *testing.T) {
	h := newImvaultHarness(t)
	good := url.Values{"csrf": {token.SessionCSRF(h.cookies["alice"].Value, imvaultCSRFPurpose)}, "key": {h.read["alice"]}}
	cases := []struct {
		name   string
		form   url.Values
		edit   func(*http.Request)
		user   string
		status int
	}{
		{"no proof", url.Values{"key": {h.read["alice"]}}, nil, "alice", http.StatusForbidden},
		{"empty proof", url.Values{"csrf": {""}, "key": {h.read["alice"]}}, nil, "alice", http.StatusForbidden},
		{"another account's proof", url.Values{"csrf": {token.SessionCSRF(h.cookies["guest"].Value, imvaultCSRFPurpose)}, "key": {h.read["alice"]}}, nil, "alice", http.StatusForbidden},
		{"calendar proof", url.Values{"csrf": {token.SessionCSRF(h.cookies["alice"].Value, "overlook-calendar-connections")}, "key": {h.read["alice"]}}, nil, "alice", http.StatusForbidden},
		{"two proofs", url.Values{"csrf": {good.Get("csrf"), good.Get("csrf")}, "key": {h.read["alice"]}}, nil, "alice", http.StatusForbidden},
		{"other origin", good, func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }, "alice", http.StatusForbidden},
		{"null origin", good, func(r *http.Request) { r.Header.Set("Origin", "null") }, "alice", http.StatusForbidden},
		{"cross-site fetch", good, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, "alice", http.StatusForbidden},
		{"signed out", good, nil, "", http.StatusSeeOther},
		{"oversized form", url.Values{"csrf": {good.Get("csrf")}, "key": {strings.Repeat("a", 5000)}}, nil, "alice", http.StatusBadRequest},
		{"unknown action", good, func(r *http.Request) { r.URL.Path = "/settings/imvault/steal" }, "alice", http.StatusNotFound},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodPost, imvaultSite+"/settings/imvault/connect", strings.NewReader(c.form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if c.edit != nil {
			c.edit(r)
		}
		if w := h.do(r, c.user); w.Code != c.status {
			t.Errorf("%s: got %d, want %d", c.name, w.Code, c.status)
		}
	}
	if len(h.upstream.seen) != 0 {
		t.Fatal("a refused settings save contacted Imvault")
	}
	if _, err := h.imvault.connections.get(t.Context(), "alice"); err != errImvaultNotConnected {
		t.Fatal("a refused settings save stored a key")
	}
	// The read routes refuse a signed-out visitor too.
	for _, path := range []string{"/api/imvault/pics", "/api/imvault/pics/tiles/0"} {
		if w := h.get(path, ""); w.Code != http.StatusUnauthorized {
			t.Errorf("%s signed out: %d", path, w.Code)
		}
	}
}

func TestImvaultWidgetContractAndTiles(t *testing.T) {
	h := newImvaultHarness(t)
	if w := h.connect("alice", h.read["alice"]); w.Code != http.StatusSeeOther {
		t.Fatalf("connect: %d", w.Code)
	}
	w := h.get("/api/imvault/pics", "alice")
	var album map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &album); err != nil || w.Code != http.StatusOK {
		t.Fatalf("album widget: %d %v", w.Code, err)
	}
	keys := slices.Sorted(func(yield func(string) bool) {
		for key := range album {
			if !yield(key) {
				return
			}
		}
	})
	if !slices.Equal(keys, []string{"count", "mode", "more", "tiles", "title", "url"}) {
		t.Fatalf("album JSON fields: %v", keys)
	}
	if album["mode"] != "album" || album["title"] != "alice summer" || album["count"] != 5.0 || album["more"] != 1.0 ||
		album["url"] != "https://photos.example/vault/a/summer-2026" {
		t.Fatalf("album JSON: %v", album)
	}
	tiles := album["tiles"].([]any)
	if len(tiles) != 4 || tiles[0] != "/api/imvault/pics/tiles/0" || tiles[3] != "/api/imvault/pics/tiles/3" {
		t.Fatalf("tiles: %v", tiles)
	}
	var memories imvaultCover
	w = h.get("/api/imvault/memories", "alice")
	if err := json.Unmarshal(w.Body.Bytes(), &memories); err != nil || w.Code != http.StatusOK || memories.Mode != "on-this-day" ||
		memories.Date != "2026-12-09" || memories.Count != 5 || memories.More != 1 || !slices.Equal(memories.YearsAgo, []int{1, 3}) ||
		memories.URL != "https://photos.example/vault/" || memories.Off {
		t.Fatalf("on this day JSON: %d %+v", w.Code, memories)
	}
	if w := h.get("/api/imvault/lost", "alice"); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "no album of yours") {
		t.Fatalf("missing album: %d %s", w.Code, w.Body.String())
	}
	tile := h.get("/api/imvault/pics/tiles/0", "alice")
	if tile.Code != http.StatusOK || tile.Header().Get("Content-Type") != "image/jpeg" ||
		tile.Header().Get("Cache-Control") != "private, no-store" || tile.Header().Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(tile.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("tile: %d %v", tile.Code, tile.Header())
	}
	if bytes.Contains(tile.Body.Bytes(), []byte("GPS")) || bytes.Contains(tile.Body.Bytes(), []byte("trailing")) {
		t.Fatal("the tile kept the original file's metadata or trailing bytes")
	}
	if img, err := jpeg.Decode(tile.Body); err != nil || img.Bounds().Dx() != tileWidth["alice"] {
		t.Fatalf("the tile is not a usable JPEG: %v", err)
	}
	for _, path := range []string{"/api/imvault/pics/tiles/4", "/api/imvault/pics/tiles/-1", "/api/imvault/pics/tiles/01",
		"/api/imvault/pics/tiles/+1", "/api/imvault/pics/tiles/x", "/api/imvault/nope/tiles/0", "/api/imvault/notes/tiles/0"} {
		if w := h.get(path, "alice"); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
	// Text, ANSI, JSON, and SSH show titles, counts, and dates, not images.
	text := h.get("/terminal/widgets/pics?format=text", "alice").Body.String()
	if !strings.Contains(text, "alice summer") || !strings.Contains(text, "5 photos") || !strings.Contains(text, "https://photos.example/vault/a/summer-2026") ||
		strings.Contains(text, "/api/imvault") {
		t.Fatalf("terminal text: %q", text)
	}
	text = h.get("/terminal/widgets/memories?format=text", "alice").Body.String()
	if !strings.Contains(text, "On this day, 2026-12-09") || !strings.Contains(text, "5 photos from 1, 3 years ago") {
		t.Fatalf("terminal on this day: %q", text)
	}
	if ansi := h.get("/terminal/widgets/pics?format=ansi", "alice"); ansi.Code != http.StatusOK || !strings.Contains(ansi.Body.String(), "5 photos") {
		t.Fatalf("ansi: %d", ansi.Code)
	}
	if page := h.get("/terminal?format=text", "alice").Body.String(); !strings.Contains(page, "5 photos") {
		t.Fatal("the page view leaves out the Imvault widget")
	}
	if !strings.Contains(h.service.sshView(t, "alice"), "alice summer") {
		t.Fatal("SSH leaves out the album title")
	}
}

// sshView renders the page the way the SSH dashboard does.
func (s *Service) sshView(t *testing.T, user string) string {
	t.Helper()
	v := s.accounts.users[user]
	viewer := viewer{key: v.key, Store: v.store, Name: user}
	d := s.viewDashboard(viewer)
	data := s.readPage(t.Context(), viewer, d, d.Pages[0])
	return terminalStyle{width: 80, color: true}.page(data)
}

func TestImvaultAccountsNeverSeeEachOthersPhotos(t *testing.T) {
	h := newImvaultHarness(t)
	if w := h.connect("alice", h.read["alice"]); w.Code != http.StatusSeeOther {
		t.Fatal("connect alice")
	}
	// The guest has widgets with the same IDs but no key yet.
	for _, path := range []string{"/api/imvault/pics", "/api/imvault/pics/tiles/0", "/api/imvault/memories/tiles/1"} {
		if w := h.get(path, "guest"); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "Connect Imvault") ||
			bytes.Contains(w.Body.Bytes(), []byte{0xFF, 0xD8}) {
			t.Errorf("guest %s: %d", path, w.Code)
		}
	}
	h.upstream.mu.Lock()
	h.upstream.seen = nil
	h.upstream.mu.Unlock()
	if w := h.connect("guest", h.read["guest"]); w.Code != http.StatusSeeOther {
		t.Fatal("connect guest")
	}
	var alice, guest imvaultCover
	_ = json.Unmarshal(h.get("/api/imvault/pics", "alice").Body.Bytes(), &alice)
	_ = json.Unmarshal(h.get("/api/imvault/pics", "guest").Body.Bytes(), &guest)
	if alice.Title != "alice summer" || guest.Title != "guest summer" {
		t.Fatalf("covers crossed accounts: %q %q", alice.Title, guest.Title)
	}
	aliceTile := h.get("/api/imvault/pics/tiles/0", "alice").Body.Bytes()
	guestTile := h.get("/api/imvault/pics/tiles/0", "guest").Body.Bytes()
	aliceImage, aliceErr := jpeg.Decode(bytes.NewReader(aliceTile))
	guestImage, guestErr := jpeg.Decode(bytes.NewReader(guestTile))
	if aliceErr != nil || guestErr != nil || aliceImage.Bounds().Dx() != tileWidth["alice"] || guestImage.Bounds().Dx() != tileWidth["guest"] {
		t.Fatal("an account received another account's tile")
	}
	h.upstream.mu.Lock()
	defer h.upstream.mu.Unlock()
	for _, key := range h.upstream.seen {
		if key != h.read["guest"] && key != h.read["alice"] {
			t.Fatal("Imvault saw an unexpected credential")
		}
	}
	if !slices.Contains(h.upstream.seen, h.read["guest"]) {
		t.Fatal("the guest's widget was not read with the guest's key")
	}
}

func TestImvaultStaysOffTheSharedPage(t *testing.T) {
	if sharedWidgetKind("imvault") {
		t.Fatal("the Imvault widget is allowed on the shared page")
	}
	if err := validateSharedWidget(Widget{ID: "pics", Kind: "imvault", Title: "Pics", Mode: "on-this-day"}); err == nil {
		t.Fatal("the shared page accepted an Imvault widget")
	}
	h := newImvaultHarness(t)
	if w := h.connect("alice", h.read["alice"]); w.Code != http.StatusSeeOther {
		t.Fatal("connect")
	}
	// Even if one were there, it would read nothing.
	v := viewer{key: "alice", Store: h.accounts.users["alice"].store, Name: "alice"}
	page := Page{ID: "shared", Name: "Home", Columns: 1, shared: true}
	result := h.service.readWidget(t.Context(), v, Dashboard{}, page, Widget{ID: "pics", Kind: "imvault", Mode: "on-this-day"}, time.Now())
	if result.status != http.StatusForbidden || result.Data != nil {
		t.Fatalf("a shared Imvault widget read photos: %d", result.status)
	}
}

func TestImvaultUpstreamAdversarialReplies(t *testing.T) {
	// Valid JSON followed by padding: only the size limit refuses it.
	padded := `{"title":"Trip","slug":"summer-2026","file_count":0,"more":0,"tiles":[]}` + strings.Repeat(" ", imvaultMaxJSON)
	var wide bytes.Buffer
	if err := png.Encode(&wide, image.NewGray(image.Rect(0, 0, imvaultMaxTileSide+1, 1))); err != nil {
		t.Fatal(err)
	}
	var smallPNG bytes.Buffer
	if err := png.Encode(&smallPNG, image.NewGray(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	album := func(body string) func(*http.Request) *http.Response {
		return func(r *http.Request) *http.Response {
			if strings.HasSuffix(r.URL.Path, "/collage") {
				return respond(r, http.StatusOK, "application/json", body)
			}
			return nil
		}
	}
	thumb := func(contentType, body string) func(*http.Request) *http.Response {
		return func(r *http.Request) *http.Response {
			if strings.HasSuffix(r.URL.Path, "/thumb") {
				return respond(r, http.StatusOK, contentType, body)
			}
			return nil
		}
	}
	tileJSON := func(urls ...string) string {
		var parts []string
		for _, u := range urls {
			parts = append(parts, `{"thumb_url":`+strconv.Quote(u)+`}`)
		}
		return `{"title":"Trip","slug":"summer-2026","file_count":4,"more":0,"tiles":[` + strings.Join(parts, ",") + `]}`
	}
	cases := []struct {
		name   string
		reply  func(*http.Request) *http.Response
		path   string
		status int
	}{
		{"redirect to another host", func(r *http.Request) *http.Response {
			response := respond(r, http.StatusFound, "", "")
			response.Header.Set("Location", "https://evil.example/collect")
			return response
		}, "/api/imvault/pics", http.StatusBadGateway},
		{"redirect on the same host", func(r *http.Request) *http.Response {
			response := respond(r, http.StatusTemporaryRedirect, "", "")
			response.Header.Set("Location", "/vault/api/v1/me")
			return response
		}, "/api/imvault/pics", http.StatusBadGateway},
		{"oversized JSON", album(padded), "/api/imvault/pics", http.StatusBadGateway},
		{"JSON labelled as HTML", album2(`{"title":"Trip","slug":"summer-2026","file_count":0,"more":0,"tiles":[]}`, "text/html"), "/api/imvault/pics", http.StatusBadGateway},
		{"mismatched photo ID", memoriesReply(`{"enabled":true,"date":"2026-12-09","items":[{"id":"other","years_ago":1,"thumb_url":"/f/file00000000/thumb"}]}`), "/api/imvault/memories", http.StatusBadGateway},
		{"photos while turned off", memoriesReply(`{"enabled":false,"date":"2026-12-09","items":[{"id":"file00000000","years_ago":1,"thumb_url":"/f/file00000000/thumb"}]}`), "/api/imvault/memories", http.StatusBadGateway},
		{"no enabled flag", memoriesReply(`{"date":"2026-12-09","items":[]}`), "/api/imvault/memories", http.StatusBadGateway},
		{"bad date", memoriesReply(`{"enabled":true,"date":"09/12/2026","items":[]}`), "/api/imvault/memories", http.StatusBadGateway},
		{"future photo", memoriesReply(`{"enabled":true,"date":"2026-12-09","items":[{"id":"file00000000","years_ago":0,"thumb_url":"/f/file00000000/thumb"}]}`), "/api/imvault/memories", http.StatusBadGateway},
		{"too many tiles", album(tileJSON("/f/a/thumb", "/f/b/thumb", "/f/c/thumb", "/f/d/thumb", "/f/e/thumb")), "/api/imvault/pics", http.StatusBadGateway},
		{"tile outside the thumbnail route", album(tileJSON("https://photos.example/vault/f/abc/raw")), "/api/imvault/pics", http.StatusBadGateway},
		{"tile with a traversal", album(tileJSON("https://photos.example/vault/f/../../admin/thumb")), "/api/imvault/pics", http.StatusBadGateway},
		{"tile with an encoded slash", album(tileJSON("https://photos.example/vault/f/a%2Fb/thumb")), "/api/imvault/pics", http.StatusBadGateway},
		{"tile with extra query", album(tileJSON("/f/abc/thumb?v=0123456789abcdef&next=https://evil.example")), "/api/imvault/pics", http.StatusBadGateway},
		{"tile with user info", album(tileJSON("https://user:pw@photos.example/f/abc/thumb")), "/api/imvault/pics", http.StatusBadGateway},
		{"control characters in the title", album(`{"title":"Trip\u001b[31m","slug":"summer-2026","file_count":0,"more":0,"tiles":[]}`), "/api/imvault/pics", http.StatusBadGateway},
		{"bad slug", album(`{"title":"Trip","slug":"../admin","file_count":0,"more":0,"tiles":[]}`), "/api/imvault/pics", http.StatusBadGateway},
		{"negative count", album(`{"title":"Trip","slug":"summer-2026","file_count":-1,"more":0,"tiles":[]}`), "/api/imvault/pics", http.StatusBadGateway},
		{"server error", func(r *http.Request) *http.Response {
			return respond(r, http.StatusInternalServerError, "text/plain", "boom")
		}, "/api/imvault/pics", http.StatusBadGateway},
		{"revoked key", func(r *http.Request) *http.Response {
			return respond(r, http.StatusUnauthorized, "application/json", "{}")
		}, "/api/imvault/pics", http.StatusServiceUnavailable},
		{"insufficient scope", func(r *http.Request) *http.Response {
			return respond(r, http.StatusForbidden, "application/json", "{}")
		}, "/api/imvault/memories", http.StatusServiceUnavailable},
		{"HTML tile", thumb("text/html", "<script>alert(1)</script>"), "/api/imvault/pics/tiles/0", http.StatusBadGateway},
		{"SVG tile", thumb("image/svg+xml", "<svg onload=alert(1)>"), "/api/imvault/pics/tiles/0", http.StatusBadGateway},
		{"missing tile type", thumb("", string(testJPEG(t, 2, 2, nil))), "/api/imvault/pics/tiles/0", http.StatusBadGateway},
		{"PNG labelled JPEG", thumb("image/jpeg", smallPNG.String()), "/api/imvault/pics/tiles/0", http.StatusBadGateway},
		{"truncated JPEG", thumb("image/jpeg", string(testJPEG(t, 8, 8, nil)[:60])), "/api/imvault/pics/tiles/0", http.StatusBadGateway},
		{"oversized tile", func(r *http.Request) *http.Response {
			if !strings.HasSuffix(r.URL.Path, "/thumb") {
				return nil
			}
			// A decodable JPEG with padding, and no declared length: only
			// the read limit refuses it.
			response := respond(r, http.StatusOK, "image/jpeg", string(testJPEG(t, 2, 2, nil))+strings.Repeat("x", imvaultMaxTileBytes))
			response.ContentLength = -1
			return response
		}, "/api/imvault/pics/tiles/0", http.StatusBadGateway},
		{"JPEG labelled as HTML", thumb("text/html", string(testJPEG(t, 2, 2, nil))), "/api/imvault/pics/tiles/0", http.StatusBadGateway},
		{"JPEG labelled as GIF", thumb("image/gif", string(testJPEG(t, 2, 2, nil))), "/api/imvault/pics/tiles/0", http.StatusBadGateway},
		{"oversized dimensions", thumb("image/png", wide.String()), "/api/imvault/pics/tiles/0", http.StatusBadGateway},
		{"tile redirect", func(r *http.Request) *http.Response {
			if !strings.HasSuffix(r.URL.Path, "/thumb") {
				return nil
			}
			response := respond(r, http.StatusFound, "", "")
			response.Header.Set("Location", "https://evil.example/pixel.png")
			return response
		}, "/api/imvault/pics/tiles/0", http.StatusBadGateway},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newImvaultHarness(t)
			if w := h.connect("alice", h.read["alice"]); w.Code != http.StatusSeeOther {
				t.Fatal("connect")
			}
			h.upstream.mu.Lock()
			h.upstream.reply = c.reply
			h.upstream.mu.Unlock()
			w := h.get(c.path, "alice")
			if w.Code != c.status || w.Header().Get("Content-Type") != "application/json" {
				t.Fatalf("got %d %s, want %d", w.Code, w.Header().Get("Content-Type"), c.status)
			}
			h.upstream.mu.Lock()
			defer h.upstream.mu.Unlock()
			for host := range h.upstream.hosts {
				if host != "photos.example" {
					t.Fatalf("Overlook contacted %s", host)
				}
			}
		})
	}
	// A PNG thumbnail is re-encoded as a PNG.
	h := newImvaultHarness(t)
	h.connect("alice", h.read["alice"])
	h.upstream.reply = thumb("image/png", smallPNG.String()+"trailing")
	w := h.get("/api/imvault/pics/tiles/1", "alice")
	if img, err := png.Decode(w.Body); w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" || err != nil || img.Bounds().Dx() != 3 {
		t.Fatalf("PNG tile: %d %v", w.Code, err)
	}
}

func memoriesReply(body string) func(*http.Request) *http.Response {
	return func(r *http.Request) *http.Response {
		if strings.HasSuffix(r.URL.Path, "/on-this-day") {
			return respond(r, http.StatusOK, "application/json", body)
		}
		return nil
	}
}

// countingBody records how much of a reply Overlook read.
type countingBody struct {
	read atomic.Int64
}

func (c *countingBody) Read(p []byte) (int, error) {
	c.read.Add(int64(len(p)))
	return len(p), nil
}

func (c *countingBody) Close() error { return nil }

func TestImvaultRefusesADeclaredOversizedTileWithoutReadingIt(t *testing.T) {
	h := newImvaultHarness(t)
	h.connect("alice", h.read["alice"])
	body := &countingBody{}
	h.upstream.mu.Lock()
	h.upstream.reply = func(r *http.Request) *http.Response {
		if !strings.HasSuffix(r.URL.Path, "/thumb") {
			return nil
		}
		header := http.Header{"Content-Type": {"image/jpeg"}}
		return &http.Response{StatusCode: http.StatusOK, Header: header, Body: body, Request: r, ContentLength: imvaultMaxTileBytes + 1}
	}
	h.upstream.mu.Unlock()
	if w := h.get("/api/imvault/pics/tiles/0", "alice"); w.Code != http.StatusBadGateway {
		t.Fatalf("declared oversized tile: %d", w.Code)
	}
	if body.read.Load() != 0 {
		t.Fatalf("Overlook read %d bytes of a tile it should refuse by its declared size", body.read.Load())
	}
}

func TestImvaultTileWidgetStaysPersonal(t *testing.T) {
	ready := Widget{ID: "pics", Kind: "imvault", Title: "Pics", Mode: "on-this-day"}
	waiting := Widget{ID: "wait", Kind: "imvault", Title: "Wait", NeedsSetup: true}
	d := Dashboard{Pages: []Page{
		{ID: "home", Widgets: []Widget{ready, waiting}},
		{ID: "shared", shared: true, Widgets: []Widget{{ID: "family", Kind: "imvault", Title: "Family", Mode: "on-this-day"}}},
	}}
	for id, status := range map[string]int{"pics": http.StatusOK, "wait": http.StatusUnprocessableEntity, "family": http.StatusForbidden, "nope": http.StatusNotFound} {
		if _, got, _ := imvaultTileWidget(d, id); got != status {
			t.Errorf("%s: got %d, want %d", id, got, status)
		}
	}
	// A widget still waiting for setup reads nothing over HTTP either.
	h := newImvaultHarness(t)
	h.connect("alice", h.read["alice"])
	store := h.accounts.users["alice"].store
	data := store.Snapshot()
	data.Pages[0].Widgets = append(data.Pages[0].Widgets, waiting)
	if _, err := store.Save(data); err != nil {
		t.Fatal(err)
	}
	if w := h.get("/api/imvault/wait/tiles/0", "alice"); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a widget awaiting setup served a tile: %d", w.Code)
	}
}

func album2(body, contentType string) func(*http.Request) *http.Response {
	return func(r *http.Request) *http.Response {
		if strings.HasSuffix(r.URL.Path, "/collage") {
			return respond(r, http.StatusOK, contentType, body)
		}
		return nil
	}
}

func TestImvaultThumbnailsComeOnlyFromTheConfiguredOrigin(t *testing.T) {
	h := newImvaultHarness(t)
	h.connect("alice", h.read["alice"])
	h.upstream.mu.Lock()
	h.upstream.reply = func(r *http.Request) *http.Response {
		if strings.HasSuffix(r.URL.Path, "/collage") {
			return respond(r, http.StatusOK, "application/json",
				`{"title":"Trip","slug":"summer-2026","file_count":1,"more":0,"tiles":[{"thumb_url":"http://169.254.169.254/elsewhere/f/file00000000/thumb?v=0123456789abcdef"}]}`)
		}
		return nil
	}
	h.upstream.mu.Unlock()
	if w := h.get("/api/imvault/pics/tiles/0", "alice"); w.Code != http.StatusOK {
		t.Fatalf("tile: %d %s", w.Code, w.Body.String())
	}
	h.upstream.mu.Lock()
	defer h.upstream.mu.Unlock()
	if len(h.upstream.hosts) != 1 || h.upstream.hosts["photos.example"] == 0 {
		t.Fatalf("Overlook followed an address from the reply: %v", h.upstream.hosts)
	}
}

func TestNewImvaultChecksTheConfiguredOrigin(t *testing.T) {
	connections := openTestSettings(t, t.TempDir()).ImvaultConnections()
	for _, ok := range []string{"https://photos.example", "https://photos.example/vault/", "http://127.0.0.1:8080", "http://[::1]:9000"} {
		m, err := NewImvault([]suite.App{{ID: "imvault", URL: ok}}, connections)
		if err != nil || m == nil {
			t.Errorf("%s: %v", ok, err)
			continue
		}
		transport := m.client.Transport.(*http.Transport)
		if transport.Proxy != nil || transport.MaxResponseHeaderBytes != 64<<10 || m.client.Timeout == 0 || m.client.CheckRedirect == nil {
			t.Errorf("%s: the client is not hardened", ok)
		}
	}
	for _, bad := range []string{"http://photos.example", "http://localhost:8080", "https://photos.example/?x=1", "https://photos.example/#top",
		"https://user:pw@photos.example", "ftp://photos.example", "http://10.0.0.5"} {
		if m, err := NewImvault([]suite.App{{ID: "imvault", URL: bad}}, connections); err == nil || m != nil {
			t.Errorf("%s was accepted", bad)
		}
	}
	if m, err := NewImvault([]suite.App{{ID: "tidings", URL: "https://read.example"}}, connections); m != nil || err != nil {
		t.Fatal("Imvault was set up without an Imvault app")
	}
	// Without the widget, the routes and settings link stay hidden.
	store := terminalStore(t, "owner")
	s := NewService(store, Config{Password: "correct horse battery"})
	r := httptest.NewRequest(http.MethodGet, "http://localhost/settings/imvault", nil)
	r.SetBasicAuth("owner", "correct horse battery")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("settings without Imvault: %d", w.Code)
	}
}

func TestImvaultRoutesExist(t *testing.T) {
	h := newImvaultHarness(t)
	h.connect("alice", h.read["alice"])
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/settings/imvault"},
		{http.MethodPost, "/settings/imvault/connect"},
		{http.MethodPost, "/settings/imvault/disconnect"},
		{http.MethodGet, "/api/imvault/pics"},
		{http.MethodGet, "/api/imvault/pics/tiles/0"},
		{http.MethodGet, "/static/imvault.js"},
	} {
		r := httptest.NewRequest(route.method, imvaultSite+route.path, strings.NewReader("csrf=x"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := h.do(r, "alice")
		// The mux answers an unknown route or method with its own plain text.
		if w.Code == http.StatusMethodNotAllowed || w.Body.String() == "404 page not found\n" {
			t.Errorf("%s %s has no route: %d", route.method, route.path, w.Code)
		}
	}
	if w := h.get("/static/imvault.js", "alice"); !strings.Contains(w.Body.String(), "export function imvaultWidget") {
		t.Fatal("the widget script is not served")
	}
	home := h.get("/", "alice").Body.String()
	if !strings.Contains(home, "data-imvault ") && !strings.Contains(home, "data-imvault>") || !strings.Contains(home, "data-imvault-access") {
		t.Fatal("the dashboard does not offer the Imvault widget")
	}
}

func TestImvaultKeysNeverReachTheLogs(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	h := newImvaultHarness(t)
	h.connect("alice", h.full)
	h.connect("alice", h.read["alice"])
	h.get("/api/imvault/pics", "alice")
	h.get("/api/imvault/pics/tiles/0", "alice")
	// A broken database makes every path log an error.
	if _, err := h.imvault.connections.db.Exec("DROP TABLE imvault_connections"); err != nil {
		t.Fatal(err)
	}
	h.connect("alice", h.read["alice"])
	h.get("/api/imvault/pics", "alice")
	h.get("/settings/imvault", "alice")
	if logs.Len() == 0 {
		t.Fatal("expected the failures to be logged")
	}
	for _, secret := range h.secrets() {
		if strings.Contains(logs.String(), secret) {
			t.Fatal("an Imvault key reached the logs")
		}
	}
}

func TestImvaultConcurrentReadsShareOneFetch(t *testing.T) {
	h := newImvaultHarness(t)
	h.connect("alice", h.read["alice"])
	h.upstream.calls.Store(0)
	var group sync.WaitGroup
	for range 12 {
		group.Go(func() {
			if w := h.get("/api/imvault/pics", "alice"); w.Code != http.StatusOK {
				t.Errorf("concurrent read: %d", w.Code)
			}
			if w := h.get("/api/imvault/pics/tiles/2", "alice"); w.Code != http.StatusOK {
				t.Errorf("concurrent tile: %d", w.Code)
			}
		})
	}
	group.Wait()
	if h.upstream.calls.Load() != 1 || h.upstream.tiles.Load() != 1 {
		t.Fatalf("expected one cover and one tile fetch, got %d and %d", h.upstream.calls.Load(), h.upstream.tiles.Load())
	}
}

func TestImvaultConcurrentConnectionsStaySeparate(t *testing.T) {
	h := newImvaultHarness(t)
	var group sync.WaitGroup
	for range 8 {
		for _, user := range []string{"alice", "guest"} {
			group.Go(func() {
				if w := h.connect(user, h.read[user]); w.Code != http.StatusSeeOther {
					t.Errorf("%s connect: %d", user, w.Code)
				}
			})
		}
	}
	group.Wait()
	for _, user := range []string{"alice", "guest"} {
		conn, err := h.imvault.connections.get(t.Context(), user)
		if err != nil || conn.key != h.read[user] || conn.username != user {
			t.Fatalf("%s ended with the wrong connection: %v", user, err)
		}
	}
	var rows int
	if err := h.imvault.connections.db.QueryRow("SELECT count(*) FROM imvault_connections").Scan(&rows); err != nil || rows != 2 {
		t.Fatalf("expected one row per account, got %d: %v", rows, err)
	}
}

func TestImvaultTileCacheStaysWithinBudget(t *testing.T) {
	m := &Imvault{tiles: map[string]cachedImvaultTile{}}
	var group sync.WaitGroup
	for i := range 400 {
		group.Go(func() {
			m.keepTile(strconv.Itoa(i%150), imvaultTile{body: make([]byte, 1+(i*7919)%(imvaultMaxTileBytes/2))})
		})
	}
	group.Wait()
	total := 0
	for _, entry := range m.tiles {
		total += len(entry.tile.body)
	}
	if len(m.tiles) > imvaultMaxTiles || total > imvaultMaxTileMemory || total != m.tileBytes {
		t.Fatalf("cache holds %d tiles and %d bytes, tracked %d", len(m.tiles), total, m.tileBytes)
	}
}

func TestImvaultScopeProblem(t *testing.T) {
	for _, c := range []struct {
		scopes []string
		ok     bool
	}{
		{[]string{"read"}, true},
		{nil, false},
		{[]string{}, false},
		{[]string{"read", "read"}, false},
		{[]string{"Read"}, false},
		{[]string{"read "}, false},
		{[]string{"read", "upload"}, false},
		{[]string{"read", "write"}, false},
		{[]string{"upload", "write"}, false},
		{[]string{"read", ""}, false},
	} {
		if got := imvaultScopeProblem(c.scopes) == ""; got != c.ok {
			t.Errorf("%q: accepted=%t", c.scopes, got)
		}
	}
}

// Property: a key is accepted exactly when Imvault reports the read scope and
// nothing else.
func TestImvaultScopePropertyExactlyRead(t *testing.T) {
	names := []string{"read", "upload", "write", "admin", "", "READ", "read-only"}
	random := rand.New(rand.NewPCG(7, 41))
	for range 2000 {
		scopes := make([]string, random.IntN(4))
		for i := range scopes {
			scopes[i] = names[random.IntN(len(names))]
		}
		exact := len(scopes) == 1 && scopes[0] == "read"
		if (imvaultScopeProblem(scopes) == "") != exact {
			t.Fatalf("%q: accepted=%t", scopes, !exact)
		}
	}
}

func TestParseImvaultThumb(t *testing.T) {
	for raw, want := range map[string]imvaultThumb{
		"/f/abc123/thumb": {id: "abc123"},
		"https://photos.example/f/abc123/thumb?v=0123456789abcdef": {id: "abc123", version: "0123456789abcdef"},
		"https://other.example/prefix/f/z9/thumb":                  {id: "z9"},
	} {
		if got, ok := parseImvaultThumb(raw); !ok || got != want {
			t.Errorf("%s: %+v %t", raw, got, ok)
		}
	}
	for _, raw := range []string{
		"", "/f/abc/raw", "/f/ABC/thumb", "/f//thumb", "/f/abc/thumb/", "/f/abc/thumb?v=xyz", "/f/abc/thumb?v=0123456789abcdef&v=0123456789abcdef",
		"/f/abc/thumb?w=1", "/f/abc/thumb#x", "/f/a%2Fb/thumb", "/f/" + strings.Repeat("a", 33) + "/thumb", "f/abc/thumb",
		"/f/abc/thumb?", "https://u@photos.example/f/abc/thumb", "/f/../thumb", "/" + strings.Repeat("x", 2048) + "/f/a/thumb", "%zz",
	} {
		if got, ok := parseImvaultThumb(raw); ok {
			t.Errorf("%q was accepted as %+v", raw, got)
		}
	}
}

// Property: whatever Imvault sends, an accepted thumbnail becomes a request to
// the configured origin's /f/{id}/thumb and nowhere else.
func TestImvaultThumbPropertyStaysOnOrigin(t *testing.T) {
	base, _ := url.Parse("https://photos.example/vault")
	m := &Imvault{base: base}
	alphabet := []byte("af09/:?=&#%.@\\vthumbf ")
	random := rand.New(rand.NewPCG(3, 5))
	for range 20000 {
		raw := make([]byte, random.IntN(40))
		for i := range raw {
			raw[i] = alphabet[random.IntN(len(alphabet))]
		}
		candidate := string(raw)
		if random.IntN(3) == 0 {
			candidate = "/f/" + candidate + "/thumb"
		}
		thumb, ok := parseImvaultThumb(candidate)
		if !ok {
			continue
		}
		address := m.base.JoinPath("f", thumb.id, "thumb")
		if address.Host != "photos.example" || address.Path != "/vault/f/"+thumb.id+"/thumb" || !imvaultFileID.MatchString(thumb.id) {
			t.Fatalf("%q led to %s", candidate, address)
		}
	}
}

func TestValidImvaultAlbum(t *testing.T) {
	for _, ok := range []string{"summer-2026", "42", "été-à-paris", "東京", "a", strings.Repeat("a", 96)} {
		if !validImvaultAlbum(ok) {
			t.Errorf("%q was refused", ok)
		}
	}
	for _, bad := range []string{"", "Summer", "-a", "a-", "a--b", "a b", "a/b", "..", "a.b", "a%2Fb", "a?b", "a#b", "\x00",
		strings.Repeat("a", 97), "a\u202eb", "ǅ"} {
		if validImvaultAlbum(bad) {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// Property: an accepted album stays one path segment under the album route.
func TestImvaultAlbumPropertyOneSegment(t *testing.T) {
	base, _ := url.Parse("https://photos.example/vault")
	random := rand.New(rand.NewPCG(11, 13))
	alphabet := []rune("ab9-/.%?#é東 \\A")
	for range 20000 {
		raw := make([]rune, 1+random.IntN(12))
		for i := range raw {
			raw[i] = alphabet[random.IntN(len(alphabet))]
		}
		ref := string(raw)
		if !validImvaultAlbum(ref) {
			continue
		}
		address := base.JoinPath("api", "v1", "albums", ref, "collage")
		if address.Host != "photos.example" || address.Path != "/vault/api/v1/albums/"+ref+"/collage" || address.RawQuery != "" {
			t.Fatalf("%q escaped its segment: %s", ref, address)
		}
	}
}

func TestValidateImvaultWidget(t *testing.T) {
	for _, w := range []Widget{
		{Kind: "imvault", Mode: "on-this-day"},
		{Kind: "imvault", Mode: "album", Album: "summer-2026"},
		{Kind: "imvault", NeedsSetup: true},
	} {
		if err := validateWidget(w); err != nil {
			t.Errorf("%+v: %v", w, err)
		}
	}
	for _, w := range []Widget{
		{Kind: "imvault"},
		{Kind: "imvault", Mode: "album"},
		{Kind: "imvault", Mode: "album", Album: "../x"},
		{Kind: "imvault", Mode: "on-this-day", Album: "summer-2026"},
		{Kind: "imvault", Mode: "walking"},
	} {
		if err := validateWidget(w); err == nil {
			t.Errorf("%+v was accepted", w)
		}
	}
}

func TestImvaultCoverForWidgetUsesTheSharedCollage(t *testing.T) {
	cover := imvaultCover{Mode: imvaultAlbum, Count: 9, thumbs: []imvaultThumb{{id: "a"}, {id: "b"}}}
	got := cover.forWidget("my widget")
	if !slices.Equal(got.Tiles, []string{"/api/imvault/my%20widget/tiles/0", "/api/imvault/my%20widget/tiles/1"}) || got.More != 7 || got.Empty != "" {
		t.Fatalf("collage: %+v", got)
	}
	empty := imvaultCover{Mode: imvaultOnThisDay}.forWidget("w")
	if empty.Tiles == nil || len(empty.Tiles) != 0 || empty.Empty != "No photos from this day" || empty.More != 0 {
		t.Fatalf("empty collage: %+v", empty)
	}
	if lines := imvaultLines(imvaultCover{Mode: imvaultOnThisDay, Date: "2026-12-09", Off: true, URL: "https://p/"}); !strings.Contains(lines, "turned off") {
		t.Fatalf("off: %q", lines)
	}
	if lines := imvaultLines(imvaultCover{Mode: imvaultOnThisDay, Date: "2026-12-09", Count: 1, YearsAgo: []int{1}}); !strings.Contains(lines, "1 photo from 1 year ago") {
		t.Fatalf("one: %q", lines)
	}
	if lines := imvaultLines(imvaultCover{Mode: imvaultAlbum, Title: "Trip\x1b[2J", Count: 0}); strings.Contains(lines, "\x1b") || !strings.Contains(lines, "0 photos") {
		t.Fatalf("album lines: %q", lines)
	}
}

func TestImvaultConnectionSchema(t *testing.T) {
	settings := openTestSettings(t, t.TempDir())
	good := token.NewPrefixed("imv").Full
	insert := func(account, key, username string, at int64) error {
		_, err := settings.db.Exec("INSERT INTO imvault_connections(account_key,api_key,username,connected_at) VALUES(?,?,?,?)", account, key, username, at)
		return err
	}
	if err := insert("alice", good, "alice", 1); err != nil {
		t.Fatal(err)
	}
	if err := insert("alice", good, "alice", 1); err == nil {
		t.Fatal("two keys for one account")
	}
	for name, row := range map[string][]any{
		"empty account":     {"", good, "bob", int64(1)},
		"long account":      {strings.Repeat("a", 33), good, "bob", int64(1)},
		"other scheme":      {"b", "tds" + good[3:], "bob", int64(1)},
		"short key":         {"b", good[:48], "bob", int64(1)},
		"long key":          {"b", good + "a", "bob", int64(1)},
		"uppercase key":     {"b", strings.ToUpper(good), "bob", int64(1)},
		"misplaced divider": {"b", good[:16] + "a" + good[17:], "bob", int64(1)},
		"NUL in key":        {"b", good[:20] + "\x00" + good[21:], "bob", int64(1)},
		"empty username":    {"b", good, "  ", int64(1)},
		"NUL in username":   {"b", good, "bo\x00b", int64(1)},
		"long username":     {"b", good, strings.Repeat("é", 129), int64(1)},
		"no time":           {"b", good, "bob", int64(0)},
	} {
		if err := insert(row[0].(string), row[1].(string), row[2].(string), row[3].(int64)); err == nil {
			t.Errorf("%s was stored", name)
		}
	}
}

func TestImvaultSettingsUpgradeFromVersionTwo(t *testing.T) {
	dir := t.TempDir()
	settings := openTestSettings(t, dir)
	store, err := settings.Owner(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	saved := store.Snapshot()
	saved.Pages[0].Name = "Kept"
	if _, err := store.Save(saved); err != nil {
		t.Fatal(err)
	}
	if _, err := settings.db.Exec("DROP TABLE imvault_connections; DROP TABLE hub_connections; PRAGMA user_version = 2"); err != nil {
		t.Fatal(err)
	}
	_ = settings.Close()
	upgraded := openTestSettings(t, dir)
	var version int
	if err := upgraded.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != settingsVersion {
		t.Fatalf("version %d: %v", version, err)
	}
	if err := upgraded.ImvaultConnections().save(t.Context(), "owner", imvaultConnection{key: token.NewPrefixed("imv").Full, username: "me"}); err != nil {
		t.Fatalf("upgraded database refused a connection: %v", err)
	}
	owner, err := upgraded.Owner(t.Context(), nil)
	if err != nil || owner.Snapshot().Pages[0].Name != "Kept" {
		t.Fatalf("upgrade lost the dashboard: %v", err)
	}
	// The account tools read every version up to the current one.
	_ = upgraded.Close()
	db, err := existingRegistration(dir)
	if err != nil || db == nil {
		t.Fatalf("account tools refused the current version: %v", err)
	}
	_ = db.Close()
}

func TestImvaultSettingsUpgradeRollsBack(t *testing.T) {
	dir := t.TempDir()
	settings := openTestSettings(t, dir)
	if _, err := settings.db.Exec("DROP TABLE imvault_connections; DROP TABLE hub_connections; CREATE VIEW imvault_connections AS SELECT 1; PRAGMA user_version = 2"); err != nil {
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
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 2 {
		t.Fatalf("a failed upgrade moved the version to %d: %v", version, err)
	}
}
