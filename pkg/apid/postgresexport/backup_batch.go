package postgresexport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var ErrBackupBatchExportCapacity = errors.New("the staged PostgreSQL export limit is in use")

type BackupBatchScope struct {
	ID, EnvironmentID, OwnerID, OrgID string
}

// BackupBatchAuthority identifies the credential that admitted a batch.
type BackupBatchAuthority struct {
	KeyID     string    `json:"key_id,omitempty"`
	SessionID string    `json:"session_id,omitempty"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
}

func (a BackupBatchAuthority) Valid() bool {
	return a.SessionID == "" && validID(a.KeyID) || a.KeyID == "" && validID(a.SessionID)
}

type savedBackupBatch struct {
	Authority *BackupBatchAuthority                   `json:"authority,omitempty"`
	Plan      api.ProjectEnvironmentBackupBatchPlan   `json:"plan"`
	Items     []api.ProjectEnvironmentBackupBatchItem `json:"items"`
}

func (s BackupBatchScope) params() sqlc.GetNativePostgresBackupRefreshBatchParams {
	return sqlc.GetNativePostgresBackupRefreshBatchParams{
		ID: scheduleUUID(s.ID), EnvironmentID: scheduleUUID(s.EnvironmentID), OwnerID: s.OwnerID, OrgID: s.OrgID,
	}
}

func (s *BackupSchedules) CreateBackupBatch(ctx context.Context, scope BackupBatchScope, plan api.ProjectEnvironmentBackupBatchPlan, scopeDigest string, authority *BackupBatchAuthority) error {
	if !validID(scope.ID) || scope.ID != plan.BatchID || scope.EnvironmentID != plan.EnvironmentID ||
		!api.ValidBackupRefreshDigest(plan.PlanDigest) || !api.ValidBackupRefreshDigest(scopeDigest) || plan.RefreshCount() == 0 || authority != nil && !authority.Valid() {
		return managedpostgres.ErrInvalid
	}
	saved := savedBackupBatch{Authority: authority, Plan: plan, Items: make([]api.ProjectEnvironmentBackupBatchItem, 0, plan.RefreshCount())}
	for _, row := range plan.Databases {
		if row.Action == "refresh" {
			saved.Items = append(saved.Items, api.ProjectEnvironmentBackupBatchItem{DatabaseID: row.DatabaseID, OperationID: uuid.NewString()})
		}
	}
	data, err := json.Marshal(saved)
	if err != nil {
		return err
	}
	q := sqlc.New()
	key := scope.params()
	var retryAt pgtype.Timestamptz
	if authority != nil {
		retryAt = pgtype.Timestamptz{Time: time.Now(), Valid: true}
	}
	count, err := q.InsertNativePostgresBackupRefreshBatch(ctx, s.store, sqlc.InsertNativePostgresBackupRefreshBatchParams{
		ID: key.ID, EnvironmentID: key.EnvironmentID, OwnerID: key.OwnerID, OrgID: key.OrgID,
		PlanDigest: plan.PlanDigest, ScopeDigest: scopeDigest, Plan: data, RetryAt: retryAt,
	})
	if err != nil || count == 1 {
		return err
	}
	row, err := q.GetNativePostgresBackupRefreshBatch(ctx, s.store, key)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && row.PlanDigest != plan.PlanDigest {
		return ErrBackupRefreshPlanChanged
	}
	return err
}

func (s *BackupSchedules) GetBackupBatch(ctx context.Context, scope BackupBatchScope) (api.ProjectEnvironmentBackupBatch, string, error) {
	q := sqlc.New()
	var result api.ProjectEnvironmentBackupBatch
	var digest string
	opts := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	err := pgx.BeginTxFunc(ctx, s.store, opts, func(tx pgx.Tx) error {
		row, err := q.GetNativePostgresBackupRefreshBatch(ctx, tx, scope.params())
		if errors.Is(err, pgx.ErrNoRows) {
			return managedpostgres.ErrNotFound
		}
		if err != nil {
			return err
		}
		saved, err := readSavedBackupBatch(row)
		if err != nil {
			return err
		}
		children, err := q.ListNativePostgresBackupBatchRefreshes(ctx, tx, row.ID)
		if err != nil {
			return err
		}
		result, digest = api.ProjectEnvironmentBackupBatch{
			Plan: saved.Plan, Items: saved.Items, State: "awaiting_resume", Code: row.ErrorCode, CreatedAt: row.CreatedAt.Time,
		}, row.ScopeDigest
		if row.RetryAt.Valid && !row.FinishedAt.Valid {
			result.State = "waiting"
			if result.Code == "" {
				result.Code = "queued"
			}
		}
		if row.FinishedAt.Valid {
			result.State = "finished"
			if result.Code != "" {
				result.State = "blocked"
			}
			result.FinishedAt = &row.FinishedAt.Time
		}
		for _, child := range children {
			for i := range result.Items {
				if result.Items[i].OperationID != child.ID.String() || result.Items[i].DatabaseID != child.DatabaseID.String() {
					continue
				}
				view := api.ProjectEnvironmentBackupRefreshStatus{OperationID: child.ID.String(), State: child.State, ErrorCode: child.ErrorCode}
				if child.DeliveredAt.Valid {
					view.ArchiveID = child.ArchiveID.String()
				}
				if !child.FinishedAt.Valid {
					result.State, result.Code = "running", ""
					if child.State == "delivering" {
						job, _, err := read(ctx, tx, child.OwnerID, child.OrgID, child.DatabaseID.String(), child.ArchiveID.String())
						if err != nil && !errors.Is(err, managedpostgres.ErrNotFound) {
							return err
						}
						if job.State != "ready" {
							view.State = "exporting"
						}
					}
					if child.State == "verifying" {
						run, err := q.GetNativePostgresBackupVerification(ctx, tx, sqlc.GetNativePostgresBackupVerificationParams{
							DatabaseID: child.DatabaseID, ID: child.VerificationID, OwnerID: child.OwnerID, OrgID: child.OrgID,
						})
						if err != nil {
							return err
						}
						if run.State == "cleaning_up" {
							view.State = run.State
						}
					}
				}
				result.Items[i].Refresh = &view
				break
			}
		}
		return nil
	})
	return result, digest, err
}

type BackupBatchClaim struct {
	Scope        BackupBatchScope
	Authority    BackupBatchAuthority
	Plan         api.ProjectEnvironmentBackupBatchPlan
	claimedUntil pgtype.Timestamptz
}

// ClaimBackupBatch gives one worker a bounded turn. Child admission additionally
// locks the parent, so a restarted worker always uses the same child IDs.
func (s *BackupSchedules) ClaimBackupBatch(ctx context.Context) (BackupBatchClaim, bool, error) {
	row, err := sqlc.New().ClaimDueNativePostgresBackupRefreshBatch(ctx, s.store)
	if errors.Is(err, pgx.ErrNoRows) {
		return BackupBatchClaim{}, false, nil
	}
	if err != nil {
		return BackupBatchClaim{}, false, err
	}
	saved, err := readSavedBackupBatch(row)
	if err != nil {
		return BackupBatchClaim{}, false, err
	}
	if saved.Authority == nil || !saved.Authority.Valid() {
		return BackupBatchClaim{}, false, errors.New("stored PostgreSQL backup batch authority is unavailable")
	}
	return BackupBatchClaim{
		Scope:     BackupBatchScope{ID: row.ID.String(), EnvironmentID: row.EnvironmentID.String(), OwnerID: row.OwnerID, OrgID: row.OrgID},
		Authority: *saved.Authority, Plan: saved.Plan, claimedUntil: row.RetryAt,
	}, true, nil
}

// ExpireBackupBatchAdmission settles a claimed batch whose next item ran out of time.
func (s *BackupSchedules) ExpireBackupBatchAdmission(ctx context.Context, claim BackupBatchClaim) (bool, error) {
	count, err := sqlc.New().ExpireNativePostgresBackupRefreshBatchAdmission(ctx, s.store, sqlc.ExpireNativePostgresBackupRefreshBatchAdmissionParams{
		ID: scheduleUUID(claim.Scope.ID), ClaimedUntil: claim.claimedUntil,
	})
	return count != 0, err
}

func (s *BackupSchedules) RescheduleBackupBatch(ctx context.Context, claim BackupBatchClaim, delay time.Duration, code string) error {
	return sqlc.New().RescheduleNativePostgresBackupRefreshBatch(ctx, s.store, sqlc.RescheduleNativePostgresBackupRefreshBatchParams{
		ID: scheduleUUID(claim.Scope.ID), ClaimedUntil: claim.claimedUntil, Code: code,
		NextAttemptAt: pgtype.Timestamptz{Time: time.Now().Add(delay), Valid: true},
	})
}

func readSavedBackupBatch(row sqlc.NativePostgresBackupRefreshBatch) (savedBackupBatch, error) {
	var saved savedBackupBatch
	err := json.Unmarshal(row.Plan, &saved)
	if err == nil && (saved.Plan.BatchID != row.ID.String() || saved.Plan.EnvironmentID != row.EnvironmentID.String() ||
		saved.Plan.PlanDigest != row.PlanDigest || len(saved.Items) == 0 || len(saved.Items) != saved.Plan.RefreshCount()) {
		err = errors.New("stored PostgreSQL backup batch identity is inconsistent")
	}
	return saved, err
}

// StartBackupBatchItem locks the batch while admitting its next child. Only
// an exact replay or the first unfinished child can acquire a delivery slot.
func (s *BackupSchedules) StartBackupBatchItem(ctx context.Context, scope BackupBatchScope, owner, database, operation, digest string) error {
	key := scope.params()
	return pgx.BeginTxFunc(ctx, s.store, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		q := sqlc.New()
		row, err := q.LockNativePostgresBackupRefreshBatch(ctx, tx, sqlc.LockNativePostgresBackupRefreshBatchParams(key))
		if errors.Is(err, pgx.ErrNoRows) || err == nil && row.FinishedAt.Valid {
			return ErrBackupRefreshPlanChanged
		}
		if err != nil {
			return err
		}
		saved, err := readSavedBackupBatch(row)
		if err != nil {
			return err
		}
		children, err := q.ListNativePostgresBackupBatchRefreshes(ctx, tx, row.ID)
		if err != nil {
			return err
		}
		childStates := make(map[pgtype.UUID]string, len(children))
		for _, child := range children {
			childStates[child.ID] = child.State
		}
		for i, item := range saved.Items {
			childState := childStates[scheduleUUID(item.OperationID)]
			if item.OperationID == operation && item.DatabaseID == database {
				if childState != "" || item.SatisfiedByVerificationID != "" {
					return nil
				}
				return admitBackupBatchItem(ctx, tx, row.ID, &saved, i, owner, scope.OrgID, digest)
			}
			if childState != "passed" && item.SatisfiedByVerificationID == "" {
				return ErrBackupRefreshBusy
			}
		}
		return fmt.Errorf("%w: backup refresh operation is outside the batch", managedpostgres.ErrInvalid)
	})
}

func admitBackupBatchItem(ctx context.Context, tx pgx.Tx, batchID pgtype.UUID, saved *savedBackupBatch, index int, owner, org, digest string) error {
	item := &saved.Items[index]
	targetIndex := slices.IndexFunc(saved.Plan.Databases, func(target api.ProjectEnvironmentBackupBatchDatabase) bool {
		return target.DatabaseID == item.DatabaseID && target.Plan != nil && target.Plan.PlanDigest == digest
	})
	if targetIndex < 0 {
		return ErrBackupRefreshPlanChanged
	}
	q := sqlc.New()
	maxAge := time.Duration(saved.Plan.Policy.MaxAgeSeconds) * time.Second
	if maxAge > 0 {
		legacyProduction := false
		if saved.Plan.Environment == "production" {
			// Use the release publisher's project-before-environment lock order.
			// Read the active graph in a new statement after acquiring the lock.
			projectID := scheduleUUID(saved.Plan.ProjectID)
			var locked int
			err := tx.QueryRow(ctx, "SELECT 1 FROM projects WHERE id=$1 FOR UPDATE", projectID).Scan(&locked)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrBackupRefreshPlanChanged
			}
			if err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT NOT EXISTS (
				SELECT 1 FROM project_release_sets WHERE project_id=$1 AND environment_slug='production' AND active
			)`, projectID).Scan(&legacyProduction); err != nil {
				return err
			}
		}
		var warnBeforeSeconds int64
		err := tx.QueryRow(ctx, `
			SELECT promotion_backup_warn_before_seconds
			FROM project_environments
			WHERE id=$1 AND promotion_backup_policy_revision=$2 AND promotion_backup_max_age_seconds=$3
			FOR SHARE
		`, saved.Plan.EnvironmentID, saved.Plan.Policy.Revision, saved.Plan.Policy.MaxAgeSeconds).Scan(&warnBeforeSeconds)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrBackupRefreshPlanChanged
		}
		if err != nil {
			return err
		}
		target := saved.Plan.Databases[targetIndex]
		if err := lockBackupBatchBindings(ctx, tx, saved.Plan.ProjectID, saved.Plan.Environment, owner, target, legacyProduction); err != nil {
			return err
		}
		schedule, err := q.LockNativePostgresBackupRefreshSchedule(ctx, tx, sqlc.LockNativePostgresBackupRefreshScheduleParams{
			DatabaseID: scheduleUUID(item.DatabaseID), OwnerID: owner, OrgID: org,
		})
		if errors.Is(err, pgx.ErrNoRows) || err == nil && backupRefreshPlan(schedule).PlanDigest != digest {
			return ErrBackupRefreshPlanChanged
		}
		if err != nil {
			return err
		}
		if schedule.RunID.Valid {
			return ErrBackupRefreshBusy
		}
		check, err := managedpostgres.CheckRecordedBackup(ctx, tx, schedule.DatabaseID, time.Now().UTC(), maxAge)
		if err != nil {
			return err
		}
		if check.Status == "pending" || check.Status == "cleanup_pending" {
			return ErrBackupRefreshBusy
		}
		if batchBackupSatisfiesPlan(check, target.FreshUntil, saved.Plan.IncludeAtRisk, maxAge, time.Duration(warnBeforeSeconds)*time.Second, schedule) {
			item.SatisfiedByVerificationID = check.LastPassed.RunID
			data, err := json.Marshal(saved)
			if err != nil {
				return err
			}
			// Only the item's outcome changes. Keep the reviewed plan and
			// operation IDs for idempotent replays under the batch lock.
			_, err = tx.Exec(ctx, `UPDATE native_postgres_backup_refresh_batches SET plan=$2 WHERE id=$1`, batchID, data)
			return err
		}
	}
	count, err := q.CountNativePostgresRetainedExports(ctx, tx, sqlc.CountNativePostgresRetainedExportsParams{OwnerID: owner, OrgID: org})
	if err != nil {
		return err
	}
	if count >= maxRetainedPostgresExports {
		return ErrBackupBatchExportCapacity
	}
	return startRefreshTx(ctx, tx, owner, org, item.DatabaseID, item.OperationID, digest, batchID, "")
}

