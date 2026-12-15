package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ReleaseEventExecutionAnswerStore interface {
	RecordReleaseEventExecutionAnswer(context.Context, Invocation, string) error
}

type ReleaseEventExecutionWatchStore interface {
	ReadReleaseEventExecutionWatch(context.Context, string) (*api.ReleaseEventExecutionWatch, error)
	DueReleaseEventExecutionWatches(context.Context, int) ([]string, error)
	SampleReleaseEventExecutionWatch(context.Context, string) (*api.ReleaseEventExecutionWatch, error)
}

// RecordReleaseEventExecutionAnswer adds only the actual responder to the
// exact dispatch attempt. Its outcome remains owned by the invocation ledger.
func (s *PgStore) RecordReleaseEventExecutionAnswer(ctx context.Context, inv Invocation, deploymentID string) error {
	if inv.Source != InvocationAsyncInvoke || inv.ReplayGeneration != 0 || inv.Attempts <= 0 {
		return nil
	}
	for _, id := range []string{inv.ID, inv.AccountID, inv.AppID, deploymentID} {
		if _, err := uuid.Parse(id); err != nil {
			return ErrInvalidArgument
		}
	}
	return sqlc.New().RecordReleaseEventExecutionAnswer(ctx, s.pool, sqlc.RecordReleaseEventExecutionAnswerParams{
		InvocationID: mustPgUUID(inv.ID), AccountID: mustPgUUID(inv.AccountID), AppID: mustPgUUID(inv.AppID),
		Attempt: int32(inv.Attempts), DeploymentID: mustPgUUID(deploymentID),
	})
}

func decodeReleaseEventExecutionWatch(progress []byte, deployment string, opened, deadline pgtype.Timestamptz, minEvents, maxFailed int32) (*api.ReleaseEventExecutionWatch, error) {
	report := &api.ReleaseEventExecutionWatch{
		DeploymentID: deployment, Status: api.ReleaseEventLossWatchObserving, Reason: "collecting",
		StartedAt: opened.Time.UTC(), DeadlineAt: deadline.Time.UTC(), MinEvents: int(minEvents), MaxFailedEvents: int(maxFailed),
		Examples: []api.ReleaseEventRecoveryReceipt{},
	}
	if err := json.Unmarshal(progress, report); err != nil {
		return nil, fmt.Errorf("decode release event execution watch: %w", err)
	}
	return report, nil
}

