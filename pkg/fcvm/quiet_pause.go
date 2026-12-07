package fcvm

// Quiet pause (ADR-1151). vmmd pauses an eligible running instance's vCPUs
// once it has had no forwarded request, stream or tail task for its
// QuietPauseAfter, and resumes it when the next request arrives. The
// instance stays live and RUNNING in schedd's view: nothing is
// snapshotted, reclaimed or written to the database, and billing is
// unchanged. A quiet-paused VM costs no host CPU, so schedd can stop
// counting its vCPUs toward the node's active vCPU.
//
// Ordering. A pause sets quietState.paused before its last activity check
// and before the Firecracker call, all under quietState.mu. A request
// marks activity first and then calls QuietResume: either the pause sees
// the request and backs off, or the request sees paused and waits on the
// lock until the pause finishes, then resumes the VM. Operations that need
// a running guest (snapshot, freeze, migration, stop) register their
// instance flight first and then call QuietResume, so the pass that
// checks for flights either sees theirs or is resumed by it.
//
// Observe mode runs the same pass and the same ordering on
// quietState.observing instead of paused, and never calls Firecracker: it
// only measures the pauses quiet pause would make on the node.
//
// Lock order: quietState.mu, then Manager.mu. quietMu is a leaf.

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	// DefaultQuietPauseTick is how often the pause pass looks for idle
	// instances. It bounds how far past QuietPauseAfter a pause lands.
	DefaultQuietPauseTick = 250 * time.Millisecond
	// quietVMMTimeout bounds one Firecracker pause or resume call; both take
	// well under a millisecond when the VMM is healthy.
	quietVMMTimeout = 2 * time.Second
)

// QuietActivity reports per-instance request activity. vmmd's activity
// tracker (pkg/fcvm/activity) implements it: inflight counts forwarded
// requests and streams, and since is when the last of them ended.
type QuietActivity interface {
	Quiet(instance string) (inflight int64, since time.Time, ok bool)
}

// QuietPauseConfig turns quiet pause on.
type QuietPauseConfig struct {
	Activity QuietActivity
	Metrics  *QuietPauseMetrics
	// Tick is the pause pass period; zero means DefaultQuietPauseTick.
	Tick time.Duration
	// Observe runs the pause pass without pausing anything. It records when
	// each eligible instance would have been paused and for how long
	// (vmmd_quiet_pause_observed_*), so an operator can measure quiet pause
	// on a node's real traffic before turning it on. An observed instance
	// keeps running, and nothing reports it as paused: probes, admission and
	// the pause ledger see a running instance.
	Observe bool
}

// WithQuietPause enables quiet pause. Without it RunQuietPause returns at
// once and QuietResume never finds a paused instance.
func (m *Manager) WithQuietPause(cfg QuietPauseConfig) *Manager {
	m.quietActivity = cfg.Activity
	m.quietMetrics = cfg.Metrics
	m.quietObserve = cfg.Observe
	m.quietTick = cfg.Tick
	if m.quietTick <= 0 {
		m.quietTick = DefaultQuietPauseTick
	}
	return m
}

// quietPauser is the VMM capability quiet pause needs; resume uses
// VMM.ResumeVM.
type quietPauser interface {
	PauseVM(ctx context.Context, l Lease) error
}

// quietState is one live incarnation's pause state. schedd reuses an
// instance id when it wakes the instance again, so the state remembers the
// *Instance it describes and is discarded when the id comes back as a new VM.
type quietState struct {
	inst *Instance
	mu   sync.Mutex
	// paused is set before the Firecracker pause call so a request that
	// races the pause waits on mu instead of reaching a guest that is
	// about to stop.
	paused atomic.Bool
	// epoch counts pauses and resumes, so a probe can tell that the guest
	// was paused at some point while the probe ran.
	epoch atomic.Uint64
	// since is when the current pause took effect; it stays zero while a
	// failed pause leaves the guest's state unknown. Guarded by mu.
	since time.Time
	// lastStarted and lastEnded bound the most recent completed pause, and
	// pausedTotal sums every completed pause of this incarnation on the
	// monotonic clock (ADR-20261023171905). Guarded by mu.
	lastStarted, lastEnded time.Time
	pausedTotal            time.Duration
	// seenAt is when the pause pass first saw this incarnation. Idleness is
	// never measured from before it: the activity tracker keys on the
	// instance id, so its last request may belong to an earlier VM.
	seenAt time.Time
	// observing is set, in observe mode, while the instance would be
	// paused, from observedSince (guarded by mu). Like paused, it is set
	// before the last idle check, so a racing request either backs the
	// observation off or ends it in QuietResume.
	observing     atomic.Bool
	observedSince time.Time
	// cold is the idle ladder's L3/L4 compression record (idle_compress.go).
	cold coldState
}

