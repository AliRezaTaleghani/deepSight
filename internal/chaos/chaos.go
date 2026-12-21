// Package chaos is opt-in, per-browser fault injection for demos. The
// settings travel in a cookie, so one visitor can slow down or fail their own
// requests to /demo without touching anyone else's traffic.
package chaos

import (
	"encoding/base64"
	"encoding/json"
	"math/rand/v2"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/alirezataleghani/deepsight/internal/buildinfo"
)

const (
	cookieName = "deep_chaos"
	cookieAge  = 3600
	maxSleep   = 5 * time.Second
	// Target is the only path faults ever touch.
	Target = "/demo"
	// defaultSettle keeps faults paused while HVO verifies a fresh release.
	defaultSettle = 10 * time.Minute
)

// Config is one browser's fault settings.
type Config struct {
	Error     float64 `json:"error"`
	LatencyMs int     `json:"latency_ms"`
	JitterMs  int     `json:"jitter_ms"`
}

// Active reports whether any fault is configured.
func (c Config) Active() bool { return c.Error > 0 || c.LatencyMs > 0 }

// Normalize clamps every field to its allowed range.
func (c Config) Normalize() Config {
	c.Error = min(max(c.Error, 0), 1)
	c.LatencyMs = min(max(c.LatencyMs, 0), int(maxSleep/time.Millisecond))
	c.JitterMs = min(max(c.JitterMs, 0), 2000)
	return c
}

// Enabled is false when DEEPSIGHT_ALLOW_CHAOS=0.
func Enabled() bool { return os.Getenv("DEEPSIGHT_ALLOW_CHAOS") != "0" }

// Settle is how long after process start faults stay paused. HVO verifies a
// new release for several minutes; a demo fault in that window looks exactly
// like a regression and has already caused an automatic rollback.
// DEEPSIGHT_CHAOS_SETTLE=0s turns the pause off.
func Settle() time.Duration {
	v := strings.TrimSpace(os.Getenv("DEEPSIGHT_CHAOS_SETTLE"))
	if v == "" {
		return defaultSettle
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return defaultSettle
	}
	return d
}

// Paused reports whether faults must be withheld at now for a process that
// started at start. Local runs (not deployed by HVO) are never paused.
func Paused(start, now time.Time) bool {
	if !buildinfo.Managed() {
		return false
	}
	d := Settle()
	return d > 0 && now.Sub(start) < d
}

// FromRequest reads the browser's settings from its cookie.
func FromRequest(r *http.Request) Config {
	c, err := r.Cookie(cookieName)
	if err != nil || c.Value == "" {
		return Config{}
	}
	raw, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return Config{}
	}
	var cfg Config
	if json.Unmarshal(raw, &cfg) != nil {
		return Config{}
	}
	return cfg.Normalize()
}

// errorOptIn: latency may apply to a plain GET /demo, but a 5xx only when
// the request asks for it. Probes and release verification count any 5xx as
// an outage.
func errorOptIn(r *http.Request) bool {
	return r.URL.Query().Get("fail") == "1" || r.Header.Get("X-Chaos-Demo") == "1"
}

// Apply waits and/or answers 500, and reports what it did ("", "latency" or
// "error"). It does nothing while paused or off the target path.
func Apply(w http.ResponseWriter, r *http.Request, cfg Config, paused bool) string {
	if paused || !cfg.Active() || r.URL.Path != Target {
		return ""
	}
	applied := ""
	if cfg.LatencyMs > 0 {
		delay := cfg.LatencyMs
		if cfg.JitterMs > 0 {
			delay += rand.IntN(cfg.JitterMs + 1)
		}
		time.Sleep(min(time.Duration(delay)*time.Millisecond, maxSleep))
		applied = "latency"
	}
	if cfg.Error > 0 && errorOptIn(r) && rand.Float64() < cfg.Error {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Chaos", "error")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"injected failure","source":"deepsight chaos"}`))
		return "error"
	}
	if applied != "" {
		w.Header().Set("X-Chaos", applied)
	}
	return applied
}

// Controller serves /chaos for a process that started at Start.
type Controller struct{ Start time.Time }

// Paused reports whether faults are withheld right now.
func (c *Controller) Paused() bool { return Paused(c.Start, time.Now()) }

func (c *Controller) state() map[string]any {
	paused, resume := c.Paused(), 0
	if paused {
		if d := time.Until(c.Start.Add(Settle())); d > 0 {
			resume = int(d.Seconds())
		}
	}
	return map[string]any{"paused": paused, "resume_in_seconds": resume, "settle_seconds": int(Settle() / time.Second)}
}

// ServeHTTP reports (GET without settings) or stores (POST/GET with settings)
// this browser's configuration.
func (c *Controller) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !Enabled() {
		http.Error(w, "chaos injection is disabled", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet && r.FormValue("error") == "" && r.FormValue("latency") == "" && r.FormValue("jitter") == "" && r.FormValue("off") == "" {
		c.write(w, FromRequest(r))
		return
	}
	var cfg Config
	if off := r.FormValue("off"); off != "1" && off != "true" {
		cfg.Error, _ = strconv.ParseFloat(r.FormValue("error"), 64)
		cfg.LatencyMs, _ = strconv.Atoi(r.FormValue("latency"))
		cfg.JitterMs, _ = strconv.Atoi(r.FormValue("jitter"))
		cfg = cfg.Normalize()
	}
	raw, _ := json.Marshal(cfg)
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: base64.RawURLEncoding.EncodeToString(raw), Path: "/", MaxAge: cookieAge,
		HttpOnly: false, // the dashboard reads it to show the current settings
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
	})
	c.write(w, cfg)
}

func (c *Controller) write(w http.ResponseWriter, cfg Config) {
	out := c.state()
	out["chaos"], out["enabled"] = cfg, cfg.Active()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}
