package agents

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrSandboxCLIApp means a linked app was unavailable for delegation.
var ErrSandboxCLIApp = errors.New("sandbox CLI app unavailable")

// SandboxCLIApp is the personal app the live sandbox can read, if any.
type SandboxCLIApp struct {
	ID     string
	Slug   string
	Status string
}

// SandboxCLIBinding verifies the live placement and returns its optional app.
func (s *Store) SandboxCLIBinding(ctx context.Context, accountID, sandboxID, nodeID, instance string) (SandboxCLIApp, error) {
	row, err := s.q.ResolveSandboxCLI(ctx, s.pool, sqlc.ResolveSandboxCLIParams{
		SessionID: sandboxID, AccountID: accountID, NodeID: nodeID, InstanceID: instance,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxCLIApp{}, ErrNotFound
	}
	if err != nil {
		return SandboxCLIApp{}, fmt.Errorf("resolve sandbox CLI binding: %w", err)
	}
	return SandboxCLIApp{ID: row.AppID, Slug: row.Slug, Status: row.AppStatus}, nil
}
