package play

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

func validPlay() Play {
	return Play{
		UserID:    "usr_42",
		TrackID:   "trk_0001",
		PlayedMs:  31_000,
		StartedAt: now.Add(-time.Minute),
	}
}

var uuidV7 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestIDIsAStableUUIDv7(t *testing.T) {
	p := validPlay()
	id := p.ID()

	if !uuidV7.MatchString(id) {
		t.Fatalf("ID() = %q, not a UUIDv7", id)
	}
	if again := p.ID(); again != id {
		t.Fatalf("ID() changed between calls: %q then %q", id, again)
	}

	// The timestamp field is StartedAt, so ids sort by start time.
	wantPrefix := "01a27eb8" // 2026-12-16T11:59:00Z in unix ms, first 32 bits, hex
	if !strings.HasPrefix(id, wantPrefix) {
		t.Errorf("ID() = %q, want timestamp prefix %q", id, wantPrefix)
	}

	// Fields that do not identify a play do not change the id: a retry may report
	// a slightly different duration for the same play.
	longer := p
	longer.PlayedMs = 45_000
	longer.Completed = true
	if longer.ID() != id {
		t.Errorf("ID() depends on PlayedMs/Completed")
	}
}

func TestIDDiffersPerPlay(t *testing.T) {
	base := validPlay()
	otherUser, otherTrack, otherStart := base, base, base
	otherUser.UserID = "usr_43"
	otherTrack.TrackID = "trk_0002"
	otherStart.StartedAt = base.StartedAt.Add(time.Millisecond)

	seen := map[string]string{base.ID(): "base"}
	for name, p := range map[string]Play{"user": otherUser, "track": otherTrack, "start": otherStart} {
		if prev, dup := seen[p.ID()]; dup {
			t.Errorf("changing %s gives the same id as %s", name, prev)
		}
		seen[p.ID()] = name
	}
}

func TestCounted(t *testing.T) {
	tests := []struct {
		playedMs  int64
		completed bool
		want      bool
	}{
		{29_999, false, false},
		{30_000, false, true},
		{12_000, true, true}, // a short track played to the end
	}
	for _, tc := range tests {
		p := Play{PlayedMs: tc.playedMs, Completed: tc.completed}
		if got := p.Counted(); got != tc.want {
			t.Errorf("Counted(playedMs=%d, completed=%v) = %v, want %v", tc.playedMs, tc.completed, got, tc.want)
		}
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Play)
		wantErr string
	}{
		{"valid", func(*Play) {}, ""},
		{"no user", func(p *Play) { p.UserID = "" }, "userId"},
		{"no track", func(p *Play) { p.TrackID = "" }, "trackId"},
		{"track id too long", func(p *Play) { p.TrackID = strings.Repeat("x", 65) }, "trackId"},
		{"playlist id too long", func(p *Play) { p.PlaylistID = strings.Repeat("x", 65) }, "playlistId"},
		{"negative duration", func(p *Play) { p.PlayedMs = -1 }, "playedMs"},
		{"older than a week", func(p *Play) { p.StartedAt = now.Add(-8 * 24 * time.Hour) }, "startedAt"},
		{"ends in the future", func(p *Play) { p.StartedAt = now; p.PlayedMs = 10 * 60 * 1000 }, "future"},
		{"small clock skew", func(p *Play) { p.StartedAt = now.Add(time.Minute) }, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := validPlay()
			tc.mutate(&p)
			err := p.Validate(now)
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("Validate() = %v, want nil", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("Validate() = %v, want error mentioning %q", err, tc.wantErr)
			}
		})
	}
}

type fakePublisher struct {
	got [][]Play
	err error
}

func (f *fakePublisher) Publish(_ context.Context, plays []Play) error {
	f.got = append(f.got, plays)
	return f.err
}

func TestRecordPublishesOnlyCountedPlays(t *testing.T) {
	pub := &fakePublisher{}
	svc := NewService(pub, func() time.Time { return now })

	short := validPlay()
	short.PlayedMs = 5_000
	res, err := svc.Record(context.Background(), []Play{validPlay(), short})
	if err != nil {
		t.Fatal(err)
	}
	if res != (Result{Published: 1, Ignored: 1}) {
		t.Errorf("Record() = %+v, want 1 published, 1 ignored", res)
	}
	if len(pub.got) != 1 || len(pub.got[0]) != 1 || pub.got[0][0].PlayedMs != 31_000 {
		t.Errorf("published %+v, want only the 31s play", pub.got)
	}
}

func TestRecordSkipsPublishWhenNothingCounts(t *testing.T) {
	pub := &fakePublisher{}
	short := validPlay()
	short.PlayedMs = 5_000

	res, err := NewService(pub, func() time.Time { return now }).Record(context.Background(), []Play{short})
	if err != nil || res.Ignored != 1 || len(pub.got) != 0 {
		t.Errorf("Record() = %+v, %v; published %d batches, want nothing published", res, err, len(pub.got))
	}
}

func TestRecordRejectsWholeBatchOnInvalidPlay(t *testing.T) {
	pub := &fakePublisher{}
	bad := validPlay()
	bad.TrackID = ""

	_, err := NewService(pub, func() time.Time { return now }).Record(context.Background(), []Play{validPlay(), bad})

	var verr *ValidationError
	if !errors.As(err, &verr) || verr.Index != 1 {
		t.Fatalf("Record() error = %v, want ValidationError at index 1", err)
	}
	if len(pub.got) != 0 {
		t.Errorf("published %d batches, want none", len(pub.got))
	}
}

func TestRecordReturnsPublishError(t *testing.T) {
	pub := &fakePublisher{err: errors.New("eventbridge down")}
	_, err := NewService(pub, func() time.Time { return now }).Record(context.Background(), []Play{validPlay()})
	if err == nil {
		t.Fatal("Record() = nil, want the publish error")
	}
}
