// adr: 20261216171000
package agents

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// AgentBudget retains exact millicents for comparisons. Round only amounts
// presented as cents, just like the native budget preview.
type AgentBudget struct {
	Month, Source   string
	SpentMillicents int64
	LimitCents      *int64
}

func (b AgentBudget) report() map[string]any {
	spent := api.CentsCeil(b.SpentMillicents)
	out := map[string]any{"month": b.Month, "currency": "USD", "source": b.Source, "spent_cents": spent,
		"limited": b.LimitCents != nil, "includes_standing_capacity_and_sandbox_usage": true}
	if b.LimitCents != nil {
		out["monthly_cents"] = *b.LimitCents
		out["remaining_cents"] = max(*b.LimitCents-spent, 0)
	}
	return out
}

func (a *InventoryAccess) scalingEstimate(ctx context.Context, c *CallbackCaller, app state.App, minInstances, maxInstances int) (any, error) {
	if !a.Allowed(budgetRoute) || !c.Observe(ctx, app, scaleRoute) || app.Status != state.AppActive ||
		app.ProjectID != "" || app.PreviewOfSlug != "" || state.IsAPISandbox(app) ||
		(app.Manifest.ExecutionMode != "" && app.Manifest.ExecutionMode != api.ExecutionModeRequest) {
		return nil, state.ErrNotFound
	}
	before, after, p := a.Estimate(app, minInstances, maxInstances)
	if p != nil {
		return changeBlocked(p), nil
	}
	b, err := a.Budget(ctx, app)
	if err != nil {
		return nil, err
	}
	delta := after - before
	exceeds := b.LimitCents != nil && delta > 0 && delta > *b.LimitCents*api.MillicentsPerCent-b.SpentMillicents
	return map[string]any{"status": "estimated", "app": app.Slug, "currency": "USD", "basis": "monthly_standing_capacity",
		"min_instances": minInstances, "max_instances": maxInstances, "before_millicents": before, "after_millicents": after,
		"delta_millicents": delta, "added_cents": api.CentsCeil(max(delta, 0)), "exceeds_budget": exceeds, "budget": b.report(),
		"traffic_included": false, "requires_owner_approval_to_apply": true}, nil
}

func (a *InventoryAccess) appPage(source state.App, apps []state.App, op string, offset int) map[string]any {
	type row struct {
		slug string
		cost int64
		data map[string]any
	}
	rows := make([]row, 0, len(apps))
	for _, app := range apps {
		if app.AccountID != source.AccountID || app.OrgID != source.OrgID || app.Status == state.AppDeleted ||
			state.IsAPISandbox(app) || app.PreviewOfSlug != "" || op == listCapacityCosts && app.Status != state.AppActive {
			continue
		}
		floor, ram := a.Capacity(app)
		mode := app.Manifest.ExecutionMode
		if mode == "" {
			mode = api.ExecutionModeRequest
		}
		data := map[string]any{"app": app.Slug, "status": app.Status, "mode": mode, "ram_mb": ram, "floor_instances": floor, "max_concurrency": app.MaxConcurrency}
		if app.ProjectID != "" {
			data["project_id"] = app.ProjectID
		}
		var cost int64
		if op == listCapacityCosts {
			cost = api.AgentStandingMillicents(floor, ram)
			if cost == 0 {
				continue
			}
			data["monthly_millicents"] = cost
		}
		rows = append(rows, row{app.Slug, cost, data})
	}
	slices.SortFunc(rows, func(x, y row) int {
		if n := cmp.Compare(y.cost, x.cost); n != 0 {
			return n
		}
		return strings.Compare(x.slug, y.slug)
	})
	items := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		items = append(items, r.data)
	}
	out := inventoryResult("apps", items, offset)
	if op == listCapacityCosts {
		out["currency"], out["basis"], out["traffic_included"] = "USD", "monthly_standing_capacity", false
	}
	return out
}

func appCostReport(app state.App, r api.AppCostsResponse) (any, error) {
	if r.AppID != app.ID || r.AppSlug != app.Slug {
		return nil, state.ErrNotFound
	}
	slices.SortFunc(r.Meters, func(x, y api.AppCostMeter) int {
		if n := cmp.Compare(y.NetMillicents, x.NetMillicents); n != 0 {
			return n
		}
		return strings.Compare(x.Meter, y.Meter)
	})
	meters := []map[string]any{}
	for _, m := range r.Meters[:min(len(r.Meters), 6)] {
		meters = append(meters, map[string]any{"meter": m.Meter, "net_millicents": m.NetMillicents, "fresh": m.Coverage.Fresh, "complete": m.Coverage.Complete})
	}
	return map[string]any{"app": app.Slug, "currency": r.Currency, "period_start": r.PeriodStart, "period_end": r.PeriodEnd,
		"as_of": r.AsOf, "known_usage_millicents": r.KnownUsageMillicents, "bill_estimate_available": false,
		"quantity_coverage_known": false, "meters": meters, "more_meters": len(r.Meters) > len(meters)}, nil
}
