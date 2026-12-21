// adr: 20261218082208
package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var _ SecretSyncStore = (*PgStore)(nil)

func secretSyncFromRow(r sqlc.SecretSync) SecretSync {
	return SecretSync{
		ID: pgUUIDString(r.ID), AccountID: pgUUIDString(r.AccountID), Provider: r.Provider, SourceRef: r.SourceRef,
		TargetKind: r.TargetKind, AppID: pgUUIDString(r.AppID), Scope: r.Scope.String,
		ProjectEnvironmentID: pgUUIDString(r.ProjectEnvironmentID), SecretGroupID: pgUUIDString(r.SecretGroupID),
		KeyPrefix: r.KeyPrefix, OnlyKeys: slices.Clone(r.OnlyKeys), RestartOnChange: r.RestartOnChange,
		TokenSealed: slices.Clone(r.TokenSealed), WebhookSecretSealed: slices.Clone(r.WebhookSecretSealed),
		IntervalSeconds: int(r.IntervalSeconds),
		Status:          r.Status, AppliedDigest: r.AppliedDigest, LastErrorCode: r.LastErrorCode,
		LastChangedKeys: slices.Clone(r.LastChangedKeys),
		LastRunAt:       timestamptzToTime(r.LastRunAt), LastSuccessAt: timestamptzToTime(r.LastSuccessAt),
		FailingSince: timestamptzToTime(r.FailingSince), NextRunAt: timestamptzToTime(r.NextRunAt),
		FailureNotifiedAt: timestamptzToTime(r.FailureNotifiedAt),
		CreatedBy:         pgUUIDString(r.CreatedBy), CreatedAt: timestamptzToTime(r.CreatedAt), UpdatedAt: timestamptzToTime(r.UpdatedAt),
	}
}

func secretSyncUUID(id string) pgtype.UUID {
	if id == "" {
		return pgtype.UUID{}
	}
	return mustPgUUID(id)
}

func secretSyncTime(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
}

func (s *PgStore) CreateSecretSync(ctx context.Context, sync SecretSync, max int) (SecretSync, error) {
	// max 0 is a plan without syncs (Free): the limit error, not a bad argument.
	if !sync.valid() || max < 0 {
		return SecretSync{}, ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return SecretSync{}, fmt.Errorf("state: begin secret sync create: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q, account := sqlc.New(), mustPgUUID(sync.AccountID)
	if err := q.LockSecretSyncOwner(ctx, tx, account); err != nil {
		return SecretSync{}, mapErr(err)
	}
	count, err := q.CountSecretSyncs(ctx, tx, account)
	if err != nil {
		return SecretSync{}, mapErr(err)
	}
	if count >= int64(max) {
		return SecretSync{}, ErrSecretSyncLimit
	}
	only := sync.OnlyKeys
	if only == nil {
		only = []string{}
	}
	row, err := q.InsertSecretSync(ctx, tx, sqlc.InsertSecretSyncParams{
		AccountID: account, Provider: sync.Provider, SourceRef: sync.SourceRef, TargetKind: sync.TargetKind,
		AppID: secretSyncUUID(sync.AppID), Scope: optText(sync.Scope),
		ProjectEnvironmentID: secretSyncUUID(sync.ProjectEnvironmentID), SecretGroupID: secretSyncUUID(sync.SecretGroupID),
		KeyPrefix: sync.KeyPrefix, OnlyKeys: only, RestartOnChange: sync.RestartOnChange,
		TokenSealed: sync.TokenSealed, IntervalSeconds: int32(sync.IntervalSeconds), CreatedBy: secretSyncUUID(sync.CreatedBy),
	})
	if err != nil {
		return SecretSync{}, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return SecretSync{}, fmt.Errorf("state: commit secret sync create: %w", err)
	}
	return secretSyncFromRow(row), nil
}

func (s *PgStore) GetSecretSync(ctx context.Context, accountID, id string) (SecretSync, error) {
	if !validUUID(accountID) || !validUUID(id) {
		return SecretSync{}, ErrNotFound
	}
	row, err := sqlc.New().GetSecretSync(ctx, s.pool, sqlc.GetSecretSyncParams{AccountID: mustPgUUID(accountID), ID: mustPgUUID(id)})
	if err != nil {
		return SecretSync{}, mapErr(err)
	}
	return secretSyncFromRow(row), nil
}

func (s *PgStore) ListSecretSyncs(ctx context.Context, accountID string) ([]SecretSync, error) {
	rows, err := sqlc.New().ListSecretSyncs(ctx, s.pool, mustPgUUID(accountID))
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]SecretSync, 0, len(rows))
	for _, r := range rows {
		out = append(out, secretSyncFromRow(r))
	}
	return out, nil
}

