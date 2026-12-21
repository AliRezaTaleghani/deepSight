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
	"github.com/alirezataleghani/deepsight/internal/telemetry"
)

// Header allow-lists: only these request headers are ever echoed back, never
// credentials or cookies.
var (
	dashboardHeaders = []string{"Host", "User-Agent", "Accept", "Accept-Language", "Referer", "X-Forwarded-For", "X-Real-IP"}
	whoamiHeaders    = append(append([]string(nil), dashboardHeaders...), "X-Forwarded-Proto")
)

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
	b.TestEndpoints = s.TestEndpoints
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
		"ClientIP":       clientIP(r),
		"ClientMethod":   r.Method,
		"ClientPath":     r.URL.Path,
		"ClientUA":       r.UserAgent(),
		"ClientHeaders":  pickHeaders(r, dashboardHeaders),
		"Build":          s.buildInfo(),
		"SLO":            s.recent.SLO(s.window.PerMinute()),
		"Recent":         s.recent.Snapshot(20),
		"Checks":         s.Checks.Snapshot(),
		"TestEndpoints":  s.TestEndpoints,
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

func (s *Server) version(w http.ResponseWriter, _ *http.Request) {
	b := s.buildInfo()
	// The original keys, so existing consumers keep working.
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{
		"go_version": b.GoVersion, "start_time": b.StartTime, "uptime": b.Uptime, "version": b.Version,
		"commit": b.Commit, "commit_short": b.CommitShort, "commit_time": b.CommitTime, "dirty": b.Dirty,
		"environment": b.Environment, "tracing": b.Tracing, "rum": b.RUM, "store": b.Store,
		"module": b.Module, "module_version": b.ModuleVersion,
	})
}

// build serves /api/build and the deprecated /build.
func (s *Server) build(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, s.buildInfo())
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	if s.TestEndpoints {
		if ms, err := strconv.Atoi(r.URL.Query().Get("delay")); err == nil && ms > 0 && ms <= 10_000 {
			time.Sleep(time.Duration(ms) * time.Millisecond)
		}
		if code, err := strconv.Atoi(r.URL.Query().Get("status")); err == nil && code >= 400 && code <= 599 {
			http.Error(w, http.StatusText(code), code)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	switch {
	case s.draining.Load():
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "draining"})
	case s.notReady.Load():
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "not ready"})
	default:
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ready"})
	}
}

func (s *Server) toggleReady(w http.ResponseWriter, r *http.Request) {
	if !s.TestEndpoints {
		http.Error(w, "test endpoints are disabled (set DEEPSIGHT_ALLOW_TEST_ENDPOINTS=1)", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	switch strings.ToLower(r.URL.Query().Get("set")) {
	case "true", "1", "on":
		s.notReady.Store(false)
	case "false", "0", "off":
		s.notReady.Store(true)
	default:
		s.notReady.Store(!s.notReady.Load())
	}
	writeJSON(w, map[string]any{"ready": !s.notReady.Load()})
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]string{"status": "ok", "uptime": s.uptime()})
}

// metricsPlain is the legacy text page at the deprecated /metrics-plain.
func (s *Server) metricsPlain(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	_, _ = fmt.Fprintf(w, "uptime_seconds %d\n", int64(time.Since(s.Start).Seconds()))
	_, _ = fmt.Fprintf(w, "requests_total %d\n", s.reqTotal.Load())
	_, _ = fmt.Fprintf(w, "requests_per_min %d\n", s.window.PerMinute())
	_, _ = fmt.Fprintf(w, "last_request_ms %d\n", s.lastReqMs.Load())
	_, _ = fmt.Fprintf(w, "goroutines %d\n", runtime.NumGoroutine())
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

const vitalsMaxBody = 2048

// vitals receives one beacon per page view: {"metrics":{"LCP":1234,...}}.
func (s *Server) vitals(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, vitalsMaxBody)
	var in struct {
		Metrics map[string]float64 `json:"metrics"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	telemetry.RecordVitals(in.Metrics)
	w.WriteHeader(http.StatusNoContent)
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
				"client_ip":        clientIP(r),
				"client_headers":   pickHeaders(r, dashboardHeaders),
				"client_method":    r.Method,
				"client_path":      r.URL.Path,
				"client_ua":        r.UserAgent(),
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
