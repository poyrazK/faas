package apidserver

import (
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) getReleaseEventRoutingImpact(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	d, app, ok := s.loadCanaryDeployment(w, r, acct)
	if !ok {
		return
	}
	if problem := s.authorizeNamedApp(r, acct, app); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	incident, err := uuid.Parse(r.PathValue("incident_id"))
	store, supported := s.store.(state.ReleaseEventRoutingImpactStore)
	if err != nil || !supported {
		s.notFound(w, "no such routing incident")
		return
	}
	report, err := store.ReadReleaseEventRoutingImpact(r.Context(), app.AccountID, app.ID, d.ID, incident.String())
	switch {
	case errors.Is(err, state.ErrNotFound):
		s.notFound(w, "no such routing incident")
	case err != nil:
		writeCustomerInternalProblem(w, r, s.log, "read release event routing impact",
			"Gregale could not read the delivery impact report.", "Retry in a moment.", err)
	default:
		writeJSON(w, http.StatusOK, report)
	}
}
