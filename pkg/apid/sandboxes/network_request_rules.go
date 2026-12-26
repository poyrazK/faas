package sandboxes

import (
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// applyNetworkRules admits network.request_rules (ADR-20261226014200 §1).
// credentials seals them: they travel with the session's credentials.
func (h *Handler) applyNetworkRules(acct state.Account, a *agentstore.SandboxAdmission, n *api.SandboxNetwork) *api.Problem {
	if n == nil || len(n.RequestRules) == 0 {
		return nil
	}
	if !h.NetworkRequestRules || h.SealCredentials == nil {
		return api.ErrSandboxUnsupported("network.request_rules", "request rules are not on for this control plane yet")
	}
	max := api.SandboxRequestRulesMax[acct.Plan.PlanIndex()]
	if max == 0 {
		return api.ErrAgentLimit(acct.Plan, "SandboxRequestRulesMax", 0, len(n.RequestRules))
	}
	if a.NetworkMode != api.SandboxNetworkWeb && a.NetworkMode != api.SandboxNetworkRegistries {
		return api.ErrValidation("network.request_rules need network.mode web or registries: a session without a network makes no requests")
	}
	if prob := api.ValidateSandboxRequestRules(n.RequestRules, max); prob != nil {
		return prob
	}
	a.NetworkRules = slices.Clone(n.RequestRules)
	return nil
}
