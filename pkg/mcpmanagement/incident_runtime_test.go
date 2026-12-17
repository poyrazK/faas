package mcpmanagement

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/events"
)

// Keep the route alert fixed. Only the recorded requests, runtime events
// and scope vary. Exercise the public capture action in both projections.
func TestAgentWorkflowRuntimeCorrelation(t *testing.T) {
	for _, tc := range []struct{ mode, reason string }{
		{"oom", "workload_oom"},
		{"liveness", "liveness_teardown"},
		{"all oom", "workload_oom"},
		{"all liveness", "liveness_teardown"},
		{"duplicate", "workload_oom"},
		{"no sizes", "workload_oom"},
		{"paired measurements", "workload_oom"},
		{"healthy control", "workload_oom"},
		{"previous release failing", "workload_oom"},
		{"service", "workload_oom"},
		{"service liveness", "liveness_teardown"},
		{"default scope", "workload_oom"},
		{"late representative", "liveness_teardown"},
		{"overlapping instances", "workload_oom"},
		{"no events", ""},
		{"single event", "insufficient_overlap"},
		{"two events", "insufficient_overlap"},
		{"one instance", "single_instance"},
		{"shared instance liveness", "single_instance"},
		{"mixed", "competing_signals"},
		{"different instance", "events_unverified"},
		{"wrong release", "events_unverified"},
		{"wrong app", "events_unverified"},
		{"unknown kind", "events_unverified"},
		{"transition alias", "events_unverified"},
		{"restart alias", "events_unverified"},
		{"negative peak", "events_unverified"},
		{"negative plan", "events_unverified"},
		{"before window", "events_unverified"},
		{"window end", "events_unverified"},
		{"conflicting records", "events_unverified"},
		{"overflow", "events_unverified"},
		{"after completion", "no_request_overlap"},
		{"at completion", "no_request_overlap"},
		{"prior to start", "no_request_overlap"},
		{"wrong clock direction", "no_request_overlap"},
		{"success on lost instance", "successful_control"},
		{"missing control timing", "control_unverified"},
		{"mismatched control", "control_unverified"},
		{"coarse clock", "incomplete_sample"},
		{"missing instance", "incomplete_sample"},
		{"invalid instance", "incomplete_sample"},
		{"zero latency", "incomplete_sample"},
		{"aggregate", "incomplete_sample"},
		{"wrong request", "incomplete_sample"},
		{"wrong method", "incomplete_sample"},
		{"wrong status", "incomplete_sample"},
		{"sparse", "incomplete_sample"},
		{"outside observation", "incomplete_sample"},
		{"at start", "workload_oom"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			named := tc.mode != "default scope"
			f, base := newIncidentSignalsFixture(t, named)
			f.mode.Store("both")
			args := appArgs{App: "alpha"}
			if named {
				args.Project, args.Environment = "shop", "staging"
			}
			var endUnix atomic.Int64
			var reads, writes atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					writes.Add(1)
					http.Error(w, "write", http.StatusMethodNotAllowed)
					return
				}
				enc := json.NewEncoder(w)
				q := r.URL.Query()
				switch r.URL.Path {
				case "/v1/apps/alpha":
					app := api.AppResponse{ID: "app-one", Slug: "alpha", ProjectID: "project-one"}
					if serviceRuntimeFixture(tc.mode) {
						app.Manifest.ExecutionMode = api.ExecutionModeService
					}
					_ = enc.Encode(app)
				case "/v1/apps/alpha/debug/requests/route-recovery":
					reads.Add(1)
					if q.Get("include_runtime") != "true" || q.Get("compare_success") != "true" || q.Get("environment") != args.Environment || q.Get("path") != "/checkout" {
						t.Errorf("wrong scope or missing opt-in: %s", r.URL)
					}
					end, _ := time.Parse(time.RFC3339, q.Get("until"))
					endUnix.Store(end.Unix())
					e, _ := runtimeFixture(end, tc.mode)
					_ = enc.Encode(e)
				default:
					if id, ok := strings.CutPrefix(r.URL.Path, "/v1/apps/alpha/debug/requests/runtime-"); ok {
						i, err := strconv.Atoi(strings.TrimSuffix(id, "/evidence"))
						if err != nil || i < 1 || i > 6 {
							t.Errorf("bad request %q", id)
							return
						}
						_, requests := runtimeFixture(time.Unix(endUnix.Load(), 0).UTC(), tc.mode)
						_ = enc.Encode(api.DebugRequestEvidenceResponse{Request: requests[i-1]})
						return
					}
					base.Config.Handler.ServeHTTP(w, r)
				}
			}))
			defer server.Close()
			c, ctx := connectConfiguredTestServer(t, server, Options{APIBase: server.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose, ToolsetOperate}}, "2026-07-28")
			for _, compact := range []bool{false, true} {
				reads.Store(0)
				scan := callTool(t, ctx, c, scanIncidentSignalsTool, args, false)
				findings := decodeField[[]incidentSignal](t, scan, "findings")
				if len(findings) != 2 || reads.Load() != 0 {
					t.Fatal("scan read runtime details or missed alert")
				}
				capture := findings[0].Capture
				capture.Arguments["compact"] = compact
				res := callTool(t, ctx, c, capture.Tool, capture.Arguments, false)
				d := decodeField[incidentDiagnosis](t, res, "diagnosis")
				route := decodeField[RouteIncident](t, res, "route")
				p := route.Runtime
				first := "inspect_request"
				switch tc.reason {
				case "workload_oom":
					first = "review_memory"
				case "liveness_teardown":
					first = "inspect_liveness"
				}
				ranked := checkIncidentActions(t, res, first)
				if first == "review_memory" {
					top := ranked.RankedActions[0]
					if len(ranked.RankedActions) != 2 || ranked.RankedActions[1].Code != "inspect_memory" || top.Arguments["expected_app_id"] != "app-one" ||
						top.Arguments["expected_current_deployment_id"] != "current-release" ||
						top.Arguments["ram_mb"] != nil || !slices.Equal(top.RequiredInputs, []string{"ram_mb", "reason"}) ||
						named && (top.Arguments["project"] != "shop" || top.Arguments["environment"] != "staging" || top.Arguments["expected_environment_id"] != "env-stage") ||
						!named && top.Arguments["expected_environment_id"] != nil {
						t.Fatalf("invalid scale review: %+v", ranked)
					}
				}
				if reads.Load() != 1 || writes.Load() != 0 {
					t.Fatalf("reads=%d writes=%d", reads.Load(), writes.Load())
				}
				if (p == nil) != (tc.reason == "") || p != nil && (p.Reason != tc.reason || !slices.Contains(d.Evidence, "/route/runtime") || !slices.Contains(d.Evidence, "/request_window") || len(res["request_window"]) == 0) {
					t.Fatalf("compact=%v expected %q, runtime=%+v diagnosis=%+v", compact, tc.reason, p, d)
				}
				if tc.reason == "workload_oom" || tc.reason == "liveness_teardown" {
					requestID := "runtime-1"
					if tc.mode == "late representative" {
						requestID = "runtime-3"
					}
					if p.Status != "correlated" || p.SampleCount != 5 || p.TimedRequests != 5 ||
						d.Status != "hypothesis" || d.Hypothesis != tc.reason || d.Confidence != "moderate" ||
						d.Next == nil || d.Next.Tool != "gregale_get_request_evidence" || d.Next.Arguments["request_id"] != requestID || d.Next.Arguments["app"] != "alpha" {
						t.Fatalf("incorrect diagnosis %+v, evidence %+v, next %+v", d, p, d.Next)
					}
					count := 3
					if strings.HasPrefix(tc.mode, "all ") {
						count = 5
					}
					if p.OOMRequests+p.LivenessRequests != count || p.OOMInstances+p.LivenessInstances != count {
						t.Fatalf("bad counts %+v", p)
					}
					if tc.mode == "paired measurements" && (p.PeakMB != 524 || p.PlanMB != 512 || !strings.Contains(d.Summary, "524 MB")) {
						t.Fatalf("mixed observations %+v", p)
					}
				} else if d.Hypothesis != "" || d.Confidence != "" || d.Status != "symptom_only" || p != nil && p.Status != "inconclusive" {
					t.Fatalf("unsupported attribution %+v", d)
				}
				if tc.mode == "success on lost instance" && (len(d.Counterevidence) == 0 || route.RequestComparison == nil || !slices.Contains(d.Evidence, "/route/request_comparison")) {
					t.Fatalf("missing counterevidence %+v", d)
				}
				if tc.mode == "previous release failing" && d.RollbackAssessment.Status != "previous_release_also_failing" {
					t.Fatalf("lost comparison %+v", d)
				}
				if strings.Contains(string(res["route"]), "private-instance") || strings.Contains(string(res["diagnosis"]), "private-instance") {
					t.Fatal("leaked raw event identity")
				}
			}
		})
	}
}

