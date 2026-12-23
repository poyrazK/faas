package outbound

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

var apidTestCall = api.AgentRunToolCallRequest{Tool: "gregale_browse", CallID: "call-1", Arguments: json.RawMessage(`{"url":"https://example.com/"}`),
	Run: api.AgentRunToolCaller{AccountID: "acct-1", RunID: "run-1", LeaseToken: browseTestLease, AgentID: "agent-1", AgentVersion: 3}}

// apidStub answers api.AgentRunToolCallsPath with each answer in turn, the
// last one for every later request, and keeps what it was sent.
func apidStub(t *testing.T, answers ...func(http.ResponseWriter)) (*ApidAgentTools, *[]api.AgentRunToolCallRequest) {
	t.Helper()
	var n atomic.Int32
	var got []api.AgentRunToolCallRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != api.AgentRunToolCallsPath {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		var req api.AgentRunToolCallRequest
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("body: %v", err)
		}
		got = append(got, req)
		i := min(int(n.Add(1)), len(answers)) - 1
		answers[i](w)
	}))
	t.Cleanup(srv.Close)
	client, err := NewApidAgentTools(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return client, &got
}

func answer(status int, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// adr: 20261027090016 amendment 4, owner decision 2 — the gateway reaches
// apid over HTTP with the run's lease; a retry carries the same call ID.
func TestApidAgentToolsAdmits(t *testing.T) {
	// apid registers the route as a literal, which its route inventory
	// reads; this pins the client's path to it.
	if api.AgentRunToolCallsPath != "/v1/agent-tools/run-calls" {
		t.Fatalf("the client calls %q, which apid does not serve", api.AgentRunToolCallsPath)
	}
	client, got := apidStub(t, answer(http.StatusOK, `{"sandbox_id":"sb-1","existing":true}`))
	call, problem, err := client.AdmitRunToolCall(context.Background(), apidTestCall)
	if err != nil || problem != nil || call.SandboxID != "sb-1" || !call.Existing {
		t.Fatalf("admit = %+v, %+v, %v", call, problem, err)
	}
	if len(*got) != 1 || (*got)[0].Run != apidTestCall.Run || (*got)[0].CallID != "call-1" || (*got)[0].Tool != "gregale_browse" ||
		string((*got)[0].Arguments) != string(apidTestCall.Arguments) {
		t.Fatalf("apid received %+v", *got)
	}
}

func TestApidAgentToolsRefusals(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		wantStatus int
		wantText   string
	}{
		{"denied by policy", http.StatusForbidden, `{"title":"Tool denied","status":403,"code":"agent_tool_denied","detail":"the run's agent version does not allow gregale_browse"}`,
			http.StatusForbidden, "Tool denied: the run's agent version does not allow gregale_browse"},
		{"a limit", http.StatusTooManyRequests, `{"title":"Plan limit reached","status":429,"detail":"AgentRunQueuedPerAccount is 10"}`,
			http.StatusTooManyRequests, "Plan limit reached: AgentRunQueuedPerAccount is 10"},
		{"the run is over", http.StatusNotFound, "404 page not found\n", http.StatusNotFound,
			"Run not running: this agent run is no longer running under its lease"},
		{"an answer that is no problem", http.StatusBadRequest, "nope", http.StatusBadRequest, "Bad Request"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client, got := apidStub(t, answer(tc.status, tc.body))
			call, problem, err := client.AdmitRunToolCall(context.Background(), apidTestCall)
			if err != nil || problem == nil || call.SandboxID != "" {
				t.Fatalf("admit = %+v, %+v, %v", call, problem, err)
			}
			if problem.Status != tc.wantStatus || problemText(problem) != tc.wantText {
				t.Fatalf("problem = %d %q, want %d %q", problem.Status, problemText(problem), tc.wantStatus, tc.wantText)
			}
			if len(*got) != 1 {
				t.Fatalf("a final answer was asked for %d times", len(*got))
			}
		})
	}
}

