// adr: 20261224162000
package agents

import (
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/agentfanout"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// validFanout checks a fan-out against the plan and the agent it belongs to.
func validFanout(in *api.AgentFanout, plan api.Plan, preset string, integrations map[string]string) (*api.AgentFanout, *api.Problem) {
	if in == nil {
		return nil, nil
	}
	f, err := agentfanout.Normalize(*in, api.AgentFanoutRunsMax[plan.PlanIndex()])
	if err == nil {
		err = agentfanout.Fits(f, preset, integrations)
	}
	if err != nil {
		return nil, invalidFanout(err, plan)
	}
	return &f, nil
}

func invalidFanout(err error, plan api.Plan) *api.Problem {
	var limit *agentfanout.LimitError
	if errors.As(err, &limit) {
		return api.ErrAgentLimit(plan, "AgentFanoutRunsMax", limit.Max, limit.Observed)
	}
	return api.ErrValidation(err.Error())
}

// runFanout puts the request's fan-out on the admission, which checks it
// against the version the run will use.
func (h *Handler) runFanout(acct state.Account, in *api.AgentFanout, a *agentstore.Admission) *api.Problem {
	a.Fanout = in
	return h.fanoutProblem(acct, in)
}

// fanoutProblem refuses a fan-out while it is not released, and a test
// command while runs keep no workspaces. A count of 1 is no fan-out.
func (h *Handler) fanoutProblem(acct state.Account, f *api.AgentFanout) *api.Problem {
	if f == nil || f.Count == 1 {
		return nil
	}
	if h.RunFanoutEnabled == nil || !h.RunFanoutEnabled(acct) {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentRunFanoutUnavailable, "Fan-out is not available yet",
			"agent runs cannot fan out for this account yet; omit fanout")
	}
	return h.runWorkspaceProblem(acct, f.Test != "", false)
}

func fanoutJSON(f *agentstore.Fanout) *api.AgentRunFanout {
	if f == nil {
		return nil
	}
	out := &api.AgentRunFanout{Pick: f.Spec.Pick, Count: f.Spec.Count, AIBudgetMillicents: f.Spec.AIBudgetMillicents, WinnerRunID: f.WinnerRunID,
		PickedBy: f.PickedBy, Reason: f.Reason, Candidates: []api.AgentRunFanoutCandidate{}}
	tests := map[int]string{}
	for _, m := range f.Members {
		switch m.Role {
		case api.AgentFanoutTest:
			tests[m.Ordinal] = m.RunID
		case api.AgentFanoutJudgeRun:
			out.JudgeRunID = m.RunID
		}
	}
	for _, m := range f.Members {
		if m.Role == api.AgentFanoutCandidate {
			out.Candidates = append(out.Candidates, api.AgentRunFanoutCandidate{RunID: m.RunID, Preset: m.Preset, State: m.State,
				Verdict: m.Verdict, Reason: m.Reason, TestRunID: tests[m.Ordinal], ModelSpendMillicents: m.SpentMillicents})
		}
	}
	return out
}
