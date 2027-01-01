package vmmdgrpc

// adr: 20261122132055 amendment "adoption across a vmmd restart", step 2 —
// a stopping vmmd hands its adoptable sessions to its successor instead of
// evacuating them: their streams end Unavailable and their VMs keep
// running. The successor adopts the VMs (fcvm), rebuilds each session's
// activity from the state recorded here and keeps it for a reattach, as
// after a lost stream (§7). The owner reattaches; a session the successor
// could not adopt answers NotFound and is resumed or ended as before.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/fcvm"
)

// sandboxAdopter records and lists adoptable session VMs. *fcvm.Manager
// implements it.
type sandboxAdopter interface {
	SetSandboxAdoptable(instance, sandboxID string, session json.RawMessage) (bool, error)
	AdoptedSandboxes() []fcvm.AdoptedSandbox
}

// sandboxAdoptStateVersion is the version of sandboxAdoptState. A successor
// that reads another version destroys the VM.
const sandboxAdoptStateVersion = 1

// sandboxAdoptState is what a successor rebuilds a session's activity from.
// It holds no secret: the start's commands, the sealed egress proxy and
// credentials and the snapshot are cleared, and a session with an egress
// proxy or a credential broker is never recorded.
type sandboxAdoptState struct {
	Version int                     `json:"v"`
	Wake    fcvm.SandboxWakeRequest `json:"wake"`
	Method  int32                   `json:"method"`
	// Volume and VolumeBackupEveryMs are the workspace volume's backups;
	// WebLog is whether the owner asked for the domain log.
	Volume              bool  `json:"volume,omitempty"`
	VolumeBackupEveryMs int64 `json:"volume_backup_every_ms,omitempty"`
	WebLog              bool  `json:"web_log,omitempty"`
	// Traffic is whether the owner asked for the traffic log.
	Traffic bool `json:"traffic,omitempty"`
	// Usage is the usage reported so far, which the successor's meter adds
	// to, so the owner's cumulative record never goes back.
	Usage *fcvm.AgentRunUsage `json:"usage,omitempty"`
}

// volumeLoading reports whether a volume of the session still lacks data.
func (st *sandboxAdoptState) volumeLoading(v *fcvm.SandboxVolumes) bool {
	return st.Volume && v.Loading(st.Wake.AccountID, st.Wake.SandboxID) || v.AnyLoading(st.Wake.NamedVolumes)
}

// WithSandboxAdoption records adoptable sessions for the successor and
// hands them over at stop (vmmd FAAS_VMMD_ADOPT_SANDBOX_SESSIONS). The fcvm
// Manager must have the same switch.
func (s *Server) WithSandboxAdoption(on bool) *Server {
	s.sandboxAdopt = on
	return s
}

// WithSandboxDeadGuestKill makes vmmd end the VM process of a session whose
// guest stopped answering, so the session ends instead of staying ready
// until its lifetime. Off, vmmd logs the dead guest and leaves the VM.
func (s *Server) WithSandboxDeadGuestKill(on bool) *Server {
	s.sandboxDeadGuestKill = on
	return s
}

var errSandboxHandedOff = status.Error(codes.Unavailable, "vmmd is restarting: reattach the session once it is back")

// markSandboxAdoptable records a booted session for adoption. A failure
// leaves it unrecorded: a restart evacuates it as before.
func (s *Server) markSandboxAdoptable(wake fcvm.SandboxWakeRequest, act *sandboxActivity, method vmmdpb.WakeMethod) {
	adopter, ok := s.vmm.(sandboxAdopter)
	if !s.sandboxAdopt || !ok {
		return
	}
	// The broker's registration is not journaled, so a session using it is
	// evacuated as before.
	if len(wake.CredentialsSealed) > 0 {
		return
	}
	wake.StartCmd, wake.ReadyCmd, wake.EgressProxySealed, wake.Snapshot = "", "", nil, nil
	wake.CredentialsSealed, wake.CredentialsSet = nil, ""
	st := &sandboxAdoptState{Version: sandboxAdoptStateVersion, Wake: wake, Method: int32(method),
		Volume: act.volume, VolumeBackupEveryMs: act.volumeBackupEvery.Milliseconds(), WebLog: act.webLog, Traffic: act.traffic != nil}
	recorded, err := s.recordSandboxAdoption(adopter, act, st)
	if err != nil {
		s.log.Warn("sandbox: session not recorded for adoption; a restart evacuates it", "instance", wake.Instance, "err", err)
	}
	if !recorded {
		// Also a session on the agent tunnel whose gateway registration
		// carries a customer proxy or a credential broker.
		return
	}
	act.mu.Lock()
	act.adopt = st
	act.mu.Unlock()
}

// recordSandboxAdoption writes st into the session's journal record and
// reports whether the record now says adoptable.
func (s *Server) recordSandboxAdoption(adopter sandboxAdopter, act *sandboxActivity, st *sandboxAdoptState) (bool, error) {
	raw, err := json.Marshal(st)
	if err != nil {
		return false, err
	}
	return adopter.SetSandboxAdoptable(st.Wake.Instance, act.sandboxID, raw)
}

