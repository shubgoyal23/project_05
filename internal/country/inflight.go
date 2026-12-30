package country

import (
	"context"
	"fmt"
	"sync"
)

// inflight merges concurrent calls that share a key into one execution of
// the work, in the spirit of golang.org/x/sync/singleflight, written here
// so the project keeps to the standard library.
//
// Without it, a burst of requests for a country that is not cached yet
// would each call the upstream API, wasting quota and risking its rate
// limit. With it, the first caller starts the fetch and the rest wait for
// its result.
type inflight[T any] struct {
	mu    sync.Mutex
	calls map[string]*call[T]
}

// call is one execution of the work, shared by every caller waiting on it.
type call[T any] struct {
	done chan struct{} // closed once val and err are set
	val  T
	err  error
}

// do runs fn for key, unless a run for key is already in progress, in which
// case it waits for that run's result. shared reports whether the result
// came from a run another caller started.
//
// fn runs in its own goroutine with a context that keeps ctx's values but
// not its cancellation. Each caller stops waiting when its own ctx is done,
// and gets ctx.Err(), but the run carries on for the other callers, so a
// client that disconnects cannot fail requests that share its fetch. fn
// must therefore bound its own running time, for example with
// context.WithTimeout.
func (g *inflight[T]) do(ctx context.Context, key string, fn func(context.Context) (T, error)) (val T, shared bool, err error) {
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*call[T])
	}
	c, shared := g.calls[key]
	if !shared {
		c = &call[T]{done: make(chan struct{})}
		g.calls[key] = c
		go g.run(context.WithoutCancel(ctx), key, c, fn)
	}
	g.mu.Unlock()

	select {
	case <-c.done:
		return c.val, shared, c.err
	case <-ctx.Done():
		var zero T
		return zero, shared, ctx.Err()
	}
}

// run executes fn, publishes its result to c and forgets the key, so the
// next caller starts a fresh run. A panic in fn becomes an error rather
// than crashing the process from a background goroutine.
func (g *inflight[T]) run(ctx context.Context, key string, c *call[T], fn func(context.Context) (T, error)) {
	defer func() {
		if r := recover(); r != nil {
			c.err = fmt.Errorf("panic while fetching %q: %v", key, r)
		}
		g.mu.Lock()
		delete(g.calls, key)
		g.mu.Unlock()
		close(c.done)
	}()

	c.val, c.err = fn(ctx)
}
