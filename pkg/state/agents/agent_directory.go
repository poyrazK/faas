package agents

// ADR-20261218143724 slice 2: agent cards and the directory. A card is
// stored with the production deployment that declared it; the directory
// serves the card of each app's live production release.
import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/agentcard"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SaveAgentCard stores an encoded card with a production deployment of the
// account's app. It reports ErrNotFound when the deployment is not the
// app's.
func (s *Store) SaveAgentCard(ctx context.Context, accountID, appID, deploymentID string, card []byte) error {
	c, err := agentcard.Decode(card)
	if err != nil {
		return err
	}
	n, err := s.q.SaveAgentCard(ctx, s.pool, sqlc.SaveAgentCardParams{DeploymentID: eventID(deploymentID), AppID: eventID(appID),
		AccountID: eventID(accountID), Card: card, Search: agentcard.Search(c)})
	if err != nil {
		return fmt.Errorf("save agent card: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// DirectoryQuery pages the directory. Org scoping applies to a thread's
// search: it sees agents of its own app's organization, never its own app.
type DirectoryQuery struct {
	AccountID string
	// CallerEndpoint, when set, is the searching thread's endpoint.
	CallerEndpoint string
	App            string // one app's card only
	Query          string
	After          string
	Limit          int
}

// AgentDirectory returns cards in app slug order.
func (s *Store) AgentDirectory(ctx context.Context, q DirectoryQuery) ([]api.AgentDirectoryEntry, error) {
	p := sqlc.AgentDirectoryParams{AccountID: eventID(q.AccountID), Slug: q.App, After: q.After,
		Query: strings.ToLower(strings.TrimSpace(q.Query)), MaxRows: int32(q.Limit)}
	if q.CallerEndpoint != "" {
		caller, err := s.q.AgentDirectoryCaller(ctx, s.pool, sqlc.AgentDirectoryCallerParams{EndpointID: eventID(q.CallerEndpoint), AccountID: p.AccountID})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("directory caller: %w", err)
		}
		p.OrgScoped, p.OrgID, p.ExcludeApp = true, caller.OrgID, caller.ID
	}
	rows, err := s.q.AgentDirectory(ctx, s.pool, p)
	if err != nil {
		return nil, fmt.Errorf("agent directory: %w", err)
	}
	out := make([]api.AgentDirectoryEntry, 0, len(rows))
	for _, r := range rows {
		c, err := agentcard.Decode(r.Card)
		if err != nil {
			return nil, err
		}
		out = append(out, api.AgentDirectoryEntry{App: r.Slug, DeploymentID: r.DeploymentID.String(), Card: c})
	}
	return out, nil
}
