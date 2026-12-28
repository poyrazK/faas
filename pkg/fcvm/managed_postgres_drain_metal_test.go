//go:build linux && metal

// adr: 20261222135238 — a real guest is retired without the native journal.
package fcvm_test

import (
	"context"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/fcvm/leakcheck"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMetalObservedPostgresDrainRetiresARealGuest(t *testing.T) {
	for _, name := range []string{"FAAS_TEST_KERNEL", "FAAS_TEST_BASE_ROOTFS", "FAAS_TEST_LAYER_ROOTFS"} {
		if os.Getenv(name) == "" {
			t.Skipf("required %s is unset", name)
		}
	}
	if os.Geteuid() != 0 {
		t.Skip("requires root and KVM on the dedicated Linux acceptance host")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	f := state.ManagedPostgresDrainFrame{ID: uuid.NewString(), CutoverID: uuid.NewString(), AppID: uuid.NewString(),
		DeploymentID: uuid.NewString(), InstanceID: uuid.NewString(), NodeID: uuid.NewString(), WakeID: uuid.NewString(),
		OwnerNodeID: uuid.NewString(), OwnerRevision: 1, FencedAt: time.Now().UTC()}
	m := fcvm.NewAcceptanceManager(t).WithManagedPostgresDrainNodeID(f.NodeID).WithObservedManagedPostgresDrain().
		WithAppAdmissionGuard(func(context.Context, string) error { return nil })
	t.Cleanup(func() {
		cleanupCtx, done := context.WithTimeout(context.Background(), 30*time.Second)
		defer done()
		if err := m.Destroy(cleanupCtx, f.InstanceID); err != nil {
			t.Errorf("cleanup guest: %v", err)
		}
		leakcheck.AssertZero(t)
	})
	if _, err := m.Wake(ctx, fcvm.WakeRequest{Instance: f.InstanceID, AppID: f.AppID, DeploymentID: f.DeploymentID,
		BaseKey: os.Getenv("FAAS_TEST_BASE_ROOTFS"), LayerKey: os.Getenv("FAAS_TEST_LAYER_ROOTFS"),
		VcpuCount: 1, MemSizeMiB: 512, Plan: api.PlanPro}); err != nil {
		t.Fatal(err)
	}
	pid, ok := m.InstancePID(f.InstanceID)
	if !ok || syscall.Kill(pid, 0) != nil {
		t.Fatal("no real guest is running")
	}

	// A vmmd that lost track of the guest must see it, not acknowledge it.
	stranger := fcvm.NewAcceptanceManager(t).WithManagedPostgresDrainNodeID(f.NodeID).WithObservedManagedPostgresDrain().
		WithAppAdmissionGuard(func(context.Context, string) error { return nil })
	if p, err := stranger.RetireManagedPostgresDrain(ctx, f); err == nil || p.ValidFor(f) {
		t.Fatalf("a running guest was acknowledged as gone: %+v %v", p, err)
	}
	if syscall.Kill(pid, 0) != nil {
		t.Fatal("the refused retirement stopped the guest")
	}

	first, err := m.RetireManagedPostgresDrain(ctx, f)
	if err != nil || !first.ValidFor(f) {
		t.Fatalf("retire: %+v %v", first, err)
	}
	if err := syscall.Kill(pid, 0); err == nil {
		t.Fatal("the guest process survived its receipt")
	}
	// The same instance after a lost reply, and as a long-stopped row.
	if again, err := m.RetireManagedPostgresDrain(ctx, f); err != nil || again != first {
		t.Fatalf("retry: %+v %v", again, err)
	}
}
