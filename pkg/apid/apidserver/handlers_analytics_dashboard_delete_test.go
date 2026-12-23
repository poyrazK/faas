package apidserver_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// Dashboards and saved cohorts have per-environment caps, so they can be
// renamed and deleted to free a slot.
func TestAnalyticsDashboardsAndSavedCohortsCanBeRenamedAndDeleted(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	(*e.S()).EnablePlatformFlagForAll(platformflags.SavedInsights)
	ctx := t.Context()
	store, accountID := *e.Store(), e.Acct().ID
	project, err := store.CreateProject(ctx, state.Project{AccountID: accountID, Slug: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.ProjectEnvironmentBySlug(ctx, accountID, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}

	boardsPath := "/v1/projects/shop/environments/production/insights/dashboards"
	create := func(name string) api.AnalyticsDashboard {
		t.Helper()
		res := e.Do(t, http.MethodPost, boardsPath, map[string]string{"name": name}, nil)
		var board api.AnalyticsDashboard
		if err := json.Unmarshal(res.Body.Bytes(), &board); err != nil || res.Code != http.StatusCreated {
			t.Fatalf("create %q = %d %s", name, res.Code, res.Body.String())
		}
		return board
	}
	first, second := create("Checkout"), create("Retention")
	name := func(s string) *string { return &s }

	firstPath := boardsPath + "/" + first.ID
	if res := e.Do(t, http.MethodPut, firstPath, api.AnalyticsDashboardUpdateRequest{Revision: first.Revision, Name: name("Retention")}, nil); res.Code != http.StatusConflict {
		t.Fatalf("rename to a used name = %d %s", res.Code, res.Body.String())
	}
	if res := e.Do(t, http.MethodPut, firstPath, api.AnalyticsDashboardUpdateRequest{Revision: first.Revision, Name: name(" ")}, nil); res.Code != http.StatusUnprocessableEntity {
		t.Fatalf("rename to a blank name = %d %s", res.Code, res.Body.String())
	}
	res := e.Do(t, http.MethodPut, firstPath, api.AnalyticsDashboardUpdateRequest{Revision: first.Revision, Name: name(" Checkout funnel ")}, nil)
	var renamed api.AnalyticsDashboard
	if err := json.Unmarshal(res.Body.Bytes(), &renamed); err != nil || res.Code != http.StatusOK ||
		renamed.Name != "Checkout funnel" || renamed.Revision != first.Revision+1 || len(renamed.ReportKeys) != 0 {
		t.Fatalf("rename = %d %s", res.Code, res.Body.String())
	}

	if res := e.Do(t, http.MethodDelete, firstPath, nil, nil); res.Code != http.StatusNoContent {
		t.Fatalf("delete dashboard = %d %s", res.Code, res.Body.String())
	}
	if res := e.Do(t, http.MethodDelete, firstPath, nil, nil); res.Code != http.StatusNotFound {
		t.Fatalf("delete deleted dashboard = %d %s", res.Code, res.Body.String())
	}
	if res := e.Do(t, http.MethodDelete, boardsPath+"/not-a-uuid", nil, nil); res.Code != http.StatusNotFound {
		t.Fatalf("delete malformed dashboard = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodGet, boardsPath, nil, nil)
	var boards api.AnalyticsDashboardList
	if err := json.Unmarshal(res.Body.Bytes(), &boards); err != nil || res.Code != http.StatusOK ||
		len(boards.Dashboards) != 1 || boards.Dashboards[0].ID != second.ID {
		t.Fatalf("dashboards after delete = %d %s", res.Code, res.Body.String())
	}

	cohort, err := store.CreateSavedAccountCohort(ctx, accountID, state.SavedAccountCohort{
		EnvironmentID: env.ID, Name: "Churned", Source: json.RawMessage(`{}`), CapturedAt: time.Now().UTC(),
	}, nil, api.AnalyticsCohortsMaxPerEnvironment)
	if err != nil {
		t.Fatal(err)
	}
	cohortsPath := "/v1/projects/shop/environments/production/insights/saved-cohorts"
	if res := e.Do(t, http.MethodDelete, cohortsPath+"/"+cohort.ID, nil, nil); res.Code != http.StatusNoContent {
		t.Fatalf("delete saved cohort = %d %s", res.Code, res.Body.String())
	}
	if res := e.Do(t, http.MethodDelete, cohortsPath+"/"+cohort.ID, nil, nil); res.Code != http.StatusNotFound {
		t.Fatalf("delete deleted saved cohort = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodGet, cohortsPath, nil, nil)
	var cohorts api.InsightSavedAccountCohortList
	if err := json.Unmarshal(res.Body.Bytes(), &cohorts); err != nil || res.Code != http.StatusOK || len(cohorts.Cohorts) != 0 {
		t.Fatalf("saved cohorts after delete = %d %s", res.Code, res.Body.String())
	}
}
