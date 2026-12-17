package state

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var ErrAppRollbackUndoChanged = errors.New("state: rollback undo expired, already started, or no longer matches production")

type appRollbackUndoKey struct{}
type appRollbackUndo struct {
	operation, audit string
	verified         []ProjectRollbackProtectionArtifact
	lease            *time.Time
	confirmation     *RollbackTrafficObservation
}

// WithAppRollbackUndo binds admission to the reviewed cutover and the
// inventory verified by APID. Neither is supplied by the client as authority.
func WithAppRollbackUndo(ctx context.Context, source api.RollbackOperation, verified []ProjectRollbackProtectionArtifact) context.Context {
	return context.WithValue(ctx, appRollbackUndoKey{}, appRollbackUndo{operation: source.ID, audit: source.AuditID, verified: slices.Clone(verified)})
}

func standaloneCodeRollback(r api.RollbackOperation) bool {
	return r.Scope == api.DefaultEnvScope && r.Trigger == "" && r.ProjectRollbackID == "" && r.PromotionAttemptID == "" && r.UndoOf == ""
}

func undoSourceCurrent(source api.RollbackOperation, now time.Time) bool {
	return standaloneCodeRollback(source) && source.Status == "complete" && source.CompletedAt != nil &&
		source.AuditID != "" && source.UndoUntil != nil && now.Before(*source.UndoUntil)
}

// A revision can have left and re-entered production under the same UUID.
func AppRollbackUndoCurrent(source api.RollbackOperation, current Deployment, now time.Time) bool {
	return undoSourceCurrent(source, now) && current.ID == source.TargetDeploymentID && current.AppID == source.AppID &&
		normalizedDeploymentScope(current.Scope) == api.DefaultEnvScope && current.DeletedAt == nil && current.Status == DeployLive &&
		current.TrafficPercent == 100 && current.RolloutState == "complete" &&
		(current.PromotedAt == nil || !current.PromotedAt.After(*source.CompletedAt)) &&
		(current.RolloutCompletedAt == nil || !current.RolloutCompletedAt.After(*source.CompletedAt))
}

func matchesUndo(source, child api.RollbackOperation, admission bool) bool {
	if source.AppID != child.AppID || child.Scope != api.DefaultEnvScope || source.CurrentDeploymentID != child.TargetDeploymentID || source.TargetDeploymentID != child.CurrentDeploymentID || child.ProjectRollbackID != "" || child.Trigger != "" || child.PromotionAttemptID != "" {
		return false
	}
	if admission {
		return source.UndoOperationID == ""
	}
	return source.UndoOperationID == child.ID && child.UndoOf == source.ID
}

// Protect the displaced revision independently of successful production
// observations. A legacy deployment without a recoverable inventory must
// not prevent recovery of the app or advertise an undo it cannot support.
func undoHold(artifacts []ProjectRollbackProtectionArtifact, err error) (appRollbackRecord, error) {
	var p appRollbackRecord
	var missing *ProjectRollbackProtectionArtifactError
	if errors.As(err, &missing) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrLayerArtifactRetired) || errors.Is(err, ErrConflict) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	_, keys, size, err := projectRollbackProtectionAssets(artifacts)
	if err != nil {
		return p, err
	}
	p.keys, p.LayerBytes = slices.Sorted(maps.Keys(keys)), size
	return p, nil
}

func holdAppRollbackUndoTx(ctx context.Context, tx pgx.Tx, r *api.RollbackOperation) error {
	if !standaloneCodeRollback(*r) {
		return nil
	}
	var account string
	if err := tx.QueryRow(ctx, "select account_id::text from apps where id=$1", r.AppID).Scan(&account); err != nil {
		return err
	}
	p, err := undoHold(readAppArtifacts(ctx, tx, account, r.AppID, r.CurrentDeploymentID))
	if err != nil || len(p.keys) == 0 {
		return err
	}
	if err := requireLayerArtifactsRetainedTx(ctx, tx, p.keys); err != nil {
		if errors.Is(err, ErrLayerArtifactRetired) {
			return nil
		}
		return err
	}
	until := time.Now().UTC().Add(projectRollbackUndoArtifactWindow).Truncate(time.Microsecond)
	_, err = tx.Exec(ctx, `insert into app_rollback_protections (deployment_id,app_id,undo_until,storage_keys,layer_bytes)
 values ($1,$2,$3,$4,$5) on conflict (deployment_id) do update set
 undo_until=greatest(app_rollback_protections.undo_until,excluded.undo_until),
 storage_keys=excluded.storage_keys,layer_bytes=excluded.layer_bytes`, r.CurrentDeploymentID, r.AppID, until, p.keys, p.LayerBytes)
	if err == nil {
		r.UndoUntil = &until
	}
	return err
}

