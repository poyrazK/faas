package state

import (
	"context"
	"fmt"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// AgentWaitStore reports a release that imaged holds until the images of its
// hosted agents are built and their test cases finish (ADR-20261223120000 §5,
// §6).
type AgentWaitStore interface {
	DeploymentWaitsForAgents(ctx context.Context, deploymentID string) (bool, error)
}

var _ AgentWaitStore = (*PgStore)(nil)

// DeploymentWaitsForAgents implements AgentWaitStore.
func (s *PgStore) DeploymentWaitsForAgents(ctx context.Context, deploymentID string) (bool, error) {
	waits, err := sqlc.New().DeploymentWaitsForAgents(ctx, s.pool, mustPgUUID(deploymentID))
	if err != nil {
		return false, fmt.Errorf("state: read a deployment's agent waits: %w", err)
	}
	return waits, nil
}
