package state

import (
	"context"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

var _ OutboundAICustomerStore = (*MemStore)(nil)

// GetOutboundAICustomerUsage mirrors the PgStore read over seeded rollups:
// in development and tests nothing writes them unless
// SeedOutboundAICustomerUsage is called.
func (m *MemStore) GetOutboundAICustomerUsage(_ context.Context, accountID, integrationID, usageDate, customer string, limit int) (OutboundAICustomerUsage, error) {
	usageDate, filter, ok := outboundAICustomerUsageQuery(usageDate, customer, time.Now())
	if !ok {
		return OutboundAICustomerUsage{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	offer, ok := m.outboundIntegrationOffers[integrationID]
	if !ok || offer.AccountID != accountID {
		return OutboundAICustomerUsage{}, ErrNotFound
	}
	rows := m.outboundAICustomerUsage[integrationID+"/"+usageDate]
	usage := OutboundAICustomerUsage{UsageDate: usageDate, TrackedCustomers: int64(len(rows)), Items: make([]OutboundAICustomerUsageItem, 0)}
	for _, row := range rows {
		if tenant, ok := m.platformTenants[row.PlatformTenantID]; ok && tenant.AccountID == accountID {
			row.ExternalRef, row.Name = tenant.ExternalRef, tenant.Name
		}
		if (filter.tenantID == "" || row.PlatformTenantID == filter.tenantID) &&
			(filter.externalRef == "" || row.ExternalRef == filter.externalRef) {
			usage.Items = append(usage.Items, row)
		}
	}
	sort.SliceStable(usage.Items, func(i, j int) bool {
		a, b := usage.Items[i], usage.Items[j]
		if a.CostMillicents != b.CostMillicents {
			return a.CostMillicents > b.CostMillicents
		}
		if a.InputTokens+a.OutputTokens != b.InputTokens+b.OutputTokens {
			return a.InputTokens+a.OutputTokens > b.InputTokens+b.OutputTokens
		}
		return a.PlatformTenantID < b.PlatformTenantID
	})
	if page := boundedPage(limit, api.OutboundAICustomerUsagePageMax); len(usage.Items) > page {
		usage.Items = usage.Items[:page]
	}
	return usage, nil
}

// SeedOutboundAICustomerUsage stands in for outboundd's per-customer
// rollup writes in tests.
func (m *MemStore) SeedOutboundAICustomerUsage(integrationID, usageDate string, items ...OutboundAICustomerUsageItem) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.outboundAICustomerUsage == nil {
		m.outboundAICustomerUsage = make(map[string][]OutboundAICustomerUsageItem)
	}
	key := integrationID + "/" + usageDate
	m.outboundAICustomerUsage[key] = append(m.outboundAICustomerUsage[key], items...)
}
