package web

import (
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"runtime/debug"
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

// probePath reports whether a path is a probe, not a visit.
func probePath(path string) bool {
	switch path {
	case "/health", "/ready", "/metrics":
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

// instrument applies security headers, per-browser chaos, and request
// accounting: the access log line (with its trace ID), the in-memory window
// and ring, and Prometheus.
func (s *Server) instrument(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.securityHeaders(w)
		if s.draining.Load() {
			// Still served, so nobody sees the handover; the next request
			// opens a new connection, to the new version.
			w.Header().Set("Connection", "close")
		}

		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		route := routeLabel(r.URL.Path)
		applied := chaos.Apply(rec, r, chaos.FromRequest(r), s.chaos.Paused())
		if applied != "error" {
			telemetry.HTTPInFlight.Inc()
			s.serve(rec, r, next)
			telemetry.HTTPInFlight.Dec()
		}

		dur := time.Since(start)
		ms := dur.Milliseconds()
		s.reqTotal.Add(1)
		s.window.Record(ms)
		telemetry.HTTPRequests.WithLabelValues(r.Method, route, strconv.Itoa(rec.status)).Inc()
		telemetry.HTTPDuration.WithLabelValues(r.Method, route).Observe(dur.Seconds())

		ip := network(clientIP(r))
		traceID := telemetry.TraceID(r.Context())
		s.recent.Add(stats.Request{
			Time: start, Method: r.Method, Path: truncate(r.URL.Path, 200), Route: route,
			Status: rec.status, DurationMs: ms, Client: ip,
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
			"status", rec.status, "duration_ms", ms, "client", ip, "chaos", applied)
	})
}

// serve runs next and turns a panic into one error line with its stack and
// trace, and a 500 when nothing was sent yet. net/http would print the stack
// as plain lines that no trace leads to.
func (s *Server) serve(w *statusRecorder, r *http.Request, next http.Handler) {
	defer func() {
		v := recover()
		if v == nil {
			return
		}
		if v == http.ErrAbortHandler {
			panic(v)
		}
		s.Log.ErrorContext(r.Context(), "panic", "error", fmt.Sprint(v), "stack", string(debug.Stack()))
		if w.wroteHeader {
			panic(http.ErrAbortHandler) // half an answer: break the connection
		}
		http.Error(w, "internal error", http.StatusInternalServerError)
	}()
	next.ServeHTTP(w, r)
}

// network is an address without the part that points at one visitor: the
// dashboard is public, and its log needs no more either.
func network(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ""
	}
	a = a.Unmap()
	bits := 24
	if a.Is6() {
		bits = 48
	}
	p, _ := a.Prefix(bits)
	return p.String()
}

// clientIP is the visitor's address: HVO's edge sets Cf-Connecting-Ip (and
// overwrites what a caller sends); X-Forwarded-For holds only its own proxy.
// Elsewhere X-Forwarded-For / X-Real-IP behind the ingress.
func clientIP(r *http.Request) string {
	if ip, err := netip.ParseAddr(r.Header.Get("Cf-Connecting-Ip")); err == nil {
		return ip.String()
	}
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
