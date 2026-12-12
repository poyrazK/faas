package internalmail

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	q "github.com/onebox-faas/faas/pkg/internalmail/sqlc"
)

// forTenant returns a store scoped to one customer tenant namespace
// (ADR-20261209094951). It shares the pool and generated queries; every read,
// write, lock and fence stays scoped by namespace exactly as for the platform
// namespace.
func (s *PGStore) forTenant(namespace string, dailyLimit int, testZone string) (*PGStore, error) {
	if s == nil || !validTenantNamespace(namespace) || dailyLimit < 1 || dailyLimit > api.CustomerMailMaxDailyRecipients {
		return nil, ErrInvalid
	}
	return &PGStore{pool: s.pool, namespace: namespace, queries: s.queries, dailyLimit: dailyLimit, maxPending: api.CustomerMailMaxPending, testDomain: testDomainName(namespace, testZone)}, nil
}

// dueTenantNamespaces lists tenant namespaces that have a recipient ready to
// claim now: queued or deferred and due, or claimed with an expired lease.
func (s *PGStore) dueTenantNamespaces(ctx context.Context, limit int) ([]string, error) {
	if limit < 1 || limit > api.CustomerMailDueTenantBatch {
		return nil, ErrInvalid
	}
	return s.queries.DueTenantNamespaces(ctx, s.pool, q.DueTenantNamespacesParams{Prefix: tenantNamespacePrefix + "%", Limit: int32(limit)})
}

// monthRecipients counts the tenant's recipients admitted since the start of
// the current UTC month, the unit plan allowances are counted in.
func (s *PGStore) monthRecipients(ctx context.Context) (int64, error) {
	return s.queries.TenantMonthRecipients(ctx, s.pool, s.namespace)
}

type monthlyLimitKey struct{}

// withMonthlyLimit carries a tenant's monthly recipient limit from the
// tenant send route to admission, where it is checked with the daily and
// pending limits in the admission transaction.
func withMonthlyLimit(ctx context.Context, limit int64) context.Context {
	return context.WithValue(ctx, monthlyLimitKey{}, limit)
}

func monthlyLimit(ctx context.Context) int64 {
	limit, _ := ctx.Value(monthlyLimitKey{}).(int64)
	return limit
}
