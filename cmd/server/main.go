// Command server runs the country search API.
//
// It serves GET /api/countries/search?name={name}, answering from an
// in-memory cache and falling back to the REST Countries API. It is
// configured through environment variables (see internal/config) and shuts
// down gracefully on SIGINT or SIGTERM.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"country-search/internal/cache"
	"country-search/internal/config"
	"country-search/internal/country"
	"country-search/internal/httpapi"
	"country-search/internal/restcountries"
)

// demoAPIKey is the public REST Countries demo key. It returns sample data
// only, so the service rejects its answers.
const demoAPIKey = "rc_live_demo"

// dotEnvFile is read at startup, from the working directory, if it exists.
const dotEnvFile = ".env"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Fill in settings from .env so `go run ./cmd/server` works without
	// exporting anything. Variables already in the environment win.
	if _, err := config.LoadDotEnv(dotEnvFile); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}

	if err := run(ctx, os.Getenv, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// run starts the server and blocks until ctx is cancelled, then shuts down
// gracefully: it stops accepting connections and waits up to the shutdown
// timeout for in-flight requests to finish. Logs go to logOut as JSON.
func run(ctx context.Context, getenv func(string) string, logOut io.Writer) error {
	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}

	logger := slog.New(slog.NewJSONHandler(logOut, &slog.HandlerOptions{Level: cfg.LogLevel}))
	if cfg.APIKey == demoAPIKey {
		logger.Warn("the demo API key returns sample data only; every search will fail with 502 until a real key is set",
			"env", config.EnvAPIKey)
	}

	client, err := restcountries.New(cfg.BaseURL, cfg.APIKey)
	if err != nil {
		return err
	}

	store := cache.NewMemory(cfg.CacheTTL)
	janitorCtx, stopJanitor := context.WithCancel(context.Background())
	defer stopJanitor()
	go store.RunJanitor(janitorCtx, cfg.CacheTTL)

	svc := country.NewService(client, store,
		country.WithLogger(logger),
		country.WithFetchTimeout(cfg.UpstreamTimeout),
	)

	srv := &http.Server{
		Addr:              cfg.Addr(),
		Handler:           httpapi.NewRouter(svc, logger),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		// Leave room for the slowest upstream call plus writing the reply.
		WriteTimeout: cfg.UpstreamTimeout + 5*time.Second,
		IdleTimeout:  60 * time.Second,
		ErrorLog:     slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
		BaseContext:  func(net.Listener) context.Context { return context.WithoutCancel(ctx) },
	}

	serveErr := make(chan error, 1)
	go func() {
		logger.Info("server listening", "addr", srv.Addr, "upstream", cfg.BaseURL, "cache_ttl", cfg.CacheTTL)
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
		close(serveErr)
	}()

	select {
	case err := <-serveErr:
		return fmt.Errorf("server failed: %w", err)
	case <-ctx.Done():
	}

	logger.Info("shutdown signal received; draining in-flight requests", "timeout", cfg.ShutdownTimeout)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	logger.Info("server stopped")
	return nil
}
