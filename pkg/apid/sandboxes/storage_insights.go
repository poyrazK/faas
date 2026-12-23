package sandboxes

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type storageInsightsStore interface {
	SandboxStorageInsights(context.Context, string, int64, *api.SandboxCachePolicy) (api.SandboxStorageInsights, error)
	SetSandboxCachePolicy(context.Context, string, *api.SandboxCachePolicy) error
}

var _ storageInsightsStore = (*agentstore.Store)(nil)

func (h *Handler) cacheRequest(w http.ResponseWriter, r *http.Request) (storageInsightsStore, *api.SandboxCachePolicy) {
	store, ok := h.Jobs.(storageInsightsStore)
	if !ok {
		api.WriteProblem(w, api.ErrSandboxUnsupported("storage", "sandbox storage insights are unavailable"))
		return nil, nil
	}
	if r.URL.RawQuery != "" {
		api.WriteProblem(w, api.ErrValidation("sandbox storage policies do not accept query parameters"))
		return nil, nil
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodDelete {
		return store, nil
	}
	var policy api.SandboxCachePolicy
	if !httpkit.DecodeJSONLimit(w, r, &policy, requestMaxBytes) {
		return nil, nil
	}
	if err := policy.Validate(); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return nil, nil
	}
	return store, &policy
}

// StorageInsights reads the shared snapshot quota for both ephemeral and
// persistent sessions. The POST variant previews a replacement policy.
func (h *Handler) StorageInsights(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, proposed := h.cacheRequest(w, r)
	if store == nil {
		return
	}
	quota := api.SandboxSnapshotBytesPerAccount[acct.Plan.PlanIndex()]
	out, err := store.SandboxStorageInsights(r.Context(), acct.ID, quota, proposed)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.storage.insights", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) CachePolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if r.Method != http.MethodPut && r.Method != http.MethodDelete {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	store, policy := h.cacheRequest(w, r)
	if store == nil {
		return
	}
	if err := store.SetSandboxCachePolicy(r.Context(), acct.ID, policy); err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.storage.cache_policy", err))
		return
	}
	if policy == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, policy)
}
