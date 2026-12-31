package sandboxes

// Browser runs in one call (ADR-20261223230500 §6): apid opens a browser
// session and its run together, and agentd closes the session when the run
// ends. The run is read and cancelled on its session's routes.

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// CreateBrowserRun handles POST /v1/browser-runs.
func (h *Handler) CreateBrowserRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.runStore(w)
	if !ok {
		return
	}
	if !h.BrowserRuns {
		api.WriteProblem(w, api.ErrSandboxBrowserRunUnavailable())
		return
	}
	var body api.SandboxBrowserRunRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	sb, id, _, p := h.startBrowserRun(r, store, acct, body, nil)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	h.answerOneCallRun(w, r, store, acct, sb.ID, id)
}

// startBrowserRun opens the session and its run for r's caller; item, when
// given, is the batch item they are for. retry says that a refusal passes:
// the account or its key has no place for the run now.
func (h *Handler) startBrowserRun(r *http.Request, store RunStore, acct state.Account, body api.SandboxBrowserRunRequest,
	item *agentstore.BrowserRunItem) (sb agentstore.Sandbox, id string, retry bool, p *api.Problem) {
	admission, p := h.prepareBrowserRun(r, store, acct, &body)
	if p != nil {
		return sb, "", p.Status >= http.StatusInternalServerError, p
	}
	return h.openOneCallRun(r, store, acct, admission, body.SandboxDesktopRunRequest, body.StartURL, item)
}

// prepareBrowserRun checks a one-call run, fills in its recipe and defaults,
// and returns the session to admit for it.
func (h *Handler) prepareBrowserRun(r *http.Request, store RunStore, acct state.Account,
	body *api.SandboxBrowserRunRequest) (agentstore.SandboxAdmission, *api.Problem) {
	startURL, p := h.applyRecipe(r.Context(), acct, &body.SandboxDesktopRunRequest)
	switch {
	case p != nil || startURL == "":
	case body.StartURL != "":
		p = api.ErrValidation("a run of a recipe starts at the recipe's page; leave start_url out")
	default:
		body.StartURL = startURL
	}
	if p == nil {
		p = h.runRequestRefusal(r.Context(), store, acct, agentstore.Sandbox{Browser: true}, &body.SandboxDesktopRunRequest)
	}
	if p == nil {
		if refusal := api.ValidateSandboxBrowserRunSession(body); refusal != "" {
			p = api.ErrValidation(refusal)
		}
	}
	if p != nil {
		return agentstore.SandboxAdmission{}, p
	}
	create := browserRunSession(acct, *body)
	admission, p := h.createAdmission(r, acct, &create)
	if p == nil {
		p = replayCredentialRefusal(body.SandboxDesktopRunRequest, runTypedCredentials(admission.Credentials))
	}
	// The session is driven by its run, not over a preview.
	admission.Ports = nil
	return admission, p
}

// browserRunSession is the session a one-call run opens. It lives as long
// as the plan allows unless the caller says less, as it closes with the run.
func browserRunSession(acct state.Account, body api.SandboxBrowserRunRequest) createBody {
	idx := acct.Plan.PlanIndex()
	lifetime := body.LifetimeS
	if lifetime == 0 {
		lifetime = api.SandboxMaxLifetimeSec[idx]
	}
	return createBody{CreateSandboxRequest: api.CreateSandboxRequest{Preset: agentpresets.Names()[0], Browser: true,
		BrowserProfile: body.BrowserProfile, Network: body.Network, Device: body.Device, Locale: body.Locale, Timezone: body.Timezone,
		RequestRules: body.RequestRules, BlockResourceTypes: body.BlockResourceTypes, Record: body.Record, SignedRequests: body.SignedRequests,
		IdleTimeoutS: api.SandboxBrowserIdleCloseSec[idx], LifetimeS: lifetime, Labels: body.Labels,
		Credentials: body.Credentials}}
}
