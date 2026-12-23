package state

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var ErrDatabaseSwitchPromotionChanged = errors.New("state: database switch release ownership changed")

func (sw DatabaseSwitch) promotes(d Deployment) bool {
	return !sw.KeepsRelease() && sw.Phase == DatabaseSwitchSwitching && d.ID == sw.TargetDeploymentID
}

func (sw DatabaseSwitch) compensates(d Deployment) bool {
	return !sw.KeepsRelease() && sw.Phase == DatabaseSwitchAborting && d.ID == sw.FromDeploymentID
}

func (s *PgStore) OwnsDatabaseSwitchPromotion(ctx context.Context, sw DatabaseSwitch) (bool, error) {
	return databaseSwitchOwnsPromotion(ctx, s.pool, sw.ID)
}

func databaseSwitchOwnsPromotion(ctx context.Context, db sqlc.DBTX, id string) (bool, error) {
	var owns bool
	err := db.QueryRow(ctx, "SELECT database_switch_owns_release($1)", id).Scan(&owns)
	return owns, mapErr(err)
}

func recordDatabaseSwitchPromotionTx(ctx context.Context, tx pgx.Tx, d Deployment) error {
	sw, ok := databaseSwitchLease(ctx)
	if !ok || !sw.promotes(d) {
		return nil
	}
	_, err := tx.Exec(ctx, "UPDATE release_database_switches sw SET release_promotion_epoch=greatest(d.promoted_at,d.rollout_completed_at) FROM deployments d WHERE sw.id=$1 AND d.id=sw.target_deployment_id", sw.ID)
	return mapErr(err)
}

func checkDatabaseSwitchPublicationTx(ctx context.Context, tx pgx.Tx, sw DatabaseSwitch, d Deployment) error {
	if sw.compensates(d) {
		owns, err := databaseSwitchOwnsPromotion(ctx, tx, sw.ID)
		if err == nil && !owns {
			return ErrDatabaseSwitchPromotionChanged
		}
		return err
	}
	if !sw.promotes(d) {
		return nil
	}
	if d.Status == DeployLive && d.TrafficPercent > 0 {
		return ErrDatabaseSwitchPromotionChanged
	}
	scopes := servingLaneScopes(sw.Scope)
	if sw.FromDeploymentID == "" {
		var serving bool
		err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM deployments WHERE app_id=$1 AND scope=ANY($2::text[]) AND deleted_at IS NULL AND status='live' AND traffic_percent>0)", sw.AppID, scopes).Scan(&serving)
		if err != nil {
			return mapErr(err)
		}
		if serving {
			return ErrDatabaseSwitchPromotionChanged
		}
	} else {
		op := api.RollbackOperation{AppID: sw.AppID, Scope: sw.Scope, TargetDeploymentID: d.ID, CurrentDeploymentID: sw.FromDeploymentID}
		if err := rollbackCurrentMatches(ctx, tx, op); errors.Is(err, ErrCheckedRollbackChanged) {
			return ErrDatabaseSwitchPromotionChanged
		} else if err != nil {
			return err
		}
	}
	return checkReservedDatabaseSwitchCutover(ctx, tx, sw)
}

func (m *MemStore) OwnsDatabaseSwitchPromotion(_ context.Context, sw DatabaseSwitch) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ownsDatabaseSwitchPromotionLocked(m.databaseSwitches[sw.ID]), nil
}

func (m *MemStore) ownsDatabaseSwitchPromotionLocked(sw DatabaseSwitch) bool {
	d := m.deployments[sw.TargetDeploymentID]
	epoch := databaseSwitchPromotionEpoch(d)
	return d.Status == DeployLive && d.TrafficPercent == 100 && d.DeletedAt == nil &&
		sw.releasePromotionEpoch != nil && epoch != nil && epoch.Equal(*sw.releasePromotionEpoch)
}

func (m *MemStore) recordDatabaseSwitchPromotionLocked(ctx context.Context, d Deployment) {
	if sw, ok := databaseSwitchLease(ctx); ok && sw.promotes(d) {
		saved := m.databaseSwitches[sw.ID]
		saved.releasePromotionEpoch = databaseSwitchPromotionEpoch(d)
		m.databaseSwitches[sw.ID] = saved
	}
}

func databaseSwitchPromotionEpoch(d Deployment) *time.Time {
	if d.PromotedAt != nil && (d.RolloutCompletedAt == nil || d.PromotedAt.After(*d.RolloutCompletedAt)) {
		return d.PromotedAt
	}
	return d.RolloutCompletedAt
}

func (m *MemStore) checkDatabaseSwitchPublicationLocked(sw DatabaseSwitch, d Deployment) error {
	saved := m.databaseSwitches[sw.ID]
	if sw.compensates(d) && !m.ownsDatabaseSwitchPromotionLocked(saved) {
		return ErrDatabaseSwitchPromotionChanged
	}
	if !sw.promotes(d) {
		return nil
	}
	if d.Status == DeployLive && d.TrafficPercent > 0 {
		return ErrDatabaseSwitchPromotionChanged
	}
	r := api.RollbackOperation{AppID: sw.AppID, Scope: sw.Scope, TargetDeploymentID: d.ID, CurrentDeploymentID: sw.FromDeploymentID}
	rows := m.rollbackRowsLocked(r)
	if sw.FromDeploymentID == "" {
		for _, other := range rows {
			if other.Status == DeployLive && other.TrafficPercent > 0 && other.DeletedAt == nil {
				return ErrDatabaseSwitchPromotionChanged
			}
		}
	} else if !rollbackPairValid(r, d, m.deployments[sw.FromDeploymentID], rows) {
		return ErrDatabaseSwitchPromotionChanged
	}
	return m.checkDatabaseSwitchReleaseReviewLocked(saved)
}
