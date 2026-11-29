package sched_test

// adr: 20261031193635

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

// seedEnvironmentBranch publishes a live production deployment of one app and
// returns the deployment a branch of production created from it. With
// managedPostgres the parent binds a database, so the branch's data starts
// pending.
func seedEnvironmentBranch(t *testing.T, store *state.MemStore, mode string, managedPostgres bool) (state.App, state.Deployment) {
	t.Helper()
	return seedEnvironmentBranchWith(t, store, mode, managedPostgres, nil)
}

// seedEnvironmentBranchWith lets edit change the app manifest before the
// parent and branch deployments pin it.
func seedEnvironmentBranchWith(t *testing.T, store *state.MemStore, mode string, managedPostgres bool, edit func(*state.AppManifest)) (state.App, state.Deployment) {
	t.Helper()
	ctx := context.Background()
	acct, err := store.CreateAccount(ctx, "branch@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "branched"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "web", WorkloadName: "web",
		Status: state.AppActive, Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 2, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	manifest := app.Manifest
	manifest.ExecutionMode = mode
	if edit != nil {
		edit(&manifest)
	}
	if app, err = store.UpdateApp(ctx, app.ID, state.UpdateAppParams{Manifest: &manifest}); err != nil {
		t.Fatal(err)
	}
	parent, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "production", Kind: state.DeploymentKindImage, ImageDigest: "sha256:branched"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetDeploymentRootfs(ctx, parent.ID, "/branched.ext4", "layers/branched.ext4", 4096); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	if managedPostgres {
		if err := store.PutManagedPostgresSecret(ctx, state.AppSecret{AccountID: acct.ID, AppID: app.ID, Scope: "production", Key: "DATABASE_URL",
			Ciphertext: []byte("sealed"), ManagedPostgresBindingID: "binding-1", ManagedCredentialRef: "ref-1", ManagedCredentialGeneration: 1,
			ManagedPostgresAccess: "read_write"}); err != nil {
			t.Fatal(err)
		}
	}
	limits := api.MustLimitsFor(acct.Plan)
	if _, _, _, err := store.CreateProjectEnvironmentBranch(ctx, state.ProjectEnvironmentBranchCreate{
		AccountID: acct.ID, ProjectID: project.ID, ParentSlug: "production", Slug: "pr-1",
		ExpiresAt: time.Now().Add(time.Hour), EgressMode: state.EnvironmentBranchEgressLive,
		MaxDepth: api.EnvironmentBranchMaxDepth, MaxBranches: limits.EnvironmentBranches,
	}, limits); err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeploymentForEnvironmentBranch(ctx, acct.ID, project.ID, "pr-1", app.ID)
	if err != nil {
		t.Fatal(err)
	}
	return app, dep
}

// A branch deployment of a request workload goes ready without a VM; its
// first request cold boots.
func TestPrimeEnvironmentBranchRequestActivatesWithoutBoot(t *testing.T) {
	store := state.NewMemStore()
	app, dep := seedEnvironmentBranch(t, store, api.ExecutionModeRequest, false)
	vmm := &sched.FakeVMM{}
	notifier := &sched.FakeNotifier{}
	engine := sched.XNewEngine(t, store, vmm, notifier, "1.10.0")

	if err := engine.Prime(context.Background(), app.ID, dep.ID); err != nil {
		t.Fatalf("Prime(branch): %v", err)
	}
	if *vmm.ColdBoots() != 0 || *vmm.Restores() != 0 || *vmm.Snapshots() != 0 {
		t.Fatalf("branch prime executed VM work: cold=%d restore=%d snapshot=%d", *vmm.ColdBoots(), *vmm.Restores(), *vmm.Snapshots())
	}
	if instances, err := store.ListInstancesForApp(context.Background(), app.ID); err != nil || len(instances) != 0 {
		t.Fatalf("branch prime instances = %d, %v; want none", len(instances), err)
	}
	payload, ok := notifier.LastPayload(db.NotifyDeploymentReady)
	if !ok {
		t.Fatal("no deployment_ready")
	}
	var ready struct {
		DeploymentID     string `json:"deployment_id"`
		ExecutionMode    string `json:"execution_mode"`
		InstanceID       string `json:"instance_id"`
		NoSnapshotReason string `json:"no_snapshot_reason"`
	}
	if err := json.Unmarshal([]byte(payload), &ready); err != nil {
		t.Fatal(err)
	}
	if ready.DeploymentID != dep.ID || ready.ExecutionMode != api.ExecutionModeRequest || ready.InstanceID != "" ||
		ready.NoSnapshotReason != state.EnvironmentBranchActivationReason {
		t.Fatalf("branch readiness = %s", payload)
	}
}

// While the branch copies its parent's databases, the workload stays dark:
// it would boot without its binding URLs.
func TestPrimeEnvironmentBranchWaitsForData(t *testing.T) {
	store := state.NewMemStore()
	app, dep := seedEnvironmentBranch(t, store, api.ExecutionModeRequest, true)
	vmm := &sched.FakeVMM{}
	notifier := &sched.FakeNotifier{}
	engine := sched.XNewEngine(t, store, vmm, notifier, "1.10.0")

	if err := engine.Prime(context.Background(), app.ID, dep.ID); err != nil {
		t.Fatalf("Prime(branch with pending data): %v", err)
	}
	if *vmm.ColdBoots() != 0 || notifier.Count(db.NotifyDeploymentReady) != 0 {
		t.Fatalf("pending data activated the branch: cold=%d ready=%d", *vmm.ColdBoots(), notifier.Count(db.NotifyDeploymentReady))
	}
}

// A pull request's build into a branch whose data is pending stays dark like
// the branch's own deployments (prod 2026-11-28: a PR build went live with no
// DATABASE_URL while its empty database was still being set up). Workers wait
// too.
func TestPrimeBuildIntoPendingBranchWaitsForData(t *testing.T) {
	for _, mode := range []string{api.ExecutionModeRequest, api.ExecutionModeWorker} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			store := state.NewMemStore()
			app, _ := seedEnvironmentBranch(t, store, mode, true)
			build, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "pr-1", Kind: state.DeploymentKindPreview, ImageDigest: "sha256:pr"})
			if err != nil {
				t.Fatal(err)
			}
			if err := store.SetDeploymentRootfs(ctx, build.ID, "/pr.ext4", "layers/pr.ext4", 4096); err != nil {
				t.Fatal(err)
			}
			if err := store.UpdateDeploymentStatus(ctx, build.ID, state.DeploySnapshotting, ""); err != nil {
				t.Fatal(err)
			}
			vmm := &sched.FakeVMM{}
			notifier := &sched.FakeNotifier{}
			engine := sched.XNewEngine(t, store, vmm, notifier, "1.10.0")

			if err := engine.Prime(ctx, app.ID, build.ID); err != nil {
				t.Fatalf("Prime(build into pending branch): %v", err)
			}
			if *vmm.ColdBoots() != 0 || notifier.Count(db.NotifyDeploymentReady) != 0 {
				t.Fatalf("pending data activated the PR build: cold=%d ready=%d", *vmm.ColdBoots(), notifier.Count(db.NotifyDeploymentReady))
			}
		})
	}
}

