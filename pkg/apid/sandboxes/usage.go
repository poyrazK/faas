package sandboxes

// A session's usage (ADR-20261129120000 §3): vmmd's measured memory, kept
// by agentd in sandbox_session_usage, with an estimated compute cost at a
// placeholder price. Nothing bills sandboxes yet.

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// UsageStore reads a session's recorded usage; *agentstore.Store
// implements it.
type UsageStore interface {
	SandboxSessionUsage(ctx context.Context, accountID, id string) (agentstore.SandboxUsage, bool, error)
}

// Usage handles GET /v1/sandboxes/{id}/usage. A session vmmd has not
// measured yet answers zeros.
func (h *Handler) Usage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	sb, err := h.Store.Sandbox(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.usage", err))
		return
	}
	usage, prob := h.usage(r.Context(), acct, sb)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if usage == nil {
		usage = &api.SandboxUsage{StoredBytes: sb.StoredBytes, Estimate: api.SandboxUsageEstimateFor(0)}
	}
	httpkit.WriteJSON(w, http.StatusOK, usage)
}

// usage is the session's usage view, nil when nothing was recorded.
func (h *Handler) usage(ctx context.Context, acct state.Account, sb agentstore.Sandbox) (*api.SandboxUsage, *api.Problem) {
	store, ok := h.Store.(UsageStore)
	if !ok {
		return nil, api.ErrSandboxUnsupported("usage", "session usage is unavailable on this control-plane host")
	}
	u, found, err := store.SandboxSessionUsage(ctx, acct.ID, sb.ID)
	if err != nil {
		return nil, h.problem(acct, "sandbox.usage", err)
	}
	if !found {
		return nil, nil
	}
	return &api.SandboxUsage{MeasuredMS: u.MeasuredMillis, FrozenMS: u.FrozenMillis, BillableMBMS: u.BillableMBMillis,
		PeakPrivateMB: u.PeakPrivateMB, StoredBytes: sb.StoredBytes, Final: u.Final,
		Estimate: api.SandboxUsageEstimateFor(u.BillableMBMillis)}, nil
}