// quietPauseAfterFor is the quiet pause delay an instance gets. Instances
// whose traffic or lifecycle does not pass through vmmd's forward path are
// never quiet-paused: private-network peers talk guest to guest, warm-pool
// entries are already paused, and execution, app-task, qualification and
// builder VMs are not request-driven. A sandbox session VM is execution-only
// but driven by its calls, which pass through vmmd (ADR-20261027090013 §5).
func quietPauseAfterFor(req WakeRequest, qualificationOnly bool) time.Duration {
	if req.QuietPauseAfter <= 0 || (req.ExecutionOnly && req.sandboxID == "") || req.AppTaskOnly || qualificationOnly ||
		req.KeepPaused || req.ExportDir != "" || req.PrivateNetworkID != "" {
		return 0
	}
	return req.QuietPauseAfter
}

// quietEligibleLocked reports whether a live instance may be quiet-paused
// now. A frozen instance (ADR-1151) is already paused, and its pause belongs
// to Freeze and Thaw. The caller holds m.mu.
func (m *Manager) quietEligibleLocked(id string, inst *Instance) bool {
	if inst == nil || m.quietPauseAfter(inst) <= 0 || inst.Paused || inst.Frozen || inst.IsJob ||
		(inst.ExecutionOnly && inst.SandboxID == "") || inst.AppTaskOnly || inst.QualificationOnly || inst.TailCount > 0 {
		return false
	}
	if functionExecutionBusy(inst) || functionMigrationActive(inst) {
		return false
	}
	if _, busy := m.instanceFlights[id]; busy {
		return false
	}
	// Startup is not over until the runtime's framework-ready receipt is
	// recorded; its loop polls the guest until then.
	if m.frameworkReadyRuns[id] != nil {
		return false
	}
	return m.instanceStops[id] == nil && m.pendingCleanup[id] == nil
}

type quietCandidate struct {
	id    string
	inst  *Instance
	after time.Duration
	// agent marks an agent run waiting on the model (agent_wait_pause.go),
	// which has its own eligibility and idle rule.
	agent bool
	// guarded marks an app the idle ladder pauses behind its activity guard
	// (idle_ladder_apps.go): it is idle only when the guard agrees.
	guarded bool
}

// RunQuietPause pauses idle eligible instances every tick until ctx ends.
func (m *Manager) RunQuietPause(ctx context.Context) {
	if m.quietActivity == nil && !m.agentWaitOn() {
		return
	}
	if _, ok := m.vmm.(quietPauser); !ok && !m.quietObserve {
		m.log.Warn("quiet pause: VMM cannot pause; quiet pause stays off")
		return
	}
	ticker := time.NewTicker(m.quietTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.quietPausePass(ctx, time.Now())
		}
	}
}

