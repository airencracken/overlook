// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/quick"
	"time"

	"github.com/airencracken/comfylib/token"
)

// TestWitmootKeysAreCheckedByTheirDocumentedRefusals covers a Witmoot without
// /api/v1/me: Overlook reads the first unread page with the key and follows
// Witmoot's documented 401 and 403 answers, telling Personal mode apart from
// a key without the read scope.
func TestWitmootKeysAreCheckedByTheirDocumentedRefusals(t *testing.T) {
	h := newHubHarness(t)
	wm := h.apps["witmoot"]
	revoked := wm.key("alice", "read")
	wm.revoked[revoked] = true
	if w := h.get("/settings/witmoot", "alice"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Connect Witmoot") ||
		!strings.Contains(w.Body.String(), wm.server.URL+"/account") || !strings.Contains(w.Body.String(), `placeholder="wit_…"`) {
		t.Fatalf("settings page: %d", w.Code)
	}
	for name, test := range map[string]struct{ key, message string }{
		"no permission":  {wm.key("alice"), "cannot read your unread replies and mentions"},
		"revoked":        {revoked, "did not accept that key"},
		"unknown":        {token.NewPrefixed("wit").Full, "did not accept that key"},
		"Songstead key":  {h.keys["songstead/alice"], "That is not a Witmoot API key"},
		"uppercase":      {"wit_" + strings.ToUpper(h.keys["witmoot/alice"][4:]), "That is not a Witmoot API key"},
		"bearer in form": {"Bearer " + h.keys["witmoot/alice"], "That is not a Witmoot API key"},
	} {
		if w := h.connect("witmoot", "alice", test.key); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), test.message) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
		if _, err := h.stored("witmoot", "alice"); err != errHubNotConnected {
			t.Fatalf("%s was stored", name)
		}
	}
	wm.personal = true
	if w := h.connect("witmoot", "alice", h.keys["witmoot/alice"]); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "Personal mode") {
		t.Fatalf("Personal mode: %d %s", w.Code, w.Body.String())
	}
	wm.personal = false
	if w := h.connect("witmoot", "alice", h.keys["witmoot/alice"]); w.Code != http.StatusSeeOther {
		t.Fatalf("read-only key refused: %d %s", w.Code, w.Body.String())
	}
	if conn, err := h.stored("witmoot", "alice"); err != nil || conn.key != h.keys["witmoot/alice"] || conn.username != "" {
		t.Fatalf("stored %+v, %v", conn, err)
	}
	// A refused replacement keeps the working key.
	if w := h.connect("witmoot", "alice", revoked); w.Code != http.StatusUnprocessableEntity {
		t.Fatal("a revoked key replaced a working one")
	}
	if conn, _ := h.stored("witmoot", "alice"); conn.key != h.keys["witmoot/alice"] {
		t.Fatal("a refused replacement changed the stored key")
	}
	// A future Witmoot with /api/v1/me is held to exactly ["read"].
	write := wm.key("alice", "read", "write")
	wm.override = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/v1/me" {
			return false
		}
		_, key, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"username": "alice", "scopes": wm.scopes[key]})
		return true
	}
	if w := h.connect("witmoot", "alice", write); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "can do more than read") {
		t.Fatalf("a write key passed a Witmoot with /api/v1/me: %d", w.Code)
	}
}

