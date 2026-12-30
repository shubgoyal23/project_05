package restcountries

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testAPIKey = "test-key"

// indiaSearchBody mirrors a real v5 response to /name?q=india, trimmed to
// the requested fields. Matches come back in alphabetical order.
const indiaSearchBody = `{
  "data": {
    "objects": [
      {
        "names": {"common": "British Indian Ocean Territory", "official": "British Indian Ocean Territory", "alternates": ["IO"]},
        "capitals": [{"name": "Diego Garcia", "attributes": {"primary": true}}],
        "currencies": [{"code": "USD", "name": "United States dollar", "symbol": "$"}],
        "population": 3000
      },
      {
        "names": {"common": "India", "official": "Republic of India", "alternates": ["IN", "Bharat"]},
        "capitals": [{"name": "New Delhi", "attributes": {"primary": true}}],
        "currencies": [{"code": "INR", "name": "Indian rupee", "symbol": "₹"}],
        "population": 1380004385
      }
    ],
    "meta": {"total": 2, "count": 2, "limit": 25, "offset": 0, "more": false}
  }
}`

// newTestClient starts a server running handler and returns a Client
// pointed at it.
func newTestClient(t *testing.T, handler http.HandlerFunc, opts ...Option) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	c, err := New(srv.URL+"/countries/v5", testAPIKey, opts...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func writeBody(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func TestNew_Validation(t *testing.T) {
	tests := []struct {
		name    string
		baseURL string
		apiKey  string
		wantErr bool
	}{
		{"valid https", DefaultBaseURL, "k", false},
		{"valid http", "http://localhost:9000/v5", "k", false},
		{"missing key", DefaultBaseURL, "", true},
		{"blank key", DefaultBaseURL, "   ", true},
		{"relative URL", "/countries/v5", "k", true},
		{"unsupported scheme", "ftp://example.com", "k", true},
		{"unparsable URL", "http://[::1", "k", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := New(tt.baseURL, tt.apiKey)
			if (err != nil) != tt.wantErr {
				t.Fatalf("New(%q, %q) error = %v, wantErr %v", tt.baseURL, tt.apiKey, err, tt.wantErr)
			}
		})
	}
}

func TestSearchByName_SendsExpectedRequest(t *testing.T) {
	var got *http.Request
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		writeBody(http.StatusOK, indiaSearchBody)(w, r)
	})

	if _, err := c.SearchByName(context.Background(), "united states"); err != nil {
		t.Fatalf("SearchByName: %v", err)
	}

	if got.Method != http.MethodGet {
		t.Errorf("method = %s, want GET", got.Method)
	}
	if got.URL.Path != "/countries/v5/name" {
		t.Errorf("path = %s, want /countries/v5/name", got.URL.Path)
	}
	q := got.URL.Query()
	if q.Get("q") != "united states" {
		t.Errorf("q = %q, want %q", q.Get("q"), "united states")
	}
	if q.Get("response_fields") != responseFields {
		t.Errorf("response_fields = %q, want %q", q.Get("response_fields"), responseFields)
	}
	if q.Get("limit") != "25" {
		t.Errorf("limit = %q, want 25", q.Get("limit"))
	}
	if auth := got.Header.Get("Authorization"); auth != "Bearer "+testAPIKey {
		t.Errorf("Authorization = %q, want Bearer %s", auth, testAPIKey)
	}
	if ua := got.Header.Get("User-Agent"); ua != userAgent {
		t.Errorf("User-Agent = %q, want %q", ua, userAgent)
	}
}

func TestSearchByName_EscapesQuery(t *testing.T) {
	var rawQuery string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		rawQuery = r.URL.RawQuery
		writeBody(http.StatusOK, indiaSearchBody)(w, r)
	})

	const name = "a&b=c/d"
	if _, err := c.SearchByName(context.Background(), name); err != nil {
		t.Fatalf("SearchByName: %v", err)
	}
	if strings.Contains(rawQuery, "q=a&b") {
		t.Fatalf("query not escaped: %s", rawQuery)
	}
}

func TestSearchByName_ParsesCountries(t *testing.T) {
	c := newTestClient(t, writeBody(http.StatusOK, indiaSearchBody))

	got, err := c.SearchByName(context.Background(), "india")
	if err != nil {
		t.Fatalf("SearchByName: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d countries, want 2", len(got))
	}

	india := got[1]
	if india.Names.Common != "India" || india.Names.Official != "Republic of India" {
		t.Errorf("names = %+v", india.Names)
	}
	if len(india.Names.Alternates) != 2 || india.Names.Alternates[1] != "Bharat" {
		t.Errorf("alternates = %v", india.Names.Alternates)
	}
	if len(india.Capitals) != 1 || india.Capitals[0].Name != "New Delhi" || !india.Capitals[0].Attributes.Primary {
		t.Errorf("capitals = %+v", india.Capitals)
	}
	if len(india.Currencies) != 1 || india.Currencies[0] != (Currency{Code: "INR", Name: "Indian rupee", Symbol: "₹"}) {
		t.Errorf("currencies = %+v", india.Currencies)
	}
	if india.Population != 1380004385 {
		t.Errorf("population = %d", india.Population)
	}
}

func TestSearchByName_EmptyResultIsNotFound(t *testing.T) {
	c := newTestClient(t, writeBody(http.StatusOK, `{"data":{"objects":[],"meta":{"total":0}}}`))

	_, err := c.SearchByName(context.Background(), "atlantis")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
}

