package agents_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// adr: 20261128180407 amendment 3 — one live capture per slot, another build
// replaces it, only a running capture finishes, and a retired one keeps its
// row until its objects are deleted.
func TestSandboxWarmSnapshots(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	for _, name := range []string{"20261223074456562_sandbox_warm_snapshots.sql", "20261223082304070_sandbox_warm_snapshot_docker.sql"} {
		raw, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		up, _, _ := strings.Cut(string(raw), "-- +goose Down")
		if _, err := pool.Exec(ctx, up); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}
	id := func(c string) string { return strings.Repeat(c, 32) }
	first := agents.SandboxWarmSnapshot{CaptureID: id("a"), SlotID: id("1"), NodeID: "88888888-8888-4888-8888-888888888881", AccountID: account,
		BaseKey: "base/agent-base.ext4", DriveID: "apps/sbt", DriveKey: "apps/sbt/1.ext4", VCPU: 2, RAMMB: 1024, CPUMillicores: 2000,
		Network: "web", Browser: true, Docker: true, CPUPlatform: "cpu-1", StorageKey: "snap/x/captures/a/v2/mem", VMStateStorageKey: "snap/x/captures/a/v2/vmstate"}
	begin := func(w agents.SandboxWarmSnapshot, want bool) {
		t.Helper()
		if got, err := s.BeginSandboxWarmSnapshot(ctx, w); err != nil || got != want {
			t.Fatalf("begin %s = %v, %v; want %v", w.CaptureID[:1], got, err, want)
		}
	}
	finish := func(captureID string, want bool) {
		t.Helper()
		if got, err := s.FinishSandboxWarmSnapshot(ctx, captureID, "1.17.0", 1<<30); err != nil || got != want {
			t.Fatalf("finish %s = %v, %v; want %v", captureID[:1], got, err, want)
		}
	}
	ready := func() []agents.SandboxWarmSnapshot {
		t.Helper()
		rows, err := s.SandboxWarmSnapshots(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	retired := func(grace time.Duration) []string {
		t.Helper()
		rows, err := s.RetiredSandboxWarmSnapshots(ctx, time.Hour, grace, 10)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, r := range rows {
			if r.StorageKey == "" || r.VMStateStorageKey == "" || r.NodeID == "" {
				t.Fatalf("a retired row without its keys: %+v", r)
			}
			ids = append(ids, r.CaptureID)
		}
		return ids
	}

	begin(first, true)
	rival := first
	rival.CaptureID = id("b")
	begin(rival, false)
	if rows := ready(); len(rows) != 0 {
		t.Fatalf("a running capture is listed: %+v", rows)
	}
	finish(first.CaptureID, true)
	begin(rival, false)
	rows := ready()
	if len(rows) != 1 || rows[0].LastUsedAt.IsZero() {
		t.Fatalf("ready = %+v", rows)
	}
	want := first
	want.FCVersion, want.MemBytes, want.LastUsedAt = "1.17.0", 1<<30, rows[0].LastUsedAt
	if rows[0] != want {
		t.Fatalf("ready = %+v, want %+v", rows[0], want)
	}
	if err := s.TouchSandboxWarmSnapshot(ctx, first.CaptureID); err != nil {
		t.Fatal(err)
	}
	if got := ready()[0].LastUsedAt; !got.After(want.LastUsedAt) {
		t.Fatalf("last used %v after a touch, was %v", got, want.LastUsedAt)
	}

	// The next build replaces the first, whose row waits for its objects.
	rebuilt := first
	rebuilt.CaptureID, rebuilt.DriveKey = id("c"), "apps/sbt/2.ext4"
	begin(rebuilt, true)
	if got := retired(time.Hour); len(got) != 0 {
		t.Fatalf("retired within the grace: %v", got)
	}
	if got := retired(0); len(got) != 1 || got[0] != first.CaptureID {
		t.Fatalf("retired = %v", got)
	}

	// A capture retired while it ran cannot become ready, and a live one
	// cannot be forgotten.
	if err := s.DeleteSandboxWarmSnapshot(ctx, rebuilt.CaptureID); err != nil {
		t.Fatal(err)
	}
	finish(rebuilt.CaptureID, true)
	if err := s.RetireSandboxWarmSnapshot(ctx, rebuilt.CaptureID); err != nil {
		t.Fatal(err)
	}
	begin(rival, true)
	if err := s.RetireSandboxWarmSnapshot(ctx, rival.CaptureID); err != nil {
		t.Fatal(err)
	}
	finish(rival.CaptureID, false)
	for _, c := range retired(0) {
		if err := s.DeleteSandboxWarmSnapshot(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	if got := retired(0); len(got) != 0 {
		t.Fatalf("rows left after their objects went: %v", got)
	}

	// A schedd that stopped mid-capture frees the slot once abandoned.
	begin(first, true)
	if _, err := pool.Exec(ctx, `UPDATE sandbox_warm_snapshots SET changed_at=now()-interval '2 hours'`); err != nil {
		t.Fatal(err)
	}
	if got := retired(0); len(got) != 1 {
		t.Fatalf("abandoned = %v", got)
	}
	begin(rival, true)
}
