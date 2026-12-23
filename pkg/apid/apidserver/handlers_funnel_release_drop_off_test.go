package apidserver_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestFunnelReleaseDropOffHTTPUsesScopedSavedReview(t *testing.T) {
	e, _, customer := flagEventsRuntime(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	(*e.S()).EnablePlatformFlagForAll(platformflags.SavedInsights)
	ctx := t.Context()
	store, accountID := *e.Store(), e.Acct().ID
	project, err := store.ProjectBySlug(ctx, accountID, "flags-events")
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.ProjectEnvironmentBySlug(ctx, accountID, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{
		AccountID: accountID, ProjectID: project.ID, Slug: "staging",
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	activation := api.ProjectReleaseActivation{ID: uuid.NewString(), ReleaseID: uuid.NewString(), RecordedAt: now.Add(-72 * time.Hour)}
	at := activation.RecordedAt
	ingested, err := store.IngestFlagEvents(ctx, state.FlagEventIngest{
		Scope:     state.FeatureFlagScope{AccountID: accountID, ProjectID: project.ID, EnvironmentID: env.ID},
		Analytics: true, Quota: 100, MaxNames: 10, Now: now,
		Events: []state.FlagConversionEvent{
			{CustomerID: customer, Name: "checkout", At: at.Add(-6 * time.Hour)},
			{CustomerID: customer, Name: "help", At: at.Add(-330 * time.Minute)},
			{CustomerID: customer, Name: "checkout", At: at.Add(time.Hour)},
			{CustomerID: customer, Name: "retry_payment", At: at.Add(90 * time.Minute)},
		},
	})
	if err != nil || ingested.Accepted != 4 {
		t.Fatalf("seed events: %+v, %v", ingested, err)
	}
	funnel := api.InsightFunnelRequest{Window: "1h", Steps: []api.InsightStepRequest{{Event: "checkout"}, {Event: "paid"}}}
	evidence, err := insights.CompareSavedFunnelRelease(ctx, store, env.ID, activation,
		api.InsightFunnelPeriodRequest{Funnel: funnel, RangeDays: 1}, 30, now)
	if err != nil {
		t.Fatal(err)
	}
	review := api.AnalyticsReleaseReview{
		AnalyticsReleaseReviewSummary: api.AnalyticsReleaseReviewSummary{
			ID: uuid.NewString(), ReportName: "Checkout", Kind: api.AnalyticsReviewFunnelReleaseComparison,
			ReleaseID: activation.ReleaseID, CreatedAt: now,
		},
		Query: &funnel, ReportKey: "checkout", RequestedFrom: evidence.Comparison.Previous.From,
		ReleaseComparison: &api.FunnelReleaseComparisonEvidence{InsightFunnelReleaseComparison: evidence, EvaluatedAt: now},
	}
	if err := store.SaveFunnelReleaseReview(ctx, env.ID, review); err != nil {
		t.Fatal(err)
	}
	path := "/v1/projects/flags-events/environments/production/insights/release-reviews/" + review.ID + "/funnel/drop-off"
	selectStep := insights.ReleaseFunnelDropOffRequest{Step: 1}
	res := e.Do(t, http.MethodPost, path, selectStep, nil)
	var comparison insights.ReleaseFunnelDropOffComparison
	if err := json.Unmarshal(res.Body.Bytes(), &comparison); err != nil || res.Code != http.StatusOK ||
		comparison.Before.Total != 1 || comparison.After.Total != 1 ||
		len(comparison.Before.Paths) != 1 || len(comparison.After.Paths) != 1 ||
		comparison.Before.Paths[0].Event != "help" || comparison.After.Paths[0].Event != "retry_payment" {
		t.Fatalf("paths = %d %s", res.Code, res.Body.String())
	}
	want := "retry_payment"
	res = e.Do(t, http.MethodPost, path+"/accounts", insights.ReleaseFunnelDropOffAccountsRequest{
		ReleaseFunnelDropOffRequest: selectStep, Period: "after", Event: &want,
	}, nil)
	var page insights.FunnelAccountsPage
	if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil || res.Code != http.StatusOK || page.Total != 1 ||
		len(page.Accounts) != 1 || page.Accounts[0].CustomerID != customer || page.Accounts[0].Name == "" {
		t.Fatalf("path accounts = %d %s", res.Code, res.Body.String())
	}
	foreign := "/v1/projects/flags-events/environments/staging/insights/release-reviews/" + review.ID + "/funnel/drop-off"
	if res := e.Do(t, http.MethodPost, foreign, selectStep, nil); res.Code != http.StatusNotFound {
		t.Fatalf("cross-environment review = %d %s", res.Code, res.Body.String())
	}
	if _, err := store.SetMFARequired(ctx, accountID, true); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{"step":1}`))
	req.Header.Set("Content-Type", "application/json")
	cookie, err := (*e.S()).IssueDashboardSession(req, accountID, true)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: apidserver.SessionCookie, Value: cookie})
	rec := httptest.NewRecorder()
	(*e.H()).ServeHTTP(rec, req)
	apidserver.AssertProblem(t, rec, http.StatusForbidden, api.CodeMFARequired)
}
