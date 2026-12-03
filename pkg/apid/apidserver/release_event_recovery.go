package apidserver

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) releaseEventRecoveryStatus(ctx context.Context, app state.App, deploymentID string) *api.ReleaseEventRecoveryStatus {
	store, ok := s.store.(state.ReleaseEventRecoveryStatusStore)
	if !ok {
		return nil
	}
	status, err := store.ReadReleaseEventRecoveryStatus(ctx, app.AccountID, app.ID, deploymentID)
	if err != nil {
		s.log.Warn("read release event recovery verification", "deployment", deploymentID, "err", err)
		return nil
	}
	return status
}

func releaseEventRecoveryStore[T any](s *server, w http.ResponseWriter, r *http.Request, acct state.Account) (T, state.Deployment, bool) {
	var unavailable T
	w.Header().Set("Cache-Control", "no-store")
	d, app, ok := s.loadCanaryDeployment(w, r, acct)
	if !ok {
		return unavailable, d, false
	}
	if problem := s.authorizeNamedApp(r, acct, app); problem != nil {
		api.WriteProblem(w, problem)
		return unavailable, d, false
	}
	store, ok := any(s.store).(T)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("release event recovery is unavailable"))
	}
	return store, d, ok
}

func (s *server) previewReleaseEventRecovery(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ctx, cancel := context.WithTimeout(r.Context(), api.EventReplayPreviewReadTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	store, d, ok := releaseEventRecoveryStore[state.ReleaseEventRecoveryStore](s, w, r, acct)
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
		s.writeReleaseEventRecoveryProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *server) applyReleaseEventRecovery(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ctx, cancel := context.WithTimeout(r.Context(), api.EventReplayBackfillRequestTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	store, d, ok := releaseEventRecoveryStore[state.ReleaseEventRecoveryStore](s, w, r, acct)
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
		s.writeReleaseEventRecoveryProblem(w, r, err)
		return
	}
	s.audit.Emit(ctx, "deployment.event_recovery.backfill_created", &acct.ID, map[string]any{
		"deployment_id": d.ID, "app_id": d.AppID, "subscription_id": job.SubscriptionID, "backfill_job_id": job.ID,
	})
	w.Header().Set("Location", "/v1/event-replays/"+job.ID)
	writeJSON(w, http.StatusAccepted, job)
}

func (s *server) writeReleaseEventRecoveryProblem(w http.ResponseWriter, r *http.Request, err error) {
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
		writeCustomerInternalProblem(w, r, s.log, "release event recovery", "Gregale could not prepare release event recovery.", "Retry in a moment.", err)
	}
}
