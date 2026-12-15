package state

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const (
	CodeReleaseEventExecutionWatchExpired       = "event_execution_watch_expired"
	CodeReleaseEventExecutionEvidenceIncomplete = "event_execution_evidence_incomplete"
	CodeReleaseEventExecutionNoPredecessor      = "event_execution_no_predecessor"
)

func (s *PgStore) createReleaseEventExecutionRollbackTx(ctx context.Context, tx pgx.Tx, acct, app, target, current, reason, windowID string) (api.RollbackOperation, error) {
	row, err := lockReleaseEventExecutionRollback(ctx, tx, app, windowID, target, current)
	if err != nil {
		return api.RollbackOperation{}, err
	}
	op, err := existingReleaseEventWatchRollback(ctx, tx, acct, app, target, current, windowID)
	if err != nil || op.ID != "" {
		return op, err
	}
	if err := checkReleaseEventExecutionRollbackEvidence(ctx, tx, mustPgUUID(windowID), row, s.releaseEventExecutionAnswerGrace()); err != nil {
		return api.RollbackOperation{}, err
	}
	return s.prepareReleaseEventWatchRollbackTx(ctx, tx, acct, app, target, current, reason, windowID, api.ReleaseEventExecutionRollbackTrigger)
}

func lockReleaseEventExecutionRollback(ctx context.Context, tx pgx.Tx, app, windowID, target, current string) (sqlc.LockReleaseEventExecutionRollbackRow, error) {
	row, err := sqlc.New().LockReleaseEventExecutionRollback(ctx, tx, sqlc.LockReleaseEventExecutionRollbackParams{
		WindowID: mustPgUUID(windowID), AppID: mustPgUUID(app),
	})
	if err != nil {
		return row, mapErr(err)
	}
	if !row.RollbackDueAt.Valid || row.RollbackBlockedCode != "" ||
		pgUUIDString(row.PreviousDeploymentID) != target || pgUUIDString(row.DeploymentID) != current {
		return row, ErrCheckedRollbackChanged
	}
	return row, nil
}

func checkReleaseEventExecutionRollbackEvidence(ctx context.Context, tx pgx.Tx, windowID pgtype.UUID, row sqlc.LockReleaseEventExecutionRollbackRow, grace time.Duration) error {
	if row.ClosedAt.Valid {
		return ErrCheckedRollbackChanged
	}
	q := sqlc.New()
	clock, err := q.RouteHealthClock(ctx, tx)
	if err != nil {
		return err
	}
	if row.FinishedAt.Valid || !clock.Time.Before(row.DeadlineAt.Time) {
		return &ReleaseEventLossRollbackRefusal{Code: CodeReleaseEventExecutionWatchExpired}
	}
	report := api.ReleaseEventExecutionWatch{MinEvents: int(row.MinEvents)}
	setReleaseEventExecutionRollbackPolicy(&report, row.MaxTerminalFailedEvents, row.PreviousDeploymentID)
	if err := sampleReleaseEventExecutionAttempts(ctx, tx, &report, row.DeploymentID, sqlc.ReleaseEventExecutionWatchAttemptsParams{
		WindowID: windowID, AccountID: row.AccountID, AppID: row.AppID, WindowEnd: clock,
		AnswerGraceSince: pgtypeFromTime(clock.Time.Add(-grace)),
	}); err != nil {
		return err
	}
	if report.Truncated || !releaseEventExecutionTerminalBudgetExceeded(&report) {
		return &ReleaseEventLossRollbackRefusal{Code: CodeReleaseEventExecutionEvidenceIncomplete}
	}
	clock, err = q.RouteHealthClock(ctx, tx)
	if err != nil {
		return err
	}
	if !clock.Time.Before(row.DeadlineAt.Time) {
		return &ReleaseEventLossRollbackRefusal{Code: CodeReleaseEventExecutionWatchExpired}
	}
	return nil
}
