// SPDX-License-Identifier: AGPL-3.0-or-later

// Command apps runs stand-ins for all five apps on
// loopback for the browser checks. Their approval pages are comfylib's real
// ones. It prints each address as "id url". POST /test/arrive makes something
// new appear, and POST /test/for-you?as=MODE changes what the app answers when
// asked what people sent its member: see forYou. POST /test/search?as=MODE
// does the same for searches: see search. POST /test/shared?as=MODE does it for
// the Sunday paper, where "quiet" is a week with nothing in it. Only two years
// ago has anything else.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"maps"
	"math"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/airencracken/comfylib/apiscope"
	"github.com/airencracken/comfylib/connect"
	"github.com/airencracken/comfylib/token"
)

type app struct {
	id  string
	mu  sync.Mutex
	key string
	new bool
	// mode is how the app answers when asked what waits; see forYou.
	mode string
	// finds is how the app answers searches; see search.
	finds string
	// shares is how the app answers what was shared in a week, with the modes
	// of search and "quiet" for nothing.
	shares string
}

func main() {
	failed := make(chan error)
	for _, id := range []string{"tidings", "witmoot", "folkweave", "songstead", "imvault"} {
		handler, err := (&app{id: id}).handler()
		if err != nil {
			fail(err)
		}
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			fail(err)
		}
		fmt.Printf("%s http://%s\n", id, listener.Addr())
		server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
		go func() { failed <- server.Serve(listener) }()
	}
	fail(<-failed)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "apps:", err)
	os.Exit(1)
}

func (a *app) mint(context.Context, int64, string) (string, string, error) {
	key := token.NewPrefixed(map[string]string{"tidings": "tds", "witmoot": "wit", "folkweave": "fwk", "songstead": "sgs", "imvault": "imv"}[a.id]).Full
	if a.id == "tidings" {
		raw, _ := token.New()
		key = "tds_" + raw
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.key = key
	if a.mode == "approval" {
		a.mode = "" // the member has now approved the list
	}
	if a.finds == "approval" {
		a.finds = ""
	}
	if a.shares == "approval" {
		a.shares = ""
	}
	return "alex", key, nil
}

func (a *app) handler() (http.Handler, error) {
	provider, err := connect.NewProvider(connect.Config{
		App: a.id, Scopes: []apiscope.Scope{{Name: "read", Label: "Read", Description: "See what is waiting for you."}},
		Member:    func(*http.Request) (connect.Member, bool) { return connect.Member{ID: 1, Name: "alex"}, true },
		CSRF:      func(*http.Request) (string, string) { return "csrf", "token" },
		CheckCSRF: func(r *http.Request) bool { return r.PostFormValue("csrf") == "token" },
		Prompt: func(*http.Request, connect.Member) (connect.Prompt, error) {
			return connect.Prompt{Password: true}, nil
		},
		Confirm: func(_ *http.Request, _ connect.Member, password string) error {
			if password != "app-password" {
				return connect.Problem("That is not your password.")
			}
			return nil
		},
		Mint:  a.mint,
		Stamp: func(context.Context, int64) (string, error) { return "same", nil },
		End: func(_ context.Context, key string) error {
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.key == key {
				a.key = ""
			}
			return nil
		},
		SignIn: "/login", Cookie: a.id,
	})
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle(connect.Path, provider)
	mux.Handle(connect.Path+"/", provider)
	mux.HandleFunc("POST /test/arrive", func(http.ResponseWriter, *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.new = true
	})
	mux.HandleFunc("POST /test/for-you", func(_ http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.mode = r.URL.Query().Get("as")
	})
	mux.HandleFunc("POST /test/search", func(_ http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.finds = r.URL.Query().Get("as")
	})
	mux.HandleFunc("GET /api/v1/search", a.search)
	mux.HandleFunc("POST /test/shared", func(_ http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.shares = r.URL.Query().Get("as")
	})
	mux.HandleFunc("GET /api/v1/shared", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		mode := a.shares
		a.mu.Unlock()
		items := []map[string]any{}
		from, err := time.Parse(time.RFC3339, r.URL.Query().Get("from"))
		if ago := time.Now().Year() - from.Year(); mode == "" && err == nil && time.Since(from) < 300*24*time.Hour {
			items = a.shared(r)
		} else if mode == "" && err == nil && ago >= 2 {
			items = a.sharedLongAgo(from)
		}
		a.answer(w, r, mode, items, false)
	})
	mux.HandleFunc("GET /f/{id}/preview", landscape)
	mux.HandleFunc("GET /photos/{id}", landscape)
	if a.id == "imvault" {
		mux.HandleFunc("GET /f/{id}/thumb", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			picture := image.NewRGBA(image.Rect(0, 0, 160, 120))
			draw.Draw(picture, picture.Bounds(), image.NewUniform(color.RGBA{R: 90, G: 140, B: 170, A: 255}), image.Point{}, draw.Src)
			_ = png.Encode(w, picture)
		})
	}
	if a.id != "witmoot" && a.id != "imvault" {
		mux.HandleFunc("GET /api/v1/for-you", a.forYou)
	}
	if a.id == "folkweave" || a.id == "imvault" {
		mux.HandleFunc("GET /api/v1/me", a.read(func(*http.Request, bool) any { return map[string]any{"username": "alex", "scopes": []string{"read"}} }))
	}
	mux.HandleFunc("GET /api/v1/timeline", a.read(func(*http.Request, bool) any {
		return map[string]any{"group": map[string]any{"title": "The folks"}, "posts": []any{}, "generated_at": time.Now().UTC()}
	}))
	mux.HandleFunc("GET /api/v1/queue", a.read(func(*http.Request, bool) any {
		return map[string]any{"items": []any{}, "total": 0, "offset": 0, "limit": 4, "next": nil}
	}))
	mux.HandleFunc("GET /api/v1/reading-shelf", a.read(func(r *http.Request, arrived bool) any {
		stories := []map[string]any{{"id": 1, "title": "The quiet work of repairing a radio", "source": "Workbench", "published": time.Now().Add(-48 * time.Hour).Unix(), "read": false}}
		if arrived {
			stories = append([]map[string]any{{"id": 2, "title": "A new trail opens", "source": "City news", "published": time.Now().Unix() + 1, "read": false}}, stories...)
		}
		return map[string]any{"shelf": r.URL.Query().Get("shelf"), "more": false, "stories": stories}
	}))
	mux.HandleFunc("GET /api/v1/unread", a.read(func(*http.Request, bool) any {
		return map[string]any{"page": 1, "next_page": nil, "counts": map[string]int{"conversations": 2, "replies": 5, "mentions": 1},
			"replies": []map[string]any{{"conversation_id": 9, "title": "Sunday <b>lunch</b>", "board_id": 1, "board": "The kitchen table", "unread": 4,
				"url": "https://forum.example/topics/9#post-31"}, {"conversation_id": 12, "title": "Who has the ladder?", "board_id": 1, "board": "The kitchen table", "unread": 1,
				"url": "https://forum.example/topics/12#post-44"}},
			"mentions": []map[string]any{{"post_id": 44, "conversation_id": 12, "title": "Who has the ladder?", "board_id": 1, "board": "The kitchen table", "author": "sam",
				"created_at": time.Now().Add(-30 * time.Minute).UTC().Format(time.RFC3339), "url": "https://forum.example/topics/12#post-44"}}}
	}))
	return mux, nil
}

