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

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	toolBrowser = "gregale_browser"
	// browserResultElements is how many elements a shortened tool result
	// keeps before it drops more.
	browserResultElements = 40
)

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

// browserKeys are the keys press takes, as gregale-browser's ACT_KEYS.
var browserKeys = api.SandboxBrowserKeys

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
}

// browserTool is gregale_browser; extract lists the extract action, once
// its switch is on (ADR-20261210083758 §7), and form the form and page
// actions (ADR-20261211201414 §8).
func browserTool(extract, form bool) rapTool {
	tool := rapTool{
		Name: toolBrowser,
		Description: "Drive a headless browser on public web pages, one action per call; each result is the page's snapshot: " +
			"url, title, its visible interactive elements with refs, its tabs and its text. open starts a session on a url and " +
			"returns its session_id; navigate, click (ref), hover (ref), type (ref, text, optional submit), select (ref, values), " +
			"press (key), scroll (direction), wait (wait_for: text or url_contains with text, ref_gone with ref, load, or ms with " +
			"wait_ms), back, snapshot, tab_open (url), tab_switch (tab) and tab_close (tab) act on that session; close ends it. " +
			"network (requests: status, timing, redacted headers; limit, after, url_contains, errors_only), console (console " +
			"messages and uncaught errors; limit, after, level) and network_body (entry, a request's seq; needs open's " +
			"capture_bodies) read what the session's pages did, without touching them. pdf prints the active tab to a PDF (pdf: " +
			"Playwright's page.pdf() options in snake case); the result's pdf_url serves it for a day after the session ends. " +
			"The session answers JavaScript dialogs itself (OK on alerts, Cancel on questions; open's dialogs changes that) and the " +
			"result's dialogs says what was asked and answered; a page action's dialog ({accept, text}) answers the tab's open " +
			"dialog or the next one the action opens, and a result with dialog_open has no snapshot until one does. " +
			"A page that opens a new tab makes it the active one. A ref is valid until the next action. Results are shortened; " +
			"result_url reads one in full. The session closes by itself when idle. The invocation needs the app's credential.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{"type": "string", "enum": []string{"open", "navigate", "click", "hover", "type", "select", "press",
					"scroll", "wait", "back", "snapshot", "tab_open", "tab_switch", "tab_close", "network", "console", "network_body", "pdf", "close"}},
				"session_id": map[string]any{"type": "string", "description": "The session open returned; every action but open needs it"},
				"url":        map[string]any{"type": "string", "format": "uri", "description": "open's, navigate's and tab_open's http or https URL"},
				"ref": map[string]any{"type": "integer", "minimum": 1,
					"description": "click's, hover's, type's, select's and wait ref_gone's element, from the last snapshot"},
				"text": map[string]any{"type": "string", "maxLength": api.SandboxBrowserTypeMaxChars,
					"description": "What type enters, replacing the element's value; or what wait looks for (text, url_contains)"},
				"values": map[string]any{"type": "array", "items": map[string]any{"type": "string", "maxLength": api.SandboxBrowserValueMaxChars},
					"minItems": 1, "maxItems": api.SandboxBrowserSelectValuesMax, "description": "select's options, by value or visible label"},
				"wait_for":  map[string]any{"type": "string", "enum": browserWaitFor(form), "description": "wait's condition"},
				"wait_ms":   map[string]any{"type": "integer", "minimum": 1, "description": "wait ms's milliseconds, within the action's timeout"},
				"tab":       map[string]any{"type": "integer", "minimum": 1, "maximum": api.SandboxBrowserTabsMax, "description": "tab_switch's and tab_close's tab, from the snapshot's tabs"},
				"submit":    map[string]any{"type": "boolean", "description": "type presses Enter after the text"},
				"key":       map[string]any{"type": "string", "enum": browserKeys, "description": "press's key"},
				"direction": map[string]any{"type": "string", "enum": []string{"up", "down"}, "description": "scroll's direction"},
				"screenshot": map[string]any{"type": "boolean",
					"description": "Also capture the viewport as a JPEG; the result's screenshot_url serves it for a day after the session ends"},
				"full_page": map[string]any{"type": "boolean",
					"description": fmt.Sprintf("With screenshot: capture the whole page, not the viewport (each side at most %d px)",
						api.SandboxScreenshotFullPageMaxPx)},
				"pdf": browserPDFSchema(),
				"record": map[string]any{"type": "boolean",
					"description": "open records the session: its frames and a timeline of its actions; close returns recording_url, a replay page"},
				"egress_proxy": map[string]any{"type": "string", "maxLength": 63,
					"description": "open's session leaves the internet through the account's egress proxy of this name"},
				"lifetime_s": map[string]any{"type": "integer", "minimum": 1,
					"description": "open's session ends after this many seconds; the plan's longest session when omitted"},
				"max_actions": map[string]any{"type": "integer", "minimum": 1,
					"description": "open's session runs at most this many actions; the plan's SandboxBrowserActionsMax when omitted"},
				"locale": map[string]any{"type": "string", "maxLength": 35,
					"description": "open's session's language, a BCP 47 tag such as de-DE; the egress proxy's country's, else en-US, when omitted"},
				"timezone": map[string]any{"type": "string", "maxLength": 64,
					"description": "open's session's IANA timezone such as Europe/Berlin; the egress proxy's country's, else UTC, when omitted"},
				"geolocation": map[string]any{"type": "object",
					"description": "open's session's location, which pages that ask for it get",
					"properties": map[string]any{
						"latitude":  map[string]any{"type": "number", "minimum": -90, "maximum": 90},
						"longitude": map[string]any{"type": "number", "minimum": -180, "maximum": 180},
						"accuracy": map[string]any{"type": "integer", "minimum": 1, "maximum": api.SandboxGeoAccuracyMaxM,
							"description": fmt.Sprintf("Metres; %d when omitted", api.SandboxGeoAccuracyDefaultM)},
					},
					"required": []string{"latitude", "longitude"}, "additionalProperties": false},
				"device": map[string]any{"type": "string", "enum": api.SandboxDeviceNames(),
					"description": "open's session renders as this device: its size, scale, touch and user agent; 1280x800 desktop when omitted"},
				"viewport": map[string]any{"type": "object",
					"description": "open's session's explicit viewport, in place of device",
					"properties": map[string]any{
						"width":  map[string]any{"type": "integer", "minimum": api.SandboxViewportMinPx, "maximum": api.SandboxViewportMaxWidthPx},
						"height": map[string]any{"type": "integer", "minimum": api.SandboxViewportMinPx, "maximum": api.SandboxViewportMaxHeightPx},
						"scale":  map[string]any{"type": "number", "minimum": 1, "maximum": api.SandboxViewportMaxScale, "description": "Device pixel ratio; 1 when omitted"},
						"mobile": map[string]any{"type": "boolean", "description": "A mobile layout with touch"},
					},
					"required": []string{"width", "height"}, "additionalProperties": false},
				"user_agent": map[string]any{"type": "string", "maxLength": api.SandboxUserAgentMaxLen,
					"description": "open's session's user agent, over the device's; {chrome} is the browser's version"},
				"capture_bodies": map[string]any{"type": "boolean",
					"description": "open's session also keeps response and request bodies, for network_body"},
				"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": api.SandboxBrowserCaptureReadMax,
					"description": fmt.Sprintf("network's and console's most entries; %d when omitted", api.SandboxBrowserCaptureReadDefault)},
				"after": map[string]any{"type": "integer", "minimum": 0,
					"description": "network and console continue after the last read's next_after; network lists a request read while pending again once it ends"},
				"url_contains": map[string]any{"type": "string", "maxLength": api.SandboxBrowserValueMaxChars,
					"description": "network lists only requests whose URL contains this"},
				"errors_only": map[string]any{"type": "boolean", "description": "network lists only failed requests and statuses of 400 or more"},
				"level": map[string]any{"type": "string", "enum": api.SandboxBrowserConsoleLevels,
					"description": "console's least level; all when omitted"},
				"entry": map[string]any{"type": "integer", "minimum": 1, "description": "network_body's request, by its seq from network"},
				"dialogs": map[string]any{"type": "string", "enum": api.SandboxBrowserDialogPolicies,
					"description": "How open's session answers JavaScript dialogs: accept all, dismiss all, or leave them for actions; OK on alerts and Cancel on questions when omitted"},
				"request_rules": map[string]any{"type": "array", "maxItems": api.SandboxBrowserRequestRulesMax,
					"description": "open's request rules, matched in order: {id, url (glob: ** anything, * anything but /), resource_types, methods, action: block|modify|mock, set_headers, remove_headers, redirect_url (modify), status, headers, body (mock)}. A mock answers only hosts the session may reach",
					"items":       map[string]any{"type": "object"}},
				"block_resource_types": map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": api.SandboxBrowserRequestResourceTypes},
					"description": "open's session blocks these resource types, e.g. image, media, font, to read pages faster"},
				"dialog": map[string]any{"type": "object",
					"description": "A page action's answer to the tab's open JavaScript dialog, or to the first one the action opens",
					"properties": map[string]any{
						"accept": map[string]any{"type": "boolean", "description": "OK (true) or Cancel (false)"},
						"text": map[string]any{"type": "string", "maxLength": api.SandboxBrowserDialogTextMaxChars,
							"description": "With accept: a prompt's answer"},
					},
					"required": []string{"accept"}, "additionalProperties": false},
				"max_chars": map[string]any{"type": "integer", "minimum": 1, "maximum": api.SandboxBrowseMaxChars,
					"description": fmt.Sprintf("The most page text the snapshot keeps; %d when omitted", api.SandboxBrowserSnapshotDefaultChars)},
			},
			"required":             []string{"action"},
			"additionalProperties": false,
		},
		DisplayScript: `if args.action == "open" || args.action == "navigate" { "Browsing " + args.url } else { "Browser: " + args.action }`,
	}
	if form {
		addBrowserFormActions(&tool)
	}
	if extract {
		addBrowserExtract(&tool)
	}
	return tool
}

