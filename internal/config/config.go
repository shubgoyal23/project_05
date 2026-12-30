// Package config loads the server's settings from environment variables.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"country-search/internal/restcountries"
)

// Environment variable names.
const (
	EnvPort            = "PORT"
	EnvAPIKey          = "RESTCOUNTRIES_API_KEY"
	EnvBaseURL         = "RESTCOUNTRIES_BASE_URL"
	EnvUpstreamTimeout = "UPSTREAM_TIMEOUT"
	EnvCacheTTL        = "CACHE_TTL"
	EnvShutdownTimeout = "SHUTDOWN_TIMEOUT"
	EnvLogLevel        = "LOG_LEVEL"
)

// Defaults for optional settings.
const (
	DefaultPort            = 8000
	DefaultUpstreamTimeout = 5 * time.Second
	DefaultCacheTTL        = time.Hour
	DefaultShutdownTimeout = 10 * time.Second
)

// Config holds every setting the server needs.
type Config struct {
	// Port is the TCP port the HTTP server listens on.
	Port int
	// APIKey authenticates requests to the REST Countries API. Required.
	APIKey string
	// BaseURL is the root of the REST Countries v5 API.
	BaseURL string
	// UpstreamTimeout bounds one call to the REST Countries API.
	UpstreamTimeout time.Duration
	// CacheTTL is how long a country stays cached. 0 keeps entries forever.
	CacheTTL time.Duration
	// ShutdownTimeout is how long in-flight requests get to finish after
	// a shutdown signal.
	ShutdownTimeout time.Duration
	// LogLevel is the minimum level logged.
	LogLevel slog.Level
}

// Addr returns the listen address for the HTTP server.
func (c Config) Addr() string { return ":" + strconv.Itoa(c.Port) }

// Load reads the configuration through getenv (normally os.Getenv), applies
// defaults and validates the result. It reports every problem at once.
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{
		Port:            DefaultPort,
		APIKey:          strings.TrimSpace(getenv(EnvAPIKey)),
		BaseURL:         restcountries.DefaultBaseURL,
		UpstreamTimeout: DefaultUpstreamTimeout,
		CacheTTL:        DefaultCacheTTL,
		ShutdownTimeout: DefaultShutdownTimeout,
		LogLevel:        slog.LevelInfo,
	}

	var errs []error

	if cfg.APIKey == "" {
		errs = append(errs, fmt.Errorf("%s is required: get a free key at https://restcountries.com", EnvAPIKey))
	}

	if v := strings.TrimSpace(getenv(EnvBaseURL)); v != "" {
		cfg.BaseURL = v
	}

	if v := strings.TrimSpace(getenv(EnvPort)); v != "" {
		port, err := strconv.Atoi(v)
		if err != nil || port < 1 || port > 65535 {
			errs = append(errs, fmt.Errorf("%s must be a port number between 1 and 65535, got %q", EnvPort, v))
		} else {
			cfg.Port = port
		}
	}

	errs = append(errs,
		parseDuration(getenv, EnvUpstreamTimeout, &cfg.UpstreamTimeout, false),
		parseDuration(getenv, EnvCacheTTL, &cfg.CacheTTL, true),
		parseDuration(getenv, EnvShutdownTimeout, &cfg.ShutdownTimeout, false),
	)

	if v := strings.TrimSpace(getenv(EnvLogLevel)); v != "" {
		if err := cfg.LogLevel.UnmarshalText([]byte(v)); err != nil {
			errs = append(errs, fmt.Errorf("%s must be one of debug, info, warn, error; got %q", EnvLogLevel, v))
		}
	}

	if err := errors.Join(errs...); err != nil {
		return Config{}, fmt.Errorf("invalid configuration:\n%w", err)
	}
	return cfg, nil
}

// parseDuration reads a Go duration such as "5s" or "1h30m" from env
// variable name into dst, leaving dst unchanged when the variable is unset.
// Zero is accepted only when allowZero is true; negatives never are.
func parseDuration(getenv func(string) string, name string, dst *time.Duration, allowZero bool) error {
	v := strings.TrimSpace(getenv(name))
	if v == "" {
		return nil
	}
	d, err := time.ParseDuration(v)
	switch {
	case err != nil:
		return fmt.Errorf("%s must be a duration such as 5s or 1h, got %q", name, v)
	case d < 0, d == 0 && !allowZero:
		return fmt.Errorf("%s must be greater than zero, got %q", name, v)
	}
	*dst = d
	return nil
}
