package apidserver

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) verifyRegressionRollback(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	mode := app.Manifest.ExecutionMode
	if app.PreviewOfSlug != "" || api.NormalizeAppVisibility(app.Visibility) != api.AppVisibilityPublic ||
		!app.AcceptsRequestInvocations() || (mode != "" && mode != api.ExecutionModeRequest) ||
		app.AppProtocol == api.AppProtocolGRPC {
		api.WriteProblem(w, api.ErrValidation("regression rollback verification requires a public HTTP request app"))
		return
	}
	if _, problem := s.regressionIncidentLimits(r, acct, app); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	id, err := uuid.Parse(r.PathValue("operation"))
	if err != nil || id == uuid.Nil {
		api.WriteProblem(w, api.ErrValidation("operation must be a rollback UUID"))
		return
	}
	var request api.RegressionRollbackVerificationRequest
	if !httpkit.DecodeJSONLimit(w, r, &request, 1024) {
		return
	}
	key, valid := api.RegressionIncidentKey(request.IncidentID)
	if !valid {
		api.WriteProblem(w, api.ErrValidation("incident_id must be a production regression incident ID"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	row, problem := s.loadRegressionIncident(ctx, key)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if uuidFromPg(row.AppID) != app.ID {
		api.WriteProblem(w, api.ErrIncidentNotFound())
		return
	}
	regression, problem := regressionIncidentEvidence(row)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	path := regression.RollbackPath()
	if path == "" {
		api.WriteProblem(w, api.ErrValidation("rollback from an incident requires a literal GET route"))
		return
	}
	store, ok := s.store.(state.CheckedRollbackStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("checked rollback store is unavailable"))
		return
	}
	op, err := store.GetCheckedRollback(ctx, acct.ID, app.ID, id.String())
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "no such checked rollback")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the rollback receipt"))
		return
	}
	rollback := api.RollbackRequest{TargetDeploymentID: &op.TargetDeploymentID, ExpectedCurrentDeploymentID: &op.CurrentDeploymentID, Reason: op.Reason}
	attempt := api.RegressionRollbackAttemptID(request.IncidentID, app.ID, rollback)
	if op.ID != id.String() || op.AppID != app.ID || op.Scope != api.DefaultEnvScope || op.ProjectRollbackID != "" ||
		op.Service || op.Trigger != "" || op.Status != "complete" || op.CompletedAt == nil || op.AuditID == "" ||
		op.CreatedAt.Before(row.DetectedAt.Time) || !regression.MatchesRollbackPair(op.CurrentDeploymentID, op.TargetDeploymentID) ||
		id != uuid.MustParse(attempt) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeReleaseReviewChanged,
			"Rollback verification unavailable", "The incident must match a completed checked rollback with a committed routing receipt."))
		return
	}
	proof := s.observeProductionPath(ctx, app, op.TargetDeploymentID, path)
	if proof.Status == api.PromotionServingVerified && (proof.ProductionVerificationPath() != path || proof.CheckedAt.Before(*op.CompletedAt)) {
		proof.Status = api.PromotionServingUnavailable
	}
	writeJSON(w, http.StatusOK, proof)
}
