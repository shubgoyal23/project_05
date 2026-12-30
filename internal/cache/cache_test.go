package cache

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

// fakeClock is a manually advanced clock for expiry tests.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newMemoryWithClock(ttl time.Duration, clock *fakeClock) *Memory {
	m := NewMemory(ttl)
	m.now = clock.Now
	return m
}

func TestMemory_GetMissingKey(t *testing.T) {
	m := NewMemory(0)

	v, ok := m.Get("missing")
	if ok {
		t.Fatalf("Get(missing) ok = true, want false")
	}
	if v != nil {
		t.Fatalf("Get(missing) value = %v, want nil", v)
	}
}

func TestMemory_SetThenGet(t *testing.T) {
	m := NewMemory(0)

	m.Set("india", "New Delhi")

	v, ok := m.Get("india")
	if !ok {
		t.Fatal("Get(india) ok = false, want true")
	}
	if v != "New Delhi" {
		t.Fatalf("Get(india) = %v, want New Delhi", v)
	}
}

func TestMemory_SetOverwrites(t *testing.T) {
	m := NewMemory(0)

	m.Set("k", 1)
	m.Set("k", 2)

	v, _ := m.Get("k")
	if v != 2 {
		t.Fatalf("Get(k) = %v, want 2", v)
	}
	if got := m.Len(); got != 1 {
		t.Fatalf("Len() = %d, want 1", got)
	}
}

func TestMemory_StoresAnyType(t *testing.T) {
	type country struct{ Name string }
	m := NewMemory(0)

	m.Set("struct", country{Name: "India"})
	m.Set("nil", nil)

	v, ok := m.Get("struct")
	if !ok || v.(country).Name != "India" {
		t.Fatalf("Get(struct) = %v, %v", v, ok)
	}
	// A stored nil is still a hit: presence is reported by the bool.
	if _, ok := m.Get("nil"); !ok {
		t.Fatal("Get(nil) ok = false, want true for a stored nil value")
	}
}

func TestMemory_Delete(t *testing.T) {
	m := NewMemory(0)
	m.Set("k", "v")

	m.Delete("k")
	m.Delete("never-set") // must not panic

	if _, ok := m.Get("k"); ok {
		t.Fatal("Get(k) after Delete ok = true, want false")
	}
}

func TestMemory_ZeroTTLNeverExpires(t *testing.T) {
	clock := newFakeClock()
	m := newMemoryWithClock(0, clock)
	m.Set("k", "v")

	clock.Advance(100 * 365 * 24 * time.Hour)

	if _, ok := m.Get("k"); !ok {
		t.Fatal("entry with zero TTL expired")
	}
}

func TestMemory_NegativeTTLMeansNoExpiry(t *testing.T) {
	clock := newFakeClock()
	m := newMemoryWithClock(-time.Minute, clock)
	m.Set("k", "v")

	clock.Advance(time.Hour)

	if _, ok := m.Get("k"); !ok {
		t.Fatal("entry with negative TTL expired")
	}
}

func TestMemory_EntryExpiresAfterTTL(t *testing.T) {
	clock := newFakeClock()
	m := newMemoryWithClock(time.Minute, clock)
	m.Set("k", "v")

	clock.Advance(59 * time.Second)
	if _, ok := m.Get("k"); !ok {
		t.Fatal("entry expired before its TTL")
	}

	clock.Advance(time.Second) // exactly at the TTL boundary
	if _, ok := m.Get("k"); ok {
		t.Fatal("entry still returned at its TTL")
	}
	if got := m.Len(); got != 0 {
		t.Fatalf("Len() = %d after reading an expired entry, want 0 (lazy removal)", got)
	}
}

func TestMemory_SetRefreshesTTL(t *testing.T) {
	clock := newFakeClock()
	m := newMemoryWithClock(time.Minute, clock)

	m.Set("k", "old")
	clock.Advance(50 * time.Second)
	m.Set("k", "new")
	clock.Advance(50 * time.Second) // 100s after the first Set, 50s after the second

	v, ok := m.Get("k")
	if !ok || v != "new" {
		t.Fatalf("Get(k) = %v, %v; want new, true", v, ok)
	}
}

