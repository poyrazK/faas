package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// `--app shop --since 7d` parsed as app="--since": the normalizer moved the
// slug behind the flags without knowing --app takes a value.
func TestNormalizeAnalyticsArgsKeepsAppWithItsValue(t *testing.T) {
	for _, tc := range []struct{ in, want []string }{
		{[]string{"--app", "shop", "--since", "7d"}, []string{"--app", "shop", "--since", "7d"}},
		{[]string{"-app", "shop", "-by", "status"}, []string{"-app", "shop", "-by", "status"}},
		{[]string{"--app=shop", "--since", "7d"}, []string{"--app=shop", "--since", "7d"}},
		{[]string{"shop", "--json", "--by", "status"}, []string{"--json", "--by", "status", "shop"}},
	} {
		if got := main.NormalizeAnalyticsArgs(tc.in); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("normalizeAnalyticsArgs(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

// The API groups by consumer_id; the CLI refused it. An empty window that
// was clamped to retention also lost its clamp note.
func TestAnalyticsAppFlagConsumerGroupingAndEmptyClampNote(t *testing.T) {
	main.ResetJSONOut(t)
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/apps/shop/analytics" {
			http.NotFound(w, r)
			return
		}
		query = r.URL.RawQuery
		_ = json.NewEncoder(w).Encode(api.RequestAnalyticsResponse{Slug: "shop", Since: "3d", GroupBy: "consumer_id", WindowClamped: true})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"analytics", "--app", "shop", "--since", "7d", "--by", "consumer_id"})
	restore()
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out.String())
	}
	if !strings.Contains(query, "group_by=consumer_id") || !strings.Contains(query, "since=7d") {
		t.Fatalf("query = %q, want group_by=consumer_id and since=7d", query)
	}
	if !strings.Contains(out.String(), "clamped to plan telemetry retention") {
		t.Fatalf("empty clamped window lost its note:\n%s", out.String())
	}
}

// --status reaches the API as ?status, and a filtered answer names the
// filter instead of listing the detail it leaves out as unavailable.
func TestAnalyticsStatusFilter(t *testing.T) {
	main.ResetJSONOut(t)
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/apps/shop/analytics" {
			http.NotFound(w, r)
			return
		}
		query = r.URL.RawQuery
		_ = json.NewEncoder(w).Encode(api.RequestAnalyticsResponse{
			Slug: "shop", Since: "24h", GroupBy: "route", Status: "5xx", Requests: 13,
			TelemetryGaps: []string{"telemetry_coverage_unknown"},
			Omitted:       []string{"sampled_measures", "dependencies", "compute_cost", "deployment_costs", "route_deployments"},
		})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"analytics", "shop", "--status", "5xx"})
	restore()
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out.String())
	}
	if !strings.Contains(query, "status=5xx") {
		t.Fatalf("query = %q, want status=5xx", query)
	}
	if !strings.Contains(out.String(), "Status:     5xx only") || strings.Contains(out.String(), "Unavailable:") {
		t.Fatalf("filtered output:\n%s", out.String())
	}
	// The reasons belong to the Telemetry line, not to the filter.
	if !strings.Contains(out.String(), "completeness unknown\n  - telemetry_coverage_unknown\nStatus:") {
		t.Fatalf("telemetry reasons are not under the Telemetry line:\n%s", out.String())
	}
}

// --compare asks for ?compare=previous and prints the change per group;
// a group the previous window folded away prints as unknown.
func TestAnalyticsCompareWithPrevious(t *testing.T) {
	main.ResetJSONOut(t)
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/apps/shop/analytics" {
			http.NotFound(w, r)
			return
		}
		query = r.URL.RawQuery
		_ = json.NewEncoder(w).Encode(api.RequestAnalyticsResponse{
			Slug: "shop", Since: "24h", GroupBy: "route", Requests: 150,
			Previous: &api.RequestAnalyticsPreviousPeriod{From: "2026-12-19T15:00:00Z", Until: "2026-12-20T15:30:00Z", Requests: 100, P95MS: 40},
			Groups: []api.RequestAnalyticsGroup{
				{Value: "GET /a", Method: "GET", Requests: 120, Previous: &api.RequestAnalyticsGroupPrevious{Requests: 80, P95MS: 30}},
				{Value: "GET /b", Method: "GET", Requests: 30},
			},
		})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"analytics", "shop", "--compare"})
	restore()
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out.String())
	}
	if !strings.Contains(query, "compare=previous") {
		t.Fatalf("query = %q, want compare=previous", query)
	}
	for _, want := range []string{"Previous:   100 requests (+50.0%)", "vs previous: +50.0% requests", "vs previous: unknown"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output lacks %q:\n%s", want, out.String())
		}
	}
}
