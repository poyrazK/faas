package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresRestoreSwitchStatusHandoff(t *testing.T) {
	const (
		appID    = "132f079c-6114-457c-8d5a-7f771ac4d6ae"
		switchID = "bc055def-22ce-4fd0-9a7c-e76073d81aa5"
		passID   = "d12e4cb2-31ef-4532-9794-ca06f46b7e4a"
		failID   = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
		path     = "/v1/apps/alpha/database-switches/" + switchID + "/restore/verification"
	)
	envCreated := time.Date(2026, time.December, 15, 10, 0, 0, 500000, time.UTC)
	switchCreated := envCreated.Add(time.Millisecond)
	passedAt := switchCreated.Add(time.Minute)
	failedAt := passedAt.Add(time.Minute)
	passed := api.PostgresRestoreSwitchVerification{
		App: "alpha", AppID: appID, SwitchID: switchID, SwitchPhase: "completed", Scope: "staging",
		AttemptID: passID, AttemptedAt: &passedAt, DeploymentID: appID, RehearsalRunID: appID, TargetDatabaseID: appID,
		Verification: api.PostgresRestoreSwitchProbe{Status: api.RestoreSwitchVerificationPassed, Code: "restore_switch_probe_matched",
			Detail: "Matched the rehearsal.", CheckedAt: &passedAt, EnvironmentKey: "DATABASE_URL", HTTPStatus: 200, ContentCheck: "passed"},
	}
	failed := passed
	failed.AttemptID, failed.AttemptedAt = failID, &failedAt
	failed.Verification = api.PostgresRestoreSwitchProbe{Status: api.RestoreSwitchVerificationFailed,
		Code: "restore_switch_probe_body_mismatch", Detail: "The body changed.", NextAction: "inspect_probe"}

	var cutover, replaced atomic.Bool
	var reads atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("restore inspection attempted %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var result any
		switch r.URL.Path {
		case "/v1/apps/alpha":
			result = api.AppResponse{Slug: "alpha", ID: appID}
		case "/v1/projects/shop":
			result = api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{Slug: "shop", ID: "project-shop"},
				Workloads: []api.ProjectWorkloadResponse{{Slug: "alpha"}}}
		case "/v1/projects/shop/environments/staging":
			env := api.ProjectEnvironmentResponse{Slug: "staging", ID: "env-first", ProjectID: "project-shop",
				CreatedAt: envCreated.Format(time.RFC3339Nano)}
			if replaced.Load() {
				env.ID, env.CreatedAt = "env-recreated", failedAt.Format(time.RFC3339Nano)
			}
			result = env
		case path:
			reads.Add(1)
			status := api.PostgresRestoreSwitchStatus{App: "alpha", Switch: api.DatabaseSwitch{
				ID: switchID, AppID: appID, Scope: "staging", Phase: "restoring", RequestedBy: "incident-operator",
				SourceDatabaseID: failID, CreatedAt: switchCreated.Format(time.RFC3339Nano),
			}}
			if cutover.Load() {
				status.Switch.Phase, status.Switch.TargetDatabaseID = "completed", appID
				status.LatestAttempt, status.LastPass = &failed, &passed
			}
			if age := r.URL.Query().Get("max_age"); age != "" {
				if age != "30m0s" {
					t.Errorf("unexpected max_age %q", age)
				}
				current := r.URL.Query().Get("require_current") == "true"
				if current {
					status.LatestAttempt = &passed
					status.Switch.TargetDeploymentID = appID
				}
				gate := status.EvaluateVerification(failedAt.Add(time.Minute), 30*time.Minute)
				if current {
					gate.RequireCurrent, gate.CurrentTarget = true, api.RestoreSwitchCurrentTargetChanged
					gate.Passed, gate.Status, gate.Code = false, "stale", "restore_switch_binding_changed"
					gate.Detail, gate.NextAction, gate.EvidenceAttemptID = "The binding moved.", "inspect_switch_target", ""
				}
				status.Check = &gate
			}
			result = status
		default:
			// In particular, there is no inventory read or source binding
			// to consult once the switch has moved the app to the copy.
			t.Errorf("unexpected read %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	}))
	defer backend.Close()

	options := func(env string) Options {
		return Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose}, agentKey: true,
			Capabilities: []string{api.ScopeAppsRead, api.ScopeManagedPostgresRead},
			AllowedApps:  map[string]string{"alpha": appID},
			Environments: &EnvironmentConsent{Named: map[string]EnvironmentGrant{"shop/staging": {
				Project: "shop", ProjectID: "project-shop", Environment: "staging", EnvironmentID: env, Apps: map[string]string{"alpha": appID},
			}}},
		}
	}
	args := postgresRestoreSwitchStatusArgs{App: "alpha", Project: "shop", Environment: "staging", SwitchID: switchID}
	first, ctx := connectSelectedTestServer(t, backend, options("env-first"), "2026-07-28")
	pending := callTool(t, ctx, first, postgresRestoreSwitchStatusTool, args, false)
	if string(pending["next_action"]) != `"wait_for_switch"` || pending["latest_attempt"] != nil || pending["last_pass"] != nil {
		t.Fatalf("pending status = %s", pending)
	}
	_ = first.Close()
	cutover.Store(true)

	reader, ctx := connectSelectedTestServer(t, backend, options("env-first"), "2026-07-28")
	got := callTool(t, ctx, reader, postgresRestoreSwitchStatusTool, args, false)
	var phase api.DatabaseSwitch
	var latest, lastPass api.PostgresRestoreSwitchVerification
	if json.Unmarshal(got["switch"], &phase) != nil || phase.Phase != "completed" || phase.RequestedBy != "" ||
		json.Unmarshal(got["latest_attempt"], &latest) != nil || latest.AttemptID != failID || latest.Verification.Status != "failed" ||
		json.Unmarshal(got["last_pass"], &lastPass) != nil || lastPass.AttemptID != passID || lastPass.Verification.Status != "passed" ||
		string(got["next_action"]) != `"inspect_probe"` || reads.Load() != 2 {
		t.Fatalf("fresh reader lost the recorded outcome: %+v", got)
	}
	otherApp := args
	otherApp.App = "beta"
	callTool(t, ctx, reader, postgresRestoreSwitchStatusTool, otherApp, true)
	if reads.Load() != 2 {
		t.Fatal("unconsented app reached the switch lookup")
	}
	defaultScope := args
	defaultScope.Project, defaultScope.Environment = "", ""
	denied := callTool(t, ctx, reader, postgresRestoreSwitchStatusTool, defaultScope, true)
	if string(denied["code"]) != `"environment_access_denied"` || denied["latest_attempt"] != nil {
		t.Fatalf("switch details crossed scopes: %+v", denied)
	}

	gateArgs := args
	gateArgs.MaxAge = "30m"
	gateResult := callTool(t, ctx, reader, postgresRestoreSwitchStatusTool, gateArgs, false)
	var gate api.PostgresRestoreSwitchCheck
	if json.Unmarshal(gateResult["check"], &gate) != nil || gate.Passed || gate.Code != "restore_switch_verification_failed" ||
		gateResult["latest_attempt"] == nil || gateResult["last_pass"] == nil {
		t.Fatalf("read-only gate discarded switch evidence: %+v", gateResult)
	}

	gateArgs.RequireCurrent = true
	result := callTool(t, ctx, reader, postgresRestoreSwitchStatusTool, gateArgs, false)
	gate = api.PostgresRestoreSwitchCheck{}
	if json.Unmarshal(result["check"], &gate) != nil || gate.Passed || gate.CurrentTarget != api.RestoreSwitchCurrentTargetChanged ||
		gate.Code != "restore_switch_binding_changed" || result["last_pass"] == nil ||
		string(result["next_action"]) != `"inspect_switch_target"` {
		t.Fatalf("MCP did not preserve the current gate verdict: %+v", result)
	}

	replaced.Store(true)
	recreatedReader, ctx := connectSelectedTestServer(t, backend, options("env-recreated"), "2026-07-28")
	denied = callTool(t, ctx, recreatedReader, postgresRestoreSwitchStatusTool, args, true)
	if string(denied["code"]) != `"environment_access_denied"` || denied["latest_attempt"] != nil {
		t.Fatalf("a recreated environment inherited a switch: %+v", denied)
	}
	withoutPostgres := options("env-recreated")
	withoutPostgres.Capabilities = []string{api.ScopeAppsRead}
	restricted, ctx := connectSelectedTestServer(t, backend, withoutPostgres, "2026-07-28")
	if listedTools(t, ctx, restricted)[postgresRestoreSwitchStatusTool] {
		t.Fatal("the tool was advertised without postgres:read")
	}
}
