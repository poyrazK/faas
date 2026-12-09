package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/onebox-faas/faas/pkg/api/canary"
)

// ComparisonCanaryAdvanceGuard binds approval to one transition in the
// accepted comparison rollout.
type ComparisonCanaryAdvanceGuard struct {
	ComparisonCanaryStage
	PredecessorDeploymentID string `json:"predecessor_deployment_id"`
	NextTrafficPercent      int    `json:"next_traffic_percent"`
	Reason                  string `json:"reason"`
}

func (g ComparisonCanaryAdvanceGuard) Valid() bool {
	if !g.ComparisonCanaryStage.Valid() || !ValidDeploymentResponseCheckID(g.PredecessorDeploymentID) || !validComparisonCanaryReason(g.Reason) {
		return false
	}
	preset, _ := canary.LookupPreset(ReleaseAutomationBalanced)
	current, ok := preset.StageAt(g.Step)
	if !ok || current.Percent != g.TrafficPercent {
		return false
	}
	next, ok := preset.StageAt(g.Step + 1)
	return ok && next.Percent == g.NextTrafficPercent
}

type ComparisonCanaryAdvanceReceipt struct {
	ComparisonCanaryAdvanceGuard
	AppID        string    `json:"app_id"`
	DeploymentID string    `json:"deployment_id"`
	AuditID      string    `json:"audit_id"`
	CommittedAt  time.Time `json:"committed_at"`
}

func (r ComparisonCanaryAdvanceReceipt) MatchesReview(appID, deploymentID string, guard ComparisonCanaryAdvanceGuard) bool {
	return guard.Valid() && r.ComparisonCanaryStage == guard.ComparisonCanaryStage && r.NextTrafficPercent == guard.NextTrafficPercent &&
		r.Reason == guard.Reason && ComparisonAbortSameDeployment(r.PredecessorDeploymentID, guard.PredecessorDeploymentID) &&
		r.AppID == appID && ComparisonAbortSameDeployment(r.DeploymentID, deploymentID) &&
		!ComparisonAbortSameDeployment(r.DeploymentID, r.PredecessorDeploymentID) && r.AuditID != "" && !r.CommittedAt.IsZero()
}

func ComparisonCanaryAdvanceChanged() *Problem {
	return NewProblem(http.StatusConflict, CodeReleaseReviewChanged, "Comparison canary review changed",
		"The reviewed comparison canary or its traffic changed. Read its status before reviewing a new advance.")
}

func (c *Client) AdvanceComparisonCanary(ctx context.Context, deploymentID string, guard ComparisonCanaryAdvanceGuard) error {
	req := AdvanceCanaryRequest{ExpectedStep: guard.Step, ComparisonAdvance: &guard}
	err := c.do(ctx, http.MethodPost, "/v1/deployments/"+url.PathEscape(deploymentID)+"/canary/advance", req, nil)
	if errors.Is(err, errComparisonApprovalApplied) {
		return nil
	}
	return err
}
