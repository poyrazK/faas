package state

import (
	"cmp"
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
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func encodeRoutingHandlerRetrySelection(items []api.ReleaseEventRoutingRetryBatchHandlerRequest) ([]byte, error) {
	if len(items) < 1 || len(items) > api.ReleaseEventRoutingRetryBatchMaxItems {
		return nil, ErrReleaseEventRecoveryQuery
	}
	selection := make([]routingHandlerRetryItem, len(items))
	seen := make(map[int32]bool, len(items))
	for i, request := range items {
		item, err := parseRoutingHandlerRetryItem(request)
		if err != nil || seen[item.Position] {
			return nil, ErrReleaseEventRecoveryQuery
		}
		seen[item.Position] = true
		selection[i] = item
	}
	slices.SortFunc(selection, func(a, b routingHandlerRetryItem) int { return cmp.Compare(a.Position, b.Position) })
	return json.Marshal(selection)
}

func (s *PgStore) CreateReleaseEventRoutingHandlerRetrySelection(ctx context.Context, account, app, deployment, incident, batch string,
	request api.ReleaseEventRoutingHandlerRetrySelectionRequest, authorization RoutingRecoveryRetryAuthorization,
) (api.ReleaseEventRoutingHandlerRetrySelection, bool, error) {
	var out api.ReleaseEventRoutingHandlerRetrySelection
	batchID, key := mustPgUUID(batch), mustPgUUID(request.IdempotencyKey)
	if !batchID.Valid {
		return out, false, ErrNotFound
	}
	if !key.Valid || key.Bytes == uuid.Nil {
		return out, false, ErrReleaseEventRecoveryQuery
	}
	items, err := encodeRoutingHandlerRetrySelection(request.Items)
	if err != nil {
		return out, false, err
	}
	signature := fmt.Sprintf("%x", sha256.Sum256(items))
	access, err := json.Marshal(authorization)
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
	scope, err := authorizeRoutingHandlerRetry(ctx, q, tx, routingRecoveryScopeParams(account, app, deployment, incident), authorization)
	if err != nil {
		return out, false, err
	}
	id, created, err := insertRoutingHandlerRetrySelection(ctx, q, tx, sqlc.InsertReleaseEventRoutingHandlerRetrySelectionParams{
		ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, BatchID: batchID, IncidentID: scope.IncidentID,
		AccountID: scope.AccountID, ActorAccountID: mustPgUUID(authorization.Actor.AccountID),
		IdempotencyKey: key, SelectionSha256: signature, ConfirmedAccess: access,
	})
	if err != nil {
		return out, false, err
	}
	if created {
		if err := saveRoutingHandlerRetrySelectionItems(ctx, q, tx, id, scope.PublisherOrgID, items, false); err != nil {
			return out, false, err
		}
	}
	out, err = readRoutingHandlerRetrySelection(ctx, q, tx, scope, batchID, id, time.Now().UTC())
	if err != nil {
		return out, false, err
	}
	return out, created, tx.Commit(ctx)
}

func insertRoutingHandlerRetrySelection(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, params sqlc.InsertReleaseEventRoutingHandlerRetrySelectionParams) (pgtype.UUID, bool, error) {
	id, err := q.InsertReleaseEventRoutingHandlerRetrySelection(ctx, tx, params)
	if !errors.Is(err, pgx.ErrNoRows) {
		return id, err == nil, err
	}
	existing, err := q.FindReleaseEventRoutingHandlerRetrySelection(ctx, tx, sqlc.FindReleaseEventRoutingHandlerRetrySelectionParams{
		BatchID: params.BatchID, AccountID: params.AccountID, ActorAccountID: params.ActorAccountID, IdempotencyKey: params.IdempotencyKey,
	})
	if err != nil {
		return id, false, mapErr(err)
	}
	if existing.SelectionSha256 != params.SelectionSha256 {
		return id, false, ErrReleaseEventRoutingRetryBatchKeyConflict
	}
	return existing.ID, false, nil
}

func saveRoutingHandlerRetrySelectionItems(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, id, publisherOrg pgtype.UUID, items []byte, followup bool) error {
	if err := q.InsertReleaseEventRoutingHandlerRetrySelectionItems(ctx, tx, sqlc.InsertReleaseEventRoutingHandlerRetrySelectionItemsParams{
		SelectionID: id, Items: items, Followup: followup,
	}); err != nil {
		return err
	}
	return q.ScheduleReleaseEventRoutingHandlerRetrySelectionNotice(ctx, tx, sqlc.ScheduleReleaseEventRoutingHandlerRetrySelectionNoticeParams{
		SelectionID: id, PublisherOrgID: publisherOrg, Followup: followup,
	})
}

func (s *PgStore) ReadReleaseEventRoutingHandlerRetrySelection(ctx context.Context, account, app, deployment, incident, batch, selection string) (api.ReleaseEventRoutingHandlerRetrySelection, error) {
	var out api.ReleaseEventRoutingHandlerRetrySelection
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
	out, err = readRoutingHandlerRetrySelection(ctx, q, tx, scope, batchID, selectionID, time.Now().UTC())
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

const (
	routingHandlerRetrySelectionPageSize = 20
	routingHandlerRetrySelectionScanSize = 60
)

func (s *PgStore) ListReleaseEventRoutingHandlerRetrySelections(ctx context.Context, account, app, deployment, incident, batch, after string) (api.ReleaseEventRoutingHandlerRetrySelectionPage, error) {
	batchID := mustPgUUID(batch)
	if !batchID.Valid {
		return api.ReleaseEventRoutingHandlerRetrySelectionPage{}, ErrNotFound
	}
	return s.listRoutingHandlerRetrySelections(ctx, account, app, deployment, incident, batchID, "", after)
}

func (s *PgStore) ListReleaseEventRoutingIncidentHandlerRetrySelections(ctx context.Context, account, app, deployment, incident, filter, after string) (api.ReleaseEventRoutingHandlerRetrySelectionPage, error) {
	switch filter {
	case "", api.ReleaseEventRoutingHandlerRetryFilterInProgress, api.ReleaseEventRoutingHandlerRetryFilterFailed,
		api.ReleaseEventRoutingHandlerRetryFilterUnavailable, api.ReleaseEventRoutingHandlerRetryFilterNeedsAttention:
		return s.listRoutingHandlerRetrySelections(ctx, account, app, deployment, incident, pgtype.UUID{}, filter, after)
	default:
		return api.ReleaseEventRoutingHandlerRetrySelectionPage{}, ErrReleaseEventRecoveryQuery
	}
}

func (s *PgStore) listRoutingHandlerRetrySelections(ctx context.Context, account, app, deployment, incident string, batchID pgtype.UUID, filter, after string) (api.ReleaseEventRoutingHandlerRetrySelectionPage, error) {
	var out api.ReleaseEventRoutingHandlerRetrySelectionPage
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
	check, err := q.CheckReleaseEventRoutingHandlerRetryHistory(ctx, tx, sqlc.CheckReleaseEventRoutingHandlerRetryHistoryParams{
		IncidentID: scope.IncidentID, BatchID: batchID, AccountID: scope.AccountID, AfterID: afterID,
	})
	if err != nil {
		return out, err
	}
	if !check.BatchFound.Bool {
		return out, ErrNotFound
	}
	if !check.CursorFound.Bool {
		return out, ErrReleaseEventRecoveryQuery
	}
	now := time.Now().UTC()
	scanLimit := routingHandlerRetrySelectionPageSize
	if filter != "" {
		scanLimit = routingHandlerRetrySelectionScanSize
	}
	rows, err := q.ReadReleaseEventRoutingHandlerRetrySelections(ctx, tx, sqlc.ReadReleaseEventRoutingHandlerRetrySelectionsParams{
		IncidentID: scope.IncidentID, BatchID: batchID, AccountID: scope.AccountID, AfterID: afterID,
		PageLimit: int32(scanLimit + 1),
	})
	if err != nil {
		return out, err
	}
	recoveries, err := readRoutingHandlerRetryRecoveries(ctx, q, tx, scope, rows, now)
	if err != nil {
		return out, err
	}
	out.Selections = make([]api.ReleaseEventRoutingHandlerRetrySelectionSummary, 0, min(len(rows), routingHandlerRetrySelectionPageSize))
	var lastScanned string
	for scanned := 0; len(rows) > 0; scanned++ {
		if scanned == scanLimit || len(out.Selections) == routingHandlerRetrySelectionPageSize {
			out.NextCursor = lastScanned
			break
		}
		end := 1
		for end < len(rows) && rows[end].ID == rows[0].ID {
			end++
		}
		batch, id := uuidString(rows[0].BatchID), rows[0].ID
		selection := buildRoutingHandlerRetrySelection(rows[:end], now)
		rows = rows[end:]
		lastScanned = selection.SelectionID
		needsAttention := applyRoutingHandlerRetryRecoveries(&selection, id, recoveries)
		if filter == api.ReleaseEventRoutingHandlerRetryFilterNeedsAttention {
			if needsAttention == 0 {
				continue
			}
		} else if filter != "" && !slices.ContainsFunc(selection.Items, func(item api.ReleaseEventRoutingHandlerRetrySelectionItem) bool {
			return item.Outcome == filter
		}) {
			continue
		}
		status := "in_progress"
		if selection.Counts != nil {
			status = "finished"
		}
		out.Selections = append(out.Selections, api.ReleaseEventRoutingHandlerRetrySelectionSummary{
			SelectionID: selection.SelectionID, BatchID: batch, CreatedAt: selection.CreatedAt, ItemCount: len(selection.Items),
			Status: status, Counts: selection.Counts, NeedsAttentionCount: needsAttention,
			ResultsURL:   api.ReleaseEventRoutingHandlerRetrySelectionURL(deployment, incident, batch, selection.SelectionID),
			DashboardURL: api.ReleaseEventRoutingHandlerRetrySelectionDashboardURL(deployment, incident, batch, selection.SelectionID),
		})
	}
	return out, tx.Commit(ctx)
}

func (s *PgStore) CancelReleaseEventRoutingHandlerRetrySelection(ctx context.Context, account, app, deployment, incident, batch, selection string,
	authorization RoutingRecoveryRetryAuthorization,
) (api.ReleaseEventRoutingHandlerRetrySelection, bool, error) {
	var out api.ReleaseEventRoutingHandlerRetrySelection
	batchID, selectionID := mustPgUUID(batch), mustPgUUID(selection)
	if !batchID.Valid || !selectionID.Valid {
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
	scope, err := authorizeRoutingHandlerRetry(ctx, q, tx, routingRecoveryScopeParams(account, app, deployment, incident), authorization)
	if err != nil {
		return out, false, err
	}
	if _, err := q.LockReleaseEventRoutingHandlerRetrySelectionForCancellation(ctx, tx, sqlc.LockReleaseEventRoutingHandlerRetrySelectionForCancellationParams{
		SelectionID: selectionID, BatchID: batchID, IncidentID: scope.IncidentID, AccountID: scope.AccountID,
	}); err != nil {
		return out, false, mapErr(err)
	}
	// A worker holds the item lock through replay admission and outcome save.
	// At read committed, the UPDATE rechecks eligibility after the worker commits.
	changed, err := q.CancelRemainingReleaseEventRoutingHandlerRetrySelectionItems(ctx, tx, selectionID)
	if err != nil {
		return out, false, err
	}
	if changed > 0 {
		if err := q.RecordReleaseEventRoutingHandlerRetrySelectionCancellation(ctx, tx, sqlc.RecordReleaseEventRoutingHandlerRetrySelectionCancellationParams{
			SelectionID: selectionID, ActorAccountID: mustPgUUID(authorization.Actor.AccountID),
		}); err != nil {
			return out, false, err
		}
	}
	out, err = readRoutingHandlerRetrySelection(ctx, q, tx, scope, batchID, selectionID, time.Now().UTC())
	if err != nil {
		return out, false, err
	}
	return out, changed > 0, tx.Commit(ctx)
}

func readRoutingHandlerRetrySelection(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, scope sqlc.ReadReleaseEventRoutingRecoveryScopeRow,
	batchID, selectionID pgtype.UUID, now time.Time,
) (api.ReleaseEventRoutingHandlerRetrySelection, error) {
	rows, err := readRoutingHandlerRetrySelectionRows(ctx, q, tx, scope, batchID, selectionID, pgtype.Int4{})
	if err != nil {
		return api.ReleaseEventRoutingHandlerRetrySelection{}, err
	}
	recoveries, err := readRoutingHandlerRetryRecoveries(ctx, q, tx, scope, rows, now)
	if err != nil {
		return api.ReleaseEventRoutingHandlerRetrySelection{}, err
	}
	out := buildRoutingHandlerRetrySelection(rows, now)
	applyRoutingHandlerRetryRecoveries(&out, rows[0].ID, recoveries)
	return out, nil
}

func readRoutingHandlerRetrySelectionRows(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, scope sqlc.ReadReleaseEventRoutingRecoveryScopeRow,
	batch, selection pgtype.UUID, position pgtype.Int4,
) ([]sqlc.ReadReleaseEventRoutingHandlerRetrySelectionsRow, error) {
	rows, err := q.ReadReleaseEventRoutingHandlerRetrySelections(ctx, tx, sqlc.ReadReleaseEventRoutingHandlerRetrySelectionsParams{
		IncidentID: scope.IncidentID, BatchID: batch, AccountID: scope.AccountID, SelectionID: selection, ItemPosition: position, PageLimit: 1,
	})
	if err == nil && len(rows) == 0 {
		err = ErrNotFound
	}
	return rows, err
}

func buildRoutingHandlerRetrySelection(rows []sqlc.ReadReleaseEventRoutingHandlerRetrySelectionsRow, now time.Time) api.ReleaseEventRoutingHandlerRetrySelection {
	var out api.ReleaseEventRoutingHandlerRetrySelection
	out.SelectionID, out.CreatedAt = uuidString(rows[0].ID), timeFromPgtype(rows[0].CreatedAt)
	out.ParentSelectionID, out.TargetDeploymentID = uuidString(rows[0].ParentSelectionID), uuidString(rows[0].TargetDeploymentID)
	out.ReceiptProtectionUntil = timestamptzToTimePtr(rows[0].ReceiptProtectionUntil)
	out.Items = make([]api.ReleaseEventRoutingHandlerRetrySelectionItem, 0, len(rows))
	counts := api.ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts{Total: len(rows)}
	settled := true
	cancelledCount := 0
	for _, row := range rows {
		if row.CancelledByOperator {
			cancelledCount++
		}
		outcome, execution := observeRoutingHandlerRetrySelectionItem(row, now)
		item := api.ReleaseEventRoutingHandlerRetrySelectionItem{
			Position: int(row.Position) + 1, State: row.State, Reason: row.Reason, ReplayInvocationID: uuidString(row.ReplayInvocationID),
			Outcome: outcome, ReplayExecution: execution, CancelledByOperator: row.CancelledByOperator,
			LastAttemptTrigger: row.LastAttemptTrigger, LastAttemptAt: timestamptzToTimePtr(row.LastAttemptAt),
		}
		if row.State == "pending" || row.State == "waiting" {
			next := row.NextAttemptAt
			if row.FollowupDueAt.Valid {
				next = row.FollowupDueAt
			}
			if next.InfinityModifier == pgtype.Finite {
				item.NextAttemptAt = timestamptzToTimePtr(next)
			}
			if row.State == "waiting" {
				item.WaitReason = row.WaitReason
				if row.WaitReason == "delivery_capacity" {
					item.CapacityWaitScope = row.CapacityWaitScope
					item.CapacityWaitStartedAt = timestamptzToTimePtr(row.CapacityWaitStartedAt)
				}
			}
			if row.ProtectedReceiptRetained && out.ReceiptProtectionUntil != nil && out.ReceiptProtectionUntil.After(now) {
				item.ReceiptProtectionUntil = out.ReceiptProtectionUntil
			}
		}
		out.Items = append(out.Items, item)
		switch outcome {
		case "in_progress":
			settled = false
		case "succeeded":
			counts.Succeeded++
		case "failed":
			counts.Failed++
		case "cancelled":
			counts.Cancelled++
		case "skipped":
			counts.Skipped++
		case "unavailable":
			counts.Unavailable++
		}
	}
	if settled {
		out.Counts = &counts
	}
	out.Cancellation = routingRetryBatchCancellation(rows[0].CancelledAt, rows[0].CancelledByAccountID, cancelledCount)
	return out
}

func observeRoutingHandlerRetrySelectionItem(row sqlc.ReadReleaseEventRoutingHandlerRetrySelectionsRow, now time.Time) (string, *api.EventRecoveryExecution) {
	switch row.State {
	case "pending", "waiting":
		return "in_progress", nil
	case "skipped":
		if row.CancelledByOperator {
			return "cancelled", nil
		}
		return "skipped", nil
	case "queued", "already_linked":
		execution := releaseEventRecoveryExecution(sqlc.ReleaseEventRecoveryExecutionsRow{
			TerminalState: row.TerminalState, TerminalAttempts: row.TerminalAttempts, CompletedAt: row.CompletedAt, RecordedAt: row.RecordedAt,
			InvocationState: row.InvocationState, InvocationOutcome: row.InvocationOutcome,
			InvocationAttempts: row.InvocationAttempts, InvocationCompletedAt: row.InvocationCompletedAt,
		}, now)
		switch execution.State {
		case "queued", "running", "retrying":
			return "in_progress", &execution
		case "succeeded", "cancelled":
			return execution.State, &execution
		case "failed", "dead_lettered", "expired", "superseded":
			return "failed", &execution
		default:
			if row.InvocationState == string(InvocationPending) || row.InvocationState == string(InvocationDispatching) {
				return "in_progress", &execution
			}
			return "unavailable", &execution
		}
	default:
		return "unavailable", nil
	}
}

type HandlerRetrySelectionPriority uint8

const (
	handlerRetryDeadlineOrder HandlerRetrySelectionPriority = iota
	HandlerRetryReconcileFirst
	HandlerRetryWakeFirst
	HandlerRetryScheduledFirst
)

type ReleaseEventRoutingHandlerRetrySelectionWorkerStore interface {
	ProcessNextReleaseEventRoutingHandlerRetrySelectionWithPriority(context.Context, time.Time, HandlerRetrySelectionPriority, *HandlerRetryWakeRotation) (bool, error)
}

// HandlerRetryWakeRotation keeps the wake source and slot-release account cursors for one worker loop.
type HandlerRetryWakeRotation struct {
	next                   int
	lastSlotReleaseAccount pgtype.UUID
}

type ReleaseEventRoutingHandlerRetryWakeHealth struct {
	ReadyWakes             int64
	OldestReadyWakeSeconds float64
}

type ReleaseEventRoutingHandlerRetryWakeHealthStore interface {
	ReadReleaseEventRoutingHandlerRetryWakeHealth(context.Context) (ReleaseEventRoutingHandlerRetryWakeHealth, error)
}

func (s *PgStore) ReadReleaseEventRoutingHandlerRetryWakeHealth(ctx context.Context) (ReleaseEventRoutingHandlerRetryWakeHealth, error) {
	row, err := sqlc.New().ReadReleaseEventRoutingHandlerRetryWakeHealth(ctx, s.pool)
	return ReleaseEventRoutingHandlerRetryWakeHealth(row), err
}

type ReleaseEventRoutingHandlerRetryReconciliationWakeHealth struct {
	WakesAwaitingReconciliation int64
	OldestWakeSeconds           float64
}

type ReleaseEventRoutingHandlerRetrySlotReleaseWakeHealth = ReleaseEventRoutingHandlerRetryReconciliationWakeHealth

type ReleaseEventRoutingHandlerRetrySlotReleaseWakeHealthStore interface {
	ReadReleaseEventRoutingHandlerRetrySlotReleaseWakeHealth(context.Context) (ReleaseEventRoutingHandlerRetrySlotReleaseWakeHealth, error)
}

func (s *PgStore) ReadReleaseEventRoutingHandlerRetrySlotReleaseWakeHealth(ctx context.Context) (ReleaseEventRoutingHandlerRetrySlotReleaseWakeHealth, error) {
	row, err := sqlc.New().ReadReleaseEventRoutingHandlerRetrySlotReleaseWakeHealth(ctx, s.pool)
	return ReleaseEventRoutingHandlerRetrySlotReleaseWakeHealth(row), err
}

type ReleaseEventRoutingHandlerRetryCapacityChangeWakeHealthStore interface {
	ReadReleaseEventRoutingHandlerRetryConsumerIncreaseWakeHealth(context.Context) (ReleaseEventRoutingHandlerRetryReconciliationWakeHealth, error)
	ReadReleaseEventRoutingHandlerRetryPlanWakeHealth(context.Context) (ReleaseEventRoutingHandlerRetryReconciliationWakeHealth, error)
}

func (s *PgStore) ReadReleaseEventRoutingHandlerRetryConsumerIncreaseWakeHealth(ctx context.Context) (ReleaseEventRoutingHandlerRetryReconciliationWakeHealth, error) {
	row, err := sqlc.New().ReadReleaseEventRoutingHandlerRetryConsumerIncreaseWakeHealth(ctx, s.pool)
	return ReleaseEventRoutingHandlerRetryReconciliationWakeHealth(row), err
}

func (s *PgStore) ReadReleaseEventRoutingHandlerRetryPlanWakeHealth(ctx context.Context) (ReleaseEventRoutingHandlerRetryReconciliationWakeHealth, error) {
	row, err := sqlc.New().ReadReleaseEventRoutingHandlerRetryPlanWakeHealth(ctx, s.pool)
	return ReleaseEventRoutingHandlerRetryReconciliationWakeHealth(row), err
}

// WithHandlerRetryCapacityObserver returns a worker store with an observer for
// committed attempts that started in a capacity wait.
func (s *PgStore) WithHandlerRetryCapacityObserver(observe func(trigger, outcome string, wakeToClaim time.Duration, pendingSlotRelease bool)) *PgStore {
	worker := *s
	worker.observeHandlerRetryCapacityAttempt = observe
	return &worker
}

func (s *PgStore) ProcessNextReleaseEventRoutingHandlerRetrySelectionItem(ctx context.Context, now time.Time) (bool, error) {
	return s.ProcessNextReleaseEventRoutingHandlerRetrySelectionWithPriority(ctx, now, handlerRetryDeadlineOrder, &HandlerRetryWakeRotation{})
}

func (s *PgStore) ProcessNextReleaseEventRoutingHandlerRetrySelectionWithPriority(ctx context.Context, now time.Time, priority HandlerRetrySelectionPriority, wakes *HandlerRetryWakeRotation) (bool, error) {
	return processRoutingRetryClaims(ctx, func(skip []string) (bool, error) {
		return s.processNextRoutingHandlerRetrySelectionItem(ctx, now, priority, wakes, skip)
	})
}

// processNextRoutingHandlerRetrySelectionItem follows the routing retry worker
// locking scheme (see lockBeforeRoutingRetryItem): claim, grant, then item.
func (s *PgStore) processNextRoutingHandlerRetrySelectionItem(ctx context.Context, now time.Time, priority HandlerRetrySelectionPriority, wakes *HandlerRetryWakeRotation, skip []string) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer rollbackOrgAccess(ctx, tx)
	q := sqlc.New()
	// Wake reconciles run with the server's lock timeout, not the worker's.
	if priority == HandlerRetryReconcileFirst {
		if worked, err := wakes.reconcile(ctx, q, tx); worked || err != nil {
			return worked, err
		}
	}
	if err := setRoutingRetryWorkerLockTimeout(ctx, q, tx); err != nil {
		return false, err
	}
	var eventWakeFirst pgtype.Bool
	switch priority {
	case HandlerRetryWakeFirst, HandlerRetryReconcileFirst:
		eventWakeFirst = pgtype.Bool{Bool: true, Valid: true}
	case HandlerRetryScheduledFirst:
		eventWakeFirst = pgtype.Bool{Valid: true}
	}
	item, err := q.ClaimReleaseEventRoutingHandlerRetrySelectionItem(ctx, tx, sqlc.ClaimReleaseEventRoutingHandlerRetrySelectionItemParams{
		NowAt: pgtypeFromTime(now), EventWakeFirst: eventWakeFirst, ClaimWindow: api.RoutingRetryClaimWindow, SkipKeys: skip,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		if priority == HandlerRetryReconcileFirst {
			return false, nil
		}
		if err := resetRoutingRetryWorkerLockTimeout(ctx, q, tx); err != nil {
			return false, err
		}
		return wakes.reconcile(ctx, q, tx)
	}
	if err != nil {
		return false, fmt.Errorf("claim handler retry selection item: %w", err)
	}
	var authorization RoutingRecoveryRetryAuthorization
	readable := json.Unmarshal(item.ConfirmedAccess, &authorization) == nil
	attemptErr, err := lockBeforeRoutingRetryItem(ctx, tx, func(savepoint pgx.Tx) error {
		if !readable {
			return ErrOrgAccessRevoked
		}
		_, err := authorizeRoutingHandlerRetry(ctx, q, savepoint, sqlc.ReadReleaseEventRoutingRecoveryScopeParams{
			AccountID: item.AccountID, AppID: item.AppID, DeploymentID: item.DeploymentID, IncidentID: item.IncidentID,
		}, authorization)
		return err
	})
	if err != nil {
		return false, err
	}
	// The selection's grant never changes after insert. What wakes write to the
	// item after the claim (its trigger, a capacity wait) is read under the lock.
	locked, err := q.LockReleaseEventRoutingHandlerRetrySelectionItem(ctx, tx, sqlc.LockReleaseEventRoutingHandlerRetrySelectionItemParams{
		SelectionID: item.SelectionID, Position: item.Position, NowAt: pgtypeFromTime(now),
	})
	if err != nil {
		if err = lockRoutingRetryItem(err, item.ClaimKey); errors.Is(err, errRoutingRetryTaken) {
			return false, err
		}
		return false, fmt.Errorf("lock handler retry selection item: %w", err)
	}

	var replayID pgtype.UUID
	var linked bool
	err = attemptErr
	if err == nil {
		replayID, linked, err = applyConfirmedRoutingHandlerRetry(ctx, q, tx, item)
	}
	var capacity *EventDeliveryCapacityError
	var capacityWaitSource pgtype.UUID
	var capacityWaitScope string
	if item.ParentSelectionID.Valid && errors.As(err, &capacity) {
		switch capacity.Scope {
		case "consumer", "app", "account":
			capacityWaitSource, capacityWaitScope = item.InvocationID, capacity.Scope
		}
	}
	status, reason, retryErr := routingHandlerRetrySelectionOutcome(linked, err)
	contended := routingRetryLockContended(err)
	next, attempts, retryErr := routingRetryNextAttempt(now, routingRetryAttempts{locked.FailedAttempts, locked.ContendedAttempts}, err, retryErr)
	if err := resetRoutingRetryWorkerLockTimeout(ctx, q, tx); err != nil {
		return false, err
	}
	if contended {
		// The attempt never reached the delivery decision: keep the item's
		// state, wait reason and any capacity wait, and only move its next try.
		if err := q.PostponeReleaseEventRoutingHandlerRetrySelectionItem(ctx, tx, sqlc.PostponeReleaseEventRoutingHandlerRetrySelectionItemParams{
			SelectionID: item.SelectionID, Position: item.Position, NextAttemptAt: pgtypeFromTime(next),
			FailedAttempts: attempts.failed, ContendedAttempts: attempts.contended,
			LastAttemptAt: item.AttemptAt, LastAttemptTrigger: locked.AttemptTrigger,
		}); err != nil {
			return false, fmt.Errorf("postpone handler retry selection item: %w", err)
		}
		status, reason = "waiting", "lock_contended"
	} else if err := q.FinishReleaseEventRoutingHandlerRetrySelectionItem(ctx, tx, sqlc.FinishReleaseEventRoutingHandlerRetrySelectionItemParams{
		SelectionID: item.SelectionID, Position: item.Position, State: status, Reason: reason, ReplayInvocationID: replayID,
		NextAttemptAt: pgtypeFromTime(next), FailedAttempts: attempts.failed, ContendedAttempts: attempts.contended,
		CapacityWaitSourceID: capacityWaitSource, CapacityWaitScope: capacityWaitScope,
		ClaimSnapshot: item.ClaimSnapshot, Channel: db.NotifyReleaseEventRoutingHandlerRetryReady,
		LastAttemptAt: item.AttemptAt, LastAttemptTrigger: locked.AttemptTrigger,
	}); err != nil {
		return false, fmt.Errorf("save handler retry selection outcome: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	if locked.CapacityRecheck && s.observeHandlerRetryCapacityAttempt != nil {
		var wakeToClaim time.Duration
		if locked.WakeRecordedAt.Valid {
			wakeToClaim = item.AttemptAt.Time.Sub(locked.WakeRecordedAt.Time)
		}
		outcome := status
		if status == "waiting" {
			outcome = reason
			if reason == "delivery_capacity" {
				outcome = "capacity_blocked"
			}
		}
		s.observeHandlerRetryCapacityAttempt(locked.AttemptTrigger, outcome, wakeToClaim, locked.PendingSlotRelease)
	}
	return true, retryErr
}

func (r *HandlerRetryWakeRotation) reconcile(ctx context.Context, q *sqlc.Queries, tx pgx.Tx) (bool, error) {
	var slotReleaseAccount pgtype.UUID
	sources := [...]struct {
		name  string
		claim func(*sqlc.Queries, context.Context, sqlc.DBTX) (bool, error)
	}{
		{"capacity", func(q *sqlc.Queries, ctx context.Context, db sqlc.DBTX) (bool, error) {
			result, err := q.ReconcileReleaseEventRoutingHandlerRetryCapacityWake(ctx, db, r.lastSlotReleaseAccount)
			slotReleaseAccount = result.ReconciledAccountID
			return result.Worked, err
		}},
		{"consumer limit increase", (*sqlc.Queries).ReconcileReleaseEventRoutingHandlerRetryConsumerIncreaseWake},
		{"plan upgrade", (*sqlc.Queries).ReconcileReleaseEventRoutingHandlerRetryPlanWake},
	}
	start := r.next
	r.next = (start + 1) % len(sources)
	for offset := range sources {
		source := sources[(start+offset)%len(sources)]
		worked, err := source.claim(q, ctx, tx)
		if err != nil {
			return false, fmt.Errorf("reconcile handler retry %s wakeup: %w", source.name, err)
		}
		if worked {
			if err := tx.Commit(ctx); err != nil {
				return true, err
			}
			if slotReleaseAccount.Valid {
				r.lastSlotReleaseAccount = slotReleaseAccount
			}
			return true, nil
		}
	}
	return false, nil
}

func applyConfirmedRoutingHandlerRetry(ctx context.Context, q *sqlc.Queries, tx pgx.Tx,
	item sqlc.ClaimReleaseEventRoutingHandlerRetrySelectionItemRow,
) (pgtype.UUID, bool, error) {
	var authorization RoutingRecoveryRetryAuthorization
	if err := json.Unmarshal(item.ConfirmedAccess, &authorization); err != nil {
		return pgtype.UUID{}, false, ErrOrgAccessRevoked
	}
	// An unsuccessful replay must roll back admission while the outer
	// transaction records the item outcome and releases its claim.
	attempt, err := tx.Begin(ctx)
	if err != nil {
		return pgtype.UUID{}, false, err
	}
	defer rollbackOrgAccess(ctx, attempt)
	scope, err := authorizeRoutingHandlerRetry(ctx, q, attempt, sqlc.ReadReleaseEventRoutingRecoveryScopeParams{
		AccountID: item.AccountID, AppID: item.AppID, DeploymentID: item.DeploymentID, IncidentID: item.IncidentID,
	}, authorization)
	if err != nil {
		return pgtype.UUID{}, false, err
	}
	retry := routingHandlerRetryItem{
		Position: item.Position, AcceptedAt: timeFromPgtype(item.AcceptedAt).UTC(), RoutingGeneration: item.RoutingGeneration,
		InvocationID: uuidString(item.InvocationID), InvocationCreatedAt: timeFromPgtype(item.InvocationCreatedAt).UTC(), ReplayGeneration: item.ReplayGeneration,
	}
	var replayID pgtype.UUID
	var linked bool
	if item.ParentSelectionID.Valid {
		replayID, linked, err = retryRoutingHandlerFollowupTx(ctx, q, attempt, scope, item, retry)
	} else {
		replayID, linked, err = retryRoutingHandlerTx(ctx, q, attempt, scope, item.BatchID, retry)
	}
	if err != nil {
		return pgtype.UUID{}, false, err
	}
	if err := attempt.Commit(ctx); err != nil {
		return pgtype.UUID{}, false, err
	}
	return replayID, linked, nil
}

func routingHandlerRetrySelectionOutcome(linked bool, err error) (status, reason string, retryErr error) {
	switch {
	case err == nil && linked:
		return "queued", "", nil
	case err == nil:
		return "already_linked", "", nil
	case errors.Is(err, ErrConflict), errors.Is(err, ErrNotFound), errors.Is(err, ErrPlainReplayNotAllowed):
		return "skipped", "attempt_changed", nil
	case errors.Is(err, ErrOrgAccessRevoked):
		return "skipped", "authorization_changed", nil
	case errors.Is(err, ErrPlatformTenantSuspended), errors.Is(err, ErrReleaseEventRoutingHandlerFollowupTarget):
		return "skipped", "target_unavailable", nil
	case errors.Is(err, ErrEventDeliveryCapacity):
		return "waiting", "delivery_capacity", nil
	case routingRetryLockContended(err):
		// Recorded by PostponeReleaseEventRoutingHandlerRetrySelectionItem,
		// which keeps the item's wait reason.
		return "waiting", "lock_contended", nil
	default:
		return "waiting", "retry_backoff", fmt.Errorf("retry selected subscriber handler: %w", err)
	}
}
