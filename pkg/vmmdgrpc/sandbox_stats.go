package vmmdgrpc

// Live stats of a session VM (ADR-20261214155209 §2). While RunSandbox
// keeps the VM, a sampler records its CPU, private memory and network every
// SandboxStatsSampleSec into a ring of SandboxStatsHistory samples, and asks
// the guest how full /workspace is every SandboxStatsDiskSec, and as soon
// as the last call in flight ends, unless the VM is frozen, quiet-paused or
// pausing. The call's end fences the idle ladder's quiet pause
// (IdleLadderQuietPauseAfterMillis after the call) until that read is done,
// without counting a request or moving the idle clock, so a
// session that writes and then goes quiet shows what it wrote while it
// stays paused or frozen (ADR-20261214155209 amendment 2). Every read is
// host-side but the disk one, and none of them counts as the session's
// activity.

import (
	"context"
	"errors"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// sandboxStatsVMM is what the sampler reads. *fcvm.Manager implements it; a
// VMM without it samples no session.
type sandboxStatsVMM interface {
	SandboxPrivateBytes(instance string) (int64, error)
	SandboxFsUsage(ctx context.Context, instance, sandboxID string) (sandboxproto.FsUsageResult, error)
	FrozenState(instance string) (bool, time.Time)
	QuietPauseReport(instance string) fcvm.QuietPauseReport
}

// sandboxStatsDiskTimeout bounds one fs_usage call: a VM frozen between
// the check and the dial must not hold the sampler.
const sandboxStatsDiskTimeout = 2 * time.Second

// sandboxStatsCounters is one reading of the cumulative counters.
type sandboxStatsCounters struct {
	at       time.Time
	cpuSec   float64
	cpuOK    bool
	rx, tx   uint64
	netOK    bool
	memBytes int64
	memOK    bool
}

// sandboxStatsSample is one interval, kept small: a session holds
// SandboxStatsHistory of them (about 30 KB).
type sandboxStatsSample struct {
	atUnixMilli int64
	cpuPct      float32
	cpuOK       bool
	memOK       bool
	mem, rx, tx int64
}

// sandboxStats is one session VM's samples and last disk reading.
type sandboxStats struct {
	vcpus, memLimitMB int
	interval          time.Duration

	mu      sync.Mutex
	samples []sandboxStatsSample // ring, next at head once full
	head    int
	last    sandboxStatsCounters
	// net is the last reading that had the network counters. fresh is a VM
	// this sampler saw start: its first counters are traffic, not a baseline.
	net   sandboxStatsCounters
	fresh bool
	// startedAt is the first reading, and rxTotal and txTotal what the VM
	// moved since; reportedMilli is the newest sample a usage record carried.
	startedAt        time.Time
	rxTotal, txTotal int64
	reportedMilli    int64
	disk             sandboxproto.FsUsageResult
	diskAt           time.Time
	diskNext         time.Time
	// diskCalls is the end of the last call the newest disk reading saw.
	diskCalls time.Time
	// misses counts the disk readings in a row an awake guest did not
	// answer, the first at missSince; dead is set once they pass
	// SandboxGuestProbeMisses over SandboxGuestDeadSec.
	misses    int
	missSince time.Time
	dead      bool
}

// guestAnswered ends a run of unanswered readings.
func (st *sandboxStats) guestAnswered() {
	st.mu.Lock()
	st.misses, st.missSince, st.dead = 0, time.Time{}, false
	st.mu.Unlock()
}

// guestMissed counts a reading an awake guest did not answer. It reports
// dead once, when the run reaches SandboxGuestProbeMisses and has lasted
// SandboxGuestDeadSec.
func (st *sandboxStats) guestMissed(now time.Time) (misses int, since time.Time, dead bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.misses == 0 {
		st.missSince = now
	}
	st.misses++
	if st.dead || st.misses < api.SandboxGuestProbeMisses || now.Sub(st.missSince) < api.SandboxGuestDeadSec*time.Second {
		return st.misses, st.missSince, false
	}
	st.dead = true
	return st.misses, st.missSince, true
}

// guestSilent reports whether the guest was taken for dead and has not
// answered since.
func (st *sandboxStats) guestSilent() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.dead
}

