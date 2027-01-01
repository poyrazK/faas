package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Supervisor runs the customer app and restarts it on crash up to Max times,
// then gives up so the VM exits (spec §4.8). The process start is injected so the
// restart policy is unit-tested without spawning anything.
//
// ADR-051 Phase 4: the characterize probe (characterize_linux.go) needs to
// observe the running app's PID + captured exit code from OUTSIDE the
// supervisor loop. We expose that state via the LastCmd / LastExitCode
// atomic pair — the characterize probe reads them under a short spin, and
// the boot() glue waits on Run()'s return the same way it always has.
type Supervisor struct {
	Max     int                          // max restarts after the initial start
	Policy  string                       // restart policy; empty preserves on-failure
	Start   func() error                 // runs the app to completion; nil = clean exit
	OnCrash func(attempt int, err error) // optional hook for logging/backoff
	// OnCleanExit runs when the workload exits 0 on its own and the policy
	// does not restart it. Its console line is the only evidence the host
	// has that the customer's process ran and ended, rather than the guest
	// failing (deploy-path review P4).
	OnCleanExit func()
	// stopSignal and stopGrace are the per-workload graceful shutdown
	// contract. The main workload derives these from its AppManifest;
	// sidecars use the OCI/PID-1 defaults until their image manifest is
	// projected into the workload roster.
	stopSignal syscall.Signal
	stopGrace  time.Duration
	// onStart and onHealthy are lifecycle hooks used by the workload roster
	// scheduler. They are fired once per supervisor lifetime, after the child
	// has started and after its startup gate respectively.
	onStart   func() //nolint:unused // invoked by Linux workload supervision.
	onHealthy func() //nolint:unused // invoked by Linux workload supervision.
	// onHealth reports sidecar lifecycle transitions to the host event proxy.
	// It is intentionally best-effort and is only wired for long-running
	// sidecars by the Linux workload roster.
	onHealth func(status, reason string) //nolint:unused

	// LastCmd tracks the *exec.Cmd the supervisor most-recently forked,
	// swapped atomically on every restart. nil until the first fork.
	// Read by characterize_linux.go's AppPID() callback.
	lastCmd atomic.Pointer[exec.Cmd]
	// wait is the current command's shared wait (waitCmd).
	waitMu sync.Mutex
	wait   *commandWait
	// workloadLeaf is the cgroup v2 leaf the workload last started in (empty
	// for the root cgroup). The healthcheck poll joins it so probes share the
	// workload's resource scope.
	workloadLeaf atomic.Pointer[string] //nolint:unused // set by Linux workload launch.
	// lastExitCode is the terminal exit code observed when Run stops.
	// exitObserved distinguishes its zero value from a clean exit.
	lastExitCode atomic.Int64
	// exitObserved separates the valid exit code 0 from atomic.Int64's zero
	// value. Without this bit a running process looks like it already exited
	// successfully and characterization can misclassify it as a job.
	exitObserved atomic.Bool
	// lastLog is the supervisor's stdout/stderr ring buffer, allocated
	// lazily on the first LogBuffer() call. Reset on every restart by
	// TrackCommand (see TrackCommand's doc comment for the reset-
	// before-store ordering rationale). Read by characterize_linux.go's
	// RingBufferTail() callback via LogTail() to populate the report's
	// LogTail field for the deploy row.
	//
	// atomic.Pointer matches lastCmd above — Supervisor stays
	// non-copyable per the copylocks/atomic noCopy invariant. The
	// lazy-allocation pattern means a Supervisor that never has its
	// log buffer read pays zero allocation cost (matters for tests
	// that exercise the supervisor with no characterize probe).
	lastLog atomic.Pointer[ringBuffer]
	// lastRunErr (issue #463 / ADR-069 / PR-B) is the terminal
	// error from the most-recent Run() invocation. The orchestrator
	// (runWorkloads) reads this after WaitGroup.Wait() to surface
	// the main workload's terminal state. nil = clean exit or
	// never ran.
	lastRunErr atomic.Pointer[error]

	// stopOnce (M-2 / //code-review PR #1202 finding #6) guards
	// against duplicate Stop() calls (a manifest that declares two
	// stop-signals, a context cancel + signal race, etc.). Without
	// it, two Stop() invocations could send SIGTERM twice (the
	// second racing the SIGKILL escalation timer) and confuse the
	// customer's signal handler.
	//
	// Per-supervisor (NOT package-level): guest-init runs multiple
	// Supervisor instances concurrently (the main workload + each
	// sidecar workload, ADR-069 PR-B). A package-level Once would
	// be a single gate shared across every supervisor — the FIRST
	// supervisor to call Stop() would consume the Once and every
	// OTHER supervisor's Stop() would silently become a no-op,
	// leaking the sidecars. Per-supervisor Once scopes the
	// idempotency to "this one workload's stop sequence" which is
	// what the contract actually means.
	stopOnce sync.Once

	// stopRequested is set before the graceful-stop sequence starts. The
	// supervisor checks it after Start returns so an intentional SIGTERM does
	// not get mistaken for a crash and restarted under an `always` policy.
	stopRequested atomic.Bool
	// restartRequested marks the current child's exit as an intentional
	// restart (ADR-740 developer live patch). It bypasses the restart policy
	// and never counts against Max.
	restartRequested atomic.Bool
	// Runtime secret delivery is fenced to the command generation. Process is
	// published only after cmd.Start, never read concurrently with it.
	startSignalMu      sync.Mutex
	runtimeSecretStart *runtimeSecretProcessStart
	startedOnce        sync.Once //nolint:unused // Linux lifecycle callbacks.
	healthyOnce        sync.Once //nolint:unused // Linux lifecycle callbacks.
}

