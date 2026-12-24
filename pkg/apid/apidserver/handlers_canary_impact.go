package apidserver

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

type canaryImpactReader interface {
	ReadCanaryImpact(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, int) (api.CanaryImpactResponse, error)
}

func (s *server) getCanaryImpact(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !api.MustLimitsFor(acct.Plan).DebugTelemetryEnabled {
		api.WriteProblem(w, api.ErrPlanFeatureGated("analytics", acct.Plan))
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	candidate, err := uuid.Parse(r.PathValue("deployment"))
	if err != nil || candidate == uuid.Nil {
		api.WriteProblem(w, api.ErrValidation("deployment must be a nonzero UUID"))
		return
	}
	budget, err := parseExecutionBudget(r)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	reader, ok := optional.As[canaryImpactReader](s.store)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("canary impact is unavailable"))
		return
	}
	appID, errApp := uuid.Parse(app.ID)
	accountID, errAccount := uuid.Parse(app.AccountID)
	if errApp != nil || errAccount != nil {
		api.WriteProblem(w, api.ErrCapacity("canary impact app scope is unavailable"))
		return
	}
	out, err := reader.ReadCanaryImpact(r.Context(), accountID, appID, candidate, budget)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "app or deployment")
			return
		}
		s.log.Warn("canary impact read failed", "app_id", app.ID, "err", err)
		api.WriteProblem(w, routeAnalyticsProblem(err, "canary impact"))
		return
	}
	writeJSON(w, http.StatusOK, out)
}
