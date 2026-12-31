package journeys

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	browserRunPriceModel = "claude-e2e-browser-price"
	browserRecipePageURL = "https://example.com/gregale-e2e-recipe"
	// browserBatchWait covers a batch whose runs wait for the plan's places.
	browserBatchWait = 8 * time.Minute
)

// browserRecipePage prices ?item= at 3 each. Its button says look.
func browserRecipePage(look string) string {
	return `<!doctype html><title>Prices</title><form id=f><input id=q aria-label="Quantity"></form><button id=b type=button>` + look +
		`</button><p id=o></p><script>const item=new URLSearchParams(location.search).get('item');` +
		`b.onclick=()=>{o.textContent='Total for '+item+': '+3*Number(q.value)}</script>`
}

// TestSandboxBrowserRecipes repeats a browser run without the model
// (ADR-20261226090000), as a batch and on a schedule (ADR-20261226110000).
// The model is the shared probe's stand-in, and the page is mocked.
//
//   - a run is saved as a recipe and repeated with other inputs; the model is
//     called once, for the answer
//   - when the page changes the model takes over at that step, and its run is
//     saved over the recipe
//   - a batch answers for each of its inputs; a cancelled one ends its runs
//   - a schedule runs the recipe when due, with no model call
//   - a recipe that signs in keeps the login's name only: it is refused without
//     one of that name, and types the value its own run was given
func TestSandboxBrowserRecipes(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &browserRecipesJourney{browserRunsJourney: browserRunsJourney{desktopRunsJourney: desktopRunsJourney{
		sandboxJourney: sandboxJourney{tg: tg, label: tg.slug("sbxbrr"), top: t}, marker: "e2e-marker-" + randomHex(t, 12)},
		value: "E2e-" + tg.slug("pw") + "-&<9"}, name: tg.slug("price")}
	s := newStory(t)
	if !s.step("connect_model", j.connectBrowserModel) {
		return
	}
	if !s.step("save_a_run_as_a_recipe", j.save) {
		return
	}
	if !j.saved {
		t.Skip("browser recipes are not offered here")
	}
	s.check("repeat_with_other_inputs", j.repeat)
	if s.step("model_takes_over_on_a_changed_page", j.takeOver) {
		s.check("batch", j.batch)
		s.check("cancel_a_batch", j.cancelBatch)
		s.check("schedule", j.schedule)
	}
	s.check("recipe_signs_in", j.signInAgain)
	s.check("remove_the_recipe", j.remove)
}

type browserRecipesJourney struct {
	browserRunsJourney
	name  string
	saved bool
}

func recipeInputs(item, quantity string) map[string]string {
	return map[string]string{"item": item, "quantity": quantity}
}

// repeatBody repeats the recipe on the page whose button says look.
func (j *browserRecipesJourney) repeatBody(look string) map[string]any {
	return map[string]any{"recipe": j.name, "request_rules": recipePageRules(look), "labels": map[string]string{"e2ej": j.label}}
}

func recipePageRules(look string) []map[string]any {
	return []map[string]any{{"id": "page", "url": browserRecipePageURL + "*", "action": "mock", "status": 200,
		"headers": map[string]string{"Content-Type": "text/html"}, "body": browserRecipePage(look)}}
}

// call sends a request that must succeed and reads its answer into out.
func (j *browserRecipesJourney) call(t *testing.T, method, path string, body, out any) {
	t.Helper()
	res := j.tg.apiCall(method, path, body, j.key)
	if code := problemCode(res.body); code == "browser_recipe_unavailable" || code == "browser_run_batches_unavailable" {
		t.Skipf("not offered here: %s", tail(string(res.body), 300))
	}
	if res.err != nil || res.status/100 != 2 {
		t.Fatalf("%s %s: %s", method, path, j.tg.redact(res.String()))
	}
	if out != nil {
		if err := json.Unmarshal(res.body, out); err != nil {
			t.Fatalf("%s %s: %v: %s", method, path, err, tail(string(res.body), 500))
		}
	}
}

