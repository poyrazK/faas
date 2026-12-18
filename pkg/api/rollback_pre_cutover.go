package api

import "time"

const rollbackProbePathBudget = RouteHealthProbeRequestTimeout + 2*time.Second

// RollbackProbeRoundTimeout reserves a request budget for each configured path.
func RollbackProbeRoundTimeout(paths int) time.Duration {
	return time.Duration(min(ReleaseProbePathsMax, max(1, paths))) * rollbackProbePathBudget
}

const RollbackPreparedEvidenceWindow = ReleaseProbePathsMax*rollbackProbePathBudget + 10*time.Second

// RollbackPreCutoverHealth records the check of a prepared deployment before
// customer traffic moves. It is independent of the subsequent production run.
type RollbackPreCutoverHealth struct {
	Status    string                `json:"status"`
	StartedAt *time.Time            `json:"started_at,omitempty"`
	CheckedAt *time.Time            `json:"checked_at,omitempty"`
	Probes    []DatabaseSwitchProbe `json:"probes,omitempty"`
}

// PassedPreCutover checks the recorded evidence. The store also enforces
// freshness and validates the serving pair under the cutover lock.
func (r RollbackOperation) PassedPreCutover() bool {
	h := r.PreCutoverHealth
	return h != nil && h.Status == "passed" && h.StartedAt != nil && h.CheckedAt != nil &&
		!h.StartedAt.Before(r.CreatedAt) && !h.CheckedAt.Before(*h.StartedAt) &&
		(r.CompletedAt == nil || !h.CheckedAt.After(*r.CompletedAt)) &&
		r.verifiedRollbackPaths(h.Probes, *h.StartedAt, *h.CheckedAt)
}

func (r RollbackOperation) verifiedRollbackPaths(probes []DatabaseSwitchProbe, start, end time.Time) bool {
	if len(r.VerificationPaths) == 0 || ValidateReleaseProbePaths(r.VerificationPaths) != nil || len(probes) != len(r.VerificationPaths) {
		return false
	}
	for i, p := range probes {
		proof := PromotionServingVerification{ExpectedDeploymentID: r.TargetDeploymentID, ObservedDeploymentID: p.ObservedDeploymentID, HTTPStatus: p.HTTPStatus}
		if p.Path != r.VerificationPaths[i] || p.Status != PromotionServingVerified || p.CheckedAt.Before(start) || p.CheckedAt.After(end) || !proof.VerifiesExpectedDeployment() {
			return false
		}
	}
	return true
}
