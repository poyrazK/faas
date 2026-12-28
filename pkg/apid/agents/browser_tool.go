package agents

// gregale_browser (ADR-20261117065818): a stateless agent drives a live
// browser session one action per call and wakes with each action's page
// snapshot.
//
// open admits a browser session for the thread and records its first
// action; the other actions name the session, which must be the thread's
// own and still live. Each action is a sandbox_actions row that agentd runs
// on the session's VM; apid publishes its end into the thread as the call's
// tool result, shortened to fit an inbox message, with result_url reading
// it in full. close asks the session to close and answers at once.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const toolBrowser = agenttools.NameBrowser

// BrowserOpener admits a gregale_browser session as open asks; the
// sandboxes handler's AdmitBrowserSession is one.
type BrowserOpener func(ctx context.Context, acct state.Account, open agentstore.BrowserOpen,
	call agentstore.SandboxTaskCall) (agentstore.Sandbox, bool, *api.Problem)

// BrowserSessionStore records gregale_browser actions and settles ended
// ones; *agentstore.Store implements it.
type BrowserSessionStore interface {
	BrowserSessionThread(ctx context.Context, accountID, id string) (agentstore.SandboxThread, error)
	CreateSandboxAction(ctx context.Context, accountID, sessionID, kind string, args agentstore.SandboxActionArgs,
		call agentstore.SandboxTaskCall) (agentstore.SandboxAction, bool, error)
	CloseSandbox(ctx context.Context, accountID, id string) (agentstore.Sandbox, error)
	UndeliveredSandboxActions(ctx context.Context, limit int) ([]agentstore.SandboxActionEnd, error)
	MarkSandboxActionDelivered(ctx context.Context, id string) error
}

var errBrowserNeedsCaller = api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "App credential required",
	"gregale_browser drives a browser sandbox, so its invocation needs the app's gregale:agents workload token or an API key with deploy:write")

// browserActions are gregale_browser's actions besides open and close, as
// agentd runs them.
// upload is not one: an agent thread has no workspace to put files in
// (ADR-20261128180713 §3); har is not either, for the file it writes there.
// network, console and network_body read the session's capture
// (ADR-20261206083500 §5).
var browserActions = map[string]bool{"navigate": true, "click": true, "type": true, "press": true, "scroll": true, "back": true, "snapshot": true,
	"select": true, "hover": true, "wait": true, "tab_open": true, "tab_switch": true, "tab_close": true,
	api.SandboxBrowserActionNetwork: true, api.SandboxBrowserActionConsole: true, api.SandboxBrowserActionNetworkBody: true,
	api.SandboxBrowserActionPDF: true}

