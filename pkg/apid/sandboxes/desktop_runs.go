package sandboxes

// Desktop runs in one call (ADR-20261215080439 amendment 7): apid opens a
// desktop session and its run together, and agentd closes the session when
// the run ends. The run is read and cancelled on its session's routes.

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// CreateDesktopRun handles POST /v1/desktop-runs.
func (h *Handler) CreateDesktopRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.runStore(w)
	if !ok {
		return
	}
	if !h.DesktopRuns {
		api.WriteProblem(w, api.ErrSandboxDesktopRunUnavailable())
		return
	}
	var body api.SandboxDesktopOneCallRunRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	admission, p := h.prepareDesktopRun(r, store, acct, &body)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	limit, maxActive := runsActiveMax(acct, agentstore.Sandbox{})
	sb, id, err := store.CreateSandboxWithRun(r.Context(), admission, body.SandboxDesktopRunRequest,
		runTypedCredentials(admission.Credentials), "", maxActive)
	if err != nil {
		api.WriteProblem(w, h.createRunProblem(acct, limit, maxActive, err))
		return
	}
	h.audit(r.Context(), "sandbox.created", sb)
	h.answerOneCallRun(w, r, store, acct, sb.ID, id)
}

// answerOneCallRun answers the queued run of a session it was opened with.
func (h *Handler) answerOneCallRun(w http.ResponseWriter, r *http.Request, store RunStore, acct state.Account, sessionID, id string) {
	run, err := store.GetSandboxDesktopRun(r.Context(), acct.ID, sessionID, id)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.run.get", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusAccepted, RunView(run, nil))
}

// prepareDesktopRun checks a one-call run, fills in its defaults and returns
// the desktop to admit for it. Its live views stay exposed, privately: a run
// that asks for help needs a person to open them.
func (h *Handler) prepareDesktopRun(r *http.Request, store RunStore, acct state.Account,
	body *api.SandboxDesktopOneCallRunRequest) (agentstore.SandboxAdmission, *api.Problem) {
	if refusal := api.ValidateSandboxDesktopOneCallRun(body); refusal != "" {
		return agentstore.SandboxAdmission{}, api.ErrValidation(refusal)
	}
	if p := h.runRequestRefusal(r.Context(), store, acct, agentstore.Sandbox{}, &body.SandboxDesktopRunRequest); p != nil {
		return agentstore.SandboxAdmission{}, p
	}
	if h.DesktopRunFiles {
		// Amendment 8. A saved profile keeps its own Downloads folder.
		body.FilesMode = api.SandboxDesktopRunFilesDownloads
		if body.DesktopProfile != nil {
			body.FilesMode = api.SandboxDesktopRunFilesFolder
		}
	}
	create := desktopRunSession(acct, *body)
	return h.createAdmission(r, acct, &create)
}

// desktopRunSession is the session a one-call run opens: a desktop with
// gregale_desktop's idle close, that lives as long as the plan allows unless
// the caller says less, as it closes with the run.
func desktopRunSession(acct state.Account, body api.SandboxDesktopOneCallRunRequest) createBody {
	idx := acct.Plan.PlanIndex()
	lifetime := body.LifetimeS
	if lifetime == 0 {
		lifetime = api.SandboxMaxLifetimeSec[idx]
	}
	return createBody{CreateSandboxRequest: api.CreateSandboxRequest{Preset: api.SandboxPresetDesktop, Resolution: body.Resolution,
		DesktopProfile: body.DesktopProfile, Network: body.Network, Locale: body.Locale, Timezone: body.Timezone, RAMMB: body.RAMMB,
		Record: body.Record, IdleTimeoutS: api.SandboxBrowserIdleCloseSec[idx], LifetimeS: lifetime, Labels: body.Labels,
		Credentials: body.Credentials}}
}
