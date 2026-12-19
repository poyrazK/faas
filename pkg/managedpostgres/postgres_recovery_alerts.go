package managedpostgres

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var _ recoveryAlertStore = (*PostgresStore)(nil)

func recoveryAlertPolicyFromSQL(row sqlc.ManagedPostgresRecoveryAlertPolicy) recoveryAlertPolicy {
	policy := recoveryAlertPolicy{
		ManagedPostgresRecoveryAlertPolicy: api.ManagedPostgresRecoveryAlertPolicy{
			MaxAgeSeconds: int(row.MaxAgeSeconds), BlockedAfterSeconds: int(row.BlockedAfterSeconds),
		},
		enabledAt: row.EnabledAt.Time.UTC(), blockedSince: row.BlockedSince.Time.UTC(),
		blockedDue: row.BlockedDueAt.Time.UTC(), blockedScheduleID: databaseUUID(row.BlockedScheduleID),
	}
	if row.ScheduledEvaluateAt.Valid {
		enabled := true
		policy.RequireScheduledChecks = &enabled
	}
	if row.BackupGraceSeconds > 0 {
		seconds := int(row.BackupGraceSeconds)
		policy.BackupGraceSeconds = &seconds
	}
	return policy
}

func recoveryAlertFromSQL(row sqlc.ManagedPostgresRecoveryAlert) api.ManagedPostgresRecoveryAlert {
	out := api.ManagedPostgresRecoveryAlert{
		AlertID: databaseUUID(row.ID), Condition: row.Condition, Code: row.Code, NextAction: row.NextAction,
		RunID: databaseUUID(row.RunID), ArchiveID: databaseUUID(row.ArchiveID), OpenedAt: row.OpenedAt.Time.UTC(), Resolution: row.Resolution, EmailStatus: row.EmailStatus,
		ScheduledChecks: row.ScheduledChecks, ScheduleRevision: databaseUUID(row.ScheduleRevision), FailedCheckNames: row.FailedCheckNames,
	}
	if row.LastSuccessAt.Valid {
		at := row.LastSuccessAt.Time.UTC()
		out.LastSuccessAt = &at
	}
	if row.ResolvedAt.Valid {
		at := row.ResolvedAt.Time.UTC()
		out.ResolvedAt = &at
	}
	return out
}

func (s *PostgresStore) readRecoveryAlerts(ctx context.Context, source Database) (api.ManagedPostgresRecoveryAlerts, error) {
	out := api.ManagedPostgresRecoveryAlerts{DatabaseID: source.ID, Alerts: []api.ManagedPostgresRecoveryAlert{}}
	views, err := readRecoveryAlertViews(ctx, s.catalog, []pgtype.UUID{databaseNullableUUID(source.ID)}, &source)
	if view, ok := views[source.ID]; ok {
		out = view.ManagedPostgresRecoveryAlerts
	}
	return out, mapPostgresError(err)
}

type recoveryAlertView struct {
	api.ManagedPostgresRecoveryAlerts
	enabledAt time.Time
}

