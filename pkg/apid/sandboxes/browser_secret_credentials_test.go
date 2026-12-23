// adr: 20261202083459 amendment 2 — a browser session takes typed
// credentials behind its own switch, not the desktop's; the value is only
// in the sealed blob.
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

func TestBrowserTypedCredentials(t *testing.T) {
	const body = `{"preset":"codex","browser":true,"ram_mb":1024,"network":{"mode":"web"},"credentials":[
	  {"use":"type","name":"crm","hosts":["crm.example.com"],"value":"hunter2-value"}]}`
	for _, tc := range []struct {
		name             string
		browser, desktop bool
		body             string
		code             int
	}{
		{"on", true, false, body, http.StatusCreated},
		{"only the desktop's switch", false, true, body, 0},
		{"no browser", true, true, strings.Replace(body, `"browser":true,`, "", 1), 0},
	} {
		f := credentialFixture(t)
		f.h.BrowserActions, f.h.BrowserTypeSecret, f.h.TypeSecrets = true, tc.browser, tc.desktop
		raw := &json.RawMessage{}
		code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", tc.body, "", raw)
		if tc.code == 0 {
			if code < 400 || code >= 500 && code != http.StatusNotImplemented && code != http.StatusServiceUnavailable {
				t.Errorf("%s = %d %s, want a refusal", tc.name, code, *raw)
			}
			continue
		}
		if code != tc.code || strings.Contains(string(*raw), "hunter2-value") {
			t.Fatalf("%s = %d %s", tc.name, code, *raw)
		}
		_, sealed := openTestBlob(t, f.store.admitted.CredentialsSealed)
		if len(sealed.Typed) != 1 || sealed.Typed[0].Name != "crm" || sealed.Typed[0].Value != "hunter2-value" {
			t.Fatalf("sealed %+v", sealed.Typed)
		}
	}
}

// A model opens a browser with secret group credentials only.
func TestAdmitBrowserSessionRefusesInlineTypedCredentials(t *testing.T) {
	f := credentialFixture(t)
	f.h.BrowserTypeSecret = true
	open := agentstore.BrowserOpen{URL: "https://crm.example.com/", MaxChars: 4000, Credentials: []api.SandboxCredential{
		{Use: api.SandboxCredentialUseType, Name: "crm", Hosts: []string{"crm.example.com"}, Value: "hunter2-value"}}}
	if _, _, p := f.h.AdmitBrowserSession(context.Background(), pro(), open, agentstore.SandboxTaskCall{}); p == nil || p.Status >= 500 ||
		strings.Contains(p.Detail, "hunter2-value") {
		t.Fatalf("an inline value from a model: %+v", p)
	}
}
