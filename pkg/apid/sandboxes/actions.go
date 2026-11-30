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
		idempotencyKey string) (agentstore.SandboxAction, bool, error)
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
	sb, err := h.Store.Sandbox(r.Context(), acct.ID, id)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.action.session", err))
		return
	}
	if !sb.Browser {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeSandboxNotBrowser, "Not a browser session",
			"browser actions need a session created with browser: true"))
		return
	}
	limit := api.SandboxBrowserActionsMax[acct.Plan.PlanIndex()]
	switch th, err := store.BrowserSessionThread(r.Context(), acct.ID, id); {
	case err == nil && th.EndpointID != "":
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeSandboxAgentBrowser, "Agent browser session",
			"gregale_browser opened this session for an agent thread; only that thread acts on it"))
		return
	case err == nil && th.Actions >= limit:
		api.WriteProblem(w, api.ErrAgentLimit(acct.Plan, "SandboxBrowserActionsMax", limit, th.Actions+1))
		return
	case err != nil && !errors.Is(err, agentstore.ErrNotFound):
		api.WriteProblem(w, h.problem(acct, "sandbox.action.thread", err))
		return
	}
	args := agentstore.SandboxActionArgs{URL: body.URL, Ref: body.Ref, Submit: body.Submit, Key: body.Key, Direction: body.Direction,
		MaxChars: body.MaxChars, Screenshot: body.Screenshot, Values: body.Values, WaitFor: body.WaitFor, WaitMS: body.WaitMS,
		Paths: body.Paths, Tab: body.Tab}
	if body.Text != nil {
		args.Text = *body.Text
	}
	if args.MaxChars == 0 {
		args.MaxChars = api.SandboxBrowserSnapshotDefaultChars
	}
	if body.Kind == "type" && body.Text == nil {
		api.WriteProblem(w, api.ErrValidation("type needs a ref from the last snapshot and the text to enter"))
		return
	}
	timeout := api.SandboxBrowserActionTimeoutSec[acct.Plan.PlanIndex()]
	if refusal := agentstore.ValidateSandboxAction(body.Kind, args, sb.NetworkMode, timeout); refusal != "" {
		api.WriteProblem(w, api.ErrValidation(refusal))
		return
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if len(key) > 255 {
		api.WriteProblem(w, api.ErrValidation("Idempotency-Key must be at most 255 characters"))
		return
	}
	if key == "" {
		key = randomActionKey()
	}
	action, existing, err := store.CreateSandboxAPIAction(r.Context(), acct.ID, id, body.Kind, args, key)
	if errors.Is(err, agentstore.ErrIdempotencyKeyReused) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation, "Idempotency-Key reused",
			"this Idempotency-Key already recorded another kind of action on the session"))
		return
	}
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.action.create", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusAccepted, api.SandboxActionAccepted{SandboxID: id, Seq: action.Seq, Kind: body.Kind,
		State: agentstore.SandboxActionPending, ResultURL: "/v1/sandboxes/" + id + "/actions/" + strconv.Itoa(action.Seq), Existing: existing})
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
	limit, before := 50, 0
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 200 {
			api.WriteProblem(w, api.ErrValidation("limit must be 1-200"))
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
			State: a.State, ExitCode: a.ExitCode, CreatedAt: a.CreatedAt, FinishedAt: a.FinishedAt, HasScreenshot: a.ScreenshotBytes > 0})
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
