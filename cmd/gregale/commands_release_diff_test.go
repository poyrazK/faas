package main_test

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestReleaseDiffListsActivationHistory(t *testing.T) {
	const target = "00000000-0000-4000-8000-000000000042"
	const id = "00000000-0000-4000-8000-000000000092"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/deployments/"+target+"/diff/activations" || r.URL.Query().Get("limit") != "1" ||
			r.URL.Query().Get("after") != "next-page" {
			t.Errorf("unexpected history request: %s", r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(api.ReleaseDiffActivationPage{
			Target: api.ReleaseDiffActivationSide{DeploymentID: target, Revision: 42},
			Items: []api.ReleaseDiffActivationItem{{
				Activation:     api.ReleaseDiffProjectActivation{ID: id, ReleaseID: id, Environment: "production"},
				Baseline:       &api.ReleaseDiffActivationSide{DeploymentID: id, Revision: 39},
				BaselineStatus: api.ReleaseDiffActivationBaselineAvailable, Reactivation: true,
			}},
			NextAfter: "another-page",
		})
	}))
	defer server.Close()
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "fp_live_test")
	stdout, stderr, restore := main.SwapIO(t)
	defer restore()
	args := []string{"release", "diff", target, "--activation", "list", "--limit", "1", "--after", "next-page"}
	if code := main.Run(append(args, "--json")); code != 0 {
		t.Fatalf("history exit %d: %s", code, stderr())
	}
	var page api.ReleaseDiffActivationPage
	if err := json.Unmarshal(stdout.Bytes(), &page); err != nil || page.NextAfter != "another-page" ||
		len(page.Items) != 1 || page.Items[0].Activation.ID != id {
		t.Fatalf("activation history missing in JSON: %s (%v)", stdout, err)
	}
	stdout.Reset()
	if code := main.Run(args); code != 0 || !strings.Contains(stdout.String(), "Reactivation · v39 → v42") ||
		!strings.Contains(stdout.String(), "Next page --after another-page") {
		t.Fatalf("history exit %d, stdout %s, stderr %s", code, stdout, stderr())
	}
}

func TestReleaseDiffShowsRetainedActivationEvidence(t *testing.T) {
	const target = "00000000-0000-4000-8000-000000000042"
	const prior = "00000000-0000-4000-8000-000000000039"
	const activation = "00000000-0000-4000-8000-000000000099"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/deployments/"+target+"/diff" || r.URL.Query().Get("activation") != activation {
			t.Errorf("unexpected retained comparison request: %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(api.ReleaseDiff{
			App: "shop", To: api.ReleaseDiffSide{DeploymentID: target, Revision: 42},
			Baseline: &api.ReleaseDiffBaseline{Source: api.ReleaseDiffRecordedAtProjectActivation},
			RetainedBaseline: &api.ReleaseDiffRetainedBaseline{
				Release:       api.ReleaseDiffSide{DeploymentID: prior, Revision: 39},
				RuntimeFields: []string{"port"}, UnavailableSections: []string{"dependencies", "api_contract"},
			},
			Summary: "1 runtime setting", Config: api.ReleaseDiffConfig{Known: true},
			Runtime: []api.ReleaseDiffField{{Field: "port", From: "8000", To: "8001"}},
		})
	}))
	defer server.Close()
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "fp_live_test")
	stdout, stderr, restore := main.SwapIO(t)
	defer restore()
	args := []string{"release", "diff", target, "--activation", activation, "--rollback-impact"}
	if code := main.Run(args); code != 0 {
		t.Fatalf("retained diff exit %d: %s", code, stderr())
	}
	for _, line := range []string{"v39", "Showing retained evidence", "Evidence unavailable for packages, API contract",
		"Setting port: 8000 → 8001", "Choose an available rollback target"} {
		if !strings.Contains(stdout.String(), line) {
			t.Errorf("retained diff lacks %q: %s", line, stdout)
		}
	}
	stdout.Reset()
	if code := main.Run(append(args, "--json")); code != 0 {
		t.Fatalf("retained diff JSON exit %d: %s", code, stderr())
	}
	var diff api.ReleaseDiff
	if err := json.Unmarshal(stdout.Bytes(), &diff); err != nil || diff.From != nil ||
		diff.RetainedBaseline == nil || diff.RetainedBaseline.Release.DeploymentID != prior {
		t.Fatalf("retained baseline missing in JSON: %s (%v)", stdout, err)
	}
}

