package mcpmanagement

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestManagementOperationalInspection(t *testing.T) {
	responses := map[string]string{
		"/v1/apps/alpha":                        `{"id":"app-one","slug":"alpha"}`,
		"/v1/apps/alpha/deployments":            `{"items":[{"id":"dep-one","app_id":"app-one","status":"failed","override_env":{"PRIVATE":"hidden"}}],"next_before":"cursor-next"}`,
		"/v1/apps/alpha/instances":              `[{"id":"instance-two","app_id":"app-one","state":"parked","host_ip":"10.0.0.5"},{"id":"instance-one","app_id":"app-one","state":"running","resident":true,"host_ip":"10.0.0.4"}]`,
		"/v1/apps/alpha/health":                 `{"app_id":"app-one","status":"unknown","phase":"observing","evaluated_at":"2026-10-11T10:00:00Z","valid_for_seconds":30,"serving_deployment_ids":["dep-base"],"capacity":{"known":false},"checks":[{"code":"metrics_unavailable","status":"unknown"}]}`,
		"/v1/apps/alpha/routes":                 `{"slug":"alpha","app_id":"app-one","scope":"default","coverage":"deployment_attributed_history","source":"partial","routes":["/orders"],"collectors_expected":2,"collectors_healthy":1}`,
		"/v1/apps/alpha/operational-summary":    `{"version":1,"app_id":"app-one","scope":"default","monitoring":{"available":false,"status":"unknown"},"recovery":{"coverage":"explicit_scope_only","rollbacks_available":true,"rollbacks":[{"id":"rollback-one","status":"blocked","code":"binding_changed"}]}}`,
		"/v1/apps/alpha/rollbacks/rollback-one": `{"id":"rollback-one","app_id":"app-one","status":"blocked","code":"binding_changed","reason":"PRIVATE","blockers":[{"detail":"PRIVATE"}]}`,
	}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.Header.Get("Authorization") != "Bearer "+testToken {
			t.Error("inspection made a mutation or used wrong credential")
		}
		body, ok := responses[req.URL.Path]
		if !ok {
			t.Errorf("unexpected path: %s", req.URL.Path)
			w.WriteHeader(404)
			return
		}
		if req.URL.Path == "/v1/apps/alpha/instances" && req.URL.Query().Get("history") != "true" {
			t.Error("instance history option was lost")
		}
		if req.URL.Path == "/v1/apps/alpha/deployments" && (req.URL.Query().Get("before") != "cursor-before" || req.URL.Query().Get("limit") != "1") {
			t.Error("app history pagination was lost")
		}
		_, _ = w.Write([]byte(body))
	}))
	defer backend.Close()
	cs, ctx := connectTestServer(t, backend, 0, "")
	for _, tc := range []struct {
		tool        string
		args        map[string]any
		field, want string
	}{
		{"gregale_list_app_deployments", map[string]any{"app": "alpha", "limit": 1, "before": "cursor-before"}, "next_before", `"cursor-next"`},
		{"gregale_list_instances", map[string]any{"app": "alpha", "limit": 1, "history": true}, "next_offset", "1"},
		{"gregale_get_health", map[string]any{"app": "alpha"}, "status", `"unknown"`},
		{"gregale_get_routes", map[string]any{"app": "alpha"}, "source", `"partial"`},
		{"gregale_get_operational_summary", map[string]any{"app": "alpha"}, "version", "1"},
		{"gregale_get_rollback", map[string]any{"app": "alpha", "operation_id": "rollback-one"}, "code", `"binding_changed"`},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			out := callTool(t, ctx, cs, tc.tool, tc.args, false)
			if string(out[tc.field]) != tc.want {
				t.Fatalf("inspection=%s", out)
			}
			for _, value := range out {
				if strings.Contains(string(value), "10.0.0.") || strings.Contains(string(value), "PRIVATE") || strings.Contains(string(value), "hidden") {
					t.Fatalf("inspection exposed private fields: %s", out)
				}
			}
		})
	}
}

func TestGetHealthExactHandoffHonorsRequestConsent(t *testing.T) {
	const requestID = "4b76ab89-cb55-4ba2-81da-8ade2656300f"
	const deploymentID = "5f1e1bd0-4172-493d-b308-0487ca5786af"
	for _, consent := range []bool{false, true} {
		t.Run(fmt.Sprint(consent), func(t *testing.T) {
			health := api.AppHealthResponse{
				AppID: "app-one", Scope: "default", Status: "degraded", Phase: "serving",
				EvaluatedAt: time.Now().Format(time.RFC3339Nano), ValidForSeconds: 120,
				Triage: &api.AppHealthTriage{Code: api.AppHealthTriageRequestErrors, Summary: "Serving requests returned 5xx.",
					Next: &api.AppHealthNextAction{Kind: api.AppHealthInspectRequest, RequestID: requestID, DeploymentID: deploymentID}},
			}
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/apps/alpha":
					_ = json.NewEncoder(w).Encode(api.AppResponse{ID: "app-one", Slug: "alpha"})
				case "/v1/apps/alpha/health":
					_ = json.NewEncoder(w).Encode(health)
				default:
					t.Errorf("unexpected read %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer backend.Close()
			grants := &EnvironmentConsent{RequestReadApps: map[string]string{}}
			if consent {
				grants.RequestReadApps["alpha"] = "app-one"
			}
			cs, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, Environments: grants}, "2026-07-28")
			out := callTool(t, ctx, cs, "gregale_get_health", map[string]any{"app": "alpha"}, false)
			if !strings.Contains(string(out["triage"]), "Serving requests returned 5xx.") {
				t.Fatalf("missing primary finding: %s", out)
			}
			if consent {
				var next Recovery
				if err := json.Unmarshal(out["next"], &next); err != nil || next.Tool != "gregale_get_request_evidence" ||
					next.Arguments["app"] != "alpha" || next.Arguments["request_id"] != requestID {
					t.Fatalf("wrong exact action: %v %s", err, out)
				}
			} else if len(out["next"]) != 0 || strings.Contains(string(out["triage"]), requestID) {
				t.Fatalf("unconsented request selector: %s", out)
			}
		})
	}
}