func (s *PgStore) ReadReleaseEventExecutionWatch(ctx context.Context, deploymentID string) (*api.ReleaseEventExecutionWatch, error) {
	if _, err := uuid.Parse(deploymentID); err != nil {
		return nil, ErrInvalidArgument
	}
	row, err := sqlc.New().ReadReleaseEventExecutionWatch(ctx, s.pool, mustPgUUID(deploymentID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	report, err := decodeReleaseEventExecutionWatch(row.Progress, deploymentID, row.OpenedAt, row.DeadlineAt, row.MinEvents, row.MaxFailedEvents)
	if err != nil || !row.MaxTerminalFailedEvents.Valid {
		return report, err
	}
	setReleaseEventExecutionRollbackPolicy(report, row.MaxTerminalFailedEvents, row.PreviousDeploymentID)
	report.Rollback, err = projectReleaseEventWatchRollback(report.PredecessorID, row.RollbackReceipt, row.RollbackOperationID,
		row.RollbackDueAt, row.RollbackBlockedAt, row.RollbackBlockedCode)
	return report, err
}

func (s *PgStore) DueReleaseEventExecutionWatches(ctx context.Context, limit int) ([]string, error) {
	ids, err := sqlc.New().DueReleaseEventExecutionWatches(ctx, s.pool, int32(limit))
	return pgUUIDStrings(ids), err
}

func (s *PgStore) SampleReleaseEventExecutionWatch(ctx context.Context, id string) (*api.ReleaseEventExecutionWatch, error) {
	if _, err := uuid.Parse(id); err != nil {
		return nil, ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := sqlc.New()
	windowID := mustPgUUID(id)
	if _, err := q.LockReleaseEventLossWatchOwners(ctx, tx, windowID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	row, err := q.LockReleaseEventExecutionWatch(ctx, tx, windowID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	now := row.CheckedAt.Time.UTC()
	end := row.WindowEnd.Time.UTC()
	existing, err := decodeReleaseEventExecutionWatch(row.Progress, pgUUIDString(row.DeploymentID), row.OpenedAt, row.DeadlineAt, row.MinEvents, row.MaxFailedEvents)
	if err != nil {
		return nil, err
	}
	report := api.ReleaseEventExecutionWatch{
		DeploymentID: existing.DeploymentID, StartedAt: existing.StartedAt, DeadlineAt: existing.DeadlineAt,
		ObservedAt: &now, AlertedAt: existing.AlertedAt, MinEvents: existing.MinEvents, MaxFailedEvents: existing.MaxFailedEvents,
		Examples: []api.ReleaseEventRecoveryReceipt{},
	}
	setReleaseEventExecutionRollbackPolicy(&report, row.MaxTerminalFailedEvents, row.PreviousDeploymentID)
	if err := sampleReleaseEventExecutionAttempts(ctx, tx, &report, row.DeploymentID, sqlc.ReleaseEventExecutionWatchAttemptsParams{
		WindowID: windowID, AccountID: row.AccountID, AppID: row.AppID, WindowEnd: pgtypeFromTime(earlierReleaseEventLossTime(now, end)),
		AnswerGraceSince: pgtypeFromTime(now.Add(-s.releaseEventExecutionAnswerGrace())),
	}); err != nil {
		return nil, err
	}
	judgeReleaseEventExecutionWatch(&report, now, end, s.releaseEventExecutionAnswerGrace())
	var due pgtype.Timestamptz
	if releaseEventExecutionTerminalBudgetExceeded(&report) {
		due = pgtypeFromTime(now)
	}
	raw, err := json.Marshal(report)
	if err != nil {
		return nil, err
	}
	if err := q.SaveReleaseEventExecutionWatch(ctx, tx, sqlc.SaveReleaseEventExecutionWatchParams{
		WindowID: windowID, Progress: raw, NextCheckAt: pgtypeFromTime(now.Add(api.PostReleaseWatchCheckIntervalSeconds * time.Second)),
		FinishedAt: nullableTimestamptzPtr(report.FinishedAt), RollbackDueAt: due,
	}); err != nil {
		return nil, err
	}
	if existing.AlertedAt == nil && report.AlertedAt != nil {
		if err := q.EnqueueAppWebhookNotification(ctx, tx, sqlc.EnqueueAppWebhookNotificationParams{
			AccountID: pgUUIDString(row.AccountID), AppID: pgUUIDString(row.AppID), SourceID: id,
			Event: api.ReleaseEventExecutionFailureWebhook, Payload: raw,
		}); err != nil {
			return nil, err
		}
	}
	return &report, tx.Commit(ctx)
}

func setReleaseEventExecutionRollbackPolicy(report *api.ReleaseEventExecutionWatch, budget pgtype.Int4, predecessor pgtype.UUID) {
	if budget.Valid {
		maximum := int(budget.Int32)
		report.OnBreach = api.ReleaseEventLossOnBreachRollback
		report.MaxTerminalFailedEvents = &maximum
		report.PredecessorID = pgUUIDString(predecessor)
	}
}

func releaseEventExecutionTerminalBudgetExceeded(report *api.ReleaseEventExecutionWatch) bool {
	return report.MaxTerminalFailedEvents != nil && report.ConfirmedTerminalEvents >= report.MinEvents &&
		report.TerminalFailedEvents > *report.MaxTerminalFailedEvents
}

func sampleReleaseEventExecutionAttempts(ctx context.Context, tx pgx.Tx, report *api.ReleaseEventExecutionWatch, deployment pgtype.UUID, params sqlc.ReleaseEventExecutionWatchAttemptsParams) error {
	params.RootLimit = api.ReleaseEventExecutionWatchMaxDeliveries + 1
	params.AttemptLimit = api.ReleaseEventExecutionWatchMaxAttempts + 1
	rows, err := sqlc.New().ReleaseEventExecutionWatchAttempts(ctx, tx, params)
	if err != nil {
		return err
	}
	countReleaseEventExecutionAttempts(report, deployment, rows)
	return nil
}

type releaseEventExecutionCounts struct {
	confirmed, failed, terminal, terminalFailed map[int64]struct{}
}

func countReleaseEventExecutionAttempts(report *api.ReleaseEventExecutionWatch, deployment pgtype.UUID, rows []sqlc.ReleaseEventExecutionWatchAttemptsRow) {
	report.Truncated = len(rows) > api.ReleaseEventExecutionWatchMaxAttempts
	if report.Truncated {
		rows = rows[:api.ReleaseEventExecutionWatchMaxAttempts]
	}
	counts := releaseEventExecutionCounts{
		confirmed: map[int64]struct{}{}, failed: map[int64]struct{}{},
		terminal: map[int64]struct{}{}, terminalFailed: map[int64]struct{}{},
	}
	var previous pgtype.UUID
	deliveries := 0
	for _, row := range rows {
		if row.RootInvocationID != previous {
			previous = row.RootInvocationID
			deliveries++
			if deliveries > api.ReleaseEventExecutionWatchMaxDeliveries {
				report.Truncated = true
				break
			}
		}
		countReleaseEventExecutionAttempt(report, deployment, row, counts)
	}
	report.ConfirmedEvents, report.FailedEvents = len(counts.confirmed), len(counts.failed)
	report.ConfirmedTerminalEvents, report.TerminalFailedEvents = len(counts.terminal), len(counts.terminalFailed)
}

func countReleaseEventExecutionAttempt(report *api.ReleaseEventExecutionWatch, deployment pgtype.UUID, row sqlc.ReleaseEventExecutionWatchAttemptsRow, counts releaseEventExecutionCounts) {
	if row.Attempt == 0 {
		if row.InvocationState == "pending" || row.InvocationState == "dispatching" {
			report.Pending++
		} else {
			report.Unknown++
		}
		return
	}
	if row.AnsweredByDeploymentID.Valid && row.AnsweredByDeploymentID != deployment {
		return
	}
	if row.Outcome == "running" {
		report.Pending++
		return
	}
	if !row.AnsweredByDeploymentID.Valid {
		report.Unknown++
		return
	}
	switch row.Outcome {
	case "succeeded":
		report.Succeeded++
		counts.confirmed[row.OutboxID] = struct{}{}
		counts.terminal[row.OutboxID] = struct{}{}
		return
	case "retry":
		report.Retried++
	case "failed":
		report.Failed++
	case "dead_letter":
		report.DeadLettered++
	default:
		report.Unknown++
		return
	}
	counts.confirmed[row.OutboxID] = struct{}{}
	if row.Outcome == "failed" || row.Outcome == "dead_letter" {
		counts.terminal[row.OutboxID] = struct{}{}
		counts.terminalFailed[row.OutboxID] = struct{}{}
	}
	if _, exists := counts.failed[row.OutboxID]; !exists && len(report.Examples) < releaseEventLossExamplesMax && row.EventID != "" {
		report.Examples = append(report.Examples, api.ReleaseEventRecoveryReceipt{
			EventID: row.EventID, EventSource: row.EventSource, AcceptedAt: row.AcceptedAt.Time.UTC(),
			ReceiptURL: api.EventReceiptURL(row.EventSource, row.EventID),
		})
	}
	counts.failed[row.OutboxID] = struct{}{}
}

// WithReleaseEventExecutionAnswerGrace returns a store that waits grace,
// instead of api.ReleaseEventExecutionAnswerGrace, for answers an execution
// watch has not seen recorded yet. Tests that judge a watch at once use 0.
func (s *PgStore) WithReleaseEventExecutionAnswerGrace(grace time.Duration) *PgStore {
	store := *s
	store.executionAnswerGrace = &grace
	return &store
}

func (s *PgStore) releaseEventExecutionAnswerGrace() time.Duration {
	if s.executionAnswerGrace != nil {
		return *s.executionAnswerGrace
	}
	return api.ReleaseEventExecutionAnswerGrace
}

func judgeReleaseEventExecutionWatch(report *api.ReleaseEventExecutionWatch, now, end time.Time, grace time.Duration) {
	report.Status, report.Reason = api.ReleaseEventLossWatchObserving, "collecting"
	// Answers are recorded just after their attempts (see
	// api.ReleaseEventExecutionAnswerGrace), so the final verdict waits for
	// the ones attempts near the end of the window have not recorded yet.
	if !now.Before(end.Add(grace)) {
		report.FinishedAt = &now
		switch {
		case report.Truncated || report.Unknown > 0 || report.Pending > 0:
			report.Status, report.Reason = api.ReleaseEventLossWatchInconclusive, "incomplete_evidence"
		case end.Before(report.DeadlineAt):
			report.Status, report.Reason = api.ReleaseEventLossWatchInconclusive, "release_replaced"
		case report.ConfirmedEvents < report.MinEvents:
			report.Status, report.Reason = api.ReleaseEventLossWatchInconclusive, "insufficient_events"
		default:
			report.Status, report.Reason = api.ReleaseEventLossWatchPassed, "within_budget"
		}
	}
	terminalBreach := releaseEventExecutionTerminalBudgetExceeded(report)
	if report.AlertedAt != nil || terminalBreach || (report.ConfirmedEvents >= report.MinEvents && report.FailedEvents > report.MaxFailedEvents) {
		report.Status, report.Reason = api.ReleaseEventLossWatchExceeded, "failure_budget_exceeded"
		if terminalBreach {
			report.Reason = "terminal_failure_budget_exceeded"
		}
		if report.AlertedAt == nil {
			report.AlertedAt = &now
		}
	}
}