func newSandboxStats(vcpus, memLimitMB int, interval time.Duration) *sandboxStats {
	return &sandboxStats{vcpus: max(vcpus, 1), memLimitMB: memLimitMB, interval: interval}
}

// observe turns a reading into a sample against the previous one; the
// first reading only sets the baseline. A counter that is missing or went
// backwards (a recreated cgroup or veth) yields zero for the interval;
// network traffic across missed readings lands in the next one that has it.
func (st *sandboxStats) observe(c sandboxStatsCounters) {
	st.mu.Lock()
	defer st.mu.Unlock()
	prev := st.last
	st.last = c
	if st.startedAt.IsZero() {
		st.startedAt = c.at
	}
	rx, tx := st.moved(c)
	st.rxTotal, st.txTotal = st.rxTotal+rx, st.txTotal+tx
	if prev.at.IsZero() || !c.at.After(prev.at) {
		return
	}
	smp := sandboxStatsSample{atUnixMilli: c.at.UnixMilli(), mem: c.memBytes, memOK: c.memOK, rx: rx, tx: tx}
	if c.cpuOK && prev.cpuOK && c.cpuSec >= prev.cpuSec {
		wall := c.at.Sub(prev.at).Seconds()
		smp.cpuOK = true
		smp.cpuPct = float32(min(100, 100*(c.cpuSec-prev.cpuSec)/(wall*float64(st.vcpus))))
	}
	if len(st.samples) < api.SandboxStatsHistory {
		st.samples = append(st.samples, smp)
		return
	}
	st.samples[st.head] = smp
	st.head = (st.head + 1) % len(st.samples)
}

// moved is the network traffic since the last reading that had the counters.
func (st *sandboxStats) moved(c sandboxStatsCounters) (rx, tx int64) {
	if !c.netOK {
		return 0, 0
	}
	prev := st.net
	st.net = c
	if (!prev.netOK && !st.fresh) || c.rx < prev.rx || c.tx < prev.tx {
		return 0, 0
	}
	return int64(c.rx - prev.rx), int64(c.tx - prev.tx)
}

// wantDisk reports whether a disk reading is due at now: SandboxStatsDiskSec
// passed since the last one, or a call ended (lastCall) after it and the
// session has been quiet (no call in flight) for a sample interval since. A
// session with steady calls is read at the interval only; a quiet one is
// read before its idle freeze. A reading that does not happen books
// nothing, so the next sample tries again.
func (st *sandboxStats) wantDisk(now, lastCall time.Time, quiet bool) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if !now.Before(st.diskNext) {
		return true
	}
	return quiet && lastCall.After(st.diskCalls) && now.Sub(lastCall) >= st.interval
}

// afterCallDue reports whether a call that ended at lastCall is newer than
// what the last disk reading saw.
func (st *sandboxStats) afterCallDue(lastCall time.Time) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return lastCall.After(st.diskCalls)
}

// diskRead books the next reading after one was asked at now, covering
// calls that ended by lastCall. A failed one waits the full interval too: a
// guest that cannot answer is not asked every sample.
func (st *sandboxStats) diskRead(now, lastCall time.Time) {
	st.mu.Lock()
	st.diskNext, st.diskCalls = now.Add(api.SandboxStatsDiskSec*time.Second), lastCall
	st.mu.Unlock()
}

func (st *sandboxStats) setDisk(u sandboxproto.FsUsageResult, at time.Time) {
	st.mu.Lock()
	st.disk, st.diskAt = u, at
	st.mu.Unlock()
}

