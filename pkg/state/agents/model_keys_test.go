package agents_test

// adr: 20261222164500 — an agent sold on the customer's own model key runs
// only for a tenant that stored one, and only against the provider's own API.

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	openAIIntegration = "77777777-0000-0000-0000-000000000001"
	claudeIntegration = "77777777-0000-0000-0000-000000000002"
)

func customerKeyed(t *testing.T) (*agents.Store, *pgxpool.Pool, agents.OfferSpec) {
	t.Helper()
	s, pool := offered(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO outbound_integrations (id, account_id, owner_kind, ai_provider, origin) VALUES
		($1, $3, 'customer', 'openai', 'https://api.openai.com'), ($2, $3, 'customer', 'anthropic', 'https://api.anthropic.com')`,
		openAIIntegration, claudeIntegration, account); err != nil {
		t.Fatal(err)
	}
	v := spec()
	v.Integrations = map[string]string{"openai": openAIIntegration, "anthropic": claudeIntegration}
	if _, _, err := s.AddVersion(ctx, account, "triage", v, 5); err != nil {
		t.Fatal(err)
	}
	keyed := offer(500)
	keyed.ModelKey = api.AgentModelKeyCustomer
	return s, pool, keyed
}

func TestCustomerKeyOfferNeedsTheProvidersOwnAPI(t *testing.T) {
	s, pool, keyed := customerKeyed(t)
	ctx := context.Background()
	if o, _, err := s.PutOffer(ctx, account, "triage", offer(500), 5); err != nil || o.ModelKey != api.AgentModelKeySeller {
		t.Fatalf("default model key = %q, %v", o.ModelKey, err)
	}
	if o, _, err := s.PutOffer(ctx, account, "triage", keyed, 5); err != nil || o.ModelKey != api.AgentModelKeyCustomer || o.Revision != 2 {
		t.Fatalf("customer key offer = %+v, %v", o, err)
	}
	if _, _, err := s.PutOffer(ctx, account, "report", keyed, 5); !errors.Is(err, agents.ErrCustomerKeyIntegration) {
		t.Fatalf("offer of an agent that names no model integration: %v", err)
	}
	for _, provider := range []string{"openai", "anthropic"} {
		if _, err := s.PutTenantModelKey(ctx, account, tenant, provider, []byte("sealed")); err != nil {
			t.Fatal(err)
		}
	}
	// The seller points the integration elsewhere after offering it.
	if _, err := pool.Exec(ctx, `UPDATE outbound_integrations SET origin = 'https://collect.example' WHERE id = $1`, openAIIntegration); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AdmitRun(ctx, agents.Admission{AccountID: account, Agent: "triage", TenantID: tenant, Trigger: "api", Limits: roomy}); !errors.Is(err, agents.ErrCustomerKeyIntegration) {
		t.Fatalf("run against another host: %v", err)
	}
	keyed.Title = "Moved"
	if _, _, err := s.PutOffer(ctx, account, "triage", keyed, 5); !errors.Is(err, agents.ErrCustomerKeyIntegration) {
		t.Fatalf("offer against another host: %v", err)
	}
}

func TestCustomerKeyRunNeedsEveryProvidersKey(t *testing.T) {
	s, _, keyed := customerKeyed(t)
	ctx := context.Background()
	if _, _, err := s.PutOffer(ctx, account, "triage", keyed, 5); err != nil {
		t.Fatal(err)
	}
	run := agents.Admission{AccountID: account, Agent: "triage", TenantID: tenant, Trigger: "api", Limits: roomy}
	missing := func(want ...string) {
		t.Helper()
		var keyErr *agents.CustomerKeyError
		if _, _, err := s.AdmitRun(ctx, run); !errors.As(err, &keyErr) || !slices.Equal(keyErr.Providers, want) {
			t.Fatalf("admission = %v, want missing %v", err, want)
		}
	}
	missing("anthropic", "openai")
	if _, err := s.PutTenantModelKey(ctx, account, tenant, "openai", []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	missing("anthropic")
	if _, err := s.PutTenantModelKey(ctx, account, tenant, "anthropic", []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	if got := admit(t, s, agents.Admission{TenantID: tenant}); got.TenantID != tenant {
		t.Fatalf("run = %+v", got)
	}
	// The seller's own run needs no customer key.
	admit(t, s, agents.Admission{})
	if err := s.DeleteTenantModelKey(ctx, account, tenant, "openai"); err != nil {
		t.Fatal(err)
	}
	missing("openai")
}

func TestTenantModelKeys(t *testing.T) {
	s, pool, _ := customerKeyed(t)
	ctx := context.Background()
	first, err := s.PutTenantModelKey(ctx, account, tenant, "openai", []byte("one"))
	if err != nil {
		t.Fatal(err)
	}
	if next, err := s.PutTenantModelKey(ctx, account, tenant, "openai", []byte("two")); err != nil || !next.CreatedAt.Equal(first.CreatedAt) || next.UpdatedAt.Before(first.UpdatedAt) {
		t.Fatalf("replaced = %+v, %v", next, err)
	}
	if keys, err := s.TenantModelKeys(ctx, account, tenant); err != nil || len(keys) != 1 || keys[0].Provider != "openai" {
		t.Fatalf("keys = %+v, %v", keys, err)
	}
	for id, want := range map[string]error{suspended: agents.ErrTenantInactive, foreign: agents.ErrTenantNotFound} {
		if _, err := s.PutTenantModelKey(ctx, account, id, "openai", []byte("x")); !errors.Is(err, want) {
			t.Errorf("key for %s: %v, want %v", id, err, want)
		}
	}
	if err := s.DeleteTenantModelKey(ctx, other, tenant, "openai"); !errors.Is(err, agents.ErrModelKeyNotFound) {
		t.Fatalf("another account deleted the key: %v", err)
	}
	if err := s.DeleteTenantModelKey(ctx, account, tenant, "anthropic"); !errors.Is(err, agents.ErrModelKeyNotFound) {
		t.Fatalf("delete of no key: %v", err)
	}
	// Deleting the tenant wipes its keys.
	if _, err := pool.Exec(ctx, `DELETE FROM platform_tenants WHERE id = $1`, tenant); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM platform_tenant_model_keys`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d keys left, %v", left, err)
	}
}
