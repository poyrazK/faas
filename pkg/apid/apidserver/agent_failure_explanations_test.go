package apidserver_test

// adr: 20261224201600

import (
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/platformflags"
)

// The failure groups come with the agents capability; explanations of them
// need their own.
func TestFailureExplanationsNeedTheirCapability(t *testing.T) {
	e := entityAPISetup(t)
	if err := e.s.InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	e.s.ConfigureAgentsForTest()
	const path = "/v1/agents/triage/failures/3f2a9c1d5e6b7a80/explanations"
	release := func(id string) {
		allow := true
		e.s.SeedPlatformFlag(capabilityFlag(t, id), platformflags.Definition{Enabled: true,
			Rules: []platformflags.Rule{{ID: "insight-test", Accounts: []string{e.acct.ID}, Value: &allow}}})
	}
	hidden := func() {
		t.Helper()
		for _, method := range []string{http.MethodPost, http.MethodGet} {
			assertUnregisteredRoute(t, e.do(t, method, path, nil, nil))
		}
	}
	hideAgents(t, e.s)
	hidden()
	release("agent-insights")
	hidden()
	release("agents")
	res := e.do(t, http.MethodGet, path, nil, nil)
	if res.Body.String() == e.do(t, http.MethodGet, "/v1/no-such-route", nil, nil).Body.String() {
		t.Fatalf("released = %d %s", res.Code, res.Body)
	}
}
