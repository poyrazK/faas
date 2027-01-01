// adr: 20261223120000
package agents

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// RolloutStore is the store side of gradual rollouts (§11); *agentstore.Store
// implements it.
type RolloutStore interface {
	Rollout(ctx context.Context, accountID, name string) (api.AgentRollout, error)
	ChangeRollout(ctx context.Context, accountID, name, action string) (api.AgentRollout, error)
	JudgeRollouts(ctx context.Context, wait time.Duration, limit int) ([]agentstore.DecidedRollout, error)
}

func (h *Handler) rolloutStore(w http.ResponseWriter) (RolloutStore, bool) {
	store, ok := h.Store.(RolloutStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("agent rollouts are unavailable on this control-plane host"))
	}
	return store, ok
}

// GetRollout handles GET /v1/agents/{agent}/rollout.
func (h *Handler) GetRollout(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.rolloutStore(w)
	if !ok {
		return
	}
	rollout, err := store.Rollout(r.Context(), acct.ID, r.PathValue("agent"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent.rollout", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, rollout)
}

// ChangeRollout handles POST /v1/agents/{agent}/rollout: a person ends the
// rollout, whatever its runs say.
func (h *Handler) ChangeRollout(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.rolloutStore(w)
	if !ok {
		return
	}
	var body api.AgentRolloutRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.AgentRequestMaxBytes) {
		return
	}
	if body.Action != api.AgentRolloutPromote && body.Action != api.AgentRolloutRollback {
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("action must be %s or %s", api.AgentRolloutPromote, api.AgentRolloutRollback)))
		return
	}
	rollout, err := store.ChangeRollout(r.Context(), acct.ID, r.PathValue("agent"), body.Action)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent.rollout", err))
		return
	}
	h.auditRollout(r.Context(), acct.ID, rollout)
	httpkit.WriteJSON(w, http.StatusOK, rollout)
}

func (h *Handler) auditRollout(ctx context.Context, accountID string, r api.AgentRollout) {
	h.Audit(ctx, "agent_rollout."+r.State, accountID, map[string]any{"agent": r.Agent, "reason": r.Reason,
		"from_version": r.Old.Version, "to_version": r.New.Version})
}

// RunRollouts judges running rollouts until ctx ends. Replicas share the work.
func (h *Handler) RunRollouts(ctx context.Context) {
	store, ok := h.Store.(RolloutStore)
	if !ok {
		return
	}
	ticker := time.NewTicker(api.AgentRolloutPoll)
	defer ticker.Stop()
	for {
		h.judgeRollouts(ctx, store)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (h *Handler) judgeRollouts(ctx context.Context, store RolloutStore) {
	decided, err := store.JudgeRollouts(ctx, api.AgentRolloutCheck, api.AgentRolloutBatch)
	for _, d := range decided {
		h.auditRollout(ctx, d.AccountID, d.AgentRollout)
	}
	if err != nil && ctx.Err() == nil {
		h.Log.Warn("agents: judge rollouts", slog.Any("err", err))
	}
}
