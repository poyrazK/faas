package sandboxes

// The browser actions API (ADR-20261128180713 §3): any browser session of
// the account takes the snapshot-and-ref actions gregale_browser uses, over
// HTTP. POST records an action that agentd runs on the session's VM; GET
// reads it, long-polling with ?wait= until it ends. A session gregale_browser
// opened belongs to its agent thread and refuses the API.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// ActionStore records and lists HTTP API actions; *agentstore.Store
// implements it.
type ActionStore interface {
	CreateSandboxAPIAction(ctx context.Context, accountID, sessionID, kind string, args agentstore.SandboxActionArgs,
		idempotencyKey string, maxActions int) (agentstore.SandboxAction, bool, error)
	ListSandboxActions(ctx context.Context, accountID, sessionID string, before, limit int) ([]agentstore.SandboxActionSummary, error)
	BrowserSessionThread(ctx context.Context, accountID, id string) (agentstore.SandboxThread, error)
	SandboxActionResult(ctx context.Context, accountID, id string, seq int) (agentstore.SandboxActionResult, error)
}

// actionRequestMaxBytes bounds an action request: ten upload paths or
// twenty select values at most, and type's text.
const actionRequestMaxBytes = 16 << 10

// actionWaitPoll is how often GET …?wait= reads an action again.
const actionWaitPoll = 250 * time.Millisecond

func (h *Handler) actionStore(w http.ResponseWriter) (ActionStore, bool) {
	if !h.configured(w) {
		return nil, false
	}
	if !h.BrowserActions {
		api.WriteProblem(w, api.ErrSandboxUnsupported("actions", "the browser actions API is not available on this platform yet"))
		return nil, false
	}
	store, ok := h.Store.(ActionStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("browser actions are unavailable on this control-plane host"))
		return nil, false
	}
	return store, true
}

// CreateAction handles POST /v1/sandboxes/{id}/actions.
func (h *Handler) CreateAction(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.actionStore(w)
	if !ok {
		return
	}
	var body api.SandboxActionRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, actionRequestMaxBytes) {
		return
	}
	id := r.PathValue("id")
	sb, ok := h.executionSandbox(w, r, acct, "sandbox.action.session")
	if !ok {
		return
	}
	if p := h.apiActionSessionRefusal(r.Context(), store, acct, sb, body.Kind); p != nil {
		api.WriteProblem(w, p)
		return
	}
	if p := h.runActionRefusal(r.Context(), store, sb, body.Kind); p != nil {
		api.WriteProblem(w, p)
		return
	}
	if body.Kind == api.SandboxBrowserActionRequestRules {
		// ADR-20261214102716 §3: rules change through their route, which
		// stores them first.
		api.WriteProblem(w, api.ErrValidation("request rules change with PUT /v1/sandboxes/{id}/browser/request-rules"))
		return
	}
	var args agentstore.SandboxActionArgs
	var p *api.Problem
	if sb.Browser {
		args, p = apiActionArgs(body, sb.NetworkMode, api.SandboxBrowserActionTimeoutSec[acct.Plan.PlanIndex()])
		if p == nil {
			p = h.formActionsRefusal(body, args)
		}
		if p == nil {
			p = h.browserHelpRefusal(acct, body.Kind)
		}
		if p == nil && body.Kind == api.SandboxBrowserActionTypeSecret && !h.BrowserTypeSecret {
			p = api.ErrSandboxBrowserTypeSecretUnavailable()
		}
	} else {
		args, p = desktopAPIActionArgs(body)
	}
	if p == nil {
		p = h.extractRefusal(r.Context(), store, acct.ID, body.Kind, args)
	}
	if p == nil {
		var key string
		if key, p = actionIdempotencyKey(r); p == nil {
			limit := api.SandboxBrowserActionsMax[acct.Plan.PlanIndex()]
			if api.IsSandboxBrowserCaptureKind(body.Kind) {
				limit = api.SandboxBrowserCaptureReadsMax[acct.Plan.PlanIndex()]
			}
			action, existing, err := store.CreateSandboxAPIAction(r.Context(), acct.ID, id, body.Kind, args, key, limit)
			if err == nil {
				httpkit.WriteJSON(w, http.StatusAccepted, api.SandboxActionAccepted{SandboxID: id, Seq: action.Seq, Kind: body.Kind,
					State: agentstore.SandboxActionPending, ResultURL: "/v1/sandboxes/" + id + "/actions/" + strconv.Itoa(action.Seq),
					Existing: existing})
				return
			}
			p = h.createActionProblem(acct, limit, err)
		}
	}
	api.WriteProblem(w, p)
}

