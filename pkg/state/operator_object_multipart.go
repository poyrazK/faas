package state

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type OperatorMultipartRecoveryStore interface {
	ListOperatorMultipartRecovery(context.Context, string, int, int) (api.OperatorMultipartRecoveryResponse, error)
	AdvanceOperatorMultipartRetry(context.Context, OperatorMultipartRetry) (api.OperatorMultipartRetryResponse, error)
}

type OperatorMultipartRetry struct {
	UploadID        uuid.UUID
	Operation       string
	ExpectedRetryAt time.Time
	ActorID         string
	Reason          string
	TraceID         *string
	PauseInitiation bool
}

var _ OperatorMultipartRecoveryStore = (*PgStore)(nil)
var _ OperatorMultipartRecoveryStore = (*MemStore)(nil)

func validOperatorMultipartPage(backend string, limit, offset int) bool {
	return api.ValidOperatorMultipartBackendID(backend) && limit >= 1 && limit <= api.OperatorMultipartRecoveryMaxLimit &&
		offset >= 0 && offset <= api.OperatorMultipartRecoveryMaxOffset
}

func operatorMultipartPage(backend string, items []api.OperatorMultipartRecoveryItem, limit, offset int, cooldownUntil time.Time) api.OperatorMultipartRecoveryResponse {
	page := api.OperatorMultipartRecoveryResponse{BackendID: backend, Items: items}
	if !cooldownUntil.IsZero() {
		page.CooldownUntil = &cooldownUntil
		page.CooldownReason = "provider_throttled"
	}
	if len(items) > limit {
		page.Items = items[:limit]
		next := offset + limit
		if next <= api.OperatorMultipartRecoveryMaxOffset {
			page.NextOffset = &next
		}
	}
	return page
}

func operatorMultipartFailure(item *api.OperatorMultipartRecoveryItem, firstFailedAt time.Time, code string) {
	if !firstFailedAt.IsZero() {
		item.FirstFailedAt = &firstFailedAt
		item.LastErrorCode = api.MultipartRecoveryErrorCode(code)
	}
}

func (s *PgStore) ListOperatorMultipartRecovery(ctx context.Context, backend string, limit, offset int) (api.OperatorMultipartRecoveryResponse, error) {
	if !validOperatorMultipartPage(backend, limit, offset) {
		return api.OperatorMultipartRecoveryResponse{}, ErrInvalidArgument
	}
	q := sqlc.New()
	rows, err := q.OperatorObjectMultipartRecoveryList(ctx, s.pool, sqlc.OperatorObjectMultipartRecoveryListParams{
		BackendID: backend, PageSize: int32(limit + 1), PageOffset: int32(offset),
	})
	if err != nil {
		return api.OperatorMultipartRecoveryResponse{}, mapErr(err)
	}
	cooldown, err := q.OperatorObjectMultipartRecoveryCooldown(ctx, s.pool, backend)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return api.OperatorMultipartRecoveryResponse{}, mapErr(err)
	}
	items := make([]api.OperatorMultipartRecoveryItem, 0, len(rows))
	for _, row := range rows {
		item := api.OperatorMultipartRecoveryItem{
			UploadID: pgUUIDString(row.ID), AccountID: pgUUIDString(row.AccountID), AppID: pgUUIDString(row.AppID), BucketID: pgUUIDString(row.BucketID),
			Operation: row.Operation, RetryAt: row.RetryAt.Time, LeaseActive: row.LeaseActive,
		}
		operatorMultipartFailure(&item, row.FirstFailedAt.Time, row.LastErrorCode)
		items = append(items, item)
	}
	return operatorMultipartPage(backend, items, limit, offset, cooldown.Time), nil
}

