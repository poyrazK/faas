// adr: 20261211201414 §6, §8 — gregale_browser lists and takes drag, check,
// selectors, click buttons and counts, and the selector and network_idle
// waits only with their switch on, and records them in the action's args.
package agents_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
)

func TestBrowserFormActions(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	drag := map[string]any{"action": "drag", "session_id": "sbx-1", "ref": 2, "to_selector": "#done"}

	f.invokeAs(t, browserInvocation(token, "t-1", "c0", drag), &caller)
	if got := resultText(t, f.inbox.messages[0]); !strings.Contains(got, "not switched on") {
		t.Fatalf("switch off: %q", got)
	}
	f.invokeAs(t, browserInvocation(token, "t-1", "c1", map[string]any{"action": "click", "session_id": "sbx-1", "ref": 2,
		"click_count": 2}), &caller)
	if got := resultText(t, f.inbox.messages[1]); !strings.Contains(got, "not switched on") {
		t.Fatalf("switch off, double click: %q", got)
	}
	if len(sessions.actions) != 0 {
		t.Fatalf("a refused action acted: %+v", sessions.actions)
	}

	f.h.BrowserFormActions = true
	for i, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"ref and selector", map[string]any{"action": "click", "session_id": "sbx-1", "ref": 2, "selector": "#buy"}, "not both"},
		{"a check with no state", map[string]any{"action": "check", "session_id": "sbx-1", "ref": 2}, "check needs checked"},
		{"a drag with no target", map[string]any{"action": "drag", "session_id": "sbx-1", "ref": 2}, "needs its target"},
	} {
		f.invokeAs(t, browserInvocation(token, "t-1", fmt.Sprintf("r%d", i), tc.args), &caller)
		if got := resultText(t, f.inbox.messages[len(f.inbox.messages)-1]); !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	if code := f.invokeAs(t, browserInvocation(token, "t-1", "c-drag", drag), &caller); code != http.StatusOK || len(sessions.actions) != 1 {
		t.Fatalf("drag = %d, actions %+v", code, sessions.actions)
	}
	if a := sessions.actions[0]; a.Kind != api.SandboxBrowserActionDrag || a.Args.Ref != 2 || a.Args.ToSelector != "#done" {
		t.Fatalf("recorded %s %+v", a.Kind, a.Args)
	}
}

func TestBrowserToolListsFormActionsWithTheSwitch(t *testing.T) {
	for _, on := range []bool{false, true} {
		props := agents.BrowserToolProperties(on)
		enum := fmt.Sprint(props["action"].(map[string]any)["enum"])    //nolint:forcetypeassert // test.
		waits := fmt.Sprint(props["wait_for"].(map[string]any)["enum"]) //nolint:forcetypeassert // test.
		_, hasSelector := props["selector"]
		if got := strings.Contains(enum, "drag") && strings.Contains(enum, "check") && hasSelector &&
			strings.Contains(waits, "network_idle"); got != on {
			t.Errorf("switch %v: lists the form actions = %v (%s; %s)", on, got, enum, waits)
		}
		if !strings.HasSuffix(strings.TrimSuffix(enum, "]"), "close") {
			t.Errorf("switch %v: close is not last: %s", on, enum)
		}
	}
	if !slices.Contains(api.SandboxBrowserWaitFor, api.SandboxBrowserWaitNetworkIdle) {
		t.Fatal("api lists no network_idle wait")
	}
}
