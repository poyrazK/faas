package object

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDeletionStillPendingReturnsReceiptForDeferredPreparation(t *testing.T) {
	for _, tc := range []struct {
		state, code   string
		want, receipt bool
	}{
		{state: "dispatched", want: true, receipt: true},
		{state: "prepared", code: "provider_uncertain", want: true, receipt: true},
		{state: "prepared", code: "configuration", want: true, receipt: true},
		{state: "prepared"},
		{state: "failed", code: "preparation_failed"},
		{state: "failed", code: "precondition_failed", receipt: true},
	} {
		j := state.ObjectDeletion{ObjectDeletion: api.ObjectDeletion{State: tc.state, LastErrorCode: tc.code}}
		if got := deletionStillPending(j); got != tc.want {
			t.Fatalf("%s/%s: pending = %t, want %t", tc.state, tc.code, got, tc.want)
		}
		if got := deletionAnswersWithReceipt(j); got != tc.receipt {
			t.Fatalf("%s/%s: receipt = %t, want %t", tc.state, tc.code, got, tc.receipt)
		}
	}
}
