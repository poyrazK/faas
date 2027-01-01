// adr: 20261225200000 — release report.
package apidserver

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/releasereport"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

// getReleaseReport serves GET /v1/release-report[?app=][&days=].
func (s *server) getReleaseReport(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	days, err := releaseReportDays(r.URL.Query().Get("days"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	slug := r.URL.Query().Get("app")
	apps, ok := s.releaseReportApps(w, r, acct, slug)
	if !ok {
		return
	}
	store, ok := optional.As[state.ReleaseReportStore](s.store)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("the release report is unavailable"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.ReleaseReportQueryTimeoutSecs*time.Second)
	defer cancel()
	until := time.Now().UTC()
	outcomes, err := store.ReleaseOutcomes(ctx, state.ReleaseOutcomeQuery{AppIDs: apps,
		From: until.AddDate(0, 0, -2*days), Until: until, Limit: api.ReleaseReportMaxReleases + 1})
	if err != nil {
		logCustomerFailure(s.log, "read release report", err)
		api.WriteProblem(w, api.ErrInternal("Gregale could not read this account's releases.").WithHint("Retry in a moment."))
		return
	}
	truncated := len(outcomes) > api.ReleaseReportMaxReleases
	report := releasereport.Build(slug, outcomes[:min(len(outcomes), api.ReleaseReportMaxReleases)], until, days)
	report.Truncated = truncated
	writeJSON(w, http.StatusOK, report)
}

// releaseReportApps is the named app, or every app of the account the caller
// may see: a company app stays under its creator's account after the creator
// left, and a key can be limited to one app or project.
func (s *server) releaseReportApps(w http.ResponseWriter, r *http.Request, acct state.Account, slug string) ([]string, bool) {
	if slug != "" {
		app, ok := s.loadApp(w, r, acct, slug)
		return []string{app.ID}, ok
	}
	apps, err := s.store.ListApps(r.Context(), acct.ID)
	if err == nil {
		apps, _, err = s.visibleAccountApps(r, acct, apps)
	}
	if err != nil {
		logCustomerFailure(s.log, "list release report apps", err)
		api.WriteProblem(w, api.ErrInternal("Gregale could not read this account's apps.").WithHint("Retry in a moment."))
		return nil, false
	}
	ids := make([]string, 0, len(apps))
	for _, app := range apps {
		ids = append(ids, app.ID)
	}
	return ids, true
}

func releaseReportDays(raw string) (int, error) {
	if raw == "" {
		return api.ReleaseReportDaysDefault, nil
	}
	days, err := strconv.Atoi(raw)
	if err != nil || days < 1 || days > api.ReleaseReportDaysMax {
		return 0, fmt.Errorf("days must be a whole number from 1 to %d", api.ReleaseReportDaysMax)
	}
	return days, nil
}
