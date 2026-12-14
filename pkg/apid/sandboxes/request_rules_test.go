// adr: 20261214102716 §1, §3, §6 — request rules go with a browser session at
// create and on the live route only while the switch is on; a secret header
// takes only a placeholder; a live change stores the next revision, queues a
// request_rules action, reports the applied revision and hits when the
// guest took it, and is refused while the browser is not running.
package sandboxes_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (f *fakeStore) UpdateSandboxRequestRules(_ context.Context, accountID, sessionID string, rules api.SandboxBrowserRequestRules) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, sb := range f.sessions {
		if sb.AccountID != accountID || sb.ID != sessionID {
			continue
		}
		if sb.State != agentstore.SandboxReady && sb.State != agentstore.SandboxFrozen {
			return 0, agentstore.ErrSandboxRequestRulesNotRunning
		}
		f.sessions[i].RequestRules = rules
		f.sessions[i].RequestRulesRevision++
		return f.sessions[i].RequestRulesRevision, nil
	}
	return 0, agentstore.ErrNotFound
}

func TestCreateStoresRequestRules(t *testing.T) {
	f := newFixture(t)
	f.h.Browser = true
	body := `{"preset":"codex","browser":true,"request_rules":[{"id":"ads","url":"**/ads/**","action":"block"}],"block_resource_types":["image"]}`
	if _, code := f.create(t, pro(), body); code != http.StatusServiceUnavailable {
		t.Fatalf("switch off = %d, want 503", code)
	}
	f.h.BrowserRequestRules = true
	if _, code := f.create(t, pro(), body); code != http.StatusCreated ||
		len(f.store.admitted.RequestRules.RequestRules) != 1 || f.store.admitted.RequestRules.BlockResourceTypes[0] != "image" {
		t.Fatalf("create = %d admitted %+v", code, f.store.admitted.RequestRules)
	}
	for name, body := range map[string]string{
		"no browser":     `{"preset":"codex","block_resource_types":["image"]}`,
		"a bad type":     `{"preset":"codex","browser":true,"block_resource_types":["pictures"]}`,
		"a bad action":   `{"preset":"codex","browser":true,"request_rules":[{"id":"x","url":"**","action":"explode"}]}`,
		"a raw secret":   `{"preset":"codex","browser":true,"request_rules":[{"id":"x","url":"**","action":"modify","set_headers":{"Authorization":"Bearer sk-live"}}]}`,
		"a fixed header": `{"preset":"codex","browser":true,"request_rules":[{"id":"x","url":"**","action":"modify","set_headers":{"Host":"evil.example"}}]}`,
	} {
		if _, code := f.create(t, pro(), body); code != http.StatusBadRequest && code != http.StatusUnprocessableEntity {
			t.Errorf("%s = %d, want a 4xx refusal", name, code)
		}
	}
}

func (f *fixture) putRules(t *testing.T, id, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPut, "/v1/sandboxes/"+id+"/browser/request-rules", strings.NewReader(body))
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	f.h.PutRequestRules(w, r, pro())
	return w
}

func TestPutRequestRules(t *testing.T) {
	f := actionsFixture(t)
	body := `{"request_rules":[{"id":"ads","url":"**/ads/**","action":"block"}]}`
	if w := f.putRules(t, "sbx-web", body); w.Code != http.StatusServiceUnavailable ||
		!strings.Contains(w.Body.String(), api.CodeSandboxBrowserRequestRulesUnavailable) {
		t.Fatalf("switch off = %d %s", w.Code, w.Body)
	}
	f.h.BrowserRequestRules = true
	if w := f.putRules(t, "sbx-plain", body); w.Code != http.StatusBadRequest && w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a plain session = %d %s", w.Code, w.Body)
	}
	if w := f.putRules(t, "sbx-web", `{"request_rules":[{"id":"x","url":"**","action":"explode"}]}`); w.Code < 400 || w.Code >= 500 {
		t.Fatalf("a bad rule = %d %s", w.Code, w.Body)
	}
	zero := 0
	f.store.actionResults = map[string]agentstore.SandboxActionResult{"sbx-web/1": {State: agentstore.SandboxActionDone, ExitCode: &zero,
		Output: []byte(`{"revision":1,"hits":[{"id":"ads","hits":3}]}`)}}
	w := f.putRules(t, "sbx-web", body)
	var out api.SandboxBrowserRequestRulesView
	if err := decode(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK || out.Revision != 1 || out.AppliedRevision != 1 ||
		len(out.Hits) != 1 || out.Hits[0].Hits != 3 {
		t.Fatalf("put = %d %s", w.Code, w.Body)
	}
	a := f.store.apiActions[0]
	if a.kind != api.SandboxBrowserActionRequestRules || a.args.RequestRules == nil || a.args.RequestRules.Revision != 1 ||
		len(a.args.RequestRules.Rules) != 1 || a.args.RequestRules.Rules[0].ID != "ads" {
		t.Fatalf("queued %+v", a)
	}
	for i := range f.store.sessions {
		if f.store.sessions[i].ID == "sbx-web" {
			f.store.sessions[i].State = agentstore.SandboxPaused
		}
	}
	if w := f.putRules(t, "sbx-web", body); w.Code != http.StatusConflict ||
		!strings.Contains(w.Body.String(), api.CodeSandboxBrowserRequestRulesNotRunning) {
		t.Fatalf("a paused session = %d %s", w.Code, w.Body)
	}
}
