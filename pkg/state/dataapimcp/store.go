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

// Store reads and writes data_api_mcp_keys and data_api_mcp_agent_scopes,
// or, in a view from Environment, one stage environment's key and scopes
// (data_api_mcp_environment_keys, data_api_mcp_environment_agent_scopes).
type Store struct {
	pool *pgxpool.Pool
	q    *sqlc.Queries
	env  string
}

// New returns a store over pool.
func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool, q: sqlc.New()} }

// Environment returns a view of the keys and scopes of stage environment
// environmentID (ADR-590 amendment 2026-12-18); "" is production.
func (s *Store) Environment(environmentID string) *Store {
	return &Store{pool: s.pool, q: s.q, env: environmentID}
}

// Put replaces the app's key. ErrNotFound: the app is not live in the account.
func (s *Store) Put(ctx context.Context, accountID, appID string, key Key) error {
	var n int64
	var err error
	if s.env == "" {
		n, err = s.q.PutKey(ctx, s.pool, sqlc.PutKeyParams{SealedKey: key.Sealed, Subject: key.Subject, ReadOnly: key.ReadOnly, AppID: appID, AccountID: accountID})
	} else {
		n, err = s.q.PutEnvironmentKey(ctx, s.pool, sqlc.PutEnvironmentKeyParams{SealedKey: key.Sealed, Subject: key.Subject, ReadOnly: key.ReadOnly,
			AppID: appID, AccountID: accountID, EnvironmentID: s.env})
	}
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
	var key Key
	var err error
	if s.env == "" {
		var row sqlc.GetKeyRow
		row, err = s.q.GetKey(ctx, s.pool, sqlc.GetKeyParams{AppID: appID, AccountID: accountID})
		key = Key{Sealed: row.SealedKey, Subject: row.Subject, ReadOnly: row.ReadOnly, AgentsOnlyListed: row.AgentsOnlyListed, UpdatedAt: row.UpdatedAt.Time}
	} else {
		var row sqlc.GetEnvironmentKeyRow
		row, err = s.q.GetEnvironmentKey(ctx, s.pool, sqlc.GetEnvironmentKeyParams{AppID: appID, AccountID: accountID, EnvironmentID: s.env})
		key = Key{Sealed: row.SealedKey, Subject: row.Subject, ReadOnly: row.ReadOnly, AgentsOnlyListed: row.AgentsOnlyListed, UpdatedAt: row.UpdatedAt.Time}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return Key{}, ErrNotFound
	}
	if err != nil {
		return Key{}, fmt.Errorf("dataapimcp: get key for app %s: %w", appID, err)
	}
	return key, nil
}

// Delete forgets the app's key and its agent scopes; deleting a missing key
// is not an error.
func (s *Store) Delete(ctx context.Context, accountID, appID string) error {
	var err error
	if s.env == "" {
		err = s.q.DeleteKey(ctx, s.pool, sqlc.DeleteKeyParams{AppID: appID, AccountID: accountID})
	} else {
		err = s.q.DeleteEnvironmentKey(ctx, s.pool, sqlc.DeleteEnvironmentKeyParams{AppID: appID, AccountID: accountID, EnvironmentID: s.env})
	}
	if err != nil {
		return fmt.Errorf("dataapimcp: delete key for app %s: %w", appID, err)
	}
	return nil
}

// SetAgentsOnlyListed sets whether unlisted agents are refused. ErrNotFound:
// the tools are off, or the app is not live in the account.
func (s *Store) SetAgentsOnlyListed(ctx context.Context, accountID, appID string, onlyListed bool) error {
	var n int64
	var err error
	if s.env == "" {
		n, err = s.q.SetAgentsOnlyListed(ctx, s.pool, sqlc.SetAgentsOnlyListedParams{OnlyListed: onlyListed, AppID: appID, AccountID: accountID})
	} else {
		n, err = s.q.SetEnvironmentAgentsOnlyListed(ctx, s.pool, sqlc.SetEnvironmentAgentsOnlyListedParams{OnlyListed: onlyListed, AppID: appID, AccountID: accountID, EnvironmentID: s.env})
	}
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
	if err := s.lockKeyForScopes(ctx, tx, accountID, appID); errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return fmt.Errorf("dataapimcp: lock agent scopes for app %s: %w", appID, err)
	}
	others, err := s.countOtherAgentScopes(ctx, tx, appID, scope.ConnectionID)
	if err != nil {
		return fmt.Errorf("dataapimcp: count agent scopes for app %s: %w", appID, err)
	}
	if int(others) >= api.DataAPIMCPAgentScopesMax {
		return &TooManyAgentScopesError{Count: int(others)}
	}
	n, err := s.putAgentScope(ctx, tx, accountID, appID, scope)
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

