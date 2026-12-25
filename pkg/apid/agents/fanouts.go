// adr: 20261224162000
package agents

import (
	"context"
	"errors"
	"maps"
	"net/http"

	"github.com/onebox-faas/faas/pkg/agentfanout"
	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// validFanout checks a fan-out against the plan and the agent it belongs to.
func validFanout(in *api.AgentFanout, plan api.Plan, preset string, integrations map[string]string) (*api.AgentFanout, *api.Problem) {
	if in == nil {
		return nil, nil
	}
	f, err := agentfanout.Normalize(*in, plan)
	if err == nil {
		err = agentfanout.Fits(f, preset, integrations)
	}
	var limit *agentfanout.LimitError
	if errors.As(err, &limit) {
		return nil, api.ErrAgentLimit(plan, "AgentFanoutRunsMax", limit.Max, limit.Observed)
	}
	if err != nil {
		return nil, api.ErrValidation(err.Error())
	}
	return &f, nil
}

// fanoutModels are the providers an agent may name an integration for: its
// harness's, and those of the presets its fan-out runs.
func fanoutModels(models map[string]string, f *api.AgentFanout) map[string]string {
	if f == nil {
		return models
	}
	out := maps.Clone(models)
	if out == nil {
		out = map[string]string{}
	}
	for _, name := range agentfanout.Presets(*f) {
		preset, _ := agentpresets.Lookup(name)
		for provider, variable := range preset.Models {
			if out[provider] == "" {
				out[provider] = variable
			}
		}
	}
	return out
}

// runFanout puts the request's fan-out on the admission, checked against the
// version the run will use.
func (h *Handler) runFanout(ctx context.Context, acct state.Account, in *api.AgentFanout, a *agentstore.Admission) *api.Problem {
	if in == nil {
		return nil
	}
	_, version, err := h.Store.Agent(ctx, acct.ID, a.Agent)
	if err == nil && a.Version > 0 {
		version, err = h.Store.Version(ctx, acct.ID, a.Agent, a.Version)
	}
	if err != nil {
		return h.problem(acct, "agent_run.create", err)
	}
	f, prob := validFanout(in, acct.Plan, version.Harness.Preset, version.Integrations)
	if prob == nil {
		prob = h.fanoutProblem(acct, f)
	}
	if prob == nil && f.Test != "" && a.Context != nil {
		prob = api.ErrValidation("fanout.test needs the run's files, and a run with a context keeps none; use a checkout, or checks")
	}
	a.Fanout = f
	return prob
}

// fanoutProblem refuses a fan-out while it is not released, and a test
// command while runs keep no workspaces. One run is never a fan-out.
func (h *Handler) fanoutProblem(acct state.Account, f *api.AgentFanout) *api.Problem {
	if f == nil || f.Count < 2 {
		return nil
	}
	if h.RunFanoutEnabled == nil || !h.RunFanoutEnabled(acct) {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentRunFanoutUnavailable, "Fan-out is not available yet",
			"agent runs cannot fan out for this account yet; omit fanout")
	}
	return h.runWorkspaceProblem(acct, f.Test != "")
}

func fanoutJSON(f *agentstore.Fanout) *api.AgentRunFanout {
	if f == nil {
		return nil
	}
	out := &api.AgentRunFanout{Pick: f.Spec.Pick, AIBudgetMillicents: f.Spec.AIBudgetMillicents, WinnerRunID: f.WinnerRunID,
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
