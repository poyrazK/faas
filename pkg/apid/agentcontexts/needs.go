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

// NeedStore is the needs and proposals part of the store
// (ADR-20261218233807 §6, §8); *agentcontexts.Store implements it.
type NeedStore interface {
	RecordNeed(ctx context.Context, accountID, runKey, source string, req api.AgentContextNeedRequest) (api.AgentContextNeed, error)
	ListNeeds(ctx context.Context, accountID, status string) ([]api.AgentContextNeedGroup, error)
	AnswerNeeds(ctx context.Context, accountID string, plan api.Plan, req api.AgentContextNeedAnswerRequest) (api.AgentContextNeedAnswerResult, error)
	DismissNeeds(ctx context.Context, accountID, topic string) (int, error)
	Propose(ctx context.Context, accountID string, plan api.Plan, name string, req api.AgentContextProposalRequest) (api.AgentContextProposal, error)
	ListProposals(ctx context.Context, accountID, name string) ([]api.AgentContextProposal, error)
	Proposal(ctx context.Context, accountID, name, proposalID string) (api.AgentContextProposal, error)
	PromoteProposal(ctx context.Context, accountID, name, proposalID string) (api.AgentContextProposal, error)
	DiscardProposal(ctx context.Context, accountID, name, proposalID string) (api.AgentContextProposal, error)
}

var _ NeedStore = (*store.Store)(nil)

func (h *Handler) needStore(w http.ResponseWriter) (NeedStore, bool) {
	s, ok := h.store(w)
	if !ok {
		return nil, false
	}
	needs, ok := s.(NeedStore)
	if !ok {
		problem(w, http.StatusServiceUnavailable, "agent_contexts_unavailable", "Context needs are unavailable on this control-plane host")
		return nil, false
	}
	return needs, true
}

// failNeed maps needs and proposals errors; anything else goes to fail.
func (h *Handler) failNeed(w http.ResponseWriter, r *http.Request, operation string, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, store.ErrInvalidRun):
		problem(w, http.StatusBadRequest, "agent_context_run_invalid", "The context run key is malformed")
	case errors.Is(err, store.ErrNeedsLimit):
		problem(w, http.StatusTooManyRequests, "agent_context_needs_limit",
			"The run or the account holds as many needs as allowed; answer or dismiss open needs first")
	case errors.Is(err, store.ErrNoOpenNeeds):
		problem(w, http.StatusNotFound, "agent_context_need_not_found", "No open need has that topic")
	case errors.Is(err, store.ErrProposalsLimit):
		problem(w, http.StatusTooManyRequests, "agent_context_proposals_limit",
			"The account has as many proposals drafting as allowed; wait for them to finish")
	case errors.Is(err, store.ErrProposalState):
		problem(w, http.StatusConflict, "agent_context_proposal_state",
			"Only a ready proposal can be promoted, and a promoted proposal cannot be discarded")
	case errors.Is(err, store.ErrProposalStale):
		problem(w, http.StatusConflict, "agent_context_proposal_stale",
			"The package's live version changed after this proposal was drafted; promoting it would undo those changes. Draft a new proposal from the current live version")
	case errors.Is(err, store.ErrDraftWithUnavailable):
		problem(w, http.StatusUnprocessableEntity, "agent_context_draft_with_unavailable", "draft_with must name one of the account's AI integrations")
	default:
		return h.fail(w, r, operation, err)
	}
	return true
}

// RecordNeed answers POST /v1/agent-context-runs/{key}/needs: the run's
// resolution is searched first and the need is recorded either way.
func (h *Handler) RecordNeed(w http.ResponseWriter, r *http.Request, acct state.Account) {
	key, ok := pathRunKey(w, r)
	if !ok {
		return
	}
	var req api.AgentContextNeedRequest
	if err := httpkit.DecodeJSONSized(r, &req, 8<<10); err != nil {
		problem(w, http.StatusBadRequest, api.CodeValidation, `The body must be {"topic": "...", "question": "...", "reason"?: "..."}`)
		return
	}
	s, ok := h.needStore(w)
	if !ok {
		return
	}
	need, err := s.RecordNeed(r.Context(), acct.ID, key, api.AgentContextRunSourceHeader, req)
	if h.failNeed(w, r, "record context need", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusCreated, need)
}

