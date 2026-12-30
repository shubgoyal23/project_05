package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"country-search/internal/cache"
	"country-search/internal/country"
	"country-search/internal/restcountries"
)

var india = country.Country{Name: "India", Capital: "New Delhi", Currency: "₹", Population: 1380004385}

// fakeSearcher returns a fixed answer and records the names it was given.
type fakeSearcher struct {
	mu     sync.Mutex
	names  []string
	result country.Country
	err    error
	panic  any
}

func (f *fakeSearcher) Search(_ context.Context, name string) (country.Country, error) {
	f.mu.Lock()
	f.names = append(f.names, name)
	f.mu.Unlock()
	if f.panic != nil {
		panic(f.panic)
	}
	return f.result, f.err
}

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func serve(t *testing.T, h http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeError(t *testing.T, body []byte) string {
	t.Helper()
	var er ErrorResponse
	if err := json.Unmarshal(body, &er); err != nil {
		t.Fatalf("error body is not JSON: %q (%v)", body, err)
	}
	return er.Error
}

func TestSearchCountries_Success(t *testing.T) {
	svc := &fakeSearcher{result: india}
	router := NewRouter(svc, discardLogger())

	rec := serve(t, router, http.MethodGet, SearchPath+"?name=India")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	const want = `{"name":"India","capital":"New Delhi","currency":"₹","population":1380004385}` + "\n"
	if got := rec.Body.String(); got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
	if len(svc.names) != 1 || svc.names[0] != "India" {
		t.Errorf("service got names %q, want [India]", svc.names)
	}
}

func TestSearchCountries_PassesDecodedName(t *testing.T) {
	svc := &fakeSearcher{result: india}
	router := NewRouter(svc, discardLogger())

	serve(t, router, http.MethodGet, SearchPath+"?name="+url.QueryEscape("Côte d'Ivoire"))
	serve(t, router, http.MethodGet, SearchPath+"?name=united+states")
	serve(t, router, http.MethodGet, SearchPath) // no parameter: the service validates

	want := []string{"Côte d'Ivoire", "united states", ""}
	for i, w := range want {
		if svc.names[i] != w {
			t.Errorf("call %d: service got %q, want %q", i, svc.names[i], w)
		}
	}
}

func TestSearchCountries_ErrorMapping(t *testing.T) {
	tests := []struct {
		name        string
		err         error
		wantStatus  int
		wantMessage string
	}{
		{"invalid name", fmt.Errorf("%w: the name query parameter is required", country.ErrInvalidName),
			http.StatusBadRequest, "invalid country name: the name query parameter is required"},
		{"not found", fmt.Errorf("%w: %w", country.ErrNotFound, restcountries.ErrNotFound),
			http.StatusNotFound, "no country matches the given name"},
		{"upstream timeout", country.ErrUpstreamTimeout,
			http.StatusGatewayTimeout, "the country data provider did not respond in time"},
		{"caller deadline", context.DeadlineExceeded,
			http.StatusGatewayTimeout, "the country data provider did not respond in time"},
		{"rate limited", country.ErrUpstreamRateLimited,
			http.StatusServiceUnavailable, "the country data provider is busy; retry shortly"},
		{"upstream unavailable hides details",
			fmt.Errorf("%w: %w", country.ErrUpstreamUnavailable, &restcountries.StatusError{StatusCode: 401, Message: "secret detail"}),
			http.StatusBadGateway, "the country data provider is unavailable"},
		{"client cancelled", context.Canceled, statusClientClosedRequest, "request cancelled"},
		{"unexpected", errors.New("something odd"), http.StatusInternalServerError, "internal server error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			router := NewRouter(&fakeSearcher{err: tt.err}, discardLogger())

			rec := serve(t, router, http.MethodGet, SearchPath+"?name=x")

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if msg := decodeError(t, rec.Body.Bytes()); msg != tt.wantMessage {
				t.Errorf("message = %q, want %q", msg, tt.wantMessage)
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
				t.Errorf("Content-Type = %q, want JSON", ct)
			}
		})
	}
}

func TestSearchCountries_RetryAfterWhenRateLimited(t *testing.T) {
	router := NewRouter(&fakeSearcher{err: country.ErrUpstreamRateLimited}, discardLogger())

	rec := serve(t, router, http.MethodGet, SearchPath+"?name=india")

	if got := rec.Header().Get("Retry-After"); got != "10" {
		t.Fatalf("Retry-After = %q, want 10", got)
	}
}

func TestRouter_MethodNotAllowed(t *testing.T) {
	router := NewRouter(&fakeSearcher{result: india}, discardLogger())

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		rec := serve(t, router, method, SearchPath+"?name=india")
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: status = %d, want 405", method, rec.Code)
		}
		if allow := rec.Header().Get("Allow"); !strings.Contains(allow, http.MethodGet) {
			t.Errorf("%s: Allow = %q, want it to list GET", method, allow)
		}
	}
}

func TestRouter_HeadIsAllowed(t *testing.T) {
	router := NewRouter(&fakeSearcher{result: india}, discardLogger())

	rec := serve(t, router, http.MethodHead, SearchPath+"?name=india")
	if rec.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", rec.Code)
	}
}

func TestRouter_UnknownPath(t *testing.T) {
	router := NewRouter(&fakeSearcher{result: india}, discardLogger())

	for _, path := range []string{"/", "/api/countries", "/api/countries/search/extra"} {
		if rec := serve(t, router, http.MethodGet, path); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s: status = %d, want 404", path, rec.Code)
		}
	}
}

