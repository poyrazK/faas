// adr: 20261124075005 amendment 27 — the actions API takes a desktop
// session's request_help (a reason) and type_secret (a credential's name,
// never a value), each behind its switch; every other action on a desktop
// session stays refused, and browser sessions refuse the two fields.
package sandboxes_test

import (
	"net/http"
	"strings"
	"testing"

	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func desktopActionsFixture(t *testing.T) *fixture {
	f := actionsFixture(t)
	f.h.DesktopHelp, f.h.TypeSecrets = true, true
	f.store.sessions = append(f.store.sessions,
		agentstore.Sandbox{ID: "sbx-desk", AccountID: account, State: agentstore.SandboxReady, DesktopResolution: "1280x800"})
	return f
}

func TestCreateActionDesktopHelpAndTypeSecret(t *testing.T) {
	f := desktopActionsFixture(t)
	w, a := f.act(t, "sbx-desk", `{"kind":"desktop_request_help","reason":"verification_code"}`, "")
	if w.Code != http.StatusAccepted || a.Seq != 1 || a.Kind != "desktop_request_help" {
		t.Fatalf("request help = %d %s", w.Code, w.Body.String())
	}
	if got := f.store.apiActions[0].args.Text; got != "verification_code" {
		t.Fatalf("recorded reason %q", got)
	}
	w, a = f.act(t, "sbx-desk", `{"kind":"desktop_type_secret","name":"crm-password"}`, "")
	if w.Code != http.StatusAccepted || a.Seq != 2 {
		t.Fatalf("type secret = %d %s", w.Code, w.Body.String())
	}
	if got := f.store.apiActions[1].args.Text; got != "crm-password" {
		t.Fatalf("recorded name %q", got)
	}
}

func TestCreateActionDesktopRefusals(t *testing.T) {
	f := desktopActionsFixture(t)
	for _, tc := range []struct {
		name, id, body string
		code           int
		detail         string
	}{
		{"another desktop action", "sbx-desk", `{"kind":"desktop_click","x":1,"y":1}`, http.StatusConflict, "desktop_request_help"},
		{"a browser action", "sbx-desk", `{"kind":"snapshot"}`, http.StatusConflict, "browser: true"},
		{"an unknown reason", "sbx-desk", `{"kind":"desktop_request_help","reason":"bored"}`, http.StatusBadRequest, "reason"},
		{"no reason", "sbx-desk", `{"kind":"desktop_request_help"}`, http.StatusBadRequest, "reason"},
		{"help with a name", "sbx-desk", `{"kind":"desktop_request_help","reason":"other","name":"x"}`, http.StatusBadRequest, "reason only"},
		{"a secret as text", "sbx-desk", `{"kind":"desktop_type_secret","name":"crm","text":"hunter2"}`, http.StatusBadRequest, "never its value"},
		{"a bad name", "sbx-desk", `{"kind":"desktop_type_secret","name":"CRM Password"}`, http.StatusBadRequest, "name"},
		{"a reason on a browser", "sbx-web", `{"kind":"snapshot","reason":"other"}`, http.StatusBadRequest, "desktop session"},
		{"help on a plain session", "sbx-plain", `{"kind":"desktop_request_help","reason":"other"}`, http.StatusConflict, "browser: true"},
	} {
		w, _ := f.act(t, tc.id, tc.body, "")
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.detail) {
			t.Errorf("%s: %d %s", tc.name, w.Code, w.Body.String())
		}
	}
	f.h.DesktopHelp, f.h.TypeSecrets = false, false
	for _, body := range []string{`{"kind":"desktop_request_help","reason":"other"}`, `{"kind":"desktop_type_secret","name":"crm"}`} {
		if w, _ := f.act(t, "sbx-desk", body, ""); w.Code == http.StatusAccepted {
			t.Errorf("switch off accepted %s", body)
		}
	}
	if len(f.store.apiActions) != 0 {
		t.Fatalf("a refused action was recorded: %+v", f.store.apiActions)
	}
}
