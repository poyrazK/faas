package apidserver

import (
	"context"
	"fmt"

	"github.com/onebox-faas/faas/pkg/state"
)

type agentCardStore interface {
	SaveAgentCard(ctx context.Context, accountID, appID, deploymentID string, card []byte) error
}

// prepareSourceBuild runs once a source deployment is recorded and before
// its build is claimable: it stages Postgres Changes and stores the
// deployment's agent card (ADR-20261218143724 §2.1), which the directory
// serves once this release is live.
func (s *server) prepareSourceBuild(acct state.Account, app state.App, staged sourceRefManifestStaged) func(context.Context, state.Deployment) error {
	postgres := s.stagePostgresChangesForBuild(acct, app, staged)
	var cards agentCardStore
	if s.agentAPI != nil {
		cards, _ = s.agentAPI.Store.(agentCardStore)
	}
	if staged.agentCard == nil || cards == nil {
		return postgres
	}
	card := staged.agentCard
	return func(ctx context.Context, d state.Deployment) error {
		if postgres != nil {
			if err := postgres(ctx, d); err != nil {
				return err
			}
		}
		if err := cards.SaveAgentCard(ctx, acct.ID, app.ID, d.ID, card); err != nil {
			return fmt.Errorf("store agent card: %w", err)
		}
		return nil
	}
}
