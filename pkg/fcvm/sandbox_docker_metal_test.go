//go:build metal

// adr: 20261207161113 §3, §4, §7 — a docker session's guest runs dockerd
// before it is ready, with overlay2 on drive1's ext4 beside the root
// overlay, cgroup limits on containers, and a container's published port
// answering through port_connect. The test needs no network: its image is
// imported from the guest's own files.
package fcvm

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/registrycache"
	"github.com/onebox-faas/faas/pkg/wire"
)

// fakeHubFile is the one file in the fake hub's image.
const fakeHubFile = "pulled-through-the-cache"

// fakeDockerHub serves gregale-test/hello:1, a one-layer image holding
// /hello.txt, anonymously, and records what it was asked.
type fakeDockerHub struct {
	srv      *httptest.Server
	manifest []byte
	blobs    map[string][]byte
	mu       sync.Mutex
	calls    []string
}

func sha256Digest(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func newFakeDockerHub(t *testing.T) *fakeDockerHub {
	t.Helper()
	var layerTar bytes.Buffer
	tw := tar.NewWriter(&layerTar)
	if err := tw.WriteHeader(&tar.Header{Name: "hello.txt", Mode: 0o644, Size: int64(len(fakeHubFile)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	_, _ = tw.Write([]byte(fakeHubFile))
	_ = tw.Close()
	var layer bytes.Buffer
	zw := gzip.NewWriter(&layer)
	_, _ = zw.Write(layerTar.Bytes())
	_ = zw.Close()
	config := []byte(fmt.Sprintf(`{"architecture":"amd64","os":"linux","config":{},"rootfs":{"type":"layers","diff_ids":[%q]}}`, sha256Digest(layerTar.Bytes())))
	manifest := []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.docker.distribution.manifest.v2+json",`+
		`"config":{"mediaType":"application/vnd.docker.container.image.v1+json","size":%d,"digest":%q},`+
		`"layers":[{"mediaType":"application/vnd.docker.image.rootfs.diff.tar.gzip","size":%d,"digest":%q}]}`,
		len(config), sha256Digest(config), layer.Len(), sha256Digest(layer.Bytes())))
	h := &fakeDockerHub{manifest: manifest, blobs: map[string][]byte{sha256Digest(config): config, sha256Digest(layer.Bytes()): layer.Bytes()}}
	h.srv = httptest.NewServer(http.HandlerFunc(h.serve))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *fakeDockerHub) host() string { return strings.TrimPrefix(h.srv.URL, "http://") }

func (h *fakeDockerHub) callLog() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.calls...)
}

func (h *fakeDockerHub) serve(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	h.calls = append(h.calls, r.Method+" "+r.URL.Path)
	h.mu.Unlock()
	const repo = "/v2/gregale-test/hello/"
	switch {
	case r.URL.Path == repo+"manifests/1" || r.URL.Path == repo+"manifests/"+sha256Digest(h.manifest):
		w.Header().Set("Content-Type", "application/vnd.docker.distribution.manifest.v2+json")
		w.Header().Set("Docker-Content-Digest", sha256Digest(h.manifest))
		if r.Method == http.MethodGet {
			_, _ = w.Write(h.manifest)
		}
	case strings.HasPrefix(r.URL.Path, repo+"blobs/"):
		blob, ok := h.blobs[strings.TrimPrefix(r.URL.Path, repo+"blobs/")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(blob)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestMetalSandboxDocker(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_DOCKER_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_DOCKER_BASE (an agent-base ext4 built from images/agent-base.Dockerfile with this checkout's guest-init)")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	vmm := newMetalVMM(t, 120*time.Second)
	m := NewManager(wire.ExecRunner{}, vmm, Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	// §6: the node's Docker Hub cache, in front of a fake Docker Hub on
	// the host, reached over vsock only. A session in network mode none is
	// offered no cache (§1).
	hub := newFakeDockerHub(t)
	store, err := registrycache.OpenStore(t.TempDir(), 1<<30, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	cache := &registrycache.Cache{Upstreams: []string{hub.host()}, Client: http.DefaultClient, Store: store, Scheme: "http"}
	if err := m.RegisterSandboxDockerMirror(vmm, cache); err != nil {
		t.Fatal(err)
	}
	const instance, sandboxID = "sbx-docker", "sbx-docker-1"
	start := time.Now()
	if _, err := m.WakeSandbox(context.Background(), SandboxWakeRequest{Instance: instance, SandboxID: sandboxID, AccountID: "acct-sandbox",
		Plan: api.PlanPro, BaseKey: base, LayerKey: sandboxRootLayer(t), VcpuCount: 1, MemSizeMiB: 1024, CPUMillicores: 1000,
		Network: api.SandboxNetworkRegistries, Docker: true}); err != nil {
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
		// A session's exec runs as uid and gid 1000 with no supplementary
		// groups: the socket's group must be that gid.
		if out, code := userExec(t, m, instance, sandboxID, "docker version --format {{.Server.Version}}"); code != 0 || strings.TrimSpace(out) == "" {
			t.Fatalf("docker through exec as the session user: exit %d\n%s", code, out)
		}
	})

	t.Run("pulls Docker Hub through the node cache", func(t *testing.T) {
		pull := `set -e; docker pull -q gregale-test/hello:1 >/dev/null
c=$(docker create gregale-test/hello:1 /x); docker cp $c:/hello.txt - | tar -xO; docker rm $c >/dev/null`
		if out := run(t, pull); !strings.Contains(out, fakeHubFile) {
			t.Fatalf("pulled image holds:\n%s", out)
		}
		first := hub.callLog()
		if len(first) < 4 {
			t.Fatalf("the first pull reached the fake hub %v; want manifest and blobs", first)
		}
		// Pulled again within the tag's minute, nothing goes upstream:
		// the manifest and blobs come from the node's disk.
		run(t, `docker rmi -f gregale-test/hello:1 >/dev/null; `+pull)
		if again := hub.callLog()[len(first):]; len(again) != 0 {
			t.Fatalf("second pull went upstream for %v", again)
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
