//go:build !no_pg

package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/comparisonadvance"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProductionReplayComparisonAdvanceFastAPI(t *testing.T) {
	testPreviewProductionHandoffFastAPI(t, true, false, previewProductionReplayComparisonAdvance)
}

type comparisonAdvanceFixture struct {
	browser    *comparisonApprovalBrowser
	interrupt  func()
	restore    func() bool
	disconnect func()
	restart    func()
}

type comparisonAdvanceDraft struct {
	api.ProductionReplayDraft
	AdvancePlan *struct {
		Tool      string         `json:"tool"`
		Arguments map[string]any `json:"arguments"`
	} `json:"advance_plan"`
}

func assertComparisonAdvanceUnavailable(t *testing.T, f productionDiagnosisFixture, comparison string) {
	t.Helper()
	var draft comparisonAdvanceDraft
	f.call("gregale_get_production_comparison_draft", map[string]any{"app": f.app.Slug, "comparison_id": comparison}, &draft)
	if draft.AdvancePlan != nil {
		t.Fatalf("comparison offered an advance before its original GET passed: %+v", draft.AdvancePlan)
	}
}

func testReviewedComparisonCanaryAdvance(ctx context.Context, t *testing.T, f productionDiagnosisFixture, release productionRepairReleaseFixture,
	observed previewrepro.ProductionFixRelease) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	comparison, candidate, predecessor := observed.ComparisonID, observed.DeploymentID, observed.Rollout.PredecessorDeploymentID
	lookup := map[string]any{"app": f.app.Slug, "comparison_id": comparison}
	args := []string{"rollouts", "recover", f.app.Slug, "--action", "advance", "--from-comparison", comparison}
	const getDraft = "gregale_get_production_comparison_draft"
	const applyAdvance = "gregale_apply_canary_advance"
	const advancePath = "/canary/advance"

	cliReview, stderr, err := f.runCLI(args...)
	must(err)
	var initial comparisonadvance.Review
	must(json.Unmarshal(cliReview, &initial))
	if initial.Guard.Step != 0 || initial.Guard.NextTrafficPercent != 10 || initial.DeploymentID != candidate ||
		initial.Guard.PredecessorDeploymentID != predecessor || initial.Path != "/catalog" ||
		!comparisonadvance.ChecksPassed(initial.Check, initial.Path, candidate, predecessor) {
		t.Fatalf("CLI review selected a different transition: %+v (%s)", initial, stderr)
	}
	if _, stderr, err := f.runCLI(append(args, "--yes")...); err == nil || !strings.Contains(stderr, "--expected-step") {
		t.Fatalf("CLI allowed an unpinned noninteractive advance: %s (%v)", stderr, err)
	}

	plan := func(step, from, to int) (map[string]any, comparisonadvance.Review) {
		t.Helper()
		var draft comparisonAdvanceDraft
		f.call(getDraft, lookup, &draft)
		if draft.AdvancePlan == nil || draft.AdvancePlan.Tool != "gregale_plan_canary_advance" {
			t.Fatalf("comparison status omitted the advance review at step %d", step)
		}
		var reviewed struct {
			ID     string                   `json:"plan_id"`
			Review comparisonadvance.Review `json:"comparison_advance"`
		}
		f.call(draft.AdvancePlan.Tool, draft.AdvancePlan.Arguments, &reviewed)
		g := reviewed.Review.Guard
		if reviewed.ID == "" || !reviewed.Review.Valid() || g.Step != step || g.TrafficPercent != from ||
			g.NextTrafficPercent != to || g.PredecessorDeploymentID != predecessor || g.ComparisonID != comparison ||
			g.PromotionAttemptID != observed.PromotionAttemptID || reviewed.Review.DeploymentID != candidate ||
			reviewed.Review.Path != "/catalog" {
			t.Fatalf("MCP reviewed a different transition: %+v", reviewed)
		}
		return map[string]any{"plan_id": reviewed.ID}, reviewed.Review
	}
	browser := release.canary.reviewedAdvance.browser
	requestApproval := func(args map[string]any) state.AgentApproval {
		t.Helper()
		pending := f.callRaw(applyAdvance, args)
		wire, err := json.Marshal(pending.StructuredContent)
		must(err)
		var problem mcpmanagement.ToolError
		must(json.Unmarshal(wire, &problem))
		if !pending.IsError || problem.Code != api.CodeApprovalRequired || problem.Approval == nil {
			t.Fatalf("advance bypassed native approval: %s", wire)
		}
		if browser != nil {
			link, err := url.Parse(problem.Approval.ReviewURL)
			if err != nil || link.Path != cliAuthPath || link.Query().Get("agent_approval") != problem.Approval.ID {
				t.Fatalf("MCP did not link to this browser approval: %s", wire)
			}
		}
		record, err := f.store.AgentApproval(ctx, problem.Approval.ID)
		must(err)
		if record.Status != api.AgentApprovalPending || len(record.BodySHA256) == 0 || record.Path != "/v1/deployments/"+candidate+advancePath {
			t.Fatalf("approval was not bound to the exact reviewed request: %+v", record)
		}
		return record
	}
	approveLegacy := func(args map[string]any) state.AgentApproval {
		t.Helper()
		record := requestApproval(args)
		must(f.store.DecideAgentApproval(ctx, record.ID, true, release.accountID, "Review this exact canary stage"))
		return record
	}
	advances := func() []state.DeploymentAudit {
		t.Helper()
		rows, err := f.store.ListDeploymentAudit(ctx, candidate, 40)
		must(err)
		var out []state.DeploymentAudit
		for _, row := range rows {
			if row.Kind != state.DeployTrafficChanged {
				continue
			}
			var transition struct {
				FromStep *int `json:"from_step"`
				ToStep   int  `json:"to_step"`
			}
			if json.Unmarshal(row.Data, &transition) == nil && transition.FromStep != nil && transition.ToStep == *transition.FromStep+1 {
				out = append(out, row)
			}
		}
		return out
	}
	apply, review := plan(0, 1, 10)
	var firstApproval state.AgentApproval
	if browser == nil {
		approveLegacy(apply)
		f.reconnect()
		release.canary.reviewedAdvance.interrupt()
		if result := f.callRaw(applyAdvance, apply); !result.IsError || !release.canary.reviewedAdvance.restore() {
			t.Fatalf("the approved advance did not lose its response after commit: %+v", result)
		}
		f.reconnect()
	} else {
		firstApproval = requestApproval(apply)
		page := browser.open(ctx, firstApproval.ID)
		browser.expect(page, http.StatusOK, "Approve and advance to 10%", "1% to 10%", candidate, predecessor, "Original GET", "/catalog", "Canary HTTP 200", "Predecessor HTTP 200", "Recorded health")
		release.canary.reviewedAdvance.disconnect()
		browser.expect(browser.approve(ctx, firstApproval.ID, page), http.StatusOK, "Approved and queued")
		browser.expect(browser.approve(ctx, firstApproval.ID, page), http.StatusOK, "Approved and queued")
		if len(advances()) != 0 {
			t.Fatal("approval changed traffic before the worker claimed it")
		}
		claim, err := f.store.ClaimApprovedComparisonAdvance(ctx)
		must(err)
		if claim.Approval.ID != firstApproval.ID {
			t.Fatalf("worker claimed %s instead of %s", claim.Approval.ID, firstApproval.ID)
		}
		browser.expect(browser.open(ctx, firstApproval.ID), http.StatusOK, "Applying the approved advance")
		// Stop at the native commit. A replacement worker must recover the
		// saved result without a response or a separate success write.
		if p := browser.server.applyApprovedComparisonAdvance(ctx, claim); p != nil {
			t.Fatalf("worker could not apply the browser approval: %+v", p)
		}
		found, err := browser.server.runApprovedComparisonAdvance(ctx, f.store)
		must(err)
		if found || len(advances()) != 1 {
			t.Fatal("replacement worker replayed a committed advance")
		}
		release.canary.reviewedAdvance.restart()
	}
	raw, stderr, err := f.runCLI(append(args, "--expected-step", "0", "--yes")...)
	if err != nil {
		t.Fatalf("CLI could not recover the exact reviewed step: %s (%v)", stderr, err)
	}
	var cli comparisonadvance.Observation
	must(json.Unmarshal(raw, &cli))
	var mcp struct {
		Advance comparisonadvance.Observation `json:"comparison_advance"`
	}
	f.call(applyAdvance, apply, &mcp)
	audit := advances()
	live, err := f.admin.GetDeployment(ctx, candidate)
	must(err)
	if len(audit) != 1 || live.TrafficPercent != 10 || !cli.Receipt.MatchesReview(f.app.ID, candidate, review.Guard) ||
		cli.Receipt.AuditID != strconv.FormatInt(audit[0].ID, 10) ||
		!mcp.Advance.Receipt.MatchesReview(f.app.ID, candidate, review.Guard) ||
		mcp.Advance.Receipt.AuditID != cli.Receipt.AuditID || !mcp.Advance.Receipt.CommittedAt.Equal(cli.Receipt.CommittedAt) {
		t.Fatalf("CLI and MCP recovered different transitions or advanced twice: CLI %+v, MCP %+v, audits %d, traffic %d%%",
			cli.Receipt, mcp.Advance.Receipt, len(audit), live.TrafficPercent)
	}
	var draft comparisonAdvanceDraft
	f.call(getDraft, lookup, &draft)
	if draft.Production == nil || draft.Production.Rollout == nil || len(draft.Production.Rollout.Advances) != 1 ||
		draft.Production.Rollout.Advances[0].AuditID != cli.Receipt.AuditID ||
		!draft.Production.Rollout.Advances[0].MatchesReview(f.app.ID, candidate, review.Guard) {
		t.Fatalf("a new connection could not recover the same audit by comparison ID: %+v", draft.Production)
	}

	if browser != nil {
		applied := browser.open(ctx, firstApproval.ID)
		browser.expect(applied, http.StatusOK, "Applied", "Advance receipt", ">"+cli.Receipt.AuditID+"</code>", api.ReleaseDashboardPath(candidate))
		browser.noDecision(applied)
		var settled struct {
			ComparisonExecution *api.ComparisonApprovalExecution `json:"comparison_execution"`
		}
		f.call("gregale_wait_for_approval", map[string]any{"approval_id": firstApproval.ID, "wait_seconds": 1}, &settled)
		if settled.ComparisonExecution == nil || settled.ComparisonExecution.Status != api.ComparisonApprovalApplied || settled.ComparisonExecution.AuditID != cli.Receipt.AuditID {
			t.Fatalf("MCP approval status lost the receipt: %+v", settled.ComparisonExecution)
		}
	}
	stale, later := plan(1, 10, 50)
	var waiting state.AgentApproval
	if browser == nil {
		approveLegacy(stale)
	} else {
		waiting = requestApproval(stale)
		earlier := browser.open(ctx, waiting.ID)
		browser.expect(earlier, http.StatusOK, "10% to 50%", "Approve and advance to 50%")
		browser.expect(browser.approve(ctx, waiting.ID, earlier), http.StatusOK, "Approved and queued")
		queuedRetry := f.callRaw(applyAdvance, stale)
		raw, err := json.Marshal(queuedRetry.StructuredContent)
		must(err)
		if !queuedRetry.IsError || !strings.Contains(string(raw), waiting.ID) {
			t.Fatalf("agent retry did not follow the existing approval: %s", raw)
		}
	}
	_, err = f.admin.AdvanceCanary(ctx, candidate, 1)
	must(err)
	if browser != nil {
		found, err := browser.server.runApprovedComparisonAdvance(ctx, f.store)
		must(err)
		if !found {
			t.Fatal("worker did not pick up the stale advance")
		}
		stalePage := browser.open(ctx, waiting.ID)
		browser.expect(stalePage, http.StatusOK, "Stale review", "50% to")
		browser.noDecision(stalePage)
		settled, err := f.store.AgentApproval(ctx, waiting.ID)
		must(err)
		if settled.ComparisonExecution.Status != api.ComparisonApprovalStale || settled.ComparisonExecution.Code != api.CodeReleaseReviewChanged || settled.ComparisonExecution.AuditID != "" {
			t.Fatalf("worker did not preserve the stale outcome: %+v", settled.ComparisonExecution)
		}
		t.Logf("With the agent disconnected, browser approval applied audit %s once, and a later approved advance settled as stale.", cli.Receipt.AuditID)
	}
	f.reconnect()
	refused := f.callRaw(applyAdvance, stale)
	encoded, err := json.Marshal(refused.StructuredContent)
	must(err)
	if !refused.IsError || !strings.Contains(string(encoded), api.CodeReleaseReviewChanged) {
		t.Fatalf("MCP accepted a stale approval: %s", encoded)
	}
	_, stderr, err = f.runCLI(append(args, "--expected-step", "1", "--yes")...)
	if err == nil || !strings.Contains(stderr, api.CodeReleaseReviewChanged) {
		t.Fatalf("CLI accepted a stale approval: %s (%v)", stderr, err)
	}
	err = f.admin.AdvanceComparisonCanary(ctx, candidate, later.Guard)
	var changed *api.APIError
	if !errors.As(err, &changed) || changed.Problem.Code != api.CodeReleaseReviewChanged {
		t.Fatalf("the API accepted the stale exact stage guard: %v", err)
	}
	live, err = f.admin.GetDeployment(ctx, candidate)
	must(err)
	if live.TrafficPercent != 50 || len(advances()) != 2 {
		t.Fatalf("stale requests advanced production again: traffic %d%%", live.TrafficPercent)
	}
	t.Logf("Comparison %s recovered audit %s for 1%% → 10%% through CLI and MCP. The next reviewed advance became stale and left the exact canary at 50%%.", comparison, cli.Receipt.AuditID)

	_, terminal := plan(2, 50, 100)
	must(f.admin.AdvanceComparisonCanary(ctx, candidate, terminal.Guard))
	release.releaseLease(observed.PromotionAttemptID)
	release.runVerifier()
	f.call(getDraft, lookup, &draft)
	result, err := comparisonadvance.Observe(draft.ProductionReplayDraft, f.app.Slug, f.app.ID, comparison, 2)
	must(err)
	if result == nil || result.Verification == nil || result.Verification.HTTPStatus != http.StatusOK ||
		result.Verification.ObservedDeploymentID != candidate || !result.Verification.VerifiesExpectedDeployment() ||
		result.Verification.ProductionVerificationPath() != "/catalog" {
		t.Fatalf("100%% advance did not recover the exact production GET: %+v", result)
	}
	t.Logf("Final advance audit %s verified HTTP 200 for GET /catalog from %s at 100%% traffic.", result.Receipt.AuditID, candidate)
}
