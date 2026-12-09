//go:build !no_pg

package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/comparisonabort"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProductionReplayComparisonAbortFastAPI(t *testing.T) {
	t.Run("resume_after_committed_abort", func(t *testing.T) {
		testPreviewProductionHandoffFastAPI(t, true, false, previewProductionReplayComparisonAbort)
	})
	t.Run("reject_approved_abort_after_traffic_changes", func(t *testing.T) {
		testPreviewProductionHandoffFastAPI(t, true, true, previewProductionReplayComparisonAbort)
	})
}

type comparisonAbortFixture struct {
	pool        *pgxpool.Pool
	stale       bool
	useDecoy    func()
	decoyStatus func() int
	interrupt   func()
	restore     func() bool
	stageNewer  func(string) state.Deployment
}

func testApprovedComparisonCanaryAbort(ctx context.Context, t *testing.T, f productionDiagnosisFixture, release productionRepairReleaseFixture,
	fixture comparisonAbortFixture, accepted previewrepro.ProductionFixRelease) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	comparison, attempt := accepted.ComparisonID, accepted.PromotionAttemptID
	candidate, predecessor := accepted.DeploymentID, accepted.Rollout.PredecessorDeploymentID
	args := []string{"rollouts", "recover", f.app.Slug, "--action", "abort", "--from-comparison", comparison}
	_, stderr, err := f.runCLI(args...)
	if err == nil || !strings.Contains(stderr, "--yes") || !strings.Contains(stderr, "verify GET /catalog") ||
		!strings.Contains(stderr, candidate) || !strings.Contains(stderr, predecessor) {
		t.Fatalf("CLI did not review the exact canary and predecessor before approval: %s (%v)", stderr, err)
	}
	lookup := map[string]any{"app": f.app.Slug, "comparison_id": comparison}
	const getDraft = "gregale_get_production_comparison_draft"
	const applyAbort = "gregale_apply_canary_abort"
	var draft struct {
		api.ProductionReplayDraft
		AbortPlan *struct {
			Tool      string         `json:"tool"`
			Arguments map[string]any `json:"arguments"`
		} `json:"abort_plan"`
	}
	f.call(getDraft, lookup, &draft)
	if draft.AbortPlan == nil || draft.AbortPlan.Tool != "gregale_plan_canary_abort" {
		t.Fatalf("comparison status omitted the abort review: %+v", draft)
	}
	var plan struct {
		ID     string                 `json:"plan_id"`
		Review comparisonabort.Review `json:"comparison_abort"`
	}
	f.call(draft.AbortPlan.Tool, draft.AbortPlan.Arguments, &plan)
	req := plan.Review.Request
	if plan.ID == "" || !plan.Review.Valid() || plan.Review.Path != "/catalog" || req.DeploymentID != candidate ||
		req.ExpectedPredecessorDeploymentID != predecessor || *req.ComparisonAbort != (api.ComparisonCanaryAbortGuard{
		ComparisonID: comparison, PromotionAttemptID: attempt, Step: 0, TrafficPercent: 1,
	}) {
		t.Fatalf("abort reviewed a different canary: %+v", plan)
	}
	apply := map[string]any{"plan_id": plan.ID}
	pending := f.callRaw(applyAbort, apply)
	raw, err := json.Marshal(pending.StructuredContent)
	must(err)
	var problem mcpmanagement.ToolError
	must(json.Unmarshal(raw, &problem))
	if !pending.IsError || problem.Code != api.CodeApprovalRequired || problem.Approval == nil {
		t.Fatalf("comparison abort bypassed native approval: %s", raw)
	}
	auditCount := func() int {
		t.Helper()
		var count int
		must(fixture.pool.QueryRow(ctx, "select count(*) from deployment_audit where deployment_id=$1 and kind=$2", candidate, string(state.DeployRolledBack)).Scan(&count))
		return count
	}
	approval, err := f.store.AgentApproval(ctx, problem.Approval.ID)
	must(err)
	if approval.Status != api.AgentApprovalPending || len(approval.BodySHA256) == 0 || auditCount() != 0 {
		t.Fatalf("native approval was not bound to an unapplied abort: %+v", approval)
	}
	must(f.store.DecideAgentApproval(ctx, approval.ID, true, release.accountID, "Review exact comparison canary abort"))
	f.reconnect()
	if fixture.stale {
		// Move the candidate to the next healthy step while both original
		// releases are still live to exercise the database guard.
		release.runVerifier()
		release.releaseLease(attempt)
		release.runVerifier()
		_, err := f.admin.AdvanceCanary(ctx, candidate, 0)
		must(err)
		err = f.admin.AbortComparisonCanary(ctx, f.app.Slug, req)
		var conflict *api.APIError
		if !errors.As(err, &conflict) || conflict.Problem.Code != api.CodeReleaseReviewChanged || auditCount() != 0 {
			t.Fatalf("APID accepted a stale stage: %v", err)
		}
		// Finish the newer release separately and retry the original reviewed abort.
		for _, step := range []int{1, 2} {
			_, err = f.admin.AdvanceCanary(ctx, candidate, step)
			must(err)
		}
		newer := fixture.stageNewer(candidate)
		_, err = f.admin.PatchDeploymentTrafficIfServing(ctx, newer.ID, 100, candidate)
		must(err)
		refused := f.callRaw(applyAbort, apply)
		raw, err = json.Marshal(refused.StructuredContent)
		must(err)
		if !refused.IsError || !strings.Contains(string(raw), api.CodeReleaseReviewChanged) {
			t.Fatalf("hosted MCP did not reject the stale approval: %s", raw)
		}
		_, stderr, err := f.runCLI(append(args, "--yes")...)
		if err == nil || !strings.Contains(stderr, api.CodeReleaseReviewChanged) {
			t.Fatalf("CLI retried a stale comparison review: %s (%v)", stderr, err)
		}
		live, err := f.admin.GetDeployment(ctx, newer.ID)
		must(err)
		if live.TrafficPercent != 100 || auditCount() != 0 {
			t.Fatalf("stale attempts changed the newer traffic: %d%%, %d aborts", live.TrafficPercent, auditCount())
		}
		t.Logf("Stale approval refused at the next canary step and after deployment %s took 100%% traffic.", newer.ID)
		return
	}

	fixture.interrupt()
	if result := f.callRaw(applyAbort, apply); !result.IsError || !fixture.restore() || auditCount() != 1 {
		t.Fatalf("expected one committed abort with an interrupted response: %+v (%d audits)", result, auditCount())
	}
	f.reconnect()
	fixture.useDecoy()
	release.releaseLease(attempt)
	release.runVerifier()
	raw, stderr, err = f.runCLI(args...)
	if err != nil {
		t.Fatalf("CLI could not recover the abort before verification: %s (%v)", stderr, err)
	}
	var waiting comparisonabort.Observation
	must(json.Unmarshal(raw, &waiting))
	if fixture.decoyStatus() != http.StatusOK || waiting.VerificationStatus != api.PromotionServingPending ||
		waiting.Restoration != nil || !waiting.Receipt.MatchesRequest(f.app.ID, req) {
		t.Fatalf("the abort accepted HTTP 200 from a different release: %+v", waiting)
	}
	release.releaseLease(attempt)
	release.runVerifier()
	raw, stderr, err = f.runCLI(args...)
	if err != nil {
		t.Fatalf("CLI could not resume by comparison ID: %s (%v)", stderr, err)
	}
	var cli comparisonabort.Observation
	must(json.Unmarshal(raw, &cli))
	assertRestored := func(out comparisonabort.Observation) {
		t.Helper()
		if !out.Receipt.MatchesRequest(f.app.ID, req) || out.Path != "/catalog" ||
			out.VerificationStatus != api.PromotionServingVerified || out.Restoration == nil ||
			out.Restoration.HTTPStatus != http.StatusOK || out.Restoration.ObservedDeploymentID != predecessor ||
			!out.Restoration.VerifiesExpectedDeployment() || out.Restoration.ProductionVerificationPath() != "/catalog" ||
			out.CurrentTraffic == nil || len(out.CurrentTraffic.Deployments) != 1 ||
			out.CurrentTraffic.Deployments[0] != (api.ReleaseTrafficDeployment{DeploymentID: predecessor, TrafficPercent: 100}) {
			t.Fatalf("abort did not prove the exact restored FastAPI release: %+v", out)
		}
	}
	assertRestored(cli)
	var recovered api.ProductionReplayDraft
	f.call(getDraft, lookup, &recovered)
	if recovered.Production == nil || recovered.Production.Rollout == nil || recovered.Production.Rollout.Abort == nil ||
		recovered.Production.Rollout.Abort.AuditID != cli.Receipt.AuditID {
		t.Fatalf("hosted MCP comparison status did not recover the same audit: %+v", recovered)
	}
	var applied struct {
		Abort comparisonabort.Observation `json:"comparison_abort"`
	}
	f.call(applyAbort, apply, &applied)
	assertRestored(applied.Abort)
	if applied.Abort.Receipt.AuditID != cli.Receipt.AuditID || auditCount() != 1 {
		t.Fatalf("retry created a second abort: %s vs %s", cli.Receipt.AuditID, applied.Abort.Receipt.AuditID)
	}
	t.Logf("CLI and hosted MCP recovered audit %s by comparison %s. Restored %s at 100%% answered GET /catalog with HTTP 200.", cli.Receipt.AuditID, comparison, predecessor)
}
