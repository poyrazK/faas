package sched

// adr: 20261219113705

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// A worker added to a released project runs its own weighted deployment until
// a release includes it; a dark candidate is never a target. A project app
// that is missing from the release without being pending stays a conflict.
func TestProjectWorkerTargetsOfPendingMember(t *testing.T) {
	store := state.NewMemStore()
	ctx := t.Context()
	account, err := store.CreateAccount(ctx, "pending-worker@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "pending-worker"})
	if err != nil {
		t.Fatal(err)
	}
	newApp := func(slug, projectID string) state.App {
		t.Helper()
		app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: projectID, Slug: slug, Type: state.AppTypeApp, WorkloadClass: state.WorkloadClassWorker, RAMMB: 256, MaxConcurrency: 5,
			Manifest: state.AppManifest{ExecutionMode: api.ExecutionModeWorker, RevisionPinTTLSeconds: 3600}})
		if err != nil {
			t.Fatal(err)
		}
		return app
	}
	live := func(app state.App, digest string, dark bool) state.Deployment {
		t.Helper()
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "production", Kind: state.DeploymentKindImage, ImageDigest: digest, TrafficPercentExplicit: dark})
		if err != nil {
			t.Fatal(err)
		}
		mark := store.MarkDeploymentLive
		if dark {
			mark = store.MarkDeploymentLiveDark
		}
		if err := mark(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		return d
	}
	core := newApp("core", project.ID)
	coreMember := state.ProjectReleaseMember{AppID: core.ID, DeploymentID: live(core, "sha256:core", false).ID}
	publish := func(members ...state.ProjectReleaseMember) {
		t.Helper()
		if _, err := store.PublishProjectReleaseSet(ctx, account.ID, project.ID, "production", 1800, members); err != nil {
			t.Fatal(err)
		}
	}
	publish(coreMember)

	worker := newApp("added", "")
	own := live(worker, "sha256:own", false)
	dark := live(worker, "sha256:dark", true)
	worker, err = store.AddAppToProject(state.WithManagedProjectAdditions(ctx), state.ProjectAppAddition{AccountID: account.ID, ProjectID: project.ID, AppID: worker.ID})
	if err != nil {
		t.Fatal(err)
	}
	engine := newEngine(t, store, &fakeVMM{}, &fakeNotifier{}, "1.10.0")
	targetsOf := func(app state.App) (map[string]struct{}, error) {
		t.Helper()
		deps, err := store.LiveDeployments(ctx, app.ID)
		if err != nil {
			t.Fatal(err)
		}
		targets, _, err := engine.projectWorkerTargets(ctx, app, deps)
		return targets, err
	}
	wantTarget := func(when, id string) {
		t.Helper()
		targets, err := targetsOf(worker)
		if _, ok := targets[id]; err != nil || !ok || len(targets) != 1 {
			t.Fatalf("%s: targets = %v %v, want only %s", when, targets, err, id)
		}
	}
	wantTarget("pending", own.ID)
	publish(coreMember, state.ProjectReleaseMember{AppID: worker.ID, DeploymentID: dark.ID})
	wantTarget("released", dark.ID)

	stray := newApp("stray", project.ID)
	live(stray, "sha256:stray", false)
	if targets, err := targetsOf(stray); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("app missing from the release without a pending row = %v %v, want ErrConflict", targets, err)
	}
}
