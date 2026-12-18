// adr: 20261117065818 §1–§3 — gregale_browser opens a session only for the
// app's own credential, acts only on a live session of the calling thread,
// and answers each action once with a snapshot that fits one inbox message.
package agents_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// fakeBrowserSessions is the gregale_browser store: sessions by ID, the
// actions recorded and the ends not yet delivered.
type fakeBrowserSessions struct {
	threads   map[string]agentstore.SandboxThread
	actions   []agentstore.SandboxAction
	calls     []agentstore.SandboxTaskCall
	closed    []string
	ends      []agentstore.SandboxActionEnd
	delivered map[string]bool
}

func (f *fakeBrowserSessions) BrowserSessionThread(_ context.Context, _, id string) (agentstore.SandboxThread, error) {
	th, ok := f.threads[id]
	if !ok {
		return th, agentstore.ErrNotFound
	}
	return th, nil
}

func (f *fakeBrowserSessions) CreateSandboxAction(_ context.Context, _, sessionID, kind string, args agentstore.SandboxActionArgs,
	call agentstore.SandboxTaskCall) (agentstore.SandboxAction, bool, error) {
	a := agentstore.SandboxAction{ID: fmt.Sprintf("act-%d", len(f.actions)+1), SessionID: sessionID, Kind: kind, Args: args}
	f.actions, f.calls = append(f.actions, a), append(f.calls, call)
	return a, false, nil
}

func (f *fakeBrowserSessions) CloseSandbox(_ context.Context, _, id string) (agentstore.Sandbox, error) {
	f.closed = append(f.closed, id)
	return agentstore.Sandbox{ID: id}, nil
}

func (f *fakeBrowserSessions) UndeliveredSandboxActions(_ context.Context, limit int) ([]agentstore.SandboxActionEnd, error) {
	var out []agentstore.SandboxActionEnd
	for _, end := range f.ends {
		if !f.delivered[end.ID] && len(out) < limit {
			out = append(out, end)
		}
	}
	return out, nil
}

func (f *fakeBrowserSessions) MarkSandboxActionDelivered(_ context.Context, id string) error {
	f.delivered[id] = true
	return nil
}

func newBrowserFixture(t *testing.T) (*callbackFixture, *fakeBrowse, *fakeBrowserSessions) {
	t.Helper()
	f, _ := newToolFixture(t)
	open := &fakeBrowse{}
	sessions := &fakeBrowserSessions{delivered: map[string]bool{}, threads: map[string]agentstore.SandboxThread{
		"sbx-1":     {State: "ready", EndpointID: "ep-1", ThreadID: "t-1", Actions: 1},
		"sbx-desk":  {State: "ready", EndpointID: "ep-1", ThreadID: "t-1", Actions: 1, Desktop: true},
		"sbx-other": {State: "ready", EndpointID: "ep-1", ThreadID: "t-2", Actions: 1},
		"sbx-ended": {State: "expired", EndpointID: "ep-1", ThreadID: "t-1", Actions: 3},
		"sbx-full":  {State: "ready", EndpointID: "ep-1", ThreadID: "t-1", Actions: api.SandboxBrowserActionsMax[api.PlanPro.PlanIndex()]},
		// ADR-20261203195815 §4: a session's own cap below the plan's.
		"sbx-capped": {State: "ready", EndpointID: "ep-1", ThreadID: "t-1", Actions: 3, MaxActions: 3},
	}}
	f.h.BrowserOpen = func(ctx context.Context, acct state.Account, o agentstore.BrowserOpen,
		call agentstore.SandboxTaskCall) (agentstore.Sandbox, bool, *api.Problem) {
		open.egressProxy, open.lifetimeS, open.maxActions, open.captureBodies = o.EgressProxy, o.LifetimeS, o.MaxActions, o.CaptureBodies
		open.dialogs = o.Dialogs
		return open.admit(ctx, acct, o.URL, o.MaxChars, call)
	}
	f.h.BrowserSessions = sessions
	f.h.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	f.h.Audit = func(context.Context, string, string, map[string]any) {}
	return f, open, sessions
}

