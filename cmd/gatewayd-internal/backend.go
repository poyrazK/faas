package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/state"
)

// pgRouter adapts state.Store to gateway.Router: it resolves a request hostname
// to its routing app. gatewayd only ever READS these tables — apid owns apps and
// domains, schedd owns instances (CLAUDE.md §Component ownership).
type pgRouter struct {
	store publicHostAppStore
	// appsSuffix is the configured public suffix in leading-dot form. A host
	// under it is a platform subdomain whose label is the app slug; anything
	// else is a custom domain resolved through the domains table.
	appsSuffix string
	// deploySuffix is the dedicated deployment-preview wildcard suffix. It is
	// separate from appsSuffix because production app hosts may live under
	// *.apps.gregale.dev while deployment URLs live under *.gregale.dev.
	deploySuffix string
	// tenantSurfacesEnabled is the durable runtime gate. Tests and legacy
	// callers may leave it nil, in which case the historical environment
	// accessor remains the fallback.
	tenantSurfacesEnabled func() bool
	// fullEnvironmentClones gates the full-clone readiness read for stage
	// URLs (ADR-590). Nil keeps the read; while no full clone can be admitted
	// the live router skips a lookup that always misses.
	fullEnvironmentClones func() bool
	// cachedHostPolicy keeps host resolution on the route cache even when the
	// store can open an ADR-570 public host snapshot. Production sets it unless
	// FAAS_TRAFFIC_AUTHORITATIVE_HOST_POLICY is enabled; fixtures leave it
	// false to exercise the authoritative snapshot path.
	cachedHostPolicy bool
	// wafEmergencyExclusionReadFailures counts failed reads of an app's WAF
	// emergency exclusions, each of which fails the resolve
	// (ADR-20261202210153); nil in fixtures.
	wafEmergencyExclusionReadFailures prometheus.Counter
}

// snapshotStore returns the authoritative public host snapshot reader, or
// false when this router serves from the route cache.
func (r pgRouter) snapshotStore() (state.PublicHostPolicySnapshotStore, bool) {
	if r.cachedHostPolicy {
		return nil, false
	}
	store, ok := r.store.(state.PublicHostPolicySnapshotStore)
	return store, ok
}

var errProjectEnvironmentCloneNotReady = errors.New("project environment clone is not ready")

var errPlatformTenantSuspended = errors.New("platform tenant suspended")

var _ gateway.Router = pgRouter{}
var _ gateway.DynamicRouteHostMatcher = pgRouter{}
var _ gateway.PlatformTenantHostResolver = pgRouter{}

func (r pgRouter) tenantSurfacesOn() bool {
	if r.tenantSurfacesEnabled != nil {
		return r.tenantSurfacesEnabled()
	}
	return api.TenantSurfacesEnabled()
}

// ResolvePlatformTenantHost is an authoritative, uncached guard for warm
// custom-domain routes. It is deliberately not used for app or preview hosts.
func (r pgRouter) ResolvePlatformTenantHost(ctx context.Context, host string) (gateway.PlatformTenantHostBinding, bool, error) {
	if !r.tenantSurfacesOn() {
		return gateway.PlatformTenantHostBinding{}, false, nil
	}
	if _, ok := r.slugFor(host); ok {
		return gateway.PlatformTenantHostBinding{}, false, nil
	}
	if _, _, ok := gateway.DeploymentScopeFromHost(r.deploySuffix, host); ok {
		return gateway.PlatformTenantHostBinding{}, false, nil
	}
	if r.IsDynamicRouteHost(host) {
		return gateway.PlatformTenantHostBinding{}, false, nil
	}
	if _, ok := r.deploymentAliasLabelForHost(host); ok {
		return gateway.PlatformTenantHostBinding{}, false, nil
	}
	store, ok := r.store.(interface {
		PlatformTenantHostBinding(context.Context, string) (state.PlatformTenantHostBinding, error)
	})
	if !ok {
		return gateway.PlatformTenantHostBinding{}, false, errors.New("platform tenant host guard unavailable")
	}
	b, err := store.PlatformTenantHostBinding(ctx, host)
	if errors.Is(err, state.ErrNotFound) {
		return gateway.PlatformTenantHostBinding{}, false, nil
	}
	if err != nil {
		return gateway.PlatformTenantHostBinding{}, false, err
	}
	return gateway.PlatformTenantHostBinding{
		SurfaceID: b.SurfaceID, AppID: b.AppID, AccountID: b.AccountID,
		TenantID: b.TenantID, Active: b.Active, Verified: b.Verified, Suspended: b.Suspended,
	}, true, nil
}

// ResolveHost implements gateway.Router. A missing/unverified/deleted route is a
// clean ok=false (404); only an actual store failure returns a non-nil error.
func (r pgRouter) ResolveHost(ctx context.Context, host string) (gateway.App, bool, error) {
	if snapshot, ok := r.snapshotStore(); ok {
		return r.resolveHostSnapshot(ctx, snapshot, host)
	}
	return r.resolveHost(ctx, host)
}

func (r pgRouter) resolveHost(ctx context.Context, host string) (gateway.App, bool, error) {
	if environmentID, appID, matched := gateway.EnvironmentIDsFromHost(r.deploySuffix, host); matched {
		return r.environmentHost(ctx, environmentID, appID)
	}
	if revision, slug, matched := gateway.DeploymentScopeFromHost(r.deploySuffix, host); matched {
		return r.deploymentPreview(ctx, slug, revision)
	}
	if label, ok := r.deploymentAliasLabelForHost(host); ok {
		if app, found, err := r.deploymentAliasByHostLabel(ctx, label); err != nil || found {
			return app, found, err
		}
		reserved, err := r.deploymentAliasReserved(ctx, label)
		if err != nil || reserved {
			return gateway.App{}, false, err
		}
	}
	if slug, ok := r.slugFor(host); ok {
		return r.appBySlug(ctx, slug)
	}
	// Tenant surface (issue #879 / ADR-100 PR-B). Dark behind
	// FAAS_TENANT_SURFACES_ENABLED; a non-surface host or a
	// surface miss falls through to the legacy custom_domains
	// path. resolveTenantSurface owns the parser check + the
	// routing so ResolveHost stays ≤ 50 lines.
	enabled := r.tenantSurfacesOn()
	if enabled {
		app, ok, err := r.resolveTenantSurface(ctx, host)
		if errors.Is(err, errPlatformTenantSuspended) {
			return gateway.App{}, false, nil // claimed hostname: never fall through
		}
		if err != nil {
			return gateway.App{}, false, err
		}
		if ok {
			return app, true, nil
		}
	}
	return r.customDomain(ctx, host)
}

// IsDynamicRouteHost marks registered-environment URLs as uncached. Their
// target moves on promotion and disappears on environment deletion; resolving
// each request from the registry avoids serving a stale scope if a notifier is
// delayed or lost. Ordinary and immutable-deployment hosts keep their caches.
func (r pgRouter) IsDynamicRouteHost(host string) bool {
	_, _, matched := gateway.EnvironmentIDsFromHost(r.deploySuffix, host)
	return matched
}

func (r pgRouter) RequiresFreshHostPolicy() bool {
	_, authoritative := r.snapshotStore()
	return authoritative
}

func (r pgRouter) CachedCustomDomainRouteActive(ctx context.Context, host, appID string) (bool, error) {
	if strings.ContainsRune(host, '*') {
		return false, nil
	}
	domain, err := r.liveDomainByName(ctx, host)
	if errors.Is(err, state.ErrNotFound) {
		if wildcardStore, ok := r.store.(state.CustomDomainWildcardStore); ok {
			domain, err = wildcardStore.WildcardDomainForHost(ctx, host)
		}
	}
	if errors.Is(err, state.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !domain.Verified() || domain.EnvironmentID != "" || domain.AppID != appID {
		return false, nil
	}
	return r.cachedCustomDomainPlanAllowed(ctx, domain)
}

func (r pgRouter) environmentHost(ctx context.Context, environmentID, appID string) (gateway.App, bool, error) {
	lookup, ok := r.store.(interface {
		ProjectEnvironmentByID(context.Context, string) (state.ProjectEnvironment, error)
	})
	if !ok {
		return gateway.App{}, false, errors.New("project environment identity lookup unavailable")
	}
	environment, err := lookup.ProjectEnvironmentByID(ctx, environmentID)
	if errors.Is(err, state.ErrNotFound) {
		return gateway.App{}, false, nil
	}
	if err != nil {
		return gateway.App{}, false, err
	}
	app, err := r.store.AppByID(ctx, appID)
	if errors.Is(err, state.ErrNotFound) {
		// MemStore uses compact hexadecimal IDs while PostgreSQL returns
		// canonical UUIDs. Both encode the same hostname identity.
		app, err = r.store.AppByID(ctx, strings.ReplaceAll(appID, "-", ""))
	}
	if errors.Is(err, state.ErrNotFound) {
		return gateway.App{}, false, nil
	}
	if err != nil {
		return gateway.App{}, false, err
	}
	if app.ProjectID == "" || app.ProjectID != environment.ProjectID || app.AccountID != environment.AccountID {
		return gateway.App{}, false, nil
	}
	// Headers policies may carry security headers. A failed authoritative
	// policy read must not let the request proceed with an empty matcher.
	if _, err := r.store.GetProjectEnvironmentEdgePolicy(ctx, app.AccountID, app.ID, environment.Slug); err != nil && !errors.Is(err, state.ErrNotFound) {
		return gateway.App{}, false, err
	}
	deployment, found, err := r.environmentDeployment(ctx, app, environment)
	if errors.Is(err, errProjectEnvironmentCloneNotReady) {
		acct, acctErr := state.AppResourceAccount(ctx, r.store, app)
		if acctErr != nil {
			return gateway.App{}, false, acctErr
		}
		if app.Status == state.AppDeleted || api.NormalizeAppVisibility(app.Visibility) == api.AppVisibilityInternal {
			return gateway.App{}, false, nil
		}
		edgeRuleScope, scopeErr := state.AppEdgeRuleScope(ctx, r.store, app)
		if scopeErr != nil {
			return gateway.App{}, false, scopeErr
		}
		return gateway.App{ID: app.ID, AccountID: acct.ID, ResourceOwnerID: acct.ResourceOrgID, EdgeRuleScope: edgeRuleScope, Plan: acct.Plan, AccountStatus: string(acct.Status),
			AccountAbuseHeld: acct.AbuseHeld(), EnvironmentNotReady: true, DynamicRoute: true}, true, nil
	}
	if err != nil || !found {
		return gateway.App{}, found, err
	}
	resolved, found, err := r.toAppWithDeployment(ctx, app, &deployment)
	if err != nil || !found {
		return resolved, found, err
	}
	// The selected deployment owns visibility; a production edit cannot
	// hide or expose a stage. Private stages still require a verified bridge.
	if api.NormalizeAppVisibility(resolved.Visibility) == api.AppVisibilityInternal &&
		!gateway.DevBridgeAllowsPrivateEnvironment(ctx, app.AccountID, environment.ID, app.ID) {
		return gateway.App{}, false, nil
	}
	resolved.PinnedDeploymentID = deployment.ID
	// The scope the deployment was built for, not the URL's environment
	// slug: a production URL can serve a legacy "default" row, whose cold
	// admission must read the default lane's scoped configuration.
	resolved.PinnedDeploymentScope = environment.Slug
	if deployment.Scope != "" {
		resolved.PinnedDeploymentScope = deployment.Scope
	}
	resolved.PublicEnvironmentID = environment.ID
	return resolved, true, nil
}

// cloneTargetNotReady returns errProjectEnvironmentCloneNotReady while a clone
// into the environment is unfinished. Every host that reaches a deployment in
// that environment checks it, not only the environment's own host.
func (r pgRouter) cloneTargetNotReady(ctx context.Context, accountID, projectID, slug string) error {
	clones, ok := r.store.(interface {
		ProjectEnvironmentCloneTargetOperation(context.Context, string, string, string) (state.ProjectEnvironmentCloneOperation, error)
	})
	if !ok || projectID == "" || state.IsProductionScope(slug) || (r.fullEnvironmentClones != nil && !r.fullEnvironmentClones()) {
		return nil
	}
	op, err := clones.ProjectEnvironmentCloneTargetOperation(ctx, accountID, projectID, slug)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return err
	}
	if err == nil && op.Status != state.CloneOperationReady {
		return errProjectEnvironmentCloneNotReady
	}
	return nil
}

