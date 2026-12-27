// adr: 20261227155200 — exit snapshots: a session created with
// snapshot_on_exit has its disk captured by its close and kept as a
// checkpoint that expires. An end Gregale forces keeps nothing, and a capture
// that is refused, holds memory or finds the plan's cap full still ends the
// session on time, with the reason on it.
package agentd_test

import (
	"context"
	"strings"
	"testing"
	"time"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// exitFrame is what the fake vmmd answers a close that names an exit
// capture, nil for one that names none and for a vmmd from before them.
func (f *fakeSandboxSchedd) exitFrame(script string, start *scheddpb.SandboxRunStart, id string) *scheddpb.SandboxRunEvent {
	f.mu.Lock()
	f.exits = append(f.exits, id)
	f.mu.Unlock()
	if id == "" || script == "exit-old-vmmd" {
		return nil
	}
	if reason, ok := strings.CutPrefix(script, "exit-refused:"); ok {
		return &scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_PauseRefused{PauseRefused: &scheddpb.SandboxRunPauseRefused{Reason: reason}}}
	}
	p := &scheddpb.SandboxRunPaused{StorageKey: exitMemKey(start.GetAccountId(), id), FcVersion: "1.10.0", PauseMs: 200, DiskOnly: true}
	p.VmstateStorageKey = state.SnapshotVMStateKey(state.Snapshot{StorageKey: p.GetStorageKey()})
	if script == "exit-keeps-memory" {
		p.DiskOnly, p.MemBytes, p.VmstateBytes = false, 2<<30, 40_000
	}
	return &scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_Paused{Paused: p}}
}

func exitMemKey(accountID, captureID string) string {
	return "snap/sandbox-session-" + accountID + "/captures/" + captureID + "/v2/mem"
}

func (f *fakeSandboxSchedd) exitCaptures() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.exits...)
}

func queueExitSnapshot(t *testing.T, s *agentstore.Store, idleTimeoutSec int, lifetime time.Duration) string {
	t.Helper()
	sb, err := s.CreateSandbox(context.Background(), agentstore.SandboxAdmission{AccountID: account, Kind: "ephemeral", Preset: "codex",
		RAMMB: 1024, NetworkMode: "registries", IdleTimeoutSec: idleTimeoutSec, ExpiresAt: time.Now().Add(lifetime), QueuedMax: 100,
		ExitSnapshot: true, Labels: map[string]string{"team": "evals"}})
	if err != nil {
		t.Fatal(err)
	}
	if !sb.ExitSnapshot {
		t.Fatalf("created session = %+v, want exit_snapshot", sb)
	}
	return sb.ID
}

