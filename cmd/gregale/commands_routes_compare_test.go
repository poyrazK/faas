package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestRoutesCompareCLIUsesScopedEndpoint(t *testing.T) {
	known, missing := true, false
	requests, partial := int64(0), int64(777)
	from := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/v1/apps/demo/routes/traffic" ||
			q.Get("compare") != "previous" || q.Get("environment") != "staging" || q.Get("scope") != "" ||
			q.Get("method") != "GET" || q.Get("path") != "/orders/{id}" || q.Get("since") != "1h" {
			t.Errorf("unexpected comparison request: %s %s", r.Method, r.URL)
		}
		main.WriteJSONTest(w, api.RouteTraffic{
			AppID: "app-id", EnvironmentID: "stage-id", Scope: "staging", Method: "GET", Path: "/orders/{id}",
			From: from, Until: from.Add(time.Hour), TelemetryComplete: &known, Requests: &requests,
			Previous: &api.RouteTrafficWindow{From: from.Add(-time.Hour), Until: from, TelemetryComplete: &missing, Requests: &partial},
		})
	}))
	defer server.Close()
	main.SetPreviewTestAuth(t)
	t.Setenv("FAAS_API", server.URL)
	var output bytes.Buffer
	old := *main.OsStdout
	*main.OsStdout = &output
	t.Cleanup(func() { *main.OsStdout = old })
	args := []string{"api", "route", "compare", "demo", "--route", "get /orders/{id}", "--environment", "staging", "--since", "1h"}
	main.ResetJSONOut(t)
	if code := main.Run(args); code != 0 {
		t.Fatalf("exit %d: %s", code, &output)
	}
	text := output.String()
	if !strings.Contains(text, "(staging)") || !strings.Contains(text, "Unknown") || strings.Contains(text, "777") ||
		!strings.Contains(text, "2026-12-01T10:00:00Z") {
		t.Fatalf("incomplete traffic was presented as measured: %s", text)
	}
	output.Reset()
	if code := main.Run(append(args, "--json")); code != 0 {
		t.Fatalf("JSON exit %d: %s", code, &output)
	}
	var report api.RouteTraffic
	if err := json.Unmarshal(output.Bytes(), &report); err != nil || report.Previous == nil || report.Previous.Requests != nil || report.Requests == nil || *report.Requests != 0 || report.Scope != "staging" {
		t.Fatalf("missing comparison in JSON: %s", &output)
	}
	if code := main.Run(append(args, "--fail-on-incomplete")); code != 1 {
		t.Fatalf("window comparison accepted the release evidence check, exit %d", code)
	}
}

