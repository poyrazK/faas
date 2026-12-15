package authcustomers_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/authcustomers"
	"github.com/onebox-faas/faas/pkg/state"
)

type fakeStore struct {
	linked   bool
	applyErr error
	result   state.AuthCustomerOrgResult
	applied  []state.AuthCustomerOrgChange
}

func (f *fakeStore) LinkAuthCustomers(_ context.Context, accountID, appID string) (state.AuthCustomerLink, bool, error) {
	created := !f.linked
	f.linked = true
	return state.AuthCustomerLink{AppID: appID, AccountID: accountID, CreatedAt: time.Unix(1, 0)}, created, nil
}

func (f *fakeStore) UnlinkAuthCustomers(context.Context, string, string) (bool, error) {
	was := f.linked
	f.linked = false
	return was, nil
}

func (f *fakeStore) GetAuthCustomerLink(_ context.Context, accountID, appID string) (state.AuthCustomerLink, error) {
	if !f.linked {
		return state.AuthCustomerLink{}, state.ErrNotFound
	}
	return state.AuthCustomerLink{AppID: appID, AccountID: accountID, CreatedAt: time.Unix(1, 0)}, nil
}

func (f *fakeStore) ListAuthCustomerOrgs(context.Context, string, string, int) ([]state.AuthCustomerOrg, map[string]int64, error) {
	return []state.AuthCustomerOrg{{OrgID: "o", Slug: "acme", Status: state.AuthCustomerOrgOverLimit}},
		map[string]int64{state.AuthCustomerOrgOverLimit: 1}, nil
}

func (f *fakeStore) ApplyAuthCustomerOrg(_ context.Context, c state.AuthCustomerOrgChange) (state.AuthCustomerOrgResult, error) {
	f.applied = append(f.applied, c)
	return f.result, f.applyErr
}

type fakeHost struct {
	store  *fakeStore
	audits []string
}

