// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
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
)

// paperNow is a Tuesday; the paper that is out came on Sunday, August 9.
var paperNow = time.Date(2026, 8, 11, 12, 0, 0, 0, time.UTC)

const paperAt = `"at":"2026-08-05T09:00:00Z","url":"https://evil.example/"`

func paperHarness(t *testing.T) (*appsHarness, map[string]*connectApp) {
	t.Helper()
	h, apps := searchHarness(t)
	h.service.now = func() time.Time { return paperNow }
	for _, app := range apps {
		app.shares()
	}
	return h, apps
}

// shares sets what the app says was shared.
func (a *connectApp) shares(items ...string) {
	a.set(func() { a.shared = answerJSON(200, `{"items":[`+strings.Join(items, ",")+`],"more":false}`) })
}

func (h *appsHarness) open(user, query string, status int) string {
	h.t.Helper()
	w := h.send(user, http.MethodGet, "/paper"+query, nil)
	if w.Code != status || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || w.Header().Get("Cache-Control") != "no-store" ||
		w.Header().Get("Referrer-Policy") != "same-origin" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") ||
		!strings.HasSuffix(strings.TrimSpace(w.Body.String()), "</html>") {
		h.t.Fatal(w.Code, w.Header(), w.Body)
	}
	return html.UnescapeString(w.Body.String())
}

func paperHeadings(page string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`<h2[^>]*>(?:<a [^>]*>)?([^<]*)`).FindAllStringSubmatch(page, -1) {
		out = append(out, m[1])
	}
	return out
}

func TestPaperContract(t *testing.T) {
	h, apps := paperHarness(t)
	var mu sync.Mutex
	asked := map[string]*http.Request{}
	for id, item := range map[string]string{
		"tidings":   `{"kind":"story","id":7,"page_id":7,"from":"sam","to":["alex","robin"],"text":"Read this","excerpt":"It rained.","about":"A new trail","group":"City news",` + paperAt + `}`,
		"witmoot":   `{"kind":"conversation","id":9,"page_id":9,"from":"sam","people":["alex","sam"],"about":"Lake?","group":"Kitchen","started":true,` + paperAt + `}`,
		"folkweave": `{"kind":"post","id":4,"page_id":4,"from":"Sam","text":"To the lake","photos":[{"id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","alt":"A boat","width":800,"height":600},{"id":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","alt":"","width":8,"height":6}],` + paperAt + `}`,
		"songstead": `{"kind":"song","id":3,"page_id":3,"from":"sam","text":"by the lake","about":"Porchlight","artist":"Nobody","group":"Band",` + paperAt + `}`,
		"imvault":   `{"kind":"photo","id":"ab12","from":"robin","text":"Dusk","width":800,"height":600,"thumb_url":"https://evil.example/t",` + paperAt + `}`,
	} {
		app := apps[id]
		app.set(func() {
			app.shared = func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				if asked[id] == nil { // the first is for the week itself
					asked[id] = r
				}
				mu.Unlock()
				answerJSON(200, `{"items":[`+item+`],"more":true}`)(w, r)
			}
		})
	}
	page := h.open("owner", "?zone=UTC", http.StatusOK)
	for id, r := range asked {
		if r.Method != http.MethodGet || r.URL.RawQuery != "from=2026-08-02T00%3A00%3A00Z&limit=20&until=2026-08-09T00%3A00%3A00Z" ||
			!strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || r.Header.Get("Referer") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("%s was asked %s %s %v", id, r.Method, r.URL, r.Header)
		}
	}
	if len(asked) != 5 {
		t.Error("asked", len(asked))
	}
	for _, want := range []string{
		"Sunday, August 9, 2026", "What we shared, August 2–8", "Printed for owner",
		apps["tidings"].server.URL + `/story/7" rel="noreferrer">A new trail`, "City news", "<blockquote>Read this</blockquote>", "It rained.", "Sent by sam, to alex and robin",
		apps["witmoot"].server.URL + `/topics/9" rel="noreferrer">Lake?`, "alex and sam in Kitchen. Started this week",
		apps["folkweave"].server.URL + `/posts/4" rel="noreferrer">To the lake`, `src="/api/paper/photos/folkweave/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/large" width="800" height="600" alt="A boat"`, "Sam, Wednesday",
		apps["songstead"].server.URL + `/recommendations/3" rel="noreferrer">Porchlight`, "Nobody", "sam, for Band",
		apps["imvault"].server.URL + `/f/ab12" rel="noreferrer"><img src="/api/paper/photos/imvault/ab12/small"`, "Dusk <span>robin",
		"There was more than fits here.", `href="/paper?date=2026-08-02&zone=UTC">The week before`, "marks nothing as read and keeps no copy", "Saturday in UTC",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the paper lacks %q", want)
		}
	}
	if strings.Contains(page, "evil.example") || strings.Contains(page, "The week after") {
		t.Error(page)
	}
	if got := paperHeadings(page); !slices.Equal(got, []string{"To the lake", "Conversations", "Photos", "Worth reading", "Songs"}) {
		t.Error("sections", got)
	}
}

