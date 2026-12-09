// Package comparisonadvance reviews and recovers a single comparison step.
package comparisonadvance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/api/canary"
	"github.com/onebox-faas/faas/pkg/comparisonabort"
)

const DefaultReason = "Advance the reviewed comparison canary by one stage"

type Review struct {
	DeploymentID string                            `json:"deployment_id"`
	Guard        api.ComparisonCanaryAdvanceGuard  `json:"guard"`
	Path         string                            `json:"path"`
	Check        *api.ComparisonCanaryVerification `json:"check,omitempty"`
	Health       *api.ComparisonCanaryHealth       `json:"health,omitempty"`
}

func (r Review) Valid() bool {
	return r.Guard.Valid() && api.ValidDeploymentResponseCheckID(r.DeploymentID) &&
		!api.ComparisonAbortSameDeployment(r.DeploymentID, r.Guard.PredecessorDeploymentID) &&
		api.ValidPreviewReviewPath(r.Path) && api.ValidProbePath(r.Path)
}

type Observation struct {
	Receipt        api.ComparisonCanaryAdvanceReceipt `json:"receipt"`
	CurrentTraffic *api.ReleaseTrafficSnapshot        `json:"current_traffic,omitempty"`
	RolloutStatus  string                             `json:"rollout_status"`
	Verification   *api.PromotionServingVerification  `json:"verification,omitempty"`
}

func ChecksPassed(check *api.ComparisonCanaryVerification, path, candidate, predecessor string) bool {
	passed := func(p *api.PromotionServingVerification, id string) bool {
		return p != nil && p.Status == api.PromotionServingVerified && p.MatchesExpectedDeployment(id) &&
			p.VerifiesExpectedDeployment() && p.ProductionVerificationPath() == path
	}
	return check != nil && check.Status == api.PromotionServingVerified &&
		passed(check.Candidate, candidate) && passed(check.Predecessor, predecessor)
}

func Select(d api.ProductionReplayDraft, app, appID, comparison, reason string, step int) (Review, error) {
	return SelectRollout(comparisonabort.ReplayRollout(d, app, appID, comparison), comparison, reason, step)
}

func SelectRollout(p *comparisonabort.Rollout, comparison, reason string, step int) (Review, error) {
	base, err := comparisonabort.SelectRollout(p, comparison, reason)
	if err != nil || step >= 0 && base.Request.ComparisonAbort.Step != step {
		return Review{}, changed()
	}
	if !ChecksPassed(p.Rollout.Check, p.Path, p.DeploymentID, p.Rollout.PredecessorDeploymentID) {
		return Review{}, &api.APIError{Problem: *api.NewProblem(http.StatusConflict, "comparison_canary_held",
			"Comparison canary held", "Wait for the original GET to pass on the exact canary and predecessor.")}
	}
	preset, _ := canary.LookupPreset(api.ReleaseAutomationBalanced)
	next, eligible := preset.StageAt(p.Rollout.Step + 1)
	if !eligible || p.Rollout.TotalSteps != preset.TotalSteps() {
		return Review{}, changed()
	}
	out := Review{DeploymentID: p.DeploymentID, Path: p.Path, Check: p.Rollout.Check, Health: base.Health,
		Guard: api.ComparisonCanaryAdvanceGuard{
			ComparisonCanaryStage: *base.Request.ComparisonAbort, PredecessorDeploymentID: p.Rollout.PredecessorDeploymentID,
			NextTrafficPercent: next.Percent, Reason: reason,
		}}
	if !out.Valid() {
		return Review{}, changed()
	}
	return out, nil
}

// Observe reads the receipt for the selected step. A negative step looks up
// the latest accepted manual advance without selecting another mutation.
func Observe(d api.ProductionReplayDraft, app, appID, comparison string, step int) (*Observation, error) {
	return ObserveRollout(comparisonabort.ReplayRollout(d, app, appID, comparison), appID, comparison, step)
}

func ObserveRollout(p *comparisonabort.Rollout, appID, comparison string, step int) (*Observation, error) {
	if p == nil {
		return nil, nil
	}
	for i := len(p.Rollout.Advances) - 1; i >= 0; i-- {
		saved := p.Rollout.Advances[i]
		if step >= 0 && saved.Step != step {
			continue
		}
		if saved.ComparisonID != comparison || saved.PromotionAttemptID != p.PromotionAttemptID ||
			!api.ComparisonAbortSameDeployment(saved.PredecessorDeploymentID, p.Rollout.PredecessorDeploymentID) ||
			!saved.MatchesReview(appID, p.DeploymentID, saved.ComparisonCanaryAdvanceGuard) {
			return nil, changed()
		}
		out := &Observation{Receipt: saved, CurrentTraffic: p.CurrentTraffic, RolloutStatus: p.Status}
		if proof := p.Verification; saved.NextTrafficPercent == 100 && proof != nil && !proof.CheckedAt.Before(saved.CommittedAt) &&
			proof.MatchesExpectedDeployment(saved.DeploymentID) && proof.MatchesExpectedDeployment(proof.ObservedDeploymentID) &&
			proof.ProductionVerificationPath() == p.Path {
			out.Verification = proof
		}
		return out, nil
	}
	return nil, nil
}

func Apply(ctx context.Context, client *api.Client, app, appID string, review Review) (*Observation, error) {
	if !review.Valid() {
		return nil, changed()
	}
	id := review.Guard.ComparisonID
	return ApplyRollout(ctx, client, appID, review, func(ctx context.Context) (*comparisonabort.Rollout, error) {
		d, err := client.GetProductionReplayDraft(ctx, app, id)
		return comparisonabort.ReplayRollout(d, app, appID, id), err
	})
}

func ApplyRollout(ctx context.Context, client *api.Client, appID string, review Review, read comparisonabort.ReadRollout) (*Observation, error) {
	if !review.Valid() {
		return nil, changed()
	}
	g := review.Guard
	d, err := read(ctx)
	if err != nil {
		return nil, err
	}
	saved := func(d *comparisonabort.Rollout) (*Observation, error) {
		out, err := ObserveRollout(d, appID, g.ComparisonID, g.Step)
		if out != nil && !out.Receipt.MatchesReview(appID, review.DeploymentID, g) {
			return nil, changed()
		}
		return out, err
	}
	if out, err := saved(d); out != nil || err != nil {
		return out, err
	}
	fresh, err := SelectRollout(d, g.ComparisonID, g.Reason, g.Step)
	if err != nil {
		return nil, err
	}
	if fresh.Guard != g || fresh.DeploymentID != review.DeploymentID || fresh.Path != review.Path {
		return nil, changed()
	}
	raw, err := json.Marshal(g)
	if err != nil {
		return nil, err
	}
	key := sha256.Sum256(append([]byte("comparison-canary-advance:"+appID+":"+review.DeploymentID+":"), raw...))
	err = client.AdvanceComparisonCanary(api.WithAgentReason(api.ContextWithIdempotencyKey(ctx, hex.EncodeToString(key[:])), g.Reason), review.DeploymentID, g)
	d, readErr := read(ctx)
	if readErr == nil {
		if out, err := saved(d); out != nil || err != nil {
			return out, err
		}
	}
	if err != nil {
		return nil, err
	}
	if readErr != nil {
		return nil, readErr
	}
	return nil, &api.APIError{Problem: *api.ErrCapacity("read the comparison status to recover the committed canary advance")}
}

func changed() error {
	return &api.APIError{Problem: *api.ComparisonCanaryAdvanceChanged()}
}
