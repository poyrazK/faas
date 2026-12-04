package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestScopedIncidentBundle(t *testing.T) {
	for _, tc := range []struct {
		name, health, evidence, result, errorCode string
		exactReads                                int32
	}{
		{name: "5xx", health: "ok", evidence: "ok", result: "ok", exactReads: 1},
		{name: "5xx route confirmed", health: "ok", evidence: "ok", result: "ok", exactReads: 1},
		{name: "5xx route not failing", health: "ok", evidence: "ok", result: "ok", exactReads: 1},
		{name: "failed candidate", health: "ok", evidence: "ok", result: "ok", exactReads: 1},
		{name: "build stage unavailable", health: "ok", evidence: "partial", result: "partial", exactReads: 1},
		{name: "wrong release", health: "ok", evidence: "error", result: "partial", errorCode: "invalid_response", exactReads: 1},
		{name: "expired", health: "stale", evidence: "unavailable", result: "partial"},
		{name: "health unavailable", health: "error", evidence: "unavailable", result: "partial"},
		{name: "idle", health: "ok", evidence: "not_applicable", result: "ok"},
		{name: "MCP consent missing", health: "ok", evidence: "error", result: "partial", errorCode: "request_access_denied"},
		{name: "MCP with consent", health: "ok", evidence: "ok", result: "ok", exactReads: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const (
				appID     = "app-1"
				projectID = "proj-1"
				envID     = "env-1"
				serving   = "serving-1"
				candidate = "candidate-1"
				row       = "row-1"
				private   = "private-application-text"
			)
			now := time.Now().UTC().Truncate(time.Second)
			health := api.AppHealthResponse{
				AppID: appID, Scope: "staging", ProjectID: projectID, EnvironmentID: envID,
				Status: "unhealthy", Phase: "serving", EvaluatedAt: now.Format(time.RFC3339Nano),
				ValidForSeconds: 120, ServingDeploymentIDs: []string{serving}, LatestDeploymentID: serving,
				MetricsAsOf: now.Format(time.RFC3339Nano),
				Requests:    &api.AppHealthRequests{Known: true, Coverage: "serving_deployments", WindowSeconds: 300, DeploymentIDs: []string{serving}, RequestCount: 100, ServerErrors: 12},
				Triage: &api.AppHealthTriage{Code: api.AppHealthTriageRequestErrors, Summary: "Serving requests returned 5xx.", ObservedAt: now.Format(time.RFC3339Nano),
					Next: &api.AppHealthNextAction{Kind: api.AppHealthInspectRequest, DeploymentID: serving, RequestID: row}},
			}
			build := tc.name == "failed candidate" || tc.name == "build stage unavailable"
			if build {
				health.LatestDeploymentID = candidate
				health.Triage = nil // New clients can also capture from older health check shapes.
				health.Checks = []api.AppHealthCheck{{Code: "latest_deployment", Status: "warning", DeploymentID: candidate}}
			}
			if tc.name == "expired" {
				health.EvaluatedAt = now.Add(-time.Hour).Format(time.RFC3339Nano)
			}
			if tc.name == "idle" {
				health.Status, health.Phase, health.Triage = "healthy", "idle", nil
			}

			var exactReads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("capture attempted a mutation %s", r.Method)
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				encode := func(v any) { _ = json.NewEncoder(w).Encode(v) }
				switch r.URL.Path {
				case "/v1/projects/shop":
					encode(api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: projectID, Slug: "shop"}, Workloads: []api.ProjectWorkloadResponse{{Slug: "alpha"}}})
				case "/v1/projects/shop/environments/staging":
					encode(api.ProjectEnvironmentResponse{ID: envID, ProjectID: projectID, Slug: "staging"})
				case "/v1/apps/alpha":
					encode(api.AppResponse{ID: appID, Slug: "alpha", ProjectID: projectID})
				case "/v1/apps/alpha/health":
					if r.URL.Query().Get("environment") != "staging" {
						t.Error("capture fell back to another scope")
					}
					if tc.name == "health unavailable" {
						api.WriteProblem(w, api.NewProblem(503, "health_unavailable", "Unavailable", private))
						return
					}
					encode(health)
				case "/v1/deployments/" + serving:
					encode(api.DeploymentResponse{ID: serving, AppID: appID, Scope: "staging", Status: "live"})
				case "/v1/deployments/" + candidate:
					exactReads.Add(1)
					d := api.DeploymentResponse{ID: candidate, AppID: appID, Scope: "staging", Status: "failed", Error: private}
					if tc.name != "build stage unavailable" {
						d.FailureEvidence = &api.DeploymentFailureEvidence{Stage: "image_build"}
					}
					encode(d)
				case "/v1/apps/alpha/debug/requests/" + row + "/evidence":
					exactReads.Add(1)
					request := api.DebugTelemetryRequestItem{
						ID: row, DeploymentID: serving, Status: 503, Route: "/orders?secret=" + private, Count: 1,
						ReceivedAt: now.Add(-time.Second).Format(time.RFC3339Nano),
					}
					if tc.name == "wrong release" {
						request.DeploymentID = "other-release"
					}
					if strings.HasPrefix(tc.name, "5xx route") {
						request.Method, request.Route = "POST", "POST /orders/{id}"
					}
					encode(api.DebugRequestEvidenceResponse{Request: request,
						Timeline: []api.DebugTimelineEvent{{At: request.ReceivedAt, Summary: "Recorded 503"}},
						Logs:     []api.DebugEvidenceLogLine{{Message: private}}, Spans: []api.DebugTelemetrySpan{{DBStatement: private}}})
				case "/v1/apps/alpha/debug/requests/route-recovery":
					q := r.URL.Query()
					end, err := time.Parse(time.RFC3339Nano, q.Get("until"))
					if !strings.HasPrefix(tc.name, "5xx route") || err != nil || q.Get("environment") != "staging" ||
						q.Get("method") != "POST" || q.Get("path") != "/orders/{id}" || !end.Equal(end.Truncate(time.Minute)) ||
						end.After(api.DebugRouteRecoveryWindowEnd(time.Now())) {
						t.Errorf("unexpected route observation: %s", r.URL)
					}
					ev := api.DebugRouteRecoveryEvidence{AppID: appID, Scope: "staging", ProjectID: projectID, EnvironmentID: envID,
						Route: api.DebugRouteSelector{Method: "POST", Path: "/orders/{id}"}, WindowStart: end.Add(-5 * time.Minute),
						WindowEnd: end, ServingDeploymentIDs: []string{serving}, Coverage: "observed_only", RequestCount: 61, ServerErrors: 8}
					if tc.name == "5xx route not failing" {
						ev.ServerErrors = 0
					}
					encode(ev)
				default:
					t.Errorf("unexpected read: %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			var encoded []byte
			if strings.HasPrefix(tc.name, "MCP") {
				grants := &EnvironmentConsent{Named: map[string]EnvironmentGrant{"shop/staging": {
					Project: "shop", ProjectID: projectID, Environment: "staging", EnvironmentID: envID, Apps: map[string]string{"alpha": appID},
				}}}
				if tc.name == "MCP with consent" {
					grants.RequestReadApps = map[string]string{"alpha": appID}
				}
				cs, ctx := connectConfiguredTestServer(t, server, Options{APIBase: server.URL, Token: testToken, Environments: grants, AllowedApps: map[string]string{"alpha": appID}, Toolsets: []string{ToolsetDiagnose}}, "2026-07-28")
				out := callTool(t, ctx, cs, "gregale_get_scoped_incident_bundle", appArgs{App: "alpha", Project: "shop", Environment: "staging"}, false)
				encoded, _ = json.Marshal(out)
			} else {
				var err error
				encoded, err = CaptureScopedIncident(t.Context(), api.NewClient(server.URL, testToken), "alpha", "staging")
				if err != nil {
					t.Fatalf("capture failed: %v", err)
				}
			}
			var got scopedIncidentBundle
			if err := json.Unmarshal(encoded, &got); err != nil || got.Scope != "staging" || got.AppID != appID || got.Status != tc.result || got.Health.Status != tc.health || got.Evidence.Status != tc.evidence {
				t.Fatalf("capture result mismatch: %v %s", err, encoded)
			}
			if tc.errorCode != "" && (got.Evidence.Error == nil || got.Evidence.Error.Code != tc.errorCode) {
				t.Fatalf("missing structured evidence error: %s", encoded)
			}
			if strings.Contains(string(encoded), private) || strings.Contains(string(encoded), "other-release") {
				t.Fatalf("export leaked raw or wrong-scope evidence: %s", encoded)
			}
			if got.Health.ReadFinishedAt == "" || got.GeneratedAt.IsZero() || exactReads.Load() != tc.exactReads {
				t.Fatalf("capture timestamps or exact reads missing: %s (reads %d)", encoded, exactReads.Load())
			}
			if got.Triage.Code == api.AppHealthTriageRequestErrors {
				if got.VerificationBaseline == nil || got.VerificationBaseline.Observation.RequestCount != 100 ||
					got.VerificationBaseline.Observation.ServerErrors != 12 || got.VerificationBaseline.EnvironmentID != envID {
					t.Fatalf("missing scoped baseline: %s", encoded)
				}
				if route := got.VerificationBaseline.Route; tc.name == "5xx route confirmed" {
					if route == nil || route.Selector.Path != "/orders/{id}" || route.Observation.RequestCount != 61 || route.Observation.ServerErrors != 8 {
						t.Fatalf("missing route baseline: %s", encoded)
					}
				} else if route != nil {
					t.Fatalf("saved an unconfirmed route baseline: %s", encoded)
				}
			}
			switch {
			case build:
				if got.Recovery == nil || got.Recovery.Arguments["deployment_id"] != candidate ||
					!strings.Contains(got.DashboardPath, "/releases/"+candidate+"?panel=output") ||
					!strings.Contains(string(got.Health.Result), serving) || (tc.evidence == "ok" && !strings.Contains(string(got.Evidence.Result), "image_build")) {
					t.Fatalf("wrong failed candidate handoff: %s", encoded)
				}
			case got.Evidence.Status == "ok":
				if got.RequestWindow == nil || !got.RequestWindow.End.Equal(now) || !got.RequestWindow.Start.Equal(now.Add(-5*time.Minute)) ||
					got.Recovery == nil || got.Recovery.Arguments["request_id"] != row ||
					!strings.Contains(got.DashboardPath, "request="+row) || !strings.Contains(string(got.Evidence.Result), "Recorded 503") {
					t.Fatalf("wrong scoped request evidence: %s", encoded)
				}
			default:
				if got.DashboardPath != "" || got.Recovery != nil || strings.Contains(string(encoded), row) {
					t.Fatalf("unverified request or link in partial capture: %s", encoded)
				}
			}
		})
	}
}
