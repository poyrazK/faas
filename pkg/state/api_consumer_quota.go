package state

import (
	"context"
	"fmt"
)

// APIConsumerQuotaStore creates an API consumer only while the account has
// fewer than limit consumers, revoked ones included. It backs the lifetime
// consumer cap of plans without API products (api.Limits.
// APIConsumersPerAccount, ADR-20261210122852 amendment 3). An empty or
// production environment creates a production consumer.
type APIConsumerQuotaStore interface {
	CreateAPIConsumerUnderQuota(ctx context.Context, accountID, appID, environment, externalRef, name string, limit int) (APIConsumer, error)
}

// APIConsumerQuotaError reports an account at its API consumer cap.
type APIConsumerQuotaError struct {
	Limit    int
	Observed int
}

func (e *APIConsumerQuotaError) Error() string {
	return fmt.Sprintf("api consumer quota reached: %d/%d", e.Observed, e.Limit)
}

var (
	_ APIConsumerQuotaStore = (*MemStore)(nil)
	_ APIConsumerQuotaStore = (*PgStore)(nil)
)

func (m *MemStore) CreateAPIConsumerUnderQuota(ctx context.Context, accountID, appID, environment, externalRef, name string, limit int) (APIConsumer, error) {
	m.consumerQuotaMu.Lock()
	defer m.consumerQuotaMu.Unlock()
	m.mu.Lock()
	count := 0
	for _, c := range m.apiConsumers {
		if c.AccountID == accountID {
			count++
		}
	}
	m.mu.Unlock()
	if count >= limit {
		return APIConsumer{}, &APIConsumerQuotaError{Limit: limit, Observed: count}
	}
	return m.CreateAPIConsumerInEnvironment(ctx, accountID, appID, environment, externalRef, name)
}
