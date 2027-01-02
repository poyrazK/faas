// Command agentd runs Gregale Agents runs (ADR-20261027090010, ADR-20261027090014 §1): it claims
// queued agent runs and drives each through a schedd's RunAgent stream. Run
// several replicas; they share the queue through FOR UPDATE SKIP LOCKED
// leases. agentd stays idle unless FAAS_AGENTD_AGENT_RUNS=1 (ADR-20261027090010 §1).
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/credhash"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/pki"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

func main() {
	wire.Daemon("agentd", run)
}

func run(ctx context.Context, log *slog.Logger) error {
	// ADR 20261029202403 amendment 1: the uploads credential ring: agentd issues object upload grants.
	if err := credhash.Install(os.Getenv, credhash.FamilyUploads); err != nil {
		return fmt.Errorf("agentd: %w", err)
	}
	if strings.TrimSpace(os.Getenv("FAAS_AGENTD_AGENT_RUNS")) != "1" {
		log.Info("agentd: agent runs are off (FAAS_AGENTD_AGENT_RUNS); idle")
		<-ctx.Done()
		return nil
	}
	cfg, target, tlsCfg, err := configFromEnv(os.Getenv)
	if err != nil {
		return err
	}
	pool, err := db.OpenWithAppName(ctx, "", "faas-agentd")
	if err != nil {
		return fmt.Errorf("agentd: open database: %w", err)
	}
	defer pool.Close()
	conn, err := wire.DialContext(ctx, target, tlsCfg)
	if err != nil {
		return fmt.Errorf("agentd: dial schedd %q: %w", target, err)
	}
	defer func() { _ = conn.Close() }()
	ops := wire.NewOpsMetrics("agentd")
	metrics, err := agentd.NewMetrics(ops.Registry())
	if err != nil {
		return fmt.Errorf("agentd: register metrics: %w", err)
	}
	if addr := strings.TrimSpace(os.Getenv("FAAS_AGENTD_METRICS_ADDR")); addr != "" {
		stopMetrics := serveMetrics(ctx, addr, ops, log)
		defer stopMetrics()
	}
	store := agentstore.New(pool)
	replica := agentd.New(store, scheddpb.NewScheddClient(conn), cfg, log).WithMetrics(metrics)
	closeDeps, err := withOptionalFeatures(ctx, os.Getenv, replica, features{store: store, grants: state.NewPgStore(pool), metrics: metrics}, log)
	if err != nil {
		return err
	}
	defer closeDeps()
	// ADR-20261027090013: sandbox sessions, off unless their own switch is on.
	if strings.TrimSpace(os.Getenv("FAAS_AGENTD_SANDBOXES")) == "1" {
		scfg, err := sandboxConfigFromEnv(os.Getenv)
		if err != nil {
			return err
		}
		// Step 7: persisted workspaces, off unless their own switch is on.
		if strings.TrimSpace(os.Getenv("FAAS_AGENTD_SANDBOX_WORKSPACES")) == "1" {
			if scfg.Workspaces, err = storage.BackendFromEnvContext(ctx); err != nil {
				return fmt.Errorf("agentd: artifact store for sandbox workspaces: %w", err)
			}
		}
		store.WithSandboxEphemeralDetach(scfg.EphemeralDetach)
		sandboxes := replica.NewSandboxes(store, scheddpb.NewScheddClient(conn), scfg)
		go func() {
			if err := sandboxes.Run(ctx); err != nil {
				log.Error("agentd: sandbox sessions stopped", "err", err)
			}
		}()
		log.Info("agentd: running sandbox sessions", "owner", cfg.Owner, "workspaces", scfg.Workspaces != nil,
			"concurrency", scfg.Concurrency, "ephemeral_detach", scfg.EphemeralDetach, "desktop_runs", scfg.DesktopRuns, "browser_runs", scfg.BrowserRuns)
	}
	// ADR-20261027090019 §3: attach context drives to runs that name a
	// context. Off until the runtime release whose guest-init mounts them
	// has reached every agent node.
	if os.Getenv("FAAS_AGENTD_RUN_CONTEXTS") == "1" {
		replica.WithRunContexts(agentcontexts.New(pool))
		log.Info("agentd: run contexts enabled")
	}
	closeSetups, err := withSetups(ctx, os.Getenv, pool, replica, log)
	if err != nil {
		return err
	}
	defer closeSetups()
	closeSecrets, err := withRunSecrets(ctx, os.Getenv, replica, log)
	if err != nil {
		return err
	}
	defer closeSecrets()
	closeContexts, err := startContextBuilds(ctx, os.Getenv, pool, cfg.Owner, log)
	if err != nil {
		return err
	}
	defer closeContexts()
	log.Info("agentd: running agent runs", "owner", cfg.Owner, "schedd", target, "concurrency", cfg.Concurrency)
	return replica.Run(ctx)
}