func TestReleaseDiffSelectsProjectActivation(t *testing.T) {
	const deployment = "00000000-0000-4000-8000-000000000042"
	const baseline = "00000000-0000-4000-8000-000000000039"
	const activation = "00000000-0000-4000-8000-000000000099"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/deployments/"+deployment+"/diff" || r.URL.Query().Get("activation") != activation || r.URL.Query().Has("against") {
			t.Errorf("unexpected comparison request: %s", r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(api.ReleaseDiff{
			App: "shop", From: &api.ReleaseDiffSide{DeploymentID: baseline}, To: api.ReleaseDiffSide{DeploymentID: deployment},
			Baseline: &api.ReleaseDiffBaseline{Source: api.ReleaseDiffRecordedAtProjectActivation,
				ProjectActivation: &api.ReleaseDiffProjectActivation{ID: activation, ReleaseID: activation, Environment: "production"}},
		})
	}))
	defer server.Close()
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "fp_live_test")
	stdout, stderr, restore := main.SwapIO(t)
	defer restore()
	if code := main.Run([]string{"release", "diff", deployment, "--activation", activation, "--json"}); code != 0 {
		t.Fatalf("diff exit %d: %s", code, stderr())
	}
	var out api.ReleaseDiff
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil || out.Baseline == nil ||
		out.Baseline.ProjectActivation == nil || out.Baseline.ProjectActivation.ID != activation {
		t.Fatalf("project activation missing from JSON: %s, %v", stdout, err)
	}
}

func TestReleaseDiffFeatureFlagCommand(t *testing.T) {
	const target = "00000000-0000-4000-8000-000000000042"
	const baseline = "00000000-0000-4000-8000-000000000041"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/deployments/"+target+"/diff" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		before, after := false, true
		one, two := int64(1), int64(2)
		_ = json.NewEncoder(w).Encode(api.ReleaseDiff{
			App: "shop", From: &api.ReleaseDiffSide{DeploymentID: baseline}, To: api.ReleaseDiffSide{DeploymentID: target},
			FeatureFlags: &api.ReleaseDiffFeatureFlags{
				Status: api.ReleaseDiffFeatureFlagsComplete, ChangeCount: 1,
				Baseline: api.ReleaseDiffFeatureFlagEvidence{Version: &one},
				Target:   api.ReleaseDiffFeatureFlagEvidence{Version: &two},
				Changes: []api.ReleaseDiffFeatureFlagChange{{
					Key: "new_checkout", Change: api.ReleaseDiffChanged,
					Before:   &api.ReleaseDiffFeatureFlag{Type: "boolean", BooleanDefault: &before},
					After:    &api.ReleaseDiffFeatureFlag{Type: "boolean", BooleanDefault: &after},
					Rollouts: []api.ReleaseDiffFlagRollout{{BaselineRule: 1, TargetRule: 1, BaselineBasisPoints: 1000, TargetBasisPoints: 5000}},
				}},
			},
		})
	}))
	defer server.Close()
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "fp_live_test")
	stdout, stderr, restore := main.SwapIO(t)
	defer restore()
	args := []string{"release", "diff", target}
	if code := main.Run(append(args, "--json")); code != 0 {
		t.Fatalf("diff exit %d: %s", code, stderr())
	}
	var diff api.ReleaseDiff
	if err := json.Unmarshal(stdout.Bytes(), &diff); err != nil || diff.FeatureFlags == nil ||
		len(diff.FeatureFlags.Changes) != 1 || diff.FeatureFlags.Changes[0].Before == nil || diff.FeatureFlags.Changes[0].Before.BooleanDefault == nil ||
		*diff.FeatureFlags.Changes[0].Before.BooleanDefault {
		t.Fatalf("missing feature flags or false default: %s, %v", stdout, err)
	}
	stdout.Reset()
	if code := main.Run(args); code != 0 || !strings.Contains(stdout.String(), "new_checkout · changed · default false → true") ||
		!strings.Contains(stdout.String(), "rule 1 rollout 10% → 50%") {
		t.Fatalf("diff exit %d, stdout %s, stderr %s", code, stdout, stderr())
	}
}