func (m *MemStore) stageAppRollbackUndoLocked(r api.RollbackOperation) (appRollbackRecord, error) {
	if !standaloneCodeRollback(r) {
		return appRollbackRecord{}, nil
	}
	p, err := undoHold(m.appRollbackArtifactsLocked(m.apps[r.AppID].AccountID, r.AppID, r.CurrentDeploymentID))
	if err != nil || len(p.keys) == 0 {
		return p, err
	}
	if err = m.requireLayerArtifactsRetainedLocked(p.keys); err != nil {
		if errors.Is(err, ErrLayerArtifactRetired) {
			return appRollbackRecord{}, nil
		}
		return appRollbackRecord{}, err
	}
	return p, nil
}

func (m *MemStore) holdAppRollbackUndoLocked(r *api.RollbackOperation, staged appRollbackRecord) {
	if len(staged.keys) == 0 {
		return
	}
	if m.appRollbackProtections == nil {
		m.appRollbackProtections = make(map[string]appRollbackRecord)
	}
	p := m.appRollbackProtections[r.CurrentDeploymentID]
	p.DeploymentID, p.keys, p.LayerBytes = r.CurrentDeploymentID, staged.keys, staged.LayerBytes
	until := time.Now().UTC().Add(projectRollbackUndoArtifactWindow)
	r.UndoUntil = &until
	if p.UndoUntil == nil || p.UndoUntil.Before(until) {
		p.UndoUntil = &until
	}
	m.appRollbackProtections[r.CurrentDeploymentID] = p
}

// All callers hold the app and deployment locks. The original receipt is
// linked in the same transaction as the new operation. At cutover, read
// everything again so a newer release, stale hold or replaced layer wins.
func checkAppRollbackUndoTx(ctx context.Context, tx pgx.Tx, r *api.RollbackOperation, admission bool) error {
	sourceID := r.UndoOf
	req, requested := ctx.Value(appRollbackUndoKey{}).(appRollbackUndo)
	if admission && requested {
		sourceID = req.operation
	}
	if sourceID == "" && !requested {
		return nil
	}
	if parsed, err := uuid.Parse(sourceID); err != nil || parsed == uuid.Nil {
		return ErrAppRollbackUndoChanged
	}
	q := sqlc.New()
	source, err := decodeCheckedRollback(q.LockCheckedRollback(ctx, tx, sqlc.LockCheckedRollbackParams{ID: mustPgUUID(sourceID), AppID: mustPgUUID(r.AppID)}))
	if errors.Is(err, ErrNotFound) {
		return ErrAppRollbackUndoChanged
	}
	if err != nil {
		return err
	}
	if !matchesUndo(source, *r, admission) || !undoSourceCurrent(source, time.Now()) {
		return ErrAppRollbackUndoChanged
	}
	if trafficUndoRequired(source, req, admission) {
		if err := checkRollbackTrafficRouteTx(ctx, tx, source, source.LiveTraffic.RouteGeneration, req.confirmation); err != nil {
			if errors.Is(err, errRollbackGatewayEvidencePending) {
				return ErrAppRollbackUndoChanged
			}
			return err
		}
		if rollbackLatencyUndoTriggered(source) {
			code, err := rollbackLatencyPredecessorBlockerTx(ctx, tx, source)
			if err != nil {
				return err
			}
			if code != "" {
				return ErrAppRollbackUndoChanged
			}
		}
	}
	var keys []string
	err = tx.QueryRow(ctx, `select p.storage_keys from deployments d join app_rollback_protections p on p.app_id=d.app_id
 where d.app_id=$1 and d.id=$2 and d.scope='default' and d.rollout_state='complete'
 and coalesce(greatest(d.promoted_at,d.rollout_completed_at)<=$3,true)
 and p.deployment_id=$4 and p.undo_until>clock_timestamp()`, r.AppID, r.CurrentDeploymentID, source.CompletedAt, r.TargetDeploymentID).Scan(&keys)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrAppRollbackUndoChanged
	}
	if err != nil {
		return err
	}
	layers, err := q.ReadDeploymentLayerArtifactKeys(ctx, tx, mustPgUUID(r.TargetDeploymentID))
	if err != nil {
		return err
	}
	if len(keys) == 0 || !slices.Equal(keys, projectRollbackUndoArtifactKeys(layers)) {
		return ErrAppRollbackUndoChanged
	}
	if err := requireLayerArtifactsRetainedTx(ctx, tx, keys); err != nil {
		return err
	}
	if !source.UndoUntil.After(time.Now()) {
		return ErrAppRollbackUndoChanged
	}
	if !admission {
		return nil
	}
	if req.audit != source.AuditID || len(req.verified) == 0 {
		return ErrAppRollbackUndoChanged
	}
	var account string
	if err = tx.QueryRow(ctx, "select account_id::text from apps where id=$1", r.AppID).Scan(&account); err != nil {
		return err
	}
	actual, err := readAppArtifacts(ctx, tx, account, r.AppID, r.TargetDeploymentID)
	if err != nil {
		return err
	}
	if !slices.Equal(actual, req.verified) {
		return ErrAppRollbackUndoChanged
	}
	if source.AutoUndoStatus == "pending" || req.lease != nil {
		var due *time.Time
		var now time.Time
		err = tx.QueryRow(ctx, `select rollback_health_after,clock_timestamp() from deployment_rollback_operations where id=$1`, sourceID).Scan(&due, &now)
		if err != nil {
			return err
		}
		if due == nil || req.checkAutomatic(source, r, *due, now) != nil {
			return ErrAppRollbackUndoChanged
		}
		if _, err = tx.Exec(ctx, `update deployment_rollback_operations set rollback_health_after=null where id=$1`, sourceID); err != nil {
			return err
		}
	}
	r.UndoOf = sourceID
	linkRollbackUndo(ctx, &source, r.ID)
	return saveCheckedRollback(ctx, tx, source)
}

