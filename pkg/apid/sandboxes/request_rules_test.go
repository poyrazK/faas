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

func (f *fakeStore) UpdateSandboxRequestRules(ctx context.Context, accountID, sessionID string, rules api.SandboxBrowserRequestRules,
	key string, maxReads int) (agentstore.SandboxAction, error) {
	f.mu.Lock()
	i := -1
	for j, sb := range f.sessions {
		if sb.AccountID == accountID && sb.ID == sessionID {
			i = j
		}
	}
	if i < 0 {
		f.mu.Unlock()
		return agentstore.SandboxAction{}, agentstore.ErrNotFound
	}
	if st := f.sessions[i].State; st != agentstore.SandboxReady && st != agentstore.SandboxFrozen {
		f.mu.Unlock()
		return agentstore.SandboxAction{}, agentstore.ErrSandboxRequestRulesNotRunning
	}
	rev := f.sessions[i].RequestRulesRevision + 1
	f.mu.Unlock()
	// Like the store's transaction: no action, no change.
	args := agentstore.SandboxActionArgs{RequestRules: &api.SandboxBrowserRequestRulesAction{Revision: rev, Rules: rules.Effective()}}
	a, _, err := f.CreateSandboxAPIAction(ctx, accountID, sessionID, api.SandboxBrowserActionRequestRules, args, key, maxReads)
	if err != nil {
		return agentstore.SandboxAction{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessions[i].RequestRules, f.sessions[i].RequestRulesRevision = rules, rev
	return a, nil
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
	// Reads show the stored rules.
	if sb, _ := f.create(t, pro(), body); len(sb.RequestRules) != 1 || sb.RequestRules[0].ID != "ads" ||
		len(sb.BlockResourceTypes) != 1 || sb.BlockResourceTypes[0] != "image" {
		t.Fatalf("view = %+v %v", sb.RequestRules, sb.BlockResourceTypes)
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

func (f *fixture) getRules(t *testing.T, id string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/v1/sandboxes/"+id+"/browser/request-rules", nil)
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	f.h.GetRequestRules(w, r, pro())
	return w
}

func (f *fixture) setState(id, state string) {
	for i := range f.store.sessions {
		if f.store.sessions[i].ID == id {
			f.store.sessions[i].State = state
		}
	}
}

// A read of a frozen session's rules does not queue an action, which would
// wake its VM; it answers from the stored list without hits.
func TestGetRequestRulesDoesNotWakeAFrozenSession(t *testing.T) {
	f := actionsFixture(t)
	f.h.BrowserRequestRules = true
	f.setState("sbx-web", agentstore.SandboxFrozen)
	if w := f.getRules(t, "sbx-web"); w.Code != http.StatusOK || len(f.store.apiActions) != 0 {
		t.Fatalf("frozen get = %d, %d actions", w.Code, len(f.store.apiActions))
	}
	f.setState("sbx-web", agentstore.SandboxReady)
	if w := f.getRules(t, "sbx-web"); w.Code != http.StatusOK || len(f.store.apiActions) != 1 {
		t.Fatalf("ready get = %d, %d actions", w.Code, len(f.store.apiActions))
	}
}

// A PUT whose action cannot be queued leaves the stored rules as they were.
func TestPutRequestRulesRefusedKeepsTheRules(t *testing.T) {
	f := actionsFixture(t)
	f.h.BrowserRequestRules = true
	f.store.actionErr = &agentstore.SandboxActionsFullError{Limit: 1, CaptureReads: true}
	w := f.putRules(t, "sbx-web", `{"request_rules":[{"id":"ads","url":"**/ads/**","action":"block"}]}`)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "SandboxBrowserCaptureReadsMax") {
		t.Fatalf("full = %d %s", w.Code, w.Body)
	}
	for _, sb := range f.store.sessions {
		if sb.ID == "sbx-web" && (sb.RequestRulesRevision != 0 || !sb.RequestRules.Empty()) {
			t.Fatalf("rules changed: %+v rev %d", sb.RequestRules, sb.RequestRulesRevision)
		}
	}
}

// An agent thread's browser session takes no rules from the HTTP API.
func TestRequestRulesRefusedOnAnAgentSession(t *testing.T) {
	f := actionsFixture(t)
	f.h.BrowserRequestRules = true
	f.store.threads = map[string]agentstore.SandboxThread{"sbx-web": {EndpointID: "ep-1", ThreadID: "th-1"}}
	if w := f.putRules(t, "sbx-web", `{}`); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), api.CodeSandboxAgentBrowser) {
		t.Fatalf("put = %d %s", w.Code, w.Body)
	}
	if w := f.getRules(t, "sbx-web"); w.Code != http.StatusConflict || len(f.store.apiActions) != 0 {
		t.Fatalf("get = %d %s", w.Code, w.Body)
	}
}