func TestReleaseDiffPerformanceCommand(t *testing.T) {
	const baseline = "00000000-0000-4000-8000-000000000041"
	const target = "00000000-0000-4000-8000-000000000042"
	const windowStart = "2026-11-21T10:00:00Z"
	const windowEnd = "2026-11-21T10:30:00Z"
	var comparisons atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/deployments/"+target+"/diff":
			before, after := 2.0, 1.0
			_ = json.NewEncoder(w).Encode(api.ReleaseDiff{App: "shop", To: api.ReleaseDiffSide{DeploymentID: target, Revision: 42},
				From: &api.ReleaseDiffSide{DeploymentID: baseline, Revision: 41},
				RoutePolicy: &api.ReleaseDiffRoutePolicy{
					Status: api.ReleaseDiffRoutePolicyComplete, ChangeCount: 1,
					Changes: []api.ReleaseDiffRoutePolicyChange{{
						RuleID: "throttle-1", Change: api.ReleaseDiffChanged, ChangedFields: []string{"action"},
						Before: &api.ReleaseDiffRouteRule{Kind: "throttle", MatchPath: "/checkout", MatchMethods: []string{"POST"}, RequestsPerSecond: &before},
						After:  &api.ReleaseDiffRouteRule{Kind: "throttle", MatchPath: "/checkout", MatchMethods: []string{"POST"}, RequestsPerSecond: &after},
					}},
				},
				APIContract: &api.ReleaseDiffAPIContract{
					Status: api.ReleaseDiffContractPartial, RequestStatus: api.ReleaseDiffContractComplete,
					BreakingCount: 1, AdditionCount: 1, UnknownCount: 1,
					Breaking: []api.ReleaseDiffContractFinding{
						{Kind: "parameter_required", Method: "POST", Path: "/orders", Location: "/parameters/query/currency/required", Before: false, After: true},
					},
					Additions: []api.ReleaseDiffContractFinding{
						{Kind: "response_schema_narrowed", Method: "GET", Path: "/totals", ResponseStatus: "200", MediaType: "application/json", Location: "properties.count"},
					},
					Unknowns: []api.ReleaseDiffContractFinding{
						{Kind: "unsupported_schema_change", Method: "GET", Path: "/orders", ResponseStatus: "200", MediaType: "application/json", Location: "additionalProperties"},
					},
				}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/apps/shop/debug/compare":
			comparisons.Add(1)
			var request api.DebugCompareRequest
			want := api.DebugCompareRequest{Source: baseline, Mirror: target, Since: "1h", Until: windowEnd}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("unexpected performance request %+v (%v)", request, err)
			}
			if request.TraceBreakdown {
				want.Route, want.TraceBreakdown = "/checkout", true
			}
			if request != want {
				t.Errorf("performance request = %+v, want %+v", request, want)
			}
			clamped := true
			zero, two, twentyFour := int64(0), int64(2), int64(24)
			response := api.DebugCompareResponse{
				Source: baseline, Mirror: target, WindowStart: windowStart, WindowEnd: windowEnd, RetentionClamped: &clamped,
				ServerErrorMinRequests: 20,
				SlowRequestThresholdMS: 1000,
				Routes: []api.DebugCompareRouteStats{
					{Route: "/checkout", SourceP95: 330, SourceN: 2000, SourceServerErrors: &two, SourceSlowRequests: &zero, MirrorP95: 180, MirrorN: 1200, MirrorServerErrors: &twentyFour, MirrorSlowRequests: &twentyFour},
					{Route: "/refunds", MirrorP95: 92, MirrorN: 10, MirrorServerErrors: &zero, MirrorSlowRequests: &zero},
					{Route: "/fast", SourceP95: 0, SourceN: 7, SourceServerErrors: &two, MirrorP95: 4, MirrorN: 5, MirrorServerErrors: &zero, MirrorSlowRequests: &twentyFour},
					{Route: "__route_other__", SourceP95: 20, SourceN: 200, MirrorP95: 800, MirrorN: 200},
					{Route: "GET __route_other__", SourceP95: 20, SourceN: 200, MirrorP95: 800, MirrorN: 200},
				},
			}
			if request.TraceBreakdown {
				response.RouteFilter = request.Route
				response.Routes = response.Routes[:1]
				response.TraceBreakdown = &api.DebugCompareTraceBreakdown{
					Route: request.Route, SlowRequestThresholdMS: 1000, SampleLimit: 20,
					Target:   api.DebugCompareTraceCoverage{RetainedSlowRequests: 24, InspectedRequests: 20, UsableTraces: 12, SampleTruncated: true},
					Patterns: []api.DebugCompareTracePattern{{Kind: "postgresql", Target: api.DebugCompareTraceOccurrences{Traces: 8, ExampleRequestID: target}}},
				}
			}
			_ = json.NewEncoder(w).Encode(response)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "fp_live_test")
	stdout, stderr, restore := main.SwapIO(t)
	defer restore()
	if code := main.Run([]string{"release", "diff", target, "--json"}); code != 0 ||
		comparisons.Load() != 0 || strings.Contains(stdout.String(), "performance_impact") {
		t.Fatalf("default diff exit %d, stdout %s, stderr %s", code, stdout, stderr())
	}
	var plain api.ReleaseDiff
	if err := json.Unmarshal(stdout.Bytes(), &plain); err != nil || plain.APIContract == nil || len(plain.APIContract.Breaking) != 1 ||
		plain.APIContract.Breaking[0].Before != false || plain.APIContract.Breaking[0].After != true {
		t.Fatalf("contract evidence missing from JSON: %s, %v", stdout, err)
	}
	if plain.RoutePolicy == nil || len(plain.RoutePolicy.Changes) != 1 || plain.RoutePolicy.Changes[0].After == nil ||
		plain.RoutePolicy.Changes[0].After.RequestsPerSecond == nil || *plain.RoutePolicy.Changes[0].After.RequestsPerSecond != 1 {
		t.Fatalf("gateway policy evidence missing from JSON: %s", stdout)
	}

	stdout.Reset()
	args := []string{"release", "diff", target, "--performance-impact", "--since", "1h", "--until", windowEnd}
	if code := main.Run(args); code != 0 {
		t.Fatalf("performance diff exit %d: %s", code, stderr())
	}
	for _, want := range []string{"Performance impact (v41 → v42)", windowStart, windowEnd,
		"330 ms p95 (2000 requests) → 180 ms p95 (1200 requests) · -150 ms p95",
		"5xx 2/2000 (0.10%) → 24/1200 (2.00%) · +1.90 pp", "5xx — → 0/10 (0.00%)",
		"Slow (≥1000 ms) 0/2000 (0.00%) → 24/1200 (2.00%)", "Slow (≥1000 ms) — → 0/10 (0.00%)",
		"Low 5xx samples (need 20 requests per release)", "Missing baseline samples", "Plan retention shortened this window",
		"Breaking POST /orders · parameter required · /parameters/query/currency/required · false → true",
		"Compatible addition GET /totals · response schema narrowed · HTTP 200 · application/json · properties.count",
		"Unclassified GET /orders · unsupported schema change · HTTP 200 · application/json · additionalProperties",
		"changed throttle · POST /checkout · action · 2 → 1 requests/sec"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("performance output lacks %q: %s", want, stdout)
		}
	}

	stdout.Reset()
	code := main.Run(append(args, "--json"))
	var result struct {
		Performance struct {
			Status                 string `json:"status"`
			BaselineDeploymentID   string `json:"baseline_deployment_id"`
			TargetDeploymentID     string `json:"target_deployment_id"`
			WindowStart            string `json:"window_start"`
			WindowEnd              string `json:"window_end"`
			RetentionClamped       bool   `json:"retention_clamped"`
			ServerErrorMinRequests int64  `json:"server_error_min_requests"`
			SlowRequestThresholdMS int    `json:"slow_request_threshold_ms"`
			Routes                 []struct {
				Route               string   `json:"route"`
				Evidence            string   `json:"evidence"`
				P95Delta            *int     `json:"p95_delta_ms"`
				ServerErrorEvidence string   `json:"server_error_evidence"`
				ServerErrorDelta    *float64 `json:"server_error_rate_delta_pp"`
				Baseline            struct {
					Count        int64    `json:"count"`
					P95MS        *int     `json:"p95_ms"`
					ServerErrors *int64   `json:"server_errors"`
					Rate         *float64 `json:"server_error_rate_percent"`
					SlowRequests *int64   `json:"slow_requests"`
					SlowRate     *float64 `json:"slow_request_rate_percent"`
				} `json:"baseline"`
				Target struct {
					Count        int64    `json:"count"`
					ServerErrors *int64   `json:"server_errors"`
					Rate         *float64 `json:"server_error_rate_percent"`
					SlowRequests *int64   `json:"slow_requests"`
					SlowRate     *float64 `json:"slow_request_rate_percent"`
				} `json:"target"`
			} `json:"routes"`
		} `json:"performance_impact"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &result); code != 0 || err != nil {
		t.Fatalf("performance JSON exit %d: %s, %s, %v", code, stdout, stderr(), err)
	}
	impact := result.Performance
	if comparisons.Load() != 2 || impact.Status != "available" || impact.BaselineDeploymentID != baseline ||
		impact.TargetDeploymentID != target || impact.WindowStart != windowStart || impact.WindowEnd != windowEnd ||
		!impact.RetentionClamped || impact.ServerErrorMinRequests != 20 ||
		impact.SlowRequestThresholdMS != 1000 || len(impact.Routes) != 3 {
		t.Fatalf("performance JSON = %s", stdout)
	}
	checkout, refunds, fast := impact.Routes[0], impact.Routes[1], impact.Routes[2]
	if checkout.Evidence != "comparable" || checkout.Baseline.Count != 2000 || checkout.Target.Count != 1200 ||
		checkout.P95Delta == nil || *checkout.P95Delta != -150 || refunds.Route != "/refunds" ||
		refunds.Evidence != "missing_baseline_samples" || refunds.Baseline.P95MS != nil || refunds.P95Delta != nil ||
		fast.Baseline.P95MS == nil || *fast.Baseline.P95MS != 0 {
		t.Fatalf("unexpected latency evidence: %s", stdout)
	}
	if checkout.Baseline.ServerErrors == nil || *checkout.Baseline.ServerErrors != 2 ||
		checkout.Baseline.Rate == nil || *checkout.Baseline.Rate != 0.1 ||
		checkout.Target.ServerErrors == nil || *checkout.Target.ServerErrors != 24 ||
		checkout.Target.Rate == nil || *checkout.Target.Rate != 2 ||
		checkout.ServerErrorDelta == nil || math.Abs(*checkout.ServerErrorDelta-1.9) > 1e-9 ||
		checkout.ServerErrorEvidence != "comparable" ||
		refunds.Baseline.ServerErrors != nil || refunds.Baseline.Rate != nil ||
		refunds.Target.ServerErrors == nil || *refunds.Target.ServerErrors != 0 ||
		refunds.Target.Rate == nil || *refunds.Target.Rate != 0 ||
		refunds.ServerErrorEvidence != "missing_baseline_samples" || refunds.ServerErrorDelta != nil ||
		fast.Baseline.Rate == nil || fast.ServerErrorEvidence != "insufficient_samples" || fast.ServerErrorDelta != nil {
		t.Fatalf("unexpected 5xx evidence: %s", stdout)
	}
	if checkout.Baseline.SlowRequests == nil || *checkout.Baseline.SlowRequests != 0 ||
		checkout.Baseline.SlowRate == nil || *checkout.Baseline.SlowRate != 0 ||
		checkout.Target.SlowRequests == nil || *checkout.Target.SlowRequests != 24 ||
		checkout.Target.SlowRate == nil || *checkout.Target.SlowRate != 2 ||
		refunds.Baseline.SlowRequests != nil || refunds.Baseline.SlowRate != nil ||
		refunds.Target.SlowRequests == nil || *refunds.Target.SlowRequests != 0 ||
		fast.Baseline.SlowRequests != nil || fast.Target.SlowRequests != nil || fast.Target.SlowRate != nil {
		t.Fatalf("unexpected slow-request evidence: %s", stdout)
	}

	stdout.Reset()
	traceArgs := []string{"release", "diff", target, "--until", windowEnd, "--trace-breakdown", "/checkout", "--json"}
	if code := main.Run(traceArgs); code != 0 {
		t.Fatalf("trace diff exit %d: %s", code, stderr())
	}
	var trace struct {
		Performance struct {
			Breakdown *api.DebugCompareTraceBreakdown `json:"trace_breakdown"`
		} `json:"performance_impact"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &trace); err != nil || trace.Performance.Breakdown == nil {
		t.Fatalf("missing trace breakdown: %s (%v)", stdout, err)
	}
	breakdown := trace.Performance.Breakdown
	if comparisons.Load() != 3 || breakdown.Route != "/checkout" || breakdown.Target.UsableTraces != 12 ||
		len(breakdown.Patterns) != 1 || breakdown.Patterns[0].Target.ExampleRequestID != target {
		t.Fatalf("unexpected trace breakdown: %s", stdout)
	}
}

