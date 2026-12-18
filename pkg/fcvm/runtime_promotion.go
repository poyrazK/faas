package fcvm

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/runtimeadmission"
)

// PromoteAdmitted resumes only the exact paused lease described by the saved
// parent receipt. The app policy gate spans validation, resume and receipt.
func (m *Manager) PromoteAdmitted(ctx context.Context, p runtimeadmission.Promotion) (*Instance, runtimeadmission.Receipt, error) {
	// An adopted guest's parent names the predecessor that issued it.
	p = p.Clone().Held(m.AdmissionHeldFrom(p.Binding.InstanceID, p.Parent))
	if err := p.Validate(time.Now()); err != nil {
		return nil, runtimeadmission.Receipt{}, err
	}
	identity, err := m.RuntimeAdmissionIdentity()
	if err != nil {
		return nil, runtimeadmission.Receipt{}, err
	}
	if p.Binding.NodeID != identity.NodeID || p.Binding.Incarnation != identity.Incarnation {
		return nil, runtimeadmission.Receipt{}, runtimeadmission.ErrStale
	}
	if p.Binding.ProtocolVersion == runtimeadmission.ArtifactProtocolVersion {
		if _, ok := m.vmm.(resumedSnapshotVMM); !ok || m.runtimeSnapshotRestoreVersion() != runtimeadmission.SnapshotRestoreVersion {
			return nil, runtimeadmission.Receipt{}, runtimeadmission.ErrUnavailable
		}
	}
	flightCtx, cancel := context.WithDeadline(ctx, time.Unix(0, p.Binding.ExpiresAtUnixNano))
	defer cancel()
	unlock, err := m.lockAppEgressPolicyForWake(flightCtx, p.Binding.AppID)
	if err != nil {
		return nil, runtimeadmission.Receipt{}, err
	}
	defer unlock()
	flight := &runtimeAdmissionFlight{ctx: flightCtx, cancel: cancel, done: make(chan struct{})}
	inst, err := m.consumeRuntimePromotion(p, flight)
	if err != nil {
		return nil, runtimeadmission.Receipt{}, err
	}
	defer m.finishRuntimeAdmissionFlight(p.Binding.InstanceID, flight)
	var r runtimeadmission.Receipt
	err = m.resumeHookWithNetwork(flightCtx, inst, func(ctx context.Context) error {
		var resumeErr error
		r, resumeErr = m.resumeAdmittedRuntime(withResumeIdentity(ctx, inst.resumeIdentity), inst.Lease, p)
		return resumeErr
	})
	if err == nil {
		m.mu.Lock()
		if m.live[p.Binding.InstanceID] != inst || !inst.Paused || !inst.runtimeAdmissionReceipt.Equal(p.Parent) {
			err = runtimeadmission.ErrStale
		} else {
			inst.Paused, inst.warmSpare = false, false
		}
		m.mu.Unlock()
		m.markAdoptionDirty(p.Binding.InstanceID)
	}
	if err == nil {
		// The promoted guest was restored from a snapshot and held paused, so
		// it still holds the capture's off-guest sockets, and the restored
		// netns has none of their state: an app reusing a pooled keep-alive
		// connection hung until its client timeout (ADR-20261110160000 covered
		// the wake and warm-spare resume paths, not admission promotion).
		m.releaseInheritedConnections(flightCtx, inst.Lease, inst.Lease.IsBuilder || inst.QualificationOnly)
		m.startLivenessLoop(context.WithoutCancel(ctx), p.Binding.InstanceID, inst.Lease.Slot, inst.LivenessProbe)
		m.startReadinessLoop(context.WithoutCancel(ctx), p.Binding.InstanceID, inst.Lease.Slot, inst.ReadinessProbe)
		m.startFrameworkReadyLoop(context.WithoutCancel(ctx), p.Binding.InstanceID)
	}
	m.mu.Lock()
	completed := time.Now()
	if err == nil {
		err = p.Validate(completed)
	}
	if err == nil {
		err = flightCtx.Err()
	}
	if err == nil && (m.live[p.Binding.InstanceID] != inst || inst.Paused || !inst.runtimeAdmissionReceipt.Equal(p.Parent)) {
		err = runtimeadmission.ErrStale
	}
	if err == nil {
		err = p.CheckReceipt(r, completed)
	}
	if err != nil {
		m.finishRuntimeAdmissionFlightLocked(p.Binding.InstanceID, flight)
		m.mu.Unlock()
		cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), api.ApplicationStandardRuntimeCleanupTimeout)
		defer cleanupCancel()
		return nil, runtimeadmission.Receipt{}, errors.Join(err, m.Destroy(cleanupCtx, p.Binding.InstanceID))
	}
	inst.Paused, inst.warmSpare, inst.runtimeAdmissionReceipt, inst.admissionHeldFrom = false, false, r.Clone(), ""
	m.finishRuntimeAdmissionFlightLocked(p.Binding.InstanceID, flight)
	m.mu.Unlock()
	// The promotion receipt replaces the parent in the adoption block now: a
	// successor holding the old one could not re-bind the promoted guest.
	if w := m.adoption.Load(); w != nil {
		if err := m.commitAdoption(p.Binding.InstanceID, w); err != nil && !errors.Is(err, errAdoptionRecordStale) {
			slog.Warn("vmmd: promotion receipt not recorded for adoption", "instance", p.Binding.InstanceID, "err", err)
		}
	}
	return inst, r, nil
}

