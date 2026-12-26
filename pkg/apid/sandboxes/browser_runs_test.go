// adr: 20261223230500 — runs on browser sessions: the switch, the run's own
// fields, the plan's cap and the page actions refused while one works.
package sandboxes_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// runFakeStore adds runs to the fixture's store.
type runFakeStore struct {
	*fakeStore
	created   []api.SandboxDesktopRunRequest
	maxActive int
	active    string
	// A one-call run's session, and the error its create answers.
	admitted   []agentstore.SandboxAdmission
	startURL   string
	oneCallErr error
}

func (f *runFakeStore) CreateSandboxDesktopRun(_ context.Context, _, _, _ string, req api.SandboxDesktopRunRequest,
	_ []agentstore.SandboxDesktopRunTypedCredential, _, maxActive int) (string, bool, error) {
	f.created, f.maxActive = append(f.created, req), maxActive
	return "run-1", false, nil
}

func (f *runFakeStore) CreateSandboxWithRun(_ context.Context, a agentstore.SandboxAdmission, req api.SandboxDesktopRunRequest,
	startURL string, maxActive int) (agentstore.Sandbox, string, error) {
	if f.oneCallErr != nil {
		return agentstore.Sandbox{}, "", f.oneCallErr
	}
	f.created, f.maxActive, f.admitted, f.startURL = append(f.created, req), maxActive, append(f.admitted, a), startURL
	return agentstore.Sandbox{ID: "sbx-new", AccountID: a.AccountID, State: agentstore.SandboxQueued, Browser: a.Browser}, "run-1", nil
}

func (f *runFakeStore) GetSandboxDesktopRun(_ context.Context, accountID, sessionID, id string) (agentstore.SandboxDesktopRun, error) {
	req := f.created[len(f.created)-1]
	return agentstore.SandboxDesktopRun{ID: id, SessionID: sessionID, AccountID: accountID, State: api.SandboxDesktopRunQueued, Goal: req.Goal,
		View: req.View, Confirm: req.Confirm, StartURL: f.startURL}, nil
}

func (f *runFakeStore) ListSandboxDesktopRuns(context.Context, string, string, int) ([]agentstore.SandboxDesktopRun, error) {
	return nil, nil
}

func (f *runFakeStore) SandboxDesktopRunSteps(context.Context, string) ([]agentstore.SandboxDesktopRunStep, error) {
	return nil, nil
}

func (f *runFakeStore) CancelSandboxDesktopRun(context.Context, string, string, string) (bool, error) {
	return true, nil
}

func (f *runFakeStore) ActiveSandboxDesktopRun(context.Context, string) (string, error) {
	return f.active, nil
}

func (f *runFakeStore) SandboxDesktopRunIntegration(context.Context, string, string) (string, bool, error) {
	return api.OutboundAIProviderAnthropic, true, nil
}

func runsFixture(t *testing.T) (*fixture, *runFakeStore) {
	f := actionsFixture(t)
	f.store.sessions = append(f.store.sessions, agentstore.Sandbox{ID: "sbx-desk", AccountID: account, State: agentstore.SandboxReady,
		DesktopResolution: "1280x800", NetworkMode: api.SandboxNetworkWeb})
	store := &runFakeStore{fakeStore: f.store}
	f.h.Store, f.h.Browser, f.h.WebNetwork, f.h.BrowserRuns, f.h.DesktopRuns = store, true, true, true, true
	return f, store
}

func (f *fixture) startRun(id, extra string) *httptest.ResponseRecorder {
	body := `{"goal":"find the price","integration_id":"4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11","model":"claude-sonnet-5-5"` + extra + `}`
	r := httptest.NewRequest(http.MethodPost, "/v1/sandboxes/"+id+"/runs", strings.NewReader(body))
	r.SetPathValue("id", id)
	r.Header.Set("Idempotency-Key", "k-1")
	w := httptest.NewRecorder()
	f.h.CreateRun(w, r, pro())
	return w
}

