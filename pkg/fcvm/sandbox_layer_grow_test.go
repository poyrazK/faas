package fcvm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// A restore refused for node disk is a capacity refusal, not a broken
// snapshot: no cold-boot fallback, which would be refused the same way.
func TestWakeRestoreBelowTheDiskFloorDoesNotFallBack(t *testing.T) {
	vmm := &fakeVMM{restoreErr: fmt.Errorf("vmm: grow layer for i1: %w", ErrSandboxDiskLow)}
	m := newTestManager(&fakeRunner{}, vmm)
	_, err := m.Wake(context.Background(), wakeReq("i1", usableSnapshot()))
	if !errors.Is(err, ErrSandboxDiskLow) {
		t.Fatalf("wake = %v, want ErrSandboxDiskLow", err)
	}
	if vmm.boots() != 0 {
		t.Fatalf("a disk-low restore fell back to %d cold boots", vmm.boots())
	}
	if m.LiveCount() != 0 || m.LeasedCount() != 0 {
		t.Fatalf("live=%d leased=%d after the refusal, want 0/0", m.LiveCount(), m.LeasedCount())
	}
}

func TestSandboxLayerBytesFollowsPlanWorkspace(t *testing.T) {
	for _, plan := range []api.Plan{api.PlanHobby, api.PlanPro, api.PlanScale} {
		want := int64(api.SandboxWorkspaceMaxMB[plan.PlanIndex()]) << 20
		if got := sandboxLayerBytes(plan, ""); got != want || got <= 512<<20 {
			t.Fatalf("%s: layer bytes = %d, want %d (above the 512 MB layer)", plan, got, want)
		}
		if got := sandboxLayerBytes(plan, "/srv/volumes/v.ext4"); got != 0 {
			t.Fatalf("%s with a volume: layer bytes = %d, want 0", plan, got)
		}
	}
	if got := sandboxLayerBytes(api.Plan("nope"), ""); got != 0 {
		t.Fatalf("invalid plan: layer bytes = %d, want 0", got)
	}
}

func TestGrowStagedDriveExtendsSparseAndNeverShrinks(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, layerImageName)
	if err := os.WriteFile(path, []byte("ext4"), 0o600); err != nil {
		t.Fatal(err)
	}
	grown, err := growStagedDrive(root, layerImageName, 64<<20, 0)
	if err != nil || !grown {
		t.Fatalf("grow = %v, %v; want grown", grown, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() != 64<<20 {
		t.Fatalf("size after grow = %v, %v; want %d", info.Size(), err, 64<<20)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data[:4]) != "ext4" {
		t.Fatalf("grow changed the drive's bytes: %q, %v", data[:4], err)
	}
	if grown, err := growStagedDrive(root, layerImageName, 1<<20, 0); err != nil || grown {
		t.Fatalf("shrink request = %v, %v; want left alone", grown, err)
	}
	if grown, err := growStagedDrive(root, layerImageName, 0, 0); err != nil || grown {
		t.Fatalf("no size = %v, %v; want left alone", grown, err)
	}
	if _, err := growStagedDrive(root, "missing.ext4", 1<<20, 0); err == nil {
		t.Fatal("growing a drive that was never staged succeeded")
	}
}

func TestGrowStagedDriveRefusesBelowFreeDiskFloor(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, layerImageName)
	if err := os.WriteFile(path, []byte("ext4"), 0o600); err != nil {
		t.Fatal(err)
	}
	// No real disk has an exabyte free.
	grown, err := growStagedDrive(root, layerImageName, 64<<20, 1<<60)
	if !errors.Is(err, ErrSandboxDiskLow) || grown {
		t.Fatalf("grow below the floor = %v, %v; want ErrSandboxDiskLow", grown, err)
	}
	if info, _ := os.Stat(path); info.Size() != 4 {
		t.Fatalf("a refused grow changed the drive's size to %d", info.Size())
	}
	if grown, err := growStagedDrive(root, layerImageName, 64<<20, 1); err != nil || !grown {
		t.Fatalf("grow above the floor = %v, %v; want grown", grown, err)
	}
}

func TestSandboxDiskFloorDefaultsUntilSet(t *testing.T) {
	v := &JailerVMM{}
	if got, want := v.sandboxMinFreeDisk.bytes(), int64(api.SandboxNodeMinFreeDiskGBDefault)<<30; got != want {
		t.Fatalf("unset floor = %d, want the default %d", got, want)
	}
	if err := v.SetSandboxMinFreeDiskGB(0); err != nil || v.sandboxMinFreeDisk.bytes() != 0 {
		t.Fatalf("floor 0 = %d, %v; want off", v.sandboxMinFreeDisk.bytes(), err)
	}
	if err := v.SetSandboxMinFreeDiskGB(api.SandboxNodeMinFreeDiskGBMax + 1); err == nil {
		t.Fatal("a floor above the bound was accepted")
	}
	if err := v.SetSandboxMinFreeDiskGB(20); err != nil || v.sandboxMinFreeDisk.bytes() != 20<<30 {
		t.Fatalf("floor 20 = %d, %v", v.sandboxMinFreeDisk.bytes(), err)
	}
}