// endForHandoff ends a handed-off session's stream: its domain log and
// usage so far, then Unavailable.
func (s *Server) endForHandoff(ctx context.Context, stream vmmdpb.Vmmd_RunSandboxServer, instance string, act *sandboxActivity) error {
	if err := s.sendSandboxWebDomains(stream, instance, act); err != nil {
		return err
	}
	if err := s.flushSandboxTraffic(ctx, stream, instance, act); err != nil {
		return err
	}
	if err := s.sendSandboxUpload(ctx, stream, instance, act); err != nil {
		return err
	}
	if u := act.handoffUsage; u != nil {
		if err := stream.Send(sandboxUsageEvent(u)); err != nil {
			return err
		}
	}
	return errSandboxHandedOff
}

// HandOffSandboxes gives a stopping vmmd's adoptable sessions to its
// successor before the others are evacuated: it records each one's usage
// so far, ends its stream Unavailable and keeps its VM. Sessions kept for a
// reattach are handed over too. It returns how many it handed over.
func (s *Server) HandOffSandboxes(ctx context.Context) int {
	adopter, ok := s.vmm.(sandboxAdopter)
	if !s.sandboxAdopt || !ok {
		return 0
	}
	handed := 0
	s.sandboxRuns.Range(func(k, v any) bool {
		if ctx.Err() != nil {
			return false
		}
		instance, act := k.(string), v.(*sandboxActivity)
		if s.handOffSandbox(adopter, instance, act) {
			handed++
		}
		return true
	})
	if handed > 0 && s.log != nil {
		s.log.Info("vmmd: sandbox sessions handed to the successor", "sessions", handed)
	}
	return handed
}

func (s *Server) handOffSandbox(adopter sandboxAdopter, instance string, act *sandboxActivity) bool {
	// Fence pauses and forks first, then refuse a session with a capture or
	// backup in flight: ending its stream would lose the result, so it is
	// evacuated as before.
	act.mu.Lock()
	st := act.adopt
	busy := act.pausing || act.handingOff
	if st != nil && !busy {
		act.handingOff = true
	}
	act.mu.Unlock()
	if st == nil || busy {
		return false
	}
	unfence := func() {
		act.mu.Lock()
		act.handingOff = false
		act.mu.Unlock()
	}
	// A volume still loading needs this process: its VM would wait on the
	// successor, which ends it (ADR-20261227150000).
	if st.volumeLoading(s.sandboxVolumes) {
		unfence()
		return false
	}
	if act.askedToLeave.Load() || act.gone.Load() || act.closing.Load() || act.handedOff.Load() || act.forking.Load() || act.volumeBackingUp.Load() {
		unfence()
		return false
	}
	next := *st
	if act.usage != nil {
		// The same snapshot is the successor's base and the ending stream's
		// last report. The VM's time between this and the successor's meter
		// start (the stop's evacuation wait and the restart) is not metered.
		u := act.usage.Snapshot()
		next.Usage = &u
	}
	if recorded, err := s.recordSandboxAdoption(adopter, act, &next); err != nil || !recorded {
		s.log.Warn("sandbox: session not handed over; it is evacuated", "instance", instance, "recorded", recorded, "err", err)
		unfence()
		return false
	}
	act.handoffUsage = next.Usage
	// Under the detach lock: a stream ending now either detached the VM
	// first, and it is taken back here, or sees handedOff and keeps it
	// (detachSandbox). A kept VM's grace timer then finds it gone.
	s.sandboxDetachMu.Lock()
	if v, ok := s.sandboxDetached.Load(instance); ok && v.(*detachedSandbox).act == act {
		s.sandboxDetached.CompareAndDelete(instance, v)
	}
	act.handedOff.Store(true)
	s.sandboxDetachMu.Unlock()
	act.mu.Lock()
	act.cutAwakeLocked() // The successor asks the guest again.
	act.mu.Unlock()
	act.detached.Store(true) // No longer evacuated or counted live.
	close(act.handoff)
	return true
}

// AdoptSandboxes rebuilds the sessions whose VMs this vmmd adopted at
// startup and keeps each for its owner's reattach. It runs after fcvm's
// AdoptRestartSurvivors and before the gRPC server serves. A session whose
// state cannot be read is destroyed. It returns how many it kept.
func (s *Server) AdoptSandboxes(ctx context.Context) int {
	adopter, ok := s.vmm.(sandboxAdopter)
	vmm, vmmOK := s.vmm.(SandboxVMMAPI)
	if !s.sandboxAdopt || !ok || !vmmOK {
		return 0
	}
	kept := 0
	for _, a := range adopter.AdoptedSandboxes() {
		if err := s.adoptSandbox(vmm, a); err != nil { //nolint:contextcheck // the reattach grace timer outlives startup's ctx by design, as for any detached session
			s.log.Warn("sandbox: adopted session not kept; destroying it", "instance", a.Instance, "sandbox_id", a.SandboxID, "err", err)
			destroyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sandboxDestroyTimeout)
			_ = vmm.Destroy(destroyCtx, a.Instance)
			cancel()
			continue
		}
		kept++
	}
	if kept > 0 && s.log != nil {
		s.log.Info("vmmd: adopted sandbox sessions wait for their owners", "sessions", kept, "grace", s.reattachGrace())
	}
	return kept
}

