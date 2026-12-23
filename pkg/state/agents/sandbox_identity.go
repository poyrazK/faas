package agents

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SandboxIdentityEnabled reads the operator's switch for sandbox OIDC
// identities (ADR-20261223213000).
func (s *Store) SandboxIdentityEnabled(ctx context.Context) (bool, error) {
	return s.q.SandboxIdentityEnabled(ctx, s.pool)
}

// SandboxIdentityBinding is the identity the session running as instance on
// nodeID may mint tokens for; ErrNotFound when it has none, is not live
// there, or the platform or its account may not use identities now.
func (s *Store) SandboxIdentityBinding(ctx context.Context, accountID, sandboxID, nodeID, instance string) (string, error) {
	name, err := s.q.ResolveSandboxIdentity(ctx, s.pool, sqlc.ResolveSandboxIdentityParams{
		SessionID: sandboxID, AccountID: accountID, NodeID: nodeID, InstanceID: instance,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("resolve sandbox identity: %w", err)
	}
	return name, nil
}
