// adr: 20261209094558 §2.4 — vmmd's own calls into a session guest resume a
// quiet-paused one first (ADR-1151). Production lost writes before this: the
// sync before a named volume version dialed a paused guest and timed out.
package vmmdgrpc

import (
	"context"
	"errors"
	"testing"
)

// pausedGuestVMM's guest is quiet-paused: it answers only once resumed.
type pausedGuestVMM struct {
	quietStubVMM
	syncErr error
	synced  int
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

func TestCheckpointEnvCheckResumesAQuietPausedGuest(t *testing.T) {
	s := New(&pausedGuestVMM{}, nil, "1.17.0", nil)
	if reason := s.noSessionEnvRefusal(t.Context(), "vm-a", "sandbox-a"); reason != "" {
		t.Fatalf("an idle session's checkpoint was refused: %q", reason)
	}
}
