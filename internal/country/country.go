// Package country holds the country search business logic: it validates
// queries, serves answers from the cache when it can, and otherwise fetches
// them from the upstream provider and caches the result.
package country

import "errors"

// Country is the information returned to API clients. Its JSON form is the
// API's response body.
type Country struct {
	Name       string `json:"name"`
	Capital    string `json:"capital"`
	Currency   string `json:"currency"`
	Population int64  `json:"population"`
}

// Errors returned by Service.Search. Test for them with errors.Is; the
// returned error may wrap more detail.
var (
	// ErrInvalidName means the query failed validation. Its message is
	// safe to show to API clients.
	ErrInvalidName = errors.New("invalid country name")

	// ErrNotFound means no country matches the query.
	ErrNotFound = errors.New("country not found")

	// ErrUpstreamTimeout means the data provider did not answer in time.
	ErrUpstreamTimeout = errors.New("country data provider timed out")

	// ErrUpstreamRateLimited means the data provider is refusing requests
	// for now because too many were sent.
	ErrUpstreamRateLimited = errors.New("country data provider is rate limiting requests")

	// ErrUpstreamUnavailable means the data provider failed in some other
	// way: it was unreachable, rejected the API key, or sent a bad answer.
	ErrUpstreamUnavailable = errors.New("country data provider unavailable")
)