type browserArguments struct {
	Action    string  `json:"action"`
	SessionID string  `json:"session_id"`
	URL       string  `json:"url"`
	Ref       int     `json:"ref"`
	Text      *string `json:"text"`
	Submit    bool    `json:"submit"`
	Key       string  `json:"key"`
	Direction string  `json:"direction"`
	MaxChars  int     `json:"max_chars"`
	// Screenshot also keeps the viewport as a JPEG (ADR-20261117065818 §5).
	Screenshot bool `json:"screenshot"`
	// ADR-20261128180713 §3: select's values, wait's wait_for and
	// wait_ms, and the tab kinds' tab.
	Values  []string `json:"values"`
	WaitFor string   `json:"wait_for"`
	WaitMS  int64    `json:"wait_ms"`
	Tab     int      `json:"tab"`
	// Record records an opened session (ADR-20261201081510 §2).
	Record bool `json:"record"`
	// EgressProxy names the account's egress proxy an opened session
	// leaves through (ADR-20261202083459 §1).
	EgressProxy string `json:"egress_proxy"`
	// LifetimeS and MaxActions cap an opened session below the plan's
	// (ADR-20261203195815 §4).
	LifetimeS  int `json:"lifetime_s"`
	MaxActions int `json:"max_actions"`
	// Locale, Timezone and Geolocation are what an opened session's pages
	// see (ADR-20261204171327 §1).
	Locale      string                  `json:"locale"`
	Timezone    string                  `json:"timezone"`
	Geolocation *api.SandboxGeolocation `json:"geolocation"`
	// Device or Viewport, and UserAgent, are the device an opened
	// session's pages render as (ADR-20261205144118 §1).
	Device    string               `json:"device"`
	Viewport  *api.SandboxViewport `json:"viewport"`
	UserAgent string               `json:"user_agent"`
	// CaptureBodies keeps bodies in an opened session's network capture;
	// Limit, After, URLContains, ErrorsOnly, Level and Entry are the
	// capture reads' fields (ADR-20261206083500).
	CaptureBodies bool   `json:"capture_bodies"`
	Limit         int    `json:"limit"`
	After         int64  `json:"after"`
	URLContains   string `json:"url_contains"`
	ErrorsOnly    bool   `json:"errors_only"`
	Level         string `json:"level"`
	Entry         int64  `json:"entry"`
	// Dialogs is how an opened session answers its pages' JavaScript
	// dialogs, and Dialog an action's answer to one (ADR-20261206152828).
	Dialogs string                          `json:"dialogs"`
	Dialog  *api.SandboxBrowserDialogAnswer `json:"dialog"`
	// RequestRules and BlockResourceTypes are an opened session's request
	// rules (ADR-20261214102716 §6).
	RequestRules       []api.SandboxBrowserRequestRule `json:"request_rules"`
	BlockResourceTypes []string                        `json:"block_resource_types"`
	// FullPage makes the screenshot the whole page, and PDF is a pdf
	// action's print options (ADR-20261208072512).
	FullPage bool                   `json:"full_page"`
	PDF      *api.SandboxBrowserPDF `json:"pdf"`
	// Extract is an extract action's model, schema and page part
	// (ADR-20261210083758 §1).
	Extract *api.SandboxBrowserExtract `json:"extract"`
	// Button, ClickCount, Selector, ToRef, ToSelector and Checked are the
	// form and page action fields (ADR-20261211201414 §6).
	Button     string `json:"button"`
	ClickCount int    `json:"click_count"`
	Selector   string `json:"selector"`
	ToRef      int    `json:"to_ref"`
	ToSelector string `json:"to_selector"`
	Checked    *bool  `json:"checked"`
	// Reason is request_help's (ADR-20261202083459 amendment 1).
	Reason string `json:"reason"`
	// Name is type_secret's typed credential, and Credentials open's typed
	// credentials (amendment 2).
	Name        string                `json:"name"`
	Credentials []typedCredentialArgs `json:"credentials"`
}

// browserSwitches are the switched actions a door offers.
type browserSwitches struct{ extract, form, help, secret bool }

