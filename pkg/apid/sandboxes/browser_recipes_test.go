// adr: 20261226090000 — saving a succeeded browser run as a recipe, and the
// run a request that names one becomes.
package sandboxes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// recipeFakeStore adds recipes, and one finished run to save.
type recipeFakeStore struct {
	*runFakeStore
	run     agentstore.SandboxDesktopRun
	steps   []agentstore.SandboxDesktopRunStep
	recipes map[string]agentstore.BrowserRecipe
	saveErr error
}

func (f *recipeFakeStore) GetSandboxDesktopRun(ctx context.Context, accountID, sessionID, id string) (agentstore.SandboxDesktopRun, error) {
	if id == f.run.ID {
		return f.run, nil
	}
	if len(f.created) == 0 {
		return agentstore.SandboxDesktopRun{}, agentstore.ErrNotFound
	}
	run, err := f.runFakeStore.GetSandboxDesktopRun(ctx, accountID, sessionID, id)
	req := f.created[len(f.created)-1]
	run.Replay = agentstore.SandboxDesktopRunReplay{Recipe: req.Recipe, Revision: req.RecipeRevision, SkipAnswer: req.SkipAnswer}
	return run, err
}

func (f *recipeFakeStore) SandboxDesktopRunSteps(context.Context, string) ([]agentstore.SandboxDesktopRunStep, error) {
	return f.steps, nil
}

func (f *recipeFakeStore) SaveBrowserRecipe(_ context.Context, r agentstore.BrowserRecipe, replace bool, _ int) (agentstore.BrowserRecipe, error) {
	if f.saveErr != nil {
		return agentstore.BrowserRecipe{}, f.saveErr
	}
	old, ok := f.recipes[r.Name]
	if ok && !replace {
		return agentstore.BrowserRecipe{}, agentstore.ErrBrowserRecipeExists
	}
	r.Revision = old.Revision + 1
	f.recipes[r.Name] = r
	return r, nil
}

func (f *recipeFakeStore) GetBrowserRecipe(_ context.Context, _, name string) (agentstore.BrowserRecipe, error) {
	r, ok := f.recipes[name]
	if !ok {
		return r, agentstore.ErrNotFound
	}
	return r, nil
}

func (f *recipeFakeStore) BrowserRecipes(context.Context, string, int) ([]agentstore.BrowserRecipe, error) {
	var out []agentstore.BrowserRecipe
	for _, r := range f.recipes {
		out = append(out, r)
	}
	return out, nil
}

func (f *recipeFakeStore) DeleteBrowserRecipe(_ context.Context, _, name string) error {
	if _, ok := f.recipes[name]; !ok {
		return agentstore.ErrNotFound
	}
	delete(f.recipes, name)
	return nil
}

const recipeIntegration = "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11"

func recipesFixture(t *testing.T) (*fixture, *recipeFakeStore) {
	f, runs := runsFixture(t)
	page := "URL: https://shop.example.com/\nTitle: Shop\nControls:\n  {\"ref\":1,\"role\":\"searchbox\",\"name\":\"Search\"}\nText:\nShop"
	step := func(id, tool, input string) agentstore.SandboxDesktopRunStep {
		return agentstore.SandboxDesktopRunStep{Content: json.RawMessage(`[{"type":"tool_use","id":"` + id + `","name":"` + tool + `","input":` + input + `}]`),
			Results: []agentstore.SandboxDesktopRunResult{{ToolUseID: id, Member: tool, Text: page}}}
	}
	store := &recipeFakeStore{runFakeStore: runs, recipes: map[string]agentstore.BrowserRecipe{},
		run: agentstore.SandboxDesktopRun{ID: "run-done", SessionID: "sbx-web", State: api.SandboxDesktopRunSucceeded, Goal: "Find a blue mug",
			View: "text", Confirm: "ask", StartURL: "https://shop.example.com/", IntegrationID: recipeIntegration, Model: "claude-sonnet-5-6"},
		steps: []agentstore.SandboxDesktopRunStep{step("t1", "navigate", `{"url":"https://shop.example.com/"}`),
			step("t2", "type", `{"ref":1,"text":"blue mug","submit":true}`)}}
	f.h.Store, f.h.BrowserRecipes = store, true
	return f, store
}

