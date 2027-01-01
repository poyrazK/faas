package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/tcpmetrics"
)

// newServiceTCPTargetResolver maps a service address to an app in the
// caller's storage namespace (ADR-576). The namespace comes from the caller
// row, never the connection. Organization ownership must also match because
// apps from separate organizations can share a creator's namespace.
func newServiceTCPTargetResolver(store state.Store) gateway.ServiceTCPTargetResolver {
	return func(ctx context.Context, callerAppID string, address netip.Addr) (gateway.ServiceTCPTarget, bool, error) {
		index, ok := api.ServiceAddressIndexOf(address)
		if !ok || !isAppID(callerAppID) {
			return gateway.ServiceTCPTarget{}, false, nil
		}
		caller, err := store.AppByID(ctx, callerAppID)
		if errors.Is(err, state.ErrNotFound) {
			return gateway.ServiceTCPTarget{}, false, nil
		}
		if err != nil {
			return gateway.ServiceTCPTarget{}, false, fmt.Errorf("service TCP: load caller: %w", err)
		}
		if caller.Status == state.AppDeleted || caller.AccountID == "" {
			return gateway.ServiceTCPTarget{}, false, nil
		}
		app, err := store.AppByServiceAddressIndex(ctx, caller.AccountID, index)
		if errors.Is(err, state.ErrNotFound) {
			return gateway.ServiceTCPTarget{}, false, nil
		}
		if err != nil {
			return gateway.ServiceTCPTarget{}, false, fmt.Errorf("service TCP: resolve address: %w", err)
		}
		if app.Status == state.AppDeleted || !state.SameAppResourceOwner(caller, app) || routeOnlyApp(app) {
			return gateway.ServiceTCPTarget{}, false, nil
		}
		resolved, routable, err := (pgRouter{store: store}).toApp(ctx, app)
		if err != nil {
			return gateway.ServiceTCPTarget{}, false, fmt.Errorf("service TCP: project target: %w", err)
		}
		if !routable {
			return gateway.ServiceTCPTarget{}, false, nil
		}
		// Mirror the public edge's lifecycle gate: past_due still serves.
		if resolved.MaintenanceMode || resolved.SecurityQuarantined || resolved.AccountAbuseHeld ||
			resolved.AccountStatus == string(state.AccountSuspended) ||
			resolved.AccountStatus == string(state.AccountDeletedPending) {
			return gateway.ServiceTCPTarget{}, false, gateway.ErrServiceTCPTargetUnavailable
		}
		live, err := store.LiveDeployments(ctx, app.ID)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return gateway.ServiceTCPTarget{}, false, fmt.Errorf("service TCP: live deployments: %w", err)
		}
		result := gateway.ServiceTCPTarget{
			AppID:       app.ID,
			AccountID:   app.AccountID,
			Plan:        resolved.Plan,
			TCPPorts:    serviceTCPPorts(app, live),
			IdleTimeout: serviceTCPIdleTimeout(resolved),
		}
		// A managed Redis cache gets the RESP-aware session (ADR-20261116192126).
		if caches, ok := store.(state.ManagedValkeyStore); ok {
			if _, cacheErr := caches.GetManagedValkeyCache(ctx, app.ID); cacheErr == nil {
				result.Redis = true
			} else if !errors.Is(cacheErr, state.ErrNotFound) {
				return gateway.ServiceTCPTarget{}, false, fmt.Errorf("service TCP: managed cache: %w", cacheErr)
			}
		}
		if caller.PreviewOfSlug != "" && caller.PreviewPrNumber == 0 {
			member, memberErr := store.ScenarioTestMemberByApp(ctx, caller.ID)
			if memberErr != nil && !errors.Is(memberErr, state.ErrNotFound) {
				return gateway.ServiceTCPTarget{}, false, memberErr
			}
			if memberErr == nil {
				targetMember, targetErr := store.ScenarioTestMemberByApp(ctx, app.ID)
				if targetErr != nil || targetMember.RunID != member.RunID || targetMember.AccountID != member.AccountID {
					return gateway.ServiceTCPTarget{}, false, gateway.ErrServiceProxyDenied
				}
				result.ScenarioTestRunID = member.RunID
				result.ScenarioWorkload = targetMember.Workload
			}
		}
		return result, true, nil
	}
}