func (s *PgStore) DeleteSecretSync(ctx context.Context, accountID, id string) error {
	if !validUUID(accountID) || !validUUID(id) {
		return ErrNotFound
	}
	n, err := sqlc.New().DeleteSecretSync(ctx, s.pool, sqlc.DeleteSecretSyncParams{AccountID: mustPgUUID(accountID), ID: mustPgUUID(id)})
	return secretSyncRows(n, err)
}

func (s *PgStore) SetSecretSyncToken(ctx context.Context, accountID, id string, sealed []byte) error {
	if len(sealed) == 0 {
		return ErrInvalidArgument
	}
	if !validUUID(accountID) || !validUUID(id) {
		return ErrNotFound
	}
	n, err := sqlc.New().SetSecretSyncToken(ctx, s.pool, sqlc.SetSecretSyncTokenParams{TokenSealed: sealed, AccountID: mustPgUUID(accountID), ID: mustPgUUID(id)})
	return secretSyncRows(n, err)
}

func (s *PgStore) SetSecretSyncWebhookSecret(ctx context.Context, accountID, id string, sealed []byte) error {
	if len(sealed) == 0 {
		return ErrInvalidArgument
	}
	if !validUUID(accountID) || !validUUID(id) {
		return ErrNotFound
	}
	n, err := sqlc.New().SetSecretSyncWebhookSecret(ctx, s.pool, sqlc.SetSecretSyncWebhookSecretParams{
		WebhookSecretSealed: sealed, AccountID: mustPgUUID(accountID), ID: mustPgUUID(id)})
	return secretSyncRows(n, err)
}

func (s *PgStore) GetSecretSyncByID(ctx context.Context, id string) (SecretSync, error) {
	if !validUUID(id) {
		return SecretSync{}, ErrNotFound
	}
	row, err := sqlc.New().GetSecretSyncByID(ctx, s.pool, mustPgUUID(id))
	if err != nil {
		return SecretSync{}, mapErr(err)
	}
	return secretSyncFromRow(row), nil
}

func (s *PgStore) MarkSecretSyncDue(ctx context.Context, accountID, id string) error {
	if !validUUID(accountID) || !validUUID(id) {
		return ErrNotFound
	}
	n, err := sqlc.New().MarkSecretSyncDue(ctx, s.pool, sqlc.MarkSecretSyncDueParams{AccountID: mustPgUUID(accountID), ID: mustPgUUID(id)})
	return secretSyncRows(n, err)
}

