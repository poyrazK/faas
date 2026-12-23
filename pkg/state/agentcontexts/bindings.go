package agentcontexts

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts/sqlc"
)

// SetBinding makes an app's AI binding inject name@version (0 is live)
// (ADR-20261218233807 §3). The package must resolve and its pinned text fit
// api.AgentContextInjectMaxBytes now; a binding to live can still outgrow
// it, which calls then refuse. ErrNotFound covers a missing package or
// binding, or a binding not on an AI integration.
func (s *Store) SetBinding(ctx context.Context, accountID, appID, integrationID, name string, version int) (api.AgentContextBinding, error) {
	res, _, err := s.Pinned(ctx, accountID, name, version)
	if err != nil {
		return api.AgentContextBinding{}, err
	}
	acct, err := id(accountID)
	if err != nil {
		return api.AgentContextBinding{}, err
	}
	app, err := id(appID)
	if err != nil {
		return api.AgentContextBinding{}, err
	}
	integration, err := id(integrationID)
	if err != nil {
		return api.AgentContextBinding{}, err
	}
	row, err := s.q.UpsertBinding(ctx, s.pool, sqlc.UpsertBindingParams{Package: name, Version: int32(version),
		Inject: api.AgentContextInjectPinned, AccountID: acct, AppID: app, IntegrationID: integration})
	if errors.Is(err, pgx.ErrNoRows) {
		return api.AgentContextBinding{}, ErrNotFound
	}
	if err != nil {
		return api.AgentContextBinding{}, fmt.Errorf("agentcontexts: set binding: %w", err)
	}
	return api.AgentContextBinding{IntegrationID: idString(row.IntegrationID), Context: api.AgentContextRefString(row.Package, int(row.Version)),
		Inject: row.Inject, PinnedTokens: res.PinnedTokens, UpdatedAt: row.UpdatedAt.Time}, nil
}

// DeleteBinding stops a binding injecting a context.
func (s *Store) DeleteBinding(ctx context.Context, accountID, appID, integrationID string) error {
	acct, err := id(accountID)
	if err != nil {
		return err
	}
	app, err := id(appID)
	if err != nil {
		return err
	}
	integration, err := id(integrationID)
	if err != nil {
		return err
	}
	n, err := s.q.DeleteBinding(ctx, s.pool, sqlc.DeleteBindingParams{AccountID: acct, AppID: app, IntegrationID: integration})
	if err != nil {
		return fmt.Errorf("agentcontexts: delete binding: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListBindings lists the account's context bindings by app and integration.
func (s *Store) ListBindings(ctx context.Context, accountID string) ([]api.AgentContextBinding, error) {
	acct, err := id(accountID)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListBindings(ctx, s.pool, acct)
	if err != nil {
		return nil, fmt.Errorf("agentcontexts: list bindings: %w", err)
	}
	out := make([]api.AgentContextBinding, 0, len(rows))
	for _, r := range rows {
		out = append(out, api.AgentContextBinding{App: r.Slug, IntegrationID: idString(r.IntegrationID), IntegrationName: r.IntegrationName,
			Context: api.AgentContextRefString(r.Package, int(r.Version)), Inject: r.Inject, UpdatedAt: r.UpdatedAt.Time})
	}
	return out, nil
}
