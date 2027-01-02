package sandboxes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/desktopscale"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// TaskStore admits sandbox tasks; *agentstore.Store implements it.
type TaskStore interface {
	CreateSandboxTask(ctx context.Context, a agentstore.SandboxAdmission, call agentstore.SandboxTaskCall) (agentstore.Sandbox, bool, error)
}

// RunTaskStore admits sandbox tasks for agent runs; *agentstore.Store
// implements it.
type RunTaskStore interface {
	CreateRunSandboxTask(ctx context.Context, a agentstore.SandboxAdmission, call agentstore.RunToolCall) (agentstore.Sandbox, bool, error)
}

// browseTaskSlack is the part of a browse task's lifetime spent booting the
// session and starting the browser, beyond the task's own timeout.
const browseTaskSlack = 3 * time.Minute

// AdmitBrowse admits a gregale_browse task (ADR-20261116182615 §3–§4): a
// browser session on web egress that fetches url, linked to call. It is
// admitted like POST /v1/sandboxes with browser: true and network web, so
// the same switches, plan limits and concurrency apply; it exposes no port
// and lives only as long as the task can. A call already linked returns
// its session with existing set.
func (h *Handler) AdmitBrowse(ctx context.Context, acct state.Account, url string, maxChars int,
	call agentstore.SandboxTaskCall) (sb agentstore.Sandbox, existing bool, prob *api.Problem) {
	store, ok := h.Store.(TaskStore)
	if !ok || h.Store == nil {
		return sb, false, api.ErrCapacity("sandbox tasks are unavailable on this control-plane host")
	}
	return h.admitBrowse(ctx, acct, url, maxChars, func(a agentstore.SandboxAdmission) (agentstore.Sandbox, bool, error) {
		return store.CreateSandboxTask(ctx, a, call)
	})
}

// AdmitRunBrowse admits a gregale_browse task for an agent run's call
// through the capability gateway (ADR-20261027090016 amendment 4): the same
// task under the same switches, plan limits and concurrency, linked to the
// run and its call. A run that is no longer running under the call's lease
// admits nothing and answers like an unknown route.
func (h *Handler) AdmitRunBrowse(ctx context.Context, acct state.Account, url string, maxChars int,
	call agentstore.RunToolCall) (sb agentstore.Sandbox, existing bool, prob *api.Problem) {
	store, ok := h.Store.(RunTaskStore)
	if !ok || h.Store == nil {
		return sb, false, api.ErrCapacity("sandbox tasks are unavailable on this control-plane host")
	}
	return h.admitBrowse(ctx, acct, url, maxChars, func(a agentstore.SandboxAdmission) (agentstore.Sandbox, bool, error) {
		sb, existing, err := store.CreateRunSandboxTask(ctx, a, call)
		if errors.Is(err, agentstore.ErrRunNotRunning) {
			return sb, false, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "")
		}
		return sb, existing, err
	})
}

// admitBrowse checks a browse task's arguments, builds its admission and
// has create admit and link it.
func (h *Handler) admitBrowse(ctx context.Context, acct state.Account, url string, maxChars int,
	create func(agentstore.SandboxAdmission) (agentstore.Sandbox, bool, error)) (sb agentstore.Sandbox, existing bool, prob *api.Problem) {
	switch {
	case !api.ValidSandboxBrowseURL(url):
		return sb, false, api.ErrValidation("url must be an http or https URL of a public host on port 80 or 443, without credentials, at most 2048 bytes")
	case maxChars == 0:
		maxChars = api.SandboxBrowseDefaultChars
	case maxChars < 1 || maxChars > api.SandboxBrowseMaxChars:
		return sb, false, api.ErrValidation(fmt.Sprintf("max_chars must be 1-%d; got %d", api.SandboxBrowseMaxChars, maxChars))
	}
	timeout := api.SandboxTaskTimeoutSec[acct.Plan.PlanIndex()]
	if timeout == 0 {
		return sb, false, api.ErrAgentLimit(acct.Plan, "SandboxTaskTimeoutSec", 0, 1)
	}
	lifetime := timeout + int(browseTaskSlack/time.Second)
	lifetime = min(lifetime, api.SandboxMaxLifetimeSec[acct.Plan.PlanIndex()])
	a, prob := h.admission(ctx, acct, createBody{CreateSandboxRequest: api.CreateSandboxRequest{Preset: agentpresets.Names()[0],
		Browser: true, Network: &api.SandboxNetwork{Mode: api.SandboxNetworkWeb}, LifetimeS: lifetime}})
	if prob != nil {
		return sb, false, prob
	}
	// A task is read by its result, not over a preview.
	a.Ports = nil
	// It opens one page and installs nothing.
	a.Packages = nil
	a.Task = &agentstore.SandboxTask{Kind: agentstore.SandboxTaskBrowse, URL: url, MaxChars: maxChars}
	sb, existing, err := create(a)
	if err != nil {
		return sb, false, h.problem(acct, "sandbox.task.create", err)
	}
	if !existing {
		h.audit(ctx, "sandbox.created", sb)
	}
	return sb, existing, nil
}

