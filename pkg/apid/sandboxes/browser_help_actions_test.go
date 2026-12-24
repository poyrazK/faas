// adr: 20261202083459 amendment 1 — the actions API takes request_help with
// a reason on a browser session, behind its switch and the live view's, and
// only on a plan whose sessions have a live view.
package sandboxes_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestCreateActionBrowserHelp(t *testing.T) {
	f := desktopActionsFixture(t)
	f.h.BrowserHelp, f.h.BrowserLive = true, true
	const ask = `{"kind":"request_help","reason":"payment"}`
	if w, a := f.act(t, "sbx-web", ask, ""); w.Code != http.StatusAccepted || a.Kind != "request_help" ||
		len(f.store.apiActions) != 1 || f.store.apiActions[0].args.Text != "payment" {
		t.Fatalf("request_help = %d %s, recorded %+v", w.Code, w.Body.String(), f.store.apiActions)
	}
	for _, tc := range []struct {
		name, id, body string
		code           int
		detail         string
	}{
		{"no reason", "sbx-web", `{"kind":"request_help"}`, http.StatusBadRequest, "needs reason"},
		{"the model's own words", "sbx-web", `{"kind":"request_help","reason":"call +1 555"}`, http.StatusBadRequest, "needs reason"},
		{"text", "sbx-web", `{"kind":"request_help","reason":"payment","text":"hi"}`, http.StatusBadRequest, "not text"},
		{"a name", "sbx-web", `{"kind":"request_help","reason":"payment","name":"crm"}`, http.StatusBadRequest, "desktop_type_secret"},
		{"a reason on a click", "sbx-web", `{"kind":"click","ref":1,"reason":"payment"}`, http.StatusBadRequest, "request_help"},
		{"payment on a desktop", "sbx-desk", `{"kind":"desktop_request_help","reason":"payment"}`, http.StatusBadRequest, "reason"},
		{"a desktop", "sbx-desk", ask, http.StatusConflict, "browser: true"},
		{"an agent thread's browser", "sbx-agent", ask, http.StatusConflict, "agent thread"},
	} {
		if w, _ := f.act(t, tc.id, tc.body, ""); w.Code != tc.code || !strings.Contains(w.Body.String(), tc.detail) {
			t.Errorf("%s: %d %s", tc.name, w.Code, w.Body.String())
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/v1/sandboxes/sbx-web/actions", strings.NewReader(ask))
	r.SetPathValue("id", "sbx-web")
	w := httptest.NewRecorder()
	f.h.CreateAction(w, r, free())
	if want := api.ErrSandboxLiveGated(api.PlanFree); w.Code != want.Status || !strings.Contains(w.Body.String(), want.Code) {
		t.Errorf("a plan with no live view: %d %s", w.Code, w.Body.String())
	}
	for _, on := range []struct{ help, live bool }{{false, true}, {true, false}} {
		f.h.BrowserHelp, f.h.BrowserLive = on.help, on.live
		if w, _ := f.act(t, "sbx-web", ask, ""); !strings.Contains(w.Body.String(), api.CodeSandboxBrowserHelpUnavailable) {
			t.Errorf("switches %+v: %d %s", on, w.Code, w.Body.String())
		}
	}
	if len(f.store.apiActions) != 1 {
		t.Fatalf("a refused action was recorded: %+v", f.store.apiActions)
	}
}
