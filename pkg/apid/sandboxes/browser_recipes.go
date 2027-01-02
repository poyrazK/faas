package sandboxes

// Browser recipes (ADR-20261226090000): a succeeded browser run saved under
// a name, and the runs that repeat one. apid fills a recipe's inputs into
// the run at create; outboundd plays the steps.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/desktoprun"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// RecipeStore keeps browser recipes; *agentstore.Store implements it.
type RecipeStore interface {
	SaveBrowserRecipe(ctx context.Context, r agentstore.BrowserRecipe, replace bool, maxRecipes int) (agentstore.BrowserRecipe, error)
	GetBrowserRecipe(ctx context.Context, accountID, name string) (agentstore.BrowserRecipe, error)
	BrowserRecipes(ctx context.Context, accountID string, limit int) ([]agentstore.BrowserRecipe, error)
	DeleteBrowserRecipe(ctx context.Context, accountID, name string) error
}

// recipesListMax bounds one listing: Scale's SandboxBrowserRecipesMax.
var recipesListMax = api.SandboxBrowserRecipesMax[len(api.SandboxBrowserRecipesMax)-1]

func (h *Handler) recipes() (RecipeStore, *api.Problem) {
	if !h.BrowserRuns || !h.BrowserRecipes {
		return nil, api.ErrBrowserRecipeUnavailable()
	}
	store, ok := h.Store.(RecipeStore)
	if !ok {
		return nil, api.ErrCapacity("browser recipes are unavailable on this control-plane host")
	}
	return store, nil
}

func (h *Handler) recipeStore(w http.ResponseWriter) (RecipeStore, bool) {
	if !h.configured(w) {
		return nil, false
	}
	store, p := h.recipes()
	if p != nil {
		api.WriteProblem(w, p)
		return nil, false
	}
	return store, true
}

func (h *Handler) recipeProblem(acct state.Account, name string, err error) *api.Problem {
	limit := api.SandboxBrowserRecipesMax[acct.Plan.PlanIndex()]
	switch {
	case errors.Is(err, agentstore.ErrNotFound):
		return api.ErrBrowserRecipeNotFound(name)
	case errors.Is(err, agentstore.ErrBrowserRecipeExists):
		return api.ErrBrowserRecipeExists(name)
	case errors.Is(err, agentstore.ErrBrowserRecipesFull):
		return api.ErrAgentLimit(acct.Plan, "SandboxBrowserRecipesMax", limit, limit+1)
	}
	return h.problem(acct, "sandbox.browser_recipe", err)
}

// SaveBrowserRecipe handles POST /v1/browser-recipes (§1).
func (h *Handler) SaveBrowserRecipe(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.recipeStore(w)
	if !ok {
		return
	}
	runs, ok := h.runStore(w)
	if !ok {
		return
	}
	var body api.SandboxBrowserRecipeRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	if refusal := api.ValidateSandboxBrowserRecipeRequest(body); refusal != "" {
		api.WriteProblem(w, api.ErrValidation(refusal))
		return
	}
	// A recipe copies the run's steps, so its session's app access applies.
	sb, err := h.Store.Sandbox(r.Context(), acct.ID, body.SandboxID)
	if err != nil {
		api.WriteProblem(w, h.runProblem(acct, err))
		return
	}
	if prob := linkedAppAccess(r, acct, sb); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	recipe, p := h.recipeFromRun(r.Context(), runs, acct, body)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	saved, err := store.SaveBrowserRecipe(r.Context(), recipe, body.Replace, api.SandboxBrowserRecipesMax[acct.Plan.PlanIndex()])
	if err != nil {
		api.WriteProblem(w, h.recipeProblem(acct, body.Name, err))
		return
	}
	httpkit.WriteJSON(w, http.StatusCreated, recipeView(saved, true))
}

