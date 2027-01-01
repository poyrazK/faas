package apidserver_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// selfServeCall sends a request with an optional bearer token straight to the
// handler.
func selfServeCall(t *testing.T, e apidserver.TestEnv, method, path, bearer string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	(*e.H()).ServeHTTP(rec, req)
	return rec
}

func decodeInto[T any](t *testing.T, rec *httptest.ResponseRecorder, want int) T {
	t.Helper()
	var out T
	if rec.Code != want || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		t.Fatalf("status %d %s, want %d", rec.Code, rec.Body, want)
	}
	return out
}

// ADR-20261219084814: the owner ranks the plans a tenant may pick; the
// tenant moves up at once and down at the next UTC month, through its own
// token or a hosted page link.
func TestPlatformTenantSelfServePlans(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	rank := func(n int) *int { return &n }
	plan := func(name string, r *int) api.PlatformTenantPlanResponse {
		return tenantJSON[api.PlatformTenantPlanResponse](t, e, http.MethodPost, "/v1/account/platform-tenant-plans",
			api.PlatformTenantPlanRequest{Name: name, Currency: "USD", PriceMillicentsPerUnit: 10, SelfServeRank: r}, http.StatusCreated)
	}
	small, big, hidden := plan("small", rank(1)), plan("big", rank(2)), plan("hidden", nil)
	if small.SelfServeRank == nil || *small.SelfServeRank != 1 || hidden.SelfServeRank != nil {
		t.Fatalf("ranks = %+v %+v", small, hidden)
	}
	// A rank is unique per account and in range; a fee needs proration.
	if p := tenantJSON[api.Problem](t, e, http.MethodPost, "/v1/account/platform-tenant-plans",
		api.PlatformTenantPlanRequest{Name: "dup", Currency: "USD", SelfServeRank: rank(2)}, http.StatusConflict); p.Status != http.StatusConflict {
		t.Fatalf("duplicate rank = %+v", p)
	}
	for name, body := range map[string]api.PlatformTenantPlanRequest{
		"range": {Name: "bad", Currency: "USD", SelfServeRank: rank(api.PlatformTenantSelfServePlanRankMax + 1)},
		"fee":   {Name: "bad", Currency: "USD", SelfServeRank: rank(3), BaseFeeMillicentsPerMonth: 1000},
	} {
		if p := tenantJSON[api.Problem](t, e, http.MethodPost, "/v1/account/platform-tenant-plans", body, http.StatusUnprocessableEntity); p.Code != api.CodeValidation {
			t.Errorf("%s: %+v", name, p)
		}
	}
	// A PUT from before ranks keeps the rank.
	kept := tenantJSON[api.PlatformTenantPlanResponse](t, e, http.MethodPut, "/v1/account/platform-tenant-plans/"+big.ID,
		map[string]any{"name": "big", "currency": "USD", "price_millicents_per_unit": 20}, http.StatusOK)
	if kept.SelfServeRank == nil || *kept.SelfServeRank != 2 {
		t.Fatalf("PUT without a rank = %+v", kept)
	}

	tenant, _, err := (*e.Store()).CreatePlatformTenant(context.Background(), (*e.Acct()).ID, "self-serve", "Self serve", 250)
	if err != nil {
		t.Fatal(err)
	}
	base := "/v1/account/platform-tenants/" + tenant.ID
	token := tenantJSON[api.CreatePlatformTenantAccessTokenResponse](t, e, http.MethodPost, base+"/access-tokens",
		api.CreatePlatformTenantAccessTokenRequest{Name: "plans", Scopes: []string{api.ScopePlatformTenantPlanRead, api.ScopePlatformTenantPlanManage}},
		http.StatusCreated).Token

	view := decodeInto[api.PlatformTenantSelfPlanResponse](t, selfServeCall(t, e, http.MethodGet, "/v1/platform-tenant-self/plan", token, nil), http.StatusOK)
	if view.Current != nil || !view.CanChange || len(view.Offered) != 2 || view.Offered[0].ID != small.ID || view.Offered[1].ID != big.ID {
		t.Fatalf("first view = %+v", view)
	}
	change := func(planID string, want int) *httptest.ResponseRecorder {
		t.Helper()
		rec := selfServeCall(t, e, http.MethodPost, "/v1/platform-tenant-self/plan-changes", token, api.PlatformTenantSelfPlanChangeRequest{PlanID: planID})
		if rec.Code != want {
			t.Fatalf("change to %s: %d %s, want %d", planID, rec.Code, rec.Body, want)
		}
		return rec
	}
	if p := decodeInto[api.Problem](t, change(hidden.ID, http.StatusConflict), http.StatusConflict); p.Code != api.CodePlatformTenantPlanChangeUnavailable {
		t.Fatalf("unranked plan = %+v", p)
	}
	// Upgrade: assigned now, by the tenant.
	up := decodeInto[api.PlatformTenantSelfPlanChange](t, change(big.ID, http.StatusOK), http.StatusOK)
	if up.Kind != "upgrade" || up.PlanID != big.ID {
		t.Fatalf("upgrade = %+v", up)
	}
	assignments := tenantJSON[api.PlatformTenantPlanAssignmentListResponse](t, e, http.MethodGet, base+"/plan-assignments", nil, http.StatusOK)
	if len(assignments.Assignments) != 1 || assignments.Assignments[0].PlanID != big.ID || assignments.Assignments[0].Source != "self_serve" {
		t.Fatalf("assignments after upgrade = %+v", assignments)
	}
	// Downgrade: pending until the next UTC month.
	down := decodeInto[api.PlatformTenantSelfPlanChange](t, change(small.ID, http.StatusOK), http.StatusOK)
	next := time.Date(time.Now().UTC().Year(), time.Now().UTC().Month()+1, 1, 0, 0, 0, 0, time.UTC)
	if down.Kind != "downgrade" || !down.EffectiveFrom.Equal(next) {
		t.Fatalf("downgrade = %+v, want effective %s", down, next)
	}
	view = decodeInto[api.PlatformTenantSelfPlanResponse](t, selfServeCall(t, e, http.MethodGet, "/v1/platform-tenant-self/plan", token, nil), http.StatusOK)
	if view.Current == nil || view.Current.ID != big.ID || view.PendingChange == nil || view.PendingChange.PlanID != small.ID {
		t.Fatalf("view with a pending downgrade = %+v", view)
	}
	// Picking the current plan cancels the pending downgrade.
	if c := decodeInto[api.PlatformTenantSelfPlanChange](t, change(big.ID, http.StatusOK), http.StatusOK); c.Kind != "cancel" {
		t.Fatalf("cancel = %+v", c)
	}
	view = decodeInto[api.PlatformTenantSelfPlanResponse](t, selfServeCall(t, e, http.MethodGet, "/v1/platform-tenant-self/plan", token, nil), http.StatusOK)
	if view.PendingChange != nil {
		t.Fatalf("pending after cancel = %+v", view.PendingChange)
	}

	// The worker applies a due downgrade.
	change(small.ID, http.StatusOK)
	srv := *e.S()
	if n := srv.TenantPlans().ApplyDuePlanChanges(context.Background(), time.Now(), 10, nil); n != 0 {
		t.Fatalf("applied %d changes before they fell due", n)
	}
	if n := srv.TenantPlans().ApplyDuePlanChanges(context.Background(), next.Add(time.Minute), 10, nil); n != 1 {
		t.Fatalf("applied %d due changes, want 1", n)
	}
	assignments = tenantJSON[api.PlatformTenantPlanAssignmentListResponse](t, e, http.MethodGet, base+"/plan-assignments", nil, http.StatusOK)
	if assignments.Assignments[0].PlanID != small.ID || assignments.Assignments[0].Source != "scheduled" {
		t.Fatalf("assignments after the worker = %+v", assignments.Assignments)
	}

	// An owner assignment cancels a pending change; an unranked plan locks
	// the tenant out of changing it.
	change(big.ID, http.StatusOK)
	change(small.ID, http.StatusOK)
	tenantJSON[api.PlatformTenantPlanAssignmentResponse](t, e, http.MethodPost, base+"/plan-assignments",
		api.AssignPlatformTenantPlanRequest{PlanID: hidden.ID}, http.StatusCreated)
	view = decodeInto[api.PlatformTenantSelfPlanResponse](t, selfServeCall(t, e, http.MethodGet, "/v1/platform-tenant-self/plan", token, nil), http.StatusOK)
	if view.PendingChange != nil || view.CanChange || len(view.Offered) != 0 {
		t.Fatalf("view on an owner-set plan = %+v", view)
	}
	if p := decodeInto[api.Problem](t, change(big.ID, http.StatusConflict), http.StatusConflict); p.Code != api.CodePlatformTenantPlanChangeUnavailable {
		t.Fatalf("change from an owner-set plan = %+v", p)
	}
	link := tenantJSON[api.PlatformTenantUpgradeLinkResponse](t, e, http.MethodPost, base+"/upgrade-link", nil, http.StatusOK)
	if link.URL != "" {
		t.Fatalf("link for a locked tenant = %+v", link)
	}
	if mailed, err := srv.TenantPlans().PlanLink(t.Context(), (*e.Acct()).ID, tenant.ID, api.CustomerOutreachLinkTTL); err != nil || mailed != "" {
		t.Fatalf("mailed link for a locked tenant = %q, %v", mailed, err)
	}

	// Back on a ranked plan the owner mints a page link; the page lists and
	// changes plans with its token alone.
	tenantJSON[api.PlatformTenantPlanAssignmentResponse](t, e, http.MethodPost, base+"/plan-assignments",
		api.AssignPlatformTenantPlanRequest{PlanID: small.ID}, http.StatusCreated)
	link = tenantJSON[api.PlatformTenantUpgradeLinkResponse](t, e, http.MethodPost, base+"/upgrade-link", nil, http.StatusOK)
	parsed, err := url.Parse(link.URL)
	if err != nil || parsed.Path != "/v1/platform-tenant-upgrade" || link.ExpiresAt == nil {
		t.Fatalf("link = %+v", link)
	}
	pageToken := parsed.Query().Get("token")
	// An outreach email's link opens the same page for longer
	// (ADR-20261224150000 §6).
	mailed, err := srv.TenantPlans().PlanLink(t.Context(), (*e.Acct()).ID, tenant.ID, api.CustomerOutreachLinkTTL)
	if err != nil || len(mailed) > api.CustomerOutreachMaxLinkBytes {
		t.Fatalf("mailed link = %q, %v", mailed, err)
	}
	_, mailedToken, _ := strings.Cut(mailed, "?token=")
	var claims struct {
		Expires int64 `json:"x"`
	}
	if raw, err := base64.RawURLEncoding.DecodeString(strings.Split(mailedToken+".", ".")[1]); err != nil || json.Unmarshal(raw, &claims) != nil {
		t.Fatalf("mailed token = %q, %v", mailedToken, err)
	}
	if left := time.Until(time.Unix(claims.Expires, 0)); left < 6*24*time.Hour || left > api.CustomerOutreachLinkTTL {
		t.Fatalf("mailed link opens for %s", left)
	}
	if rec := selfServeCall(t, e, http.MethodGet, "/v1/platform-tenant-upgrade/plans?token="+mailedToken, "", nil); rec.Code != http.StatusOK {
		t.Fatalf("mailed link: %d %s", rec.Code, rec.Body)
	}
	page := decodeInto[api.PlatformTenantSelfPlanResponse](t,
		selfServeCall(t, e, http.MethodGet, "/v1/platform-tenant-upgrade/plans?token="+url.QueryEscape(pageToken), "", nil), http.StatusOK)
	if page.Current == nil || page.Current.ID != small.ID || len(page.Offered) != 2 {
		t.Fatalf("page view = %+v", page)
	}
	if rec := selfServeCall(t, e, http.MethodGet, "/v1/platform-tenant-upgrade/plans?token="+url.QueryEscape(pageToken+"x"), "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("tampered token: %d %s", rec.Code, rec.Body)
	}
	rec := selfServeCall(t, e, http.MethodPost, "/v1/platform-tenant-upgrade/plan-changes", "", map[string]string{"token": pageToken, "plan_id": big.ID})
	if c := decodeInto[api.PlatformTenantSelfPlanChange](t, rec, http.StatusOK); c.Kind != "upgrade" {
		t.Fatalf("page upgrade = %+v", c)
	}
	if html := selfServeCall(t, e, http.MethodGet, "/v1/platform-tenant-upgrade", "", nil); html.Code != http.StatusOK ||
		!strings.Contains(html.Header().Get("Content-Security-Policy"), "default-src") {
		t.Fatalf("page: %d %v", html.Code, html.Header())
	}

	// At most PlatformTenantSelfServePlanChangesPerDay changes a day.
	for i := 0; ; i++ {
		target := small.ID
		if i%2 == 1 {
			target = big.ID
		}
		rec := selfServeCall(t, e, http.MethodPost, "/v1/platform-tenant-self/plan-changes", token, api.PlatformTenantSelfPlanChangeRequest{PlanID: target})
		if rec.Code == http.StatusTooManyRequests {
			if p := decodeInto[api.Problem](t, rec, http.StatusTooManyRequests); p.Code != api.CodePlatformTenantPlanChangeLimit {
				t.Fatalf("limit problem = %+v", p)
			}
			break
		}
		if rec.Code != http.StatusOK || i > api.PlatformTenantSelfServePlanChangesPerDay {
			t.Fatalf("change %d: %d %s", i, rec.Code, rec.Body)
		}
	}

	// A token without the plan scopes cannot reach them.
	readOnly := tenantJSON[api.CreatePlatformTenantAccessTokenResponse](t, e, http.MethodPost, base+"/access-tokens",
		api.CreatePlatformTenantAccessTokenRequest{Name: "read", Scopes: []string{api.ScopePlatformTenantPlanRead}}, http.StatusCreated).Token
	if rec := selfServeCall(t, e, http.MethodPost, "/v1/platform-tenant-self/plan-changes", readOnly, api.PlatformTenantSelfPlanChangeRequest{PlanID: big.ID}); rec.Code != http.StatusForbidden {
		t.Fatalf("read-only token change: %d %s", rec.Code, rec.Body)
	}
}
