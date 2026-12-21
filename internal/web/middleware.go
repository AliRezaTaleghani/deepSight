package web

import (
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/alirezataleghani/deepsight/internal/chaos"
	"github.com/alirezataleghani/deepsight/internal/stats"
	"github.com/alirezataleghani/deepsight/internal/telemetry"
)

// statusRecorder captures the status code and keeps streaming working.
type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *statusRecorder) WriteHeader(code int) {
	// Only the first write counts, exactly like net/http.
	if r.wroteHeader {
		return
	}
	r.wroteHeader, r.status = true, code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// probePath reports whether a path keeps working while draining.
func probePath(path string) bool {
	switch path {
	case "/health", "/ready", "/metrics", "/metrics-plain":
		return true
	}
	return false
}

// securityHeaders sets a strict policy: every script is a file from this
// origin or HVO's browser telemetry; nothing inline runs.
func (s *Server) securityHeaders(w http.ResponseWriter) {
	scripts, connect := []string{"'self'"}, []string{"'self'"}
	if s.RUM.On() {
		if o := s.RUM.ScriptOrigin(); o != "" {
			scripts = append(scripts, o)
			connect = append(connect, o)
		}
		if o := s.RUM.CollectOrigin(); o != "" && o != s.RUM.ScriptOrigin() {
			connect = append(connect, o)
		}
	}
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	h.Set("Permissions-Policy", "geolocation=(), microphone=(), camera=()")
	h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
	h.Set("Content-Security-Policy",
		"default-src 'self'; "+
			"script-src "+strings.Join(scripts, " ")+"; "+
			"style-src 'self' 'unsafe-inline'; "+
			"img-src 'self' data: blob:; "+
			"font-src 'self' data:; "+
			"connect-src "+strings.Join(connect, " ")+"; "+
			"worker-src 'self' blob:; "+
			"frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
}

// deprecated keeps a route working but names its successor (RFC 8288).
func deprecated(successor string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Deprecation", "true")
		w.Header().Set("Link", fmt.Sprintf("<%s>; rel=\"successor-version\"", successor))
		next.ServeHTTP(w, r)
	})
}

// instrument applies security headers, drain, per-browser chaos, and request
// accounting: the access log line (with its trace ID), the in-memory window
// and ring, and Prometheus.
func (s *Server) instrument(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.securityHeaders(w)
		if s.draining.Load() && !probePath(r.URL.Path) {
			w.Header().Set("Connection", "close")
			http.Error(w, "server is shutting down", http.StatusServiceUnavailable)
			return
		}

		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		route := routeLabel(r.URL.Path)
		applied := chaos.Apply(rec, r, chaos.FromRequest(r), s.chaos.Paused())
		if applied != "error" {
			telemetry.HTTPInFlight.Inc()
			next.ServeHTTP(rec, r)
			telemetry.HTTPInFlight.Dec()
		}

		dur := time.Since(start)
		ms := dur.Milliseconds()
		s.reqTotal.Add(1)
		s.lastReqMs.Store(ms)
		s.window.Record(ms)
		telemetry.LegacyRequests.Inc()
		telemetry.LegacyLastMs.Set(float64(ms))
		telemetry.HTTPRequests.WithLabelValues(r.Method, route, strconv.Itoa(rec.status)).Inc()
		telemetry.HTTPDuration.WithLabelValues(r.Method, route).Observe(dur.Seconds())

		ip := clientIP(r)
		traceID := telemetry.TraceID(r.Context())
		s.recent.Add(stats.Request{
			Time: start, Method: r.Method, Path: truncate(r.URL.Path, 200), Route: route,
			Status: rec.status, DurationMs: ms, ClientIP: ip, UserAgent: truncate(r.UserAgent(), 160),
			Chaos: applied, TraceID: traceID,
		})
		if route == "/static/*" || probePath(r.URL.Path) {
			return // assets and probes would drown the log
		}
		level := slog.LevelInfo
		if rec.status >= 500 {
			level = slog.LevelError
		}
		s.Log.Log(r.Context(), level, "request", "method", r.Method, "path", truncate(r.URL.Path, 200),
			"status", rec.status, "duration_ms", ms, "client_ip", ip, "chaos", applied)
	})
}

// clientIP respects X-Forwarded-For / X-Real-IP behind the ingress.
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		first, _, _ := strings.Cut(xff, ",")
		return strings.TrimSpace(first)
	}
	if xr := r.Header.Get("X-Real-IP"); xr != "" {
		return xr
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// truncate bounds visitor-controlled strings kept in memory.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
