package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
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

// lostOpenAdmitter loses the answer to the first admission, as a dropped
// connection does after apid admitted the session.
type lostOpenAdmitter struct {
	mu   sync.Mutex
	got  []api.AgentRunToolCallRequest
	done chan struct{}
}

func (f *lostOpenAdmitter) AdmitRunToolCall(_ context.Context, req api.AgentRunToolCallRequest) (api.AgentRunToolCall, *api.Problem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, req)
	switch len(f.got) {
	case 1:
		return api.AgentRunToolCall{}, nil, errors.New("connection reset")
	case 2:
		return api.AgentRunToolCall{SandboxID: "sb-lost", ActionSeq: 1, Existing: true}, nil, nil
	}
	close(f.done)
	return api.AgentRunToolCall{SandboxID: "sb-lost", Result: `{"closed":true}`}, nil, nil
}

// An open apid admitted but whose answer the gateway lost must not keep one
// of the run's session slots: the gateway asks again with the same call ID
// to learn the session, and closes it.
func TestAgentSessionCallReleasesALostOpen(t *testing.T) {
	admit := &lostOpenAdmitter{done: make(chan struct{})}
	tool := &AgentToolBrowser{On: true, Apid: admit, Actions: &fakeActions{}, Poll: time.Millisecond}
	if _, _, err := tool.Call(context.Background(), browseTestRun, json.RawMessage(`{"action":"open","url":"https://x.example/"}`)); err == nil {
		t.Fatal("a lost admission answered as if it had worked")
	}
	select {
	case <-admit.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the lost session was never closed")
	}
	admit.mu.Lock()
	defer admit.mu.Unlock()
	if len(admit.got) != 3 || admit.got[1].CallID != admit.got[0].CallID || admit.got[2].CallID == admit.got[0].CallID {
		t.Fatalf("release sent %d requests with call IDs out of order", len(admit.got))
	}
	var args map[string]string
	if err := json.Unmarshal(admit.got[2].Arguments, &args); err != nil || args["action"] != "close" || args["session_id"] != "sb-lost" {
		t.Fatalf("the release sent %s", admit.got[2].Arguments)
	}
}

// Only an open leaves a session behind; a lost action is not followed up.
func TestAgentSessionCallFollowsUpOnlyOpens(t *testing.T) {
	if agentSessionOpens(json.RawMessage(`{"action":"click","session_id":"sb-1"}`)) || agentSessionOpens(json.RawMessage(`nope`)) ||
		!agentSessionOpens(json.RawMessage(`{"action":"open","url":"https://x.example/"}`)) {
		t.Fatal("agentSessionOpens misreads the action")
	}
}