func (s *Server) adoptSandbox(vmm SandboxVMMAPI, a fcvm.AdoptedSandbox) error {
	st, err := decodeSandboxAdoptState(a)
	if err != nil {
		return err
	}
	wake := st.Wake
	if st.volumeLoading(s.sandboxVolumes) {
		return errors.New("a volume of its was still loading")
	}
	act := newSandboxActivity(wake.SandboxID, wake.Plan)
	act.accountID = wake.AccountID
	act.owner = s.claimSandboxActivity(wake.Instance)
	s.endActivity(wake.Instance)
	act.volume, act.volumeBackupEvery, act.webLog = st.Volume, time.Duration(st.VolumeBackupEveryMs)*time.Millisecond, st.WebLog
	if st.Traffic {
		act.traffic = newSandboxTraffic()
	}
	act.upload.wanted.Store(wake.Upload != nil)
	if meter, ok := s.vmm.(sandboxMeter); ok {
		if m := meter.MeterSandbox(wake.Instance); m != nil {
			act.usage = continuedUsage(m, st.Usage)
		}
	}
	// Live stats start again with the adopted VM (ADR-20261214155209 §2).
	act.stats = s.startSandboxStats(wake, act, false)
	if runner, ok := s.vmm.(sandboxTaskRunner); ok {
		act.runAction = func(ctx context.Context, ra *vmmdpb.RunSandboxAction) { s.runSandboxAction(ctx, runner, wake, act, ra) }
	}
	act.adopt = st
	act.releaseNamed = s.claimAdoptedVolumes(wake)
	s.watchSandboxVM(wake.Instance, act)
	s.sandboxRuns.Store(wake.Instance, act)
	if !s.detachSandbox(wake, act, vmm, vmmdpb.WakeMethod(st.Method)) {
		act.releaseNamedVolumes()
		s.endSandboxActivity(wake.Instance, act)
		s.forgetSandboxActivity(wake.Instance, act.owner)
		return errors.New("vmmd is stopping or the VM ended")
	}
	s.keepAwake(wake.Instance, act)
	return nil
}

// decodeSandboxAdoptState reads a session's recorded state strictly.
func decodeSandboxAdoptState(a fcvm.AdoptedSandbox) (*sandboxAdoptState, error) {
	var st sandboxAdoptState
	dec := json.NewDecoder(bytes.NewReader(a.Session))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&st); err != nil {
		return nil, fmt.Errorf("adoption state: %w", err)
	}
	switch {
	case st.Version != sandboxAdoptStateVersion:
		return nil, fmt.Errorf("adoption state version %d", st.Version)
	case st.Wake.Instance != a.Instance || st.Wake.SandboxID != a.SandboxID || st.Wake.AccountID != a.AccountID:
		return nil, errors.New("adoption state names another session")
	case !st.Wake.Plan.Valid():
		return nil, errors.New("adoption state has no plan")
	}
	return &st, nil
}

// continuedUsage is a meter whose records continue base, the usage a
// predecessor reported, so a reattached owner's cumulative record goes on
// from where it was.
func continuedUsage(m fcvm.SandboxUsageMeter, base *fcvm.AgentRunUsage) fcvm.SandboxUsageMeter {
	if base == nil {
		return m
	}
	return &continuedMeter{inner: m, base: *base}
}

type continuedMeter struct {
	inner fcvm.SandboxUsageMeter
	base  fcvm.AgentRunUsage
}

func (c *continuedMeter) Snapshot() fcvm.AgentRunUsage { return addUsage(c.base, c.inner.Snapshot()) }
func (c *continuedMeter) Stop() fcvm.AgentRunUsage     { return addUsage(c.base, c.inner.Stop()) }

// addUsage is base followed by more: sums, the larger peak, and base's
// method and boot.
func addUsage(base, more fcvm.AgentRunUsage) fcvm.AgentRunUsage {
	out := base
	out.Samples += more.Samples
	out.ExpectedSamples += more.ExpectedSamples
	out.MeasuredMillis += more.MeasuredMillis
	out.PausedMillis += more.PausedMillis
	out.FrozenMillis += more.FrozenMillis
	out.PrivateMBMillis += more.PrivateMBMillis
	out.UnpausedPrivateMBMillis += more.UnpausedPrivateMBMillis
	out.BillableMBMillis += more.BillableMBMillis
	out.PeakPrivateMB = max(out.PeakPrivateMB, more.PeakPrivateMB)
	return out
}
