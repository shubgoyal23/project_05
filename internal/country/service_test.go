package country

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"country-search/internal/cache"
	"country-search/internal/restcountries"
)

var (
	india = restcountries.Country{
		Names:      restcountries.Names{Common: "India", Official: "Republic of India", Alternates: []string{"IN", "Bharat"}},
		Capitals:   []restcountries.Capital{{Name: "New Delhi", Attributes: restcountries.CapitalAttributes{Primary: true}}},
		Currencies: []restcountries.Currency{{Code: "INR", Name: "Indian rupee", Symbol: "₹"}},
		Population: 1380004385,
	}
	biot = restcountries.Country{
		Names:      restcountries.Names{Common: "British Indian Ocean Territory", Official: "British Indian Ocean Territory"},
		Capitals:   []restcountries.Capital{{Name: "Diego Garcia", Attributes: restcountries.CapitalAttributes{Primary: true}}},
		Currencies: []restcountries.Currency{{Code: "USD", Symbol: "$"}},
		Population: 3000,
	}
	wantIndia = Country{Name: "India", Capital: "New Delhi", Currency: "₹", Population: 1380004385}
)

// fakeFetcher is a scriptable Fetcher that records how it was called.
type fakeFetcher struct {
	mu      sync.Mutex
	results map[string][]restcountries.Country // keyed by lower-cased query
	err     error
	calls   atomic.Int32
	queries []string

	// started, if set, receives a value when a call begins.
	started chan struct{}
	// gate, if set, blocks every call until it is closed or ctx ends.
	gate chan struct{}
	// panicWith, if set, makes the call panic.
	panicWith any
}

func (f *fakeFetcher) SearchByName(ctx context.Context, name string) ([]restcountries.Country, error) {
	f.calls.Add(1)
	f.mu.Lock()
	f.queries = append(f.queries, name)
	f.mu.Unlock()

	if f.started != nil {
		f.started <- struct{}{}
	}
	if f.gate != nil {
		select {
		case <-f.gate:
		case <-ctx.Done():
			return nil, fmt.Errorf("%w: %w", restcountries.ErrTimeout, ctx.Err())
		}
	}
	if f.panicWith != nil {
		panic(f.panicWith)
	}
	if f.err != nil {
		return nil, f.err
	}
	if r, ok := f.results[strings.ToLower(name)]; ok {
		return r, nil
	}
	return nil, restcountries.ErrNotFound
}

func newIndiaFetcher() *fakeFetcher {
	return &fakeFetcher{results: map[string][]restcountries.Country{
		"india": {biot, india},
	}}
}

// spyCache wraps a real cache and counts writes.
type spyCache struct {
	cache.Cache
	sets atomic.Int32
}

func (s *spyCache) Set(key string, value any) {
	s.sets.Add(1)
	s.Cache.Set(key, value)
}

func newSpyCache() *spyCache { return &spyCache{Cache: cache.NewMemory(0)} }

func TestSearch_CacheMissFetchesAndStores(t *testing.T) {
	f := newIndiaFetcher()
	c := newSpyCache()
	svc := NewService(f, c)

	got, err := svc.Search(context.Background(), "India")
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if got != wantIndia {
		t.Fatalf("Search = %+v, want %+v", got, wantIndia)
	}
	if n := f.calls.Load(); n != 1 {
		t.Fatalf("fetcher called %d times, want 1", n)
	}
	cached, ok := c.Get("india")
	if !ok || cached != wantIndia {
		t.Fatalf("cache[india] = %v, %v; want %+v", cached, ok, wantIndia)
	}
}

func TestSearch_CacheHitSkipsFetcher(t *testing.T) {
	f := newIndiaFetcher()
	c := cache.NewMemory(0)
	c.Set("india", wantIndia)
	svc := NewService(f, c)

	got, err := svc.Search(context.Background(), "India")
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if got != wantIndia {
		t.Fatalf("Search = %+v, want %+v", got, wantIndia)
	}
	if n := f.calls.Load(); n != 0 {
		t.Fatalf("fetcher called %d times on a cache hit, want 0", n)
	}
}

