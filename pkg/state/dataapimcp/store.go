// Package dataapimcp stores the sealed server key apid sends MCP data tool
// requests to an app's Data API with (ADR-20261129150000), and the per-agent
// scopes that narrow it (ADR-20261205134954). The key is sealed by the
// caller; this package never sees it in the clear.
package dataapimcp

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/dataapimcp/sqlc"
)

// ErrNotFound means the app has no MCP key (or no such scope), or is not live
// in the account.
var ErrNotFound = errors.New("dataapimcp: no MCP key for app")

// ErrAgentNameTaken means another connection's scope on the API has the name.
var ErrAgentNameTaken = errors.New("dataapimcp: agent name taken on this Data API")

// ErrTooManyAgentScopes means the API already has DataAPIMCPAgentScopesMax
// scopes; PutAgentScope returns it as a *TooManyAgentScopesError naming the
// count.
var ErrTooManyAgentScopes = errors.New("dataapimcp: too many agent scopes on this Data API")

// TooManyAgentScopesError is ErrTooManyAgentScopes with the scopes the API
// already holds.
type TooManyAgentScopesError struct{ Count int }

func (e *TooManyAgentScopesError) Error() string {
	return fmt.Sprintf("%v (%d of %d)", ErrTooManyAgentScopes, e.Count, api.DataAPIMCPAgentScopesMax)
}

func (e *TooManyAgentScopesError) Unwrap() error { return ErrTooManyAgentScopes }

// Key is one app's sealed key and the identity it acts as. AgentsOnlyListed
// refuses agent credentials without a scope; Put leaves it as it was.
type Key struct {
	Sealed           []byte
	Subject          string
	ReadOnly         bool
	AgentsOnlyListed bool
	UpdatedAt        time.Time
}

// AgentScope limits one connected agent on one Data API. Relations and
// Functions are schema-qualified names; empty means no limit.
type AgentScope struct {
	ConnectionID string
	Name         string
	Relations    []string
	Functions    []string
	Subject      string
	ReadOnly     bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// Store reads and writes data_api_mcp_keys and data_api_mcp_agent_scopes.
type Store struct {
	pool *pgxpool.Pool
	q    *sqlc.Queries
}

// New returns a store over pool.
func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool, q: sqlc.New()} }

