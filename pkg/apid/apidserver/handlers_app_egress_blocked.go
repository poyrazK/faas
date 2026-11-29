package apidserver

import (
	"net/http"
	"net/netip"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/egressblocked"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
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
	store, ok := s.store.(state.AppBlockedEgressStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("blocked connection history is not available"))
		return
	}
	rows, err := store.SummarizeAppBlockedEgress(r.Context(), sqlc.SummarizeAppBlockedEgressParams{
		AccountID: app.AccountID, AppID: app.ID, RowLimit: int32(win.Limit),
		Since: pgtype.Timestamptz{Time: win.Since, Valid: true}, Until: pgtype.Timestamptz{Time: win.Until, Valid: true},
	})
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read blocked connection history"))
		return
	}
	in := egressblocked.Input{
		Settings: egressblocked.Settings{Slug: app.Slug, Allowlist: app.EgressAllowlist, Ports: app.EgressPorts,
			ExtraPortsMax: acct.Plan.EgressExtraPortsMax(), UpgradeRaisesPorts: acct.Plan.EgressExtraPortsUpgradeHelps()},
		Since: win.Since, Until: win.Until, Groups: make([]egressblocked.Group, 0, len(rows)),
	}
	for _, row := range rows {
		ip, err := netip.ParseAddr(row.RemoteIp)
		if err != nil {
			continue
		}
		in.Total = int(row.TotalDestinations)
		in.Groups = append(in.Groups, egressblocked.Group{IP: ip, Port: int(row.RemotePort), Protocol: row.Protocol,
			Attempts: int(row.Attempts), FirstSeen: row.FirstSeen.Time.UTC(), LastSeen: row.LastSeen.Time.UTC()})
	}
	writeJSON(w, http.StatusOK, egressblocked.Build(in))
}
