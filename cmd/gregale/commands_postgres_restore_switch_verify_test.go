package main_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresRestoreSwitchVerifyCLI(t *testing.T) {
	const (
		switchID     = "bc055def-22ce-4fd0-9a7c-e76073d81aa5"
		appID        = "132f079c-6114-457c-8d5a-7f771ac4d6ae"
		databaseID   = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
		deploymentID = "d12e4cb2-31ef-4532-9794-ca06f46b7e4a"
		rehearsalID  = "c2f00ee2-fd2b-41e2-bf0f-d2192cf14577"
	)
	for _, tc := range []struct {
		status, phase, reason string
		exit                  int
	}{
		{api.RestoreSwitchVerificationPassed, "completed", "restore_switch_probe_matched", 0},
		{api.RestoreSwitchVerificationFailed, "completed", "restore_switch_probe_body_mismatch", 2},
		{api.RestoreSwitchVerificationStale, "completed", "restore_switch_binding_changed", 5},
		{api.RestoreSwitchVerificationPending, "restoring", "restore_switch_pending", 3},
		{api.RestoreSwitchVerificationUnavailable, "completed", "restore_switch_probe_missing", 3},
	} {
		t.Run(tc.status, func(t *testing.T) {
			var stdout bytes.Buffer
			oldStdout := *main.OsStdout
			*main.OsStdout = &stdout
			t.Cleanup(func() { *main.OsStdout = oldStdout })
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				if r.Method != http.MethodPost || r.URL.RequestURI() != "/v1/apps/checkout/database-switches/"+switchID+"/restore/verification" ||
					len(raw) != 0 || err != nil {
					t.Errorf("unexpected verification request %s %s %q (%v)", r.Method, r.URL, raw, err)
				}
				probe := api.PostgresRestoreSwitchProbe{Status: tc.status, Code: tc.reason, Detail: "Observed verification outcome."}
				if tc.status == api.RestoreSwitchVerificationPassed {
					now := time.Now().UTC()
					probe.CheckedAt, probe.HTTPStatus, probe.ContentCheck, probe.EnvironmentKey = &now, http.StatusOK, "passed", "DATABASE_URL"
				} else {
					probe.NextAction = "inspect_switch"
				}
				_ = json.NewEncoder(w).Encode(api.PostgresRestoreSwitchVerification{
					SwitchID: switchID, SwitchPhase: tc.phase, App: "checkout", AppID: appID, Scope: "staging",
					DeploymentID: deploymentID, TargetDatabaseID: databaseID, RehearsalRunID: rehearsalID,
					Verification: probe,
				})
			}))
			defer server.Close()
			t.Setenv("FAAS_API", server.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_test")
			if code := main.Run([]string{"postgres", "restore-switch", "verify", switchID, "--app", "checkout", "--json"}); code != tc.exit {
				t.Fatalf("exit %d, want %d: %s", code, tc.exit, &stdout)
			}
			var out api.PostgresRestoreSwitchVerification
			if err := json.Unmarshal(stdout.Bytes(), &out); err != nil || out.SwitchPhase != tc.phase ||
				out.Verification.Status != tc.status || out.Verification.Code != tc.reason {
				t.Fatalf("verification receipt = %s (%v)", &stdout, err)
			}
		})
	}
}

