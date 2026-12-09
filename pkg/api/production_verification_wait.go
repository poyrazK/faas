package api

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

const ConditionProductionVerified = "ProductionVerified"

// ProductionVerificationTarget pins the release and optionally an already
// observed promotion attempt. App and AppID constrain the lookup when supplied.
type ProductionVerificationTarget struct {
	DeploymentID       string
	App                string
	AppID              string
	PromotionAttemptID string
}

type ProductionVerificationWaitResult struct {
	DeploymentID        string                        `json:"deployment_id"`
	PromotionAttemptID  string                        `json:"promotion_attempt_id,omitempty"`
	Status              string                        `json:"status"`
	TimedOut            bool                          `json:"timed_out"`
	ServingVerification *PromotionServingVerification `json:"serving_verification,omitempty"`
	CurrentTraffic      *ReleaseTrafficSnapshot       `json:"current_traffic,omitempty"`
}

// WaitForProductionVerification only reads the release timeline. A context
// deadline returns the last observation so another caller can resume its pin.
func (c *Client) WaitForProductionVerification(ctx context.Context, target ProductionVerificationTarget) (ProductionVerificationWaitResult, error) {
	deployment, err := uuid.Parse(target.DeploymentID)
	if err != nil || deployment == uuid.Nil || target.PromotionAttemptID != "" && !ValidDeploymentAttemptID(target.PromotionAttemptID) {
		return ProductionVerificationWaitResult{}, errors.New("an exact deployment UUID and a valid promotion attempt, if supplied, are required")
	}
	result := ProductionVerificationWaitResult{
		DeploymentID: deployment.String(), PromotionAttemptID: target.PromotionAttemptID, Status: PromotionServingPending,
	}
	for ctx.Err() == nil {
		timeline, err := c.GetReleaseTimeline(ctx, result.DeploymentID)
		if ctx.Err() != nil {
			break
		}
		if err == nil {
			if err := result.observeTimeline(target, timeline); err != nil {
				return result, err
			}
			if result.Status != PromotionServingPending {
				return result, nil
			}
		} else if !TransientReadError(err) {
			return result, err
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		result.TimedOut = true
		return result, nil
	}
	return result, ctx.Err()
}

func (r *ProductionVerificationWaitResult) observeTimeline(target ProductionVerificationTarget, timeline ReleaseTimeline) error {
	if !sameProductionVerificationDeployment(r.DeploymentID, timeline.DeploymentID) ||
		target.App != "" && target.App != timeline.App {
		return errors.New("release timeline does not identify the selected deployment and app")
	}
	e := timeline.Evidence
	if e != nil && (e.App != timeline.App || e.AppID == "" || target.AppID != "" && e.AppID != target.AppID) {
		return errors.New("release evidence does not identify the selected app")
	}
	if e == nil || timeline.Scope != "" && timeline.Scope != DefaultEnvScope {
		r.Status = PromotionServingUnavailable
		return nil
	}
	r.CurrentTraffic = e.CurrentTraffic
	p := e.Promotion
	if p == nil {
		switch timeline.Phase {
		case ReleasePhaseSuperseded, ReleasePhaseRolledBack:
			r.Status = PromotionServingSuperseded
		case ReleasePhaseFailed, ReleasePhaseCancelled:
			r.Status = PromotionServingFailed
		}
		return nil
	}
	if !ValidDeploymentAttemptID(p.AttemptID) || p.AcceptedAt.IsZero() {
		return errors.New("release timeline has an invalid promotion receipt")
	}
	if r.PromotionAttemptID != "" && r.PromotionAttemptID != p.AttemptID {
		r.Status = PromotionServingSuperseded
		return nil
	}
	r.PromotionAttemptID = p.AttemptID
	traffic := e.CurrentTraffic
	trafficObserved := traffic != nil && !traffic.ObservedAt.Before(p.AcceptedAt)
	r.ServingVerification = nil
	if p.Verification != nil {
		proof := p.Verification.Production
		if proof != nil && proof.MatchesExpectedDeployment(r.DeploymentID) && !proof.CheckedAt.Before(p.AcceptedAt) {
			switch proof.Status {
			case PromotionServingFailed:
				if proof.MatchesExpectedDeployment(proof.ObservedDeploymentID) && proof.HTTPStatus >= 300 && proof.HTTPStatus <= 599 {
					r.ServingVerification, r.Status = proof, PromotionServingFailed
				}
			case PromotionServingVerified:
				if proof.VerifiesExpectedDeployment() && proof.ProductionVerificationPath() != "" {
					r.ServingVerification = proof
					if trafficObserved && !traffic.ObservedAt.Before(proof.CheckedAt) {
						r.Status = PromotionServingVerified
					}
				}
			case PromotionServingPending:
				r.ServingVerification = proof
			case PromotionServingSuperseded, PromotionServingUnavailable:
				r.ServingVerification, r.Status = proof, proof.Status
			}
		}
	}
	if trafficObserved && (len(traffic.Deployments) != 1 || traffic.Deployments[0].TrafficPercent != 100 ||
		!sameProductionVerificationDeployment(traffic.Deployments[0].DeploymentID, r.DeploymentID)) {
		r.Status = PromotionServingSuperseded
	}
	return nil
}

func sameProductionVerificationDeployment(left, right string) bool {
	a, err := uuid.Parse(left)
	b, otherErr := uuid.Parse(right)
	return err == nil && otherErr == nil && a != uuid.Nil && a == b
}
