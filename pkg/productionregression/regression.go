package productionregression

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const maxPredecessors = 20

type timelineReader interface {
	GetReleaseTimeline(context.Context, string) (api.ReleaseTimeline, error)
}

type Observation struct {
	DeploymentID string    `json:"deployment_id"`
	AttemptID    string    `json:"promotion_attempt_id"`
	HTTPStatus   int       `json:"http_status"`
	CheckedAt    time.Time `json:"checked_at"`
}

type Gap struct {
	DeploymentID string `json:"deployment_id,omitempty"`
	Reason       string `json:"reason"`
}

type ReleaseDiff struct {
	FromDeploymentID string `json:"from_deployment_id"`
	ToDeploymentID   string `json:"to_deployment_id"`
	APIPath          string `json:"api_path"`
	Command          string `json:"command"`
}

type Result struct {
	Outcome                 string       `json:"outcome"`
	CheckPath               string       `json:"check_path,omitempty"`
	SelectedFailure         Observation  `json:"selected_failure"`
	EarliestObservedFailure Observation  `json:"earliest_observed_failure"`
	LastPassing             *Observation `json:"last_passing,omitempty"`
	FirstFailing            *Observation `json:"first_failing,omitempty"`
	Gap                     *Gap         `json:"gap,omitempty"`
	ReleaseDiff             *ReleaseDiff `json:"release_diff,omitempty"`
}

// Find walks the guarded production predecessors of an already validated
// failed promotion. Only adjacent, comparable observations confirm a boundary.
func Find(ctx context.Context, reader timelineReader, app string, receipt api.DeploymentPromotionReceipt, proof api.PromotionServingVerification) Result {
	return FindRetained(ctx, receipt, proof, func(ctx context.Context, id string) (*api.ReleasePromotionEvidence, error) {
		timeline, err := reader.GetReleaseTimeline(ctx, id)
		if err != nil {
			return nil, err
		}
		actual, idErr := uuid.Parse(timeline.DeploymentID)
		if idErr != nil || actual.String() != id || timeline.App != app ||
			(timeline.Scope != "" && timeline.Scope != api.DefaultEnvScope) ||
			timeline.Evidence == nil || timeline.Evidence.App != app || timeline.Evidence.AppID != receipt.AppID {
			return nil, errors.New("release timeline does not match the production predecessor")
		}
		return timeline.Evidence.Promotion, nil
	})
}

// FindRetained compares authorized default-scope receipts from the same app.
// The reader returns nil for a release with no promotion receipt.
func FindRetained(ctx context.Context, receipt api.DeploymentPromotionReceipt, proof api.PromotionServingVerification, read func(context.Context, string) (*api.ReleasePromotionEvidence, error)) Result {
	selected := observe(receipt.DeploymentID, receipt.AttemptID, proof)
	result := Result{Outcome: "inconclusive", CheckPath: proof.ProductionVerificationPath(),
		SelectedFailure: selected, EarliestObservedFailure: selected}
	if result.CheckPath == "" || proof.CheckedAt.Before(receipt.AcceptedAt) {
		result.recordGap(receipt.DeploymentID, "check_unavailable")
		return result
	}

	deploymentID, replacedAt := receipt.ExpectedServingDeploymentID, receipt.AcceptedAt
	for i := 0; i < maxPredecessors; i++ {
		id, err := uuid.Parse(deploymentID)
		if err != nil || id == uuid.Nil {
			result.recordGap("", "predecessor_unavailable")
			return result
		}
		promotion, err := read(ctx, id.String())
		if err != nil {
			result.recordGap(id.String(), "history_unavailable")
			return result
		}
		if promotion == nil {
			result.recordGap(id.String(), "receipt_unavailable")
			return result
		}
		if promotion.AcceptedAt.IsZero() || !promotion.AcceptedAt.Before(replacedAt) || !api.ValidDeploymentAttemptID(promotion.AttemptID) {
			result.recordGap(id.String(), "promotion_history_unavailable")
			return result
		}

		check := comparableCheck(promotion, id.String(), replacedAt)
		switch {
		case check == nil:
			result.recordGap(id.String(), "check_unavailable")
		case check.ProductionVerificationPath() != result.CheckPath:
			result.recordGap(id.String(), "check_changed")
		case check.Status == api.PromotionServingVerified:
			passing := observe(id.String(), promotion.AttemptID, *check)
			result.LastPassing = &passing
			if result.Gap == nil {
				result.confirm()
			}
			return result
		case result.Gap == nil:
			result.EarliestObservedFailure = observe(id.String(), promotion.AttemptID, *check)
		}

		deploymentID, replacedAt = promotion.PredecessorDeploymentID, promotion.AcceptedAt
	}

	result.recordGap(deploymentID, "history_limit")
	return result
}

