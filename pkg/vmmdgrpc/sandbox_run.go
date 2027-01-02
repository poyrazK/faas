package vmmdgrpc

// Sandbox session VMs (ADR-20261027090013 §4, §5). RunSandbox boots one and
// keeps it for the stream's life: schedd holds the session's reservation for
// as long, and agentd, at the far end, owns the session's state and its idle
// timers. vmmd reports the session's calls so agentd can time them without a
// database write per call, freezes the VM when agentd asks, and thaws it in
// place when a call arrives, so a call never waits on the control plane.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/grpcerr"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// SandboxVMMAPI is the sandbox session capability. *fcvm.Manager implements
// it.
type SandboxVMMAPI interface {
	WakeSandbox(context.Context, fcvm.SandboxWakeRequest) (*fcvm.Instance, error)
	Destroy(context.Context, string) error
}

// sandboxStartHolder holds the sandbox slice's startup CPU weight while a
// session starts (ADR-20261205174347 amendment 2). *fcvm.Manager implements
// it; a VMM without it starts sessions at the slice's steady weight.
type sandboxStartHolder interface {
	HoldSandboxStart(instance string) (release func())
}

// sandboxMeter measures a session VM's usage (ADR-20261027090013 step 11).
// *fcvm.Manager implements it; a VMM without it reports no usage.
// sandboxWebLog drains a web-mode session's domain log
// (ADR-20261117091026 §4). *fcvm.Manager implements it.
type sandboxWebLog interface {
	DrainSandboxWebDomains(instance string) []fcvm.SandboxWebDomain
}

type sandboxMeter interface {
	MeterSandbox(instance string) fcvm.SandboxUsageMeter
}

const (
	// sandboxActivityEvery bounds how often RunSandbox reports activity.
	sandboxActivityEvery = time.Second
	// sandboxDestroyTimeout bounds the teardown after the stream ends.
	sandboxDestroyTimeout = 10 * time.Second
	// sandboxCutWait is how long a cutting pause waits for the calls it
	// ended, looking every sandboxCutPoll.
	sandboxCutWait = 5 * time.Second
	sandboxCutPoll = 10 * time.Millisecond
)

// sandboxActivity is one session VM's calls. thawMu serializes the thaw of a
// frozen VM between concurrent calls. outbox carries the events a workspace
// persist sends on the session's stream, and persists its answers by request
// ID; done closes when the stream's server loop ends.
type sandboxActivity struct {
	sandboxID string
	accountID string
	plan      api.Plan
	// networkUpdated is set once a live network update applied, and
	// brokerLive then says whether the VM holds brokered credentials, which
	// a reattach reports in place of its start's (ADR-20261210094342 §3).
	networkUpdated atomic.Bool
	// compressPassesLeft is above zero for a session frozen below the
	// reclaim watermark: paused, its memory neither squeezed nor compressed.
	// It counts the compression passes the session may still get once the
	// node is above the watermark.
	compressPassesLeft atomic.Int32
	brokerLive         atomic.Bool
	// askedToLeave is set once a stopping vmmd asked the owner to move the
	// session; it is not handed off then.
	askedToLeave atomic.Bool

	mu       sync.Mutex
	inFlight int
	// holds are vmmd's own guest reads (live stats' fs_usage,
	// ADR-20261214155209 §2): they fence a pause like a call but are not
	// the session's activity.
	holds int
	// lastCheck runs the last check of a guest that stopped answering
	// (sandbox_stats.go).
	lastCheck sync.WaitGroup
	// round is set while a move's round is taken, and closes after it: calls
	// and holds wait for it (ADR-20270101161500 §5).
	round chan struct{}
	// guestResumes caches whether the guest keeps resumable calls.
	guestResumes atomic.Int32
	// awakeCancel is set while a keep_awake command holds the session awake
	// (sandbox_awake.go): activity, but no fence for a pause. hasAwake: the
	// guest runs such a command, counting now or not.
	awakeCancel context.CancelFunc
	awakeAgain  bool
	hasAwake    atomic.Bool
	lastEnded   time.Time
	// diskKick asks the stats sampler for a disk reading as the last call
	// in flight ends, carrying the release of the quiet-pause fence end
	// raised, so the idle ladder cannot pause the VM before the read
	// (ADR-20261214155209 amendment 2). quietFence raises that fence; it is
	// nil until the sampler starts.
	diskKick   chan func()
	quietFence func() (release func(), ok bool)
	dirty      bool
	// pausing refuses new calls while a pause captures the VM
	// (ADR-20261122132055 §2).
	pausing bool
	// calls are the calls in flight a cutting pause can end, by the cancel
	// of their context (ADR-20261224160500).
	calls  map[*sandboxCall]struct{}
	thawMu sync.Mutex
	thawed chan struct{}

	outbox chan *vmmdpb.RunSandboxEvent
	// webLog is set when the caller asked for the domain log
	// (ADR-20261117091026 §4).
	webLog bool
	// traffic is set when the caller asked for the traffic log
	// (sandbox_traffic.go).
	traffic  *sandboxTraffic
	done     chan struct{}
	persists sandboxPersists
	// usage measures the VM, or is nil when the VMM cannot.
	usage fcvm.SandboxUsageMeter
	// stats samples the VM for its live stats (ADR-20261214155209 §2), or
	// is nil when the VMM cannot.
	stats *sandboxStats
	// runAction runs one browser action (ADR-20261117065818 §2), or is nil
	// for a session that takes none; actionLock runs them and profile
	// saves one at a time, its wait bounded by the caller's context.
	runAction  func(ctx context.Context, a *vmmdpb.RunSandboxAction)
	actionLock chan struct{}
	// saveProfile saves the session's browser profile (ADR-20261128180713
	// §2), or is nil for a session holding none read_write.
	saveProfile func(ctx context.Context) (sandboxproto.ArchiveResult, error)
	// uploadRecording uploads the browser recording's closed segments
	// (ADR-20261201081510 §4), final closing the open one first, or is nil
	// for a session not recorded; recordingMu runs one upload at a time.
	uploadRecording func(ctx context.Context, final bool) error
	recordingMu     sync.Mutex
	// volume: the session has a workspace volume (ADR-20261122132055 §4),
	// backed up every volumeBackupEvery while it runs (zero: only at a
	// pause); volumeBackingUp runs one backup at a time.
	volume            bool
	volumeBackupEvery time.Duration
	volumeBackingUp   atomic.Bool
	// namedWriters are the named volumes the session writes
	// (ADR-20261209094558 §2.4), backed up as versions every
	// SandboxVolumeBackupSec and as it closes; namedBackingUp runs one
	// periodic backup at a time.
	namedWriters []namedVolumeWriter
	// releaseNamed drops the session's read-only named volume versions
	// once its VM is destroyed, whichever stream or timer destroys it: a
	// VM kept for a reattach still has them open (ADR-20261209094558 §2.4).
	releaseNamed   func()
	namedBackingUp atomic.Bool
	// namedVersionWanted: agentd asked for a version now
	// (RunSandboxVolumeVersion); the background backup takes one more,
	// marked requested, once any backup already running ends.
	namedVersionWanted atomic.Bool
	// forking runs one fork capture at a time (ADR-20261122132055 §3).
	forking atomic.Bool
	// gone: a pause captured and destroyed the VM; detached: its stream
	// ended and it waits for a reattach (ADR-20261122132055 §7).
	gone     atomic.Bool
	detached atomic.Bool
	// vmEnded closes when the VM's process exits by itself; nil when the
	// VMM cannot tell (sandbox_vm_ended.go).
	vmEnded <-chan struct{}
	// closing: the owner asked to close; a stream that breaks while the
	// last records go out leaves nothing to reattach to.
	closing atomic.Bool
	// usageStopped: the final usage record was taken.
	usageStopped bool
	// owner is the VM's claim on the instance's activity tracker entry.
	owner *sandboxActivityOwner
	// adopt is the session's adoption state while the successor of a
	// stopping vmmd may adopt it, nil otherwise (sandbox_adopt.go).
	adopt *sandboxAdoptState
	// handoff closes when a stopping vmmd hands the session to its
	// successor: the stream ends Unavailable and the VM keeps running.
	handoff   chan struct{}
	handedOff atomic.Bool
	// handingOff (under mu) fences a pause or fork while the handover is
	// recorded; handoffUsage is the usage recorded for the successor, which
	// the ending stream reports too, so the owner's total never goes back.
	handingOff   bool
	handoffUsage *fcvm.AgentRunUsage
}

// sandboxActivityOwner is one session VM's claim on its instance's activity
// tracker entry. It is compared by address, so it is not zero-sized.
type sandboxActivityOwner struct{ _ byte }

// claimSandboxActivity makes this VM the owner of instance's activity entry
// and marks its boot in flight.
func (s *Server) claimSandboxActivity(instance string) *sandboxActivityOwner {
	owner := &sandboxActivityOwner{}
	s.sandboxActivityMu.Lock()
	defer s.sandboxActivityMu.Unlock()
	s.sandboxActivityOwners.Store(instance, owner)
	s.beginActivity(instance)
	return owner
}

// forgetSandboxActivity drops instance's activity entry when owner still
// owns it: the entry would otherwise outlive the VM, as nothing else forgets
// a sandbox instance, but a newer VM of the instance keeps its own.
func (s *Server) forgetSandboxActivity(instance string, owner *sandboxActivityOwner) {
	if owner == nil {
		return
	}
	s.sandboxActivityMu.Lock()
	defer s.sandboxActivityMu.Unlock()
	if s.sandboxActivityOwners.CompareAndDelete(instance, owner) {
		s.ForgetActivity(instance)
	}
}

func newSandboxActivity(sandboxID string, plan api.Plan) *sandboxActivity {
	return &sandboxActivity{sandboxID: sandboxID, plan: plan, thawed: make(chan struct{}, 1), actionLock: make(chan struct{}, 1),
		diskKick: make(chan func(), 1), outbox: make(chan *vmmdpb.RunSandboxEvent), done: make(chan struct{}), handoff: make(chan struct{})}
}

// lockActions waits for the session's action lock until ctx ends: a save
// stuck on a stalled guest never blocks a close past its deadline.
func (a *sandboxActivity) lockActions(ctx context.Context) error {
	select {
	case a.actionLock <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *sandboxActivity) unlockActions() { <-a.actionLock }

func (a *sandboxActivity) begin() {
	a.mu.Lock()
	a.inFlight++
	a.dirty = true
	a.mu.Unlock()
}

// tryBegin begins a call unless a pause is capturing the VM, or ctx ended
// while a move's round was.
func (a *sandboxActivity) tryBegin(ctx context.Context) bool {
	a.lockBetweenRounds(ctx)
	defer a.mu.Unlock()
	if a.pausing || a.round != nil {
		return false
	}
	a.inFlight++
	a.dirty = true
	return true
}

// errSandboxCallCut ends a call's context when a pause cuts it.
var errSandboxCallCut = errors.New("the sandbox is pausing: its account may run nothing")

// errSandboxCallMoves ends a resumable call's connection: the VM is being
// captured for a move, or moves now.
var errSandboxCallMoves = errors.New("the sandbox is moving")

// sandboxCall is one call a cutting pause can end. resumable, under the
// activity's mu, is set once its caller can continue it on the next
// connection (ADR-20270101161500 §5).
type sandboxCall struct {
	cancel    context.CancelCauseFunc
	resumable bool
}

// beginCall is tryBegin for a call that ends when a pause cuts its context.
// The caller calls end once the call is over.
func (a *sandboxActivity) beginCall(ctx context.Context) (callCtx context.Context, end func(), ok bool) {
	callCtx, _, end, ok = a.beginTrackedCall(ctx)
	return callCtx, end, ok
}

// beginTrackedCall is beginCall for a call that may turn out resumable.
func (a *sandboxActivity) beginTrackedCall(ctx context.Context) (callCtx context.Context, call *sandboxCall, end func(), ok bool) {
	callCtx, cancel := context.WithCancelCause(ctx)
	call = &sandboxCall{cancel: cancel}
	a.lockBetweenRounds(ctx)
	defer a.mu.Unlock()
	if a.pausing || ctx.Err() != nil {
		cancel(nil)
		return nil, nil, nil, false
	}
	if a.calls == nil {
		a.calls = map[*sandboxCall]struct{}{}
	}
	a.calls[call] = struct{}{}
	a.inFlight++
	a.dirty = true
	return callCtx, call, func() {
		a.mu.Lock()
		delete(a.calls, call)
		a.mu.Unlock()
		cancel(nil)
		a.end(time.Now())
	}, true
}

// acceptsPassive reports whether a passive call may reach the VM: no
// pause or handoff is under way. It begins nothing.
func (a *sandboxActivity) acceptsPassive() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return !a.pausing && !a.handingOff && !a.handedOff.Load()
}

// tryHold fences a pause while vmmd reads the guest itself, unless one is
// under way; it marks no activity. release ends the hold.
func (a *sandboxActivity) tryHold() bool {
	a.lockBetweenRounds(context.Background())
	defer a.mu.Unlock()
	if a.pausing || a.handingOff || a.handedOff.Load() {
		return false
	}
	a.holds++
	return true
}