func TestCreateBrowserRun(t *testing.T) {
	f, store := runsFixture(t)
	if w := f.startRun("sbx-web", ""); w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), `"view":"text"`) ||
		!strings.Contains(w.Body.String(), `"confirm":"ask"`) || store.maxActive != api.SandboxBrowserRunsActiveMax[api.PlanPro.PlanIndex()] {
		t.Fatalf("a run with the defaults = %d %s, cap %d", w.Code, w.Body, store.maxActive)
	}
	if w := f.startRun("sbx-web", `,"confirm":"never"`); w.Code != http.StatusAccepted || store.created[1].Confirm != "never" {
		t.Fatalf("confirm never = %d %s", w.Code, w.Body)
	}
	if w := f.startRun("sbx-desk", ""); w.Code != http.StatusAccepted || store.created[2].View != "" || store.created[2].Confirm != "" {
		t.Fatalf("a desktop's run = %d %s, %+v", w.Code, w.Body, store.created)
	}
	for name, tc := range map[string]struct {
		id, extra, code string
		off             func()
	}{
		"screenshots":         {id: "sbx-web", extra: `,"view":"screenshots"`, code: api.CodeSandboxUnsupported},
		"an unknown view":     {id: "sbx-web", extra: `,"view":"html"`, code: api.CodeValidation},
		"an unknown confirm":  {id: "sbx-web", extra: `,"confirm":"maybe"`, code: api.CodeValidation},
		"a view on a desktop": {id: "sbx-desk", extra: `,"view":"text"`, code: api.CodeValidation},
		"a plain session":     {id: "sbx-plain", code: api.CodeSandboxNotBrowser},
		"an agent's browser":  {id: "sbx-agent", code: api.CodeSandboxAgentBrowser},
		"an agent run's browser": {id: "sbx-web", code: api.CodeSandboxAgentBrowser, off: func() {
			f.store.threads["sbx-web"] = agentstore.SandboxThread{RunOpened: true}
		}},
		"browser runs off": {id: "sbx-web", code: api.CodeSandboxDesktopRunUnavailable, off: func() { f.h.BrowserRuns = false }},
		"desktop runs off": {id: "sbx-desk", code: api.CodeSandboxDesktopRunUnavailable, off: func() { f.h.DesktopRuns = false }},
	} {
		f.h.BrowserRuns, f.h.DesktopRuns = true, true
		delete(f.store.threads, "sbx-web")
		if tc.off != nil {
			tc.off()
		}
		if w := f.startRun(tc.id, tc.extra); w.Code < 400 || !strings.Contains(w.Body.String(), `"`+tc.code+`"`) {
			t.Errorf("%s = %d %s, want %s", name, w.Code, w.Body, tc.code)
		}
	}
	if len(store.created) != 3 {
		t.Fatalf("a refused run was recorded: %d", len(store.created))
	}
}

// A waiting run names the command that opens its own kind's live view.
func TestRunHelpNamesTheLiveView(t *testing.T) {
	asked := time.Now()
	for view, want := range map[string]string{"": "gregale sandbox session watch sbx-1", "text": "gregale sandbox browser watch sbx-1 --control"} {
		run := sandboxes.RunView(agentstore.SandboxDesktopRun{SessionID: "sbx-1", State: api.SandboxDesktopRunWaitingForPerson, View: view,
			HelpReason: "sign_in", HelpAskedAt: &asked}, nil)
		if run.Help == nil || run.Help.Watch != want {
			t.Errorf("view %q help = %+v, want %q", view, run.Help, want)
		}
	}
}

func TestBrowserRunHoldsThePage(t *testing.T) {
	f, store := runsFixture(t)
	store.active = "run-1"
	if w, _ := f.act(t, "sbx-web", `{"kind":"click","ref":1}`, "k-1"); w.Code != http.StatusConflict ||
		!strings.Contains(w.Body.String(), api.CodeSandboxDesktopRunActive) {
		t.Fatalf("a click during a run = %d %s", w.Code, w.Body)
	}
	if w, _ := f.act(t, "sbx-web", `{"kind":"`+api.SandboxBrowserActionNetwork+`"}`, "k-2"); w.Code != http.StatusAccepted {
		t.Fatalf("a capture read during a run = %d %s", w.Code, w.Body)
	}
	store.active = ""
	if w, _ := f.act(t, "sbx-web", `{"kind":"`+api.SandboxBrowserActionHelpStatus+`"}`, "k-3"); w.Code < 400 || w.Code >= 500 {
		t.Fatalf("agentd's own kind through the API = %d %s", w.Code, w.Body)
	}
}