func (r pgRouter) environmentDeployment(ctx context.Context, app state.App, environment state.ProjectEnvironment) (state.Deployment, bool, error) {
	if err := r.cloneTargetNotReady(ctx, environment.AccountID, environment.ProjectID, environment.Slug); err != nil {
		return state.Deployment{}, false, err
	}
	if reader, ok := r.store.(interface {
		ActiveProjectReleaseSet(context.Context, string, string, string) (state.ProjectReleaseSet, error)
	}); ok {
		release, err := reader.ActiveProjectReleaseSet(ctx, environment.AccountID, environment.ProjectID, environment.Slug)
		if err == nil {
			for _, member := range release.Members {
				if member.AppID != app.ID {
					continue
				}
				deployment, loadErr := r.store.DeploymentByID(ctx, member.DeploymentID)
				if errors.Is(loadErr, state.ErrNotFound) {
					return state.Deployment{}, false, nil
				}
				if loadErr != nil {
					return state.Deployment{}, false, loadErr
				}
				if deployment.AppID != app.ID || deployment.Scope != environment.Slug || deployment.Status != state.DeployLive || deployment.DeletedAt != nil {
					return state.Deployment{}, false, nil
				}
				return deployment, true, nil
			}
			if environment.Slug != "production" {
				return state.Deployment{}, false, nil
			}
			outside, err := appOutsideProductionRelease(ctx, r.store, app.ID)
			if err != nil || !outside {
				return state.Deployment{}, false, err
			}
		} else if !errors.Is(err, state.ErrNotFound) {
			return state.Deployment{}, false, err
		}
	}
	deployment, err := r.liveEnvironmentDeployment(ctx, app.ID, environment.Slug)
	if errors.Is(err, state.ErrNotFound) {
		return state.Deployment{}, false, nil
	}
	if err != nil {
		return state.Deployment{}, false, err
	}
	return deployment, true, nil
}

// liveEnvironmentDeployment finds the live deployment an environment URL
// serves when no release graph pins one. A stage matches its own scope. The
// production environment also covers the legacy default lane: direct and
// project deploys still store production rows as scope "default" while named
// production is dark, so matching "production" alone answered 404 for every
// production environment URL `environment get` printed (Hunt 34 H34-27).
// The choice follows state.ProductionRoutingDeployments: a traffic-bearing
// named row first, then the legacy lane, then a dark named row.
func (r pgRouter) liveEnvironmentDeployment(ctx context.Context, appID, slug string) (state.Deployment, error) {
	if !state.IsProductionScope(slug) {
		return r.store.LiveDeploymentForScope(ctx, appID, slug)
	}
	named, namedErr := r.store.LiveDeploymentForScope(ctx, appID, "production")
	if namedErr != nil && !errors.Is(namedErr, state.ErrNotFound) {
		return state.Deployment{}, namedErr
	}
	if namedErr == nil && named.TrafficPercent > 0 {
		return named, nil
	}
	legacy, legacyErr := r.store.LiveDeploymentForScope(ctx, appID, state.DefaultEnvScope)
	if legacyErr == nil {
		return legacy, nil
	}
	if errors.Is(legacyErr, state.ErrNotFound) && namedErr == nil {
		return named, nil
	}
	return state.Deployment{}, legacyErr
}

func (r pgRouter) deploymentAliasLabelForHost(host string) (string, bool) {
	return hostidentity.DeploymentAliasLabelFromHost(r.appsSuffix, host)
}

func (r pgRouter) deploymentAliasByHostLabel(ctx context.Context, hostLabel string) (gateway.App, bool, error) {
	lookup, ok := r.store.(state.DeploymentAliasRoutingStore)
	if !ok {
		return gateway.App{}, false, nil
	}
	alias, err := lookup.DeploymentAliasByHostLabel(ctx, hostLabel)
	if errors.Is(err, state.ErrNotFound) || errors.Is(err, state.ErrConflict) {
		return gateway.App{}, false, nil
	}
	if err != nil {
		return gateway.App{}, false, err
	}
	app, err := r.store.AppByID(ctx, alias.AppID)
	if errors.Is(err, state.ErrNotFound) {
		return gateway.App{}, false, nil
	}
	if err != nil {
		return gateway.App{}, false, err
	}
	deployment, err := r.store.DeploymentByID(ctx, alias.DeploymentID)
	if errors.Is(err, state.ErrNotFound) {
		return gateway.App{}, false, nil
	}
	if err != nil {
		return gateway.App{}, false, err
	}
	if deployment.AppID != app.ID || deployment.DeletedAt != nil || !deployment.DeploymentAliasActive() {
		return gateway.App{}, false, nil
	}
	if err := r.cloneTargetNotReady(ctx, app.AccountID, app.ProjectID, deployment.Scope); errors.Is(err, errProjectEnvironmentCloneNotReady) {
		return gateway.App{}, false, nil
	} else if err != nil {
		return gateway.App{}, false, err
	}
	resolved, found, err := r.toAppWithDeployment(ctx, app, &deployment)
	if err != nil || !found {
		return resolved, found, err
	}
	if api.NormalizeAppVisibility(resolved.Visibility) == api.AppVisibilityInternal {
		return gateway.App{}, false, nil
	}
	resolved.PinnedDeploymentID = deployment.ID
	if deployment.Scope != "default" {
		resolved.PinnedDeploymentScope = deployment.Scope
	}
	return resolved, true, nil
}

// deploymentPreview resolves a deployment-preview hostname to its parent app
// plus an exact deployment pin. A syntactically valid preview hostname fails
// closed when the app, revision, or active status is missing; it never falls
// through to a custom-domain row with the same name.
func (r pgRouter) deploymentPreview(ctx context.Context, slug string, revision int) (gateway.App, bool, error) {
	app, err := r.store.AppBySlug(ctx, slug)
	if errors.Is(err, state.ErrNotFound) {
		return gateway.App{}, false, nil
	}
	if err != nil {
		return gateway.App{}, false, err
	}
	deployment, err := r.store.DeploymentByRevision(ctx, app.ID, revision)
	if errors.Is(err, state.ErrNotFound) {
		return gateway.App{}, false, nil
	}
	if err != nil {
		return gateway.App{}, false, err
	}
	if deployment.AppID != app.ID || deployment.DeletedAt != nil || !deployment.DeploymentPreviewActive() {
		return gateway.App{}, false, nil
	}
	// A preview of a deployment in an unfinished clone target fails closed
	// exactly like the environment's own host.
	if err := r.cloneTargetNotReady(ctx, app.AccountID, app.ProjectID, deployment.Scope); errors.Is(err, errProjectEnvironmentCloneNotReady) {
		return gateway.App{}, false, nil
	} else if err != nil {
		return gateway.App{}, false, err
	}
	resolved, ok, err := r.toAppWithDeployment(ctx, app, &deployment)
	if err != nil || !ok {
		return gateway.App{}, ok, err
	}
	if api.NormalizeAppVisibility(resolved.Visibility) == api.AppVisibilityInternal {
		return gateway.App{}, false, nil
	}
	resolved.PinnedDeploymentID = deployment.ID
	resolved.PinnedDeploymentScope = deployment.Scope
	return resolved, true, nil
}

// appBySlug — slugFor hit branch. Extracted to keep ResolveHost
// ≤ 50 lines (CLAUDE.md convention).
func (r pgRouter) appBySlug(ctx context.Context, slug string) (gateway.App, bool, error) {
	app, err := r.store.AppBySlug(ctx, slug)
	if errors.Is(err, state.ErrNotFound) {
		return gateway.App{}, false, nil
	}
	if err != nil {
		return gateway.App{}, false, err
	}
	return r.toPublicApp(ctx, app)
}

// customDomain — the legacy custom_domains branch (spec §7).
// Must exist AND be verified before we route to it; a deleted
// parent app falls through to a clean 404.
// liveDomainByName returns the exact custom-domain row for host while it still
// reserves the hostname. An expired, unverified claim reads as not found so
// it cannot shadow a verified wildcard: any account may create one with no
// DNS proof, and nothing deletes it once its deadline passes.
func (r pgRouter) liveDomainByName(ctx context.Context, host string) (state.CustomDomain, error) {
	dom, err := r.store.DomainByName(ctx, host)
	if err == nil && !dom.ClaimLive(time.Now()) {
		return state.CustomDomain{}, state.ErrNotFound
	}
	return dom, err
}

func (r pgRouter) customDomain(ctx context.Context, host string) (gateway.App, bool, error) {
	if strings.ContainsRune(host, '*') {
		return gateway.App{}, false, nil
	}
	dom, err := r.liveDomainByName(ctx, host)
	if errors.Is(err, state.ErrNotFound) {
		// Wildcard rows are a separate optional seam so narrow test doubles
		// and older adapters keep the exact-domain behavior unchanged.
		if ws, ok := r.store.(state.CustomDomainWildcardStore); ok {
			dom, err = ws.WildcardDomainForHost(ctx, host)
		}
		if errors.Is(err, state.ErrNotFound) {
			return gateway.App{}, false, nil
		}
	}
	if err != nil {
		return gateway.App{}, false, err
	}
	if !dom.Verified() {
		return gateway.App{}, false, nil
	}
	if dom.EnvironmentID != "" {
		app, found, err := r.environmentHost(ctx, dom.EnvironmentID, dom.AppID)
		if err != nil || !found {
			return app, found, err
		}
		if !customDomainPlanAllowed(dom, app.Plan) {
			return gateway.App{}, false, nil
		}
		app.CustomDomainRoute = true
		app.DynamicRoute = true
		return app, true, nil
	}
	app, err := r.store.AppByID(ctx, dom.AppID)
	if errors.Is(err, state.ErrNotFound) {
		return gateway.App{}, false, nil
	}
	if err != nil {
		return gateway.App{}, false, err
	}
	resolved, found, err := r.toPublicApp(ctx, app)
	if err != nil || !found {
		return resolved, found, err
	}
	if !customDomainPlanAllowed(dom, resolved.Plan) {
		return gateway.App{}, false, nil
	}
	resolved.CustomDomainRoute = true
	return resolved, true, nil
}