// withRunSecrets lets runs use secrets (ADR-20261226200000 §6) when agentd has
// its secretd leaf. secretd answers with bundles that only vmmd opens.
func withRunSecrets(ctx context.Context, getenv func(string) string, replica *agentd.Agentd, log *slog.Logger) (func(), error) {
	target, cert := strings.TrimSpace(getenv("FAAS_AGENTD_SECRETD_TARGET")), strings.TrimSpace(getenv("FAAS_AGENTD_SECRETD_TLS_CERT_PATH"))
	if target == "" || cert == "" {
		return func() {}, nil
	}
	tlsCfg, err := wire.LoadClientTLSConfigWithPrefix("agentd_secretd_", cert, getenv("FAAS_AGENTD_SECRETD_TLS_KEY_PATH"), getenv("FAAS_AGENTD_SECRETD_TLS_CA_PATH"))
	if err != nil {
		return nil, fmt.Errorf("agentd: secretd client TLS: %w", err)
	}
	if tlsCfg == nil {
		return nil, errors.New("agentd: run secrets require mutual TLS with secretd")
	}
	tlsCfg.ServerName = pki.SecretdServerName
	conn, err := wire.DialContext(ctx, target, tlsCfg)
	if err != nil {
		return nil, fmt.Errorf("agentd: dial secretd %q: %w", target, err)
	}
	replica.WithRunSecrets(secretdpb.NewSecretdClient(conn))
	log.Info("agentd: run secrets enabled")
	return func() { _ = conn.Close() }, nil
}

// features are what agentd's optional features are built from.
type features struct {
	store   *agentstore.Store
	grants  agentd.BucketGrants
	metrics *agentd.Metrics
}

// withOptionalFeatures turns on what the environment asks for: checkouts
// (FAAS_AGENTD_CHECKOUTS), output file contents (FAAS_AGENTD_OUTPUT_FILES)
// kept workspaces (FAAS_AGENTD_RUN_WORKSPACES) and deliveries
// (FAAS_AGENTD_DELIVERIES). Checkouts, output files, workspaces and
// bucket deliveries use the artifact store; checkouts and GitHub deliveries
// use githubd. Bucket deliveries also need the S3 gateway's https origin in
// FAAS_AGENTD_S3_ENDPOINT.
func withOptionalFeatures(ctx context.Context, getenv func(string) string, replica *agentd.Agentd, f features, log *slog.Logger) (func(), error) {
	on := func(name string) bool { return strings.TrimSpace(getenv(name)) == "1" }
	checkouts, outputs, deliveries := on("FAAS_AGENTD_CHECKOUTS"), on("FAAS_AGENTD_OUTPUT_FILES"), on("FAAS_AGENTD_DELIVERIES")
	endpoint := strings.TrimSpace(getenv("FAAS_AGENTD_S3_ENDPOINT"))
	buckets := deliveries && endpoint != ""
	workspaces := on("FAAS_AGENTD_RUN_WORKSPACES")
	var backend storage.StorageBackend
	if checkouts || outputs || buckets || workspaces {
		var err error
		if backend, err = storage.BackendFromEnvContext(ctx); err != nil {
			return nil, fmt.Errorf("agentd: artifact store: %w", err)
		}
	}
	var github *githubdgrpc.Client
	if checkouts || deliveries {
		var err error
		if github, err = dialGithubd(ctx, getenv); err != nil {
			return nil, err
		}
	}
	if checkouts {
		replica.WithCheckouts(&agentd.Checkouts{Source: github, Storage: backend}).WithPullRequests(github)
		log.Info("agentd: checkouts enabled")
	}
	if outputs {
		replica.WithOutputFiles(&agentd.OutputFiles{Storage: backend})
		log.Info("agentd: output files enabled")
	}
	if workspaces {
		replica.WithWorkspaces(&agentd.Workspaces{Store: f.store, Storage: backend})
		log.Info("agentd: run workspaces enabled")
	} else {
		// Those kept before the switch went off still expire.
		replica.WithWorkspaceCleanup(f.store, storage.BackendFromEnvContext)
	}
	replica.WithConversations(f.store, storage.BackendFromEnvContext)
	if deliveries {
		deliverer := agentd.NewDeliverer(f.store, github, agentd.DeliveryConfig{}, log).WithMetrics(f.metrics).WithGitHubResults(github, backend)
		if buckets {
			deliverer.WithBuckets(&agentd.Buckets{Grants: f.grants, Files: backend, Endpoint: endpoint,
				HTTP: &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}})
		}
		replica.WithDeliveries(deliverer)
		log.Info("agentd: deliveries enabled", "buckets", buckets)
	}
	return func() {
		if github != nil {
			_ = github.Close()
		}
	}, nil
}

