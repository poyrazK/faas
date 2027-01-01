package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// ADR 20261117084505 §1, §3, §4: with product_analytics on, runtime events
// keep their subject, properties and flag decisions and answer series and
// funnels; invalid analytics fields drop the event; with the flag off the
// insights routes refuse and no raw event is kept.
func TestInsightsFromRuntimeEvents(t *testing.T) {
	e, token, customer := flagEventsRuntime(t, api.PlanPro)
	auth := map[string]string{"Authorization": "Bearer " + token}
	base := "/v1/projects/flags-events/environments/production/insights"
	ingest := func(events []api.FlagEvent) api.FlagEventsResponse {
		t.Helper()
		res := e.Do(t, http.MethodPost, "/v1/runtime/flags/events", api.FlagEventsRequest{Events: events}, auth)
		var out api.FlagEventsResponse
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil || res.Code != http.StatusOK {
			t.Fatalf("ingest = %d %s", res.Code, res.Body.String())
		}
		return out
	}
	now := time.Now().UTC()

	// Off: events still count for experiments, but insights refuse and keep
	// nothing. Product analytics is beta and on by default, so switch it off.
	(*e.S()).SeedPlatformFlag(platformflags.ProductAnalytics, platformflags.Definition{Enabled: true})
	ingest([]api.FlagEvent{{Name: "signup", CustomerID: customer, At: now.Add(-3 * time.Hour)}})
	if res := e.Do(t, http.MethodGet, base+"/events?event=signup", nil, nil); res.Code != http.StatusForbidden {
		t.Fatalf("insights with the flag off = %d %s; want 403", res.Code, res.Body.String())
	}

	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	out := ingest([]api.FlagEvent{
		{Name: "signup", CustomerID: customer, At: now.Add(-2 * time.Hour), Subject: "user-1",
			Properties: map[string]string{"source": "email"}, Flags: map[string]string{"checkout": "new"}},
		{Name: "checkout", CustomerID: customer, At: now.Add(-time.Hour), Subject: "user-1"},
		{Name: "signup", CustomerID: customer, Properties: map[string]string{"Bad Key": "x"}},
		{Name: "signup", CustomerID: customer, Subject: strings.Repeat("s", api.AnalyticsSubjectMaxBytes+1)},
	})
	if out.Accepted != 2 || out.Dropped.Invalid != 2 {
		t.Fatalf("ingest = %+v; want 2 accepted and 2 invalid", out)
	}

	res := e.Do(t, http.MethodGet, base+"/events?event=signup&by=flag:checkout", nil, nil)
	var series api.InsightEventSeries
	if err := json.Unmarshal(res.Body.Bytes(), &series); res.Code != http.StatusOK || err != nil {
		t.Fatalf("series = %d %s", res.Code, res.Body.String())
	}
	var total int64
	for _, p := range series.Points {
		total += p.Events
		if p.Breakdown != "new" {
			t.Fatalf("series points = %+v; want only the event kept since the flag is on, broken down as new", series.Points)
		}
	}
	if total != 1 {
		t.Fatalf("series events = %d; want 1 (the event sent before analytics was on is not kept)", total)
	}

	res = e.Do(t, http.MethodGet, base+"/event-catalog", nil, nil)
	var catalog api.InsightEventCatalog
	if err := json.Unmarshal(res.Body.Bytes(), &catalog); res.Code != http.StatusOK || err != nil {
		t.Fatalf("catalog = %d %s", res.Code, res.Body.String())
	}
	if len(catalog.Events) != 2 || catalog.Events[0].Name != "checkout" || catalog.Events[1].Name != "signup" ||
		!catalog.Events[0].LastSeen.Equal(now.Add(-time.Hour)) || !catalog.Events[1].LastSeen.Equal(now.Add(-2*time.Hour)) {
		t.Fatalf("catalog events = %+v; want latest observed names in descending timestamp order", catalog.Events)
	}
	activityURL := base + "/accounts/" + customer + "/activity?" + (url.Values{
		"from": {now.Add(-4 * time.Hour).Format(time.RFC3339Nano)}, "until": {now.Format(time.RFC3339Nano)}, "event": {"signup"},
	}).Encode()
	res = e.Do(t, http.MethodGet, activityURL, nil, nil)
	var activity api.InsightAccountActivityPage
	if err := json.Unmarshal(res.Body.Bytes(), &activity); err != nil || res.Code != http.StatusOK || res.Header().Get("Cache-Control") != "no-store" ||
		len(activity.Events) != 1 || activity.Events[0].Event != "signup" || activity.Events[0].Properties["source"] != "email" ||
		!activity.Events[0].At.Equal(now.Add(-2*time.Hour)) {
		t.Fatalf("account activity = %d %s", res.Code, res.Body.String())
	}

	res = e.Do(t, http.MethodPost, base+"/funnel", api.InsightFunnelRequest{Unit: "subject", By: "property:source",
		Steps: []api.InsightStepRequest{{Event: "signup"}, {Event: "checkout"}}}, nil)
	var funnel api.InsightFunnel
	if err := json.Unmarshal(res.Body.Bytes(), &funnel); res.Code != http.StatusOK || err != nil {
		t.Fatalf("funnel = %d %s", res.Code, res.Body.String())
	}
	if funnel.Steps[0].Units != 1 || funnel.Steps[1].Units != 1 || len(funnel.Breakdowns) != 1 || funnel.Breakdowns[0].Value != "email" {
		t.Fatalf("funnel = %+v", funnel)
	}
	res = e.Do(t, http.MethodPost, base+"/funnel/accounts", insights.FunnelAccountsRequest{
		Funnel: api.InsightFunnelRequest{Steps: []api.InsightStepRequest{{Event: "signup"}, {Event: "checkout"}}},
		Step:   2, Outcome: "reached",
	}, nil)
	var accounts insights.FunnelAccountsPage
	if err := json.Unmarshal(res.Body.Bytes(), &accounts); res.Code != http.StatusOK || err != nil ||
		accounts.Total != 1 || len(accounts.Accounts) != 1 || accounts.Accounts[0].CustomerID != customer ||
		accounts.Accounts[0].Name == "" || len(accounts.Accounts[0].Events) != 2 || res.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("funnel accounts = %d %s", res.Code, res.Body.String())
	}

	res = e.Do(t, http.MethodPost, base+"/retention", api.InsightRetentionRequest{Start: api.InsightStepRequest{Event: "signup"},
		Return: api.InsightStepRequest{Event: "checkout"}, Period: "week"}, nil)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"period":"week"`) {
		t.Fatalf("retention = %d %s", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodPost, base+"/retention/accounts", insights.RetentionAccountsRequest{
		Retention: api.InsightRetentionRequest{Start: api.InsightStepRequest{Event: "signup"},
			Return: api.InsightStepRequest{Event: "checkout"}, Period: "day"},
		Period: 1, Outcome: "missed",
	}, nil)
	var retentionAccounts insights.RetentionAccountsPage
	if err := json.Unmarshal(res.Body.Bytes(), &retentionAccounts); res.Code != http.StatusOK || err != nil ||
		retentionAccounts.Eligible != 0 || len(retentionAccounts.Accounts) != 0 || res.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("pending retention accounts = %d %s", res.Code, res.Body.String())
	}

	for _, tc := range []struct {
		method, path string
		body         any
		want         string
	}{
		{http.MethodGet, base + "/events?event=Bad%20Name", nil, "event"},
		{http.MethodGet, base + "/events?event=signup&by=country", nil, "by is"},
		{http.MethodPost, base + "/funnel", api.InsightFunnelRequest{Steps: []api.InsightStepRequest{{Event: "signup"}}}, "steps"},
		{http.MethodPost, base + "/funnel", api.InsightFunnelRequest{Window: "1m", Steps: []api.InsightStepRequest{{Event: "a"}, {Event: "b"}}}, "window"},
		{http.MethodPost, base + "/retention", api.InsightRetentionRequest{Start: api.InsightStepRequest{Event: "a"}, Return: api.InsightStepRequest{Event: "b"}, Periods: 99}, "periods"},
	} {
		res := e.Do(t, tc.method, tc.path, tc.body, nil)
		if res.Code != http.StatusUnprocessableEntity || !strings.Contains(res.Body.String(), tc.want) {
			t.Errorf("%s %s = %d %s; want 422 naming %q", tc.method, tc.path, res.Code, res.Body.String(), tc.want)
		}
	}
}

// ADR-20261210122852 §2: Free has no event quota, so creating what measures
// events (an experiment, an ingest key, a saved insight) is refused up front
// with the 402 plan problem rather than running with nothing to measure.
func TestFreePlanRefusesWhatNeedsEvents(t *testing.T) {
	// "flags off": with product_analytics and saved_insights off, the
	// refusal must still be the 402 plan problem, not the platform flag's
	// 403. "route gate": with the production gate and the catalog defaults
	// (amendment 4), Free reaches the handlers instead of a 404.
	for name, run := range map[string]struct {
		on, off []string
		gate    bool
	}{
		"all flags on": {on: []string{platformflags.ProductAnalytics, platformflags.SavedInsights}},
		"flags off":    {off: []string{platformflags.ProductAnalytics, platformflags.SavedInsights}},
		"route gate":   {gate: true},
	} {
		t.Run(name, func(t *testing.T) {
			e, _, _ := flagEventsRuntime(t, api.PlanFree)
			srv := *e.S()
			for _, f := range run.on {
				srv.EnablePlatformFlagForAll(f)
			}
			for _, f := range run.off {
				srv.SeedPlatformFlag(f, platformflags.Definition{Enabled: true})
			}
			if run.gate {
				if err := srv.InstallCapabilityGate(); err != nil {
					t.Fatal(err)
				}
			}
			base := "/v1/projects/flags-events/environments/production"
			for _, tc := range []struct {
				path string
				body any
			}{
				{"/experiments", api.FlagExperimentCreateRequest{Key: "exp", Flag: "checkout", RuleID: "r1", Control: "a", MetricEvent: "order"}},
				{"/insights/keys", api.CreateAnalyticsIngestKeyRequest{Name: "backend", Kind: "server"}},
				{"/insights/saved", map[string]any{"name": "orders", "kind": "events", "query": map[string]any{"event": "order"}}},
			} {
				res := e.Do(t, http.MethodPost, base+tc.path, tc.body, nil)
				if res.Code != http.StatusPaymentRequired || !strings.Contains(res.Body.String(), api.CodePlanFeatureGated) ||
					!strings.Contains(res.Body.String(), "/docs/flags#limits") {
					t.Errorf("free POST %s = %d %s; want 402 %s with the flags docs", tc.path, res.Code, res.Body.String(), api.CodePlanFeatureGated)
				}
			}
		})
	}
}

// ADR 20261117084505 §2: Free keeps no analytics events, so its queries are
// refused as invalid rather than answered empty.
func TestInsightsFreePlanHasNoRetention(t *testing.T) {
	e, _, _ := flagEventsRuntime(t, api.PlanFree)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	res := e.Do(t, http.MethodGet, "/v1/projects/flags-events/environments/production/insights/events?event=signup", nil, nil)
	if res.Code != http.StatusUnprocessableEntity || !strings.Contains(res.Body.String(), "keeps no events") {
		t.Fatalf("free insights = %d %s; want 422", res.Code, res.Body.String())
	}
	res = e.Do(t, http.MethodGet, "/v1/projects/flags-events/environments/production/insights/event-catalog", nil, nil)
	if res.Code != http.StatusPaymentRequired || !strings.Contains(res.Body.String(), api.CodePlanFeatureGated) {
		t.Fatalf("free catalog = %d %s; want 402", res.Code, res.Body.String())
	}
}

// ADR-20261210122852 amendment 5: with free_product_analytics on, Free sends
// events within its quota and queries them; what needs request telemetry or
// more storage stays on paid plans.
func TestFreeProductAnalytics(t *testing.T) {
	e, token, customer := flagEventsRuntime(t, api.PlanFree)
	for _, f := range []string{platformflags.ProductAnalytics, platformflags.SavedInsights, platformflags.FreeProductAnalytics} {
		(*e.S()).EnablePlatformFlagForAll(f)
	}
	sent := e.Do(t, http.MethodPost, "/v1/runtime/flags/events", api.FlagEventsRequest{Events: []api.FlagEvent{{Name: "signup", CustomerID: customer}}},
		map[string]string{"Authorization": "Bearer " + token})
	var out api.FlagEventsResponse
	if err := json.Unmarshal(sent.Body.Bytes(), &out); err != nil || sent.Code != http.StatusOK || out.Accepted != 1 || out.Month.Limit != 10_000 {
		t.Fatalf("free ingest = %d %s; want one event accepted of 10000", sent.Code, sent.Body.String())
	}
	base := "/v1/projects/flags-events/environments/production"
	for _, tc := range []struct {
		method, path string
		body         any
		want         int
		code         string
	}{
		{http.MethodGet, "/insights/events?event=signup", nil, http.StatusOK, ""},
		{http.MethodGet, "/insights/event-catalog", nil, http.StatusOK, ""},
		{http.MethodPost, "/insights/keys", api.CreateAnalyticsIngestKeyRequest{Name: "backend", Kind: "server"}, http.StatusCreated, ""},
		{http.MethodPost, "/insights/saved", api.SavedInsightRequest{Key: "signups", Kind: "events", Events: &api.InsightEventsQuery{Event: "signup"}}, http.StatusCreated, ""},
		{http.MethodPost, "/insights/saved", api.SavedInsightRequest{Key: "returns", Kind: "retention", Retention: &api.InsightRetentionRequest{
			Start: api.InsightStepRequest{Event: "signup"}, Return: api.InsightStepRequest{Event: "signup"}}}, http.StatusCreated, ""},
		{http.MethodGet, "/insights/saved/returns/run", nil, http.StatusOK, ""},
		{http.MethodPost, "/experiments", api.FlagExperimentCreateRequest{Key: "exp", Flag: "checkout", RuleID: "r1", Control: "a", MetricEvent: "order"}, http.StatusPaymentRequired, "advanced analytics"},
		{http.MethodPost, "/cohorts", api.InsightCohortRequest{Key: "active", Kind: "did", Event: "signup", WithinDays: 7}, http.StatusPaymentRequired, "advanced analytics"},
		{http.MethodGet, "/insights/export", nil, http.StatusPaymentRequired, "advanced analytics"},
	} {
		res := e.Do(t, tc.method, base+tc.path, tc.body, nil)
		if res.Code != tc.want || !strings.Contains(res.Body.String(), tc.code) {
			t.Errorf("free %s %s = %d %s; want %d %s", tc.method, tc.path, res.Code, res.Body.String(), tc.want, tc.code)
		}
	}
}
