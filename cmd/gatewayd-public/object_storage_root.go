package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/state"
)

// publicObjectStorageRoot serves public bucket reads and policy-controlled
// uploads on app hostnames in front of next. The edge store implements every
// store the handlers take (edge_store_contract.go), so both are always on.
//
// Upload keys are resolved by apid (credentials, ADR 20261029202403): their
// stored hashes are keyed by a secret only apid holds.
func publicObjectStorageRoot(store *state.EdgeStore, credentials objectstorage.UploadAuthenticator, registry *objectstorage.Registry, reads *objectstorage.ReadAdmitter,
	hostLookups *objectstorage.HostLookupBudget, clientKey func(*http.Request) string, enabled, tenantSurfaces func() bool, domains hostidentity.Domains, next http.Handler, derive *objectstorage.DeriveConfig, log *slog.Logger) (http.Handler, error) {
	publicHandler, err := publicObjectReads(store, registry, reads, nil, hostLookups, clientKey, enabled, tenantSurfaces, domains, next, derive, log)
	if err != nil {
		return nil, err
	}
	upload, err := objectstorage.NewUploadHandler(objectstorage.UploadConfig{
		Store: store, Routes: store, Buckets: store, Authenticator: credentials,
		Registry: registry, Accounting: store, RequestMetrics: store, Enabled: enabled, TenantSurfacesEnabled: tenantSurfaces,
		AppsDomain: domains.Apps, Next: publicHandler, Log: log,
	})
	if err != nil {
		return nil, fmt.Errorf("gatewayd-public: object upload handler: %w", err)
	}
	log.Info("gatewayd-public: policy-controlled object uploads enabled")
	log.Info("gatewayd-public: public object storage reads enabled")
	return upload, nil
}

// publicObjectReads serves public bucket reads on app hostnames in front of
// next. transfers paces their bodies; nil leaves them unpaced. hostLookups
// bounds host lookups for names never seen naming an app. derive, when set,
// renders or forwards a miss a bucket's derive rule matches
// (ADR-20261207225454).
func publicObjectReads(store *state.EdgeStore, registry *objectstorage.Registry, reads *objectstorage.ReadAdmitter, transfers *objectstorage.TransferLimiter,
	hostLookups *objectstorage.HostLookupBudget, clientKey func(*http.Request) string, enabled, tenantSurfaces func() bool, domains hostidentity.Domains, next http.Handler, derive *objectstorage.DeriveConfig, log *slog.Logger) (http.Handler, error) {
	h, err := objectstorage.NewPublicReadHandler(objectstorage.PublicReadConfig{
		Store: store, Registry: registry, RequestMetrics: store, Accounting: store, ReadAdmitter: reads, ClientKey: clientKey,
		Transfers: transfers, HostLookups: hostLookups, Enabled: enabled, TenantSurfacesEnabled: tenantSurfaces, AppsDomain: domains.Apps, Next: next, Derive: derive, Log: log,
	})
	if err != nil {
		return nil, fmt.Errorf("gatewayd-public: public object storage handler: %w", err)
	}
	return h, nil
}

// startObjectStorageFence keeps public object routes closed while a restore
// fence is (ADR-20261025111015 amendment), as the S3 gateway does. The
// returned func reports whether the fence is open.
func startObjectStorageFence(ctx context.Context, store *state.EdgeStore, log *slog.Logger) func() bool {
	fence := runtimeconfig.NewObjectStorageFence(store, log)
	if err := fence.Check(ctx); err != nil {
		log.Warn("gatewayd-public: initial object storage fence read failed", "err", err)
	}
	go fence.Run(ctx)
	return fence.Open
}

// startPublicReadAdmitter admits public bucket reads from cached decisions
// with batched counts under gateway-safety accounting, against the anonymous
// share of the account's ceilings (ADR-20261030075301 step 2). Its flush loop
// outlives ctx's cancellation; stop ends it after a last flush, so call stop
// after the servers stop and before the pool closes. Other accounting modes
// keep the locking admission.
func startPublicReadAdmitter(ctx context.Context, store *state.EdgeStore, registry *objectstorage.Registry, metrics prometheus.Registerer, log *slog.Logger) (reads *objectstorage.ReadAdmitter, stop func()) {
	if !registry.Accounting.GatewaySafety() {
		return nil, func() {}
	}
	reads = objectstorage.NewNamedReadAdmitter(store, registry.Accounting.AnonymousReadPolicy(), nil, "gatewayd_public_object")
	metrics.MustRegister(reads.Collectors()...)
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	go func() {
		defer close(done)
		reads.Run(ctx, func(err error) { log.Warn("gatewayd-public: public read usage flush failed", "err", err) })
	}()
	return reads, func() {
		cancel()
		<-done
	}
}

// publicReadClientKey names an anonymous public read's client by the
// canonical client address behind the trusted ingress (CF-Connecting-IP via
// cloudflareClientIP), as the edge's per-address request limit does, for the
// per-client public read limit (object storage audit OS-5).
func publicReadClientKey(trusted []netip.Prefix) func(*http.Request) string {
	return func(r *http.Request) string {
		ip, _ := gateway.CanonicalForwardingContext(r, trusted)
		if addr, err := netip.ParseAddr(ip); err == nil {
			return addr.Unmap().String()
		}
		return ""
	}
}
