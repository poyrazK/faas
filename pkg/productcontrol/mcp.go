package productcontrol

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// UsesCustomerMCP reports whether a catalog turns on the customer MCP
// server (ADR-20261223083954).
func UsesCustomerMCP(spec api.ProductCatalogSpec) bool { return spec.MCP != nil }

var mcpPath = regexp.MustCompile(`^(/[a-z0-9][a-z0-9._-]*)*/mcp$`)

// ValidateMCPPolicy checks a catalog's mcp block: its path, when set, is a
// lower-case path that ends in /mcp.
func ValidateMCPPolicy(policy *api.ProductMCPPolicy) error {
	if policy == nil || policy.Path == "" {
		return nil
	}
	if len(policy.Path) > api.ProductControlMCPPathMaxBytes || !mcpPath.MatchString(policy.Path) || strings.Contains(policy.Path, "..") {
		return fmt.Errorf("mcp.path must be a lower-case path of at most %d bytes that ends in %s, such as /agents/mcp", api.ProductControlMCPPathMaxBytes, api.ProductMCPPathSuffix)
	}
	return nil
}

// MCPPath is the path a catalog's MCP server takes on the product app's
// domains.
func MCPPath(policy *api.ProductMCPPolicy) string {
	if policy == nil || policy.Path == "" {
		return api.ProductMCPDefaultPath
	}
	return policy.Path
}

// ErrMCPFeatureUnavailable is a feature the customer's plan does not offer,
// or one a suspended customer cannot start.
var ErrMCPFeatureUnavailable = errors.New("this feature is not available in the workspace's plan")

// ErrMCPMaxUnits is a missing or misplaced max_units.
var ErrMCPMaxUnits = errors.New("max_units is required, at least 1, for a usage-priced feature and refused for any other")

// MCPFeatureTool is one feature's start tool.
type MCPFeatureTool struct {
	Name        string
	Feature     string
	Description string
	InputSchema map[string]any
}

// MCPMoney prints millicents as a decimal amount: 25000 is "0.25".
func MCPMoney(millicents int64) string {
	sign := ""
	if millicents < 0 {
		sign, millicents = "-", -millicents
	}
	whole, rest := millicents/100000, millicents%100000
	if rest%1000 == 0 {
		return fmt.Sprintf("%s%d.%02d", sign, whole, rest/1000)
	}
	return fmt.Sprintf("%s%d.%05d", sign, whole, rest)
}

// MCPStartPrice is what the customer's next start of a feature costs, as
// the quote prices it: 0 in the trial or within the included starts.
func MCPStartPrice(view api.ProductPortal, feature string, now time.Time) (int64, api.ProductFeatureGrant, error) {
	grant, ok := view.Catalog.Spec.Plans[view.Customer.Plan].Features[feature]
	if _, known := view.Catalog.Spec.Features[feature]; !ok || !known || view.Customer.Suspended {
		return 0, grant, ErrMCPFeatureUnavailable
	}
	// The view counts the included starts left for every caller that may
	// start work; its usage lines are for billing:view only. A view without
	// the count prices the start in full, never as free.
	price, _, _ := StartPrice(grant, view.Customer, grant.IncludedStarts-view.IncludedRemaining[feature], now)
	return price, grant, nil
}

// MCPMaxCharge is the most one start of a feature can charge: its start
// price and, for a usage-priced feature, every unit of maxUnits beyond the
// included units left this month. The run bills the units it reports, so
// the real charge can be lower and never higher.
func MCPMaxCharge(view api.ProductPortal, feature string, maxUnits int64, now time.Time) (int64, error) {
	price, grant, err := MCPStartPrice(view, feature, now)
	if err != nil {
		return 0, err
	}
	usage := view.Catalog.Spec.Features[feature].Usage != nil
	if usage != (maxUnits != 0) || maxUnits < 0 || maxUnits > api.ProductControlMaxUnitsPerStart {
		return 0, ErrMCPMaxUnits
	}
	if !usage || view.Customer.InTrial(now) {
		return price, nil
	}
	return price + grant.UsagePriceMillicents*max(0, maxUnits-view.IncludedUnitsRemaining[feature]), nil
}

