package vmmdgrpc

// adr: 20261214155209 §2 — the session stats ring: CPU as a share of the
// VM's vCPUs, network deltas, counters that reset, the history bound and
// the disk cadence.

import (
	"context"
	"math"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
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
