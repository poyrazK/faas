// adr: 20270101112736
package agents_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fakeScripts struct {
	put   string
	limit int
	err   error
}

func (f *fakeScripts) PutScript(_ context.Context, _, agent, name, source string, limit int) (agentstore.Script, error) {
	f.put, f.limit = agent+"/"+name+"="+source, limit
	return agentstore.Script{Name: name, Source: source, Revision: 3}, f.err
}

func (f *fakeScripts) Scripts(context.Context, string, string) ([]agentstore.Script, error) {
	return []agentstore.Script{{Name: "daily", Source: "secret", Revision: 1}}, f.err
}

func (f *fakeScripts) Script(_ context.Context, _, _, name string) (agentstore.Script, error) {
	return agentstore.Script{Name: name, Source: "src", Revision: 1}, f.err
}

func (f *fakeScripts) DeleteScript(context.Context, string, string, string) error { return f.err }

func scripted(store *fakeStore, scripts *fakeScripts, on bool) *agents.Handler {
	h := newHandler(store)
	h.Scripts, h.ScriptsEnabled = scripts, func(state.Account) bool { return on }
	return h
}

func TestScriptRoutes(t *testing.T) {
	path := map[string]string{"agent": "triage", "name": "daily"}
	long := `{"source":"` + strings.Repeat("x", api.AgentScriptMaxBytes+1) + `"}`
	for name, c := range map[string]struct {
		serve        func(*agents.Handler, http.ResponseWriter, *http.Request, state.Account)
		method, body string
		script       string
		off          bool
		err          error
		code         int
		says         string
	}{
		"put":             {serve: (*agents.Handler).PutScript, method: "PUT", body: `{"source":"x"}`, code: 200, says: `"revision":3`},
		"put nothing":     {serve: (*agents.Handler).PutScript, method: "PUT", body: `{}`, code: 400, says: "Python script"},
		"put too much":    {serve: (*agents.Handler).PutScript, method: "PUT", body: long, code: 400, says: "source"},
		"put a bad name":  {serve: (*agents.Handler).PutScript, method: "PUT", body: `{"source":"x"}`, script: "Daily", code: 400, says: "lowercase"},
		"put, off":        {serve: (*agents.Handler).PutScript, method: "PUT", body: `{"source":"x"}`, off: true, code: 422, says: api.CodeAgentScriptsUnavailable},
		"list":            {serve: (*agents.Handler).ListScripts, method: "GET", code: 200, says: `"name":"daily"`},
		"get":             {serve: (*agents.Handler).GetScript, method: "GET", code: 200, says: `"source":"src"`},
		"get none":        {serve: (*agents.Handler).GetScript, method: "GET", err: agentstore.ErrScriptNotFound, code: 404, says: api.CodeAgentScriptNotFound},
		"get of no agent": {serve: (*agents.Handler).GetScript, method: "GET", err: agentstore.ErrNotFound, code: 404},
		"delete":          {serve: (*agents.Handler).DeleteScript, method: "DELETE", code: 204},
	} {
		t.Run(name, func(t *testing.T) {
			scripts := &fakeScripts{err: c.err}
			h := scripted(&fakeStore{}, scripts, !c.off)
			values := map[string]string{"agent": path["agent"], "name": path["name"]}
			if c.script != "" {
				values["name"] = c.script
			}
			rec := serve(func(w http.ResponseWriter, r *http.Request, acct state.Account) { h.ScriptRoute(c.serve, w, r, acct) },
				api.PlanPro, c.method, "/v1/agents/triage/scripts/daily", c.body, values)
			if rec.Code != c.code || !strings.Contains(rec.Body.String(), c.says) || strings.Contains(rec.Body.String(), "secret") {
				t.Errorf("%d %s", rec.Code, rec.Body)
			}
			if c.code == 200 && c.method == "PUT" && (scripts.put != "triage/daily=x" || scripts.limit != api.AgentScriptsMax[api.PlanPro.PlanIndex()]) {
				t.Errorf("stored %q within %d", scripts.put, scripts.limit)
			}
		})
	}
}

func TestCreateRunWithAScript(t *testing.T) {
	for body, want := range map[string]struct {
		code int
		says string
	}{
		`{"script":"daily","inputs":{"order":1}}`: {202, ""},
		`{"script":"daily","prompt":"do it"}`:     {400, "takes no prompt"},
		`{"script":"daily","fanout":{"count":2}}`: {400, "omit fanout"},
		`{"script":"../x"}`:                       {400, "lowercase"},
		`{"script":"daily","prompt":"x","continue_from":"11111111-1111-4111-8111-111111111111"}`: {400, ""},
	} {
		store := &fakeStore{}
		rec := serve(scripted(store, &fakeScripts{}, true).CreateRun, api.PlanPro, "POST", "/v1/agents/triage/runs", body, map[string]string{"agent": "triage"})
		// Continuing needs workspaces, which this handler has off.
		if code := rec.Code; code != want.code && !(strings.Contains(body, "continue_from") && code >= 400) || !strings.Contains(rec.Body.String(), want.says) {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
		if want.code == 202 && store.admission.Script != "daily" {
			t.Errorf("admission %+v", store.admission)
		}
	}
	store := &fakeStore{}
	rec := serve(scripted(store, &fakeScripts{}, false).CreateRun, api.PlanPro, "POST", "/v1/agents/triage/runs", `{"script":"daily"}`, map[string]string{"agent": "triage"})
	if rec.Code != 422 || problemCode(t, rec) != api.CodeAgentScriptsUnavailable {
		t.Errorf("while off: %d %s", rec.Code, rec.Body)
	}
	for err, code := range map[error]string{agentstore.ErrScriptHarness: api.CodeAgentScriptUnsupported, agentstore.ErrScriptResultSchema: api.CodeAgentScriptUnsupported,
		agentstore.ErrScriptNotFound: api.CodeAgentScriptNotFound} {
		rec := serve(scripted(&fakeStore{err: err}, &fakeScripts{}, true).CreateRun, api.PlanPro, "POST", "/v1/agents/triage/runs", `{"script":"daily"}`, map[string]string{"agent": "triage"})
		if problemCode(t, rec) != code {
			t.Errorf("%v: %d %s", err, rec.Code, rec.Body)
		}
	}
}

func TestRunShowsHowItsScriptWent(t *testing.T) {
	ended := time.Now()
	for want, run := range map[string]agentstore.Run{
		api.AgentRunScriptRunning:     {State: agentstore.StateRunning},
		api.AgentRunScriptCompleted:   {State: agentstore.StateSucceeded, FinishedAt: &ended},
		api.AgentRunScriptStopped:     {State: agentstore.StateFailed, OutcomeCode: api.AgentOutcomeScriptStopped, FinishedAt: &ended},
		api.AgentRunScriptInterrupted: {State: agentstore.StateTimedOut, FinishedAt: &ended},
	} {
		run.ID, run.Script = "r", &agentstore.RunScript{Name: "daily", Revision: 2, StoppedAtStep: "pay", Source: "secret"}
		rec := serve(newHandler(&fakeStore{run: &run}).GetRun, api.PlanPro, "GET", "/v1/agent-runs/r", "", map[string]string{"id": "r"})
		if body := rec.Body.String(); rec.Code != 200 || !strings.Contains(body, `"state":"`+want+`","stopped_at_step":"pay"`) || strings.Contains(body, "secret") {
			t.Errorf("%s: %d %s", want, rec.Code, body)
		}
	}
}
