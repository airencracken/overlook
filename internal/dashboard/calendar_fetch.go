// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

type cachedCalendar struct {
	document *calendarDocument
	until    time.Time
}

type calendarFeeds struct {
	client  *http.Client
	slots   chan struct{}
	fetches singleflight.Group
	mu      sync.Mutex
	cache   map[[sha256.Size]byte]cachedCalendar
}

var errCalendarFeed = errors.New("could not load calendar feed")

func calendarRedirect(r *http.Request, previous []*http.Request) error {
	u, err := calendarAddress(r.URL.String())
	if err != nil || u.Scheme != r.URL.Scheme || len(previous) == 0 || len(previous) >= 4 ||
		!strings.EqualFold(u.Host, previous[0].URL.Host) {
		return errCalendarFeed
	}
	r.Header.Del("Referer")
	return nil
}

func newCalendarFeeds() *calendarFeeds {
	return &calendarFeeds{
		client: &http.Client{Transport: publicFeedTransport(), Timeout: 8 * time.Second, CheckRedirect: calendarRedirect},
		slots:  make(chan struct{}, 8),
		cache:  make(map[[sha256.Size]byte]cachedCalendar),
	}
}

func (c *calendarFeeds) read(ctx context.Context, account string, source calendarSource) (*calendarDocument, error) {
	cacheKey := sha256.Sum256([]byte(account + "\x00" + source.ID + "\x00" + source.Address))
	return joinFetch(ctx, &c.fetches, string(cacheKey[:]), func(ctx context.Context) (*calendarDocument, error) {
		c.mu.Lock()
		entry := c.cache[cacheKey]
		c.mu.Unlock()
		if time.Now().Before(entry.until) {
			if entry.document == nil {
				return nil, errCalendarFeed
			}
			return entry.document, nil
		}
		document, err := c.fetch(ctx, source.Address)
		ttl := 5 * time.Minute
		if err != nil {
			ttl = 30 * time.Second
		}
		c.mu.Lock()
		for key, item := range c.cache {
			if !time.Now().Before(item.until) {
				delete(c.cache, key)
			}
		}
		if len(c.cache) >= 32 {
			for key := range c.cache {
				delete(c.cache, key)
				break
			}
		}
		c.cache[cacheKey] = cachedCalendar{document, time.Now().Add(ttl)}
		c.mu.Unlock()
		return document, err
	})
}

func (c *calendarFeeds) fetch(ctx context.Context, address string) (*calendarDocument, error) {
	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	u, err := calendarAddress(address)
	if err != nil {
		return nil, errCalendarFeed
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errCalendarFeed
	}
	req.Header.Set("User-Agent", "Overlook Calendar")
	req.Header.Set("Accept", "text/calendar, */*;q=0.1")
	res, err := c.client.Do(req)
	if err != nil {
		return nil, errCalendarFeed
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errCalendarFeed
	}
	return parseCalendarFeed(res.Body)
}