func (s *Store) lockKeyForScopes(ctx context.Context, tx pgx.Tx, accountID, appID string) error {
	var err error
	if s.env == "" {
		_, err = s.q.LockKeyForScopes(ctx, tx, sqlc.LockKeyForScopesParams{AppID: appID, AccountID: accountID})
	} else {
		_, err = s.q.LockEnvironmentKeyForScopes(ctx, tx, sqlc.LockEnvironmentKeyForScopesParams{AppID: appID, AccountID: accountID, EnvironmentID: s.env})
	}
	return err
}

func (s *Store) countOtherAgentScopes(ctx context.Context, tx pgx.Tx, appID, connectionID string) (int32, error) {
	if s.env == "" {
		return s.q.CountOtherAgentScopes(ctx, tx, sqlc.CountOtherAgentScopesParams{AppID: appID, ConnectionID: connectionID})
	}
	return s.q.CountOtherEnvironmentAgentScopes(ctx, tx, sqlc.CountOtherEnvironmentAgentScopesParams{AppID: appID, EnvironmentID: s.env, ConnectionID: connectionID})
}

func (s *Store) putAgentScope(ctx context.Context, tx pgx.Tx, accountID, appID string, scope AgentScope) (int64, error) {
	if s.env == "" {
		return s.q.PutAgentScope(ctx, tx, sqlc.PutAgentScopeParams{ConnectionID: scope.ConnectionID, Name: scope.Name, Relations: nonNil(scope.Relations),
			Functions: nonNil(scope.Functions), Subject: scope.Subject, ReadOnly: scope.ReadOnly, AppID: appID, AccountID: accountID})
	}
	return s.q.PutEnvironmentAgentScope(ctx, tx, sqlc.PutEnvironmentAgentScopeParams{ConnectionID: scope.ConnectionID, Name: scope.Name, Relations: nonNil(scope.Relations),
		Functions: nonNil(scope.Functions), Subject: scope.Subject, ReadOnly: scope.ReadOnly, AppID: appID, AccountID: accountID, EnvironmentID: s.env})
}

// ListAgentScopes returns the API's scopes by name.
func (s *Store) ListAgentScopes(ctx context.Context, accountID, appID string) ([]AgentScope, error) {
	var out []AgentScope
	var err error
	if s.env == "" {
		var rows []sqlc.ListAgentScopesRow
		rows, err = s.q.ListAgentScopes(ctx, s.pool, sqlc.ListAgentScopesParams{AppID: appID, AccountID: accountID})
		for _, r := range rows {
			out = append(out, AgentScope{ConnectionID: r.ConnectionID, Name: r.Name, Relations: r.Relations, Functions: r.Functions,
				Subject: r.Subject, ReadOnly: r.ReadOnly, CreatedAt: r.CreatedAt.Time, UpdatedAt: r.UpdatedAt.Time})
		}
	} else {
		var rows []sqlc.ListEnvironmentAgentScopesRow
		rows, err = s.q.ListEnvironmentAgentScopes(ctx, s.pool, sqlc.ListEnvironmentAgentScopesParams{AppID: appID, AccountID: accountID, EnvironmentID: s.env})
		for _, r := range rows {
			out = append(out, AgentScope{ConnectionID: r.ConnectionID, Name: r.Name, Relations: r.Relations, Functions: r.Functions,
				Subject: r.Subject, ReadOnly: r.ReadOnly, CreatedAt: r.CreatedAt.Time, UpdatedAt: r.UpdatedAt.Time})
		}
	}
	if err != nil {
		return nil, fmt.Errorf("dataapimcp: list agent scopes for app %s: %w", appID, err)
	}
	if out == nil {
		out = []AgentScope{}
	}
	return out, nil
}

// AgentScope returns the scope of connectionID, or ErrNotFound.
func (s *Store) AgentScope(ctx context.Context, accountID, appID, connectionID string) (AgentScope, error) {
	var out AgentScope
	var err error
	if s.env == "" {
		var r sqlc.GetAgentScopeRow
		r, err = s.q.GetAgentScope(ctx, s.pool, sqlc.GetAgentScopeParams{AppID: appID, AccountID: accountID, ConnectionID: connectionID})
		out = AgentScope{ConnectionID: r.ConnectionID, Name: r.Name, Relations: r.Relations, Functions: r.Functions,
			Subject: r.Subject, ReadOnly: r.ReadOnly, CreatedAt: r.CreatedAt.Time, UpdatedAt: r.UpdatedAt.Time}
	} else {
		var r sqlc.GetEnvironmentAgentScopeRow
		r, err = s.q.GetEnvironmentAgentScope(ctx, s.pool, sqlc.GetEnvironmentAgentScopeParams{AppID: appID, AccountID: accountID, EnvironmentID: s.env, ConnectionID: connectionID})
		out = AgentScope{ConnectionID: r.ConnectionID, Name: r.Name, Relations: r.Relations, Functions: r.Functions,
			Subject: r.Subject, ReadOnly: r.ReadOnly, CreatedAt: r.CreatedAt.Time, UpdatedAt: r.UpdatedAt.Time}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentScope{}, ErrNotFound
	}
	if err != nil {
		return AgentScope{}, fmt.Errorf("dataapimcp: get agent scope for app %s: %w", appID, err)
	}
	return out, nil
}

