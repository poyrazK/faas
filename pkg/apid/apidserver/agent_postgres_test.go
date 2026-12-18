//go:build !no_pg

// adr: 20261216175400
package apidserver_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

type agentReadProvider struct {
	*restoreDrillAPIProvider
	reads int
}

func (p *agentReadProvider) QueryReadOnly(ctx context.Context, q managedpostgres.ReadOnlyQueryRequest) (managedpostgres.ReadOnlyQueryResult, error) {
	p.reads++
	if q.SQL == api.ManagedPostgresRelationSchemaSQL {
		if q.ProviderResourceID != "PRIVATE_PROJECT" || len(q.Args) != 1 || q.Args[0] != "orders" {
			return managedpostgres.ReadOnlyQueryResult{}, managedpostgres.ErrInvalid
		}
		return p.restoreDrillAPIProvider.QueryReadOnly(ctx, q)
	}
	if q.ProviderResourceID != "PRIVATE_PROJECT" || q.SQL != "SELECT 1" || q.MaxRows != 1 {
		return managedpostgres.ReadOnlyQueryResult{}, managedpostgres.ErrInvalid
	}
	value := "1"
	return managedpostgres.ReadOnlyQueryResult{
		Columns: []managedpostgres.QueryColumn{{Name: "value", Type: "int4"}},
		Rows:    [][]*string{{&value}}, RowCount: 1,
	}, nil
}

func TestHostedAgentPostgresReads(t *testing.T) {
	t.Setenv("FAAS_AGENT_OBSERVABILITY", "1")
	t.Setenv("FAAS_AGENT_POSTGRES", "1")
	t.Setenv("FAAS_AGENT_POSTGRES_MIGRATIONS", "0")
	for _, scope := range []string{api.ScopeManagedPostgresRead, api.ScopeDataRead, "both"} {
		t.Run(scope, func(t *testing.T) {
			e := apidserver.Setup(t, api.PlanPro)
			scopes := []string{scope}
			if scope == "both" {
				scopes = []string{api.ScopeManagedPostgresRead, api.ScopeDataRead}
			}
			app, _, call := agentToolTextFixture(t, &e, scopes...)
			s := *e.S()
			provider := &agentReadProvider{restoreDrillAPIProvider: &restoreDrillAPIProvider{schemaColumnType: "integer"}}
			service, bindings, id, detach := newBoundSchemaDatabase(t, provider, app.OrgID, app.AccountID, app.ID, api.DefaultEnvScope, managedpostgres.CredentialReadWrite)
			*s.ManagedPostgres(), *s.ManagedPostgresBindings() = service, bindings
			s.ConfigureAgentsForTest()
			s.SetAgentCallbackRevocationsForTest(&memCallbackRevocations{at: make(map[string]time.Time)})
			list := call("list", "list_postgres_databases", map[string]any{})
			if strings.Contains(list, id) != (scope != api.ScopeDataRead) || strings.Contains(list, "DATABASE_URL") || strings.Contains(list, "credential-reference") {
				t.Fatal(list)
			}
			schema := call("schema", "get_postgres_schema", map[string]any{"database_id": id, "relation": "orders"})
			query := call("query", "query_postgres", map[string]any{"database_id": id, "sql": "SELECT 1", "max_rows": 1})
			if scope == "both" {
				if provider.reads != 2 || !strings.Contains(schema, "integer") || !strings.Contains(query, `"rows":[["1"]]`) || strings.Contains(query, "SELECT") || strings.Contains(query, "PRIVATE_PROJECT") {
					t.Fatal(schema, query)
				}
			} else if provider.reads != 0 || !strings.Contains(schema, "unavailable") || !strings.Contains(query, "unavailable") {
				t.Fatal(schema, query)
			}
			detach()
			if got := call("removed", "get_postgres_schema", map[string]any{"database_id": id}); !strings.Contains(got, "unavailable") {
				t.Fatal(got)
			}
		})
	}
}

func TestHostedAgentPostgresMigration(t *testing.T) {
	t.Setenv("FAAS_AGENT_OBSERVABILITY", "1")
	t.Setenv("FAAS_AGENT_POSTGRES", "1")
	t.Setenv("FAAS_AGENT_POSTGRES_MIGRATIONS", "1")
	e := apidserver.Setup(t, api.PlanPro)
	s, store, ctx := *e.S(), *e.Store(), t.Context()
	app, key, call := agentChangeFixture(t, &e, api.ScopeManagedPostgresRead, api.ScopeManagedPostgresManage, api.ScopeDataRead)
	seedAgentRollbackPair(t, store, app)
	provider := &restoreDrillAPIProvider{schemaColumnType: "integer"}
	service, bindings, id, _ := newBoundSchemaDatabase(t, provider, app.OrgID, app.AccountID, app.ID, api.DefaultEnvScope, managedpostgres.CredentialMigration)
	*s.ManagedPostgres(), *s.ManagedPostgresBindings() = service, bindings
	s.WithAppTaskAPIEnabled(true).WithInteractiveAppTasksEnabled(true)
	s.EnablePlatformFlagForAll(platformflags.PostgresSchemaRuns)
	s.ConfigureAgentsForTest()
	s.SetAgentCallbackRevocationsForTest(&memCallbackRevocations{at: make(map[string]time.Time)})
	args := map[string]any{"database_id": id, "table": "orders", "column": "note", "type": "text"}
	plan := call("plan", "plan_postgres_migration", args)
	if plan["status"] != "planned" || plan["requires_approval"] != true || plan["review_id"] == nil {
		t.Fatal(plan)
	}
	if list, err := store.ListAgentApprovalsForKey(ctx, key.ID, 10); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	args["review_id"] = plan["review_id"]
	proposal := call("ask", "request_postgres_migration", args)
	approval, _ := proposal["approval_id"].(string)
	a, err := store.AgentApproval(ctx, approval)
	if err != nil || a.KeyID != key.ID || !strings.Contains(a.Reason, plan["statement"].(string)) || strings.Contains(a.Reason, "DATABASE_URL") {
		t.Fatal(a, err)
	}
	args["approval_id"] = approval
	if err := store.DecideAgentApproval(ctx, approval, true, app.AccountID, ""); err != nil {
		t.Fatal(err)
	}
	provider.schemaColumnType = "bigint"
	got := call("stale", "request_postgres_migration", args)
	if got["status"] != "blocked" || got["code"] != "review_changed" {
		t.Fatal(got)
	}
	if a, err = store.AgentApproval(ctx, approval); err != nil || a.Status != api.AgentApprovalApproved {
		t.Fatal("stale review consumed approval", a, err)
	}
}