func (m *MemStore) checkAppRollbackUndoLocked(ctx context.Context, r *api.RollbackOperation, admission bool) error {
	sourceID := r.UndoOf
	req, requested := ctx.Value(appRollbackUndoKey{}).(appRollbackUndo)
	if admission && requested {
		sourceID = req.operation
	}
	if sourceID == "" && !requested {
		return nil
	}
	source, ok := m.checkedRollbacks[sourceID]
	now := time.Now().UTC()
	if !ok || !matchesUndo(source, *r, admission) || !AppRollbackUndoCurrent(source, m.deployments[r.CurrentDeploymentID], now) {
		return ErrAppRollbackUndoChanged
	}
	if trafficUndoRequired(source, req, admission) {
		if checkRollbackMonitor(&source, m.routeMonitorConfigs[source.AppID], req.confirmation) != nil {
			return ErrRollbackMonitorChanged
		}
		if rollbackLatencyUndoTriggered(source) && (len(source.Stages) != 2 ||
			rollbackLatencyPredecessorBlocker(source, source.Stages[1].Comparison) != "") {
			return ErrAppRollbackUndoChanged
		}
	}
	held := m.appRollbackProtections[r.TargetDeploymentID]
	if held.UndoUntil == nil || !held.UndoUntil.After(now) || len(held.keys) == 0 ||
		!slices.Equal(held.keys, projectRollbackUndoArtifactKeys(m.deploymentLayerKeysLocked(m.deployments[r.TargetDeploymentID]))) {
		return ErrAppRollbackUndoChanged
	}
	if err := m.requireLayerArtifactsRetainedLocked(held.keys); err != nil {
		return err
	}
	if !admission {
		return nil
	}
	actual, err := m.appRollbackArtifactsLocked(m.apps[r.AppID].AccountID, r.AppID, r.TargetDeploymentID)
	if err != nil {
		return err
	}
	if req.audit != source.AuditID || len(req.verified) == 0 || !slices.Equal(actual, req.verified) {
		return ErrAppRollbackUndoChanged
	}
	if err := req.checkAutomatic(source, r, m.rollbackHealthDue[sourceID], time.Now()); err != nil {
		return err
	}
	r.UndoOf = sourceID
	return nil
}