func TestSearch_SecondCallServedFromCache(t *testing.T) {
	f := newIndiaFetcher()
	svc := NewService(f, cache.NewMemory(0))

	for range 3 {
		if _, err := svc.Search(context.Background(), "India"); err != nil {
			t.Fatalf("Search: %v", err)
		}
	}
	if n := f.calls.Load(); n != 1 {
		t.Fatalf("fetcher called %d times for repeated searches, want 1", n)
	}
}

func TestSearch_QueriesDifferingInCaseAndSpacingShareACacheEntry(t *testing.T) {
	f := &fakeFetcher{results: map[string][]restcountries.Country{
		"united states": {{Names: restcountries.Names{Common: "United States"}}},
	}}
	svc := NewService(f, cache.NewMemory(0))

	for _, q := range []string{"United States", "  united   STATES ", "UNITED\tSTATES"} {
		got, err := svc.Search(context.Background(), q)
		if err != nil {
			t.Fatalf("Search(%q): %v", q, err)
		}
		if got.Name != "United States" {
			t.Fatalf("Search(%q).Name = %q", q, got.Name)
		}
	}
	if n := f.calls.Load(); n != 1 {
		t.Fatalf("fetcher called %d times, want 1", n)
	}
	if f.queries[0] != "United States" {
		t.Fatalf("fetcher got query %q, want it trimmed and collapsed", f.queries[0])
	}
}

func TestSearch_WrongTypeInCacheIsRefetched(t *testing.T) {
	f := newIndiaFetcher()
	c := cache.NewMemory(0)
	c.Set("india", "not a Country")
	svc := NewService(f, c)

	got, err := svc.Search(context.Background(), "india")
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if got != wantIndia {
		t.Fatalf("Search = %+v, want %+v", got, wantIndia)
	}
	if v, _ := c.Get("india"); v != wantIndia {
		t.Fatalf("bad cache entry was not replaced: %v", v)
	}
}

func TestSearch_InvalidNames(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{"empty", ""},
		{"only spaces", "   \t\n "},
		{"too long", strings.Repeat("a", MaxNameLength+1)},
		{"control character", "ind\x00ia"},
		{"invalid UTF-8", "ind\xffia"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newIndiaFetcher()
			svc := NewService(f, cache.NewMemory(0))

			_, err := svc.Search(context.Background(), tt.input)
			if !errors.Is(err, ErrInvalidName) {
				t.Fatalf("error = %v, want ErrInvalidName", err)
			}
			if n := f.calls.Load(); n != 0 {
				t.Fatalf("fetcher called %d times for an invalid name, want 0", n)
			}
		})
	}
}

func TestSearch_MaxLengthNameIsAccepted(t *testing.T) {
	name := strings.Repeat("é", MaxNameLength) // multi-byte: length counts characters
	svc := NewService(newIndiaFetcher(), cache.NewMemory(0))

	_, err := svc.Search(context.Background(), name)
	if errors.Is(err, ErrInvalidName) {
		t.Fatalf("a %d-character name was rejected: %v", MaxNameLength, err)
	}
}

func TestSearch_ErrorClassification(t *testing.T) {
	tests := []struct {
		name     string
		fetchErr error
		want     error
	}{
		{"not found", restcountries.ErrNotFound, ErrNotFound},
		{"timeout", fmt.Errorf("%w: boom", restcountries.ErrTimeout), ErrUpstreamTimeout},
		{"bare deadline", context.DeadlineExceeded, ErrUpstreamTimeout},
		{"rate limited", &restcountries.StatusError{StatusCode: 429}, ErrUpstreamRateLimited},
		{"unauthorized", &restcountries.StatusError{StatusCode: 401}, ErrUpstreamUnavailable},
		{"server error", &restcountries.StatusError{StatusCode: 500}, ErrUpstreamUnavailable},
		{"invalid response", restcountries.ErrInvalidResponse, ErrUpstreamUnavailable},
		{"demo key", restcountries.ErrDemoKey, ErrUpstreamUnavailable},
		{"unknown", errors.New("connection reset"), ErrUpstreamUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeFetcher{err: tt.fetchErr}
			svc := NewService(f, cache.NewMemory(0))

			_, err := svc.Search(context.Background(), "india")
			if !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
			if !errors.Is(err, tt.fetchErr) {
				t.Fatalf("error = %v, should still wrap the original %v", err, tt.fetchErr)
			}
		})
	}
}

