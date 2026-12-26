package sandboxes

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// allowedIPs checks a port's allowlist and returns it in canonical form
// (ADR-20261224140700). nil, which keeps the port's list, and an empty list,
// which clears it, are always admitted.
func (h *Handler) allowedIPs(acct state.Account, list *[]string) (*[]string, *api.Problem) {
	if list == nil || len(*list) == 0 {
		return list, nil
	}
	if !h.PreviewAllowlist {
		// An older gateway would serve the port to anyone.
		return nil, api.ErrSandboxUnsupported("allowed_ips", "IP allowlists on sandbox ports are not on for this control plane yet")
	}
	out, err := api.ParseSandboxAllowedIPs(*list)
	if err != nil {
		return nil, api.ErrValidation("allowed_ips: " + err.Error())
	}
	if max := api.SandboxPreviewAllowedIPsMax[acct.Plan.PlanIndex()]; len(out) > max {
		return nil, api.ErrAgentLimit(acct.Plan, "SandboxPreviewAllowedIPsMax", max, len(out))
	}
	return &out, nil
}

// PreviewPolicyStore keeps accounts' default IP allowlists; *agentstore.Store
// implements it.
type PreviewPolicyStore interface {
	SandboxPreviewPolicy(ctx context.Context, accountID string) ([]string, error)
	PutSandboxPreviewPolicy(ctx context.Context, accountID string, allowedIPs []string) ([]string, error)
}

func (h *Handler) previewPolicyStore(w http.ResponseWriter) (PreviewPolicyStore, bool) {
	if !h.previewsConfigured(w) {
		return nil, false
	}
	store, ok := h.Store.(PreviewPolicyStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("sandbox preview policies are unavailable on this control-plane host"))
	}
	return store, ok
}

// GetPreviewPolicy handles GET /v1/sandbox-preview-policy: the IP allowlist
// the gateways check on every port of the account's sessions.
func (h *Handler) GetPreviewPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.previewPolicyStore(w)
	if !ok {
		return
	}
	list, err := store.SandboxPreviewPolicy(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.preview_policy.get", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.SandboxPreviewPolicy{AllowedIPs: append([]string{}, list...)})
}

// PutPreviewPolicy handles PUT /v1/sandbox-preview-policy. Live sessions
// take it within the gateways' route cache.
func (h *Handler) PutPreviewPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.previewPolicyStore(w)
	if !ok {
		return
	}
	var body api.SandboxPreviewPolicy
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	if body.AllowedIPs == nil {
		// Opening every port must be asked for, not a forgotten field.
		api.WriteProblem(w, api.ErrValidation("allowed_ips is required; send an empty list to remove the restriction"))
		return
	}
	list, prob := h.allowedIPs(acct, &body.AllowedIPs)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	saved, err := store.PutSandboxPreviewPolicy(r.Context(), acct.ID, *list)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.preview_policy.put", err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.preview_policy.updated", acct.ID, map[string]any{"allowed_ips": len(saved)})
	}
	httpkit.WriteJSON(w, http.StatusOK, api.SandboxPreviewPolicy{AllowedIPs: append([]string{}, saved...)})
}
