package postgresdiagnosis

import (
	"reflect"
	"testing"

	"github.com/onebox-faas/faas/pkg/dbguest"
)

func TestIncidentLockChains(t *testing.T) {
	for _, tc := range []struct {
		name       string
		waiters    []dbguest.LockWait
		sessions   []dbguest.LockBlockerSession
		roots      []IncidentLockRoot
		unresolved []IncidentLockUnresolvedWaiter
	}{
		{
			name: "three session chain",
			waiters: []dbguest.LockWait{
				{PID: 902, BlockingPIDs: []int32{811}},
				{PID: 811, BlockingPIDs: []int32{701}},
			},
			sessions: []dbguest.LockBlockerSession{
				{PID: 811, State: "active", WaitingOnLock: true},
				{PID: 701, State: "idle in transaction"},
			},
			roots:      []IncidentLockRoot{{PID: 701, WaiterPIDs: []int32{811, 902}, ExampleChain: []int32{902, 811, 701}}},
			unresolved: []IncidentLockUnresolvedWaiter{},
		},
		{
			name: "branches reach multiple roots and count converging waiters once",
			waiters: []dbguest.LockWait{
				{PID: 902, BlockingPIDs: []int32{811, 812, 703}},
				{PID: 812, BlockingPIDs: []int32{701, 702}},
				{PID: 811, BlockingPIDs: []int32{701}},
			},
			sessions: []dbguest.LockBlockerSession{
				{PID: 701, State: "idle in transaction"},
				{PID: 702, State: "active"},
				{PID: 703, State: "idle"},
			},
			roots: []IncidentLockRoot{
				{PID: 701, WaiterPIDs: []int32{811, 812, 902}, ExampleChain: []int32{902, 811, 701}},
				{PID: 702, WaiterPIDs: []int32{812, 902}, ExampleChain: []int32{902, 812, 702}},
				{PID: 703, WaiterPIDs: []int32{902}, ExampleChain: []int32{902, 703}},
			},
			unresolved: []IncidentLockUnresolvedWaiter{},
		},
		{
			name: "chain ends at an unsampled upstream wait",
			waiters: []dbguest.LockWait{
				{PID: 902, BlockingPIDs: []int32{811}},
				{PID: 811, BlockingPIDs: []int32{701}},
			},
			sessions: []dbguest.LockBlockerSession{
				{PID: 811, State: "active", WaitingOnLock: true},
				{PID: 701, State: "active", WaitingOnLock: true},
			},
			roots: []IncidentLockRoot{},
			unresolved: []IncidentLockUnresolvedWaiter{
				{WaiterPID: 811, Reasons: []string{"missing_blocker_evidence"}},
				{WaiterPID: 902, Reasons: []string{"missing_blocker_evidence"}},
			},
		},
		{
			name: "cycles and prepared transactions preserve resolved branches",
			waiters: []dbguest.LockWait{
				{PID: 902, BlockingPIDs: []int32{811, 701}},
				{PID: 811, BlockingPIDs: []int32{902, 0}},
			},
			sessions: []dbguest.LockBlockerSession{{PID: 701, State: "active"}},
			roots:    []IncidentLockRoot{{PID: 701, WaiterPIDs: []int32{811, 902}, ExampleChain: []int32{811, 902, 701}}},
			unresolved: []IncidentLockUnresolvedWaiter{
				{WaiterPID: 811, Reasons: []string{"cycle", "prepared_transaction"}},
				{WaiterPID: 902, Reasons: []string{"cycle", "prepared_transaction"}},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := projectIncidentLockDetails(&dbguest.ActivitySample{
				LockWaits: int64(len(tc.waiters)), BlockedSessions: tc.waiters, BlockerSessions: tc.sessions,
			})
			if !reflect.DeepEqual(got.RootBlockers, tc.roots) || !reflect.DeepEqual(got.UnresolvedWaiters, tc.unresolved) {
				t.Fatalf("roots %+v and unresolved %+v, want %+v and %+v", got.RootBlockers, got.UnresolvedWaiters, tc.roots, tc.unresolved)
			}
		})
	}
}
