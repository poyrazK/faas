// adr: 20261017102231 — beta admission opens an app's tenants for the kinds
// the General hook decides; without an open decision the cohort file decides.
package operations

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestPreviewGeneralAdmission(t *testing.T) {
	account, app, other := uuid.NewString(), uuid.NewString(), uuid.NewString()
	decide := func(kinds []string) func(string, string) GeneralDecision {
		return func(_, b string) GeneralDecision {
			if b != app {
				return GeneralDecision{Reason: "general_admission_flag_off"}
			}
			return GeneralDecision{Open: true, Kinds: kinds}
		}
	}
	tenant := uuid.NewString()
	missing := filepath.Join(t.TempDir(), "missing.json")

	tests := []struct {
		name  string
		gate  *PreviewAdmission
		app   string
		kinds []string // kinds admitted
		code  string
	}{
		{"open, every kind", &PreviewAdmission{General: decide(ExecutionKinds())}, app, ExecutionKinds(), "general_admission"},
		{"open, job closed", &PreviewAdmission{General: decide([]string{ExecutionHTTP, ExecutionWorkflow})}, app, []string{ExecutionHTTP, ExecutionWorkflow}, "general_admission"},
		{"open, no kind", &PreviewAdmission{General: decide([]string{})}, app, nil, "general_admission"},
		{"refused app reports the reason", &PreviewAdmission{General: decide(ExecutionKinds())}, other, nil, "general_admission_flag_off"},
		{"refused app over a closed file", &PreviewAdmission{Path: missing, General: decide(ExecutionKinds())}, other, nil, "general_admission_flag_off"},
		{"open over a closed file", &PreviewAdmission{Path: missing, General: decide(ExecutionKinds())}, app, ExecutionKinds(), "general_admission"},
		{"no hook", &PreviewAdmission{}, app, nil, "preview_not_configured"},
		{"switch off falls back", &PreviewAdmission{Path: missing, General: func(string, string) GeneralDecision { return GeneralDecision{} }}, app, nil, "preview_policy_unavailable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if o := tt.gate.ObserveCohort(account, tt.app, "production", tenant); o.Code != tt.code {
				t.Fatalf("cohort observation %+v, want code %s", o, tt.code)
			}
			for _, kind := range ExecutionKinds() {
				want := slices.Contains(tt.kinds, kind)
				if got := tt.gate.AllowsTenantKind(account, tt.app, "staging", uuid.NewString(), kind); got != want {
					t.Fatalf("kind %s for any tenant and scope = %v, want %v", kind, got, want)
				}
			}
			if got, want := tt.gate.AllowsDefinitionKinds(account, tt.app, "production", ExecutionKinds()), len(tt.kinds) == 3; got != want {
				t.Fatalf("definition batch = %v, want %v", got, want)
			}
			// No decision opens an invalid kind or an empty tenant.
			if tt.gate.AllowsTenantKind(account, tt.app, "production", tenant, "*") || tt.gate.AllowsTenantKind(account, tt.app, "production", "", ExecutionHTTP) {
				t.Fatal("general admission widened past valid kinds and tenants")
			}
		})
	}
}

// With the switch off, a valid cohort file still admits exactly its cohort;
// with it on, the file cannot reopen a kind the switch closed.
func TestPreviewGeneralAndCohortFile(t *testing.T) {
	now := time.Now().UTC()
	c := PreviewCohort{AccountID: uuid.NewString(), AppID: uuid.NewString(), Scope: "production", PlatformTenantIDs: []string{uuid.NewString()},
		ExecutionKinds: ExecutionKinds()}
	p := PreviewPolicy{Version: 1, Enabled: true, NotBefore: now.Add(-time.Minute), ExpiresAt: now.Add(time.Minute), Cohorts: []PreviewCohort{c}}
	path := filepath.Join(t.TempDir(), "preview.json")
	raw, _ := json.Marshal(p)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	off := &PreviewAdmission{Path: path, Now: func() time.Time { return now }, General: func(string, string) GeneralDecision { return GeneralDecision{} }}
	if !off.AllowsTenantKind(c.AccountID, c.AppID, c.Scope, c.PlatformTenantIDs[0], ExecutionJob) {
		t.Fatal("cohort member refused with the switch off")
	}
	if off.AllowsTenantKind(c.AccountID, c.AppID, c.Scope, uuid.NewString(), ExecutionHTTP) {
		t.Fatal("switch off widened the cohort")
	}
	noJobs := &PreviewAdmission{Path: path, Now: func() time.Time { return now }, General: func(string, string) GeneralDecision {
		return GeneralDecision{Open: true, Kinds: []string{ExecutionHTTP, ExecutionWorkflow}}
	}}
	if noJobs.AllowsTenantKind(c.AccountID, c.AppID, c.Scope, c.PlatformTenantIDs[0], ExecutionJob) {
		t.Fatal("cohort file reopened a kind the switch closed")
	}
}

func TestParseExecutionKinds(t *testing.T) {
	tests := []struct {
		in      string
		want    []string
		wantErr bool
	}{
		{"http,workflow,job", []string{"http", "workflow", "job"}, false},
		{" http , job ", []string{"http", "job"}, false},
		{"", []string{}, false},
		{"http,http", nil, true},
		{"http,cron", nil, true},
		{"HTTP", nil, true},
	}
	for _, tt := range tests {
		got, err := ParseExecutionKinds(tt.in)
		if (err != nil) != tt.wantErr || (!tt.wantErr && !slices.Equal(got, tt.want)) {
			t.Fatalf("ParseExecutionKinds(%q) = %v, %v; want %v, err %v", tt.in, got, err, tt.want, tt.wantErr)
		}
	}
}
