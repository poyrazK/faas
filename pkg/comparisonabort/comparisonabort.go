// Package comparisonabort shares comparison canary review and receipt handling
// between the CLI and hosted MCP.
package comparisonabort

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
)

const DefaultReason = "Abort the comparison canary and restore its reviewed predecessor"

type Review struct {
	Request api.RecoverRolloutRequest   `json:"request"`
	Path    string                      `json:"path"`
	Health  *api.ComparisonCanaryHealth `json:"health,omitempty"`
}

func (r Review) Valid() bool {
	return api.ValidComparisonCanaryAbortRequest(r.Request) && api.ValidPreviewReviewPath(r.Path) && api.ValidProbePath(r.Path)
}

type Observation struct {
	ComparisonID       string                            `json:"comparison_id"`
	Path               string                            `json:"path"`
	Receipt            api.ComparisonCanaryAbortReceipt  `json:"receipt"`
	CurrentTraffic     *api.ReleaseTrafficSnapshot       `json:"current_traffic,omitempty"`
	VerificationStatus string                            `json:"verification_status"`
	Restoration        *api.PromotionServingVerification `json:"restoration,omitempty"`
}

// ReleaseFor validates a comparison draft's app, promotion target and path.
func ReleaseFor(d api.ProductionReplayDraft, app, appID, id string) *api.ProductionReplayRelease {
	p := d.Production
	if d.ComparisonID != id || p == nil || p.Handoff.App != app || p.Handoff.AppID != appID ||
		p.Target.FromComparison != id || !p.Target.Valid() || !api.ValidPreviewReviewPath(p.Path) || !api.ValidProbePath(p.Path) ||
		p.Rollout == nil || p.Rollout.Preset != api.ReleaseAutomationBalanced || p.Target.Rollout != api.ReleaseAutomationBalanced {
		return nil
	}
	return p
}

// ServingTraffic returns the traffic snapshot attached to the exact candidate.
func ServingTraffic(p *api.ProductionReplayRelease) *api.ReleaseTrafficSnapshot {
	if c := p.Handoff.Candidate; c != nil && api.ComparisonAbortSameDeployment(c.DeploymentID, p.DeploymentID) && c.Evidence != nil {
		return c.Evidence.CurrentTraffic
	}
	return nil
}

// Rollout holds the common control inputs from a replay or saved preview comparison.
type Rollout struct {
	DeploymentID       string
	PromotionAttemptID string
	api.SavedPreviewRollout
}

type ReadRollout func(context.Context) (*Rollout, error)

func ReplayRollout(d api.ProductionReplayDraft, app, appID, id string) *Rollout {
	if p := ReleaseFor(d, app, appID, id); p != nil {
		return &Rollout{DeploymentID: p.DeploymentID, PromotionAttemptID: p.PromotionAttemptID,
			SavedPreviewRollout: api.SavedPreviewRollout{Path: p.Path, Status: p.Status, Rollout: *p.Rollout,
				CurrentTraffic: ServingTraffic(p), Verification: p.Verification}}
	}
	return nil
}

func SavedPreview(c api.PreviewRouteComparison, app, appID string) *Rollout {
	p := c.Production
	if c.AppID != appID || c.WorkloadAppID != appID || c.Before.App != app || p == nil || p.Promotion == nil ||
		p.SavedRollout == nil || !api.ValidProductionReplayComparisonID(p.CheckID) ||
		p.Promotion.AppID != appID || p.Promotion.DeploymentID != p.DeploymentID || p.Promotion.Scope != api.DefaultEnvScope ||
		p.Promotion.ServingVerification == nil || p.Promotion.ServingVerification.StagedPreviewCheckID != p.CheckID ||
		!api.ValidPreviewReviewPath(p.SavedRollout.Path) || p.SavedRollout.Rollout.Preset != api.ReleaseAutomationBalanced ||
		!api.ComparisonAbortSameDeployment(p.Promotion.ExpectedServingDeploymentID, p.SavedRollout.Rollout.PredecessorDeploymentID) {
		return nil
	}
	return &Rollout{DeploymentID: p.DeploymentID, PromotionAttemptID: p.Promotion.AttemptID, SavedPreviewRollout: *p.SavedRollout}
}

func SavedPreviewReader(client *api.Client, app, appID, link, id string) ReadRollout {
	return func(ctx context.Context) (*Rollout, error) {
		c, err := client.GetPreviewRouteComparison(ctx, link, []string{appID})
		if err != nil {
			return nil, err
		}
		if p := SavedPreview(c, app, appID); p != nil && c.Production.CheckID == id {
			return p, nil
		}
		return nil, stale()
	}
}

func Select(d api.ProductionReplayDraft, app, appID, id, reason string) (Review, error) {
	return SelectRollout(ReplayRollout(d, app, appID, id), id, reason)
}

func SelectRollout(p *Rollout, id, reason string) (Review, error) {
	if p == nil || p.Status != "rolling_out" || p.Rollout.Abort != nil || p.Rollout.Step >= p.Rollout.TotalSteps ||
		(p.Rollout.Status != "pending" && p.Rollout.Status != "rolling_out") {
		return Review{}, stale()
	}
	review := Review{Path: p.Path, Health: p.Rollout.Health, Request: api.RecoverRolloutRequest{
		Action: "abort", DeploymentID: p.DeploymentID, ExpectedPredecessorDeploymentID: p.Rollout.PredecessorDeploymentID, Reason: reason,
		ComparisonAbort: &api.ComparisonCanaryAbortGuard{
			ComparisonID: id, PromotionAttemptID: p.PromotionAttemptID, Step: p.Rollout.Step, TrafficPercent: p.Rollout.TrafficPercent,
		},
	}}
	if !review.Valid() || !exactSplit(p.CurrentTraffic, review.Request) {
		return Review{}, stale()
	}
	return review, nil
}

