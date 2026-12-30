package scheddgrpc_test

import (
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/sched"
)

func TestCopySandboxCaptureIsRelayed(t *testing.T) {
	const mem = "snap/sandbox-session-acct/captures/c1/v2/mem"
	runner := &fakeSandboxRunner{}
	cli := sandboxScheddClient(t, runner)
	resp, err := cli.CopySandboxCapture(t.Context(), &scheddpb.CopySandboxCaptureRequest{AccountId: "acct", StorageKey: mem, NodeId: "n1", RamMb: 9, Vcpu: 2, Base: "ubuntu"})
	if err != nil || resp.GetCopied() != 1 || resp.GetHeld() != 2 || resp.GetFailed() != 3 {
		t.Fatalf("answer = %v, %v", resp, err)
	}
	if want := (sched.SandboxCaptureCopy{AccountID: "acct", StorageKey: mem, NodeID: "n1", RAMMB: 9, VCPU: 2, Base: "ubuntu"}); runner.captureCopy != want {
		t.Fatalf("request = %+v", runner.captureCopy)
	}
	for _, req := range []*scheddpb.CopySandboxCaptureRequest{
		{AccountId: "acct", StorageKey: mem},
		{AccountId: "other", StorageKey: mem, NodeId: "n1"},
		{AccountId: "acct", StorageKey: "base/agent.ext4", NodeId: "n1"},
	} {
		if _, err := cli.CopySandboxCapture(t.Context(), req); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%v = %v", req, err)
		}
	}
}