func (m *Manager) resumeAdmittedRuntime(ctx context.Context, lease Lease, p runtimeadmission.Promotion) (runtimeadmission.Receipt, error) {
	if p.Binding.ProtocolVersion == runtimeadmission.ArtifactProtocolVersion {
		v, ok := m.vmm.(resumedSnapshotVMM)
		if !ok {
			return runtimeadmission.Receipt{}, runtimeadmission.ErrUnavailable
		}
		observation, err := v.PromoteSnapshotVerified(ctx, lease, p.Clone())
		if err != nil {
			return runtimeadmission.Receipt{}, err
		}
		return observation.receipt(p, time.Now())
	}
	if err := m.vmm.ResumeVM(ctx, lease); err != nil {
		return runtimeadmission.Receipt{}, err
	}
	if err := m.vmm.TriggerResumeHook(ctx, lease, time.Now().UnixNano()); err != nil {
		return runtimeadmission.Receipt{}, err
	}
	r := p.Parent.Clone()
	r.Binding, r.Paused, r.CompletedAtUnixNano = p.Binding, false, time.Now().UnixNano()
	return r, p.CheckReceipt(r, time.Now())
}

func (m *Manager) consumeRuntimePromotion(p runtimeadmission.Promotion, flight *runtimeAdmissionFlight) (*Instance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if err := p.Validate(now); err != nil {
		return nil, err
	}
	if err := flight.ctx.Err(); err != nil {
		return nil, err
	}
	inst := m.live[p.Binding.InstanceID]
	if inst == nil || !inst.Paused || inst.AppTaskOnly || inst.ExecutionOnly || !inst.runtimeAdmissionReceipt.Equal(p.Parent) || inst.Lease.Instance != p.Binding.InstanceID || inst.AppID != p.Binding.AppID || inst.AccountID != p.Binding.AccountID || inst.DeploymentID != p.Binding.DeploymentID || inst.Net.Netns != p.Parent.Netns || inst.Lease.HostIP.String() != p.Parent.HostIP || int32(inst.Lease.UID) != p.Parent.LeaseUID || m.vmm == nil {
		return nil, runtimeadmission.ErrStale
	}
	for token, expiry := range m.runtimeAdmissionTokens {
		if !now.Before(expiry) {
			delete(m.runtimeAdmissionTokens, token)
		}
	}
	if _, used := m.runtimeAdmissionTokens[p.Binding.Token]; used || m.runtimeAdmissionFlights[p.Binding.InstanceID] != nil {
		return nil, runtimeadmission.ErrReplay
	}
	if len(m.runtimeAdmissionTokens) >= api.ApplicationStandardRuntimeAdmissionReplayLimit {
		return nil, runtimeadmission.ErrCapacity
	}
	input := inst.runtimeAdmissionEgress
	input.admission = &p.Binding
	if err := m.checkAdmittedEgressLocked(input); err != nil {
		return nil, err
	}
	m.ensureRuntimeAdmissionMapsLocked()
	m.runtimeAdmissionTokens[p.Binding.Token] = time.Unix(0, p.Binding.ExpiresAtUnixNano)
	m.runtimeAdmissionFlights[p.Binding.InstanceID] = flight
	return inst, nil
}
