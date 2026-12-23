package agents

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

var (
	// ErrCustomerKeyIntegration means a version cannot run on a customer's
	// key: it names no model integration, or one that calls another host
	// than the provider's own, which would hand that host the key
	// (ADR-20261222164500 slice 3).
	ErrCustomerKeyIntegration = errors.New("agents: version cannot use a customer's model key")
	// ErrModelKeyNotFound means the tenant stored no key for the provider.
	ErrModelKeyNotFound = errors.New("agents: tenant has no key for the provider")
)

// CustomerKeyError means the tenant has not stored its own key for providers
// the run calls.
type CustomerKeyError struct{ Providers []string }

func (e *CustomerKeyError) Error() string {
	return "agents: tenant has no model key for " + strings.Join(e.Providers, ", ")
}

// ModelKey is a tenant's stored provider key, without its value.
type ModelKey struct {
	Provider  string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// missingCustomerKeys lists the providers a version calls that the tenant
// stored no key for.
func (s *Store) missingCustomerKeys(ctx context.Context, db sqlc.DBTX, accountID, tenantID, agentID string, version int) ([]string, error) {
	rows, err := s.q.VersionModelOrigins(ctx, db, sqlc.VersionModelOriginsParams{TenantID: optText(tenantID), AccountID: accountID,
		AgentID: agentID, Version: int32(version)})
	if err != nil {
		return nil, fmt.Errorf("read version model integrations: %w", err)
	}
	if len(rows) == 0 {
		return nil, ErrCustomerKeyIntegration
	}
	var missing []string
	for _, row := range rows {
		if !api.AgentModelOfficialOrigin(row.Provider, row.Origin) {
			return nil, ErrCustomerKeyIntegration
		}
		if !row.HasKey {
			missing = append(missing, row.Provider)
		}
	}
	return missing, nil
}

// PutTenantModelKey stores or replaces a tenant's sealed key for a provider.
func (s *Store) PutTenantModelKey(ctx context.Context, accountID, tenantID, provider string, sealed []byte) (key ModelKey, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.checkTenant(ctx, tx, accountID, tenantID); err != nil {
			return err
		}
		row, err := s.q.PutTenantModelKey(ctx, tx, sqlc.PutTenantModelKeyParams{AccountID: accountID, TenantID: tenantID,
			Provider: provider, AuthorizationSealed: sealed})
		if err != nil {
			return fmt.Errorf("save tenant model key: %w", err)
		}
		key = ModelKey{Provider: row.Provider, CreatedAt: row.CreatedAt.Time, UpdatedAt: row.UpdatedAt.Time}
		return nil
	})
	return key, err
}

// TenantModelKeys lists the providers a tenant stored a key for.
func (s *Store) TenantModelKeys(ctx context.Context, accountID, tenantID string) ([]ModelKey, error) {
	rows, err := s.q.ListTenantModelKeys(ctx, s.pool, sqlc.ListTenantModelKeysParams{AccountID: accountID, TenantID: tenantID})
	if err != nil {
		return nil, fmt.Errorf("list tenant model keys: %w", err)
	}
	out := make([]ModelKey, 0, len(rows))
	for _, row := range rows {
		out = append(out, ModelKey{Provider: row.Provider, CreatedAt: row.CreatedAt.Time, UpdatedAt: row.UpdatedAt.Time})
	}
	return out, nil
}

// DeleteTenantModelKey removes a tenant's key. Its running agents are
// refused at their next model call.
func (s *Store) DeleteTenantModelKey(ctx context.Context, accountID, tenantID, provider string) error {
	n, err := s.q.DeleteTenantModelKey(ctx, s.pool, sqlc.DeleteTenantModelKeyParams{AccountID: accountID, TenantID: tenantID, Provider: provider})
	if err != nil {
		return fmt.Errorf("delete tenant model key: %w", err)
	}
	if n == 0 {
		return ErrModelKeyNotFound
	}
	return nil
}