func TestSearchByName_DropsRecordsWithoutName(t *testing.T) {
	body := `{"data":{"objects":[
		{"names":{"common":""},"population":1},
		{"names":{"common":"India"},"population":2}
	]}}`
	c := newTestClient(t, writeBody(http.StatusOK, body))

	got, err := c.SearchByName(context.Background(), "india")
	if err != nil {
		t.Fatalf("SearchByName: %v", err)
	}
	if len(got) != 1 || got[0].Names.Common != "India" {
		t.Fatalf("got %+v, want only India", got)
	}
}

func TestSearchByName_InvalidResponses(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{"not JSON", `<html>oops</html>`},
		{"wrong shape", `{"data":{"objects":"nope"}}`},
		{"no named records", `{"data":{"objects":[{"names":{"common":"  "}}]}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestClient(t, writeBody(http.StatusOK, tt.body))

			_, err := c.SearchByName(context.Background(), "india")
			if !errors.Is(err, ErrInvalidResponse) {
				t.Fatalf("error = %v, want ErrInvalidResponse", err)
			}
		})
	}
}

func TestSearchByName_BodyTooLarge(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":{"objects":[`))
		_, _ = w.Write([]byte(strings.Repeat(" ", maxResponseBytes)))
	})

	_, err := c.SearchByName(context.Background(), "india")
	if !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("error = %v, want ErrInvalidResponse", err)
	}
}

func TestSearchByName_DemoKeyResponseIsRejected(t *testing.T) {
	body := `{"data":{"_demo":{"message":"demo"},"objects":[{"names":{"common":"Canada"}}]}}`
	c := newTestClient(t, writeBody(http.StatusOK, body))

	_, err := c.SearchByName(context.Background(), "india")
	if !errors.Is(err, ErrDemoKey) {
		t.Fatalf("error = %v, want ErrDemoKey", err)
	}
}

func TestSearchByName_StatusErrors(t *testing.T) {
	tests := []struct {
		name     string
		status   int
		body     string
		wantIs   error
		wantCode string
	}{
		{
			name:     "missing key",
			status:   http.StatusUnauthorized,
			body:     `{"errors":[{"message":"Authorization key required.","code":"general.auth_key_missing"}]}`,
			wantIs:   ErrUnauthorized,
			wantCode: "general.auth_key_missing",
		},
		{
			name:   "frozen account",
			status: http.StatusForbidden,
			body:   `{"errors":[{"message":"Account frozen."}]}`,
			wantIs: ErrUnauthorized,
		},
		{
			name:   "rate limited",
			status: http.StatusTooManyRequests,
			body:   `{"errors":[{"message":"Too many requests."}]}`,
			wantIs: ErrRateLimited,
		},
		{
			name:   "server error with non-JSON body",
			status: http.StatusInternalServerError,
			body:   `internal error`,
		},
		{
			name:   "bad gateway with empty body",
			status: http.StatusBadGateway,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestClient(t, writeBody(tt.status, tt.body))

			_, err := c.SearchByName(context.Background(), "india")

			var se *StatusError
			if !errors.As(err, &se) {
				t.Fatalf("error = %v (%T), want *StatusError", err, err)
			}
			if se.StatusCode != tt.status {
				t.Errorf("StatusCode = %d, want %d", se.StatusCode, tt.status)
			}
			if se.Code != tt.wantCode {
				t.Errorf("Code = %q, want %q", se.Code, tt.wantCode)
			}
			if tt.wantIs != nil && !errors.Is(err, tt.wantIs) {
				t.Errorf("errors.Is(err, %v) = false", tt.wantIs)
			}
			if errors.Is(err, ErrNotFound) {
				t.Error("status error must not match ErrNotFound")
			}
		})
	}
}

func TestStatusError_Message(t *testing.T) {
	tests := []struct {
		err  *StatusError
		want string
	}{
		{&StatusError{StatusCode: 500}, "restcountries: unexpected status 500"},
		{&StatusError{StatusCode: 401, Code: "general.auth_key_missing", Message: "Authorization key required."},
			"restcountries: unexpected status 401 (general.auth_key_missing): Authorization key required."},
	}
	for _, tt := range tests {
		if got := tt.err.Error(); got != tt.want {
			t.Errorf("Error() = %q, want %q", got, tt.want)
		}
	}
}

func TestSearchByName_ContextDeadline(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := c.SearchByName(ctx, "india")
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("error = %v, want ErrTimeout", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error = %v, want it to wrap context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("SearchByName took %v, should stop at the deadline", elapsed)
	}
}

func TestSearchByName_HTTPClientTimeout(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}, WithHTTPClient(&http.Client{Timeout: 50 * time.Millisecond}))

	_, err := c.SearchByName(context.Background(), "india")
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("error = %v, want ErrTimeout", err)
	}
}

func TestSearchByName_ContextCancelledIsNotTimeout(t *testing.T) {
	c := newTestClient(t, writeBody(http.StatusOK, indiaSearchBody))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := c.SearchByName(ctx, "india")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if errors.Is(err, ErrTimeout) {
		t.Fatalf("a cancelled request must not be reported as a timeout: %v", err)
	}
}

func TestSearchByName_ConnectionRefused(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	baseURL := srv.URL
	srv.Close() // nothing listens on this address any more

	c, err := New(baseURL, testAPIKey)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	_, err = c.SearchByName(context.Background(), "india")
	if err == nil {
		t.Fatal("expected an error for a closed server")
	}
	if errors.Is(err, ErrTimeout) || errors.Is(err, ErrNotFound) {
		t.Fatalf("unexpected classification: %v", err)
	}
}

func TestSearchByName_BlankName(t *testing.T) {
	called := false
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { called = true })

	if _, err := c.SearchByName(context.Background(), "  "); err == nil {
		t.Fatal("expected an error for a blank name")
	}
	if called {
		t.Fatal("the API must not be called for a blank name")
	}
}