// leaving reports whether the VM is gone or going: its session ended, or is
// being closed, paused or handed off.
func (a *sandboxActivity) leaving() bool {
	select {
	case <-a.done:
		return true
	default:
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.gone.Load() || a.closing.Load() || a.pausing || a.handingOff || a.handedOff.Load()
}

func (a *sandboxActivity) release() {
	a.mu.Lock()
	a.holds--
	a.mu.Unlock()
}

// beginPause fences new calls for a pause, unless one is in flight.
func (a *sandboxActivity) beginPause() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.inFlight > 0 || a.holds > 0 || a.pausing || a.handingOff || a.handedOff.Load() {
		return false
	}
	a.pausing = true
	a.cutAwakeLocked()
	return true
}

// beginCuttingPause is beginPause for an account that may run nothing
// (ADR-20261224160500): it refuses new calls, ends those in flight and waits
// up to wait for them. A cut call has no guest connection left, so one that
// still waits for its own caller to read does not hold the pause back. It
// reports false when vmmd itself still reads or writes the guest.
func (a *sandboxActivity) beginCuttingPause(ctx context.Context, wait time.Duration) bool {
	a.mu.Lock()
	if a.pausing || a.handingOff || a.handedOff.Load() {
		a.mu.Unlock()
		return false
	}
	a.pausing = true
	a.cutAwakeLocked()
	a.cutCallsLocked(errSandboxCallCut)
	a.mu.Unlock()
	return a.awaitQuiet(ctx, wait, func() { a.pausing = false })
}

// beginMovingPause is beginPause for a session that moves to another node:
// it cuts the calls in flight when their callers can continue them all
// there, and is refused while any other runs.
func (a *sandboxActivity) beginMovingPause(ctx context.Context, wait time.Duration) bool {
	a.mu.Lock()
	if a.pausing || a.handingOff || a.handedOff.Load() || !a.onlyResumableLocked() {
		a.mu.Unlock()
		return false
	}
	a.pausing = true
	a.cutAwakeLocked()
	a.cutCallsLocked(errSandboxCallMoves)
	a.mu.Unlock()
	return a.awaitQuiet(ctx, wait, func() { a.pausing = false })
}

// beginRound keeps the guest free of calls while a move's round is taken:
// Firecracker closes every vsock connection of a VM it snapshots. Calls that
// can be resumed are cut, and they and new ones wait until end; any other
// call in flight refuses the round.
func (a *sandboxActivity) beginRound(ctx context.Context, wait time.Duration) (end func(), ok bool) {
	a.mu.Lock()
	if a.round != nil || a.pausing || a.handingOff || a.handedOff.Load() || !a.onlyResumableLocked() {
		a.mu.Unlock()
		return nil, false
	}
	round := make(chan struct{})
	a.round = round
	a.cutCallsLocked(errSandboxCallMoves)
	a.mu.Unlock()
	over := func() {
		a.round = nil
		close(round)
	}
	if !a.awaitQuiet(ctx, wait, over) {
		return nil, false
	}
	return func() {
		a.mu.Lock()
		over()
		a.mu.Unlock()
	}, true
}

// sandboxRoundWait is how long a round waits for short calls to end. Tests
// shorten it.
var sandboxRoundWait = 20 * time.Second

// awaitRound is beginRound for a guest whose short calls end by themselves:
// it tries between them for up to wait, and stops nobody meanwhile.
func (a *sandboxActivity) awaitRound(ctx context.Context, wait time.Duration) (end func(), ok bool) {
	deadline := time.Now().Add(wait)
	poll := time.NewTicker(sandboxCutPoll)
	defer poll.Stop()
	for {
		if end, ok := a.beginRound(ctx, sandboxCutWait); ok {
			return end, true
		}
		if a.leaving() || time.Now().After(deadline) {
			return nil, false
		}
		select {
		case <-poll.C:
		case <-ctx.Done():
			return nil, false
		}
	}
}

// lockBetweenRounds takes mu once no round is being taken, ctx ends or the
// VM is gone.
func (a *sandboxActivity) lockBetweenRounds(ctx context.Context) {
	a.mu.Lock()
	for a.round != nil && ctx.Err() == nil {
		round := a.round
		a.mu.Unlock()
		gone := false
		select {
		case <-round:
		case <-ctx.Done():
		case <-a.done:
			gone = true
		}
		a.mu.Lock()
		if gone {
			return
		}
	}
}

// onlyResumableLocked reports whether every call in flight can be resumed.
func (a *sandboxActivity) onlyResumableLocked() bool {
	n := 0
	for call := range a.calls {
		if !call.resumable {
			return false
		}
		n++
	}
	return n == a.inFlight
}

func (a *sandboxActivity) cutCallsLocked(cause error) {
	for call := range a.calls {
		call.cancel(cause)
	}
}

// awaitQuiet waits up to wait for the calls it cut and vmmd's own guest
// reads to end. When they do not, it runs undo under mu and reports false.
func (a *sandboxActivity) awaitQuiet(ctx context.Context, wait time.Duration, undo func()) bool {
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	poll := time.NewTicker(sandboxCutPoll)
	defer poll.Stop()
	for expired := false; ; {
		a.mu.Lock()
		quiet := a.holds == 0 && (a.inFlight == 0 || expired && a.inFlight == len(a.calls))
		if !quiet && expired {
			undo()
		}
		a.mu.Unlock()
		if quiet || expired {
			return quiet
		}
		select {
		case <-poll.C:
		case <-deadline.C:
			expired = true
		case <-ctx.Done():
			a.endPause()
			return false
		}
	}
}

func (a *sandboxActivity) endPause() {
	a.mu.Lock()
	a.pausing = false
	a.mu.Unlock()
}

func (a *sandboxActivity) end(now time.Time) {
	a.mu.Lock()
	a.inFlight--
	a.lastEnded, a.dirty = now, true
	quiet, fence := a.inFlight == 0, a.quietFence
	a.mu.Unlock()
	if quiet {
		a.kickDisk(fence)
	}
}

// kickDisk asks the sampler for a disk reading under a quiet-pause fence
// raised now, while the call's own activity still holds the VM awake. A
// kick already pending keeps its own fence; a session that ended reads
// nothing.
func (a *sandboxActivity) kickDisk(fence func() (func(), bool)) {
	select {
	case <-a.done:
		return
	default:
	}
	release := func() {}
	if fence != nil {
		if r, ok := fence(); ok {
			release = r
		}
	}
	select {
	case a.diskKick <- release:
	default:
		release()
	}
}

// setQuietFence installs how end raises the quiet-pause fence.
func (a *sandboxActivity) setQuietFence(f func() (func(), bool)) {
	a.mu.Lock()
	a.quietFence = f
	a.mu.Unlock()
}

// lastCallEnded is when the session's last call ended, zero before one has,
// and whether none is in flight now.
func (a *sandboxActivity) lastCallEnded() (time.Time, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lastEnded, a.inFlight == 0
}

// report returns the activity to send when it changed since the last one.
func (a *sandboxActivity) report() (*vmmdpb.RunSandboxActivity, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.dirty {
		return nil, false
	}
	a.dirty = false
	out := &vmmdpb.RunSandboxActivity{CallsInFlight: int32(a.inFlight)}
	if a.awakeCancel != nil {
		out.CallsInFlight++
	}
	if !a.lastEnded.IsZero() {
		out.LastCallEndedUnixMs = a.lastEnded.UnixMilli()
	}
	return out, true
}

func (s *Server) sandboxActivityFor(instance string) *sandboxActivity {
	if v, ok := s.sandboxRuns.Load(instance); ok {
		return v.(*sandboxActivity)
	}
	return nil
}

// RunSandbox boots one sandbox session VM and keeps it until close or the
// stream's end.
func (s *Server) RunSandbox(stream vmmdpb.Vmmd_RunSandboxServer) error {
	const op = "RunSandbox"
	started := time.Now()
	var opErr error
	defer func() { s.ops.Observe(op, time.Since(started), opErr) }()
	sandboxVMM, ok := s.vmm.(SandboxVMMAPI)
	if !s.agentRunsEnabled || !ok {
		problem := api.NewProblem(int(codes.Unimplemented), api.CodeNotImplemented, "Sandbox sessions unavailable", "vmmd agent runs are not enabled")
		opErr = problem
		return grpcerr.ToStatus(problem)
	}
	first, err := stream.Recv()
	if err != nil {
		opErr = err
		return err
	}
	if first.GetStart().GetReattach() {
		opErr = s.reattachSandbox(stream, first.GetStart())
		return opErr
	}
	wake, problem := sandboxStartFromProto(first.GetStart())
	if problem != nil {
		opErr = problem
		return grpcerr.ToStatus(problem)
	}
	if problem := s.sandboxDedicatedEgress(stream.Context(), first.GetStart(), &wake); problem != nil {
		opErr = problem
		return grpcerr.ToStatus(problem)
	}
	task, problem := sandboxTaskFromProto(first.GetStart(), wake)
	if problem != nil {
		opErr = problem
		return grpcerr.ToStatus(problem)
	}
	volumeGB, volumeBackupID, volumeEvery, problem := sandboxVolumeFromProto(first.GetStart(), wake.Plan)
	if problem != nil {
		opErr = problem
		return grpcerr.ToStatus(problem)
	}
	namedVolumes, problem := namedVolumesFromProto(first.GetStart())
	if problem != nil {
		opErr = problem
		return grpcerr.ToStatus(problem)
	}
	profile := first.GetStart().GetBrowserProfile()
	// A browser profile goes with a browser session, a desktop profile with
	// a desktop (ADR-20261124075005 amendment 10), and neither with a task.
	desktop := storagekey.IsSandboxDesktopBase(wake.BaseKey)
	profileTool := profileToolFor(profile.GetKind())
	if err := validBrowserProfile(profile, wake.AccountID); err != nil ||
		profile != nil && (task != nil || profileTool.desktop != desktop || !profileTool.desktop && !wake.Browser) {
		detail := "browser_profile goes with a browser session, and a desktop profile with a desktop session, that runs no task"
		if err != nil {
			detail = err.Error()
		}
		problem := api.NewProblem(int(codes.InvalidArgument), api.CodeValidation, "Invalid sandbox session", detail)
		opErr = problem
		return grpcerr.ToStatus(problem)
	}
	runner, _ := s.vmm.(sandboxTaskRunner)
	if task != nil && runner == nil {
		problem := api.NewProblem(int(codes.Unimplemented), api.CodeNotImplemented, "Sandbox tasks unavailable", "this vmm cannot run sandbox tasks")
		opErr = problem
		return grpcerr.ToStatus(problem)
	}
	ctx := stream.Context()
	// A VM of this instance kept for a reattach that never came is
	// destroyed before a new one prepares its volume or takes its name; its
	// grace timer would otherwise destroy the new one.
	s.dropDetachedSandbox(ctx, wake.Instance)
	// The node promises the volumes' full size before any of them is restored
	// (ADR-20261230101742), and takes it back once no VM has them open.
	releaseClaims, err := s.claimVolumes(wake.AccountID, wake.SandboxID, volumeGB, namedVolumes)
	if err != nil {
		opErr = err
		return grpcerr.ToStatus(toProblem(err))
	}
	releaseNamed := releaseClaims
	// vmKept: the VM was kept for a reattach, which releases the volumes
	// when it destroys the VM.
	vmKept := false
	// Deferred before the VM's destroy, so it runs after it: a reader's
	// version is removed only once no VM has it open.
	defer func() {
		if !vmKept {
			releaseNamed()
		}
	}()
	if volumeGB > 0 {
		if err := s.prepareSandboxVolume(ctx, &wake, volumeGB, volumeBackupID, first.GetStart().GetVolumeSourceSandboxId()); err != nil {
			opErr = err
			return err
		}
	}
	var namedWriters []namedVolumeWriter
	if len(namedVolumes) > 0 {
		writers, release, err := s.prepareNamedVolumes(ctx, &wake, namedVolumes)
		if err != nil {
			opErr = err
			return err
		}
		releaseNamed = sync.OnceFunc(func() {
			release()
			releaseClaims()
		})
		namedWriters = writers
	}
	// The boot and the desktop's or browser's start commands, which fcvm
	// runs over its own dial rather than SandboxCall, are in flight until
	// the session is ready: a quiet pause QuietPauseAfter into them would
	// freeze a guest that is still starting, and its ready wait would time
	// out (ADR-20261124075005 amendment 11 §5).
	owner := s.claimSandboxActivity(wake.Instance)
	// The sandbox slice holds a plan sub-slice's CPU share from the wake
	// until the session is booted, workspace, profile and recorder
	// included (ADR-20261205174347 amendment 2).
	releaseStart := func() {}
	if holder, ok := s.vmm.(sandboxStartHolder); ok {
		releaseStart = holder.HoldSandboxStart(wake.Instance)
	}
	defer releaseStart()
	inst, err := sandboxVMM.WakeSandbox(ctx, wake)
	s.endActivity(wake.Instance)
	if err != nil {
		// The wake made the instance's tracker entry; no VM keeps it.
		s.forgetSandboxActivity(wake.Instance, owner)
		opErr = err
		return grpcerr.ToStatus(toProblem(err))
	}
	detached := false
	defer func() {
		if detached {
			return
		}
		destroyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sandboxDestroyTimeout)
		defer cancel()
		_ = sandboxVMM.Destroy(destroyCtx, wake.Instance)
		s.forgetSandboxActivity(wake.Instance, owner)
	}()
	// A session from a persisted workspace is booted only once its archive
	// is unpacked: a session without its files is not the one asked for.
	if key := first.GetStart().GetWorkspaceKey(); key != "" {
		if problem := s.hydrateSandboxWorkspace(ctx, wake, key); problem != nil {
			opErr = problem
			return grpcerr.ToStatus(problem)
		}
	}
	// A session holding a saved profile is booted only once the browser
	// runs on it (ADR-20261128180713 §2).
	if profile.GetStorageKey() != "" {
		if problem := s.loadBrowserProfile(ctx, runner, wake, profile); problem != nil {
			opErr = problem
			return grpcerr.ToStatus(problem)
		}
	}
	// A recorded session is booted only once its recorder runs
	// (ADR-20261201081510 §1).
	recording := first.GetStart().GetRecording()
	if recording != nil {
		if problem := s.startBrowserRecording(ctx, runner, wake, recording); problem != nil {
			opErr = problem
			return grpcerr.ToStatus(problem)
		}
	}
	act := newSandboxActivity(wake.SandboxID, wake.Plan)
	act.accountID, act.owner = wake.AccountID, owner
	act.volume, act.volumeBackupEvery = volumeGB > 0, volumeEvery
	act.namedWriters, act.releaseNamed = namedWriters, releaseNamed
	if meter, ok := s.vmm.(sandboxMeter); ok {
		act.usage = meter.MeterSandbox(wake.Instance)
	}
	act.stats = s.startSandboxStats(wake, act, true)
	s.watchSandboxVM(wake.Instance, act)
	s.sandboxRuns.Store(wake.Instance, act)
	if inst.Method != fcvm.WakeColdBoot && wake.ForkedFrom == "" {
		// A resumed session may bring a keep_awake command along. A fork's
		// does not count, also when its guest was not told it is one.
		s.keepAwake(wake.Instance, act)
	}
	defer func() {
		if !detached {
			s.endSandboxActivity(wake.Instance, act)
		}
	}()
	// Any browser session takes actions: a web one on public pages, the
	// others on the pages they serve themselves (ADR-20261128180713 §3). A
	// desktop takes desktop actions (ADR-20261124075005 amendment 4), and
	// any session gregale_sandbox's exec kinds (ADR-20261207200000 §2).
	if runner != nil && task == nil {
		act.runAction = func(ctx context.Context, a *vmmdpb.RunSandboxAction) { s.runSandboxAction(ctx, runner, wake, act, a) }
	}
	if runner != nil && profile.GetMode() == "read_write" {
		act.saveProfile = func(ctx context.Context) (sandboxproto.ArchiveResult, error) {
			return s.saveBrowserProfile(ctx, runner, wake, act, profileTool)
		}
		// Only a live view hands control back; the watcher outlives a
		// detached stream and ends with the session.
		if api.SandboxLiveViewersMax[wake.Plan.PlanIndex()] > 0 {
			go s.watchHandback(context.WithoutCancel(ctx), runner, wake, act, profileTool)
		}
	}
	if recording != nil {
		act.uploadRecording = func(ctx context.Context, final bool) error { return s.uploadRecording(ctx, runner, wake, act, final) }
		go s.watchRecording(context.WithoutCancel(ctx), wake, act)
	}
	releaseStart()
	if err := stream.Send(&vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_Booted{Booted: &vmmdpb.RunSandboxBooted{
		Method: wakeMethodFrom(inst.Method), BootMs: time.Since(started).Milliseconds(), Actions: act.runAction != nil, EgressPolicy: true,
		EgressProxy: wake.EgressProxyID != "", CredentialBroker: len(wake.CredentialsSealed) > 0, NetworkUpdate: s.networkUpdates(),
		CredentialsUpdate: s.credentialUpdates(wake.Instance), Ipv6: s.sandboxIPv6(wake.Instance),
	}}}); err != nil {
		opErr = err
		return err
	}
	act.webLog = first.GetStart().GetWebDomainLog()
	if first.GetStart().GetTrafficLog() {
		act.traffic = newSandboxTraffic()
	}
	if task != nil {
		go runSandboxTask(ctx, runner, wake, *task, act)
	}
	// A session that a restarted vmmd could reattach is recorded for
	// adoption (ADR-20261122132055 amendment "adoption across a vmmd
	// restart"): detachable, no task, no egress proxy, recorder or saved
	// profile, whose state is not journaled.
	if first.GetStart().GetDetachable() && task == nil && wake.EgressProxyID == "" && recording == nil && act.saveProfile == nil {
		s.markSandboxAdoptable(wake, act, wakeMethodFrom(inst.Method))
	}
	opErr = s.serveSandbox(ctx, stream, wake.Instance, act)
	if act.handedOff.Load() {
		detached = true // The successor adopts the VM.
		return opErr
	}
	// A persistent session's VM outlives a lost stream for a reattach
	// (ADR-20261122132055 §7).
	if first.GetStart().GetDetachable() && task == nil && opErr != nil {
		detached = s.detachSandbox(wake, act, sandboxVMM, wakeMethodFrom(inst.Method))
		vmKept = detached
	}
	return opErr
}

