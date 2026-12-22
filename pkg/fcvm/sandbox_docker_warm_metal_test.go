//go:build metal

// adr: 20261207161113 §3, 20261027090013 §12 — a docker session restores its
// shape's warm snapshot, which was captured without Docker, and starts its
// own engine after the restore: sessions of one snapshot share no engine,
// image or container.
package fcvm

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/registrycache"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestMetalSandboxDockerWarmRestore(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_DOCKER_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_DOCKER_BASE (an agent-base ext4 built from images/agent-base.Dockerfile with this checkout's guest-init)")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	snapRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(snapRoot, "snap"), 0o2770); err != nil {
		t.Fatal(err)
	}
	snaps, err := storage.NewLocalStorageBackend(snapRoot)
	if err != nil {
		t.Fatal(err)
	}
	vmm := newMetalVMM(t, 120*time.Second).WithStorage(snaps).WithFreePageReporting(true).WithSandboxBalloonSqueeze(true)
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
	ctx := context.Background()
	layer := sandboxRootLayer(t)
	// The shape production's docker sessions have.
	machine := func(id string, docker bool, snap *Snapshot) SandboxWakeRequest {
		return SandboxWakeRequest{Instance: id, SandboxID: id + "-session", AccountID: "acct-sandbox", Plan: api.PlanPro, BaseKey: base, LayerKey: layer,
			VcpuCount: 2, MemSizeMiB: 1024, CPUMillicores: 2000, Network: api.SandboxNetworkRegistries, Docker: docker, Snapshot: snap}
	}
	wake := func(t *testing.T, req SandboxWakeRequest, want WakeMethod) time.Duration {
		t.Helper()
		begun := time.Now()
		inst, err := m.WakeSandbox(ctx, req)
		if err != nil {
			t.Fatalf("wake %s: %v", req.Instance, err)
		}
		took := time.Since(begun)
		t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
		if inst.Method != want {
			t.Fatalf("%s woke by %s, want %s: %q (%s)", req.Instance, inst.Method, want, inst.RestoreError, inst.RestoreFallbackReason)
		}
		return took
	}
	run := func(t *testing.T, req SandboxWakeRequest, script string) string {
		t.Helper()
		out, code := rootExec(t, m, req.Instance, req.SandboxID, script)
		if code != 0 {
			t.Fatalf("%s: %s: exit %d\n%s", req.Instance, script, code, out)
		}
		return out
	}

	snap, _, err := m.CaptureSandboxSnapshot(ctx, SandboxCapture{Namespace: "sandbox-preset-docker", CaptureID: "docker-warm", Wake: machine("sbx-dw-capture", false, nil)})
	if err != nil {
		t.Fatalf("capture: %v", err)
	}

	t.Run("two sessions of one snapshot each run their own engine", func(t *testing.T) {
		a, b := machine("sbx-dw-a", true, snap), machine("sbx-dw-b", true, snap)
		engines := map[string]string{}
		for _, req := range []SandboxWakeRequest{a, b} {
			wake(t, req, WakeRestore)
			out := run(t, req, `docker info --format '{{.Driver}} {{.DockerRootDir}}'; stat -f -c 'data=%t' /var/lib/docker; echo "dockerd=$(pgrep -x dockerd | wc -l)"`)
			if !strings.Contains(out, "overlay2 /var/lib/docker") || !strings.Contains(out, "data=ef53") || !strings.Contains(out, "dockerd=1") {
				t.Fatalf("%s: docker after the restore:\n%s", req.Instance, out)
			}
			id := strings.TrimSpace(run(t, req, `docker info --format '{{.ID}}'`))
			if other, dup := engines[id]; id == "" || dup {
				t.Fatalf("%s: engine id %q is also %q's", req.Instance, id, other)
			}
			engines[id] = req.Instance
			if out, code := userExec(t, m, req.Instance, req.SandboxID, "docker version --format {{.Server.Version}}"); code != 0 || strings.TrimSpace(out) == "" {
				t.Fatalf("%s: docker as the session user: exit %d\n%s", req.Instance, code, out)
			}
		}
		// Pull through the node cache, then run, limit and publish.
		out := run(t, a, `set -e; docker pull -q gregale-test/hello:1 >/dev/null
c=$(docker create gregale-test/hello:1 /x); docker cp $c:/hello.txt - | tar -xO; docker rm $c >/dev/null`)
		if !strings.Contains(out, fakeHubFile) {
			t.Fatalf("pulled image holds:\n%s", out)
		}
		box := `set -e; d=$(mktemp -d); mkdir -p $d/bin; cp /bin/busybox $d/bin/; for a in sh echo cat nc printf; do ln -s busybox $d/bin/$a; done
cp -a /lib $d/; tar -C $d -c . | docker import - local/box >/dev/null; rm -rf $d`
		for _, req := range []SandboxWakeRequest{a, b} {
			run(t, req, box)
			if out := run(t, req, `docker run --rm -m 64m local/box /bin/cat /sys/fs/cgroup/memory.max 2>/dev/null`); strings.TrimSpace(out) != "67108864" {
				t.Fatalf("%s: memory.max in the container = %q", req.Instance, out)
			}
		}
		run(t, a, `set -e; mkdir -p /tmp/www
printf '#!/bin/sh\nprintf "HTTP/1.0 200 OK\\r\\n\\r\\ndocker-port-ok\\n"\n' > /tmp/www/serve; chmod +x /tmp/www/serve
docker run -d --name web -p 18080:80 -v /tmp/www:/www local/box /bin/nc -lk -p 80 -e /www/serve >/dev/null
for i in $(seq 50); do docker exec web /bin/cat /www/serve >/dev/null 2>&1 && break; sleep 0.1; done
sleep 0.3`)
		if out, _ := portRequest(t, m, a.Instance, a.SandboxID, 18080, "GET / HTTP/1.0\r\n\r\n"); !strings.Contains(out, "docker-port-ok") {
			t.Fatalf("port 18080 answered:\n%s", out)
		}
		if out := run(t, b, `docker ps -aq | wc -l; docker images -q gregale-test/hello | wc -l`); strings.Fields(out)[0] != "0" || strings.Fields(out)[1] != "0" {
			t.Fatalf("the second session sees the first one's containers or images:\n%s", out)
		}
	})

	t.Run("a session without docker restores the same snapshot without an engine", func(t *testing.T) {
		req := machine("sbx-dw-plain", false, snap)
		wake(t, req, WakeRestore)
		if out, _ := rootExec(t, m, req.Instance, req.SandboxID, "pgrep -x dockerd | wc -l"); strings.TrimSpace(out) != "0" {
			t.Fatalf("dockerd processes = %q, want 0", out)
		}
	})

	t.Run("start times", func(t *testing.T) {
		if os.Getenv("FAAS_TEST_SANDBOX_BENCH") == "" {
			t.Skip("set FAAS_TEST_SANDBOX_BENCH=1 to time docker starts")
		}
		const n = 10
		var cold, warm []int64
		for i := range n {
			for _, s := range []*Snapshot{nil, snap} {
				id, want, times := fmt.Sprintf("sbx-dw-cold-%d", i), WakeColdBoot, &cold
				if s != nil {
					id, want, times = fmt.Sprintf("sbx-dw-warm-%d", i), WakeRestore, &warm
				}
				*times = append(*times, wake(t, machine(id, true, s), want).Milliseconds())
				if err := m.Destroy(ctx, id); err != nil {
					t.Fatal(err)
				}
			}
		}
		for _, c := range []struct {
			name  string
			times []int64
		}{{"cold", cold}, {"restored", warm}} {
			t.Logf("docker session %-8s ready p50 %d ms (min %d, max %d), n=%d", c.name, benchPct(c.times, 50), slices.Min(c.times), slices.Max(c.times), n)
		}
	})
}