// browserArgs reads and checks a gregale_browser call's arguments; a
// refusal is the text the agent gets back.
func browserArgs(raw json.RawMessage, on browserSwitches) (browserArguments, agentstore.SandboxActionArgs, string) {
	var args browserArguments
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&args) != nil {
		return args, agentstore.SandboxActionArgs{}, "arguments must be an object with an action and that action's fields"
	}
	act := agentstore.SandboxActionArgs{URL: args.URL, Ref: args.Ref, Submit: args.Submit, Key: args.Key, Direction: args.Direction,
		MaxChars: args.MaxChars, Screenshot: args.Screenshot, Values: args.Values, WaitFor: args.WaitFor, WaitMS: args.WaitMS, Tab: args.Tab,
		Dialog: args.Dialog, FullPage: args.FullPage, PDF: args.PDF, Extract: args.Extract, Button: args.Button,
		SandboxBrowserForm: api.SandboxBrowserForm{Selector: args.Selector, ClickCount: args.ClickCount, ToRef: args.ToRef,
			ToSelector: args.ToSelector, Checked: args.Checked}}
	if args.Action == api.SandboxBrowserActionExtract && !on.extract {
		return args, act, "extract is not switched on for this control plane yet"
	}
	if refusal := browserHelpArgs(args, &act, on.help); refusal != "" {
		return args, act, refusal
	}
	if refusal := browserSecretArgs(args, &act, on.secret); refusal != "" {
		return args, act, refusal
	}
	if !on.form && api.UsesSandboxBrowserFormActions(args.Action, act.Button, act.WaitFor, act.SandboxBrowserForm) {
		return args, act, "drag, check, selector, button, click_count and the selector and network_idle waits are not switched on " +
			"for this control plane yet"
	}
	if args.Dialog != nil && (args.Action == "open" || args.Action == "close") {
		return args, act, "dialog goes with a page action; open's dialogs sets how the session answers"
	}
	if args.PDF != nil && args.PDF.Path != "" {
		// The session's files are out of reach of this tool: the PDF is
		// served at pdf_url, never at a path the agent picks.
		return args, act, "pdf takes no path; the result's pdf_url serves the PDF"
	}
	capture := api.SandboxBrowserCapture{Limit: args.Limit, After: args.After, URLContains: args.URLContains, ErrorsOnly: args.ErrorsOnly,
		Level: args.Level, Entry: args.Entry}
	if api.IsSandboxBrowserCaptureKind(args.Action) {
		act.SandboxBrowserCapture = capture
	} else if capture != (api.SandboxBrowserCapture{}) {
		return args, act, "limit, after, url_contains, errors_only, level and entry go with network, console and network_body"
	}
	if args.Text != nil {
		if args.Action == api.SandboxBrowserActionRequestHelp {
			return args, act, "request_help takes a reason, not text"
		}
		if args.Action == api.SandboxBrowserActionTypeSecret {
			return args, act, "type_secret takes the name of a credential, never its value"
		}
		act.Text = *args.Text
	}
	if act.MaxChars == 0 {
		act.MaxChars = api.SandboxBrowserSnapshotDefaultChars
	}
	if act.MaxChars < 1 || act.MaxChars > api.SandboxBrowseMaxChars {
		return args, act, fmt.Sprintf("max_chars must be 1-%d", api.SandboxBrowseMaxChars)
	}
	if args.Action != "open" && args.Action != "close" && !browserActions[args.Action] && args.Action != api.SandboxBrowserActionExtract &&
		!browserFormActions[args.Action] && args.Action != api.SandboxBrowserActionRequestHelp &&
		args.Action != api.SandboxBrowserActionTypeSecret {
		return args, act, "action must be open, navigate, click, hover, type, select, press, scroll, wait, back, snapshot, tab_open, " +
			"tab_switch, tab_close, network, console, network_body, pdf, extract, drag, check, request_help, type_secret or close"
	}
	if (args.EgressProxy != "" || args.LifetimeS != 0 || args.MaxActions != 0 || args.Locale != "" || args.Timezone != "" ||
		args.Geolocation != nil || args.Device != "" || args.Viewport != nil || args.UserAgent != "" || args.CaptureBodies ||
		args.Dialogs != "" || len(args.RequestRules) > 0 || len(args.BlockResourceTypes) > 0) && args.Action != "open" {
		return args, act, "egress_proxy, lifetime_s, max_actions, locale, timezone, geolocation, device, viewport, user_agent, " +
			"capture_bodies, dialogs, request_rules and block_resource_types are open's; a session keeps what it opened with"
	}
	if args.Action != "open" && args.SessionID == "" {
		return args, act, args.Action + " needs the session_id open returned"
	}
	switch args.Action {
	case "open":
		if !api.ValidSandboxBrowseURL(args.URL) {
			return args, act, "url must be an http or https URL of a public host on port 80 or 443"
		}
	case "close":
	case "type":
		if args.Text == nil {
			return args, act, "type needs a ref from the last snapshot and the text to enter"
		}
		fallthrough
	default:
		// gregale_browser sessions are web mode; the plan's timeout bounds a
		// wait, checked again by vmmd.
		if refusal := agentstore.ValidateSandboxAction(args.Action, act, api.SandboxNetworkWeb, api.SandboxBrowserActionTimeoutSec[api.PlanScale.PlanIndex()]); refusal != "" {
			return args, act, refusal
		}
	}
	return args, act, ""
}