func (h *fakeHost) Store() (state.AuthCustomerStore, bool) { return h.store, true }
func (h *fakeHost) Log() *slog.Logger                      { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
func (h *fakeHost) TenantsAllowed(w http.ResponseWriter, acct state.Account) bool {
	if acct.Plan.ConsumerKeysPerApp() > 0 {
		return true
	}
	api.WriteProblem(w, api.ErrConsumerKeysNotAllowed(acct.Plan))
	return false
}
func (h *fakeHost) LoadApp(_ http.ResponseWriter, _ *http.Request, acct state.Account, slug string) (state.App, bool) {
	return state.App{ID: "app-1", AccountID: acct.ID, Slug: slug}, true
}
func (h *fakeHost) Audit(_ context.Context, action, _ string, _ map[string]any) {
	h.audits = append(h.audits, action)
}

func TestApplyEvent(t *testing.T) {
	pro := state.Account{ID: "acct", Plan: api.PlanPro}
	app := state.App{ID: "app-1", Slug: "shop-auth"}
	org := uuid.NewString()
	data := json.RawMessage(`{"org_id":"` + org + `","slug":"acme"}`)
	tests := []struct {
		name       string
		acct       state.Account
		linked     bool
		eventType  string
		data       json.RawMessage
		applyErr   error
		result     state.AuthCustomerOrgResult
		wantStatus int
		wantApply  int
		wantAudits []string
	}{
		{name: "other event passes", acct: pro, linked: true, eventType: "auth.user.created", data: data},
		{name: "unlinked app passes", acct: pro, eventType: api.AuthOrganizationCreatedEvent, data: data},
		{name: "plan without tenants passes", acct: state.Account{ID: "acct", Plan: api.PlanFree}, linked: true, eventType: api.AuthOrganizationCreatedEvent, data: data},
		{name: "bad data is refused", acct: pro, linked: true, eventType: api.AuthOrganizationCreatedEvent, data: json.RawMessage(`{"org_id":"x","slug":"acme"}`), wantStatus: http.StatusBadRequest},
		{name: "created audits the tenant", acct: pro, linked: true, eventType: api.AuthOrganizationCreatedEvent, data: data,
			result: state.AuthCustomerOrgResult{Created: true, Org: state.AuthCustomerOrg{Status: state.AuthCustomerOrgLinked}}, wantApply: 1, wantAudits: []string{"platform_tenant.created"}},
		{name: "deleted audits the suspension", acct: pro, linked: true, eventType: api.AuthOrganizationDeletedEvent, data: data,
			result: state.AuthCustomerOrgResult{Suspended: true}, wantApply: 1, wantAudits: []string{"platform_tenant.status_changed"}},
		{name: "transient failure asks for a retry", acct: pro, linked: true, eventType: api.AuthOrganizationCreatedEvent, data: data,
			applyErr: errors.New("db down"), wantApply: 1, wantStatus: http.StatusServiceUnavailable},
		{name: "unlinked meanwhile passes", acct: pro, linked: true, eventType: api.AuthOrganizationCreatedEvent, data: data,
			applyErr: state.ErrNotFound, wantApply: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &fakeStore{linked: tt.linked, applyErr: tt.applyErr, result: tt.result}
			host := &fakeHost{store: store}
			problem := authcustomers.Service{Host: host}.ApplyEvent(context.Background(), tt.acct, app, tt.eventType, tt.data)
			status := 0
			if problem != nil {
				status = problem.Status
			}
			if status != tt.wantStatus || len(store.applied) != tt.wantApply || len(host.audits) != len(tt.wantAudits) {
				t.Fatalf("status %d applied %d audits %v", status, len(store.applied), host.audits)
			}
			for i, a := range tt.wantAudits {
				if host.audits[i] != a {
					t.Fatalf("audits = %v", host.audits)
				}
			}
			if tt.wantApply > 0 {
				c := store.applied[0]
				if c.OrgID != org || c.Slug != "acme" || c.Deleted != (tt.eventType == api.AuthOrganizationDeletedEvent) || c.TenantLimit != api.PlanPro.ConsumerKeysPerAccount() {
					t.Fatalf("change = %+v", c)
				}
			}
		})
	}
}

func TestLinkEndpoints(t *testing.T) {
	store := &fakeStore{}
	host := &fakeHost{store: store}
	svc := authcustomers.Service{Host: host}
	call := func(h func(http.ResponseWriter, *http.Request, state.Account), plan api.Plan) (int, api.AuthCustomersResponse) {
		r := httptest.NewRequest(http.MethodGet, "/v1/apps/shop-auth/auth-customers", nil)
		r.SetPathValue("slug", "shop-auth")
		w := httptest.NewRecorder()
		h(w, r, state.Account{ID: "acct", Plan: plan})
		var out api.AuthCustomersResponse
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	if code, out := call(svc.Get, api.PlanPro); code != http.StatusOK || out.Linked || out.Orgs == nil || out.Counts == nil {
		t.Fatalf("get unlinked = %d %+v", code, out)
	}
	if code, out := call(svc.Link, api.PlanPro); code != http.StatusOK || !out.Linked || len(out.Orgs) != 1 || out.Counts[state.AuthCustomerOrgOverLimit] != 1 {
		t.Fatalf("link = %d %+v", code, out)
	}
	call(svc.Link, api.PlanPro)
	if code, out := call(svc.Unlink, api.PlanPro); code != http.StatusOK || out.Linked {
		t.Fatalf("unlink = %d %+v", code, out)
	}
	if want := []string{"auth_customers.linked", "auth_customers.unlinked"}; len(host.audits) != 2 || host.audits[0] != want[0] || host.audits[1] != want[1] {
		t.Fatalf("audits = %v", host.audits)
	}
	if code, _ := call(svc.Link, api.PlanFree); code == http.StatusOK {
		t.Fatal("a plan without tenants linked")
	}
}
