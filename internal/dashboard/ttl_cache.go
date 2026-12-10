// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"sync"
	"time"
)

// ttlCache keeps up to limit values, each until its own expiry. When it is
// full, adding a value drops the one closest to expiring, which is an expired
// one if there is any, so a busy installation keeps its freshest results
// instead of losing a random live one.
type ttlCache[K comparable, V any] struct {
	mu      sync.Mutex
	limit   int
	now     func() time.Time
	entries map[K]ttlEntry[V]
}

type ttlEntry[V any] struct {
	value V
	until time.Time
}

func newTTLCache[K comparable, V any](limit int) *ttlCache[K, V] {
	return &ttlCache[K, V]{limit: limit, now: time.Now, entries: make(map[K]ttlEntry[V])}
}

// get returns a value that has not expired.
func (c *ttlCache[K, V]) get(key K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok || !c.now().Before(entry.until) {
		var zero V
		return zero, false
	}
	return entry.value, true
}

// peek returns a value even after it expired, for callers that may show a
// stale value when a refresh fails.
func (c *ttlCache[K, V]) peek(key K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	return entry.value, ok
}

func (c *ttlCache[K, V]) put(key K, value V, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if _, ok := c.entries[key]; !ok {
		// Expired values expire first, so this drops them before live ones.
		for len(c.entries) >= c.limit {
			var victim K
			var soonest time.Time
			first := true
			for k, entry := range c.entries {
				if first || entry.until.Before(soonest) {
					victim, soonest, first = k, entry.until, false
				}
			}
			delete(c.entries, victim)
		}
	}
	c.entries[key] = ttlEntry[V]{value: value, until: now.Add(ttl)}
}

func (c *ttlCache[K, V]) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}
