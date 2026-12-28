package agenttools

import (
	"encoding/json"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
)

// Taint (ADR-20261027090016 §4, amendment 5). Once a run has read content
// an outsider may have written, its sensitive calls follow the policy's
// taint_mode. The capability gateway holds or refuses them, and apid checks
// again before it admits one, so both read the rule from here. It bounds
// what an injected agent can do; it is not information-flow security.

// taintReads are, for each sensitive tool, the actions a tainted run still
// makes on its own: they read, or start a fresh session that holds nothing.
// Any other action acts, and an action missing here is treated as acting.
var taintReads = map[string][]string{
	NameBrowser: {"open", "scroll", "wait", "snapshot", "tab_switch", "tab_close", "network", "console", "network_body", "close"},
	NameDesktop: {"open", "screenshot", "scroll", "windows", "tree", "find_text", "zoom", "close"},
	NameSandbox: {"open", "read_file", "list_files", "close"},
}

// taintArguments are the arguments the taint rule reads. The component that
// runs a tool decodes them with the same package, so a repeated or
// differently cased key means the same to both.
type taintArguments struct {
	Action  string          `json:"action"`
	Network string          `json:"network"`
	Dialog  json.RawMessage `json:"dialog"`
	Dialogs string          `json:"dialogs"`
}

func parseTaintArguments(raw json.RawMessage) (taintArguments, bool) {
	var a taintArguments
	return a, json.Unmarshal(raw, &a) == nil
}

// connectionWrites reports a connection's tool the seller has not marked
// read-only (ADR-20261027090017 amendment 1). Any call to it acts, whatever
// its arguments say.
func connectionWrites(policy *api.AgentCapabilityPolicy, tool string) bool {
	_, t, ok := policy.ConnectionTool(tool)
	return ok && !t.ReadOnly
}

// callerWrites is connectionWrites for a tool the account's own code runs
// (ADR-20261227160000 §2).
func callerWrites(policy *api.AgentCapabilityPolicy, tool string) bool {
	t, ok := policy.CallerTool(tool)
	return ok && !t.ReadOnly
}

// Sensitive reports whether taint governs the tool: the catalog marks it,
// the policy names it, or it is a connection's or a caller tool that writes.
func Sensitive(policy *api.AgentCapabilityPolicy, tool string) bool {
	_, sensitive := taintReads[tool]
	return sensitive || connectionWrites(policy, tool) || callerWrites(policy, tool) || policy != nil && slices.Contains(policy.Sensitive, tool)
}

// acts reports whether the call can do more than read, for a run whose
// policy names extra sensitive tools. Closing a session never does: it only
// ends what the run started.
func acts(policy *api.AgentCapabilityPolicy, tool string, raw json.RawMessage) bool {
	if !Sensitive(policy, tool) {
		return false
	}
	if connectionWrites(policy, tool) || callerWrites(policy, tool) {
		return true
	}
	reads, sensitive := taintReads[tool]
	named := policy != nil && slices.Contains(policy.Sensitive, tool)
	a, ok := parseTaintArguments(raw)
	switch {
	case sensitive && ok && a.Action == "close":
		return false
	case named || !ok:
		return true
	case len(a.Dialog) > 0 && string(a.Dialog) != "null":
		// Any page action may answer a JavaScript dialog, which confirms
		// whatever the page asked.
		return true
	case a.Dialogs == "accept":
		// So may every page of a session opened to answer OK to all of them.
		return true
	}
	return !slices.Contains(reads, a.Action)
}

// ReadsOnly reports that the call cannot act outside the run and the
// sessions it opened, so a run that made only such calls can start again
// from the beginning (ADR-20261224110000). A tool this package does not know
// acts, and so does one the policy names sensitive.
func ReadsOnly(policy *api.AgentCapabilityPolicy, tool string, raw json.RawMessage) bool {
	if _, _, ok := policy.ConnectionTool(tool); ok {
		return !Sensitive(policy, tool)
	}
	if _, ok := policy.CallerTool(tool); ok {
		return !Sensitive(policy, tool)
	}
	switch tool {
	case api.AgentCapabilityWebFetch, api.AgentCapabilityWebSearch, NameBrowse, NameBrowser, NameDesktop, NameSandbox:
		return !acts(policy, tool, raw)
	}
	return false
}

// CallMode is the mode one call runs under: the policy's for the tool, or
// for a tainted run's acting call the stricter of that and taint_mode.
// tainted reports that taint, not the tool's own mode, decided it.
func CallMode(policy *api.AgentCapabilityPolicy, tool string, raw json.RawMessage, runTainted bool) (mode string, tainted bool) {
	mode = policy.Mode(tool)
	if !runTainted || mode == api.AgentCapabilityDeny || !acts(policy, tool, raw) {
		return mode, false
	}
	if policy.TaintMode == api.AgentCapabilityDeny {
		return api.AgentCapabilityDeny, true
	}
	return api.AgentCapabilityApprove, mode == api.AgentCapabilityAllow
}

// Taints reports whether the call's result may carry content an outsider
// wrote: a web result, a browser's or a desktop's screen, or a sandbox on
// the open web, whose later output may hold anything it fetched. A
// connection's results, and a caller tool's, taint unless the seller marked
// them trusted.
func Taints(policy *api.AgentCapabilityPolicy, tool string, raw json.RawMessage) bool {
	if connection, _, ok := policy.ConnectionTool(tool); ok {
		return !connection.Trusted
	}
	if t, ok := policy.CallerTool(tool); ok {
		return !t.Trusted
	}
	a, ok := parseTaintArguments(raw)
	switch tool {
	case api.AgentCapabilityWebFetch, api.AgentCapabilityWebSearch, NameBrowse:
		return true
	case NameBrowser:
		return !ok || a.Action != "close"
	case NameDesktop:
		return !ok || (a.Action != "open" && a.Action != "close")
	case NameSandbox:
		return !ok || (a.Action == "open" && a.Network == api.SandboxNetworkWeb)
	}
	return false
}

// MayHoldForTaint reports whether a call to the tool can wait for approval
// once the run is tainted, although the policy allows the tool.
func MayHoldForTaint(policy *api.AgentCapabilityPolicy, tool string) bool {
	return policy.Mode(tool) == api.AgentCapabilityAllow && policy.TaintMode != api.AgentCapabilityDeny && Sensitive(policy, tool)
}

// HoldsApprovals reports whether any call under the policy can wait for the
// seller: a tool in approve mode, or one that taint can hold.
func HoldsApprovals(policy *api.AgentCapabilityPolicy) bool {
	if policy == nil {
		return false
	}
	return slices.ContainsFunc(policy.ListedTools(), func(tool string) bool {
		return policy.Mode(tool) == api.AgentCapabilityApprove || MayHoldForTaint(policy, tool)
	})
}
