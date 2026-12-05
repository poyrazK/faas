package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// A zero audit ID means the deadline check made no traffic change.
type CanaryEventLossRecoveryStore interface {
	RecoverCanaryEventLoss(context.Context, string, string, string, int) (Deployment, int64, error)
}

func soleEventLossPredecessor(siblings []struct {
	ID    string
	Prior int
}) string {
	var predecessor string
	for _, sibling := range siblings {
		if sibling.Prior <= 0 {
			continue
		}
		if predecessor != "" {
			return ""
		}
		predecessor = sibling.ID
	}
	return predecessor
}

func validateEventLossRecoveryCandidate(d Deployment, expectedStep int) error {
	if !rolloutInFlight(d) || d.DeletedAt != nil || !IsProductionScope(d.Scope) ||
		IsServiceRollout(d) || d.CanaryTotalSteps < 2 || d.CanaryStep != d.CanaryTotalSteps-2 {
		return ErrCanaryStateInvalid
	}
	if d.CanaryStep != expectedStep {
		return ErrCanaryStepConflict
	}
	return nil
}

func eventLossRecoveryPredecessor(candidate, predecessor Deployment, pinned string) error {
	if pinned == "" || !sameDeploymentID(pinned, predecessor.ID) || predecessor.DeletedAt != nil ||
		!predecessor.CreatedAt.Before(candidate.CreatedAt) || rolloutInFlight(predecessor) || IsServiceRollout(predecessor) {
		return fmt.Errorf("%w: the pinned event loss rollback predecessor is no longer the sole serving predecessor", ErrCanaryStateInvalid)
	}
	return nil
}

func eventLossHoldDue(report *api.EventLossPromotionReport, now time.Time) bool {
	return report != nil && report.Hold != nil && !now.Before(report.Hold.DeadlineAt)
}

func eventLossRecoveryAudit(accountID string, d Deployment, report *api.EventLossPromotionReport, now time.Time) (string, json.RawMessage, DeploymentAudit, error) {
	reason := "Event loss hold deadline reached. " + report.Gate.Reason
	decision := api.ManualRolloutDecision(api.RolloutRuleAbortEventLossTimeout, "Event loss hold deadline reached", d.CanaryStep, d.TrafficPercent, now)
	decision.StableDeploymentID = report.Hold.PredecessorDeploymentID
	decision.EventLossPromotion = report
	encoded, err := json.Marshal(decision)
	if err != nil {
		return "", nil, DeploymentAudit{}, err
	}
	account, err := uuid.Parse(accountID)
	if err != nil {
		return "", nil, DeploymentAudit{}, err
	}
	data := withAuditDecision(rolloutRecoveryAuditData(reason, decision.StableDeploymentID, nil), encoded)
	return reason, encoded, DeploymentAudit{
		DeploymentID: uuid.MustParse(d.ID), AccountID: &account, Kind: DeployRolledBack,
		Actor: "meterd:event_loss_recovery", At: now, Data: data,
	}, nil
}

