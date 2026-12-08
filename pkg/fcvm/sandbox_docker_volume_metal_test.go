//go:build metal

// adr: 20261207161113 §4 — a persistent session's Docker data lives on its
// volume at .gregale-docker, masked from /workspace by an empty read-only
// tmpfs. A pause and resume keep a running container running; a cold
// restart of the session starts Docker again with its images and stopped
// containers.
package fcvm

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestMetalSandboxDockerVolume(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_DOCKER_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_DOCKER_BASE")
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
	clean := []byte(`{"image":"metal-sandbox-docker-volume","findings":{"CRITICAL":0}}`)
	if err := store.Put(context.Background(), wire.ScanKeyForBaseKey(base), bytes.NewReader(clean)); err != nil {
		t.Fatal(err)
	}
	m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 120*time.Second).WithStorage(store), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	m.WithStorage(store)
	volumeRoot, err := os.MkdirTemp("/srv/fc", ".sbx-docker-volume-metal-")
	if err != nil {
		volumeRoot = t.TempDir()
	} else {
		t.Cleanup(func() { _ = os.RemoveAll(volumeRoot) })
	}
	volumes := NewSandboxVolumes(volumeRoot)
	ctx := context.Background()
	const account, sandboxID = "acct-docker-volume", "sbx-docker-volume"
	volume, _, err := volumes.Ensure(ctx, account, sandboxID, 3)
	if err != nil {
		t.Fatalf("volume: %v", err)
	}
	t.Cleanup(func() { _ = volumes.Remove(account, sandboxID) })
	req := SandboxWakeRequest{Instance: "sbx-dv-1", SandboxID: sandboxID, AccountID: account, Plan: api.PlanPro,
		BaseKey: base, LayerKey: sandboxRootLayer(t), VcpuCount: 1, MemSizeMiB: 1024, CPUMillicores: 1000,
		Network: api.SandboxNetworkNone, Volume: volume, Docker: true}
	run := func(t *testing.T, instance, script string) string {
		t.Helper()
		out, code := rootExec(t, m, instance, sandboxID, script)
		if code != 0 {
			t.Fatalf("%s: exit %d\n%s", script, code, out)
		}
		return out
	}

	if _, err := m.WakeSandbox(ctx, req); err != nil {
		t.Fatalf("boot: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
	out := run(t, req.Instance, `awk '$2=="/var/lib/docker"{print "data="$1} $2=="/workspace/.gregale-docker"{print "mask="$3" "$4}' /proc/mounts
ls -A /workspace/.gregale-docker | wc -l | sed 's/^/entries=/'; touch /workspace/.gregale-docker/x 2>/dev/null || echo masked-ro`)
	for _, want := range []string{"data=/dev/vdc", "mask=tmpfs ro", "entries=0", "masked-ro"} {
		if !strings.Contains(out, want) {
			t.Fatalf("docker data not on the masked volume (want %q):\n%s", want, out)
		}
	}
	run(t, req.Instance, `set -e; d=$(mktemp -d); mkdir -p $d/bin; cp /bin/busybox $d/bin/; for a in sh sleep echo; do ln -s busybox $d/bin/$a; done
cp -a /lib $d/; tar -C $d -c . | docker import - local/box >/dev/null; rm -rf $d
docker run -d --name keep local/box /bin/sleep 3600 >/dev/null`)

	paused, kept, err := m.PauseSandbox(ctx, SandboxPause{Instance: req.Instance, SandboxID: sandboxID, AccountID: account, CaptureID: uuid.NewString()})
	if err != nil || kept {
		t.Fatalf("pause: %v (vm kept %v)", err, kept)
	}
	resume := req
	resume.Snapshot, resume.SessionCapture = paused.Snapshot, true
	restored, err := m.WakeSandbox(ctx, resume)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if restored.Method != WakeRestore {
		t.Fatalf("resumed by %s: %q", restored.Method, restored.RestoreError)
	}
	if out := run(t, resume.Instance, `docker inspect -f '{{.State.Running}}' keep`); strings.TrimSpace(out) != "true" {
		t.Fatalf("the container stopped across pause and resume: %q", out)
	}
	if err := m.Destroy(ctx, resume.Instance); err != nil {
		t.Fatal(err)
	}

	// A cold restart: Docker starts again on the same data. The volume is
	// what reached the disk, like a crash (ADR-005): the container's last
	// state write may not have, so it reads exited or created, and it starts.
	cold := req
	cold.Instance = "sbx-dv-2"
	if _, err := m.WakeSandbox(ctx, cold); err != nil {
		t.Fatalf("cold boot: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), cold.Instance) })
	out = run(t, cold.Instance, `docker image inspect -f ok local/box; docker inspect -f 'keep={{.State.Status}}' keep
docker start keep >/dev/null && docker inspect -f 'started={{.State.Running}}' keep
docker run --rm local/box /bin/echo after-cold-restart`)
	for _, want := range []string{"ok", "started=true", "after-cold-restart"} {
		if !strings.Contains(out, want) {
			t.Fatalf("after a cold restart (want %q):\n%s", want, out)
		}
	}
	if !strings.Contains(out, "keep=exited") && !strings.Contains(out, "keep=created") {
		t.Fatalf("after a cold restart the container is not kept:\n%s", out)
	}
}