// browserHelpArgs records request_help's reason as the action's text, or
// says why the call is refused.
func browserHelpArgs(args browserArguments, act *agentstore.SandboxActionArgs, on bool) string {
	if args.Action != api.SandboxBrowserActionRequestHelp {
		if args.Reason != "" {
			return "reason goes with request_help"
		}
		return ""
	}
	if !on {
		return "request_help is not switched on for this control plane yet; tell the user what you need instead"
	}
	act.Text = args.Reason
	return ""
}

// browserSecretArgs records type_secret's credential name as the action's
// text, or says why the call, or open's credentials, are refused.
func browserSecretArgs(args browserArguments, act *agentstore.SandboxActionArgs, on bool) string {
	secret := args.Action == api.SandboxBrowserActionTypeSecret
	switch {
	case (secret || len(args.Credentials) > 0) && !on:
		return "typing a credential is not switched on for this control plane yet"
	case len(args.Credentials) > 0 && args.Action != "open":
		return "credentials go with open"
	case args.Name != "" && !secret:
		return "name goes with type_secret"
	case secret:
		act.Text = args.Name
	}
	return ""
}

// startBrowser runs one gregale_browser call. Refusals the agent can act on
// are its tool result; a store failure is a 5xx, which the runtime retries.
func (h *Handler) startBrowser(ctx context.Context, grant CallbackToken, inv rapInvocation, caller *CallbackCaller) *api.Problem {
	if caller == nil {
		return errBrowserNeedsCaller
	}
	if h.BrowserOpen == nil || h.BrowserSessions == nil {
		return h.answerTool(ctx, grant, inv, toolBrowser+": browser sessions are not on for this control plane yet")
	}
	args, act, refusal := browserArgs(inv.Arguments, browserSwitches{extract: h.BrowserExtract, form: h.BrowserFormActions, help: h.BrowserHelp,
		secret: h.BrowserTypeSecret})
	if refusal != "" {
		return h.answerTool(ctx, grant, inv, toolBrowser+": "+refusal)
	}
	call := agentstore.SandboxTaskCall{EndpointID: grant.EndpointID, ThreadID: grant.ThreadID, ToolCallID: inv.ID, IssuedAt: grant.IssuedAt}
	if args.Action == "open" {
		sb, existing, problem := h.BrowserOpen(ctx, caller.Account, agentstore.BrowserOpen{URL: args.URL, MaxChars: act.MaxChars,
			Record: args.Record, EgressProxy: args.EgressProxy, LifetimeS: args.LifetimeS, MaxActions: args.MaxActions,
			Locale: args.Locale, Timezone: args.Timezone, Geolocation: args.Geolocation, Device: args.Device, Viewport: args.Viewport,
			UserAgent: args.UserAgent, CaptureBodies: args.CaptureBodies, Dialogs: args.Dialogs, Credentials: typedCredentials(args.Credentials),
			RequestRules: api.SandboxBrowserRequestRules{RequestRules: args.RequestRules, BlockResourceTypes: args.BlockResourceTypes}}, call)
		if problem != nil {
			if problem.Status < http.StatusInternalServerError {
				return h.answerTool(ctx, grant, inv, fmt.Sprintf("%s: %s: %s", toolBrowser, problem.Title, problem.Detail))
			}
			return problem
		}
		if !existing && h.Audit != nil {
			h.Audit(ctx, "agent_browser.opened", caller.Account.ID, map[string]any{"sandbox_id": sb.ID, "tool": toolBrowser,
				"thread_id": grant.ThreadID})
		}
		return nil
	}
	th, err := h.BrowserSessions.BrowserSessionThread(ctx, caller.Account.ID, args.SessionID)
	if errors.Is(err, agentstore.ErrNotFound) || err == nil && (th.EndpointID != grant.EndpointID || th.ThreadID != grant.ThreadID) {
		return h.answerTool(ctx, grant, inv, toolBrowser+": no browser session "+strconv.Quote(args.SessionID)+" in this thread; open one")
	}
	if err != nil {
		return h.problem(caller.Account, "browser session", err)
	}
	if th.Desktop {
		return h.answerTool(ctx, grant, inv, toolBrowser+": session "+strconv.Quote(args.SessionID)+
			" is a gregale_desktop session, not a browser; use gregale_desktop for it")
	}
	if th.Exec {
		return h.answerTool(ctx, grant, inv, toolBrowser+": session "+strconv.Quote(args.SessionID)+
			" is a gregale_sandbox session, not a browser; use gregale_sandbox for it")
	}
	if browserSessionEnded(th.State) {
		return h.answerTool(ctx, grant, inv, toolBrowser+": the session ended; open a new one")
	}
	if args.Action == "close" {
		if _, err := h.BrowserSessions.CloseSandbox(ctx, caller.Account.ID, args.SessionID); err != nil && !errors.Is(err, agentstore.ErrNotFound) {
			return h.problem(caller.Account, "close browser session", err)
		}
		out := map[string]any{"session_id": args.SessionID, "action": "close", "closed": true}
		if th.Record {
			out["recording_url"] = "/v1/sandboxes/" + args.SessionID + "/recording/player"
		}
		text, _ := json.Marshal(out)
		return h.answerTool(ctx, grant, inv, string(text))
	}
	if args.Action == api.SandboxBrowserActionRequestHelp && api.SandboxLiveViewersMax[caller.Account.Plan.PlanIndex()] < 1 {
		// Nobody could open the live view to help.
		return h.answerTool(ctx, grant, inv, toolBrowser+": request_help needs a plan with the browser live view (SandboxLiveViewersMax)")
	}
	if api.IsSandboxBrowserCaptureKind(args.Action) {
		// ADR-20261206083500 amendment 1: capture reads have their own cap.
		if limit := api.SandboxBrowserCaptureReadsMax[caller.Account.Plan.PlanIndex()]; th.CaptureReads >= limit {
			return h.answerTool(ctx, grant, inv, fmt.Sprintf("%s: the session ran its %d capture reads (SandboxBrowserCaptureReadsMax); open a new one",
				toolBrowser, limit))
		}
	} else if limit := api.SandboxSessionActionsMax(caller.Account.Plan, th.MaxActions); th.Actions >= limit {
		return h.answerTool(ctx, grant, inv, fmt.Sprintf("%s: the session ran its %d actions (max_actions or SandboxBrowserActionsMax); open a new one",
			toolBrowser, limit))
	} else if args.Action == api.SandboxBrowserActionPDF && th.PDFs >= api.SandboxBrowserPDFsPerSessionMax {
		// ADR-20261208072512 §3: pdf actions have their own cap.
		return h.answerTool(ctx, grant, inv, fmt.Sprintf("%s: the session printed its %d PDFs (SandboxBrowserPDFsPerSessionMax); open a new one",
			toolBrowser, api.SandboxBrowserPDFsPerSessionMax))
	} else if args.Action == api.SandboxBrowserActionExtract && th.Extracts >= api.SandboxBrowserExtractsPerSessionMax {
		// ADR-20261210083758 §5: extract actions have their own cap.
		return h.answerTool(ctx, grant, inv, fmt.Sprintf("%s: the session ran its %d extracts (SandboxBrowserExtractsPerSessionMax); open a new one",
			toolBrowser, api.SandboxBrowserExtractsPerSessionMax))
	}
	if args.Action == api.SandboxBrowserActionExtract {
		if refusal, err := h.extractRefusal(ctx, caller.Account.ID, act.Extract); err != nil {
			return h.problem(caller.Account, "check extract integration", err)
		} else if refusal != "" {
			return h.answerTool(ctx, grant, inv, toolBrowser+": "+refusal)
		}
	}
	if _, _, err := h.BrowserSessions.CreateSandboxAction(ctx, caller.Account.ID, args.SessionID, args.Action, act, call); err != nil {
		return h.problem(caller.Account, "record browser action", err)
	}
	return nil
}

