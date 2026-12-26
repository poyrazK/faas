package agentcontexts

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// EvaluationStore is the replay evaluation and canary part of the store
// (ADR-20261218233807 §7.1–7.2); *agentcontexts.Store implements it.
type EvaluationStore interface {
	CreateEvaluation(ctx context.Context, accountID, name string, req api.AgentContextEvaluationRequest) (api.AgentContextEvaluation, error)
	ListEvaluations(ctx context.Context, accountID, name string) ([]api.AgentContextEvaluation, error)
	Evaluation(ctx context.Context, accountID, name, evaluationID string) (api.AgentContextEvaluation, error)
	PutCanary(ctx context.Context, accountID, name string, req api.PutAgentContextCanaryRequest) (api.AgentContextCanary, error)
	Canary(ctx context.Context, accountID, name string) (api.AgentContextCanary, error)
	StopCanary(ctx context.Context, accountID, name string) (api.AgentContextCanary, error)
}

// CanaryResolver resolves name@live for a context run through the
// package's canary (§7.2).
type CanaryResolver interface {
	ResolveForRun(ctx context.Context, accountID, name string, version int, runKey string) (api.AgentContextResolution, error)
}

var (
	_ EvaluationStore = (*store.Store)(nil)
	_ CanaryResolver  = (*store.Store)(nil)
)

func (h *Handler) evaluationStore(w http.ResponseWriter) (EvaluationStore, bool) {
	s, ok := h.store(w)
	if !ok {
		return nil, false
	}
	e, ok := s.(EvaluationStore)
	if !ok {
		problem(w, http.StatusServiceUnavailable, "agent_contexts_unavailable", "Context evaluations are unavailable on this control-plane host")
		return nil, false
	}
	return e, true
}

// failEvaluation maps evaluation and canary errors; anything else goes to
// fail.
func (h *Handler) failEvaluation(w http.ResponseWriter, r *http.Request, operation string, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, store.ErrEvaluationsLimit):
		problem(w, http.StatusTooManyRequests, "agent_context_evaluations_limit",
			"The account started as many context evaluations as allowed in the last 24 hours")
	case errors.Is(err, store.ErrJudgeUnavailable):
		problem(w, http.StatusUnprocessableEntity, "agent_context_judge_unavailable", "judge_integration must name one of the account's AI integrations")
	case errors.Is(err, store.ErrCandidateIsLive):
		problem(w, http.StatusConflict, "agent_context_candidate_is_live", "The candidate version is the live version; name another version")
	case errors.Is(err, store.ErrPinnedTooLarge):
		problem(w, http.StatusUnprocessableEntity, "agent_context_pinned_too_large",
			"The candidate's pinned files are too large to inject; pin fewer files")
	default:
		return h.fail(w, r, operation, err)
	}
	return true
}

// CreateEvaluation answers POST /v1/agent-context-packages/{name}/evaluations.
func (h *Handler) CreateEvaluation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, ok := pathName(w, r)
	if !ok {
		return
	}
	var req api.AgentContextEvaluationRequest
	if err := httpkit.DecodeJSONSized(r, &req, 4<<10); err != nil {
		problem(w, http.StatusBadRequest, api.CodeValidation,
			`The body must be {"version" or "proposal", "judge_integration", "judge_model", "sample_size"?, "max_loss_rate"?}`)
		return
	}
	s, ok := h.evaluationStore(w)
	if !ok {
		return
	}
	e, err := s.CreateEvaluation(r.Context(), acct.ID, name, req)
	if h.failEvaluation(w, r, "create context evaluation", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusAccepted, e)
}

// ListEvaluations answers GET /v1/agent-context-packages/{name}/evaluations.
func (h *Handler) ListEvaluations(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, ok := pathName(w, r)
	if !ok {
		return
	}
	s, ok := h.evaluationStore(w)
	if !ok {
		return
	}
	list, err := s.ListEvaluations(r.Context(), acct.ID, name)
	if h.failEvaluation(w, r, "list context evaluations", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.AgentContextEvaluationList{Evaluations: list})
}

// Evaluation answers GET /v1/agent-context-packages/{name}/evaluations/{id}.
func (h *Handler) Evaluation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, ok := pathName(w, r)
	if !ok {
		return
	}
	s, ok := h.evaluationStore(w)
	if !ok {
		return
	}
	e, err := s.Evaluation(r.Context(), acct.ID, name, r.PathValue("id"))
	if h.failEvaluation(w, r, "get context evaluation", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, e)
}

// PutCanary answers PUT /v1/agent-context-packages/{name}/canary.
func (h *Handler) PutCanary(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, ok := pathName(w, r)
	if !ok {
		return
	}
	var req api.PutAgentContextCanaryRequest
	if err := httpkit.DecodeJSONSized(r, &req, 4<<10); err != nil {
		problem(w, http.StatusBadRequest, api.CodeValidation, `The body must be {"version", "percent", thresholds?}`)
		return
	}
	s, ok := h.evaluationStore(w)
	if !ok {
		return
	}
	c, err := s.PutCanary(r.Context(), acct.ID, name, req)
	if h.failEvaluation(w, r, "start context canary", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, c)
}

// Canary answers GET /v1/agent-context-packages/{name}/canary.
func (h *Handler) Canary(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.canary(w, r, acct, false)
}

// StopCanary answers DELETE /v1/agent-context-packages/{name}/canary.
func (h *Handler) StopCanary(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.canary(w, r, acct, true)
}

func (h *Handler) canary(w http.ResponseWriter, r *http.Request, acct state.Account, stop bool) {
	name, ok := pathName(w, r)
	if !ok {
		return
	}
	s, ok := h.evaluationStore(w)
	if !ok {
		return
	}
	get := s.Canary
	if stop {
		get = s.StopCanary
	}
	c, err := get(r.Context(), acct.ID, name)
	if h.failEvaluation(w, r, "context canary", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, c)
}

// CanaryJudge is the store side of judging canaries and sweeping old
// evaluations.
type CanaryJudge interface {
	JudgeCanaries(ctx context.Context, limit int) (int, error)
}

// HostedOutcomeRecorder is the optional store side of giving finished
// hosted agent runs their outcome (amendment 10).
type HostedOutcomeRecorder interface {
	RecordAgentRunOutcomes(ctx context.Context, now time.Time, limit int) (int64, error)
}

// EvaluationSweeper removes finished evaluations past their retention.
type EvaluationSweeper interface {
	SweepEvaluations(ctx context.Context, now time.Time, batch int) (int64, error)
}

// RunCanaryJudge judges active canaries every
// api.AgentContextCanaryJudgeIntervalSeconds until ctx ends, rolling back
// those that do worse than live.
func RunCanaryJudge(ctx context.Context, s CanaryJudge, log *slog.Logger) {
	ticker := time.NewTicker(api.AgentContextCanaryJudgeIntervalSeconds * time.Second)
	defer ticker.Stop()
	for {
		// Outcomes first, so a verdict counts the hosted runs that just ended.
		if o, ok := s.(HostedOutcomeRecorder); ok {
			if _, err := o.RecordAgentRunOutcomes(ctx, time.Now().UTC(), 500); err != nil && ctx.Err() == nil && log != nil {
				log.Warn("agent contexts: record hosted run outcomes failed", "err", err)
			}
		}
		n, err := s.JudgeCanaries(ctx, 500)
		switch {
		case err != nil && ctx.Err() == nil && log != nil:
			log.Warn("agent contexts: judge canaries failed", "err", err)
		case n > 0 && log != nil:
			log.Info("agent contexts: canaries rolled back", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
