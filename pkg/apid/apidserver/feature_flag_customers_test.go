package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261217171317: rules name customers by ref:EXTERNAL_REF (resolved to
// the UUID at save), gregale.tenant_plan names existing plans, a plan an
// enabled rule names cannot be renamed, and tenant plan rules need the SDK
// capability.
func TestFeatureFlagCustomerRefsAndTenantPlans(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.CustomerFlags)
	ctx := context.Background()
	accountID := (*e.Acct()).ID
	if _, err := (*e.Store()).CreateProject(ctx, state.Project{AccountID: accountID, Slug: "flags", ProductionBranch: "main", ScanSource: state.ProjectScanSourceCompose}); err != nil {
		t.Fatal(err)
	}
	acme, _, err := (*e.Store()).CreatePlatformTenant(ctx, accountID, "acme", "Acme", 100)
	if err != nil {
		t.Fatal(err)
	}
	plan := tenantJSON[api.PlatformTenantPlanResponse](t, e, http.MethodPost, "/v1/account/platform-tenant-plans",
		api.PlatformTenantPlanRequest{Name: "pro", Currency: "USD", PriceMillicentsPerUnit: 100}, http.StatusCreated)

	path := "/v1/projects/flags/environments/production/flags"
	put := func(version int64, cfg flags.Config) (int, []byte) {
		res := e.Do(t, http.MethodPut, path, apidserver.UpdateFeatureFlagsRequest{ExpectedVersion: &version, Config: cfg}, nil)
		return res.Code, res.Body.Bytes()
	}
	planRule := func(plans ...string) flags.Rule {
		return flags.Rule{ID: "paid", Value: true, Attributes: []flags.Condition{{Attribute: flags.AttributeTenantPlan, Op: flags.OpIn, Values: plans}}}
	}
	cfg := flags.Config{Groups: map[string][]string{"vip": {"ref:acme"}}, Flags: []flags.Flag{
		{Key: "export", Enabled: true, Default: false, Rules: []flags.Rule{{ID: "named", Customers: []string{"ref:acme"}, Value: true}}},
		{Key: "plan-tools", Enabled: true, Default: false, Rules: []flags.Rule{planRule("enterprise")}},
	}}
	if code, body := put(0, cfg); code != http.StatusBadRequest || !strings.Contains(string(body), "enterprise") {
		t.Fatalf("unknown plan saved: %d %s", code, body)
	}
	cfg.Flags[1].Rules[0] = planRule("pro", "-")
	cfg.Flags[0].Rules[0].Customers = []string{"ref:nobody"}
	if code, body := put(0, cfg); code == http.StatusOK || !strings.Contains(string(body), "nobody") {
		t.Fatalf("unknown ref saved: %d %s", code, body)
	}
	cfg.Flags[0].Rules[0].Customers = []string{"ref:acme"}
	code, body := put(0, cfg)
	if code != http.StatusOK {
		t.Fatalf("publish: %d %s", code, body)
	}
	var saved state.FeatureFlagVersion
	if err := json.Unmarshal(body, &saved); err != nil {
		t.Fatal(err)
	}
	if got := saved.Flags[0].Rules[0].Customers; !slices.Equal(got, []string{acme.ID}) || !slices.Equal(saved.Groups["vip"], []string{acme.ID}) {
		t.Fatalf("refs not resolved: rule %v group %v", got, saved.Groups["vip"])
	}

	res := e.Do(t, http.MethodPost, path+"/export/inspect", apidserver.InspectFeatureFlagRequest{CustomerID: "ref:acme"}, nil)
	var d flags.Decision
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &d) != nil || d.Value != true || d.RuleID != "named" {
		t.Fatalf("inspect by ref: %d %s", res.Code, res.Body.String())
	}

	// inspect knows the customer's plan and cohorts, as the gateway stamps
	// them, and a supplied attribute wins (amendment 1).
	inspect := func(key string, attrs map[string]string) flags.Decision {
		t.Helper()
		res := e.Do(t, http.MethodPost, path+"/"+key+"/inspect", apidserver.InspectFeatureFlagRequest{CustomerID: acme.ID, Attributes: attrs}, nil)
		var d flags.Decision
		if err := json.Unmarshal(res.Body.Bytes(), &d); res.Code != http.StatusOK || err != nil {
			t.Fatalf("inspect %s: %d %s", key, res.Code, res.Body.String())
		}
		return d
	}
	if d := inspect("plan-tools", nil); d.RuleID != "paid" { // the rule names "-", no plan
		t.Fatalf("inspect without a plan: %+v", d)
	}
	if d := inspect("plan-tools", map[string]string{flags.AttributeTenantPlan: "other"}); d.Reason != "default" {
		t.Fatalf("a supplied plan must win: %+v", d)
	}

	// Request evidence and outcomes take ref: too; an unknown one is a 404
	// before any telemetry is read.
	for _, sub := range []string{"/export/requests", "/export/outcomes"} {
		if res := e.Do(t, http.MethodGet, path+sub+"?customer_id=ref:nobody", nil, nil); res.Code != http.StatusNotFound {
			t.Fatalf("%s by an unknown ref: %d %s", sub, res.Code, res.Body.String())
		}
	}

	rename := api.PlatformTenantPlanRequest{Name: "premium", Currency: "USD", PriceMillicentsPerUnit: 100}
	problem := tenantJSON[api.Problem](t, e, http.MethodPut, "/v1/account/platform-tenant-plans/"+plan.ID, rename, http.StatusConflict)
	if !strings.Contains(problem.Detail, "plan-tools") {
		t.Fatalf("rename refusal names no flag: %+v", problem)
	}
	// A disabled rule still holds the name: saving checks every rule.
	saved.Flags[1].Enabled = false
	if code, body := put(1, saved.Config); code != http.StatusOK {
		t.Fatalf("disable: %d %s", code, body)
	}
	tenantJSON[api.Problem](t, e, http.MethodPut, "/v1/account/platform-tenant-plans/"+plan.ID, rename, http.StatusConflict)
	saved.Flags[1].Rules = nil
	if code, body := put(2, saved.Config); code != http.StatusOK {
		t.Fatalf("drop the plan rule: %d %s", code, body)
	}
	tenantJSON[api.PlatformTenantPlanResponse](t, e, http.MethodPut, "/v1/account/platform-tenant-plans/"+plan.ID, rename, http.StatusOK)
	// Version 1 names the old plan name: restoring it is refused.
	three := int64(3)
	res = e.Do(t, http.MethodPost, path+"/rollback", map[string]any{"expected_version": three, "version": 1}, nil)
	if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), "pro") {
		t.Fatalf("rollback to a removed plan: %d %s", res.Code, res.Body.String())
	}
}