// quietPausePass pauses every eligible instance that has been idle for its
// QuietPauseAfter, and forgets state for instances that are gone.
func (m *Manager) quietPausePass(ctx context.Context, now time.Time) {
	m.mu.Lock()
	candidates := make([]quietCandidate, 0, len(m.live))
	live := make(map[string]*Instance, len(m.live))
	for id, inst := range m.live {
		live[id] = inst
		switch {
		case m.quietActivity != nil && m.quietEligibleLocked(id, inst):
			candidates = append(candidates, quietCandidate{id: id, inst: inst, after: m.quietPauseAfter(inst), guarded: inst.QuietPauseAfter <= 0})
		case m.agentWaitEligibleLocked(id, inst):
			candidates = append(candidates, quietCandidate{id: id, inst: inst, after: inst.AgentWaitPauseAfter, agent: true})
		}
	}
	m.mu.Unlock()

	for _, c := range candidates {
		if c.agent {
			// Observe mode is ADR-1151's; agent_wait_pause always pauses.
			m.agentWaitSample(c.id, c.after, now)
			m.quietPauseOne(ctx, c, now)
			continue
		}
		if m.quietObserve {
			m.quietObserveOne(c, now)
			continue
		}
		m.quietPauseOne(ctx, c, now)
	}

	paused, observed, agentPaused := 0, 0, 0
	m.quietMu.Lock()
	for id, st := range m.quietStates {
		if live[id] != st.inst {
			delete(m.quietStates, id)
			continue
		}
		if st.paused.Load() {
			if st.inst.AgentRunOnly {
				agentPaused++
			} else {
				paused++
			}
		}
		if st.observing.Load() {
			observed++
		}
	}
	m.quietMu.Unlock()
	m.quietMetrics.setPaused(paused)
	m.quietMetrics.setObserved(observed)
	m.agentWaitMetrics.setPaused(agentPaused)
}

// quietObserveOne records, in observe mode, that an idle eligible instance
// would be paused now, without pausing it. Like a pause, it announces the
// observation before its last idle check, so a request that marks activity
// either backs it off here or ends it in QuietResume, where the guest would
// have resumed.
func (m *Manager) quietObserveOne(c quietCandidate, now time.Time) {
	st := m.quietStateFor(c.id, c.inst, now)
	if st.observing.Load() || !m.quietIdle(c.id, st, c.after, now) {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.observing.Load() {
		return
	}
	st.observing.Store(true)
	m.mu.Lock()
	inst := m.live[c.id]
	eligible := inst == c.inst && m.quietEligibleLocked(c.id, inst)
	m.mu.Unlock()
	if !eligible || !m.quietIdle(c.id, st, c.after, now) {
		st.observing.Store(false)
		return
	}
	st.observedSince = time.Now()
	m.quietMetrics.observeWouldPause()
}

// endQuietObservation ends an observed pause where the guest would have
// resumed, and records how long it would have stayed paused.
func (m *Manager) endQuietObservation(st *quietState) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.observing.Load() {
		return
	}
	st.observing.Store(false)
	m.quietMetrics.observeWouldResume(st.inst.Lease, time.Since(st.observedSince))
	st.observedSince = time.Time{}
}

// quietStateFor returns the pause state of this incarnation of id, starting
// a fresh one when the id belongs to a new VM.
func (m *Manager) quietStateFor(id string, inst *Instance, now time.Time) *quietState {
	m.quietMu.Lock()
	defer m.quietMu.Unlock()
	if m.quietStates == nil {
		m.quietStates = make(map[string]*quietState)
	}
	st := m.quietStates[id]
	if st == nil || st.inst != inst {
		st = &quietState{inst: inst, seenAt: now}
		m.quietStates[id] = st
	}
	return st
}

// quietStateIfAny returns the pause state of the live incarnation of id, or
// nil. State left by an earlier VM with the same id does not count.
func (m *Manager) quietStateIfAny(id string) *quietState {
	m.quietMu.Lock()
	st := m.quietStates[id]
	m.quietMu.Unlock()
	if st == nil {
		return nil
	}
	m.mu.Lock()
	current := m.live[id] == st.inst
	m.mu.Unlock()
	if !current {
		return nil
	}
	return st
}

// quietIdle reports whether this incarnation has had nothing in flight for
// at least after: since its last request ended, and since the pause pass
// first saw it.
func (m *Manager) quietIdle(id string, st *quietState, after time.Duration, now time.Time) bool {
	inflight, since, seen := m.quietActivity.Quiet(id)
	if inflight > 0 {
		return false
	}
	ref := st.seenAt
	if seen && since.After(ref) {
		ref = since
	}
	return now.Sub(ref) >= after
}

