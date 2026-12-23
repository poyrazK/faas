package s3replication

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/s3replication/workdb"
)

const auditReportPageSize = 100

type AuditSummary struct {
	ID              string     `json:"id"`
	StartedAt       time.Time  `json:"started_at"`
	CompletedAt     *time.Time `json:"completed_at,omitempty"`
	LastCompletedAt *time.Time `json:"last_completed_at,omitempty"`
	Pages           int64      `json:"pages"`
	KeysReviewed    int64      `json:"keys_reviewed"`
	Matched         int64      `json:"matched"`
	Missing         int64      `json:"missing"`
	HeadChanged     int64      `json:"head_changed"`
	Unverified      int64      `json:"unverified"`
	Deferred        int64      `json:"deferred"`
}

type AuditFinding struct {
	Key                  string `json:"key"`
	Code                 string `json:"code"`
	ExpectedVersion      string `json:"expected_version_id"`
	ExpectedDeleteMarker bool   `json:"expected_delete_marker"`
	ObservedVersion      string `json:"observed_version_id,omitempty"`
	ObservedDeleteMarker bool   `json:"observed_delete_marker"`
}

type AuditReport struct {
	PolicyID string `json:"policy_id"`
	AuditSummary
	Findings  []AuditFinding `json:"findings"`
	NextAfter string         `json:"next_after,omitempty"`
}

func (s Store) readAuditTarget(ctx context.Context, db workdb.DBTX, policyID string) (Policy, error) {
	row, err := workdb.New().ReadReplicationAuditTarget(ctx, db, policyID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Policy{}, ErrPolicyUnavailable
	}
	return Policy{ID: policyID, APIBase: row.ApiBase, App: row.Slug, TargetBucket: row.TargetBucket}, err
}

func (s Store) readAudit(ctx context.Context, policyID, auditID string) (workdb.ReadReplicationAuditRow, error) {
	return readAudit(ctx, s.Pool, policyID, auditID)
}

func readAudit(ctx context.Context, db workdb.DBTX, policyID, auditID string) (workdb.ReadReplicationAuditRow, error) {
	return workdb.New().ReadReplicationAudit(ctx, db, workdb.ReadReplicationAuditParams{PolicyID: policyID, AuditID: auditID})
}

func summarizeAudit(row workdb.ReadReplicationAuditRow) AuditSummary {
	a := row.ObjectReplicationAudit
	summary := AuditSummary{
		ID: a.ID.String(), StartedAt: a.StartedAt.Time, Pages: a.Pages, KeysReviewed: a.KeysReviewed,
		Matched: a.Matched, Missing: a.Missing, HeadChanged: a.HeadChanged, Unverified: a.Unverified, Deferred: a.Deferred,
	}
	if a.CompletedAt.Valid {
		summary.CompletedAt = &a.CompletedAt.Time
	}
	if row.LastCompletedAt.Valid {
		summary.LastCompletedAt = &row.LastCompletedAt.Time
	}
	return summary
}

func (s Store) AuditReport(ctx context.Context, policyID, auditID, after string) (AuditReport, error) {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return AuditReport{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	audit, err := readAudit(ctx, tx, policyID, auditID)
	if errors.Is(err, pgx.ErrNoRows) {
		return AuditReport{}, errors.New("replication audit was not found for this policy")
	}
	if err != nil {
		return AuditReport{}, err
	}
	summary := summarizeAudit(audit)
	rows, err := workdb.New().ListReplicationAuditFindings(ctx, tx, workdb.ListReplicationAuditFindingsParams{
		AuditID: summary.ID, AfterKey: after, PageSize: auditReportPageSize + 1,
	})
	if err != nil {
		return AuditReport{}, err
	}
	report := AuditReport{PolicyID: policyID, AuditSummary: summary, Findings: make([]AuditFinding, 0, min(len(rows), auditReportPageSize))}
	if len(rows) > auditReportPageSize {
		rows = rows[:auditReportPageSize]
		report.NextAfter = rows[len(rows)-1].ObjectKey
	}
	for _, row := range rows {
		report.Findings = append(report.Findings, AuditFinding{
			Key: row.ObjectKey, Code: row.Code, ExpectedVersion: row.ExpectedVersionID, ExpectedDeleteMarker: row.ExpectedDeleteMarker,
			ObservedVersion: row.ObservedVersionID, ObservedDeleteMarker: row.ObservedDeleteMarker,
		})
	}
	return report, tx.Commit(ctx)
}

func (s Store) checkpointAudit(ctx context.Context, target Policy, auditID string, pages int64, cursor string,
	done bool, page []auditObservation,
) (bool, error) {
	observations, err := json.Marshal(page)
	if err != nil {
		return false, err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	q := workdb.New()
	_, err = q.LockReplicationAuditPage(ctx, tx, workdb.LockReplicationAuditPageParams{
		PolicyID: target.ID, AuditID: auditID, ExpectedPages: pages,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	current, err := s.readAuditTarget(ctx, tx, target.ID)
	if err != nil {
		return false, err
	}
	if current != target {
		return false, ErrPolicyUnavailable
	}
	// Read heads and pending attempts after locking the audit cursor. A
	// concurrent copy may have changed the head or committed an attempt
	// checkpoint while the destination reads were underway.
	counts, err := q.RecordReplicationAuditFindings(ctx, tx, workdb.RecordReplicationAuditFindingsParams{
		PolicyID: target.ID, AuditID: auditID, Observations: observations,
	})
	if err != nil {
		return false, err
	}
	err = q.CheckpointReplicationAudit(ctx, tx, workdb.CheckpointReplicationAuditParams{
		AuditID: auditID, CursorKey: cursor, Done: done, KeysReviewed: counts.KeysReviewed, Matched: counts.Matched,
		Missing: counts.Missing, HeadChanged: counts.HeadChanged, Unverified: counts.Unverified, Deferred: counts.Deferred,
	})
	if err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}