// TaskResultStore reads task results; *agentstore.Store implements it.
type TaskResultStore interface {
	SandboxTaskResult(ctx context.Context, accountID, id string) (agentstore.SandboxTaskResult, error)
}

// Task handles GET /v1/sandboxes/{id}/task: a task session's result, in
// full where gregale_browse's tool result had to shorten it.
func (h *Handler) Task(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	store, ok := h.Store.(TaskResultStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("sandbox tasks are unavailable on this control-plane host"))
		return
	}
	id := r.PathValue("id")
	res, err := store.SandboxTaskResult(r.Context(), acct.ID, id)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.task.get", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, TaskResultView(id, res))
}

// TaskResultView is a task's result as the API shows it: the command's JSON
// output when it exited 0 with JSON, its output as text otherwise, and how
// the session ended.
func TaskResultView(id string, res agentstore.SandboxTaskResult) api.SandboxTaskResult {
	out := api.SandboxTaskResult{SandboxID: id, Kind: res.Kind, URL: res.URL, State: res.State, ExitCode: res.ExitCode}
	switch {
	case res.ExitCode != nil && *res.ExitCode == 0 && json.Valid(res.Output):
		out.Result = json.RawMessage(res.Output)
	case len(res.Output) > 0:
		out.Output = strings.ToValidUTF8(string(res.Output), "�")
	}
	if res.OutcomeCode != "" {
		out.Outcome = &api.SandboxOutcome{Code: res.OutcomeCode, Message: res.OutcomeMessage}
	}
	return out
}

// BrowserStore admits gregale_browser sessions and records their actions;
// *agentstore.Store implements it.
type BrowserStore interface {
	CreateBrowserSession(ctx context.Context, a agentstore.SandboxAdmission, args agentstore.SandboxActionArgs,
		call agentstore.SandboxTaskCall) (agentstore.Sandbox, bool, error)
	BrowserSessionThread(ctx context.Context, accountID, id string) (agentstore.SandboxThread, error)
	CreateSandboxAction(ctx context.Context, accountID, sessionID, kind string, args agentstore.SandboxActionArgs,
		call agentstore.SandboxTaskCall) (agentstore.SandboxAction, bool, error)
	CloseSandbox(ctx context.Context, accountID, id string) (agentstore.Sandbox, error)
	SandboxActionResult(ctx context.Context, accountID, id string, seq int) (agentstore.SandboxActionResult, error)
}

// AdmitBrowserSession admits a gregale_browser session that opens on url
// (ADR-20261117065818 §3): a browser session on web egress, admitted like
// POST /v1/sandboxes with browser: true and network web, so the same
// switches, plan limits and concurrency apply. It closes after the plan's
// SandboxBrowserIdleCloseSec without an action and lives at most the
// plan's SandboxMaxLifetimeSec (ADR-20261201180101 §3), or the lifetime and
// actions open asked for (ADR-20261203195815 §4). A call already linked
// returns its session with existing set.
func (h *Handler) AdmitBrowserSession(ctx context.Context, acct state.Account, open agentstore.BrowserOpen,
	call agentstore.SandboxTaskCall) (sb agentstore.Sandbox, existing bool, prob *api.Problem) {
	store, ok := h.Store.(BrowserStore)
	if !ok || h.Store == nil {
		return sb, false, api.ErrCapacity("browser sessions are unavailable on this control-plane host")
	}
	return h.admitBrowserSession(ctx, acct, open, func(a agentstore.SandboxAdmission, first agentstore.SandboxActionArgs) (agentstore.Sandbox, bool, error) {
		return store.CreateBrowserSession(ctx, a, first, call)
	})
}

