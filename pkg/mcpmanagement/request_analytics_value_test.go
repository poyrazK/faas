// adr: 1631
package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

const analyticsConsumer = "7b0c1a52-90f4-4b0e-8d7c-1f2a3b4c5d6e"

func TestRequestAnalyticsCountryAndConsumer(t *testing.T) {
	for _, tc := range []struct {
		name, country, consumer          string
		wantCountry, wantConsumer, scope string
		ignored, bad                     bool
	}{
		{name: "country", country: "de", wantCountry: "DE", scope: "country"},
		{name: "unknown_country", country: "__unknown__", wantCountry: "__unknown__", scope: "country"},
		{name: "consumer", consumer: analyticsConsumer, wantConsumer: analyticsConsumer, scope: "consumer"},
		{name: "anonymous", consumer: "__anonymous__", wantConsumer: "__anonymous__", scope: "consumer"},
		// A server without the filter answers for the whole app.
		{name: "filter_ignored", country: "DE", wantCountry: "DE", ignored: true, bad: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/apps/alpha" {
					_ = json.NewEncoder(w).Encode(api.AppResponse{ID: "app-1", Slug: "alpha"})
					return
				}
				q := r.URL.Query()
				if q.Get("country") != tc.wantCountry || q.Get("consumer_id") != tc.wantConsumer || q.Has("group_by") || q.Get("compare") != "previous" {
					t.Errorf("query = %q", r.URL.RawQuery)
				}
				n := requestAnalyticsFixture()
				if !tc.ignored {
					n.Routes, n.RoutesTruncated, n.UnlistedRequests = nil, false, 3
					n.Country, n.ConsumerID, n.GroupBy = tc.wantCountry, tc.wantConsumer, "country"
					if tc.wantConsumer != "" {
						n.GroupBy = "consumer_id"
					}
					n.Previous = &api.RequestAnalyticsPreviousPeriod{From: "2026-10-16T09:00:03Z", Until: "2026-10-16T10:00:03Z", Requests: 4}
				}
				_ = json.NewEncoder(w).Encode(n)
			}))
			defer b.Close()
			cs, ctx := connectTestServer(t, b, 0, "2026-07-28")
			out := callTool(t, ctx, cs, "gregale_get_request_analytics", requestAnalyticsArgs{App: "alpha", Since: "1h", Until: analyticsUntil,
				Country: tc.country, ConsumerID: tc.consumer, ComparePrevious: true}, tc.bad)
			if tc.bad {
				return
			}
			encoded, _ := json.Marshal(out)
			var v requestAnalyticsView
			_ = json.Unmarshal(encoded, &v)
			if v.Scope != tc.scope || v.Country != tc.wantCountry || v.ConsumerID != tc.wantConsumer || v.UnlistedRequests != 3 ||
				v.Summary.Requests != 10 || v.Previous == nil || v.Previous.Requests != 4 || len(v.Routes) != 0 {
				t.Fatalf("filtered totals = %s", encoded)
			}
		})
	}
	for _, args := range []requestAnalyticsArgs{
		{Country: "DE", ConsumerID: analyticsConsumer}, {Country: "DE", Status: "5xx"}, {ConsumerID: analyticsConsumer, Status: "404"},
		{Country: "DEU"}, {Country: "1A"}, {ConsumerID: "acct_42"},
	} {
		args.App = "alpha"
		if _, _, err := analyticsSelection(args); err == nil {
			t.Errorf("accepted %+v", args)
		}
	}
}