func TestPaperWeeks(t *testing.T) {
	zone := func(name string) *time.Location {
		location, err := time.LoadLocation(name)
		if err != nil {
			t.Fatal(err)
		}
		return location
	}
	for _, test := range []struct{ now, zone, date, from, until string }{
		{"2026-08-08T23:59:59Z", "UTC", "", "2026-07-26T00:00:00Z", "2026-08-02T00:00:00Z"},
		{"2026-08-09T00:00:00Z", "UTC", "", "2026-08-02T00:00:00Z", "2026-08-09T00:00:00Z"},
		// Sunday starts earlier in the east and later in the west.
		{"2026-08-08T12:00:00Z", "Pacific/Auckland", "", "2026-08-01T12:00:00Z", "2026-08-08T12:00:00Z"},
		{"2026-08-09T06:59:59Z", "America/Los_Angeles", "", "2026-07-26T07:00:00Z", "2026-08-02T07:00:00Z"},
		// The weeks the clocks change are an hour longer and shorter.
		{"2026-11-03T12:00:00Z", "America/New_York", "2026-11-08", "", ""},
		{"2026-11-08T12:00:00Z", "America/New_York", "", "2026-11-01T04:00:00Z", "2026-11-08T05:00:00Z"},
		{"2026-03-15T12:00:00Z", "America/New_York", "", "2026-03-08T05:00:00Z", "2026-03-15T04:00:00Z"},
		// Midnight does not exist on the day the clocks change in Chile.
		{"2026-09-07T12:00:00Z", "America/Santiago", "", "2026-08-30T04:00:00Z", "2026-09-06T04:00:00Z"},
		{"2026-10-07T12:00:00Z", "America/Santiago", "2026-09-06", "2026-08-30T04:00:00Z", "2026-09-06T04:00:00Z"},
		// Any day opens the paper that was out then.
		{"2026-08-11T12:00:00Z", "UTC", "2026-08-08", "2026-07-26T00:00:00Z", "2026-08-02T00:00:00Z"},
		{"2026-08-11T12:00:00Z", "UTC", "2026-08-14", "2026-08-02T00:00:00Z", "2026-08-09T00:00:00Z"},
		{"2026-08-11T12:00:00Z", "UTC", "2026-08-16", "", ""},
		{"2026-08-11T12:00:00Z", "UTC", "2025-08-10", "2025-08-03T00:00:00Z", "2025-08-10T00:00:00Z"},
		{"2026-08-11T12:00:00Z", "UTC", "2025-08-09", "", ""},
		{"2026-08-11T12:00:00Z", "UTC", "last week", "", ""},
		{"2026-08-11T12:00:00Z", "UTC", "0001-01-01", "", ""},
	} {
		now, _ := time.Parse(time.RFC3339, test.now)
		issue, ok := paperFor(test.date, now.In(zone(test.zone)))
		if ok != (test.from != "") {
			t.Errorf("%+v: %v", test, ok)
			continue
		}
		if ok && (issue.from().UTC().Format(time.RFC3339) != test.from || issue.until().UTC().Format(time.RFC3339) != test.until) {
			t.Errorf("%+v: %s to %s", test, issue.from().UTC(), issue.until().UTC())
		}
	}
}

// Every moment belongs to exactly one paper, wherever the reader is.
func TestPaperWeeksHaveNoGaps(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2)) // #nosec G404 -- test data.
	zones := []string{"UTC", "America/New_York", "Pacific/Auckland", "Asia/Kolkata", "America/Santiago", "Australia/Lord_Howe"}
	for range 2000 {
		location, err := time.LoadLocation(zones[random.IntN(len(zones))])
		if err != nil {
			t.Fatal(err)
		}
		at := time.Unix(1600000000+random.Int64N(400000000), 0).In(location)
		issue := latestPaper(at)
		next := latestPaper(issue.day(7))
		if issue.Sunday.After(at) || issue.Sunday.Weekday() != time.Sunday || !next.from().Equal(issue.until()) || !next.Sunday.After(at) {
			t.Fatal(at, issue, next)
		}
	}
}

