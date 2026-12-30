package sandboxes

// Desktop runs in one call (ADR-20261215080439 amendment 7): apid opens a
// desktop session and its run together, and agentd closes the session when
// the run ends. The run is read and cancelled on its session's routes.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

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
	if !httpkit.DecodeJSONLimit(w, r, &body, runRequestMaxBytes) {
		return
	}
	sb, id, _, p := h.startDesktopRun(r, store, acct, body, nil)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	h.answerOneCallRun(w, r, store, acct, sb.ID, id)
}

// startDesktopRun opens the desktop and its run for r's caller; item, when
// given, is the batch item they are for. retry says that a refusal passes.
func (h *Handler) startDesktopRun(r *http.Request, store RunStore, acct state.Account, body api.SandboxDesktopOneCallRunRequest,
	item *agentstore.BrowserRunItem) (sb agentstore.Sandbox, id string, retry bool, p *api.Problem) {
	admission, p := h.prepareDesktopRun(r, store, acct, &body)
	if p != nil {
		return sb, "", p.Status >= http.StatusInternalServerError, p
	}
	return h.openOneCallRun(r, store, acct, admission, body.SandboxDesktopRunRequest, "", item)
}

// openOneCallRun admits a one-call run's session and queues the run with it.
func (h *Handler) openOneCallRun(r *http.Request, store RunStore, acct state.Account, admission agentstore.SandboxAdmission,
	run api.SandboxDesktopRunRequest, startURL string, item *agentstore.BrowserRunItem) (sb agentstore.Sandbox, id string, retry bool, p *api.Problem) {
	admission.BrowserRunItem = item
	limit, maxActive := runsActiveMax(acct, agentstore.Sandbox{Browser: admission.Browser})
	sb, id, err := store.CreateSandboxWithRun(r.Context(), admission, run, runTypedCredentials(admission.Credentials), startURL, maxActive)
	if errors.Is(err, agentstore.ErrBrowserRunItemGone) {
		return sb, "", false, api.NewProblem(http.StatusConflict, codeRunItemGone, "Run already started or cancelled", err.Error())
	}
	if err != nil {
		p = h.createRunProblem(acct, limit, maxActive, err)
		// The store's limits count what is live, so they free up.
		retry = p.Status >= http.StatusInternalServerError || p.Status == http.StatusTooManyRequests ||
			errors.As(err, new(*agentstore.LimitError)) || errors.As(err, new(*agentstore.BrowserProfileInUseError))
		return sb, "", retry, p
	}
	h.audit(r.Context(), "sandbox.created", sb)
	return sb, id, false, nil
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
	if body.SnapshotID != "" {
		// Amendment 9.
		if !h.DesktopRunFiles {
			return agentstore.SandboxAdmission{}, api.ErrSandboxDesktopRunFilesUnavailable()
		}
		body.InputFiles = append([]string{}, body.Files...)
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
	admission, p := h.createAdmission(r, acct, &create)
	if p != nil || body.SnapshotID == "" {
		return admission, p
	}
	// Each use renews the files, so a batch's waiting runs do not outlive
	// theirs. keepScheduleFiles keeps a schedule's until its next run.
	if err := store.RetainSandboxSnapshot(r.Context(), acct.ID, body.SnapshotID, runFilesUntil(acct, h.now())); err != nil {
		return agentstore.SandboxAdmission{}, h.problem(acct, "sandbox.run.files", err)
	}
	return admission, nil
}

// runFilesUntil is how long files used at a time are kept.
func runFilesUntil(acct state.Account, used time.Time) time.Time {
	return used.Add(time.Duration(api.SandboxSnapshotRetentionDays[acct.Plan.PlanIndex()]) * 24 * time.Hour)
}

// keepScheduleFiles keeps the files of a schedule's run past next, its next
// time, however far off that is.
func (h *Handler) keepScheduleFiles(ctx context.Context, runs RunStore, acct state.Account, request json.RawMessage, next time.Time) error {
	var run struct {
		SnapshotID string `json:"snapshot_id"`
	}
	if err := json.Unmarshal(request, &run); err != nil || run.SnapshotID == "" {
		return err
	}
	return runs.RetainSandboxSnapshot(ctx, acct.ID, run.SnapshotID, runFilesUntil(acct, next))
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
		SnapshotID: body.SnapshotID, Credentials: body.Credentials}}
}
