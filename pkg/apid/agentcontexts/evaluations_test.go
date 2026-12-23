package agentcontexts_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentcontexts"
)

func TestHandlerEvaluationsAndCanary(t *testing.T) {
	st, pool := openStoreWithPool(t)
	srv := server(t, &agentcontexts.Handler{Store: st})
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
	const aiInt = "bbbbbbbb-0000-0000-0000-000000000001"
	if _, err := pool.Exec(context.Background(), `INSERT INTO outbound_integrations (id, account_id, name, ai_provider) VALUES ($1, $2, 'openai', 'openai')`, aiInt, acctID); err != nil {
		t.Fatal(err)
	}
	var e api.AgentContextEvaluation
	if resp, out := do(t, "POST", base+"/evaluations", strings.NewReader(`{"version":2,"judge_integration":"`+aiInt+`","judge_model":"gpt-4o-mini"}`), &e); resp.StatusCode != http.StatusAccepted ||
		e.State != api.AgentContextEvaluationPending || e.CandidateVersion != 2 {
		t.Fatalf("evaluate: %d %s", resp.StatusCode, out)
	}
	for name, tc := range map[string]struct {
		body   string
		status int
		code   string
	}{
		"live candidate": {`{"version":1,"judge_integration":"` + aiInt + `","judge_model":"m"}`, http.StatusConflict, "agent_context_candidate_is_live"},
		"bad judge":      {`{"version":2,"judge_integration":"bbbbbbbb-0000-0000-0000-000000000009","judge_model":"m"}`, http.StatusUnprocessableEntity, "agent_context_judge_unavailable"},
		"no judge":       {`{"version":2}`, http.StatusBadRequest, "validation_error"},
		"bad body":       {`{`, http.StatusBadRequest, api.CodeValidation},
	} {
		if resp, out := do(t, "POST", base+"/evaluations", strings.NewReader(tc.body), nil); resp.StatusCode != tc.status || !strings.Contains(out, tc.code) {
			t.Errorf("%s: %d %s; want %d %s", name, resp.StatusCode, out, tc.status, tc.code)
		}
	}
	var list api.AgentContextEvaluationList
	if resp, out := do(t, "GET", base+"/evaluations", nil, &list); resp.StatusCode != http.StatusOK || len(list.Evaluations) != 1 {
		t.Fatalf("list: %d %s", resp.StatusCode, out)
	}
	if resp, out := do(t, "GET", base+"/evaluations/"+e.ID, nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("get: %d %s", resp.StatusCode, out)
	}
	if resp, _ := do(t, "GET", base+"/evaluations/cccccccc-0000-0000-0000-000000000001", nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown evaluation: %d", resp.StatusCode)
	}

	if resp, _ := do(t, "GET", base+"/canary", nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("no canary: %d", resp.StatusCode)
	}
	var c api.AgentContextCanary
	if resp, out := do(t, "PUT", base+"/canary", strings.NewReader(`{"version":2,"percent":50}`), &c); resp.StatusCode != http.StatusOK ||
		c.State != api.AgentContextCanaryActive || c.MinRuns != api.AgentContextCanaryMinRunsDefault {
		t.Fatalf("canary: %d %s", resp.StatusCode, out)
	}
	if resp, _ := do(t, "PUT", base+"/canary", strings.NewReader(`{"version":2,"percent":51}`), nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("percent over the cap: %d", resp.StatusCode)
	}
	// An @live read with a run lands on the run's arm; the same run always
	// reads the same version.
	live, _, _ := st.LiveCanary(context.Background(), acctID, "support")
	for i := range 6 {
		key := fmt.Sprintf("task-%d", i)
		want := 1
		if agentcontext.CanaryArm(live, key) {
			want = 2
		}
		var res api.AgentContextResolution
		if resp, out := doRun(t, "POST", base+"/versions/live/resolve", key, nil, &res); resp.StatusCode != http.StatusOK || res.Root.Version != want {
			t.Fatalf("run %s read v%d; want v%d (%d %s)", key, res.Root.Version, want, resp.StatusCode, out)
		}
	}
	if resp, out := do(t, "GET", base+"/canary", nil, &c); resp.StatusCode != http.StatusOK || c.Live == nil || c.Candidate == nil || !c.OutcomesMissing {
		t.Fatalf("canary status: %d %s", resp.StatusCode, out)
	}
	if resp, out := do(t, "DELETE", base+"/canary", nil, &c); resp.StatusCode != http.StatusOK || c.State != api.AgentContextCanaryStopped {
		t.Fatalf("stop: %d %s", resp.StatusCode, out)
	}
	if resp, _ := do(t, "DELETE", base+"/canary", nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("stop again: %d", resp.StatusCode)
	}
}