func (s *PgStore) RecoverCanaryEventLoss(ctx context.Context, accountID, appID, id string, step int) (Deployment, int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Deployment{}, 0, fmt.Errorf("begin event loss recovery: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	q := sqlc.New()
	lease, err := q.LockRouteHealthRecoveryLease(ctx, tx)
	if err != nil {
		return Deployment{}, 0, fmt.Errorf("%w: lock event loss recovery lease: %w", ErrSafeReleaseLeaseUnavailable, err)
	}
	snapshot, err := pgRoutePolicySnapshot(ctx, tx, accountID, appID, true)
	if err != nil {
		return Deployment{}, 0, err
	}
	d, err := pgLockRouteHealthRecoveryCandidate(ctx, tx, appID, id)
	if err != nil {
		return d, 0, err
	}
	if err := validateEventLossRecoveryCandidate(d, step); err != nil {
		return d, 0, err
	}
	now, err := pgRouteHealthRecoveryClock(ctx, tx, lease.Time)
	if err != nil {
		return d, 0, err
	}
	report, err := pgCanaryEventLossReport(ctx, tx, id)
	if err != nil || !eventLossHoldDue(report, now) || !snapshot.Account.MayDeploy() {
		return d, 0, err
	}
	managed, err := environmentGitOpsManagedForScopeTx(ctx, tx, appID, d.Scope)
	if err != nil {
		return d, 0, err
	}
	if managed {
		return d, 0, ErrCanaryStateInvalid
	}
	siblings, err := q.LockRouteHealthRecoverySiblings(ctx, tx, sqlc.LockRouteHealthRecoverySiblingsParams{
		AppID: appID, DeploymentID: id, Scope: d.Scope,
	})
	if err != nil {
		return d, 0, err
	}
	report, err = checkEventLossPromotionTx(ctx, tx, accountID, appID, id, 100, canaryEventLossCutover, nil)
	if err != nil && !errors.Is(err, ErrEventLossPromotionBlocked) {
		return d, 0, err
	}
	now, clockErr := pgRouteHealthRecoveryClock(ctx, tx, lease.Time)
	if clockErr != nil {
		return d, 0, clockErr
	}
	if err == nil {
		// Commit the passing recheck and clear the deadline. The worker still
		// has to request regular guarded promotion.
		return d, 0, tx.Commit(ctx)
	}
	if !eventLossHoldDue(report, now) || len(siblings) != 1 {
		return d, 0, ErrCanaryStateInvalid
	}
	stable := siblings[0]
	if err := eventLossRecoveryPredecessor(d, Deployment{
		ID: stable.ID, Status: DeployLive, CreatedAt: stable.CreatedAt.Time,
		CanaryTotalSteps: int(stable.CanaryTotalSteps), RolloutState: stable.RolloutState,
	}, report.Hold.PredecessorDeploymentID); err != nil {
		return d, 0, err
	}
	reason, decision, audit, err := eventLossRecoveryAudit(accountID, d, report, now)
	if err != nil {
		return d, 0, err
	}
	updated, auditID, err := s.recoverRolloutTx(ctx, tx, appID, id, stable.ID, "abort", reason, nil, &audit, decision)
	if err != nil {
		return updated, auditID, err
	}
	if _, err := pgRouteHealthRecoveryClock(ctx, tx, lease.Time); err != nil {
		return d, 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return d, 0, fmt.Errorf("commit event loss recovery: %w", err)
	}
	return updated, auditID, nil
}

func (m *MemStore) RecoverCanaryEventLoss(ctx context.Context, accountID, appID, id string, step int) (_ Deployment, _ int64, resultErr error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer m.invalidateChangedLifecycleSuccessorsLocked()

	d, ok := m.deployments[id]
	if !ok || d.AppID != appID {
		return d, 0, ErrNotFound
	}
	if err := validateEventLossRecoveryCandidate(d, step); err != nil {
		return d, 0, err
	}
	app, ok := m.eventSubscriptionAppLocked(appID)
	if !ok || !sameMemUUID(app.AccountID, accountID) || app.Status == AppDeleted {
		return d, 0, ErrNotFound
	}
	now := time.Now().UTC()
	if !m.safeReleaseWorkerLeaseUntil.After(now) {
		return d, 0, ErrSafeReleaseLeaseUnavailable
	}
	owner, _ := m.appResourceAccountLocked(app)
	stored := m.canaryEventLoss[id]
	if stored == nil || !eventLossHoldDue(&stored.report, now) || !owner.MayDeploy() {
		return d, 0, nil
	}
	if d.EnvironmentWorkloadManaged() || m.environmentGitOpsManagedForScopeLocked(appID, d.Scope) {
		return d, 0, ErrCanaryStateInvalid
	}
	snapshot := *stored
	snapshot.pending = maps.Clone(stored.pending)
	defer func() {
		if resultErr != nil {
			m.canaryEventLoss[id] = &snapshot
		}
	}()
	report, err := m.checkEventLossPromotionLocked(ctx, d, 100, true, nil)
	if err != nil && !errors.Is(err, ErrEventLossPromotionBlocked) {
		return d, 0, err
	}
	now = time.Now().UTC()
	if !m.safeReleaseWorkerLeaseUntil.After(now) {
		return d, 0, ErrSafeReleaseLeaseUnavailable
	}
	if err == nil {
		return d, 0, nil
	}
	if !eventLossHoldDue(report, now) {
		return d, 0, ErrCanaryStateInvalid
	}
	var stable Deployment
	for _, other := range m.deployments {
		if other.AppID == appID && other.ID != id && other.Status == DeployLive && other.TrafficPercent > 0 &&
			normalizedDeploymentScope(other.Scope) == normalizedDeploymentScope(d.Scope) {
			if stable.ID != "" {
				return d, 0, ErrCanaryStateInvalid
			}
			stable = other
		}
	}
	if err := eventLossRecoveryPredecessor(d, stable, report.Hold.PredecessorDeploymentID); err != nil {
		return d, 0, err
	}
	reason, decision, audit, err := eventLossRecoveryAudit(accountID, d, report, now)
	if err != nil {
		return d, 0, err
	}
	return m.recoverRolloutLocked(ctx, appID, id, stable.ID, "abort", reason, &audit, decision)
}