func browserSessionEnded(st string) bool {
	return st == agentstore.SandboxClosed || st == agentstore.SandboxExpired || st == agentstore.SandboxFailed
}

// DeliverSandboxActions makes one delivery pass over ended gregale_browser
// actions and returns how many it settled. One whose delivery failed is
// retried on the next pass.
func (h *Handler) DeliverSandboxActions(ctx context.Context) (int, error) {
	if h.BrowserSessions == nil {
		return 0, nil
	}
	ends, err := h.BrowserSessions.UndeliveredSandboxActions(ctx, runCallbackBatch)
	if err != nil {
		return 0, err
	}
	settled := 0
	var errs []error
	for _, end := range ends {
		if err := h.deliverActionEnd(ctx, end); err != nil {
			errs = append(errs, fmt.Errorf("sandbox action %s: %w", end.ID, err))
			continue
		}
		settled++
	}
	return settled, errors.Join(errs...)
}

// deliverActionEnd publishes one action's end, or drops it when its thread
// can no longer receive it and closes the thread's session, and marks it
// settled either way.
func (h *Handler) deliverActionEnd(ctx context.Context, end agentstore.SandboxActionEnd) error {
	grant := CallbackToken{AccountID: end.AccountID, EndpointID: end.Call.EndpointID, ThreadID: end.Call.ThreadID,
		Kinds: []string{api.AgentCallbackKindToolResult}, IssuedAt: end.Call.IssuedAt}
	live, err := h.threadReceives(ctx, grant)
	if err != nil {
		return err
	}
	if live {
		operation := toolBrowser
		post := h.browserEndPost(grant, rapInvocation{ID: end.Call.ToolCallID}, end)
		if agentstore.IsDesktopAction(end.Kind) {
			operation = toolDesktop
			post = h.desktopEndPost(grant, rapInvocation{ID: end.Call.ToolCallID}, end)
		}
		if api.IsSandboxExecActionKind(end.Kind) {
			operation = toolSandbox
			post = h.sandboxEndPost(grant, rapInvocation{ID: end.Call.ToolCallID}, end)
		}
		err = h.appendToolReply(ctx, grant, operation, end.Call.ToolCallID, post)
		if err != nil && !errors.Is(err, state.ErrNotFound) && !errors.Is(err, state.ErrConflict) {
			return fmt.Errorf("publish browser action: %w", err)
		}
	} else if !browserSessionEnded(end.SessionState) {
		// A thread that cannot hear its browser has no use for it.
		if _, err := h.BrowserSessions.CloseSandbox(ctx, end.AccountID, end.SessionID); err != nil && !errors.Is(err, agentstore.ErrNotFound) {
			return fmt.Errorf("close browser session: %w", err)
		}
	}
	return h.BrowserSessions.MarkSandboxActionDelivered(ctx, end.ID)
}

