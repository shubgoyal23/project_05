// Package httpapi exposes the country search over HTTP.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"country-search/internal/country"
)

// SearchPath is the route of the country search endpoint.
const SearchPath = "/api/countries/search"

// Searcher finds a country by name. *country.Service implements it.
type Searcher interface {
	Search(ctx context.Context, name string) (country.Country, error)
}

// ErrorResponse is the JSON body of every error response.
type ErrorResponse struct {
	Error string `json:"error"`
}

// NewRouter returns the application's HTTP handler: the API routes wrapped
// in panic recovery and request logging.
func NewRouter(svc Searcher, logger *slog.Logger) http.Handler {
	h := &handler{svc: svc, logger: logger}

	mux := http.NewServeMux()
	// A method in the pattern makes the mux answer other methods with
	// 405 Method Not Allowed and an Allow header. GET also matches HEAD.
	mux.HandleFunc("GET "+SearchPath, h.searchCountries)

	return logRequests(logger, recoverPanics(logger, mux))
}

type handler struct {
	svc    Searcher
	logger *slog.Logger
}

// searchCountries handles GET /api/countries/search?name={name}.
func (h *handler) searchCountries(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")

	c, err := h.svc.Search(r.Context(), name)
	if err != nil {
		h.writeError(w, r, err)
		return
	}

	writeJSON(w, http.StatusOK, c)
}

// writeError maps err onto an HTTP status and a client-safe message, and
// logs the failures that are the server's fault.
func (h *handler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	status, message := errorStatus(err)

	switch {
	case status >= http.StatusInternalServerError:
		h.logger.ErrorContext(r.Context(), "request failed", "status", status, "error", err)
	case errors.Is(err, context.Canceled):
		h.logger.InfoContext(r.Context(), "client went away before the response was ready", "error", err)
	}

	if status == http.StatusServiceUnavailable {
		// The provider allows 20 requests per 10 seconds.
		w.Header().Set("Retry-After", "10")
	}
	writeJSON(w, status, ErrorResponse{Error: message})
}

// statusClientClosedRequest is the non-standard status (popularised by
// nginx) for a request the client cancelled. The client never sees it, but
// it keeps those requests apart from real failures in the logs.
const statusClientClosedRequest = 499

// errorStatus returns the HTTP status and the message to send for err.
// Messages for server-side failures are fixed strings, so internal details
// such as upstream error bodies are logged but never sent to clients.
func errorStatus(err error) (int, string) {
	switch {
	case errors.Is(err, country.ErrInvalidName):
		return http.StatusBadRequest, err.Error()
	case errors.Is(err, country.ErrNotFound):
		return http.StatusNotFound, "no country matches the given name"
	case errors.Is(err, country.ErrUpstreamTimeout), errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout, "the country data provider did not respond in time"
	case errors.Is(err, country.ErrUpstreamRateLimited):
		return http.StatusServiceUnavailable, "the country data provider is busy; retry shortly"
	case errors.Is(err, country.ErrUpstreamUnavailable):
		return http.StatusBadGateway, "the country data provider is unavailable"
	case errors.Is(err, context.Canceled):
		return statusClientClosedRequest, "request cancelled"
	default:
		return http.StatusInternalServerError, "internal server error"
	}
}

// writeJSON writes v as a JSON response with the given status.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	// The status line has been sent, so an encoding error cannot be
	// reported to the client. The values written here are plain structs
	// that always encode, so the only realistic failure is a client that
	// disconnected.
	_ = json.NewEncoder(w).Encode(v)
}