func TestRouteReleaseCompareCLIUsesSharedWindow(t *testing.T) {
	const baseline = "11111111-1111-4111-8111-111111111111"
	const candidate = "22222222-2222-4222-8222-222222222222"
	from := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	until := from.Add(time.Hour)
	known := true
	baseRequests, candidateRequests := int64(120), int64(10)
	digest := strings.Repeat("a", 64)
	comparison := api.RouteReleaseComparison{
		BaselineDeployment: baseline, CandidateDeployment: candidate,
		Baseline:  api.RouteTrafficWindow{From: from, Until: until, TelemetryComplete: &known, Requests: &baseRequests},
		Candidate: api.RouteTrafficWindow{From: from, Until: until, TelemetryComplete: &known, Requests: &candidateRequests},
		Verdict:   &api.RouteReleaseVerdict{Status: "regressed", Reason: "candidate_exceeds_budget_and_worsened", SharedMinutes: 2},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("baseline") != baseline || q.Get("candidate") != candidate || q.Get("environment") != "staging" ||
			q.Get("method") != "GET" || q.Get("path") != "/orders" || q.Has("compare") {
			t.Errorf("unexpected release request: %s %s", r.Method, r.URL)
		}
		if r.Method == http.MethodPost && r.URL.Path == "/v1/apps/demo/routes/verdicts" {
			var body api.SaveRouteReleaseVerdictRequest
			if q.Get("since") != from.Format(time.RFC3339) || q.Get("until") != until.Format(time.RFC3339) ||
				json.NewDecoder(r.Body).Decode(&body) != nil || body.EvidenceSHA256 != digest || !body.RequireCurrent {
				t.Errorf("gated save did not pin the reviewed bounds and require current evidence: %s %+v", r.URL, body)
			}
			main.WriteJSONTest(w, api.RouteReleaseVerdictSnapshot{
				EvidenceSHA256: digest, SavedAt: until.Add(time.Hour),
				Evidence: api.RouteReleaseVerdictEvidence{Version: 1, AppID: "app-id", EnvironmentID: "stage-id", Scope: "staging",
					Method: "GET", Path: "/orders", From: from, Until: until, Comparison: comparison},
			})
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != "/v1/apps/demo/routes/releases" {
			t.Errorf("unexpected release request: %s %s", r.Method, r.URL)
		}
		pair := comparison
		pair.EvidenceSHA256 = digest
		main.WriteJSONTest(w, api.RouteReleaseTraffic{
			AppID: "app-id", EnvironmentID: "stage-id", Scope: "staging", Method: "GET", Path: "/orders", From: from, Until: until,
			Comparison: &pair,
		})
	}))
	defer server.Close()
	main.SetPreviewTestAuth(t)
	t.Setenv("FAAS_API", server.URL)
	var output bytes.Buffer
	old := *main.OsStdout
	*main.OsStdout = &output
	t.Cleanup(func() { *main.OsStdout = old })
	main.ResetJSONOut(t)
	code := main.Run([]string{"api", "route", "compare", "demo", "--route", "GET /orders", "--environment", "staging",
		"--baseline", baseline, "--candidate", candidate, "--json"})
	var report api.RouteReleaseTraffic
	if code != 0 || json.Unmarshal(output.Bytes(), &report) != nil || report.Comparison == nil ||
		report.Comparison.Candidate.Requests == nil || *report.Comparison.Candidate.Requests != 10 || report.Scope != "staging" {
		t.Fatalf("release comparison exit %d: %s", code, &output)
	}
	output.Reset()
	code = main.Run([]string{"api", "route", "compare", "demo", "--route", "GET /orders", "--environment", "staging",
		"--baseline", baseline, "--fail-on-regression", "--candidate", candidate, "--since", until.Sub(from).String(), "--json"})
	if code != 1 || json.Unmarshal(output.Bytes(), &report) != nil || report.Comparison == nil ||
		report.Comparison.Verdict == nil || report.Comparison.Verdict.Status != "regressed" {
		t.Fatalf("flag must preserve the payload and exit 1: %d %s", code, &output)
	}
	for _, flag := range []string{"--fail-on-regression", "--fail-on-incomplete"} {
		output.Reset()
		code = main.Run([]string{"api", "route", "compare", "demo", "--route", "GET /orders", "--environment", "staging",
			"--baseline", baseline, "--candidate", candidate, "--since", until.Sub(from).String(), "--save-verdict", flag, "--json"})
		var saved api.RouteReleaseVerdictSnapshot
		if code != 1 || json.Unmarshal(output.Bytes(), &saved) != nil || saved.EvidenceSHA256 != digest ||
			!saved.SavedAt.Equal(until.Add(time.Hour)) || saved.Evidence.Comparison.Verdict == nil || saved.Evidence.Comparison.Verdict.Status != "regressed" {
			t.Fatalf("saved artifact must stay on stdout when %s exits 1: %d %s", flag, code, &output)
		}
	}
}

