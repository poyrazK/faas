// adr: 20261122132055 §2 — a session's own capture gets a longer resume hook.

package fcvm

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// budgetTestVMM notes the resume hook budget each restore gets.
type budgetTestVMM struct {
	*sandboxTestVMM
	budgets []time.Duration
}

func (v *budgetTestVMM) Restore(ctx context.Context, l Lease, spec RestoreSpec) error {
	v.budgets = append(v.budgets, resumeHookBudget(ctx))
	return v.sandboxTestVMM.Restore(ctx, l, spec)
}

func TestSessionCaptureGetsALongerResumeHook(t *testing.T) {
	withCgroupRoot(t)
	for name, tc := range map[string]struct {
		capture bool
		want    time.Duration
	}{
		"its own capture": {true, sessionResumeHookBudget},
		"a warm snapshot": {false, resumeHookDialDeadline},
	} {
		t.Run(name, func(t *testing.T) {
			vmm := &budgetTestVMM{sandboxTestVMM: &sandboxTestVMM{fakeVMM: &fakeVMM{}}}
			m := NewManager(&fakeRunner{}, vmm, Paths{Kernel: "/k"}, "1.0.0", nil, nil)
			_, err := m.WakeSandbox(t.Context(), SandboxWakeRequest{Instance: "s", SandboxID: "sbx-1", AccountID: "acct", Plan: api.PlanPro,
				BaseKey: "base/runner-agent-amd64.ext4", LayerKey: "base/sandbox-layer-v1-amd64.ext4", VcpuCount: 1, MemSizeMiB: 1024,
				CPUMillicores: 1000, Network: api.SandboxNetworkNone, SessionCapture: tc.capture,
				Snapshot: &Snapshot{StorageKey: "snap/s/mem", VMStatePath: "/snap/s/vmstate", FCVersion: "1.0.0", MemBytes: 1 << 30, Networkless: true}})
			if len(vmm.budgets) != 1 || vmm.budgets[0] != tc.want {
				t.Fatalf("budgets %v, want one of %s (wake: %v)", vmm.budgets, tc.want, err)
			}
		})
	}
}

func TestResumeRetryStopsAtTheBudget(t *testing.T) {
	ctx := context.WithValue(t.Context(), resumeHookBudgetKey{}, 20*time.Millisecond)
	err := retryResumeTransport(ctx, func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if err == nil || t.Context().Err() != nil {
		t.Fatalf("err = %v", err)
	}
}
