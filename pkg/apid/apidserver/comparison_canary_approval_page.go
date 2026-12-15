package apidserver

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/comparisonadvance"
	"github.com/onebox-faas/faas/pkg/state"
)

type comparisonApprovalView struct {
	Guard           api.ComparisonCanaryAdvanceGuard
	DeploymentID    string
	ReleasePath     string
	Current         *api.ReleaseTrafficSnapshot
	Health          *api.ComparisonCanaryHealth
	GETPath         string
	Check           *api.ComparisonCanaryVerification
	Receipt         *api.ComparisonCanaryAdvanceReceipt
	PredecessorFrom int
	PredecessorTo   int
	CanDecide       bool
	Message         string
	RefreshPath     string
	ExecutionCode   string
}

func (h *cliAuthHandlers) comparisonApproval(ctx context.Context, a state.AgentApproval) comparisonApprovalView {
	v := comparisonApprovalView{Message: "The comparison rollout is unavailable. Refresh to review it again."}
	id := a.ComparisonAdvanceDeploymentID()
	if id == "" {
		return v
	}
	g := *a.ComparisonAdvance
	v.Guard, v.DeploymentID = g, id
	v.PredecessorFrom, v.PredecessorTo = 100-g.TrafficPercent, 100-g.NextTrafficPercent
	d, err := h.srv.store.DeploymentByID(ctx, id)
	if err != nil || d.Scope != api.DefaultEnvScope {
		return v
	}
	app, err := h.srv.store.AppByID(ctx, d.AppID)
	if err != nil || !a.ReviewsComparisonApp(app) {
		return v
	}
	receipts, ok := h.srv.store.(interface {
		state.DeploymentPromotionReceiptStore
		state.PromotionCheckStore
	})
	if !ok {
		return v
	}
	receipt, err := receipts.DeploymentPromotionReceipt(ctx, d.AppID, g.PromotionAttemptID)
	if err != nil || !sameReleaseEvidenceID(receipt.ExpectedServingDeploymentID, g.PredecessorDeploymentID) {
		return v
	}
	check, err := receipts.ReadIncidentRepairCheck(ctx, d.AppID, g.PromotionAttemptID)
	if err != nil || check.BalancedComparisonID() != g.ComparisonID {
		return v
	}
	comparison := state.ProjectComparisonRelease(d, receipt, check, "")
	if comparison == nil || comparison.Rollout == nil {
		return v
	}
	v.ReleasePath, v.GETPath, v.Check = api.ReleaseDashboardPath(d.ID), comparison.Path, comparison.Rollout.Check
	timeline, err := h.srv.releaseTimeline(ctx, app, d)
	if err != nil || timeline.Evidence == nil {
		return v
	}
	e := timeline.Evidence
	v.Current = e.CurrentTraffic
	currentAttempt := e.Promotion != nil && e.Promotion.AttemptID == g.PromotionAttemptID
	if currentAttempt && e.ComparisonRepair != nil && e.ComparisonRepair.Rollout != nil {
		v.Health = e.ComparisonRepair.Rollout.Health
	}
	execution := a.EffectiveComparisonExecution(time.Now())
	if a.Status == api.AgentApprovalConsumed && !a.ConsumedAt.IsZero() {
		for i := range comparison.Rollout.Advances {
			r := &comparison.Rollout.Advances[i]
			belongs := execution == nil && !r.CommittedAt.Before(a.ConsumedAt) ||
				execution != nil && execution.Status == api.ComparisonApprovalApplied && execution.AuditID == r.AuditID
			if belongs && r.MatchesReview(d.AppID, d.ID, g) {
				v.Receipt, v.Message = r, "Applied"
				return v
			}
		}
	}
	if !currentAttempt || d.Status != state.DeployLive || (d.RolloutState != "pending" && d.RolloutState != "rolling_out") ||
		d.CanaryStep != g.Step || d.TrafficPercent != g.TrafficPercent ||
		e.CurrentTraffic != nil && !comparisonCanaryTrafficMatches(e.CurrentTraffic, d, g.PredecessorDeploymentID) {
		v.Message = "Stale review. The rollout step or traffic split has changed. Ask the agent for a fresh review."
		return v
	}
	if e.CurrentTraffic == nil {
		return v
	}
	if execution != nil {
		v.ExecutionCode = execution.Code
		switch execution.Status {
		case api.ComparisonApprovalQueued, api.ComparisonApprovalApplying:
			v.RefreshPath = cliAuthPath + "?agent_approval=" + url.QueryEscape(a.ID)
			v.Message = "Approved and queued"
			if execution.Status == api.ComparisonApprovalApplying {
				v.Message = "Applying the approved advance"
			}
		case api.ComparisonApprovalBlocked:
			v.Message = "The approved advance is blocked. Open the release timeline for details."
		case api.ComparisonApprovalExpired:
			v.Message = "This advance expired before it could be applied."
		case api.ComparisonApprovalStale:
			v.Message = "Stale review. The rollout step or traffic split has changed. Ask the agent for a fresh review."
		}
		return v
	}
	switch a.EffectiveStatus(time.Now()) {
	case api.AgentApprovalApproved:
		v.Message = "Approved, waiting for the agent to apply"
	case api.AgentApprovalConsumed:
		v.Message = "Approval used, waiting for a committed advance receipt"
	case api.AgentApprovalExpired:
		v.Message = "This approval expired."
	case api.AgentApprovalDenied:
		v.Message = "This request was denied."
	case api.AgentApprovalPending:
		v.CanDecide = comparisonadvance.ChecksPassed(v.Check, v.GETPath, d.ID, g.PredecessorDeploymentID)
		v.Message = "Waiting for approval"
		if !v.CanDecide {
			v.Message = "Waiting for the original GET to pass on both releases."
		}
	}
	return v
}

func (h *cliAuthHandlers) renderComparisonApproval(w http.ResponseWriter, r *http.Request, a state.AgentApproval, acct state.Account, v comparisonApprovalView) {
	if v.CanDecide {
		h.renderPendingAgentApproval(w, r, a, acct, &v)
		return
	}
	h.renderAgentApproval(w, r, map[string]any{"Comparison": &v})
}
