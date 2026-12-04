//go:build !no_pg

package state_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/internal/gatewayinventory"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgCacheInspectionRosterWaitsForPublicInventoryExpiry(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	store := state.NewPgStore(pool)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	create := func(address string) state.ComputeNode {
		t.Helper()
		node, err := store.CreateComputeNode(ctx, state.ComputeNode{
			Name: "cache-roster-" + uuid.NewString(), Active: true, GatewayTargetURL: &address,
			TargetURL: "tcp://10.20.30.40:50051", VPCPUs: 4, MemMB: 8192, MaxConcurrency: 16,
			AdmissionCeilingMB: 4096, VCPUBudget: 4,
		})
		if err != nil {
			t.Fatal(err)
		}
		return node
	}
	node := create("tcp://10.20.30.40:8080")
	read := func(stable, present bool) state.CacheInspectionRoster {
		t.Helper()
		roster, err := store.ReadCacheInspectionRoster(ctx)
		if err != nil || roster.Stable != stable || slices.ContainsFunc(roster.Nodes, func(n state.ComputeNode) bool { return n.ID == node.ID }) != present {
			t.Fatalf("roster = %+v, %v, want stable=%t and node present=%t", roster, err, stable, present)
		}
		return roster
	}
	settle := func() {
		t.Helper()
		if err := store.ObserveCacheInspectionRoster(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE cache_inspection_roster_guard SET observed_at = observed_at - $1 * interval '1 second'`, (gatewayinventory.MaxAge + time.Second).Seconds()); err != nil {
			t.Fatal(err)
		}
	}
	read(false, true)
	settle()
	before := read(true, true)
	newGateway := create("tcp://10.20.30.41:8080")
	afterAddition := read(true, true)
	if afterAddition.Generation == before.Generation || !slices.ContainsFunc(afterAddition.Nodes, func(n state.ComputeNode) bool { return n.ID == newGateway.ID }) {
		t.Fatalf("adding a gateway did not update the roster: %+v", afterAddition)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE compute_nodes SET lifecycle = 'draining' WHERE id = $1`, node.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.ObserveCacheInspectionRoster(ctx); err != nil {
		t.Fatal(err)
	}
	read(true, true)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	after := read(false, false)
	if after.Generation == afterAddition.Generation {
		t.Fatal("draining a gateway did not change the roster generation")
	}
	if err := store.ObserveCacheInspectionRoster(ctx); err != nil {
		t.Fatal(err)
	}
	read(false, false)
	settle()
	read(true, false)
}
