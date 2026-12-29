// adr: 20261225143614
package apidserver_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// A refusal about a company app names the company whose plan refused it, also
// when the request addressed only the app: upgrading the caller's own account
// would not lift it (ADR-20261225143614 §1).
func TestPlanUpgradeOfferNamesTheOrganization(t *testing.T) {
	e := apidserver.Setup(t, api.PlanFree)
	store := *e.Store()
	ctx := t.Context()
	creator := *e.Acct()
	org, err := store.CreateOrg(ctx, state.Org{Slug: "acme-offers", Name: "Acme", Plan: api.PlanHobby, ResourceOwnershipEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(ctx, org.ID, creator.ID, state.OrgRoleOwner, nil); err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: creator.ID, OrgID: org.ID, Slug: "company-offers", RAMMB: 128, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	for range api.MustLimitsFor(api.PlanHobby).CronLimitPerApp {
		if _, err := store.CreateCron(ctx, app.ID, "0 3 * * *", "/nightly", true); err != nil {
			t.Fatal(err)
		}
	}
	_, asAdmin := sharedAppMember(t, store, org, state.OrgRoleAdmin, api.ScopesAdminOnly)
	mine, err := store.CreateApp(ctx, state.App{AccountID: creator.ID, Slug: "personal-offers", RAMMB: 128, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	ram := 512
	for _, tc := range []struct {
		name, method, path string
		body               any
		headers            map[string]string
		plan               api.Plan
		org                string
	}{
		{"cron on a company app", http.MethodPost, "/v1/crons", api.CreateCronRequest{AppID: app.ID, Schedule: "0 4 * * *", Path: "/"}, asAdmin, api.PlanPro, org.Slug},
		{"RAM of a company app", http.MethodPatch, "/v1/apps/" + app.Slug, api.UpdateAppRequest{RAMMB: &ram}, asAdmin, api.PlanPro, org.Slug},
		{"RAM of a personal app", http.MethodPatch, "/v1/apps/" + mine.Slug, api.UpdateAppRequest{RAMMB: &ram}, nil, api.PlanPro, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := e.Do(t, tc.method, tc.path, tc.body, tc.headers)
			var problem api.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil || rec.Code < 400 {
				t.Fatalf("answer = %d %s; want a refusal", rec.Code, rec.Body)
			}
			if got := problem.PlanUpgrade; got == nil || got.Plan != tc.plan || got.Organization != tc.org {
				t.Fatalf("offer = %+v in %s; want %s for %q", got, rec.Body, tc.plan, tc.org)
			}
		})
	}
}

// Every authenticated route checks a session's second factor, the plan-mandate
// read included.
func TestPlanMandateReadNeedsMFA(t *testing.T) {
	e := apidserver.SetupWithMFA(t, api.PlanPro, false, false)
	if _, err := (*e.Store()).SetMFARequired(t.Context(), e.Acct().ID, true); err != nil {
		t.Fatal(err)
	}
	const path = "/v1/agent-connections/00000000-0000-0000-0000-000000000000/plan-mandate"
	rec := customerMFARequest(t, *e.H(), e.MfaIssueWithPending(t, true), http.MethodGet, path, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("read with a pending second factor = %d %s; want 403", rec.Code, rec.Body)
	}
}
