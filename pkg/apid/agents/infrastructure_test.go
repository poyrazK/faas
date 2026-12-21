// adr: 20261216171000
package agents_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
)

type inventoryCall func(string, map[string]any) string

// Keep the callback fixture and its approval store pointed at the same endpoint.
func registerEvidenceEndpoint(t *testing.T, f *callbackFixture, store *evidenceStore, ep state.ManagedRealtimeEndpoint) state.ManagedRealtimeEndpoint {
	t.Helper()
	ctx := t.Context()
	if _, err := store.MemStore.CreateApp(ctx, store.app); err != nil {
		t.Fatal(err)
	}
	ep.ID, ep.Enabled = uuid.NewString(), true
	ep, err := store.MemStore.CreateManagedRealtimeEndpointIfUnderQuota(ctx, ep, 10, 10)
	if err != nil {
		t.Fatal(err)
	}
	f.inbox.endpoints[ep.ID] = ep
	return ep
}

func newInventoryCall(t *testing.T) (*agents.CallbackCaller, *agents.Observations, inventoryCall) {
	t.Helper()
	f, _ := newToolFixture(t)
	f.now = time.Now().UTC()
	ep := f.inbox.endpoints["ep-1"]
	ep.AppID = uuid.NewString()
	app := state.App{ID: ep.AppID, AccountID: callbackAccount, OrgID: "org", Slug: "demo", Status: state.AppActive}
	store := &evidenceStore{MemStore: state.NewMemStore(), app: app}
	ep = registerEvidenceEndpoint(t, f, store, ep)
	f.h.Observations = &agents.Observations{Store: store, InfrastructureEnabled: true, CostsEnabled: true}
	caller := keyCaller(callbackAccount)
	caller.Observe = func(context.Context, state.App, string) bool { return true }
	caller.Inventory = &agents.InventoryAccess{Allowed: func(string) bool { return true }}
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: ep.ID, ThreadID: "inspect"})
	return &caller, f.h.Observations, func(op string, args map[string]any) string {
		t.Helper()
		inv := invocation(token, "inspect", uuid.NewString(), args)
		inv["operation"] = "gregale_" + op
		n := len(f.inbox.messages)
		if code := f.invokeAs(t, inv, &caller); code != 200 || len(f.inbox.messages) != n+1 {
			t.Fatal(op, code)
		}
		body := resultText(t, f.inbox.messages[n])
		if strings.Contains(body, "private-") {
			t.Fatal(op, "disclosed hidden data", body)
		}
		return body
	}
}

func TestAgentInventoryBoundaries(t *testing.T) {
	caller, o, call := newInventoryCall(t)
	reject := func(name string, args map[string]any) {
		t.Helper()
		if body := call(name, args); !strings.Contains(body, "unavailable") {
			t.Fatal(name, body)
		}
	}
	empty := map[string]any{}
	reject("get_app_costs", empty) // no usage access
	reject("list_apps", map[string]any{"offset": -1})
	reject("list_apps", map[string]any{"offset": api.AppResourceInventoryMaxOffset + 1})
	reject("list_projects", map[string]any{"account": "other"})
	reject("list_environments", empty)
	reject("list_environments", map[string]any{"project": "../other"})
	reject("list_app_resources", map[string]any{"kind": "secrets"})
	reject("list_app_resources", map[string]any{"kind": "crons", "environment": "dev"})
	reject("get_app_costs", map[string]any{"month": "2001-13"})
	reject("get_app_costs", map[string]any{"month": "9999-12"})
	reject("get_agent_budget", map[string]any{"key_id": "other"})
	reject("estimate_scaling_cost", map[string]any{"min_instances": 4, "max_instances": 2})
	reject("estimate_scaling_cost", map[string]any{"min_instances": nil, "max_instances": 2})
	o.InfrastructureEnabled = false
	reject("list_apps", empty)
	o.CostsEnabled = false
	reject("get_agent_budget", empty)
	o.InfrastructureEnabled, o.CostsEnabled = true, true
	caller.Inventory.Allowed = func(string) bool { return false }
	reject("list_projects", empty)
	reject("get_agent_budget", empty)
	caller.Inventory.Allowed = func(string) bool { return true }
	// A workload may own this exact inbox, but cannot list the account.
	caller.AppID = o.Store.(*evidenceStore).app.ID
	reject("list_apps", empty)
	caller.AppID = ""
	caller.Observe = func(context.Context, state.App, string) bool { return false }
	reject("list_apps", empty)
}

