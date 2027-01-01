// adr: 20261225143614
package apidserver_test

import (
	"encoding/json"
	"net/http"
	"reflect"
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
	store, ctx, creator := *e.Store(), t.Context(), *e.Acct()
	free := api.MustLimitsFor(api.PlanFree)
	// A Free organization pays for its apps from creation. One created on a
	// paid plan does so once it adopts billing; until then the creator's plan
	// applies.
	company, companyApp := companyWithApp(t, store, creator, "acme-offers", api.PlanFree)
	_, legacyApp := companyWithApp(t, store, creator, "legacy-offers", api.PlanHobby)
	for range free.CronLimitPerApp {
		if _, err := store.CreateCron(ctx, companyApp.ID, "0 3 * * *", "/nightly", true); err != nil {
			t.Fatal(err)
		}
	}
	_, asAdmin := sharedAppMember(t, store, company, state.OrgRoleAdmin, api.ScopesAdminOnly)
	mine, err := store.CreateApp(ctx, state.App{AccountID: creator.ID, Slug: "personal-offers", RAMMB: 128, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	ram := free.RAMMB * 2
	hobby := func(org string) *api.PlanUpgrade {
		offer := api.PlanUpgradeFor(api.PlanFree, func(api.Limits) bool { return true })
		offer.Organization = org
		return offer
	}
	for _, tc := range []struct {
		name, method, path string
		body               any
		headers            map[string]string
		want               *api.PlanUpgrade
	}{
		{"cron on a company app", http.MethodPost, "/v1/crons", api.CreateCronRequest{AppID: companyApp.ID, Schedule: "0 4 * * *", Path: "/"}, asAdmin, hobby(company.Slug)},
		{"RAM of a company app", http.MethodPatch, "/v1/apps/" + companyApp.Slug, api.UpdateAppRequest{RAMMB: &ram}, asAdmin, hobby(company.Slug)},
		{"RAM of an app on its creator's plan", http.MethodPatch, "/v1/apps/" + legacyApp.Slug, api.UpdateAppRequest{RAMMB: &ram}, nil, nil},
		{"RAM of a personal app", http.MethodPatch, "/v1/apps/" + mine.Slug, api.UpdateAppRequest{RAMMB: &ram}, nil, hobby("")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := e.Do(t, tc.method, tc.path, tc.body, tc.headers)
			var problem api.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil || (problem.Code != api.CodePlanLimitRAM && problem.Code != api.CodePlanCronQuota) {
				t.Fatalf("answer = %d %s; want a plan limit", rec.Code, rec.Body)
			}
			if !reflect.DeepEqual(problem.PlanUpgrade, tc.want) {
				t.Fatalf("offer = %+v in %s; want %+v", problem.PlanUpgrade, rec.Body, tc.want)
			}
		})
	}
}

// companyWithApp creates an organization and one of its apps for creator.
func companyWithApp(t *testing.T, store state.Store, creator state.Account, slug string, plan api.Plan) (state.Org, state.App) {
	t.Helper()
	org, err := store.CreateOrg(t.Context(), state.Org{Slug: slug, Name: slug, Plan: plan})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(t.Context(), org.ID, creator.ID, state.OrgRoleOwner, nil); err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(t.Context(), state.App{AccountID: creator.ID, OrgID: org.ID, Slug: slug + "-app", RAMMB: 128, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	return org, app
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