func TestPaperRefusesBadAddresses(t *testing.T) {
	h, apps := paperHarness(t)
	for _, app := range apps {
		app.set(func() { app.shared = func(http.ResponseWriter, *http.Request) { t.Error("an app was asked") } })
	}
	for query, status := range map[string]int{
		"?zone=Mars/Base": 400, "?zone=Local": 400, "?zone=../../etc/passwd": 400, "?zone=UTC&zone=UTC": 400, "?zone=UTC&date=2026-08-09&date=2026-08-02": 400,
		"?zone=%zz": 400, "?zone=" + strings.Repeat("a", 5000): 400, "?zone=UTC&date=2026-08-16": 404, "?zone=UTC&date=2025-01-05": 404, "?zone=UTC&date=<script>": 404,
	} {
		if page := h.open("owner", query, status); !strings.Contains(page, `role="alert"`) || strings.Contains(page, "<script>") || strings.Contains(page, "etc/passwd") {
			t.Errorf("%.40s: %s", query, page)
		}
	}
	// Without a zone nothing is asked until the browser says where it is.
	if page := h.open("owner", "?date=2026-08-02", 200); !strings.Contains(page, "data-ask-zone") || !strings.Contains(page, `href="/paper?zone=UTC"`) {
		t.Error(page)
	}
	if w := h.send("owner", http.MethodHead, "/paper?zone=UTC", nil); w.Code != http.StatusOK {
		t.Error("HEAD", w.Code)
	}
	if w := h.send("owner", http.MethodPost, "/paper?zone=UTC", nil); w.Code == http.StatusOK {
		t.Error("POST", w.Code)
	}
	if w := h.send("", http.MethodGet, "/paper?zone=UTC", nil); w.Code == http.StatusOK {
		t.Error("signed out", w.Code)
	}
}

// Each member's paper is read with their own keys, at the same time too.
func TestPaperIsForOneMember(t *testing.T) {
	h, apps := paperHarness(t)
	folkweave := apps["folkweave"]
	folkweave.set(func() {
		folkweave.shared = func(w http.ResponseWriter, r *http.Request) {
			sum := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			answerJSON(200, `{"items":[{"kind":"post","id":4,"page_id":4,"from":"Sam","text":"for `+sum[len(sum)-12:]+`",`+paperAt+`}],"more":false}`)(w, r)
		}
	})
	keyOf := func(user string) string {
		_, key, err := h.service.apps().appClient(t.Context(), h.accounts.users[user].key, "folkweave")
		if err != nil {
			t.Fatal(err)
		}
		return key[len(key)-12:]
	}
	if page := h.open("guest", "?zone=UTC", 200); strings.Contains(page, "for ") && strings.Contains(page, keyOf("owner")) || !strings.Contains(page, "Not connected: ") {
		t.Error("a member with no apps sees", page)
	}
	h.connectTo("guest", "folkweave")
	var wait sync.WaitGroup
	for range 10 {
		for _, pair := range [][2]string{{"owner", "guest"}, {"guest", "owner"}} {
			own, other := keyOf(pair[0]), keyOf(pair[1])
			wait.Go(func() {
				w := h.send(pair[0], http.MethodGet, "/paper?zone=UTC", nil)
				if body := w.Body.String(); !strings.Contains(body, "for "+own) || strings.Contains(body, other) {
					t.Errorf("%s got the wrong paper", pair[0])
				}
			})
		}
	}
	wait.Wait()
}

