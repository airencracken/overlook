// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// sharesIn answers with items only when asked for a week that starts on day.
func (a *connectApp) sharesIn(asked *askedYears, day string, items ...string) {
	a.set(func() {
		a.shared = func(w http.ResponseWriter, r *http.Request) {
			from := r.URL.Query().Get("from")
			asked.add(r.URL.RawQuery)
			list := ""
			if strings.HasPrefix(from, day) {
				list = strings.Join(items, ",")
			}
			answerJSON(200, `{"items":[`+list+`],"more":false}`)(w, r)
		}
	})
}

type askedYears struct {
	mu   sync.Mutex
	list []string
}

func (a *askedYears) add(query string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.list = append(a.list, query)
}

func corner(page string) string {
	_, rest, found := strings.Cut(page, `aria-labelledby="year"`)
	if !found {
		return ""
	}
	section, _, _ := strings.Cut(rest, "</section>")
	return section
}

func yearItem(kind, id, day, more string) string {
	return fmt.Sprintf(`{"kind":%q,"id":%s,"page_id":%s,"from":"Sam","at":"%sT09:00:00Z",%s}`, kind, id, id, day, more)
}

func TestPaperYearContract(t *testing.T) {
	h, apps := paperHarness(t)
	imvault, folkweave, songs, stories := &askedYears{}, &askedYears{}, &askedYears{}, &askedYears{}
	apps["imvault"].sharesIn(imvault, "2024-08-02",
		`{"kind":"clip","id":"cc1","from":"robin","text":"A clip","width":800,"height":600,"at":"2026-01-01T09:00:00Z","taken_at":"2024-08-05T10:00:00"}`,
		`{"kind":"photo","id":"ab1","from":"robin","text":"The old gate","width":800,"height":600,"at":"2026-01-01T09:00:00Z","taken_at":"2024-08-06T23:30:00"}`,
		`{"kind":"photo","id":"ab2","from":"robin","text":"Another","width":800,"height":600,"at":"2024-08-06T09:00:00Z","taken_at":"2024-08-05T10:00:00"}`)
	apps["folkweave"].sharesIn(folkweave, "2024-08-02",
		yearItem("post", "4", "2024-08-04", `"text":"Short"`), yearItem("post", "5", "2024-08-05", `"text":"The longer post of that week"`))
	apps["songstead"].sharesIn(songs, "2024-08-02", yearItem("song", "3", "2024-08-04", `"about":"Porchlight","artist":"Nobody","text":"played twice"`))
	apps["tidings"].sharesIn(stories, "2023-08-02", yearItem("story", "9", "2023-08-04", `"about":"Too long ago","group":"News"`))
	page := h.open("owner", "?zone=UTC", http.StatusOK)
	got := corner(page)
	for _, want := range []string{"This week in 2024<", apps["imvault"].server.URL + `/f/ab1" rel="noreferrer"><img src="/api/paper/photos/imvault/ab1/small"`, "The old gate <span>robin, August 6</span>",
		"The longer post of that week", apps["folkweave"].server.URL + `/posts/5" rel="noreferrer">Sam, August 5`, "Porchlight", "Nobody", "played twice"} {
		if !strings.Contains(got, want) {
			t.Errorf("the corner lacks %q: %s", want, got)
		}
	}
	for _, bad := range []string{"Short", "ab2", "A clip", "Too long ago"} {
		if strings.Contains(got, bad) {
			t.Errorf("the corner has %q", bad)
		}
	}
	// Photos go by the camera's date, everything else by when it was shared,
	// and nobody is asked about years before the one that had something.
	if want := []string{"from=2026-08-02T00%3A00%3A00Z&limit=20&until=2026-08-09T00%3A00%3A00Z",
		"by=taken&from=2025-08-02T00%3A00%3A00Z&limit=20&until=2025-08-09T00%3A00%3A00Z",
		"by=taken&from=2024-08-02T00%3A00%3A00Z&limit=20&until=2024-08-09T00%3A00%3A00Z"}; !slices.Equal(imvault.list, want) {
		t.Error("imvault", imvault.list)
	}
	if want := "from=2025-08-02T00%3A00%3A00Z&limit=20&until=2025-08-09T00%3A00%3A00Z"; len(folkweave.list) != 3 || folkweave.list[1] != want || len(stories.list) != 3 {
		t.Error("folkweave", folkweave.list, stories.list)
	}
	if strings.Index(page, `id="year"`) > strings.Index(page, "colophon") || strings.Count(page, "</html>") != 1 {
		t.Error("the corner is out of place")
	}
}

