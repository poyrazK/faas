// adr: 022

package fcvm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	storagedriver "github.com/onebox-faas/faas/pkg/storage"
)

// Compile-time proof the production VMM satisfies the interface the Manager uses.
var _ VMM = (*JailerVMM)(nil)

func TestConsoleShowsGuestHaltedReadsTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vm-build.console")
	if err := os.WriteFile(path, []byte(strings.Repeat("noise\n", 2000)+"reboot: System halted\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if !consoleShowsGuestHalted(path) {
		t.Fatal("expected terminal guest halt marker")
	}
	if err := os.WriteFile(path, []byte("guest still running\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if consoleShowsGuestHalted(path) {
		t.Fatal("did not expect halt marker")
	}
}

// spec: §6.1 — an admitted cold boot owns the full scheduler boot budget;
// Firecracker's config FIFO handoff must not add a shorter hidden deadline.
func TestWriteConfigFIFOUsesCallerBurstDeadline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "firecracker-config.fifo")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}

	type readResult struct {
		body []byte
		err  error
	}
	read := make(chan readResult, 1)
	go func() {
		// Open after the injected fallback has elapsed. A caller-supplied boot
		// deadline must continue to govern this admitted burst handoff.
		time.Sleep(75 * time.Millisecond)
		f, err := os.Open(path)
		if err != nil {
			read <- readResult{err: err}
			return
		}
		defer f.Close()
		body, err := io.ReadAll(f)
		read <- readResult{body: body, err: err}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	want := []byte(`{"boot-source":{}}`)
	if err := writeConfigFIFOWithFallback(ctx, path, want, nil, 20*time.Millisecond); err != nil {
		t.Fatalf("write config with caller deadline: %v", err)
	}
	result := <-read
	if result.err != nil {
		t.Fatal(result.err)
	}
	if !bytes.Equal(result.body, want) {
		t.Fatalf("config body = %q, want %q", result.body, want)
	}
}

// spec: §6.1 — callers without a scheduler deadline still fail boundedly
// when Firecracker exits before opening the config FIFO.
func TestWriteConfigFIFOBoundsBackgroundCaller(t *testing.T) {
	path := filepath.Join(t.TempDir(), "firecracker-config.fifo")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	err := writeConfigFIFOWithFallback(context.Background(), path, nil, nil, 25*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("write config without reader error = %v, want context deadline exceeded", err)
	}
}

func TestDestroyWaitForUsesConfiguredBuilderTimeout(t *testing.T) {
	v := NewJailerVMM(t.TempDir(), 0)
	v.destroyWait = time.Second
	if got, want := v.destroyWaitFor("/export", 1800), 2400*time.Second; got != want {
		t.Fatalf("destroy wait = %s, want %s", got, want)
	}
	if got, want := v.destroyWaitFor("/export", 0), time.Duration(api.BuildTimeoutSeconds+600)*time.Second; got != want {
		t.Fatalf("default destroy wait = %s, want %s", got, want)
	}
}

