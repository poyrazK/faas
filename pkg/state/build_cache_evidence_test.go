package state_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestBuildCacheEvidenceClaim(t *testing.T) {
	for _, backend := range []string{"memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var store state.Store = state.NewMemStore()
			if backend == "postgres" {
				pool := pgtest.OpenMigrated(t)
				if err := db.MigrateUp(ctx, pool); err != nil {
					t.Fatal(err)
				}
				store = state.NewPgStore(pool)
			}
			acct, err := store.CreateAccount(ctx, "cache-evidence@example.com", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "cache-evidence", RAMMB: 256, MaxConcurrency: 5, IdleTimeoutS: 60})
			if err != nil {
				t.Fatal(err)
			}
			dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindTarball})
			if err != nil {
				t.Fatal(err)
			}
			build, err := store.CreateBuild(ctx, dep.ID, dep.Kind, 32, "")
			if err != nil {
				t.Fatal(err)
			}
			claim, err := store.ClaimQueuedBuild(ctx, build.ID)
			if err != nil {
				t.Fatal(err)
			}
			writer := store.(interface {
				SetBuildCacheOutcome(context.Context, string, string, string) error
				RecordBuildCacheEvidence(context.Context, state.Build, api.DeploymentBuildCache) error
			})
			if err := writer.SetBuildCacheOutcome(ctx, claim.ID, "miss", ""); err != nil {
				t.Fatal(err)
			}
			c := api.DeploymentBuildCache{Status: "miss", Reason: api.CacheReasonEntryMissing, DependenciesRestored: new(false)}
			if err := writer.RecordBuildCacheEvidence(ctx, claim, c); err != nil {
				t.Fatal(err)
			}
			stale := claim
			stale.StartedAt = claim.StartedAt.Add(-time.Second)
			c.DependenciesRestored = new(true)
			if err := writer.RecordBuildCacheEvidence(ctx, stale, c); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("stale attempt updated deployment: %v", err)
			}
			if _, err := store.AppendDeploymentStage(ctx, dep.ID, state.StageSourceDownload, state.StageImageBuild, time.Now(), ""); err != nil {
				t.Fatal(err)
			}
			got, err := store.DeploymentByID(ctx, dep.ID)
			if err != nil {
				t.Fatal(err)
			}
			claim.CacheStatus = "miss"
			decision := state.DeploymentCacheDecision(got, claim)
			if decision == nil || decision.Reason != c.Reason || decision.DependenciesRestored == nil || *decision.DependenciesRestored {
				t.Fatalf("lost evidence on stage transition: %+v", decision)
			}
			stale.CacheStatus = claim.CacheStatus
			if state.DeploymentCacheDecision(got, stale) != nil {
				t.Fatal("a different claim displayed old cache evidence")
			}
			if err := store.UpdateBuildStatus(ctx, claim.ID, state.BuildSucceeded, "", false, true); err != nil {
				t.Fatal(err)
			}
			if err := writer.RecordBuildCacheEvidence(ctx, claim, c); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("finished attempt updated deployment: %v", err)
			}
		})
	}
}
