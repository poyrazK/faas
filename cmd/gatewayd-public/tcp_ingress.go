package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxstream"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxtcp"
	"github.com/onebox-faas/faas/pkg/overlay"
	"github.com/onebox-faas/faas/pkg/scheddgrpc"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/tcpd"
	"github.com/onebox-faas/faas/pkg/tcpmetrics"
	"github.com/onebox-faas/faas/pkg/wire"
	"google.golang.org/grpc"
)

const defaultTCPDScheddTarget = "unix:///run/faas/schedd.sock"

// startTCPIngress is the production wiring for ADR-183. It remains opt-in;
// when enabled, tcpd binds only durable listener ports marked enabled and
// startup waits until the initial enabled-listener snapshot is bound. With
// sandboxes set (FAAS_SANDBOX_TCPD_ENABLED), a second supervisor serves
// sandbox sessions' public TCP ports (ADR-20261027090013 item 17) over the
// same vmmd transport.
func startTCPIngress(ctx context.Context, log *slog.Logger, store *state.EdgeStore, sandboxes sandboxtcp.Store, metrics *tcpmetrics.Metrics) (stop func(), drain func(context.Context) error, err error) {
	if !envBoolOr("FAAS_TCPD_ENABLED", false) {
		return func() {}, func(context.Context) error { return nil }, nil
	}
	if store == nil {
		return nil, nil, errors.New("gatewayd-public: tcpd requires a state store")
	}

	vmmdTLS, err := wire.LoadClientTLSConfigWithPrefix(
		"tcpd_vmmd_",
		os.Getenv("FAAS_TCPD_VMMD_TLS_CERT_PATH"),
		os.Getenv("FAAS_TCPD_VMMD_TLS_KEY_PATH"),
		os.Getenv("FAAS_TCPD_VMMD_TLS_CA_PATH"),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("gatewayd-public: load tcpd vmmd TLS: %w", err)
	}
	scheddTLS, err := wire.LoadClientTLSConfigWithPrefix(
		"tcpd_schedd_",
		os.Getenv("FAAS_TCPD_SCHEDD_TLS_CERT_PATH"),
		os.Getenv("FAAS_TCPD_SCHEDD_TLS_KEY_PATH"),
		os.Getenv("FAAS_TCPD_SCHEDD_TLS_CA_PATH"),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("gatewayd-public: load tcpd schedd TLS: %w", err)
	}
	sched, err := scheddgrpc.DialContext(ctx, envOr("FAAS_TCPD_SCHEDD_TARGET", defaultTCPDScheddTarget), scheddTLS)
	if err != nil {
		return nil, nil, fmt.Errorf("gatewayd-public: dial tcpd schedd: %w", err)
	}

	// Reuse the same placement identity and vmmd transport as the HTTP gateway.
	// The cache is local to this process and closes only after tcpd has drained.
	gateway.SetNodeResolver(func(resolveCtx context.Context, nodeID string) (string, bool) {
		node, resolveErr := store.ComputeNodeByID(resolveCtx, nodeID)
		if resolveErr != nil {
			if !errors.Is(resolveErr, state.ErrNotFound) {
				log.Warn("tcpd: resolve compute node", "node_id", nodeID, "err", resolveErr)
			}
			return "", false
		}
		if !node.Active && node.Lifecycle != state.NodeLifecycleDraining {
			return "", false
		}
		return node.TargetURL, node.TargetURL != ""
	})
	nodes := gateway.NewNodeClientCache(func(dialCtx context.Context, target string) (*grpc.ClientConn, error) {
		return overlay.DialNode(dialCtx, overlay.New(target), vmmdTLS)
	}, log).WithRestartNotices(store).WithNodeBinding(computeNodeName(store), dialBoundVMMD(vmmdTLS))
	// Connection-survival ADR §1, slice 7b: the same forwardd preference as
	// gatewayd-internal; the vmmd client leaf is the remote one ("all").
	if nodes.PreferForwardd(os.Getenv(gateway.PreferForwarddEnv), store.ComputeNodeByID, vmmdTLS, os.Getenv("FAAS_NODE_NAME"), nil) {
		log.Info("gatewayd-public: tcpd forwards prefer forwardd", "mode", os.Getenv(gateway.PreferForwarddEnv))
	}
	var certificates *tcpd.FileCertificateProvider
	closeDependencies := func() {
		_ = sched.Close()
		_ = nodes.Close()
		if certificates != nil {
			_ = certificates.Close()
		}
	}
	certificates, err = tcpCertificateProvider(os.Getenv("FAAS_TCPD_TLS_CERT_DIR"))
	if err != nil {
		closeDependencies()
		return nil, nil, err
	}

	maxBytes := api.RawTCPStreamMaxBytes
	if raw := os.Getenv("FAAS_TCPD_MAX_BYTES"); raw != "" {
		parsed, parseErr := strconv.ParseInt(raw, 10, 64)
		if parseErr != nil || parsed <= 0 {
			closeDependencies()
			return nil, nil, fmt.Errorf("gatewayd-public: FAAS_TCPD_MAX_BYTES must be a positive integer, got %q", raw)
		}
		maxBytes = parsed
	}
	maxConnections, err := tcpConnectionCap("FAAS_TCPD_MAX_CONNECTIONS", api.RawTCPMaxConnectionsDefault)
	if err != nil {
		closeDependencies()
		return nil, nil, err
	}
	maxConnectionsPerAccount, err := tcpConnectionCap("FAAS_TCPD_MAX_CONNECTIONS_PER_ACCOUNT", api.RawTCPMaxConnectionsPerAccountDefault)
	if err != nil {
		closeDependencies()
		return nil, nil, err
	}
	idleTimeout := api.StreamingIdleTimeoutDefault
	if raw := os.Getenv("FAAS_TCPD_IDLE_TIMEOUT"); raw != "" {
		parsed, parseErr := time.ParseDuration(raw)
		if parseErr != nil || parsed <= 0 {
			closeDependencies()
			return nil, nil, fmt.Errorf("gatewayd-public: FAAS_TCPD_IDLE_TIMEOUT must be a positive duration, got %q", raw)
		}
		idleTimeout = parsed
	}
	// App listeners and sandbox ports draw on one connection budget.
	capacity, err := tcpd.NewCapacity(maxConnections, maxConnectionsPerAccount)
	if err != nil {
		closeDependencies()
		return nil, nil, fmt.Errorf("gatewayd-public: tcpd connection caps: %w", err)
	}
	refreshInterval := 2 * time.Second
	if raw := os.Getenv("FAAS_TCPD_REFRESH_INTERVAL"); raw != "" {
		parsed, parseErr := time.ParseDuration(raw)
		if parseErr != nil || parsed <= 0 {
			closeDependencies()
			return nil, nil, fmt.Errorf("gatewayd-public: FAAS_TCPD_REFRESH_INTERVAL must be a positive duration, got %q", raw)
		}
		refreshInterval = parsed
	}

	serveReady := make(chan struct{})
	serveResult := make(chan error, 1)
	supervisor := &tcpd.Supervisor{
		Listen:          wire.ListenInherited, // a hand-off passes the listeners on
		BindHost:        envOr("FAAS_TCPD_BIND_HOST", "0.0.0.0"),
		Source:          store,
		Routes:          tcpd.NewCachedRouteResolver(tcpd.ListenerStoreResolver{Store: store}, api.RawTCPLookupCacheTTL),
		Targets:         &tcpd.StoreTargetResolver{Instances: tcpd.NewCachedInstanceSource(store, api.RawTCPLookupCacheTTL), Admitter: sched},
		Forwarder:       gateway.TCPForwarder{Nodes: nodes, MaxBytes: maxBytes, IdleTimeout: idleTimeout, Metrics: metrics},
		RefreshInterval: refreshInterval,
		Capacity:        capacity,
		Metrics:         metrics,
		Certificates:    certificates,
		Observations:    store,
		EdgeID:          envOr("FAAS_NODE_NAME", "legacy-singlebox"),
		OnReady:         func() { close(serveReady) },
		OnError: func(err error) {
			log.Error("gatewayd-public: tcpd runtime error", "err", err)
		},
	}
	// Keep the raw listener context independent of wire.Daemon's first
	// signal. runDrain closes accepts and waits for active sessions under the
	// shared grace budget; a second signal or timeout cancels this context.
	tcpCtx, tcpCancel := context.WithCancel(context.WithoutCancel(ctx))
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		serveErr := supervisor.Serve(tcpCtx)
		serveResult <- serveErr
		if serveErr != nil && !errors.Is(serveErr, context.Canceled) {
			log.Error("gatewayd-public: tcpd stopped", "err", serveErr)
		}
	}()
	select {
	case <-serveReady:
	case serveErr := <-serveResult:
		tcpCancel()
		<-serveDone
		closeDependencies()
		if serveErr == nil {
			serveErr = errors.New("tcpd stopped before initial listeners were ready")
		}
		return nil, nil, fmt.Errorf("gatewayd-public: start tcpd: %w", serveErr)
	case <-ctx.Done():
		tcpCancel()
		<-serveDone
		closeDependencies()
		return nil, nil, ctx.Err()
	}
	log.Info("gatewayd-public: raw TCP ingress enabled", "bind_host", supervisor.BindHost, "refresh_interval", refreshInterval)

	var sandboxSupervisor *tcpd.Supervisor
	sandboxDone := make(chan struct{})
	if sandboxes == nil {
		close(sandboxDone)
	} else {
		// The ports are open to anyone, so they share the app listeners'
		// node-wide and per-account budget and take their idle and byte
		// limits.
		sandboxSupervisor, err = startSandboxTCP(tcpCtx, log, sandboxes, nodes, sandboxTCPConfig{bindHost: supervisor.BindHost,
			refresh: refreshInterval, capacity: capacity,
			limits: sandboxtcp.Limits{IdleTimeout: idleTimeout, MaxBytes: maxBytes}}, sandboxDone)
		if err != nil && ctx.Err() != nil {
			tcpCancel()
			<-serveDone
			<-sandboxDone
			closeDependencies()
			return nil, nil, err
		}
		if err != nil {
			// Sandbox ports are an add-on: the app edge serves without them.
			log.Error("gatewayd-public: sandbox public TCP ports disabled", "err", err)
		}
	}

	var stopOnce sync.Once
	stop = func() {
		stopOnce.Do(func() {
			tcpCancel()
			<-serveDone
			<-sandboxDone
			closeDependencies()
		})
	}
	return stop, func(drainCtx context.Context) error {
		// Both stop accepting at once, then wait out their sessions together.
		var sandboxErr error
		var wg sync.WaitGroup
		if sandboxSupervisor != nil {
			wg.Add(1)
			go func() {
				defer wg.Done()
				sandboxErr = sandboxSupervisor.Drain(drainCtx)
			}()
		}
		err := supervisor.Drain(drainCtx)
		wg.Wait()
		stop()
		return errors.Join(err, sandboxErr)
	}, nil
}

