// Command bridged owns unprivileged tunnels that customers open: development
// laptops and sandbox connectors (ADR-20261226073706). Public ingress stays with gatewayd-public and apid; bridged binds only loopback.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/credhash"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/devbridge"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/role"
	"github.com/onebox-faas/faas/pkg/sandboxconnector"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/wire"
)

func main() { wire.Daemon("bridged", run) }

func run(ctx context.Context, log *slog.Logger) error {
	// ADR 20261029202403 amendment 1: the dev-bridge credential ring: bridged checks dev-bridge tokens.
	if err := credhash.Install(os.Getenv, credhash.FamilyDevBridge); err != nil {
		return fmt.Errorf("bridged: %w", err)
	}
	if err := role.Require("bridged", role.FromConfig("", "FAAS_BRIDGED_ROLE"), role.RoleSingleBox, role.RoleControlPlane); err != nil {
		return err
	}
	devBridge, connectors := os.Getenv("FAAS_DEV_BRIDGE_ENABLED") == "1", os.Getenv("FAAS_SANDBOX_CONNECTORS") == "1"
	if !devBridge && !connectors {
		return errors.New("bridged: neither the development bridge nor sandbox connectors are enabled")
	}
	address := os.Getenv("FAAS_DEV_BRIDGE_ADDR")
	if address == "" {
		address = "127.0.0.1:9098"
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return errors.New("bridged: listener must be loopback")
	}
	pool, err := db.OpenReadOnlyWithAppName(ctx, "", "bridged")
	if err != nil {
		return fmt.Errorf("bridged database: %w", err)
	}
	defer pool.Close()
	handler := &relayHandler{}
	if devBridge {
		if handler.dev, err = devBridgeHandler(pool); err != nil {
			return err
		}
	}
	if connectors {
		handler.connectors = sandboxconnector.NewServer(sandboxconnector.NewRelay(), connectorStore{agentstore.New(pool)}, log)
	}
	server := &http.Server{Addr: address, Handler: handler, ReadHeaderTimeout: 10 * time.Second, MaxHeaderBytes: api.DevBridgeMaxHeaderBytes, BaseContext: func(net.Listener) context.Context { return ctx }}
	listener, err := wire.ListenInherited("tcp", address)
	if err != nil {
		return fmt.Errorf("bridged: listen %s: %w", address, err)
	}
	if err := wire.RequireInheritedListenersClaimed("bridged"); err != nil {
		_ = listener.Close()
		return err
	}
	log.Info("relay listening", "address", address, "dev_bridge", devBridge, "sandbox_connectors", connectors)
	// Waits for in-flight bridge requests; returning when ListenAndServe did
	// exited the process under them on every restart.
	return wire.ServeUntilShutdown(ctx, server, listener, 5*time.Second)
}

// devBridgeHandler serves developers' laptop connections (ADR-378).
func devBridgeHandler(pool *pgxpool.Pool) (http.Handler, error) {
	store := state.NewPgStore(pool)
	lookup := relayLookup(store)
	relay := devbridge.NewRelay(api.DevBridgeMaxConcurrentRequests).WithUpgradeLimits(devbridge.UpgradeLimits{
		MaxConnections: api.DevBridgeMaxUpgradedConnections,
		IdleTimeout:    api.DevBridgeUpgradeIdleTimeout,
		MaxBytes:       api.DevBridgeUpgradeMaxBytes,
	})
	dependencyGateway := os.Getenv("FAAS_DEV_BRIDGE_GATEWAY_URL")
	if dependencyGateway == "" {
		dependencyGateway = "http://127.0.0.1:8080"
	}
	target, err := url.Parse(dependencyGateway)
	if err != nil {
		return nil, errors.New("bridged: invalid dependency gateway URL")
	}
	ip := net.ParseIP(target.Hostname())
	if ip == nil || !ip.IsLoopback() || (target.Scheme != "http" && target.Scheme != "https") || target.User != nil || target.RawQuery != "" || target.Fragment != "" || (target.Path != "" && target.Path != "/") {
		return nil, errors.New("bridged: invalid dependency gateway URL")
	}
	dependencies := httputil.NewSingleHostReverseProxy(target) //nolint:gosec // Operator configuration is restricted above to a literal loopback origin.
	director := dependencies.Director                          //nolint:staticcheck // SA1019: retain the qualified forwarding contract during the compiler patch.
	dependencies.Director = func(r *http.Request) {            //nolint:staticcheck // SA1019: supported Go 1.26 API; Rewrite migration needs forwarding-contract qualification.
		director(r)
		r.Host = gateway.BuildEnvironmentHost(hostidentity.DeploySuffix(), r.Header.Get("X-Gregale-Dev-Environment"), r.Header.Get("X-Gregale-Dev-Dependency"))
		r.Header.Del("X-Gregale-Dev-Environment")
		r.Header.Del("X-Gregale-Dev-Dependency")
		r.Header.Del("X-Gregale-Dev-Account")
	}
	dependencies.FlushInterval = -1
	return devbridge.NewServer(relay, lookup, dependencies), nil
}