func TestBrowserRunLimitNamesItself(t *testing.T) {
	limit := api.SandboxBrowserRunsActiveMax[api.PlanHobby.PlanIndex()]
	p := (&sandboxes.Handler{}).CreateRunProblem(state.Account{Plan: api.PlanHobby}, agentstore.Sandbox{Browser: true},
		fmt.Errorf("create: %w", &agentstore.SandboxDesktopRunsBusyError{Active: limit}))
	if p.Status != http.StatusTooManyRequests || !strings.Contains(p.Detail, "SandboxBrowserRunsActiveMax of 2") {
		t.Fatalf("problem = %d %s", p.Status, p.Detail)
	}
}

func (f *fixture) oneCallRun(acct state.Account, extra string) *httptest.ResponseRecorder {
	body := `{"goal":"find the price","integration_id":"4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11","model":"claude-sonnet-5-5"` + extra + `}`
	w := httptest.NewRecorder()
	f.h.CreateBrowserRun(w, httptest.NewRequest(http.MethodPost, "/v1/browser-runs", strings.NewReader(body)), acct)
	return w
}

// §6: one call opens a browser session on the web for the run and answers
// the run, which names it.
func TestOneCallBrowserRun(t *testing.T) {
	f, store := runsFixture(t)
	w := f.oneCallRun(pro(), `,"start_url":"https://shop.example.com/a","locale":"de-DE","labels":{"job":"price"}`)
	if w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), `"start_url":"https://shop.example.com/a"`) ||
		!strings.Contains(w.Body.String(), `"result_url":"/v1/sandboxes/sbx-new/runs/run-1"`) {
		t.Fatalf("one call = %d %s", w.Code, w.Body)
	}
	a, idx := store.admitted[0], api.PlanPro.PlanIndex()
	if !a.Browser || a.NetworkMode != api.SandboxNetworkWeb || a.Locale.Locale != "de-DE" || a.Labels["job"] != "price" || len(a.Ports) != 0 ||
		time.Until(a.ExpiresAt) < time.Duration(api.SandboxMaxLifetimeSec[idx]-60)*time.Second || store.maxActive != api.SandboxBrowserRunsActiveMax[idx] ||
		store.created[0].View != "text" || store.created[0].Confirm != "ask" {
		t.Fatalf("admitted %+v with cap %d for %+v", a, store.maxActive, store.created[0])
	}
}

func TestOneCallBrowserRunRefusals(t *testing.T) {
	const start = `,"start_url":"https://shop.example.com"`
	for name, tc := range map[string]struct {
		extra, code string
		setup       func(*fixture, *runFakeStore)
	}{
		"no start_url":        {code: api.CodeValidation},
		"a private start_url": {extra: `,"start_url":"http://10.0.0.1/"`, code: api.CodeValidation},
		"no network":          {extra: start + `,"network":{"mode":"none"}`, code: api.CodeValidation},
		"screenshots":         {extra: start + `,"view":"screenshots"`, code: api.CodeSandboxUnsupported},
		"a lifetime too long": {extra: start + `,"lifetime_s":99999999`, code: api.CodeAgentLimit},
		"too many active runs": {extra: start, code: api.CodeAgentLimit, setup: func(_ *fixture, s *runFakeStore) {
			s.oneCallErr = fmt.Errorf("create the session's run: %w", &agentstore.SandboxDesktopRunsBusyError{Active: 5})
		}},
		"switched off": {extra: start, code: api.CodeSandboxDesktopRunUnavailable, setup: func(f *fixture, _ *runFakeStore) { f.h.BrowserRuns = false }},
	} {
		t.Run(name, func(t *testing.T) {
			f, store := runsFixture(t)
			if tc.setup != nil {
				tc.setup(f, store)
			}
			if w := f.oneCallRun(pro(), tc.extra); !strings.Contains(w.Body.String(), `"`+tc.code+`"`) || len(store.admitted) != 0 {
				t.Fatalf("= %d %s, %d sessions; want %s and none", w.Code, w.Body, len(store.admitted), tc.code)
			}
		})
	}
}
