//go:build metal

// adr: 20261218142233, as built slice 2 (files) — how fast a session's files are archived, which
// bounds what a tool call can return inside api.SandboxToolCallFilesSec.
package fcvm

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

// TestMetalSandboxArchiveBench archives directories from inside the guest,
// as vmmd does for workspace:persist, and discards the stream: the guest's
// tar and gzip and the vsock are timed, the artifact store's upload is not.
func TestMetalSandboxArchiveBench(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" || os.Getenv("FAAS_TEST_SANDBOX_BENCH") == "" {
		t.Skip("set FAAS_TEST_SANDBOX_BENCH, FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE")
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
	vmm := newMetalVMM(t, 120*time.Second).WithStorage(store)
	if err := vmm.SetSandboxMinFreeDiskGB(0); err != nil {
		t.Fatal(err)
	}
	m := NewManager(wire.ExecRunner{}, vmm, Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	layer := sandboxRootLayer(t)
	rate := func(bytes int64, took time.Duration) float64 { return float64(bytes) / (1 << 20) / took.Seconds() }

	const hostBytes = 256 << 20
	begun := time.Now()
	gz := gzip.NewWriter(io.MultiWriter(io.Discard, sha256.New()))
	if _, err := io.CopyN(gz, rand.Reader, hostBytes); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("host gzip of random data: %.0f MiB/s", rate(hostBytes, time.Since(begun)))

	const (
		random = `head -c "$((%SIZE% * 1048576))" /dev/urandom > data.bin`
		text   = `python3 -c '
import random
r = random.Random(1)
with open("rows.csv", "w") as f:
    left = %SIZE% << 20
    while left > 0:
        chunk = "".join("%d,user-%d,%.4f,%s\n" % (r.randrange(10**9), r.randrange(10**6), r.random(), r.choice(("ok", "failed", "queued"))) for _ in range(20000)) * 8
        left -= f.write(chunk[:left])
'`
		small = `python3 -c '
import os
for i in range(%SIZE% * 256):
    os.makedirs("d%d" % (i // 1000), exist_ok=True)
    with open("d%d/f%d" % (i // 1000, i), "wb") as f: f.write(os.urandom(4096))
'`
	)
	for _, shape := range []struct {
		vcpu  int
		cases []archiveBenchCase
	}{
		{1, []archiveBenchCase{{"random", random, 512}, {"random", random, 1536}, {"csv", text, 512}, {"4 KiB files", small, 128}}},
		{2, []archiveBenchCase{{"random", random, 512}, {"csv", text, 512}}},
	} {
		req := SandboxWakeRequest{Instance: "sbx-archive-" + string(rune('0'+shape.vcpu)), AccountID: "acct-sandbox", Plan: api.PlanPro,
			BaseKey: base, LayerKey: layer, VcpuCount: shape.vcpu, MemSizeMiB: 1024, CPUMillicores: shape.vcpu * 1000,
			Network: api.SandboxNetworkNone}
		req.SandboxID = req.Instance + "-session"
		if _, err := m.WakeSandbox(context.Background(), req); err != nil {
			t.Fatalf("wake: %v", err)
		}
		t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
		for _, c := range shape.cases {
			got, took := c.run(t, m, req)
			perSec := rate(*got.UnpackedBytes, took)
			t.Logf("%d vCPU, %s, %d MiB: %.1f s, %.0f MiB/s read, archive %d MiB, %d entries; %.1f GiB of files in %d s",
				shape.vcpu, c.name, *got.UnpackedBytes>>20, took.Seconds(), perSec, got.Bytes>>20, got.Entries,
				perSec*float64(api.SandboxToolCallFilesSec)/1024, api.SandboxToolCallFilesSec)
		}
		if err := m.Destroy(context.Background(), req.Instance); err != nil {
			t.Fatalf("destroy: %v", err)
		}
	}
}

type archiveBenchCase struct {
	name, script string
	mib          int
}

// run writes the case's files, drops the guest's page cache and archives
// them.
func (c archiveBenchCase) run(t *testing.T, m *Manager, req SandboxWakeRequest) (sandboxproto.ArchiveResult, time.Duration) {
	t.Helper()
	const dir = "/workspace/bench"
	exec := func(user, script string) {
		t.Helper()
		if out, code, err := tryExec(m, req.Instance, req.SandboxID, user, script); err != nil || code != 0 {
			t.Fatalf("%s %d MiB: %q exit %d err %v", c.name, c.mib, out, code, err)
		}
	}
	exec("user", "rm -rf "+dir+" && mkdir "+dir+" && cd "+dir+" && "+strings.ReplaceAll(c.script, "%SIZE%", strconv.Itoa(c.mib))+" && sync")
	exec("root", "echo 3 > /proc/sys/vm/drop_caches")
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(api.SandboxToolCallFilesSec)*time.Second)
	defer cancel()
	conn, err := m.DialSandboxSession(ctx, req.Instance, req.SandboxID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	var result sandboxproto.ArchiveResult
	begun := time.Now()
	if err := sandboxproto.Do(ctx, conn, sandboxproto.Request{Op: sandboxproto.OpArchiveCreate, Path: "bench",
		MaxBytes: 8 << 30, IncludeUnpackedBytes: true}, func(uint32, []byte) error { return nil }, &result); err != nil {
		t.Fatalf("archive %s: %v", c.name, err)
	}
	took := time.Since(begun)
	if result.UnpackedBytes == nil || *result.UnpackedBytes != int64(c.mib)<<20 {
		t.Fatalf("archive %s holds %v bytes, want %d MiB", c.name, result.UnpackedBytes, c.mib)
	}
	return result, took
}
