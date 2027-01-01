package state_test

// adr: 20261219113705

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMemAddAppToProject(t *testing.T) { addAppToProject(t, state.NewMemStore()) }

// addAppToProject moves standalone apps into a project and checks every
// refusal the store owns (ADR-20261219113705, slice 1).
func addAppToProject(t *testing.T, store state.Store) {
	t.Helper()
	ctx := t.Context()
	adder, ok := store.(state.ProjectAppAdder)
	if !ok {
		t.Fatal("store does not move apps into projects")
	}
	owner, err := store.CreateAccountWithPersonalOrg(ctx, state.CreateAccountWithPersonalOrgParams{Email: "add-app@example.com", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	acct, org := owner.Account, owner.PersonalOrg
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, OrgID: org.ID, Slug: "add-app-shop"})
	if err != nil {
		t.Fatal(err)
	}
	standalone := func(slug string, scopes ...string) state.App {
		t.Helper()
		app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, OrgID: org.ID, Slug: slug, RAMMB: 256})
		if err != nil {
			t.Fatal(err)
		}
		for _, scope := range scopes {
			if _, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: scope, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("a", 64)}); err != nil {
				t.Fatal(err)
			}
		}
		return app
	}
	add := func(app state.App) (state.App, error) {
		return adder.AddAppToProject(ctx, state.ProjectAppAddition{AccountID: acct.ID, OrgID: org.ID, ProjectID: project.ID, AppID: app.ID})
	}

	web := standalone("add-app-web", "production")
	moved, err := add(web)
	if err != nil {
		t.Fatalf("move a production-only app: %v", err)
	}
	if moved.ID != web.ID || moved.Slug != web.Slug || moved.ProjectID != project.ID || moved.WorkloadName != web.Slug {
		t.Fatalf("moved app = id %s slug %s project %s workload %s", moved.ID, moved.Slug, moved.ProjectID, moved.WorkloadName)
	}
	if moved.Manifest.OwnerStartCommand != "" {
		t.Fatalf("owner start command = %q for an app without one", moved.Manifest.OwnerStartCommand)
	}
	pinned, start := standalone("add-app-pinned"), "python worker_http.py"
	if _, err := store.UpdateApp(ctx, pinned.ID, state.UpdateAppParams{StartCommand: &start}); err != nil {
		t.Fatal(err)
	}
	if _, err := add(pinned); err != nil {
		t.Fatalf("move an app with a start command: %v", err)
	}
	if got, err := store.AppByID(ctx, pinned.ID); err != nil || got.Manifest.OwnerStartCommand != start || !got.Manifest.AddedToProject {
		t.Fatalf("moved app manifest = %+v, %v, want owner start command %q", got.Manifest, err, start)
	}
	members, err := store.AppsForProject(ctx, acct.ID, project.ID)
	if err != nil || !slices.ContainsFunc(members, func(a state.App) bool { return a.ID == web.ID }) {
		t.Fatalf("project members after the move: %v %v", members, err)
	}
	if _, err := add(web); !errors.Is(err, state.ErrProjectAppAlreadyInProject) {
		t.Fatalf("second move = %v, want ErrProjectAppAlreadyInProject", err)
	}

	scoped := standalone("add-app-scoped", "production", "staging", "qa")
	var scopedErr *state.ProjectAppScopedError
	if _, err := add(scoped); !errors.As(err, &scopedErr) || !slices.Equal(scopedErr.Scopes, []string{"qa", "staging"}) {
		t.Fatalf("move with staging deployments = %v, want ProjectAppScopedError [qa staging]", err)
	}

	// Amendment 1: --stop-scopes ends the scopes and moves in one step.
	stopped, err := adder.AddAppToProject(ctx, state.ProjectAppAddition{AccountID: acct.ID, OrgID: org.ID, ProjectID: project.ID, AppID: scoped.ID, StopScopes: true, Principal: acct.ID})
	if err != nil || stopped.ProjectID != project.ID {
		t.Fatalf("move with stop scopes = project %q %v", stopped.ProjectID, err)
	}
	deployments, err := store.ListDeploymentsForApp(ctx, scoped.ID, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range deployments {
		if want := !state.IsProductionScope(d.Scope); want != (d.Status == state.DeployCancelled) {
			t.Fatalf("after the move, %s deployment is %s", d.Scope, d.Status)
		}
	}

	// A build-only Compose service ends "built" and never serves.
	buildOnly := standalone("add-app-build-only", "staging")
	built, err := store.ListDeploymentsForApp(ctx, buildOnly.ID, 50, 0)
	if err != nil || len(built) != 1 {
		t.Fatalf("build-only deployments = %v %v", built, err)
	}
	if err := store.UpdateDeploymentStatus(ctx, built[0].ID, state.DeployBuilt, ""); err != nil {
		t.Fatal(err)
	}
	// Other builds of the scope read it, so it holds the move back until the
	// scope is stopped, which hides it.
	if _, err := add(buildOnly); !errors.As(err, &scopedErr) || !slices.Equal(scopedErr.Scopes, []string{"staging"}) {
		t.Fatalf("move with a build-only staging deployment = %v, want ProjectAppScopedError [staging]", err)
	}
	stopper := store.(state.AppScopeStopper)
	if _, err := stopper.StopAppScope(ctx, state.AppScopeStop{AccountID: acct.ID, OrgID: org.ID, AppID: buildOnly.ID, Scope: "staging", Principal: acct.ID}); err != nil {
		t.Fatalf("stop the build-only scope: %v", err)
	}
	if hidden, err := store.(state.BuiltDeploymentStore).LatestBuiltDeploymentForScope(ctx, buildOnly.ID, "staging"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("build-only staging deployment after the stop = %s %v, want hidden (ErrNotFound)", hidden.ID, err)
	}
	if _, err := add(buildOnly); err != nil {
		t.Fatalf("move after stopping the build-only scope: %v", err)
	}

	if _, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, OrgID: org.ID, ProjectID: project.ID, Slug: "add-app-other", WorkloadName: "add-app-taken", RAMMB: 256}); err != nil {
		t.Fatal(err)
	}
	if _, err := add(standalone("add-app-taken")); !errors.Is(err, state.ErrProjectWorkloadNameTaken) {
		t.Fatalf("move onto a taken workload name = %v, want ErrProjectWorkloadNameTaken", err)
	}

	stranger, err := store.CreateAccountWithPersonalOrg(ctx, state.CreateAccountWithPersonalOrgParams{Email: "add-app-stranger@example.com", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := store.CreateApp(ctx, state.App{AccountID: stranger.Account.ID, OrgID: stranger.PersonalOrg.ID, Slug: "add-app-foreign", RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := add(foreign); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("move another owner's app = %v, want ErrNotFound", err)
	}

	// Slice 3: a batch moves every app or none, and a dry run moves nothing.
	good, refused := standalone("add-app-batch-good", "production"), standalone("add-app-batch-scoped", "production", "staging")
	batch := func(projectID string, apps ...state.App) []state.ProjectAppAddition {
		adds := make([]state.ProjectAppAddition, 0, len(apps))
		for _, app := range apps {
			adds = append(adds, state.ProjectAppAddition{AccountID: acct.ID, OrgID: org.ID, ProjectID: projectID, AppID: app.ID})
		}
		return adds
	}
	standaloneStill := func(app state.App) {
		t.Helper()
		if got, err := store.AppByID(ctx, app.ID); err != nil || got.ProjectID != "" {
			t.Fatalf("%s project = %q %v, want still standalone", app.Slug, got.ProjectID, err)
		}
	}
	var additionErr *state.ProjectAppAdditionError
	if _, err := adder.AddAppsToProject(ctx, batch(project.ID, good, refused), false); !errors.As(err, &additionErr) || additionErr.AppID != refused.ID || !errors.As(err, &scopedErr) {
		t.Fatalf("batch with a scoped app = %v, want ProjectAppAdditionError for %s", err, refused.ID)
	}
	standaloneStill(good)
	if _, err := adder.AddAppsToProject(ctx, batch(project.ID, good), true); err != nil {
		t.Fatalf("dry run: %v", err)
	}
	standaloneStill(good)
	if _, err := adder.AddAppsToProject(ctx, batch("", refused), true); !errors.As(err, &scopedErr) {
		t.Fatalf("dry run without a project = %v, want ProjectAppScopedError", err)
	}
	if moved, err := adder.AddAppsToProject(ctx, batch(project.ID, good), false); err != nil || len(moved) != 1 || moved[0].ProjectID != project.ID {
		t.Fatalf("batch move = %+v %v", moved, err)
	}
}
