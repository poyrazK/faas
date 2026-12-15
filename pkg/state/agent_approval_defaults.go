package state

import (
	"context"
	"errors"
	"slices"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// AgentApprovalSettingsStore lets a person change approval settings after a
// connection was minted (ADR-20261104140058 amendment 2026-12-06): a
// connection's own categories, and the default of an account's connections
// that chose none. apid is the only writer.
type AgentApprovalSettingsStore interface {
	// ReplaceAPIKeyApprovalCategories sets the key's own categories, whether
	// or not it had some. ErrConflict when a category is unknown.
	ReplaceAPIKeyApprovalCategories(ctx context.Context, keyID string, categories []string) error
	// ClearAPIKeyApprovalCategories forgets the key's own categories: it
	// then follows its account's default.
	ClearAPIKeyApprovalCategories(ctx context.Context, keyID string) error
	// AccountAgentApprovalDefault returns the account's default and whether
	// it set one (false: api.DefaultAgentApprovalCategories applies).
	AccountAgentApprovalDefault(ctx context.Context, accountID string) ([]string, bool, error)
	// SetAccountAgentApprovalDefault records the account's default.
	// ErrConflict when a category is unknown.
	SetAccountAgentApprovalDefault(ctx context.Context, accountID string, categories []string) error
	// ClearAccountAgentApprovalDefault forgets it.
	ClearAccountAgentApprovalDefault(ctx context.Context, accountID string) error
}

func (s *PgStore) ReplaceAPIKeyApprovalCategories(ctx context.Context, keyID string, categories []string) error {
	if !validApprovalCategories(categories) {
		return ErrConflict
	}
	return mapErr(sqlc.New().UpsertAPIKeyApprovalCategories(ctx, s.pool, sqlc.UpsertAPIKeyApprovalCategoriesParams{
		KeyID: mustPgUUID(keyID), Categories: nonNilStrings(categories),
	}))
}

func (s *PgStore) ClearAPIKeyApprovalCategories(ctx context.Context, keyID string) error {
	return mapErr(sqlc.New().DeleteAPIKeyApprovalCategories(ctx, s.pool, mustPgUUID(keyID)))
}

func (s *PgStore) AccountAgentApprovalDefault(ctx context.Context, accountID string) ([]string, bool, error) {
	categories, err := sqlc.New().GetAccountAgentApprovalDefault(ctx, s.pool, mustPgUUID(accountID))
	if err != nil {
		if err = mapErr(err); errors.Is(err, ErrNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return nonNilStrings(categories), true, nil
}

func (s *PgStore) SetAccountAgentApprovalDefault(ctx context.Context, accountID string, categories []string) error {
	if !validApprovalCategories(categories) {
		return ErrConflict
	}
	return mapErr(sqlc.New().UpsertAccountAgentApprovalDefault(ctx, s.pool, sqlc.UpsertAccountAgentApprovalDefaultParams{
		AccountID: mustPgUUID(accountID), Categories: nonNilStrings(categories),
	}))
}

func (s *PgStore) ClearAccountAgentApprovalDefault(ctx context.Context, accountID string) error {
	return mapErr(sqlc.New().DeleteAccountAgentApprovalDefault(ctx, s.pool, mustPgUUID(accountID)))
}

// --- MemStore ---------------------------------------------------------------

func (m *MemStore) ReplaceAPIKeyApprovalCategories(_ context.Context, keyID string, categories []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !validApprovalCategories(categories) {
		return ErrConflict
	}
	if !m.hasKeyLocked(keyID) {
		return ErrNotFound
	}
	if m.keyApprovalCategories == nil {
		m.keyApprovalCategories = map[string][]string{}
	}
	m.keyApprovalCategories[keyID] = nonNilStrings(slices.Clone(categories))
	return nil
}

func (m *MemStore) ClearAPIKeyApprovalCategories(_ context.Context, keyID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.keyApprovalCategories, keyID)
	return nil
}

func (m *MemStore) AccountAgentApprovalDefault(_ context.Context, accountID string) ([]string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	categories, ok := m.accountApprovalDefaults[accountID]
	if !ok {
		return nil, false, nil
	}
	return slices.Clone(categories), true, nil
}

func (m *MemStore) SetAccountAgentApprovalDefault(_ context.Context, accountID string, categories []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !validApprovalCategories(categories) {
		return ErrConflict
	}
	if _, ok := m.accounts[accountID]; !ok {
		return ErrNotFound
	}
	if m.accountApprovalDefaults == nil {
		m.accountApprovalDefaults = map[string][]string{}
	}
	m.accountApprovalDefaults[accountID] = nonNilStrings(slices.Clone(categories))
	return nil
}

func (m *MemStore) ClearAccountAgentApprovalDefault(_ context.Context, accountID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.accountApprovalDefaults, accountID)
	return nil
}
