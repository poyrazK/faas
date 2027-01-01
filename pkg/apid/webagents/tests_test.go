package webagents_test

// adr: 20261223163000

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/webagents"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/webagents"
)

func (m *memory) Tests(context.Context, string) ([]api.WebAgentTest, error) {
	if m.agent == nil {
		return nil, store.ErrNotFound
	}
	return m.tests, nil
}

func (m *memory) SetTests(_ context.Context, _ string, tests []api.WebAgentTest) error {
	m.tests = tests
	return nil
}

func (m *memory) StartRun(_ context.Context, run store.NewRun, now time.Time) (store.Run, error) {
	if m.run != nil && m.run.FinishedAt.IsZero() {
		return store.Run{}, store.ErrRunActive
	}
	if len(m.tests) == 0 {
		return store.Run{}, store.ErrNoTests
	}
	settings, err := run.Change(m.agent.Settings)
	if err != nil {
		return store.Run{}, err
	}
	m.run = &store.Run{ID: "run-1", State: api.WebAgentTestQueued, Revision: m.agent.Revision, Settings: settings, Tests: m.tests, Results: map[int]store.Result{}, URL: run.URL, Publish: run.Publish, CreatedAt: now}
	return *m.run, nil
}

func (m *memory) SetRunInvocation(_ context.Context, _, _, invocation string) error {
	if m.forgetful {
		return errors.New("the database is away")
	}
	m.run.InvocationID = invocation
	return nil
}

func (m *memory) Run(_ context.Context, _, id string, _ time.Time) (store.Run, error) {
	if m.run == nil || m.run.ID != id {
		return store.Run{}, store.ErrNotFound
	}
	return *m.run, nil
}

func (m *memory) Runs(context.Context, string, time.Time) ([]store.Run, error) {
	return []store.Run{*m.run}, nil
}

func (m *memory) ClaimRun(ctx context.Context, app, id string) (store.Run, error) {
	run, err := m.Run(ctx, app, id, time.Now())
	if err != nil {
		return run, err
	}
	if run.State != api.WebAgentTestQueued {
		return run, store.ErrRunOver
	}
	m.run.State = api.WebAgentTestRunning
	return *m.run, nil
}

func (m *memory) EndRun(_ context.Context, _, _, detail string) error {
	m.run.State, m.run.Detail, m.run.FinishedAt = api.WebAgentTestError, detail, time.Now()
	return nil
}

func (m *memory) Report(_ context.Context, _, _ string, index int, result store.Result) (store.Run, error) {
	if m.run.State != api.WebAgentTestRunning {
		return *m.run, store.ErrRunOver
	}
	m.run.Results[index] = result
	return *m.run, nil
}

func tested(t *testing.T) *bench {
	b := newBench(t)
	b.api.apps["acme-agent"] = true
	b.store.agent = &store.Agent{Hosted: true, Revision: 3, Settings: json.RawMessage(`{"name":"Acme","greeting":"Hi"}`)}
	b.store.tests = []api.WebAgentTest{{Question: "Do you ship?", Expect: "Two days"}, {Question: "Where are you?"}}
	return b
}

func (b *bench) start(body string) (int, api.WebAgentTestRun, string) {
	w := b.callAs(api.PlanHobby, (*webagents.Handler).StartTest, request(http.MethodPost, body))
	var out api.WebAgentTestRun
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out, w.Body.String()
}

func (b *bench) seen() api.WebAgentTestRun {
	r := request(http.MethodGet, "")
	r.SetPathValue("run", "run-1")
	var out api.WebAgentTestRun
	_ = json.Unmarshal(b.call((*webagents.Handler).TestRun, r).Body.Bytes(), &out)
	return out
}

