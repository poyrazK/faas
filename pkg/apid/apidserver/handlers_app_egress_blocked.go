package apidserver

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/egressblocked"
	"github.com/onebox-faas/faas/pkg/state"
)

// getAppBlockedEgress is GET /v1/apps/{slug}/egress/blocked: the
// destinations the app's instances tried to reach and the egress policy
// blocked, with the reason and the setting that would allow each.
func (s *server) getAppBlockedEgress(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	win, prob := egressblocked.ParseQuery(r.URL.Query(), timeNow().UTC())
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	logStore, ok := s.store.(state.EgressFlowLogStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("blocked connection history is not available"))
		return
	}
	blocked := true
	rows, err := logStore.ListEgressFlows(r.Context(), state.EgressFlowFilter{
		AccountID: app.AccountID, AppID: app.ID, Blocked: &blocked,
		From: win.Since, To: win.Until, Limit: api.EgressFlowLogPageMax,
	})
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read blocked connection history"))
		return
	}
	writeJSON(w, http.StatusOK, egressblocked.Build(egressblocked.Input{
		Settings: egressblocked.Settings{Slug: app.Slug, Allowlist: app.EgressAllowlist, Ports: app.EgressPorts,
			ExtraPortsMax: acct.Plan.EgressExtraPortsMax()},
		Rows: rows, Since: win.Since, Until: win.Until, RowLimit: api.EgressFlowLogPageMax, Limit: win.Limit,
	}))
}
