// adr: 20261201151132 — a schema run is admitted only behind its platform
// flag, with postgres:manage, for a ready migration binding.
package apidserver

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAdmitSchemaRunGates(t *testing.T) {
	env := newSourceRefTestServer(t, api.PlanPro, "gateway", 9110)
	acct, err := env.store.AccountByID(t.Context(), env.acctID)
	if err != nil {
		t.Fatal(err)
	}
	app := state.App{ID: env.appID, AccountID: acct.ID, Slug: "gateway"}
	command := api.AppTaskSQLCommandFor("DATABASE_MIGRATION_URL", []byte("CREATE TABLE t (id int);\n"))
	admit := func(scopes ...string) *api.Problem {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/v1/apps/gateway/tasks", nil).WithContext(withKeyScopes(t.Context(), acct, scopes...))
		_, problem := env.srv.admitSchemaRun(r, acct, app, state.Deployment{}, command)
		return problem
	}
	if problem := admit(api.ScopeManagedPostgresManage); problem == nil || problem.Code != api.CodeValidation {
		t.Fatalf("flag off: %+v, want the request refused as invalid", problem)
	}
	env.srv.EnablePlatformFlagForAll(platformflags.PostgresSchemaRuns)
	if problem := admit(api.ScopeDeployWrite); problem == nil || problem.Status != http.StatusForbidden {
		t.Fatalf("without postgres:manage: %+v, want 403", problem)
	}
	env.srv.managedPostgresBindings = nil
	if problem := admit(api.ScopeManagedPostgresManage); problem == nil || problem.Status != http.StatusServiceUnavailable {
		t.Fatalf("no managed PostgreSQL: %+v, want 503", problem)
	}
	attachTestManagedPostgres(t, env.srv, 3)
	if problem := admit(api.ScopeManagedPostgresManage); problem == nil || problem.Status != http.StatusConflict {
		t.Fatalf("no migration binding: %+v, want 409", problem)
	}
	// Amendment 1: the tunnel has its own flag, and then the same gates.
	command = api.AppTaskPgTunnelCommandFor("DATABASE_MIGRATION_URL")
	if problem := admit(api.ScopeManagedPostgresManage); problem == nil || problem.Code != api.CodeValidation {
		t.Fatalf("tunnel with only postgres_schema_runs: %+v, want the request refused as invalid", problem)
	}
	env.srv.EnablePlatformFlagForAll(platformflags.PostgresMigrationTunnels)
	if problem := admit(api.ScopeDeployWrite); problem == nil || problem.Status != http.StatusForbidden {
		t.Fatalf("tunnel without postgres:manage: %+v, want 403", problem)
	}
	if problem := admit(api.ScopeManagedPostgresManage); problem == nil || problem.Status != http.StatusConflict {
		t.Fatalf("tunnel without a migration binding: %+v, want 409", problem)
	}
}

func TestReadySchemaRunBinding(t *testing.T) {
	rows := []managedpostgres.AppBindingInventory{
		{DatabaseName: "orders", Scope: "production", EnvironmentKey: "DATABASE_URL", Access: "read_write", State: "ready"},
		{DatabaseName: "orders", Scope: "staging", EnvironmentKey: "DATABASE_MIGRATION_URL", Access: "migration", State: "ready"},
		{DatabaseName: "orders", Scope: "production", EnvironmentKey: "OLD_MIGRATION_URL", Access: "migration", State: "deleting"},
		{DatabaseName: "orders", Scope: "production", EnvironmentKey: "DATABASE_MIGRATION_URL", Access: "migration", State: "ready"},
	}
	if got, ok := readySchemaRunBinding(rows, "production", "DATABASE_MIGRATION_URL"); !ok || got.DatabaseName != "orders" || got.Scope != "production" {
		t.Fatalf("ready migration binding = %+v, %v", got, ok)
	}
	for _, key := range []string{"DATABASE_URL", "OLD_MIGRATION_URL", "MISSING_URL"} {
		if got, ok := readySchemaRunBinding(rows, "production", key); ok {
			t.Fatalf("%s matched %+v", key, got)
		}
	}
	if _, ok := readySchemaRunBinding(rows[:3], "production", "DATABASE_MIGRATION_URL"); ok {
		t.Fatal("a staging binding matched a production deployment")
	}
}