// browserEndResult reads what the action left, as every door does.
func browserEndResult(end agentstore.SandboxActionEnd) agenttools.BrowserResult {
	return agenttools.BrowserEnd(agenttools.ActionEnd{SessionID: end.SessionID, Kind: end.Kind, Seq: end.Seq,
		ExitCode: end.ExitCode, Output: end.Output, OutcomeCode: end.OutcomeCode})
}

// browserEndPost is the action's end as the call's tool result, shortened
// until it fits the inbox: the text first, then the elements, then the
// title and error.
func (h *Handler) browserEndPost(grant CallbackToken, inv rapInvocation, end agentstore.SandboxActionEnd) api.AgentCallbackPost {
	result := browserEndResult(end)
	result.ResultURL = h.CallbackBaseURL + "/v1/sandboxes/" + end.SessionID + "/actions/" + strconv.Itoa(end.Seq)
	switch {
	case end.ScreenshotBytes > 0:
		result.ScreenshotURL = result.ResultURL + "/screenshot"
	case end.Args.Screenshot && result.Error == "" && result.ScreenshotError == "":
		result.ScreenshotError = fmt.Sprintf("the screenshot was not kept: the page could not be captured, or it was over %d bytes",
			api.SandboxScreenshotMaxBytes)
	}
	switch {
	case end.PDFBytes > 0:
		result.PDFURL = result.ResultURL + "/pdf"
	case end.Kind == api.SandboxBrowserActionPDF && result.Error == "":
		result.PDFError = "the PDF was printed but could not be kept; try again"
	}
	for {
		post, problem := toolResultPost(grant, inv, result.JSON())
		if problem == nil {
			return post
		}
		shorter, ok := result.Shorter()
		if !ok {
			return post
		}
		result = shorter
	}
}
