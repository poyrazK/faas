package apidserver

import (
	"context"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
)

type agentCardStore interface {
	SaveAgentCard(ctx context.Context, accountID, appID, deploymentID string, card []byte) error
	CopyAgentCard(ctx context.Context, fromDeployment, toDeployment string) error
}

func (s *server) agentCards() agentCardStore {
	if s.agentAPI == nil {
		return nil
	}
	cards, _ := s.agentAPI.Store.(agentCardStore)
	return cards
}

// manifestAgentCard is the manifest's checked agent.card, or nil. Every
// scope stores it: the directory serves only production releases, and a
// promotion into production copies the card of the release it promotes.
func manifestAgentCard(m *gregalemanifest.Manifest) ([]byte, *api.Problem) {
	if m == nil {
		return nil, nil
	}
	card, err := m.AgentCard()
	if err != nil {
		return nil, api.ErrValidation(err.Error())
	}
	return card, nil
}

// copyRetriedAgentCard gives a retry the card of the deployment it retries:
// a retry has no manifest to read it from.
func (s *server) copyRetriedAgentCard(ctx context.Context, from, to string) error {
	cards := s.agentCards()
	if cards == nil {
		return nil
	}
	return cards.CopyAgentCard(ctx, from, to)
}

// prepareSourceBuild runs once a source deployment is recorded and before
// its build is claimable: it stages Postgres Changes and stores the
// deployment's agent card (ADR-20261218143724 §2.1), which the directory
// serves once this release is live.
func (s *server) prepareSourceBuild(acct state.Account, app state.App, staged sourceRefManifestStaged) func(context.Context, state.Deployment) error {
	postgres := s.stagePostgresChangesForBuild(acct, app, staged)
	cards := s.agentCards()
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

// copyDeploymentAgentCard gives a deployment made from another one's
// artifact, without a build, that deployment's agent card
// (ADR-20261218143724 §2.1). Stores without cards have nothing to copy.
func copyDeploymentAgentCard(ctx context.Context, store any, from, to string) error {
	cards, ok := store.(state.DeploymentAgentCardStore)
	if !ok {
		return nil
	}
	if err := cards.CopyDeploymentAgentCard(ctx, from, to); err != nil {
		return fmt.Errorf("copy agent card: %w", err)
	}
	return nil
}
