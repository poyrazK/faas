package state_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261204195146 — with the opt-in, a developer environment's build is
// claimable only by its app's owner node during the affinity grace, even when
// another node built the app last; after the grace any node claims it. An
// environment branch's deployment, and every build without the opt-in, keeps
// the cache affinity.
func exerciseDeveloperBuildOwnerAffinity(t *testing.T, store contractTestStore, age func(buildID string)) {
	t.Helper()
	plain := context.Background()
	ctx := state.WithDeveloperBuildOwnerAffinity(plain, true)
	tag := uuid.NewString()[:8]
	node := func(name string) state.ComputeNode {
		t.Helper()
		n, err := store.CreateComputeNode(ctx, state.ComputeNode{
			Name: name, TargetURL: "tcp://127.0.0.1:50051",
			VPCPUs: 1, MemMB: 1024, MaxConcurrency: 10, AdmissionCeilingMB: 512, VCPUBudget: 1, Active: true,
		})
		if err != nil {
			t.Fatalf("CreateComputeNode(%s): %v", name, err)
		}
		return n
	}
	owner, other := node("owner-"+tag), node("other-"+tag)
	acct, err := store.CreateAccount(ctx, "dev-affinity-"+tag+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{
		AccountID: acct.ID, Slug: "dev-affinity-" + tag, Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 2,
		NodeID: owner.ID, PreviewOfSlug: "parent-" + tag,
	})
	if err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	build := func(reason string) state.Build {
		t.Helper()
		dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindTarball, Status: state.DeployPending, Reason: reason})
		if err != nil {
			t.Fatalf("CreateDeployment: %v", err)
		}
		b, err := store.CreateBuild(ctx, dep.ID, state.DeploymentKindTarball, 1, "")
		if err != nil {
			t.Fatalf("CreateBuild: %v", err)
		}
		return b
	}
	// The other node built the app last: the cache affinity would pick it.
	prior := build("")
	claim, err := store.ClaimQueuedBuild(ctx, prior.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateBuildStatus(ctx, prior.ID, state.BuildSucceeded, "", false, true); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateBuildProvenance(ctx, state.BuildProvenance{
		BuildID: prior.ID, BuilderNodeID: other.Name, StartedAt: claim.StartedAt, FinishedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	// Without the opt-in the last builder keeps the build.
	cached := build("")
	if _, err := store.ClaimQueuedBuildWithNodeAffinity(plain, cached.ID, owner.Name, time.Hour); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("owner's claim without the opt-in = %v, want ErrNotFound (cache affinity)", err)
	}
	if _, err := store.ClaimQueuedBuildWithNodeAffinity(plain, cached.ID, other.Name, time.Hour); err != nil {
		t.Fatalf("last builder's claim without the opt-in: %v", err)
	}

	fresh := build("")
	if _, err := store.ClaimQueuedBuildWithNodeAffinity(ctx, fresh.ID, other.Name, time.Hour); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("other node's claim = %v, want ErrNotFound", err)
	}
	if _, err := store.ClaimNextQueuedBuildWithNodeAffinity(ctx, other.Name, time.Hour, 0); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("other node's polling claim = %v, want ErrNotFound", err)
	}
	if got, err := store.ClaimNextQueuedBuildWithNodeAffinity(ctx, owner.Name, time.Hour, 0); err != nil || got.ID != fresh.ID {
		t.Fatalf("owner's polling claim = %+v, %v; want %s", got, err, fresh.ID)
	}

	late := build("")
	age(late.ID)
	if _, err := store.ClaimQueuedBuildWithNodeAffinity(ctx, late.ID, other.Name, 5*time.Second); err != nil {
		t.Fatalf("claim after the grace: %v", err)
	}

	branch := build(state.EnvironmentBranchDeploymentReason)
	if _, err := store.ClaimQueuedBuildWithNodeAffinity(ctx, branch.ID, owner.Name, time.Hour); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("owner's claim of a branch build = %v, want ErrNotFound (cache affinity)", err)
	}
	if _, err := store.ClaimQueuedBuildWithNodeAffinity(ctx, branch.ID, other.Name, time.Hour); err != nil {
		t.Fatalf("last builder's claim of a branch build: %v", err)
	}
}

func TestMemStoreDeveloperBuildOwnerAffinity(t *testing.T) {
	store := state.NewMemStore()
	exerciseDeveloperBuildOwnerAffinity(t, store, func(id string) {
		store.SetBuildEnqueuedAtForTest(id, time.Now().Add(-time.Minute))
	})
}

func TestPgStoreDeveloperBuildOwnerAffinity(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(context.Background(), pool); err != nil {
		t.Fatalf("db.MigrateUp: %v", err)
	}
	exerciseDeveloperBuildOwnerAffinity(t, state.NewPgStore(pool), ageBuild(t, pool))
}

func ageBuild(t *testing.T, pool *pgxpool.Pool) func(string) {
	return func(id string) {
		t.Helper()
		if _, err := pool.Exec(context.Background(), `update builds set enqueued_at = now() - interval '1 minute' where id = $1`, id); err != nil {
			t.Fatal(err)
		}
	}
}
