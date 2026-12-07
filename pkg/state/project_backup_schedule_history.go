package state

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ProjectBackupScheduleHistoryQuery struct {
	OwnerID, OrganizationID, ProjectID string
	Database                           string
	AfterDigest                        []byte
	Limit                              int
}

type ProjectBackupScheduleHistoryReader interface {
	ListProjectBackupScheduleHistory(context.Context, ProjectBackupScheduleHistoryQuery) ([]api.ProjectBackupScheduleHistoryItem, error)
}

func (s *PgStore) ListProjectBackupScheduleHistory(ctx context.Context, query ProjectBackupScheduleHistoryQuery) ([]api.ProjectBackupScheduleHistoryItem, error) {
	var databaseID pgtype.UUID
	if id, err := uuid.Parse(query.Database); err == nil && id != uuid.Nil && id.String() == query.Database {
		databaseID = pgtype.UUID{Bytes: id, Valid: true}
	}
	rows, err := sqlc.New().ListProjectBackupScheduleHistory(ctx, s.pool, sqlc.ListProjectBackupScheduleHistoryParams{
		OwnerID: query.OwnerID, OrganizationID: query.OrganizationID, ProjectID: mustPgUUID(query.ProjectID),
		DatabaseID: databaseID, DatabaseName: query.Database, AfterDigest: query.AfterDigest, PageSize: int32(query.Limit),
	})
	if err != nil {
		return nil, err
	}
	items := make([]api.ProjectBackupScheduleHistoryItem, 0, len(rows))
	for _, row := range rows {
		item, _, err := projectBackupScheduleHistoryItem(row)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

func projectBackupScheduleHistoryItem(row sqlc.ListProjectBackupScheduleHistoryRow) (api.ProjectBackupScheduleHistoryItem, api.ProjectBackupScheduleFirstRun, error) {
	var plan api.ProjectBackupScheduleChangePlan
	var receipt api.ProjectBackupScheduleChangeReceipt
	if err := json.Unmarshal(row.Plan, &plan); err != nil {
		return api.ProjectBackupScheduleHistoryItem{}, api.ProjectBackupScheduleFirstRun{}, err
	}
	if err := json.Unmarshal(row.Receipt, &receipt); err != nil {
		return api.ProjectBackupScheduleHistoryItem{}, api.ProjectBackupScheduleFirstRun{}, err
	}
	run := api.ProjectBackupScheduleFirstRun{
		Status: row.FirstRunState, ErrorCode: row.FirstRunErrorCode, ScheduleRevision: backupScheduleHistoryRevision(row.ScheduleRevision),
		ScheduledAt: backupScheduleHistoryTime(row.ScheduledAt), CompletedAt: backupScheduleHistoryTime(row.CompletedAt),
	}
	item := api.ProjectBackupScheduleHistoryItem{
		PlanID: receipt.PlanID, DatabaseID: receipt.DatabaseID, Database: row.DatabaseName,
		PreviousDailyAtUTC: plan.CurrentDailyAtUTC, DailyAtUTC: receipt.DailyAtUTC, AppliedAt: receipt.AppliedAt,
		RevisionStatus: api.BackupScheduleRevisionUnknown, ReviewedEnvironmentIDs: row.EnvironmentIds,
	}
	if matchesReviewedBackupSlot(run, receipt.NextRunAt) {
		item.ScheduleRevision = run.ScheduleRevision
		switch backupScheduleHistoryRevision(row.CurrentScheduleRevision) {
		case run.ScheduleRevision:
			item.RevisionStatus = api.BackupScheduleRevisionActive
		case "":
			item.RevisionStatus = api.BackupScheduleRevisionDisabled
		default:
			item.RevisionStatus = api.BackupScheduleRevisionReplaced
		}
	}
	populateProjectBackupScheduleFirstRun(&run, plan, &receipt.NextRunAt)
	item.FirstRunStatus, item.HeadroomGate, item.ErrorCode, item.Scope = run.Status, run.GateOutcome(), run.ErrorCode, run.Scope
	item.Environments = make([]api.ProjectBackupScheduleHistoryEnvironment, 0, len(run.Environments))
	for _, environment := range run.Environments {
		item.Environments = append(item.Environments, api.ProjectBackupScheduleHistoryEnvironment{
			Environment: environment.Environment, EnvironmentID: environment.EnvironmentID, Workloads: environment.Workloads,
		})
	}
	return item, run, nil
}

func backupScheduleHistoryTime(value pgtype.Timestamptz) *time.Time {
	if !value.Valid {
		return nil
	}
	return &value.Time
}

func backupScheduleHistoryRevision(id pgtype.UUID) string {
	if !id.Valid || id.Bytes == uuid.Nil {
		return ""
	}
	return uuid.UUID(id.Bytes).String()
}
