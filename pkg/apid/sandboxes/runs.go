package sandboxes

// Hosted computer-use runs (ADR-20261215080439 §1, §2, §7): apid records a
// run on a desktop session and cancels it; outboundd and agentd work it.
// GET long-polls with ?wait= until the run's state changes.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/desktoprun"
	"github.com/onebox-faas/faas/pkg/sandboxextract"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// RunStore records, reads and cancels desktop runs; *agentstore.Store
// implements it.
type RunStore interface {
	CreateSandboxDesktopRun(ctx context.Context, accountID, sessionID, key string, req api.SandboxDesktopRunRequest,
		typed []agentstore.SandboxDesktopRunTypedCredential, maxRuns, maxActive int) (string, bool, error)
	CreateSandboxWithRun(ctx context.Context, a agentstore.SandboxAdmission, req api.SandboxDesktopRunRequest,
		typed []agentstore.SandboxDesktopRunTypedCredential, startURL string, maxActive int) (agentstore.Sandbox, string, error)
	GetSandboxDesktopRun(ctx context.Context, accountID, sessionID, id string) (agentstore.SandboxDesktopRun, error)
	ListSandboxDesktopRuns(ctx context.Context, accountID, sessionID string, limit int) ([]agentstore.SandboxDesktopRun, error)
	SandboxDesktopRunSteps(ctx context.Context, runID string) ([]agentstore.SandboxDesktopRunStep, error)
	CancelSandboxDesktopRun(ctx context.Context, accountID, sessionID, id string) (bool, error)
	ActiveSandboxDesktopRun(ctx context.Context, sessionID string) (string, error)
	SandboxDesktopRunIntegration(ctx context.Context, accountID, integrationID string) (string, bool, error)
	BrowserSessionThread(ctx context.Context, accountID, id string) (agentstore.SandboxThread, error)
	RetainSandboxSnapshot(ctx context.Context, accountID, id string, until time.Time) error
}

// runRequestMaxBytes bounds a run request: the goal and the schema.
const runRequestMaxBytes = 64 << 10

// runListLimit is how many runs GET …/runs lists: a session's most.
var runListLimit = api.SandboxDesktopRunsPerSessionMax

func (h *Handler) runStore(w http.ResponseWriter) (RunStore, bool) {
	if !h.configured(w) {
		return nil, false
	}
	if !h.DesktopRuns && !h.BrowserRuns {
		api.WriteProblem(w, api.ErrSandboxDesktopRunUnavailable())
		return nil, false
	}
	store, ok := h.Store.(RunStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("desktop runs are unavailable on this control-plane host"))
		return nil, false
	}
	return store, true
}

// CreateRun handles POST /v1/sandboxes/{id}/runs.
func (h *Handler) CreateRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.runStore(w)
	if !ok {
		return
	}
	var body api.SandboxDesktopRunRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, runRequestMaxBytes) {
		return
	}
	sb, ok := h.executionSandbox(w, r, acct, "sandbox.run.session")
	if !ok {
		return
	}
	p := h.runSessionRefusal(r.Context(), store, acct, sb)
	if p == nil && !sb.Browser && body.Recipe != "" {
		p = api.ErrValidation("a recipe runs on a browser session")
	}
	if p == nil {
		_, p = h.applyRecipe(r.Context(), acct, &body)
	}
	if p == nil {
		p = h.runRequestRefusal(r.Context(), store, acct, sb, &body)
	}
	if p == nil {
		p = replayCredentialRefusal(body, h.sessionTypedCredentials(sb))
	}
	var key string
	if p == nil {
		key, p = actionIdempotencyKey(r)
	}
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	limit, maxActive := runsActiveMax(acct, sb)
	id, existing, err := store.CreateSandboxDesktopRun(r.Context(), acct.ID, sb.ID, key, body, h.sessionTypedCredentials(sb),
		api.SandboxDesktopRunsPerSessionMax, maxActive)
	if err != nil {
		api.WriteProblem(w, h.createRunProblem(acct, limit, maxActive, err))
		return
	}
	run, err := store.GetSandboxDesktopRun(r.Context(), acct.ID, sb.ID, id)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.run.get", err))
		return
	}
	view := RunView(run, nil)
	view.Existing = existing
	httpkit.WriteJSON(w, http.StatusAccepted, view)
}