// response renders the samples, oldest first.
func (st *sandboxStats) response(frozen bool) *vmmdpb.SandboxStatsResponse {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := &vmmdpb.SandboxStatsResponse{Frozen: frozen, Vcpus: int32(st.vcpus), MemoryLimitMb: int64(st.memLimitMB),
		IntervalSeconds: int32(st.interval / time.Second), Samples: make([]*vmmdpb.SandboxStatsSample, 0, len(st.samples))}
	for _, part := range [][]sandboxStatsSample{st.samples[st.head:], st.samples[:st.head]} {
		for _, smp := range part {
			out.Samples = append(out.Samples, &vmmdpb.SandboxStatsSample{At: timestamppb.New(time.UnixMilli(smp.atUnixMilli)),
				CpuPercent: float64(smp.cpuPct), MemoryBytes: smp.mem, RxBytes: smp.rx, TxBytes: smp.tx})
		}
	}
	if !st.diskAt.IsZero() {
		out.DiskUsedBytes, out.DiskTotalBytes, out.DiskAt = st.disk.UsedBytes, st.disk.TotalBytes, timestamppb.New(st.diskAt)
	}
	return out
}

// reading summarizes the samples since the last one it returned, for the
// session's usage record (ADR-20261226103000 §2); nil when there are none.
func (st *sandboxStats) reading() *vmmdpb.SandboxReading {
	if st == nil {
		return nil
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	var (
		sum, peak float64
		n, cpus   int
		newest    sandboxStatsSample
		mem       int64
		memOK     bool
	)
	for i := len(st.samples) - 1; i >= 0; i-- {
		smp := st.samples[(st.head+i)%len(st.samples)] // newest first
		if smp.atUnixMilli <= st.reportedMilli {
			break
		}
		if n == 0 {
			newest = smp
		}
		n++
		if smp.memOK && !memOK {
			mem, memOK = smp.mem, true
		}
		if smp.cpuOK {
			cpus++
			sum += float64(smp.cpuPct)
			peak = max(peak, float64(smp.cpuPct))
		}
	}
	if n == 0 {
		return nil
	}
	st.reportedMilli = newest.atUnixMilli
	return &vmmdpb.SandboxReading{At: timestamppb.New(time.UnixMilli(newest.atUnixMilli)), StartedAt: timestamppb.New(st.startedAt),
		CpuPercent: sum / float64(max(cpus, 1)), CpuPeakPercent: peak, CpuMissing: cpus == 0, Vcpus: int32(st.vcpus),
		MemoryBytes: mem, MemoryMissing: !memOK,
		MemoryLimitBytes: int64(st.memLimitMB) << 20, DiskUsedBytes: st.disk.UsedBytes, DiskTotalBytes: st.disk.TotalBytes,
		ReceivedBytes: st.rxTotal, SentBytes: st.txTotal}
}

// startSandboxStats samples the session VM until act ends. fresh says the VM
// just started, rather than was adopted. It returns nil, sampling nothing,
// when the VMM cannot read the VM.
func (s *Server) startSandboxStats(wake fcvm.SandboxWakeRequest, act *sandboxActivity, fresh bool) *sandboxStats {
	vmm, ok := s.vmm.(sandboxStatsVMM)
	if !ok {
		return nil
	}
	interval := s.sandboxStatsEvery
	if interval <= 0 {
		interval = api.SandboxStatsSampleSec * time.Second
	}
	st := newSandboxStats(wake.VcpuCount, wake.MemSizeMiB, interval)
	st.fresh = fresh
	if s.activity != nil {
		inst := wake.Instance
		act.setQuietFence(func() (func(), bool) {
			if !s.activity.Fence(inst) {
				return nil, false
			}
			return func() { s.activity.Unfence(inst) }, true
		})
	}
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		s.sampleSandboxStats(vmm, wake, act, st, time.Now())
		for {
			select {
			case <-act.done:
				select {
				case release := <-act.diskKick:
					release()
				default:
				}
				return
			case now := <-t.C:
				s.sampleSandboxStats(vmm, wake, act, st, now)
			case release := <-act.diskKick:
				s.readDiskAfterCall(vmm, wake, act, st, time.Now())
				release()
			}
		}
	}()
	return st
}

