package state

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var _ OutboundAICustomerLimitStore = (*PgStore)(nil)

// ListOutboundAICustomerLimits lists an integration's per-customer limits
// with its defaults (ADR-20261212122309).
func (s *PgStore) ListOutboundAICustomerLimits(ctx context.Context, accountID, integrationID string) (api.OutboundAICustomerLimits, error) {
	if !validUUIDs(accountID, integrationID) {
		return api.OutboundAICustomerLimits{}, ErrNotFound
	}
	q := sqlc.New()
	defaults, err := q.OutboundAICustomerLimitDefaults(ctx, s.pool, sqlc.OutboundAICustomerLimitDefaultsParams{
		AccountID: mustPgUUID(accountID), IntegrationID: mustPgUUID(integrationID)})
	if err != nil {
		return api.OutboundAICustomerLimits{}, mapErr(err)
	}
	rows, err := q.ListOutboundAICustomerLimits(ctx, s.pool, sqlc.ListOutboundAICustomerLimitsParams{
		AccountID: mustPgUUID(accountID), IntegrationID: mustPgUUID(integrationID),
		RowLimit: api.OutboundAICustomerLimitsPerIntegration})
	if err != nil {
		return api.OutboundAICustomerLimits{}, mapErr(err)
	}
	out := api.OutboundAICustomerLimits{
		CustomerDailyTokenLimit:          outboundAITokenLimit(defaults.AiCustomerDailyTokenLimit),
		CustomerDailyCostLimitMillicents: outboundAITokenLimit(defaults.AiCustomerDailyCostLimitMillicents),
		Limits:                           make([]api.OutboundAICustomerLimit, 0, len(rows))}
	for _, row := range rows {
		out.Limits = append(out.Limits, api.OutboundAICustomerLimit{PlatformTenantID: pgUUIDString(row.PlatformTenantID),
			ExternalRef: row.ExternalRef, Name: row.Name, DailyTokenLimit: outboundAITokenLimit(row.DailyTokenLimit),
			DailyCostLimitMillicents: outboundAITokenLimit(row.DailyCostLimitMillicents), UpdatedAt: row.UpdatedAt.Time.UTC()})
	}
	return out, nil
}

// SetOutboundAICustomerLimit sets one customer's own limits under the
// integration's row lock, so concurrent sets cannot pass the cap.
func (s *PgStore) SetOutboundAICustomerLimit(ctx context.Context, accountID, integrationID, customer string,
	req api.PutOutboundAICustomerLimitRequest) (api.OutboundAICustomerLimit, error) {
	if !req.Valid() {
		return api.OutboundAICustomerLimit{}, ErrInvalidArgument
	}
	var out api.OutboundAICustomerLimit
	err := s.withOutboundAICustomerLimitTx(ctx, accountID, integrationID, customer, true,
		func(q *sqlc.Queries, tx pgx.Tx, tenant sqlc.OutboundAICustomerLimitTenantRow) error {
			updated, err := q.UpsertOutboundAICustomerLimit(ctx, tx, sqlc.UpsertOutboundAICustomerLimitParams{
				IntegrationID: mustPgUUID(integrationID), TenantID: tenant.ID,
				DailyTokenLimit: pgInt8Ptr(req.DailyTokenLimit), DailyCostLimitMillicents: pgInt8Ptr(req.DailyCostLimitMillicents),
				MaxLimits: api.OutboundAICustomerLimitsPerIntegration})
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrOutboundAICustomerLimitsFull
			}
			if err != nil {
				return mapErr(err)
			}
			out = api.OutboundAICustomerLimit{PlatformTenantID: pgUUIDString(tenant.ID), ExternalRef: tenant.ExternalRef,
				Name: tenant.Name, DailyTokenLimit: copyInt64Ptr(req.DailyTokenLimit),
				DailyCostLimitMillicents: copyInt64Ptr(req.DailyCostLimitMillicents), UpdatedAt: updated.Time.UTC()}
			return nil
		})
	return out, err
}

// DeleteOutboundAICustomerLimit removes one customer's own limits; a
// customer without any is ErrNotFound.
func (s *PgStore) DeleteOutboundAICustomerLimit(ctx context.Context, accountID, integrationID, customer string) error {
	return s.withOutboundAICustomerLimitTx(ctx, accountID, integrationID, customer, false,
		func(q *sqlc.Queries, tx pgx.Tx, tenant sqlc.OutboundAICustomerLimitTenantRow) error {
			deleted, err := q.DeleteOutboundAICustomerLimit(ctx, tx, sqlc.DeleteOutboundAICustomerLimitParams{
				IntegrationID: mustPgUUID(integrationID), TenantID: tenant.ID})
			if err != nil {
				return mapErr(err)
			}
			if deleted == 0 {
				return ErrNotFound
			}
			return nil
		})
}

// withOutboundAICustomerLimitTx locks the integration, resolves the
// customer and runs fn in one transaction. needProvider refuses an
// integration without AI handling.
func (s *PgStore) withOutboundAICustomerLimitTx(ctx context.Context, accountID, integrationID, customer string, needProvider bool,
	fn func(*sqlc.Queries, pgx.Tx, sqlc.OutboundAICustomerLimitTenantRow) error) error {
	filter, ok := parseOutboundAICustomer(customer)
	if !ok {
		return ErrInvalidArgument
	}
	if !validUUIDs(accountID, integrationID) {
		return ErrNotFound
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return mapErr(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlc.New()
	hasProvider, err := q.LockOutboundAICustomerLimitIntegration(ctx, tx, sqlc.LockOutboundAICustomerLimitIntegrationParams{
		AccountID: mustPgUUID(accountID), IntegrationID: mustPgUUID(integrationID)})
	if err != nil {
		return mapErr(err)
	}
	if needProvider && !hasProvider {
		return ErrInvalidArgument
	}
	var tenantID pgtype.UUID
	if filter.tenantID != "" {
		tenantID = mustPgUUID(filter.tenantID)
	}
	tenant, err := q.OutboundAICustomerLimitTenant(ctx, tx, sqlc.OutboundAICustomerLimitTenantParams{
		AccountID: mustPgUUID(accountID), TenantID: tenantID, ExternalRef: filter.externalRef})
	if err != nil {
		return mapErr(err)
	}
	if err := fn(q, tx, tenant); err != nil {
		return err
	}
	return mapErr(tx.Commit(ctx))
}
