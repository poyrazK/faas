package agentcontexts_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentcontexts"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestHandlerSuites(t *testing.T) {
	st, _ := openStoreWithPool(t)
	h := &agentcontexts.Handler{Store: st}
	srv := server(t, h)
	base := srv.URL + "/v1/agent-context-packages/support"
	for i, body := range []string{"Be formal.\n", "Be friendly.\n"} {
		url := base + "/versions"
		if i == 0 {
			url += "?live=true"
		}
		if resp, out := do(t, "POST", url, tgz(t, map[string]string{"instructions/tone.md": body}), nil); resp.StatusCode != http.StatusCreated {
			t.Fatalf("push %d: %d %s", i, resp.StatusCode, out)
		}
	}
	const body = `{"version":2,"checkpoint":"base","run":["./agent.sh"],"tasks":[{"name":"greet","prompt":"Greet the user.","check":["./check.sh"]}]}`
	// Without sandbox checkpoints on the host a suite cannot be started.
	if resp, out := do(t, "POST", base+"/suites", strings.NewReader(body), nil); resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("no checkpoints: %d %s", resp.StatusCode, out)
	}
	var asked []string
	h.SuiteCheckpoint = func(_ *http.Request, _ state.Account, ref string) *api.Problem {
		asked = append(asked, ref)
		if ref != "base" {
			return api.ErrSandboxCheckpointNotFound(ref)
		}
		return nil
	}
	var suite api.AgentContextSuite
	if resp, out := do(t, "POST", base+"/suites", strings.NewReader(body), &suite); resp.StatusCode != http.StatusAccepted ||
		suite.State != api.AgentContextSuitePending || suite.CandidateVersion != 2 || suite.Trials != api.AgentContextSuiteTrialsDefault {
		t.Fatalf("create: %d %s", resp.StatusCode, out)
	}
	for name, tc := range map[string]struct {
		body   string
		status int
		code   string
	}{
		"live candidate":     {strings.Replace(body, `"version":2`, `"version":1`, 1), http.StatusConflict, "agent_context_candidate_is_live"},
		"unknown checkpoint": {strings.Replace(body, `"base"`, `"gone"`, 1), http.StatusNotFound, api.CodeSandboxCheckpointNotFound},
		"no tasks":           {`{"version":2,"checkpoint":"base","run":["x"]}`, http.StatusBadRequest, api.CodeValidation},
		"run and agent":      {strings.Replace(body, `"run"`, `"agent":"coder","run"`, 1), http.StatusBadRequest, api.CodeValidation},
		"hosted agent":       {`{"version":2,"checkpoint":"base","agent":"coder","tasks":[{"name":"greet","prompt":"Greet."}]}`, http.StatusUnprocessableEntity, "agent_context_suite_agent_unavailable"},
		"bad body":           {`{`, http.StatusBadRequest, api.CodeValidation},
	} {
		if resp, out := do(t, "POST", base+"/suites", strings.NewReader(tc.body), nil); resp.StatusCode != tc.status || !strings.Contains(out, tc.code) {
			t.Errorf("%s: %d %s; want %d %s", name, resp.StatusCode, out, tc.status, tc.code)
		}
	}
	// A request refused for its shape never reaches the checkpoint check.
	if len(asked) != 3 {
		t.Errorf("checkpoint checks = %v", asked)
	}
	var list api.AgentContextSuiteList
	if resp, out := do(t, "GET", base+"/suites", nil, &list); resp.StatusCode != http.StatusOK || len(list.Suites) != 1 {
		t.Fatalf("list: %d %s", resp.StatusCode, out)
	}
	var got api.AgentContextSuite
	if resp, out := do(t, "GET", base+"/suites/"+suite.ID, nil, &got); resp.StatusCode != http.StatusOK ||
		len(got.TrialList) != 2*api.AgentContextSuiteTrialsDefault || got.Live == nil {
		t.Fatalf("get: %d %s", resp.StatusCode, out)
	}
	if resp, out := do(t, "DELETE", base+"/suites/"+suite.ID, nil, &got); resp.StatusCode != http.StatusOK || got.State != api.AgentContextSuiteCancelled {
		t.Fatalf("cancel: %d %s", resp.StatusCode, out)
	}
	for _, method := range []string{"GET", "DELETE"} {
		if resp, out := do(t, method, base+"/suites/not-an-id", nil, nil); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s unknown suite: %d %s", method, resp.StatusCode, out)
		}
	}
	if resp, out := do(t, "DELETE", base+"/suites/"+suite.ID, nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("cancel a finished suite: %d %s", resp.StatusCode, out)
	}
}
