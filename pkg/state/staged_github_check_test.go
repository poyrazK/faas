package state_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestStagedGitHubJobPostgresFence(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	_, app, base, _ := bindingPromotionFixture(t, store)
	requirement := state.StagedGitHubCheck{Repository: "octo/shop", InstallationID: 7, RepositoryID: 8, Branch: "main",
		Selector: ".github/workflows/ci.yml:tests"}
	raw, err := json.Marshal(state.StageState{StagedResponsePath: "/healthz", StagedPredecessorID: base.ID, StagedGitHubCheck: &requirement})
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, Status: state.DeployLive,
		TrafficPercentExplicit: true, ImageDigest: "sha256:" + strings.Repeat("1", 64), CommitSHA: strings.Repeat("a", 40), StageState: raw})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetDeploymentRootfs(ctx, candidate.ID, "/test/"+candidate.ID, "test/"+candidate.ID, 4096); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateDeploymentStatus(ctx, candidate.ID, state.DeployLive, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE deployments SET stage_state = stage_state - 'staged_github_check' WHERE id = $1", candidate.ID); err != nil {
		t.Fatal(err)
	}
	retained, err := store.DeploymentByID(ctx, candidate.ID)
	if check := retained.StagedGitHubRequirement(); err != nil || check == nil || *check != requirement {
		t.Fatalf("older stage writer removed admission settings: %+v (%v)", check, err)
	}
	_, err = pool.Exec(ctx, "UPDATE deployments SET traffic_percent = 100 WHERE id = $1", candidate.ID)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.ConstraintName != "deployment_staged_github_job_required" {
		t.Fatalf("an older writer bypassed the first traffic fence: %v", err)
	}
	wrong := retained
	wrong.CommitSHA = strings.Repeat("b", 40)
	if _, err := store.UpdateDeploymentTraffic(state.WithPassingStagedGitHubCheck(ctx, wrong, requirement), candidate.ID, 100, base.ID); !errors.Is(err, state.ErrStagedGitHubCheckRequired) {
		t.Fatalf("accepted another commit's proof: %v", err)
	}
	observed := state.WithPassingStagedGitHubCheck(ctx, retained, requirement)
	deployed, err := store.UpdateDeploymentTraffic(observed, candidate.ID, 100, base.ID)
	if err != nil || deployed.ID != candidate.ID || deployed.TrafficPercent != 100 {
		t.Fatalf("positive traffic write for the same release returned %+v (%v)", deployed, err)
	}
}
