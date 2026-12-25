package main

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxcalls"
	"github.com/onebox-faas/faas/pkg/state"
)

type sandboxCallFake struct {
	app  state.App
	live []state.Deployment
}

func (f sandboxCallFake) AppByID(_ context.Context, id string) (state.App, error) {
	if id != f.app.ID {
		return state.App{}, state.ErrNotFound
	}
	return f.app, nil
}

func (f sandboxCallFake) LiveDeployments(context.Context, string) ([]state.Deployment, error) {
	return f.live, nil
}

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
		_, got, err := sandboxCallTarget(t.Context(), sandboxCallFake{tc.app, tc.live}, "app", tc.account, tc.environment, "session")
		if got.ID != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("%s: got %q, %v", tc.name, got.ID, err)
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
