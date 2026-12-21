package telemetry

import (
	"math"

	"github.com/prometheus/client_golang/prometheus"
)

// Prometheus collectors. Labels stay low-cardinality: method, normalised
// route, status, a fixed project list, cache result.
var (
	HTTPRequests = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "deepsight_http_requests_total",
		Help: "HTTP requests by method, route and status code",
	}, []string{"method", "route", "status"})

	HTTPDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "deepsight_http_request_duration_seconds",
		Help:    "HTTP request latency by method and route",
		Buckets: []float64{0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
	}, []string{"method", "route"})

	HTTPInFlight = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "deepsight_http_in_flight_requests",
		Help: "Requests currently being served",
	})

	CheckUp = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "deepsight_dependency_up",
		Help: "1 when the dependency check succeeded, 0 otherwise",
	}, []string{"name"})

	CheckLatency = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "deepsight_dependency_latency_ms",
		Help: "Last measured latency of a dependency check",
	}, []string{"name"})

	BuildInfo = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "deepsight_build_info",
		Help: "Always 1; labels carry the running version, commit and environment",
	}, []string{"version", "commit", "environment"})

	RadarLookups = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "deepsight_radar_lookups_total",
		Help: "Release radar lookups by project and result (hit, miss, stale, error)",
	}, []string{"project", "result"})

	RadarUpstream = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "deepsight_radar_upstream_seconds",
		Help:    "Time spent asking the upstream on a cache miss",
		Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5},
	}, []string{"project"})

	WebVitalMs = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "deepsight_web_vital_ms",
		Help:    "Browser-reported timing in milliseconds by vital (LCP, FCP, TTFB, INP)",
		Buckets: []float64{50, 100, 200, 400, 800, 1200, 1800, 2500, 4000, 6000, 10000},
	}, []string{"name"})

	WebVitalCLS = prometheus.NewHistogram(prometheus.HistogramOpts{
		Name:    "deepsight_web_vital_cls",
		Help:    "Browser-reported cumulative layout shift (unitless)",
		Buckets: []float64{0.01, 0.025, 0.05, 0.1, 0.15, 0.25, 0.5, 1},
	})

	// Deprecated, kept so existing dashboards keep working.
	LegacyRequests = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "requests_total",
		Help: "Deprecated: use deepsight_http_requests_total. Total number of HTTP requests",
	})
	LegacyLastMs = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "last_request_ms",
		Help: "Deprecated: use deepsight_http_request_duration_seconds. Last request duration in milliseconds",
	})
)

// Register adds every collector to reg.
func Register(reg prometheus.Registerer) {
	reg.MustRegister(HTTPRequests, HTTPDuration, HTTPInFlight, CheckUp, CheckLatency, BuildInfo,
		RadarLookups, RadarUpstream, WebVitalMs, WebVitalCLS, LegacyRequests, LegacyLastMs)
}

// RecordVitals observes the accepted browser vitals and returns how many it
// kept. Unknown names, NaN/Inf, negative and absurd values are dropped.
func RecordVitals(m map[string]float64) int {
	n := 0
	for name, v := range m {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			continue
		}
		switch name {
		case "LCP", "FCP", "TTFB", "INP":
			if v > 60_000 {
				continue
			}
			WebVitalMs.WithLabelValues(name).Observe(v)
		case "CLS":
			if v > 10 {
				continue
			}
			WebVitalCLS.Observe(v)
		default:
			continue
		}
		n++
	}
	return n
}