// recipeFromRun reads the run's steps as a recipe, its inputs' values
// replaced by their names (§1, §2).
func (h *Handler) recipeFromRun(ctx context.Context, runs RunStore, acct state.Account, body api.SandboxBrowserRecipeRequest) (agentstore.BrowserRecipe, *api.Problem) {
	run, err := runs.GetSandboxDesktopRun(ctx, acct.ID, body.SandboxID, body.RunID)
	if err != nil {
		return agentstore.BrowserRecipe{}, h.runProblem(acct, err)
	}
	switch {
	case run.View == "":
		return agentstore.BrowserRecipe{}, api.ErrBrowserRecipeRun("run " + run.ID + " drove a desktop; only a browser run saves as a recipe")
	case run.View != api.SandboxBrowserRunViewText:
		return agentstore.BrowserRecipe{}, api.ErrBrowserRecipeRun("run " + run.ID + " worked from screenshots, whose points do not repeat; run the goal with view text")
	case run.State != api.SandboxDesktopRunSucceeded:
		return agentstore.BrowserRecipe{}, api.ErrBrowserRecipeRun("run " + run.ID + " is " + run.State + "; only a succeeded run saves as a recipe")
	case run.GoalReached != nil && !*run.GoalReached:
		return agentstore.BrowserRecipe{}, api.ErrBrowserRecipeRun("run " + run.ID + " did not reach its goal; only a run that did saves as a recipe")
	}
	stored, err := runs.SandboxDesktopRunSteps(ctx, run.ID)
	if err != nil {
		return agentstore.BrowserRecipe{}, h.problem(acct, "sandbox.run.steps", err)
	}
	history := make([]desktoprun.Step, 0, len(stored))
	for _, st := range stored {
		step := desktoprun.Step{Content: st.Content}
		for _, res := range st.Results {
			step.Results = append(step.Results, desktoprun.Result{ToolUseID: res.ToolUseID, Toolset: res.Toolset, IsError: res.IsError, Text: res.Text})
		}
		history = append(history, step)
	}
	steps, err := desktoprun.NewRecipe(history)
	if err != nil {
		return agentstore.BrowserRecipe{}, api.ErrBrowserRecipeRun(err.Error())
	}
	if len(steps) > api.SandboxBrowserRecipeStepsMax {
		return agentstore.BrowserRecipe{}, api.ErrBrowserRecipeRun(fmt.Sprintf("run %s took %d steps; a recipe holds at most %d", run.ID, len(steps),
			api.SandboxBrowserRecipeStepsMax))
	}
	saved, unused := desktoprun.Recipe{Goal: run.Goal, StartURL: run.StartURL, Steps: steps}.Abstract(body.Inputs)
	if unused != "" {
		return agentstore.BrowserRecipe{}, api.ErrValidation("no step of the run used input " + unused +
			"'s value; give the value exactly as the run typed or opened it")
	}
	raw, err := json.Marshal(saved.Steps)
	if err != nil || len(raw) > api.SandboxBrowserRecipeStepsMaxBytes {
		return agentstore.BrowserRecipe{}, api.ErrBrowserRecipeRun("run " + run.ID + "'s steps are too large for a recipe")
	}
	return agentstore.BrowserRecipe{AccountID: acct.ID, Name: body.Name, Goal: saved.Goal, StartURL: saved.StartURL,
		IntegrationID: run.IntegrationID, Model: run.Model, Schema: run.Schema, Confirm: run.Confirm,
		Inputs: slices.Sorted(maps.Keys(body.Inputs)), Steps: raw, SourceRunID: run.ID}, nil
}

