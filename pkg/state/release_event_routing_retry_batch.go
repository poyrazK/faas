package state

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const routingRetryBatchPageSize = 20

var ErrReleaseEventRoutingRetryBatchKeyConflict = errors.New("this retry batch key already belongs to a different selection")

type routingRetryBatchSelectionItem struct {
	Position   int       `json:"position"`
	JobID      string    `json:"job_id"`
	OutboxID   int64     `json:"outbox_id"`
	Generation int64     `json:"generation"`
	AcceptedAt time.Time `json:"accepted_at"`
}

func encodeRoutingRetryBatchSelection(scope sqlc.ReadReleaseEventRoutingRecoveryScopeParams, items []api.ReleaseEventRoutingRecoveryRetryRequest) ([]byte, error) {
	if len(items) < 1 || len(items) > api.ReleaseEventRoutingRetryBatchMaxItems {
		return nil, ErrReleaseEventRecoveryQuery
	}
	selection := make([]routingRetryBatchSelectionItem, len(items))
	seen := make(map[routingRecoveryStatusItemKey]bool, len(items))
	for i, item := range items {
		jobID, retry, err := parseRoutingRecoveryRetry(scope, item)
		if err != nil || retry.acceptedAt.Nanosecond()%1000 != 0 {
			return nil, ErrReleaseEventRecoveryQuery
		}
		key := routingRecoveryStatusItemKey{jobID: jobID, outboxID: retry.outboxID}
		if seen[key] {
			return nil, ErrReleaseEventRecoveryQuery
		}
		seen[key] = true
		selection[i] = routingRetryBatchSelectionItem{
			Position: i, JobID: uuidString(jobID), OutboxID: retry.outboxID, Generation: retry.generation, AcceptedAt: retry.acceptedAt.UTC(),
		}
	}
	return json.Marshal(selection)
}

func (s *PgStore) CreateReleaseEventRoutingRetryBatch(ctx context.Context, account, app, deployment, incident string,
	request api.ReleaseEventRoutingRetryBatchRequest, authorization RoutingRecoveryRetryAuthorization,
) (api.ReleaseEventRoutingRetryBatch, bool, error) {
	var out api.ReleaseEventRoutingRetryBatch
	key := mustPgUUID(request.IdempotencyKey)
	if !key.Valid || key.Bytes == uuid.Nil {
		return out, false, ErrReleaseEventRecoveryQuery
	}
	scopeParams := routingRecoveryScopeParams(account, app, deployment, incident)
	selection, err := encodeRoutingRetryBatchSelection(scopeParams, request.Items)
	if err != nil {
		return out, false, err
	}
	signature := fmt.Sprintf("%x", sha256.Sum256(selection))
	confirmedAccess, err := json.Marshal(authorization)
	if err != nil {
		return out, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, api.EventReplayBackfillRequestTimeout)
	defer cancel()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return out, false, err
	}
	defer rollbackOrgAccess(ctx, tx)
	q := sqlc.New()
	if err := checkRoutingRetryAuthorization(ctx, q, tx, authorization, scopeParams.AccountID); err != nil {
		return out, false, err
	}
	scope, err := q.ReadReleaseEventRoutingRecoveryScope(ctx, tx, scopeParams)
	if err != nil {
		return out, false, mapErr(err)
	}
	if scope.PublisherOrgID != mustPgUUID(authorization.AppOrgID) {
		return out, false, ErrOrgAccessRevoked
	}
	actorID := mustPgUUID(authorization.Actor.AccountID)
	batchID, err := q.InsertReleaseEventRoutingRetryBatch(ctx, tx, sqlc.InsertReleaseEventRoutingRetryBatchParams{
		ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, IncidentID: scope.IncidentID, ActorAccountID: actorID,
		IdempotencyKey: key, SelectionSha256: signature, ConfirmedAccess: confirmedAccess,
	})
	created := err == nil
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		existing, err := q.FindReleaseEventRoutingRetryBatchSubmission(ctx, tx, sqlc.FindReleaseEventRoutingRetryBatchSubmissionParams{
			IncidentID: scope.IncidentID, ActorAccountID: actorID, IdempotencyKey: key,
		})
		if err != nil {
			return out, false, mapErr(err)
		}
		if existing.SelectionSha256 != signature {
			return out, false, ErrReleaseEventRoutingRetryBatchKeyConflict
		}
		batchID = existing.ID
	case err != nil:
		return out, false, err
	default:
		if err := q.InsertReleaseEventRoutingRetryBatchItems(ctx, tx, sqlc.InsertReleaseEventRoutingRetryBatchItemsParams{
			BatchID: batchID, Selection: selection,
		}); err != nil {
			return out, false, err
		}
		if err := q.ScheduleReleaseEventRoutingRetryBatchNotice(ctx, tx, sqlc.ScheduleReleaseEventRoutingRetryBatchNoticeParams{
			BatchID: batchID, AccountID: scope.AccountID, PublisherOrgID: scope.PublisherOrgID,
		}); err != nil {
			return out, false, err
		}
	}
	out, err = readRoutingRetryBatch(ctx, q, tx, scope.IncidentID, batchID)
	if err != nil {
		return out, false, err
	}
	return out, created, tx.Commit(ctx)
}

