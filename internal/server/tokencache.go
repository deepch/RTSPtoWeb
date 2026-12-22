package server

import (
	"container/list"
	"sync"
	"time"
)

// tokenCacheSize bounds the token cache. Entries are keyed by token and ip,
// so a brute force of tokens or addresses fills it; the oldest entries go
// first and expired ones are purged on every call.
const tokenCacheSize = 10000

// tokenCache keeps granted answers of the token backend for ttl. LL-HLS
// asks for a playlist part several times a second per viewer; without the
// cache each request would call the backend. Only grants are kept:
// refusals and backend errors are asked again every time. A revoked token
// keeps working until its entry expires.
type tokenCache struct {
	ttl time.Duration // 0 turns the cache off
	max int
	now func() time.Time // time.Now; tests replace it

	mu      sync.Mutex
	entries map[tokenRequest]*list.Element
	order   *list.List // of *tokenEntry, oldest first; one ttl for all, so also by expiry
}

type tokenEntry struct {
	key     tokenRequest
	expires time.Time
}

func newTokenCache(ttl time.Duration, max int) *tokenCache {
	return &tokenCache{
		ttl:     ttl,
		max:     max,
		now:     time.Now,
		entries: map[tokenRequest]*list.Element{},
		order:   list.New(),
	}
}

// granted reports whether req was granted less than ttl ago.
func (c *tokenCache) granted(req tokenRequest) bool {
	if c == nil || c.ttl <= 0 {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	c.purge(now)
	_, ok := c.entries[req]
	return ok
}

// grant remembers a granted req for ttl.
func (c *tokenCache) grant(req tokenRequest) {
	if c == nil || c.ttl <= 0 || c.max <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	c.purge(now)
	if e, ok := c.entries[req]; ok {
		e.Value.(*tokenEntry).expires = now.Add(c.ttl)
		c.order.MoveToBack(e)
		return
	}
	for c.order.Len() >= c.max {
		c.remove(c.order.Front())
	}
	c.entries[req] = c.order.PushBack(&tokenEntry{key: req, expires: now.Add(c.ttl)})
}

// purge drops the expired entries from the front.
func (c *tokenCache) purge(now time.Time) {
	for e := c.order.Front(); e != nil && !now.Before(e.Value.(*tokenEntry).expires); e = c.order.Front() {
		c.remove(e)
	}
}

func (c *tokenCache) remove(e *list.Element) {
	delete(c.entries, e.Value.(*tokenEntry).key)
	c.order.Remove(e)
}

// len is the number of entries, for tests.
func (c *tokenCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len()
}