// runsActiveMax is the plan's cap on active runs for a session of sb's
// kind, and its name (ADR-20261223230500 §7).
func runsActiveMax(acct state.Account, sb agentstore.Sandbox) (string, int) {
	if sb.Browser {
		return "SandboxBrowserRunsActiveMax", api.SandboxBrowserRunsActiveMax[acct.Plan.PlanIndex()]
	}
	return "SandboxDesktopRunsActiveMax", api.SandboxDesktopRunsActiveMax[acct.Plan.PlanIndex()]
}

// runSessionRefusal refuses a session that takes no runs: one that is
// neither a desktop nor a browser, one whose kind is switched off, or one
// an agent thread or an agent run drives.
func (h *Handler) runSessionRefusal(ctx context.Context, store RunStore, acct state.Account, sb agentstore.Sandbox) *api.Problem {
	switch {
	case sb.DesktopResolution == "" && !sb.Browser:
		return api.NewProblem(http.StatusConflict, api.CodeSandboxNotBrowser, "Not a browser or desktop session",
			"runs need a session created with browser: true or preset desktop").WithDocs(api.SandboxDesktopRunsDocsURL)
	case sb.Browser && !h.BrowserRuns:
		return api.ErrSandboxBrowserRunUnavailable()
	case !sb.Browser && !h.DesktopRuns:
		return api.ErrSandboxDesktopRunUnavailable()
	}
	th, err := store.BrowserSessionThread(ctx, acct.ID, sb.ID)
	switch {
	case err == nil && th.RunOpened:
		// ADR-20261027090016 amendment 4: only the run acts on its session.
		return api.NewProblem(http.StatusConflict, api.CodeSandboxAgentBrowser, "Agent session",
			"an agent run opened this session through the capability gateway; only that run acts on it")
	case err == nil && th.EndpointID != "":
		return api.NewProblem(http.StatusConflict, api.CodeSandboxAgentBrowser, "Agent session",
			"an agent thread opened this session with gregale_desktop or gregale_browser; only that thread acts on it")
	case err != nil && !errors.Is(err, agentstore.ErrNotFound):
		return h.problem(acct, "sandbox.run.thread", err)
	}
	return nil
}

// runRequestRefusal checks the body and the integration (§1).
func (h *Handler) runRequestRefusal(ctx context.Context, store RunStore, acct state.Account, sb agentstore.Sandbox,
	body *api.SandboxDesktopRunRequest) *api.Problem {
	validate := api.ValidateSandboxDesktopRunRequest
	if sb.Browser {
		validate = api.ValidateSandboxBrowserRunRequest
	} else if body.View != "" || body.Confirm != "" {
		return api.ErrValidation("view and confirm go with a browser session")
	}
	if refusal := validate(body); refusal != "" {
		return api.ErrValidation(refusal)
	}
	if p := compileRunSchema(body); p != nil {
		return p
	}
	provider, found, err := store.SandboxDesktopRunIntegration(ctx, acct.ID, body.IntegrationID)
	switch {
	case err != nil:
		return api.ErrCapacity("the run's AI integration could not be checked; retry")
	case !found:
		return api.ErrSandboxDesktopRunIntegration(body.IntegrationID, "is not one of this account's AI gateway integrations")
	case !desktoprun.Provider(provider):
		return api.ErrSandboxDesktopRunIntegration(body.IntegrationID, "is a "+provider+" integration")
	}
	return nil
}

// sessionTypedCredentials are the typed credentials a run on sb may enter:
// none while the session's kind has type_secret switched off.
func (h *Handler) sessionTypedCredentials(sb agentstore.Sandbox) []agentstore.SandboxDesktopRunTypedCredential {
	if sb.Browser && !h.BrowserTypeSecret {
		return nil
	}
	return runTypedCredentials(sb.Credentials)
}

// runTypedCredentials is what a run's model may know of a session's typed
// credentials: names, sites and TOTP flags.
func runTypedCredentials(creds []api.SandboxCredentialView) []agentstore.SandboxDesktopRunTypedCredential {
	var out []agentstore.SandboxDesktopRunTypedCredential
	for _, c := range creds {
		if c.Use == api.SandboxCredentialUseType && c.Name != "" {
			out = append(out, agentstore.SandboxDesktopRunTypedCredential{Name: c.Name, Hosts: c.Hosts, TOTP: c.TOTP})
		}
	}
	return out
}

