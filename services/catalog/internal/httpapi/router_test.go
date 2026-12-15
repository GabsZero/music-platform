package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"musicplatform/catalog/internal/track"
)

type fakeRepo struct {
	tracks map[string]track.Track
	err    error
}

func (f fakeRepo) Get(_ context.Context, id string) (track.Track, error) {
	if f.err != nil {
		return track.Track{}, f.err
	}
	t, ok := f.tracks[id]
	if !ok {
		return track.Track{}, track.ErrNotFound
	}
	return t, nil
}

func newTestServer(repo track.Repository) *httptest.Server {
	return httptest.NewServer(NewRouter(repo, slog.New(slog.NewTextHandler(io.Discard, nil))))
}

func TestGetTrack(t *testing.T) {
	repo := fakeRepo{tracks: map[string]track.Track{
		"trk_1": {ID: "trk_1", Title: "Night Drive", ArtistName: "The Placeholders", DurationMs: 214000, AudioKey: "audio/trk_1.mp3"},
	}}

	tests := []struct {
		name       string
		repo       track.Repository
		path       string
		wantStatus int
	}{
		{"found", repo, "/tracks/trk_1", http.StatusOK},
		{"not found", repo, "/tracks/nope", http.StatusNotFound},
		{"storage error", fakeRepo{err: errors.New("boom")}, "/tracks/trk_1", http.StatusInternalServerError},
		{"wrong method", repo, "/tracks/trk_1", http.StatusMethodNotAllowed},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := newTestServer(tc.repo)
			defer srv.Close()

			method := http.MethodGet
			if tc.name == "wrong method" {
				method = http.MethodDelete
			}
			req, _ := http.NewRequest(method, srv.URL+tc.path, nil)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()

			if res.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, want %d", res.StatusCode, tc.wantStatus)
			}
		})
	}
}

func TestGetTrackBody(t *testing.T) {
	srv := newTestServer(fakeRepo{tracks: map[string]track.Track{
		"trk_1": {ID: "trk_1", Title: "Night Drive", DurationMs: 214000, AudioKey: "audio/trk_1.mp3"},
	}})
	defer srv.Close()

	res, err := http.Get(srv.URL + "/tracks/trk_1")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	if got := res.Header.Get("Cache-Control"); got != trackCacheControl {
		t.Errorf("Cache-Control = %q, want %q", got, trackCacheControl)
	}

	var body map[string]any
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body["title"] != "Night Drive" || body["durationMs"] != float64(214000) {
		t.Errorf("unexpected body: %v", body)
	}
	if _, leaked := body["audioKey"]; leaked {
		t.Error("audioKey must not be exposed by the catalog API")
	}
}
