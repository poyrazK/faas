package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// A 404 that says what was not found is apid's refusal of the call, even
// while the run is live; only a bare 404 is checked against the run.
func TestApidAgentToolsPassesANamedNotFoundToTheAgent(t *testing.T) {
	client, got := apidStub(t, answer(http.StatusNotFound,
		`{"title":"Not found","status":404,"code":"sandbox_template_not_found","detail":"the account has no sandbox template \"py\""}`))
	client.RunLive = func(context.Context, api.AgentRunToolCaller) (bool, error) {
		t.Error("a refusal with a detail asked whether the run is live")
		return true, nil
	}
	_, problem, err := client.AdmitRunToolCall(context.Background(), apidTestCall)
	if err != nil || problem == nil || problem.Status != http.StatusNotFound || problem.Detail == "" {
		t.Fatalf("admit = %+v, %v; want apid's refusal", problem, err)
	}
	if len(*got) != 1 {
		t.Fatalf("a refusal was asked for %d times", len(*got))
	}
}

// A tool switched off in apid is a refusal the agent reads, not a fault
// the gateway retries and reports as "try again later".
func TestApidAgentToolsDoesNotRetryASwitchedOffTool(t *testing.T) {
	client, got := apidStub(t, answer(http.StatusNotImplemented,
		`{"title":"Tool not enabled","status":501,"code":"not_implemented","detail":"sandbox sessions are not on for this control plane yet"}`))
	_, problem, err := client.AdmitRunToolCall(context.Background(), apidTestCall)
	if err != nil || problem == nil || problem.Status != http.StatusNotImplemented ||
		problemText(problem) != "Tool not enabled: sandbox sessions are not on for this control plane yet" {
		t.Fatalf("admit = %+v, %v; want the refusal", problem, err)
	}
	if len(*got) != 1 {
		t.Fatalf("a switched-off tool was asked for %d times", len(*got))
	}
}

// lostOpenAdmitter fails every admission but a close, as apid does when
// the open's answer is lost.
type lostOpenAdmitter struct {
	mu     sync.Mutex
	got    []api.AgentRunToolCallRequest
	closed chan string
}

func (f *lostOpenAdmitter) AdmitRunToolCall(_ context.Context, req api.AgentRunToolCallRequest) (api.AgentRunToolCall, *api.Problem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, req)
	var args map[string]string
	_ = json.Unmarshal(req.Arguments, &args)
	if args["action"] == "close" {
		f.closed <- args["session_id"]
		return api.AgentRunToolCall{SandboxID: args["session_id"], Result: `{"closed":true}`}, nil, nil
	}
	return api.AgentRunToolCall{}, nil, errors.New("connection reset")
}

// lostOpenActions finds the session apid linked to a call, if it linked one.
type lostOpenActions struct {
	fakeActions
	linked map[string]string
}

func (f *lostOpenActions) RunSessionOfCall(_ context.Context, _ AgentRunIdentity, callID string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id, ok := f.linked[callID]
	return id, ok, nil
}

// An open apid admitted but whose answer the gateway lost must not keep one
// of the run's session slots: the gateway finds the session apid linked to
// the call, and closes it. It never asks apid to admit the open again.
func TestAgentSessionCallReleasesALostOpen(t *testing.T) {
	admit := &lostOpenAdmitter{closed: make(chan string, 1)}
	actions := &lostOpenActions{linked: map[string]string{}}
	tool := &AgentToolBrowser{On: true, Apid: admit, Actions: actions, Poll: time.Millisecond}
	go func() {
		// apid commits the session a little after the gateway gave up.
		for {
			admit.mu.Lock()
			n := len(admit.got)
			var callID string
			if n > 0 {
				callID = admit.got[0].CallID
			}
			admit.mu.Unlock()
			if callID != "" {
				actions.mu.Lock()
				actions.linked[callID] = "sb-lost"
				actions.mu.Unlock()
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	if _, _, err := tool.Call(context.Background(), browseTestRun, json.RawMessage(`{"action":"open","url":"https://x.example/"}`)); err == nil {
		t.Fatal("a lost admission answered as if it had worked")
	}
	select {
	case id := <-admit.closed:
		if id != "sb-lost" {
			t.Fatalf("closed %q, want the linked session", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the lost session was never closed")
	}
	admit.mu.Lock()
	defer admit.mu.Unlock()
	for _, req := range admit.got[1:] {
		if !strings.Contains(string(req.Arguments), `"close"`) {
			t.Fatalf("the release asked apid to admit %s", req.Arguments)
		}
	}
}

// When apid never linked a session to the call (the request never reached
// it), the release closes nothing and opens nothing.
func TestAgentSessionCallLeavesAnUnadmittedOpenAlone(t *testing.T) {
	admit := &lostOpenAdmitter{closed: make(chan string, 1)}
	tool := &AgentToolBrowser{On: true, Apid: admit, Actions: &lostOpenActions{linked: map[string]string{}}, Poll: 10 * time.Millisecond}
	if _, _, err := tool.Call(context.Background(), browseTestRun, json.RawMessage(`{"action":"open","url":"https://x.example/"}`)); err == nil {
		t.Fatal("a failed admission answered as if it had worked")
	}
	select {
	case id := <-admit.closed:
		t.Fatalf("closed %q although apid admitted nothing", id)
	case <-time.After(50 * time.Millisecond):
	}
	admit.mu.Lock()
	defer admit.mu.Unlock()
	if len(admit.got) != 1 {
		t.Fatalf("apid was asked %d times; the release must not admit the open again", len(admit.got))
	}
}

// Only an open leaves a session behind; a lost action is not followed up.
func TestAgentSessionCallFollowsUpOnlyOpens(t *testing.T) {
	if agentSessionOpens(json.RawMessage(`{"action":"click","session_id":"sb-1"}`)) || agentSessionOpens(json.RawMessage(`nope`)) ||
		!agentSessionOpens(json.RawMessage(`{"action":"open","url":"https://x.example/"}`)) {
		t.Fatal("agentSessionOpens misreads the action")
	}
}

// A call the gateway let through on the seller's approval tells apid which
// approval, so apid can check it again.
func TestAgentToolCallCarriesItsApproval(t *testing.T) {
	admit := &fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1", Result: `{"closed":true}`}}
	tool := &AgentToolBrowser{On: true, Apid: admit, Actions: &fakeActions{}, Poll: time.Millisecond}
	ctx := withRunToolApproval(context.Background(), "55555555-5555-5555-5555-555555555555")
	if _, _, err := tool.Call(ctx, browseTestRun, json.RawMessage(`{"action":"close","session_id":"sb-1"}`)); err != nil {
		t.Fatal(err)
	}
	if len(admit.got) != 1 || admit.got[0].ApprovalID != "55555555-5555-5555-5555-555555555555" {
		t.Fatalf("apid was sent %+v", admit.got)
	}
	if runToolApproval(context.Background()) != "" || withRunToolApproval(context.Background(), "") != context.Background() {
		t.Fatal("a call without an approval carries one")
	}
}