func (s *PgStore) ListReleaseEventRoutingRetryBatches(ctx context.Context, account, app, deployment, incident, after string) (api.ReleaseEventRoutingRetryBatchPage, error) {
	var out api.ReleaseEventRoutingRetryBatchPage
	afterID := mustPgUUID(after)
	if after != "" && !afterID.Valid {
		return out, ErrReleaseEventRecoveryQuery
	}
	ctx, cancel := context.WithTimeout(ctx, api.EventReplayPreviewReadTimeout)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return out, err
	}
	defer rollbackOrgAccess(ctx, tx)
	q := sqlc.New()
	scope, err := q.ReadReleaseEventRoutingRecoveryScope(ctx, tx, routingRecoveryScopeParams(account, app, deployment, incident))
	if err != nil {
		return out, mapErr(err)
	}
	rows, err := q.ListReleaseEventRoutingRetryBatches(ctx, tx, sqlc.ListReleaseEventRoutingRetryBatchesParams{
		IncidentID: scope.IncidentID, AfterID: afterID, PageLimit: routingRetryBatchPageSize + 1,
	})
	if err != nil {
		return out, err
	}
	if len(rows) > routingRetryBatchPageSize {
		rows = rows[:routingRetryBatchPageSize]
		out.NextCursor = uuidString(rows[len(rows)-1].ID)
	}
	out.Batches = make([]api.ReleaseEventRoutingRetryBatchSummary, len(rows))
	for i, row := range rows {
		out.Batches[i] = routingRetryBatchSummary(row)
	}
	return out, tx.Commit(ctx)
}

func (s *PgStore) ReadReleaseEventRoutingRetryBatch(ctx context.Context, account, app, deployment, incident, batch string) (api.ReleaseEventRoutingRetryBatch, error) {
	var out api.ReleaseEventRoutingRetryBatch
	batchID := mustPgUUID(batch)
	if !batchID.Valid {
		return out, ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, api.EventReplayPreviewReadTimeout)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return out, err
	}
	defer rollbackOrgAccess(ctx, tx)
	q := sqlc.New()
	scope, err := q.ReadReleaseEventRoutingRecoveryScope(ctx, tx, routingRecoveryScopeParams(account, app, deployment, incident))
	if err != nil {
		return out, mapErr(err)
	}
	out, err = readRoutingRetryBatch(ctx, q, tx, scope.IncidentID, batchID)
	if err != nil {
		return out, err
	}
	latest, err := readRoutingHandlerRetrySelection(ctx, q, tx, scope, batchID, pgtype.UUID{}, time.Now().UTC())
	if err == nil {
		out.LatestHandlerRetry = &latest
	} else if !errors.Is(err, ErrNotFound) {
		return out, err
	}
	return out, tx.Commit(ctx)
}