// saveOnClose saves a closing session's browser profile and uploads the
// rest of its recording, then closes saved. They count as a call in
// flight, so no pause captures the VM under them; a pause already
// capturing it skips them.
func (s *Server) saveOnClose(ctx context.Context, instance string, act *sandboxActivity, saved chan<- struct{}) {
	defer close(saved)
	if !act.tryBegin(ctx) {
		s.log.Warn("sandbox: browser profile and recording not saved at close: the session is pausing", "instance", instance)
		return
	}
	defer func() { act.end(time.Now()) }()
	if act.saveProfile != nil {
		saveCtx, cancel := context.WithTimeout(ctx, browserProfileCloseTimeout)
		if _, err := act.saveProfile(saveCtx); err != nil {
			s.log.Warn("sandbox: browser profile save at close failed", "instance", instance, "err", err)
		}
		cancel()
	}
	if act.uploadRecording != nil {
		upCtx, cancel := context.WithTimeout(ctx, browserRecordingCloseTimeout)
		if err := act.uploadRecording(upCtx, true); err != nil {
			s.log.Warn("sandbox: browser recording upload at close failed", "instance", instance, "err", err)
		}
		cancel()
	}
}

// endSandboxActivity takes a session's final usage and forgets it.
func (s *Server) endSandboxActivity(instance string, act *sandboxActivity) {
	if act.usage != nil && !act.usageStopped {
		act.usageStopped = true
		act.usage.Stop()
	}
	close(act.done)
	// A newer VM of the instance may hold the entry already.
	s.sandboxRuns.CompareAndDelete(instance, act)
}

// serveSandbox runs the session's frames and reports until close or the
// stream's end; it is the stream's only sender after booted.
func (s *Server) serveSandbox(ctx context.Context, stream vmmdpb.Vmmd_RunSandboxServer, instance string, act *sandboxActivity) error {
	frames := make(chan *vmmdpb.RunSandboxRequest)
	recvErr := make(chan error, 1)
	go func() {
		for {
			msg, err := stream.Recv()
			if err != nil {
				recvErr <- err
				return
			}
			select {
			case frames <- msg:
			case <-ctx.Done():
				return
			}
		}
	}()
	ticker := time.NewTicker(sandboxActivityEvery)
	defer ticker.Stop()
	usageEvery := s.sandboxUsageEvery
	if usageEvery <= 0 {
		usageEvery = api.SandboxUsageReportSec * time.Second
	}
	usageTick := time.NewTicker(usageEvery)
	defer usageTick.Stop()
	var volumeTick <-chan time.Time
	if act.volume && act.volumeBackupEvery > 0 {
		t := time.NewTicker(act.volumeBackupEvery)
		defer t.Stop()
		volumeTick = t.C
	}
	var namedTick <-chan time.Time
	if len(act.namedWriters) > 0 {
		t := time.NewTicker(s.namedVolumeBackupEvery())
		defer t.Stop()
		namedTick = t.C
	}
	// A session that keeps running is squeezed on a timer (ADR-20261205174347
	// §5.1); an idle one is squeezed by its freeze.
	var squeezeTick <-chan time.Time
	if s.sandboxFreezeReclaim {
		t := time.NewTicker(api.SandboxRunningSqueezeSec * time.Second)
		defer t.Stop()
		squeezeTick = t.C
	}
	// finishClose sends the last records before the stream ends, so a
	// closed session's domains and usage are complete. A lost VM's volume
	// versions are not final, as a final one gives up the writer lease: the
	// session may be paused and resumed with its volumes. agentd's sweep
	// takes the lease from one that ends.
	finishClose := func(vmRuns bool) error {
		if err := s.flushSandboxTraffic(ctx, stream, instance, act); err != nil {
			return err
		}
		if err := s.sendSandboxWebDomains(stream, instance, act); err != nil {
			return err
		}
		// The final versions go out before the stream ends: recording one
		// releases its writer lease (ADR-20261209094558 §2.4).
		if err := s.awaitNamedBackups(ctx, act, stream); err != nil {
			return err
		}
		// The VM still runs: what the session wrote last is flushed to
		// its drives before the final version reads them.
		if vmRuns && len(act.namedWriters) > 0 {
			s.syncSandboxGuest(ctx, instance, act)
		}
		for _, ev := range s.backupNamedVolumes(ctx, act, vmRuns, false) {
			if err := stream.Send(ev); err != nil {
				return err
			}
		}
		if act.usage != nil {
			act.usageStopped = true
			u := act.usage.Stop()
			ev := sandboxUsageEvent(&u)
			ev.GetUsage().Final, ev.GetUsage().Reading = true, act.stats.reading()
			return stream.Send(ev)
		}
		return nil
	}
	// closeSaved fires once the profile save a close waits for has ended;
	// the loop keeps serving meanwhile, since the save's reservation and
	// record travel on this stream.
	var closeSaved chan struct{}
	trafficTick, stopTraffic, err := s.startSandboxTraffic(ctx, stream, instance, act)
	if err != nil {
		return err
	}
	defer stopTraffic()
	for {
		var ev *vmmdpb.RunSandboxEvent
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-recvErr:
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		case <-act.vmEnded:
			// Its records so far go out as for a close, then the owner
			// hears that the VM is gone rather than that the stream broke.
			if err := finishClose(false); err != nil {
				return err
			}
			return errSandboxVMEnded
		case <-closeSaved:
			return finishClose(true)
		case <-act.handoff:
			return s.endForHandoff(ctx, stream, instance, act)
		case msg := <-frames:
			switch {
			case msg.GetClose() != nil:
				if closeSaved != nil {
					break
				}
				act.closing.Store(true)
				if act.saveProfile == nil && act.uploadRecording == nil {
					return finishClose(true)
				}
				closeSaved = make(chan struct{})
				go s.saveOnClose(ctx, instance, act, closeSaved)
			case msg.GetFreeze() != nil && closeSaved != nil:
				// The close's profile save needs the VM running.
				ev = &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_FreezeRefused{FreezeRefused: &vmmdpb.RunSandboxFreezeRefused{Reason: "busy"}}}
			case msg.GetFreeze() != nil:
				var reclaimed bool
				ev, reclaimed = s.freezeSandbox(ctx, instance)
				act.compressPassesLeft.Store(0)
				if ev.GetFrozen() != nil && !reclaimed && s.sandboxFreezeReclaim {
					act.compressPassesLeft.Store(sandboxDeferredCompressPasses)
				}
			case msg.GetPause() != nil:
				// The capture ends the VM and its gateway registration.
				if err := s.flushSandboxTraffic(ctx, stream, instance, act); err != nil {
					return err
				}
				paused, refused, err := s.pauseSandbox(ctx, instance, act, msg.GetPause())
				if err != nil {
					return err
				}
				if refused != nil {
					ev = refused
					// The VM runs on, and the pause cut the hold.
					if act.hasAwake.Load() {
						s.keepAwake(instance, act) //nolint:contextcheck // the hold outlives this stream message; act.done and a pause end it
					}
					break
				}
				// The VM is gone: its last records, then paused, end the
				// stream (ADR-20261122132055 §2).
				act.gone.Store(true)
				// The VM is gone, so each named volume is as the capture
				// left it: its pause version is what the resume restores
				// (ADR-20261209094558 §2.5).
				if err := s.awaitNamedBackups(ctx, act, stream); err != nil {
					return err
				}
				for _, ev := range s.backupNamedVolumes(ctx, act, false, false) {
					ev.GetVolumeBackup().Pause = true
					if err := stream.Send(ev); err != nil {
						return err
					}
				}
				if err := s.sendSandboxWebDomains(stream, instance, act); err != nil {
					return err
				}
				if act.usage != nil {
					act.usageStopped = true
					u := act.usage.Stop()
					final := sandboxUsageEvent(&u)
					final.GetUsage().Final, final.GetUsage().Reading = true, act.stats.reading()
					if err := stream.Send(final); err != nil {
						return err
					}
				}
				return stream.Send(paused)
			case msg.GetFork() != nil:
				ev = s.forkSandbox(ctx, instance, act, msg.GetFork())
			case msg.GetNetwork() != nil:
				go s.runSandboxNetwork(ctx, instance, act, msg.GetNetwork())
			case msg.GetVolumeVersion() != nil:
				act.namedVersionWanted.Store(true)
				s.backupNamedVolumesInBackground(ctx, instance, act)
			case msg.GetPersistGrant() != nil:
				act.persists.deliver(msg.GetPersistGrant().GetRequestId(), msg)
			case msg.GetPersistRecorded() != nil:
				act.persists.deliver(msg.GetPersistRecorded().GetRequestId(), msg)
			case msg.GetAction() != nil:
				if act.runAction == nil {
					ev = actionDone(msg.GetAction().GetActionId(), "this session takes no browser actions")
					break
				}
				go act.runAction(ctx, msg.GetAction())
			}
		case ev = <-act.outbox:
		case <-act.thawed:
			ev = &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_Thawed{Thawed: &vmmdpb.RunSandboxThawed{}}}
		case <-ticker.C:
			if err := s.sendSandboxWebDomains(stream, instance, act); err != nil {
				return err
			}
			if report, changed := act.report(); changed {
				ev = &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_Activity{Activity: report}}
			}
		case <-trafficTick:
			s.collectSandboxTraffic(ctx, instance, act)
		case b := <-act.trafficReady():
			act.traffic.busy = false
			if err := act.traffic.send(stream, b); err != nil {
				return err
			}
		case <-volumeTick:
			s.backupSandboxVolume(ctx, act)
		case <-namedTick:
			s.backupNamedVolumesInBackground(ctx, instance, act)
		case <-squeezeTick:
			// Synchronous, so it never races this loop's freeze; a close
			// saving its profile needs the guest's memory as it is.
			if closeSaved == nil && s.sandboxReclaimNow() {
				// A session frozen while the node had memory to spare was
				// only paused: compress it now that the node needs the
				// memory. SqueezeRunning skips a frozen VM.
				if left := act.compressPassesLeft.Load(); left > 0 {
					switch s.compressFrozenSandbox(ctx, instance) {
					case compressDone:
						act.compressPassesLeft.Store(0)
					case compressMore:
						act.compressPassesLeft.Store(left - 1)
					case compressRetry:
					}
				}
				s.squeezeRunningSandbox(ctx, instance)
			}
		case <-usageTick.C:
			if act.usage != nil {
				u := act.usage.Snapshot()
				ev = sandboxUsageEvent(&u)
				ev.GetUsage().Reading = act.stats.reading()
			}
		}
		if ev == nil {
			continue
		}
		if err := stream.Send(ev); err != nil {
			return err
		}
	}
}

