// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/airencracken/comfylib/suite"
)

// forYouHarness connects owner to the stand-ins for every app with the list.
func forYouHarness(t *testing.T) (*appsHarness, map[string]*connectApp) {
	t.Helper()
	apps := map[string]*connectApp{}
	var fixed []suite.App
	for id := range forYouApps {
		apps[id] = newConnectApp(t, id)
		fixed = append(fixed, suite.App{ID: id, URL: apps[id].server.URL})
	}
	h := newAppsHarness(t, fixed, nil)
	for id := range apps {
		h.connectTo("owner", id)
	}
	return h, apps
}

func answerJSON(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func (h *appsHarness) forYou(user, app string) (forYouList, *httptest.ResponseRecorder) {
	h.t.Helper()
	w := h.send(user, http.MethodGet, "/api/for-you/"+app, nil)
	var list forYouList
	if w.Code == http.StatusOK {
		decoder := json.NewDecoder(bytes.NewReader(w.Body.Bytes()))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&list); err != nil || list.Items == nil {
			h.t.Fatalf("%s: %v %s", app, err, w.Body)
		}
	}
	return list, w
}

func waitingItem(kind string, id int64, more string) string {
	return fmt.Sprintf(`{"kind":%q,"id":%d,"page_id":7,"from":"sam","text":"Shall we?","about":"Lunch","at":%q%s}`,
		kind, id, time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), more)
}

func TestForYouContract(t *testing.T) {
	h, apps := forYouHarness(t)
	for _, test := range []struct{ app, kind, link, waiting string }{
		{"tidings", "story", "/story/7?return_to=%2Fshared", "/shared"},
		{"folkweave", "reply", "/posts/7#reply-31", "/replies?new=1"},
		{"folkweave", "followed", "/posts/7#reply-31", "/replies?new=1"},
		{"songstead", "song", "/recommendations/7", "/shelf"},
		{"songstead", "comment", "/recommendations/7#comment-31", "/shelf"},
		{"songstead", "answer", "/recommendations/7#comment-31", "/shelf"},
	} {
		app := apps[test.app]
		var asked *http.Request
		body := `{"items":[` + waitingItem(test.kind, 31, `,"group":"Kitchen band","url":"https://evil.example/"`) + `],"more":true}`
		app.set(func() {
			app.forYou = func(w http.ResponseWriter, r *http.Request) {
				asked = r
				answerJSON(200, body)(w, r)
			}
		})
		list, w := h.forYou("owner", test.app)
		if w.Code != 200 || len(list.Items) != 1 || !list.More || list.Reconnect || list.URL != app.server.URL+test.waiting {
			t.Fatalf("%s %s: %d %s", test.app, test.kind, w.Code, w.Body)
		}
		got := list.Items[0]
		if got.Kind != test.kind || got.From != "sam" || got.Text != "Shall we?" || got.About != "Lunch" || got.Group != "Kitchen band" ||
			got.URL != app.server.URL+test.link || time.Since(got.At) > 2*time.Hour {
			t.Errorf("%s %s: %+v", test.app, test.kind, got)
		}
		if asked.Method != http.MethodGet || asked.URL.RawQuery != "limit=10" || !strings.HasPrefix(asked.Header.Get("Authorization"), "Bearer ") {
			t.Errorf("%s was asked %s %s", test.app, asked.Method, asked.URL)
		}
	}
}

// An app release without the list, and a key whose owner approved less than
// it shows, leave the card without that app and say nothing is wrong.
func TestForYouOlderAppsAndKeys(t *testing.T) {
	h, apps := forYouHarness(t)
	for id, app := range apps {
		if list, w := h.forYou("owner", id); w.Code != 200 || len(list.Items) != 0 || list.Reconnect || list.More {
			t.Errorf("an older %s: %d %s", id, w.Code, w.Body)
		}
		app.set(func() { app.forYou = answerJSON(403, `{"error":"approval_needed","message":"Connect again."}`) })
		if list, w := h.forYou("owner", id); w.Code != 200 || len(list.Items) != 0 || !list.Reconnect {
			t.Errorf("a %s key approved for less: %d %s", id, w.Code, w.Body)
		}
		for name, answer := range map[string]http.HandlerFunc{
			"another refusal":    answerJSON(403, `{"error":"forbidden"}`),
			"a revoked key":      answerJSON(401, `{}`),
			"a server error":     answerJSON(500, `approval_needed`),
			"a redirect outside": func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/elsewhere", http.StatusSeeOther) },
		} {
			app.set(func() { app.forYou = answer })
			if _, w := h.forYou("owner", id); w.Code != http.StatusBadGateway {
				t.Errorf("%s from %s: %d %s", name, id, w.Code, w.Body)
			}
		}
	}
}

