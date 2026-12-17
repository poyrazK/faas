package agents_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestWebSearchGrantAccountAndKey(t *testing.T) {
	pool := open(t)
	ctx := t.Context()
	_, err := pool.Exec(ctx, `ALTER TABLE outbound_integrations ADD COLUMN name text, ADD COLUMN origin text,
 ADD COLUMN provider_auth_mode text, ADD COLUMN credential_source text, ADD COLUMN allowed_methods text[],
 ADD COLUMN allowed_path_prefixes text[], ADD COLUMN daily_request_limit bigint, ADD COLUMN updated_at timestamptz NOT NULL DEFAULT now();
 CREATE TABLE outbound_integration_credentials (integration_id uuid,account_id uuid,updated_at timestamptz NOT NULL DEFAULT now());`)
	if err != nil {
		t.Fatal(err)
	}
	const id = "55555555-5555-5555-5555-555555555555"
	_, err = pool.Exec(ctx, `INSERT INTO outbound_integrations
  (id,account_id,name,origin,owner_kind,provider_auth_mode,credential_source,allowed_methods,allowed_path_prefixes,daily_request_limit)
  VALUES ($1,$2,'search-tavily','https://api.tavily.com','customer','managed','customer_sealed','{POST}','{/search}',10)`, id, account)
	if err != nil {
		t.Fatal(err)
	}
	v := spec()
	v.CapabilityPolicy = &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilityWebSearch, Mode: "allow"}},
		Web: json.RawMessage(`{"search":{"provider":"tavily","integration_id":"` + id + `"}}`)}
	store := agents.New(pool)
	create := func(owner string) error {
		_, _, err := store.CreateAgent(ctx, owner, "research", "", v, 2)
		return err
	}
	if err := create(account); !errors.Is(err, agents.ErrSearchIntegration) {
		t.Fatalf("missing key: %v", err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO outbound_integration_credentials VALUES ($1,$2)", id, account); err != nil {
		t.Fatal(err)
	}
	if err := create(other); !errors.Is(err, agents.ErrSearchIntegration) {
		t.Fatalf("foreign key: %v", err)
	}
	if err := create(account); err != nil {
		t.Fatal(err)
	}
}