// resolveTenantSurface — pgRouter.ResolveHost's tenant-surface branch.
// Pulled out to keep ResolveHost ≤ 50 lines (CLAUDE.md convention).
// Returns (app, true, nil) on a routable, verified hostname on an
// active surface; ({}, false, nil) on a miss, suspended surface,
// unverified hostname, deleted parent app, or cross-account
// mismatch (caller falls through to legacy custom_domains); or
// (zero, false, err) on a store error.
//
// Two security gates the legacy custom_domains path already has
// and this branch must mirror:
//   - hostname.Verified() == true (pre-challenge TXT records
//     must not route; the apid verify handler flips this)
//   - surface.AccountID == app.AccountID (defends against a
//     hypothetical appID re-use race during a soft-delete window:
//     the surface is keyed to an account, the app is keyed to an
//     account, and they must agree before we route)
func (r pgRouter) resolveTenantSurface(ctx context.Context, host string) (gateway.App, bool, error) {
	surface, err := r.store.TenantSurfaceByHostname(ctx, host)
	if errors.Is(err, state.ErrNotFound) {
		return gateway.App{}, false, nil
	}
	if err != nil {
		return gateway.App{}, false, err
	}
	binding, bound, err := r.ResolvePlatformTenantHost(ctx, host)
	if err != nil {
		return gateway.App{}, false, err
	}
	if bound && (binding.SurfaceID != surface.ID || binding.AppID != surface.AppID || binding.AccountID != surface.AccountID) {
		return gateway.App{}, false, errors.New("platform tenant hostname binding changed during resolution")
	}
	if bound && binding.Verified && binding.Suspended {
		return gateway.App{}, false, errPlatformTenantSuspended
	}
	if !bound {
		return gateway.App{}, false, errors.New("platform tenant hostname binding disappeared during resolution")
	}
	if !binding.Active || !binding.Verified {
		return gateway.App{}, false, nil
	}
	if !surface.Active() {
		// Soft-deleted / suspended surface: route-around, not 404.
		// A suspended surface is a customer-visible state change;
		// the legacy custom_domains path may still own a domain
		// row that pre-dates the surface — fall through to honour it.
		return gateway.App{}, false, nil
	}
	hostname, err := r.store.GetTenantHostnameByName(ctx, host)
	if errors.Is(err, state.ErrNotFound) {
		// Surface row exists but the hostname row was deleted
		// between the two lookups (dns_poller GC; rare). Fall
		// through to legacy; the next request re-joins cleanly.
		return gateway.App{}, false, nil
	}
	if err != nil {
		return gateway.App{}, false, err
	}
	if !hostname.Verified() {
		// Pre-challenge hostname must not route. Mirror the
		// dom.Verified() gate at the custom_domains branch below.
		return gateway.App{}, false, nil
	}
	app, err := r.store.AppByID(ctx, surface.AppID)
	if errors.Is(err, state.ErrNotFound) {
		// App deleted while surface still active — route-around.
		return gateway.App{}, false, nil
	}
	if err != nil {
		return gateway.App{}, false, err
	}
	if surface.AccountID != app.AccountID {
		// Defence in depth: surface→account and app→account must
		// agree. A drift here would be an invariant violation
		// (every surface is created against an app owned by the
		// same account), but we fail closed rather than route.
		return gateway.App{}, false, nil
	}
	routed, ok, err := r.toPublicApp(ctx, app)
	if err == nil && ok {
		routed.RoutedSurfaceID = surface.ID
		routed.PlatformTenantID = binding.TenantID
	}
	return routed, ok, err
}

// slugFor returns the app slug for a platform-subdomain host, or ok=false when
// the host is a custom domain (or the suffix is unconfigured). It rejects
// multi-label prefixes (only one app-slug label under the configured suffix).
func (r pgRouter) slugFor(host string) (string, bool) {
	return hostidentity.AppSlugFromHost(r.appsSuffix, host)
}

// previewScopeFromHost (issue #272 / ADR-095 PR-B) peels a preview-hostname
// shape `pr-{N}-{parent-slug}.<zone>` into `(number, parent-slug)` so
// the routing layer can resolve it to the preview app row whose slug is
// `pr-{N}-{parent-slug}` (the convention the webhook provisioner uses per
// ADR-094). The parser is shared with pkg/gateway's on-demand cert
// allowlist so the two paths can't drift on what counts as a preview host.
func (r pgRouter) previewScopeFromHost(host string) (number int, slug string, ok bool) {
	return gateway.PreviewScopeFromHost(r.appsSuffix, host)
}

// toApp joins the app to its account's plan (the plan lives on the account, not
// the app) and filters out deleted apps. AccountID is plumbed through to the
// gateway.App so the per-account rate limiter (ADR-040 / issue #292) can key
// the throttle on app.AccountID — production joins always populate it.
// StreamingEnabled (issue #471 / ADR-047) is plumbed through so ServeHTTP
// can decide between the buffered and streamed response path without
// re-reading the apps row from Postgres on every request.
// RequireAuthn (issue #560) is plumbed through so the routing layer can
// enforce per-deployment token gating at the edge — a Pro/Scale customer
// who PATCHes require_authn=true on their app gets the auth check
// applied to every incoming request, with no store hop on the hot path.
// PublicAuth (issue #477 / ADR-079) is plumbed through so ServeHTTP can
// enforce per-app public-URL auth (open|bearer|basic) at the edge — a
// Hobby+ customer who PATCHes public_auth_mode='bearer' or 'basic' on
// their app gets the credential check applied to every incoming request.
// The secretbox-sealed BasicSealed blob is carried on gateway.App so
// the gatewayd basic-auth path can unseal it at boot (and cache the
// unsealed form for 60s + db.NotifyKeyChanged invalidation).
// ConsumerAuthMode (ADR-120) is likewise plumbed through so the public
// edge can resolve app-scoped end-customer keys before downstream work.
func (r pgRouter) toApp(ctx context.Context, app state.App) (gateway.App, bool, error) {
	return r.toAppWithDeployment(ctx, app, nil)
}

func (r pgRouter) toPublicApp(ctx context.Context, app state.App) (gateway.App, bool, error) {
	resolved, found, err := r.toApp(ctx, app)
	if err == nil && found && api.NormalizeAppVisibility(resolved.Visibility) == api.AppVisibilityInternal {
		return gateway.App{}, false, nil
	}
	return resolved, found, err
}

// previewProductionAppID resolves a PR preview's production app, whose
// app-wide edge rules the preview applies too (ADR-091 amendment 2026-10-30).
// A production app the account no longer holds leaves the preview with its
// own rules; a failed read fails the host's resolution closed.
func (r pgRouter) previewProductionAppID(ctx context.Context, app state.App) (string, error) {
	if app.PreviewOfSlug == "" || state.IsAPISandbox(app) {
		return "", nil
	}
	production, err := r.store.AppBySlug(ctx, app.PreviewOfSlug)
	if errors.Is(err, state.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("resolve the preview's production app: %w", err)
	}
	if production.AccountID != app.AccountID || production.Status == state.AppDeleted {
		return "", nil
	}
	return production.ID, nil
}

