// adr: 20261124075005 amendment 27 — gregale_desktop's request_help records
// its reason, type_secret its credential's name (never a value), open
// passes typed credentials to admission, and both stay out of the tool
// until the control plane turns them on.
package agents_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
)

func TestDesktopHelpAndTypeSecretRecord(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	desktopSessions(sessions)
	f.h.DesktopOpen = (&fakeDesktop{}).admit
	f.h.DesktopHelp, f.h.DesktopTypeSecret = true, true
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	for i, args := range []map[string]any{
		{"action": "request_help", "reason": "verification_code"},
		{"action": "type_secret", "name": "crm-password"},
	} {
		args["session_id"] = "sbx-1"
		if code := f.invokeAs(t, desktopInvocation(token, "t-1", fmt.Sprintf("h%d", i), args), &caller); code != http.StatusOK {
			t.Fatalf("call %d = %d", i, code)
		}
	}
	if len(sessions.actions) != 2 {
		t.Fatalf("recorded %d actions: %v", len(sessions.actions), f.inbox.messages)
	}
	if got := sessions.actions[0]; got.Kind != api.SandboxDesktopActionRequestHelp || got.Args.Text != "verification_code" {
		t.Fatalf("request_help recorded %s %+v", got.Kind, got.Args)
	}
	if got := sessions.actions[1]; got.Kind != api.SandboxDesktopActionTypeSecret || got.Args.Text != "crm-password" {
		t.Fatalf("type_secret recorded %s %+v", got.Kind, got.Args)
	}
	for i, args := range []map[string]any{
		{"action": "request_help", "reason": "bored"},
		{"action": "type_secret"},
		{"action": "click", "x": 1, "y": 1, "credentials": []any{map[string]any{"name": "a", "sites": []any{"a.example.com"}}}},
	} {
		args["session_id"] = "sbx-1"
		f.invokeAs(t, desktopInvocation(token, "t-1", fmt.Sprintf("bad%d", i), args), &caller)
	}
	if len(sessions.actions) != 2 {
		t.Fatalf("a refused call acted: %+v", sessions.actions[2:])
	}
}

func TestDesktopOpenPassesTypedCredentials(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	desktopSessions(sessions)
	desk := &fakeDesktop{}
	f.h.DesktopOpen = desk.admit
	f.h.DesktopTypeSecret = true
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-2"})
	caller := keyCaller(callbackAccount)
	args := map[string]any{"action": "open", "resolution": "1280x800", "credentials": []any{
		map[string]any{"name": "crm-code", "sites": []any{"crm.example.com"}, "secret": map[string]any{"group": "crm", "key": "TOTP"}, "totp": true}}}
	if code := f.invokeAs(t, desktopInvocation(token, "t-2", "open", args), &caller); code != http.StatusOK {
		t.Fatalf("open = %d", code)
	}
	if len(desk.creds) != 1 {
		t.Fatalf("admitted creds %+v (%v)", desk.creds, f.inbox.messages)
	}
	if c := desk.creds[0]; c.Use != api.SandboxCredentialUseType || c.Name != "crm-code" || !c.TOTP || c.Secret == nil ||
		c.Secret.Group != "crm" || len(c.Hosts) != 1 || c.Value != "" {
		t.Fatalf("admitted %+v", c)
	}
}

func TestDesktopHelpAndTypeSecretOff(t *testing.T) {
	if schema := agents.DesktopToolSchemaHelp(false); strings.Contains(schema, "request_help") || strings.Contains(schema, "type_secret") {
		t.Fatalf("off still lists them: %s", schema)
	}
	if schema := agents.DesktopToolSchemaHelp(true); !strings.Contains(schema, "request_help") || !strings.Contains(schema, "type_secret") {
		t.Fatalf("on does not list them: %s", schema)
	}
	f, _, sessions := newBrowserFixture(t)
	desktopSessions(sessions)
	f.h.DesktopOpen = (&fakeDesktop{}).admit
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	f.invokeAs(t, desktopInvocation(token, "t-1", "off", map[string]any{"session_id": "sbx-1", "action": "request_help", "reason": "other"}), &caller)
	if text := resultText(t, f.inbox.messages[0]); !strings.HasPrefix(text, "gregale_desktop: action must be one of") {
		t.Fatalf("request_help off: %q", text)
	}
	if len(sessions.actions) != 0 {
		t.Fatalf("off acted: %+v", sessions.actions)
	}
}
