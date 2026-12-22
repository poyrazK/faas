package agents_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	runCallAccount = "11111111-1111-1111-1111-111111111111"
	runCallRun     = "22222222-2222-2222-2222-222222222222"
	runCallLease   = "33333333-3333-3333-3333-333333333333"
	runCallAgent   = "44444444-4444-4444-4444-444444444444"
	// runCallApproval is an approval the seller gave for runCallBody's call.
	runCallApproval = "55555555-5555-5555-5555-555555555555"
)

// runCallArgsSum is the hex SHA-256 of runCallBody's arguments.
var runCallArgsSum = func() string {
	sum := sha256.Sum256([]byte(`{"url":"https://example.com/","max_chars":500}`))
	return hex.EncodeToString(sum[:])
}()

// fakeRunCalls is the run store: the policy of the one run that is running
// under runCallLease.
type fakeRunCalls struct {
	policy *api.AgentCapabilityPolicy
	err    error
	asked  []agentstore.RunCaller
	// sessions are the sessions the run opened, with the tool of each.
	sessions map[string]string
	// approved are the approval IDs the seller approved, each with the
	// tool and the arguments' sum it was asked for.
	approved map[string][2]string
	tainted  bool
}

func (f *fakeRunCalls) RunTainted(context.Context, string, string) (bool, error) {
	return f.tainted, nil
}

func (f *fakeRunCalls) RunToolCallApproved(_ context.Context, accountID, runID, approvalID, tool string, sums []string) (bool, error) {
	got, ok := f.approved[approvalID]
	if !ok || accountID != runCallAccount || runID != runCallRun || got[0] != tool {
		return false, nil
	}
	for _, sum := range sums {
		if sum == got[1] {
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeRunCalls) RunSandboxSessionTool(_ context.Context, accountID, runID, sandboxID string) (string, error) {
	tool, ok := f.sessions[sandboxID]
	if !ok || accountID != runCallAccount || runID != runCallRun {
		return "", agentstore.ErrNotFound
	}
	return tool, nil
}

func (f *fakeRunCalls) RunCapabilityPolicy(_ context.Context, run agentstore.RunCaller) (*api.AgentCapabilityPolicy, bool, error) {
	f.asked = append(f.asked, run)
	if f.err != nil {
		return nil, false, f.err
	}
	want := agentstore.RunCaller{AccountID: runCallAccount, RunID: runCallRun, LeaseToken: runCallLease, AgentID: runCallAgent, AgentVersion: 3}
	return f.policy, run == want, nil
}

// runCallFixture is a handler whose run may call gregale_browse.
type runCallFixture struct {
	h        *agents.Handler
	runs     *fakeRunCalls
	admitted []agentstore.RunToolCall
	urls     []string
	audits   []map[string]any
	// existing and problem are what the browse admitter answers.
	existing bool
	problem  *api.Problem
}

func newRunCallFixture() *runCallFixture {
	f := &runCallFixture{runs: &fakeRunCalls{policy: &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{
		{Name: "gregale_browse", Mode: api.AgentCapabilityAllow}}}}}
	f.h = &agents.Handler{
		RunCalls: f.runs,
		RunAccount: func(_ context.Context, id string) (state.Account, bool) {
			return state.Account{ID: id, Plan: api.PlanPro}, true
		},
		RunBrowse: func(_ context.Context, _ state.Account, url string, _ int, call agentstore.RunToolCall) (agentstore.Sandbox, bool, *api.Problem) {
			if f.problem != nil {
				return agentstore.Sandbox{}, false, f.problem
			}
			f.admitted, f.urls = append(f.admitted, call), append(f.urls, url)
			return agentstore.Sandbox{ID: "sb-1"}, f.existing, nil
		},
		Audit: func(_ context.Context, _, _ string, fields map[string]any) { f.audits = append(f.audits, fields) },
	}
	return f
}

func runCallBody(edit func(*api.AgentRunToolCallRequest)) []byte {
	req := api.AgentRunToolCallRequest{
		Run:  api.AgentRunToolCaller{AccountID: runCallAccount, RunID: runCallRun, LeaseToken: runCallLease, AgentID: runCallAgent, AgentVersion: 3},
		Tool: "gregale_browse", CallID: "call-1", Arguments: json.RawMessage(`{"url":"https://example.com/","max_chars":500}`)}
	if edit != nil {
		edit(&req)
	}
	body, _ := json.Marshal(req)
	return body
}

func (f *runCallFixture) post(body []byte) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	f.h.RunCall(w, httptest.NewRequest(http.MethodPost, "/v1/agent-tools/run-calls", bytes.NewReader(body)))
	return w
}

