// Package checks probes the app's dependencies and reports their status.
// A loopback probe always runs; HVO's telemetry endpoints and the key-value
// store are added when present, and DEEPSIGHT_CHECKS adds your own.
package checks

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/alirezataleghani/deepsight/internal/telemetry"
)

const (
	timeout      = 3 * time.Second
	maxTargets   = 8
	defaultEvery = 30 * time.Second
)

// Result is one probe outcome.
type Result struct {
	Name string `json:"name"`
	// URL stays server-side: the page is public, and a dependency's
	// address says how the platform is laid out.
	URL       string    `json:"-"`
	Up        bool      `json:"up"`
	Status    int       `json:"status,omitempty"`
	LatencyMs int64     `json:"latency_ms"`
	Error     string    `json:"error,omitempty"`
	CheckedAt time.Time `json:"checked_at"`
}

// Target is a URL to GET, or a Probe func for non-HTTP dependencies.
type Target struct {
	Name  string
	URL   string
	Probe func(context.Context) error
}

// FromEnv lists the HTTP targets: the loopback self-check, DEEPSIGHT_CHECKS
// ("name=url,name=url") and HVO's telemetry endpoints when injected.
func FromEnv(port string) []Target {
	targets := []Target{{Name: "self", URL: "http://127.0.0.1:" + port + "/health"}}
	seen := map[string]bool{targets[0].URL: true}
	add := func(name, raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" || seen[raw] || len(targets) >= maxTargets {
			return
		}
		seen[raw] = true
		targets = append(targets, Target{Name: name, URL: raw})
	}
	for _, item := range strings.Split(os.Getenv("DEEPSIGHT_CHECKS"), ",") {
		if name, raw, ok := strings.Cut(strings.TrimSpace(item), "="); ok {
			add(strings.TrimSpace(name), raw)
		}
	}
	add("tracing", os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"))
	add("rum", os.Getenv("HVO_RUM_COLLECT_URL"))
	return targets
}

// Checker runs the targets on an interval and keeps the latest results.
type Checker struct {
	Targets []Target
	client  *http.Client

	mu      sync.RWMutex
	results []Result
}

// Run probes immediately, then every DEEPSIGHT_CHECK_INTERVAL (default 30s,
// at least 5s), until ctx ends.
func (c *Checker) Run(ctx context.Context) {
	every := defaultEvery
	if d, err := time.ParseDuration(os.Getenv("DEEPSIGHT_CHECK_INTERVAL")); err == nil && d >= 5*time.Second {
		every = d
	}
	c.client = &http.Client{Timeout: timeout}
	c.RunOnce(ctx)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.RunOnce(ctx)
		}
	}
}

// RunOnce probes every target once.
func (c *Checker) RunOnce(ctx context.Context) {
	if c.client == nil {
		c.client = &http.Client{Timeout: timeout}
	}
	out := make([]Result, 0, len(c.Targets))
	for _, t := range c.Targets {
		out = append(out, c.probe(ctx, t))
	}
	c.mu.Lock()
	c.results = out
	c.mu.Unlock()
	for _, r := range out {
		up := 0.0
		if r.Up {
			up = 1
		}
		telemetry.CheckUp.WithLabelValues(r.Name).Set(up)
		telemetry.CheckLatency.WithLabelValues(r.Name).Set(float64(r.LatencyMs))
	}
}

func (c *Checker) probe(ctx context.Context, t Target) Result {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	res := Result{Name: t.Name, URL: t.URL}

	if t.Probe != nil {
		err := t.Probe(ctx)
		res.LatencyMs = time.Since(start).Milliseconds()
		res.Up = err == nil
		if err != nil {
			res.Error = err.Error()
		}
		res.CheckedAt = time.Now()
		return res
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.URL, nil)
	if err != nil {
		res.Error, res.CheckedAt = err.Error(), time.Now()
		return res
	}
	resp, err := c.client.Do(req)
	res.LatencyMs = time.Since(start).Milliseconds()
	res.CheckedAt = time.Now()
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	res.Up, res.Status = resp.StatusCode < 500, resp.StatusCode
	return res
}

// Snapshot returns a copy of the latest results.
func (c *Checker) Snapshot() []Result {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return append([]Result(nil), c.results...)
}
