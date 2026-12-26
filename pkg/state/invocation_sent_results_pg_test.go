package state_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261225120000: a batch of sent invocations records each one's sender,
// and the sender reads back many at once; ids it did not send are left out.
func TestPgSentInvocationBatchIsReadableOnlyByItsSender(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	accountID, appID, _ := seedLiveDeploy(t, store, ctx)
	template := state.Invocation{AppID: appID, AccountID: accountID, Source: state.InvocationAsyncInvoke, SentByAppID: appID,
		DueAt: time.Now().UTC(), AdmissionMaxPending: 100, AdmissionMaxBacklogBytes: 1 << 30}
	rows, err := store.EnqueueInvocationBatch(ctx, template, []json.RawMessage{json.RawMessage(`1`), json.RawMessage(`null`), json.RawMessage(`3`)}, nil)
	if err != nil || len(rows) != 3 {
		t.Fatalf("batch = %d rows, %v", len(rows), err)
	}
	ids := []string{rows[0].ID, rows[1].ID, rows[2].ID, uuid.NewString(), "not-a-uuid"}
	if _, err := store.ClaimInvocation(ctx, ids[1], "i-1", 30); err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteInvocation(ctx, ids[1], json.RawMessage(`{"ok":true}`)); err != nil {
		t.Fatal(err)
	}
	states, err := store.SentInvocationStates(ctx, appID, ids)
	if err != nil || len(states) != 3 {
		t.Fatalf("states = %+v, %v; want the three sent", states, err)
	}
	for _, st := range states {
		completed := st.ID == ids[1]
		if (st.State == state.InvocationCompleted) != completed || (st.ResultBytes > 0) != completed {
			t.Errorf("state = %+v, completed want %t", st, completed)
		}
	}
	results, err := store.SentInvocationResults(ctx, appID, ids[1:2])
	if err != nil || len(results) != 1 {
		t.Fatalf("results = %+v, %v", results, err)
	}
	var got struct{ OK bool }
	inv := results[0]
	if json.Unmarshal(inv.Result, &got) != nil || !got.OK || inv.CompletedAt == nil || inv.Outcome == nil || *inv.Outcome != state.OutcomeSuccess {
		t.Errorf("result = %+v", inv)
	}
	if states, err = store.SentInvocationStates(ctx, uuid.NewString(), ids); err != nil || len(states) != 0 {
		t.Errorf("another app read the states: %+v, %v", states, err)
	}
	if results, err = store.SentInvocationResults(ctx, uuid.NewString(), ids); err != nil || len(results) != 0 {
		t.Errorf("another app read the results: %+v, %v", results, err)
	}
	if _, err = store.SentInvocationStates(ctx, "nobody", ids); !errors.Is(err, state.ErrInvalidArgument) {
		t.Errorf("bad sender id = %v", err)
	}
}