func TestSearch_FailuresAreNotCached(t *testing.T) {
	f := &fakeFetcher{err: &restcountries.StatusError{StatusCode: 500}}
	c := newSpyCache()
	svc := NewService(f, c)

	for range 2 {
		if _, err := svc.Search(context.Background(), "india"); err == nil {
			t.Fatal("expected an error")
		}
	}
	if n := f.calls.Load(); n != 2 {
		t.Fatalf("fetcher called %d times, want 2 (errors must not be cached)", n)
	}
	if n := c.sets.Load(); n != 0 {
		t.Fatalf("cache written %d times after failures, want 0", n)
	}

	// Once the provider recovers, the next search succeeds and is cached.
	f.err = nil
	f.results = map[string][]restcountries.Country{"india": {india}}
	if _, err := svc.Search(context.Background(), "india"); err != nil {
		t.Fatalf("Search after recovery: %v", err)
	}
	if n := c.sets.Load(); n != 1 {
		t.Fatalf("cache written %d times after recovery, want 1", n)
	}
}

func TestSearch_FetchTimeout(t *testing.T) {
	f := newIndiaFetcher()
	f.gate = make(chan struct{}) // never opened: the fetch only ends at its deadline
	svc := NewService(f, cache.NewMemory(0), WithFetchTimeout(20*time.Millisecond))

	start := time.Now()
	_, err := svc.Search(context.Background(), "india")
	if !errors.Is(err, ErrUpstreamTimeout) {
		t.Fatalf("error = %v, want ErrUpstreamTimeout", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("Search took %v, want it bounded by the fetch timeout", elapsed)
	}
}

func TestSearch_CallerContextAlreadyDone(t *testing.T) {
	f := newIndiaFetcher()
	f.gate = make(chan struct{})
	defer close(f.gate)
	svc := NewService(f, cache.NewMemory(0))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := svc.Search(ctx, "india")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

// TestSearch_ConcurrentRequestsForSameCountryShareOneFetch checks that a
// burst of identical requests on a cold cache reaches the provider once.
func TestSearch_ConcurrentRequestsForSameCountryShareOneFetch(t *testing.T) {
	f := newIndiaFetcher()
	f.started = make(chan struct{}, 100)
	f.gate = make(chan struct{})
	svc := NewService(f, cache.NewMemory(0))

	const callers = 50
	var (
		wg      sync.WaitGroup
		results = make([]Country, callers)
		errs    = make([]error, callers)
	)
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = svc.Search(context.Background(), "India")
		}()
	}

	<-f.started // the first fetch is running and holding the others back
	close(f.gate)
	wg.Wait()

	for i := range callers {
		if errs[i] != nil {
			t.Fatalf("caller %d: %v", i, errs[i])
		}
		if results[i] != wantIndia {
			t.Fatalf("caller %d got %+v, want %+v", i, results[i], wantIndia)
		}
	}
	if n := f.calls.Load(); n != 1 {
		t.Fatalf("fetcher called %d times for %d concurrent identical searches, want 1", n, callers)
	}
}

