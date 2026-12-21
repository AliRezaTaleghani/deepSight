package web

import (
	"errors"
	"net/http"
	"time"

	"github.com/alirezataleghani/deepsight/internal/radar"
	"github.com/alirezataleghani/deepsight/internal/telemetry"
)

// radarLookup answers the release radar. trace_id lets the page point at
// the very trace this lookup produced.
func (s *Server) radarLookup(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	entries := s.Radar.Lookup(r.Context())
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{
		"store":       s.Store.Kind(),
		"ttl_seconds": int(s.Radar.TTL.Seconds()),
		"took_ms":     time.Since(start).Milliseconds(),
		"trace_id":    telemetry.TraceID(r.Context()),
		"projects":    entries,
	})
}

// radarCold clears the cache (at most once a minute), so the next lookup
// shows the miss path: upstream calls, then cache writes.
func (s *Server) radarCold(w http.ResponseWriter, r *http.Request) {
	err := s.Radar.Cold(r.Context())
	switch {
	case errors.Is(err, radar.ErrCooling):
		w.Header().Set("Retry-After", "60")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		writeJSON(w, map[string]string{"error": "The cache was cleared less than a minute ago. Try again shortly."})
	case err != nil:
		s.Log.ErrorContext(r.Context(), "clear radar cache", "error", err)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		writeJSON(w, map[string]string{"error": "The cache is unavailable right now."})
	default:
		s.Log.InfoContext(r.Context(), "radar cache cleared")
		writeJSON(w, map[string]bool{"cleared": true})
	}
}
