package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestProjectEnvironmentPromotionPostgresRecoveryCLI(t *testing.T) {
	backupCommand := []string{"gregale", "postgres", "backup", "status", "db-id", "--json"}
	command := []string{"gregale", "postgres", "restore-drill-status", "db-id", "latest-run", "--json"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/projects/shop/environments/production/promotion-preview" || r.URL.Query().Get("from") != "staging" || r.URL.Query().Get("backup_max_age") != "24h0m0s" {
			t.Errorf("unexpected preview request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		writeJSONTest(w, api.ProjectEnvironmentPromotionPreviewResponse{
			ProjectSlug: "shop", FromEnvironment: "staging", ToEnvironment: "production", CanPromote: true, ApprovalRequired: true,
			PostgresRecovery: &api.ProjectPromotionPostgresRecovery{
				Environment: "production", BackupMaxAgeSeconds: 86400, Status: "attention", Code: "postgres_recovery_needs_attention",
				Databases: []api.ProjectPromotionRecoveryDatabase{{
					DatabaseID: "db-id", Name: "orders", Status: "failed", LatestRunID: "latest-run",
					BackupCheck: &api.ManagedPostgresBackupCheck{
						DatabaseID: "db-id", Status: "unverified", Code: "backup_verification_missing", EvaluatedAt: time.Now(), MaxAgeSeconds: 86400,
						LatestArchiveID: "archive-b", LastPassed: &api.ManagedPostgresBackupVerification{ArchiveID: "archive-a", RunID: "run-a"},
						Action: &api.ManagedPostgresRecoveryAction{CommandArgs: backupCommand},
					},
					Action:   &api.ManagedPostgresRecoveryAction{CommandArgs: command},
					Bindings: []api.ProjectPromotionRecoveryBinding{{WorkloadSlug: "shop-api", EnvironmentKey: "DATABASE_URL", State: "ready"}},
				}},
			},
		})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, jsonMode := range []bool{false, true} {
		t.Run(map[bool]string{false: "text", true: "json"}[jsonMode], func(t *testing.T) {
			resetJSONOut(t)
			oldOut, oldErr, oldJSON := osStdout, osStderr, jsonOutput
			var out, errOut bytes.Buffer
			osStdout, osStderr, jsonOutput = &out, &errOut, jsonMode
			t.Cleanup(func() { osStdout, osStderr, jsonOutput = oldOut, oldErr, oldJSON })
			if code := cmdProjectsEnvironmentPromotionPreview([]string{"shop", "--from", "staging", "--to", "production", "--backup-max-age", "24h"}); code != 0 {
				t.Fatalf("preview exit=%d output=%s errors=%s", code, &out, &errOut)
			}
			if !jsonMode {
				for _, want := range []string{"can promote: true", "approval required: true", "PostgreSQL recovery advisory (production): attention", "shop-api / DATABASE_URL", strings.Join(command, " "),
					"Portable backup unverified [backup_verification_missing]", "Latest archive archive-b", "Last verified archive archive-a", strings.Join(backupCommand, " ")} {
					if !strings.Contains(out.String(), want) {
						t.Errorf("preview missing %q: %s", want, &out)
					}
				}
				return
			}
			var preview api.ProjectEnvironmentPromotionPreviewResponse
			if err := json.Unmarshal(out.Bytes(), &preview); err != nil {
				t.Fatal(err)
			}
			if !preview.CanPromote || !preview.ApprovalRequired || preview.PostgresRecovery == nil ||
				len(preview.PostgresRecovery.Databases) != 1 || preview.PostgresRecovery.Databases[0].Action == nil ||
				!slices.Equal(preview.PostgresRecovery.Databases[0].Action.CommandArgs, command) {
				t.Fatalf("unexpected structured preview: %s", &out)
			}
			check := preview.PostgresRecovery.Databases[0].BackupCheck
			if check == nil || check.Passed || check.Status != "unverified" || check.LatestArchiveID != "archive-b" ||
				check.LastPassed == nil || check.LastPassed.ArchiveID != "archive-a" || check.Action == nil ||
				!slices.Equal(check.Action.CommandArgs, backupCommand) {
				t.Fatalf("unexpected structured backup advisory: %s", &out)
			}
		})
	}
}

func TestProjectEnvironmentPromotionBackupPolicyCLI(t *testing.T) {
	var updates, warnings []int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/projects/shop/environments/production" {
			t.Errorf("unexpected route %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method == http.MethodPatch {
			var request api.UpdateProjectEnvironmentRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Protected != nil ||
				request.PromotionBackupMaxAgeSeconds == nil && request.PromotionBackupWarnBeforeSeconds == nil {
				t.Errorf("invalid policy update: %+v (%v)", request, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if request.PromotionBackupMaxAgeSeconds != nil {
				updates = append(updates, *request.PromotionBackupMaxAgeSeconds)
			}
			if request.PromotionBackupWarnBeforeSeconds != nil {
				warnings = append(warnings, *request.PromotionBackupWarnBeforeSeconds)
			}
		} else if r.Method != http.MethodGet {
			t.Errorf("unexpected method %s", r.Method)
		}
		var policy *api.ProjectPromotionBackupPolicy
		if n := len(updates); n > 0 {
			policy = &api.ProjectPromotionBackupPolicy{Revision: int64(n), MaxAgeSeconds: updates[n-1]}
		}
		var warnBefore int64
		if n := len(warnings); n > 0 {
			warnBefore = warnings[n-1]
		}
		writeJSONTest(w, api.ProjectEnvironmentResponse{Slug: "production", Protected: true, PromotionBackupPolicy: policy, PromotionBackupWarnBeforeSeconds: warnBefore})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	resetJSONOut(t)
	oldOut, oldErr, oldJSON := osStdout, osStderr, jsonOutput
	var out, errOut bytes.Buffer
	osStdout, osStderr, jsonOutput = &out, &errOut, false
	t.Cleanup(func() { osStdout, osStderr, jsonOutput = oldOut, oldErr, oldJSON })
	for _, tc := range []struct {
		flags []string
		want  string
	}{
		{[]string{"--max-age", "24h"}, "within 24h0m0s (policy revision 1)"},
		{[]string{"--warn-before", "2h"}, "Email warning 2h0m0s before backup evidence expires"},
		{nil, "within 24h0m0s (policy revision 1)"},
		{[]string{"--warn-before", "off"}, "within 24h0m0s (policy revision 1)"},
		{[]string{"--max-age", "off"}, "promotion backup policy is off"},
	} {
		out.Reset()
		args := append([]string{"backup-policy", "shop", "production"}, tc.flags...)
		if code := cmdProjectsEnvironments(args); code != 0 || !strings.Contains(out.String(), tc.want) {
			t.Fatalf("policy command exit=%d stdout=%s stderr=%s", code, &out, &errOut)
		}
	}
	if !slices.Equal(updates, []int64{86400, 0}) || !slices.Equal(warnings, []int64{7200, 0}) {
		t.Fatalf("unexpected policy updates: ages=%v warnings=%v", updates, warnings)
	}
}
