package api

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	cf "cf-tunnel-panel/internal/cloudflare"
	"cf-tunnel-panel/internal/store"
)

type cacheEntry struct {
	raw     json.RawMessage
	account string
	tunnel  string
	expires time.Time
}

type readCache struct {
	mu      sync.RWMutex
	ttl     time.Duration
	entries map[string]cacheEntry
}

func newReadCache(ttl time.Duration) *readCache {
	return &readCache{ttl: ttl, entries: map[string]cacheEntry{}}
}

func profileScope(p store.Profile) string { return p.ID + ":" + p.Updated }

func wantRefresh(r *http.Request) bool {
	v := r.URL.Query().Get("refresh")
	return v == "1" || v == "true"
}

func (c *readCache) enabled() bool { return c != nil && c.ttl > 0 }

func (c *readCache) getRaw(key string) (json.RawMessage, bool) {
	if !c.enabled() {
		return nil, false
	}
	c.mu.RLock()
	e, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok || time.Now().After(e.expires) {
		return nil, false
	}
	return e.raw, true
}

func (c *readCache) getMap(key string) (M, bool) {
	raw, ok := c.getRaw(key)
	if !ok {
		return nil, false
	}
	v, err := cf.Decode(raw)
	if err != nil {
		return nil, false
	}
	m := cf.Obj(v)
	return m, m != nil
}

func (c *readCache) set(key, account, tunnel string, value any) {
	if !c.enabled() {
		return
	}
	raw := json.RawMessage(cf.JSON(value))
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= 512 {
		for k, v := range c.entries {
			if now.After(v.expires) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= 512 {
			clear(c.entries)
		}
	}
	c.entries[key] = cacheEntry{raw: raw, account: account, tunnel: tunnel, expires: now.Add(c.ttl)}
}

func (c *readCache) invalidateAll() {
	if !c.enabled() {
		return
	}
	c.mu.Lock()
	clear(c.entries)
	c.mu.Unlock()
}

func (c *readCache) invalidateAccount(account string) {
	if !c.enabled() {
		return
	}
	c.mu.Lock()
	for k, v := range c.entries {
		if v.account == account {
			delete(c.entries, k)
		}
	}
	c.mu.Unlock()
}

func (c *readCache) invalidateTunnel(account, tunnel string) {
	if !c.enabled() {
		return
	}
	c.mu.Lock()
	for k, v := range c.entries {
		if v.account == account && (v.tunnel == "" || v.tunnel == tunnel) {
			delete(c.entries, k)
		}
	}
	c.mu.Unlock()
}
