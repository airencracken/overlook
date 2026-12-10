// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"testing/quick"
	"unicode"
	"unicode/utf8"
)

// invisible reports a character itemText must never pass on: a control
// character, a bidirectional control, or a byte order mark.
func invisible(r rune) bool {
	return unicode.IsControl(r) || (r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069') || r == '\ufeff' ||
		r == '\u2028' || r == '\u2029'
}

func TestItemTextCleansAndBounds(t *testing.T) {
	for _, test := range []struct {
		name, raw string
		optional  bool
		want      string
		ok        bool
	}{
		{"plain", "Hello", false, "Hello", true},
		{"tabs and line breaks", "Lunch\tat\r\nnoon", false, "Lunch at noon", true},
		{"bidirectional override", "abc\u202edcba\u202c tail", false, "abcdcba tail", true},
		{"escape sequence", "red\x1b[31m text", false, "red [31m text", true},
		{"byte order mark", "\ufeffTitle", false, "Title", true},
		{"invalid UTF-8", "ok\xffay", false, "okay", true},
		{"nothing visible", " \t\u202e\n", false, "", false},
		{"optional and empty", "", true, "", true},
		{"at the source limit", strings.Repeat("a", 40), false, strings.Repeat("a", 20), true},
		{"over the source limit", strings.Repeat("a", 41), false, "", false},
		{"multibyte at the limit", strings.Repeat("é", 40), false, strings.Repeat("é", 20), true},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, ok := itemText(test.raw, 40, 20, test.optional)
			if got != test.want || ok != test.ok {
				t.Fatalf("itemText(%q) = %q, %v; want %q, %v", test.raw, got, ok, test.want, test.ok)
			}
		})
	}
}

// Property: whatever arrives, accepted text is one line of at most the
// display limit, with nothing invisible in it, and text over the source limit
// is never accepted.
func TestItemTextProperty(t *testing.T) {
	property := func(raw string, source, display uint8) bool {
		sourceMax, displayMax := int(source)%64+1, int(display)%32+1
		got, ok := itemText(raw, sourceMax, displayMax, false)
		if utf8.RuneCountInString(raw) > sourceMax {
			return !ok && got == ""
		}
		return ok == (got != "") && utf8.ValidString(got) && utf8.RuneCountInString(got) <= displayMax &&
			!strings.ContainsFunc(got, invisible) && got == strings.TrimSpace(got)
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 2000}); err != nil {
		t.Fatal(err)
	}
}

func songsteadTestClient() *hubClient {
	base, _ := url.Parse("https://music.example.org/songstead")
	return &hubClient{app: songsteadHub, base: base}
}

// songsteadTestReply is a three-song first page, decoded as Overlook reads it,
// with the first song changed.
func songsteadTestReply(t *testing.T, change func(map[string]any)) songsteadReply {
	t.Helper()
	raw := (&fakeHubApp{posts: 3}).queue("alice", 3)
	change(raw["items"].([]map[string]any)[0])
	body, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	var reply songsteadReply
	if err := json.Unmarshal(body, &reply); err != nil {
		t.Fatal(err)
	}
	return reply
}

func TestSongsteadLeavesOutUnusableSongs(t *testing.T) {
	for name, change := range map[string]func(map[string]any){
		"javascript link":            func(s map[string]any) { s["link"] = "javascript:alert(1)" },
		"link without a host":        func(s map[string]any) { s["link"] = "https:///watch" },
		"link with credentials":      func(s map[string]any) { s["link"] = "https://a:b@music.example/" },
		"link over 4096 bytes":       func(s map[string]any) { s["link"] = "https://music.example/" + strings.Repeat("a", 4096) },
		"unknown service":            func(s map[string]any) { s["service"] = "napster" },
		"unknown status":             func(s map[string]any) { s["status"] = "loved" },
		"empty title":                func(s map[string]any) { s["title"] = " " },
		"title of only controls":     func(s map[string]any) { s["title"] = "\x00\u202e\t" },
		"title over 500":             func(s map[string]any) { s["title"] = strings.Repeat("a", 501) },
		"artist over 500":            func(s map[string]any) { s["artist"] = strings.Repeat("a", 501) },
		"service name over 253":      func(s map[string]any) { s["service_name"] = strings.Repeat("a", 254) },
		"service name of only space": func(s map[string]any) { s["service_name"] = "\t" },
	} {
		t.Run(name, func(t *testing.T) {
			queue, err := songsteadTestClient().checkQueue(songsteadTestReply(t, change), 3)
			if err != nil {
				t.Fatalf("one unusable song hid the queue: %v", err)
			}
			if len(queue.Items) != 2 || queue.Items[0].Position != 2 || queue.Items[1].Position != 3 || queue.Total != 3 {
				t.Fatalf("the other songs did not show: %+v", queue)
			}
		})
	}
	// A song out of order means the reply is not the documented first page.
	if _, err := songsteadTestClient().checkQueue(songsteadTestReply(t, func(s map[string]any) { s["position"] = 7 }), 3); err != errHubReply {
		t.Fatalf("an out-of-order queue was accepted: %v", err)
	}
}

