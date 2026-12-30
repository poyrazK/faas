//go:build metal && linux

// adr: 20261214155209 §2 — the disk reading a silent guest leaves unanswered.
//
// Sessions whose guest crashed, on real VMs through vmmd's own RunSandbox and
// SandboxCall. A guest that panics and reboots ends its Firecracker, and the
// session with it. One that goes silent leaves Firecracker running: vmmd
// notices, logs what the host sees and, with WithSandboxDeadGuestKill, ends
// the VM and the session. Either way nothing is left on the host. Without
// the switch the VM stays until the session is closed. A guest that is only
// busy must keep its VM, even one starved for so long that it is asked a last
// time.
package fcvm_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

const (
	deadGuestLine     = "sandbox: the guest stopped answering"
	deadGuestHostLine = "sandbox: silent guest, host view"
	guestIsDeadLine   = "sandbox: the guest is dead"
	guestIsAliveLine  = "sandbox: the guest is alive"
	// deadGuestWithin bounds the detection: the dead time, one disk interval
	// before the first miss and one after, the evidence, the last check, and a
	// slow host.
	deadGuestWithin = (api.SandboxGuestDeadSec + 3*api.SandboxStatsDiskSec + api.SandboxGuestLastCheckSec) * time.Second
)

// silentPanic panics a guest that does not reboot, so its Firecracker runs on.
const silentPanic = "echo 0 > /proc/sys/kernel/panic; echo c > /proc/sysrq-trigger; sleep 600"

// starveGuest is a real-time loop that leaves a one-vCPU guest's kernel
// threads and guest-init no CPU for 108 s, then exits. A disk reading is
// due 30 to 35 s after the last one, so one started right after a reading is
// taken for dead 90 to 105 s in, and ends within the last check.
const starveGuest = `exec python3 -c '
import os, time
open("/proc/sys/kernel/sched_rt_runtime_us", "w").write("-1")
os.sched_setscheduler(0, os.SCHED_FIFO, os.sched_param(99))
end = time.monotonic() + 108
while time.monotonic() < end: pass'`

// jsonLog keeps a server's log lines.
type jsonLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *jsonLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

// lines returns the records with message msg about instance.
func (l *jsonLog) lines(t *testing.T, msg, instance string) []map[string]any {
	t.Helper()
	l.mu.Lock()
	raw := l.buf.String()
	l.mu.Unlock()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) == nil && rec["msg"] == msg && rec["instance"] == instance {
			out = append(out, rec)
		}
	}
	return out
}

// deadGuestNode is one manager served by a vmmd with the switch on or off.
type deadGuestNode struct {
	m   *fcvm.Manager
	cli vmmdpb.VmmdClient
	log *jsonLog
}

// deadGuestSession is a session vmmd keeps; ended yields its stream's error.
type deadGuestSession struct {
	node         *deadGuestNode
	instance, id string
	stream       vmmdpb.Vmmd_RunSandboxClient
	ended        chan error
}

