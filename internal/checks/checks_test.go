package checks

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFromEnv(t *testing.T) {
	t.Setenv("DEEPSIGHT_CHECKS", "api=https://example.test/health,dup=https://example.test/health,bad,empty=")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("HVO_RUM_COLLECT_URL", "")
	ts := FromEnv("9999")
	if len(ts) != 2 || ts[0].Name != "self" || !strings.Contains(ts[0].URL, "9999") || ts[1].Name != "api" {
		t.Fatalf("targets = %+v", ts)
	}
}

func TestRunOnce(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer up.Close()
	c := &Checker{Targets: []Target{
		{Name: "http", URL: up.URL},
		{Name: "store-ok", Probe: func(context.Context) error { return nil }},
		{Name: "store-down", Probe: func(context.Context) error { return errors.New("refused") }},
	}}
	c.RunOnce(context.Background())
	got := c.Snapshot()
	if len(got) != 3 || !got[0].Up || got[0].Status != 200 || !got[1].Up || got[2].Up || got[2].Error != "refused" {
		t.Fatalf("results = %+v", got)
	}
}