func (r pgRouter) toAppWithDeployment(ctx context.Context, app state.App, exact *state.Deployment) (gateway.App, bool, error) {
	if app.Status == state.AppDeleted || (state.IsAPISandbox(app) && !state.APISandboxAcceptsRequests(app, time.Now())) {
		return gateway.App{}, false, nil
	}
	if state.IsAPISandbox(app) {
		app.RequireAuthn = false
		app.PublicAuthMode = api.AppPublicAuthModeOpen
		app.ConsumerAuthMode = api.ConsumerAuthModeRequired
	}
	if exact != nil {
		resolved, err := state.ResolveAppForDeployment(ctx, r.store, app, *exact)
		if err != nil {
			return gateway.App{}, false, err
		}
		app = resolved
	} else {
		resolved, err := r.productionAppSettings(ctx, app)
		if err != nil {
			return gateway.App{}, false, err
		}
		app = resolved
	}
	acct, err := state.AppResourceAccount(ctx, r.store, app)
	if err != nil {
		return gateway.App{}, false, err
	}
	securityQuarantined := false
	var liveDeployments []state.Deployment
	if exact != nil {
		// An environment URL serves one release, not the application's
		// cross-environment live set. Sidecar ingress and quarantine state
		// must come from that release even when production differs.
		projected := *exact
		// Exact URLs can keep serving a zero-weight retained revision.
		// Its own ingress contract still applies to that URL.
		projected.TrafficPercent = api.TrafficPolicyMaxWeight
		liveDeployments = []state.Deployment{projected}
	} else {
		deps, depErr := r.livePublicRoutingDeployments(ctx, app)
		if depErr != nil && !errors.Is(depErr, state.ErrNotFound) {
			return gateway.App{}, false, depErr
		}
		liveDeployments = deps
	}
	for _, dep := range liveDeployments {
		if exact == nil && !dep.CanaryServes() {
			continue
		}
		if dep.ParkedReason == string(state.ParkReasonSecurityScanRegressed) {
			securityQuarantined = true
			break
		}
	}
	companionDeployments := liveDeployments
	if exact != nil {
		// Preview and retained-release routes explicitly select a deployment,
		// including dark candidates. Its sidecars do not depend on weights.
		selected := *exact
		selected.TrafficPercent = 100
		companionDeployments = []state.Deployment{selected}
	}
	companionRoutes, primaryIngressPort, err := gatewayCompanionRoutes(companionDeployments)
	if err != nil {
		return gateway.App{}, false, err
	}
	favicon, robotsTxt, headWakes, crawlerPolicy, healthPath, healthPathWakes := edgeAnswersFromManifest(app.Manifest)
	concurrencyOverflow := ""
	maxQueueWaitMS := 0
	maxQueueDepth := 0
	wakeMaxQueueDepth := 0
	wakeMaxQueueWaitSeconds := 0
	perInstanceConcurrency := 0
	if app.ScalingPolicy != nil {
		concurrencyOverflow = app.ScalingPolicy.ConcurrencyOverflow
		maxQueueWaitMS = app.ScalingPolicy.MaxQueueWaitMS
		maxQueueDepth = app.ScalingPolicy.MaxQueueDepth
		wakeMaxQueueDepth = app.ScalingPolicy.WakeMaxQueueDepth
		wakeMaxQueueWaitSeconds = app.ScalingPolicy.WakeMaxQueueWaitSeconds
		perInstanceConcurrency = app.ScalingPolicy.PerInstanceConcurrency
	}
	productionAppID, err := r.previewProductionAppID(ctx, app)
	if err != nil {
		return gateway.App{}, false, err
	}
	edgeRuleScope, err := state.AppEdgeRuleScope(ctx, r.store, app)
	if err != nil {
		return gateway.App{}, false, err
	}
	wafEmergencyExclusions, err := r.wafEmergencyExclusions(ctx, app.ID)
	if err != nil {
		return gateway.App{}, false, err
	}
	requestRateLimitRPS, requestRateLimitBurst := 0, 0
	if app.RequestRateLimitRPS != nil {
		requestRateLimitRPS = *app.RequestRateLimitRPS
	}
	if app.RequestRateLimitBurst != nil {
		requestRateLimitBurst = *app.RequestRateLimitBurst
	}
	return gateway.App{
		ID:                           app.ID,
		AccountID:                    acct.ID,
		ResourceOwnerID:              acct.ResourceOrgID,
		EdgeRuleScope:                edgeRuleScope,
		SecurityQuarantined:          securityQuarantined,
		WAFEmergencyExclusions:       wafEmergencyExclusions,
		Visibility:                   api.NormalizeAppVisibility(app.Visibility),
		AccountStatus:                string(acct.Status),
		AccountAbuseHeld:             acct.AbuseHeld(),
		Type:                         gateway.AppType(app.Type),
		Plan:                         acct.Plan,
		RequestInvocationsEnabled:    app.AcceptsRequestInvocations(),
		MaxConcurrency:               app.MaxConcurrency,
		PerInstanceConcurrency:       perInstanceConcurrency,
		FunctionRunnerSlots:          functionRunnerSlots(app),
		ConcurrencyOverflow:          concurrencyOverflow,
		MaxQueueWaitMS:               maxQueueWaitMS,
		MaxQueueDepth:                maxQueueDepth,
		WakeMaxQueueDepth:            wakeMaxQueueDepth,
		WakeMaxQueueWaitSeconds:      wakeMaxQueueWaitSeconds,
		AutoscaleTargetRPS:           app.AutoscaleTargetRPS,
		IdleTimeoutS:                 app.IdleTimeoutS,
		RequestTimeoutS:              app.Manifest.RequestTimeoutS,
		RequestRateLimitRPS:          requestRateLimitRPS,
		RequestRateLimitBurst:        requestRateLimitBurst,
		Slug:                         app.Slug,
		CanonicalHost:                app.Slug + r.appsSuffix,
		IsPreview:                    app.PreviewOfSlug != "",
		ProductionAppID:              productionAppID,
		IsAPISandbox:                 state.IsAPISandbox(app),
		APISandboxPartner:            state.IsAPISandbox(app) && app.Manifest.APISandboxPartner,
		APISandboxRun:                state.IsAPISandbox(app) && app.Manifest.APISandboxRun,
		StreamingEnabled:             app.StreamingEnabled,
		SessionAffinity:              app.Manifest.SessionAffinity,
		VersionAffinityCookie:        app.Manifest.VersionAffinityCookie,
		VersionAffinityManagedCookie: app.Manifest.VersionAffinityManagedCookie,
		RevisionPinTTLSeconds:        app.Manifest.RevisionPinTTLSeconds,
		OldTabProtection:             app.Manifest.OldTabProtection,
		ProjectID:                    app.ProjectID,
		NodeID:                       app.NodeID,
		HasLiveDeployment:            len(liveDeployments) > 0,
		Ports:                        gateway.PublicPortsFromWorkloadPorts(app.Manifest.Ports),
		Sidecars:                     companionRoutes,
		PrimaryIngressPort:           primaryIngressPort,
		// Issue #676 / ADR-080: per-app raw-bytes Upgrade
		// bridge flag. Plumbed from apps.websocket_enabled
		// through pgRouter.toApp so Handler.ServeHTTP's
		// three-input gate (isUpgradeRequest &&
		// app.WebSocketEnabled && h.rawByNode != nil) can
		// route inbound Connection: Upgrade requests to the
		// raw forwarder. Default false on the App struct
		// matches the apps.websocket_enabled column DEFAULT.
		WebSocketEnabled: app.WebSocketEnabled,
		// ADR-093: per-route observability opt-in. Plumbed
		// from apps.route_metrics_enabled through pgRouter.toApp
		// so Handler.ServeHTTP's routeSetFor (gated on
		// app.RouteMetricsEnabled && h.routeMetricsEnabled) can
		// lazily create the per-app routeLabelSet. Default false
		// on the App struct matches the apps.route_metrics_enabled
		// column DEFAULT (migration 00212).
		RouteMetricsEnabled:     app.RouteMetricsEnabled,
		OnlyAllowDeclaredRoutes: app.OnlyAllowDeclaredRoutes,
		TracingEnabled:          app.Manifest.Tracing != nil && app.Manifest.Tracing.Enabled,
		DeclaredRoutes:          gatewayDeclaredRoutes(app.DeclaredRoutes),
		// ADR-091 amendment / §4.1.2.0: coarse-gate per-app
		// maintenance flag. Plumbed from apps.maintenance_mode so
		// Handler.ServeHTTP's applyAppsMaintenanceMode can
		// short-circuit WITHOUT re-reading the database. Default
		// false on the App struct matches the apps.maintenance_mode
		// column DEFAULT (migration 00237).
		MaintenanceMode:        app.MaintenanceMode,
		RequireAuthn:           app.RequireAuthn,
		ConsumerAuthMode:       string(app.ConsumerAuthMode),
		PlatformTenantRequired: app.PlatformTenantRequired,
		RouteOfAppID:           app.RouteOfAppID,
		// ADR-124: per-app wire-protocol selector (closed-set
		// {http1, http2, grpc}, default 'http1'). Plumbed from
		// apps.app_protocol through pgRouter.toApp so
		// Handler.ServeHTTP's decideProtocol can stamp
		// x-faas-protocol on the request at the site
		// x-faas-stream is stamped today, WITHOUT re-reading
		// the apps row. Empty on legacy never-PATCHed rows
		// is treated as "http1" by decideProtocol, preserving
		// pre-ADR-124 behaviour. Apid enforces the write-time
		// plan gate (CodePlanAppProtocolGrpcNotAllowed) so this
		// side is read-only; sqlc Scan coerces NULL→"" (the
		// apps_app_protocol_chk constraint + NOT NULL DEFAULT
		// guarantee the column is never actually NULL).
		AppProtocol: app.AppProtocol,
		// CORS improvements D1: per-app default CORS
		// plumbed through pgRouter.toApp from the apps
		// row. CORSDefaultEnabled is *bool (tri-state:
		// nil = legacy never-PATCHed, *false = explicit
		// opt-out, *true = opt-in). The pgstore Scan
		// target is always a non-nil pointer on hydrated
		// rows, so the gateway sees false on legacy
		// apps (the opt-in check uses `*a.CORSDefaultEnabled`)
		// and never consults the origins list — making
		// the legacy wake path bit-for-bit unchanged.
		CORSDefaultEnabled: app.CORSDefaultEnabled,
		CORSDefaultOrigins: app.CORSDefaultOrigins,
		Favicon:            favicon,
		RobotsTxt:          robotsTxt,
		HeadWakes:          headWakes,
		CrawlerPolicy:      crawlerPolicy,
		PreAuthRateLimit:   app.Manifest.PreAuthRateLimit,
		HealthPath:         healthPath,
		HealthPathWakes:    healthPathWakes,
		PublicAuth: gateway.PublicAuthConfig{
			Mode:        app.PublicAuthMode,
			BasicSealed: app.PublicAuthBasicSealed,
			// ADR-118: hydrate the per-app ingress IP
			// allowlist. The slice is consulted by
			// applyIngressIPAllowlist ONLY when Mode ==
			// publicAuthModeIPAllowlist; for other modes
			// the slice is nil and ignored. Live updates
			// ride on the existing NotifyAppChanged
			// channel — no extra RPC.
			IPAllowlist: app.PublicAuthIPAllowlist,
		},
	}, true, nil
}

type deploymentCompanionRoute struct {
	Name           string            `json:"name"`
	Type           api.SidecarType   `json:"type"`
	Port           int               `json:"port"`
	PrimaryIngress bool              `json:"primary_ingress,omitempty"`
	ReadinessProbe *api.SidecarProbe `json:"readiness_probe,omitempty"`
}

func readinessSourcesForDeployment(deployment state.Deployment) ([]string, error) {
	return state.DeploymentReadinessSources(deployment)
}

// gatewayCompanionRoutes projects deployment-local companion specs into a
// rollout-safe app route. Named companion routes are the intersection of all
// traffic-bearing live deployments. Primary ingress is stricter: any mismatch
// fails closed so a rollout cannot silently route around a reverse proxy.
func gatewayCompanionRoutes(deployments []state.Deployment) ([]gateway.AppSidecar, int, error) {
	var (
		shared      map[string]int
		primaryName string
		primaryPort int
		seenLive    bool
	)
	for _, deployment := range deployments {
		if !deployment.CanaryServes() {
			continue
		}
		var specs []deploymentCompanionRoute
		if len(deployment.Sidecars) > 0 && string(deployment.Sidecars) != "[]" {
			if err := json.Unmarshal(deployment.Sidecars, &specs); err != nil {
				return nil, 0, fmt.Errorf("decode live deployment %s companions: %w", deployment.ID, err)
			}
		}
		current := make(map[string]int, len(specs))
		currentPrimaryName, currentPrimaryPort := "", 0
		for _, spec := range specs {
			if spec.Type != api.SidecarTypeSidecar || spec.Port <= 0 {
				continue
			}
			current[spec.Name] = spec.Port
			if spec.PrimaryIngress {
				currentPrimaryName, currentPrimaryPort = spec.Name, spec.Port
			}
		}
		if !seenLive {
			shared = current
			primaryName, primaryPort = currentPrimaryName, currentPrimaryPort
			seenLive = true
			continue
		}
		for name, port := range shared {
			if current[name] != port {
				delete(shared, name)
			}
		}
		if currentPrimaryName != primaryName || currentPrimaryPort != primaryPort {
			return nil, 0, fmt.Errorf("live deployments disagree on primary companion ingress")
		}
	}
	if !seenLive {
		return nil, 0, nil
	}
	names := make([]string, 0, len(shared))
	for name := range shared {
		names = append(names, name)
	}
	sort.Strings(names)
	routes := make([]gateway.AppSidecar, 0, len(names))
	for _, name := range names {
		routes = append(routes, gateway.AppSidecar{Name: name, Port: shared[name]})
	}
	return routes, primaryPort, nil
}

func gatewayDeclaredRoutes(routes []state.DeclaredRoute) []gateway.DeclaredRoute {
	if len(routes) == 0 {
		return nil
	}
	out := make([]gateway.DeclaredRoute, len(routes))
	for i, route := range routes {
		out[i] = gateway.DeclaredRoute{Path: route.Path, Methods: append([]string(nil), route.Methods...)}
	}
	return out
}

func edgeAnswersFromManifest(manifest state.AppManifest) ([]byte, string, bool, string, string, bool) {
	healthPath := manifest.HealthPath
	if healthPath == "" {
		healthPath = manifest.Healthz
	}
	return append([]byte(nil), manifest.Favicon...), manifest.RobotsTxt, manifest.HeadWakes, manifest.CrawlerPolicy, healthPath, manifest.HealthPathWakes
}

// appsSuffix normalizes a bare apps domain ("gregale.dev") into the
// leading-dot suffix form pgRouter/gateway compare against (".gregale.dev").
// Empty in → empty out (custom-domain-only routing).
func appsSuffix(domain string) string {
	return hostidentity.AppsSuffix(domain)
}

