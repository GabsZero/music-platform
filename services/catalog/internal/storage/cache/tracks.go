// Package cache is a read-through, in-process cache in front of a track.Repository.
//
// Catalog data is read far more often than it changes, so a short TTL removes most
// storage calls without serving noticeably stale data (docs/adr/0005-performance-budget.md).
// It wraps the repository port, so neither the domain nor the HTTP adapter knows it exists.
package cache

import (
	"context"
	"errors"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/sync/singleflight"

	"musicplatform/catalog/internal/track"
)

type Options struct {
	// TTL is how long a found track is served from memory.
	TTL time.Duration
	// NegativeTTL is how long a "not found" is remembered, so unknown ids do not
	// reach the database on every request. Zero disables negative caching.
	NegativeTTL time.Duration
	// MaxEntries bounds memory. Random ids (scanners, typos) would otherwise grow
	// the negative cache without limit.
	MaxEntries int
	// FetchTimeout bounds a storage call. The call is shared by every caller waiting
	// on the same id, so it cannot use any single caller's deadline.
	FetchTimeout time.Duration
}

type entry struct {
	track    track.Track
	notFound bool
	expires  time.Time
}

type TrackRepository struct {
	next track.Repository
	opts Options

	mu      sync.RWMutex
	entries map[string]entry

	// Concurrent misses for the same id share one storage call. Without it, a
	// storage stall lets every waiting request pile onto the database at once.
	group singleflight.Group

	lookups metric.Int64Counter
}

func NewTrackRepository(next track.Repository, opts Options) *TrackRepository {
	lookups, err := otel.Meter("musicplatform/catalog/cache").Int64Counter(
		"catalog.cache.lookups",
		metric.WithDescription("Track cache lookups, by result (hit or miss)"),
	)
	if err != nil {
		lookups = noop.Int64Counter{}
	}
	return &TrackRepository{
		next:    next,
		opts:    opts,
		entries: make(map[string]entry),
		lookups: lookups,
	}
}

func (c *TrackRepository) Get(ctx context.Context, id string) (track.Track, error) {
	if e, ok := c.lookup(id); ok {
		c.record(ctx, true)
		if e.notFound {
			return track.Track{}, track.ErrNotFound
		}
		return e.track, nil
	}
	c.record(ctx, false)

	ch := c.group.DoChan(id, func() (any, error) {
		// Detached from the caller: if the first caller gives up, the others
		// still waiting on this id must not see its cancellation.
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.opts.FetchTimeout)
		defer cancel()

		t, err := c.next.Get(fetchCtx, id)
		switch {
		case err == nil:
			c.store(id, entry{track: t, expires: time.Now().Add(c.opts.TTL)})
		case errors.Is(err, track.ErrNotFound) && c.opts.NegativeTTL > 0:
			c.store(id, entry{notFound: true, expires: time.Now().Add(c.opts.NegativeTTL)})
		}
		// Other errors are not cached: the next request retries.
		return t, err
	})

	select {
	case res := <-ch:
		t, _ := res.Val.(track.Track)
		return t, res.Err
	case <-ctx.Done():
		return track.Track{}, ctx.Err()
	}
}

func (c *TrackRepository) lookup(id string) (entry, bool) {
	c.mu.RLock()
	e, ok := c.entries[id]
	c.mu.RUnlock()
	if !ok || time.Now().After(e.expires) {
		return entry{}, false
	}
	return e, true
}

func (c *TrackRepository) store(id string, e entry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[id]; !exists && len(c.entries) >= c.opts.MaxEntries {
		c.evictLocked()
	}
	c.entries[id] = e
}

// evictLocked makes room when the cache is full: expired entries go first, then,
// if every entry is still live, about a tenth of them at random (Go map order is
// random). Dropping a batch keeps the full sweep from running on every insert.
func (c *TrackRepository) evictLocked() {
	now := time.Now()
	for k, e := range c.entries {
		if now.After(e.expires) {
			delete(c.entries, k)
		}
	}
	if len(c.entries) < c.opts.MaxEntries {
		return
	}
	drop := max(1, c.opts.MaxEntries/10)
	for k := range c.entries {
		delete(c.entries, k)
		if drop--; drop == 0 {
			return
		}
	}
}

// record tags the request span, so a slow trace in Tempo shows whether it hit the
// cache, and counts the lookup, so Grafana can show the hit rate.
func (c *TrackRepository) record(ctx context.Context, hit bool) {
	trace.SpanFromContext(ctx).SetAttributes(attribute.Bool("catalog.cache.hit", hit))
	result := "miss"
	if hit {
		result = "hit"
	}
	c.lookups.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
}

func (c *TrackRepository) size() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.entries)
}