// With nothing in five years there is no corner, and nobody is asked further.
func TestPaperYearLeavesNothingBehind(t *testing.T) {
	h, apps := paperHarness(t)
	asked := &askedYears{}
	apps["songstead"].sharesIn(asked, "2020-08-02", yearItem("song", "3", "2020-08-04", `"about":"Six years old"`))
	if page := h.open("owner", "?zone=UTC", 200); corner(page) != "" || strings.Contains(page, "This week in") || len(asked.list) != 1+paperYears {
		t.Error(asked.list, page)
	}
	// One that fails for a year is not asked about the next.
	fails := &askedYears{}
	apps["songstead"].set(func() {
		apps["songstead"].shared = func(w http.ResponseWriter, r *http.Request) {
			fails.add(r.URL.RawQuery)
			answerJSON(map[bool]int{true: 200, false: 500}[strings.HasPrefix(r.URL.Query().Get("from"), "2026")], `{"items":[],"more":false}`)(w, r)
		}
	})
	h.open("owner", "?zone=UTC", 200)
	if len(fails.list) != 2 {
		t.Error("asked again after failing", fails.list)
	}
	// Witmoot has only titles, so it is never asked about another year.
	talks := &askedYears{}
	apps["witmoot"].sharesIn(talks, "2025-08-02")
	h.open("owner", "?zone=UTC", 200)
	if len(talks.list) != 1 {
		t.Error("witmoot was asked", talks.list)
	}
}

// A photo in this week's paper is not shown again because it is old.
func TestPaperYearDoesNotRepeatAPhoto(t *testing.T) {
	h, apps := paperHarness(t)
	const photo = `{"kind":"photo","id":"ab1","from":"robin","text":"Found in a drawer","width":800,"height":600,"at":"2026-08-05T09:00:00Z","taken_at":"2025-08-05T10:00:00"}`
	apps["imvault"].shares(photo)
	if page := h.open("owner", "?zone=UTC", 200); corner(page) != "" || !strings.Contains(page, "Found in a drawer") {
		t.Error(corner(page))
	}
}

func TestPaperYearNeverHoldsUpThePaper(t *testing.T) {
	h, apps := paperHarness(t)
	h.service.searchTime = 400 * time.Millisecond
	this := yearItem("post", "4", "2026-08-05", `"text":"This week"`)
	past := yearItem("post", "5", "2025-08-05", `"text":"Last year"`)
	song := yearItem("song", "3", "2025-08-04", `"about":"Porchlight"`)
	arrived := make(chan struct{})
	for name, answer := range map[string]http.HandlerFunc{
		"slow":     func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
		"broken":   answerJSON(500, `{}`),
		"gone":     http.NotFound,
		"not JSON": answerJSON(200, `<`),
	} {
		var asked atomic.Int32
		apps["songstead"].set(func() {
			apps["songstead"].shared = func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Query().Get("from"), "2026") {
					answerJSON(200, `{"items":[],"more":false}`)(w, r)
					return
				}
				asked.Add(1)
				answer(w, r)
			}
		})
		apps["folkweave"].set(func() {
			apps["folkweave"].shared = func(w http.ResponseWriter, r *http.Request) {
				answerJSON(200, `{"items":[`+this+`,`+past+`],"more":false}`)(w, r)
			}
		})
		start := time.Now()
		page := h.open("owner", "?zone=UTC", 200)
		if !strings.Contains(page, "This week<") || !strings.Contains(corner(page), "Last year") || strings.Contains(page, "Songstead did not answer") || time.Since(start) > 2*time.Second || asked.Load() != 1 {
			t.Errorf("%s: asked %d, %s", name, asked.Load(), page)
		}
	}
	// The paper is on its way before the apps answer for an earlier year.
	apps["songstead"].set(func() {
		apps["songstead"].shared = func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.URL.Query().Get("from"), "2026") {
				select {
				case <-arrived:
				case <-r.Context().Done():
					t.Error("the paper waited for the corner")
				}
			}
			answerJSON(200, `{"items":[`+song+`],"more":false}`)(w, r)
		}
	})
	h.service.searchTime = 10 * time.Second
	w := &flushWatcher{header: http.Header{}, flushed: func(sent string) {
		if !strings.Contains(sent, "This week") || strings.Contains(sent, "colophon") {
			t.Error("sent first:", sent)
		}
		close(arrived)
	}}
	r, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, h.site+"/paper?zone=UTC", nil)
	r.AddCookie(h.cookies["owner"])
	h.service.ServeHTTP(w, r)
	if !strings.Contains(corner(w.sent.String()), "Porchlight") || !strings.HasSuffix(strings.TrimSpace(w.sent.String()), "</html>") {
		t.Error(w.sent.String())
	}
}

type flushWatcher struct {
	header  http.Header
	sent    strings.Builder
	flushed func(string)
}