// read answers one API route for the current key.
func (a *app) read(answer func(*http.Request, bool) any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, err := apiscope.Bearer{}.Token(r)
		a.mu.Lock()
		held, arrived := a.key, a.new
		a.mu.Unlock()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if err != nil || held == "" || strings.TrimSpace(key) != held {
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+a.id+`", error="invalid_token"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if err := json.NewEncoder(w).Encode(answer(r, arrived)); err != nil && !errors.Is(err, net.ErrClosed) {
			fmt.Fprintln(os.Stderr, "apps:", err)
		}
	}
}

// waiting is what people sent or said to the member in each app, newest first.
func (a *app) waiting() []map[string]any {
	item := func(kind string, id, page int64, text, about string, age time.Duration) map[string]any {
		return map[string]any{"kind": kind, "id": id, "page_id": page, "from": "sam", "text": text, "about": about, "at": time.Now().Add(-age).UTC().Truncate(time.Second)}
	}
	switch a.id {
	case "tidings":
		return []map[string]any{item("story", 1, 1, "This made me think of your shed. <b>Really</b>", "The quiet work of repairing a radio", 2*time.Hour)}
	case "folkweave":
		items := []map[string]any{item("reply", 31, 7, "Shall we take her on Sunday? https://photos.example/s/shr_secret", "The puppy arrives this week", time.Hour)}
		if a.mode == "many" {
			for id := int64(40); id < 49; id++ {
				items = append(items, item("followed", id, 8, fmt.Sprintf("Reply number %d", id), "Garden plans", 10*time.Hour+time.Duration(id)*time.Minute))
			}
		}
		return items
	}
	song := item("song", 3, 3, "Play it loud", "Porchlight – Demo artist", 3*time.Hour)
	if a.mode == "many" {
		song["group"] = "Kitchen band"
	}
	return []map[string]any{song, item("comment", 5, 4, "This one stayed with me", "Hoppípolla – Sigur Rós", 4*time.Hour)}
}

// forYou answers GET /api/v1/for-you as the app's mode says: "older" is a
// release without it, "approval" a key approved for less, "broken" an error,
// "dealt" nothing left, "many" a long list, and "" a short one.
func (a *app) forYou(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	mode, items := a.mode, a.waiting()
	a.mu.Unlock()
	switch mode {
	case "older":
		if a.id == "tidings" {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		http.NotFound(w, r)
	case "approval":
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"approval_needed","message":"Connect again."}`))
	case "broken":
		w.WriteHeader(http.StatusInternalServerError)
	default:
		if mode == "dealt" {
			items = []map[string]any{}
		}
		a.read(func(*http.Request, bool) any { return map[string]any{"items": items, "more": false} })(w, r)
	}
}

