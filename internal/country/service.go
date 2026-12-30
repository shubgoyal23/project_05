package country

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"country-search/internal/cache"
	"country-search/internal/restcountries"
)

const (
	// MaxNameLength is the longest query accepted, in characters. The
	// longest official country name is under 60 characters.
	MaxNameLength = 100

	// DefaultFetchTimeout bounds one upstream lookup.
	DefaultFetchTimeout = 5 * time.Second
)

// Fetcher looks countries up in the upstream provider.
// *restcountries.Client implements it.
type Fetcher interface {
	SearchByName(ctx context.Context, name string) ([]restcountries.Country, error)
}

// Service answers country searches, using a cache in front of a Fetcher.
// It is safe for concurrent use.
type Service struct {
	fetcher      Fetcher
	cache        cache.Cache
	logger       *slog.Logger
	fetchTimeout time.Duration
	inflight     inflight[Country]
}

// Option configures a Service.
type Option func(*Service)

// WithLogger sets the logger. By default the Service logs nothing.
func WithLogger(l *slog.Logger) Option {
	return func(s *Service) {
		if l != nil {
			s.logger = l
		}
	}
}

// WithFetchTimeout sets how long one upstream lookup may take. Values of
// zero or less keep DefaultFetchTimeout.
func WithFetchTimeout(d time.Duration) Option {
	return func(s *Service) {
		if d > 0 {
			s.fetchTimeout = d
		}
	}
}

