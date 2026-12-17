package product

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261216100339 — amendment 1: a usage-priced catalog needs its own
// release gate besides the plan pricing one, which may already be on while
// earlier apid replicas still run.
func TestProductUsagePricingGate(t *testing.T) {
	spec := api.ProductCatalogSpec{Currency: "EUR", Features: map[string]api.ProductFeature{"export": {Label: "Export", Usage: &api.ProductUsageMeter{Unit: "row", ResultField: "rows"}}},
		Plans: map[string]api.ProductPlan{"pro": {Features: map[string]api.ProductFeatureGrant{"export": {MonthlyStarts: 10, UsagePriceMillicents: 10, MonthlyUnits: 500}}}}}
	on := func() bool { return true }
	s := &Service{PlanPricingEnabled: on}
	err := s.checkPlanPricing(spec)
	if !errors.Is(err, errUsagePricingUnavailable) {
		t.Fatalf("usage catalog with only plan pricing on: %v", err)
	}
	w := httptest.NewRecorder()
	respond(w, nil, err)
	var problem api.Problem
	if json.Unmarshal(w.Body.Bytes(), &problem) != nil || w.Code != http.StatusConflict || problem.Code != api.CodeProductUsagePricingUnavailable {
		t.Fatalf("refusal = %d %s", w.Code, w.Body)
	}
	s = &Service{UsagePricingEnabled: on}
	if err := s.checkPlanPricing(spec); !errors.Is(err, errPlanPricingUnavailable) {
		t.Fatalf("usage catalog with only usage pricing on: %v", err)
	}
	s.PlanPricingEnabled = on
	if err := s.checkPlanPricing(spec); err != nil {
		t.Fatalf("usage catalog with both gates on: %v", err)
	}
	flat := api.ProductCatalogSpec{Currency: "EUR", Plans: map[string]api.ProductPlan{"pro": {Features: map[string]api.ProductFeatureGrant{"export": {MonthlyStarts: 10, UnitPriceMillicents: 100}}}}}
	if err := (&Service{}).checkPlanPricing(flat); err != nil {
		t.Fatalf("flat catalog with both gates off: %v", err)
	}
}
