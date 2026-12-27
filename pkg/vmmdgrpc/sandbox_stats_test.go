package vmmdgrpc

// adr: 20261214155209 §2 — the session stats ring: CPU as a share of the
// VM's vCPUs, network deltas, counters that reset, the history bound and
// the disk cadence.

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/fcvm/activity"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxStatsObserve(t *testing.T) {
	st := newSandboxStats(2, 2048, 5*time.Second)
	t0 := time.Unix(1_800_000_000, 0)
	at := func(i int) time.Time { return t0.Add(time.Duration(i) * 5 * time.Second) }
	st.observe(sandboxStatsCounters{at: at(0), cpuSec: 10, cpuOK: true, rx: 100, tx: 50, netOK: true, memBytes: 1})
	// 5 s of wall on 2 vCPUs: 5 CPU-seconds is half.
	st.observe(sandboxStatsCounters{at: at(1), cpuSec: 15, cpuOK: true, rx: 300, tx: 80, netOK: true, memBytes: 2})
	// The counters went backwards (a recreated cgroup and veth): zeros.
	st.observe(sandboxStatsCounters{at: at(2), cpuSec: 1, cpuOK: true, rx: 5, tx: 5, netOK: true, memBytes: 3})
	// No CPU reading: zero CPU, network still counted.
	st.observe(sandboxStatsCounters{at: at(3), rx: 15, tx: 6, netOK: true, memBytes: 4})
	resp := st.response(false)
	if resp.GetVcpus() != 2 || resp.GetMemoryLimitMb() != 2048 || resp.GetIntervalSeconds() != 5 || len(resp.GetSamples()) != 3 {
		t.Fatalf("response %+v", resp)
	}
	s := resp.GetSamples()
	if math.Abs(s[0].GetCpuPercent()-50) > 1e-6 || s[0].GetRxBytes() != 200 || s[0].GetTxBytes() != 30 || s[0].GetMemoryBytes() != 2 ||
		!s[0].GetAt().AsTime().Equal(at(1)) {
		t.Errorf("first sample %+v", s[0])
	}
	if s[1].GetCpuPercent() != 0 || s[1].GetRxBytes() != 0 || s[1].GetTxBytes() != 0 || s[1].GetMemoryBytes() != 3 {
		t.Errorf("sample after a reset %+v", s[1])
	}
	if s[2].GetCpuPercent() != 0 || s[2].GetRxBytes() != 10 || s[2].GetTxBytes() != 1 {
		t.Errorf("sample without CPU %+v", s[2])
	}
	if resp.GetDiskAt() != nil {
		t.Errorf("disk before any reading: %+v", resp)
	}
}

func TestSandboxStatsKeepsTheNewestHistory(t *testing.T) {
	st := newSandboxStats(0, 512, time.Second)
	t0 := time.Unix(1_800_000_000, 0)
	n := api.SandboxStatsHistory + 10
	for i := 0; i <= n; i++ {
		st.observe(sandboxStatsCounters{at: t0.Add(time.Duration(i) * time.Second), memBytes: int64(i)})
	}
	s := st.response(false).GetSamples()
	if len(s) != api.SandboxStatsHistory || s[0].GetMemoryBytes() != int64(n-api.SandboxStatsHistory+1) || s[len(s)-1].GetMemoryBytes() != int64(n) {
		t.Fatalf("%d samples, first %d, last %d", len(s), s[0].GetMemoryBytes(), s[len(s)-1].GetMemoryBytes())
	}
	for i := 1; i < len(s); i++ {
		if !s[i].GetAt().AsTime().After(s[i-1].GetAt().AsTime()) {
			t.Fatalf("samples out of order at %d", i)
		}
	}
	if st.response(false).GetVcpus() != 1 {
		t.Error("a VM with no vCPU count reads as one")
	}
}

