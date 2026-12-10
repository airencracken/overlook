// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/airencracken/comfylib/token"
)

func imvaultCollageReply(title string, thumbs ...string) func(*http.Request) *http.Response {
	var parts []string
	for _, u := range thumbs {
		parts = append(parts, `{"thumb_url":`+strconv.Quote(u)+`}`)
	}
	quoted, _ := json.Marshal(title)
	body := `{"title":` + string(quoted) + `,"slug":"summer-2026","file_count":9,"more":5,"tiles":[` + strings.Join(parts, ",") + `]}`
	return func(r *http.Request) *http.Response {
		if strings.HasSuffix(r.URL.Path, "/collage") {
			return respond(r, http.StatusOK, "application/json", body)
		}
		return nil
	}
}

func imvaultWidget(t *testing.T, h *imvaultHarness, path string) imvaultCover {
	t.Helper()
	w := h.get(path, "alice")
	var cover imvaultCover
	if err := json.Unmarshal(w.Body.Bytes(), &cover); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
	}
	return cover
}

func TestImvaultLeavesOutUnusableTiles(t *testing.T) {
	const good = "/f/file00000001/thumb?v=0123456789abcdef"
	for name, bad := range map[string]string{
		"tile outside the thumbnail route": "https://photos.example/vault/f/abc/raw",
		"tile with a traversal":            "https://photos.example/vault/f/../../admin/thumb",
		"tile with an encoded slash":       "https://photos.example/vault/f/a%2Fb/thumb",
		"tile with extra query":            "/f/abc/thumb?v=0123456789abcdef&next=https://evil.example",
		"tile with user info":              "https://user:pw@photos.example/f/abc/thumb",
		"tile with a fragment":             "/f/abc/thumb#x",
	} {
		t.Run(name, func(t *testing.T) {
			h := newImvaultHarness(t)
			if w := h.connect("alice", h.read["alice"]); w.Code != http.StatusSeeOther {
				t.Fatal("connect")
			}
			h.upstream.mu.Lock()
			h.upstream.reply = imvaultCollageReply("Trip", good, bad, good)
			h.upstream.mu.Unlock()
			cover := imvaultWidget(t, h, "/api/imvault/pics")
			if cover.Title != "Trip" || cover.Count != 9 || len(cover.Tiles) != 2 {
				t.Fatalf("one unusable tile hid the album: %+v", cover)
			}
		})
	}
	for name, item := range map[string]string{
		"mismatched photo ID": `{"id":"other","years_ago":1,"thumb_url":"/f/file00000000/thumb"}`,
		"future photo":        `{"id":"file00000000","years_ago":0,"thumb_url":"/f/file00000000/thumb"}`,
		"tile off the route":  `{"id":"file00000000","years_ago":1,"thumb_url":"/f/file00000000/raw"}`,
	} {
		t.Run(name, func(t *testing.T) {
			h := newImvaultHarness(t)
			h.connect("alice", h.read["alice"])
			h.upstream.mu.Lock()
			h.upstream.reply = memoriesReply(`{"enabled":true,"date":"2026-12-09","items":[` + item +
				`,{"id":"file00000001","years_ago":2,"thumb_url":"/f/file00000001/thumb"},{"id":"file00000002","years_ago":4,"thumb_url":"/f/file00000002/thumb"}]}`)
			h.upstream.mu.Unlock()
			cover := imvaultWidget(t, h, "/api/imvault/memories")
			if cover.Count != 2 || len(cover.Tiles) != 2 || len(cover.YearsAgo) != 2 || cover.YearsAgo[0] != 2 {
				t.Fatalf("one unusable photo hid On this day: %+v", cover)
			}
		})
	}
}

func TestImvaultCleansAlbumTitles(t *testing.T) {
	for _, test := range []struct{ name, title, want string }{
		{"control characters", "Trip\x1b[31m\tnorth", "Trip [31m north"},
		{"line break and bidi override", "Summer\n\u202e2026", "Summer 2026"},
		{"nothing visible", "\u202e\t\x00", "summer-2026"},
		{"over the display limit", strings.Repeat("ä", 250), strings.Repeat("ä", 200)},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newImvaultHarness(t)
			h.connect("alice", h.read["alice"])
			h.upstream.mu.Lock()
			h.upstream.reply = imvaultCollageReply(test.title, "/f/file00000001/thumb")
			h.upstream.mu.Unlock()
			if cover := imvaultWidget(t, h, "/api/imvault/pics"); cover.Title != test.want {
				t.Fatalf("title %q, want %q", cover.Title, test.want)
			}
		})
	}
}

// TestImvaultExplainsAKeyWithoutRead covers Imvault's answer to a key that
// lacks the read scope: 403 insufficient_scope, both when connecting and
// when a connected key loses read.
func TestImvaultExplainsAKeyWithoutRead(t *testing.T) {
	h := newImvaultHarness(t)
	insufficient := func(r *http.Request) *http.Response {
		response := respond(r, http.StatusForbidden, "text/plain; charset=utf-8", "This API key does not allow that.")
		response.Header.Set("WWW-Authenticate", `Bearer realm="imvault", error="insufficient_scope", scope="read"`)
		return response
	}
	h.upstream.mu.Lock()
	h.upstream.reply = insufficient
	h.upstream.mu.Unlock()
	w := h.connect("alice", token.NewPrefixed("imv").Full)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "That key cannot view your photos") ||
		strings.Contains(w.Body.String(), "revoked") {
		t.Fatalf("connect with a key without read: %d %s", w.Code, w.Body.String())
	}
	h.upstream.mu.Lock()
	h.upstream.reply = nil
	h.upstream.mu.Unlock()
	if w := h.connect("alice", h.read["alice"]); w.Code != http.StatusSeeOther {
		t.Fatalf("connect: %d", w.Code)
	}
	h.upstream.mu.Lock()
	h.upstream.reply = insufficient
	h.upstream.mu.Unlock()
	for _, path := range []string{"/api/imvault/pics", "/api/imvault/memories"} {
		w := h.get(path, "alice")
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "can no longer view your photos") {
			t.Errorf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
	// A revoked key still says so.
	h.upstream.mu.Lock()
	h.upstream.reply = func(r *http.Request) *http.Response {
		return respond(r, http.StatusUnauthorized, "application/json", "{}")
	}
	h.upstream.mu.Unlock()
	if w := h.get("/api/imvault/memories", "alice"); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "no longer accepts your key") {
		t.Fatalf("revoked: %d %s", w.Code, w.Body.String())
	}
}
