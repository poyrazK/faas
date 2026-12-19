package s3replication

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/s3replication/workdb"
)

type SourceAuditSummary struct {
	ID              string     `json:"id"`
	StartedAt       time.Time  `json:"started_at"`
	CompletedAt     *time.Time `json:"completed_at,omitempty"`
	Partial         bool       `json:"partial,omitempty"`
	Pages           int64      `json:"pages"`
	VersionsScanned int64      `json:"versions_scanned"`
	CurrentSkipped  int64      `json:"current_skipped"`
	KeysReviewed    int64      `json:"keys_reviewed"`
	Replicated      int64      `json:"replicated"`
	Queued          int64      `json:"queued"`
	Blocked         int64      `json:"blocked"`
	Gaps            int64      `json:"gaps"`
	Deferred        int64      `json:"deferred"`
	Unverified      int64      `json:"unverified"`
}

type SourceAuditFinding struct {
	Key             string `json:"key"`
	SourceVersionID string `json:"source_version_id"`
	Code            string `json:"code"`
}

type SourceAuditReport struct {
	PolicyID string `json:"policy_id"`
	SourceAuditSummary
	Findings  []SourceAuditFinding `json:"findings"`
	NextAfter string               `json:"next_after,omitempty"`
}

func readSourceAudit(ctx context.Context, db workdb.DBTX, policyID, auditID string) (workdb.ObjectReplicationSourceAudit, error) {
	return workdb.New().ReadReplicationSourceAudit(ctx, db, workdb.ReadReplicationSourceAuditParams{
		PolicyID: policyID, AuditID: auditID,
	})
}

func summarizeSourceAudit(audit workdb.ObjectReplicationSourceAudit) SourceAuditSummary {
	s := SourceAuditSummary{
		ID: audit.ID.String(), StartedAt: audit.StartedAt.Time, Pages: audit.Pages,
		Partial:         audit.Continued || audit.Interrupted || audit.CompletedAt.Valid && audit.KeyMarker != "",
		VersionsScanned: audit.VersionsScanned, CurrentSkipped: audit.CurrentSkipped,
		KeysReviewed: audit.Replicated + audit.Queued + audit.Blocked + audit.Gaps + audit.Deferred + audit.Unverified,
		Replicated:   audit.Replicated, Queued: audit.Queued, Blocked: audit.Blocked,
		Gaps: audit.Gaps, Deferred: audit.Deferred, Unverified: audit.Unverified,
	}
	if audit.CompletedAt.Valid {
		s.CompletedAt = &audit.CompletedAt.Time
	}
	return s
}

func (s Store) SourceAuditReport(ctx context.Context, policyID, auditID, after string) (SourceAuditReport, error) {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return SourceAuditReport{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	audit, err := readSourceAudit(ctx, tx, policyID, auditID)
	if errors.Is(err, pgx.ErrNoRows) {
		return SourceAuditReport{}, errors.New("source coverage audit was not found for this policy")
	}
	if err != nil {
		return SourceAuditReport{}, err
	}
	summary := summarizeSourceAudit(audit)
	rows, err := workdb.New().ListReplicationSourceAuditFindings(ctx, tx, workdb.ListReplicationSourceAuditFindingsParams{
		AuditID: summary.ID, AfterKey: after, PageSize: auditReportPageSize + 1,
	})
	if err != nil {
		return SourceAuditReport{}, err
	}
	report := SourceAuditReport{
		PolicyID: policyID, SourceAuditSummary: summary, Findings: make([]SourceAuditFinding, 0, min(len(rows), auditReportPageSize)),
	}
	if len(rows) > auditReportPageSize {
		rows = rows[:auditReportPageSize]
		report.NextAfter = rows[len(rows)-1].ObjectKey
	}
	for _, row := range rows {
		report.Findings = append(report.Findings, SourceAuditFinding{
			Key: row.ObjectKey, SourceVersionID: row.SourceVersionID, Code: row.Code,
		})
	}
	return report, tx.Commit(ctx)
}

type SourceOpenGap struct {
	Key             string `json:"key"`
	SourceVersionID string `json:"source_version_id"`
	AuditID         string `json:"audit_id"`
}

type SourceOpenGapReport struct {
	PolicyID  string          `json:"policy_id"`
	Findings  []SourceOpenGap `json:"findings"`
	NextAfter string          `json:"next_after,omitempty"`
}

// SourceOpenGaps lists unresolved findings with the completed audit IDs needed for replay.
func (s Store) SourceOpenGaps(ctx context.Context, policyID, after string) (SourceOpenGapReport, error) {
	if after != "" && !validListedSourceKey(after) {
		return SourceOpenGapReport{}, errors.New("invalid source gap continuation key")
	}
	rows, err := workdb.New().ListReplicationSourceOpenGaps(ctx, s.Pool, workdb.ListReplicationSourceOpenGapsParams{
		PolicyID: policyID, AfterKey: after, PageSize: auditReportPageSize + 1,
	})
	if err != nil {
		return SourceOpenGapReport{}, err
	}
	if len(rows) == 0 {
		return SourceOpenGapReport{}, ErrPolicyUnavailable
	}
	// The left join returns one empty key for an existing policy with no matches.
	if rows[0].ObjectKey == "" {
		rows = rows[:0]
	}
	report := SourceOpenGapReport{PolicyID: policyID, Findings: make([]SourceOpenGap, 0, min(len(rows), auditReportPageSize))}
	if len(rows) > auditReportPageSize {
		rows = rows[:auditReportPageSize]
		report.NextAfter = rows[len(rows)-1].ObjectKey
	}
	for _, row := range rows {
		report.Findings = append(report.Findings, SourceOpenGap{Key: row.ObjectKey, SourceVersionID: row.SourceVersionID, AuditID: row.AuditID})
	}
	return report, nil
}