func TestRouteReleaseReviewCLIExportsTheScopedReport(t *testing.T) {
	const baseline = "11111111-1111-4111-8111-111111111111"
	const candidate = "22222222-2222-4222-8222-222222222222"
	from := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/v1/apps/demo/deployments/"+candidate+"/route-review" ||
			q.Get("environment") != "staging" || q.Get("baseline") != baseline || q.Get("since") != "1h" || q.Has("path") {
			t.Errorf("unexpected review request: %s %s", r.Method, r.URL)
		}
		main.WriteJSONTest(w, api.RouteReleaseReview{
			AppID: "app-id", EnvironmentID: "stage-id", Scope: "staging", From: from, Until: from.Add(time.Hour),
			BaselineDeployment: baseline, CandidateDeployment: candidate,
			Routes: []api.RouteReleaseReviewRow{
				{Method: "GET", Path: "/orders", Verdict: api.RouteReleaseVerdict{Status: "regressed",
					SharedMinutes: 2, MinimumSharedMinutes: 2, BaselineRequests: new(int64(124)), CandidateRequests: new(int64(35)),
					Signals: []api.RouteReleaseVerdictSignal{{Metric: "p95_ms", Status: "unknown", Reason: "insufficient_requests", Threshold: 200, MinimumRequests: 100}}}},
				{Method: "GET", Path: "/quiet", Verdict: api.RouteReleaseVerdict{Status: "unknown", Reason: "telemetry_unavailable",
					MinimumSharedMinutes: 2, TelemetryGaps: []string{"telemetry_ingestion_pending", "telemetry_window_incomplete"}}},
			},
		})
	}))
	defer server.Close()
	main.SetPreviewTestAuth(t)
	t.Setenv("FAAS_API", server.URL)
	var output bytes.Buffer
	old := *main.OsStdout
	*main.OsStdout = &output
	t.Cleanup(func() { *main.OsStdout = old })
	main.ResetJSONOut(t)
	args := []string{"api", "route", "compare", "demo", "--budgeted", "--candidate", candidate, "--baseline", baseline,
		"--environment", "staging", "--since", "1h", "--fail-on-regression"}
	if code := main.Run(args); code != 1 || !strings.Contains(output.String(), "Collect at least 100 latency samples per release.") ||
		!strings.Contains(output.String(), "telemetry is still settling") || !strings.Contains(output.String(), "window has a telemetry gap") {
		t.Fatalf("review text missed the evidence diagnostics: %d %s", code, &output)
	}
	output.Reset()
	code := main.Run(append(args, "--json"))
	var review api.RouteReleaseReview
	if code != 1 || json.Unmarshal(output.Bytes(), &review) != nil || len(review.Routes) != 2 ||
		review.Routes[0].Verdict.Status != "regressed" || review.Routes[1].Verdict.Status != "unknown" ||
		review.Routes[0].Verdict.MinimumSharedMinutes != 2 || len(review.Routes[1].Verdict.TelemetryGaps) != 2 {
		t.Fatalf("review JSON and exit status: %d %s", code, &output)
	}
}

func TestRouteReleaseReviewCLIGatesExplicitLookback(t *testing.T) {
	const baseline = "11111111-1111-4111-8111-111111111111"
	const candidate = "22222222-2222-4222-8222-222222222222"
	until := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	review := api.RouteReleaseReview{
		AppID: "app-id", Scope: "default", From: until.Add(-time.Hour), Until: until,
		BaselineDeployment: baseline, CandidateDeployment: candidate,
		Routes: []api.RouteReleaseReviewRow{{Method: "GET", Path: "/orders", Verdict: api.RouteReleaseVerdict{
			Status: "within_policy", SharedMinutes: 2, MinimumSharedMinutes: 2, BaselineRequests: new(int64(100)), CandidateRequests: new(int64(100)),
			Signals: []api.RouteReleaseVerdictSignal{{Metric: "server_error_rate_pct", Status: "within_policy",
				Baseline: new(float64), Candidate: new(float64), MinimumRequests: 100}},
		}}},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		main.WriteJSONTest(w, review)
	}))
	defer server.Close()
	main.SetPreviewTestAuth(t)
	t.Setenv("FAAS_API", server.URL)
	var output bytes.Buffer
	old := *main.OsStdout
	*main.OsStdout = &output
	t.Cleanup(func() { *main.OsStdout = old })
	main.ResetJSONOut(t)
	for _, test := range []struct {
		name, since string
		want        int
	}{
		{name: "automatic window"},
		{name: "full lookback", since: "1h"},
		{name: "truncated lookback", since: "7d", want: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			output.Reset()
			args := []string{"api", "route", "compare", "demo", "--budgeted", "--scope", "default", "--candidate", candidate, "--baseline", baseline, "--fail-on-incomplete", "--json"}
			if test.since != "" {
				args = append(args, "--since", test.since)
			}
			if code := main.Run(args); code != test.want || (test.want == 0) != json.Valid(output.Bytes()) {
				t.Fatalf("exit = %d, want %d, output = %q", code, test.want, &output)
			}
		})
	}
}

