package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	// serviceAddressLookupTTL matches the 5 s service DNS TTL: an answer is
	// never served from cache for longer than a guest may cache it.
	serviceAddressLookupTTL = 5 * time.Second
	// serviceAddressLookupMaxEntries bounds the cache; past it, expired
	// entries are dropped and, if none were, the cache restarts.
	serviceAddressLookupMaxEntries = 8192
)

// newServiceAddressLookup decides which service address DNS hands a caller
// (ADR-576). It answers only when all of these hold, and otherwise leaves the
// tenant-bridge answer in place:
//   - the source address maps to one live instance on this node, or, when no
//     serving row claims it, booting names the booting instance vmmd owns it
//     for (the service proxy's booting caller, ADR-20261026150000);
//   - that instance was created at or after the node's readiness stamp, so
//     its namespace admits the service block;
//   - the name resolves, with the HTTP mesh's preview and scenario scoping,
//     to a live app in the caller's account that holds an address.
//
// The caller lookup is never cached: host addresses are recycled when
// instances die, and a cached source-keyed answer could hand one caller
// another's target. Only the name resolution is cached, per caller app, for
// the DNS TTL; refusals are cached like answers.
func newServiceAddressLookup(store state.Store, nodeName string, booting bootingServiceAddressCallerLookup, log *slog.Logger) gateway.ServiceAddressLookup {
	resolve := newServiceProxyResolver(store)
	cache := &serviceAddressCache{now: time.Now, entries: make(map[serviceAddressCacheKey]serviceAddressCacheEntry)}
	return func(ctx context.Context, remoteAddr, service string) (netip.Addr, bool) {
		caller, err := serviceAddressCaller(ctx, store, nodeName, remoteAddr, booting)
		if err != nil || !caller.ServiceAddressCapable() {
			return netip.Addr{}, false
		}
		key := serviceAddressCacheKey{callerAppID: caller.AppID, callerDeploymentID: caller.DeploymentID, service: service}
		if addr, ok, hit := cache.get(key); hit {
			return addr, ok
		}
		addr, ok := resolveServiceAddress(ctx, store, resolve, caller, service, log)
		cache.put(key, addr, ok)
		return addr, ok
	}
}

// serviceAddressCaller names the live or booting instance behind remoteAddr.
func serviceAddressCaller(ctx context.Context, store interface {
	ServiceAddressCallerByHostIP(ctx context.Context, nodeName, hostIP string) (state.ServiceAddressCaller, error)
}, nodeName, remoteAddr string, booting bootingServiceAddressCallerLookup) (state.ServiceAddressCaller, error) {
	host := strings.TrimSpace(remoteAddr)
	if parsed, _, err := net.SplitHostPort(host); err == nil {
		host = parsed
	}
	caller, err := store.ServiceAddressCallerByHostIP(ctx, nodeName, host)
	if errors.Is(err, state.ErrNotFound) && booting != nil {
		// A cold boot runs the app before its row carries a host address;
		// without this, a client the app opens at startup gets the bridge
		// answer and the bridge resets its port.
		if caller, ok := booting(ctx, host); ok {
			return caller, nil
		}
	}
	return caller, err
}

// bootingServiceAddressCallerLookup names the booting instance behind a
// source address that no serving row claims.
type bootingServiceAddressCallerLookup func(ctx context.Context, hostIP string) (state.ServiceAddressCaller, bool)

type bootingServiceAddressStore interface {
	InstanceByID(context.Context, string) (state.Instance, error)
	AppByID(context.Context, string) (state.App, error)
	ComputeNodeServiceAddressReadyAt(context.Context, string) (*time.Time, error)
}

func newBootingServiceAddressCallerLookup(store bootingServiceAddressStore, clients vmmdClientLookup, localNode *localNodeID) bootingServiceAddressCallerLookup {
	return func(ctx context.Context, hostIP string) (state.ServiceAddressCaller, bool) {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		nodeID, err := localNode.Get(ctx)
		if err != nil {
			return state.ServiceAddressCaller{}, false
		}
		client, closer, ok := clients.ClientFor(ctx, nodeID)
		if !ok {
			localNode.Forget()
			return state.ServiceAddressCaller{}, false
		}
		defer func() { _ = closer.Close() }()
		return bootingServiceAddressCaller(ctx, store, client, nodeID, hostIP)
	}
}

