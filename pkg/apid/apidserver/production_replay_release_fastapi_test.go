//go:build !no_pg

package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

func testMergedComparisonRepair(ctx context.Context, t *testing.T, f productionDiagnosisFixture, release productionRepairReleaseFixture,
	draft confirmedProductionDraft, comparison api.ProductionReplayComparison, baseline productionReplayTestArtifact, repo, checkout, serving string) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) string {
		t.Helper()
		return previewRepairGit(ctx, t, repo, append([]string{"-c", "user.name=Fixture", "-c", "user.email=fixture@example.test"}, args...)...)
	}
	git("fetch", "--no-tags", "--quiet", checkout, draft.FixCommit)
	git("merge", "--squash", "FETCH_HEAD")
	git("commit", "-qm", "Squash merge the comparison repair")
	merge := git("rev-parse", "HEAD")
	if merge == draft.FixCommit {
		t.Fatal("expected a distinct production merge revision")
	}
	_, err := f.store.RecordPreviewProductionMerge(ctx, state.PreviewProductionMerge{
		AppID: f.app.ID, PreviewSlug: draft.App.Slug, Repository: draft.Set.RepoFullName, Branch: "main",
		HeadSHA: draft.FixCommit, MergeSHA: merge, InstallationID: draft.Set.InstallationID, RepositoryID: 123, PRNumber: draft.Set.PRNumber,
	})
	must(err)
	must(f.store.ClosePRPreviewSet(ctx, draft.Set.InstallationID, draft.Set.RepoFullName, draft.Set.PRNumber))
	_, err = f.store.ClosePRPreview(ctx, draft.App.ID, time.Now().Add(state.PRPreviewClosedGrace))
	must(err)
	release.removePreview()
	if _, err := f.store.PRPreviewEnvironmentByRoot(ctx, draft.App.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("the private preview is still live: %v", err)
	}

	args := []string{"release", "verify-fix", "--app", f.app.Slug, "--from-comparison", comparison.ID}
	lookup := map[string]any{"app": f.app.Slug, "comparison_id": comparison.ID}
	type action struct {
		Tool      string         `json:"tool"`
		Arguments map[string]any `json:"arguments"`
	}
	read := func(want string) (previewrepro.ProductionFixRelease, *action) {
		t.Helper()
		raw, stderr, err := f.runCLI(args...)
		if err != nil && want != "failed" && want != "rollout_aborted" {
			t.Fatalf("CLI comparison production status: %s %s (%v)", raw, stderr, err)
		}
		var cli previewrepro.ProductionFixRelease
		must(json.Unmarshal(raw, &cli))
		var mcp struct {
			api.ProductionReplayDraft
			Next        *action `json:"next"`
			RolloutPlan *action `json:"rollout_plan"`
		}
		f.call("gregale_get_production_comparison_draft", lookup, &mcp)
		if cli.Status != want || cli.ComparisonID != comparison.ID || cli.MergeCommitSHA != merge ||
			mcp.Production == nil || mcp.Production.Status != want || mcp.Production.Handoff.MergeCommitSHA != merge ||
			mcp.Production.Target.FixCommitSHA != draft.FixCommit || mcp.Production.DeploymentID != cli.DeploymentID ||
			mcp.Verification == nil || mcp.Verification.HTTPStatus != 200 || mcp.Production.Target.PreviewDeploymentID != mcp.Verification.DeploymentID {
			t.Fatalf("production status wanted %s: CLI %+v, MCP %+v", want, cli, mcp)
		}
		if release.canary != nil {
			if cli.Rollout != nil && (mcp.Production.Rollout == nil || mcp.Production.Rollout.TrafficPercent != cli.Rollout.TrafficPercent ||
				mcp.Production.PromotionAttemptID != cli.PromotionAttemptID) {
				t.Fatalf("CLI and MCP rollout status disagree: %+v %+v", cli, mcp.Production)
			}
			return cli, mcp.RolloutPlan
		}
		return cli, mcp.Next
	}
	read("waiting_for_candidate")
	candidate := release.stage(merge, "main", serving, "/health")
	runtime := startPreviewRepairRuntime(ctx, t, filepath.Join(repo, productionRepairWorkload), "FIXTURE_DEPLOYMENT_ID="+candidate.ID)
	productionRuntime := runtime
	failAfterCutover := release.canary != nil && release.canary.lastOutcome != nil && release.canary.lastOutcome.failAfterCutover
	if failAfterCutover {
		release.canary.lastOutcome.workload = filepath.Join(repo, productionRepairWorkload)
	}
	if release.onComparisonFailure != nil || release.canary != nil && release.canary.fail || failAfterCutover {
		productionRuntime = startPreviewRepairRuntime(ctx, t, filepath.Join(repo, productionRepairWorkload),
			"FIXTURE_DEPLOYMENT_ID="+candidate.ID, "FIXTURE_FAIL_PRODUCTION=1")
	}
	if release.canary != nil && release.canary.healthStageNewer != nil {
		productionRuntime = startPreviewRepairRuntime(ctx, t, filepath.Join(repo, productionRepairWorkload),
			"FIXTURE_DEPLOYMENT_ID="+candidate.ID, "FIXTURE_FAIL_HEALTH_SAMPLE=1")
		release.canary.healthCandidateRuntime = productionRuntime
	}
	var stagedGETs atomic.Int32
	var decoy atomic.Bool
	decoy.Store(release.canary == nil)
	other := comparison.Baseline.DeploymentID
	olderRuntime := startPreviewRepairRuntime(ctx, t, baseline.workload, "FIXTURE_DEPLOYMENT_ID="+other)
	release.probe.Store(&productionDraftProbe{
		AppID: f.app.ID, DeploymentID: candidate.ID, Runtime: runtime, stagedGETs: &stagedGETs,
		observeServing: func(ctx context.Context, slug, path string) (routeprobe.ServingResult, error) {
			selectedRuntime, deployment, marker := productionRuntime, candidate.ID, "release-4"
			if decoy.Swap(false) {
				selectedRuntime, deployment, marker = olderRuntime, other, baseline.marker
			}
			code, body, err := fetchProductionReplayRuntime(ctx, selectedRuntime, path, deployment, marker)
			result := routeprobe.ServingResult{URL: "https://" + slug + ".gregale.app" + path, DeploymentID: deployment, HTTPStatus: code}
			if err == nil && code == http.StatusInternalServerError && failAfterCutover && release.canary.lastOutcome.investigation != nil {
				result.RequestID, err = recordProductionFailureFixture(ctx, f.store, f.app, result, path, body)
			}
			return result, err
		},
	})

	var unrelatedCanaryResponse atomic.Bool
	if release.canary != nil {
		unrelatedCanaryResponse.Store(true)
		release.canary.setProbe(comparisonFastAPIProbes{status: func(ctx context.Context, deployment, path string) (int, bool, error) {
			selectedRuntime, observed := productionRuntime, candidate.ID
			if failAfterCutover {
				selectedRuntime = runtime
			}
			if deployment == serving || deployment == candidate.ID && unrelatedCanaryResponse.Swap(false) {
				selectedRuntime, observed = release.canary.predecessorRuntime, serving
			}
			status, _, err := fetchProductionReplayRuntime(ctx, selectedRuntime, path, observed, "release-4")
			return status, observed == deployment, err
		}})
	}

	approved := func() {
		t.Helper()
		approvals, err := f.agent.ListAgentApprovals(ctx)
		must(err)
		for _, item := range approvals.Items {
			if item.Path == "/v1/deployments/"+candidate.ID+"/traffic" && item.Status == api.AgentApprovalPending {
				must(f.store.DecideAgentApproval(ctx, item.ID, true, release.accountID, "Reviewed the exact staged comparison repair"))
				return
			}
		}
		t.Fatal("no pending approval for the exact candidate")
	}
	promote := append(args, "--promote", "--yes")
	if release.canary != nil {
		promote = append(promote, "--rollout", "balanced")
	}
	raw, stderr, err := f.runCLI(promote...)
	if err == nil || !strings.Contains(string(raw)+stderr, api.CodeApprovalRequired) || stagedGETs.Load() == 0 {
		t.Fatalf("comparison CLI did not check the original GET and require approval: %s %s (%v)", raw, stderr, err)
	}
	var stalePlan string
	for _, line := range strings.Split(stderr, "\n") {
		if id, ok := strings.CutPrefix(line, "PR promotion plan "); ok {
			stalePlan = id
		}
	}
	if !api.ValidDeploymentAttemptID(stalePlan) {
		t.Fatalf("CLI did not save the reviewed plan: %s", stderr)
	}
	approved()
	timeout := 55
	_, err = f.store.UpdateApp(ctx, f.app.ID, state.UpdateAppParams{IdleTimeoutS: &timeout, SetIdleTimeout: true})
	must(err)
	raw, stderr, err = f.runCLI("release", "traffic", "promote", "--resume", stalePlan)
	if err == nil || !strings.Contains(string(raw)+stderr, api.CodeReleaseReviewChanged) {
		t.Fatalf("the stale approval could still move traffic: %s %s (%v)", raw, stderr, err)
	}
	current, err := f.admin.GetDeployment(ctx, serving)
	must(err)
	if current.TrafficPercent != 100 {
		t.Fatal("the stale approval moved production traffic")
	}

	_, next := read("awaiting_promotion")
	if next == nil || next.Tool != "gregale_plan_promotion" || next.Arguments["comparison_id"] != comparison.ID ||
		release.canary != nil && next.Arguments["rollout"] != "balanced" {
		t.Fatalf("MCP did not expose the comparison promotion: %+v", next)
	}
	var plan struct {
		ID           string `json:"plan_id"`
		DeploymentID string `json:"target_deployment_id"`
	}
	f.call(next.Tool, next.Arguments, &plan)
	if plan.DeploymentID != candidate.ID {
		t.Fatalf("MCP reviewed a different candidate: %+v", plan)
	}
	apply := map[string]any{"plan_id": plan.ID}
	pending := f.callRaw("gregale_promote_deployment", apply)
	raw, err = json.Marshal(pending.StructuredContent)
	must(err)
	if !pending.IsError || !strings.Contains(string(raw), api.CodeApprovalRequired) {
		t.Fatalf("the new plan did not ask for approval: %s", raw)
	}
	approved()
	release.interrupt()
	if result := f.callRaw("gregale_promote_deployment", apply); !result.IsError || !release.restore() || release.canary == nil && !decoy.Load() {
		t.Fatalf("the cutover was not interrupted before a production response: %+v", result)
	}
	f.reconnect()
	if release.canary != nil {
		testComparisonCanaryOutcome(ctx, t, f, release, candidate.ID, serving, &unrelatedCanaryResponse, func(status string) previewrepro.ProductionFixRelease {
			view, _ := read(status)
			return view
		})
		return
	}
	accepted, _ := read("verification_pending")
	if accepted.DeploymentID != candidate.ID || !api.ValidDeploymentAttemptID(accepted.PromotionAttemptID) || accepted.Verification != nil {
		t.Fatalf("the comparison ID did not recover the accepted promotion: %+v", accepted)
	}
	release.runVerifier()
	read("verification_pending")
	if decoy.Load() {
		t.Fatal("the verifier did not observe the HTTP 200 attributed to a different release")
	}
	release.releaseLease(accepted.PromotionAttemptID)
	release.runVerifier()
	if release.onComparisonFailure != nil {
		failed, next := read("failed")
		if failed.Verification == nil || failed.Verification.HTTPStatus != 500 || failed.Verification.ObservedDeploymentID != candidate.ID ||
			failed.Verification.ExpectedDeploymentID != candidate.ID || failed.Verification.ProductionVerificationPath() != "/catalog" ||
			!failed.RollbackAvailable || next == nil || next.Tool != "gregale_plan_rollback" || next.Arguments["comparison_id"] != comparison.ID {
			t.Fatalf("the comparison's attributed failure did not offer a checked rollback: %+v %+v", failed, next)
		}
		t.Logf("Comparison %s recorded GET /catalog HTTP 500 from its exact promoted repair %s.", comparison.ID, candidate.ID)
		release.onComparisonFailure(comparison.ID, accepted.PromotionAttemptID, candidate)
		done, next := read("failed")
		if done.RollbackAvailable || next != nil && next.Tool == "gregale_plan_rollback" {
			t.Fatalf("comparison still offered a new rollback after a different release took traffic: %+v %+v", done, next)
		}
		return
	}
	verified, _ := read("verified")
	proof := verified.Verification
	if verified.PromotionAttemptID != accepted.PromotionAttemptID || proof == nil || proof.HTTPStatus != 200 ||
		proof.ProductionVerificationPath() != "/catalog" || proof.ObservedDeploymentID != candidate.ID ||
		proof.ExpectedDeploymentID != candidate.ID {
		t.Fatalf("production verification did not prove the exact promoted release: %+v", verified)
	}
	t.Logf("After preview retirement and a stale approval refusal, comparison %s recovered accepted promotion %s. An HTTP 200 from %s was refused, then GET /catalog returned HTTP 200 from the exact promoted release %s.", comparison.ID, accepted.PromotionAttemptID, other, candidate.ID)
}
