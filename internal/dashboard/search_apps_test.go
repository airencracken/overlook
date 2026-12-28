// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"fmt"
	"html"
	"image"
	"image/png"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/airencracken/comfylib/suite"
)

// searchHarness connects owner to a stand-in for every app. Each finds
// nothing until a test says otherwise.
func searchHarness(t *testing.T) (*appsHarness, map[string]*connectApp) {
	t.Helper()
	apps := map[string]*connectApp{}
	var fixed []suite.App
	for _, id := range connectable {
		apps[id] = newConnectApp(t, id)
		apps[id].search = answerJSON(200, `{"items":[],"more":false}`)
		fixed = append(fixed, suite.App{ID: id, URL: apps[id].server.URL})
	}
	h := newAppsHarness(t, fixed, nil)
	for _, id := range connectable {
		h.connectTo("owner", id)
	}
	return h, apps
}

func (h *appsHarness) find(user, query string) string {
	h.t.Helper()
	w := h.send(user, http.MethodGet, "/search?"+url.Values{"q": {query}}.Encode(), nil)
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || w.Header().Get("Cache-Control") != "no-store" ||
		w.Header().Get("Referrer-Policy") != "same-origin" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") || !strings.HasSuffix(strings.TrimSpace(w.Body.String()), "</html>") {
		h.t.Fatal(w.Code, w.Header(), w.Body)
	}
	return w.Body.String()
}

// shownResults are the results on a page as "address title | text | meta".
func shownResults(page string) []string {
	var out []string
	for _, item := range regexp.MustCompile(`(?s)<li>(.*?)</li>`).FindAllStringSubmatch(page, -1) {
		link := regexp.MustCompile(`(?s)<a href="([^"]*)" rel="noreferrer">(.*?)</a>`).FindStringSubmatch(item[1])
		text := ""
		if m := regexp.MustCompile(`(?s)<p>(.*?)</p>`).FindStringSubmatch(item[1]); m != nil {
			text = m[1]
		}
		meta := regexp.MustCompile(`(?s)<p class="help">(.*?)</p>`).FindStringSubmatch(item[1])[1]
		meta = regexp.MustCompile(`<[^>]*>`).ReplaceAllString(meta, "")
		out = append(out, html.UnescapeString(link[1]+" "+link[2]+" | "+text+" | "+meta))
	}
	return out
}

