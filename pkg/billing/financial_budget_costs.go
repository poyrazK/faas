package billing

import (
	"context"
	"math/big"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/financial"
	"github.com/onebox-faas/faas/pkg/state"
)

// ReadFinancialBudgetCosts is ReadFinancialCosts plus the meters only budgets
// count (ADR-20270101150000), read only when one of specs selects them. The
// extra meters are left out of KnownUsageMillicents and of every cost report:
// a provider's own bill and prepaid credit are not Gregale usage charges.
func ReadFinancialBudgetCosts(ctx context.Context, store state.Store, account string, specs []financial.BudgetSpec, start, now time.Time) (api.FinancialCostsResponse, error) {
	report, err := ReadFinancialCosts(ctx, store, account, start, now)
	if err != nil {
		return report, err
	}
	selected := func(meter string) bool {
		return slices.ContainsFunc(specs, func(p financial.BudgetSpec) bool { return slices.Contains(p.Meters, meter) })
	}
	costs, ok := store.(state.FinancialBudgetCostStore)
	if !ok {
		return report, nil // the evaluation reports each one as missing_meter
	}
	period := budgetPeriod{account: account, start: report.PeriodStart, end: report.PeriodEnd, asOf: report.AsOf, now: now.UTC()}
	if selected(financial.MeterManagedPostgres) {
		m, err := managedPostgresBudgetMeter(ctx, store, costs, period)
		if err != nil {
			return report, err
		}
		report.Meters = append(report.Meters, m)
	}
	if selected(financial.MeterModels) || selected(financial.MeterProviderModels) {
		spend, err := costs.FinancialModelSpend(ctx, account, period.start, period.end)
		if err != nil {
			return report, err
		}
		for _, name := range []string{financial.MeterModels, financial.MeterProviderModels} {
			var allocations []financial.Allocation
			for _, s := range spend {
				if s.Supplied == (name == financial.MeterModels) {
					allocations = append(allocations, financial.Allocation{Attribution: s.Attribution, GrossMillicents: s.Millicents, NetMillicents: s.Millicents})
				}
			}
			// The gateway settles each call as it ends, so spend is current.
			m, err := period.meter(name, period.asOf, true, allocations)
			if err != nil {
				return report, err
			}
			report.Meters = append(report.Meters, m)
		}
	}
	return report, nil
}

type budgetPeriod struct {
	account               string
	start, end, asOf, now time.Time
}