func (s *Server) sampleSandboxStats(vmm sandboxStatsVMM, wake fcvm.SandboxWakeRequest, act *sandboxActivity, st *sandboxStats, now time.Time) {
	c := sandboxStatsCounters{at: now}
	if s.cpuCache != nil {
		if r, ok := s.cpuCache.Lookup(wake.Instance); ok && r.Valid {
			c.cpuSec, c.cpuOK = r.CPUSeconds, true
		}
	}
	if s.netCache != nil {
		// The root-side veth's rx is what the guest sent, its tx what the
		// guest received (pkg/fcvm/netstats).
		if r, ok := s.netCache.Lookup(wake.Instance); ok && r.Valid {
			c.tx, c.rx, c.netOK = r.CumulativeBytes, r.IngressCumulativeBytes, true
		}
	}
	if b, err := vmm.SandboxPrivateBytes(wake.Instance); err == nil {
		c.memBytes, c.memOK = b, true
	}
	st.observe(c)
	lastCall, quiet := act.lastCallEnded()
	if !st.wantDisk(now, lastCall, quiet) {
		return
	}
	s.readDisk(vmm, wake, act, st, now, lastCall)
}

// readDiskAfterCall reads the disk once the last call in flight ended and
// no reading has seen it yet. The caller holds the quiet-pause fence the
// call's end raised, which would otherwise let the idle ladder pause the VM
// a second after the call and leave the reading from before it
// (ADR-20261214155209 amendment 2). A session that ended or is closing
// reads nothing: its VM is gone or going.
func (s *Server) readDiskAfterCall(vmm sandboxStatsVMM, wake fcvm.SandboxWakeRequest, act *sandboxActivity, st *sandboxStats, now time.Time) {
	select {
	case <-act.done:
		return
	default:
	}
	if act.gone.Load() || act.closing.Load() {
		return
	}
	lastCall, quiet := act.lastCallEnded()
	if !quiet || !st.afterCallDue(lastCall) {
		return
	}
	s.readDisk(vmm, wake, act, st, now, lastCall)
}

// readDisk asks the guest for its disk use under a hold that fences a
// pause. Awake is checked before the hold too: a frozen session, whose
// reading stays due, must not hold off a pause every sample.
func (s *Server) readDisk(vmm sandboxStatsVMM, wake fcvm.SandboxWakeRequest, act *sandboxActivity, st *sandboxStats, now, lastCall time.Time) {
	if !sandboxGuestAwake(vmm, wake.Instance) || !act.tryHold() {
		return
	}
	defer act.release()
	if !sandboxGuestAwake(vmm, wake.Instance) {
		return
	}
	st.diskRead(now, lastCall)
	ctx, cancel := context.WithTimeout(context.Background(), sandboxStatsDiskTimeout)
	defer cancel()
	u, err := vmm.SandboxFsUsage(ctx, wake.Instance, wake.SandboxID)
	var guestErr *sandboxproto.GuestError
	switch {
	case err == nil:
		st.setDisk(u, now)
		st.guestAnswered()
	case errors.As(err, &guestErr):
		// A guest-init from before fs_usage: it answered.
		st.guestAnswered()
	case !sandboxGuestAwake(vmm, wake.Instance):
		// A freeze raced the dial: the guest was not asked.
	default:
		s.sandboxGuestMissed(vmm, wake, act, st, now, err)
	}
}

// sandboxGuestKiller ends a session VM's process. *fcvm.Manager implements
// it.
type sandboxGuestKiller interface {
	KillSandboxVM(instance string) bool
}

// sandboxHostEvidence reads what the host sees of a session's VM.
// *fcvm.Manager implements it.
type sandboxHostEvidence interface {
	SandboxHostEvidence(instance string) (fcvm.VMHostEvidence, bool)
}

// A silent guest's VM is read sandboxEvidenceReadings times,
// sandboxEvidenceEvery apart: the counters show what still moves, and a
// thread held up for seconds shows the same stack in each.
const sandboxEvidenceReadings = 4

var sandboxEvidenceEvery = 500 * time.Millisecond