// wafEmergencyExclusions returns the WAF emergency rules the app's owner
// excluded (ADR-20261202210153). A change notifies app_changed, which drops
// the app from the cache, so the next request reads them again.
func (r *pgRouter) wafEmergencyExclusions(ctx context.Context, appID string) ([]string, error) {
	out, err := wafEmergencyExclusionsFrom(ctx, r.store, appID)
	if err != nil && r.wafEmergencyExclusionReadFailures != nil {
		r.wafEmergencyExclusionReadFailures.Inc()
	}
	return out, err
}

// wafEmergencyExclusionsFrom reads the app's WAF emergency rule exclusions
// (ADR-20261202210153 decision 6). A failed read fails the resolve like any
// other read of the app: the backend then serves the last-known-good app,
// exclusions included, within the stale window (ADR-20261027085556), rather
// than caching the app without the customer's exclusions.
func wafEmergencyExclusionsFrom(ctx context.Context, reader state.WAFEmergencyExclusionReader, appID string) ([]string, error) {
	rows, err := reader.ListAppWAFEmergencyExclusions(ctx, appID)
	if err != nil {
		return nil, fmt.Errorf("load waf emergency exclusions for app %s: %w", appID, err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.RuleID)
	}
	return out, nil
}

// invalidator is the slice of gateway.PGBackend the notify loop drives. Declared
// here so the loop is testable with a fake.
//
// Issue #168 widened the eviction surface: every instance_changed
// notification carries the instance_id schedd owns (pkg/sched/engine.go's
// emitInstanceChanged), and the gateway uses that to drop exactly one
// entry from the per-app targetSet. EvictTarget (legacy wholesale drop) is
// kept on the interface as a fallback when the payload is malformed.
//
// Issue #477 / ADR-079 added InvalidatePublicAuth: the per-app basic-auth
// unsealed-credential cache in gateway.PublicAuthCache. A key_changed
// notification triggers InvalidatePublicAuth; the cache maps
// (appID, sealed-hash) → entry without a per-entry key-tag, so a key
// rotation drops the whole cache. Operators who rotate a key on a busy
// account pay at most one cache rebuild across all public-auth-locked
// apps (acceptable because key rotations are rare).
//
// Issue #561 / ADR-089 PR 3 added ResetEdgeRules: a
// `edge_rule_changed` notification drops the whole edge-rule
// LRU (the cache is per-host; per-rule invalidation would
// require the matcher to know the rule's host key, which the
// notification doesn't carry). The cache is advisory — a stale
// read only widens the hit window, never wrong-routes — so a
// wholesale flush is correct.
//
// Issue #556 / PR-B added RefreshDeploymentWeights: a
// deployment_changed notification reloads the per-deployment weight
// table for the affected app so a `faas traffic set --percent 25`
// takes effect within ~1s without restarting the edge.
type invalidator interface {
	EvictInstance(appID, instanceID string)
	FlushRoutes()
	InvalidatePublicAuth()
	RefreshDeploymentWeights(ctx context.Context, appID string) error
	// RefreshLiveTargets reloads the app's running instance set. ADR-208 route
	// acknowledgements are valid only after both this target refresh and the
	// deployment-weight refresh above have succeeded.
	RefreshLiveTargets(ctx context.Context, appID string) error
	// RefreshMirrorRules (issue #72 / ADR-125 PR-A3) reloads
	// the per-app mirror rules cache from Postgres on a
	// kind="mirror" notify. Mirrors RefreshDeploymentWeights'
	// shape — the dispatch goroutine reads the cache on the
	// hot path; Refresh is the only writer.
	RefreshMirrorRules(ctx context.Context, appID string) error
	// ResetEdgeRules (ADR-089 PR 3) drops the per-host
	// edge-rule LRU. Wholesale — per-rule invalidation would
	// require the notification payload to carry the host
	// key, which it doesn't. The cache is advisory so a
	// brief staleness window is fine.
	ResetEdgeRules()
	// InvalidateRoutesForApp removes cached host routes and last-known-good
	// entries for an app when its deployment state changes.
	InvalidateRoutesForApp(appID string)
	// ResetApp (ADR-091 amendment / §4.1.2.0) drops a single app
	// from the apps LRU when its apps.maintenance_mode (or any
	// other customer-visible column) flips. The companion trigger
	// apps_maintenance_mode_notify (migrations/00225) fires
	// pg_notify('app_changed', NEW.id::text) ONLY when
	// maintenance_mode IS DISTINCT FROM old, so this method is
	// low-volume — it's not on the hot request path. Per-app
	// drop (not wholesale FlushRoutes) because maintenance_mode
	// flips are usually isolated to one app; wholesale FlushRoutes
	// would also evict every other app's entry on every flip.
	ResetApp(appID string)
	// InvalidateResponseCacheByApp (ADR-122 §Decision) drops every
	// kind=cache entry for an app on a per-app column flip (most
	// importantly a deploy — the previous release's body must
	// never serve under the new release's URL).
	InvalidateResponseCacheByApp(appID string)
	// InvalidateResponseCacheAll (ADR-122 §Decision) drops every
	// kind=cache entry on a kind=cache rule mutation. Wholesale —
	// per-rule invalidation would require the rule's match_host
	// in the notify payload, which it doesn't carry.
	InvalidateResponseCacheAll()
	// InvalidateResponseCacheByPath drops only the requested path subset
	// for one app. Malformed globs are logged and ignored by the consumer.
	InvalidateResponseCacheByPath(appID, pathGlob string) error
	InvalidateResponseCacheByTag(appID, tag string) error
	// RequestCertForSurface (ADR-100 / issue #879) is the
	// cert-remint goroutine's entry point. A
	// tenant_surface_changed notification (any insert / update /
	// delete on tenant_surfaces OR tenant_hostnames) re-assembles
	// the SAN set and asks the issuer for a fresh cert. The
	// payload is the bare surface uuid; the consumer re-reads
	// the surface + hostnames (defence against notify loss).
	// Errors are logged-and-swallowed: a failed mint re-tries on
	// the next mutation; we never block the notify path on a
	// transient CA failure.
	RequestCertForSurface(ctx context.Context, surfaceID string) error
	// ResetCorsPresets (issue #975 #4 PR-B / ADR-129 D4) drops
	// the per-host edge-rule LRU and response cache so the next
	// request recompiles and re-fetches the up-to-date preset via
	// state.GetCorsPresetByID, and cannot serve cached old CORS
	// headers. It is the wholesale fallback: an invalidator with
	// the scoped edge-rule surface drops only the changed
	// account's sets and responses (invalidateCorsPresetChange).
	ResetCorsPresets(accountID string)
}

// watchInvalidations subscribes to the pg_notify channels that affect routing
// and keeps the backend's caches coherent (spec §4.1). It runs until ctx is
// cancelled; a subscription error is logged and the daemon keeps serving from
// cache (a brief staleness window is preferable to crashing the edge).
//
// F-11: switched from db.Subscribe to SubscribeWithReconnect. The old code
// exited cleanly the moment the LISTEN conn died, leaving the edge live but
// with stale caches forever. The reconnect wrapper keeps the subscribe alive
// across pg restarts. The single log-and-return on initial-acquire failure
// remains — boot-time DB outage is a different signal.
func watchInvalidations(ctx context.Context, pool *pgxpool.Pool, inv invalidator, log *slog.Logger, subscribed chan<- struct{}, nodeName string, session *trafficRuntimeSession) {
	// Issue #477 / ADR-079: append NotifyKeyChanged so a key
	// rotation triggers InvalidatePublicAuth on the
	// basic-auth unsealed-credential cache. The cache maps
	// (appID, sealed-hash) → entry without a per-entry key-tag,
	// so a key rotation drops the whole cache (see
	// PublicAuthCache.InvalidateAll).
	//
	// Issue #556 / PR-B: append NotifyDeploymentChanged so a
	// `faas traffic set --percent N` triggers
	// RefreshDeploymentWeights on the per-app picker.
	channels := []string{
		db.NotifyInstanceChanged,
		db.NotifyInstanceReadinessChanged,
		db.NotifyAppChanged,
		db.NotifyDomainChanged,
		db.NotifyDomainVerify,
		db.NotifyKeyChanged,
		db.NotifyDeploymentChanged,
		db.NotifyDeploymentRouteChanged,
		db.NotifyProjectRollbackRouteChanged,
		db.NotifyDeploymentSmokeChallenge,
		db.NotifyRouteProbeChallenge,
		db.NotifyEdgeRuleChanged,
		db.NotifyCachePurge,
		db.NotifyTenantSurfaceChanged,
		db.NotifyCorsPresetChanged,
		// A deleted app, and every app of a purged account, leaves
		// through these rather than app_changed. The route and app
		// caches have no TTL, so without them a deleted app's host kept
		// resolving to it — and after the purge freed the slug, a new
		// owner's app at that host stayed unreachable on this node.
		db.NotifyAppDelete,
		db.NotifyAccountDeleted,
		db.NotifyTrafficSecurityChanged,
		// ADR 20261114150000 §3: a published flag configuration may kill
		// or revive a flag; the per-deployment kill cache is wholesale.
		db.NotifyFeatureFlagsChanged,
		// ADR 20261119102741 §4: a refreshed or deleted cohort changes
		// the per-customer cohort cache, which is wholesale too.
		db.NotifyAnalyticsCohortsChanged,
		// ADR-20261206150000: a removed value or a newly required field
		// counts at once rather than after the credential cache's minute.
		db.NotifyConsumerCredentialsChanged,
	}
	// With resync: a LISTEN reconnect or a full hub buffer loses notifications
	// (ADR-1344 §5 rule 3), and the route and app caches have no TTL.
	notif, err := db.SubscribeWithResync(ctx, pool, channels, log)
	if err != nil {
		log.Error("gatewayd: subscribe invalidations", "err", err)
		// subscribed stays open: /readyz must keep reporting 503 rather
		// than admit traffic to a gateway that cannot hear route changes.
		return
	}
	// The LISTEN is live from here on, so a notify fired now will be
	// delivered. Announce readiness only at this point — announcing at
	// goroutine entry would reintroduce exactly the window this closes.
	if subscribed != nil {
		close(subscribed)
	}
	gatewayNode := strings.TrimSpace(nodeName)
	// A named gateway stamps its edge-rule listener's liveness from this loop
	// (ADR-091 amendment 2026-10-27), so a loop that stops draining
	// notifications also stops vouching for this node in apid's convergence
	// barrier.
	var heartbeat <-chan time.Time
	if gatewayNode != "" {
		touchEdgeListenerHeartbeat(ctx, pool, inv, gatewayNode, log)
		ticker := time.NewTicker(state.EdgeListenerHeartbeatInterval)
		defer ticker.Stop()
		heartbeat = ticker.C
	}
	resync := resyncFlusher{interval: resyncFlushInterval}
	var resyncDue <-chan time.Time
	// Reconnect wrapper owns its own cancel via the deferred goroutine.
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat:
			touchEdgeListenerHeartbeat(ctx, pool, inv, gatewayNode, log)
		case <-resyncDue:
			resyncDue = nil
			flushAfterMissedNotifications(inv, log)
			resync.flushed(time.Now())
		case n, ok := <-notif:
			if !ok {
				// Defensive — wrapper keeps open until ctx cancels.
				return
			}
			if n.Channel == db.ResyncChannel {
				if now, wait := resync.request(time.Now()); now {
					flushAfterMissedNotifications(inv, log)
					resync.flushed(time.Now())
				} else if resyncDue == nil {
					resyncDue = time.After(wait)
				}
				continue
			}
			if n.Channel == db.NotifyProjectRollbackRouteChanged {
				if gatewayNode != "" {
					observeProjectRollbackRoute(ctx, pool, inv, n.Payload, gatewayNode, session, log)
				}
				continue
			}
			if n.Channel == db.NotifyDeploymentRouteChanged {
				payload, applied := handleDeploymentRouteInvalidation(ctx, inv, n.Payload, log)
				if applied && gatewayNode != "" {
					ackDeploymentRouteInvalidation(ctx, pool, payload.Generation, gatewayNode, log)
				}
				continue
			}
			handleInvalidation(ctx, inv, n, log)
			requestPublicRoutingRefresh(inv, n)
			if n.Channel == db.NotifyEdgeRuleChanged && gatewayNode != "" {
				ackEdgeRuleInvalidation(ctx, pool, n.Payload, gatewayNode, log)
			}
		}
	}
}

