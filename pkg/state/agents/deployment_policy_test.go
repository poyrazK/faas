package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// adr: 20261223120000 §1 — a stored version holds the IDs of the
// integrations that the file names, for connections and for web search.
func TestResolveDeploymentPolicyNames(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	const mcp, search, model = "c0000000-0000-4000-8000-000000000011", "c0000000-0000-4000-8000-000000000012", "c0000000-0000-4000-8000-000000000013"
	if _, err := pool.Exec(ctx, `ALTER TABLE outbound_integrations ADD COLUMN origin text, ADD COLUMN provider_auth_mode text,
 ADD COLUMN credential_source text, ADD COLUMN allowed_methods text[], ADD COLUMN allowed_path_prefixes text[],
 ADD COLUMN daily_request_limit bigint, ADD COLUMN updated_at timestamptz NOT NULL DEFAULT now();
 CREATE TABLE outbound_integration_credentials (integration_id uuid,account_id uuid,updated_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO outbound_integrations
 (id,account_id,name,ai_provider,origin,owner_kind,provider_auth_mode,credential_source,allowed_methods,allowed_path_prefixes,daily_request_limit) VALUES
 ($1,$4,'billing',NULL,'https://mcp.example.com','customer','managed','customer_sealed','{POST}','{/mcp}',10),
 ($2,$4,'search-tavily',NULL,'https://api.tavily.com','customer','managed','customer_sealed','{POST}','{/search}',10),
 ($3,$4,'model','openai','https://api.openai.com','customer','managed','customer_sealed','{POST}','{/v1}',10)`, mcp, search, model, account); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO outbound_integration_credentials (integration_id,account_id) SELECT id,account_id FROM outbound_integrations`); err != nil {
		t.Fatal(err)
	}
	named := func(connection, web string) []agents.DeployedAgent {
		d := declared("one")
		d[0].Spec.CapabilityPolicy = &api.AgentCapabilityPolicy{
			Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilityWebSearch, Mode: "allow"}},
			Web:   json.RawMessage(`{"search":{"provider":"tavily","integration_id":"` + web + `"}}`),
			Data: &api.AgentCapabilityData{Connections: []api.AgentConnection{
				{Name: "tasks", Provider: "linear", Tools: []api.AgentConnectionTool{{Name: "list", ReadOnly: true}}},
				{Name: "billing", Integration: connection, Path: "/mcp", Tools: []api.AgentConnectionTool{{Name: "lookup", ReadOnly: true}}}}}}
		return d
	}
	target := agents.DeployTarget{AccountID: account, AppID: shopApp, Scope: "default"}
	first := named("billing", "search-tavily")
	for range 2 { // the same file makes no second version
		pins, err := s.ResolveDeployment(ctx, target, first, 10)
		if err != nil || pins["triage"] != 1 {
			t.Fatalf("pins %v, %v", pins, err)
		}
		first = named("billing", "search-tavily")
	}
	version, err := s.Version(ctx, account, "triage", 1)
	if err != nil {
		t.Fatal(err)
	}
	if c := version.CapabilityPolicy.Connections(); len(c) != 2 || c[0].Integration != "" || c[1].Integration != mcp || !strings.Contains(string(version.CapabilityPolicy.Web), search) {
		t.Fatalf("stored policy %+v, web %s", c, version.CapabilityPolicy.Web)
	}
	for name, d := range map[string][]agents.DeployedAgent{
		"gone":  named("gone", "search-tavily"),
		"none":  named("billing", "none"),
		"model": named("model", "search-tavily"), // a model provider's key is not for a connection
	} {
		var ref *agents.ReferenceError
		if _, err := s.ResolveDeployment(ctx, target, d, 10); !errors.As(err, &ref) || ref.Kind != agents.ReferenceIntegration || ref.Name != name {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRunInputUntrusted(t *testing.T) {
	_, s := deployFixture(t)
	ctx := context.Background()
	if _, _, err := s.CreateAgent(ctx, account, "triage", "", spec(), 5); err != nil {
		t.Fatal(err)
	}
	for _, untrusted := range []bool{false, true} {
		run := admit(t, s, agents.Admission{InputUntrusted: untrusted})
		if got, err := s.RunInputUntrusted(ctx, account, run.ID); err != nil || got != untrusted {
			t.Errorf("untrusted = %v, %v; want %v", got, err, untrusted)
		}
		if _, err := s.RunInputUntrusted(ctx, other, run.ID); !errors.Is(err, agents.ErrNotFound) {
			t.Errorf("another account read it: %v", err)
		}
	}
}
