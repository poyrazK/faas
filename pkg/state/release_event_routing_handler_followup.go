package state

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var ErrReleaseEventRoutingHandlerFollowupTarget = errors.New("state: the reviewed subscriber release is no longer serving")

func (s *PgStore) PreviewReleaseEventRoutingHandlerFollowup(ctx context.Context, account, app, deployment, incident, batch, selection string) (api.ReleaseEventRoutingHandlerFollowupPreview, error) {
	var out api.ReleaseEventRoutingHandlerFollowupPreview
	batchID, selectionID := mustPgUUID(batch), mustPgUUID(selection)
	if !batchID.Valid || !selectionID.Valid {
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
	rows, err := readRoutingHandlerRetrySelectionRows(ctx, q, tx, scope, batchID, selectionID, pgtype.Int4{})
	if err != nil {
		return out, err
	}
	window, err := q.ReadReleaseEventRoutingHandlerFollowupWindow(ctx, tx, scope.SubscriberAppID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	if window.Valid {
		target, err := routingHandlerFollowupTarget(ctx, q, tx, scope.SubscriberAppID, window)
		if err != nil && !errors.Is(err, ErrReleaseEventRoutingHandlerFollowupTarget) {
			return out, err
		}
		if err == nil {
			out.TargetWindowID, out.TargetDeploymentID = uuidString(window), uuidString(target)
		}
	}
	receipts, err := readRoutingHandlerFollowupReceipts(ctx, q, tx, scope, batchID)
	if err != nil {
		return out, err
	}
	out.Items = make([]api.ReleaseEventRoutingHandlerFollowupPreviewItem, 0, len(rows))
	for _, row := range rows {
		source, eligible := routingHandlerFollowupSource(row)
		result := api.ReleaseEventRoutingHandlerFollowupPreviewItem{
			Position: int(row.Position) + 1, ReplayInvocationID: uuidString(row.ReplayInvocationID),
		}
		switch {
		case !eligible:
			result.Reason = "outcome_not_retryable"
		case routingHandlerFollowupOutboxID(receipts, source) == 0:
			result.Reason = "receipt_unavailable"
		case out.TargetWindowID == "":
			result.Reason = "target_unavailable"
		default:
			result.Reason, err = previewRoutingHandlerFollowupItem(ctx, q, tx, scope, source, window)
			if err != nil {
				return out, err
			}
		}
		result.Eligible = result.Reason == ""
		out.Items = append(out.Items, result)
	}
	return out, tx.Commit(ctx)
}

func readRoutingHandlerFollowupReceipts(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, scope sqlc.ReadReleaseEventRoutingRecoveryScopeRow,
	batchID pgtype.UUID,
) (map[int32]sqlc.ReadReleaseEventRoutingHandlerFollowupReceiptsRow, error) {
	receipts, err := q.ReadReleaseEventRoutingHandlerFollowupReceipts(ctx, tx, sqlc.ReadReleaseEventRoutingHandlerFollowupReceiptsParams{
		AccountID: scope.AccountID, SubscriberID: scope.SubscriberAppID, IncidentID: scope.IncidentID, BatchID: batchID,
	})
	if err != nil {
		return nil, err
	}
	byPosition := make(map[int32]sqlc.ReadReleaseEventRoutingHandlerFollowupReceiptsRow, len(receipts))
	for _, receipt := range receipts {
		byPosition[receipt.Position] = receipt
	}
	return byPosition, nil
}

func routingHandlerFollowupOutboxID(receipts map[int32]sqlc.ReadReleaseEventRoutingHandlerFollowupReceiptsRow, source routingHandlerRetryItem) int64 {
	receipt, retained := receipts[source.Position]
	if retained && receipt.RoutingGeneration == source.RoutingGeneration && receipt.AcceptedAt.Time.Equal(source.AcceptedAt) {
		return receipt.OutboxID
	}
	return 0
}

func previewRoutingHandlerFollowupItem(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, scope sqlc.ReadReleaseEventRoutingRecoveryScopeRow, source routingHandlerRetryItem, window pgtype.UUID) (string, error) {
	row, err := q.ReadReleaseEventRoutingHandlerFollowupSource(ctx, tx, sqlc.ReadReleaseEventRoutingHandlerFollowupSourceParams{
		ID: mustPgUUID(source.InvocationID), AccountID: scope.AccountID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "replay_unavailable", nil
	}
	if err != nil {
		return "", err
	}
	parent, err := invocationFromSQL(row)
	if err != nil {
		return "", err
	}
	if !matchesRoutingHandlerFollowupSource(parent, scope, source) {
		return "replay_unavailable", nil
	}
	_, err = existingRoutingHandlerFollowupChild(ctx, q, tx, parent, window)
	switch {
	case errors.Is(err, ErrConflict):
		return "already_replayed", nil
	case errors.Is(err, ErrNotFound):
		return "", nil
	default:
		return "", err
	}
}

func (s *PgStore) CreateReleaseEventRoutingHandlerFollowup(ctx context.Context, account, app, deployment, incident, batch, selection string,
	request api.ReleaseEventRoutingHandlerFollowupRequest, authorization RoutingRecoveryRetryAuthorization,
) (api.ReleaseEventRoutingHandlerRetrySelection, bool, error) {
	var out api.ReleaseEventRoutingHandlerRetrySelection
	batchID, parentID := mustPgUUID(batch), mustPgUUID(selection)
	key, window := mustPgUUID(request.IdempotencyKey), mustPgUUID(request.TargetWindowID)
	if !batchID.Valid || !parentID.Valid {
		return out, false, ErrNotFound
	}
	if !key.Valid || key.Bytes == uuid.Nil || !window.Valid || len(request.Positions) == 0 || len(request.Positions) > api.ReleaseEventRoutingRetryBatchMaxItems {
		return out, false, ErrReleaseEventRecoveryQuery
	}
	positions := slices.Clone(request.Positions)
	slices.Sort(positions)
	if positions[0] < 1 || positions[len(positions)-1] > api.ReleaseEventRoutingRetryBatchMaxItems || len(slices.Compact(positions)) != len(positions) {
		return out, false, ErrReleaseEventRecoveryQuery
	}
	signatureInput, err := json.Marshal(struct {
		Parent          string
		Window          string
		Items           []int
		ProtectReceipts bool `json:",omitempty"`
	}{uuidString(parentID), uuidString(window), positions, request.ProtectReceipts})
	if err != nil {
		return out, false, err
	}
	access, err := json.Marshal(authorization)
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
	id, created, err := insertRoutingHandlerRetrySelection(ctx, q, tx, sqlc.InsertReleaseEventRoutingHandlerRetrySelectionParams{
		ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, BatchID: batchID, IncidentID: scope.IncidentID,
		AccountID: scope.AccountID, ActorAccountID: mustPgUUID(authorization.Actor.AccountID),
		IdempotencyKey: key, SelectionSha256: fmt.Sprintf("%x", sha256.Sum256(signatureInput)), ConfirmedAccess: access,
		ParentSelectionID: parentID, TargetWindowID: window,
	})
	if err != nil {
		return out, false, err
	}
	if created {
		if err := saveRoutingHandlerFollowup(ctx, q, tx, scope, batchID, parentID, id, window, positions, request.ProtectReceipts); err != nil {
			return out, false, err
		}
	}
	out, err = readRoutingHandlerRetrySelection(ctx, q, tx, scope, batchID, id, time.Now().UTC())
	if err != nil {
		return out, false, err
	}
	return out, created, tx.Commit(ctx)
}

func saveRoutingHandlerFollowup(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, scope sqlc.ReadReleaseEventRoutingRecoveryScopeRow,
	batchID, parentID, id, window pgtype.UUID, positions []int, protectReceipts bool,
) error {
	rows, err := readRoutingHandlerRetrySelectionRows(ctx, q, tx, scope, batchID, parentID, pgtype.Int4{})
	if err != nil {
		return err
	}
	type itemInput struct {
		routingHandlerRetryItem
		ProtectedOutboxID int64 `json:"protected_outbox_id,omitempty"`
	}
	items := make([]itemInput, 0, len(positions))
	for _, row := range rows {
		if _, requested := slices.BinarySearch(positions, int(row.Position)+1); !requested {
			continue
		}
		source, eligible := routingHandlerFollowupSource(row)
		if !eligible {
			return ErrReleaseEventRecoveryQuery
		}
		items = append(items, itemInput{routingHandlerRetryItem: source})
	}
	if len(items) != len(positions) {
		return ErrReleaseEventRecoveryQuery
	}
	target, err := routingHandlerFollowupTarget(ctx, q, tx, scope.SubscriberAppID, window)
	if err != nil {
		return err
	}
	var protectionUntil pgtype.Timestamptz
	if protectReceipts {
		// Take the pruner's account lock before reading which receipts still exist.
		if err := q.EventReplayBackfillLockAccountRange(ctx, tx, scope.AccountID); err != nil {
			return err
		}
		receipts, err := readRoutingHandlerFollowupReceipts(ctx, q, tx, scope, batchID)
		if err != nil {
			return err
		}
		for i := range items {
			items[i].ProtectedOutboxID = routingHandlerFollowupOutboxID(receipts, items[i].routingHandlerRetryItem)
			if items[i].ProtectedOutboxID != 0 && !protectionUntil.Valid {
				protectionUntil = pgtypeFromTime(time.Now().UTC().Add(api.EventRecoveryJobLifetime))
			}
		}
	}
	if err := q.SetReleaseEventRoutingHandlerFollowupTarget(ctx, tx, sqlc.SetReleaseEventRoutingHandlerFollowupTargetParams{
		SelectionID: id, TargetDeploymentID: target, ReceiptProtectionUntil: protectionUntil,
	}); err != nil {
		return err
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		return err
	}
	return saveRoutingHandlerRetrySelectionItems(ctx, q, tx, id, scope.PublisherOrgID, encoded, true)
}

func routingHandlerFollowupSource(row sqlc.ReadReleaseEventRoutingHandlerRetrySelectionsRow) (routingHandlerRetryItem, bool) {
	eligible := row.RecordedAt.Valid && row.ReplayInvocationID.Valid && row.ReplayCreatedAt.Valid &&
		(row.TerminalState == "failed" || row.TerminalState == "dead_lettered")
	return routingHandlerRetryItem{
		Position: row.Position, AcceptedAt: timeFromPgtype(row.AcceptedAt).UTC(), RoutingGeneration: row.RoutingGeneration,
		InvocationID: uuidString(row.ReplayInvocationID), InvocationCreatedAt: timeFromPgtype(row.ReplayCreatedAt).UTC(),
		ReplayGeneration: row.LinkedReplayGeneration,
	}, eligible
}

func routingHandlerFollowupTarget(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, subscriber, window pgtype.UUID) (pgtype.UUID, error) {
	target, err := q.ReleaseEventExecutionRecoveryServing(ctx, tx, sqlc.ReleaseEventExecutionRecoveryServingParams{WindowID: window, AppID: subscriber})
	if errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, ErrReleaseEventRoutingHandlerFollowupTarget
	}
	return target.ID, err
}

func matchesRoutingHandlerFollowupSource(parent Invocation, scope sqlc.ReadReleaseEventRoutingRecoveryScopeRow, source routingHandlerRetryItem) bool {
	return parent.AppID == uuidString(scope.SubscriberAppID) && parent.Source == InvocationReplay && plainReplayAllowed(parent) &&
		(parent.Outcome == nil || *parent.Outcome != OutcomeUncertain) &&
		parent.CreatedAt.Equal(source.InvocationCreatedAt) && parent.ReplayGeneration == source.ReplayGeneration
}

func existingRoutingHandlerFollowupChild(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, parent Invocation, window pgtype.UUID) (Invocation, error) {
	child, err := existingPgPlainReplay(ctx, tx, parent)
	if err != nil {
		return child, err
	}
	authority, err := q.ReadInvocationDispatchAuthority(ctx, tx, mustPgUUID(child.ID))
	if err != nil {
		return child, err
	}
	if authority.RestoredWindowID != window || authority.ReplayGeneration != child.ReplayGeneration {
		return child, ErrConflict
	}
	return child, nil
}

func retryRoutingHandlerFollowupTx(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, scope sqlc.ReadReleaseEventRoutingRecoveryScopeRow,
	item sqlc.ClaimReleaseEventRoutingHandlerRetrySelectionItemRow, source routingHandlerRetryItem,
) (pgtype.UUID, bool, error) {
	var noID pgtype.UUID
	// Traffic publication holds the same app row exclusively. The execution
	// guard also uses this exact window again before dispatch.
	if _, err := q.EventRoutingLockApp(ctx, tx, sqlc.EventRoutingLockAppParams{AppID: scope.SubscriberAppID, AccountID: scope.AccountID}); err != nil {
		return noID, false, mapErr(err)
	}
	target, err := routingHandlerFollowupTarget(ctx, q, tx, scope.SubscriberAppID, item.TargetWindowID)
	if err != nil {
		return noID, false, err
	}
	if target != item.TargetDeploymentID {
		return noID, false, ErrReleaseEventRoutingHandlerFollowupTarget
	}
	rows, err := readRoutingHandlerRetrySelectionRows(ctx, q, tx, scope, item.BatchID, item.ParentSelectionID, pgtype.Int4{Int32: item.Position, Valid: true})
	if err != nil {
		return noID, false, err
	}
	expected, eligible := routingHandlerFollowupSource(rows[0])
	if !eligible || expected != source {
		return noID, false, ErrConflict
	}
	invocation, err := q.PlainReplayParent(ctx, tx, sqlc.PlainReplayParentParams{ID: mustPgUUID(source.InvocationID), AccountID: scope.AccountID})
	if err != nil {
		return noID, false, mapErr(err)
	}
	parent, err := invocationFromSQL(invocation)
	if err != nil {
		return noID, false, err
	}
	if !matchesRoutingHandlerFollowupSource(parent, scope, source) {
		return noID, false, ErrConflict
	}
	if _, err := q.LockReleaseEventRoutingRetryBatchHandlerReceipt(ctx, tx, sqlc.LockReleaseEventRoutingRetryBatchHandlerReceiptParams{
		BatchID: item.BatchID, IncidentID: scope.IncidentID, Position: source.Position, AccountID: scope.AccountID,
		SubscriberID: scope.SubscriberAppID, PublisherOrgID: scope.PublisherOrgID,
		AcceptedAt: item.AcceptedAt, RoutingGeneration: item.RoutingGeneration,
	}); err != nil {
		return noID, false, mapErr(err)
	}
	child, err := existingRoutingHandlerFollowupChild(ctx, q, tx, parent, item.TargetWindowID)
	created := errors.Is(err, ErrNotFound)
	if created {
		options, _ := executionRecoveryOptions(parent, time.Now().UTC())
		child, err = replayPlainInvocationTx(ctx, tx, parent, options)
		if err == nil {
			err = q.GuardReleaseEventExecutionReplay(ctx, tx, sqlc.GuardReleaseEventExecutionReplayParams{
				InvocationID: mustPgUUID(child.ID), ReplayGeneration: child.ReplayGeneration, WindowID: item.TargetWindowID,
			})
		}
	}
	if err != nil {
		return noID, false, err
	}
	childID, createdAt := mustPgUUID(child.ID), pgtypeFromTime(child.CreatedAt)
	linked, err := q.LinkReleaseEventRoutingHandlerFollowupReplay(ctx, tx, sqlc.LinkReleaseEventRoutingHandlerFollowupReplayParams{
		SelectionID: item.SelectionID, Position: item.Position, InvocationID: childID,
		InvocationCreatedAt: createdAt, ReplayGeneration: child.ReplayGeneration,
	})
	if err != nil {
		return noID, false, err
	}
	if linked != 1 {
		return noID, false, ErrConflict
	}
	err = q.CaptureReleaseEventRoutingHandlerFollowupReplay(ctx, tx, sqlc.CaptureReleaseEventRoutingHandlerFollowupReplayParams{
		InvocationID: childID, InvocationCreatedAt: createdAt,
	})
	return childID, created, err
}
