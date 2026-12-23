package apidserver

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261223120000 §9 — the first source sets the app's kind; after a
// release, a source or an image of the other kind is refused.
func TestSettleAgentsOnlyApp(t *testing.T) {
	agents, plain := &gregalemanifest.Manifest{AgentsOnly: true}, &gregalemanifest.Manifest{}
	for _, tc := range []struct {
		name     string
		typ      state.AppType
		agents   bool // the app is agents only already
		released bool
		manifest *gregalemanifest.Manifest
		want     state.AppType
		refusal  string
	}{
		{name: "first agents source", typ: state.AppTypeApp, manifest: agents, want: state.AppTypeAgents},
		{name: "next agents source", typ: state.AppTypeApp, agents: true, released: true, manifest: agents, want: state.AppTypeAgents},
		{name: "changed before a release", typ: state.AppTypeApp, agents: true, manifest: plain, want: state.AppTypeApp},
		{name: "ordinary app", typ: state.AppTypeApp, released: true, manifest: plain, want: state.AppTypeApp},
		{name: "app with a release", typ: state.AppTypeApp, released: true, manifest: agents, refusal: "already has a release"},
		{name: "agents app with a release", typ: state.AppTypeApp, agents: true, released: true, manifest: plain, refusal: "only releases agents"},
		{name: "image on an agents app", typ: state.AppTypeApp, agents: true, released: true, refusal: "only releases agents"},
		{name: "function", typ: state.AppTypeFunction, manifest: agents, refusal: "function"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, store := t.Context(), state.NewMemStore()
			acct, err := store.CreateAccount(ctx, "agents@example.com", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "agents", Type: tc.typ, Status: state.AppActive, WorkloadClass: state.WorkloadClassHTTP})
			if err != nil {
				t.Fatal(err)
			}
			if tc.agents {
				if app, err = store.SettleAgentsOnlyApp(ctx, app.ID, true); err != nil {
					t.Fatal(err)
				}
			}
			if tc.released {
				if _, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindTarball, Status: state.DeployPending}); err != nil {
					t.Fatal(err)
				}
			}
			got, problem := settleAgentsOnlyApp(ctx, store, app, tc.manifest)
			if tc.refusal != "" {
				if problem == nil || problem.Code != CodeAppManifestInvalid || !strings.Contains(problem.Detail, tc.refusal) {
					t.Fatalf("problem = %+v, want %q", problem, tc.refusal)
				}
				return
			}
			if problem != nil || got.Type != tc.want {
				t.Fatalf("type = %s, problem = %+v; want %s", got.Type, problem, tc.want)
			}
		})
	}
}
