// Package restcountries is an HTTP client for the REST Countries API v5
// (https://restcountries.com/docs/countries).
package restcountries

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultBaseURL is the root of the REST Countries v5 API.
	DefaultBaseURL = "https://api.restcountries.com/countries/v5"

	// DefaultTimeout bounds a whole request, from dialling to reading the
	// body, when the caller's context has no earlier deadline. It is a
	// backstop: callers are expected to set their own deadline on ctx.
	DefaultTimeout = 10 * time.Second

	// responseFields is the list of fields requested from the API.
	responseFields = "names.common,names.official,names.alternates,capitals,currencies,population"

	// searchLimit is how many matches to ask for. The API returns matches
	// in alphabetical order, and the right one is not always first (for
	// "india", "British Indian Ocean Territory" sorts before "India"), so
	// the caller needs a few candidates to choose from.
	searchLimit = 25

	// maxResponseBytes caps how much of a response body is read, so a
	// misbehaving upstream cannot exhaust memory.
	maxResponseBytes = 2 << 20 // 2 MiB

	userAgent = "country-search/1.0"
)

// Sentinel errors returned by Client. Test for them with errors.Is.
var (
	// ErrNotFound means the API answered successfully but no country
	// matched the query.
	ErrNotFound = errors.New("restcountries: no country matches the query")

	// ErrUnauthorized means the API rejected the API key (HTTP 401), or the
	// key's account is not allowed to make the request, for example
	// because its monthly quota is used up (HTTP 403).
	ErrUnauthorized = errors.New("restcountries: API key rejected")

	// ErrRateLimited means the API's rate limiter refused the request
	// (HTTP 429).
	ErrRateLimited = errors.New("restcountries: rate limited")

	// ErrTimeout means the request did not finish before its deadline.
	ErrTimeout = errors.New("restcountries: request timed out")

	// ErrInvalidResponse means the API answered with a body this client
	// could not parse or that failed validation.
	ErrInvalidResponse = errors.New("restcountries: invalid response")

	// ErrDemoKey means the request was made with the public demo key. That
	// key returns a fixed sample country for every query, so its answers
	// are rejected rather than served as real data.
	ErrDemoKey = errors.New("restcountries: the demo API key returns sample data only; configure a real API key")
)

// StatusError is returned when the API answers with an unexpected HTTP
// status. It matches ErrUnauthorized and ErrRateLimited through errors.Is
// when the status calls for it.
type StatusError struct {
	StatusCode int
	// Code and Message come from the API's error body, when it has one.
	Code    string
	Message string
}

func (e *StatusError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "restcountries: unexpected status %d", e.StatusCode)
	if e.Code != "" {
		fmt.Fprintf(&b, " (%s)", e.Code)
	}
	if e.Message != "" {
		fmt.Fprintf(&b, ": %s", e.Message)
	}
	return b.String()
}

// Is reports whether the status error corresponds to target, so callers can
// write errors.Is(err, restcountries.ErrRateLimited).
func (e *StatusError) Is(target error) bool {
	switch target {
	case ErrUnauthorized:
		return e.StatusCode == http.StatusUnauthorized || e.StatusCode == http.StatusForbidden
	case ErrRateLimited:
		return e.StatusCode == http.StatusTooManyRequests
	default:
		return false
	}
}

// Client calls the REST Countries API. It is safe for concurrent use.
type Client struct {
	baseURL    *url.URL
	apiKey     string
	httpClient *http.Client
}

// Option configures a Client.
type Option func(*Client)

// WithHTTPClient replaces the underlying *http.Client, for example to
// change transport settings or to point tests at a custom transport.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			c.httpClient = hc
		}
	}
}

// New returns a Client for the API at baseURL that authenticates with
// apiKey. baseURL must be an absolute http or https URL, normally
// DefaultBaseURL.
func New(baseURL, apiKey string, opts ...Option) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("restcountries: invalid base URL %q: %w", baseURL, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("restcountries: base URL %q must be an absolute http(s) URL", baseURL)
	}
	if strings.TrimSpace(apiKey) == "" {
		return nil, errors.New("restcountries: API key is required")
	}

	c := &Client{
		baseURL:    u,
		apiKey:     apiKey,
		httpClient: &http.Client{Timeout: DefaultTimeout},
	}
	for _, opt := range opts {
		opt(c)
	}
	return c, nil
}

// SearchByName returns the countries whose names contain name, compared
// without regard to case. The API matches against common, official,
// alternate and native names, and returns matches in alphabetical order of
// common name.
//
// It returns ErrNotFound when nothing matches. Other failures wrap one of
// the package's sentinel errors or are a *StatusError.
func (c *Client) SearchByName(ctx context.Context, name string) ([]Country, error) {
	if strings.TrimSpace(name) == "" {
		return nil, errors.New("restcountries: name is required")
	}

	endpoint := c.baseURL.JoinPath("name")
	q := url.Values{}
	q.Set("q", name)
	q.Set("response_fields", responseFields)
	q.Set("limit", strconv.Itoa(searchLimit))
	endpoint.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("restcountries: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, wrapTransportError("send request", err)
	}
	defer resp.Body.Close()

	body, err := readBody(resp.Body)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode != http.StatusOK {
		return nil, newStatusError(resp.StatusCode, body)
	}

	return parseSearchResponse(body)
}

// readBody reads at most maxResponseBytes of body.
func readBody(body io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, maxResponseBytes+1))
	if err != nil {
		return nil, wrapTransportError("read response", err)
	}
	if len(data) > maxResponseBytes {
		return nil, fmt.Errorf("%w: body larger than %d bytes", ErrInvalidResponse, maxResponseBytes)
	}
	return data, nil
}

// parseSearchResponse decodes and validates a 200 response body.
func parseSearchResponse(body []byte) ([]Country, error) {
	var sr searchResponse
	if err := json.Unmarshal(body, &sr); err != nil {
		return nil, fmt.Errorf("%w: decode body: %w", ErrInvalidResponse, err)
	}
	if len(sr.Data.Demo) > 0 && string(sr.Data.Demo) != "null" {
		return nil, ErrDemoKey
	}

	// A record without a common name cannot be shown to anyone; drop it
	// rather than fail the whole response.
	countries := make([]Country, 0, len(sr.Data.Objects))
	for _, c := range sr.Data.Objects {
		if strings.TrimSpace(c.Names.Common) == "" {
			continue
		}
		countries = append(countries, c)
	}

	switch {
	case len(sr.Data.Objects) == 0:
		return nil, ErrNotFound
	case len(countries) == 0:
		return nil, fmt.Errorf("%w: no record has a common name", ErrInvalidResponse)
	default:
		return countries, nil
	}
}

// newStatusError builds a *StatusError, keeping the API's own error code and
// message when the body has them.
func newStatusError(status int, body []byte) error {
	se := &StatusError{StatusCode: status}
	var er errorResponse
	if err := json.Unmarshal(body, &er); err == nil && len(er.Errors) > 0 {
		se.Code = er.Errors[0].Code
		se.Message = er.Errors[0].Message
	}
	return se
}

// wrapTransportError adds ErrTimeout to network errors caused by a deadline,
// whether it came from the context or from http.Client.Timeout.
func wrapTransportError(op string, err error) error {
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return fmt.Errorf("%w: %s: %w", ErrTimeout, op, err)
	}
	return fmt.Errorf("restcountries: %s: %w", op, err)
}