// sendSandboxWebDomains sends the session's domain log since the last
// frame, if the caller asked for it and there is any. A caller that did not
// ask leaves the log to its bounds (fcvm keeps at most the plan's distinct
// domains and SandboxEgressRefusedLogMax refusals).
func (s *Server) sendSandboxWebDomains(stream vmmdpb.Vmmd_RunSandboxServer, instance string, act *sandboxActivity) error {
	log, ok := s.vmm.(sandboxWebLog)
	if !ok || !act.webLog {
		return nil
	}
	domains := log.DrainSandboxWebDomains(instance)
	if len(domains) == 0 {
		return nil
	}
	frame := &vmmdpb.RunSandboxWebDomains{Domains: make([]*vmmdpb.RunSandboxWebDomain, 0, len(domains))}
	for _, d := range domains {
		frame.Domains = append(frame.Domains, &vmmdpb.RunSandboxWebDomain{Domain: d.Domain, Refused: d.Refused, AtUnixMs: d.At.UnixMilli()})
	}
	return stream.Send(&vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_WebDomains{WebDomains: frame}})
}

func sandboxUsageEvent(u *fcvm.AgentRunUsage) *vmmdpb.RunSandboxEvent {
	return &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_Usage{Usage: agentRunUsageToProto(u)}}
}

// WithSandboxFreezeReclaim makes an idle sandbox session's freeze squeeze its
// balloon first and compress the paused guest into memory-only swap
// (ADR-20261205174347 §5). Off, the freeze only pauses.
func (s *Server) WithSandboxFreezeReclaim(on bool) *Server {
	s.sandboxFreezeReclaim = on
	return s
}

// WithSandboxFreezeDropCaches makes a freeze that squeezes and compresses
// also drop the guest's clean page cache first (ADR-20261205174347 amendment
// 5). It does nothing on a freeze that only pauses, so with a reclaim
// watermark set the cache is dropped only while the node is above it.
func (s *Server) WithSandboxFreezeDropCaches(on bool) *Server {
	s.sandboxFreezeDropCaches = on
	return s
}

// runningSqueezer squeezes a running VM's balloon; *fcvm.Manager implements
// it.
type runningSqueezer interface {
	SqueezeRunning(ctx context.Context, instance string) (fcvm.BalloonSqueeze, error)
}

// squeezeRunningSandbox squeezes a running session's balloon. A frozen
// session is skipped; a failure is logged and the session runs on.
func (s *Server) squeezeRunningSandbox(ctx context.Context, instance string) {
	sq, ok := s.vmm.(runningSqueezer)
	if !ok {
		return
	}
	rep, err := sq.SqueezeRunning(ctx, instance)
	switch {
	case errors.Is(err, fcvm.ErrSqueezeUnavailable), errors.Is(err, fcvm.ErrInstanceBusy):
		s.log.Debug("sandbox: running squeeze skipped", "instance", instance, "err", err)
	case err != nil:
		s.log.Warn("sandbox: running squeeze failed", "instance", instance, "err", err)
	case rep.TargetMiB > 0:
		s.log.Info("sandbox: running squeeze", "instance", instance, "target_mib", rep.TargetMiB,
			"reached_mib", rep.ReachedMiB, "anon_before_bytes", rep.BeforeAnonBytes,
			"anon_after_bytes", rep.AfterAnonBytes, "took_ms", rep.Took.Milliseconds())
	}
}

// frozenCompressor compresses an instance only if it is frozen;
// *fcvm.Manager implements it.
type frozenCompressor interface {
	CompressFrozen(ctx context.Context, instance string) (fcvm.FreezeReport, bool, error)
}

// sandboxDeferredCompressPasses bounds how many squeeze ticks compress one
// session that was frozen below the reclaim watermark. A pass stops at the
// reclaim budget (2 s), and without the squeeze a paused guest keeps its page
// cache, so one pass left a worked 1 GB session at 64 MB and a 2 GB one at
// 122 MB against 18 MB (test host, 2026-12-20). The bound keeps a session
// whose memory does not compress from costing a pass on every tick.
const sandboxDeferredCompressPasses = 4

type compressOutcome int

const (
	// compressDone: nothing is left to do for the session.
	compressDone compressOutcome = iota
	// compressMore: the pass ran out of budget; another may free more.
	compressMore
	// compressRetry: the instance was busy; the pass did not run.
	compressRetry
)

// compressFrozenSandbox compresses a session a freeze below the reclaim
// watermark left only paused. A session that is no longer frozen, or whose
// compression failed (logged), is done.
func (s *Server) compressFrozenSandbox(ctx context.Context, instance string) compressOutcome {
	c, ok := s.vmm.(frozenCompressor)
	if !ok {
		return compressDone
	}
	outcome, err := compressFrozenOnce(ctx, c, instance)
	if err != nil {
		s.log.Warn("sandbox: compress frozen session failed", "instance", instance, "err", err)
	}
	return outcome
}

// compressFrozenOnce runs one compression pass and says what the session
// needs next. The error is a failed pass, which is not retried.
func compressFrozenOnce(ctx context.Context, c frozenCompressor, instance string) (compressOutcome, error) {
	rep, frozen, err := c.CompressFrozen(ctx, instance)
	switch {
	case errors.Is(err, fcvm.ErrInstanceBusy):
		return compressRetry, nil
	case err != nil:
		return compressDone, err
	case frozen && rep.Reclaim >= fcvm.FreezeReclaimBudget:
		return compressMore, nil
	}
	return compressDone, nil
}

// sandboxFreezeOptions is how an idle session's freeze runs now: a plain
// pause, or a squeeze and compression while the node is at its reclaim
// watermark, with the guest's page cache dropped first when that is on.
func (s *Server) sandboxFreezeOptions() fcvm.FreezeOptions {
	reclaim := s.sandboxReclaimNow()
	return fcvm.FreezeOptions{Squeeze: reclaim, Reclaim: reclaim, DropCaches: reclaim && s.sandboxFreezeDropCaches}
}

// freezeSandbox pauses the idle VM in place. A call in flight refuses the
// freeze; so does any failure, which leaves the guest running.
func (s *Server) freezeSandbox(ctx context.Context, instance string) (ev *vmmdpb.RunSandboxEvent, reclaimed bool) {
	refused := func(reason string) (*vmmdpb.RunSandboxEvent, bool) {
		return &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_FreezeRefused{FreezeRefused: &vmmdpb.RunSandboxFreezeRefused{Reason: reason}}}, false
	}
	f, ok := s.vmm.(freezer)
	if !ok {
		return refused("unsupported")
	}
	opts := s.sandboxFreezeOptions()
	reclaim := opts.Reclaim
	if _, err := f.Freeze(ctx, instance, opts); err != nil {
		if errors.Is(err, fcvm.ErrInstanceBusy) {
			return refused("busy")
		}
		s.log.Warn("sandbox: freeze failed", "instance", instance, "err", err)
		return refused("failed")
	}
	return &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_Frozen{Frozen: &vmmdpb.RunSandboxFrozen{}}}, reclaim
}

// sandboxPauser captures a persistent session's VM and destroys it
// (ADR-20261122132055 §2); *fcvm.Manager implements it.
type sandboxPauser interface {
	PauseSandbox(ctx context.Context, p fcvm.SandboxPause) (fcvm.SandboxPaused, bool, error)
}

// sandboxCapturePublisher uploads a pause capture's node-only objects to the
// shared store (ADR-20261122132055 §2); *fcvm.Manager implements it.
type sandboxCapturePublisher interface {
	PublishSandboxCapture(ctx context.Context, memKey string) error
	UnpinSandboxCapture(memKey string) error
	PublishPendingSandboxCaptures(ctx context.Context, maxAge time.Duration) (int, error)
}

const (
	// sandboxPublishFirstRetry and sandboxPublishMaxRetry pace a failed
	// capture upload's retries; sandboxPublishGiveUp ends them, leaving the
	// capture on its node as an ordinary cache entry. agentd's sweep waits
	// out this window (sandboxCaptureUploadWindow) before it deletes a used
	// capture, so keep the two in step.
	sandboxPublishFirstRetry = 2 * time.Second
	sandboxPublishMaxRetry   = 5 * time.Minute
	sandboxPublishGiveUp     = time.Duration(api.SandboxCaptureUploadSec) * time.Second
)

// publishSandboxCapture uploads a pause capture in the background, retrying
// until it succeeds or sandboxPublishGiveUp passes. agentd sees the upload
// in the shared store and marks the session's durability remote.
func (s *Server) publishSandboxCapture(ctx context.Context, memKey string) {
	pub, ok := s.vmm.(sandboxCapturePublisher)
	if !ok {
		return
	}
	started := time.Now()
	s.retryInBackground(ctx, "SandboxCaptureUpload", "capture upload", memKey, func(ctx context.Context) error {
		return pub.PublishSandboxCapture(ctx, memKey)
	}, func() {
		s.log.Info("sandbox: capture uploaded", "storage_key", memKey, "upload_ms", time.Since(started).Milliseconds())
	}, func() {
		// Left to the node cache's eviction rather than pinned for good.
		if err := pub.UnpinSandboxCapture(memKey); err != nil {
			s.log.Warn("sandbox: unpin a given-up capture failed", "storage_key", memKey, "err", err)
		}
	})
}

// retryInBackground runs upload until it succeeds or sandboxPublishGiveUp
// passes, backing off between tries, outliving the caller's stream; done
// runs after a success and gaveUp after the last failure.
func (s *Server) retryInBackground(ctx context.Context, op, what, key string, upload func(context.Context) error, done, gaveUp func()) {
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sandboxPublishGiveUp)
		defer cancel()
		started := time.Now()
		wait := sandboxPublishFirstRetry
		for {
			err := upload(ctx)
			s.ops.Observe(op, time.Since(started), err)
			if err == nil {
				if done != nil {
					done()
				}
				return
			}
			s.log.Warn("sandbox: "+what+" failed; retrying", "key", key, "retry_in", wait, "err", err)
			select {
			case <-ctx.Done():
				s.log.Warn("sandbox: "+what+" gave up; it stays on this node", "key", key)
				if gaveUp != nil {
					gaveUp()
				}
				return
			case <-time.After(wait):
			}
			wait = min(2*wait, sandboxPublishMaxRetry)
		}
	}()
}

// PublishPendingSandboxCaptures uploads the pause captures a restart left on
// this node alone, retrying as a pause's own upload does until none is left
// or sandboxPublishGiveUp passes. vmmd runs it at start, in the background.
func (s *Server) PublishPendingSandboxCaptures(ctx context.Context) {
	pub, ok := s.vmm.(sandboxCapturePublisher)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, sandboxPublishGiveUp)
	defer cancel()
	wait := sandboxPublishFirstRetry
	for {
		n, err := pub.PublishPendingSandboxCaptures(ctx, sandboxPublishGiveUp)
		if n > 0 {
			s.log.Info("sandbox: uploaded pending capture objects", "objects", n)
		}
		if err == nil {
			return
		}
		s.log.Warn("sandbox: pending capture uploads failed; retrying", "uploaded", n, "retry_in", wait, "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(2*wait, sandboxPublishMaxRetry)
	}
}

