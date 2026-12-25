package sandboxes

import (
	"cmp"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type jobTestEnvironment struct {
	repository, commit, snapshot, build, network, matrix string
	ram                                                  int
}

func testEnvironment(r *agentstore.SandboxJobReliabilityRun) (jobTestEnvironment, bool) {
	env := jobTestEnvironment{build: r.BuildID, network: r.Network, matrix: r.Matrix, ram: r.RAMMB}
	if r.ExtraInputs || r.RAMMB <= 0 {
		return env, false
	}
	if r.State != api.SandboxJobSucceeded && (r.Progress.Outcome == nil || r.Progress.Outcome.Category != api.SandboxJobOutcomeCommand) {
		return env, false
	}
	if r.Repository != "" {
		checkout := r.Progress.Checkout
		if checkout == nil || !canonicalSandboxSHA(checkout.CommitSHA) || checkout.CommitSHA == strings.Repeat("0", 40) ||
			(checkout.Repository != "" && !strings.EqualFold(r.Repository, checkout.Repository)) {
			return env, false
		}
		env.repository, env.commit = strings.ToLower(r.Repository), checkout.CommitSHA
		return env, true
	}
	if !validSandboxSourceDigest(r.SnapshotSHA) {
		return env, false
	}
	env.snapshot = r.SnapshotSHA
	return env, true
}

// Newest receipts come first. A skipped, absent, ambiguous or truncated
// case supplies no evidence in either direction.
func jobTestReliability(runs []agentstore.SandboxJobReliabilityRun) *api.SandboxJobJUnitReliability {
	out := &api.SandboxJobJUnitReliability{FlakyTests: []api.SandboxJobFlakyTest{}}
	groups := make(map[jobTestEnvironment]map[ci.JUnitCaseID]*api.SandboxJobFlakyTest)
	for i := range runs {
		r := &runs[i]
		if r.State == api.SandboxJobCancelled {
			continue
		}
		// Gate verdicts are per job. Cross-run flakiness still uses the
		// original outcomes and requires comparable source and runtime.
		if q := r.Progress.Quality; q != nil && q.TestGate != nil {
			if out.TestGate == nil {
				out.TestGate = &api.SandboxJobTestGateStats{}
			}
			gate := q.TestGate
			switch gate.Outcome {
			case "passed":
				out.TestGate.Passed++
			case "warning":
				out.TestGate.Warnings++
			case "failed":
				out.TestGate.Failed++
			case "not_evaluated":
				out.TestGate.NotEvaluated++
			}
			out.TestGate.QuarantinedFailures += gate.Failures - gate.EffectiveFailures
			out.TestGate.QuarantinedErrors += gate.Errors - gate.EffectiveErrors
		}
		env, ok := testEnvironment(r)
		if !ok {
			out.Incomparable++
			continue
		}
		report := r.Progress.JUnit
		switch {
		case report == nil || report.Status == "unavailable":
			out.Missing++
			continue
		case report.Status == "too_large":
			out.Oversized++
			continue
		case report.Status != "parsed":
			out.Invalid++
			continue
		}
		out.Reports++
		out.OmittedCases += report.Omitted
		tests := groups[env]
		if tests == nil {
			tests = make(map[ci.JUnitCaseID]*api.SandboxJobFlakyTest)
			groups[env] = tests
		}
		for _, c := range report.Cases {
			id := ci.JUnitCaseID{Suite: c.Suite, Class: c.Class, Name: c.Name}
			test := tests[id]
			if test == nil {
				test = &api.SandboxJobFlakyTest{Suite: c.Suite, Class: c.Class, Name: c.Name, Repository: env.repository, CommitSHA: env.commit, SnapshotSHA256: env.snapshot}
				tests[id] = test
			}
			if c.Failed {
				if test.Failures == 0 {
					test.LastFailedJobID = r.ID
				}
				test.Failures++
			} else {
				if test.Passes == 0 {
					test.LastPassedJobID = r.ID
				}
				test.Passes++
			}
		}
	}
	for _, cases := range groups {
		for _, test := range cases {
			if test.Passes > 0 && test.Failures > 0 {
				out.FlakyTests = append(out.FlakyTests, *test)
			}
		}
	}
	slices.SortFunc(out.FlakyTests, func(a, b api.SandboxJobFlakyTest) int {
		return cmp.Or(cmp.Compare(b.Failures, a.Failures), cmp.Compare(b.Passes, a.Passes),
			cmp.Compare(a.Suite, b.Suite), cmp.Compare(a.Class, b.Class), cmp.Compare(a.Name, b.Name), cmp.Compare(a.LastFailedJobID, b.LastFailedJobID))
	})
	if len(out.FlakyTests) > api.SandboxJobFlakyTestsMax {
		out.Truncated = true
		out.FlakyTests = out.FlakyTests[:api.SandboxJobFlakyTestsMax]
	}
	return out
}
