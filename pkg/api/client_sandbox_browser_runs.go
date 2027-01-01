package api

// Recipes (ADR-20261226090000), batches and schedules (ADR-20261226110000) of
// browser runs.

import (
	"context"
	"net/url"
	"strconv"
)

const (
	browserRecipesPath      = "/v1/browser-recipes"
	browserRunBatchesPath   = "/v1/browser-run-batches"
	browserRunSchedulesPath = "/v1/browser-run-schedules"
)

// SaveSandboxBrowserRecipe saves a succeeded browser run under a name.
func (c *Client) SaveSandboxBrowserRecipe(ctx context.Context, req SandboxBrowserRecipeRequest) (SandboxBrowserRecipe, error) {
	var out SandboxBrowserRecipe
	return out, c.do(ctx, "POST", browserRecipesPath, req, &out)
}

// ListSandboxBrowserRecipes lists the account's recipes by name, without
// their steps.
func (c *Client) ListSandboxBrowserRecipes(ctx context.Context) (SandboxBrowserRecipeList, error) {
	var out SandboxBrowserRecipeList
	return out, c.do(ctx, "GET", browserRecipesPath, nil, &out)
}

// GetSandboxBrowserRecipe reads a recipe with its steps.
func (c *Client) GetSandboxBrowserRecipe(ctx context.Context, name string) (SandboxBrowserRecipe, error) {
	var out SandboxBrowserRecipe
	return out, c.do(ctx, "GET", browserRecipesPath+"/"+url.PathEscape(name), nil, &out)
}

// DeleteSandboxBrowserRecipe deletes a recipe.
func (c *Client) DeleteSandboxBrowserRecipe(ctx context.Context, name string) error {
	return c.do(ctx, "DELETE", browserRecipesPath+"/"+url.PathEscape(name), nil, nil)
}

// CreateSandboxBrowserRunBatch queues a run for each of req's inputs. The
// answer has no items; read them with GetSandboxBrowserRunBatch.
func (c *Client) CreateSandboxBrowserRunBatch(ctx context.Context, req SandboxBrowserRunBatchRequest) (SandboxBrowserRunBatch, error) {
	return c.runBatchWithoutItems(ctx, browserRunBatchesPath, req)
}

// runBatchWithoutItems posts to a route that answers with a page of items,
// which can be larger than a client reads.
func (c *Client) runBatchWithoutItems(ctx context.Context, path string, body any) (SandboxBrowserRunBatch, error) {
	var out SandboxBrowserRunBatch
	err := c.do(ctx, "POST", path+"?limit=1", body, &out)
	out.Items, out.NextAfter = nil, 0
	return out, err
}

// ListSandboxBrowserRunBatches lists the newest batches, without their
// items; schedule keeps the ones it started.
func (c *Client) ListSandboxBrowserRunBatches(ctx context.Context, schedule string) (SandboxBrowserRunBatchList, error) {
	return c.listRunBatches(ctx, browserRunBatchesPath, schedule)
}

