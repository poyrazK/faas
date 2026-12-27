package vmmdgrpc

// adr: 20261227155200 §3 — a close that names a capture ends the stream with
// paused after its last records. A guest that cannot sync, a capture that
// fails and one that takes the VM with it answer pause_refused, and the
// session still closes.

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/grpc"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
)

// exitVMM captures as fail says; keep leaves the VM running after a failure.
type exitVMM struct {
	pausedGuestVMM
	fail error
	keep bool
	took []fcvm.SandboxPause
}

func (v *exitVMM) PauseSandbox(_ context.Context, p fcvm.SandboxPause) (fcvm.SandboxPaused, bool, error) {
	v.took = append(v.took, p)
	if v.fail != nil {
		return fcvm.SandboxPaused{}, v.keep, v.fail
	}
	return fcvm.SandboxPaused{Snapshot: &fcvm.Snapshot{StorageKey: p.CaptureID}, DiskOnly: p.DiskOnly}, false, nil
}

// sentEvents records what a closing session's stream was sent.
type sentEvents struct {
	grpc.ServerStream
	events []*vmmdpb.RunSandboxEvent
}

func (s *sentEvents) Send(ev *vmmdpb.RunSandboxEvent) error {
	s.events = append(s.events, ev)
	return nil
}

func (s *sentEvents) Recv() (*vmmdpb.RunSandboxRequest, error) {
	return nil, errors.New("closing sessions read nothing")
}

func TestCloseWithCapture(t *testing.T) {
	const capture = "0b6f5c6e-3b0a-4f43-9a55-2f6c1b9d7e10"
	boom := errors.New("boom")
	for _, tc := range []struct {
		name    string
		vmm     *exitVMM
		reason  string // of pause_refused; "" for a capture
		pauses  int
		vmRuns  bool
		capture string
	}{
		{name: "captured", vmm: &exitVMM{}, pauses: 1, capture: capture},
		{name: "the guest cannot sync", vmm: &exitVMM{pausedGuestVMM: pausedGuestVMM{syncErr: boom}}, reason: api.SandboxExitSnapshotGuestNotSynced,
			vmRuns: true, capture: capture},
		{name: "the capture failed", vmm: &exitVMM{fail: boom, keep: true}, reason: "failed", pauses: 1, vmRuns: true, capture: capture},
		{name: "the capture lost the VM", vmm: &exitVMM{fail: boom}, reason: api.SandboxExitSnapshotCaptureFailed, pauses: 1, capture: capture},
		{name: "a capture ID that is not a UUID", vmm: &exitVMM{}, reason: "invalid", vmRuns: true, capture: "../x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := New(tc.vmm, nil, "1.17.0", nil)
			stream := &sentEvents{}
			finished := -1
			var ran bool
			act := &sandboxActivity{}
			if err := s.closeWithCapture(t.Context(), stream, "vm-a", act, tc.capture, func(vmRuns bool) error {
				finished, ran = len(stream.events), vmRuns
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if len(stream.events) != 1 || len(tc.vmm.took) != tc.pauses || ran != tc.vmRuns {
				t.Fatalf("events %v, %d captures, finished with the VM running %v", stream.events, len(tc.vmm.took), ran)
			}
			ev := stream.events[0]
			if tc.reason != "" {
				// The refusal goes before the last records.
				if ev.GetPauseRefused().GetReason() != tc.reason || finished != 1 {
					t.Fatalf("event %v after %d, want refused %q", ev, finished, tc.reason)
				}
				return
			}
			// paused ends the stream, after the last records.
			if !ev.GetPaused().GetDiskOnly() || finished != 0 || !act.gone.Load() || !tc.vmm.took[0].DiskOnly {
				t.Fatalf("event %v after %d records, VM gone %v", ev, finished, act.gone.Load())
			}
		})
	}
}
