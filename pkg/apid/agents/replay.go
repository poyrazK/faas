// adr: 20261223120000
package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// GetRunInputs handles GET /v1/agent-runs/{id}/inputs: what the run was
// started with, for a test case made from it.
func (h *Handler) GetRunInputs(w http.ResponseWriter, r *http.Request, acct state.Account) {
	run, err := h.Store.Run(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.get", err))
		return
	}
	out := api.AgentRunInputs{Prompt: run.Prompt, Inputs: run.Inputs}
	if len(out.Inputs) == 0 {
		out.Inputs = json.RawMessage(`{}`)
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// replayRequest makes a replay a test run: it may act no more than one. The
// past run brings its inputs, so the request may not.
func replayRequest(body *api.CreateAgentDevRunRequest) *api.Problem {
	if body.ReplayOf == "" {
		return nil
	}
	if _, err := uuid.Parse(body.ReplayOf); err != nil {
		return api.ErrValidation("replay_of must be a run ID")
	}
	if len(body.Inputs) > 0 || body.Checkout != nil || body.GitHub != nil || body.SourceSHA256 != "" || body.Deliver {
		return api.ErrValidation("a replay takes its inputs and checkout from the run in replay_of, and makes no deliveries")
	}
	if body.Test == nil {
		body.Test = &api.AgentDevTest{}
	}
	return nil
}

// replayAdmission starts the run from what the past run started from, its pull
// request or issue included: the run reads the title and the diff, and
// delivers nothing there. It belongs to no tenant, and starts tainted when
// the past run did.
func (h *Handler) replayAdmission(ctx context.Context, store DevRunStore, acct state.Account, agent, id string, a *agentstore.Admission) *api.Problem {
	past, err := h.Store.Run(ctx, acct.ID, id)
	if err != nil {
		return h.problem(acct, "agent_run.get", err)
	}
	switch {
	case past.AgentName != agent:
		return api.ErrValidation(fmt.Sprintf("run %s is of agent %q, not %q", past.ID, past.AgentName, agent))
	case past.ContinuedFrom != "":
		return api.ErrValidation("the run continued another one; its workspace is not part of a replay")
	case past.Trigger == api.AgentRunTriggerDev:
		return api.ErrValidation("a dev run cannot be replayed: its working files are not kept with it")
	}
	untrusted, err := store.RunInputUntrusted(ctx, acct.ID, past.ID)
	if err != nil {
		return h.problem(acct, "agent_run.get", err)
	}
	a.Prompt, a.Inputs, a.Checkout, a.Context, a.InputUntrusted = past.Prompt, past.Inputs, past.Checkout, past.Context, untrusted
	// The account's installation may be another one by now; admission finds it.
	if a.Checkout != nil {
		checkout := *a.Checkout
		checkout.InstallationID = 0
		a.Checkout = &checkout
	}
	if past.GitHub != nil {
		a.GitHub = &agentstore.GitHubTarget{Repository: past.GitHub.Repository, Number: past.GitHub.Number}
	}
	return h.runContextProblem(acct, *a)
}