// resyncFlushInterval bounds how often missed notifications flush the caches:
// a cold burst that keeps overflowing the hub's buffer gets one flush at once
// and one at the end of the interval, not a re-resolve of every host per drop.
const resyncFlushInterval = 5 * time.Second

// resyncFlusher rate-limits flushAfterMissedNotifications.
type resyncFlusher struct {
	interval time.Duration
	last     time.Time
}

// request reports whether to flush now, or else how long until the next
// flush may run.
func (f *resyncFlusher) request(now time.Time) (bool, time.Duration) {
	if f.last.IsZero() || now.Sub(f.last) >= f.interval {
		return true, 0
	}
	return false, f.interval - now.Sub(f.last)
}

func (f *resyncFlusher) flushed(now time.Time) { f.last = now }

// flushAfterMissedNotifications reloads every notification-driven cache after
// deliveries may have been lost. Without it a missed app_changed,
// domain_changed, app_delete or account_deleted kept the old require-authn,
// basic-auth, allowlist and maintenance settings, a deleted app or a removed
// domain on this gateway until restart: those caches have no TTL.
func flushAfterMissedNotifications(inv invalidator, log *slog.Logger) {
	log.Warn("gatewayd: invalidation notifications may have been missed; flushing routing caches")
	inv.FlushRoutes()
	inv.ResetEdgeRules()
	inv.InvalidatePublicAuth()
	inv.InvalidateResponseCacheAll()
	if refresher, ok := inv.(interface{ RequestTrafficRevocationRefresh() }); ok {
		refresher.RequestTrafficRevocationRefresh()
	}
	if kills, ok := inv.(interface{ InvalidateFlagKills() }); ok {
		kills.InvalidateFlagKills()
	}
	if cohorts, ok := inv.(interface{ InvalidateFlagCohorts() }); ok {
		cohorts.InvalidateFlagCohorts()
	}
	if creds, ok := inv.(interface{ InvalidateConsumerCredentials(string) }); ok {
		creds.InvalidateConsumerCredentials("")
	}
}

func handleDeploymentRouteInvalidation(ctx context.Context, inv invalidator, raw string, log *slog.Logger) (db.DeploymentRouteChangedPayload, bool) {
	payload, err := db.ParseDeploymentRouteChangedPayload(raw)
	if err != nil {
		log.Warn("gatewayd: bad deployment_route_changed payload", "err", err)
		return db.DeploymentRouteChangedPayload{}, false
	}
	return payload, refreshDeploymentRoute(ctx, inv, payload, log)
}

func invalidateDeploymentResponseCache(inv invalidator, appID string) {
	if scoped, ok := inv.(interface{ InvalidateResponseCacheForDeploymentChange(string) }); ok {
		scoped.InvalidateResponseCacheForDeploymentChange(appID)
		return
	}
	inv.InvalidateResponseCacheByApp(appID)
}

func refreshDeploymentRoute(ctx context.Context, inv invalidator, payload db.DeploymentRouteChangedPayload, log *slog.Logger) bool {
	if admission, ok := inv.(interface{ InvalidateWorkloadAdmission(string) }); ok {
		admission.InvalidateWorkloadAdmission(payload.AppID)
	}
	invalidateDeploymentResponseCache(inv, payload.AppID)
	// Load the candidate target before publishing its 100% weight into this
	// process. Reversing this order creates a small 503 window when the old
	// cached target is assigned zero but the new target is not cached yet.
	if err := inv.RefreshLiveTargets(ctx, payload.AppID); err != nil {
		log.Warn("gatewayd: refresh deployment route targets failed", "app", payload.AppID, "generation", payload.Generation, "err", err)
		return false
	}
	if err := inv.RefreshDeploymentWeights(ctx, payload.AppID); err != nil {
		log.Warn("gatewayd: refresh deployment route weights failed", "app", payload.AppID, "generation", payload.Generation, "err", err)
		return false
	}
	if err := refreshPublicRoutingForRoute(ctx, inv, payload.AppID); err != nil {
		log.Warn("gatewayd: refresh deployment route routing view failed", "app", payload.AppID, "generation", payload.Generation, "err", err)
		return false
	}
	return true
}

func ackDeploymentRouteInvalidation(ctx context.Context, pool *pgxpool.Pool, generation int64, node string, log *slog.Logger) {
	body, err := json.Marshal(db.DeploymentRouteAckPayload{Generation: generation, Node: node})
	if err != nil {
		return
	}
	if err := db.Notify(ctx, pool, db.NotifyDeploymentRouteAck, string(body)); err != nil {
		log.Warn("gatewayd: acknowledge deployment route generation", "generation", generation, "node", node, "err", err)
	}
}

// touchEdgeListenerHeartbeat stamps node's edge listener heartbeat and, when
// the write succeeds, records it on inv's metrics, so an alert sees a stamp
// that stopped advancing without waiting for a rule change.
func touchEdgeListenerHeartbeat(ctx context.Context, pool *pgxpool.Pool, inv invalidator, node string, log *slog.Logger) {
	// Short: the write runs on the notification loop it vouches for.
	touchCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := state.NewPgStore(pool).TouchEdgeListenerHeartbeat(touchCtx, node); err != nil {
		log.Warn("gatewayd: edge listener heartbeat", "node", node, "err", err)
		return
	}
	if observer, ok := inv.(interface{ ObserveEdgeListenerHeartbeat(time.Time) }); ok {
		observer.ObserveEdgeListenerHeartbeat(time.Now())
	}
}

func ackEdgeRuleInvalidation(ctx context.Context, pool *pgxpool.Pool, raw, node string, log *slog.Logger) {
	payload, err := db.ParseEdgeRuleChangedPayload(raw)
	if err != nil || payload.Generation <= 0 {
		return // legacy notification: reset-only, no barrier to acknowledge
	}
	switch payload.Phase {
	case "prepare", "apply", "abort":
	default:
		return
	}
	body, err := json.Marshal(db.EdgeRuleAckPayload{
		Generation: payload.Generation,
		Phase:      payload.Phase,
		Node:       node,
	})
	if err != nil {
		return
	}
	if err := db.Notify(ctx, pool, db.NotifyEdgeRuleAck, string(body)); err != nil {
		log.Warn("gatewayd: acknowledge edge-rule generation", "generation", payload.Generation, "phase", payload.Phase, "err", err)
	}
}

