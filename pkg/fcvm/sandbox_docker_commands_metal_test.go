//go:build metal

// adr: 20261207161113 §1 — an image session that cold-boots runs its
// manifest's commands before guest-init listens. A docker session's
// manifest starts dockerd first, through the node's cache, so a start
// command can use Docker; the host's docker_start then reads that start.
package fcvm

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/registrycache"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestMetalSandboxDockerBeforeCommands(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_DOCKER_BASE")
	imageRoot := os.Getenv("FAAS_TEST_DOCKER_IMAGE_ROOT")
	if kernel == "" || base == "" || imageRoot == "" {
		t.Skip("set FAAS_TEST_KERNEL, FAAS_TEST_DOCKER_BASE and FAAS_TEST_DOCKER_IMAGE_ROOT (an unpacked images/sandbox-ubuntu.Dockerfile image, which ships Docker Engine)")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	image := sellerImageDrive(t, imageRoot)
	vmm := newMetalVMM(t, 120*time.Second)
	m := NewManager(wire.ExecRunner{}, vmm, Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	hub := newFakeDockerHub(t)
	store, err := registrycache.OpenStore(t.TempDir(), 1<<30, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	cache := &registrycache.Cache{Upstreams: []string{hub.host()}, Client: http.DefaultClient, Store: store, Scheme: "http"}
	if err := m.RegisterSandboxDockerMirror(vmm, cache); err != nil {
		t.Fatal(err)
	}
	const instance, sandboxID = "sbx-docker-cmd", "sbx-docker-cmd-1"
	// The start command pulls through the cache and records what it saw;
	// the ready command passes only once it did.
	startCmd := `{ docker info --format 'driver={{.Driver}}'; docker pull -q gregale-test/hello:1; } > /tmp/docker-at-start 2>&1; echo done >> /tmp/docker-at-start; exec sleep 3600`
	if _, err := m.WakeSandbox(context.Background(), SandboxWakeRequest{Instance: instance, SandboxID: sandboxID, AccountID: "acct-sandbox",
		Plan: api.PlanPro, BaseKey: base, LayerKey: sandboxRootLayer(t), ImageKey: image, VcpuCount: 1, MemSizeMiB: 1024, CPUMillicores: 1000,
		Network: api.SandboxNetworkRegistries, Docker: true, StartCmd: startCmd, ReadyCmd: "grep -q done /tmp/docker-at-start", ReadyTimeout: 60 * time.Second}); err != nil {
		t.Fatalf("wake with docker and commands: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), instance) })

	out, code := rootExec(t, m, instance, sandboxID, "cat /tmp/docker-at-start; cat /etc/faas/sandbox-docker.json; echo; cat /etc/faas/sandbox.json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	// Docker is asked for in its own file: sandbox.json keeps the keys an
	// older guest-init decodes.
	if strings.Contains(out, `"docker"`) {
		t.Errorf("sandbox.json carries a docker key:\n%s", out)
	}
	for _, want := range []string{"driver=overlay2", "gregale-test/hello:1", `{"registry_mirror":true}`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q; the start command saw:\n%s", want, out)
		}
	}
	if calls := hub.callLog(); len(calls) == 0 {
		t.Errorf("the start command's pull never reached the node cache's upstream")
	}
	// One dockerd: the host's docker_start read the boot's start.
	if out, _ := rootExec(t, m, instance, sandboxID, "pgrep -c -x dockerd"); strings.TrimSpace(out) != "1" {
		t.Errorf("dockerd processes = %q, want 1", out)
	}
}
