package sandboxes

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (h *Handler) preflightDefinition(r *http.Request, acct state.Account, source api.SandboxJobDefinition) *api.Problem {
	if prob := source.Spec.ValidateDefinition(); prob != nil {
		return prob
	}
	input := agentstore.SandboxJobInput{CreateSandboxJobRequest: source.Spec, Definition: &source.SandboxJobDefinitionRef}
	if _, _, err := h.prepareJobPlan(r, acct, &input, 0, true, true); err != nil {
		return h.sandboxJobProblem(acct, err)
	}
	return nil
}

type jobPromotionReview struct {
	name           string
	req            api.SandboxJobDefinitionPromotion
	protection     agentstore.SandboxJobProtection
	activeRevision int
	gate           *api.SandboxJobDefinitionGateResult
	blocker        string
	problem        *api.Problem
}

func (p *jobPromotionReview) block(reason string, problem *api.Problem) *jobPromotionReview {
	p.blocker, p.problem = reason, problem
	return p
}

// Both endpoints run the same checks in the same order. Invalid requests,
// missing resources and service errors keep their HTTP errors. A completed
// review can be blocked, in which case only /promote returns the problem.
func (h *Handler) reviewJobPromotion(w http.ResponseWriter, r *http.Request, acct state.Account, store jobDefinitionStore) *jobPromotionReview {
	if r.URL.RawQuery != "" {
		api.WriteProblem(w, api.ErrValidation("provide promotion options in the JSON body"))
		return nil
	}
	// Omitting the switch must not silently opt out of gate evaluation.
	var body struct {
		api.SandboxJobDefinitionPromotion
		RequirePassingGate *bool `json:"require_passing_gate"`
	}
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return nil
	}
	if body.RequirePassingGate == nil {
		api.WriteProblem(w, api.ErrValidation("set require_passing_gate to true or false"))
		return nil
	}
	req := body.SandboxJobDefinitionPromotion
	req.RequirePassingGate = *body.RequirePassingGate
	name := r.PathValue("name")
	if prob := req.Validate(name); prob != nil {
		api.WriteProblem(w, prob)
		return nil
	}
	protection, err := store.SandboxJobDefinitionProtection(r.Context(), acct.ID, name)
	if err != nil {
		h.definitionError(w, acct, err)
		return nil
	}
	review := &jobPromotionReview{name: name, req: req, protection: protection}
	settings, prob := promotionGate(name, req, protection.Policy)
	if prob != nil {
		if prob.Code == api.CodeSandboxJobDefinitionProtected {
			return review.block("protection_policy", prob)
		}
		api.WriteProblem(w, prob)
		return nil
	}
	active, ok := h.readDefinition(w, r, acct, 0)
	if !ok {
		return nil
	}
	review.activeRevision = active.Revision
	if active.Revision != req.ExpectedActiveRevision {
		return review.block("active_revision_changed", jobDefinitionConflict())
	}
	draft, ok := h.readDefinition(w, r, acct, req.Revision)
	if !ok {
		return nil
	}
	if !draft.Draft {
		return review.block("not_a_draft", jobDefinitionConflict())
	}
	if prob := h.preflightDefinition(r, acct, draft); prob != nil {
		switch prob.Status {
		case http.StatusBadRequest, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity:
			return review.block("preflight_failed", prob)
		default:
			api.WriteProblem(w, prob)
			return nil
		}
	}
	if req.RequirePassingGate {
		target, base := jobRevisionHistory{def: draft}, jobRevisionHistory{def: active}
		if !h.loadJobRevisionRuns(w, r, acct, &target, &base) {
			return nil
		}
		gate := evaluateJobDefinitionGate(settings, target, base, true)
		review.gate = &gate
		if gate.Outcome != "passed" {
			prob := api.NewProblem(http.StatusConflict, api.CodeSandboxJobPromotionBlocked, "Sandbox job promotion blocked", "The draft must pass the regression gate against the active plan.")
			prob.SandboxJobDefinitionGate = &gate
			return review.block(gate.Reason, prob)
		}
	}
	return review
}

func (h *Handler) PromoteJobDefinition(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store := h.definitions(w)
	if store == nil {
		return
	}
	review := h.reviewJobPromotion(w, r, acct, store)
	if review == nil {
		return
	}
	if review.problem != nil {
		api.WriteProblem(w, review.problem)
		return
	}
	// The account lock protects the final compare-and-swap. Preflight
	// and history reads never hold up unrelated admissions.
	req, gate := review.req, review.gate
	ctx := agentstore.WithSandboxJobPublisher(r.Context(), sessionCreator(r, acct))
	def, err := store.ActivateCheckedSandboxJobDefinition(ctx, acct.ID, review.name, req.Revision, review.activeRevision, review.protection.Version, gate)
	if err != nil {
		h.definitionError(w, acct, err)
		return
	}
	if h.Audit != nil {
		fields := map[string]any{"name": review.name, "previous_revision": review.activeRevision, "revision": def.Revision, "require_passing_gate": req.RequirePassingGate}
		fields["protected"] = review.protection.Policy.RequireDraft
		if gate != nil {
			fields["comparison_mode"] = gate.ComparisonMode
			fields["comparable_pairs"] = gate.ComparablePairs
		}
		h.Audit(r.Context(), "sandbox.job_definition.promoted", acct.ID, fields)
	}
	httpkit.WriteJSON(w, http.StatusOK, def)
}