func TestMemory_DeleteExpired(t *testing.T) {
	clock := newFakeClock()
	m := newMemoryWithClock(time.Minute, clock)

	m.Set("old-1", 1)
	m.Set("old-2", 2)
	clock.Advance(30 * time.Second)
	m.Set("fresh", 3)
	clock.Advance(30 * time.Second) // old-* hit their TTL, fresh is 30s old

	if removed := m.DeleteExpired(); removed != 2 {
		t.Fatalf("DeleteExpired() = %d, want 2", removed)
	}
	if got := m.Len(); got != 1 {
		t.Fatalf("Len() = %d, want 1", got)
	}
	if _, ok := m.Get("fresh"); !ok {
		t.Fatal("fresh entry was removed")
	}
}

func TestMemory_RunJanitorRemovesExpiredEntries(t *testing.T) {
	m := NewMemory(time.Millisecond)
	m.Set("k", "v")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		m.RunJanitor(ctx, 5*time.Millisecond)
		close(done)
	}()

	deadline := time.After(2 * time.Second)
	for m.Len() != 0 {
		select {
		case <-deadline:
			t.Fatal("janitor did not remove the expired entry")
		case <-time.After(5 * time.Millisecond):
		}
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunJanitor did not return after the context was cancelled")
	}
}

func TestMemory_RunJanitorNonPositiveIntervalReturns(t *testing.T) {
	m := NewMemory(time.Minute)

	done := make(chan struct{})
	go func() {
		m.RunJanitor(context.Background(), 0)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("RunJanitor(0) did not return immediately")
	}
}

// TestMemory_ConcurrentAccess mixes readers and writers on shared and
// distinct keys. Run with -race: the detector fails the test on any
// unsynchronised access.
func TestMemory_ConcurrentAccess(t *testing.T) {
	m := NewMemory(time.Hour)

	const (
		goroutines = 64
		ops        = 1000
	)

	var wg sync.WaitGroup
	for g := range goroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			own := fmt.Sprintf("own-%d", g)
			for i := range ops {
				switch i % 5 {
				case 0:
					m.Set("shared", i)
				case 1:
					m.Get("shared")
				case 2:
					m.Set(own, i)
				case 3:
					if v, ok := m.Get(own); !ok || v.(int) != i-1 {
						t.Errorf("goroutine %d: Get(%s) = %v, %v; want %d", g, own, v, ok, i-1)
						return
					}
				case 4:
					m.Len()
					m.DeleteExpired()
				}
			}
		}()
	}
	wg.Wait()

	if got := m.Len(); got != goroutines+1 {
		t.Fatalf("Len() = %d, want %d", got, goroutines+1)
	}
}

// TestMemory_ConcurrentExpiryAndSet races lazy removal of an expired entry
// against a Set of a fresh value for the same key. The fresh value must
// never be lost.
func TestMemory_ConcurrentExpiryAndSet(t *testing.T) {
	clock := newFakeClock()
	m := newMemoryWithClock(time.Minute, clock)

	for round := range 200 {
		m.Set("k", "stale")
		clock.Advance(time.Minute) // "stale" is now expired

		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); m.Get("k") }()
		go func() { defer wg.Done(); m.Set("k", "fresh") }()
		wg.Wait()

		if v, ok := m.Get("k"); !ok || v != "fresh" {
			t.Fatalf("round %d: Get(k) = %v, %v; want fresh, true", round, v, ok)
		}
	}
}

func BenchmarkMemory_GetParallel(b *testing.B) {
	m := NewMemory(time.Hour)
	m.Set("india", "New Delhi")

	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			m.Get("india")
		}
	})
}

func BenchmarkMemory_SetParallel(b *testing.B) {
	m := NewMemory(time.Hour)

	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			m.Set(fmt.Sprintf("k%d", i%1024), i)
			i++
		}
	})
}