func TestPostgresRestoreSwitchStatusCLI(t *testing.T) {
	const (
		switchID = "bc055def-22ce-4fd0-9a7c-e76073d81aa5"
		appID    = "132f079c-6114-457c-8d5a-7f771ac4d6ae"
		failedID = "c2f00ee2-fd2b-41e2-bf0f-d2192cf14577"
		passedID = "d12e4cb2-31ef-4532-9794-ca06f46b7e4a"
	)
	now := time.Now().UTC()
	attempt := api.PostgresRestoreSwitchVerification{
		SwitchID: switchID, SwitchPhase: "completed", App: "checkout", AppID: appID, Scope: "staging",
		DeploymentID: appID, TargetDatabaseID: appID, RehearsalRunID: appID,
		AttemptID: failedID, AttemptedAt: &now,
		Verification: api.PostgresRestoreSwitchProbe{Status: api.RestoreSwitchVerificationFailed,
			Code: "restore_switch_probe_body_mismatch", Detail: "The body changed.", NextAction: "inspect_probe"},
	}
	prior := now.Add(-time.Minute)
	pass := attempt
	pass.AttemptID, pass.AttemptedAt, pass.App = passedID, &prior, "checkout-old"
	pass.Verification = api.PostgresRestoreSwitchProbe{Status: api.RestoreSwitchVerificationPassed,
		Code: "restore_switch_probe_matched", Detail: "Matched.", CheckedAt: &prior,
		HTTPStatus: http.StatusOK, ContentCheck: "passed", EnvironmentKey: "DATABASE_URL"}
	var stdout bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = previous })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/apps/checkout/database-switches/"+switchID+"/restore/verification" {
			t.Errorf("status issued %s %s", r.Method, r.URL)
		}
		out := api.PostgresRestoreSwitchStatus{
			App: "checkout", Switch: api.DatabaseSwitch{ID: switchID, AppID: appID, Phase: "completed", Scope: "staging"},
			LatestAttempt: &attempt, LastPass: &pass,
		}
		if r.URL.RawQuery != "" {
			current := r.URL.RawQuery == "max_age=30m0s&require_current=true"
			if !current && r.URL.RawQuery != "max_age=30m0s" {
				t.Errorf("unexpected gate query %q", r.URL.RawQuery)
			}
			if current {
				out.LatestAttempt = &pass
				out.Switch.TargetDeploymentID, out.Switch.TargetDatabaseID = appID, appID
			}
			verdict := out.EvaluateVerification(now, 30*time.Minute)
			if current {
				verdict.RequireCurrent, verdict.CurrentTarget = true, api.RestoreSwitchCurrentTargetChanged
				verdict.Passed, verdict.Status, verdict.Code = false, "stale", "restore_switch_binding_changed"
				verdict.Detail, verdict.NextAction, verdict.EvidenceAttemptID = "The binding moved.", "inspect_switch_target", ""
			}
			out.Check = &verdict
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	if code := main.Run([]string{"postgres", "restore-switch", "status", switchID, "--app", "checkout", "--json"}); code != 0 {
		t.Fatalf("status exited %d: %s", code, &stdout)
	}
	var out api.PostgresRestoreSwitchStatus
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil || out.LatestAttempt == nil || out.LatestAttempt.AttemptID != failedID ||
		out.LastPass == nil || out.LastPass.AttemptID != passedID || out.LastPass.App != "checkout-old" {
		t.Fatalf("status receipt = %s (%v)", &stdout, err)
	}
	stdout.Reset()
	if code := main.Run([]string{"postgres", "restore-switch", "check", switchID, "--app", "checkout", "--max-age", "30m", "--json"}); code != 1 {
		t.Fatalf("blocked gate exited %d: %s", code, &stdout)
	}
	out = api.PostgresRestoreSwitchStatus{}
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil || out.Check == nil || out.Check.Passed ||
		out.Check.Code != "restore_switch_verification_failed" || out.LastPass == nil || out.LastPass.AttemptID != passedID {
		t.Fatalf("blocked gate discarded evidence: %s (%v)", &stdout, err)
	}
	stdout.Reset()
	if code := main.Run([]string{"postgres", "restore-switch", "check", switchID, "--app", "checkout",
		"--max-age", "30m", "--require-current", "--json"}); code != 1 {
		t.Fatalf("drift gate exited %d: %s", code, &stdout)
	}
	out = api.PostgresRestoreSwitchStatus{}
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil || out.Check == nil || out.Check.Passed ||
		out.Check.CurrentTarget != api.RestoreSwitchCurrentTargetChanged || out.Check.Code != "restore_switch_binding_changed" ||
		out.LastPass == nil || out.LastPass.AttemptID != passedID || out.LatestAttempt == nil || out.LatestAttempt.AttemptID != passedID {
		t.Fatalf("current gate did not preserve the fresh receipt: %s (%v)", &stdout, err)
	}
}
