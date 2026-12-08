package agents_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxSourceSnapshotsReuseOnlyAccountOwnedLiveContent(t *testing.T) {
	pool := open(t)
	ctx := t.Context()
	raw, err := migrations.FS.ReadFile("20261207171212300_sandbox_workspace_source_index.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := pgtest.ExecMigration(ctx, t, pool, string(raw), true); err != nil {
		t.Fatal(err)
	}
	store := agents.New(pool)
	now := time.Now()
	const size = 256
	digest := strings.Repeat("a", 64)
	reserve := func(owner string, ttl time.Duration) (agents.SandboxSnapshot, bool, error) {
		return store.ReserveSandboxSourceSnapshot(ctx, agents.SnapshotReservation{SnapshotID: uuid.NewString(),
			AccountID: owner, MaxBytes: size, QuotaBytes: 2 * size, ExpiresAt: now.Add(ttl)}, digest)
	}
	assertMissing := func(owner string, bytes int64) {
		t.Helper()
		if got, err := store.FindReadySandboxSourceSnapshot(ctx, owner, digest, bytes); !errors.Is(err, agents.ErrNotFound) {
			t.Fatalf("lookup should have missed: %+v, %v", got, err)
		}
	}
	first, reused, err := reserve(account, time.Hour)
	if err != nil || reused || first.State != agents.SandboxSnapshotPending || first.SandboxID != uuid.Nil.String() || first.ReservedBytes != size {
		t.Fatalf("first reservation %+v, reused %v, %v", first, reused, err)
	}
	assertMissing(account, size)
	pending, reused, err := reserve(account, time.Hour)
	if err != nil || !reused || pending.ID != first.ID || pending.State != agents.SandboxSnapshotPending {
		t.Fatalf("pending reservation %+v, reused %v, %v", pending, reused, err)
	}
	const unpacked = 2048
	if err := store.CompleteSandboxSourceSnapshot(ctx, first.ID, first.StorageKey, size, digest, unpacked); err != nil {
		t.Fatal(err)
	}
	if marked, err := store.RequestPendingSandboxSourceDelete(ctx, first.ID); err != nil || marked {
		t.Fatalf("cleanup claimed a ready source: %v, %v", marked, err)
	}
	ready, reused, err := reserve(account, time.Hour)
	if err != nil || !reused || ready.ID != first.ID || ready.SHA256 != digest || ready.Bytes != size {
		t.Fatalf("ready snapshot %+v, reused %v, %v", ready, reused, err)
	}
	if match, err := store.FindReadySandboxSourceSnapshot(ctx, account, digest, size); err != nil || match.ID != first.ID ||
		match.UnpackedBytes == nil || *match.UnpackedBytes != unpacked {
		t.Fatalf("lookup of ready snapshot = %+v, %v", match, err)
	}
	assertMissing(other, size)
	assertMissing(account, size+1)
	foreign, reused, err := reserve(other, time.Hour)
	if err != nil || reused || foreign.ID == first.ID {
		t.Fatalf("foreign allocation %+v, reused %v, %v", foreign, reused, err)
	}

	if _, err := pool.Exec(ctx, `UPDATE sandbox_workspace_snapshots SET created_at=now()-interval '1 hour' WHERE id=$1`, foreign.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteSandboxSnapshot(ctx, foreign.ID, size, digest); !errors.Is(err, agents.ErrSnapshotUnavailable) {
		t.Fatalf("stale source completion: %v", err)
	}
	if marked, err := store.RequestPendingSandboxSourceDelete(ctx, foreign.ID); err != nil || !marked {
		t.Fatalf("pending source cleanup claim: %v, %v", marked, err)
	}
	if err := store.RequestSandboxSnapshotDelete(ctx, account, first.ID); err != nil {
		t.Fatal(err)
	}
	assertMissing(account, size)
	replacement, reused, err := reserve(account, time.Hour)
	if err != nil || reused || replacement.ID == first.ID {
		t.Fatalf("replacement %+v, reused %v, %v", replacement, reused, err)
	}
	_, _, err = store.ReserveSandboxSourceSnapshot(ctx, agents.SnapshotReservation{SnapshotID: uuid.NewString(),
		AccountID: account, MaxBytes: size, QuotaBytes: 2 * size, ExpiresAt: now.Add(time.Hour)}, strings.Repeat("b", 64))
	var limit *agents.LimitError
	if !errors.As(err, &limit) || limit.Limit != "SandboxSnapshotBytesPerAccount" {
		t.Fatalf("quota refusal %v", err)
	}
	preflight := agents.SnapshotReservation{AccountID: account, MaxBytes: size, QuotaBytes: 2 * size}
	if _, err := store.CheckSandboxSourceSnapshot(ctx, preflight, strings.Repeat("b", 64)); !errors.As(err, &limit) {
		t.Fatalf("preflight quota refusal %v", err)
	}
	if reusable, err := store.CheckSandboxSourceSnapshot(ctx, preflight, digest); err != nil || reusable.ID != replacement.ID {
		t.Fatalf("preflight reuse at quota %+v, %v", reusable, err)
	}
	if err := store.CompleteSandboxSnapshot(ctx, replacement.ID, size, digest); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_workspace_snapshots SET expires_at=now()-interval '1 second' WHERE id=$1`, replacement.ID); err != nil {
		t.Fatal(err)
	}
	assertMissing(account, size)
}
