package secretpg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/secretd"
	"github.com/onebox-faas/faas/pkg/secretd/secretpg/sqlc"
)

var _ secretd.DeveloperExecStore = (*Store)(nil)

// DeveloperExecScopeProtected implements secretd.DeveloperExecStore.
func (s *Store) DeveloperExecScopeProtected(ctx context.Context, appID, scope string) (bool, error) {
	app, err := pgUUID(appID)
	if err != nil {
		return false, err
	}
	protected, err := s.q.DeveloperExecScopeProtected(ctx, s.db, sqlc.DeveloperExecScopeProtectedParams{AppID: app, Scope: scope})
	if err != nil {
		return false, fmt.Errorf("secretpg: environment protection: %w", err)
	}
	return protected, nil
}

// AppSecretKeysInScope implements secretd.DeveloperExecStore.
func (s *Store) AppSecretKeysInScope(ctx context.Context, appID, scope string) ([]string, error) {
	app, err := pgUUID(appID)
	if err != nil {
		return nil, err
	}
	keys, err := s.q.AppSecretKeysInScope(ctx, s.db, sqlc.AppSecretKeysInScopeParams{AppID: app, Scope: scope})
	if err != nil {
		return nil, fmt.Errorf("secretpg: scope keys: %w", err)
	}
	return keys, nil
}

// RecordDeveloperOpen implements secretd.DeveloperExecStore: under a
// per-person transaction lock it counts the person's opens since a time and
// appends the audit row only below limit.
func (s *Store) RecordDeveloperOpen(ctx context.Context, accountID, appID, scope, userID string, entries int, since time.Time, limit int) (bool, error) {
	account, err := pgUUID(accountID)
	if err != nil {
		return false, err
	}
	app, err := pgUUID(appID)
	if err != nil {
		return false, err
	}
	user, err := pgUUID(userID)
	if err != nil {
		return false, err
	}
	beginner, ok := s.db.(interface {
		Begin(context.Context) (pgx.Tx, error)
	})
	if !ok {
		return false, errors.New("secretpg: record env exec open: database handle cannot begin a transaction")
	}
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("secretpg: record env exec open: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := s.q.LockDeveloperOpens(ctx, tx, user); err != nil {
		return false, fmt.Errorf("secretpg: record env exec open: lock: %w", err)
	}
	n, err := s.q.CountDeveloperOpensSince(ctx, tx, sqlc.CountDeveloperOpensSinceParams{UserID: user, Since: pgTime(since)})
	if err != nil {
		return false, fmt.Errorf("secretpg: record env exec open: count: %w", err)
	}
	if int(n) >= limit {
		return false, nil
	}
	if err := s.q.InsertDeveloperOpenAudit(ctx, tx, sqlc.InsertDeveloperOpenAuditParams{
		AccountID: account, AppID: app, Scope: scope, UserID: user, Entries: int32(min(entries, 1<<30)),
	}); err != nil {
		return false, fmt.Errorf("secretpg: record env exec open: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("secretpg: record env exec open: commit: %w", err)
	}
	return true, nil
}

// DeveloperOpensSince implements secretd.DeveloperExecStore.
func (s *Store) DeveloperOpensSince(ctx context.Context, userID string, since time.Time) (int, error) {
	user, err := pgUUID(userID)
	if err != nil {
		return 0, err
	}
	n, err := s.q.CountDeveloperOpensSince(ctx, s.db, sqlc.CountDeveloperOpensSinceParams{UserID: user, Since: pgTime(since)})
	if err != nil {
		return 0, fmt.Errorf("secretpg: count env exec opens: %w", err)
	}
	return int(n), nil
}
