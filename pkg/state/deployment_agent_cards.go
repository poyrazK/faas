package state

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentcard"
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

// saveCandidateAgentCardTx stores a new GitOps candidate's agent card: the
// one of the build it reuses, or the one its reviewed source declares. An
// image has no manifest and so no card.
func saveCandidateAgentCardTx(ctx context.Context, tx pgx.Tx, candidate pgtype.UUID, buildArtifactID string, card []byte) error {
	q := sqlc.New()
	if buildArtifactID != "" {
		if err := q.CopyBuildArtifactAgentCard(ctx, tx, sqlc.CopyBuildArtifactAgentCardParams{ArtifactID: mustPgUUID(buildArtifactID), DeploymentID: candidate}); err != nil {
			return fmt.Errorf("copy agent card of reused build: %w", err)
		}
		return nil
	}
	if len(card) == 0 {
		return nil
	}
	decoded, err := agentcard.Decode(card)
	if err != nil {
		return fmt.Errorf("%w: agent card: %w", ErrInvalidArgument, err)
	}
	if err := q.SaveDeploymentAgentCard(ctx, tx, sqlc.SaveDeploymentAgentCardParams{Card: card, Search: agentcard.Search(decoded), DeploymentID: candidate}); err != nil {
		return fmt.Errorf("save candidate agent card: %w", err)
	}
	return nil
}
