// Command secretd is the control plane's opener of customer runtime secrets
// (ADR-20261110210000 §3).
//
// It holds the runtime seal domain's identity, which compute nodes stop
// holding once every vmmd asks secretd instead. A caller's mutual-TLS client
// leaf names its compute node; the handshake admits only registered nodes,
// and pkg/secretd opens an app's entries only for its owner node or a peer
// the owner granted, auditing each open before any plaintext leaves.
package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"google.golang.org/grpc"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/internalsvc"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/role"
	"github.com/onebox-faas/faas/pkg/sealdomain"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/secretd"
	"github.com/onebox-faas/faas/pkg/secretd/secretpg"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

func main() {
	wire.Daemon("secretd", run)
}

// grantSweepInterval is how often expired grants are deleted. An expired
// grant already opens nothing; the sweep only keeps the table small.
const grantSweepInterval = 5 * time.Minute

type config struct {
	listen, certPath, keyPath, caPath, identityPath string
	metricsAddr                                     string
	// edgeIdentityPath is optional (slice 3f): set, secretd also opens log
	// drain headers with the edge seal domain.
	edgeIdentityPath string
	// deliveryIdentityPath is optional (slice 3g): set, secretd also opens
	// broker trigger credentials with the delivery seal domain.
	deliveryIdentityPath string
	// buildIdentityPath is optional (slice 3j): set, secretd also pulls
	// from apps' private registries with the build seal domain.
	buildIdentityPath string
	// consumerIdentityPath is optional (ADR-20261206150000): set, secretd
	// also opens API consumers' upstream credentials.
	consumerIdentityPath string
	postgresHMACPath     string
	appsPerNodeHour      int
	requireReferences    bool
	// buildRegistryScope (slice 3j-4): how builds' pulls are held to their
	// deployment's recorded registry scope.
	buildRegistryScope secretd.BuildRegistryScopeMode
	// controlIdentityPath opens the cluster signing key (slice 3k).
	controlIdentityPath string
	// sandboxRecipientPath is the fleet recipient sandbox credentials are
	// sealed to (ADR-20261208174206 §4); empty refuses SealSandboxCredential.
	sandboxRecipientPath string
	// storageGrants (ADR-20261117190000): the store secretd signs
	// per-object grants for; off refuses GrantStorageObjects.
	storageGrants storageGrantsConfig
}

func configFromEnv(getenv func(string) string) (config, error) {
	cfg := config{
		listen:       getenv("FAAS_SECRETD_LISTEN"),
		certPath:     getenv("FAAS_SECRETD_TLS_CERT_PATH"),
		keyPath:      getenv("FAAS_SECRETD_TLS_KEY_PATH"),
		caPath:       getenv("FAAS_SECRETD_TLS_CA_PATH"),
		identityPath: getenv("FAAS_SECRETD_RUNTIME_IDENTITY"),
		metricsAddr:  getenv("FAAS_SECRETD_METRICS_ADDR"),
		// The edge identity is optional: without it OpenLogDrainHeader
		// refuses and gatewayd-internal keeps opening drains locally.
		edgeIdentityPath: getenv("FAAS_SECRETD_EDGE_IDENTITY"),
		// Optional: without it OpenConsumerCredential refuses.
		consumerIdentityPath: getenv("FAAS_SECRETD_CONSUMER_IDENTITY"),
		// Optional too: without it OpenTriggerConfig refuses.
		deliveryIdentityPath: getenv("FAAS_SECRETD_DELIVERY_IDENTITY"),
		// Optional too: without it RegistryFetch refuses.
		buildIdentityPath: getenv("FAAS_SECRETD_BUILD_IDENTITY"),
		postgresHMACPath:  getenv("FAAS_SECRETD_POSTGRES_HMAC_KEY"),
		// Optional too: without it MintInternalServiceToken refuses (slice 3k).
		controlIdentityPath: getenv("FAAS_SECRETD_CONTROL_IDENTITY"),
		// Optional too: without it SealSandboxCredential refuses.
		sandboxRecipientPath: getenv("FAAS_SECRETD_SANDBOX_CREDENTIAL_RECIPIENT"),
	}
	if cfg.metricsAddr != "" {
		host, _, err := net.SplitHostPort(cfg.metricsAddr)
		if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
			return config{}, fmt.Errorf("secretd: FAAS_SECRETD_METRICS_ADDR=%q: want a loopback host:port", cfg.metricsAddr)
		}
	}
	target, err := wire.ParseTarget(cfg.listen)
	if err != nil || target.Scheme != wire.SchemeTCP {
		return config{}, fmt.Errorf("secretd: FAAS_SECRETD_LISTEN=%q: want tcp://<private address>:<port>", cfg.listen)
	}
	if cfg.certPath == "" || cfg.keyPath == "" || cfg.caPath == "" {
		return config{}, errors.New("secretd: FAAS_SECRETD_TLS_{CERT,KEY,CA}_PATH are required: secretd serves mutual TLS only")
	}
	if cfg.identityPath == "" {
		return config{}, errors.New("secretd: FAAS_SECRETD_RUNTIME_IDENTITY is required: the runtime seal domain's identity credential")
	}
	if raw := getenv("FAAS_SECRETD_APPS_PER_NODE_HOUR"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return config{}, fmt.Errorf("secretd: FAAS_SECRETD_APPS_PER_NODE_HOUR=%q: want a positive integer", raw)
		}
		cfg.appsPerNodeHour = n
	}
	switch raw := getenv("FAAS_SECRETD_REQUIRE_REFERENCES"); raw {
	case "", "false", "0":
	case "true", "1":
		cfg.requireReferences = true
	default:
		return config{}, fmt.Errorf("secretd: FAAS_SECRETD_REQUIRE_REFERENCES=%q: want true or false", raw)
	}
	if cfg.buildRegistryScope, err = secretd.ParseBuildRegistryScopeMode(getenv("FAAS_SECRETD_BUILD_REGISTRY_SCOPE")); err != nil {
		return config{}, fmt.Errorf("FAAS_SECRETD_BUILD_REGISTRY_SCOPE: %w", err)
	}
	if cfg.storageGrants, err = storageGrantsFromEnv(getenv); err != nil {
		return config{}, err
	}
	return cfg, nil
}

