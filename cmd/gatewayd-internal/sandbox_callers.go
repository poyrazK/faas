package main

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxtcp"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// sandboxCallerStore is what admitting an app's connection to a sandbox reads.
type sandboxCallerStore interface {
	appaccess.Store
	ServiceAddressCallerByHostIP(ctx context.Context, nodeName, hostIP string) (state.ServiceAddressCaller, error)
}

// sandboxCallers admits apps' connections to the sandbox sessions that let
// them in (ADR-20261225075804 §1). Access is read for every name lookup and
// every connection.
type sandboxCallers struct {
	store   sandboxCallerStore
	resolve func(ctx context.Context, d agentstore.SandboxCallerDial) (agentstore.SandboxCallerTarget, error)
}

// session returns the session d reaches for the calling deployment, when both
// sides agree: the session names the app and environment, and the app lists
// the environment in sandbox_target_environments. The session's owner must
// still be allowed to read the app.
func (c sandboxCallers) session(ctx context.Context, d agentstore.SandboxCallerDial, deploymentID string) (agentstore.SandboxCallerTarget, bool, error) {
	none := agentstore.SandboxCallerTarget{}
	app, err := c.store.AppByID(ctx, d.AppID)
	if errors.Is(err, state.ErrNotFound) || err == nil && (app.Status == state.AppDeleted || len(app.Manifest.SandboxTargetEnvironments) == 0) {
		return none, false, nil
	}
	if err != nil {
		return none, false, fmt.Errorf("sandbox caller: load app: %w", err)
	}
	if d.Environment, err = c.environment(ctx, app.ID, deploymentID); err != nil {
		return none, false, err
	}
	if !slices.Contains(app.Manifest.SandboxTargetEnvironments, d.Environment) {
		return none, false, nil
	}
	target, err := c.resolve(ctx, d)
	if errors.Is(err, agentstore.ErrNotFound) {
		return none, false, nil
	}
	if err != nil {
		return none, false, err
	}
	standing, err := appaccess.Standing(ctx, c.store, target.AccountID, app, authz.OrgActionReadApp)
	if err != nil {
		return none, false, fmt.Errorf("sandbox caller: check the session's access to the app: %w", err)
	}
	return target, standing, nil
}

// environment is the scope the deployment runs in. An instance without a
// deployment is a legacy production one.
func (c sandboxCallers) environment(ctx context.Context, appID, deploymentID string) (string, error) {
	if deploymentID == "" {
		return api.DefaultEnvScope, nil
	}
	dep, err := c.store.DeploymentByID(ctx, deploymentID)
	if err != nil {
		return "", fmt.Errorf("sandbox caller: load deployment: %w", err)
	}
	if dep.AppID != appID {
		return "", fmt.Errorf("sandbox caller: deployment %s is not the app's", deploymentID)
	}
	if state.IsProductionRoutingScope(dep.Scope) {
		return api.DefaultEnvScope, nil
	}
	return dep.Scope, nil
}

// target implements gateway.ServiceTCPSandboxes.Resolve.
func (c sandboxCallers) target(ctx context.Context, callerAppID, callerDeploymentID string, address netip.Addr) (gateway.SandboxSessionTarget, bool, error) {
	t, ok, err := c.session(ctx, agentstore.SandboxCallerDial{AppID: callerAppID, Address: address}, callerDeploymentID)
	if err != nil || !ok {
		return gateway.SandboxSessionTarget{}, false, err
	}
	if t.State != agentstore.SandboxReady && t.State != agentstore.SandboxFrozen || t.NodeID == "" || t.Instance == "" {
		return gateway.SandboxSessionTarget{}, false, fmt.Errorf("%w: sandbox session %s is %s", gateway.ErrServiceTCPTargetUnavailable, t.SandboxID, t.State)
	}
	app, err := c.store.AppByID(ctx, callerAppID)
	if err != nil {
		return gateway.SandboxSessionTarget{}, false, fmt.Errorf("sandbox caller: load app: %w", err)
	}
	account, err := c.store.AccountByID(ctx, app.AccountID)
	if err != nil {
		return gateway.SandboxSessionTarget{}, false, fmt.Errorf("sandbox caller: load the app's account: %w", err)
	}
	return gateway.SandboxSessionTarget{SandboxID: t.SandboxID, AccountID: t.AccountID, NodeID: t.NodeID, InstanceID: t.Instance,
		CallerAccountID: account.ID, CallerPlan: account.Plan}, true, nil
}

// addresses answers service DNS for session names. A paused session keeps its
// address; connecting to it is what fails.
func (c sandboxCallers) addresses(nodeName string, booting bootingServiceAddressCallerLookup) gateway.SandboxSessionAddressLookup {
	return func(ctx context.Context, remoteAddr, sandboxID string) (netip.Addr, bool, error) {
		caller, err := serviceAddressCaller(ctx, c.store, nodeName, remoteAddr, booting)
		if errors.Is(err, state.ErrNotFound) || err == nil && !caller.ServiceAddressCapable() {
			return netip.Addr{}, false, nil
		}
		if err != nil {
			return netip.Addr{}, false, err
		}
		t, ok, err := c.session(ctx, agentstore.SandboxCallerDial{AppID: caller.AppID, SandboxID: sandboxID}, caller.DeploymentID)
		return t.Address, ok, err
	}
}

// newSandboxForwarder carries every private connection into a sandbox session
// from this node, from other sessions and from apps, so one limit per session
// covers both. It is nil without a node cache.
func newSandboxForwarder(deps runDeps) *sandboxtcp.Forwarder {
	if deps.nodeCache == nil {
		return nil
	}
	return &sandboxtcp.Forwarder{Nodes: deps.nodeCache.cache, MaxConns: api.SandboxPrivateConnsPerPeer, Calls: sandboxCalls(deps)}
}

// newServiceTCPSandboxes wires the service TCP proxy to sandbox sessions, nil
// without a database pool.
func newServiceTCPSandboxes(deps runDeps, store state.Store) *gateway.ServiceTCPSandboxes {
	callers, ok := newSandboxCallers(deps, store)
	if !ok || deps.sandboxForwarder == nil {
		return nil
	}
	return &gateway.ServiceTCPSandboxes{Resolve: callers.target, Forward: deps.sandboxForwarder.ServeConn}
}

func newSandboxCallers(deps runDeps, store state.Store) (sandboxCallers, bool) {
	if deps.pool == nil || store == nil {
		return sandboxCallers{}, false
	}
	return sandboxCallers{store: store, resolve: agentstore.New(deps.pool).ResolveSandboxCaller}, true
}
