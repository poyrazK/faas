package mcpmanagement

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// An agent reads the plan that lifts a refusal, and its price, from the tool
// error itself (ADR-20261225143614 §1).
func TestToolErrorCarriesPlanUpgrade(t *testing.T) {
	m := &management{opts: Options{Token: testToken}}
	refusal := api.ErrPlanLimitApps(api.MustLimitsFor(api.PlanFree), 1)
	got := m.toolError(&api.APIError{Problem: *refusal}).StructuredContent.(ToolError)
	if got.PlanUpgrade == nil || got.PlanUpgrade.Plan != api.PlanHobby || got.PlanUpgrade.MonthlyPriceCents != 1000 {
		t.Fatalf("plan_upgrade = %+v, want hobby at 1000 cents", got.PlanUpgrade)
	}
	company := api.ErrPlanLimitApps(api.MustLimitsFor(api.PlanFree), 1).ForOrganization("acme")
	if got := m.toolError(&api.APIError{Problem: *company}).StructuredContent.(ToolError); got.PlanUpgrade == nil || got.PlanUpgrade.Organization != "acme" {
		t.Fatalf("plan_upgrade = %+v, want acme's", got.PlanUpgrade)
	}
	top := api.ErrPlanLimitApps(api.MustLimitsFor(api.PlanScale), 100)
	if got := m.toolError(&api.APIError{Problem: *top}).StructuredContent.(ToolError); got.PlanUpgrade != nil {
		t.Fatalf("no plan lifts a Scale refusal, got %+v", got.PlanUpgrade)
	}
}
