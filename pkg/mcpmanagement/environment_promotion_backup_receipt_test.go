package mcpmanagement

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestEnvironmentPromotionBackupReceiptConsent(t *testing.T) {
	for _, tc := range []struct {
		name          string
		scope         string
		environmentID string
		bindingAppID  string
		visible       bool
		releaseOnly   bool
	}{
		{"authorized", api.ScopeManagedPostgresRead, "env-production", "app-one", true, false},
		{"release toolset only", api.ScopeManagedPostgresRead, "env-production", "app-one", true, true},
		{"project reader", "", "env-production", "app-one", false, false},
		{"historical binding outside consent", api.ScopeManagedPostgresRead, "env-production", "app-other", false, false},
		{"historical environment outside consent", api.ScopeManagedPostgresRead, "env-old", "app-one", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := newEnvironmentFixture(t)
			now := time.Now().UTC()
			admitted := now.Add(-5 * time.Minute)
			captured, checked, finished := now.Add(-2*time.Hour), admitted.Add(-time.Minute), admitted.Add(-time.Second)
			database := api.ProjectPromotionBackupReceiptDatabase{
				Verification: api.ManagedPostgresBackupVerification{
					DatabaseID: "db-production", ArchiveID: "archive-admitted", RunID: "66666666-6666-4666-8666-666666666666", State: "passed",
					CapturedAt: &captured, DeliveredAt: captured.Add(time.Minute), CheckedAt: &checked, FinishedAt: &finished, CreatedAt: checked,
				},
				Bindings: []api.ProjectPromotionRecoveryBinding{{AppID: tc.bindingAppID, WorkloadSlug: "alpha", BindingID: "historical-binding", EnvironmentKey: "DATABASE_URL"}},
			}
			database.Action = database.ReadOnlyAction("")
			var readinessReads atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/projects/shop/environments/production/backup-check" {
					readinessReads.Add(1)
					if r.Method != http.MethodGet || r.URL.RawQuery != "" {
						t.Errorf("expected an unqualified read of the saved policy, got %s %s", r.Method, r.URL)
					}
					run := &database.Verification
					age := now.Sub(captured).Seconds()
					check := api.ManagedPostgresBackupCheck{
						DatabaseID: run.DatabaseID, Status: "stale", Code: "backup_archive_stale",
						Detail: "The admitted archive exceeds the current capture limit.", EvaluatedAt: now, MaxAgeSeconds: 3600,
						LatestArchiveID: run.ArchiveID, LastDeliveredAt: &run.DeliveredAt, CapturedAt: run.CapturedAt,
						CheckedAt: run.CheckedAt, ArchiveAgeSeconds: &age, LastPassed: run,
					}
					check.Action = check.ReadOnlyAction("")
					_ = json.NewEncoder(w).Encode(api.ProjectEnvironmentBackupCheckResponse{
						ProjectSlug: "shop", ProjectID: "project-one", Environment: "production", EnvironmentID: "env-production",
						InventoryComplete: true, Status: "blocked", Code: "environment_backup_check_blocked",
						EvaluatedAt: now, MaxAgeSeconds: 3600, MaxAgeSource: "policy",
						Policy:    &api.ProjectPromotionBackupPolicy{Revision: 4, MaxAgeSeconds: 3600},
						Workloads: []api.ProjectEnvironmentBackupWorkload{{AppID: "app-one", WorkloadSlug: "alpha"}},
						Databases: []api.ProjectEnvironmentBackupDatabase{{BackupCheck: check, Bindings: database.Bindings}},
					})
					return
				}
				if r.URL.Path != "/v1/projects/shop/environments/production/promotions/promotion-one" {
					f.serve(w, r)
					return
				}
				_ = json.NewEncoder(w).Encode(api.ProjectEnvironmentPromotionStatusResponse{
					PromotionID: "promotion-one", ProjectSlug: "shop", FromEnvironment: "staging", ToEnvironment: "production", Status: "succeeded",
					BackupReceipt: &api.ProjectPromotionBackupReceipt{
						EnvironmentID: tc.environmentID, Policy: api.ProjectPromotionBackupPolicy{Revision: 3, MaxAgeSeconds: 86400},
						Status: "ready", EvaluatedAt: admitted, Databases: []api.ProjectPromotionBackupReceiptDatabase{database},
					},
				})
			}))
			t.Cleanup(srv.Close)
			opts := environmentTestOptions(srv, false)
			opts.Capabilities = []string{api.ScopeAppsRead, api.ScopeProjectEnvironmentRead, tc.scope}
			opts.Toolsets = []string{ToolsetRelease}
			if !tc.releaseOnly {
				opts.Toolsets = append(opts.Toolsets, ToolsetDiagnose)
			}
			cs, ctx := connectConfiguredTestServer(t, srv, opts, "2026-07-28")
			out := callTool(t, ctx, cs, "gregale_get_environment_promotion", map[string]any{
				"project": "shop", "environment": "production", "promotion_id": "promotion-one",
			}, false)
			raw, visible := out["backup_receipt"]
			if visible != tc.visible || (out["backup_check_follow_up"] != nil) != tc.visible ||
				string(out["status"]) != `"succeeded"` || out["postgres_next_gate"] != nil || readinessReads.Load() != 0 {
				t.Fatalf("unexpected history visibility: %+v", out)
			}
			if !visible {
				return
			}
			var receipt api.ProjectPromotionBackupReceipt
			if err := json.Unmarshal(raw, &receipt); err != nil || !receipt.Valid() || receipt.Policy.Revision != 3 ||
				receipt.Policy.MaxAgeSeconds != 86400 || receipt.Status != "ready" || len(receipt.Databases) != 1 ||
				!strings.Contains(string(raw), "archive-admitted") || receipt.Databases[0].Action == nil ||
				receipt.Databases[0].Action.RunID != database.Verification.RunID {
				t.Fatalf("missing exact admission evidence: %s (%v)", raw, err)
			}
			var followUp api.ProjectEnvironmentBackupFollowUp
			if err := json.Unmarshal(out["backup_check_follow_up"], &followUp); err != nil ||
				followUp.Code != "check_environment_backups" ||
				!slices.Equal(followUp.CommandArgs, []string{"gregale", "environment", "backup-check", "shop", "production", "--json"}) {
				t.Fatalf("unexpected backup check follow-up: %s (%v)", out["backup_check_follow_up"], err)
			}
			if tc.releaseOnly {
				if followUp.MCPTool != "" || len(followUp.MCPArgs) != 0 {
					t.Fatalf("follow-up names a tool outside the connection's catalog: %+v", followUp)
				}
				return
			}
			if followUp.MCPTool != environmentBackupCheckTool ||
				!maps.Equal(followUp.MCPArgs, map[string]string{"project": "shop", "environment": "production"}) {
				t.Fatalf("unexpected MCP follow-up: %+v", followUp)
			}
			latest := callTool(t, ctx, cs, followUp.MCPTool, followUp.MCPArgs, false)
			var policy api.ProjectPromotionBackupPolicy
			if err := json.Unmarshal(latest["policy"], &policy); err != nil || policy.Revision != 4 ||
				policy.MaxAgeSeconds != 3600 || string(latest["status"]) != `"blocked"` || readinessReads.Load() != 1 {
				t.Fatalf("the follow-up did not evaluate the new saved policy: %+v (%v)", latest, err)
			}
		})
	}
}