func TestReadyTimeoutForUsesPerAppOverride(t *testing.T) {
	defaultTimeout := 30 * time.Second
	tests := []struct {
		name     string
		deadline []int
		want     time.Duration
	}{
		{name: "legacy default", want: defaultTimeout},
		{name: "zero preserves default", deadline: []int{0}, want: defaultTimeout},
		{name: "negative preserves default", deadline: []int{-1}, want: defaultTimeout},
		{name: "override", deadline: []int{45}, want: 45 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := readyTimeoutFor(defaultTimeout, tt.deadline...); got != tt.want {
				t.Fatalf("ready timeout = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestLayerCloneTempPatternCarriesDurableInstanceID(t *testing.T) {
	const instanceID = "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa"
	if got, want := layerCloneTempPattern(instanceID), ".faas-layer-"+instanceID+"-*"; got != want {
		t.Fatalf("pattern = %q, want %q", got, want)
	}
	if got := layerCloneTempPattern("not-an-instance-id"); got != ".faas-layer-*" {
		t.Fatalf("invalid-id pattern = %q, want legacy safe fallback", got)
	}
}

func TestSnapshotTempPatternCarriesDurableInstanceID(t *testing.T) {
	const instanceID = "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa"
	if got, want := snapshotTempPattern(instanceID, ".mem"), "faas-snap-"+instanceID+"-*.mem"; got != want {
		t.Fatalf("pattern = %q, want %q", got, want)
	}
	if got := snapshotTempPattern("not-an-instance-id", ".bin"); got != "faas-snap-*.bin" {
		t.Fatalf("invalid-id pattern = %q, want legacy fallback", got)
	}
	// The read-only staging name ignores the per-instance temp name, so a
	// restore sees the same in-jail file name as before.
	if got := stableReadOnlyName("/srv/fc/base/faas-snap-"+instanceID+"-X.bin", "fallback.ext4"); got != "fallback.ext4" {
		t.Fatalf("stableReadOnlyName = %q", got)
	}
}

func TestNotReadyProblemUsesPerAppTimeout(t *testing.T) {
	v := &JailerVMM{readyTimeout: 30 * time.Second}
	p := v.notReadyProblem(Lease{Instance: "inst-1"}, "", 1, 45*time.Second)
	if !strings.Contains(p.Detail, "deadline=45s") {
		t.Fatalf("detail = %q, want per-app deadline", p.Detail)
	}
}

// The probe reaches the app through the host's :8080 forward, but the app
// was asked to listen on its own port; the failure names that port, in the
// "on :N got ECONNREFUSED" form the CLI reads.
func TestNotReadyProblemNamesTheAppPort(t *testing.T) {
	v := &JailerVMM{readyTimeout: 30 * time.Second}
	for _, tc := range []struct {
		lease Lease
		want  string
	}{
		{Lease{Instance: "i", AppPort: 3000}, "on :3000 got ECONNREFUSED"},
		{Lease{Instance: "i"}, "on :8080 got ECONNREFUSED"},
	} {
		if p := v.notReadyProblem(tc.lease, "", 2); !strings.Contains(p.Detail, tc.want) {
			t.Errorf("TCP detail = %q, want %q", p.Detail, tc.want)
		}
		p := v.healthcheckNotReadyProblem(tc.lease, "/healthz", readinessObservation{connRefused: 2}, time.Second)
		if !strings.Contains(p.Detail, "GET /healthz "+tc.want) {
			t.Errorf("HTTP detail = %q, want %q", p.Detail, tc.want)
		}
	}
}

func TestProvisionRewritesPathsIntoChroot(t *testing.T) {
	// provision hardlinks images into the chroot and rewrites config paths to
	// their in-chroot basenames — the jailed firecracker sees only these.
	root := t.TempDir()
	srcDir := t.TempDir()
	kernel := filepath.Join(srcDir, "vmlinux-6.1")
	base := filepath.Join(srcDir, "runner-node22.ext4")
	layer := filepath.Join(srcDir, "layer-1.ext4")
	for _, f := range []string{kernel, base, layer} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cfg := BuildColdBootConfig(ColdBootSpec{
		KernelKey: kernel, BaseKey: base, LayerKey: layer,
		VcpuCount: 2, MemSizeMiB: 128, Tap: "tap0",
	}, 0)

	v := NewJailerVMM(t.TempDir(), 0)
	out, err := v.provision(root, cfg, 20000, 20000)
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	if out.BootSource.KernelImagePath != "vmlinux-6.1" {
		t.Errorf("kernel path = %q, want in-chroot basename", out.BootSource.KernelImagePath)
	}
	if out.Drives[0].PathOnHost != "runner-node22.ext4" || out.Drives[1].PathOnHost != layerImageName {
		t.Errorf("drive paths not rewritten: %q, %q", out.Drives[0].PathOnHost, out.Drives[1].PathOnHost)
	}
	// Files must actually exist in the chroot root now.
	for _, name := range []string{"vmlinux-6.1", "runner-node22.ext4", layerImageName} {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Errorf("expected %s provisioned into chroot: %v", name, err)
		}
	}
	// The original config is untouched (we returned a copy).
	if cfg.BootSource.KernelImagePath != kernel {
		t.Error("provision mutated the input config")
	}
}

func TestProvisionUsesStableNamesForCachedReadOnlyArtifacts(t *testing.T) {
	dir := t.TempDir()
	cache := filepath.Join(dir, "cache")
	kernel := filepath.Join(cache, "c0", strings.Repeat("a", 62))
	base := filepath.Join(cache, "42", strings.Repeat("b", 62))
	layer := filepath.Join(dir, "layer.ext4")
	for path, body := range map[string]string{
		kernel: "kernel",
		base:   "base",
		layer:  "layer",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	root := filepath.Join(dir, "root")
	if err := os.MkdirAll(root, 0o750); err != nil {
		t.Fatal(err)
	}
	cfg := BuildColdBootConfig(ColdBootSpec{
		KernelKey: kernel, BaseKey: base, LayerKey: layer,
		VcpuCount: 2, MemSizeMiB: 128, Tap: "tap0",
	}, 0)
	out, err := NewJailerVMM(t.TempDir(), 0).provision(root, cfg, 20000, 20000)
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	if out.BootSource.KernelImagePath != kernelImageName {
		t.Errorf("kernel path = %q, want %q", out.BootSource.KernelImagePath, kernelImageName)
	}
	if out.Drives[0].PathOnHost != baseImageName {
		t.Errorf("base path = %q, want %q", out.Drives[0].PathOnHost, baseImageName)
	}
	for _, name := range []string{kernelImageName, baseImageName, layerImageName} {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Errorf("expected %s provisioned into chroot: %v", name, err)
		}
	}
}

func TestStageReadOnly_HardlinksAndWidensRead(t *testing.T) {
	// A 0600 source must end up readable by other (o+r) after staging, and share
	// the source inode (hardlink) — we never copy or chown a shared read-only file.
	dir := t.TempDir()
	src := filepath.Join(dir, "base.ext4")
	if err := os.WriteFile(src, []byte("base"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "root")
	if err := os.MkdirAll(root, 0o750); err != nil {
		t.Fatal(err)
	}
	name, err := stageReadOnly(root, src)
	if err != nil {
		t.Fatalf("stageReadOnly: %v", err)
	}
	dst := filepath.Join(root, name)
	a, _ := os.Stat(src)
	b, _ := os.Stat(dst)
	if !os.SameFile(a, b) {
		t.Error("stageReadOnly should hardlink the shared source, not copy it")
	}
	if b.Mode().Perm()&0o004 == 0 {
		t.Errorf("staged read-only file mode %v is not other-readable", b.Mode().Perm())
	}
}

func TestStageWritable_CopiesPrivateAndUnlinksFromSource(t *testing.T) {
	// The writable drive must be an independent copy (never the shared inode) so a
	// guest write can't corrupt the source under a concurrent instance.
	dir := t.TempDir()
	src := filepath.Join(dir, "layer.ext4")
	if err := os.WriteFile(src, []byte("layer"), 0o644); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "root")
	if err := os.MkdirAll(root, 0o750); err != nil {
		t.Fatal(err)
	}
	name, err := stageWritable(root, src, 20000, 20000)
	if err != nil {
		t.Fatalf("stageWritable: %v", err)
	}
	dst := filepath.Join(root, name)
	a, _ := os.Stat(src)
	b, _ := os.Stat(dst)
	if os.SameFile(a, b) {
		t.Error("stageWritable must copy — the writable drive must not alias the source inode")
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != "layer" {
		t.Fatalf("copied content = %q err=%v", got, err)
	}
	if b.Mode().Perm() != 0o600 {
		t.Errorf("writable drive mode = %v, want 0600", b.Mode().Perm())
	}
}

func TestStageEphemeralWritableHardLinksSource(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "builder.ext4")
	if err := os.WriteFile(src, []byte("builder scratch"), 0o644); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "root")
	if err := os.MkdirAll(root, 0o750); err != nil {
		t.Fatal(err)
	}
	name, err := stageEphemeralWritableAs(root, src, layerImageName, 20000, 20000)
	if err != nil {
		t.Fatalf("stageEphemeralWritableAs: %v", err)
	}
	srcStat := mustStatT(t, src).Sys().(*syscall.Stat_t)
	dstStat := mustStatT(t, filepath.Join(root, name)).Sys().(*syscall.Stat_t)
	if srcStat.Ino != dstStat.Ino {
		t.Fatalf("ephemeral writable inode = %d, source inode = %d; want hard link", dstStat.Ino, srcStat.Ino)
	}
}

func mustStatT(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func TestStageWritable_ReplacesHardlinkedSibling(t *testing.T) {
	// M0 points drive0 and drive1 at the same image: the read-only drive hardlinks
	// it in first, then the writable drive must break that link and copy — not
	// truncate the source through the shared inode.
	dir := t.TempDir()
	src := filepath.Join(dir, "busybox.ext4")
	if err := os.WriteFile(src, []byte("busybox-image"), 0o644); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "root")
	if err := os.MkdirAll(root, 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := stageReadOnly(root, src); err != nil { // drive0 hardlinks it in
		t.Fatalf("stageReadOnly: %v", err)
	}
	if _, err := stageWritable(root, src, 20000, 20000); err != nil { // drive1 copies
		t.Fatalf("stageWritable: %v", err)
	}
	// The source must be intact (not truncated) and the staged copy independent.
	got, err := os.ReadFile(src)
	if err != nil || string(got) != "busybox-image" {
		t.Fatalf("source corrupted after writable staging: got %q err=%v", got, err)
	}
	a, _ := os.Stat(src)
	b, _ := os.Stat(filepath.Join(root, layerImageName))
	if os.SameFile(a, b) {
		t.Error("writable staging left the chroot file aliased to the source inode")
	}
}

func TestCopyFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	dst := filepath.Join(dir, "sub", "dst")
	if err := os.WriteFile(src, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(src, dst); err != nil {
		t.Fatalf("copyFile: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != "hello" {
		t.Fatalf("copied content = %q, err=%v", got, err)
	}
}

// TestMoveTreeMovesRealTreeAndDropsSymlinks — moveTree exports untrusted
// builder output as root. Real directories and regular files keep their
// layout and modes; a symlink is dropped rather than recreated, because a
// recreated link hands builderd a path into the host.
func TestMoveTreeMovesRealTreeAndDropsSymlinks(t *testing.T) {
	src := t.TempDir()
	dst := filepath.Join(t.TempDir(), "out")
	if err := os.MkdirAll(filepath.Join(src, "usr", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "usr", "bin", "node"), []byte("node"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(src, "usr", "bin", "node"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("usr/bin", filepath.Join(src, "bin")); err != nil {
		t.Fatal(err)
	}

	if err := moveTree(src, dst, 0); err != nil {
		t.Fatalf("moveTree: %v", err)
	}
	info, err := os.Stat(filepath.Join(dst, "usr", "bin", "node"))
	if err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("usr/bin/node = %v err=%v, want a 0755 regular file", info, err)
	}
	if _, err := os.Lstat(filepath.Join(dst, "bin")); !os.IsNotExist(err) {
		t.Fatalf("bin symlink recreated in the export (err=%v); want it dropped", err)
	}
}

func TestLinkInto_Hardlink(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "mem.bin")
	if err := os.WriteFile(src, []byte("contents"), 0o644); err != nil {
		t.Fatal(err)
	}
	dstDir := filepath.Join(dir, "dest")
	if err := os.MkdirAll(dstDir, 0o750); err != nil {
		t.Fatal(err)
	}
	name, err := linkInto(dstDir, src)
	if err != nil {
		t.Fatalf("linkInto: %v", err)
	}
	if name != "mem.bin" {
		t.Errorf("returned name = %q, want mem.bin", name)
	}
	a, _ := os.Stat(src)
	b, _ := os.Stat(filepath.Join(dstDir, "mem.bin"))
	if !os.SameFile(a, b) {
		t.Error("expected hardlink (same inode)")
	}
}

func TestLinkInto_OverwritesExisting(t *testing.T) {
	// If dst already exists, linkInto must remove it before hardlinking.
	dir := t.TempDir()
	src := filepath.Join(dir, "f")
	if err := os.WriteFile(src, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	dstDir := filepath.Join(dir, "dst")
	if err := os.MkdirAll(dstDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dstDir, "f"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	name, err := linkInto(dstDir, src)
	if err != nil {
		t.Fatalf("linkInto: %v", err)
	}
	if name != "f" {
		t.Errorf("name = %q", name)
	}
	got, err := os.ReadFile(filepath.Join(dstDir, "f"))
	if err != nil || string(got) != "new" {
		t.Errorf("after overwrite: got %q err=%v", got, err)
	}
}

func TestMoveOut_Rename(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "snap")
	if err := os.WriteFile(src, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "sub", "snap")
	size, err := moveOut(src, dst)
	if err != nil {
		t.Fatalf("moveOut: %v", err)
	}
	if size != int64(len("payload")) {
		t.Errorf("size = %d, want %d", size, len("payload"))
	}
	if _, err := os.Stat(src); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("src should be gone after moveOut, stat err=%v", err)
	}
}

func TestMoveOut_CrossDeviceFallback(t *testing.T) {
	// /tmp and the temp dir are usually the same fs, but we can simulate the
	// fallback by removing the parent of dst so MkdirAll has to create it
	// (rename should still work; this is the happy rename branch — the
	// cross-device fallback is exercised by integration tests).
	dir := t.TempDir()
	src := filepath.Join(dir, "snap")
	if err := os.WriteFile(src, []byte("xx"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "new", "snap")
	size, err := moveOut(src, dst)
	if err != nil || size != 2 {
		t.Fatalf("moveOut happy: size=%d err=%v", size, err)
	}
}

func TestPrepareLocalSnapshotPathMakesNestedDirsGroupWritable(t *testing.T) {
	root := t.TempDir()
	localPath := filepath.Join(root, "deployment", "captures", "capture", "mem")
	key := "snap/deployment/captures/capture/mem"
	if err := prepareLocalSnapshotPath(key, localPath); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{
		filepath.Join(root, "deployment"),
		filepath.Join(root, "deployment", "captures"),
		filepath.Join(root, "deployment", "captures", "capture"),
	} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o770 {
			t.Errorf("%s mode = %o, want 770", dir, info.Mode().Perm())
		}
	}
}

func TestChrootRoot_AndSocketPath(t *testing.T) {
	v := NewJailerVMM("/srv/fc/jail", 30*time.Second)
	got := v.chrootRoot("inst-1")
	if !strings.HasPrefix(got, "/srv/fc/jail") {
		t.Errorf("chrootRoot = %q, want under /srv/fc/jail", got)
	}
	if !strings.HasSuffix(got, "/root") {
		t.Errorf("chrootRoot = %q, want suffix /root", got)
	}
	sock := v.socketPath("inst-1")
	if !strings.HasSuffix(sock, APISockName) {
		t.Errorf("socketPath = %q, want suffix %q", sock, APISockName)
	}
	if !strings.Contains(sock, "inst-1") {
		t.Errorf("socketPath = %q, want contains inst-1", sock)
	}
}

func TestDetectFirecrackerVersion_MissingBinary(t *testing.T) {
	// Set PATH to an empty dir so the real firecracker binary is invisible.
	t.Setenv("PATH", t.TempDir())
	_, err := DetectFirecrackerVersion(context.Background())
	if err == nil {
		t.Fatal("DetectFirecrackerVersion should fail when binary missing")
	}
}

// stubFC is a tiny script that pretends to be firecracker and prints a
// fixed version line. Used when the real binary is unavailable on CI.
func TestDetectFirecrackerVersion_WithStub(t *testing.T) {
	if _, err := exec.LookPath("firecracker"); err == nil {
		t.Skip("real firecracker present; stub test not needed")
	}
	binDir := t.TempDir()
	stub := filepath.Join(binDir, "firecracker")
	script := "#!/bin/sh\necho 'Firecracker v9.9.9-rc1'\n"
	if err := os.WriteFile(stub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
	v, err := DetectFirecrackerVersion(context.Background())
	if err != nil {
		t.Fatalf("DetectFirecrackerVersion: %v", err)
	}
	if v != "9.9.9-rc1" {
		t.Errorf("version = %q, want 9.9.9-rc1", v)
	}
}

// --- apiCall / apiPut / apiPatch / fcClient -------------------------------
//
// We exercise the production wire format (HTTP over a unix socket) by binding
// an httptest server to the same kind of socket the real jailer creates. The
// VMM's fcClient() honors its `unix://...` socket path; we pretend the
// "firecracker" server is listening there. This is the cheapest way to cover
// the request-marshal, status-code, body-error, and connection-failure
// branches of apiCall without KVM.

// bindTestSocket spins up an httptest.Server whose listener is re-bound to a
// real unix socket at `sockPath`. Returns the server and a cleanup. We do
// this so the VMM's http.Transport (which dials `unix sockPath`) succeeds.
//
// macOS sun_path is 104 bytes; we keep the sock path short via a /tmp symlink
// to the real t.TempDir (mirrors the unixsock_test.go pattern).
func bindTestSocket(t *testing.T, sockPath string, handler http.Handler) *httptest.Server {
	t.Helper()
	// httptest.NewUnstartedServer + Listener swapping.
	ts := httptest.NewUnstartedServer(handler)

	// Build a unix listener on the desired path.
	_ = os.Remove(sockPath)
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o750); err != nil {
		t.Fatalf("mkdir sock dir: %v", err)
	}
	l, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix %s: %v", sockPath, err)
	}
	ts.Listener.Close() // discard the TCP listener
	ts.Listener = l
	ts.Start()
	t.Cleanup(ts.Close)
	return ts
}

// shortBase returns a chrootBase whose absolute path is short enough for
// sockaddr_un.sun_path on macOS (104 byte limit). We symlink
// /tmp/fcvm-<test>-<idx> to t.TempDir() so the JailerVMM's chrootRoot + sock
// path fits inside sun_path.
func shortBase(t *testing.T) string {
	t.Helper()
	real := t.TempDir()
	short := fmt.Sprintf("/tmp/fcvms-%s", t.Name())
	// Sanitize — t.Name() may contain '/' in subtests.
	short = strings.ReplaceAll(short, "/", "-")
	if err := os.Symlink(real, short); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(short) })
	return short
}

// TestAPICall_Success drives apiCall against a server that returns 204 No
// Content — the canonical "happy" branch for /vm PATCH and /snapshot/load
// PUT. Verifies the JSON body is well-formed and the path lands on the
// server side.
func TestAPICall_Success(t *testing.T) {
	base := shortBase(t)
	inst := "is"
	v := NewJailerVMM(base, time.Second)
	sock := v.socketPath(inst)

	var gotPath, gotMethod, gotCT string
	var gotBody map[string]any
	srv := bindTestSocket(t, sock, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotMethod = r.Method
		gotCT = r.Header.Get("Content-Type")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusNoContent)
	}))

	if err := v.apiPut(context.Background(), inst, "/vm/instance-action", map[string]any{"action_type": "SendCtrlAltDel"}); err != nil {
		t.Fatalf("apiPut: %v", err)
	}
	if gotMethod != http.MethodPut {
		t.Errorf("method = %q, want PUT", gotMethod)
	}
	if gotPath != "/vm/instance-action" {
		t.Errorf("path = %q", gotPath)
	}
	if gotCT != "application/json" {
		t.Errorf("content-type = %q", gotCT)
	}
	if gotBody["action_type"] != "SendCtrlAltDel" {
		t.Errorf("body = %v", gotBody)
	}

	// apiPatch should map to PATCH; verify the same path & verb split.
	if err := v.apiPatch(context.Background(), inst, "/vm", map[string]any{"state": "Paused"}); err != nil {
		t.Fatalf("apiPatch: %v", err)
	}
	if gotMethod != http.MethodPatch {
		t.Errorf("apiPatch method = %q, want PATCH", gotMethod)
	}
	if gotPath != "/vm" {
		t.Errorf("apiPatch path = %q", gotPath)
	}
	if gotBody["state"] != "Paused" {
		t.Errorf("apiPatch body = %v", gotBody)
	}
	// Sanity: the server was actually used.
	_ = srv
}

// TestAPICall_Non2xxReturnsFormattedError covers the branch that reads up to
// 4 KiB of the error body and formats method + path + status + body. This is
// the path /vm PATCH returns when, e.g., the VM isn't running.
func TestAPICall_Non2xxReturnsFormattedError(t *testing.T) {
	base := shortBase(t)
	inst := "ie"
	v := NewJailerVMM(base, time.Second)
	sock := v.socketPath(inst)
	bindTestSocket(t, sock, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":"instance-action invalid in current state"}`)
	}))

	err := v.apiPatch(context.Background(), inst, "/vm", nil)
	if err == nil {
		t.Fatal("expected error from non-2xx response")
	}
	for _, want := range []string{"PATCH", "/vm", "400 Bad Request", "instance-action invalid"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err.Error(), want)
		}
	}
}