func TestGrowStagedDriveRefusesSymlink(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(t.TempDir(), "host-file")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, layerImageName)); err != nil {
		t.Fatal(err)
	}
	grown, _ := growStagedDrive(root, layerImageName, 1<<20, 0)
	info, err := os.Stat(target)
	if err != nil || grown || info.Size() != 0 {
		t.Fatalf("grow followed a symlink: grown=%v size=%d err=%v", grown, info.Size(), err)
	}
}

func TestColdBootLayerDriveCarriesGrowHintButFirecrackerNeverSeesIt(t *testing.T) {
	cfg := BuildColdBootConfig(ColdBootSpec{BaseKey: "base.ext4", LayerKey: "layer.ext4", SandboxLayerBytes: 2 << 30}, 1)
	var layer *Drive
	for i := range cfg.Drives {
		if cfg.Drives[i].DriveID == DriveLayer {
			layer = &cfg.Drives[i]
		}
	}
	if layer == nil || layer.GrowToBytes != 2<<30 {
		t.Fatalf("layer drive = %+v, want GrowToBytes %d", layer, int64(2<<30))
	}
	body, err := json.Marshal(layer)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(body)), "grow") {
		t.Fatalf("drive JSON for Firecracker carries the grow hint: %s", body)
	}
}

// adr: 20261027090010 amendment 3 — the disk holds every plan's largest
// checkout twice over, with an inode (one per 16 KiB) for each entry.
func TestAgentRunDiskHoldsEveryPlansCheckout(t *testing.T) {
	for _, plan := range []api.Plan{api.PlanHobby, api.PlanPro, api.PlanScale} {
		disk := agentRunDiskBytes(plan, false)
		if tree := api.AgentCheckoutExtractedMaxBytes[plan.PlanIndex()] + api.AgentCheckoutEntriesMax*4096; disk < 2*tree {
			t.Errorf("%s: a %d-byte disk for a tree of up to %d", plan, disk, tree)
		}
		if inodes := disk / (16 << 10); inodes < api.AgentCheckoutEntriesMax {
			t.Errorf("%s: %d inodes for %d entries", plan, inodes, api.AgentCheckoutEntriesMax)
		}
		image := int64(api.AgentImageLayerMaxMB[plan.PlanIndex()]) << 20
		if got := agentRunDiskBytes(plan, true); got != disk+image {
			t.Errorf("%s with its own image: %d, want %d on top of %d", plan, got, image, disk)
		}
	}
}

func TestCheckRestoredAgentDisk(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, layerImageName), []byte("ext4"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkRestoredAgentDisk(root, false, 1); err != nil {
		t.Fatalf("a full-size drive above the floor: %v", err)
	}
	if err := checkRestoredAgentDisk(root, false, 1<<60); !errors.Is(err, ErrSandboxDiskLow) {
		t.Fatalf("below the floor = %v, want ErrSandboxDiskLow", err)
	}
	// Not ErrSandboxDiskLow: this one falls back to a cold boot.
	if err := checkRestoredAgentDisk(root, true, 1); !errors.Is(err, errAgentDiskOutdated) || errors.Is(err, ErrSandboxDiskLow) {
		t.Fatalf("a drive staging grew = %v, want errAgentDiskOutdated", err)
	}
}

func TestWakeAgentRunAsksForItsDisk(t *testing.T) {
	for name, image := range map[string]string{"platform layer": "", "own image": "apps/sbt-a/x.ext4"} {
		vmm := &fakeVMM{}
		m := newTestManager(&fakeRunner{}, vmm)
		// The fake is no agent VM, so only the boot it was asked for counts.
		_, _ = m.WakeAgentRun(context.Background(), AgentRunWakeRequest{Instance: "a", AccountID: "acct", Plan: api.PlanPro,
			BaseKey: "base/agent-base-amd64.ext4", LayerKey: "layer/agent.ext4", ImageKey: image, VcpuCount: 1, MemSizeMiB: 1024, CPUMillicores: 1000})
		if len(vmm.coldBootSpecs) != 1 || vmm.coldBootSpecs[0].SandboxLayerBytes != agentRunDiskBytes(api.PlanPro, image != "") {
			t.Errorf("%s: boots %+v", name, vmm.coldBootSpecs)
		}
	}
}