// ListBrowserRecipes handles GET /v1/browser-recipes.
func (h *Handler) ListBrowserRecipes(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.recipeStore(w)
	if !ok {
		return
	}
	list, err := store.BrowserRecipes(r.Context(), acct.ID, recipesListMax)
	if err != nil {
		api.WriteProblem(w, h.recipeProblem(acct, "", err))
		return
	}
	out := api.SandboxBrowserRecipeList{Recipes: make([]api.SandboxBrowserRecipe, 0, len(list))}
	for _, recipe := range list {
		out.Recipes = append(out.Recipes, recipeView(recipe, false))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetBrowserRecipe handles GET /v1/browser-recipes/{name}.
func (h *Handler) GetBrowserRecipe(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.recipeStore(w)
	if !ok {
		return
	}
	recipe, err := store.GetBrowserRecipe(r.Context(), acct.ID, r.PathValue("name"))
	if err != nil {
		api.WriteProblem(w, h.recipeProblem(acct, r.PathValue("name"), err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, recipeView(recipe, true))
}

// DeleteBrowserRecipe handles DELETE /v1/browser-recipes/{name}. Runs that
// started from the recipe go on.
func (h *Handler) DeleteBrowserRecipe(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.recipeStore(w)
	if !ok {
		return
	}
	if err := store.DeleteBrowserRecipe(r.Context(), acct.ID, r.PathValue("name")); err != nil {
		api.WriteProblem(w, h.recipeProblem(acct, r.PathValue("name"), err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func recipeView(r agentstore.BrowserRecipe, steps bool) api.SandboxBrowserRecipe {
	var list []desktoprun.RecipeStep
	_ = json.Unmarshal(r.Steps, &list)
	out := api.SandboxBrowserRecipe{Name: r.Name, Revision: r.Revision, Goal: r.Goal, StartURL: r.StartURL, IntegrationID: r.IntegrationID,
		Model: r.Model, Schema: r.Schema, Confirm: r.Confirm, Inputs: append([]string{}, r.Inputs...), StepCount: len(list), Credentials: desktoprun.RecipeCredentials(list),
		SourceRunID: r.SourceRunID, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
	if steps {
		out.Steps = r.Steps
	}
	return out
}

// applyRecipe turns a request that names a recipe into the run it stands
// for (§3): the recipe's goal, schema and rule, and its steps with the
// inputs filled in. startURL is the recipe's first page. A request without
// one is left as it is.
func (h *Handler) applyRecipe(ctx context.Context, acct state.Account, body *api.SandboxDesktopRunRequest) (startURL string, p *api.Problem) {
	if body.Recipe == "" {
		if len(body.Inputs) > 0 || body.SkipAnswer {
			return "", api.ErrValidation("inputs and skip_answer go with a recipe")
		}
		return "", nil
	}
	store, p := h.recipes()
	if p != nil {
		return "", p
	}
	if body.Goal != "" || len(body.Schema) > 0 || body.View != "" || body.Confirm != "" {
		return "", api.ErrValidation("a run of a recipe takes the recipe's goal, schema, view and confirm; leave them out")
	}
	if refusal := api.ValidateSandboxBrowserRecipeInputs(body.Inputs); refusal != "" {
		return "", api.ErrValidation(refusal)
	}
	recipe, err := store.GetBrowserRecipe(ctx, acct.ID, body.Recipe)
	if err != nil {
		return "", h.recipeProblem(acct, body.Recipe, err)
	}
	if given := slices.Sorted(maps.Keys(body.Inputs)); !slices.Equal(given, recipe.Inputs) {
		if len(recipe.Inputs) == 0 {
			return "", api.ErrValidation("recipe " + recipe.Name + " takes no inputs")
		}
		return "", api.ErrValidation("recipe " + recipe.Name + " takes exactly these inputs: " + strings.Join(recipe.Inputs, ", "))
	}
	saved := desktoprun.Recipe{Goal: recipe.Goal, StartURL: recipe.StartURL}
	if err := json.Unmarshal(recipe.Steps, &saved.Steps); err != nil {
		return "", api.ErrCapacity("the recipe could not be read; retry")
	}
	run := saved.Render(body.Inputs)
	if body.Replay, err = json.Marshal(run.Steps); err != nil {
		return "", api.ErrCapacity("the recipe could not be read; retry")
	}
	body.Goal, body.Schema, body.Confirm, body.View = run.Goal, recipe.Schema, recipe.Confirm, api.SandboxBrowserRunViewText
	body.RecipeRevision = recipe.Revision
	if body.IntegrationID == "" {
		body.IntegrationID = recipe.IntegrationID
	}
	if body.Model == "" {
		body.Model = recipe.Model
	}
	switch {
	case body.MaxSteps == 0:
		// Room for the waits of a slow page and for the model to finish.
		body.MaxSteps = min(max(api.SandboxDesktopRunDefaultSteps, 2*len(run.Steps)+20), api.SandboxDesktopRunMaxSteps)
	case body.MaxSteps <= len(run.Steps):
		return "", api.ErrValidation(fmt.Sprintf("max_steps must be more than the recipe's %d steps, or omitted", len(run.Steps)))
	}
	return run.StartURL, nil
}

// replayCredentialRefusal refuses a repeat whose steps sign in with a typed
// credential the session does not have, or nil.
func replayCredentialRefusal(body api.SandboxDesktopRunRequest, typed []agentstore.SandboxDesktopRunTypedCredential) *api.Problem {
	if body.Recipe == "" {
		return nil
	}
	var steps []desktoprun.RecipeStep
	if json.Unmarshal(body.Replay, &steps) != nil {
		return api.ErrCapacity("the recipe could not be read; retry")
	}
	for _, name := range desktoprun.RecipeCredentials(steps) {
		if !slices.ContainsFunc(typed, func(c agentstore.SandboxDesktopRunTypedCredential) bool { return c.Name == name }) {
			return api.ErrValidation("recipe " + body.Recipe + " signs in with typed credential " + name + "; give the session a credential of that name")
		}
	}
	return nil
}

// runRecipeView is a run's repeat of a recipe as the API shows it (§4).
func runRecipeView(run agentstore.SandboxDesktopRun) *api.SandboxBrowserRunRecipe {
	r := run.Replay
	if r.Recipe == "" {
		return nil
	}
	out := &api.SandboxBrowserRunRecipe{Name: r.Recipe, Revision: r.Revision, Steps: r.Total, State: api.SandboxBrowserRecipeReplaying}
	switch {
	case r.StopStep > 0 && r.StopReason == "":
		out.State = api.SandboxBrowserRecipeCompleted
	case r.StopStep > 0:
		out.State, out.StoppedAtStep, out.Reason = api.SandboxBrowserRecipeTakenOver, r.StopStep, r.StopReason
	case api.SandboxDesktopRunEnded(run.State):
		out.State = api.SandboxBrowserRecipeInterrupted
	}
	return out
}
