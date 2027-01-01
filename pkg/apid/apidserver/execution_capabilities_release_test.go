package apidserver_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// adr: 20261114030000 — the runs capabilities answer offers stored files and
// the other run extensions only to an account whose routes the run-extensions
// capability releases, so no account is told of a feature that answers 404.
func TestRunsCapabilitiesOfferExtensionsOnlyWhenReleased(t *testing.T) {
	e := entityAPISetup(t)
	if err := e.s.InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	e.s.WithExecutionAPIEnabled(true).WithExecutionV2Enabled(true).WithExtendedExecutionsEnabled(true)
	check := func(released bool) {
		t.Helper()
		rec := e.do(t, http.MethodGet, "/v1/executions/capabilities", nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("capabilities = %d %s", rec.Code, rec.Body.String())
		}
		var out api.ExecutionCapabilitiesResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if !out.AdmissionAvailable {
			t.Fatalf("plain runs are unavailable: %s", rec.Body.String())
		}
		if out.ExtendedAdmissions != released || (out.FileLimits != nil) != released || out.RunControls.ConfigurationAvailable != released {
			t.Fatalf("extensions offered = %s, want released = %v", rec.Body.String(), released)
		}
		for _, class := range out.ExecutionClasses {
			if want := released || class.Class == api.ExecutionClassStandard; class.AdmissionAvailable != want {
				t.Fatalf("class %s available = %v, want %v", class.Class, class.AdmissionAvailable, want)
			}
		}
		if hidden := e.do(t, http.MethodGet, "/v1/run-history", nil, nil).Code == http.StatusNotFound; hidden == released {
			t.Fatalf("run history route hidden = %v, want %v", hidden, !released)
		}
	}
	check(false)
	allow := true
	e.s.SeedPlatformFlag(capabilityFlag(t, "run-extensions"), platformflags.Definition{Enabled: true,
		Rules: []platformflags.Rule{{ID: "runs-test", Accounts: []string{e.acct.ID}, Value: &allow}}})
	check(true)
}
