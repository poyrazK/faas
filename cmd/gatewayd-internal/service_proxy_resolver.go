package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/servicebinding"
	"github.com/onebox-faas/faas/pkg/state"
)

// newServiceProxyResolver gives project PR previews an environment-scoped
// service namespace. A preview first looks for the named workload inside its
// own account/project/PR tuple. When that sibling is absent, resolution falls
// back to the production slug; newServiceProxyAuthorizer then applies the
// project's preview_service_policy before any endpoint lookup or wake.
//
// Registered scenario test sessions use a stricter run-scoped namespace with
// no production fallback. Production callers, standalone previews,
// unregistered developer sessions, and legacy preview rows without project
// identity retain global slug resolution.
func newServiceProxyResolver(store servicePolicyApps) gateway.ServiceProxyResolver {
	return func(ctx context.Context, callerAppID, service string) (gateway.ServiceTarget, bool, error) {
		scopedPreviewCaller := false
		var productionCaller state.App
		if isAppID(callerAppID) {
			caller, err := store.AppByID(ctx, callerAppID)
			switch {
			case err == nil:
				productionCaller = caller
				if caller.Status == state.AppDeleted {
					return gateway.ServiceTarget{}, false, nil
				}
				if caller.PreviewOfSlug != "" && caller.PreviewPrNumber == 0 {
					member, lookupErr := store.ScenarioTestMemberByApp(ctx, caller.ID)
					if lookupErr == nil {
						// Test runs never reach production, including when a logical
						// sibling has not started or has already been torn down.
						target, targetErr := store.ScenarioTestAppByWorkload(ctx, member.AccountID, member.RunID, service)
						if errors.Is(targetErr, state.ErrNotFound) {
							return gateway.ServiceTarget{}, false, nil
						}
						if targetErr != nil {
							return gateway.ServiceTarget{}, false, fmt.Errorf("resolve test service %q: %w", service, targetErr)
						}
						if routeOnlyApp(target) {
							return gateway.ServiceTarget{}, false, nil
						}
						resolved := serviceTargetFromApp(target, true)
						resolved.ScenarioTestRunID = member.RunID
						return resolved, target.ID != "", nil
					}
					if !errors.Is(lookupErr, state.ErrNotFound) {
						return gateway.ServiceTarget{}, false, fmt.Errorf("resolve test caller: %w", lookupErr)
					}
				}
				if caller.PreviewOfSlug != "" && caller.PreviewPrNumber > 0 && caller.ProjectID != "" {
					scopedPreviewCaller = true
					preview, lookupErr := store.PreviewAppByProjectWorkload(
						ctx, caller.AccountID, caller.ProjectID, caller.PreviewPrNumber, service,
					)
					// Set replacement marks obsolete siblings stale before it
					// commits. Never route to one while janitor cleanup waits.
					if lookupErr == nil && preview.PreviewPrState != state.PreviewPrStateStale &&
						preview.PreviewPrState != state.PreviewPrStateTearingDown &&
						preview.PreviewPrState != state.PreviewPrStateTornDown {
						if routeOnlyApp(preview) {
							return gateway.ServiceTarget{}, false, nil
						}
						return serviceTargetFromApp(preview, true), preview.ID != "", nil
					}
					if lookupErr != nil && !errors.Is(lookupErr, state.ErrNotFound) {
						return gateway.ServiceTarget{}, false, fmt.Errorf("resolve preview service %q: %w", service, lookupErr)
					}
				}
				// A PR preview of an app bound without a project names the
				// other apps of its preview set by their production slugs; the
				// call reaches their previews. Any other name falls through,
				// and the authorizer refuses a production target
				// (ADR-20261105090226).
				if servicebinding.StandalonePRPreview(caller) {
					if peers, ok := store.(servicebinding.PreviewSetPeerStore); ok {
						peer, found, peerErr := servicebinding.PreviewSetPeer(ctx, peers, caller, service)
						if peerErr != nil {
							return gateway.ServiceTarget{}, false, peerErr
						}
						if found {
							if routeOnlyApp(peer) {
								return gateway.ServiceTarget{}, false, nil
							}
							return serviceTargetFromApp(peer, true), true, nil
						}
					}
				}
			case errors.Is(err, state.ErrNotFound):
				// Preserve the existing response contract: resolve the named
				// service, then let the authorizer turn an unknown caller into a
				// tenant-boundary denial rather than a registry outage.
			default:
				return gateway.ServiceTarget{}, false, fmt.Errorf("resolve caller app: %w", err)
			}
		}

		if scopedPreviewCaller {
			// The sibling lookup above owns preview isolation. A permitted
			// production fallback uses the same project alias as production.
			productionCaller.PreviewOfSlug = ""
		}
		app, err := serviceAppByName(ctx, store, productionCaller, service)
		if errors.Is(err, state.ErrNotFound) {
			return gateway.ServiceTarget{}, false, nil
		}
		if err != nil {
			return gateway.ServiceTarget{}, false, fmt.Errorf("resolve service %q: %w", service, err)
		}
		if scopedPreviewCaller && app.PreviewOfSlug != "" {
			// A generated preview slug is not an escape hatch from the
			// environment key. Only the scoped workload lookup above may
			// select a preview target for a project PR caller.
			return gateway.ServiceTarget{}, false, nil
		}
		if routeOnlyApp(app) {
			return gateway.ServiceTarget{}, false, nil
		}
		return serviceTargetFromApp(app, false), app.ID != "", nil
	}
}

