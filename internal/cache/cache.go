// Package cache provides a small, thread-safe, in-memory key/value cache
// built only on the standard library.
package cache

import (
	"context"
	"sync"
	"time"
)

// Cache is the minimal behaviour the rest of the application depends on.
// Implementations must be safe for concurrent use.
type Cache interface {
	// Get returns the value stored under key and true, or nil and false
	// when the key is absent or its entry has expired.
	Get(key string) (any, bool)
	// Set stores value under key, replacing any previous value.
	Set(key string, value any)
}

// entry is a stored value together with the moment it stops being valid.
type entry struct {
	value     any
	expiresAt time.Time // zero value: the entry never expires
}

func (e entry) expired(now time.Time) bool {
	return !e.expiresAt.IsZero() && !now.Before(e.expiresAt)
}

// Memory is an in-memory Cache guarded by a sync.RWMutex, so any number of
// readers can proceed in parallel while writers get exclusive access.
//
// Entries can optionally expire after a fixed time-to-live. Expired entries
// are never returned; they are removed lazily on Get, and in bulk by
// DeleteExpired or RunJanitor.
//
// The zero value is not usable; create one with NewMemory.
type Memory struct {
	mu    sync.RWMutex
	items map[string]entry
	ttl   time.Duration

	// now is the clock. It is a field so tests can control time.
	now func() time.Time
}

// Compile-time check that *Memory satisfies Cache.
var _ Cache = (*Memory)(nil)

// NewMemory returns an empty cache whose entries live for ttl after they are
// set. A ttl of zero or less means entries never expire.
func NewMemory(ttl time.Duration) *Memory {
	if ttl < 0 {
		ttl = 0
	}
	return &Memory{
		items: make(map[string]entry),
		ttl:   ttl,
		now:   time.Now,
	}
}

// Get implements Cache.
func (m *Memory) Get(key string) (any, bool) {
	m.mu.RLock()
	e, ok := m.items[key]
	m.mu.RUnlock()
	if !ok {
		return nil, false
	}

	if e.expired(m.now()) {
		// Take the write lock to remove the stale entry. Check again
		// first: another goroutine may have stored a fresh value for the
		// same key between the two locks, and that value must survive.
		m.mu.Lock()
		if cur, ok := m.items[key]; ok && cur.expired(m.now()) {
			delete(m.items, key)
		}
		m.mu.Unlock()
		return nil, false
	}

	return e.value, true
}

// Set implements Cache.
func (m *Memory) Set(key string, value any) {
	e := entry{value: value}
	if m.ttl > 0 {
		e.expiresAt = m.now().Add(m.ttl)
	}

	m.mu.Lock()
	m.items[key] = e
	m.mu.Unlock()
}

// Delete removes key from the cache. Deleting a missing key is a no-op.
func (m *Memory) Delete(key string) {
	m.mu.Lock()
	delete(m.items, key)
	m.mu.Unlock()
}

// Len reports how many entries are stored, including expired entries that
// have not been removed yet.
func (m *Memory) Len() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.items)
}

// DeleteExpired removes every expired entry and reports how many it removed.
func (m *Memory) DeleteExpired() int {
	now := m.now()

	m.mu.Lock()
	defer m.mu.Unlock()

	removed := 0
	for key, e := range m.items {
		if e.expired(now) {
			delete(m.items, key)
			removed++
		}
	}
	return removed
}

// RunJanitor calls DeleteExpired every interval until ctx is cancelled, so
// entries that are never read again do not hold memory forever. It blocks;
// run it in its own goroutine. A non-positive interval returns immediately.
func (m *Memory) RunJanitor(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		return
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.DeleteExpired()
		}
	}
}
