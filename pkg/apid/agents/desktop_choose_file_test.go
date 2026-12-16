// adr: 20261124075005 amendment 26 — gregale_desktop's choose_file action:
// recorded as a desktop_choose_file row with its target, alone or as a step,
// and refused until the control plane offers it.
package agents_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
)

func TestDesktopChooseFileRecords(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	desktopSessions(sessions)
	f.h.DesktopOpen = (&fakeDesktop{}).admit
	f.h.DesktopSteps, f.h.DesktopChooseFile = true, true
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	calls := []map[string]any{
		{"action": "choose_file", "target": "~/Documents/receipt.pdf"},
		{"action": "steps", "steps": []any{map[string]any{"action": "click", "x": 10, "y": 20},
			map[string]any{"action": "choose_file", "target": "~/Documents/receipt.pdf"}}},
	}
	for i, args := range calls {
		args["session_id"] = "sbx-1"
		if code := f.invokeAs(t, desktopInvocation(token, "t-1", fmt.Sprintf("choose%d", i), args), &caller); code != http.StatusOK {
			t.Fatalf("call %d = %d", i, code)
		}
	}
	if len(sessions.actions) != 2 {
		t.Fatalf("recorded %d actions: %v", len(sessions.actions), f.inbox.messages)
	}
	if got := sessions.actions[0]; got.Kind != api.SandboxDesktopActionChooseFile || got.Args.Target != "~/Documents/receipt.pdf" {
		t.Fatalf("choose_file recorded %s %+v", got.Kind, got.Args)
	}
	if st := sessions.actions[1].Args.Steps; len(st) != 2 || st[1].Kind != api.SandboxDesktopActionChooseFile || st[1].Target != "~/Documents/receipt.pdf" {
		t.Fatalf("steps recorded %+v", st)
	}
	f.invokeAs(t, desktopInvocation(token, "t-1", "bad", map[string]any{"session_id": "sbx-1", "action": "choose_file", "target": "a\nb"}), &caller)
	if text := resultText(t, f.inbox.messages[len(f.inbox.messages)-1]); !strings.Contains(text, "choose_file needs target") {
		t.Fatalf("two-line target: %q", text)
	}
	if len(sessions.actions) != 2 {
		t.Fatalf("a refused call acted: %+v", sessions.actions[2:])
	}
}

// Until the control plane turns choose_file on
// (FAAS_AGENT_DESKTOP_CHOOSE_FILE), the tool neither lists nor takes it, so
// no row reaches a runtime or a desktop image without the command.
func TestDesktopChooseFileOff(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	desktopSessions(sessions)
	f.h.DesktopOpen = (&fakeDesktop{}).admit
	f.h.DesktopSteps = true
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	for i, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"action": "choose_file", "target": "~/a.pdf"}, "gregale_desktop: action must be one of"},
		{map[string]any{"action": "steps", "steps": []any{map[string]any{"action": "choose_file", "target": "~/a.pdf"}}},
			"gregale_desktop: step 1: action must be one of"},
	} {
		c.args["session_id"] = "sbx-1"
		f.invokeAs(t, desktopInvocation(token, "t-1", fmt.Sprintf("off%d", i), c.args), &caller)
		if text := resultText(t, f.inbox.messages[i]); !strings.HasPrefix(text, c.want) || strings.Contains(text, "choose_file") {
			t.Fatalf("choose_file off, call %d: %q", i, text)
		}
	}
	if len(sessions.actions) != 0 {
		t.Fatalf("choose_file off acted: %+v", sessions.actions)
	}
	if schema := agents.DesktopToolSchemaChooseFile(false); strings.Contains(schema, "choose_file") {
		t.Fatalf("choose_file off still lists it: %s", schema)
	}
	if schema := agents.DesktopToolSchemaChooseFile(true); strings.Count(schema, "choose_file") < 3 {
		t.Fatalf("choose_file on is not listed as an action, a step and in the description: %s", schema)
	}
}
