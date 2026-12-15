package cache

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"musicplatform/catalog/internal/track"
)

// Tests run inside synctest bubbles: time is virtual, so TTLs expire instantly
// with time.Sleep, and synctest.Wait shows when goroutines are all blocked.

type fakeRepo struct {
	mu     sync.Mutex
	calls  map[string]int
	tracks map[string]track.Track
	err    error
	// When non-nil, Get blocks until it is closed: a slow or stalled database.
	release chan struct{}
}

func newFakeRepo(ids ...string) *fakeRepo {
	f := &fakeRepo{calls: map[string]int{}, tracks: map[string]track.Track{}}
	for _, id := range ids {
		f.tracks[id] = track.Track{ID: id, Title: "Title " + id}
	}
	return f
}

func (f *fakeRepo) Get(_ context.Context, id string) (track.Track, error) {
	f.mu.Lock()
	f.calls[id]++
	release, err := f.release, f.err
	t, ok := f.tracks[id]
	f.mu.Unlock()

	if release != nil {
		<-release
	}
	if err != nil {
		return track.Track{}, err
	}
	if !ok {
		return track.Track{}, track.ErrNotFound
	}
	return t, nil
}

func (f *fakeRepo) callsFor(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[id]
}

func (f *fakeRepo) setErr(err error) {
	f.mu.Lock()
	f.err = err
	f.mu.Unlock()
}

var testOpts = Options{
	TTL:          time.Minute,
	NegativeTTL:  10 * time.Second,
	MaxEntries:   100,
	FetchTimeout: 2 * time.Second,
}

func mustGet(t *testing.T, c *TrackRepository, id string) track.Track {
	t.Helper()
	got, err := c.Get(t.Context(), id)
	if err != nil {
		t.Fatalf("Get(%q): %v", id, err)
	}
	return got
}

func TestHitServesFromMemory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		repo := newFakeRepo("trk_1")
		c := NewTrackRepository(repo, testOpts)

		for range 3 {
			if got := mustGet(t, c, "trk_1"); got.Title != "Title trk_1" {
				t.Fatalf("Title = %q", got.Title)
			}
		}
		if n := repo.callsFor("trk_1"); n != 1 {
			t.Errorf("storage calls = %d, want 1", n)
		}
	})
}

func TestEntryExpiresAfterTTL(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		repo := newFakeRepo("trk_1")
		c := NewTrackRepository(repo, testOpts)

		mustGet(t, c, "trk_1")
		time.Sleep(testOpts.TTL - time.Second)
		mustGet(t, c, "trk_1")
		if n := repo.callsFor("trk_1"); n != 1 {
			t.Fatalf("before TTL: storage calls = %d, want 1", n)
		}

		time.Sleep(2 * time.Second)
		mustGet(t, c, "trk_1")
		if n := repo.callsFor("trk_1"); n != 2 {
			t.Errorf("after TTL: storage calls = %d, want 2", n)
		}
	})
}

func TestNotFoundIsCachedForNegativeTTL(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		repo := newFakeRepo()
		c := NewTrackRepository(repo, testOpts)

		for range 3 {
			if _, err := c.Get(t.Context(), "nope"); !errors.Is(err, track.ErrNotFound) {
				t.Fatalf("err = %v, want ErrNotFound", err)
			}
		}
		if n := repo.callsFor("nope"); n != 1 {
			t.Fatalf("storage calls = %d, want 1", n)
		}

		time.Sleep(testOpts.NegativeTTL + time.Second)
		_, _ = c.Get(t.Context(), "nope")
		if n := repo.callsFor("nope"); n != 2 {
			t.Errorf("after negative TTL: storage calls = %d, want 2", n)
		}
	})
}

