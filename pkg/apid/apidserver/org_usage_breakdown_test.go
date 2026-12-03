package apidserver_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// TestOrgCostsBreakdownRoles pins ADR-20261203075738: every member with
// usage:read may group the organization's costs by project, only owners,
// admins and billing members by creator or deployer, and an unknown grouping
// is a 400.
func TestOrgCostsBreakdownRoles(t *testing.T) {
	t.Setenv("FAAS_SCAN_SPOOL_ROOT", t.TempDir())
	ctx := t.Context()
	store := state.NewMemStore()
	org, err := store.CreateOrg(ctx, state.Org{Slug: "usage-by-org", Name: "Usage By", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	keys := map[state.OrgRole]string{}
	for _, role := range []state.OrgRole{state.OrgRoleOwner, state.OrgRoleAdmin, state.OrgRoleBilling, state.OrgRoleDeveloper, state.OrgRoleViewer} {
		member, err := store.CreateAccount(ctx, "usage-by-"+string(role)+"@example.test", api.PlanFree)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.AddOrgMember(ctx, org.ID, member.ID, role, nil); err != nil {
			t.Fatal(err)
		}
		plain, hash, err := api.GenerateAPIKey()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateOrgAPIKey(ctx, org.ID, member.ID, hash, "usage-"+string(role), []string{api.ScopeUsageRead}, nil); err != nil {
			t.Fatal(err)
		}
		keys[role] = plain
	}
	handler := apidserver.NewServer(store, slog.New(slog.NewTextHandler(io.Discard, nil)), "gregale.dev", nil).Handler()
	get := func(role state.OrgRole, by string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/v1/orgs/"+org.Slug+"/billing/costs?by="+by, nil)
		req.Header.Set("Authorization", "Bearer "+keys[role])
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	for role := range keys {
		for _, by := range []string{api.FinancialCostsByProject, api.FinancialCostsByCreator, api.FinancialCostsByDeployer} {
			member := by != api.FinancialCostsByProject
			want := http.StatusOK
			if member && (role == state.OrgRoleDeveloper || role == state.OrgRoleViewer) {
				want = http.StatusForbidden
			}
			rec := get(role, by)
			if rec.Code != want {
				t.Errorf("%s by=%s = %d, want %d: %s", role, by, rec.Code, want, rec.Body)
				continue
			}
			if want != http.StatusOK {
				continue
			}
			var report api.FinancialCostsResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			if report.Breakdown == nil || report.Breakdown.By != by {
				t.Errorf("%s by=%s breakdown = %+v", role, by, report.Breakdown)
			}
		}
	}
	if rec := get(state.OrgRoleOwner, "app"); rec.Code != http.StatusBadRequest {
		t.Errorf("by=app = %d, want 400: %s", rec.Code, rec.Body)
	}
}

// TestOrgUsagePage pins the dashboard page of ADR-20261203075738: members see
// usage by project, and only owners, admins and billing members see it by
// member.
func TestOrgUsagePage(t *testing.T) {
	for _, tc := range []struct {
		role    state.OrgRole
		members bool
	}{
		{state.OrgRoleDeveloper, false},
		{state.OrgRoleBilling, true},
	} {
		e, cookie := apidserver.SetupWithSessionFreshStepUpForTest(t)
		org := apidserver.SeedSharedOrgWithOutsideOwner(t, e, "usage-page-"+string(tc.role), "Usage Page", api.PlanPro)
		if err := (*e.Store()).AddOrgMember(t.Context(), org.ID, e.Acct().ID, tc.role, nil); err != nil {
			t.Fatal(err)
		}
		rec := e.DoWithCookie(t, http.MethodGet, "/dashboard/orgs/"+org.Slug+"/usage", cookie)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, "By project") {
			t.Fatalf("%s: GET usage = %d: %s", tc.role, rec.Code, body)
		}
		if got := strings.Contains(body, "By who deployed what ran"); got != tc.members {
			t.Errorf("%s: member sections shown = %v, want %v", tc.role, got, tc.members)
		}
	}
	e, cookie := apidserver.SetupWithSessionFreshStepUpForTest(t)
	org := apidserver.SeedSharedOrgWithOutsideOwner(t, e, "usage-page-outsider", "Outsider", api.PlanPro)
	if rec := e.DoWithCookie(t, http.MethodGet, "/dashboard/orgs/"+org.Slug+"/usage", cookie); rec.Code != http.StatusNotFound {
		t.Errorf("non-member GET usage = %d, want 404", rec.Code)
	}
}
