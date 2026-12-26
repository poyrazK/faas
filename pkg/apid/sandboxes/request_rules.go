package sandboxes

// Browser session request control (ADR-20261214102716): rules from create,
// and GET/PUT /v1/sandboxes/{id}/browser/request-rules, which replaces them
// on a running session through a request_rules action.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// RequestRulesStore replaces sessions' request rules; *agentstore.Store
// implements it.
type RequestRulesStore interface {
	ActionStore
	UpdateSandboxRequestRules(ctx context.Context, accountID, sessionID string, rules api.SandboxBrowserRequestRules,
		idempotencyKey string, maxReads int) (agentstore.SandboxAction, error)
}

// requestRulesBodyMaxBytes bounds a PUT body: the list's JSON limit with
// room for whitespace.
var requestRulesBodyMaxBytes = int64(2 * api.SandboxBrowserRequestRulesMaxBytes)

// validRequestRules records a browser session's create-time rules (§3).
// Only a browser session (not a desktop one) takes them, and only while the
// switch is on.
func (h *Handler) validRequestRules(a *agentstore.SandboxAdmission, in api.SandboxBrowserRequestRules) *api.Problem {
	if in.Empty() {
		return nil
	}
	if !h.BrowserRequestRules {
		return api.ErrSandboxBrowserRequestRulesUnavailable()
	}
	if !a.Browser || a.DesktopResolution != "" || a.Preset == api.SandboxPresetDesktop {
		return api.ErrValidation("request_rules and block_resource_types go with browser: true")
	}
	if p := requestRulesProblem(in); p != nil {
		return p
	}
	a.RequestRules = in
	return nil
}

func requestRulesProblem(in api.SandboxBrowserRequestRules) *api.Problem {
	p := api.ValidateSandboxBrowserRequestRules(in)
	if p == nil {
		return nil
	}
	if p.Code == api.CodeSandboxBrowserRequestRuleSecret {
		return api.NewProblem(http.StatusBadRequest, p.Code, "Secret in a request rule", p.Detail)
	}
	return api.ErrValidation(p.Detail)
}

// requestRulesSession is the account's browser session a rules route acts
// on, or false after writing why not.
func (h *Handler) requestRulesSession(w http.ResponseWriter, r *http.Request, acct state.Account, op string,
	session func(http.ResponseWriter, *http.Request, state.Account, string) (agentstore.Sandbox, bool)) (RequestRulesStore, agentstore.Sandbox, bool) {
	if !h.configured(w) {
		return nil, agentstore.Sandbox{}, false
	}
	store, ok := h.Store.(RequestRulesStore)
	if !ok || !h.BrowserRequestRules {
		api.WriteProblem(w, api.ErrSandboxBrowserRequestRulesUnavailable())
		return nil, agentstore.Sandbox{}, false
	}
	sb, ok := session(w, r, acct, op)
	if !ok {
		return nil, agentstore.Sandbox{}, false
	}
	if !sb.Browser || sb.DesktopResolution != "" {
		api.WriteProblem(w, api.ErrValidation("request rules go with a browser session"))
		return nil, agentstore.Sandbox{}, false
	}
	// A session gregale_browser opened for an agent thread is that thread's
	// alone, as for every other action.
	if p := h.apiActionSessionRefusal(r.Context(), store, acct, sb, api.SandboxBrowserActionRequestRules); p != nil {
		api.WriteProblem(w, p)
		return nil, agentstore.Sandbox{}, false
	}
	return store, sb, true
}

