package state

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ReleaseEventRecoveryStatusStore interface {
	ReadReleaseEventRecoveryStatus(ctx context.Context, account, app, deployment string) (*api.ReleaseEventRecoveryStatus, error)
}

func (s *PgStore) ReadReleaseEventRecoveryStatus(ctx context.Context, account, app, deployment string) (*api.ReleaseEventRecoveryStatus, error) {
	scope, err := newReleaseEventRecoveryScope(account, app, deployment)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, api.EventReplayBackfillRequestTimeout)
	defer cancel()

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	status, err := readReleaseEventRecoveryStatus(ctx, sqlc.New(), tx, scope)
	if err != nil {
		return nil, err
	}
	status, err = readReleaseEventExecutionRecoveryStatus(ctx, tx, scope, status)
	if err != nil {
		return nil, err
	}
	return status, tx.Commit(ctx)
}

func readReleaseEventExecutionRecoveryStatus(ctx context.Context, tx pgx.Tx, scope releaseEventRecoveryScope, status *api.ReleaseEventRecoveryStatus) (*api.ReleaseEventRecoveryStatus, error) {
	q := sqlc.New()
	ids, err := q.ReleaseEventExecutionRecoveryJobs(ctx, tx, sqlc.ReleaseEventExecutionRecoveryJobsParams{
		AccountID: scope.account, AppID: scope.app, DeploymentID: scope.deployment, PageLimit: api.ReleaseEventRecoveryRecentJobsMax + 1,
	})
	if err != nil || len(ids) == 0 {
		return status, err
	}
	if status == nil {
		status = &api.ReleaseEventRecoveryStatus{Jobs: []api.ReleaseEventRecoveryJob{}}
	}
	status.ExecutionsTruncated = len(ids) > api.ReleaseEventRecoveryRecentJobsMax
	for _, id := range ids[:min(len(ids), api.ReleaseEventRecoveryRecentJobsMax)] {
		job, err := getEventRecovery(ctx, q, tx, uuidString(scope.account), uuidString(id))
		if err != nil {
			return nil, err
		}
		status.ExecutionJobs = append(status.ExecutionJobs, job)
	}
	return status, nil
}

func readReleaseEventRecoveryStatus(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, scope releaseEventRecoveryScope) (*api.ReleaseEventRecoveryStatus, error) {
	rows, err := q.ReleaseEventRecoveryJobs(ctx, tx, sqlc.ReleaseEventRecoveryJobsParams{
		AccountID: scope.account, AppID: scope.app, DeploymentID: scope.deployment, PageLimit: api.ReleaseEventRecoveryRecentJobsMax + 1,
	})
	if err != nil {
		return nil, fmt.Errorf("read release event recovery jobs: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	out := &api.ReleaseEventRecoveryStatus{Truncated: len(rows) > api.ReleaseEventRecoveryRecentJobsMax}
	rows = rows[:min(len(rows), api.ReleaseEventRecoveryRecentJobsMax)]
	ids := make([]pgtype.UUID, len(rows))
	positions := make(map[pgtype.UUID]int, len(rows))
	out.Jobs = make([]api.ReleaseEventRecoveryJob, len(rows))
	now := time.Now().UTC()
	for i, row := range rows {
		id := uuidString(row.ID)
		ids[i], positions[row.ID] = row.ID, i
		out.Jobs[i] = api.ReleaseEventRecoveryJob{
			JobID: id, RoutingIncidentID: uuidString(row.IncidentID), SubscriptionID: uuidString(row.SubscriptionID), ItemsURL: "/v1/event-replays/" + id + "/items",
			State: row.State, CreatedAt: timeFromPgtype(row.CreatedAt), CompletedAt: timestamptzToTimePtr(row.CompletedAt),
			SelectedCount: row.MatchedCount, RoutingPending: row.RoutingPending, RoutingFailed: row.RoutingFailed,
			RoutingCancelled: row.RoutingCancelled, RoutingSkipped: row.RoutingSkipped,
			Execution: api.EventRecoveryExecutionSummary{ObservedAt: now},
		}
	}
	executions, err := q.ReleaseEventRecoveryExecutions(ctx, tx, sqlc.ReleaseEventRecoveryExecutionsParams{
		AccountID: scope.account, JobIds: ids,
	})
	if err != nil {
		return nil, fmt.Errorf("read release event recovery executions: %w", err)
	}
	for _, row := range executions {
		job := &out.Jobs[positions[row.JobID]]
		execution := releaseEventRecoveryExecution(row, now)
		addRecoveryExecution(&job.Execution, execution)
		if execution.RecordedAt != nil && (job.VerifiedAt == nil || execution.RecordedAt.After(*job.VerifiedAt)) {
			job.VerifiedAt = execution.RecordedAt
		}
	}
	for i := range out.Jobs {
		job := &out.Jobs[i]
		if job.Execution.Succeeded != job.SelectedCount || job.Execution.SavedResults != job.SelectedCount {
			job.VerifiedAt = nil
		}
	}
	return out, nil
}

func releaseEventRecoveryExecution(row sqlc.ReleaseEventRecoveryExecutionsRow, now time.Time) api.EventRecoveryExecution {
	if row.TerminalState != "" && row.RecordedAt.Valid {
		return api.EventRecoveryExecution{
			ObservedAt: now, State: row.TerminalState, Source: "recovery_result", Attempts: int(row.TerminalAttempts),
			CompletedAt: timestamptzToTimePtr(row.CompletedAt), RecordedAt: timestamptzToTimePtr(row.RecordedAt), EvidenceSource: "invocation",
		}
	}
	out := recoveryExecution(now, row.InvocationState, int(row.InvocationAttempts), timestamptzToTimePtr(row.InvocationCompletedAt), "", 0, nil)
	if row.InvocationOutcome == string(OutcomeUncertain) || (out.CompletedAt != nil && out.CompletedAt.After(now)) {
		out.State = "unknown"
		out.CompletedAt = nil
	}
	return out
}