func (s *PgStore) CancelReleaseEventRoutingRetryBatch(ctx context.Context, account, app, deployment, incident, batch string,
	authorization RoutingRecoveryRetryAuthorization,
) (api.ReleaseEventRoutingRetryBatch, bool, error) {
	var out api.ReleaseEventRoutingRetryBatch
	batchID := mustPgUUID(batch)
	if !batchID.Valid {
		return out, false, ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, api.EventReplayBackfillRequestTimeout)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return out, false, err
	}
	defer rollbackOrgAccess(ctx, tx)
	q := sqlc.New()
	scope, err := q.ReadReleaseEventRoutingRecoveryScope(ctx, tx, routingRecoveryScopeParams(account, app, deployment, incident))
	if err != nil {
		return out, false, mapErr(err)
	}
	if scope.PublisherOrgID != mustPgUUID(authorization.AppOrgID) {
		return out, false, ErrOrgAccessRevoked
	}
	if err := checkRoutingRetryAuthorization(ctx, q, tx, authorization, scope.AccountID); err != nil {
		return out, false, err
	}
	if _, err := q.LockReleaseEventRoutingRetryBatchForCancellation(ctx, tx, sqlc.LockReleaseEventRoutingRetryBatchForCancellationParams{
		IncidentID: scope.IncidentID, BatchID: batchID,
	}); err != nil {
		return out, false, mapErr(err)
	}
	// The worker holds the item row lock through requeue and outcome update.
	// At read committed, the UPDATE rechecks the state after any worker commits.
	changed, err := q.CancelRemainingReleaseEventRoutingRetryBatchItems(ctx, tx, batchID)
	if err != nil {
		return out, false, err
	}
	if changed > 0 {
		if err := q.RecordReleaseEventRoutingRetryBatchCancellation(ctx, tx, sqlc.RecordReleaseEventRoutingRetryBatchCancellationParams{
			BatchID: batchID, ActorAccountID: mustPgUUID(authorization.Actor.AccountID),
		}); err != nil {
			return out, false, err
		}
	}
	out, err = readRoutingRetryBatch(ctx, q, tx, scope.IncidentID, batchID)
	if err != nil {
		return out, false, err
	}
	return out, changed > 0, tx.Commit(ctx)
}

func readRoutingRetryBatch(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, incidentID, batchID pgtype.UUID) (api.ReleaseEventRoutingRetryBatch, error) {
	var out api.ReleaseEventRoutingRetryBatch
	rows, err := q.ListReleaseEventRoutingRetryBatchItems(ctx, tx, sqlc.ListReleaseEventRoutingRetryBatchItemsParams{
		IncidentID: incidentID, BatchID: batchID,
	})
	if err != nil {
		return out, err
	}
	if len(rows) == 0 {
		return out, ErrNotFound
	}
	out.Batch = api.ReleaseEventRoutingRetryBatchSummary{
		BatchID: uuidString(batchID), CreatedAt: timeFromPgtype(rows[0].CreatedAt), ItemCount: len(rows),
	}
	out.Items = make([]api.ReleaseEventRoutingRetryBatchItem, len(rows))
	var cancelledCount int
	now := time.Now().UTC()
	for i, row := range rows {
		jobID := uuidString(row.JobID)
		item := api.ReleaseEventRoutingRetryBatchItem{
			JobID: jobID, AcceptanceID: strconv.FormatInt(row.OutboxID, 10), Generation: strconv.FormatInt(row.Generation, 10),
			AcceptedAt: timeFromPgtype(row.AcceptedAt), State: row.State, CancelledByOperator: row.Reason == "cancelled_by_operator",
		}
		if !item.CancelledByOperator {
			item.Reason = row.Reason
		}
		if row.EventID.Valid {
			item.EventSource, item.EventID = row.EventSource.String, row.EventID.String
			item.ItemURL = api.EventReplayBackfillItemURL(jobID, row.OutboxID)
		}
		switch item.State {
		case "pending":
			out.Batch.PendingCount++
		case "waiting":
			out.Batch.WaitingCount++
		case "queued":
			out.Batch.QueuedCount++
			item.Delivery = routingRetryBatchDelivery(row, now)
		case "stopped":
			out.Batch.StoppedCount++
			if item.CancelledByOperator {
				cancelledCount++
			}
		}
		out.Items[i] = item
	}
	out.Batch.Cancellation = routingRetryBatchCancellation(rows[0].CancelledAt, rows[0].CancelledByAccountID, cancelledCount)
	return out, nil
}

