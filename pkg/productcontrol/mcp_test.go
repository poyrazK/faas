package productcontrol

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func mcpView() api.ProductPortal {
	return api.ProductPortal{
		Catalog: api.ProductCatalog{Spec: api.ProductCatalogSpec{Currency: "EUR", MCP: &api.ProductMCPPolicy{},
			Features: map[string]api.ProductFeature{
				"export": {Label: "Export"},
				"rows":   {Label: "Row export", Usage: &api.ProductUsageMeter{Unit: "row", ResultField: "rows"}},
				"audit":  {Label: "Audit"},
			},
			Plans: map[string]api.ProductPlan{"starter": {Label: "Starter", Features: map[string]api.ProductFeatureGrant{
				"export": {MonthlyStarts: 10, UnitPriceMillicents: 25000, IncludedStarts: 1},
				"rows":   {MonthlyStarts: 10, UnitPriceMillicents: 1000, UsagePriceMillicents: 10, IncludedUnits: 100, MonthlyUnits: 500},
			}}}}},
		Customer:               api.ProductCustomer{Plan: "starter"},
		Allowances:             map[string]int64{"export": 9, "rows": 10},
		Bindings:               map[string]api.ProductResolvedBinding{"export": {Available: true, InputSchema: json.RawMessage(`{"type":"object","required":["count"]}`)}, "rows": {Available: false}},
		Usage:                  &api.ProductUsage{Period: "2026-12", Lines: []api.ProductUsageLine{{Feature: "export", Starts: 1}}},
		IncludedUnitsRemaining: map[string]int64{"rows": 30},
		RemainingUnits:         map[string]int64{"rows": 430},
	}
}

// adr: 20261223083954 — the path on the product app's domains ends in /mcp.
func TestValidateMCPPolicy(t *testing.T) {
	for path, valid := range map[string]bool{"": true, "/mcp": true, "/agents/mcp": true, "/a.b/c-d_e/mcp": true,
		"mcp": false, "/MCP": false, "/mcp/": false, "/agents": false, "//mcp": false, "/../mcp": false, "/a/../mcp": false, "/x?y/mcp": false,
		"/" + strings.Repeat("a", 64) + "/mcp": false} {
		if err := ValidateMCPPolicy(&api.ProductMCPPolicy{Path: path}); (err == nil) != valid {
			t.Errorf("mcp.path %q: %v; want valid %v", path, err, valid)
		}
	}
	// The server signs customers in with the catalog's Auth app.
	spec := mcpView().Catalog.Spec
	if _, err := Compile(spec); err == nil || !strings.Contains(err.Error(), "auth_app") {
		t.Errorf("mcp without auth_app compiled: %v", err)
	}
	spec.AuthApp = "product-auth"
	if _, err := Compile(spec); err != nil && strings.Contains(err.Error(), "auth_app") {
		t.Errorf("mcp with auth_app: %v", err)
	}
	if ValidateMCPPolicy(nil) != nil || MCPPath(nil) != "/mcp" || MCPPath(&api.ProductMCPPolicy{}) != "/mcp" || MCPPath(&api.ProductMCPPolicy{Path: "/agents/mcp"}) != "/agents/mcp" {
		t.Error("an unset path is /mcp")
	}
}

func TestMCPMoney(t *testing.T) {
	for millicents, want := range map[int64]string{0: "0.00", 25000: "0.25", 100000: "1.00", 123456: "1.23456", 10: "0.00010", -25000: "-0.25"} {
		if got := MCPMoney(millicents); got != want {
			t.Errorf("MCPMoney(%d) = %q; want %q", millicents, got, want)
		}
	}
}

