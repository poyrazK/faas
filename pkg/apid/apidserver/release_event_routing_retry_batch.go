package apidserver

import (
	"errors"
	"net/http"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) createReleaseEventRoutingRetryBatch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.loadReleaseEventRoutingRecovery(w, r, acct)
	if !ok {
		return
	}
	var request api.ReleaseEventRoutingRetryBatchRequest
	if err := httpkit.DecodeJSONSized(r, &request, 32<<10); err != nil {
		api.WriteProblem(w, api.ErrValidation("Supply a batch key and the selected routing retry details."))
		return
	}
	d := scope.deployment
	out, created, err := scope.store.CreateReleaseEventRoutingRetryBatch(r.Context(), acct.ID, d.AppID, d.ID, scope.incident, request,
		routingRecoveryRetryAuthorization(r, acct, scope.subscriber.OrgID))
	switch {
	case errors.Is(err, state.ErrReleaseEventRecoveryQuery):
		api.WriteProblem(w, api.ErrValidation("Supply a UUID batch key and between 1 and 100 distinct retry items with their exact acceptances and generations."))
	case errors.Is(err, state.ErrReleaseEventRoutingRetryBatchKeyConflict):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "retry_batch_key_conflict", "Retry batch key already used", err.Error()))
	case errors.Is(err, state.ErrOrgAccessRevoked):
		api.WriteProblem(w, api.ErrOrgRoleForbidden("retry these routing recovery items"))
	case err != nil:
		s.writeReleaseEventRoutingRecoveryProblem(w, r, err)
	default:
		if created {
			s.audit.Emit(r.Context(), "deployment.event_routing_recovery.retry_batch_created", &acct.ID, map[string]any{
				"deployment_id": d.ID, "app_id": d.AppID, "routing_incident_id": scope.incident,
				"batch_id": out.Batch.BatchID, "item_count": out.Batch.ItemCount,
			})
		}
		w.Header().Set("Location", r.URL.Path+"/"+out.Batch.BatchID)
		out.CanCancel = out.Batch.PendingCount+out.Batch.WaitingCount > 0
		writeJSON(w, http.StatusAccepted, out)
	}
}

func (s *server) listReleaseEventRoutingRetryBatches(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.loadReleaseEventRoutingRecovery(w, r, acct)
	if !ok {
		return
	}
	d := scope.deployment
	out, err := scope.store.ListReleaseEventRoutingRetryBatches(r.Context(), acct.ID, d.AppID, d.ID, scope.incident, r.URL.Query().Get("after"))
	if err != nil {
		s.writeReleaseEventRoutingRecoveryProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) cancelReleaseEventRoutingRetryBatch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.loadReleaseEventRoutingRecovery(w, r, acct)
	if !ok {
		return
	}
	d := scope.deployment
	out, changed, err := scope.store.CancelReleaseEventRoutingRetryBatch(r.Context(), acct.ID, d.AppID, d.ID, scope.incident, r.PathValue("batch_id"),
		routingRecoveryRetryAuthorization(r, acct, scope.subscriber.OrgID))
	switch {
	case errors.Is(err, state.ErrNotFound):
		s.notFound(w, "no such retry batch in this routing incident")
	case errors.Is(err, state.ErrOrgAccessRevoked):
		api.WriteProblem(w, api.ErrOrgRoleForbidden("cancel these routing recovery retries"))
	case err != nil:
		s.writeReleaseEventRoutingRecoveryProblem(w, r, err)
	default:
		if changed {
			cancellation := out.Batch.Cancellation
			s.audit.Emit(r.Context(), "deployment.event_routing_recovery.retry_batch_cancelled", &acct.ID, map[string]any{
				"deployment_id": d.ID, "app_id": d.AppID, "routing_incident_id": scope.incident, "batch_id": out.Batch.BatchID,
				"actor_account_id": cancellation.ActorAccountID, "cancelled_count": cancellation.CancelledCount, "queued_count": out.Batch.QueuedCount,
			})
		}
		writeJSON(w, http.StatusOK, out)
	}
}

