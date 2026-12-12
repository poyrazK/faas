// adr: 20261210083758 §1, §5, §7 — the actions API takes extract only with
// its switch on, with a schema that compiles and one of the account's AI
// gateway integrations, and names its own cap when a session ran it.
package sandboxes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const ownIntegration = "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11"

func (f *fakeStore) SandboxExtractIntegration(_ context.Context, _, id string) (bool, error) {
	return id == ownIntegration, nil
}

func extractBody(integrationID, schema string) string {
	return `{"kind":"extract","extract":{"integration_id":"` + integrationID + `","model":"gpt-4o-mini","instruction":"the price",` +
		`"selector":"main","schema":` + schema + `}}`
}

func TestCreateActionExtract(t *testing.T) {
	f := actionsFixture(t)
	schema := `{"type":"object","properties":{"price":{"type":"number"}}}`
	if w, _ := f.act(t, "sbx-web", extractBody(ownIntegration, schema), ""); w.Code != http.StatusServiceUnavailable ||
		!strings.Contains(w.Body.String(), api.CodeSandboxExtractUnavailable) {
		t.Fatalf("switch off = %d %s", w.Code, w.Body.String())
	}
	f.h.BrowserExtract = true
	for _, tc := range []struct {
		name, body string
		code       int
		want       string
	}{
		{"another account's integration", extractBody("9f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11", schema), http.StatusUnprocessableEntity,
			api.CodeSandboxExtractIntegration},
		{"a schema that does not compile", extractBody(ownIntegration, `{"type":"object","properties":{"a":{"type":"nope"}}}`),
			http.StatusBadRequest, "extract.schema"},
		{"a remote $ref", extractBody(ownIntegration, `{"type":"object","properties":{"a":{"$ref":"https://e.com/s.json"}}}`),
			http.StatusBadRequest, "extract.schema"},
		{"no extract", `{"kind":"extract"}`, http.StatusBadRequest, "extract needs"},
		{"extract on a snapshot", `{"kind":"snapshot","extract":{"integration_id":"` + ownIntegration + `","model":"m","schema":{"type":"object"}}}`,
			http.StatusBadRequest, "snapshot takes no extract"},
		{"a screenshot", strings.Replace(extractBody(ownIntegration, schema), `"kind":"extract"`, `"kind":"extract","screenshot":true`, 1),
			http.StatusBadRequest, "screenshot"},
	} {
		w, _ := f.act(t, "sbx-web", tc.body, "")
		if w.Code != tc.code && !(tc.code == http.StatusBadRequest && w.Code == http.StatusUnprocessableEntity) ||
			!strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%s = %d %s", tc.name, w.Code, w.Body.String())
		}
	}
	if len(f.store.apiActions) != 0 {
		t.Fatalf("a refused extract was recorded: %+v", f.store.apiActions)
	}
	if w, out := f.act(t, "sbx-web", extractBody(ownIntegration, schema), ""); w.Code != http.StatusAccepted || out.Kind != "extract" {
		t.Fatalf("extract = %d %s", w.Code, w.Body.String())
	}
	if a := f.store.apiActions[0]; a.args.Extract == nil || a.args.Extract.Selector != "main" || a.args.Extract.IntegrationID != ownIntegration {
		t.Fatalf("recorded %+v", a.args)
	}

	f.store.actionErr = &agentstore.SandboxActionsFullError{Limit: api.SandboxBrowserExtractsPerSessionMax, Extracts: true}
	w, _ := f.act(t, "sbx-web", extractBody(ownIntegration, schema), "")
	var p struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
		Limit  int    `json:"limit"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || p.Code != api.CodeAgentLimit || p.Limit != api.SandboxBrowserExtractsPerSessionMax ||
		!strings.Contains(p.Detail, "SandboxBrowserExtractsPerSessionMax") {
		t.Fatalf("an extract past its cap = %d %s", w.Code, w.Body.String())
	}
}
