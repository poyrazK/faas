package state

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var _ OutboundAICustomerStore = (*PgStore)(nil)

// GetOutboundAICustomerUsage reads one UTC day of per-customer rollups
// (ADR-20261212122309), ordered by cost, then tokens, then tenant.
func (s *PgStore) GetOutboundAICustomerUsage(ctx context.Context, accountID, integrationID, usageDate, customer string, limit int) (OutboundAICustomerUsage, error) {
	usageDate, filter, ok := outboundAICustomerUsageQuery(usageDate, customer, time.Now())
	if !ok || !validUUIDs(accountID, integrationID) {
		return OutboundAICustomerUsage{}, ErrInvalidArgument
	}
	day, _ := time.Parse("2006-01-02", usageDate)
	q := sqlc.New()
	tracked, err := q.OutboundAICustomerUsageTracked(ctx, s.pool, sqlc.OutboundAICustomerUsageTrackedParams{
		AccountID: mustPgUUID(accountID), IntegrationID: mustPgUUID(integrationID), UsageDate: pgDay(day)})
	if err != nil {
		return OutboundAICustomerUsage{}, mapErr(err)
	}
	if !tracked.Found {
		return OutboundAICustomerUsage{}, ErrNotFound
	}
	var tenantID pgtype.UUID
	if filter.tenantID != "" {
		tenantID = mustPgUUID(filter.tenantID)
	}
	rows, err := q.OutboundAICustomerUsage(ctx, s.pool, sqlc.OutboundAICustomerUsageParams{
		AccountID: mustPgUUID(accountID), IntegrationID: mustPgUUID(integrationID), UsageDate: pgDay(day),
		TenantID: tenantID, ExternalRef: filter.externalRef,
		RowLimit: int32(boundedPage(limit, api.OutboundAICustomerUsagePageMax))}) //nolint:gosec // bounded by the page max
	if err != nil {
		return OutboundAICustomerUsage{}, mapErr(err)
	}
	usage := OutboundAICustomerUsage{UsageDate: usageDate, TrackedCustomers: tracked.Tracked,
		Items: make([]OutboundAICustomerUsageItem, 0, len(rows))}
	for _, row := range rows {
		usage.Items = append(usage.Items, OutboundAICustomerUsageItem{PlatformTenantID: pgUUIDString(row.PlatformTenantID),
			ExternalRef: row.ExternalRef, Name: row.Name, Requests: row.Requests, ErrorRequests: row.ErrorRequests,
			InputTokens: row.InputTokens, OutputTokens: row.OutputTokens, CachedInputTokens: row.CachedInputTokens,
			CacheWriteTokens: row.CacheWriteTokens, CostMillicents: row.CostMillicents})
	}
	return usage, nil
}
