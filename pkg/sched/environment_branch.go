package sched

import (
	"context"
	"errors"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// environmentBranchDeployment reports whether an environment branch created
// this deployment from its parent's artifact (ADR-20261031193635). Stores
// without branch support never created one.
func (e *Engine) environmentBranchDeployment(ctx context.Context, deploymentID string) (bool, error) {
	reader, ok := e.store.(state.EnvironmentBranchDeploymentReader)
	if !ok {
		return false, nil
	}
	return reader.EnvironmentBranchDeployment(ctx, deploymentID)
}

// environmentBranchDataReady reports whether the branch that created the
// deployment has finished copying its data.
func (e *Engine) environmentBranchDataReady(ctx context.Context, deploymentID string) (bool, error) {
	reader, ok := e.store.(state.EnvironmentBranchDeploymentReader)
	if !ok {
		return true, nil
	}
	return reader.EnvironmentBranchDataReady(ctx, deploymentID)
}

// WarmEnvironmentBranchDeployment boots one instance of a deployment an
// environment branch made from its parent's artifact, once it is live. Such a
// deployment activates without a boot, so without this the branch's first
// request waits for a cold boot (ADR-20261031193635 amendment 2026-11-29).
// The instance is billed and idles out like any other; when it parks it leaves
// the branch's first snapshot. A deployment that already has a snapshot or a
// running instance is left alone, so a repeated notification does not boot
// it again. Failures are logged: the first request still cold boots.
func (e *Engine) WarmEnvironmentBranchDeployment(ctx context.Context, deploymentID string) {
	dep, app, ok := e.environmentBranchWarmStartTarget(ctx, deploymentID)
	if !ok {
		return
	}
	res, err := e.Wake(ctx, app.ID, dep.ID, dep.Scope, TriggerEnvironmentBranchWarmStart)
	if err != nil {
		e.log.Info("sched: environment branch warm start did not boot; its first request will", "app", app.ID, "deployment", dep.ID, "scope", dep.Scope, "err", err)
		return
	}
	e.log.Info("sched: environment branch warm start", "app", app.ID, "deployment", dep.ID, "scope", dep.Scope, "instance", res.InstanceID)
}

// environmentBranchWarmStartTarget returns the deployment and its app when
// this schedd should warm-start it.
func (e *Engine) environmentBranchWarmStartTarget(ctx context.Context, deploymentID string) (state.Deployment, state.App, bool) {
	dep, err := e.store.DeploymentByID(ctx, deploymentID)
	if err != nil || dep.Status != state.DeployLive {
		return state.Deployment{}, state.App{}, false
	}
	branch, err := e.environmentBranchDeployment(ctx, dep.ID)
	if err != nil || !branch {
		return state.Deployment{}, state.App{}, false
	}
	app, err := e.store.AppByID(ctx, dep.AppID)
	if err != nil || !e.ownsApp(app) || app.Status != state.AppActive {
		return state.Deployment{}, state.App{}, false
	}
	if app, err = state.ResolveAppForDeployment(ctx, e.store, app, dep); err != nil {
		return state.Deployment{}, state.App{}, false
	}
	if mode := executionModeForApp(app); mode != api.ExecutionModeRequest && mode != api.ExecutionModeService {
		return state.Deployment{}, state.App{}, false
	}
	if _, err := e.store.LatestSnapshot(ctx, dep.ID); !errors.Is(err, state.ErrNotFound) {
		return state.Deployment{}, state.App{}, false
	}
	return dep, app, true
}