// GetRequestRules handles GET /v1/sandboxes/{id}/browser/request-rules: the
// stored list, and each rule's hits when the browser is running (ready) and
// answers within SandboxBrowserRequestRulesWaitSec. A frozen session is not
// woken for a read: it answers without hits.
func (h *Handler) GetRequestRules(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, sb, ok := h.requestRulesSession(w, r, acct, "sandbox.request_rules.get", h.readableSandbox)
	if !ok {
		return
	}
	out := requestRulesView(sb)
	if sb.State == agentstore.SandboxReady {
		args := agentstore.SandboxActionArgs{RequestRules: &api.SandboxBrowserRequestRulesAction{Get: true}}
		limit := api.SandboxBrowserCaptureReadsMax[acct.Plan.PlanIndex()]
		if action, _, err := store.CreateSandboxAPIAction(r.Context(), acct.ID, sb.ID, api.SandboxBrowserActionRequestRules,
			args, randomActionKey(), limit); err == nil {
			if res, err := h.waitForRequestRules(r.Context(), store, acct.ID, sb.ID, action.Seq); err == nil && res.State == agentstore.SandboxActionDone {
				out.Hits = guestRuleHits(res)
			}
		}
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// PutRequestRules handles PUT /v1/sandboxes/{id}/browser/request-rules.
func (h *Handler) PutRequestRules(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, sb, ok := h.requestRulesSession(w, r, acct, "sandbox.request_rules.put", h.executionSandbox)
	if !ok {
		return
	}
	var body api.SandboxBrowserRequestRules
	if !httpkit.DecodeJSONLimit(w, r, &body, requestRulesBodyMaxBytes) {
		return
	}
	if p := requestRulesProblem(body); p != nil {
		api.WriteProblem(w, p)
		return
	}
	// The rules and the action that carries them commit together: a session
	// whose read budget is used up keeps its rules.
	limit := api.SandboxBrowserCaptureReadsMax[acct.Plan.PlanIndex()]
	action, err := store.UpdateSandboxRequestRules(r.Context(), acct.ID, sb.ID, body, randomActionKey(), limit)
	if errors.Is(err, agentstore.ErrSandboxRequestRulesNotRunning) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeSandboxBrowserRequestRulesNotRunning, "Browser not running",
			"request rules change on a session whose browser is running (ready); this one is "+sb.State+
				". Set them at create, or once the session is ready"))
		return
	}
	if err != nil {
		api.WriteProblem(w, h.createActionProblem(acct, limit, err))
		return
	}
	rev := action.Args.RequestRules.Revision
	sb.RequestRules, sb.RequestRulesRevision = body, rev
	out := requestRulesView(sb)
	res, err := h.waitForRequestRules(r.Context(), store, acct.ID, sb.ID, action.Seq)
	switch {
	case err != nil:
		api.WriteProblem(w, h.problem(acct, "sandbox.request_rules.action", err))
	case res.State != agentstore.SandboxActionDone:
		httpkit.WriteJSON(w, http.StatusAccepted, out)
	case res.ExitCode == nil || *res.ExitCode != 0:
		api.WriteProblem(w, requestRulesActionProblem(res))
	default:
		out.AppliedRevision = rev
		out.Hits = guestRuleHits(res)
		httpkit.WriteJSON(w, http.StatusOK, out)
	}
}

// waitForRequestRules waits SandboxBrowserRequestRulesWaitSec for a
// request_rules action to end.
func (h *Handler) waitForRequestRules(ctx context.Context, store ActionStore, accountID, id string, seq int) (agentstore.SandboxActionResult, error) {
	deadline := h.now().Add(time.Duration(api.SandboxBrowserRequestRulesWaitSec) * time.Second)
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

// requestRulesActionProblem is a failed request_rules action as a problem: a
// guest from before request rules is 409 unsupported (Consequences).
func requestRulesActionProblem(res agentstore.SandboxActionResult) *api.Problem {
	out := strings.TrimSpace(string(res.Output))
	if strings.Contains(out, "predates request rules") || strings.Contains(out, "kind must be one of") {
		return api.NewProblem(http.StatusConflict, api.CodeSandboxBrowserRequestRulesUnsupported, "Request rules unsupported",
			"this session's browser predates request rules; the stored rules apply to a session started on a current image")
	}
	if out == "" {
		out = "the browser did not take the rules"
	}
	return api.NewProblem(http.StatusBadGateway, api.CodeSandboxBrowserRequestRulesFailed, "Request rules not applied",
		out+"; they are stored and apply to the session's next start")
}

// requestRulesView is a session's stored rules.
func requestRulesView(sb agentstore.Sandbox) api.SandboxBrowserRequestRulesView {
	return api.SandboxBrowserRequestRulesView{SandboxBrowserRequestRules: sb.RequestRules,
		Revision: sb.RequestRulesRevision, AppliedRevision: sb.RequestRulesAppliedRevision}
}

// guestRuleHits reads the hits from a request_rules action's output; the
// preset's hits are kept under its id.
func guestRuleHits(res agentstore.SandboxActionResult) []api.SandboxBrowserRequestRuleHits {
	var v struct {
		Hits []api.SandboxBrowserRequestRuleHits `json:"hits"`
	}
	if json.Unmarshal(res.Output, &v) != nil {
		return nil
	}
	return v.Hits
}