// run starts a run and waits for its end.
func (j *browserRecipesJourney) run(t *testing.T, body map[string]any) browserRunView {
	t.Helper()
	began := time.Now()
	res := j.tg.apiCall(http.MethodPost, "/v1/browser-runs", body, j.key)
	if res.err != nil || res.status != http.StatusAccepted {
		j.skipUnavailable(t, res)
		if code := problemCode(res.body); code == "sandbox_desktop_run_unavailable" || code == "sandbox_unsupported" ||
			code == "agent_limit" || notReleased(code, res.body) {
			t.Skipf("not offered here: %s", tail(string(res.body), 300))
		}
		t.Fatalf("start the run: %s", j.tg.redact(res.String()))
	}
	started := browserRunFrom(t, res.body)
	j.closeLater(started)
	done := j.ended(t, started)
	t.Logf("run %s: %s, %d steps, %d model calls, %.1f s", done.ID, done.State, done.Steps, done.Usage.Calls, time.Since(began).Seconds())
	return done
}

// answered checks a run's answer, which the stand-in reads off the page.
func (j *browserRecipesJourney) answered(t *testing.T, run browserRunView, total string) {
	t.Helper()
	if want := j.marker + " " + total; run.State != "succeeded" || run.Answer != want {
		t.Fatalf("run %s ended %s with %q, want %q; error %+v; recipe %+v", run.ID, run.State, run.Answer, want, run.Error, run.Recipe)
	}
}

type browserRecipeView struct {
	Revision  int             `json:"revision"`
	StepCount int             `json:"step_count"`
	StartURL  string          `json:"start_url"`
	Creds     []string        `json:"credentials"`
	Goal      string          `json:"goal"`
	Steps     json.RawMessage `json:"steps"`
}

func (j *browserRecipesJourney) saveRun(t *testing.T, run browserRunView, inputs map[string]string, extra ...string) browserRecipeView {
	t.Helper()
	return j.saveAs(t, j.name, run, append([]string{"--input", "item=" + inputs["item"], "--input", "quantity=" + inputs["quantity"]}, extra...)...)
}

func (j *browserRecipesJourney) saveAs(t *testing.T, name string, run browserRunView, flags ...string) browserRecipeView {
	t.Helper()
	res := j.tg.run(t, time.Minute, append([]string{"sandbox", "browser", "recipes", "create", name, run.SandboxID, run.ID}, flags...)...)
	if strings.Contains(res.problem(), "browser_recipe_unavailable") {
		t.Skipf("not offered here: %s", res.problem())
	}
	var recipe browserRecipeView
	if err := json.Unmarshal(res.stdout, &recipe); res.exit != 0 || err != nil {
		t.Fatalf("save the recipe: exit %d, %v: %s", res.exit, err, res.problem())
	}
	return recipe
}

func (j *browserRecipesJourney) save(t *testing.T) {
	inputs := recipeInputs("tea", "12")
	body := j.body(browserRunPriceModel, browserRecipePageURL+"?item=tea")
	body["goal"] = "Play the script for " + j.marker + ". Find what 12 of tea cost."
	body["request_rules"] = recipePageRules("Show price")
	run := j.run(t, body)
	j.answered(t, run, "Total for tea: 36")
	recipe := j.saveRun(t, run, inputs)
	j.top.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/browser-recipes/"+j.name, nil, j.key) })
	if recipe.Revision != 1 || recipe.StepCount != 3 || recipe.StartURL != browserRecipePageURL+"?item={{item:query}}" ||
		!strings.Contains(recipe.Goal, "what {{quantity}} of {{item}} cost") {
		t.Fatalf("saved recipe: %+v %s", recipe, recipe.Steps)
	}
	j.saved = true
}

func (j *browserRecipesJourney) repeat(t *testing.T) {
	body := j.repeatBody("Show price")
	body["inputs"] = recipeInputs("coffee", "7")
	run := j.run(t, body)
	j.answered(t, run, "Total for coffee: 21")
	if run.Usage.Calls != 1 || run.Recipe == nil || run.Recipe.State != "completed" || run.Recipe.Revision != 1 {
		t.Errorf("the repeat took %d model calls, recipe %+v; want 1 call and every step run", run.Usage.Calls, run.Recipe)
	}
}

func (j *browserRecipesJourney) takeOver(t *testing.T) {
	body := j.repeatBody("Get price")
	inputs := recipeInputs("milk", "4")
	body["inputs"] = inputs
	run := j.run(t, body)
	j.answered(t, run, "Total for milk: 12")
	if run.Recipe == nil || run.Recipe.State != "model_took_over" || run.Recipe.StoppedAtStep != 3 || run.Recipe.Reason == "" {
		t.Fatalf("the repeat on the changed page: recipe %+v, want model_took_over at step 3", run.Recipe)
	}
	if recipe := j.saveRun(t, run, inputs, "--replace"); recipe.Revision != 2 || recipe.StepCount != 3 ||
		!strings.Contains(string(recipe.Steps), "Get price") || strings.Contains(string(recipe.Steps), "Show price") {
		t.Fatalf("recipe saved over: %+v %s", recipe, recipe.Steps)
	}
}

