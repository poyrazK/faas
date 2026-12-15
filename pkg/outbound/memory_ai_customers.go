package outbound

import (
	"context"
)

var _ AICustomerResolver = (*MemoryBackend)(nil)

// SetAICustomer makes customer (a tenant UUID or ref:EXTERNAL_REF) resolve
// to tenantID for the account; an empty tenantID forgets it. For tests and
// local development.
func (b *MemoryBackend) SetAICustomer(accountID, customer, tenantID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.aiCustomers == nil {
		b.aiCustomers = make(map[aiCustomerKey]string)
	}
	if tenantID == "" {
		delete(b.aiCustomers, aiCustomerKey{accountID, customer})
		return
	}
	b.aiCustomers[aiCustomerKey{accountID, customer}] = tenantID
}

// ResolveAICustomer resolves a customer set with SetAICustomer.
func (b *MemoryBackend) ResolveAICustomer(ctx context.Context, accountID, customer string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	tenantID, ok := b.aiCustomers[aiCustomerKey{accountID, customer}]
	if !ok {
		return "", ErrAICustomerUnknown
	}
	return tenantID, nil
}

func (s *memoryState) recordCustomerUsage(record AIUsageRecord) {
	if s.customerUsage == nil {
		s.customerUsage = make(map[string]AIUserUsageTotals)
	}
	row := s.customerUsage[record.PlatformTenantID]
	row.Requests++
	if record.Outcome == AIUsageOutcomeError {
		row.ErrorRequests++
	}
	row.InputTokens += record.Usage.InputTokens
	row.OutputTokens += record.Usage.OutputTokens
	row.CostMillicents += record.CostMillicents
	s.customerUsage[record.PlatformTenantID] = row
}

// AICustomerUsage reports one platform tenant's UTC-day rollup for tests.
func (b *MemoryBackend) AICustomerUsage(integrationID, tenantID string) (AIUserUsageTotals, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	state := b.states[integrationID]
	if state == nil || state.dailyUsageDate != b.now().UTC().Format("2006-01-02") {
		return AIUserUsageTotals{}, false
	}
	row, ok := state.customerUsage[tenantID]
	return row, ok
}