// DeleteAgentScope removes the scope named name; ErrNotFound when none.
func (s *Store) DeleteAgentScope(ctx context.Context, accountID, appID, name string) error {
	var n int64
	var err error
	if s.env == "" {
		n, err = s.q.DeleteAgentScope(ctx, s.pool, sqlc.DeleteAgentScopeParams{AppID: appID, AccountID: accountID, Name: name})
	} else {
		n, err = s.q.DeleteEnvironmentAgentScope(ctx, s.pool, sqlc.DeleteEnvironmentAgentScopeParams{AppID: appID, AccountID: accountID, EnvironmentID: s.env, Name: name})
	}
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
	var n int64
	var err error
	if s.env == "" {
		n, err = s.q.MoveAgentScope(ctx, s.pool, sqlc.MoveAgentScopeParams{ToConnectionID: to, AppID: appID, AccountID: accountID, FromConnectionID: from})
	} else {
		n, err = s.q.MoveEnvironmentAgentScope(ctx, s.pool, sqlc.MoveEnvironmentAgentScopeParams{ToConnectionID: to, AppID: appID, AccountID: accountID,
			EnvironmentID: s.env, FromConnectionID: from})
	}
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
	*memData
	env string
}

type memData struct {
	mu     sync.Mutex
	keys   map[string]Key
	scopes map[string][]AgentScope
}

// NewMem returns an empty in-memory store.
func NewMem() *Mem {
	return &Mem{memData: &memData{keys: map[string]Key{}, scopes: map[string][]AgentScope{}}}
}

// Environment is Store.Environment; it trusts environmentID to be in the
// app's project.
func (m *Mem) Environment(environmentID string) *Mem {
	return &Mem{memData: m.memData, env: environmentID}
}

func (m *Mem) memKey(accountID, appID string) string { return accountID + "/" + appID + "/" + m.env }

// Put replaces the app's key, keeping its agents mode.
func (m *Mem) Put(_ context.Context, accountID, appID string, key Key) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key.UpdatedAt = time.Now().UTC()
	key.Sealed = append([]byte(nil), key.Sealed...)
	key.AgentsOnlyListed = m.keys[m.memKey(accountID, appID)].AgentsOnlyListed
	m.keys[m.memKey(accountID, appID)] = key
	return nil
}

// Get returns the app's key, or ErrNotFound.
func (m *Mem) Get(_ context.Context, accountID, appID string) (Key, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key, ok := m.keys[m.memKey(accountID, appID)]
	if !ok {
		return Key{}, ErrNotFound
	}
	return key, nil
}

// Delete forgets the app's key and its agent scopes.
func (m *Mem) Delete(_ context.Context, accountID, appID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.keys, m.memKey(accountID, appID))
	delete(m.scopes, m.memKey(accountID, appID))
	return nil
}

// SetAgentsOnlyListed sets whether unlisted agents are refused.
func (m *Mem) SetAgentsOnlyListed(_ context.Context, accountID, appID string, onlyListed bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key, ok := m.keys[m.memKey(accountID, appID)]
	if !ok {
		return ErrNotFound
	}
	key.AgentsOnlyListed = onlyListed
	m.keys[m.memKey(accountID, appID)] = key
	return nil
}

// PutAgentScope adds or replaces the scope of scope.ConnectionID.
func (m *Mem) PutAgentScope(_ context.Context, accountID, appID string, scope AgentScope) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := m.memKey(accountID, appID)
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
	return append([]AgentScope{}, m.scopes[m.memKey(accountID, appID)]...), nil
}

// AgentScope returns the scope of connectionID, or ErrNotFound.
func (m *Mem) AgentScope(_ context.Context, accountID, appID, connectionID string) (AgentScope, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.scopes[m.memKey(accountID, appID)] {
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
	k := m.memKey(accountID, appID)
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
	k := m.memKey(accountID, appID)
	for i, s := range m.scopes[k] {
		if s.Name == name {
			m.scopes[k] = append(m.scopes[k][:i:i], m.scopes[k][i+1:]...)
			return nil
		}
	}
	return ErrNotFound
}
