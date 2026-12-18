package sandboxes

import (
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const unknownTestFailure = "unknown_failure"

func recordedTestGate(run *agentstore.SandboxJobReliabilityRun) *api.SandboxJobTestGateResult {
	if q := run.Progress.Quality; q != nil {
		return q.TestGate
	}
	return nil
}

// The historical gate may have matched a case beyond the inventory limit.
// Overlay those identities without counting the same failure twice.
func retainedTestOutcomes(run *agentstore.SandboxJobReliabilityRun) map[ci.JUnitCaseID]string {
	tests := make(map[ci.JUnitCaseID]string)
	if report := run.Progress.JUnit; report != nil && report.Status == "parsed" {
		for _, c := range report.Cases {
			id := ci.JUnitCaseID{Suite: c.Suite, Class: c.Class, Name: c.Name}
			switch {
			case c.Errored:
				tests[id] = ci.JUnitErrored
			case c.Failed && report.Totals == nil:
				tests[id] = unknownTestFailure
			case c.Failed:
				tests[id] = ci.JUnitFailed
			default:
				tests[id] = ci.JUnitPassed
			}
		}
	}
	if g := recordedTestGate(run); g != nil {
		for _, match := range g.Quarantined {
			tests[quarantineID(match.SandboxJobQuarantine)] = match.Outcome
		}
	}
	return tests
}

func quarantineID(q api.SandboxJobQuarantine) ci.JUnitCaseID {
	return ci.JUnitCaseID{Suite: q.Suite, Class: q.Class, Name: q.Name}
}

// Match complete and unambiguous identities before trimming the inventory.
func jobQuarantineMatches(rules []api.SandboxJobQuarantine, cases []ci.JUnitCase, counts map[ci.JUnitCaseID]int) []api.SandboxJobQuarantinedTest {
	if len(rules) == 0 {
		return nil
	}
	byID := make(map[ci.JUnitCaseID]api.SandboxJobQuarantine, len(rules))
	for _, rule := range rules {
		byID[quarantineID(rule)] = rule
	}
	var matches []api.SandboxJobQuarantinedTest
	for _, test := range cases {
		if test.Outcome != ci.JUnitFailed && test.Outcome != ci.JUnitErrored {
			continue
		}
		if rule, ok := byID[test.ID]; ok && test.Identified && counts[test.ID] == 1 {
			matches = append(matches, api.SandboxJobQuarantinedTest{SandboxJobQuarantine: rule, Outcome: test.Outcome})
		}
	}
	return matches
}

// Live checks and simulations start from raw counts so a proposal can
// remove or replace exceptions without inheriting the original verdict.
func evaluateJobTestGate(g api.SandboxJobTestGate, status string, totals agentstore.SandboxJobJUnitTotals, matches []api.SandboxJobQuarantinedTest, now time.Time) api.SandboxJobTestGateResult {
	out := api.SandboxJobTestGateResult{Mode: g.Mode, ReportStatus: status, EvaluatedAt: now, Outcome: "not_evaluated"}
	if status != "parsed" {
		if !g.RequireReport {
			return out
		}
		out.Violations = append(out.Violations, "require_report")
	} else {
		out.Executed, out.Skipped = totals.Executed, totals.Skipped
		out.Failures, out.Errors = totals.Failures, totals.Errors
		out.EffectiveFailures, out.EffectiveErrors = totals.Failures, totals.Errors
		for _, match := range matches {
			if !now.Before(match.ExpiresAt) {
				continue
			}
			switch match.Outcome {
			case ci.JUnitFailed:
				out.EffectiveFailures--
			case ci.JUnitErrored:
				out.EffectiveErrors--
			default:
				continue
			}
			out.Quarantined = append(out.Quarantined, match)
		}
		if g.MaxFailures != nil && out.EffectiveFailures > *g.MaxFailures {
			out.Violations = append(out.Violations, "max_failures")
		}
		if g.MaxErrors != nil && out.EffectiveErrors > *g.MaxErrors {
			out.Violations = append(out.Violations, "max_errors")
		}
		if g.MinTests != nil && out.Executed < *g.MinTests {
			out.Violations = append(out.Violations, "min_tests")
		}
	}
	switch {
	case len(out.Violations) == 0:
		out.Outcome = "passed"
	case g.Mode == "warn":
		out.Outcome = "warning"
	default:
		out.Outcome = "failed"
	}
	return out
}