// pauseSandbox captures the session VM. It answers paused, or refused when
// the VM keeps running: a call in flight, a thaw or capture that failed
// before the guest was touched. An error is a VM lost to a failed capture,
// which ends the stream as a lost VM does.
func (s *Server) pauseSandbox(ctx context.Context, instance string, act *sandboxActivity, p *vmmdpb.RunSandboxPause) (paused, refused *vmmdpb.RunSandboxEvent, err error) {
	refuse := func(reason string) (*vmmdpb.RunSandboxEvent, *vmmdpb.RunSandboxEvent, error) {
		return nil, &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_PauseRefused{PauseRefused: &vmmdpb.RunSandboxPauseRefused{Reason: reason}}}, nil
	}
	pauser, ok := s.vmm.(sandboxPauser)
	if !ok {
		return refuse("unsupported")
	}
	if id, err := uuid.Parse(p.GetCaptureId()); err != nil || id.String() != p.GetCaptureId() {
		return refuse("invalid")
	}
	begin := act.beginPause
	switch {
	case p.GetCutCalls():
		begin = func() bool { return act.beginCuttingPause(ctx, sandboxCutWait) }
	case p.GetCutResumableCalls():
		begin = func() bool { return act.beginMovingPause(ctx, sandboxCutWait) }
	}
	if act.forking.Load() || !begin() {
		return refuse("busy")
	}
	defer act.endPause()
	if err := s.thawSandbox(ctx, instance, act); err != nil {
		s.log.Warn("sandbox: thaw before a pause failed", "instance", instance, "err", err)
		return refuse("failed")
	}
	// The drives must be whole without the memory: a resume that cannot
	// restore it cold boots on them (ADR-20261209094558 §1.4), and the
	// pause's named volume versions read them alone. A guest that cannot sync
	// is paused anyway: its capture's memory still holds the writes.
	// A disk-only pause keeps the drives alone, so there it is captured with
	// its memory instead (ADR-20261224185300).
	started := time.Now()
	synced, diskOnly := s.syncSandboxGuest(ctx, instance, act), p.GetDiskOnly()
	if diskOnly && !synced {
		s.log.Warn("sandbox: the guest did not sync before a filesystem pause; capturing its memory too", "instance", instance)
		diskOnly = false
	}
	captured, kept, err := pauser.PauseSandbox(ctx, fcvm.SandboxPause{Instance: instance, SandboxID: act.sandboxID,
		AccountID: act.accountID, CaptureID: p.GetCaptureId(), DeltaBaseKey: p.GetDeltaBaseKey(), DiskOnly: diskOnly})
	if err != nil {
		s.log.Warn("sandbox: pause failed", "instance", instance, "vm_kept", kept, "err", err)
		if kept {
			return refuse("failed")
		}
		return nil, nil, status.Error(codes.Aborted, "sandbox pause failed: the session's VM ended while it was being captured")
	}
	snap := captured.Snapshot
	s.publishSandboxCapture(ctx, snap.StorageKey)
	// The VM is gone, so the volume is as the capture left it.
	volumeBackup := s.prepareSandboxPauseBackup(ctx, act)
	if act.volume && volumeBackup == "" {
		s.moves.refuse(snap.StorageKey)
	}
	return &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_Paused{Paused: &vmmdpb.RunSandboxPaused{
		Snapshot: &vmmdpb.AgentRunSnapshot{StorageKey: snap.StorageKey, VmstateStorageKey: snap.VMStateStorageKey,
			FcVersion: snap.FCVersion, MemBytes: snap.MemBytes},
		VmstateBytes: captured.Info.VMStateBytes, PauseMs: time.Since(started).Milliseconds(), HasBacking: captured.HasBacking,
		VolumeBackupId: volumeBackup, DeltaBaseKey: captured.MemDeltaBase, DiskOnly: captured.DiskOnly}}}, nil, nil
}

// thawSandbox thaws a frozen session VM in place before a call. A freeze in
// progress is waited out first, so a call never meets a half-frozen guest.
func (s *Server) thawSandbox(ctx context.Context, instance string, act *sandboxActivity) error {
	gate, ok := s.vmm.(frozenGate)
	if !ok {
		return nil
	}
	act.thawMu.Lock()
	defer act.thawMu.Unlock()
	frozen, err := gate.AwaitFrozen(ctx, instance)
	if err != nil || !frozen {
		return err
	}
	t, ok := s.vmm.(thawer)
	if !ok {
		return errors.New("vmmd cannot thaw")
	}
	if err := t.ThawWith(ctx, instance, fcvm.ThawOptions{}); err != nil {
		return err
	}
	select {
	case act.thawed <- struct{}{}:
	default:
	}
	return nil
}

func sandboxStartFromProto(start *vmmdpb.RunSandboxStart) (fcvm.SandboxWakeRequest, *api.Problem) {
	invalid := func(detail string) *api.Problem {
		return api.NewProblem(int(codes.InvalidArgument), api.CodeValidation, "Invalid sandbox session", detail)
	}
	if start == nil {
		return fcvm.SandboxWakeRequest{}, invalid("the first frame must be start")
	}
	wake := fcvm.SandboxWakeRequest{
		Instance: start.GetInstance(), SandboxID: start.GetSandboxId(), AccountID: start.GetAccountId(), Plan: api.Plan(start.GetPlan()),
		BaseKey: start.GetBaseKey(), LayerKey: start.GetLayerKey(), VcpuCount: int(start.GetVcpuCount()),
		MemSizeMiB: int(start.GetMemSizeMib()), CPUMillicores: int(start.GetCpuMillicores()), Network: start.GetNetworkMode(),
		ImageKey: start.GetImageKey(), StartCmd: start.GetStartCmd(), ReadyCmd: start.GetReadyCmd(),
		ReadyTimeout: time.Duration(start.GetReadyTimeoutMs()) * time.Millisecond, Browser: start.GetBrowser(), TrafficLog: start.GetTrafficLog(),
	}
	// A schedd from before network modes sends none.
	if wake.Network == "" {
		wake.Network = api.SandboxNetworkNone
	}
	if wake.Instance == "" || wake.SandboxID == "" || wake.AccountID == "" || !wake.Plan.Valid() || wake.BaseKey == "" ||
		wake.LayerKey == "" || wake.VcpuCount < 1 || wake.MemSizeMiB < 1 || wake.CPUMillicores < 1 {
		return fcvm.SandboxWakeRequest{}, invalid("instance, sandbox, account, plan, base, layer and a positive machine shape are required")
	}
	switch wake.Network {
	case api.SandboxNetworkNone, api.SandboxNetworkRegistries, api.SandboxNetworkWeb:
	default:
		return fcvm.SandboxWakeRequest{}, invalid("network_mode must be none, registries or web")
	}
	// Only a materialized job image, its own or shared, or a sandbox template
	// build boots as a session's drive1, never another app's layer, a base or
	// a snapshot.
	if wake.ImageKey != "" && !storagekey.IsJobLayer(wake.ImageKey) && !storagekey.IsSharedImageLayer(wake.ImageKey) && !storagekey.IsSandboxTemplateLayer(wake.ImageKey) {
		return fcvm.SandboxWakeRequest{}, invalid("image_key must be a job image or sandbox template artifact")
	}
	// Commands ride in sandbox.json on the private copy of an image drive;
	// the platform sandbox layer carries none. The desktop base's run after
	// the boot or restore instead (ADR-20261124075005 amendment 2).
	if (wake.StartCmd != "" || wake.ReadyCmd != "") && wake.ImageKey == "" && !storagekey.IsSandboxDesktopBase(wake.BaseKey) {
		return fcvm.SandboxWakeRequest{}, invalid("start_cmd and ready_cmd need image_key or the desktop base")
	}
	if wake.Browser && wake.ImageKey != "" {
		return fcvm.SandboxWakeRequest{}, invalid("browser goes with a preset session, not image_key")
	}
	wake.EgressProxyID, wake.EgressProxySealed = start.GetEgressProxyId(), start.GetEgressProxySealed()
	wake.CredentialsSealed, wake.CredentialsSet = start.GetCredentialsSealed(), start.GetCredentialsSet()
	if len(wake.CredentialsSealed) > 0 && wake.Network != api.SandboxNetworkWeb && wake.Network != api.SandboxNetworkRegistries {
		return fcvm.SandboxWakeRequest{}, invalid("credentials need network_mode web or registries")
	}
	if l := start.GetLocale(); l != nil {
		// ADR-20261204171327 §3: the values reach a shell, so each is
		// checked against its pattern again here.
		wake.Locale = api.SandboxLocaleSettings{Locale: l.GetLocale(), Timezone: l.GetTimezone()}
		if l.GetHasGeo() {
			wake.Locale.Geo = &api.SandboxGeolocation{Latitude: l.GetLatitude(), Longitude: l.GetLongitude(), Accuracy: int(l.GetAccuracyM())}
		}
		if msg := wake.Locale.Problem(); msg != "" || !wake.Browser {
			return fcvm.SandboxWakeRequest{}, invalid("locale goes with a browser session and must be valid: " + msg)
		}
	}
	if d := start.GetDevice(); d != nil {
		// ADR-20261205144118 §3: the values reach a shell, so each is
		// checked again here.
		wake.Device = api.SandboxDeviceSettings{UserAgent: d.GetUserAgent()}
		if d.GetHasViewport() {
			wake.Device.Viewport = &api.SandboxViewport{Width: int(d.GetWidth()), Height: int(d.GetHeight()), Scale: d.GetScale(), Mobile: d.GetMobile()}
		}
		if msg := wake.Device.Problem(); msg != "" || !wake.Browser {
			return fcvm.SandboxWakeRequest{}, invalid("device goes with a browser session and must be valid: " + msg)
		}
	}
	if start.GetBrowserCaptureBodies() {
		// ADR-20261206083500 §3.
		if !wake.Browser {
			return fcvm.SandboxWakeRequest{}, invalid("browser_capture_bodies goes with a browser session")
		}
		wake.CaptureBodies = true
	}
	if start.GetBrowserPaymentFrames() {
		// ADR-20261128180713 §4.
		if !wake.Browser {
			return fcvm.SandboxWakeRequest{}, invalid("browser_payment_frames goes with a browser session")
		}
		wake.PaymentFrames = true
	}
	if start.GetBrowserSignedRequests() {
		// ADR-20261226130000.
		if !wake.Browser {
			return fcvm.SandboxWakeRequest{}, invalid("browser_signed_requests goes with a browser session")
		}
		wake.SignedRequests = true
	}
	if d := start.GetBrowserDialogs(); d != "" {
		// ADR-20261206152828 §2: the policy reaches a shell, so it is checked
		// again here.
		if !wake.Browser || !api.ValidSandboxBrowserDialogs(d) {
			return fcvm.SandboxWakeRequest{}, invalid("browser_dialogs goes with a browser session and is accept, dismiss or leave")
		}
		wake.Dialogs = d
	}
	if raw := start.GetBrowserRequestRules(); len(raw) > 0 {
		// ADR-20261214102716 §3: the list and its revision reach the guest's
		// environment, so they are checked again here.
		var rr api.SandboxBrowserRequestRulesAction
		if !wake.Browser || json.Unmarshal(raw, &rr) != nil || rr.Get || rr.Revision < 1 {
			return fcvm.SandboxWakeRequest{}, invalid("browser_request_rules goes with a browser session and is {revision, rules}")
		}
		if problem := api.ValidateSandboxBrowserRequestRulesAction(&rr); problem != "" {
			return fcvm.SandboxWakeRequest{}, invalid("browser_request_rules: " + problem)
		}
		wake.RequestRules = raw
	}
	if start.GetDocker() {
		// ADR-20261207161113 §2: the desktop base ships no Docker Engine.
		if storagekey.IsSandboxDesktopBase(wake.BaseKey) {
			return fcvm.SandboxWakeRequest{}, invalid("docker goes with the agent or Ubuntu base, an image or a template")
		}
		wake.Docker = true
	}
	if domains := start.GetPrivateDomains(); len(domains) > 0 {
		if (sandboxproto.Request{Op: sandboxproto.OpPrivateStart, PrivateDomains: domains}).Validate() != nil {
			return fcvm.SandboxWakeRequest{}, invalid("private_domains must be the session's private names")
		}
		wake.PrivateDomains = domains
	}
	if len(wake.EgressProxySealed) > 0 && wake.Network != api.SandboxNetworkWeb {
		return fcvm.SandboxWakeRequest{}, invalid("egress_proxy needs network_mode web")
	}
	if problem := sandboxEgressPolicy(start, &wake, invalid); problem != nil {
		return fcvm.SandboxWakeRequest{}, problem
	}
	if wake.ReadyTimeout < 0 || wake.ReadyTimeout > time.Duration(api.SandboxTemplateReadyTimeoutSecMax)*time.Second ||
		wake.ReadyCmd != "" && wake.ReadyTimeout == 0 {
		return fcvm.SandboxWakeRequest{}, invalid("ready_timeout_ms is out of range")
	}
	ms := start.GetQuietPauseAfterMs()
	if ms < 0 || ms > api.AgentWaitPauseAfterMaxMillis {
		return fcvm.SandboxWakeRequest{}, invalid("quiet_pause_after_ms is out of range")
	}
	wake.QuietPauseAfter = time.Duration(ms) * time.Millisecond
	if start.GetSessionCapture() {
		// A pause capture (ADR-20261122132055 §2) restores only into a session
		// of its own account, and carries the session's workspace itself.
		snap := start.GetSnapshot()
		switch {
		case snap == nil:
			return fcvm.SandboxWakeRequest{}, invalid("session_capture needs the capture's snapshot")
		case start.GetWorkspaceKey() != "":
			return fcvm.SandboxWakeRequest{}, invalid("a session capture carries its workspace; workspace_key goes only with a new session")
		case start.GetTask() != nil:
			return fcvm.SandboxWakeRequest{}, invalid("a sandbox task is never paused")
		case !storagekey.IsSandboxSessionSnapshotKey(snap.GetStorageKey(), wake.AccountID) ||
			snap.GetVmstateStorageKey() != state.SnapshotVMStateKey(state.Snapshot{StorageKey: snap.GetStorageKey()}) ||
			snap.GetFcVersion() == "" || (snap.GetMemBytes() < 1 && !start.GetDiskOnly()):
			return fcvm.SandboxWakeRequest{}, invalid("snapshot must be a pause capture of this session's account, with its keys, version and size")
		}
		wake.Snapshot = &fcvm.Snapshot{StorageKey: snap.GetStorageKey(), VMStateStorageKey: snap.GetVmstateStorageKey(),
			FCVersion: snap.GetFcVersion(), MemBytes: snap.GetMemBytes(), Networkless: wake.Network == api.SandboxNetworkNone}
		wake.SessionCapture, wake.DiskOnly = true, start.GetDiskOnly()
		if from := start.GetForkedFrom(); from != "" {
			if (sandboxproto.Request{Op: sandboxproto.OpForked, ForkedFrom: from}).Validate() != nil || from == wake.SandboxID {
				return fcvm.SandboxWakeRequest{}, invalid("forked_from must be another session's id")
			}
			wake.ForkedFrom = from
		}
		return wake, nil
	}
	if start.GetForkedFrom() != "" || start.GetDiskOnly() {
		return fcvm.SandboxWakeRequest{}, invalid("forked_from and disk_only go only with a session capture")
	}
	if snap := start.GetSnapshot(); snap != nil {
		if !storagekey.IsSandboxSnapshotKey(snap.GetStorageKey(), wake.AccountID, wake.ImageKey != "") ||
			snap.GetVmstateStorageKey() != state.SnapshotVMStateKey(state.Snapshot{StorageKey: snap.GetStorageKey()}) ||
			snap.GetFcVersion() == "" || snap.GetMemBytes() < 1 {
			return fcvm.SandboxWakeRequest{}, invalid("snapshot must be a sandbox capture of this session's kind, with its keys, version and size")
		}
		wake.Snapshot = &fcvm.Snapshot{StorageKey: snap.GetStorageKey(), VMStateStorageKey: snap.GetVmstateStorageKey(),
			FCVersion: snap.GetFcVersion(), MemBytes: snap.GetMemBytes(), Networkless: wake.Network == api.SandboxNetworkNone}
	}
	return wake, nil
}

