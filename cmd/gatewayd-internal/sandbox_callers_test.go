package main

import (
	"context"
	"errors"
	"net/netip"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// sandboxAccessFake is one app, its deployments and its organization's members.
type sandboxAccessFake struct {
	appaccess.Store
	app         state.App
	deployments []state.Deployment
	roles       map[string]state.OrgRole
}

func (f sandboxAccessFake) AppByID(_ context.Context, id string) (state.App, error) {
	if id != f.app.ID {
		return state.App{}, state.ErrNotFound
	}
	return f.app, nil
}

func (f sandboxAccessFake) AccountByID(_ context.Context, id string) (state.Account, error) {
	return state.Account{ID: id, Plan: api.PlanPro}, nil
}

func (f sandboxAccessFake) DeploymentByID(_ context.Context, id string) (state.Deployment, error) {
	for _, d := range f.deployments {
		if d.ID == id {
			return d, nil
		}
	}
	return state.Deployment{}, state.ErrNotFound
}

func (f sandboxAccessFake) LiveDeployments(context.Context, string) ([]state.Deployment, error) {
	return f.deployments, nil
}

func (f sandboxAccessFake) OrgByID(_ context.Context, id string) (state.Org, error) {
	return state.Org{ID: id, Status: state.OrgStatusActive}, nil
}

func (f sandboxAccessFake) OrgMemberByAccount(_ context.Context, org, account string) (state.OrgMembership, error) {
	role, ok := f.roles[account]
	if !ok {
		return state.OrgMembership{}, state.ErrNotFound
	}
	return state.OrgMembership{OrgID: org, AccountID: account, Role: role}, nil
}

func (f sandboxAccessFake) OrgAccessSnapshot(_ context.Context, _, account string) (state.OrgAccessSnapshot, error) {
	return state.OrgAccessSnapshot{Role: f.roles[account]}, nil
}

func (f sandboxAccessFake) ServiceAddressCallerByHostIP(context.Context, string, string) (state.ServiceAddressCaller, error) {
	return state.ServiceAddressCaller{}, state.ErrNotFound
}

// adr: 20261225075804 §1, §3 — an app connects to a session only from an
// environment it opened, while the session's owner may still read the app.
func TestSandboxCallerTarget(t *testing.T) {
	address := netip.MustParseAddr("198.19.128.1")
	app := state.App{ID: "app", AccountID: "acct", Status: state.AppActive, Manifest: state.AppManifest{SandboxTargetEnvironments: []string{state.DefaultEnvScope, "staging"}}}
	company := app
	company.OrgID, company.AccountID = "org", "founder"
	session := agentstore.SandboxCallerTarget{SandboxID: "sbx", AccountID: "acct", Address: address, State: agentstore.SandboxReady, NodeID: "node", Instance: "vm"}
	paused := session
	paused.State, paused.NodeID, paused.Instance = "paused", "", ""
	lapsed := session
	lapsed.NodeID, lapsed.Instance = "", ""
	with := func(a state.App, change func(*state.App)) state.App { change(&a); return a }
	deployments := []state.Deployment{{ID: "prod", AppID: "app", Scope: "production"}, {ID: "stage", AppID: "app", Scope: "staging"},
		{ID: "qa", AppID: "app", Scope: "qa"}, {ID: "foreign", AppID: "other"}}
	for _, tc := range []struct {
		name, deployment, environment string
		app                           state.App
		target                        agentstore.SandboxCallerTarget
		role                          state.OrgRole
		ok, failed                    bool
		err                           error
	}{
		{name: "production", deployment: "prod", environment: state.DefaultEnvScope, app: app, target: session, ok: true},
		{name: "no deployment is production", environment: state.DefaultEnvScope, app: app, target: session, ok: true},
		{name: "staging", deployment: "stage", environment: "staging", app: app, target: session, ok: true},
		{name: "environment not opened", deployment: "qa", app: app, target: session},
		{name: "another app's deployment", deployment: "foreign", app: app, target: session, failed: true},
		{name: "app opened nothing", deployment: "prod", app: with(app, func(a *state.App) { a.Manifest = state.AppManifest{} }), target: session},
		{name: "deleted app", deployment: "prod", app: with(app, func(a *state.App) { a.Status = state.AppDeleted }), target: session},
		{name: "paused", deployment: "prod", environment: state.DefaultEnvScope, app: app, target: paused, failed: true, err: gateway.ErrServiceTCPTargetUnavailable},
		{name: "lapsed lease", deployment: "prod", environment: state.DefaultEnvScope, app: app, target: lapsed, failed: true, err: gateway.ErrServiceTCPTargetUnavailable},
		{name: "moved to another account", deployment: "prod", environment: state.DefaultEnvScope, app: with(app, func(a *state.App) { a.AccountID = "other" }), target: session},
		{name: "member", deployment: "prod", environment: state.DefaultEnvScope, app: company, target: session, role: state.OrgRoleViewer, ok: true},
		{name: "member who cannot read apps", deployment: "prod", environment: state.DefaultEnvScope, app: company, target: session, role: state.OrgRoleBilling},
		{name: "former member", deployment: "prod", environment: state.DefaultEnvScope, app: company, target: session},
	} {
		roles := map[string]state.OrgRole{}
		if tc.role != "" {
			roles["acct"] = tc.role
		}
		asked := ""
		c := sandboxCallers{store: sandboxAccessFake{app: tc.app, deployments: deployments, roles: roles},
			resolve: func(_ context.Context, d agentstore.SandboxCallerDial) (agentstore.SandboxCallerTarget, error) {
				asked = d.Environment
				if d.AppID != "app" || d.Address != address {
					return agentstore.SandboxCallerTarget{}, agentstore.ErrNotFound
				}
				return tc.target, nil
			}}
		got, ok, err := c.target(t.Context(), "app", tc.deployment, address)
		if ok != tc.ok || (err != nil) != tc.failed || tc.err != nil && !errors.Is(err, tc.err) || asked != tc.environment {
			t.Errorf("%s: %+v %v %v, asked for %q", tc.name, got, ok, err, asked)
		}
		if ok && got != (gateway.SandboxSessionTarget{SandboxID: "sbx", AccountID: "acct", NodeID: "node", InstanceID: "vm",
			CallerAccountID: tc.app.AccountID, CallerPlan: api.PlanPro}) {
			t.Errorf("%s: %+v", tc.name, got)
		}
	}
}

// adr: 20261225075804 §4 — connections into a session from apps and from
// other sessions on a node share one limit.
func TestSandboxForwarderIsShared(t *testing.T) {
	if newSandboxForwarder(runDeps{}) != nil {
		t.Fatal("a forwarder without a node cache")
	}
	f := newSandboxForwarder(runDeps{nodeCache: &nodeCache{}})
	if f == nil || f.MaxConns != api.SandboxPrivateConnsPerPeer {
		t.Fatalf("forwarder = %+v", f)
	}
	if newServiceTCPSandboxes(runDeps{pool: new(pgxpool.Pool), nodeCache: &nodeCache{}}, struct{ state.Store }{}) != nil {
		t.Fatal("apps got a forwarder of their own")
	}
}
