// adr: 20261209094558 §2.4 — vmmd's own calls into a session guest resume a
// quiet-paused one first (ADR-1151). Production lost writes before this: the
// sync before a named volume version dialed a paused guest and timed out.
package vmmdgrpc

import (
	"context"
	"errors"
	"testing"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/fcvm"
)

// pausedGuestVMM's guest is quiet-paused: it answers only once resumed.
type pausedGuestVMM struct {
	quietStubVMM
	syncErr error
	synced  int
	// syncedAtPause is synced as the capture began.
	syncedAtPause int
}

func (v *pausedGuestVMM) answer() error {
	if len(v.resumed) == 0 {
		return errors.New("read CONNECT ack: i/o timeout")
	}
	return nil
}

func (v *pausedGuestVMM) SyncSandbox(context.Context, string) error {
	if err := errors.Join(v.answer(), v.syncErr); err != nil {
		return err
	}
	v.synced++
	return nil
}

func (v *pausedGuestVMM) PauseSandbox(_ context.Context, p fcvm.SandboxPause) (fcvm.SandboxPaused, bool, error) {
	v.syncedAtPause = v.synced
	return fcvm.SandboxPaused{Snapshot: &fcvm.Snapshot{StorageKey: p.CaptureID}, DiskOnly: p.DiskOnly}, false, nil
}

func (v *pausedGuestVMM) SandboxSessionEnvCount(context.Context, string, string) (int, error) {
	return 0, v.answer()
}

func TestSyncSandboxGuestResumesAQuietPausedGuest(t *testing.T) {
	for _, tc := range []struct {
		name string
		vmm  *pausedGuestVMM
		want bool
	}{
		{"quiet-paused", &pausedGuestVMM{}, true},
		{"resume fails", &pausedGuestVMM{quietStubVMM: quietStubVMM{resumeErr: errors.New("boom")}}, false},
		{"sync fails", &pausedGuestVMM{syncErr: errors.New("boom")}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := New(tc.vmm, nil, "1.17.0", nil)
			if got := s.syncSandboxGuest(t.Context(), "vm-a", &sandboxActivity{}); got != tc.want {
				t.Fatalf("syncSandboxGuest = %v, want %v", got, tc.want)
			}
			if (tc.vmm.synced == 1) != tc.want {
				t.Fatalf("the guest synced %d times", tc.vmm.synced)
			}
		})
	}
}

// adr: 20261209094558 §1.4 — a resume that cannot restore the capture's
// memory cold boots on its drive, so every pause syncs the guest first.
func TestPauseSyncsTheGuest(t *testing.T) {
	writers := []namedVolumeWriter{{volumeID: "vol-a"}}
	for _, tc := range []struct {
		name    string
		writers []namedVolumeWriter
		syncErr error
		want    int
	}{
		{"writer", writers, nil, 1},
		{"no named volume written", nil, nil, 1},
		{"a failed sync still pauses", writers, errors.New("boom"), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vmm := &pausedGuestVMM{syncErr: tc.syncErr}
			s := New(vmm, nil, "1.17.0", nil)
			paused, refused, err := s.pauseSandbox(t.Context(), "vm-a", &sandboxActivity{namedWriters: tc.writers},
				&vmmdpb.RunSandboxPause{CaptureId: "0b6f5c6e-3b0a-4f43-9a55-2f6c1b9d7e10"}, false)
			if err != nil || refused != nil || paused == nil {
				t.Fatalf("pause = %v, refused %v, err %v", paused, refused, err)
			}
			if vmm.syncedAtPause != tc.want {
				t.Fatalf("the guest synced %d times before the capture, want %d", vmm.syncedAtPause, tc.want)
			}
		})
	}
}

// adr: 20261224185300 — a filesystem pause syncs the guest before it keeps
// the disk alone; a guest that cannot sync is captured with its memory,
// which holds what it had not written.
func TestFilesystemPauseSyncsOrKeepsTheMemory(t *testing.T) {
	for _, tc := range []struct {
		name     string
		syncErr  error
		diskOnly bool
	}{
		{"synced", nil, true},
		{"a failed sync", errors.New("boom"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vmm := &pausedGuestVMM{syncErr: tc.syncErr}
			paused, refused, err := New(vmm, nil, "1.17.0", nil).pauseSandbox(t.Context(), "vm-a", &sandboxActivity{},
				&vmmdpb.RunSandboxPause{CaptureId: "0b6f5c6e-3b0a-4f43-9a55-2f6c1b9d7e10", DiskOnly: true}, false)
			if err != nil || refused != nil || paused.GetPaused().GetDiskOnly() != tc.diskOnly || (vmm.syncedAtPause == 1) != tc.diskOnly {
				t.Fatalf("pause = %v, refused %v, err %v after %d syncs", paused, refused, err, vmm.syncedAtPause)
			}
		})
	}
}

func (v *pausedGuestVMM) ForkSandbox(_ context.Context, f fcvm.SandboxFork) (fcvm.SandboxForked, error) {
	v.syncedAtPause = v.synced
	return fcvm.SandboxForked{SandboxPaused: fcvm.SandboxPaused{Snapshot: &fcvm.Snapshot{StorageKey: f.CaptureID}}}, nil
}

// adr: 20261209094558 §1.4 — a fork or checkpoint start may cold boot on the
// capture's drive alone, so the capture syncs the guest first.
func TestForkSyncsTheGuest(t *testing.T) {
	for _, tc := range []struct {
		name    string
		syncErr error
		want    int
	}{
		{"synced", nil, 1},
		{"a failed sync still captures", errors.New("boom"), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vmm := &pausedGuestVMM{syncErr: tc.syncErr}
			ev := New(vmm, nil, "1.17.0", nil).forkSandbox(t.Context(), "vm-a", &sandboxActivity{},
				&vmmdpb.RunSandboxFork{CaptureId: "0b6f5c6e-3b0a-4f43-9a55-2f6c1b9d7e10"})
			if ev.GetForked() == nil || vmm.syncedAtPause != tc.want {
				t.Fatalf("fork = %v after %d syncs, want %d", ev, vmm.syncedAtPause, tc.want)
			}
		})
	}
}

func TestCheckpointEnvCheckResumesAQuietPausedGuest(t *testing.T) {
	s := New(&pausedGuestVMM{}, nil, "1.17.0", nil)
	if reason := s.noSessionEnvRefusal(t.Context(), "vm-a", "sandbox-a"); reason != "" {
		t.Fatalf("an idle session's checkpoint was refused: %q", reason)
	}
}
