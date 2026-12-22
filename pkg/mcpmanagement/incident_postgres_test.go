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
)

const (
	correlationDatabase = "15a70ae6-e77e-4b8b-9787-8496c6576974"
	correlationBinding  = "6169b479-db1a-4365-a0bb-09045d448113"
	correlationOther    = "3fa36dd8-589c-424e-851b-3c0037089630"
)

// All cases present the same route and 18/100 alert. Vary only the retained
// calls, binding, scope or error history behind the capture action.
func TestAgentWorkflowPostgresCorrelation(t *testing.T) {
	for _, tc := range []struct {
		mode, reason       string
		inventory, history int32
	}{
		{"connections", "postgresql_connection_limit", 2, 1},
		{"locks", "postgresql_lock_contention", 2, 1},
		{"deadlocks", "postgresql_lock_contention", 2, 1},
		{"managed", "postgresql_connection_limit", 2, 1},
		{"postgres alias", "postgresql_connection_limit", 2, 1},
		{"generic error", "postgresql_connection_limit", 2, 1},
		{"healthy control", "postgresql_connection_limit", 2, 1},
		{"app restricted", "postgresql_connection_limit", 2, 1},
		{"preexisting", "postgresql_connection_limit", 2, 1},
		{"runtime overlap", "postgresql_connection_limit", 2, 1},
		{"post completion span", "", 0, 0},
		{"unrelated SQL", "no_pressure_errors", 2, 1},
		{"empty", "no_pressure_errors", 2, 1},
		{"outside calls", "no_unique_overlap", 2, 1},
		{"same request", "insufficient_overlap", 2, 1},
		{"concurrent", "no_unique_overlap", 2, 1},
		{"competing", "competing_signals", 2, 1},
		{"wrong event binding", "history_unavailable", 2, 1},
		{"wrong database", "history_unavailable", 2, 1},
		{"wrong window", "history_unavailable", 2, 1},
		{"boundary event", "history_unavailable", 2, 1},
		{"invalid event", "history_unavailable", 2, 1},
		{"disabled", "history_unavailable", 2, 1},
		{"missing events", "history_unavailable", 2, 1},
		{"truncated history", "history_unavailable", 2, 1},
		{"partial retention", "history_unavailable", 2, 1},
		{"denied history", "history_unavailable", 1, 1},
		{"binding changed", "binding_changed", 2, 1},
		{"other environment", "binding_unverified", 1, 0},
		{"multiple bindings", "binding_unverified", 1, 0},
		{"rotating binding", "binding_unverified", 1, 0},
		{"missing binding", "binding_unverified", 1, 0},
		{"wrong app", "binding_unverified", 1, 0},
		{"shared timeout", "", 0, 0},
		{"shared error", "", 0, 0},
		{"mixed failures", "", 0, 0},
		{"minority", "", 0, 0},
		{"mysql", "", 0, 0},
		{"untimed", "", 0, 0},
		{"outside request", "", 0, 0},
		{"incomplete spans", "", 0, 0},
		{"no postgres grant", "", 0, 0},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			f, base := newIncidentSignalsFixture(t, true)
			f.mode.Store("both")
			var stock, history, writes atomic.Int32
			var endUnix atomic.Int64
			route := api.DebugRouteSelector{Method: "POST", Path: "/checkout"}
			sampleTime := func(end time.Time, i int) time.Time {
				if tc.mode == "concurrent" {
					i = 1
				}
				return end.Add(-time.Duration(i) * time.Second)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					writes.Add(1)
					http.Error(w, "no writes", 405)
					return
				}
				end := time.Unix(endUnix.Load(), 0).UTC()
				enc := json.NewEncoder(w)
				q := r.URL.Query()
				switch r.URL.Path {
				case "/v1/apps/alpha/debug/requests/route-recovery":
					end, _ = time.Parse(time.RFC3339, q.Get("until"))
					endUnix.Store(end.Unix())
					cmp := rolloutComparisonFixture(end, "current-release")
					if tc.mode == "preexisting" {
						cmp.Before.ServerErrors = 13
					}
					e := api.DebugRouteRecoveryEvidence{AppID: "app-one", ProjectID: "project-one", Scope: "staging", EnvironmentID: "env-stage", Route: route, WindowStart: end.Add(-api.AppHealthMetricsWindow), WindowEnd: end, ServingDeploymentIDs: []string{"current-release"}, Coverage: "observed_only", RequestCount: 100, ServerErrors: 18, RolloutComparison: cmp}
					for i := 1; i <= 5; i++ {
						e.FailureSamples = append(e.FailureSamples, api.DebugRouteRecoveryExample{RequestID: fmt.Sprintf("sample-%d", i), DeploymentID: "current-release", Status: 503, ReceivedAt: sampleTime(end, i)})
						if tc.mode == "runtime overlap" && i <= 3 {
							e.RuntimeEvents = append(e.RuntimeEvents, api.DebugRouteRuntimeEvent{At: sampleTime(end, i).Add(-20 * time.Millisecond),
								AppID: e.AppID, DeploymentID: "current-release", InstanceID: fmt.Sprintf("instance-%d", i), Kind: "instances.workload_oom_failed"})
						}
					}
					if strings.HasPrefix(tc.mode, "shared ") || tc.mode == "healthy control" {
						e.SuccessfulSample = &api.DebugRouteSuccessfulSample{FailureRequestID: "sample-1", RequestID: "sample-6", DeploymentID: "current-release", Status: 200, ReceivedAt: sampleTime(end, 6)}
					}
					_ = enc.Encode(e)
				case "/v1/apps/alpha/resource-inventory":
					n := stock.Add(1)
					if q.Get("kind") != "databases" || q.Get("environment") != "staging" {
						t.Errorf("wrong scope %s", r.URL)
					}
					limit, _ := strconv.Atoi(q.Get("limit"))
					binding := &api.AppResourceInventoryBinding{ID: correlationBinding, DatabaseID: correlationDatabase, AppID: "app-one", Scope: "staging", Access: "read_write", State: "ready", EnvironmentKey: "PRIVATE_BINDING_KEY"}
					page := api.AppResourceInventoryResponse{SchemaVersion: 1, AppID: "app-one", ProjectID: "project-one", EnvironmentID: "env-stage", Scope: "staging", Kind: "databases", Limit: limit, GeneratedAt: time.Now(), Items: []api.AppResourceInventoryItem{{ID: correlationDatabase, AppID: "app-one", Scope: "staging", Name: "private-database", State: "ready", Region: "test", PostgresMajor: 17, Binding: binding}}}
					switch tc.mode {
					case "wrong app":
						binding.AppID = "foreign-app"
					case "other environment":
						page.EnvironmentID = "env-other"
					case "binding changed":
						if n > 1 {
							binding.ID = correlationOther
						}
					case "rotating binding":
						binding.RotationPending = true
					case "missing binding":
						page.Items = []api.AppResourceInventoryItem{}
					case "multiple bindings":
						duplicate := page.Items[0]
						other := *binding
						other.ID = correlationOther
						duplicate.Binding = &other
						page.Items = append(page.Items, duplicate)
					}
					page.Total = int64(len(page.Items))
					_ = enc.Encode(page)
				case "/v1/postgres/databases/" + correlationDatabase + "/errors":
					history.Add(1)
					from := end.Add(-api.AppHealthMetricsWindow)
					if q.Get("from") != from.Format(time.RFC3339) || q.Get("until") != end.Format(time.RFC3339) || q.Get("binding") != correlationBinding || q.Get("limit") != "100" {
						t.Errorf("unbounded read %s", r.URL)
					}
					h := api.ManagedPostgresErrorHistory{DatabaseID: correlationDatabase, Enabled: true, Since: from, Until: &end, RetentionStatus: "retained", Events: []api.ManagedPostgresQueryError{}}
					for i := 1; i <= 3; i++ {
						event := api.ManagedPostgresQueryError{BindingID: correlationBinding, ObservedAt: sampleTime(end, i).Add(-50 * time.Millisecond), Severity: "ERROR", SQLState: "53300"}
						switch tc.mode {
						case "locks":
							event.SQLState = "55P03"
						case "deadlocks":
							event.SQLState = "40P01"
						case "unrelated SQL":
							event.SQLState = "23505"
						case "outside calls":
							event.ObservedAt = from.Add(time.Second)
						case "same request":
							event.ObservedAt = sampleTime(end, 1).Add(-time.Duration(i+10) * time.Millisecond)
						case "competing":
							if i == 3 {
								event.SQLState = "55P03"
							}
						case "wrong event binding":
							if i == 3 {
								event.BindingID = correlationOther
							}
						case "wrong database":
							h.DatabaseID = correlationOther
						case "wrong window":
							h.Since = from.Add(-time.Minute)
						case "boundary event":
							event.ObservedAt = end
						case "invalid event":
							event.SQLState = "private-query"
						case "disabled":
							h.Enabled = false
						case "truncated history":
							h.HasMore = true
						case "partial retention":
							h.RetentionStatus = "partial"
						case "denied history":
							http.Error(w, "private-query", http.StatusForbidden)
							return
						case "empty":
							continue
						case "missing events":
							h.Events = nil
							continue
						}
						h.Events = append(h.Events, event)
					}
					_ = enc.Encode(h)
				default:
					if id, ok := strings.CutPrefix(r.URL.Path, "/v1/apps/alpha/debug/requests/sample-"); ok {
						i, _ := strconv.Atoi(strings.TrimSuffix(id, "/evidence"))
						at := sampleTime(end, i)
						status := 503
						if i == 6 {
							status = 200
						}
						req := api.DebugTelemetryRequestItem{ID: fmt.Sprintf("sample-%d", i), DeploymentID: "current-release", Route: "POST /checkout", Method: "POST", Status: status, Count: 1, ReceivedAt: at.Format(time.RFC3339Nano), LatencyMS: 150}
						span := api.DebugTelemetrySpan{Status: "error", ErrorType: "QueryTimeout", DependencyKind: "postgresql", DependencyType: "app_dependency", DependencyName: "private-operation", StartTime: at.Add(-100 * time.Millisecond).Format(time.RFC3339Nano), EndTime: at.Format(time.RFC3339Nano), DurationNanos: uint64(100 * time.Millisecond)}
						if tc.mode == "mysql" || tc.mode == "minority" && i > 2 {
							span.DependencyKind = "mysql"
						}
						if tc.mode == "managed" {
							span.DependencyKind = "managed_postgres"
							span.DependencyType = "managed_binding"
						}
						if tc.mode == "postgres alias" {
							span.DependencyKind = "postgres"
						}
						if tc.mode == "runtime overlap" {
							req.InstanceID = fmt.Sprintf("instance-%d", i)
						}
						if tc.mode == "post completion span" {
							span.StartTime = at.Format(time.RFC3339Nano)
							span.EndTime = at.Add(100 * time.Millisecond).Format(time.RFC3339Nano)
						}
						if tc.mode == "generic error" || tc.mode == "shared error" || tc.mode == "mixed failures" && i == 5 {
							span.ErrorType = "QueryFailed"
						}
						if tc.mode == "healthy control" && i == 6 {
							span.Status, span.ErrorType = "ok", ""
						}
						if tc.mode == "untimed" {
							span.StartTime = ""
						}
						if tc.mode == "outside request" {
							span.StartTime = at.Add(-time.Second).Format(time.RFC3339Nano)
							span.EndTime = at.Add(-900 * time.Millisecond).Format(time.RFC3339Nano)
						}
						_ = enc.Encode(api.DebugRequestEvidenceResponse{Request: req, Spans: []api.DebugTelemetrySpan{span, span}, SpansTruncated: tc.mode == "incomplete spans"})
						return
					}
					base.Config.Handler.ServeHTTP(w, r)
				}
			}))
			defer server.Close()
			opts := Options{APIBase: server.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose}}
			if tc.mode == "app restricted" {
				opts.AllowedApps = map[string]string{"alpha": "app-one"}
			}
			if tc.mode == "no postgres grant" {
				opts.Environments = &EnvironmentConsent{Named: map[string]EnvironmentGrant{"shop/staging": {Project: "shop", ProjectID: "project-one", Environment: "staging", EnvironmentID: "env-stage", Apps: map[string]string{"alpha": "app-one"}}}, RequestReadApps: map[string]string{"alpha": "app-one"}}
			}
			c, ctx := connectConfiguredTestServer(t, server, opts, "2026-07-28")
			for i, compact := range []bool{false, true} {
				stock.Store(0)
				history.Store(0)
				scan := callTool(t, ctx, c, scanIncidentSignalsTool, appArgs{App: "alpha", Project: "shop", Environment: "staging"}, false)
				findings := decodeField[[]incidentSignal](t, scan, "findings")
				if len(findings) != 2 || stock.Load() != 0 || history.Load() != 0 {
					t.Fatal("unexpected scan or eager database reads")
				}
				input := findings[0].Capture.Arguments
				input["compact"] = compact
				res := callTool(t, ctx, c, findings[0].Capture.Tool, input, false)
				d := decodeField[incidentDiagnosis](t, res, "diagnosis")
				r := decodeField[RouteIncident](t, res, "route")
				p := r.Postgres
				first := "inspect_request"
				if strings.HasPrefix(tc.reason, "postgresql_") {
					first = "inspect_database"
				}
				ranked := checkIncidentActions(t, res, first)
				if first == "inspect_database" && ranked.RankedActions[0].Arguments["database"] != correlationDatabase {
					t.Fatalf("unbound follow-up: %+v", ranked)
				}
				if tc.mode == "runtime overlap" && (len(ranked.RankedActions) != 2 || ranked.RankedActions[1].Code != "inspect_memory") {
					t.Fatalf("conflicting evidence should prompt both inspections: %+v", ranked)
				}
				if stock.Load() != tc.inventory || history.Load() != tc.history || writes.Load() != 0 {
					t.Fatalf("view %d inventory=%d history=%d writes=%d diagnosis=%+v pg=%+v", i, stock.Load(), history.Load(), writes.Load(), d, p)
				}
				if (p == nil) != (tc.reason == "") || p != nil && (p.Reason != tc.reason || !slices.Contains(d.Evidence, "/route/postgres")) {
					t.Fatalf("view %d expected %q got %+v, %+v", i, tc.reason, p, d)
				}
				if strings.HasPrefix(tc.mode, "shared ") && (d.Status != "symptom_only" || len(d.Counterevidence) == 0 ||
					r.RequestComparison == nil || len(r.RequestComparison.Dependencies) != 1 || !slices.Contains(d.Evidence, "/route/request_comparison")) {
					t.Fatalf("missed successful control: %+v", d)
				}
				if p != nil && (!slices.Contains(d.Evidence, "/request_window") || len(res["request_window"]) == 0) {
					t.Fatal("missing cited window")
				}
				if tc.mode == "preexisting" && d.RollbackAssessment.Status != "previous_release_also_failing" {
					t.Fatalf("changed rollback assessment: %+v", d)
				}
				if tc.mode == "runtime overlap" && (r.Runtime == nil || r.Runtime.Reason != "workload_oom" ||
					len(d.Counterevidence) == 0 || !slices.Contains(d.Evidence, "/route/runtime")) {
					t.Fatalf("lost simultaneous runtime evidence: %+v, %+v", r.Runtime, d)
				}
				if strings.HasPrefix(tc.reason, "postgresql_") {
					if d.Hypothesis != tc.reason || d.Confidence != "moderate" || p.Status != "correlated" || p.SampleCount != 5 || p.ConnectionMatches+p.LockMatches != 3 || d.Next == nil || d.Next.Tool != postgresIncidentTool || d.Next.Arguments["database"] != correlationDatabase || d.Next.Arguments["environment"] != "staging" || d.Next.Arguments["project"] != "shop" || (d.Next.Arguments["live_pressure"] == true) != (tc.mode != "app restricted") {
						t.Fatalf("wrong hypothesis or next action: %+v pg=%+v next=%+v", d, p, d.Next)
					}
				} else if d.Confidence == "moderate" || d.Next != nil && d.Next.Tool == postgresIncidentTool || p != nil && p.Status == "correlated" {
					t.Fatalf("unsupported diagnosis: %+v", d)
				}
				for _, private := range []string{correlationBinding, correlationOther, "private-query", "PRIVATE_BINDING_KEY", "private-database", "53300", "40P01", "55P03"} {
					if strings.Contains(string(res["route"]), private) || strings.Contains(string(res["diagnosis"]), private) {
						t.Fatalf("raw postgres data exposed: %s", private)
					}
				}
			}
		})
	}
}

