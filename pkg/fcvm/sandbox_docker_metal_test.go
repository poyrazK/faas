//go:build metal

// adr: 20261207161113 §3, §4, §7 — a docker session's guest runs dockerd
// before it is ready, with overlay2 on drive1's ext4 beside the root
// overlay, cgroup limits on containers, and a container's published port
// answering through port_connect. The test needs no network: its image is
// imported from the guest's own files.
package fcvm

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestMetalSandboxDocker(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_DOCKER_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_DOCKER_BASE (an agent-base ext4 built from images/agent-base.Dockerfile with this checkout's guest-init)")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 120*time.Second), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	const instance, sandboxID = "sbx-docker", "sbx-docker-1"
	start := time.Now()
	if _, err := m.WakeSandbox(context.Background(), SandboxWakeRequest{Instance: instance, SandboxID: sandboxID, AccountID: "acct-sandbox",
		Plan: api.PlanPro, BaseKey: base, LayerKey: sandboxRootLayer(t), VcpuCount: 1, MemSizeMiB: 1024, CPUMillicores: 1000,
		Network: api.SandboxNetworkNone, Docker: true}); err != nil {
		t.Fatalf("wake with docker: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), instance) })
	t.Logf("session with docker ready in %s", time.Since(start).Round(time.Millisecond))

	run := func(t *testing.T, script string) string {
		t.Helper()
		out, code := rootExec(t, m, instance, sandboxID, script)
		if code != 0 {
			t.Fatalf("%s: exit %d\n%s", script, code, out)
		}
		return out
	}

	t.Run("overlay2 on ext4 beside the root overlay", func(t *testing.T) {
		out := run(t, `docker info --format '{{.Driver}} {{.DockerRootDir}}'; stat -f -c 'data=%t' /var/lib/docker; stat -f -c 'root=%t' /`)
		// ext4 is 0xef53, overlayfs 0x794c7630 (stat names neither reliably).
		if !strings.Contains(out, "overlay2 /var/lib/docker") || !strings.Contains(out, "data=ef53") || !strings.Contains(out, "root=794c7630") {
			t.Fatalf("docker storage:\n%s", out)
		}
	})

	t.Run("the app user reaches the socket", func(t *testing.T) {
		out := run(t, `su app -s /bin/sh -c 'docker version --format {{.Server.Version}}'`)
		if strings.TrimSpace(out) == "" {
			t.Fatalf("docker as app answered nothing")
		}
	})

	// An image from the guest's own busybox, so no registry is needed.
	run(t, `set -e; d=$(mktemp -d); mkdir -p $d/bin; cp /bin/busybox $d/bin/; for a in sh echo cat nc printf; do ln -s busybox $d/bin/$a; done
cp -a /lib $d/; tar -C $d -c . | docker import - local/box >/dev/null; rm -rf $d`)

	t.Run("runs a container", func(t *testing.T) {
		if out := run(t, `docker run --rm local/box /bin/echo hello-from-a-container`); !strings.Contains(out, "hello-from-a-container") {
			t.Fatalf("container output:\n%s", out)
		}
	})

	t.Run("applies a memory limit", func(t *testing.T) {
		// 2>/dev/null: the guest kernel has no swap accounting, and docker
		// warns about it on stderr.
		out := run(t, `docker run --rm -m 64m local/box /bin/cat /sys/fs/cgroup/memory.max 2>/dev/null`)
		if strings.TrimSpace(out) != "67108864" {
			t.Fatalf("memory.max in the container = %q", out)
		}
	})

	t.Run("a published port answers through port_connect", func(t *testing.T) {
		// Alpine's busybox has no httpd applet; nc -lk -e serves one reply
		// per connection.
		run(t, `set -e; mkdir -p /tmp/www
printf '#!/bin/sh\nprintf "HTTP/1.0 200 OK\\r\\n\\r\\ndocker-port-ok\\n"\n' > /tmp/www/serve; chmod +x /tmp/www/serve
docker run -d --name web -p 18080:80 -v /tmp/www:/www local/box /bin/nc -lk -p 80 -e /www/serve >/dev/null
for i in $(seq 50); do docker exec web /bin/cat /www/serve >/dev/null 2>&1 && break; sleep 0.1; done
docker exec web /bin/cat /www/serve >/dev/null || { docker ps -a; docker logs web; exit 1; }
sleep 0.3`)
		if out, _ := portRequest(t, m, instance, sandboxID, 18080, "GET / HTTP/1.0\r\n\r\n"); !strings.Contains(out, "docker-port-ok") {
			t.Fatalf("port 18080 answered:\n%s", out)
		}
	})
}