// search answers GET /api/v1/search as the app's mode says: "older" is a
// release that cannot be searched, "approval" a key approved for less,
// "broken" an error, "slow" no answer in time, and "" one or two matches for
// "lake" and nothing for other words.
func (a *app) search(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	finds := a.finds
	a.mu.Unlock()
	items := []map[string]any{}
	if r.URL.Query().Get("q") == "lake" {
		items = a.found()
	}
	a.answer(w, r, finds, items, true)
}

// answer sends items, or fails the way mode says.
func (a *app) answer(w http.ResponseWriter, r *http.Request, mode string, items []map[string]any, more bool) {
	switch mode {
	case "older":
		if a.id == "tidings" {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		http.NotFound(w, r)
	case "approval":
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"approval_needed","message":"Connect again."}`))
	case "broken":
		w.WriteHeader(http.StatusInternalServerError)
	case "slow":
		<-r.Context().Done()
	default:
		a.read(func(*http.Request, bool) any { return map[string]any{"items": items, "more": more} })(w, r)
	}
}

func (a *app) found() []map[string]any {
	item := func(kind string, id any, text, about string) map[string]any {
		return map[string]any{"kind": kind, "id": id, "page_id": 7, "from": "sam", "text": text, "about": about, "at": "2026-08-03T09:00:00Z"}
	}
	switch a.id {
	case "tidings":
		return []map[string]any{item("story", 7, "The path round the lake reopens after two winters of repairs.", "A new trail opens")}
	case "witmoot":
		conversation := item("conversation", 7, "", "Who is driving to the lake?")
		conversation["group"] = "The kitchen table"
		return []map[string]any{conversation}
	case "folkweave":
		return []map[string]any{item("post", 7, "Two days at the lake and nobody fell in. https://photos.example/s/shr_secret", ""), item("reply", 31, "The lake was <b>freezing</b>", "")}
	case "songstead":
		return []map[string]any{item("song", 7, "We played this all the way to the lake", "Porchlight – Demo artist")}
	}
	album, photo := item("album", "lake-weekend", "", "Lake weekend"), item("photo", "ab12", "Lake at dusk", "IMG_2041.jpg")
	album["files"], photo["taken"] = 42, "2026-08-01"
	album["thumb_url"], photo["thumb_url"] = "https://photos.example/f/ab11/thumb?v=0123456789abcdef", "https://photos.example/f/ab12/thumb?v=0123456789abcdef"
	return []map[string]any{album, photo}
}

// landscape draws hills in a different light for every address.
func landscape(w http.ResponseWriter, r *http.Request) {
	const width, height = 960, 640
	seed := 0
	for _, c := range r.PathValue("id") {
		seed = seed*31 + int(c)
	}
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	for x := range width {
		near := 420 + int(60*math.Sin(float64(x+seed%700)/170))
		far := 330 + int(50*math.Sin(float64(x+seed%900)/110))
		for y := range height {
			shade := color.RGBA{uint8(210 - seed%60 - y/8), uint8(170 + y/12), uint8(150 + seed%50 + y/10), 255}
			switch {
			case y > near:
				shade = color.RGBA{uint8(60 + seed%30), 84, 62, 255}
			case y > far:
				shade = color.RGBA{uint8(110 + seed%40), 128, 118, 255}
			}
			picture.SetRGBA(x, y, shade)
		}
	}
	w.Header().Set("Content-Type", "image/jpeg")
	_ = jpeg.Encode(w, picture, nil)
}

// sharedLongAgo is one thing from each app in an earlier year's week.
func (a *app) sharedLongAgo(from time.Time) []map[string]any {
	item := map[string]any{"id": 21, "page_id": 21, "from": "Robin", "at": from.Add(40 * time.Hour)}
	switch a.id {
	case "imvault":
		maps.Copy(item, map[string]any{"kind": "photo", "id": "ab21", "text": "The old gate, before it was painted", "width": 960, "height": 640,
			"taken_at": from.Add(40 * time.Hour).Format("2006-01-02T15:04:05")})
	case "folkweave":
		maps.Copy(item, map[string]any{"kind": "post", "text": "The well froze. We carried water up from the lane twice and then gave in and went to Sam's."})
	case "songstead":
		maps.Copy(item, map[string]any{"kind": "song", "text": "For the drive.", "about": "Low Tide", "artist": "The Demo Artists"})
	default:
		return []map[string]any{}
	}
	return []map[string]any{item}
}

// shared is what a household shared in the week that was asked for.
func (a *app) shared(r *http.Request) []map[string]any {
	from, err := time.Parse(time.RFC3339, r.URL.Query().Get("from"))
	if err != nil {
		return []map[string]any{}
	}
	item := func(kind string, id any, who, text string, day int, more map[string]any) map[string]any {
		out := map[string]any{"kind": kind, "id": id, "page_id": id, "from": who, "text": text, "at": from.AddDate(0, 0, day).Add(15 * time.Hour)}
		maps.Copy(out, more)
		return out
	}
	switch a.id {
	case "tidings":
		return []map[string]any{
			item("story", 7, "Sam", "You two should read this before you touch the shed roof.", 2, map[string]any{"about": "The path round the lake reopens after two winters of repairs", "group": "The Valley Courier",
				"excerpt": "Volunteers laid the last of four hundred sleepers on Saturday, and the first walkers were across it before the paint on the sign was dry."}),
			item("story", 8, "Robin", "", 4, map[string]any{"about": "What a hundred-year-old radio still picks up", "group": "Workbench", "excerpt": "The valves came from three countries and one of them had been a doorstop."}),
		}
	case "witmoot":
		return []map[string]any{
			item("conversation", 9, "Sam", "", 6, map[string]any{"about": "Who is driving to the lake?", "group": "The kitchen table", "started": true, "people": []string{"Sam", "Robin", "Alex"}}),
			item("conversation", 12, "Robin", "", 3, map[string]any{"about": "Who has the ladder?", "group": "Lost and found", "started": false, "people": []string{"Alex"}}),
		}
	case "folkweave":
		photo := []map[string]any{{"id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "alt": "Bread cooling by the window", "width": 960, "height": 640}, {"id": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "alt": "", "width": 960, "height": 640}}
		return []map[string]any{
			item("post", 7, "Robin", "The bread finally worked. Three flat ones went to the hens, who have no complaints, and the fourth came up like a hat. I am writing down what I did before I forget it: less water, a colder night, and leaving it alone.", 5, map[string]any{"photos": photo}),
			item("post", 8, "Sam", "Nobody fell in. https://photos.example/s/shr_secret1_abcdefgh", 6, nil),
			item("post", 9, "Alex", "Lunch at ours next Sunday. Bring a chair if you have one, and tell me by Friday if you are not eating meat this month, because I will be at the butcher early and I would rather not guess again.", 4,
				map[string]any{"event": map[string]any{"title": "Lunch at ours", "place": "The long table", "starts_at": from.AddDate(0, 0, 7).Add(13 * time.Hour)}}),
			item("post", 10, "Sam", "The swallows are back in the garage. Please leave the top window open.", 1, nil),
		}
	case "songstead":
		return []map[string]any{
			item("song", 3, "Sam", "We played this all the way to the lake and all the way home.", 6, map[string]any{"about": "Porchlight", "artist": "The Demo Artists", "group": "Kitchen band"}),
			item("song", 4, "Robin", "", 2, map[string]any{"about": "Slow Boat", "artist": "Nobody You Know"}),
		}
	}
	album := map[string]any{"group": "Lake weekend", "album_id": "lake-weekend", "width": 960, "height": 640}
	loose := map[string]any{"width": 960, "height": 640}
	return []map[string]any{
		item("photo", "ab11", "Sam", "The far shore at six in the morning", 6, album), item("photo", "ab12", "Robin", "", 6, album),
		item("photo", "ab13", "Sam", "", 6, album), item("photo", "ab14", "Robin", "Drying off", 6, album),
		item("photo", "ab15", "Alex", "First frost on the beans", 3, loose), item("clip", "ab16", "Robin", "The hens, unimpressed", 2, loose),
		item("photo", "ab17", "Sam", "", 1, loose),
	}
}
