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
	if rr := do(h, http.MethodGet, "/", nil); rr.Code != 200 || rr.Header().Get("Connection") != "close" {
		t.Fatalf("a visitor during the handover got %d", rr.Code)
	}
	if do(h, http.MethodGet, "/health", nil).Code != 200 || do(h, http.MethodGet, "/ready", nil).Code != 503 {
		t.Fatal("drain behaviour")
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

func TestRoutes(t *testing.T) {
	s, _ := testServer(t)
	h := s.Handler()
	for _, p := range []string{"/health", "/ready", "/whoami", "/metrics", "/api/build", "/api/heatmap", "/api/recent", "/api/checks", "/demo", "/chaos", "/rum-config.js"} {
		if rr := do(h, http.MethodGet, p, nil); rr.Code != 200 {
			t.Errorf("%s: %d", p, rr.Code)
		}
	}
	// Retired: duplicates of /api/build and /metrics, probe-testing switches,
	// the profiler, and browser vitals (HVO collects page timings itself).
	for _, p := range []string{"/version", "/build", "/metrics-plain", "/toggle-ready", "/debug/pprof/", "/api/vitals"} {
		if rr := do(h, http.MethodGet, p, nil); rr.Code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", p, rr.Code)
		}
	}
	if do(h, http.MethodGet, "/ready?status=503", nil).Code != 200 {
		t.Error("/ready must ignore test parameters")
	}
}

func TestVisitorAddressStaysPrivate(t *testing.T) {
	s, logs := testServer(t)
	h := s.Handler()
	for _, ip := range []string{"203.0.113.77", "2001:db8:1:2::99", "::ffff:198.51.100.5", "nonsense-77"} {
		do(h, http.MethodGet, "/demo", map[string]string{"X-Forwarded-For": ip})
	}
	do(h, http.MethodGet, "/demo", map[string]string{"X-Forwarded-For": "10.244.1.71", "Cf-Connecting-Ip": "192.0.2.44"})
	out := do(h, http.MethodGet, "/api/recent", nil).Body.String() + do(h, http.MethodGet, "/", nil).Body.String() + logs.String()
	for _, bad := range []string{"203.0.113.77", "2001:db8:1:2", "198.51.100.5", "nonsense-77", "192.0.2.44", "10.244.1"} {
		if strings.Contains(out, bad) {
			t.Errorf("%s is shown or logged", bad)
		}
	}
	for _, want := range []string{"203.0.113.0/24", "2001:db8:1::/48", "198.51.100.0/24", "192.0.2.0/24"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s", want)
		}
	}
}

func TestPanicIsOneTracedErrorLine(t *testing.T) {
	s, logs := testServer(t)
	h := s.instrument(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))
	if rr := do(h, http.MethodGet, "/demo", nil); rr.Code != 500 {
		t.Fatalf("status %d", rr.Code)
	}
	var found bool
	for _, line := range strings.Split(logs.String(), "\n") {
		found = found || strings.Contains(line, `"msg":"panic"`) && strings.Contains(line, `"error":"boom"`) && strings.Contains(line, "web_test.go")
	}
	if !found {
		t.Fatalf("log = %s", logs.String())
	}
}
