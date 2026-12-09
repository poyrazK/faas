package postgresdiagnosis

import (
	"cmp"
	"maps"
	"slices"
)

type IncidentLockRoot struct {
	PID          int32   `json:"pid"`
	WaiterPIDs   []int32 `json:"waiter_pids"`
	ExampleChain []int32 `json:"example_chain"`
}

type IncidentLockUnresolvedWaiter struct {
	WaiterPID int32    `json:"waiter_pid"`
	Reasons   []string `json:"reasons"`
}

type incidentLockWaiter struct {
	blockerPIDs         []int32
	preparedTransaction bool
	blockerLimitReached bool
}

type lockChainVisit uint8

const (
	lockChainVisiting lockChainVisit = iota + 1
	lockChainVisited
)

// Traverse the observed wait graph once per sampled waiter. Keep one
// example chain per root so branching relationships cannot multiply output.
func analyzeIncidentLockChains(waiters map[int32]incidentLockWaiter, blockers []IncidentLockBlocker) ([]IncidentLockRoot, []IncidentLockUnresolvedWaiter) {
	sessions := make(map[int32]IncidentLockSession, len(blockers))
	for _, blocker := range blockers {
		sessions[blocker.PID] = blocker.Session
	}
	rootsByPID := make(map[int32]IncidentLockRoot)
	unresolved := []IncidentLockUnresolvedWaiter{}
	for _, start := range slices.Sorted(maps.Keys(waiters)) {
		visited := make(map[int32]lockChainVisit)
		reasons := make(map[string]struct{})
		var visit func(pid int32, chain []int32)
		visit = func(pid int32, chain []int32) {
			switch visited[pid] {
			case lockChainVisiting:
				reasons["cycle"] = struct{}{}
				return
			case lockChainVisited:
				return
			}
			chain = append(chain, pid)
			visited[pid] = lockChainVisiting

			if waiter, sampled := waiters[pid]; sampled {
				if waiter.preparedTransaction {
					reasons["prepared_transaction"] = struct{}{}
				}
				if waiter.blockerLimitReached {
					reasons["blocker_limit_reached"] = struct{}{}
				}
				if len(waiter.blockerPIDs) == 0 && !waiter.preparedTransaction {
					reasons["missing_blocker_evidence"] = struct{}{}
				}
				for _, blocker := range waiter.blockerPIDs {
					visit(blocker, chain)
				}
			} else if session := sessions[pid]; session.Status == "observed" && session.WaitingOnLock != nil && !*session.WaitingOnLock {
				root := rootsByPID[pid]
				root.PID = pid
				root.WaiterPIDs = append(root.WaiterPIDs, start)
				if len(chain) > len(root.ExampleChain) {
					root.ExampleChain = slices.Clone(chain)
				}
				rootsByPID[pid] = root
			} else {
				reasons["missing_blocker_evidence"] = struct{}{}
			}
			visited[pid] = lockChainVisited
		}
		visit(start, nil)
		if len(reasons) > 0 {
			unresolved = append(unresolved, IncidentLockUnresolvedWaiter{WaiterPID: start, Reasons: slices.Sorted(maps.Keys(reasons))})
		}
	}

	roots := make([]IncidentLockRoot, 0, len(rootsByPID))
	for _, root := range rootsByPID {
		roots = append(roots, root)
	}
	slices.SortFunc(roots, func(a, b IncidentLockRoot) int {
		if byCount := cmp.Compare(len(b.WaiterPIDs), len(a.WaiterPIDs)); byCount != 0 {
			return byCount
		}
		return cmp.Compare(a.PID, b.PID)
	})
	return roots, unresolved
}
