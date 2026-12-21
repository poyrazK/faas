package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestFunnelDropOffHTTPReturnsAccountBehindPath(t *testing.T) {
	e, token, customer := flagEventsRuntime(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	now := time.Now().UTC().Truncate(time.Microsecond)
	if res := e.Do(t, http.MethodPost, "/v1/runtime/flags/events", api.FlagEventsRequest{Events: []api.FlagEvent{
		{Name: "checkout", CustomerID: customer, At: now.Add(-3 * time.Hour)},
		{Name: "opened_help", CustomerID: customer, At: now.Add(-150 * time.Minute)},
		{Name: "paid", CustomerID: customer, At: now.Add(-time.Hour)},
	}}, map[string]string{"Authorization": "Bearer " + token}); res.Code != http.StatusOK {
		t.Fatalf("ingest = %d %s", res.Code, res.Body.String())
	}
	from := now.Add(-4 * time.Hour)
	req := insights.FunnelDropOffRequest{
		Funnel: api.InsightFunnelRequest{Steps: []api.InsightStepRequest{{Event: "checkout"}, {Event: "paid"}},
			Window: "1h", From: &from, Until: &now},
		Step: 1,
	}
	path := "/v1/projects/flags-events/environments/production/insights/funnel/drop-off"
	res := e.Do(t, http.MethodPost, path, req, nil)
	var out insights.FunnelDropOffResult
	if err := json.Unmarshal(res.Body.Bytes(), &out); res.Code != http.StatusOK || err != nil ||
		out.Total != 1 || len(out.Paths) != 1 || out.Paths[0].Event != "opened_help" || out.Paths[0].Accounts != 1 {
		t.Fatalf("summary = %d %s", res.Code, res.Body.String())
	}
	req.AccountsFor = &out.Paths[0].Event
	res = e.Do(t, http.MethodPost, path, req, nil)
	if err := json.Unmarshal(res.Body.Bytes(), &out); res.Code != http.StatusOK || err != nil ||
		out.AccountPage == nil || len(out.AccountPage.Accounts) != 1 {
		t.Fatalf("accounts = %d %s", res.Code, res.Body.String())
	}
	row := out.AccountPage.Accounts[0]
	if row.CustomerID != customer || row.Name == "" || row.NextEvent == nil || row.NextEvent.Event != "opened_help" {
		t.Fatalf("account evidence = %+v", row)
	}
	cohortsPath := "/v1/projects/flags-events/environments/production/insights/saved-cohorts"
	snapshot := api.InsightSavedAccountCohortRequest{
		Name: "Checkout help",
		Source: api.InsightDropOffCohortSource{
			Funnel: req.Funnel, FunnelName: "Checkout", Step: req.Step, Event: req.AccountsFor,
		},
	}
	res = e.Do(t, http.MethodPost, cohortsPath, snapshot, nil)
	var saved api.InsightSavedAccountCohort
	if err := json.Unmarshal(res.Body.Bytes(), &saved); res.Code != http.StatusCreated || err != nil ||
		saved.ID == "" || saved.Accounts != 1 || saved.CapturedAt.IsZero() || saved.Source.FunnelName != "Checkout" {
		t.Fatalf("save cohort = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodGet, cohortsPath, nil, nil)
	var list api.InsightSavedAccountCohortList
	if err := json.Unmarshal(res.Body.Bytes(), &list); res.Code != http.StatusOK || err != nil ||
		len(list.Cohorts) != 1 || list.Cohorts[0].ID != saved.ID || list.Cohorts[0].Source.Event == nil ||
		*list.Cohorts[0].Source.Event != "opened_help" {
		t.Fatalf("list saved cohorts = %d %s", res.Code, res.Body.String())
	}
}

func TestRetentionComparisonHTTPReturnsScopedCounts(t *testing.T) {
	e, _, helpCustomer := flagEventsRuntime(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	ctx := context.Background()
	store, accountID := *e.Store(), (*e.Acct()).ID
	project, err := store.ProjectBySlug(ctx, accountID, "flags-events")
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.ProjectEnvironmentBySlug(ctx, accountID, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := store.CreatePlatformTenant(ctx, accountID, "silent", "Silent account", 100)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	first := now.Truncate(24*time.Hour).AddDate(0, 0, -3).Add(time.Hour)
	// Seed historical analytics so the return period has already closed.
	ingested, err := store.IngestFlagEvents(ctx, state.FlagEventIngest{
		Scope: state.FeatureFlagScope{AccountID: accountID, ProjectID: project.ID, EnvironmentID: env.ID},
		Quota: 100, MaxNames: 10, Now: now, Analytics: true,
		Events: []state.FlagConversionEvent{
			{Name: "checkout", CustomerID: helpCustomer, At: first},
			{Name: "checkout", CustomerID: other.ID, At: first},
			{Name: "opened_help", CustomerID: helpCustomer, At: first.Add(30 * time.Minute)},
			{Name: "paid", CustomerID: helpCustomer, At: first.Add(24 * time.Hour)},
		},
	})
	if err != nil || ingested.Accepted != 4 {
		t.Fatalf("seed analytics = %+v, %v", ingested, err)
	}
	from := first.Add(-time.Hour)
	root := "/v1/projects/flags-events/environments/production/insights"
	save := func(name, event string) string {
		t.Helper()
		response := e.Do(t, http.MethodPost, root+"/saved-cohorts", api.InsightSavedAccountCohortRequest{
			Name: name,
			Source: api.InsightDropOffCohortSource{
				Funnel: api.InsightFunnelRequest{Steps: []api.InsightStepRequest{{Event: "checkout"}, {Event: "paid"}},
					Window: "1h", From: &from, Until: &now},
				Step: 1, Event: &event,
			},
		}, nil)
		var out api.InsightSavedAccountCohort
		if err := json.Unmarshal(response.Body.Bytes(), &out); response.Code != http.StatusCreated || err != nil || out.Accounts != 1 {
			t.Fatalf("save %s = %d %s", name, response.Code, response.Body.String())
		}
		return out.ID
	}
	primaryID, baselineID := save("Opened help", "opened_help"), save("No follow-up", "")
	retention := api.InsightRetentionRequest{
		Start: api.InsightStepRequest{Event: "checkout"}, Return: api.InsightStepRequest{Event: "paid"},
		CohortID: primaryID, From: &from, Until: &now, Period: "day", Periods: 1,
	}
	res := e.Do(t, http.MethodPost, root+"/retention/compare", api.InsightRetentionComparisonRequest{
		Retention: retention, BaselineCohortID: baselineID,
	}, nil)
	var comparison api.InsightRetentionComparison
	if err := json.Unmarshal(res.Body.Bytes(), &comparison); res.Code != http.StatusOK || err != nil ||
		comparison.Primary.Units != 1 || comparison.Baseline.Units != 1 ||
		len(comparison.Primary.Returned) != 1 || comparison.Primary.Returned[0] != 1 ||
		len(comparison.Baseline.Returned) != 1 || comparison.Baseline.Returned[0] != 0 ||
		!comparison.From.Equal(from) || !comparison.Until.Equal(now) || comparison.AsOf.Before(now) {
		t.Fatalf("comparison = %d %s", res.Code, res.Body.String())
	}
	retention.CohortID = baselineID
	res = e.Do(t, http.MethodPost, root+"/retention/accounts", insights.RetentionAccountsRequest{
		Retention: retention, Period: 1, Outcome: "missed", AsOf: &comparison.AsOf,
	}, nil)
	var page insights.RetentionAccountsPage
	if err := json.Unmarshal(res.Body.Bytes(), &page); res.Code != http.StatusOK || err != nil ||
		page.Eligible != 1 || page.Returned != 0 || len(page.Accounts) != 1 || page.Accounts[0].CustomerID != other.ID {
		t.Fatalf("baseline accounts = %d %s", res.Code, res.Body.String())
	}
}
