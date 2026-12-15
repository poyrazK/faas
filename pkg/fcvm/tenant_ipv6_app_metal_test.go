//go:build metal

// adr: 20261213134629 §1, §3, §8 — with IPv6 on, an app VM (no static egress
// address) boots with the inner IPv6 link and reaches an IPv6 host from its
// per-VM address, and every restore of its snapshot keeps IPv6 and leaves
// from its own per-VM address, though each guest holds the same inner
// fd00:fa::2. The resolver hears each restored guest's IPv6 through the
// resume hook.
package fcvm

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/netns"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

// ipv6AppDial keeps dialing the stand-in IPv6 host from the app guest, before
// and after every snapshot restore.
// Each round also leaves the guest's view in /etc/faas/v6diag.txt, which
// the fixture's httpd serves, for a failed run.
const ipv6AppDial = "( while :; do { /bin/busybox id; /bin/busybox ip -6 addr; /bin/busybox ip -6 route; " +
	"/bin/busybox nc -w 2 " + ipv6MetalHost + " 443 </dev/null; echo nc rc=$?; } > /etc/faas/v6diag.new 2>&1; " +
	"/bin/busybox mv /etc/faas/v6diag.new /etc/faas/v6diag.txt; /bin/busybox sleep 1; done ) &\n"

// logIPv6AppDiag logs a guest's last dial round when the test failed.
func logIPv6AppDiag(t *testing.T, inst *Instance) {
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		c := &http.Client{Timeout: 5 * time.Second}
		resp, err := c.Get("http://" + inst.Lease.HostIP.String() + ":8080/etc/faas/v6diag.txt")
		if err != nil {
			t.Logf("%s: no guest diagnostics: %v", inst.Lease.Instance, err)
			return
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		t.Logf("%s guest view (HTTP %d):\n%s", inst.Lease.Instance, resp.StatusCode, body)
	})
}

func TestMetalTenantIPv6AppColdBootAndRestores(t *testing.T) {
	kernel, _, _ := metalImages(t)
	dir := t.TempDir()
	v6ShimExtra = ipv6AppDial
	t.Cleanup(func() { v6ShimExtra = "" })
	base, layer := filepath.Join(dir, "ipv6-app-base.ext4"), filepath.Join(dir, "ipv6-app-layer.ext4")
	if err := buildV6BaseExt4(base, repoRoot(t)); err != nil {
		t.Fatal(err)
	}
	if err := buildV6LayerExt4(layer); err != nil {
		t.Fatal(err)
	}
	snapshotRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(snapshotRoot, "snap"), 0o2770); err != nil {
		t.Fatal(err)
	}
	store, err := storage.NewLocalStorageBackend(snapshotRoot)
	if err != nil {
		t.Fatal(err)
	}
	m := withMetalFlatTenantCgroups(NewManager(wire.ExecRunner{}, newMetalVMM(t, 30*time.Second).WithStorage(store),
		Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), nil, nil)).WithTenantIPv6(true)
	withCgroupRootAt(t, "/sys/fs/cgroup")
	sources := prepareIPv6MetalHost(t, m)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	names := []string{"v6app-prime", "v6app-a", "v6app-b"}
	t.Cleanup(func() {
		for _, name := range names {
			_ = m.Destroy(context.Background(), name)
		}
	})

	const appID = "00000000-0000-4000-8000-0000000006a6"
	prime, err := m.ColdBoot(ctx, ColdBootRequest{
		AppID: appID, Instance: names[0], Plan: "hobby", BaseKey: base, LayerKey: layer, VcpuCount: 2, MemSizeMiB: 128,
	})
	if err != nil {
		t.Fatalf("cold boot: %v", err)
	}
	logIPv6AppDiag(t, prime)
	if !prime.Net.IPv6 {
		t.Fatal("the app's network has IPv6 off")
	}
	primeSrc := netns.TenantIPv6Addr(prime.Net.HostIP)
	sources.waitFor(t, primeSrc, 30*time.Second)
	t.Logf("cold-booted app reached %s from %s", ipv6MetalHost, primeSrc)

	snapDir := t.TempDir()
	snap := &Snapshot{
		FCVersion:         os.Getenv("FAAS_TEST_FC_VERSION"),
		StorageKey:        "snap/v6app/mem",
		VMStateStorageKey: "snap/v6app/vmstate",
		VMStatePath:       snapDir + "/vmstate",
	}
	if _, err := m.Park(ctx, names[0], SnapshotSpec{VMStatePath: snap.VMStatePath, StorageKey: snap.StorageKey, VMStateStorageKey: snap.VMStateStorageKey}); err != nil {
		t.Fatalf("park: %v", err)
	}

	// Two restores of one snapshot at once: same inner guest address,
	// different per-VM source addresses.
	restored := make([]*Instance, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i, name := range names[1:] {
		wg.Add(1)
		go func() {
			defer wg.Done()
			inst, err := m.Wake(ctx, WakeRequest{
				AppID: appID, Instance: name, Plan: "hobby", BaseKey: base, LayerKey: layer,
				VcpuCount: 2, MemSizeMiB: 128, Snapshot: snap,
			})
			switch {
			case err != nil:
				errs[i] = err
			case inst.Method != WakeRestore:
				errs[i] = fmt.Errorf("came up via %s, not a restore", inst.Method)
			default:
				restored[i] = inst
			}
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("restore %s: %v", names[i+1], err)
		}
	}
	srcs := map[string]bool{primeSrc.String(): true}
	for _, inst := range restored {
		logIPv6AppDiag(t, inst)
		if !inst.Net.IPv6 {
			t.Fatalf("%s: restored with IPv6 off", inst.Lease.Instance)
		}
		src := netns.TenantIPv6Addr(inst.Net.HostIP)
		if srcs[src.String()] {
			t.Fatalf("%s: source %s already used by another VM", inst.Lease.Instance, src)
		}
		srcs[src.String()] = true
		sources.waitFor(t, src, 30*time.Second)
		// The resume hook told the guest to keep IPv6 and it answered, so
		// the resolver gives this VM AAAA records (§8).
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			if id, ok := m.ResolveServiceCaller(inst.Net.HostIP); ok && id.IPv6 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: the resolver never heard the restored guest's IPv6", inst.Lease.Instance)
			}
		}
		t.Logf("restore %s reached %s from %s", inst.Lease.Instance, ipv6MetalHost, src)
	}
}
