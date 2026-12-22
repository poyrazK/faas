package apidserver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/unfinished"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/state"
)

// unfinishedReleaseScan bounds how many of the account's newest deployments
// one read inspects for releases that have not gone live.
const unfinishedReleaseScan = 200

// listUnfinished serves GET /v1/unfinished (ADR-20261219224215). It reads
// only what each flow's own read route reads: it never wakes an app, probes
// a deployment or contacts GitHub.
func (s *server) listUnfinished(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	items, problem := s.unfinishedFirstGitPreviews(r, acct)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	now := time.Now()
	releases, apps, truncated, problem := s.unfinishedReleases(r, acct, now)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	waiting, waitingTruncated, problem := s.unfinishedWaiting(r, acct, apps, releases, now)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	items = append(append(items, releases...), waiting...)
	out := unfinished.Assemble(items, api.UnfinishedLimit)
	out.Truncated = out.Truncated || truncated || waitingTruncated
	writeJSON(w, http.StatusOK, out)
}

// First Git previews are listed only to a caller the first preview routes
// would serve, so the list never shows a step the caller cannot take.
func (s *server) unfinishedFirstGitPreviews(r *http.Request, acct state.Account) ([]api.UnfinishedItem, *api.Problem) {
	if _, ok := s.store.(state.FirstGitReviewStore); !ok || len(hostHMACKeyBytes()) == 0 || !s.firstGitPreviewCaller(r, acct) {
		return nil, nil
	}
	rows, problem := s.firstGitPreviewRows(r, acct)
	if problem != nil {
		return nil, problem
	}
	var items []api.UnfinishedItem
	for _, row := range rows {
		if s.firstGitActivationSettled(r.Context(), row.receipt) {
			continue
		}
		if row.receipt.DeploymentID == "" {
			// Discovery derives actions only for accepted deployments; a
			// review not yet applied takes the same actions status returns.
			row.receipt.NextActions = firstGitActions(row.receipt)
		}
		if item, ok := unfinished.FirstGitPreview(row.receipt, row.updated); ok {
			items = append(items, item)
		}
	}
	return items, nil
}

// firstGitPreviewCaller runs the first preview routes' own checks against a
// discarded response, so the two can never drift apart.
func (s *server) firstGitPreviewCaller(r *http.Request, acct state.Account) bool {
	allowed := false
	probe := s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.requireFirstGitPreviewAccount(
		func(http.ResponseWriter, *http.Request, state.Account) { allowed = true })))
	probe(httptest.NewRecorder(), r, acct)
	return allowed
}

// Recovery offers resume_activation for any recorded activation and
// resume_stage for any recorded stage. Only a pending activation, or a stage
// still live at 0% and never promoted, is unfinished.
func (s *server) firstGitActivationSettled(ctx context.Context, row api.FirstGitPreview) bool {
	if len(row.NextActions) == 0 {
		return false
	}
	step := row.NextActions[0]
	if step.ID != "resume_activation" && step.ID != "resume_stage" {
		return false
	}
	dep, err := s.store.DeploymentByID(ctx, step.DeploymentID)
	if errors.Is(err, state.ErrNotFound) {
		return true
	}
	if err != nil {
		return false
	}
	if step.ID == "resume_stage" {
		staged := dep.DeletedAt == nil && dep.PromotedAt == nil && dep.ServingEndedAt == nil &&
			!dep.Status.IsTerminal() && (dep.Status != state.DeployLive || dep.TrafficPercentExplicit && dep.TrafficPercent == 0)
		return !staged
	}
	a, err := dep.FirstGitActivation()
	return err == nil && a.Status != "" && a.Status != api.FirstGitActivationPending
}

// unfinishedReleases also returns the caller's visible apps, which the
// waiting kinds are read for.
func (s *server) unfinishedReleases(r *http.Request, acct state.Account, now time.Time) ([]api.UnfinishedItem, []state.App, bool, *api.Problem) {
	ctx := r.Context()
	actor := actorAccount(r, acct)
	// Visibility is checked after reading history too, as GET
	// /v1/deployments does.
	apps, err := s.store.ListApps(ctx, acct.ID)
	if err == nil {
		apps, err = appaccess.VisibleApps(r, s.store, actor, apps)
	}
	if err != nil {
		return nil, nil, false, api.ErrCapacity("could not authorize deployment inventory")
	}
	history, _ := s.store.(state.DeploymentHistoryStore)
	rows, _, err := appaccess.VisibleDeploymentPage(ctx, s.store, actor, acct.ID, history, cursor.Key{}, unfinishedReleaseScan)
	if errors.Is(err, appaccess.ErrDeploymentScanLimit) {
		return nil, apps, true, nil
	}
	if err != nil {
		return nil, nil, false, api.ErrCapacity("could not list deployments")
	}
	if len(rows) == 0 {
		return nil, apps, false, nil
	}
	slugs := make(map[string]string, len(apps))
	for _, a := range apps {
		slugs[a.ID] = a.Slug
	}
	// The newest release serving each app's default scope: an older stage
	// or split behind it is history.
	serving := map[string]time.Time{}
	for _, d := range rows {
		if d.Status == state.DeployLive && d.DeletedAt == nil && d.ServingEndedAt == nil &&
			(d.Scope == "" || d.Scope == api.DefaultEnvScope) && (!d.TrafficPercentExplicit || d.TrafficPercent == 100) &&
			d.CreatedAt.After(serving[d.AppID]) {
			serving[d.AppID] = d.CreatedAt
		}
	}
	var items []api.UnfinishedItem
	for _, d := range rows {
		slug, visible := slugs[d.AppID]
		if !visible {
			continue
		}
		if item, ok := unfinished.Release(d, slug, now); ok && !unfinished.SupersededStage(item, d, serving[d.AppID]) {
			items = append(items, item)
		}
	}
	// Rows past the scan are older than the newest unfinishedReleaseScan
	// deployments; a release that old is not one anybody is waiting for.
	return items, apps, false, nil
}