// RunSessionStore admits the sessions agent runs drive through the
// capability gateway and records their actions; *agentstore.Store
// implements it.
type RunSessionStore interface {
	CreateRunActionSession(ctx context.Context, a agentstore.SandboxAdmission, kind string, args agentstore.SandboxActionArgs,
		call agentstore.RunToolCall, maxSessions int) (agentstore.Sandbox, bool, error)
	CreateRunSandboxAction(ctx context.Context, run agentstore.RunCaller, sessionID, kind string, args agentstore.SandboxActionArgs,
		callID string, maxActions int) (agentstore.SandboxAction, bool, error)
}

// AdmitRunBrowserSession admits a gregale_browser session for an agent
// run's open through the capability gateway (ADR-20261027090016 amendment
// 4): the same session under the same switches, plan limits and
// concurrency, linked to the run and its call. A run holds at most its
// plan's AgentRunToolSessionsMax open. A run that is no longer running
// under the call's lease admits nothing and answers like an unknown route.
func (h *Handler) AdmitRunBrowserSession(ctx context.Context, acct state.Account, open agentstore.BrowserOpen,
	call agentstore.RunToolCall) (sb agentstore.Sandbox, existing bool, prob *api.Problem) {
	store, ok := h.Store.(RunSessionStore)
	if !ok || h.Store == nil {
		return sb, false, api.ErrCapacity("browser sessions are unavailable on this control-plane host")
	}
	limit := api.AgentRunToolSessionsMax[acct.Plan.PlanIndex()]
	return h.admitBrowserSession(ctx, acct, open, func(a agentstore.SandboxAdmission, first agentstore.SandboxActionArgs) (agentstore.Sandbox, bool, error) {
		sb, existing, err := store.CreateRunActionSession(ctx, a, "navigate", first, call, limit)
		if p := runSessionRefusal(acct, limit, err); p != nil {
			return sb, false, p
		}
		return sb, existing, err
	})
}

// runSessionRefusal is the answer to an open the store refused for the
// run's own state: a run that is no longer running under the call's lease
// answers like an unknown route, and one at its plan's
// AgentRunToolSessionsMax gets the limit. It is nil for any other error.
func runSessionRefusal(acct state.Account, limit int, err error) *api.Problem {
	switch {
	case errors.Is(err, agentstore.ErrRunNotRunning):
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "")
	case errors.Is(err, agentstore.ErrRunToolSessionsFull):
		return api.ErrAgentLimit(acct.Plan, "AgentRunToolSessionsMax", limit, limit+1)
	}
	return nil
}

// runSessionOpenProblem is runSessionRefusal, or the store's failure.
func (h *Handler) runSessionOpenProblem(acct state.Account, limit int, op string, err error) *api.Problem {
	if p := runSessionRefusal(acct, limit, err); p != nil {
		return p
	}
	return h.problem(acct, op, err)
}

// RunSessionAction records an agent run's action on a session it opened,
// with the caps of the session's kind: a browser's SandboxBrowserActionsMax
// or the session's own, with the capture, PDF and extract budgets, and an
// exec session's SandboxExecActionsMax. A session the run did not open is
// refused as one it has not.
func (h *Handler) RunSessionAction(ctx context.Context, acct state.Account, call agentstore.RunToolCall, sessionID, kind string,
	args agentstore.SandboxActionArgs) (seq int, existing bool, prob *api.Problem) {
	store, ok := h.Store.(RunSessionStore)
	if !ok || h.Store == nil {
		return 0, false, api.ErrCapacity("sandbox sessions are unavailable on this control-plane host")
	}
	limit, exec := api.SandboxBrowserActionsMax[acct.Plan.PlanIndex()], api.IsSandboxExecActionKind(kind)
	switch {
	case exec:
		limit = api.SandboxExecActionsMax[acct.Plan.PlanIndex()]
	case api.IsSandboxBrowserCaptureKind(kind):
		limit = api.SandboxBrowserCaptureReadsMax[acct.Plan.PlanIndex()]
	}
	action, existing, err := store.CreateRunSandboxAction(ctx, call.Run, sessionID, kind, args, call.CallID, limit)
	switch {
	case err == nil:
		return action.Seq, existing, nil
	case errors.Is(err, agentstore.ErrRunNotRunning):
		// The run ended since the route checked it: answered like an
		// unknown route, as the route answers such a run.
		return 0, false, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "")
	case exec && errors.Is(err, agentstore.ErrSandboxActionsFull):
		return 0, false, api.ErrAgentLimit(acct.Plan, "SandboxExecActionsMax", limit, limit+1)
	case errors.Is(err, agentstore.ErrNotFound):
		return 0, false, api.ErrValidation("the run has no session " + strconv.Quote(sessionID) + "; open one")
	case errors.Is(err, agentstore.ErrSandboxNotLive):
		return 0, false, api.ErrValidation("the session ended; open a new one")
	}
	return 0, false, h.createActionProblem(acct, limit, err)
}

