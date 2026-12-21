// adr: 20261216171000
package apidserver_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestHostedAgentInventory(t *testing.T) {
	t.Setenv("FAAS_AGENT_OBSERVABILITY", "1")
	t.Setenv("FAAS_AGENT_INFRASTRUCTURE", "1")
	t.Setenv("FAAS_AGENT_COSTS", "1")
	t.Setenv("FAAS_AGENT_APP_CHANGES", "0")
	e := apidserver.Setup(t, api.PlanPro)
	app, _, call := agentChangeFixture(t, &e, api.ScopeUsageRead)
	store, ctx := *e.Store(), t.Context()
	project, err := store.CreateProject(ctx, state.Project{AccountID: app.AccountID, OrgID: app.OrgID, Slug: "backend", RepoFullName: "private/source"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: app.AccountID, ProjectID: project.ID, Slug: "staging", Protected: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateApp(ctx, state.App{AccountID: app.AccountID, OrgID: app.OrgID, Slug: "always-warm", MinInstances: 1, RAMMB: 256, Status: state.AppActive, Type: state.AppTypeApp}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateCron(ctx, app.ID, "0 * * * *", "/private/path", true); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		args map[string]any
		want []string
	}{
		{"list_apps", map[string]any{}, []string{app.Slug, "always-warm", "floor_instances"}},
		{"list_projects", map[string]any{}, []string{project.ID, "backend"}},
		{"list_environments", map[string]any{"project": "backend"}, []string{"staging", `"protected":true`}},
		{"list_app_resources", map[string]any{"kind": "crons"}, []string{"0 * * * *", `"enabled":true`}},
		{"get_app_costs", map[string]any{"month": "2025-01"}, []string{app.Slug, "2025-01-01", `"bill_estimate_available":false`, "known_usage_millicents"}},
	} {
		got := call("inspect-"+tt.name, tt.name, tt.args)
		raw, _ := json.Marshal(got)
		for _, want := range tt.want {
			if !strings.Contains(string(raw), want) || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "account_id") {
				t.Fatalf("%s: %s", tt.name, raw)
			}
		}
	}
	ranked := call("rank", "list_capacity_costs", map[string]any{})
	rows := ranked["apps"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["app"] != "always-warm" || rows[0].(map[string]any)["monthly_millicents"] != float64(api.AgentStandingMillicents(1, 256)) {
		t.Fatal(ranked)
	}
	estimate := call("preview", "estimate_scaling_cost", map[string]any{"min_instances": 1, "max_instances": 3})
	if estimate["status"] != "estimated" || estimate["delta_millicents"] != rows[0].(map[string]any)["monthly_millicents"] {
		t.Fatal(estimate)
	}
}

func TestHostedAgentInventoryScope(t *testing.T) {
	t.Setenv("FAAS_AGENT_OBSERVABILITY", "1")
	t.Setenv("FAAS_AGENT_INFRASTRUCTURE", "0")
	t.Setenv("FAAS_AGENT_COSTS", "1")
	e := apidserver.Setup(t, api.PlanPro)
	_, _, call := agentToolTextFixture(t, &e)
	for _, op := range []string{"get_app_costs", "list_apps"} {
		if body := call("deny-"+op, op, map[string]any{}); !strings.Contains(body, "unavailable") {
			t.Fatal(op, body)
		}
	}
	if body := call("self", "get_agent_budget", map[string]any{}); !strings.Contains(body, "spent_cents") {
		t.Fatal(body)
	}
}

func TestHostedAgentScalingCost(t *testing.T) {
	t.Setenv("FAAS_AGENT_OBSERVABILITY", "1")
	t.Setenv("FAAS_AGENT_INFRASTRUCTURE", "0")
	t.Setenv("FAAS_AGENT_COSTS", "1")
	t.Setenv("FAAS_AGENT_APP_CHANGES", "1")
	e := apidserver.Setup(t, api.PlanPro)
	app, key, call := agentChangeFixture(t, &e)
	store, ctx := *e.Store(), t.Context()
	seedAgentRollbackPair(t, store, app)
	if err := store.SetAgentKeyBudget(ctx, key.ID, state.AgentKeyBudget{Set: true, MonthlyCents: 1}, app.AccountID); err != nil {
		t.Fatal(err)
	}
	bounds := map[string]any{"min_instances": 1, "max_instances": 3}
	estimate := call("estimate", "estimate_scaling_cost", bounds)
	want := float64(api.AgentStandingMillicents(1, app.RAMMB))
	if estimate["status"] != "estimated" || estimate["before_millicents"] != float64(0) || estimate["after_millicents"] != want || estimate["delta_millicents"] != want || estimate["exceeds_budget"] != true || estimate["traffic_included"] != false {
		t.Fatal(estimate)
	}
	plan := call("plan", "plan_scaling", bounds)
	cost, ok := plan["cost"].(map[string]any)
	if !ok || plan["status"] != "planned" || plan["requires_approval"] != true || cost["delta_millicents"] != want || cost["exceeds_budget"] != true {
		t.Fatal(plan)
	}
	budget := call("budget", "get_agent_budget", map[string]any{})
	if budget["spent_cents"] != float64(0) || budget["remaining_cents"] != float64(1) {
		t.Fatal(budget)
	}
	if rows, err := store.ListAgentApprovalsForKey(ctx, key.ID, 10); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if current, err := store.AppByID(ctx, app.ID); err != nil || current.ScalingPolicy != nil || current.MinInstances != 0 {
		t.Fatal("preview changed app", err)
	}
}