func TestWitmootWidgetContract(t *testing.T) {
	h := newHubHarness(t)
	h.connectAll()
	h.apps["witmoot"].posts = 5
	w := h.get("/api/witmoot/forum", "alice")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("unread: %d %s", w.Code, w.Body.String())
	}
	var raw map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if got := jsonKeys(t, raw); fmt.Sprint(got) != "[conversations mentioned mentions mentionsUrl replies threads unreadUrl]" {
		t.Fatalf("unread keys %v", got)
	}
	base := h.apps["witmoot"].server.URL
	if raw["conversations"] != float64(5) || raw["replies"] != float64(15) || raw["mentions"] != float64(2) ||
		raw["unreadUrl"] != base+"/recent/unread" || raw["mentionsUrl"] != base+"/recent/mentions" {
		t.Fatalf("unread %v", raw)
	}
	threads, mentioned := raw["threads"].([]any), raw["mentioned"].([]any)
	if len(threads) != 2 || len(mentioned) != 2 {
		t.Fatalf("the widget limit was not applied: %d threads, %d mentions", len(threads), len(mentioned))
	}
	if got := jsonKeys(t, threads[0]); fmt.Sprint(got) != "[board title unread url]" {
		t.Fatalf("thread keys %v", got)
	}
	if got := jsonKeys(t, mentioned[0]); fmt.Sprint(got) != "[author board createdAt title url]" {
		t.Fatalf("mention keys %v", got)
	}
	thread, mention := threads[0].(map[string]any), mentioned[1].(map[string]any)
	if thread["url"] != base+"/topics/12?page=2#post-300" || thread["title"] != "alice topic 0" || thread["unread"] != float64(1) {
		t.Fatalf("thread %v: links must be rebuilt on the configured origin", thread)
	}
	if mention["url"] != base+"/topics/13#post-401" || mention["author"] != "sam" || mention["createdAt"] != "2026-12-09T18:04:00Z" {
		t.Fatalf("mention %v", mention)
	}
	if strings.Contains(w.Body.String(), "forum.example") {
		t.Fatal("a link from the reply reached the browser")
	}
}

// TestWitmootWidgetsShareOnePage checks that two widgets with different
// limits read Witmoot once, and that limiting one does not shorten the other.
func TestWitmootWidgetsShareOnePage(t *testing.T) {
	h := newHubHarness(t)
	store := h.accounts.users["alice"].store
	data := store.Snapshot()
	data.Pages[0].Widgets = append(data.Pages[0].Widgets, Widget{ID: "forum-short", Kind: "witmoot", Title: "Short", Limit: 1})
	if _, err := store.Save(data); err != nil {
		t.Fatal(err)
	}
	h.connectAll()
	wm := h.apps["witmoot"]
	wm.posts = 4
	before := wm.calls.Load()
	var short, long witmootUnread
	for _, read := range []struct {
		path string
		into *witmootUnread
	}{{"/api/witmoot/forum-short", &short}, {"/api/witmoot/forum", &long}, {"/api/witmoot/forum-short", &short}} {
		if err := json.Unmarshal(h.get(read.path, "alice").Body.Bytes(), read.into); err != nil {
			t.Fatal(err)
		}
	}
	if len(short.Threads) != 1 || len(long.Threads) != 2 || len(short.Mentioned) != 1 || len(long.Mentioned) != 2 {
		t.Fatalf("limits: short %d/%d, long %d/%d", len(short.Threads), len(short.Mentioned), len(long.Threads), len(long.Mentioned))
	}
	if got := wm.calls.Load() - before; got != 1 {
		t.Fatalf("three widget reads made %d requests to Witmoot", got)
	}
}

func TestWitmootErrorsAreExplained(t *testing.T) {
	h := newHubHarness(t)
	if w := h.get("/api/witmoot/forum", "alice"); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "Connect Witmoot in Settings") {
		t.Fatalf("not connected: %d %s", w.Code, w.Body.String())
	}
	h.connectAll()
	wm := h.apps["witmoot"]
	wm.personal = true
	if w := h.get("/api/witmoot/forum", "alice"); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "Personal mode") {
		t.Fatalf("Personal mode: %d %s", w.Code, w.Body.String())
	}
	wm.personal = false
	wm.mu.Lock()
	wm.scopes[h.keys["witmoot/guest"]] = []string{}
	wm.mu.Unlock()
	if w := h.get("/api/witmoot/forum", "guest"); w.Code != http.StatusServiceUnavailable ||
		!strings.Contains(w.Body.String(), "can no longer read your unread replies") || strings.Contains(w.Body.String(), "Personal mode") {
		t.Fatalf("insufficient scope: %d %s", w.Code, w.Body.String())
	}
	h.hubs.client("witmoot").cache = newTTLCache[string, any](hubMaxCached)
	wm.mu.Lock()
	wm.revoked[h.keys["witmoot/alice"]] = true
	wm.mu.Unlock()
	if w := h.get("/api/witmoot/forum", "alice"); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "no longer accepts your key") {
		t.Fatalf("revoked: %d %s", w.Code, w.Body.String())
	}
	wm.server.Close()
	h.hubs.client("witmoot").cache = newTTLCache[string, any](hubMaxCached)
	if w := h.get("/api/witmoot/forum", "alice"); w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "Could not reach Witmoot") {
		t.Fatalf("unreachable: %d %s", w.Code, w.Body.String())
	}
}

