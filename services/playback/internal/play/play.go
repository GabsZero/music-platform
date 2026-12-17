// Package play is the playback domain: what a play report is, when it counts, and
// what identifies it. It knows nothing about HTTP or EventBridge.
package play

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"time"
)

const (
	// MinCountedMs is how long a track must play to count, unless it played to the end
	// (contracts/events/track-played.v1.schema.json).
	MinCountedMs = 30_000

	maxIDLen    = 64
	maxPlayedMs = 24 * 60 * 60 * 1000
	// Browsers queue reports while offline, so old plays are accepted for a while.
	maxAge = 7 * 24 * time.Hour
	// Allowed clock skew between the browser and the server.
	maxSkew = 5 * time.Minute
)

// Play is one report from a listener's player.
type Play struct {
	UserID     string
	TrackID    string
	PlaylistID string // empty when the track was not played from a playlist
	PlayedMs   int64
	StartedAt  time.Time
	// Completed is true when the track played to its end, which counts even
	// when it is shorter than MinCountedMs.
	Completed bool
}

// Counted reports whether the play is long enough to become a TrackPlayed event.
func (p Play) Counted() bool {
	return p.Completed || p.PlayedMs >= MinCountedMs
}

// EndedAt is when the play was reported as finished: the event's occurredAt.
func (p Play) EndedAt() time.Time {
	return p.StartedAt.Add(time.Duration(p.PlayedMs) * time.Millisecond)
}

// ID is the play's event id: a UUIDv7 whose timestamp is StartedAt and whose
// remaining bits are a hash of (user, track, start).
//
// It is derived, not random, so the same play reported twice (a browser retrying a
// batch after a timeout, or the service retrying a partial publish) gets the same id,
// and the activity service drops the duplicate. A listener cannot start the same track
// twice in the same millisecond, so (user, track, start) identifies a play. Being v7,
// ids still sort by start time.
func (p Play) ID() string {
	h := sha256.Sum256(fmt.Appendf(nil, "%s\x00%s\x00%d", p.UserID, p.TrackID, p.StartedAt.UnixMilli()))

	var u [16]byte
	var ms [8]byte
	binary.BigEndian.PutUint64(ms[:], uint64(p.StartedAt.UnixMilli()))
	copy(u[0:6], ms[2:8])   // 48-bit unix_ts_ms
	copy(u[6:16], h[0:10])  // rand_a and rand_b, from the hash
	u[6] = 0x70 | u[6]&0x0f // version 7
	u[8] = 0x80 | u[8]&0x3f // RFC 9562 variant

	var b [36]byte
	hex.Encode(b[0:8], u[0:4])
	b[8] = '-'
	hex.Encode(b[9:13], u[4:6])
	b[13] = '-'
	hex.Encode(b[14:18], u[6:8])
	b[18] = '-'
	hex.Encode(b[19:23], u[8:10])
	b[23] = '-'
	hex.Encode(b[24:36], u[10:16])
	return string(b[:])
}

// Validate checks a report against what a real player can send, relative to now.
func (p Play) Validate(now time.Time) error {
	switch {
	case p.UserID == "" || len(p.UserID) > maxIDLen:
		return fmt.Errorf("userId: want 1 to %d characters", maxIDLen)
	case p.TrackID == "" || len(p.TrackID) > maxIDLen:
		return fmt.Errorf("trackId: want 1 to %d characters", maxIDLen)
	case len(p.PlaylistID) > maxIDLen:
		return fmt.Errorf("playlistId: want at most %d characters", maxIDLen)
	case p.PlayedMs < 0 || p.PlayedMs > maxPlayedMs:
		return fmt.Errorf("playedMs: want 0 to %d", maxPlayedMs)
	case p.StartedAt.Before(now.Add(-maxAge)):
		return fmt.Errorf("startedAt: older than %s", maxAge)
	case p.EndedAt().After(now.Add(maxSkew)):
		return fmt.Errorf("startedAt + playedMs: in the future")
	}
	return nil
}

// ValidationError says which report in a batch was rejected and why.
type ValidationError struct {
	Index int
	Err   error
}

func (e *ValidationError) Error() string { return fmt.Sprintf("plays[%d].%v", e.Index, e.Err) }
func (e *ValidationError) Unwrap() error { return e.Err }

// Publisher is the port the event adapter implements. Publish either delivers every
// play or returns an error; the caller may then retry all of them, because event ids
// are stable and consumers drop duplicates.
type Publisher interface {
	Publish(ctx context.Context, plays []Play) error
}

// Result counts what happened to a batch.
type Result struct {
	Published int
	Ignored   int // too short to count
}

type Service struct {
	pub Publisher
	now func() time.Time
}

func NewService(pub Publisher, now func() time.Time) *Service {
	return &Service{pub: pub, now: now}
}

// Record validates a batch and publishes the plays that count. One invalid report
// rejects the whole batch with a *ValidationError, before anything is published.
func (s *Service) Record(ctx context.Context, plays []Play) (Result, error) {
	now := s.now()
	counted := make([]Play, 0, len(plays))
	for i, p := range plays {
		if err := p.Validate(now); err != nil {
			return Result{}, &ValidationError{Index: i, Err: err}
		}
		if p.Counted() {
			counted = append(counted, p)
		}
	}

	res := Result{Ignored: len(plays) - len(counted)}
	if len(counted) == 0 {
		return res, nil
	}
	if err := s.pub.Publish(ctx, counted); err != nil {
		return res, err
	}
	res.Published = len(counted)
	return res, nil
}