func TestRouteReleaseReviewCLISavesOnlyPinnedEvidence(t *testing.T) {
	const baseline = "11111111-1111-4111-8111-111111111111"
	const candidate = "22222222-2222-4222-8222-222222222222"
	digest := strings.Repeat("c", 64)
	from := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	until := from.Add(time.Hour)
	evidence := api.RouteReleaseReviewEvidence{Version: 1, AppID: "app-id", Scope: "staging", EnvironmentID: "stage-id",
		BaselineDeployment: baseline, CandidateDeployment: candidate, From: from, Until: until,
		Routes: []api.RouteReleaseReviewRow{{Method: "GET", Path: "/orders", Verdict: api.RouteReleaseVerdict{Status: "regressed"}}}}
	for _, tc := range []struct {
		name string
		flag string
		want int
	}{
		{name: "saved gate still blocks", flag: "--fail-on-regression", want: 1},
		{name: "stale evidence reaches the polling caller", flag: "--fail-on-regression", want: 5},
		{name: "freshness can be required for a report-only save", flag: "--require-current", want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				q := r.URL.Query()
				if r.Method != http.MethodPost || r.URL.Path != "/v1/apps/demo/deployments/"+candidate+"/route-review" ||
					q.Get("environment") != "staging" || q.Get("baseline") != baseline ||
					q.Get("since") != from.Format(time.RFC3339Nano) || q.Get("until") != until.Format(time.RFC3339Nano) {
					t.Errorf("unexpected pinned save request: %s %s", r.Method, r.URL)
				}
				var request api.SaveRouteReleaseReviewRequest
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.EvidenceSHA256 != digest || !request.RequireCurrent {
					t.Errorf("save request = %+v (%v), want digest %s and current evidence", request, err, digest)
				}
				if tc.want == 5 {
					api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Route review evidence changed", "Refresh the release route review before saving"))
					return
				}
				main.WriteJSONTest(w, api.RouteReleaseReviewSnapshot{EvidenceSHA256: digest, SavedAt: until.Add(time.Hour), Evidence: evidence})
			}))
			defer server.Close()
			main.SetPreviewTestAuth(t)
			t.Setenv("FAAS_API", server.URL)
			var output bytes.Buffer
			old := *main.OsStdout
			*main.OsStdout = &output
			t.Cleanup(func() { *main.OsStdout = old })
			main.ResetJSONOut(t)
			code := main.Run([]string{"api", "route", "compare", tc.flag, "demo", "--budgeted", "--candidate", candidate, "--baseline", baseline,
				"--environment", "staging", "--since", from.Format(time.RFC3339Nano), "--until", until.Format(time.RFC3339Nano),
				"--save-review", "--evidence-sha256", digest, "--json"})
			if code != tc.want || reads.Load() != 1 {
				t.Fatalf("pinned review exit = %d, requests = %d, output = %s", code, reads.Load(), &output)
			}
			if tc.want != 5 {
				var snapshot api.RouteReleaseReviewSnapshot
				if err := json.Unmarshal(output.Bytes(), &snapshot); err != nil || snapshot.EvidenceSHA256 != digest {
					t.Fatalf("save did not emit the pinned artifact: %s (%v)", &output, err)
				}
			}
		})
	}
}

