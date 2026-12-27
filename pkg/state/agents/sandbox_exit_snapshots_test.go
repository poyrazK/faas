package agents_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

// heldExitSession is a running session created with snapshot_on_exit, held
// under the lease "test".
func heldExitSession(t *testing.T, pool *pgxpool.Pool, s *agents.Store, asked bool) string {
	t.Helper()
	sb := admitSandbox(t, s, agents.SandboxAdmission{ExitSnapshot: asked})
	if _, err := pool.Exec(t.Context(), `UPDATE sandbox_sessions SET state='starting', lease_token='test',
		lease_expires_at=now()+interval '1 minute' WHERE id=$1`, sb.ID); err != nil {
		t.Fatal(err)
	}
	return sb.ID
}

func exitSnapshotOf(sessionID, lease string) agents.SandboxExitSnapshot {
	id := uuid.NewString()
	dir := "snap/sandbox-session-" + account + "/captures/" + id + "/v2/"
	return agents.SandboxExitSnapshot{AccountID: account, SessionID: sessionID, LeaseToken: lease, Max: 2, Retention: time.Hour,
		Capture: agents.SandboxCapture{ID: id, SessionID: sessionID, AccountID: account, NodeID: "node", StorageKey: dir + "mem",
			VMStateStorageKey: dir + "vmstate", FCVersion: "1.10.0", DiskOnly: true}}
}

// adr: 20261227155200 §4 — an exit snapshot is recorded whole or not at all:
// only under the session's lease, only for a session that asked, within the
// plan's cap and once.
func TestRecordSandboxExitSnapshot(t *testing.T) {
	pool := open(t)
	ctx := t.Context()
	s := agents.New(pool)
	captures := func() (n int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM sandbox_session_captures`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	id := heldExitSession(t, pool, s, true)
	if _, err := s.RecordSandboxExitSnapshot(ctx, exitSnapshotOf(id, "another")); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("under another lease: %v", err)
	}
	plain := heldExitSession(t, pool, s, false)
	if _, err := s.RecordSandboxExitSnapshot(ctx, exitSnapshotOf(plain, "test")); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("for a session that did not ask: %v", err)
	}
	if n := captures(); n != 0 {
		t.Fatalf("refused records left %d captures", n)
	}

	kept, err := s.RecordSandboxExitSnapshot(ctx, exitSnapshotOf(id, "test"))
	if err != nil {
		t.Fatal(err)
	}
	k, err := s.SandboxCheckpoint(ctx, account, agents.SandboxExitCheckpointName(id))
	if err != nil || k.ID != kept || !k.DiskOnly || k.ExpiresAt == nil || k.SourceID != id || k.State != agents.SandboxCheckpointSaving {
		t.Fatalf("checkpoint = %+v, %v", k, err)
	}
	// The first answer stays: neither a second record nor a failure replaces
	// it.
	if _, err := s.RecordSandboxExitSnapshot(ctx, exitSnapshotOf(id, "test")); err == nil {
		t.Fatal("recorded twice")
	}
	if err := s.FailSandboxExitSnapshot(ctx, id, "test", "capture_failed"); err != nil {
		t.Fatal(err)
	}
	if sb, err := s.Sandbox(ctx, account, id); err != nil || sb.ExitCheckpointID != kept || sb.ExitSnapshotError != "" {
		t.Fatalf("session = %+v, %v", sb, err)
	}

	// A checkpoint of the customer's already has the name.
	taken := heldExitSession(t, pool, s, true)
	if _, err := pool.Exec(ctx, `UPDATE sandbox_checkpoints SET name=$2 WHERE id=$1`, kept, agents.SandboxExitCheckpointName(taken)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordSandboxExitSnapshot(ctx, exitSnapshotOf(taken, "test")); !errors.Is(err, agents.ErrCheckpointExists) {
		t.Fatalf("under a taken name: %v", err)
	}
	full := exitSnapshotOf(taken, "test")
	full.Max = 1
	var limit *agents.LimitError
	if _, err := s.RecordSandboxExitSnapshot(ctx, full); !errors.As(err, &limit) || limit.Limit != "SandboxCheckpointsMax" || limit.Observed != 2 {
		t.Fatalf("at the cap: %v", err)
	}
	if n := captures(); n != 1 {
		t.Fatalf("%d captures, want the first alone", n)
	}
	if err := s.FailSandboxExitSnapshot(ctx, taken, "test", "checkpoint_limit"); err != nil {
		t.Fatal(err)
	}
	if sb, err := s.Sandbox(ctx, account, taken); err != nil || sb.ExitSnapshotError != "checkpoint_limit" {
		t.Fatalf("failed session = %+v, %v", sb, err)
	}
}