// apid answers an ended run like an unknown route, which is also what an
// apid without the route answers. The run's own state tells them apart: a
// 404 for a run that is still running is the gateway's fault, tried once.
func TestApidAgentToolsTellsAnEndedRunFromAMissingRoute(t *testing.T) {
	for name, tc := range map[string]struct {
		live    bool
		readErr error
		ended   bool
	}{"the run ended": {ended: true}, "apid has no route": {live: true}, "the run cannot be read": {readErr: io.ErrUnexpectedEOF}} {
		t.Run(name, func(t *testing.T) {
			client, got := apidStub(t, answer(http.StatusNotFound, "404 page not found\n"))
			var asked []api.AgentRunToolCaller
			client.RunLive = func(_ context.Context, run api.AgentRunToolCaller) (bool, error) {
				asked = append(asked, run)
				return tc.live, tc.readErr
			}
			_, problem, err := client.AdmitRunToolCall(context.Background(), apidTestCall)
			if tc.ended != (err == nil && problem != nil && problem.Status == http.StatusNotFound) || !tc.ended && (err == nil || problem != nil) {
				t.Fatalf("admit = %+v, %v", problem, err)
			}
			if tc.live && len(*got) != 1 {
				t.Fatalf("a missing route was asked for %d times", len(*got))
			}
			if len(asked) == 0 || asked[0] != apidTestCall.Run {
				t.Fatalf("the run was checked as %+v", asked)
			}
		})
	}
}

func TestApidAgentToolsRetriesWithTheSameCall(t *testing.T) {
	client, got := apidStub(t, answer(http.StatusServiceUnavailable, `{"title":"Unavailable"}`), answer(http.StatusOK, `{"sandbox_id":"sb-1"}`))
	call, problem, err := client.AdmitRunToolCall(context.Background(), apidTestCall)
	if err != nil || problem != nil || call.SandboxID != "sb-1" {
		t.Fatalf("admit = %+v, %+v, %v", call, problem, err)
	}
	if len(*got) != 2 || (*got)[0].CallID != (*got)[1].CallID {
		t.Fatalf("the retry: %+v", *got)
	}

	client, got = apidStub(t, answer(http.StatusInternalServerError, ``))
	_, problem, err = client.AdmitRunToolCall(context.Background(), apidTestCall)
	if err == nil || problem != nil || len(*got) != apidAgentToolAttempts {
		t.Fatalf("a failing apid: %+v, %v after %d tries", problem, err, len(*got))
	}
	if strings.Contains(err.Error(), browseTestLease) {
		t.Fatal("the error carries the run's lease")
	}

	client, _ = apidStub(t, answer(http.StatusOK, `{}`))
	if _, _, err := client.AdmitRunToolCall(context.Background(), apidTestCall); err == nil {
		t.Fatal("an admission that names no session was accepted")
	}
}

func TestApidAgentToolsStopsWithTheCall(t *testing.T) {
	client, got := apidStub(t, answer(http.StatusBadGateway, ``))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := client.AdmitRunToolCall(ctx, apidTestCall); err == nil || len(*got) > 1 {
		t.Fatalf("a cancelled call: %v after %d tries", err, len(*got))
	}
}

// The request carries the run's lease, so it goes to loopback or over TLS.
func TestApidAgentToolsBaseURL(t *testing.T) {
	for base, ok := range map[string]bool{
		"http://127.0.0.1:8081":      true,
		"http://127.0.0.1:8081/":     true,
		"http://[::1]:8081":          true,
		"https://apid.internal:8443": true,
		"http://10.0.0.5:8081":       false,
		"http://apid.internal:8081":  false,
		"http://localhost:8081":      false,
		"http://127.0.0.1:8081/v1":   false,
		"http://user@127.0.0.1:8081": false,
		"unix:///run/faas/apid.sock": false,
		"127.0.0.1:8081":             false,
		"":                           false,
	} {
		if _, err := NewApidAgentTools(base); (err == nil) != ok {
			t.Errorf("%q: err = %v, want accepted %v", base, err, ok)
		}
	}
}
