package main

import (
	"sync"
	"time"
)

type cacheEntry struct {
	body        []byte
	status      int
	contentType string
	expiresAt   time.Time
}

type MemoryCache struct {
	mu   sync.RWMutex
	ttl  time.Duration
	data map[string]cacheEntry
}

func NewMemoryCache(ttl time.Duration) *MemoryCache {
	if ttl <= 0 {
		ttl = 5 * time.Second
	}
	return &MemoryCache{ttl: ttl, data: make(map[string]cacheEntry)}
}

func (c *MemoryCache) Set(key string, status int, contentType string, body []byte) {
	c.mu.Lock()
	c.data[key] = cacheEntry{body: append([]byte(nil), body...), status: status, contentType: contentType, expiresAt: time.Now().Add(c.ttl)}
	c.mu.Unlock()
}

func (c *MemoryCache) Get(key string) (status int, contentType string, body []byte, ok bool) {
	c.mu.RLock()
	e, exists := c.data[key]
	c.mu.RUnlock()
	if !exists {
		return 0, "", nil, false
	}
	if time.Now().After(e.expiresAt) {
		c.mu.Lock()
		delete(c.data, key)
		c.mu.Unlock()
		return 0, "", nil, false
	}
	return e.status, e.contentType, append([]byte(nil), e.body...), true
}

func (c *MemoryCache) TTL() time.Duration { return c.ttl }