func (s *server) getReleaseEventRoutingRetryBatch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.loadReleaseEventRoutingRecovery(w, r, acct)
	if !ok {
		return
	}
	d := scope.deployment
	out, err := scope.store.ReadReleaseEventRoutingRetryBatch(r.Context(), acct.ID, d.AppID, d.ID, scope.incident, r.PathValue("batch_id"))
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "no such retry batch in this routing incident")
		return
	}
	if err != nil {
		s.writeReleaseEventRoutingRecoveryProblem(w, r, err)
		return
	}
	if s.canRetryReleaseRoutingRecovery(r, acct, scope) {
		out.CanCancel = out.Batch.PendingCount+out.Batch.WaitingCount > 0
		if out.LatestHandlerRetry != nil {
			out.LatestHandlerRetry.CanCancel = out.LatestHandlerRetry.HasRemaining()
		}
	} else {
		for _, item := range out.Items {
			if item.Delivery != nil {
				item.Delivery.HandlerRetry = nil
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) retryReleaseEventRoutingBatchHandler(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.loadReleaseEventRoutingRecovery(w, r, acct)
	if !ok {
		return
	}
	const invalidRequest = "Supply the exact handler retry details from the batch item."
	var request api.ReleaseEventRoutingRetryBatchHandlerRequest
	if err := httpkit.DecodeJSONSized(r, &request, 4<<10); err != nil {
		api.WriteProblem(w, api.ErrValidation(invalidRequest))
		return
	}
	d := scope.deployment
	out, linked, err := scope.store.RetryReleaseEventRoutingBatchHandler(r.Context(), acct.ID, d.AppID, d.ID, scope.incident, r.PathValue("batch_id"), request,
		routingRecoveryRetryAuthorization(r, acct, scope.subscriber.OrgID))
	switch {
	case errors.Is(err, state.ErrReleaseEventRecoveryQuery):
		api.WriteProblem(w, api.ErrValidation(invalidRequest))
	case errors.Is(err, state.ErrOrgAccessRevoked):
		api.WriteProblem(w, api.ErrOrgRoleForbidden("retry this subscriber handler"))
	case errors.Is(err, state.ErrConflict), errors.Is(err, state.ErrPlainReplayNotAllowed):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "retry_batch_handler_unavailable", "Handler retry unavailable", "The receipt, subscriber invocation, or its replay has changed or expired. Refresh the retry batch to review the current result."))
	case errors.Is(err, state.ErrNotFound):
		s.notFound(w, "no such retry batch in this routing incident")
	case err != nil:
		api.WriteProblem(w, plainReplayProblem(err, request.ExpectedInvocationID))
	default:
		if linked {
			s.audit.Emit(r.Context(), "deployment.event_routing_recovery.retry_batch_handler_replayed", &acct.ID, map[string]any{
				"deployment_id": d.ID, "app_id": d.AppID, "routing_incident_id": scope.incident,
				"batch_id": out.Batch.BatchID, "position": request.Position, "invocation_id": request.ExpectedInvocationID,
			})
		}
		out.CanCancel = out.Batch.PendingCount+out.Batch.WaitingCount > 0
		w.Header().Set("Location", api.ReleaseEventRoutingRetryBatchURL(d.ID, scope.incident, out.Batch.BatchID))
		writeJSON(w, http.StatusAccepted, out)
	}
}

