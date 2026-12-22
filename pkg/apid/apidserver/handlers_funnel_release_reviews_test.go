package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type reviewTelemetryStore struct {
	MemStore *state.MemStore
	query    state.AnalyticsRequestsQuery
}

func (s *reviewTelemetryStore) AnalyticsRequestsByFlag(_ context.Context, query state.AnalyticsRequestsQuery) ([]state.AnalyticsRequestRow, error) {
	s.query = query
	return []state.AnalyticsRequestRow{{Value: "true", Requests: 10, Errors: 1, Bucket: 2}}, nil
}

func TestFunnelReleaseReviewCapturesPublishedWindow(t *testing.T) {
	e, token, customer := flagEventsRuntime(t, api.PlanPro)
	store := &reviewTelemetryStore{MemStore: *e.Store()}
	*(*e.S()).Store() = statetest.NewMem(store)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	(*e.S()).EnablePlatformFlagForAll(platformflags.SavedInsights)
	base := "/v1/projects/flags-events/environments/production"
	conf := flags.Config{Flags: []flags.Flag{{Key: "checkout", Enabled: true, Default: false}}}
	publish := func(version int64) state.FeatureFlagVersion {
		t.Helper()
		res := e.Do(t, http.MethodPut, base+"/flags", map[string]any{"expected_version": version, "config": conf}, nil)
		var publication state.FeatureFlagVersion
		if err := json.Unmarshal(res.Body.Bytes(), &publication); res.Code != http.StatusOK || err != nil {
			t.Fatalf("publish = %d %s", res.Code, res.Body.String())
		}
		return publication
	}
	publication := publish(0)
	res := e.Do(t, http.MethodPost, "/v1/runtime/flags/events", api.FlagEventsRequest{Events: []api.FlagEvent{
		{Name: "signup", CustomerID: customer, At: publication.CreatedAt.Add(time.Microsecond),
			Flags: map[string]string{"checkout": "true"}},
		{Name: "complete", CustomerID: customer, At: publication.CreatedAt.Add(2 * time.Microsecond)},
	}}, map[string]string{"Authorization": "Bearer " + token})
	if res.Code != http.StatusOK {
		t.Fatalf("ingest = %d %s", res.Code, res.Body.String())
	}
	report := api.SavedInsightRequest{Key: "checkout", Name: "Checkout", Kind: "funnel", RangeDays: 7,
		Funnel: &api.InsightFunnelRequest{By: "property:source", Steps: []api.InsightStepRequest{{Event: "signup"}, {Event: "complete"}}}}
	if res := e.Do(t, http.MethodPost, base+"/insights/saved", report, nil); res.Code != http.StatusCreated {
		t.Fatalf("save funnel = %d %s", res.Code, res.Body.String())
	}

	path := base + "/insights/release-reviews"
	req := api.AnalyticsReleaseReviewRequest{Flag: "checkout", ConfigVersion: publication.Version, ReportKey: report.Key}
	res = e.Do(t, http.MethodPost, path, req, nil)
	var review api.AnalyticsReleaseReview
	if err := json.Unmarshal(res.Body.Bytes(), &review); res.Code != http.StatusCreated || err != nil {
		t.Fatalf("capture = %d %s", res.Code, res.Body.String())
	}
	if review.Query.By != "flag:checkout" || !review.Funnel.From.Equal(publication.CreatedAt) ||
		!review.Requests.From.Equal(review.Funnel.From) || !review.Requests.Until.Equal(review.Funnel.Until) ||
		!review.RequestedFrom.Before(review.Funnel.From) || len(review.Funnel.Steps) != 2 || review.Funnel.Steps[1].Units != 1 {
		t.Fatalf("unexpected captured window or counts: %+v", review)
	}
	// Collapsed telemetry carries the start of its minute.
	if !store.query.From.Equal(publication.CreatedAt.Truncate(time.Minute)) {
		t.Fatalf("telemetry read from %s, want the minute of %s", store.query.From, publication.CreatedAt)
	}
	if store.query.ConfigVersion != publication.Version || store.query.Flag != "checkout" ||
		len(review.Requests.Variants) != 1 || review.Requests.Variants[0].Requests != 10 {
		t.Fatalf("unexpected request evidence for %+v: %+v", store.query, review.Requests)
	}

	if res := e.Do(t, http.MethodDelete, base+"/insights/saved/"+report.Key, nil, nil); res.Code != http.StatusNoContent {
		t.Fatalf("delete original report = %d %s", res.Code, res.Body.String())
	}
	publish(publication.Version)
	if res := e.Do(t, http.MethodPost, path, req, nil); res.Code != http.StatusConflict {
		t.Fatalf("stale version = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodGet, path+"/"+review.ID, nil, nil)
	var reopened api.AnalyticsReleaseReview
	if err := json.Unmarshal(res.Body.Bytes(), &reopened); res.Code != http.StatusOK || err != nil || !reflect.DeepEqual(reopened, review) {
		t.Fatalf("reopen = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodGet, path, nil, nil)
	var list api.AnalyticsReleaseReviewList
	if err := json.Unmarshal(res.Body.Bytes(), &list); res.Code != http.StatusOK || err != nil ||
		len(list.Reviews) != 1 || list.Reviews[0].ID != review.ID {
		t.Fatalf("list = %d %s", res.Code, res.Body.String())
	}
}

func TestRetentionReleaseReviewUsesHistoricalPublicationAndReopensSnapshot(t *testing.T) {
	e, token, customer := flagEventsRuntime(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	(*e.S()).EnablePlatformFlagForAll(platformflags.SavedInsights)
	base := "/v1/projects/flags-events/environments/production"
	publish := func(expected int64, value bool) state.FeatureFlagVersion {
		t.Helper()
		conf := flags.Config{Flags: []flags.Flag{{Key: "checkout", Enabled: true, Default: value}}}
		res := e.Do(t, http.MethodPut, base+"/flags", map[string]any{"expected_version": expected, "config": conf}, nil)
		var publication state.FeatureFlagVersion
		if err := json.Unmarshal(res.Body.Bytes(), &publication); res.Code != http.StatusOK || err != nil {
			t.Fatalf("publish = %d %s", res.Code, res.Body.String())
		}
		return publication
	}
	first := publish(0, false)
	next := publish(first.Version, true)
	auth := map[string]string{"Authorization": "Bearer " + token}
	if res := e.Do(t, http.MethodPost, "/v1/runtime/flags/events", api.FlagEventsRequest{Events: []api.FlagEvent{
		{Name: "signup", CustomerID: customer, At: first.CreatedAt, Flags: map[string]string{"checkout": "false"}},
		{Name: "signup", CustomerID: customer, At: next.CreatedAt, Flags: map[string]string{"checkout": "true"}},
	}}, auth); res.Code != http.StatusOK {
		t.Fatalf("ingest = %d %s", res.Code, res.Body.String())
	}
	report := api.SavedInsightRequest{Key: "repeat-checkout", Name: "Repeat checkout", Kind: "retention", RangeDays: 28,
		Retention: &api.InsightRetentionRequest{Start: api.InsightStepRequest{Event: "signup"},
			Return: api.InsightStepRequest{Event: "checkout"}, Period: "day", Periods: 4}}
	if res := e.Do(t, http.MethodPost, base+"/insights/saved", report, nil); res.Code != http.StatusCreated {
		t.Fatalf("save report = %d %s", res.Code, res.Body.String())
	}
	path := base + "/insights/release-reviews"
	req := api.AnalyticsReleaseReviewRequest{Kind: "retention", Flag: "checkout", ConfigVersion: first.Version, ReportKey: report.Key}
	res := e.Do(t, http.MethodPost, path, req, nil)
	var review api.AnalyticsReleaseReview
	if err := json.Unmarshal(res.Body.Bytes(), &review); res.Code != http.StatusCreated || err != nil || review.Retention == nil {
		t.Fatalf("capture = %d %s", res.Code, res.Body.String())
	}
	retention := review.Retention
	rows := retention.Result.Breakdowns
	if review.ConfigVersion != first.Version || !retention.Result.From.Equal(first.CreatedAt) ||
		!retention.Result.Until.Equal(next.CreatedAt) || retention.Query.Period != "week" ||
		retention.Query.Periods != 1 || len(rows) != 1 || rows[0].Value != "false" ||
		rows[0].Units != 1 || len(rows[0].Eligible) != 0 {
		t.Fatalf("unexpected retention snapshot: %+v", retention)
	}
	if res := e.Do(t, http.MethodPost, path+"/"+review.ID+"/retention/accounts",
		api.RetentionReleaseAccountsRequest{Breakdown: "false", Outcome: "missed"}, nil); res.Code != http.StatusBadRequest {
		t.Fatalf("pending account drill-down = %d %s; want 400", res.Code, res.Body.String())
	}
	if res := e.Do(t, http.MethodDelete, base+"/insights/saved/"+report.Key, nil, nil); res.Code != http.StatusNoContent {
		t.Fatalf("delete source report = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodGet, path+"/"+review.ID, nil, nil)
	var reopened api.AnalyticsReleaseReview
	if err := json.Unmarshal(res.Body.Bytes(), &reopened); res.Code != http.StatusOK || err != nil || !reflect.DeepEqual(reopened, review) {
		t.Fatalf("reopen = %d %s", res.Code, res.Body.String())
	}
}