func exactSplit(traffic *api.ReleaseTrafficSnapshot, req api.RecoverRolloutRequest) bool {
	if traffic == nil || len(traffic.Deployments) != 2 {
		return false
	}
	var candidate, predecessor bool
	for _, row := range traffic.Deployments {
		if api.ComparisonAbortSameDeployment(row.DeploymentID, req.DeploymentID) {
			candidate = row.TrafficPercent == req.ComparisonAbort.TrafficPercent
		}
		if api.ComparisonAbortSameDeployment(row.DeploymentID, req.ExpectedPredecessorDeploymentID) {
			predecessor = row.TrafficPercent == 100-req.ComparisonAbort.TrafficPercent
		}
	}
	return candidate && predecessor
}

func Observe(d api.ProductionReplayDraft, app, appID, id string) (*Observation, error) {
	return ObserveRollout(ReplayRollout(d, app, appID, id), appID, id)
}

func ObserveRollout(p *Rollout, appID, id string) (*Observation, error) {
	if p == nil || p.Rollout.Abort == nil {
		return nil, nil
	}
	saved := p.Rollout.Abort
	if p.Rollout.Status != "aborted" || saved.ComparisonID != id || saved.PromotionAttemptID != p.PromotionAttemptID ||
		!saved.MatchesRequest(appID, api.RecoverRolloutRequest{Action: "abort", DeploymentID: p.DeploymentID,
			ExpectedPredecessorDeploymentID: p.Rollout.PredecessorDeploymentID, Reason: saved.Reason,
			ComparisonAbort: &saved.ComparisonCanaryAbortGuard}) {
		return nil, stale()
	}
	out := &Observation{ComparisonID: id, Path: p.Path, Receipt: *saved, CurrentTraffic: p.CurrentTraffic,
		VerificationStatus: api.PromotionServingPending}
	if p.Rollout.Check == nil || p.Rollout.Check.Restoration == nil {
		return out, nil
	}
	proof := p.Rollout.Check.Restoration
	if proof.CheckedAt.Before(saved.CommittedAt) || !proof.MatchesExpectedDeployment(saved.PredecessorDeploymentID) {
		return out, nil
	}
	switch proof.Status {
	case api.PromotionServingVerified, api.PromotionServingFailed:
		if proof.MatchesExpectedDeployment(proof.ObservedDeploymentID) && proof.ProductionVerificationPath() == p.Path &&
			(proof.Status == api.PromotionServingVerified && proof.VerifiesExpectedDeployment() ||
				proof.Status == api.PromotionServingFailed && proof.HTTPStatus >= http.StatusMultipleChoices && proof.HTTPStatus <= 599) {
			out.VerificationStatus, out.Restoration = proof.Status, proof
		}
	case api.PromotionServingSuperseded, api.PromotionServingUnavailable:
		out.VerificationStatus = proof.Status
	}
	return out, nil
}

// Apply reads the retained receipt before and after submitting the exact
// request. A transport error can occur after the abort transaction commits.
func Apply(ctx context.Context, client *api.Client, app, appID string, review Review) (*Observation, error) {
	if !review.Valid() {
		return nil, stale()
	}
	id := review.Request.ComparisonAbort.ComparisonID
	return ApplyRollout(ctx, client, app, appID, review, func(ctx context.Context) (*Rollout, error) {
		d, err := client.GetProductionReplayDraft(ctx, app, id)
		return ReplayRollout(d, app, appID, id), err
	})
}

func ApplyRollout(ctx context.Context, client *api.Client, app, appID string, review Review, read ReadRollout) (*Observation, error) {
	if !review.Valid() {
		return nil, stale()
	}
	req := review.Request
	id := req.ComparisonAbort.ComparisonID
	d, err := read(ctx)
	if err != nil {
		return nil, err
	}
	if out, err := reviewedReceipt(d, appID, review); out != nil || err != nil {
		return out, err
	}
	fresh, err := SelectRollout(d, id, req.Reason)
	if err != nil {
		return nil, err
	}
	if fresh.Path != review.Path || fresh.Request.DeploymentID != req.DeploymentID ||
		fresh.Request.ExpectedPredecessorDeploymentID != req.ExpectedPredecessorDeploymentID ||
		*fresh.Request.ComparisonAbort != *req.ComparisonAbort {
		return nil, stale()
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	key := sha256.Sum256(append([]byte("comparison-canary-abort:"+appID+":"), body...))
	err = client.AbortComparisonCanary(api.WithAgentReason(api.ContextWithIdempotencyKey(ctx, hex.EncodeToString(key[:])), req.Reason), app, req)
	d, readErr := read(ctx)
	if readErr == nil {
		if out, err := reviewedReceipt(d, appID, review); out != nil || err != nil {
			return out, err
		}
	}
	if err != nil {
		return nil, err
	}
	if readErr != nil {
		return nil, readErr
	}
	return nil, &api.APIError{Problem: *api.ErrCapacity("read the comparison status to recover the committed canary abort")}
}

func reviewedReceipt(d *Rollout, appID string, review Review) (*Observation, error) {
	out, err := ObserveRollout(d, appID, review.Request.ComparisonAbort.ComparisonID)
	if out != nil && (out.Path != review.Path || !out.Receipt.MatchesRequest(appID, review.Request)) {
		return nil, stale()
	}
	return out, err
}

func stale() error {
	return &api.APIError{Problem: *api.ComparisonCanaryAbortChanged()}
}