// serveMetrics serves /metrics on addr, a loopback or node-private address
// the node's Prometheus scrapes.
func serveMetrics(ctx context.Context, addr string, ops *wire.OpsMetrics, log *slog.Logger) func() {
	mux := http.NewServeMux()
	mux.Handle("/metrics", ops.Handler())
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("agentd: metrics http", "err", err)
		}
	}()
	log.Info("agentd: metrics listening", "addr", addr)
	return func() {
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}
}

// dialGithubd dials githubd, which fetches checkouts' commit archives
// (ADR-20261027090010 §3) and writes GitHub deliveries (§8). It is reached the way
// imaged reaches it; deliveries need its local socket.
func dialGithubd(ctx context.Context, getenv func(string) string) (*githubdgrpc.Client, error) {
	githubdTLS, err := wire.LoadClientTLSConfigWithPrefix("githubd_", getenv("FAAS_GITHUBD_TLS_CERT_PATH"),
		getenv("FAAS_GITHUBD_TLS_KEY_PATH"), getenv("FAAS_GITHUBD_TLS_CA_PATH"))
	if err != nil {
		return nil, fmt.Errorf("agentd: githubd client TLS: %w", err)
	}
	target := strings.TrimSpace(getenv("FAAS_GITHUBD_TARGET_URL"))
	if target == "" {
		target = strings.TrimSpace(getenv("FAAS_GITHUBD_SOCKET"))
	}
	if target == "" {
		target = "/run/faas/githubd.sock"
	}
	github, err := githubdgrpc.DialContext(ctx, target, githubdTLS)
	if err != nil {
		return nil, fmt.Errorf("agentd: dial githubd %q: %w", target, err)
	}
	return github, nil
}

// sandboxConfigFromEnv reads the sandbox session settings: how many sessions
// this replica holds at once (FAAS_AGENTD_SANDBOX_CONCURRENCY,
// ADR-20261205174347 §3; api.AgentdSandboxConcurrencyDefault unless set).
func sandboxConfigFromEnv(getenv func(string) string) (agentd.SandboxConfig, error) {
	scfg := agentd.SandboxConfig{Concurrency: api.AgentdSandboxConcurrencyDefault}
	if v := strings.TrimSpace(getenv("FAAS_AGENTD_SANDBOX_CONCURRENCY")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > api.AgentdSandboxConcurrencyMax {
			return agentd.SandboxConfig{}, fmt.Errorf("agentd: FAAS_AGENTD_SANDBOX_CONCURRENCY must be 1-%d, got %q",
				api.AgentdSandboxConcurrencyMax, v)
		}
		scfg.Concurrency = n
	}
	// ADR-20261122132055 amendment "adoption across a vmmd restart", step 3:
	// ephemeral sessions survive a lost stream, off unless asked.
	scfg.EphemeralDetach = strings.TrimSpace(getenv("FAAS_SANDBOX_EPHEMERAL_DETACH")) == "1"
	// ADR-20261215080439: hosted computer-use runs, off unless their switch is on.
	scfg.DesktopRuns = strings.TrimSpace(getenv("FAAS_AGENTD_SANDBOX_DESKTOP_RUNS")) == "1"
	scfg.BrowserRuns = strings.TrimSpace(getenv("FAAS_AGENTD_SANDBOX_BROWSER_RUNS")) == "1"
	// Amendment 1: a turn's actions in one call, and the screen after it.
	scfg.DesktopRunSteps = strings.TrimSpace(getenv("FAAS_AGENTD_SANDBOX_DESKTOP_RUN_STEPS")) == "1"
	// Amendment 5: a wait between them no longer ends the group.
	scfg.DesktopRunWaitSteps = strings.TrimSpace(getenv("FAAS_AGENTD_SANDBOX_DESKTOP_RUN_WAIT_STEPS")) == "1"
	// Amendment 11: the one before the screenshot ends once the screen is quiet.
	scfg.DesktopRunQuietWaits = strings.TrimSpace(getenv("FAAS_AGENTD_SANDBOX_DESKTOP_RUN_QUIET_WAITS")) == "1"
	// ADR-20261228185458: sessions' connections by minute and their refusals.
	scfg.TrafficLog = strings.TrimSpace(getenv("FAAS_SANDBOX_TRAFFIC_LOG")) == "1"
	// ADR-20261227150000 §2, §3: volumes backed up more often than the
	// default need their unused chunks collected, or the store only grows.
	scfg.CollectVolumeChunks = strings.TrimSpace(getenv("FAAS_AGENTD_SANDBOX_VOLUME_CHUNK_GC")) == "1"
	every, err := api.ParseSandboxVolumeBackupSec(getenv("FAAS_SANDBOX_VOLUME_BACKUP_SEC"))
	if err != nil {
		return agentd.SandboxConfig{}, fmt.Errorf("agentd: %w", err)
	}
	if every < time.Duration(api.SandboxVolumeBackupSec)*time.Second && !scfg.CollectVolumeChunks {
		return agentd.SandboxConfig{}, fmt.Errorf("agentd: FAAS_SANDBOX_VOLUME_BACKUP_SEC below %d needs FAAS_AGENTD_SANDBOX_VOLUME_CHUNK_GC=1",
			api.SandboxVolumeBackupSec)
	}
	scfg.VolumeBackupEvery = every
	return scfg, nil
}