// apiActionSessionRefusal refuses a session the API does not act on: one
// that is not a browser session, or one gregale_browser drives for an agent
// thread.
func (h *Handler) apiActionSessionRefusal(ctx context.Context, store ActionStore, acct state.Account, sb agentstore.Sandbox, kind string) *api.Problem {
	if !sb.Browser {
		if p := h.desktopActionRefusal(sb, kind); p != nil {
			return p
		}
	}
	th, err := store.BrowserSessionThread(ctx, acct.ID, sb.ID)
	switch {
	case err == nil && th.RunOpened:
		// ADR-20261027090016 amendment 4: only the run acts on its session.
		return api.NewProblem(http.StatusConflict, api.CodeSandboxAgentBrowser, "Agent browser session",
			"an agent run opened this session through the capability gateway; only that run acts on it")
	case err == nil && th.EndpointID != "":
		return api.NewProblem(http.StatusConflict, api.CodeSandboxAgentBrowser, "Agent browser session",
			"gregale_browser opened this session for an agent thread; only that thread acts on it")
	case err != nil && !errors.Is(err, agentstore.ErrNotFound):
		return h.problem(acct, "sandbox.action.thread", err)
	}
	return nil
}

// apiActionArgs is the action body as the store records it, or why it is
// refused.
func apiActionArgs(body api.SandboxActionRequest, networkMode string, timeoutSec int) (agentstore.SandboxActionArgs, *api.Problem) {
	help := body.Kind == api.SandboxBrowserActionRequestHelp
	secret := body.Kind == api.SandboxBrowserActionTypeSecret
	if body.Name != "" && !secret || body.Reason != "" && !help {
		return agentstore.SandboxActionArgs{}, api.ErrValidation("reason goes with request_help, and name with type_secret (desktop_type_secret on a desktop session)")
	}
	if secret && body.Text != nil {
		return agentstore.SandboxActionArgs{}, api.ErrValidation("type_secret takes the typed credential's name only, never its value")
	}
	if help && body.Text != nil {
		return agentstore.SandboxActionArgs{}, api.ErrValidation("request_help takes a reason, not text")
	}
	args := agentstore.SandboxActionArgs{URL: body.URL, Ref: body.Ref, Submit: body.Submit, Key: body.Key, Direction: body.Direction,
		MaxChars: body.MaxChars, Screenshot: body.Screenshot, Values: body.Values, WaitFor: body.WaitFor, WaitMS: body.WaitMS,
		Paths: body.Paths, Tab: body.Tab, Dialog: body.Dialog, StorageState: body.StorageState, FullPage: body.FullPage, PDF: body.PDF,
		Extract: body.Extract, Button: body.Button, SandboxBrowserForm: body.SandboxBrowserForm}
	if body.Text != nil {
		args.Text = *body.Text
	}
	if help {
		args.Text = body.Reason
	}
	if secret {
		args.Text = body.Name
	}
	if args.MaxChars == 0 {
		args.MaxChars = api.SandboxBrowserSnapshotDefaultChars
	}
	if body.Kind == "type" && body.Text == nil {
		return args, api.ErrValidation("type needs a ref from the last snapshot and the text to enter")
	}
	if p := mcpActionArgs(body, &args); p != nil {
		return args, p
	}
	if p := captureActionArgs(body, &args); p != nil {
		return args, p
	}
	if refusal := agentstore.ValidateSandboxAction(body.Kind, args, networkMode, timeoutSec); refusal != "" {
		return args, api.ErrValidation(refusal)
	}
	return args, nil
}

// mcpActionArgs records an mcp action's Playwright MCP call
// (ADR-20261202083459 §4): its tool and its arguments as canonical JSON.
// Its screenshot tool always keeps the viewport as the action's screenshot.
// Other kinds take neither field.
func mcpActionArgs(body api.SandboxActionRequest, args *agentstore.SandboxActionArgs) *api.Problem {
	if body.Kind != api.SandboxBrowserActionMCP {
		if body.Tool != "" || len(body.Arguments) > 0 {
			return api.ErrValidation("tool and arguments go with kind mcp")
		}
		return nil
	}
	canonical, err := api.CanonicalSandboxBrowserMCPArguments(body.Arguments)
	if err != nil {
		return api.ErrValidation(err.Error())
	}
	args.Tool, args.Arguments = body.Tool, canonical
	if body.Tool == api.SandboxBrowserMCPScreenshotTool {
		args.Screenshot = true
	}
	return nil
}

