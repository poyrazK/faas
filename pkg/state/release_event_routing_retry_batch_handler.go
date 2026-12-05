package state

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type routingHandlerRetryItem struct {
	Position            int32     `json:"position"`
	AcceptedAt          time.Time `json:"accepted_at"`
	RoutingGeneration   int64     `json:"routing_generation"`
	InvocationID        string    `json:"invocation_id"`
	InvocationCreatedAt time.Time `json:"invocation_created_at"`
	ReplayGeneration    int64     `json:"replay_generation"`
}

func parseRoutingHandlerRetryItem(request api.ReleaseEventRoutingRetryBatchHandlerRequest) (routingHandlerRetryItem, error) {
	invocationID := mustPgUUID(request.ExpectedInvocationID)
	routingGeneration, routingErr := strconv.ParseInt(request.ExpectedRoutingGeneration, 10, 64)
	replayGeneration, replayErr := strconv.ParseInt(request.ExpectedReplayGeneration, 10, 64)
	if request.Position < 1 || request.Position > api.ReleaseEventRoutingRetryBatchMaxItems || !invocationID.Valid ||
		routingErr != nil || routingGeneration < 1 || replayErr != nil || replayGeneration < 0 ||
		request.ExpectedAcceptedAt.IsZero() || request.ExpectedAcceptedAt.Nanosecond()%1000 != 0 ||
		request.ExpectedInvocationCreatedAt.IsZero() || request.ExpectedInvocationCreatedAt.Nanosecond()%1000 != 0 {
		return routingHandlerRetryItem{}, ErrReleaseEventRecoveryQuery
	}
	return routingHandlerRetryItem{
		Position: int32(request.Position - 1), AcceptedAt: request.ExpectedAcceptedAt.UTC(), RoutingGeneration: routingGeneration,
		InvocationID: uuidString(invocationID), InvocationCreatedAt: request.ExpectedInvocationCreatedAt.UTC(), ReplayGeneration: replayGeneration,
	}, nil
}

func (s *PgStore) RetryReleaseEventRoutingBatchHandler(ctx context.Context, account, app, deployment, incident, batch string,
	request api.ReleaseEventRoutingRetryBatchHandlerRequest, authorization RoutingRecoveryRetryAuthorization,
) (api.ReleaseEventRoutingRetryBatch, bool, error) {
	var out api.ReleaseEventRoutingRetryBatch
	batchID := mustPgUUID(batch)
	if !batchID.Valid {
		return out, false, ErrNotFound
	}
	item, err := parseRoutingHandlerRetryItem(request)
	if err != nil {
		return out, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, api.EventReplayBackfillRequestTimeout)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return out, false, err
	}
	defer rollbackOrgAccess(ctx, tx)
	q := sqlc.New()
	scope, err := authorizeRoutingHandlerRetry(ctx, q, tx, routingRecoveryScopeParams(account, app, deployment, incident), authorization)
	if err != nil {
		return out, false, err
	}
	_, linked, err := retryRoutingHandlerTx(ctx, q, tx, scope, batchID, item)
	if err != nil {
		return out, false, err
	}
	out, err = readRoutingRetryBatch(ctx, q, tx, scope.IncidentID, batchID)
	if err != nil {
		return out, false, err
	}
	return out, linked, tx.Commit(ctx)
}

func authorizeRoutingHandlerRetry(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, params sqlc.ReadReleaseEventRoutingRecoveryScopeParams,
	authorization RoutingRecoveryRetryAuthorization,
) (sqlc.ReadReleaseEventRoutingRecoveryScopeRow, error) {
	scope, err := q.ReadReleaseEventRoutingRecoveryScope(ctx, tx, params)
	if err != nil {
		return scope, mapErr(err)
	}
	if scope.PublisherOrgID != mustPgUUID(authorization.AppOrgID) {
		return scope, ErrOrgAccessRevoked
	}
	return scope, checkRoutingRetryAuthorization(ctx, q, tx, authorization, scope.AccountID)
}

func retryRoutingHandlerTx(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, scope sqlc.ReadReleaseEventRoutingRecoveryScopeRow,
	batchID pgtype.UUID, item routingHandlerRetryItem,
) (pgtype.UUID, bool, error) {
	var noID pgtype.UUID
	// Use the same parent lock as ordinary plain replay. Invocation transitions
	// also take this lock before saving batch outcomes.
	invocationID := mustPgUUID(item.InvocationID)
	row, err := q.PlainReplayParent(ctx, tx, sqlc.PlainReplayParentParams{ID: invocationID, AccountID: scope.AccountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return noID, false, ErrConflict
	}
	if err != nil {
		return noID, false, err
	}
	parent, err := invocationFromSQL(row)
	if err != nil {
		return noID, false, err
	}
	if row.AppID != scope.SubscriberAppID || !plainReplayAllowed(parent) || parent.Outcome != nil && *parent.Outcome == OutcomeUncertain ||
		!parent.CreatedAt.Equal(item.InvocationCreatedAt) || parent.ReplayGeneration != item.ReplayGeneration {
		return noID, false, ErrConflict
	}

	linked, err := q.LockReleaseEventRoutingRetryBatchHandlerReceipt(ctx, tx, sqlc.LockReleaseEventRoutingRetryBatchHandlerReceiptParams{
		BatchID: batchID, IncidentID: scope.IncidentID, Position: item.Position, AccountID: scope.AccountID,
		SubscriberID: scope.SubscriberAppID, PublisherOrgID: scope.PublisherOrgID,
		AcceptedAt: pgtypeFromTime(item.AcceptedAt), RoutingGeneration: item.RoutingGeneration,
		InvocationID: invocationID, InvocationCreatedAt: row.CreatedAt, ReplayGeneration: item.ReplayGeneration,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return noID, false, ErrConflict
	}
	if err != nil || linked.Valid {
		return linked, false, err
	}

	options, _ := executionRecoveryOptions(parent, time.Now().UTC())
	child, err := replayPlainInvocationTx(ctx, tx, parent, options)
	if err != nil {
		return noID, false, err
	}
	childID, childCreatedAt := mustPgUUID(child.ID), pgtypeFromTime(child.CreatedAt)
	inserted, err := q.LinkReleaseEventRoutingRetryBatchHandlerReplay(ctx, tx, sqlc.LinkReleaseEventRoutingRetryBatchHandlerReplayParams{
		BatchID: batchID, Position: item.Position, InvocationID: childID,
		InvocationCreatedAt: childCreatedAt, ReplayGeneration: child.ReplayGeneration,
	})
	if err != nil {
		return noID, false, err
	}
	if inserted != 1 {
		return noID, false, ErrConflict
	}
	// An ordinary replay may already have completed before it was linked.
	err = q.CaptureReleaseEventRoutingRetryBatchHandlerReplay(ctx, tx, sqlc.CaptureReleaseEventRoutingRetryBatchHandlerReplayParams{
		InvocationID: childID, InvocationCreatedAt: childCreatedAt,
	})
	return childID, err == nil, err
}