// Keep the reviewed binding and workload rows stable through refresh admission.
func lockBackupBatchBindings(ctx context.Context, tx pgx.Tx, projectID, environment, owner string, target api.ProjectEnvironmentBackupBatchDatabase, legacyProduction bool) error {
	bindings := make(map[string]api.ProjectPromotionRecoveryBinding, len(target.Bindings))
	ids := make([]pgtype.UUID, 0, len(target.Bindings))
	for _, binding := range target.Bindings {
		bindings[binding.BindingID] = binding
		ids = append(ids, scheduleUUID(binding.BindingID))
	}
	if len(bindings) == 0 || len(bindings) != len(ids) {
		return ErrBackupRefreshPlanChanged
	}
	rows, err := tx.Query(ctx, `
		SELECT b.id::text, b.app_id::text, a.slug, b.environment_key, b.scope
		FROM apps a JOIN managed_postgres_bindings b ON b.app_id=a.id AND b.account_id=a.account_id
		WHERE b.id=ANY($1::uuid[]) AND b.database_id=$2 AND b.database_account_id=$3
		  AND a.project_id=$4 AND a.status<>'deleted' AND a.preview_of_slug IS NULL
		  AND b.state NOT IN ('deleting', 'deleted') AND b.deleted_at IS NULL
		ORDER BY a.id, b.id
		FOR SHARE OF a, b
	`, ids, scheduleUUID(target.DatabaseID), scheduleUUID(owner), scheduleUUID(projectID))
	if err != nil {
		return err
	}
	defer rows.Close()
	legacyScopes := make(map[string]string)
	for rows.Next() {
		var id, appID, slug, key, scope string
		if err := rows.Scan(&id, &appID, &slug, &key, &scope); err != nil {
			return err
		}
		if reviewed := bindings[id]; reviewed.AppID != appID || reviewed.WorkloadSlug != slug || reviewed.EnvironmentKey != key {
			return ErrBackupRefreshPlanChanged
		}
		if legacyProduction {
			if prior, ok := legacyScopes[appID]; ok && prior != scope {
				return ErrBackupRefreshPlanChanged
			}
			legacyScopes[appID] = scope
		} else if scope != environment {
			return ErrBackupRefreshPlanChanged
		}
		delete(bindings, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(bindings) != 0 {
		return ErrBackupRefreshPlanChanged
	}
	// Use the same legacy production selection as the backup inventory.
	for appID, scope := range legacyScopes {
		current, err := sqlc.New().ReadProjectEnvironmentCloneProductionValueScope(ctx, tx, sqlc.ReadProjectEnvironmentCloneProductionValueScopeParams{
			AppID: scheduleUUID(appID), ProjectID: scheduleUUID(projectID),
		})
		if err != nil {
			return err
		}
		if current != scope {
			return ErrBackupRefreshPlanChanged
		}
	}
	return nil
}

func batchBackupSatisfiesPlan(check api.ManagedPostgresBackupCheck, reviewedExpiry *time.Time, includeAtRisk bool, maxAge, warnBefore time.Duration, schedule sqlc.NativePostgresBackupSchedule) bool {
	if !check.Passed {
		return false
	}
	if reviewedExpiry != nil && !check.CapturedAt.Add(maxAge).After(*reviewedExpiry) {
		return false
	}
	if !includeAtRisk && reviewedExpiry == nil {
		return true
	}
	row := api.ProjectEnvironmentBackupDatabase{BackupCheck: check}
	timing := row.BackupScheduleTiming(maxAge, warnBefore, &schedule.NextRunAt.Time, schedule.VerificationPolicySubject != "", "")
	return timing == nil || timing.Code != api.BackupScheduleStartsAtExpiry && timing.Code != api.BackupScheduleStartsAfterExpiry
}

func (s *BackupSchedules) FinishBackupBatch(ctx context.Context, scope BackupBatchScope, code string) error {
	key := scope.params()
	return pgx.BeginFunc(ctx, s.store, func(tx pgx.Tx) error {
		q := sqlc.New()
		row, err := q.LockNativePostgresBackupRefreshBatch(ctx, tx, sqlc.LockNativePostgresBackupRefreshBatchParams(key))
		if err != nil || row.FinishedAt.Valid {
			return err
		}
		children, err := q.ListNativePostgresBackupBatchRefreshes(ctx, tx, row.ID)
		if err != nil {
			return err
		}
		for _, child := range children {
			if !child.FinishedAt.Valid {
				return nil
			}
			if child.State == "failed" {
				code = "child_refresh_failed"
			}
		}
		if code == "" {
			saved, err := readSavedBackupBatch(row)
			if err != nil {
				return err
			}
			done := len(children)
			for _, item := range saved.Items {
				if item.SatisfiedByVerificationID != "" {
					done++
				}
			}
			if done != len(saved.Items) {
				return nil
			}
		}
		return q.FinishNativePostgresBackupRefreshBatch(ctx, tx, sqlc.FinishNativePostgresBackupRefreshBatchParams{ID: row.ID, ErrorCode: code})
	})
}