// newServiceTCPPinnedPortsResolver exposes only the pinned deployment's frozen
// listener intent and serving port, even after it becomes a retained release.
func newServiceTCPPinnedPortsResolver(store state.Store) func(context.Context, string, string) ([]int, error) {
	return func(ctx context.Context, appID, deploymentID string) ([]int, error) {
		app, err := store.AppByID(ctx, appID)
		if err != nil {
			return nil, err
		}
		dep, err := store.DeploymentByID(ctx, deploymentID)
		if err != nil {
			return nil, err
		}
		if app.Status == state.AppDeleted || dep.AppID != appID || dep.Status != state.DeployLive || dep.ParkedReason == string(state.ParkReasonSecurityScanRegressed) {
			return nil, gateway.ErrServiceTCPTargetUnavailable
		}
		app, err = state.ResolveAppForDeployment(ctx, store, app, dep)
		if err != nil {
			return nil, err
		}
		dep.TrafficPercent = api.DeploymentTrafficPercentTotal
		return serviceTCPPorts(app, []state.Deployment{dep}), nil
	}
}

// serviceTCPPorts is what a service address exposes: every TCP listener the
// app declares, internal ones included, plus each traffic-bearing
// deployment's serving port. Image EXPOSE lists are not persisted beyond the
// serving port they seed, so a multi-listener image declares its extra ports
// through the app's ports (or compose expose:).
func serviceTCPPorts(app state.App, live []state.Deployment) []int {
	var out []int
	add := func(port int) {
		if port >= 1 && port <= 65535 && !slices.Contains(out, port) {
			out = append(out, port)
		}
	}
	for _, port := range app.Manifest.Ports {
		if port.EffectiveProtocol() == api.WorkloadPortTCP {
			add(port.Port)
		}
	}
	for _, dep := range live {
		if dep.TrafficPercent <= 0 {
			continue
		}
		port := sched.DeploymentRuntimePort(dep)
		if port == 0 {
			port = app.Manifest.Port
		}
		if port == 0 {
			port = api.DefaultAppPort
		}
		add(port)
	}
	slices.Sort(out)
	return out
}

// serviceTCPIdleTimeout is the target's idle timeout: an idle session should
// keep a target awake no longer than an idle HTTP app stays up.
func serviceTCPIdleTimeout(app gateway.App) time.Duration {
	seconds := app.IdleTimeoutS
	if seconds <= 0 {
		if limits, ok := api.LimitsFor(app.Plan); ok {
			seconds = limits.DefaultIdleTimeoutS(string(app.Type))
		}
	}
	if seconds <= 0 {
		return api.StreamingIdleTimeoutDefault
	}
	return time.Duration(seconds) * time.Second
}

// validateServiceTCPListen pins the service TCP proxy to the reserved port
// on the same tenant-bridge address as the HTTP service proxy, which is
// where the host DNAT sends service-address traffic.
func validateServiceTCPListen(addr, serviceProxyAddr string) error {
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("gatewayd: service_tcp_listen must be host:port: %w", err)
	}
	if port, err := strconv.Atoi(portText); err != nil || port != api.ServiceTCPProxyPort {
		return fmt.Errorf("gatewayd: service_tcp_listen must use reserved port %d", api.ServiceTCPProxyPort)
	}
	if strings.TrimSpace(serviceProxyAddr) == "" {
		return errors.New("gatewayd: service_tcp_listen requires service_proxy_listen (identity and authorization are shared)")
	}
	bridge, err := serviceProxyBridgeIP(serviceProxyAddr)
	if err != nil {
		return fmt.Errorf("gatewayd: service_proxy_listen: %w", err)
	}
	if ip, err := netip.ParseAddr(host); err != nil || ip != bridge {
		return fmt.Errorf("gatewayd: service_tcp_listen must bind the service proxy bridge address %s", bridge)
	}
	return nil
}