// configFromEnv reads the replica's settings. The schedd target is a unix
// socket on a single box, or tcp:// with mTLS between nodes.
func configFromEnv(getenv func(string) string) (agentd.Config, string, *tls.Config, error) {
	host, _ := os.Hostname()
	cfg := agentd.Config{Owner: fmt.Sprintf("%s-%d", host, os.Getpid())}
	if v := strings.TrimSpace(getenv("FAAS_AGENTD_CONCURRENCY")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 256 {
			return agentd.Config{}, "", nil, fmt.Errorf("agentd: FAAS_AGENTD_CONCURRENCY must be 1-256, got %q", v)
		}
		cfg.Concurrency = n
	}
	if v := strings.TrimSpace(getenv("FAAS_AGENTD_LEASE_TTL")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 3*time.Second {
			return agentd.Config{}, "", nil, fmt.Errorf("agentd: FAAS_AGENTD_LEASE_TTL must be a duration of at least 3s, got %q", v)
		}
		cfg.LeaseTTL = d
	}
	// ADR-20261027090016 amendment 3: off until every node's guest accepts
	// the higher timeout ceiling.
	cfg.ApprovalDeadlineCredit = strings.TrimSpace(getenv("FAAS_AGENTD_APPROVAL_DEADLINE_CREDIT")) == "1"
	// ADR-20261224110000: off until every outboundd counts read-only calls.
	cfg.RestartLostRuns = strings.TrimSpace(getenv("FAAS_AGENTD_RUN_RESTARTS")) == "1"
	// ADR-20261027090010 amendment 2: off until every node knows the field.
	cfg.PartialOutputs = strings.TrimSpace(getenv("FAAS_AGENTD_PARTIAL_OUTPUTS")) == "1"
	// ADR-20261224201500: tell runs what earlier runs learned.
	cfg.Memory = strings.TrimSpace(getenv("FAAS_AGENTD_MEMORY")) == "1"
	// ADR-20261224211500: likewise, and only with kept workspaces.
	cfg.Checkpoints = strings.TrimSpace(getenv("FAAS_AGENTD_RUN_CHECKPOINTS")) == "1"
	// ADR-20261224211500 amendment 3: off until every node knows the field.
	cfg.SaveSinceCheckout = strings.TrimSpace(getenv("FAAS_AGENTD_SAVE_SINCE_CHECKOUT")) == "1"
	cfg.RunResults = strings.TrimSpace(getenv("FAAS_AGENTD_RUN_RESULTS")) == "1"
	// ADR-20261225110748: off until every apid runs the checks.
	cfg.OutcomeChecks = strings.TrimSpace(getenv("FAAS_AGENTD_OUTCOME_CHECKS")) == "1"
	// ADR-20261225190100: off until schedd knows the hand-over frames.
	cfg.RunHandover = strings.TrimSpace(getenv("FAAS_AGENTD_RUN_HANDOVER")) == "1"
	target := strings.TrimSpace(getenv("FAAS_AGENTD_SCHEDD_TARGET"))
	if target == "" {
		target = "unix:///run/faas/schedd.sock"
	}
	var tlsCfg *tls.Config
	if cert := strings.TrimSpace(getenv("FAAS_AGENTD_SCHEDD_TLS_CERT_PATH")); cert != "" {
		var err error
		tlsCfg, err = wire.LoadClientTLSConfig(cert, getenv("FAAS_AGENTD_SCHEDD_TLS_KEY_PATH"), getenv("FAAS_AGENTD_SCHEDD_TLS_CA_PATH"))
		if err != nil {
			return agentd.Config{}, "", nil, fmt.Errorf("agentd: schedd client TLS: %w", err)
		}
	}
	return cfg, target, tlsCfg, nil
}
