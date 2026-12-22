package state

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// FlagCustomerReader reads what flag targeting by customer needs
// (ADR-20261217171317): a customer's tenant plan in effect and the
// account's latest flag configurations.
type FlagCustomerReader interface {
	// FlagTenantPlanForCustomer returns the name of the customer's tenant
	// plan in effect, or "" for none.
	FlagTenantPlanForCustomer(ctx context.Context, customerID string) (string, error)
	// FlagCohortsForCustomer returns the sorted keys of the environment's
	// analytics cohorts that contain the customer.
	FlagCohortsForCustomer(ctx context.Context, environmentID, customerID string) ([]string, error)
	// FeatureFlagLatestConfigs returns each project environment's latest
	// published configuration for the account, most recently published
	// first, at most limit.
	FeatureFlagLatestConfigs(ctx context.Context, accountID string, limit int) ([]FeatureFlagEnvironmentConfig, error)
}

// FeatureFlagEnvironmentConfig is one environment's latest configuration.
type FeatureFlagEnvironmentConfig struct {
	Scope           FeatureFlagScope
	ProjectSlug     string
	EnvironmentSlug string
	Version         FeatureFlagVersion
}

// FlagTenantPlanForCustomer implements FlagCustomerReader.
func (s *PgStore) FlagTenantPlanForCustomer(ctx context.Context, customerID string) (string, error) {
	if !validUUIDs(customerID) {
		return "", nil
	}
	names, err := sqlc.New().FlagTenantPlanForCustomer(ctx, s.pool, uuidToPgtype(customerID))
	if err != nil {
		return "", fmt.Errorf("tenant plan for customer: %w", err)
	}
	if len(names) == 0 {
		return "", nil
	}
	return names[0], nil
}

// FlagCohortsForCustomer implements FlagCustomerReader.
func (s *PgStore) FlagCohortsForCustomer(ctx context.Context, environmentID, customerID string) ([]string, error) {
	if !validUUIDs(environmentID, customerID) {
		return nil, nil
	}
	keys, err := sqlc.New().FlagCohortsForCustomer(ctx, s.pool, sqlc.FlagCohortsForCustomerParams{
		CustomerID: uuidToPgtype(customerID), EnvironmentID: uuidToPgtype(environmentID)})
	if err != nil {
		return nil, fmt.Errorf("cohorts for customer: %w", err)
	}
	return keys, nil
}

// FeatureFlagLatestConfigs implements FlagCustomerReader.
func (s *PgStore) FeatureFlagLatestConfigs(ctx context.Context, accountID string, limit int) ([]FeatureFlagEnvironmentConfig, error) {
	if !validUUIDs(accountID) || limit <= 0 {
		return nil, nil
	}
	rows, err := sqlc.New().FeatureFlagLatestConfigsForAccount(ctx, s.pool, sqlc.FeatureFlagLatestConfigsForAccountParams{
		AccountID: uuidToPgtype(accountID), RowLimit: int32(min(limit, 1000))})
	if err != nil {
		return nil, fmt.Errorf("latest flag configs: %w", err)
	}
	out := make([]FeatureFlagEnvironmentConfig, 0, len(rows))
	for _, r := range rows {
		scope := FeatureFlagScope{AccountID: accountID, ProjectID: uuidString(r.ProjectID), EnvironmentID: uuidString(r.EnvironmentID)}
		v := emptyFeatureFlags(scope)
		if err := json.Unmarshal(r.Config, &v.Config); err != nil {
			return nil, fmt.Errorf("decode flags: %w", err)
		}
		v.Version, v.CreatedAt = r.Version, r.CreatedAt.Time
		out = append(out, FeatureFlagEnvironmentConfig{Scope: scope, ProjectSlug: r.ProjectSlug, EnvironmentSlug: r.EnvironmentSlug, Version: v})
	}
	return out, nil
}

// FlagTenantPlanForCustomer implements FlagCustomerReader.
func (m *MemStore) FlagTenantPlanForCustomer(_ context.Context, customerID string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tenantPlanLocked(customerID, time.Now()), nil
}

// FlagCohortsForCustomer implements FlagCustomerReader.
func (m *MemStore) FlagCohortsForCustomer(_ context.Context, environmentID, customerID string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fe := m.flagEventsLocked()
	var keys []string
	for id, c := range fe.cohortsLocked() {
		if c.EnvironmentID == environmentID && slices.Contains(fe.cohortMembers[id], customerID) {
			keys = append(keys, c.Key)
		}
	}
	slices.Sort(keys)
	return keys, nil
}

// tenantPlanLocked is the name of the plan in effect for a customer at
// now, "" when none.
func (m *MemStore) tenantPlanLocked(customerID string, now time.Time) string {
	var best *PlatformTenantPlanAssignment
	for i := range m.platformTenantPlanAssignments {
		a := &m.platformTenantPlanAssignments[i]
		if a.TenantID != customerID || a.EffectiveFrom.After(now) {
			continue
		}
		if best == nil || a.EffectiveFrom.After(best.EffectiveFrom) ||
			a.EffectiveFrom.Equal(best.EffectiveFrom) && a.CreatedAt.After(best.CreatedAt) {
			best = a
		}
	}
	if best == nil {
		return ""
	}
	if p, ok := m.platformTenantPlans[best.PlanID]; ok && p.AccountID == best.AccountID {
		return p.Name
	}
	return ""
}

// FeatureFlagLatestConfigs implements FlagCustomerReader.
func (m *MemStore) FeatureFlagLatestConfigs(_ context.Context, accountID string, limit int) ([]FeatureFlagEnvironmentConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []FeatureFlagEnvironmentConfig
	for envID, rows := range m.featureFlagVersions {
		e, ok := m.projectEnvironments[envID]
		if !ok || e.AccountID != accountID || len(rows) == 0 {
			continue
		}
		p := m.projects[e.ProjectID]
		scope := FeatureFlagScope{AccountID: accountID, ProjectID: e.ProjectID, EnvironmentID: envID}
		out = append(out, FeatureFlagEnvironmentConfig{Scope: scope, ProjectSlug: p.Slug, EnvironmentSlug: e.Slug,
			Version: cloneFeatureFlags(rows[len(rows)-1])})
	}
	slices.SortFunc(out, func(a, b FeatureFlagEnvironmentConfig) int {
		return cmp.Or(b.Version.CreatedAt.Compare(a.Version.CreatedAt), cmp.Compare(a.Scope.EnvironmentID, b.Scope.EnvironmentID))
	})
	if len(out) > limit {
		out = out[:max(limit, 0)]
	}
	return out, nil
}
