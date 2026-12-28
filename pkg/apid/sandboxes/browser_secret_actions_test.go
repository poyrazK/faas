// adr: 20261202083459 amendment 2 — the actions API takes type_secret with a
// credential's name on a browser session, never a value, behind its own
// switch.
package sandboxes_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestCreateActionBrowserTypeSecret(t *testing.T) {
	f := desktopActionsFixture(t)
	f.h.BrowserTypeSecret, f.h.BrowserFormActions = true, true
	for i, body := range []string{`{"kind":"type_secret","ref":4,"name":"crm-password","submit":true}`,
		`{"kind":"type_secret","selector":"input[type=password]","name":"crm-password"}`} {
		w, a := f.act(t, "sbx-web", body, "")
		if w.Code != http.StatusAccepted || a.Kind != "type_secret" || len(f.store.apiActions) != i+1 {
			t.Fatalf("%s = %d %s", body, w.Code, w.Body.String())
		}
		if got := f.store.apiActions[i].args; got.Text != "crm-password" || got.Submit != (i == 0) || (got.Ref == 4) != (i == 0) {
			t.Fatalf("recorded %+v", got)
		}
	}
	for _, tc := range []struct {
		name, id, body string
		code           int
		detail         string
	}{
		{"a value", "sbx-web", `{"kind":"type_secret","ref":4,"name":"crm","text":"hunter2"}`, http.StatusBadRequest, "never its value"},
		{"no name", "sbx-web", `{"kind":"type_secret","ref":4}`, http.StatusBadRequest, "needs name"},
		{"a bad name", "sbx-web", `{"kind":"type_secret","ref":4,"name":"CRM Password"}`, http.StatusBadRequest, "needs name"},
		{"no field", "sbx-web", `{"kind":"type_secret","name":"crm"}`, http.StatusBadRequest, "needs the ref"},
		{"a name on a click", "sbx-web", `{"kind":"click","ref":1,"name":"crm"}`, http.StatusBadRequest, "type_secret"},
		{"a desktop", "sbx-desk", `{"kind":"type_secret","ref":4,"name":"crm"}`, http.StatusConflict, "browser: true"},
	} {
		if w, _ := f.act(t, tc.id, tc.body, ""); w.Code != tc.code || !strings.Contains(w.Body.String(), tc.detail) {
			t.Errorf("%s: %d %s", tc.name, w.Code, w.Body.String())
		}
	}
	f.h.BrowserTypeSecret = false
	if w, _ := f.act(t, "sbx-web", `{"kind":"type_secret","ref":4,"name":"crm"}`, ""); !strings.Contains(w.Body.String(), api.CodeSandboxBrowserTypeSecretUnavailable) {
		t.Errorf("switch off: %d %s", w.Code, w.Body.String())
	}
	if len(f.store.apiActions) != 2 {
		t.Fatalf("a refused action was recorded: %+v", f.store.apiActions)
	}
}
