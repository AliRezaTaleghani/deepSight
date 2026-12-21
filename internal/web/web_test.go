package web

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/alirezataleghani/deepsight/internal/kv"
	"github.com/alirezataleghani/deepsight/internal/radar"
	"github.com/alirezataleghani/deepsight/internal/telemetry"
)

func testServer(t *testing.T) (*Server, *bytes.Buffer) {
	t.Helper()
	t.Setenv("HVO_RUM_TOKEN", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	telemetry.Tracing(t.Context()) // propagator only: honours an incoming traceparent
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/dl" {
			_, _ = w.Write([]byte(`[{"version":"go1.26.3","stable":true}]`))
			return
		}
		_, _ = w.Write([]byte(`{"tag_name":"v1.0.0","html_url":"https://github.com/x/y","published_at":"2026-12-01T00:00:00Z"}`))
	}))
	t.Cleanup(up.Close)
	store := kv.NewMemory()
	rd := radar.New(store, time.Minute)
	rd.GitHubAPI, rd.GoDL = up.URL, up.URL+"/dl"
	var logs bytes.Buffer
	return New(Config{Store: store, Radar: rd, Log: telemetry.NewLogger(&logs)}), &logs
}

func do(h http.Handler, method, path string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestDashboardRendersAndCountsViews(t *testing.T) {
	s, _ := testServer(t)
	h := s.Handler()
	do(h, http.MethodGet, "/", nil)
	rr := do(h, http.MethodGet, "/", nil)
	if rr.Code != 200 {
		t.Fatalf("status %d: %.300s", rr.Code, rr.Body.String())
	}
	body := rr.Body.String()
	for _, want := range []string{"</html>", "Recent requests", "Release radar", "Latency heatmap", "Chaos", "p95", `<span id="visits">2</span>`, "/static/app.js", "/static/radar.js"} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard missing %q", want)
		}
	}
	if do(h, http.MethodGet, "/nope", nil).Code != http.StatusNotFound {
		t.Error("unknown path must be 404")
	}
}

// The page runs no inline script, so the policy can forbid it.
func TestNoInlineScript(t *testing.T) {
	s, _ := testServer(t)
	rr := do(s.Handler(), http.MethodGet, "/", nil)
	if strings.Contains(rr.Body.String(), "<script>") || regexp.MustCompile(` on[a-z]+="`).MatchString(rr.Body.String()) {
		t.Fatal("inline script or handler on the page")
	}
	csp := rr.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self';") || strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
		t.Fatalf("CSP = %s", csp)
	}
	_ = fs.WalkDir(assets, "static", func(p string, d fs.DirEntry, _ error) error {
		if strings.HasSuffix(p, ".js") && do(s.Handler(), http.MethodGet, "/"+p, nil).Code != 200 {
			t.Errorf("%s not served", p)
		}
		return nil
	})
}

func TestRUMPolicyAndConfig(t *testing.T) {
	s, _ := testServer(t)
	s.RUM = telemetry.RUM{Token: "t", CollectTo: "https://api.example.test/rum", Script: "https://portal.example.test/hvo-rum.js"}
	rr := do(s.Handler(), http.MethodGet, "/", nil)
	csp := rr.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self' https://portal.example.test;") || !strings.Contains(csp, "https://api.example.test") {
		t.Fatalf("CSP = %s", csp)
	}
	if !strings.Contains(rr.Body.String(), `<script src="https://portal.example.test/hvo-rum.js" defer>`) {
		t.Fatal("RUM script missing")
	}
	cfg := do(s.Handler(), http.MethodGet, "/rum-config.js", nil)
	if !strings.HasPrefix(cfg.Body.String(), "window.HVO_RUM = ") || !strings.HasPrefix(cfg.Header().Get("Content-Type"), "text/javascript") {
		t.Fatalf("config = %s", cfg.Body.String())
	}
}