// ADR 20261119102741 amendment 1: an SDK without cohort-targeting-v1
// refuses a bundle naming gregale.cohort, so the runtime endpoint asks for
// the capability.
func TestFeatureFlagCapabilityRequiredForCohortRules(t *testing.T) {
	config := flags.Config{Flags: []flags.Flag{{Key: "power", Enabled: true, Rules: []flags.Rule{{ID: "beta", Attributes: []flags.Condition{{Attribute: flags.AttributeCohort, Op: flags.OpIn, Values: []string{"beta"}}}}}}}}
	if got := apidserver.FeatureFlagRequiredCapabilities(config); !slices.Contains(got, api.FlagSDKCohortCapability) {
		t.Fatalf("cohort flag required %v", got)
	}
	config.Flags[0].Enabled = false
	if got := apidserver.FeatureFlagRequiredCapabilities(config); len(got) != 0 {
		t.Fatalf("disabled cohort flag required %v", got)
	}
}

func TestFeatureFlagCapabilityRequiredForTenantPlanRules(t *testing.T) {
	config := flags.Config{Flags: []flags.Flag{{Key: "paid", Enabled: true, Rules: []flags.Rule{{ID: "pro", Attributes: []flags.Condition{{Attribute: flags.AttributeTenantPlan, Op: flags.OpIn, Values: []string{"pro"}}}}}}}}
	if got := apidserver.FeatureFlagRequiredCapabilities(config); !slices.Contains(got, api.FlagSDKTenantPlanCapability) {
		t.Fatalf("tenant plan flag required %v", got)
	}
}