type browserBatchView struct {
	ID       string `json:"id"`
	State    string `json:"state"`
	Schedule string `json:"schedule"`
	Runs     struct {
		Waiting   int `json:"waiting"`
		Active    int `json:"active"`
		Succeeded int `json:"succeeded"`
		Failed    int `json:"failed"`
		Cancelled int `json:"cancelled"`
	} `json:"runs"`
	Items []struct {
		State     string          `json:"state"`
		SandboxID string          `json:"sandbox_id"`
		RunID     string          `json:"run_id"`
		Answer    string          `json:"answer"`
		Error     json.RawMessage `json:"error"`
	} `json:"items"`
}

func (j *browserRecipesJourney) startBatch(t *testing.T, run map[string]any, inputs []map[string]string) browserBatchView {
	t.Helper()
	var b browserBatchView
	j.call(t, http.MethodPost, "/v1/browser-run-batches", map[string]any{"run": run, "inputs": inputs}, &b)
	j.top.Cleanup(func() { j.tg.apiCall(http.MethodPost, "/v1/browser-run-batches/"+b.ID+"/cancel", nil, j.key) })
	return b
}

func (j *browserRecipesJourney) waitBatch(t *testing.T, id, what string, done func(browserBatchView) bool) browserBatchView {
	t.Helper()
	var b browserBatchView
	eventually(t, what, browserBatchWait, 2*time.Second, func() (bool, string) {
		b = browserBatchView{}
		j.call(t, http.MethodGet, "/v1/browser-run-batches/"+url.PathEscape(id), nil, &b)
		return done(b), fmt.Sprintf("%s %+v", b.State, b.Runs)
	})
	return b
}

func batchFinished(b browserBatchView) bool { return b.State == "finished" }

func (j *browserRecipesJourney) batch(t *testing.T) {
	b := j.startBatch(t, j.repeatBody("Get price"), []map[string]string{
		recipeInputs("rice", "2"), recipeInputs("green tea", "5"), recipeInputs("oats", "7")})
	b = j.waitBatch(t, b.ID, "the batch's end", batchFinished)
	want := []string{"Total for rice: 6", "Total for green tea: 15", "Total for oats: 21"}
	if b.Runs.Succeeded != len(want) || len(b.Items) != len(want) {
		t.Fatalf("batch: %+v", b)
	}
	for i, total := range want {
		if got := b.Items[i].Answer; got != j.marker+" "+total {
			t.Errorf("item %d answered %q, want %q", i+1, got, j.marker+" "+total)
		}
	}
}

func (j *browserRecipesJourney) cancelBatch(t *testing.T) {
	run := j.body(browserRunSlowModel, "https://example.com/?n={{n}}")
	b := j.startBatch(t, run, []map[string]string{{"n": "1"}, {"n": "2"}})
	j.waitBatch(t, b.ID, "the batch's first run", func(b browserBatchView) bool { return b.Runs.Active > 0 })
	j.tg.ok(t, time.Minute, "sandbox", "browser", "batches", "cancel", b.ID)
	b = j.waitBatch(t, b.ID, "the cancelled batch's end", batchFinished)
	if b.Runs.Cancelled != 2 {
		t.Fatalf("cancelled batch: %+v", b)
	}
	for _, item := range b.Items {
		if item.SandboxID != "" {
			j.closed(t, browserRunView{SandboxID: item.SandboxID})
		}
	}
}

