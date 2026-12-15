// Package dynamo is the DynamoDB adapter for the catalog's single-table design.
package dynamo

import (
	"context"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"musicplatform/catalog/internal/track"
)

type TrackRepository struct {
	client *dynamodb.Client
	table  string
}

func NewTrackRepository(client *dynamodb.Client, table string) *TrackRepository {
	return &TrackRepository{client: client, table: table}
}

// trackItem is the storage shape. Keeping it separate from track.Track means
// a change in key layout never leaks into the domain or the HTTP API.
type trackItem struct {
	PK         string `dynamodbav:"pk"`
	SK         string `dynamodbav:"sk"`
	ID         string `dynamodbav:"id"`
	Title      string `dynamodbav:"title"`
	ArtistID   string `dynamodbav:"artist_id"`
	ArtistName string `dynamodbav:"artist_name"`
	AlbumID    string `dynamodbav:"album_id"`
	AlbumTitle string `dynamodbav:"album_title"`
	DurationMs int    `dynamodbav:"duration_ms"`
	Genre      string `dynamodbav:"genre"`
	AudioKey   string `dynamodbav:"audio_key"`
}

const trackSK = "META"

func trackPK(id string) string { return "TRACK#" + id }

func trackKey(id string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{
		"pk": &types.AttributeValueMemberS{Value: trackPK(id)},
		"sk": &types.AttributeValueMemberS{Value: trackSK},
	}
}

func (r *TrackRepository) Get(ctx context.Context, id string) (track.Track, error) {
	out, err := r.client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(r.table),
		Key:       trackKey(id),
	})
	if err != nil {
		return track.Track{}, fmt.Errorf("dynamodb get track %q: %w", id, err)
	}
	if out.Item == nil {
		return track.Track{}, track.ErrNotFound
	}

	var item trackItem
	if err := attributevalue.UnmarshalMap(out.Item, &item); err != nil {
		return track.Track{}, fmt.Errorf("decode track %q: %w", id, err)
	}

	return track.Track{
		ID:         item.ID,
		Title:      item.Title,
		ArtistID:   item.ArtistID,
		ArtistName: item.ArtistName,
		AlbumID:    item.AlbumID,
		AlbumTitle: item.AlbumTitle,
		DurationMs: item.DurationMs,
		Genre:      item.Genre,
		AudioKey:   item.AudioKey,
	}, nil
}

// batchLimit is the most items DynamoDB accepts in one BatchWriteItem call.
const batchLimit = 25

// PutBatch writes tracks in batches of 25. Items that DynamoDB returns as
// unprocessed (throttling) are retried with a short backoff. It exists for
// seeding: the service itself only reads.
func (r *TrackRepository) PutBatch(ctx context.Context, tracks []track.Track) error {
	for start := 0; start < len(tracks); start += batchLimit {
		chunk := tracks[start:min(start+batchLimit, len(tracks))]
		requests := make([]types.WriteRequest, 0, len(chunk))
		for _, t := range chunk {
			item, err := attributevalue.MarshalMap(toItem(t))
			if err != nil {
				return fmt.Errorf("encode track %q: %w", t.ID, err)
			}
			requests = append(requests, types.WriteRequest{PutRequest: &types.PutRequest{Item: item}})
		}

		pending := map[string][]types.WriteRequest{r.table: requests}
		for attempt := 0; len(pending[r.table]) > 0; attempt++ {
			if attempt == 5 {
				return fmt.Errorf("dynamodb batch write: %d items still unprocessed", len(pending[r.table]))
			}
			if attempt > 0 {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(time.Duration(attempt*attempt) * 50 * time.Millisecond):
				}
			}
			out, err := r.client.BatchWriteItem(ctx, &dynamodb.BatchWriteItemInput{RequestItems: pending})
			if err != nil {
				return fmt.Errorf("dynamodb batch write: %w", err)
			}
			pending = out.UnprocessedItems
		}
	}
	return nil
}

func toItem(t track.Track) trackItem {
	return trackItem{
		PK:         trackPK(t.ID),
		SK:         trackSK,
		ID:         t.ID,
		Title:      t.Title,
		ArtistID:   t.ArtistID,
		ArtistName: t.ArtistName,
		AlbumID:    t.AlbumID,
		AlbumTitle: t.AlbumTitle,
		DurationMs: t.DurationMs,
		Genre:      t.Genre,
		AudioKey:   t.AudioKey,
	}
}