// loadIdentities loads the runtime domain identity and, during a rotation,
// its previous twin (the credential named <name>_previous beside it).
func loadIdentities(path string) ([]*agekey.Identity, error) {
	ids, err := sealdomain.LoadReaderIdentities(path)
	if err != nil {
		return nil, fmt.Errorf("secretd: runtime identity: %w", err)
	}
	return ids, nil
}

func run(ctx context.Context, log *slog.Logger) error {
	if err := role.Require("secretd", role.FromConfig("", "FAAS_SECRETD_ROLE"),
		role.RoleSingleBox, role.RoleControlPlane); err != nil {
		return err
	}
	cfg, err := configFromEnv(os.Getenv)
	if err != nil {
		return err
	}
	identities, err := loadIdentities(cfg.identityPath)
	if err != nil {
		return err
	}
	var postgresHMAC []byte
	if cfg.postgresHMACPath != "" {
		postgresHMAC, err = os.ReadFile(cfg.postgresHMACPath)
		if err != nil || len(postgresHMAC) < 32 || len(postgresHMAC) > 4096 {
			return errors.New("secretd: invalid PostgreSQL fingerprint key credential")
		}
	}
	var edgeIdentities, deliveryIdentities, buildIdentities []*agekey.Identity
	if cfg.edgeIdentityPath != "" {
		if edgeIdentities, err = sealdomain.LoadReaderIdentities(cfg.edgeIdentityPath); err != nil {
			return fmt.Errorf("secretd: edge identity: %w", err)
		}
	}
	if cfg.deliveryIdentityPath != "" {
		if deliveryIdentities, err = sealdomain.LoadReaderIdentities(cfg.deliveryIdentityPath); err != nil {
			return fmt.Errorf("secretd: delivery identity: %w", err)
		}
	}
	if cfg.buildIdentityPath != "" {
		if buildIdentities, err = sealdomain.LoadReaderIdentities(cfg.buildIdentityPath); err != nil {
			return fmt.Errorf("secretd: build identity: %w", err)
		}
	}
	var consumerIdentities []*agekey.Identity
	if cfg.consumerIdentityPath != "" {
		if consumerIdentities, err = sealdomain.LoadReaderIdentities(cfg.consumerIdentityPath); err != nil {
			return fmt.Errorf("secretd: consumer identity: %w", err)
		}
	}
	var controlIdentities []*agekey.Identity
	if cfg.controlIdentityPath != "" {
		if controlIdentities, err = sealdomain.LoadReaderIdentities(cfg.controlIdentityPath); err != nil {
			return fmt.Errorf("secretd: control identity: %w", err)
		}
	}
	var sandboxRecipient *agekey.Recipient
	if cfg.sandboxRecipientPath != "" {
		if sandboxRecipient, err = secretbox.LoadRecipient(cfg.sandboxRecipientPath); err != nil {
			return fmt.Errorf("secretd: sandbox credential recipient: %w", err)
		}
	}
	pool, err := db.OpenWithAppName(ctx, "", "faas-secretd")
	if err != nil {
		return fmt.Errorf("secretd: open database: %w", err)
	}
	defer pool.Close()
	pgState := state.NewPgStore(pool)
	store := secretpg.New(pool, pgState)

	// The handshake admits only registered compute nodes' leaves; the
	// handler maps the leaf's CN to the node and checks ownership or grant.
	nodes := wire.NewPGNodeVerifier(wire.NewPGNodeLoader(pool), log)
	if _, err := nodes.Refresh(ctx); err != nil {
		return fmt.Errorf("secretd: node registry: %w", err)
	}
	go func() {
		ch, err := db.SubscribeWithReconnect(ctx, pool, []string{db.NotifyComputeNodeChanged}, log)
		if err != nil {
			log.Error("secretd: node registry LISTEN failed", "err", err)
			return
		}
		if err := nodes.Run(ctx, ch); err != nil && !errors.Is(err, context.Canceled) {
			log.Error("secretd: node registry watch exited", "err", err)
		}
	}()
	go sweepGrants(ctx, store, log)

	tlsCfg, err := wire.LoadServerTLSConfigWithPrefixAndVerifier("secretd_", cfg.certPath, cfg.keyPath, cfg.caPath, secretd.PostgresClientVerifier{Nodes: nodes})
	if err != nil {
		return fmt.Errorf("secretd: server TLS: %w", err)
	}
	lis, err := wire.Listen(ctx, cfg.listen, tlsCfg)
	if err != nil {
		return fmt.Errorf("secretd: listen %s: %w", cfg.listen, err)
	}
	ops := wire.NewOpsMetrics("secretd")
	metrics, err := secretd.NewMetrics(ops.Registry())
	if err != nil {
		return fmt.Errorf("secretd: register metrics: %w", err)
	}
	if cfg.metricsAddr != "" {
		stopMetrics := serveMetrics(ctx, cfg.metricsAddr, ops.Handler(), log)
		defer stopMetrics()
	}
	signer, closeSigner, err := cfg.storageGrants.signer(ctx)
	if err != nil {
		return err
	}
	defer closeSigner()
	srv := grpc.NewServer(wire.ServerCredsOrEmpty(tlsCfg)...)
	secretdpb.RegisterSecretdServer(srv, secretd.NewServer(store, identities, cfg.appsPerNodeHour, log).
		WithStorageGrants(storageGrantStore(store, signer), signer).
		RequireReferences(cfg.requireReferences).WithMetrics(metrics).WithEdgeIdentities(edgeIdentities).
		WithDeliveryIdentities(deliveryIdentities).WithBuildIdentities(buildIdentities).WithConsumerIdentities(consumerIdentities).
		WithBuildRegistryScope(cfg.buildRegistryScope).
		WithInternalServiceKey(clusterKeyLoader(pgState, controlIdentities)).
		WithPostgresVerification(postgresHMAC, managedpostgres.VerifyCredentialSQL).
		WithSandboxCredentialRecipient(sandboxRecipient))
	go func() {
		<-ctx.Done()
		srv.GracefulStop()
	}()
	log.Info("secretd: serving", "listen", cfg.listen, "identities", len(identities), "edge_identities", len(edgeIdentities),
		"delivery_identities", len(deliveryIdentities), "build_identities", len(buildIdentities),
		"storage_grants", cfg.storageGrants.backend)
	if err := srv.Serve(lis); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
		return fmt.Errorf("secretd: serve: %w", err)
	}
	return nil
}

