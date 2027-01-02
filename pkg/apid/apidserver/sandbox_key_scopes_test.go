// adr: 20261208082038 §2 — sandboxes:write reaches the sandbox session routes
// and their account kit but no deploy route; sandboxes:read reads them;
// template create and delete stay deploy:write.
package apidserver_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxKeyScopes(t *testing.T) {
	e := entityAPISetup(t)
	e.s.ConfigureAgentsForTest()
	keyWith := func(label string, scopes ...string) string {
		t.Helper()
		plaintext, hash, err := api.GenerateAPIKey()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.store.CreateAPIKey(t.Context(), e.acct.ID, hash, label, scopes); err != nil {
			t.Fatal(err)
		}
		return plaintext
	}
	admin := keyWith("protection-admin", api.ScopeAdmin)
	const trigger = "/v1/sandbox-job-definitions/ci/trigger"
	const protection = "/v1/sandbox-job-definitions/ci/protection"
	writer := keyWith("sandbox-writer", api.ScopeSandboxesWrite)
	reader := keyWith("sandbox-reader", api.ScopeSandboxesRead)
	deployer := keyWith("sandbox-deployer", api.ScopeDeployWrite)
	identity := keyWith("sandbox-identity", api.ScopeSandboxesIdentity)
	const daily = "/v1/sandbox-pipelines/apps/00000000-0000-4000-8000-0000000000dd/daily-usage"
	const sandbox = "/v1/sandboxes/00000000-0000-4000-8000-0000000000bb"
	for _, tc := range []struct {
		key, method, path string
		allowed           bool
	}{
		{writer, http.MethodPost, "/v1/sandboxes", true},
		{identity, http.MethodPost, "/v1/sandboxes", false},
		{identity, http.MethodGet, sandbox, false},
		{writer, http.MethodGet, sandbox, true},
		{writer, http.MethodDelete, sandbox, true},
		{writer, http.MethodPost, sandbox + "/ports", true},
		{writer, http.MethodGet, "/v1/sandboxes", true},
		{writer, http.MethodDelete, "/v1/sandbox-snapshots/00000000-0000-4000-8000-0000000000cc", true},
		{writer, http.MethodDelete, "/v1/browser-profiles/work", true},
		{writer, http.MethodPost, "/v1/sandbox-egress-proxies", true},
		{writer, http.MethodPost, "/v1/sandbox-connectors", true},
		{reader, http.MethodGet, sandbox + "/egress/suggestion", true},
		{reader, http.MethodGet, sandbox + "/traffic", true},
		{reader, http.MethodGet, sandbox + "/traffic/refusals", true},
		{reader, http.MethodGet, sandbox + "/private-calls", true},
		{reader, http.MethodGet, sandbox + "/private-calls/refusals", true},
		{deployer, http.MethodGet, sandbox + "/private-calls", false},
		{deployer, http.MethodGet, sandbox + "/traffic", false},
		{identity, http.MethodGet, sandbox + "/traffic", false},
		{reader, http.MethodGet, "/v1/sandbox-telemetry", true},
		{reader, http.MethodPost, "/v1/sandbox-telemetry", false},
		{writer, http.MethodPost, "/v1/sandbox-telemetry", true},
		{reader, http.MethodPatch, "/v1/sandbox-telemetry/grafana", false},
		{writer, http.MethodPatch, "/v1/sandbox-telemetry/grafana", true},
		{writer, http.MethodDelete, "/v1/sandbox-telemetry/grafana", true},
		{writer, http.MethodPost, "/v1/sandbox-jobs", true},
		{writer, http.MethodPost, "/v1/sandbox-pipelines/check", true},
		{reader, http.MethodPost, "/v1/sandbox-pipelines/check", false},
		{reader, http.MethodGet, daily, true},
		{reader, http.MethodGet, "/v1/sandbox-storage/insights", true},
		{reader, http.MethodPost, "/v1/sandbox-storage/cleanup-preview", true},
		{reader, http.MethodPut, "/v1/sandbox-storage/cache-policy", false},
		{reader, http.MethodDelete, "/v1/sandbox-storage/cache-policy", false},
		{writer, http.MethodPut, "/v1/sandbox-storage/cache-policy", true},
		{writer, http.MethodDelete, "/v1/sandbox-storage/cache-policy", true},
		{reader, http.MethodPut, daily, false},
		{writer, http.MethodDelete, daily, false},
		{writer, http.MethodPut, daily, false},
		{deployer, http.MethodPut, daily, true},
		{deployer, http.MethodDelete, daily, true},
		{reader, http.MethodGet, protection, true},
		{reader, http.MethodPut, protection, false},
		{reader, http.MethodDelete, protection, false},
		{writer, http.MethodGet, protection, true},
		{writer, http.MethodPut, protection, false},
		{writer, http.MethodDelete, protection, false},
		{deployer, http.MethodPut, protection, false},
		{deployer, http.MethodDelete, protection, false},
		{admin, http.MethodPut, protection, true},
		{admin, http.MethodDelete, protection, true},
		{writer, http.MethodPut, "/v1/sandbox-job-definitions/ci", true},
		{reader, http.MethodGet, trigger, true},
		{reader, http.MethodPut, trigger, false},
		{reader, http.MethodDelete, trigger, false},
		{writer, http.MethodPut, trigger, true},
		{writer, http.MethodDelete, trigger, true},
		{writer, http.MethodPut, "/v1/sandbox-job-definitions/ci/draft", true},
		{writer, http.MethodPost, "/v1/sandbox-job-definitions/ci/preview-promotion", true},
		{writer, http.MethodPost, "/v1/sandbox-job-definitions/ci/promote", true},
		{writer, http.MethodPost, "/v1/sandbox-job-definitions/ci/rollback", true},
		{writer, http.MethodPost, "/v1/sandbox-job-definitions/ci/run", true},
		{reader, http.MethodGet, "/v1/sandbox-pipelines/00000000-0000-4000-8000-0000000000dd/insights", true},
		{reader, http.MethodGet, "/v1/sandbox-pipelines/00000000-0000-4000-8000-0000000000dd/compare", true},
		{reader, http.MethodPost, "/v1/sandbox-pipelines/00000000-0000-4000-8000-0000000000dd/simulate-gate", true},
		{reader, http.MethodGet, "/v1/sandbox-jobs/00000000-0000-4000-8000-0000000000dd/insights", true},
		{reader, http.MethodGet, "/v1/sandbox-job-definitions/ci", true},
		{reader, http.MethodGet, "/v1/sandbox-job-definitions/ci/history", true},
		{writer, http.MethodGet, "/v1/sandbox-job-definitions/ci/history", true},
		{reader, http.MethodGet, "/v1/sandbox-job-definitions/ci/reliability", true},
		{reader, http.MethodGet, "/v1/sandbox-job-definitions/ci/compare", true},
		{reader, http.MethodPost, "/v1/sandbox-job-definitions/ci/evaluate-gate", true},
		{reader, http.MethodPost, "/v1/sandbox-job-definitions/ci/simulate-test-gate", true},
		{reader, http.MethodPost, "/v1/sandbox-job-definitions/ci/simulate-retries", true},
		{reader, http.MethodPost, "/v1/sandbox-job-definitions/ci/simulate-timeouts", true},
		{reader, http.MethodPut, "/v1/sandbox-job-definitions/ci", false},
		{reader, http.MethodPut, "/v1/sandbox-job-definitions/ci/draft", false},
		{reader, http.MethodPost, "/v1/sandbox-job-definitions/ci/preview-promotion", false},
		{reader, http.MethodPost, "/v1/sandbox-job-definitions/ci/promote", false},
		{reader, http.MethodPost, "/v1/sandbox-job-definitions/ci/rollback", false},
		{reader, http.MethodPost, "/v1/sandbox-job-definitions/ci/check", false},
		{reader, http.MethodPost, "/v1/sandbox-job-definitions/ci/run", false},
		{writer, http.MethodPost, "/v1/sandbox-jobs/00000000-0000-4000-8000-0000000000dd/cancel", true},
		{writer, http.MethodPost, sandbox + "/checkout", true},
		{writer, http.MethodPut, "/v1/sandbox-job-secrets/web/production/TOKEN", false},
		{writer, http.MethodGet, "/v1/sandbox-templates", true},
		{writer, http.MethodPut, "/v1/sandbox-templates/web", false},
		{writer, http.MethodDelete, "/v1/sandbox-templates/web", false},
		{reader, http.MethodGet, "/v1/sandbox-templates/web/builds", true},
		{writer, http.MethodPut, "/v1/sandbox-templates/web/tags/production", false},
		{writer, http.MethodDelete, "/v1/sandbox-templates/web/tags/production", false},
		{writer, http.MethodPost, "/v1/apps", false},
		{writer, http.MethodGet, "/v1/apps", false},
		{reader, http.MethodGet, "/v1/sandboxes", true},
		{reader, http.MethodGet, "/v1/sandbox-snapshots", true},
		{reader, http.MethodGet, sandbox + "/actions", true},
		{reader, http.MethodGet, "/v1/sandbox-jobs", true},
		{reader, http.MethodPost, "/v1/sandbox-jobs", false},
		{reader, http.MethodPost, "/v1/sandboxes", false},
		{reader, http.MethodGet, sandbox, false},
		// ADR-20261209094558: checkpoints and named volumes.
		{writer, http.MethodPost, sandbox + "/checkpoints", true},
		{writer, http.MethodPost, "/v1/sandbox-checkpoints/00000000-0000-4000-8000-0000000000ee/start", true},
		{writer, http.MethodPost, "/v1/sandbox-volumes", true},
		{writer, http.MethodPost, "/v1/sandbox-volumes/00000000-0000-4000-8000-0000000000ff/versions", true},
		{reader, http.MethodGet, "/v1/sandbox-checkpoints", true},
		{reader, http.MethodGet, "/v1/sandbox-volumes", true},
		{reader, http.MethodGet, "/v1/sandbox-volumes/00000000-0000-4000-8000-0000000000ff/versions", true},
		{reader, http.MethodPost, sandbox + "/checkpoints", false},
		{reader, http.MethodPost, "/v1/sandbox-volumes", false},
		{reader, http.MethodDelete, "/v1/sandbox-volumes/00000000-0000-4000-8000-0000000000ff", false},
		// ADR-20261228053000: rollbacks and files without a session.
		{writer, http.MethodPost, "/v1/sandbox-volumes/00000000-0000-4000-8000-0000000000ff/rollback", true},
		{writer, http.MethodPut, "/v1/sandbox-volumes/00000000-0000-4000-8000-0000000000ff/files", true},
		{reader, http.MethodGet, "/v1/sandbox-volumes/00000000-0000-4000-8000-0000000000ff/files:list", true},
		{reader, http.MethodGet, "/v1/sandbox-volumes/00000000-0000-4000-8000-0000000000ff/files", true},
		{reader, http.MethodGet, "/v1/sandbox-volumes/00000000-0000-4000-8000-0000000000ff/uploads/00000000-0000-4000-8000-0000000000fe", true},
		{reader, http.MethodPost, "/v1/sandbox-volumes/00000000-0000-4000-8000-0000000000ff/rollback", false},
		{reader, http.MethodPut, "/v1/sandbox-volumes/00000000-0000-4000-8000-0000000000ff/files", false},
		{writer, http.MethodDelete, "/v1/sandbox-volumes/00000000-0000-4000-8000-0000000000ff/files", true},
		{writer, http.MethodPost, "/v1/sandbox-volumes/00000000-0000-4000-8000-0000000000ff/files:move", true},
		{writer, http.MethodPost, "/v1/sandbox-volumes/00000000-0000-4000-8000-0000000000ff/files:mkdir", true},
		{reader, http.MethodGet, "/v1/sandbox-volumes/00000000-0000-4000-8000-0000000000ff/files:diff", true},
		{reader, http.MethodDelete, "/v1/sandbox-volumes/00000000-0000-4000-8000-0000000000ff/files", false},
		{reader, http.MethodPost, "/v1/sandbox-volumes/00000000-0000-4000-8000-0000000000ff/files:move", false},
		{reader, http.MethodPost, "/v1/sandbox-volumes/00000000-0000-4000-8000-0000000000ff/files:mkdir", false},
	} {
		r := e.do(t, tc.method, tc.path, nil, map[string]string{"Authorization": "Bearer " + tc.key})
		refused := r.Code == http.StatusForbidden && strings.Contains(strings.ToLower(r.Body.String()), "scope")
		if refused == tc.allowed {
			t.Errorf("%s %s with %s key: %d %s", tc.method, tc.path, map[bool]string{true: "writer", false: "reader"}[tc.key == writer], r.Code, r.Body.String())
		}
	}
}
