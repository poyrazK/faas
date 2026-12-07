//go:build metal

package fcvm

import (
	"debug/elf"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/fcvm/logbuf"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

// A test executable neither implements vmmd's helper modes nor necessarily
// links statically. Use the same checkout's real vmmd, built by make test-metal.
func newMetalVMM(t *testing.T, timeout time.Duration) *JailerVMM {
	t.Helper()
	requireMetalFirecrackerVersion(t)
	path := os.Getenv("FAAS_TEST_VMMD_BINARY")
	if path == "" {
		t.Fatal("set FAAS_TEST_VMMD_BINARY to a static vmmd built from this checkout (make test-metal does this)")
	}
	f, err := elf.Open(path)
	if err != nil {
		t.Fatalf("open mount helper: %v", err)
	}
	defer f.Close()
	for _, prog := range f.Progs {
		if prog.Type == elf.PT_INTERP {
			t.Fatal("mount helper requires a dynamic loader; rebuild vmmd with CGO_ENABLED=0")
		}
	}
	// FAAS_TEST_JAIL_BASE puts the jails elsewhere, e.g. on a private tmpfs
	// as production's /srv/fc/jail is, on a host whose /srv/fc/jail is not.
	jailBase := JailChrootBase
	if b := os.Getenv("FAAS_TEST_JAIL_BASE"); b != "" {
		jailBase = b
	}
	v := NewJailerVMM(jailBase, timeout)
	v.mountHelperPath = path
	// adr: 907 — FAAS_TEST_FREE_PAGE_REPORTING=1 runs the metal suite with
	// the free-page-reporting balloon on every cold boot, as production
	// vmmd does on Firecracker 1.14+.
	v.freePageReporting = os.Getenv("FAAS_TEST_FREE_PAGE_REPORTING") == "1"
	// Acceptance hosts are small and shared: the production free-disk floor
	// would refuse sandbox sessions on one with under 20 GB free. The floor's
	// own test sets it.
	if err := v.SetSandboxMinFreeDiskGB(0); err != nil {
		t.Fatal(err)
	}
	// adr: 20261122132055 — FAAS_TEST_SANDBOX_DIFF=1 captures restored
	// sandbox sessions as merged diffs.
	v.WithSandboxDiffSnapshots(os.Getenv("FAAS_TEST_SANDBOX_DIFF") == "1", os.Getenv("FAAS_TEST_FC_VERSION"))
	// Retain rings before failure cleanup unregisters them; report the bounded
	// console tail when a metal test fails instead of losing the boot diagnosis.
	stop, stopped := make(chan struct{}), make(chan struct{})
	seen := make(map[*logbuf.Ring]string)
	go func() {
		defer close(stopped)
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				v.mu.Lock()
				for id, ring := range v.rings {
					seen[ring] = id
				}
				v.mu.Unlock()
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		<-stopped
		if t.Failed() {
			for ring, id := range seen {
				lines := ring.Snapshot(1)
				if len(lines) > 100 {
					lines = lines[len(lines)-100:]
				}
				for _, line := range lines {
					t.Logf("guest %s: %s", id, line.Line)
				}
			}
		}
	})
	return v
}

// NewAcceptanceManager exposes the real manager to external-package tests that
// also import builderd/imaged. Keeping this seam in _test.go avoids a production
// environment override for the privileged mount helper.
func NewAcceptanceManager(t *testing.T) *Manager {
	t.Helper()
	withCgroupRootAt(t, "/sys/fs/cgroup")
	storageRoot := os.Getenv("FAAS_METAL_ACCEPTANCE_ROOT")
	if storageRoot == "" {
		storageRoot = "/srv/fc"
	}
	if !filepath.IsAbs(storageRoot) {
		t.Fatal("FAAS_METAL_ACCEPTANCE_ROOT must be absolute")
	}
	backend, err := storage.NewLocalStorageBackend(filepath.Clean(storageRoot))
	if err != nil {
		t.Fatal(err)
	}
	v := newMetalVMM(t, 30*time.Second).WithStorage(backend)
	return withMetalFlatTenantCgroups(NewManager(wire.ExecRunner{}, v, Paths{Kernel: os.Getenv("FAAS_TEST_KERNEL")}, os.Getenv("FAAS_TEST_FC_VERSION"), nil, nil).WithCaptureRunner(wire.ExecRunner{}))
}