func browserInvocation(token, thread, id string, args any) map[string]any {
	inv := invocation(token, thread, id, args)
	inv["operation"] = "gregale_browser"
	return inv
}

func TestBrowserOpensAndActsForItsThread(t *testing.T) {
	f, open, sessions := newBrowserFixture(t)
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	openArgs := map[string]any{"action": "open", "url": "https://example.com/", "egress_proxy": "office", "lifetime_s": 600, "max_actions": 40}
	if code := f.invoke(t, browserInvocation(token, "t-1", "call_1", openArgs)); code != http.StatusUnauthorized || open.calls != 0 {
		t.Fatalf("the callback URL alone: invoke = %d, opened %d", code, open.calls)
	}
	caller := keyCaller(callbackAccount)
	if code := f.invokeAs(t, browserInvocation(token, "t-1", "call_1", openArgs), &caller); code != http.StatusOK {
		t.Fatalf("open = %d", code)
	}
	if open.url != "https://example.com/" || open.egressProxy != "office" || open.lifetimeS != 600 || open.maxActions != 40 || open.maxChars != api.SandboxBrowserSnapshotDefaultChars || open.call.ToolCallID != "call_1" ||
		open.call.ThreadID != "t-1" || len(f.inbox.messages) != 0 {
		t.Fatalf("open %+v, inbox %d", open, len(f.inbox.messages))
	}
	text := "x"
	if code := f.invokeAs(t, browserInvocation(token, "t-1", "call_2", map[string]any{"action": "type", "session_id": "sbx-1", "ref": 3,
		"text": text, "submit": true, "max_chars": 900}), &caller); code != http.StatusOK {
		t.Fatalf("type = %d", code)
	}
	if len(sessions.actions) != 1 || sessions.actions[0].SessionID != "sbx-1" || sessions.actions[0].Kind != "type" ||
		!reflect.DeepEqual(sessions.actions[0].Args, agentstore.SandboxActionArgs{Ref: 3, Text: "x", Submit: true, MaxChars: 900}) ||
		sessions.calls[0].ToolCallID != "call_2" || len(f.inbox.messages) != 0 {
		t.Fatalf("actions %+v, calls %+v", sessions.actions, sessions.calls)
	}
	if code := f.invokeAs(t, browserInvocation(token, "t-1", "call_3", map[string]any{"action": "close", "session_id": "sbx-1"}), &caller); code != http.StatusOK {
		t.Fatalf("close = %d", code)
	}
	if len(sessions.closed) != 1 || sessions.closed[0] != "sbx-1" || len(f.inbox.messages) != 1 ||
		!strings.Contains(resultText(t, f.inbox.messages[0]), `"closed":true`) {
		t.Fatalf("closed %v, inbox %d", sessions.closed, len(f.inbox.messages))
	}
}