type runtimeSecretProcessStart struct {
	cmd       *exec.Cmd
	process   *os.Process
	secrets   map[string]string
	revision  string
	readyPath string
	healthy   bool
	notified  bool
}

func (s *Supervisor) markStarted() { //nolint:unused // Linux lifecycle callbacks.
	if s == nil {
		return
	}
	s.startSignalMu.Lock()
	if start := s.runtimeSecretStart; start != nil {
		start.process = start.cmd.Process
	}
	s.startSignalMu.Unlock()
	s.startedOnce.Do(func() {
		if s.onStart != nil {
			s.onStart()
		}
	})
}

func (s *Supervisor) markHealthy() { //nolint:unused // called by Linux workload supervision.
	if s != nil {
		s.startSignalMu.Lock()
		if start := s.runtimeSecretStart; start != nil {
			start.healthy = true
		}
		s.startSignalMu.Unlock()
		s.healthyOnce.Do(func() {
			if s.onHealthy != nil {
				s.onHealthy()
			}
		})
	}
}

func (s *Supervisor) reportHealth(status, reason string) { //nolint:unused // called by Linux workload supervision.
	if s != nil && s.onHealth != nil {
		s.onHealth(status, reason)
	}
}

// LastExitCode returns -1 while Run has no terminal outcome; otherwise it
// returns the final exit code after the restart policy is exhausted.
// Thread-safe.
func (s *Supervisor) LastExitCode() int {
	if s == nil || !s.exitObserved.Load() {
		return -1
	}
	return int(s.lastExitCode.Load())
}

// LastExitStatus reports the terminal exit code and whether Run has reached a
// terminal outcome. The bool distinguishes a clean exit (code 0) from the
// atomic field's zero value while the workload is still running.
func (s *Supervisor) LastExitStatus() (int, bool) {
	if s == nil || !s.exitObserved.Load() {
		return 0, false
	}
	return int(s.lastExitCode.Load()), true
}

// TrackCommand records the *exec.Cmd the supervisor most-recently
// forked, swapped atomically on every restart. Read by
// characterize_linux.go's AppPID() callback via LastAppPID.
// Invariant: callers call TrackCommand exactly once per fork
// (runAppWithEnv at guest/init/main_linux.go) — the same scope
// that calls cmd.Run(). A forked-but-not-tracked cmd means
// LastAppPID returns -1 and the characterize probe's bind-wait
// times out (correctly classified as `job`).
//
// Also resets the log ring buffer (if allocated) so the new fork
// starts a fresh 64 KiB window. Reset-before-store ordering: a
// concurrent LastAppPID+LogTail reader that sees the new PID will
// also see the empty buffer, never the previous restart's bytes
// paired with the new PID. The characterize probe spins anyway, so
// either ordering is "correct"; reset-before-store is the slightly
// safer pairing for operators reading the LogTail audit.
func (s *Supervisor) TrackCommand(cmd *exec.Cmd) {
	s.resetLog() // fresh window per restart (Slice A PR-B contract)
	s.startSignalMu.Lock()
	s.runtimeSecretStart = nil
	s.lastCmd.Store(cmd)
	s.startSignalMu.Unlock()
}

// commandWait is the one Wait call for a command, and its result.
type commandWait struct {
	cmd  *exec.Cmd
	once sync.Once
	err  error
}

