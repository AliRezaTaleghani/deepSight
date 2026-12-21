package chaos

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func cookieFor(c Config) *http.Cookie {
	raw, _ := json.Marshal(c)
	return &http.Cookie{Name: cookieName, Value: base64.RawURLEncoding.EncodeToString(raw)}
}

func TestNormalizeAndCookie(t *testing.T) {
	c := Config{Error: 2, LatencyMs: 99_000, JitterMs: 99_000}.Normalize()
	if c.Error != 1 || c.LatencyMs != int(maxSleep/time.Millisecond) || c.JitterMs != 2000 {
		t.Fatalf("Normalize = %+v", c)
	}
	req := httptest.NewRequest(http.MethodGet, "/demo", nil)
	req.AddCookie(cookieFor(Config{Error: 1}))
	if FromRequest(req).Error != 1 {
		t.Fatal("cookie not read")
	}
}

func TestErrorsNeedOptInAndOnlyTouchDemo(t *testing.T) {
	rr := httptest.NewRecorder()
	if got := Apply(rr, httptest.NewRequest(http.MethodGet, "/demo", nil), Config{Error: 1}, false); got != "" || rr.Code != 200 {
		t.Fatalf("plain /demo failed: %q %d", got, rr.Code)
	}
	rr = httptest.NewRecorder()
	if got := Apply(rr, httptest.NewRequest(http.MethodGet, "/demo?fail=1", nil), Config{Error: 1}, false); got != "error" || rr.Code != 500 {
		t.Fatalf("opt-in error not injected: %q %d", got, rr.Code)
	}
	for _, p := range []string{"/", "/health", "/ready", "/api/radar", "/api/recent", "/metrics", "/events", "/chaos"} {
		rr = httptest.NewRecorder()
		if got := Apply(rr, httptest.NewRequest(http.MethodGet, p+"?fail=1", nil), Config{Error: 1}, false); got != "" {
			t.Fatalf("chaos touched %s", p)
		}
	}
	rr = httptest.NewRecorder()
	if got := Apply(rr, httptest.NewRequest(http.MethodGet, "/demo?fail=1", nil), Config{Error: 1}, true); got != "" {
		t.Fatal("paused chaos injected")
	}
}

func TestSettle(t *testing.T) {
	t.Setenv("HVO_RUM_TOKEN", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	if Paused(time.Now(), time.Now()) {
		t.Fatal("local run must not pause")
	}
	t.Setenv("HVO_RUM_TOKEN", "tok")
	t.Setenv("DEEPSIGHT_CHAOS_SETTLE", "10m")
	start := time.Now()
	if !Paused(start, start.Add(time.Minute)) || Paused(start, start.Add(11*time.Minute)) {
		t.Fatal("settle window wrong")
	}
}

func TestControllerSetsCookie(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/chaos", strings.NewReader("error=0.5&latency=250&jitter=50"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	(&Controller{Start: time.Now()}).ServeHTTP(rr, req)
	cs := rr.Result().Cookies()
	if rr.Code != 200 || len(cs) != 1 {
		t.Fatalf("status %d cookies %v", rr.Code, cs)
	}
	r2 := httptest.NewRequest(http.MethodGet, "/", nil)
	r2.AddCookie(cs[0])
	if got := FromRequest(r2); got.Error != 0.5 || got.LatencyMs != 250 || got.JitterMs != 50 {
		t.Fatalf("cookie = %+v", got)
	}
}