func TestSetTestsChecksThem(t *testing.T) {
	b := tested(t)
	many, _ := json.Marshal(api.WebAgentTestList{Items: slices.Repeat([]api.WebAgentTest{{Question: "x"}}, api.WebAgentTestsMax+1)})
	for body, says := range map[string]string{
		`{"items":[{"question":" "}]}`:                                 "needs a question",
		`{"items":[{"question":"a"},{"question":"a "}]}`:               "twice",
		`{"items":[{"question":"` + strings.Repeat("a", 2001) + `"}]}`: "limit",
		`{"items":[{"question":"a","expect":"b\u0000"}]}`:              "not text",
		string(many): "limit is 20",
	} {
		if w := b.call((*webagents.Handler).SetTests, request(http.MethodPut, body)); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), says) {
			t.Errorf("%.60s: %d %s", body, w.Code, w.Body)
		}
	}
	if w := b.call((*webagents.Handler).SetTests, request(http.MethodPut, `{"items":[{"question":" a ","expect":" b\nc "}]}`)); w.Code != http.StatusOK || b.store.tests[0].Expect != "b\nc" || b.store.tests[0].Question != "a" {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if w := b.call((*webagents.Handler).SetTests, request(http.MethodPut, `{}`)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"items":[]`) {
		t.Errorf("none: %d %s", w.Code, w.Body)
	}
}

func TestATestRunGoesThroughTheAgent(t *testing.T) {
	b := tested(t)
	code, run, body := b.start(`{"settings":{"greeting":"Ahoy"},"publish":true}`)
	if code != http.StatusAccepted || run.State != api.WebAgentTestQueued || run.Settings.Greeting != "Ahoy" || run.Settings.Name != "Acme" || run.Revision != 3 || len(run.Results) != 2 {
		t.Fatalf("%d %s", code, body)
	}
	if b.api.invoked.Path != "/v1/tests" || string(b.api.invoked.Payload) != `{"run":"run-1"}` || b.store.run.InvocationID != "inv-1" {
		t.Errorf("the agent was told %+v", b.api.invoked)
	}
	if !strings.Contains(string(b.store.agent.Settings), `"Hi"`) {
		t.Error("visitors got the settings before they were tested")
	}
	if code, _, body := b.start(`{}`); code != http.StatusConflict || !strings.Contains(body, "not finished") {
		t.Errorf("a second run: %d %s", code, body)
	}

	runtime := func(serve func(*webagents.Handler, http.ResponseWriter, *http.Request, state.App), body string) (int, string) {
		r := request(http.MethodPost, body)
		r.SetPathValue("run", "run-1")
		w := b.call(func(h *webagents.Handler, w http.ResponseWriter, r *http.Request, _ state.Account, app state.App) {
			serve(h, w, r, app)
		}, r)
		return w.Code, w.Body.String()
	}
	if code, body := runtime((*webagents.Handler).Job, ""); code != http.StatusConflict {
		t.Errorf("before it is taken: %d %s", code, body)
	}
	b.store.pages = []store.Page{{URL: "https://acme.com/", Title: "Home", Text: "Boats."}}
	code, body = runtime((*webagents.Handler).StartRun, "")
	var job api.WebAgentTestJob
	if err := json.Unmarshal([]byte(body), &job); err != nil || code != http.StatusOK || job.URL != "https://acme-agent.gregale.dev" || job.Settings.Greeting != "Ahoy" || job.Pages[0].Text != "Boats." || job.Tests[0].Expect != "Two days" {
		t.Fatalf("job: %d %s %v", code, body, err)
	}
	if code, _ := runtime((*webagents.Handler).StartRun, ""); code != http.StatusConflict {
		t.Errorf("taken twice: %d", code)
	}
	if code, body := runtime((*webagents.Handler).Report, `{"index":0,"state":"queued"}`); code != http.StatusBadRequest {
		t.Errorf("a made-up state: %d %s", code, body)
	}
	if code, body := runtime((*webagents.Handler).Report, `{"index":1,"state":"failed","answer":"No idea","reason":"It does not say where."}`); code != http.StatusNoContent {
		t.Errorf("report: %d %s", code, body)
	}
	if got := b.seen(); got.State != api.WebAgentTestRunning || got.Results[0].State != "" || got.Results[1].State != api.WebAgentTestFailed || got.Results[1].Question != "Where are you?" || got.Results[1].Answer != "No idea" {
		t.Errorf("run = %+v", got)
	}
}

func TestATestRunSaysWhyTheAgentDidNotTakeIt(t *testing.T) {
	for name, tc := range map[string]struct {
		call        api.Invocation
		state, says string
	}{
		"an old agent": {api.Invocation{State: "failed", LastError: `application returned HTTP 404: {"code":"not_found"}`}, api.WebAgentTestError, "gregale agent update --app acme-agent"},
		"a crash":      {api.Invocation{State: "failed", LastError: "no healthy instance"}, api.WebAgentTestError, "no healthy instance"},
		"on its way":   {api.Invocation{State: "dispatching"}, api.WebAgentTestQueued, ""},
	} {
		t.Run(name, func(t *testing.T) {
			b := tested(t)
			b.api.invocation = tc.call
			b.start(`{}`)
			if got := b.seen(); got.State != tc.state || !strings.Contains(got.Detail, tc.says) {
				t.Errorf("run = %+v", got)
			}
		})
	}
}

// The agent was already told, so the run goes on and may publish.
func TestATestRunStartsWithoutARecordOfItsCall(t *testing.T) {
	b := tested(t)
	b.store.forgetful = true
	if code, run, body := b.start(`{}`); code != http.StatusAccepted || run.ID != "run-1" || b.store.run.State != api.WebAgentTestQueued {
		t.Errorf("%d %s", code, body)
	}
}

func TestStartTestRefuses(t *testing.T) {
	b := tested(t)
	if w := b.callAs(api.PlanFree, (*webagents.Handler).StartTest, request(http.MethodPost, `{}`)); w.Code != http.StatusPaymentRequired || !strings.Contains(w.Body.String(), "Hobby") {
		t.Errorf("Free: %d %s", w.Code, w.Body)
	}
	if code, _, body := b.start(`{"settings":{"color":"red"}}`); code != http.StatusBadRequest || b.store.run != nil {
		t.Errorf("bad settings: %d %s", code, body)
	}
	b.api.refuse["POST /v1/apps/acme-agent/invoke/async"] = api.ErrInternal("")
	if code, _, body := b.start(`{}`); code != http.StatusInternalServerError || b.store.run.State != api.WebAgentTestError {
		t.Errorf("not told: %d %s, run %+v", code, body, b.store.run)
	}
	clear(b.api.refuse)
	b.store.tests = nil
	if code, _, body := b.start(`{}`); code != http.StatusConflict || !strings.Contains(body, "add a question") {
		t.Errorf("no tests: %d %s", code, body)
	}
}

func TestCreateWithoutAKeyThenAskForIt(t *testing.T) {
	b := newBench(t)
	const later = `{"site":"acme.com","key_later":true}`
	code, out, body := b.create(t, api.PlanPro, later)
	if code != http.StatusCreated || !out.NeedsKey || out.DeploymentID == "" || b.api.key != "" || b.api.policy.DailyCostLimitMillicents == nil {
		t.Fatalf("%d %s", code, body)
	}
	if code, out, _ := b.create(t, api.PlanPro, later); code != http.StatusOK || !out.NeedsKey {
		t.Errorf("asked again: %d %+v", code, out)
	}
	for body, says := range map[string]string{
		`{"site":"acme.com","key_later":true,"anthropic_key":"k"}`:  "key_later",
		`{"site":"acme.com","key_later":true,"integration_id":"i"}`: "key_later",
	} {
		if code, _, got := b.create(t, api.PlanPro, body); code != http.StatusBadRequest || !strings.Contains(got, says) {
			t.Errorf("%s: %d %s", body, code, got)
		}
	}

	var asked []string
	b.h.EnterKey = func(_ *http.Request, _ state.Account, _ state.App, integration, reason string) (api.SecretEntryResponse, error) {
		asked = append(asked, integration, reason)
		return api.SecretEntryResponse{EntryURL: "https://enter"}, nil
	}
	if w := b.call((*webagents.Handler).RequestKey, request(http.MethodPost, `{"reason":" "}`)); w.Code != http.StatusBadRequest {
		t.Errorf("no reason: %d %s", w.Code, w.Body)
	}
	// A key that may only ask for secrets cannot list integrations.
	b.api.refuse["GET /v1/outbound/integrations"] = api.NewProblem(http.StatusForbidden, "missing_scope", "No", "no")
	w := b.call((*webagents.Handler).RequestKey, request(http.MethodPost, `{"reason":"To answer visitors"}`))
	if w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), "https://enter") || !slices.Equal(asked, []string{"int-1", "To answer visitors"}) {
		t.Errorf("%d %s, asked %v", w.Code, w.Body, asked)
	}
	b.api.integrations[0].Name = "shared"
	if w := b.call((*webagents.Handler).RequestKey, request(http.MethodPost, `{"reason":"x"}`)); w.Code != http.StatusConflict {
		t.Errorf("another integration's key: %d %s", w.Code, w.Body)
	}
}
