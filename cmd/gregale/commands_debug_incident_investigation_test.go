package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

func TestCmdDebugIncidentStatusInvestigation(t *testing.T) {
	t.Setenv("FAAS_API", "http://offline.example.invalid")
	t.Setenv("FAAS_TOKEN", "")
	var out, stderr bytes.Buffer
	oldOut, oldErr := osStdout, osStderr
	osStdout, osStderr = &out, &stderr
	t.Cleanup(func() { osStdout, osStderr = oldOut, oldErr })

	dir := filepath.Join(t.TempDir(), "incident")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	captured := time.Now().UTC()
	selector := api.DebugRouteSelector{Method: "POST", Path: "/checkout"}
	save := func(route mcpmanagement.RouteIncident) {
		t.Helper()
		data, err := json.Marshal(map[string]any{
			"schema_version": mcpmanagement.ScopedIncidentBundleSchema, "generated_at": captured,
			"app": "checkout", "scope": "staging", "status": "partial", "route": route,
			"app_id": "app-one", "project_id": "project-one", "environment_id": "staging-id",
			"next_command": "unexpected saved command",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, debugIncidentBundleName), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"debug", "status", "--incident-dir", dir}
	read := func() debugIncidentStatus {
		t.Helper()
		out.Reset()
		code := Run(append([]string{"--json"}, args...))
		var status debugIncidentStatus
		if err := json.Unmarshal(out.Bytes(), &status); err != nil || code != 0 || strings.Contains(out.String(), "unexpected saved command") {
			t.Fatalf("offline status exit=%d decode=%v stdout=%s", code, err, &out)
		}
		return status
	}

	failure := mcpmanagement.RouteIncident{
		Selector: selector, Verdict: "failing", Summary: "Recurring route 5xx.",
		InvestigationLead: &mcpmanagement.RouteInvestigationLead{
			Code: "postgresql_timeout", Label: "PostgreSQL timeout", Summary: "Four of five sampled failures recorded a PostgreSQL timeout.",
			SampleCount: 5, ExaminedCount: 4, Incomplete: true, Mixed: true,
			Signal:  &mcpmanagement.RouteFailurePattern{RequestCount: 4},
			Inspect: mcpmanagement.RequestEvidenceRecovery("checkout", "retained-failure"),
		},
	}
	save(failure)
	status := read()
	lead := status.Investigation
	if lead == nil || lead.Kind != "inspect_request" || lead.Reason != "postgresql_timeout" ||
		lead.Samples == nil || lead.Samples.Selected != 5 || lead.Samples.Examined != 4 ||
		lead.Samples.Matching == nil || *lead.Samples.Matching != 4 || !lead.Samples.Incomplete || !lead.Samples.Mixed ||
		!strings.HasSuffix(lead.Command, " debug requests inspect -- checkout retained-failure") {
		t.Fatalf("missing investigation for the sampled failure: %+v", lead)
	}
	out.Reset()
	if exit := Run(args); exit != 0 || !strings.Contains(out.String(), "Where to look first  PostgreSQL timeout") ||
		!strings.Contains(out.String(), "Four of five sampled failures") ||
		strings.Count(out.String(), " debug requests inspect -- checkout retained-failure") != 1 {
		t.Fatalf("unexpected investigation text exit=%d stdout=%s", exit, &out)
	}
	failure.InvestigationLead.Inspect = mcpmanagement.RequestEvidenceRecovery("other-app", "unrelated-request")
	save(failure)
	if lead := read().Investigation; lead == nil || lead.Kind != "review_evidence" || lead.Command != "" {
		t.Fatalf("cross-app request became an investigation action: %+v", lead)
	}

	compare := &mcpmanagement.Recovery{Tool: "gregale_get_release_diff", Arguments: map[string]any{
		"app": "checkout", "deployment_id": "current-release", "against": "baseline-release",
	}}
	latency := mcpmanagement.RouteIncident{
		Selector: selector, Verdict: "regressed", Summary: "Route p95 increased.",
		Latency: &mcpmanagement.RouteLatencyIncident{
			Current:     api.DebugRouteLatencyWindow{DeploymentID: "current-release"},
			Baseline:    api.DebugRouteLatencyWindow{DeploymentID: "baseline-release"},
			ReleaseDiff: &mcpmanagement.RouteReleaseDiff{Summary: "Package versions changed.", Compare: compare},
		},
	}
	save(latency)
	if lead := read().Investigation; lead == nil || lead.Kind != "compare_releases" ||
		lead.Summary != "Package versions changed." ||
		!strings.HasSuffix(lead.Command, " release diff current-release --against baseline-release --app checkout") {
		t.Fatalf("missing saved release comparison: %+v", lead)
	}
	compare.Arguments["against"] = "unrelated-release"
	save(latency)
	if lead := read().Investigation; lead != nil {
		t.Fatalf("unrelated release became an investigation action: %+v", lead)
	}

	investigate := []string{"debug", "investigate", "--incident-dir", dir}
	readInvestigation := func(extra ...string) debugInvestigateReceipt {
		t.Helper()
		out.Reset()
		stderr.Reset()
		args := append([]string{"--json"}, investigate...)
		code := Run(append(args, extra...))
		var receipt debugInvestigateReceipt
		if err := json.Unmarshal(out.Bytes(), &receipt); err != nil || code != 0 || receipt.IncidentDir != dir {
			t.Fatalf("investigate exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
		}
		return receipt
	}
	if result := readInvestigation(); result.Investigation != nil || result.Result.Status != "no_action" {
		t.Fatalf("unexpected offline investigation receipt: %+v", result)
	}
	receipt := readInvestigation("--offline")
	if saved := receipt.Result.SavedEvidence; receipt.Result.Status != "saved_only" ||
		receipt.Investigation != nil || saved == nil || !saved.CapturedAt.Equal(captured) || saved.ReleaseDiff != nil {
		t.Fatalf("expected offline metadata for a capture with no matching action: %s", &out)
	}

	compare.Arguments["against"] = "baseline-release"
	const savedDiff = `{
		"status": "partial",
		"packages_known": true,
		"details": {
			"app": "checkout", "scope": "staging",
			"deployment_id": "current-release", "against": "baseline-release",
			"dependencies": {"known": true, "changed": [{"name":"pkg:npm/pg","from":"8.12.0","to":"8.13.0"}]},
			"details_truncated": true
		}
	}`
	if err := json.Unmarshal([]byte(savedDiff), latency.Latency.ReleaseDiff); err != nil {
		t.Fatal(err)
	}
	save(latency)
	var wrongScope atomic.Bool
	var apiCalls atomic.Int32
	var diffCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls.Add(1)
		if r.Method != http.MethodGet {
			t.Errorf("unexpected mutation %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		switch r.URL.Path {
		case "/v1/apps/checkout":
			_ = enc.Encode(api.AppResponse{ID: "app-one", Slug: "checkout", ProjectID: "project-one"})
		case "/v1/deployments/current-release":
			_ = enc.Encode(api.DeploymentResponse{ID: "current-release", AppID: "app-one", Scope: "staging"})
		case "/v1/deployments/baseline-release":
			scope := "staging"
			if wrongScope.Load() {
				scope = "production"
			}
			_ = enc.Encode(api.DeploymentResponse{ID: "baseline-release", AppID: "app-one", Scope: scope})
		case "/v1/deployments/current-release/diff":
			diffCalls.Add(1)
			if r.URL.RawQuery != "against=baseline-release" {
				t.Errorf("unexpected comparison %s", r.URL)
			}
			_ = enc.Encode(api.ReleaseDiff{App: "checkout", Summary: "One package changed.",
				From: &api.ReleaseDiffSide{DeploymentID: "baseline-release"}, To: api.ReleaseDiffSide{DeploymentID: "current-release"}})
		default:
			t.Errorf("unexpected read %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	receipt = readInvestigation("--offline")
	saved := receipt.Result.SavedEvidence
	if receipt.Result.Status != "saved_only" || receipt.Result.ReleaseDiff != nil || receipt.Investigation == nil ||
		saved == nil || !saved.CapturedAt.Equal(captured) || saved.ReleaseDiff == nil ||
		saved.ReleaseDiff.DeploymentID != "current-release" || saved.ReleaseDiff.Against != "baseline-release" ||
		saved.ReleaseDiff.Compare != nil || saved.ReleaseDiff.Details == nil ||
		len(saved.ReleaseDiff.Details.Dependencies.Changed) != 1 || !saved.ReleaseDiff.Details.DetailsTruncated {
		t.Fatalf("expected a saved release preview: %s", &out)
	}
	out.Reset()
	if code := Run(append(investigate, "--offline")); code != 0 || !strings.Contains(out.String(), "Package pkg:npm/pg 8.12.0 → 8.13.0") ||
		!strings.Contains(out.String(), "truncated list of release changes") {
		t.Fatalf("offline release preview exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	latency.Latency.ReleaseDiff.Details.Scope = "production"
	save(latency)
	receipt = readInvestigation("--offline")
	if saved := receipt.Result.SavedEvidence; saved == nil || saved.ReleaseDiff == nil ||
		saved.ReleaseDiff.Details != nil || apiCalls.Load() != 0 {
		t.Fatalf("offline review used out-of-scope details or contacted the API: %s", &out)
	}
	latency.Latency.ReleaseDiff.Details.Scope = "staging"
	save(latency)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	receipt = readInvestigation()
	diff := receipt.Result.ReleaseDiff
	if receipt.Investigation == nil || receipt.Investigation.DeploymentID != "current-release" ||
		receipt.Investigation.Against != "baseline-release" || receipt.Result.Status != "available" ||
		diff == nil || diff.From == nil || diff.From.DeploymentID != "baseline-release" || diff.To.DeploymentID != "current-release" {
		t.Fatalf("unexpected release investigation receipt: %+v", receipt)
	}
	wrongScope.Store(true)
	out.Reset()
	stderr.Reset()
	if code := Run(investigate); code != 1 || out.Len() != 0 || diffCalls.Load() != 1 ||
		!strings.Contains(stderr.String(), "the deployment does not match the saved app and environment") {
		t.Fatalf("cross-environment comparison exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
}

func TestSavedDebugInvestigationEvidenceMatchesFailureLead(t *testing.T) {
	const requestID = "representative-failure"
	route := mcpmanagement.RouteIncident{
		Selector: api.DebugRouteSelector{Method: "POST", Path: "/checkout"}, Verdict: "failing",
		InvestigationLead: &mcpmanagement.RouteInvestigationLead{
			Code: "postgresql_timeout", Label: "PostgreSQL timeout", Summary: "PostgreSQL timeouts were observed.",
			SampleCount: 5, ExaminedCount: 4, Mixed: true, Incomplete: true,
			Signal:  &mcpmanagement.RouteFailurePattern{RequestCount: 3},
			Inspect: mcpmanagement.RequestEvidenceRecovery("checkout", requestID),
		},
		FailurePatterns: &mcpmanagement.RouteFailurePatterns{
			SampleCount: 5, ExaminedCount: 4, UnavailableCount: 1, TruncatedCount: 1,
		},
	}
	report := debugBundleReview{
		App: "checkout", CapturedAt: time.Now().UTC(),
		Request:       &debugBundleReviewRequest{RowID: "other-failure", Status: 503, LatencyMS: new(900)},
		investigation: savedDebugIncidentInvestigation("checkout", &route),
	}
	saved := savedDebugInvestigationEvidence(report, &route)
	if saved == nil || saved.Request != nil || saved.FailureSamples == nil ||
		saved.FailureSamples.Selected != 5 || saved.FailureSamples.Examined != 4 ||
		saved.FailureSamples.Matching == nil || *saved.FailureSamples.Matching != 3 ||
		saved.FailureSamples.Unavailable != 1 || saved.FailureSamples.Truncated != 1 {
		t.Fatalf("expected only scoped sample evidence for a different representative: %+v", saved)
	}
	report.Request.RowID = requestID
	saved = savedDebugInvestigationEvidence(report, &route)
	if saved == nil || saved.Request == nil || saved.Request.RequestID != requestID ||
		saved.Request.HTTPStatus != 503 || saved.Request.LatencyMS == nil || *saved.Request.LatencyMS != 900 {
		t.Fatalf("expected captured evidence for the exact request: %+v", saved)
	}
	report.investigation.RequestID = ""
	saved = savedDebugInvestigationEvidence(report, &route)
	if saved == nil || saved.Request != nil || saved.FailureSamples == nil || saved.FailureSamples.Selected != 5 {
		t.Fatalf("expected failure samples with a summary-only lead: %+v", saved)
	}
}