// A browser request's trace continues into the lookup, its log line and
// the recent-requests ring: that is the thread HVO follows end to end.
func TestRadarCarriesTheBrowserTrace(t *testing.T) {
	s, logs := testServer(t)
	h := s.Handler()
	const tid = "4bf92f3577b34da6a3ce929d0e0e4736"
	tp := map[string]string{"traceparent": "00-" + tid + "-00f067aa0ba902b7-01"}

	var first struct {
		Store    string        `json:"store"`
		TraceID  string        `json:"trace_id"`
		Projects []radar.Entry `json:"projects"`
	}
	_ = json.Unmarshal(do(h, http.MethodGet, "/api/radar", tp).Body.Bytes(), &first)
	if first.TraceID != tid || first.Store != "memory" || len(first.Projects) != len(radar.Projects) || first.Projects[0].Result != radar.Miss {
		t.Fatalf("first lookup = %+v", first)
	}
	if !strings.Contains(logs.String(), `"trace_id":"`+tid+`"`) || !strings.Contains(logs.String(), `"path":"/api/radar"`) {
		t.Fatalf("log line without the trace: %s", logs.String())
	}
	if got := s.recent.Snapshot(1)[0]; got.TraceID != tid || got.Route != "/api/radar" {
		t.Fatalf("ring entry = %+v", got)
	}
	var second struct{ Projects []radar.Entry }
	_ = json.Unmarshal(do(h, http.MethodGet, "/api/radar", nil).Body.Bytes(), &second)
	if second.Projects[0].Result != radar.Hit {
		t.Fatalf("second lookup = %+v", second.Projects[0])
	}

	if rr := do(h, http.MethodPost, "/api/radar/cold", nil); rr.Code != 200 {
		t.Fatalf("cold = %d", rr.Code)
	}
	if rr := do(h, http.MethodPost, "/api/radar/cold", nil); rr.Code != http.StatusTooManyRequests || rr.Header().Get("Retry-After") == "" {
		t.Fatalf("second cold = %d", rr.Code)
	}
	if do(h, http.MethodGet, "/api/radar/cold", nil).Code != http.StatusMethodNotAllowed {
		t.Fatal("cold must be POST only")
	}
}

func TestSecurityHeadersDrainAndProbes(t *testing.T) {
	s, logs := testServer(t)
	h := s.Handler()
	rr := do(h, http.MethodGet, "/health", nil)
	for _, k := range []string{"Content-Security-Policy", "X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy", "Strict-Transport-Security"} {
		if rr.Header().Get(k) == "" {
			t.Errorf("missing %s", k)
		}
	}
	if strings.Contains(logs.String(), "/health") {
		t.Error("probes must not be logged")
	}
	if s.RequestsPerMinute() == 0 {
		t.Error("request not counted")
	}
	s.Drain()
	if do(h, http.MethodGet, "/", nil).Code != 503 || do(h, http.MethodGet, "/health", nil).Code != 200 || do(h, http.MethodGet, "/ready", nil).Code != 503 {
		t.Fatal("drain behaviour")
	}
}

func TestTestEndpointGating(t *testing.T) {
	s, _ := testServer(t)
	if do(s.Handler(), http.MethodGet, "/toggle-ready", nil).Code != http.StatusForbidden {
		t.Fatal("toggle must be off by default")
	}
	s.TestEndpoints = true
	h := s.Handler()
	if do(h, http.MethodGet, "/toggle-ready?set=false", nil).Code != 200 || do(h, http.MethodGet, "/ready", nil).Code != 503 {
		t.Fatal("toggle off")
	}
	if do(h, http.MethodGet, "/toggle-ready?set=true", nil).Code != 200 || do(h, http.MethodGet, "/ready", nil).Code != 200 {
		t.Fatal("toggle on")
	}
}

func TestDeprecatedRoutes(t *testing.T) {
	s, _ := testServer(t)
	h := s.Handler()
	for path, succ := range map[string]string{"/build": "/api/build", "/metrics-plain": "/metrics"} {
		rr := do(h, http.MethodGet, path, nil)
		if rr.Code != 200 || rr.Header().Get("Deprecation") != "true" || rr.Header().Get("Link") != "<"+succ+`>; rel="successor-version"` {
			t.Errorf("%s: %d %v", path, rr.Code, rr.Header())
		}
	}
	for _, p := range []string{"/api/build", "/version", "/api/heatmap", "/api/recent", "/api/checks", "/whoami", "/demo"} {
		rr := do(h, http.MethodGet, p, nil)
		if rr.Code != 200 || rr.Header().Get("Deprecation") != "" {
			t.Errorf("%s: %d", p, rr.Code)
		}
	}
}

func TestChaosNeverBreaksTheDashboard(t *testing.T) {
	s, _ := testServer(t)
	h := s.Handler()
	set := do(h, http.MethodPost, "/chaos?error=1", nil)
	cookie := set.Result().Cookies()[0]
	send := func(p string) int {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.AddCookie(cookie)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr.Code
	}
	if send("/") != 200 || send("/api/radar") != 200 || send("/demo") != 200 || send("/demo?fail=1") != 500 {
		t.Fatal("chaos scope")
	}
}

func TestVitals(t *testing.T) {
	s, _ := testServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/vitals", strings.NewReader(`{"metrics":{"LCP":900}}`))
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusNoContent || do(s.Handler(), http.MethodGet, "/api/vitals", nil).Code != http.StatusMethodNotAllowed {
		t.Fatal("vitals")
	}
}
