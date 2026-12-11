// adr: 20261210083758 §1, §4, §5 — gregale_browser's extract action is
// taken only with its switch on, names one of the account's AI gateway
// integrations and a schema that compiles, has its own per-session cap, and
// answers with the extracted data.
package agents_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const extractIntegrationID = "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11"

// extractSessions is the browser store with the account's AI integrations.
type extractSessions struct {
	*fakeBrowserSessions
	integrations map[string]bool
}

func (s extractSessions) SandboxExtractIntegration(_ context.Context, _, id string) (bool, error) {
	return s.integrations[id], nil
}

func extractArgs(integrationID, schema string) map[string]any {
	return map[string]any{"action": "extract", "session_id": "sbx-1", "extract": map[string]any{
		"integration_id": integrationID, "model": "gpt-4o-mini", "instruction": "the price", "selector": "main",
		"schema": json.RawMessage(schema)}}
}

func TestBrowserExtract(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	sessions.threads["sbx-extracted"] = agentstore.SandboxThread{State: "ready", EndpointID: "ep-1", ThreadID: "t-1", Actions: 1,
		Extracts: api.SandboxBrowserExtractsPerSessionMax}
	f.h.BrowserSessions = extractSessions{fakeBrowserSessions: sessions, integrations: map[string]bool{extractIntegrationID: true}}
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	schema := `{"type":"object","properties":{"price":{"type":"number"}}}`

	f.invokeAs(t, browserInvocation(token, "t-1", "c0", extractArgs(extractIntegrationID, schema)), &caller)
	if got := resultText(t, f.inbox.messages[0]); !strings.HasPrefix(got, "gregale_browser: extract is not switched on") {
		t.Fatalf("switch off: %q", got)
	}
	f.h.BrowserExtract = true
	capped := extractArgs(extractIntegrationID, schema)
	capped["session_id"] = "sbx-extracted"
	for i, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"another account's integration", extractArgs("9f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11", schema),
			"gregale_browser: extract.integration_id 9f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11 is not one of this account's"},
		{"a schema that does not compile", extractArgs(extractIntegrationID, `{"type":"object","properties":{"a":{"type":"nope"}}}`),
			"gregale_browser: extract.schema"},
		{"a schema that is not an object", extractArgs(extractIntegrationID, `{"type":"array"}`), "gregale_browser: extract.schema"},
		{"no extract", map[string]any{"action": "extract", "session_id": "sbx-1"}, "gregale_browser: extract needs"},
		{"extract on a click", map[string]any{"action": "click", "session_id": "sbx-1", "ref": 2,
			"extract": map[string]any{"integration_id": extractIntegrationID, "model": "m", "schema": map[string]any{"type": "object"}}},
			"gregale_browser: click takes no extract"},
		{"a session past its extracts", capped, fmt.Sprintf("gregale_browser: the session ran its %d extracts",
			api.SandboxBrowserExtractsPerSessionMax)},
	} {
		f.invokeAs(t, browserInvocation(token, "t-1", fmt.Sprintf("c%d", i+1), tc.args), &caller)
		if got := resultText(t, f.inbox.messages[i+1]); !strings.HasPrefix(got, tc.want) {
			t.Errorf("%s: %q, want a result starting %q", tc.name, got, tc.want)
		}
	}
	if len(sessions.actions) != 0 {
		t.Fatalf("a refused extract acted: %+v", sessions.actions)
	}
	if code := f.invokeAs(t, browserInvocation(token, "t-1", "c-ok", extractArgs(extractIntegrationID, schema)), &caller); code != http.StatusOK ||
		len(sessions.actions) != 1 {
		t.Fatalf("extract = %d, actions %+v", code, sessions.actions)
	}
	if a := sessions.actions[0]; a.Kind != "extract" || a.Args.Extract == nil || a.Args.Extract.Selector != "main" ||
		a.Args.Extract.IntegrationID != extractIntegrationID || string(a.Args.Extract.Schema) != schema {
		t.Fatalf("recorded %s %+v", a.Kind, a.Args.Extract)
	}

	// §4: the answer reaches the thread as the result's extract.
	zero, one := 0, 1
	answer := `{"data":{"price":5},"url":"https://e.com/","page_truncated":false,"integration_id":"` + extractIntegrationID +
		`","model":"gpt-4o-mini","usage":{"input_tokens":100,"output_tokens":7,"calls":1}}`
	sessions.ends = []agentstore.SandboxActionEnd{actionEnd("a-1", "sbx-1", "call_1", "extract", 2, &zero, answer),
		actionEnd("a-2", "sbx-1", "call_2", "extract", 3, &one, `{"code":"sandbox_extract_invalid_output","detail":"no"}`)}
	before := len(f.inbox.messages)
	if settled, err := f.h.DeliverSandboxActions(context.Background()); err != nil || settled != 2 {
		t.Fatalf("deliver = %d, %v", settled, err)
	}
	var ok, failed map[string]any
	_ = json.Unmarshal([]byte(resultText(t, f.inbox.messages[before])), &ok)
	_ = json.Unmarshal([]byte(resultText(t, f.inbox.messages[before+1])), &failed)
	if e, _ := ok["extract"].(map[string]any); e == nil || e["data"].(map[string]any)["price"] != float64(5) || ok["error"] != nil {
		t.Fatalf("answer = %v", ok)
	}
	if failed["extract"] != nil || !strings.Contains(fmt.Sprint(failed["error"]), "sandbox_extract_invalid_output") {
		t.Fatalf("failure = %v", failed)
	}
}