func (s *server) createReleaseEventRoutingHandlerRetrySelection(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.loadReleaseEventRoutingRecovery(w, r, acct)
	if !ok {
		return
	}
	const invalidRequest = "Supply a UUID request key and between 1 and 100 distinct handler retry items from this batch."
	var request api.ReleaseEventRoutingHandlerRetrySelectionRequest
	if err := httpkit.DecodeJSONSized(r, &request, 64<<10); err != nil {
		api.WriteProblem(w, api.ErrValidation(invalidRequest))
		return
	}
	d, batchID := scope.deployment, r.PathValue("batch_id")
	out, created, err := scope.store.CreateReleaseEventRoutingHandlerRetrySelection(r.Context(), acct.ID, d.AppID, d.ID, scope.incident, batchID,
		request, routingRecoveryRetryAuthorization(r, acct, scope.subscriber.OrgID))
	switch {
	case errors.Is(err, state.ErrReleaseEventRecoveryQuery):
		api.WriteProblem(w, api.ErrValidation(invalidRequest))
	case errors.Is(err, state.ErrReleaseEventRoutingRetryBatchKeyConflict):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "handler_retry_selection_key_conflict", "Handler selection key already used", "This key already belongs to a different handler retry selection."))
	case errors.Is(err, state.ErrOrgAccessRevoked):
		api.WriteProblem(w, api.ErrOrgRoleForbidden("retry these subscriber handlers"))
	case errors.Is(err, state.ErrNotFound):
		s.notFound(w, "no such retry batch in this routing incident")
	case err != nil:
		s.writeReleaseEventRoutingRecoveryProblem(w, r, err)
	default:
		if created {
			s.audit.Emit(r.Context(), "deployment.event_routing_recovery.handler_retry_selection_created", &acct.ID, map[string]any{
				"deployment_id": d.ID, "app_id": d.AppID, "routing_incident_id": scope.incident,
				"batch_id": batchID, "selection_id": out.SelectionID, "item_count": len(out.Items),
			})
		}
		w.Header().Set("Location", api.ReleaseEventRoutingHandlerRetrySelectionURL(d.ID, scope.incident, batchID, out.SelectionID))
		out.CanCancel = out.HasRemaining()
		writeJSON(w, http.StatusAccepted, out)
	}
}

func (s *server) listReleaseEventRoutingHandlerRetrySelections(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.loadReleaseEventRoutingRecovery(w, r, acct)
	if !ok {
		return
	}
	d := scope.deployment
	out, err := scope.store.ListReleaseEventRoutingHandlerRetrySelections(r.Context(), acct.ID, d.AppID, d.ID, scope.incident,
		r.PathValue("batch_id"), r.URL.Query().Get("after"))
	switch {
	case errors.Is(err, state.ErrNotFound):
		s.notFound(w, "no such retry batch in this routing incident")
	case errors.Is(err, state.ErrReleaseEventRecoveryQuery):
		api.WriteProblem(w, api.ErrValidation("Use the next_cursor from this retry batch's handler retry history."))
	case err != nil:
		s.writeReleaseEventRoutingRecoveryProblem(w, r, err)
	default:
		writeJSON(w, http.StatusOK, out)
	}
}

func (s *server) listReleaseEventRoutingIncidentHandlerRetrySelections(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.loadReleaseEventRoutingRecovery(w, r, acct)
	if !ok {
		return
	}
	d, query := scope.deployment, r.URL.Query()
	out, err := scope.store.ListReleaseEventRoutingIncidentHandlerRetrySelections(r.Context(), acct.ID, d.AppID, d.ID, scope.incident,
		query.Get("filter"), query.Get("after"))
	if errors.Is(err, state.ErrReleaseEventRecoveryQuery) {
		api.WriteProblem(w, api.ErrValidation("Use filter in_progress, failed, unavailable, or needs_attention, and a next_cursor from this incident."))
		return
	}
	if err != nil {
		s.writeReleaseEventRoutingRecoveryProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) getReleaseEventRoutingHandlerRetrySelection(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.loadReleaseEventRoutingRecovery(w, r, acct)
	if !ok {
		return
	}
	d := scope.deployment
	out, err := scope.store.ReadReleaseEventRoutingHandlerRetrySelection(r.Context(), acct.ID, d.AppID, d.ID, scope.incident,
		r.PathValue("batch_id"), r.PathValue("selection_id"))
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "no such handler retry selection in this retry batch")
		return
	}
	if err != nil {
		s.writeReleaseEventRoutingRecoveryProblem(w, r, err)
		return
	}
	out.CanCancel = out.HasRemaining() && s.canRetryReleaseRoutingRecovery(r, acct, scope)
	writeJSON(w, http.StatusOK, out)
}

func (s *server) previewReleaseEventRoutingHandlerFollowup(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.loadReleaseEventRoutingRecovery(w, r, acct)
	if !ok {
		return
	}
	d := scope.deployment
	out, err := scope.store.PreviewReleaseEventRoutingHandlerFollowup(r.Context(), acct.ID, d.AppID, d.ID, scope.incident,
		r.PathValue("batch_id"), r.PathValue("selection_id"))
	if err != nil {
		s.writeReleaseEventRoutingRecoveryProblem(w, r, err)
		return
	}
	out.CanConfirm = slices.ContainsFunc(out.Items, func(item api.ReleaseEventRoutingHandlerFollowupPreviewItem) bool {
		return item.Eligible
	}) && s.canRetryReleaseRoutingRecovery(r, acct, scope)
	writeJSON(w, http.StatusOK, out)
}

