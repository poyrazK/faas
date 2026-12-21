package apidserver_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261220191127 — §4: the owner reads a customer's stored score, its
// reasons (margin included) and trend in the overview, a customer without a
// score is unknown, and the ranking sorts the lowest score first with
// unscored customers last.
func TestCustomer360HealthScore(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store, acct := *e.Store(), *e.Acct()
	ctx := context.Background()
	create := func(ref, name string) api.PlatformTenantResponse {
		return tenantJSON[api.PlatformTenantResponse](t, e, http.MethodPost, "/v1/account/platform-tenants",
			api.CreatePlatformTenantRequest{ExternalRef: ref, Name: name}, http.StatusCreated)
	}
	risky, fine, fresh := create("risky", "Risky"), create("fine", "Fine"), create("fresh", "Fresh")

	before := tenantJSON[api.Customer360Response](t, e, http.MethodGet, "/v1/account/customers/"+risky.ID, nil, http.StatusOK)
	if h := before.HealthScore; h == nil || h.Band != api.CustomerHealthUnknown || h.Reasons == nil || h.Trend == nil || h.ComputedAt != nil {
		t.Fatalf("unscored health = %+v", before.HealthScore)
	}

	now := time.Now().UTC().Truncate(time.Second)
	drop := int64(60)
	save := func(id string, at time.Time, score int, reasons ...api.CustomerHealthReason) {
		h := api.CustomerHealth{Score: score, Band: api.CustomerHealthBand(score), Reasons: reasons}
		if err := store.SavePlatformTenantHealth(ctx, state.PlatformTenantHealth{AccountID: acct.ID, TenantID: id, Owner: h, Tenant: h, ComputedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	save(risky.ID, now.Add(-48*time.Hour), 100)
	save(risky.ID, now, 55, api.CustomerHealthReason{Code: api.CustomerHealthReasonUsageDown, Points: 30, Observed: &drop},
		api.CustomerHealthReason{Code: api.CustomerHealthReasonNegativeMargin, Points: 15, Private: true})
	save(fine.ID, now, 95)

	got := tenantJSON[api.Customer360Response](t, e, http.MethodGet, "/v1/account/customers/"+risky.ID, nil, http.StatusOK).HealthScore
	if got == nil || got.Score != 55 || got.Band != api.CustomerHealthAtRisk || len(got.Reasons) != 2 || !got.Reasons[1].Private ||
		got.ComputedAt == nil || !got.ComputedAt.Equal(now) || len(got.Trend) != 2 || got.Trend[0].Score != 100 || got.Trend[1].Score != 55 ||
		got.Trend[1].Day != now.Format(time.DateOnly) {
		t.Fatalf("health = %+v", got)
	}

	list := tenantJSON[api.Customer360ListResponse](t, e, http.MethodGet, "/v1/account/customers?sort=health", nil, http.StatusOK)
	if list.Sort != api.Customer360SortHealth || len(list.Customers) != 3 ||
		list.Customers[0].Customer.ID != risky.ID || list.Customers[1].Customer.ID != fine.ID || list.Customers[2].Customer.ID != fresh.ID ||
		list.Customers[0].Health == nil || list.Customers[0].Health.Score != 55 || list.Customers[0].Health.Band != api.CustomerHealthAtRisk ||
		list.Customers[2].Health != nil {
		t.Fatalf("ranking by health = %+v", list.Customers)
	}

	// The in-memory store has no usage reads, so a pass scores nobody and
	// keeps the stored scores.
	if n := (*e.S()).CheckCustomerHealthForTest(ctx, now); n != 0 {
		t.Fatalf("pass scored %d tenants without usage reads", n)
	}
	if h, err := store.PlatformTenantHealth(ctx, acct.ID, risky.ID); err != nil || h.Owner.Score != 55 {
		t.Fatalf("stored health after the pass = %+v, %v", h, err)
	}
}