func TestRouteReleaseCLISavesWithFreshDeadline(t *testing.T) {
	const baseline = "11111111-1111-4111-8111-111111111111"
	const candidate = "22222222-2222-4222-8222-222222222222"
	digest := strings.Repeat("c", 64)
	from := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	until := from.Add(time.Hour)
	reviewPath := "/v1/apps/demo/deployments/" + candidate + "/route-review"
	review := api.RouteReleaseReview{
		AppID: "app-id", Scope: "default", From: from, Until: until, BaselineDeployment: baseline, CandidateDeployment: candidate,
		EvidenceSHA256: digest, Routes: []api.RouteReleaseReviewRow{{Method: "GET", Path: "/orders"}},
	}
	comparison := api.RouteReleaseComparison{
		BaselineDeployment: baseline, CandidateDeployment: candidate, EvidenceSHA256: digest,
		Baseline: api.RouteTrafficWindow{From: from, Until: until}, Candidate: api.RouteTrafficWindow{From: from, Until: until},
		Verdict: &api.RouteReleaseVerdict{Status: "within_policy"},
	}
	verdict := api.RouteReleaseVerdictEvidence{
		Version: 1, AppID: "app-id", Scope: "default", Method: "GET", Path: "/orders", From: from, Until: until, Comparison: comparison,
	}
	for _, tc := range []struct {
		name, readPath, savePath string
		flags                    []string
		read, save               any
	}{
		{
			name: "budgeted review", readPath: reviewPath, savePath: reviewPath, flags: []string{"--budgeted", "--save-review"},
			read: review, save: api.RouteReleaseReviewSnapshot{EvidenceSHA256: digest, SavedAt: until, Evidence: review.Evidence()},
		},
		{
			name: "single route verdict", readPath: "/v1/apps/demo/routes/releases", savePath: "/v1/apps/demo/routes/verdicts",
			flags: []string{"--route", "GET /orders", "--save-verdict"},
			read: api.RouteReleaseTraffic{AppID: verdict.AppID, Scope: verdict.Scope, Method: verdict.Method, Path: verdict.Path,
				From: from, Until: until, Comparison: &comparison},
			save: api.RouteReleaseVerdictSnapshot{EvidenceSHA256: digest, SavedAt: until, Evidence: verdict},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			main.SetPreviewTestAuth(t)
			t.Setenv("GREGALE_API_URL", "https://routes-fixture.invalid")
			t.Setenv("GREGALE_TOKEN", "test-token")
			main.ResetJSONOut(t)
			stdout, stderr, restore := main.SwapIO(t)
			defer restore()
			transport := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = transport })
			var readDeadline, saveDeadline time.Time
			http.DefaultTransport = debugRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				w := httptest.NewRecorder()
				switch {
				case r.Method == http.MethodGet && r.URL.Path == tc.readPath:
					readDeadline, _ = r.Context().Deadline()
					main.WriteJSONTest(w, tc.read)
				case r.Method == http.MethodPost && r.URL.Path == tc.savePath:
					saveDeadline, _ = r.Context().Deadline()
					main.WriteJSONTest(w, tc.save)
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
				return w.Result(), nil
			})
			args := []string{"api", "route", "compare", "demo", "--candidate", candidate, "--baseline", baseline, "--scope", "default", "--json"}
			if code := main.Run(append(args, tc.flags...)); code != 0 {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr())
			}
			if readDeadline.IsZero() || !saveDeadline.After(readDeadline) {
				t.Fatalf("read deadline %v, save deadline %v, want a fresh deadline for the save", readDeadline, saveDeadline)
			}
		})
	}
}
