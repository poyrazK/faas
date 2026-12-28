// adr: 20261202083459 amendment 1 — gregale_browser's request_help records
// its reason word, tells the model a person was asked, and stays out of the
// tool until the control plane turns it on.
package agents_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestBrowserHelpRecordsItsReason(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	f.h.BrowserHelp = true
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	for i, args := range []map[string]any{
		{"action": "request_help", "reason": "payment"},
		{"action": "request_help"},
		{"action": "request_help", "reason": "please call me"},
		{"action": "request_help", "reason": "payment", "text": "hi"},
		{"action": "snapshot", "reason": "payment"},
	} {
		args["session_id"] = "sbx-1"
		if code := f.invokeAs(t, browserInvocation(token, "t-1", fmt.Sprintf("h%d", i), args), &caller); code != http.StatusOK {
			t.Fatalf("call %d = %d", i, code)
		}
	}
	if len(sessions.actions) != 1 || sessions.actions[0].Kind != api.SandboxBrowserActionRequestHelp || sessions.actions[0].Args.Text != "payment" {
		t.Fatalf("recorded %+v", sessions.actions)
	}
	if len(f.inbox.messages) != 4 {
		t.Fatalf("%d refusals, want 4", len(f.inbox.messages))
	}
	free := keyCaller(callbackAccount)
	free.Account.Plan = api.PlanFree
	args := map[string]any{"action": "request_help", "reason": "payment", "session_id": "sbx-1"}
	f.invokeAs(t, browserInvocation(token, "t-1", "free", args), &free)
	f.h.BrowserHelp = false
	f.invokeAs(t, browserInvocation(token, "t-1", "off", args), &caller)
	for i, want := range []string{"live view", "not switched on"} {
		if text := resultText(t, f.inbox.messages[4+i]); !strings.Contains(text, want) {
			t.Errorf("refusal %q lacks %q", text, want)
		}
	}
	if len(sessions.actions) != 1 {
		t.Fatalf("a refused call acted: %+v", sessions.actions)
	}
}

func TestBrowserHelpNoticeAndListing(t *testing.T) {
	zero := 0
	res := agenttools.BrowserEnd(agenttools.ActionEnd{SessionID: "sb", Kind: api.SandboxBrowserActionRequestHelp, Seq: 3, ExitCode: &zero,
		Output: []byte(`{"url":"https://shop.example/pay","challenge":{"kind":"captcha","provider":"hcaptcha"}}`)})
	if res.Notice != agenttools.BrowserHelpNotice || res.URL == "" {
		t.Errorf("result %+v", res)
	}
	held := 75
	if res := agenttools.BrowserEnd(agenttools.ActionEnd{Kind: api.SandboxBrowserActionRequestHelp, Seq: 3, ExitCode: &held}); res.Notice != "" {
		t.Errorf("a refused request says a person was asked: %+v", res)
	}
	for _, on := range []bool{true, false} {
		tool := agenttools.Browser(agenttools.BrowserOptions{Extract: true, Form: true, Help: on})
		if strings.Contains(tool.Description, "request_help") != on || strings.Contains(strings.Join(tool.Actions, " "), "request_help") != on {
			t.Errorf("help %v: listed otherwise", on)
		}
		if tool.Actions[len(tool.Actions)-1] != "close" {
			t.Errorf("close is not last: %v", tool.Actions)
		}
	}
}
