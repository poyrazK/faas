//go:build linux && metal

// adr: 476
package fcvm

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/fcvm/leakcheck"
	"github.com/onebox-faas/faas/pkg/netns"
	"github.com/onebox-faas/faas/pkg/wire"
	"golang.org/x/sys/unix"
)

func TestMetalResourceLinksReplacement(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root on dedicated Linux KVM")
	}
	for _, replacement := range []string{"dummy", "veth", "address", "rename"} {
		t.Run(replacement, func(t *testing.T) {
			m := newTestManager(wire.ExecRunner{}, &fakeVMM{})
			j := openTestResourceJournal(t, t.TempDir())
			if err := m.WithResourceJournal(j); err != nil {
				t.Fatal(err)
			}
			l := journalTestLease(idLive, 0)
			if err := j.begin(l); err != nil {
				t.Fatal(err)
			}
			nc := netns.NewConfig(l.Instance, l.Netns, l.VethHost, l.VethPeer, l.HostIP)
			held := "grh" + uuid.NewString()[:8]
			foreignPeer := "grp" + uuid.NewString()[:8]
			run := func(argv ...string) {
				t.Helper()
				if err := m.run.Run(t.Context(), argv); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(func() {
				for _, name := range []string{nc.VethHost, held, foreignPeer} {
					_ = m.run.Run(context.WithoutCancel(t.Context()), []string{"ip", "link", "del", name})
				}
				_ = m.run.Run(context.WithoutCancel(t.Context()), []string{"ip", "netns", "del", nc.Netns})
				leakcheck.AssertZero(t)
			})
			run("ip", "netns", "add", nc.Netns)
			ns, err := m.probeNamespace(nc.Netns)
			if err != nil || ns == nil {
				t.Fatal("capture real namespace", err)
			}
			m.rememberNamespace(nc.Netns, *ns)
			if err := m.runJournalIPSetup(t.Context(), nc, [][]string{{"ip", "link", "add", nc.VethHost, "type", "veth", "peer", "name", nc.VethPeer}}); err != nil {
				t.Fatal(err)
			}
			run("ip", "link", "set", nc.VethPeer, "netns", nc.Netns)
			original, err := m.checkOwnedLink(idLive, nc.VethHost)
			if err != nil || original == nil {
				t.Fatal("atomic address/index creation checkpoint", err)
			}
			if replacement == "address" {
				run("ip", "link", "set", nc.VethHost, "address", "02:00:00:00:00:aa")
			} else {
				run("ip", "link", "set", nc.VethHost, "name", held)
				switch replacement {
				case "dummy":
					run("ip", "link", "add", nc.VethHost, "address", "02:00:00:00:00:bb", "type", "dummy")
				case "veth":
					// An explicit address keeps udev's persistent-MAC policy
					// from changing this foreign fixture between observations.
					run("ip", "link", "add", nc.VethHost, "address", "02:00:00:00:00:bb", "type", "veth", "peer", "name", foreignPeer)
				}
			}
			foreign, err := m.probeLink(nc.VethHost, original.Index)
			if err != nil || foreign == nil {
				t.Fatal("replacement observation", err)
			}
			if err := m.teardownJournalNetwork(t.Context(), nc); err == nil {
				t.Fatal("foreign/renamed link authorized network teardown")
			}
			after, err := m.probeLink(nc.VethHost, original.Index)
			if err != nil || after == nil || *after != *foreign {
				t.Fatalf("replacement mutated: before=%+v after=%+v err=%v", foreign, after, err)
			}
			if afterNS, err := m.probeNamespace(nc.Netns); err != nil || afterNS == nil || !namespaceCheckpointMatches(*afterNS, *ns) {
				t.Fatal("namespace deletion preceded link guard")
			}
			if replacement == "address" {
				run("ip", "link", "set", nc.VethHost, "address", original.Address)
			} else {
				if replacement != "rename" {
					run("ip", "link", "del", nc.VethHost)
				}
				run("ip", "link", "set", held, "name", nc.VethHost)
			}
			if err := m.teardownJournalNetwork(t.Context(), nc); err != nil {
				t.Fatal("restored owner cleanup", err)
			}
			if err := j.forget(l); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A burst of starts adds and removes veths all the time. On 2026-12-30 that
// failed 24 of about 294 production starts, because every lookup dumped the
// whole link table. The kernel marks a dump interrupted only when it takes more
// than one read, so the namespace holds as many links as a busy node.
func TestMetalResourceLinksLookupDuringLinkChurn(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root on dedicated Linux KVM")
	}
	ns := "gr-churn-" + uuid.NewString()[:8]
	if out, err := exec.Command("ip", "netns", "add", ns).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("ip", "netns", "del", ns).Run() })
	batch := func(lines string) error {
		cmd := exec.Command("ip", "-n", ns, "-batch", "-")
		cmd.Stdin = strings.NewReader(lines)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%w: %s", err, out)
		}
		return nil
	}
	var links strings.Builder
	for i := range 200 {
		fmt.Fprintf(&links, "link add vh%d type veth peer name vp%d\n", i, i)
	}
	if err := batch(links.String()); err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 4 {
		churn := strings.Repeat(fmt.Sprintf("link add churn%d type dummy\nlink del churn%d\n", i, i), 50)
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					if err := batch(churn); err != nil {
						t.Errorf("churn: %v", err)
						return
					}
				}
			}
		})
	}
	defer wg.Wait()
	defer close(stop)

	// The lookup reads the calling thread's namespace. The thread is not
	// unlocked, so it ends with its goroutine instead of returning to the pool.
	lookups, failed, slowest := 0, 0, time.Duration(0)
	var last error
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		fd, err := unix.Open("/run/netns/"+ns, unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			last, failed = err, 1
			return
		}
		defer func() { _ = unix.Close(fd) }()
		if err := unix.Setns(fd, unix.CLONE_NEWNET); err != nil {
			last, failed = err, 1
			return
		}
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); lookups++ {
			start := time.Now()
			link, err := resourceNetworkLinkAt("vh7", 0)
			slowest = max(slowest, time.Since(start))
			if err == nil && (link == nil || link.Name != "vh7" || link.Kind != "veth") {
				err = fmt.Errorf("vh7 read as %+v", link)
			}
			if err != nil {
				last = err
				failed++
			}
		}
	}()
	<-done
	t.Logf("%d lookups during link churn, %d failed, slowest %s", lookups, failed, slowest)
	if failed > 0 {
		t.Fatalf("%d of %d lookups failed, last: %v", failed, lookups, last)
	}
}
