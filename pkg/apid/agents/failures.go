package agents

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// ListFailures handles GET /v1/agents/{agent}/failures: the agent's failed
// runs, grouped by how they failed (ADR-20261224201600 §1).
func (h *Handler) ListFailures(w http.ResponseWriter, r *http.Request, acct state.Account) {
	days := api.AgentInsightDaysDefault
	if raw := r.URL.Query().Get("days"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > api.AgentInsightDaysMax {
			api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("days must be between 1 and %d", api.AgentInsightDaysMax)))
			return
		}
		days = n
	}
	agent := r.PathValue("agent")
	found, err := h.Store.RunFailures(r.Context(), acct.ID, agent, days)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent.failures", err))
		return
	}
	out := api.AgentRunFailures{Agent: agent, Days: days, FinishedRuns: found.Finished, FailedRuns: found.Failed,
		Groups: make([]api.AgentRunFailureGroup, 0, len(found.Groups))}
	for _, g := range found.Groups {
		out.GroupedRuns += g.Runs
		out.Groups = append(out.Groups, failureGroupJSON(g))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func failureGroupJSON(g agentstore.RunFailureGroup) api.AgentRunFailureGroup {
	status := api.AgentFailureOpen
	if g.Resolved {
		status = api.AgentFailureResolved
	}
	return api.AgentRunFailureGroup{ID: g.ID, Status: status, State: g.State, OutcomeCode: g.OutcomeCode,
		Message: g.Message, ExitCode: g.ExitCode, Tool: g.Tool, ToolStatus: g.ToolStatus, Runs: g.Runs, Tenants: g.Tenants,
		FirstSeenAt: g.FirstSeen, LastSeenAt: g.LastSeen, FirstVersion: g.FirstVersion, LastVersion: g.LastVersion, RunIDs: g.RunIDs}
}