// waitCmd waits for the workload to exit. Run and Stop both need to know, and
// exec.Cmd.Wait must not be called twice at once: os/exec hands the result of
// copying a sidecar's output to one caller only, so the other could block
// forever. That made Stop sit out its whole grace period and kept the VM of a
// crashed app up.
func (s *Supervisor) waitCmd(cmd *exec.Cmd) error {
	if s == nil {
		return cmd.Wait() // run without a supervisor: nobody else waits
	}
	s.waitMu.Lock()
	if s.wait == nil || s.wait.cmd != cmd {
		s.wait = &commandWait{cmd: cmd}
	}
	wait := s.wait
	s.waitMu.Unlock()
	wait.once.Do(func() { wait.err = cmd.Wait() })
	return wait.err
}

// LastAppPID returns the PID of the most-recently-forked customer
// app, or -1 if the supervisor hasn't forked yet.
func (s *Supervisor) LastAppPID() int {
	if cmd := s.lastCmd.Load(); cmd != nil && cmd.Process != nil {
		return cmd.Process.Pid
	}
	return -1
}

// LogBuffer returns an io.Writer that captures bytes written to it
// into the supervisor's ring buffer. The buffer is allocated on the
// first call (lazy); subsequent calls return the same buffer so the
// customer's stdout/stderr pipes share a single capture window per
// fork. The returned writer is goroutine-safe (the underlying
// ringBuffer holds a sync.Mutex).
//
// runAppWithEnv (guest/init/main_linux.go) wraps this writer in an
// io.MultiWriter(os.Stdout, ...) so live console output survives —
// operators watching journalctl -u faas-vmmd still see the boot log
// streaming. The ring buffer captures a copy for the characterize
// report's LogTail field.
func (s *Supervisor) LogBuffer() io.Writer {
	// Fast path: buffer already allocated.
	if rb := s.lastLog.Load(); rb != nil {
		return rb
	}
	// Slow path: allocate and CAS-store. The loop is wait-free for
	// the common case where no concurrent caller raced us; in the
	// contended case (two goroutines call LogBuffer() concurrently
	// for the first time), exactly one wins the CAS and the other
	// loads the winner's buffer on retry.
	rb := newRingBuffer(api.LogRingBufferBytes)
	if s.lastLog.CompareAndSwap(nil, rb) {
		return rb
	}
	return s.lastLog.Load()
}

// LogTail returns the most-recent captured bytes (up to
// api.LogRingBufferBytes). Returns "" if the buffer has not been
// allocated yet (no LogBuffer() call has happened) — same shape as
// the empty-string sentinel the RingBufferTail callback returned
// before PR-B. Read by characterize_linux.go's RingBufferTail
// callback to populate the report's LogTail field.
func (s *Supervisor) LogTail() string {
	if rb := s.lastLog.Load(); rb != nil {
		return rb.Tail()
	}
	return ""
}

// resetLog clears the ring buffer (if allocated). Called from
// TrackCommand on every fork so each restart's capture window is
// independent. Safe to call when the buffer has never been allocated
// (a no-op); this lets TrackCommand call resetLog unconditionally
// without paying the cost of an allocation check.
func (s *Supervisor) resetLog() {
	if rb := s.lastLog.Load(); rb != nil {
		rb.Reset()
	}
}

// trackExit is called only when Run reaches a terminal outcome. Code 255 is
// used when Start failed without an OS exit status; -1 stays reserved for the
// wire meaning "still running".
func (s *Supervisor) trackExit(code int) {
	s.lastExitCode.Store(int64(code))
	s.exitObserved.Store(true)
}

// lastErr (issue #463 / ADR-069 / PR-B) returns the terminal
// error from the most-recent Run() invocation, or nil if the
// supervisor never ran. The orchestrator (runWorkloads) reads
// this after WaitGroup.Wait() returns to surface the main
// workload's terminal state. Sidecar supervisors' lastErr() is
// logged but ignored — non-essential sidecars can exit 0 and
// the deploy still succeeds.
//
// nil in two distinct cases: (1) supervisor never ran (the
// caller didn't dispatch Run on it), or (2) Run returned nil
// (clean exit). The orchestrator only consults lastErr() on
// supervisors it dispatched, so case (1) is impossible.
func (s *Supervisor) lastErr() error { //nolint:unused // consumed by runWorkloads (guest/init/workload_linux.go) across packages
	if p := s.lastRunErr.Load(); p != nil {
		return *p
	}
	return nil
}

