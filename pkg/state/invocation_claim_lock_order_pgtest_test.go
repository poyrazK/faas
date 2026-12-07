//go:build !no_pg

// adr: 20261101093517
package state_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/conformance"
)

// Production 2026-12-05 (inbound webhook burst): schedd's capped claim took
// the account's async quota row, then reached the app row through the
// invocation UPDATE's guard_retired_workload_execution trigger (apps FOR
// SHARE). apid's capped enqueue holds that app row FOR UPDATE, and a
// completion decrements the quota row last, so enqueue -> completion -> claim
// -> enqueue formed a cycle. Postgres broke each one only after
// deadlock_timeout (1 s): ingest stalled for seconds, some answered 503, and a
// completion chosen as the victim was dropped, so the delivery was redelivered
// when its 60 s lease lapsed.
//
// The claim must therefore take the app lock before the quota row, as the
// queue-trigger claim and the capped enqueue already do (H33-27). While an
// enqueue holds the app row, a claim queued behind it must not hold the quota
// row: otherwise every completion in the account waits for it as well.
func TestClaimInvocationWithCapWaitsForAppLockBeforeQuotaRow(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	fx := conformance.Seed(t, store)
	enqueue := func() state.Invocation {
		t.Helper()
		now := time.Now().UTC()
		inv, err := store.EnqueueInvocation(ctx, state.Invocation{
			ID: uuid.NewString(), AppID: fx.App.ID, AccountID: fx.App.AccountID,
			Source: state.InvocationInboundWebhook, State: state.InvocationPending,
			Method: "POST", Path: "/hook", Payload: []byte(`{}`), DueAt: now, CreatedAt: now,
		})
		if err != nil {
			t.Fatal(err)
		}
		return inv
	}
	dispatched, queued := enqueue(), enqueue()
	if _, err := store.ClaimInvocationWithCap(ctx, dispatched.ID, "", 60, 10); err != nil {
		t.Fatalf("claim first webhook: %v", err)
	}

	// apid's capped enqueue: the app row held FOR UPDATE until commit.
	enqueuer, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = enqueuer.Rollback(context.Background()) }()
	if _, err := enqueuer.Exec(ctx, `SELECT id FROM apps WHERE id=$1 FOR UPDATE`, fx.App.ID); err != nil {
		t.Fatal(err)
	}

	claimed := make(chan error, 1)
	go func() {
		_, err := store.ClaimInvocationWithCap(ctx, queued.ID, "", 60, 10)
		claimed <- err
	}()
	waitForBlockedBackend(t, ctx, pool)

	// schedd settles the first webhook meanwhile. It decrements the quota row
	// last; it must not wait behind the blocked claim.
	completeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := store.CompleteInvocation(completeCtx, dispatched.ID, nil); err != nil {
		t.Fatalf("completion stalled behind a claim waiting for the app lock (claim holds the quota row first): %v", err)
	}

	if err := enqueuer.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-claimed:
		if err != nil && !errors.Is(err, state.ErrQuotaExceeded) {
			t.Fatalf("queued claim after the enqueue committed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("queued claim never resumed after the app lock was released")
	}
}

// waitForBlockedBackend returns once some backend of the test database waits
// on a lock another transaction holds.
func waitForBlockedBackend(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var blocked int
		if err := pool.QueryRow(ctx, `
			SELECT count(*) FROM pg_stat_activity
			 WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked > 0 {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("no backend ever blocked on the app lock")
}
