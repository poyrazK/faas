// adr: 20270101112736
package agents

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/agentscripts"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Scripts of an agent (ADR-20270101112736): a run that names one follows it
// in place of the agent's harness.

// ScriptStore holds scripts; *agentstore.Store implements it.
type ScriptStore interface {
	PutScript(ctx context.Context, accountID, agent, name, source string, limit int) (agentstore.Script, error)
	Scripts(ctx context.Context, accountID, agent string) ([]agentstore.Script, error)
	Script(ctx context.Context, accountID, agent, name string) (agentstore.Script, error)
	DeleteScript(ctx context.Context, accountID, agent, name string) error
}

// scriptsOff refuses scripts while they are not released to the account.
func (h *Handler) scriptsOff(acct state.Account) *api.Problem {
	if h.Scripts != nil && h.ScriptsEnabled != nil && h.ScriptsEnabled(acct) {
		return nil
	}
	return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentScriptsUnavailable, "Agent scripts are not available yet",
		"scripts of agents are not available to this account yet; leave script out to have the agent do the work")
}

// ScriptRoute serves a script route of the API.
func (h *Handler) ScriptRoute(serve func(*Handler, http.ResponseWriter, *http.Request, state.Account), w http.ResponseWriter, r *http.Request, acct state.Account) {
	if prob := h.scriptsOff(acct); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	serve(h, w, r, acct)
}

// PutScript handles PUT /v1/agents/{agent}/scripts/{name}.
func (h *Handler) PutScript(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var body api.PutAgentScriptRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.AgentRequestMaxBytes) {
		return
	}
	agent, name := r.PathValue("agent"), r.PathValue("name")
	prob := validScriptName(name)
	if prob == nil && body.Source == "" {
		prob = api.ErrValidation("source must be a Python script")
	}
	if prob == nil {
		prob = validText("source", body.Source, api.AgentScriptMaxBytes)
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	script, err := h.Scripts.PutScript(r.Context(), acct.ID, agent, name, body.Source, api.AgentScriptsMax[acct.Plan.PlanIndex()])
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_script.put", err))
		return
	}
	h.Audit(r.Context(), "agent_script.put", acct.ID, map[string]any{"agent": agent, "script": name, "revision": script.Revision})
	httpkit.WriteJSON(w, http.StatusOK, scriptJSON(script, true))
}

func validScriptName(name string) *api.Problem {
	if agentscripts.ValidName(name) {
		return nil
	}
	return api.ErrValidation("a script's name is 1-63 lowercase letters, digits and dashes, starting and ending with a letter or digit")
}

func scriptJSON(s agentstore.Script, source bool) api.AgentScript {
	out := api.AgentScript{Name: s.Name, Revision: s.Revision, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt}
	if source {
		out.Source = s.Source
	}
	return out
}

// ListScripts handles GET /v1/agents/{agent}/scripts.
func (h *Handler) ListScripts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scripts, err := h.Scripts.Scripts(r.Context(), acct.ID, r.PathValue("agent"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_script.list", err))
		return
	}
	out := api.AgentScriptList{Items: make([]api.AgentScript, 0, len(scripts))}
	for _, s := range scripts {
		out.Items = append(out.Items, scriptJSON(s, false))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetScript handles GET /v1/agents/{agent}/scripts/{name}.
func (h *Handler) GetScript(w http.ResponseWriter, r *http.Request, acct state.Account) {
	script, err := h.Scripts.Script(r.Context(), acct.ID, r.PathValue("agent"), r.PathValue("name"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_script.get", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, scriptJSON(script, true))
}

// DeleteScript handles DELETE /v1/agents/{agent}/scripts/{name}.
func (h *Handler) DeleteScript(w http.ResponseWriter, r *http.Request, acct state.Account) {
	agent, name := r.PathValue("agent"), r.PathValue("name")
	if err := h.Scripts.DeleteScript(r.Context(), acct.ID, agent, name); err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_script.delete", err))
		return
	}
	h.Audit(r.Context(), "agent_script.deleted", acct.ID, map[string]any{"agent": agent, "script": name})
	w.WriteHeader(http.StatusNoContent)
}

// runScript checks a run's script. Its steps are fixed, so it takes nothing
// that only tells an agent what to do.
func (h *Handler) runScript(acct state.Account, in api.CreateAgentRunRequest, a *agentstore.Admission) *api.Problem {
	if in.Script == "" {
		return nil
	}
	if prob := h.scriptsOff(acct); prob != nil {
		return prob
	}
	if prob := validScriptName(in.Script); prob != nil {
		return prob
	}
	switch {
	case in.Prompt != nil:
		return api.ErrValidation("a run with a script takes no prompt: put what changes from run to run in inputs")
	case in.ContinueFrom != "":
		return api.ErrValidation("a run with a script starts afresh; omit continue_from")
	case in.Fanout != nil:
		return api.ErrValidation("a run with a script runs once; omit fanout")
	}
	a.Script = in.Script
	return nil
}

func scriptProblem(err error) *api.Problem {
	switch {
	case errors.Is(err, agentstore.ErrScriptNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeAgentScriptNotFound, "Script not found", "the agent has no such script")
	case errors.Is(err, agentstore.ErrScriptHarness):
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentScriptUnsupported, "The agent cannot run scripts",
			"scripts run only for agents that use a preset without an image of their own")
	case errors.Is(err, agentstore.ErrScriptResultSchema):
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentScriptUnsupported, "The agent has no result schema",
			"a script needs a result_schema on the agent's version, so that a wrong result fails the run")
	}
	return nil
}

func runScriptJSON(r agentstore.Run) *api.AgentRunScript {
	if r.Script == nil {
		return nil
	}
	out := &api.AgentRunScript{Name: r.Script.Name, Revision: r.Script.Revision, StoppedAtStep: r.Script.StoppedAtStep,
		State: api.AgentRunScriptInterrupted}
	switch {
	case r.State == agentstore.StateSucceeded:
		out.State = api.AgentRunScriptCompleted
	case r.OutcomeCode == api.AgentOutcomeScriptStopped || r.OutcomeCode == api.AgentOutcomeResultSchema:
		out.State = api.AgentRunScriptStopped
	case r.FinishedAt == nil:
		out.State = api.AgentRunScriptRunning
	}
	return out
}
