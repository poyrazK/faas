package apidserver_test

import (
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261225200000
func TestReleaseReportAPI(t *testing.T) {
	f := newScheduleFixture(t, "report-app")
	var report api.ReleaseReport
	if rec := guardDo(t, f.e, http.MethodGet, "/v1/release-report?days=7&app=report-app", nil, &report); rec.Code != http.StatusOK {
		t.Fatalf("report = %d %s", rec.Code, rec.Body)
	}
	if report.App != "report-app" || report.Days != 7 || report.Current.Releases != 1 || report.Current.Failed != 0 || report.Previous.Releases != 0 || len(report.Apps) != 1 {
		t.Fatalf("report = %+v", report)
	}
	for path, want := range map[string]int{"/v1/release-report?days=91": http.StatusBadRequest, "/v1/release-report?days=x": http.StatusBadRequest,
		"/v1/release-report?app=nope": http.StatusNotFound, "/v1/release-report": http.StatusOK} {
		if rec := guardDo(t, f.e, http.MethodGet, path, nil, nil); rec.Code != want {
			t.Errorf("%s = %d; want %d", path, rec.Code, want)
		}
	}
}

// The account report names only apps its caller may still see.
//
// adr: 20261225200000
func TestReleaseReportHidesAppsTheCallerCannotSee(t *testing.T) {
	f := newScheduleFixture(t, "report-own")
	store, creator, ctx := *f.e.Store(), *f.e.Acct(), t.Context()
	owner, err := store.CreateAccount(ctx, "report-owner@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	org, err := store.CreateOrg(ctx, state.Org{Slug: "report-org", Name: "Report", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	for id, role := range map[string]state.OrgRole{owner.ID: state.OrgRoleOwner, creator.ID: state.OrgRoleDeveloper} {
		if err := store.AddOrgMember(ctx, org.ID, id, role, nil); err != nil {
			t.Fatal(err)
		}
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: creator.ID, OrgID: org.ID, Slug: "report-company", Type: state.AppTypeApp, Runtime: "node22"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:c",
		Status: state.DeployPending, Scope: "default", TrafficPercent: 100})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.RemoveOrgMember(ctx, org.ID, creator.ID); err != nil {
		t.Fatal(err)
	}
	var report api.ReleaseReport
	if rec := guardDo(t, f.e, http.MethodGet, "/v1/release-report", nil, &report); rec.Code != http.StatusOK {
		t.Fatalf("report = %d %s", rec.Code, rec.Body)
	}
	if report.Current.Releases != 1 || len(report.Apps) != 1 || report.Apps[0].App != "report-own" {
		t.Fatalf("an offboarded creator's report = %+v", report)
	}
}
