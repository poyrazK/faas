// adr: 20261223120000
package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

func pullFixture(t *testing.T, change func(*api.Agent)) (*Client, string) {
	t.Helper()
	agent := api.Agent{Name: "triage", Description: "PR triage", LatestVersion: 3, Version: &api.AgentVersion{Version: 3, AgentVersionSpec: api.AgentVersionSpec{
		Harness: api.AgentHarness{Preset: "codex"}, PromptTemplate: "Triage {{ .inputs }}\n", RAMMB: 2048, TimeoutSec: 1200, AIBudgetMillicents: 50_000,
		Integrations: map[string]string{"openai": "int-1"}, Deliveries: []api.AgentDelivery{{Type: api.AgentDeliveryBucket, Bucket: "b-1", Prefix: "runs/"}},
		CapabilityPolicy: &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilityBrowse, Mode: "allow"}}}}}}
	if change != nil {
		change(&agent)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/agents":
			_ = json.NewEncoder(w).Encode(api.AgentList{Items: []api.Agent{{Name: api.IssueExplainerAgentPrefix + "x"}, {Name: api.FailureExplainerAgentPrefix + "x"}, {Name: "managed", AppID: "app-1"}, {Name: "triage"}}})
		case "/v1/agents/triage":
			_ = json.NewEncoder(w).Encode(agent)
		case "/v1/outbound/integrations":
			_ = json.NewEncoder(w).Encode(api.OutboundIntegrationOfferList{Items: []api.OutboundIntegrationOffer{{ID: "int-1", Name: "main-openai"}, {ID: "11111111-1111-4111-8111-111111111111", Name: "search-key"}}})
		case "/v1/apps/shop/buckets":
			_ = json.NewEncoder(w).Encode(api.ObjectBucketList{DefaultScope: "production", Items: []api.ObjectBucket{{ID: "b-1", Name: "reports", Scope: "production"}}})
		default:
			http.Error(w, "unexpected "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return api.NewClient(server.URL, "token"), t.TempDir()
}

func TestPullAgents(t *testing.T) {
	rows := 1
	checks := []api.AgentOutcomeCheck{{Name: "written", Advisory: true, WithinSec: 90, SQL: &api.AgentOutcomeSQLCheck{Database: "main",
		Query: "SELECT 1 FROM invoices WHERE run_id = $1", Params: []string{"{{run.id}}"}, Expect: api.AgentOutcomeSQLExpect{Rows: &rows}}},
		{Name: "uploaded", WithinSec: 60, Object: &api.AgentOutcomeObjectCheck{Bucket: "exports", Key: "daily/{{inputs.day}}.csv", MinBytes: 1, AnyAge: true}},
		{Name: "published", WithinSec: 60, HTTP: &api.AgentOutcomeHTTPCheck{Method: "GET", Path: "/reports/{{run.id}}?full=1", Expect: api.AgentOutcomeHTTPExpect{
			Status: []int{200}, Headers: map[string]string{"Content-Type": "json"}, BodyContains: []string{"total"},
			JSON: map[string]json.RawMessage{"/state": json.RawMessage(`"published"`), "/error": json.RawMessage(`null`), "/n": json.RawMessage(`[1,2.5]`)}}}}}
	client, dir := pullFixture(t, func(a *api.Agent) {
		a.Version.KeepWorkspace, a.Version.Checkpoints, a.Version.OutcomeChecks = true, true, checks
	})
	manifest := filepath.Join(dir, "gregale.yaml")
	if err := os.WriteFile(manifest, []byte("# our app\nhosting:\n  health: /up\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := pullAgents(t.Context(), client, dir, "", "", false); err == nil || !strings.Contains(err.Error(), "--app") {
		t.Fatalf("a bucket without its app: %v", err)
	}
	result, err := pullAgents(t.Context(), client, dir, "", "shop", false)
	if err != nil || len(result.Agents) != 1 || result.Agents[0] != "triage" {
		t.Fatalf("result = %+v, %v", result, err)
	}
	body, _ := os.ReadFile(manifest)
	if !strings.Contains(string(body), "# our app") || !strings.Contains(string(body), "health: /up") {
		t.Fatalf("the rest of the manifest changed:\n%s", body)
	}
	m, err := gregalemanifest.ParseBytes(body)
	if err != nil || len(m.Agents) != 1 {
		t.Fatalf("manifest: %v\n%s", err, body)
	}
	a := m.Agents[0]
	if a.Models["openai"] != "main-openai" || a.Deliver[0].Bucket != "reports" || a.BudgetUSD != "0.50" || a.Timeout != "20m" || !a.KeepWorkspace || !a.Checkpoints || a.Tools[api.AgentCapabilityBrowse] != "allow" {
		t.Fatalf("agent = %+v", a)
	}
	if got, err := a.AgentOutcomeChecks(); err != nil || !reflect.DeepEqual(got, checks) {
		t.Fatalf("outcome checks = %+v, %v", got, err)
	}
	if err := resolveLocalAgents(dir, m); err != nil || m.Agents[0].PromptText != "Triage {{ .inputs }}\n" {
		t.Fatalf("prompt = %q, %v", m.Agents[0].PromptText, err)
	}

	prompt := filepath.Join(dir, "agents", "triage.md")
	if err := os.WriteFile(prompt, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := pullAgents(t.Context(), client, dir, "triage", "shop", false); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("a declared agent was replaced: %v", err)
	}
	if kept, _ := os.ReadFile(prompt); string(kept) != "mine" {
		t.Fatalf("the prompt changed to %q", kept)
	}
	if _, err := pullAgents(t.Context(), client, dir, "triage", "shop", true); err != nil {
		t.Fatal(err)
	}
	if replaced, _ := os.ReadFile(prompt); string(replaced) != "Triage {{ .inputs }}\n" {
		t.Fatalf("--force left %q", replaced)
	}
}

// What an agent may reach survives the way into the file, with names for IDs.
func TestPullKeepsAccessSettings(t *testing.T) {
	const search = "11111111-1111-4111-8111-111111111111"
	client, dir := pullFixture(t, func(a *api.Agent) {
		v := a.Version
		v.RecordContent, v.KeepWorkspace, v.LoopLimit, v.Deliveries = true, true, 20, nil
		v.CapabilityPolicy = &api.AgentCapabilityPolicy{TaintMode: api.AgentCapabilityDeny,
			Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilityWebSearch, Mode: "allow"}},
			Web:   json.RawMessage(`{"search":{"provider":"tavily","integration_id":"` + search + `","max_results":4,"deny_domains":["example.com"]}}`),
			Data: &api.AgentCapabilityData{Connections: []api.AgentConnection{
				{Name: "billing", Integration: "int-1", Path: "/mcp", Trusted: true, Tools: []api.AgentConnectionTool{{Name: "lookup", ReadOnly: true}}},
				{Name: "tasks", Provider: "linear", Tools: []api.AgentConnectionTool{{Name: "save_issue", Mode: "approve"}}}}},
			CallerTools: []api.AgentCallerTool{{Name: "find_order", Description: "Finds an order", ReadOnly: true, Trusted: true, Mode: "approve", TimeoutSec: 90,
				InputSchema: json.RawMessage(`{"type":"object","required":["id"]}`)}},
			Private: &api.AgentPrivateAccess{Apps: []api.AgentPrivateApp{{App: "orders", Environment: "staging", ReadOnly: true}},
				Connectors: []api.AgentPrivateConnector{{Connector: "office", Services: []string{"db"}, ReadOnly: true, Trusted: true}}},
			Rules: []api.AgentToolRule{{Tool: "find_order", Mode: "deny", Reason: "test orders", When: []api.AgentToolCondition{
				{Argument: "id", Op: "in", Value: json.RawMessage(`["a","b"]`)}}}},
			Limits: []api.AgentToolLimit{{Tool: "find_order", Calls: 3, Sum: &api.AgentToolSum{Argument: "n", Max: "10.50"}, Over: "approve"}}}
		a.Version.Memory = &api.AgentMemory{Provider: "openai", Model: "gpt-5-mini"}
		a.Version.Scoring = &api.AgentScoring{Provider: "openai", Model: "gpt-5-mini", Sample: 25, MonthlyBudgetMillicents: 550_000,
			Criteria: []api.AgentScoringCriterion{{Name: "accuracy", Rubric: "Is it right?"}}}
	})
	if _, err := pullAgents(t.Context(), client, dir, "triage", "", false); err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(filepath.Join(dir, "gregale.yaml"))
	m, err := gregalemanifest.ParseBytes(body)
	if err != nil {
		t.Fatalf("%v\n%s", err, body)
	}
	a := m.Agents[0]
	if !a.RecordContent || !a.KeepWorkspace || a.LoopLimit != 20 || a.TaintMode != "deny" {
		t.Errorf("settings are lost:\n%s", body)
	}
	if w := a.WebSearch; w == nil || w.Provider != "tavily" || w.Integration != "search-key" || w.MaxResults != 4 || len(w.DenyDomains) != 1 || w.Fallback != nil {
		t.Errorf("web search is lost:\n%s", body)
	}
	if len(a.Connections) != 2 || a.Connections[0].Integration != "main-openai" || !a.Connections[0].Trusted || !a.Connections[0].Tools[0].ReadOnly ||
		a.Connections[1].Provider != "linear" || a.Connections[1].Tools[0].Mode != "approve" {
		t.Errorf("connections are lost:\n%s", body)
	}
	if s := a.Scoring; s == nil || s.Model != "gpt-5-mini" || s.Sample != 25 || s.MonthlyBudgetUSD != "5.50" || len(s.Criteria) != 1 || s.Criteria[0].Rubric != "Is it right?" {
		t.Errorf("scoring is lost:\n%s", body)
	}
	if a.Memory == nil || a.Memory.Provider != "openai" || a.Memory.Model != "gpt-5-mini" {
		t.Errorf("memory is lost:\n%s", body)
	}
	if rules, limits, err := a.AgentToolRules(); err != nil || len(rules) != 1 || string(rules[0].When[0].Value) != `["a","b"]` || rules[0].Reason != "test orders" ||
		len(limits) != 1 || limits[0].Calls != 3 || limits[0].Sum.Max != "10.50" || limits[0].Over != "approve" {
		t.Errorf("tool rules are lost: %+v %+v %v\n%s", rules, limits, err, body)
	}
	if p := a.Private.Access(); p == nil || len(p.Apps) != 1 || p.Apps[0] != (api.AgentPrivateApp{App: "orders", Environment: "staging", ReadOnly: true}) ||
		len(p.Connectors) != 1 || p.Connectors[0].Hosts()[0] != "db.office.connector.internal" || !p.Connectors[0].ReadOnly || !p.Connectors[0].Trusted {
		t.Errorf("private access is lost: %+v\n%s", p, body)
	}
	if tools, err := a.AgentCallerTools(); err != nil || len(tools) != 1 || !tools[0].ReadOnly || !tools[0].Trusted || tools[0].Mode != "approve" ||
		tools[0].TimeoutSec != 90 || string(tools[0].InputSchema) != `{"required":["id"],"type":"object"}` {
		t.Errorf("caller tools are lost: %+v %v\n%s", tools, err, body)
	}
}

