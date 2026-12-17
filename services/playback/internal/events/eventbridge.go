// Package events publishes domain events to EventBridge. Every event uses the envelope
// in contracts/events/envelope.schema.json, sent as the EventBridge `detail`.
package events

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge/types"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"musicplatform/playback/internal/play"
)

const (
	source = "music.playback"
	// PutEvents accepts at most 10 entries per call.
	maxEntriesPerCall = 10
)

// API is the part of the EventBridge client the publisher uses.
type API interface {
	PutEvents(ctx context.Context, in *eventbridge.PutEventsInput, opts ...func(*eventbridge.Options)) (*eventbridge.PutEventsOutput, error)
}

type Publisher struct {
	api    API
	bus    string
	tracer trace.Tracer
}

func NewPublisher(api API, bus string) *Publisher {
	return &Publisher{api: api, bus: bus, tracer: otel.Tracer("musicplatform/playback/events")}
}

type envelope struct {
	EventID     string          `json:"eventId"`
	Type        string          `json:"type"`
	Version     int             `json:"version"`
	Source      string          `json:"source"`
	OccurredAt  string          `json:"occurredAt"`
	Traceparent string          `json:"traceparent,omitempty"`
	Data        trackPlayedData `json:"data"`
}

type trackPlayedData struct {
	UserID     string  `json:"userId"`
	TrackID    string  `json:"trackId"`
	PlaylistID *string `json:"playlistId"`
	PlayedMs   int64   `json:"playedMs"`
	StartedAt  string  `json:"startedAt"`
}

// Publish sends one TrackPlayed per play, in calls of up to 10 entries. It returns an
// error if any entry was not accepted. The caller may retry the whole batch: the event
// ids are derived from the plays, so the consumer drops what was already delivered.
func (p *Publisher) Publish(ctx context.Context, plays []play.Play) error {
	// A producer span per batch. Its context goes into every envelope as traceparent,
	// so the consumer's trace continues from here across EventBridge and SQS.
	ctx, span := p.tracer.Start(ctx, "TrackPlayed publish",
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(
			attribute.String("messaging.system", "aws_eventbridge"),
			attribute.String("messaging.destination.name", p.bus),
			attribute.Int("messaging.batch.message_count", len(plays)),
		))
	defer span.End()

	err := p.publish(ctx, plays, traceparent(ctx))
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	return err
}

func (p *Publisher) publish(ctx context.Context, plays []play.Play, tp string) error {
	failed := 0
	var firstFailure string

	for start := 0; start < len(plays); start += maxEntriesPerCall {
		chunk := plays[start:min(start+maxEntriesPerCall, len(plays))]
		entries := make([]types.PutEventsRequestEntry, len(chunk))
		for i, pl := range chunk {
			detail, err := json.Marshal(trackPlayed(pl, tp))
			if err != nil {
				return fmt.Errorf("marshal TrackPlayed: %w", err)
			}
			entries[i] = types.PutEventsRequestEntry{
				EventBusName: aws.String(p.bus),
				Source:       aws.String(source),
				DetailType:   aws.String("TrackPlayed"),
				Detail:       aws.String(string(detail)),
				Time:         aws.Time(pl.EndedAt()),
			}
		}

		out, err := p.api.PutEvents(ctx, &eventbridge.PutEventsInput{Entries: entries})
		if err != nil {
			return fmt.Errorf("put events: %w", err)
		}
		// PutEvents succeeds as a call even when some entries are rejected (throttling,
		// internal errors). Those come back per entry, in request order.
		if out.FailedEntryCount > 0 {
			failed += int(out.FailedEntryCount)
			for _, e := range out.Entries {
				if e.ErrorCode != nil && firstFailure == "" {
					firstFailure = fmt.Sprintf("%s: %s", aws.ToString(e.ErrorCode), aws.ToString(e.ErrorMessage))
				}
			}
		}
	}

	if failed > 0 {
		return fmt.Errorf("put events: %d of %d entries failed, first: %s", failed, len(plays), firstFailure)
	}
	return nil
}

func trackPlayed(p play.Play, traceparent string) envelope {
	var playlistID *string
	if p.PlaylistID != "" {
		playlistID = &p.PlaylistID
	}
	return envelope{
		EventID:     p.ID(),
		Type:        "TrackPlayed",
		Version:     1,
		Source:      source,
		OccurredAt:  p.EndedAt().UTC().Format(time.RFC3339Nano),
		Traceparent: traceparent,
		Data: trackPlayedData{
			UserID:     p.UserID,
			TrackID:    p.TrackID,
			PlaylistID: playlistID,
			PlayedMs:   p.PlayedMs,
			StartedAt:  p.StartedAt.UTC().Format(time.RFC3339Nano),
		},
	}
}

// traceparent renders the span in ctx as a W3C traceparent header value, or "" when
// tracing is off.
func traceparent(ctx context.Context) string {
	carrier := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, carrier)
	return carrier.Get("traceparent")
}
