package integrationtools

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/sipeed/picoclaw/pkg/config"
)

const (
	ddgFirstCooldown    = time.Minute
	ddgMaxCooldown      = 10 * time.Minute
	ddgMaxInterval      = 30 * time.Second
	ddgIntervalRecovery = 2 * time.Second // taken off after every successful search

	ddgCacheTTL        = 10 * time.Minute
	ddgCacheMaxEntries = 128
	ddgCacheMaxBytes   = 64 << 10 // per entry
)

// Search tools are created per agent, so the request limits and the cache are
// shared by the whole process. Otherwise concurrent agents would add up.
var (
	ddgLimits = newDDGLimiter()
	ddgCache  = &ddgResultCache{}
)

// ddgLimiter keeps the number of DuckDuckGo requests low: it spaces them, slows
// down after a block, and stops completely while a block cools down.
type ddgLimiter struct {
	head chan struct{} // held by the search that goes next; others wait in order

	mu           sync.Mutex
	baseInterval time.Duration
	interval     time.Duration // baseInterval, or more after a block
	maxWait      time.Duration
	last         time.Time // start of the latest request
	waiting      int
	blocks       int // blocks since the latest successful search
	blockedUntil time.Time
	blocked      chan struct{} // closed when a block starts
}

func newDDGLimiter() *ddgLimiter {
	return &ddgLimiter{
		head:         make(chan struct{}, 1),
		blocked:      make(chan struct{}),
		baseInterval: config.DefaultDuckDuckGoMinIntervalSeconds * time.Second,
		interval:     config.DefaultDuckDuckGoMinIntervalSeconds * time.Second,
		maxWait:      config.DefaultDuckDuckGoMaxWaitSeconds * time.Second,
	}
}

// configure applies the user's settings. Values that are not positive keep the
// current ones.
func (l *ddgLimiter) configure(interval, maxWait time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if maxWait > 0 {
		l.maxWait = maxWait
	}
	if interval > 0 && interval != l.baseInterval {
		if l.interval == l.baseInterval {
			l.interval = interval
		}
		l.baseInterval = interval
		l.interval = max(l.interval, interval)
	}
}

func (l *ddgLimiter) blockedErrorLocked() error {
	if wait := time.Until(l.blockedUntil); wait > 0 {
		return fmt.Errorf("%w for %s", errSearchProviderCooling, wait.Round(time.Second))
	}
	return nil
}

func (l *ddgLimiter) untilNextLocked() time.Duration {
	if l.last.IsZero() {
		return 0
	}
	return max(0, time.Until(l.last.Add(l.interval)))
}

// acquire waits until the next request may start. It returns at once when the
// wait would be longer than maxWait, and stops waiting when ctx ends or another
// search is blocked. When cached reports true on reaching the front of the
// queue, no request is needed and acquire returns false.
func (l *ddgLimiter) acquire(ctx context.Context, cached func() bool) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	l.mu.Lock()
	if err := l.blockedErrorLocked(); err != nil {
		l.mu.Unlock()
		return false, err
	}
	if l.untilNextLocked()+time.Duration(l.waiting)*l.interval > l.maxWait {
		l.mu.Unlock()
		return false, errSearchProviderBusy
	}
	deadline := time.Now().Add(l.maxWait)
	blocked := l.blocked
	l.waiting++
	l.mu.Unlock()
	counted := true // in l.waiting
	defer func() {
		if !counted {
			return
		}
		l.mu.Lock()
		l.waiting--
		l.mu.Unlock()
	}()

	select {
	case l.head <- struct{}{}:
		defer func() { <-l.head }()
	case <-ctx.Done():
		return false, ctx.Err()
	case <-blocked:
		return false, errSearchProviderCooling
	}

	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if cached() {
			return false, nil
		}
		l.mu.Lock()
		if err := l.blockedErrorLocked(); err != nil {
			l.mu.Unlock()
			return false, err
		}
		wait := l.untilNextLocked()
		if wait == 0 {
			// l.last counts this search from now on. Under the same lock, or a search
			// that comes in between would count it twice.
			l.last = time.Now()
			l.waiting--
			counted = false
			l.mu.Unlock()
			return true, nil
		}
		l.mu.Unlock()
		if time.Now().Add(wait).After(deadline) {
			return false, errSearchProviderBusy
		}

		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-ctx.Done():
		case <-blocked:
		}
		timer.Stop()
	}
}

// reportBlock starts a cooldown and returns its length. A block reported by a
// request that was already under way belongs to the same cooldown.
func (l *ddgLimiter) reportBlock() time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if wait := time.Until(l.blockedUntil); wait > 0 {
		return wait
	}
	cooldown := ddgFirstCooldown
	for range l.blocks {
		cooldown = min(cooldown*2, ddgMaxCooldown)
	}
	l.blocks++
	l.blockedUntil = time.Now().Add(cooldown)
	l.interval = min(l.interval*2, max(ddgMaxInterval, l.baseInterval))
	close(l.blocked)
	l.blocked = make(chan struct{})
	return cooldown
}

func (l *ddgLimiter) reportSuccess() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if time.Until(l.blockedUntil) > 0 {
		return // answered before the block, so it says nothing about it
	}
	l.blocks = 0
	l.interval = max(l.interval-ddgIntervalRecovery, l.baseInterval)
}

type ddgCacheKey struct {
	endpoint  string
	query     string
	rangeCode string
	count     int
}

func newDDGCacheKey(endpoint, query, rangeCode string, count int) ddgCacheKey {
	return ddgCacheKey{
		endpoint:  endpoint,
		query:     strings.ToLower(strings.Join(strings.Fields(query), " ")),
		rangeCode: rangeCode,
		count:     count,
	}
}

type ddgCacheEntry struct {
	output   string
	storedAt time.Time
}

// ddgResultCache holds recent results in memory only; they are never written to
// disk.
type ddgResultCache struct {
	mu      sync.Mutex
	entries map[ddgCacheKey]ddgCacheEntry
}

func (c *ddgResultCache) get(key ddgCacheKey) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok || time.Since(entry.storedAt) >= ddgCacheTTL {
		return "", false
	}
	return entry.output, true
}

func (c *ddgResultCache) put(key ddgCacheKey, output string) {
	if len(output) > ddgCacheMaxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[ddgCacheKey]ddgCacheEntry)
	}
	c.entries[key] = ddgCacheEntry{output: output, storedAt: time.Now()}

	var oldestKey ddgCacheKey
	var oldest time.Time
	for k, entry := range c.entries {
		if time.Since(entry.storedAt) >= ddgCacheTTL {
			delete(c.entries, k)
		} else if k != key && (oldest.IsZero() || entry.storedAt.Before(oldest)) {
			oldestKey, oldest = k, entry.storedAt
		}
	}
	if len(c.entries) > ddgCacheMaxEntries {
		delete(c.entries, oldestKey)
	}
}