func TestNegativeCachingCanBeDisabled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		repo := newFakeRepo()
		opts := testOpts
		opts.NegativeTTL = 0
		c := NewTrackRepository(repo, opts)

		_, _ = c.Get(t.Context(), "nope")
		_, _ = c.Get(t.Context(), "nope")
		if n := repo.callsFor("nope"); n != 2 {
			t.Errorf("storage calls = %d, want 2", n)
		}
	})
}

func TestStorageErrorsAreNotCached(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		repo := newFakeRepo("trk_1")
		repo.setErr(errors.New("throttled"))
		c := NewTrackRepository(repo, testOpts)

		if _, err := c.Get(t.Context(), "trk_1"); err == nil || errors.Is(err, track.ErrNotFound) {
			t.Fatalf("err = %v, want the storage error", err)
		}

		repo.setErr(nil)
		mustGet(t, c, "trk_1")
		if n := repo.callsFor("trk_1"); n != 2 {
			t.Errorf("storage calls = %d, want 2 (error retried)", n)
		}
	})
}

func TestConcurrentMissesShareOneCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		repo := newFakeRepo("trk_1")
		repo.release = make(chan struct{})
		c := NewTrackRepository(repo, testOpts)

		const callers = 50
		var wg sync.WaitGroup
		errs := make(chan error, callers)
		for range callers {
			wg.Go(func() {
				if _, err := c.Get(t.Context(), "trk_1"); err != nil {
					errs <- err
				}
			})
		}

		synctest.Wait() // every caller is now waiting on the stalled storage call
		close(repo.release)
		wg.Wait()
		close(errs)

		for err := range errs {
			t.Errorf("Get: %v", err)
		}
		if n := repo.callsFor("trk_1"); n != 1 {
			t.Errorf("storage calls = %d, want 1", n)
		}
	})
}

func TestCallerCancellationDoesNotFailOthers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		repo := newFakeRepo("trk_1")
		repo.release = make(chan struct{})
		c := NewTrackRepository(repo, testOpts)

		// The first caller starts the storage call, then gives up.
		firstCtx, cancelFirst := context.WithCancel(t.Context())
		firstErr := make(chan error, 1)
		go func() {
			_, err := c.Get(firstCtx, "trk_1")
			firstErr <- err
		}()
		synctest.Wait()

		secondErr := make(chan error, 1)
		go func() {
			_, err := c.Get(t.Context(), "trk_1")
			secondErr <- err
		}()
		synctest.Wait()

		cancelFirst()
		if err := <-firstErr; !errors.Is(err, context.Canceled) {
			t.Errorf("first caller: err = %v, want context.Canceled", err)
		}

		close(repo.release)
		if err := <-secondErr; err != nil {
			t.Errorf("second caller: err = %v, want nil", err)
		}
		if n := repo.callsFor("trk_1"); n != 1 {
			t.Errorf("storage calls = %d, want 1", n)
		}
	})
}

func TestSizeIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		repo := newFakeRepo()
		opts := testOpts
		opts.MaxEntries = 20
		c := NewTrackRepository(repo, opts)

		for i := range 500 {
			_, _ = c.Get(t.Context(), fmt.Sprintf("random_%d", i))
			if n := c.size(); n > opts.MaxEntries {
				t.Fatalf("after %d ids: size = %d, want <= %d", i+1, n, opts.MaxEntries)
			}
		}
	})
}

func TestExpiredEntriesAreEvictedFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		repo := newFakeRepo("hot", "a", "b")
		opts := testOpts
		opts.MaxEntries = 2
		c := NewTrackRepository(repo, opts)

		mustGet(t, c, "a")
		time.Sleep(opts.TTL / 2)
		mustGet(t, c, "hot")
		time.Sleep(opts.TTL/2 + time.Second) // "a" expired, "hot" still live

		mustGet(t, c, "b") // cache full: must evict "a", not "hot"
		mustGet(t, c, "hot")
		if n := repo.callsFor("hot"); n != 1 {
			t.Errorf("hot storage calls = %d, want 1 (live entry evicted)", n)
		}
	})
}
