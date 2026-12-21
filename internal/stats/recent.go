package stats

import (
	"slices"
	"sync"
	"time"
)

// Capacity is the number of requests the ring keeps.
const Capacity = 200

// Request is one entry of the recent-requests ring.
type Request struct {
	Time       time.Time `json:"time"`
	Method     string    `json:"method"`
	Path       string    `json:"path"`
	Route      string    `json:"route"`
	Status     int       `json:"status"`
	DurationMs int64     `json:"duration_ms"`
	ClientIP   string    `json:"client_ip,omitempty"`
	UserAgent  string    `json:"user_agent,omitempty"`
	Chaos      string    `json:"chaos,omitempty"`
	TraceID    string    `json:"trace_id,omitempty"`
}

// SLO summarises the ring.
type SLO struct {
	Window         int     `json:"window"`
	Count          int     `json:"count"`
	Errors         int     `json:"errors"`
	ErrorRate      float64 `json:"error_rate"`
	P50Ms          int64   `json:"p50_ms"`
	P95Ms          int64   `json:"p95_ms"`
	P99Ms          int64   `json:"p99_ms"`
	AvgMs          float64 `json:"avg_ms"`
	MaxMs          int64   `json:"max_ms"`
	RequestsPerMin uint64  `json:"requests_per_min"`
}

// Ring holds the most recent requests.
type Ring struct {
	mu   sync.Mutex
	buf  [Capacity]Request
	next int
	n    int
}

// Add stores one request, overwriting the oldest when full.
func (r *Ring) Add(req Request) {
	r.mu.Lock()
	r.buf[r.next] = req
	r.next = (r.next + 1) % Capacity
	r.n = min(r.n+1, Capacity)
	r.mu.Unlock()
}

// Snapshot returns up to limit requests, newest first (limit <= 0: all).
func (r *Ring) Snapshot(limit int) []Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	if limit <= 0 || limit > r.n {
		limit = r.n
	}
	out := make([]Request, 0, limit)
	for i := 0; i < limit; i++ {
		out = append(out, r.buf[(r.next-1-i+2*Capacity)%Capacity])
	}
	return out
}

// SLO summarises the ring. Long-lived streams, static files and anything
// over a minute are left out: they would only distort the percentiles.
func (r *Ring) SLO(perMinute uint64) SLO {
	entries := r.Snapshot(0)
	sum := SLO{Window: len(entries), RequestsPerMin: perMinute}
	durations := make([]int64, 0, len(entries))
	var total int64
	for _, e := range entries {
		if e.Status == 0 || e.Route == "/events" || e.Route == "/static/*" || e.DurationMs > 60_000 {
			continue
		}
		sum.Count++
		total += e.DurationMs
		sum.MaxMs = max(sum.MaxMs, e.DurationMs)
		if e.Status >= 500 {
			sum.Errors++
		}
		durations = append(durations, e.DurationMs)
	}
	if sum.Count == 0 {
		return sum
	}
	slices.Sort(durations)
	sum.ErrorRate = float64(sum.Errors) / float64(sum.Count)
	sum.AvgMs = float64(total) / float64(sum.Count)
	sum.P50Ms = Percentile(durations, 50)
	sum.P95Ms = Percentile(durations, 95)
	sum.P99Ms = Percentile(durations, 99)
	return sum
}

// Percentile uses the nearest-rank method on a sorted slice.
func Percentile(sorted []int64, p float64) int64 {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(float64(len(sorted))*p/100.0 + 0.999999)
	rank = min(max(rank, 1), len(sorted))
	return sorted[rank-1]
}
