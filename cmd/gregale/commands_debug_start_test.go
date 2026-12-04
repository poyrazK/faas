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
)

func TestCmdDebugStartIncident(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	if _, err := saveProjectContext(root, localProjectContext{
		Version: projectContextVersion, Project: "shop", App: "checkout", Environment: "staging",
	}); err != nil {
		t.Fatal(err)
	}
	const release, slowRequest, latencyMS = "serving-release", "retained-slow-request", 740
	var stagingReady atomic.Bool
	var evidenceNotFound atomic.Pointer[string]
	var sampleAt atomic.Int64
	var sampleScope atomic.Pointer[string]
	var apiCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls.Add(1)
		if r.Method != http.MethodGet {
			t.Errorf("unexpected mutation %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		scope := r.URL.Query().Get("environment")
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		switch r.URL.Path {
		case "/v1/apps/checkout":
			_ = enc.Encode(api.AppResponse{ID: "app-one", Slug: "checkout", ProjectID: "project-one"})
		case "/v1/apps/checkout/routes":
			_ = enc.Encode(api.AppRoutesResponse{AppID: "app-one", Slug: "checkout", ProjectID: "project-one", EnvironmentID: scope + "-id", Scope: scope})
		case "/v1/apps/checkout/health":
			_ = enc.Encode(api.AppHealthResponse{
				AppID: "app-one", Scope: scope, ProjectID: "project-one", EnvironmentID: scope + "-id",
				Status: "healthy", Phase: "serving", EvaluatedAt: time.Now().UTC().Format(time.RFC3339Nano), ValidForSeconds: 120,
				ServingDeploymentIDs: []string{release},
			})
		case "/v1/apps/checkout/debug/requests/route-discovery":
			until, err := time.Parse(time.RFC3339, r.URL.Query().Get("until"))
			if err != nil {
				t.Errorf("missing route window: %s", r.URL)
			}
			start := until.Add(-api.AppHealthMetricsWindow)
			report := api.DebugRouteDiscovery{
				AppID: "app-one", Scope: scope, ProjectID: "project-one", EnvironmentID: scope + "-id",
				WindowStart: start, WindowEnd: until, ServingDeploymentIDs: []string{release}, Coverage: "observed_only",
			}
			if r.URL.Query().Get("signal") == "latency" {
				if scope == "staging" && !stagingReady.Load() {
					report.Reason, report.Coverage = "post_rollout_window_pending", "unavailable"
				} else {
					report.Latency = &api.DebugRouteLatencyFinding{
						Route: api.DebugRouteSelector{Method: "POST", Path: "/checkout"}, BaselineBasis: "preceding_window",
						Baseline: api.DebugRouteLatencyWindow{WindowStart: start.Add(-api.AppHealthMetricsWindow), WindowEnd: start,
							DeploymentID: release, RequestCount: 150, P95MS: 100},
						Current: api.DebugRouteLatencyWindow{WindowStart: start, WindowEnd: until,
							DeploymentID: release, RequestCount: 180, P95MS: 600},
						Sample: &api.DebugRouteLatencySample{
							DebugRouteRecoveryExample: api.DebugRouteRecoveryExample{RequestID: slowRequest, DeploymentID: release,
								Status: 200, ReceivedAt: until.Add(-time.Second)},
							LatencyMS: latencyMS,
						},
					}
					sampleAt.Store(until.Unix() - 1)
					sampleScope.Store(new(scope))
				}
			}
			_ = enc.Encode(report)
		case "/v1/deployments/" + release:
			scoped := sampleScope.Load()
			if scoped == nil {
				t.Errorf("deployment read before route discovery: %s", r.URL)
				http.NotFound(w, r)
				return
			}
			_ = enc.Encode(api.DeploymentResponse{ID: release, AppID: "app-one", Scope: *scoped})
		case "/v1/apps/checkout/debug/requests/" + slowRequest + "/evidence":
			if detail := evidenceNotFound.Load(); detail != nil {
				api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", *detail))
				return
			}
			_ = enc.Encode(api.DebugRequestEvidenceResponse{Request: api.DebugTelemetryRequestItem{
				ID: slowRequest, DeploymentID: release, Method: "POST", Route: "POST /checkout",
				Count: 1, Status: 200, LatencyMS: latencyMS,
				ReceivedAt: time.Unix(sampleAt.Load(), 0).UTC().Format(time.RFC3339),
				Guest:      &api.DebugGuestExecutionEvidence{Runtime: "node22", Outcome: "ok", DurationMS: 620},
			}, SpansTruncated: true})
		case "/v1/apps/missing":
			http.NotFound(w, r)
		default:
			t.Errorf("unexpected read %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var out, stderr bytes.Buffer
	oldOut, oldErr := osStdout, osStderr
	osStdout, osStderr = &out, &stderr
	t.Cleanup(func() { osStdout, osStderr = oldOut, oldErr })

	code := Run([]string{"--json", "debug", "start"})
	var started debugIncidentStartReceipt
	if err := json.Unmarshal(out.Bytes(), &started); err != nil || code != 0 || started.SchemaVersion != debugIncidentStartSchema ||
		started.App != "checkout" || started.Scope != "staging" || started.State != "capture_pending" || started.Finding == "" ||
		started.WaitTimedOut || started.Next.Kind != "resume_capture" || started.Next.Reason != "post_rollout_window_pending" ||
		started.Next.RetryAt != nil || filepath.Dir(started.IncidentDir) != root ||
		!strings.HasSuffix(started.Next.Command, " debug continue --incident-dir "+recoveryArgument(started.IncidentDir)) {
		t.Fatalf("linked start exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	for path, mode := range map[string]os.FileMode{started.IncidentDir: 0o700, filepath.Join(started.IncidentDir, debugIncidentBundleName): 0o600} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != mode {
			t.Fatalf("expected %q mode %o: %v %v", path, mode, info, err)
		}
	}
	originalPath := filepath.Join(started.IncidentDir, debugIncidentBundleName)
	original, err := os.ReadFile(originalPath)
	if err != nil {
		t.Fatal(err)
	}
	stagingReady.Store(true)
	out.Reset()
	code = Run([]string{"--json", "debug", "continue", "--latest", "--actionable"})
	var continued debugIncidentContinuation
	if err := json.Unmarshal(out.Bytes(), &continued); err != nil || code != 0 || continued.ActionTaken != "resume_capture" ||
		continued.IncidentDir != started.IncidentDir || continued.State != "baseline_ready" ||
		continued.Route == nil || continued.Route.Path != "/checkout" || continued.Next.Kind != "verify" ||
		continued.Investigation == nil || continued.Investigation.LatencyMS != latencyMS ||
		!strings.HasSuffix(continued.Investigation.Command, " debug requests inspect -- checkout "+slowRequest) {
		t.Fatalf("continue from quick capture exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	if data, err := os.ReadFile(originalPath); err != nil || !bytes.Equal(data, original) {
		t.Fatalf("continue changed the original capture: %v", err)
	}
	baseline, err := readDebugBundleReview(filepath.Join(started.IncidentDir, debugIncidentResumedBaseline))
	if err != nil {
		t.Fatalf("continue did not save a baseline: %v", err)
	}
	out.Reset()
	code = Run([]string{"--json", "debug", "investigate", "--latest"})
	var investigated debugInvestigateReceipt
	if err := json.Unmarshal(out.Bytes(), &investigated); err != nil || code != 0 ||
		investigated.SchemaVersion != debugInvestigateSchema || investigated.IncidentDir != started.IncidentDir ||
		investigated.Scope != "staging" || investigated.Investigation == nil || investigated.Investigation.RequestID != slowRequest ||
		investigated.Result.Status != "available" || investigated.Result.Request == nil || investigated.Result.SavedEvidence != nil ||
		investigated.Result.Request.Selection.RequestID != slowRequest || investigated.Result.Request.Evidence.Request.ID != slowRequest {
		t.Fatalf("inspect the retained slow request exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	evidenceNotFound.Store(new("request telemetry not found"))
	out.Reset()
	code = Run([]string{"--json", "debug", "investigate", "--incident-dir", started.IncidentDir})
	investigated = debugInvestigateReceipt{}
	if err := json.Unmarshal(out.Bytes(), &investigated); err != nil || code != 0 ||
		investigated.IncidentDir != started.IncidentDir || investigated.Investigation == nil ||
		investigated.Investigation.RequestID != slowRequest || investigated.Result.Status != "evidence_expired" ||
		investigated.Result.Request != nil || investigated.Result.Message == "" {
		t.Fatalf("retain the expired request lead exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	saved := investigated.Result.SavedEvidence
	if saved == nil || !saved.CapturedAt.Equal(baseline.CapturedAt) ||
		saved.Route != (api.DebugRouteSelector{Method: "POST", Path: "/checkout"}) || saved.Request == nil ||
		saved.Request.RequestID != slowRequest || saved.Request.HTTPStatus != 200 ||
		saved.Request.LatencyMS == nil || *saved.Request.LatencyMS != latencyMS ||
		saved.Request.GuestMS == nil || *saved.Request.GuestMS != 620 || !saved.Request.SpansTruncated {
		t.Fatalf("missing captured evidence for expired request: %s", &out)
	}
	out.Reset()
	if code := Run([]string{"debug", "investigate", "--latest"}); code != 0 ||
		!strings.Contains(out.String(), "no longer retained") ||
		!strings.Contains(out.String(), "Saved evidence (captured "+baseline.CapturedAt.UTC().Format(time.RFC3339)) ||
		!strings.Contains(out.String(), "Retained guest duration 620 ms") ||
		!strings.Contains(out.String(), "Span evidence was truncated at capture time.") {
		t.Fatalf("show captured evidence exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	evidenceNotFound.Store(new("no such API route"))
	out.Reset()
	stderr.Reset()
	if code := Run([]string{"debug", "investigate", "--incident-dir", started.IncidentDir}); code != 4 ||
		out.Len() != 0 || !strings.Contains(stderr.String(), "no such API route") {
		t.Fatalf("unavailable debugger API exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	evidenceNotFound.Store(nil)
	out.Reset()
	if code := Run([]string{"debug", "start", "--app", "checkout", "--env", "production"}); code != 0 ||
		!strings.Contains(out.String(), "Saved incident to") || !strings.Contains(out.String(), "checkout (production) — baseline ready") ||
		!strings.Contains(out.String(), "Where to look first  Retained slow request") ||
		!strings.Contains(out.String(), "debug requests inspect -- checkout "+slowRequest) || !strings.Contains(out.String(), "  Next ") {
		t.Fatalf("explicit start exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	out.Reset()
	if code := Run([]string{"debug", "start", "--app", "missing"}); code != 4 || out.Len() != 0 {
		t.Fatalf("failed capture exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	if dirs, err := filepath.Glob(filepath.Join(root, "gregale-incident-*")); err != nil || len(dirs) != 2 {
		t.Fatalf("expected two distinct successful capture directories: %v %v", dirs, err)
	}

	t.Setenv("FAAS_TOKEN", "")
	beforeOffline := apiCalls.Load()
	out.Reset()
	code = Run([]string{"--json", "debug", "investigate", "--latest", "--offline"})
	investigated = debugInvestigateReceipt{}
	if err := json.Unmarshal(out.Bytes(), &investigated); err != nil || code != 0 ||
		investigated.IncidentDir != started.IncidentDir || investigated.Scope != "staging" ||
		investigated.Result.Status != "saved_only" || investigated.Result.Request != nil ||
		investigated.Result.SavedEvidence == nil || investigated.Result.SavedEvidence.Request == nil ||
		investigated.Result.SavedEvidence.Request.RequestID != slowRequest ||
		!investigated.Result.SavedEvidence.CapturedAt.Equal(baseline.CapturedAt) || apiCalls.Load() != beforeOffline {
		t.Fatalf("offline linked investigation exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	out.Reset()
	t.Setenv("FAAS_API", "http://offline.example.invalid")
	code = Run([]string{"--json", "debug", "incidents", "--app", "checkout", "--environment", "staging"})
	var list debugIncidentList
	if err := json.Unmarshal(out.Bytes(), &list); err != nil || code != 0 || len(list.Incidents) != 1 ||
		list.Incidents[0].IncidentDir != started.IncidentDir || list.Incidents[0].Next.Kind != continued.Next.Kind {
		t.Fatalf("saved incident discovery exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}

	directory, err := openDebugIncidentDirectory(started.IncidentDir, false)
	if err != nil {
		t.Fatal(err)
	}
	defer directory.root.Close()
	verification := newDebugVerificationReport(baseline.baseline, false, "")
	measurement := verification.Latency.Regressed
	measurement.WindowStart, measurement.WindowEnd = measurement.WindowEnd, measurement.WindowEnd.Add(api.AppHealthMetricsWindow)
	measurement.P95MS = 110
	verification.Latency.Current = &measurement
	verification.CheckedAt = measurement.WindowEnd.Add(time.Second)
	verification.Verdict, verification.Reason, verification.Summary = "recovered", "latency_recovered", "The route p95 recovered."
	verification.IncidentSHA256 = baseline.incidentDigest
	if _, err := directory.appendReport(verification); err != nil {
		t.Fatal(err)
	}

	t.Setenv("FAAS_API", srv.URL)
	handoffArgs := []string{"debug", "handoff", "--latest"}
	out.Reset()
	stderr.Reset()
	code = Run(append([]string{"--json"}, handoffArgs...))
	var handoff debugHandoffReport
	if err := json.Unmarshal(out.Bytes(), &handoff); err != nil || code != 0 ||
		handoff.Incident.Scope != "staging" || !handoff.Incident.CapturedAt.Equal(baseline.CapturedAt) ||
		handoff.Investigation == nil || handoff.Investigation.RequestID != slowRequest || handoff.Investigation.Command != "" ||
		handoff.SavedEvidence == nil || !handoff.SavedEvidence.CapturedAt.Equal(baseline.CapturedAt) ||
		handoff.SavedEvidence.Request == nil || !handoff.SavedEvidence.Request.SpansTruncated ||
		handoff.Latest == nil || handoff.Latest.Verdict != "recovered" || handoff.Latest.Capture != debugIncidentResumedBaseline ||
		strings.Contains(out.String(), started.IncidentDir) || apiCalls.Load() != beforeOffline {
		t.Fatalf("latest handoff exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	out.Reset()
	if code := Run(handoffArgs); code != 0 ||
		!strings.Contains(out.String(), "## Where to look first\n\n**Retained slow request**") ||
		!strings.Contains(out.String(), "**Saved evidence** captured "+baseline.CapturedAt.Format(time.RFC3339Nano)) ||
		!strings.Contains(out.String(), "- Retained guest duration 620 ms") ||
		!strings.Contains(out.String(), "- Span evidence was truncated at capture time.") ||
		!strings.Contains(out.String(), "## Latest verification\n\n**recovered**") || apiCalls.Load() != beforeOffline {
		t.Fatalf("markdown handoff exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	testDebugIncidentArchiveRoundTrip(t, started.IncidentDir, handoff, &out, &stderr)
	if apiCalls.Load() != beforeOffline {
		t.Fatal("incident export, import, and review must run offline")
	}
}
