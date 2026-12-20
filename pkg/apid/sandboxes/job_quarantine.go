package sandboxes

import (
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	quarantineExpiryWindow  = 7 * 24 * time.Hour
	quarantineRemovalPasses = 3
)

func quarantineHealth(gate *api.SandboxJobTestGate, runs []agentstore.SandboxJobReliabilityRun, now time.Time) []api.SandboxJobQuarantineHealth {
	if gate == nil || len(gate.Quarantine) == 0 {
		return nil
	}
	out := make([]api.SandboxJobQuarantineHealth, len(gate.Quarantine))
	byID := make(map[ci.JUnitCaseID]*api.SandboxJobQuarantineHealth, len(out))
	for i, rule := range gate.Quarantine {
		status := "active"
		switch {
		case !now.Before(rule.ExpiresAt):
			status = "expired"
		case !rule.ExpiresAt.After(now.Add(quarantineExpiryWindow)):
			status = "expiring_soon"
		}
		out[i] = api.SandboxJobQuarantineHealth{SandboxJobQuarantine: rule, Status: status}
		byID[quarantineID(rule)] = &out[i]
	}
	// The newest consecutive observations are the evidence for removal.
	// Missing, skipped or incomparable runs must interrupt the streak.
	completed := 0
	for i := range runs {
		run := &runs[i]
		if run.State == api.SandboxJobCancelled {
			continue
		}
		if g := recordedTestGate(run); g != nil {
			for _, match := range g.Quarantined {
				if entry := byID[quarantineID(match.SandboxJobQuarantine)]; entry != nil {
					switch match.Outcome {
					case ci.JUnitFailed:
						entry.SuppressedFailures++
					case ci.JUnitErrored:
						entry.SuppressedErrors++
					}
				}
			}
		}
		tests := retainedTestOutcomes(run)
		_, eligible := testEnvironment(run)
		for id, entry := range byID {
			switch tests[id] {
			case ci.JUnitPassed:
				entry.Passes++
				if eligible && entry.RecentPasses == completed {
					entry.RecentPasses++
				}
			case ci.JUnitFailed, ci.JUnitErrored, unknownTestFailure:
				entry.Failures++
				if entry.LastFailedJobID == "" {
					entry.LastFailedJobID = run.ID
				}
			}
		}
		completed++
	}
	for i := range out {
		out[i].RecommendRemoval = out[i].Status != "expired" && out[i].RecentPasses >= quarantineRemovalPasses
	}
	return out
}