func TestBrowserRefusalsAreToolResults(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	for i, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"no action", map[string]any{"url": "https://e.com"}, "gregale_browser: action must be"},
		{"an unknown argument", map[string]any{"action": "open", "url": "https://e.com", "js": "x"}, "gregale_browser: arguments must be"},
		{"a private url", map[string]any{"action": "open", "url": "http://169.254.169.254/"}, "gregale_browser: url must be"},
		{"no session", map[string]any{"action": "snapshot"}, "gregale_browser: snapshot needs the session_id"},
		{"a proxy after open", map[string]any{"action": "navigate", "session_id": "sbx-1", "url": "https://e.com", "egress_proxy": "office"},
			"gregale_browser: egress_proxy, lifetime_s, max_actions, locale, timezone, geolocation, device, viewport, user_agent, capture_bodies, dialogs, request_rules and block_resource_types are open's"},
		{"a cap after open", map[string]any{"action": "snapshot", "session_id": "sbx-1", "max_actions": 5},
			"gregale_browser: egress_proxy, lifetime_s, max_actions, locale, timezone, geolocation, device, viewport, user_agent, capture_bodies, dialogs, request_rules and block_resource_types are open's"},
		{"a device after open", map[string]any{"action": "snapshot", "session_id": "sbx-1", "device": "iphone-15"},
			"gregale_browser: egress_proxy, lifetime_s, max_actions, locale, timezone, geolocation, device, viewport, user_agent, capture_bodies, dialogs, request_rules and block_resource_types are open's"},
		{"a click without ref", map[string]any{"action": "click", "session_id": "sbx-1"}, "gregale_browser: click needs the ref"},
		{"a type without text", map[string]any{"action": "type", "session_id": "sbx-1", "ref": 2}, "gregale_browser: type needs"},
		{"a key it does not take", map[string]any{"action": "press", "session_id": "sbx-1", "key": "F12"}, "gregale_browser: key must be"},
		{"a sideways scroll", map[string]any{"action": "scroll", "session_id": "sbx-1", "direction": "left"}, "gregale_browser: direction"},
		{"another thread's session", map[string]any{"action": "snapshot", "session_id": "sbx-other"}, "gregale_browser: no browser session"},
		{"a desktop session", map[string]any{"action": "snapshot", "session_id": "sbx-desk"}, `gregale_browser: session "sbx-desk" is a gregale_desktop session`},
		{"an unknown session", map[string]any{"action": "back", "session_id": "sbx-none"}, "gregale_browser: no browser session"},
		{"an ended session", map[string]any{"action": "snapshot", "session_id": "sbx-ended"}, "gregale_browser: the session ended"},
		{"a full session", map[string]any{"action": "snapshot", "session_id": "sbx-full"}, "gregale_browser: the session ran its"},
		{"a session at its own cap", map[string]any{"action": "snapshot", "session_id": "sbx-capped"}, "gregale_browser: the session ran its 3 actions"},
		{"too much text", map[string]any{"action": "type", "session_id": "sbx-1", "ref": 1,
			"text": strings.Repeat("y", api.SandboxBrowserTypeMaxChars+1)}, "gregale_browser: text is longer"},
		// ADR-20261128180713 §3.
		{"a select without values", map[string]any{"action": "select", "session_id": "sbx-1", "ref": 2}, "gregale_browser: select takes"},
		{"an upload", map[string]any{"action": "upload", "session_id": "sbx-1", "ref": 2}, "gregale_browser: action must be"},
		{"a wait for script", map[string]any{"action": "wait", "session_id": "sbx-1", "wait_for": "eval"}, "gregale_browser: wait_for must be"},
		{"a wait past the timeout", map[string]any{"action": "wait", "session_id": "sbx-1", "wait_for": "ms", "wait_ms": 31_000},
			"gregale_browser: wait_ms must be"},
		{"a tab out of range", map[string]any{"action": "tab_switch", "session_id": "sbx-1", "tab": 11}, "gregale_browser: tab_switch needs a tab"},
		{"a private tab", map[string]any{"action": "tab_open", "session_id": "sbx-1", "url": "http://10.0.0.1/"}, "gregale_browser: url must be"},
		// ADR-20261206152828 §2, §3.
		{"a dialog policy after open", map[string]any{"action": "snapshot", "session_id": "sbx-1", "dialogs": "accept"},
			"gregale_browser: egress_proxy, lifetime_s, max_actions, locale, timezone, geolocation, device, viewport, user_agent, capture_bodies, dialogs, request_rules and block_resource_types are open's"},
		{"a dialog answer on a read", map[string]any{"action": "network", "session_id": "sbx-1", "dialog": map[string]any{"accept": true}},
			"gregale_browser: network takes no dialog answer"},
		{"a dialog answer on open", map[string]any{"action": "open", "url": "https://e.com", "dialog": map[string]any{"accept": true}},
			"gregale_browser: dialog goes with a page action"},
		// ADR-20261206083500 §4.
		{"a capture field on a click", map[string]any{"action": "click", "session_id": "sbx-1", "ref": 2, "limit": 5},
			"gregale_browser: limit, after, url_contains, errors_only, level and entry go with"},
		{"capture_bodies after open", map[string]any{"action": "network", "session_id": "sbx-1", "capture_bodies": true},
			"gregale_browser: egress_proxy"},
		{"a body without its entry", map[string]any{"action": "network_body", "session_id": "sbx-1"}, "gregale_browser: network_body needs the entry"},
		{"a console level it does not take", map[string]any{"action": "console", "session_id": "sbx-1", "level": "loud"}, "gregale_browser: level must be"},
		{"a har", map[string]any{"action": "har", "session_id": "sbx-1"}, "gregale_browser: action must be"},
		// ADR-20261208072512 §4: the tool's PDFs go to pdf_url, not a workspace path.
		{"a pdf path", map[string]any{"action": "pdf", "session_id": "sbx-1", "pdf": map[string]any{"path": "/workspace/x.pdf"}},
			"gregale_browser: pdf takes no path"},
	} {
		code := f.invokeAs(t, browserInvocation(token, "t-1", fmt.Sprintf("c%d", i), tc.args), &caller)
		if code != http.StatusOK || len(f.inbox.messages) != i+1 || !strings.HasPrefix(resultText(t, f.inbox.messages[i]), tc.want) {
			t.Errorf("%s: invoke = %d, inbox %d, want a result starting %q", tc.name, code, len(f.inbox.messages), tc.want)
		}
	}
	if len(sessions.actions) != 0 || len(sessions.closed) != 0 {
		t.Fatalf("a refused call acted: %+v %v", sessions.actions, sessions.closed)
	}
	f.h.BrowserOpen = nil
	f.invokeAs(t, browserInvocation(token, "t-1", "c-off", map[string]any{"action": "open", "url": "https://e.com"}), &caller)
	if got := resultText(t, f.inbox.messages[len(f.inbox.messages)-1]); !strings.HasPrefix(got, "gregale_browser: browser sessions are not on") {
		t.Fatalf("browsers off: %q", got)
	}
}

