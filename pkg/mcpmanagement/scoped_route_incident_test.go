package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestScopedRouteIncident(t *testing.T) {
	for _, tc := range []struct {
		name, verdict, reason string
		requests, errors      int64
		baseline, handoff     bool
		patterns              string
		diff                  string
		comparison            string
		finding               string
	}{
		{name: "route-first round trip", requests: 100, errors: 12, verdict: "failing", reason: "http_5xx_threshold_met", baseline: true, handoff: true},
		{name: "sparse", requests: 25, verdict: "inconclusive", reason: "insufficient_traffic"},
		{name: "quiet", verdict: "inconclusive", reason: "insufficient_traffic"},
		{name: "healthy route", requests: 100, verdict: "below_threshold", reason: "http_5xx_below_threshold"},
		{name: "telemetry gap", verdict: "inconclusive", reason: "route_telemetry_incomplete"},
		{name: "wrong scope", verdict: "inconclusive", reason: "route_evidence_unavailable"},
		{name: "example absent", requests: 100, errors: 12, verdict: "failing", reason: "http_5xx_threshold_met", baseline: true},
		{name: "aggregate example", requests: 100, errors: 12, verdict: "failing", reason: "http_5xx_threshold_met", baseline: true},
		{name: "example from a different route", requests: 100, errors: 12, verdict: "failing", reason: "http_5xx_threshold_met", baseline: true},
		{name: "CLI mixed patterns", requests: 100, errors: 12, verdict: "failing", reason: "http_5xx_threshold_met", baseline: true, handoff: true, patterns: "mixed"},
		{name: "release diff temporarily unavailable", requests: 100, errors: 12, verdict: "failing", reason: "http_5xx_threshold_met", baseline: true, handoff: true, diff: "unavailable"},
		{name: "CLI unrelated database", requests: 100, errors: 12, verdict: "failing", reason: "http_5xx_threshold_met", baseline: true, handoff: true, patterns: "consistent", diff: "available"},
		{name: "successful sample from another release", requests: 100, errors: 12, verdict: "failing", reason: "http_5xx_threshold_met", baseline: true, handoff: true, patterns: "consistent", comparison: "success_sample_mismatch"},
		{name: "successful evidence from another route", requests: 100, errors: 12, verdict: "failing", reason: "http_5xx_threshold_met", baseline: true, handoff: true, patterns: "consistent", comparison: "success_evidence_unavailable"},
		{name: "paired execution evidence incomplete", requests: 100, errors: 12, verdict: "failing", reason: "http_5xx_threshold_met", baseline: true, handoff: true, patterns: "consistent", comparison: "partial"},
		{name: "MCP allowed", requests: 100, errors: 12, verdict: "failing", reason: "http_5xx_threshold_met", baseline: true, handoff: true, patterns: "consistent", diff: "available", comparison: "available", finding: "original"},
		{name: "MCP guest timeout contrast", requests: 100, errors: 12, verdict: "failing", reason: "http_5xx_threshold_met", baseline: true, handoff: true, patterns: "consistent", comparison: "guest_contrast"},
		{name: "MCP expired finding", verdict: "inconclusive", reason: "route_finding_window_expired", finding: "expired"},
		{name: "MCP released since discovery", requests: 100, errors: 12, verdict: "inconclusive", reason: "route_finding_scope_changed", finding: "release changed"},
		{name: "CLI recreated environment since discovery", requests: 100, errors: 12, verdict: "inconclusive", reason: "route_finding_scope_changed", finding: "environment changed"},
		{name: "CLI replaced finding window", requests: 100, errors: 12, verdict: "inconclusive", reason: "route_finding_scope_changed", finding: "window substituted"},
		{name: "MCP denied", verdict: "inconclusive", reason: "route_access_denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const slug, project = "checkout", "shop"
			const rowID, oldRelease, newRelease = "failed-row", "old-release", "fixed-release"
			selector := api.DebugRouteSelector{Method: "POST", Path: "/orders/{id}"}
			label := selector.Method + " " + selector.Path
			identity := recoveryHealthFixture(time.Now().UTC(), oldRelease, 10000, 12)
			findingEnd := api.DebugRouteRecoveryWindowEnd(time.Now()).Add(-12 * time.Minute)
			var finding RouteFindingWindow
			if tc.finding != "" {
				finding = RouteFindingWindow{WindowEnd: findingEnd.Format(time.RFC3339),
					ServingDeploymentIDs: []string{oldRelease}, EnvironmentID: identity.EnvironmentID}
			}
			var afterChange atomic.Bool
			var routeReads atomic.Int32
			var sampleReads atomic.Int32
			var successReads atomic.Int32
			var windowEnd atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected mutation %s", r.Method)
				}
				w.Header().Set("Content-Type", "application/json")
				encoder := json.NewEncoder(w)
				switch r.URL.Path {
				case "/v1/apps/" + slug:
					_ = encoder.Encode(api.AppResponse{ID: identity.AppID, Slug: slug, ProjectID: identity.ProjectID})
				case "/v1/projects/" + project:
					_ = encoder.Encode(api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: identity.ProjectID, Slug: project}, Workloads: []api.ProjectWorkloadResponse{{Slug: slug}}})
				case "/v1/projects/" + project + "/environments/staging":
					_ = encoder.Encode(api.ProjectEnvironmentResponse{ID: identity.EnvironmentID, ProjectID: identity.ProjectID, Slug: identity.Scope})
				case "/v1/apps/" + slug + "/health":
					if !afterChange.Load() {
						t.Error("route-first capture queried app-wide health")
					}
					_ = encoder.Encode(recoveryHealthFixture(time.Now().UTC(), newRelease, 10000, 0))
				case "/v1/apps/" + slug + "/debug/requests/route-recovery":
					routeReads.Add(1)
					q := r.URL.Query()
					end, err := time.Parse(time.RFC3339Nano, q.Get("until"))
					windowEnd.Store(end.Unix())
					if err != nil || q.Get("environment") != identity.Scope || q.Get("method") != selector.Method || q.Get("path") != selector.Path {
						t.Errorf("incorrect route selection: %s", r.URL)
					}
					if (q.Get("compare_rollout") == "true") == afterChange.Load() || (q.Get("compare_success") == "true") == afterChange.Load() {
						t.Errorf("only incident capture should request the comparisons: %s", r.URL)
					}
					if tc.finding != "" && !afterChange.Load() && !end.Equal(findingEnd) {
						t.Errorf("read the wrong finding window: %s", r.URL)
					}
					if tc.finding == "expired" {
						p := api.ErrValidation("the route window is outside debugger retention").WithLimit(86400, 172800)
						p.LimitKind = "debug_route_retention_seconds"
						api.WriteProblem(w, p)
						return
					}
					e := api.DebugRouteRecoveryEvidence{AppID: identity.AppID, Scope: identity.Scope, ProjectID: identity.ProjectID,
						EnvironmentID: identity.EnvironmentID, Route: selector, WindowStart: end.Add(-api.AppHealthMetricsWindow), WindowEnd: end,
						Coverage: "observed_only", ServingDeploymentIDs: []string{oldRelease}, RequestCount: tc.requests, ServerErrors: tc.errors}
					if tc.name == "telemetry gap" {
						e.Coverage, e.Reason = "unavailable", "telemetry_incomplete"
					}
					if tc.name == "wrong scope" {
						e.Scope = "production"
					}
					if tc.errors > 0 && tc.name != "example absent" {
						e.Example = &api.DebugRouteRecoveryExample{RequestID: rowID, DeploymentID: oldRelease, Status: 503, ReceivedAt: end.Add(-time.Minute)}
					}
					if tc.patterns != "" || tc.name == "wrong scope" || tc.name == "sparse" {
						for i := 1; i <= api.DebugRouteFailureSampleLimit+1; i++ {
							e.FailureSamples = append(e.FailureSamples, api.DebugRouteRecoveryExample{
								RequestID: "sample-" + strconv.Itoa(i), DeploymentID: oldRelease, Status: 503,
								ReceivedAt: end.Add(-time.Duration(i) * time.Second),
							})
						}
					}
					if tc.diff != "" {
						e.RolloutComparison = rolloutComparisonFixture(end, oldRelease)
					}
					if tc.comparison != "" {
						e.SuccessfulSample = &api.DebugRouteSuccessfulSample{FailureRequestID: "sample-1", RequestID: "success-row",
							DeploymentID: oldRelease, Status: 200, ReceivedAt: end.Add(-2 * time.Second)}
						if tc.comparison == "success_sample_mismatch" {
							e.SuccessfulSample.DeploymentID = newRelease
						}
					}
					if afterChange.Load() {
						e.ServingDeploymentIDs, e.RequestCount, e.ServerErrors, e.Example = []string{newRelease}, 100, 0, nil
					}
					switch tc.finding {
					case "release changed":
						e.ServingDeploymentIDs = []string{newRelease}
					case "environment changed":
						e.EnvironmentID = "replacement-environment"
					case "window substituted":
						e.WindowStart, e.WindowEnd = e.WindowStart.Add(time.Minute), e.WindowEnd.Add(time.Minute)
					}
					_ = encoder.Encode(e)
				case "/v1/deployments/" + newRelease:
					_ = encoder.Encode(api.DeploymentResponse{ID: newRelease, AppID: identity.AppID, Scope: identity.Scope, Status: "live", TrafficPercent: 100})
				case "/v1/deployments/" + oldRelease:
					_ = encoder.Encode(api.DeploymentResponse{ID: oldRelease, AppID: identity.AppID, Scope: identity.Scope, Status: "live"})
				case "/v1/deployments/previous-release":
					if tc.diff == "" {
						t.Error("unexpected historical deployment read")
					}
					_ = encoder.Encode(api.DeploymentResponse{ID: "previous-release", AppID: identity.AppID, Scope: identity.Scope, Status: "superseded"})
				case "/v1/deployments/" + oldRelease + "/diff":
					if tc.diff == "" || r.URL.Query().Get("against") != "previous-release" {
						t.Errorf("release diff used the wrong pair: %s", r.URL)
					}
					if tc.diff == "unavailable" {
						http.Error(w, "private upstream error", http.StatusServiceUnavailable)
						return
					}
					_ = encoder.Encode(releaseDiffFixture(slug, oldRelease, "previous-release"))
				case "/v1/apps/" + slug + "/debug/requests/" + rowID + "/evidence":
					path := label
					count := 1
					if tc.name == "example from a different route" {
						path = "POST /billing"
					}
					if tc.name == "aggregate example" {
						count = 12
					}
					_ = encoder.Encode(api.DebugRequestEvidenceResponse{Request: api.DebugTelemetryRequestItem{ID: rowID,
						DeploymentID: oldRelease, Method: selector.Method, Route: path, Status: 503, Count: count,
						ReceivedAt: time.Unix(windowEnd.Load(), 0).UTC().Add(-time.Minute).Format(time.RFC3339)}})
				case "/v1/apps/" + slug + "/debug/requests/success-row/evidence":
					successReads.Add(1)
					ev := api.DebugRequestEvidenceResponse{Request: api.DebugTelemetryRequestItem{ID: "success-row", DeploymentID: oldRelease,
						Method: selector.Method, Route: label, Status: 200, Count: 1,
						ReceivedAt: time.Unix(windowEnd.Load(), 0).UTC().Add(-2 * time.Second).Format(time.RFC3339Nano)}}
					span := api.DebugTelemetrySpan{Status: "ok", DependencyType: "app_dependency", DependencyKind: "postgresql",
						DependencyName: "private-database-name", DurationNanos: uint64(18 * time.Millisecond)}
					if tc.comparison == "success_evidence_unavailable" {
						ev.Request.Route = "POST /billing"
					}
					if tc.name == "MCP allowed" {
						span.DependencyKind = "mysql"
					}
					if tc.comparison != "partial" {
						ev.Request.Guest = &api.DebugGuestExecutionEvidence{Runtime: "node24", Outcome: "ok"}
						ev.Spans = []api.DebugTelemetrySpan{span}
						if tc.comparison == "guest_contrast" {
							ev.Spans = nil
						}
					}
					_ = encoder.Encode(ev)
				default:
					if id, ok := strings.CutPrefix(r.URL.Path, "/v1/apps/"+slug+"/debug/requests/sample-"); ok {
						i, err := strconv.Atoi(strings.TrimSuffix(id, "/evidence"))
						if err != nil || i < 1 || i > api.DebugRouteFailureSampleLimit {
							t.Errorf("read outside sample bound %s", r.URL)
							http.NotFound(w, r)
							return
						}
						sampleReads.Add(1)
						at := time.Unix(windowEnd.Load(), 0).UTC().Add(-time.Duration(i) * time.Second).Format(time.RFC3339Nano)
						ev := api.DebugRequestEvidenceResponse{Request: api.DebugTelemetryRequestItem{
							ID: "sample-" + strconv.Itoa(i), DeploymentID: oldRelease, Method: selector.Method,
							Route: label, Status: 503, Count: 1, ReceivedAt: at,
						}}
						span := api.DebugTelemetrySpan{Status: "error", ErrorType: "QueryTimeout", DependencyType: "app_dependency",
							DependencyKind: "postgresql", DependencyName: "private-database-name", DBStatement: "SELECT private_column"}
						if tc.name == "CLI unrelated database" || tc.name == "MCP allowed" && (i == 1 || i == 5) {
							span.DependencyKind = "mysql"
						}
						ev.Spans = []api.DebugTelemetrySpan{span, span}
						if i == 1 && tc.comparison != "" {
							ev.Request.Guest = &api.DebugGuestExecutionEvidence{Runtime: "node24", Outcome: "http_error", ErrorClass: "http_5xx"}
							span.DurationNanos = uint64(2 * time.Second)
							ev.Spans = []api.DebugTelemetrySpan{span}
						}
						if tc.patterns == "mixed" && i == 4 {
							ev.Spans = nil
							ev.Request.Guest = &api.DebugGuestExecutionEvidence{Runtime: "node24", Outcome: "timeout", ErrorClass: "timeout"}
							ev.Request.ColdBoot, ev.Request.WakeID = true, "wake-1"
							ev.Timeline = []api.DebugTimelineEvent{{Phase: "wake", Kind: "wake.boot_failed", At: at, Summary: "private boot output"}}
							ev.SpansTruncated = true
						}
						if tc.patterns == "mixed" && i == 5 {
							ev.Request.Route = "POST /billing"
						}
						if tc.comparison == "guest_contrast" {
							ev.Spans = nil
							ev.Request.Guest = &api.DebugGuestExecutionEvidence{Runtime: "node24", Outcome: "timeout", ErrorClass: "timeout"}
						}
						_ = encoder.Encode(ev)
						return
					}
					t.Errorf("unexpected read %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			client := api.NewClient(server.URL, testToken)
			var data []byte
			if strings.HasPrefix(tc.name, "MCP ") {
				grants := &EnvironmentConsent{Named: map[string]EnvironmentGrant{"shop/staging": {
					Project: project, ProjectID: identity.ProjectID, Environment: identity.Scope, EnvironmentID: identity.EnvironmentID,
					Apps: map[string]string{slug: identity.AppID},
				}}}
				if tc.name != "MCP denied" {
					grants.RequestReadApps = map[string]string{slug: identity.AppID}
				}
				cs, ctx := connectConfiguredTestServer(t, server, Options{APIBase: server.URL, Token: testToken, Environments: grants,
					AllowedApps: map[string]string{slug: identity.AppID}, Toolsets: []string{ToolsetDiagnose}}, "2026-07-28")
				scope := appArgs{App: slug, Project: project, Environment: identity.Scope}
				var args any = scopedIncidentArgs{appArgs: scope, Route: label}
				if tc.finding != "" {
					args = captureRouteFinding(scope, selector, finding).Arguments
				}
				result := callTool(t, ctx, cs, "gregale_get_scoped_incident_bundle", args, false)
				if tc.diff == "available" {
					var route RouteIncident
					if err := json.Unmarshal(result["route"], &route); err != nil || route.RolloutComparison == nil ||
						route.RolloutComparison.ReleaseDiff == nil || route.RolloutComparison.ReleaseDiff.Compare == nil ||
						route.InvestigationLead == nil {
						t.Fatalf("missing comparison action or investigation lead: %v %s", err, result["route"])
					}
					lead := route.InvestigationLead
					diagnosis := decodeField[incidentDiagnosis](t, result, "diagnosis")
					if diagnosis.RollbackAssessment.Status != "review_previous_release" ||
						diagnosis.Hypothesis != "postgresql_driver_change" || !strings.Contains(diagnosis.Summary, "3 of 5") {
						t.Fatalf("missing measured driver hypothesis: %+v", diagnosis)
					}
					if lead.Code != "postgresql_driver_change" || lead.Signal == nil || lead.Compare == nil || lead.DriverChange == nil ||
						lead.Signal.Code != "postgresql_timeout" ||
						lead.Signal.RequestCount != 3 || lead.SampleCount != 5 || lead.Signal.Representative.Arguments["request_id"] != "sample-2" ||
						lead.DriverChange.Name != "pkg:npm/pg" || lead.DriverChange.From != "8.10.0" || lead.DriverChange.To != "8.11.0" ||
						lead.Compare.Arguments["package_name"] != lead.DriverChange.Name || route.RolloutComparison.ReleaseDiff.Compare.Arguments["package_name"] != nil {
						t.Fatalf("incorrect evidence or release action: %+v", lead)
					}
					sample := callTool(t, ctx, cs, lead.Signal.Representative.Tool, lead.Signal.Representative.Arguments, false)
					var request requestView
					if err := json.Unmarshal(sample["request"], &request); err != nil || request.ID != "sample-2" {
						t.Fatalf("lead request link did not resolve: %v %s", err, sample["request"])
					}
					comparison := route.RequestComparison
					if comparison == nil || comparison.Successful == nil || comparison.Successful.Inspect == nil {
						t.Fatalf("missing successful request action: %s", result["route"])
					}
					action := comparison.Successful.Inspect
					success := callTool(t, ctx, cs, action.Tool, action.Arguments, false)
					if err := json.Unmarshal(success["request"], &request); err != nil || request.ID != "success-row" {
						t.Fatalf("successful request action did not resolve: %v %s", err, success["request"])
					}
					full := callTool(t, ctx, cs, lead.Compare.Tool, lead.Compare.Arguments, false)
					meta, _ := json.Marshal(full)
					var details releaseDiffDetails
					if err := json.Unmarshal(meta, &details); err != nil || details.DeploymentID != oldRelease || details.Against != "previous-release" ||
						details.Scope != identity.Scope || details.PackageName != lead.DriverChange.Name ||
						len(details.Dependencies.Changed) != 1 || details.Dependencies.Changed[0] != *lead.DriverChange ||
						details.Summary != route.RolloutComparison.ReleaseDiff.Summary || !details.ReleaseCommandChanged ||
						strings.Contains(string(meta), "private-") {
						t.Fatalf("unexpected details or private native text: %v %s", err, meta)
					}
				}
				if tc.comparison == "guest_contrast" {
					var route RouteIncident
					if err := json.Unmarshal(result["route"], &route); err != nil || route.InvestigationLead == nil || route.InvestigationLead.Inspect == nil {
						t.Fatalf("missing typed guest investigation action: %v %s", err, result["route"])
					}
					action := route.InvestigationLead.Inspect
					sample := callTool(t, ctx, cs, action.Tool, action.Arguments, false)
					var request requestView
					if err := json.Unmarshal(sample["request"], &request); err != nil || request.ID != "sample-1" {
						t.Fatalf("guest investigation action did not resolve: %v %s", err, sample["request"])
					}
				}
				data, _ = json.Marshal(result)
			} else {
				var err error
				data, err = CaptureScopedIncidentForFinding(t.Context(), client, slug, identity.Scope, label, finding)
				if err != nil {
					t.Fatal(err)
				}
			}
			var bundle scopedIncidentBundle
			if err := json.Unmarshal(data, &bundle); err != nil || bundle.Route == nil || bundle.Route.Selector != selector ||
				bundle.Route.Verdict != tc.verdict || bundle.Route.Reason != tc.reason || bundle.Health.Status != "not_applicable" {
				t.Fatalf("unexpected route bundle: %v %s", err, data)
			}
			if (bundle.VerificationBaseline != nil) != tc.baseline || (bundle.Recovery != nil) != tc.handoff {
				t.Fatalf("incorrect optional baseline or failing request: %s", data)
			}
			if (tc.name == "MCP denied") != (routeReads.Load() == 0) {
				t.Fatalf("unexpected number of route endpoint reads: %d", routeReads.Load())
			}
			if tc.finding != "" {
				window := bundle.Route.FindingWindow
				if window == nil || window.WindowEnd != finding.WindowEnd || len(window.ServingDeploymentIDs) != 1 ||
					window.ServingDeploymentIDs[0] != oldRelease || window.EnvironmentID != identity.EnvironmentID {
					t.Fatalf("lost the original observation: %s", data)
				}
				if tc.finding == "original" {
					if bundle.RequestWindow == nil || !bundle.RequestWindow.End.Equal(findingEnd) ||
						!bundle.VerificationBaseline.Observation.MetricsAsOf.Equal(findingEnd) || bundle.Route.Refresh != nil {
						t.Fatalf("did not capture the original verification baseline: %s", data)
					}
				} else {
					if !bundle.Route.CanRefreshFinding() || bundle.Route.Observation != nil || bundle.RequestWindow != nil ||
						bundle.Route.RequestComparison != nil || sampleReads.Load() != 0 || routeReads.Load() != 1 {
						t.Fatalf("unavailable finding was substituted with other evidence: %s", data)
					}
					if strings.HasPrefix(tc.name, "MCP ") {
						refresh := bundle.Route.Refresh
						if refresh == nil || refresh.Tool != "gregale_get_health" || refresh.Arguments["routes"] != true ||
							refresh.Arguments["project"] != project || refresh.Arguments["environment"] != identity.Scope {
							t.Fatalf("missing fresh route scan: %s", data)
						}
					}
				}
			}
			lead := bundle.Route.InvestigationLead
			switch {
			case tc.verdict != "failing":
				if lead != nil {
					t.Fatalf("unconfirmed route emitted a lead: %+v", lead)
				}
			case lead == nil:
				t.Fatal("omitted the first step for a failing route")
			case tc.name == "MCP allowed":
				if lead.Inspect == nil || lead.Inspect.Arguments["request_id"] != "sample-2" {
					t.Fatalf("PostgreSQL lead did not preserve its representative: %+v", lead)
				}
			case tc.comparison == "guest_contrast":
				if lead.Code != "guest_timeout" || lead.Signal == nil || lead.Signal.RequestCount != 5 ||
					!strings.Contains(lead.Summary, "paired successful request completed guest execution") || lead.Inspect == nil ||
					lead.Inspect.Arguments["request_id"] != "sample-1" {
					t.Fatalf("incorrect guest signal: %+v", lead)
				}
			case tc.patterns != "":
				if lead.Code != "database_timeout" || lead.Inspect == nil || lead.Inspect.Arguments["request_id"] != "sample-1" ||
					lead.DriverChange != nil || lead.Compare != nil || lead.Mixed != (tc.patterns == "mixed") {
					t.Fatalf("incorrect generic lead: %+v", lead)
				}
			default:
				if lead.Code != "limited_evidence" || !lead.Incomplete || (lead.Inspect != nil) != tc.handoff {
					t.Fatalf("missing limited-evidence fallback: %+v", lead)
				}
			}
			if tc.comparison != "" {
				c := bundle.Route.RequestComparison
				if c == nil || c.Failed == nil || c.Failed.HTTPStatus != 503 || c.Failed.Inspect.Arguments["request_id"] != "sample-1" {
					t.Fatalf("missing verified primary request comparison: %s", data)
				}
				switch tc.comparison {
				case "available":
					if c.Status != "available" || c.Successful == nil || c.Successful.HTTPStatus != 200 ||
						c.Successful.GuestOutcome != "ok" || c.Failed.GuestOutcome != "http_error" || len(c.Dependencies) != 1 ||
						c.Dependencies[0].Kind != "mysql" || c.Dependencies[0].Failed.Outcome != "timeout" ||
						c.Dependencies[0].Failed.MaxDurationMS != 2000 || c.Dependencies[0].Successful.Outcome != "ok" ||
						c.Dependencies[0].Successful.MaxDurationMS != 18 || successReads.Load() != 2 {
						t.Fatalf("incorrect compared execution evidence or request count: %s", data)
					}
				case "partial":
					if c.Status != "partial" || c.Successful == nil || c.Successful.GuestOutcome != "" ||
						len(c.Dependencies) != 1 || c.Dependencies[0].Successful != nil {
						t.Fatalf("unavailable execution evidence disappeared: %s", data)
					}
				case "guest_contrast":
					if c.Status != "partial" || c.Successful == nil || c.Successful.GuestOutcome != "ok" || c.Failed.GuestOutcome != "timeout" {
						t.Fatalf("missing guest contrast from the pair: %s", data)
					}
				default:
					if c.Status != "unavailable" || c.Reason != tc.comparison || c.Successful != nil ||
						tc.comparison == "success_sample_mismatch" && successReads.Load() != 0 {
						t.Fatalf("unverified success escaped comparison: %s", data)
					}
				}
			}
			if tc.name == "MCP allowed" {
				c := bundle.Route.RolloutComparison
				if c == nil || c.Status != "worsened" || c.Before.RequestCount != 112 || c.After.ServerErrors != 12 ||
					c.Inspect == nil || c.Inspect.Tool != "gregale_get_deployment" || c.Inspect.Arguments["deployment_id"] != oldRelease {
					t.Fatalf("route comparison or deployment handoff missing: %s", data)
				}
				signal := bundle.VerificationBaseline.Route.FailureSignal
				if signal == nil || signal.Code != "postgresql_timeout" || signal.Sample.MatchingCount != 3 || signal.Sample.SampleCount != 5 {
					t.Fatalf("verification baseline omitted the investigation signal: %s", data)
				}
			}
			if tc.diff != "" {
				comparison := bundle.Route.RolloutComparison
				if comparison == nil || comparison.ReleaseDiff == nil || comparison.ReleaseDiff.Status != tc.diff ||
					comparison.ReleaseDiff.Compare == nil || comparison.ReleaseDiff.Compare.Tool != releaseDiffTool ||
					comparison.ReleaseDiff.Compare.Arguments["against"] != "previous-release" ||
					comparison.ReleaseDiff.Compare.Arguments["deployment_id"] != oldRelease ||
					strings.Contains(string(data), "private upstream error") {
					t.Fatalf("missing usable release diff for the observed pair: %s", data)
				}
			}
			patterns := bundle.Route.FailurePatterns
			switch {
			case tc.patterns != "":
				expectedReads := int32(5)
				if tc.name == "MCP allowed" || tc.comparison == "guest_contrast" {
					expectedReads++ // The exact request handoff is an additional, explicit read.
				}
				if patterns == nil || patterns.Status != tc.patterns || patterns.SampleLimit != 5 || patterns.SampleCount != 5 ||
					sampleReads.Load() != expectedReads || bundle.Recovery.Arguments["request_id"] != "sample-1" ||
					strings.Contains(string(data), "private-database-name") || strings.Contains(string(data), "private_column") ||
					strings.Contains(string(data), "private boot output") {
					t.Fatalf("unexpected sample result: reads=%d %s", sampleReads.Load(), data)
				}
				wantCodes, wantCounts, wantIDs := []string{"database_timeout"}, []int{5}, []string{"sample-1"}
				if tc.comparison == "guest_contrast" {
					wantCodes = []string{"guest_timeout"}
				}
				if tc.patterns == "mixed" {
					wantCodes = append(wantCodes, "guest_timeout", "startup_failure")
					wantCounts, wantIDs = []int{3, 1, 1}, []string{"sample-1", "sample-4", "sample-4"}
					if !patterns.Incomplete || patterns.ExaminedCount != 4 || patterns.UnavailableCount != 1 || patterns.TruncatedCount != 1 {
						t.Fatalf("mixed sample did not show gaps: %+v", patterns)
					}
				} else if patterns.Incomplete || patterns.ExaminedCount != 5 {
					t.Fatalf("complete sample unexpectedly marked incomplete: %+v", patterns)
				}
				if len(patterns.Patterns) != len(wantCodes) {
					t.Fatalf("unexpected pattern groups: %+v", patterns.Patterns)
				}
				for i, group := range patterns.Patterns {
					if group.Code != wantCodes[i] || group.RequestCount != wantCounts[i] || group.Representative == nil ||
						group.Representative.Tool != "gregale_get_request_evidence" || group.Representative.Arguments["request_id"] != wantIDs[i] ||
						group.Representative.Arguments["app"] != slug {
						t.Fatalf("unexpected pattern group: %+v", group)
					}
				}
			case tc.verdict == "failing":
				if patterns == nil || !patterns.Incomplete || patterns.Status != "incomplete" || patterns.SampleCount != 0 {
					t.Fatalf("legacy example counted as a sample: %+v", patterns)
				}
			case patterns != nil || sampleReads.Load() != 0:
				t.Fatalf("unconfirmed route returned a sample: %+v", patterns)
			}
			if tc.name != "route-first round trip" && tc.name != "example absent" && tc.finding != "original" {
				return
			}
			expectedRequestID := rowID
			if tc.finding == "original" {
				expectedRequestID = "sample-1"
			}
			if o := bundle.Route.Observation; o == nil || o.RequestCount != 100 || o.ServerErrors != 12 ||
				bundle.Recovery != nil && bundle.Recovery.Arguments["request_id"] != expectedRequestID || bundle.EnvironmentID != identity.EnvironmentID {
				t.Fatalf("checkout counts or scope were lost: %s", data)
			}

			if tc.finding != "original" {
				// Simulate enough time for a full post-change window.
				elapsed := -20 * time.Minute
				bundle.GeneratedAt = bundle.GeneratedAt.Add(elapsed)
				bundle.RequestWindow.Start = bundle.RequestWindow.Start.Add(elapsed)
				bundle.RequestWindow.End = bundle.RequestWindow.End.Add(elapsed)
				bundle.Route.Observation.EvaluatedAt = bundle.Route.Observation.EvaluatedAt.Add(elapsed)
				bundle.Route.Observation.MetricsAsOf = bundle.Route.Observation.MetricsAsOf.Add(elapsed)
				bundle.VerificationBaseline = incidentRecoveryBaseline(bundle)
				data, _ = json.Marshal(bundle)
			}
			afterChange.Store(true)
			result, err := VerifyIncidentRecovery(t.Context(), client, data, time.Now().Add(-10*time.Minute).Format(time.RFC3339Nano))
			if err != nil || result.Route == nil || *result.Route != selector || result.Verdict != "recovered" ||
				result.Baseline.ServerErrors != 12 || result.Current == nil || result.Current.ServerErrors != 0 ||
				tc.finding == "original" && !result.Baseline.MetricsAsOf.Equal(findingEnd) {
				t.Fatalf("could not verify route-only bundle: %v %+v", err, result)
			}
		})
	}
}

