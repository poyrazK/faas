//go:build !no_pg

// adr: 1740
package state_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgFrozenThawGuards(t *testing.T) {
	store, _, _ := pgWithPool(t)
	testFrozenThawGuards(t, store)
}

// A cold capability probe must not acquire a second connection while a
// thaw holds the only one. Cover both the ticket and the ordinary fence.
func TestPgThawWithOneConnection(t *testing.T) {
	for _, path := range []string{"ticket", "fence"} {
		t.Run(path, func(t *testing.T) {
			store, ctx, pool := pgWithPool(t)
			_, thaw := seedFrozenThaw(t, store, runtimeSecretNodeForTest(t, store))
			frozen, err := store.InstanceByID(ctx, thaw.InstanceID)
			if err != nil {
				t.Fatal(err)
			}
			until := time.Now().UTC().Truncate(time.Microsecond).Add(time.Minute)
			if err := store.SetInstanceStartupCPUBoostUntil(ctx, thaw.InstanceID, &until); err != nil {
				t.Fatal(err)
			}
			cfg := pool.Config()
			cfg.MaxConns, cfg.MinConns = 1, 0
			single, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer single.Close()
			cold := state.NewPgStore(single)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var got state.Instance
			if path == "ticket" {
				got, err = cold.ThawFrozenInstance(ctx, thaw)
			} else {
				got, err = cold.PublishOwnedInstanceRuntime(ctx, state.RuntimeInstancePublication{
					AccountID: thaw.AccountID, AppID: thaw.AppID, InstanceID: thaw.InstanceID,
					NodeID: thaw.NodeID, WakeID: thaw.WakeID, ExpectedState: string(state.StateFrozen),
					Fence: thaw.Fence.SecretFence, ConfigFence: thaw.Fence,
					Netns: frozen.Netns, HostIP: frozen.HostIP, GuestUID: frozen.GuestUID,
				})
			}
			if err != nil || got.State != string(state.StateRunning) {
				t.Fatalf("thaw with a single connection = %+v, %v", got, err)
			}
			assertReturnedBoost(t, got, until)
		})
	}
}

func TestPgFrozenThawSelectionAgreesWithWake(t *testing.T) {
	store, _, _ := pgWithPool(t)
	testFrozenThawSelectionAgreesWithWake(t, store)
}

func TestPgAppRuntimeGeneration(t *testing.T) {
	store, _, _ := pgWithPool(t)
	testAppRuntimeGeneration(t, store)
}

// The thaw takes the app's runtime fences without waiting. A concurrent
// write holding the app row for a few milliseconds made it busy, and schedd
// parked the warm VM instead of thawing it (prod 2026-11-22). The thaw
// replays its transaction like every other publication (ADR-595).
func TestPgFrozenThawReplaysABusyRuntimeFence(t *testing.T) {
	store, _, pool := pgWithPool(t)
	node := runtimeSecretNodeForTest(t, store)
	_, thaw := seedFrozenThaw(t, store, node)
	ctx := t.Context()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Tx.Rollback is not safe for concurrent use: the timer and the deferred
	// cleanup share one rollback, and a late caller waits for the first.
	var rollbackOnce sync.Once
	rollback := func() { rollbackOnce.Do(func() { _ = tx.Rollback(ctx) }) }
	defer rollback()
	if _, err := tx.Exec(ctx, `SELECT id FROM apps WHERE id=$1 FOR UPDATE`, thaw.AppID); err != nil {
		t.Fatal(err)
	}
	release := time.AfterFunc(50*time.Millisecond, rollback)
	defer release.Stop()
	ins, err := store.ThawFrozenInstance(ctx, thaw)
	if err != nil || ins.State != string(state.StateRunning) {
		t.Fatalf("thaw behind a briefly held app row = %+v, %v; want running", ins, err)
	}
}
