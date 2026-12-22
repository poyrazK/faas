package agents_test

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestConnectionIntegrationMustServeThePath(t *testing.T) {
	pool := open(t)
	ctx := t.Context()
	const id = "66666666-6666-6666-6666-666666666666"
	if _, err := pool.Exec(ctx, `ALTER TABLE outbound_integrations ADD COLUMN provider_auth_mode text, ADD COLUMN credential_source text,
 ADD COLUMN allowed_methods text[], ADD COLUMN allowed_path_prefixes text[];
 CREATE TABLE outbound_integration_credentials (integration_id uuid,account_id uuid);`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO outbound_integrations
  (id,account_id,owner_kind,provider_auth_mode,credential_source,allowed_methods,allowed_path_prefixes)
  VALUES ($1,$2,'customer','managed','customer_sealed','{POST}','{/mcp}')`, id, account); err != nil {
		t.Fatal(err)
	}
	store := agents.New(pool)
	create := func(owner, name, path string) error {
		v := spec()
		v.CapabilityPolicy = &api.AgentCapabilityPolicy{Data: &api.AgentCapabilityData{Connections: []api.AgentConnection{{
			Name: "billing", Integration: id, Path: path, Tools: []api.AgentConnectionTool{{Name: "lookup", ReadOnly: true}}}}}}
		_, version, err := store.CreateAgent(ctx, owner, name, "", v, 5)
		if err == nil && !version.CapabilityPolicy.Allows("billing__lookup") {
			t.Errorf("the stored version lost its connection: %+v", version.CapabilityPolicy)
		}
		return err
	}
	if err := create(account, "no-key", "/mcp"); !errors.Is(err, agents.ErrConnectionIntegration) {
		t.Fatalf("without a credential: %v", err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO outbound_integration_credentials VALUES ($1,$2)", id, account); err != nil {
		t.Fatal(err)
	}
	if err := create(other, "foreign", "/mcp"); !errors.Is(err, agents.ErrConnectionIntegration) {
		t.Fatalf("another account's integration: %v", err)
	}
	if err := create(account, "path", "/admin"); !errors.Is(err, agents.ErrConnectionIntegration) {
		t.Fatalf("a path outside the integration's: %v", err)
	}
	if err := create(account, "ok", "/mcp"); err != nil {
		t.Fatal(err)
	}
	// A provider's credential comes from each run's tenant.
	v := spec()
	v.CapabilityPolicy = &api.AgentCapabilityPolicy{Data: &api.AgentCapabilityData{Connections: []api.AgentConnection{{
		Name: "tasks", Provider: "linear", Tools: []api.AgentConnectionTool{{Name: "list_issues", ReadOnly: true}}}}}}
	if _, _, err := store.CreateAgent(ctx, account, "provider", "", v, 5); err != nil {
		t.Fatalf("a provider needs no integration: %v", err)
	}
}
