package s3replication

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/s3replication/workdb"
)

type ScrubSummary struct {
	ID              string     `json:"id"`
	StartedAt       time.Time  `json:"started_at"`
	CompletedAt     *time.Time `json:"completed_at,omitempty"`
	ObjectsReviewed int64      `json:"objects_reviewed"`
	BytesRead       int64      `json:"bytes_read"`
	Verified        int64      `json:"verified"`
	Mismatches      int64      `json:"mismatches"`
	Unverified      int64      `json:"unverified"`
	Deferred        int64      `json:"deferred"`
	Unproven        int64      `json:"unproven"`
}

type ScrubFinding struct {
	Key             string `json:"key"`
	TargetVersionID string `json:"target_version_id"`
	Code            string `json:"code"`
}

type ScrubReport struct {
	PolicyID string `json:"policy_id"`
	ScrubSummary
	Findings  []ScrubFinding `json:"findings"`
	NextAfter string         `json:"next_after,omitempty"`
}

func readScrub(ctx context.Context, db workdb.DBTX, policyID, scrubID string) (workdb.ObjectReplicationScrub, error) {
	return workdb.New().ReadReplicationScrub(ctx, db, workdb.ReadReplicationScrubParams{PolicyID: policyID, ScrubID: scrubID})
}

func summarizeScrub(scan workdb.ObjectReplicationScrub) ScrubSummary {
	report := ScrubSummary{
		ID: scan.ID.String(), StartedAt: scan.StartedAt.Time,
		ObjectsReviewed: scan.Verified + scan.Mismatches + scan.Unverified + scan.Deferred + scan.Unproven,
		BytesRead:       scan.BytesRead, Verified: scan.Verified, Mismatches: scan.Mismatches,
		Unverified: scan.Unverified, Deferred: scan.Deferred, Unproven: scan.Unproven,
	}
	if scan.CompletedAt.Valid {
		report.CompletedAt = &scan.CompletedAt.Time
	}
	return report
}

func (s Store) ScrubReport(ctx context.Context, policyID, scrubID, after string) (ScrubReport, error) {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return ScrubReport{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	scan, err := readScrub(ctx, tx, policyID, scrubID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ScrubReport{}, errors.New("replica scrub was not found for this policy")
	}
	if err != nil {
		return ScrubReport{}, err
	}
	summary := summarizeScrub(scan)
	rows, err := workdb.New().ListReplicationScrubFindings(ctx, tx, workdb.ListReplicationScrubFindingsParams{
		ScrubID: summary.ID, AfterKey: after, PageSize: auditReportPageSize + 1,
	})
	if err != nil {
		return ScrubReport{}, err
	}
	report := ScrubReport{
		PolicyID: policyID, ScrubSummary: summary, Findings: make([]ScrubFinding, 0, min(len(rows), auditReportPageSize)),
	}
	if len(rows) > auditReportPageSize {
		rows = rows[:auditReportPageSize]
		report.NextAfter = rows[len(rows)-1].ObjectKey
	}
	for _, row := range rows {
		report.Findings = append(report.Findings, ScrubFinding{
			Key: row.ObjectKey, TargetVersionID: row.TargetVersionID, Code: row.Code,
		})
	}
	return report, tx.Commit(ctx)
}
