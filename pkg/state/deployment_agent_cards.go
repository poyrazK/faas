package state

import (
	"context"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// DeploymentAgentCardStore copies the agent card (ADR-20261218143724 §2.1)
// of a deployment to one made from the same artifact without a build. A
// deployment without a card copies nothing.
type DeploymentAgentCardStore interface {
	CopyDeploymentAgentCard(ctx context.Context, from, to string) error
}

var _ DeploymentAgentCardStore = (*PgStore)(nil)

// CopyDeploymentAgentCard implements DeploymentAgentCardStore.
func (s *PgStore) CopyDeploymentAgentCard(ctx context.Context, from, to string) error {
	return mapErr(sqlc.New().CopyDeploymentAgentCard(ctx, s.pool, sqlc.CopyDeploymentAgentCardParams{
		FromDeployment: mustPgUUID(from), ToDeployment: mustPgUUID(to)}))
}
