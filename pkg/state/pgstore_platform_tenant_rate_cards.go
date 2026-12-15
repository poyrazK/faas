package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const platformTenantRateCardSelectCols = `id, account_id, platform_tenant_id, currency, unit,
	price_millicents_per_unit, included_units_per_month, tiers, effective_from, created_at, route_weights, tier_mode,
	base_fee_millicents_per_month, minimum_millicents_per_month, prorate_monthly_fees, ai_markup_basis_points`

type platformTenantRateCardRowScanner interface {
	Scan(dest ...any) error
}

func scanPlatformTenantRateCardRow(row platformTenantRateCardRowScanner) (PlatformTenantRateCard, error) {
	var card PlatformTenantRateCard
	var tiers, weights []byte
	var markup *int32
	err := row.Scan(&card.ID, &card.AccountID, &card.TenantID, &card.Currency, &card.Unit,
		&card.PriceMillicentsPerUnit, &card.IncludedUnitsPerMonth, &tiers, &card.EffectiveFrom, &card.CreatedAt, &weights, &card.TierMode,
		&card.BaseFeeMillicentsPerMonth, &card.MinimumMillicentsPerMonth, &card.ProrateMonthlyFees, &markup)
	if err != nil {
		return PlatformTenantRateCard{}, err
	}
	if markup != nil {
		value := int64(*markup)
		card.AIMarkupBasisPoints = &value
	}
	if err := json.Unmarshal(tiers, &card.Tiers); err != nil {
		return PlatformTenantRateCard{}, fmt.Errorf("decode platform tenant rate card tiers: %w", err)
	}
	if err := json.Unmarshal(weights, &card.RouteWeights); err != nil {
		return PlatformTenantRateCard{}, fmt.Errorf("decode platform tenant rate card route weights: %w", err)
	}
	if len(card.RouteWeights) == 0 {
		card.RouteWeights = nil
	}
	if len(card.Tiers) == 0 {
		card.Tiers = nil
	}
	card.EffectiveFrom = card.EffectiveFrom.UTC()
	card.CreatedAt = card.CreatedAt.UTC()
	return card, nil
}

func (s *PgStore) CreatePlatformTenantRateCard(ctx context.Context, accountID, tenantID, currency string, price int64, effectiveFrom time.Time) (PlatformTenantRateCard, error) {
	return s.CreatePlatformTenantRateCardVersion(ctx, PlatformTenantRateCardInput{AccountID: accountID, TenantID: tenantID,
		Currency: currency, PriceMillicentsPerUnit: price, EffectiveFrom: effectiveFrom})
}

func (s *PgStore) CreatePlatformTenantRateCardVersion(ctx context.Context, in PlatformTenantRateCardInput) (PlatformTenantRateCard, error) {
	in, err := normalizePlatformTenantRateCardInput(in)
	if err != nil {
		return PlatformTenantRateCard{}, err
	}
	accountID, tenantID, currency, effectiveFrom := in.AccountID, in.TenantID, in.Currency, in.EffectiveFrom
	tiers, err := json.Marshal(in.Tiers)
	if err != nil {
		return PlatformTenantRateCard{}, err
	}
	if in.Tiers == nil {
		tiers = []byte("[]")
	}
	weights := []byte("{}")
	if len(in.RouteWeights) > 0 {
		if weights, err = json.Marshal(in.RouteWeights); err != nil {
			return PlatformTenantRateCard{}, err
		}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return PlatformTenantRateCard{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var tenantIDLocked string
	if err := tx.QueryRow(ctx, `select id from platform_tenants where account_id = $1::uuid and id = $2::uuid for update`, accountID, tenantID).Scan(&tenantIDLocked); errors.Is(err, pgx.ErrNoRows) {
		return PlatformTenantRateCard{}, ErrNotFound
	} else if err != nil {
		return PlatformTenantRateCard{}, err
	}
	var existingCurrency string
	err = tx.QueryRow(ctx, `select currency from platform_tenant_rate_cards
		where account_id = $1::uuid and platform_tenant_id = $2::uuid limit 1`, accountID, tenantID).Scan(&existingCurrency)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return PlatformTenantRateCard{}, err
	}
	if err == nil && existingCurrency != currency {
		return PlatformTenantRateCard{}, ErrInvalidArgument
	}
	card, err := scanPlatformTenantRateCardRow(tx.QueryRow(ctx,
		`insert into platform_tenant_rate_cards
			(account_id, platform_tenant_id, currency, unit, price_millicents_per_unit, effective_from,
			 included_units_per_month, tiers, route_weights, tier_mode,
			 base_fee_millicents_per_month, minimum_millicents_per_month, prorate_monthly_fees, ai_markup_basis_points)
		 select account_id, id, $3, $4, $5, $6, $7, $8::jsonb, $9::jsonb, $10, $11, $12, $13, $14 from platform_tenants
		 where account_id = $1::uuid and id = $2::uuid
		 returning `+platformTenantRateCardSelectCols,
		accountID, tenantID, currency, in.Unit, in.PriceMillicentsPerUnit, effectiveFrom,
		in.IncludedUnitsPerMonth, string(tiers), string(weights), in.TierMode,
		in.BaseFeeMillicentsPerMonth, in.MinimumMillicentsPerMonth, in.ProrateMonthlyFees, in.AIMarkupBasisPoints))
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return PlatformTenantRateCard{}, ErrConflict
		}
		return PlatformTenantRateCard{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return PlatformTenantRateCard{}, err
	}
	return card, nil
}

func (s *PgStore) ListPlatformTenantRateCards(ctx context.Context, accountID, tenantID string) ([]PlatformTenantRateCard, error) {
	if !validPlatformTenantRateCardIDs(accountID, tenantID) {
		return nil, ErrInvalidArgument
	}
	if _, err := s.GetPlatformTenant(ctx, accountID, tenantID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `select `+platformTenantRateCardSelectCols+`
		from platform_tenant_rate_cards where account_id = $1::uuid and platform_tenant_id = $2::uuid
		order by effective_from asc, id asc`, accountID, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]PlatformTenantRateCard, 0)
	for rows.Next() {
		card, err := scanPlatformTenantRateCardRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, card)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
