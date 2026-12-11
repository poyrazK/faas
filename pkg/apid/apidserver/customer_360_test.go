package apidserver_test

import (
	"net/http"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// adr: 20261209093623 — the owner reads one customer's overview by tenant
// UUID or external reference; parts the store cannot read are named, never
// shown as empty.
func TestCustomer360Overview(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	tenant := tenantJSON[api.PlatformTenantResponse](t, e, http.MethodPost, "/v1/account/platform-tenants",
		api.CreatePlatformTenantRequest{ExternalRef: "customer-360", Name: "Customer 360"}, http.StatusCreated)

	byID := tenantJSON[api.Customer360Response](t, e, http.MethodGet, "/v1/account/customers/"+tenant.ID, nil, http.StatusOK)
	if byID.Customer.ID != tenant.ID || byID.Customer.ExternalRef != "customer-360" {
		t.Fatalf("customer = %+v", byID.Customer)
	}
	if byID.Cost.Method != api.Customer360CostMethod || byID.Issues == nil || byID.Timeline == nil || byID.Identity.Consumers == nil {
		t.Fatalf("report = %+v", byID)
	}
	if !byID.PeriodEnd.After(byID.PeriodStart) || byID.PeriodStart.Day() != 1 {
		t.Fatalf("period = %s – %s", byID.PeriodStart, byID.PeriodEnd)
	}
	// The in-memory store has no Customer 360 reads: those parts are named.
	for _, part := range []string{"usage", "cost", "issues"} {
		if !slices.Contains(byID.Unavailable, part) {
			t.Fatalf("unavailable = %v, want %s", byID.Unavailable, part)
		}
	}

	byRef := tenantJSON[api.Customer360Response](t, e, http.MethodGet, "/v1/account/customers/ref:customer-360", nil, http.StatusOK)
	if byRef.Customer.ID != tenant.ID {
		t.Fatalf("by ref = %+v", byRef.Customer)
	}
	tenantJSON[api.Problem](t, e, http.MethodGet, "/v1/account/customers/ref:nobody", nil, http.StatusNotFound)
	tenantJSON[api.Problem](t, e, http.MethodGet, "/v1/account/customers/not-a-uuid", nil, http.StatusNotFound)
	tenantJSON[api.Problem](t, e, http.MethodGet, "/v1/account/customers/"+tenant.ID+"?month=2999-01", nil, http.StatusBadRequest)
	tenantJSON[api.Problem](t, e, http.MethodGet, "/v1/account/customers/"+tenant.ID+"?since=24h", nil, http.StatusBadRequest)

	if byID.Flags == nil {
		t.Fatal("flags must encode as []")
	}

	second := tenantJSON[api.PlatformTenantResponse](t, e, http.MethodPost, "/v1/account/platform-tenants",
		api.CreatePlatformTenantRequest{ExternalRef: "customer-361", Name: "Another"}, http.StatusCreated)
	list := tenantJSON[api.Customer360ListResponse](t, e, http.MethodGet, "/v1/account/customers?sort=cost&limit=1", nil, http.StatusOK)
	if list.Sort != api.Customer360SortCost || len(list.Customers) != 1 || list.CostMethod != api.Customer360CostMethod {
		t.Fatalf("list = %+v", list)
	}
	all := tenantJSON[api.Customer360ListResponse](t, e, http.MethodGet, "/v1/account/customers", nil, http.StatusOK)
	if all.Sort != api.Customer360SortImpact || len(all.Customers) != 2 || all.Truncated {
		t.Fatalf("all = %+v", all)
	}
	// Equal rows fall back to name order: "Another" before "Customer 360".
	if all.Customers[0].Customer.ID != second.ID {
		t.Fatalf("order = %+v", all.Customers)
	}
	tenantJSON[api.Problem](t, e, http.MethodGet, "/v1/account/customers?sort=loudest", nil, http.StatusBadRequest)
	tenantJSON[api.Problem](t, e, http.MethodGet, "/v1/account/customers?limit=0", nil, http.StatusBadRequest)

	past := tenantJSON[api.Customer360Response](t, e, http.MethodGet, "/v1/account/customers/"+tenant.ID+"?month=2026-01", nil, http.StatusOK)
	if past.PeriodStart.Format("2006-01") != "2026-01" || past.PeriodEnd.Format("2006-01") != "2026-02" {
		t.Fatalf("past period = %s – %s", past.PeriodStart, past.PeriodEnd)
	}
}
