package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/trace"
)

func TestRUMConfig(t *testing.T) {
	r := RUM{Token: `tok"</script><script>alert(1)</script>`, CollectTo: "https://api.nalyx.dev/rum", Script: "https://portal.nalyx.dev/hvo-rum.js"}
	js := string(r.ConfigJS())
	if !r.On() || strings.Contains(js, "</script>") || !strings.HasPrefix(js, "window.HVO_RUM = ") {
		t.Fatalf("config = %s", js)
	}
	if r.ScriptOrigin() != "https://portal.nalyx.dev" || r.CollectOrigin() != "https://api.nalyx.dev" {
		t.Fatal("origins")
	}
	r.Script = "javascript:alert(1)"
	if r.On() || strings.Contains(string(r.ConfigJS()), "HVO_RUM") {
		t.Fatal("non-https script accepted")
	}
}

func TestLogCarriesTraceID(t *testing.T) {
	var buf bytes.Buffer
	log := NewLogger(&buf)
	tid, _ := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	sid, _ := trace.SpanIDFromHex("00f067aa0ba902b7")
	ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{TraceID: tid, SpanID: sid, TraceFlags: trace.FlagsSampled}))
	log.InfoContext(ctx, "request", "status", 200)
	log.Info("no trace")
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	var first, second map[string]any
	_ = json.Unmarshal([]byte(lines[0]), &first)
	_ = json.Unmarshal([]byte(lines[1]), &second)
	if first["trace_id"] != tid.String() || first["span_id"] != sid.String() {
		t.Fatalf("line = %s", lines[0])
	}
	if _, ok := second["trace_id"]; ok {
		t.Fatal("trace_id outside a trace")
	}
	if TraceID(ctx) != tid.String() || TraceID(context.Background()) != "" {
		t.Fatal("TraceID")
	}
}

func TestRecordVitals(t *testing.T) {
	if n := RecordVitals(map[string]float64{"LCP": 1200, "CLS": 0.05, "INP": -1, "LCP2": 5, "TTFB": 70000}); n != 2 {
		t.Fatalf("kept %d, want 2", n)
	}
}