// Put replaces the app's key. ErrNotFound: the app is not live in the account.
func (s *Store) Put(ctx context.Context, accountID, appID string, key Key) error {
	n, err := s.q.PutKey(ctx, s.pool, sqlc.PutKeyParams{SealedKey: key.Sealed, Subject: key.Subject, ReadOnly: key.ReadOnly, AppID: appID, AccountID: accountID})
	if err != nil {
		return fmt.Errorf("dataapimcp: put key for app %s: %w", appID, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// Get returns the app's key, or ErrNotFound.
func (s *Store) Get(ctx context.Context, accountID, appID string) (Key, error) {
	row, err := s.q.GetKey(ctx, s.pool, sqlc.GetKeyParams{AppID: appID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Key{}, ErrNotFound
	}
	if err != nil {
		return Key{}, fmt.Errorf("dataapimcp: get key for app %s: %w", appID, err)
	}
	return Key{Sealed: row.SealedKey, Subject: row.Subject, ReadOnly: row.ReadOnly, AgentsOnlyListed: row.AgentsOnlyListed, UpdatedAt: row.UpdatedAt.Time}, nil
}

// Delete forgets the app's key and its agent scopes; deleting a missing key
// is not an error.
func (s *Store) Delete(ctx context.Context, accountID, appID string) error {
	if err := s.q.DeleteKey(ctx, s.pool, sqlc.DeleteKeyParams{AppID: appID, AccountID: accountID}); err != nil {
		return fmt.Errorf("dataapimcp: delete key for app %s: %w", appID, err)
	}
	return nil
}

// SetAgentsOnlyListed sets whether unlisted agents are refused. ErrNotFound:
// the tools are off, or the app is not live in the account.
func (s *Store) SetAgentsOnlyListed(ctx context.Context, accountID, appID string, onlyListed bool) error {
	n, err := s.q.SetAgentsOnlyListed(ctx, s.pool, sqlc.SetAgentsOnlyListedParams{OnlyListed: onlyListed, AppID: appID, AccountID: accountID})
	if err != nil {
		return fmt.Errorf("dataapimcp: set agents mode for app %s: %w", appID, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// PutAgentScope adds or replaces the scope of scope.ConnectionID. ErrNotFound:
// the tools are off or the app is not live; ErrAgentNameTaken and
// ErrTooManyAgentScopes as named.
func (s *Store) PutAgentScope(ctx context.Context, accountID, appID string, scope AgentScope) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("dataapimcp: begin agent scope for app %s: %w", appID, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := s.q.LockKeyForScopes(ctx, tx, sqlc.LockKeyForScopesParams{AppID: appID, AccountID: accountID}); errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return fmt.Errorf("dataapimcp: lock agent scopes for app %s: %w", appID, err)
	}
	others, err := s.q.CountOtherAgentScopes(ctx, tx, sqlc.CountOtherAgentScopesParams{AppID: appID, ConnectionID: scope.ConnectionID})
	if err != nil {
		return fmt.Errorf("dataapimcp: count agent scopes for app %s: %w", appID, err)
	}
	if int(others) >= api.DataAPIMCPAgentScopesMax {
		return &TooManyAgentScopesError{Count: int(others)}
	}
	n, err := s.q.PutAgentScope(ctx, tx, sqlc.PutAgentScopeParams{ConnectionID: scope.ConnectionID, Name: scope.Name, Relations: nonNil(scope.Relations),
		Functions: nonNil(scope.Functions), Subject: scope.Subject, ReadOnly: scope.ReadOnly, AppID: appID, AccountID: accountID})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ErrAgentNameTaken
	}
	if err != nil {
		return fmt.Errorf("dataapimcp: put agent scope for app %s: %w", appID, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("dataapimcp: commit agent scope for app %s: %w", appID, err)
	}
	return nil
}

// ListAgentScopes returns the API's scopes by name.
func (s *Store) ListAgentScopes(ctx context.Context, accountID, appID string) ([]AgentScope, error) {
	rows, err := s.q.ListAgentScopes(ctx, s.pool, sqlc.ListAgentScopesParams{AppID: appID, AccountID: accountID})
	if err != nil {
		return nil, fmt.Errorf("dataapimcp: list agent scopes for app %s: %w", appID, err)
	}
	out := make([]AgentScope, 0, len(rows))
	for _, r := range rows {
		out = append(out, AgentScope{ConnectionID: r.ConnectionID, Name: r.Name, Relations: r.Relations, Functions: r.Functions,
			Subject: r.Subject, ReadOnly: r.ReadOnly, CreatedAt: r.CreatedAt.Time, UpdatedAt: r.UpdatedAt.Time})
	}
	return out, nil
}

// AgentScope returns the scope of connectionID, or ErrNotFound.
func (s *Store) AgentScope(ctx context.Context, accountID, appID, connectionID string) (AgentScope, error) {
	r, err := s.q.GetAgentScope(ctx, s.pool, sqlc.GetAgentScopeParams{AppID: appID, AccountID: accountID, ConnectionID: connectionID})
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentScope{}, ErrNotFound
	}
	if err != nil {
		return AgentScope{}, fmt.Errorf("dataapimcp: get agent scope for app %s: %w", appID, err)
	}
	return AgentScope{ConnectionID: r.ConnectionID, Name: r.Name, Relations: r.Relations, Functions: r.Functions,
		Subject: r.Subject, ReadOnly: r.ReadOnly, CreatedAt: r.CreatedAt.Time, UpdatedAt: r.UpdatedAt.Time}, nil
}

// DeleteAgentScope removes the scope named name; ErrNotFound when none.
func (s *Store) DeleteAgentScope(ctx context.Context, accountID, appID, name string) error {
	n, err := s.q.DeleteAgentScope(ctx, s.pool, sqlc.DeleteAgentScopeParams{AppID: appID, AccountID: accountID, Name: name})
	if err != nil {
		return fmt.Errorf("dataapimcp: delete agent scope for app %s: %w", appID, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// MoveAgentScope re-keys from's scope to to, the key a rotation minted from
// it, unless to already has a scope. ErrNotFound: nothing moved.
func (s *Store) MoveAgentScope(ctx context.Context, accountID, appID, from, to string) error {
	n, err := s.q.MoveAgentScope(ctx, s.pool, sqlc.MoveAgentScopeParams{ToConnectionID: to, AppID: appID, AccountID: accountID, FromConnectionID: from})
	if err != nil {
		return fmt.Errorf("dataapimcp: move agent scope for app %s: %w", appID, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

// Mem is an in-memory store for MemStore development and tests. It trusts
// its caller to name an app that exists in the account.
type Mem struct {
	mu     sync.Mutex
	keys   map[string]Key
	scopes map[string][]AgentScope
}

// NewMem returns an empty in-memory store.
func NewMem() *Mem { return &Mem{keys: map[string]Key{}, scopes: map[string][]AgentScope{}} }

func memKey(accountID, appID string) string { return accountID + "/" + appID }

// Put replaces the app's key, keeping its agents mode.
func (m *Mem) Put(_ context.Context, accountID, appID string, key Key) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key.UpdatedAt = time.Now().UTC()
	key.Sealed = append([]byte(nil), key.Sealed...)
	key.AgentsOnlyListed = m.keys[memKey(accountID, appID)].AgentsOnlyListed
	m.keys[memKey(accountID, appID)] = key
	return nil
}

// Get returns the app's key, or ErrNotFound.
func (m *Mem) Get(_ context.Context, accountID, appID string) (Key, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key, ok := m.keys[memKey(accountID, appID)]
	if !ok {
		return Key{}, ErrNotFound
	}
	return key, nil
}

// Delete forgets the app's key and its agent scopes.
func (m *Mem) Delete(_ context.Context, accountID, appID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.keys, memKey(accountID, appID))
	delete(m.scopes, memKey(accountID, appID))
	return nil
}

// SetAgentsOnlyListed sets whether unlisted agents are refused.
func (m *Mem) SetAgentsOnlyListed(_ context.Context, accountID, appID string, onlyListed bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key, ok := m.keys[memKey(accountID, appID)]
	if !ok {
		return ErrNotFound
	}
	key.AgentsOnlyListed = onlyListed
	m.keys[memKey(accountID, appID)] = key
	return nil
}

// PutAgentScope adds or replaces the scope of scope.ConnectionID.
func (m *Mem) PutAgentScope(_ context.Context, accountID, appID string, scope AgentScope) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := memKey(accountID, appID)
	if _, ok := m.keys[k]; !ok {
		return ErrNotFound
	}
	now := time.Now().UTC()
	scope.CreatedAt, scope.UpdatedAt = now, now
	scope.Relations, scope.Functions = append([]string{}, scope.Relations...), append([]string{}, scope.Functions...)
	kept := make([]AgentScope, 0, len(m.scopes[k])+1)
	for _, s := range m.scopes[k] {
		switch {
		case s.ConnectionID == scope.ConnectionID:
			scope.CreatedAt = s.CreatedAt
		case s.Name == scope.Name:
			return ErrAgentNameTaken
		default:
			kept = append(kept, s)
		}
	}
	if len(kept) >= api.DataAPIMCPAgentScopesMax {
		return &TooManyAgentScopesError{Count: len(kept)}
	}
	kept = append(kept, scope)
	sort.Slice(kept, func(i, j int) bool { return kept[i].Name < kept[j].Name })
	m.scopes[k] = kept
	return nil
}

// ListAgentScopes returns the API's scopes by name.
func (m *Mem) ListAgentScopes(_ context.Context, accountID, appID string) ([]AgentScope, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]AgentScope{}, m.scopes[memKey(accountID, appID)]...), nil
}

// AgentScope returns the scope of connectionID, or ErrNotFound.
func (m *Mem) AgentScope(_ context.Context, accountID, appID, connectionID string) (AgentScope, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.scopes[memKey(accountID, appID)] {
		if s.ConnectionID == connectionID {
			return s, nil
		}
	}
	return AgentScope{}, ErrNotFound
}

// DeleteAgentScope removes the scope named name; ErrNotFound when none.
// MoveAgentScope is Store.MoveAgentScope.
func (m *Mem) MoveAgentScope(_ context.Context, accountID, appID, from, to string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := memKey(accountID, appID)
	moved := -1
	for i, s := range m.scopes[k] {
		switch s.ConnectionID {
		case to:
			return ErrNotFound
		case from:
			moved = i
		}
	}
	if moved < 0 {
		return ErrNotFound
	}
	m.scopes[k][moved].ConnectionID = to
	return nil
}

func (m *Mem) DeleteAgentScope(_ context.Context, accountID, appID, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := memKey(accountID, appID)
	for i, s := range m.scopes[k] {
		if s.Name == name {
			m.scopes[k] = append(m.scopes[k][:i:i], m.scopes[k][i+1:]...)
			return nil
		}
	}
	return ErrNotFound
}
