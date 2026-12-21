package stats

import "testing"

func TestBandsAndHeatmap(t *testing.T) {
	for ms, want := range map[int64]int{0: 0, 1: 0, 2: 1, 100: 5, 5000: 10, 5001: 11, 999999: 11} {
		if got := Band(ms); got != want {
			t.Errorf("Band(%d) = %d, want %d", ms, got, want)
		}
	}
	var w Window
	w.Record(3)
	w.Tick()
	w.Record(3)
	w.Record(7000)
	h := w.Heatmap()
	if h.Rows != Rows || h.Columns != Columns || len(h.Bands) != Rows || h.Max != 1 {
		t.Fatalf("heatmap shape = %+v", h)
	}
	// newest second is the last column
	if h.Values[1][Columns-1] != 1 || h.Values[11][Columns-1] != 1 || h.Values[1][Columns-2] != 1 {
		t.Fatalf("heatmap not chronological: %v", h.Values[1][Columns-3:])
	}
	c := w.Counts()
	if c[Columns-1] != 2 || c[Columns-2] != 1 || w.PerMinute() != 3 {
		t.Fatalf("counts = %v", c[Columns-3:])
	}
}

func TestSparkHeights(t *testing.T) {
	got := SparkHeights([]uint64{0, 5, 10})
	if got[0] != sparkMinHeight || got[1] != 60 || got[2] != 120 {
		t.Fatalf("SparkHeights = %v", got)
	}
}

func TestRingAndSLO(t *testing.T) {
	var r Ring
	for _, d := range []int64{1, 2, 3, 4, 5} {
		r.Add(Request{Route: "/health", Status: 200, DurationMs: d})
	}
	r.Add(Request{Route: "/events", Status: 200, DurationMs: 9000}) // long-lived: excluded
	r.Add(Request{Route: "/health", Status: 503, DurationMs: 100})
	slo := r.SLO(7)
	if slo.Count != 6 || slo.Errors != 1 || slo.P50Ms != 3 || slo.P95Ms != 100 || slo.MaxMs != 100 || slo.RequestsPerMin != 7 {
		t.Fatalf("SLO = %+v", slo)
	}
	if got := r.Snapshot(2); len(got) != 2 || got[0].DurationMs != 100 {
		t.Fatalf("Snapshot newest-first = %+v", got)
	}
	if Percentile(nil, 95) != 0 {
		t.Fatal("percentile of empty slice")
	}
	for i := 0; i < Capacity+5; i++ {
		r.Add(Request{Status: 200})
	}
	if len(r.Snapshot(0)) != Capacity {
		t.Fatal("ring must stay bounded")
	}
}
