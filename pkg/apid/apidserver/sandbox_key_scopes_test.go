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
	writer := keyWith("sandbox-writer", api.ScopeSandboxesWrite)
	reader := keyWith("sandbox-reader", api.ScopeSandboxesRead)
	const sandbox = "/v1/sandboxes/00000000-0000-4000-8000-0000000000bb"
	for _, tc := range []struct {
		key, method, path string
		allowed           bool
	}{
		{writer, http.MethodPost, "/v1/sandboxes", true},
		{writer, http.MethodGet, sandbox, true},
		{writer, http.MethodDelete, sandbox, true},
		{writer, http.MethodPost, sandbox + "/ports", true},
		{writer, http.MethodGet, "/v1/sandboxes", true},
		{writer, http.MethodDelete, "/v1/sandbox-snapshots/00000000-0000-4000-8000-0000000000cc", true},
		{writer, http.MethodDelete, "/v1/browser-profiles/work", true},
		{writer, http.MethodPost, "/v1/sandbox-egress-proxies", true},
		{writer, http.MethodPost, "/v1/sandbox-jobs", true},
		{writer, http.MethodPost, "/v1/sandbox-jobs/00000000-0000-4000-8000-0000000000dd/cancel", true},
		{writer, http.MethodPost, sandbox + "/checkout", true},
		{writer, http.MethodPut, "/v1/sandbox-job-secrets/web/production/TOKEN", false},
		{writer, http.MethodGet, "/v1/sandbox-templates", true},
		{writer, http.MethodPut, "/v1/sandbox-templates/web", false},
		{writer, http.MethodDelete, "/v1/sandbox-templates/web", false},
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
	} {
		r := e.do(t, tc.method, tc.path, nil, map[string]string{"Authorization": "Bearer " + tc.key})
		refused := r.Code == http.StatusForbidden && strings.Contains(strings.ToLower(r.Body.String()), "scope")
		if refused == tc.allowed {
			t.Errorf("%s %s with %s key: %d %s", tc.method, tc.path, map[bool]string{true: "writer", false: "reader"}[tc.key == writer], r.Code, r.Body.String())
		}
	}
}