// A setting the file cannot express is refused by name and nothing is written.
func TestPullRefusesWhatTheFileCannotSay(t *testing.T) {
	for want, change := range map[string]func(*api.Agent){
		"harness.build": func(a *api.Agent) { a.Version.Harness = api.AgentHarness{Image: "x@sha256:1"} },
		"int-8": func(a *api.Agent) {
			a.Version.CapabilityPolicy.Data = &api.AgentCapabilityData{Connections: []api.AgentConnection{{Name: "billing", Integration: "int-8", Path: "/mcp", Tools: []api.AgentConnectionTool{{Name: "lookup"}}}}}
		},
		"customer may approve": func(a *api.Agent) {
			a.Version.CapabilityPolicy.Tools = []api.AgentCapabilityTool{{Name: api.AgentCapabilitySandbox, Mode: api.AgentCapabilityApprove, Approver: api.AgentApproverCustomer}}
		},
		"int-9":   func(a *api.Agent) { a.Version.Integrations["openai"] = "int-9" },
		"managed": func(a *api.Agent) { a.AppID = "app-1" },
	} {
		t.Run(want, func(t *testing.T) {
			client, dir := pullFixture(t, change)
			if _, err := pullAgents(t.Context(), client, dir, "triage", "shop", false); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v, want %q", err, want)
			}
			if files, _ := os.ReadDir(dir); len(files) != 0 {
				t.Fatalf("wrote %v", files)
			}
		})
	}
}

func TestManifestUSD(t *testing.T) {
	for millicents, want := range map[int64]string{0: "", 1: "0.00001", 50_000: "0.50", 100_000: "1.00", 1_234_500: "12.345"} {
		if got := manifestUSD(millicents); got != want {
			t.Errorf("%d = %q, want %q", millicents, got, want)
		}
	}
}

// adr: 20261224162000 — a pulled fan-out deploys as the same fan-out.
func TestPulledFanoutRoundTrips(t *testing.T) {
	yes := true
	in := api.AgentFanout{Count: 3, Variants: []string{"codex", "claude-code"}, Test: "npm test", Pick: "judge", AIBudgetMillicents: 250_000,
		Checks: []api.AgentTestExpect{{Pointer: "/ok", Equals: json.RawMessage(`true`)}, {Pointer: "/n", Exists: &yes}},
		Judge:  &api.AgentFanoutJudge{Preset: "codex", Instructions: "small"}}
	section, err := pulledFanout(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := (&gregalemanifest.AgentConfig{Fanout: section}).AgentFanout()
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(in)
	if got, _ := json.Marshal(out); string(got) != string(want) {
		t.Errorf("got %s, want %s", got, want)
	}
}
