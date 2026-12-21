// Package radar is the release radar: the latest release of a fixed set of
// open-source projects, read from public upstreams and cached in the
// key-value store. GitHub allows 60 anonymous calls an hour, so the cache is
// what keeps the panel working; a last-known copy covers upstream outages.
//
// One lookup is one trace: a span per project, the store's GET/SET spans,
// and on a miss the outbound HTTP call to the upstream.
package radar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"golang.org/x/sync/singleflight"

	"github.com/alirezataleghani/deepsight/internal/kv"
	"github.com/alirezataleghani/deepsight/internal/telemetry"
)

const (
	keyPrefix   = "deepsight:radar:v1:"
	coldKey     = keyPrefix + "cold"
	staleTTL    = 24 * time.Hour
	coldCooling = time.Minute
	maxBody     = 2 << 20
)

// Result values of one lookup.
const (
	Hit   = "hit"   // served from the cache
	Miss  = "miss"  // fetched from the upstream, now cached
	Stale = "stale" // upstream failed; last-known copy served
	Error = "error" // upstream failed and nothing was cached
)

// ErrCooling is returned by Cold when the cache was cleared under a minute ago.
var ErrCooling = errors.New("the cache was cleared less than a minute ago")

// Project is one tracked project.
type Project struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Repo   string `json:"repo,omitempty"` // owner/name on GitHub; empty for Go
	Source string `json:"source"`
}

// Projects is the fixed list. It never comes from a request, so the radar
// cannot be pointed at arbitrary URLs.
var Projects = []Project{
	{ID: "go", Name: "Go", Source: "go.dev"},
	{ID: "kubernetes", Name: "Kubernetes", Repo: "kubernetes/kubernetes", Source: "github.com"},
	{ID: "valkey", Name: "Valkey", Repo: "valkey-io/valkey", Source: "github.com"},
	{ID: "otel-collector", Name: "OpenTelemetry Collector", Repo: "open-telemetry/opentelemetry-collector-releases", Source: "github.com"},
	{ID: "argo-cd", Name: "Argo CD", Repo: "argoproj/argo-cd", Source: "github.com"},
}

// Release is what the upstream said.
type Release struct {
	Version   string    `json:"version"`
	URL       string    `json:"url"`
	Published time.Time `json:"published,omitzero"`
	FetchedAt time.Time `json:"fetched_at"`
}

// Entry is one row of the panel.
type Entry struct {
	Project
	Release
	Result    string `json:"result"`
	LatencyMs int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
}

// Radar looks releases up through the cache.
type Radar struct {
	Store kv.Store
	TTL   time.Duration
	// GitHubAPI and GoDL are the upstream bases (tests point them at fakes).
	GitHubAPI string
	GoDL      string

	client *http.Client
	group  singleflight.Group
	once   sync.Once
}

// New returns a radar with the public upstreams and a ttl cache.
func New(store kv.Store, ttl time.Duration) *Radar {
	return &Radar{Store: store, TTL: ttl, GitHubAPI: "https://api.github.com", GoDL: "https://go.dev/dl/?mode=json"}
}

func (r *Radar) http() *http.Client {
	r.once.Do(func() { r.client = telemetry.Client(&http.Client{Timeout: 5 * time.Second}) })
	return r.client
}

// Lookup resolves every project in parallel.
func (r *Radar) Lookup(ctx context.Context) []Entry {
	ctx, span := otel.Tracer("deepsight/radar").Start(ctx, "radar.lookup")
	defer span.End()
	out := make([]Entry, len(Projects))
	var wg sync.WaitGroup
	for i, p := range Projects {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = r.one(ctx, p)
		}()
	}
	wg.Wait()
	hits := 0
	for _, e := range out {
		if e.Result == Hit {
			hits++
		}
	}
	span.SetAttributes(attribute.Int("radar.projects", len(out)), attribute.Int("radar.hits", hits))
	return out
}