func (f *fixture) recipe(handle func(*sandboxes.Handler, http.ResponseWriter, *http.Request, state.Account), method, name, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/v1/browser-recipes/"+name, strings.NewReader(body))
	r.SetPathValue("name", name)
	w := httptest.NewRecorder()
	handle(f.h, w, r, pro())
	return w
}

const saveMug = `{"name":"mug","sandbox_id":"sbx-web","run_id":"run-done","inputs":{"product":"blue mug"}`

func TestSaveBrowserRecipe(t *testing.T) {
	f, store := recipesFixture(t)
	w := f.recipe((*sandboxes.Handler).SaveBrowserRecipe, http.MethodPost, "", saveMug+`}`)
	if w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), `"goal":"Find a {{product}}"`) ||
		!strings.Contains(w.Body.String(), `"text":"{{product}}"`) || !strings.Contains(w.Body.String(), `"step_count":2`) {
		t.Fatalf("save = %d %s", w.Code, w.Body)
	}
	if w := f.recipe((*sandboxes.Handler).ListBrowserRecipes, http.MethodGet, "", ""); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), `"name":"mug"`) || strings.Contains(w.Body.String(), `"steps"`) {
		t.Errorf("list = %d %s", w.Code, w.Body)
	}
	if w := f.recipe((*sandboxes.Handler).SaveBrowserRecipe, http.MethodPost, "", saveMug+`,"replace":true}`); w.Code != http.StatusCreated ||
		!strings.Contains(w.Body.String(), `"revision":2`) {
		t.Errorf("replace = %d %s", w.Code, w.Body)
	}
	done := store.run
	for name, tc := range map[string]struct {
		body, code string
		setup      func()
	}{
		"a name in use":      {saveMug + `}`, api.CodeBrowserRecipeExists, nil},
		"a bad name":         {strings.Replace(saveMug, `"mug"`, `"My Mug"`, 1) + `}`, api.CodeValidation, nil},
		"an unused input":    {strings.Replace(saveMug, `blue mug`, `red mug`, 1) + `}`, api.CodeValidation, nil},
		"a like value":       {strings.Replace(saveMug, `{"product"`, `{"other":"blue mug","product"`, 1) + `}`, api.CodeValidation, nil},
		"another run":        {strings.Replace(saveMug, `run-done`, `run-none`, 1) + `}`, api.CodeSandboxDesktopRunNotFound, nil},
		"a failed run":       {saveMug + `}`, api.CodeBrowserRecipeRun, func() { store.run.State = api.SandboxDesktopRunFailed }},
		"a run off its goal": {saveMug + `}`, api.CodeBrowserRecipeRun, func() { store.run.GoalReached = new(bool) }},
		"a desktop's run":    {saveMug + `}`, api.CodeBrowserRecipeRun, func() { store.run.View = "" }},
		"a screenshots run":  {saveMug + `}`, api.CodeBrowserRecipeRun, func() { store.run.View = "screenshots" }},
		"one past the cap":   {saveMug + `}`, api.CodeAgentLimit, func() { store.saveErr = agentstore.ErrBrowserRecipesFull }},
		"switched off":       {saveMug + `}`, api.CodeBrowserRecipeUnavailable, func() { f.h.BrowserRecipes = false }},
	} {
		store.run, store.saveErr, f.h.BrowserRecipes = done, nil, true
		if tc.setup != nil {
			tc.setup()
		}
		if w := f.recipe((*sandboxes.Handler).SaveBrowserRecipe, http.MethodPost, "", tc.body); w.Code < 400 || !strings.Contains(w.Body.String(), `"`+tc.code+`"`) {
			t.Errorf("%s = %d %s, want %s", name, w.Code, w.Body, tc.code)
		}
	}
	f.h.BrowserRecipes = true
	if w := f.recipe((*sandboxes.Handler).DeleteBrowserRecipe, http.MethodDelete, "mug", ""); w.Code != http.StatusNoContent {
		t.Errorf("delete = %d %s", w.Code, w.Body)
	}
	if w := f.recipe((*sandboxes.Handler).GetBrowserRecipe, http.MethodGet, "mug", ""); w.Code != http.StatusNotFound {
		t.Errorf("a deleted recipe = %d %s", w.Code, w.Body)
	}
}

