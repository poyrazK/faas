package state

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

var _ CheckedRollbackStore = (*MemStore)(nil)

func cloneRollback(r api.RollbackOperation) api.RollbackOperation {
	raw, _ := json.Marshal(r)
	var out api.RollbackOperation
	_ = json.Unmarshal(raw, &out)
	return out
}
func (m *MemStore) checkedRollbackForTargetLocked(id string) (api.RollbackOperation, bool) {
	for _, r := range m.checkedRollbacks {
		if r.TargetDeploymentID == id && !rollbackTerminal(r) {
			return r, true
		}
	}
	return api.RollbackOperation{}, false
}
func (m *MemStore) CheckedRollbackForTarget(_ context.Context, id string) (api.RollbackOperation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.checkedRollbackForTargetLocked(id)
	if !ok {
		return r, ErrNotFound
	}
	return cloneRollback(r), nil
}
func (m *MemStore) GetCheckedRollback(_ context.Context, acct, app, id string) (api.RollbackOperation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.checkedRollbacks[id]
	a := m.apps[app]
	if !ok || r.AppID != app || a.AccountID != acct || a.Status == AppDeleted {
		return api.RollbackOperation{}, ErrNotFound
	}
	return cloneRollback(r), nil
}
func (m *MemStore) ListPendingCheckedRollbacks(context.Context) ([]api.RollbackOperation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []api.RollbackOperation{}
	for _, r := range m.checkedRollbacks {
		if !rollbackTerminal(r) {
			out = append(out, cloneRollback(r))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].UpdatedAt.Before(out[j].UpdatedAt)
	})
	if len(out) > api.ServiceBindingCheckBatchSize {
		out = out[:api.ServiceBindingCheckBatchSize]
	}
	return out, nil
}
func (m *MemStore) rollbackRowsLocked(r api.RollbackOperation) []Deployment {
	rows := []Deployment{}
	for _, d := range m.deployments {
		if d.AppID == r.AppID && sameServingLane(d.Scope, r.Scope) {
			rows = append(rows, d)
		}
	}
	return rows
}
func (m *MemStore) CreateCheckedRollback(ctx context.Context, acct, app, target, current, reason string) (api.RollbackOperation, error) {
	if err := validateCheckedRollbackArguments(acct, app, target, current, reason); err != nil {
		return api.RollbackOperation{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	id, err := checkedRollbackAttemptID(ctx)
	if err != nil {
		return api.RollbackOperation{}, err
	}
	if project, ok := projectRollbackAdmissionFrom(ctx); ok {
		id = project.step.AttemptID
	} else if id != "" {
		a, ok := m.apps[app]
		if !ok || a.AccountID != acct || a.Status == AppDeleted {
			return api.RollbackOperation{}, ErrNotFound
		}
		if prior, ok := m.checkedRollbacks[id]; ok {
			return api.RollbackOperation{}, checkedRollbackAttemptError(ctx, prior, app, target, current, reason)
		}
		d := m.deployments[target]
		if !checkedRollbackAttemptMode(a.Manifest.ExecutionMode) || normalizedDeploymentScope(d.Scope) != api.DefaultEnvScope {
			return api.RollbackOperation{}, ErrInvalidArgument
		}
	}
	if claim, ok := routeMonitorRollbackClaim(ctx); ok {
		return m.createMonitorRollbackLocked(ctx, acct, app, target, current, reason, claim)
	}
	return m.createCheckedRollbackLocked(ctx, acct, app, target, current, reason, id)
}
func (m *MemStore) createCheckedRollbackLocked(ctx context.Context, acct, app, target, current, reason, id string) (api.RollbackOperation, error) {
	a, ok := m.apps[app]
	if !ok || a.AccountID != acct || a.Status == AppDeleted {
		return api.RollbackOperation{}, ErrNotFound
	}
	d, ok := m.deployments[target]
	if !ok || d.AppID != app {
		return api.RollbackOperation{}, ErrNoRollbackTarget
	}
	if err := m.checkLastHealthyLocked(ctx, acct, app, target, current); err != nil {
		return api.RollbackOperation{}, err
	}
	var preparation string
	if project, ok := projectRollbackAdmissionFrom(ctx); ok {
		parent := m.projectRollbackOperations[project.operation]
		if !parent.nextRun.After(time.Now()) {
			return api.RollbackOperation{}, ErrCheckedRollbackChanged
		}
		if err := project.validate(parent, a, d, m.deployments[current]); err != nil {
			return api.RollbackOperation{}, err
		}
		if _, exists := m.checkedRollbacks[id]; exists {
			return api.RollbackOperation{}, ErrRollbackAttemptAccepted
		}
		if parent.Phase == api.ProjectRollbackPreparing {
			preparation = parent.ID
		}
	}
	deployed, err := m.serviceAppForDeploymentLocked(a, d)
	if err != nil {
		return api.RollbackOperation{}, err
	}
	r := newCheckedRollback(app, d.Scope, target, current, reason, deployed.Manifest.ExecutionMode == api.ExecutionModeService)
	if err := bindRollbackCutover(ctx, &r); err != nil {
		return r, err
	}
	if err := bindRollbackHealth(ctx, &r); err != nil {
		return r, err
	}
	if r.Progressive {
		return r, ErrInvalidArgument
	}
	if r.LiveTraffic != nil {
		if err := checkRollbackMonitor(&r, m.routeMonitorConfigs[app], nil); err != nil {
			return r, err
		}
	}
	r.ProjectRollbackID = preparation
	if id != "" {
		r.ID = id
	}
	if !rollbackPairValid(r, d, m.deployments[current], m.rollbackRowsLocked(r)) {
		return r, ErrCheckedRollbackChanged
	}
	if err := m.checkAppRollbackGraphLocked(app, r.Scope, target); err != nil {
		return r, err
	}
	for _, existing := range m.checkedRollbacks {
		if existing.AppID == app && sameServingLane(existing.Scope, r.Scope) && !rollbackTerminal(existing) {
			return r, ErrConflict
		}
	}
	if err := m.checkAppRollbackUndoLocked(ctx, &r, true); err != nil {
		return r, err
	}
	reuseLive := m.checkedRollbackReuseLiveLocked(d)
	if reuseLive {
		if d.EnvironmentWorkloadManaged() || m.environmentGitOpsManagedForScopeLocked(d.AppID, d.Scope) {
			return r, ErrInvalidArgument
		}
		if err := m.requireLayerArtifactsRetainedLocked(m.deploymentLayerKeysLocked(d)); err != nil {
			return r, err
		}
		if err := m.preserveRollbackSuccessLocked(d); err != nil {
			return r, err
		}
		r.Status = "ready"
	} else {
		var err error
		d, err = m.prepareDeploymentRollbackLocked(ctx, app, target)
		if err != nil {
			return r, err
		}
		d.APIHostingReceipt = nil
	}
	d.TrafficPercentExplicit = true
	d.ServiceRolloutHandoff = rollbackHandoff(r)
	if r.Service {
		d.RolloutState = "rolling_out"
		if reuseLive {
			now := time.Now().UTC()
			d.RolloutStartedAt = &now
		}
	}
	m.putDeploymentLocked(target, d)
	if m.checkedRollbacks == nil {
		m.checkedRollbacks = map[string]api.RollbackOperation{}
	}
	if r.UndoOf != "" {
		source := m.checkedRollbacks[r.UndoOf]
		if source.AutoUndoStatus == "pending" {
			delete(m.rollbackHealthDue, source.ID)
		}
		linkRollbackUndo(ctx, &source, r.ID)
		m.checkedRollbacks[source.ID] = source
	}
	m.checkedRollbacks[r.ID] = r
	m.pauseReleaseAutomationLocked(app, r.Scope)
	if m.checkedRollbackReleaseReviews == nil {
		m.checkedRollbackReleaseReviews = map[string][]ReleaseRun{}
	}
	m.checkedRollbackReleaseReviews[r.ID] = append([]ReleaseRun(nil), checkedRollbackReleaseReview(ctx)...)
	return cloneRollback(r), nil
}

func (m *MemStore) checkedRollbackReuseLiveLocked(d Deployment) bool {
	return d.Status == DeployLive && (d.RolloutCompletedAt != nil && m.deploymentServedLocked(d.ID) ||
		m.deploymentRevisionRetainedLocked(d.ID) || m.deploymentInUsableReleaseLocked(d.ID))
}
func (m *MemStore) markCheckedRollbackReadyLocked(ctx context.Context, d Deployment, r api.RollbackOperation) error {
	if d.Status != DeploySnapshotting || d.TrafficPercent != 0 {
		return ErrCheckedRollbackChanged
	}
	if !rollbackPairValid(r, d, m.deployments[r.CurrentDeploymentID], m.rollbackRowsLocked(r)) {
		return ErrCheckedRollbackChanged
	}
	if _, err := m.checkDeploymentDependenciesLocked(d.ID, time.Now().UTC(), false); err != nil {
		return err
	}
	d.Status = DeployLive
	if r.Service {
		now := time.Now().UTC()
		d.RolloutStartedAt = &now
	}
	if err := m.checkServiceCapacityDeploymentLocked(d); err != nil {
		return err
	}
	if err := m.captureAndStoreDeploymentSnapshotsLocked(ctx, d, true); err != nil {
		return err
	}
	m.putDeploymentLocked(d.ID, d)
	r.Status = "ready"
	r.UpdatedAt = time.Now().UTC()
	m.checkedRollbacks[r.ID] = r
	return nil
}
func (m *MemStore) CommitCheckedRollback(ctx context.Context, snapshot api.RollbackOperation) (api.RollbackOperation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.checkedRollbacks[snapshot.ID]
	if !ok || r.AppID != snapshot.AppID || r.TargetDeploymentID != snapshot.TargetDeploymentID || r.CurrentDeploymentID != snapshot.CurrentDeploymentID || r.Status != "ready" && r.Status != "blocked" {
		return r, ErrCheckedRollbackChanged
	}
	d := m.deployments[r.TargetDeploymentID]
	if d.Status != DeployLive || d.TrafficPercent != 0 || !rollbackPairValid(r, d, m.deployments[r.CurrentDeploymentID], m.rollbackRowsLocked(r)) {
		return r, ErrCheckedRollbackChanged
	}
	if r.CutoverExpired(time.Now()) {
		return r, ErrRollbackCutoverExpired
	}
	if r.LiveTraffic != nil {
		if err := checkRollbackMonitor(&r, m.routeMonitorConfigs[r.AppID], nil); err != nil {
			return r, err
		}
	}
	if err := authorizePreCutover(r, snapshot, m.apps[r.AppID], time.Now().UTC()); err != nil {
		return r, err
	}
	if h := r.PreCutoverHealth; h != nil {
		for _, dep := range []Deployment{d, m.deployments[r.CurrentDeploymentID]} {
			if dep.PromotedAt != nil && dep.PromotedAt.After(*h.StartedAt) || dep.RolloutCompletedAt != nil && dep.RolloutCompletedAt.After(*h.StartedAt) {
				return r, ErrCheckedRollbackChanged
			}
		}
	}
	deployed, err := m.serviceAppForDeploymentLocked(m.apps[r.AppID], d)
	if err != nil {
		return r, err
	}
	if r.Service != (deployed.Manifest.ExecutionMode == api.ExecutionModeService) {
		return r, ErrCheckedRollbackChanged
	}
	if deployed.Manifest.ExecutionMode == api.ExecutionModeWorker {
		if err := m.checkRollbackWorkerLocked(d, r); err != nil {
			return r, err
		}
	}
	if err := m.checkAppRollbackGraphLocked(r.AppID, r.Scope, d.ID); err != nil {
		return r, err
	}
	review := m.checkedRollbackReleaseReviews[r.ID]
	if err := checkRollbackReleaseReview(d.ID, m.releaseRunsCrossedByLocked(r.AppID, d.ID), m.releasesUndoneByDatabaseSwitchesLocked(r.AppID, r.Scope), review); err != nil {
		return r, err
	}
	ctx = WithCheckedRollbackReleaseReview(ctx, review)
	ctx = withCheckedRollback(ctx, r.ID)
	if err := m.checkBindingReleaseTrafficLocked(ctx, map[string]int{d.ID: 100}); err != nil {
		return r, err
	}
	if r.ProjectRollbackID == "" && m.legacyProjectRollbackPausedLocked(r) {
		return r, ErrProjectRollbackPaused
	}
	var undoArtifactKeys []string
	if r.ProjectRollbackID != "" {
		if err := m.checkMCPTaskCompatibilityCutoverLocked(d); err != nil {
			return r, err
		}
		if r.Service {
			ready, desired, err := m.serviceRolloutReadyReplicasLocked(d)
			if err != nil {
				return r, err
			}
			if len(ready) < ServiceRolloutReadyTarget(desired, 100) {
				return r, ErrServiceRolloutNotReady
			}
		}
		if err := m.authorizeProjectRollbackCutoverLocked(r); err != nil {
			return r, err
		}
		undoArtifactKeys, err = m.projectRollbackUndoArtifactKeysLocked(r)
		if err != nil {
			return r, err
		}
	}
	if err := m.checkAppRollbackUndoLocked(ctx, &r, false); err != nil {
		return r, err
	}
	stagedHold, err := m.stageAppRollbackUndoLocked(r)
	if err != nil {
		return r, err
	}
	if r.Service {
		var err error
		d, err = m.beginServiceRolloutCutoverLocked(WithServiceRolloutBindingRequest(ctx, r.ID), d.ID)
		if err != nil {
			return r, err
		}
		r.Status = "routing"
		r.AuditID = d.ServiceRolloutHandoff.BindingsCheck.AuditID
	} else {
		if err := m.checkMCPTaskCompatibilityCutoverLocked(d); err != nil {
			return r, err
		}
		accountID := uuid.MustParse(m.apps[r.AppID].AccountID)
		data, _ := json.Marshal(map[string]any{"request_id": r.ID, "target_deployment_id": r.TargetDeploymentID, "current_deployment_id": r.CurrentDeploymentID, "phase": "complete", "reason": r.Reason, "binding_fences": bindingReleaseFences(ctx), "crossed_releases": checkedRollbackCrossedReleaseIDs(ctx)})
		if r.CutoverExpired(time.Now()) {
			return r, ErrRollbackCutoverExpired
		}
		auditID, err := m.appendDeploymentAuditLocked(DeploymentAudit{DeploymentID: uuid.MustParse(d.ID), AccountID: &accountID, Kind: DeployRolledBack, Actor: "apid:checked_rollback", At: time.Now().UTC(), Data: data})
		if err != nil {
			return r, err
		}
		now := time.Now().UTC()
		for id, other := range m.deployments {
			if id == d.ID || other.AppID != r.AppID || !sameServingLane(other.Scope, r.Scope) || other.Status != DeployLive {
				continue
			}
			m.retainServingRevisionLocked(other, now)
			other.TrafficPercent = 0
			if expiry, ok := m.revisionPins[id]; !ok || !now.Before(expiry) {
				if !m.deploymentInUsableReleaseLocked(id) {
					other.Status = DeploySuperseded
				}
			}
			m.putDeploymentAtLocked(id, other, now)
		}
		d.TrafficPercent = 100
		d.RolloutState = "complete"
		d.RolloutCompletedAt = &now
		d.MCPTaskMigrationOverride = false
		m.putDeploymentAtLocked(d.ID, d, now)
		r.Status = "complete"
		r.CompletedAt = &now
		r.AuditID = strconv.FormatInt(auditID, 10)
	}
	r.Code = ""
	r.Blockers = nil
	r.UpdatedAt = time.Now().UTC()
	m.startRollbackHealthLocked(&r)
	m.holdAppRollbackUndoLocked(&r, stagedHold)
	m.checkedRollbacks[r.ID] = r
	m.holdProjectRollbackUndoArtifactsLocked(r.ProjectRollbackID, r.CurrentDeploymentID, undoArtifactKeys)
	return cloneRollback(r), nil
}
func (m *MemStore) UpdateCheckedRollback(ctx context.Context, snapshot api.RollbackOperation, status, code string, blockers []api.BindingCheckFinding) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.checkedRollbacks[snapshot.ID]
	if !ok {
		return ErrCheckedRollbackChanged
	}
	if c, ok := ctx.Value(cancelRollbackKey{}).(rollbackCancellation); ok && m.apps[r.AppID].AccountID != c.account {
		return ErrNotFound
	}
	status, code, blockers, err := checkedRollbackTransition(ctx, &r, snapshot, status, code, blockers)
	if err != nil {
		return err
	}
	d := m.deployments[r.TargetDeploymentID]
	if r.StoppedAt != nil && d.TrafficPercent != 0 {
		return ErrCheckedRollbackChanged
	}
	done := CheckedRollbackCompleted(r, d)
	if status == "complete" && !done {
		return ErrCheckedRollbackChanged
	}
	if status == "failed" && done {
		status, code, blockers = "complete", "", nil
	}
	if status == "failed" && d.TrafficPercent == 0 {
		if d.Status != DeployLive || !m.deploymentRevisionRetainedLocked(d.ID) && !m.deploymentInUsableReleaseLocked(d.ID) {
			d.Status = DeploySuperseded
		}
		d.RolloutState = "pending"
		if r.StoppedAt != nil || r.ProjectRollbackID != "" || code == api.CodeProjectRollbackPaused {
			d.ServiceRolloutHandoff = ServiceRolloutHandoff{}
		}
		m.putDeploymentLocked(d.ID, d)
	}
	r = blockedRollback(r, status, code, blockers)
	if status == "complete" && d.ServiceRolloutHandoff.CompletedAt != nil {
		doneAt := *d.ServiceRolloutHandoff.CompletedAt
		r.CompletedAt = &doneAt
	}
	m.startRollbackHealthLocked(&r)
	m.checkedRollbacks[r.ID] = r
	return nil
}