func TestPostgresLatencyCorrelation(t *testing.T) {
	end := time.Now().UTC().Truncate(time.Minute)
	w := &scopedIncidentWindow{Start: end.Add(-api.AppHealthMetricsWindow), End: end}
	window := api.ManagedPostgresErrorHistoryWindow{DatabaseID: correlationDatabase, Binding: correlationBinding, From: w.Start, Until: w.End}
	at := end.Add(-time.Second)
	l := &RouteLatencyIncident{Current: api.DebugRouteLatencyWindow{WindowEnd: end}, Comparison: &RouteLatencyRequestComparison{Status: "available"}}
	route := &RouteIncident{Verdict: "regressed", Coverage: "observed_only", Latency: l}
	ev := api.DebugRequestEvidenceResponse{Request: api.DebugTelemetryRequestItem{ReceivedAt: at.Format(time.RFC3339Nano), LatencyMS: 500}, Spans: []api.DebugTelemetrySpan{{StartTime: at.Format(time.RFC3339Nano), EndTime: at.Add(400 * time.Millisecond).Format(time.RFC3339Nano), DurationNanos: uint64(400 * time.Millisecond), DependencyType: "app_dependency", DependencyKind: "postgresql"}}}
	ev.Spans[0].Status, ev.Spans[0].DependencyName = "ok", "private-operation"
	fast := ev.Spans[0]
	fast.DurationNanos = uint64(30 * time.Millisecond)
	other := ev.Spans[0]
	other.DependencyName = "unrelated"
	ev.Spans = append(ev.Spans, other)
	// Equal durations on two separate groups must not match by display label.
	l.Comparison.Dependency, _ = compareRouteLatencyDependency(ev.Spans, []api.DebugTelemetrySpan{fast, other})
	route.postgresCalls = appendPostgresCalls(nil, ev, 0, "", matchedPostgresLatency(l), api.ExecutionModeService)
	calls, p := postgresCandidate(route, w)
	if p == nil || len(calls) != 1 {
		t.Fatal("missing verified timing")
	}
	p.correlate(window, api.ManagedPostgresErrorHistory{DatabaseID: correlationDatabase, Since: w.Start, Until: &end, Enabled: true, RetentionStatus: "retained", Events: []api.ManagedPostgresQueryError{{BindingID: correlationBinding, ObservedAt: at.Add(100 * time.Millisecond), Severity: "ERROR", SQLState: "55P03"}}}, calls)
	if p.Reason != "single_request_overlap" || p.LockMatches != 1 || p.Status != "inconclusive" {
		t.Fatalf("invalid latency attribution %+v", p)
	}
	d := &incidentDiagnosis{}
	d.diagnoseLatency(l)
	d.assessPostgres(p)
	if d.Hypothesis != "dependency_latency" || len(d.Limitations) < 2 {
		t.Fatalf("one slow call changed route attribution: %+v", d)
	}
	l.Comparison.Status = "partial"
	if _, p := postgresCandidate(route, w); p != nil {
		t.Fatal("partial latency comparison triggered a database read")
	}
	other.DurationNanos = fast.DurationNanos
	l.Comparison.Status = "available"
	l.Comparison.Dependency, _ = compareRouteLatencyDependency(ev.Spans, []api.DebugTelemetrySpan{fast, other})
	if _, p := postgresCandidate(route, w); p != nil {
		t.Fatal("ambiguous dependency identity triggered a database read")
	}
}
