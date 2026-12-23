package state

import (
	"context"
	"time"
)

func deploymentPreferredForWake(candidate, current Deployment) bool {
	candidateServing := candidate.TrafficPercent > 0
	currentServing := current.TrafficPercent > 0
	if candidateServing != currentServing {
		return candidateServing
	}
	if candidate.CreatedAt.Equal(current.CreatedAt) {
		return candidate.ID > current.ID
	}
	return candidate.CreatedAt.After(current.CreatedAt)
}

type memServiceRolloutLiveRow struct {
	id        string
	createdAt time.Time
	service   bool
}

func previousMemServiceRolloutRow(target Deployment, rows []memServiceRolloutLiveRow) (memServiceRolloutLiveRow, bool) {
	var previous memServiceRolloutLiveRow
	found := false
	for _, row := range rows {
		if pinned := target.ServiceRolloutHandoff.PredecessorDeploymentID; pinned != "" && row.id != pinned {
			continue
		}
		if row.id == target.ID || row.service {
			continue
		}
		if target.ServiceRolloutHandoff.PredecessorDeploymentID == "" && !row.createdAt.Before(target.CreatedAt) && !target.CreatedAt.IsZero() {
			continue
		}
		if !found || row.createdAt.After(previous.createdAt) ||
			(row.createdAt.Equal(previous.createdAt) && row.id > previous.id) {
			previous = row
			found = true
		}
	}
	return previous, found
}

func (m *MemStore) serviceRolloutTargetLocked(id string) (Deployment, []memServiceRolloutLiveRow, error) {
	target, ok := m.deployments[id]
	if !ok {
		return Deployment{}, nil, ErrNotFound
	}
	if err := m.checkRuntimeUpgradeRecoveryLocked(target.AppID); err != nil {
		return Deployment{}, nil, err
	}
	if target.Status != DeployLive || !IsServiceRollout(target) {
		return Deployment{}, nil, ErrServiceRolloutInvalid
	}
	rows := make([]memServiceRolloutLiveRow, 0)
	for otherID, other := range m.deployments {
		if other.AppID != target.AppID ||
			normalizedDeploymentScope(other.Scope) != normalizedDeploymentScope(target.Scope) ||
			other.Status != DeployLive {
			continue
		}
		rows = append(rows, memServiceRolloutLiveRow{
			id:        otherID,
			createdAt: other.CreatedAt,
			service:   IsServiceRollout(other),
		})
	}
	return target, rows, nil
}

// FinalizeServiceRollout is the in-memory mirror of PgStore's atomic
// readiness-gated promotion. m.mu covers both the sibling cleanup and the
// target promotion, so a concurrent reconcile cannot observe a split state.
func (m *MemStore) FinalizeServiceRollout(ctx context.Context, id string) (Deployment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	target, rows, err := m.serviceRolloutTargetLocked(id)
	if err != nil {
		return Deployment{}, err
	}
	before := target
	if target.ServiceRolloutHandoff.ActiveAbort() || len(target.ServiceRolloutHandoff.RetiringInstanceIDs) > 0 {
		return target, ErrServiceRolloutInvalid
	}
	if err := m.checkMCPTaskCompatibilityCutoverLocked(target); err != nil {
		return target, err
	}
	previous, _ := previousMemServiceRolloutRow(target, rows)
	target, err = m.prepareServiceBindingLocked(ctx, target, ServiceRolloutActionPromote, target.ID, previous.id, "")
	if err != nil {
		return target, err
	}
	target.TrafficPercent = 100
	m.recordFirstTrafficLocked(target)
	for _, row := range rows {
		if row.id == id {
			continue
		}
		other := m.deployments[row.id]
		m.retainServingRevisionLocked(other, time.Now().UTC())
		if m.deploymentRevisionRetainedLocked(row.id) || m.deploymentInUsableReleaseLocked(row.id) {
			other.Status = DeployLive
		} else {
			other.Status = DeploySuperseded
		}
		other.TrafficPercent = 0
		m.putDeploymentLocked(row.id, other)
	}
	now := time.Now().UTC()
	target.RolloutState = "complete"
	target.RolloutCompletedAt = &now
	target.RolloutAbortedAt = nil
	target.RolloutAbortedReason = ""
	handoff := target.ServiceRolloutHandoff
	handoff.Action = ServiceRolloutActionPromote
	handoff.Phase = ServiceRolloutPhaseComplete
	handoff.LastError = ""
	handoff.UpdatedAt = &now
	handoff.CompletedAt = &now
	target.ServiceRolloutHandoff = handoff
	target.MCPTaskMigrationOverride = false
	m.putDeploymentLocked(id, target)
	m.enqueueRolloutOutcomeWebhooksLocked(before, target)
	return target, nil
}

