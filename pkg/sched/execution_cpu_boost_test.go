package sched_test

// adr: 171 — amendment 14: small code runs start on a full CPU.

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/sched"
)

func TestVMMClientSendsTheExecutionStartupCPUBoost(t *testing.T) {
	var got []bool
	vmm := &fakeVMM{wakeExecutionFn: func(_ context.Context, req fcvm.ExecutionWakeRequest) (*fcvm.Instance, error) {
		got = append(got, req.StartupCPUBoost)
		return &fcvm.Instance{Lease: fcvm.Lease{Instance: req.Instance}}, nil
	}}
	c := newClient(t, vmm)
	for _, boost := range []bool{true, false} {
		if _, err := c.RestoreExecution(t.Context(), sched.ExecutionRestoreRequest{
			ID: "exec-boost", AccountID: "acct-1", Plan: api.PlanPro, Runtime: api.ExecutionRuntimeNode24,
			KernelKey: "kernel/test", BaseKey: "base/test", LayerKey: "layer/test",
			VcpuCount: 1, MemSizeMiB: 128, CPUMillicores: 250, StartupCPUBoost: boost,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 2 || !got[0] || got[1] {
		t.Fatalf("vmmd received boost = %v, want [true false]", got)
	}
}

func TestExecutionStartupCPUBoostIsBookedOnlyWhileItLasts(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name  string
		boost bool
		now   time.Time
		want  int
	}{
		{"boosting", true, now, 1000},
		{"boost over", true, now.Add(-api.ExecutionCPUBoostReservation), 250},
		{"no boost", false, now, 250},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ledger := sched.NewNodeLedger()
			admission := sched.Request{Instance: "run", Plan: api.PlanPro, Kind: sched.KindExecution, RAMMB: 128, VCPU: 1, CPUMillicores: 250, NodeID: "n", NodeCeilingMB: 1000}
			sched.ReserveExecutionCPUBoost(&admission, sched.ExecutionRestoreRequest{CPUMillicores: 250, StartupCPUBoost: tc.boost}, tc.now)
			if err := ledger.Admit(admission); err != nil {
				t.Fatal(err)
			}
			if got := ledger.UsedCPUMillicoresForNode("n"); got != tc.want {
				t.Fatalf("booked CPU = %d, want %d", got, tc.want)
			}
		})
	}
}
