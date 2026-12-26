// deepSight: a small uptime and runtime dashboard that shows what HVO sees.
// main reads the configuration, wires the parts and shuts down cleanly; the
// work lives in internal/.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/alirezataleghani/deepsight/internal/buildinfo"
	"github.com/alirezataleghani/deepsight/internal/checks"
	"github.com/alirezataleghani/deepsight/internal/kv"
	"github.com/alirezataleghani/deepsight/internal/radar"
	"github.com/alirezataleghani/deepsight/internal/telemetry"
	"github.com/alirezataleghani/deepsight/internal/web"
)

func main() {
	log := telemetry.NewLogger(os.Stdout)
	slog.SetDefault(log)
	if err := run(log); err != nil {
		log.Error("deepSight stopped", "error", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	defer telemetry.Tracing(context.Background())()

	port := "8080"
	if p, err := strconv.Atoi(os.Getenv("PORT")); err == nil && p > 0 {
		port = strconv.Itoa(p)
	}

	store, err := kv.Open(os.Getenv("REDIS_URL"))
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()

	targets := checks.FromEnv(port)
	if store.Kind() == "valkey" {
		targets = append(targets, checks.Target{Name: "valkey", Probe: store.Ping})
	}
	srv := web.New(web.Config{
		Start:  time.Now(),
		Store:  store,
		Radar:  radar.New(store, radarTTL()),
		Checks: &checks.Checker{Targets: targets},
		Log:    log,
		RUM:    telemetry.RUMFromEnv(),
	})
	telemetry.Register(prometheus.DefaultRegisterer)
	b := buildinfo.Current()
	telemetry.BuildInfo.WithLabelValues(b.Version, b.CommitShort, b.Environment).Set(1)

	// Bind before the checks start, so the loopback check finds a listener
	// and a port conflict fails fast.
	ln, err := net.Listen("tcp", ":"+port)
	if err != nil {
		return err
	}
	bg, cancelBG := context.WithCancel(context.Background())
	defer cancelBG()
	srv.Run(bg)

	server := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		// WriteTimeout stays 0: the event stream is long-lived.
		MaxHeaderBytes: 1 << 20,
	}
	served := make(chan error, 1)
	go func() { served <- server.Serve(ln) }()
	log.Info("deepSight started", "addr", ln.Addr().String(), "store", store.Kind(), "version", buildinfo.Current().Version)

	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	// Stop reporting ready and go on answering while the load balancer moves
	// visitors away, then end the streams and shut down.
	log.Info("shutting down")
	srv.Drain()
	time.Sleep(5 * time.Second)
	srv.CloseStreams()
	sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := server.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	log.Info("stopped")
	return nil
}

// radarTTL is DEEPSIGHT_RADAR_TTL (default 10m, at least 1m).
func radarTTL() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("DEEPSIGHT_RADAR_TTL")); err == nil && d >= time.Minute {
		return d
	}
	return 10 * time.Minute
}
