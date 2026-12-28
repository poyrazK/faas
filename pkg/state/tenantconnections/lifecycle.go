package tenantconnections

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/tenantconnections/sqlc"
)

// Refresh is a claimed grant to renew. Its sealed fields open only in
// outboundd.
type Refresh struct {
	ConnectionID, LeaseID, AccountID, Provider, ClientID string
	Scopes                                               []string
	ClientSecretSealed, TokensSealed                     []byte
}

// ClaimRefresh takes the next grant that expires within a time.
func (s *Store) ClaimRefresh(ctx context.Context, within, lease time.Duration) (Refresh, bool, error) {
	id := uuid.NewString()
	r, err := s.q.ClaimRefresh(ctx, s.pool, sqlc.ClaimRefreshParams{LeaseID: id, LeaseSec: int32(lease / time.Second), WithinSec: int32(within / time.Second)})
	if errors.Is(err, pgx.ErrNoRows) {
		return Refresh{}, false, nil
	}
	if err != nil {
		return Refresh{}, false, fmt.Errorf("claim refresh: %w", err)
	}
	return Refresh{ConnectionID: r.ID, LeaseID: id, AccountID: r.AccountID, Provider: r.Provider, ClientID: r.ClientID, Scopes: r.Scopes,
		ClientSecretSealed: r.ClientSecretSealed, TokensSealed: r.TokensSealed}, true, nil
}

// ClaimRefreshOf takes one grant at a known generation, unless it was
// connected or renewed within quiet.
func (s *Store) ClaimRefreshOf(ctx context.Context, connectionID string, generation int64, quiet, lease time.Duration) (Refresh, bool, error) {
	id := uuid.NewString()
	r, err := s.q.ClaimRefreshOf(ctx, s.pool, sqlc.ClaimRefreshOfParams{ID: connectionID, Generation: generation, LeaseID: id,
		LeaseSec: int32(lease / time.Second), QuietSec: int32(quiet / time.Second)})
	if errors.Is(err, pgx.ErrNoRows) {
		return Refresh{}, false, nil
	}
	if err != nil {
		return Refresh{}, false, fmt.Errorf("claim refresh of a connection: %w", err)
	}
	return Refresh{ConnectionID: r.ID, LeaseID: id, AccountID: r.AccountID, Provider: r.Provider, ClientID: r.ClientID, Scopes: r.Scopes,
		ClientSecretSealed: r.ClientSecretSealed, TokensSealed: r.TokensSealed}, true, nil
}

// FinishRefresh stores the renewed tokens. ErrLinkUsed means the grant was
// revoked or the lease lapsed: the new tokens belong to nobody.
func (s *Store) FinishRefresh(ctx context.Context, r Refresh, tokens []byte, expiresAt *time.Time) error {
	n, err := s.q.FinishRefresh(ctx, s.pool, sqlc.FinishRefreshParams{ID: r.ConnectionID, LeaseID: r.LeaseID, TokensSealed: tokens, ExpiresAt: timestamp(expiresAt)})
	return held(n, err, "finish refresh")
}

// PostponeRefresh gives the grant back unchanged, to try again after wait.
func (s *Store) PostponeRefresh(ctx context.Context, r Refresh, wait time.Duration) error {
	n, err := s.q.PostponeRefresh(ctx, s.pool, sqlc.PostponeRefreshParams{ID: r.ConnectionID, LeaseID: r.LeaseID, WaitSec: int32(wait / time.Second)})
	return held(n, err, "postpone refresh")
}

// EndRefresh ends a grant the provider no longer honours, or may not.
func (s *Store) EndRefresh(ctx context.Context, r Refresh, reason string) error {
	n, err := s.q.EndRefresh(ctx, s.pool, sqlc.EndRefreshParams{ID: r.ConnectionID, LeaseID: r.LeaseID, Reason: reason})
	return held(n, err, "end refresh")
}

func held(n int64, err error, what string) error {
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if n == 0 {
		return ErrLinkUsed
	}
	return nil
}

// ExpireGrants ends grants that lapsed and refreshes whose answer was lost,
// and returns how many.
func (s *Store) ExpireGrants(ctx context.Context) (int, error) {
	rows, err := s.q.ExpireGrants(ctx, s.pool)
	if err != nil {
		return 0, fmt.Errorf("expire grants: %w", err)
	}
	return len(rows), nil
}

// Revocation is a grant to end at its provider.
type Revocation struct {
	ID, ConnectionID, AccountID, Provider string
	TokensSealed                          []byte
}

// ClaimRevocation takes the next due revocation and schedules its retry.
func (s *Store) ClaimRevocation(ctx context.Context) (Revocation, bool, error) {
	r, err := s.q.ClaimRevocation(ctx, s.pool)
	if errors.Is(err, pgx.ErrNoRows) {
		return Revocation{}, false, nil
	}
	if err != nil {
		return Revocation{}, false, fmt.Errorf("claim revocation: %w", err)
	}
	return Revocation{ID: r.ID, ConnectionID: r.ConnectionID, AccountID: r.AccountID, Provider: r.Provider, TokensSealed: r.TokensSealed}, true, nil
}

// SharesGrant reports whether the connection's tenant has another live one
// through the same OAuth client at one of the providers.
func (s *Store) SharesGrant(ctx context.Context, connectionID, clientID string, providers []string) (bool, error) {
	shared, err := s.q.SharesGrant(ctx, s.pool, sqlc.SharesGrantParams{ConnectionID: connectionID, ClientID: clientID, Providers: providers})
	if err != nil {
		return false, fmt.Errorf("look for a shared grant: %w", err)
	}
	return shared, nil
}

// FinishRevocation deletes the tokens.
func (s *Store) FinishRevocation(ctx context.Context, id string) error {
	if err := s.q.DeleteRevocation(ctx, s.pool, id); err != nil {
		return fmt.Errorf("finish revocation: %w", err)
	}
	return nil
}

// ExpireRevocations deletes tokens the provider would not take back within
// keep, and returns how many.
func (s *Store) ExpireRevocations(ctx context.Context, keep time.Duration) (int, error) {
	n, err := s.q.ExpireRevocations(ctx, s.pool, int32(keep/time.Second))
	if err != nil {
		return 0, fmt.Errorf("expire revocations: %w", err)
	}
	return int(n), nil
}
