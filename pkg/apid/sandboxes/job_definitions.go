package sandboxes

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type jobDefinitionStore interface {
	PutSandboxJobDefinitionDraft(context.Context, string, string, api.CreateSandboxJobRequest) (api.SandboxJobDefinition, error)
	SandboxJobDefinitionProtection(context.Context, string, string) (agentstore.SandboxJobProtection, error)
	SetSandboxJobDefinitionProtection(context.Context, string, string, *api.SandboxJobDefinitionProtection) error
	ActivateCheckedSandboxJobDefinition(context.Context, string, string, int, int, string, *api.SandboxJobDefinitionGateResult) (api.SandboxJobDefinition, error)
	PutSandboxJobDefinition(context.Context, string, string, api.CreateSandboxJobRequest) (api.SandboxJobDefinition, error)
	RollbackSandboxJobDefinition(context.Context, string, string, api.SandboxJobDefinitionRollback) (api.SandboxJobDefinition, error)
	SandboxJobDefinition(context.Context, string, string, int) (api.SandboxJobDefinition, error)
	SandboxJobDefinitionHistory(context.Context, string, string, api.SandboxJobDefinitionHistoryOptions) (api.SandboxJobDefinitionHistory, error)
	ListSandboxJobDefinitions(context.Context, string) (api.SandboxJobDefinitionList, error)
	DeleteSandboxJobDefinition(context.Context, string, string) error
}

var _ jobDefinitionStore = (*agentstore.Store)(nil)

func (h *Handler) definitions(w http.ResponseWriter) jobDefinitionStore {
	if !h.JobSteps {
		api.WriteProblem(w, api.ErrSandboxUnsupported("definition", "sandbox job definitions are unavailable on this control plane"))
		return nil
	}
	store, ok := h.Jobs.(jobDefinitionStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("sandbox job definition storage is unavailable"))
		return nil
	}
	return store
}

func definitionRevision(r *http.Request) (int, *api.Problem) {
	q := r.URL.Query()
	if !q.Has("revision") {
		return 0, nil
	}
	n, err := strconv.Atoi(q.Get("revision"))
	if err != nil || len(q["revision"]) != 1 || n < 1 || n > api.SandboxJobDefinitionRevisionsMax {
		return 0, api.ErrValidation("revision must be a positive job definition revision number")
	}
	return n, nil
}

func jobDefinitionConflict() *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeSandboxJobDefinitionConflict, "Sandbox job definition changed", "Review the active revision and protection policy before retrying.")
}

func (h *Handler) definitionError(w http.ResponseWriter, acct state.Account, err error) {
	switch {
	case errors.Is(err, agentstore.ErrNotFound):
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeSandboxJobDefinitionNotFound, "Sandbox job definition not found", "This definition or revision does not exist in the account."))
	case errors.Is(err, agentstore.ErrSandboxJobDefinitionLimit):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeSandboxJobDefinitionLimit, "Sandbox job definition limit reached", "The account has reached its definition or revision limit."))
	case errors.Is(err, agentstore.ErrSandboxJobDefinitionProtected):
		api.WriteProblem(w, protectedDefinition("Stage changes as a draft and promote it under the saved protection policy."))
	case errors.Is(err, agentstore.ErrSandboxJobDefinitionConflict):
		api.WriteProblem(w, jobDefinitionConflict())
	case errors.Is(err, agentstore.ErrSandboxJobDefinitionInUse):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeSandboxJobDefinitionInUse, "Sandbox job definition in use",
			"An unfinished job runs this definition, a stored workflow names it, or it has a trigger. Let the job finish, remove the workflow step, and delete the trigger with DELETE /v1/sandbox-job-definitions/{name}/trigger first."))
	default:
		api.WriteProblem(w, h.problem(acct, "sandbox.job.definition", err))
	}
}

func (h *Handler) PutJobDefinition(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.saveJobDefinition(w, r, acct, false)
}

func (h *Handler) PutJobDefinitionDraft(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.saveJobDefinition(w, r, acct, true)
}