func (j *browserRecipesJourney) schedule(t *testing.T) {
	run := j.repeatBody("Get price")
	run["inputs"], run["skip_answer"] = recipeInputs("jam", "9"), true
	// Once an hour, and next in one to two minutes.
	due := time.Now().UTC().Add(2 * time.Minute)
	path := "/v1/browser-run-schedules/" + j.name
	var saved struct {
		NextRunAt time.Time `json:"next_run_at"`
		LastError string    `json:"last_error"`
	}
	j.call(t, http.MethodPut, path, map[string]any{"cron": fmt.Sprintf("%d * * * *", due.Minute()), "run": run}, &saved)
	j.top.Cleanup(func() { j.tg.apiCall(http.MethodDelete, path, nil, j.key) })
	if wait := time.Until(saved.NextRunAt); wait <= 0 || wait > 3*time.Minute {
		t.Fatalf("the schedule runs next at %s, want within two minutes", saved.NextRunAt)
	}
	var list struct {
		Batches []browserBatchView `json:"batches"`
	}
	eventually(t, "the schedule's run", 5*time.Minute, 5*time.Second, func() (bool, string) {
		j.call(t, http.MethodGet, "/v1/browser-run-batches?schedule="+j.name, nil, &list)
		if len(list.Batches) == 0 {
			j.call(t, http.MethodGet, path, nil, &saved)
		}
		return len(list.Batches) > 0, "nothing started; last_error " + saved.LastError
	})
	j.tg.ok(t, time.Minute, "sandbox", "browser", "schedules", "rm", j.name)
	b := j.waitBatch(t, list.Batches[0].ID, "the scheduled run's end", batchFinished)
	if b.Schedule != j.name || b.Runs.Succeeded != 1 || len(b.Items) != 1 {
		t.Fatalf("scheduled batch: %+v", b)
	}
	done := j.read(t, browserRunView{desktopRunView: desktopRunView{ID: b.Items[0].RunID}, SandboxID: b.Items[0].SandboxID})
	if done.Usage.Calls != 0 || done.Recipe == nil || done.Recipe.State != "completed" || done.Recipe.Revision != 2 {
		t.Errorf("the scheduled run took %d model calls, recipe %+v; want none and every step run", done.Usage.Calls, done.Recipe)
	}
}

// signInAgain saves a run that typed a login, and repeats it with another
// value under the same name: the page proves which one was typed.
func (j *browserRecipesJourney) signInAgain(t *testing.T) {
	body := j.body(browserRunSignInModel, browserRunPageURL)
	body["credentials"], body["request_rules"] = signInLogin(j.value), signInRules()
	run := j.run(t, body)
	j.answered(t, run, signedInText(j.value))

	name := j.tg.slug("login")
	recipe := j.saveAs(t, name, run)
	j.top.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/browser-recipes/"+name, nil, j.key) })
	if recipe.StepCount != 2 || !slices.Equal(recipe.Creds, []string{"e2e-login"}) {
		t.Fatalf("saved recipe: %d steps, credentials %q, want 2 steps that name e2e-login", recipe.StepCount, recipe.Creds)
	}
	var stored json.RawMessage
	j.call(t, http.MethodGet, "/v1/browser-recipes/"+name, nil, &stored)
	if !strings.Contains(string(stored), "type_secret") || carriesAny(stored, j.value) {
		t.Fatalf("the stored recipe has no type_secret step or carries the login's value: %s", j.tg.redact(tail(string(stored), 500)))
	}

	again := map[string]any{"recipe": name, "request_rules": signInRules(), "labels": map[string]string{"e2ej": j.label}}
	res := j.tg.apiCall(http.MethodPost, "/v1/browser-runs", again, j.key)
	if res.err == nil && res.status/100 == 2 {
		j.closeLater(browserRunFrom(t, res.body))
	}
	if problemCode(res.body) != "validation_failed" || !strings.Contains(string(res.body), "e2e-login") {
		t.Errorf("a repeat without the login answered %s, want a refusal that names e2e-login", j.tg.redact(res.String()))
	}

	other := "Other-" + randomHex(t, 9)
	j.tg.addSensitive(other)
	again["credentials"] = signInLogin(other)
	j.others = append(j.others, other) // read fails a run that carries either
	run = j.run(t, again)
	j.answered(t, run, signedInText(other))
	if run.Usage.Calls != 1 || run.Recipe == nil || run.Recipe.State != "completed" {
		t.Errorf("the repeat took %d model calls, recipe %+v; want 1 call and every step run", run.Usage.Calls, run.Recipe)
	}
}

func (j *browserRecipesJourney) remove(t *testing.T) {
	j.tg.ok(t, time.Minute, "sandbox", "browser", "recipes", "rm", j.name)
	res := j.tg.apiCall(http.MethodGet, "/v1/browser-recipes/"+j.name, nil, j.key)
	if res.status != http.StatusNotFound || problemCode(res.body) != "browser_recipe_not_found" {
		t.Errorf("after rm the recipe answers %s", j.tg.redact(res.String()))
	}
}