func TestRouteFailureSignalsRequireRecordedFailure(t *testing.T) {
	ev := api.DebugRequestEvidenceResponse{
		Request: api.DebugTelemetryRequestItem{
			ID: "failed-row", Count: 1, Status: 504, ColdBoot: true, WakeID: "wake-1",
			Guest: &api.DebugGuestExecutionEvidence{Runtime: "node24", Outcome: "http_error", ErrorClass: "http_5xx"},
		},
		Spans: []api.DebugTelemetrySpan{
			{Status: "ok", ErrorType: "QueryTimeout", DependencyType: "app_dependency", DependencyKind: "postgresql"},
			{Status: "error", ErrorType: "TimeoutError", DependencyType: "guest_transport"},
		},
		Timeline: []api.DebugTimelineEvent{
			{Phase: "wake", Kind: "wake.boot_failed", At: "2026-11-30T12:01:00Z", Approximate: true},
			{Phase: "wake", Kind: "wake.boot_failed", At: "invalid"},
		},
	}
	if signals, postgres := requestFailureSignals(ev); len(signals) != 0 || postgres != "" {
		t.Fatalf("inferred a signal from unverified evidence: %+v", signals)
	}
	ev.Spans = append(ev.Spans, api.DebugTelemetrySpan{Status: "error",
		ErrorType: "unrelated.timeout.chain", DependencyType: "app_dependency", DependencyKind: "postgresql"})
	if signals, postgres := requestFailureSignals(ev); len(signals) != 1 || signals["database_error"] == "" || postgres != "database_error" {
		t.Fatalf("inferred a timeout from an unrecognized class: %+v", signals)
	}
}
