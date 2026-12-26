# deepSight

A small Go web app that shows what a platform sees: uptime, traffic, latency, releases, dependencies and traces. It runs anywhere, and on [HVO](https://portal.nalyx.dev) it lights up end to end: one click in the browser becomes one trace through the server, the Valkey cache and the upstream call, with session replay and log lines linked to it.

## Features

- **Dashboard** `/`: uptime, requests, page views, host, memory, release card, p50/p95/p99 and error rate, a 60-second sparkline, a latency heatmap, the release radar, recent requests (with trace IDs), dependency checks, and chaos and traffic controls.
- **Release radar** `/api/radar`: the latest release of Go, Kubernetes, Valkey, the OpenTelemetry Collector and Argo CD. GitHub allows 60 anonymous calls an hour, so answers are cached (10 minutes by default) and a last-known copy covers upstream outages. Each row says whether it was a cache **hit**, a **miss** (fetched, now cached), **stale** or an **error**. `POST /api/radar/cold` clears the cache, at most once a minute, to show the miss path.
- **Health** `/health`, **readiness** `/ready` (503 while draining; visitors still get answers until the process ends), **release info** `/api/build`, **request echo** `/whoami` (allow-listed headers only).
- **Metrics** `/metrics` (Prometheus): per-route requests and latency, in-flight requests, dependency status, radar lookups by result, upstream time, plus the Go runtime and process metrics.
- **Recent traffic** `/api/recent?limit=50`, **heatmap** `/api/heatmap`, **live stream** `/events`.
- **Chaos and traffic** `/chaos` with the `/demo?fail=1` target: opt-in, cookie-scoped latency and errors, and a button that sends steady traffic (up to 50 req/s for up to 5 minutes) from your browser to `/demo`. Only `/demo` is affected, errors need `fail=1`, and faults stay paused for the first 10 minutes of an HVO-managed process so a demo cannot fail release verification.

## Visibility on HVO

`hvo.yaml` asks for browser telemetry, session replay and a Valkey cache. HVO injects the rest; nothing here is tenant-specific.

| Signal | How |
| --- | --- |
| Traces | OpenTelemetry, on when `OTEL_EXPORTER_OTLP_ENDPOINT` is set. Server spans per request (named by route), a span per radar project, Valkey commands, outbound HTTP calls. |
| Browser → server | HVO's browser script adds a `traceparent` to the page's own requests; the server continues that trace. |
| Logs | JSON lines on stdout. A line written during a request carries `trace_id` and `span_id`, which HVO uses to link logs and traces. |
| Errors | `observe.errors`: browser exceptions, error log lines (a panic is one line with its stack and trace) and failed requests are kept as issues across releases. |
| Own checks | `checks:` in `hvo.yaml`: six requests HVO sends to every release; one that answers wrongly is taken back. |
| Visitors | The page and the log show a visitor's network (`203.0.113.0/24`), never the address. |
| Page | No inline script: a strict Content-Security-Policy allows only this origin and HVO's telemetry origin. |

Find a trace: the radar panel and the recent-requests table show trace IDs; click one to copy it, then search it under Traces in HVO.

## Configuration (all optional)

- `PORT`: listen port (default `8080`)
- `REDIS_URL`: Valkey/Redis for the radar cache and page views. Without it an in-memory store is used (per process, reset on restart).
- `DEEPSIGHT_RADAR_TTL`: radar cache time, a Go duration of at least `1m` (default `10m`)
- `DEEPSIGHT_CHECKS="name=url,name=url"`: extra dependency probes (a loopback `self` probe always runs; Valkey is probed when configured)
- `DEEPSIGHT_CHECK_INTERVAL`: probe interval (default `30s`)
- `DEEPSIGHT_ALLOW_CHAOS=0`: disables `/chaos`
- `DEEPSIGHT_CHAOS_SETTLE`: how long faults stay paused after start on HVO (default `10m`; `0s` disables)
- `DEEPSIGHT_VERSION`, `DEEPSIGHT_COMMIT`, `DEEPSIGHT_ENV`: override build metadata

Retired in December 2026 (now 404): `/version` (use `/api/build`), `/build`, `/metrics-plain`, `/toggle-ready`, `/debug/pprof/`, `/api/vitals` (HVO's browser telemetry records page timings), and the metrics `requests_total`, `last_request_ms`, `uptime_seconds`, `requests_per_min`, `goroutines`, `deepsight_web_vital_*` (use `deepsight_http_*`, `process_start_time_seconds` and `go_goroutines`).

## Code layout

```
main.go                 configuration, wiring, graceful shutdown
internal/web            routes, middleware, handlers, embedded page (templates/, static/)
internal/radar          release radar: cached upstream lookups
internal/kv             key-value store: Valkey (traced) or in-memory
internal/telemetry      tracing, trace-aware JSON logs, Prometheus metrics, browser telemetry config
internal/stats          60-second window, latency heatmap, recent requests, SLO
internal/checks         dependency probes
internal/chaos          per-browser fault injection
internal/buildinfo      version, commit, environment
```

## Run

```bash
go test ./...
go run .                                   # in-memory store
docker run -d --name valkey -p 6379:6379 valkey/valkey:9
REDIS_URL=redis://localhost:6379/0 go run . # with Valkey
```

Container image (runs as a non-root user on a read-only root filesystem; it writes nothing):

```bash
docker build -t deepsight .
docker run --read-only -p 8080:8080 deepsight
```

CI (`.github/workflows/ci.yml`) runs vet, the tests with the race detector, and golangci-lint on every pull request. HVO builds and deploys every push to `main`.
