package state_test

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state"
)

// send-batch admitted each message in its own transaction (~34 ms each on
// production, 2026-11-12). One transaction now admits the batch in order
// against the same caps: a batch that reaches the app's pending cap keeps the
// messages under it and refuses the next with the depth error.
func TestPgEnqueueInvocationBatchAdmitsInOrderUpToTheCap(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	accountID, appID, _ := seedLiveDeploy(t, store, ctx)
	template := state.Invocation{AppID: appID, AccountID: accountID, Source: state.InvocationQueue, QueueName: "default",
		DueAt: time.Now().UTC(), AdmissionMaxPending: 5, AdmissionMaxBacklogBytes: 1 << 30}
	payloads := make([]json.RawMessage, 8)
	for i := range payloads {
		payloads[i] = json.RawMessage(`{"n":` + string(rune('0'+i)) + `}`)
	}
	var batcher state.InvocationBatchEnqueuer = store
	rows, err := batcher.EnqueueInvocationBatch(ctx, template, payloads, nil)
	var depth *state.InvocationDepthError
	if !errors.As(err, &depth) || depth.Limit != 5 || len(rows) != 5 {
		t.Fatalf("batch past the cap = %d rows, err %v; want 5 rows and the depth error", len(rows), err)
	}
	for i, row := range rows {
		var got struct{ N int }
		if row.ID == "" || json.Unmarshal(row.Payload, &got) != nil || got.N != i {
			t.Fatalf("row %d = id %q payload %s, want payload %s in order", i, row.ID, row.Payload, payloads[i])
		}
	}
	stats, err := store.QueueAppTelemetry(ctx, appID, 100)
	if err != nil || stats.Depth != 5 {
		t.Fatalf("queue depth after the batch = %d, err %v; want 5", stats.Depth, err)
	}
	if _, err := batcher.EnqueueInvocationBatch(ctx, state.Invocation{AppID: appID, AccountID: accountID, Source: state.InvocationQueue,
		WorkPolicyName: "keyed"}, payloads, nil); !errors.Is(err, state.ErrInvocationBatchUnsupported) {
		t.Fatalf("keyed template err = %v, want ErrInvocationBatchUnsupported", err)
	}
}

// Concurrent batches to one app serialise on its lock and together never pass
// the pending cap. Queue sends admit single rows unlocked (AdmissionUnlocked);
// a batch still takes the lock, or concurrent batches deadlock on the
// backlog counter slots (prod re-run 2026-11-18).
func TestPgConcurrentInvocationBatchesStayUnderTheCap(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	accountID, appID, _ := seedLiveDeploy(t, store, ctx)
	template := state.Invocation{AppID: appID, AccountID: accountID, Source: state.InvocationQueue, QueueName: "default",
		DueAt: time.Now().UTC(), AdmissionMaxPending: 150, AdmissionMaxBacklogBytes: 1 << 30, AdmissionUnlocked: true}
	payloads := make([]json.RawMessage, 100)
	for i := range payloads {
		payloads[i] = json.RawMessage(`{}`)
	}
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		admitted int
	)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rows, err := store.EnqueueInvocationBatch(ctx, template, payloads, nil)
			if err != nil && !errors.Is(err, state.ErrQuotaExceeded) {
				t.Errorf("batch: %v", err)
			}
			mu.Lock()
			admitted += len(rows)
			mu.Unlock()
		}()
	}
	wg.Wait()
	stats, err := store.QueueAppTelemetry(ctx, appID, 1000)
	if err != nil || admitted != 150 || stats.Depth != 150 {
		t.Fatalf("admitted %d, depth %d, err %v; want exactly the cap of 150", admitted, stats.Depth, err)
	}
}

// adr: 20261225120000
// A map repeats a batch whose answer it lost under the same ids: the taken ids
// refuse the whole batch, so no input is stored twice.
func TestPgEnqueueInvocationBatchKeepsItsIDs(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	accountID, appID, _ := seedLiveDeploy(t, store, ctx)
	template := state.Invocation{AppID: appID, AccountID: accountID, Source: state.InvocationAsyncInvoke, DueAt: time.Now().UTC()}
	payloads := []json.RawMessage{json.RawMessage(`1`), json.RawMessage(`2`), json.RawMessage(`3`)}
	ids := []string{uuid.NewString(), uuid.NewString(), uuid.NewString()}
	rows, err := store.EnqueueInvocationBatch(ctx, template, payloads[:2], ids[:2])
	if err != nil || len(rows) != 2 || rows[0].ID != ids[0] || rows[1].ID != ids[1] {
		t.Fatalf("batch = %+v, %v; want ids %v", rows, err, ids[:2])
	}
	if rows, err := store.EnqueueInvocationBatch(ctx, template, payloads[1:], ids[1:]); !errors.Is(err, state.ErrConflict) || len(rows) != 0 {
		t.Fatalf("batch with a taken id = %d rows, %v; want ErrConflict", len(rows), err)
	}
	if _, err := store.InvocationByID(ctx, ids[2]); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("the refused batch stored a row: %v", err)
	}
	if _, err := store.EnqueueInvocationBatch(ctx, template, payloads, ids[:1]); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("too few ids = %v, want ErrInvalidArgument", err)
	}
}