func (m *Manager) quietPauseOne(ctx context.Context, c quietCandidate, now time.Time) {
	pauser, ok := m.vmm.(quietPauser)
	if !ok {
		return
	}
	st := m.quietStateFor(c.id, c.inst, now)
	if st.paused.Load() || !m.candidateIdle(c, st, now) {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.paused.Load() {
		return
	}
	// Announce the pause first: from here a request that marks activity
	// either shows up in the checks below or waits on st.mu to resume.
	st.paused.Store(true)
	m.mu.Lock()
	inst := m.live[c.id]
	eligible := inst == c.inst && m.candidateEligibleLocked(c, inst)
	var lease Lease
	if eligible {
		lease = inst.Lease
	}
	m.mu.Unlock()
	if !eligible || !m.candidateIdle(c, st, now) {
		st.paused.Store(false)
		return
	}
	// The bridges must agree too (connection-survival ADR P1d): from here
	// their gates hold new work until a resume reopens them.
	if !m.quiesceBridges(ctx, c.id, c.after) {
		st.paused.Store(false)
		return
	}
	pauseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), quietVMMTimeout)
	err := pauser.PauseVM(pauseCtx, lease)
	cancel()
	if err != nil {
		m.observePauseOutcome(c, "error")
		// The call can fail after Firecracker paused the guest: the timeout
		// can fire late, and the API client resends a request after a
		// transport error. Resume so the guest is known to run; ResumeVM
		// treats a running VM as success.
		resumeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), quietVMMTimeout)
		rerr := m.resumeWithRehearsalNetwork(resumeCtx, c.inst)
		cancel()
		if rerr != nil {
			// The guest may still be paused. It stays marked paused, with no
			// start, so the next request resumes it first and the pause
			// ledger never counts it as unbilled time.
			m.log.Warn("quiet pause: pause failed, then the resume after it failed; the next request resumes the guest",
				"instance", c.id, "err", err, "resume_err", rerr)
			return
		}
		m.reopenBridges(context.WithoutCancel(ctx), c.id)
		st.paused.Store(false)
		st.epoch.Add(1)
		m.log.Warn("quiet pause: pause failed; instance keeps running", "instance", c.id, "err", err)
		return
	}
	st.since = time.Now()
	st.epoch.Add(1)
	m.observePauseOutcome(c, "paused")
}

// observePauseOutcome counts a pause under the series of its rule.
func (m *Manager) observePauseOutcome(c quietCandidate, outcome string) {
	if c.agent {
		m.agentWaitMetrics.observePause(outcome)
		return
	}
	m.quietMetrics.observePause(outcome)
}

// QuietResume resumes a quiet-paused instance and returns once its vCPUs
// run. It is a no-op for an instance that is not paused, and for a frozen
// one (ADR-1151): only Thaw resumes a frozen guest, after schedd admits it.
// Callers mark activity (or register their instance flight) before calling
// it. The resume outlives the caller's cancellation: a half-done resume
// would leave the next request to find the guest still paused. In observe
// mode it ends the instance's observed pause instead.
func (m *Manager) QuietResume(ctx context.Context, instance string) error {
	_, err := m.quietResume(ctx, instance)
	return err
}

