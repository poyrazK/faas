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
	"net/netip"
	"os"
	"os/exec"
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
// Every fifth round also prints the guest's IPv6 view (links, routes,
// neighbours) to its console, which the test log carries, so a failed run
// shows the guest both before the snapshot and after a restore.
const ipv6AppDial = "( i=0; while :; do if [ $((i % 5)) -eq 0 ]; then /bin/busybox ip -6 addr; /bin/busybox ip -6 route; " +
	"/bin/busybox ip -6 neigh; /bin/busybox nc -w 2 " + ipv6MetalHost + " 443 </dev/null; echo v6diag round $i nc rc=$?; " +
	"else /bin/busybox nc -w 2 " + ipv6MetalHost + " 443 </dev/null >/dev/null 2>&1; fi; i=$((i+1)); /bin/busybox sleep 1; done ) &\n"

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
	if !prime.Net.IPv6 {
		t.Fatal("the app's network has IPv6 off")
	}
	primeSrc := netns.TenantIPv6Addr(prime.Net.HostIP)
	dumpIPv6AppNetns(t, prime)
	grantIPv6AppEgress(t, ctx, m, prime)
	sources.waitFor(t, primeSrc, 0, 30*time.Second)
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
	// A restore may take the parked VM's lease, and so its per-VM address:
	// count only connections made after the park.
	parked := sources.counts()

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
	srcs := map[string]bool{}
	for _, inst := range restored {
		if !inst.Net.IPv6 {
			t.Fatalf("%s: restored with IPv6 off", inst.Lease.Instance)
		}
		src := netns.TenantIPv6Addr(inst.Net.HostIP)
		dumpIPv6AppNetns(t, inst)
		if srcs[src.String()] {
			t.Fatalf("%s: source %s already used by the other restore", inst.Lease.Instance, src)
		}
		srcs[src.String()] = true
		// The resume hook told the guest to keep IPv6 and it answered, so
		// the resolver gives this VM AAAA records (§8).
		grantIPv6AppEgress(t, ctx, m, inst)
		// Well inside neighbour unreachability detection (~30 s): the guest's
		// cached gateway entry must still be right (netns.TapIPv6MAC).
		sources.waitFor(t, src, parked[src], 10*time.Second)
		t.Logf("restore %s reached %s from %s", inst.Lease.Instance, ipv6MetalHost, src)
	}
}

// grantIPv6AppEgress waits until the resolver hears the guest's IPv6 link
// (guest-init's stage line on a cold boot, the resume hook's answer on a
// restore; §8), then grants the stand-in host as a lookup would: app egress
// reaches only addresses the node resolver answered.
func grantIPv6AppEgress(t *testing.T, ctx context.Context, m *Manager, inst *Instance) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if id, ok := m.ResolveServiceCaller(inst.Net.HostIP); ok && id.IPv6 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: the resolver never heard the guest's IPv6", inst.Lease.Instance)
		}
	}
	owner := resolvedOwner(t, m, inst.Net.HostIP)
	if err := m.AllowResolvedEgressNamed(ctx, inst.Net.HostIP, owner, "v6.example.com", []netip.Addr{netip.MustParseAddr(ipv6MetalHost)}, time.Minute, 0); err != nil {
		t.Fatalf("%s: grant: %v", inst.Lease.Instance, err)
	}
}

// dumpIPv6AppNetns logs, for a failed run, the VM's namespace (IPv6 links,
// routes, nft rules with counters) and the host's way back to it.
func dumpIPv6AppNetns(t *testing.T, inst *Instance) {
	ns := inst.Net.Netns
	src := netns.TenantIPv6Addr(inst.Net.HostIP).String()
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		for _, args := range [][]string{
			{"ip", "netns", "exec", ns, "ip", "-6", "addr"},
			{"ip", "netns", "exec", ns, "ip", "-6", "route"},
			{"ip", "netns", "exec", ns, "sysctl", "net.ipv6.conf.all.forwarding"},
			{"ip", "netns", "exec", ns, "nft", "list", "ruleset"},
			{"ip", "netns", "exec", ns, "ip", "-6", "neigh"},
			{"ip", "netns", "exec", ns, "ip", "link", "show", "dev", "tap0"},
			{"ip", "netns", "exec", ns, "timeout", "4", "tcpdump", "-c", "12", "-enni", "tap0", "ip6"},
			{"ip", "-6", "route", "get", src},
			{"ip", "-6", "addr", "show", "dev", netns.TenantBridge},
			{"ip", "-6", "neigh", "show", "dev", netns.TenantBridge},
		} {
			out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
			t.Logf("%s: %v (err %v)\n%s", inst.Lease.Instance, args, err, out)
		}
	})
}
