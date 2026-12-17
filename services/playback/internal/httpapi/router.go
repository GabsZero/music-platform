// Package httpapi is the HTTP adapter. Request and response shapes follow
// contracts/http/playback.openapi.yaml.
package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"

	"musicplatform/playback/internal/play"
)

const (
	maxBodyBytes = 64 << 10
	maxBatch     = 50
	// Until there is authentication, the caller says who the listener is. The BFF will
	// set this from the session; browsers will not be trusted with it.
	userHeader = "X-User-Id"
)

type playRequest struct {
	TrackID    string    `json:"trackId"`
	PlaylistID *string   `json:"playlistId"`
	PlayedMs   int64     `json:"playedMs"`
	StartedAt  time.Time `json:"startedAt"`
	Completed  bool      `json:"completed"`
}

type batchRequest struct {
	Plays []playRequest `json:"plays"`
}

type batchResponse struct {
	Published int `json:"published"`
	Ignored   int `json:"ignored"`
}

type errorResponse struct {
	Error string `json:"error"`
}

type api struct {
	plays   *play.Service
	log     *slog.Logger
	reports metric.Int64Counter
}

func NewRouter(plays *play.Service, log *slog.Logger) http.Handler {
	reports, err := otel.Meter("musicplatform/playback/httpapi").Int64Counter(
		"playback.plays",
		metric.WithDescription("Play reports received, by result (published, ignored, rejected, failed)"),
		metric.WithUnit("{play}"),
	)
	if err != nil {
		reports = noop.Int64Counter{}
	}

	a := &api{plays: plays, log: log, reports: reports}
	mux := http.NewServeMux()
	handle := func(pattern string, h http.HandlerFunc) {
		mux.Handle(pattern, otelhttp.NewHandler(h, pattern))
	}

	handle("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	handle("POST /plays", a.postPlays)

	return mux
}

func (a *api) postPlays(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := r.Header.Get(userHeader)
	if userID == "" {
		writeJSON(w, http.StatusUnauthorized, errorResponse{Error: userHeader + " header is required"})
		return
	}

	var req batchRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&req); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeJSON(w, http.StatusRequestEntityTooLarge, errorResponse{Error: fmt.Sprintf("body over %d bytes", maxBodyBytes)})
			return
		}
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "invalid JSON: " + err.Error()})
		return
	}
	if len(req.Plays) == 0 || len(req.Plays) > maxBatch {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: fmt.Sprintf("plays: want 1 to %d reports", maxBatch)})
		return
	}

	plays := make([]play.Play, len(req.Plays))
	for i, p := range req.Plays {
		plays[i] = play.Play{
			UserID:    userID,
			TrackID:   p.TrackID,
			PlayedMs:  p.PlayedMs,
			StartedAt: p.StartedAt,
			Completed: p.Completed,
		}
		if p.PlaylistID != nil {
			plays[i].PlaylistID = *p.PlaylistID
		}
	}

	res, err := a.plays.Record(ctx, plays)
	var verr *play.ValidationError
	switch {
	case errors.As(err, &verr):
		a.count(r, "rejected", len(plays))
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: verr.Error()})
		return
	case err != nil:
		// Nothing tells which plays went out, so the client retries the whole batch.
		// That is safe: event ids are derived from the plays and the consumer is idempotent.
		a.log.ErrorContext(ctx, "publish plays failed", "plays", len(plays), "error", err)
		a.count(r, "failed", len(plays)-res.Ignored)
		a.count(r, "ignored", res.Ignored)
		w.Header().Set("Retry-After", "5")
		writeJSON(w, http.StatusServiceUnavailable, errorResponse{Error: "could not record plays, retry later"})
		return
	}

	a.count(r, "published", res.Published)
	a.count(r, "ignored", res.Ignored)
	writeJSON(w, http.StatusAccepted, batchResponse{Published: res.Published, Ignored: res.Ignored})
}

func (a *api) count(r *http.Request, result string, n int) {
	if n > 0 {
		a.reports.Add(r.Context(), int64(n), metric.WithAttributes(attribute.String("result", result)))
	}
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