// trackRunErr records the terminal error from Run(). Called
// inside Run() itself before it returns so the orchestrator
// can read it after WaitGroup.Wait(). atomic.Pointer matches
// the other state fields — Supervisor stays non-copyable.
func (s *Supervisor) trackRunErr(err error) {
	s.lastRunErr.Store(&err)
}

// RequestStop marks the workload as intentionally stopping. It is separate
// from Stop because the signal handler can receive a stop request before the
// child has forked; in that case there is no process to signal, but Run must
// still avoid starting a replacement after the current Start returns.
func (s *Supervisor) RequestStop() {
	s.stopRequested.Store(true)
}

// shouldRestart applies the OCI-style restart policy to one completed run.
// An explicit stop always wins over the configured policy. Unknown and empty
// policies fail open to the historical on-failure behavior so old manifests
// remain compatible.
func (s *Supervisor) shouldRestart(err error) bool {
	if s.stopRequested.Load() {
		return false
	}
	switch s.Policy {
	case api.RestartPolicyNo:
		return false
	case api.RestartPolicyAlways, api.RestartPolicyUnlessStopped:
		return true
	case api.RestartPolicyOnFailure, "":
		return err != nil
	default:
		return err != nil
	}
}

// Run starts the app and supervises it. It returns nil if the app ever exits
// cleanly, or the last error once the restart budget is exhausted.
//
// ADR-051 Phase 4: pointer receiver — embedding atomic.Pointer / atomic.Int64
// in the struct makes Supervisor non-copyable (`go vet`'s `copylocks` +
// `atomic`'s `noCopy` are both load-bearing here). Earlier signature was
// value-receiver; this change is the canonical fix.
func (s *Supervisor) Run() error {
	restarts := 0
	// A snapshot captures this restart count, so a crash before a snapshot
	// was taken used up part of the restart budget of every instance later
	// restored from it (Hunt 14 H14-19: a restored instance's first crash
	// read "restart 2/3"). A restored copy starts with the full budget.
	generation := restoreGeneration.current()
	for {
		if s.stopRequested.Load() {
			s.trackExit(0)
			s.trackRunErr(nil)
			return nil
		}
		err := s.Start()
		if s.restartRequested.Swap(false) && !s.stopRequested.Load() {
			// The signal reached only the direct child; a server it
			// started may still hold the port.
			s.reapRestartRemnants()
			continue
		}
		if !s.shouldRestart(err) {
			if err == nil && !s.stopRequested.Load() && s.OnCleanExit != nil {
				s.OnCleanExit()
			}
			if err == nil || s.stopRequested.Load() {
				s.trackExit(0)
				s.trackRunErr(nil)
				return nil
			}
			s.trackExit(supervisorExitCode(err))
			s.trackRunErr(err)
			return err
		}
		if current := restoreGeneration.current(); current != generation {
			generation, restarts = current, 0
		}
		if restarts >= s.Max {
			if err == nil {
				final := fmt.Errorf("app restart budget exhausted after %d restart(s)", restarts)
				s.trackExit(255)
				s.trackRunErr(final)
				return final
			}
			final := fmt.Errorf("app crash-looped after %d restart(s): %w", restarts, err)
			s.trackExit(supervisorExitCode(err))
			s.trackRunErr(final)
			return final
		}
		restarts++
		if s.OnCrash != nil {
			s.OnCrash(restarts, err)
		}
	}
}

func supervisorExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if code := exitErr.ExitCode(); code >= 0 && code <= 255 {
			return code
		}
	}
	return 255
}