func TestForYouIsPrivateAndReadOnly(t *testing.T) {
	h, apps := forYouHarness(t)
	for id, app := range apps {
		kind := map[string]string{"tidings": "story", "folkweave": "reply", "songstead": "song"}[id]
		app.set(func() { app.forYou = answerJSON(200, `{"items":[`+waitingItem(kind, 1, "")+`],"more":false}`) })
		if list, w := h.forYou("owner", id); len(list.Items) != 1 {
			t.Fatalf("%s: %d %s", id, w.Code, w.Body)
		}
		for _, user := range []string{"guest", ""} {
			if _, w := h.forYou(user, id); w.Code == http.StatusOK || strings.Contains(w.Body.String(), "Shall we?") {
				t.Errorf("%s for %q: %d %s", id, user, w.Code, w.Body)
			}
		}
		if w := h.send("owner", http.MethodPost, "/api/for-you/"+id, nil, "X-Dashboard-Request", "1"); w.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s: %d", id, w.Code)
		}
	}
	for _, id := range []string{"witmoot", "imvault", "overlook", ".today", "x"} {
		if _, w := h.forYou("owner", id); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", id, w.Code)
		}
	}
	bare := NewService(terminalStore(t, "x"), Config{})
	w := httptest.NewRecorder()
	bare.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost/api/for-you/tidings", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("without sign-in: %d", w.Code)
	}
}

// One app that answers slowly or badly leaves the others alone.
func TestForYouAppsFailAlone(t *testing.T) {
	h, apps := forYouHarness(t)
	release := make(chan struct{})
	apps["tidings"].set(func() { apps["tidings"].forYou = func(http.ResponseWriter, *http.Request) { <-release } })
	apps["folkweave"].set(func() { apps["folkweave"].down = true })
	apps["songstead"].set(func() {
		apps["songstead"].forYou = answerJSON(200, `{"items":[`+waitingItem("song", 1, "")+`],"more":false}`)
	})
	slow := make(chan struct{})
	go func() {
		defer close(slow)
		h.send("owner", http.MethodGet, "/api/for-you/tidings", nil)
	}()
	if _, w := h.forYou("owner", "folkweave"); w.Code != http.StatusBadGateway || strings.Contains(w.Body.String(), "127.0.0.1") {
		t.Errorf("down: %d %s", w.Code, w.Body)
	}
	if list, w := h.forYou("owner", "songstead"); len(list.Items) != 1 {
		t.Errorf("beside a slow app: %d %s", w.Code, w.Body)
	}
	select {
	case <-slow:
		t.Error("the slow app was not slow")
	default:
	}
	close(release)
	<-slow
}

func TestForYouIsAlwaysFreshAndShared(t *testing.T) {
	h, apps := forYouHarness(t)
	app := apps["folkweave"]
	var asked atomic.Int32
	release := make(chan struct{})
	app.set(func() {
		app.forYou = func(w http.ResponseWriter, r *http.Request) {
			asked.Add(1)
			<-release
			answerJSON(200, `{"items":[],"more":false}`)(w, r)
		}
	})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { h.send("owner", http.MethodGet, "/api/for-you/folkweave", nil) })
	}
	for asked.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(30 * time.Millisecond)
	close(release)
	wg.Wait()
	if got := asked.Load(); got != 1 {
		t.Errorf("8 readers at once asked %d times", got)
	}
	h.forYou("owner", "folkweave")
	h.forYou("owner", "folkweave")
	if got := asked.Load(); got != 3 {
		t.Errorf("asked %d times, want 3: the list is kept", got)
	}
}

