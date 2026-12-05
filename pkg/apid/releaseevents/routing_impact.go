package releaseevents

import (
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

func (h Handler) RoutingImpact(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	d, app, ok := h.LoadDeployment(w, r, acct)
	if !ok {
		return
	}
	if problem := h.AuthorizeApp(r, acct, app); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	incident, err := uuid.Parse(r.PathValue("incident_id"))
	store, supported := h.Store.(state.ReleaseEventRoutingImpactStore)
	if err != nil || !supported {
		httpkit.NotFound(w, "no such routing incident")
		return
	}
	report, err := store.ReadReleaseEventRoutingImpact(r.Context(), app.AccountID, app.ID, d.ID, incident.String())
	switch {
	case errors.Is(err, state.ErrNotFound):
		httpkit.NotFound(w, "no such routing incident")
	case err != nil:
		httpkit.WriteCustomerInternalProblem(w, r, h.Log, "read release event routing impact",
			"Gregale could not read the delivery impact report.", "Retry in a moment.", err)
	default:
		writeJSON(w, http.StatusOK, report)
	}
}