func serviceRuntimeFixture(mode string) bool {
	return strings.HasPrefix(mode, "service") || mode == "wrong clock direction"
}

func runtimeFixture(end time.Time, mode string) (api.DebugRouteRecoveryEvidence, []api.DebugTelemetryRequestItem) {
	const release = "current-release"
	e := api.DebugRouteRecoveryEvidence{AppID: "app-one", ProjectID: "project-one", Scope: "staging", EnvironmentID: "env-stage", Route: api.DebugRouteSelector{Method: "POST", Path: "/checkout"}, WindowStart: end.Add(-api.AppHealthMetricsWindow), WindowEnd: end, ServingDeploymentIDs: []string{release}, Coverage: "observed_only", RequestCount: 100, ServerErrors: 18, RolloutComparison: rolloutComparisonFixture(end, release)}
	if mode == "default scope" {
		e.Scope, e.ProjectID, e.EnvironmentID = "default", "", ""
	}
	if mode == "previous release failing" {
		e.RolloutComparison.Before.ServerErrors = 13
	}
	requests := make([]api.DebugTelemetryRequestItem, 6)
	shared := mode == "one instance" || mode == "shared instance liveness"
	for i := 1; i <= 6; i++ {
		at := end.Add(-time.Duration(i) * time.Second)
		instance := fmt.Sprintf("private-instance-%d", i)
		if shared || mode == "overlapping instances" {
			at = end.Add(-time.Second)
			if shared {
				instance = "private-instance-1"
			}
		}
		if i == 5 && mode == "coarse clock" {
			at = end.Add(-time.Minute)
		}
		if i == 5 && mode == "outside observation" {
			at = e.WindowStart.Add(50 * time.Millisecond)
		}
		if i == 6 && mode == "success on lost instance" {
			at, instance = end.Add(-980*time.Millisecond), "private-instance-1"
		}
		id := fmt.Sprintf("runtime-%d", i)
		r := api.DebugTelemetryRequestItem{ID: id, DeploymentID: release, Route: "POST /checkout", Method: "POST", Status: 503, Count: 1, ReceivedAt: at.Format(time.RFC3339Nano), LatencyMS: 200, InstanceID: instance}
		if i == 6 {
			r.Status = 200
			switch mode {
			case "missing control timing", "mismatched control", "healthy control", "success on lost instance":
				e.SuccessfulSample = &api.DebugRouteSuccessfulSample{FailureRequestID: "runtime-1", RequestID: id, DeploymentID: release, Status: 200, ReceivedAt: at}
				if mode == "missing control timing" {
					r.LatencyMS = 0
				}
				if mode == "mismatched control" {
					e.SuccessfulSample.FailureRequestID = "runtime-2"
				}
			}
		} else {
			e.FailureSamples = append(e.FailureSamples, api.DebugRouteRecoveryExample{RequestID: id, DeploymentID: release, Status: 503, ReceivedAt: at})
		}
		if i == 5 {
			switch mode {
			case "missing instance":
				r.InstanceID = ""
			case "invalid instance":
				r.InstanceID = "../unsafe"
			case "zero latency":
				r.LatencyMS = 0
			case "aggregate":
				r.Count = 2
			case "wrong request":
				r.ID = "foreign"
			case "wrong method":
				r.Method = "GET"
			case "wrong status":
				r.Status = 504
			}
		}
		requests[i-1] = r
	}
	for i, r := range requests[:5] {
		if mode == "late representative" {
			if i < 2 {
				continue
			}
		} else if i >= 3 && !strings.HasPrefix(mode, "all ") {
			break
		}
		if shared && i > 0 {
			break
		}
		at, _ := time.Parse(time.RFC3339Nano, r.ReceivedAt)
		ev := api.DebugRouteRuntimeEvent{Kind: events.InstanceWorkloadOOMFailed, At: at.Add(-100 * time.Millisecond), AppID: e.AppID, DeploymentID: release, InstanceID: r.InstanceID, PeakMB: 268, PlanMB: 256}
		if strings.HasPrefix(mode, "service") {
			ev.At = at.Add(100 * time.Millisecond)
		}
		if strings.Contains(mode, "liveness") || mode == "late representative" || mode == "mixed" && i == 2 {
			ev.Kind, ev.PeakMB, ev.PlanMB = events.InstanceLivenessFailed, 0, 0
		}
		switch mode {
		case "no sizes":
			ev.PeakMB, ev.PlanMB = 0, 0
		case "paired measurements":
			if i == 1 {
				ev.PeakMB, ev.PlanMB = 524, 512
			} else {
				ev.PlanMB = 1024
			}
		case "prior to start":
			ev.At = at.Add(-201 * time.Millisecond)
		case "at start":
			ev.At = at.Add(-200 * time.Millisecond)
		case "after completion":
			ev.At = at.Add(time.Millisecond)
		case "at completion":
			ev.At = at
		}
		e.RuntimeEvents = append(e.RuntimeEvents, ev)
	}
	first := &e.RuntimeEvents[0]
	switch mode {
	case "different instance":
		first.InstanceID = "foreign"
	case "wrong release":
		first.DeploymentID = "old"
	case "wrong app":
		first.AppID = "foreign"
	case "unknown kind":
		first.Kind = "private"
	case "transition alias":
		first.Kind = "liveness_failed"
	case "restart alias":
		first.Kind = events.InstanceLivenessRestarted
	case "negative peak":
		first.PeakMB = -1
	case "negative plan":
		first.PlanMB = -1
	case "before window":
		first.At = e.WindowStart.Add(-time.Second)
	case "window end":
		first.At = e.WindowEnd
	case "duplicate":
		e.RuntimeEvents = append(e.RuntimeEvents, *first)
	case "conflicting records":
		other := *first
		other.At = other.At.Add(time.Millisecond)
		e.RuntimeEvents = append(e.RuntimeEvents, other)
	case "overflow":
		for len(e.RuntimeEvents) < 7 {
			e.RuntimeEvents = append(e.RuntimeEvents, e.RuntimeEvents[0])
		}
	case "no events":
		e.RuntimeEvents = nil
	case "single event":
		e.RuntimeEvents = e.RuntimeEvents[:1]
	case "two events":
		e.RuntimeEvents = e.RuntimeEvents[:2]
	case "sparse":
		e.FailureSamples = e.FailureSamples[:2]
	}
	return e, requests
}

func TestIncidentRuntimePostgresAlternative(t *testing.T) {
	next := &Recovery{Tool: postgresIncidentTool}
	r := &RouteIncident{Postgres: &incidentPostgresEvidence{Status: "correlated", Reason: "postgresql_connection_limit", next: next, SampleCount: 5, ConnectionMatches: 3},
		Runtime: &incidentRuntimeEvidence{Status: "correlated", Reason: "workload_oom", SampleCount: 5, OOMRequests: 3, OOMInstances: 3}}
	d := &incidentDiagnosis{Status: "hypothesis", Hypothesis: "database_error"}
	d.assessPostgres(r.Postgres)
	d.assessRuntime(r)
	if d.Hypothesis != "postgresql_connection_limit" || d.Next != next || len(d.Counterevidence) == 0 ||
		!slices.Contains(d.Evidence, "/route/runtime") || !slices.Contains(d.Evidence, "/route/postgres") {
		t.Fatalf("runtime evidence replaced a concurrent database lead %+v", d)
	}
}