// startServiceTCPProxy serves private TCP service addresses until ctx ends.
// startServiceTCPProxy returns drain, which a hand-off's old generation
// calls to stop accepting and wait, within its ctx, for open sessions
// (ADR-1736). Cancelling the run ctx still closes them at once.
func startServiceTCPProxy(ctx context.Context, deps runDeps, addr string, services *gateway.ServiceProxy, store state.Store, nodeName string, errc chan<- error, log *slog.Logger) (drain func(context.Context) error, err error) {
	if deps.nodeCache == nil || deps.metrics == nil {
		return nil, errors.New("gatewayd: service_tcp_listen needs the vmmd node cache and metrics")
	}
	metrics := tcpmetrics.New(deps.metrics.Registry(), "gatewayd_internal_service")
	forwarder := gateway.TCPForwarder{Nodes: deps.nodeCache.cache, Metrics: metrics}
	// Managed Redis usage samples (ADR-20261116192126 amendment 2); nil on a
	// store that cannot hold them.
	redisStats := gateway.NewRedisStatsRecorder(store, log)
	go redisStats.Run(ctx)
	proxy, err := gateway.NewServiceTCPProxy(gateway.ServiceTCPProxyConfig{
		Services:           services,
		ResolveChaos:       newServiceTCPChaosResolver(store),
		Resolve:            newServiceTCPTargetResolver(store),
		ResolvePinnedPorts: newServiceTCPPinnedPortsResolver(store),
		Forward: func(ctx context.Context, conn net.Conn, target gateway.Target, idle time.Duration) error {
			session := forwarder
			session.IdleTimeout = idle
			return session.ServeConnAwaitingDial(ctx, conn, target)
		},
		OriginalDestination:    gateway.TCPOriginalDestination,
		AddressCIDR:            api.ServiceAddressCIDR(),
		ReservedPorts:          api.ServiceTCPReservedPorts(),
		SessionsPerAccount:     func(plan api.Plan) int { return plan.ServiceTCPSessionsPerAccount() },
		MaxSessions:            api.ServiceTCPSessionsPerNodeMax,
		WakeTimeout:            api.ServiceTCPWakeTimeout,
		Metrics:                metrics,
		Log:                    log,
		RedisStats:             redisStats,
		CacheEnvironmentAllows: newServiceTCPCacheEnvironmentCheck(store),
		CacheReadOnly:          newServiceTCPCacheReadOnlyCheck(store, nodeName),
		Sandboxes:              newServiceTCPSandboxes(deps, store),
	})
	if err != nil {
		return nil, fmt.Errorf("gatewayd: service TCP proxy: %w", err)
	}
	listener, err := deps.listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("gatewayd: service TCP listen %s: %w", addr, err)
	}
	var draining atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		log.Info("gatewayd private service TCP listening", "addr", addr, "service_address_cidr", api.ServiceAddressCIDR().String())
		if err := proxy.Serve(ctx, listener); err != nil && ctx.Err() == nil && !draining.Load() {
			errc <- err
		}
	}()
	return func(drainCtx context.Context) error {
		draining.Store(true)
		_ = listener.Close() // Serve then waits for its sessions
		select {
		case <-done:
			return nil
		case <-drainCtx.Done():
			return drainCtx.Err()
		}
	}, nil
}

