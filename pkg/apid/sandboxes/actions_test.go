// adr: 20261128180713 §3 — the browser actions API records an action on
// any of the account's browser sessions once per Idempotency-Key, checks
// its fields with the rules vmmd applies (URLs by network mode), refuses
// sessions gregale_browser opened and plain sessions, bounds a session's
// actions by the plan, lists them newest first and long-polls one.
package sandboxes_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fakeAPIAction struct {
	session, kind, key string
	args               agentstore.SandboxActionArgs
	seq                int
}

func (f *fakeStore) CreateSandboxAPIAction(_ context.Context, accountID, sessionID, kind string, args agentstore.SandboxActionArgs,
	key string, maxActions int) (agentstore.SandboxAction, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := f.find(accountID, sessionID); err != nil {
		return agentstore.SandboxAction{}, false, err
	}
	if f.actionErr != nil {
		return agentstore.SandboxAction{}, false, f.actionErr
	}
	seq := 0
	for _, a := range f.apiActions {
		if a.session != sessionID {
			continue
		}
		if a.key == key {
			if a.kind != kind || !reflect.DeepEqual(a.args, args) {
				return agentstore.SandboxAction{}, false, agentstore.ErrIdempotencyKeyReused
			}
			return agentstore.SandboxAction{SessionID: sessionID, Seq: a.seq, Kind: kind}, true, nil
		}
		seq = max(seq, a.seq)
	}
	if seq >= maxActions {
		return agentstore.SandboxAction{}, false, agentstore.ErrSandboxActionsFull
	}
	f.apiActions = append(f.apiActions, fakeAPIAction{session: sessionID, kind: kind, key: key, args: args, seq: seq + 1})
	return agentstore.SandboxAction{SessionID: sessionID, Seq: seq + 1, Kind: kind, Args: args}, false, nil
}

func (f *fakeStore) ListSandboxActions(_ context.Context, _, sessionID string, before, limit int) ([]agentstore.SandboxActionSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []agentstore.SandboxActionSummary
	for i := len(f.apiActions) - 1; i >= 0 && len(out) < limit; i-- {
		a := f.apiActions[i]
		if a.session == sessionID && (before == 0 || a.seq < before) {
			out = append(out, agentstore.SandboxActionSummary{ID: fmt.Sprintf("act-%s-%d", a.session, a.seq), Seq: a.seq, Kind: a.kind, Args: a.args, State: agentstore.SandboxActionPending})
		}
	}
	return out, nil
}

func actionsFixture(t *testing.T) *fixture {
	f := newFixture(t)
	f.h.BrowserActions = true
	f.store.sessions = []agentstore.Sandbox{
		{ID: "sbx-web", AccountID: account, State: agentstore.SandboxReady, Browser: true, NetworkMode: api.SandboxNetworkWeb},
		{ID: "sbx-local", AccountID: account, State: agentstore.SandboxReady, Browser: true, NetworkMode: api.SandboxNetworkNone},
		{ID: "sbx-plain", AccountID: account, State: agentstore.SandboxReady},
		{ID: "sbx-agent", AccountID: account, State: agentstore.SandboxReady, Browser: true, NetworkMode: api.SandboxNetworkWeb},
	}
	f.store.threads = map[string]agentstore.SandboxThread{"sbx-agent": {EndpointID: "ep-1", ThreadID: "t-1", Actions: 3}}
	return f
}

func (f *fixture) act(t *testing.T, id, body, key string) (*httptest.ResponseRecorder, api.SandboxActionAccepted) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/v1/sandboxes/"+id+"/actions", strings.NewReader(body))
	r.SetPathValue("id", id)
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	f.h.CreateAction(w, r, pro())
	var out api.SandboxActionAccepted
	_ = decode(w.Body.Bytes(), &out)
	return w, out
}