// TestAPICall_BadJSON covers json.Marshal failing on a non-marshalable body
// (channels marshal-error). apiCall must short-circuit before hitting the
// network.
func TestAPICall_BadJSON(t *testing.T) {
	v := NewJailerVMM(t.TempDir(), time.Second)
	err := v.apiPut(context.Background(), "any", "/x", make(chan int))
	if err == nil {
		t.Fatal("expected json marshal error")
	}
	if !strings.Contains(err.Error(), "json") {
		t.Errorf("error %q does not look like a marshal failure", err.Error())
	}
}

// TestAPICall_ConnectionFailure covers the path where the socket doesn't
// exist (no server bound). The dial error must propagate, not be swallowed.
func TestAPICall_ConnectionFailure(t *testing.T) {
	base := t.TempDir()
	// Don't create the socket — every dial fails with ENOENT/ENOENT-like.
	v := NewJailerVMM(base, time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	err := v.apiPut(ctx, "nope", "/vm", nil)
	if err == nil {
		t.Fatal("expected dial error when socket missing")
	}
}

// TestAPICall_ContextCancellation covers ctx cancellation: the request must
// error out without hanging the test.
func TestAPICall_ContextCancellation(t *testing.T) {
	base := shortBase(t)
	inst := "ic"
	v := NewJailerVMM(base, time.Second)
	sock := v.socketPath(inst)
	bindTestSocket(t, sock, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Block until the client cancels, then return 200 — we just want to
		// verify apiCall honors context.
		<-r.Context().Done()
		w.WriteHeader(http.StatusOK)
	}))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := v.apiPut(ctx, inst, "/x", nil)
	if err == nil {
		t.Fatal("expected ctx cancellation to surface")
	}
}

// TestAPICall_NeverResendsAReceivedRequest: a request Firecracker received
// is not sent again when its answer never comes. Resending /snapshot/create
// after a client timeout made Firecracker rewrite a 2 GB memory file a
// hundred times over 17 minutes.
func TestAPICall_NeverResendsAReceivedRequest(t *testing.T) {
	base := shortBase(t)
	inst := "ir"
	v := NewJailerVMM(base, time.Second)
	var got atomic.Int32
	bindTestSocket(t, v.socketPath(inst), http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		got.Add(1)
		panic(http.ErrAbortHandler) // drop the connection without an answer
	}))
	if err := v.apiPut(context.Background(), inst, "/snapshot/create", map[string]any{"snapshot_type": "Full"}); err == nil {
		t.Fatal("a dropped request succeeded")
	}
	if n := got.Load(); n != 1 {
		t.Fatalf("Firecracker received the request %d times, want 1", n)
	}
}

// TestFcClientFor_SnapshotCallsWaitLonger: snapshot create and load get
// fcSnapshotAPITimeout on the cached client's transport; other calls keep
// the cached client.
func TestFcClientFor_SnapshotCallsWaitLonger(t *testing.T) {
	v := NewJailerVMM(t.TempDir(), time.Second)
	base := v.fcClient("i1")
	for _, path := range []string{"/snapshot/create", "/snapshot/load"} {
		c := v.fcClientFor("i1", path)
		if c.Timeout != fcSnapshotAPITimeout || c.Transport != base.Transport || base.Timeout != 10*time.Second {
			t.Errorf("%s: timeout %s, shared transport %v; cached client timeout %s", path, c.Timeout, c.Transport == base.Transport, base.Timeout)
		}
	}
	if c := v.fcClientFor("i1", "/vm"); c != base {
		t.Errorf("/vm got its own client")
	}
}

// TestFcClient_NoKeepAlives: the Firecracker client never reuses a
// connection, so a request can only fail to reach Firecracker at the dial,
// the one failure apiCallWithClient retries.
func TestFcClient_NoKeepAlives(t *testing.T) {
	v := NewJailerVMM(t.TempDir(), time.Second)
	tr, ok := v.fcClient("i1").Transport.(*http.Transport)
	if !ok || !tr.DisableKeepAlives {
		t.Fatalf("fcClient transport %T keeps connections alive", v.fcClient("i1").Transport)
	}
}

// TestFcClient_Caches verifies two fcClient calls for the same instance
// return the same pointer (so the http.Transport connection pool is reused).
func TestFcClient_Caches(t *testing.T) {
	v := NewJailerVMM(t.TempDir(), time.Second)
	a := v.fcClient("i1")
	b := v.fcClient("i1")
	if a != b {
		t.Errorf("fcClient not cached: %p vs %p", a, b)
	}
	c := v.fcClient("i2")
	if a == c {
		t.Errorf("fcClient leaked clients across instances: %p == %p", a, c)
	}
}

// TestCloseClient_DropsCached verifies Kill's seam actually evicts the cached
// client (so the next Boot of the same instance name gets a fresh client).
func TestCloseClient_DropsCached(t *testing.T) {
	v := NewJailerVMM(t.TempDir(), time.Second)
	a := v.fcClient("killme")
	v.closeClient("killme")
	b := v.fcClient("killme")
	if a == b {
		t.Errorf("closeClient did not evict: %p", a)
	}
	// Closing an instance that wasn't cached is a no-op.
	v.closeClient("never-existed")
}

