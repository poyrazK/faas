package deploymentrebuild

import "github.com/onebox-faas/faas/pkg/api"

const RollbackReview = "review"

// Rollback separates the checked routing operation from the stored response of
// the restored release. TrafficPercent describes the predecessor now.
type Rollback struct {
	OperationID    string                            `json:"operation_id,omitempty"`
	Status         string                            `json:"status"`
	FailedID       string                            `json:"failed_deployment_id"`
	TargetID       string                            `json:"target_deployment_id"`
	AttemptID      string                            `json:"promotion_attempt_id"`
	Path           string                            `json:"path"`
	HTTPStatus     int                               `json:"failed_http_status"`
	TrafficPercent int                               `json:"traffic_percent"`
	Verification   *api.PromotionServingVerification `json:"verification,omitempty"`
}

func (r Rollback) Command(app string) string {
	if r.OperationID == "" {
		return "gregale release rollback --app " + app + " --from-promotion " + r.AttemptID
	}
	return "gregale release rollback status " + app + " --operation " + r.OperationID + " --wait"
}

func readRollback(out Watch, evidence *api.ReleaseEvidence, serving string, failure ProductionFailure) *Rollback {
	p := evidence.Promotion
	path := failure.Path
	view := Rollback{FailedID: out.DeploymentID, TargetID: out.PredecessorID, AttemptID: p.AttemptID,
		Path: path, HTTPStatus: failure.HTTPStatus}
	for _, d := range evidence.CurrentTraffic.Deployments {
		if d.DeploymentID == view.TargetID {
			view.TrafficPercent = d.TrafficPercent
			break
		}
	}
	if op := p.Rollback; op != nil {
		if !api.ValidDeploymentResponseCheckID(op.ID) || op.AppID != evidence.AppID || op.Scope != api.DefaultEnvScope ||
			op.CurrentDeploymentID != view.FailedID || op.TargetDeploymentID != view.TargetID ||
			op.PromotionAttemptID != view.AttemptID || op.VerificationPath != path || op.RestoreLastPassing ||
			op.ComparisonID != "" || op.Service {
			return nil
		}
		view.OperationID, view.Status = op.ID, op.Status
		if proof := op.ServingVerification; op.Status == "complete" && proof != nil && proof.MatchesExpectedDeployment(view.TargetID) &&
			(proof.Status != api.PromotionServingVerified || proof.VerifiesExpectedDeployment() &&
				proof.ProductionVerificationPath() == path && op.CompletedAt != nil && !proof.CheckedAt.Before(*op.CompletedAt)) {
			view.Verification = proof
		}
		return &view
	}
	a := evidence.NextAction
	if serving != view.FailedID || a == nil || a.Kind != api.ReleaseActionReviewRollback ||
		a.TargetDeploymentID != view.TargetID || a.ExpectedCurrentDeploymentID != view.FailedID {
		return nil
	}
	view.Status = RollbackReview
	return &view
}
