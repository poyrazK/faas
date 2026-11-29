package secretpg

import (
	"context"
	"fmt"
	"time"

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

// RecordDeveloperOpen implements secretd.DeveloperExecStore.
func (s *Store) RecordDeveloperOpen(ctx context.Context, accountID, appID, scope, userID string, entries int) error {
	account, err := pgUUID(accountID)
	if err != nil {
		return err
	}
	app, err := pgUUID(appID)
	if err != nil {
		return err
	}
	user, err := pgUUID(userID)
	if err != nil {
		return err
	}
	if err := s.q.InsertDeveloperOpenAudit(ctx, s.db, sqlc.InsertDeveloperOpenAuditParams{
		AccountID: account, AppID: app, Scope: scope, UserID: user, Entries: int32(min(entries, 1<<30)),
	}); err != nil {
		return fmt.Errorf("secretpg: record env exec open: %w", err)
	}
	return nil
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
