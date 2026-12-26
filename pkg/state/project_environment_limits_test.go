package state_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMemStoreEnvironmentCloneGuards(t *testing.T) {
	exerciseEnvironmentCloneGuards(t, state.NewMemStore())
}

func TestPgStoreEnvironmentCloneGuards(t *testing.T) {
	exerciseEnvironmentCloneGuards(t, state.NewPgStore(pgtest.OpenMigrated(t)))
}

// A plain clone names what it leaves behind and why it refused, and a project
// stops at api.ProjectEnvironmentsMax environments.
func exerciseEnvironmentCloneGuards(t *testing.T, store contractTestStore) {
	t.Helper()
	ctx := context.Background()
	account, err := store.CreateAccount(ctx, "clone-guards@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "clone-guards", ScanSource: state.ProjectScanSourceCompose})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: "clone-guards-api", WorkloadName: "api", Status: state.AppActive, RAMMB: 256, Type: state.AppTypeApp})
	if err != nil {
		t.Fatal(err)
	}
	limits := api.MustLimitsFor(api.PlanPro)
	clone := func(target, hash string) (state.ProjectEnvironmentCloneResult, error) {
		_, result, err := store.CloneProjectEnvironment(ctx, state.ProjectEnvironmentClone{
			AccountID: account.ID, ProjectID: project.ID, SourceSlug: "production", TargetSlug: target, ExpectedSourceValuesHash: hash}, limits)
		return result, err
	}
	if result, err := clone("clean", ""); err != nil || len(result.NotCopied) != 0 {
		t.Fatalf("clone of a source without automation: %+v %v", result, err)
	}
	if _, err := store.CreateCron(ctx, app.ID, "0 * * * *", "/tick", true); err != nil {
		t.Fatal(err)
	}
	if result, err := clone("staging", ""); err != nil || !slices.Equal(result.NotCopied, []string{state.CloneLeftCrons}) {
		t.Fatalf("clone did not name the cron it left behind: %+v %v", result, err)
	}
	if err := store.UpsertAppEnvInScope(ctx, account.ID, app.ID, "leftover", "MODE", "old"); err != nil {
		t.Fatal(err)
	}
	if _, err := clone("leftover", ""); !errors.Is(err, state.ErrProjectEnvironmentCloneTargetValues) || !errors.Is(err, state.ErrConflict) {
		t.Fatalf("clone over saved values: %v", err)
	}
	if _, err := clone("moved", "stale"); !errors.Is(err, state.ErrProjectEnvironmentCloneSourceChanged) {
		t.Fatalf("clone of a changed source: %v", err)
	}
	environments, err := store.ListProjectEnvironments(ctx, account.ID, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i := len(environments); i < api.ProjectEnvironmentsMax; i++ {
		if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: fmt.Sprintf("env-%d", i)}); err != nil {
			t.Fatalf("environment %d of %d: %v", i+1, api.ProjectEnvironmentsMax, err)
		}
	}
	if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: "one-more"}); !errors.Is(err, state.ErrProjectEnvironmentLimit) {
		t.Fatalf("create past the limit: %v", err)
	}
	if _, err := clone("one-more", ""); !errors.Is(err, state.ErrProjectEnvironmentLimit) {
		t.Fatalf("clone past the limit: %v", err)
	}
}

func TestMemStoreRefusesConcurrentPromotions(t *testing.T) {
	exerciseConcurrentPromotions(t, state.NewMemStore())
}

func TestPgStoreRefusesConcurrentPromotions(t *testing.T) {
	exerciseConcurrentPromotions(t, state.NewPgStore(pgtest.OpenMigrated(t)))
}

func exerciseConcurrentPromotions(t *testing.T, store contractTestStore) {
	t.Helper()
	ctx := context.Background()
	account, err := store.CreateAccount(ctx, "concurrent-promotion@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "concurrent-promotion", ScanSource: state.ProjectScanSourceCompose})
	if err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"staging", "qa"} {
		if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: slug}); err != nil {
			t.Fatal(err)
		}
	}
	start := func(to, key string) (state.ProjectEnvironmentPromotion, error) {
		p, _, err := store.CreateProjectEnvironmentPromotion(ctx, state.ProjectEnvironmentPromotion{AccountID: account.ID, ProjectID: project.ID, ProjectSlug: project.Slug,
			FromEnvironment: "production", ToEnvironment: to, PromotionHash: fmt.Sprintf("%064d", 1), IdempotencyKey: key, Status: "running"}, nil)
		return p, err
	}
	first, err := start("staging", "first")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := start("staging", "second"); !errors.Is(err, state.ErrProjectEnvironmentPromotionRunning) {
		t.Fatalf("second promotion into staging: %v", err)
	}
	if _, err := start("qa", "other-target"); err != nil {
		t.Fatalf("promotion into another environment: %v", err)
	}
	if _, err := store.UpdateProjectEnvironmentPromotion(ctx, account.ID, first.ID, "failed", "stopped", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := start("staging", "third"); err != nil {
		t.Fatalf("promotion after the first ended: %v", err)
	}
}
