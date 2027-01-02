package apidserver_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// adr: 20261027090010 — the agent API belongs to the agents
// capability (ADR-20261023115741): every agent route, any method, answers
// like an unregistered route to an account the capability is not released
// to. A released account reaches the routes. ADR-20261027090013's sandbox
// session routes are agent routes too.
func TestAgentsHiddenUntilReleased(t *testing.T) {
	e := entityAPISetup(t)
	if err := e.s.InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	e.s.ConfigureAgentsForTest()
	const run = "/v1/agent-runs/00000000-0000-4000-8000-0000000000aa"
	const sandbox = "/v1/sandboxes/00000000-0000-4000-8000-0000000000bb"
	const sandboxJob = "/v1/sandbox-jobs/00000000-0000-4000-8000-0000000000dd"
	const sandboxSecret = "/v1/sandbox-job-secrets/example/test/API_TOKEN"
	requests := func() []*httptest.ResponseRecorder {
		return []*httptest.ResponseRecorder{
			e.do(t, http.MethodPost, "/v1/agents", nil, nil),
			e.do(t, http.MethodGet, "/v1/agent-tools/inputs", nil, nil),
			e.do(t, http.MethodGet, "/v1/apps/reports/agent-artifacts/00000000-0000-4000-8000-0000000000aa", nil, nil),
			e.do(t, http.MethodPost, "/v1/agent-tools/inputs/00000000-0000-4000-8000-0000000000aa/answer", nil, nil),
			e.do(t, http.MethodGet, "/v1/agents", nil, nil),
			e.do(t, http.MethodGet, "/v1/agents/triage", nil, nil),
			e.do(t, http.MethodDelete, "/v1/agents/triage", nil, nil),
			e.do(t, http.MethodPost, "/v1/agents/triage/versions", nil, nil),
			e.do(t, http.MethodGet, "/v1/agents/triage/versions/1", nil, nil),
			e.do(t, http.MethodPost, "/v1/agents/triage/runs", nil, nil),
			e.do(t, http.MethodGet, "/v1/agent-runs", nil, nil),
			e.do(t, http.MethodGet, run, nil, nil),
			e.do(t, http.MethodDelete, run, nil, nil),
			e.do(t, http.MethodGet, run+"/outputs", nil, nil),
			e.do(t, http.MethodGet, run+"/events", nil, nil),
			e.do(t, http.MethodGet, run+"/outputs/files/report.md", nil, nil),
			e.do(t, http.MethodPut, "/v1/agents/triage", nil, nil),
			e.do(t, http.MethodPost, "/v1/sandboxes", nil, nil),
			e.do(t, http.MethodGet, "/v1/sandboxes", nil, nil),
			e.do(t, http.MethodGet, sandbox, nil, nil),
			e.do(t, http.MethodPatch, sandbox, nil, nil),
			e.do(t, http.MethodDelete, sandbox, nil, nil),
			e.do(t, http.MethodPut, sandbox, nil, nil),
			e.do(t, http.MethodGet, "/v1/sandbox-snapshots", nil, nil),
			e.do(t, http.MethodGet, "/v1/sandbox-snapshots/source/lookup", nil, nil),
			e.do(t, http.MethodDelete, "/v1/sandbox-snapshots/00000000-0000-4000-8000-0000000000cc", nil, nil),
			e.do(t, http.MethodGet, "/v1/sandbox-templates", nil, nil),
			e.do(t, http.MethodPut, "/v1/sandbox-templates/tools", nil, nil),
			e.do(t, http.MethodGet, "/v1/sandbox-templates/tools/builds", nil, nil),
			e.do(t, http.MethodPut, "/v1/sandbox-templates/tools/tags/production", nil, nil),
			e.do(t, http.MethodDelete, "/v1/sandbox-templates/tools/tags/production", nil, nil),
			e.do(t, http.MethodGet, sandbox+"/ports", nil, nil),
			e.do(t, http.MethodPost, "/v1/sandbox-jobs", nil, nil),
			e.do(t, http.MethodGet, "/v1/agents/triage/stats", nil, nil),
			e.do(t, http.MethodGet, "/v1/agent-telemetry", nil, nil),
			e.do(t, http.MethodGet, "/v1/agent-traces", nil, nil),
			e.do(t, http.MethodPost, "/v1/agent-traces/v1/traces", nil, nil),
			e.do(t, http.MethodGet, "/v1/agent-trace-settings", nil, nil),
			e.do(t, http.MethodGet, "/v1/agent-runs/7f9c2ba4-0000-4000-8000-000000000001/scores", nil, nil),
			e.do(t, http.MethodDelete, "/v1/agent-telemetry/honeycomb", nil, nil),
			e.do(t, http.MethodGet, sandboxJob, nil, nil),
			e.do(t, http.MethodPut, sandboxSecret, nil, nil),
		}
	}
	// Released to nobody, as production's stored flag says until the open beta
	// (ADR-20261222150000).
	hideAgents(t, e.s)
	for _, res := range requests() {
		assertUnregisteredRoute(t, res)
	}

	// Released to another account: still hidden from this one.
	releaseAgentsTo(t, e.s, "00000000-0000-4000-8000-000000000001")
	for _, res := range requests() {
		assertUnregisteredRoute(t, res)
	}

	// Released to this account: the routes answer (unavailable without
	// Postgres here), and a wrong method is still hidden.
	releaseAgentsTo(t, e.s, "00000000-0000-4000-8000-000000000001", e.acct.ID)
	res := e.do(t, http.MethodGet, "/v1/agents", nil, nil)
	if res.Code == http.StatusNotFound || !strings.Contains(res.Body.String(), "capacity_unavailable") {
		t.Fatalf("released account = %d %s", res.Code, res.Body.String())
	}
	assertUnregisteredRoute(t, e.do(t, http.MethodPut, "/v1/agents/triage", nil, nil))
	if res := e.do(t, http.MethodGet, "/v1/agent-tools/inputs", nil, nil); !strings.Contains(res.Body.String(), "capacity_unavailable") {
		t.Fatalf("released account, agent inputs = %d %s", res.Code, res.Body.String())
	}
	if res := e.do(t, http.MethodGet, "/v1/sandboxes", nil, nil); res.Code == http.StatusNotFound {
		t.Fatalf("released account, sandboxes = %d %s", res.Code, res.Body.String())
	}
	if res := e.do(t, http.MethodPost, "/v1/sandbox-jobs", nil, nil); res.Code == http.StatusNotFound {
		t.Fatalf("released account, sandbox jobs = %d %s", res.Code, res.Body.String())
	}
	assertUnregisteredRoute(t, e.do(t, http.MethodPut, sandbox, nil, nil))

	// adr: 20261223120000 §8 — agents as code is released on its own.
	dev := func() *httptest.ResponseRecorder {
		return e.do(t, http.MethodPost, "/v1/agents/triage/dev-runs", nil, nil)
	}
	assertUnregisteredRoute(t, dev())
	assertUnregisteredRoute(t, e.do(t, http.MethodPost, "/v1/agents/triage/adoption", nil, nil))
	assertUnregisteredRoute(t, e.do(t, http.MethodGet, "/v1/agent-tests/00000000-0000-4000-8000-0000000000aa", nil, nil))
	assertUnregisteredRoute(t, e.do(t, http.MethodGet, "/v1/agent-runs/00000000-0000-4000-8000-0000000000aa/inputs", nil, nil))
	assertUnregisteredRoute(t, e.do(t, http.MethodGet, "/v1/agents/triage/rollout", nil, nil))
	e.s.SeedPlatformFlag(capabilityFlag(t, "agents-as-code"), platformflags.Definition{Enabled: true, Default: true})
	if res := dev(); res.Code == http.StatusNotFound {
		t.Fatalf("released agents as code = %d %s", res.Code, res.Body.String())
	}

	// adr: 20261224213000 — so are conversations.
	conversations := func() []*httptest.ResponseRecorder {
		return []*httptest.ResponseRecorder{
			e.do(t, http.MethodPost, "/v1/agents/triage/conversations", nil, nil),
			e.do(t, http.MethodGet, "/v1/agent-conversations", nil, nil),
		}
	}
	for _, res := range conversations() {
		assertUnregisteredRoute(t, res)
	}
	e.s.SeedPlatformFlag(capabilityFlag(t, "agent-conversations"), platformflags.Definition{Enabled: true, Default: true})
	for _, res := range conversations() {
		if res.Code == http.StatusNotFound {
			t.Fatalf("released conversations = %d %s", res.Code, res.Body.String())
		}
	}

	// The kill switch hides the routes before authentication, from
	// everyone, released accounts included.
	e.s.SeedPlatformFlag(capabilityFlag(t, "agents"), platformflags.Definition{Enabled: false})
	for _, res := range append(requests(), anonymousEntityRequest(e, "/v1/agents")) {
		assertUnregisteredRoute(t, res)
	}
}

// installAgentGate installs the capability gate with the given capabilities
// released to every account; agents is hidden unless it is one of them.
func installAgentGate(t *testing.T, srv *apidserver.Server, released ...string) {
	t.Helper()
	if err := srv.InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	hideAgents(t, srv)
	for _, capability := range released {
		srv.SeedPlatformFlag(capabilityFlag(t, capability), platformflags.Definition{Enabled: true, Default: true})
	}
}

// hideAgents turns the agents capability off for every account, as an
// operator's stored flag does.
func hideAgents(t *testing.T, srv *apidserver.Server) {
	t.Helper()
	srv.SeedPlatformFlag(capabilityFlag(t, "agents"), platformflags.Definition{Enabled: true, Default: false})
}

// releaseAgentsTo releases the agents capability to accounts, as an
// operator's account rule does.
func releaseAgentsTo(t *testing.T, srv *apidserver.Server, accounts ...string) {
	t.Helper()
	allow := true
	srv.SeedPlatformFlag(capabilityFlag(t, "agents"), platformflags.Definition{Enabled: true,
		Rules: []platformflags.Rule{{ID: "agents-test", Accounts: accounts, Value: &allow}}})
}
