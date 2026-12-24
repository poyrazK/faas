package agentcontexts

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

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
	agents, err := s.q.ListAgentBindings(ctx, s.pool, acct)
	if err != nil {
		return nil, fmt.Errorf("agentcontexts: list agent bindings: %w", err)
	}
	for _, r := range agents {
		out = append(out, api.AgentContextBinding{Agent: r.Name, Context: api.AgentContextRefString(r.Package, int(r.Version)),
			Inject: api.AgentContextInjectPinned, UpdatedAt: r.UpdatedAt.Time})
	}
	return out, nil
}

// SetAgentBinding makes every model call of a hosted agent's runs inject
// name@version (0 is live) (amendment 10). ErrNotFound covers a missing
// package, version or agent.
func (s *Store) SetAgentBinding(ctx context.Context, accountID, agent, name string, version int) (api.AgentContextBinding, error) {
	res, _, err := s.Pinned(ctx, accountID, name, version)
	if err != nil {
		return api.AgentContextBinding{}, err
	}
	acct, err := id(accountID)
	if err != nil {
		return api.AgentContextBinding{}, err
	}
	row, err := s.q.UpsertAgentBinding(ctx, s.pool, sqlc.UpsertAgentBindingParams{AccountID: acct, Name: agent, Package: name, Version: int32(version)})
	if errors.Is(err, pgx.ErrNoRows) {
		return api.AgentContextBinding{}, ErrNotFound
	}
	if err != nil {
		return api.AgentContextBinding{}, fmt.Errorf("agentcontexts: set agent binding: %w", err)
	}
	return api.AgentContextBinding{Agent: agent, Context: api.AgentContextRefString(row.Package, int(row.Version)),
		Inject: api.AgentContextInjectPinned, PinnedTokens: res.PinnedTokens, UpdatedAt: row.UpdatedAt.Time}, nil
}

// DeleteAgentBinding stops a hosted agent's calls injecting a context.
func (s *Store) DeleteAgentBinding(ctx context.Context, accountID, agent string) error {
	acct, err := id(accountID)
	if err != nil {
		return err
	}
	n, err := s.q.DeleteAgentBinding(ctx, s.pool, sqlc.DeleteAgentBindingParams{AccountID: acct, Name: agent})
	if err != nil {
		return fmt.Errorf("agentcontexts: delete agent binding: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// RecordAgentRunOutcomes gives the context runs of finished hosted agent
// runs their outcome, so canaries judge them without the builder reporting
// anything. An outcome the builder recorded stays.
func (s *Store) RecordAgentRunOutcomes(ctx context.Context, now time.Time, limit int) (int64, error) {
	n, err := s.q.RecordAgentRunOutcomes(ctx, s.pool, sqlc.RecordAgentRunOutcomesParams{
		Since: pgtype.Timestamptz{Time: now.Add(-agentRunOutcomeWindow), Valid: true}, Lim: int32(limit)})
	if err != nil {
		return 0, fmt.Errorf("agentcontexts: record agent run outcomes: %w", err)
	}
	return n, nil
}

// agentRunOutcomeWindow is how far back finished runs still get an outcome:
// well past the longest run and any pause of apid.
const agentRunOutcomeWindow = 72 * time.Hour
