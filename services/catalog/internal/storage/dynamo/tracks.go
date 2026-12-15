// Package dynamo is the DynamoDB adapter for the catalog's single-table design.
package dynamo

import (
	"context"
	"fmt"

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

func trackKey(id string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{
		"pk": &types.AttributeValueMemberS{Value: "TRACK#" + id},
		"sk": &types.AttributeValueMemberS{Value: "META"},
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
