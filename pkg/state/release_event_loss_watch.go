package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const releaseEventLossExamplesMax = 5

type ReleaseEventLossWatchStore interface {
	DueReleaseEventLossWatches(context.Context, int) ([]string, error)
	SampleReleaseEventLossWatch(context.Context, string) (*api.ReleaseEventLossWatch, error)
	ReadReleaseEventLossWatch(context.Context, string) (*api.ReleaseEventLossWatch, error)
}

func (s *PgStore) DueReleaseEventLossWatches(ctx context.Context, limit int) ([]string, error) {
	ids, err := sqlc.New().ReleaseEventLossWatchDue(ctx, s.pool, int32(limit))
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, pgUUIDString(id))
	}
	return out, nil
}

func readReleaseEventLossReport(progress []byte, deployment, previous pgtype.UUID, opened, deadline pgtype.Timestamptz, minimum, budget int32) (*api.ReleaseEventLossWatch, error) {
	report := api.ReleaseEventLossWatch{
		DeploymentID: pgUUIDString(deployment), PredecessorID: pgUUIDString(previous),
		StartedAt: opened.Time.UTC(), DeadlineAt: deadline.Time.UTC(),
		MinEvents: int(minimum), MaxEventLoss: int(budget), Status: api.ReleaseEventLossWatchObserving,
		Reason: "collecting", Examples: []api.ReleaseEventRecoveryReceipt{},
	}
	if err := json.Unmarshal(progress, &report); err != nil {
		return nil, fmt.Errorf("decode event loss watch progress: %w", err)
	}
	return &report, nil
}

