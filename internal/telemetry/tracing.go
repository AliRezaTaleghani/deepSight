// Package telemetry is deepSight's side of HVO's visibility: traces, JSON
// logs that carry the trace ID, Prometheus metrics, and the browser
// telemetry config. HVO switches it on through environment variables
// (OTEL_*, HVO_RUM_*); outside HVO all of it stays off and the app still runs.
package telemetry

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// Tracing exports spans when HVO sets OTEL_EXPORTER_OTLP_ENDPOINT. Service
// name, environment and version come from OTEL_SERVICE_NAME and
// OTEL_RESOURCE_ATTRIBUTES. The propagator is always set, so an incoming
// browser traceparent is honoured either way. It returns a shutdown func.
func Tracing(ctx context.Context) func() {
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == "" {
		return func() {}
	}
	exp, err := otlptracehttp.New(ctx)
	if err != nil {
		slog.Warn("tracing off", "error", err)
		return func() {}
	}
	res, _ := resource.New(ctx, resource.WithFromEnv(), resource.WithTelemetrySDK())
	tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exp), sdktrace.WithResource(res))
	otel.SetTracerProvider(tp)
	return func() { _ = tp.Shutdown(context.Background()) }
}

// Traced wraps h in one server span per request, named by route (a scanner's
// made-up paths share one name), except for the paths in
// skip (probes, metrics, streams, assets), which would only add noise.
func Traced(h http.Handler, route func(string) string, skip ...string) http.Handler {
	return otelhttp.NewHandler(h, "http",
		otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string { return r.Method + " " + route(r.URL.Path) }),
		otelhttp.WithFilter(func(r *http.Request) bool {
			for _, p := range skip {
				if r.URL.Path == p || strings.HasPrefix(r.URL.Path, p+"/") {
					return false
				}
			}
			return true
		}))
}

// Client is an HTTP client whose outbound calls become child spans and carry
// the trace on to the upstream.
func Client(base *http.Client) *http.Client {
	c := *base
	t := c.Transport
	if t == nil {
		t = http.DefaultTransport
	}
	c.Transport = otelhttp.NewTransport(t)
	return &c
}

// TraceID is the current trace ID, or "" outside a sampled trace.
func TraceID(ctx context.Context) string {
	sc := trace.SpanContextFromContext(ctx)
	if !sc.HasTraceID() {
		return ""
	}
	return sc.TraceID().String()
}