// adr: 20261223083954 — the most a start can charge is its start price and
// every unit of max_units beyond the included units left.
func TestMCPMaxCharge(t *testing.T) {
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	view := mcpView()
	for _, tc := range []struct {
		feature  string
		maxUnits int64
		want     int64
		err      error
	}{
		{"export", 0, 25000, nil}, // the one included start is used
		{"export", 5, 0, ErrMCPMaxUnits},
		{"rows", 0, 0, ErrMCPMaxUnits},
		{"rows", 30, 1000, nil},
		{"rows", 80, 1000 + 10*50, nil},
		{"rows", api.ProductControlMaxUnitsPerStart + 1, 0, ErrMCPMaxUnits},
		{"audit", 0, 0, ErrMCPFeatureUnavailable}, // not in the plan
		{"missing", 0, 0, ErrMCPFeatureUnavailable},
	} {
		got, err := MCPMaxCharge(view, tc.feature, tc.maxUnits, now)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("MCPMaxCharge(%s, %d) = %d, %v; want %d, %v", tc.feature, tc.maxUnits, got, err, tc.want, tc.err)
		}
	}
	fresh := mcpView()
	fresh.IncludedRemaining = map[string]int64{"export": 1}
	if got, err := MCPMaxCharge(fresh, "export", 0, now); got != 0 || err != nil {
		t.Errorf("the included start = %d, %v; want free", got, err)
	}
	// A caller without billing:view gets no usage lines; a used included
	// start is still priced.
	noBilling := mcpView()
	noBilling.Usage = nil
	if got, err := MCPMaxCharge(noBilling, "export", 0, now); got != 25000 || err != nil {
		t.Errorf("a used included start without usage lines = %d, %v; want 25000", got, err)
	}
	start, end := now.Add(-time.Hour), now.Add(time.Hour)
	trial := mcpView()
	trial.Customer.TrialStartsAt, trial.Customer.TrialEndsAt = &start, &end
	if got, err := MCPMaxCharge(trial, "rows", 400, now); got != 0 || err != nil {
		t.Errorf("a trial start = %d, %v; want free", got, err)
	}
	suspended := mcpView()
	suspended.Customer.Suspended = true
	if _, err := MCPMaxCharge(suspended, "export", 0, now); !errors.Is(err, ErrMCPFeatureUnavailable) {
		t.Errorf("a suspended customer's start: %v", err)
	}
}

// adr: 20261223083954 — one start tool per feature of the plan the caller
// may start, with the feature's input schema and its price.
func TestMCPFeatureTools(t *testing.T) {
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	tools := MCPFeatureTools(mcpView(), nil, now)
	if len(tools) != 2 || tools[0].Name != "start_export" || tools[1].Name != "start_rows" {
		t.Fatalf("tools = %+v; want start_export and start_rows", tools)
	}
	export, rows := tools[0], tools[1]
	properties := export.InputSchema["properties"].(map[string]any)
	if input := properties["input"].(map[string]any); input["required"] == nil {
		t.Errorf("export input schema = %v; want the Operation's", input)
	}
	if _, ok := properties["max_units"]; ok || !strings.Contains(export.Description, "0.25 EUR") || !strings.Contains(export.Description, "9 starts are left") {
		t.Errorf("export tool = %q %v", export.Description, properties)
	}
	required := rows.InputSchema["required"].([]string)
	if len(required) != 3 || required[2] != "max_units" || !strings.Contains(rows.Description, "each row beyond the 30 included") || !strings.Contains(rows.Description, "cannot run this feature right now") {
		t.Errorf("rows tool = %q required %v", rows.Description, required)
	}
	if rows.InputSchema["properties"].(map[string]any)["input"].(map[string]any)["type"] != "object" {
		t.Errorf("a feature with no schema takes any object: %v", rows.InputSchema)
	}
	if keyed := MCPFeatureTools(mcpView(), []string{"rows"}, now); len(keyed) != 1 || keyed[0].Feature != "rows" {
		t.Errorf("a key that lists rows = %+v", keyed)
	}
	summary := MCPProductSummary(mcpView(), []string{"rows"}, now)
	features := summary["features"].([]map[string]any)
	if summary["plan"] != "starter" || summary["period"] != "2026-12" || len(features) != 2 || features[0]["feature"] != "export" || features[0]["allowed"] != false ||
		features[0]["next_start_price_millicents"] != int64(25000) || features[1]["included_units_remaining"] != int64(30) {
		t.Errorf("summary = %+v", summary)
	}
	if !UsesCustomerMCP(mcpView().Catalog.Spec) || UsesCustomerMCP(api.ProductCatalogSpec{}) {
		t.Error("UsesCustomerMCP follows the catalog's mcp block")
	}
}
