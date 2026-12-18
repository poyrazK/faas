package apidserver

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func rollbackUndoConflict(detail string) *api.Problem {
	return api.NewProblem(http.StatusConflict, "rollback_undo_unavailable", "Cannot undo rollback", detail)
}

func (s *server) appRollbackUndo(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	id, err := uuid.Parse(r.PathValue("operation"))
	if err != nil || id == uuid.Nil {
		api.WriteProblem(w, api.ErrValidation("provide a checked rollback operation UUID"))
		return
	}
	execute := r.Method == http.MethodPost
	var body api.AppRollbackUndoRequest
	if execute && (decodeJSON(r, &body) != nil || strings.TrimSpace(body.ExpectedAuditID) == "") {
		api.WriteProblem(w, api.ErrValidation("provide expected_audit_id from the undo preview and optional verification flags"))
		return
	}
	reader, ok := s.store.(state.CheckedRollbackStore)
	_, hasTargets := s.store.(state.AppRollbackTargetStore)
	if !ok || !hasTargets {
		api.WriteProblem(w, api.ErrCapacity("rollback undo is unavailable"))
		return
	}
	ctx := r.Context()
	source, err := reader.GetCheckedRollback(ctx, app.AccountID, app.ID, id.String())
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "checked rollback")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read rollback operation"))
		return
	}
	if execute && body.ExpectedAuditID != source.AuditID {
		api.WriteProblem(w, rollbackUndoConflict("The routing audit does not match the reviewed rollback."))
		return
	}
	req := api.RollbackRequest{TargetDeploymentID: &source.CurrentDeploymentID, ExpectedCurrentDeploymentID: &source.TargetDeploymentID, Reason: "Undo rollback " + source.ID, Verify: body.Verify, VerifyBeforeCutover: body.VerifyBeforeCutover}
	if body.CutoverWithinSeconds != nil && *body.CutoverWithinSeconds <= 0 {
		api.WriteProblem(w, api.ErrValidation("cutover_within_seconds must be positive"))
		return
	}
	req.CutoverWithinSeconds = body.CutoverWithinSeconds
	if req.Verify || req.VerifyBeforeCutover {
		if problem := s.requireRollbackHealth(app, &req); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	preview, verified, problem := s.inspectRollbackUndo(r, app, source, req)
	if problem != nil {
		if execute || problem.Status >= 500 {
			api.WriteProblem(w, problem)
			return
		}
		preview.BlockerCode, preview.Blocker = problem.Code, problem.Detail
		if preview.Blocker == "" {
			preview.Blocker = problem.Title
		}
	}
	if !execute {
		writeJSON(w, http.StatusOK, preview)
		return
	}

	ctx = state.WithAppRollbackUndo(ctx, source, verified)
	op, prepared, problem := s.prepareCheckedRollback(ctx, acct, app, req)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	s.notifyCheckedRollbackPreparation(ctx, app, op, prepared)
	s.warnRollbackCrons(ctx, w, app, prepared)
	if s.audit != nil {
		s.audit.Emit(ctx, "app.rollback.undo_requested", &acct.ID, map[string]any{"app_id": app.ID, "operation_id": op.ID, "undo_of": source.ID, "original_audit_id": source.AuditID, "requested_by": releaseApprovalActorLabel(r, acct)})
	}
	writeJSON(w, http.StatusAccepted, op)
}

func (s *server) inspectRollbackUndo(r *http.Request, app state.App, source api.RollbackOperation, req api.RollbackRequest) (api.AppRollbackUndoPreview, []state.ProjectRollbackProtectionArtifact, *api.Problem) {
	p := api.AppRollbackUndoPreview{OperationID: source.ID, AppID: app.ID, AuditID: source.AuditID, CurrentDeploymentID: source.TargetDeploymentID, TargetDeploymentID: source.CurrentDeploymentID, UndoUntil: source.UndoUntil, UndoOperationID: source.UndoOperationID}
	if source.UndoOperationID != "" {
		return p, nil, rollbackUndoConflict("An undo was already accepted. Inspect operation " + source.UndoOperationID + ".")
	}
	if source.UndoUntil == nil || source.Status != "complete" || source.AuditID == "" {
		return p, nil, rollbackUndoConflict("This operation has no committed, protected app rollback to undo.")
	}
	if !time.Now().Before(*source.UndoUntil) {
		return p, nil, rollbackUndoConflict("The undo window expired. Review a new checked rollback.")
	}
	ctx := r.Context()
	current, err := s.store.DeploymentByID(ctx, p.CurrentDeploymentID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return p, nil, api.ErrCapacity("could not read rollback revision")
	}
	if !state.AppRollbackUndoCurrent(source, current, time.Now()) {
		return p, nil, rollbackUndoConflict("Production changed after this rollback. Review a new checked rollback.")
	}
	p.CurrentRevision = current.Revision
	live, err := s.soleProductionDeployment(ctx, app.ID)
	if err != nil {
		return p, nil, api.ErrCapacity("could not read production traffic")
	}
	if live != current.ID {
		return p, nil, rollbackUndoConflict("The original rollback must still serve all production traffic.")
	}
	t, err := s.store.(state.AppRollbackTargetStore).AppRollbackUndoTarget(ctx, app.AccountID, app.ID, p.TargetDeploymentID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return p, nil, api.ErrCapacity("could not read rollback undo protection")
	}
	p.TargetRevision = t.Revision
	if t.UndoUntil == nil || t.UndoUntil.Before(*source.UndoUntil) {
		return p, nil, rollbackUndoConflict("The displaced revision no longer has its undo protection.")
	}
	verified, problem := s.inspectAppRollbackTarget(r, app, req, &t)
	p.LayerBytes, p.Warnings = t.LayerBytes, t.Warnings
	if problem != nil {
		return p, nil, problem
	}
	p.Ready = true
	return p, verified, nil
}
