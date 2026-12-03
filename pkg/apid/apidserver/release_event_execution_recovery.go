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

func (s *server) previewReleaseEventExecutionRecovery(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ctx, cancel := context.WithTimeout(r.Context(), api.EventReplayPreviewReadTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	store, d, ok := releaseEventRecoveryStore[state.ReleaseEventExecutionRecoveryStore](s, w, r, acct)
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
		s.writeReleaseEventRecoveryProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *server) listReleaseEventExecutionRecoveryItems(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ctx, cancel := context.WithTimeout(r.Context(), api.EventReplayPreviewReadTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	store, d, ok := releaseEventRecoveryStore[state.ReleaseEventExecutionRecoveryStore](s, w, r, acct)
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
		s.writeReleaseEventRecoveryProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *server) applyReleaseEventExecutionRecovery(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ctx, cancel := context.WithTimeout(r.Context(), api.EventReplayBackfillRequestTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	store, d, ok := releaseEventRecoveryStore[state.ReleaseEventExecutionRecoveryStore](s, w, r, acct)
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
		s.writeReleaseEventRecoveryProblem(w, r, err)
		return
	}
	s.audit.Emit(ctx, "deployment.event_recovery.execution_approved", &acct.ID, map[string]any{
		"deployment_id": d.ID, "app_id": d.AppID, "recovery_job_id": job.ID,
	})
	w.Header().Set("Location", "/v1/deployments/"+d.ID+"/event-recovery/executions/"+job.ID+"/items")
	writeJSON(w, http.StatusAccepted, job)
}