// TestOnlyWitmootReadsAForbiddenRefusalAsPersonalMode checks that another
// app's 403 "forbidden" still means the key may not read.
func TestOnlyWitmootReadsAForbiddenRefusalAsPersonalMode(t *testing.T) {
	h := newHubHarness(t)
	h.connectAll()
	h.apps["songstead"].override = func(w http.ResponseWriter, r *http.Request) bool {
		h.apps["songstead"].refuse(w, http.StatusForbidden, "", "forbidden")
		return true
	}
	if w := h.get("/api/songstead/music", "alice"); w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "Personal mode") ||
		!strings.Contains(w.Body.String(), "can no longer read") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	// A Witmoot 403 whose body is not the documented JSON is a scope refusal.
	h.apps["witmoot"].override = func(w http.ResponseWriter, r *http.Request) bool {
		http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
		return true
	}
	if w := h.get("/api/witmoot/forum", "alice"); w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "Personal mode") {
		t.Fatalf("plain-text 403: %d %s", w.Code, w.Body.String())
	}
}

func witmootPage(change func(map[string]any)) string {
	reply := (&fakeHubApp{posts: 3}).unread("alice", 1)
	change(reply)
	raw, _ := json.Marshal(reply)
	return string(raw)
}

func witmootThreadPage(change func(map[string]any)) string {
	return witmootPage(func(r map[string]any) { change(r["replies"].([]map[string]any)[0]) })
}

func witmootMentionPage(change func(map[string]any)) string {
	return witmootPage(func(r map[string]any) { change(r["mentions"].([]map[string]any)[0]) })
}

