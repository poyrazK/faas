package state

import (
	"context"
	"sort"
	"time"

	"github.com/google/uuid"
)

func (m *MemStore) CreatePlatformTenantRateCard(ctx context.Context, accountID, tenantID, currency string, price int64, effectiveFrom time.Time) (PlatformTenantRateCard, error) {
	return m.CreatePlatformTenantRateCardVersion(ctx, PlatformTenantRateCardInput{AccountID: accountID, TenantID: tenantID,
		Currency: currency, PriceMillicentsPerUnit: price, EffectiveFrom: effectiveFrom})
}

func (m *MemStore) CreatePlatformTenantRateCardVersion(_ context.Context, in PlatformTenantRateCardInput) (PlatformTenantRateCard, error) {
	in, err := normalizePlatformTenantRateCardInput(in)
	if err != nil {
		return PlatformTenantRateCard{}, err
	}
	accountID, tenantID, currency, effectiveFrom := in.AccountID, in.TenantID, in.Currency, in.EffectiveFrom
	m.mu.Lock()
	defer m.mu.Unlock()
	tenant, ok := m.platformTenants[tenantID]
	if !ok || tenant.AccountID != accountID {
		return PlatformTenantRateCard{}, ErrNotFound
	}
	for _, card := range m.platformTenantRateCards {
		if card.TenantID != tenantID {
			continue
		}
		if card.Currency != currency {
			return PlatformTenantRateCard{}, ErrInvalidArgument
		}
		// Each unit is its own price history (ADR-1319).
		if card.Unit == in.Unit && card.EffectiveFrom.Equal(effectiveFrom) {
			return PlatformTenantRateCard{}, ErrConflict
		}
	}
	card := PlatformTenantRateCard{
		ID: uuid.NewString(), AccountID: accountID, TenantID: tenantID,
		Currency: currency, Unit: in.Unit, TierMode: in.TierMode,
		PriceMillicentsPerUnit: in.PriceMillicentsPerUnit, IncludedUnitsPerMonth: in.IncludedUnitsPerMonth,
		Tiers: in.Tiers, RouteWeights: in.RouteWeights, EffectiveFrom: effectiveFrom, CreatedAt: time.Now().UTC(),
		BaseFeeMillicentsPerMonth: in.BaseFeeMillicentsPerMonth, MinimumMillicentsPerMonth: in.MinimumMillicentsPerMonth,
		ProrateMonthlyFees: in.ProrateMonthlyFees, AIMarkupBasisPoints: in.AIMarkupBasisPoints,
	}
	m.platformTenantRateCards[card.ID] = card
	return card, nil
}

func (m *MemStore) ListPlatformTenantRateCards(_ context.Context, accountID, tenantID string) ([]PlatformTenantRateCard, error) {
	if _, err := uuid.Parse(accountID); err != nil {
		return nil, ErrInvalidArgument
	}
	if _, err := uuid.Parse(tenantID); err != nil {
		return nil, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	tenant, ok := m.platformTenants[tenantID]
	if !ok || tenant.AccountID != accountID {
		return nil, ErrNotFound
	}
	out := make([]PlatformTenantRateCard, 0)
	for _, card := range m.platformTenantRateCards {
		if card.AccountID == accountID && card.TenantID == tenantID {
			out = append(out, card)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].EffectiveFrom.Equal(out[j].EffectiveFrom) {
			return out[i].ID < out[j].ID
		}
		return out[i].EffectiveFrom.Before(out[j].EffectiveFrom)
	})
	return out, nil
}
