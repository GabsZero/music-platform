package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"musicplatform/playback/internal/play"
)

var now = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

type fakePublisher struct {
	got []play.Play
	err error
}

func (f *fakePublisher) Publish(_ context.Context, plays []play.Play) error {
	f.got = append(f.got, plays...)
	return f.err
}

func newTestServer(pub play.Publisher) *httptest.Server {
	svc := play.NewService(pub, func() time.Time { return now })
	return httptest.NewServer(NewRouter(svc, slog.New(slog.NewTextHandler(io.Discard, nil))))
}

func post(t *testing.T, srv *httptest.Server, user, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/plays", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if user != "" {
		req.Header.Set(userHeader, user)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}

const twoPlays = `{"plays":[
	{"trackId":"trk_0001","playlistId":"pls_7","playedMs":31000,"startedAt":"2026-12-16T11:50:00Z"},
	{"trackId":"trk_0002","playlistId":null,"playedMs":4000,"startedAt":"2026-12-16T11:55:00Z"}
]}`

func TestPostPlays(t *testing.T) {
	pub := &fakePublisher{}
	srv := newTestServer(pub)
	defer srv.Close()

	res := post(t, srv, "usr_42", twoPlays)

	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", res.StatusCode)
	}
	var body batchResponse
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body != (batchResponse{Published: 1, Ignored: 1}) {
		t.Errorf("body = %+v, want 1 published, 1 ignored", body)
	}

	want := play.Play{
		UserID: "usr_42", TrackID: "trk_0001", PlaylistID: "pls_7", PlayedMs: 31000,
		StartedAt: time.Date(2026, 12, 16, 11, 50, 0, 0, time.UTC),
	}
	if len(pub.got) != 1 || !pub.got[0].StartedAt.Equal(want.StartedAt) ||
		pub.got[0].UserID != want.UserID || pub.got[0].PlaylistID != want.PlaylistID {
		t.Errorf("published %+v, want [%+v]", pub.got, want)
	}
}

func TestPostPlaysErrors(t *testing.T) {
	tooMany := `{"plays":[` + strings.Repeat(`{"trackId":"t","playedMs":31000,"startedAt":"2026-12-16T11:50:00Z"},`, maxBatch) +
		`{"trackId":"t","playedMs":31000,"startedAt":"2026-12-16T11:50:00Z"}]}`

	tests := []struct {
		name       string
		user       string
		body       string
		pubErr     error
		wantStatus int
		wantError  string
	}{
		{"no user", "", twoPlays, nil, http.StatusUnauthorized, userHeader},
		{"not JSON", "usr_42", `plays`, nil, http.StatusBadRequest, "invalid JSON"},
		{"bad timestamp", "usr_42", `{"plays":[{"trackId":"t","startedAt":"yesterday"}]}`, nil, http.StatusBadRequest, "invalid JSON"},
		{"empty batch", "usr_42", `{"plays":[]}`, nil, http.StatusBadRequest, "1 to 50"},
		{"batch too big", "usr_42", tooMany, nil, http.StatusBadRequest, "1 to 50"},
		{"body too big", "usr_42", `{"plays":"` + strings.Repeat("x", maxBodyBytes) + `"}`, nil, http.StatusRequestEntityTooLarge, "bytes"},
		{"invalid play", "usr_42", `{"plays":[{"trackId":"","playedMs":31000,"startedAt":"2026-12-16T11:50:00Z"}]}`, nil, http.StatusBadRequest, "plays[0].trackId"},
		{"publish fails", "usr_42", twoPlays, errors.New("eventbridge down"), http.StatusServiceUnavailable, "retry"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := newTestServer(&fakePublisher{err: tc.pubErr})
			defer srv.Close()

			res := post(t, srv, tc.user, tc.body)
			if res.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, want %d", res.StatusCode, tc.wantStatus)
			}
			var body errorResponse
			if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(body.Error, tc.wantError) {
				t.Errorf("error = %q, want it to mention %q", body.Error, tc.wantError)
			}
			if tc.wantStatus == http.StatusServiceUnavailable && res.Header.Get("Retry-After") == "" {
				t.Error("503 without Retry-After")
			}
		})
	}
}

func TestPostPlaysWrongMethod(t *testing.T) {
	srv := newTestServer(&fakePublisher{})
	defer srv.Close()

	res, err := http.Get(srv.URL + "/plays")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", res.StatusCode)
	}
}