// admitBrowserSession admits a browser session that opens on open's url,
// and has create insert it with its first action.
func (h *Handler) admitBrowserSession(ctx context.Context, acct state.Account, open agentstore.BrowserOpen,
	create func(agentstore.SandboxAdmission, agentstore.SandboxActionArgs) (agentstore.Sandbox, bool, error)) (sb agentstore.Sandbox, existing bool, prob *api.Problem) {
	url := open.URL
	if !api.ValidSandboxBrowseURL(url) {
		return sb, false, api.ErrValidation("url must be an http or https URL of a public host on port 80 or 443, without credentials, at most 2048 bytes")
	}
	idx := acct.Plan.PlanIndex()
	idle, lifetime := api.SandboxBrowserIdleCloseSec[idx], api.SandboxMaxLifetimeSec[idx]
	if idle == 0 || lifetime == 0 {
		return sb, false, api.ErrAgentLimit(acct.Plan, "SandboxMaxLifetimeSec", 0, 1)
	}
	if open.LifetimeS != 0 {
		// admission checks it against the plan.
		lifetime = open.LifetimeS
	}
	a, prob := h.admission(ctx, acct, createBody{CreateSandboxRequest: api.CreateSandboxRequest{Preset: agentpresets.Names()[0],
		Browser: true, Record: open.Record, Network: &api.SandboxNetwork{Mode: api.SandboxNetworkWeb, EgressProxy: open.EgressProxy},
		IdleTimeoutS: idle, LifetimeS: lifetime, MaxActions: open.MaxActions, Locale: open.Locale, Timezone: open.Timezone,
		Geolocation: open.Geolocation, Device: open.Device, Viewport: open.Viewport, UserAgent: open.UserAgent,
		CaptureBodies: open.CaptureBodies, Dialogs: open.Dialogs,
		RequestRules: open.RequestRules.RequestRules, BlockResourceTypes: open.RequestRules.BlockResourceTypes}})
	if prob != nil {
		return sb, false, prob
	}
	// Typed credentials (ADR-20261202083459 amendment 2) a model asked for:
	// secret group values only, each site under an account allow rule.
	if prob := h.credentials(ctx, acct, open.Credentials, credentialCaller{By: "account:" + acct.ID, ModelChosen: true}, &a); prob != nil {
		return sb, false, prob
	}
	// The session is driven by its actions, not over a preview.
	a.Ports = nil
	sb, existing, err := create(a, agentstore.SandboxActionArgs{URL: url, MaxChars: open.MaxChars})
	if err != nil {
		return sb, false, h.problem(acct, "sandbox.browser.create", err)
	}
	if !existing {
		h.audit(ctx, "sandbox.created", sb)
	}
	return sb, existing, nil
}

// ActionResult handles GET /v1/sandboxes/{id}/actions/{seq}: one
// gregale_browser action, in full where its tool result had to shorten it.
func (h *Handler) ActionResult(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	store, ok := h.Store.(BrowserStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("browser sessions are unavailable on this control-plane host"))
		return
	}
	seq, err := strconv.Atoi(r.PathValue("seq"))
	if err != nil || seq < 1 {
		api.WriteProblem(w, api.ErrValidation("seq must be an action's sequence number, from 1"))
		return
	}
	wait, prob := actionWait(r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	id := r.PathValue("id")
	res, err := h.waitForAction(r.Context(), store, acct.ID, id, seq, wait)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.action.get", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, ActionResultView(id, seq, res))
}

