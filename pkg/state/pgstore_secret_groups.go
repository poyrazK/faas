// adr: 20261130214124
package state

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var _ SecretGroupStore = (*PgStore)(nil)
var _ SecretGroupStore = (*MemStore)(nil)

func (s *PgStore) CreateSecretGroup(ctx context.Context, group SecretGroup, max int) (SecretGroup, error) {
	if group.AccountID == "" || !ValidSecretGroupName(group.Name) || max < 1 {
		return SecretGroup{}, ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return SecretGroup{}, fmt.Errorf("state: begin secret group create: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q, account := sqlc.New(), mustPgUUID(group.AccountID)
	if err := q.LockSecretGroupOwner(ctx, tx, account); err != nil {
		return SecretGroup{}, mapErr(err)
	}
	count, err := q.CountSecretGroups(ctx, tx, account)
	if err != nil {
		return SecretGroup{}, mapErr(err)
	}
	if count >= int64(max) {
		if _, err := q.GetSecretGroup(ctx, tx, sqlc.GetSecretGroupParams{AccountID: account, Name: group.Name}); err == nil {
			return SecretGroup{}, ErrConflict
		}
		return SecretGroup{}, ErrSecretGroupLimit
	}
	row, err := q.InsertSecretGroup(ctx, tx, sqlc.InsertSecretGroupParams{
		AccountID: account, Name: group.Name, CreatedBy: mustPgUUID(group.CreatedBy),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return SecretGroup{}, ErrConflict
	}
	if err != nil {
		return SecretGroup{}, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return SecretGroup{}, fmt.Errorf("state: commit secret group create: %w", err)
	}
	return SecretGroup{
		ID: pgUUIDString(row.ID), AccountID: pgUUIDString(row.AccountID), Name: row.Name,
		CreatedBy: pgUUIDString(row.CreatedBy),
		CreatedAt: timestamptzToTime(row.CreatedAt), UpdatedAt: timestamptzToTime(row.UpdatedAt),
	}, nil
}

func (s *PgStore) GetSecretGroup(ctx context.Context, accountID, name string) (SecretGroup, error) {
	row, err := sqlc.New().GetSecretGroup(ctx, s.pool, sqlc.GetSecretGroupParams{AccountID: mustPgUUID(accountID), Name: name})
	if err != nil {
		return SecretGroup{}, mapErr(err)
	}
	return SecretGroup{
		ID: pgUUIDString(row.ID), AccountID: pgUUIDString(row.AccountID), Name: row.Name,
		CreatedBy: pgUUIDString(row.CreatedBy), KeyCount: int(row.KeyCount),
		CreatedAt: timestamptzToTime(row.CreatedAt), UpdatedAt: timestamptzToTime(row.UpdatedAt),
	}, nil
}

func (s *PgStore) ListSecretGroups(ctx context.Context, accountID string) ([]SecretGroup, error) {
	rows, err := sqlc.New().ListSecretGroups(ctx, s.pool, mustPgUUID(accountID))
	if err != nil {
		return nil, mapErr(err)
	}
	groups := make([]SecretGroup, 0, len(rows))
	for _, row := range rows {
		groups = append(groups, SecretGroup{
			ID: pgUUIDString(row.ID), AccountID: pgUUIDString(row.AccountID), Name: row.Name,
			CreatedBy: pgUUIDString(row.CreatedBy), KeyCount: int(row.KeyCount),
			CreatedAt: timestamptzToTime(row.CreatedAt), UpdatedAt: timestamptzToTime(row.UpdatedAt),
		})
	}
	return groups, nil
}

func (s *PgStore) DeleteSecretGroup(ctx context.Context, accountID, name string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("state: begin secret group delete: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q, account := sqlc.New(), mustPgUUID(accountID)
	groupID, err := q.LockSecretGroup(ctx, tx, sqlc.LockSecretGroupParams{AccountID: account, Name: name})
	if err != nil {
		return mapErr(err)
	}
	links, err := q.CountSecretGroupLinks(ctx, tx, groupID)
	if err != nil {
		return mapErr(err)
	}
	if links > 0 {
		return ErrSecretGroupLinked
	}
	deleted, err := q.DeleteSecretGroup(ctx, tx, sqlc.DeleteSecretGroupParams{AccountID: account, Name: name})
	if err != nil {
		return mapErr(err)
	}
	if deleted == 0 {
		return ErrNotFound
	}
	return mapErr(tx.Commit(ctx))
}

func (s *PgStore) SetSecretGroupValue(ctx context.Context, name string, value SecretGroupValue, max int) (SecretGroupValue, error) {
	if !validSecretGroupValue(value, max) {
		return SecretGroupValue{}, ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return SecretGroupValue{}, fmt.Errorf("state: begin secret group value: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q, account := sqlc.New(), mustPgUUID(value.AccountID)
	// The owner lock first, as LinkSecretGroup takes it, so a new key and a
	// link never race into one target receiving a key from two groups.
	if err := q.LockSecretGroupOwner(ctx, tx, account); err != nil {
		return SecretGroupValue{}, mapErr(err)
	}
	groupID, err := q.LockSecretGroup(ctx, tx, sqlc.LockSecretGroupParams{AccountID: account, Name: name})
	if err != nil {
		return SecretGroupValue{}, mapErr(err)
	}
	count, err := q.CountSecretGroupValues(ctx, tx, sqlc.CountSecretGroupValuesParams{Key: value.Key, GroupID: groupID})
	if err != nil {
		return SecretGroupValue{}, mapErr(err)
	}
	if !count.Exists && value.MustExist {
		return SecretGroupValue{}, ErrNotFound
	}
	if !count.Exists && count.Keys >= int64(max) {
		return SecretGroupValue{}, ErrSecretGroupKeyLimit
	}
	if !count.Exists {
		others, err := q.SecretGroupKeyConflict(ctx, tx, sqlc.SecretGroupKeyConflictParams{Key: value.Key, GroupID: groupID})
		if err != nil {
			return SecretGroupValue{}, mapErr(err)
		}
		if len(others) > 0 {
			return SecretGroupValue{}, &SecretGroupKeyConflict{Key: value.Key, OtherGroup: others[0]}
		}
	}
	row, err := q.UpsertSecretGroupValue(ctx, tx, sqlc.UpsertSecretGroupValueParams{
		GroupID: groupID, AccountID: account, Key: value.Key,
		Ciphertext: value.Ciphertext, Kid: value.Kid, ValueHash: value.ValueHash,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return SecretGroupValue{}, ErrNotFound
	}
	if err != nil {
		return SecretGroupValue{}, mapErr(err)
	}
	if err := q.TouchSecretGroup(ctx, tx, groupID); err != nil {
		return SecretGroupValue{}, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return SecretGroupValue{}, fmt.Errorf("state: commit secret group value: %w", err)
	}
	return SecretGroupValue{
		GroupID: pgUUIDString(groupID), AccountID: value.AccountID, Key: row.Key, Kid: row.Kid,
		ValueHash: row.ValueHash, SecretVersion: row.SecretVersion,
		CreatedAt: timestamptzToTime(row.CreatedAt), UpdatedAt: timestamptzToTime(row.UpdatedAt),
	}, nil
}

func (s *PgStore) DeleteSecretGroupValue(ctx context.Context, accountID, name, key string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return mapErr(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q, account := sqlc.New(), mustPgUUID(accountID)
	groupID, err := q.LockSecretGroup(ctx, tx, sqlc.LockSecretGroupParams{AccountID: account, Name: name})
	if err != nil {
		return mapErr(err)
	}
	deleted, err := q.DeleteSecretGroupValue(ctx, tx, sqlc.DeleteSecretGroupValueParams{GroupID: groupID, AccountID: account, Key: key})
	if err != nil {
		return mapErr(err)
	}
	if deleted == 0 {
		return ErrNotFound
	}
	if err := q.TouchSecretGroup(ctx, tx, groupID); err != nil {
		return mapErr(err)
	}
	return mapErr(tx.Commit(ctx))
}

func (s *PgStore) ListSecretGroupValues(ctx context.Context, accountID, name string) ([]SecretGroupValue, error) {
	q, account := sqlc.New(), mustPgUUID(accountID)
	group, err := q.GetSecretGroup(ctx, s.pool, sqlc.GetSecretGroupParams{AccountID: account, Name: name})
	if err != nil {
		return nil, mapErr(err)
	}
	rows, err := q.ListSecretGroupValues(ctx, s.pool, sqlc.ListSecretGroupValuesParams{GroupID: group.ID, AccountID: account})
	if err != nil {
		return nil, mapErr(err)
	}
	values := make([]SecretGroupValue, 0, len(rows))
	for _, row := range rows {
		values = append(values, SecretGroupValue{
			GroupID: pgUUIDString(group.ID), AccountID: accountID, Key: row.Key, Kid: row.Kid,
			ValueHash: row.ValueHash, SecretVersion: row.SecretVersion,
			CreatedAt: timestamptzToTime(row.CreatedAt), UpdatedAt: timestamptzToTime(row.UpdatedAt),
			ValueChangedAt: timestamptzToTime(row.ValueChangedAt),
		})
	}
	return values, nil
}
