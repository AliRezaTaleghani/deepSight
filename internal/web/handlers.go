package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/alirezataleghani/deepsight/internal/buildinfo"
	"github.com/alirezataleghani/deepsight/internal/chaos"
	"github.com/alirezataleghani/deepsight/internal/stats"
)

// whoamiHeaders is the allow-list /whoami echoes: never credentials or
// cookies.
var whoamiHeaders = []string{"Host", "User-Agent", "Accept", "Accept-Language", "Referer", "X-Forwarded-For", "X-Real-IP", "X-Forwarded-Proto"}

const visitsKey = "deepsight:visits"

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func pickHeaders(r *http.Request, keys []string) map[string]string {
	out := map[string]string{}
	for _, k := range keys {
		if v := r.Header.Get(k); v != "" {
			out[k] = v
		}
	}
	return out
}

func (s *Server) buildInfo() buildinfo.Info {
	b := buildinfo.Current()
	b.StartTime = s.Start.Format(time.RFC3339)
	b.Uptime = s.uptime()
	b.Store = s.Store.Kind()
	b.Chaos = chaos.Enabled()
	return b
}

func (s *Server) uptime() string { return time.Since(s.Start).Truncate(time.Second).String() }

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	hostname, _ := os.Hostname()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)

	// Page views live in the store: with Valkey they are shared by every
	// replica and survive restarts. A slow or absent store only hides them.
	ctx, cancel := context.WithTimeout(r.Context(), 300*time.Millisecond)
	visits, err := s.Store.Incr(ctx, visitsKey)
	cancel()
	if err != nil {
		s.Log.WarnContext(r.Context(), "page view not counted", "error", err)
		visits = 0
	}

	data := map[string]any{
		"StartTime":      s.Start.Format(time.RFC3339),
		"Uptime":         s.uptime(),
		"RequestsTotal":  s.reqTotal.Load(),
		"RequestsPerMin": s.window.PerMinute(),
		"Visits":         visits,
		"Store":          s.Store.Kind(),
		"RadarTTL":       shortDuration(s.Radar.TTL),
		"Hostname":       hostname,
		"GoVersion":      runtime.Version(),
		"NumGoroutine":   runtime.NumGoroutine(),
		"MemAllocMB":     float64(m.Alloc) / 1024.0 / 1024.0,
		"BarHeights":     stats.SparkHeights(s.window.Counts()),
		"Build":          s.buildInfo(),
		"SLO":            s.recent.SLO(s.window.PerMinute()),
		"Recent":         s.recent.Snapshot(20),
		"Checks":         s.Checks.Snapshot(),
		"ChaosEnabled":   chaos.Enabled(),
		"ChaosPaused":    s.chaos.Paused(),
		"RUM":            s.RUM.On(),
		"RUMScript":      s.RUM.Script,
	}
	w.Header().Set("Cache-Control", "no-store")
	// Render to a buffer: a template error must not leave half a page behind
	// with a misleading status.
	var buf bytes.Buffer
	if err := page.Execute(&buf, data); err != nil {
		s.Log.ErrorContext(r.Context(), "render dashboard", "error", err)
		http.Error(w, "dashboard render failed", http.StatusInternalServerError)
		return
	}
	_, _ = w.Write(buf.Bytes())
}

// rumConfig hands HVO's browser snippet its config as a file, so the page
// runs no inline script.
func (s *Server) rumConfig(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(s.RUM.ConfigJS())
}

func (s *Server) whoami(w http.ResponseWriter, r *http.Request) {
	hostname, _ := os.Hostname()
	out := map[string]any{
		"hostname": hostname, "client_ip": clientIP(r), "method": r.Method, "path": r.URL.Path,
		"headers": pickHeaders(r, whoamiHeaders),
	}
	if v := os.Getenv("VERSION"); v != "" {
		out["version"] = v
	}
	writeJSON(w, out)
}

// build serves /api/build and the deprecated /build.
func (s *Server) build(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, s.buildInfo())
}

// ready is 503 while draining, so the load balancer moves traffic away
// before the process exits.
func (s *Server) ready(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if s.draining.Load() {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "draining"})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ready"})
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]string{"status": "ok", "uptime": s.uptime()})
}

// demo is the only path chaos touches.
func (s *Server) demo(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"ok": true, "message": "chaos target", "time": time.Now().UTC()})
}

func (s *Server) recentRequests(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 && n <= stats.Capacity {
		limit = n
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"slo": s.recent.SLO(s.window.PerMinute()), "requests": s.recent.Snapshot(limit)})
}

func (s *Server) heatmap(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, s.window.Heatmap())
}

func (s *Server) checksStatus(w http.ResponseWriter, _ *http.Request) {
	results := s.Checks.Snapshot()
	writeJSON(w, map[string]any{"checks": results, "configured": len(results) > 1 || os.Getenv("DEEPSIGHT_CHECKS") != ""})
}

// events streams light runtime info once a second (SSE).
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")

	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.shutdown:
			return
		case <-t.C:
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			counts := s.window.Counts()
			b, _ := json.Marshal(map[string]any{
				"requests_total":   s.reqTotal.Load(),
				"requests_per_min": s.window.PerMinute(),
				"heights":          stats.SparkHeights(counts),
				"counts":           counts,
				"mem_alloc_mb":     float64(m.Alloc) / 1024.0 / 1024.0,
				"goroutines":       runtime.NumGoroutine(),
				"uptime":           s.uptime(),
				"slo":              s.recent.SLO(s.window.PerMinute()),
				"latency_heatmap":  s.window.Heatmap(),
			})
			if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
				return // the browser went away
			}
			flusher.Flush()
		}
	}
}

// shortDuration prints 10m0s as "10m" and 1h0m0s as "1h".
func shortDuration(d time.Duration) string {
	out := d.String()
	if strings.HasSuffix(out, "m0s") {
		out = strings.TrimSuffix(out, "0s")
	}
	if strings.HasSuffix(out, "h0m") {
		out = strings.TrimSuffix(out, "0m")
	}
	return out
}