func TestPaperSaysHowEachAppAnswered(t *testing.T) {
	h, apps := paperHarness(t)
	h.service.searchTime = 300 * time.Millisecond
	apps["folkweave"].shares(`{"kind":"post","id":4,"page_id":4,"from":"Sam","text":"Still here",` + paperAt + `}`)
	app := apps["witmoot"]
	for name, test := range map[string]struct {
		answer http.HandlerFunc
		want   string
	}{
		"slow":      {func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }, "Witmoot did not answer"},
		"broken":    {answerJSON(500, `{}`), "Witmoot did not answer"},
		"not JSON":  {answerJSON(200, `<html>`), "Witmoot did not answer"},
		"no list":   {answerJSON(200, `{"more":false}`), "Witmoot did not answer"},
		"no more":   {answerJSON(200, `{"items":[]}`), "Witmoot did not answer"},
		"too many":  {answerJSON(200, `{"items":[`+strings.TrimSuffix(strings.Repeat(`{},`, 21), ",")+`],"more":false}`), "Witmoot did not answer"},
		"too large": {answerJSON(200, `{"items":[],"more":false,"x":"`+strings.Repeat("a", hubMaxJSON)+`"}`), "Witmoot did not answer"},
		"elsewhere": {func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://evil.example/", http.StatusFound)
		}, "Witmoot did not answer"},
		"older":      {http.NotFound, "This version of Witmoot can’t add to the paper yet."},
		"approval":   {answerJSON(403, `{"error":"approval_needed"}`), "You connected Witmoot before it could be in the paper. <a href=\"/settings/apps?again=witmoot\">"},
		"other 403":  {answerJSON(403, `{"error":"no"}`), "Witmoot did not answer"},
		"ended key":  {answerJSON(401, `{}`), "Witmoot no longer accepts this connection."},
		"well again": {answerJSON(200, `{"items":[],"more":false}`), ""},
	} {
		app.set(func() { app.shared = test.answer })
		page := h.open("owner", "?zone=UTC", 200)
		if !strings.Contains(page, "Still here") || !strings.Contains(page, test.want) || strings.Contains(page, "evil.example") {
			t.Errorf("%s: %s", name, page[strings.Index(page, "colophon"):])
		}
		if test.want == "" && strings.Contains(page, "Witmoot") {
			t.Error("a quiet app is mentioned")
		}
	}
}

func TestPaperQuietWeek(t *testing.T) {
	h, apps := paperHarness(t)
	page := h.open("owner", "?zone=UTC", 200)
	if !strings.Contains(page, "It was a quiet week. Nothing was shared with you.") || len(paperHeadings(page)) != 0 {
		t.Error(page)
	}
	// It is not called quiet when an app could not say.
	apps["tidings"].set(func() { apps["tidings"].down = true })
	if page := h.open("owner", "?zone=UTC", 200); strings.Contains(page, "quiet week") || !strings.Contains(page, "The apps that answered had nothing for this week.") {
		t.Error(page)
	}
}

// Whatever an app sends, the page keeps its shape and its own addresses.
func TestPaperCarefulWithWhatAppsSend(t *testing.T) {
	h, apps := paperHarness(t)
	apps["folkweave"].shares(
		`{"kind":"post","id":1,"page_id":1,"from":"<b>Sam</b>","text":"<script>alert(1)</script> \u202e see https://photos.example/s/shr_abcdefgh_ijklmnop and imv_abcd1234_abcdefghijkl",`+paperAt+`}`,
		`{"kind":"post","id":"../../x","page_id":1,"from":"Sam","text":"bad id",`+paperAt+`}`,
		`{"kind":"post","id":2,"page_id":"2?x","from":"Sam","text":"bad page",`+paperAt+`}`,
		`{"kind":"post","id":3,"page_id":3,"from":"","text":"nobody",`+paperAt+`}`,
		`{"kind":"post","id":4,"page_id":4,"from":"Sam","text":"undated"}`,
		`{"kind":"post","id":5,"page_id":5,"from":"Sam","text":"the week before","at":"2026-08-01T23:59:59Z"}`,
		`{"kind":"post","id":6,"page_id":6,"from":"Sam","text":"the week after","at":"2026-08-09T00:00:00Z"}`,
		`{"kind":"rant","id":7,"page_id":7,"from":"Sam","text":"unknown kind",`+paperAt+`}`,
		`{"kind":"post","id":8,"page_id":8,"from":"Sam","text":"","photos":[{"id":"../../secret","width":4,"height":4},{"id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","width":-1,"height":4}],`+paperAt+`}`,
		`{"kind":"post","id":1,"page_id":1,"from":"Sam","text":"said twice",`+paperAt+`}`)
	apps["imvault"].shares(`{"kind":"photo","id":"AB","from":"Sam","text":"bad photo","width":4,"height":4,`+paperAt+`}`,
		`{"kind":"photo","id":"ab1","from":"Sam","text":"fine photo","group":"Trip","album_id":"../admin","width":4,"height":4,`+paperAt+`}`)
	w := h.send("owner", http.MethodGet, "/paper?zone=UTC", nil)
	raw := w.Body.String()
	if !strings.Contains(raw, "&lt;script&gt;alert(1)&lt;/script&gt; see photos.example and [code]") || !strings.Contains(raw, "&lt;b&gt;Sam&lt;/b&gt;") || !strings.Contains(raw, "fine photo") {
		t.Error(raw)
	}
	for _, bad := range []string{"<script>alert", "<b>", "shr_", "imv_", "\u202e", "bad ", "nobody", "undated", "the week ", "unknown", "secret", "admin", "said twice", "../"} {
		if strings.Contains(strings.ReplaceAll(raw, ">The week before", ""), bad) {
			t.Errorf("the paper has %q", bad)
		}
	}
}

