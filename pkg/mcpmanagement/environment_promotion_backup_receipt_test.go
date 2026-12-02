package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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
	}{
		{"authorized", api.ScopeManagedPostgresRead, "env-production", "app-one", true},
		{"project reader", "", "env-production", "app-one", false},
		{"historical binding outside consent", api.ScopeManagedPostgresRead, "env-production", "app-other", false},
		{"historical environment outside consent", api.ScopeManagedPostgresRead, "env-old", "app-one", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := newEnvironmentFixture(t)
			now := time.Now().UTC()
			captured, checked, finished := now.Add(-time.Hour), now.Add(-time.Minute), now.Add(-time.Second)
			database := api.ProjectPromotionBackupReceiptDatabase{
				Verification: api.ManagedPostgresBackupVerification{
					DatabaseID: "db-production", ArchiveID: "archive-admitted", RunID: "verification-admitted", State: "passed",
					CapturedAt: &captured, DeliveredAt: captured.Add(time.Minute), CheckedAt: &checked, FinishedAt: &finished, CreatedAt: checked,
				},
				Bindings: []api.ProjectPromotionRecoveryBinding{{AppID: tc.bindingAppID, WorkloadSlug: "alpha", BindingID: "historical-binding", EnvironmentKey: "DATABASE_URL"}},
			}
			database.Action = database.ReadOnlyAction("")
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/projects/shop/environments/production/promotions/promotion-one" {
					f.serve(w, r)
					return
				}
				_ = json.NewEncoder(w).Encode(api.ProjectEnvironmentPromotionStatusResponse{
					PromotionID: "promotion-one", ProjectSlug: "shop", FromEnvironment: "staging", ToEnvironment: "production", Status: "succeeded",
					BackupReceipt: &api.ProjectPromotionBackupReceipt{
						EnvironmentID: tc.environmentID, Policy: api.ProjectPromotionBackupPolicy{Revision: 3, MaxAgeSeconds: 86400},
						Status: "ready", EvaluatedAt: now, Databases: []api.ProjectPromotionBackupReceiptDatabase{database},
					},
				})
			}))
			t.Cleanup(srv.Close)
			opts := environmentTestOptions(srv, false)
			opts.Capabilities = []string{api.ScopeAppsRead, api.ScopeProjectEnvironmentRead, tc.scope}
			cs, ctx := connectConfiguredTestServer(t, srv, opts, "2026-07-28")
			out := callTool(t, ctx, cs, "gregale_get_environment_promotion", map[string]any{
				"project": "shop", "environment": "production", "promotion_id": "promotion-one",
			}, false)
			raw, visible := out["backup_receipt"]
			if visible != tc.visible || string(out["status"]) != `"succeeded"` {
				t.Fatalf("unexpected history visibility: %+v", out)
			}
			if !visible {
				return
			}
			var receipt api.ProjectPromotionBackupReceipt
			if err := json.Unmarshal(raw, &receipt); err != nil || !receipt.Valid() || len(receipt.Databases) != 1 ||
				!strings.Contains(string(raw), "archive-admitted") || receipt.Databases[0].Action == nil ||
				receipt.Databases[0].Action.RunID != database.Verification.RunID {
				t.Fatalf("missing exact admission evidence: %s (%v)", raw, err)
			}
		})
	}
}
