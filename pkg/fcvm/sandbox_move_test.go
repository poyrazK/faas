// adr: 20270101161500 — a move's rounds are files of one session's capture:
// found only by the account, session and capture they belong to, and gone
// with the move or the next vmmd start.

package fcvm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

const (
	moveTestAccount = "6c1f2a10-4b7d-4a55-8f0e-0d5a1b2c3d4e"
	moveTestSandbox = "3f9d7c52-1e2b-4c6a-9d80-7a6b5c4d3e2f"
	moveTestCapture = "0b6f5c6e-3b0a-4f43-9a55-2f6c1b9d7e10"
)

func moveTestKey(account, capture string) string {
	return state.SnapshotCaptureMemKey(storagekey.SandboxSessionSnapshotNamespace(account), "", capture)
}

func TestSandboxMovesKeepRoundsApart(t *testing.T) {
	moves := NewSandboxMoves(t.TempDir(), nil)
	key := moveTestKey(moveTestAccount, moveTestCapture)
	dir, err := moves.Make(moveTestAccount, moveTestSandbox, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, SandboxMoveMem), []byte("memory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if file, err := moves.Object(nil, moveTestAccount, moveTestSandbox, key, SandboxMoveMem); err != nil || file != filepath.Join(dir, SandboxMoveMem) {
		t.Fatalf("object = %q, %v", file, err)
	}
	other := "aaaaaaaa-4b7d-4a55-8f0e-0d5a1b2c3d4e"
	for name, tc := range map[string]struct{ account, sandbox, key, object string }{
		"absent object":             {moveTestAccount, moveTestSandbox, key, SandboxMoveBacking},
		"unknown object":            {moveTestAccount, moveTestSandbox, key, "../mem"},
		"another session":           {moveTestAccount, other, key, SandboxMoveMem},
		"another account":           {other, moveTestSandbox, moveTestKey(other, moveTestCapture), SandboxMoveMem},
		"another account's capture": {other, moveTestSandbox, key, SandboxMoveMem},
		"a path for a session":      {moveTestAccount, "../" + moveTestSandbox, key, SandboxMoveMem},
		"a key that is no capture":  {moveTestAccount, moveTestSandbox, "base/agent.ext4", SandboxMoveMem},
	} {
		if file, err := moves.Object(nil, tc.account, tc.sandbox, tc.key, tc.object); err == nil {
			t.Errorf("%s: found %q", name, file)
		}
	}

	if err := moves.Drop(moveTestAccount, moveTestSandbox, key); err != nil {
		t.Fatal(err)
	}
	if left, err := os.ReadDir(moves.Root); err != nil || len(left) != 0 {
		t.Fatalf("after the last round: %v, %v", left, err)
	}
	if err := moves.Drop(moveTestAccount, moveTestSandbox, key); err != nil {
		t.Fatalf("dropping a round twice: %v", err)
	}
	if _, err := moves.Make(moveTestAccount, moveTestSandbox, key); err != nil {
		t.Fatal(err)
	}
	if err := moves.Clear(); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(moves.Root); len(left) != 0 {
		t.Fatalf("a restarted vmmd kept %v", left)
	}
}

func TestSandboxMovesKeepDiskFree(t *testing.T) {
	moves := NewSandboxMoves(t.TempDir(), nil)
	moves.free = func(string) (int64, error) { return 100, nil }
	if err := moves.Room(60, 40); err != nil {
		t.Fatalf("a round that fits: %v", err)
	}
	if err := moves.Room(61, 40); !errors.Is(err, ErrSandboxMoveDisk) {
		t.Fatalf("a round past the floor = %v", err)
	}
}

// schedd gives a round up when it restarts or the session pauses. The guest
// is stopped for the snapshot then, and must run again.
func TestSandboxMoveRoundOutlivesItsCaller(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	v := &cancelledSnapshotVMM{fakeVMM: &fakeVMM{}, cancelRPC: cancel}
	m := newTestManager(&fakeRunner{}, v)
	req := admissionWake("moving")
	if _, err := m.Wake(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.live[req.Instance].SandboxID, m.live[req.Instance].ExecutionOnly = moveTestSandbox, true
	m.mu.Unlock()
	moves := NewSandboxMoves(t.TempDir(), nil)
	_, err := m.CaptureSandboxMove(ctx, SandboxMoveRound{Instance: req.Instance, SandboxID: moveTestSandbox, AccountID: moveTestAccount,
		CaptureID: moveTestCapture, Moves: moves})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("round given up = %v", err)
	}
	if len(v.resumed) != 1 {
		t.Fatalf("the guest was resumed %d times, want once", len(v.resumed))
	}
	if left, _ := os.ReadDir(moves.Root); len(left) != 0 {
		t.Fatalf("a round nobody waits for left %v", left)
	}
}
