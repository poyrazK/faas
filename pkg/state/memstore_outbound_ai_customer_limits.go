package state

import (
	"context"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

var _ OutboundAICustomerLimitStore = (*MemStore)(nil)

// ListOutboundAICustomerLimits mirrors the PgStore read.
func (m *MemStore) ListOutboundAICustomerLimits(_ context.Context, accountID, integrationID string) (api.OutboundAICustomerLimits, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	offer, ok := m.outboundIntegrationOffers[integrationID]
	if !ok || offer.AccountID != accountID {
		return api.OutboundAICustomerLimits{}, ErrNotFound
	}
	out := api.OutboundAICustomerLimits{CustomerDailyTokenLimit: copyInt64Ptr(offer.AICustomerDailyTokenLimit),
		CustomerDailyCostLimitMillicents: copyInt64Ptr(offer.AICustomerDailyCostLimit), Limits: make([]api.OutboundAICustomerLimit, 0)}
	for tenantID, limit := range m.outboundAICustomerLimits[integrationID] {
		if tenant, ok := m.platformTenants[tenantID]; ok && tenant.AccountID == accountID {
			limit.ExternalRef, limit.Name = tenant.ExternalRef, tenant.Name
			out.Limits = append(out.Limits, limit)
		}
	}
	sort.Slice(out.Limits, func(i, j int) bool {
		if out.Limits[i].Name != out.Limits[j].Name {
			return out.Limits[i].Name < out.Limits[j].Name
		}
		return out.Limits[i].PlatformTenantID < out.Limits[j].PlatformTenantID
	})
	return out, nil
}

// SetOutboundAICustomerLimit mirrors the PgStore write.
func (m *MemStore) SetOutboundAICustomerLimit(_ context.Context, accountID, integrationID, customer string,
	req api.PutOutboundAICustomerLimitRequest) (api.OutboundAICustomerLimit, error) {
	if !req.Valid() {
		return api.OutboundAICustomerLimit{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	tenant, err := m.outboundAICustomerLimitTenantLocked(accountID, integrationID, customer, true)
	if err != nil {
		return api.OutboundAICustomerLimit{}, err
	}
	limits := m.outboundAICustomerLimits[integrationID]
	if _, exists := limits[tenant.ID]; !exists && len(limits) >= api.OutboundAICustomerLimitsPerIntegration {
		return api.OutboundAICustomerLimit{}, ErrOutboundAICustomerLimitsFull
	}
	if limits == nil {
		if m.outboundAICustomerLimits == nil {
			m.outboundAICustomerLimits = make(map[string]map[string]api.OutboundAICustomerLimit)
		}
		limits = make(map[string]api.OutboundAICustomerLimit)
		m.outboundAICustomerLimits[integrationID] = limits
	}
	limit := api.OutboundAICustomerLimit{PlatformTenantID: tenant.ID, ExternalRef: tenant.ExternalRef, Name: tenant.Name,
		DailyTokenLimit: copyInt64Ptr(req.DailyTokenLimit), DailyCostLimitMillicents: copyInt64Ptr(req.DailyCostLimitMillicents),
		UpdatedAt: time.Now().UTC()}
	limits[tenant.ID] = limit
	return limit, nil
}

// DeleteOutboundAICustomerLimit mirrors the PgStore delete.
func (m *MemStore) DeleteOutboundAICustomerLimit(_ context.Context, accountID, integrationID, customer string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	tenant, err := m.outboundAICustomerLimitTenantLocked(accountID, integrationID, customer, false)
	if err != nil {
		return err
	}
	if _, ok := m.outboundAICustomerLimits[integrationID][tenant.ID]; !ok {
		return ErrNotFound
	}
	delete(m.outboundAICustomerLimits[integrationID], tenant.ID)
	return nil
}

func (m *MemStore) outboundAICustomerLimitTenantLocked(accountID, integrationID, customer string, needProvider bool) (PlatformTenant, error) {
	filter, ok := parseOutboundAICustomer(customer)
	if !ok {
		return PlatformTenant{}, ErrInvalidArgument
	}
	offer, ok := m.outboundIntegrationOffers[integrationID]
	if !ok || offer.AccountID != accountID {
		return PlatformTenant{}, ErrNotFound
	}
	if needProvider && offer.AIProvider == "" {
		return PlatformTenant{}, ErrInvalidArgument
	}
	for _, tenant := range m.platformTenants {
		if tenant.AccountID == accountID && ((filter.tenantID != "" && tenant.ID == filter.tenantID) ||
			(filter.externalRef != "" && tenant.ExternalRef == filter.externalRef)) {
			return tenant, nil
		}
	}
	return PlatformTenant{}, ErrNotFound
}
