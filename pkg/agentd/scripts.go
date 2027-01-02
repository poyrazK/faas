// adr: 20270101112736
package agentd

import (
	"github.com/onebox-faas/faas/pkg/agentscripts"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// scriptStopped says where and why the run's script stopped
// (ADR-20270101112736). A run that ended for another reason keeps that one:
// a timeout, a cancel, or an output the guest refused.
func (r *run) scriptStopped(f *agentstore.Finish) {
	if r.claim.Script == nil || f.State != agentstore.StateFailed || f.OutcomeCode != "" {
		return
	}
	stop, ok := agentscripts.ParseStop(f.LogTail)
	if !ok {
		stop.Reason = "it ended without saying why; the log may tell"
	}
	f.OutcomeCode, f.OutcomeMessage, f.ScriptStep = api.AgentOutcomeScriptStopped, stop.Message(), stop.Step
}