func FuzzPaperReply(f *testing.F) {
	f.Add(`{"kind":"post","id":1,"page_id":1,"from":"Sam","text":"hi","photos":[{"id":"a","width":1,"height":1}],"at":"2026-08-05T09:00:00Z"}`)
	f.Add(`{"kind":"photo","id":"ab","from":"Sam","group":"Trip","album_id":"t","width":1,"height":2,"at":"2026-08-05T09:00:00Z"}`)
	f.Add(`{"kind":"song","id":"9","page_id":9,"about":"\u0000","to":[""],"event":{"title":"x","starts_at":"2026-08-10T09:00:00Z"}}`)
	base, _ := url.Parse("https://app.example")
	issue := latestPaper(paperNow)
	f.Fuzz(func(t *testing.T, raw string) {
		var item paperItem
		if json.Unmarshal([]byte(raw), &item) != nil || item.At == nil {
			return
		}
		item.clean()
		page := paperPage{Issue: issue, Zone: "UTC", SignedIn: true, Apps: []paperApp{{ID: "tidings", Name: "Tidings"}}}
		parts := map[string]paperPart{}
		for _, app := range connectable {
			parts[app] = paperPart{app: app, base: base, items: []paperItem{item, item, item}}
		}
		page.lay(parts, nil)
		var out bytes.Buffer
		err := paperTemplate.Execute(&out, page)
		if corner := pickCorner(issue, parts); err == nil && corner != nil {
			err = paperTemplate.ExecuteTemplate(&out, "year", corner)
		}
		if err != nil || !utf8.Valid(out.Bytes()) {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`(?:href|src)="([^"]*)"`).FindAllStringSubmatch(out.String(), -1) {
			if !strings.HasPrefix(m[1], "https://app.example/") && !strings.HasPrefix(m[1], "/") {
				t.Fatalf("an address of its own: %q", m[1])
			}
		}
	})
}

func paperPosts(texts ...string) []paperItem {
	var items []paperItem
	at := paperNow.AddDate(0, 0, -5)
	for i, text := range texts {
		items = append(items, paperItem{Kind: "post", ID: searchID(fmt.Sprint(i + 1)), Page: searchID(fmt.Sprint(i + 1)), From: "Sam", Text: text, At: &at})
	}
	return items
}

func paperPhotos(album string, ids ...string) []paperItem {
	var items []paperItem
	at := paperNow.AddDate(0, 0, -5)
	for i, id := range ids {
		item := paperItem{Kind: "photo", ID: searchID(id), From: []string{"Sam", "Robin"}[i%2], Width: 600 + 100*i, Height: 600, At: &at}
		if album != "" {
			item.Group, item.Album = album, strings.ToLower(album)
		}
		items = append(items, item)
	}
	return items
}

func laid(t *testing.T, apps map[string][]paperItem, events ...agendaEntry) paperPage {
	t.Helper()
	base, _ := url.Parse("https://app.example")
	parts := map[string]paperPart{}
	for app, items := range apps {
		parts[app] = paperPart{base: base, items: items}
	}
	page := paperPage{Issue: latestPaper(paperNow)}
	page.lay(parts, events)
	return page
}

