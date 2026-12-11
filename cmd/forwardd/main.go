// Command forwardd is the node's unprivileged forwarder (connection-survival
// ADR §1, P2): it serves onebox.faas.forward.v1.Forwarder on a unix socket
// and carries each stream through the instance's bridge, found in the bridge
// registry vmmd keeps. It reads no database and holds no customer config.
// See pkg/forwardd.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"google.golang.org/grpc"

	forwardpb "github.com/onebox-faas/faas/api/proto/onebox/faas/forward/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/bridgeregistry"
	"github.com/onebox-faas/faas/pkg/forwardd"
	"github.com/onebox-faas/faas/pkg/wire"
)

// daemonUser owns the socket file, with group faas (ADR-015), once the
// user exists; until then the socket belongs to the running user.
const daemonUser = "faas-forward"

// Config is forwardd's TOML configuration. A missing file means defaults.
type Config struct {
	// SocketPath is the unix listener for gateways on this node. It admits
	// only GatewayUser's uid, by peer credentials.
	SocketPath string `toml:"socket_path"`
	// GatewayUser is the user this node's gateways run as.
	GatewayUser string `toml:"gateway_user"`
	// RegistryRoot is the bridge registry vmmd writes.
	RegistryRoot string `toml:"registry_root"`
	// MetricsAddr serves /metrics when set (loopback or overlay).
	MetricsAddr string `toml:"metrics_addr"`
	// ListenAddr is the overlay listener for other nodes' gateways
	// (tcp://<overlay address>:<port>), with mTLS from the tls_* paths
	// (connection-survival ADR §6, pkg/pki FeatureForwarder). Empty serves
	// the unix socket only.
	ListenAddr  string `toml:"listen_addr"`
	TLSCertPath string `toml:"tls_cert_path"`
	TLSKeyPath  string `toml:"tls_key_path"`
	TLSCAPath   string `toml:"tls_ca_path"`
}

func defaultConfig() Config {
	return Config{SocketPath: "/run/faas/forwardd.sock", RegistryRoot: bridgeregistry.Root, GatewayUser: api.GatewaydInternalUser}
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
	if cfg.ListenAddr != "" && (cfg.TLSCertPath == "" || cfg.TLSKeyPath == "" || cfg.TLSCAPath == "") {
		return Config{}, errors.New("forwardd: listen_addr needs tls_cert_path, tls_key_path and tls_ca_path")
	}
	if cfg.ListenAddr != "" && !strings.HasPrefix(cfg.ListenAddr, "tcp://") {
		return Config{}, errors.New("forwardd: listen_addr must be tcp://<address>:<port>")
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

	gatewayUID, err := lookupUID(cfg.GatewayUser)
	if err != nil {
		return fmt.Errorf("forwardd: gateway user %q: %w", cfg.GatewayUser, err)
	}
	lis, err := wire.ListenAs(ctx, "unix://"+cfg.SocketPath, nil, daemonUser)
	if err != nil {
		return fmt.Errorf("forwardd: %w", err)
	}
	gsrv := grpc.NewServer(append(forwardd.LocalServerOptions(gatewayUID), wire.TraceServerOptions()...)...)
	forwardpb.RegisterForwarderServer(gsrv, impl)
	overlay, overlayLis, err := overlayServer(ctx, cfg, impl, log)
	if err != nil {
		return err
	}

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

	serveErr := make(chan error, 2)
	go func() { serveErr <- gsrv.Serve(lis) }()
	if overlay != nil {
		go func() { serveErr <- overlay.Serve(overlayLis) }()
		log.Info("forwardd: serving the overlay", "addr", cfg.ListenAddr)
	}
	log.Info("forwardd: serving", "socket", cfg.SocketPath, "registry", cfg.RegistryRoot)
	select {
	case err := <-serveErr:
		return fmt.Errorf("forwardd: serve: %w", err)
	case <-ctx.Done():
	}
	// Streams end with their bridge sessions; a stop cuts them (generations
	// that hand them over are P3).
	stopGracefully(gsrv)
	if overlay != nil {
		stopGracefully(overlay)
	}
	if metricsSrv != nil {
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = metricsSrv.Shutdown(shutdownCtx)
	}
	return nil
}

// lookupUID is the uid of the named user.
var lookupUID = func(name string) (int, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(u.Uid)
}

// stopGracefully ends srv's streams, cutting those still open after 5 s.
func stopGracefully(srv *grpc.Server) {
	stopped := make(chan struct{})
	go func() { srv.GracefulStop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		srv.Stop()
	}
}

// overlayServer builds the overlay listener's server (ADR §6): mTLS whose
// handshake admits only forwardd.Callers, the same check on every stream,
// and the leaf reloaded on SIGHUP, which the feature leaf's renewal sends.
// It returns a nil server when listen_addr is unset.
func overlayServer(ctx context.Context, cfg Config, impl forwardpb.ForwarderServer, log *slog.Logger) (*grpc.Server, net.Listener, error) {
	if cfg.ListenAddr == "" {
		// A systemd reload must not end a forwardd with nothing to reload.
		signal.Ignore(syscall.SIGHUP)
		return nil, nil, nil
	}
	verifier := wire.NewInmemNodeVerifier()
	verifier.Set(forwardd.Callers)
	load := func() (*tls.Config, error) {
		return wire.LoadServerTLSConfigWithPrefixAndVerifierAndReload("", cfg.TLSCertPath, cfg.TLSKeyPath, cfg.TLSCAPath, verifier, nil)
	}
	boot, err := load()
	if err != nil || boot == nil {
		return nil, nil, fmt.Errorf("forwardd: overlay TLS: %w", errors.Join(err, errNoTLS(boot)))
	}
	rotator := wire.NewTLSRotator(boot)
	tlsCfg, err := wire.LoadServerTLSConfigWithPrefixAndVerifierAndReload("", cfg.TLSCertPath, cfg.TLSKeyPath, cfg.TLSCAPath, verifier, rotator.Reload(boot))
	if err != nil {
		return nil, nil, fmt.Errorf("forwardd: overlay TLS: %w", err)
	}
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go func() {
		<-ctx.Done()
		signal.Stop(hup)
	}()
	go wire.WatchTLSReload(ctx, log, hup, rotator, load)

	lis, err := wire.ListenAs(ctx, cfg.ListenAddr, tlsCfg, "")
	if err != nil {
		return nil, nil, fmt.Errorf("forwardd: overlay listen: %w", err)
	}
	srv := grpc.NewServer(append(append(wire.ServerCredsOrEmpty(tlsCfg), wire.TraceServerOptions()...),
		grpc.ChainStreamInterceptor(forwardd.CallerPolicy()))...)
	forwardpb.RegisterForwarderServer(srv, impl)
	return srv, lis, nil
}

// errNoTLS names a TLS load that returned no config.
func errNoTLS(cfg *tls.Config) error {
	if cfg == nil {
		return errors.New("no TLS material")
	}
	return nil
}
