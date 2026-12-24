package sandboxes

import (
	"github.com/onebox-faas/faas/pkg/api"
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