func actionEnd(id, session, call, kind string, seq int, exit *int, output string) agentstore.SandboxActionEnd {
	return agentstore.SandboxActionEnd{SandboxAction: agentstore.SandboxAction{ID: id, SessionID: session, Seq: seq, Kind: kind},
		AccountID: callbackAccount, Call: agentstore.SandboxTaskCall{EndpointID: "ep-1", ThreadID: "t-1", ToolCallID: call},
		ExitCode: exit, Output: []byte(output), SessionState: "ready"}
}

func TestBrowserActionEndsReachTheirThreadOnceAndFit(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	issued := f.now
	zero, one := 0, 1
	var elements []map[string]any
	for i := 1; i <= 150; i++ {
		elements = append(elements, map[string]any{"ref": i, "role": "link", "name": strings.Repeat("n", 40)})
	}
	page, _ := json.Marshal(map[string]any{"url": "https://e.com/", "title": "E", "status": 200, "elements": elements[:2], "text": "hello"})
	big, _ := json.Marshal(map[string]any{"url": "https://e.com/", "title": "Big", "status": 200, "elements": elements,
		"text": strings.Repeat("ü", 4000), "truncated": false})
	shot := actionEnd("a-6", "sbx-1", "call_6", "snapshot", 6, &zero, string(page))
	shot.Args.Screenshot, shot.ScreenshotBytes = true, 50_000
	unkept := actionEnd("a-7", "sbx-1", "call_7", "snapshot", 7, &zero, string(page))
	unkept.Args.Screenshot = true
	ended := actionEnd("a-4", "sbx-1", "call_4", "click", 4, nil, "")
	ended.SessionState, ended.OutcomeCode = "expired", "idle"
	sessions.ends = []agentstore.SandboxActionEnd{actionEnd("a-1", "sbx-1", "call_1", "navigate", 1, &zero, string(page)),
		actionEnd("a-2", "sbx-1", "call_2", "scroll", 2, &zero, string(big)),
		actionEnd("a-3", "sbx-1", "call_3", "click", 3, &one, "ref 9 is not on the page; take a snapshot\n"), ended, shot, unkept}
	for i := range sessions.ends {
		sessions.ends[i].Call.IssuedAt = issued
	}
	if settled, err := f.h.DeliverSandboxActions(context.Background()); err != nil || settled != 6 || len(f.inbox.messages) != 6 {
		t.Fatalf("deliver = %d, %v, inbox %d", settled, err, len(f.inbox.messages))
	}
	results := make([]map[string]any, 6)
	for i, m := range f.inbox.messages {
		if len(m.Data) > api.AgentCallbackPayloadMaxBytes {
			t.Fatalf("message %d is %d bytes", i, len(m.Data))
		}
		results[i] = runResult(t, m)
	}
	if r := results[0]; r["action"] != "open" || r["session_id"] != "sbx-1" || r["title"] != "E" || r["text"] != "hello" ||
		len(r["elements"].([]any)) != 2 || r["result_url"] != "https://api.example.test/v1/sandboxes/sbx-1/actions/1" ||
		f.inbox.messages[0].Metadata["message_id"] != "rap-tool-result-call_1" {
		t.Fatalf("an open %v", r)
	}
	if r := results[1]; r["action"] != "scroll" || r["truncated"] != true || r["more_elements"] != true || r["title"] != "Big" ||
		len(r["elements"].([]any)) == 0 || len(r["elements"].([]any)) > 40 {
		t.Fatalf("a large snapshot %v", r)
	}
	if r := results[2]; !strings.HasPrefix(r["error"].(string), "ref 9 is not on the page") || r["elements"] != nil {
		t.Fatalf("a failed click %v", r)
	}
	if r := results[3]; r["error"] != "the session ended before the action finished (idle)" {
		t.Fatalf("an action the session's end cut short %v", r)
	}
	if r := results[4]; r["screenshot_url"] != "https://api.example.test/v1/sandboxes/sbx-1/actions/6/screenshot" || r["screenshot_error"] != nil {
		t.Fatalf("a kept screenshot %v", r)
	}
	if r := results[5]; r["screenshot_url"] != nil || !strings.HasPrefix(r["screenshot_error"].(string), "the screenshot was not kept") {
		t.Fatalf("a screenshot that was not kept %v", r)
	}
	if r := results[0]; r["screenshot_url"] != nil || r["screenshot_error"] != nil {
		t.Fatalf("an action that asked no screenshot %v", r)
	}
	if settled, _ := f.h.DeliverSandboxActions(context.Background()); settled != 0 || len(f.inbox.messages) != 6 {
		t.Fatal("a delivered action was published again")
	}
	f.h.Inbox = failingInbox{f.inbox}
	sessions.ends = append(sessions.ends, actionEnd("a-5", "sbx-1", "call_5", "back", 5, &zero, string(page)))
	if _, err := f.h.DeliverSandboxActions(context.Background()); err == nil || sessions.delivered["a-5"] {
		t.Fatal("a failed publish was settled")
	}
}