// A running run whose policy lists gregale_browse admits a browse task
// linked to the run and the call.
func TestRunCallAdmitsBrowse(t *testing.T) {
	for _, mode := range []string{api.AgentCapabilityAllow, api.AgentCapabilityApprove} {
		f := newRunCallFixture()
		f.runs.policy.Tools[0].Mode = mode
		f.runs.approved = map[string][2]string{runCallApproval: {"gregale_browse", runCallArgsSum}}
		w := f.post(runCallBody(func(req *api.AgentRunToolCallRequest) { req.ApprovalID = runCallApproval }))
		var got api.AgentRunToolCall
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK || got.SandboxID != "sb-1" || got.Existing {
			t.Fatalf("mode %s: %d %s", mode, w.Code, w.Body)
		}
		want := agentstore.RunToolCall{Run: agentstore.RunCaller{AccountID: runCallAccount, RunID: runCallRun, LeaseToken: runCallLease,
			AgentID: runCallAgent, AgentVersion: 3}, CallID: "call-1", Tool: "gregale_browse"}
		if len(f.admitted) != 1 || f.admitted[0] != want || f.urls[0] != "https://example.com/" {
			t.Fatalf("mode %s: admitted %+v for %v", mode, f.admitted, f.urls)
		}
		if len(f.audits) != 1 || f.audits[0]["run_id"] != runCallRun || f.audits[0]["sandbox_id"] != "sb-1" {
			t.Fatalf("mode %s: audits %+v", mode, f.audits)
		}
	}
}

// A retried call answers the session its first attempt admitted, and is
// not audited again.
func TestRunCallRetryFindsItsSession(t *testing.T) {
	f := newRunCallFixture()
	f.existing = true
	w := f.post(runCallBody(nil))
	var got api.AgentRunToolCall
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK || got.SandboxID != "sb-1" || !got.Existing {
		t.Fatalf("retry = %d %s", w.Code, w.Body)
	}
	if len(f.audits) != 0 {
		t.Fatalf("a retried call was audited: %+v", f.audits)
	}
}

// The lease is internal capability material: neither the answer nor the
// audit record carries it.
func TestRunCallNeverEchoesTheLease(t *testing.T) {
	f := newRunCallFixture()
	w := f.post(runCallBody(nil))
	audit, _ := json.Marshal(f.audits)
	if strings.Contains(w.Body.String(), runCallLease) || strings.Contains(string(audit), runCallLease) {
		t.Fatalf("the lease token leaked: %s / %s", w.Body, audit)
	}
	f.problem = api.ErrAgentLimit(api.PlanPro, "AgentRunConcurrentPerAccount", 5, 5)
	if w := f.post(runCallBody(nil)); strings.Contains(w.Body.String(), runCallLease) {
		t.Fatalf("a refusal carries the lease token: %s", w.Body)
	}
}