func TestCreateActionRecordsOncePerKey(t *testing.T) {
	f := actionsFixture(t)
	w, a := f.act(t, "sbx-web", `{"kind":"select","ref":2,"values":["Green"]}`, "k-1")
	if w.Code != http.StatusAccepted || a.Seq != 1 || a.Kind != "select" || a.State != "pending" || a.Existing ||
		a.ResultURL != "/v1/sandboxes/sbx-web/actions/1" {
		t.Fatalf("create = %d %+v", w.Code, a)
	}
	if got := f.store.apiActions[0].args; got.Ref != 2 || len(got.Values) != 1 || got.MaxChars != api.SandboxBrowserSnapshotDefaultChars {
		t.Fatalf("recorded %+v", got)
	}
	if w, again := f.act(t, "sbx-web", `{"kind":"select","ref":2,"values":["Green"]}`, "k-1"); w.Code != http.StatusAccepted ||
		!again.Existing || again.Seq != 1 || len(f.store.apiActions) != 1 {
		t.Fatalf("a retry = %d %+v, %d actions", w.Code, again, len(f.store.apiActions))
	}
	if w, _ := f.act(t, "sbx-web", `{"kind":"hover","ref":2}`, "k-1"); w.Code != http.StatusConflict {
		t.Fatalf("a reused key for another kind = %d", w.Code)
	}
	if w, next := f.act(t, "sbx-web", `{"kind":"wait","wait_for":"text","text":"Done"}`, ""); w.Code != http.StatusAccepted || next.Seq != 2 {
		t.Fatalf("an action without a key = %d %+v", w.Code, next)
	}
}

func TestCreateActionRefusals(t *testing.T) {
	f := actionsFixture(t)
	for _, tc := range []struct {
		name, id, body string
		code           int
		detail         string
	}{
		{"a plain session", "sbx-plain", `{"kind":"snapshot"}`, http.StatusConflict, "browser: true"},
		{"an agent's session", "sbx-agent", `{"kind":"snapshot"}`, http.StatusConflict, "gregale_browser opened"},
		{"another account's session", "sbx-none", `{"kind":"snapshot"}`, http.StatusNotFound, ""},
		{"an unknown kind", "sbx-web", `{"kind":"eval"}`, http.StatusBadRequest, "kind must be"},
		{"an unknown field", "sbx-web", `{"kind":"snapshot","script":"x"}`, http.StatusBadRequest, ""},
		{"a private url", "sbx-web", `{"kind":"navigate","url":"http://169.254.169.254/"}`, http.StatusBadRequest, "public host"},
		{"a loopback url in web mode", "sbx-web", `{"kind":"navigate","url":"http://localhost:3000/"}`, http.StatusBadRequest, "url"},
		{"a public url outside web mode", "sbx-local", `{"kind":"navigate","url":"https://example.com/"}`, http.StatusBadRequest, "localhost"},
		{"the CDP port", "sbx-local", `{"kind":"tab_open","url":"http://localhost:9222/json"}`, http.StatusBadRequest, "localhost"},
		{"an upload outside the workspace", "sbx-web", `{"kind":"upload","ref":3,"paths":["/etc/passwd"]}`, http.StatusBadRequest, "/workspace"},
		{"an upload escaping it", "sbx-web", `{"kind":"upload","ref":3,"paths":["/workspace/../etc/passwd"]}`, http.StatusBadRequest, "/workspace"},
		{"too many values", "sbx-web", fmt.Sprintf(`{"kind":"select","ref":1,"values":[%s"x"]}`, strings.Repeat(`"x",`, api.SandboxBrowserSelectValuesMax)),
			http.StatusBadRequest, "select takes"},
		{"a wait past the timeout", "sbx-web", `{"kind":"wait","wait_for":"ms","wait_ms":60000}`, http.StatusBadRequest, "wait_ms"},
		{"a type without text", "sbx-web", `{"kind":"type","ref":1}`, http.StatusBadRequest, "type needs"},
		{"a tab out of range", "sbx-web", `{"kind":"tab_close","tab":11}`, http.StatusBadRequest, "tab"},
	} {
		w, _ := f.act(t, tc.id, tc.body, "")
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.detail) {
			t.Errorf("%s: %d %s", tc.name, w.Code, w.Body.String())
		}
	}
	if len(f.store.apiActions) != 0 {
		t.Fatalf("a refused action was recorded: %+v", f.store.apiActions)
	}
	if w, a := f.act(t, "sbx-local", `{"kind":"navigate","url":"http://localhost:3000/app"}`, ""); w.Code != http.StatusAccepted || a.Seq != 1 {
		t.Fatalf("a loopback url outside web mode = %d %s", w.Code, w.Body.String())
	}
	f.h.BrowserActions = false
	if w, _ := f.act(t, "sbx-web", `{"kind":"snapshot"}`, ""); w.Code == http.StatusAccepted {
		t.Fatal("the switch off accepted an action")
	}
}