// A disk reading is due every SandboxStatsDiskSec, and once a session has
// been quiet for a sample interval after a call, so one lands before the
// idle freeze; steady calls do not make it due every sample, and a reading
// that did not happen books nothing.
func TestSandboxStatsDiskCadence(t *testing.T) {
	st := newSandboxStats(1, 512, api.SandboxStatsSampleSec*time.Second)
	t0 := time.Unix(1_800_000_000, 0)
	every := api.SandboxStatsDiskSec * time.Second
	sec := func(n int) time.Duration { return time.Duration(n) * time.Second }
	steps := []struct {
		name     string
		at       time.Duration
		lastCall time.Duration // since t0; negative: no call yet
		quiet    bool
		want     bool
		read     bool
	}{
		{"first sample", 0, -1, true, true, false},
		{"a skipped reading is retried", sec(1), -1, true, true, true},
		{"not due again within the interval", sec(2), -1, true, false, false},
		{"a call just ended", sec(6), sec(5), true, false, false},
		{"a call is in flight", sec(11), sec(5), false, false, false},
		{"quiet for a sample after the call", sec(11), sec(5), true, true, true},
		{"that call is covered", sec(16), sec(5), true, false, false},
		{"steady calls wait for the interval", sec(21), sec(19), true, false, false},
		{"the interval passed", sec(11) + every, sec(40), false, true, true},
	}
	for _, s := range steps {
		var last time.Time
		if s.lastCall >= 0 {
			last = t0.Add(s.lastCall)
		}
		now := t0.Add(s.at)
		if got := st.wantDisk(now, last, s.quiet); got != s.want {
			t.Fatalf("%s: due = %t, want %t", s.name, got, s.want)
		}
		if s.read {
			st.diskRead(now, last)
		}
	}
	st.setDisk(sandboxproto.FsUsageResult{UsedBytes: 3, TotalBytes: 9}, t0)
	resp := st.response(true)
	if !resp.GetFrozen() || resp.GetDiskUsedBytes() != 3 || resp.GetDiskTotalBytes() != 9 || !resp.GetDiskAt().AsTime().Equal(t0) {
		t.Fatalf("disk %+v", resp)
	}
	// The read after a call lands before the session's idle freeze.
	if 2*api.SandboxStatsSampleSec >= api.SandboxIdleFreezeSec {
		t.Fatalf("sampling every %d s cannot read before the %d s idle freeze", api.SandboxStatsSampleSec, api.SandboxIdleFreezeSec)
	}
}

// The disk read's hold fences a pause without counting as a call; a pause
// under way refuses the hold.
func TestSandboxStatsHoldFencesAPause(t *testing.T) {
	act := newSandboxActivity("sbx-1", api.PlanPro)
	if !act.tryHold() {
		t.Fatal("hold refused on an idle session")
	}
	if act.beginPause() {
		t.Fatal("a pause began while vmmd read the guest")
	}
	if r, _ := act.report(); r != nil && r.GetCallsInFlight() != 0 {
		t.Fatalf("the hold showed as a call: %+v", r)
	}
	act.release()
	if !act.beginPause() {
		t.Fatal("a pause was refused after the hold")
	}
	if act.tryHold() {
		t.Fatal("a hold began during a pause")
	}
}

// A session whose VM is gone or closing has no live stats.
func TestSandboxStatsRefusesAGoneSession(t *testing.T) {
	s := &Server{}
	act := newSandboxActivity("sbx-1", api.PlanPro)
	act.stats = newSandboxStats(1, 512, time.Second)
	s.sandboxRuns.Store("vm-1", act)
	req := &vmmdpb.SandboxStatsRequest{Instance: "vm-1", SandboxId: "sbx-1"}
	if _, err := s.SandboxStats(context.Background(), req); err != nil {
		t.Fatalf("stats of a live session: %v", err)
	}
	act.gone.Store(true)
	if _, err := s.SandboxStats(context.Background(), req); status.Code(err) != codes.NotFound {
		t.Fatalf("stats of a gone session = %v", err)
	}
	if _, err := s.SandboxStats(context.Background(), &vmmdpb.SandboxStatsRequest{Instance: "vm-1", SandboxId: "other"}); status.Code(err) != codes.NotFound {
		t.Fatalf("stats of another session = %v", err)
	}
}

// diskStatsVMM answers fs_usage with used and records the quiet pause's
// view of the instance while it answered.
type diskStatsVMM struct {
	VmmdAPI
	tracker *activity.ActivityTracker
	mu      sync.Mutex
	used    int64
	reads   int
	fenced  []bool
}

func (v *diskStatsVMM) SandboxPrivateBytes(string) (int64, error) { return 1, nil }
func (v *diskStatsVMM) FrozenState(string) (bool, time.Time)      { return false, time.Time{} }
func (v *diskStatsVMM) QuietPauseReport(string) fcvm.QuietPauseReport {
	return fcvm.QuietPauseReport{}
}