// MCPFeatureTools lists a start tool for each feature of the customer's
// plan that the caller may start, by name. keyFeatures is a customer key's
// feature list; a session, or a key that lists none, may start every one.
func MCPFeatureTools(view api.ProductPortal, keyFeatures []string, now time.Time) []MCPFeatureTool {
	currency := view.Catalog.Spec.Currency
	var out []MCPFeatureTool
	for name, feature := range view.Catalog.Spec.Features {
		price, grant, err := MCPStartPrice(view, name, now)
		if err != nil || !KeyAllowsFeature(keyFeatures, name) {
			continue
		}
		input := map[string]any{"type": "object"}
		if schema := view.Bindings[name].InputSchema; len(schema) > 0 {
			var decoded map[string]any
			if json.Unmarshal(schema, &decoded) == nil && decoded != nil {
				input = decoded
			}
		}
		properties := map[string]any{
			"input": input,
			"max_price_millicents": map[string]any{"type": "integer", "minimum": 0,
				"description": "The most this run may charge, in millicents of " + currency + " (100000 = 1.00 " + currency + "). The run starts only if its highest possible charge is at or below this; otherwise nothing starts and the answer names the charge."},
			"idempotency_key": map[string]any{"type": "string", "minLength": 1, "maxLength": api.ProductControlMCPIdempotencyKeyMaxBytes,
				"description": "Optional. Repeat the same key to retry a start safely: the same run comes back and nothing is charged twice."},
		}
		required := []string{"input", "max_price_millicents"}
		description := fmt.Sprintf("Start %q for this workspace. This is a paid action: the next run costs %s %s", feature.Label, MCPMoney(price), currency)
		if feature.Usage != nil {
			properties["max_units"] = map[string]any{"type": "integer", "minimum": 1, "maximum": api.ProductControlMaxUnitsPerStart,
				"description": "The most " + feature.Usage.Unit + " units this run may bill. The run bills what it reports, at most this."}
			required = append(required, "max_units")
			description += fmt.Sprintf(", plus %s %s for each %s beyond the %d included ones left this month", MCPMoney(grant.UsagePriceMillicents), currency, feature.Usage.Unit, view.IncludedUnitsRemaining[name])
		}
		description += fmt.Sprintf(". %d starts are left this month. It returns a run id at once; call get_run with it until the run has finished.", max(0, view.Allowances[name]))
		if !view.Bindings[name].Available {
			description += " The product cannot run this feature right now; a start is refused until it can."
		}
		out = append(out, MCPFeatureTool{Name: api.ProductMCPStartToolPrefix + name, Feature: name, Description: description,
			InputSchema: map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// MCPProductSummary is what get_product answers: the workspace's plan and,
// for each feature of it, the price of the next start and what is left of
// the month.
func MCPProductSummary(view api.ProductPortal, keyFeatures []string, now time.Time) map[string]any {
	features := []map[string]any{}
	for name, feature := range view.Catalog.Spec.Features {
		price, grant, err := MCPStartPrice(view, name, now)
		if err != nil {
			continue
		}
		f := map[string]any{"feature": name, "label": feature.Label, "tool": api.ProductMCPStartToolPrefix + name,
			"next_start_price_millicents": price, "remaining_starts": max(0, view.Allowances[name]),
			"available": view.Bindings[name].Available, "allowed": KeyAllowsFeature(keyFeatures, name)}
		if feature.Usage != nil {
			f["unit"], f["usage_price_millicents"] = feature.Usage.Unit, grant.UsagePriceMillicents
			f["remaining_units"], f["included_units_remaining"] = view.RemainingUnits[name], view.IncludedUnitsRemaining[name]
		}
		features = append(features, f)
	}
	sort.Slice(features, func(i, j int) bool { return features[i]["feature"].(string) < features[j]["feature"].(string) })
	out := map[string]any{"plan": view.Customer.Plan, "currency": view.Catalog.Spec.Currency, "features": features,
		"suspended": view.Customer.Suspended, "money_unit": "millicents: 100000 = 1.00 " + view.Catalog.Spec.Currency}
	if view.Usage != nil {
		out["period"] = view.Usage.Period
	}
	if view.Customer.TrialEndsAt != nil {
		out["trial_ends_at"] = view.Customer.TrialEndsAt
	}
	return out
}