// Any caller that does not hold a running run's lease, and any account
// without the agents capability, is refused like an unknown route, and
// nothing is admitted.
func TestRunCallRefusesOtherCallers(t *testing.T) {
	other := "55555555-5555-5555-5555-555555555555"
	cases := map[string]func(*api.AgentRunToolCallRequest){
		"another lease":   func(r *api.AgentRunToolCallRequest) { r.Run.LeaseToken = other },
		"no lease":        func(r *api.AgentRunToolCallRequest) { r.Run.LeaseToken = "" },
		"another run":     func(r *api.AgentRunToolCallRequest) { r.Run.RunID = other },
		"another account": func(r *api.AgentRunToolCallRequest) { r.Run.AccountID = other },
		"another agent":   func(r *api.AgentRunToolCallRequest) { r.Run.AgentID = other },
		"another version": func(r *api.AgentRunToolCallRequest) { r.Run.AgentVersion = 4 },
		"a tenant":        func(r *api.AgentRunToolCallRequest) { r.Run.TenantID = other },
	}
	for name, edit := range cases {
		f := newRunCallFixture()
		if w := f.post(runCallBody(edit)); w.Code != http.StatusNotFound || len(f.admitted) != 0 {
			t.Errorf("%s: %d %s, admitted %d", name, w.Code, w.Body, len(f.admitted))
		}
	}
	f := newRunCallFixture()
	f.h.RunAccount = func(context.Context, string) (state.Account, bool) { return state.Account{}, false }
	if w := f.post(runCallBody(nil)); w.Code != http.StatusNotFound || len(f.admitted) != 0 {
		t.Fatalf("an account without the agents capability: %d %s", w.Code, w.Body)
	}
}

// The catalog and the run's policy decide what a run may call: only a
// call-class tool the route admits, and only when the policy lists it.
func TestRunCallRefusals(t *testing.T) {
	policy := func(tools ...api.AgentCapabilityTool) *api.AgentCapabilityPolicy {
		return &api.AgentCapabilityPolicy{Tools: tools}
	}
	cases := []struct {
		name   string
		policy *api.AgentCapabilityPolicy
		edit   func(*api.AgentRunToolCallRequest)
		status int
		code   string
	}{
		{"a wait tool", nil, func(r *api.AgentRunToolCallRequest) { r.Tool = "gregale_sleep" }, http.StatusBadRequest, api.CodeValidation},
		{"a spawn tool", nil, func(r *api.AgentRunToolCallRequest) { r.Tool = "gregale_run" }, http.StatusBadRequest, api.CodeValidation},
		{"a tool the policy lists, when the call names another", policy(api.AgentCapabilityTool{Name: "gregale_browse", Mode: api.AgentCapabilityAllow}),
			func(r *api.AgentRunToolCallRequest) {
				r.Tool, r.Arguments = "gregale_browser", json.RawMessage(`{"action":"open","url":"https://example.com/"}`)
			}, http.StatusForbidden, api.CodeAgentToolDenied},
		{"an unknown tool", nil, func(r *api.AgentRunToolCallRequest) { r.Tool = "web_fetch" }, http.StatusBadRequest, api.CodeValidation},
		{"no policy", nil, nil, http.StatusForbidden, api.CodeAgentToolDenied},
		{"a policy that does not name the tool", policy(api.AgentCapabilityTool{Name: "web_fetch", Mode: api.AgentCapabilityAllow}), nil,
			http.StatusForbidden, api.CodeAgentToolDenied},
		{"a policy that denies the tool", policy(api.AgentCapabilityTool{Name: "gregale_browse", Mode: api.AgentCapabilityDeny}), nil,
			http.StatusForbidden, api.CodeAgentToolDenied},
		{"no call ID", policy(api.AgentCapabilityTool{Name: "gregale_browse", Mode: api.AgentCapabilityAllow}),
			func(r *api.AgentRunToolCallRequest) { r.CallID = "" }, http.StatusBadRequest, api.CodeValidation},
		{"a call ID past the limit", policy(api.AgentCapabilityTool{Name: "gregale_browse", Mode: api.AgentCapabilityAllow}),
			func(r *api.AgentRunToolCallRequest) { r.CallID = strings.Repeat("c", api.AgentRunToolCallIDMaxBytes+1) },
			http.StatusBadRequest, api.CodeValidation},
		{"no url", policy(api.AgentCapabilityTool{Name: "gregale_browse", Mode: api.AgentCapabilityAllow}),
			func(r *api.AgentRunToolCallRequest) { r.Arguments = json.RawMessage(`{}`) }, http.StatusBadRequest, api.CodeValidation},
		{"an unknown argument", policy(api.AgentCapabilityTool{Name: "gregale_browse", Mode: api.AgentCapabilityAllow}),
			func(r *api.AgentRunToolCallRequest) {
				r.Arguments = json.RawMessage(`{"url":"https://example.com/","session_id":"sb-9"}`)
			},
			http.StatusBadRequest, api.CodeValidation},
	}
	for _, c := range cases {
		f := newRunCallFixture()
		f.runs.policy = c.policy
		w := f.post(runCallBody(c.edit))
		if w.Code != c.status || problemCode(t, w) != c.code || len(f.admitted) != 0 {
			t.Errorf("%s: %d %s, admitted %d; want %d %s", c.name, w.Code, w.Body, len(f.admitted), c.status, c.code)
		}
	}
}

