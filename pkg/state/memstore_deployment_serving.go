package state

import "time"

// putDeploymentLocked stores d and records when it stopped serving traffic,
// mirroring the deployment_serving_ended_at trigger (migration
// 20261004234807528). Default and automatic rollback order their targets
// by that stamp, so they return to the deployment that served most
// recently rather than the one created most recently. The caller holds
// m.mu.
func (m *MemStore) putDeploymentLocked(id string, d Deployment) {
	m.putDeploymentAtLocked(id, d, time.Now().UTC())
}

// putDeploymentAtLocked lets a checked cutover record the promotion and
// its receipt at the same instant, even if the clock advances mid-write.
func (m *MemStore) putDeploymentAtLocked(id string, d Deployment, now time.Time) {
	if d.Status == DeployLive && d.TrafficPercent == 100 && routeRemovalProductionScope(d.Scope) {
		if p, ok := m.routeRemovalPolicies[d.AppID]; ok && p.BaselineDeploymentID != id {
			p.BaselineDeploymentID = id
			m.routeRemovalPolicies[d.AppID] = p
		}
	}
	prev, existed := m.deployments[id]
	if !existed {
		m.deploymentSequence++
		d.historySequence = m.deploymentSequence
	} else {
		d.historySequence = prev.historySequence
	}
	if existed && ((d.LastAutoRollbackAt != nil && (prev.LastAutoRollbackAt == nil || !d.LastAutoRollbackAt.Equal(*prev.LastAutoRollbackAt))) ||
		(d.Status == DeployLive && d.TrafficPercent == 100 && prev.TrafficPercent == 0 && m.deploymentServedLocked(id))) {
		m.pauseReleaseAutomationLocked(d.AppID, d.Scope)
	}
	if existed {
		d.ProjectDeployGroupID = prev.ProjectDeployGroupID
		d.projectDeployProjectID = prev.projectDeployProjectID
		if d.PromotedAt == nil || prev.PromotedAt != nil && prev.PromotedAt.After(*d.PromotedAt) {
			d.PromotedAt = prev.PromotedAt
		}
		if d.Status == DeployLive && d.TrafficPercent == 100 &&
			(prev.Status == DeployLive && prev.TrafficPercent < 100 || prev.Status != DeployLive && prev.RolloutCompletedAt != nil) {
			d.PromotedAt = &now
		}
	}
	if existed && prev.Status != DeployLive && d.Status == DeployLive && IsServiceRollout(d) {
		d.RolloutStartedAt = &now
	}
	d.StageState = preserveDeploymentStageAdmission(prev, d, existed)
	if !existed {
		m.capturePublicBuildURLsLocked(id, d)
	}
	m.consumeMCPReadinessOverrideLocked(prev, d)
	d = m.preserveFailedRollbackTargetLocked(id, d)
	m.recordAppliedLifecycleLocked(prev, d, existed)
	m.recordFirstTrafficLocked(d)
	switch {
	case deploymentServing(d):
		delete(m.deploymentServingEndedAt, id)
	case existed && deploymentServing(prev) && d.Status != DeploySnapshotting:
		if m.deploymentServingEndedAt == nil {
			m.deploymentServingEndedAt = map[string]time.Time{}
		}
		// Strictly increasing, so two transitions in one tick still order.
		at := now
		if !at.After(m.lastServingEndedAt) {
			at = m.lastServingEndedAt.Add(time.Nanosecond)
		}
		m.lastServingEndedAt = at
		m.deploymentServingEndedAt[id] = at
	}
	d.ServingEndedAt = nil
	if at, ok := m.deploymentServingEndedAt[id]; ok {
		d.ServingEndedAt = &at
	}
	m.settleAutomaticStagedCanaryLocked(prev, d)
	m.deployments[id] = d
	if !rolloutInFlight(d) || d.DeletedAt != nil {
		delete(m.canaryEventLoss, id)
	}
	if IsProductionScope(d.Scope) && (prev.Status != d.Status || prev.TrafficPercent != d.TrafficPercent || prev.RolloutState != d.RolloutState) {
		m.applyServingEventSubscriptionsLocked(d.AppID)
	}
}

// preserveFailedRollbackTargetLocked mirrors the rollback failure trigger
// before traffic validation, so validation sees the same alias eligibility
// that putDeploymentLocked will publish. It does not change stored intent.
func (m *MemStore) preserveFailedRollbackTargetLocked(id string, d Deployment) Deployment {
	prev, existed := m.deployments[id]
	if existed && prev.Status == DeploySnapshotting && d.Status == DeployFailed && m.deploymentServedLocked(id) {
		d.Status = DeploySuperseded
	}
	return d
}

// deploymentServedLocked reports whether id stopped serving traffic at some
// point (deployments.serving_ended_at IS NOT NULL).
func (m *MemStore) deploymentServedLocked(id string) bool {
	_, ok := m.deploymentServingEndedAt[id]
	return ok
}

// deploymentServing reports whether d currently receives traffic.
func deploymentServing(d Deployment) bool {
	return d.Status == DeployLive && d.TrafficPercent > 0
}

// rollbackRecencyLocked is the rollback ordering key, matching PgStore's
// coalesce(serving_ended_at, created_at): when d stopped serving, else when
// it was created.
func (m *MemStore) rollbackRecencyLocked(d Deployment) time.Time {
	if at, ok := m.deploymentServingEndedAt[d.ID]; ok {
		return at
	}
	return d.CreatedAt
}

// rollbackMoreRecentLocked reports whether a should be preferred over b as
// a rollback target: more recently serving, then newer, then the larger id
// (PgStore's ORDER BY ... created_at DESC, id DESC).
func (m *MemStore) rollbackMoreRecentLocked(a, b Deployment) bool {
	ra, rb := m.rollbackRecencyLocked(a), m.rollbackRecencyLocked(b)
	if !ra.Equal(rb) {
		return ra.After(rb)
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.After(b.CreatedAt)
	}
	return a.ID > b.ID
}
