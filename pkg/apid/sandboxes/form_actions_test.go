// adr: 20261211201414 §1–§5, §8 — the actions API takes form and page actions
// only with their switch on, checks their fields where every action is
// checked, and records them in the action's args.
package sandboxes_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestCreateActionFormActions(t *testing.T) {
	f := actionsFixture(t)
	for _, body := range []string{
		`{"kind":"click","ref":2,"button":"right"}`,
		`{"kind":"click","ref":2,"click_count":2}`,
		`{"kind":"click","selector":"#buy"}`,
		`{"kind":"drag","ref":1,"to_ref":2}`,
		`{"kind":"check","ref":1,"checked":true}`,
		`{"kind":"wait","wait_for":"network_idle"}`,
		`{"kind":"wait","wait_for":"selector","selector":".done"}`,
		`{"kind":"mcp","tool":"browser_drag","arguments":{"startTarget":"e1","endTarget":"e2"}}`,
	} {
		if w, _ := f.act(t, "sbx-web", body, ""); w.Code != http.StatusServiceUnavailable ||
			!strings.Contains(w.Body.String(), api.CodeSandboxBrowserFormActionsUnavailable) {
			t.Fatalf("switch off: %s = %d %s", body, w.Code, w.Body.String())
		}
	}
	if w, _ := f.act(t, "sbx-web", `{"kind":"click","ref":2}`, ""); w.Code != http.StatusAccepted {
		t.Fatalf("a plain click with the switch off = %d %s", w.Code, w.Body.String())
	}
	f.h.BrowserFormActions = true
	for _, tc := range []struct{ name, body, want string }{
		{"ref and selector", `{"kind":"click","ref":2,"selector":"#buy"}`, "not both"},
		{"a drag with no target", `{"kind":"drag","ref":1}`, "needs its target"},
		{"a check with no state", `{"kind":"check","ref":1}`, "check needs checked"},
		{"a button on hover", `{"kind":"hover","ref":1,"button":"left"}`, "go with click"},
		{"four clicks", `{"kind":"click","ref":1,"click_count":4}`, "click_count must be"},
	} {
		if w, _ := f.act(t, "sbx-web", tc.body, ""); w.Code != http.StatusBadRequest && w.Code != http.StatusUnprocessableEntity ||
			!strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%s = %d %s", tc.name, w.Code, w.Body.String())
		}
	}
	before := len(f.store.apiActions)
	if w, out := f.act(t, "sbx-web", `{"kind":"drag","selector":".card","to_selector":"#done"}`, ""); w.Code != http.StatusAccepted ||
		out.Kind != api.SandboxBrowserActionDrag {
		t.Fatalf("drag = %d %s", w.Code, w.Body.String())
	}
	if w, _ := f.act(t, "sbx-web", `{"kind":"click","ref":3,"button":"right","click_count":2}`, ""); w.Code != http.StatusAccepted {
		t.Fatalf("double right click = %d %s", w.Code, w.Body.String())
	}
	if got := len(f.store.apiActions) - before; got != 2 {
		t.Fatalf("recorded %d actions, want 2", got)
	}
	drag, click := f.store.apiActions[before].args, f.store.apiActions[before+1].args
	if drag.Selector != ".card" || drag.ToSelector != "#done" {
		t.Fatalf("drag recorded %+v", drag)
	}
	if click.Button != "right" || click.ClickCount != 2 || click.Ref != 3 {
		t.Fatalf("click recorded %+v", click)
	}
}