func (m *MemStore) ListOperatorMultipartRecovery(ctx context.Context, backend string, limit, offset int) (api.OperatorMultipartRecoveryResponse, error) {
	if !validOperatorMultipartPage(backend, limit, offset) {
		return api.OperatorMultipartRecoveryResponse{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return api.OperatorMultipartRecoveryResponse{}, err
	}
	items := make([]api.OperatorMultipartRecoveryItem, 0)
	now := m.clock()
	for _, u := range m.objectMultipartUploads {
		if m.objectBuckets[u.BucketID].BackendID != backend {
			continue
		}
		operation, retryAt := u.State, u.RetryAt
		if u.State == ObjectMultipartActive && !u.ExpiresAt.After(now) {
			operation, retryAt = ObjectMultipartAborting, u.ExpiresAt
		} else if !validObjectMultipartOperation(operation) {
			continue
		}
		item := api.OperatorMultipartRecoveryItem{
			UploadID: u.ID, AccountID: u.AccountID, AppID: u.AppID, BucketID: u.BucketID,
			Operation: operation, RetryAt: retryAt, LeaseActive: u.LeaseUntil.After(now),
		}
		operatorMultipartFailure(&item, u.recoveryFirstFailedAt, u.LastErrorCode)
		items = append(items, item)
	}
	orderTime := func(item api.OperatorMultipartRecoveryItem) time.Time {
		if item.FirstFailedAt != nil {
			return *item.FirstFailedAt
		}
		return item.RetryAt
	}
	sort.Slice(items, func(i, j int) bool {
		if a, b := orderTime(items[i]), orderTime(items[j]); !a.Equal(b) {
			return a.Before(b)
		}
		return items[i].UploadID < items[j].UploadID
	})
	var cooldownUntil time.Time
	if slot := m.objectMultipartRecoverySlots[backend]; slot.cooling && slot.until.After(now) {
		cooldownUntil = slot.until
	}
	return operatorMultipartPage(backend, items[min(offset, len(items)):], limit, offset, cooldownUntil), nil
}

func operatorMultipartRetryAudit(req OperatorMultipartRetry, record api.OperatorMultipartRetryResponse, accountID uuid.UUID, appID, bucketID string) (AuditLog, error) {
	data, err := json.Marshal(map[string]any{
		"actor": req.ActorID, "reason": req.Reason, "upload_id": record.UploadID, "backend_id": record.BackendID,
		"app_id": appID, "bucket_id": bucketID, "operation": req.Operation, "previous_retry_at": req.ExpectedRetryAt.UTC(),
		"retry_at": record.RetryAt.UTC(),
	})
	if err != nil {
		return AuditLog{}, err
	}
	entry := AuditLog{ID: uuid.New(), AccountID: &accountID, Actor: req.ActorID, ReceivedAt: record.RetryAt, TraceID: req.TraceID,
		Kind: "operator.action.object_multipart_retry", Data: data}
	entry.Data, err = auditLogDataWithTrace(entry)
	return entry, err
}

func (s *PgStore) AdvanceOperatorMultipartRetry(ctx context.Context, req OperatorMultipartRetry) (api.OperatorMultipartRetryResponse, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return api.OperatorMultipartRetryResponse{}, mapErr(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	row, err := sqlc.New().OperatorObjectMultipartRetry(ctx, tx, sqlc.OperatorObjectMultipartRetryParams{
		UploadID: pgtype.UUID{Bytes: req.UploadID, Valid: true}, Operation: req.Operation,
		ExpectedRetryAt: pgtype.Timestamptz{Time: req.ExpectedRetryAt, Valid: true}, PauseInitiation: req.PauseInitiation,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return api.OperatorMultipartRetryResponse{}, ErrConflict
	}
	if err != nil {
		return api.OperatorMultipartRetryResponse{}, mapErr(err)
	}
	record := api.OperatorMultipartRetryResponse{BackendID: row.BackendID, UploadID: req.UploadID.String(), RetryAt: row.RetryAt.Time}
	entry, err := operatorMultipartRetryAudit(req, record, uuid.UUID(row.AccountID.Bytes), pgUUIDString(row.AppID), pgUUIDString(row.BucketID))
	if err != nil {
		return api.OperatorMultipartRetryResponse{}, err
	}
	if err := s.insertAuditLogTx(ctx, tx, entry); err != nil {
		return api.OperatorMultipartRetryResponse{}, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return api.OperatorMultipartRetryResponse{}, mapErr(err)
	}
	return record, nil
}

func (m *MemStore) AdvanceOperatorMultipartRetry(ctx context.Context, req OperatorMultipartRetry) (api.OperatorMultipartRetryResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return api.OperatorMultipartRetryResponse{}, err
	}
	u, found := m.objectMultipartUploads[req.UploadID.String()]
	now := m.clock()
	if !found || u.State != req.Operation || !validObjectMultipartOperation(u.State) ||
		!u.RetryAt.Equal(req.ExpectedRetryAt) || !u.RetryAt.After(now) || u.LeaseUntil.After(now) ||
		(req.PauseInitiation && u.State == ObjectMultipartInitiating && u.ExpiresAt.After(now)) ||
		(u.LastErrorCode != "temporary" && u.LastErrorCode != "configuration") ||
		u.PartURLUnsafeUntil.After(now) || m.multipartTransfersPendingLocked(u.ID) {
		return api.OperatorMultipartRetryResponse{}, ErrConflict
	}
	accountID, err := uuid.Parse(u.AccountID)
	if err != nil {
		return api.OperatorMultipartRetryResponse{}, err
	}
	record := api.OperatorMultipartRetryResponse{BackendID: m.objectBuckets[u.BucketID].BackendID, UploadID: u.ID, RetryAt: now.UTC()}
	entry, err := operatorMultipartRetryAudit(req, record, accountID, u.AppID, u.BucketID)
	if err != nil {
		return api.OperatorMultipartRetryResponse{}, err
	}
	u.RetryAt = record.RetryAt
	m.objectMultipartUploads[u.ID] = u
	m.appendAuditLogLocked(entry)
	return record, nil
}
