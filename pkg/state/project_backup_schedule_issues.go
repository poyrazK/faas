package state

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ProjectBackupScheduleIssueQuery struct {
	OwnerID, OrganizationID, ProjectID string
	ObservedAt                         time.Time
	AfterDigest                        []byte
	Limit                              int
	Diagnose                           bool
}

type ProjectBackupScheduleIssueCandidate struct {
	Item     api.ProjectBackupScheduleHistoryItem
	Run      *api.ProjectBackupScheduleFirstRun
	Recovery *api.BackupScheduleRecoveryReceipt
}

type ProjectBackupScheduleIssueReader interface {
	ListProjectBackupScheduleIssueCandidates(context.Context, ProjectBackupScheduleIssueQuery) ([]ProjectBackupScheduleIssueCandidate, error)
}

func (s *PgStore) ListProjectBackupScheduleIssueCandidates(ctx context.Context, query ProjectBackupScheduleIssueQuery) ([]ProjectBackupScheduleIssueCandidate, error) {
	if !query.Diagnose {
		return listProjectBackupScheduleIssueCandidates(ctx, s.pool, query)
	}
	var candidates []ProjectBackupScheduleIssueCandidate
	// Page membership, first-run verdicts, and diagnostic evidence share a read snapshot.
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		candidates, err = listProjectBackupScheduleIssueCandidates(ctx, tx, query)
		if err != nil {
			return err
		}
		return diagnoseProjectBackupScheduleIssueCandidates(ctx, tx, query, candidates[:min(query.Limit, len(candidates))])
	})
	return candidates, err
}

func listProjectBackupScheduleIssueCandidates(ctx context.Context, db sqlc.DBTX, query ProjectBackupScheduleIssueQuery) ([]ProjectBackupScheduleIssueCandidate, error) {
	rows, err := sqlc.New().ListProjectBackupScheduleIssueCandidates(ctx, db, sqlc.ListProjectBackupScheduleIssueCandidatesParams{
		OwnerID: query.OwnerID, OrganizationID: query.OrganizationID, ProjectID: mustPgUUID(query.ProjectID),
		AfterDigest: query.AfterDigest, PageSize: int32(query.Limit + 1),
	})
	if err != nil {
		return nil, err
	}
	candidates := make([]ProjectBackupScheduleIssueCandidate, 0, len(rows))
	for _, row := range rows {
		item, run, err := projectBackupScheduleHistoryItem(sqlc.ListProjectBackupScheduleHistoryRow(row))
		if err != nil {
			return nil, err
		}
		// The join establishes the current revision even when the exact run evidence is unavailable.
		item.RevisionStatus = api.BackupScheduleRevisionActive
		item.ScheduleRevision = backupScheduleHistoryRevision(row.CurrentScheduleRevision)
		item.ObserveFirstRunDeadline(run, query.ObservedAt)
		candidates = append(candidates, ProjectBackupScheduleIssueCandidate{Item: item})
	}
	return candidates, nil
}

func diagnoseProjectBackupScheduleIssueCandidates(ctx context.Context, db sqlc.DBTX, query ProjectBackupScheduleIssueQuery, candidates []ProjectBackupScheduleIssueCandidate) error {
	ids := make([]pgtype.UUID, 0, len(candidates))
	byPlan := make(map[string]*ProjectBackupScheduleIssueCandidate, len(candidates))
	recoveryPlans := make(map[string]*ProjectBackupScheduleIssueCandidate)
	for i := range candidates {
		item := candidates[i].Item
		if item.IsCurrentIssue() {
			id, err := parsePgUUID(item.PlanID)
			if err != nil {
				return err
			}
			ids = append(ids, id)
			byPlan[item.PlanID] = &candidates[i]
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := db.Query(ctx, projectBackupScheduleFirstRunSelect+`
		WHERE c.owner_id=$1 AND c.org_id=$2 AND c.project_id=$3 AND c.id=ANY($4::uuid[])
	`, query.OwnerID, query.OrganizationID, query.ProjectID, ids, query.ObservedAt)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		run, err := scanProjectBackupScheduleFirstRun(rows)
		if err != nil {
			return err
		}
		candidate, ok := byPlan[run.PlanID]
		if !ok || run.DatabaseID != candidate.Item.DatabaseID || run.ScheduleRevision != candidate.Item.ScheduleRevision ||
			run.Status != candidate.Item.FirstRunStatus || run.GateOutcome() != candidate.Item.HeadroomGate {
			return ErrConflict
		}
		candidate.Run = &run
		if run.RetryableDeliveryFailure() {
			candidate.Recovery = &api.BackupScheduleRecoveryReceipt{Status: api.BackupScheduleRecoveryNotStarted}
			recoveryPlans[run.PlanID] = candidate
		}
		delete(byPlan, run.PlanID)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(byPlan) != 0 {
		return ErrNotFound
	}
	if len(recoveryPlans) == 0 {
		return nil
	}
	recoveryIDs := make([]pgtype.UUID, 0, len(recoveryPlans))
	for plan := range recoveryPlans {
		recoveryIDs = append(recoveryIDs, mustPgUUID(plan))
	}
	recoveries, err := readProjectBackupScheduleRecoveries(ctx, db, query.OwnerID, query.OrganizationID, query.ProjectID, recoveryIDs)
	if err != nil {
		return err
	}
	for _, row := range recoveries {
		receipt := projectBackupScheduleRecoveryWithWebhook(row)
		recoveryPlans[row.PlanID.String()].Recovery = &receipt
	}
	return nil
}