func (s *server) createReleaseEventRoutingHandlerFollowup(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.loadReleaseEventRoutingRecovery(w, r, acct)
	if !ok {
		return
	}
	const invalidRequest = "Supply a UUID request key, the previewed target window, and the eligible item positions from this selection."
	var request api.ReleaseEventRoutingHandlerFollowupRequest
	if err := httpkit.DecodeJSONSized(r, &request, 8<<10); err != nil {
		api.WriteProblem(w, api.ErrValidation(invalidRequest))
		return
	}
	d, batchID, parentID := scope.deployment, r.PathValue("batch_id"), r.PathValue("selection_id")
	out, created, err := scope.store.CreateReleaseEventRoutingHandlerFollowup(r.Context(), acct.ID, d.AppID, d.ID, scope.incident,
		batchID, parentID, request, routingRecoveryRetryAuthorization(r, acct, scope.subscriber.OrgID))
	switch {
	case errors.Is(err, state.ErrReleaseEventRecoveryQuery):
		api.WriteProblem(w, api.ErrValidation(invalidRequest))
	case errors.Is(err, state.ErrReleaseEventRoutingHandlerFollowupTarget):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "handler_retry_target_changed", "Subscriber release changed", "Refresh the preview to review the current release."))
	case errors.Is(err, state.ErrReleaseEventRoutingRetryBatchKeyConflict):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "handler_retry_selection_key_conflict", "Handler selection key already used", "This key already belongs to a different handler retry selection."))
	case errors.Is(err, state.ErrOrgAccessRevoked):
		api.WriteProblem(w, api.ErrOrgRoleForbidden("retry these subscriber replays"))
	case err != nil:
		s.writeReleaseEventRoutingRecoveryProblem(w, r, err)
	default:
		if created {
			s.audit.Emit(r.Context(), "deployment.event_routing_recovery.handler_retry_followup_created", &acct.ID, map[string]any{
				"deployment_id": d.ID, "routing_incident_id": scope.incident, "batch_id": batchID,
				"selection_id": out.SelectionID, "parent_selection_id": out.ParentSelectionID,
				"target_deployment_id": out.TargetDeploymentID, "item_count": len(out.Items),
			})
		}
		w.Header().Set("Location", api.ReleaseEventRoutingHandlerRetrySelectionURL(d.ID, scope.incident, batchID, out.SelectionID))
		out.CanCancel = out.HasRemaining()
		writeJSON(w, http.StatusAccepted, out)
	}
}

func (s *server) cancelReleaseEventRoutingHandlerRetrySelection(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.loadReleaseEventRoutingRecovery(w, r, acct)
	if !ok {
		return
	}
	d, batchID := scope.deployment, r.PathValue("batch_id")
	out, changed, err := scope.store.CancelReleaseEventRoutingHandlerRetrySelection(r.Context(), acct.ID, d.AppID, d.ID, scope.incident,
		batchID, r.PathValue("selection_id"), routingRecoveryRetryAuthorization(r, acct, scope.subscriber.OrgID))
	switch {
	case errors.Is(err, state.ErrNotFound):
		s.notFound(w, "no such handler retry selection in this retry batch")
	case errors.Is(err, state.ErrOrgAccessRevoked):
		api.WriteProblem(w, api.ErrOrgRoleForbidden("cancel these subscriber handler retries"))
	case err != nil:
		s.writeReleaseEventRoutingRecoveryProblem(w, r, err)
	default:
		if changed {
			s.audit.Emit(r.Context(), "deployment.event_routing_recovery.handler_retry_selection_cancelled", &acct.ID, map[string]any{
				"deployment_id": d.ID, "app_id": d.AppID, "routing_incident_id": scope.incident,
				"batch_id": batchID, "selection_id": out.SelectionID, "cancelled_count": out.Cancellation.CancelledCount,
				"actor_account_id": out.Cancellation.ActorAccountID,
			})
		}
		writeJSON(w, http.StatusOK, out)
	}
}
