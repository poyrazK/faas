// adr: 20261128180713 §4 — a session created with allow_payment_frames
// passes --payment-frames to gregale-browser act, on type and select only;
// a session without it never does.

package vmmdgrpc_test

import (
	"slices"
	"testing"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

func TestPaymentFramesActionFlag(t *testing.T) {
	allowed := fcvm.SandboxWakeRequest{Plan: api.PlanPro, Network: api.SandboxNetworkWeb, Browser: true, PaymentFrames: true}
	plain := allowed
	plain.PaymentFrames = false
	action := func(kind string) *vmmdpb.RunSandboxAction {
		return &vmmdpb.RunSandboxAction{ActionId: desktopActionID, Kind: kind, TimeoutMs: 30_000, MaxOutputBytes: 4096, MaxChars: 4000,
			Ref: 3, Text: "4242", Values: []string{"US"}}
	}
	for _, tc := range []struct {
		kind string
		wake fcvm.SandboxWakeRequest
		want bool
	}{
		{"type", allowed, true},
		{"select", allowed, true},
		{"click", allowed, false},
		{"snapshot", allowed, false},
		{"type", plain, false},
		{"select", plain, false},
	} {
		argv, problem := vmmdgrpc.SessionActionCommand(action(tc.kind), tc.wake)
		if problem != "" {
			t.Fatalf("%s: %s", tc.kind, problem)
		}
		if got := slices.Contains(argv, "--payment-frames"); got != tc.want {
			t.Errorf("%s (allowed %v) argv %q: --payment-frames %v, want %v", tc.kind, tc.wake.PaymentFrames, argv, got, tc.want)
		}
		if tc.want && argv[3] != "--payment-frames" {
			t.Errorf("%s: the flag is not before the action's own flags: %q", tc.kind, argv)
		}
	}
}