// logSilentGuestEvidence logs the host's view of a VM whose guest stopped
// answering, one line a reading, so the next hang can be explained after
// the VM is gone. It holds up the last check, and so the VM's end, for about
// two seconds, and stops when the session ends.
func (s *Server) logSilentGuestEvidence(vmm sandboxStatsVMM, wake fcvm.SandboxWakeRequest, act *sandboxActivity) {
	reader, ok := vmm.(sandboxHostEvidence)
	if !ok {
		return
	}
	for n := 1; n <= sandboxEvidenceReadings; n++ {
		if n > 1 {
			select {
			case <-act.done:
				return
			case <-time.After(sandboxEvidenceEvery):
			}
		}
		ev, live := reader.SandboxHostEvidence(wake.Instance)
		if !live {
			return
		}
		s.log.Warn("sandbox: silent guest, host view", "instance", wake.Instance, "sandbox_id", wake.SandboxID,
			"reading", n, "of", sandboxEvidenceReadings, "threads", ev.Threads, "cgroup", ev.Cgroup)
	}
}

// sandboxGuestMissed counts a reading the awake guest did not answer. A
// guest whose kernel panicked or halted can leave its VM process running:
// the session then stays ready, every call answers "unavailable", and it
// holds its account's concurrency and its node's memory until its lifetime
// ends (seen on prod, 2026-12-26). Once the guest is taken for dead vmmd
// logs it, asks it one last time with more patience, in case it is only
// overloaded, and, with WithSandboxDeadGuestKill, ends the VM process; the rest
// is the path of a VM that exited on its own (SandboxVMEnded): the session
// fails with vm_lost, and a persistent one with a volume pauses to resume
// cold.
func (s *Server) sandboxGuestMissed(vmm sandboxStatsVMM, wake fcvm.SandboxWakeRequest, act *sandboxActivity, st *sandboxStats,
	now time.Time, cause error) {
	misses, since, dead := st.guestMissed(now)
	if !dead || act.gone.Load() || act.closing.Load() {
		return
	}
	killer, ok := vmm.(sandboxGuestKiller)
	kill := s.sandboxDeadGuestKill && ok
	s.log.Warn("sandbox: the guest stopped answering", "instance", wake.Instance, "sandbox_id", wake.SandboxID,
		"misses", misses, "since", since, "ends_vm", kill, "err", cause)
	// Off the sampler, whose samples go on meanwhile, and without a hold: a
	// pause must not wait for it.
	act.lastCheck.Go(func() {
		s.logSilentGuestEvidence(vmm, wake, act)
		if !s.sandboxGuestDead(vmm, wake, act, st) || !kill {
			return
		}
		if !act.tryHold() {
			// A pause began since the check last looked. It can fail and
			// leave the VM running: judge the guest afresh.
			st.guestAnswered()
			return
		}
		defer act.release()
		if act.gone.Load() || act.closing.Load() || !sandboxGuestAwake(vmm, wake.Instance) {
			st.guestAnswered() // Paused or ending since: judge it afresh.
			return
		}
		if !killer.KillSandboxVM(wake.Instance) {
			s.log.Warn("sandbox: the dead guest's VM process was not ended", "instance", wake.Instance, "sandbox_id", wake.SandboxID)
		}
	})
}

// sandboxGuestLastCheck asks a guest until it answers or ctx ends.
// *fcvm.Manager implements it.
type sandboxGuestLastCheck interface {
	SandboxGuestAnswers(ctx context.Context, instance, sandboxID string) error
}

// sandboxLastCheckPoll is how often the last check looks whether the VM was
// frozen or paused, or its session ended.
var sandboxLastCheckPoll = 250 * time.Millisecond

