// adr: 20261226173000
package apidserver_test

import (
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/platformflags"
)

// Fixing an issue needs its own capability on top of explaining one: until
// then the routes answer like unregistered ones.
func TestIssueFixesNeedTheirCapability(t *testing.T) {
	e := entityAPISetup(t)
	if err := e.s.InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	e.s.ConfigureAgentsForTest()
	const path = "/v1/apps/shop/issues/00000000-0000-4000-8000-0000000000aa/fixes"
	const one = path + "/00000000-0000-4000-8000-0000000000bb"
	release := func(id string) {
		allow := true
		e.s.SeedPlatformFlag(capabilityFlag(t, id), platformflags.Definition{Enabled: true,
			Rules: []platformflags.Rule{{ID: "fix-test", Accounts: []string{e.acct.ID}, Value: &allow}}})
	}
	hidden := func(when string) {
		t.Helper()
		for _, route := range [][2]string{{http.MethodPost, path}, {http.MethodGet, path}, {http.MethodGet, one}, {http.MethodPost, one + "/pull-request"}} {
			assertUnregisteredRoute(t, e.do(t, route[0], route[1], nil, nil))
		}
		if t.Failed() {
			t.Fatal(when)
		}
	}
	hideAgents(t, e.s)
	release("agents")
	release("issue-explanations")
	hidden("without its own capability")
	release("issue-fixes")
	// The gate lets the request through; the app itself does not exist.
	res := e.do(t, http.MethodGet, path, nil, nil)
	if res.Code != http.StatusNotFound || res.Body.String() == e.do(t, http.MethodGet, "/v1/no-such-route", nil, nil).Body.String() {
		t.Fatalf("released = %d %s", res.Code, res.Body)
	}
}
