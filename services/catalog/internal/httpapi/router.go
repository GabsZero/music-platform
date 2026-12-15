// Package httpapi is the HTTP adapter. Response shapes follow contracts/http/catalog.openapi.yaml.
package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"musicplatform/catalog/internal/track"
)

// Track metadata changes rarely: let the CDN and the browser cache it briefly,
// so most reads never reach this service (see docs/adr/0005-performance-budget.md).
const trackCacheControl = "public, max-age=60, stale-while-revalidate=300"

type trackResponse struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	ArtistID   string `json:"artistId"`
	ArtistName string `json:"artistName"`
	AlbumID    string `json:"albumId"`
	AlbumTitle string `json:"albumTitle"`
	DurationMs int    `json:"durationMs"`
	Genre      string `json:"genre"`
}

type errorResponse struct {
	Error string `json:"error"`
}

type api struct {
	tracks track.Repository
	log    *slog.Logger
}

func NewRouter(tracks track.Repository, log *slog.Logger) http.Handler {
	a := &api{tracks: tracks, log: log}
	mux := http.NewServeMux()

	// Each route gets its own span named after the route pattern, not the raw URL,
	// so traces group by endpoint instead of by track id.
	handle := func(pattern string, h http.HandlerFunc) {
		mux.Handle(pattern, otelhttp.NewHandler(h, pattern))
	}

	handle("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	handle("GET /tracks/{id}", a.getTrack)

	return mux
}

func (a *api) getTrack(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if len(id) > 64 {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "invalid track id"})
		return
	}

	t, err := a.tracks.Get(r.Context(), id)
	switch {
	case errors.Is(err, track.ErrNotFound):
		writeJSON(w, http.StatusNotFound, errorResponse{Error: "track not found"})
		return
	case err != nil:
		a.log.ErrorContext(r.Context(), "get track failed", "track_id", id, "error", err)
		writeJSON(w, http.StatusInternalServerError, errorResponse{Error: "internal error"})
		return
	}

	w.Header().Set("Cache-Control", trackCacheControl)
	writeJSON(w, http.StatusOK, trackResponse{
		ID:         t.ID,
		Title:      t.Title,
		ArtistID:   t.ArtistID,
		ArtistName: t.ArtistName,
		AlbumID:    t.AlbumID,
		AlbumTitle: t.AlbumTitle,
		DurationMs: t.DurationMs,
		Genre:      t.Genre,
	})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