// ActionResultView is an action as the API shows it: the snapshot as result
// when the command exited 0 with JSON, its output as text otherwise.
func ActionResultView(id string, seq int, res agentstore.SandboxActionResult) api.SandboxActionResult {
	out := api.SandboxActionResult{SandboxID: id, Seq: seq, Kind: res.Kind, URL: res.Args.URL, Ref: res.Args.Ref, Key: res.Args.Key,
		Direction: res.Args.Direction, Values: res.Args.Values, WaitFor: res.Args.WaitFor, WaitMS: res.Args.WaitMS, Paths: res.Args.Paths,
		Tab: res.Args.Tab, Tool: res.Args.Tool, State: res.State, ExitCode: res.ExitCode}
	if slices.Contains(api.SandboxBrowserActionKinds, res.Kind) {
		// ADR-20261211201414: a desktop action's button is its own.
		out.Button, out.SandboxBrowserForm = res.Args.Button, res.Args.SandboxBrowserForm
	}
	if res.Screenshot.Key != "" && res.Screenshot.Bytes > 0 {
		out.ScreenshotURL = "/v1/sandboxes/" + id + "/actions/" + strconv.Itoa(seq) + "/screenshot"
	}
	if res.PDF.Key != "" && res.PDF.Bytes > 0 {
		out.PDFURL = "/v1/sandboxes/" + id + "/actions/" + strconv.Itoa(seq) + "/pdf"
	}
	switch {
	case res.ExitCode != nil && *res.ExitCode == 0 && json.Valid(res.Output):
		out.Result = json.RawMessage(res.Output)
	case len(res.Output) > 0:
		out.Output = strings.ToValidUTF8(string(res.Output), "�")
	}
	return out
}

