package api

// Recipes (ADR-20261226090000), batches and schedules (ADR-20261226110000) of
// browser runs.

import (
	"context"
	"net/url"
	"strconv"
	"strings"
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

// CreateSandboxBrowserRunBatch queues a run for each of req's inputs.
func (c *Client) CreateSandboxBrowserRunBatch(ctx context.Context, req SandboxBrowserRunBatchRequest) (SandboxBrowserRunBatch, error) {
	var out SandboxBrowserRunBatch
	return out, c.do(ctx, "POST", browserRunBatchesPath, req, &out)
}

// ListSandboxBrowserRunBatches lists the newest batches, without their
// items; schedule keeps the ones it started.
func (c *Client) ListSandboxBrowserRunBatches(ctx context.Context, schedule string) (SandboxBrowserRunBatchList, error) {
	path := browserRunBatchesPath
	if schedule != "" {
		path += "?" + url.Values{"schedule": {schedule}}.Encode()
	}
	var out SandboxBrowserRunBatchList
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetSandboxBrowserRunBatch reads a batch with the page of its items that
// follows after (NextAfter of the page before, 0 for the first).
func (c *Client) GetSandboxBrowserRunBatch(ctx context.Context, id string, after int) (SandboxBrowserRunBatch, error) {
	path := browserRunBatchesPath + "/" + url.PathEscape(id)
	if after > 0 {
		path += "?after=" + strconv.Itoa(after)
	}
	var out SandboxBrowserRunBatch
	return out, c.do(ctx, "GET", path, nil, &out)
}

// CancelSandboxBrowserRunBatch cancels a batch's waiting and active runs.
func (c *Client) CancelSandboxBrowserRunBatch(ctx context.Context, id string) (SandboxBrowserRunBatch, error) {
	var out SandboxBrowserRunBatch
	return out, c.do(ctx, "POST", browserRunBatchesPath+"/"+url.PathEscape(id)+"/cancel", nil, &out)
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
// batch, checked with its first inputs. It leaves r as it is.
func ValidateSandboxBrowserRunBatchCall(r SandboxBrowserRunBatchRequest) string {
	if problem := ValidateSandboxBrowserRunBatchInputs(r.Inputs, SandboxBrowserRunItemsWaitingMax[len(SandboxBrowserRunItemsWaitingMax)-1]); problem != "" {
		return problem
	}
	first := r.Run
	switch {
	case len(first.Inputs) > 0:
		return "a batch's inputs go beside run, one object for each run"
	case first.Recipe != "":
		first.Inputs = r.Inputs[0]
	default:
		for name, value := range r.Inputs[0] {
			first.Goal = strings.ReplaceAll(first.Goal, "{{"+name+"}}", value)
			first.StartURL = strings.ReplaceAll(first.StartURL, "{{"+name+"}}", url.QueryEscape(value))
		}
	}
	return ValidateSandboxBrowserRunCall(&first)
}