// routeOnlyApp reports a route split's route app (ADR-20261121170000
// amendment 6). It serves one route of its source app and answers only
// through that app's hostnames, so no service name, service address or
// binding reaches it: to every caller it is not a service.
func routeOnlyApp(app state.App) bool {
	return app.RouteOfAppID != ""
}

func serviceTargetFromApp(app state.App, isPreview bool) gateway.ServiceTarget {
	return gateway.ServiceTarget{
		AppID:            app.ID,
		ProjectID:        app.ProjectID,
		PreviewScoped:    isPreview,
		AppProtocol:      app.AppProtocol,
		WebSocketEnabled: app.WebSocketEnabled,
	}
}

func newServiceProxyEnvironmentBindingResolver(store state.Store) gateway.ServiceProxyEnvironmentBindingResolver {
	return func(ctx context.Context, callerAppID, callerDeploymentID, service string) (gateway.ServiceProxyEnvironmentBinding, bool, bool, error) {
		route, managed, found, err := resolveFrozenProjectBinding(ctx, store, callerAppID, callerDeploymentID, service)
		projectPolicy := managed
		if err == nil && !managed {
			if bindingStore, ok := store.(state.EnvironmentGitOpsServiceBindingStore); ok {
				route, managed, found, err = bindingStore.ResolveEnvironmentGitOpsServiceBinding(ctx, callerAppID, callerDeploymentID, service)
			}
		}
		if err != nil {
			if errors.Is(err, state.ErrConflict) || errors.Is(err, state.ErrInvalidArgument) {
				return gateway.ServiceProxyEnvironmentBinding{}, managed, false, gateway.ErrServiceProxyBindingDenied
			}
			return gateway.ServiceProxyEnvironmentBinding{}, managed, false, fmt.Errorf("resolve GitOps service binding %q: %w", service, err)
		}
		if !managed || !found {
			return gateway.ServiceProxyEnvironmentBinding{}, managed, found, nil
		}
		target, err := store.AppByID(ctx, route.TargetAppID)
		if err != nil {
			return gateway.ServiceProxyEnvironmentBinding{}, true, false, fmt.Errorf("load GitOps service target: %w", err)
		}
		if target.ID != route.TargetAppID || target.Status == state.AppDeleted || target.AccountID != route.AccountID || routeOnlyApp(target) {
			return gateway.ServiceProxyEnvironmentBinding{}, true, false, gateway.ErrServiceProxyBindingDenied
		}
		resolvedTarget := serviceTargetFromApp(target, false)
		resolvedTarget.Scope = route.Scope
		if projectPolicy {
			resolvedTarget.AppProtocol, resolvedTarget.WebSocketEnabled = route.AppProtocol, route.WebSocketEnabled
		}
		return gateway.ServiceProxyEnvironmentBinding{
			FrozenPolicy:       true,
			Target:             resolvedTarget,
			TargetDeploymentID: route.TargetDeploymentID,
			ReleaseSetID:       route.ReleaseSetID,
			AccountID:          route.AccountID,
			RequireHTTPS:       route.RequireHTTPS,
			CallScope:          route.CallScope,
			Reliability:        route.Reliability,
		}, true, true, nil
	}
}

// serviceAppByName resolves project aliases through the read the store has: a
// pinned policy view looks up one alias, a full store reads the project.
func serviceAppByName(ctx context.Context, store servicePolicyApps, caller state.App, service string) (state.App, error) {
	switch reader := store.(type) {
	case state.ProjectServiceLookupReader:
		return state.AppByServiceLookup(ctx, reader, caller, service)
	case state.ProjectServiceReader:
		return state.AppByServiceName(ctx, reader, caller, service)
	}
	return state.App{}, errors.New("project service lookup is unavailable")
}
