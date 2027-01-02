package webagents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/webagents"
	"github.com/onebox-faas/faas/pkg/webagent"
)

// testsPath is where an agent is told about a run (its tests.js).
const testsPath = "/v1/tests"

// refuseRun answers for a run that cannot start or go on.
func refuseRun(err error) *api.Problem {
	switch {
	case errors.Is(err, store.ErrNoTests):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "No tests", "this agent has no tests yet; add a question first")
	case errors.Is(err, store.ErrRunActive):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Tests are running", "an earlier run of this agent's tests is not finished")
	case errors.Is(err, store.ErrRunOver):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "The run is over", "this run takes no more results")
	case errors.Is(err, store.ErrTooManyRuns):
		return api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Too many test runs",
			fmt.Sprintf("an account may test its agents %d times an hour; try again later", api.WebAgentTestRunsPerHour)).WithHeader("Retry-After", "600")
	}
	return nil
}

// Tests handles GET /v1/apps/{slug}/web-agent/tests.
func (h *Handler) Tests(w http.ResponseWriter, r *http.Request, _ state.Account, app state.App) {
	tests, err := h.Store.Tests(r.Context(), app.ID)
	if err != nil {
		h.fail(w, r, "read tests", err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.WebAgentTestList{Items: tests})
}

// SetTests handles PUT /v1/apps/{slug}/web-agent/tests.
func (h *Handler) SetTests(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	var req api.WebAgentTestList
	if !httpkit.DecodeJSONLimit(w, r, &req, maxBody) {
		return
	}
	if req.Items == nil {
		req.Items = []api.WebAgentTest{}
	}
	err := checkTests(req.Items)
	if err == nil {
		err = h.Store.SetTests(r.Context(), app.ID, req.Items)
	}
	if err != nil {
		h.fail(w, r, "change tests", err)
		return
	}
	h.Audit(r.Context(), "web_agent.tests_changed", acct.ID, map[string]any{"app_id": app.ID, "tests": len(req.Items)})
	httpkit.WriteJSON(w, http.StatusOK, req)
}

func checkTests(tests []api.WebAgentTest) error {
	if len(tests) > api.WebAgentTestsMax {
		return invalid("items has %d tests; the limit is %d", len(tests), api.WebAgentTestsMax)
	}
	seen := map[string]bool{}
	for i := range tests {
		t := &tests[i]
		t.Question, t.Expect = strings.TrimSpace(t.Question), strings.TrimSpace(t.Expect)
		if t.Question == "" {
			return invalid("items[%d] needs a question", i)
		}
		if seen[t.Question] {
			return invalid("items has the question %q twice", t.Question)
		}
		seen[t.Question] = true
		for name, text := range map[string]string{"question": t.Question, "expect": t.Expect} {
			if len(text) > api.WebAgentTestTextMaxBytes {
				return invalid("items[%d].%s is %d bytes; the limit is %d", i, name, len(text), api.WebAgentTestTextMaxBytes)
			}
			if err := checkText(fmt.Sprintf("items[%d].%s", i, name), text, false); err != nil {
				return err
			}
		}
	}
	return nil
}

// StartTest handles POST /v1/apps/{slug}/web-agent/test-runs.
func (h *Handler) StartTest(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	var req api.StartWebAgentTestRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, maxBody) {
		return
	}
	run, err := h.startTest(r, acct, app, req)
	if err != nil {
		h.fail(w, r, "start tests", err)
		return
	}
	h.Audit(r.Context(), "web_agent.tests_started", acct.ID, map[string]any{"app_id": app.ID, "run_id": run.ID, "publish": run.Publish})
	h.answerRun(w, r, http.StatusAccepted, run)
}

func (h *Handler) startTest(r *http.Request, acct state.Account, app state.App, req api.StartWebAgentTestRequest) (store.Run, error) {
	// The agent is told through an async call, which is what a plan needs.
	if limits, ok := api.LimitsFor(acct.Plan); !ok || !limits.AsyncInvokeAllowed {
		return store.Run{}, refuse(http.StatusPaymentRequired, api.CodePlanFeatureGated, "Plan doesn't include agent tests",
			fmt.Sprintf("the %s plan doesn't include tests of an agent; upgrade to Hobby or higher", acct.Plan))
	}
	change, err := settingsChange(req.Settings)
	if err != nil {
		return store.Run{}, err
	}
	client, ctx := h.client(r), r.Context()
	address, err := agentURL(ctx, client, app.Slug)
	if err != nil {
		return store.Run{}, err
	}
	run, err := h.Store.StartRun(ctx, store.NewRun{AccountID: acct.ID, AppID: app.ID, URL: address, Change: change, Publish: req.Publish}, time.Now())
	if err != nil {
		return store.Run{}, err
	}
	payload, err := json.Marshal(map[string]string{"run": run.ID})
	if err != nil {
		return store.Run{}, err
	}
	invocation, err := client.InvokeAppAsync(ctx, app.Slug, api.InvokeRequest{Method: http.MethodPost, Path: testsPath, Payload: payload,
		Headers: json.RawMessage(`{"content-type":"application/json"}`)})
	if err != nil {
		// The caller may have gone, and the run must not block the next one.
		return store.Run{}, errors.Join(err, h.Store.EndRun(context.WithoutCancel(ctx), app.ID, run.ID, "the agent could not be called"))
	}
	// The run goes on without it: it only tells why a call was not taken.
	if err := h.Store.SetRunInvocation(context.WithoutCancel(ctx), app.ID, run.ID, invocation.ID); err != nil {
		_ = h.Failed(ctx, "record test run invocation", err)
	}
	return run, nil
}

