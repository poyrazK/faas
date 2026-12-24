// adr: 20261223090000
package apidserver_test

import (
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/platformflags"
)

// Explaining an issue needs both the agents capability and its own: with
// either off, the routes answer like unregistered ones and Issues is
// unaffected.
func TestIssueExplanationsNeedTheAgentsCapability(t *testing.T) {
	e := entityAPISetup(t)
	if err := e.s.InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	e.s.ConfigureAgentsForTest()
	const path = "/v1/apps/shop/issues/00000000-0000-4000-8000-0000000000aa/explanations"
	release := func(id string) {
		allow := true
		e.s.SeedPlatformFlag(capabilityFlag(t, id), platformflags.Definition{Enabled: true,
			Rules: []platformflags.Rule{{ID: "explain-test", Accounts: []string{e.acct.ID}, Value: &allow}}})
	}
	hidden := func(when string) {
		t.Helper()
		for _, method := range []string{http.MethodPost, http.MethodGet} {
			assertUnregisteredRoute(t, e.do(t, method, path, nil, nil))
		}
		assertUnregisteredRoute(t, e.do(t, http.MethodGet, path+"/00000000-0000-4000-8000-0000000000bb", nil, nil))
		if t.Failed() {
			t.Fatal(when)
		}
	}
	hideAgents(t, e.s)
	hidden("before any release")
	release("issue-explanations")
	hidden("without agents")
	release("agents")
	// The gate lets the request through; the app itself does not exist.
	res := e.do(t, http.MethodGet, path, nil, nil)
	if res.Code != http.StatusNotFound || res.Body.String() == e.do(t, http.MethodGet, "/v1/no-such-route", nil, nil).Body.String() {
		t.Fatalf("released = %d %s", res.Code, res.Body)
	}
}
