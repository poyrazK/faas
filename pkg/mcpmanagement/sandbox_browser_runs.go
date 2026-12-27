package mcpmanagement

// Browser runs in one call on the MCP server (ADR-20261223230500 §6): the
// caller gives a page and a goal, and Gregale opens a browser session, runs
// the model loop on it and closes it. The run is read and ended with the
// desktop run tools, by the session it names.

import (
	"context"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	browserRunStartTool = "gregale_start_sandbox_browser_run"
	// browserRunsCapability is a child of agents that apid also hides while
	// FAAS_SANDBOX_BROWSER_RUNS is off.
	browserRunsCapability = "browser-runs"
)

func init() {
	toolsetOf[browserRunStartTool] = ToolsetSandbox
	toolCapability[browserRunStartTool] = browserRunsCapability
	openWorldTools[browserRunStartTool] = true
}

type browserRunStartArgs struct {
	StartURL           string                     `json:"start_url,omitempty" jsonschema:"The http or https page the run starts at. Required without a recipe"`
	Goal               string                     `json:"goal,omitempty" jsonschema:"What the run is to get done on the site, in words. Required without a recipe"`
	IntegrationID      string                     `json:"integration_id,omitempty" jsonschema:"One of the account's Anthropic or OpenAI AI gateway integrations; the model is called through it. Required without a recipe, which has the saved run's"`
	Model              string                     `json:"model,omitempty" jsonschema:"The model, such as claude-sonnet-5-5. Required without a recipe, which has the saved run's"`
	Recipe             string                     `json:"recipe,omitempty" jsonschema:"Repeat this saved recipe instead of giving a goal. It has its own page, goal, schema, view and confirm: leave those out"`
	SkipAnswer         bool                       `json:"skip_answer,omitempty" jsonschema:"With a recipe: end after its last step, with no answer and no model call"`
	View               string                     `json:"view,omitempty" jsonschema:"What the model works from: text (default; page text and controls) or screenshots (needs a model that takes the computer toolset)"`
	Confirm            string                     `json:"confirm,omitempty" jsonschema:"ask (default) has a person confirm steps that are hard to undo; never lets the goal decide. Payments always need a person"`
	Schema             json.RawMessage            `json:"schema,omitempty" jsonschema:"The answer's JSON Schema (top level an object); a text answer without it"`
	MaxSteps           int                        `json:"max_steps,omitempty" jsonschema:"Model turns the run may take, 1-100 (default 40)"`
	BrowserProfile     string                     `json:"browser_profile,omitempty" jsonschema:"Start signed in from this saved browser profile"`
	BrowserProfileMode string                     `json:"browser_profile_mode,omitempty" jsonschema:"read_write (default) or read_only"`
	Credentials        []browserRunCredentialArgs `json:"credentials,omitempty" jsonschema:"Logins the run may type and never sees"`
	Record             bool                       `json:"record,omitempty" jsonschema:"Record the session"`
	SignedRequests     bool                       `json:"signed_requests,omitempty" jsonschema:"Sign the browser's requests as Gregale's, for sites that let known agents in (paid plans)"`
}

// browserRunCallArgs is one run; a batch and a schedule take the rest of it
// with inputs of their own shape.
type browserRunCallArgs struct {
	browserRunStartArgs
	Inputs map[string]string `json:"inputs,omitempty" jsonschema:"The recipe's inputs, each name with this run's value"`
}

// browserRunCredentialArgs names a stored login; a value is never given here.
type browserRunCredentialArgs struct {
	Name  string   `json:"name" jsonschema:"What the model asks for, e.g. shop-password: lower-case letters, digits, - and _"`
	Hosts []string `json:"hosts" jsonschema:"The sites whose pages it may be typed into, e.g. login.example.com"`
	Group string   `json:"group" jsonschema:"Secret group that holds the value"`
	Key   string   `json:"key" jsonschema:"Key of the value in the secret group"`
	TOTP  bool     `json:"totp,omitempty" jsonschema:"The value is a TOTP seed (base32): its current 6-digit code is typed"`
}

const browserRunStartDescription = "Give a website a goal and have Gregale do it: opens a browser session on start_url, runs a model on it, called " +
	"through one of the account's Anthropic or OpenAI AI gateway integrations (its provider bills that account), and closes the session when the " +
	"run ends. Answers at once with the queued run; follow it with gregale_get_sandbox_desktop_run and the run's sandbox_id and id, and end it " +
	"early with gregale_cancel_sandbox_desktop_run. For a sign-in without a credential, a code, a CAPTCHA, a payment or a step that is hard to undo " +
	"the run asks a person and waits (state waiting_for_person, up to 30 minutes). Use this instead of driving gregale_browser yourself when " +
	"the task needs many steps. With recipe it repeats a saved run without the model, which takes over when a step no longer fits the page."

func registerSandboxBrowserRuns(s *mcp.Server, m *management) {
	if m.sandboxAccess() != nil || !m.sandboxWrites() {
		return
	}
	registerTool(s, m, browserRunStartTool, browserRunStartDescription, false, func(ctx context.Context, a browserRunCallArgs) (any, error) {
		req, err := browserRunRequest(a.browserRunStartArgs, a.Inputs)
		if err != nil {
			return nil, err
		}
		if problem := api.ValidateSandboxBrowserRunCall(&req); problem != "" {
			return nil, invalid("invalid_argument", problem)
		}
		return m.client.StartSandboxBrowserRun(ctx, req)
	})
}

// browserRunRequest is a's run. The caller validates it.
func browserRunRequest(a browserRunStartArgs, inputs map[string]string) (api.SandboxBrowserRunRequest, error) {
	req := api.SandboxBrowserRunRequest{SandboxDesktopRunRequest: api.SandboxDesktopRunRequest{Goal: a.Goal, IntegrationID: a.IntegrationID,
		Model: a.Model, Schema: a.Schema, MaxSteps: a.MaxSteps, View: a.View, Confirm: a.Confirm,
		Recipe: a.Recipe, Inputs: inputs, SkipAnswer: a.SkipAnswer}, StartURL: a.StartURL, Record: a.Record, SignedRequests: a.SignedRequests}
	if a.BrowserProfile == "" && a.BrowserProfileMode != "" {
		return req, invalid("invalid_argument", "browser_profile_mode needs browser_profile")
	}
	if a.BrowserProfile != "" {
		req.BrowserProfile = &api.SandboxBrowserProfileRef{Name: a.BrowserProfile, Mode: a.BrowserProfileMode}
	}
	var err error
	if req.Credentials, err = runCredentials(a.Credentials); err != nil {
		return req, err
	}
	return req, nil
}

// runCredentials are the typed credentials of a run that opens its session.
func runCredentials(args []browserRunCredentialArgs) ([]api.SandboxCredential, error) {
	var out []api.SandboxCredential
	for _, c := range args {
		if c.Group == "" || c.Key == "" {
			return nil, invalid("invalid_argument", "each credential names a secret group and key; values are never given here")
		}
		out = append(out, api.SandboxCredential{Use: api.SandboxCredentialUseType, Name: c.Name, TOTP: c.TOTP,
			Hosts: c.Hosts, Secret: &api.SandboxCredentialSecret{Group: c.Group, Key: c.Key}})
	}
	return out, nil
}
