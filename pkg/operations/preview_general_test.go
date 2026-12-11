// adr: 20261017102231 — beta admission opens every tenant and kind of an app
// through the General hook; without it the cohort file still decides.
package operations

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestPreviewGeneralAdmission(t *testing.T) {
	account, app, other := uuid.NewString(), uuid.NewString(), uuid.NewString()
	open := map[string]bool{account + "/" + app: true}
	general := func(a, b string) bool { return open[a+"/"+b] }
	tenant := uuid.NewString()
	kinds := []string{ExecutionHTTP, ExecutionWorkflow, ExecutionJob}

	tests := []struct {
		name    string
		gate    *PreviewAdmission
		account string
		app     string
		want    bool
		code    string
	}{
		{"no file, general open", &PreviewAdmission{General: general}, account, app, true, "general_admission"},
		{"no file, other app", &PreviewAdmission{General: general}, account, other, false, "preview_not_configured"},
		{"no hook", &PreviewAdmission{}, account, app, false, "preview_not_configured"},
		{"closed file, general open", &PreviewAdmission{Path: filepath.Join(t.TempDir(), "missing.json"), General: general}, account, app, true, "general_admission"},
		{"closed file, general shut", &PreviewAdmission{Path: filepath.Join(t.TempDir(), "missing.json"), General: general}, other, app, false, "preview_policy_unavailable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, kind := range kinds {
				o := tt.gate.ObserveKind(tt.account, tt.app, "production", tenant, kind)
				if o.Allowed != tt.want || o.Code != tt.code {
					t.Fatalf("kind %s: observation %+v, want allowed=%v code=%s", kind, o, tt.want, tt.code)
				}
				if got := tt.gate.AllowsTenantKind(tt.account, tt.app, "staging", uuid.NewString(), kind); got != tt.want {
					t.Fatalf("kind %s: any tenant and scope = %v, want %v", kind, got, tt.want)
				}
			}
			if got := tt.gate.AllowsDefinitionKinds(tt.account, tt.app, "production", kinds); got != tt.want {
				t.Fatalf("definition batch = %v, want %v", got, tt.want)
			}
			// General admission never opens an invalid execution kind or an
			// empty tenant.
			if tt.gate.AllowsTenantKind(tt.account, tt.app, "production", tenant, "*") || tt.gate.AllowsTenantKind(tt.account, tt.app, "production", "", ExecutionHTTP) {
				t.Fatal("general admission widened past valid kinds and tenants")
			}
		})
	}
}

// With the hook shut, a valid cohort file still admits exactly its cohort.
func TestPreviewGeneralFallsBackToCohort(t *testing.T) {
	now := time.Now().UTC()
	c := PreviewCohort{AccountID: uuid.NewString(), AppID: uuid.NewString(), Scope: "production", PlatformTenantIDs: []string{uuid.NewString()}}
	p := PreviewPolicy{Version: 1, Enabled: true, NotBefore: now.Add(-time.Minute), ExpiresAt: now.Add(time.Minute), Cohorts: []PreviewCohort{c}}
	path := filepath.Join(t.TempDir(), "preview.json")
	raw, _ := json.Marshal(p)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	g := &PreviewAdmission{Path: path, Now: func() time.Time { return now }, General: func(string, string) bool { return false }}
	if !g.AllowsTenantKind(c.AccountID, c.AppID, c.Scope, c.PlatformTenantIDs[0], ExecutionHTTP) {
		t.Fatal("cohort member refused with general admission shut")
	}
	if g.AllowsTenantKind(c.AccountID, c.AppID, c.Scope, c.PlatformTenantIDs[0], ExecutionJob) || g.AllowsTenantKind(c.AccountID, c.AppID, c.Scope, uuid.NewString(), ExecutionHTTP) {
		t.Fatal("shut general admission widened the cohort")
	}
}
