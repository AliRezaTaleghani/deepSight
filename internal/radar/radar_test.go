package radar

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alirezataleghani/deepsight/internal/kv"
)

// fakeUpstreams answers like api.github.com and go.dev/dl.
func fakeUpstreams(t *testing.T, fail *atomic.Bool, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if fail.Load() {
			w.WriteHeader(http.StatusForbidden) // what GitHub answers when the hourly allowance is spent
			return
		}
		if r.URL.Path == "/dl" {
			_, _ = w.Write([]byte(`[{"version":"go1.27rc1","stable":false},{"version":"go1.26.3","stable":true}]`))
			return
		}
		repo := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/repos/"), "/releases/latest")
		_, _ = w.Write([]byte(`{"tag_name":"v1.2.3","html_url":"https://github.com/` + repo + `/releases/tag/v1.2.3","published_at":"2026-12-01T10:00:00Z"}`))
	}))
	t.Cleanup(ts.Close)
	return ts
}

func newRadar(t *testing.T, fail *atomic.Bool, calls *atomic.Int32) *Radar {
	ts := fakeUpstreams(t, fail, calls)
	r := New(kv.NewMemory(), time.Minute)
	r.GitHubAPI, r.GoDL = ts.URL, ts.URL+"/dl"
	return r
}

func results(es []Entry) map[string]string {
	out := map[string]string{}
	for _, e := range es {
		out[e.ID] = e.Result
	}
	return out
}

func TestMissThenHit(t *testing.T) {
	var fail atomic.Bool
	var calls atomic.Int32
	r := newRadar(t, &fail, &calls)
	ctx := context.Background()

	first := r.Lookup(ctx)
	for _, e := range first {
		if e.Result != Miss || e.Version == "" {
			t.Fatalf("first lookup %s = %+v", e.ID, e)
		}
	}
	if first[0].ID != "go" || first[0].Version != "go1.26.3" {
		t.Fatalf("Go must be the newest stable release: %+v", first[0])
	}
	if int(calls.Load()) != len(Projects) {
		t.Fatalf("upstream calls = %d, want %d", calls.Load(), len(Projects))
	}
	for id, res := range results(r.Lookup(ctx)) {
		if res != Hit {
			t.Fatalf("second lookup %s = %s, want hit", id, res)
		}
	}
	if int(calls.Load()) != len(Projects) {
		t.Fatal("a cache hit went upstream")
	}
}

func TestStaleCoversUpstreamFailure(t *testing.T) {
	var fail atomic.Bool
	var calls atomic.Int32
	r := newRadar(t, &fail, &calls)
	ctx := context.Background()
	r.Lookup(ctx)

	if err := r.Cold(ctx); err != nil {
		t.Fatal(err)
	}
	fail.Store(true)
	for _, e := range r.Lookup(ctx) {
		if e.Result != Stale || e.Version == "" || !strings.Contains(e.Error, "rate limit") {
			t.Fatalf("%s = %+v, want stale copy with the reason", e.ID, e)
		}
	}
}

func TestNothingCachedIsError(t *testing.T) {
	var fail atomic.Bool
	var calls atomic.Int32
	fail.Store(true)
	r := newRadar(t, &fail, &calls)
	for _, e := range r.Lookup(context.Background()) {
		if e.Result != Error || e.Error == "" {
			t.Fatalf("%s = %+v", e.ID, e)
		}
	}
}

func TestColdCoolsDown(t *testing.T) {
	var fail atomic.Bool
	var calls atomic.Int32
	r := newRadar(t, &fail, &calls)
	ctx := context.Background()
	if err := r.Cold(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.Cold(ctx); err != ErrCooling {
		t.Fatalf("second Cold = %v, want ErrCooling", err)
	}
}
