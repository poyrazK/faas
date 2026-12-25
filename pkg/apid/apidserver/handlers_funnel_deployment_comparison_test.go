package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261225220000: a saved funnel compared around an ordinary deploy, saved
// as shown, and opened again as a release review.
func TestFunnelDeploymentComparisonHTTP(t *testing.T) {
	e, _, customer := flagEventsRuntime(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	(*e.S()).EnablePlatformFlagForAll(platformflags.SavedInsights)
	ctx, store, accountID := t.Context(), *e.Store(), e.Acct().ID
	project, err := store.ProjectBySlug(ctx, accountID, "flags-events")
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.ProjectEnvironmentBySlug(ctx, accountID, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	at := now.Add(-72 * time.Hour)
	ingested, err := store.IngestFlagEvents(ctx, state.FlagEventIngest{
		Scope:     state.FeatureFlagScope{AccountID: accountID, ProjectID: project.ID, EnvironmentID: env.ID},
		Analytics: true, Quota: 100, MaxNames: 10, Now: now,
		Events: []state.FlagConversionEvent{
			{CustomerID: customer, Name: "checkout", At: at.Add(-6 * time.Hour)},
			{CustomerID: customer, Name: "paid", At: at.Add(-330 * time.Minute)},
			{CustomerID: customer, Name: "checkout", At: at.Add(time.Hour)},
			{CustomerID: customer, Name: "retry_payment", At: at.Add(90 * time.Minute)},
		},
	})
	if err != nil || ingested.Accepted != 4 {
		t.Fatalf("seed events: %+v, %v", ingested, err)
	}
	change := func(app string, started time.Time) api.DeploymentTrafficChange {
		return api.DeploymentTrafficChange{ID: uuid.NewString(), App: app, DeploymentID: uuid.NewString(), Revision: 7,
			PreviousDeploymentID: uuid.NewString(), PreviousRevision: 6, StartedAt: started}
	}
	web, worker, fresh, old := change("web", at), change("worker", at.Add(2*time.Hour)), change("web", now.Add(-time.Hour)), change("web", now.AddDate(-1, 0, 0))
	mem := store.(interface {
		RecordDeploymentTrafficChange(accountID, projectID, environment string, change api.DeploymentTrafficChange)
	})
	for _, c := range []api.DeploymentTrafficChange{web, worker, fresh, old} {
		mem.RecordDeploymentTrafficChange(accountID, project.ID, "production", c)
	}
	base := "/v1/projects/flags-events/environments/production/insights"
	saved := api.SavedInsightRequest{Key: "checkout", Name: "Checkout", Kind: api.SavedInsightKindFunnel, RangeDays: 1,
		Funnel: &api.InsightFunnelRequest{Window: "1h", Steps: []api.InsightStepRequest{{Event: "checkout"}, {Event: "paid"}}}}
	if res := e.Do(t, http.MethodPost, base+"/saved", saved, nil); res.Code != http.StatusCreated {
		t.Fatalf("save funnel = %d %s", res.Code, res.Body)
	}
	path := base + "/saved/checkout/deployment-comparison/"
	for _, off := range []string{base + "/deployment-changes", path + web.ID} {
		if res := e.Do(t, http.MethodGet, off, nil, nil); res.Code != http.StatusForbidden {
			t.Fatalf("switched off: %s = %d %s", off, res.Code, res.Body)
		}
	}
	(*e.S()).EnablePlatformFlagForAll(platformflags.FunnelDeploymentComparison)

	get := func(target string, want int, out any) {
		t.Helper()
		res := e.Do(t, http.MethodGet, target, nil, nil)
		if res.Code != want {
			t.Fatalf("GET %s = %d %s, want %d", target, res.Code, res.Body, want)
		}
		if out != nil {
			if err := json.Unmarshal(res.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	var list api.DeploymentTrafficChangeList
	get(base+"/deployment-changes", http.StatusOK, &list)
	if len(list.Changes) != 3 || list.Changes[0].ID != fresh.ID || list.Changes[2].ID != web.ID {
		t.Fatalf("deploys = %+v", list.Changes)
	}
	get(base+"/deployment-changes?app=web&deployment="+web.DeploymentID, http.StatusOK, &list)
	if len(list.Changes) != 1 || !reflect.DeepEqual(list.Changes[0], web) {
		t.Fatalf("filtered deploys = %+v", list.Changes)
	}
	get(base+"/deployment-changes?deployment=nope", http.StatusBadRequest, nil)
	get(path+"nope", http.StatusBadRequest, nil)
	get(path+uuid.NewString(), http.StatusNotFound, nil)
	get(base+"/saved/missing/deployment-comparison/"+web.ID, http.StatusNotFound, nil)
	var pending api.FunnelReleaseComparisonPending
	get(path+fresh.ID, http.StatusAccepted, &pending)
	if !pending.ReadyAt.Equal(fresh.StartedAt.Add(25 * time.Hour)) {
		t.Fatalf("ready at %s", pending.ReadyAt)
	}

	var preview api.FunnelDeploymentComparisonPreview
	get(path+web.ID, http.StatusOK, &preview)
	pair := preview.Comparison
	if preview.Change.ID != web.ID || preview.SaveToken == "" || preview.OverlappingRelease != nil ||
		len(preview.OverlappingChanges) != 1 || preview.OverlappingChanges[0].ID != worker.ID ||
		pair.Previous.Steps[1].Units != 1 || pair.Current.Steps[0].Units != 1 || pair.Current.Steps[1].Units != 0 {
		t.Fatalf("comparison = %+v", preview)
	}

	save := api.SaveFunnelReleaseComparisonRequest{SaveToken: preview.SaveToken}
	if res := e.Do(t, http.MethodPost, path+worker.ID, save, nil); res.Code != http.StatusBadRequest {
		t.Fatalf("token for another deploy = %d %s", res.Code, res.Body)
	}
	var review api.AnalyticsReleaseReview
	for i, want := range []int{http.StatusCreated, http.StatusOK} {
		res := e.Do(t, http.MethodPost, path+web.ID, save, nil)
		var got api.AnalyticsReleaseReview
		if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil || res.Code != want {
			t.Fatalf("save %d = %d %s", i, res.Code, res.Body)
		}
		if i == 1 && got.ID != review.ID {
			t.Fatalf("saving again made review %s, not %s", got.ID, review.ID)
		}
		review = got
	}
	if review.Kind != api.AnalyticsReviewFunnelDeploymentComparison || review.App != "web" || review.ChangeID != web.ID ||
		!reflect.DeepEqual(review.DeploymentComparison, &preview.FunnelDeploymentComparisonEvidence) {
		t.Fatalf("saved review = %+v", review)
	}
	reviewPath := base + "/release-reviews/" + review.ID
	res := e.Do(t, http.MethodPost, reviewPath+"/funnel/drop-off", insights.ReleaseFunnelDropOffRequest{Step: 1}, nil)
	var paths insights.ReleaseFunnelDropOffComparison
	if err := json.Unmarshal(res.Body.Bytes(), &paths); err != nil || res.Code != http.StatusOK ||
		len(paths.After.Paths) != 1 || paths.After.Paths[0].Event != "retry_payment" {
		t.Fatalf("drop-off paths = %d %s", res.Code, res.Body)
	}

	// What was deployed stays hidden until MFA, in the list and the review.
	if _, err := store.SetMFARequired(ctx, accountID, true); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{reviewPath, path + web.ID, base + "/deployment-changes"} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		cookie, err := (*e.S()).IssueDashboardSession(req, accountID, true)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(&http.Cookie{Name: apidserver.SessionCookie, Value: cookie})
		rec := httptest.NewRecorder()
		(*e.H()).ServeHTTP(rec, req)
		apidserver.AssertProblem(t, rec, http.StatusForbidden, api.CodeMFARequired)
	}
}