// sandboxGuestDead is the last check of a guest that stopped answering. It
// reports true once the guest was asked for SandboxGuestLastCheckSec without
// an answer. Only time the VM was awake counts: a frozen or paused guest
// cannot answer, and the idle ladder may pause a hung one again and again.
// An answer, to this or to a disk reading, starts the misses again; so does a
// session that ends or pauses, which leaves nothing to decide.
func (s *Server) sandboxGuestDead(vmm sandboxStatsVMM, wake fcvm.SandboxWakeRequest, act *sandboxActivity, st *sandboxStats) bool {
	asker, ok := vmm.(sandboxGuestLastCheck)
	if !ok {
		return true
	}
	const limit = api.SandboxGuestLastCheckSec * time.Second
	var asked time.Duration
	var err error
	for asked < limit {
		if act.leaving() {
			st.guestAnswered()
			return false
		}
		if !sandboxGuestAwake(vmm, wake.Instance) {
			select {
			case <-act.done:
			case <-time.After(sandboxLastCheckPoll):
			}
			continue
		}
		if !st.guestSilent() {
			break
		}
		var took time.Duration
		var cut bool
		took, cut, err = askSandboxGuest(vmm, asker, wake, act, limit-asked)
		asked += took
		if err == nil {
			st.guestAnswered()
			break
		}
		if !cut {
			break // Refused outright, or out of time.
		}
	}
	if !st.guestSilent() {
		s.log.Warn("sandbox: the guest is alive", "instance", wake.Instance, "sandbox_id", wake.SandboxID, "asked_ms", asked.Milliseconds())
		return false
	}
	s.log.Warn("sandbox: the guest is dead", "instance", wake.Instance, "sandbox_id", wake.SandboxID,
		"asked_ms", asked.Milliseconds(), "err", err)
	return true
}

// askSandboxGuest asks the guest for up to limit and reports how long it was
// asked, and whether that was cut short because the VM froze or paused, or
// the session is ending.
func askSandboxGuest(vmm sandboxStatsVMM, asker sandboxGuestLastCheck, wake fcvm.SandboxWakeRequest, act *sandboxActivity,
	limit time.Duration) (took time.Duration, cut bool, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	var watch sync.WaitGroup
	watch.Go(func() {
		t := time.NewTicker(sandboxLastCheckPoll)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-act.done:
			case <-t.C:
				if !act.leaving() && sandboxGuestAwake(vmm, wake.Instance) {
					continue
				}
			}
			cut = true
			cancel()
			return
		}
	})
	begun := time.Now()
	err = asker.SandboxGuestAnswers(ctx, wake.Instance, wake.SandboxID)
	took = time.Since(begun)
	cancel()
	watch.Wait() // It writes cut.
	return took, cut, err
}

// sandboxGuestAwake reports whether the guest can answer without being
// thawed or resumed: not frozen, not quiet-paused. The caller holds the
// activity, so no pause starts meanwhile; a freeze still can, which the
// dial's short timeout bounds.
func sandboxGuestAwake(vmm sandboxStatsVMM, instance string) bool {
	if frozen, _ := vmm.FrozenState(instance); frozen {
		return false
	}
	return !vmm.QuietPauseReport(instance).Paused
}

// SandboxStats answers a session VM's samples (ADR-20261214155209 §2).
func (s *Server) SandboxStats(_ context.Context, req *vmmdpb.SandboxStatsRequest) (*vmmdpb.SandboxStatsResponse, error) {
	act := s.sandboxActivityFor(req.GetInstance())
	if req.GetInstance() == "" || act == nil || act.sandboxID != req.GetSandboxId() {
		return nil, status.Error(codes.NotFound, "no such sandbox session")
	}
	if act.gone.Load() || act.closing.Load() {
		// Paused, moved or closing: its VM is gone or going.
		return nil, status.Error(codes.NotFound, "no such sandbox session")
	}
	if act.stats == nil {
		return nil, status.Error(codes.Unimplemented, "this vmmd samples no sandbox stats")
	}
	frozen := false
	if vmm, ok := s.vmm.(sandboxStatsVMM); ok {
		// A quiet-paused VM is as still as a frozen one; both wake on a call.
		frozen, _ = vmm.FrozenState(req.GetInstance())
		frozen = frozen || vmm.QuietPauseReport(req.GetInstance()).Paused
	}
	return act.stats.response(frozen), nil
}