// TestAPICall_ResponseBodyCloseIsBestEffort covers the success-with-body path:
// the server returns 200 + a payload (Firecracker does for /machine-config
// GET, but apiCall ignores the body). We assert no panic and no leaked FD by
// hammering the call a few times against a counting handler.
func TestAPICall_ResponseBodyCloseIsBestEffort(t *testing.T) {
	base := shortBase(t)
	inst := "ib"
	v := NewJailerVMM(base, time.Second)
	sock := v.socketPath(inst)
	var hits atomic.Int64
	bindTestSocket(t, sock, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"some":"payload"}`)
	}))

	for i := 0; i < 25; i++ {
		if err := v.apiPatch(context.Background(), inst, "/x", nil); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	if got := hits.Load(); got != 25 {
		t.Errorf("hits = %d, want 25", got)
	}
}

// TestAPICall_ErrorBodyTruncatedAt4KiB documents the "read at most 4096
// bytes of error body" contract — that's the cap so a chatty Firecracker
// can't blow up our log lines.
func TestAPICall_ErrorBodyTruncatedAt4KiB(t *testing.T) {
	base := shortBase(t)
	inst := "it"
	v := NewJailerVMM(base, time.Second)
	sock := v.socketPath(inst)
	huge := strings.Repeat("X", 8192)
	bindTestSocket(t, sock, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, huge)
	}))

	err := v.apiPut(context.Background(), inst, "/x", nil)
	if err == nil {
		t.Fatal("expected 500 error")
	}
	// The reported body must be ≤ 4 KiB plus the small prefix.
	if len(err.Error()) > 4200 {
		t.Errorf("error message %d bytes — body cap 4 KiB not honored", len(err.Error()))
	}
}

// --- Kill / mkChroot / waitReady (no-KVM) ---------------------------------

// TestKill_IdempotentWithoutProcess covers the no-jailer-running case: Kill
// must succeed and remove the chroot dir (creating it if absent is fine, but
// our impl expects it to exist OR to be safely absent).
func TestKill_IdempotentWithoutProcess(t *testing.T) {
	base := t.TempDir()
	inst := "kill-idemp"
	v := NewJailerVMM(base, time.Second)
	// Plant the chroot so we can verify RemoveAll took effect.
	root := filepath.Dir(v.chrootRoot(inst))
	if err := os.MkdirAll(root, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "marker"), []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}

	if err := v.Kill(context.Background(), Lease{Instance: inst, UID: 20000, GID: 20000}); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("chroot should be removed, stat err=%v", err)
	}
	// Second Kill is a no-op (no error).
	if err := v.Kill(context.Background(), Lease{Instance: inst}); err != nil {
		t.Errorf("second Kill: %v", err)
	}
}

// TestKill_RemovesCachedClient proves the cache eviction actually happens on
// the production path — see apiCall tests for the unit-level proof.
func TestKill_RemovesCachedClient(t *testing.T) {
	base := t.TempDir()
	v := NewJailerVMM(base, time.Second)
	_ = v.fcClient("kill-cache")
	v.Kill(context.Background(), Lease{Instance: "kill-cache"})
	v.mu.Lock()
	_, stillCached := v.clients["kill-cache"]
	v.mu.Unlock()
	if stillCached {
		t.Error("Kill did not evict cached http.Client")
	}
}

// TestMkChroot_CreatesDirectory exercises the helper directly — it's the
// foundation of Boot/Restore and we want it covered even if Boot itself
// isn't.
func TestMkChroot_CreatesDirectory(t *testing.T) {
	base := t.TempDir()
	v := NewJailerVMM(base, time.Second)
	root, err := v.mkChroot("new")
	if err != nil {
		t.Fatalf("mkChroot: %v", err)
	}
	if !strings.HasSuffix(root, filepath.Join("new", "root")) {
		t.Errorf("root = %q, want suffix new/root", root)
	}
	fi, err := os.Stat(root)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if !fi.IsDir() {
		t.Error("mkChroot result is not a directory")
	}
	// Second call is idempotent.
	if _, err := v.mkChroot("new"); err != nil {
		t.Errorf("mkChroot idempotent: %v", err)
	}
}

// TestMkChroot_BadBaseReturnsError covers mkChroot failing on a path under a
// file (not a dir). mkChroot first RemoveAll's any stale state (so jailer
// gets a fresh /dev/net/tun) then MkdirAll's the path; either step can be
// the one that fails here. Pin both wrappers explicitly — relaxing to just
// "chroot" would silently accept a future refactor that introduces an
// unrelated chroot-step before RemoveAll.
func TestMkChroot_BadBaseReturnsError(t *testing.T) {
	base := t.TempDir()
	v := NewJailerVMM(base, time.Second)
	// Plant a file at the path MkdirAll would need to be a directory.
	conflict := v.JailRoot()
	if err := os.WriteFile(conflict, []byte("not-a-dir"), 0o640); err != nil {
		t.Fatal(err)
	}
	_, err := v.mkChroot("anything")
	if err == nil {
		t.Fatal("expected mkChroot error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "wipe stale chroot") && !strings.Contains(msg, "mkdir chroot") {
		t.Errorf("error %q must wrap either 'wipe stale chroot' or 'mkdir chroot' (got %q)", msg, msg)
	}
}

// TestWaitReady_SucceedsOnListener verifies the readiness poller returns nil
// as soon as a TCP listener is reachable.
func TestWaitReady_SucceedsOnListener(t *testing.T) {
	// Pick a free port and listen; we never accept — DialTimeout succeeds
	// once the kernel hands us a SYN-ACK-shaped completion.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	host, port, err := net.SplitHostPort(l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	var p int
	if _, err := fmt.Sscanf(port, "%d", &p); err != nil {
		t.Fatal(err)
	}

	v := NewJailerVMM(t.TempDir(), 2*time.Second)
	lease := Lease{Instance: "ready", HostIP: netip.MustParseAddr(host), UID: 1, GID: 1}
	// waitReady dials "host:8080" — patch by overriding the port via a
	// re-implementation bound to the actual port. Easier: listen on :8080 if
	// free, else skip.
	_ = p
	if ln, err := net.Listen("tcp", "127.0.0.1:8080"); err == nil {
		defer ln.Close()
		lease = Lease{Instance: "ready", HostIP: netip.MustParseAddr("127.0.0.1"), UID: 1, GID: 1}
	}
	if err := v.waitReady(context.Background(), lease, ""); err != nil {
		t.Errorf("waitReady: %v", err)
	}
}

// TestWaitReady_TimesOut verifies the readiness budget fires when the
// listener never accepts (port 1 is reserved and refuses on Linux/macOS).
func TestWaitReady_TimesOut(t *testing.T) {
	v := NewJailerVMM(t.TempDir(), 150*time.Millisecond)
	// 192.0.2.1 is TEST-NET-1 (RFC 5737) — guaranteed unrouted, so Dial
	// fails fast and the loop must time out at readyTimeout.
	lease := Lease{Instance: "slow", HostIP: netip.MustParseAddr("192.0.2.1")}
	start := time.Now()
	err := v.waitReady(context.Background(), lease, "")
	if err == nil {
		t.Fatal("expected timeout")
	}
	if !strings.Contains(err.Error(), "not ready after") {
		t.Errorf("error %q missing 'not ready after'", err.Error())
	}
	if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
		t.Errorf("returned too fast (%s); budget should have been honored", elapsed)
	}
}

// TestWaitReady_ContextCanceled ensures cancellation surfaces rather than
// waiting out the full budget.
func TestWaitReady_ContextCanceled(t *testing.T) {
	v := NewJailerVMM(t.TempDir(), 5*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	lease := Lease{Instance: "x", HostIP: netip.MustParseAddr("192.0.2.1")}
	if err := v.waitReady(ctx, lease, ""); err == nil {
		t.Fatal("expected ctx error")
	}
}

// --- PR-D healthcheck probe tests (issue #460 / ADR-053, ADR-057) -------

// TestHealthcheckProbe drives the pure helper against an httptest.Server
// on an ephemeral port — keeps production waitReady's literal `:8080`
// out of the unit test path. The loop's retry-on-non-2xx semantics live
// in TestWaitReadyHTTP_SucceedsRetriesAndTimesOut below.
func TestHealthcheckProbe(t *testing.T) {
	tests := []struct {
		name       string
		handler    http.HandlerFunc
		path       string
		wantReady  bool
		wantErrSub string // empty = expect nil error
	}{
		{
			name:      "200 is ready",
			handler:   func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) },
			path:      "/healthz",
			wantReady: true,
		},
		{
			name:      "201 is ready (any 2xx)",
			handler:   func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) },
			path:      "/healthz",
			wantReady: true,
		},
		{
			name:      "299 is ready (boundary)",
			handler:   func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(299) },
			path:      "/healthz",
			wantReady: true,
		},
		{
			name:      "204 is ready (no body)",
			handler:   func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) },
			path:      "/healthz",
			wantReady: true,
		},
		{
			name:      "301 redirects and is NOT ready (3xx not in 2xx)",
			handler:   func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusMovedPermanently) },
			path:      "/healthz",
			wantReady: false,
		},
		{
			name:      "404 is NOT ready",
			handler:   func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) },
			path:      "/healthz",
			wantReady: false,
		},
		{
			name:      "500 retries (ADR-005: transient customer error must not wedge wake)",
			handler:   func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
			path:      "/healthz",
			wantReady: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(tt.handler)
			defer srv.Close()
			addr := strings.TrimPrefix(srv.URL, "http://")
			client := &http.Client{Timeout: 2 * time.Second}
			got, err := healthcheckProbe(context.Background(), client, addr, tt.path)
			if err != nil {
				t.Fatalf("unexpected transport error: %v", err)
			}
			if got != tt.wantReady {
				t.Errorf("ready=%v, want %v", got, tt.wantReady)
			}
		})
	}
}

// TestHealthcheckProbe_ContextCanceled: a canceled ctx produces an error
// (no request is even sent).
func TestHealthcheckProbe_ContextCanceled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	client := &http.Client{Timeout: 2 * time.Second}
	if _, err := healthcheckProbe(ctx, client, addr, "/healthz"); err == nil {
		t.Fatal("expected ctx error")
	}
}

// TestHealthcheckClient_LeavesNoConnectionInGuest pins that the readiness
// probe closes its connection. A keep-alive connection left open in the guest
// was reset by releaseInheritedConnections right after a restore's readiness
// wait, and the app (gunicorn gthread) logged ECONNABORTED on every wake.
func TestHealthcheckClient_LeavesNoConnectionInGuest(t *testing.T) {
	var open atomic.Int64
	var keepAliveAsked atomic.Bool
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !r.Close {
			keepAliveAsked.Store(true)
		}
		w.WriteHeader(http.StatusOK)
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			open.Add(1)
		case http.StateClosed, http.StateHijacked:
			open.Add(-1)
		}
	}
	srv.Start()
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	client := (*JailerVMM)(nil).healthcheckClient()
	for i := 0; i < 3; i++ {
		if ok, err := healthcheckProbe(context.Background(), client, addr, "/healthz"); !ok || err != nil {
			t.Fatalf("probe %d = (%v, %v), want ready", i, ok, err)
		}
	}
	if keepAliveAsked.Load() {
		t.Error("readiness probe asked the app to keep its connection open")
	}
	deadline := time.Now().Add(2 * time.Second)
	for open.Load() != 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := open.Load(); n != 0 {
		t.Fatalf("%d probe connection(s) still open in the guest after readiness; release would reset them", n)
	}
}

// TestHealthcheckProbe_ProbeHost (ADR-20261119140000): with a probe host the
// readiness GET still dials the guest address but names the app's public host
// and the scheme public traffic carries; without one it is the legacy probe.
func TestHealthcheckProbe_ProbeHost(t *testing.T) {
	type seen struct{ host, proto string }
	got := make(chan seen, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- seen{r.Host, r.Header.Get("X-Forwarded-Proto")}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	client := newHealthcheckClient()

	if ok, err := healthcheckProbe(withProbeHost(context.Background(), "my-site.gregale.dev"), client, addr, "/healthz"); !ok || err != nil {
		t.Fatalf("probe with host = (%v, %v)", ok, err)
	}
	if s := <-got; s.host != "my-site.gregale.dev" || s.proto != "https" {
		t.Fatalf("probe with host sent Host %q X-Forwarded-Proto %q, want my-site.gregale.dev and https", s.host, s.proto)
	}
	if ok, err := healthcheckProbe(withProbeHost(context.Background(), ""), client, addr, "/healthz"); !ok || err != nil {
		t.Fatalf("legacy probe = (%v, %v)", ok, err)
	}
	if s := <-got; s.host != addr || s.proto != "" {
		t.Fatalf("legacy probe sent Host %q X-Forwarded-Proto %q, want %q and none", s.host, s.proto, addr)
	}
}

// TestPrimeHTTP_ProbeHost: the init-snapshot prime burst names the same host
// as readiness, so an app that allow-lists its hosts is primed, not refused.
func TestPrimeHTTP_ProbeHost(t *testing.T) {
	var hosts sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hosts.Store(r.Host, true)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	rep := primeHTTP(withProbeHost(context.Background(), "my-site.gregale.dev"), addr, PrimeOptions{Path: "/healthz", Requests: 3, Budget: 2 * time.Second})
	if rep.OK != 3 {
		t.Fatalf("prime report %+v, want 3 OK", rep)
	}
	n := 0
	hosts.Range(func(k, _ any) bool {
		n++
		if k != "my-site.gregale.dev" {
			t.Errorf("prime GET sent Host %v", k)
		}
		return true
	})
	if n != 1 {
		t.Fatalf("prime GETs sent %d distinct hosts, want 1", n)
	}
}

// TestHealthcheckProbe_TransportError: an unrouted host (TEST-NET-1,
// RFC 5737) yields a transport error → (false, nil) per the helper's
// retry-friendly contract — the loop interprets that as "not ready yet".
func TestHealthcheckProbe_TransportError(t *testing.T) {
	addr := net.JoinHostPort("192.0.2.1", "8080")
	client := &http.Client{Timeout: 100 * time.Millisecond}
	got, err := healthcheckProbe(context.Background(), client, addr, "/healthz")
	if err != nil {
		t.Fatalf("transport error must surface as (false, nil), not err: %v", err)
	}
	if got {
		t.Error("transport error must yield ready=false")
	}
}

// TestHealthcheckProbe_RequestShape pins the on-the-wire shape the
// runner sees. ADR-057 §Decision 3 nails down: GET (not HEAD), exact
// path (verbatim from the dep override), empty body. A regression
// that flips to HEAD or rewrites the path trips here. Query-string
// is included as a table row because customers will want it for
// cache-busting / readiness-token gates; the server-side r.URL
// splits Path from RawQuery per RFC 3986.
func TestHealthcheckProbe_RequestShape(t *testing.T) {
	tests := []struct {
		name     string
		path     string
		wantPath string // server-side r.URL.Path
		wantRaw  string // server-side r.URL.RawQuery
	}{
		{"plain path", "/healthz", "/healthz", ""},
		{"nested path", "/ready/internal", "/ready/internal", ""},
		{"path with query", "/healthz?ready=1", "/healthz", "ready=1"},
		{"path with fragment (stdlib strips fragment before send)", "/healthz#anchor", "/healthz", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				gotMethod     string
				gotPath       string
				gotRawQuery   string
				gotBody       []byte
				gotAuthHeader string
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotMethod = r.Method
				gotPath = r.URL.Path
				gotRawQuery = r.URL.RawQuery
				b := make([]byte, 16)
				n, _ := r.Body.Read(b)
				gotBody = b[:n]
				gotAuthHeader = r.Header.Get("Authorization")
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()
			addr := strings.TrimPrefix(srv.URL, "http://")
			client := &http.Client{Timeout: 2 * time.Second}
			if _, err := healthcheckProbe(context.Background(), client, addr, tt.path); err != nil {
				t.Fatalf("probe: %v", err)
			}
			if gotMethod != http.MethodGet {
				t.Errorf("method=%q, want GET", gotMethod)
			}
			if gotPath != tt.wantPath {
				t.Errorf("path=%q, want %q", gotPath, tt.wantPath)
			}
			if gotRawQuery != tt.wantRaw {
				t.Errorf("RawQuery=%q, want %q", gotRawQuery, tt.wantRaw)
			}
			if len(gotBody) != 0 {
				t.Errorf("body=%q, want empty", gotBody)
			}
			if gotAuthHeader != "" {
				t.Errorf("probe sent Authorization=%q, want empty (probes are unauthenticated per ADR-057 §Security)", gotAuthHeader)
			}
		})
	}
}

// TestHealthcheckProbe_BodyDrained verifies the response body is
// drained (capped) before close so the cached transport can reuse
// the connection on the next probe. Without the drain, every probe
// at 200ms cadence opens a fresh socket under the cached client and
// TIME_WAIT accumulates. A handler that streams a 256 KiB body
// (well above the 64 KiB cap) must not OOM the host, and the
// transport must remain usable for the next probe.
func TestHealthcheckProbe_BodyDrained(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		// Stream a body well above the 64 KiB drain cap.
		w.Header().Set("Content-Length", "262144")
		w.WriteHeader(http.StatusOK)
		chunk := bytes.Repeat([]byte("x"), 4096)
		for i := 0; i < 64; i++ {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	client := &http.Client{Timeout: 5 * time.Second}
	for i := 0; i < 3; i++ {
		ok, err := healthcheckProbe(context.Background(), client, addr, "/healthz")
		if err != nil {
			t.Fatalf("probe %d: %v", i, err)
		}
		if !ok {
			t.Fatalf("probe %d: ready=false (status 200 expected ready)", i)
		}
	}
	if atomic.LoadInt32(&hits) != 3 {
		t.Errorf("hits=%d, want 3 (transport reuse implies the same handler answered each probe)", hits)
	}
}

// TestHealthcheckProbe_MalformedPath: a path without a leading slash
// is what the DTO validator (pkg/api/dto.go:323) rejects at deploy
// time. The helper has no DTO context of its own — but
// http.NewRequestWithContext rejects a path lacking a leading slash
// because it produces a relative URL against the host. Pin the
// behavior so a future refactor that lets a bare path through
// produces a (false, nil) (transport-friendly) instead of an
// undefined panic or a request to "http://host:porthealthz".
func TestHealthcheckProbe_MalformedPath(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	client := &http.Client{Timeout: 1 * time.Second}
	// "healthz" with no leading slash — Go's url.Parse rejects
	// this as "missing protocol scheme" against the absolute
	// host:port base.
	ok, err := healthcheckProbe(context.Background(), client, addr, "healthz")
	if err != nil {
		// NewRequestWithContext returned a parse error — that's
		// an exception to the (false, nil) contract, surfaced
		// directly. Document via this test.
		t.Logf("malformed path returned err=%v (acceptable — caller treats as not-ready)", err)
		return
	}
	if ok {
		t.Error("malformed path must NOT yield ready=true")
	}
	if atomic.LoadInt32(&hits) != 0 {
		t.Errorf("handler received %d hits; want 0 (malformed URL must not reach the server)", hits)
	}
}

// TestWaitReadyHTTP_SucceedsRetriesAndTimesOut walks the full waitReady
// HTTP loop (PR-D's load-bearing path) end-to-end. We can't use the
// real waitReady against a httptest.Server because it hard-codes :8080
// in net.JoinHostPort, so we run its loop body inline against a test
// server on an ephemeral port. This pins the retry-on-2xx-only
// semantics + deadline behaviour at the integration level.
func TestWaitReadyHTTP_SucceedsRetriesAndTimesOut(t *testing.T) {
	t.Run("succeeds on 200 within budget", func(t *testing.T) {
		var hits int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			atomic.AddInt32(&hits, 1)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		err := pollHealthcheck(ctx, srv.URL, "/healthz", 2*time.Second)
		if err != nil {
			t.Fatalf("wait: %v", err)
		}
		if atomic.LoadInt32(&hits) < 1 {
			t.Error("at least one probe must have hit the handler")
		}
	})
	t.Run("retries on 500 until deadline", func(t *testing.T) {
		var hits int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			atomic.AddInt32(&hits, 1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()
		err := pollHealthcheck(context.Background(), srv.URL, "/healthz", 400*time.Millisecond)
		if err == nil {
			t.Fatal("expected deadline, got nil")
		}
		if !strings.Contains(err.Error(), "not ready") || !strings.Contains(err.Error(), "/healthz") {
			t.Errorf("error %q must mention 'not ready' and the path", err.Error())
		}
		// 200ms cadence × ~400ms budget → 2 hits minimum (no lower-bound
		// assertion because timing in CI is non-deterministic).
		if atomic.LoadInt32(&hits) < 2 {
			t.Errorf("expected ≥2 probes on a 500-spamming server, got %d", hits)
		}
	})
	t.Run("ctx cancel short-circuits", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := pollHealthcheck(ctx, srv.URL, "/healthz", 5*time.Second)
		if err == nil {
			t.Fatal("expected ctx error")
		}
	})
}

// pollHealthcheck is a tiny replica of waitReady's PR-D loop, used by
// the integration test so we can point at any httptest.Server URL
// (waitReady itself is locked to :8080). Mirrors the production
// cadence: 200ms backoff, per-probe 2s client timeout, 2xx =
// ready, deadline = readyTimeout.
func pollHealthcheck(ctx context.Context, serverURL, path string, budget time.Duration) error {
	deadline := time.Now().Add(budget)
	addr := strings.TrimPrefix(serverURL, "http://")
	client := &http.Client{Timeout: 2 * time.Second}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("guest not ready (healthcheck %s) after %s", path, budget)
		}
		ok, err := healthcheckProbe(ctx, client, addr, path)
		if err == nil && ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// --- Boot / Restore / Snapshot (smoke) -----------------------------------

// TestBoot_MkChrootFailure covers Boot's first failure branch: mkChroot
// errors → Boot returns the wrapped error and the deferred Kill doesn't run
// (because the cmd was never started).
func TestBoot_MkChrootFailure(t *testing.T) {
	base := t.TempDir()
	v := NewJailerVMM(base, time.Second)
	conflict := v.JailRoot()
	if err := os.WriteFile(conflict, []byte("file"), 0o640); err != nil {
		t.Fatal(err)
	}
	err := v.Boot(context.Background(), Lease{Instance: "boot-fail", UID: 20000, GID: 20000}, VMConfig{}, "")
	if err == nil {
		t.Fatal("expected mkChroot failure")
	}
	// mkChroot now RemoveAll's the path first (to scrub stale jailer state
	// from a prior failed run) then MkdirAll's it. Either step can fail
	// on a non-empty parent. Pin both wrappers so the test catches a future
	// refactor that introduces an unrelated chroot-step before RemoveAll.
	msg := err.Error()
	if !strings.Contains(msg, "wipe stale chroot") && !strings.Contains(msg, "mkdir chroot") {
		t.Errorf("error %q must wrap either 'wipe stale chroot' or 'mkdir chroot'", msg)
	}
}

// TestRestore_MkChrootFailure mirrors Boot — same seam, different code path.
func TestRestore_MkChrootFailure(t *testing.T) {
	base := t.TempDir()
	v := NewJailerVMM(base, time.Second)
	conflict := v.JailRoot()
	if err := os.WriteFile(conflict, []byte("file"), 0o640); err != nil {
		t.Fatal(err)
	}
	err := v.Restore(context.Background(), Lease{Instance: "restore-fail"}, RestoreSpec{
		VMStatePath: "/nonexistent/vmstate",
		KernelKey:   "/nonexistent/kernel", BaseKey: "/nonexistent/base", LayerKey: "/nonexistent/layer",
	})
	if err == nil {
		t.Fatal("expected mkChroot failure")
	}
}

// TestKill_ChrootRemoveErrorFailsWhenBaseIsFile covers the only path that
// returns an error from Kill: RemoveAll fails because the base path isn't
// a directory.
func TestKill_ChrootRemoveErrorFailsWhenBaseIsFile(t *testing.T) {
	// Need chrootBase to be a regular file so RemoveAll(<base>/firecracker/x)
	// returns ENOTDIR. Put the file inside a temp dir.
	dir := t.TempDir()
	base := filepath.Join(dir, "iamafile")
	if err := os.WriteFile(base, []byte("not-a-dir"), 0o640); err != nil {
		t.Fatal(err)
	}
	v := NewJailerVMM(base, time.Second)
	err := v.Kill(context.Background(), Lease{Instance: "x"})
	if err == nil {
		t.Fatal("expected RemoveAll to fail")
	}
	if !strings.Contains(err.Error(), "remove chroot") {
		t.Errorf("error %q missing 'remove chroot'", err.Error())
	}
}

// ---- ADR-022 vsock + post-restore resume hook -----------------------

// TestGuestVsockCIDSkipsReserved pins the slot→CID derivation: every slot
// must produce a guest_cid that does NOT collide with the reserved kernel
// vsock addresses (0/1/2) and is unique per slot.
func TestGuestVsockCIDSkipsReserved(t *testing.T) {
	seen := map[uint32]bool{}
	for slot := 0; slot < 16; slot++ {
		cid := GuestVsockCID(slot)
		if cid < VsockCIDBase {
			t.Errorf("slot=%d -> cid=%d, must be >= VsockCIDBase=%d to skip reserved range", slot, cid, VsockCIDBase)
		}
		if seen[cid] {
			t.Errorf("slot=%d -> cid=%d collides with another slot", slot, cid)
		}
		seen[cid] = true
	}
	if got := GuestVsockCID(0); got != VsockCIDBase {
		t.Errorf("GuestVsockCID(0) = %d, want VsockCIDBase=%d", got, VsockCIDBase)
	}
	if got := GuestVsockCID(7); got != VsockCIDBase+7 {
		t.Errorf("GuestVsockCID(7) = %d, want %d", got, VsockCIDBase+7)
	}
}

// TestBuildColdBootConfigIncludesVsockDevice asserts the cold-boot config
// always attaches a vsock device whose guest_cid is slot-derived and whose
// UDS is the chroot-relative VsockUDSSocketName.
func TestBuildColdBootConfigIncludesVsockDevice(t *testing.T) {
	cfg := BuildColdBootConfig(validColdSpec(), 7)
	if cfg.VsockDevice == nil {
		t.Fatal("VsockDevice = nil, want attached (ADR-022)")
	}
	if cfg.VsockDevice.ID != VsockDeviceID {
		t.Errorf("VsockDevice.ID = %q, want %q", cfg.VsockDevice.ID, VsockDeviceID)
	}
	if cfg.VsockDevice.GuestCID != GuestVsockCID(7) {
		t.Errorf("VsockDevice.GuestCID = %d, want %d", cfg.VsockDevice.GuestCID, GuestVsockCID(7))
	}
	if cfg.VsockDevice.UDSSocket != VsockUDSSocketName {
		t.Errorf("VsockDevice.UDSSocket = %q, want %q", cfg.VsockDevice.UDSSocket, VsockUDSSocketName)
	}
}

// fakeVsockUDSServer pretends to be the Firecracker vsock UDS that
// TriggerResumeHook dials. It mirrors the FC host-initiated protocol:
// accept, expect "CONNECT <port>\n", reply "OK <hostside_port>\n",
// then read the resume-hook payload ([4 BE msg type][JSON body]) and
// write the 1-byte ack. The captured HostTimeUnixNano + entropy bytes flow
// through onHook so tests can assert wire formatting.
func fakeVsockUDSServer(t *testing.T, sockPath string, ack byte, onHook func(hostTimeUnixNano int64, entropy []byte) error) {
	t.Helper()
	l, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen %s: %v", sockPath, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	t.Cleanup(func() {
		cancel()
		_ = l.Close()
		<-done
	})
	go func() {
		defer close(done)
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			// A timed-out CONNECT can leave the first accepted socket closed
			// before its payload arrives. Model the guest's next accept rather
			// than stranding the host retry on a single-shot fake (ADR-348).
			stop := context.AfterFunc(ctx, func() { _ = c.Close() })
			handleFakeVsockHook(t, c, ack, onHook)
			stop()
		}
	}()
}

// shortChrootBase is the chroot root used by all unit tests that touch
// vsock / api unix sockets. macOS' sun_path is 104 bytes; t.TempDir()'s path
// plus "firecracker/<inst>/root/<sock>" already pushes past that on long
// test names. Using the TMPDIR-rooted short path keeps us under the limit on
// both Linux and darwin without losing isolation (each test calls
// os.MkdirAll + os.RemoveAll under its own subdir).
func shortChrootBase(t *testing.T, sub string) string {
	t.Helper()
	// /tmp/<pid>-<sub> keeps the path short and pid-unique for parallel tests.
	p := filepath.Join(os.TempDir(), fmt.Sprintf("fcvmt-%d-%s", os.Getpid(), sub))
	if err := os.RemoveAll(p); err != nil {
		t.Fatalf("clean %s: %v", p, err)
	}
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", p, err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(p) })
	return p
}

// TestTriggerResumeHookDialSuccess: when the UDS is listening and acks ok,
// TriggerResumeHook returns nil and the wire format is correct.
func TestTriggerResumeHookDialSuccess(t *testing.T) {
	chrootBase := shortChrootBase(t, "dialok")
	instance := "iA"
	// Path must mirror v.chrootRoot(iA) = <base>/<fcName>/<inst>/root.
	// macOS' sun_path is 104 bytes; chrootBase + /f/iA/root/vsock.sock
	// stays under it because chrootBase is TMPDIR-rooted and shortChrootBase
	// is pid-unique.
	root := filepath.Join(chrootBase, "f", instance, "root")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(root, VsockUDSSocketName)

	var seenNano int64
	var seenEntropy []byte
	var firstEntropy []byte
	var callCount int32
	// fakeVsockUDSServer's accept loop is single-shot. For the back-to-back
	// dials below (assertion: every dial sends fresh entropy), spin up a
	// persistent loop instead. We do that inline so the test doesn't need
	// a new helper.
	l, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen %s: %v", sockPath, err)
	}
	t.Cleanup(func() { _ = l.Close() })
	// mu guards seenNano / seenEntropy / firstEntropy against concurrent
	// writes from the per-connection goroutines. Without it, go test -race
	// flags the back-to-back test (a previous version of this test relied
	// on the callCount atomic for ordering but read byte slices with no
	// happens-before edge).
	var mu sync.Mutex
	go func() {
		for i := 0; i < 2; i++ {
			c, aErr := l.Accept()
			if aErr != nil {
				return
			}
			idx := i
			go handleFakeVsockHook(t, c, ackOK, func(nano int64, entropy []byte) error {
				atomic.AddInt32(&callCount, 1)
				mu.Lock()
				seenNano = nano
				seenEntropy = entropy
				if idx == 0 {
					firstEntropy = append([]byte(nil), entropy...)
				}
				mu.Unlock()
				return nil
			})
		}
	}()

	v := &JailerVMM{chrootBase: chrootBase, fcName: "f"}
	lease := Lease{Instance: instance, Slot: 7}
	const wantNano = int64(1700000000123456789)
	if err := v.TriggerResumeHook(context.Background(), lease, wantNano); err != nil {
		t.Fatalf("TriggerResumeHook: %v", err)
	}
	if err := v.TriggerResumeHook(context.Background(), lease, wantNano); err != nil {
		t.Fatalf("TriggerResumeHook (second): %v", err)
	}
	// Wait for both goroutines to finish recording.
	deadline := time.Now().Add(2 * time.Second)
	for atomic.LoadInt32(&callCount) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if atomic.LoadInt32(&callCount) != 2 {
		t.Fatalf("hook invocations = %d, want 2", callCount)
	}
	mu.Lock()
	recordedNano := seenNano
	recordedEntropy := append([]byte(nil), seenEntropy...)
	recordedFirst := append([]byte(nil), firstEntropy...)
	mu.Unlock()
	if recordedNano != wantNano {
		t.Errorf("hook saw hostTimeUnixNano=%d, want %d", recordedNano, wantNano)
	}
	if len(recordedEntropy) != resumeHookEntropyBytes {
		t.Errorf("hook saw entropy of %d bytes, want %d (host must ship exactly resumeHookEntropyBytes)", len(recordedEntropy), resumeHookEntropyBytes)
	}
	// Spec §11 V6 guarantee: every dial sends FRESH entropy. Two back-to-back
	// triggers with the same lease MUST yield different bytes (crypto/rand is
	// the only source — no caching, no slot-derivation, no deterministic seed).
	if len(recordedFirst) != resumeHookEntropyBytes {
		t.Fatalf("first entropy = %d bytes, want %d", len(recordedFirst), resumeHookEntropyBytes)
	}
	if bytes.Equal(recordedFirst, recordedEntropy) {
		t.Errorf("two back-to-back dials sent identical entropy; V6 acceptance would fail (host must use crypto/rand, not a fixed seed)")
	}
}

// handleFakeVsockHook drives one connection through the CONNECT-port handshake
// + length-prefixed resume payload + ack roundtrip. Extracted so the
// back-to-back test can spin up a multi-shot listener without a new helper.
func handleFakeVsockHook(t *testing.T, c net.Conn, ack byte, onHook func(hostTimeUnixNano int64, entropy []byte) error) {
	t.Helper()
	defer func() { _ = c.Close() }()
	connectBuf := make([]byte, 0, 32)
	readByte := make([]byte, 1)
	for {
		if _, err := c.Read(readByte); err != nil {
			_, _ = c.Write([]byte{1})
			return
		}
		connectBuf = append(connectBuf, readByte[0])
		if readByte[0] == '\n' {
			break
		}
		if len(connectBuf) > 32 {
			_, _ = c.Write([]byte{1})
			return
		}
	}
	if !strings.HasPrefix(string(connectBuf), "CONNECT ") {
		_, _ = c.Write([]byte{1})
		return
	}
	if _, err := c.Write([]byte("OK 1073741824\n")); err != nil {
		return
	}
	var hdr [8]byte
	if _, err := io.ReadFull(c, hdr[:]); err != nil {
		_, _ = c.Write([]byte{1})
		return
	}
	bodyLen := binary.BigEndian.Uint32(hdr[4:8])
	body := make([]byte, bodyLen)
	if _, err := io.ReadFull(c, body); err != nil {
		_, _ = c.Write([]byte{1})
		return
	}
	var payload struct {
		Nano     int64  `json:"hostTimeUnixNano"`
		EntropyB string `json:"entropy"`
	}
	_ = json.Unmarshal(body, &payload)
	var entropy []byte
	if payload.EntropyB != "" {
		entropy, _ = base64.StdEncoding.DecodeString(payload.EntropyB)
	}
	if onHook != nil {
		if err := onHook(payload.Nano, entropy); err != nil {
			_, _ = c.Write([]byte{1})
			return
		}
	}
	_, _ = c.Write(fakeGuestAckFrame(ack))
}

const ackOK = byte(0)

// fakeGuestAckFrame models a current guest-init: an OK ack is followed by
// the ADR-687 userspace reseed capability byte.
func fakeGuestAckFrame(ack byte) []byte {
	if ack == ackOK {
		return []byte{ack, resumeCapUserspaceReseed}
	}
	return []byte{ack}
}

// TestTriggerResumeHookRefusesGuestWithoutReseedBarrier: a guest-init that
// predates ADR-687 acks OK and closes. Its processes may replay the
// snapshot's random state, so the restore must be refused (the manager then
// cold-boots) and the resume must not be re-sent by the transport retry.
func TestTriggerResumeHookRefusesGuestWithoutReseedBarrier(t *testing.T) {
	chrootBase := shortChrootBase(t, "nocap")
	instance := "iA"
	root := filepath.Join(chrootBase, "f", instance, "root")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", filepath.Join(root, VsockUDSSocketName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	var resumes int32
	go func() {
		for {
			c, aErr := l.Accept()
			if aErr != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				handleFakeVsockHook(t, &oneByteAckConn{Conn: c}, ackOK, func(int64, []byte) error {
					atomic.AddInt32(&resumes, 1)
					return nil
				})
			}(c)
		}
	}()

	v := &JailerVMM{chrootBase: chrootBase, fcName: "f"}
	err = v.TriggerResumeHook(context.Background(), Lease{Instance: instance}, 1)
	if !errors.Is(err, ErrGuestLacksRestoreReseed) {
		t.Fatalf("err = %v, want ErrGuestLacksRestoreReseed", err)
	}
	if got := atomic.LoadInt32(&resumes); got != 1 {
		t.Fatalf("resume request sent %d times, want 1 (no transport retry)", got)
	}
}

// oneByteAckConn drops everything after the first byte of the final ack
// frame, which is what a pre-ADR-687 guest-init writes.
type oneByteAckConn struct {
	net.Conn
}

func (c *oneByteAckConn) Write(p []byte) (int, error) {
	if len(p) == 2 && p[1] == resumeCapUserspaceReseed {
		_, err := c.Conn.Write(p[:1])
		return len(p), err
	}
	return c.Conn.Write(p)
}

// TestResumeHookBodyCapCoversEntropy pins the relationship between
// resumeHookEntropyBytes and resumeHookMaxBodyBytes. The cap is the
// CodeQL go/allocation-size-overflow guard — a future bump to either
// constant must keep `base64.StdEncoding.EncodedLen(entropy) + JSON
// envelope overhead` strictly below the cap, or the make() in
// TriggerResumeHook will allocate a negative-length slice and panic.
// This test catches a future bump that breaks the invariant.
func TestResumeHookBodyCapCoversEntropy(t *testing.T) {
	const envelopeSlack = 128 // JSON keys + punctuation + future expansion
	maxEncoded := base64.StdEncoding.EncodedLen(resumeHookEntropyBytes)
	if maxEncoded+envelopeSlack >= resumeHookMaxBodyBytes {
		t.Errorf("entropy cap too close to body cap: entropy encodes to %d bytes + %d envelope slack >= %d (cap); bump resumeHookMaxBodyBytes first",
			maxEncoded, envelopeSlack, resumeHookMaxBodyBytes)
	}
	if resumeHookMaxBodyBytes > 1<<20 {
		t.Errorf("body cap %d looks too large (> 1 MiB); check the design", resumeHookMaxBodyBytes)
	}
}

// TestTriggerResumeHookDialTimeout: when no UDS is listening,
// TriggerResumeHook returns within resumeHookDialDeadline with a wrapped
// "dial vsock uds" error.
func TestTriggerResumeHookDialTimeout(t *testing.T) {
	chrootBase := shortChrootBase(t, "dialto")
	instance := "iA"
	root := filepath.Join(chrootBase, "f", instance, "root")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	// No fakeVsockUDSServer — the file just doesn't exist.

	v := &JailerVMM{chrootBase: chrootBase, fcName: "f"}
	lease := Lease{Instance: instance, Slot: 0}
	ctx, cancel := context.WithTimeout(context.Background(), resumeHookDialDeadline+time.Second)
	defer cancel()
	err := v.TriggerResumeHook(ctx, lease, 1)
	if err == nil {
		t.Fatal("expected dial-timeout error, got nil")
	}
	if !strings.Contains(err.Error(), "dial vsock uds") {
		t.Errorf("error %q missing 'dial vsock uds'", err.Error())
	}
}

// TestTriggerResumeHookAckPropagatesError: when the listener acks non-zero,
// TriggerResumeHook returns "resume hook failed (ack=N)".
func TestTriggerResumeHookAckPropagatesError(t *testing.T) {
	chrootBase := shortChrootBase(t, "ackerr")
	instance := "iA"
	root := filepath.Join(chrootBase, "f", instance, "root")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(root, VsockUDSSocketName)
	fakeVsockUDSServer(t, sockPath, 1, nil) // nack

	v := &JailerVMM{chrootBase: chrootBase, fcName: "f"}
	lease := Lease{Instance: instance, Slot: 0}
	err := v.TriggerResumeHook(context.Background(), lease, 1)
	if err == nil {
		t.Fatal("expected nack error, got nil")
	}
	if !strings.Contains(err.Error(), "ack=1") {
		t.Errorf("error %q missing 'ack=1'", err.Error())
	}
}

func TestTriggerResumeHookAfterRestoreFailure(t *testing.T) {
	chrootBase := shortChrootBase(t, "apphook")
	instance := "iA"
	root := filepath.Join(chrootBase, "f", instance, "root")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeVsockUDSServer(t, filepath.Join(root, VsockUDSSocketName), resumeHookAckAfterRestore, nil)
	v := &JailerVMM{chrootBase: chrootBase, fcName: "f"}
	err := v.TriggerResumeHook(context.Background(), Lease{Instance: instance, Slot: 0}, 1)
	if err == nil || !strings.Contains(err.Error(), "application after_restore failed (ack=13)") {
		t.Fatalf("resume error = %v", err)
	}
	if !errors.Is(err, ErrAfterRestoreHook) {
		t.Fatalf("resume error %v does not retain after_restore identity", err)
	}
	if reason := ClassifyWakeError(err, WakeContext{}); reason != WakeReasonAfterRestoreFailed {
		t.Fatalf("wake reason = %q, want %q", reason, WakeReasonAfterRestoreFailed)
	}
}

// The fake guest must accept a fresh connection when an earlier CONNECT
// succeeded but the host closed before sending its resume payload (ADR-348).
func TestFakeVsockUDSServerReconnectAfterDroppedHandshake(t *testing.T) {
	base := shortChrootBase(t, "ack-reconnect")
	root := filepath.Join(base, "f", "iA", "root")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(root, VsockUDSSocketName)
	fakeVsockUDSServer(t, socket, resumeHookAckAfterRestore, nil)
	first, err := net.DialTimeout("unix", socket, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_ = first.SetDeadline(time.Now().Add(time.Second))
	if _, err := first.Write([]byte("CONNECT 1024\n")); err != nil {
		_ = first.Close()
		t.Fatal(err)
	}
	ack, err := readConnectAck(first)
	_ = first.Close()
	if err != nil || ack != "OK" {
		t.Fatalf("initial CONNECT = %q, %v", ack, err)
	}
	v := &JailerVMM{chrootBase: base, fcName: "f"}
	if err := v.TriggerResumeHook(t.Context(), Lease{Instance: "iA", Slot: 0}, 1); !errors.Is(err, ErrAfterRestoreHook) {
		t.Fatalf("reconnected resume error = %v", err)
	}
}

// TestTriggerResumeHookContextCancel: a cancelled ctx surfaces immediately
// instead of burning the dial budget.
func TestTriggerResumeHookContextCancel(t *testing.T) {
	chrootBase := shortChrootBase(t, "ctxcan")
	instance := "iA"
	root := filepath.Join(chrootBase, "f", instance, "root")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	// No fakeVsockUDSServer — would block until the deadline.

	v := &JailerVMM{chrootBase: chrootBase, fcName: "f"}
	lease := Lease{Instance: instance, Slot: 0}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := v.TriggerResumeHook(ctx, lease, 1)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
}

// TestTriggerResumeHookGuardsRejectsBadInput covers the defense-in-depth
// guards added after the M8 PR-A review: a nil receiver, an empty
// instance, or an unconfigured chroot base must fail closed with a clear
// error rather than dialing a malformed UDS path and returning ENOENT.
func TestTriggerResumeHookGuardsRejectsBadInput(t *testing.T) {
	cases := []struct {
		name    string
		vmm     *JailerVMM
		lease   Lease
		wantSub string
	}{
		{
			name:    "nil receiver",
			vmm:     nil,
			lease:   Lease{Instance: "i", Slot: 0},
			wantSub: "nil receiver",
		},
		{
			name:    "empty instance",
			vmm:     &JailerVMM{chrootBase: "/tmp", fcName: "f"},
			lease:   Lease{Instance: "", Slot: 0},
			wantSub: "empty instance",
		},
		{
			name:    "empty chroot base",
			vmm:     &JailerVMM{chrootBase: "", fcName: "f"},
			lease:   Lease{Instance: "i", Slot: 0},
			wantSub: "chrootBase not configured",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.vmm.TriggerResumeHook(context.Background(), tc.lease, 1)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantSub)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.wantSub)
			}
		})
	}
}

