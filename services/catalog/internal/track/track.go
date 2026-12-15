// Package track is the catalog domain. It knows nothing about DynamoDB or HTTP:
// storage and transport live in adapters that depend on this package, not the reverse.
package track

import (
	"context"
	"errors"
)

var ErrNotFound = errors.New("track not found")

type Track struct {
	ID         string
	Title      string
	ArtistID   string
	ArtistName string
	AlbumID    string
	AlbumTitle string
	DurationMs int
	Genre      string
	// AudioKey is the object key in the media bucket. The playback service
	// turns it into a signed URL; it is never exposed by the catalog API.
	AudioKey string
}

// Repository is the port the storage adapter implements.
type Repository interface {
	Get(ctx context.Context, id string) (Track, error)
}