// TestSearch_ConcurrentRequestsForDifferentCountries checks that distinct
// queries do not block or corrupt each other and are each fetched once.
func TestSearch_ConcurrentRequestsForDifferentCountries(t *testing.T) {
	names := []string{"india", "france", "japan", "brazil", "kenya", "canada", "peru", "chile"}
	f := &fakeFetcher{results: map[string][]restcountries.Country{}}
	for _, n := range names {
		f.results[n] = []restcountries.Country{{Names: restcountries.Names{Common: n}, Population: int64(len(n))}}
	}
	svc := NewService(f, cache.NewMemory(time.Hour))

	const rounds = 20
	var wg sync.WaitGroup
	for range rounds {
		for _, n := range names {
			wg.Add(1)
			go func() {
				defer wg.Done()
				got, err := svc.Search(context.Background(), n)
				if err != nil {
					t.Errorf("Search(%q): %v", n, err)
					return
				}
				if got.Name != n || got.Population != int64(len(n)) {
					t.Errorf("Search(%q) = %+v", n, got)
				}
			}()
		}
	}
	wg.Wait()

	if n := f.calls.Load(); n > int32(len(names)) {
		t.Fatalf("fetcher called %d times for %d distinct names, want at most one each", n, len(names))
	}
}

// TestSearch_CancelledCallerDoesNotAbortSharedFetch checks that a client
// giving up does not fail the fetch for others: the fetch finishes and its
// result is cached.
func TestSearch_CancelledCallerDoesNotAbortSharedFetch(t *testing.T) {
	f := newIndiaFetcher()
	f.started = make(chan struct{}, 1)
	f.gate = make(chan struct{})
	c := newSpyCache()
	svc := NewService(f, c)

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := svc.Search(ctx, "india")
		errCh <- err
	}()

	<-f.started
	cancel()
	if err := <-errCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled caller got %v, want context.Canceled", err)
	}

	close(f.gate) // let the fetch finish after its first caller left
	waitFor(t, func() bool { return c.sets.Load() == 1 })

	got, err := svc.Search(context.Background(), "india")
	if err != nil || got != wantIndia {
		t.Fatalf("Search after fetch = %+v, %v", got, err)
	}
	if n := f.calls.Load(); n != 1 {
		t.Fatalf("fetcher called %d times, want 1", n)
	}
}

func TestSearch_PanicInFetcherBecomesError(t *testing.T) {
	f := newIndiaFetcher()
	f.panicWith = "boom"
	svc := NewService(f, cache.NewMemory(0))

	_, err := svc.Search(context.Background(), "india")
	if err == nil || !strings.Contains(err.Error(), "panic") {
		t.Fatalf("error = %v, want a panic error", err)
	}

	// The service keeps working afterwards.
	f.panicWith = nil
	if _, err := svc.Search(context.Background(), "india"); err != nil {
		t.Fatalf("Search after panic: %v", err)
	}
}

func TestBestMatch(t *testing.T) {
	names := func(common, official string, alternates ...string) restcountries.Country {
		return restcountries.Country{Names: restcountries.Names{Common: common, Official: official, Alternates: alternates}}
	}
	var (
		niger       = names("Niger", "Republic of the Niger")
		nigeria     = names("Nigeria", "Federal Republic of Nigeria")
		dominica    = names("Dominica", "Commonwealth of Dominica")
		dominicanRe = names("Dominican Republic", "Dominican Republic")
		usa         = names("United States", "United States of America", "USA", "America")
		usMinor     = names("United States Minor Outlying Islands", "United States Minor Outlying Islands")
		usVirgin    = names("United States Virgin Islands", "Virgin Islands of the United States")
		indiaC      = names("India", "Republic of India", "Bharat")
		biotC       = names("British Indian Ocean Territory", "British Indian Ocean Territory")
	)

	tests := []struct {
		name    string
		query   string
		results []restcountries.Country
		want    string
	}{
		{"exact common name beats earlier partial match", "india", []restcountries.Country{biotC, indiaC}, "India"},
		{"exact common name beats longer name", "niger", []restcountries.Country{niger, nigeria}, "Niger"},
		{"exact name is case-insensitive", "NIGERIA", []restcountries.Country{niger, nigeria}, "Nigeria"},
		{"exact official name", "united states of america", []restcountries.Country{usa, usMinor, usVirgin}, "United States"},
		{"exact alternate name", "usa", []restcountries.Country{usMinor, usVirgin, usa}, "United States"},
		{"alternate name Bharat", "bharat", []restcountries.Country{biotC, indiaC}, "India"},
		{"prefix of common name beats substring", "domin", []restcountries.Country{names("Commonwealth of Dominica", "x"), dominica, dominicanRe}, "Dominica"},
		{"prefix of common name beats earlier substring match", "ind", []restcountries.Country{biotC, indiaC}, "India"},
		{"no exact or prefix match falls back to first result", "indian", []restcountries.Country{biotC, indiaC}, "British Indian Ocean Territory"},
		{"single result", "zzz", []restcountries.Country{indiaC}, "India"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := bestMatch(tt.query, tt.results)
			if got.Names.Common != tt.want {
				t.Fatalf("bestMatch(%q) = %q, want %q", tt.query, got.Names.Common, tt.want)
			}
		})
	}
}

