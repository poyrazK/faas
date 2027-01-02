package agentcontexts

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// SuggestionStore is the suggested fixes part of the store
// (ADR-20261218233807 amendment 15).
type SuggestionStore interface {
	Suggest(ctx context.Context, accountID, name string, req api.AgentContextSuggestionRequest, price store.ModelPrice) (api.AgentContextSuggestion, error)
	Suggestion(ctx context.Context, accountID, name, suggestionID string) (api.AgentContextSuggestion, error)
	RedraftProposal(ctx context.Context, accountID, name, proposalID string) (api.AgentContextProposal, error)
}

var _ SuggestionStore = (*store.Store)(nil)

func (h *Handler) suggestionTarget(w http.ResponseWriter, r *http.Request) (SuggestionStore, string, bool) {
	name, ok := pathName(w, r)
	if !ok {
		return nil, "", false
	}
	s, ok := h.store(w)
	if !ok {
		return nil, "", false
	}
	suggestions, ok := s.(SuggestionStore)
	if !ok {
		problem(w, http.StatusServiceUnavailable, "agent_contexts_unavailable", "Suggested fixes are unavailable on this control-plane host")
		return nil, "", false
	}
	return suggestions, name, true
}

// modelPrice is ModelPrice, or no price where none is configured.
func (h *Handler) modelPrice(ctx context.Context, accountID, integrationID, model string) (int64, int64, bool) {
	if h.ModelPrice == nil {
		return 0, 0, false
	}
	return h.ModelPrice(ctx, accountID, integrationID, model)
}

// Suggest answers POST /v1/agent-context-packages/{name}/suggestions: 202
// with the started request, or for a dry run 200 with the estimate.
func (h *Handler) Suggest(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.suggest(w, r, acct, false)
}

func (h *Handler) suggest(w http.ResponseWriter, r *http.Request, acct state.Account, preview bool) {
	s, name, ok := h.suggestionTarget(w, r)
	if !ok {
		return
	}
	var req api.AgentContextSuggestionRequest
	if err := httpkit.DecodeJSONSized(r, &req, 4<<10); err != nil {
		problem(w, http.StatusBadRequest, api.CodeValidation, `The body must be {"integration", "model", "max_fixes"?, "test_calls"?, "dry_run"?}`)
		return
	}
	req.DryRun = req.DryRun || preview
	out, err := s.Suggest(r.Context(), acct.ID, name, req, h.modelPrice)
	switch {
	case errors.Is(err, store.ErrNoEvidence):
		problem(w, http.StatusUnprocessableEntity, "agent_context_no_evidence",
			"There is nothing to learn from yet: no failed run of the live version has a note that says why, and no question is open. Post a note with a run's outcome")
		return
	case errors.Is(err, store.ErrSuggestionRunning):
		problem(w, http.StatusConflict, "agent_context_suggestion_running", "The package has a request for fixes that is still running")
		return
	case errors.Is(err, store.ErrSuggestionsLimit):
		problem(w, http.StatusTooManyRequests, "agent_context_suggestions_limit", "The account asked for fixes as often as allowed in the last 24 hours")
		return
	case errors.Is(err, store.ErrPackageTooLarge):
		problem(w, http.StatusUnprocessableEntity, "agent_context_draft_too_large", "The live version's files are over 96 KB together, more than a model drafts on")
		return
	case errors.Is(err, store.ErrDraftWithUnavailable):
		problem(w, http.StatusUnprocessableEntity, "agent_context_draft_with_unavailable", "integration must name one of the account's AI integrations")
		return
	}
	if h.fail(w, r, "suggest context fixes", err) {
		return
	}
	status := http.StatusAccepted
	if req.DryRun {
		status = http.StatusOK
	}
	httpkit.WriteJSON(w, status, out)
}

// PreviewSuggestion answers POST …/suggestions/preview like a dry run: what
// a request would read and cost. Its own route tells an agent's estimate,
// which needs no approval, from the request, which spends.
func (h *Handler) PreviewSuggestion(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.suggest(w, r, acct, true)
}

// Suggestion answers GET /v1/agent-context-packages/{name}/suggestions/{id}.
func (h *Handler) Suggestion(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s, name, ok := h.suggestionTarget(w, r)
	if !ok {
		return
	}
	out, err := s.Suggestion(r.Context(), acct.ID, name, r.PathValue("id"))
	if h.fail(w, r, "read suggested context fixes", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// RedraftProposal answers POST
// /v1/agent-context-packages/{name}/proposals/{id}/redraft.
func (h *Handler) RedraftProposal(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s, name, ok := h.suggestionTarget(w, r)
	if !ok {
		return
	}
	out, err := s.RedraftProposal(r.Context(), acct.ID, name, r.PathValue("id"))
	if errors.Is(err, store.ErrProposalState) {
		problem(w, http.StatusConflict, "agent_context_proposal_state",
			"Only a proposal a model drafted can be drafted again, once it failed or the live version changed")
		return
	}
	if h.failNeed(w, r, "redraft context proposal", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusAccepted, out)
}
