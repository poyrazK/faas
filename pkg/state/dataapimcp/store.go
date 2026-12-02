// Package dataapimcp stores the sealed server key apid sends MCP data tool
// requests to an app's Data API with (ADR-20261129150000). The key is sealed
// by the caller; this package never sees it in the clear.
package dataapimcp

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/state/dataapimcp/sqlc"
)

// ErrNotFound means the app has no MCP key, or is not live in the account.
var ErrNotFound = errors.New("dataapimcp: no MCP key for app")

// Key is one app's sealed key and the identity it acts as.
type Key struct {
	Sealed    []byte
	Subject   string
	ReadOnly  bool
	UpdatedAt time.Time
}

// Store reads and writes data_api_mcp_keys.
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
	return Key{Sealed: row.SealedKey, Subject: row.Subject, ReadOnly: row.ReadOnly, UpdatedAt: row.UpdatedAt.Time}, nil
}

// Delete forgets the app's key; deleting a missing key is not an error.
func (s *Store) Delete(ctx context.Context, accountID, appID string) error {
	if err := s.q.DeleteKey(ctx, s.pool, sqlc.DeleteKeyParams{AppID: appID, AccountID: accountID}); err != nil {
		return fmt.Errorf("dataapimcp: delete key for app %s: %w", appID, err)
	}
	return nil
}

// Mem is an in-memory store for MemStore development and tests. It trusts
// its caller to name an app that exists in the account.
type Mem struct {
	mu   sync.Mutex
	keys map[string]Key
}

// NewMem returns an empty in-memory store.
func NewMem() *Mem { return &Mem{keys: map[string]Key{}} }

func memKey(accountID, appID string) string { return accountID + "/" + appID }

// Put replaces the app's key.
func (m *Mem) Put(_ context.Context, accountID, appID string, key Key) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key.UpdatedAt = time.Now().UTC()
	key.Sealed = append([]byte(nil), key.Sealed...)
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

// Delete forgets the app's key.
func (m *Mem) Delete(_ context.Context, accountID, appID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.keys, memKey(accountID, appID))
	return nil
}