func routingRetryBatchDelivery(row sqlc.ListReleaseEventRoutingRetryBatchItemsRow, now time.Time) *api.ReleaseEventRoutingRetryBatchDelivery {
	delivery := &api.ReleaseEventRoutingRetryBatchDelivery{Status: api.ReleaseEventRoutingRecoveryUnknown}
	if !row.RoutingGeneration.Valid {
		return delivery
	}
	delivery.RoutingGeneration = strconv.FormatInt(row.RoutingGeneration.Int64, 10)
	switch row.DeliveryRoutingState {
	case "pending":
		if row.LiveRoutingState == "pending" || row.LiveRoutingState == "processing" {
			delivery.Status, delivery.RoutingState = api.ReleaseEventRoutingRecoveryRoutingPending, row.LiveRoutingState
		}
	case "failed", "filtered", "cancelled":
		delivery.Status, delivery.RoutingState = api.ReleaseEventRoutingRecoveryRoutingTerminal, row.DeliveryRoutingState
		delivery.RoutingReason = eventHistoryText(row.DeliveryRoutingReason, api.EventRoutingHistoryCodeMaxBytes)
	case "enqueued":
		delivery.RoutingState = row.DeliveryRoutingState
		execution := releaseEventRecoveryExecution(sqlc.ReleaseEventRecoveryExecutionsRow{
			TerminalState: row.TerminalState, TerminalAttempts: row.TerminalAttempts, CompletedAt: row.CompletedAt, RecordedAt: row.RecordedAt,
			InvocationState: row.InvocationState, InvocationOutcome: row.InvocationOutcome,
			InvocationAttempts: row.InvocationAttempts, InvocationCompletedAt: row.InvocationCompletedAt,
		}, now)
		delivery.Execution = &execution
		switch execution.State {
		case "queued", "running", "retrying":
			delivery.Status = api.ReleaseEventRoutingRecoveryHandlerPending
		case "succeeded", "failed", "dead_lettered", "expired", "cancelled", "superseded":
			delivery.Status = api.ReleaseEventRoutingRecoveryHandlerTerminal
		}
		if row.CanRetryHandler {
			delivery.HandlerRetry = &api.ReleaseEventRoutingRetryBatchHandlerRequest{
				Position: int(row.Position) + 1, ExpectedAcceptedAt: timeFromPgtype(row.AcceptedAt),
				ExpectedRoutingGeneration: delivery.RoutingGeneration, ExpectedInvocationID: uuidString(row.InvocationID),
				ExpectedInvocationCreatedAt: timeFromPgtype(row.InvocationCreatedAt),
				ExpectedReplayGeneration:    strconv.FormatInt(row.ReplayGeneration.Int64, 10),
			}
		}
		if row.HandlerReplayID.Valid {
			delivery.HandlerReplay = &api.ReleaseEventRoutingRetryBatchHandlerReplay{
				InvocationID: uuidString(row.HandlerReplayID),
				Execution: releaseEventRecoveryExecution(sqlc.ReleaseEventRecoveryExecutionsRow{
					TerminalState: row.HandlerReplayTerminalState, TerminalAttempts: row.HandlerReplayTerminalAttempts,
					CompletedAt: row.HandlerReplayCompletedAt, RecordedAt: row.HandlerReplayRecordedAt,
					InvocationState: row.HandlerReplayState, InvocationOutcome: row.HandlerReplayOutcome,
					InvocationAttempts: row.HandlerReplayAttempts, InvocationCompletedAt: row.HandlerReplayLiveCompletedAt,
				}, now),
			}
		}
	}
	return delivery
}

func routingRetryBatchSummary(row sqlc.ListReleaseEventRoutingRetryBatchesRow) api.ReleaseEventRoutingRetryBatchSummary {
	return api.ReleaseEventRoutingRetryBatchSummary{
		BatchID: uuidString(row.ID), CreatedAt: timeFromPgtype(row.CreatedAt), ItemCount: int(row.ItemCount),
		PendingCount: int(row.PendingCount), WaitingCount: int(row.WaitingCount), QueuedCount: int(row.QueuedCount), StoppedCount: int(row.StoppedCount),
		Cancellation: routingRetryBatchCancellation(row.CancelledAt, row.CancelledByAccountID, int(row.CancelledCount)),
	}
}

