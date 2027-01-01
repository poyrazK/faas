package sandboxes

// adr: 20261224200000 §3-§6 — request rules, and the npm, model, forward and
// rules uses of a session's credentials.

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// ModelIntegration answers the AI provider of one of the account's enabled
// AI integrations.
type ModelIntegration func(ctx context.Context, acct state.Account, id string) (provider string, prob *api.Problem)

// brokeredCredential is a request's credential with what its use implies
// filled in: the hosts, the fields it is swapped in, its rules, and the
// plain variables the guest gets beside its placeholder.
type brokeredCredential struct {
	api.SandboxCredential
	vars map[string]string
}

// brokeredUses resolves every credential's use. It refuses the uses that
// need request rules while they are off, and two credentials that would set
// one variable.
func (h *Handler) brokeredUses(ctx context.Context, acct state.Account, creds []api.SandboxCredential) ([]brokeredCredential, *api.Problem) {
	out := make([]brokeredCredential, 0, len(creds))
	seen := map[string]bool{}
	for i, c := range creds {
		if c.NeedsRequestRules() && !h.CredentialRules {
			return nil, api.ErrSandboxUnsupported("credentials", "request rules and the npm, model, forward and rules uses are not on for this control plane yet")
		}
		b := brokeredCredential{SandboxCredential: c.WithDefaults()}
		if c.Use == api.SandboxCredentialUseModel {
			var prob *api.Problem
			if b, prob = h.modelCredential(ctx, acct, c); prob != nil {
				return nil, prob
			}
		}
		names := []string{b.Env}
		for k := range b.vars {
			names = append(names, k)
		}
		for _, name := range names {
			if name != "" && seen[name] {
				return nil, api.ErrValidation(fmt.Sprintf("credentials[%d] sets %s, which another credential sets", i, name))
			}
			seen[name] = true
		}
		out = append(out, b)
	}
	return out, nil
}

// modelCredential gives the session one AI integration of the account: the
// variables the provider's SDK reads, with a placeholder for the access
// token, which goes only to that integration's path.
func (h *Handler) modelCredential(ctx context.Context, acct state.Account, c api.SandboxCredential) (brokeredCredential, *api.Problem) {
	if h.ModelIntegration == nil {
		return brokeredCredential{}, api.ErrSandboxUnsupported("credentials.use", "model credentials are not on for this control plane yet")
	}
	id := strings.ToLower(c.Integration)
	provider, prob := h.ModelIntegration(ctx, acct, id)
	if prob != nil {
		return brokeredCredential{}, prob
	}
	c.Integration = id
	c.Hosts = []string{api.SandboxModelHost}
	c.Headers = []string{"X-Api-Key", "X-Goog-Api-Key", "Api-Key"}
	c.Allow = []api.SandboxCredentialRule{{Paths: []string{"/i/" + id + "/**"}}}
	base := "https://" + api.SandboxModelHost + "/i/" + id
	switch provider {
	case api.OutboundAIProviderOpenAI:
		c.Env = "OPENAI_API_KEY"
		return brokeredCredential{c, map[string]string{"OPENAI_BASE_URL": base + "/v1"}}, nil
	case api.OutboundAIProviderAnthropic:
		c.Env = "ANTHROPIC_API_KEY"
		return brokeredCredential{c, map[string]string{"ANTHROPIC_BASE_URL": base}}, nil
	}
	prefix := "GREGALE_AI_" + strings.ToUpper(provider)
	c.Env = prefix + "_API_KEY"
	return brokeredCredential{c, map[string]string{prefix + "_BASE_URL": base}}, nil
}

// forwardsAllowed keeps forwards inside the account's egress policy: the
// service is reached for the session, so a rule that would stop the session
// stops the forward too.
func (h *Handler) forwardsAllowed(ctx context.Context, acct state.Account, urls []string, a *agentstore.SandboxAdmission) *api.Problem {
	var account *agentstore.SandboxEgressPolicy
	for _, raw := range urls {
		u, err := url.Parse(raw)
		if err != nil {
			return api.ErrValidation("credentials.url is not a URL")
		}
		if account == nil {
			p, prob := h.egressPolicy(ctx, acct)
			if prob != nil {
				return prob
			}
			account = &p
		}
		host := u.Hostname()
		if api.SandboxEgressRuleCovered(host, a.EgressDeny) || api.SandboxEgressRuleCovered(host, account.Deny) {
			return api.ErrValidation(fmt.Sprintf("forward host %q is denied by the egress policy", host))
		}
		if len(account.Allow) > 0 && !api.SandboxCredentialHostAllowed(host, account.Allow) {
			return api.ErrValidation(fmt.Sprintf("forward host %q is outside the account's egress policy", host))
		}
		if named := policyCeiling(*account, a.NetworkPolicy).Allow; len(named) > 0 && !api.SandboxCredentialHostAllowed(host, named) {
			return api.ErrValidation(fmt.Sprintf("forward host %q is outside the session's network policy %q", host, a.NetworkPolicy.Name))
		}
	}
	return nil
}

// sealedNeedRequestRules reports whether a node must know request rules to
// run the set.
func sealedNeedRequestRules(creds []api.SandboxSealedCredential) bool {
	for _, c := range creds {
		if c.Use != "" || len(c.Allow) > 0 {
			return true
		}
	}
	return false
}
