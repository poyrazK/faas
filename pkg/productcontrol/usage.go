package productcontrol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/onebox-faas/faas/pkg/api"
)

var resultField = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

// validateUsage checks a feature's usage meter and every plan's grant of it
// (ADR-20261216100339). A grant of a feature without usage prices no units.
func validateUsage(spec api.ProductCatalogSpec) error {
	for name, feature := range spec.Features {
		if u := feature.Usage; u != nil && (!slug.MatchString(u.Unit) || len(u.Unit) > api.ProductControlMaxUnitNameBytes || !resultField.MatchString(u.ResultField)) {
			return fmt.Errorf("feature %q usage requires a unit name and a result_field naming a top-level result field", name)
		}
	}
	for plan, p := range spec.Plans {
		for feature, grant := range p.Features {
			if !validUsageGrant(spec.Features[feature].Usage != nil, grant) {
				return fmt.Errorf("invalid usage terms for %s/%s", plan, feature)
			}
		}
	}
	return nil
}

func validUsageGrant(usage bool, g api.ProductFeatureGrant) bool {
	if !usage {
		return g.UsagePriceMillicents == 0 && g.IncludedUnits == 0 && g.MonthlyUnits == 0
	}
	return g.MonthlyUnits >= 1 && g.MonthlyUnits <= api.ProductControlMaxMonthlyUnits &&
		g.UsagePriceMillicents >= 0 && g.UsagePriceMillicents <= api.ProductControlMaxUsagePriceMillicents &&
		g.IncludedUnits >= 0 && g.IncludedUnits <= g.MonthlyUnits
}

// UsesUsagePricing reports whether a catalog has a usage-priced feature.
func UsesUsagePricing(spec api.ProductCatalogSpec) bool {
	for _, feature := range spec.Features {
		if feature.Usage != nil {
			return true
		}
	}
	return false
}

// SettleUnits bills a successful usage run: the integer its result reports
// in the receipt's result field, at most MaxUnits, and nothing when the
// result does not report one. Units beyond the run's included units cost
// UsagePriceMillicents each (ADR-20261216100339).
func SettleUnits(r api.ProductOperationReceipt, result json.RawMessage) (units int64, reported, capped bool, amount int64) {
	if r.MaxUnits <= 0 {
		return 0, false, false, 0
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(result, &fields) == nil {
		// Decode into any: a JSON string would decode into json.Number.
		var value any
		d := json.NewDecoder(bytes.NewReader(fields[r.ResultField]))
		d.UseNumber()
		if d.Decode(&value) == nil {
			if n, ok := value.(json.Number); ok {
				if v, err := n.Int64(); err == nil && v >= 0 {
					units, reported = v, true
				}
			}
		}
	}
	if units > r.MaxUnits {
		units, capped = r.MaxUnits, true
	}
	return units, reported, capped, r.UsagePriceMillicents * max(0, units-r.IncludedUnits)
}

// IncludedUnitsUsed is the included units a run of a usage feature holds:
// its allocation while unsettled, what it billed of it once succeeded and
// none once it failed, was cancelled or waived.
func IncludedUnitsUsed(r api.ProductOperationReceipt, resolved api.OperationState, waived bool) int64 {
	switch {
	case waived:
		return 0
	case resolved == "":
		return r.IncludedUnits
	case resolved == api.OperationSucceeded:
		return min(r.Units, r.IncludedUnits)
	}
	return 0
}

// UnitsInUse is the units a run counts against its month: its maximum while
// unsettled, what it billed once succeeded and none otherwise.
func UnitsInUse(r api.ProductOperationReceipt, resolved api.OperationState, waived bool) int64 {
	switch {
	case waived:
		return 0
	case resolved == "":
		return r.MaxUnits
	case resolved == api.OperationSucceeded:
		return r.Units
	}
	return 0
}
