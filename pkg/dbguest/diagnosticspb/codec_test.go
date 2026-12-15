package diagnosticspb

import (
	"reflect"
	"testing"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/dbguest"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestActivityBlockerSessionRoundTrip(t *testing.T) {
	zero := int64(0)
	start := time.Now().UTC().Add(-time.Minute)
	sample := &dbguest.ActivitySample{
		SampledAt: time.Now().UTC(), ConnectionLimit: 12,
		BlockedSessions: []dbguest.LockWait{{PID: 1, BlockingPIDs: []int32{3, 4}}},
		BlockerSessions: []dbguest.LockBlockerSession{
			{PID: 3, State: "active", TransactionAgeMS: &zero, WaitingOnLock: true,
				ApplicationName: "checkout-worker", WaitEventType: "Lock", WaitEvent: "transactionid", BackendStart: &start},
			{PID: 4, State: "idle"},
		},
	}
	raw, err := proto.Marshal(Encode(sample))
	if err != nil {
		t.Fatal(err)
	}
	var wire vmmdpb.DatabaseActivitySample
	if err := proto.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if decoded := Decode(&wire); !reflect.DeepEqual(decoded, sample) {
		t.Fatalf("decoded sample %+v, want %+v", decoded, sample)
	}
}

func TestActivityDecodePreservesLegacyWaiters(t *testing.T) {
	decoded := Decode(&vmmdpb.DatabaseActivitySample{
		SampledAt: timestamppb.Now(), ConnectionLimit: 12,
		BlockedSessions: []*vmmdpb.DatabaseActivitySample_BlockedSession{{Pid: 1, BlockingPids: []int32{2}}},
	})
	if decoded == nil || !reflect.DeepEqual(decoded.BlockedSessions, []dbguest.LockWait{{PID: 1, BlockingPIDs: []int32{2}}}) ||
		len(decoded.BlockerSessions) != 0 {
		t.Fatalf("legacy waiter evidence was lost: %+v", decoded)
	}
}