func TestPaperChoosesItsLead(t *testing.T) {
	long := strings.Repeat("and the bread rose again ", 12)
	posts := paperPosts("Short one", long, "Another")
	withPhoto := slices.Clone(posts)
	if err := json.Unmarshal([]byte(`[{"id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","alt":"Bread","width":4,"height":3},{"id":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","width":4,"height":3}]`), &withPhoto[0].Photos); err != nil {
		t.Fatal(err)
	}
	clip := paperPhotos("", "c1")
	clip[0].Kind = "clip"
	at := paperNow.AddDate(0, 0, -5)
	story := []paperItem{{Kind: "story", ID: "1", Page: "1", From: "Sam", About: "A trail", Text: "Read it", Group: "News", At: &at}}

	page := laid(t, map[string][]paperItem{"imvault": append(paperPhotos("", "z1"), paperPhotos("Lake", "a1", "a2", "a3", "a4", "a5")...), "folkweave": withPhoto})
	// The widest photo of the album leads, three stand beside it, and none is printed twice.
	if l := page.Lead; l.Headline != "Lake" || l.Kicker != "Photo album" || l.URL != "https://app.example/a/lake" || !strings.Contains(l.Photo.Src, "/a5/") || len(l.Beside) != 3 || l.Who != "Photos by Sam and Robin" ||
		len(page.Photos) != 2 || !strings.Contains(page.Photos[0].Src, "/z1/") || !strings.Contains(page.Photos[1].Src, "/a4/") {
		t.Errorf("album: %+v %+v", page.Lead, page.Photos)
	}
	page = laid(t, map[string][]paperItem{"imvault": paperPhotos("Lake", "a1", "a2"), "folkweave": withPhoto})
	if l := page.Lead; l.Headline != "Short one" || l.Photo == nil || l.Caption != "Bread" || len(page.Photos) != 2 || len(page.Posts)+len(page.Heard) != 2 {
		t.Errorf("post with a photo: %+v", l)
	}
	page = laid(t, map[string][]paperItem{"imvault": append(clip, paperPhotos("", "b1", "b2")...), "folkweave": posts})
	if l := page.Lead; l.Headline != "From Sam" || l.Kicker != "Photo" || !strings.Contains(l.Photo.Src, "/b1/") || len(page.Photos) != 2 || !page.Photos[0].Clip {
		t.Errorf("photo: %+v", l)
	}
	page = laid(t, map[string][]paperItem{"imvault": clip, "folkweave": posts, "tidings": story})
	if l := page.Lead; l.Headline != "From Sam" || l.Text != long || len(page.Posts) != 2 || len(page.Photos) != 1 || len(page.Stories) != 1 {
		t.Errorf("post: %+v", l)
	}
	page = laid(t, map[string][]paperItem{"tidings": story})
	if l := page.Lead; l.Headline != "A trail" || l.Text != "“Read it”" || l.Kicker != "News" || len(page.Stories) != 0 || page.Empty {
		t.Errorf("story: %+v", l)
	}
	if page = laid(t, nil); page.Lead != nil || !page.Empty {
		t.Errorf("nothing: %+v", page.Lead)
	}
}

// Nothing is lost or printed twice, whatever there is.
func TestPaperPrintsEverythingOnce(t *testing.T) {
	random := rand.New(rand.NewPCG(3, 4)) // #nosec G404 -- test data.
	for range 500 {
		var texts, ids []string
		for i := range random.IntN(9) {
			texts = append(texts, strings.Repeat(fmt.Sprintf("post%d ", i), 1+random.IntN(30)))
		}
		for i := range random.IntN(12) {
			ids = append(ids, fmt.Sprintf("p%d", i))
		}
		page := laid(t, map[string][]paperItem{"folkweave": paperPosts(texts...), "imvault": paperPhotos([]string{"", "Trip"}[random.IntN(2)], ids...)})
		posts, photos := len(page.Posts)+len(page.Heard), map[string]int{}
		if page.Lead != nil && strings.Contains(page.Lead.URL, "/posts/") {
			posts++
		}
		if page.Lead != nil && page.Lead.Photo != nil {
			photos[page.Lead.Photo.Src]++
			for _, photo := range page.Lead.Beside {
				photos[photo.Src]++
			}
		}
		for _, photo := range page.Photos {
			photos[photo.Src]++
		}
		for src, n := range photos {
			if n != 1 {
				t.Fatal(src, n)
			}
		}
		if posts != len(texts) || len(photos) < min(paperPictures, len(ids)) || len(page.Heard) > 3 {
			t.Fatal(len(texts), posts, len(ids), len(photos), len(page.Heard))
		}
	}
}

func TestPaperHeadlines(t *testing.T) {
	rest := " " + strings.TrimSpace(strings.Repeat("More of it. ", 20))
	for text, want := range map[string][2]string{
		"Short.":                              {"Short.", ""},
		strings.Repeat("a", 110):              {strings.Repeat("a", 110), ""},
		strings.Repeat("a", 111):              {"", strings.Repeat("a", 111)},
		"The bread finally worked." + rest:    {"The bread finally worked", rest[1:]},
		"Did the bread work?" + rest:          {"Did the bread work?", rest[1:]},
		"Dr. Who came." + rest:                {"Dr. Who came", rest[1:]},
		strings.Repeat("é", 109) + "." + rest: {strings.Repeat("é", 109), rest[1:]},
		strings.Repeat("é", 110) + "." + rest: {"", strings.Repeat("é", 110) + "." + rest},
	} {
		if a, b := headline(text); a != want[0] || b != want[1] {
			t.Errorf("%.30q: %q, %.30q", text, a, b)
		}
	}
}