// handleInvalidation applies a single notification to the caches. instance
// changes evict one entry from that app's targetSet (issue #168);
// app/domain changes flush the route caches wholesale (one-box scale,
// spec §4.3).
//
// Issue #168: the pg_notify payload now also carries instance_id (the
// schedd-engine's emitInstanceChanged emits it next to app_id). The
// listener uses that to drop exactly one entry from the per-app cache,
// leaving any siblings routable.
//
// Cache-self-destruct guard (issue #168): the wake flow emits TWO
// notifications per successful wake — WAKING/COLD_BOOTING right after
// CreateInstance (engine.go:375) and RUNNING after vmmd boot succeeds
// (engine.go:574 → 1277). PGBackend.Admit runs the gRPC RPC between
// these two emissions and adds the Target to the cache; without the
// state filter below, the RUNNING notification would evict the
// Target we just added, defeating the cache and creating a thundering
// herd under sustained load. Only evict on terminal-ish states where
// the instance has actually left the routable set.
//
// Job-task instances intentionally omit app_id. They carry kind="job"
// and are ignored by the app-route invalidator; customer-app events still
// require both app_id and instance_id and malformed payloads are logged.
func handleInvalidation(ctx context.Context, inv invalidator, n db.Notification, log *slog.Logger) {
	switch n.Channel {
	case db.NotifyFeatureFlagsChanged:
		if kills, ok := inv.(interface{ InvalidateFlagKills() }); ok {
			kills.InvalidateFlagKills()
		}
	case db.NotifyAnalyticsCohortsChanged:
		if cohorts, ok := inv.(interface{ InvalidateFlagCohorts() }); ok {
			cohorts.InvalidateFlagCohorts()
		}
	case db.NotifyConsumerCredentialsChanged:
		// An empty or malformed payload drops every app's entries.
		appID := strings.TrimSpace(n.Payload)
		if len(appID) > 64 {
			appID = ""
		}
		if creds, ok := inv.(interface{ InvalidateConsumerCredentials(string) }); ok {
			creds.InvalidateConsumerCredentials(appID)
		}
	case db.NotifyTrafficSecurityChanged:
		if _, err := db.ParseTrafficSecurityChangedPayload(n.Payload); err != nil {
			log.Warn("gatewayd: invalid traffic security notification", "err", err)
			return
		}
		if refresher, ok := inv.(interface{ RequestTrafficRevocationRefresh() }); ok {
			refresher.RequestTrafficRevocationRefresh()
		}
		// Refresh advisory app/account flags too. Decisions still use the
		// authoritative generation even when this notification was missed.
		inv.FlushRoutes()
	case db.NotifyInstanceReadinessChanged:
		var p struct {
			WakeID     string    `json:"wake_id"`
			NodeID     string    `json:"node_id"`
			AppID      string    `json:"app_id"`
			InstanceID string    `json:"instance_id"`
			Source     string    `json:"source"`
			Status     string    `json:"status"`
			At         time.Time `json:"at"`
			EventID    int64     `json:"event_id"`
		}
		if err := json.Unmarshal([]byte(n.Payload), &p); err != nil || p.AppID == "" || p.InstanceID == "" || p.At.IsZero() {
			log.Warn("gatewayd: bad instance_readiness_changed payload", "payload", n.Payload)
			return
		}
		if setter, ok := inv.(interface {
			SetInstanceReadinessForTarget(appID, instanceID, wakeID, nodeID, source, status string, at time.Time, eventID int64)
		}); ok {
			setter.SetInstanceReadinessForTarget(p.AppID, p.InstanceID, p.WakeID, p.NodeID, p.Source, p.Status, p.At, p.EventID)
		} else if setter, ok := inv.(interface {
			SetInstanceReadinessSource(appID, instanceID, source, status string, at time.Time, eventID int64)
		}); ok {
			setter.SetInstanceReadinessSource(p.AppID, p.InstanceID, p.Source, p.Status, p.At, p.EventID)
		} else if setter, ok := inv.(interface {
			SetInstanceReadiness(appID, instanceID, status string, at time.Time, eventID int64)
		}); ok {
			setter.SetInstanceReadiness(p.AppID, p.InstanceID, p.Status, p.At, p.EventID)
		}
	case db.NotifyInstanceChanged:
		var p struct {
			AppID      string `json:"app_id"`
			InstanceID string `json:"instance_id"`
			State      string `json:"state"`
			WakeID     string `json:"wake_id"`
			NodeID     string `json:"node_id"`
			Kind       string `json:"kind"`
		}
		if err := json.Unmarshal([]byte(n.Payload), &p); err != nil ||
			p.InstanceID == "" ||
			(p.Kind == "job" && p.AppID != "") ||
			(p.Kind != "job" && p.AppID == "") {
			log.Warn("gatewayd: bad instance_changed payload", "payload", n.Payload)
			return
		}
		if p.Kind == "job" {
			// Job instances are not addressable through the app gateway;
			// their lifecycle belongs to the jobs control-plane surface.
			return
		}
		// Lifecycle states (waking/cold_booting/running) leave the cache
		// alone — the entry is either pending admit (the WAKING emission
		// arrives BEFORE the gateway's RPC returns, no Target yet) or
		// already healthy (the RUNNING emission arrives AFTER
		// PGBackend.Admit has seeded the Target). Terminal-ish states
		// evict the entry so the next request re-admits.
		//
		// Tier A5 / ADR-066: state='migrating' is also terminal-ish
		// for routing purposes. Phase 1 of the cross-node handoff
		// has Park'd the VM on the source vmmd; the new owner is
		// mid-restore on the destination. Routing traffic to the
		// source node mid-handoff would land on a VM that's about
		// to be destroyed. The gateway-side evicts this entry so
		// the next request re-admits (which goes through the wake
		// path on the destination — see pkg/sched/migration_handoff.go
		// Phase 4's MigrateInstanceOwner which stamps node_id
		// before the gateway's RUNNING emission from the wake
		// path lands).
		//
		// Track boots in progress so a request answered at capacity while
		// another gateway's boot holds the slot waits for that boot rather
		// than 503ing after the flat settle wait (prod 2026-11-15).
		if boots, ok := inv.(interface {
			NoteInstanceBooting(appID, instanceID string)
			NoteInstanceSettled(appID, instanceID string)
		}); ok {
			if p.State == "waking" || p.State == "cold_booting" {
				boots.NoteInstanceBooting(p.AppID, p.InstanceID)
			} else {
				boots.NoteInstanceSettled(p.AppID, p.InstanceID)
			}
		}
		switch p.State {
		case "running":
			// RUNNING may have been produced by another gateway process,
			// by a schedd-side wake producer, or by the service desired-count
			// reconciler. The latter can add a replica while this picker
			// already has a healthy sibling, so the normal empty-cache
			// reconciliation is insufficient: merge the authoritative set
			// even when the local cache is non-empty. Keep the older
			// ReconcileLiveTargets fallback for invalidators that predate the
			// explicit refresh seam.
			if refresher, ok := inv.(interface {
				RefreshLiveTargets(context.Context, string) error
			}); ok {
				if err := refresher.RefreshLiveTargets(ctx, p.AppID); errors.Is(err, gateway.ErrTargetPlacementChanged) {
					// A newer placement reached the picker during the read;
					// the 1 s placement repair converges it (~100/day/node).
					log.Debug("gatewayd: refresh running instance raced a newer placement", "app_id", p.AppID, "instance_id", p.InstanceID)
				} else if err != nil {
					log.Warn("gatewayd: refresh running instance", "app_id", p.AppID, "instance_id", p.InstanceID, "err", err)
				}
			} else if reconciler, ok := inv.(interface {
				ReconcileLiveTargets(context.Context, string) error
			}); ok {
				if err := reconciler.ReconcileLiveTargets(ctx, p.AppID); err != nil {
					log.Warn("gatewayd: reconcile running instance", "app_id", p.AppID, "instance_id", p.InstanceID, "err", err)
				}
			}
		case "frozen":
			// A frozen VM (ADR-1151) is paused: the next request must go
			// through schedd, which thaws it, never straight to the guest.
			// The thaw brings back the same instance ID, so the route is
			// withdrawn without the stale-target quarantine.
			if w, ok := inv.(interface {
				WithdrawInstance(appID, instanceID string)
			}); ok {
				w.WithdrawInstance(p.AppID, p.InstanceID)
			} else {
				inv.EvictInstance(p.AppID, p.InstanceID)
			}
		case "stopped", "failed", "parked", "snapshotting", "migrating", "draining":
			if scoped, ok := inv.(interface {
				EvictInstanceForRoutingIdentity(string, string, string, string)
			}); ok {
				scoped.EvictInstanceForRoutingIdentity(p.AppID, p.InstanceID, p.WakeID, p.NodeID)
			} else if scoped, ok := inv.(interface{ EvictInstanceForWake(string, string, string) }); ok {
				scoped.EvictInstanceForWake(p.AppID, p.InstanceID, p.WakeID)
			} else {
				inv.EvictInstance(p.AppID, p.InstanceID)
			}
		}
	case db.NotifyAppChanged:
		// APID publishes a JSON envelope, while the maintenance-mode
		// database trigger publishes a bare app ID. Decode both before
		// touching caches; a JSON document is never an app-cache key.
		if appID, err := appChangedID(n.Payload); err == nil {
			if primer, ok := inv.(interface{ PreInstantiateAppMetrics(string) }); ok {
				primer.PreInstantiateAppMetrics(appID)
			}
			inv.ResetApp(appID)
			inv.InvalidateRoutesForApp(appID)
			inv.InvalidateResponseCacheByApp(appID)
		} else {
			if observer, ok := inv.(interface{ ObserveNotificationPayloadRejected() }); ok {
				observer.ObserveNotificationPayloadRejected()
			}
			// Preserve the conservative fallback when no app can be
			// identified, including malformed or incomplete envelopes.
			inv.FlushRoutes()
			inv.InvalidateResponseCacheAll()
		}
	case db.NotifyAppDelete:
		var p struct {
			AppID string `json:"app_id"`
		}
		if err := json.Unmarshal([]byte(n.Payload), &p); err == nil && p.AppID != "" {
			// Before ResetApp, which drops the cached app the account comes
			// from: the deleted app's rules stop applying to the account's
			// other apps (ADR-091 amendment 2026-10-28).
			if edge, ok := inv.(interface{ InvalidateEdgeRulesOfDeletedApp(string) }); ok {
				edge.InvalidateEdgeRulesOfDeletedApp(p.AppID)
			}
			inv.ResetApp(p.AppID)
			inv.InvalidateRoutesForApp(p.AppID)
			inv.InvalidateResponseCacheByApp(p.AppID)
			if counts, ok := inv.(interface{ ForgetDeletedAppRequestCounts(string) }); ok {
				counts.ForgetDeletedAppRequestCounts(p.AppID)
			}
		} else {
			inv.FlushRoutes()
			inv.InvalidateResponseCacheAll()
		}
	case db.NotifyAccountDeleted:
		// The payload names only the account; its apps are already
		// gone from Postgres. Account purges are a daily sweep, so a
		// full flush is cheap.
		inv.FlushRoutes()
		inv.InvalidateResponseCacheAll()
	case db.NotifyDomainChanged:
		inv.FlushRoutes()
	case db.NotifyDomainVerify:
		// F4 wildcard rows are minted eagerly after DNS ownership is
		// confirmed. Keep this optional so existing invalidators and
		// exact-domain-only deployments remain source-compatible.
		var p struct {
			Domain string `json:"domain"`
		}
		if err := json.Unmarshal([]byte(n.Payload), &p); err != nil || p.Domain == "" {
			log.Warn("gatewayd: bad domain_verify payload", "payload", n.Payload)
			return
		}
		if requester, ok := inv.(interface {
			RequestCertForWildcardDomain(context.Context, string) error
		}); ok {
			if err := requester.RequestCertForWildcardDomain(ctx, p.Domain); err != nil {
				log.Warn("gatewayd: wildcard cert mint failed", "domain", p.Domain, "err", err)
			}
		}
	case db.NotifyKeyChanged:
		// Issue #477 / ADR-079. A key rotation across the
		// platform could change which api_keys resolve
		// against which apps for both the require_authn
		// (issue #560) and public_auth bearer (issue #477)
		// gates. The auth chain itself reads through Postgres
		// on every request, so the auth-side effect of a
		// key rotation is bounded by the auth chain's own
		// cache (pkg/auth's connection-pool TTL). The
		// public-auth cache (basic-auth unsealed creds,
		// 60s TTL) needs an explicit invalidation because
		// it doesn't read through Postgres on the hot
		// path. The payload (key_id) is intentionally
		// dropped: the cache maps (appID, sealed-hash) →
		// entry without a per-entry key-tag, so a key
		// rotation drops the whole cache. Operators who
		// rotate a key on a busy account pay at most one
		// cache rebuild across all public-auth-locked
		// apps (acceptable because key rotations are
		// rare; the next request re-unseals cleanly).
		inv.InvalidatePublicAuth()
	case db.NotifyDeploymentChanged:
		// Issue #556 / PR-B. A `faas traffic set --percent N`
		// updates deployments.traffic_percent under FOR UPDATE
		// and emits this notification. The gateway-side
		// appPicker holds an in-memory weight table per app;
		// RefreshDeploymentWeights reloads it from Postgres
		// so the next Pick reflects the new ratio within ~1s.
		// Empty / malformed payloads are logged-and-dropped —
		// the picker retains its current weights until the
		// next valid event (better to over-stale than to
		// crash the edge loop). A non-nil refresh error is
		// logged-and-continued: a brief staleness window is
		// preferable to crashing the notify path.
		//
		// Issue #72 / ADR-125 PR-A3: the same channel carries
		// mirror-rule notifications via a `kind="mirror"`
		// discriminant (PR-A2 emits this from
		// cmd/apid/handlers_mirrors.go). Both flows write the
		// SAME channel — NotifyDeploymentChanged — but consume
		// DIFFERENT discriminators. Branch on `kind` here; an
		// empty `kind` (legacy / traffic-split) hits the
		// upstream weight refresh.
		var p struct {
			AppID        string `json:"app_id"`
			DeploymentID string `json:"deployment_id"`
			Kind         string `json:"kind"`
		}
		if err := json.Unmarshal([]byte(n.Payload), &p); err != nil || p.AppID == "" {
			log.Warn("gatewayd: bad deployment_changed payload", "payload", n.Payload)
			return
		}
		switch p.Kind {
		case "mirror":
			// Mirror rule mutation: refresh the per-app
			// mirror rules cache so the dispatch fanout
			// sees the new rule within ~1s of the apid
			// write. RefreshMirrorRules is safe to call
			// even when the app has no rules (no-op
			// allocation beyond the cache write).
			if err := inv.RefreshMirrorRules(ctx, p.AppID); err != nil {
				log.Warn("gatewayd: refresh mirror rules failed", "app", p.AppID, "err", err)
			}
		default:
			// Companion routes and primary ingress are hydrated from the live
			// deployment set. The app cache has no TTL, so evict this app before
			// refreshing weights; otherwise a new proxy route, including an
			// exact deployment-preview pin, could remain stale for the lifetime
			// of the gateway process.
			inv.InvalidateRoutesForApp(p.AppID)
			inv.ResetApp(p.AppID)
			// Clear ordinary cache entries. Prepared groups are fenced by
			// the exact committed production routing view.
			invalidateDeploymentResponseCache(inv, p.AppID)
			// A traffic update can give a previously cold deployment a positive
			// weight. Re-read running instances before publishing that weight so
			// a missed instance_changed notification cannot leave the picker
			// falling back to a sibling with a different traffic share.
			if err := inv.RefreshLiveTargets(ctx, p.AppID); err != nil {
				log.Warn("gatewayd: refresh deployment targets failed", "app", p.AppID, "err", err)
				return
			}
			if err := inv.RefreshDeploymentWeights(ctx, p.AppID); err != nil {
				log.Warn("gatewayd: refresh deployment weights failed", "app", p.AppID, "err", err)
			}
		}
	case db.NotifyDeploymentSmokeChallenge:
		var p struct {
			AppID        string    `json:"app_id"`
			DeploymentID string    `json:"deployment_id"`
			Token        string    `json:"token"`
			ExpiresAt    time.Time `json:"expires_at"`
		}
		if err := json.Unmarshal([]byte(n.Payload), &p); err != nil || p.AppID == "" || p.DeploymentID == "" || p.Token == "" || p.ExpiresAt.IsZero() {
			log.Warn("gatewayd: bad deployment smoke challenge", "payload_length", len(n.Payload))
			return
		}
		if authorizer, ok := inv.(interface {
			AuthorizeDeploymentSmoke(string, string, string, time.Time)
		}); ok {
			authorizer.AuthorizeDeploymentSmoke(p.AppID, p.DeploymentID, p.Token, p.ExpiresAt)
		}
	case db.NotifyRouteProbeChallenge:
		var p struct {
			Scope        string    `json:"scope"`
			AppID        string    `json:"app_id"`
			DeploymentID string    `json:"deployment_id"`
			Token        string    `json:"token"`
			ExpiresAt    time.Time `json:"expires_at"`
			// Unbilled marks a protection-baseline health probe
			// (ADR-20261116120000 §3).
			Unbilled       bool   `json:"unbilled"`
			Serving        bool   `json:"serving"`
			ComparisonPath string `json:"comparison_path"`
		}
		if err := json.Unmarshal([]byte(n.Payload), &p); err != nil || p.AppID == "" || (!p.Serving && p.DeploymentID == "") || p.Token == "" || p.ExpiresAt.IsZero() {
			log.Warn("gatewayd: bad route probe challenge", "payload_length", len(n.Payload))
			return
		}
		if p.Serving {
			if authorizer, ok := inv.(interface {
				AuthorizeServingRouteProbe(string, string, time.Time)
			}); ok {
				authorizer.AuthorizeServingRouteProbe(p.AppID, p.Token, p.ExpiresAt)
			}
			return
		}
		if p.Unbilled {
			if authorizer, ok := inv.(interface {
				AuthorizeUnbilledRouteProbe(string, string, string, time.Time)
			}); ok {
				authorizer.AuthorizeUnbilledRouteProbe(p.AppID, p.DeploymentID, p.Token, p.ExpiresAt)
			}
			return
		}
		if p.ComparisonPath != "" {
			if authorizer, ok := inv.(interface {
				AuthorizeComparisonRouteProbe(string, string, string, string, time.Time)
			}); ok {
				authorizer.AuthorizeComparisonRouteProbe(p.AppID, p.DeploymentID, p.Token, p.ComparisonPath, p.ExpiresAt)
				return
			}
		}
		if p.Scope != "" {
			if authorizer, ok := inv.(interface {
				AuthorizeRouteProbeForScope(string, string, string, string, time.Time)
			}); ok {
				authorizer.AuthorizeRouteProbeForScope(p.AppID, p.DeploymentID, p.Token, p.Scope, p.ExpiresAt)
			}
			return
		}
		if authorizer, ok := inv.(interface {
			AuthorizeRouteProbe(string, string, string, time.Time)
		}); ok {
			authorizer.AuthorizeRouteProbe(p.AppID, p.DeploymentID, p.Token, p.ExpiresAt)
		}
	case db.NotifyCachePurge:
		var p struct {
			AppID    string `json:"app_id"`
			PathGlob string `json:"path_glob"`
			Tag      string `json:"tag"`
		}
		if err := json.Unmarshal([]byte(n.Payload), &p); err != nil || p.AppID == "" {
			log.Warn("gatewayd: bad cache purge payload", "payload", n.Payload)
			return
		}
		if p.Tag != "" && p.PathGlob != "" {
			log.Warn("gatewayd: cache purge has both path and tag", "app", p.AppID)
			return
		}
		var err error
		if p.Tag != "" {
			err = inv.InvalidateResponseCacheByTag(p.AppID, p.Tag)
		} else {
			err = inv.InvalidateResponseCacheByPath(p.AppID, p.PathGlob)
		}
		if err != nil {
			log.Warn("gatewayd: cache purge failed", "app", p.AppID, "path", p.PathGlob, "tag", p.Tag, "err", err)
		}
	case db.NotifyEdgeRuleChanged:
		// Issue #561 / ADR-089 PR 3. A create / update /
		// delete on any edge_rule row emits this notification
		// (cmd/apid/handlers_edge_rules.go:256/455/511).
		// Wholesale Reset — the cache is advisory and a
		// stale read only widens the hit window (the
		// gateway.App cross-account check catches a
		// deleted target). The payload (app_id, rule_id)
		// is intentionally dropped: the cache is per-host
		// keyed, and we'd need the rule's match_host to
		// surgical-evict. Wholesale flush is cheaper and
		// correct.
		payload, parseErr := db.ParseEdgeRuleChangedPayload(n.Payload)
		if parseErr == nil && payload.Generation > 0 && payload.Phase == "prepare" {
			if converger, ok := inv.(interface {
				BeginEdgeRuleConvergence(string, string, []string, int64)
			}); ok {
				converger.BeginEdgeRuleConvergence(payload.AccountID, payload.AppID, payload.MatchHosts, payload.Generation)
			}
			return
		}
		if parseErr == nil && payload.Generation > 0 && payload.Phase == "abort" {
			if converger, ok := inv.(interface {
				EndEdgeRuleConvergence(string, string, []string, int64)
			}); ok {
				converger.EndEdgeRuleConvergence(payload.AccountID, payload.AppID, payload.MatchHosts, payload.Generation)
			}
			return
		}
		// ADR-122 §Decision: the kind=cache store is dropped with the
		// rule cache — a new rule might apply to a path the store already
		// populated under a deleted rule, a deleted rule might have
		// populated entries no rule now matches, a mutated rule might
		// have changed max_age / stale_if_error. Both are scoped to the
		// mutation's hosts and apps; an unparseable payload keeps the
		// wholesale flush.
		if parseErr != nil {
			inv.ResetEdgeRules()
			inv.InvalidateResponseCacheAll()
		} else {
			invalidateEdgeRuleScope(ctx, inv, payload.AccountID, payload.AppID, payload.MatchHosts)
		}
		if parseErr == nil && payload.Generation > 0 && payload.Phase == "apply" {
			if converger, ok := inv.(interface {
				EndEdgeRuleConvergence(string, string, []string, int64)
				SetEdgeRuleLoadedGeneration(int64)
			}); ok {
				converger.SetEdgeRuleLoadedGeneration(payload.Generation)
				converger.EndEdgeRuleConvergence(payload.AccountID, payload.AppID, payload.MatchHosts, payload.Generation)
			}
		}
	case db.NotifyTenantSurfaceChanged:
		// ADR-100 / issue #879: any mutation on
		// tenant_surfaces or tenant_hostnames (insert /
		// update / delete) emits this notification with the
		// bare surface uuid as payload. The cert-remint
		// goroutine re-reads the surface + verified hostnames
		// (defence against notify loss — the trigger at
		// migrations/00243 fires on every relevant row
		// change, including the verified_at flip), then asks
		// the issuer for a fresh cert. The SAN set is
		// deterministic (sort-by-hostname) so re-mints
		// against the same verified set produce identical
		// (primary, sans) tuples.
		//
		// Errors are logged-and-swallowed: a failed mint
		// re-tries on the next mutation; we never block the
		// notify path on a transient CA failure.
		if err := inv.RequestCertForSurface(ctx, n.Payload); err != nil {
			log.Warn("gatewayd: cert remint failed", "surface", n.Payload, "err", err)
		}
	case db.NotifyCorsPresetChanged:
		// Issue #975 #4 PR-B / ADR-129 D4. The trigger at
		// migrations/00428 fires pg_notify
		// ('cors_preset_changed', NEW.account_id::text) on
		// every cors_presets INSERT / UPDATE / DELETE. The
		// compile path (cmd/gatewayd-internal/edge_rules.go
		// ::compileCORSRules) bakes the preset's
		// allow_origins / allow_methods / etc. into the
		// resolved EdgeRuleCORSResolved slice at compile
		// time, so a preset edit leaves stale resolved
		// shapes in the per-host LRU. The account's cached
		// responses are purged too so old CORS headers cannot
		// survive in them. Only the account in the payload is
		// invalidated (invalidateCorsPresetChange, ADR-091
		// amendment 2026-10-28): presets are per account.
		//
		// Empty / missing payload is logged-and-dropped:
		// the production trigger always emits
		// NEW/OLD.account_id, so an empty payload signals a
		// bug or a future trigger revision. Better to
		// over-stale than to evict on a misrouted event.
		if n.Payload == "" {
			log.Warn("gatewayd: bad cors_preset_changed payload", "payload", n.Payload)
			return
		}
		invalidateCorsPresetChange(ctx, inv, n.Payload)
	}
}

func (r pgRouter) deploymentAliasReserved(ctx context.Context, label string) (bool, error) {
	store, ok := r.store.(state.DeploymentAliasReservationStore)
	if ok {
		return store.DeploymentAliasReserved(ctx, label)
	}
	if _, supportsAliases := r.store.(state.DeploymentAliasRoutingStore); supportsAliases {
		return false, errors.New("deployment alias reservation reader is unavailable")
	}
	return false, nil
}

// functionRunnerSlots is a function app's runner execution slots for burst
// scale-out (gateway.App.FunctionRunnerSlots); zero for other apps.
func functionRunnerSlots(app state.App) int {
	if app.Type != state.AppTypeFunction || app.Runtime == "" {
		return 0
	}
	return api.FunctionRunnerSlots(app.Manifest.FunctionConcurrency)
}
