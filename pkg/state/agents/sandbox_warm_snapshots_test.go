package agents_test

import (
	"context"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// adr: 20261128180407 amendment 3 — a slot has one row per node, a new
// capture replaces it, and deleting a node or an account takes its rows.
func TestSandboxWarmSnapshots(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	const node1, node2 = "88888888-8888-4888-8888-888888888881", "88888888-8888-4888-8888-888888888882"
	raw, err := migrations.FS.ReadFile("20261222163109851_sandbox_warm_snapshots.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- +goose Down")
	if _, err := pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS compute_nodes (id uuid PRIMARY KEY);`+up); err != nil {
		t.Fatalf("apply the migration: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO compute_nodes (id) VALUES ($1), ($2)`, node1, node2); err != nil {
		t.Fatal(err)
	}
	preset := agents.SandboxWarmSnapshot{NodeID: node1, CaptureID: "0123456789abcdef0123456789abcdef", BaseKey: "base/agent-base.ext4",
		DriveID: "base/layer.ext4", DriveKey: "base/layer.ext4", VCPU: 2, RAMMB: 1024, CPUMillicores: 2000, Network: "web", Browser: true,
		StorageKey: "snap/sandbox-preset/captures/a/v2/mem", VMStateStorageKey: "snap/sandbox-preset/captures/a/v2/vmstate",
		FCVersion: "1.17.0", MemBytes: 1 << 30}
	template := preset
	template.NodeID, template.AccountID, template.DriveKey, template.Browser = node2, account, "apps/sbt/1.ext4", false
	for _, w := range []agents.SandboxWarmSnapshot{preset, template} {
		if err := s.SaveSandboxWarmSnapshot(ctx, w); err != nil {
			t.Fatal(err)
		}
	}
	template.DriveKey, template.FCVersion = "apps/sbt/2.ext4", "1.18.0"
	if err := s.SaveSandboxWarmSnapshot(ctx, template); err != nil {
		t.Fatal(err)
	}
	got, err := s.SandboxWarmSnapshots(ctx, 10)
	if err != nil || len(got) != 2 || got[0] != template || got[1] != preset {
		t.Fatalf("rows = %+v, %v", got, err)
	}
	if got, err := s.SandboxWarmSnapshots(ctx, 1); err != nil || len(got) != 1 {
		t.Fatalf("limited rows = %+v, %v", got, err)
	}
	for range 2 {
		if err := s.DeleteSandboxWarmSnapshot(ctx, node2, template.CaptureID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `DELETE FROM compute_nodes WHERE id=$1`, node1); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SandboxWarmSnapshots(ctx, 10); err != nil || len(got) != 0 {
		t.Fatalf("rows after the deletes = %+v, %v", got, err)
	}
}