func TestPaperWeekAhead(t *testing.T) {
	h, apps := paperHarness(t)
	store := h.accounts.users["owner"].store
	d := store.Snapshot()
	d.Pages = append(d.Pages, Page{ID: "plans", Name: "Plans", Columns: 3, Widgets: []Widget{
		{ID: "dates", Kind: "agenda", Title: "Dates", TimeZone: "UTC", Events: []AgendaEvent{
			{Label: "Too early", Date: "2026-08-08"}, {Label: "First day", Date: "2026-08-09"}, {Label: "Last day", Date: "2026-08-15"},
			{Label: "Too late", Date: "2026-08-16"}, {Label: "A birthday", Date: "1990-08-12", Yearly: true}}},
		{ID: "again", Kind: "agenda", Title: "Same", TimeZone: "UTC", Events: []AgendaEvent{{Label: "First day", Date: "2026-08-09"}}},
	}})
	if _, err := store.Save(d); err != nil {
		t.Fatal(err)
	}
	apps["folkweave"].shares(
		`{"kind":"post","id":4,"page_id":4,"from":"Sam","text":"Come over","event":{"title":"Lunch at ours","place":"The garden","starts_at":"2026-08-12T17:00:00Z"},`+paperAt+`}`,
		`{"kind":"post","id":5,"page_id":5,"from":"Sam","text":"Next month","event":{"title":"A wedding","place":"","starts_at":"2026-09-12T17:00:00Z"},`+paperAt+`}`)
	page := h.open("owner", "?zone=America/New_York", 200)
	list := page[strings.Index(page, `<dl class="week">`):strings.Index(page, "</dl>")]
	words := strings.Join(strings.Fields(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(list, " ")), " ")
	if words != "Sunday 9 First day Wednesday 12 A birthday Lunch at ours 1:00 PM, The garden Saturday 15 Last day" || !strings.Contains(list, `/posts/4"`) {
		t.Error(words)
	}
	// A guest has their own plans, not these.
	if page := h.open("guest", "?zone=UTC", 200); strings.Contains(page, "First day") {
		t.Error("a guest sees the owner's plans")
	}
}

