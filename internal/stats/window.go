// Package stats keeps the in-memory traffic picture of one process: a
// 60-second window (request counts and latency bands per second) and a ring
// of recent requests with a small SLO summary. Memory stays flat no matter
// how long the process runs.
package stats

import (
	"context"
	"fmt"
	"sync"
	"time"
)

const (
	// Columns is the window length in seconds.
	Columns = 60
	// Rows is the number of latency bands.
	Rows = 12
)

// bandBounds is the inclusive upper bound (milliseconds) of each band.
// Anything slower falls into the final open-ended band.
var bandBounds = [...]int64{1, 5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000}

var bandLabels = func() []string {
	labels := make([]string, 0, Rows)
	for _, upper := range bandBounds {
		labels = append(labels, "≤"+formatBand(upper))
	}
	return append(labels, ">"+formatBand(bandBounds[len(bandBounds)-1]))
}()

// Window is the sliding 60-second request window.
type Window struct {
	mu      sync.Mutex
	counts  [Columns]uint64
	latency [Columns][Rows]uint32
	idx     int
}

// Run advances the window once a second until ctx ends.
func (w *Window) Run(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			w.Tick()
		}
	}
}

// Tick moves to the next second and clears it.
func (w *Window) Tick() {
	w.mu.Lock()
	w.idx = (w.idx + 1) % Columns
	w.counts[w.idx] = 0
	w.latency[w.idx] = [Rows]uint32{}
	w.mu.Unlock()
}

// Record adds one request to the current second. Count and latency band are
// updated under one lock, so the sparkline and the heatmap always agree.
func (w *Window) Record(durationMs int64) {
	w.mu.Lock()
	w.counts[w.idx]++
	if durationMs >= 0 {
		w.latency[w.idx][Band(durationMs)]++
	}
	w.mu.Unlock()
}

// PerMinute is the number of requests in the window.
func (w *Window) PerMinute() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	var sum uint64
	for _, v := range w.counts {
		sum += v
	}
	return sum
}

// Counts returns the per-second counts, oldest first.
func (w *Window) Counts() []uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]uint64, Columns)
	for i := range out {
		out[i] = w.counts[(w.idx+1+i)%Columns]
	}
	return out
}

// Band maps a duration to its latency band.
func Band(durationMs int64) int {
	for i, upper := range bandBounds {
		if durationMs <= upper {
			return i
		}
	}
	return Rows - 1
}

func formatBand(ms int64) string {
	if ms >= 1000 {
		return fmt.Sprintf("%gs", float64(ms)/1000)
	}
	return fmt.Sprintf("%dms", ms)
}

// Heatmap is the wire format of /api/heatmap and the live stream. Values is
// indexed [band][second], oldest second first.
type Heatmap struct {
	Columns       int        `json:"columns"`
	Rows          int        `json:"rows"`
	Bands         []string   `json:"bands"`
	Values        [][]uint32 `json:"values"`
	Max           uint32     `json:"max"`
	WindowSeconds int        `json:"window_seconds"`
	GeneratedAt   time.Time  `json:"generated_at"`
}

// Heatmap snapshots the latency bands, oldest second first.
func (w *Window) Heatmap() Heatmap {
	values := make([][]uint32, Rows)
	for r := range values {
		values[r] = make([]uint32, Columns)
	}
	var peak uint32
	w.mu.Lock()
	for c := 0; c < Columns; c++ {
		src := (w.idx + 1 + c) % Columns
		for r := 0; r < Rows; r++ {
			v := w.latency[src][r]
			values[r][c] = v
			peak = max(peak, v)
		}
	}
	w.mu.Unlock()
	return Heatmap{
		Columns: Columns, Rows: Rows, Bands: bandLabels, Values: values, Max: peak,
		WindowSeconds: Columns, GeneratedAt: time.Now().UTC(),
	}
}

const (
	sparkMaxHeight = 120.0
	sparkMinHeight = 2
)

// SparkHeights scales per-second counts to bar heights in pixels: the busiest
// second is sparkMaxHeight tall, and no bar is shorter than sparkMinHeight.
func SparkHeights(counts []uint64) []int {
	peak := uint64(1)
	for _, v := range counts {
		peak = max(peak, v)
	}
	scale := sparkMaxHeight / float64(peak)
	out := make([]int, len(counts))
	for i, v := range counts {
		out[i] = max(int(float64(v)*scale), sparkMinHeight)
	}
	return out
}