// BeginServiceRolloutCutover mirrors the PostgreSQL two-phase handoff. It
// changes only traffic weights; every generation remains live until the
// scheduler completes the gateway acknowledgement and request-drain barriers.
func (m *MemStore) BeginServiceRolloutCutover(ctx context.Context, id string) (Deployment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.beginServiceRolloutCutoverLocked(ctx, id)
}
func (m *MemStore) beginServiceRolloutCutoverLocked(ctx context.Context, id string) (Deployment, error) {
	target, rows, err := m.serviceRolloutTargetLocked(id)
	if err != nil {
		return Deployment{}, err
	}
	if target.ServiceRolloutHandoff.ActiveAbort() {
		return target, ErrServiceRolloutInvalid
	}
	if err := m.checkMCPTaskCompatibilityCutoverLocked(target); err != nil {
		return target, err
	}
	previous, _ := previousMemServiceRolloutRow(target, rows)
	percent := serviceRolloutTraffic(ctx)
	if percent < target.TrafficPercent || (percent < 100 && previous.id == "") {
		return target, ErrServiceRolloutInvalid
	}
	target, err = m.prepareServiceBindingLocked(ctx, target, ServiceRolloutActionPromote, target.ID, previous.id, "")
	if err != nil {
		return target, err
	}
	if percent < 100 {
		old := m.deployments[previous.id]
		if old.TrafficPercent <= 0 {
			return target, ErrServiceRolloutInvalid
		}
		ready, desired, err := m.serviceRolloutReadyReplicasLocked(old)
		if err != nil {
			return target, err
		}
		if len(ready) < ServiceRolloutPredecessorTarget(desired, percent) {
			return target, ErrServiceRolloutNotReady
		}
	}
	if op, ok := m.checkedRollbacks[rollbackRequestID(ctx)]; ok && op.CutoverExpired(time.Now()) {
		return target, ErrRollbackCutoverExpired
	}
	target, err = m.completeServiceBindingLocked(ctx, target)
	if err != nil {
		return target, err
	}
	target.TrafficPercent = percent
	m.recordFirstTrafficLocked(target)
	for _, row := range rows {
		other := m.deployments[row.id]
		if row.id == id {
			other.TrafficPercent = percent
		} else {
			m.retainServingRevisionLocked(other, time.Now().UTC())
			other.TrafficPercent = 0
			if row.id == previous.id {
				other.TrafficPercent = 100 - percent
			}
		}
		m.putDeploymentLocked(row.id, other)
	}
	now := time.Now().UTC()
	handoff := target.ServiceRolloutHandoff
	if handoff.StartedAt == nil || handoff.Action != ServiceRolloutActionPromote {
		handoff.StartedAt = &now
	}
	handoff.Action = ServiceRolloutActionPromote
	handoff.Phase = ServiceRolloutPhaseRouting
	handoff.PredecessorDeploymentID = previous.id
	handoff.RetryCount++
	handoff.LastError = ""
	handoff.UpdatedAt = &now
	handoff.CompletedAt = nil
	target.ServiceRolloutHandoff = handoff
	m.putDeploymentLocked(target.ID, target)
	return m.deployments[target.ID], nil
}

func (m *MemStore) BeginServiceRolloutAbort(ctx context.Context, id string) (Deployment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	target, rows, err := m.serviceRolloutTargetLocked(id)
	if err != nil {
		return Deployment{}, err
	}
	if !target.ServiceRolloutHandoff.ActiveAbort() {
		return target, ErrServiceRolloutInvalid
	}
	previous, found := previousMemServiceRolloutRow(target, rows)
	if !found || (target.ServiceRolloutHandoff.PredecessorDeploymentID != "" && target.ServiceRolloutHandoff.PredecessorDeploymentID != previous.id) {
		return target, ErrServiceRolloutInvalid
	}
	if err := m.checkUnreviewedRollbackLocked(target.AppID, target.Scope, previous.id); err != nil {
		return target, err
	}
	target, err = m.prepareServiceBindingLocked(ctx, target, ServiceRolloutActionAbort, previous.id, previous.id, target.ServiceRolloutHandoff.Reason)
	if err != nil {
		return target, err
	}
	target, err = m.completeServiceBindingLocked(ctx, target)
	if err != nil {
		return target, err
	}
	for _, row := range rows {
		other := m.deployments[row.id]
		if row.id == previous.id {
			other.TrafficPercent = 100
		} else {
			other.TrafficPercent = 0
		}
		m.putDeploymentLocked(row.id, other)
	}
	now := time.Now().UTC()
	handoff := target.ServiceRolloutHandoff
	handoff.Phase = ServiceRolloutPhaseRouting
	handoff.PredecessorDeploymentID = previous.id
	handoff.RetryCount++
	handoff.LastError = ""
	handoff.UpdatedAt = &now
	handoff.CompletedAt = nil
	target.TrafficPercent = 0
	target.ServiceRolloutHandoff = handoff
	m.putDeploymentLocked(target.ID, target)
	return target, nil
}

