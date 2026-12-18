package deploymentrebuild

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const PromotionReady = "ready"

// Promotion is the guarded handoff or retained production proof for the exact
// rebuilt deployment. Its traffic percentage is current, not the rebuild's
// original zero-traffic intent.
type Promotion struct {
	Status                  string                            `json:"status"`
	DeploymentID            string                            `json:"deployment_id"`
	PredecessorDeploymentID string                            `json:"predecessor_deployment_id"`
	TrafficPercent          int                               `json:"traffic_percent"`
	ProposedTrafficPercent  int                               `json:"proposed_traffic_percent,omitempty"`
	AttemptID               string                            `json:"attempt_id,omitempty"`
	Verification            *api.PromotionServingVerification `json:"verification,omitempty"`
	Failure                 *ProductionFailure                `json:"failure,omitempty"`
	Rollback                *Rollback                         `json:"rollback,omitempty"`
	NextAction              *api.ReleaseNextAction            `json:"-"`
	AcceptedAt              time.Time                         `json:"-"`
}

// ProductionFailure retains the original response independently of current
// traffic. The request ID is read through the diagnostic surface.
type ProductionFailure struct {
	Path       string `json:"path"`
	HTTPStatus int    `json:"http_status"`
	HasRequest bool   `json:"request_captured"`
}

func (p Promotion) DiagnosisCommand(app string) string {
	if p.Failure == nil || !p.Failure.HasRequest || !api.ValidAppSlug(app) || !api.ValidDeploymentAttemptID(p.AttemptID) {
		return ""
	}
	return "gregale release diagnose --app " + app + " --from-promotion " + p.AttemptID
}

func (p Promotion) Command(app string) string {
	if p.Status == PromotionReady {
		return "gregale release traffic promote --app " + app + " --release " + p.DeploymentID +
			" --if-serving " + p.PredecessorDeploymentID + " --verify-production"
	}
	if p.Status == api.PromotionServingPending || p.Status == api.PromotionServingUnavailable {
		return "gregale release traffic verify --app " + app + " --attempt " + p.AttemptID
	}
	return ""
}

func readPromotion(ctx context.Context, client *api.Client, out Watch, evidence *api.ReleaseEvidence) *Promotion {
	traffic := evidence.CurrentTraffic
	if traffic == nil || !api.ValidDeploymentResponseCheckID(out.PredecessorID) {
		return nil
	}
	serving := ""
	if len(traffic.Deployments) == 1 && traffic.Deployments[0].TrafficPercent == 100 {
		serving = traffic.Deployments[0].DeploymentID
	}
	view := Promotion{DeploymentID: out.DeploymentID, PredecessorDeploymentID: out.PredecessorID}
	if p := evidence.Promotion; p != nil {
		if !api.ValidDeploymentAttemptID(p.AttemptID) || p.AcceptedAt.IsZero() || p.PredecessorDeploymentID != out.PredecessorID {
			return nil
		}
		view.AttemptID, view.Status, view.AcceptedAt = p.AttemptID, api.PromotionServingSuperseded, p.AcceptedAt
		if path := p.RollbackVerificationPath(out.DeploymentID); path != "" && path == out.ProbePath {
			proof := p.Verification.Production
			view.Failure = &ProductionFailure{Path: path, HTTPStatus: proof.HTTPStatus,
				HasRequest: api.ValidPromotionServingRequestID(proof.RequestID)}
			view.Rollback = readRollback(out, evidence, serving, *view.Failure)
		}
		for _, release := range traffic.Deployments {
			if release.DeploymentID == out.DeploymentID {
				view.TrafficPercent = release.TrafficPercent
				break
			}
		}
		if serving != out.DeploymentID {
			return &view
		}
		view.Status = api.PromotionServingPending
		if p.Verification != nil && p.Verification.Production != nil {
			proof := p.Verification.Production
			if !proof.MatchesExpectedDeployment(out.DeploymentID) ||
				(proof.Status == api.PromotionServingVerified && (!proof.VerifiesExpectedDeployment() ||
					proof.ProductionVerificationPath() != out.ProbePath || proof.CheckedAt.Before(p.AcceptedAt))) {
				view.Status = api.PromotionServingUnavailable
				return &view
			}
			view.Status, view.Verification = proof.Status, proof
		}
		if a := evidence.NextAction; a != nil && a.Kind == api.ReleaseActionResumeVerification {
			view.NextAction = a
		}
		if view.Rollback != nil && view.Rollback.Status == RollbackReview {
			view.NextAction = evidence.NextAction
		}
		return &view
	}
	action := evidence.NextAction
	if out.Observation.Phase != "verified" || action == nil || action.Kind != api.ReleaseActionReviewPromotion ||
		action.TargetDeploymentID != out.DeploymentID || action.ExpectedCurrentDeploymentID != out.PredecessorID ||
		serving != out.PredecessorID {
		return nil
	}
	app, err := client.GetApp(ctx, out.App)
	if err != nil || app.ID != evidence.AppID || app.Slug != out.App || !app.SupportsProductionServingVerification() {
		return nil
	}
	view.Status, view.ProposedTrafficPercent, view.NextAction = PromotionReady, 100, action
	return &view
}
