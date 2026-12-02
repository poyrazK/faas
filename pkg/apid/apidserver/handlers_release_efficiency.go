package apidserver

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type releaseEfficiencyReader interface {
	ReadReleaseEfficiency(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, time.Duration) (api.ReleaseEfficiencyResponse, error)
}

func (s *server) getReleaseEfficiency(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	limits := api.MustLimitsFor(acct.Plan)
	if !limits.DebugTelemetryEnabled {
		api.WriteProblem(w, api.ErrPlanFeatureGated("analytics", acct.Plan))
		return
	}
	deploymentID, err := uuid.Parse(r.PathValue("id"))
	if err != nil || deploymentID == uuid.Nil {
		api.WriteProblem(w, api.ErrValidation("deployment must be a nonzero UUID"))
		return
	}
	accountID, accountErr := uuid.Parse(app.AccountID)
	appID, appErr := uuid.Parse(app.ID)
	reader, ok := s.store.(releaseEfficiencyReader)
	if !ok || accountErr != nil || appErr != nil {
		api.WriteProblem(w, api.ErrCapacity("release efficiency comparison"))
		return
	}
	out, err := reader.ReadReleaseEfficiency(r.Context(), accountID, appID, deploymentID, time.Duration(limits.DebugTelemetryRetentionDays)*24*time.Hour)
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "app or deployment")
		return
	}
	if err != nil {
		s.log.Warn("release efficiency read failed", "app_id", app.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("release efficiency comparison"))
		return
	}
	writeJSON(w, http.StatusOK, out)
}
