// Package releaseevents owns the release event recovery, routing recovery,
// retry batch, receipt watch and event handler check endpoints (ADR-982).
// pkg/apid/apidserver keeps the route table and builds a Handler from its
// server dependencies.
package releaseevents

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/state"
)

// Auditor records customer audit events.
type Auditor interface {
	Emit(ctx context.Context, kind string, accountID *string, data map[string]any)
}

// Handler serves the release event endpoints. Every field is required unless
// its comment says otherwise.
type Handler struct {
	Store state.Store
	Log   *slog.Logger
	Audit Auditor
	// AccessAudit records route authorization decisions; nil skips them.
	AccessAudit authz.AuditEmitter
	// LoadDeployment resolves the {id} deployment and its app, writing the
	// problem itself when it returns false.
	LoadDeployment func(http.ResponseWriter, *http.Request, state.Account) (state.Deployment, state.App, bool)
	// AuthorizeApp checks the caller's grant on a named app.
	AuthorizeApp func(*http.Request, state.Account, state.App) *api.Problem
	// ReplayProblem maps a plain invocation replay error to its problem.
	ReplayProblem func(err error, invocationID string) *api.Problem
	// Sandboxes backs the event handler check; nil makes it unavailable.
	Sandboxes *HandlerCheckDeps
}

func writeJSON(w http.ResponseWriter, status int, v any) { httpkit.WriteJSON(w, status, v) }

// actorAccount is the authenticated actor, or fallback when none is attached.
func actorAccount(r *http.Request, fallback state.Account) state.Account {
	if actor, _, ok := middleware.AccountFromContext(r); ok {
		return actor
	}
	return fallback
}

// recoveryStore loads the deployment, checks the caller's grant on its app and
// returns the store as T.
func recoveryStore[T any](h Handler, w http.ResponseWriter, r *http.Request, acct state.Account) (T, state.Deployment, bool) {
	var unavailable T
	w.Header().Set("Cache-Control", "no-store")
	d, app, ok := h.LoadDeployment(w, r, acct)
	if !ok {
		return unavailable, d, false
	}
	if problem := h.AuthorizeApp(r, acct, app); problem != nil {
		api.WriteProblem(w, problem)
		return unavailable, d, false
	}
	store, ok := any(h.Store).(T)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("release event recovery is unavailable"))
	}
	return store, d, ok
}

// RecoveryStatus reads the release's event recovery verification, or nil.
func RecoveryStatus(ctx context.Context, store state.Store, log *slog.Logger, app state.App, deploymentID string) *api.ReleaseEventRecoveryStatus {
	reader, ok := store.(state.ReleaseEventRecoveryStatusStore)
	if !ok {
		return nil
	}
	status, err := reader.ReadReleaseEventRecoveryStatus(ctx, app.AccountID, app.ID, deploymentID)
	if err != nil {
		log.Warn("read release event recovery verification", "deployment", deploymentID, "err", err)
		return nil
	}
	return status
}

