package apidserver_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

func TestAnalyticsDashboardStoresOrderedScopedReports(t *testing.T) {
	e, _, _ := flagEventsRuntime(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	(*e.S()).EnablePlatformFlagForAll(platformflags.SavedInsights)
	const project = "/v1/projects/flags-events/environments"
	const production = project + "/production/insights/"
	const staging = project + "/staging/insights/"
	if res := e.Do(t, http.MethodPost, project, api.CreateProjectEnvironmentRequest{Slug: "staging"}, nil); res.Code != http.StatusCreated {
		t.Fatalf("create staging = %d %s", res.Code, res.Body.String())
	}

	for key, env := range map[string]string{"exports": production, "pdf": production, "staging-only": staging} {
		report := api.SavedInsightRequest{Key: key, Kind: api.SavedInsightKindEvents,
			Events: &api.InsightEventsQuery{Event: "export_completed", Interval: "week", Trend: &api.InsightTrendSettings{Metric: "units"}}}
		if res := e.Do(t, http.MethodPost, env+"saved", report, nil); res.Code != http.StatusCreated {
			t.Fatalf("save %s = %d %s", key, res.Code, res.Body.String())
		}
	}
	response := e.Do(t, http.MethodPost, production+"dashboards", api.AnalyticsDashboardCreateRequest{Name: " Export adoption "}, nil)
	var dashboard api.AnalyticsDashboard
	if err := json.Unmarshal(response.Body.Bytes(), &dashboard); response.Code != http.StatusCreated || err != nil {
		t.Fatalf("create = %d %s (%v)", response.Code, response.Body.String(), err)
	}
	if dashboard.Name != "Export adoption" || dashboard.Revision != 1 || dashboard.ReportKeys == nil || len(dashboard.ReportKeys) != 0 {
		t.Fatalf("unexpected new dashboard: %+v", dashboard)
	}
	put := func(env string, revision int, reports []string, status int) {
		t.Helper()
		res := e.Do(t, http.MethodPut, env+"dashboards/"+dashboard.ID, api.AnalyticsDashboardUpdateRequest{Revision: revision, ReportKeys: reports}, nil)
		if res.Code != status {
			t.Fatalf("update = %d %s, want %d", res.Code, res.Body.String(), status)
		}
	}
	put(staging, 1, []string{}, http.StatusNotFound)
	put(production, 1, []string{"staging-only"}, http.StatusUnprocessableEntity)
	put(production, 1, []string{"exports", "exports"}, http.StatusUnprocessableEntity)
	put(production, 1, []string{"exports", "pdf"}, http.StatusOK)
	put(production, 1, []string{}, http.StatusConflict)
	put(production, 2, []string{"pdf", "exports"}, http.StatusOK)
	for path, count := range map[string]int{production: 1, staging: 0} {
		res := e.Do(t, http.MethodGet, path+"dashboards", nil, nil)
		var list api.AnalyticsDashboardList
		if err := json.Unmarshal(res.Body.Bytes(), &list); res.Code != http.StatusOK || err != nil || len(list.Dashboards) != count {
			t.Fatalf("list = %d %s (%v)", res.Code, res.Body.String(), err)
		}
		if count == 1 && (list.Dashboards[0].Revision != 3 || !slices.Equal(list.Dashboards[0].ReportKeys, []string{"pdf", "exports"})) {
			t.Fatalf("unexpected reopened dashboard: %+v", list.Dashboards)
		}
	}
	if res := e.Do(t, http.MethodDelete, production+"saved/pdf", nil, nil); res.Code != http.StatusNoContent {
		t.Fatalf("delete original report = %d %s", res.Code, res.Body.String())
	}
	put(production, 3, []string{"exports", "pdf"}, http.StatusOK)
	put(production, 4, []string{"exports"}, http.StatusOK)
}
