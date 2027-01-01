// adr: 20261222121500
package agents

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// StatsStore is the store side of agent statistics; *agentstore.Store
// implements it.
type StatsStore interface {
	Stats(ctx context.Context, accountID, name string, since time.Time) (api.AgentStats, error)
	DailyStats(ctx context.Context, accountID, name string, since time.Time) ([]api.AgentDayStats, error)
}

// GetStats handles GET /v1/agents/{agent}/stats.
func (h *Handler) GetStats(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.Store.(StatsStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("agent statistics are unavailable on this control-plane host"))
		return
	}
	days := api.AgentStatsDaysDefault
	if raw := r.URL.Query().Get("days"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > api.AgentStatsDaysMax {
			api.WriteProblem(w, api.ErrValidation("days must be between 1 and "+strconv.Itoa(api.AgentStatsDaysMax)))
			return
		}
		days = n
	}
	since := time.Now().UTC().AddDate(0, 0, -days)
	stats, err := store.Stats(r.Context(), acct.ID, r.PathValue("agent"), since)
	if daily, _ := strconv.ParseBool(r.URL.Query().Get("daily")); err == nil && daily {
		stats.Daily, err = store.DailyStats(r.Context(), acct.ID, r.PathValue("agent"), since)
	}
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent.stats", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, stats)
}
