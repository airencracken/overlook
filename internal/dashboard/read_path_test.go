// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/quick"
	"time"
)

func TestTTLCacheEvictsExpiredThenSoonest(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	c := newTTLCache[string, int](3)
	c.now = func() time.Time { return now }
	c.put("short", 1, time.Minute)
	c.put("long", 2, time.Hour)
	c.put("middle", 3, 10*time.Minute)
	c.put("new", 4, 5*time.Minute)
	if _, ok := c.peek("short"); ok || c.len() != 3 {
		t.Fatal("a full cache did not drop the value closest to expiring")
	}
	for _, key := range []string{"long", "middle", "new"} {
		if _, ok := c.get(key); !ok {
			t.Fatalf("a live value %q was dropped", key)
		}
	}
	now = now.Add(7 * time.Minute)
	if _, ok := c.get("new"); ok {
		t.Fatal("an expired value was returned")
	}
	if value, ok := c.peek("new"); !ok || value != 4 {
		t.Fatal("peek lost an expired value before it was evicted")
	}
	c.put("later", 5, time.Minute)
	if _, ok := c.peek("new"); ok {
		t.Fatal("an expired value outlived a live one")
	}
	if _, ok := c.get("middle"); !ok {
		t.Fatal("a live value was dropped while an expired one was available")
	}
	c.put("middle", 6, time.Hour)
	if c.len() != 3 {
		t.Fatal("replacing a value evicted another")
	}
}

func TestTTLCacheNeverExceedsItsLimit(t *testing.T) {
	property := func(seed uint64, limit uint8) bool {
		size := int(limit%16) + 1
		c := newTTLCache[int, int](size)
		now := time.Unix(0, 0)
		c.now = func() time.Time { return now }
		random := rand.New(rand.NewPCG(seed, seed))
		for i := range 500 {
			now = now.Add(time.Duration(random.IntN(5)) * time.Second)
			c.put(random.IntN(40), i, time.Duration(random.IntN(30)+1)*time.Second)
			if c.len() > size {
				return false
			}
		}
		return true
	}
	if err := quick.Check(property, nil); err != nil {
		t.Fatal(err)
	}
}

func countingFeeds(delay time.Duration) (*feeds, *atomic.Int64) {
	f := newFeeds()
	var calls atomic.Int64
	f.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		time.Sleep(delay)
		return &http.Response{
			StatusCode: http.StatusOK, Request: r,
			Body: io.NopCloser(strings.NewReader("<rss><channel><item><title>A</title><link>/a</link></item></channel></rss>")),
		}, nil
	})
	return f, &calls
}

// TestFeedCacheHoldsAHouseholdsFeeds reads a few hundred feeds twice. The old
// cache held 64 and refetched nearly all of them on the second pass.
func TestFeedCacheHoldsAHouseholdsFeeds(t *testing.T) {
	f, calls := countingFeeds(0)
	const count = 400
	for range 2 {
		for i := range count {
			if got := f.read(t.Context(), fmt.Sprintf("https://feeds.example.org/%d", i)); got.Error != "" {
				t.Fatal(got.Error)
			}
		}
	}
	if calls.Load() != count {
		t.Fatalf("made %d publisher requests for %d feeds read twice", calls.Load(), count)
	}
	if f.cache.len() > maxCachedFeeds {
		t.Fatal("the feed cache outgrew its limit")
	}
}

func TestConcurrentReadsOfOneFeedShareOneFetch(t *testing.T) {
	f, calls := countingFeeds(50 * time.Millisecond)
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			if got := f.read(context.Background(), "https://feeds.example.org/busy"); got.Error != "" {
				t.Error(got.Error)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("32 readers of one feed made %d requests", calls.Load())
	}
}

