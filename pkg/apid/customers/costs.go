package customers

import (
	"math/big"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/financial"
)

// AppCosts is each app's Gregale cost for a period (ADR-20261209093623
// amendment 1): its net allocation in the account's cost report plus its part
// of the plan fee, in millicents of Currency.
type AppCosts struct {
	// Millicents is each app's whole cost, PlanFeeMillicents included.
	Millicents map[string]int64
	// PlanFeeMillicents is the part of each app's cost that is plan fee.
	PlanFeeMillicents map[string]int64
	Currency          string
}

// AppCostsFromReport prices each app from the account's cost report: its net
// allocation across the meters, plus the plan fee shared by the apps'
// compute quantity. feeMillicents is the plan's monthly price; the current
// month's fee is prorated to the report's as-of time.
func AppCostsFromReport(report api.FinancialCostsResponse, feeMillicents int64) AppCosts {
	out := AppCosts{Millicents: map[string]int64{}, PlanFeeMillicents: map[string]int64{}, Currency: report.Currency}
	compute := map[string]int64{}
	for _, meter := range report.Meters {
		for _, contract := range meter.Accrued.Contracts {
			addAllocations(out.Millicents, contract.Allocations)
			if meter.Meter == "compute" {
				addQuantities(compute, contract.Allocations)
			}
		}
	}
	fee := ProratedFee(feeMillicents, report.PeriodStart, report.PeriodEnd, report.AsOf)
	for app, part := range ShareByQuantity(fee, compute) {
		out.PlanFeeMillicents[app] = part
		out.Millicents[app] += part
	}
	return out
}

func addAllocations(out map[string]int64, allocations []financial.Allocation) {
	for _, a := range allocations {
		if a.Attribution.AppID != "" {
			out[a.Attribution.AppID] += a.NetMillicents
		}
	}
}

func addQuantities(out map[string]int64, allocations []financial.Allocation) {
	for _, a := range allocations {
		if a.Attribution.AppID != "" && a.Quantity > 0 {
			out[a.Attribution.AppID] += a.Quantity
		}
	}
}

// ProratedFee is the part of a monthly fee that the period has used by asOf:
// the whole fee once asOf reaches the period's end, rounded down before it.
func ProratedFee(feeMillicents int64, start, end, asOf time.Time) int64 {
	if feeMillicents <= 0 || !end.After(start) || !asOf.After(start) {
		return 0
	}
	if !asOf.Before(end) {
		return feeMillicents
	}
	v := new(big.Int).Mul(big.NewInt(feeMillicents), big.NewInt(int64(asOf.Sub(start))))
	return v.Quo(v, big.NewInt(int64(end.Sub(start)))).Int64()
}

// ShareByQuantity splits total across the keys by their quantity, each part
// rounded down. With no quantity it splits nothing.
func ShareByQuantity(total int64, quantity map[string]int64) map[string]int64 {
	var sum int64
	for _, q := range quantity {
		sum += q
	}
	out := map[string]int64{}
	if total <= 0 || sum <= 0 {
		return out
	}
	for k, q := range quantity {
		if q > 0 {
			v := new(big.Int).Mul(big.NewInt(total), big.NewInt(q))
			out[k] = v.Quo(v, big.NewInt(sum)).Int64()
		}
	}
	return out
}