// Stop (M-2 / ADR-138 §Decision 1) is the graceful-stop hook the
// PID 1 signal handler installs. The supervisor sends `sig` to
// the tracked workload (cmd.Process.Pid), waits up to `grace`,
// and escalates to SIGKILL if the workload hasn't exited by the
// deadline. Idempotent — multiple Stop() calls run the sequence
// exactly once; subsequent calls are no-ops.
//
// The tracked workload is the most-recently-forked cmd
// (s.lastCmd); if no fork has happened yet (the supervisor
// never reached runAppWithEnv), Stop returns nil silently
// because there's nothing to stop.
//
// The function blocks until one of:
//   - the workload exits (clean) → nil.
//   - the grace timer fires → SIGKILL is sent, then we wait
//     up to `grace` again for the SIGKILL'd child to be reaped.
//   - ctx is cancelled → SIGKILL is sent immediately (the grace
//     timer is overridden by ctx.Done).
func (s *Supervisor) Stop(ctx context.Context, sig syscall.Signal, grace time.Duration) error {
	s.RequestStop()
	cmd := s.lastCmd.Load()
	if cmd == nil || cmd.Process == nil {
		return nil // no fork yet — nothing to stop
	}
	pid := cmd.Process.Pid
	var stopErr error
	s.stopOnce.Do(func() {
		// First: send the customer's signal (SIGTERM by default
		// or AppManifest.StopSignal). SIGKILL is the escalation
		// signal and is sent by the timer below, NOT here.
		if sig == syscall.SIGKILL {
			sig = syscall.SIGTERM // downgrade; SIGKILL is reserved for escalation
		}
		if perr := cmd.Process.Signal(sig); perr != nil && !errors.Is(perr, os.ErrProcessDone) {
			stopErr = fmt.Errorf("supervisor: send %s to pid %d: %w", sig, pid, perr)
			return
		}
		// Wait for the child to exit OR the grace timer to fire OR
		// the context to cancel. The race is between three
		// signals; whichever fires first wins.
		waitDone := make(chan struct{})
		go func() {
			_ = s.waitCmd(cmd)
			close(waitDone)
		}()
		graceTimer := time.NewTimer(grace)
		defer graceTimer.Stop()
		select {
		case <-waitDone:
			return // clean exit within grace
		case <-graceTimer.C:
			// Grace expired — escalate to SIGKILL. The kill
			// is untrappable so the child exits within microseconds;
			// we still wait for the Wait() above to reap the
			// zombie before returning.
			_ = cmd.Process.Kill()
			// Bound the post-SIGKILL wait so a stuck descendant
			// can't pin the supervisor forever. Same duration
			// as the grace window — generous but bounded.
			postKillTimer := time.NewTimer(grace)
			defer postKillTimer.Stop()
			select {
			case <-waitDone:
			case <-postKillTimer.C:
				stopErr = fmt.Errorf("supervisor: post-SIGKILL wait exceeded %s for pid %d", grace, pid)
			}
		case <-ctx.Done():
			// External cancellation (e.g. schedd eviction or
			// guest-init context cancel) — escalate immediately.
			_ = cmd.Process.Kill()
			<-waitDone
		}
	})
	return stopErr
}

// errNoWorkloadProcess reports a restart request before the first fork.
var errNoWorkloadProcess = errors.New("supervisor: no running workload process")

// defaultRestartGrace bounds how long an intentional restart waits for the
// child to exit after its stop signal before escalating to SIGKILL.
const defaultRestartGrace = 5 * time.Second

// RequestRestart stops the current child with its stop signal so Run starts
// it again with the current files (ADR-740 developer live patch). Unlike a
// crash, this restart ignores the restart policy and is not counted against
// Max. A child still running after its grace period is killed.
func (s *Supervisor) RequestRestart() error {
	cmd := s.lastCmd.Load()
	if cmd == nil || cmd.Process == nil {
		return errNoWorkloadProcess
	}
	sig, grace := s.stopSignal, s.stopGrace
	if sig == 0 || sig == syscall.SIGKILL {
		sig = syscall.SIGTERM
	}
	if grace <= 0 || grace > defaultRestartGrace {
		grace = defaultRestartGrace
	}
	s.restartRequested.Store(true)
	if err := cmd.Process.Signal(sig); err != nil && !errors.Is(err, os.ErrProcessDone) {
		s.restartRequested.Store(false)
		return fmt.Errorf("supervisor: send %s for restart: %w", sig, err)
	}
	go func() {
		timer := time.NewTimer(grace)
		defer timer.Stop()
		<-timer.C
		// Once Run starts the replacement, lastCmd no longer points at
		// this child; only a child that ignored its signal is killed.
		if s.lastCmd.Load() == cmd {
			_ = cmd.Process.Kill()
		}
	}()
	return nil
}

// ForwardSignal (M-2 / ADR-138 §Decision 1) sends `sig` to the
// tracked workload via cmd.Process.Signal. Used by the PID 1
// signal-handler loop to forward non-stop signals (SIGINT, SIGQUIT,
// etc.) that guest-init receives but doesn't itself react to.
// Returns os.ErrProcessDone if the workload has already exited
// (the kernel's ESRCH — surfaced as a benign sentinel so the
// caller's warn-log doesn't spam during the post-stop tail).
func (s *Supervisor) ForwardSignal(sig syscall.Signal) error {
	cmd := s.lastCmd.Load()
	if cmd == nil || cmd.Process == nil {
		return nil // no fork yet — nothing to forward
	}
	if err := cmd.Process.Signal(sig); err != nil {
		if errors.Is(err, os.ErrProcessDone) || errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	return nil
}