func (r *Radar) one(ctx context.Context, p Project) (e Entry) {
	ctx, span := otel.Tracer("deepsight/radar").Start(ctx, "radar "+p.ID)
	start := time.Now()
	defer func() {
		e.LatencyMs = time.Since(start).Milliseconds()
		span.SetAttributes(attribute.String("radar.project", p.ID), attribute.String("cache.result", e.Result))
		if e.Error != "" {
			span.SetStatus(codes.Error, e.Error)
		}
		span.End()
		telemetry.RadarLookups.WithLabelValues(p.ID, e.Result).Inc()
	}()
	e.Project = p

	if rel, ok := r.cached(ctx, keyPrefix+p.ID); ok {
		e.Release, e.Result = rel, Hit
		return e
	}
	// One upstream call per project at a time, however many visitors miss.
	v, err, _ := r.group.Do(p.ID, func() (any, error) {
		t := time.Now()
		rel, err := r.fetch(context.WithoutCancel(ctx), p)
		telemetry.RadarUpstream.WithLabelValues(p.ID).Observe(time.Since(t).Seconds())
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal(rel)
		_ = r.Store.Set(ctx, keyPrefix+p.ID, string(b), r.TTL)
		_ = r.Store.Set(ctx, keyPrefix+p.ID+":stale", string(b), staleTTL)
		return rel, nil
	})
	if err == nil {
		e.Release, e.Result = v.(Release), Miss
		return e
	}
	e.Error = err.Error()
	if rel, ok := r.cached(ctx, keyPrefix+p.ID+":stale"); ok {
		e.Release, e.Result = rel, Stale
		return e
	}
	e.Result = Error
	return e
}

// cached reads a release from the store. A store error counts as a miss: the
// panel keeps working (slower) when the store is down.
func (r *Radar) cached(ctx context.Context, key string) (Release, bool) {
	s, ok, err := r.Store.Get(ctx, key)
	if err != nil || !ok {
		return Release{}, false
	}
	var rel Release
	if json.Unmarshal([]byte(s), &rel) != nil {
		return Release{}, false
	}
	return rel, true
}

// Cold drops the fresh copies, so the next lookup goes upstream. At most once
// a minute for everyone: each cold lookup spends GitHub's hourly allowance.
func (r *Radar) Cold(ctx context.Context) error {
	ok, err := r.Store.SetNX(ctx, coldKey, "1", coldCooling)
	if err != nil {
		return err
	}
	if !ok {
		return ErrCooling
	}
	keys := make([]string, 0, len(Projects))
	for _, p := range Projects {
		keys = append(keys, keyPrefix+p.ID)
	}
	return r.Store.Del(ctx, keys...)
}

func (r *Radar) fetch(ctx context.Context, p Project) (Release, error) {
	if p.Repo == "" {
		return r.fetchGo(ctx)
	}
	var gh struct {
		TagName     string    `json:"tag_name"`
		HTMLURL     string    `json:"html_url"`
		PublishedAt time.Time `json:"published_at"`
	}
	if err := r.getJSON(ctx, r.GitHubAPI+"/repos/"+p.Repo+"/releases/latest", &gh); err != nil {
		return Release{}, err
	}
	if gh.TagName == "" {
		return Release{}, errors.New("upstream returned no release")
	}
	return Release{Version: gh.TagName, URL: gh.HTMLURL, Published: gh.PublishedAt, FetchedAt: time.Now().UTC()}, nil
}

func (r *Radar) fetchGo(ctx context.Context) (Release, error) {
	var dl []struct {
		Version string `json:"version"`
		Stable  bool   `json:"stable"`
	}
	if err := r.getJSON(ctx, r.GoDL, &dl); err != nil {
		return Release{}, err
	}
	for _, d := range dl {
		if d.Stable {
			return Release{Version: d.Version, URL: "https://go.dev/doc/devel/release", FetchedAt: time.Now().UTC()}, nil
		}
	}
	return Release{}, errors.New("upstream listed no stable release")
}

func (r *Radar) getJSON(ctx context.Context, url string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "deepsight-release-radar")
	resp, err := r.http().Do(req)
	if err != nil {
		return fmt.Errorf("upstream unreachable: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
			return fmt.Errorf("upstream rate limit reached (HTTP %d)", resp.StatusCode)
		}
		return fmt.Errorf("upstream answered HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(v)
}
