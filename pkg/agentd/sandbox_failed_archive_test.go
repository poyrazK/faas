// adr: 20261117190000 amendment 4 — an archive vmmd gives up on is deleted by
// agentd before its reservation goes, because a node that defers its deletes
// cannot delete it; one that cannot be deleted keeps its reservation.
package agentd_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/crashcrypt"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// failedArchive plays one persist of kind that wrote its archive, then failed.
func (f *fakeSandboxSchedd) failedArchive(stream scheddpb.Schedd_RunSandboxServer, kind string) error {
	if err := stream.Send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_PersistRequested{
		PersistRequested: &scheddpb.SandboxRunPersistRequested{RequestId: "f1", Kind: kind,
			Segment: &scheddpb.SandboxRecordingSegment{N: 1, EndMs: 10_000, Frames: 1, Bytes: 64}}}}); err != nil {
		return err
	}
	frame, err := stream.Recv()
	if err != nil {
		return err
	}
	g := frame.GetPersistGrant()
	key := g.GetStorageKey()
	if kind != "" {
		key += crashcrypt.Suffix
	}
	if err := f.artifacts.Put(stream.Context(), key, strings.NewReader("archive")); err != nil {
		return err
	}
	if err := stream.Send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_PersistDone{PersistDone: &scheddpb.SandboxRunPersistDone{
		RequestId: "f1", SnapshotId: g.GetSnapshotId(), Failed: true}}}); err != nil {
		return err
	}
	if frame, err = stream.Recv(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.persists = append(f.persists, persistAnswer{grant: g, recorded: frame.GetPersistRecorded()})
	return nil
}

// keepingStore refuses every delete.
type keepingStore struct{ storage.StorageBackend }

func (keepingStore) Delete(context.Context, string) error { return errors.New("store down") }

func TestFailedArchivesAreDeletedByAgentd(t *testing.T) {
	for kind, table := range map[string]string{"": "sandbox_workspace_snapshots", "browser_profile": "sandbox_browser_profile_saves",
		"browser_recording": "sandbox_browser_recording_segments"} {
		for name, down := range map[string]bool{"deleted": false, "store down": true} {
			t.Run(table+"/"+name, func(t *testing.T) {
				pool, store := openStore(t)
				ctx := context.Background()
				sb, err := store.CreateSandbox(ctx, agentstore.SandboxAdmission{AccountID: account, Kind: "ephemeral", Preset: "codex",
					RAMMB: 1024, NetworkMode: "web", IdleTimeoutSec: 600, ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100, Browser: true,
					Record: true, BrowserProfile: &agentstore.BrowserProfileClaim{Name: "shop", Mode: agentstore.BrowserProfileReadWrite, Max: 5}})
				if err != nil {
					t.Fatal(err)
				}
				artifacts := &memStore{blob: map[string][]byte{}}
				var backend storage.StorageBackend = artifacts
				if down {
					backend = keepingStore{artifacts}
				}
				fake := &fakeSandboxSchedd{scripts: map[string]string{sb.ID: "failed-" + kind}, artifacts: artifacts}
				done := holdSandbox(t, newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: backend}))
				waitFor(t, "the failed persist", func() bool {
					fake.mu.Lock()
					defer fake.mu.Unlock()
					return len(fake.persists) == 1
				})
				var rows int
				if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&rows); err != nil {
					t.Fatal(err)
				}
				artifacts.mu.Lock()
				blobs := len(artifacts.blob)
				artifacts.mu.Unlock()
				want := 0
				if down {
					want = 1
				}
				if rows != want || blobs != want || fake.persists[0].recorded.GetRecorded() {
					t.Errorf("%d reservations and %d objects left, want %d of each; %v", rows, blobs, want, fake.persists[0].recorded)
				}
				if _, err := store.CloseSandbox(ctx, account, sb.ID); err != nil {
					t.Fatal(err)
				}
				<-done
			})
		}
	}
}