// quietResume is QuietResume, also reporting whether it resumed the guest.
func (m *Manager) quietResume(ctx context.Context, instance string) (bool, error) {
	st := m.quietStateIfAny(instance)
	if st == nil {
		return false, nil
	}
	if st.observing.Load() {
		m.endQuietObservation(st)
	}
	if !st.paused.Load() {
		return false, nil
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.paused.Load() {
		return false, nil
	}
	m.mu.Lock()
	inst := m.live[instance]
	var lease Lease
	frozen := false
	if inst != nil {
		lease, frozen = inst.Lease, inst.Frozen
	}
	m.mu.Unlock()
	if inst == nil || inst != st.inst {
		// Gone, or replaced by a new VM that was never paused: teardown owns
		// the old process.
		st.paused.Store(false)
		return false, nil
	}
	if frozen {
		return false, nil
	}
	m.mu.Lock()
	migrating := functionMigrationActive(inst)
	m.mu.Unlock()
	if migrating {
		return false, ErrInstanceBusy
	}
	wake := m.startColdWake(st, inst)
	started := time.Now()
	resumeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), quietVMMTimeout)
	err := m.ensureRehearsalNetwork(resumeCtx, inst)
	if err == nil {
		err = m.vmm.ResumeVM(resumeCtx, lease)
	}
	cancel()
	if err != nil {
		if inst.AgentRunOnly {
			m.agentWaitMetrics.observePause("resume_error")
		} else {
			m.quietMetrics.observeResumeError()
		}
		return false, fmt.Errorf("quiet resume %s: %w", instance, err)
	}
	if !st.since.IsZero() {
		st.lastStarted, st.lastEnded = st.since, time.Now()
		st.pausedTotal += st.lastEnded.Sub(st.lastStarted)
	}
	// The guest runs: let the work the bridges held through.
	m.reopenBridges(context.WithoutCancel(ctx), instance)
	st.paused.Store(false)
	st.since = time.Time{}
	st.epoch.Add(1)
	m.resumedColdWake(st, inst, wake, time.Since(started))
	if inst.AgentRunOnly {
		m.agentWaitMetrics.observeResume(time.Since(started))
	} else {
		m.quietMetrics.observeResume(time.Since(started))
	}
	return true, nil
}

// quietResumeBestEffort resumes a quiet-paused instance before an
// operation that needs a running guest, logging rather than failing: the
// operation's own error is more useful than this one.
func (m *Manager) quietResumeBestEffort(ctx context.Context, instance string) {
	if err := m.QuietResume(ctx, instance); err != nil {
		m.log.Warn("quiet pause: resume before operation failed", "instance", instance, "err", err)
	}
}