func (v *diskStatsVMM) SandboxFsUsage(_ context.Context, instance, _ string) (sandboxproto.FsUsageResult, error) {
	inflight, _, _ := v.tracker.Quiet(instance)
	v.mu.Lock()
	defer v.mu.Unlock()
	v.reads++
	v.fenced = append(v.fenced, inflight > 0)
	return sandboxproto.FsUsageResult{UsedBytes: v.used, TotalBytes: 1 << 30}, nil
}

func (v *diskStatsVMM) snapshot() (int, []bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.reads, append([]bool(nil), v.fenced...)
}

func (v *diskStatsVMM) waitReads(t *testing.T, n int) []bool {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		reads, fenced := v.snapshot()
		if reads >= n {
			return fenced
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d disk reads, want %d", reads, n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// startDiskStats starts a session's sampler on a tracked instance whose
// call (the quiet pause's view of it) has ended, and waits for the first
// sample's disk read.
func startDiskStats(t *testing.T) (*Server, *diskStatsVMM, *sandboxActivity, *activity.ActivityTracker) {
	t.Helper()
	tracker := activity.New(nil)
	tracker.Begin("vm-1")
	tracker.End("vm-1")
	vmm := &diskStatsVMM{tracker: tracker, used: 4096}
	s := &Server{vmm: vmm, activity: tracker, sandboxStatsEvery: time.Hour}
	act := newSandboxActivity("sbx-1", api.PlanPro)
	wake := fcvm.SandboxWakeRequest{Instance: "vm-1", SandboxID: "sbx-1", VcpuCount: 1, MemSizeMiB: 512}
	act.stats = s.startSandboxStats(wake, act, true)
	vmm.waitReads(t, 1)
	return s, vmm, act, tracker
}

// A disk reading follows the last call's end at once, under a quiet-pause
// fence the end raised: on an idle-ladder node the VM quiet-pauses a second
// after the call, before any sample tick. The fence counts no request and
// leaves the idle clock at the call's end (ADR-20261214155209 amendment 2).
func TestSandboxStatsReadsDiskWhenTheLastCallEnds(t *testing.T) {
	_, vmm, act, tracker := startDiskStats(t)
	defer close(act.done)
	total, _ := tracker.Total("vm-1")
	lastAt, _ := tracker.LastAt("vm-1")
	_, quietAt, _ := tracker.Quiet("vm-1")

	act.begin()
	act.begin()
	vmm.mu.Lock()
	vmm.used = 64 << 20
	vmm.mu.Unlock()
	act.end(time.Now())
	time.Sleep(50 * time.Millisecond)
	if reads, _ := vmm.snapshot(); reads != 1 {
		t.Fatalf("read with a call still in flight: %d reads", reads)
	}
	act.end(time.Now())
	if fenced := vmm.waitReads(t, 2); !fenced[1] {
		t.Fatal("the read after the call ran without the quiet pause's fence")
	}
	if got := act.stats.response(false).GetDiskUsedBytes(); got != 64<<20 {
		t.Fatalf("disk used %d, want what the call wrote", got)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		n, since, _ := tracker.Quiet("vm-1")
		if n == 0 {
			if !since.Equal(quietAt) {
				t.Fatalf("the read moved the idle clock: quiet since %s, want %s", since, quietAt)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the fence stayed up: %d in flight", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if n, _ := tracker.Total("vm-1"); n != total {
		t.Fatalf("the read counted as a request: total %d, want %d", n, total)
	}
	if at, _ := tracker.LastAt("vm-1"); !at.Equal(lastAt) {
		t.Fatalf("the read moved lastAt to %s", at)
	}

	// No new call: another kick reads nothing.
	act.kickDisk(nil)
	time.Sleep(50 * time.Millisecond)
	if reads, _ := vmm.snapshot(); reads != 2 {
		t.Fatalf("read again without a new call: %d reads", reads)
	}
}

// A call that ends as its session closes reads nothing, and its fence never
// brings back the tracker entry of a VM that went.
func TestSandboxStatsSkipsTheDiskOfAClosingSession(t *testing.T) {
	_, vmm, act, tracker := startDiskStats(t)
	defer close(act.done)
	act.closing.Store(true)
	tracker.Forget("vm-1")
	act.begin()
	act.end(time.Now())
	time.Sleep(50 * time.Millisecond)
	if reads, _ := vmm.snapshot(); reads != 1 {
		t.Fatalf("read a closing session's disk: %d reads", reads)
	}
	if _, ok := tracker.Inflight("vm-1"); ok {
		t.Fatal("the fence brought back a forgotten instance")
	}
}

// adr: 20261226103000 §2 — each usage record carries the CPU since the last
// one, the newest memory and disk, and network counters that keep counting
// when the host's own reset; a record without new samples carries none.
func TestSandboxStatsReading(t *testing.T) {
	st := newSandboxStats(2, 1024, 5*time.Second)
	t0 := time.Unix(1_800_000_000, 0)
	at := func(i int) time.Time { return t0.Add(time.Duration(i) * 5 * time.Second) }
	if (*sandboxStats)(nil).reading() != nil || st.reading() != nil {
		t.Fatal("a VM without samples has a reading")
	}
	st.observe(sandboxStatsCounters{at: at(0), cpuOK: true, netOK: true, rx: 1000, tx: 1000})
	st.observe(sandboxStatsCounters{at: at(1), cpuSec: 2, cpuOK: true, netOK: true, rx: 1100, tx: 1010, memBytes: 5, memOK: true})
	st.observe(sandboxStatsCounters{at: at(2), cpuSec: 10, cpuOK: true, netOK: true, rx: 1200, tx: 1020, memBytes: 6, memOK: true})
	st.setDisk(sandboxproto.FsUsageResult{UsedBytes: 3, TotalBytes: 30}, at(2))
	r := st.reading()
	if r == nil || math.Abs(r.GetCpuPercent()-50) > 1e-3 || math.Abs(r.GetCpuPeakPercent()-80) > 1e-3 || r.GetVcpus() != 2 || r.GetMemoryBytes() != 6 ||
		r.GetMemoryLimitBytes() != 1<<30 || r.GetDiskUsedBytes() != 3 || r.GetDiskTotalBytes() != 30 || r.GetReceivedBytes() != 200 || r.GetSentBytes() != 20 ||
		!r.GetAt().AsTime().Equal(at(2)) || !r.GetStartedAt().AsTime().Equal(at(0)) {
		t.Fatalf("reading = %+v", r)
	}
	if again := st.reading(); again != nil {
		t.Fatalf("a reading without new samples = %+v", again)
	}
	st.observe(sandboxStatsCounters{at: at(3), cpuSec: 10, cpuOK: true, netOK: true, rx: 5, tx: 5, memBytes: 7, memOK: true}) // counters reset
	st.observe(sandboxStatsCounters{at: at(4), cpuSec: 11, cpuOK: true, netOK: true, rx: 15, tx: 6, memBytes: 8, memOK: true})
	if r = st.reading(); r.GetReceivedBytes() != 210 || r.GetSentBytes() != 21 || math.Abs(r.GetCpuPercent()-5) > 1e-3 || r.GetMemoryBytes() != 8 {
		t.Fatalf("reading after a reset = %+v", r)
	}
}

// A new VM's first counters are its traffic, traffic across readings that
// failed is not lost, and what was not read is missing rather than zero.
func TestSandboxStatsReadingWithGaps(t *testing.T) {
	st := newSandboxStats(1, 1024, 5*time.Second)
	st.fresh = true
	t0 := time.Unix(1_800_000_000, 0)
	at := func(i int) time.Time { return t0.Add(time.Duration(i) * 5 * time.Second) }
	st.observe(sandboxStatsCounters{at: at(0)})
	st.observe(sandboxStatsCounters{at: at(1), netOK: true, rx: 200, tx: 20})
	if r := st.reading(); r.GetReceivedBytes() != 200 || r.GetSentBytes() != 20 || !r.GetCpuMissing() || !r.GetMemoryMissing() {
		t.Fatalf("first reading = %+v", r)
	}
	st.observe(sandboxStatsCounters{at: at(2), cpuOK: true, memBytes: 900, memOK: true})
	st.observe(sandboxStatsCounters{at: at(3), cpuSec: 2.5, cpuOK: true, netOK: true, rx: 500, tx: 50})
	if r := st.reading(); r.GetReceivedBytes() != 500 || r.GetSentBytes() != 50 || r.GetMemoryBytes() != 900 || r.GetMemoryMissing() ||
		r.GetCpuMissing() || math.Abs(r.GetCpuPercent()-50) > 1e-3 {
		t.Fatalf("reading after gaps = %+v", r)
	}
}
