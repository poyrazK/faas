package api

import (
	"math"
	"math/big"
	"slices"
)

// AgentUsagePrice prices what a hosted agent run used
// (ADR-20261222164500 §3).
type AgentUsagePrice struct {
	AIMarkupBasisPoints        int64
	ComputeMillicentsPerGBHour int64
}

// mbMillisPerGBHour is a GB-hour in MB-milliseconds.
const mbMillisPerGBHour = 1024 * 3_600_000

// Amount is the model cost plus the markup, and the measured memory at the
// compute price, each rounded half up to a millicent. An amount past int64
// is MaxInt64: the caller caps it at the run's maximum.
func (p AgentUsagePrice) Amount(aiCostMillicents, computeMBMillis int64) int64 {
	ai := roundedShare(aiCostMillicents, 10_000+p.AIMarkupBasisPoints, 10_000)
	total := ai.Add(ai, roundedShare(computeMBMillis, p.ComputeMillicentsPerGBHour, mbMillisPerGBHour))
	if !total.IsInt64() {
		return math.MaxInt64
	}
	return total.Int64()
}

// AgentRunComputeCostMillicents is what hosted agent runs' billable memory is
// worth to the account that runs them: plan GB-hours at AgentUsedRAMConversion
// and the overage rate, rounded down. It ignores the plan's included GB-hours,
// as a sandbox session's usage value does.
func AgentRunComputeCostMillicents(billableMBMillis int64) int64 {
	return OverageMillicentsForBillableMBSeconds(billableMBMillis / 1000 * AgentUsedRAMConversion)
}

// roundedShare is a * b / of, rounded half up.
func roundedShare(a, b, of int64) *big.Int {
	n := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	return n.Add(n, big.NewInt(of/2)).Div(n, big.NewInt(of))
}

// agentRunOutcomes classifies every code a run that did not succeed can end
// with: true when Gregale ended it. TestAgentRunOutcomesAreClassified fails
// on a code that is missing here.
var agentRunOutcomes = map[string]bool{
	// Gregale lost the run, or could not give it what it was promised.
	"infra":                          true,
	"judge_inputs_unavailable":       true,
	"checkout":                       true,
	"context":                        true,
	"setup":                          true, // its setup image could not be mounted (ADR-20261231150500)
	"setup_interrupted":              true, // no builder finished its setup
	"setup_unavailable":              true, // the setup it goes on from is gone, or this deployment builds none
	"workspace":                      true,
	"workspace_unavailable":          true,
	"files_unavailable":              true, // of a conversation's message (ADR-20261224213000 amendment 6)
	"outputs_unavailable":            true,
	"transport_failed":               true,
	"lease_lost":                     true,
	"rejected":                       true,
	"secrets_unavailable":            true, // it never started; the message says what is missing (ADR-20261226200000 §6)
	AgentOutcomeCheckUnavailableCode: true,

	// The agent, its settings, the seller or the customer.
	"":                          false, // the harness exited, timed out or ran out of memory
	"cancelled":                 false,
	"tenant_suspended":          false,
	"output_limit":              false,
	"checkout_failed":           false,
	"checkout_too_large":        false,
	"context_unavailable":       false,
	"image_unavailable":         false,
	"agent_image_unsupported":   false, // its own image cannot run the preset (ADR-20261231150500)
	"setup_failed":              false, // its setup command ended with an error
	"setup_lockfile_missing":    false,
	"setup_too_large":           false,
	"setup_secret_found":        false,
	"invalid_run":               false,
	"no_candidate_passed":       false, // every try of a fan-out failed (ADR-20261224162000)
	"delivery_failed":           false,
	"delivery_outcome_unknown":  false,
	AgentOutcomeBudgetExhausted: false,
	AgentOutcomeLoopStopped:     false,
	AgentOutcomeMissionClosed:   false,
	AgentOutcomeResultSchema:    false,
	AgentOutcomeCheckFailedCode: false,
}

// AgentRunPlatformFault reports whether Gregale ended a run that did not
// succeed, so nobody pays for it (ADR-20261222164500 §3). reported: the run's
// VM returned a result. A code that is not classified counts as Gregale's.
func AgentRunPlatformFault(outcomeCode string, reported bool) bool {
	if outcomeCode == "invalid_result" {
		// The harness left an unreadable result.json; without a report, the
		// VM's own result could not be read.
		return !reported
	}
	platform, known := agentRunOutcomes[outcomeCode]
	return platform || !known
}

// AgentRunJudgesAgent reports whether a failed run says something about its
// agent version, for test cases and rollouts: the harness ended by itself
// (exited: the run's VM returned a result), and Gregale did not end the run.
func AgentRunJudgesAgent(outcomeCode string, exited bool) bool {
	return exited && !AgentRunPlatformFault(outcomeCode, exited)
}

// AgentRunJudgingOutcomes are the codes AgentRunJudgesAgent accepts of a run
// that exited, in order.
func AgentRunJudgingOutcomes() []string {
	out := []string{"invalid_result"}
	for code, platform := range agentRunOutcomes {
		if !platform {
			out = append(out, code)
		}
	}
	slices.Sort(out)
	return out
}

// AgentRunSetupOutcomes are the codes of a run that its version's setup ended
// before its VM (ADR-20261231150500 §5). They judge a version only against one
// with another setup.
func AgentRunSetupOutcomes() []string {
	return []string{"setup_failed", "setup_lockfile_missing", "setup_secret_found", "setup_too_large"}
}

// AgentRunPromptOutcomes are the judging outcomes that another prompt can
// change (ADR-20261227160000 §3). A replay delivers nothing, tries once and
// has no mission, so it would always seem to fix most of those left out; an
// image that cannot run the preset fails whatever the prompt.
func AgentRunPromptOutcomes() []string {
	return slices.DeleteFunc(AgentRunJudgingOutcomes(), func(code string) bool {
		switch code {
		case "cancelled", "tenant_suspended", "no_candidate_passed", "delivery_failed", "delivery_outcome_unknown", AgentOutcomeMissionClosed, "agent_image_unsupported":
			return true
		}
		return slices.Contains(AgentRunSetupOutcomes(), code)
	})
}

// AgentRunOutcomeClassified reports whether a code is classified.
func AgentRunOutcomeClassified(outcomeCode string) bool {
	_, known := agentRunOutcomes[outcomeCode]
	return known || outcomeCode == "invalid_result"
}
