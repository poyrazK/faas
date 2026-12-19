package apidserver

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// appDeploymentCursorLister is implemented by both production stores. It is
// deliberately kept outside state.Store so adding this public read does not
// widen the large internal store interface for unrelated fakes.
type appDeploymentCursorLister interface {
	ListDeploymentsForAppBefore(ctx context.Context, appID string, before time.Time, limit int) ([]state.Deployment, error)
}

// listAppDeployments serves GET /v1/apps/{slug}/deployments. The app is
// resolved before touching deployment rows, preserving the IDOR-safe 404
// contract. Both history endpoints use the same exclusive boundary.
func (s *server) listAppDeployments(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}

	// Parse strictly so a malformed or repeated filter cannot silently
	// become an unfiltered history request.
	query, err := url.ParseQuery(r.URL.RawQuery)
	badFilter := func(detail string) {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad deployment filter", detail))
	}
	if err != nil {
		badFilter("invalid query encoding")
		return
	}
	for _, name := range []string{"commit_sha", "status", "environment", "since", "until"} {
		if query.Has(name) && (len(query[name]) != 1 || query.Get(name) == "") {
			badFilter("provide one nonempty " + name)
			return
		}
	}
	filter, err := api.NewDeploymentHistoryFilter(query.Get("commit_sha"), query.Get("status"), query.Get("environment"), query.Get("since"), query.Get("until"))
	if err != nil {
		badFilter(err.Error())
		return
	}
	limit := 50
	if raw := query.Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			if n > 200 {
				n = 200
			}
			limit = n
		}
	}

	history, snapshot, ok := s.deploymentHistory(w, r, acct.ID, app.ID, filter.Binding())
	if !ok {
		return
	}
	keyset := history != nil
	before, err := api.ParseDeploymentCursor(query.Get("before"))
	if err != nil || (before.ID != "" && !keyset) {
		badDeploymentCursor(w)
		return
	}

	var rows []state.Deployment
	var more bool
	var legacyBoundary *state.Deployment
	// The internal reader keeps cleared deployments; public history omits
	// them. Page on the unfiltered rows so a full page whose last rows were
	// cleared still continues.
	legacyPage := func(ctx context.Context) ([]state.Deployment, error) {
		rows, err := s.listDeploymentsForAppBefore(ctx, app.ID, before.CreatedAt, limit)
		if len(rows) == limit && limit > 0 {
			last := rows[len(rows)-1]
			legacyBoundary = &last
		}
		return slices.DeleteFunc(rows, func(d state.Deployment) bool { return d.DeletedAt != nil }), err
	}
	switch {
	case filter != (api.DeploymentHistoryFilter{}):
		// Look ahead by one match so even a full final page can terminate.
		if reader, ok := history.(state.FilteredDeploymentHistoryStore); ok {
			rows, err = reader.ListFilteredAppDeploymentPage(r.Context(), app.ID, filter, before, limit+1)
		} else if reader, ok := history.(state.DeploymentCommitHistoryStore); ok && !filter.RequiresConfirmation() {
			rows, err = reader.ListAppDeploymentCommitPage(r.Context(), app.ID, filter.CommitSHA, before, limit+1)
		} else if history == nil && !filter.RequiresConfirmation() {
			// An old store adapter ignores commit_sha, as servers did before
			// filtering. Serve the unfiltered page without filters_applied;
			// clients check each commit themselves.
			rows, err = legacyPage(r.Context())
			break
		} else {
			api.WriteProblem(w, api.ErrCapacity("deployment filtering is unavailable"))
			return
		}
		if len(rows) > limit {
			more = true
			rows = rows[:limit]
		}
	case keyset:
		rows, err = history.ListAppDeploymentPage(r.Context(), app.ID, before, limit)
	default:
		rows, err = legacyPage(r.Context())
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list app deployments"))
		return
	}
	resp := api.DeploymentListResponse{Snapshot: snapshot, Items: s.deploymentResponses(r.Context(), rows, func(state.Deployment) state.App { return app })}
	resp.FiltersApplied = filter.RequiresConfirmation()
	if filter.HasRange() {
		// Preserve the precision used for matching so clients can independently
		// verify deployments on either side of a sub-second boundary.
		for i := range rows {
			resp.Items[i].CreatedAt = rows[i].CreatedAt.UTC().Format(time.RFC3339Nano)
		}
	}
	if before.CreatedAt.IsZero() && app.ProjectID != "" && query.Get("include_production_graph") == "true" {
		resolver, ok := s.store.(interface {
			ReadProductionGraphDeployments(context.Context, state.App) (string, string, error)
		})
		if !ok {
			api.WriteProblem(w, api.ErrCapacity("could not resolve the active Production release graph"))
			return
		}
		deploymentID, candidateID, err := resolver.ReadProductionGraphDeployments(r.Context(), app)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not resolve the active Production release graph"))
			return
		}
		resp.ProductionGraphDeploymentID = deploymentID
		resp.ProductionGraphCandidateDeploymentID = candidateID
	}
	switch {
	case legacyBoundary != nil:
		setDeploymentBoundary(&resp, *legacyBoundary, keyset)
	case more || (filter == (api.DeploymentHistoryFilter{}) && len(rows) == limit):
		setDeploymentBoundary(&resp, rows[len(rows)-1], keyset)
	}
	writeJSON(w, http.StatusOK, resp)
}

func badDeploymentCursor(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
		"Bad cursor", "expected next_cursor or an RFC3339 timestamp"))
}

func setDeploymentBoundary(resp *api.DeploymentListResponse, last state.Deployment, keyset bool) {
	resp.NextBefore = last.CreatedAt.UTC().Format(time.RFC3339Nano)
	if keyset {
		resp.NextCursor = api.DeploymentCursor(last.CreatedAt, last.ID)
	}
}

func (s *server) listDeploymentsForAppBefore(ctx context.Context, appID string, before time.Time, limit int) ([]state.Deployment, error) {
	if lister, ok := s.store.(appDeploymentCursorLister); ok {
		return lister.ListDeploymentsForAppBefore(ctx, appID, before, limit)
	}

	// Compatibility fallback for narrow test stores that predate this
	// optional method. Production PgStore and MemStore both take the indexed
	// path above; this branch keeps older embedders source-compatible.
	rows, err := s.store.ListDeploymentsForApp(ctx, appID, 0, 0)
	if err != nil {
		return nil, err
	}
	filtered := rows[:0]
	for _, d := range rows {
		if before.IsZero() || d.CreatedAt.Before(before) {
			filtered = append(filtered, d)
		}
	}
	if limit > 0 && len(filtered) > limit {
		filtered = filtered[:limit]
	}
	return filtered, nil
}