func TestSongsteadCleansSongText(t *testing.T) {
	longLink := "https://music.example/watch?v=" + strings.Repeat("a", 4096-len("https://music.example/watch?v="))
	queue, err := songsteadTestClient().checkQueue(songsteadTestReply(t, func(s map[string]any) {
		s["title"] = "Hoppípolla\t(live)\r\n\u202eedit"
		s["artist"] = "Sigur\nRós\x1b[0m"
		s["service_name"] = strings.Repeat("h", 253)
		s["link"] = longLink
	}), 3)
	if err != nil || len(queue.Items) != 3 {
		t.Fatalf("a song within Songstead's limits was refused: %v", err)
	}
	song := queue.Items[0]
	if song.Title != "Hoppípolla (live) edit" || song.Artist != "Sigur Rós [0m" || song.ServiceName != strings.Repeat("h", 100) ||
		song.Link != longLink {
		t.Fatalf("song text was not cleaned and cut: %+v", song)
	}
	queue, err = songsteadTestClient().checkQueue(songsteadTestReply(t, func(s map[string]any) {
		s["title"] = strings.Repeat("ü", 500)
		s["artist"] = ""
	}), 3)
	if err != nil || queue.Items[0].Title != strings.Repeat("ü", 300) || queue.Items[0].Artist != "" {
		t.Fatalf("a 500-character title was not cut to 300: %v %d", err, utf8.RuneCountInString(queue.Items[0].Title))
	}
}

func witmootTestClient() *hubClient {
	base, _ := url.Parse("https://forum.example.org/witmoot")
	return &hubClient{app: witmootHub, base: base}
}

// witmootTestReply is a first page of three conversations and two mentions,
// decoded as Overlook reads it.
func witmootTestReply(t *testing.T, change func(map[string]any)) witmootReply {
	t.Helper()
	body := witmootPage(change)
	var reply witmootReply
	if err := json.Unmarshal([]byte(body), &reply); err != nil {
		t.Fatal(err)
	}
	return reply
}

func TestWitmootLeavesOutUnusableItems(t *testing.T) {
	thread := func(change func(map[string]any)) func(map[string]any) {
		return func(r map[string]any) { change(r["replies"].([]map[string]any)[0]) }
	}
	mention := func(change func(map[string]any)) func(map[string]any) {
		return func(r map[string]any) { change(r["mentions"].([]map[string]any)[0]) }
	}
	threads := map[string]func(map[string]any){
		"link to another topic":    thread(func(p map[string]any) { p["url"] = "https://forum.example/topics/99?page=2#post-300" }),
		"link with an extra query": thread(func(p map[string]any) { p["url"] = "https://forum.example/topics/12?page=2&next=x#post-300" }),
		"link without a post":      thread(func(p map[string]any) { p["url"] = "https://forum.example/topics/12?page=2" }),
		"link to a script":         thread(func(p map[string]any) { p["url"] = "javascript:alert(1)//topics/12#post-1" }),
		"link with credentials":    thread(func(p map[string]any) { p["url"] = "https://a:b@forum.example/topics/12#post-1" }),
		"link with encoded slash":  thread(func(p map[string]any) { p["url"] = "https://forum.example/x%2Ftopics/12#post-1" }),
		"link to page zero":        thread(func(p map[string]any) { p["url"] = "https://forum.example/topics/12?page=0#post-1" }),
		"link to page 01":          thread(func(p map[string]any) { p["url"] = "https://forum.example/topics/12?page=01#post-1" }),
		"link page twice":          thread(func(p map[string]any) { p["url"] = "https://forum.example/topics/12?page=1&page=2#post-1" }),
		"fragment not a post":      thread(func(p map[string]any) { p["url"] = "https://forum.example/topics/12#top" }),
		"no unread":                thread(func(p map[string]any) { p["unread"] = 0 }),
		"no board id":              thread(func(p map[string]any) { p["board_id"] = 0 }),
		"blank board":              thread(func(p map[string]any) { p["board"] = " " }),
		"title of only controls":   thread(func(p map[string]any) { p["title"] = "\x1b\u202e\n" }),
		"long title":               thread(func(p map[string]any) { p["title"] = strings.Repeat("a", 301) }),
		"long board":               thread(func(p map[string]any) { p["board"] = strings.Repeat("a", 201) }),
		"repeated conversation": func(r map[string]any) {
			// The second conversation repeats the first; the first stays.
			r["replies"].([]map[string]any)[1]["conversation_id"] = 12
			r["replies"].([]map[string]any)[1]["url"] = "https://forum.example/topics/12#post-301"
		},
	}
	for name, change := range threads {
		t.Run(name, func(t *testing.T) {
			unread, err := witmootTestClient().checkUnread(witmootTestReply(t, change))
			if err != nil {
				t.Fatalf("one unusable conversation hid the card: %v", err)
			}
			if len(unread.Threads) != 2 || len(unread.Mentioned) != 2 || unread.Conversations != 3 {
				t.Fatalf("the other conversations did not show: %+v", unread)
			}
			if name != "repeated conversation" && unread.Threads[0].Title != "alice topic 1" {
				t.Fatalf("the unusable conversation showed: %+v", unread.Threads)
			}
		})
	}
	mentions := map[string]func(map[string]any){
		"mention of another post":   mention(func(p map[string]any) { p["url"] = "https://forum.example/topics/12#post-999" }),
		"mention without author":    mention(func(p map[string]any) { p["author"] = "" }),
		"mention with a local time": mention(func(p map[string]any) { p["created_at"] = "2026-12-09 18:04" }),
		"mention with no post":      mention(func(p map[string]any) { p["post_id"] = 0 }),
		"mention long author":       mention(func(p map[string]any) { p["author"] = strings.Repeat("s", 65) }),
		"repeated mention":          func(r map[string]any) { r["mentions"].([]map[string]any)[1]["post_id"] = 400 },
	}
	for name, change := range mentions {
		t.Run(name, func(t *testing.T) {
			unread, err := witmootTestClient().checkUnread(witmootTestReply(t, change))
			if err != nil {
				t.Fatalf("one unusable mention hid the card: %v", err)
			}
			if len(unread.Mentioned) != 1 || len(unread.Threads) != 3 {
				t.Fatalf("the other mention did not show: %+v", unread)
			}
		})
	}
}

