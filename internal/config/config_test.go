package config

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"country-search/internal/restcountries"
)

// env returns a getenv function backed by a map.
func env(vars map[string]string) func(string) string {
	return func(key string) string { return vars[key] }
}

func TestLoad_Defaults(t *testing.T) {
	cfg, err := Load(env(map[string]string{EnvAPIKey: "key"}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	want := Config{
		Port:            DefaultPort,
		APIKey:          "key",
		BaseURL:         restcountries.DefaultBaseURL,
		UpstreamTimeout: DefaultUpstreamTimeout,
		CacheTTL:        DefaultCacheTTL,
		ShutdownTimeout: DefaultShutdownTimeout,
		LogLevel:        slog.LevelInfo,
	}
	if cfg != want {
		t.Fatalf("Load() = %+v, want %+v", cfg, want)
	}
	if cfg.Addr() != ":8000" {
		t.Errorf("Addr() = %q, want :8000", cfg.Addr())
	}
}

func TestLoad_Overrides(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		EnvAPIKey:          "  key  ",
		EnvPort:            "9090",
		EnvBaseURL:         "http://localhost:1234/v5",
		EnvUpstreamTimeout: "2s",
		EnvCacheTTL:        "0",
		EnvShutdownTimeout: "30s",
		EnvLogLevel:        "DEBUG",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	want := Config{
		Port:            9090,
		APIKey:          "key",
		BaseURL:         "http://localhost:1234/v5",
		UpstreamTimeout: 2 * time.Second,
		CacheTTL:        0,
		ShutdownTimeout: 30 * time.Second,
		LogLevel:        slog.LevelDebug,
	}
	if cfg != want {
		t.Fatalf("Load() = %+v, want %+v", cfg, want)
	}
}

func TestLoad_Invalid(t *testing.T) {
	tests := []struct {
		name    string
		vars    map[string]string
		wantErr string
	}{
		{"missing API key", map[string]string{}, EnvAPIKey},
		{"blank API key", map[string]string{EnvAPIKey: "   "}, EnvAPIKey},
		{"port not a number", map[string]string{EnvAPIKey: "k", EnvPort: "http"}, EnvPort},
		{"port out of range", map[string]string{EnvAPIKey: "k", EnvPort: "70000"}, EnvPort},
		{"port zero", map[string]string{EnvAPIKey: "k", EnvPort: "0"}, EnvPort},
		{"bad duration", map[string]string{EnvAPIKey: "k", EnvUpstreamTimeout: "five"}, EnvUpstreamTimeout},
		{"zero timeout", map[string]string{EnvAPIKey: "k", EnvUpstreamTimeout: "0s"}, EnvUpstreamTimeout},
		{"negative TTL", map[string]string{EnvAPIKey: "k", EnvCacheTTL: "-1m"}, EnvCacheTTL},
		{"zero shutdown timeout", map[string]string{EnvAPIKey: "k", EnvShutdownTimeout: "0"}, EnvShutdownTimeout},
		{"bad log level", map[string]string{EnvAPIKey: "k", EnvLogLevel: "loud"}, EnvLogLevel},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(env(tt.vars))
			if err == nil {
				t.Fatal("Load succeeded, want an error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error %q does not mention %s", err, tt.wantErr)
			}
		})
	}
}

func TestLoad_ReportsAllProblems(t *testing.T) {
	_, err := Load(env(map[string]string{EnvPort: "x", EnvCacheTTL: "y"}))
	if err == nil {
		t.Fatal("Load succeeded, want an error")
	}
	for _, name := range []string{EnvAPIKey, EnvPort, EnvCacheTTL} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error does not mention %s: %v", name, err)
		}
	}
}
