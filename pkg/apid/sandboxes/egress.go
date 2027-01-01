package sandboxes

// Web-mode domain policies (ADR-20261117091026 §1–§2). An account keeps a
// default policy; a session can narrow it at create, never widen it, and is
// admitted with its effective policy fixed on its row.

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// EgressPolicyStore keeps accounts' default policies; *agentstore.Store
// implements it.
type EgressPolicyStore interface {
	SandboxEgressPolicy(ctx context.Context, accountID string) (agentstore.SandboxEgressPolicy, error)
	PutSandboxEgressPolicy(ctx context.Context, accountID string, allow, deny []string) (agentstore.SandboxEgressPolicy, error)
}

// validRules checks one list of a policy and returns it in canonical form,
// sorted and without duplicates. A rule is a domain, a domain with a port,
// or a public address range with or without a port (ADR-20261211105334
// §1); deny rules take no port. IPv6 ranges need ipv6 (ADR-20261213134629
// §7).
func validRules(field string, rules []string, deny, ipv6 bool) ([]string, *api.Problem) {
	if len(rules) > api.SandboxEgressRulesMax {
		return nil, api.ErrValidation(fmt.Sprintf("%s holds at most %d rules (SandboxEgressRulesMax); got %d", field,
			api.SandboxEgressRulesMax, len(rules)))
	}
	out := make([]string, 0, len(rules))
	for _, s := range rules {
		r, err := api.ParseSandboxEgressRule(s)
		if err != nil {
			return nil, api.ErrValidation(fmt.Sprintf("%s rule %q %s; a domain rule matches that name and every name below it, "+
				"on ports 80 and 443 unless it names one port (db.example.com:5432)", field, s, err))
		}
		if deny && r.Port != 0 {
			return nil, api.ErrValidation(fmt.Sprintf("%s rule %q names a port; a deny rule closes its name or range on every port", field, s))
		}
		if r.Prefix.IsValid() {
			if r.Prefix.Addr().Is6() && !ipv6 {
				return nil, api.ErrValidation(fmt.Sprintf("%s rule %q is an IPv6 range; sandbox sessions reach IPv4 only for now", field, s))
			}
			if why := api.SandboxEgressRangeRefusal(r.Prefix); why != "" {
				return nil, api.ErrValidation(fmt.Sprintf("%s rule %q cannot be opened: %s", field, s, why))
			}
		}
		out = append(out, r.String())
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// addressRules admits rules with a port or a range (ADR-20261211105334 §2):
// on once vmmd, schedd and agentd enforce them, on paid plans, and not on a
// session that sends its web traffic through a customer egress proxy.
func (h *Handler) addressRules(acct state.Account, allow, deny []string, proxied bool) *api.Problem {
	extendedAllow := api.SandboxEgressRulesExtended(allow)
	if !extendedAllow && !api.SandboxEgressRulesExtended(deny) {
		return nil
	}
	if !h.EgressAddressRules {
		return api.ErrSandboxUnsupported("network.allow", "egress rules with a port or an address range are not on for this control plane yet")
	}
	if !api.SandboxEgressAddressRules[acct.Plan.PlanIndex()] {
		return api.ErrAgentLimit(acct.Plan, "SandboxEgressAddressRules", 0, 1)
	}
	if n := api.SandboxEgressUDPRules(allow); n > 0 {
		if !h.EgressUDPRules {
			return api.ErrSandboxUnsupported("network.allow", "egress rules that open UDP are not on for this control plane yet")
		}
		if n > api.SandboxEgressUDPRulesMax {
			return api.ErrValidation(fmt.Sprintf("an egress policy opens UDP in at most %d rules; it has %d", api.SandboxEgressUDPRulesMax, n)).
				WithLimit(int64(api.SandboxEgressUDPRulesMax), int64(n))
		}
	}
	if proxied && extendedAllow {
		return api.ErrValidation("a session with network.egress_proxy reaches ports 80 and 443 through its proxy only; " +
			"remove the allow rules that name a port or an address range, or start the session without the proxy")
	}
	return nil
}

// egressPolicy reads the account's default policy, or the empty one when
// this host keeps none.
func (h *Handler) egressPolicy(ctx context.Context, acct state.Account) (agentstore.SandboxEgressPolicy, *api.Problem) {
	store, ok := h.Store.(EgressPolicyStore)
	if !ok {
		return agentstore.SandboxEgressPolicy{}, nil
	}
	p, err := store.SandboxEgressPolicy(ctx, acct.ID)
	if err != nil {
		return p, h.problem(acct, "sandbox.egress_policy.get", err)
	}
	return p, nil
}

// egressFrom is what an update keeps of a session: its named policy, and
// whether it leaves through a customer egress proxy.
type egressFrom struct {
	policy  string
	proxied bool
}

// applyEgress sets a web-mode session's effective policy: the account's
// deny plus the session's, and the session's allow, which must fall under
// the account's, or else the account's (ADR-20261117091026 §2). from is the
// session being updated, or zero at create.
func (h *Handler) applyEgress(ctx context.Context, acct state.Account, a *agentstore.SandboxAdmission, n *api.SandboxNetwork,
	from egressFrom) *api.Problem {
	var allow, deny []string
	if n != nil {
		allow, deny = n.Allow, n.Deny
	}
	if a.NetworkMode != api.SandboxNetworkWeb {
		if len(allow)+len(deny) > 0 {
			return api.ErrValidation("network.allow and network.deny apply to network.mode web only")
		}
		if n != nil && n.Policy != "" {
			return api.ErrValidation("network.policy applies to network.mode web only")
		}
		return h.validEnforcement(n, 0)
	}
	allow, prob := validRules("network.allow", allow, false, h.EgressIPv6)
	if prob != nil {
		return prob
	}
	if deny, prob = validRules("network.deny", deny, true, h.EgressIPv6); prob != nil {
		return prob
	}
	account, prob := h.egressPolicy(ctx, acct)
	if prob != nil {
		return prob
	}
	if n != nil {
		if a.NetworkPolicy, prob = h.namedPolicy(ctx, acct, n.Policy, from.policy); prob != nil {
			return prob
		}
	}
	if len(allow) > 0 && len(account.Allow) > 0 {
		for _, r := range allow {
			if !api.SandboxEgressRuleCovered(r, account.Allow) {
				return api.ErrValidation(fmt.Sprintf("network.allow rule %q is outside the account's egress policy, which a session "+
					"can narrow but not widen", r))
			}
		}
	}
	if prob := withinPolicy(a.NetworkPolicy, allow, deny); prob != nil {
		return prob
	}
	report := n != nil && n.Enforcement == api.SandboxEnforcementReport
	if prob := h.validEnforcement(n, len(allow)+len(deny)); prob != nil {
		return prob
	}
	if report {
		// ADR-20261228185458 §6: the account's policy alone is enforced.
		if len(allow)+len(deny) > 0 && !h.EgressPolicy {
			return api.ErrSandboxUnsupported("network.allow", "egress policies are not on for this control plane yet")
		}
		if prob := h.addressRules(acct, allow, deny, from.proxied || n.EgressProxy != ""); prob != nil {
			return prob
		}
	}
	a.OwnEgress = agentstore.SandboxOwnEgress{}
	if a.NetworkPolicy != nil {
		a.OwnEgress = agentstore.SandboxOwnEgress{Allow: allow, Deny: deny, Report: report}
		// A proxied session's own port rules are refused; its policy's are
		// left out, as the sweep leaves them out.
		if prob := h.addressRules(acct, allow, deny, from.proxied); prob != nil {
			return prob
		}
		e := effectiveEgress(account, *a.NetworkPolicy, a.OwnEgress, nil, from.proxied)
		if prob := h.addressRules(acct, e.allow, e.deny, n.EgressProxy != ""); prob != nil {
			return prob
		}
		a.EgressAllow, a.EgressDeny, a.EgressReportAllow, a.EgressReportDeny = e.allow, e.deny, e.reportAllow, e.reportDeny
		return nil
	}
	if report {
		a.EgressReportAllow, a.EgressReportDeny = allow, deny
		allow, deny = nil, nil
	}
	if len(allow) == 0 {
		allow = account.Allow
	}
	deny = append(slices.Clone(account.Deny), deny...)
	slices.Sort(deny)
	deny = slices.Compact(deny)
	if len(allow)+len(deny) > 0 && !h.EgressPolicy {
		return api.ErrSandboxUnsupported("network.allow", "egress policies are not on for this control plane yet")
	}
	if prob := h.addressRules(acct, allow, deny, n != nil && n.EgressProxy != ""); prob != nil {
		return prob
	}
	a.EgressAllow, a.EgressDeny = allow, deny
	return nil
}

// validEnforcement checks network.enforcement; rules is how many rules the
// session gives itself.
func (h *Handler) validEnforcement(n *api.SandboxNetwork, rules int) *api.Problem {
	if n == nil {
		return nil
	}
	if n.Reported != nil {
		return api.ErrValidation("network.reported is part of the answer only; give the rules in network.allow and network.deny with network.enforcement report")
	}
	switch n.Enforcement {
	case "", api.SandboxEnforcementEnforce:
		return nil
	case api.SandboxEnforcementReport:
		if !h.TrafficLog {
			return api.ErrSandboxUnsupported("network.enforcement", "report-only egress rules are not on for this control plane yet")
		}
		if rules == 0 {
			return api.ErrValidation("network.enforcement report needs rules in network.allow or network.deny to report on")
		}
		return nil
	}
	return api.ErrValidation("network.enforcement must be enforce or report")
}

// reportedView is a session's report-only rules, or nil.
func reportedView(allow, deny []string) *api.SandboxEgressPolicy {
	if len(allow)+len(deny) == 0 {
		return nil
	}
	p := policyView(agentstore.SandboxEgressPolicy{Allow: allow, Deny: deny})
	return &p
}

// networkView is a session's network as the API shows it.
func networkView(mode string, allow, deny, reportAllow, reportDeny []string) api.SandboxNetwork {
	out := api.SandboxNetwork{Mode: mode, Allow: allow, Deny: deny, Reported: reportedView(reportAllow, reportDeny)}
	if out.Reported != nil {
		out.Enforcement = api.SandboxEnforcementReport
	}
	return out
}

// GetEgressPolicy handles GET /v1/sandbox-egress-policy: the account's
// default web-mode domain policy.
func (h *Handler) GetEgressPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	p, prob := h.egressPolicy(r.Context(), acct)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, policyView(p))
}

