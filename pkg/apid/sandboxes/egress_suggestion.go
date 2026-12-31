package sandboxes

// adr: 20261228185458 §6 — an allow list that covers what a session reached,
// for a person to read, and what its report-only rules would have refused.

import (
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/publicsuffix"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// GetEgressSuggestion handles GET /v1/sandboxes/{id}/egress/suggestion.
func (h *Handler) GetEgressSuggestion(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, sb, ok := h.trafficSession(w, r, acct)
	if !ok {
		return
	}
	rows, err := store.SandboxDestinations(r.Context(), acct.ID, sb.ID, api.SandboxDestinationsMax+1)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.egress.suggestion", err))
		return
	}
	more := len(rows) > api.SandboxDestinationsMax
	rows = rows[:min(len(rows), api.SandboxDestinationsMax)]
	out := api.SandboxEgressSuggestion{SandboxID: sb.ID, Destinations: make([]api.SandboxDestination, 0, len(rows))}
	refuses := reportedRefuses(sb)
	for _, d := range rows {
		out.Destinations = append(out.Destinations, api.SandboxDestination{Host: d.Host, Port: d.Port, Protocol: d.Protocol, Connections: d.Connections,
			BytesUp: d.BytesUp, BytesDown: d.BytesDown, Addresses: d.Addresses, WouldRefuse: refuses(d.Host, d.Port, d.Protocol, d.Addresses)})
	}
	out.Allow, out.Widened, out.Incomplete = suggestAllow(rows, api.SandboxEgressRulesMax)
	out.Incomplete = out.Incomplete || more
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// reportedRefuses reports what a session's report-only rules refuse. The
// hosts of its brokered credentials join their allow list, as they join an
// enforced one; credentials that only hold request rules open nothing. Rules
// that only deny leave the enforced allow list as it is.
func reportedRefuses(sb agentstore.Sandbox) func(host string, port int, protocol string, addresses []string) bool {
	if len(sb.EgressReportAllow)+len(sb.EgressReportDeny) == 0 {
		return func(string, int, string, []string) bool { return false }
	}
	allow := sb.EgressReportAllow
	if len(allow) == 0 {
		allow = sb.EgressAllow
	}
	if len(allow) > 0 {
		allow = slices.Clone(allow)
		for _, c := range sb.Credentials {
			if c.Use == api.SandboxCredentialUseRules {
				continue
			}
			for _, host := range c.Hosts {
				allow = append(allow, api.SandboxCredentialHostRule(host))
			}
		}
	}
	return func(host string, port int, protocol string, addresses []string) bool {
		return api.SandboxEgressWouldRefuse(allow, sb.EgressReportDeny, host, port, protocol, addresses)
	}
}

// suggestAllow is the shortest allow list it can make for destinations,
// busiest first. Past limit it joins names under their registrable domain,
// and past it still it keeps the busiest.
func suggestAllow(destinations []agentstore.SandboxDestination, limit int) (allow []string, widened, incomplete bool) {
	build := func(widen bool) []string {
		var rules []string
		for _, d := range destinations {
			rule, ok := destinationRule(d, widen)
			if !ok {
				incomplete = true
				continue
			}
			if !api.SandboxEgressRuleCovered(rule, rules) {
				rules = append(rules, rule)
			}
		}
		// A later rule can cover an earlier one.
		return slices.DeleteFunc(slices.Clone(rules), func(s string) bool {
			return api.SandboxEgressRuleCovered(s, slices.DeleteFunc(slices.Clone(rules), func(o string) bool { return o == s }))
		})
	}
	if allow = build(false); len(allow) > limit {
		allow, widened = build(true), true
	}
	if len(allow) > limit {
		allow, incomplete = allow[:limit], true
	}
	slices.Sort(allow)
	if allow == nil {
		allow = []string{}
	}
	return allow, widened, incomplete
}

// destinationRule is the rule that opens d, in canonical form.
func destinationRule(d agentstore.SandboxDestination, widen bool) (string, bool) {
	host := d.Host
	addr, err := netip.ParseAddr(host)
	if err != nil && widen {
		if domain, derr := publicsuffix.EffectiveTLDPlusOne(host); derr == nil {
			host = domain
		}
	}
	if err == nil && addr.Is6() && (d.Protocol == "udp" || !webPort(d.Port)) {
		host = "[" + host + "]"
	}
	if d.Protocol == "udp" || !webPort(d.Port) {
		host += ":" + strconv.Itoa(d.Port)
	}
	if d.Protocol == "udp" {
		host += "/udp"
	}
	r, err := api.ParseSandboxEgressRule(strings.ToLower(host))
	if err != nil {
		return "", false
	}
	return r.String(), true
}

func webPort(p int) bool { return p == 80 || p == 443 }