func (h *Handler) createRunProblem(acct state.Account, limit string, maxActive int, err error) *api.Problem {
	active := (*agentstore.SandboxDesktopRunActiveError)(nil)
	busy := (*agentstore.SandboxDesktopRunsBusyError)(nil)
	switch {
	case errors.As(err, &active):
		return api.ErrSandboxDesktopRunActive(active.RunID)
	case errors.As(err, &busy):
		return api.ErrAgentLimit(acct.Plan, limit, maxActive, busy.Active+1)
	case errors.Is(err, agentstore.ErrSandboxDesktopRunsFull):
		return api.ErrAgentLimit(acct.Plan, "SandboxDesktopRunsPerSessionMax", api.SandboxDesktopRunsPerSessionMax,
			api.SandboxDesktopRunsPerSessionMax+1)
	case errors.Is(err, agentstore.ErrNotFound):
		return api.NewProblem(http.StatusConflict, api.CodeSandboxEnded, "Session ended",
			"the session ended; start a new session for a run")
	}
	return h.problem(acct, "sandbox.run.create", err)
}

// GetRun handles GET /v1/sandboxes/{id}/runs/{run_id}: ?wait= long-polls
// until the run's state changes, ?steps=1 adds the trace.
func (h *Handler) GetRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.runStore(w)
	if !ok {
		return
	}
	wait, p := runWait(r)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	sb, ok := h.readableSandbox(w, r, acct, "sandbox.run.session")
	if !ok {
		return
	}
	run, err := h.waitForRun(r.Context(), store, acct.ID, sb.ID, r.PathValue("run_id"), r.URL.Query().Get("state"), wait)
	if err != nil {
		api.WriteProblem(w, h.runProblem(acct, err))
		return
	}
	var steps []agentstore.SandboxDesktopRunStep
	if r.URL.Query().Get("steps") == "1" {
		if steps, err = store.SandboxDesktopRunSteps(r.Context(), run.ID); err != nil {
			api.WriteProblem(w, h.problem(acct, "sandbox.run.steps", err))
			return
		}
	}
	httpkit.WriteJSON(w, http.StatusOK, RunView(run, steps))
}

// runWait is ?wait=, up to api.SandboxActionWaitMaxSec.
func runWait(r *http.Request) (time.Duration, *api.Problem) {
	return actionWait(r)
}

// waitForRun reads the run until its state is no longer since (the state
// the caller last saw; empty for any), it ended, or wait passes.
func (h *Handler) waitForRun(ctx context.Context, store RunStore, accountID, sessionID, runID, since string,
	wait time.Duration) (agentstore.SandboxDesktopRun, error) {
	deadline := time.Now().Add(wait)
	for {
		run, err := store.GetSandboxDesktopRun(ctx, accountID, sessionID, runID)
		if err != nil || wait == 0 || api.SandboxDesktopRunEnded(run.State) || (since != "" && run.State != since) ||
			time.Now().After(deadline) {
			return run, err
		}
		select {
		case <-ctx.Done():
			return run, nil
		case <-time.After(actionWaitPoll * 4):
		}
	}
}

func (h *Handler) runProblem(acct state.Account, err error) *api.Problem {
	if errors.Is(err, agentstore.ErrNotFound) {
		return api.ErrSandboxDesktopRunNotFound()
	}
	return h.problem(acct, "sandbox.run.get", err)
}