func TestWitmootCleansItemText(t *testing.T) {
	unread, err := witmootTestClient().checkUnread(witmootTestReply(t, func(r map[string]any) {
		r["replies"].([]map[string]any)[0]["title"] = "lunch\x1b[2J\ttomorrow\u2066?"
		r["replies"].([]map[string]any)[0]["board"] = "The\nkitchen\u202e table"
		r["mentions"].([]map[string]any)[0]["author"] = "sam\nroot"
		r["mentions"].([]map[string]any)[0]["title"] = strings.Repeat("t", 300)
	}))
	if err != nil {
		t.Fatalf("text with tabs and line breaks hid the card: %v", err)
	}
	if got := unread.Threads[0]; got.Title != "lunch [2J tomorrow?" || got.Board != "The kitchen table" {
		t.Fatalf("conversation text was not cleaned: %+v", got)
	}
	if got := unread.Mentioned[0]; got.Author != "sam root" || got.Title != strings.Repeat("t", 300) {
		t.Fatalf("mention text was not cleaned: %+v", got)
	}
}

// TestHubCardsShowGoodItemsBesideABadOne checks the whole path: a Songstead
// or Witmoot reply with one unusable item still renders the others.
func TestHubCardsShowGoodItemsBesideABadOne(t *testing.T) {
	h := newHubHarness(t)
	h.connectAll()
	h.apps["songstead"].override = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/v1/queue" {
			return false
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		reply := (&fakeHubApp{posts: 3}).queue("alice", limit)
		items := reply["items"].([]map[string]any)
		items[0]["link"] = "javascript:alert(1)"
		if len(items) > 1 {
			items[1]["title"] = "Glósóli\n\u202e(remaster)"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reply)
		return true
	}
	w := h.get("/api/songstead/music", "alice")
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "javascript:") || !strings.Contains(w.Body.String(), `"title":"Glósóli (remaster)"`) {
		t.Fatalf("songstead card: %d %s", w.Code, w.Body.String())
	}
	h.apps["witmoot"].override = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/v1/unread" {
			return false
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(witmootPage(func(r map[string]any) {
			r["replies"].([]map[string]any)[0]["url"] = "javascript:alert(1)"
			r["mentions"].([]map[string]any)[0]["author"] = "sam\troot"
		})))
		return true
	}
	w = h.get("/api/witmoot/forum", "alice")
	var forum witmootUnread
	if err := json.Unmarshal(w.Body.Bytes(), &forum); err != nil || w.Code != http.StatusOK || len(forum.Threads) == 0 ||
		forum.Threads[0].Title != "alice topic 1" || len(forum.Mentioned) == 0 || forum.Mentioned[0].Author != "sam root" ||
		strings.Contains(w.Body.String(), "javascript:") {
		t.Fatalf("witmoot card: %d %s", w.Code, w.Body.String())
	}
}
