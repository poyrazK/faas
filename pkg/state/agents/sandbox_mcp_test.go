// adr: 20261231093237 — a session's MCP servers are the account's own usable
// integrations, live only for its current instance and while the key that
// allowed them still may, and its calls are counted per UTC day.
package agents_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxMCP(t *testing.T) {
	pool, s := privateFixture(t)
	ctx := t.Context()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	const usable = "12345678-4444-4444-4444-444444444444"
	exec(`ALTER TABLE outbound_integrations ADD COLUMN IF NOT EXISTS provider_auth_mode text, ADD COLUMN IF NOT EXISTS credential_source text,
		ADD COLUMN IF NOT EXISTS allowed_methods text[], ADD COLUMN IF NOT EXISTS allowed_path_prefixes text[]`)
	exec(`CREATE TABLE IF NOT EXISTS outbound_integration_credentials (integration_id uuid, account_id uuid)`)
	exec(`INSERT INTO outbound_integrations (id, account_id, enabled, owner_kind, ai_provider, provider_auth_mode, credential_source) VALUES
		($1, $2, true, 'customer', NULL, 'managed', 'customer_sealed'),
		('12345678-4444-4444-4444-000000000001', $2, false, 'customer', NULL, 'managed', 'customer_sealed'),
		('12345678-4444-4444-4444-000000000002', $2, true, 'operator', NULL, 'managed', 'customer_sealed'),
		('12345678-4444-4444-4444-000000000003', $2, true, 'customer', 'openai', 'managed', 'customer_sealed'),
		('12345678-4444-4444-4444-000000000004', $2, true, 'customer', NULL, 'app', 'customer_sealed'),
		('12345678-4444-4444-4444-000000000005', $2, true, 'customer', NULL, 'managed', 'environment'),
		('12345678-4444-4444-4444-000000000006', $3, true, 'customer', NULL, 'managed', 'customer_sealed'),
		('12345678-4444-4444-4444-000000000007', $2, true, 'customer', NULL, 'managed', 'customer_sealed'),
		('12345678-4444-4444-4444-000000000008', $2, true, 'customer', NULL, 'managed', 'customer_sealed'),
		('12345678-4444-4444-4444-000000000009', $2, true, 'customer', NULL, 'managed', 'customer_sealed')`, usable, account, other)
	exec(`UPDATE outbound_integrations SET allowed_methods='{POST}', allowed_path_prefixes='{/mcp}'`)
	// 7 has no credential, 8 allows another path and 9 another method.
	exec(`INSERT INTO outbound_integration_credentials (integration_id, account_id) SELECT id, account_id FROM outbound_integrations WHERE id<>'12345678-4444-4444-4444-000000000007'`)
	exec(`UPDATE outbound_integrations SET allowed_path_prefixes='{/v1}' WHERE id='12345678-4444-4444-4444-000000000008'`)
	exec(`UPDATE outbound_integrations SET allowed_methods='{GET}' WHERE id='12345678-4444-4444-4444-000000000009'`)
	exec(`UPDATE api_keys SET scopes=ARRAY['apps:read','deploy:write'] WHERE id=$1`, privateKeyID)

	servers := func(integration string) *api.SandboxMCP {
		return &api.SandboxMCP{CallsPerDay: 2, Servers: []api.SandboxMCPServer{{Name: "billing", Integration: integration, Path: "/mcp", Tools: []string{"lookup"}}}}
	}
	admit := func(a agents.SandboxAdmission) (agents.Sandbox, error) {
		a.AppReadAllowed, a.CLIAppIssuerKeyID = true, privateKeyID
		return s.CreateSandbox(ctx, sandboxAdmission(a))
	}
	for i := '1'; i <= '9'; i++ {
		id := "12345678-4444-4444-4444-00000000000" + string(i)
		var refused *agents.SandboxMCPIntegrationError
		if _, err := admit(agents.SandboxAdmission{MCP: servers(id)}); !errors.As(err, &refused) || refused.Integration != id || refused.Server != "billing" {
			t.Errorf("integration %s: %v", id, err)
		}
	}
	if _, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{MCP: servers(usable)})); !errors.Is(err, agents.ErrSandboxAppReadRequired) {
		t.Errorf("a caller who may not read apps: %v", err)
	}
	sb, err := admit(agents.SandboxAdmission{MCP: servers(usable)})
	if err != nil {
		t.Fatal(err)
	}
	if !sb.RequiresAppRead || sb.MCP == nil || sb.MCP.CallsPerDay != 2 || len(sb.MCP.Servers) != 1 || !slices.Equal(sb.MCP.Servers[0].Tools, []string{"lookup"}) {
		t.Fatalf("session = %+v, protected %v", sb.MCP, sb.RequiresAppRead)
	}
	if plain := admitSandbox(t, s, agents.SandboxAdmission{}); plain.MCP != nil {
		t.Errorf("a session without mcp shows %+v", plain.MCP)
	}

	caller := agents.SandboxMCPCaller{AccountID: account, SandboxID: sb.ID, InstanceID: "vm"}
	live := func(name string, c agents.SandboxMCPCaller, want bool) agents.SandboxMCPGrant {
		t.Helper()
		got, ok, err := s.LiveSandboxMCP(ctx, c)
		if err != nil || ok != want || ok && len(got.MCP.Servers) != 1 {
			t.Errorf("%s: %+v, %v, %v; want %v", name, got, ok, err, want)
		}
		return got
	}
	live("queued", caller, false)
	placePrivate(t, pool, sb.ID, "node", "vm")
	if got := live("ready", caller, true); got.TenantID != "" || got.Plan == "" {
		t.Errorf("grant = %+v", got)
	}
	live("stale instance", agents.SandboxMCPCaller{AccountID: account, SandboxID: sb.ID, InstanceID: "old"}, false)
	live("other account", agents.SandboxMCPCaller{AccountID: other, SandboxID: sb.ID, InstanceID: "vm"}, false)
	live("not an id", agents.SandboxMCPCaller{AccountID: account, SandboxID: "x", InstanceID: "vm"}, false)
	for _, tc := range []struct{ name, change, undo string }{
		{"held owner", `UPDATE accounts SET abuse_hold_at=now()`, `UPDATE accounts SET abuse_hold_at=NULL`},
		{"revoked key", `UPDATE api_keys SET status='revoked'`, `UPDATE api_keys SET status='active'`},
		{"key that lost deploy:write", `UPDATE api_keys SET scopes=ARRAY['apps:read','sandboxes:write']`, `UPDATE api_keys SET scopes=ARRAY['deploy:write']`},
		{"closing", `UPDATE sandbox_sessions SET close_requested_at=now()`, `UPDATE sandbox_sessions SET close_requested_at=NULL`},
		{"expired lease", `UPDATE sandbox_sessions SET lease_expires_at=now()-interval '1 second' WHERE lease_token IS NOT NULL`, `UPDATE sandbox_sessions SET lease_expires_at=now()+interval '1 minute' WHERE lease_token IS NOT NULL`},
	} {
		exec(tc.change)
		live(tc.name, caller, false)
		exec(tc.undo)
	}
	live("undone", caller, true)

	for i, want := range []bool{true, true, false} {
		if ok, err := s.ReserveSandboxMCPCall(ctx, sb.ID, 2); err != nil || ok != want {
			t.Errorf("call %d = %v, %v", i+1, ok, err)
		}
	}
	exec(`UPDATE sandbox_mcp_grants SET calls_day=calls_day-1`)
	if ok, err := s.ReserveSandboxMCPCall(ctx, sb.ID, 2); err != nil || !ok {
		t.Errorf("the next day's first call = %v, %v", ok, err)
	}
	if err := s.CountRefusedSandboxMCPCall(ctx, sb.ID); err != nil {
		t.Fatal(err)
	}
	var today, refused int
	if err := pool.QueryRow(ctx, `SELECT calls_count, refused_calls FROM sandbox_mcp_grants WHERE sandbox_id=$1`, sb.ID).Scan(&today, &refused); err != nil || today != 1 || refused != 1 {
		t.Errorf("counted %d calls and %d refused, %v", today, refused, err)
	}

	tenantSession, err := admit(agents.SandboxAdmission{MCP: servers(usable), TenantID: tenant})
	if err != nil {
		t.Fatal(err)
	}
	placePrivate(t, pool, tenantSession.ID, "node", "vm2")
	if got := live("tenant", agents.SandboxMCPCaller{AccountID: account, SandboxID: tenantSession.ID, InstanceID: "vm2"}, true); got.TenantID != tenant {
		t.Errorf("tenant = %q", got.TenantID)
	}
	exec(`UPDATE platform_tenants SET status='suspended' WHERE id=$1`, tenant)
	live("suspended tenant", agents.SandboxMCPCaller{AccountID: account, SandboxID: tenantSession.ID, InstanceID: "vm2"}, false)
}
