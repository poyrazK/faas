// adr: 20270101090000 §3 — vmmd counts a session's upload when asked, says it
// does, reports the count when it changed and once more on close, and never
// unasked.
package vmmdgrpc_test

import (
	"context"
	"sync"
	"testing"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/netns"
)

type sandboxUploadVMM struct {
	*sandboxRunVMM
	mu   sync.Mutex
	sent int64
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
		if booted.GetUploadLimit() != asked {
			t.Fatalf("asked %v, booted says %v", asked, booted.GetUploadLimit())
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
