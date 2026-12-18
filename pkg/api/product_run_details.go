package api

import "time"

// ProductRunDetails is a customer projection of retained commercial evidence.
// It contains no input, result, execution diagnostics, owner notes or review.
type ProductRunDetails struct {
	AccountID      string               `json:"account_id"`
	AppID          string               `json:"app_id"`
	TenantID       string               `json:"tenant_id"`
	OperationID    string               `json:"operation_id"`
	Feature        string               `json:"feature"`
	Plan           string               `json:"plan"`
	Period         string               `json:"period"`
	AdmittedAt     time.Time            `json:"admitted_at"`
	ObservedAt     time.Time            `json:"observed_at"`
	StartsConsumed int64                `json:"starts_consumed"`
	Allowance      *ProductRunAllowance `json:"allowance,omitempty"`
	Outcome        ProductRunOutcome    `json:"outcome"`
	Charge         *ProductRunCharge    `json:"charge,omitempty"`
	// CustomerKeyID names the API key that started the run, empty when a
	// session did (ADR-20261216185411).
	CustomerKeyID string `json:"customer_key_id,omitempty"`
}

// Allowance describes admission, never the workspace's current balance. Older
// receipts legitimately lack this evidence; their allowance is omitted.
type ProductRunAllowance struct {
	MonthlyStarts int64 `json:"monthly_starts"`
	StartsBefore  int64 `json:"starts_before"`
	StartsAfter   int64 `json:"starts_after"`
}

type ProductRunOutcome struct {
	State            string     `json:"state"`
	ResolvedAt       *time.Time `json:"resolved_at,omitempty"`
	DetailsAvailable bool       `json:"details_available"`
	ResultAvailable  bool       `json:"result_available"`
}

// Charge is absent without current ViewBilling permission. Unknown charges
// omit amounts rather than asserting zero. Credits retain their negative sign.
// Neither finalization nor a credit establishes payment or a cash refund.
type ProductRunCharge struct {
	State               string               `json:"state"`
	Currency            string               `json:"currency"`
	UnitPriceMillicents int64                `json:"unit_price_millicents"`
	AmountMillicents    *int64               `json:"amount_millicents,omitempty"`
	CreditMillicents    int64                `json:"credit_millicents"`
	CreditCount         int64                `json:"credit_count"`
	NetAmountMillicents *int64               `json:"net_amount_millicents,omitempty"`
	Statement           *ProductRunStatement `json:"statement,omitempty"`
	// A usage-priced run's units (ADR-20261216100339): the most it may
	// bill, what it billed once it succeeded, whether its result reported
	// them or was capped at MaxUnits, and their part of AmountMillicents.
	Unit                  string `json:"unit,omitempty"`
	MaxUnits              int64  `json:"max_units,omitempty"`
	Units                 int64  `json:"units,omitempty"`
	UnitsReported         bool   `json:"units_reported,omitempty"`
	UnitsCapped           bool   `json:"units_capped,omitempty"`
	UsageAmountMillicents int64  `json:"usage_amount_millicents,omitempty"`
}

// ChargeMillicents is a successful run's charge: its per-run price and its
// units (ADR-20261216100339).
func (c ProductRunCharge) ChargeMillicents() int64 {
	return c.UnitPriceMillicents + c.UsageAmountMillicents
}

type ProductRunStatement struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
}
