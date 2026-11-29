package apidserver

import (
	"context"
	"net/http"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type routeRegressionEvidenceReader interface {
	GetRouteRegressionEvidence(context.Context, string, string, string) (api.RouteRegressionEvidence, error)
}

func (s *server) getRouteRegressionEvidence(w http.ResponseWriter, r *http.Request, account state.Account) {
	id, err := uuid.Parse(r.PathValue("incident"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("incident must be a UUID"))
		return
	}
	app, _, ok := s.routeMonitorTarget(w, r, account)
	if !ok {
		return
	}
	details, err := routeMonitorCustomerDetails(r)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	reader, ok := s.store.(routeRegressionEvidenceReader)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("saved regression evidence is unavailable"))
		return
	}
	evidence, err := reader.GetRouteRegressionEvidence(r.Context(), app.AccountID, app.ID, id.String())
	if err != nil {
		s.routeMonitorError(w, err, account)
		return
	}
	if !details && evidence.CustomerImpact != nil {
		impact := *evidence.CustomerImpact
		impact.Customers = nil
		evidence.CustomerImpact = &impact
	}
	writeJSON(w, http.StatusOK, evidence)
}