func TestCreateActionBoundsActionsPerSession(t *testing.T) {
	f := actionsFixture(t)
	limit := api.SandboxBrowserActionsMax[api.PlanPro.PlanIndex()]
	for i := range limit {
		f.store.apiActions = append(f.store.apiActions, fakeAPIAction{session: "sbx-web", kind: "snapshot", key: fmt.Sprint("seed-", i), seq: i + 1})
	}
	if w, _ := f.act(t, "sbx-web", `{"kind":"snapshot"}`, ""); w.Code != http.StatusTooManyRequests && w.Code != http.StatusForbidden &&
		w.Code != http.StatusPaymentRequired {
		t.Fatalf("an action past SandboxBrowserActionsMax = %d %s", w.Code, w.Body.String())
	}
}

// A session refused at its own max_actions gets a problem naming that cap,
// not the plan's (ADR-20261203195815 §4).
func TestCreateActionPastSessionCapNamesIt(t *testing.T) {
	f := actionsFixture(t)
	f.store.actionErr = &agentstore.SandboxActionsFullError{Limit: 20}
	w, _ := f.act(t, "sbx-web", `{"kind":"snapshot"}`, "")
	var p struct {
		Code     string `json:"code"`
		Limit    int    `json:"limit"`
		Observed int    `json:"observed"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || w.Code != http.StatusForbidden || p.Code != api.CodeAgentLimit ||
		p.Limit != 20 || p.Observed != 21 || !strings.Contains(w.Body.String(), "max_actions") {
		t.Fatalf("an action past the session's cap = %d %s", w.Code, w.Body.String())
	}
}

func TestCreateActionKeyReusedWithOtherArgs(t *testing.T) {
	f := actionsFixture(t)
	f.act(t, "sbx-web", `{"kind":"navigate","url":"https://example.com/a"}`, "k-1")
	w, _ := f.act(t, "sbx-web", `{"kind":"navigate","url":"https://example.com/b"}`, "k-1")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "another action") || len(f.store.apiActions) != 1 {
		t.Fatalf("a reused key with other args = %d %s, %d actions", w.Code, w.Body.String(), len(f.store.apiActions))
	}
}

func TestCreateActionBusyIsRetryable(t *testing.T) {
	f := actionsFixture(t)
	f.store.actionErr = agentstore.ErrSandboxActionBusy
	w, _ := f.act(t, "sbx-web", `{"kind":"snapshot"}`, "")
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
		t.Fatalf("a busy session = %d %s (Retry-After %q)", w.Code, w.Body.String(), w.Header().Get("Retry-After"))
	}
}

func TestListActionsNewestFirst(t *testing.T) {
	f := actionsFixture(t)
	for i := range 3 {
		f.act(t, "sbx-web", `{"kind":"snapshot"}`, fmt.Sprintf("k%d", i))
	}
	var list api.SandboxActionList
	if code := f.call(t, f.h.ListActions, pro(), http.MethodGet, "/v1/sandboxes/sbx-web/actions?limit=2", "", "sbx-web", &list); code != http.StatusOK ||
		len(list.Actions) != 2 || list.Actions[0].Seq != 3 || list.NextBefore != 2 {
		t.Fatalf("list = %d %+v", code, list)
	}
	list = api.SandboxActionList{}
	if code := f.call(t, f.h.ListActions, pro(), http.MethodGet, "/v1/sandboxes/sbx-web/actions?before=2", "", "sbx-web", &list); code != http.StatusOK ||
		len(list.Actions) != 1 || list.Actions[0].Seq != 1 || list.NextBefore != 0 {
		t.Fatalf("next page = %d %+v", code, list)
	}
}

func TestActionResultWaits(t *testing.T) {
	f := actionsFixture(t)
	f.h.Now = time.Now
	f.store.actionResults = map[string]agentstore.SandboxActionResult{"sbx-web/1": {Kind: "click", State: agentstore.SandboxActionPending}}
	go func() {
		time.Sleep(400 * time.Millisecond)
		zero := 0
		f.store.mu.Lock()
		f.store.actionResults["sbx-web/1"] = agentstore.SandboxActionResult{Kind: "click", State: agentstore.SandboxActionDone, ExitCode: &zero,
			Output: []byte(`{"title":"T"}`)}
		f.store.mu.Unlock()
	}()
	r := httptest.NewRequest(http.MethodGet, "/v1/sandboxes/sbx-web/actions/1?wait=5", nil)
	r.SetPathValue("id", "sbx-web")
	r.SetPathValue("seq", "1")
	w := httptest.NewRecorder()
	f.h.ActionResult(w, r, pro())
	var res api.SandboxActionResult
	_ = decode(w.Body.Bytes(), &res)
	if w.Code != http.StatusOK || res.State != agentstore.SandboxActionDone || string(res.Result) != `{"title":"T"}` {
		t.Fatalf("a waited read = %d %+v", w.Code, res)
	}
	r = httptest.NewRequest(http.MethodGet, "/v1/sandboxes/sbx-web/actions/1?wait=31", nil)
	r.SetPathValue("id", "sbx-web")
	r.SetPathValue("seq", "1")
	w = httptest.NewRecorder()
	f.h.ActionResult(w, r, pro())
	if w.Code == http.StatusOK {
		t.Fatal("a wait past SandboxActionWaitMaxSec was taken")
	}
}

func decode(b []byte, out any) error { return json.Unmarshal(b, out) }

// adr: 20261202083459 §4 — an mcp action records its Playwright MCP tool
// and canonical arguments, so a retry with the same call is the same action;
// the screenshot tool always keeps the viewport; other kinds take neither.
func TestCreateActionRecordsMCPCalls(t *testing.T) {
	f := actionsFixture(t)
	body := `{"kind":"mcp","tool":"browser_click","arguments":{ "target":"e12", "doubleClick":true },"max_chars":20000}`
	w, a := f.act(t, "sbx-web", body, "k-mcp")
	if w.Code != http.StatusAccepted || a.Kind != api.SandboxBrowserActionMCP {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	got := f.store.apiActions[0].args
	if got.Tool != "browser_click" || got.Arguments != `{"doubleClick":true,"target":"e12"}` || got.MaxChars != 20000 || got.Screenshot {
		t.Fatalf("recorded %+v", got)
	}
	reordered := `{"kind":"mcp","tool":"browser_click","arguments":{"doubleClick":true,"target":"e12"},"max_chars":20000}`
	if w, again := f.act(t, "sbx-web", reordered, "k-mcp"); w.Code != http.StatusAccepted || !again.Existing {
		t.Fatalf("a retry with the arguments reordered = %d %+v", w.Code, again)
	}
	if w, _ := f.act(t, "sbx-web", `{"kind":"mcp","tool":"browser_take_screenshot"}`, ""); w.Code != http.StatusAccepted ||
		!f.store.apiActions[1].args.Screenshot || f.store.apiActions[1].args.Arguments != "{}" {
		t.Fatalf("screenshot = %d %+v", w.Code, f.store.apiActions[1].args)
	}
	for _, tc := range []struct{ name, body, detail string }{
		{"a code-running tool", `{"kind":"mcp","tool":"browser_evaluate","arguments":{"function":"() => document.cookie"}}`, "tool must be one of"},
		{"a file-writing argument", `{"kind":"mcp","tool":"browser_snapshot","arguments":{"filename":"/workspace/x"}}`, "takes only"},
		{"arguments that are not an object", `{"kind":"mcp","tool":"browser_snapshot","arguments":[1]}`, "JSON object"},
		{"a private url", `{"kind":"mcp","tool":"browser_navigate","arguments":{"url":"http://10.0.0.1/"}}`, "public host"},
		{"a tool on another kind", `{"kind":"snapshot","tool":"browser_snapshot"}`, "go with kind mcp"},
	} {
		if w, _ := f.act(t, "sbx-web", tc.body, ""); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.detail) {
			t.Errorf("%s: %d %s", tc.name, w.Code, w.Body.String())
		}
	}
	if len(f.store.apiActions) != 2 {
		t.Fatalf("a refused mcp action was recorded: %+v", f.store.apiActions)
	}
}