// actionIdempotencyKey is the request's Idempotency-Key, or a fresh one
// when it has none.
func actionIdempotencyKey(r *http.Request) (string, *api.Problem) {
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if len(key) > 255 {
		return "", api.ErrValidation("Idempotency-Key must be at most 255 characters")
	}
	if key == "" {
		key = randomActionKey()
	}
	return key, nil
}

// createActionProblem is the problem for a store error recording an action.
func (h *Handler) createActionProblem(acct state.Account, limit int, err error) *api.Problem {
	switch {
	case errors.Is(err, agentstore.ErrIdempotencyKeyReused):
		return api.NewProblem(http.StatusConflict, api.CodeValidation, "Idempotency-Key reused",
			"this Idempotency-Key already recorded another action on the session; send a new key for a new action")
	case errors.Is(err, agentstore.ErrSandboxActionsFull):
		return actionsFullProblem(acct.Plan, limit, err)
	case errors.Is(err, agentstore.ErrSandboxActionBusy):
		return api.ErrCapacity("the session is recording other actions at the same moment; retry this one").
			WithHeader("Retry-After", "1")
	}
	return h.problem(acct, "sandbox.action.create", err)
}

// actionsFullProblem refuses an action past the session's cap: the plan's
// SandboxBrowserActionsMax, or the session's own max_actions when that is
// lower (ADR-20261203195815 §4), so the problem's limit is the one that
// refused it.
func actionsFullProblem(plan api.Plan, planLimit int, err error) *api.Problem {
	full := (*agentstore.SandboxActionsFullError)(nil)
	if errors.As(err, &full) && full.CaptureReads {
		// ADR-20261206083500 amendment 1: capture reads have their own cap.
		return api.ErrAgentLimit(plan, "SandboxBrowserCaptureReadsMax", planLimit, planLimit+1)
	}
	if full != nil && full.PDFs {
		// ADR-20261208072512 §3: pdf actions have their own cap.
		return api.ErrAgentLimit(plan, "SandboxBrowserPDFsPerSessionMax", full.Limit, full.Limit+1)
	}
	if full != nil && full.Extracts {
		// ADR-20261210083758 §5: extract actions have their own cap.
		return api.ErrAgentLimit(plan, "SandboxBrowserExtractsPerSessionMax", full.Limit, full.Limit+1)
	}
	if full == nil || full.Limit >= planLimit {
		return api.ErrAgentLimit(plan, "SandboxBrowserActionsMax", planLimit, planLimit+1)
	}
	return api.NewProblem(http.StatusForbidden, api.CodeAgentLimit, "Agent limit reached",
		fmt.Sprintf("This session's max_actions is %d; this request needs %d.", full.Limit, full.Limit+1)).
		WithLimit(int64(full.Limit), int64(full.Limit+1)).
		WithDocs(api.PlansDocsURL)
}

func randomActionKey() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "auto-" + hex.EncodeToString(b)
}

