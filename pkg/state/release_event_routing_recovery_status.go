package state

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type routingRecoveryStatusCursor struct {
	IncidentID    string    `json:"incident_id"`
	RetryableOnly bool      `json:"retryable_only"`
	AcceptedAt    time.Time `json:"accepted_at"`
	OutboxID      int64     `json:"outbox_id"`
	JobID         uuid.UUID `json:"job_id"`
}

func (s *PgStore) ReadReleaseEventRoutingRecoveryStatus(ctx context.Context, account, app, deployment, incident string, options api.ReleaseEventRoutingRecoveryStatusOptions) (api.ReleaseEventRoutingRecoveryStatus, error) {
	var out api.ReleaseEventRoutingRecoveryStatus
	if options.Limit < 0 || options.Limit > api.EventReplayPreviewPageMax {
		return out, fmt.Errorf("%w: limit must be between 1 and %d", ErrReleaseEventRecoveryQuery, api.EventReplayPreviewPageMax)
	}
	limit := options.Limit
	if limit == 0 {
		limit = api.EventReplayPreviewPageDefault
	}
	cursor, err := parseRoutingRecoveryStatusCursor(options, incident)
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, api.EventReplayPreviewReadTimeout)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := sqlc.New()
	scope, err := q.ReadReleaseEventRoutingRecoveryScope(ctx, tx, routingRecoveryScopeParams(account, app, deployment, incident))
	if err != nil {
		return out, mapErr(err)
	}
	out, err = readRoutingRecoveryStatusPage(ctx, q, tx, scope, options, cursor, limit)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

func parseRoutingRecoveryStatusCursor(options api.ReleaseEventRoutingRecoveryStatusOptions, incident string) (routingRecoveryStatusCursor, error) {
	var cursor routingRecoveryStatusCursor
	if options.After == "" {
		return cursor, nil
	}
	invalid := fmt.Errorf("%w: use the recovery status cursor for this incident and filter", ErrReleaseEventRecoveryQuery)
	if len(options.After) > 512 {
		return cursor, invalid
	}
	body, err := base64.RawURLEncoding.DecodeString(options.After)
	if err != nil || json.Unmarshal(body, &cursor) != nil || cursor.IncidentID != incident || cursor.RetryableOnly != options.RetryableOnly ||
		cursor.AcceptedAt.IsZero() || cursor.OutboxID < 1 || cursor.JobID == uuid.Nil {
		return cursor, invalid
	}
	return cursor, nil
}

func readRoutingRecoveryStatusPage(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, scope sqlc.ReadReleaseEventRoutingRecoveryScopeRow,
	options api.ReleaseEventRoutingRecoveryStatusOptions, cursor routingRecoveryStatusCursor, limit int,
) (api.ReleaseEventRoutingRecoveryStatus, error) {
	out := api.ReleaseEventRoutingRecoveryStatus{IncidentID: uuidString(scope.IncidentID), ObservedAt: time.Now().UTC()}
	params := sqlc.ListReleaseEventRoutingRecoveryStatusItemsParams{
		IncidentID: scope.IncidentID, WindowID: scope.WindowID, AccountID: scope.AccountID, SubscriberAppID: scope.SubscriberAppID,
		RetryableOnly: options.RetryableOnly, PageLimit: int32(limit + 1), AfterOutboxID: cursor.OutboxID,
		AfterJobID: pgtype.UUID{Bytes: cursor.JobID, Valid: true},
	}
	if !cursor.AcceptedAt.IsZero() {
		params.AfterAt = pgtypeFromTime(cursor.AcceptedAt)
	}
	rows, err := q.ListReleaseEventRoutingRecoveryStatusItems(ctx, tx, params)
	if err != nil {
		return out, fmt.Errorf("list routing incident recovery items: %w", err)
	}
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		body, err := json.Marshal(routingRecoveryStatusCursor{
			IncidentID: out.IncidentID, RetryableOnly: options.RetryableOnly,
			AcceptedAt: timeFromPgtype(last.AcceptedAt), OutboxID: last.OutboxID, JobID: last.JobID.Bytes,
		})
		if err != nil {
			return out, fmt.Errorf("encode routing incident recovery cursor: %w", err)
		}
		out.NextCursor = base64.RawURLEncoding.EncodeToString(body)
	}
	out.Items = make([]api.ReleaseEventRoutingRecoveryStatusItem, len(rows))
	var jobIDs []pgtype.UUID
	var outboxIDs []int64
	positions := make(map[routingRecoveryStatusItemKey]int)
	for i, row := range rows {
		jobID := uuidString(row.JobID)
		item := api.ReleaseEventRoutingRecoveryStatusItem{
			JobID: jobID, EventSource: row.EventSource, EventID: row.EventID, AcceptedAt: timeFromPgtype(row.AcceptedAt), ReceiptAvailable: row.ReceiptAvailable,
			ItemURL: api.EventReplayBackfillItemURL(jobID, row.OutboxID), RoutingState: row.State, RoutingAttempts: int(row.Attempts),
			RoutingReason: eventHistoryText(row.FailureCode, api.EventRoutingHistoryCodeMaxBytes), Status: api.ReleaseEventRoutingRecoveryRoutingTerminal, RetryBatchID: row.RetryBatchID,
		}
		if row.DeferredState != "" {
			item.DeferredRetry = &api.ReleaseEventRoutingDeferredRetry{State: row.DeferredState, Reason: row.DeferredReason}
		}
		switch {
		case row.Retryable:
			item.Status = api.ReleaseEventRoutingRecoveryRoutingRetryable
			if scope.Ready && row.DeferredState != "waiting" && row.RetryBatchID == "" {
				item.Retry = &api.ReleaseEventRoutingRecoveryRetryRequest{
					JobID: jobID, AcceptanceID: strconv.FormatInt(row.OutboxID, 10),
					ExpectedAcceptedAt: item.AcceptedAt, ExpectedGeneration: strconv.FormatInt(row.RetryGeneration, 10),
				}
			}
		case row.State == "pending" || row.State == "processing":
			item.Status = api.ReleaseEventRoutingRecoveryRoutingPending
		case row.State == "enqueued":
			item.Status = api.ReleaseEventRoutingRecoveryUnknown
			positions[routingRecoveryStatusItemKey{row.JobID, row.OutboxID}] = i
			jobIDs = append(jobIDs, row.JobID)
			outboxIDs = append(outboxIDs, row.OutboxID)
		}
		out.Items[i] = item
	}
	if len(positions) == 0 {
		return out, nil
	}
	executions, err := q.ReleaseEventRecoveryExecutions(ctx, tx, sqlc.ReleaseEventRecoveryExecutionsParams{
		AccountID: scope.AccountID, JobIds: jobIDs, OutboxIds: outboxIDs,
	})
	if err != nil {
		return out, fmt.Errorf("read routing incident handler outcomes: %w", err)
	}
	for _, row := range executions {
		if i, ok := positions[routingRecoveryStatusItemKey{row.JobID, row.OutboxID}]; ok {
			execution := releaseEventRecoveryExecution(row, out.ObservedAt)
			out.Items[i].Execution = &execution
			switch execution.State {
			case "queued", "running", "retrying":
				out.Items[i].Status = api.ReleaseEventRoutingRecoveryHandlerPending
			case "succeeded", "failed", "dead_lettered", "expired", "cancelled", "superseded":
				out.Items[i].Status = api.ReleaseEventRoutingRecoveryHandlerTerminal
			}
		}
	}
	return out, nil
}

type routingRecoveryStatusItemKey struct {
	jobID    pgtype.UUID
	outboxID int64
}
