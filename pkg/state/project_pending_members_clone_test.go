package state_test

// adr: 20261219113705 — amendment 4, copying and placing pending members.

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMemProjectPendingMembersAreCopied(t *testing.T) {
	projectPendingMembersAreCopied(t, state.NewMemStore())
}

// pendingCloneFixture is a released project (api) with three pending apps:
// web on the production scope, legacy on the default scope, and a worker.
// Every live deployment has its own variable and artifact, and web and the
// worker also have a dark candidate no reader may pick.
type pendingCloneFixture struct {
	account state.Account
	project state.Project
	release state.ProjectReleaseSet
	apps    map[string]state.App
	serving map[string]state.Deployment
	dark    map[string]state.Deployment
}

func newPendingCloneFixture(t *testing.T, s contractTestStore) pendingCloneFixture {
	t.Helper()
	ctx := t.Context()
	account, err := s.CreateAccount(ctx, "pending-clone@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := s.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "pending-clone"})
	if err != nil {
		t.Fatal(err)
	}
	f := pendingCloneFixture{account: account, project: project, apps: map[string]state.App{}, serving: map[string]state.Deployment{}, dark: map[string]state.Deployment{}}
	live := func(app state.App, scope, name string, dark bool) state.Deployment {
		t.Helper()
		d, err := s.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: scope, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + name, TrafficPercentExplicit: dark})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetDeploymentRootfs(ctx, d.ID, "/"+name+".ext4", "layers/"+name+".ext4", 4096); err != nil {
			t.Fatal(err)
		}
		mark := s.MarkDeploymentLive
		if dark {
			mark = s.MarkDeploymentLiveDark
		}
		if err := mark(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		return d
	}
	for _, spec := range []struct {
		name, scope      string
		pending, twoLive bool
	}{{"api", "production", false, false}, {"web", "production", true, true}, {"legacy", "default", true, false}, {"worker", "production", true, true}} {
		app := state.App{AccountID: account.ID, OrgID: project.OrgID, Slug: "pc-" + spec.name, Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1, Manifest: state.AppManifest{RevisionPinTTLSeconds: 1800}}
		if !spec.pending {
			app.ProjectID, app.WorkloadName = project.ID, app.Slug
		}
		if spec.name == "worker" {
			app.WorkloadClass, app.Manifest.ExecutionMode = state.WorkloadClassWorker, api.ExecutionModeWorker
		}
		if app, err = s.CreateApp(ctx, app); err != nil {
			t.Fatal(err)
		}
		f.serving[spec.name] = live(app, spec.scope, spec.name, false)
		if spec.twoLive {
			f.dark[spec.name] = live(app, spec.scope, spec.name+"-dark", true)
		}
		if err := s.UpsertAppEnvInScope(ctx, account.ID, app.ID, spec.scope, "NAME", spec.name); err != nil {
			t.Fatal(err)
		}
		f.apps[spec.name] = app
	}
	f.release, err = s.PublishProjectReleaseSet(ctx, account.ID, project.ID, "production", 1800, []state.ProjectReleaseMember{{AppID: f.apps["api"].ID, DeploymentID: f.serving["api"].ID}})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"web", "legacy", "worker"} {
		moved, err := s.(state.ProjectAppAdder).AddAppToProject(state.WithManagedProjectAdditions(ctx), state.ProjectAppAddition{AccountID: account.ID, OrgID: project.OrgID, ProjectID: project.ID, AppID: f.apps[name].ID})
		if err != nil {
			t.Fatalf("add %s: %v", name, err)
		}
		f.apps[name] = moved
	}
	return f
}

