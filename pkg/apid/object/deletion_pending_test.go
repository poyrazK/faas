package object

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDeletionStillPendingReturnsReceiptForDeferredPreparation(t *testing.T) {
	for _, tc := range []struct {
		state, code string
		want        bool
	}{
		{state: "dispatched", want: true},
		{state: "prepared", code: "provider_uncertain", want: true},
		{state: "prepared"},
		{state: "failed", code: "preparation_failed"},
		{state: "failed", code: "precondition_failed"},
	} {
		j := state.ObjectDeletion{ObjectDeletion: api.ObjectDeletion{State: tc.state, LastErrorCode: tc.code}}
		if got := deletionStillPending(j); got != tc.want {
			t.Fatalf("%s/%s: pending = %t, want %t", tc.state, tc.code, got, tc.want)
		}
	}
}
