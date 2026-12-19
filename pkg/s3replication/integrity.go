package s3replication

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/s3replication/metricsdb"
	"github.com/onebox-faas/faas/pkg/s3replication/workdb"
)

type IntegritySummary struct {
	OpenFindings   int64      `json:"open_findings"`
	AwaitingRepair int64      `json:"awaiting_repair"`
	Queued         int64      `json:"queued"`
	Blocked        int64      `json:"blocked"`
	OldestOpenAt   *time.Time `json:"oldest_open_at,omitempty"`
}

type IntegrityFinding struct {
	Key                  string     `json:"key"`
	TargetVersionID      string     `json:"target_version_id"`
	FirstDetectedAt      time.Time  `json:"first_detected_at"`
	LastDetectedAt       time.Time  `json:"last_detected_at"`
	State                string     `json:"state"`
	RepairID             string     `json:"repair_id,omitempty"`
	ReplacementVersionID string     `json:"replacement_version_id,omitempty"`
	RepairedAt           *time.Time `json:"repaired_at,omitempty"`
}

type IntegrityReport struct {
	PolicyID string `json:"policy_id"`
	IntegritySummary
	Findings       []IntegrityFinding `json:"findings"`
	RecentRepaired []IntegrityFinding `json:"recent_repaired"`
	NextAfter      string             `json:"next_after,omitempty"`
}

func summarizeIntegrity(row metricsdb.ReplicationMetricIntegrityRow) IntegritySummary {
	out := IntegritySummary{
		OpenFindings: row.OpenFindings, AwaitingRepair: row.AwaitingRepair, Queued: row.Queued, Blocked: row.Blocked,
	}
	if row.OldestOpenAt.Valid {
		out.OldestOpenAt = &row.OldestOpenAt.Time
	}
	return out
}

func readIntegritySummary(ctx context.Context, db metricsdb.DBTX, policyID string) (*IntegritySummary, error) {
	q := metricsdb.New()
	visible, err := q.CanReadReplicationIntegrity(ctx, db)
	if err != nil || !visible {
		return nil, err
	}
	rows, err := q.ReplicationMetricIntegrity(ctx, db, policyID)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrPolicyUnavailable
	}
	summary := summarizeIntegrity(rows[0])
	return &summary, nil
}

func (s Store) ReplicaIntegrityReport(ctx context.Context, policyID, after string) (IntegrityReport, error) {
	if len(after) > 1024 || !utf8.ValidString(after) || strings.ContainsRune(after, 0) {
		return IntegrityReport{}, errors.New("invalid integrity report cursor key")
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return IntegrityReport{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	summary, err := metricsdb.New().ReplicationMetricIntegrity(ctx, tx, policyID)
	if err != nil {
		return IntegrityReport{}, err
	}
	if len(summary) == 0 {
		return IntegrityReport{}, ErrPolicyUnavailable
	}
	q := workdb.New()
	open, err := q.ListOpenReplicationIntegrityFindings(ctx, tx, workdb.ListOpenReplicationIntegrityFindingsParams{
		PolicyID: policyID, AfterKey: after, PageSize: auditReportPageSize + 1,
	})
	if err != nil {
		return IntegrityReport{}, err
	}
	repaired, err := q.ListRepairedReplicationIntegrityFindings(ctx, tx, policyID)
	if err != nil {
		return IntegrityReport{}, err
	}
	report := IntegrityReport{
		PolicyID: policyID, IntegritySummary: summarizeIntegrity(summary[0]),
		Findings:       make([]IntegrityFinding, 0, min(len(open), auditReportPageSize)),
		RecentRepaired: make([]IntegrityFinding, 0, len(repaired)),
	}
	if len(open) > auditReportPageSize {
		open = open[:auditReportPageSize]
		report.NextAfter = open[len(open)-1].ObjectKey
	}
	for _, row := range open {
		report.Findings = append(report.Findings, IntegrityFinding{
			Key: row.ObjectKey, TargetVersionID: row.TargetVersionID, State: row.State, RepairID: row.RepairID,
			FirstDetectedAt: row.FirstDetectedAt.Time, LastDetectedAt: row.LastDetectedAt.Time,
		})
	}
	for _, row := range repaired {
		finding := IntegrityFinding{
			Key: row.ObjectKey, TargetVersionID: row.TargetVersionID, State: "repaired", RepairID: row.RepairID,
			FirstDetectedAt: row.FirstDetectedAt.Time, LastDetectedAt: row.LastDetectedAt.Time,
			ReplacementVersionID: row.ReplacementVersionID,
		}
		if row.RepairedAt.Valid {
			finding.RepairedAt = &row.RepairedAt.Time
		}
		report.RecentRepaired = append(report.RecentRepaired, finding)
	}
	return report, tx.Commit(ctx)
}