// ListNeeds answers GET /v1/agent-context-needs?status=open|answered|answered_by_search|dismissed|all.
func (h *Handler) ListNeeds(w http.ResponseWriter, r *http.Request, acct state.Account) {
	status := r.URL.Query().Get("status")
	switch status {
	case "", "all", api.AgentContextNeedOpen, api.AgentContextNeedAnswered, api.AgentContextNeedAnsweredBySearch, api.AgentContextNeedDismissed:
	default:
		problem(w, http.StatusBadRequest, api.CodeValidation, "status must be open, answered, answered_by_search, dismissed or all")
		return
	}
	s, ok := h.needStore(w)
	if !ok {
		return
	}
	groups, err := s.ListNeeds(r.Context(), acct.ID, status)
	if h.failNeed(w, r, "list context needs", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.AgentContextNeedGroupList{Groups: groups})
}

// AnswerNeeds answers POST /v1/agent-context-needs/answer: the answer goes
// into a draft version, never live without a promote.
func (h *Handler) AnswerNeeds(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.AgentContextNeedAnswerRequest
	if err := httpkit.DecodeJSONSized(r, &req, api.AgentContextAnswerMaxBytes+4<<10); err != nil {
		problem(w, http.StatusBadRequest, api.CodeValidation, `The body must be {"topic", "context", "path", "answer"}`)
		return
	}
	s, ok := h.needStore(w)
	if !ok {
		return
	}
	out, err := s.AnswerNeeds(r.Context(), acct.ID, acct.Plan, req)
	if h.failNeed(w, r, "answer context needs", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusCreated, out)
}

// DismissNeeds answers POST /v1/agent-context-needs/dismiss.
func (h *Handler) DismissNeeds(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.AgentContextNeedDismissRequest
	if err := httpkit.DecodeJSONSized(r, &req, 4<<10); err != nil {
		problem(w, http.StatusBadRequest, api.CodeValidation, `The body must be {"topic": "..."}`)
		return
	}
	s, ok := h.needStore(w)
	if !ok {
		return
	}
	n, err := s.DismissNeeds(r.Context(), acct.ID, req.Topic)
	if h.failNeed(w, r, "dismiss context needs", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.AgentContextNeedDismissResult{Dismissed: n})
}

// Propose answers POST /v1/agent-context-packages/{name}/proposals.
func (h *Handler) Propose(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, ok := pathName(w, r)
	if !ok {
		return
	}
	var req api.AgentContextProposalRequest
	if err := httpkit.DecodeJSONSized(r, &req, api.AgentContextAnswerMaxBytes+4<<10); err != nil {
		problem(w, http.StatusBadRequest, api.CodeValidation, `The body must be {"correction", "run"?, "path"?, "draft_with"?, "model"?}`)
		return
	}
	s, ok := h.needStore(w)
	if !ok {
		return
	}
	p, err := s.Propose(r.Context(), acct.ID, acct.Plan, name, req)
	if h.failNeed(w, r, "propose context correction", err) {
		return
	}
	status := http.StatusCreated
	if p.Status == api.AgentContextProposalDrafting {
		status = http.StatusAccepted
	}
	httpkit.WriteJSON(w, status, p)
}

// ListProposals answers GET /v1/agent-context-packages/{name}/proposals.
func (h *Handler) ListProposals(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, ok := pathName(w, r)
	if !ok {
		return
	}
	s, ok := h.needStore(w)
	if !ok {
		return
	}
	list, err := s.ListProposals(r.Context(), acct.ID, name)
	if h.failNeed(w, r, "list context proposals", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.AgentContextProposalList{Proposals: list})
}

// proposalAction serves GET …/proposals/{id} and its promote and discard.
func (h *Handler) proposalAction(w http.ResponseWriter, r *http.Request, acct state.Account, operation string,
	act func(NeedStore, context.Context, string, string, string) (api.AgentContextProposal, error)) {
	name, ok := pathName(w, r)
	if !ok {
		return
	}
	s, ok := h.needStore(w)
	if !ok {
		return
	}
	p, err := act(s, r.Context(), acct.ID, name, r.PathValue("id"))
	if h.failNeed(w, r, operation, err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, p)
}

// Proposal answers GET /v1/agent-context-packages/{name}/proposals/{id}.
func (h *Handler) Proposal(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.proposalAction(w, r, acct, "get context proposal", NeedStore.Proposal)
}

// PromoteProposal answers POST …/proposals/{id}/promote.
func (h *Handler) PromoteProposal(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.proposalAction(w, r, acct, "promote context proposal", NeedStore.PromoteProposal)
}

// DiscardProposal answers POST …/proposals/{id}/discard.
func (h *Handler) DiscardProposal(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.proposalAction(w, r, acct, "discard context proposal", NeedStore.DiscardProposal)
}