// adr: 20261201180101 §2 — an action's downloads reach its tool result,
// fewer of them when they would not fit the inbox.
func TestBrowserActionResultsListDownloads(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	zero := 0
	one, _ := json.Marshal(map[string]any{"url": "https://e.com/", "title": "E", "status": 200,
		"downloads": []map[string]any{{"path": "downloads/invoice.pdf", "bytes": 400, "state": "completed"}}})
	var many []map[string]any
	for i := range 100 {
		many = append(many, map[string]any{"name": strings.Repeat("x", 180) + strconv.Itoa(i), "bytes": 1, "state": "canceled", "reason": "too_large"})
	}
	lots, _ := json.Marshal(map[string]any{"url": "https://e.com/", "title": "E", "status": 200, "downloads": many})
	sessions.ends = []agentstore.SandboxActionEnd{actionEnd("a-1", "sbx-1", "call_1", "click", 2, &zero, string(one)),
		actionEnd("a-2", "sbx-1", "call_2", "click", 3, &zero, string(lots))}
	for i := range sessions.ends {
		sessions.ends[i].Call.IssuedAt = f.now
	}
	if settled, err := f.h.DeliverSandboxActions(context.Background()); err != nil || settled != 2 {
		t.Fatalf("deliver = %d, %v", settled, err)
	}
	r := runResult(t, f.inbox.messages[0])
	if d, ok := r["downloads"].([]any); !ok || len(d) != 1 || d[0].(map[string]any)["path"] != "downloads/invoice.pdf" {
		t.Fatalf("downloads %v", r["downloads"])
	}
	if m := f.inbox.messages[1]; len(m.Data) > api.AgentCallbackPayloadMaxBytes {
		t.Fatalf("a result with many downloads is %d bytes", len(m.Data))
	}
	if d, _ := runResult(t, f.inbox.messages[1])["downloads"].([]any); len(d) == 0 || len(d) >= 100 {
		t.Fatalf("shortened downloads: %d", len(d))
	}
}