// TestBootAttachesVsockDeviceViaConfigFile verifies that the vsock device is
// configured via the config-file JSON (top-level `vsock:` field), NOT via a
// post-start PUT /vsock call. FC's /vsock endpoint is pre-boot only and
// rejects post-start requests with 400 "operation is not supported after
// starting the microVM" — the config-file path is the only legal way to
// attach a vsock device.
//
// ADR-022.
func TestBootAttachesVsockDeviceViaConfigFile(t *testing.T) {
	cfg := BuildColdBootConfig(validColdSpec(), 7)

	if cfg.VsockDevice == nil {
		t.Fatal("VsockDevice = nil, want attached (ADR-022)")
	}

	// Marshal to JSON exactly like Boot() does and confirm the top-level
	// "vsock" key carries the right shape.
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal VMConfig: %v", err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal VMConfig: %v", err)
	}
	vsockRaw, ok := raw["vsock"]
	if !ok {
		t.Fatalf("VMConfig JSON missing top-level `vsock` key; got keys: %v", keysOf(raw))
	}
	var vsock struct {
		GuestCID  uint32 `json:"guest_cid"`
		UDSSocket string `json:"uds_path"`
	}
	if err := json.Unmarshal(vsockRaw, &vsock); err != nil {
		t.Fatalf("unmarshal vsock: %v (raw=%s)", err, vsockRaw)
	}
	if vsock.GuestCID != GuestVsockCID(7) {
		t.Errorf("vsock.guest_cid = %d, want %d", vsock.GuestCID, GuestVsockCID(7))
	}
	if vsock.UDSSocket != VsockUDSSocketName {
		t.Errorf("vsock.uds_path = %q, want %q", vsock.UDSSocket, VsockUDSSocketName)
	}
}

