//go:build metal

// adr: 20261207161113 §13 — the Docker shape's snapshot holds the engine's
// files in the guest's page cache and no engine: each session restored from
// it starts a dockerd of its own.
package fcvm

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestMetalSandboxDockerShape(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_DOCKER_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_DOCKER_BASE (an agent base with Docker)")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	snapRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(snapRoot, "snap"), 0o2770); err != nil {
		t.Fatal(err)
	}
	store, err := storage.NewLocalStorageBackend(snapRoot)
	if err != nil {
		t.Fatal(err)
	}
	vmm := newMetalVMM(t, 120*time.Second).WithStorage(store).WithFreePageReporting(true).WithSandboxBalloonSqueeze(true)
	m := NewManager(wire.ExecRunner{}, vmm, Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	ctx := context.Background()
	layer := sandboxRootLayer(t)
	machine := func(id string, docker bool, snap *Snapshot) SandboxWakeRequest {
		return SandboxWakeRequest{Instance: id, SandboxID: id + "-session", AccountID: "acct-sandbox", Plan: api.PlanPro, BaseKey: base, LayerKey: layer,
			VcpuCount: 2, MemSizeMiB: 1024, CPUMillicores: 2000, Network: api.SandboxNetworkRegistries, Docker: docker, Snapshot: snap}
	}
	capture := func(name string, docker bool) *Snapshot {
		snap, _, err := m.CaptureSandboxSnapshot(ctx, SandboxCapture{Namespace: "sandbox-preset-docker", CaptureID: name, Wake: machine("sbx-ds-"+name, docker, nil)})
		if err != nil {
			t.Fatalf("capture %s: %v", name, err)
		}
		return snap
	}
	exec := func(req SandboxWakeRequest, script string) string {
		t.Helper()
		out, code := rootExec(t, m, req.Instance, req.SandboxID, script)
		if code != 0 {
			t.Fatalf("%s: %s: exit %d\n%s", req.Instance, script, code, out)
		}
		return strings.TrimSpace(out)
	}
	wake := func(req SandboxWakeRequest) {
		t.Helper()
		inst, err := m.WakeSandbox(ctx, req)
		if err != nil {
			t.Fatalf("wake %s: %v", req.Instance, err)
		}
		t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
		if inst.Method != WakeRestore {
			t.Fatalf("%s woke by %s, want a restore: %q", req.Instance, inst.Method, inst.RestoreError)
		}
	}
	docker := capture("docker", true)

	quiet := machine("sbx-ds-quiet", false, docker)
	wake(quiet)
	if out := exec(quiet, `pgrep -x dockerd; pgrep -x containerd; test ! -e /var/run/docker.sock && echo none`); out != "none" {
		t.Fatalf("the Docker shape's snapshot holds an engine:\n%s", out)
	}
	engines := map[string]bool{}
	for _, id := range []string{"sbx-ds-a", "sbx-ds-b"} {
		req := machine(id, true, docker)
		wake(req)
		if out := exec(req, `pgrep -x dockerd | wc -l`); out != "1" {
			t.Fatalf("%s runs %s dockerd", id, out)
		}
		engine := exec(req, `docker info --format '{{.ID}}'`)
		if engine == "" || engines[engine] {
			t.Fatalf("%s: engine id %q is empty or shared", id, engine)
		}
		engines[engine] = true
	}
}
