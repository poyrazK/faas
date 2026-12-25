// adr: 20261202083459 amendment 2 — gregale_browser's type_secret records a
// credential's name and never a value, open carries the credentials to
// admission, and both stay out of the tool until the control plane turns
// them on. An agent run gets neither.
package agents_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestBrowserTypeSecretRecordsAName(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	f.h.BrowserTypeSecret = true
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	creds := []any{map[string]any{"name": "crm", "sites": []any{"crm.example"}, "secret": map[string]any{"group": "g", "key": "k"}}}
	for i, args := range []map[string]any{
		{"action": "type_secret", "ref": 4, "name": "crm-password", "submit": true},
		{"action": "type_secret", "ref": 4},
		{"action": "type_secret", "name": "crm"},
		{"action": "type_secret", "ref": 4, "name": "CRM Password"},
		{"action": "type_secret", "ref": 4, "name": "crm", "text": "hunter2"},
		{"action": "click", "ref": 4, "name": "crm"},
		{"action": "snapshot", "credentials": creds},
	} {
		args["session_id"] = "sbx-1"
		if code := f.invokeAs(t, browserInvocation(token, "t-1", fmt.Sprintf("s%d", i), args), &caller); code != http.StatusOK {
			t.Fatalf("call %d = %d", i, code)
		}
	}
	if len(sessions.actions) != 1 || sessions.actions[0].Kind != api.SandboxBrowserActionTypeSecret ||
		sessions.actions[0].Args.Text != "crm-password" || sessions.actions[0].Args.Ref != 4 || !sessions.actions[0].Args.Submit {
		t.Fatalf("recorded %+v", sessions.actions)
	}
	if len(f.inbox.messages) != 6 {
		t.Fatalf("%d refusals, want 6", len(f.inbox.messages))
	}
	f.h.BrowserTypeSecret = false
	for i, args := range []map[string]any{
		{"action": "type_secret", "ref": 4, "name": "crm", "session_id": "sbx-1"},
		{"action": "open", "url": "https://crm.example/", "credentials": creds},
	} {
		f.invokeAs(t, browserInvocation(token, "t-1", fmt.Sprintf("off%d", i), args), &caller)
		if text := resultText(t, f.inbox.messages[6+i]); !strings.Contains(text, "not switched on") {
			t.Errorf("switch off: %q", text)
		}
	}
	if len(sessions.actions) != 1 {
		t.Fatalf("a refused call acted: %+v", sessions.actions)
	}
}

func TestBrowserTypeSecretResultAndListing(t *testing.T) {
	zero := 0
	res := agenttools.BrowserEnd(agenttools.ActionEnd{SessionID: "sb", Kind: api.SandboxBrowserActionTypeSecret, Seq: 3, ExitCode: &zero,
		Output: []byte(`{"url":"https://crm.example/","typed_secret":{"name":"crm","site":"crm.example"}}`)})
	if string(res.TypedSecret) != `{"name":"crm","site":"crm.example"}` {
		t.Errorf("result %+v", res)
	}
	for _, on := range []bool{true, false} {
		tool := agenttools.Browser(agenttools.BrowserOptions{TypeSecret: on})
		schema, _ := json.Marshal(tool.InputSchema)
		if strings.Contains(string(schema), "type_secret") != on || strings.Contains(string(schema), `"credentials"`) != on ||
			strings.Contains(tool.Description, "type_secret") != on {
			t.Errorf("type_secret %v: listed otherwise", on)
		}
		if tool.Actions[len(tool.Actions)-1] != "close" {
			t.Errorf("close is not last: %v", tool.Actions)
		}
	}
}