func (s *PgStore) ReadReleaseEventLossWatch(ctx context.Context, deploymentID string) (*api.ReleaseEventLossWatch, error) {
	if _, err := uuid.Parse(deploymentID); err != nil {
		return nil, ErrInvalidArgument
	}
	q := sqlc.New()
	row, err := q.ReadReleaseEventLossWatch(ctx, s.pool, mustPgUUID(deploymentID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	report, err := readReleaseEventLossReport(row.Progress, row.DeploymentID, row.PreviousDeploymentID, row.OpenedAt, row.DeadlineAt, row.MinEvents, row.MaxEventLoss)
	if err != nil {
		return nil, err
	}
	if err := projectReleaseEventLossRollback(report, row); err != nil || !row.ClosedAt.Valid {
		return report, err
	}
	_, err = q.ReleaseEventRecoveryWindow(ctx, s.pool, sqlc.ReleaseEventRecoveryWindowParams{
		DeploymentID: row.DeploymentID, AppID: row.AppID, AccountID: row.AccountID,
	})
	switch {
	case err == nil:
		report.RecoveryURL = "/v1/deployments/" + url.PathEscape(report.DeploymentID) + "/event-recovery"
	case !errors.Is(err, pgx.ErrNoRows):
		return report, fmt.Errorf("read event recovery window: %w", err)
	}
	return report, nil
}

func (s *PgStore) SampleReleaseEventLossWatch(ctx context.Context, id string) (*api.ReleaseEventLossWatch, error) {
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
	row, err := q.LockReleaseEventLossWatch(ctx, tx, windowID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// Publishers take the shared side before capturing subscriptions. This
	// read can advance a timestamp/ID cursor past all committed receipts.
	if err := q.LockCanaryEventLossAcceptances(ctx, tx, row.AccountID); err != nil {
		return nil, err
	}
	boundary, err := q.ReleaseEventLossWatchBoundary(ctx, tx, row.WindowID)
	if err != nil {
		return nil, err
	}
	report, err := readReleaseEventLossReport(row.Progress, row.DeploymentID, row.PreviousDeploymentID, row.OpenedAt, row.DeadlineAt, row.MinEvents, row.MaxEventLoss)
	if err != nil {
		return nil, err
	}
	alreadyAlerted := report.AlertedAt != nil
	if err := observeReleaseEventLoss(ctx, q, tx, &row, boundary, report); err != nil {
		return nil, err
	}
	if err := saveReleaseEventLossWatch(ctx, q, tx, row, boundary, report, alreadyAlerted); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return report, nil
}

func observeReleaseEventLoss(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, watch *sqlc.LockReleaseEventLossWatchRow, boundary sqlc.ReleaseEventLossWatchBoundaryRow, report *api.ReleaseEventLossWatch) error {
	now := boundary.CheckedAt.Time.UTC()
	report.ObservedAt = &now
	if watch.Baseline == nil {
		report.Status, report.Reason, report.Incomplete = api.ReleaseEventLossWatchInconclusive, "no_predecessor", true
		if report.PredecessorID != "" {
			report.Reason = "incomplete_evidence"
		}
		report.FinishedAt = &now
		return nil
	}
	if !boundary.Serving.Bool && !boundary.ClosedAt.Valid && !boundary.ServingEndedAt.Valid {
		report.Incomplete = true
		judgeReleaseEventLossWatch(report, now, true, true)
		return nil
	}
	end := watch.DeadlineAt.Time
	if boundary.ClosedAt.Valid {
		end = earlierReleaseEventLossTime(end, boundary.ClosedAt.Time)
	} else if !boundary.Serving.Bool && boundary.ServingEndedAt.Valid {
		end = earlierReleaseEventLossTime(end, boundary.ServingEndedAt.Time)
	}
	finished := !now.Before(end)
	if err := scanReleaseEventLossPage(ctx, q, tx, watch, now, earlierReleaseEventLossTime(now, end), report, finished); err != nil {
		return err
	}
	judgeReleaseEventLossWatch(report, now, finished, end.Before(watch.DeadlineAt.Time))
	return nil
}

func earlierReleaseEventLossTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func scanReleaseEventLossPage(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, watch *sqlc.LockReleaseEventLossWatchRow, now, cutoff time.Time, report *api.ReleaseEventLossWatch, finished bool) error {
	var specs []api.EventSubscriptionSpec
	if err := json.Unmarshal(watch.Baseline, &specs); err != nil {
		return fmt.Errorf("decode event loss watch predecessor: %w", err)
	}
	accountID := pgUUIDString(watch.AccountID)
	baseline, err := eventRoutingImpactProposed(accountID, specs)
	if err != nil {
		return err
	}
	retention, err := eventSettledRetention(ctx, q, tx, accountID)
	if err != nil {
		return err
	}
	if watch.CursorAt.Time.Before(now.Add(-retention)) {
		report.Incomplete = true
	}
	const limit = api.EventReplayPreviewPageMax
	rows, err := q.ReleaseEventLossWatchReceipts(ctx, tx, sqlc.ReleaseEventLossWatchReceiptsParams{
		AccountID: watch.AccountID, AppID: pgUUIDString(watch.AppID),
		AfterAt: watch.CursorAt, AfterID: watch.CursorID, UntilAt: pgtypeFromTime(cutoff), PageLimit: limit + 1,
	})
	if err != nil {
		return err
	}
	for _, row := range rows[:min(len(rows), limit)] {
		if err := ctx.Err(); err != nil {
			return err
		}
		countReleaseEventLossReceipt(report, baseline, accountID, pgUUIDString(watch.AppID), row)
		watch.CursorAt, watch.CursorID = row.CreatedAt, row.ID
	}
	if len(rows) > limit && finished {
		report.Incomplete = true
	}
	if len(rows) <= limit && !cutoff.Before(watch.CursorAt.Time) {
		// The fence proved no unprocessed receipt is earlier than this bound.
		// ID zero retains any receipt accepted at the same clock precision.
		watch.CursorAt, watch.CursorID = pgtypeFromTime(cutoff), 0
	}
	return nil
}

func countReleaseEventLossReceipt(report *api.ReleaseEventLossWatch, baseline []eventcontract.Subscription, accountID, appID string, row sqlc.ReleaseEventLossWatchReceiptsRow) {
	report.ExaminedCount++
	matched, lost, err := compareReleaseEventReceipt(baseline, accountID, appID, row)
	if err != nil {
		report.UnknownCount++
		report.Incomplete = true
		return
	}
	if !matched {
		return
	}
	report.MatchedCount++
	if lost {
		report.LostEventCount++
		if len(report.Examples) < releaseEventLossExamplesMax {
			report.Examples = append(report.Examples, api.ReleaseEventRecoveryReceipt{
				EventSource: row.Source, EventID: row.EventID, AcceptedAt: row.CreatedAt.Time.UTC(),
				ReceiptURL: api.EventReceiptURL(row.Source, row.EventID),
			})
		}
	}
}

func compareReleaseEventReceipt(baseline []eventcontract.Subscription, accountID, appID string, row sqlc.ReleaseEventLossWatchReceiptsRow) (matched, lost bool, err error) {
	event, err := decodeRetainedEvent(retainedEventCandidate{payload: row.Payload, acceptedAt: row.CreatedAt.Time}, accountID)
	if err != nil || event.Source != row.Source || event.ID != row.EventID || event.Type != row.EventType {
		return false, false, ErrInvalidArgument
	}
	if event.PlatformTenantID != "" || event.EnvironmentID != "" {
		return false, false, nil
	}
	for _, sub := range baseline {
		old, err := sub.Match(event)
		if err != nil {
			return false, false, err
		}
		if old {
			matched = true
			break
		}
	}
	if !matched {
		return false, false, nil
	}
	var captured []PublishedEventRecipient
	if row.RecipientSnapshot == nil || json.Unmarshal(row.RecipientSnapshot, &captured) != nil || captured == nil {
		return false, false, ErrInvalidArgument
	}
	for _, recipient := range captured {
		if !sameMemUUID(recipient.AppID, appID) || len(recipient.Workflow) != 0 || recipient.ObjectNotification != nil {
			continue
		}
		hasRoute, err := releaseEventRecoveryMatch(recipient, event)
		if err != nil {
			return false, false, err
		}
		if hasRoute {
			return true, false, nil
		}
	}
	return true, true, nil
}

func judgeReleaseEventLossWatch(r *api.ReleaseEventLossWatch, now time.Time, finished, shortened bool) {
	switch {
	case r.MatchedCount >= r.MinEvents && r.LostEventCount > r.MaxEventLoss:
		r.Status, r.Reason = api.ReleaseEventLossWatchExceeded, "budget_exceeded"
		if r.AlertedAt == nil {
			r.AlertedAt = &now
		}
	case !finished:
		r.Status, r.Reason = api.ReleaseEventLossWatchObserving, "collecting"
	case r.Incomplete:
		r.Status, r.Reason = api.ReleaseEventLossWatchInconclusive, "incomplete_evidence"
	case shortened:
		r.Status, r.Reason = api.ReleaseEventLossWatchInconclusive, "window_ended_early"
	case r.MatchedCount < r.MinEvents:
		r.Status, r.Reason = api.ReleaseEventLossWatchInconclusive, "insufficient_sample"
	default:
		r.Status, r.Reason = api.ReleaseEventLossWatchPassed, "within_budget"
	}
	if finished {
		r.FinishedAt = &now
	}
}

func saveReleaseEventLossWatch(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, watch sqlc.LockReleaseEventLossWatchRow, boundary sqlc.ReleaseEventLossWatchBoundaryRow, report *api.ReleaseEventLossWatch, alreadyAlerted bool) error {
	raw, err := json.Marshal(report)
	if err != nil {
		return err
	}
	var finished pgtype.Timestamptz
	if report.FinishedAt != nil {
		finished = pgtypeFromTime(*report.FinishedAt)
	}
	due, blockedAt, blockedCode := nextReleaseEventLossRollback(watch, boundary, report)
	if err := q.SaveReleaseEventLossWatch(ctx, tx, sqlc.SaveReleaseEventLossWatchParams{
		RollbackDueAt: due, RollbackBlockedAt: blockedAt, RollbackBlockedCode: blockedCode,
		WindowID: watch.WindowID, CursorAt: watch.CursorAt, CursorID: watch.CursorID, Progress: raw,
		NextCheckAt: pgtypeFromTime(report.ObservedAt.Add(api.PostReleaseWatchCheckIntervalSeconds * time.Second)), FinishedAt: finished,
	}); err != nil {
		return err
	}
	if report.AlertedAt == nil || alreadyAlerted {
		return nil
	}
	return q.EnqueueAppWebhookNotification(ctx, tx, sqlc.EnqueueAppWebhookNotificationParams{
		AccountID: pgUUIDString(watch.AccountID), AppID: pgUUIDString(watch.AppID), SourceID: pgUUIDString(watch.WindowID),
		Event: api.ReleaseEventLossWebhookEvent, Payload: raw,
	})
}
