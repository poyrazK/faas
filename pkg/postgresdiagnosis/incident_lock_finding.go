package postgresdiagnosis

import (
	"fmt"
	"time"
)

type IncidentLockFinding struct {
	Code             string    `json:"code"`
	Detail           string    `json:"detail"`
	SampledAt        time.Time `json:"sampled_at"`
	EvidenceRefs     []string  `json:"evidence_refs"`
	NextAction       string    `json:"next_action"`
	NextActionDetail string    `json:"next_action_detail"`
}

func projectIncidentLockFinding(pressure *IncidentLivePressure) *IncidentLockFinding {
	if pressure.Status != "observed" || pressure.SampledAt == nil || pressure.Transactions == nil || pressure.Transactions.LockWaits == 0 {
		return nil
	}
	finding := &IncidentLockFinding{
		Code:             "lock_waits_observed",
		Detail:           fmt.Sprintf("PostgreSQL observed lock waits on this database (%d waiting).", pressure.Transactions.LockWaits),
		SampledAt:        *pressure.SampledAt,
		EvidenceRefs:     []string{"/live_pressure/transactions/lock_waits"},
		NextAction:       "collect_lock_details",
		NextActionDetail: "Rerun the incident with lock details to trace the sampled waiters.",
	}

	locks := pressure.LockDetails
	if locks == nil {
		return finding
	}
	if len(locks.RootBlockers) > 0 {
		root := locks.RootBlockers[0]
		finding.Detail += fmt.Sprintf(" PID %d is an observed root for %d of the sampled waiters.", root.PID, len(root.WaiterPIDs))
		finding.EvidenceRefs = append(finding.EvidenceRefs, "/live_pressure/lock_details/root_blockers/0")
		finding.NextAction = "inspect_root_blocker"
		finding.NextActionDetail = "Review the observed root blocker in the PostgreSQL session list."
	}
	if locks.Truncated {
		finding.Detail += fmt.Sprintf(" Blocker details cover %d of %d waiters.", locks.SampledWaiters, locks.TotalWaiters)
		finding.EvidenceRefs = append(finding.EvidenceRefs, "/live_pressure/lock_details/truncated")
	}
	if locks.BlockerLimitReached {
		finding.Detail += " A waiter reached the blocker list limit."
		finding.EvidenceRefs = append(finding.EvidenceRefs, "/live_pressure/lock_details/blocker_limit_reached")
	}
	if len(locks.UnresolvedWaiters) > 0 {
		finding.Detail += " Some waiter chains have unresolved branches."
		finding.EvidenceRefs = append(finding.EvidenceRefs, "/live_pressure/lock_details/unresolved_waiters")
	}
	if locks.Truncated || locks.BlockerLimitReached || len(locks.UnresolvedWaiters) > 0 || len(locks.RootBlockers) == 0 {
		finding.NextAction = "resample_lock_details"
		finding.NextActionDetail = "If contention continues, rerun the incident with lock details to refresh the sample."
	}
	return finding
}
