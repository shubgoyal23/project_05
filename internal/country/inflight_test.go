package country

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestInflight_ReturnsResult(t *testing.T) {
	var g inflight[int]

	v, shared, err := g.do(context.Background(), "k", func(context.Context) (int, error) { return 42, nil })
	if err != nil || v != 42 || shared {
		t.Fatalf("do = %d, %v, %v; want 42, false, nil", v, shared, err)
	}
}

func TestInflight_ReturnsError(t *testing.T) {
	var g inflight[int]
	want := errors.New("boom")

	_, _, err := g.do(context.Background(), "k", func(context.Context) (int, error) { return 0, want })
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

func TestInflight_ConcurrentCallsShareOneRun(t *testing.T) {
	var (
		g       inflight[int]
		runs    atomic.Int32
		started = make(chan struct{})
		release = make(chan struct{})
	)
	fn := func(context.Context) (int, error) {
		if runs.Add(1) == 1 {
			close(started)
		}
		<-release
		return 7, nil
	}

	const callers = 20
	var (
		wg          sync.WaitGroup
		sharedCount atomic.Int32
	)
	wg.Add(1)
	go func() { // the leader
		defer wg.Done()
		if v, _, err := g.do(context.Background(), "k", fn); v != 7 || err != nil {
			t.Errorf("leader got %d, %v", v, err)
		}
	}()
	<-started

	for range callers - 1 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, shared, err := g.do(context.Background(), "k", fn)
			if v != 7 || err != nil {
				t.Errorf("follower got %d, %v", v, err)
			}
			if shared {
				sharedCount.Add(1)
			}
		}()
	}

	// Give followers time to join the run before it finishes.
	waitFor(t, func() bool {
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.calls["k"] != nil
	})
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()

	if n := runs.Load(); n != 1 {
		t.Fatalf("fn ran %d times, want 1", n)
	}
	if sharedCount.Load() == 0 {
		t.Fatal("no follower reported a shared result")
	}
}

func TestInflight_KeyIsForgottenAfterRun(t *testing.T) {
	var (
		g    inflight[int]
		runs atomic.Int32
	)
	fn := func(context.Context) (int, error) { return int(runs.Add(1)), nil }

	first, _, _ := g.do(context.Background(), "k", fn)
	second, _, _ := g.do(context.Background(), "k", fn)

	if first != 1 || second != 2 {
		t.Fatalf("got %d then %d, want a fresh run each time (1 then 2)", first, second)
	}
}

func TestInflight_RunKeepsContextValuesButNotCancellation(t *testing.T) {
	type ctxKey struct{}
	var g inflight[string]

	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), ctxKey{}, "request-id"))
	gotCtx := make(chan context.Context, 1)
	release := make(chan struct{})

	go func() {
		_, _, _ = g.do(ctx, "k", func(runCtx context.Context) (string, error) {
			gotCtx <- runCtx
			<-release
			return "", nil
		})
	}()

	runCtx := <-gotCtx
	cancel()
	defer close(release)

	if runCtx.Value(ctxKey{}) != "request-id" {
		t.Error("run context lost the caller's values")
	}
	select {
	case <-runCtx.Done():
		t.Error("run context was cancelled with the caller's context")
	case <-time.After(20 * time.Millisecond):
	}
}
