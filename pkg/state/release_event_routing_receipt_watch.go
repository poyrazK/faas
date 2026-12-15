package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var (
	ErrRoutingReceiptWatchResolved = errors.New("this receipt already has a delivery outcome or recovery selection")
	ErrRoutingReceiptWatchCapacity = errors.New("active routing receipt watch limit reached")
	ErrRoutingReceiptReviewExpired = errors.New("this receipt is outside event retention and can no longer be recovered")
)

type ReleaseEventRoutingReceiptWatchStore interface {
	StartReleaseEventRoutingReceiptWatch(ctx context.Context, account, app, deployment, incident string, req api.ReleaseEventRoutingReceiptWatchRequest) (api.ReleaseEventRoutingReceiptWatch, error)
	ReviewReleaseEventRoutingReceiptWatch(ctx context.Context, account, app, deployment, incident, watchID string) (api.ReleaseEventRoutingReceiptEvidence, error)
	DueReleaseEventRoutingReceiptWatches(context.Context, int) ([]string, error)
	SampleReleaseEventRoutingReceiptWatch(context.Context, string) error
	ListReleaseEventRoutingReceiptWatches(ctx context.Context, account, app, deployment string, limit int) ([]api.ReleaseEventRoutingReceiptWatch, error)
}

func (s *PgStore) StartReleaseEventRoutingReceiptWatch(ctx context.Context, account, app, deployment, incident string,
	req api.ReleaseEventRoutingReceiptWatchRequest,
) (api.ReleaseEventRoutingReceiptWatch, error) {
	ctx, cancel := context.WithTimeout(ctx, api.EventReplayPreviewReadTimeout)
	defer cancel()
	var out api.ReleaseEventRoutingReceiptWatch
	source, id, err := routingReceiptIdentity(req.EventSource, req.EventID)
	if err != nil {
		return out, err
	}
	if err := (api.AppEventAcceptanceGuard{ExpectedAcceptedAt: &req.ExpectedAcceptedAt}).Validate(); err != nil {
		return out, ErrReleaseEventRecoveryQuery
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := sqlc.New()
	params := routingRecoveryScopeParams(account, app, deployment, incident)
	scope, err := q.ReadReleaseEventRoutingRecoveryScope(ctx, tx, params)
	if err != nil {
		return out, mapErr(err)
	}
	if err := q.LockReleaseEventRoutingReceiptWatchAccount(ctx, tx, scope.AccountID); err != nil {
		return out, err
	}
	watch, err := q.ReadReleaseEventRoutingReceiptWatch(ctx, tx, sqlc.ReadReleaseEventRoutingReceiptWatchParams{
		AccountID: scope.AccountID, IncidentID: scope.IncidentID, EventSource: source, EventID: id, AcceptedAt: pgtypeFromTime(req.ExpectedAcceptedAt),
	})
	if err == nil {
		if !req.ExpectedAcceptedAt.Equal(watch.AcceptedAt.Time) {
			return out, ErrRoutingIncidentReceiptReplaced
		}
		return routingReceiptWatchResponse(watch, uuidString(scope.DeploymentID)), nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	if !scope.Ready {
		return out, ErrRoutingIncidentRecoveryNotRestored
	}
	evidence, err := readRoutingRecoveryEvidence(ctx, q, tx, params)
	if err != nil {
		return out, err
	}
	row, err := findRoutingRecoveryReceipt(ctx, q, tx, scope, evidence, source, id)
	if err != nil {
		return out, err
	}
	if !req.ExpectedAcceptedAt.Equal(row.CreatedAt.Time) {
		return out, ErrRoutingIncidentReceiptReplaced
	}
	result, err := recheckRoutingRecoveryReceipt(ctx, q, tx, params, scope, evidence, row)
	if err != nil {
		return out, err
	}
	if result.Status != api.ReleaseEventRoutingReceiptUnverified || result.Recovery != nil {
		return out, ErrRoutingReceiptWatchResolved
	}
	active, err := q.CountActiveReleaseEventRoutingReceiptWatches(ctx, tx, scope.AccountID)
	if err != nil {
		return out, err
	}
	if active >= api.ReleaseEventRoutingReceiptWatchMaxActive {
		return out, ErrRoutingReceiptWatchCapacity
	}
	watch, err = q.StartReleaseEventRoutingReceiptWatch(ctx, tx, sqlc.StartReleaseEventRoutingReceiptWatchParams{
		AccountID: scope.AccountID, IncidentID: scope.IncidentID, OutboxID: row.ID, EventSource: source, EventID: id, AcceptedAt: row.CreatedAt,
	})
	if err != nil {
		return out, err
	}
	return routingReceiptWatchResponse(watch, uuidString(scope.DeploymentID)), tx.Commit(ctx)
}

func routingReceiptWatchResponse(watch sqlc.ReleaseEventRoutingReceiptWatch, deployment string) api.ReleaseEventRoutingReceiptWatch {
	out := api.ReleaseEventRoutingReceiptWatch{
		ID: uuidString(watch.ID), IncidentID: uuidString(watch.IncidentID), DeploymentID: deployment,
		Status: watch.Status, StartedAt: watch.StartedAt.Time.UTC(), FinishedAt: timestamptzToTimePtr(watch.FinishedAt),
		Receipt: api.ReleaseEventRecoveryReceipt{EventSource: watch.EventSource, EventID: watch.EventID,
			AcceptedAt: watch.AcceptedAt.Time.UTC(), ReceiptURL: api.EventReceiptURL(watch.EventSource, watch.EventID)},
	}
	if out.Status == api.ReleaseEventRoutingReceiptEligible {
		out.ReviewURL = api.ReleaseEventRoutingReceiptReviewURL(deployment, out.IncidentID, out.ID)
	}
	return out
}

func (s *PgStore) ReviewReleaseEventRoutingReceiptWatch(ctx context.Context, account, app, deployment, incident, watchID string) (api.ReleaseEventRoutingReceiptEvidence, error) {
	ctx, cancel := context.WithTimeout(ctx, api.EventReplayPreviewReadTimeout)
	defer cancel()
	var out api.ReleaseEventRoutingReceiptEvidence
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := sqlc.New()
	params := routingRecoveryScopeParams(account, app, deployment, incident)
	scope, err := q.ReadReleaseEventRoutingRecoveryScope(ctx, tx, params)
	if err != nil {
		return out, mapErr(err)
	}
	watch, err := q.ReadEligibleReleaseEventRoutingReceiptWatch(ctx, tx, sqlc.ReadEligibleReleaseEventRoutingReceiptWatchParams{
		ID: mustPgUUID(watchID), AccountID: scope.AccountID, IncidentID: scope.IncidentID,
	})
	if err != nil {
		return out, mapErr(err)
	}
	approved, err := readWatchedRoutingRecovery(ctx, q, tx, scope, watch)
	if err == nil {
		return approved, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, fmt.Errorf("read watched release recovery: %w", err)
	}
	evidence, err := readRoutingRecoveryEvidence(ctx, q, tx, params)
	if err != nil {
		return out, err
	}
	if routingReceiptOutsideRetention(evidence, watch.AcceptedAt.Time) {
		return out, ErrRoutingReceiptReviewExpired
	}
	row, err := findRoutingRecoveryReceipt(ctx, q, tx, scope, evidence, watch.EventSource, watch.EventID)
	if err != nil {
		return out, err
	}
	if row.ID != watch.OutboxID || !row.CreatedAt.Time.Equal(watch.AcceptedAt.Time) {
		return out, ErrRoutingIncidentReceiptReplaced
	}
	return recheckRoutingRecoveryReceipt(ctx, q, tx, params, scope, evidence, row)
}

func readWatchedRoutingRecovery(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, scope sqlc.ReadReleaseEventRoutingRecoveryScopeRow,
	watch sqlc.ReleaseEventRoutingReceiptWatch,
) (api.ReleaseEventRoutingReceiptEvidence, error) {
	var out api.ReleaseEventRoutingReceiptEvidence
	row, err := q.ReadWatchedReleaseEventRoutingRecovery(ctx, tx, sqlc.ReadWatchedReleaseEventRoutingRecoveryParams{
		IncidentID: scope.IncidentID, WindowID: scope.WindowID, AccountID: scope.AccountID, SubscriberAppID: scope.SubscriberAppID,
		OutboxID: watch.OutboxID, EventSource: watch.EventSource, EventID: watch.EventID, AcceptedAt: watch.AcceptedAt,
	})
	if err != nil {
		return out, err
	}
	out.Receipt = api.ReleaseEventRecoveryReceipt{EventSource: watch.EventSource, EventID: watch.EventID, AcceptedAt: watch.AcceptedAt.Time.UTC()}
	if row.ReceiptAvailable {
		out.Receipt.ReceiptURL = api.EventReceiptURL(watch.EventSource, watch.EventID) +
			"&expected_accepted_at=" + url.QueryEscape(out.Receipt.AcceptedAt.Format(time.RFC3339Nano))
	}
	out.Status, out.ObservedAt = api.ReleaseEventRoutingReceiptApproved, time.Now().UTC()
	jobID := uuidString(row.JobID)
	progress := &api.ReleaseEventRoutingReceiptRecovery{
		JobID: jobID, ItemURL: api.EventReplayBackfillItemURL(jobID, watch.OutboxID), RoutingState: row.State,
		RoutingAttempts: int(row.Attempts), FailureCode: eventHistoryText(row.FailureCode, api.EventRoutingHistoryCodeMaxBytes),
	}
	out.ApprovedRecovery = progress
	if row.State != "enqueued" {
		return out, nil
	}
	executions, err := q.ReleaseEventRecoveryExecutions(ctx, tx, sqlc.ReleaseEventRecoveryExecutionsParams{
		AccountID: scope.AccountID, JobIds: []pgtype.UUID{row.JobID}, OutboxIds: []int64{watch.OutboxID},
	})
	if err != nil {
		return out, fmt.Errorf("read watched release recovery execution: %w", err)
	}
	for _, record := range executions {
		execution := releaseEventRecoveryExecution(record, out.ObservedAt)
		progress.Execution = &execution
		if record.InvocationState != "" {
			progress.InvocationURL = "/v1/invocations/" + uuidString(record.InvocationID)
		}
	}
	return out, nil
}

func routingReceiptOutsideRetention(evidence routingRecoveryEvidence, accepted time.Time) bool {
	return !accepted.Before(evidence.windowStart) && accepted.Before(evidence.start)
}

func (s *PgStore) DueReleaseEventRoutingReceiptWatches(ctx context.Context, limit int) ([]string, error) {
	rows, err := sqlc.New().DueReleaseEventRoutingReceiptWatches(ctx, s.pool, int32(limit))
	return pgUUIDStrings(rows), err
}

func (s *PgStore) ListReleaseEventRoutingReceiptWatches(ctx context.Context, account, app, deployment string, limit int) ([]api.ReleaseEventRoutingReceiptWatch, error) {
	rows, err := sqlc.New().ListReleaseEventRoutingReceiptWatches(ctx, s.pool, sqlc.ListReleaseEventRoutingReceiptWatchesParams{
		AccountID: mustPgUUID(account), AppID: mustPgUUID(app), DeploymentID: mustPgUUID(deployment), PageLimit: int32(limit),
	})
	if err != nil {
		return nil, err
	}
	out := make([]api.ReleaseEventRoutingReceiptWatch, 0, len(rows))
	for _, watch := range rows {
		out = append(out, routingReceiptWatchResponse(watch, deployment))
	}
	return out, nil
}

func (s *PgStore) SampleReleaseEventRoutingReceiptWatch(ctx context.Context, id string) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := sqlc.New()
	watch, err := q.LockDueReleaseEventRoutingReceiptWatch(ctx, tx, mustPgUUID(id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	status, notify, err := observeRoutingReceiptWatch(ctx, q, tx, watch)
	if err != nil {
		return err
	}
	if status == api.ReleaseEventRoutingReceiptWatching {
		err = q.DeferReleaseEventRoutingReceiptWatch(ctx, tx, sqlc.DeferReleaseEventRoutingReceiptWatchParams{
			ID: watch.ID, DelaySeconds: api.PostReleaseWatchCheckIntervalSeconds,
		})
	} else {
		err = finishRoutingReceiptWatch(ctx, q, tx, watch, status, notify)
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func observeRoutingReceiptWatch(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, watch sqlc.LockDueReleaseEventRoutingReceiptWatchRow) (status string, notify bool, err error) {
	if watch.AccountID != watch.PublisherAccountID || watch.PublisherStatus == "deleted" {
		return api.ReleaseEventRoutingReceiptUnavailable, false, nil
	}
	params := sqlc.ReadReleaseEventRoutingRecoveryScopeParams{
		AccountID: watch.AccountID, AppID: watch.AppID, DeploymentID: watch.DeploymentID, IncidentID: watch.IncidentID,
	}
	scope, err := q.ReadReleaseEventRoutingRecoveryScope(ctx, tx, params)
	if errors.Is(err, pgx.ErrNoRows) {
		return api.ReleaseEventRoutingReceiptUnavailable, false, nil
	}
	if err != nil {
		return "", false, err
	}
	evidence, err := readRoutingRecoveryEvidence(ctx, q, tx, params)
	if err != nil {
		return "", false, err
	}
	accepted := watch.AcceptedAt.Time
	if routingReceiptOutsideRetention(evidence, accepted) {
		return api.ReleaseEventRoutingReceiptExpired, true, nil
	}
	row, err := findRoutingRecoveryReceipt(ctx, q, tx, scope, evidence, watch.EventSource, watch.EventID)
	if errors.Is(err, ErrNotFound) {
		return api.ReleaseEventRoutingReceiptUnavailable, true, nil
	}
	if err != nil {
		return "", false, err
	}
	if row.ID != watch.OutboxID || !accepted.Equal(row.CreatedAt.Time) {
		return api.ReleaseEventRoutingReceiptUnavailable, true, nil
	}
	result, err := recheckRoutingRecoveryReceipt(ctx, q, tx, params, scope, evidence, row)
	if err != nil {
		return "", false, err
	}
	switch {
	case result.Status == api.ReleaseEventRoutingReceiptVerified:
		return api.ReleaseEventRoutingReceiptVerified, true, nil
	case result.Recovery != nil:
		return api.ReleaseEventRoutingReceiptEligible, true, nil
	default:
		return api.ReleaseEventRoutingReceiptWatching, false, nil
	}
}

func finishRoutingReceiptWatch(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, watch sqlc.LockDueReleaseEventRoutingReceiptWatchRow, status string, notify bool) error {
	finished, err := q.FinishReleaseEventRoutingReceiptWatch(ctx, tx, sqlc.FinishReleaseEventRoutingReceiptWatchParams{ID: watch.ID, Status: status})
	if err != nil || !notify {
		return err
	}
	body, err := json.Marshal(routingReceiptWatchResponse(finished, uuidString(watch.DeploymentID)))
	if err != nil {
		return err
	}
	return q.EnqueueAppWebhookNotification(ctx, tx, sqlc.EnqueueAppWebhookNotificationParams{
		AccountID: uuidString(watch.AccountID), AppID: uuidString(watch.AppID), SourceID: uuidString(watch.ID),
		Event: api.ReleaseEventRoutingReceiptUpdatedWebhook, Payload: body,
	})
}
