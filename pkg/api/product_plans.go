package api

import "time"

// Self-service choices are explicit directed transitions from a customer's
// current plan name to a plan in the latest catalog. Omitted/empty is closed.
type ProductPlanPolicy struct {
	Transitions map[string][]string `json:"transitions"`
}

type ProductPlanPolicyConfiguration struct {
	Revision string            `json:"revision"`
	Policy   ProductPlanPolicy `json:"policy"`
}

type ProductPlanPolicyChange struct {
	ExpectedHead     string            `json:"expected_head"`
	ExpectedRevision string            `json:"expected_revision"`
	Policy           ProductPlanPolicy `json:"policy"`
}

type ProductPlanPolicyPreview struct {
	Before ProductPlanPolicyConfiguration `json:"before"`
	After  ProductPlanPolicyConfiguration `json:"after"`
	Change ProductPlanPolicyChange        `json:"change"`
}

// These projections contain commercial terms, never bindings or Auth policy.
type ProductPlanFeatureTerms struct {
	Name                string `json:"name"`
	Label               string `json:"label"`
	MonthlyStarts       int64  `json:"monthly_starts"`
	UnitPriceMillicents int64  `json:"unit_price_millicents"`
	Starts              int64  `json:"starts"`
	RemainingStarts     int64  `json:"remaining_starts"`
	// IncludedStarts come first at no charge (ADR-20261021154511); omitted
	// when zero, so earlier previews hash as before.
	IncludedStarts int64 `json:"included_starts,omitempty"`
	// A usage-priced feature's unit terms (ADR-20261216100339), omitted
	// for other features so their previews hash as before.
	Unit                 string `json:"unit,omitempty"`
	UsagePriceMillicents int64  `json:"usage_price_millicents,omitempty"`
	IncludedUnits        int64  `json:"included_units,omitempty"`
	MonthlyUnits         int64  `json:"monthly_units,omitempty"`
}

// WithUsage adds a usage-priced feature's unit terms.
func (t ProductPlanFeatureTerms) WithUsage(feature ProductFeature, grant ProductFeatureGrant) ProductPlanFeatureTerms {
	if feature.Usage != nil {
		t.Unit, t.UsagePriceMillicents, t.IncludedUnits, t.MonthlyUnits = feature.Usage.Unit, grant.UsagePriceMillicents, grant.IncludedUnits, grant.MonthlyUnits
	}
	return t
}

type ProductPlanTerms struct {
	Plan     string                    `json:"plan"`
	Label    string                    `json:"label"`
	Revision string                    `json:"revision"`
	Currency string                    `json:"currency"`
	Features []ProductPlanFeatureTerms `json:"features"`
	// MonthlyFeeMillicents is the plan's monthly fee (ADR-20261021154511);
	// omitted when zero, so earlier previews hash as before.
	MonthlyFeeMillicents int64 `json:"monthly_fee_millicents,omitempty"`
	// TrialDays is the plan's free trial for a customer who has not had one
	// (ADR-20261021195901); omitted when zero.
	TrialDays int64 `json:"trial_days,omitempty"`
	// RequiresPaymentMethod and FallbackPlan say the plan is kept after a
	// trial only with a payment method on file, and which plan follows
	// otherwise (ADR-20261022180921); omitted when unset.
	RequiresPaymentMethod bool   `json:"requires_payment_method,omitempty"`
	FallbackPlan          string `json:"fallback_plan,omitempty"`
}

type ProductPlanOptions struct {
	Current      ProductPlanTerms   `json:"current"`
	Offers       []ProductPlanTerms `json:"offers"`
	Period       string             `json:"period"`
	HeadRevision string             `json:"head_revision"`
	Suspended    bool               `json:"suspended"`
}

type ProductPlanSelection struct {
	ID       string `json:"id"`
	Plan     string `json:"plan"`
	Revision string `json:"revision,omitempty"`
}

// ProductPlanPricing compares plan fees, excluding usage charges. The next
// month's fee assumes the proposed plan is still assigned. A nil run price
// means the plan has no available start for that feature under current usage.
type ProductPlanPricing struct {
	ThisMonthBeforeMillicents int64                 `json:"this_month_before_millicents"`
	ThisMonthAfterMillicents  int64                 `json:"this_month_after_millicents"`
	NextMonthAfterMillicents  int64                 `json:"next_month_after_millicents"`
	NextPeriod                string                `json:"next_period"`
	Runs                      []ProductPlanRunPrice `json:"runs"`
}

type ProductPlanRunPrice struct {
	Feature          string `json:"feature"`
	Starts           int64  `json:"starts"`
	BeforeMillicents *int64 `json:"before_millicents"`
	AfterMillicents  *int64 `json:"after_millicents"`
}

type ProductPlanChangePreview struct {
	Request        ProductPlanSelection `json:"request"`
	BeforeCustomer ProductCustomer      `json:"before_customer"`
	AfterCustomer  ProductCustomer      `json:"after_customer"`
	Before         ProductPlanTerms     `json:"before"`
	After          ProductPlanTerms     `json:"after"`
	Period         string               `json:"period"`
	HeadRevision   string               `json:"head_revision"`
	Hash           string               `json:"hash"`
	Pricing        *ProductPlanPricing  `json:"pricing,omitempty"`
}

type ProductPlanChangeConfirmation struct {
	Request      ProductPlanSelection `json:"request"`
	ExpectedHash string               `json:"expected_hash"`
}

type ProductPlanChangeReceipt struct {
	ID          string                   `json:"id"`
	Preview     ProductPlanChangePreview `json:"preview"`
	ActorRole   string                   `json:"actor_role"`
	EffectiveAt time.Time                `json:"effective_at"`
}

type ProductPlanChanges struct {
	Changes    []ProductPlanChangeReceipt `json:"changes"`
	NextCursor string                     `json:"next_cursor,omitempty"`
}