// managedPostgresBudgetMeter prices each database's usage at the overage
// rates, before any allowance, as its gross cost. Net is the overage the
// subject was charged this month, split by that gross cost.
func managedPostgresBudgetMeter(ctx context.Context, store state.Store, costs state.FinancialBudgetCostStore, p budgetPeriod) (api.FinancialMeterCosts, error) {
	usage, through, err := costs.FinancialDatabaseUsage(ctx, p.account, p.start, p.end)
	if err != nil {
		return api.FinancialMeterCosts{}, err
	}
	var charged int64
	if charges, ok := store.(state.ManagedPostgresLiveChargeStore); ok {
		if charged, _, err = charges.LiveManagedPostgresMillicents(ctx, p.account, p.start); err != nil {
			return api.FinancialMeterCosts{}, err
		}
	}
	allocations := make([]financial.Allocation, 0, len(usage)+1)
	total := new(big.Int)
	for _, u := range usage {
		gross, err := databaseGrossMillicents(u, p.end.Sub(p.start))
		if err != nil {
			return api.FinancialMeterCosts{}, err
		}
		total.Add(total, big.NewInt(gross))
		allocations = append(allocations, financial.Allocation{Shared: true, Users: u.Users, GrossMillicents: gross})
	}
	if total.Sign() == 0 && charged > 0 {
		// A charge whose usage is gone stays in the account budget.
		allocations = append(allocations, financial.Allocation{Shared: true, GrossMillicents: charged})
		total.SetInt64(charged)
	}
	// Cumulative rounding makes the parts add up to the charge exactly.
	before, given := new(big.Int), int64(0)
	for i := range allocations {
		if total.Sign() == 0 {
			break
		}
		before.Add(before, big.NewInt(allocations[i].GrossMillicents))
		upTo := new(big.Int).Mul(before, big.NewInt(charged))
		next := upTo.Quo(upTo, total).Int64()
		allocations[i].NetMillicents, given = next-given, next
		allocations[i].AllowanceMillicents = max(allocations[i].GrossMillicents-allocations[i].NetMillicents, 0)
	}
	if through.IsZero() || through.After(p.asOf) {
		through = p.asOf
	}
	through = maxTime(through, p.start)
	closed := !p.now.Before(p.end)
	fresh := closed && !through.Before(p.end) || p.now.Sub(through) <= api.FinancialManagedPostgresUsageFreshness
	return p.meter(financial.MeterManagedPostgres, through, fresh, allocations)
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// databaseGrossMillicents prices a database's usage at the public overage
// rates, flooring each meter's fraction of a millicent as the charge does.
func databaseGrossMillicents(u state.FinancialDatabaseUsage, month time.Duration) (int64, error) {
	total := new(big.Int)
	add := func(quantity, rate int64, unit *big.Int) {
		p := new(big.Int).Mul(big.NewInt(max(quantity, 0)), big.NewInt(rate))
		total.Add(total, p.Quo(p, unit))
	}
	times := func(a, b int64) *big.Int { return new(big.Int).Mul(big.NewInt(a), big.NewInt(b)) }
	const gb = 1_000_000_000
	add(u.ComputeUnitSeconds, api.ManagedPostgresOverageMillicentsPerComputeUnitHour, big.NewInt(3600))
	add(u.StorageByteSeconds, api.ManagedPostgresStorageOverageMillicentsPerGiBMonth, times(1<<30, int64(month/time.Second)))
	add(u.HistoryByteSeconds, api.ManagedPostgresRestoreHistoryOverageMillicentsPerGBMonth, times(gb, api.ManagedPostgresHistoryMonthSeconds))
	add(u.SnapshotByteSeconds, api.ManagedPostgresSnapshotOverageMillicentsPerGBMonth, times(gb, api.ManagedPostgresHistoryMonthSeconds))
	add(u.EgressBytes, api.ManagedPostgresEgressOverageMillicentsPerGB, big.NewInt(gb))
	if !total.IsInt64() {
		return 0, financial.ErrOverflow
	}
	return total.Int64(), nil
}

// meter reports priced allocations as a meter. Its quantity is the gross cost
// itself, so a scope's share of the quantity is its share of the money and
// ProjectFinancialBudget scales it like any other meter.
func (p budgetPeriod) meter(name string, through time.Time, fresh bool, allocations []financial.Allocation) (api.FinancialMeterCosts, error) {
	gross, net := new(big.Int), new(big.Int)
	for i := range allocations {
		allocations[i].Quantity = allocations[i].GrossMillicents
		gross.Add(gross, big.NewInt(allocations[i].GrossMillicents))
		net.Add(net, big.NewInt(allocations[i].NetMillicents))
	}
	if !gross.IsInt64() || !net.IsInt64() {
		return api.FinancialMeterCosts{}, financial.ErrOverflow
	}
	expected, reported := int64(p.asOf.Sub(p.start)/time.Minute), int64(through.Sub(p.start)/time.Minute)
	out := api.FinancialMeterCosts{Meter: name, PriceContracts: []api.FinancialPriceContract{},
		Coverage: api.FinancialMeterCoverage{Complete: true, Fresh: fresh, Projectable: true, ExpectedMinutes: expected, CompleteMinutes: reported, Reasons: []string{}},
		Forecast: financial.Forecast{Method: "elapsed_time_run_rate_v1", AccountID: p.account, Meter: name, Currency: api.BillingCurrency, PeriodStart: p.start, PeriodEnd: p.end, CompleteThrough: through},
	}
	price := financial.Price{Version: "budget-" + name + "-v1", Meter: name, Currency: api.BillingCurrency, Unit: "gross_millicents", UnitQuantity: 1, MillicentsPerUnit: 1}
	out.Accrued = financial.ContractCosts{Meter: name, Quantity: gross.Int64(), NetMillicents: net.Int64(), AllowanceMethod: "priced_at_source", Contracts: []financial.MeterCost{{
		Price: price, Quantity: gross.Int64(), GrossMillicents: gross.Int64(), AllowanceMillicents: max(gross.Int64()-net.Int64(), 0), NetMillicents: net.Int64(),
		AllocationMethod: "resource", Allocations: allocations,
	}}}
	out.Forecast.PriceVersion = price.Version
	if !fresh {
		out.Coverage.Reasons = append(out.Coverage.Reasons, "stale_evidence")
	}
	elapsed := through.Sub(p.start)
	switch {
	case !p.now.Before(p.end):
		out.Forecast.Reason = "period_closed"
	case !fresh:
		out.Forecast.Reason = "stale_evidence"
	case elapsed < 24*time.Hour:
		out.Forecast.Reason = "insufficient_history"
	default:
		scale := func(n *big.Int) (*int64, error) {
			v := new(big.Int).Mul(n, big.NewInt(int64(p.end.Sub(p.start))))
			if v.Quo(v, big.NewInt(int64(elapsed))); !v.IsInt64() {
				return nil, financial.ErrOverflow
			}
			n64 := v.Int64()
			return &n64, nil
		}
		var err error
		if out.Forecast.ProjectedQuantity, err = scale(gross); err != nil {
			return out, err
		}
		if out.Forecast.ProjectedNetMillicents, err = scale(net); err != nil {
			return out, err
		}
		out.Forecast.Available = true
	}
	return out, nil
}
