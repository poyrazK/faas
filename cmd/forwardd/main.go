// Command forwardd is the node's unprivileged forwarder (connection-survival
// ADR §1, P2): it serves onebox.faas.forward.v1.Forwarder on a unix socket
// and carries each stream through the instance's bridge, found in the bridge
// registry vmmd keeps. It reads no database and holds no customer config.
// See pkg/forwardd.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"google.golang.org/grpc"

	forwardpb "github.com/onebox-faas/faas/api/proto/onebox/faas/forward/v1"
	"github.com/onebox-faas/faas/pkg/bridgeregistry"
	"github.com/onebox-faas/faas/pkg/forwardd"
	"github.com/onebox-faas/faas/pkg/wire"
)

// daemonUser owns the socket file, with group faas (ADR-015), once the
// user exists; until then the socket belongs to the running user.
const daemonUser = "faas-forward"

// Config is forwardd's TOML configuration. A missing file means defaults.
type Config struct {
	// SocketPath is the unix listener for gateways on this node.
	SocketPath string `toml:"socket_path"`
	// RegistryRoot is the bridge registry vmmd writes.
	RegistryRoot string `toml:"registry_root"`
	// MetricsAddr serves /metrics when set (loopback or overlay).
	MetricsAddr string `toml:"metrics_addr"`
}

func defaultConfig() Config {
	return Config{SocketPath: "/run/faas/forwardd.sock", RegistryRoot: bridgeregistry.Root}
}

// loadConfig reads path over the defaults; a missing file is the defaults.
func loadConfig(path string) (Config, error) {
	cfg := defaultConfig()
	if _, err := toml.DecodeFile(path, &cfg); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Config{}, fmt.Errorf("forwardd: read %s: %w", path, err)
	}
	if !filepath.IsAbs(cfg.SocketPath) || !filepath.IsAbs(cfg.RegistryRoot) {
		return Config{}, errors.New("forwardd: socket_path and registry_root must be absolute")
	}
	return cfg, nil
}

func main() { wire.Daemon("forwardd", run) }

func run(ctx context.Context, log *slog.Logger) error {
	cfg, err := loadConfig(flag.Lookup("config").Value.String())
	if err != nil {
		return err
	}
	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	impl := forwardd.New(cfg.RegistryRoot, log, forwardd.NewMetrics(reg))

	lis, err := wire.ListenAs(ctx, "unix://"+cfg.SocketPath, nil, daemonUser)
	if err != nil {
		return fmt.Errorf("forwardd: %w", err)
	}
	gsrv := grpc.NewServer(wire.TraceServerOptions()...)
	forwardpb.RegisterForwarderServer(gsrv, impl)

	var metricsSrv *http.Server
	if cfg.MetricsAddr != "" {
		mux := http.NewServeMux()
		mux.Handle("/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
		metricsSrv = &http.Server{Addr: cfg.MetricsAddr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
		go func() {
			if err := metricsSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Error("forwardd: metrics listener", "err", err)
			}
		}()
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- gsrv.Serve(lis) }()
	log.Info("forwardd: serving", "socket", cfg.SocketPath, "registry", cfg.RegistryRoot)
	select {
	case err := <-serveErr:
		return fmt.Errorf("forwardd: serve: %w", err)
	case <-ctx.Done():
	}
	// Streams end with their bridge sessions; a stop cuts them (generations
	// that hand them over are P3).
	stopped := make(chan struct{})
	go func() { gsrv.GracefulStop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		gsrv.Stop()
	}
	if metricsSrv != nil {
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = metricsSrv.Shutdown(shutdownCtx)
	}
	return nil
}