// browserArgs reads and checks a gregale_browser call's arguments; a
// refusal is the text the agent gets back.
func browserArgs(raw json.RawMessage, extract, form bool) (browserArguments, agentstore.SandboxActionArgs, string) {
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
	if args.Action == api.SandboxBrowserActionExtract && !extract {
		return args, act, "extract is not switched on for this control plane yet"
	}
	if !form && api.UsesSandboxBrowserFormActions(args.Action, act.Button, act.WaitFor, act.SandboxBrowserForm) {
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
		act.Text = *args.Text
	}
	if act.MaxChars == 0 {
		act.MaxChars = api.SandboxBrowserSnapshotDefaultChars
	}
	if act.MaxChars < 1 || act.MaxChars > api.SandboxBrowseMaxChars {
		return args, act, fmt.Sprintf("max_chars must be 1-%d", api.SandboxBrowseMaxChars)
	}
	if args.Action != "open" && args.Action != "close" && !browserActions[args.Action] && args.Action != api.SandboxBrowserActionExtract &&
		!browserFormActions[args.Action] {
		return args, act, "action must be open, navigate, click, hover, type, select, press, scroll, wait, back, snapshot, tab_open, " +
			"tab_switch, tab_close, network, console, network_body, pdf, extract, drag, check or close"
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

// startBrowser runs one gregale_browser call. Refusals the agent can act on
// are its tool result; a store failure is a 5xx, which the runtime retries.
func (h *Handler) startBrowser(ctx context.Context, grant CallbackToken, inv rapInvocation, caller *CallbackCaller) *api.Problem {
	if caller == nil {
		return errBrowserNeedsCaller
	}
	if h.BrowserOpen == nil || h.BrowserSessions == nil {
		return h.answerTool(ctx, grant, inv, toolBrowser+": browser sessions are not on for this control plane yet")
	}
	args, act, refusal := browserArgs(inv.Arguments, h.BrowserExtract, h.BrowserFormActions)
	if refusal != "" {
		return h.answerTool(ctx, grant, inv, toolBrowser+": "+refusal)
	}
	call := agentstore.SandboxTaskCall{EndpointID: grant.EndpointID, ThreadID: grant.ThreadID, ToolCallID: inv.ID, IssuedAt: grant.IssuedAt}
	if args.Action == "open" {
		sb, existing, problem := h.BrowserOpen(ctx, caller.Account, agentstore.BrowserOpen{URL: args.URL, MaxChars: act.MaxChars,
			Record: args.Record, EgressProxy: args.EgressProxy, LifetimeS: args.LifetimeS, MaxActions: args.MaxActions,
			Locale: args.Locale, Timezone: args.Timezone, Geolocation: args.Geolocation, Device: args.Device, Viewport: args.Viewport,
			UserAgent: args.UserAgent, CaptureBodies: args.CaptureBodies, Dialogs: args.Dialogs,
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
		post := h.browserEndPost(grant, rapInvocation{ID: end.Call.ToolCallID}, end)
		if agentstore.IsDesktopAction(end.Kind) {
			post = h.desktopEndPost(grant, rapInvocation{ID: end.Call.ToolCallID}, end)
		}
		if api.IsSandboxExecActionKind(end.Kind) {
			post = h.sandboxEndPost(grant, rapInvocation{ID: end.Call.ToolCallID}, end)
		}
		_, err := h.Inbox.AppendManagedRealtimeChannelMetadata(ctx, grant.EndpointID, api.AgentInboxChannel, post.Data, false,
			callbackIdempotencyKey(grant.ThreadID, post.MessageID), callbackMetadata(grant.ThreadID, post))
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

// browserToolResult is the text of an ended action's tool result: the
// page's snapshot, or why the action failed.
type browserToolResult struct {
	SessionID    string            `json:"session_id"`
	Action       string            `json:"action"`
	Seq          int               `json:"seq"`
	URL          string            `json:"url,omitempty"`
	Title        string            `json:"title,omitempty"`
	Status       int               `json:"status,omitempty"`
	Elements     []json.RawMessage `json:"elements,omitempty"`
	MoreElements bool              `json:"more_elements,omitempty"`
	Text         string            `json:"text,omitempty"`
	Truncated    bool              `json:"truncated,omitempty"`
	// Tabs, WaitMet and PopupsBlocked come from ADR-20261128180713 §3.
	Tabs          []json.RawMessage `json:"tabs,omitempty"`
	WaitMet       *bool             `json:"wait_met,omitempty"`
	PopupsBlocked int               `json:"popups_blocked,omitempty"`
	// Downloads are the files the action downloaded into the workspace
	// (ADR-20261201180101 §2).
	Downloads []json.RawMessage `json:"downloads,omitempty"`
	// Challenge is the CAPTCHA the page shows, and Notice tells the model a
	// person was asked to solve it (ADR-20261202083459 §3).
	Challenge json.RawMessage `json:"challenge,omitempty"`
	Notice    string          `json:"notice,omitempty"`
	ResultURL string          `json:"result_url,omitempty"`
	// ScreenshotURL serves the action's screenshot; ScreenshotError says
	// why an asked-for one was not kept.
	ScreenshotURL   string `json:"screenshot_url,omitempty"`
	ScreenshotError string `json:"screenshot_error,omitempty"`
	// ScreenshotClipped: the full-page screenshot is the page's top-left
	// part (ADR-20261208072512 §1).
	ScreenshotClipped bool `json:"screenshot_clipped,omitempty"`
	// PDF is a pdf action's {path, bytes}; PDFURL serves the PDF, and
	// PDFError says why it was not kept (ADR-20261208072512 §3).
	PDF      json.RawMessage `json:"pdf,omitempty"`
	PDFURL   string          `json:"pdf_url,omitempty"`
	PDFError string          `json:"pdf_error,omitempty"`
	// Extract is an extract action's answer: its data and where it came
	// from (ADR-20261210083758 §4).
	Extract json.RawMessage `json:"extract,omitempty"`
	// Capture is a capture read's answer (ADR-20261206083500 §4).
	Capture json.RawMessage `json:"capture,omitempty"`
	// Dialogs are the JavaScript dialogs the action saw, and DialogOpen
	// one still open on its tab (ADR-20261206152828 §4).
	Dialogs    []json.RawMessage `json:"dialogs,omitempty"`
	DialogOpen json.RawMessage   `json:"dialog_open,omitempty"`
	Error      string            `json:"error,omitempty"`
}

// browserPDFSchema is the pdf field's schema: Playwright's page.pdf()
// options in snake case (ADR-20261208072512 §2). The session's files are
// out of reach, so the path is not offered.
func browserPDFSchema() map[string]any {
	length := map[string]any{"type": "string", "maxLength": 12, "description": "A CSS length such as 1cm, 0.5in, 10mm or 20px"}
	return map[string]any{"type": "object", "description": "pdf's print options; Letter, portrait, no margins when omitted",
		"properties": map[string]any{
			"format":           map[string]any{"type": "string", "enum": api.SandboxBrowserPDFFormats},
			"width":            length,
			"height":           length,
			"landscape":        map[string]any{"type": "boolean"},
			"scale":            map[string]any{"type": "number", "minimum": 0.1, "maximum": 2},
			"print_background": map[string]any{"type": "boolean", "description": "Print background colours and images"},
			"page_ranges":      map[string]any{"type": "string", "maxLength": 200, "description": "Such as 1-5, 8, 11-13"},
			"margin": map[string]any{"type": "object", "additionalProperties": false,
				"properties": map[string]any{"top": length, "right": length, "bottom": length, "left": length}},
			"display_header_footer": map[string]any{"type": "boolean"},
			"header_template": map[string]any{"type": "string", "maxLength": api.SandboxBrowserPDFTemplateMaxChars,
				"description": "HTML; elements with class date, title, url, pageNumber or totalPages are filled in"},
			"footer_template":      map[string]any{"type": "string", "maxLength": api.SandboxBrowserPDFTemplateMaxChars},
			"prefer_css_page_size": map[string]any{"type": "boolean"},
			"outline":              map[string]any{"type": "boolean", "description": "Add bookmarks from the headings"},
			"tagged":               map[string]any{"type": "boolean", "description": "An accessible (tagged) PDF"},
		},
		"additionalProperties": false}
}

// browserSnapshot is gregale-browser act's output.
type browserSnapshot struct {
	URL           string            `json:"url"`
	Title         string            `json:"title"`
	Status        int               `json:"status"`
	Elements      []json.RawMessage `json:"elements"`
	MoreElements  bool              `json:"more_elements"`
	Text          string            `json:"text"`
	Truncated     bool              `json:"truncated"`
	Tabs          []json.RawMessage `json:"tabs"`
	WaitMet       *bool             `json:"wait_met"`
	PopupsBlocked int               `json:"popups_blocked"`
	Downloads     []json.RawMessage `json:"downloads"`
	Challenge     json.RawMessage   `json:"challenge"`
	Dialogs       []json.RawMessage `json:"dialogs"`
	DialogOpen    json.RawMessage   `json:"dialog_open"`
	// ADR-20261208072512 §1: a full-page screenshot cut to its largest
	// size, or not kept for being over the size cap.
	ScreenshotClipped  bool `json:"screenshot_clipped"`
	ScreenshotTooLarge bool `json:"screenshot_too_large"`
}

// browserDialogNotice is what the model reads when its tab has a dialog
// open (ADR-20261206152828 §4).
const browserDialogNotice = "A JavaScript dialog is open on the tab, so the page shows no snapshot. Answer it with dialog " +
	"({accept, text}) on your next action; a snapshot with dialog only answers it."

// browserChallengeNotice is what the model reads when its page shows a
// CAPTCHA. Agents get no live link (ADR-20261128180713 §1).
const browserChallengeNotice = "A CAPTCHA is on the page. Gregale does not solve CAPTCHAs; it needs a person in the live view, " +
	"and the account is alerted. Do not try to solve it. Take a snapshot later to continue, or tell the user it is waiting."

// browserEndResult reads what the action left: the snapshot when the
// command exited 0 with its JSON, and otherwise why it failed.
func browserEndResult(end agentstore.SandboxActionEnd) browserToolResult {
	action := end.Kind
	if end.Seq == 1 {
		action = "open"
	}
	result := browserToolResult{SessionID: end.SessionID, Action: action, Seq: end.Seq}
	var snap browserSnapshot
	switch {
	case end.ExitCode != nil && *end.ExitCode == 0 && api.IsSandboxBrowserCaptureKind(end.Kind) && json.Valid(end.Output):
		result.Capture = json.RawMessage(bytes.TrimSpace(end.Output))
	case end.ExitCode != nil && *end.ExitCode == 0 && end.Kind == api.SandboxBrowserActionPDF && json.Valid(end.Output):
		result.PDF = json.RawMessage(bytes.TrimSpace(end.Output))
	case end.ExitCode != nil && *end.ExitCode == 0 && end.Kind == api.SandboxBrowserActionExtract && json.Valid(end.Output):
		result.Extract = json.RawMessage(bytes.TrimSpace(end.Output))
	case end.ExitCode != nil && *end.ExitCode == 0 && json.Unmarshal(end.Output, &snap) == nil:
		result.URL, result.Title, result.Status, result.Elements = snap.URL, snap.Title, snap.Status, snap.Elements
		result.MoreElements, result.Text, result.Truncated = snap.MoreElements, snap.Text, snap.Truncated
		result.Tabs, result.WaitMet, result.PopupsBlocked, result.Downloads = snap.Tabs, snap.WaitMet, snap.PopupsBlocked, snap.Downloads
		result.Dialogs, result.ScreenshotClipped = snap.Dialogs, snap.ScreenshotClipped
		if len(snap.Challenge) > 0 && string(snap.Challenge) != "null" {
			result.Challenge, result.Notice = snap.Challenge, browserChallengeNotice
		}
		if len(snap.DialogOpen) > 0 && string(snap.DialogOpen) != "null" {
			result.DialogOpen, result.Notice = snap.DialogOpen, browserDialogNotice
		}
	case end.ExitCode == nil:
		result.Error = "the session ended before the action finished"
		if end.OutcomeCode != "" {
			result.Error += " (" + end.OutcomeCode + ")"
		}
	case len(end.Output) > 0:
		result.Error = string(bytes.ToValidUTF8(bytes.TrimSpace(end.Output), nil))
	default:
		result.Error = fmt.Sprintf("the action exited %d", *end.ExitCode)
	}
	return result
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
	case end.Args.Screenshot && result.Error == "":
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
		text, _ := json.Marshal(result)
		post, problem := toolResultPost(grant, inv, string(text))
		if problem == nil {
			return post
		}
		switch {
		case len(result.Extract) > 0:
			result.Extract = nil
			result.Error = "the extracted data is too large for one message; read it whole at result_url"
		case len(result.Capture) > 0:
			if result.Capture = shortenCapture(result.Capture); result.Capture == nil {
				result.Error = "the read's answer is too large for one message; read it whole at result_url, or ask for a smaller limit"
			}
		case result.Text != "":
			result.Text, result.Truncated = shorten(result.Text), true
		case len(result.Elements) > browserResultElements:
			result.Elements, result.MoreElements = result.Elements[:browserResultElements], true
		case len(result.Elements) > 0:
			result.Elements, result.MoreElements = result.Elements[:len(result.Elements)/2], true
		case len(result.Tabs) > 0:
			// result_url still lists them.
			result.Tabs = nil
		case len(result.Downloads) > 0:
			// result_url still lists them all.
			result.Downloads = result.Downloads[:len(result.Downloads)/2]
		case len(result.Dialogs) > 0:
			// result_url still lists them all.
			result.Dialogs = result.Dialogs[:len(result.Dialogs)/2]
		case result.Title != "" || result.Error != "":
			result.Title, result.Error = shorten(result.Title), shorten(result.Error)
		case len(result.URL) > 256:
			// A page can make its own URL as long as it likes.
			result.URL = shortenTo(result.URL, 256)
		default:
			return post
		}
	}
}

// shortenCapture halves a capture read's answer so it fits the inbox: it
// keeps the first half of its entries, so next_after continues from the
// last one kept, or the first half of a body. An answer it cannot halve is
// dropped, and the result says so; result_url still reads it whole.
func shortenCapture(raw json.RawMessage) json.RawMessage {
	var page map[string]json.RawMessage
	if json.Unmarshal(raw, &page) != nil {
		return nil
	}
	var entries []json.RawMessage
	if json.Unmarshal(page["entries"], &entries) == nil && len(entries) > 1 {
		kept := entries[:len(entries)/2]
		var last struct {
			Seq int64 `json:"seq"`
		}
		_ = json.Unmarshal(kept[len(kept)-1], &last)
		page["entries"], _ = json.Marshal(kept)
		page["next_after"], _ = json.Marshal(last.Seq)
		page["shortened"] = json.RawMessage("true")
		out, _ := json.Marshal(page)
		return out
	}
	var body string
	if json.Unmarshal(page["body"], &body) == nil && len(body) > 64 {
		n := len(body) / 2
		if string(page["encoding"]) == `"base64"` {
			n -= n % 4
		}
		page["body"], _ = json.Marshal(shortenTo(body, n))
		page["truncated"] = json.RawMessage("true")
		out, _ := json.Marshal(page)
		return out
	}
	return nil
}