// PutEgressPolicy handles PUT /v1/sandbox-egress-policy. It applies to
// sessions admitted afterwards; live ones keep the policy they started with.
func (h *Handler) PutEgressPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	store, ok := h.Store.(EgressPolicyStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("egress policies are unavailable on this control-plane host"))
		return
	}
	if !h.EgressPolicy {
		api.WriteProblem(w, api.ErrSandboxUnsupported("egress policy", "egress policies are not on for this control plane yet"))
		return
	}
	var body api.SandboxEgressPolicy
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	allow, prob := validRules("allow", body.Allow, false, h.EgressIPv6)
	if prob == nil {
		body.Deny, prob = validRules("deny", body.Deny, true, h.EgressIPv6)
	}
	if prob == nil {
		prob = h.addressRules(acct, allow, body.Deny, false)
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	p, err := store.PutSandboxEgressPolicy(r.Context(), acct.ID, allow, body.Deny)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.egress_policy.put", err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.egress_policy.updated", acct.ID, map[string]any{"allow": len(p.Allow), "deny": len(p.Deny)})
	}
	httpkit.WriteJSON(w, http.StatusOK, policyView(p))
}

func policyView(p agentstore.SandboxEgressPolicy) api.SandboxEgressPolicy {
	out := api.SandboxEgressPolicy{Allow: p.Allow, Deny: p.Deny}
	if out.Allow == nil {
		out.Allow = []string{}
	}
	if out.Deny == nil {
		out.Deny = []string{}
	}
	return out
}