func TestSearchContract(t *testing.T) {
	h, apps := searchHarness(t)
	const at = `"at":"2026-08-03T09:00:00Z","url":"https://evil.example/"`
	for _, test := range []struct{ app, item, path, title, text, meta string }{
		{"tidings", `{"kind":"story","id":7,"page_id":7,"from":"City news","text":"at the lake","about":"A new trail",` + at + `}`, "/story/7", "A new trail", "at the lake", "City news · Aug 3, 2026"},
		{"witmoot", `{"kind":"conversation","id":9,"page_id":9,"from":"sam","about":"Lake?","group":"Kitchen",` + at + `}`, "/topics/9", "Lake?", "", "Started by sam in Kitchen · last post Aug 3, 2026"},
		{"folkweave", `{"kind":"post","id":4,"page_id":4,"from":"Sam","text":"To the lake",` + at + `}`, "/posts/4", "To the lake", "", "Sam posted · Aug 3, 2026"},
		{"folkweave", `{"kind":"reply","id":31,"page_id":4,"from":"Sam","text":"That lake",` + at + `}`, "/posts/4#reply-31", "That lake", "", "Sam replied · Aug 3, 2026"},
		{"folkweave", `{"kind":"photo","id":4,"page_id":4,"from":"Sam","text":"Lake at dusk","photo":"aB_9-x",` + at + `}`, "/posts/4/photos/aB_9-x", "Lake at dusk", "", "Photo by Sam · Aug 3, 2026"},
		{"songstead", `{"kind":"song","id":3,"page_id":3,"from":"sam","text":"by the lake","about":"Porchlight","group":"Band",` + at + `}`, "/recommendations/3", "Porchlight", "by the lake", "Shared by sam with Band · Aug 3, 2026"},
		{"songstead", `{"kind":"comment","id":5,"page_id":3,"from":"sam","text":"Lake song","about":"Porchlight",` + at + `}`, "/recommendations/3#comment-5", "Lake song", "", "sam commented on Porchlight · Aug 3, 2026"},
		{"imvault", `{"kind":"album","id":"lake-2026","from":"sam","text":"","about":"Lake","files":1,` + at + `}`, "/a/lake-2026", "Lake", "", "Album by sam, 1 item · made Aug 3, 2026"},
		{"imvault", `{"kind":"photo","id":"ab12","from":"alex","text":"","about":"lake.jpg","taken":"2026-08-01",` + at + `}`, "/f/ab12", "lake.jpg", "", "Your photo · taken Aug 1, 2026"},
		{"imvault", `{"kind":"clip","id":"ab13","from":"alex","text":"A swim","about":"lake.mp4",` + at + `}`, "/f/ab13", "A swim", "", "Your clip · added Aug 3, 2026"},
	} {
		app := apps[test.app]
		var asked *http.Request
		app.set(func() {
			app.search = func(w http.ResponseWriter, r *http.Request) {
				asked = r
				answerJSON(200, `{"items":[`+test.item+`],"more":true}`)(w, r)
			}
		})
		page := h.find("owner", " lake & sea ")
		want := app.server.URL + test.path + " " + test.title + " | " + test.text + " | " + test.meta
		if got := shownResults(page); len(got) != 1 || got[0] != want {
			t.Errorf("%s: %q, want %q", test.app, got, want)
		}
		if asked.Method != http.MethodGet || asked.URL.RawQuery != "limit=5&q=lake+%26+sea" || !strings.HasPrefix(asked.Header.Get("Authorization"), "Bearer ") || asked.Header.Get("Referer") != "" {
			t.Errorf("%s was asked %s %s %v", test.app, asked.Method, asked.URL, asked.Header)
		}
		own := map[string]string{"tidings": "/?q=lake+%26+sea&view=search", "imvault": "/gallery?q=lake+%26+sea"}[test.app]
		if own == "" {
			own = "/search?q=lake+%26+sea"
		}
		if link := `<a href="` + html.EscapeString(app.server.URL+own) + `" rel="noreferrer">All results in ` + appName(test.app); !strings.Contains(html.UnescapeString(page), html.UnescapeString(link)) {
			t.Errorf("%s has no link to its own search: %s", test.app, page)
		}
		if strings.Contains(page, ">All albums</a>") != strings.Contains(test.item, `"album"`) {
			t.Errorf("%s: albums link", test.app)
		}
		if strings.Contains(page, "evil.example") || strings.Contains(page, "<title>lake") || !strings.Contains(page, `value="lake &amp; sea"`) {
			t.Errorf("%s: %s", test.app, page)
		}
		app.set(func() { app.search = answerJSON(200, `{"items":[],"more":false}`) })
	}
	if page := h.find("owner", "lake"); !strings.Contains(page, "Nothing matches in your dashboard, Tidings, Imvault, Witmoot, Folkweave or Songstead.") || strings.Contains(page, "<section") {
		t.Error("nothing found:", page)
	}
}