func TestRunABrowserRecipe(t *testing.T) {
	f, store := recipesFixture(t)
	if w := f.recipe((*sandboxes.Handler).SaveBrowserRecipe, http.MethodPost, "", saveMug+`}`); w.Code != http.StatusCreated {
		t.Fatalf("save = %d %s", w.Code, w.Body)
	}
	start := func(id, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/v1/runs", strings.NewReader(body))
		r.SetPathValue("id", id)
		r.Header.Set("Idempotency-Key", "k-1")
		w := httptest.NewRecorder()
		if id == "" {
			f.h.CreateBrowserRun(w, r, pro())
		} else {
			f.h.CreateRun(w, r, pro())
		}
		return w
	}
	const run = `{"recipe":"mug","inputs":{"product":"red & white cup"}`
	for _, id := range []string{"", "sbx-web"} {
		w := start(id, run+`,"skip_answer":true}`)
		if w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), `"recipe":{"name":"mug","revision":1`) {
			t.Fatalf("run on %q = %d %s", id, w.Code, w.Body)
		}
		req := store.created[len(store.created)-1]
		var steps []struct {
			Tool  string
			Input map[string]any
		}
		if err := json.Unmarshal(req.Replay, &steps); err != nil || len(steps) != 2 || steps[1].Input["text"] != "red & white cup" {
			t.Errorf("steps = %s, %v", req.Replay, err)
		}
		if req.Goal != "Find a red & white cup" || req.IntegrationID != recipeIntegration || req.Model != "claude-sonnet-5-6" ||
			req.Confirm != "ask" || req.View != "text" || !req.SkipAnswer || req.MaxSteps != api.SandboxDesktopRunDefaultSteps {
			t.Errorf("request = %+v", req)
		}
	}
	if store.startURL != "https://shop.example.com/" {
		t.Errorf("start_url = %q", store.startURL)
	}
	if w := start("", run+`,"model":"claude-opus-5-6"}`); w.Code != http.StatusAccepted || store.created[2].Model != "claude-opus-5-6" {
		t.Errorf("another model = %d %s", w.Code, w.Body)
	}
	for name, tc := range map[string]struct{ id, body, code string }{
		"a goal beside it":        {"", run + `,"goal":"x"}`, api.CodeValidation},
		"a start URL beside it":   {"", run + `,"start_url":"https://shop.example.com/x"}`, api.CodeValidation},
		"a missing input":         {"", `{"recipe":"mug"}`, api.CodeValidation},
		"an unknown input":        {"", `{"recipe":"mug","inputs":{"product":"x","size":"m"}}`, api.CodeValidation},
		"too few steps":           {"", run + `,"max_steps":2}`, api.CodeValidation},
		"an unknown recipe":       {"", `{"recipe":"cup"}`, api.CodeBrowserRecipeNotFound},
		"a desktop":               {"sbx-desk", run + `}`, api.CodeValidation},
		"inputs without a recipe": {"sbx-web", `{"goal":"x","inputs":{"a":"b"}}`, api.CodeValidation},
	} {
		if w := start(tc.id, tc.body); w.Code < 400 || !strings.Contains(w.Body.String(), `"`+tc.code+`"`) {
			t.Errorf("%s = %d %s, want %s", name, w.Code, w.Body, tc.code)
		}
	}
	f.h.BrowserRecipes = false
	if w := start("", run+`}`); !strings.Contains(w.Body.String(), api.CodeBrowserRecipeUnavailable) {
		t.Errorf("switched off = %d %s", w.Code, w.Body)
	}
}

