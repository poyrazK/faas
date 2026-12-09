package postgresexport

import (
	"context"
	"math"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// DescribeBackupBatchProgress reads timing history only for customer-facing
// batch receipts. A failed estimate leaves the observed status available.
func (s *BackupSchedules) DescribeBackupBatchProgress(ctx context.Context, scope BackupBatchScope, batch api.ProjectEnvironmentBackupBatch) api.ProjectEnvironmentBackupBatchProgress {
	p := batch.ProgressAt(time.Now().UTC())
	p.EstimateStatus = "unknown"
	switch {
	case batch.State == "finished":
		p.EstimateStatus = "complete"
		return p
	case batch.State == "blocked":
		p.EstimateReason = "batch_blocked"
	case batch.State == "awaiting_resume":
		p.EstimateReason = "awaiting_resume"
	case batch.Code == "export_capacity_in_use" || batch.Code == "schedule_busy":
		p.EstimateReason = batch.Code
	case batch.State == "waiting" && batch.Code != "" && batch.Code != "queued":
		p.EstimateReason = "waiting_for_retry"
	case slices.ContainsFunc(batch.Items, func(item api.ProjectEnvironmentBackupBatchItem) bool {
		return item.Refresh != nil && item.Refresh.State == "failed"
	}):
		p.EstimateReason = "child_refresh_failed"
	}
	if p.EstimateReason != "" {
		return p
	}

	plans := make(map[string]string, len(batch.Plan.Databases))
	for _, row := range batch.Plan.Databases {
		if row.Plan != nil {
			plans[row.DatabaseID] = row.Plan.PlanDigest
		}
	}
	params := sqlc.ReadNativePostgresBackupBatchTimingsParams{
		BatchID: scheduleUUID(scope.ID), OrgID: scope.OrgID,
		EvaluatedAt: pgtype.Timestamptz{Time: p.EvaluatedAt, Valid: true},
	}
	for _, item := range batch.Items {
		if item.SatisfiedByVerificationID != "" || item.Refresh != nil && item.Refresh.State == "passed" {
			continue
		}
		params.DatabaseIds = append(params.DatabaseIds, scheduleUUID(item.DatabaseID))
		params.OperationIds = append(params.OperationIds, scheduleUUID(item.OperationID))
		params.PlanDigests = append(params.PlanDigests, plans[item.DatabaseID])
		params.AfterDelivery = append(params.AfterDelivery, item.Refresh != nil && item.Refresh.ArchiveID != "")
	}
	if len(params.DatabaseIds) == 0 {
		p.EstimateReason = "finalizing"
		return p
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	timings, err := sqlc.New().ReadNativePostgresBackupBatchTimings(ctx, s.store, params)
	if err != nil {
		p.EstimateReason = "history_unavailable"
		return p
	}
	if len(timings) != len(params.DatabaseIds) {
		p.EstimateReason = "insufficient_history"
		return p
	}
	return estimateBackupBatchRemaining(p, timings)
}

func estimateBackupBatchRemaining(p api.ProjectEnvironmentBackupBatchProgress, timings []sqlc.ReadNativePostgresBackupBatchTimingsRow) api.ProjectEnvironmentBackupBatchProgress {
	var fastest, slowest float64
	for _, timing := range timings {
		if len(timing.DurationSeconds) < 3 {
			p.EstimateReason = "insufficient_history"
			return p
		}
		var elapsed float64
		if timing.DatabaseID.String() == p.ActiveDatabaseID {
			start := timing.ChildCreatedAt
			switch p.ActivePhase {
			case "awaiting_verification", "verifying", "cleaning_up":
				start = timing.ChildDeliveredAt
			}
			if !start.Valid || start.Time.After(p.EvaluatedAt) {
				p.EstimateReason = "history_unavailable"
				return p
			}
			elapsed = p.EvaluatedAt.Sub(start.Time).Seconds()
		}
		high := slices.Max(timing.DurationSeconds) - elapsed
		if high <= 0 {
			p.EstimateReason = "elapsed_exceeds_history"
			return p
		}
		fastest += max(0, slices.Min(timing.DurationSeconds)-elapsed)
		slowest += high
	}
	lowSeconds, highSeconds := int64(math.Ceil(fastest)), int64(math.Ceil(slowest))
	p.EstimateStatus = "estimated"
	p.RemainingMinSeconds, p.RemainingMaxSeconds = &lowSeconds, &highSeconds
	return p
}
