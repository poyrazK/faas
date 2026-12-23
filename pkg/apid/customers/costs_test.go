package customers_test

import (
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/customers"
	"github.com/onebox-faas/faas/pkg/financial"
)

func TestProratedFee(t *testing.T) {
	start := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC) // 30 days
	end := start.AddDate(0, 1, 0)
	for _, tc := range []struct {
		name string
		fee  int64
		asOf time.Time
		want int64
	}{
		{"closed month is the whole fee", 2_000_000, end.Add(time.Hour), 2_000_000},
		{"a third of the month", 3_000_000, start.Add(10 * 24 * time.Hour), 1_000_000},
		{"rounds down", 1_000, start.Add(time.Hour), 1},
		{"before the month", 2_000_000, start, 0},
		{"no fee", 0, start.Add(24 * time.Hour), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := customers.ProratedFee(tc.fee, start, end, tc.asOf); got != tc.want {
				t.Fatalf("ProratedFee = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestShareByQuantity(t *testing.T) {
	for _, tc := range []struct {
		name     string
		total    int64
		quantity map[string]int64
		want     map[string]int64
	}{
		{"by quantity, rounded down", 1_000, map[string]int64{"a": 1, "b": 2}, map[string]int64{"a": 333, "b": 666}},
		{"no quantity splits nothing", 1_000, map[string]int64{"a": 0}, map[string]int64{}},
		{"nothing to split", 0, map[string]int64{"a": 5}, map[string]int64{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := customers.ShareByQuantity(tc.total, tc.quantity)
			if len(got) != len(tc.want) {
				t.Fatalf("ShareByQuantity = %v, want %v", got, tc.want)
			}
			for k, v := range tc.want {
				if got[k] != v {
					t.Fatalf("ShareByQuantity = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

// An app's cost is its net allocation on every meter plus the prorated plan
// fee shared by compute quantity only (ADR-20261209093623 amendment 1).
func TestAppCostsFromReport(t *testing.T) {
	start := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	alloc := func(app string, quantity, net int64) financial.Allocation {
		return financial.Allocation{Attribution: financial.Attribution{AppID: app}, Quantity: quantity, NetMillicents: net}
	}
	meter := func(name string, allocations ...financial.Allocation) api.FinancialMeterCosts {
		return api.FinancialMeterCosts{Meter: name, Accrued: financial.ContractCosts{Contracts: []financial.MeterCost{{Allocations: allocations}}}}
	}
	report := api.FinancialCostsResponse{Currency: "USD", PeriodStart: start, PeriodEnd: start.AddDate(0, 1, 0),
		AsOf: start.Add(15 * 24 * time.Hour), // half of April
		Meters: []api.FinancialMeterCosts{
			meter("compute", alloc("a", 3_000, 0), alloc("b", 1_000, 400)),
			meter("egress", alloc("a", 999_999, 50)),
		}}
	got := customers.AppCostsFromReport(report, 2_000_000)
	// Half of the fee (1,000,000) splits 3:1 by compute quantity; egress
	// quantity does not count.
	if got.Currency != "USD" || got.PlanFeeMillicents["a"] != 750_000 || got.PlanFeeMillicents["b"] != 250_000 ||
		got.Millicents["a"] != 750_050 || got.Millicents["b"] != 250_400 {
		t.Fatalf("AppCostsFromReport = %+v", got)
	}
}

// adr: 20261209093623 — amendment 1: only USD margins below zero count,
// most negative first.
func TestNegatives(t *testing.T) {
	margin := func(v int64) *int64 { return &v }
	entry := func(id, currency string, m *int64) api.Customer360ListEntry {
		return api.Customer360ListEntry{Customer: api.PlatformTenantResponse{ID: id}, RevenueCurrency: currency, MarginMillicents: m}
	}
	got := customers.Negatives([]api.Customer360ListEntry{
		entry("small-loss", api.BillingCurrency, margin(-10)),
		entry("profit", api.BillingCurrency, margin(500)),
		entry("eur-loss", "EUR", margin(-900)),
		entry("no-margin", api.BillingCurrency, nil),
		entry("even", api.BillingCurrency, margin(0)),
		entry("big-loss", api.BillingCurrency, margin(-700)),
	})
	var ids []string
	for _, e := range got {
		ids = append(ids, e.Customer.ID)
	}
	if want := []string{"big-loss", "small-loss"}; !slices.Equal(ids, want) {
		t.Fatalf("negatives = %v, want %v", ids, want)
	}
}