// CaptureSandboxSnapshot captures a session VM's warm snapshot (ADR-20261027090013
// §12). Like RunSandbox it is refused unless agent runs are on.
func (s *Server) CaptureSandboxSnapshot(ctx context.Context, req *vmmdpb.CaptureSandboxSnapshotRequest) (*vmmdpb.CaptureAgentSnapshotResponse, error) {
	const op = "CaptureSandboxSnapshot"
	started := time.Now()
	var opErr error
	defer func() { s.ops.Observe(op, time.Since(started), opErr) }()
	capturer, ok := s.vmm.(interface {
		CaptureSandboxSnapshot(context.Context, fcvm.SandboxCapture) (*fcvm.Snapshot, fcvm.SnapshotInfo, error)
	})
	if !s.agentRunsEnabled || !ok {
		problem := api.NewProblem(int(codes.Unimplemented), api.CodeNotImplemented, "Sandbox sessions unavailable", "vmmd agent runs are not enabled")
		opErr = problem
		return nil, grpcerr.ToStatus(problem)
	}
	wake, problem := sandboxStartFromProto(&vmmdpb.RunSandboxStart{Instance: req.GetInstance(), SandboxId: req.GetCaptureId(),
		AccountId: req.GetAccountId(), Plan: req.GetPlan(), BaseKey: req.GetBaseKey(), LayerKey: req.GetLayerKey(),
		ImageKey: req.GetImageKey(), VcpuCount: req.GetVcpuCount(), MemSizeMib: req.GetMemSizeMib(),
		CpuMillicores: req.GetCpuMillicores(), NetworkMode: req.GetNetworkMode(), Browser: req.GetBrowser(), Docker: req.GetDocker()})
	if problem == nil {
		if req.GetNamespace() != storagekey.SandboxSnapshotNamespace(wake.AccountID, wake.ImageKey != "") {
			problem = api.NewProblem(int(codes.InvalidArgument), api.CodeValidation, "Invalid sandbox capture",
				"the namespace must be the session kind's own")
		}
	}
	if problem != nil {
		opErr = problem
		return nil, grpcerr.ToStatus(problem)
	}
	snap, info, err := capturer.CaptureSandboxSnapshot(ctx, fcvm.SandboxCapture{Wake: wake, Namespace: req.GetNamespace(), CaptureID: req.GetCaptureId()})
	if err != nil {
		opErr = err
		return nil, grpcerr.ToStatus(toProblem(err))
	}
	return &vmmdpb.CaptureAgentSnapshotResponse{VmstateBytes: info.VMStateBytes, Snapshot: &vmmdpb.AgentRunSnapshot{
		StorageKey: snap.StorageKey, VmstateStorageKey: snap.VMStateStorageKey, FcVersion: snap.FCVersion, MemBytes: snap.MemBytes,
	}}, nil
}

// sandboxEgressPolicy validates a start frame's domain policy
// (ADR-20261117091026 §3) and puts it on the wake: rules only for a web-mode
// session, each a domain rule or a port or range rule (ADR-20261211105334),
// within SandboxEgressRulesMax (deny may hold the account's and the
// session's).
func sandboxEgressPolicy(start *vmmdpb.RunSandboxStart, wake *fcvm.SandboxWakeRequest, invalid func(string) *api.Problem) *api.Problem {
	allow, deny := start.GetEgressAllow(), start.GetEgressDeny()
	if len(allow)+len(deny) == 0 {
		return nil
	}
	if wake.Network != api.SandboxNetworkWeb {
		return invalid("egress_allow and egress_deny need network_mode web")
	}
	if why := fcvm.ValidSandboxEgressRules(allow, deny); why != "" {
		return invalid(why)
	}
	wake.EgressAllow, wake.EgressDeny = slices.Clone(allow), slices.Clone(deny)
	return nil
}

// sandboxTaskRunner runs a sandbox task's command in its session VM
// (ADR-20261116182615 §3); *fcvm.Manager implements it.
type sandboxTaskRunner interface {
	RunSandboxTask(ctx context.Context, instance, sandboxID string, argv []string, timeout time.Duration, maxOutput int64) (fcvm.SandboxTaskResult, error)
}

// sandboxTask is a validated sandbox task: the command vmmd runs and its
// bounds.
type sandboxTask struct {
	argv      []string
	timeout   time.Duration
	maxOutput int64
}

// sandboxTaskFromProto validates a start frame's task and builds its
// command. A kind is a fixed command; the caller's fields reach it only as
// validated arguments after "--", never as shell text.
func sandboxTaskFromProto(start *vmmdpb.RunSandboxStart, wake fcvm.SandboxWakeRequest) (*sandboxTask, *api.Problem) {
	t := start.GetTask()
	if t == nil {
		return nil, nil
	}
	invalid := func(detail string) *api.Problem {
		return api.NewProblem(int(codes.InvalidArgument), api.CodeValidation, "Invalid sandbox task", detail)
	}
	timeout := time.Duration(t.GetTimeoutMs()) * time.Millisecond
	idx := wake.Plan.PlanIndex()
	switch {
	case t.GetKind() != "browse":
		return nil, invalid("task kind must be browse")
	case !wake.Browser || wake.Network != api.SandboxNetworkWeb:
		return nil, invalid("a browse task needs a browser session in web mode")
	case !api.ValidSandboxBrowseURL(t.GetUrl()):
		return nil, invalid("url must be an http or https URL of a public host")
	case t.GetMaxChars() < 1 || int(t.GetMaxChars()) > api.SandboxBrowseMaxChars:
		return nil, invalid("max_chars is out of range")
	case timeout <= 0 || timeout > time.Duration(api.SandboxTaskTimeoutSec[idx])*time.Second:
		return nil, invalid("timeout_ms is outside the plan")
	case t.GetMaxOutputBytes() < 1 || t.GetMaxOutputBytes() > int64(api.SandboxTaskOutputMaxBytes):
		return nil, invalid("max_output_bytes is out of range")
	}
	argv := []string{sandboxBrowserCmd, "fetch", "--max-chars", strconv.Itoa(int(t.GetMaxChars())), "--timeout", strconv.Itoa(int(timeout.Seconds())),
		"--", t.GetUrl()}
	return &sandboxTask{argv: argv, timeout: timeout, maxOutput: t.GetMaxOutputBytes()}, nil
}

// runSandboxTask runs the task once the session is booted and puts its end
// on the session's stream. It counts as a call, so the session does not
// freeze under it.
func runSandboxTask(ctx context.Context, runner sandboxTaskRunner, wake fcvm.SandboxWakeRequest, task sandboxTask, act *sandboxActivity) {
	act.begin()
	res, err := runner.RunSandboxTask(ctx, wake.Instance, wake.SandboxID, task.argv, task.timeout, task.maxOutput)
	act.end(time.Now())
	done := &vmmdpb.RunSandboxTaskDone{ExitCode: int32(res.ExitCode), Output: res.Output, TimedOut: res.TimedOut, Truncated: res.Truncated}
	if err != nil {
		done = &vmmdpb.RunSandboxTaskDone{ExitCode: -1, Error: err.Error()}
	}
	select {
	case act.outbox <- &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_TaskDone{TaskDone: done}}:
	case <-act.done:
	case <-ctx.Done():
	}
}