func TestRouter_RecoversFromPanic(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	router := NewRouter(&fakeSearcher{panic: "boom"}, logger)

	rec := serve(t, router, http.MethodGet, SearchPath+"?name=india")

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if msg := decodeError(t, rec.Body.Bytes()); msg != "internal server error" {
		t.Errorf("message = %q", msg)
	}
	if !strings.Contains(logs.String(), "panic while handling request") {
		t.Errorf("panic was not logged; logs: %s", logs.String())
	}
}

func TestRouter_AbortHandlerPanicIsRethrown(t *testing.T) {
	router := NewRouter(&fakeSearcher{panic: http.ErrAbortHandler}, discardLogger())

	defer func() {
		if v := recover(); v != http.ErrAbortHandler {
			t.Fatalf("recovered %v, want http.ErrAbortHandler to propagate", v)
		}
	}()
	serve(t, router, http.MethodGet, SearchPath+"?name=india")
}

func TestRouter_LogsEachRequest(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	router := NewRouter(&fakeSearcher{err: country.ErrNotFound}, logger)

	serve(t, router, http.MethodGet, SearchPath+"?name=atlantis")

	var entry map[string]any
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var e map[string]any
		if err := json.Unmarshal([]byte(line), &e); err == nil && e["msg"] == "http request" {
			entry = e
		}
	}
	if entry == nil {
		t.Fatalf("no request log line; logs: %s", logs.String())
	}
	if entry["status"] != float64(http.StatusNotFound) || entry["method"] != "GET" || entry["path"] != SearchPath {
		t.Errorf("log entry = %v", entry)
	}
}

func TestStatusRecorder_DefaultsTo200(t *testing.T) {
	rec := &statusRecorder{ResponseWriter: httptest.NewRecorder()}
	_, _ = rec.Write([]byte("hi"))
	rec.WriteHeader(http.StatusTeapot) // too late: the first status wins

	if rec.status != http.StatusOK || rec.bytes != 2 {
		t.Fatalf("status = %d, bytes = %d; want 200, 2", rec.status, rec.bytes)
	}
	if rec.Unwrap() == nil {
		t.Fatal("Unwrap returned nil")
	}
}

// countingFetcher is a slow upstream that counts its calls, used to drive
// the real service through the real router.
type countingFetcher struct {
	delay time.Duration

	mu    sync.Mutex
	calls map[string]int
}

func (f *countingFetcher) callsFor(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[name]
}

func (f *countingFetcher) SearchByName(ctx context.Context, name string) ([]restcountries.Country, error) {
	f.mu.Lock()
	if f.calls == nil {
		f.calls = make(map[string]int)
	}
	f.calls[name]++
	f.mu.Unlock()

	select {
	case <-time.After(f.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if strings.EqualFold(name, "atlantis") {
		return nil, restcountries.ErrNotFound
	}
	return []restcountries.Country{{
		Names:      restcountries.Names{Common: name},
		Capitals:   []restcountries.Capital{{Name: name + " City", Attributes: restcountries.CapitalAttributes{Primary: true}}},
		Currencies: []restcountries.Currency{{Code: "XXX", Symbol: "¤"}},
		Population: int64(len(name)),
	}}, nil
}

// TestAPI_ConcurrentRequests sends many simultaneous requests through a
// real HTTP server, the real router, service and cache. Run with -race.
// Every request must get the right answer, and each distinct country must
// reach the upstream at most once.
func TestAPI_ConcurrentRequests(t *testing.T) {
	fetcher := &countingFetcher{delay: 20 * time.Millisecond}
	svc := country.NewService(fetcher, cache.NewMemory(time.Hour))
	srv := httptest.NewServer(NewRouter(svc, discardLogger()))
	t.Cleanup(srv.Close)

	names := []string{"India", "France", "Japan", "Brazil", "atlantis"}
	const perName = 40

	var wg sync.WaitGroup
	for _, name := range names {
		for range perName {
			wg.Add(1)
			go func() {
				defer wg.Done()
				resp, err := srv.Client().Get(srv.URL + SearchPath + "?name=" + url.QueryEscape(name))
				if err != nil {
					t.Errorf("GET %s: %v", name, err)
					return
				}
				defer resp.Body.Close()

				if name == "atlantis" {
					if resp.StatusCode != http.StatusNotFound {
						t.Errorf("GET atlantis: status = %d, want 404", resp.StatusCode)
					}
					return
				}
				if resp.StatusCode != http.StatusOK {
					t.Errorf("GET %s: status = %d, want 200", name, resp.StatusCode)
					return
				}
				var got country.Country
				if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
					t.Errorf("GET %s: decode: %v", name, err)
					return
				}
				want := country.Country{Name: name, Capital: name + " City", Currency: "¤", Population: int64(len(name))}
				if got != want {
					t.Errorf("GET %s = %+v, want %+v", name, got, want)
				}
			}()
		}
	}
	wg.Wait()

	// Each country that exists is fetched exactly once. "atlantis" is not
	// found, and failures are not cached, so requests arriving after a
	// failed fetch start a new one; concurrent ones still share it.
	for _, name := range names[:len(names)-1] {
		if n := fetcher.callsFor(name); n != 1 {
			t.Errorf("upstream called %d times for %s, want 1", n, name)
		}
	}
	if n := fetcher.callsFor("atlantis"); n < 1 || n > perName {
		t.Errorf("upstream called %d times for atlantis, want between 1 and %d", n, perName)
	}
}