func keysOf(m map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

// TestBootRestoresWake_DoesNotInvokeResumeHookOnColdBoot is in
// manager_test.go — it lives next to seedApp and the engine wiring.
var _ = "TestBootRestoresWake_DoesNotInvokeResumeHookOnColdBoot lives in manager_test.go"

// --- #96 / ADR-025 axis 2 (PR #116): materialize-from-storage tests ----
//
// These three tests pin the StorageBackend contract the cold-boot leg
// (BootColdBoot) and restore leg (Restore) depend on: every key the
// caller writes into RestoreSpec / ColdBootSpec is resolved through
// the configured StorageBackend before being handed to the chroot
// staging layer. They use the same LocalStorageBackend imaged +
// vmmd already wire up in production (pkg/storage/local.go) against
// a t.TempDir() root — no mocks, no fake backends, so the test
// exercises the same code path the daemon does on the box.
//
// The tests don't actually start Firecracker (no /dev/kvm in CI
// unit-test mode). They assert the materialize-via-storage seam in
// isolation: the tmp file is created, has the expected bytes, and is
// tracked for cleanup so the next Kill sweeps it.

// TestRestore_MaterializesBaseViaStorage pins the base-rootfs leg
// of the StorageBackend seam: a key written into RestoreSpec.BaseKey
// resolves to a vmmd-allocated tmp file whose contents equal what the
// backend returned for that key. The legacy host-path shortcut (read
// directly from disk) would skip StorageBackend entirely — the
// materialize tmp-write IS the surface that proves the OCI backend
// will work on a remote vmmd.
func TestRestore_MaterializesBaseViaStorage(t *testing.T) {
	ctx := context.Background()
	backend, root := newLocalBackendWithFixture(t)

	v := NewJailerVMM(t.TempDir(), 30*time.Second).WithStorage(backend)
	const baseKey = "base/runtime-node22.ext4"
	expected := mustBackendBytes(t, backend, baseKey)

	tmp, err := v.materializeFromStorage(ctx, "i-base", baseKey)
	if err != nil {
		t.Fatalf("materializeFromStorage(%q): %v", baseKey, err)
	}
	if tmp == "" {
		t.Fatal("materialize returned empty tmp path; expected the local backend to map the key to a tmp staging file")
	}
	got, err := os.ReadFile(tmp)
	if err != nil {
		t.Fatalf("read materialised tmp %q: %v", tmp, err)
	}
	if !bytes.Equal(got, expected) {
		t.Errorf("materialised bytes mismatch: got %d bytes, want %d (the tmp file must round-trip what Storage.Get returned)", len(got), len(expected))
	}
	// Cleanup: Kill is the production path that sweeps materialisedTmp.
	// Asserting on its result here would couple to the kill semantics;
	// instead, exercise sweepMaterialised directly so the test is
	// focused on the storage seam.
	if err := v.sweepMaterialised("i-base"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Errorf("sweepMaterialised did not remove tmp %q: stat err=%v (trackMaterialised/sweepMaterialised must keep tmp files accounted for)", tmp, err)
	}
	// Sanity: the underlying storage root is untouched. Sweep
	// removes the tmp, not the canonical file.
	if _, err := os.Stat(root); err != nil {
		t.Errorf("storage root went missing during sweep: %v", err)
	}
}

// TestRestore_MaterializesLayerViaStorage pins the per-app layer leg
// — same contract as base but for the writeable drive1. The writeable
// staging path (stageWritable) chowns the file to the jailer uid/gid;
// that's exercised end-to-end by the metal suite (the unit path
// can't start the jailer). The test asserts only that the
// StorageBackend seam delivers the bytes.
func TestRestore_MaterializesLayerViaStorage(t *testing.T) {
	ctx := context.Background()
	backend, _ := newLocalBackendWithFixture(t)

	v := NewJailerVMM(t.TempDir(), 30*time.Second).WithStorage(backend)
	const layerKey = "apps/slug-abc/dep-1.ext4"
	expected := mustBackendBytes(t, backend, layerKey)

	tmp, err := v.materializeFromStorage(ctx, "i-layer", layerKey)
	if err != nil {
		t.Fatalf("materializeFromStorage(%q): %v", layerKey, err)
	}
	if tmp == "" {
		t.Fatal("materialize returned empty tmp path for layer key")
	}
	got, err := os.ReadFile(tmp)
	if err != nil {
		t.Fatalf("read materialised layer tmp %q: %v", tmp, err)
	}
	if !bytes.Equal(got, expected) {
		t.Errorf("layer materialised bytes mismatch: got %d bytes, want %d", len(got), len(expected))
	}
}

// TestRestoreMemSource_OCIUsesStorageKey pins the multi-box restore seam.
// The memory blob must come from StorageKey even when OCI mode is enabled;
// falling back to VMStatePath makes Firecracker try to use the vmstate JSON
// as its memory file and fail before the guest can boot.
func TestRestoreMemSource_OCIUsesStorageKey(t *testing.T) {
	t.Setenv("FAAS_STORAGE_BACKEND", "oci")
	ctx := context.Background()
	backend, root := newLocalBackendWithFixture(t)
	const memKey = "snap/dep-1/mem"
	mem := []byte("snapshot-memory")
	if err := backend.Put(ctx, memKey, bytes.NewReader(mem)); err != nil {
		t.Fatalf("seed snapshot memory: %v", err)
	}

	v := NewJailerVMM(t.TempDir(), 30*time.Second).WithStorage(backend)
	legacyPath := filepath.Join(root, "snap", "dep-1", "vmstate")
	gotPath, timing, err := v.resolveRestoreBlob(ctx, "i-oci", "mem", memKey, legacyPath)
	if err != nil {
		t.Fatalf("resolveRestoreBlob(mem): %v", err)
	}
	got, err := os.ReadFile(gotPath)
	if err != nil {
		t.Fatalf("read resolved memory %q: %v", gotPath, err)
	}
	if !bytes.Equal(got, mem) {
		t.Fatalf("resolved memory = %q, want %q", got, mem)
	}
	if gotPath == legacyPath {
		t.Fatal("resolveRestoreBlob used the legacy vmstate path instead of StorageKey")
	}
	// Attribution: this backend resolves a local path, so the bytes were NOT
	// streamed. Pinning the local branch here is what makes the materialized
	// branch below meaningful — a source label that reported the same value
	// either way would be worse than no label.
	if timing.Artifact != "mem" {
		t.Errorf("artifact = %q, want \"mem\"", timing.Artifact)
	}
	if timing.Source != "backend_local" {
		t.Errorf("source = %q, want \"backend_local\" — this backend resolves a local path", timing.Source)
	}
	if timing.Bytes != int64(len(mem)) {
		t.Errorf("bytes = %d, want %d", timing.Bytes, len(mem))
	}
	if err := v.sweepMaterialised("i-oci"); err != nil {
		t.Fatal(err)
	}
}

// TestBoot_MaterializesKernelViaStorage pins the cold-boot leg
// specifically (BootColdBoot): a kernel key written into
// ColdBootSpec.KernelKey resolves through StorageBackend before
// BuildColdBootConfig sees it. Without this, OCI-backed vmmd would
// try to boot a vmlinux that only exists on the wire — a silent
// regression that would only surface at first wake on a non-local
// backend.
//
// The test invokes materializeFromStorage directly (same call
// BootColdBoot makes for each of the three keys) and verifies the
// produced VMConfig's BootSource.KernelImagePath is the tmp path,
// not the key string.
func TestBoot_MaterializesKernelViaStorage(t *testing.T) {
	ctx := context.Background()
	backend, _ := newLocalBackendWithFixture(t)

	v := NewJailerVMM(t.TempDir(), 30*time.Second).WithStorage(backend)
	const kernelKey = "kernel/1.10.0"
	expected := mustBackendBytes(t, backend, kernelKey)

	tmp, err := v.materializeFromStorage(ctx, "i-kernel", kernelKey)
	if err != nil {
		t.Fatalf("materializeFromStorage(%q): %v", kernelKey, err)
	}
	if tmp == "" {
		t.Fatal("materialize returned empty tmp path for kernel key")
	}
	// Now feed the resolved path into BuildColdBootConfig the way
	// BootColdBoot does after materialising every key. The point of
	// the seam: BuildColdBootConfig's KernelImagePath is a host
	// path, never the key. BootColdBoot is what flips the key into
	// the host path.
	spec := ColdBootSpec{
		KernelKey: tmp, // resolved by materialize above
		BaseKey:   "/dev/null",
		LayerKey:  "/dev/null",
		VcpuCount: 2, MemSizeMiB: 128, Tap: "tap0",
	}
	cfg := BuildColdBootConfig(spec, 0)
	if cfg.BootSource.KernelImagePath != tmp {
		t.Errorf("KernelImagePath = %q, want %q (BootColdBoot must hand BuildColdBootConfig the resolved path, not the key)", cfg.BootSource.KernelImagePath, tmp)
	}
	// And the kernel bytes round-trip.
	got, err := os.ReadFile(cfg.BootSource.KernelImagePath)
	if err != nil {
		t.Fatalf("read kernel image: %v", err)
	}
	if !bytes.Equal(got, expected) {
		t.Errorf("kernel bytes mismatch: got %d bytes, want %d", len(got), len(expected))
	}
}

// newLocalBackendWithFixture builds a real LocalStorageBackend rooted
// at a t.TempDir() and seeds the three keys (kernel + base + layer)
// the materialize tests resolve. The fixture bytes are deterministic
// so the round-trip checks don't need golden files.
func newLocalBackendWithFixture(t *testing.T) (storagedriver.StorageBackend, string) {
	t.Helper()
	dir := t.TempDir()
	be, err := storagedriver.NewLocalStorageBackend(dir)
	if err != nil {
		t.Fatalf("NewLocalStorageBackend: %v", err)
	}
	seed := map[string][]byte{
		"kernel/1.10.0":            []byte("FAAS-VMLINUX-1.10.0"),
		"base/runtime-node22.ext4": []byte("FAAS-BASE-NODE22"),
		"apps/slug-abc/dep-1.ext4": []byte("FAAS-LAYER-APP"),
	}
	for k, b := range seed {
		if err := be.Put(context.Background(), k, bytes.NewReader(b)); err != nil {
			t.Fatalf("seed Put %q: %v", k, err)
		}
	}
	return be, dir
}

// mustBackendBytes reads what Storage.Get returns for a key. If the
// caller asserts equality with the tmp file's contents, the two must
// agree byte-for-byte — this helper makes the "what the backend
// returned" anchor explicit.
func mustBackendBytes(t *testing.T, be storagedriver.StorageBackend, key string) []byte {
	t.Helper()
	rc, err := be.Get(context.Background(), key)
	if err != nil {
		t.Fatalf("backend Get %q: %v", key, err)
	}
	defer func() { _ = rc.Close() }()
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read backend %q: %v", key, err)
	}
	return b
}