func (s *PgStore) ClaimDueSecretSyncs(ctx context.Context, owner string, now time.Time, lease time.Duration, limit int) ([]SecretSync, error) {
	if owner == "" || lease <= 0 || limit < 1 {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().ClaimDueSecretSyncs(ctx, s.pool, sqlc.ClaimDueSecretSyncsParams{
		Owner: owner, LeaseUntil: secretSyncTime(now.Add(lease)), Now: secretSyncTime(now), MaxRows: int32(limit),
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]SecretSync, 0, len(rows))
	for _, r := range rows {
		out = append(out, secretSyncFromRow(r))
	}
	return out, nil
}

func (s *PgStore) ClaimSecretSync(ctx context.Context, accountID, id, owner string, now time.Time, lease time.Duration) (SecretSync, error) {
	if owner == "" || lease <= 0 {
		return SecretSync{}, ErrInvalidArgument
	}
	if !validUUID(accountID) || !validUUID(id) {
		return SecretSync{}, ErrNotFound
	}
	row, err := sqlc.New().ClaimSecretSync(ctx, s.pool, sqlc.ClaimSecretSyncParams{
		Owner: owner, LeaseUntil: secretSyncTime(now.Add(lease)), AccountID: mustPgUUID(accountID), ID: mustPgUUID(id), Now: secretSyncTime(now),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// Missing and leased look alike here; tell them apart.
		if _, getErr := s.GetSecretSync(ctx, accountID, id); getErr != nil {
			return SecretSync{}, getErr
		}
		return SecretSync{}, ErrConflict
	}
	if err != nil {
		return SecretSync{}, mapErr(err)
	}
	return secretSyncFromRow(row), nil
}

func (s *PgStore) RecordSecretSyncRun(ctx context.Context, run SecretSyncRun) error {
	if !validUUID(run.SyncID) || run.LeaseOwner == "" {
		return ErrNotFound
	}
	changed := run.ChangedKeys
	if changed == nil {
		changed = []string{}
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		prev, err := q.LockSecretSyncForRun(ctx, tx, sqlc.LockSecretSyncForRunParams{ID: mustPgUUID(run.SyncID), LeaseOwner: run.LeaseOwner})
		if err != nil {
			return mapErr(err)
		}
		n, err := q.RecordSecretSyncRun(ctx, tx, sqlc.RecordSecretSyncRunParams{
			Status: run.Status, AppliedDigest: run.AppliedDigest, ErrorCode: run.ErrorCode, ChangedKeys: changed,
			At: secretSyncTime(run.At), Succeeded: run.Succeeded, NextRunAt: secretSyncTime(run.NextRunAt),
			ID: mustPgUUID(run.SyncID), LeaseOwner: run.LeaseOwner,
		})
		if err := secretSyncRows(n, err); err != nil {
			return err
		}
		typ := secretSyncEventType(prev.Status, prev.LastErrorCode, run)
		if typ == "" {
			return nil
		}
		return s.publishSecretSyncEvent(ctx, tx, prev, typ, run)
	})
}

// publishSecretSyncEvent publishes a run's event in the run's transaction.
// A stage with no project environment publishes nothing (ADR-20261207230000
// §5), as MemStore does.
func (s *PgStore) publishSecretSyncEvent(ctx context.Context, tx pgx.Tx, prev sqlc.LockSecretSyncForRunRow, typ string, run SecretSyncRun) error {
	sync := SecretSync{ID: run.SyncID, SourceRef: prev.SourceRef, TargetKind: prev.TargetKind, AppID: prev.AppID, Scope: prev.Scope}
	var environment pgtype.UUID
	producer := ""
	switch sync.TargetKind {
	case SecretSyncTargetApp:
		producer = eventcontract.AppProducer(sync.AppID)
		if !IsProductionScope(sync.Scope) {
			if prev.EnvironmentID == "" {
				return nil
			}
			environment = mustPgUUID(prev.EnvironmentID)
		}
	case SecretSyncTargetProjectEnvironment:
		// A non-production environment's events stay on its own bus.
		if !IsProductionScope(prev.ProjectEnvironmentSlug) && prev.ProjectEnvironmentID != "" {
			environment = mustPgUUID(prev.ProjectEnvironmentID)
		}
	}
	data, err := json.Marshal(secretSyncEventData(sync, prev.ProjectEnvironmentSlug, run))
	if err != nil {
		return fmt.Errorf("encode secret sync event: %w", err)
	}
	return mapErr(sqlc.New().PublishSecretSyncEvent(ctx, tx, sqlc.PublishSecretSyncEventParams{
		AccountID: prev.AccountID, Type: typ, Data: data, EnvironmentID: environment, Producer: producer,
	}))
}

func (s *PgStore) ListSecretSyncKeys(ctx context.Context, syncID string) ([]string, error) {
	if !validUUID(syncID) {
		return []string{}, nil
	}
	keys, err := sqlc.New().ListSecretSyncKeys(ctx, s.pool, mustPgUUID(syncID))
	if err != nil {
		return nil, mapErr(err)
	}
	return keys, nil
}

func (s *PgStore) ClaimSecretSyncKeys(ctx context.Context, syncID, target string, keys []string) error {
	if !validUUID(syncID) {
		return ErrNotFound
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("state: begin secret sync key claim: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := sqlc.New()
	for _, key := range keys {
		n, err := q.ClaimSecretSyncKey(ctx, tx, sqlc.ClaimSecretSyncKeyParams{SyncID: mustPgUUID(syncID), Target: target, Key: key})
		if err != nil {
			return mapErr(err)
		}
		if n == 0 {
			return ErrConflict
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("state: commit secret sync key claim: %w", err)
	}
	return nil
}

func (s *PgStore) ReleaseSecretSyncKeys(ctx context.Context, syncID string, keys []string) error {
	if !validUUID(syncID) || len(keys) == 0 {
		return nil
	}
	return mapErr(sqlc.New().ReleaseSecretSyncKeys(ctx, s.pool, sqlc.ReleaseSecretSyncKeysParams{SyncID: mustPgUUID(syncID), Keys: keys}))
}

func (s *PgStore) SecretSyncKeyOwners(ctx context.Context, target string) ([]SecretSyncKeyOwner, error) {
	rows, err := sqlc.New().SecretSyncKeyOwners(ctx, s.pool, target)
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]SecretSyncKeyOwner, 0, len(rows))
	for _, r := range rows {
		out = append(out, SecretSyncKeyOwner{Key: r.Key, SyncID: pgUUIDString(r.SyncID), Source: r.SourceRef})
	}
	return out, nil
}

func secretSyncRows(n int64, err error) error {
	if err != nil {
		return mapErr(err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) ListSecretSyncFailureNotices(ctx context.Context, failingBefore time.Time, after string, limit int) ([]SecretSync, error) {
	if limit < 1 {
		return nil, ErrInvalidArgument
	}
	if after == "" {
		after = "00000000-0000-0000-0000-000000000000"
	}
	if !validUUID(after) {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().ListSecretSyncFailureNotices(ctx, s.pool, sqlc.ListSecretSyncFailureNoticesParams{
		FailingBefore: secretSyncTime(failingBefore), After: mustPgUUID(after), PageLimit: int32(limit)})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]SecretSync, 0, len(rows))
	for _, r := range rows {
		out = append(out, secretSyncFromRow(r))
	}
	return out, nil
}

func (s *PgStore) ClaimSecretSyncFailureNotice(ctx context.Context, id string, failingBefore, at time.Time) (bool, error) {
	if !validUUID(id) {
		return false, nil
	}
	n, err := sqlc.New().ClaimSecretSyncFailureNotice(ctx, s.pool, sqlc.ClaimSecretSyncFailureNoticeParams{
		At: secretSyncTime(at), ID: mustPgUUID(id), FailingBefore: secretSyncTime(failingBefore)})
	if err != nil {
		return false, mapErr(err)
	}
	return n == 1, nil
}

func (s *PgStore) ReleaseSecretSyncFailureNotice(ctx context.Context, id string, at time.Time) error {
	if !validUUID(id) {
		return nil
	}
	return mapErr(sqlc.New().ReleaseSecretSyncFailureNotice(ctx, s.pool, sqlc.ReleaseSecretSyncFailureNoticeParams{
		ID: mustPgUUID(id), At: secretSyncTime(at)}))
}