func (w *flushWatcher) Header() http.Header         { return w.header }
func (w *flushWatcher) WriteHeader(int)             {}
func (w *flushWatcher) Write(b []byte) (int, error) { return w.sent.Write(b) }
func (w *flushWatcher) Flush()                      { w.flushed(w.sent.String()) }

// Only apps that answered this week are asked about another, and each member's
// corner is read with their own key.
func TestPaperYearIsForOneMember(t *testing.T) {
	h, apps := paperHarness(t)
	asked := &askedYears{}
	apps["folkweave"].set(func() {
		apps["folkweave"].shared = func(w http.ResponseWriter, r *http.Request) {
			asked.add(r.URL.Query().Get("from")[:4])
			key := r.Header.Get("Authorization")
			answerJSON(200, `{"items":[`+yearItem("post", "5", "2025-08-05", `"text":"for `+key[len(key)-12:]+`"`)+`],"more":false}`)(w, r)
		}
	})
	h.connectTo("guest", "folkweave")
	for _, user := range []string{"owner", "guest"} {
		_, key, err := h.service.apps().appClient(t.Context(), h.accounts.users[user].key, "folkweave")
		if err != nil {
			t.Fatal(err)
		}
		if got := corner(h.open(user, "?zone=UTC", 200)); !strings.Contains(got, "for "+key[len(key)-12:]) {
			t.Error(user, got)
		}
	}
	apps["folkweave"].set(func() {
		apps["folkweave"].shared = func(w http.ResponseWriter, r *http.Request) {
			asked.add("refused")
			answerJSON(403, `{"error":"approval_needed"}`)(w, r)
		}
	})
	asked.list = nil
	if page := h.open("owner", "?zone=UTC", 200); corner(page) != "" || !slices.Equal(asked.list, []string{"refused"}) {
		t.Error("a key without approval was used again", asked.list)
	}
	if w := h.send("owner", http.MethodHead, "/paper?zone=UTC", nil); w.Code != 200 || !slices.Equal(asked.list, []string{"refused"}) {
		t.Error("HEAD asked an app", asked.list)
	}
}

// What an app sends for another year is checked as closely as for this one.
func TestPaperYearCareful(t *testing.T) {
	h, apps := paperHarness(t)
	apps["imvault"].sharesIn(&askedYears{}, "2025-08-02",
		`{"kind":"photo","id":"ab1","from":"robin","text":"undated","width":8,"height":6,"at":"2025-08-05T09:00:00Z"}`,
		`{"kind":"photo","id":"ab2","from":"robin","text":"badly dated","width":8,"height":6,"at":"2025-08-05T09:00:00Z","taken_at":"yesterday"}`,
		`{"kind":"photo","id":"ab3","from":"robin","text":"another week","width":8,"height":6,"at":"2025-08-05T09:00:00Z","taken_at":"2025-08-09T00:00:00"}`,
		`{"kind":"photo","id":"../x","from":"robin","text":"bad address","width":8,"height":6,"at":"2025-08-05T09:00:00Z","taken_at":"2025-08-05T00:00:00"}`)
	apps["folkweave"].sharesIn(&askedYears{}, "2025-08-02",
		yearItem("post", "5", "2025-08-05", `"text":"<script>x</script> https://photos.example/s/shr_abcdefgh_ijklmnop `+strings.Repeat("word ", 200)+`"`))
	w := h.send("owner", http.MethodGet, "/paper?zone=UTC", nil)
	got := corner(w.Body.String())
	if !strings.Contains(got, "&lt;script&gt;") || strings.Count(got, "word") > 60 {
		t.Error(len(got), got)
	}
	for _, bad := range []string{"<script>", "shr_", "undated", "badly", "another week", "bad address", "<img"} {
		if strings.Contains(got, bad) {
			t.Errorf("the corner has %q", bad)
		}
	}
}

