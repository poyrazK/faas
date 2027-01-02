package api

// Named network policies (ADR-20261230143000): egress rules an account names
// once and gives to many web-mode sandbox sessions. An edit reaches the
// sessions already using the policy.

import (
	"slices"
	"time"
)

// SandboxNetworkPolicyNone in network.policy takes a running session off its
// named policy. No policy may have this name.
const SandboxNetworkPolicyNone = "none"

// SandboxEgressNothing is the allow rule of a session whose policies have no
// name or address in common. An empty allow list opens every name, so this
// name stands for nothing: whoever computes a session's rules also denies it,
// and deny wins. Nodes refuse reserved names such as .invalid in a rule and end
// the session, so it is an ordinary one.
const SandboxEgressNothing = "nothing-allowed.gregale.dev"

// SandboxNetworkPolicy is a named network policy. Enforcement report only
// marks in the traffic log what the rules would have refused
// (ADR-20261228185458 §6).
type SandboxNetworkPolicy struct {
	Name        string   `json:"name"`
	Allow       []string `json:"allow"`
	Deny        []string `json:"deny"`
	Enforcement string   `json:"enforcement"`
	// UploadLimitMB is the most each session on the policy may send to the
	// internet, in MiB (ADR-20270101090000 §1); 0 is no limit.
	UploadLimitMB int `json:"upload_limit_mb,omitempty"`
	// Revision rises with every change to the rules.
	Revision int64 `json:"revision"`
	// Sandboxes counts the sessions using the policy that have not ended.
	Sandboxes SandboxNetworkPolicyUse `json:"sandboxes"`
	CreatedAt time.Time               `json:"created_at"`
	UpdatedAt time.Time               `json:"updated_at"`
}

// SandboxNetworkPolicyUse counts a policy's sessions: Active have not ended,
// and Pending of those do not run its current rules yet.
type SandboxNetworkPolicyUse struct {
	Active  int64 `json:"active"`
	Pending int64 `json:"pending"`
}

// PutSandboxNetworkPolicyRequest is PUT /v1/sandbox-network-policies/{name}:
// the policy's rules, replaced whole. Enforcement is enforce unless given.
type PutSandboxNetworkPolicyRequest struct {
	Allow       []string `json:"allow,omitempty"`
	Deny        []string `json:"deny,omitempty"`
	Enforcement string   `json:"enforcement,omitempty"`
	// UploadLimitMB may also be the policy's only content.
	UploadLimitMB int `json:"upload_limit_mb,omitempty"`
}

// SandboxNetworkPolicyList answers GET /v1/sandbox-network-policies.
type SandboxNetworkPolicyList struct {
	Items []SandboxNetworkPolicy `json:"items"`
}

// ValidSandboxNetworkPolicyName is a policy name: that of an egress proxy,
// except the reserved "none".
func ValidSandboxNetworkPolicyName(name string) bool {
	return name != SandboxNetworkPolicyNone && ValidSandboxEgressProxyName(name)
}

// SandboxEgressIntersect is the allow list that opens only what both lists
// do. An empty list opens everything, so the other one is the answer; when
// the two have nothing in common the answer is SandboxEgressNothing, never
// the empty list. Two rules for the same port are nested or disjoint, so the
// common part is the narrower rule of each nested pair; a rule without a port
// and one naming 80 or 443 have none. The answer has at most
// SandboxEgressRulesMax rules and SandboxEgressUDPRulesMax of them for UDP;
// past that rules are left out, which only closes more.
func SandboxEgressIntersect(narrow, wide []string) []string {
	switch {
	case len(narrow) == 0:
		return sortedRules(wide)
	case len(wide) == 0:
		return sortedRules(narrow)
	}
	var out []string
	for _, r := range narrow {
		if SandboxEgressRuleCovered(r, wide) {
			out = append(out, r)
		}
	}
	for _, r := range wide {
		if SandboxEgressRuleCovered(r, narrow) && !SandboxEgressRuleCovered(r, out) {
			out = append(out, r)
		}
	}
	return SandboxEgressBounded(out)
}

// SandboxEgressBounded sorts a computed allow list and keeps it within what
// a node takes for one session. An empty one is SandboxEgressNothing.
func SandboxEgressBounded(rules []string) []string {
	udp := 0
	var out []string
	for _, s := range sortedRules(rules) {
		if r, err := ParseSandboxEgressRule(s); err == nil && r.UDP {
			if udp++; udp > SandboxEgressUDPRulesMax {
				continue
			}
		}
		if len(out) == SandboxEgressRulesMax {
			break
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return []string{SandboxEgressNothing}
	}
	return out
}

func sortedRules(rules []string) []string {
	out := slices.Clone(rules)
	slices.Sort(out)
	return slices.Compact(out)
}