func TestForYouHostileReplies(t *testing.T) {
	h, apps := forYouHarness(t)
	app := apps["folkweave"]
	good := waitingItem("reply", 1, "")
	set := func(answer http.HandlerFunc) { app.set(func() { app.forYou = answer }) }
	many := strings.TrimSuffix(strings.Repeat(good+",", forYouLimit+1), ",")
	for name, answer := range map[string]http.HandlerFunc{
		"not JSON":    answerJSON(200, `<html>`),
		"no items":    answerJSON(200, `{"more":false}`),
		"null items":  answerJSON(200, `{"items":null,"more":false}`),
		"no more":     answerJSON(200, `{"items":[]}`),
		"too many":    answerJSON(200, `{"items":[`+many+`],"more":false}`),
		"wrong types": answerJSON(200, `{"items":[{"id":"1"}],"more":false}`),
		"huge":        answerJSON(200, `{"items":[],"more":false,"x":"`+strings.Repeat("x", hubMaxJSON)+`"}`),
		"another type": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`{"items":[],"more":false}`))
		},
	} {
		set(answer)
		if _, w := h.forYou("owner", "folkweave"); w.Code != http.StatusBadGateway {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	far := time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)
	for name, bad := range map[string]string{
		"another app's kind": waitingItem("story", 2, ""),
		"no kind":            waitingItem("", 2, ""),
		"no ID":              strings.Replace(waitingItem("reply", 2, ""), `"id":2`, `"id":0`, 1),
		"no page":            strings.Replace(waitingItem("reply", 2, ""), `"page_id":7`, `"page_id":-7`, 1),
		"nobody":             strings.Replace(waitingItem("reply", 2, ""), `"sam"`, `"\u0000\u202e"`, 1),
		"huge text":          strings.Replace(waitingItem("reply", 2, ""), "Shall we?", strings.Repeat("x", 1001), 1),
		"no time":            `{"kind":"reply","id":2,"page_id":7,"from":"sam","text":"x","about":""}`,
		"a time to come":     `{"kind":"reply","id":2,"page_id":7,"from":"sam","text":"x","about":"","at":"` + far + `"}`,
		"a repeat":           good,
	} {
		set(answerJSON(200, `{"items":[`+good+`,`+bad+`],"more":false}`))
		if list, w := h.forYou("owner", "folkweave"); w.Code != 200 || len(list.Items) != 1 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}

// The whole address of a share link is its key, so none may reach the page.
func TestSentTextKeepsShareKeysOut(t *testing.T) {
	for raw, want := range map[string]string{
		"See https://nas.local/s/shr_KEY now":                        "See nas.local now",
		"See https://nas.local/s/\u202eshr_KEY now":                  "See nas.local now",
		"See ht\u202etps://nas.local/s/shr_KEY now":                  "See nas.local now",
		"See https://nas.local/s/\x00shr_KEY":                        "See link",
		"https://nas.local/" + strings.Repeat("a", 270) + "/shr_KEY": "nas.local",
		"No link": "No link",
	} {
		if got, ok := sentText(raw, 1000, 280, false); !ok || got != want {
			t.Errorf("%q became %q, want %q", raw, got, want)
		}
	}
}

func TestForYouTextProperty(t *testing.T) {
	random := rand.New(rand.NewPCG(3, 4))
	base, _ := url.Parse("https://apps.example/folk")
	client := forYouClient{app: "folkweave", base: base}
	letters := []rune("ab <>&\"'/:.\n\t\x00\x1b\x7f\u0085\u202e\u2066\ufeff\u00e9https")
	now, no := time.Now(), false
	for range 3000 {
		text := make([]rune, random.IntN(400))
		for i := range text {
			text[i] = letters[random.IntN(len(letters))]
		}
		var reply forYouReply
		raw, _ := json.Marshal(map[string]any{"more": no, "items": []any{map[string]any{"kind": "reply", "id": random.Int64N(5), "page_id": random.Int64N(5),
			"from": "sam", "text": string(text), "about": string(text), "group": "g", "at": now.Add(-time.Hour)}}})
		if err := json.Unmarshal(raw, &reply); err != nil {
			t.Fatal(err)
		}
		list, err := client.check(reply, now)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range list.Items {
			if !strings.HasPrefix(item.URL, "https://apps.example/folk/posts/") || utf8.RuneCountInString(item.Text) > 280 ||
				strings.ContainsFunc(item.Text+item.About, func(r rune) bool { return unicode.IsControl(r) || r == 0x202e || r == 0x2066 }) {
				t.Fatalf("%q became %+v", string(text), item)
			}
		}
	}
}

func TestConnectAgainIsOffered(t *testing.T) {
	h, _ := forYouHarness(t)
	page := func(user, query string) string {
		return h.send(user, http.MethodGet, "/settings/apps"+query, nil).Body.String()
	}
	if strings.Contains(page("owner", ""), "Connect again") {
		t.Error("a working connection is asked for again")
	}
	got := page("owner", "?again=tidings+witmoot+%3Cscript%3E")
	if strings.Count(got, ">Connect again<") != 1 || !strings.Contains(got, `aria-label="Connect Tidings again"`) || strings.Contains(got, "<script>") {
		t.Errorf("the wrong apps offer to connect again:\n%s", got)
	}
	if got := page("guest", "?again=tidings"); strings.Contains(got, "Connect again") || strings.Contains(got, "You connected Tidings before") {
		t.Error("an app that is not connected offers to connect again")
	}
}

// Witmoot's mentions come with its unread list, so it is never asked here.
func TestForYouLeavesOtherAppsAlone(t *testing.T) {
	app := newConnectApp(t, "witmoot")
	h := newAppsHarness(t, []suite.App{{ID: "witmoot", URL: app.server.URL}}, nil)
	h.connectTo("owner", "witmoot")
	app.set(func() { app.forYou = func(http.ResponseWriter, *http.Request) { t.Error("Witmoot was asked") } })
	if _, w := h.forYou("owner", "witmoot"); w.Code != http.StatusNotFound {
		t.Errorf("witmoot: %d %s", w.Code, w.Body)
	}
}