func TestExitSnapshotIsKeptAsACheckpoint(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	id := queueExitSnapshot(t, store, 600, time.Hour)
	fake := &fakeSandboxSchedd{}
	blobs := &memStore{blob: map[string][]byte{}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: blobs})
	done := holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, id).State == agentstore.SandboxReady })
	if _, err := store.CloseSandbox(ctx, account, id); err != nil {
		t.Fatal(err)
	}
	<-done
	sb := sandboxState(t, store, id)
	if sb.State != agentstore.SandboxClosed || sb.OutcomeCode != "closed" || sb.ExitCheckpointID == "" || sb.ExitSnapshotError != "" {
		t.Fatalf("closed session = %+v", sb)
	}
	k := checkpoint(t, store, agentstore.SandboxExitCheckpointName(id))
	captureID := fake.exitCaptures()[0]
	keep := time.Until(*k.ExpiresAt)
	want := time.Duration(api.SandboxSnapshotRetentionDays[api.PlanPro.PlanIndex()]) * 24 * time.Hour
	if k.ID != sb.ExitCheckpointID || k.CaptureID != captureID || k.State != agentstore.SandboxCheckpointSaving || !k.DiskOnly ||
		k.StoredBytes != 0 || k.Labels["team"] != "evals" || k.RAMMB != 1024 || k.Preset != "codex" || keep > want || keep < want-time.Hour {
		t.Fatalf("exit checkpoint = %+v, kept %s", k, keep)
	}

	// The source is gone and the upload still runs: the checkpoint waits for
	// it, then is ready once the drive alone is stored.
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if got := checkpoint(t, store, k.ID); got.State != agentstore.SandboxCheckpointSaving {
		t.Fatalf("checkpoint before its upload = %+v", got)
	}
	mem := exitMemKey(account, captureID)
	drive := state.SnapshotDriveKey(state.Snapshot{StorageKey: mem})
	if err := blobs.Put(ctx, drive, strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the checkpoint ready", func() bool {
		if err := sbx.SweepOnce(ctx); err != nil {
			t.Fatal(err)
		}
		got, err := store.SandboxCheckpoint(ctx, account, k.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.State == agentstore.SandboxCheckpointReady
	})

	// A session from it boots the disk cold.
	sessions, err := startCheckpoint(ctx, store, k.Name, 1)
	if err != nil {
		t.Fatal(err)
	}
	next := sessions[0].ID
	done = holdSandbox(t, sbx)
	waitFor(t, "a session from the exit snapshot", func() bool { return sandboxState(t, store, next).State == agentstore.SandboxReady })
	if r := lastStart(t, fake, next).GetResume(); !r.GetDiskOnly() || r.GetStorageKey() != mem || r.GetMemBytes() != 0 {
		t.Fatalf("start from the exit snapshot = %v", r)
	}
	if _, err := store.CloseSandbox(ctx, account, next); err != nil {
		t.Fatal(err)
	}
	<-done
	// That session did not ask, so its close captures nothing.
	if exits := fake.exitCaptures(); len(exits) != 2 || exits[1] != "" {
		t.Fatalf("closes named %q", exits)
	}

	// Past its expiry it is deleted with its objects; the session still says
	// what it saved.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_checkpoints SET expires_at=now()-interval '1 second' WHERE id=$1`, k.ID); err != nil {
		t.Fatal(err)
	}
	// A capture younger than a minute is left alone.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_session_captures SET created_at=now()-interval '2 minutes' WHERE id=$1`, captureID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the expired snapshot's objects deleted", func() bool {
		if err := sbx.SweepOnce(ctx); err != nil {
			t.Fatal(err)
		}
		return !blobs.has(drive)
	})
	if ks, err := store.SandboxCheckpoints(ctx, account); err != nil || len(ks) != 0 {
		t.Fatalf("checkpoints after the expiry = %+v, %v", ks, err)
	}
	if got := sandboxState(t, store, id); got.ExitCheckpointID != k.ID {
		t.Fatalf("session after the expiry = %+v", got)
	}
}