// QuietPauseState reports whether an instance is quiet-paused and since
// when, for InstanceStats.
func (m *Manager) QuietPauseState(instance string) (paused bool, since time.Time) {
	st := m.quietStateIfAny(instance)
	if st == nil || !st.paused.Load() {
		return false, time.Time{}
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.paused.Load() {
		return false, time.Time{}
	}
	return true, st.since
}

// QuietPauseReport is the quiet pause record of an instance's live
// incarnation that vmmd reports in InstanceStats. schedd keeps the pauses
// in the ledger meterd subtracts from billed seconds (ADR-20261023171905).
type QuietPauseReport struct {
	// Paused and Since describe the current pause; Since is zero unless
	// Paused, and while a failed pause leaves the guest's state unknown
	// (the next resume settles it, and no pause is recorded).
	Paused bool
	Since  time.Time
	// LastStarted and LastEnded bound the most recent completed pause;
	// both are zero until the first resume.
	LastStarted, LastEnded time.Time
	// PausedTotal sums this incarnation's completed pauses.
	PausedTotal time.Duration
}

// QuietPauseReport returns the quiet pause record of instance's live
// incarnation. An instance without one, or replaced by a new VM, reports
// the zero record.
func (m *Manager) QuietPauseReport(instance string) QuietPauseReport {
	st := m.quietStateIfAny(instance)
	if st == nil {
		return QuietPauseReport{}
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	r := QuietPauseReport{LastStarted: st.lastStarted, LastEnded: st.lastEnded, PausedTotal: st.pausedTotal}
	if st.paused.Load() {
		r.Paused, r.Since = true, st.since
	}
	return r
}

// QuietGate lets a host-side probe loop skip a quiet-paused guest. A probe
// reads it before probing and again after: if the guest was paused at
// either point, or the epoch moved in between, the outcome says nothing
// about the guest's health and must be dropped.
func (m *Manager) QuietGate(instance string) (paused bool, epoch uint64) {
	st := m.quietStateIfAny(instance)
	if st == nil {
		return false, 0
	}
	return st.paused.Load(), st.epoch.Load()
}

// QuietPauseMetrics owns the ADR-1151 quiet pause series.
type QuietPauseMetrics struct {
	pauses  *prometheus.CounterVec
	resumes prometheus.Histogram
	errors  prometheus.Counter
	paused  prometheus.Gauge

	// Observe mode: the pauses quiet pause would have made.
	observedPauses    prometheus.Counter
	observedDurations prometheus.Histogram
	observedMBSeconds *prometheus.CounterVec
	observed          prometheus.Gauge
}

// NewQuietPauseMetrics registers vmmd_quiet_pause_total,
// vmmd_quiet_resume_seconds, vmmd_quiet_resume_errors_total,
// vmmd_quiet_paused_instances and the observe mode series
// (vmmd_quiet_pause_observed_*) on reg.
func NewQuietPauseMetrics(reg prometheus.Registerer) *QuietPauseMetrics {
	resumes := prometheus.NewHistogram(prometheus.HistogramOpts{
		Name:    "vmmd_quiet_resume_seconds",
		Help:    "Time to resume a quiet-paused instance when a request arrives (ADR-1151).",
		Buckets: []float64{0.0001, 0.00025, 0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.5},
	})
	m := &QuietPauseMetrics{
		pauses: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "vmmd_quiet_pause_total",
			Help: "Quiet pause attempts by outcome (paused, error) (ADR-1151).",
		}, []string{"outcome"}),
		resumes: resumes,
		errors: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "vmmd_quiet_resume_errors_total",
			Help: "Quiet resumes that failed; the request that triggered one fails or retries (ADR-1151).",
		}),
		paused: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "vmmd_quiet_paused_instances",
			Help: "Instances held quiet-paused between requests on this node (ADR-1151).",
		}),
		observedPauses: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "vmmd_quiet_pause_observed_total",
			Help: "Pauses quiet pause would have made in observe mode (quiet_pause_observe); nothing was paused (ADR-1151).",
		}),
		observedDurations: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "vmmd_quiet_pause_observed_pause_seconds",
			Help:    "How long each observed pause would have lasted, from the pause to the request or operation that would have resumed it (ADR-1151).",
			Buckets: []float64{1, 2, 5, 10, 20, 30, 60, 120, 300, 600, 1800, 3600},
		}),
		observedMBSeconds: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "vmmd_quiet_pause_observed_mb_seconds_total",
			Help: "Billable MB-seconds (VM RAM + 8 MB) of completed observed pauses, by plan: what unbilled quiet pause (ADR-20261023171905) would not have billed.",
		}, []string{"plan"}),
		observed: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "vmmd_quiet_pause_observed_instances",
			Help: "Instances observe mode would hold quiet-paused on this node right now (ADR-1151).",
		}),
	}
	reg.MustRegister(m.pauses, resumes, m.errors, m.paused,
		m.observedPauses, m.observedDurations, m.observedMBSeconds, m.observed)
	return m
}

func (q *QuietPauseMetrics) observeWouldPause() {
	if q != nil {
		q.observedPauses.Inc()
	}
}

// observeWouldResume records one completed observed pause of a VM.
func (q *QuietPauseMetrics) observeWouldResume(l Lease, d time.Duration) {
	if q == nil {
		return
	}
	q.observedDurations.Observe(d.Seconds())
	if l.MemoryMaxMiB > 0 {
		q.observedMBSeconds.WithLabelValues(string(l.Plan)).Add(float64(l.MemoryMaxMiB+api.PerVMOverheadMB) * d.Seconds())
	}
}

func (q *QuietPauseMetrics) setObserved(n int) {
	if q != nil {
		q.observed.Set(float64(n))
	}
}

func (q *QuietPauseMetrics) observePause(outcome string) {
	if q != nil {
		q.pauses.WithLabelValues(outcome).Inc()
	}
}

func (q *QuietPauseMetrics) observeResume(d time.Duration) {
	if q != nil {
		q.resumes.Observe(d.Seconds())
	}
}

func (q *QuietPauseMetrics) observeResumeError() {
	if q != nil {
		q.errors.Inc()
	}
}

func (q *QuietPauseMetrics) setPaused(n int) {
	if q != nil {
		q.paused.Set(float64(n))
	}
}