// NewService returns a Service that looks countries up with f and keeps the
// answers in c.
func NewService(f Fetcher, c cache.Cache, opts ...Option) *Service {
	s := &Service{
		fetcher:      f,
		cache:        c,
		logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		fetchTimeout: DefaultFetchTimeout,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Search returns the country that best matches name.
//
// The answer comes from the cache when it is there. Otherwise it is fetched
// from the provider, stored in the cache, and returned. Concurrent searches
// for the same name share a single fetch. Only successful answers are
// cached, so a failure is retried on the next request.
//
// Errors wrap one of ErrInvalidName, ErrNotFound, ErrUpstreamTimeout,
// ErrUpstreamRateLimited or ErrUpstreamUnavailable, or are ctx.Err() when
// ctx ends first.
func (s *Service) Search(ctx context.Context, name string) (Country, error) {
	query, err := normalizeName(name)
	if err != nil {
		return Country{}, err
	}
	key := cacheKey(query)

	if c, ok := s.fromCache(key); ok {
		s.logger.DebugContext(ctx, "cache hit", "key", key)
		return c, nil
	}
	s.logger.DebugContext(ctx, "cache miss", "key", key)

	c, shared, err := s.inflight.do(ctx, key, func(fetchCtx context.Context) (Country, error) {
		return s.fetchAndStore(fetchCtx, query, key)
	})
	if shared {
		s.logger.DebugContext(ctx, "joined an in-flight lookup", "key", key)
	}
	return c, err
}

// fromCache returns the cached country for key, if there is one.
func (s *Service) fromCache(key string) (Country, bool) {
	v, ok := s.cache.Get(key)
	if !ok {
		return Country{}, false
	}
	c, ok := v.(Country)
	if !ok {
		// Only this service writes these keys, so this is a bug. Treat it
		// as a miss: the fetch that follows overwrites the bad entry.
		s.logger.Error("unexpected value type in cache", "key", key, "type", fmt.Sprintf("%T", v))
		return Country{}, false
	}
	return c, true
}

// fetchAndStore looks query up in the provider, picks the best match,
// caches it under key and returns it.
func (s *Service) fetchAndStore(ctx context.Context, query, key string) (Country, error) {
	// Check the cache again. A caller can miss the cache just before
	// another caller's fetch stores its result, then reach the in-flight
	// group just after that fetch finished. Results are cached before the
	// in-flight entry is removed, so this check sees them and saves a
	// second upstream call.
	if c, ok := s.fromCache(key); ok {
		return c, nil
	}

	ctx, cancel := context.WithTimeout(ctx, s.fetchTimeout)
	defer cancel()

	start := time.Now()
	results, err := s.fetcher.SearchByName(ctx, query)
	elapsed := time.Since(start)
	if err != nil {
		err = classifyFetchError(err)
		if errors.Is(err, ErrNotFound) {
			s.logger.InfoContext(ctx, "no country matches query", "query", query, "duration", elapsed)
		} else {
			s.logger.WarnContext(ctx, "upstream lookup failed", "query", query, "duration", elapsed, "error", err)
		}
		return Country{}, err
	}

	c := toCountry(bestMatch(query, results))
	s.cache.Set(key, c)
	s.logger.InfoContext(ctx, "fetched country from upstream",
		"query", query, "country", c.Name, "candidates", len(results), "duration", elapsed)
	return c, nil
}

// classifyFetchError maps provider errors onto this package's errors,
// keeping the original error in the chain for logging.
func classifyFetchError(err error) error {
	switch {
	case errors.Is(err, restcountries.ErrNotFound):
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	case errors.Is(err, restcountries.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%w: %w", ErrUpstreamTimeout, err)
	case errors.Is(err, restcountries.ErrRateLimited):
		return fmt.Errorf("%w: %w", ErrUpstreamRateLimited, err)
	default:
		return fmt.Errorf("%w: %w", ErrUpstreamUnavailable, err)
	}
}

// normalizeName trims name, collapses runs of whitespace to one space and
// validates the result.
func normalizeName(name string) (string, error) {
	if !utf8.ValidString(name) {
		return "", fmt.Errorf("%w: name must be valid UTF-8", ErrInvalidName)
	}

	query := strings.Join(strings.Fields(name), " ")
	if query == "" {
		return "", fmt.Errorf("%w: the name query parameter is required", ErrInvalidName)
	}
	if n := utf8.RuneCountInString(query); n > MaxNameLength {
		return "", fmt.Errorf("%w: name must be at most %d characters, got %d", ErrInvalidName, MaxNameLength, n)
	}
	for _, r := range query {
		if unicode.IsControl(r) {
			return "", fmt.Errorf("%w: name must not contain control characters", ErrInvalidName)
		}
	}
	return query, nil
}

// cacheKey returns the cache key for a normalised query. The provider
// matches without regard to case, so "India" and "INDIA" share an entry.
func cacheKey(query string) string {
	return strings.ToLower(query)
}

// Match ranks used by bestMatch; lower is better.
const (
	rankCommonName = iota
	rankOfficialName
	rankAlternateName
	rankCommonPrefix
	rankOther
)

// bestMatch picks the result that best fits query. The provider returns
// every country whose names contain the query, sorted alphabetically, so the
// first result is often not the one wanted: "india" also matches "British
// Indian Ocean Territory", which sorts first. Results are ranked, best first:
// exact common name, exact official name, exact alternate name, common name
// starting with the query, anything else. Ties go to the earliest result.
//
// results must not be empty.
func bestMatch(query string, results []restcountries.Country) restcountries.Country {
	best, bestRank := results[0], rankOf(query, results[0])
	for _, c := range results[1:] {
		if r := rankOf(query, c); r < bestRank {
			best, bestRank = c, r
		}
	}
	return best
}

func rankOf(query string, c restcountries.Country) int {
	switch {
	case strings.EqualFold(c.Names.Common, query):
		return rankCommonName
	case strings.EqualFold(c.Names.Official, query):
		return rankOfficialName
	}
	for _, alt := range c.Names.Alternates {
		if strings.EqualFold(alt, query) {
			return rankAlternateName
		}
	}
	if strings.HasPrefix(strings.ToLower(c.Names.Common), strings.ToLower(query)) {
		return rankCommonPrefix
	}
	return rankOther
}

// toCountry maps a provider record onto the API's response shape.
func toCountry(c restcountries.Country) Country {
	return Country{
		Name:       c.Names.Common,
		Capital:    primaryCapital(c.Capitals),
		Currency:   currencySymbol(c.Currencies),
		Population: c.Population,
	}
}

// primaryCapital returns the capital flagged as primary, else the first
// listed, else "" (some territories, such as Antarctica, have none).
func primaryCapital(capitals []restcountries.Capital) string {
	for _, c := range capitals {
		if c.Attributes.Primary && c.Name != "" {
			return c.Name
		}
	}
	for _, c := range capitals {
		if c.Name != "" {
			return c.Name
		}
	}
	return ""
}

// currencySymbol returns the symbol of the country's first currency, as in
// the API contract ("₹" for India). If no currency has a symbol it falls
// back to the first ISO code, and to "" when the country lists none.
func currencySymbol(currencies []restcountries.Currency) string {
	for _, c := range currencies {
		if c.Symbol != "" {
			return c.Symbol
		}
	}
	for _, c := range currencies {
		if c.Code != "" {
			return c.Code
		}
	}
	return ""
}
