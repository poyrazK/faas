package apidserver

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/oidc"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

type productionSmokeTestStore struct {
	state.Store // teststorecheck:allow the handler type-asserts the optional production smoke receipt methods
	status      string
}

func (s *productionSmokeTestStore) GitHubProductionSmokeStatus(context.Context, state.GitHubProductionSmokeTarget) (string, error) {
	return s.status, nil
}

func (s *productionSmokeTestStore) RecordGitHubProductionSmoke(_ context.Context, target state.GitHubProductionSmokeTarget) error {
	s.status = target.Status
	return nil
}

func TestProductionSmokeRequiresFreshExactResponse(t *testing.T) {
	e := setup(t, api.PlanPro)
	ctx := t.Context()
	app, err := e.store.CreateApp(ctx, state.App{AccountID: e.acct.ID, Slug: "smoke-response", Type: state.AppTypeApp, RAMMB: 128, Status: state.AppActive, Visibility: api.AppVisibilityPublic})
	if err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("a", 40)
	stage, err := json.Marshal(state.StageState{StagedResponsePath: "/ready"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := e.store.CreateDeployment(ctx, state.Deployment{ID: uuid.NewString(), AppID: app.ID, Kind: state.DeploymentKindGitHub, CommitSHA: sha,
		ImageDigest: "sha256:" + strings.Repeat("a", 64), StageState: stage})
	if err != nil {
		t.Fatal(err)
	}
	store := &productionSmokeTestStore{Store: e.store, status: api.GitHubProductionSmokeRunning}
	e.s.store = store
	claims := oidc.Claims{Repository: "octo/smoke", RepositoryID: "41", SHA: sha, RunID: "42", RunAttempt: "2", CheckRunID: "44"}
	report := api.GitHubProductionSmokeReport{DeploymentID: d.ID, EventID: api.GitHubTaskProductionVerified + ":" + d.ID,
		VerificationAttempt: strings.Repeat("1", 32), GitHubDeploymentID: "43", Status: api.GitHubProductionSmokePassed}
	probe := routeprobe.ServingResult{HTTPStatus: 200, DeploymentID: "22222222-2222-4222-8222-222222222222"}
	calls := 0
	e.s.servingPromotionProbe = func(_ context.Context, slug, _ string, path string) (routeprobe.ServingResult, error) {
		calls++
		if slug != app.Slug || path != "/ready" {
			t.Fatalf("unexpected probe target %s%s", slug, path)
		}
		return probe, nil
	}
	for _, result := range []routeprobe.ServingResult{probe, {HTTPStatus: 503, DeploymentID: d.ID}} {
		probe = result
		problem := e.s.exchangeGitHubProductionSmoke(ctx, e.acct, app.ID, claims, report)
		if problem == nil || problem.Status != http.StatusConflict || store.status != api.GitHubProductionSmokeRunning {
			t.Fatalf("recorded an unverified passing result: %+v (%s)", problem, store.status)
		}
	}
	probe = routeprobe.ServingResult{HTTPStatus: 200, DeploymentID: d.ID}
	for range 2 {
		if problem := e.s.exchangeGitHubProductionSmoke(ctx, e.acct, app.ID, claims, report); problem != nil || store.status != api.GitHubProductionSmokePassed {
			t.Fatalf("could not store or resume passing receipt: %+v (%s)", problem, store.status)
		}
	}
	if calls != 3 {
		t.Fatalf("replaying accepted result issued another probe: %d total", calls)
	}
}
