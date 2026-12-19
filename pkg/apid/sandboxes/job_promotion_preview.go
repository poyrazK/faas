package sandboxes

import (
	"fmt"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

func (h *Handler) PreviewJobDefinitionPromotion(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store := h.definitions(w)
	if store == nil {
		return
	}
	if review := h.reviewJobPromotion(w, r, acct, store); review != nil {
		httpkit.WriteJSON(w, http.StatusOK, review.preview())
	}
}

func (p *jobPromotionReview) preview() api.SandboxJobDefinitionPromotionPreview {
	out := api.SandboxJobDefinitionPromotionPreview{
		Name: p.name, Revision: p.req.Revision, ExpectedActiveRevision: p.req.ExpectedActiveRevision, ActiveRevision: p.activeRevision,
		Ready: p.problem == nil, Protected: p.protection.Policy.RequireDraft,
		Preflight: "not_run", Gate: "not_run", Blockers: []string{}, Recommendations: []string{},
	}
	if p.gate != nil {
		out.GateReport = p.gate
		out.Gate = p.gate.Outcome
		out.RequiredRuns = p.gate.MinRuns
		out.ComparablePairs = p.gate.ComparablePairs
	} else if !p.req.RequirePassingGate && !p.protection.Policy.RequirePassingGate {
		out.Gate = "not_required"
	}
	if out.Ready || p.gate != nil {
		out.Preflight = "passed"
	}
	if out.Ready {
		return out
	}
	reason := p.blocker
	var recommendation string
	switch reason {
	case "protection_policy":
		recommendation = p.problem.Detail
	case "active_revision_changed":
		recommendation = fmt.Sprintf("Review active revision %d and select a newer draft before retrying.", p.activeRevision)
	case "not_a_draft":
		recommendation = "Stage the change as a new draft and preview that revision."
	case "preflight_failed":
		out.Preflight = "failed"
		out.PreflightCode = p.problem.Code
		recommendation = p.problem.Detail
	case "too_few_runs":
		reason = "insufficient_evidence"
		missing := out.RequiredRuns - out.ComparablePairs
		recommendation = fmt.Sprintf("Collect at least %d more comparable pairs using the same inputs on both revisions.", missing)
		if missing == 1 {
			recommendation = "Collect at least one more comparable pair using the same inputs on both revisions."
		}
	case "incomparable_work":
		recommendation = "Use the same verified inputs for every draft run and a distinct active run. Strict comparison also requires equal run counts."
	case "missing_measurement":
		recommendation = "Collect complete timing and compute measurements for the selected runs."
	case "zero_baseline":
		recommendation = "Collect comparable active runs with a nonzero baseline for the affected metric."
	case "limit_exceeded":
		recommendation = "Review the exceeded limits in gate_report.checks and address the regressions before promotion."
	default:
		recommendation = "Review the active plan and the gate report before retrying."
	}
	out.Blockers = append(out.Blockers, reason)
	out.Recommendations = append(out.Recommendations, recommendation)
	return out
}
