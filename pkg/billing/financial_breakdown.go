package billing

import (
	"sort"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/financial"
)

// CostGroupKey is the group an allocation belongs to in a breakdown.
type CostGroupKey struct {
	ID   string
	Name string
	Kind string
}

type costGroupMeterKey struct{ meter, unit string }

// BreakdownFinancialCosts sums the report's allocations by the group groupOf
// gives each one (ADR-20261203075738). The groups add up to the allocated
// totals of the report's meters, so allowance shares stay as allocated. Groups
// are ordered by net cost, largest first, then by name.
func BreakdownFinancialCosts(report api.FinancialCostsResponse, by string, groupOf func(financial.Attribution) CostGroupKey) *api.FinancialCostBreakdown {
	groups := map[CostGroupKey]*api.FinancialCostGroup{}
	meters := map[CostGroupKey]map[costGroupMeterKey]*api.FinancialCostGroupMeter{}
	for _, meter := range report.Meters {
		for _, contract := range meter.Accrued.Contracts {
			for _, allocation := range contract.Allocations {
				key := groupOf(allocation.Attribution)
				group := groups[key]
				if group == nil {
					group = &api.FinancialCostGroup{ID: key.ID, Name: key.Name, Kind: key.Kind}
					groups[key] = group
					meters[key] = map[costGroupMeterKey]*api.FinancialCostGroupMeter{}
				}
				group.NetMillicents += allocation.NetMillicents
				mk := costGroupMeterKey{meter: meter.Meter, unit: contract.Price.Unit}
				line := meters[key][mk]
				if line == nil {
					line = &api.FinancialCostGroupMeter{Meter: mk.meter, Unit: mk.unit}
					meters[key][mk] = line
				}
				line.Quantity += allocation.Quantity
				line.NetMillicents += allocation.NetMillicents
			}
		}
	}
	out := &api.FinancialCostBreakdown{By: by, Groups: make([]api.FinancialCostGroup, 0, len(groups))}
	for key, group := range groups {
		group.Meters = make([]api.FinancialCostGroupMeter, 0, len(meters[key]))
		for _, line := range meters[key] {
			group.Meters = append(group.Meters, *line)
		}
		sort.Slice(group.Meters, func(i, j int) bool {
			if group.Meters[i].Meter != group.Meters[j].Meter {
				return group.Meters[i].Meter < group.Meters[j].Meter
			}
			return group.Meters[i].Unit < group.Meters[j].Unit
		})
		out.Groups = append(out.Groups, *group)
	}
	sort.Slice(out.Groups, func(i, j int) bool {
		a, b := out.Groups[i], out.Groups[j]
		if a.NetMillicents != b.NetMillicents {
			return a.NetMillicents > b.NetMillicents
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.ID < b.ID
	})
	return out
}
