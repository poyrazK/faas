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

func TestDeletionReceiptOnlyForMatchingRequest(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	j := state.ObjectDeletion{ObjectDeletion: api.ObjectDeletion{ID: id, Key: "a", State: "failed", LastErrorCode: "precondition_failed"},
		ExpectedCurrentVersionID: "22222222-2222-4222-8222-222222222222"}
	same := api.ObjectDeletionRequest{ID: id, Key: "a", ExpectedCurrentVersionID: j.ExpectedCurrentVersionID}
	if !deletionMatchesRequest(j, same) {
		t.Fatal("a replay of the same request lost its receipt")
	}
	for name, req := range map[string]api.ObjectDeletionRequest{
		"key":          {ID: id, Key: "b", ExpectedCurrentVersionID: j.ExpectedCurrentVersionID},
		"selector":     {ID: id, Key: "a", VersionID: "33333333-3333-4333-8333-333333333333"},
		"precondition": {ID: id, Key: "a", ExpectedCurrentVersionID: api.ObjectDeletionExpectAbsent},
	} {
		if deletionMatchesRequest(j, req) {
			t.Fatalf("reused ID with a different %s got another request's receipt", name)
		}
	}
}