// ActionScreenshot handles GET /v1/sandboxes/{id}/actions/{seq}/screenshot:
// the JPEG an action kept (ADR-20261117065818 §5), until its retention ends.
// ?fit=WIDTHxHEIGHT scales a larger one down to fit that box
// (ADR-20261124075005 amendment 17). ?crop=X,Y,WIDTH,HEIGHT serves that
// region of it in its own pixels, scaled down to fit ?fit or, without it,
// api.SandboxDesktopScaleWidth x api.SandboxDesktopScaleHeight: a desktop
// agent's zoom (amendment 19).
func (h *Handler) ActionScreenshot(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	shape, problem := screenshotShapeOf(r)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	body, size, problem := h.openActionScreenshot(r, acct)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	defer func() { _ = body.Close() }()
	src := io.LimitReader(body, size)
	if shape.reshape {
		scaled, err := fitScreenshot(src, shape.region, shape.w, shape.h)
		if err != nil {
			api.WriteProblem(w, h.screenshotShapeProblem(r.PathValue("id"), err))
			return
		}
		src, size = bytes.NewReader(scaled), int64(len(scaled))
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = io.Copy(w, src)
}

// ActionPDF handles GET /v1/sandboxes/{id}/actions/{seq}/pdf: the PDF a pdf
// action kept (ADR-20261208072512 §3), until its retention ends.
func (h *Handler) ActionPDF(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	body, size, problem := h.openActionPDF(r, acct)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	defer func() { _ = body.Close() }()
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("Content-Disposition", `attachment; filename="`+r.PathValue("id")+"-"+r.PathValue("seq")+`.pdf"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = io.Copy(w, io.LimitReader(body, size))
}

// openActionPDF opens the PDF the request's action kept and answers its
// size, or the problem why it cannot be served.
func (h *Handler) openActionPDF(r *http.Request, acct state.Account) (io.ReadCloser, int64, *api.Problem) {
	store, ok := h.Store.(BrowserStore)
	if !ok {
		return nil, 0, api.ErrCapacity("browser sessions are unavailable on this control-plane host")
	}
	seq, err := strconv.Atoi(r.PathValue("seq"))
	if err != nil || seq < 1 {
		return nil, 0, api.ErrValidation("seq must be an action's sequence number, from 1")
	}
	res, err := store.SandboxActionResult(r.Context(), acct.ID, r.PathValue("id"), seq)
	if err != nil {
		return nil, 0, h.problem(acct, "sandbox.action.pdf", err)
	}
	pdf := res.PDF
	if pdf.Key == "" || pdf.Bytes <= 0 || pdf.Bytes > int64(api.SandboxBrowserPDFMaxBytes) {
		return nil, 0, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "PDF not found",
			"the action is not a pdf action that kept its PDF, or the PDF is past its retention")
	}
	if h.Files == nil {
		return nil, 0, api.ErrCapacity("PDFs are unavailable on this control-plane host")
	}
	body, err := h.Files.Get(r.Context(), pdf.Key)
	if err != nil {
		if h.Log != nil {
			h.Log.Warn("sandboxes: read pdf", "sandbox_id", r.PathValue("id"), "err", err)
		}
		return nil, 0, api.ErrCapacity("the PDF could not be read")
	}
	return body, pdf.Bytes, nil
}

// openActionScreenshot opens the screenshot the request's action kept and
// answers its size, or the problem why it cannot be served.
func (h *Handler) openActionScreenshot(r *http.Request, acct state.Account) (io.ReadCloser, int64, *api.Problem) {
	store, ok := h.Store.(BrowserStore)
	if !ok {
		return nil, 0, api.ErrCapacity("browser sessions are unavailable on this control-plane host")
	}
	seq, err := strconv.Atoi(r.PathValue("seq"))
	if err != nil || seq < 1 {
		return nil, 0, api.ErrValidation("seq must be an action's sequence number, from 1")
	}
	return h.openScreenshot(r.Context(), store, acct, r.PathValue("id"), seq)
}

// openScreenshot opens the screenshot action seq of the account's session
// id kept and answers its size.
func (h *Handler) openScreenshot(ctx context.Context, store BrowserStore, acct state.Account, id string, seq int) (io.ReadCloser, int64, *api.Problem) {
	res, err := store.SandboxActionResult(ctx, acct.ID, id, seq)
	if err != nil {
		return nil, 0, h.problem(acct, "sandbox.action.screenshot", err)
	}
	shot := res.Screenshot
	if shot.Key == "" || shot.Bytes <= 0 || shot.Bytes > int64(api.SandboxScreenshotMaxBytes) {
		return nil, 0, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Screenshot not found",
			"the action kept no screenshot, or it is past its retention")
	}
	if h.Files == nil {
		return nil, 0, api.ErrCapacity("screenshots are unavailable on this control-plane host")
	}
	body, err := h.Files.Get(ctx, shot.Key)
	if err != nil {
		if h.Log != nil {
			h.Log.Warn("sandboxes: read screenshot", "sandbox_id", id, "err", err)
		}
		return nil, 0, api.ErrCapacity("the screenshot could not be read")
	}
	return body, shot.Bytes, nil
}

// RunActionScreenshot is the JPEG action seq of the account's session id
// kept, scaled into fit and cut to crop as ActionScreenshot's ?fit and
// ?crop do, for the capability gateway to hand an agent run
// (ADR-20261027090016 amendment 4, rollout step 5). The caller has checked
// that the run opened the session.
func (h *Handler) RunActionScreenshot(ctx context.Context, acct state.Account, id string, seq int, fit, crop string) ([]byte, *api.Problem) {
	store, ok := h.Store.(BrowserStore)
	if !ok || h.Store == nil {
		return nil, api.ErrCapacity("desktop sessions are unavailable on this control-plane host")
	}
	shape, problem := screenshotShapeFrom(fit, crop)
	if problem != nil {
		return nil, problem
	}
	body, size, problem := h.openScreenshot(ctx, store, acct, id, seq)
	if problem != nil {
		return nil, problem
	}
	defer func() { _ = body.Close() }()
	src := io.LimitReader(body, size)
	if !shape.reshape {
		raw, err := io.ReadAll(src)
		if err != nil {
			return nil, api.ErrCapacity("the screenshot could not be read")
		}
		return raw, nil
	}
	scaled, err := fitScreenshot(src, shape.region, shape.w, shape.h)
	if err != nil {
		return nil, h.screenshotShapeProblem(id, err)
	}
	return scaled, nil
}

// screenshotShape is what ActionScreenshot's ?fit and ?crop ask for:
// reshape is false for the screenshot as kept.
type screenshotShape struct {
	reshape bool
	w, h    int
	region  *desktopscale.Region
}

// screenshotShapeOf reads a screenshot request's ?fit and ?crop. A crop
// without fit fits api.SandboxDesktopScaleWidth x
// api.SandboxDesktopScaleHeight (amendment 19).
func screenshotShapeOf(r *http.Request) (screenshotShape, *api.Problem) {
	return screenshotShapeFrom(r.URL.Query().Get("fit"), r.URL.Query().Get("crop"))
}

// screenshotShapeFrom is screenshotShapeOf for a fit and a crop.
func screenshotShapeFrom(fit, c string) (screenshotShape, *api.Problem) {
	var s screenshotShape
	if fit != "" {
		var ok bool
		if s.w, s.h, ok = desktopscale.ParseSize(fit); !ok {
			return s, api.ErrValidation("fit must be WIDTHxHEIGHT, such as 1280x800")
		}
		s.reshape = true
	}
	if c != "" {
		reg, ok := desktopscale.ParseRegion(c)
		if !ok {
			return s, api.ErrValidation("crop must be X,Y,WIDTH,HEIGHT in the screenshot's pixels, such as 100,50,400,300")
		}
		s.region = &reg
		if !s.reshape {
			s.w, s.h = api.SandboxDesktopScaleWidth, api.SandboxDesktopScaleHeight
		}
		s.reshape = true
	}
	return s, nil
}

// screenshotShapeProblem is the problem for fitScreenshot's err.
func (h *Handler) screenshotShapeProblem(id string, err error) *api.Problem {
	switch {
	case errors.Is(err, errScreenshotTooLarge):
		return api.ErrValidation("the screenshot is too large to scale or crop; fetch it without fit or crop")
	case errors.Is(err, errCropOffScreenshot):
		return api.ErrValidation(err.Error())
	}
	if h.Log != nil {
		h.Log.Warn("sandboxes: scale screenshot", "sandbox_id", id, "err", err)
	}
	return api.ErrCapacity("the screenshot could not be scaled")
}

// fitScreenshotQuality is the JPEG quality a scaled screenshot is
// re-encoded at, the MCP desktop tools' default; cropScreenshotQuality a
// zoom's, higher so small text stays legible.
const (
	fitScreenshotQuality  = 75
	cropScreenshotQuality = 90
)

// fitScreenshotMaxPixels bounds the screenshots ?fit decodes: four of the
// largest desktop's screens, room for a tall browser page. Decoding one
// takes about 7 bytes a pixel, 58 MB at the bound.
var fitScreenshotMaxPixels = 4 * int64(api.SandboxDesktopWidthMax) * int64(api.SandboxDesktopHeightMax)

// errScreenshotTooLarge: a screenshot past fitScreenshotMaxPixels is not
// scaled.
var errScreenshotTooLarge = errors.New("the screenshot is too large to scale")

// errCropOffScreenshot: a crop region not wholly on the screenshot.
var errCropOffScreenshot = errors.New("crop must be wholly on the screenshot")

// fitScreenshot is the JPEG in src, or its region when region is set,
// scaled down to fit a w x h box, or as it came when it fits uncropped.
func fitScreenshot(src io.Reader, region *desktopscale.Region, w, h int) ([]byte, error) {
	raw, err := io.ReadAll(src)
	if err != nil {
		return nil, fmt.Errorf("read screenshot: %w", err)
	}
	// The guest wrote this JPEG: its header's size is checked before
	// decoding, which allocates for every pixel it claims.
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("read screenshot size: %w", err)
	}
	if region != nil && !region.Within(cfg.Width, cfg.Height) {
		return nil, fmt.Errorf("%w, %dx%d", errCropOffScreenshot, cfg.Width, cfg.Height)
	}
	iw, ih, f := desktopscale.FitWithin(cfg.Width, cfg.Height, w, h)
	if f == 1 && region == nil {
		return raw, nil
	}
	if int64(cfg.Width)*int64(cfg.Height) > fitScreenshotMaxPixels {
		return nil, errScreenshotTooLarge
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("decode screenshot: %w", err)
	}
	if b := img.Bounds(); b.Dx() != cfg.Width || b.Dy() != cfg.Height {
		return nil, errors.New("decode screenshot: its size differs from its header's")
	}
	out, quality := image.Image(nil), fitScreenshotQuality
	if region != nil {
		var ok bool
		if out, ok = desktopscale.Crop(img, *region, w, h); !ok {
			return nil, errCropOffScreenshot
		}
		quality = cropScreenshotQuality
	} else {
		out = desktopscale.Downscale(img, iw, ih)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: quality}); err != nil {
		return nil, fmt.Errorf("encode screenshot: %w", err)
	}
	return buf.Bytes(), nil
}
