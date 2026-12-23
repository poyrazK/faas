package state

import (
	"context"
	"fmt"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// AgentTestsPendingStore reports a release that imaged holds until the test
// cases of its hosted agents finish (ADR-20261223120000 §5).
type AgentTestsPendingStore interface {
	DeploymentAgentTestsPending(ctx context.Context, deploymentID string) (bool, error)
}

var _ AgentTestsPendingStore = (*PgStore)(nil)

// DeploymentAgentTestsPending implements AgentTestsPendingStore.
func (s *PgStore) DeploymentAgentTestsPending(ctx context.Context, deploymentID string) (bool, error) {
	pending, err := sqlc.New().DeploymentAgentTestsPending(ctx, s.pool, mustPgUUID(deploymentID))
	if err != nil {
		return false, fmt.Errorf("state: read pending agent tests: %w", err)
	}
	return pending, nil
}