// adr: 20261202083459 §3 — an action whose page shows a CAPTCHA tells the
// model a person was asked to solve it, with no live link.
func TestBrowserActionResultsReportAChallenge(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	zero := 0
	out, _ := json.Marshal(map[string]any{"url": "https://shop.example/", "title": "Just a moment...", "status": 403,
		"challenge": map[string]any{"kind": "captcha", "provider": "cloudflare"}})
	sessions.ends = []agentstore.SandboxActionEnd{actionEnd("a-1", "sbx-1", "call_1", "navigate", 2, &zero, string(out))}
	sessions.ends[0].Call.IssuedAt = f.now
	if settled, err := f.h.DeliverSandboxActions(context.Background()); err != nil || settled != 1 {
		t.Fatalf("deliver = %d, %v", settled, err)
	}
	r := runResult(t, f.inbox.messages[0])
	if c, ok := r["challenge"].(map[string]any); !ok || c["provider"] != "cloudflare" {
		t.Fatalf("challenge %v", r["challenge"])
	}
	notice, _ := r["notice"].(string)
	if !strings.Contains(notice, "it needs a person in the live view") || strings.Contains(notice, "http") {
		t.Fatalf("notice %q", notice)
	}
}

// adr: 20261206083500 §4 — gregale_browser opens a session that keeps
// bodies, records a capture read's fields, and answers it with the read's
// JSON, fewer entries or a shorter body when it would not fit the inbox.
func TestBrowserCaptureReads(t *testing.T) {
	f, open, sessions := newBrowserFixture(t)
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	if code := f.invokeAs(t, browserInvocation(token, "t-1", "call_1", map[string]any{"action": "open", "url": "https://e.com/",
		"capture_bodies": true}), &caller); code != http.StatusOK || !open.captureBodies {
		t.Fatalf("open = %d, capture_bodies %v", code, open.captureBodies)
	}
	if code := f.invokeAs(t, browserInvocation(token, "t-1", "call_2", map[string]any{"action": "network", "session_id": "sbx-1",
		"limit": 20, "after": 3, "url_contains": "api/", "errors_only": true}), &caller); code != http.StatusOK {
		t.Fatalf("network = %d", code)
	}
	want := api.SandboxBrowserCapture{Limit: 20, After: 3, URLContains: "api/", ErrorsOnly: true}
	if len(sessions.actions) != 1 || sessions.actions[0].Kind != "network" || sessions.actions[0].Args.SandboxBrowserCapture != want {
		t.Fatalf("actions %+v", sessions.actions)
	}

	zero := 0
	small := `{"entries":[{"seq":4,"method":"GET","url":"https://e.com/api/x","status":500}],"next_after":4,"dropped":0,"pending":0}`
	var entries []map[string]any
	for i := 1; i <= 400; i++ {
		entries = append(entries, map[string]any{"seq": i, "method": "GET", "url": "https://e.com/" + strings.Repeat("p", 200)})
	}
	big, _ := json.Marshal(map[string]any{"entries": entries, "next_after": 400, "dropped": 0})
	body, _ := json.Marshal(map[string]any{"entry": 9, "mime_type": "application/octet-stream", "encoding": "base64",
		"body": strings.Repeat("QUJD", 60_000)})
	sessions.ends = []agentstore.SandboxActionEnd{actionEnd("a-2", "sbx-1", "call_2", "network", 2, &zero, small+"\n"),
		actionEnd("a-3", "sbx-1", "call_3", "network", 3, &zero, string(big)),
		actionEnd("a-4", "sbx-1", "call_4", "network_body", 4, &zero, string(body))}
	for i := range sessions.ends {
		sessions.ends[i].Call.IssuedAt = f.now
	}
	if settled, err := f.h.DeliverSandboxActions(context.Background()); err != nil || settled != 3 || len(f.inbox.messages) != 3 {
		t.Fatalf("deliver = %d, %v, inbox %d", settled, err, len(f.inbox.messages))
	}
	results := make([]map[string]any, 3)
	for i, m := range f.inbox.messages {
		if len(m.Data) > api.AgentCallbackPayloadMaxBytes {
			t.Fatalf("message %d is %d bytes", i, len(m.Data))
		}
		results[i] = runResult(t, m)
	}
	page, _ := results[0]["capture"].(map[string]any)
	if results[0]["action"] != "network" || page == nil || page["next_after"] != float64(4) || len(page["entries"].([]any)) != 1 {
		t.Fatalf("a network read %v", results[0])
	}
	page, _ = results[1]["capture"].(map[string]any)
	if page == nil || page["shortened"] != true {
		t.Fatalf("a large network read %v", results[1])
	}
	kept := page["entries"].([]any)
	if len(kept) == 0 || len(kept) >= 400 || page["next_after"] != kept[len(kept)-1].(map[string]any)["seq"] {
		t.Fatalf("a large read kept %d entries, next_after %v", len(kept), page["next_after"])
	}
	got, _ := results[2]["capture"].(map[string]any)
	if got == nil || got["truncated"] != true || len(got["body"].(string))%4 != 0 || len(got["body"].(string)) == 0 {
		t.Fatalf("a large body %v", results[2])
	}
}