func (h Handler) PreviewRecovery(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ctx, cancel := context.WithTimeout(r.Context(), api.EventReplayPreviewReadTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	store, d, ok := recoveryStore[state.ReleaseEventRecoveryStore](h, w, r, acct)
	if !ok {
		return
	}
	query := r.URL.Query()
	opts := api.ReleaseEventRecoveryPreviewOptions{SubscriptionID: query.Get("subscription_id"), After: query.Get("after")}
	if raw := query.Get("limit"); raw != "" {
		var err error
		opts.Limit, err = strconv.Atoi(raw)
		if err != nil || opts.Limit < 1 || opts.Limit > api.EventReplayPreviewPageMax {
			api.WriteProblem(w, api.ErrValidation("limit must be between 1 and 100"))
			return
		}
	}
	preview, err := store.PreviewReleaseEventRecovery(ctx, acct.ID, d.AppID, d.ID, opts)
	if err != nil {
		h.writeRecoveryProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (h Handler) ApplyRecovery(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ctx, cancel := context.WithTimeout(r.Context(), api.EventReplayBackfillRequestTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	store, d, ok := recoveryStore[state.ReleaseEventRecoveryStore](h, w, r, acct)
	if !ok {
		return
	}
	var req api.ReleaseEventRecoveryRequest
	if err := httpkit.DecodeJSONSized(r, &req, 8<<10); err != nil || req.Selection == "" {
		api.WriteProblem(w, api.ErrValidation("supply a selection from the release event recovery preview"))
		return
	}
	job, err := store.ApplyReleaseEventRecovery(ctx, acct.ID, d.AppID, d.ID, req.Selection)
	if err != nil {
		h.writeRecoveryProblem(w, r, err)
		return
	}
	h.Audit.Emit(ctx, "deployment.event_recovery.backfill_created", &acct.ID, map[string]any{
		"deployment_id": d.ID, "app_id": d.AppID, "subscription_id": job.SubscriptionID, "backfill_job_id": job.ID,
	})
	w.Header().Set("Location", "/v1/event-replays/"+job.ID)
	writeJSON(w, http.StatusAccepted, job)
}

func (h Handler) PreviewExecutionRecovery(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ctx, cancel := context.WithTimeout(r.Context(), api.EventReplayPreviewReadTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	store, d, ok := recoveryStore[state.ReleaseEventExecutionRecoveryStore](h, w, r, acct)
	if !ok {
		return
	}
	query := r.URL.Query()
	var limit int
	if raw := query.Get("limit"); raw != "" {
		var err error
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > api.EventReplayPreviewPageMax {
			api.WriteProblem(w, api.ErrValidation("limit must be between 1 and 100"))
			return
		}
	}
	preview, err := store.PreviewReleaseEventExecutionRecovery(ctx, acct.ID, d.AppID, d.ID, query.Get("after"), limit)
	if err != nil {
		h.writeRecoveryProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (h Handler) ListExecutionRecoveryItems(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ctx, cancel := context.WithTimeout(r.Context(), api.EventReplayPreviewReadTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	store, d, ok := recoveryStore[state.ReleaseEventExecutionRecoveryStore](h, w, r, acct)
	if !ok {
		return
	}
	query := r.URL.Query()
	after, err := strconv.ParseInt(query.Get("after"), 10, 64)
	if query.Get("after") != "" && (err != nil || after < 0) {
		api.WriteProblem(w, api.ErrValidation("after must be a nonnegative position"))
		return
	}
	problem, limit := api.ParseLimit(query.Get("limit"), api.EventRecoveryItemsPageMax, api.EventRecoveryItemsPageMax, "recovery items")
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	items, err := store.ListReleaseEventExecutionRecoveryItems(ctx, acct.ID, d.AppID, d.ID, r.PathValue("jobID"), after, limit)
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Recovery job not found", "No retained handler recovery job for this release."))
		return
	}
	if err != nil {
		h.writeRecoveryProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (h Handler) ApplyExecutionRecovery(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ctx, cancel := context.WithTimeout(r.Context(), api.EventReplayBackfillRequestTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	store, d, ok := recoveryStore[state.ReleaseEventExecutionRecoveryStore](h, w, r, acct)
	if !ok {
		return
	}
	var req api.ReleaseEventRecoveryRequest
	if err := httpkit.DecodeJSONSized(r, &req, 16<<10); err != nil || req.Selection == "" {
		api.WriteProblem(w, api.ErrValidation("supply a selection from the execution recovery preview"))
		return
	}
	job, err := store.ApplyReleaseEventExecutionRecovery(ctx, acct.ID, d.AppID, d.ID, req.Selection)
	if err != nil {
		h.writeRecoveryProblem(w, r, err)
		return
	}
	h.Audit.Emit(ctx, "deployment.event_recovery.execution_approved", &acct.ID, map[string]any{
		"deployment_id": d.ID, "app_id": d.AppID, "recovery_job_id": job.ID,
	})
	w.Header().Set("Location", "/v1/deployments/"+d.ID+"/event-recovery/executions/"+job.ID+"/items")
	writeJSON(w, http.StatusAccepted, job)
}

func (h Handler) writeRecoveryProblem(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, state.ErrReleaseEventRecoveryQuery):
		api.WriteProblem(w, api.ErrValidation(err.Error()))
	case errors.Is(err, state.ErrReleaseEventRecoveryWindow), errors.Is(err, state.ErrRoutingIncidentRecoveryNotRestored):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeReleaseEventRecoveryUnavailable, "Release event recovery unavailable", err.Error()))
	case errors.Is(err, state.ErrReleaseEventRecoveryChanged), errors.Is(err, state.ErrConflict), errors.Is(err, state.ErrNotFound):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeReleaseEventRecoveryChanged, "Release event recovery changed", state.ErrReleaseEventRecoveryChanged.Error()))
	case errors.Is(err, state.ErrEventReplayBackfillQuota):
		api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests, "event_replay_backfill_limit", "Active backfill limit reached", err.Error()))
	case errors.Is(err, state.ErrEventRecoveryQuota):
		api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests, "event_recovery_job_limit", "Active recovery limit reached", err.Error()))
	case errors.Is(err, context.DeadlineExceeded), errors.Is(r.Context().Err(), context.DeadlineExceeded):
		api.WriteProblem(w, api.ErrCapacity("release event recovery timed out"))
	default:
		httpkit.WriteCustomerInternalProblem(w, r, h.Log, "release event recovery", "Gregale could not prepare release event recovery.", "Retry in a moment.", err)
	}
}
