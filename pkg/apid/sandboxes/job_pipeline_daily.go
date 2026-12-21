package sandboxes

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type pipelineDailyStore interface {
	SandboxPipelineDailyUsage(context.Context, string, string, string, *api.SandboxPipelineUsagePolicy) (api.SandboxPipelineDailyUsage, error)
	SetSandboxPipelineAppPolicy(context.Context, string, string, *api.SandboxPipelineUsagePolicy) (api.SandboxPipelineDailyUsage, error)
}

var _ pipelineDailyStore = (*agentstore.Store)(nil)

// Keep app policy mutation on the deploy-write surface. All routes share
// the pipeline app ownership and platform-tenant checks.
func (h *Handler) PipelineDailyUsage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.jobStoreAvailable(w) {
		return
	}
	store, ok := h.Jobs.(pipelineDailyStore)
	if !ok || h.JobApp == nil {
		api.WriteProblem(w, api.ErrSandboxUnsupported("pipeline", "daily pipeline usage is unavailable"))
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil || id == uuid.Nil || id.String() != r.PathValue("id") {
		api.WriteProblem(w, api.ErrValidation("expected a canonical application UUID"))
		return
	}
	if !h.pipelineAppAvailable(w, r, acct, id.String()) {
		return
	}
	var usage api.SandboxPipelineDailyUsage
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		usage, err = store.SandboxPipelineDailyUsage(r.Context(), acct.ID, id.String(), "", nil)
	} else {
		var policy *api.SandboxPipelineUsagePolicy
		if r.Method == http.MethodPut {
			policy = &api.SandboxPipelineUsagePolicy{}
			if !httpkit.DecodeJSONLimit(w, r, policy, requestMaxBytes) {
				return
			}
			if err = policy.Validate(); err != nil {
				api.WriteProblem(w, api.ErrValidation(err.Error()))
				return
			}
		} else if r.Method != http.MethodDelete {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		usage, err = store.SetSandboxPipelineAppPolicy(r.Context(), acct.ID, id.String(), policy)
	}
	if err != nil {
		api.WriteProblem(w, h.sandboxJobProblem(acct, err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, usage)
}

func (h *Handler) pipelineAppAvailable(w http.ResponseWriter, r *http.Request, acct state.Account, id string) bool {
	app, err := h.JobApp(r.Context(), id)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrCapacity("could not verify the application"))
		return false
	}
	if err != nil || app.AccountID != acct.ID || app.Status == state.AppDeleted || app.PlatformTenantRequired {
		api.WriteProblem(w, api.ErrValidation("application unavailable for sandbox workflows"))
		return false
	}
	return true
}
