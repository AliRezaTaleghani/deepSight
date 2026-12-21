// Package web is deepSight's HTTP side: routes, middleware, handlers, and
// the embedded dashboard.
package web

import (
	"context"
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/pprof"
	"strings"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/alirezataleghani/deepsight/internal/chaos"
	"github.com/alirezataleghani/deepsight/internal/checks"
	"github.com/alirezataleghani/deepsight/internal/kv"
	"github.com/alirezataleghani/deepsight/internal/radar"
	"github.com/alirezataleghani/deepsight/internal/stats"
	"github.com/alirezataleghani/deepsight/internal/telemetry"
)

//go:embed templates/* static/*
var assets embed.FS

var page = template.Must(template.New("index.html").Funcs(template.FuncMap{
	"pct": func(f float64) string { return fmt.Sprintf("%.1f%%", f*100) },
}).ParseFS(assets, "templates/index.html"))

// Config is what the server is built from.
type Config struct {
	Start  time.Time
	Store  kv.Store
	Radar  *radar.Radar
	Checks *checks.Checker
	Log    *slog.Logger
	RUM    telemetry.RUM
	// TestEndpoints enables /toggle-ready and /ready?delay=&status=.
	TestEndpoints bool
	// PProf mounts /debug/pprof/.
	PProf bool
}

// Server holds the process's runtime state.
type Server struct {
	Config
	window stats.Window
	recent stats.Ring
	chaos  *chaos.Controller

	reqTotal  atomic.Uint64
	lastReqMs atomic.Int64
	notReady  atomic.Bool
	draining  atomic.Bool
	shutdown  chan struct{}
}

// New builds a server; Run starts its background work.
func New(cfg Config) *Server {
	if cfg.Start.IsZero() {
		cfg.Start = time.Now()
	}
	if cfg.Store == nil {
		cfg.Store = kv.NewMemory()
	}
	if cfg.Radar == nil {
		cfg.Radar = radar.New(cfg.Store, 10*time.Minute)
	}
	if cfg.Checks == nil {
		cfg.Checks = &checks.Checker{}
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Server{Config: cfg, chaos: &chaos.Controller{Start: cfg.Start}, shutdown: make(chan struct{})}
}

// Run advances the traffic window and runs the dependency checks until ctx
// ends.
func (s *Server) Run(ctx context.Context) {
	go s.window.Run(ctx)
	go s.Checks.Run(ctx)
}

// Drain stops reporting ready and refuses new non-probe traffic.
func (s *Server) Drain() { s.draining.Store(true) }

// CloseStreams ends the live event streams.
func (s *Server) CloseStreams() { close(s.shutdown) }

// untraced paths: probes, metrics, streams and assets add only noise.
var untraced = []string{"/health", "/ready", "/metrics", "/metrics-plain", "/events", "/static",
	"/rum-config.js", "/api/recent", "/api/checks", "/api/build", "/api/vitals"}

// Handler is the full HTTP stack: tracing, then security and accounting,
// then the routes.
func (s *Server) Handler() http.Handler {
	return telemetry.Traced(s.instrument(s.routes()), untraced...)
}

func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.dashboard)
	mux.HandleFunc("/health", s.health)
	mux.HandleFunc("/ready", s.ready)
	mux.HandleFunc("/toggle-ready", s.toggleReady)
	mux.HandleFunc("/version", s.version)
	mux.HandleFunc("/whoami", s.whoami)
	mux.HandleFunc("/events", s.events)
	mux.Handle("/chaos", s.chaos)
	mux.HandleFunc("/demo", s.demo)
	mux.HandleFunc("/rum-config.js", s.rumConfig)
	mux.Handle("/metrics", promhttp.Handler())

	mux.HandleFunc("/api/recent", s.recentRequests)
	mux.HandleFunc("/api/checks", s.checksStatus)
	mux.HandleFunc("/api/build", s.build)
	mux.HandleFunc("/api/vitals", s.vitals)
	mux.HandleFunc("/api/heatmap", s.heatmap)
	mux.HandleFunc("GET /api/radar", s.radarLookup)
	mux.HandleFunc("POST /api/radar/cold", s.radarCold)

	// Deprecated: still served, marked with Deprecation and Link headers.
	mux.Handle("/metrics-plain", deprecated("/metrics", http.HandlerFunc(s.metricsPlain)))
	mux.Handle("/build", deprecated("/api/build", http.HandlerFunc(s.build)))

	// Go's profiler exposes internals and can pin a CPU on request: only
	// when asked for, never by default on a public host.
	if s.PProf {
		mux.HandleFunc("/debug/pprof/", pprof.Index)
		mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
		mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
		mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
		mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	}
	static, _ := fs.Sub(assets, "static")
	mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.FS(static))))
	return mux
}

var knownRoutes = map[string]bool{
	"/": true, "/health": true, "/ready": true, "/version": true, "/whoami": true, "/metrics": true,
	"/metrics-plain": true, "/events": true, "/toggle-ready": true, "/api/recent": true, "/api/checks": true,
	"/api/build": true, "/api/vitals": true, "/api/heatmap": true, "/api/radar": true, "/api/radar/cold": true,
	"/build": true, "/chaos": true, "/demo": true, "/rum-config.js": true,
}

// routeLabel keeps metric cardinality bounded: known endpoints keep their
// name, everything else is bucketed.
func routeLabel(path string) string {
	switch {
	case knownRoutes[path]:
		return path
	case strings.HasPrefix(path, "/static/"):
		return "/static/*"
	case strings.HasPrefix(path, "/debug/pprof"):
		return "/debug/pprof/*"
	default:
		return "other"
	}
}

// RequestsPerMinute is the number of requests in the last 60 seconds.
func (s *Server) RequestsPerMinute() uint64 { return s.window.PerMinute() }