// scope pins an individual API read to the source authorized before the query.
// The report reads the already-authorized inventory in the same snapshot.
func readRecoveryAlertViews(ctx context.Context, db sqlc.DBTX, ids []pgtype.UUID, scope *Database) (map[string]recoveryAlertView, error) {
	q := sqlc.New()
	policies, err := q.ListManagedPostgresRecoveryAlertPolicies(ctx, db, ids)
	if err != nil {
		return nil, err
	}
	includePortable, _ := ctx.Value(portableBackupEvidenceKey{}).(bool)
	alerts, err := q.ListManagedPostgresRecoveryAlerts(ctx, db, sqlc.ListManagedPostgresRecoveryAlertsParams{
		SourceDatabaseIds: ids, IncludePortable: includePortable,
	})
	if err != nil {
		return nil, err
	}
	views := make(map[string]recoveryAlertView, len(policies))
	for _, row := range policies {
		p := row.ManagedPostgresRecoveryAlertPolicy
		if scope != nil && (databaseUUID(p.AccountID) != scope.AccountID || databaseUUID(p.OrgID) != scope.OrgID) {
			continue
		}
		id := databaseUUID(p.SourceDatabaseID)
		policy := recoveryAlertPolicyFromSQL(p)
		if !includePortable {
			policy.BackupGraceSeconds = nil
		}
		views[id] = recoveryAlertView{
			ManagedPostgresRecoveryAlerts: api.ManagedPostgresRecoveryAlerts{
				DatabaseID: id, Policy: &policy.ManagedPostgresRecoveryAlertPolicy, Alerts: []api.ManagedPostgresRecoveryAlert{},
			},
			enabledAt: policy.enabledAt,
		}
	}
	for _, row := range alerts {
		a := row.ManagedPostgresRecoveryAlert
		if scope != nil && (databaseUUID(a.AccountID) != scope.AccountID || databaseUUID(a.OrgID) != scope.OrgID) {
			continue
		}
		id := databaseUUID(a.SourceDatabaseID)
		view := views[id]
		view.DatabaseID = id
		view.Alerts = append(view.Alerts, recoveryAlertFromSQL(a))
		views[id] = view
	}
	return views, nil
}

