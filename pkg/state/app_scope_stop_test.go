package state_test

// adr: 20261219113705 amendment 1

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMemStopAppScope(t *testing.T) { stopAppScope(t, state.NewMemStore()) }

// stopAppScope ends a standalone app's scope: in-flight rows cancelled, live
// rows superseded, production and other scopes untouched, and project apps
// and production refused.
func stopAppScope(t *testing.T, store state.Store) {
	t.Helper()
	ctx := t.Context()
	stopper, ok := store.(state.AppScopeStopper)
	if !ok {
		t.Fatal("store does not stop app scopes")
	}
	owner, err := store.CreateAccountWithPersonalOrg(ctx, state.CreateAccountWithPersonalOrgParams{Email: "stop-scope@example.com", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	acct, org := owner.Account, owner.PersonalOrg
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, OrgID: org.ID, Slug: "stop-scope-web", RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	deploy := func(scope string, live bool) state.Deployment {
		t.Helper()
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: scope, Kind: state.DeploymentKindImage})
		if err != nil {
			t.Fatal(err)
		}
		if live {
			if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
				t.Fatal(err)
			}
		}
		return d
	}
	production := deploy("production", true)
	stagingLive := deploy("staging", true)
	stagingPending := deploy("staging", false)
	qa := deploy("qa", true)
	stop := func(scope string) (state.StoppedAppScope, error) {
		return stopper.StopAppScope(ctx, state.AppScopeStop{AccountID: acct.ID, OrgID: org.ID, AppID: app.ID, Scope: scope, Principal: acct.ID})
	}

	got, err := stop("staging")
	if err != nil {
		t.Fatalf("stop staging: %v", err)
	}
	if got != (state.StoppedAppScope{Cancelled: 1, Superseded: 1}) {
		t.Fatalf("stop staging = %+v, want 1 cancelled 1 superseded", got)
	}
	for id, want := range map[string]state.DeploymentStatus{
		stagingLive.ID: state.DeploySuperseded, stagingPending.ID: state.DeployCancelled,
		production.ID: state.DeployLive, qa.ID: state.DeployLive,
	} {
		d, err := store.DeploymentByID(ctx, id)
		if err != nil || d.Status != want {
			t.Fatalf("deployment %s = %s %v, want %s", id, d.Status, err, want)
		}
	}
	if again, err := stop("staging"); err != nil || again != (state.StoppedAppScope{}) {
		t.Fatalf("second stop = %+v %v, want nothing to stop", again, err)
	}
	for _, scope := range []string{"", "default", "production"} {
		if _, err := stop(scope); !errors.Is(err, state.ErrAppScopeProduction) {
			t.Fatalf("stop %q = %v, want ErrAppScopeProduction", scope, err)
		}
	}

	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, OrgID: org.ID, Slug: "stop-scope-shop"})
	if err != nil {
		t.Fatal(err)
	}
	member, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, OrgID: org.ID, ProjectID: project.ID, Slug: "stop-scope-member", WorkloadName: "stop-scope-member", RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stopper.StopAppScope(ctx, state.AppScopeStop{AccountID: acct.ID, OrgID: org.ID, AppID: member.ID, Scope: "staging"}); !errors.Is(err, state.ErrAppScopeInProject) {
		t.Fatalf("stop a project app's scope = %v, want ErrAppScopeInProject", err)
	}
	stranger, err := store.CreateAccountWithPersonalOrg(ctx, state.CreateAccountWithPersonalOrgParams{Email: "stop-scope-stranger@example.com", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stopper.StopAppScope(ctx, state.AppScopeStop{AccountID: stranger.Account.ID, OrgID: stranger.PersonalOrg.ID, AppID: app.ID, Scope: "qa"}); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("stop another owner's app scope = %v, want ErrNotFound", err)
	}
}
