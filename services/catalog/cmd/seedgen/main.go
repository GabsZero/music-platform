// Command seedgen writes a synthetic catalog of N tracks to DynamoDB, for load tests
// that need a realistic cache hit rate (docs/adr/0005-performance-budget.md).
//
// Ids are trk_000001 … trk_NNNNNN (6 digits, so they never collide with the
// hand-written seed's trk_0001). The output is deterministic: the same N always
// writes the same items, so runs are comparable.
//
//	AWS_ENDPOINT_URL=http://localhost:4566 go run ./cmd/seedgen -tracks 50000
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"musicplatform/catalog/internal/storage/dynamo"
	"musicplatform/catalog/internal/track"
)

var genres = []string{"Electronic", "Rock", "Hip-Hop", "Jazz", "Folk", "Pop", "Classical", "Experimental"}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "seedgen:", err)
		os.Exit(1)
	}
}

func run() error {
	n := flag.Int("tracks", 50_000, "number of synthetic tracks to write")
	workers := flag.Int("workers", 8, "concurrent batch writers")
	table := flag.String("table", envOr("CATALOG_TABLE", "music-platform-local-catalog"), "DynamoDB table")
	flag.Parse()
	if *n < 1 || *n > 999_999 {
		return errors.New("-tracks must be between 1 and 999999 (ids have 6 digits)")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return fmt.Errorf("aws config: %w", err)
	}
	repo := dynamo.NewTrackRepository(dynamodb.NewFromConfig(cfg), *table)

	// Workers take chunks of 250 tracks (10 batch calls each) from a channel.
	const chunk = 250
	chunks := make(chan []track.Track)
	var written atomic.Int64
	var firstErr error
	var errOnce sync.Once
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var wg sync.WaitGroup
	for range *workers {
		wg.Go(func() {
			for tracks := range chunks {
				if err := repo.PutBatch(ctx, tracks); err != nil {
					errOnce.Do(func() { firstErr = err; cancel() })
					return
				}
				written.Add(int64(len(tracks)))
			}
		})
	}

	start := time.Now()
	go func() {
		defer close(chunks)
		for from := 1; from <= *n; from += chunk {
			tracks := make([]track.Track, 0, chunk)
			for i := from; i < from+chunk && i <= *n; i++ {
				tracks = append(tracks, syntheticTrack(i))
			}
			select {
			case chunks <- tracks:
			case <-ctx.Done():
				return
			}
		}
	}()
	wg.Wait()

	if firstErr != nil {
		return firstErr
	}
	if err := ctx.Err(); err != nil && written.Load() < int64(*n) {
		return err
	}
	fmt.Printf("seedgen: wrote %d tracks to %s in %s\n", written.Load(), *table, time.Since(start).Round(time.Millisecond))
	return nil
}

// syntheticTrack derives every field from i, so the catalog is the same on every run.
// 20 tracks per album and 5 albums per artist, roughly the shape of a real catalog.
func syntheticTrack(i int) track.Track {
	id := fmt.Sprintf("trk_%06d", i)
	album := (i-1)/20 + 1
	artist := (album-1)/5 + 1
	return track.Track{
		ID:         id,
		Title:      fmt.Sprintf("Synthetic Track %06d", i),
		ArtistID:   fmt.Sprintf("art_s%05d", artist),
		ArtistName: fmt.Sprintf("Synthetic Artist %05d", artist),
		AlbumID:    fmt.Sprintf("alb_s%05d", album),
		AlbumTitle: fmt.Sprintf("Synthetic Album %05d", album),
		DurationMs: 120_000 + (i*7919)%240_000, // 2–6 min, spread by a prime stride
		Genre:      genres[artist%len(genres)],
		AudioKey:   "audio/" + id + ".mp3",
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
