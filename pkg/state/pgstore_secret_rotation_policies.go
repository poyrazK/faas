// adr: 20261205144951
package state

import (
	"context"
	"fmt"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func (s *PgStore) SetSecretRotationPolicy(ctx context.Context, p SecretRotationPolicy, max int) (SecretRotationPolicy, error) {
	if !validSecretRotationTarget(p) || p.EveryDays < 1 || p.EveryDays > 3650 {
		return SecretRotationPolicy{}, ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return SecretRotationPolicy{}, fmt.Errorf("state: begin secret rotation policy: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q, account, target := sqlc.New(), mustPgUUID(p.AccountID), pgUUIDOrNull(p.TargetID)
	if err := q.LockSecretRotationPolicies(ctx, tx, account); err != nil {
		return SecretRotationPolicy{}, mapErr(err)
	}
	exists, err := q.SecretRotationPolicyExists(ctx, tx, sqlc.SecretRotationPolicyExistsParams{
		AccountID: account, TargetKind: p.TargetKind, TargetID: target, Scope: p.Scope, Key: p.Key,
	})
	if err != nil {
		return SecretRotationPolicy{}, mapErr(err)
	}
	if !exists {
		count, err := q.CountSecretRotationPolicies(ctx, tx, account)
		if err != nil {
			return SecretRotationPolicy{}, mapErr(err)
		}
		if int(count) >= max {
			return SecretRotationPolicy{}, ErrSecretRotationPolicyLimit
		}
	}
	row, err := q.UpsertSecretRotationPolicy(ctx, tx, sqlc.UpsertSecretRotationPolicyParams{
		AccountID: account, TargetKind: p.TargetKind, TargetID: target, Scope: p.Scope, Key: p.Key,
		EveryDays: int32(p.EveryDays), CreatedBy: pgUUIDOrNull(p.CreatedBy),
	})
	if err != nil {
		return SecretRotationPolicy{}, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return SecretRotationPolicy{}, fmt.Errorf("state: commit secret rotation policy: %w", err)
	}
	p.EveryDays = int(row.EveryDays)
	p.CreatedAt, p.UpdatedAt = timestamptzToTime(row.CreatedAt), timestamptzToTime(row.UpdatedAt)
	return p, nil
}

func (s *PgStore) DeleteSecretRotationPolicy(ctx context.Context, p SecretRotationPolicy) error {
	n, err := sqlc.New().DeleteSecretRotationPolicy(ctx, s.pool, sqlc.DeleteSecretRotationPolicyParams{
		AccountID: mustPgUUID(p.AccountID), TargetKind: p.TargetKind, TargetID: pgUUIDOrNull(p.TargetID), Scope: p.Scope, Key: p.Key,
	})
	if err != nil {
		return mapErr(err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) ListSecretRotationPolicies(ctx context.Context, accountID string) ([]SecretRotationPolicy, error) {
	rows, err := sqlc.New().ListSecretRotationPolicies(ctx, s.pool, mustPgUUID(accountID))
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]SecretRotationPolicy, 0, len(rows))
	for _, row := range rows {
		out = append(out, SecretRotationPolicy{
			AccountID: pgUUIDString(row.AccountID), TargetKind: row.TargetKind, TargetID: pgUUIDStringOrEmpty(row.TargetID),
			Scope: row.Scope, Key: row.Key, EveryDays: int(row.EveryDays),
			CreatedAt: timestamptzToTime(row.CreatedAt), UpdatedAt: timestamptzToTime(row.UpdatedAt),
		})
	}
	sortSecretRotationPolicies(out)
	return out, nil
}

func (s *PgStore) ListSecretRotationPolicyOwners(ctx context.Context, after string, limit int) ([]string, error) {
	if after == "" {
		after = "00000000-0000-0000-0000-000000000000"
	}
	rows, err := sqlc.New().ListSecretRotationPolicyOwners(ctx, s.pool, sqlc.ListSecretRotationPolicyOwnersParams{After: mustPgUUID(after), Lim: int32(limit)})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]string, 0, len(rows))
	for _, id := range rows {
		out = append(out, pgUUIDString(id))
	}
	return out, nil
}