// A refusal of the admission, such as a plan limit, is the route's answer;
// a body that is not a call is a validation error; a store failure is a 5xx
// the gateway retries; a control plane without the stores answers
// capacity_unavailable.
func TestRunCallFailures(t *testing.T) {
	f := newRunCallFixture()
	f.problem = api.ErrAgentLimit(api.PlanPro, "AgentRunConcurrentPerAccount", 5, 5)
	if w := f.post(runCallBody(nil)); w.Code != f.problem.Status || problemCode(t, w) != api.CodeAgentLimit {
		t.Fatalf("a plan limit: %d %s", w.Code, w.Body)
	}
	f = newRunCallFixture()
	for name, body := range map[string][]byte{"not JSON": []byte("{"), "an unknown field": []byte(`{"run":{},"thread":"t"}`),
		"too large": runCallBody(func(r *api.AgentRunToolCallRequest) { r.CallID = strings.Repeat("c", 9<<10) })} {
		if w := f.post(body); w.Code != http.StatusBadRequest || len(f.runs.asked) != 0 {
			t.Errorf("%s: %d %s, asked the store %d times", name, w.Code, w.Body, len(f.runs.asked))
		}
	}
	f = newRunCallFixture()
	f.runs.err = errors.New("connection refused")
	if w := f.post(runCallBody(nil)); w.Code < http.StatusInternalServerError || strings.Contains(w.Body.String(), "connection refused") ||
		len(f.admitted) != 0 {
		t.Fatalf("a store failure: %d %s", w.Code, w.Body)
	}
	f = newRunCallFixture()
	f.h.RunBrowse = nil
	if w := f.post(runCallBody(nil)); w.Code != http.StatusNotImplemented {
		t.Fatalf("without a browse admitter: %d %s", w.Code, w.Body)
	}
	f = newRunCallFixture()
	f.h.RunCalls = nil
	if w := f.post(runCallBody(nil)); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("without a run store: %d %s", w.Code, w.Body)
	}
}

// adr: 20261027090016 amendments 2 and 4 — apid admits a call to a tool the
// version sets to approve only with the seller's approval of that call, so a
// caller holding the run's lease cannot skip the hold at the gateway.
func TestRunCallRequiresTheSellersApproval(t *testing.T) {
	other := sha256.Sum256([]byte(`{"url":"https://elsewhere.example/"}`))
	for name, tc := range map[string]struct {
		approvalID string
		approved   map[string][2]string
	}{
		"no approval":                 {},
		"an unknown approval":         {approvalID: runCallApproval},
		"an approval of another tool": {approvalID: runCallApproval, approved: map[string][2]string{runCallApproval: {"gregale_sandbox", runCallArgsSum}}},
		"an approval of other arguments": {approvalID: runCallApproval,
			approved: map[string][2]string{runCallApproval: {"gregale_browse", hex.EncodeToString(other[:])}}},
		"an ID that is no UUID": {approvalID: "nope"},
	} {
		f := newRunCallFixture()
		f.runs.policy.Tools[0].Mode = api.AgentCapabilityApprove
		f.runs.approved = tc.approved
		w := f.post(runCallBody(func(req *api.AgentRunToolCallRequest) { req.ApprovalID = tc.approvalID }))
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), api.CodeAgentToolDenied) || len(f.admitted) != 0 {
			t.Errorf("%s: %d %s, admitted %d", name, w.Code, w.Body, len(f.admitted))
		}
	}
}
