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

// --series asks the timeseries endpoint for 5-minute buckets and prints one
// line per bucket; an empty bucket has no latency.
func TestAnalyticsSeries(t *testing.T) {
	main.ResetJSONOut(t)
	var query string
	complete := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/apps/shop/analytics/timeseries" {
			http.NotFound(w, r)
			return
		}
		query = r.URL.RawQuery
		_ = json.NewEncoder(w).Encode(api.RequestAnalyticsTimeseriesResponse{
			Slug: "shop", Since: "3h", From: "2026-12-23T09:00:00Z", Until: "2026-12-23T12:00:00Z", Bucket: "1h", Status: "5xx", TelemetryComplete: &complete,
			Points: []api.RequestAnalyticsTimeseriesPoint{
				{Start: "2026-12-23T09:00:00Z", Requests: 1000, ErrorRequests: 10, ErrorRatePct: 1, P50MS: 12, P95MS: 40, P99MS: 90},
				{Start: "2026-12-23T10:00:00Z"},
				{Start: "2026-12-23T11:00:00Z", Requests: 1, P50MS: 5, P95MS: 5, P99MS: 5},
			},
		})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"analytics", "shop", "--series", "--since", "3h", "--status", "5xx"})
	restore()
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out.String())
	}
	for _, want := range []string{"bucket=5m", "since=3h", "status=5xx"} {
		if !strings.Contains(query, want) {
			t.Fatalf("query = %q, want %s", query, want)
		}
	}
	for _, want := range []string{"Bucket:     1h (UTC)", "Status:     5xx only", "Requests:   1001 ", "Errors:     10 ", "Trend:      █▁▂",
		"2026-12-23 09:00\t1000\t10 (1.00%)\t12ms\t40ms\t90ms", "2026-12-23 10:00\t0\t0\t-\t-\t-"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output lacks %q:\n%s", want, out.String())
		}
	}
	for _, args := range [][]string{{"--by", "status"}, {"--compare"}} {
		query = ""
		if code := main.Run(append([]string{"analytics", "shop", "--series"}, args...)); code != 1 || query != "" {
			t.Fatalf("--series with %v: exit %d, query %q; want a usage error and no request", args, code, query)
		}
	}
}

// --country and --consumer reach both endpoints, leave group_by to the
// server, and a short count says by how much it can be short.
func TestAnalyticsCountryAndConsumerFilters(t *testing.T) {
	main.ResetJSONOut(t)
	var path, query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, query = r.URL.Path, r.URL.RawQuery
		q := r.URL.Query()
		if strings.HasSuffix(path, "/timeseries") {
			_ = json.NewEncoder(w).Encode(api.RequestAnalyticsTimeseriesResponse{Slug: "shop", Bucket: "1h", Country: q.Get("country"), ConsumerID: q.Get("consumer_id")})
			return
		}
		_ = json.NewEncoder(w).Encode(api.RequestAnalyticsResponse{
			Slug: "shop", GroupBy: "country", Country: q.Get("country"), ConsumerID: q.Get("consumer_id"), Requests: 9, UnlistedRequests: 4, Omitted: []string{"sampled_measures"},
			Previous: &api.RequestAnalyticsPreviousPeriod{Requests: 9, UnlistedRequests: 7},
		})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	for _, tc := range []struct {
		args        []string
		path, query string
		want        string
	}{
		{[]string{"--country", "US"}, "/v1/apps/shop/analytics", "country=US&since=24h", "Country:    US only\n  - 4 requests in this window have no country listed"},
		{[]string{"--consumer", "c1"}, "/v1/apps/shop/analytics", "consumer_id=c1&since=24h", "Consumer:   c1 only\n  - 4 requests in this window have no consumer listed"},
		{[]string{"--series", "--country", "US"}, "/v1/apps/shop/analytics/timeseries", "bucket=5m&country=US&since=24h", "Country:    US only"},
	} {
		out, restore := main.CaptureStdout(t)
		code := main.Run(append([]string{"analytics", "shop"}, tc.args...))
		restore()
		if code != 0 || path != tc.path || query != tc.query {
			t.Fatalf("%v: exit %d, request %s?%s, want %s?%s", tc.args, code, path, query, tc.path, tc.query)
		}
		if !strings.HasSuffix(path, "/timeseries") && !strings.Contains(out.String(), "7 requests in the previous window have no ") {
			t.Fatalf("%v: output lacks the previous window's unlisted requests:\n%s", tc.args, out.String())
		}
		if !strings.Contains(out.String(), tc.want) || strings.Contains(out.String(), "Unavailable:") {
			t.Fatalf("%v: output lacks %q:\n%s", tc.args, tc.want, out.String())
		}
	}
	for _, args := range [][]string{{"--country", "US", "--consumer", "c1"}, {"--country", "US", "--by", "route"}, {"--consumer", "c1", "--status", "5xx"}} {
		query = ""
		if code := main.Run(append([]string{"analytics", "shop"}, args...)); code != 1 || query != "" {
			t.Fatalf("%v: exit %d, query %q; want a usage error and no request", args, code, query)
		}
	}
}

// A filtered read hides the detail filters always leave out, never the
// comparison the caller asked for.
func TestAnalyticsFilteredCompareSaysWhenUnavailable(t *testing.T) {
	main.ResetJSONOut(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		_ = json.NewEncoder(w).Encode(api.RequestAnalyticsResponse{
			Slug: "shop", Status: q.Get("status"), Country: q.Get("country"), ConsumerID: q.Get("consumer_id"),
			Omitted: []string{"sampled_measures", "previous_period"},
		})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	for _, filter := range [][]string{{"--country", "US"}, {"--consumer", "c1"}, {"--status", "5xx"}} {
		out, restore := main.CaptureStdout(t)
		code := main.Run(append([]string{"analytics", "shop", "--compare"}, filter...))
		restore()
		if code != 0 || !strings.Contains(out.String(), "Unavailable: previous period\n") {
			t.Fatalf("%v: exit %d, output does not say the comparison is unavailable:\n%s", filter, code, out.String())
		}
	}
}
