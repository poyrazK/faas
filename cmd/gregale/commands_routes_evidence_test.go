package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestRouteReleaseCLIIncompleteEvidenceGate(t *testing.T) {
	const baseline = "11111111-1111-4111-8111-111111111111"
	const candidate = "22222222-2222-4222-8222-222222222222"
	const overBudget = "candidate_exceeds_budget_without_regression"
	from := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	window := api.RouteTrafficWindow{From: from, Until: from.Add(time.Hour)}

	measured := api.RouteReleaseVerdict{Status: "within_policy", Reason: "within_budget", SharedMinutes: 2,
		BaselineRequests: new(int64(124)), CandidateRequests: new(int64(35)),
		Signals: []api.RouteReleaseVerdictSignal{{Metric: "server_error_rate_pct", Status: "within_policy",
			Reason: "within_budget", Threshold: 5, MinimumRequests: 20, Baseline: new(3.0), Candidate: new(2.0)}},
	}
	breach := measured
	breach.Status, breach.Reason = "unknown", overBudget
	breach.Signals = []api.RouteReleaseVerdictSignal{{Metric: "server_error_rate_pct", Status: "unknown",
		Reason: overBudget, Threshold: 5, MinimumRequests: 20, Baseline: new(9.0), Candidate: new(8.0)}}
	regressed := measured
	regressed.Status, regressed.Reason = "regressed", "candidate_exceeds_budget_and_worsened"
	regressed.Signals = []api.RouteReleaseVerdictSignal{{Metric: "server_error_rate_pct", Status: "regressed",
		Reason: regressed.Reason, Threshold: 5, MinimumRequests: 20, Baseline: new(3.0), Candidate: new(8.0)}}
	mixed := regressed
	mixed.Signals = []api.RouteReleaseVerdictSignal{regressed.Signals[0], {Metric: "p95_ms", Status: "unknown",
		Reason: "insufficient_requests", Threshold: 200, MinimumRequests: 100}}
	latencyOnly := api.RouteReleaseVerdict{Status: "within_policy", Reason: "within_budget", SharedMinutes: 2,
		Signals: []api.RouteReleaseVerdictSignal{{Metric: "p95_ms", Status: "within_policy",
			Reason: "within_budget", Threshold: 200, MinimumRequests: 100, Baseline: new(40.0), Candidate: new(45.0)}},
	}
	missingReliabilityCounts := measured
	missingReliabilityCounts.BaselineRequests, missingReliabilityCounts.CandidateRequests = nil, nil
	shortWindow := measured
	shortWindow.MinimumSharedMinutes = 3
	gap := api.RouteReleaseVerdict{Status: "unknown", Reason: "telemetry_unavailable",
		TelemetryGaps: []string{"telemetry_ingestion_pending"}, Signals: []api.RouteReleaseVerdictSignal{}}
	unbudgeted := api.RouteReleaseVerdict{Status: "unknown", Reason: "budget_unconfigured", Signals: []api.RouteReleaseVerdictSignal{}}

	for _, tt := range []struct {
		name         string
		verdict      *api.RouteReleaseVerdict
		reviewReason string
		budgeted     bool
		skipGate     bool
		clipped      bool
		lookback     string
		implicitEnd  bool
		flags        []string
		want         int
	}{
		{name: "exact route with prior verdict format", verdict: &measured},
		{name: "exact route with independent latency evidence", verdict: &latencyOnly},
		{name: "exact route with missing reliability counts", verdict: &missingReliabilityCounts, want: 1},
		{name: "exact route with measured breach", verdict: &breach, flags: []string{"--fail-on-regression"}},
		{name: "exact route with missing verdict", want: 1},
		{name: "exact route with missing budget", verdict: &unbudgeted, want: 1},
		{name: "exact route with an opt-in check disabled", verdict: &unbudgeted, skipGate: true, flags: []string{"--fail-on-regression"}},
		{name: "exact route with too few shared minutes", verdict: &shortWindow, want: 1},
		{name: "exact route rejects a clipped end", verdict: &measured, clipped: true, want: 1},
		{name: "exact route rejects a clipped duration", verdict: &measured, clipped: true, lookback: "48h", want: 1},
		{name: "exact route rejects a clipped duration with an implicit end", verdict: &measured, clipped: true, lookback: "48h", implicitEnd: true, want: 1},
		{name: "exact route accepts a whole-minute duration window", verdict: &measured, lookback: "1h59s"},
		{name: "budgeted review with missing baseline", budgeted: true, reviewReason: "baseline_unavailable", want: 1},
		{name: "budgeted review with missing budgets", budgeted: true, reviewReason: "budgets_unconfigured", want: 1},
		{name: "budgeted review with pending coverage", budgeted: true, verdict: &gap, want: 1},
		{name: "budgeted review with a measured regression", budgeted: true, verdict: &regressed},
		{name: "budgeted review with independent latency evidence", budgeted: true, verdict: &latencyOnly},
		{name: "budgeted review with both checks enabled", budgeted: true, verdict: &regressed, flags: []string{"--fail-on-regression"}, want: 1},
		{name: "budgeted review with a regression and missing latency samples", budgeted: true, verdict: &mixed, want: 1},
		{name: "budgeted review rejects a clipped end", budgeted: true, verdict: &measured, clipped: true, want: 1},
		{name: "budgeted review rejects a clipped day lookback", budgeted: true, verdict: &measured, clipped: true, lookback: "2d", want: 1},
		{name: "report-only comparison can show a clipped duration", verdict: &measured, skipGate: true, lookback: "48h"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := "/v1/apps/demo/routes/releases"
			args := []string{"api", "route", "compare"}
			if !tt.skipGate {
				args = append(args, "--fail-on-incomplete")
			}
			args = append(args, "demo", "--environment", "staging", "--candidate", candidate, "--json")
			if tt.lookback != "" {
				args = append(args, "--since", tt.lookback)
				if !tt.implicitEnd {
					args = append(args, "--until", window.Until.Format(time.RFC3339))
				}
			} else {
				args = append(args, "--since", "1h")
				if tt.clipped {
					args = append(args, "--until", window.Until.Add(time.Second).Format(time.RFC3339))
				}
			}
			var expected any = api.RouteReleaseTraffic{
				AppID: "app-id", Scope: "staging", EnvironmentID: "stage-id", Method: "GET", Path: "/orders",
				From: window.From, Until: window.Until,
				Comparison: &api.RouteReleaseComparison{BaselineDeployment: baseline, CandidateDeployment: candidate,
					Baseline: window, Candidate: window, Verdict: tt.verdict},
			}
			if tt.budgeted {
				path = "/v1/apps/demo/deployments/" + candidate + "/route-review"
				args = append(args, "--budgeted")
				review := api.RouteReleaseReview{AppID: "app-id", Scope: "staging", EnvironmentID: "stage-id", CandidateDeployment: candidate,
					BaselineDeployment: baseline, From: window.From, Until: window.Until, Reason: tt.reviewReason,
					Releases: []api.RouteTrafficRelease{}, Routes: []api.RouteReleaseReviewRow{}}
				if tt.reviewReason == "baseline_unavailable" {
					review.BaselineDeployment = ""
				}
				if tt.verdict != nil {
					review.Routes = []api.RouteReleaseReviewRow{{Method: "GET", Path: "/health", Verdict: measured},
						{Method: "GET", Path: "/orders", Verdict: *tt.verdict}}
				}
				expected = review
			} else {
				args = append(args, "--route", "GET /orders", "--baseline", baseline)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != path {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
				}
				main.WriteJSONTest(w, expected)
			}))
			defer server.Close()
			main.SetPreviewTestAuth(t)
			t.Setenv("FAAS_API", server.URL)
			var output bytes.Buffer
			old := *main.OsStdout
			*main.OsStdout = &output
			t.Cleanup(func() { *main.OsStdout = old })
			main.ResetJSONOut(t)
			if code := main.Run(append(args, tt.flags...)); code != tt.want {
				t.Fatalf("exit %d, want %d. Report %s", code, tt.want, &output)
			}
			if tt.clipped {
				if output.Len() != 0 {
					t.Fatalf("gate emitted a verdict for a narrower window: %s", &output)
				}
				return
			}
			want, err := json.Marshal(expected)
			if err != nil {
				t.Fatal(err)
			}
			var actual bytes.Buffer
			if err := json.Compact(&actual, output.Bytes()); err != nil || !bytes.Equal(actual.Bytes(), want) {
				t.Fatalf("gate changed the JSON report: %v\ngot  %s\nwant %s", err, &output, want)
			}
		})
	}
}