// adr: 20261206152828 §2-§4 — gregale_browser opens a session with a dialog
// policy, records an action's answer, and passes on the dialogs an action
// saw; a tab left with a dialog open tells the model how to answer it.
func TestBrowserDialogs(t *testing.T) {
	f, open, sessions := newBrowserFixture(t)
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	if code := f.invokeAs(t, browserInvocation(token, "t-1", "call_1", map[string]any{"action": "open", "url": "https://e.com/",
		"dialogs": "leave"}), &caller); code != http.StatusOK || open.dialogs != "leave" {
		t.Fatalf("open = %d, dialogs %q", code, open.dialogs)
	}
	if code := f.invokeAs(t, browserInvocation(token, "t-1", "call_2", map[string]any{"action": "snapshot", "session_id": "sbx-1",
		"dialog": map[string]any{"accept": true, "text": "Ada"}}), &caller); code != http.StatusOK {
		t.Fatalf("snapshot = %d", code)
	}
	if len(sessions.actions) != 1 || sessions.actions[0].Args.Dialog == nil || *sessions.actions[0].Args.Dialog != (api.SandboxBrowserDialogAnswer{Accept: true, Text: "Ada"}) {
		t.Fatalf("actions %+v", sessions.actions)
	}
	zero := 0
	answered, _ := json.Marshal(map[string]any{"url": "https://e.com/", "title": "E", "status": 200,
		"dialogs": []map[string]any{{"type": "confirm", "message": "Delete?", "answer": "dismissed", "by": "policy", "tab": 1}}})
	blocked, _ := json.Marshal(map[string]any{"url": "https://e.com/", "title": "E", "elements": []any{},
		"dialog_open": map[string]any{"type": "prompt", "message": "Name?", "answer": "open", "tab": 1}})
	sessions.ends = []agentstore.SandboxActionEnd{actionEnd("a-2", "sbx-1", "call_2", "click", 2, &zero, string(answered)),
		actionEnd("a-3", "sbx-1", "call_3", "click", 3, &zero, string(blocked))}
	for i := range sessions.ends {
		sessions.ends[i].Call.IssuedAt = f.now
	}
	if settled, err := f.h.DeliverSandboxActions(context.Background()); err != nil || settled != 2 {
		t.Fatalf("deliver = %d, %v", settled, err)
	}
	r := runResult(t, f.inbox.messages[0])
	if d, ok := r["dialogs"].([]any); !ok || len(d) != 1 || d[0].(map[string]any)["message"] != "Delete?" || r["notice"] != nil {
		t.Fatalf("an answered dialog %v", r)
	}
	r = runResult(t, f.inbox.messages[1])
	if o, ok := r["dialog_open"].(map[string]any); !ok || o["message"] != "Name?" {
		t.Fatalf("an open dialog %v", r)
	}
	if notice, _ := r["notice"].(string); !strings.Contains(notice, "Answer it with dialog") {
		t.Fatalf("notice %q", notice)
	}
}