func TestRunShowsHowItsRecipeWent(t *testing.T) {
	for want, run := range map[string]agentstore.SandboxDesktopRun{
		api.SandboxBrowserRecipeReplaying:   {State: api.SandboxDesktopRunActing},
		api.SandboxBrowserRecipeCompleted:   {State: api.SandboxDesktopRunSucceeded, Replay: agentstore.SandboxDesktopRunReplay{StopStep: 4}},
		api.SandboxBrowserRecipeTakenOver:   {State: api.SandboxDesktopRunThinking, Replay: agentstore.SandboxDesktopRunReplay{StopStep: 2, StopReason: "gone"}},
		api.SandboxBrowserRecipeInterrupted: {State: api.SandboxDesktopRunCancelled},
	} {
		run.Replay.Recipe, run.Replay.Total = "mug", 4
		got := sandboxes.RunView(run, nil).Recipe
		if got == nil || got.State != want || got.Steps != 4 || (got.StoppedAtStep != 0) != (want == api.SandboxBrowserRecipeTakenOver) {
			t.Errorf("%s = %+v", want, got)
		}
	}
	if got := sandboxes.RunView(agentstore.SandboxDesktopRun{}, nil).Recipe; got != nil {
		t.Errorf("a run of no recipe = %+v", got)
	}
}

// §2: a recipe that signs in says with which credential, and runs only where
// the session has one of that name.
func TestRecipeThatSignsIn(t *testing.T) {
	f, store := recipesFixture(t)
	f.h.Credentials, f.h.BrowserTypeSecret = true, true
	f.h.SealCredentials = func(ns string, plain []byte) ([]byte, error) { return append([]byte(ns+"|"), plain...), nil }
	store.steps[1].Content = json.RawMessage(`[{"type":"tool_use","id":"t2","name":"type_secret","input":{"ref":1,"name":"shop","submit":true}}]`)
	w := f.recipe((*sandboxes.Handler).SaveBrowserRecipe, http.MethodPost, "", `{"name":"signin","sandbox_id":"sbx-web","run_id":"run-done"}`)
	if w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), `"credentials":["shop"]`) {
		t.Fatalf("save = %d %s", w.Code, w.Body)
	}
	start := func(credentials string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		f.h.CreateBrowserRun(w, httptest.NewRequest(http.MethodPost, "/v1/browser-runs", strings.NewReader(`{"recipe":"signin"`+credentials+`}`)), pro())
		return w
	}
	const shop = `,"credentials":[{"use":"type","name":"shop","hosts":["shop.example.com"],"value":"hunter2-value"}]`
	if w := start(shop); w.Code != http.StatusAccepted || len(store.typed) != 1 {
		t.Errorf("with the credential = %d %s", w.Code, w.Body)
	}
	for name, given := range map[string]string{"without one": "", "with another": strings.Replace(shop, `"name":"shop"`, `"name":"mail"`, 1)} {
		if w := start(given); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "typed credential shop") {
			t.Errorf("%s = %d %s", name, w.Code, w.Body)
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/v1/sandboxes/sbx-web/runs", strings.NewReader(`{"recipe":"signin"}`))
	r.SetPathValue("id", "sbx-web")
	r.Header.Set("Idempotency-Key", "k-1")
	w = httptest.NewRecorder()
	if f.h.CreateRun(w, r, pro()); w.Code != http.StatusBadRequest || len(store.created) != 1 {
		t.Errorf("on a session without it = %d %s", w.Code, w.Body)
	}
}