// sandboxActionCommand validates a browser action and builds its command
// (ADR-20261117065818 §2, ADR-20261128180713 §3). The command is fixed; the
// caller's fields reach it only as validated flags and, after "--", values
// that are each one argv entry. network is the session's mode, which
// decides the URLs it may load.
func sandboxActionCommand(a *vmmdpb.RunSandboxAction, plan api.Plan, network string) (argv []string, timeout time.Duration, maxOutput int64, problem string) {
	idx := plan.PlanIndex()
	timeout = time.Duration(a.GetTimeoutMs()) * time.Millisecond
	switch {
	case timeout <= 0 || timeout > time.Duration(api.SandboxBrowserActionTimeoutSec[idx])*time.Second:
		return nil, 0, 0, "timeout_ms is outside the plan"
	case a.GetMaxOutputBytes() < 1 || a.GetMaxOutputBytes() > int64(api.SandboxTaskOutputMaxBytes):
		return nil, 0, 0, "max_output_bytes is out of range"
	case a.GetMaxChars() < 1 || int(a.GetMaxChars()) > api.SandboxBrowseMaxChars:
		return nil, 0, 0, "max_chars is out of range"
	}
	command := a.GetKind()
	if command == api.SandboxBrowserActionRequestHelp {
		// ADR-20261202083459 amendment 1: agentd asks the person; the guest
		// only answers the page they are asked about.
		if problem := api.ValidateSandboxBrowserHelp(a.GetText()); problem != "" {
			return nil, 0, 0, problem
		}
		command = "snapshot"
	}
	if command == api.SandboxBrowserActionHelpStatus {
		// ADR-20261223230500 §4: a run's wait for a person; an older guest
		// refuses the kind.
		if problem := api.ValidateSandboxBrowserHelpStatus(a.GetText()); problem != "" {
			return nil, 0, 0, problem
		}
		argv = []string{sandboxBrowserCmd, "act", "help_status"}
		if a.GetText() == api.SandboxBrowserHelpArm {
			argv = append(argv, "--arm")
		}
		return argv, timeout, a.GetMaxOutputBytes(), ""
	}
	argv = []string{sandboxBrowserCmd, "act", command, "--max-chars", strconv.Itoa(int(a.GetMaxChars())),
		"--timeout", strconv.Itoa(int(timeout.Seconds()))}
	if a.GetScreenshot() {
		path, ok := sandboxScreenshotPath(a.GetActionId())
		if !ok {
			return nil, 0, 0, "a screenshot needs an action_id that is a UUID"
		}
		argv = append(argv, "--screenshot", path)
	}
	if problem := api.ValidateSandboxBrowserFullPage(a.GetKind(), a.GetScreenshot(), a.GetFullPage()); problem != "" {
		return nil, 0, 0, problem
	} else if a.GetFullPage() {
		// ADR-20261208072512 §1.
		argv = append(argv, "--full-page")
	}
	if len(a.GetPdf()) > 0 && a.GetKind() != api.SandboxBrowserActionPDF {
		return nil, 0, 0, a.GetKind() + " takes no pdf"
	}
	if a.GetExtractSelector() != "" && a.GetKind() != api.SandboxBrowserActionExtract {
		return nil, 0, 0, a.GetKind() + " takes no extract selector"
	}
	if len(a.GetRequestRules()) > 0 && a.GetKind() != api.SandboxBrowserActionRequestRules {
		return nil, 0, 0, a.GetKind() + " takes no request rules"
	}
	if d := a.GetDialog(); d != nil {
		// ADR-20261206152828 §3: flags, before any "--" value.
		answer := api.SandboxBrowserDialogAnswer{Accept: d.GetAccept(), Text: d.GetText()}
		if problem := api.ValidateSandboxBrowserDialogAnswer(a.GetKind(), &answer); problem != "" {
			return nil, 0, 0, problem
		}
		argv = append(argv, sandboxDialogFlags(answer)...)
	}
	ref := func() bool {
		if a.GetRef() < 1 || a.GetRef() > 10_000 {
			return false
		}
		argv = append(argv, "--ref", strconv.Itoa(int(a.GetRef())))
		return true
	}
	value := func(v string) bool {
		return v != "" && utf8.RuneCountInString(v) <= api.SandboxBrowserValueMaxChars && utf8.ValidString(v) &&
			!strings.ContainsRune(v, 0)
	}
	// ADR-20261211201414 §1–§5: the selector, click's button and count,
	// drag's target and check's state, checked as apid checked them.
	form := api.SandboxBrowserForm{Selector: a.GetSelector(), ClickCount: int(a.GetClickCount()), ToRef: int(a.GetToRef()),
		ToSelector: a.GetToSelector(), Checked: a.Checked}
	if a.GetKind() != api.SandboxBrowserActionMCP && slices.Contains(api.SandboxBrowserActionKinds, a.GetKind()) {
		if problem := api.ValidateSandboxBrowserForm(a.GetKind(), int(a.GetRef()), a.GetButton(), a.GetWaitFor(), form); problem != "" {
			return nil, 0, 0, problem
		}
	}
	selectorFlag := func(flag, sel string) {
		argv = append(argv, flag, base64.StdEncoding.EncodeToString([]byte(sel)))
	}
	// target puts the element an action acts on: a CSS selector (base64,
	// so it never reads as a flag) or a snapshot ref.
	target := func() bool {
		if form.Selector != "" {
			selectorFlag("--selector-b64", form.Selector)
			return true
		}
		return ref()
	}
	switch a.GetKind() {
	case "navigate", "tab_open":
		if !api.ValidSandboxActionURL(a.GetUrl(), network) {
			if network == api.SandboxNetworkWeb {
				return nil, 0, 0, "url must be an http or https URL of a public host"
			}
			return nil, 0, 0, "url must be an http URL on the session's own localhost"
		}
		argv = append(argv, "--", a.GetUrl())
	case "click", "hover":
		if !target() {
			return nil, 0, 0, "ref is out of range"
		}
		if b := a.GetButton(); b != "" && b != "left" {
			argv = append(argv, "--button", b)
		}
		if n := form.ClickCount; n > 1 {
			argv = append(argv, "--clicks", strconv.Itoa(n))
		}
	case api.SandboxBrowserActionDrag:
		if !target() {
			return nil, 0, 0, "ref is out of range"
		}
		if form.ToSelector != "" {
			selectorFlag("--to-selector-b64", form.ToSelector)
		} else {
			argv = append(argv, "--to-ref", strconv.Itoa(form.ToRef))
		}
	case api.SandboxBrowserActionCheck:
		if !target() {
			return nil, 0, 0, "ref is out of range"
		}
		argv = append(argv, "--checked", strconv.FormatBool(*form.Checked))
	case "select":
		if !target() {
			return nil, 0, 0, "ref is out of range"
		}
		if len(a.GetValues()) == 0 || len(a.GetValues()) > api.SandboxBrowserSelectValuesMax {
			return nil, 0, 0, fmt.Sprintf("select takes 1-%d values", api.SandboxBrowserSelectValuesMax)
		}
		for _, v := range a.GetValues() {
			if !value(v) {
				return nil, 0, 0, "a select value is empty, too long or not text"
			}
		}
		argv = append(argv, "--")
		argv = append(argv, a.GetValues()...)
	case "upload":
		if !target() {
			return nil, 0, 0, "ref is out of range"
		}
		if len(a.GetPaths()) == 0 || len(a.GetPaths()) > api.SandboxBrowserUploadPathsMax {
			return nil, 0, 0, fmt.Sprintf("upload takes 1-%d paths", api.SandboxBrowserUploadPathsMax)
		}
		for _, p := range a.GetPaths() {
			if !api.ValidSandboxUploadPath(p) {
				return nil, 0, 0, "an upload path must be a clean path under /workspace"
			}
		}
		argv = append(argv, "--")
		argv = append(argv, a.GetPaths()...)
	case "wait":
		argv = append(argv, "--for", a.GetWaitFor())
		switch a.GetWaitFor() {
		case "text", "url_contains":
			if !value(a.GetText()) {
				return nil, 0, 0, "wait needs the text to wait for, at most 256 characters"
			}
			argv = append(argv, "--", a.GetText())
		case "ref_gone":
			if !ref() {
				return nil, 0, 0, "ref is out of range"
			}
		case "ms":
			if a.GetWaitMs() < 1 || a.GetWaitMs() > timeout.Milliseconds() {
				return nil, 0, 0, "wait_ms must be within the action's timeout"
			}
			argv = append(argv, "--ms", strconv.FormatInt(a.GetWaitMs(), 10))
		case api.SandboxBrowserWaitSelector:
			selectorFlag("--selector-b64", form.Selector)
		case "load", api.SandboxBrowserWaitNetworkIdle:
		default:
			return nil, 0, 0, "wait_for must be text, ref_gone, url_contains, load, ms, selector or network_idle"
		}
	case "tab_switch", "tab_close":
		if a.GetTab() < 1 || int(a.GetTab()) > api.SandboxBrowserTabsMax {
			return nil, 0, 0, "tab is out of range"
		}
		argv = append(argv, "--tab", strconv.Itoa(int(a.GetTab())))
	case "type":
		if !target() {
			return nil, 0, 0, "ref is out of range"
		}
		if utf8.RuneCountInString(a.GetText()) > api.SandboxBrowserTypeMaxChars || !utf8.ValidString(a.GetText()) ||
			strings.ContainsRune(a.GetText(), 0) {
			return nil, 0, 0, "text is too long or not text"
		}
		if a.GetSubmit() {
			argv = append(argv, "--submit")
		}
		argv = append(argv, "--", a.GetText())
	case api.SandboxBrowserActionTypeSecret:
		// ADR-20261202083459 amendment 2: runTypeSecret adds the
		// credential's sites and hands its value to standard input.
		if !target() {
			return nil, 0, 0, "ref is out of range"
		}
		if problem := api.ValidateSandboxBrowserTypeSecret(a.GetText()); problem != "" {
			return nil, 0, 0, problem
		}
		if a.GetSubmit() {
			argv = append(argv, "--submit")
		}
		argv = append(argv, "--name", a.GetText())
	case "press":
		if !sandboxActionKeys[a.GetKey()] {
			return nil, 0, 0, "key is not one press takes"
		}
		argv = append(argv, "--key", a.GetKey())
	case "scroll":
		if a.GetDirection() != "up" && a.GetDirection() != "down" {
			return nil, 0, 0, "direction must be up or down"
		}
		argv = append(argv, "--direction", a.GetDirection())
	case "back", "snapshot", api.SandboxBrowserActionRequestHelp:
	case api.SandboxBrowserActionNetwork, api.SandboxBrowserActionConsole, api.SandboxBrowserActionNetworkBody, api.SandboxBrowserActionHAR:
		// ADR-20261206083500 §4: each field is a flag the kind takes, the URL
		// filter one value after "--".
		var c api.SandboxBrowserCapture
		if p := a.GetCapture(); p != nil {
			c = api.SandboxBrowserCapture{Limit: int(p.GetLimit()), After: p.GetAfter(), URLContains: p.GetUrlContains(),
				ErrorsOnly: p.GetErrorsOnly(), Level: p.GetLevel(), Entry: p.GetEntry(), Path: p.GetPath()}
		}
		if a.GetScreenshot() {
			return nil, 0, 0, a.GetKind() + " reads the capture and takes no screenshot"
		}
		if problem := api.ValidateSandboxBrowserCapture(a.GetKind(), c); problem != "" {
			return nil, 0, 0, problem
		}
		argv = append(argv, sandboxCaptureFlags(a.GetKind(), c)...)
	case api.SandboxBrowserActionStorageStateImport, api.SandboxBrowserActionStorageStateExport:
		// ADR-20261206194509 §2: the workspace file is a flag; the file
		// itself never passes through vmmd.
		var st *api.SandboxBrowserStorageState
		if p := a.GetStorageState(); p != nil {
			st = &api.SandboxBrowserStorageState{Path: p.GetPath(), Remove: p.GetRemove()}
		}
		if a.GetScreenshot() {
			return nil, 0, 0, a.GetKind() + " takes no screenshot"
		}
		if problem := api.ValidateSandboxBrowserStorageState(a.GetKind(), st); problem != "" {
			return nil, 0, 0, problem
		}
		argv = append(argv, sandboxStorageStateFlags(st)...)
	case api.SandboxBrowserActionPDF:
		// ADR-20261208072512 §2: the workspace path is a flag and the print
		// options one JSON object after "--", re-encoded from the validated
		// fields.
		if a.GetScreenshot() {
			return nil, 0, 0, "pdf takes no screenshot"
		}
		p, problem := sandboxPDFOf(a)
		if problem != "" {
			return nil, 0, 0, problem
		}
		path := p.Path
		p.Path = ""
		opts, err := json.Marshal(p)
		if err != nil {
			return nil, 0, 0, "pdf's options could not be encoded"
		}
		argv = append(argv, "--path", path, "--", string(opts))
	case api.SandboxBrowserActionExtract:
		// ADR-20261210083758 §2: only the selector reaches the guest, as
		// base64 so no selector reads as a flag.
		if a.GetScreenshot() {
			return nil, 0, 0, "extract takes no screenshot"
		}
		if sel := a.GetExtractSelector(); sel != "" {
			if problem := api.ValidateSandboxBrowserExtractSelector(sel); problem != "" {
				return nil, 0, 0, problem
			}
			argv = append(argv, "--selector-b64", base64.StdEncoding.EncodeToString([]byte(sel)))
		}
	case api.SandboxBrowserActionMCP:
		// ADR-20261202083459 §4: the tool is a flag from a closed set; its
		// arguments are one JSON object after "--", with only the names
		// the tool's entry allows.
		if problem := api.ValidateSandboxBrowserMCPCall(a.GetMcpTool(), a.GetMcpArguments(), network); problem != "" {
			return nil, 0, 0, problem
		}
		if a.GetMcpTool() == api.SandboxBrowserMCPScreenshotTool && !a.GetScreenshot() {
			return nil, 0, 0, api.SandboxBrowserMCPScreenshotTool + " keeps the viewport as the action's screenshot"
		}
		args := a.GetMcpArguments()
		if args == "" {
			args = "{}"
		}
		argv = append(argv, "--tool", a.GetMcpTool(), "--", args)
	case api.SandboxBrowserActionRequestRules:
		// ADR-20261214102716 §3: the list reaches the guest as base64 JSON,
		// so no rule reads as a flag.
		if a.GetScreenshot() {
			return nil, 0, 0, "request_rules takes no screenshot"
		}
		var rr api.SandboxBrowserRequestRulesAction
		if json.Unmarshal(a.GetRequestRules(), &rr) != nil {
			return nil, 0, 0, "request_rules needs its rules or get"
		}
		if problem := api.ValidateSandboxBrowserRequestRulesAction(&rr); problem != "" {
			return nil, 0, 0, problem
		}
		if rr.Get {
			argv = append(argv, "--get")
			break
		}
		rules, err := json.Marshal(rr.Rules)
		if err != nil {
			return nil, 0, 0, "request_rules could not be encoded"
		}
		if rr.Rules == nil {
			rules = []byte("[]")
		}
		argv = append(argv, "--revision", strconv.FormatInt(rr.Revision, 10), "--rules-b64", base64.StdEncoding.EncodeToString(rules))
		if rr.Resync {
			argv = append(argv, "--resync")
		}
	default:
		return nil, 0, 0, "kind must be one of " + strings.Join(api.SandboxBrowserActionKinds, ", ")
	}
	return argv, timeout, a.GetMaxOutputBytes(), ""
}

// sandboxPDFOf is a pdf action's validated options with its workspace path
// set (ADR-20261208072512 §2), or why they are refused.
func sandboxPDFOf(a *vmmdpb.RunSandboxAction) (api.SandboxBrowserPDF, string) {
	var p api.SandboxBrowserPDF
	if raw := a.GetPdf(); len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return p, "pdf's options are not a JSON object"
		}
	}
	if problem := api.ValidateSandboxBrowserPDF(api.SandboxBrowserActionPDF, &p); problem != "" {
		return p, problem
	}
	if p.Path == "" {
		p.Path = api.SandboxBrowserPDFDefaultPath
	}
	return p, ""
}

// sandboxDialogFlags are a validated dialog answer's flags for
// gregale-browser act (ADR-20261206152828 §3). The prompt text goes as
// base64, so no text reads as a flag or as "--".
func sandboxDialogFlags(d api.SandboxBrowserDialogAnswer) []string {
	if !d.Accept {
		return []string{"--dialog", "dismiss"}
	}
	out := []string{"--dialog", "accept"}
	if d.Text != "" {
		out = append(out, "--dialog-text-b64", base64.StdEncoding.EncodeToString([]byte(d.Text)))
	}
	return out
}

// sandboxStorageStateFlags are a validated storage state action's flags for
// gregale-browser act (ADR-20261206194509 §2).
func sandboxStorageStateFlags(s *api.SandboxBrowserStorageState) []string {
	if s == nil || s.Path == "" {
		return nil
	}
	out := []string{"--path", s.Path}
	if s.Remove {
		out = append(out, "--remove")
	}
	return out
}

