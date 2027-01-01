package sandboxes

// adr: 20261227171500 — a persistent session sets how long it stays paused
// before it is deleted.

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// validPausedRetention admits a create's paused_retention_s; 0 is the plan's.
func (h *Handler) validPausedRetention(a *agentstore.SandboxAdmission, seconds int64) *api.Problem {
	if seconds == 0 {
		return nil
	}
	if prob := h.pausedRetentionProblem(a.Kind, seconds); prob != nil {
		return prob
	}
	a.PausedRetentionSec = seconds
	return nil
}

// validPausedRetentionChange admits a change to paused_retention_s, where 0
// goes back to the plan's. A plan without persistent sessions stores its
// paused ones for a limited time, so it changes nothing.
func (h *Handler) validPausedRetentionChange(acct state.Account, sb agentstore.Sandbox, seconds int64) *api.Problem {
	if max := api.SandboxPersistentMax[acct.Plan.PlanIndex()]; max == 0 {
		return api.ErrAgentLimit(acct.Plan, "SandboxPersistentMax", max, 1)
	}
	return h.pausedRetentionProblem(sb.Kind, seconds)
}

func (h *Handler) pausedRetentionProblem(kind string, seconds int64) *api.Problem {
	switch {
	case !h.PausedRetention:
		return api.ErrSandboxUnsupported("paused_retention_s", "a session's own paused retention is not available on this platform yet; paused sessions are kept for the plan's SandboxPausedRetentionDays")
	case kind != api.SandboxKindPersistent:
		return api.ErrValidation("paused_retention_s is for persistent sessions; an ephemeral one does not pause")
	case seconds != 0 && (seconds < api.SandboxPausedRetentionMinSec || seconds > api.SandboxPausedRetentionMaxSec):
		return api.ErrValidation(fmt.Sprintf("paused_retention_s must be %d (1 hour) to %d (100 years); got %d",
			api.SandboxPausedRetentionMinSec, api.SandboxPausedRetentionMaxSec, seconds))
	}
	return nil
}

func (h *Handler) setPausedRetention(ctx context.Context, acct state.Account, sb agentstore.Sandbox, seconds int64) (agentstore.Sandbox, error) {
	plan := time.Duration(api.SandboxPausedRetentionDays[acct.Plan.PlanIndex()]) * 24 * time.Hour
	out, err := h.Store.SetSandboxPausedRetention(ctx, acct.ID, sb.ID, seconds, plan)
	if err == nil {
		h.audit(ctx, "sandbox.paused_retention_set", out)
	}
	return out, err
}
