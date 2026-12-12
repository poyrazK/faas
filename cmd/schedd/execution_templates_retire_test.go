package main

// adr: 171 — amendment 2: a release supersedes this node's templates.

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

func templateRecord(t *testing.T, node string, rt api.ExecutionRuntime, memory int, executor string, created time.Time) state.RuntimeSnapshotRecord {
	t.Helper()
	identity := sched.RuntimeSnapshotRequest{
		FCVersion: "1.17.0", Architecture: "amd64", FormatVersion: 2, NodeID: node,
		Shape:        api.ExecutionSnapshotShape{Runtime: rt, MemoryMB: memory, EphemeralDiskMB: 512},
		KernelDigest: strings.Repeat("a", 64), GuestExecutorDigest: strings.Repeat(executor, 64), BaseImageDigest: strings.Repeat("c", 64),
	}.Identity()
	key, err := identity.Key()
	if err != nil {
		t.Fatal(err)
	}
	return state.RuntimeSnapshotRecord{
		FCVersion: "1.17.0", CatalogKey: key, Runtime: rt, Architecture: "amd64", NodeID: node,
		KernelDigest: identity.KernelDigest, GuestExecutorDigest: identity.GuestExecutorDigest, BaseImageDigest: identity.BaseImageDigest,
		MemoryMB: memory, EphemeralDiskMB: 512, FormatVersion: 2, StorageKey: "snap/00000000-0000-0000-0000-000000000000/captures/" + executor + node + "/v2/mem",
		SnapshotDigest: strings.Repeat("d", 64), MemBytes: 1, VMStateBytes: 1, Sanitized: true, PayloadFree: true,
		State: state.RuntimeSnapshotStateReady, CreatedAt: created,
	}
}

func TestRetireSupersededTemplatesOnlyRetiresThisNodesReplacedRows(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	created := time.Now().UTC().Add(-time.Hour)
	const node, other = "node-a", "node-b"
	oldNode24 := templateRecord(t, node, api.ExecutionRuntimeNode24, 512, "1", created)    // replaced by newNode24
	newNode24 := templateRecord(t, node, api.ExecutionRuntimeNode24, 512, "2", created)    // current
	oldPython := templateRecord(t, node, api.ExecutionRuntimePython313, 512, "1", created) // shape still configured, no current yet
	dropped := templateRecord(t, node, api.ExecutionRuntimeNode22, 256, "1", created)      // shape no longer configured
	peer := templateRecord(t, other, api.ExecutionRuntimeNode24, 512, "1", created)        // another node's
	for _, r := range []state.RuntimeSnapshotRecord{oldNode24, newNode24, oldPython, dropped, peer} {
		if _, err := store.PublishRuntimeSnapshot(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	shapes := []api.ExecutionSnapshotShape{
		{Runtime: api.ExecutionRuntimeNode24, MemoryMB: 512, EphemeralDiskMB: 512},
		{Runtime: api.ExecutionRuntimePython313, MemoryMB: 512, EphemeralDiskMB: 512},
	}
	current := map[string]bool{newNode24.CatalogKey: true}
	retired, err := retireSupersededTemplates(ctx, store, node, shapes, current, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(retired)
	want := []string{oldNode24.CatalogKey, dropped.CatalogKey}
	slices.Sort(want)
	if !slices.Equal(retired, want) {
		t.Fatalf("retired %v\nwant %v", retired, want)
	}
	for _, keep := range []string{newNode24.CatalogKey, oldPython.CatalogKey, peer.CatalogKey} {
		row, err := store.LookupRuntimeSnapshot(ctx, keep)
		if err != nil || row.State != state.RuntimeSnapshotStateReady {
			t.Fatalf("%s: %+v %v", keep, row.State, err)
		}
	}
	if again, err := retireSupersededTemplates(ctx, store, node, shapes, current, time.Now().UTC()); err != nil || len(again) != 0 {
		t.Fatalf("second pass retired %v, %v", again, err)
	}
}