// TestIsConnRefusedErr pins the kernel-error classification that
// the error-explanations cluster relies on for app_not_listening.
// ECONNREFUSED on TCP dial = "no listener" (the canonical signal).
// Other transient errors (timeout, host unreachable, network
// unreachable) are deliberately excluded — classifying them as
// app_not_listening would mislead the customer into debugging
// their bind address when the real problem is a broken netns or
// host firewall.
func TestIsConnRefusedErr(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil is not refused", nil, false},
		{"plain refused string", errors.New("dial tcp 10.100.0.2:8080: connect: connection refused"), true},
		{"timeout is not refused", errors.New("dial tcp 10.100.0.2:8080: i/o timeout"), false},
		{"host unreachable is not refused", errors.New("dial tcp 10.100.0.2:8080: connect: no route to host"), false},
		{"network unreachable is not refused", errors.New("dial tcp 10.100.0.2:8080: connect: network is unreachable"), false},
		{"unrelated error is not refused", errors.New("dial tcp 10.100.0.2:8080: socket: too many open files"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isConnRefusedErr(tc.err); got != tc.want {
				t.Errorf("isConnRefusedErr(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

// TestNotReadyProblem_ConnRefusedLocksAppNotListening pins the
// classification rule for the deadline-expired TCP probe path.
// When every probe hit ECONNREFUSED, the typed Problem must carry
// CodeAppNotListening (the catalog row in pkg/whycopy renders the
// hint/why/fix prose). When no probes hit ECONNREFUSED at all
// (e.g. every probe timed out), the typed Problem must carry
// CodeAppStartupTimeout — a different failure with a different
// remediation.
func TestNotReadyProblem_ConnRefusedLocksAppNotListening(t *testing.T) {
	v := &JailerVMM{readyTimeout: 35 * time.Second}
	l := Lease{Instance: "i-test"}

	p := v.notReadyProblem(l, "", 42)
	if p.Code != api.CodeAppNotListening {
		t.Errorf("connRefused=42: code = %q, want %q", p.Code, api.CodeAppNotListening)
	}
	if p.Status != 422 {
		t.Errorf("connRefused=42: status = %d, want 422", p.Status)
	}
	if !strings.Contains(p.Detail, "ECONNREFUSED") {
		t.Errorf("connRefused=42: detail should mention ECONNREFUSED, got %q", p.Detail)
	}
	if !strings.Contains(p.Detail, "startup_phase=handler_boot") {
		t.Errorf("connRefused=42: detail should identify handler boot, got %q", p.Detail)
	}

	p2 := v.notReadyProblem(l, "", 0)
	if p2.Code != api.CodeAppStartupTimeout {
		t.Errorf("connRefused=0: code = %q, want %q (no ECONNREFUSED probes → app_startup_timeout, not app_not_listening)", p2.Code, api.CodeAppStartupTimeout)
	}
	if p2.Status != 422 {
		t.Errorf("connRefused=0: status = %d, want 422", p2.Status)
	}
	if !strings.Contains(p2.Detail, "startup_phase=guest_startup") {
		t.Errorf("connRefused=0: detail should identify guest startup, got %q", p2.Detail)
	}
}

func TestHealthcheckNotReadyProblemDistinguishesGuestAndHandler(t *testing.T) {
	v := &JailerVMM{}
	l := Lease{Instance: "i-health"}

	guest := v.healthcheckNotReadyProblem(l, "/healthz", readinessObservation{}, 35*time.Second)
	if guest.Code != api.CodeAppStartupTimeout || !strings.Contains(guest.Detail, "startup_phase=guest_startup") {
		t.Fatalf("guest problem = %+v", guest)
	}

	handler := v.healthcheckNotReadyProblem(l, "/healthz", readinessObservation{responses: 3, lastStatus: 503}, 35*time.Second)
	if handler.Code != api.CodeAppStartupTimeout || !strings.Contains(handler.Detail, "startup_phase=handler_healthcheck") {
		t.Fatalf("handler problem = %+v", handler)
	}
}

// TestWaitReady_AllConnRefusedReturnsAppNotListening exercises the
// waitReady loop's TCP-accept path against a TCP socket with no
// listener (the kernel reliably returns ECONNREFUSED). The
// deadline is set to 1s so the test runs in under 2s. Asserts the
// returned error is a *api.Problem with CodeAppNotListening and
// 422 status — the typed problem the schedd engine surfaces
// unchanged.
func TestWaitReady_AllConnRefusedReturnsAppNotListening(t *testing.T) {
	// Reserve a TCP port by binding then closing — the kernel
	// holds the port in TIME_WAIT briefly but reliably returns
	// ECONNREFUSED for a dial against an unused port on
	// 127.0.0.1. Using 127.0.0.1 + an ephemeral port keeps the
	// test self-contained (no netns, no guest VM, no KVM).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	host, _, _ := net.SplitHostPort(ln.Addr().String())
	ln.Close()
	addr := netip.AddrFrom4([4]byte{})
	if err := addr.UnmarshalText([]byte(host)); err != nil {
		t.Fatalf("parse host %q: %v", host, err)
	}

	v := &JailerVMM{
		readyTimeout: 250 * time.Millisecond,
		// events is nil — emitReadiness200 must tolerate it (the
		// "not ready" path doesn't emit).
	}
	l := Lease{Instance: "i-all-refused", HostIP: addr}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// waitReady hard-codes 8080 — we point the HostIP at a
	// loopback-shaped address with no listener on :8080 to
	// guarantee ECONNREFUSED on every dial.
	err = v.waitReady(ctx, l, "")
	if err == nil {
		t.Fatal("waitReady on port with no listener: expected non-nil error, got nil")
	}
	var p *api.Problem
	if !errors.As(err, &p) {
		t.Fatalf("waitReady error: not a *api.Problem, got %T: %v", err, err)
	}
	if p.Code != api.CodeAppNotListening {
		t.Errorf("waitReady on closed port: code = %q, want %q (the kernel's ECONNREFUSED on every probe must classify as app_not_listening)", p.Code, api.CodeAppNotListening)
	}
	if p.Status != 422 {
		t.Errorf("waitReady on closed port: status = %d, want 422", p.Status)
	}
}

// H4-21: an app that exited during startup left nothing listening, yet every
// refused readiness GET counted as an answer and the customer was told the
// guest "answered 348 readiness probes without a 2xx". A refused probe is
// not an answer.
func TestWaitReady_HealthcheckRefusedIsAppNotListening(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	host, _, _ := net.SplitHostPort(ln.Addr().String())
	_ = ln.Close()
	addr, err := netip.ParseAddr(host)
	if err != nil {
		t.Fatal(err)
	}
	v := &JailerVMM{readyTimeout: 250 * time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err = v.waitReady(ctx, Lease{Instance: "i-crashed", HostIP: addr}, "/healthz")
	var p *api.Problem
	if !errors.As(err, &p) || p.Code != api.CodeAppNotListening {
		t.Fatalf("waitReady against no listener = %v, want app_not_listening", err)
	}
	if strings.Contains(p.Detail, "answered") {
		t.Fatalf("refused probes reported as answers: %q", p.Detail)
	}
}

// A raw TCP echo service accepted every probe after it bound :5432, yet the
// wake failed "got ECONNREFUSED ... the app never listened": only the probes
// before the bind were counted (container qualification, 2026-10-26).
func TestHealthcheckNonHTTPReplyIsNotReportedAsNeverListened(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				buf := make([]byte, 512)
				n, _ := conn.Read(buf)
				_, _ = conn.Write(append([]byte("tcp-echo:"), buf[:n]...))
			}()
		}
	}()
	_, transportErr, probeErr := healthcheckProbeResult(context.Background(), &http.Client{Timeout: 2 * time.Second}, ln.Addr().String(), "/healthz")
	if probeErr != nil || !isNonHTTPReply(transportErr) {
		t.Fatalf("probe of a raw TCP echo = (%v, %v), want a non-HTTP reply", transportErr, probeErr)
	}
	p := (&JailerVMM{}).healthcheckNotReadyProblem(Lease{Instance: "i", AppPort: 5432}, "/healthz", readinessObservation{connRefused: 107, nonHTTP: 40}, 30*time.Second)
	if p.Code != api.CodeAppStartupTimeout || !strings.Contains(p.Detail, "GET /healthz on :5432 but answered without HTTP") || strings.Contains(p.Detail, "never listened") {
		t.Fatalf("problem = %+v", p)
	}
}

// #5709: a release whose /healthz answered 503 was refused as
// cold_boot_timeout. The watchdog stopped the guest before vmmd's readiness
// window ended, and the cut-short wait reported "context canceled".
func TestReadinessCutShortKeepsTheHealthcheckReason(t *testing.T) {
	v := &JailerVMM{}
	lease := Lease{Instance: "i-gate"}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	started := time.Now().Add(-16 * time.Second)
	for _, tc := range []struct {
		name     string
		ctx      context.Context
		seen     readinessObservation
		wantCode string
		wantText string
	}{
		{name: "stopped after 503s", ctx: cancelled, seen: readinessObservation{responses: 9, lastStatus: 503}, wantCode: api.CodeAppStartupTimeout, wantText: "last status 503) before 16s"},
		{name: "stopped after non-HTTP replies", ctx: cancelled, seen: readinessObservation{nonHTTP: 3}, wantCode: api.CodeAppStartupTimeout, wantText: "answered without HTTP"},
		{name: "stopped before any answer", ctx: cancelled},
		{name: "deadline", ctx: expired, seen: readinessObservation{connRefused: 4}, wantCode: api.CodeAppNotListening},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := v.readinessCutShort(tc.ctx, lease, "/healthz", tc.seen, 30*time.Second, started)
			var p *api.Problem
			if tc.wantCode == "" {
				if !errors.Is(err, context.Canceled) || errors.As(err, &p) {
					t.Fatalf("err = %v, want context.Canceled", err)
				}
				return
			}
			if !errors.As(err, &p) || p.Code != tc.wantCode || !strings.Contains(p.Detail, tc.wantText) {
				t.Fatalf("err = %v, want %s containing %q", err, tc.wantCode, tc.wantText)
			}
		})
	}
}

// The readiness window starts after the guest boots, so the caller's deadline
// can end first. waitReady answers before it rather than letting the caller
// time out without a reason (#5709).
func TestWaitReadyAnswersBeforeTheCallerDeadline(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	host, _, _ := net.SplitHostPort(ln.Addr().String())
	_ = ln.Close()
	addr, err := netip.ParseAddr(host)
	if err != nil {
		t.Fatal(err)
	}
	v := &JailerVMM{readyTimeout: 30 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 2*readinessAnswerMargin+500*time.Millisecond)
	defer cancel()
	err = v.waitReady(ctx, Lease{Instance: "i-slow", HostIP: addr}, "/healthz")
	var p *api.Problem
	if !errors.As(err, &p) || p.Code != api.CodeAppNotListening {
		t.Fatalf("waitReady = %v, want app_not_listening", err)
	}
	if ctx.Err() != nil {
		t.Fatal("waitReady answered only after the caller's deadline")
	}
}

func TestHealthcheckNotReadyProblemNamesTheLastStatus(t *testing.T) {
	p := (&JailerVMM{}).healthcheckNotReadyProblem(Lease{Instance: "i"}, "/healthz", readinessObservation{responses: 7, lastStatus: 503}, time.Second)
	if p.Code != api.CodeAppStartupTimeout || !strings.Contains(p.Detail, "last status 503") {
		t.Fatalf("problem = %+v", p)
	}
}
