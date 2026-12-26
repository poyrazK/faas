package agents

import (
	"context"
	"fmt"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SandboxSigningAllowed says whether the browser session running as instance
// on nodeID may have its requests signed (ADR-20261226130000).
func (s *Store) SandboxSigningAllowed(ctx context.Context, accountID, sandboxID, nodeID, instance string) (bool, error) {
	allowed, err := s.q.ResolveSandboxSigning(ctx, s.pool, sqlc.ResolveSandboxSigningParams{
		SessionID: sandboxID, AccountID: accountID, NodeID: nodeID, InstanceID: instance,
	})
	if err != nil {
		return false, fmt.Errorf("resolve sandbox signing: %w", err)
	}
	return allowed, nil
}
