//go:build !no_pg

package apidserver

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/canary"
	"github.com/onebox-faas/faas/pkg/comparisonabort"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProductionReplayComparisonHealthFastAPI(t *testing.T) {
	testPreviewProductionHandoffFastAPI(t, true, false, previewProductionReplayComparisonHealth)
}

func testComparisonCanaryHealthEvidence(ctx context.Context, t *testing.T, f productionDiagnosisFixture, release productionRepairReleaseFixture,
	accepted previewrepro.ProductionFixRelease, read func(string) previewrepro.ProductionFixRelease) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	candidate, predecessor := accepted.DeploymentID, accepted.Rollout.PredecessorDeploymentID
	initial := accepted.Rollout.Health
	if initial == nil || initial.Status != api.ComparisonCanaryHealthPending || initial.Observation != nil {
		t.Fatalf("an unobserved canary was given health evidence: %+v", initial)
	}
	deployment, err := f.admin.GetDeployment(ctx, candidate)
	must(err)
	if deployment.CanaryStepStartedAt == nil {
		t.Fatal("the accepted canary did not record its stage start")
	}
	since := *deployment.CanaryStepStartedAt
	sample := func(runtime, id string, wantStatus int) *api.RolloutDecisionSample {
		t.Helper()
		start := time.Now()
		code, _, err := fetchProductionReplayRuntime(ctx, runtime, "/health-sample", id, "release-4")
		must(err)
		if code != wantStatus {
			t.Fatalf("GET /health-sample on %s returned HTTP %d, wanted %d", id, code, wantStatus)
		}
		result := &api.RolloutDecisionSample{Requests: 1, P95LatencyMS: time.Since(start).Seconds() * 1000, ProbeRequests: 1}
		if code >= http.StatusInternalServerError {
			result.ServerErrors = 1
		}
		return result
	}
	candidateSample := sample(release.canary.healthCandidateRuntime, candidate, http.StatusInternalServerError)
	predecessorSample := sample(release.canary.predecessorRuntime, predecessor, http.StatusOK)
	verdict := canary.EvaluateCircuitBreaker(canary.CircuitBreakerObservation{
		HasStable: true, StableDeploymentID: predecessor, OOMSignalAvailable: true, LivenessSignalAvailable: true,
		Candidate: canary.HealthWindow{Requests: candidateSample.Requests, ServerErrors: candidateSample.ServerErrors, ProbeRequests: candidateSample.ProbeRequests},
		Stable:    canary.HealthWindow{Requests: predecessorSample.Requests, ServerErrors: predecessorSample.ServerErrors, ProbeRequests: predecessorSample.ProbeRequests},
	})
	if verdict.Action != canary.CircuitBreakerHold {
		t.Fatalf("expected the rollout policy to wait for more observations: %+v", verdict)
	}
	recordAt := time.Now().UTC()
	decision := api.RolloutDecision{
		Kind: api.RolloutDecisionHold, Rule: api.RolloutRuleHoldInsufficient, Summary: verdict.Reason,
		Step: 0, TrafficPercent: 1, StableDeploymentID: predecessor, Candidate: candidateSample, Stable: predecessorSample,
		WindowStart: since.Format(time.RFC3339Nano), WindowEnd: recordAt.Format(time.RFC3339Nano), DecidedAt: recordAt.Format(time.RFC3339Nano),
	}
	wire, err := json.Marshal(decision)
	must(err)
	must(decision.Validate())
	// Persist the observations through the same state entry point APID uses
	// for meterd. The loopback test drives the HTTP fixture directly.
	recorded, auditID, err := f.store.RecordRolloutHold(ctx, state.RolloutHoldParams{
		DeploymentID: candidate, ExpectedStep: 0, Rule: decision.Rule, Decision: wire, Actor: "meterd:canary", At: recordAt,
	})
	must(err)
	if !recorded || auditID <= 0 {
		t.Fatal("the native rollout decision was not retained")
	}

	lookup := map[string]any{"app": f.app.Slug, "comparison_id": accepted.ComparisonID}
	var draft struct {
		api.ProductionReplayDraft
		AbortPlan *struct {
			Tool      string         `json:"tool"`
			Arguments map[string]any `json:"arguments"`
		} `json:"abort_plan"`
	}
	live := read("rolling_out")
	f.call("gregale_get_production_comparison_draft", lookup, &draft)
	health := live.Rollout.Health
	if health == nil || health.Status != api.ComparisonCanaryHealthCurrent || health.HoldRule != decision.Rule ||
		health.SampleStatus != "insufficient" || health.ObservedTrafficPercent == nil || *health.ObservedTrafficPercent != 50 ||
		health.CandidateDeploymentID != candidate || health.PredecessorDeploymentID != predecessor ||
		!reflect.DeepEqual(health.Observation, &decision) || !reflect.DeepEqual(draft.Production.Rollout.Health, health) ||
		live.Rollout.Check.Candidate.HTTPStatus != http.StatusOK || live.Rollout.Check.Predecessor.HTTPStatus != http.StatusOK {
		t.Fatalf("CLI and MCP lost the canary observation or the original GET proof: %+v, %+v", health, draft.Production.Rollout)
	}
	if draft.AbortPlan == nil {
		t.Fatal("the comparison status did not offer an abort review")
	}
	var plan struct {
		Review comparisonabort.Review `json:"comparison_abort"`
	}
	f.call(draft.AbortPlan.Tool, draft.AbortPlan.Arguments, &plan)
	if !reflect.DeepEqual(plan.Review.Health, health) {
		t.Fatalf("the hosted abort review used different evidence: %+v", plan.Review.Health)
	}
	_, stderr, err := f.runCLI("rollouts", "recover", f.app.Slug, "--action", "abort", "--from-comparison", accepted.ComparisonID)
	if err == nil || !strings.Contains(stderr, "observed 50.0%") || !strings.Contains(stderr, candidate+" · 1 requests · 1 5xx") ||
		!strings.Contains(stderr, "synthetic probes") || !strings.Contains(stderr, "Insufficient request samples") {
		t.Fatalf("the CLI abort review omitted the health context: %s (%v)", stderr, err)
	}

	advanced, err := f.admin.AdvanceCanary(ctx, candidate, 0)
	must(err)
	if advanced.Deployment.TrafficPercent != 10 {
		t.Fatalf("canary did not reach its next stage: %+v", advanced.Deployment)
	}
	stale := read("rolling_out").Rollout.Health
	if stale == nil || stale.Status != api.ComparisonCanaryHealthStale || stale.HoldRule != "" || stale.ObservationAuditID != health.ObservationAuditID {
		t.Fatalf("the prior stage's health evidence was shown as current: %+v", stale)
	}
	for _, step := range []int{1, 2} {
		_, err = f.admin.AdvanceCanary(ctx, candidate, step)
		must(err)
	}
	release.releaseLease(accepted.PromotionAttemptID)
	release.runVerifier()
	read("verified")
	newer := release.canary.healthStageNewer(candidate)
	_, err = f.admin.PatchDeploymentTrafficIfServing(ctx, newer.ID, 100, candidate)
	must(err)
	f.reconnect()
	history := read("verified")
	draft = struct {
		api.ProductionReplayDraft
		AbortPlan *struct {
			Tool      string         `json:"tool"`
			Arguments map[string]any `json:"arguments"`
		} `json:"abort_plan"`
	}{}
	f.call("gregale_get_production_comparison_draft", lookup, &draft)
	wantHistory := *health
	wantHistory.Status, wantHistory.HoldRule = api.ComparisonCanaryHealthHistorical, ""
	if !reflect.DeepEqual(history.Rollout.Health, &wantHistory) || !reflect.DeepEqual(draft.Production.Rollout.Health, &wantHistory) ||
		history.CurrentTraffic == nil || soleReleaseEvidenceTarget(history.CurrentTraffic) != newer.ID || draft.AbortPlan != nil {
		t.Fatalf("the retained observation followed new production traffic: %+v; current traffic %+v", history.Rollout.Health, history.CurrentTraffic)
	}
	t.Logf("GET /catalog passed on both exact releases. Canary %s returned HTTP 500 on /health-sample. CLI and MCP recovered audit %s and its original window after %s took 100%% traffic.", candidate, health.ObservationAuditID, newer.ID)
}
