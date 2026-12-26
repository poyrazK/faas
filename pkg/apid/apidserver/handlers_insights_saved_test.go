package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261122190000 §1–§3: saved insights follow their platform flag, run
// over their relative range and export the same result as CSV.
func TestSavedInsightsLifecycle(t *testing.T) {
	e, token, customer := flagEventsRuntime(t, api.PlanPro)
	(*e.S()).SeedPlatformFlag(platformflags.SavedInsights, platformflags.FromAccountList(false, false, nil))
	base := "/v1/projects/flags-events/environments/production/insights/saved"
	orders := api.SavedInsightRequest{Key: "orders", Kind: "events", Events: &api.InsightEventsQuery{Event: "order", Measure: "value"}}

	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	if res := e.Do(t, http.MethodPost, base, orders, nil); res.Code != http.StatusForbidden || !strings.Contains(res.Body.String(), "Saved insights") {
		t.Fatalf("create with saved_insights off = %d %s; want 403", res.Code, res.Body.String())
	}
	(*e.S()).EnablePlatformFlagForAll(platformflags.SavedInsights)

	now := time.Now().UTC()
	auth := map[string]string{"Authorization": "Bearer " + token}
	if res := e.Do(t, http.MethodPost, "/v1/runtime/flags/events", api.FlagEventsRequest{Events: []api.FlagEvent{
		{Name: "order", CustomerID: customer, Value: 1200, At: now.Add(-time.Hour)},
		{Name: "order", CustomerID: customer, Value: 300, At: now.Add(-30 * time.Minute)},
	}}, auth); res.Code != http.StatusOK {
		t.Fatalf("ingest = %d %s", res.Code, res.Body.String())
	}

	res := e.Do(t, http.MethodPost, base, orders, nil)
	var created api.SavedInsight
	if err := json.Unmarshal(res.Body.Bytes(), &created); res.Code != http.StatusCreated || err != nil {
		t.Fatalf("create = %d %s", res.Code, res.Body.String())
	}
	if created.Name != "orders" || created.RangeDays != 7 || created.AlertState != "ok" {
		t.Fatalf("created = %+v; want defaults name=key, 7 days, ok", created)
	}
	if res := e.Do(t, http.MethodPost, base, orders, nil); res.Code != http.StatusConflict {
		t.Fatalf("duplicate = %d %s; want 409", res.Code, res.Body.String())
	}

	res = e.Do(t, http.MethodGet, base+"/orders/run", nil, nil)
	var run api.SavedInsightResult
	if err := json.Unmarshal(res.Body.Bytes(), &run); res.Code != http.StatusOK || err != nil {
		t.Fatalf("run = %d %s", res.Code, res.Body.String())
	}
	if run.Value == nil || *run.Value != 1500 || run.Events == nil {
		t.Fatalf("run = %+v; want value 1500 with the series", run)
	}
	res = e.Do(t, http.MethodGet, base+"/orders/run?format=csv", nil, nil)
	if res.Code != http.StatusOK || !strings.HasPrefix(res.Header().Get("Content-Type"), "text/csv") ||
		!strings.HasPrefix(res.Body.String(), "start,breakdown,events,units,value\n") || !strings.Contains(res.Header().Get("Content-Disposition"), "orders.csv") {
		t.Fatalf("csv = %d %v %q", res.Code, res.Header(), res.Body.String())
	}

	// Replace: a 1-day funnel; the path key wins over an empty body key.
	funnel := api.SavedInsightRequest{Kind: "funnel", RangeDays: 1, Funnel: &api.InsightFunnelRequest{
		Steps: []api.InsightStepRequest{{Event: "signup"}, {Event: "order"}}}}
	if res := e.Do(t, http.MethodPut, base+"/orders", funnel, nil); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"kind":"funnel"`) {
		t.Fatalf("replace = %d %s", res.Code, res.Body.String())
	}

	for _, tc := range []struct {
		name string
		req  api.SavedInsightRequest
		want string
	}{
		{"foreign channel", api.SavedInsightRequest{Key: "x", Kind: "events", Events: &api.InsightEventsQuery{Event: "order"}, Digest: "daily",
			ChannelIDs: []string{"6f1c2c55-6a3f-4d7c-9a51-1d0c1f1b8e01"}}, "notification channels"},
		{"from on a funnel", api.SavedInsightRequest{Key: "x", Kind: "funnel", Funnel: &api.InsightFunnelRequest{From: &now,
			Steps: []api.InsightStepRequest{{Event: "a"}, {Event: "b"}}}}, "range_days"},
		{"no query", api.SavedInsightRequest{Key: "x", Kind: "events"}, "exactly one"},
	} {
		if res := e.Do(t, http.MethodPost, base, tc.req, nil); res.Code != http.StatusUnprocessableEntity || !strings.Contains(res.Body.String(), tc.want) {
			t.Errorf("%s = %d %s; want 422 naming %q", tc.name, res.Code, res.Body.String(), tc.want)
		}
	}

	res = e.Do(t, http.MethodGet, base, nil, nil)
	var list api.SavedInsightList
	if err := json.Unmarshal(res.Body.Bytes(), &list); res.Code != http.StatusOK || err != nil || len(list.Insights) != 1 {
		t.Fatalf("list = %d %s", res.Code, res.Body.String())
	}
	if res := e.Do(t, http.MethodDelete, base+"/orders", nil, nil); res.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", res.Code, res.Body.String())
	}
	if res := e.Do(t, http.MethodGet, base+"/orders", nil, nil); res.Code != http.StatusNotFound {
		t.Fatalf("get after delete = %d %s; want 404", res.Code, res.Body.String())
	}
}

func TestSavedFunnelAlertSetup(t *testing.T) {
	e, _, _ := flagEventsRuntime(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	(*e.S()).EnablePlatformFlagForAll(platformflags.SavedInsights)
	store := *e.Store()
	channel, err := store.CreateNotificationChannel(t.Context(), state.NotificationChannel{
		AccountID: e.Acct().ID, Name: "product-team", Kind: "slack", TargetHint: "private slack workspace",
	}, 10)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := store.CreateAccount(t.Context(), "other-alerts@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateNotificationChannel(t.Context(), state.NotificationChannel{
		AccountID: foreign.ID, Name: "foreign-channel", Kind: "slack",
	}, 10); err != nil {
		t.Fatal(err)
	}
	base := "/v1/projects/flags-events/environments/production/insights"
	res := e.Do(t, http.MethodGet, base+"/notification-channels", nil, nil)
	var channels []api.SavedInsightChannel
	if err := json.Unmarshal(res.Body.Bytes(), &channels); err != nil || res.Code != http.StatusOK ||
		len(channels) != 1 || channels[0].ID != channel.ID || strings.Contains(res.Body.String(), "private") {
		t.Fatalf("channels = %d %s", res.Code, res.Body.String())
	}
	request := api.SavedInsightRequest{Kind: "funnel", Key: "activation", RangeDays: 7, Digest: "weekly", ChannelIDs: []string{channel.ID},
		Funnel: &api.InsightFunnelRequest{Window: "24h", Steps: []api.InsightStepRequest{{Event: "signup"}, {Event: "activation"}}}}
	res = e.Do(t, http.MethodPost, base+"/saved", request, nil)
	var created api.SavedInsight
	if err := json.Unmarshal(res.Body.Bytes(), &created); res.Code != http.StatusCreated || err != nil {
		t.Fatalf("create = %d %s", res.Code, res.Body.String())
	}
	path := base + "/saved/activation?expected_updated_at=" + url.QueryEscape(created.UpdatedAt.Format(time.RFC3339Nano))
	request.Alert = &api.SavedInsightAlert{Comparison: "lt", Threshold: 0.25}
	res = e.Do(t, http.MethodPut, path, request, nil)
	var saved api.SavedInsight
	if err := json.Unmarshal(res.Body.Bytes(), &saved); res.Code != http.StatusOK || err != nil ||
		saved.Alert == nil || *saved.Alert != *request.Alert || saved.Digest != request.Digest || saved.Funnel.Window != "24h" {
		t.Fatalf("save alert = %d %s", res.Code, res.Body.String())
	}
	request.Alert = nil
	if res := e.Do(t, http.MethodPut, path, request, nil); res.Code != http.StatusConflict || !strings.Contains(res.Body.String(), "saved_insight_changed") {
		t.Fatalf("stale alert update = %d %s", res.Code, res.Body.String())
	}
	request.Alert = &api.SavedInsightAlert{Comparison: api.SavedInsightAlertPreviousPeriodDrop, Threshold: 0.05, MinEntrants: 100, SegmentProperty: "device"}
	path = base + "/saved/activation?expected_updated_at=" + url.QueryEscape(saved.UpdatedAt.Format(time.RFC3339Nano))
	res = e.Do(t, http.MethodPut, path, request, nil)
	var regression api.SavedInsight
	if err := json.Unmarshal(res.Body.Bytes(), &regression); res.Code != http.StatusOK || err != nil ||
		regression.Alert == nil || *regression.Alert != *request.Alert || regression.Digest != "weekly" {
		t.Fatalf("save regression alert = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodGet, base+"/saved/activation", nil, nil)
	var read api.SavedInsight
	if err := json.Unmarshal(res.Body.Bytes(), &read); res.Code != http.StatusOK || err != nil || read.Alert == nil || *read.Alert != *request.Alert {
		t.Fatalf("read regression alert = %d %s", res.Code, res.Body.String())
	}

	history := base + "/saved/activation/alert-history"
	res = e.Do(t, http.MethodGet, history, nil, nil)
	if res.Code != http.StatusOK || res.Header().Get("Cache-Control") != "no-store" ||
		strings.TrimSpace(res.Body.String()) != `{"entries":[]}` {
		t.Fatalf("empty alert history = %d %s", res.Code, res.Body.String())
	}
	now := time.Now().UTC().Add(48 * time.Hour)
	lease := now.Add(time.Minute)
	claimed, err := store.ClaimDueSavedInsights(t.Context(), now, lease, 1)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim = %+v, %v", claimed, err)
	}
	id := uuid.NewString()
	releaseID := uuid.NewString()
	activationID := uuid.NewString()
	activatedAt := now.Add(-5 * 24 * time.Hour).Truncate(time.Microsecond)
	alert := api.FunnelAlertSnapshot{
		FunnelAlertHistoryEntry: api.FunnelAlertHistoryEntry{ID: id, OccurredAt: now, Transition: api.FunnelAlertFired, Drop: 0.08},
		ReportName:              "Activation", Alert: *request.Alert, Funnel: *request.Funnel,
		Comparison: api.InsightFunnelPeriodComparison{RequestedRangeDays: 1},
		ReleaseTimeline: &api.FunnelAlertReleaseTimeline{
			From: activatedAt.Add(-time.Hour), Until: now,
			Activations: []api.ProjectReleaseActivation{{ID: activationID, ReleaseID: releaseID, RecordedAt: activatedAt}},
		},
	}
	applied, err := store.SettleSavedInsight(t.Context(), state.SavedInsightSettle{
		ID: claimed[0].ID, ClaimedUpdatedAt: claimed[0].UpdatedAt, ClaimedLeaseUntil: &lease,
		Now: now, AlertState: state.SavedInsightFiring, FunnelAlert: &alert,
	})
	if err != nil || !applied {
		t.Fatalf("settle = %v, %v", applied, err)
	}
	res = e.Do(t, http.MethodGet, history+"/"+id, nil, nil)
	var snapshot api.FunnelAlertSnapshot
	if err := json.Unmarshal(res.Body.Bytes(), &snapshot); res.Code != http.StatusOK || err != nil ||
		snapshot.ID != id || snapshot.ReportName != "Activation" || snapshot.Alert.MinEntrants != 100 ||
		snapshot.ReleaseTimeline == nil || len(snapshot.ReleaseTimeline.Activations) != 1 ||
		snapshot.ReleaseTimeline.Activations[0].ReleaseID != releaseID {
		t.Fatalf("alert snapshot = %d %s", res.Code, res.Body.String())
	}
	if _, err := store.SetMFARequired(t.Context(), e.Acct().ID, true); err != nil {
		t.Fatal(err)
	}
	pending := httptest.NewRequest(http.MethodGet, history+"/"+id, nil)
	cookie, err := (*e.S()).IssueDashboardSession(pending, e.Acct().ID, true)
	if err != nil {
		t.Fatal(err)
	}
	pending.AddCookie(&http.Cookie{Name: apidserver.SessionCookie, Value: cookie})
	rec := httptest.NewRecorder()
	(*e.H()).ServeHTTP(rec, pending)
	// Every route refuses an mfa_pending session, so release history never leaks before MFA.
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), api.CodeMFARequired) {
		t.Fatalf("pending MFA alert snapshot = %d %s", rec.Code, rec.Body.String())
	}
	releasePath := history + "/" + id + "/release-comparison/"
	res = e.Do(t, http.MethodGet, releasePath+activationID, nil, nil)
	var comparison api.FunnelReleaseComparisonPreview
	if err := json.Unmarshal(res.Body.Bytes(), &comparison); res.Code != http.StatusOK || err != nil ||
		comparison.Activation.ID != activationID || comparison.SaveToken == "" ||
		!comparison.Comparison.Current.From.Equal(activatedAt) ||
		!comparison.Comparison.Previous.Until.Equal(activatedAt.Add(-24*time.Hour)) {
		t.Fatalf("release comparison = %d %s", res.Code, res.Body.String())
	}
	if res := e.Do(t, http.MethodGet, releasePath+uuid.NewString(), nil, nil); res.Code != http.StatusNotFound {
		t.Fatalf("uncaptured activation = %d %s", res.Code, res.Body.String())
	}
	pendingRelease := httptest.NewRequest(http.MethodGet, releasePath+activationID, nil)
	pendingRelease.AddCookie(&http.Cookie{Name: apidserver.SessionCookie, Value: cookie})
	pendingComparison := httptest.NewRecorder()
	(*e.H()).ServeHTTP(pendingComparison, pendingRelease)
	if pendingComparison.Code != http.StatusForbidden {
		t.Fatalf("pending MFA release comparison = %d %s", pendingComparison.Code, pendingComparison.Body.String())
	}
	if res := e.Do(t, http.MethodGet, history+"?before=invalid", nil, nil); res.Code != http.StatusBadRequest {
		t.Fatalf("invalid cursor = %d %s", res.Code, res.Body.String())
	}
	other := request
	other.Key = "other-funnel"
	if res := e.Do(t, http.MethodPost, base+"/saved", other, nil); res.Code != http.StatusCreated {
		t.Fatalf("create other funnel = %d %s", res.Code, res.Body.String())
	}
	if res := e.Do(t, http.MethodGet, base+"/saved/other-funnel/alert-history/"+id, nil, nil); res.Code != http.StatusNotFound {
		t.Fatalf("alert ID shared across reports = %d %s", res.Code, res.Body.String())
	}
	saveBody := api.SaveFunnelReleaseComparisonRequest{SaveToken: comparison.SaveToken}
	if res := e.Do(t, http.MethodPost, releasePath+activationID,
		api.SaveFunnelReleaseComparisonRequest{SaveToken: "changed." + comparison.SaveToken}, nil); res.Code != http.StatusBadRequest {
		t.Fatalf("modified capture = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodPost, releasePath+activationID, saveBody, nil)
	var review api.AnalyticsReleaseReview
	if err := json.Unmarshal(res.Body.Bytes(), &review); res.Code != http.StatusCreated || err != nil ||
		review.Kind != api.AnalyticsReviewFunnelReleaseComparison || review.ReleaseID != releaseID ||
		!reflect.DeepEqual(review.ReleaseComparison, &comparison.FunnelReleaseComparisonEvidence) {
		t.Fatalf("save exact comparison = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodPost, releasePath+activationID, saveBody, nil)
	var retry api.AnalyticsReleaseReview
	if err := json.Unmarshal(res.Body.Bytes(), &retry); res.Code != http.StatusOK || err != nil || retry.ID != review.ID {
		t.Fatalf("retry save comparison = %d %s", res.Code, res.Body.String())
	}
	if res := e.Do(t, http.MethodDelete, base+"/saved/activation", nil, nil); res.Code != http.StatusNoContent {
		t.Fatalf("delete source funnel = %d %s", res.Code, res.Body.String())
	}
	savedReviewPath := base + "/release-reviews/" + review.ID
	res = e.Do(t, http.MethodGet, savedReviewPath, nil, nil)
	var reopened api.AnalyticsReleaseReview
	if err := json.Unmarshal(res.Body.Bytes(), &reopened); res.Code != http.StatusOK || err != nil ||
		!reflect.DeepEqual(reopened, review) {
		t.Fatalf("reopen saved comparison = %d %s", res.Code, res.Body.String())
	}
	pendingReview := httptest.NewRequest(http.MethodGet, savedReviewPath, nil)
	pendingReview.AddCookie(&http.Cookie{Name: apidserver.SessionCookie, Value: cookie})
	rec = httptest.NewRecorder()
	(*e.H()).ServeHTTP(rec, pendingReview)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("pending MFA saved review = %d %s", rec.Code, rec.Body.String())
	}
}
