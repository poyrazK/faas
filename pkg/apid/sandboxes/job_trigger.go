package sandboxes

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type jobTriggerStore interface {
	SandboxJobTrigger(context.Context, string, string) (api.SandboxJobTrigger, error)
	PutSandboxJobTrigger(context.Context, string, string, int64, api.SandboxJobTrigger, int) error
	DeleteSandboxJobTrigger(context.Context, string, string) error
}

var _ jobTriggerStore = (*agentstore.Store)(nil)

// JobTrigger serves the trigger that runs a definition on pull requests, pushes
// and a schedule (ADR-20261223224611). Reading and removing one work while the
// feature is switched off.
func (h *Handler) JobTrigger(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h.definitions(w) == nil {
		return
	}
	store, ok := h.Jobs.(jobTriggerStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("sandbox job trigger storage is unavailable"))
		return
	}
	name := r.PathValue("name")
	if prob := api.ValidateSandboxJobDefinitionRef(name, 0); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if r.URL.RawQuery != "" {
		api.WriteProblem(w, api.ErrValidation("a trigger applies to the whole definition and accepts no query parameters"))
		return
	}
	switch r.Method {
	case http.MethodGet:
		trigger, err := store.SandboxJobTrigger(r.Context(), acct.ID, name)
		if err != nil {
			h.triggerError(w, acct, err)
			return
		}
		httpkit.WriteJSON(w, http.StatusOK, trigger)
	case http.MethodPut:
		h.putJobTrigger(w, r, acct, store, name)
	case http.MethodDelete:
		if err := store.DeleteSandboxJobTrigger(r.Context(), acct.ID, name); err != nil {
			h.triggerError(w, acct, err)
			return
		}
		h.auditTrigger(r.Context(), "sandbox.job_definition.trigger_removed", acct.ID, map[string]any{"name": name})
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (h *Handler) putJobTrigger(w http.ResponseWriter, r *http.Request, acct state.Account, store jobTriggerStore, name string) {
	if !h.JobPullRequests || h.TriggerRepository == nil {
		api.WriteProblem(w, api.ErrSandboxUnsupported("trigger", "sandbox jobs on GitHub events are unavailable on this control plane"))
		return
	}
	var trigger api.SandboxJobTrigger
	if !httpkit.DecodeJSONLimit(w, r, &trigger, requestMaxBytes) {
		return
	}
	if prob := trigger.Validate(); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if trigger.Schedule != nil {
		schedule, err := trigger.Schedule.After(h.now())
		if err != nil {
			api.WriteProblem(w, api.ErrValidation("schedule.cron has no next run"))
			return
		}
		trigger.Schedule = &schedule
	}
	if trigger.AllowSecrets {
		if !h.JobTriggerSecrets {
			api.WriteProblem(w, api.ErrSandboxUnsupported("allow_secrets", "secrets for sandbox jobs on GitHub events are unavailable on this control plane"))
			return
		}
		// This consent covers later runs, which no credential of the account starts.
		if prob := h.JobSecrets.authorize(r); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	}
	limit := api.SandboxJobTriggersMax[acct.Plan.PlanIndex()]
	if limit == 0 {
		api.WriteProblem(w, api.ErrAgentLimit(acct.Plan, "SandboxJobTriggersMax", 0, 1))
		return
	}
	def, ok := h.readDefinition(w, r, acct, 0)
	if !ok {
		return
	}
	if prob := def.Spec.ValidateTrigger(trigger.AllowSecrets); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if trigger.Workflow != "" {
		if prob := h.checkTriggerWorkflow(r.Context(), acct, def, trigger); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	}
	// Events are matched by GitHub's repository ID, which a rename or a
	// transfer keeps. The name is stored for display.
	source, repositoryID, prob := h.TriggerRepository(r.Context(), acct, api.SandboxCheckoutRequest{Repository: trigger.Repository, InstallationID: trigger.InstallationID})
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if repositoryID <= 0 {
		api.WriteProblem(w, api.ErrSourceRefUnavailable("GitHub did not report the repository's ID"))
		return
	}
	trigger.Repository, trigger.InstallationID = source.Repository, source.InstallationID
	err := store.PutSandboxJobTrigger(r.Context(), acct.ID, name, repositoryID, trigger, limit)
	if errors.Is(err, agentstore.ErrSandboxJobTriggerLimit) {
		api.WriteProblem(w, api.ErrAgentLimit(acct.Plan, "SandboxJobTriggersMax", limit, limit+1))
		return
	}
	if err != nil {
		h.triggerError(w, acct, err)
		return
	}
	h.auditTrigger(r.Context(), "sandbox.job_definition.trigger_set", acct.ID, map[string]any{
		"name": name, "repository": trigger.Repository, "repository_id": repositoryID, "installation_id": trigger.InstallationID, "base_branches": trigger.BaseBranches,
		"push_branches": trigger.PushBranches, "skip_pull_requests": trigger.SkipPullRequests, "schedule": trigger.Schedule, "matrix": trigger.Matrix, "workflow": trigger.Workflow, "changes": trigger.Changes, "merge_result": trigger.MergeResult, "skip_failure_email": trigger.SkipFailureEmail, "allow_secrets": trigger.AllowSecrets,
	})
	httpkit.WriteJSON(w, http.StatusOK, h.withBranchProtection(r.Context(), acct.ID, trigger))
}

func (h *Handler) triggerError(w http.ResponseWriter, acct state.Account, err error) {
	if errors.Is(err, agentstore.ErrSandboxJobTriggerNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeSandboxJobTriggerNotFound, "Trigger not found", "This definition has no trigger."))
		return
	}
	h.definitionError(w, acct, err)
}

func (h *Handler) auditTrigger(ctx context.Context, event, account string, fields map[string]any) {
	if h.Audit != nil {
		h.Audit(ctx, event, account, fields)
	}
}