func TestWitmootAdversarialReplies(t *testing.T) {
	cases := map[string]string{
		"not JSON":       "<html>",
		"too large":      witmootPage(func(map[string]any) {}) + strings.Repeat(" ", hubMaxJSON),
		"second page":    witmootPage(func(r map[string]any) { r["page"] = 2 }),
		"skips a page":   witmootPage(func(r map[string]any) { r["next_page"] = 3 }),
		"no page":        witmootPage(func(r map[string]any) { delete(r, "page") }),
		"no counts":      witmootPage(func(r map[string]any) { delete(r, "counts") }),
		"negative count": witmootPage(func(r map[string]any) { r["counts"].(map[string]any)["mentions"] = -1 }),
		"missing count":  witmootPage(func(r map[string]any) { delete(r["counts"].(map[string]any), "replies") }),
		"null replies":   witmootPage(func(r map[string]any) { r["replies"] = nil }),
		"null mentions":  witmootPage(func(r map[string]any) { r["mentions"] = nil }),
		"too many replies": witmootPage(func(r map[string]any) {
			replies := (&fakeHubApp{posts: 20}).unread("a", 1)["replies"].([]map[string]any)
			r["replies"] = append(replies, map[string]any{"conversation_id": 99, "title": "t", "board_id": 1, "board": "b", "unread": 1,
				"url": "https://forum.example/topics/99#post-1"})
		}),
		"repeated conversation": witmootPage(func(r map[string]any) {
			r["replies"].([]map[string]any)[1]["conversation_id"] = 12
			r["replies"].([]map[string]any)[1]["url"] = "https://forum.example/topics/12#post-301"
		}),
		"repeated mention":          witmootPage(func(r map[string]any) { r["mentions"].([]map[string]any)[1]["post_id"] = 400 }),
		"link to another topic":     witmootThreadPage(func(p map[string]any) { p["url"] = "https://forum.example/topics/99?page=2#post-300" }),
		"link with an extra query":  witmootThreadPage(func(p map[string]any) { p["url"] = "https://forum.example/topics/12?page=2&next=x#post-300" }),
		"link without a post":       witmootThreadPage(func(p map[string]any) { p["url"] = "https://forum.example/topics/12?page=2" }),
		"link to a script":          witmootThreadPage(func(p map[string]any) { p["url"] = "javascript:alert(1)//topics/12#post-1" }),
		"link with credentials":     witmootThreadPage(func(p map[string]any) { p["url"] = "https://a:b@forum.example/topics/12#post-1" }),
		"link with encoded slash":   witmootThreadPage(func(p map[string]any) { p["url"] = "https://forum.example/x%2Ftopics/12#post-1" }),
		"link to page zero":         witmootThreadPage(func(p map[string]any) { p["url"] = "https://forum.example/topics/12?page=0#post-1" }),
		"link to page 01":           witmootThreadPage(func(p map[string]any) { p["url"] = "https://forum.example/topics/12?page=01#post-1" }),
		"link page twice":           witmootThreadPage(func(p map[string]any) { p["url"] = "https://forum.example/topics/12?page=1&page=2#post-1" }),
		"fragment not a post":       witmootThreadPage(func(p map[string]any) { p["url"] = "https://forum.example/topics/12#top" }),
		"no unread":                 witmootThreadPage(func(p map[string]any) { p["unread"] = 0 }),
		"no board id":               witmootThreadPage(func(p map[string]any) { p["board_id"] = 0 }),
		"blank board":               witmootThreadPage(func(p map[string]any) { p["board"] = " " }),
		"escape in title":           witmootThreadPage(func(p map[string]any) { p["title"] = "lunch\x1b[2J" }),
		"long title":                witmootThreadPage(func(p map[string]any) { p["title"] = strings.Repeat("a", 301) }),
		"mention of another post":   witmootMentionPage(func(p map[string]any) { p["url"] = "https://forum.example/topics/12#post-999" }),
		"mention without author":    witmootMentionPage(func(p map[string]any) { p["author"] = "" }),
		"mention with a local time": witmootMentionPage(func(p map[string]any) { p["created_at"] = "2026-12-09 18:04" }),
		"mention line break":        witmootMentionPage(func(p map[string]any) { p["author"] = "sam\nroot" }),
		"mention with no post":      witmootMentionPage(func(p map[string]any) { p["post_id"] = 0 }),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHubHarness(t)
			h.connectAll()
			h.apps["witmoot"].override = func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/api/v1/unread" {
					return false
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
				return true
			}
			if w := h.get("/api/witmoot/forum", "alice"); w.Code != http.StatusBadGateway {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
		})
	}
}

// Property: whatever link a reply holds, a link Overlook accepts is on the
// configured origin, under /topics/{conversation}, and points at a post.
func TestWitmootLinksStayOnTheConfiguredOrigin(t *testing.T) {
	base, _ := url.Parse("https://forum.example.org/witmoot")
	client := &hubClient{app: witmootHub, base: base}
	property := func(scheme, host, prefix, page, fragment string, conversation uint16) bool {
		raw := scheme + "://" + host + "/" + prefix + "/topics/" + fmt.Sprint(conversation) + "?page=" + page + "#" + fragment
		link, ok := client.witmootLink(raw, int64(conversation), 0)
		if !ok {
			return true
		}
		parsed, err := url.Parse(link)
		return err == nil && parsed.Host == "forum.example.org" && parsed.Scheme == "https" &&
			parsed.Path == fmt.Sprintf("/witmoot/topics/%d", conversation) && witmootPostFragment.MatchString(parsed.Fragment)
	}
	if err := quick.Check(property, nil); err != nil {
		t.Fatal(err)
	}
	if link, ok := client.witmootLink("http://evil.example/any/topics/7?page=3#post-9", 7, 9); !ok || link != "https://forum.example.org/witmoot/topics/7?page=3#post-9" {
		t.Fatalf("a well-formed link was not rebuilt: %q %v", link, ok)
	}
}

