package agentcontext

// Package canaries (ADR-20261218233807 §7.2): a share of new context runs
// gets a candidate version instead of live. Assignment is a hash of the
// canary and the run key, so every call and read of a run lands on the same
// arm without storing anything, and a new canary reshuffles runs.

import (
	"crypto/sha256"
	"encoding/binary"

	"github.com/onebox-faas/faas/pkg/api"
)

// Canary is a package's active canary as injection and reads see it.
type Canary struct {
	ID      string
	Version int
	Percent int
}

// CanaryArm reports whether a run belongs to the canary's candidate arm.
// A call without a run key is not a run, so it stays on live.
func CanaryArm(c Canary, runKey string) bool {
	if runKey == "" || c.ID == "" || c.Version < 1 || c.Percent <= 0 {
		return false
	}
	sum := sha256.Sum256([]byte(c.ID + "\x00" + runKey))
	return int(binary.BigEndian.Uint64(sum[:8])%100) < c.Percent
}

// CanaryArmStats is one arm's runs since the canary started.
type CanaryArmStats struct {
	Runs, RunsWithOutcome, Successes int64
	Tokens, CostMillicents           int64
}

// CanaryThresholds are a canary's rollback settings.
type CanaryThresholds struct {
	MaxSuccessRateDrop, MaxTokensIncreasePercent, MaxCostIncreasePercent int
	MinRuns, MinRunsWithOutcome                                          int
}

// JudgeCanary decides whether a canary rolls back, and why. Tokens and cost
// per run are judged once both arms have MinRuns runs; success rate only
// once both have MinRunsWithOutcome runs that posted an outcome, and until
// then outcomesMissing is true. A run without an outcome counts for tokens
// and cost and is never a failure.
func JudgeCanary(live, candidate CanaryArmStats, t CanaryThresholds) (reason string, outcomesMissing bool) {
	outcomesMissing = live.RunsWithOutcome < int64(t.MinRunsWithOutcome) || candidate.RunsWithOutcome < int64(t.MinRunsWithOutcome)
	if !outcomesMissing {
		// live rate − candidate rate > drop, in integer percentage points
		// scaled by both denominators: (ls·cn − cs·ln)·100 > drop·ln·cn.
		ln, cn := live.RunsWithOutcome, candidate.RunsWithOutcome
		if (live.Successes*cn-candidate.Successes*ln)*100 > int64(t.MaxSuccessRateDrop)*ln*cn {
			return api.AgentContextCanaryReasonSuccessRate, false
		}
	}
	if live.Runs < int64(t.MinRuns) || candidate.Runs < int64(t.MinRuns) {
		return "", outcomesMissing
	}
	if perRunOver(live.Tokens, live.Runs, candidate.Tokens, candidate.Runs, t.MaxTokensIncreasePercent) {
		return api.AgentContextCanaryReasonTokens, outcomesMissing
	}
	if perRunOver(live.CostMillicents, live.Runs, candidate.CostMillicents, candidate.Runs, t.MaxCostIncreasePercent) {
		return api.AgentContextCanaryReasonCost, outcomesMissing
	}
	return "", outcomesMissing
}

// perRunOver reports candidate/cRuns > live/lRuns · (1 + pct/100), without
// division: candidate·lRuns·100 > live·cRuns·(100+pct).
func perRunOver(live, lRuns, candidate, cRuns int64, pct int) bool {
	return candidate*lRuns*100 > live*cRuns*int64(100+pct)
}
