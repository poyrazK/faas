package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// Prod hunt r95: `postgres attach --access migration` took DATABASE_URL, a
// key only the release task ever receives, so the running app's
// DATABASE_URL stayed pending. A migration binding defaults to
// MIGRATION_DATABASE_URL.
func TestPostgresAttachMigrationDefaultsToItsOwnKey(t *testing.T) {
	var sent api.CreateManagedPostgresBindingRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/web":
			_, _ = w.Write([]byte(`{"id":"app-1","slug":"web","type":"app","egress_ports":[5432]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/postgres/databases":
			_, _ = w.Write([]byte(`{"items":[{"id":"db-1","name":"orders","state":"ready"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/postgres/databases/db-1/bindings":
			_, _ = w.Write([]byte(`{"items":[]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/postgres/databases/db-1/bindings":
			_ = json.NewDecoder(r.Body).Decode(&sent)
			_, _ = w.Write([]byte(`{"id":"b-1","database_id":"db-1","app_id":"app-1","scope":"default","environment_key":"MIGRATION_DATABASE_URL","access":"migration","state":"ready"}`))
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	main.ResetJSONOut(t)
	stdout, stderr, restore := main.SwapIO(t)
	code := main.Run([]string{"postgres", "attach", "orders", "web", "--access", "migration"})
	restore()
	if code != 0 {
		t.Fatalf("exit %d\nstdout=%s\nstderr=%s", code, stdout.String(), stderr())
	}
	if sent.EnvironmentKey != "MIGRATION_DATABASE_URL" || sent.Access != "migration" {
		t.Fatalf("binding request = %+v; want MIGRATION_DATABASE_URL with migration access", sent)
	}
}