// projectPendingMembersAreCopied starts a worker of a pending app, then copies
// the project into a branch and a full clone: both take the pending apps from
// the deployments and settings scopes they serve.
func projectPendingMembersAreCopied(t *testing.T, s contractTestStore) {
	t.Helper()
	ctx := t.Context()
	f := newPendingCloneFixture(t, s)
	a, p := f.account, f.project

	node, err := s.ComputeNodeByName(ctx, state.DefaultLocalNodeName)
	if err != nil {
		t.Fatal(err)
	}
	startWorker := func(deploymentID string) error {
		_, err := s.CreateInstanceWithMode(ctx, f.apps["worker"].ID, deploymentID, string(state.StateColdBooting), 256, node.ID, uuid.NewString(), string(state.InstanceModeWorker))
		return err
	}
	if err := startWorker(f.dark["worker"].ID); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("start a zero-traffic revision of a pending worker = %v, want ErrConflict", err)
	}
	if err := startWorker(f.serving["worker"].ID); err != nil {
		t.Fatalf("start the serving revision of a pending worker: %v", err)
	}

	limits := api.MustLimitsFor(a.Plan)
	if _, _, _, err := s.CreateProjectEnvironmentBranch(ctx, state.ProjectEnvironmentBranchCreate{
		AccountID: a.ID, ProjectID: p.ID, ParentSlug: "production", Slug: "pr-1", ExpiresAt: time.Now().Add(time.Hour),
		EgressMode: state.EnvironmentBranchEgressLive, MaxDepth: api.EnvironmentBranchMaxDepth, MaxBranches: limits.EnvironmentBranches,
	}, limits); err != nil {
		t.Fatalf("branch a project with pending apps: %v", err)
	}
	for name, app := range f.apps {
		d, err := s.CreateDeploymentForEnvironmentBranch(ctx, a.ID, p.ID, "pr-1", app.ID)
		if err != nil || d.ImageDigest != "sha256:"+name {
			t.Fatalf("branch deployment of %s = %q %v", name, d.ImageDigest, err)
		}
		pendingCopiedVariable(t, s, a.ID, app.ID, "pr-1", name)
	}

	values, err := s.CaptureProjectEnvironmentCloneValues(ctx, a.ID, p.ID, "production")
	if err != nil {
		t.Fatalf("capture values: %v", err)
	}
	for name, app := range f.apps {
		if values.ValueScopes[app.ID] != f.serving[name].Scope {
			t.Fatalf("%s value scope = %q, want %q", name, values.ValueScopes[app.ID], f.serving[name].Scope)
		}
	}
	pendingMembersCloned(t, s, f, values)
}