// Whatever way an app fails, it gets one line and the others still show.
func TestSearchSaysHowEachAppAnswered(t *testing.T) {
	h, apps := searchHarness(t)
	h.service.searchTime, h.service.searchPause = 300*time.Millisecond, 20*time.Millisecond
	folkweave := apps["folkweave"]
	folkweave.set(func() {
		folkweave.search = answerJSON(200, `{"items":[{"kind":"post","id":4,"page_id":4,"from":"Sam","text":"To the lake","at":"2026-08-03T09:00:00Z"}],"more":false}`)
	})
	for id, app := range apps {
		if id == "folkweave" {
			continue
		}
		name := appName(id)
		own := html.EscapeString(searchApps[id].all(mustURL(t, app.server.URL), "lake").String())
		for _, test := range []struct {
			how    string
			answer http.HandlerFunc
			want   string
		}{
			{"older", nil, "This version of " + name + " can’t be searched from here yet. <a href=\"" + own + `" rel="noreferrer">Search in ` + name},
			{"approved for less", answerJSON(403, `{"error":"approval_needed","message":"Connect again."}`), "You connected " + name + ` before Overlook could search there. <a href="/settings/apps?again=` + id + `">`},
			{"revoked", answerJSON(401, `{}`), name + " no longer accepts this connection."},
			{"refused", answerJSON(403, `{"error":"forbidden"}`), name + ` did not answer. <a href="` + own + `" rel="noreferrer">Search there instead`},
			{"broken", answerJSON(500, `approval_needed`), name + " did not answer."},
			{"a redirect outside", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/elsewhere", http.StatusSeeOther) }, name + " did not answer."},
			{"slow", func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }, name + " did not answer."},
			{"slow to finish", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"items":[`))
				_ = http.NewResponseController(w).Flush()
				<-r.Context().Done()
			}, name + " did not answer."},
		} {
			app.set(func() { app.search = test.answer })
			started := time.Now()
			page := h.find("owner", "lake")
			if !strings.Contains(page, test.want) || strings.Count(page, "To the lake") != 1 || strings.Count(page, "<section") != 1 {
				t.Errorf("%s, %s: no %q in %s", id, test.how, test.want, page)
			}
			if took := time.Since(started); took > 2*time.Second {
				t.Errorf("%s, %s took %s", id, test.how, took)
			}
			for _, code := range []string{"approval_needed", "Connect again.", "forbidden"} {
				if strings.Contains(page, code) {
					t.Errorf("%s, %s: the page repeats the app's words %q", id, test.how, code)
				}
			}
		}
		app.set(func() { app.search = answerJSON(200, `{"items":[],"more":false}`) })
	}
	// Several that need approval share one line and one link.
	for _, id := range []string{"songstead", "tidings", "witmoot"} {
		apps[id].set(func() { apps[id].search = answerJSON(403, `{"error":"approval_needed"}`) })
	}
	if page := h.find("owner", "lake"); !strings.Contains(page, `You connected Tidings, Witmoot and Songstead before Overlook could search there. <a href="/settings/apps?again=tidings&#43;witmoot&#43;songstead">`) &&
		!strings.Contains(page, `<a href="/settings/apps?again=tidings+witmoot+songstead">`) {
		t.Error("one line for three apps:", page)
	}
	settings := h.send("owner", http.MethodGet, "/settings/apps?again=tidings+witmoot+songstead", nil).Body.String()
	for _, words := range []string{"You connected Tidings before Overlook could show what people send you there or search it.", "You connected Witmoot before Overlook could search it."} {
		if !strings.Contains(settings, words) {
			t.Errorf("the apps page does not say %q", words)
		}
	}
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// Quick apps show while a slow one is still looking.
func TestSearchShowsQuickAppsFirst(t *testing.T) {
	h, apps := searchHarness(t)
	h.service.searchPause = 50 * time.Millisecond
	release := make(chan struct{})
	tidings, songstead := apps["tidings"], apps["songstead"]
	tidings.set(func() {
		tidings.search = func(w http.ResponseWriter, r *http.Request) {
			<-release
			answerJSON(200, `{"items":[{"kind":"story","id":7,"page_id":7,"from":"News","text":"","about":"Slow lake","at":"2026-08-03T09:00:00Z"}],"more":false}`)(w, r)
		}
	})
	songstead.set(func() {
		songstead.search = answerJSON(200, `{"items":[{"kind":"song","id":3,"page_id":3,"from":"sam","text":"","about":"Quick lake","at":"2026-08-03T09:00:00Z"}],"more":false}`)
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = strings.TrimPrefix(strings.TrimPrefix(h.site, "https://"), "http://")
		h.service.ServeHTTP(w, r)
	}))
	defer server.Close()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/search?q=lake", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.AddCookie(h.cookies["owner"])
	response, err := server.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	var early strings.Builder
	buffer := make([]byte, 4096)
	for !strings.Contains(early.String(), "Still waiting for Tidings.") {
		n, err := response.Body.Read(buffer)
		early.Write(buffer[:n])
		if err != nil {
			t.Fatal(err, early.String())
		}
	}
	if !strings.Contains(early.String(), "Quick lake") || strings.Contains(early.String(), "Slow lake") {
		t.Fatal("before the slow app answered:", early.String())
	}
	close(release)
	rest, err := io.ReadAll(response.Body)
	if err != nil || !strings.Contains(string(rest), "Slow lake") || strings.Contains(string(rest), "Quick lake") || !strings.Contains(string(rest), "Nothing found in your dashboard, Imvault, Witmoot or Folkweave.") {
		t.Fatal("after it did:", string(rest), err)
	}
}

// Each member's search uses only their own connections, and nobody without
// an account can search at all.
func TestSearchIsPrivate(t *testing.T) {
	h, apps := searchHarness(t)
	h.connectTo("guest", "witmoot")
	keys := map[string][]string{}
	var mu sync.Mutex
	for id, app := range apps {
		app.set(func() {
			app.search = func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				keys[id] = append(keys[id], r.Header.Get("Authorization"))
				mu.Unlock()
				answerJSON(200, `{"items":[],"more":false}`)(w, r)
			}
		})
	}
	h.find("owner", "lake")
	page := h.find("guest", "lake")
	if !strings.Contains(page, "Not connected: Tidings, Imvault, Folkweave and Songstead.") || !strings.Contains(page, "Nothing matches in your dashboard or Witmoot.") {
		t.Error("guest sees", page)
	}
	for id, used := range keys {
		want := 1
		if id == "witmoot" {
			want = 2
		}
		if len(used) != want || want == 2 && used[0] == used[1] {
			t.Errorf("%s was asked with %d keys", id, len(used))
		}
	}
	clear(keys)
	if w := h.send("", http.MethodGet, "/search?q=lake", nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Error("signed out:", w.Code, w.Header())
	}
	// Nothing is asked before somebody searches, or for another site.
	if page := h.send("owner", http.MethodGet, "/search", nil).Body.String(); !strings.Contains(page, "Looks in the dates and to-dos on your own pages and in Tidings, Imvault, Witmoot, Folkweave and Songstead") {
		t.Error("the empty page:", page)
	}
	if page := h.send("owner", http.MethodGet, "/search?q=lake", nil, "Sec-Fetch-Site", "cross-site").Body.String(); !strings.Contains(page, "Another site opened this search.") || !strings.Contains(page, `value="lake"`) {
		t.Error("another site's search:", page)
	}
	h.send("owner", http.MethodHead, "/search?q=lake", nil)
	for _, query := range []string{"q=%zz", "q=a&q=b", "q=a%00b", "q=%ff", "q=" + strings.Repeat("x", 101), "q=" + strings.Repeat("w+", 17), "q=" + url.QueryEscape(strings.Repeat("\U0001d54f", 76))} {
		w := h.send("owner", http.MethodGet, "/search?"+query, nil)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `role="alert"`) {
			t.Errorf("%q: %d", query, w.Code)
		}
	}
	if len(keys) != 0 {
		t.Error("the apps were asked", keys)
	}
	// Without sign-in there is no account to search for.
	open := NewHandler(terminalStore(t, "open"), Config{Apps: []suite.App{{ID: "witmoot", URL: apps["witmoot"].server.URL}}})
	for path, want := range map[string]string{"/search?q=lake": "only once it asks people to sign in", "/": `id="search"`} {
		w := httptest.NewRecorder()
		open.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) || strings.Contains(w.Body.String(), `value="apps"`) || strings.Contains(w.Body.String(), "Not connected") {
			t.Error("without sign-in", path, w.Code, w.Body)
		}
	}
	if w := h.send("owner", http.MethodPost, "/search", url.Values{"q": {"lake"}}); w.Code != http.StatusMethodNotAllowed {
		t.Error("POST", w.Code)
	}
}

func TestSearchChoiceInTheSearchBox(t *testing.T) {
	h, _ := searchHarness(t)
	page := h.send("owner", http.MethodGet, "/", nil).Body.String()
	web, apps := strings.Index(page, `<option value="web"`), strings.Index(page, `<option value="apps" data-label="Search your apps" data-url="/search">Your apps</option>`)
	if web < 0 || apps < web || !strings.Contains(page, `action="https://duckduckgo.com/"`) || !strings.Contains(page, `<a href="/search">Search your apps</a> works without it.`) {
		t.Error("the search box:", web, apps)
	}
	none := newAppsHarness(t, nil, nil)
	if page := none.send("owner", http.MethodGet, "/", nil).Body.String(); strings.Contains(page, `value="apps"`) || strings.Contains(page, `href="/search"`) {
		t.Error("a dashboard without apps offers to search them")
	}
	if page := none.find("owner", "lake"); !strings.Contains(page, "There are no apps to search yet.") {
		t.Error("without apps:", page)
	}
}

func TestSearchHostileReplies(t *testing.T) {
	h, apps := searchHarness(t)
	app := apps["folkweave"]
	set := func(answer http.HandlerFunc) { app.set(func() { app.search = answer }) }
	item := func(more string) string {
		return `{"kind":"post","id":4,"page_id":4,"from":"Sam","text":"Good","at":"2026-08-03T09:00:00Z"` + more + `}`
	}
	for name, answer := range map[string]http.HandlerFunc{
		"not JSON":   answerJSON(200, `<html>`),
		"no items":   answerJSON(200, `{"more":false}`),
		"null items": answerJSON(200, `{"items":null,"more":false}`),
		"no more":    answerJSON(200, `{"items":[]}`),
		"too many":   answerJSON(200, `{"items":[`+strings.TrimSuffix(strings.Repeat(item("")+",", searchLimit+1), ",")+`],"more":false}`),
		"huge":       answerJSON(200, `{"items":[],"more":false,"x":"`+strings.Repeat("x", hubMaxJSON)+`"}`),
		"padded":     answerJSON(200, `{"items":[],"more":false}`+strings.Repeat(" ", hubMaxJSON)),
		"another type": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`{"items":[],"more":false}`))
		},
	} {
		set(answer)
		if page := h.find("owner", "lake"); !strings.Contains(page, "Folkweave did not answer.") {
			t.Errorf("%s: %s", name, page)
		}
	}
	for name, bad := range map[string]string{
		"another app's kind": `,"kind":"story"`, "no kind": `,"kind":""`, "no ID": `,"id":0`, "a path for an ID": `,"id":"../../x"`, "a fraction": `,"id":1.5`,
		"no page": `,"page_id":-7`, "a null page": `,"page_id":null`, "nobody": `,"from":"\u0000\u202e"`, "no text": `,"text":"\u200b"`, "huge text": `,"text":"` + strings.Repeat("x", 1001) + `"`,
		"a photo elsewhere": `,"kind":"photo","photo":"../../settings"`, "a repeat": ``,
	} {
		set(answerJSON(200, `{"items":[`+item("")+`,`+item(`,"id":5,"page_id":5`+bad)+`,`+item("")+`],"more":false}`))
		got := shownResults(h.find("owner", "lake"))
		want := 1
		if name == "a repeat" {
			want = 2 // the changed item is a second post here; only the third repeats
		}
		if len(got) != want {
			t.Errorf("%s: %q", name, got)
		}
	}
	for name, at := range map[string]string{"no date": `null`, "a date to come": `"2999-01-01T00:00:00Z"`, "the epoch": `"1970-01-01T00:00:00Z"`} {
		set(answerJSON(200, `{"items":[`+item(`,"at":`+at)+`],"more":false}`))
		if got := shownResults(h.find("owner", "lake")); len(got) != 1 || !strings.HasSuffix(got[0], "| Sam posted") {
			t.Errorf("%s: %q", name, got)
		}
	}
	set(answerJSON(200, `{"items":[`+item(`,"text":"<script>alert(1)</script> https://photos.example/s/shr_secret \u202eend"`)+`],"more":false}`))
	if page := h.find("owner", `"><script>alert(2)</script>`); strings.Contains(page, "<script") || strings.Contains(page, "shr_secret") || strings.Contains(page, "\u202e") || !strings.Contains(page, "photos.example end") {
		t.Error("hostile text:", page)
	}
	imvault := apps["imvault"]
	imvault.set(func() {
		imvault.search = answerJSON(200, `{"items":[
			{"kind":"album","id":"../x","from":"sam","about":"Bad album"},{"kind":"photo","id":"AB/..","from":"sam","about":"Bad photo"},
			{"kind":"photo","id":"ab12","from":"sam","about":"Odd thumb","thumb_url":"https://evil.example/f/ab12/thumb?v=0123456789abcdef&x=1"},
			{"kind":"photo","id":"ab13","from":"sam","about":"Fine thumb","taken":"yesterday","thumb_url":"https://evil.example/f/ab13/thumb?v=0123456789abcdef"}],"more":false}`)
	})
	page := h.find("owner", "lake")
	if strings.Contains(page, "Bad ") || strings.Contains(page, "evil.example") || strings.Count(page, "<img") != 1 || !strings.Contains(page, `src="/api/search/photos/ab13/0123456789abcdef"`) {
		t.Error("hostile Imvault reply:", page)
	}
}

func TestSearchPhotosUseTheViewersKey(t *testing.T) {
	h, apps := searchHarness(t)
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	app := apps["imvault"]
	var asked []string
	app.set(func() {
		app.search = func(w http.ResponseWriter, r *http.Request) {
			asked = append(asked, r.URL.RequestURI()+" "+r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(append(picture.Bytes(), "camera serial"...))
		}
	})
	const path = "/api/search/photos/ab12/0123456789abcdef"
	w := h.send("owner", http.MethodGet, path, nil)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("Cache-Control") != "private, no-store" ||
		w.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" || strings.Contains(w.Body.String(), "camera serial") {
		t.Fatal(w.Code, w.Header())
	}
	if len(asked) != 1 || !strings.HasPrefix(asked[0], "/f/ab12/thumb?v=0123456789abcdef Bearer imv_") {
		t.Error("Imvault was asked", asked)
	}
	for _, bad := range []string{"/api/search/photos/AB/0123456789abcdef", "/api/search/photos/ab12/x", "/api/search/photos/..%2Fx/0123456789abcdef", "/api/search/photos/ab12/0123456789ABCDEF"} {
		if w := h.send("owner", http.MethodGet, bad, nil); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", bad, w.Code)
		}
	}
	if w := h.send("guest", http.MethodGet, path, nil); w.Code != http.StatusNotFound {
		t.Error("a member without Imvault:", w.Code)
	}
	if w := h.send("owner", http.MethodGet, path, nil, "Sec-Fetch-Site", "cross-site"); w.Code != http.StatusForbidden {
		t.Error("another site:", w.Code)
	}
	if len(asked) != 1 {
		t.Error("Imvault was asked again", asked)
	}
}

// No log line has the words of a search, however the search goes.
func TestSearchLeavesNoTrace(t *testing.T) {
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	h, apps := searchHarness(t)
	h.service.searchTime, h.service.searchPause = 100*time.Millisecond, 10*time.Millisecond
	apps["tidings"].set(func() { apps["tidings"].search = func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() } })
	apps["witmoot"].set(func() { apps["witmoot"].search = answerJSON(500, `{}`) })
	apps["songstead"].server.Close()
	h.find("owner", "zanzibar")
	if w := h.send("owner", http.MethodGet, "/search?q=zanzibar&q=zanzibar", nil); strings.Contains(w.Body.String(), "zanzibar") {
		t.Error("a refused search is repeated")
	}
	// The browser going away, and a broken settings database.
	r := httptest.NewRequest(http.MethodGet, h.site+"/search?q=zanzibar", nil)
	r.AddCookie(h.cookies["owner"])
	h.service.ServeHTTP(brokenWriter{}, r)
	if err := h.settings.Close(); err != nil {
		t.Fatal(err)
	}
	h.send("owner", http.MethodGet, "/search?q=zanzibar", nil)
	if !strings.Contains(log.String(), "search: load connection") {
		t.Error("a broken database was not logged:", log.String())
	}
	if strings.Contains(strings.ToLower(log.String()), "zanzibar") {
		t.Error("the log has the search:", log.String())
	}
}

type brokenWriter struct{}

func (brokenWriter) Header() http.Header       { return http.Header{} }
func (brokenWriter) WriteHeader(int)           {}
func (brokenWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

// However the apps answer and in whatever order, each is on the page once:
// as a section, or in one line.
func TestSearchAccountsForEveryApp(t *testing.T) {
	h, apps := searchHarness(t)
	h.service.searchTime, h.service.searchPause = 60*time.Millisecond, 10*time.Millisecond
	random := rand.New(rand.NewPCG(7, 8))
	for round := range 40 {
		var found []string
		for _, id := range connectable {
			kind := map[string]string{"tidings": "story", "imvault": "photo", "witmoot": "conversation", "folkweave": "post", "songstead": "song"}[id]
			ref := "4"
			if id == "imvault" {
				ref = `"ab12"`
			}
			answers := []http.HandlerFunc{nil, answerJSON(200, `{"items":[],"more":false}`), answerJSON(403, `{"error":"approval_needed"}`), answerJSON(401, `{}`),
				answerJSON(500, ``), func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
				answerJSON(200, fmt.Sprintf(`{"items":[{"kind":%q,"id":%s,"page_id":%s,"from":"sam","text":"Hit","about":"Hit"}],"more":false}`, kind, ref, ref))}
			n := random.IntN(len(answers))
			delay := time.Duration(random.IntN(25)) * time.Millisecond
			if n == len(answers)-1 {
				found = append(found, id)
			}
			apps[id].set(func() {
				apps[id].search = answers[n]
				if answers[n] != nil {
					apps[id].search = func(w http.ResponseWriter, r *http.Request) { time.Sleep(delay); answers[n](w, r) }
				}
			})
		}
		page := h.find("owner", "lake")
		_, end, _ := strings.Cut(page, `<div class="search-end help">`)
		end = regexp.MustCompile(`(?s)<a .*?</a>`).ReplaceAllString(end, "")
		for _, id := range connectable {
			sections, lines := strings.Count(page, `<h2 id="in-`+id+`">`), strings.Count(end, appName(id))
			if want := slices.Contains(found, id); sections+lines != 1 || (sections == 1) != want {
				t.Fatalf("round %d: %s has %d sections and %d lines, found %v: %s", round, id, sections, lines, found, page)
			}
		}
	}
}

func FuzzSearchWords(f *testing.F) {
	for _, seed := range []string{"q=lake", "q=a&q=b", "q=%ff", "q=" + strings.Repeat("a+", 40), "q=\u202e", "%", ";"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		query, problem := searchWords(raw)
		if problem != "" && query != "" || !utf8.ValidString(query) || strings.TrimSpace(query) != query || strings.ContainsAny(query, "\x00\n\r\t") ||
			utf8.RuneCountInString(query) > searchMaxLength || len(query) > searchMaxBytes || len(strings.Fields(query)) > searchMaxWords {
			t.Fatalf("searchWords(%q) = %q, %q", raw, query, problem)
		}
		for app, search := range searchApps {
			link := search.all(&url.URL{Scheme: "https", Host: "app.example", Path: "/desk"}, query)
			if link.Host != "app.example" || !strings.HasPrefix(link.Path, "/desk/") || link.Query().Get("q") != query {
				t.Fatalf("%s: %s", app, link)
			}
		}
	})
}
