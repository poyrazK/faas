package main

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxcalls"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261223130000 §3 — a sandbox's call reaches only an environment the
// app lists, and there the deployments that take traffic.
func TestSandboxCallTarget(t *testing.T) {
	app := state.App{ID: "app", AccountID: "acct", Status: state.AppActive, Manifest: state.AppManifest{SandboxCallerEnvironments: []string{state.DefaultEnvScope, "staging"}}}
	live := []state.Deployment{
		{ID: "prod", AppID: "app", Scope: state.DefaultEnvScope, TrafficPercent: 100},
		{ID: "dark", AppID: "app", Scope: state.DefaultEnvScope},
		{ID: "stage", AppID: "app", Scope: "staging", TrafficPercent: 100},
		{ID: "qa", AppID: "app", Scope: "qa", TrafficPercent: 100},
	}
	with := func(change func(*state.App)) state.App { a := app; change(&a); return a }
	for _, tc := range []struct {
		name, account, environment string
		app                        state.App
		live                       []state.Deployment
		want                       string
		err                        error
	}{
		{"production", "acct", state.DefaultEnvScope, app, live, "prod", nil},
		{"staging", "acct", "staging", app, live, "stage", nil},
		{"environment not listed", "acct", "qa", app, live, "", sandboxcalls.ErrAppRefuses},
		{"nothing deployed there", "acct", "staging", app, live[:2], "", sandboxcalls.ErrAppUnavailable},
		{"only a dark deployment", "acct", state.DefaultEnvScope, app, live[1:2], "", sandboxcalls.ErrAppUnavailable},
		{"another account", "other", state.DefaultEnvScope, app, live, "", sandboxcalls.ErrAppUnavailable},
		{"deleted", "acct", state.DefaultEnvScope, with(func(a *state.App) { a.Status = state.AppDeleted }), live, "", sandboxcalls.ErrAppUnavailable},
		{"route of another app", "acct", state.DefaultEnvScope, with(func(a *state.App) { a.RouteOfAppID = "x" }), live, "", sandboxcalls.ErrAppUnavailable},
	} {
		_, got, err := sandboxCallTarget(t.Context(), sandboxAccessFake{app: tc.app, deployments: tc.live},
			sandboxcalls.AppQuery{AppID: "app", SandboxID: "session", AccountID: tc.account, Environment: tc.environment})
		if got.ID != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("%s: got %q, %v", tc.name, got.ID, err)
		}
	}
}

// adr: 20261230130000 §1 — an agent's run needs the app's own setting for
// agents; the one for sandbox sessions does not let it in, nor the reverse.
func TestSandboxCallTargetForAgentRuns(t *testing.T) {
	live := []state.Deployment{{ID: "prod", AppID: "app", Scope: state.DefaultEnvScope, TrafficPercent: 100}}
	app := func(m state.AppManifest) state.App {
		return state.App{ID: "app", AccountID: "acct", Status: state.AppActive, Manifest: m}
	}
	agents := app(state.AppManifest{AgentCallerEnvironments: []string{state.DefaultEnvScope}})
	sessions := app(state.AppManifest{SandboxCallerEnvironments: []string{state.DefaultEnvScope}, TenantSandboxCallerEnvironments: []string{state.DefaultEnvScope}})
	for _, tc := range []struct {
		name string
		app  state.App
		q    sandboxcalls.AppQuery
		err  error
	}{
		{"run", agents, sandboxcalls.AppQuery{AgentRunID: "run"}, nil},
		{"run, app takes sessions only", sessions, sandboxcalls.AppQuery{AgentRunID: "run"}, sandboxcalls.ErrAppRefuses},
		{"session, app takes agents only", agents, sandboxcalls.AppQuery{SandboxID: "session"}, sandboxcalls.ErrAppRefuses},
	} {
		tc.q.AppID, tc.q.AccountID, tc.q.Environment = "app", "acct", state.DefaultEnvScope
		_, got, err := sandboxCallTarget(t.Context(), sandboxAccessFake{app: tc.app, deployments: live}, tc.q)
		if !errors.Is(err, tc.err) || (got.ID == "prod") != (tc.err == nil) {
			t.Errorf("%s: %q, %v", tc.name, got.ID, err)
		}
	}
}

// adr: 20261223130000 §3 — a call follows the environment's own protocol and
// WebSocket setting, both on and off, not the app row's.
func TestSandboxCallServiceTargetUsesTheEnvironmentsSettings(t *testing.T) {
	for _, on := range []bool{true, false} {
		app := state.App{ID: "app", AccountID: "acct", AppProtocol: "http1", WebSocketEnabled: !on}
		got := sandboxCallServiceTarget(app, gateway.App{AppProtocol: "grpc", WebSocketEnabled: on}, "staging")
		if got.AppID != "app" || got.Scope != "staging" || got.AppProtocol != "grpc" || got.WebSocketEnabled != on {
			t.Errorf("WebSockets on in staging = %v: got %+v", on, got)
		}
	}
}

// adr: 20261225075804 §2, §3 — a tenant's session needs the app's tenant
// setting, and an organization's app its owner's current role.
func TestSandboxCallTargetForTenantsAndOrganizations(t *testing.T) {
	own := state.App{ID: "app", AccountID: "acct", Status: state.AppActive, Manifest: state.AppManifest{SandboxCallerEnvironments: []string{state.DefaultEnvScope}}}
	tenants := own
	tenants.Manifest = state.AppManifest{TenantSandboxCallerEnvironments: []string{state.DefaultEnvScope}}
	company := own
	company.OrgID, company.AccountID = "org", "founder"
	live := []state.Deployment{{ID: "prod", AppID: "app", Scope: state.DefaultEnvScope, TrafficPercent: 100}}
	for _, tc := range []struct {
		name, tenant string
		app          state.App
		role         state.OrgRole
		err          error
	}{
		{"tenant without the setting", "tenant", own, "", sandboxcalls.ErrAppRefuses},
		{"tenant", "tenant", tenants, "", nil},
		{"own session without the setting", "", tenants, "", sandboxcalls.ErrAppRefuses},
		{"member", "", company, state.OrgRoleDeveloper, nil},
		{"billing member", "", company, state.OrgRoleBilling, sandboxcalls.ErrAppUnavailable},
		{"former member", "", company, "", sandboxcalls.ErrAppUnavailable},
		{"tenant and an organization's app", "tenant", company, state.OrgRoleOwner, sandboxcalls.ErrAppUnavailable},
	} {
		roles := map[string]state.OrgRole{}
		if tc.role != "" {
			roles["acct"] = tc.role
		}
		_, got, err := sandboxCallTarget(t.Context(), sandboxAccessFake{app: tc.app, deployments: live, roles: roles},
			sandboxcalls.AppQuery{AppID: "app", SandboxID: "session", AccountID: "acct", TenantID: tc.tenant, Environment: state.DefaultEnvScope})
		if !errors.Is(err, tc.err) || (got.ID == "prod") != (tc.err == nil) {
			t.Errorf("%s: %q, %v", tc.name, got.ID, err)
		}
	}
}
