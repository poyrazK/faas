package appaccess

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

// H87: a member whose personal account is suspended for billing (a Free
// quota stop) still reads and deploys the company's app, whose status the
// company decides, while their own personal app answers 402.
func TestBillingSuspendedMemberKeepsCompanyAppsButNotPersonalOnes(t *testing.T) {
	store, _, actor, org, companyApp := fixture(t, state.OrgRoleDeveloper)
	personal, err := store.CreateApp(t.Context(), state.App{AccountID: actor.ID, Slug: "hobby", Type: state.AppTypeApp, Runtime: "node22"})
	if err != nil {
		t.Fatal(err)
	}
	actor.Status = state.AccountSuspended

	serve := func(app state.App, key *state.APIKey, pattern, path string) int {
		r := request(actor, key, pattern, path, app.Slug, "")
		w := httptest.NewRecorder()
		Wrap(store, nil, func(w http.ResponseWriter, _ *http.Request, _ state.Account) {
			w.WriteHeader(http.StatusNoContent)
		})(w, r, actor)
		return w.Code
	}
	orgKey := &state.APIKey{OrgID: org.ID}
	for _, tc := range []struct {
		name          string
		app           state.App
		key           *state.APIKey
		pattern, path string
		want          int
	}{
		{"company app read", companyApp, orgKey, "GET /v1/apps/{slug}", "/v1/apps/team-api", http.StatusNoContent},
		{"company app deploy", companyApp, orgKey, "POST /v1/apps/{slug}/deployments", "/v1/apps/team-api/deployments", http.StatusNoContent},
		{"personal app read", personal, nil, "GET /v1/apps/{slug}", "/v1/apps/hobby", http.StatusPaymentRequired},
		{"personal app deploy", personal, nil, "POST /v1/apps/{slug}/deployments", "/v1/apps/hobby/deployments", http.StatusPaymentRequired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := serve(tc.app, tc.key, tc.pattern, tc.path); got != tc.want {
				t.Fatalf("status = %d, want %d", got, tc.want)
			}
		})
	}
}

// A personal app of an account stopped by its month's quota answered "resolve
// billing to continue", though nothing is owed (prod test 2026-12-31). It
// names the allowance; a suspension the store does not record as a quota stop
// keeps the billing wording.
func TestPersonalAppRefusalNamesTheQuotaStop(t *testing.T) {
	store, _, actor, _, _ := fixture(t, state.OrgRoleDeveloper)
	personal, err := store.CreateApp(t.Context(), state.App{AccountID: actor.ID, Slug: "hobby", Type: state.AppTypeApp, Runtime: "node22"})
	if err != nil {
		t.Fatal(err)
	}
	body := func() string {
		r := request(actor, nil, "GET /v1/apps/{slug}", "/v1/apps/hobby", personal.Slug, "")
		w := httptest.NewRecorder()
		Wrap(store, nil, func(http.ResponseWriter, *http.Request, state.Account) {
			t.Fatal("a suspended account reached its personal app")
		})(w, r, actor)
		if w.Code != http.StatusPaymentRequired {
			t.Fatalf("status = %d, want 402: %s", w.Code, w.Body)
		}
		return w.Body.String()
	}
	actor.Status = state.AccountSuspended
	if got := body(); !strings.Contains(got, "Account suspended") {
		t.Fatalf("a suspension that is not a quota stop reads %s, want the billing wording", got)
	}
	// The store still holds the account active: the quota stop suspends it there.
	if ok, err := store.SuspendAccountForFreeQuota(t.Context(), actor.ID); err != nil || !ok {
		t.Fatalf("SuspendAccountForFreeQuota = %v, %v", ok, err)
	}
	if got := body(); !strings.Contains(got, "Plan allowance used up") || !strings.Contains(got, "starts again next month") {
		t.Fatalf("a quota stop reads %s, want the allowance wording", got)
	}
}

// A member reaching a company app whose owner is at the month's allowance is
// told it is the owner's account, not their own.
func TestCompanyAppRefusalNamesTheOwnersQuotaStop(t *testing.T) {
	store, owner, actor, org, companyApp := fixture(t, state.OrgRoleDeveloper)
	if ok, err := store.SuspendAccountForFreeQuota(t.Context(), owner.ID); err != nil || !ok {
		t.Fatalf("SuspendAccountForFreeQuota = %v, %v", ok, err)
	}
	r := request(actor, &state.APIKey{OrgID: org.ID}, "POST /v1/apps/{slug}/deployments", "/v1/apps/team-api/deployments", companyApp.Slug, "")
	w := httptest.NewRecorder()
	Wrap(store, nil, func(http.ResponseWriter, *http.Request, state.Account) {
		t.Fatal("a member deployed to an app whose owner is stopped")
	})(w, r, actor)
	if got := w.Body.String(); w.Code != http.StatusPaymentRequired || !strings.Contains(got, "The account that owns this app") || strings.Contains(got, "This account used up") {
		t.Fatalf("refusal = %d %s, want the owner wording", w.Code, got)
	}
}
