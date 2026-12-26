// adr: 20261025094915 — compute overage stays hidden until its capability is
// released, is refused on Free, and doubles the compute ceiling while on.
package apidserver_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

func TestManagedPostgresOverageRoutes(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	srv := *e.S()
	service, _, _ := resizeAPIService(t, (*e.Acct()).ID)
	(*srv.ManagedPostgres()) = service
	if err := srv.InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	// postgres-overage is GA (#7846), so it is served by default; switching
	// it, or its managed-postgres parent, off hides the route.
	if r := e.Do(t, http.MethodGet, "/v1/postgres/overage", nil, nil); missingRoute(r) {
		t.Fatalf("overage at its GA default = %d %s, want it served", r.Code, r.Body)
	}
	srv.SeedPlatformFlag(capabilityFlag(t, "postgres-overage"), platformflags.Definition{Enabled: true, Default: false})
	if r := e.Do(t, http.MethodGet, "/v1/postgres/overage", nil, nil); !missingRoute(r) {
		t.Fatalf("overage with its capability switched off = %d %s, want a missing route", r.Code, r.Body)
	}
	srv.SeedPlatformFlag(capabilityFlag(t, "postgres-overage"), platformflags.Definition{Enabled: true, Default: true})
	srv.SeedPlatformFlag(capabilityFlag(t, "managed-postgres"), platformflags.Definition{Enabled: true, Default: false})
	if r := e.Do(t, http.MethodGet, "/v1/postgres/overage", nil, nil); !missingRoute(r) {
		t.Fatalf("overage with its parent switched off = %d %s, want a missing route", r.Code, r.Body)
	}
	srv.SeedPlatformFlag(capabilityFlag(t, "managed-postgres"), platformflags.Definition{Enabled: true, Default: true})

	const allowance = int64(75 * 3600)
	read := func(t *testing.T, body string) api.ManagedPostgresOverage {
		t.Helper()
		var view api.ManagedPostgresOverage
		if err := json.Unmarshal([]byte(body), &view); err != nil {
			t.Fatalf("decode %s: %v", body, err)
		}
		return view
	}
	r := e.Do(t, http.MethodGet, "/v1/postgres/overage", nil, nil)
	if view := read(t, r.Body.String()); r.Code != http.StatusOK || view.Enabled || view.ComputeAllowanceUnitSeconds != allowance || view.ComputeCeilingUnitSeconds != allowance {
		t.Fatalf("default overage = %d %s, want off at the allowance", r.Code, r.Body)
	}
	if r := e.Do(t, http.MethodPut, "/v1/postgres/overage", map[string]any{}, nil); r.Code != http.StatusBadRequest {
		t.Fatalf("missing enabled = %d %s, want 400", r.Code, r.Body)
	}
	token, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = (*e.Store()).CreateAPIKey(t.Context(), (*e.Acct()).ID, hash, "read only", []string{"postgres:read"}); err != nil {
		t.Fatal(err)
	}
	if r := e.Do(t, http.MethodPut, "/v1/postgres/overage", map[string]any{"enabled": true}, map[string]string{"Authorization": "Bearer " + token}); r.Code != http.StatusForbidden {
		t.Fatalf("read scope turned overage on: %d %s", r.Code, r.Body)
	}
	r = e.Do(t, http.MethodPut, "/v1/postgres/overage", map[string]any{"enabled": true}, nil)
	if view := read(t, r.Body.String()); r.Code != http.StatusOK || !view.Enabled || view.ComputeCeilingUnitSeconds != 2*allowance {
		t.Fatalf("overage on = %d %s, want the ceiling at twice the allowance", r.Code, r.Body)
	}
	r = e.Do(t, http.MethodGet, "/v1/account/managed-postgres-usage", nil, nil)
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"overage_enabled":true`) {
		t.Fatalf("usage with overage on = %d %s", r.Code, r.Body)
	}
	r = e.Do(t, http.MethodPut, "/v1/postgres/overage", map[string]any{"enabled": false}, nil)
	if view := read(t, r.Body.String()); r.Code != http.StatusOK || view.Enabled || view.ComputeCeilingUnitSeconds != allowance {
		t.Fatalf("overage off = %d %s", r.Code, r.Body)
	}
	srv.SeedPlatformFlag(capabilityFlag(t, "postgres-overage"), platformflags.Definition{Enabled: false})
	if r := e.Do(t, http.MethodGet, "/v1/postgres/overage", nil, nil); !missingRoute(r) {
		t.Fatalf("overage after its capability is withdrawn = %d %s", r.Code, r.Body)
	}
}

// ADR-20261025094915 amendment 2026-11-11: a Scale account that never chose
// has compute overage on; turning it off is kept.
func TestManagedPostgresOverageIsOnByDefaultOnScale(t *testing.T) {
	e := apidserver.Setup(t, api.PlanScale)
	srv := *e.S()
	service, _, _ := resizeAPIService(t, (*e.Acct()).ID)
	(*srv.ManagedPostgres()) = service
	if err := srv.InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	srv.SeedPlatformFlag(capabilityFlag(t, "managed-postgres"), platformflags.Definition{Enabled: true, Default: true})
	srv.SeedPlatformFlag(capabilityFlag(t, "postgres-overage"), platformflags.Definition{Enabled: true, Default: true})
	const allowance = int64(200 * 3600)
	read := func(t *testing.T, method string, body any) api.ManagedPostgresOverage {
		t.Helper()
		r := e.Do(t, method, "/v1/postgres/overage", body, nil)
		var view api.ManagedPostgresOverage
		if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &view) != nil {
			t.Fatalf("%s overage = %d %s", method, r.Code, r.Body)
		}
		return view
	}
	if view := read(t, http.MethodGet, nil); !view.Enabled || view.ComputeCeilingUnitSeconds != 2*allowance {
		t.Fatalf("Scale default = %+v, want on at twice the allowance", view)
	}
	if view := read(t, http.MethodPut, map[string]any{"enabled": false}); view.Enabled {
		t.Fatalf("turning off = %+v", view)
	}
	if view := read(t, http.MethodGet, nil); view.Enabled || view.ComputeCeilingUnitSeconds != allowance {
		t.Fatalf("after turning off = %+v, want the choice kept", view)
	}
}

func TestManagedPostgresOverageIsRefusedOnFree(t *testing.T) {
	e := apidserver.Setup(t, api.PlanFree)
	service, _, _ := resizeAPIService(t, (*e.Acct()).ID)
	(*(*e.S()).ManagedPostgres()) = service
	if r := e.Do(t, http.MethodPut, "/v1/postgres/overage", map[string]any{"enabled": true}, nil); r.Code != http.StatusForbidden || !strings.Contains(r.Body.String(), "managed_postgres_not_in_plan") {
		t.Fatalf("free overage = %d %s, want a plan refusal", r.Code, r.Body)
	}
	// ADR-20261110184700: Free includes no managed PostgreSQL, so even the
	// read is a plan refusal.
	if r := e.Do(t, http.MethodGet, "/v1/postgres/overage", nil, nil); r.Code != http.StatusForbidden || !strings.Contains(r.Body.String(), "managed_postgres_not_in_plan") {
		t.Fatalf("free overage read = %d %s, want a plan refusal", r.Code, r.Body)
	}
}

// Free has no overage, and under the default shadow mode a Free database ran
// all month at Gregale's cost (bug hunt 2026-10-27 H12). Free now includes no
// managed PostgreSQL at all (ADR-20261110184700).
func TestManagedPostgresFreeCreateIsNotInPlan(t *testing.T) {
	e := apidserver.Setup(t, api.PlanFree)
	service, _, _ := resizeAPIService(t, (*e.Acct()).ID)
	(*(*e.S()).ManagedPostgres()) = service
	r := e.Do(t, http.MethodPost, "/v1/postgres/databases", map[string]any{"name": "free-db"}, nil)
	if r.Code != http.StatusForbidden || !strings.Contains(r.Body.String(), "managed_postgres_not_in_plan") {
		t.Fatalf("free create under shadow caps = %d %s, want a plan refusal", r.Code, r.Body)
	}
	if !strings.Contains(r.Body.String(), `"plan_upgrade":{"plan":"hobby","monthly_price_cents":1000,"currency":"usd"}`) {
		t.Fatalf("free create = %s, want an offer of the lowest plan with Postgres", r.Body)
	}
}
