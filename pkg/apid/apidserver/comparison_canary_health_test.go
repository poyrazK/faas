package apidserver

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestComparisonCanaryHealthIgnoresOtherPairsAndAgesProbeEvidence(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	started := now.Add(-time.Minute)
	candidate, predecessor, unrelated := uuid.New(), uuid.NewString(), uuid.NewString()
	d := state.Deployment{
		ID: candidate.String(), Status: state.DeployLive, RolloutState: "rolling_out", CanaryTotalSteps: 4,
		CanaryStepStartedAt: &started, RolloutStartedAt: &started, TrafficPercent: 1,
		StageState: json.RawMessage(`{"comparison_canary_attempt":"fixture-attempt"}`),
	}
	receipt := api.DeploymentPromotionReceipt{DeploymentID: d.ID, ExpectedServingDeploymentID: predecessor, AcceptedAt: started.Add(time.Millisecond), AttemptID: "fixture-attempt"}
	traffic := &api.ReleaseTrafficSnapshot{ObservedAt: now, Deployments: []api.ReleaseTrafficDeployment{
		{DeploymentID: d.ID, TrafficPercent: 1}, {DeploymentID: predecessor, TrafficPercent: 99},
	}}
	record := func(id int64, at time.Time, stable string) state.DeploymentAudit {
		t.Helper()
		decision := api.RolloutDecision{
			Kind: api.RolloutDecisionHold, Rule: api.RolloutRuleHoldInsufficient, StableDeploymentID: stable, TrafficPercent: 1,
			DecidedAt: at.Format(time.RFC3339Nano), WindowStart: started.Format(time.RFC3339Nano), WindowEnd: at.Format(time.RFC3339Nano),
			Candidate: &api.RolloutDecisionSample{ProbeRequests: 20}, Stable: &api.RolloutDecisionSample{ProbeRequests: 20},
		}
		encoded, err := json.Marshal(map[string]any{"decision": decision})
		if err != nil {
			t.Fatal(err)
		}
		return state.DeploymentAudit{ID: id, DeploymentID: candidate, At: at, Kind: state.DeployRolloutHeld, Data: encoded}
	}
	audit := []state.DeploymentAudit{record(2, now, unrelated), record(1, now.Add(-time.Second), predecessor)}
	health := comparisonCanaryHealth(d, receipt, traffic, audit, now)
	if health == nil || health.Status != api.ComparisonCanaryHealthCurrent || health.ObservationAuditID != "1" ||
		health.ObservedTrafficPercent != nil || health.SampleStatus != "insufficient" {
		t.Fatalf("an unrelated or probe-only sample was counted as production traffic: %+v", health)
	}
	later := now.Add(api.RolloutHoldRefreshInterval)
	health = comparisonCanaryHealth(d, receipt, traffic, audit, later)
	if health == nil || health.Status != api.ComparisonCanaryHealthStale || health.ObservationAuditID != "1" {
		t.Fatalf("the old observation was presented as fresh: %+v", health)
	}
}
