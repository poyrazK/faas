package apidserver

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/capgate"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/productcap"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261027090013 step 14: a flag released to an organization opens the
// code interpreter to a key of that organization, and to no other key.
func TestSandboxCapabilityFollowsTheRequestsOrganization(t *testing.T) {
	catalog, err := productcap.Load()
	if err != nil {
		t.Fatal(err)
	}
	flag := func(capability string) string {
		key, ok := platformflags.CapabilityFlag(capability)
		if !ok {
			t.Fatalf("%s has no platform flag", capability)
		}
		return key
	}
	org, allow := uuid.NewString(), true
	flags := platformflags.NewSet(map[string]platformflags.Definition{
		flag("agents"): {Enabled: true, Default: true},
		flag(sandboxCodeInterpreterCapability): {Enabled: true, Rules: []platformflags.Rule{
			{ID: "trial", Orgs: []string{org}, Value: &allow},
		}},
	})
	s := &server{capGate: capgate.New(catalog, flags.Snapshot)}
	acct := state.Account{ID: uuid.NewString(), Plan: api.PlanPro}
	for name, tc := range map[string]struct {
		org string
		on  bool
	}{"the organization's key": {org, true}, "another organization's key": {uuid.NewString(), false}, "a personal key": {"", false}} {
		r := httptest.NewRequest(http.MethodPost, "/v1/sandboxes", nil)
		r = r.WithContext(middleware.WithPrincipal(r.Context(), acct, &state.APIKey{ID: uuid.NewString(), OrgID: tc.org}, nil))
		if got := s.sandboxCapabilityOn(r, acct, sandboxCodeInterpreterCapability); got != tc.on {
			t.Errorf("%s: code interpreter on = %t, want %t", name, got, tc.on)
		}
	}
	if s.sandboxCapabilityOn(nil, acct, sandboxCodeInterpreterCapability) {
		t.Error("on without a request")
	}
}