// bootingServiceAddressCaller is the service DNS caller for a booting guest.
// The row's started_at is set when schedd creates it, before vmmd builds the
// namespace, so the readiness gate stays conservative.
func bootingServiceAddressCaller(ctx context.Context, store bootingServiceAddressStore, client resolveServiceCallerClient, nodeID, hostIP string) (state.ServiceAddressCaller, bool) {
	live, err := client.ResolveServiceCaller(ctx, &vmmdpb.ResolveServiceCallerRequest{SourceIp: hostIP})
	if err != nil {
		return state.ServiceAddressCaller{}, false
	}
	instance, ok, err := bootingInstance(ctx, store, live, nodeID)
	if err != nil || !ok {
		return state.ServiceAddressCaller{}, false
	}
	app, err := store.AppByID(ctx, instance.AppID)
	if err != nil || app.Status == state.AppDeleted {
		return state.ServiceAddressCaller{}, false
	}
	readyAt, err := store.ComputeNodeServiceAddressReadyAt(ctx, nodeID)
	if err != nil {
		return state.ServiceAddressCaller{}, false
	}
	return state.ServiceAddressCaller{AppID: app.ID, AccountID: app.AccountID, DeploymentID: instance.DeploymentID,
		StartedAt: instance.StartedAt, NodeReadyAt: readyAt}, true
}

func resolveServiceAddress(ctx context.Context, store state.Store, resolve gateway.ServiceProxyResolver, caller state.ServiceAddressCaller, service string, log *slog.Logger) (netip.Addr, bool) {
	targetAppID := ""
	{
		route, managed, found, err := resolveFrozenProjectBinding(ctx, store, caller.AppID, caller.DeploymentID, service)
		if err == nil && !managed {
			if bindingStore, ok := store.(state.EnvironmentGitOpsServiceBindingStore); ok {
				route, managed, found, err = bindingStore.ResolveEnvironmentGitOpsServiceBinding(ctx, caller.AppID, caller.DeploymentID, service)
			}
		}
		if err != nil {
			log.Debug("gatewayd: GitOps service address lookup fell back to the bridge", "service", service, "err", err)
			return netip.Addr{}, false
		}
		if managed {
			if !found || route.TargetAppID == "" {
				return netip.Addr{}, false
			}
			targetAppID = route.TargetAppID
		}
	}
	if targetAppID == "" {
		target, found, err := resolve(ctx, caller.AppID, service)
		if err != nil {
			log.Debug("gatewayd: service address lookup fell back to the bridge", "service", service, "err", err)
			return netip.Addr{}, false
		}
		if !found || target.AppID == "" {
			return netip.Addr{}, false
		}
		targetAppID = target.AppID
	}
	app, err := store.AppByID(ctx, targetAppID)
	source, sourceErr := store.AppByID(ctx, caller.AppID)
	// Synthetic addresses are indexed within a storage namespace. A company
	// spanning several namespaces must use the app-ID-based service bridge.
	if err != nil || sourceErr != nil || source.AccountID != caller.AccountID || app.AccountID != caller.AccountID || source.Status == state.AppDeleted || app.Status == state.AppDeleted || !state.SameAppResourceOwner(source, app) {
		return netip.Addr{}, false
	}
	index, err := store.AppServiceAddressIndex(ctx, app.ID)
	if err != nil {
		return netip.Addr{}, false
	}
	return api.ServiceAddressForIndex(index)
}

type serviceAddressCacheKey struct{ callerAppID, callerDeploymentID, service string }

type serviceAddressCacheEntry struct {
	addr    netip.Addr
	ok      bool
	expires time.Time
}

type serviceAddressCache struct {
	now     func() time.Time
	mu      sync.Mutex
	entries map[serviceAddressCacheKey]serviceAddressCacheEntry
}

func (c *serviceAddressCache) get(key serviceAddressCacheKey) (netip.Addr, bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, hit := c.entries[key]
	if !hit || !c.now().Before(entry.expires) {
		return netip.Addr{}, false, false
	}
	return entry.addr, entry.ok, true
}

func (c *serviceAddressCache) put(key serviceAddressCacheKey, addr netip.Addr, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if len(c.entries) >= serviceAddressLookupMaxEntries {
		for k, entry := range c.entries {
			if !now.Before(entry.expires) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= serviceAddressLookupMaxEntries {
			c.entries = make(map[serviceAddressCacheKey]serviceAddressCacheEntry)
		}
	}
	c.entries[key] = serviceAddressCacheEntry{addr: addr, ok: ok, expires: now.Add(serviceAddressLookupTTL)}
}
