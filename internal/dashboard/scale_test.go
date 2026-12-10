// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The scale check is a measurement, not a regression test: it runs only with
// OVERLOOK_SCALE=1 and logs what it saw.
//
//	OVERLOOK_SCALE=1 go test -run '^TestScaleDashboards$' -v ./internal/dashboard
//
// It builds scaleUsers accounts with eight pages each, filled to the widget
// limit, whose feeds and forecasts come from one fake server that answers
// after a delay. It then loads every page the way the browser does (the page,
// then each widget's JSON) and the way curl does (one terminal render), and
// reports times, publisher requests, and memory.

const (
	scaleUsers       = 50
	scalePages       = 8
	scaleFeeds       = 400 // distinct feed addresses shared out among the accounts
	scalePlaces      = 120 // distinct weather places
	scalePublisherMS = 20
)

type scalePublisher struct {
	server   *httptest.Server
	secure   *httptest.Server
	feeds    atomic.Int64
	forecast atomic.Int64
	mu       sync.Mutex
	inFlight map[string]int
	overlaps atomic.Int64
}

func newScalePublisher(t testing.TB) *scalePublisher {
	p := &scalePublisher{inFlight: map[string]int{}}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Host + r.URL.String()
		p.mu.Lock()
		if p.inFlight[key] > 0 {
			p.overlaps.Add(1)
		}
		p.inFlight[key]++
		p.mu.Unlock()
		defer func() {
			p.mu.Lock()
			p.inFlight[key]--
			p.mu.Unlock()
		}()
		time.Sleep(scalePublisherMS * time.Millisecond)
		if strings.HasPrefix(r.URL.Path, "/feed/") {
			p.feeds.Add(1)
			w.Header().Set("Content-Type", "application/rss+xml")
			var b strings.Builder
			b.WriteString("<rss><channel>")
			for i := range 20 {
				fmt.Fprintf(&b, "<item><title>Story %d from %s</title><link>/story/%d</link></item>", i, r.URL.Path, i)
			}
			b.WriteString("</channel></rss>")
			_, _ = w.Write([]byte(b.String()))
			return
		}
		p.forecast.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"current":{"temperature_2m":4.5,"weather_code":3},"daily":{"time":["2026-12-09","2026-12-10","2026-12-11"],` +
			`"temperature_2m_max":[6,7,8],"temperature_2m_min":[1,2,3],"weather_code":[3,61,2],` +
			`"sunrise":["2026-12-09T07:40","2026-12-10T07:41","2026-12-11T07:42"],"sunset":["2026-12-09T16:20","2026-12-10T16:20","2026-12-11T16:20"]}}`))
	})
	p.server, p.secure = httptest.NewServer(handler), httptest.NewTLSServer(handler)
	t.Cleanup(p.server.Close)
	t.Cleanup(p.secure.Close)
	return p
}

// transport sends every request, whatever its host, to the fake servers:
// HTTPS to the TLS one, whose test certificate names no real host.
func (p *scalePublisher) transport() *http.Transport {
	plain, secure := p.server.Listener.Addr().String(), p.secure.Listener.Addr().String()
	tlsConfig := p.secure.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	tlsConfig.InsecureSkipVerify = true
	return &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			var d net.Dialer
			if strings.HasSuffix(address, ":443") {
				return d.DialContext(ctx, network, secure)
			}
			return d.DialContext(ctx, network, plain)
		},
		TLSClientConfig:     tlsConfig,
		MaxIdleConnsPerHost: 64,
	}
}

func scaleDashboard(user int) Dashboard {
	d := initial(nil)
	d.Pages = nil
	feed := func(n int) string { return "http://feeds.example/feed/" + strconv.Itoa(n%scaleFeeds) }
	for p := range scalePages {
		page := Page{ID: fmt.Sprintf("page-%d", p), Name: fmt.Sprintf("Page %d", p), Columns: 3}
		seed := user*97 + p*31
		add := func(w Widget) {
			w.ID = fmt.Sprintf("p%d-w%d", p, len(page.Widgets))
			if w.Title == "" {
				w.Title = w.Kind
			}
			page.Widgets = append(page.Widgets, w)
		}
		for i := range 8 {
			add(Widget{Kind: "feed", FeedURL: feed(seed + i*13)})
		}
		for i := range 2 {
			add(Widget{Kind: "headlines", Limit: 8, Links: []Link{
				{"One", feed(seed + 101 + i)}, {"Two", feed(seed + 202 + i)}, {"Three", feed(seed + 303 + i)},
			}})
		}
		for i := range 2 {
			n := (seed + i) % scalePlaces
			add(Widget{Kind: "weather", Units: "celsius", Place: &Place{"Place " + strconv.Itoa(n), float64(n%80) - 40, float64(n)}})
		}
		add(Widget{Kind: "notes", Text: strings.Repeat("A note line about the week.\n", 20)})
		add(Widget{Kind: "tasks", Tasks: []Task{{"Water plants", false}, {"Call home", true}, {"Pay rent", false}}})
		add(Widget{Kind: "links", Links: []Link{{"Mail", "https://mail.example/"}, {"Docs", "https://docs.example/"}}})
		add(Widget{Kind: "clock", Zones: []string{"UTC", "Asia/Tokyo"}})
		add(Widget{Kind: "calendar"})
		add(Widget{Kind: "countdown", Date: "2027-01-01"})
		add(Widget{Kind: "map", Place: &Place{"Harbor", 47.6, -122.3}})
		add(Widget{Kind: "apps"})
		add(Widget{Kind: "timer", Timer: &Timer{Minutes: 25}})
		add(Widget{Kind: "notes", Text: "Short"})
		page.Widgets = page.Widgets[:min(len(page.Widgets), 24)]
		d.Pages = append(d.Pages, page)
	}
	return d
}

type scaleFixture struct {
	service   *Service
	publisher *scalePublisher
	cookies   []*http.Cookie
	pages     [][]Page
}

func newScaleFixture(t testing.TB) *scaleFixture {
	settings, err := OpenSettings(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = settings.Close() })
	accounts := &Accounts{users: map[string]account{}, sessions: map[string]accountSession{}}
	f := &scaleFixture{publisher: newScalePublisher(t)}
	var owner *Store
	for user := range scaleUsers {
		name := fmt.Sprintf("member-%02d", user)
		store, err := settings.dashboard(context.Background(), name, nil)
		if err != nil {
			t.Fatal(err)
		}
		next := scaleDashboard(user)
		next.Revision = store.Snapshot().Revision
		if _, err := store.Save(next); err != nil {
			t.Fatal(err)
		}
		accounts.users[name] = account{store: store}
		if owner == nil {
			owner = store
		}
		f.pages = append(f.pages, next.Pages)
	}
	f.service = NewService(owner, Config{Accounts: accounts})
	f.service.feeds.client.Transport = f.publisher.transport()
	f.service.connectors.client.Transport = f.publisher.transport()
	for user := range scaleUsers {
		rec := httptest.NewRecorder()
		if !accounts.issue(rec, httptest.NewRequest("GET", "https://overlook.example.org/", nil), fmt.Sprintf("member-%02d", user)) {
			t.Fatal("could not issue a session")
		}
		f.cookies = append(f.cookies, rec.Result().Cookies()[0])
	}
	return f
}

func (f *scaleFixture) get(t testing.TB, user int, path string) time.Duration {
	req := httptest.NewRequest(http.MethodGet, "https://overlook.example.org"+path, nil)
	req.AddCookie(f.cookies[user])
	rec := httptest.NewRecorder()
	started := time.Now()
	f.service.ServeHTTP(rec, req)
	elapsed := time.Since(started)
	if rec.Code != http.StatusOK {
		t.Errorf("%s for member %d: HTTP %d %s", path, user, rec.Code, rec.Body.String())
	}
	return elapsed
}

func widgetPath(w Widget) string {
	kind := w.Kind
	switch kind {
	case "feed":
		return "/api/feeds/" + w.ID
	case "headlines", "weather":
		return "/api/" + kind + "/" + w.ID
	}
	return ""
}

// browserRound loads every page of every account the way the dashboard does,
// with every account at once. It returns the time each page took to finish.
func (f *scaleFixture) browserRound(t testing.TB) []time.Duration {
	var mu sync.Mutex
	var times []time.Duration
	var wg sync.WaitGroup
	for user := range scaleUsers {
		wg.Go(func() {
			for _, page := range f.pages[user] {
				started := time.Now()
				f.get(t, user, "/")
				f.get(t, user, "/api/dashboard")
				var widgets sync.WaitGroup
				// Browsers open about six connections to one origin.
				slots := make(chan struct{}, 6)
				for _, w := range page.Widgets {
					if path := widgetPath(w); path != "" {
						widgets.Go(func() {
							slots <- struct{}{}
							defer func() { <-slots }()
							f.get(t, user, path)
						})
					}
				}
				widgets.Wait()
				mu.Lock()
				times = append(times, time.Since(started))
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return times
}

func (f *scaleFixture) terminalRound(t testing.TB) []time.Duration {
	var mu sync.Mutex
	var times []time.Duration
	var wg sync.WaitGroup
	for user := range scaleUsers {
		wg.Go(func() {
			for _, page := range f.pages[user] {
				elapsed := f.get(t, user, "/terminal/pages/"+page.ID+"?format=text")
				mu.Lock()
				times = append(times, elapsed)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return times
}

func scaleSummary(times []time.Duration) string {
	slices.Sort(times)
	at := func(p int) time.Duration { return times[(len(times)-1)*p/100].Round(time.Millisecond) }
	return fmt.Sprintf("%d pages: p50 %v, p95 %v, max %v", len(times), at(50), at(95), at(100))
}

func heapMiB() float64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return float64(m.HeapAlloc) / (1 << 20)
}

func allocatedMiB() float64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return float64(m.TotalAlloc) / (1 << 20)
}

func TestScaleDashboards(t *testing.T) {
	if os.Getenv("OVERLOOK_SCALE") == "" {
		t.Skip("set OVERLOOK_SCALE=1 to measure")
	}
	before := heapMiB()
	f := newScaleFixture(t)
	t.Logf("fixture: %d members, %d pages each, %d widgets per page, %d feeds, %d places; heap %.1f MiB",
		scaleUsers, scalePages, len(f.pages[0][0].Widgets), scaleFeeds, scalePlaces, heapMiB()-before)
	for round, name := range []string{"browser, cold caches", "browser, warm caches"} {
		feeds, forecasts := f.publisher.feeds.Load(), f.publisher.forecast.Load()
		allocated := allocatedMiB()
		started := time.Now()
		times := f.browserRound(t)
		t.Logf("%s: %s; wall %v; feed fetches %d, forecast fetches %d; allocated %.0f MiB; heap after %.1f MiB",
			name, scaleSummary(times), time.Since(started).Round(time.Millisecond),
			f.publisher.feeds.Load()-feeds, f.publisher.forecast.Load()-forecasts,
			allocatedMiB()-allocated, heapMiB()-before)
		_ = round
	}
	feeds, forecasts := f.publisher.feeds.Load(), f.publisher.forecast.Load()
	allocated := allocatedMiB()
	times := f.terminalRound(t)
	t.Logf("terminal, warm caches: %s; feed fetches %d, forecast fetches %d; allocated %.0f MiB",
		scaleSummary(times), f.publisher.feeds.Load()-feeds, f.publisher.forecast.Load()-forecasts, allocatedMiB()-allocated)
	t.Logf("overlapping fetches of one address: %d", f.publisher.overlaps.Load())
	allocated = allocatedMiB()
	const renders = 200
	f.get(t, 0, "/api/feeds/p0-w0")
	started := time.Now()
	for range renders {
		f.get(t, 0, "/api/feeds/p0-w0")
	}
	t.Logf("one cached feed widget: %v per request, %.1f KiB allocated per request",
		(time.Since(started) / renders).Round(time.Microsecond), (allocatedMiB()-allocated)*1024/renders)
}

func BenchmarkScaleCachedFeedWidget(b *testing.B) {
	f := newScaleFixture(b)
	f.get(b, 0, "/api/feeds/p0-w0")
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		f.get(b, 0, "/api/feeds/p0-w0")
	}
}
