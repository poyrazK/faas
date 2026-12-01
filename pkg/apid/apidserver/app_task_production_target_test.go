package apidserver

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Prod hunt r89: `app exec` ran in the newest live deployment, a staging
// stage, instead of the one serving production.
func TestAppTaskRunsInTheProductionDeployment(t *testing.T) {
	e := setup(t, api.PlanPro)
	ctx := context.Background()
	appID := mustSeedApp(t, e, "r89-web")
	app, err := e.store.AppBySlug(ctx, "r89-web")
	if err != nil {
		t.Fatal(err)
	}
	production, err := e.store.CreateDeployment(ctx, state.Deployment{AppID: appID, Kind: state.DeploymentKindImage,
		ImageDigest: "sha256:" + strings.Repeat("a", 64), Status: state.DeployBuilding, CreatedAt: time.Now().UTC().Add(-time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.MarkDeploymentLive(ctx, production.ID); err != nil {
		t.Fatal(err)
	}
	staging, err := e.store.CreateDeployment(ctx, state.Deployment{AppID: appID, Kind: state.DeploymentKindImage, Scope: "staging",
		ImageDigest: "sha256:" + strings.Repeat("b", 64), Status: state.DeployBuilding, CreatedAt: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.MarkDeploymentLive(ctx, staging.ID); err != nil {
		t.Fatal(err)
	}
	got, problem := e.s.selectAppTaskDeployment(ctx, app, api.ResolvedCreateAppTaskRequest{})
	if problem != nil {
		t.Fatalf("select = %v", problem)
	}
	if got.ID != production.ID {
		t.Fatalf("task deployment = %s (scope %q); want production %s", got.ID, got.Scope, production.ID)
	}
	// `app exec --environment staging` runs where staging serves.
	got, problem = e.s.selectAppTaskDeployment(ctx, app, api.ResolvedCreateAppTaskRequest{Environment: "staging"})
	if problem != nil || got.ID != staging.ID {
		t.Fatalf("staging task deployment = %s, %v; want %s", got.ID, problem, staging.ID)
	}
	if _, problem = e.s.selectAppTaskDeployment(ctx, app, api.ResolvedCreateAppTaskRequest{Environment: "preview"}); problem == nil || problem.Status != 409 {
		t.Fatalf("environment with no deployment = %v; want 409", problem)
	}

	// A project app whose only live deployment is staging is refused rather
	// than run there; an app outside a project keeps its newest live one.
	stagingOnlyID := mustSeedApp(t, e, "r89-staging-only")
	stagingOnly, err := e.store.AppBySlug(ctx, "r89-staging-only")
	if err != nil {
		t.Fatal(err)
	}
	onlyStaging, err := e.store.CreateDeployment(ctx, state.Deployment{AppID: stagingOnlyID, Kind: state.DeploymentKindImage, Scope: "staging",
		ImageDigest: "sha256:" + strings.Repeat("c", 64), Status: state.DeployBuilding})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.MarkDeploymentLive(ctx, onlyStaging.ID); err != nil {
		t.Fatal(err)
	}
	if got, problem := e.s.selectAppTaskDeployment(ctx, stagingOnly, api.ResolvedCreateAppTaskRequest{}); problem != nil || got.ID != onlyStaging.ID {
		t.Fatalf("standalone app task deployment = %s, %v; want %s", got.ID, problem, onlyStaging.ID)
	}
	stagingOnly.ProjectID = "project"
	if _, problem := e.s.selectAppTaskDeployment(ctx, stagingOnly, api.ResolvedCreateAppTaskRequest{}); problem == nil || problem.Status != 409 || !strings.Contains(problem.Detail, "--env") {
		t.Fatalf("project app without production = %v; want 409 naming --env", problem)
	}
}
