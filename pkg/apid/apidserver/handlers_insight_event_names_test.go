package apidserver_test

// adr: 20261231200000

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// A page's visitors can send an event once its name is registered, without
// any event that names a customer.
func TestRegisterInsightEventNames(t *testing.T) {
	e, _, _ := flagEventsRuntime(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	(*e.S()).EnablePlatformFlagForAll(platformflags.AnalyticsAnonymousVisitors)
	browser := createIngestKey(t, e, api.CreateAnalyticsIngestKeyRequest{Name: "web", Kind: "browser", AllowedOrigins: []string{"https://shop.example"}})
	visit := func(name string) int {
		t.Helper()
		res := e.Do(t, http.MethodPost, "/v1/events", api.IngestEventsRequest{Events: []api.IngestEvent{
			{FlagEvent: api.FlagEvent{Name: name, Subject: "anon-1", At: time.Now().UTC(), Properties: map[string]string{"path": "/"}}},
		}}, map[string]string{"Authorization": "Bearer " + browser.Key, "Origin": "https://shop.example"})
		var got api.FlagEventsResponse
		if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil || res.Code != http.StatusOK {
			t.Fatalf("visit = %d %s", res.Code, res.Body)
		}
		return got.Accepted
	}
	register := func(req api.RegisterInsightEventNamesRequest) (int, map[string]any) {
		t.Helper()
		res := e.Do(t, http.MethodPost, analyticsSourcesBase+"/event-names", req, nil)
		var body map[string]any
		_ = json.Unmarshal(res.Body.Bytes(), &body)
		return res.Code, body
	}

	if visit("page_viewed") != 0 {
		t.Fatal("a visitor's event added a name")
	}
	code, body := register(api.RegisterInsightEventNamesRequest{Events: []string{"signup", "page_viewed", "signup"}, Properties: []string{"path"}})
	if names, _ := body["events"].([]any); code != http.StatusOK || !slices.Equal(names, []any{"page_viewed", "signup"}) {
		t.Fatalf("register = %d %v", code, body)
	}
	if visit("page_viewed") != 1 {
		t.Fatal("a visitor's event with a registered name was dropped")
	}
	res := e.Do(t, http.MethodGet, analyticsSourcesBase+"/events?event=page_viewed&unit=subject&by=property:path", nil, nil)
	var series api.InsightEventSeries
	if err := json.Unmarshal(res.Body.Bytes(), &series); err != nil || len(series.Points) != 1 || series.Points[0].Breakdown != "/" {
		t.Fatalf("series = %d %s; want the registered property kept", res.Code, res.Body)
	}

	for name, req := range map[string]api.RegisterInsightEventNamesRequest{
		"empty":        {},
		"bad event":    {Events: []string{"Page Viewed"}},
		"reserved":     {Events: []string{"gregale.request"}},
		"bad property": {Properties: []string{"a-b"}},
	} {
		if code, body := register(req); code != http.StatusUnprocessableEntity {
			t.Errorf("%s = %d %v; want 422", name, code, body)
		}
	}
	// 99 more names do not fit beside the two: none is registered.
	full := api.RegisterInsightEventNamesRequest{}
	for i := range api.FlagEventNamesMaxPerEnvironment - 1 {
		full.Events = append(full.Events, fmt.Sprintf("step_%d", i))
	}
	if code, body := register(full); code != http.StatusConflict || body["code"] != "analytics_event_name_limit" {
		t.Fatalf("past the limit = %d %v", code, body)
	}
	if visit("step_0") != 0 {
		t.Fatal("a refused registration kept a name")
	}
}
