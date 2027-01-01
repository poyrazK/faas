package agentcontexts

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// UsageStore is the usage report part of the store (ADR-20261218233807
// amendment 14).
type UsageStore interface {
	Usage(ctx context.Context, accountID, name string, version int, since time.Time) (api.AgentContextUsage, error)
}

var _ UsageStore = (*store.Store)(nil)

// Usage answers GET /v1/agent-context-packages/{name}/usage: which files of a
// version its runs used. The window is at most the plan's run retention,
// which is also the default.
func (h *Handler) Usage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, ok := pathName(w, r)
	if !ok {
		return
	}
	version := 0
	if v := r.URL.Query().Get("version"); v != "" {
		if version, ok = parseVersion(v); !ok {
			problem(w, http.StatusBadRequest, api.CodeValidation, "version must be a positive integer or live")
			return
		}
	}
	limits, _ := api.LimitsFor(acct.Plan)
	kept := max(limits.AgentContextRunRetentionDays, 1)
	days := kept
	if v := r.URL.Query().Get("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > kept {
			problem(w, http.StatusBadRequest, api.CodeValidation, "days must be 1 to "+strconv.Itoa(kept)+", as long as your plan keeps runs")
			return
		}
		days = n
	}
	s, ok := h.store(w)
	if !ok {
		return
	}
	usage, ok := s.(UsageStore)
	if !ok {
		problem(w, http.StatusServiceUnavailable, "agent_contexts_unavailable", "Usage reports are unavailable on this control-plane host")
		return
	}
	out, err := usage.Usage(r.Context(), acct.ID, name, version, time.Now().UTC().AddDate(0, 0, -days))
	if h.fail(w, r, "report context usage", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}