func pendingMembersCloned(t *testing.T, s contractTestStore, f pendingCloneFixture, values state.ProjectEnvironmentCloneValuesSnapshot) {
	t.Helper()
	ctx := t.Context()
	a, p := f.account, f.project
	op, err := s.CreateProjectEnvironmentCloneOperation(ctx, state.ProjectEnvironmentCloneOperation{AccountID: a.ID, ProjectID: p.ID, SourceEnvironment: "production",
		TargetEnvironment: "stage", IdempotencyKey: "pending", SourceRevisionHash: strings.Repeat("a", 64), SourceReleaseSetID: f.release.ID})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := s.ClaimNextProjectEnvironmentClone(ctx, uuid.NewString(), 10*time.Minute)
	if err != nil || lease.Operation.ID != op.ID {
		t.Fatalf("claim clone: %v", err)
	}
	advance := func(to string, resources []state.ProjectEnvironmentCloneResource) {
		t.Helper()
		if op, err = s.AdvanceProjectEnvironmentCloneOperation(ctx, a.ID, p.ID, op.ID, op.Status, to, op.Revision, resources, ""); err != nil {
			t.Fatalf("advance clone to %s: %v", to, err)
		}
	}
	op = lease.Operation
	advance(state.CloneOperationCapturing, nil)
	views, err := s.CaptureProjectEnvironmentCloneWorkloads(ctx, a.ID, p.ID, op.ID, op.Revision)
	if err != nil || len(views) != len(f.apps) {
		t.Fatalf("capture workloads = %d %v, want %d", len(views), err, len(f.apps))
	}
	names := map[string]string{}
	for name, app := range f.apps {
		names[app.ID] = name
	}
	resources := []state.ProjectEnvironmentCloneResource{{Kind: "source_revision", Name: "production", SourceVersion: op.SourceRevisionHash, Status: "ready"}}
	for _, view := range views {
		if want := f.serving[names[view.AppID]].ID; view.SourceDeploymentID != want {
			t.Fatalf("%s captured deployment %s, want the serving %s", names[view.AppID], view.SourceDeploymentID, want)
		}
		resources = append(resources, state.ProjectEnvironmentCloneResource{Kind: "workload", Name: view.WorkloadSlug, SourceID: view.SourceDeploymentID, SourceVersion: view.SourceHash, Status: "captured"})
		for _, kind := range []string{"variables", "secrets"} {
			resources = append(resources, state.ProjectEnvironmentCloneResource{Kind: kind, Name: view.WorkloadSlug, SourceID: view.AppID, TargetID: view.AppID, SourceVersion: view.SourceValuesHash, Status: "ready"})
		}
	}
	resources = append(resources, state.ProjectEnvironmentCloneResource{Kind: "project_config", Name: "production", SourceVersion: views[0].SourceProjectConfigHash, Status: "ready"})
	advance(state.CloneOperationCopying, resources)
	if _, _, err := s.CloneProjectEnvironment(ctx, state.ProjectEnvironmentClone{AccountID: a.ID, ProjectID: p.ID, SourceSlug: "production", TargetSlug: "stage", CloneOperationID: op.ID,
		CloneOperationRevision: op.Revision, ExpectedSourceValueScopes: values.ValueScopes, ExpectedSourceValuesHash: values.Hash}, api.MustLimitsFor(a.Plan)); err != nil {
		t.Fatalf("copy the environment: %v", err)
	}
	for name, app := range f.apps {
		pendingCopiedVariable(t, s, a.ID, app.ID, "stage", name)
		spec, err := s.ProjectEnvironmentWorkloadSpec(ctx, a.ID, p.ID, "stage", app.ID)
		if err != nil {
			t.Fatal(err)
		}
		target, err := s.CreateDeploymentForEnvironmentClone(ctx, a.ID, p.ID, op.ID, op.Revision, app.ID, spec.Hash)
		if err != nil || target.ImageDigest != "sha256:"+name {
			t.Fatalf("clone deployment of %s = %q %v", name, target.ImageDigest, err)
		}
		if err := s.MarkDeploymentLiveDark(ctx, target.ID); err != nil {
			t.Fatal(err)
		}
		for i := range resources {
			if resources[i].Kind == "workload" && resources[i].SourceID == f.serving[name].ID {
				resources[i].TargetID, resources[i].Status = target.ID, "ready"
			}
		}
	}
	advance(state.CloneOperationPublishing, resources)
	stage, err := s.PublishProjectEnvironmentCloneReleaseSet(ctx, a.ID, p.ID, op.ID, op.Revision, 1800)
	if err != nil || len(stage.Members) != len(f.apps) {
		t.Fatalf("publish the clone = %d members %v, want %d", len(stage.Members), err, len(f.apps))
	}
	// The copy leaves production as it was: the apps are still pending.
	pending, err := s.(state.ProjectPendingMemberReader).ProjectPendingMembers(ctx, p.ID)
	if err != nil || len(pending) != 3 {
		t.Fatalf("pending members after the clone = %v %v, want 3", pending, err)
	}
}

func pendingCopiedVariable(t *testing.T, s contractTestStore, accountID, appID, scope, want string) {
	t.Helper()
	got, err := s.ListAppEnvInScope(t.Context(), accountID, appID, scope)
	if err != nil || len(got) != 1 || got[0].Value != want {
		t.Fatalf("%s variables of %s = %d %v, want its serving scope's copy", scope, want, len(got), err)
	}
}