// ListRuns handles GET /v1/sandboxes/{id}/runs.
func (h *Handler) ListRuns(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.runStore(w)
	if !ok {
		return
	}
	sb, ok := h.readableSandbox(w, r, acct, "sandbox.run.session")
	if !ok {
		return
	}
	runs, err := store.ListSandboxDesktopRuns(r.Context(), acct.ID, sb.ID, runListLimit)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.run.list", err))
		return
	}
	out := api.SandboxDesktopRunList{Runs: make([]api.SandboxDesktopRun, 0, len(runs))}
	for _, run := range runs {
		out.Runs = append(out.Runs, RunView(run, nil))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// CancelRun handles POST /v1/sandboxes/{id}/runs/{run_id}/cancel.
func (h *Handler) CancelRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.runStore(w)
	if !ok {
		return
	}
	sb, ok := h.executionSandbox(w, r, acct, "sandbox.run.session")
	if !ok {
		return
	}
	runID := r.PathValue("run_id")
	if _, err := store.CancelSandboxDesktopRun(r.Context(), acct.ID, sb.ID, runID); err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.run.cancel", err))
		return
	}
	// A run that already ended answers as it is.
	run, err := store.GetSandboxDesktopRun(r.Context(), acct.ID, sb.ID, runID)
	if err != nil {
		api.WriteProblem(w, h.runProblem(acct, err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, RunView(run, nil))
}

// RunView is a run as the API shows it (§7); steps, when given, are its
// trace.
func RunView(run agentstore.SandboxDesktopRun, steps []agentstore.SandboxDesktopRunStep) api.SandboxDesktopRun {
	base := "/v1/sandboxes/" + run.SessionID
	out := api.SandboxDesktopRun{ID: run.ID, SandboxID: run.SessionID, State: run.State, Goal: run.Goal, IntegrationID: run.IntegrationID,
		Model: run.Model, View: run.View, Confirm: run.Confirm, StartURL: run.StartURL, Schema: run.Schema, MaxSteps: run.MaxSteps, Steps: run.Steps, Answer: run.Answer, Data: run.Data, Usage: run.Usage,
		GoalReached: run.GoalReached, GoalProblem: run.GoalProblem,
		CreatedAt: run.CreatedAt, FinishedAt: run.FinishedAt, ResultURL: base + "/runs/" + run.ID,
		Recipe: runRecipeView(run)}
	runFilesView(&out, run)
	if run.ErrorCode != "" {
		out.Error = &api.SandboxDesktopRunError{Code: run.ErrorCode, Detail: run.ErrorDetail}
	}
	if run.State == api.SandboxDesktopRunWaitingForPerson && run.HelpAskedAt != nil {
		watch := "gregale sandbox session watch " + run.SessionID
		if run.View != "" { // Only a browser's run has a view.
			watch = "gregale sandbox browser watch " + run.SessionID + " --control"
		}
		out.Help = &api.SandboxDesktopRunHelp{Reason: run.HelpReason, AskedAt: *run.HelpAskedAt, Watch: watch}
	}
	for _, st := range steps {
		step := api.SandboxDesktopRunStep{N: st.N, Note: st.Note, AIRequestID: st.AIRequestID, Actions: []api.SandboxDesktopRunAction{}}
		for _, res := range st.Results {
			a := api.SandboxDesktopRunAction{Member: res.Member, Input: res.Input, Seq: res.Seq}
			if res.IsError {
				a.Error = res.Text
			}
			if res.ShotSeq > 0 {
				a.ScreenshotURL = base + "/actions/" + strconv.Itoa(res.ShotSeq) + "/screenshot"
			}
			step.Actions = append(step.Actions, a)
		}
		out.Trace = append(out.Trace, step)
	}
	return out
}

// compileRunSchema compiles a run's schema as outboundd will, so a schema
// the worker cannot use is refused here rather than failing the run.
func compileRunSchema(body *api.SandboxDesktopRunRequest) *api.Problem {
	if len(body.Schema) == 0 {
		return nil
	}
	if _, err := sandboxextract.CompileSchema(body.Schema); err != nil {
		return api.ErrValidation("schema " + err.Error())
	}
	return nil
}

// runActionRefusal refuses an actions API action on a desktop or browser
// session that a run drives (§6, ADR-20261223230500 §5). A browser's
// capture reads stay open.
func (h *Handler) runActionRefusal(ctx context.Context, store any, sb agentstore.Sandbox, kind string) *api.Problem {
	if sb.DesktopResolution == "" && !sb.Browser || sb.Browser && slices.Contains(api.SandboxBrowserCaptureKinds, kind) {
		return nil
	}
	runs, ok := store.(interface {
		ActiveSandboxDesktopRun(ctx context.Context, sessionID string) (string, error)
	})
	if !ok {
		return nil
	}
	active, err := runs.ActiveSandboxDesktopRun(ctx, sb.ID)
	if err != nil {
		return api.ErrCapacity("the session's runs could not be checked; retry")
	}
	if active != "" {
		return api.ErrSandboxDesktopRunActive(active)
	}
	return nil
}