// agentURL is the agent's public address.
func agentURL(ctx context.Context, client *api.Client, slug string) (string, error) {
	app, err := client.GetApp(ctx, slug)
	if err != nil {
		return "", fmt.Errorf("read the app: %w", err)
	}
	if app.CanonicalURL != "" {
		return app.CanonicalURL, nil
	}
	return app.URL, nil
}

// TestRun handles GET /v1/apps/{slug}/web-agent/test-runs/{run}.
func (h *Handler) TestRun(w http.ResponseWriter, r *http.Request, _ state.Account, app state.App) {
	run, err := h.Store.Run(r.Context(), app.ID, r.PathValue("run"), time.Now())
	if err == nil && run.State == api.WebAgentTestQueued && run.InvocationID != "" {
		run, err = h.checkCall(r, app, run)
	}
	if err != nil {
		h.fail(w, r, "read test run", err)
		return
	}
	h.answerRun(w, r, http.StatusOK, run)
}

// checkCall ends a run whose agent was called and did not take it.
func (h *Handler) checkCall(r *http.Request, app state.App, run store.Run) (store.Run, error) {
	call, err := h.client(r).GetInvocation(r.Context(), run.InvocationID)
	if err != nil {
		return run, nil //nolint:nilerr // the run ends by itself after a while
	}
	detail := ""
	switch state.InvocationState(call.State) {
	case state.InvocationFailed, state.InvocationDeadLetter, state.InvocationExpired, state.InvocationCancelled:
		detail = "the agent could not be called: " + clean(call.LastError, 500)
		if strings.Contains(call.LastError, "HTTP 404") {
			detail = "this agent was deployed before agents could be tested; " + h.howToUpdate(r.Context(), app) + ", then run the tests again"
		}
	case state.InvocationCompleted:
		detail = "the agent answered but did not start the tests; " + h.howToUpdate(r.Context(), app) + ", then run them again"
	default:
		return run, nil
	}
	// A run that the agent took since then goes on.
	if err := h.Store.EndRun(r.Context(), app.ID, run.ID, detail); err != nil {
		return run, err
	}
	return h.Store.Run(r.Context(), app.ID, run.ID, time.Now())
}

// howToUpdate says how this agent gets the newest starter. One that Gregale
// deployed has no files on the owner's machine.
func (h *Handler) howToUpdate(ctx context.Context, app state.App) string {
	if agent, err := h.Store.Get(ctx, app.ID); err == nil && agent.Hosted {
		return "update it with gregale agent update --app " + app.Slug
	}
	return "run gregale agent update in its directory and deploy it"
}