func (c *Client) listRunBatches(ctx context.Context, path, schedule string) (SandboxBrowserRunBatchList, error) {
	if schedule != "" {
		path += "?" + url.Values{"schedule": {schedule}}.Encode()
	}
	var out SandboxBrowserRunBatchList
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetSandboxBrowserRunBatch reads a batch with at most limit of its items that
// follow after (NextAfter of the page before, 0 for the first). An answer has
// up to 64 KB, so a small limit keeps a page readable.
func (c *Client) GetSandboxBrowserRunBatch(ctx context.Context, id string, after, limit int) (SandboxBrowserRunBatch, error) {
	return c.getRunBatch(ctx, browserRunBatchesPath, id, after, limit)
}

func (c *Client) getRunBatch(ctx context.Context, path, id string, after, limit int) (SandboxBrowserRunBatch, error) {
	query := url.Values{"limit": {strconv.Itoa(limit)}}
	if after > 0 {
		query.Set("after", strconv.Itoa(after))
	}
	var out SandboxBrowserRunBatch
	return out, c.do(ctx, "GET", path+"/"+url.PathEscape(id)+"?"+query.Encode(), nil, &out)
}

// CancelSandboxBrowserRunBatch cancels a batch's waiting and active runs. The
// answer has no items.
func (c *Client) CancelSandboxBrowserRunBatch(ctx context.Context, id string) (SandboxBrowserRunBatch, error) {
	return c.runBatchWithoutItems(ctx, browserRunBatchesPath+"/"+url.PathEscape(id)+"/cancel", nil)
}

// PutSandboxBrowserRunSchedule saves a schedule, over one of the same name.
func (c *Client) PutSandboxBrowserRunSchedule(ctx context.Context, name string, req SandboxBrowserRunScheduleRequest) (SandboxBrowserRunSchedule, error) {
	var out SandboxBrowserRunSchedule
	return out, c.do(ctx, "PUT", browserRunSchedulesPath+"/"+url.PathEscape(name), req, &out)
}

// ListSandboxBrowserRunSchedules lists the account's schedules by name.
func (c *Client) ListSandboxBrowserRunSchedules(ctx context.Context) (SandboxBrowserRunScheduleList, error) {
	var out SandboxBrowserRunScheduleList
	return out, c.do(ctx, "GET", browserRunSchedulesPath, nil, &out)
}

// GetSandboxBrowserRunSchedule reads a schedule.
func (c *Client) GetSandboxBrowserRunSchedule(ctx context.Context, name string) (SandboxBrowserRunSchedule, error) {
	var out SandboxBrowserRunSchedule
	return out, c.do(ctx, "GET", browserRunSchedulesPath+"/"+url.PathEscape(name), nil, &out)
}

// DeleteSandboxBrowserRunSchedule deletes a schedule; runs it started go on.
func (c *Client) DeleteSandboxBrowserRunSchedule(ctx context.Context, name string) error {
	return c.do(ctx, "DELETE", browserRunSchedulesPath+"/"+url.PathEscape(name), nil, nil)
}

// ValidateSandboxBrowserRunCall says why POST /v1/browser-runs would refuse r
// before it reads the account's recipes, or "". It fills the defaults of a
// run with a goal; a recipe has its own.
func ValidateSandboxBrowserRunCall(r *SandboxBrowserRunRequest) string {
	if r.Recipe == "" {
		if len(r.Inputs) > 0 || r.SkipAnswer {
			return "inputs and skip_answer go with a recipe"
		}
		if problem := ValidateSandboxBrowserRunRequest(&r.SandboxDesktopRunRequest); problem != "" {
			return problem
		}
		return ValidateSandboxBrowserRunSession(r)
	}
	switch {
	case !ValidSandboxBrowserRecipeName(r.Recipe):
		return "recipe must be the name of a saved recipe"
	case r.Goal != "" || r.StartURL != "" || len(r.Schema) > 0 || r.View != "" || r.Confirm != "":
		return "a recipe has its own goal, start_url, schema, view and confirm; leave them out"
	}
	return ValidateSandboxBrowserRecipeInputs(r.Inputs)
}

// ValidateSandboxBrowserRunBatchCall is ValidateSandboxBrowserRunCall for a
// batch, checked with every run's inputs: apid checks only the first before it
// takes the batch. It leaves r as it is.
func ValidateSandboxBrowserRunBatchCall(r SandboxBrowserRunBatchRequest) string {
	if problem := ValidateSandboxBrowserRunBatchInputs(r.Inputs, SandboxBrowserRunItemsWaitingMax[len(SandboxBrowserRunItemsWaitingMax)-1]); problem != "" {
		return problem
	}
	if len(r.Run.Inputs) > 0 {
		return "a batch's inputs go beside run, one object for each run"
	}
	if r.Run.Recipe != "" {
		return ValidateSandboxBrowserRunCall(&r.Run) // The recipe checks its inputs.
	}
	for i, inputs := range r.Inputs {
		run := r.Run
		run.Goal = FillSandboxBrowserRunInputs(run.Goal, inputs)
		run.StartURL = FillSandboxBrowserRunInputs(run.StartURL, inputs)
		if problem := ValidateSandboxBrowserRunCall(&run); problem != "" {
			return "inputs[" + strconv.Itoa(i) + "]: " + problem
		}
	}
	return ""
}
