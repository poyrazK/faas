package state

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// AgentGitHubActionsTrust is the GitHub Actions workflow whose OIDC token may
// be exchanged for a run token acting as the agent key KeyID
// (ADR-20261211105719). The exchange requires each pinned field as an exact
// claim of the token.
type AgentGitHubActionsTrust struct {
	KeyID     string
	AccountID string
	// Repository is OWNER/NAME; RepositoryID and RepositoryOwnerID are
	// GitHub's immutable IDs, so a repository recreated under the name does
	// not match.
	Repository        string
	RepositoryID      int64
	RepositoryOwnerID int64
	// WorkflowPath is the workflow file, .github/workflows/<name>.yml.
	WorkflowPath string
	// Ref is the branch the workflow runs on, refs/heads/<branch>.
	Ref       string
	CreatedAt time.Time
	UpdatedAt time.Time
	// KeyScopes are the agent key's scopes as AgentGitHubActionsTrust read
	// them: what a run may narrow itself to (amendment 1). Put leaves it nil.
	KeyScopes []string
}

// WorkflowRef is the workflow_ref claim a run of the pinned workflow on the
// pinned branch carries.
func (t AgentGitHubActionsTrust) WorkflowRef() string {
	return t.Repository + "/" + t.WorkflowPath + "@" + t.Ref
}

// AgentGitHubActionsTrustStore keeps keyless CI trusts. PgStore and MemStore
// implement it; callers assert it so other stores need nothing.
type AgentGitHubActionsTrustStore interface {
	// PutAgentGitHubActionsTrust attaches t to its key, replacing any trust
	// the key had. ErrNotFound when the key is not t.AccountID's or is not
	// active.
	PutAgentGitHubActionsTrust(ctx context.Context, t AgentGitHubActionsTrust) (AgentGitHubActionsTrust, error)
	// AgentGitHubActionsTrust returns the key's trust, ErrNotFound if none.
	AgentGitHubActionsTrust(ctx context.Context, keyID string) (AgentGitHubActionsTrust, error)
}

var (
	_ AgentGitHubActionsTrustStore = (*PgStore)(nil)
	_ AgentGitHubActionsTrustStore = (*MemStore)(nil)
)

func agentGitHubActionsTrustFromRow(row sqlc.AgentGithubActionsTrust) AgentGitHubActionsTrust {
	return AgentGitHubActionsTrust{
		KeyID:             pgUUIDString(row.KeyID),
		AccountID:         pgUUIDString(row.AccountID),
		Repository:        row.Repository,
		RepositoryID:      row.RepositoryID,
		RepositoryOwnerID: row.RepositoryOwnerID,
		WorkflowPath:      row.WorkflowPath,
		Ref:               row.Ref,
		CreatedAt:         timeFromPgtype(row.CreatedAt),
		UpdatedAt:         timeFromPgtype(row.UpdatedAt),
	}
}

func (s *PgStore) PutAgentGitHubActionsTrust(ctx context.Context, t AgentGitHubActionsTrust) (AgentGitHubActionsTrust, error) {
	keyID, err := parsePgUUID(t.KeyID)
	if err != nil {
		return AgentGitHubActionsTrust{}, ErrNotFound
	}
	accountID, err := parsePgUUID(t.AccountID)
	if err != nil {
		return AgentGitHubActionsTrust{}, ErrNotFound
	}
	row, err := sqlc.New().PutAgentGitHubActionsTrust(ctx, s.pool, sqlc.PutAgentGitHubActionsTrustParams{
		KeyID:             keyID,
		AccountID:         accountID,
		Repository:        t.Repository,
		RepositoryID:      t.RepositoryID,
		RepositoryOwnerID: t.RepositoryOwnerID,
		WorkflowPath:      t.WorkflowPath,
		Ref:               t.Ref,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentGitHubActionsTrust{}, ErrNotFound
	}
	if err != nil {
		return AgentGitHubActionsTrust{}, mapErr(err)
	}
	return agentGitHubActionsTrustFromRow(row), nil
}

func (s *PgStore) AgentGitHubActionsTrust(ctx context.Context, keyID string) (AgentGitHubActionsTrust, error) {
	id, err := parsePgUUID(keyID)
	if err != nil {
		return AgentGitHubActionsTrust{}, ErrNotFound
	}
	row, err := sqlc.New().GetAgentGitHubActionsTrust(ctx, s.pool, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentGitHubActionsTrust{}, ErrNotFound
	}
	if err != nil {
		return AgentGitHubActionsTrust{}, mapErr(err)
	}
	t := agentGitHubActionsTrustFromRow(sqlc.AgentGithubActionsTrust{
		KeyID: row.KeyID, AccountID: row.AccountID, Repository: row.Repository, RepositoryID: row.RepositoryID,
		RepositoryOwnerID: row.RepositoryOwnerID, WorkflowPath: row.WorkflowPath, Ref: row.Ref,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	})
	t.KeyScopes = row.KeyScopes
	return t, nil
}

func (m *MemStore) PutAgentGitHubActionsTrust(_ context.Context, t AgentGitHubActionsTrust) (AgentGitHubActionsTrust, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.keys[t.KeyID]
	if !ok || k.AccountID != t.AccountID || k.Status != string(APIKeyStatusActive) ||
		k.ExpiresAt != nil && !k.ExpiresAt.After(time.Now()) {
		return AgentGitHubActionsTrust{}, ErrNotFound
	}
	if m.agentGitHubActionsTrusts == nil {
		m.agentGitHubActionsTrusts = map[string]AgentGitHubActionsTrust{}
	}
	now := time.Now()
	if prior, ok := m.agentGitHubActionsTrusts[t.KeyID]; ok {
		t.CreatedAt = prior.CreatedAt
	} else {
		t.CreatedAt = now
	}
	t.UpdatedAt = now
	m.agentGitHubActionsTrusts[t.KeyID] = t
	return t, nil
}

func (m *MemStore) AgentGitHubActionsTrust(_ context.Context, keyID string) (AgentGitHubActionsTrust, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.agentGitHubActionsTrusts[keyID]
	k, keyExists := m.keys[keyID]
	if !ok || !keyExists {
		return AgentGitHubActionsTrust{}, ErrNotFound
	}
	t.KeyScopes = slices.Clone(k.Scopes)
	return t, nil
}

// AgentKeyUsable reports whether a key may act as an agent connection: an
// agent key, never an admin one (as the hosted MCP server requires).
func AgentKeyUsable(scopes []string) bool {
	return slices.Contains(scopes, api.ScopeAgent) && !slices.Contains(scopes, api.ScopeAdmin)
}
