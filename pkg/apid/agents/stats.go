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
	TestSuggestions(ctx context.Context, accountID, name string, since time.Time, scoreBelow float64) (api.AgentTestSuggestions, error)
}

// GetStats handles GET /v1/agents/{agent}/stats.
func (h *Handler) GetStats(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.Store.(StatsStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("agent statistics are unavailable on this control-plane host"))
		return
	}
	since, prob := statsSince(r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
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

// statsSince reads how many days to look back.
func statsSince(r *http.Request) (time.Time, *api.Problem) {
	days := api.AgentStatsDaysDefault
	if raw := r.URL.Query().Get("days"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > api.AgentStatsDaysMax {
			return time.Time{}, api.ErrValidation("days must be between 1 and " + strconv.Itoa(api.AgentStatsDaysMax))
		}
		days = n
	}
	return time.Now().UTC().AddDate(0, 0, -days), nil
}

// GetTestSuggestions handles GET /v1/agents/{agent}/test-suggestions
// (ADR-20261223120000 amendment).
func (h *Handler) GetTestSuggestions(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.Store.(StatsStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("agent statistics are unavailable on this control-plane host"))
		return
	}
	since, prob := statsSince(r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	below := api.AgentTestSuggestionScoreBelow
	if raw := r.URL.Query().Get("score_below"); raw != "" {
		value, err := strconv.ParseFloat(raw, 64)
		if err != nil || !(value >= 0 && value <= 1) {
			api.WriteProblem(w, api.ErrValidation("score_below must be a number from 0 to 1"))
			return
		}
		below = value
	}
	out, err := store.TestSuggestions(r.Context(), acct.ID, r.PathValue("agent"), since, below)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent.test_suggestions", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}