func (r Result) RollbackTarget() *Observation {
	if r.Outcome != "confirmed" || !api.ValidProbePath(r.CheckPath) {
		return nil
	}
	return r.LastPassing
}

// ReplayTarget identifies a gap in a check whose production promotion is retained.
func (r Result) ReplayTarget() string {
	if r.Gap == nil || (r.Gap.Reason != "check_unavailable" && r.Gap.Reason != "check_changed") ||
		!api.ValidDeploymentResponseCheckID(r.Gap.DeploymentID) || !api.ValidDeploymentResponseCheckPath(r.CheckPath) {
		return ""
	}
	// The selected failure may itself lack a usable anchor path or timestamp.
	if r.SelectedFailure.DeploymentID == r.Gap.DeploymentID {
		return ""
	}
	return r.Gap.DeploymentID
}

// ReplayComparisonTargets selects the nearest recorded passing release and the
// missing check to replay under the same fixture.
func (r Result) ReplayComparisonTargets() (baseline, candidate string) {
	candidate = r.ReplayTarget()
	if candidate == "" || r.LastPassing == nil || !api.ValidDeploymentResponseCheckID(r.LastPassing.DeploymentID) ||
		r.LastPassing.DeploymentID == candidate {
		return "", ""
	}
	return r.LastPassing.DeploymentID, candidate
}

func comparableCheck(promotion *api.ReleasePromotionEvidence, deploymentID string, replacedAt time.Time) *api.PromotionServingVerification {
	if promotion.Verification == nil || promotion.Verification.Production == nil {
		return nil
	}
	check := promotion.Verification.Production
	if !check.MatchesExpectedDeployment(deploymentID) || !check.MatchesExpectedDeployment(check.ObservedDeploymentID) ||
		check.CheckedAt.Before(promotion.AcceptedAt) || !check.CheckedAt.Before(replacedAt) {
		return nil
	}
	switch {
	case check.Status == api.PromotionServingVerified && check.VerifiesExpectedDeployment():
		return check
	case check.Status == api.PromotionServingFailed && check.HTTPStatus >= 300 && check.HTTPStatus <= 599:
		return check
	default:
		return nil
	}
}

func observe(deploymentID, attemptID string, proof api.PromotionServingVerification) Observation {
	return Observation{DeploymentID: deploymentID, AttemptID: attemptID, HTTPStatus: proof.HTTPStatus, CheckedAt: proof.CheckedAt}
}

func (r *Result) recordGap(deploymentID, reason string) {
	if r.Gap == nil {
		r.Gap = &Gap{DeploymentID: deploymentID, Reason: reason}
	}
}

func (r *Result) confirm() {
	r.Outcome = "confirmed"
	r.FirstFailing = &r.EarliestObservedFailure
	from, to := r.LastPassing.DeploymentID, r.FirstFailing.DeploymentID
	r.ReleaseDiff = &ReleaseDiff{
		FromDeploymentID: from, ToDeploymentID: to,
		APIPath: "/v1/deployments/" + to + "/diff?against=" + from,
		Command: "gregale release diff " + to + " --against " + from,
	}
}