func (h *Handler) saveJobDefinition(w http.ResponseWriter, r *http.Request, acct state.Account, draft bool) {
	if r.URL.RawQuery != "" {
		api.WriteProblem(w, api.ErrValidation("save a draft with PUT on the definition's /draft endpoint"))
		return
	}
	store := h.definitions(w)
	if store == nil {
		return
	}
	name := r.PathValue("name")
	if prob := api.ValidateSandboxJobDefinitionRef(name, 0); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	var spec api.CreateSandboxJobRequest
	if !httpkit.DecodeJSONLimit(w, r, &spec, requestMaxBytes) {
		return
	}
	if prob := spec.ValidateDefinition(); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if spec.Workflow != nil && len(spec.Secrets) > 0 && !h.JobTriggerSecrets {
		api.WriteProblem(w, api.ErrSandboxUnsupported("secrets", "secrets for pipeline stages are unavailable on this control plane"))
		return
	}
	if prob := validNetwork(&agentstore.SandboxAdmission{}, spec.Network, h.WebNetwork); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := jobTimeoutLimit(acct, spec); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	// Store references only. Access and resolved versions are checked again
	// when the definition is checked or run.
	if prob := h.JobSecrets.bind(r, acct.ID, &agentstore.SandboxJobInput{CreateSandboxJobRequest: spec}); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	save := store.PutSandboxJobDefinition
	if draft {
		save = store.PutSandboxJobDefinitionDraft
	}
	ctx := agentstore.WithSandboxJobPublisher(r.Context(), sessionCreator(r, acct))
	def, err := save(ctx, acct.ID, name, spec)
	if err != nil {
		h.definitionError(w, acct, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, def)
}

// DeleteJobDefinition removes a definition and every revision, freeing its
// name. Protected definitions and ones still in use are refused.
func (h *Handler) DeleteJobDefinition(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store := h.definitions(w)
	if store == nil {
		return
	}
	name := r.PathValue("name")
	if prob := api.ValidateSandboxJobDefinitionRef(name, 0); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if r.URL.RawQuery != "" {
		api.WriteProblem(w, api.ErrValidation("deleting removes every revision and accepts no query parameters"))
		return
	}
	if err := store.DeleteSandboxJobDefinition(r.Context(), acct.ID, name); err != nil {
		if errors.Is(err, agentstore.ErrSandboxJobDefinitionProtected) {
			api.WriteProblem(w, protectedDefinition("Remove the definition's protection before deleting it."))
			return
		}
		h.definitionError(w, acct, err)
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.job_definition.deleted", acct.ID, map[string]any{"name": name})
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) RollbackJobDefinition(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store := h.definitions(w)
	if store == nil {
		return
	}
	if r.URL.RawQuery != "" {
		api.WriteProblem(w, api.ErrValidation("provide revision and expected_current_revision in the JSON body"))
		return
	}
	name := r.PathValue("name")
	var req api.SandboxJobDefinitionRollback
	if !httpkit.DecodeJSONLimit(w, r, &req, requestMaxBytes) {
		return
	}
	if prob := req.Validate(name); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	// Reject stale requests before resolving credentials. The store checks
	// again under the account lock after this source-independent preflight.
	current, err := store.SandboxJobDefinition(r.Context(), acct.ID, name, 0)
	if err != nil {
		h.definitionError(w, acct, err)
		return
	}
	if current.Revision != req.ExpectedCurrentRevision {
		h.definitionError(w, acct, agentstore.ErrSandboxJobDefinitionConflict)
		return
	}
	source, err := store.SandboxJobDefinition(r.Context(), acct.ID, name, req.Revision)
	if err != nil {
		h.definitionError(w, acct, err)
		return
	}
	if source.Draft {
		api.WriteProblem(w, api.ErrValidation("rollback requires a previously active revision"))
		return
	}
	if prob := h.preflightDefinition(r, acct, source); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	// Persist only the immutable source plan, never the preflight bindings.
	ctx := agentstore.WithSandboxJobPublisher(r.Context(), sessionCreator(r, acct))
	def, err := store.RollbackSandboxJobDefinition(ctx, acct.ID, name, req)
	if err != nil {
		h.definitionError(w, acct, err)
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.job_definition.rolled_back", acct.ID, map[string]any{
			"name": name, "previous_revision": req.ExpectedCurrentRevision, "restored_from_revision": def.RestoredFromRevision, "revision": def.Revision,
		})
	}
	httpkit.WriteJSON(w, http.StatusOK, def)
}

func (h *Handler) ListJobDefinitions(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store := h.definitions(w)
	if store == nil {
		return
	}
	list, err := store.ListSandboxJobDefinitions(r.Context(), acct.ID)
	if err != nil {
		h.definitionError(w, acct, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, list)
}

func (h *Handler) readDefinition(w http.ResponseWriter, r *http.Request, acct state.Account, revision int) (api.SandboxJobDefinition, bool) {
	store := h.definitions(w)
	if store == nil {
		return api.SandboxJobDefinition{}, false
	}
	name := r.PathValue("name")
	if prob := api.ValidateSandboxJobDefinitionRef(name, revision); prob != nil {
		api.WriteProblem(w, prob)
		return api.SandboxJobDefinition{}, false
	}
	def, err := store.SandboxJobDefinition(r.Context(), acct.ID, name, revision)
	if err != nil {
		h.definitionError(w, acct, err)
		return api.SandboxJobDefinition{}, false
	}
	return def, true
}

func (h *Handler) GetJobDefinition(w http.ResponseWriter, r *http.Request, acct state.Account) {
	revision, prob := definitionRevision(r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if def, ok := h.readDefinition(w, r, acct, revision); ok {
		httpkit.WriteJSON(w, http.StatusOK, def)
	}
}

func (h *Handler) resolveDefinition(w http.ResponseWriter, r *http.Request, acct state.Account) (agentstore.SandboxJobInput, bool) {
	var input agentstore.SandboxJobInput
	if !h.configured(w) {
		return input, false
	}
	var run api.SandboxJobDefinitionRun
	if !httpkit.DecodeJSONLimit(w, r, &run, requestMaxBytes) {
		return input, false
	}
	def, ok := h.readDefinition(w, r, acct, run.Revision)
	if !ok {
		return input, false
	}
	req, prob := run.Resolve(def.Spec)
	if prob != nil {
		api.WriteProblem(w, prob)
		return input, false
	}
	input.CreateSandboxJobRequest = req
	input.Definition = &def.SandboxJobDefinitionRef
	input.RequestedRevision = run.Revision
	return input, true
}

func (h *Handler) CheckJobDefinition(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if input, ok := h.resolveDefinition(w, r, acct); ok {
		h.checkResolvedJob(w, r, acct, api.SandboxJobCheckRequest{CreateSandboxJobRequest: input.CreateSandboxJobRequest}, input.Definition)
	}
}

func (h *Handler) RunJobDefinition(w http.ResponseWriter, r *http.Request, acct state.Account) {
	key, ok := sandboxJobKey(w, r)
	if !ok {
		return
	}
	if input, ok := h.resolveDefinition(w, r, acct); ok {
		h.submitJob(w, r, acct, key, input)
	}
}