// EgressLogStore reads sessions' domain logs; *agentstore.Store implements
// it.
type EgressLogStore interface {
	SandboxDomains(ctx context.Context, accountID, id string) ([]agentstore.SandboxDomain, error)
}

// GetEgress handles GET /v1/sandboxes/{id}/egress: the policy the session
// was admitted under and its domain log (ADR-20261117091026 §4).
func (h *Handler) GetEgress(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	sb, err := h.Store.Sandbox(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.egress", err))
		return
	}
	out := api.SandboxEgress{SandboxID: sb.ID, Mode: sb.NetworkMode, Policy: sb.NetworkPolicy,
		SandboxEgressPolicy: policyView(agentstore.SandboxEgressPolicy{Allow: sb.EgressAllow, Deny: sb.EgressDeny}),
		Reported:            reportedView(sb.EgressReportAllow, sb.EgressReportDeny),
		Domains:             []api.SandboxEgressDomain{}}
	if store, ok := h.Store.(NetworkUpdateStore); ok {
		if cur, err := store.SandboxNetworkState(r.Context(), acct.ID, sb.ID); err == nil {
			out.Revision, out.AppliedRevision, out.IPv6 = cur.Revision, cur.AppliedRevision, cur.IPv6
		}
	}
	if store, ok := h.Store.(EgressLogStore); ok {
		log, err := store.SandboxDomains(r.Context(), acct.ID, sb.ID)
		if err != nil {
			api.WriteProblem(w, h.problem(acct, "sandbox.egress", err))
			return
		}
		for _, d := range log {
			out.Domains = append(out.Domains, api.SandboxEgressDomain{Domain: d.Domain, Refused: d.Refused, FirstSeen: d.FirstSeen.UTC()})
		}
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}
