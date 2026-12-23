package state

// adr: 171 — amendment 8: interrupted runs bill the time they ran.

import (
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// interruptedExecutionWallMS is the wall time a run stopped from outside is
// billed for: from its start until its deadline, its cancellation, its last
// lease or its finish, whichever came first. The guest reports usage only when
// it ends by itself, so a timed-out or cancelled run arrives with none. Other
// statuses and runs that never reached a VM keep what was reported.
// ExecutionFinishExpiredRuns applies the same rule in SQL.
func interruptedExecutionWallMS(row Execution, status api.ExecutionStatus, reported int64, finished time.Time) int64 {
	if reported != 0 || row.StartedAt == nil ||
		(status != api.ExecutionStatusTimedOut && status != api.ExecutionStatusCancelled) {
		return reported
	}
	end := finished
	if row.DeadlineAt.Before(end) {
		end = row.DeadlineAt
	}
	for _, bound := range []*time.Time{row.CancelRequested, row.LeaseExpiresAt} {
		if bound != nil && bound.Before(end) {
			end = *bound
		}
	}
	ran := end.Sub(*row.StartedAt)
	if ran <= 0 {
		return 0
	}
	return int64((ran + time.Millisecond - 1) / time.Millisecond)
}