func TestWitmootTerminalLines(t *testing.T) {
	h := newHubHarness(t)
	h.connectAll()
	h.apps["witmoot"].posts = 4
	if !strings.Contains(h.service.sshView(t, "alice"), "Forum") {
		t.Fatal("the SSH dashboard leaves out the Witmoot widget")
	}
	v := viewer{key: "alice", Store: h.accounts.users["alice"].store, Name: "alice"}
	d := h.service.viewDashboard(v)
	view := terminalStyle{width: 200}.page(h.service.readPage(t.Context(), v, d, d.Pages[0]))
	base := h.apps["witmoot"].server.URL
	for _, want := range []string{"10 unread replies in 4 conversations · 2 mentions", "- alice topic 0 (The kitchen table): 1 new",
		base + "/topics/12?page=2#post-300", "2 more conversations", "Mentions", "- sam in alice topic 1 (The kitchen table) · 2026-12-09 18:04 UTC",
		base + "/recent/unread"} {
		if !strings.Contains(view, want) {
			t.Errorf("terminal view lacks %q in:\n%s", want, view)
		}
	}
	if got := witmootLines(witmootUnread{UnreadURL: "https://forum.example/recent/unread"}); !strings.HasPrefix(got, "Nothing unread in Witmoot.") {
		t.Fatalf("empty: %q", got)
	}
	if got := witmootLines(witmootUnread{Conversations: 1, Replies: 1, Mentions: 1}); !strings.HasPrefix(got, "1 unread reply in 1 conversation · 1 mention\n1 more conversation\n1 more mention\n") {
		t.Fatalf("singular: %q", got)
	}
	property := func(title, board, author string) bool {
		title, board, author = "\x1b[2J"+title, board+"\x07", "\u0085"+author
		out := witmootLines(witmootUnread{Conversations: 2, Mentions: 2, Threads: []witmootThread{{Title: title, Board: board, Unread: 1, URL: "https://f.example/topics/1#post-1"}},
			Mentioned: []witmootMention{{Title: title, Board: board, Author: author, CreatedAt: time.Unix(0, 0).UTC(), URL: "https://f.example/topics/1#post-2"}}})
		return !strings.ContainsFunc(out, func(r rune) bool { return r != '\n' && (r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0)) })
	}
	if err := quick.Check(property, nil); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"text", "json", "ansi"} {
		w := h.do(httptest.NewRequest(http.MethodGet, hubSite+"/terminal/widgets/forum?format="+format, nil), "alice")
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "alice topic 0") {
			t.Errorf("terminal %s: %d", format, w.Code)
		}
	}
}

func TestWitmootSchemaAndLimits(t *testing.T) {
	settings := openTestSettings(t, t.TempDir())
	accounts := 0
	insert := func(app, key string) error {
		// Each row gets its own account, so only the key's CHECK can refuse it.
		accounts++
		_, err := settings.db.Exec("INSERT INTO hub_connections(account_key,app,api_key,username,connected_at) VALUES(?,?,?,'',1)",
			fmt.Sprint("account-", accounts), app, key)
		return err
	}
	if err := insert("witmoot", token.NewPrefixed("wit").Full); err != nil {
		t.Fatalf("a Witmoot key was refused: %v", err)
	}
	for name, row := range map[string][2]string{
		"Folkweave key as Witmoot":       {"witmoot", token.NewPrefixed("fwk").Full},
		"Witmoot key as Songstead":       {"songstead", token.NewPrefixed("wit").Full},
		"short Witmoot key":              {"witmoot", token.NewPrefixed("wit").Full[:48]},
		"Folkweave key as Witmoot again": {"witmoot", "fwk_" + token.NewPrefixed("wit").Full[4:]},
	} {
		if err := insert(row[0], row[1]); err == nil {
			t.Errorf("%s was stored", name)
		}
	}
	for limit, ok := range map[int]bool{1: true, 20: true, 0: false, 21: false, -1: false} {
		d := initial(nil)
		d.Pages[0].Widgets = append(d.Pages[0].Widgets, Widget{ID: "forum", Kind: "witmoot", Title: "Forum", Limit: limit})
		if err := validate(d); (err == nil) != ok {
			t.Errorf("limit %d: %v", limit, err)
		}
	}
}
