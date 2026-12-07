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

func TestProjectEnvironmentPromotionBackupReceiptCLI(t *testing.T) {
	now := time.Now().UTC()
	captured, verified, finished := now.Add(-time.Hour), now.Add(-time.Minute), now.Add(-time.Second)
	database := api.ProjectPromotionBackupReceiptDatabase{
		Verification: api.ManagedPostgresBackupVerification{
			DatabaseID: "orders", ArchiveID: "archive-a", RunID: "run-a", State: "passed",
			CapturedAt: &captured, DeliveredAt: captured.Add(time.Minute), CheckedAt: &verified, FinishedAt: &finished, CreatedAt: verified,
		},
		Bindings: []api.ProjectPromotionRecoveryBinding{{WorkloadSlug: "checkout", AppID: "app-one", BindingID: "binding", EnvironmentKey: "DATABASE_URL"}},
	}
	database.Action = database.ReadOnlyAction("")
	record := api.ProjectEnvironmentPromotionStatusResponse{
		PromotionID: "promotion-1", ProjectSlug: "shop", FromEnvironment: "staging", ToEnvironment: "production", Status: "succeeded",
		BackupReceipt: &api.ProjectPromotionBackupReceipt{
			EnvironmentID: "env-production", Policy: api.ProjectPromotionBackupPolicy{Revision: 7, MaxAgeSeconds: 86400},
			Status: "ready", EvaluatedAt: now, Databases: []api.ProjectPromotionBackupReceiptDatabase{database},
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/projects/shop/environments/production/promotions/promotion-1" {
			t.Errorf("unexpected status read: %s %s", r.Method, r.URL)
		}
		writeJSONTest(w, record)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	args := []string{"status", "shop", "promotion-1", "--to", "production"}
	backupCheckArgs := []string{"gregale", "environment", "backup-check", "shop", "production", "--json"}
	for _, asJSON := range []bool{false, true} {
		resetJSONOut(t)
		oldOut, oldErr, oldJSON := osStdout, osStderr, jsonOutput
		var out, errOut bytes.Buffer
		osStdout, osStderr, jsonOutput = &out, &errOut, asJSON
		exit := cmdProjectsEnvironments(args)
		osStdout, osStderr, jsonOutput = oldOut, oldErr, oldJSON
		if exit != 0 {
			t.Fatalf("status exit=%d output=%s errors=%s", exit, &out, &errOut)
		}
		if asJSON {
			var got struct {
				api.ProjectEnvironmentPromotionStatusResponse
				projectEnvironmentPromotionPostgres
			}
			if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.BackupReceipt == nil || !got.BackupReceipt.Valid() ||
				got.BackupReceipt.Policy.Revision != 7 || got.BackupReceipt.Databases[0].Verification.ArchiveID != "archive-a" {
				t.Fatalf("JSON lost recorded evidence: %s (%v)", &out, err)
			}
			if got.BackupCheckFollowUp == nil || !slices.Equal(got.BackupCheckFollowUp.CommandArgs, backupCheckArgs) ||
				got.BackupCheckFollowUp.Code != "check_environment_backups" || got.PostgresNextGate != "" {
				t.Fatalf("JSON has the wrong backup check follow-up: %s", &out)
			}
		} else {
			for _, want := range []string{"policy revision 7", "archive-a", "checkout / DATABASE_URL",
				"gregale postgres backup status orders --run-id run-a --json", strings.Join(backupCheckArgs, " ")} {
				if !strings.Contains(out.String(), want) {
					t.Errorf("human status is missing %q: %s", want, &out)
				}
			}
		}
	}

	resetJSONOut(t)
	oldOut, oldJSON := osStdout, jsonOutput
	var waitOut bytes.Buffer
	osStdout, jsonOutput = &waitOut, true
	exit := renderProjectEnvironmentPromotionWait(record, false, time.Second)
	osStdout, jsonOutput = oldOut, oldJSON
	var waited projectEnvironmentPromotionWaitReceipt
	if err := json.Unmarshal(waitOut.Bytes(), &waited); exit != 0 || err != nil ||
		waited.Promotion.BackupReceipt == nil || waited.Promotion.BackupReceipt.Policy.Revision != 7 ||
		waited.BackupCheckFollowUp == nil || !slices.Equal(waited.BackupCheckFollowUp.CommandArgs, backupCheckArgs) ||
		waited.PostgresNextGate != "" {
		t.Fatalf("wait receipt lost the admission evidence or current check: exit=%d %s (%v)", exit, &waitOut, err)
	}
}
