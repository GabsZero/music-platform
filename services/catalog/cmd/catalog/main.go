package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"go.opentelemetry.io/contrib/instrumentation/github.com/aws/aws-sdk-go-v2/otelaws"

	"musicplatform/catalog/internal/httpapi"
	"musicplatform/catalog/internal/storage/cache"
	"musicplatform/catalog/internal/storage/dynamo"
	"musicplatform/catalog/internal/telemetry"
	"musicplatform/catalog/internal/track"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "catalog:", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log, shutdownTelemetry, err := telemetry.Setup(ctx, "catalog")
	if err != nil {
		return fmt.Errorf("telemetry: %w", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shutdownTelemetry(ctx)
	}()

	table := os.Getenv("CATALOG_TABLE")
	if table == "" {
		return errors.New("CATALOG_TABLE is required")
	}

	// AWS_ENDPOINT_URL points the SDK at LocalStack; unset, it talks to real AWS.
	awsCfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return fmt.Errorf("aws config: %w", err)
	}
	otelaws.AppendMiddlewares(&awsCfg.APIOptions) // DynamoDB calls show up as child spans

	var repo track.Repository = dynamo.NewTrackRepository(dynamodb.NewFromConfig(awsCfg), table)

	// The default TTL matches the max-age the API sends, so the service never holds
	// a track longer than clients are told to. CATALOG_CACHE_TTL=0 turns it off,
	// to compare stress runs with and without it (ADR 0005).
	cacheOpts, err := cacheOptions()
	if err != nil {
		return err
	}
	if cacheOpts.TTL > 0 {
		repo = cache.NewTrackRepository(repo, cacheOpts)
	}

	srv := &http.Server{
		Addr:              ":" + envOr("PORT", "8080"),
		Handler:           httpapi.NewRouter(repo, log),
		ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("catalog listening", "addr", srv.Addr, "table", table, "cache_ttl", cacheOpts.TTL.String(), "cache_max_entries", cacheOpts.MaxEntries)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		log.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
	return nil
}

func cacheOptions() (cache.Options, error) {
	ttl, err := durationEnv("CATALOG_CACHE_TTL", 60*time.Second)
	if err != nil {
		return cache.Options{}, err
	}
	negativeTTL, err := durationEnv("CATALOG_CACHE_NEGATIVE_TTL", 10*time.Second)
	if err != nil {
		return cache.Options{}, err
	}
	maxEntries, err := intEnv("CATALOG_CACHE_MAX_ENTRIES", 10_000)
	if err != nil {
		return cache.Options{}, err
	}
	return cache.Options{
		TTL:          ttl,
		NegativeTTL:  negativeTTL,
		MaxEntries:   maxEntries,
		FetchTimeout: 2 * time.Second,
	}, nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func durationEnv(key string, fallback time.Duration) (time.Duration, error) {
	v := os.Getenv(key)
	if v == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("%s: want a non-negative duration like 30s, got %q", key, v)
	}
	return d, nil
}

func intEnv(key string, fallback int) (int, error) {
	v := os.Getenv(key)
	if v == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s: want a positive integer, got %q", key, v)
	}
	return n, nil
}
