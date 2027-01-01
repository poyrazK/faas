package vmmdgrpc

// adr: 20261122132055 §3 — a fork captures a running session VM without
// ending it: the guest pauses only while the capture is written and its
// volume cloned, then runs on. The capture and the volume clone upload in
// the background, as a pause's do; each fork restores them into a session of
// its own.

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// sandboxForker is the VMM surface a fork needs; *fcvm.Manager has it.
type sandboxForker interface {
	ForkSandbox(ctx context.Context, f fcvm.SandboxFork) (fcvm.SandboxForked, error)
}

// sandboxEnvCounter asks a guest how many session environment variables
// are set (ADR-20261209094558 §1.2); *fcvm.Manager has it.
type sandboxEnvCounter interface {
	SandboxSessionEnvCount(ctx context.Context, instance, sandboxID string) (int, error)
}

// sandboxSessionStateTimeout bounds the guest's session_state answer.
const sandboxSessionStateTimeout = 5 * time.Second

// noSessionEnvRefusal checks, for a checkpoint capture, that the
// session's environment is empty: every session restored from the template
// would inherit it. It returns the refusal reason, or "" to go on.
func (s *Server) noSessionEnvRefusal(ctx context.Context, instance, sandboxID string) string {
	counter, ok := s.vmm.(sandboxEnvCounter)
	if !ok {
		return "unsupported"
	}
	stateCtx, cancel := context.WithTimeout(ctx, sandboxSessionStateTimeout)
	defer cancel()
	// An idle session's guest may be quiet-paused (ADR-1151) and answer
	// nothing until it is resumed.
	s.beginActivity(instance)
	defer s.endActivity(instance)
	if err := s.prepareGuest(stateCtx, instance); err != nil {
		s.log.Warn("sandbox: resume before a checkpoint capture failed", "instance", instance, "err", err)
		return "failed"
	}
	n, err := counter.SandboxSessionEnvCount(stateCtx, instance, sandboxID)
	var guestErr *sandboxproto.GuestError
	switch {
	case errors.As(err, &guestErr):
		return "unsupported_guest"
	case err != nil:
		s.log.Warn("sandbox: session state before a checkpoint capture failed", "instance", instance, "err", err)
		return "failed"
	case n > 0:
		return "session_env_set"
	}
	return ""
}

// forkSandbox captures the session VM and answers forked, or fork_refused;
// the VM keeps running either way.
func (s *Server) forkSandbox(ctx context.Context, instance string, act *sandboxActivity, f *vmmdpb.RunSandboxFork) *vmmdpb.RunSandboxEvent {
	refuse := func(reason string) *vmmdpb.RunSandboxEvent {
		return &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_ForkRefused{ForkRefused: &vmmdpb.RunSandboxForkRefused{Reason: reason}}}
	}
	forker, ok := s.vmm.(sandboxForker)
	if !ok {
		return refuse("unsupported")
	}
	if id, err := uuid.Parse(f.GetCaptureId()); err != nil || id.String() != f.GetCaptureId() {
		return refuse("invalid")
	}
	act.mu.Lock()
	pausing := act.pausing
	act.mu.Unlock()
	if pausing || !act.forking.CompareAndSwap(false, true) {
		return refuse("busy")
	}
	defer act.forking.Store(false)
	// A handover checks forking after fencing; checking the fence after
	// taking forking means one of the two always sees the other.
	act.mu.Lock()
	fenced := act.pausing || act.handingOff || act.handedOff.Load()
	act.mu.Unlock()
	if fenced {
		return refuse("busy")
	}
	if err := s.thawSandbox(ctx, instance, act); err != nil {
		s.log.Warn("sandbox: thaw before a fork failed", "instance", instance, "err", err)
		return refuse("failed")
	}
	if f.GetRequireNoSessionEnv() {
		if reason := s.noSessionEnvRefusal(ctx, instance, act.sandboxID); reason != "" {
			return refuse(reason)
		}
	}
	spec := fcvm.SandboxFork{Instance: instance, SandboxID: act.sandboxID, AccountID: act.accountID, CaptureID: f.GetCaptureId()}
	if act.volume && s.sandboxVolumes != nil && s.sandboxStorage != nil {
		spec.Volumes, spec.VolumeBackupID = s.sandboxVolumes, uuid.NewString()
	}
	if s.sandboxVolumes != nil && s.sandboxStorage != nil && !f.GetRequireNoSessionEnv() {
		// A checkpoint's session writes none (ADR-20261209094558 §2.5).
		for _, w := range act.namedWriters {
			spec.Volumes = s.sandboxVolumes
			spec.NamedVolumes = append(spec.NamedVolumes, fcvm.SandboxForkVolume{VolumeID: w.volumeID, VersionID: uuid.NewString()})
		}
	}
	started := time.Now()
	// A start that cannot restore the capture's memory, or asks for its disk
	// only, cold boots on the drive alone. A guest that cannot sync is
	// captured anyway: the memory still holds the writes.
	s.syncSandboxGuest(ctx, instance, act)
	forked, err := forker.ForkSandbox(ctx, spec)
	s.ops.Observe("SandboxFork", time.Since(started), err)
	if err != nil {
		s.log.Warn("sandbox: fork failed", "instance", instance, "err", err)
		return refuse("failed")
	}
	snap := forked.Snapshot
	s.publishSandboxCapture(ctx, snap.StorageKey)
	var volumeBackup string
	if forked.Volume != nil {
		s.uploadVolumeBackup(ctx, forked.Volume)
		volumeBackup = forked.Volume.ID
	}
	var named []*vmmdpb.RunSandboxForkVolumeVersion
	for _, p := range forked.Named {
		s.uploadVolumeBackup(ctx, p)
		named = append(named, &vmmdpb.RunSandboxForkVolumeVersion{VolumeId: p.SandboxID, VersionId: p.ID})
	}
	return &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_Forked{Forked: &vmmdpb.RunSandboxForked{
		Snapshot: &vmmdpb.AgentRunSnapshot{StorageKey: snap.StorageKey, VmstateStorageKey: snap.VMStateStorageKey,
			FcVersion: snap.FCVersion, MemBytes: snap.MemBytes},
		VmstateBytes: forked.Info.VMStateBytes, ForkMs: time.Since(started).Milliseconds(), HasBacking: forked.HasBacking,
		VolumeBackupId: volumeBackup, SessionEnvChecked: f.GetRequireNoSessionEnv(), NamedVersions: named}}}
}
