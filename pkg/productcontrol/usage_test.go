package productcontrol

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261216100339
func TestUsageCatalogValidation(t *testing.T) {
	base := func() api.ProductCatalogSpec {
		return api.ProductCatalogSpec{Currency: "EUR", Features: map[string]api.ProductFeature{"export": {Label: "Export", DefinitionID: uuid.NewString(), Usage: &api.ProductUsageMeter{Unit: "row", ResultField: "rows"}}},
			Plans: map[string]api.ProductPlan{"pro": {Label: "Pro", Features: map[string]api.ProductFeatureGrant{"export": {MonthlyStarts: 10, UsagePriceMillicents: 10, IncludedUnits: 100, MonthlyUnits: 500}}}}}
	}
	if _, err := Compile(base()); err != nil {
		t.Fatalf("valid usage catalog: %v", err)
	}
	if !UsesPlanPricing(base()) {
		t.Fatal("a usage catalog needs the plan pricing gate")
	}
	grant := func(s *api.ProductCatalogSpec, g api.ProductFeatureGrant) {
		s.Plans["pro"] = api.ProductPlan{Label: "Pro", Features: map[string]api.ProductFeatureGrant{"export": g}}
	}
	for name, mutate := range map[string]func(*api.ProductCatalogSpec){
		"unit":  func(s *api.ProductCatalogSpec) { s.Features["export"].Usage.Unit = "Rows!" },
		"field": func(s *api.ProductCatalogSpec) { s.Features["export"].Usage.ResultField = "a.b" },
		"no monthly": func(s *api.ProductCatalogSpec) {
			grant(s, api.ProductFeatureGrant{MonthlyStarts: 10, UsagePriceMillicents: 10})
		},
		"included > max": func(s *api.ProductCatalogSpec) {
			grant(s, api.ProductFeatureGrant{MonthlyStarts: 10, IncludedUnits: 6, MonthlyUnits: 5})
		},
		"price": func(s *api.ProductCatalogSpec) {
			grant(s, api.ProductFeatureGrant{MonthlyStarts: 10, UsagePriceMillicents: api.ProductControlMaxUsagePriceMillicents + 1, MonthlyUnits: 5})
		},
		"monthly too big": func(s *api.ProductCatalogSpec) {
			grant(s, api.ProductFeatureGrant{MonthlyStarts: 10, MonthlyUnits: api.ProductControlMaxMonthlyUnits + 1})
		},
		"units on a flat feature": func(s *api.ProductCatalogSpec) {
			f := s.Features["export"]
			f.Usage = nil
			s.Features["export"] = f
		},
	} {
		spec := base()
		mutate(&spec)
		if _, err := Compile(spec); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
}

// adr: 20261216100339
func TestSettleUnits(t *testing.T) {
	r := api.ProductOperationReceipt{MaxUnits: 100, ResultField: "rows", UsagePriceMillicents: 10, IncludedUnits: 30}
	for _, tc := range []struct {
		result           string
		units, amount    int64
		reported, capped bool
	}{
		{`{"rows":50}`, 50, 200, true, false},
		{`{"rows":20}`, 20, 0, true, false},
		{`{"rows":500}`, 100, 700, true, true},
		{`{"rows":0}`, 0, 0, true, false},
		{`{"rows":-1}`, 0, 0, false, false},
		{`{"rows":1.5}`, 0, 0, false, false},
		{`{"rows":"7"}`, 0, 0, false, false},
		{`{}`, 0, 0, false, false},
		{`[1]`, 0, 0, false, false},
		{``, 0, 0, false, false},
	} {
		units, reported, capped, amount := SettleUnits(r, json.RawMessage(tc.result))
		if units != tc.units || reported != tc.reported || capped != tc.capped || amount != tc.amount {
			t.Fatalf("%s: units %d reported %v capped %v amount %d", tc.result, units, reported, capped, amount)
		}
	}
	if units, _, _, amount := SettleUnits(api.ProductOperationReceipt{}, json.RawMessage(`{"rows":5}`)); units != 0 || amount != 0 {
		t.Fatal("a run without usage bills no units")
	}
}