func TestAgentInventoryPages(t *testing.T) {
	caller, _, call := newInventoryCall(t)
	a := caller.Inventory
	a.Capacity = func(app state.App) (int, int) { return app.MinInstances, 256 }
	a.Apps = func(context.Context) ([]state.App, error) {
		var apps []state.App
		for i := 0; i < 9; i++ {
			apps = append(apps, state.App{AccountID: callbackAccount, OrgID: "org", Status: state.AppActive, Slug: fmt.Sprintf("app-%d", i), MinInstances: i + 1})
		}
		return append(apps,
			state.App{Slug: "private-company", AccountID: callbackAccount, OrgID: "other", Status: state.AppActive},
			state.App{Slug: "private-owner", AccountID: "other", OrgID: "org", Status: state.AppActive},
			state.App{Slug: "private-preview", AccountID: callbackAccount, OrgID: "org", PreviewOfSlug: "demo", Status: state.AppActive},
			state.App{Slug: "private-deleted", AccountID: callbackAccount, OrgID: "org", Status: state.AppDeleted}), nil
	}
	first := call("list_apps", map[string]any{})
	if !strings.Contains(first, `"next_offset":8`) || strings.Contains(first, "app-8") || strings.Count(first, `"app":`) != 8 {
		t.Fatal(first)
	}
	last := call("list_apps", map[string]any{"offset": 8})
	if !strings.Contains(last, "app-8") || strings.Contains(last, "next_offset") {
		t.Fatal(last)
	}
	rank := call("list_capacity_costs", map[string]any{"offset": 8})
	if !strings.Contains(rank, "app-0") || strings.Contains(rank, "app-8") {
		t.Fatal(rank)
	}
	a.Projects = func(context.Context) ([]state.Project, error) {
		return []state.Project{{ID: "p", AccountID: callbackAccount, OrgID: "other", Slug: "private-project"}}, nil
	}
	if body := call("list_projects", map[string]any{}); body != `{"projects":[]}` {
		t.Fatal(body)
	}
}

func TestAgentInventoryProjections(t *testing.T) {
	caller, _, call := newInventoryCall(t)
	a := caller.Inventory
	wrong := false
	a.Resources = func(_ context.Context, app state.App, kind, env string, limit, offset int) (api.AppResourceInventoryResponse, error) {
		id := app.ID
		if wrong {
			id = "other"
		}
		return api.AppResourceInventoryResponse{AppID: app.ID, Kind: kind, Scope: api.DefaultEnvScope, Total: 1,
			Items: []api.AppResourceInventoryItem{{ID: "binding", AppID: id, Scope: api.DefaultEnvScope, Bucket: "assets", Prefix: "private-prefix", Path: "private-path"}}}, nil
	}
	a.Costs = func(_ context.Context, app state.App, _ string) (api.AppCostsResponse, error) {
		id := app.ID
		if wrong {
			id = "other"
		}
		return api.AppCostsResponse{AppID: id, AppSlug: app.Slug, KnownUsageMillicents: 55, ScopeDescription: "private-quantity",
			Meters: []api.AppCostMeter{{Meter: "compute", NetMillicents: 55}}}, nil
	}
	resources := map[string]any{"kind": "storage_bindings"}
	if body := call("list_app_resources", resources); !strings.Contains(body, "assets") {
		t.Fatal(body)
	}
	if body := call("get_app_costs", map[string]any{}); !strings.Contains(body, `"known_usage_millicents":55`) || !strings.Contains(body, "compute") {
		t.Fatal(body)
	}
	wrong = true
	for _, body := range []string{call("list_app_resources", resources), call("get_app_costs", map[string]any{})} {
		if !strings.Contains(body, "unavailable") {
			t.Fatal(body)
		}
	}
}

func TestAgentInventoryBudgetPrecision(t *testing.T) {
	caller, _, call := newInventoryCall(t)
	limit := int64(1)
	budget := agents.AgentBudget{LimitCents: &limit, SpentMillicents: 999}
	caller.Inventory.Budget = func(context.Context, state.App) (agents.AgentBudget, error) { return budget, nil }
	var delta int64
	caller.Inventory.Estimate = func(state.App, int, int) (int64, int64, *api.Problem) { return 10, 10 + delta, nil }
	check := func(want bool) {
		t.Helper()
		body := call("estimate_scaling_cost", map[string]any{"min_instances": 0, "max_instances": 2})
		var result map[string]any
		if json.Unmarshal([]byte(body), &result) != nil || result["exceeds_budget"] != want || result["delta_millicents"] != float64(delta) {
			t.Fatal(body)
		}
	}
	delta = 1
	check(false)
	delta = 2
	check(true)
	budget.SpentMillicents = 1001
	delta = -1
	check(false)
	delta = 2
	budget.LimitCents = nil
	check(false)
}