// adr: 20261206083500 amendment 1 — capture reads count apart from actions:
// a session that ran its actions still reads its capture, and one that ran
// its capture reads still acts.
func TestBrowserCaptureReadsHaveTheirOwnCap(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	limit := api.SandboxBrowserCaptureReadsMax[api.PlanPro.PlanIndex()]
	sessions.threads["sbx-reads"] = agentstore.SandboxThread{State: "ready", EndpointID: "ep-1", ThreadID: "t-1", Actions: 1, CaptureReads: limit}
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	if code := f.invokeAs(t, browserInvocation(token, "t-1", "c1", map[string]any{"action": "console", "session_id": "sbx-full"}), &caller); code != http.StatusOK ||
		len(sessions.actions) != 1 || len(f.inbox.messages) != 0 {
		t.Fatalf("a read on a session that ran its actions = %d, actions %d, inbox %d", code, len(sessions.actions), len(f.inbox.messages))
	}
	f.invokeAs(t, browserInvocation(token, "t-1", "c2", map[string]any{"action": "network", "session_id": "sbx-reads"}), &caller)
	want := fmt.Sprintf("gregale_browser: the session ran its %d capture reads", limit)
	if len(f.inbox.messages) != 1 || !strings.HasPrefix(resultText(t, f.inbox.messages[0]), want) {
		t.Fatalf("a read past its cap: inbox %d", len(f.inbox.messages))
	}
	if f.invokeAs(t, browserInvocation(token, "t-1", "c3", map[string]any{"action": "snapshot", "session_id": "sbx-reads"}), &caller); len(sessions.actions) != 2 {
		t.Fatalf("an action on a session that ran its capture reads was refused: %+v", sessions.actions)
	}
}

// adr: 20261206083500 amendment 1 — a capture read too large to return
// even cut down says so, instead of answering nothing.
func TestBrowserCaptureTooLargeSaysSo(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	zero := 0
	huge, _ := json.Marshal(map[string]any{"entries": []map[string]any{{"seq": 1, "url": "https://e.com/" + strings.Repeat("u", 300_000)}},
		"next_after": 1})
	end := actionEnd("a-9", "sbx-1", "call_9", "network", 9, &zero, string(huge))
	end.Call.IssuedAt = f.now
	sessions.ends = []agentstore.SandboxActionEnd{end}
	if settled, err := f.h.DeliverSandboxActions(context.Background()); err != nil || settled != 1 || len(f.inbox.messages) != 1 {
		t.Fatalf("deliver = %d, %v", settled, err)
	}
	r := runResult(t, f.inbox.messages[0])
	if r["capture"] != nil || !strings.Contains(fmt.Sprint(r["error"]), "too large for one message") || r["result_url"] == nil {
		t.Fatalf("a capture too large to return %v", r)
	}
}