// TestRuns handles GET /v1/apps/{slug}/web-agent/test-runs.
func (h *Handler) TestRuns(w http.ResponseWriter, r *http.Request, _ state.Account, app state.App) {
	runs, err := h.Store.Runs(r.Context(), app.ID, time.Now())
	if err != nil {
		h.fail(w, r, "list test runs", err)
		return
	}
	out := api.WebAgentTestRunList{Items: make([]api.WebAgentTestRun, 0, len(runs))}
	for _, run := range runs {
		item, err := showRun(run)
		if err != nil {
			h.fail(w, r, "list test runs", err)
			return
		}
		out.Items = append(out.Items, item)
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) answerRun(w http.ResponseWriter, r *http.Request, status int, run store.Run) {
	out, err := showRun(run)
	if err != nil {
		h.fail(w, r, "read test run", err)
		return
	}
	httpkit.WriteJSON(w, status, out)
}

func showRun(run store.Run) (api.WebAgentTestRun, error) {
	out := api.WebAgentTestRun{ID: run.ID, State: run.State, Results: make([]api.WebAgentTestResult, 0, len(run.Tests)), Revision: run.Revision, Publish: run.Publish,
		PublishedRevision: run.PublishedRevision, Detail: run.Detail, CreatedAt: run.CreatedAt}
	if err := json.Unmarshal(run.Settings, &out.Settings); err != nil {
		return out, fmt.Errorf("read tested settings: %w", err)
	}
	for i, test := range run.Tests {
		result := run.Results[i]
		out.Results = append(out.Results, api.WebAgentTestResult{WebAgentTest: test, State: result.State, Answer: result.Answer, Reason: result.Reason})
	}
	if !run.FinishedAt.IsZero() {
		out.FinishedAt = &run.FinishedAt
	}
	return out, nil
}

// StartRun handles POST /v1/runtime/web-agent/test-runs/{run}/start: the agent
// takes a run it was told about. Whoever else tells it about one gets it to
// ask here in vain.
func (h *Handler) StartRun(w http.ResponseWriter, r *http.Request, app state.App) {
	run, err := h.Store.ClaimRun(r.Context(), app.ID, r.PathValue("run"))
	h.job(w, r, app, run, err)
}

// Job handles GET /v1/runtime/web-agent/test-runs/{run}.
func (h *Handler) Job(w http.ResponseWriter, r *http.Request, app state.App) {
	run, err := h.Store.Run(r.Context(), app.ID, r.PathValue("run"), time.Now())
	if err == nil && run.State != api.WebAgentTestRunning {
		err = store.ErrRunOver
	}
	h.job(w, r, app, run, err)
}

func (h *Handler) job(w http.ResponseWriter, r *http.Request, app state.App, run store.Run, err error) {
	out := api.WebAgentTestJob{ID: run.ID, URL: run.URL, Tests: run.Tests}
	if err == nil {
		err = json.Unmarshal(run.Settings, &out.Settings)
	}
	if err == nil {
		out.Pages, err = h.livePages(r.Context(), app.ID)
	}
	if err == nil {
		var agent store.Agent
		agent, err = h.Store.Get(r.Context(), app.ID)
		out.Services = liveServices(agent.Services)
	}
	if err != nil {
		h.fail(w, r, "read test job", err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// Report handles POST /v1/runtime/web-agent/test-runs/{run}/results. The same
// result may come twice.
func (h *Handler) Report(w http.ResponseWriter, r *http.Request, app state.App) {
	var req api.WebAgentTestReport
	if !httpkit.DecodeJSONLimit(w, r, &req, maxBody) {
		return
	}
	switch req.State {
	case api.WebAgentTestPassed, api.WebAgentTestFailed, api.WebAgentTestError:
	default:
		h.fail(w, r, "report", invalid("state must be passed, failed or error"))
		return
	}
	run, err := h.Store.Report(r.Context(), app.ID, r.PathValue("run"), req.Index, store.Result{State: req.State, Answer: clean(req.Answer, api.WebAgentTestAnswerMaxSize),
		Reason: clean(req.Reason, api.WebAgentTestTextMaxBytes)})
	if err != nil {
		h.fail(w, r, "report", err)
		return
	}
	if run.PublishedRevision != 0 {
		h.Audit(r.Context(), "web_agent.settings_changed", app.AccountID, map[string]any{"app_id": app.ID, "run_id": run.ID, "revision": run.PublishedRevision})
	}
	w.WriteHeader(http.StatusNoContent)
}

// RequestKey handles POST /v1/apps/{slug}/web-agent/key-requests: a page on
// which the owner enters the key, so whoever asks for it never has it.
func (h *Handler) RequestKey(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	var req api.WebAgentKeyRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, maxBody) {
		return
	}
	integration, err := h.ownIntegration(r.Context(), app, req)
	if err != nil {
		h.fail(w, r, "request key", err)
		return
	}
	entry, err := h.EnterKey(r, acct, app, integration, strings.TrimSpace(req.Reason))
	if err != nil {
		h.fail(w, r, "request key", err)
		return
	}
	h.Audit(r.Context(), "web_agent.key_requested", acct.ID, map[string]any{"app_id": app.ID, "integration_id": integration})
	httpkit.WriteJSON(w, http.StatusCreated, entry)
}

// ownIntegration finds the integration made for this agent. One that is
// shared with other apps keeps its key.
func (h *Handler) ownIntegration(ctx context.Context, app state.App, req api.WebAgentKeyRequest) (string, error) {
	if n := utf8.RuneCountInString(strings.TrimSpace(req.Reason)); n == 0 || n > 280 {
		return "", invalid("reason must have 1 to 280 characters")
	}
	if err := checkText("reason", req.Reason, true); err != nil {
		return "", err
	}
	if _, err := h.Store.Get(ctx, app.ID); err != nil {
		return "", err
	}
	offers, err := h.Offers(ctx, app.AccountID)
	if err != nil {
		return "", fmt.Errorf("list integrations: %w", err)
	}
	for _, offer := range offers {
		if offer.AIProvider == api.OutboundAIProviderAnthropic && offer.Name == webagent.IntegrationName(app.Slug) {
			return offer.ID, nil
		}
	}
	return "", refuse(http.StatusConflict, api.CodeConflict, "No key of its own", "this agent uses an AI integration that was not made for it; change that integration's key with gregale ai")
}
