package state

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

const PlatformTenantRateCardUnitRequest = "request"

// PlatformTenantRateCardStore owns append-only customer tariffs. Cards are
// tenant-wide: one effective price applies to attributed usage from every app.
type PlatformTenantRateCardStore interface {
	CreatePlatformTenantRateCard(context.Context, string, string, string, int64, time.Time) (PlatformTenantRateCard, error)
	// CreatePlatformTenantRateCardVersion creates a card with an optional
	// tenant-wide monthly allowance or graduated ladder (ADR-975).
	CreatePlatformTenantRateCardVersion(context.Context, PlatformTenantRateCardInput) (PlatformTenantRateCard, error)
	ListPlatformTenantRateCards(context.Context, string, string) ([]PlatformTenantRateCard, error)
}

// PlatformTenantRateCardInput is one immutable tenant price version. With
// Tiers set, the ladder prices usage, IncludedUnitsPerMonth must be zero, and
// PriceMillicentsPerUnit records the last step's price.
type PlatformTenantRateCardInput struct {
	AccountID              string
	TenantID               string
	Currency               string
	PriceMillicentsPerUnit int64
	IncludedUnitsPerMonth  int64
	Tiers                  []APIConsumerRateCardTier
	RouteWeights           map[string]int64
	EffectiveFrom          time.Time
	// Unit is what the card prices; empty means request (ADR-1310).
	Unit string
	// TierMode is how Tiers price a month; empty means graduated (ADR-1309).
	TierMode string
	// Monthly base fee and minimum spend per tenant (ADR-1322), prorated in
	// the tenant's first month when ProrateMonthlyFees is set (ADR-1325).
	BaseFeeMillicentsPerMonth int64
	MinimumMillicentsPerMonth int64
	ProrateMonthlyFees        bool
	// AIMarkupBasisPoints bills AI gateway cost on to the tenant
	// (ADR-20261212122309): USD request cards only, 0 to
	// api.PlatformTenantAIMarkupMaxBasisPoints.
	AIMarkupBasisPoints *int64
}

func normalizePlatformTenantRateCardInput(in PlatformTenantRateCardInput) (PlatformTenantRateCardInput, error) {
	const op = "CreatePlatformTenantRateCard"
	in.Currency = normalizePlatformTenantRateCardCurrency(in.Currency)
	in.EffectiveFrom = in.EffectiveFrom.UTC()
	if in.Unit == "" {
		in.Unit = PlatformTenantRateCardUnitRequest
	}
	if !ValidAPIConsumerRateCardUnit(in.Unit) || (in.Unit != PlatformTenantRateCardUnitRequest && len(in.RouteWeights) > 0) {
		return in, fmt.Errorf("%s: %w: unit must be request, compute_second, response_megabyte or app:<meter>, and route weights apply to request cards only", op, ErrInvalidArgument)
	}
	if in.AIMarkupBasisPoints != nil {
		if *in.AIMarkupBasisPoints < 0 || *in.AIMarkupBasisPoints > api.PlatformTenantAIMarkupMaxBasisPoints ||
			in.Currency != api.BillingCurrency || in.Unit != PlatformTenantRateCardUnitRequest {
			return in, fmt.Errorf("%s: %w: ai_markup_basis_points must be 0 to %d on a USD request card", op, ErrInvalidArgument, api.PlatformTenantAIMarkupMaxBasisPoints)
		}
		markup := *in.AIMarkupBasisPoints
		in.AIMarkupBasisPoints = &markup
	}
	if in.BaseFeeMillicentsPerMonth < 0 || in.MinimumMillicentsPerMonth < 0 {
		return in, fmt.Errorf("%s: %w: base_fee_millicents_per_month and minimum_millicents_per_month must be non-negative", op, ErrInvalidArgument)
	}
	mode, err := normalizeRateCardTierMode(in.TierMode, in.Tiers)
	if err != nil {
		return in, fmt.Errorf("%s: %w", op, err)
	}
	in.TierMode = mode
	if len(in.Tiers) > 0 {
		if err := ValidateAPIConsumerRateCardTiers(in.Tiers); err != nil {
			return in, fmt.Errorf("%s: %w: %w", op, ErrInvalidArgument, err)
		}
		if in.IncludedUnitsPerMonth != 0 {
			return in, fmt.Errorf("%s: %w: tiers replace included_units_per_month", op, ErrInvalidArgument)
		}
		in.PriceMillicentsPerUnit = in.Tiers[len(in.Tiers)-1].PriceMillicentsPerUnit
	}
	if in.IncludedUnitsPerMonth < 0 {
		return in, fmt.Errorf("%s: %w: included_units_per_month must be non-negative", op, ErrInvalidArgument)
	}
	if err := ValidateAPIConsumerRouteWeights(in.RouteWeights); err != nil {
		return in, fmt.Errorf("%s: %w: %w", op, ErrInvalidArgument, err)
	}
	in.RouteWeights = maps.Clone(in.RouteWeights)
	if len(in.RouteWeights) == 0 {
		in.RouteWeights = nil
	}
	if err := validatePlatformTenantRateCardInput(op, in.AccountID, in.TenantID, in.Currency, in.PriceMillicentsPerUnit, in.EffectiveFrom); err != nil {
		return in, err
	}
	in.Tiers = cloneRateCardTiers(in.Tiers)
	return in, nil
}

var (
	_ PlatformTenantRateCardStore = (*PgStore)(nil)
	_ PlatformTenantRateCardStore = (*MemStore)(nil)
)

func validatePlatformTenantRateCardInput(op, accountID, tenantID, currency string, price int64, effectiveFrom time.Time) error {
	if _, err := uuid.Parse(accountID); err != nil {
		return fmt.Errorf("%s: account_id must be a UUID: %w", op, err)
	}
	if _, err := uuid.Parse(tenantID); err != nil {
		return fmt.Errorf("%s: tenant_id must be a UUID: %w", op, err)
	}
	if len(currency) != 3 {
		return fmt.Errorf("%s: currency must be a three-letter ISO code", op)
	}
	for i := 0; i < len(currency); i++ {
		if currency[i] < 'A' || currency[i] > 'Z' {
			return fmt.Errorf("%s: currency must contain uppercase ASCII letters", op)
		}
	}
	if price < 0 {
		return fmt.Errorf("%s: price_millicents_per_unit must be non-negative", op)
	}
	if effectiveFrom.IsZero() || !effectiveFrom.Equal(effectiveFrom.UTC().Truncate(time.Minute)) {
		return fmt.Errorf("%s: effective_from must be a UTC minute", op)
	}
	return nil
}

func normalizePlatformTenantRateCardCurrency(currency string) string {
	return strings.ToUpper(strings.TrimSpace(currency))
}

func validPlatformTenantRateCardIDs(accountID, tenantID string) bool {
	_, accountErr := uuid.Parse(accountID)
	_, tenantErr := uuid.Parse(tenantID)
	return accountErr == nil && tenantErr == nil
}
