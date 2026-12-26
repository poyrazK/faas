// adr: 20261223120000
package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
			_ = json.NewEncoder(w).Encode(api.AgentList{Items: []api.Agent{{Name: api.IssueExplainerAgentPrefix + "x"}, {Name: "managed", AppID: "app-1"}, {Name: "triage"}}})
		case "/v1/agents/triage":
			_ = json.NewEncoder(w).Encode(agent)
		case "/v1/outbound/integrations":
			_ = json.NewEncoder(w).Encode(api.OutboundIntegrationOfferList{Items: []api.OutboundIntegrationOffer{{ID: "int-1", Name: "main-openai"}}})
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
	client, dir := pullFixture(t, func(a *api.Agent) { a.Version.KeepWorkspace = true })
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
	if a.Models["openai"] != "main-openai" || a.Deliver[0].Bucket != "reports" || a.BudgetUSD != "0.50" || a.Timeout != "20m" || !a.KeepWorkspace || a.Tools[api.AgentCapabilityBrowse] != "allow" {
		t.Fatalf("agent = %+v", a)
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

// A setting the file cannot express is refused by name and nothing is written.
func TestPullRefusesWhatTheFileCannotSay(t *testing.T) {
	for want, change := range map[string]func(*api.Agent){
		"harness.build":  func(a *api.Agent) { a.Version.Harness = api.AgentHarness{Image: "x@sha256:1"} },
		"record_content": func(a *api.Agent) { a.Version.RecordContent = true },
		"taint_mode":     func(a *api.Agent) { a.Version.CapabilityPolicy.TaintMode = "deny" },
		"data":           func(a *api.Agent) { a.Version.CapabilityPolicy.Data = &api.AgentCapabilityData{} },
		"int-9":          func(a *api.Agent) { a.Version.Integrations["openai"] = "int-9" },
		"managed":        func(a *api.Agent) { a.AppID = "app-1" },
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