// sandboxCaptureFlags are a validated capture read's flags for
// gregale-browser act (ADR-20261206083500 §4).
func sandboxCaptureFlags(kind string, c api.SandboxBrowserCapture) []string {
	var out []string
	switch kind {
	case api.SandboxBrowserActionNetwork, api.SandboxBrowserActionConsole:
		out = append(out, "--after", strconv.FormatInt(c.After, 10))
		if c.Limit > 0 {
			out = append(out, "--limit", strconv.Itoa(c.Limit))
		}
		if kind == api.SandboxBrowserActionConsole {
			if c.Level != "" {
				out = append(out, "--level", c.Level)
			}
			return out
		}
		if c.ErrorsOnly {
			out = append(out, "--errors")
		}
		if c.URLContains != "" {
			out = append(out, "--", c.URLContains)
		}
	case api.SandboxBrowserActionNetworkBody:
		out = append(out, "--entry", strconv.FormatInt(c.Entry, 10))
	case api.SandboxBrowserActionHAR:
		if c.Path != "" {
			out = append(out, "--path", c.Path)
		}
	}
	return out
}

// sandboxActionKeys are the keys press takes, as gregale-browser's ACT_KEYS.
var sandboxActionKeys = map[string]bool{"Enter": true, "Tab": true, "Escape": true, "Backspace": true, "ArrowUp": true,
	"ArrowDown": true, "ArrowLeft": true, "ArrowRight": true, "PageUp": true, "PageDown": true, "Home": true, "End": true}

func actionDone(id, problem string) *vmmdpb.RunSandboxEvent {
	return &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_ActionDone{ActionDone: &vmmdpb.RunSandboxActionDone{
		ActionId: id, ExitCode: -1, Error: problem}}}
}

// runSandboxAction runs one browser action and puts its end on the
// session's stream. It is a call: a frozen VM is thawed first, and the VM
// does not freeze under it.
func (s *Server) runSandboxAction(ctx context.Context, runner sandboxTaskRunner, wake fcvm.SandboxWakeRequest, act *sandboxActivity,
	a *vmmdpb.RunSandboxAction) {
	ev := s.sandboxActionEnd(ctx, runner, wake, act, a)
	select {
	case act.outbox <- ev:
	case <-act.done:
	case <-ctx.Done():
	}
}

func (s *Server) sandboxActionEnd(ctx context.Context, runner sandboxTaskRunner, wake fcvm.SandboxWakeRequest, act *sandboxActivity,
	a *vmmdpb.RunSandboxAction) *vmmdpb.RunSandboxEvent {
	exec := api.IsSandboxExecActionKind(a.GetKind())
	var argv []string
	var timeout time.Duration
	var maxOutput int64
	var problem string
	runFiles := a.GetKind() == api.SandboxDesktopActionRunFiles
	switch {
	case exec:
		problem = execActionCheck(a, wake)
	case runFiles:
		problem = runFilesCheck(a, wake)
	default:
		argv, timeout, maxOutput, problem = sessionActionCommand(a, wake)
	}
	if problem != "" {
		return actionDone(a.GetActionId(), problem)
	}
	// A recorded session's timeline names each action (ADR-20261201081510 §5); only a guest whose recorder
	// started knows the flag. It goes after gregale-browser's action kind, or gregale-desktop's act (amendment 7).
	if act.uploadRecording != nil && !exec && !runFiles {
		if _, err := uuid.Parse(a.GetActionId()); err == nil {
			argv = withActionID(argv, a.GetActionId(), argv[0] == sandboxDesktopCmd)
		}
	}
	if err := act.lockActions(ctx); err != nil {
		return actionDone(a.GetActionId(), "the session is closing")
	}
	defer act.unlockActions()
	if a.GetKind() == api.SandboxExecActionCheckpoint {
		// Persist performs its own activity, thaw and readiness checks.
		return s.checkpointAction(ctx, wake, a.GetActionId())
	}
	ctx, end, ok := act.beginCall(ctx)
	if !ok {
		return actionDone(a.GetActionId(), "the session is pausing")
	}
	defer end()
	s.beginActivity(wake.Instance)
	defer s.endActivity(wake.Instance)
	if err := s.thawSandbox(ctx, wake.Instance, act); err != nil {
		s.log.Warn("sandbox: thaw before an action failed", "instance", wake.Instance, "err", err)
		return actionDone(a.GetActionId(), "the session could not be thawed")
	}
	if err := s.prepareGuest(ctx, wake.Instance); err != nil {
		return actionDone(a.GetActionId(), "the session is resuming")
	}
	ctx = fcvm.WithSandboxConnectBudget(ctx)
	if exec {
		out, err := s.runExecAction(ctx, wake, a)
		if err != nil {
			return actionDone(a.GetActionId(), err.Error())
		}
		return &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_ActionDone{ActionDone: &vmmdpb.RunSandboxActionDone{
			ActionId: a.GetActionId(), Output: out}}}
	}
	if runFiles {
		return s.runFilesAction(ctx, wake, a)
	}
	var steps *desktopStepsRun
	var failed *vmmdpb.RunSandboxEvent
	if a.GetKind() == api.SandboxDesktopActionSteps {
		// ADR-20261124075005 amendment 23: the steps before the last.
		timeout, steps, failed = s.runDesktopSteps(ctx, runner, wake, a, timeout, maxOutput)
	} else {
		timeout, failed = runDesktopPointerMove(ctx, runner, wake, a, timeout, maxOutput)
	}
	if failed != nil {
		return failed
	}
	var res fcvm.SandboxTaskResult
	var err error
	if a.GetKind() == api.SandboxDesktopActionTypeSecret || a.GetKind() == api.SandboxBrowserActionTypeSecret {
		res, err = s.runTypeSecret(ctx, runner, wake, a, argv, timeout, maxOutput)
	} else {
		res, err = runner.RunSandboxTask(ctx, wake.Instance, wake.SandboxID, argv, timeout, maxOutput)
	}
	if err != nil {
		return actionDone(a.GetActionId(), err.Error())
	}
	var shot, pdf int64
	if a.GetScreenshot() {
		if res.ExitCode == 0 {
			shot = s.storeScreenshot(ctx, wake, a.GetActionId())
		}
		s.removeScreenshot(ctx, wake, a.GetActionId())
	}
	if steps != nil {
		return s.desktopStepsEnd(ctx, runner, wake, a, steps, res, shot)
	}
	if a.GetKind() == api.SandboxBrowserActionPDF && res.ExitCode == 0 && !res.TimedOut {
		// ADR-20261208072512 §3: a copy of the workspace file; the file
		// stays.
		if p, problem := sandboxPDFOf(a); problem == "" {
			pdf = s.storeGuestFile(ctx, wake, p.Path, storagekey.SandboxPDF(wake.AccountID, wake.SandboxID, a.GetActionId()),
				int64(api.SandboxBrowserPDFMaxBytes), "pdf")
		}
	}
	output, truncated := actionOutput(res, maxOutput)
	return &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_ActionDone{ActionDone: &vmmdpb.RunSandboxActionDone{
		ActionId: a.GetActionId(), ExitCode: int32(res.ExitCode), Output: output, TimedOut: res.TimedOut, Truncated: truncated,
		ScreenshotBytes: shot, PdfBytes: pdf}}}
}

// actionOutput is a session action's output and whether it was cut: its
// standard output, or, when it failed having printed nothing there, why
// from its standard error (commandError), within maxOutput as the output
// would be.
func actionOutput(res fcvm.SandboxTaskResult, maxOutput int64) ([]byte, bool) {
	if res.ExitCode == 0 || len(strings.TrimSpace(string(res.Output))) > 0 || len(strings.TrimSpace(string(res.Stderr))) == 0 {
		return res.Output, res.Truncated
	}
	why, cut := commandError(res.Stderr), res.StderrCut
	if maxOutput > 0 && int64(len(why)) > maxOutput {
		why, cut = truncateUTF8(why, int(maxOutput)), true
	}
	return []byte(why), cut
}

// commandError is why a guest command failed, from its standard error:
// the last line gregale-desktop or gregale-browser printed as its own,
// which comes after any noise from the programs they run (Chromium's), or
// else all of it.
func commandError(stderr []byte) string {
	text := strings.TrimSpace(strings.ToValidUTF8(string(stderr), ""))
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); strings.HasPrefix(line, sandboxDesktopCmd+": ") || strings.HasPrefix(line, "gregale-browser: ") {
			return line
		}
	}
	return text
}

// runDesktopPointerMove runs the move before a mouse_down or mouse_up at a
// point (desktopPointerMove) and returns the time left of the action's
// timeout for the press, so the two together keep within it; or the
// action's end when the move failed. Any other action keeps its timeout.
func runDesktopPointerMove(ctx context.Context, runner sandboxTaskRunner, wake fcvm.SandboxWakeRequest, a *vmmdpb.RunSandboxAction,
	timeout time.Duration, maxOutput int64) (time.Duration, *vmmdpb.RunSandboxEvent) {
	move := desktopPointerMove(a)
	if move == nil {
		return timeout, nil
	}
	start := time.Now()
	res, err := runner.RunSandboxTask(ctx, wake.Instance, wake.SandboxID, move, timeout, maxOutput)
	if err != nil {
		return 0, actionDone(a.GetActionId(), err.Error())
	}
	left := timeout - time.Since(start)
	if res.ExitCode != 0 || res.TimedOut || left <= 0 {
		output, truncated := actionOutput(res, maxOutput)
		return 0, &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_ActionDone{ActionDone: &vmmdpb.RunSandboxActionDone{
			ActionId: a.GetActionId(), ExitCode: int32(res.ExitCode), Output: output, TimedOut: res.TimedOut || left <= 0,
			Truncated: truncated}}}
	}
	return left, nil
}

// sandboxScreenshotPath is where gregale-browser act writes an action's
// screenshot: in the session's workspace, which the guest's file operations
// are confined to (ADR-20261117065818 §5).
func sandboxScreenshotPath(actionID string) (string, bool) {
	id, err := uuid.Parse(actionID)
	if err != nil || id.String() != actionID {
		return "", false
	}
	return "/workspace/.gregale-screenshot-" + actionID + ".jpg", true
}

// storeScreenshot streams an action's screenshot from the guest to the
// artifact store and returns its size, or 0 when none was kept: no store,
// no file, a failure, or an image over SandboxScreenshotMaxBytes.
func (s *Server) storeScreenshot(ctx context.Context, wake fcvm.SandboxWakeRequest, actionID string) int64 {
	path, _ := sandboxScreenshotPath(actionID)
	return s.storeGuestFile(ctx, wake, path, storagekey.SandboxScreenshot(wake.AccountID, wake.SandboxID, actionID),
		int64(api.SandboxScreenshotMaxBytes), "screenshot")
}

// storeGuestFile streams the guest file at path to the artifact store at key
// and returns its size, or 0 when none was kept: no store, no file, a
// failure, or a file over maxBytes. what names it in the log.
func (s *Server) storeGuestFile(ctx context.Context, wake fcvm.SandboxWakeRequest, path, key string, maxBytes int64, what string) int64 {
	return s.copyGuestFile(ctx, wake, path, key, maxBytes, what, io.Discard)
}

// copyGuestFile is storeGuestFile that also writes the file's bytes to tee,
// as they arrive.
func (s *Server) copyGuestFile(ctx context.Context, wake fcvm.SandboxWakeRequest, path, key string, maxBytes int64, what string,
	tee io.Writer) int64 {
	sessions, ok := s.vmm.(sandboxSessions)
	if !ok || s.sandboxStorage == nil {
		return 0
	}
	conn, err := dialSessionGuest(ctx, sessions, wake.Instance, wake.SandboxID)
	if err != nil {
		return 0
	}
	pr, pw := io.Pipe()
	stored := make(chan error, 1)
	go func() {
		err := s.sandboxStorage.Put(ctx, key, pr)
		_ = pr.CloseWithError(err)
		stored <- err
	}()
	var result sandboxproto.TransferResult
	var received int64
	req := sandboxproto.Request{Op: sandboxproto.OpFileRead, Path: path, MaxBytes: maxBytes}
	guestErr := sandboxproto.Do(ctx, conn, req, func(_ uint32, body []byte) error {
		n, err := io.MultiWriter(pw, tee).Write(body)
		received += int64(n)
		return err
	}, &result)
	_ = pw.CloseWithError(guestErr)
	storeErr := <-stored
	if guestErr == nil && storeErr == nil && !result.Truncated && result.Bytes > 0 && result.Bytes == received && received <= maxBytes {
		return result.Bytes
	}
	if storeErr != nil {
		s.log.Warn("sandbox: "+what+" store failed", "instance", wake.Instance, "err", storeErr)
	}
	s.deleteArchive(ctx, s.sandboxStorage, key)
	return 0
}

// removeScreenshot deletes an action's screenshot from the guest, kept or
// not.
func (s *Server) removeScreenshot(ctx context.Context, wake fcvm.SandboxWakeRequest, actionID string) {
	sessions, ok := s.vmm.(sandboxSessions)
	if !ok {
		return
	}
	path, _ := sandboxScreenshotPath(actionID)
	conn, err := sessions.DialSandboxSession(ctx, wake.Instance, wake.SandboxID)
	if err != nil {
		return
	}
	var out struct{}
	_ = sandboxproto.Do(ctx, conn, sandboxproto.Request{Op: sandboxproto.OpFileRemove, Path: path},
		func(uint32, []byte) error { return nil }, &out)
}