// A worker runs continuously, so its branch deployment keeps the normal
// prime: one cold boot that stays running.
func TestPrimeEnvironmentBranchWorkerStillBoots(t *testing.T) {
	store := state.NewMemStore()
	app, dep := seedEnvironmentBranch(t, store, api.ExecutionModeWorker, false)
	vmm := &sched.FakeVMM{}
	notifier := &sched.FakeNotifier{}
	engine := sched.XNewEngine(t, store, vmm, notifier, "1.10.0")

	if err := engine.Prime(context.Background(), app.ID, dep.ID); err != nil {
		t.Fatalf("Prime(branch worker): %v", err)
	}
	if *vmm.ColdBoots() != 1 {
		t.Fatalf("branch worker cold boots = %d; want 1", *vmm.ColdBoots())
	}
}

// A branch deployment that goes live boots one instance at once, so the
// branch's first request is not a cold boot (ADR-20261031193635 amendment
// 2026-11-29). A repeated notification does not boot a second one.
func TestWarmEnvironmentBranchDeploymentBootsOnce(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	app, dep := seedEnvironmentBranch(t, store, api.ExecutionModeRequest, false)
	if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	vmm := &sched.FakeVMM{}
	engine := sched.XNewEngine(t, store, vmm, &sched.FakeNotifier{}, "1.10.0")

	engine.WarmEnvironmentBranchDeployment(ctx, dep.ID)
	engine.WarmEnvironmentBranchDeployment(ctx, dep.ID)
	if *vmm.ColdBoots() != 1 {
		t.Fatalf("warm start cold boots = %d; want 1", *vmm.ColdBoots())
	}
	instances, err := store.ListInstancesForApp(ctx, app.ID)
	if err != nil || len(instances) != 1 || instances[0].DeploymentID != dep.ID || instances[0].State != string(state.StateRunning) {
		t.Fatalf("warm start instances = %+v, %v; want one running instance of the branch deployment", instances, err)
	}
}

// Only a live deployment a branch made, of a request or service workload,
// is warm-started: not production, not one still dark, not a worker (its
// prime already boots it).
func TestWarmEnvironmentBranchDeploymentSkips(t *testing.T) {
	for name, seed := range map[string]func(*testing.T, *state.MemStore) string{
		"production": func(t *testing.T, store *state.MemStore) string {
			app, _ := seedEnvironmentBranch(t, store, api.ExecutionModeRequest, false)
			live, err := store.LiveDeploymentForScope(context.Background(), app.ID, "production")
			if err != nil {
				t.Fatal(err)
			}
			return live.ID
		},
		"not live": func(t *testing.T, store *state.MemStore) string {
			_, dep := seedEnvironmentBranch(t, store, api.ExecutionModeRequest, false)
			return dep.ID
		},
		"worker": func(t *testing.T, store *state.MemStore) string {
			_, dep := seedEnvironmentBranch(t, store, api.ExecutionModeWorker, false)
			if err := store.MarkDeploymentLive(context.Background(), dep.ID); err != nil {
				t.Fatal(err)
			}
			return dep.ID
		},
	} {
		t.Run(name, func(t *testing.T) {
			store := state.NewMemStore()
			id := seed(t, store)
			vmm := &sched.FakeVMM{}
			engine := sched.XNewEngine(t, store, vmm, &sched.FakeNotifier{}, "1.10.0")
			engine.WarmEnvironmentBranchDeployment(context.Background(), id)
			if *vmm.ColdBoots() != 0 || *vmm.Restores() != 0 {
				t.Fatalf("warm start of %s booted: cold=%d restore=%d", name, *vmm.ColdBoots(), *vmm.Restores())
			}
		})
	}
}