// serveMetrics serves /metrics on addr, a loopback address the control
// plane's Prometheus scrapes. It carries counts only, never app ids.
func serveMetrics(ctx context.Context, addr string, h http.Handler, log *slog.Logger) func() {
	mux := http.NewServeMux()
	mux.Handle("/metrics", h)
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("secretd: metrics http", "err", err)
		}
	}()
	log.Info("secretd: metrics listening", "addr", addr)
	return func() {
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}
}

type grantSweeper interface {
	DeleteExpiredGrants(ctx context.Context, before time.Time) (int64, error)
}

func sweepGrants(ctx context.Context, store grantSweeper, log *slog.Logger) {
	t := time.NewTicker(grantSweepInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if n, err := store.DeleteExpiredGrants(ctx, time.Now()); err != nil {
				log.Warn("secretd: sweep expired grants", "err", err)
			} else if n > 0 {
				log.Info("secretd: swept expired grants", "deleted", n)
			}
		}
	}
}

// clusterKeyLoader opens the cluster signing key with the control seal
// domain (ADR-20261110210000 slice 3k); nil without the identity.
func clusterKeyLoader(store *state.PgStore, identities []*agekey.Identity) secretd.InternalServiceKeyLoader {
	if len(identities) == 0 {
		return nil
	}
	return func(ctx context.Context) (ed25519.PrivateKey, string, error) {
		row, err := store.LoadClusterSigningKey(ctx)
		if err != nil {
			return nil, "", fmt.Errorf("secretd: load cluster signing key: %w", err)
		}
		return internalsvc.OpenClusterKey(row.SealedBlob, row.PublicKeyPEM, row.KeyID, identities)
	}
}
