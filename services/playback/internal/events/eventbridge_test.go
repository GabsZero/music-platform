package events

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge/types"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"musicplatform/playback/internal/play"
)

const contractsDir = "../../../../contracts/events"

type fakeAPI struct {
	calls [][]types.PutEventsRequestEntry
	// failAt marks entries, by position across all calls, that come back rejected.
	failAt map[int]bool
	err    error
}

func (f *fakeAPI) PutEvents(_ context.Context, in *eventbridge.PutEventsInput, _ ...func(*eventbridge.Options)) (*eventbridge.PutEventsOutput, error) {
	if f.err != nil {
		return nil, f.err
	}
	offset := 0
	for _, c := range f.calls {
		offset += len(c)
	}
	f.calls = append(f.calls, in.Entries)

	out := &eventbridge.PutEventsOutput{}
	for i := range in.Entries {
		if f.failAt[offset+i] {
			out.FailedEntryCount++
			out.Entries = append(out.Entries, types.PutEventsResultEntry{
				ErrorCode: aws.String("ThrottlingException"), ErrorMessage: aws.String("slow down"),
			})
			continue
		}
		out.Entries = append(out.Entries, types.PutEventsResultEntry{EventId: aws.String("eb-id")})
	}
	return out, nil
}

func plays(n int) []play.Play {
	start := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	out := make([]play.Play, n)
	for i := range out {
		out[i] = play.Play{
			UserID:    "usr_42",
			TrackID:   "trk_0001",
			PlayedMs:  31_000,
			StartedAt: start.Add(time.Duration(i) * time.Minute),
		}
	}
	out[0].PlaylistID = "pls_7"
	return out
}

func trackPlayedSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.AssertFormat()
	for _, name := range []string{"envelope.schema.json", "track-played.v1.schema.json"} {
		f, err := os.Open(filepath.Join(contractsDir, name))
		if err != nil {
			t.Fatal(err)
		}
		doc, err := jsonschema.UnmarshalJSON(f)
		f.Close()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := c.AddResource("https://music-platform.local/events/"+name, doc); err != nil {
			t.Fatal(err)
		}
	}
	s, err := c.Compile("https://music-platform.local/events/track-played.v1.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPublishedEventsMatchTheContract(t *testing.T) {
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider())
	t.Cleanup(func() { otel.SetTracerProvider(prev) })

	api := &fakeAPI{}
	if err := NewPublisher(api, "music-platform-local").Publish(context.Background(), plays(3)); err != nil {
		t.Fatal(err)
	}
	schema := trackPlayedSchema(t)

	for i, e := range api.calls[0] {
		if aws.ToString(e.Source) != "music.playback" || aws.ToString(e.DetailType) != "TrackPlayed" {
			t.Errorf("entry %d: source/detail-type = %q/%q, want the values the EventBridge rule matches",
				i, aws.ToString(e.Source), aws.ToString(e.DetailType))
		}
		if aws.ToString(e.EventBusName) != "music-platform-local" {
			t.Errorf("entry %d: bus = %q", i, aws.ToString(e.EventBusName))
		}

		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(aws.ToString(e.Detail)))
		if err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(inst); err != nil {
			t.Errorf("entry %d does not match track-played.v1.schema.json:\n%s\n%v", i, aws.ToString(e.Detail), err)
		}
	}

	var first envelope
	if err := json.Unmarshal([]byte(aws.ToString(api.calls[0][0].Detail)), &first); err != nil {
		t.Fatal(err)
	}
	if first.Traceparent == "" {
		t.Error("traceparent is empty, want the producer span so the consumer's trace continues")
	}
	if first.OccurredAt != "2026-12-16T12:00:31Z" {
		t.Errorf("occurredAt = %q, want startedAt + playedMs", first.OccurredAt)
	}
	if first.Data.PlaylistID == nil || *first.Data.PlaylistID != "pls_7" {
		t.Errorf("playlistId = %v, want pls_7", first.Data.PlaylistID)
	}
}

func TestNoPlaylistIsNull(t *testing.T) {
	b, err := json.Marshal(trackPlayed(plays(2)[1], ""))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"playlistId":null`) {
		t.Errorf("detail = %s, want playlistId null", b)
	}
	if strings.Contains(string(b), "traceparent") {
		t.Errorf("detail = %s, want no traceparent when tracing is off", b)
	}
}

func TestPublishSplitsIntoCallsOfTen(t *testing.T) {
	api := &fakeAPI{}
	if err := NewPublisher(api, "bus").Publish(context.Background(), plays(23)); err != nil {
		t.Fatal(err)
	}
	var sizes []int
	for _, c := range api.calls {
		sizes = append(sizes, len(c))
	}
	if len(sizes) != 3 || sizes[0] != 10 || sizes[1] != 10 || sizes[2] != 3 {
		t.Errorf("call sizes = %v, want [10 10 3]", sizes)
	}
}

func TestPublishFailsOnRejectedEntries(t *testing.T) {
	// Entry 12 is in the second call; the third call must still be attempted so that
	// as much as possible is delivered before the caller retries.
	api := &fakeAPI{failAt: map[int]bool{12: true}}
	err := NewPublisher(api, "bus").Publish(context.Background(), plays(23))

	if err == nil || !strings.Contains(err.Error(), "1 of 23") || !strings.Contains(err.Error(), "ThrottlingException") {
		t.Fatalf("Publish() = %v, want an error naming 1 of 23 failed and the error code", err)
	}
	if len(api.calls) != 3 {
		t.Errorf("made %d calls, want 3", len(api.calls))
	}
}

func TestPublishFailsOnCallError(t *testing.T) {
	api := &fakeAPI{err: errors.New("connection refused")}
	if err := NewPublisher(api, "bus").Publish(context.Background(), plays(1)); err == nil {
		t.Fatal("Publish() = nil, want error")
	}
}