func TestForecastCacheDropsTheSoonestToExpire(t *testing.T) {
	c := newConnectorService()
	now := time.Now()
	for i := range maxCachedForecasts {
		c.cache[forecastKey{Latitude: float64(i)}] = cachedForecast{Value: forecast{UpdatedAt: now}, Until: now.Add(time.Hour + time.Duration(i)*time.Second)}
	}
	soonest := forecastKey{Latitude: 7}
	c.cache[soonest] = cachedForecast{Value: forecast{UpdatedAt: now}, Until: now.Add(time.Minute)}
	c.mu.Lock()
	c.makeRoom(now)
	c.mu.Unlock()
	if _, ok := c.cache[soonest]; ok || len(c.cache) != maxCachedForecasts-1 {
		t.Fatalf("makeRoom kept the soonest forecast or dropped %d", maxCachedForecasts-len(c.cache))
	}
	old := forecastKey{Latitude: -1}
	c.cache[old] = cachedForecast{Value: forecast{UpdatedAt: now.Add(-forecastMaxAge - time.Minute)}, Until: now.Add(2 * time.Hour)}
	c.mu.Lock()
	c.makeRoom(now)
	c.mu.Unlock()
	if _, ok := c.cache[old]; ok || len(c.cache) != maxCachedForecasts-1 {
		t.Fatal("makeRoom kept a forecast too old to show, or dropped a usable one for it")
	}
}

func TestReadersShareTheDecodedDashboardWithoutChangingIt(t *testing.T) {
	f := newSharedFixture(t)
	f.enable()
	if w := f.do("marcus", http.MethodPost, "/api/shared-page/widgets", `{"id":"fridge","kind":"notes","title":"Fridge","text":"Milk"}`); w.Code != http.StatusOK {
		t.Fatalf("add a shared widget: %d %s", w.Code, w.Body.String())
	}
	v, ok := f.service.accountViewer("marcus")
	if !ok {
		t.Fatal("no viewer for the admin")
	}
	// Give the shared view spare room, as a decoded slice often has, so an
	// append that does not copy would write into it.
	v.Store.mu.Lock()
	v.Store.view.Pages = slices.Grow(v.Store.view.Pages, 4)
	v.Store.mu.Unlock()
	before := v.Store.current()
	seen := f.service.viewDashboard(v)
	if len(seen.Pages) != len(before.Pages)+1 || !seen.Pages[len(seen.Pages)-1].shared {
		t.Fatal("the viewer's dashboard is missing the shared page")
	}
	spare := before.Pages[:cap(before.Pages)]
	if spare[len(before.Pages)].ID != "" {
		t.Fatal("adding the shared page wrote into the stored dashboard")
	}
	if f.shared.current().Page.Widgets[0].changed != nil {
		t.Fatal("marking who changed a shared widget wrote into the stored shared page")
	}
	copy := v.Store.Snapshot()
	copy.Pages[0].Name = "Changed"
	if v.Store.current().Pages[0].Name == "Changed" {
		t.Fatal("a snapshot shares memory with the readers' dashboard")
	}
	saved := v.Store.Snapshot()
	saved.Pages[0].Name = "Saved name"
	if _, err := v.Store.Save(saved); err != nil {
		t.Fatal(err)
	}
	if v.Store.current().Pages[0].Name != "Saved name" {
		t.Fatal("readers did not see a saved dashboard")
	}
}

// TestWidgetRequestsDoNotDecodeTheDashboard measures what one cached widget
// request allocates on a full dashboard. Decoding the dashboard for each one
// cost about 260 KiB.
func TestWidgetRequestsDoNotDecodeTheDashboard(t *testing.T) {
	f := newScaleFixture(t)
	f.get(t, 0, "/api/feeds/p0-w0")
	const requests = 50
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for range requests {
		f.get(t, 0, "/api/feeds/p0-w0")
	}
	runtime.ReadMemStats(&after)
	if perRequest := (after.TotalAlloc - before.TotalAlloc) / requests; perRequest > 64<<10 {
		t.Fatalf("a cached widget request allocated %d KiB", perRequest>>10)
	}
}

// TestForecastCacheHoldsAHouseholdsPlaces asks for a few hundred places
// twice. The old cache held 96 and refetched most of them.
func TestForecastCacheHoldsAHouseholdsPlaces(t *testing.T) {
	c := newConnectorService()
	var calls atomic.Int64
	c.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		return forecastResponse(r, http.StatusOK, exampleForecast), nil
	})
	provider := c.provider(openMeteo)
	const count = 400
	for range 2 {
		for i := range count {
			if _, err := c.weather(t.Context(), provider, Place{"Somewhere", float64(i%80) - 40, float64(i%360) - 180}, "celsius"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if calls.Load() != count {
		t.Fatalf("made %d forecast requests for %d places asked twice", calls.Load(), count)
	}
}
