package vmmdgrpc

// adr: 20261231023000

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/volbackup"
	"github.com/onebox-faas/faas/pkg/wire"
)

const (
	idleAccount = "11111111-1111-4111-8111-111111111111"
	idleVolume  = "22222222-2222-4222-8222-222222222222"
	backupOld   = "33333333-3333-4333-8333-333333333333"
	backupNew   = "44444444-4444-4444-8444-444444444444"
)

func idleServer(t *testing.T) (*Server, storage.StorageBackend, string) {
	t.Helper()
	store, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	volumes := fcvm.NewSandboxVolumes(t.TempDir())
	s := New(nil, wire.NewOpsMetrics("vmmd_sandbox_volume_idle_test"), "1.0.0", nil).WithSandboxVolumes(volumes).WithSandboxWorkspaces(store)
	path, err := volumes.Path(idleAccount, idleVolume)
	if err != nil {
		t.Fatal(err)
	}
	return s, store, path
}

// A session continues from the backup its evicted copy was, when that is
// newer than the one its owner recorded.
func TestEvictedVolumeComesBackAsItWas(t *testing.T) {
	ctx := context.Background()
	at := time.Now().Add(-time.Hour).UTC()
	for name, tc := range map[string]struct {
		evicted, wanted string
		deleted         bool // the evicted copy's backup is gone from the store
		want            string
	}{
		"newer than the recorded one":     {evicted: backupNew, wanted: backupOld, want: "new"},
		"none was ever recorded":          {evicted: backupNew, wanted: "", want: "new"},
		"older than the recorded one":     {evicted: backupOld, wanted: backupNew},
		"the recorded one":                {evicted: backupNew, wanted: backupNew},
		"never evicted":                   {wanted: backupNew},
		"newer, but deleted in the store": {evicted: backupNew, wanted: backupOld, deleted: true},
	} {
		t.Run(name, func(t *testing.T) {
			s, store, path := idleServer(t)
			taken := map[string]time.Time{backupOld: at, backupNew: at.Add(time.Minute)}
			for id, data := range map[string]string{backupOld: "old", backupNew: "new"} {
				src := filepath.Join(t.TempDir(), "v")
				if err := os.WriteFile(src, []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
				if _, _, err := volbackup.Backup(ctx, store, idleAccount, idleVolume, id, src, nil, nil, taken[id]); err != nil {
					t.Fatal(err)
				}
			}
			if tc.evicted != "" {
				raw, err := json.Marshal(fcvm.EvictedVolume{ID: tc.evicted, CreatedAt: taken[tc.evicted]})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path+".evicted.json", raw, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.deleted {
				if err := store.Delete(ctx, volbackup.ManifestKey(idleAccount, idleVolume, tc.evicted)); err != nil {
					t.Fatal(err)
				}
			}
			restored, err := s.restoreEvicted(ctx, idleAccount, idleVolume, tc.wanted)
			if err != nil || restored != (tc.want != "") {
				t.Fatalf("restored = %v, %v", restored, err)
			}
			got, _ := os.ReadFile(path)
			if string(got) != tc.want {
				t.Fatalf("the volume holds %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSandboxVolumeRoom(t *testing.T) {
	ctx := context.Background()
	s, _, path := idleServer(t)
	budget := api.LargestSandboxVolumeSessionGB()
	if err := s.sandboxVolumes.SetNodeBudgetGB(budget); err != nil {
		t.Fatal(err)
	}
	ask := &vmmdpb.SandboxVolumeRoomRequest{AccountId: idleAccount, SandboxId: idleVolume, VolumeGb: 5,
		NamedVolumes: []*vmmdpb.RunSandboxNamedVolume{{VolumeId: backupOld, Mode: "rw", SizeGb: 5}}}
	if resp, err := s.SandboxVolumeRoom(ctx, ask); err != nil || !resp.GetFits() {
		t.Fatalf("an empty node: %v, %v", resp, err)
	}
	release, err := s.sandboxVolumes.Claim([]fcvm.SandboxVolumeClaim{{AccountID: idleAccount, Key: backupNew, SizeGB: budget - 9}})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if resp, err := s.SandboxVolumeRoom(ctx, ask); err != nil || resp.GetFits() || !resp.GetVolumeStored() {
		t.Fatalf("a node with 9 GB left for 10: %v, %v", resp, err)
	}
	// A copy without a stored backup is the only one: the session stays.
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("files"), 0o600); err != nil {
		t.Fatal(err)
	}
	if resp, err := s.SandboxVolumeRoom(ctx, ask); err != nil || resp.GetFits() || resp.GetVolumeStored() {
		t.Fatalf("a full node with the only copy: %v, %v", resp, err)
	}
	if n := s.sandboxVolumes.RefusedClaims(); n != 0 {
		t.Fatalf("a question counted as %d refusals", n)
	}
	if _, err := s.SandboxVolumeRoom(ctx, &vmmdpb.SandboxVolumeRoomRequest{AccountId: "../x", SandboxId: idleVolume}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a bad account: %v", err)
	}
}