func TestPaperPhotosUseTheViewersKey(t *testing.T) {
	h, apps := paperHarness(t)
	big := image.NewRGBA(image.Rect(0, 0, 1800, 900))
	big.Set(0, 0, color.White)
	var jpegPhoto, pngPhoto bytes.Buffer
	if err := errorsOf(jpeg.Encode(&jpegPhoto, big, nil), png.Encode(&pngPhoto, big)); err != nil {
		t.Fatal(err)
	}
	var asked []string
	still := true
	for _, id := range []string{"imvault", "folkweave"} {
		app := apps[id]
		app.set(func() {
			app.shared = func(w http.ResponseWriter, r *http.Request) {
				asked = append(asked, r.URL.RequestURI()+" "+r.Header.Get("Authorization")[:10])
				switch {
				case strings.HasSuffix(r.URL.Path, "/preview") && !still:
					http.NotFound(w, r)
				case id == "imvault":
					w.Header().Set("Content-Type", "image/png")
					_, _ = w.Write(append(pngPhoto.Bytes(), "camera serial"...))
				default:
					w.Header().Set("Content-Type", "image/jpeg")
					_, _ = w.Write(append(jpegPhoto.Bytes(), "camera serial"...))
				}
			}
		})
	}
	for _, test := range []struct {
		path  string
		width int
		asked []string
		still bool
	}{
		{"/api/paper/photos/imvault/ab12/large", 1400, []string{"/f/ab12/preview Bearer imv"}, true},
		{"/api/paper/photos/imvault/ab12/small", 800, []string{"/f/ab12/preview Bearer imv"}, true},
		{"/api/paper/photos/imvault/ab12/small", 800, []string{"/f/ab12/preview Bearer imv", "/f/ab12/thumb Bearer imv"}, false},
		{"/api/paper/photos/folkweave/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/large", 1400, []string{"/photos/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa?width=960 Bearer fwk"}, true},
	} {
		asked, still = nil, test.still
		w := h.send("owner", http.MethodGet, test.path, nil)
		size, err := jpeg.DecodeConfig(bytes.NewReader(w.Body.Bytes()))
		if err != nil || w.Code != http.StatusOK || size.Width != test.width || size.Height != test.width/2 || w.Header().Get("Cache-Control") != "private, no-store" ||
			w.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" || strings.Contains(w.Body.String(), "camera serial") || !slices.Equal(asked, test.asked) {
			t.Error(test.path, w.Code, size, err, asked, w.Header())
		}
	}
	asked = nil
	for _, bad := range []string{"imvault/AB/large", "imvault/ab12/huge", "imvault/..%2Fx/large", "folkweave/a%3Fb/large", "tidings/7/large", "witmoot/7/small", "nowhere/7/small"} {
		if w := h.send("owner", http.MethodGet, "/api/paper/photos/"+bad, nil); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", bad, w.Code)
		}
	}
	if w := h.send("guest", http.MethodGet, "/api/paper/photos/imvault/ab12/large", nil); w.Code != http.StatusNotFound {
		t.Error("a member without Imvault:", w.Code)
	}
	if w := h.send("owner", http.MethodGet, "/api/paper/photos/imvault/ab12/large", nil, "Sec-Fetch-Site", "cross-site"); w.Code != http.StatusForbidden {
		t.Error("another site:", w.Code)
	}
	if len(asked) != 0 {
		t.Error("an app was asked", asked)
	}
	for name, answer := range map[string]http.HandlerFunc{
		"a page": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write(jpegPhoto.Bytes())
		},
		"not a picture": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("no"))
		},
		"too large": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(append(jpegPhoto.Bytes(), make([]byte, paperMaxPhoto)...))
		},
	} {
		apps["imvault"].set(func() { apps["imvault"].shared = answer })
		if w := h.send("owner", http.MethodGet, "/api/paper/photos/imvault/ab12/large", nil); w.Code != http.StatusNotFound {
			t.Error(name, w.Code)
		}
	}
}

func errorsOf(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// Opening the paper changes nothing in Overlook and logs nothing people wrote.
func TestPaperLeavesNoTrace(t *testing.T) {
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	h, apps := paperHarness(t)
	for _, app := range apps {
		app.set(func() {
			answer := answerJSON(200, `{"items":[{"kind":"post","id":4,"page_id":4,"from":"Sam","text":"zanzibar",`+paperAt+`}],"more":false}`)
			app.shared = func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Error("an app was sent", r.Method)
				}
				answer(w, r)
			}
		})
	}
	before, _ := json.Marshal(h.accounts.users["owner"].store.current())
	for range 2 {
		if page := h.open("owner", "?zone=UTC", 200); !strings.Contains(page, "zanzibar") {
			t.Fatal(page)
		}
	}
	after, _ := json.Marshal(h.accounts.users["owner"].store.current())
	if !bytes.Equal(before, after) {
		t.Error("the dashboard changed")
	}
	r := httptest.NewRequest(http.MethodGet, h.site+"/paper?zone=UTC", nil)
	r.AddCookie(h.cookies["owner"])
	h.service.ServeHTTP(brokenWriter{}, r)
	if err := h.settings.Close(); err != nil {
		t.Fatal(err)
	}
	h.send("owner", http.MethodGet, "/paper?zone=UTC", nil)
	h.send("owner", http.MethodGet, "/api/paper/photos/imvault/ab12/large", nil)
	if !strings.Contains(log.String(), "paper: load connection") {
		t.Error("a broken database was not logged:", log.String())
	}
	if strings.Contains(log.String(), "zanzibar") {
		t.Error("the log has a post:", log.String())
	}
}

// Only Today offers the paper, and only to a member who can have one.
func TestPaperIsOfferedQuietly(t *testing.T) {
	h, _ := paperHarness(t)
	if w := h.send("owner", http.MethodGet, "/", nil); !strings.Contains(w.Body.String(), `<a id="open-paper" class="button quiet" href="/paper">Sunday paper</a>`) {
		t.Error("no link to the paper")
	}
	without := newAppsHarness(t, nil, nil)
	if w := without.send("owner", http.MethodGet, "/", nil); strings.Contains(w.Body.String(), "/paper") {
		t.Error("a paper with no apps is offered")
	}
	if page := without.open("owner", "", 200); !strings.Contains(page, "there are none here yet") || strings.Contains(page, "data-ask-zone") {
		t.Error(page)
	}
}
