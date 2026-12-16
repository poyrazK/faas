package apidserver

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) cancelCheckedRollback(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	id, err := uuid.Parse(r.PathValue("operation"))
	if err != nil || id == uuid.Nil || r.ContentLength != 0 && decodeJSON(r, &struct{}{}) != nil {
		api.WriteProblem(w, api.ErrValidation("provide the checked rollback operation UUID without additional options"))
		return
	}
	store, ok := s.store.(state.CheckedRollbackStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("checked rollback store is unavailable"))
		return
	}
	ctx := r.Context()
	actor := actorAccount(r, acct)
	var op api.RollbackOperation
	var changed bool
	cancel := func(writeCtx context.Context) error {
		var cancelErr error
		op, changed, cancelErr = state.CancelCheckedRollback(writeCtx, store, app.AccountID, app.ID, id.String(), actor.ID)
		return cancelErr
	}
	pending, err := store.GetCheckedRollback(ctx, app.AccountID, app.ID, id.String())
	if err == nil {
		if pending.ActiveRollbackStage() != nil {
			err = s.withRollbackRestore(ctx, pending, cancel)
		} else {
			err = cancel(ctx)
		}
	}
	switch {
	case errors.Is(err, state.ErrNotFound):
		s.notFound(w, "checked rollback")
		return
	case errors.Is(err, state.ErrCheckedRollbackChanged):
		detail := "Only a pending standalone app rollback can be cancelled. Inspect the current operation."
		if op.Status == "routing" || op.Status == "complete" || op.AuditID != "" {
			detail = "Routing has started. Wait for completion, then preview rollback undo if available."
		} else if op.Code == api.CodeRollbackCutoverExpired {
			detail = "The cutover deadline has already expired. Start a new checked rollback if needed."
		}
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "rollback_not_cancellable", "Cannot cancel rollback", detail))
		return
	case err != nil:
		api.WriteProblem(w, api.ErrCapacity("could not cancel the checked rollback"))
		return
	}
	if changed && s.audit != nil {
		s.audit.Emit(ctx, "app.rollback.cancelled", &acct.ID, map[string]any{"app_id": app.ID, "operation_id": op.ID, "target_deployment_id": op.TargetDeploymentID, "cancelled_by": op.CancelledBy, "stopped_at": op.StoppedAt})
	}
	writeJSON(w, http.StatusOK, op)
}

func (s *server) rollbackRestoreObservations(r *http.Request, acct state.Account, app state.App, op api.RollbackOperation) ([]bindingPromotionObservation, *api.Problem, error) {
	current, err := s.store.DeploymentByID(r.Context(), op.CurrentDeploymentID)
	if err != nil {
		return nil, nil, err
	}
	if current.AppID != app.ID {
		return nil, nil, state.ErrCheckedRollbackChanged
	}
	observations, problem := s.serviceRecipientBindingObservation(r, acct, app, current)
	return observations, problem, nil
}

// Returning traffic is an increase on the predecessor. Obtain fresh binding
// evidence even for a cancellation or a failed target policy check.
func (s *server) withRollbackRestore(ctx context.Context, op api.RollbackOperation, write func(context.Context) error) error {
	app, err := s.store.AppByID(ctx, op.AppID)
	if err != nil {
		return err
	}
	acct, err := state.AppResourceAccount(ctx, s.store, app)
	if err != nil {
		return err
	}
	ctx = context.WithValue(ctx, bindingReleaseWorkerReadsKey{}, true)
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
	if err != nil {
		return err
	}
	observations, problem, err := s.rollbackRestoreObservations(r, acct, app, op)
	if err != nil {
		return err
	}
	if problem != nil {
		return problem
	}
	if problem, err = s.withBindingReleaseObservations(r, acct, app, observations, write); problem != nil {
		return problem
	}
	return err
}