func (n *deadGuestNode) open(t *testing.T, instance, base string, resumed bool) *deadGuestSession {
	t.Helper()
	id, layer, memMiB := "id-"+instance, fcvm.SandboxRootLayerForTest(t), fcvm.MetalSandboxMemMiBForTest(t)
	start := &vmmdpb.RunSandboxStart{Instance: instance, SandboxId: id, AccountId: "acct-dead-guest", Plan: string(api.PlanPro),
		BaseKey: base, LayerKey: layer, VcpuCount: 1, MemSizeMib: int32(memMiB), CpuMillicores: 1000, NetworkMode: api.SandboxNetworkNone}
	if resumed {
		if _, err := n.m.WakeSandbox(context.Background(), fcvm.SandboxWakeRequest{Instance: instance, SandboxID: id, AccountID: "acct-dead-guest",
			Plan: api.PlanPro, Network: api.SandboxNetworkNone, BaseKey: base, LayerKey: layer, VcpuCount: 1, MemSizeMiB: memMiB, CPUMillicores: 1000}); err != nil {
			t.Fatalf("boot %s: %v", instance, err)
		}
		out, kept, err := n.m.PauseSandbox(context.Background(), fcvm.SandboxPause{Instance: instance, SandboxID: id, AccountID: "acct-dead-guest", CaptureID: uuid.NewString()})
		if err != nil || kept {
			t.Fatalf("pause %s: %v (vm kept %v)", instance, err, kept)
		}
		start.SessionCapture = true
		start.Snapshot = &vmmdpb.AgentRunSnapshot{StorageKey: out.Snapshot.StorageKey, VmstateStorageKey: out.Snapshot.VMStateStorageKey,
			FcVersion: out.Snapshot.FCVersion, MemBytes: out.Snapshot.MemBytes}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	t.Cleanup(cancel)
	stream, err := n.cli.RunSandbox(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := &deadGuestSession{node: n, instance: instance, id: id, stream: stream, ended: make(chan error, 1)}
	if err := stream.Send(&vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Start{Start: start}}); err != nil {
		t.Fatal(err)
	}
	ev, err := stream.Recv()
	if err != nil || ev.GetBooted() == nil {
		t.Fatalf("boot %s = %v %v", instance, ev, err)
	}
	// A failed restore cold boots by design, which would test the wrong guest.
	if got := ev.GetBooted().GetMethod(); resumed != (got == vmmdpb.WakeMethod_WAKE_RESTORE) {
		t.Fatalf("%s came up by %v, want a restore: %v", instance, got, resumed)
	}
	t.Cleanup(func() { _ = n.m.Destroy(context.Background(), instance) })
	// What wantNothingLeft looks for is there while the VM runs.
	if _, err := fcvm.VMCgroupIntForTest(api.PlanPro, instance, "memory.current"); err != nil || len(vmProcesses(t, instance)) == 0 {
		t.Fatalf("%s runs without a cgroup or a process to be seen: %v", instance, err)
	}
	go func() {
		for {
			if _, err := stream.Recv(); err != nil {
				s.ended <- err
				return
			}
		}
	}()
	return s
}

// call runs script as root through SandboxCall. It returns the call's error,
// or one for a script that did not run to a clean end.
func (s *deadGuestSession) call(script string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := json.Marshal(sandboxproto.Request{Op: sandboxproto.OpExec, Argv: []string{"/bin/sh", "-c", script},
		RunAs: sandboxproto.RunAsRoot, TimeoutMillis: timeout.Milliseconds(), MaxOutputBytes: 1 << 20})
	if err != nil {
		return err
	}
	stream, err := s.node.cli.SandboxCall(ctx)
	if err != nil {
		return err
	}
	if err := stream.Send(&vmmdpb.SandboxCallRequest{Message: &vmmdpb.SandboxCallRequest_Start{Start: &vmmdpb.SandboxCallStart{
		Instance: s.instance, SandboxId: s.id, Request: req}}}); err != nil {
		return err
	}
	for {
		ev, err := stream.Recv()
		if err != nil {
			return err
		}
		switch ev.GetFrame().GetType() {
		case sandboxproto.FrameResult:
			var res sandboxproto.ExecResult
			if err := json.Unmarshal(ev.GetFrame().GetBody(), &res); err != nil {
				return err
			}
			if res.ExitCode != 0 || res.Signal != 0 || res.TimedOut || res.Killed {
				return fmt.Errorf("the script ended with %+v", res)
			}
			return nil
		case sandboxproto.FrameError:
			return status.Error(codes.Internal, string(ev.GetFrame().GetBody()))
		}
	}
}

// awaitReading waits for a disk reading newer than after and returns its time.
func (s *deadGuestSession) awaitReading(t *testing.T, after time.Time) time.Time {
	t.Helper()
	deadline := time.Now().Add(3 * api.SandboxStatsDiskSec * time.Second)
	for time.Now().Before(deadline) {
		res, err := s.node.cli.SandboxStats(context.Background(), &vmmdpb.SandboxStatsRequest{Instance: s.instance, SandboxId: s.id})
		if err == nil && res.GetDiskAt() != nil && res.GetDiskAt().AsTime().After(after) {
			return res.GetDiskAt().AsTime()
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("no disk reading of %s after %v", s.instance, after)
	return time.Time{}
}

// vmProcesses returns the host processes whose command line names instance.
func vmProcesses(t *testing.T, instance string) []string {
	t.Helper()
	paths, err := filepath.Glob("/proc/[0-9]*/cmdline")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue // It exited meanwhile.
		}
		for _, arg := range strings.Split(string(raw), "\x00") {
			if arg == instance {
				out = append(out, path+" "+strings.ReplaceAll(string(raw), "\x00", " "))
				break
			}
		}
	}
	return out
}

// wantNothingLeft waits for the VM's process, cgroup and jail to be gone.
func wantNothingLeft(t *testing.T, instance string) {
	t.Helper()
	jails := os.Getenv("FAAS_TEST_JAIL_BASE")
	if jails == "" {
		jails = fcvm.JailChrootBase
	}
	left := func() []string {
		out := vmProcesses(t, instance)
		if _, err := fcvm.VMCgroupIntForTest(api.PlanPro, instance, "memory.current"); !errors.Is(err, fs.ErrNotExist) {
			out = append(out, "its cgroup")
		}
		dirs, _ := filepath.Glob(filepath.Join(jails, "*", instance))
		return append(out, dirs...)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		got := left()
		if len(got) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("left on the host: %q", got)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// wantEvidence checks the lines vmmd logged about a dead guest.
func (s *deadGuestSession) wantEvidence(t *testing.T, endsVM bool) {
	t.Helper()
	dead := s.node.log.lines(t, deadGuestLine, s.instance)
	if len(dead) != 1 || dead[0]["ends_vm"] != endsVM {
		t.Fatalf("dead guest lines = %v, want one with ends_vm %v", dead, endsVM)
	}
	if n := len(s.node.log.lines(t, guestIsDeadLine, s.instance)); n != 1 {
		t.Fatalf("%d last checks found the guest dead, want 1", n)
	}
	views := s.node.log.lines(t, deadGuestHostLine, s.instance)
	if len(views) != 4 {
		t.Fatalf("%d host views, want 4: %v", len(views), views)
	}
	for _, v := range views {
		threads, cgroup := joinAny(v["threads"]), joinAny(v["cgroup"])
		if !strings.Contains(threads, "fc_vcpu 0") || !strings.Contains(cgroup, "memory.stat: ") {
			t.Fatalf("a host view without the vCPU thread or the memory: threads %s, cgroup %s", threads, cgroup)
		}
	}
	t.Logf("host view of the dead guest:\n%s\n%s", joinAny(views[3]["threads"]), joinAny(views[3]["cgroup"]))
}

func joinAny(v any) string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, e := range list {
		s, _ := e.(string)
		out = append(out, s)
	}
	return strings.Join(out, "\n")
}

// TestMetalSandboxDeadGuest crashes guests on purpose. The sessions run at
// the same time: noticing a dead guest takes over a minute.
func TestMetalSandboxDeadGuest(t *testing.T) {
	kernel, base := os.Getenv("FAAS_TEST_KERNEL"), os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE")
	}
	fcvm.WithCgroupRootAtForTest(t, "/sys/fs/cgroup")
	m, vmm := pausableManager(t, kernel, base)
	m.WithLivenessSink(func(context.Context, string, string) {})
	vmm.WithProcessExitAttemptSink(m.ProcessExitedAttempt)
	node := func(kill bool) *deadGuestNode {
		log := &jsonLog{}
		impl := vmmdgrpc.New(acceptanceSignalAdapter{m}, nil, os.Getenv("FAAS_TEST_FC_VERSION"),
			slog.New(slog.NewJSONHandler(log, nil))).WithAgentRuns(true).WithSandboxDeadGuestKill(kill)
		return &deadGuestNode{m: m, cli: serveVmmdServer(t, impl), log: log}
	}
	on, off := node(true), node(false)

	// The subtests are grouped so the servers outlive them.
	t.Run("sessions", func(t *testing.T) {
		for _, tc := range []struct {
			name, script string
			resumed      bool
		}{
			{"silent", silentPanic, false},
			{"silent-resumed", silentPanic, true},
			{"panic", "echo c > /proc/sysrq-trigger; sleep 600", false},
			{"panic-resumed", "echo c > /proc/sysrq-trigger; sleep 600", true},
		} {
			t.Run("switch on, guest "+tc.name, func(t *testing.T) {
				t.Parallel()
				s := on.open(t, "dg-"+tc.name, base, tc.resumed)
				if err := s.call("true", 30*time.Second); err != nil {
					t.Fatalf("a call before the crash: %v", err)
				}
				begun := time.Now()
				err := s.call(tc.script, deadGuestWithin)
				t.Logf("the call that crashed the guest ended after %s: %v", time.Since(begun).Round(time.Second), err)
				if status.Code(err) != codes.Aborted && status.Code(err) != codes.NotFound {
					t.Errorf("that call = %v, want it to say the VM ended", err)
				}
				select {
				case err := <-s.ended:
					if status.Code(err) != codes.NotFound {
						t.Fatalf("the session ended with %v, want NotFound", err)
					}
				case <-time.After(30 * time.Second):
					t.Fatal("the session did not end")
				}
				if tc.script == silentPanic {
					s.wantEvidence(t, true)
				} else if took := time.Since(begun); took > 30*time.Second || len(on.log.lines(t, deadGuestLine, s.instance)) != 0 {
					// The guest's reset ends Firecracker (reboot=k panic=1),
					// and vmmd sees the exit: no need to wait for silence.
					t.Errorf("a guest that rebooted ended its session after %s, want at once", took)
				}
				wantNothingLeft(t, s.instance)
			})
		}
		t.Run("switch off, guest panic", func(t *testing.T) {
			t.Parallel()
			s := off.open(t, "dg-off", base, false)
			go func() { _ = s.call(silentPanic, 10*time.Second) }()
			deadline := time.Now().Add(deadGuestWithin)
			for len(off.log.lines(t, guestIsDeadLine, s.instance)) == 0 {
				if time.Now().After(deadline) {
					t.Fatal("the dead guest was not noticed")
				}
				time.Sleep(time.Second)
			}
			s.wantEvidence(t, false)
			// Past another disk reading: still there, still logged once.
			time.Sleep((api.SandboxStatsDiskSec + 10) * time.Second)
			s.wantEvidence(t, false)
			if len(vmProcesses(t, s.instance)) == 0 {
				t.Fatal("the VM is gone with the switch off")
			}
			if err := s.stream.Send(&vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Close{Close: &vmmdpb.RunSandboxClose{}}}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-s.ended:
			case <-time.After(60 * time.Second):
				t.Fatal("closing a session with a dead guest did not end")
			}
			wantNothingLeft(t, s.instance)
		})
		t.Run("switch on, starved guest", func(t *testing.T) {
			t.Parallel()
			s := on.open(t, "dg-starved", base, false)
			if err := s.call("true", 30*time.Second); err != nil {
				t.Fatalf("a call before the load: %v", err)
			}
			// Start right after a reading that is not the call's own.
			first := s.awaitReading(t, time.Time{})
			s.awaitReading(t, first.Add(api.SandboxStatsDiskSec/2*time.Second))
			if err := s.call(starveGuest, 5*time.Minute); err != nil {
				t.Fatalf("the call that starved the guest: %v", err)
			}
			if n := len(on.log.lines(t, deadGuestLine, s.instance)); n != 1 {
				t.Fatalf("the starved guest was taken for dead %d times, want 1: the last check was not tested", n)
			}
			deadline := time.Now().Add(api.SandboxGuestLastCheckSec * time.Second)
			for len(on.log.lines(t, guestIsAliveLine, s.instance)) == 0 {
				if time.Now().After(deadline) {
					t.Fatal("the last check did not find the guest alive")
				}
				time.Sleep(time.Second)
			}
			t.Logf("the last check: %v", on.log.lines(t, guestIsAliveLine, s.instance)[0])
			if err := s.call("true", 30*time.Second); err != nil {
				t.Fatalf("a call after the load: %v", err)
			}
		})
		t.Run("switch on, busy guest", func(t *testing.T) {
			t.Parallel()
			s := on.open(t, "dg-busy", base, false)
			// Many CPU hogs on one vCPU, and writes that outrun the drive.
			// Exit 3 is a load that did not last.
			script := `pids=
for i in $(seq 32); do (while :; do :; done) & pids="$pids $!"; done
for i in $(seq 4); do (while :; do dd if=/dev/zero of=/workspace/w$i bs=1M count=150 2>/dev/null || exit 1; done) & pids="$pids $!"; done
sleep 150
for p in $pids; do kill -0 $p || exit 3; done
kill $pids; exit 0`
			loadBegun := time.Now()
			loaded := make(chan error, 1)
			go func() { loaded <- s.call(script, 4*time.Minute) }()
			// How long the guest left vmmd's disk reading unanswered.
			var last time.Time
			var longest time.Duration
			for done := false; !done; {
				select {
				case err := <-loaded:
					if err != nil {
						t.Errorf("the busy call: %v", err)
					}
					if took := time.Since(loadBegun); took < 150*time.Second {
						t.Errorf("the load ran for %s, want 150 s", took)
					}
					done = true
				case <-time.After(time.Second):
					res, err := on.cli.SandboxStats(context.Background(), &vmmdpb.SandboxStatsRequest{Instance: s.instance, SandboxId: s.id})
					if err == nil && res.GetDiskAt() != nil && res.GetDiskAt().AsTime().After(last) {
						last = res.GetDiskAt().AsTime()
					}
					if !last.IsZero() {
						longest = max(longest, time.Since(last))
					}
				}
			}
			t.Logf("under load the disk reading was at most %s old (asked every %d s, dead after %d s)", longest.Round(time.Second),
				api.SandboxStatsDiskSec, api.SandboxGuestDeadSec)
			if got := on.log.lines(t, guestIsDeadLine, s.instance); len(got) != 0 {
				t.Fatalf("a busy guest was taken for dead: %v", got)
			}
			t.Logf("the busy guest needed %d last checks", len(on.log.lines(t, guestIsAliveLine, s.instance)))
			// The guest still writes out what it buffered: a call may have to
			// be retried, but the session comes back.
			begun := time.Now()
			for tries := 1; ; tries++ {
				err := s.call("true", 30*time.Second)
				if err == nil {
					t.Logf("answered %s after the load, call %d", time.Since(begun).Round(time.Second), tries)
					break
				}
				t.Logf("call %d after the load: %v", tries, err)
				if time.Since(begun) > 2*time.Minute {
					ev, _ := m.SandboxHostEvidence(s.instance)
					t.Fatalf("no answer two minutes after the load; the host sees %q %q", ev.Threads, ev.Cgroup)
				}
				time.Sleep(2 * time.Second)
			}
		})
	})
}
