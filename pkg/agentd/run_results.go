package agentd

import (
	"encoding/json"
	"slices"

	"github.com/onebox-faas/faas/pkg/agentharness"
	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionworkflow"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Checked results (ADR-20261224190100). agentd decides whether a result
// matches its version's schema; the guest checks it too, but only to give
// the agent a turn to fix it.

// wireRunResults adds what the guest needs for a repair turn and for the
// checkout's changes. Hosts and guests of an older release refuse the
// fields, so they are sent behind Config.RunResults. repair is nil for a
// harness that cannot resume its conversation.
func (a *Agentd) wireRunResults(claim agentstore.Claim, repair []string, req *agentrunproto.Request) {
	if !a.cfg.RunResults {
		return
	}
	// jsonb writes large numbers out in full, so even a compact schema can be
	// longer than it was accepted at. That costs the turn, not the run.
	if n := len(claim.ResultSchema); n > 0 && n <= api.AgentResultSchemaMaxBytes && len(repair) > 0 {
		req.Repair = &agentrunproto.Repair{Schema: claim.ResultSchema, Command: repair, TimeoutSec: claim.TimeoutSec}
	}
	if claim.Checkout == nil || claim.Context != nil {
		return
	}
	if claim.FixesIssue || slices.ContainsFunc(claim.Deliveries, func(d agentstore.Delivery) bool { return d.Type == api.AgentDeliveryGitHubPullRequest }) {
		req.Changes = &agentrunproto.Changes{MaxFiles: api.AgentRepositoryChangesMaxFiles, MaxBytes: api.AgentRepositoryChangesMaxBytes}
	}
}

// repairCommand resumes a preset's conversation with a new prompt, with the
// wiring of the run's own command; nil when the preset cannot.
func repairCommand(claim agentstore.Claim, req agentrunproto.Request) []string {
	preset, ok := agentpresets.Lookup(claim.Harness.Preset)
	if !ok || len(preset.Continue) == 0 || !ownCommand(claim, preset) {
		return nil
	}
	return wireCommand(claim, req.Env, preset.Continue, preset, true)
}

// resultProblem says why a run's result does not match its version's schema,
// or "".
func resultProblem(claim agentstore.Claim, result json.RawMessage) string {
	if len(claim.ResultSchema) == 0 {
		return ""
	}
	if len(result) == 0 {
		return "result.json is missing"
	}
	schema, err := executionworkflow.CompileResultSchema(claim.ResultSchema)
	if err != nil {
		return err.Error() // apid compiled it when the version was made
	}
	return executionworkflow.ValidateResult(result, schema)
}

// refuseResult fails a succeeded run whose result its schema refuses. What
// it left is kept as a partial output where that is on.
func (r *run) refuseResult(result *agentrunproto.Result) {
	if result.Status != agentrunproto.StatusSucceeded {
		return
	}
	problem := resultProblem(r.claim, result.Result)
	if problem == "" {
		return
	}
	result.Status, result.FailureCode, result.FailureMessage = agentrunproto.StatusFailed, api.AgentOutcomeResultSchema, problem
	if !r.a.cfg.PartialOutputs {
		result.Result, result.Files = nil, nil
	}
}

func deliveryNotes(deliveries []agentstore.Delivery) string {
	out := make([]agentharness.Delivery, 0, len(deliveries))
	for _, d := range deliveries {
		out = append(out, agentharness.Delivery{Type: d.Type, Field: d.Field})
	}
	return agentharness.DeliveriesNote(out)
}