func routingRetryBatchCancellation(at pgtype.Timestamptz, actor pgtype.UUID, count int) *api.ReleaseEventRoutingRetryBatchCancellation {
	if !at.Valid {
		return nil
	}
	return &api.ReleaseEventRoutingRetryBatchCancellation{ActorAccountID: uuidString(actor), CancelledAt: timeFromPgtype(at), CancelledCount: count}
}

type ReleaseEventRoutingRetryBatchWorkerStore interface {
	ProcessNextReleaseEventRoutingRetryBatchItem(context.Context, time.Time) (bool, error)
}

func (s *PgStore) ProcessNextReleaseEventRoutingRetryBatchItem(ctx context.Context, now time.Time) (bool, error) {
	return processRoutingRetryClaims(ctx, func(skip []string) (bool, error) { return s.processNextRoutingRetryBatchItem(ctx, now, skip) })
}

// processNextRoutingRetryBatchItem follows the routing retry worker locking
// scheme (see lockBeforeRoutingRetryItem): claim, grant, job, then item.
func (s *PgStore) processNextRoutingRetryBatchItem(ctx context.Context, now time.Time, skip []string) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer rollbackOrgAccess(ctx, tx)
	q := sqlc.New()
	if err := setRoutingRetryWorkerLockTimeout(ctx, q, tx); err != nil {
		return false, err
	}
	item, err := q.ClaimReleaseEventRoutingRetryBatchItem(ctx, tx, sqlc.ClaimReleaseEventRoutingRetryBatchItemParams{
		NowAt: pgtypeFromTime(now), ClaimWindow: api.RoutingRetryClaimWindow, SkipKeys: skip,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	attemptErr, err := lockBeforeRoutingRetryItem(ctx, tx, lockRoutingRetryGrantAndJob(ctx, q, item.ConfirmedAccess, item.AccountID, item.JobID, item.ClaimKey))
	if err != nil {
		return false, err
	}
	if errors.Is(attemptErr, errRoutingRetryTaken) {
		return false, attemptErr
	}
	// The batch's grant and the item's receipt never change after insert, so
	// only the item's state needs the recheck under its row lock.
	locked, err := q.LockReleaseEventRoutingRetryBatchItem(ctx, tx, sqlc.LockReleaseEventRoutingRetryBatchItemParams{
		BatchID: item.BatchID, Position: item.Position, NowAt: pgtypeFromTime(now),
	})
	if err != nil {
		return false, lockRoutingRetryItem(err, item.ClaimKey)
	}
	err = attemptErr
	if err == nil {
		err = s.applyConfirmedRoutingRetry(ctx, q, tx, item.JobID, item.ConfirmedAccess, routingRecoveryRetry{
			scope: sqlc.ReadReleaseEventRoutingRecoveryScopeParams{
				AccountID: item.AccountID, AppID: item.AppID, DeploymentID: item.DeploymentID, IncidentID: item.IncidentID,
			},
			outboxID: item.OutboxID, acceptedAt: timeFromPgtype(item.AcceptedAt), generation: item.Generation,
		})
	}
	status, reason, retryErr := deferredRoutingRetryOutcome(err)
	if retryErr != nil || routingRetryLockContended(err) {
		status = locked.State
	}
	next, attempts, retryErr := routingRetryNextAttempt(now, routingRetryAttempts{locked.FailedAttempts, locked.ContendedAttempts}, err, retryErr)
	if err := resetRoutingRetryWorkerLockTimeout(ctx, q, tx); err != nil {
		return false, err
	}
	if err := q.FinishReleaseEventRoutingRetryBatchItem(ctx, tx, sqlc.FinishReleaseEventRoutingRetryBatchItemParams{
		BatchID: item.BatchID, Position: item.Position, State: status, Reason: reason, NextAttemptAt: pgtypeFromTime(next),
		FailedAttempts: attempts.failed, ContendedAttempts: attempts.contended,
	}); err != nil {
		return false, err
	}
	if status == "queued" {
		if err := q.StartReleaseEventRoutingRetryBatchDelivery(ctx, tx, sqlc.StartReleaseEventRoutingRetryBatchDeliveryParams{
			BatchID: item.BatchID, Position: item.Position,
		}); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, retryErr
}
