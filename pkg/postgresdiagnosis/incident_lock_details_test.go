package postgresdiagnosis

import (
	"reflect"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/dbguest"
)

func TestIncidentLockDetailsGroupsSampledWaiters(t *testing.T) {
	age, waiting, notWaiting := int64(8000), true, false
	sample := &dbguest.ActivitySample{
		LockWaits: 8,
		BlockedSessions: []dbguest.LockWait{
			{PID: 106, BlockingPIDs: []int32{50, 49}},
			{PID: 105, BlockingPIDs: []int32{60, 0, 60}},
			{PID: 104},
			{PID: 103, BlockingPIDs: []int32{0}},
			{PID: 102, BlockingPIDs: []int32{60}},
			{PID: 101, BlockingPIDs: []int32{60}},
		},
		BlockerSessions: []dbguest.LockBlockerSession{
			{PID: 60, State: "idle in transaction", TransactionAgeMS: &age,
				ApplicationName: "checkout-worker", WaitEventType: "Client", WaitEvent: "ClientRead"},
			{PID: 49, State: "active", WaitingOnLock: true},
			{PID: 100, State: "idle"},
		},
	}
	want := &IncidentLockDetails{
		TotalWaiters: 8, SampledWaiters: 6, Truncated: true,
		Blockers: []IncidentLockBlocker{
			{PID: 60, WaiterPIDs: []int32{101, 102, 105},
				Session: IncidentLockSession{Status: "observed", State: "idle in transaction", TransactionAgeMS: &age, WaitingOnLock: &notWaiting,
					ApplicationName: "checkout-worker", WaitEventType: "Client", WaitEvent: "ClientRead"}},
			{PID: 49, WaiterPIDs: []int32{106},
				Session: IncidentLockSession{Status: "observed", State: "active", WaitingOnLock: &waiting}},
			{PID: 50, WaiterPIDs: []int32{106}, Session: IncidentLockSession{Status: "unavailable"}},
		},
		RootBlockers: []IncidentLockRoot{{PID: 60, WaiterPIDs: []int32{101, 102, 105}, ExampleChain: []int32{101, 60}}},
		UnresolvedWaiters: []IncidentLockUnresolvedWaiter{
			{WaiterPID: 103, Reasons: []string{"prepared_transaction"}},
			{WaiterPID: 104, Reasons: []string{"missing_blocker_evidence"}},
			{WaiterPID: 105, Reasons: []string{"prepared_transaction"}},
			{WaiterPID: 106, Reasons: []string{"missing_blocker_evidence"}},
		},
		PreparedTransactionWaiterPIDs:  []int32{103, 105},
		WaiterPIDsWithoutKnownBlockers: []int32{104},
	}
	if got := projectIncidentLockDetails(sample); !reflect.DeepEqual(got, want) {
		t.Fatalf("lock details %+v, want %+v", got, want)
	}
}

func TestIncidentLockDetailsBoundsWaitersAndBlockers(t *testing.T) {
	sample := &dbguest.ActivitySample{LockWaits: 23}
	for i := range 23 {
		sample.BlockedSessions = append(sample.BlockedSessions, dbguest.LockWait{PID: int32(100 + i)})
		sample.BlockedSessions[0].BlockingPIDs = append(sample.BlockedSessions[0].BlockingPIDs, int32(200+i))
	}
	got := projectIncidentLockDetails(sample)
	if !got.Truncated || !got.BlockerLimitReached || got.SampledWaiters != 20 || len(got.Blockers) != 20 ||
		got.Blockers[19].PID != 219 || !slices.Equal(got.Blockers[19].WaiterPIDs, []int32{100}) ||
		len(got.WaiterPIDsWithoutKnownBlockers) != 19 || got.WaiterPIDsWithoutKnownBlockers[18] != 119 ||
		len(got.UnresolvedWaiters) != 20 || !slices.Equal(got.UnresolvedWaiters[0].Reasons, []string{"blocker_limit_reached", "missing_blocker_evidence"}) {
		t.Fatalf("lock sample exceeded its bounds: %+v", got)
	}
	empty := projectIncidentLockDetails(&dbguest.ActivitySample{})
	if empty.TotalWaiters != 0 || empty.SampledWaiters != 0 || empty.Truncated || empty.Blockers == nil || len(empty.Blockers) != 0 ||
		empty.RootBlockers == nil || len(empty.RootBlockers) != 0 || empty.UnresolvedWaiters == nil || len(empty.UnresolvedWaiters) != 0 {
		t.Fatalf("expected an observed empty lock sample: %+v", empty)
	}
}