func TestToCountry(t *testing.T) {
	tests := []struct {
		name string
		in   restcountries.Country
		want Country
	}{
		{
			name: "single capital and currency",
			in:   india,
			want: wantIndia,
		},
		{
			name: "primary capital is preferred over first listed",
			in: restcountries.Country{
				Names: restcountries.Names{Common: "South Africa"},
				Capitals: []restcountries.Capital{
					{Name: "Bloemfontein"},
					{Name: "Pretoria", Attributes: restcountries.CapitalAttributes{Primary: true}},
					{Name: "Cape Town"},
				},
				Currencies: []restcountries.Currency{{Code: "ZAR", Symbol: "R"}},
				Population: 59308690,
			},
			want: Country{Name: "South Africa", Capital: "Pretoria", Currency: "R", Population: 59308690},
		},
		{
			name: "first capital when none is primary",
			in: restcountries.Country{
				Names:    restcountries.Names{Common: "Bolivia"},
				Capitals: []restcountries.Capital{{Name: ""}, {Name: "Sucre"}, {Name: "La Paz"}},
			},
			want: Country{Name: "Bolivia", Capital: "Sucre"},
		},
		{
			name: "first currency with a symbol",
			in: restcountries.Country{
				Names:      restcountries.Names{Common: "Panama"},
				Currencies: []restcountries.Currency{{Code: "PAB"}, {Code: "USD", Symbol: "$"}},
			},
			want: Country{Name: "Panama", Currency: "$"},
		},
		{
			name: "currency code when no symbol exists",
			in: restcountries.Country{
				Names:      restcountries.Names{Common: "Somewhere"},
				Currencies: []restcountries.Currency{{Code: ""}, {Code: "XYZ"}},
			},
			want: Country{Name: "Somewhere", Currency: "XYZ"},
		},
		{
			name: "no capital and no currency",
			in:   restcountries.Country{Names: restcountries.Names{Common: "Antarctica"}, Population: 1000},
			want: Country{Name: "Antarctica", Population: 1000},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := toCountry(tt.in); got != tt.want {
				t.Fatalf("toCountry() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestOptions(t *testing.T) {
	svc := NewService(newIndiaFetcher(), cache.NewMemory(0), WithFetchTimeout(0), WithLogger(nil))
	if svc.fetchTimeout != DefaultFetchTimeout {
		t.Errorf("fetchTimeout = %v, want default for a non-positive value", svc.fetchTimeout)
	}
	if svc.logger == nil {
		t.Error("logger is nil after WithLogger(nil)")
	}

	svc = NewService(newIndiaFetcher(), cache.NewMemory(0), WithFetchTimeout(time.Second))
	if svc.fetchTimeout != time.Second {
		t.Errorf("fetchTimeout = %v, want 1s", svc.fetchTimeout)
	}
}

// waitFor polls cond until it is true or the test times out.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met before deadline")
		}
		time.Sleep(time.Millisecond)
	}
}