func TestReleaseDiffPerformanceAroundCutover(t *testing.T) {
	const baseline = "00000000-0000-4000-8000-000000000041"
	const target = "00000000-0000-4000-8000-000000000042"
	const cutover = "2026-12-01T14:00:00Z"
	const targetEnd = "2026-12-01T14:30:00Z"
	const activationID = "00000000-0000-4000-8000-000000000043"
	for _, tc := range []struct {
		name               string
		manual, activation bool
	}{
		{name: "recorded handoff"},
		{name: "manual", manual: true},
		{name: "project activation", activation: true},
		{name: "manual project activation", manual: true, activation: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode := "recorded_handoff"
			wantSelection := api.DebugCompareBeforeAfterRequest{}
			wantCutover := cutover
			args := []string{"release", "diff", target, "--around-cutover", "--json"}
			if tc.activation {
				args = append(args, "--activation", activationID)
			}
			if tc.manual {
				mode = "manual"
				wantSelection = api.DebugCompareBeforeAfterRequest{BaselineUntil: cutover, TargetUntil: targetEnd}
				wantCutover = ""
				args = append(args, "--baseline-until", cutover, "--target-until", targetEnd)
			}
			wantWindows := api.DebugCompareBeforeAfter{
				Source: mode, CutoverAt: wantCutover,
				BaselineWindow: api.DebugCompareWindow{Start: "2026-12-01T13:30:00Z", End: cutover, RetentionClamped: true},
				TargetWindow:   api.DebugCompareWindow{Start: cutover, End: targetEnd},
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/v1/deployments/"+target+"/diff":
					diff := api.ReleaseDiff{
						App: "shop", From: &api.ReleaseDiffSide{DeploymentID: baseline, Revision: 41},
						To: api.ReleaseDiffSide{DeploymentID: target, Revision: 42},
					}
					if tc.activation {
						if r.URL.Query().Get("activation") != activationID {
							t.Errorf("wrong selected activation: %q", r.URL.RawQuery)
						}
						diff.Baseline = &api.ReleaseDiffBaseline{
							Source: api.ReleaseDiffRecordedAtProjectActivation, RecordedAt: "2026-12-01T14:15:00Z",
							ProjectActivation: &api.ReleaseDiffProjectActivation{ID: activationID},
						}
					}
					_ = json.NewEncoder(w).Encode(diff)
				case r.Method == http.MethodPost && r.URL.Path == "/v1/apps/shop/debug/compare":
					if tc.activation && !tc.manual {
						t.Error("requested a weighted handoff for a project activation")
					}
					var request api.DebugCompareRequest
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil ||
						request.Source != baseline || request.Mirror != target || request.Since != "30m" ||
						request.Until != "" || request.BeforeAfter == nil || *request.BeforeAfter != wantSelection {
						t.Errorf("unexpected cutover request %+v (%v)", request, err)
					}
					_ = json.NewEncoder(w).Encode(api.DebugCompareResponse{
						Source: baseline, Mirror: target, BeforeAfter: &wantWindows,
						Routes: []api.DebugCompareRouteStats{
							{Route: "/checkout", SourceP95: 180, SourceN: 7600, MirrorP95: 330, MirrorN: 720},
						},
					})
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			t.Setenv("GREGALE_API_URL", server.URL)
			t.Setenv("GREGALE_TOKEN", "fp_live_test")
			stdout, stderr, restore := main.SwapIO(t)
			defer restore()
			code := main.Run(args)
			var result struct {
				Performance struct {
					Problem     *api.Problem                `json:"problem"`
					Status      string                      `json:"status"`
					BeforeAfter api.DebugCompareBeforeAfter `json:"before_after"`
					Routes      []struct {
						P95Delta int `json:"p95_delta_ms"`
					} `json:"routes"`
				} `json:"performance_impact"`
			}
			if err := json.Unmarshal(stdout.Bytes(), &result); code != 0 || err != nil {
				t.Fatalf("performance JSON exit %d: %s, %s, %v", code, stdout, stderr(), err)
			}
			impact := result.Performance
			if tc.activation && !tc.manual {
				if impact.Status != "unavailable" || impact.Problem == nil || impact.Problem.Code != "release_cutover_unavailable" || len(impact.Routes) != 0 {
					t.Fatalf("unexpected automatic cutover for selected activation: %s", stdout)
				}
				return
			}
			if impact.Status != "available" || impact.BeforeAfter != wantWindows ||
				len(impact.Routes) != 1 || impact.Routes[0].P95Delta != 150 {
				t.Fatalf("unexpected cutover evidence: %s", stdout)
			}
		})
	}
}