// sandboxTCPConfig is the sandbox supervisor's binding and limits.
type sandboxTCPConfig struct {
	bindHost string
	refresh  time.Duration
	capacity *tcpd.Capacity
	limits   sandboxtcp.Limits
}

// startSandboxTCP serves sandbox sessions' public TCP ports until ctx ends,
// closing done then, and returns once their initial snapshot is bound. A
// store that cannot be read yet does not hold it back: it starts with no
// ports and binds them once a refresh reads them. It keeps no TCP metrics
// of its own, so the app listeners' TLS gauges stay theirs.
func startSandboxTCP(ctx context.Context, log *slog.Logger, sandboxes sandboxtcp.Store, nodes *gateway.NodeClientCache,
	cfg sandboxTCPConfig, done chan struct{}) (*tcpd.Supervisor, error) {
	listeners := &sandboxtcp.Listeners{Store: sandboxes}
	onError := func(err error) { log.Warn("gatewayd-public: sandbox tcpd", "err", err) }
	var calls *sandboxstream.Calls
	if strings.TrimSpace(os.Getenv("FAAS_SANDBOX_RESUMABLE_CALLS")) == "1" {
		calls = sandboxtcp.NewCalls(nodes, sandboxes)
	}
	ready := make(chan struct{})
	result := make(chan error, 1)
	supervisor := &tcpd.Supervisor{
		Listen:          wire.ListenInherited,
		BindHost:        cfg.bindHost,
		Source:          &startupTolerantSource{source: listeners, onError: onError},
		Routes:          listeners,
		Targets:         &sandboxtcp.Targets{Store: sandboxes},
		Forwarder:       &sandboxtcp.Forwarder{Nodes: nodes, Limits: cfg.limits, Calls: calls},
		RefreshInterval: cfg.refresh,
		Capacity:        cfg.capacity,
		OnReady:         func() { close(ready) },
		OnError:         onError,
	}
	go func() {
		defer close(done)
		err := supervisor.Serve(ctx)
		result <- err
		if err != nil && !errors.Is(err, context.Canceled) {
			log.Error("gatewayd-public: sandbox tcpd stopped", "err", err)
		}
	}()
	select {
	case <-ready:
		log.Info("gatewayd-public: sandbox public TCP ports enabled", "bind_host", cfg.bindHost)
		return supervisor, nil
	case err := <-result:
		if err == nil {
			err = errors.New("sandbox tcpd stopped before its listeners were ready")
		}
		return nil, fmt.Errorf("gatewayd-public: start sandbox tcpd: %w", err)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// startupTolerantSource reads source, but until a read first succeeds a
// failed one is reported and counts as no ports, so a Postgres blip or a
// migration not yet run at startup does not stop the supervisor. After
// that a failed read is returned, and tcpd keeps the ports it has bound.
type startupTolerantSource struct {
	source  tcpd.EnabledListenerSource
	onError func(error)
	read    atomic.Bool
}

func (s *startupTolerantSource) ListEnabledTCPListeners(ctx context.Context) ([]state.TCPListener, error) {
	rows, err := s.source.ListEnabledTCPListeners(ctx)
	if err == nil {
		s.read.Store(true)
		return rows, nil
	}
	if s.read.Load() {
		return nil, err
	}
	s.onError(fmt.Errorf("list sandbox TCP ports before the first read: %w", err))
	return nil, nil
}

func tcpCertificateProvider(directory string) (*tcpd.FileCertificateProvider, error) {
	if directory == "" {
		return nil, nil
	}
	if !filepath.IsAbs(directory) {
		return nil, errors.New("gatewayd-public: FAAS_TCPD_TLS_CERT_DIR must be an absolute directory")
	}
	provider, err := tcpd.NewFileCertificateProvider(directory)
	if err != nil {
		return nil, errors.New("gatewayd-public: TCP TLS certificate directory unavailable")
	}
	return provider, nil
}
