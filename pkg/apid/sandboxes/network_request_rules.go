package sandboxes

import (
	"context"
	"fmt"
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

// requestForwardsAllowed checks what rules' forward endpoints need beyond
// their shape (ADR-20261226014200 §5): a caller that may use the account's
// secret groups, and hosts inside the account's egress policy. The session's
// own allow list does not matter: the VM does not reach the endpoint itself.
func (h *Handler) requestForwardsAllowed(ctx context.Context, acct state.Account, rules []api.SandboxRequestRule, caller credentialCaller) *api.Problem {
	if len(api.SandboxRequestForwardSecrets(rules)) == 0 {
		return nil
	}
	if h.SealGroupCredential == nil {
		return api.ErrSandboxUnsupported("network.request_rules.forward", "secret groups are not on for sandboxes on this control plane yet")
	}
	if caller.Groups != nil {
		return caller.Groups
	}
	account, prob := h.egressPolicy(ctx, acct)
	if prob != nil {
		return prob
	}
	for i, r := range rules {
		if r.Forward == nil {
			continue
		}
		u, err := api.ParseSandboxForwardURL(r.Forward.URL)
		if err != nil {
			return api.ErrValidation(fmt.Sprintf("network.request_rules[%d].forward.url %s", i, err))
		}
		host := u.Hostname()
		if api.SandboxEgressRuleCovered(host, account.Deny) || (len(account.Allow) > 0 && !api.SandboxCredentialHostAllowed(host, account.Allow)) {
			return api.ErrValidation(fmt.Sprintf("network.request_rules[%d].forward.url: %q is outside the account's egress policy", i, host))
		}
	}
	return nil
}

// sealForwardKeys has secretd seal each secret forward rules name to
// credential set set.
func (h *Handler) sealForwardKeys(ctx context.Context, acct state.Account, rules []api.SandboxRequestRule, set, by string) (
	[]api.SandboxSealedForwardKey, *api.Problem) {
	var out []api.SandboxSealedForwardKey
	for _, s := range api.SandboxRequestForwardSecrets(rules) {
		sealed, prob := h.SealGroupCredential(ctx, acct, s.Group, s.Key, set, by)
		if prob != nil {
			return nil, prob
		}
		out = append(out, api.SandboxSealedForwardKey{Secret: s, ValueSealed: sealed})
	}
	return out, nil
}