func TestReleaseDiffPerformanceRolloutStage(t *testing.T) {
	const baseline = "00000000-0000-4000-8000-000000000041"
	const target = "00000000-0000-4000-8000-000000000042"
	const stageID = "00000000-0000-4000-8000-000000000010"
	start := time.Date(2026, 12, 1, 14, 0, 5, 0, time.UTC)
	stage := api.DebugCompareRolloutStage{ID: stageID, Step: 2, TargetTrafficPercent: 10, StartedAt: start}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/deployments/"+target+"/diff":
			_ = json.NewEncoder(w).Encode(api.ReleaseDiff{
				App: "shop", From: &api.ReleaseDiffSide{DeploymentID: baseline, Revision: 41},
				To: api.ReleaseDiffSide{DeploymentID: target, Revision: 42},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/apps/shop/debug/compare":
			var request api.DebugCompareRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil ||
				request.Source != baseline || request.Mirror != target || request.Since != "" ||
				request.Until != "" || request.BeforeAfter != nil || request.RolloutStage == nil {
				t.Errorf("unexpected stage request %+v (%v)", request, err)
				http.Error(w, "unexpected request", http.StatusBadRequest)
				return
			}
			response := api.DebugCompareResponse{
				Source: baseline, Mirror: target,
				RolloutStage: &api.DebugCompareRolloutStageResult{Status: api.DebugRolloutAvailable},
			}
			if request.RolloutStage.List {
				response.RolloutStage.Stages = []api.DebugCompareRolloutStage{stage}
			} else {
				if request.RolloutStage.ID != stageID {
					t.Errorf("stage selection = %+v", request.RolloutStage)
				}
				response.RolloutStage.Stage = &stage
				response.RolloutStage.Window = &api.DebugCompareWindow{
					Start: "2026-12-01T14:01:00Z", End: "2026-12-01T14:30:00Z",
				}
				response.RolloutStage.MinimumRequests = 100
				response.Routes = []api.DebugCompareRouteStats{
					{Route: "/checkout", SourceP95: 180, SourceN: 7600, MirrorP95: 330, MirrorN: 720},
					{Route: "/refunds", SourceP95: 180, SourceN: 7600, MirrorP95: 900, MirrorN: 20},
				}
			}
			_ = json.NewEncoder(w).Encode(response)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "fp_live_test")
	stdout, stderr, restore := main.SwapIO(t)
	defer restore()
	for _, selection := range []string{"list", stageID} {
		stdout.Reset()
		code := main.Run([]string{"release", "diff", target, "--rollout-stage", selection, "--json"})
		var result struct {
			Performance struct {
				Stage  api.DebugCompareRolloutStageResult `json:"rollout_stage"`
				Routes []struct {
					Evidence string `json:"evidence"`
					P95Delta *int   `json:"p95_delta_ms"`
					Target   struct {
						Count int64 `json:"count"`
						P95   *int  `json:"p95_ms"`
					} `json:"target"`
				} `json:"routes"`
			} `json:"performance_impact"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &result); code != 0 || err != nil {
			t.Fatalf("stage diff exit %d: %s, %s, %v", code, stdout, stderr(), err)
		}
		view := result.Performance.Stage
		if selection == "list" {
			if len(view.Stages) != 1 || view.Stages[0].ID != stageID || len(result.Performance.Routes) != 0 {
				t.Fatalf("stage list = %s", stdout)
			}
			continue
		}
		routes := result.Performance.Routes
		if view.Status != api.DebugRolloutAvailable || view.Stage == nil || view.Stage.ID != stageID || view.Window == nil ||
			len(routes) != 2 || routes[0].P95Delta == nil || *routes[0].P95Delta != 150 ||
			routes[1].P95Delta != nil || routes[1].Target.P95 != nil || routes[1].Target.Count != 20 ||
			routes[1].Evidence != "insufficient_samples" {
			t.Fatalf("stage comparison = %s", stdout)
		}
	}
}

// adr: 20261021101117 — `gregale deployment diff` prints one fact per line.
func TestReleaseDiffLines(t *testing.T) {
	d := api.ReleaseDiff{App: "shop", Summary: "new code, 1 config key, 1 package, release command changed",
		From: &api.ReleaseDiffSide{DeploymentID: "d41", Revision: 41}, To: api.ReleaseDiffSide{DeploymentID: "d42", Revision: 42},
		Baseline:     &api.ReleaseDiffBaseline{Source: api.ReleaseDiffRecordedAtFirstTraffic},
		Code:         api.ReleaseDiffCode{Changed: true, FromCommit: strings.Repeat("a", 40), ToCommit: strings.Repeat("b", 40), CompareURL: "https://github.com/acme/shop/compare/a...b"},
		Config:       api.ReleaseDiffConfig{Known: true, Secrets: []api.ReleaseDiffKey{{Key: "TOKEN", Change: api.ReleaseDiffChanged}}},
		Dependencies: api.ReleaseDiffDependencies{Note: "image releases have no build SBOM"},
		Database:     api.ReleaseDiffDatabase{Changed: true, FromReleaseCommand: "node migrate.mjs", ToReleaseCommand: "node migrate.mjs --to 7"},
	}
	out := strings.Join(main.ReleaseDiffLines(d), "\n")
	for _, want := range []string{"shop: v41 (d41) → v42 (d42)", "Summary: new code", "Baseline recorded at first traffic", "Code: aaaaaaaaaaaa → bbbbbbbbbbbb",
		"https://github.com/acme/shop/compare/a...b", "Secret TOKEN changed", "Packages: unknown (image releases have no build SBOM)",
		"Release command: node migrate.mjs → node migrate.mjs --to 7"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
	first := strings.Join(main.ReleaseDiffLines(api.ReleaseDiff{App: "shop", To: api.ReleaseDiffSide{DeploymentID: "d1", Revision: 1}}), "\n")
	if !strings.Contains(first, "first release") {
		t.Fatalf("first release output = %q", first)
	}
}

func TestReleaseDiffLinesReportsTruncatedContract(t *testing.T) {
	diff := api.ReleaseDiff{
		From: &api.ReleaseDiffSide{DeploymentID: "baseline"},
		APIContract: &api.ReleaseDiffAPIContract{
			Status: api.ReleaseDiffContractPartial, Truncated: true,
			BreakingCount: 2, AdditionCount: 104, UnknownCount: 3,
			Breaking:  []api.ReleaseDiffContractFinding{{Kind: "operation_removed"}},
			Additions: []api.ReleaseDiffContractFinding{{Kind: "operation_added"}},
			Unknowns:  []api.ReleaseDiffContractFinding{{Kind: "unsupported_schema_change"}},
		},
	}
	out := strings.Join(main.ReleaseDiffLines(diff), "\n")
	if !strings.Contains(out, "Showing 3 of 109 findings") {
		t.Fatalf("truncated API contract findings lack a notice: %s", out)
	}
}

func TestReleaseDiffLinesReportsRecordedSplit(t *testing.T) {
	d := api.ReleaseDiff{
		App: "shop", To: api.ReleaseDiffSide{DeploymentID: "d42", Revision: 42},
		Summary: "multiple releases were serving before it took traffic",
		Baseline: &api.ReleaseDiffBaseline{
			Source: api.ReleaseDiffRecordedAtFirstTraffic,
			ServingBefore: []api.ReleaseDiffServingRelease{
				{DeploymentID: "d41", Revision: 41, Scope: "default", TrafficPercent: 90},
				{DeploymentID: "d40", Revision: 40, Scope: "default", TrafficPercent: 10},
			},
		},
	}
	out := strings.Join(main.ReleaseDiffLines(d), "\n")
	for _, want := range []string{d.Summary, "v41 (d41) · default · 90%", "v40 (d40) · default · 10%", "--against <deployment-id>"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestReleaseDiffLinesReportsConfigEvidence(t *testing.T) {
	d := api.ReleaseDiff{
		App: "shop", From: &api.ReleaseDiffSide{DeploymentID: "baseline"}, To: api.ReleaseDiffSide{DeploymentID: "target"},
		Config: api.ReleaseDiffConfig{
			Known:        true,
			FromEvidence: &api.ReleaseDiffConfigEvidence{Source: api.ReleaseDiffConfigRecorded},
			ToEvidence:   &api.ReleaseDiffConfigEvidence{Source: api.ReleaseDiffConfigRecorded},
			Variables: []api.ReleaseDiffKey{{Key: "MODE", Change: api.ReleaseDiffChanged,
				FromOrigin: api.ReleaseDiffProjectEnvironmentConfig, ToOrigin: api.ReleaseDiffAppConfig}},
		},
	}
	out := strings.Join(main.ReleaseDiffLines(d), "\n")
	for _, want := range []string{"Config evidence: baseline recorded at startup · target recorded at startup", "Variable MODE changed (project environment → app)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestReleaseDiffLinesReportsFailedRunForAnUnchangedCommand(t *testing.T) {
	d := api.ReleaseDiff{
		App: "shop", From: &api.ReleaseDiffSide{DeploymentID: "d41", Revision: 41}, To: api.ReleaseDiffSide{DeploymentID: "d42", Revision: 42},
		Database: api.ReleaseDiffDatabase{
			FromReleaseCommand: "npm run migrate", ToReleaseCommand: "npm run migrate",
			FromRun: &api.ReleaseDiffDatabaseRun{Status: api.ReleaseDiffRunSucceeded},
			ToRun:   &api.ReleaseDiffDatabaseRun{Status: api.ReleaseDiffRunFailed, StartedAt: "2026-12-01T10:00:00Z", FinishedAt: "2026-12-01T10:00:09Z"},
		},
	}
	out := strings.Join(main.ReleaseDiffLines(d), "\n")
	for _, want := range []string{
		"Command unchanged · v42 release task failed",
		"Baseline v41 · succeeded",
		"Target v42 · failed · started 2026-12-01T10:00:00Z · finished 2026-12-01T10:00:09Z",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestReleaseDiffRollbackImpactCommandJSON(t *testing.T) {
	const current = "00000000-0000-4000-8000-000000000042"
	const target = "00000000-0000-4000-8000-000000000041"
	historical := &api.ReleaseDiffBindings{
		Migration: api.ReleaseDiffPostgresBindings{ToKnown: true, Items: []api.ReleaseDiffPostgresChange{{
			Key: "MIGRATION_DATABASE_URL", Change: "unknown",
			To: &api.ReleaseDiffPostgresRef{DatabaseID: "old-database", DatabaseName: "orders-primary", Access: "migration"},
		}}},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/deployments/"+current+"/diff":
			_ = json.NewEncoder(w).Encode(api.ReleaseDiff{App: "shop", To: api.ReleaseDiffSide{DeploymentID: current},
				From: &api.ReleaseDiffSide{DeploymentID: target}, Bindings: historical})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/shop/database-switches/rollback-preview":
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "managed_postgres_quota_exceeded", "Managed PostgreSQL quota exceeded", "").WithLimit(3, 3))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "fp_live_test")
	stdout, stderr, restore := main.SwapIO(t)
	defer restore()
	code := main.Run([]string{"release", "diff", current, "--restore-impact", "--json"})
	var result struct {
		App                   string                   `json:"app"`
		Bindings              *api.ReleaseDiffBindings `json:"bindings"`
		RollbackImpact        *api.Problem             `json:"rollback_impact"`
		DatabaseRestoreImpact struct {
			Status  string       `json:"status"`
			Problem *api.Problem `json:"problem"`
		} `json:"database_restore_impact"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &result); code != 0 || err != nil {
		t.Fatalf("release diff exit %d: stdout %s, stderr %s, JSON error %v", code, stdout.String(), stderr(), err)
	}
	impact := result.DatabaseRestoreImpact
	if result.App != "shop" || result.RollbackImpact != nil || impact.Status != "blocked" ||
		impact.Problem == nil || impact.Problem.Code != "managed_postgres_quota_exceeded" || impact.Problem.Observed == nil || *impact.Problem.Observed != 3 {
		t.Fatalf("unexpected release diff output %s", stdout.String())
	}
	if result.Bindings == nil || result.Bindings.Migration.FromKnown || !result.Bindings.Migration.ToKnown ||
		len(result.Bindings.Migration.Items) != 1 || result.Bindings.Migration.Items[0].To == nil ||
		result.Bindings.Migration.Items[0].To.DatabaseName != "orders-primary" {
		t.Fatalf("historical binding was omitted from CLI JSON: %s", stdout.String())
	}
	lines := strings.Join(main.ReleaseDiffLines(api.ReleaseDiff{From: &api.ReleaseDiffSide{}, Bindings: historical}), "\n")
	if !strings.Contains(lines, "Baseline binding unknown") || !strings.Contains(lines, "orders-primary (migration)") {
		t.Fatalf("historical binding was omitted from terminal output: %s", lines)
	}
}
