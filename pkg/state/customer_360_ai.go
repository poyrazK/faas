package state

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Customer360AIStore reads a tenant's AI gateway spend for Customer 360
// (ADR-20261212122309 slice 3). It is optional: a store without it leaves
// the AI part out.
type Customer360AIStore interface {
	// Customer360TenantAIUsage sums the tenant's AI gateway usage per
	// integration and calling app, most expensive first.
	Customer360TenantAIUsage(ctx context.Context, accountID, tenantID string, since, until time.Time) ([]Customer360AIUsage, error)
	// Customer360AccountAIUsage sums every tenant's AI gateway tokens and
	// cost, for the ranked list.
	Customer360AccountAIUsage(ctx context.Context, accountID string, since, until time.Time) (map[string]Customer360AITotals, error)
}

// Customer360AIUsage is one tenant's AI gateway usage through one
// integration from one app; AppID is empty for an external caller.
type Customer360AIUsage struct {
	IntegrationID     string
	IntegrationName   string
	AppID             string
	Requests          int64
	ErrorRequests     int64
	InputTokens       int64
	OutputTokens      int64
	CachedInputTokens int64
	CacheWriteTokens  int64
	// CostMillicents is USD millicents at the integration's prices.
	CostMillicents int64
}

// Customer360AITotals is one tenant's AI gateway tokens and USD cost.
type Customer360AITotals struct {
	Tokens         int64
	CostMillicents int64
}

var _ Customer360AIStore = (*PgStore)(nil)

func (s *PgStore) Customer360TenantAIUsage(ctx context.Context, accountID, tenantID string, since, until time.Time) ([]Customer360AIUsage, error) {
	if !until.After(since) {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().Customer360TenantAIUsage(ctx, s.pool, sqlc.Customer360TenantAIUsageParams{
		AccountID: issueUUID(accountID), TenantID: issueUUID(tenantID), Since: issueTime(since.UTC()), Until: issueTime(until.UTC())})
	if err != nil {
		return nil, err
	}
	out := make([]Customer360AIUsage, 0, len(rows))
	for _, r := range rows {
		out = append(out, Customer360AIUsage{IntegrationID: issueID(r.IntegrationID), IntegrationName: r.IntegrationName,
			AppID: pgUUIDStringOrEmpty(r.AppID), Requests: r.Requests, ErrorRequests: r.ErrorRequests, InputTokens: r.InputTokens,
			OutputTokens: r.OutputTokens, CachedInputTokens: r.CachedInputTokens, CacheWriteTokens: r.CacheWriteTokens,
			CostMillicents: r.CostMillicents})
	}
	return out, nil
}

func (s *PgStore) Customer360AccountAIUsage(ctx context.Context, accountID string, since, until time.Time) (map[string]Customer360AITotals, error) {
	if !until.After(since) {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().Customer360AccountAIUsage(ctx, s.pool, sqlc.Customer360AccountAIUsageParams{
		AccountID: issueUUID(accountID), Since: issueTime(since.UTC()), Until: issueTime(until.UTC())})
	if err != nil {
		return nil, err
	}
	out := make(map[string]Customer360AITotals, len(rows))
	for _, r := range rows {
		out[issueID(r.PlatformTenantID)] = Customer360AITotals{Tokens: r.Tokens, CostMillicents: r.CostMillicents}
	}
	return out, nil
}
