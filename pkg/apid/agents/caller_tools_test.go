package agents_test

// adr: 20261227160000 §1–§2

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func createAgentBody(extra string) string {
	return `{"name":"t","harness":{"preset":"codex"},"prompt_template":"p"` + extra + `}`
}

func TestCallerToolPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, tools string
		off         bool
		want        string // empty: valid
	}{
		{name: "minimal", tools: `[{"name":"find_order","description":" Finds an order. "}]`},
		{name: "full", tools: `[{"name":"refund","description":"d","input_schema":{"type":"object","properties":{"id":{"type":"integer"}}},"read_only":true,"trusted":true,"mode":"approve","timeout_sec":1800}]`},
		{name: "switched off", tools: `[{"name":"a","description":"d"}]`, off: true, want: "not available yet"},
		{name: "a connection's name", tools: `[{"name":"billing__find","description":"d"}]`, want: "single underscores"},
		{name: "upper case", tools: `[{"name":"Find","description":"d"}]`, want: "lowercase"},
		{name: "Gregale's name", tools: `[{"name":"gregale_x","description":"d"}]`, want: "name of a Gregale tool"},
		{name: "a built-in tool", tools: `[{"name":"web_fetch","description":"d"}]`, want: "name of a Gregale tool"},
		{name: "web search", tools: `[{"name":"web_search","description":"d"}]`, want: "name of a Gregale tool"},
		{name: "twice", tools: `[{"name":"a","description":"d"},{"name":"a","description":"d"}]`, want: "named twice"},
		{name: "no description", tools: `[{"name":"a","description":" "}]`, want: "description"},
		{name: "mode", tools: `[{"name":"a","description":"d","mode":"maybe"}]`, want: "mode"},
		{name: "too long a wait", tools: `[{"name":"a","description":"d","timeout_sec":1801}]`, want: "timeout_sec"},
		{name: "schema of another type", tools: `[{"name":"a","description":"d","input_schema":{"type":"string"}}]`, want: "object"},
		{name: "broken schema", tools: `[{"name":"a","description":"d","input_schema":{"type":"object","properties":{"x":{"type":"nonsense"}}}}]`, want: "input_schema"},
		{name: "too many", tools: "[" + strings.TrimSuffix(strings.Repeat(`{"name":"a","description":"d"},`, api.AgentPolicyCallerToolsMax+1), ",") + "]", want: "at most"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeStore{}
			h := newHandler(store)
			h.CallerToolsEnabled = !tc.off
			w := serve(h.CreateAgent, api.PlanPro, http.MethodPost, "/v1/agents", createAgentBody(`,"capability_policy":{"caller_tools":`+tc.tools+`}`), nil)
			if tc.want != "" {
				if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.want) {
					t.Fatalf("status %d: %s", w.Code, w.Body)
				}
				return
			}
			if w.Code != http.StatusCreated || len(store.spec.CapabilityPolicy.CallerTools) != 1 || strings.HasPrefix(store.spec.CapabilityPolicy.CallerTools[0].Description, " ") {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
		})
	}
}

func TestCallerCallRoutes(t *testing.T) {
	now := time.Now()
	store := &fakeStore{calls: []agentstore.CallerCall{
		{ID: "c1", RunID: pastRunID, Tool: "find", Arguments: `{"id":7}`, ExpiresAt: now.Add(time.Minute)},
		{ID: "c2", RunID: pastRunID, Tool: "find", ExpiresAt: now.Add(-time.Minute)}}}
	h := newHandler(store)
	path := map[string]string{"id": pastRunID, "call_id": "c1"}
	for _, list := range []func(http.ResponseWriter, *http.Request, state.Account){h.ListRunCallerCalls, h.ListWaitingCallerCalls} {
		w := serve(list, api.PlanPro, http.MethodGet, "/", "", path)
		var out api.AgentRunCallerCallList
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.Items) != 2 || out.Items[0].State != api.AgentRunToolCallPending ||
			string(out.Items[0].Arguments) != `{"id":7}` || out.Items[1].State != api.AgentRunToolCallExpired {
			t.Fatalf("%d %s %v", w.Code, w.Body, err)
		}
	}
	if w := serve(h.AnswerRunCallerCall, api.PlanPro, http.MethodPost, "/", `{"content":"shipped"}`, path); w.Code/100 != 2 || store.answered != "shipped" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for name, body := range map[string]string{"NUL": `{"content":"a\u0000"}`, "too large": `{"content":"` + strings.Repeat("x", api.AgentCallerToolAnswerMaxBytes+1) + `"}`} {
		if w := serve(h.AnswerRunCallerCall, api.PlanPro, http.MethodPost, "/", body, path); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	for want, err := range map[string]error{api.CodeAgentRunToolCallClosed: agentstore.ErrCallerCallClosed} {
		store.err = err
		if w := serve(h.AnswerRunCallerCall, api.PlanPro, http.MethodPost, "/", `{"content":"x"}`, path); w.Code != http.StatusConflict || problemCode(t, w) != want {
			t.Errorf("%d %s", w.Code, w.Body)
		}
	}
}

// Longer timeouts are accepted only once the platform has them switched on.
func TestLongRunsSwitch(t *testing.T) {
	for _, tc := range []struct {
		plan    api.Plan
		on      bool
		timeout int
		ok      bool
	}{
		{api.PlanPro, false, 1800, true}, {api.PlanPro, false, 1801, false}, {api.PlanPro, true, 7200, true}, {api.PlanPro, true, 7201, false},
		{api.PlanScale, true, 28_800, true}, {api.PlanScale, false, 28_800, false}, {api.PlanHobby, true, 900, true}, {api.PlanHobby, true, 901, false},
	} {
		h := newHandler(&fakeStore{})
		h.LongRuns = tc.on
		body, _ := json.Marshal(tc.timeout)
		w := serve(h.CreateAgent, tc.plan, http.MethodPost, "/v1/agents", createAgentBody(`,"timeout_sec":`+string(body)), nil)
		if (w.Code == http.StatusCreated) != tc.ok {
			t.Errorf("%+v: %d %s", tc, w.Code, w.Body)
		}
	}
}
