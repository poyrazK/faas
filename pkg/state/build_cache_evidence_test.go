package state_test

import (
	"context"
	"errors"
	"strings"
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
				state.BuildInterruptionRecoveryStore
				SetBuildCacheOutcome(context.Context, state.Build, string, string) error
				RecordBuildCacheEvidence(context.Context, state.Build, api.DeploymentBuildCache) error
			})
			// A hit belongs only to the worker that found it. Interrupt the
			// worker before it can complete and reclaim the same build.
			first := claim
			key := strings.Repeat("a", 64)
			if err := writer.SetBuildCacheOutcome(ctx, first, "hit", key); err != nil {
				t.Fatal(err)
			}
			if err := writer.RequeueInterruptedBuild(ctx, first, "interrupted"); err != nil {
				t.Fatal(err)
			}
			queued, err := store.BuildByID(ctx, first.ID)
			if err != nil || queued.CacheStatus != "" || queued.CacheKeySHA256 != "" {
				t.Fatalf("queued build retained outcome: %+v, %v", queued, err)
			}
			claim, err = store.ClaimQueuedBuild(ctx, first.ID)
			if err != nil {
				t.Fatal(err)
			}
			current, err := store.DeploymentByID(ctx, dep.ID)
			if err != nil || current.BuildID != claim.ID {
				t.Fatalf("claim deployment: %+v, %v", current, err)
			}
			if claim.CacheStatus != "" || claim.CacheKeySHA256 != "" || state.DeploymentCacheDecision(current, claim) != nil {
				t.Fatalf("new attempt inherited hit: %+v", claim)
			}
			if err := writer.SetBuildCacheOutcome(ctx, first, api.BuildCacheBypassed, ""); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("stale claim recorded a bypass: %v", err)
			}
			if err := writer.SetBuildCacheOutcome(ctx, claim, "miss", ""); err != nil {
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
			if err := writer.SetBuildCacheOutcome(ctx, first, "hit", key); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("stale claim overwrote miss: %v", err)
			}
			claim, err = store.BuildByID(ctx, claim.ID)
			if err != nil || claim.CacheStatus != "miss" || claim.CacheKeySHA256 != "" {
				t.Fatalf("current outcome: %+v, %v", claim, err)
			}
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
