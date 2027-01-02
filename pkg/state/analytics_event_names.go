package state

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ErrAnalyticsEventNameLimit and ErrAnalyticsPropertyKeyLimit: the names
// would exceed the environment's bound; nothing was registered.
var (
	ErrAnalyticsEventNameLimit   = errors.New("state: analytics event name limit reached")
	ErrAnalyticsPropertyKeyLimit = errors.New("state: analytics property key limit reached")
)

// AnalyticsNameRegistration registers event names and property keys ahead of
// the first event that carries them. An anonymous visitor's event can only
// use registered ones (ADR-20261220100138 §3).
type AnalyticsNameRegistration struct {
	Scope                     FeatureFlagScope
	Events, Properties        []string
	MaxNames, MaxPropertyKeys int
}

// AnalyticsNameStore registers analytics names all or nothing; names that are
// already registered are left alone.
type AnalyticsNameStore interface {
	RegisterAnalyticsNames(ctx context.Context, in AnalyticsNameRegistration) error
}

// RegisterAnalyticsNames implements AnalyticsNameStore.
func (s *PgStore) RegisterAnalyticsNames(ctx context.Context, in AnalyticsNameRegistration) error {
	acct, env := uuidToPgtype(in.Scope.AccountID), uuidToPgtype(in.Scope.EnvironmentID)
	if !acct.Valid || !env.Valid {
		return fmt.Errorf("analytics names: invalid scope")
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		// A stable order keeps concurrent registrations from deadlocking.
		for _, name := range slices.Sorted(slices.Values(in.Events)) {
			if _, err := q.AddFlagEventName(ctx, tx, sqlc.AddFlagEventNameParams{EnvironmentID: env, Name: name, AccountID: acct, MaxNames: int64(in.MaxNames)}); err != nil {
				return fmt.Errorf("analytics names: event: %w", err)
			}
		}
		if err := q.KeepFlagEventNames(ctx, tx, sqlc.KeepFlagEventNamesParams{EnvironmentID: env, Names: in.Events}); err != nil {
			return fmt.Errorf("analytics names: keep events: %w", err)
		}
		for _, key := range slices.Sorted(slices.Values(in.Properties)) {
			if _, err := q.AddAnalyticsPropertyKey(ctx, tx, sqlc.AddAnalyticsPropertyKeyParams{EnvironmentID: env, Key: key, MaxKeys: int64(in.MaxPropertyKeys)}); err != nil {
				return fmt.Errorf("analytics names: property key: %w", err)
			}
		}
		// An insert past the bound adds no row, so a missing name means the
		// environment is full: roll the whole registration back.
		names, err := q.FlagEventNamesKnown(ctx, tx, sqlc.FlagEventNamesKnownParams{EnvironmentID: env, Names: in.Events})
		if err != nil {
			return fmt.Errorf("analytics names: known events: %w", err)
		}
		if len(names) != len(in.Events) {
			return ErrAnalyticsEventNameLimit
		}
		keys, err := q.AnalyticsPropertyKeysKnown(ctx, tx, sqlc.AnalyticsPropertyKeysKnownParams{EnvironmentID: env, Keys: in.Properties})
		if err != nil {
			return fmt.Errorf("analytics names: known property keys: %w", err)
		}
		if len(keys) != len(in.Properties) {
			return ErrAnalyticsPropertyKeyLimit
		}
		return nil
	})
}
