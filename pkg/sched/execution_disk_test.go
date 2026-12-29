package sched_test

// adr: 171 — amendment 15: vmmd is told the disk a code run was admitted with.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestVMMClientSendsTheExecutionDisk(t *testing.T) {
	got := 0
	vmm := &fakeVMM{wakeExecutionFn: func(_ context.Context, req fcvm.ExecutionWakeRequest) (*fcvm.Instance, error) {
		got = req.EphemeralDiskMB
		return &fcvm.Instance{Lease: fcvm.Lease{Instance: req.Instance}}, nil
	}}
	if _, err := newClient(t, vmm).RestoreExecution(t.Context(), sched.ExecutionRestoreRequest{
		ID: "exec-disk", AccountID: "acct-1", Plan: api.PlanPro, Runtime: api.ExecutionRuntimeNode24,
		KernelKey: "kernel/test", BaseKey: "base/test", LayerKey: "layer/test",
		VcpuCount: 1, MemSizeMiB: 128, CPUMillicores: 250, Limits: api.ResolvedExecutionLimits{EphemeralDiskMB: 512},
	}); err != nil {
		t.Fatal(err)
	}
	if got != 512 {
		t.Fatalf("vmmd received %d MB, want 512", got)
	}
}

// A template's drive is as large as vmmd makes it, overhead included.
func TestTemplateVerificationAcceptsTheWholeRunDisk(t *testing.T) {
	store, capture, spec := templatePublicationFixture(t)
	entry, err := sched.NewExecutionTemplatePublisher(store, capture.backend, capture).Ensure(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	drive := filepath.Join(capture.root, state.SnapshotDriveKey(state.Snapshot{StorageKey: entry.StorageKey}))
	size := api.ExecutionDriveBytes(spec.Identity.EphemeralDiskMB)
	if err := os.Truncate(drive, size); err != nil {
		t.Fatal(err)
	}
	if _, err := sched.RuntimeSnapshotBundleDigest(t.Context(), capture.backend, entry); err != nil {
		t.Fatalf("a full-size drive: %v", err)
	}
	if err := os.Truncate(drive, size+1); err != nil {
		t.Fatal(err)
	}
	if _, err := sched.RuntimeSnapshotBundleDigest(t.Context(), capture.backend, entry); !errors.Is(err, sched.ErrRuntimeSnapshotCorrupt) {
		t.Fatalf("an oversized drive = %v, want ErrRuntimeSnapshotCorrupt", err)
	}
}