func (s *PostgresStore) setRecoveryAlertPolicy(ctx context.Context, source Database, policy api.ManagedPostgresRecoveryAlertPolicy, now time.Time) error {
	params := sqlc.SetManagedPostgresRecoveryAlertPolicyParams{
		SourceDatabaseID: databaseNullableUUID(source.ID), AccountID: databaseNullableUUID(source.AccountID), OrgID: databaseNullableUUID(source.OrgID),
		MaxAgeSeconds: int32(policy.MaxAgeSeconds), BlockedAfterSeconds: int32(policy.BlockedAfterSeconds), ConfiguredAt: databaseNullableTime(now),
	}
	if policy.BackupGraceSeconds != nil {
		params.BackupGraceSeconds = pgtype.Int4{Int32: int32(*policy.BackupGraceSeconds), Valid: true}
	}
	if flag := policy.RequireScheduledChecks; flag != nil {
		params.RequireScheduledChecks = pgtype.Bool{Bool: *flag, Valid: true}
	}
	q := sqlc.New()
	err := pgx.BeginFunc(ctx, s.catalog, func(tx pgx.Tx) error {
		if err := q.SetManagedPostgresRecoveryAlertPolicy(ctx, tx, params); err != nil {
			return err
		}
		if flag := policy.RequireScheduledChecks; flag != nil {
			if err := resolveObsoleteScheduledAlerts(ctx, tx, source, *flag, false, "", now); err != nil {
				return err
			}
		}
		if policy.BackupGraceSeconds != nil && *policy.BackupGraceSeconds == 0 {
			for _, condition := range []string{backupAlertFailed, backupAlertOverdue, backupAlertCleanup} {
				if err := resolveRecoveryAlerts(ctx, tx, source, condition, "monitoring_disabled", now); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return mapPostgresError(err)
}

func (s *PostgresStore) disableRecoveryAlertPolicy(ctx context.Context, source Database, now time.Time) error {
	err := pgx.BeginFunc(ctx, s.catalog, func(tx pgx.Tx) error {
		q := sqlc.New()
		if err := q.DeleteManagedPostgresRecoveryAlertPolicy(ctx, tx, sqlc.DeleteManagedPostgresRecoveryAlertPolicyParams{
			SourceDatabaseID: databaseNullableUUID(source.ID), AccountID: databaseNullableUUID(source.AccountID), OrgID: databaseNullableUUID(source.OrgID),
		}); err != nil {
			return err
		}
		return resolveRecoveryAlerts(ctx, tx, source, "", "monitoring_disabled", now)
	})
	return mapPostgresError(err)
}

func resolveRecoveryAlerts(ctx context.Context, tx pgx.Tx, source Database, condition, resolution string, now time.Time) error {
	return sqlc.New().ResolveManagedPostgresRecoveryAlerts(ctx, tx, sqlc.ResolveManagedPostgresRecoveryAlertsParams{
		SourceDatabaseID: databaseNullableUUID(source.ID), AccountID: databaseNullableUUID(source.AccountID), OrgID: databaseNullableUUID(source.OrgID),
		Condition: pgtype.Text{String: condition, Valid: condition != ""}, ResolvedAt: databaseNullableTime(now), Resolution: resolution,
	})
}

func (s *PostgresStore) evaluateRecoveryAlert(ctx context.Context, now time.Time) error {
	// A policy lock orders the evaluation with configuration and other workers.
	// The snapshot keeps the alert and the evidence on the same data identity.
	err := pgx.BeginTxFunc(ctx, s.catalog, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := sqlc.New()
		p, err := q.ClaimManagedPostgresRecoveryAlertPolicy(ctx, tx, databaseNullableTime(now))
		if err != nil {
			return err
		}
		return evaluateLockedRecoveryAlert(ctx, tx, p, now)
	})
	return mapPostgresError(err)
}

func evaluateLockedRecoveryAlert(ctx context.Context, tx pgx.Tx, p sqlc.ManagedPostgresRecoveryAlertPolicy, now time.Time) error {
	q := sqlc.New()
	row, err := q.ReadManagedPostgresOwnership(ctx, tx, p.SourceDatabaseID)
	if err != nil {
		return err
	}
	source := databaseFromSQL(row)
	if err := q.ResolveSupersededManagedPostgresRecoveryAlerts(ctx, tx, sqlc.ResolveSupersededManagedPostgresRecoveryAlertsParams{
		SourceDatabaseID: p.SourceDatabaseID, AccountID: row.AccountID, OrgID: row.OrgID, ResolvedAt: databaseNullableTime(now),
		SourceBackendID: source.BackendID, SourceBackendFingerprint: source.BackendFingerprint, SourceResourceID: databaseDataResource(source),
	}); err != nil {
		return err
	}
	if p.OrgID != row.OrgID || p.AccountID != row.AccountID {
		return q.DeleteManagedPostgresRecoveryAlertPolicy(ctx, tx, sqlc.DeleteManagedPostgresRecoveryAlertPolicyParams{
			SourceDatabaseID: p.SourceDatabaseID, AccountID: p.AccountID, OrgID: p.OrgID,
		})
	}

	policy := recoveryAlertPolicyFromSQL(p)
	if source.State == StateDeleting || source.State == StateDeleted || !source.Preview.IsZero() {
		if err := resolveRecoveryAlerts(ctx, tx, source, "", "condition_cleared", now); err != nil {
			return err
		}
		policy.blockedSince, policy.blockedDue, policy.blockedScheduleID = time.Time{}, time.Time{}, ""
	} else if err := recordRecoveryAlertChanges(ctx, tx, source, &policy, now); err != nil {
		return err
	}
	return q.SaveManagedPostgresRecoveryAlertEvaluation(ctx, tx, sqlc.SaveManagedPostgresRecoveryAlertEvaluationParams{
		SourceDatabaseID: p.SourceDatabaseID, EvaluateAt: databaseNullableTime(now.Add(time.Minute)),
		BlockedSince: databaseNullableTime(policy.blockedSince), BlockedDueAt: databaseNullableTime(policy.blockedDue),
		BlockedScheduleID: databaseNullableUUID(policy.blockedScheduleID),
	})
}

func recordRecoveryAlertChanges(ctx context.Context, tx pgx.Tx, source Database, policy *recoveryAlertPolicy, now time.Time) error {
	ids := []pgtype.UUID{databaseNullableUUID(source.ID)}
	q := sqlc.New()
	schedules, err := q.ListManagedPostgresRecoveryDrillSchedules(ctx, tx, ids)
	if err != nil {
		return err
	}
	var schedule *restoreDrillSchedule
	if len(schedules) != 0 {
		record := restoreDrillScheduleFromSQL(schedules[0].ManagedPostgresRestoreDrillSchedule)
		schedule = &record
	}
	evidence, revision, err := recoveryAlertDrillEvidence(ctx, tx, source, *policy, schedule)
	checksUnreadable := errors.Is(err, ErrConflict) && schedule != nil
	if checksUnreadable {
		// Unreadable checks or mismatched verdicts are this database's
		// problem: alert on missing checked evidence and save the evaluation,
		// so the claim order does not retry this policy ahead of all others.
		// The alert keeps the live revision so delivery still sends it.
		evidence, revision, err = restoreDrillSummaryEvidence{}, schedule.id, nil
	}
	if err != nil {
		return err
	}
	if policy.requiresScheduledChecks() {
		if err := resolveObsoleteScheduledAlerts(ctx, tx, source, true, true, revision, now); err != nil {
			return err
		}
		// A revision has its own grace window even if monitoring was enabled earlier.
		if revision != "" && schedule.revisionStartedAt.After(policy.enabledAt) {
			policy.enabledAt = schedule.revisionStartedAt
		}
	}
	var lastSuccess time.Time
	if evidence.success != nil {
		if _, ok := restoreDrillCheckAge(*evidence.success, now); ok {
			lastSuccess = *evidence.success.CheckedAt
		}
	}
	changes := recoveryAlertConditions(policy, evidence, schedule, now)
	if policy.BackupGraceSeconds != nil {
		backups, err := readRecoveryBackupRecords(ctx, tx, ids)
		if err != nil {
			return err
		}
		grace := time.Duration(*policy.BackupGraceSeconds) * time.Second
		changes = append(changes, backupRecoveryAlertConditions(source.ID, backups[source.ID], grace, now)...)
	}
	for _, change := range changes {
		var err error
		switch {
		case change.code != "":
			scheduled := change.archiveID == "" && policy.requiresScheduledChecks()
			var alertRevision string
			if scheduled {
				alertRevision = revision
				if change.condition == "stale" {
					if checksUnreadable {
						change.code, change.nextAction = "restore_drill_schedule_checks_required", "inspect_restore_drill_schedule"
					} else if alertRevision != "" {
						change.nextAction = "run_restore_drill_schedule"
					} else {
						change.code, change.nextAction = "restore_drill_schedule_checks_required", "inspect_restore_drill_schedule"
					}
				}
			}
			alertLastSuccess := lastSuccess
			if change.archiveID != "" {
				if err := q.ResolveReplacedManagedPostgresBackupAlerts(ctx, tx, sqlc.ResolveReplacedManagedPostgresBackupAlertsParams{
					SourceDatabaseID: ids[0], AccountID: databaseNullableUUID(source.AccountID), OrgID: databaseNullableUUID(source.OrgID),
					Condition: change.condition, ArchiveID: databaseNullableUUID(change.archiveID), RunID: databaseNullableUUID(change.runID), ResolvedAt: databaseNullableTime(now),
				}); err != nil {
					return err
				}
				alertLastSuccess = change.lastBackupPass
			}
			err = q.OpenManagedPostgresRecoveryAlert(ctx, tx, sqlc.OpenManagedPostgresRecoveryAlertParams{
				ID: databaseNullableUUID(uuid.NewString()), SourceDatabaseID: ids[0],
				AccountID: databaseNullableUUID(source.AccountID), OrgID: databaseNullableUUID(source.OrgID),
				SourceBackendID: source.BackendID, SourceBackendFingerprint: source.BackendFingerprint, SourceResourceID: databaseDataResource(source),
				Condition: change.condition, Code: change.code, NextAction: change.nextAction, RunID: databaseNullableUUID(change.runID),
				LastSuccessAt: databaseNullableTime(alertLastSuccess), ArchiveID: databaseNullableUUID(change.archiveID), OpenedAt: databaseNullableTime(now),
				ScheduledChecks: scheduled, ScheduleRevision: databaseNullableUUID(alertRevision), FailedCheckNames: change.failedCheckNames,
			})
		case change.resolution != "":
			err = resolveRecoveryAlerts(ctx, tx, source, change.condition, change.resolution, now)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func recoveryAlertDrillEvidence(ctx context.Context, tx pgx.Tx, source Database, policy recoveryAlertPolicy, schedule *restoreDrillSchedule) (restoreDrillSummaryEvidence, string, error) {
	if !policy.requiresScheduledChecks() {
		byID, err := readRestoreDrillSummaries(ctx, tx, sqlc.ReadManagedPostgresRestoreDrillSummariesParams{SourceDatabaseIds: []pgtype.UUID{databaseNullableUUID(source.ID)}})
		return byID[source.ID], "", err
	}
	return readCheckedScheduleEvidence(ctx, tx, source, schedule)
}

func resolveObsoleteScheduledAlerts(ctx context.Context, tx pgx.Tx, source Database, scheduled, pinRevision bool, revision string, now time.Time) error {
	return sqlc.New().ResolveObsoleteManagedPostgresScheduledAlerts(ctx, tx, sqlc.ResolveObsoleteManagedPostgresScheduledAlertsParams{
		SourceDatabaseID: databaseNullableUUID(source.ID), AccountID: databaseNullableUUID(source.AccountID), OrgID: databaseNullableUUID(source.OrgID),
		ScheduledChecks: scheduled, PinRevision: pinRevision, ScheduleRevision: databaseNullableUUID(revision), ResolvedAt: databaseNullableTime(now),
	})
}

func (s *PostgresStore) claimRecoveryAlertDelivery(ctx context.Context, now time.Time) (recoveryAlertDelivery, error) {
	row, err := sqlc.New().ClaimManagedPostgresRecoveryAlertDelivery(ctx, s.catalog, sqlc.ClaimManagedPostgresRecoveryAlertDeliveryParams{
		LeaseToken: databaseNullableUUID(uuid.NewString()), AsOf: databaseNullableTime(now),
	})
	return recoveryAlertDelivery{ManagedPostgresRecoveryAlert: recoveryAlertFromSQL(row), lease: databaseUUID(row.LeaseToken), attempts: row.Attempts}, mapPostgresError(err)
}

func (s *PostgresStore) readRecoveryAlertOwner(ctx context.Context, delivery recoveryAlertDelivery) (RecoveryAlertNotice, error) {
	owner, err := sqlc.New().ReadManagedPostgresRecoveryAlertOwner(ctx, s.catalog, sqlc.ReadManagedPostgresRecoveryAlertOwnerParams{
		ID: databaseNullableUUID(delivery.AlertID), LeaseToken: databaseNullableUUID(delivery.lease),
	})
	return RecoveryAlertNotice{
		ManagedPostgresRecoveryAlert: delivery.ManagedPostgresRecoveryAlert,
		DatabaseID:                   databaseUUID(owner.DatabaseID), DatabaseName: owner.DatabaseName, Organization: owner.Organization, Email: owner.Email,
	}, mapPostgresError(err)
}

func (s *PostgresStore) settleRecoveryAlertDelivery(ctx context.Context, delivery recoveryAlertDelivery, status string, now time.Time) error {
	err := sqlc.New().SettleManagedPostgresRecoveryAlertDelivery(ctx, s.catalog, sqlc.SettleManagedPostgresRecoveryAlertDeliveryParams{
		ID: databaseNullableUUID(delivery.AlertID), LeaseToken: databaseNullableUUID(delivery.lease), EmailStatus: status, AsOf: databaseNullableTime(now),
	})
	return mapPostgresError(err)
}

func (s *PostgresStore) pruneRecoveryAlerts(ctx context.Context, now time.Time) error {
	return mapPostgresError(sqlc.New().PruneManagedPostgresRecoveryAlerts(ctx, s.catalog, databaseNullableTime(now)))
}