func (m *MemStore) UpdateServiceRolloutHandoff(_ context.Context, id string, handoff ServiceRolloutHandoff) (Deployment, error) {
	if !validServiceRolloutHandoff(handoff) {
		return Deployment{}, ErrServiceRolloutInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	target, ok := m.deployments[id]
	if !ok {
		return Deployment{}, ErrNotFound
	}
	if target.Status != DeployLive || !IsServiceRollout(target) {
		return target, ErrServiceRolloutInvalid
	}
	if !serviceRolloutHandoffCanReplace(target.ServiceRolloutHandoff, handoff) {
		return target, ErrServiceRolloutInvalid
	}
	handoff.BindingsCheck = target.ServiceRolloutHandoff.BindingsCheck
	handoff.RetiringInstanceIDs = target.ServiceRolloutHandoff.RetiringInstanceIDs
	target.ServiceRolloutHandoff = handoff
	m.putDeploymentLocked(id, target)
	return target, nil
}

// AbortServiceRollout is the in-memory mirror of PgStore's atomic rollback.
// It restores the newest older stable live row and closes every other live
// sibling so a failed rollout cannot leave an ambiguous serving set.
func (m *MemStore) AbortServiceRollout(ctx context.Context, id, reason string) (Deployment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	target, rows, err := m.serviceRolloutTargetLocked(id)
	if err != nil {
		return Deployment{}, err
	}
	before := target
	if len(target.ServiceRolloutHandoff.RetiringInstanceIDs) > 0 {
		return target, ErrServiceRolloutInvalid
	}
	previous, _ := previousMemServiceRolloutRow(target, rows)
	if err := m.checkUnreviewedRollbackLocked(target.AppID, target.Scope, previous.id); err != nil {
		return target, err
	}
	target, err = m.prepareServiceBindingLocked(ctx, target, ServiceRolloutActionAbort, previous.id, previous.id, reason)
	if err != nil {
		return target, err
	}
	delete(m.revisionPins, previous.id)
	previousID := previous.id
	now := time.Now().UTC()
	for _, row := range rows {
		if row.id == id {
			continue
		}
		other := m.deployments[row.id]
		if row.id == previousID {
			other.Status = DeployLive
			other.TrafficPercent = 100
			if target.ServiceRolloutHandoff.abortRoutingStarted() {
				other.PromotedAt = &now
			}
		} else if m.deploymentRevisionRetainedLocked(row.id) || m.deploymentInUsableReleaseLocked(row.id) {
			other.Status = DeployLive
			other.TrafficPercent = 0
		} else {
			other.Status = DeploySuperseded
			other.TrafficPercent = 0
		}
		m.putDeploymentLocked(row.id, other)
	}
	target.Status = DeploySuperseded
	if m.durableWorkRetainsDeploymentLocked(target.ID) {
		target.Status = DeployLive
	}
	target.TrafficPercent = 0
	target.RolloutState = "aborted"
	target.RolloutCompletedAt = nil
	target.RolloutAbortedAt = &now
	target.RolloutAbortedReason = reason
	handoff := target.ServiceRolloutHandoff
	handoff.Action = ServiceRolloutActionAbort
	handoff.Phase = ServiceRolloutPhaseComplete
	handoff.Reason = reason
	handoff.LastError = ""
	handoff.UpdatedAt = &now
	handoff.CompletedAt = &now
	target.ServiceRolloutHandoff = handoff
	m.putDeploymentLocked(id, target)
	m.enqueueRolloutOutcomeWebhooksLocked(before, target)
	return target, nil
}
