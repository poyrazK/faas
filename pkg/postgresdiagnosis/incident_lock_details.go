package postgresdiagnosis

import (
	"cmp"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/dbguest"
)

// Native diagnostics bounds both the number of sampled waiters and blocker
// PIDs per waiter to 20 in dbguest.ActivitySQL.
const incidentLockDetailLimit = 20

type IncidentLockDetails struct {
	TotalWaiters                   int64                          `json:"total_waiters"`
	SampledWaiters                 int                            `json:"sampled_waiters"`
	Truncated                      bool                           `json:"truncated"`
	BlockerLimitReached            bool                           `json:"blocker_limit_reached"`
	Blockers                       []IncidentLockBlocker          `json:"blockers"`
	RootBlockers                   []IncidentLockRoot             `json:"root_blockers"`
	UnresolvedWaiters              []IncidentLockUnresolvedWaiter `json:"unresolved_waiters"`
	PreparedTransactionWaiterPIDs  []int32                        `json:"prepared_transaction_waiter_pids,omitempty"`
	WaiterPIDsWithoutKnownBlockers []int32                        `json:"waiter_pids_without_known_blockers,omitempty"`
}

type IncidentLockBlocker struct {
	PID        int32               `json:"pid"`
	WaiterPIDs []int32             `json:"waiter_pids"`
	Session    IncidentLockSession `json:"session"`
}

type IncidentLockSession struct {
	Status           string     `json:"status"`
	State            string     `json:"state,omitempty"`
	TransactionAgeMS *int64     `json:"transaction_age_ms,omitempty"`
	WaitingOnLock    *bool      `json:"waiting_on_lock,omitempty"`
	ApplicationName  string     `json:"application_name,omitempty"`
	WaitEventType    string     `json:"wait_event_type,omitempty"`
	WaitEvent        string     `json:"wait_event,omitempty"`
	BackendStart     *time.Time `json:"backend_start,omitempty"`
}

func projectIncidentLockDetails(sample *dbguest.ActivitySample) *IncidentLockDetails {
	out := &IncidentLockDetails{TotalWaiters: sample.LockWaits, Blockers: []IncidentLockBlocker{}}
	waitersByBlocker := make(map[int32][]int32)
	waiters := make(map[int32]incidentLockWaiter)
	waiterLimit := min(int64(incidentLockDetailLimit), sample.LockWaits)
	for _, wait := range sample.BlockedSessions[:min(len(sample.BlockedSessions), incidentLockDetailLimit)] {
		if int64(len(waiters)) >= waiterLimit {
			break
		}
		if _, seen := waiters[wait.PID]; seen || wait.PID <= 0 {
			continue
		}
		waiter := incidentLockWaiter{blockerLimitReached: len(wait.BlockingPIDs) >= incidentLockDetailLimit}
		out.BlockerLimitReached = out.BlockerLimitReached || waiter.blockerLimitReached

		seenBlockers := make(map[int32]struct{})
		for _, blocker := range wait.BlockingPIDs[:min(len(wait.BlockingPIDs), incidentLockDetailLimit)] {
			if _, seen := seenBlockers[blocker]; seen || blocker < 0 {
				continue
			}
			seenBlockers[blocker] = struct{}{}
			if blocker == 0 {
				// PostgreSQL uses zero for any prepared transaction. It
				// cannot identify a shared blocker between these waiters.
				out.PreparedTransactionWaiterPIDs = append(out.PreparedTransactionWaiterPIDs, wait.PID)
				waiter.preparedTransaction = true
			} else {
				waitersByBlocker[blocker] = append(waitersByBlocker[blocker], wait.PID)
				waiter.blockerPIDs = append(waiter.blockerPIDs, blocker)
			}
		}
		if len(seenBlockers) == 0 {
			out.WaiterPIDsWithoutKnownBlockers = append(out.WaiterPIDsWithoutKnownBlockers, wait.PID)
		}
		slices.Sort(waiter.blockerPIDs)
		waiters[wait.PID] = waiter
	}
	out.SampledWaiters = len(waiters)
	out.Truncated = int64(out.SampledWaiters) < out.TotalWaiters
	sessionsByPID := make(map[int32]dbguest.LockBlockerSession, len(sample.BlockerSessions))
	for _, session := range sample.BlockerSessions {
		sessionsByPID[session.PID] = session
	}
	for pid, waiters := range waitersByBlocker {
		slices.Sort(waiters)
		out.Blockers = append(out.Blockers, IncidentLockBlocker{
			PID: pid, WaiterPIDs: waiters, Session: projectIncidentLockSession(sessionsByPID[pid]),
		})
	}
	slices.SortFunc(out.Blockers, func(a, b IncidentLockBlocker) int {
		if byCount := cmp.Compare(len(b.WaiterPIDs), len(a.WaiterPIDs)); byCount != 0 {
			return byCount
		}
		return cmp.Compare(a.PID, b.PID)
	})
	slices.Sort(out.PreparedTransactionWaiterPIDs)
	slices.Sort(out.WaiterPIDsWithoutKnownBlockers)
	out.RootBlockers, out.UnresolvedWaiters = analyzeIncidentLockChains(waiters, out.Blockers)
	return out
}

func projectIncidentLockSession(sample dbguest.LockBlockerSession) IncidentLockSession {
	switch sample.State {
	case "active", "idle", "idle in transaction", "idle in transaction (aborted)", "fastpath function call":
		session := IncidentLockSession{
			Status: "observed", State: sample.State, WaitingOnLock: &sample.WaitingOnLock,
			ApplicationName: sample.ApplicationName, WaitEventType: sample.WaitEventType, WaitEvent: sample.WaitEvent,
			BackendStart: sample.BackendStart,
		}
		if sample.TransactionAgeMS != nil && *sample.TransactionAgeMS >= 0 {
			session.TransactionAgeMS = sample.TransactionAgeMS
		}
		return session
	default:
		return IncidentLockSession{Status: "unavailable"}
	}
}