// ListActions handles GET /v1/sandboxes/{id}/actions.
func (h *Handler) ListActions(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.actionStore(w)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit, before := api.SandboxActionListDefault, 0
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > api.SandboxActionListMax {
			api.WriteProblem(w, api.ErrValidation("limit must be 1-"+strconv.Itoa(api.SandboxActionListMax)))
			return
		}
		limit = n
	}
	if v := q.Get("before"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			api.WriteProblem(w, api.ErrValidation("before must be an action's seq"))
			return
		}
		before = n
	}
	id := r.PathValue("id")
	if _, err := h.Store.Sandbox(r.Context(), acct.ID, id); err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.action.list", err))
		return
	}
	rows, err := store.ListSandboxActions(r.Context(), acct.ID, id, before, limit)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.action.list", err))
		return
	}
	out := api.SandboxActionList{Actions: make([]api.SandboxActionSummary, 0, len(rows))}
	for _, a := range rows {
		out.Actions = append(out.Actions, api.SandboxActionSummary{Seq: a.Seq, Kind: a.Kind, URL: a.Args.URL, Ref: a.Args.Ref, Tab: a.Args.Tab,
			Tool: a.Args.Tool, State: a.State, ExitCode: a.ExitCode, CreatedAt: a.CreatedAt, FinishedAt: a.FinishedAt, HasScreenshot: a.ScreenshotBytes > 0,
			HasPDF: a.PDFBytes > 0})
	}
	if len(rows) == limit && rows[len(rows)-1].Seq > 1 {
		out.NextBefore = rows[len(rows)-1].Seq
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// waitForAction reads the action, again every actionWaitPoll until it ends
// or wait runs out.
func (h *Handler) waitForAction(ctx context.Context, store BrowserStore, accountID, id string, seq int,
	wait time.Duration) (agentstore.SandboxActionResult, error) {
	deadline := h.now().Add(wait)
	for {
		res, err := store.SandboxActionResult(ctx, accountID, id, seq)
		if err != nil || res.State == agentstore.SandboxActionDone || !h.now().Before(deadline) {
			return res, err
		}
		select {
		case <-ctx.Done():
			return res, nil
		case <-time.After(actionWaitPoll):
		}
	}
}

// actionWait reads GET …/actions/{seq}'s wait parameter, in seconds.
func actionWait(r *http.Request) (time.Duration, *api.Problem) {
	v := r.URL.Query().Get("wait")
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(strings.TrimSuffix(v, "s"))
	if err != nil || n < 0 || n > api.SandboxActionWaitMaxSec {
		return 0, api.ErrValidation("wait must be 0-" + strconv.Itoa(api.SandboxActionWaitMaxSec) + " seconds")
	}
	return time.Duration(n) * time.Second, nil
}

// desktopActionRefusal refuses an action on a session that is not a
// browser session, unless it is a desktop session asking for a person's
// help or typing a secret, with that switch on (ADR-20261124075005
// amendment 27). Every other desktop action stays the agent's tool.
func (h *Handler) desktopActionRefusal(sb agentstore.Sandbox, kind string) *api.Problem {
	if sb.DesktopResolution == "" || (kind != api.SandboxDesktopActionRequestHelp && kind != api.SandboxDesktopActionTypeSecret) {
		return api.NewProblem(http.StatusConflict, api.CodeSandboxNotBrowser, "Not a browser session",
			"browser actions need a session created with browser: true; a desktop session takes only "+
				api.SandboxDesktopActionRequestHelp+" and "+api.SandboxDesktopActionTypeSecret)
	}
	if kind == api.SandboxDesktopActionRequestHelp && !h.DesktopHelp {
		return api.ErrSandboxUnsupported(kind, "asking a person for help is not available on this platform yet")
	}
	if kind == api.SandboxDesktopActionTypeSecret && !h.TypeSecrets {
		return api.ErrSandboxUnsupported(kind, "typing a secret is not available on this platform yet")
	}
	return nil
}

// desktopAPIActionArgs is a desktop help or type-secret action's body as
// the store records it: its reason or its credential's name as the text.
func desktopAPIActionArgs(body api.SandboxActionRequest) (agentstore.SandboxActionArgs, *api.Problem) {
	var args agentstore.SandboxActionArgs
	switch body.Kind {
	case api.SandboxDesktopActionRequestHelp:
		if body.Name != "" || body.Text != nil {
			return args, api.ErrValidation("desktop_request_help takes a reason only")
		}
		args.Text = body.Reason
	default:
		if body.Reason != "" || body.Text != nil {
			return args, api.ErrValidation("desktop_type_secret takes the typed credential's name only, never its value")
		}
		args.Text = body.Name
	}
	if refusal := agentstore.ValidateDesktopAction(body.Kind, args); refusal != "" {
		return args, api.ErrValidation(refusal)
	}
	return args, nil
}

// browserHelpRefusal refuses request_help while this control plane has it
// or the live view switched off, and on a plan whose sessions have no live
// view for a person to help in (ADR-20261202083459 amendment 1).
func (h *Handler) browserHelpRefusal(acct state.Account, kind string) *api.Problem {
	switch {
	case kind != api.SandboxBrowserActionRequestHelp:
		return nil
	case !h.BrowserHelp || !h.BrowserLive:
		return api.ErrSandboxBrowserHelpUnavailable()
	case api.SandboxLiveViewersMax[acct.Plan.PlanIndex()] < 1:
		return api.ErrSandboxLiveGated(acct.Plan)
	}
	return nil
}

// formActionsRefusal refuses the browser form and page actions while this
// control plane has them switched off (ADR-20261211201414 §8).
func (h *Handler) formActionsRefusal(body api.SandboxActionRequest, args agentstore.SandboxActionArgs) *api.Problem {
	if h.BrowserFormActions {
		return nil
	}
	if api.UsesSandboxBrowserFormActions(body.Kind, args.Button, args.WaitFor, args.SandboxBrowserForm) ||
		body.Kind == api.SandboxBrowserActionMCP && body.Tool == api.SandboxBrowserMCPDragTool {
		return api.ErrSandboxBrowserFormActionsUnavailable()
	}
	return nil
}
