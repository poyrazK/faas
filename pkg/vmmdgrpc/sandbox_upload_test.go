// adr: 20270101090000 §3 — vmmd counts a session's upload when asked, says it
// does, reports the count when it changed and once more on close, and never
// unasked. Any web session can be given a limit later, a VM that ran uncounted
// is counted from its reattach, and a pause reports what left until its guest
// stopped.
package vmmdgrpc_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/netns"
)

type sandboxUploadVMM struct {
	*sandboxRunVMM
	mu   sync.Mutex
	sent int64
	// started are the counts StartSandboxUpload began; startErr fails it.
	started  []netns.SandboxUpload
	startErr error
}

func (v *sandboxUploadVMM) StartSandboxUpload(_ context.Context, _ string, u netns.SandboxUpload) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.started = append(v.started, u)
	return v.startErr
}

func (v *sandboxUploadVMM) SandboxUpload(context.Context, string) (netns.SandboxUpload, bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return netns.SandboxUpload{SentBytes: v.sent, LimitBytes: 1000, Reached: v.sent >= 1000}, true, nil
}

func TestRunSandboxReportsUpload(t *testing.T) {
	for _, asked := range []bool{true, false} {
		vmm := &sandboxUploadVMM{sandboxRunVMM: newSandboxRunVMM(), sent: 1000}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		t.Cleanup(cancel)
		stream, err := newSandboxRunClient(t, vmm, true).RunSandbox(ctx)
		if err != nil {
			t.Fatal(err)
		}
		start := sandboxRunStart()
		start.GetStart().NetworkMode = "web"
		start.GetStart().UploadReport, start.GetStart().UploadLimitBytes, start.GetStart().UploadSentBytes = asked, 1000, 10
		if err := stream.Send(start); err != nil {
			t.Fatal(err)
		}
		booted := recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetBooted() != nil }).GetBooted()
		if !booted.GetUploadLimit() {
			t.Fatalf("asked %v, the web session cannot take a limit", asked)
		}
		if err := stream.Send(&vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Close{Close: &vmmdpb.RunSandboxClose{}}}); err != nil {
			t.Fatal(err)
		}
		var reports []*vmmdpb.RunSandboxUpload
		for {
			ev, err := stream.Recv()
			if err != nil {
				break
			}
			if u := ev.GetUpload(); u != nil {
				reports = append(reports, u)
			}
		}
		if !asked {
			if len(reports) != 0 {
				t.Fatalf("unasked reports %v", reports)
			}
			continue
		}
		if len(reports) != 1 || reports[0].GetSentBytes() != 1000 || !reports[0].GetLimitReached() {
			t.Fatalf("reports = %v, want one that did not repeat", reports)
		}
	}
}

func TestSandboxReattachCountsAnUncountedVM(t *testing.T) {
	for name, tc := range map[string]struct {
		limit int64
		err   error
		want  bool
	}{
		"limited": {limit: 1000, want: true}, "not limited": {err: errors.New("nft"), want: true}, "limit not held": {limit: 1000, err: errors.New("nft")},
	} {
		vmm := &sandboxUploadVMM{sandboxRunVMM: newSandboxRunVMM(), startErr: tc.err}
		cli, _ := newReattachServer(t, vmm, time.Minute)
		first := detachableStart()
		first.NetworkMode = "web"
		_, cancel, _, err := openSandbox(t, cli, first)
		if err != nil {
			t.Fatal(err)
		}
		cancel()
		time.Sleep(100 * time.Millisecond)
		again := reattachStart("sbx-1")
		again.NetworkMode, again.UploadReport, again.UploadLimitBytes, again.UploadSentBytes = "web", true, tc.limit, 10
		_, _, ev, err := openSandbox(t, cli, again)
		if err != nil || !ev.GetBooted().GetReattached() || ev.GetBooted().GetUploadLimit() != tc.want {
			t.Fatalf("%s: reattach = %v, %v", name, ev, err)
		}
		vmm.mu.Lock()
		if len(vmm.started) != 1 || vmm.started[0] != (netns.SandboxUpload{SentBytes: 10, LimitBytes: tc.limit}) {
			t.Errorf("%s: started %+v", name, vmm.started)
		}
		vmm.mu.Unlock()
	}
}

// pausedUploadVMM sent 100 bytes before its pause and 900 when it stopped.
type pausedUploadVMM struct{ *pausingVMM }

func (*pausedUploadVMM) SandboxUpload(context.Context, string) (netns.SandboxUpload, bool, error) {
	return netns.SandboxUpload{SentBytes: 100, LimitBytes: 1000}, true, nil
}

func (*pausedUploadVMM) StartSandboxUpload(context.Context, string, netns.SandboxUpload) error {
	return nil
}

func (v *pausedUploadVMM) PauseSandbox(ctx context.Context, p fcvm.SandboxPause) (fcvm.SandboxPaused, bool, error) {
	out, kept, err := v.pausingVMM.PauseSandbox(ctx, p)
	out.Upload = &netns.SandboxUpload{SentBytes: 900, LimitBytes: 1000}
	return out, kept, err
}

func TestRunSandboxPauseReportsTheFinalUpload(t *testing.T) {
	vmm := &pausedUploadVMM{&pausingVMM{sandboxRunVMM: newSandboxRunVMM()}}
	start := sandboxRunStart().GetStart()
	start.NetworkMode, start.UploadReport, start.UploadLimitBytes = "web", true, 1000
	stream, _, _, err := openSandbox(t, newSandboxRunClient(t, vmm, true), start)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(pauseFrame(testCaptureID)); err != nil {
		t.Fatal(err)
	}
	var sent int64
	recvUntil(t, stream, func(ev *vmmdpb.RunSandboxEvent) bool {
		if u := ev.GetUpload(); u != nil {
			sent = u.GetSentBytes()
		}
		return ev.GetPaused() != nil
	})
	if sent != 900 {
		t.Fatalf("the last count before paused is %d, want 900", sent)
	}
}
