//go:build !no_pg

package apidserver

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
)

func TestProductionReplayActiveRolloutFastAPI(t *testing.T) {
	testPreviewProductionHandoffFastAPI(t, true, false, previewProductionReplayActiveRollout)
}

type comparisonActiveRolloutFixture struct {
	browser       *comparisonApprovalBrowser
	newerPreview  func() string
	watchPath     *atomic.Pointer[string]
	timelineReads <-chan struct{}
}

func testActiveProductionRollout(ctx context.Context, t *testing.T, f productionDiagnosisFixture, release productionRepairReleaseFixture, accepted previewrepro.ProductionFixRelease) {
	t.Helper()
	fixture := release.canary.activeRollout
	candidate, stable := accepted.DeploymentID, accepted.Rollout.PredecessorDeploymentID
	preview := fixture.newerPreview()
	assertActive := func(out api.ActiveProductionRollout, status string) {
		t.Helper()
		if out.App != f.app.Slug || out.AppID != f.app.ID || out.Scope != api.DefaultEnvScope || out.Status != status ||
			out.DeploymentID != candidate || out.PromotionAttemptID != accepted.PromotionAttemptID ||
			out.ReleasePath != api.ReleaseDashboardPath(candidate) || out.Comparison == nil || out.Comparison.Path != "/catalog" ||
			out.Comparison.ComparisonID != accepted.ComparisonID || out.Comparison.Rollout == nil || out.Comparison.Rollout.PredecessorDeploymentID != stable ||
			out.CurrentTraffic == nil {
			t.Fatalf("wrong active rollout for %s: %+v", f.app.Slug, out)
		}
		for _, d := range out.CurrentTraffic.Deployments {
			if d.DeploymentID == preview {
				t.Fatalf("private preview appeared in production traffic: %+v", d)
			}
		}
	}
	path := "/dashboard/apps/" + f.app.Slug
	page := fixture.browser.getPage(ctx, path)
	fixture.browser.expect(page, http.StatusOK, "Active production rollout", "1% to", "99% to", candidate, stable, api.ReleaseDashboardPath(candidate))
	_, section, found := strings.Cut(page.Body.String(), `<section aria-labelledby="active-production-rollout">`)
	section, _, closed := strings.Cut(section, "</section>")
	if !found || !closed || strings.Contains(section, preview) {
		t.Fatalf("dashboard used the private preview in its production rollout: %s", section)
	}
	raw, stderr, err := f.runCLI("rollouts", "status", f.app.Slug)
	var cli api.ActiveProductionRollout
	if err != nil || json.Unmarshal(raw, &cli) != nil {
		t.Fatalf("CLI could not find the rollout from the app name: %s %s (%v)", raw, stderr, err)
	}
	assertActive(cli, api.ReleaseGitHubCheckRollingOut)
	var mcp struct {
		api.ActiveProductionRollout
		AdvancePlan *struct {
			Tool      string `json:"tool"`
			Arguments struct {
				ComparisonID string `json:"comparison_id"`
				ExpectedStep *int   `json:"expected_step"`
			} `json:"arguments"`
		} `json:"advance_plan"`
		AbortPlan *struct {
			Tool string `json:"tool"`
		} `json:"abort_plan"`
	}
	f.call("gregale_get_active_rollout", map[string]any{"app": f.app.Slug}, &mcp)
	assertActive(mcp.ActiveProductionRollout, api.ReleaseGitHubCheckRollingOut)
	check := mcp.Comparison.Rollout.Check
	if check == nil || check.Candidate == nil || check.Predecessor == nil ||
		!check.Candidate.VerifiesExpectedDeployment() || check.Candidate.ObservedDeploymentID != candidate ||
		!check.Predecessor.VerifiesExpectedDeployment() || check.Predecessor.ObservedDeploymentID != stable ||
		mcp.Comparison.Rollout.TrafficPercent != 1 || mcp.AdvancePlan == nil || mcp.AdvancePlan.Tool != "gregale_plan_canary_advance" ||
		mcp.AdvancePlan.Arguments.ComparisonID != accepted.ComparisonID || mcp.AdvancePlan.Arguments.ExpectedStep == nil ||
		*mcp.AdvancePlan.Arguments.ExpectedStep != 0 || mcp.AbortPlan == nil || mcp.AbortPlan.Tool != "gregale_plan_canary_abort" {
		t.Fatalf("MCP returned the wrong GET checks or reviews: %+v", mcp)
	}
	t.Logf("With a newer private preview %s, the dashboard, CLI and MCP found production candidate %s at 1%% and predecessor %s at 99%% from app name %s.", preview, candidate, stable, f.app.Slug)

	for step := range 3 {
		if _, err := f.admin.AdvanceCanary(ctx, candidate, step); err != nil {
			t.Fatal(err)
		}
	}
	pending, err := f.admin.GetActiveProductionRollout(ctx, f.app.Slug)
	if err != nil {
		t.Fatal(err)
	}
	assertActive(pending, api.ReleaseGitHubCheckVerifying)
	var verifying activeRolloutNoActions
	f.call("gregale_get_active_rollout", map[string]any{"app": f.app.Slug}, &verifying)
	assertActive(verifying.ActiveProductionRollout, api.ReleaseGitHubCheckVerifying)
	if verifying.AdvancePlan != nil || verifying.AbortPlan != nil {
		t.Fatal("MCP offered a traffic action after the final stage")
	}
	watchPath := "/v1/deployments/" + candidate + "/timeline"
	fixture.watchPath.Store(&watchPath)
	defer fixture.watchPath.Store(nil)
	type cliResult struct {
		output []byte
		stderr string
		err    error
	}
	result := make(chan cliResult, 1)
	go func() {
		out, stderr, err := f.runCLI("rollouts", "status", f.app.Slug, "--wait", "--timeout", "20s", "--poll-interval", "100ms")
		result <- cliResult{out, stderr, err}
	}()
	select {
	case <-fixture.timelineReads:
	case early := <-result:
		t.Fatalf("CLI exited before following the exact final GET: %s %s (%v)", early.output, early.stderr, early.err)
	case <-time.After(10 * time.Second):
		t.Fatal("CLI did not begin following the exact final GET")
	}
	release.releaseLease(accepted.PromotionAttemptID)
	release.runVerifier()
	finished := <-result
	if finished.err != nil || json.Unmarshal(finished.output, &cli) != nil {
		t.Fatalf("CLI did not settle the pinned rollout: %s %s (%v)", finished.output, finished.stderr, finished.err)
	}
	assertActive(cli, api.ReleaseGitHubCheckVerified)
	proof := cli.Comparison.Verification
	if proof == nil || proof.ObservedDeploymentID != candidate || proof.HTTPStatus != http.StatusOK || proof.ProductionVerificationPath() != "/catalog" {
		t.Fatalf("CLI completed without the exact production response: %+v", proof)
	}
	idle, err := f.admin.GetActiveProductionRollout(ctx, f.app.Slug)
	if err != nil || idle.Status != api.ActiveProductionRolloutIdle || idle.Comparison != nil || idle.DeploymentID != "" ||
		soleReleaseEvidenceTarget(idle.CurrentTraffic) != candidate {
		t.Fatalf("finished rollout still appeared active: %+v (%v)", idle, err)
	}
	t.Logf("CLI followed %s through HTTP %d for GET %s at 100%%. App-name lookup then showed idle with %s serving production.", candidate, proof.HTTPStatus, proof.ProductionVerificationPath(), candidate)
}

type activeRolloutNoActions struct {
	api.ActiveProductionRollout
	AdvancePlan json.RawMessage `json:"advance_plan"`
	AbortPlan   json.RawMessage `json:"abort_plan"`
}
