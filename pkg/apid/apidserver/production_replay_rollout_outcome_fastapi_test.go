//go:build !no_pg

package apidserver

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProductionReplayRolloutOutcomeFastAPI(t *testing.T) {
	t.Run("verified", func(t *testing.T) {
		testPreviewProductionHandoffFastAPI(t, true, false, previewProductionReplayRolloutOutcome)
	})
	t.Run("aborted", func(t *testing.T) {
		testPreviewProductionHandoffFastAPI(t, true, true, previewProductionReplayRolloutOutcome)
	})
	t.Run("failed", func(t *testing.T) {
		testPreviewProductionHandoffFastAPI(t, true, false, previewProductionReplayFailedRolloutOutcome)
	})
}

type comparisonRolloutOutcomeFixture struct {
	browser            *comparisonApprovalBrowser
	failAfterCutover   bool
	replace            func(serving string) string
	pool               *pgxpool.Pool
	stageHistory       func() state.Deployment
	webhooks           *comparisonRolloutWebhookFixture
	investigation      *rolloutInvestigationFixture
	workload           string
	predecessorRuntime string
}

func assertRetainedProductionRolloutOutcome(ctx context.Context, t *testing.T, f productionDiagnosisFixture, fixture *comparisonRolloutOutcomeFixture,
	accepted previewrepro.ProductionFixRelease, status, observed, serving string, httpStatus int, rollback bool) {
	t.Helper()
	f.reconnect()
	raw, stderr, err := f.runCLI("rollouts", "status", f.app.Slug)
	var cli api.ActiveProductionRollout
	if err != nil || json.Unmarshal(raw, &cli) != nil {
		t.Fatalf("CLI did not discover the previous rollout by app: %s %s (%v)", raw, stderr, err)
	}
	last := cli.LastOutcome
	if cli.Status != api.ActiveProductionRolloutIdle || cli.AppID != f.app.ID || soleReleaseEvidenceTarget(cli.CurrentTraffic) != serving ||
		last == nil || last.Status != status || last.DeploymentID != accepted.DeploymentID || last.PredecessorDeploymentID != accepted.Rollout.PredecessorDeploymentID ||
		last.ComparisonID != accepted.ComparisonID || last.PromotionAttemptID != accepted.PromotionAttemptID || last.FinishedAt.IsZero() ||
		last.Path != "/catalog" || last.Verification == nil || last.Verification.HTTPStatus != httpStatus || last.Verification.ObservedDeploymentID != observed ||
		last.Verification.ExpectedDeploymentID != observed || last.Verification.ProductionVerificationPath() != last.Path || last.RollbackAvailable != rollback {
		t.Fatalf("CLI reported the wrong last outcome or current traffic: %s", raw)
	}
	var mcp struct {
		api.ActiveProductionRollout
		LastOutcomeLookup *struct {
			Tool      string            `json:"tool"`
			Arguments map[string]string `json:"arguments"`
		} `json:"last_outcome_lookup"`
		RollbackPlan *struct {
			Tool      string            `json:"tool"`
			Arguments map[string]string `json:"arguments"`
		} `json:"rollback_plan"`
	}
	f.call("gregale_get_active_rollout", map[string]any{"app": f.app.Slug}, &mcp)
	if mcp.Status != cli.Status || soleReleaseEvidenceTarget(mcp.CurrentTraffic) != serving || !reflect.DeepEqual(mcp.LastOutcome, last) ||
		mcp.LastOutcomeLookup == nil || mcp.LastOutcomeLookup.Tool != "gregale_get_production_comparison_draft" ||
		mcp.LastOutcomeLookup.Arguments["comparison_id"] != last.ComparisonID || (mcp.RollbackPlan != nil) != rollback {
		t.Fatalf("MCP disagreed with CLI status: %+v", mcp)
	}
	if p := mcp.RollbackPlan; p != nil && (p.Tool != "gregale_plan_rollback" || p.Arguments["app"] != f.app.Slug || p.Arguments["comparison_id"] != last.ComparisonID) {
		t.Fatalf("MCP offered a different rollback review: %+v", p)
	}
	page := fixture.browser.getPage(ctx, "/dashboard/apps/"+f.app.Slug)
	fixture.browser.expect(page, http.StatusOK, "Last production rollout")
	_, panel, found := strings.Cut(page.Body.String(), `<section aria-labelledby="last-production-rollout">`)
	panel, _, closed := strings.Cut(panel, "</section>")
	if !found || !closed {
		t.Fatal("dashboard omitted the last production rollout panel")
	}
	for _, want := range []string{"<strong>" + status + "</strong>", last.DeploymentID, "HTTP " + strconv.Itoa(httpStatus) + " from <code>" + observed,
		"100% of production traffic to <code>" + serving, api.ReleaseDashboardPath(last.DeploymentID)} {
		if !strings.Contains(panel, want) {
			t.Fatalf("dashboard panel omitted %q: %s", want, panel)
		}
	}
	if strings.Contains(panel, "Review guarded rollback") != rollback {
		t.Fatalf("dashboard eligibility differed from CLI and MCP: %s", panel)
	}
	assertProductionRolloutHistoryAttempt(ctx, t, f, fixture.browser, *last, serving)
	t.Logf("Starting from app %s, dashboard, CLI and MCP recovered %s rollout %s, GET /catalog HTTP %d from %s, and current production %s. Rollback review available: %t.",
		f.app.Slug, status, last.DeploymentID, httpStatus, observed, serving, rollback)
}