func TestExitSnapshotByHowTheSessionEnds(t *testing.T) {
	for _, tc := range []struct {
		name     string
		idle     int
		lifetime time.Duration
		script   string
		cap      bool
		end      func(t *testing.T, s *agentstore.Store, id string)
		outcome  string
		asked    bool
		saved    bool
		code     string
	}{
		{name: "idle", idle: 1, lifetime: time.Hour, outcome: "idle", asked: true, saved: true},
		{name: "lifetime", idle: 600, lifetime: 2 * time.Second, outcome: "lifetime", asked: true, saved: true},
		{name: "the account blocked", idle: 600, lifetime: time.Hour, outcome: agentstore.SandboxOutcomeAccountSuspended,
			code: api.SandboxExitSnapshotEndedByPlatform, end: stopAccount(agentstore.SandboxOutcomeAccountSuspended)},
		{name: "the spend cap", idle: 600, lifetime: time.Hour, outcome: agentstore.SandboxOutcomeSpendCapReached, asked: true, saved: true,
			end: stopAccount(agentstore.SandboxOutcomeSpendCapReached)},
		{name: "a guest that cannot sync", idle: 600, lifetime: time.Hour, script: "exit-refused:guest_not_synced", outcome: "closed",
			asked: true, code: api.SandboxExitSnapshotGuestNotSynced, end: closeSession},
		{name: "a failed capture", idle: 600, lifetime: time.Hour, script: "exit-refused:failed", outcome: "closed",
			asked: true, code: api.SandboxExitSnapshotCaptureFailed, end: closeSession},
		{name: "a capture with memory", idle: 600, lifetime: time.Hour, script: "exit-keeps-memory", outcome: "closed",
			asked: true, code: api.SandboxExitSnapshotUnsupportedNode, end: closeSession},
		{name: "a node from before exit snapshots", idle: 600, lifetime: time.Hour, script: "exit-old-vmmd", outcome: "closed",
			asked: true, code: api.SandboxExitSnapshotNotCaptured, end: closeSession},
		{name: "the plan's checkpoints full", idle: 600, lifetime: time.Hour, cap: true, outcome: "closed",
			asked: true, code: api.SandboxExitSnapshotCheckpointLimit, end: closeSession},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, store := openStore(t)
			ctx := context.Background()
			id := queueExitSnapshot(t, store, tc.idle, tc.lifetime)
			if tc.cap {
				if _, err := pool.Exec(ctx, `INSERT INTO sandbox_checkpoints (account_id,name,source_session_id,labels,kind,preset,ram_mb,network_mode)
					SELECT account_id,'kept-'||n,id,'{}',kind,preset,ram_mb,network_mode FROM sandbox_sessions, generate_series(1,$2::int) n WHERE id=$1`,
					id, api.SandboxCheckpointsMax[api.PlanPro.PlanIndex()]); err != nil {
					t.Fatal(err)
				}
			}
			fake := &fakeSandboxSchedd{scripts: map[string]string{id: tc.script}}
			sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{})
			done := holdSandbox(t, sbx)
			waitFor(t, "ready", func() bool {
				st := sandboxState(t, store, id).State
				return st == agentstore.SandboxReady || agentstore.SandboxTerminal(st)
			})
			if tc.end != nil {
				tc.end(t, store, id)
			}
			<-done
			sb := sandboxState(t, store, id)
			if !agentstore.SandboxTerminal(sb.State) || sb.OutcomeCode != tc.outcome {
				t.Fatalf("ended %s %q, want %q", sb.State, sb.OutcomeCode, tc.outcome)
			}
			if exits := fake.exitCaptures(); tc.asked != (len(exits) == 1 && exits[0] != "") {
				t.Fatalf("closes named %q, want a capture: %v", exits, tc.asked)
			}
			if (sb.ExitCheckpointID != "") != tc.saved || sb.ExitSnapshotError != tc.code {
				t.Fatalf("exit snapshot = %q error %q, want saved %v error %q", sb.ExitCheckpointID, sb.ExitSnapshotError, tc.saved, tc.code)
			}
			if tc.saved || !tc.asked || tc.script == "exit-old-vmmd" {
				return
			}
			// Nothing the capture left behind keeps its objects.
			var live int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM sandbox_session_captures WHERE session_id=$1 AND state='live'`, id).Scan(&live); err != nil || live != 0 {
				t.Fatalf("%d captures left live: %v", live, err)
			}
		})
	}
}

func closeSession(t *testing.T, s *agentstore.Store, id string) {
	t.Helper()
	if _, err := s.CloseSandbox(context.Background(), account, id); err != nil {
		t.Fatal(err)
	}
}

func stopAccount(code string) func(*testing.T, *agentstore.Store, string) {
	return func(t *testing.T, s *agentstore.Store, _ string) {
		t.Helper()
		if _, err := s.StopAccountSandboxes(context.Background(), account, code, "stopped"); err != nil {
			t.Fatal(err)
		}
	}
}

// has reports whether the store holds key.
func (m *memStore) has(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.blob[key]
	return ok
}
