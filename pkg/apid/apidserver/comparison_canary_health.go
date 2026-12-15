package apidserver

import (
	"encoding/json"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func comparisonCanaryHealth(d state.Deployment, receipt api.DeploymentPromotionReceipt, traffic *api.ReleaseTrafficSnapshot,
	audit []state.DeploymentAudit, now time.Time) *api.ComparisonCanaryHealth {
	predecessor := receipt.ExpectedServingDeploymentID
	if !api.ValidDeploymentResponseCheckID(predecessor) || sameReleaseEvidenceID(d.ID, predecessor) ||
		!sameReleaseEvidenceID(d.ID, receipt.DeploymentID) || receipt.AcceptedAt.IsZero() {
		return nil
	}
	var stage struct {
		AttemptID string `json:"comparison_canary_attempt"`
	}
	_ = json.Unmarshal(d.StageState, &stage)
	if stage.AttemptID != "" && stage.AttemptID != receipt.AttemptID {
		return nil
	}
	startedAt := receipt.AcceptedAt
	// The store stamps the first canary stage before inserting the receipt
	// in the same transaction. Use that earlier bound for this exact attempt.
	if d.RolloutStartedAt != nil && stage.AttemptID != "" && d.RolloutStartedAt.Before(startedAt) {
		startedAt = *d.RolloutStartedAt
	}
	health := &api.ComparisonCanaryHealth{CandidateDeploymentID: d.ID, PredecessorDeploymentID: predecessor,
		Status: api.ComparisonCanaryHealthPending}
	active := d.Status == state.DeployLive && (d.RolloutState == "rolling_out" || d.RolloutState == "pending")
	pairCurrent := active && comparisonCanaryTrafficMatches(traffic, d, predecessor)
	if !active || traffic != nil && !pairCurrent {
		health.Status = api.ComparisonCanaryHealthHistorical
	}
	// Audit rows arrive newest first. Keep the current hold and the newest
	// attributable sample independently, since a hold can have no samples.
	for _, row := range audit {
		decision := comparisonHealthDecision(row, d, receipt.AcceptedAt)
		if decision == nil || decision.StableDeploymentID != "" && !sameReleaseEvidenceID(decision.StableDeploymentID, predecessor) {
			continue
		}
		decidedAt, _ := time.Parse(time.RFC3339Nano, decision.DecidedAt)
		currentStage := pairCurrent && decision.Step == d.CanaryStep && decision.TrafficPercent == d.TrafficPercent &&
			(d.CanaryStepStartedAt == nil || !decidedAt.Before(*d.CanaryStepStartedAt)) && !decidedAt.After(now)
		if currentStage && health.HoldRule == "" && decision.Kind == api.RolloutDecisionHold {
			health.HoldRule = decision.Rule
		}
		if health.Observation != nil || !sameReleaseEvidenceID(decision.StableDeploymentID, predecessor) ||
			decision.Candidate == nil || decision.Stable == nil {
			continue
		}
		start, _ := time.Parse(time.RFC3339Nano, decision.WindowStart)
		end, _ := time.Parse(time.RFC3339Nano, decision.WindowEnd)
		if start.Before(startedAt) || !end.After(start) || end.After(decidedAt) ||
			d.RolloutCompletedAt != nil && end.After(*d.RolloutCompletedAt) ||
			d.RolloutAbortedAt != nil && end.After(*d.RolloutAbortedAt) {
			continue
		}
		health.Observation = decision
		health.ObservationAuditID = strconv.FormatInt(row.ID, 10)
		health.SampleStatus = "observed"
		candidate, stable := decision.Candidate.Requests, decision.Stable.Requests
		if candidate > 0 || stable > 0 {
			share := 100 * float64(candidate) / (float64(candidate) + float64(stable))
			health.ObservedTrafficPercent = &share
		}
		if decision.Rule == api.RolloutRuleHoldInsufficient || candidate == 0 || stable == 0 {
			health.SampleStatus = "insufficient"
		}
		if health.Status != api.ComparisonCanaryHealthHistorical {
			health.Status = api.ComparisonCanaryHealthStale
			if currentStage && now.Sub(end) <= api.RolloutHoldRefreshInterval &&
				(d.CanaryStepStartedAt == nil || !start.Before(*d.CanaryStepStartedAt)) {
				health.Status = api.ComparisonCanaryHealthCurrent
			}
		}
	}
	return health
}

func comparisonHealthDecision(row state.DeploymentAudit, d state.Deployment, accepted time.Time) *api.RolloutDecision {
	switch row.Kind {
	case state.DeployRolloutHeld, state.DeployCanaryStepAdvanced, state.DeployRolloutCompleted, state.DeployRolledBack, state.DeployRolloutAborted:
	default:
		return nil
	}
	if !sameReleaseEvidenceID(row.DeploymentID.String(), d.ID) || row.At.Before(accepted) {
		return nil
	}
	var data struct {
		Decision *api.RolloutDecision `json:"decision"`
	}
	if json.Unmarshal(row.Data, &data) != nil || data.Decision == nil || data.Decision.Validate() != nil {
		return nil
	}
	decision := data.Decision
	at, _ := time.Parse(time.RFC3339Nano, decision.DecidedAt)
	if decision.Step >= d.CanaryTotalSteps || decision.TrafficPercent <= 0 || decision.TrafficPercent >= 100 ||
		at.Before(accepted) || api.PostReleaseRolloutRule(decision.Rule) {
		return nil
	}
	return decision
}

func comparisonCanaryTrafficMatches(traffic *api.ReleaseTrafficSnapshot, d state.Deployment, predecessor string) bool {
	if traffic == nil || len(traffic.Deployments) != 2 || d.TrafficPercent <= 0 || d.TrafficPercent >= 100 {
		return false
	}
	var candidateMatches, predecessorMatches bool
	for _, deployment := range traffic.Deployments {
		switch {
		case sameReleaseEvidenceID(deployment.DeploymentID, d.ID):
			candidateMatches = deployment.TrafficPercent == d.TrafficPercent
		case sameReleaseEvidenceID(deployment.DeploymentID, predecessor):
			predecessorMatches = deployment.TrafficPercent == 100-d.TrafficPercent
		}
	}
	return candidateMatches && predecessorMatches
}