// newServiceTCPCacheEnvironmentCheck admits a caller to a managed cache only
// from the environment its binding serves (ADR-20261116192126 amendment 5).
// A caller without a binding (a standalone app under the account policy)
// reaches a cache from production only. A caller with no deployment is a
// legacy production instance.
//
// Answers are kept for cacheEnvironmentFresh, so a pool opening many short
// connections does not read Postgres twice per connection, and a read that
// fails falls back to an answer up to cacheEnvironmentStale old (code review
// 2026-12-05). A binding change reaches the proxy within the fresh window.
func newServiceTCPCacheEnvironmentCheck(store state.Store) func(context.Context, string, string, string) (bool, error) {
	grants, ok := store.(state.ManagedValkeyGrantStore)
	if !ok {
		return nil
	}
	check := cacheEnvironmentCheck(store, grants)
	memo := &cacheEnvironmentMemo{entries: map[string]cacheEnvironmentAnswer{}}
	return func(ctx context.Context, callerAppID, callerDeploymentID, cacheAppID string) (bool, error) {
		key := callerAppID + "\x00" + callerDeploymentID + "\x00" + cacheAppID
		now := time.Now()
		cached, found := memo.get(key)
		if found && now.Sub(cached.at) < cacheEnvironmentFresh {
			return cached.allowed, nil
		}
		allowed, err := check(ctx, callerAppID, callerDeploymentID, cacheAppID)
		if err != nil {
			if found && now.Sub(cached.at) < cacheEnvironmentStale {
				return cached.allowed, nil
			}
			return false, err
		}
		memo.put(key, cacheEnvironmentAnswer{allowed: allowed, at: now})
		return allowed, nil
	}
}

// newServiceTCPCacheReadOnlyCheck answers whether a caller address is a
// read-only `gregale redis connect` session (ADR-20261116192126 amendment
// 6). It is not memoized: a session must be read-only from its first
// command, and a cached "full" for a reused address could hand writes to a
// read-only session. It adds no new way to fail: the caller identity it
// follows already reads the same Postgres for every connection
// (LiveServiceCallersByHostIP) and refuses when it cannot. A store without
// the lookup admits every session as full, which only a store that cannot
// hold read-only sessions does.
func newServiceTCPCacheReadOnlyCheck(store state.Store, nodeName string) func(context.Context, string) (bool, error) {
	lookup, ok := store.(interface {
		AppTaskRedisReadOnlyByHostIP(ctx context.Context, nodeName, hostIP string) (bool, error)
	})
	if !ok {
		return nil
	}
	return func(ctx context.Context, remoteAddr string) (bool, error) {
		host, _, err := net.SplitHostPort(remoteAddr)
		if err != nil {
			host = remoteAddr
		}
		return lookup.AppTaskRedisReadOnlyByHostIP(ctx, nodeName, host)
	}
}

const (
	cacheEnvironmentFresh      = 15 * time.Second
	cacheEnvironmentStale      = 5 * time.Minute
	cacheEnvironmentMemoMaxLen = 10_000
)

type cacheEnvironmentAnswer struct {
	allowed bool
	at      time.Time
}

// cacheEnvironmentMemo keeps recent environment answers. It is cleared when
// it grows past cacheEnvironmentMemoMaxLen; answers are cheap to recompute.
type cacheEnvironmentMemo struct {
	mu      sync.Mutex
	entries map[string]cacheEnvironmentAnswer
}

func (m *cacheEnvironmentMemo) get(key string) (cacheEnvironmentAnswer, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	answer, ok := m.entries[key]
	return answer, ok
}

func (m *cacheEnvironmentMemo) put(key string, answer cacheEnvironmentAnswer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.entries) >= cacheEnvironmentMemoMaxLen {
		clear(m.entries)
	}
	m.entries[key] = answer
}

// cacheEnvironmentCheck reads the caller deployment's environment and the
// caller's binding to the cache.
func cacheEnvironmentCheck(store state.Store, grants state.ManagedValkeyGrantStore) func(context.Context, string, string, string) (bool, error) {
	return func(ctx context.Context, callerAppID, callerDeploymentID, cacheAppID string) (bool, error) {
		scope := api.DefaultEnvScope
		if callerDeploymentID != "" {
			dep, err := store.DeploymentByID(ctx, callerDeploymentID)
			if err != nil {
				return false, fmt.Errorf("load caller deployment: %w", err)
			}
			scope = dep.Scope
		}
		grant, err := grants.GetManagedValkeyCacheGrant(ctx, cacheAppID, callerAppID)
		if errors.Is(err, state.ErrNotFound) {
			return state.IsProductionScope(scope), nil
		}
		if err != nil {
			return false, fmt.Errorf("load cache binding: %w", err)
		}
		return state.ManagedValkeyGrantAllows(grant.Scope, scope), nil
	}
}
