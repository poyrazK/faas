// adr: 20261201081510 amendment 1 — agentd passes a recording's public key
// to the node, records whether each segment came back encrypted, and sweeps
// both forms.
package agentd_test

import (
	"context"
	"testing"
	"time"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/crashcrypt"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// recordingSegments plays two segments: one the node encrypted, and one
// from a node that cannot.
func (f *fakeSandboxSchedd) recordingSegments(stream scheddpb.Schedd_RunSandboxServer) error {
	for i, id := range []string{"r1", "r2"} {
		n := int32(i + 1) //nolint:gosec // G115: 1 or 2.
		if err := stream.Send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_PersistRequested{
			PersistRequested: &scheddpb.SandboxRunPersistRequested{RequestId: id, Kind: "browser_recording",
				Segment: &scheddpb.SandboxRecordingSegment{N: n, EndMs: 10_000, Frames: 1, Bytes: 64}}}}); err != nil {
			return err
		}
		frame, err := stream.Recv()
		if err != nil {
			return err
		}
		answer := persistAnswer{grant: frame.GetPersistGrant()}
		if g := answer.grant; g != nil && len(g.GetRefusal()) == 0 {
			if err := stream.Send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_PersistDone{PersistDone: &scheddpb.SandboxRunPersistDone{
				RequestId: id, SnapshotId: g.GetSnapshotId(), Bytes: 64, Sha256: sha, Sealed: n == 1}}}); err != nil {
				return err
			}
			if frame, err = stream.Recv(); err != nil {
				return err
			}
			answer.recorded = frame.GetPersistRecorded()
		}
		f.mu.Lock()
		f.persists = append(f.persists, answer)
		f.mu.Unlock()
	}
	return nil
}

func TestRecordingSegmentsCarryTheirKey(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	key := &agentstore.BrowserRecordingKey{Recipient: "age1recipient", Sealed: []byte("sealed")}
	sb, err := store.CreateSandbox(ctx, agentstore.SandboxAdmission{AccountID: account, Kind: "ephemeral", Preset: "codex",
		RAMMB: 1024, NetworkMode: "web", IdleTimeoutSec: 600, ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100, Browser: true,
		Record: true, RecordKey: key})
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeSandboxSchedd{scripts: map[string]string{sb.ID: "recording-segments"}}
	artifacts := &memStore{blob: map[string][]byte{}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: artifacts})
	done := holdSandbox(t, sbx)
	waitFor(t, "two segments", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return len(fake.persists) == 2
	})
	fake.mu.Lock()
	persists := append([]persistAnswer(nil), fake.persists...)
	fake.mu.Unlock()
	for _, a := range persists {
		if a.grant.GetSealRecipient() != key.Recipient || !a.recorded.GetRecorded() {
			t.Fatalf("segment %v %v", a.grant, a.recorded)
		}
	}
	rec, err := store.BrowserRecording(ctx, account, sb.ID)
	if err != nil || rec.Key == nil || rec.Key.Recipient != key.Recipient || string(rec.Key.Sealed) != "sealed" {
		t.Fatalf("recording %+v, %v", rec, err)
	}
	segs, err := store.BrowserRecordingSegments(ctx, rec.ID)
	if err != nil || len(segs) != 2 || !segs[0].Sealed || segs[1].Sealed {
		t.Fatalf("segments %+v, %v", segs, err)
	}
	if _, err := store.CloseSandbox(ctx, account, sb.ID); err != nil {
		t.Fatal(err)
	}
	<-done
	artifacts.blob[segs[0].StorageKey+crashcrypt.Suffix], artifacts.blob[segs[1].StorageKey] = []byte("x"), []byte("y")
	if err := store.DeleteBrowserRecording(ctx, account, sb.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='closed', closed_at=coalesce(closed_at, now()) WHERE id=$1`, sb.ID); err != nil {
		t.Fatal(err)
	}
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(artifacts.blob) != 0 {
		t.Fatalf("the sweep left %d objects", len(artifacts.blob))
	}
}