func TestPaperYearWeeks(t *testing.T) {
	for _, test := range []struct {
		zone, sunday       string
		years              int
		from, until, label string
	}{
		{"UTC", "2026-08-09", 1, "2025-08-02T00:00:00Z", "2025-08-09T00:00:00Z", "2025"},
		// Weeks across New Year keep their days and name both years.
		{"UTC", "2027-01-03", 1, "2025-12-27T00:00:00Z", "2026-01-03T00:00:00Z", "2025–26"},
		{"UTC", "2028-01-02", 3, "2024-12-26T00:00:00Z", "2025-01-02T00:00:00Z", "2024–25"},
		{"UTC", "2023-01-01", 1, "2021-12-25T00:00:00Z", "2022-01-01T00:00:00Z", "2021"},
		// February 29 at the end of a week, inside it and at its start.
		{"UTC", "2032-03-07", 1, "2031-03-01T00:00:00Z", "2031-03-08T00:00:00Z", "2031"},
		{"UTC", "2032-03-07", 4, "2028-02-29T00:00:00Z", "2028-03-07T00:00:00Z", "2028"},
		{"UTC", "2024-03-03", 1, "2023-02-25T00:00:00Z", "2023-03-04T00:00:00Z", "2023"},
		{"UTC", "2025-03-02", 1, "2024-02-23T00:00:00Z", "2024-03-01T00:00:00Z", "2024"},
		// The clocks change on other dates, and skip midnight in Chile.
		{"America/New_York", "2026-11-08", 1, "2025-11-01T00:00:00-04:00", "2025-11-08T00:00:00-05:00", "2025"},
		{"America/Santiago", "2026-09-13", 1, "2025-09-06T00:00:00-04:00", "2025-09-13T00:00:00-03:00", "2025"},
		{"America/Santiago", "2026-09-13", 4, "2022-09-06T00:00:00-04:00", "2022-09-13T00:00:00-03:00", "2022"},
		{"America/Santiago", "2025-09-14", 3, "2022-09-07T00:00:00-04:00", "2022-09-14T00:00:00-03:00", "2022"},
	} {
		zone, err := time.LoadLocation(test.zone)
		if err != nil {
			t.Fatal(err)
		}
		day, _ := time.ParseInLocation(time.DateOnly, test.sunday, zone)
		then := latestPaper(day).yearsBefore(test.years)
		if then.from().Format(time.RFC3339) != test.from || then.until().Format(time.RFC3339) != test.until || then.Year() != test.label {
			t.Errorf("%+v: %s to %s, %s", test, then.from().Format(time.RFC3339), then.until().Format(time.RFC3339), then.Year())
		}
	}
	// Every week an app may be asked for is seven days long and one it accepts.
	for _, name := range []string{"UTC", "America/New_York", "America/Santiago", "Australia/Lord_Howe", "Asia/Kolkata"} {
		zone, _ := time.LoadLocation(name)
		for week := range 60 * 52 {
			issue := latestPaper(time.Date(2026, 1, 4+7*week, 12, 0, 0, 0, zone))
			for n := 1; n <= paperYears; n++ {
				then := issue.yearsBefore(n)
				first, last := then.from(), then.day(-1)
				if hours := then.until().Sub(first).Hours(); hours < 166 || hours > 170 || last.Format("20060102") <= first.Format("20060102") || issue.from().Year()-first.Year() != n {
					t.Fatal(name, issue, n, then)
				}
			}
		}
	}
}

func TestPickCorner(t *testing.T) {
	base, _ := url.Parse("https://app.example")
	issue := latestPaper(paperNow)
	pick := func(apps map[string][]paperItem) *paperCorner {
		parts := map[string]paperPart{}
		for app, items := range apps {
			parts[app] = paperPart{base: base, items: items}
		}
		return pickCorner(issue, parts)
	}
	at := paperNow.AddDate(0, 0, -5)
	song := []paperItem{{Kind: "song", ID: "1", Page: "1", From: "Sam", About: "Newest", At: &at}, {Kind: "song", ID: "2", Page: "2", From: "Sam", About: "Older", At: &at}}
	story := []paperItem{{Kind: "story", ID: "1", Page: "1", From: "Sam", About: "A trail", Text: "Read it", Excerpt: "It rained", At: &at}}
	clip := paperPhotos("", "c1")
	clip[0].Kind = "clip"
	pictured := paperPosts("Long enough to win on length alone", "Bread")
	pictured[1].Photos = append(pictured[1].Photos, struct {
		ID     string `json:"id"`
		Alt    string `json:"alt"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	}{strings.Repeat("a", 32), "A loaf", 4, 3})

	if pick(nil) != nil || pick(map[string][]paperItem{"imvault": clip}) != nil {
		t.Error("a corner with nothing in it")
	}
	all := pick(map[string][]paperItem{"imvault": paperPhotos("", "p1", "p2"), "folkweave": pictured, "songstead": song, "tidings": story})
	if !strings.Contains(all.Photo.Src, "/p1/") || len(all.Posts) != 1 || all.Posts[0].Headline != "Long enough to win on length alone" || len(all.Songs) != 1 || all.Songs[0].Title != "Newest" || len(all.Stories) != 0 {
		t.Errorf("%+v", all)
	}
	post := pick(map[string][]paperItem{"folkweave": pictured, "tidings": story})
	if !strings.Contains(post.Photo.Src, "folkweave") || post.Posts[0].Headline != "Bread" || len(post.Stories) != 1 || post.Stories[0].Excerpt != "" {
		t.Errorf("%+v", post)
	}
	pictured[1].Text = ""
	if only := pick(map[string][]paperItem{"folkweave": pictured[1:]}); only.Photo == nil || len(only.Posts) != 0 {
		t.Errorf("%+v", only)
	}
}
