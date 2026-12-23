package outbound

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
)

// taint marks the run before it is shown a result an outsider may have
// written (ADR-20261027090016 amendment 5). The mark commits before the
// result is returned, so any call the run makes because of the content is
// checked against it. It is written after the tool ran, not before: apid
// would otherwise refuse the very call that taints. An error withholds the
// result.
func (g *CapabilityGateway) taint(ctx context.Context, cr capabilityRun, tool string, args json.RawMessage) error {
	if cr.caps.Taint != "" || !agenttools.Taints(cr.caps.Policy, tool, args) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), capabilityChargeTimeout)
	defer cancel()
	first, err := g.Store.MarkTainted(ctx, cr.run, tool)
	if err == nil && first {
		if g.Metrics != nil {
			g.Metrics.tainted.Inc()
		}
		g.note(ctx, cr.run, api.AgentRunEventTainted, runEvent{Tool: tool})
	}
	return err
}

// taintNote tells the model what taint changes for a tool its policy
// allows. Harnesses list tools once, so it is the same before and after.
func taintNote(policy *api.AgentCapabilityPolicy, tool string) string {
	switch {
	case agenttools.MayHoldForTaint(policy, tool):
		return fmt.Sprintf(" Once this run has read outside content, such as a web page, a call that acts waits for the seller's approval, for at most %d minutes.",
			api.AgentRunApprovalTimeoutSec/60)
	case policy != nil && policy.TaintMode == api.AgentCapabilityDeny && agenttools.Sensitive(policy, tool):
		return " Once this run has read outside content, such as a web page, a call that acts is refused."
	}
	return ""
}

func taintRefusal(tool, source string) string {
	return fmt.Sprintf("%s: this call acts, and this run has read outside content (%s), so the agent version's taint_mode refuses it", tool, source)
}
