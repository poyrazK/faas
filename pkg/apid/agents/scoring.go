// adr: 20261222121500
package agents

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Automatic scoring (amendment 8): a version names a model that grades a
// sample of its succeeded runs. outboundd grades them; apid checks the
// settings and shows what became of the runs.

// ScoringStore reads what grading did; *agentstore.Store implements it.
type ScoringStore interface {
	Scoring(ctx context.Context, accountID, agent string) (agentstore.ScoringStatus, error)
}

// GetScoring handles GET /v1/agents/{agent}/scoring. It answers while the
// platform flag is off too, so what was spent can always be read.
func (h *Handler) GetScoring(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.Store.(ScoringStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("agent scoring is unavailable on this control-plane host"))
		return
	}
	status, err := store.Scoring(r.Context(), acct.ID, r.PathValue("agent"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent.scoring", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.AgentScoringStatus{Agent: status.Agent, Version: status.Version, Settings: status.Settings,
		SpentMillicents: status.SpentMillicents, GradedToday: status.GradedToday, DailyLimit: api.AgentScoringRunsPerDay[acct.Plan.PlanIndex()], Runs: status.Runs,
		AgentGradeCheck: status.Check})
}

// validScoring checks a version's scoring, and fills in its provider and
// sample.
func validScoring(in *api.AgentScoring, integrations map[string]string) (*api.AgentScoring, *api.Problem) {
	if in == nil {
		return nil, nil
	}
	if err := api.ValidateAgentScoring(*in); err != nil {
		return nil, api.ErrValidation(err.Error())
	}
	out := *in
	if out.Provider == "" && len(integrations) == 1 {
		for out.Provider = range integrations {
		}
	}
	switch {
	case len(integrations) == 0:
		return nil, api.ErrValidation("scoring needs a model integration: the grading model runs on one of the version's own")
	case integrations[out.Provider] == "":
		return nil, api.ErrValidation("scoring.provider must name one of the version's model integrations")
	}
	if out.Sample == 0 {
		out.Sample = api.AgentScoringSampleDefault
	}
	return &out, nil
}

func (h *Handler) scoringProblem(acct state.Account, asked bool) *api.Problem {
	if !asked {
		return nil
	}
	if h.ScoringEnabled == nil || !h.ScoringEnabled(acct) {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentScoringUnavailable, "Automatic scoring is not available yet",
			"leave scoring out of the version until automatic scoring is available to this account")
	}
	if limit := api.AgentScoringRunsPerDay[acct.Plan.PlanIndex()]; limit == 0 {
		return api.ErrAgentLimit(acct.Plan, "AgentScoringRunsPerDay", limit, 1)
	}
	return nil
}
