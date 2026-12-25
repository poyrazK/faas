package apidserver

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/analyticsrollup"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type slowRoutesReader interface {
	RequestTelemetrySlowRoutes(context.Context, sqlc.RequestTelemetrySlowRoutesParams) ([]sqlc.RequestTelemetrySlowRoutesRow, error)
}

func (s *server) getSlowRoutes(w http.ResponseWriter, r *http.Request, acct state.Account) {
	org, prob := s.slowRoutesOrganization(r, acct)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	limits := api.MustLimitsFor(org.Plan)
	if !limits.DebugTelemetryEnabled {
		api.WriteProblem(w, api.ErrPlanFeatureGated("analytics", org.Plan))
		return
	}
	switch r.URL.Query().Get("view") {
	case "", "recent":
	case "regression_impact":
		s.getSlowRoutesRegressionImpact(w, r, acct, org)
		return
	default:
		api.WriteProblem(w, api.ErrValidation("view must be recent or regression_impact"))
		return
	}
	window, budget, err := parseRequestExecutionWindow(r, time.Now().UTC(), limits.DebugTelemetryRetentionDays, "6h")
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	apps, prob := s.slowRoutesApps(r, acct, org)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	out, err := s.readSlowRoutes(r.Context(), apps, window, budget)
	if err != nil {
		s.log.Warn("slow routes read failed", "err", err)
		api.WriteProblem(w, routeAnalyticsProblem(err, "slow routes"))
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) slowRoutesOrganization(r *http.Request, acct state.Account) (state.Org, *api.Problem) {
	ctx := r.Context()
	if member, ok := authz.MembershipFrom(r); ok && member != nil {
		if prob := authz.AuthorizeOrgAction(ctx, authz.OrgActionReadApp, s.audit); prob != nil {
			return state.Org{}, prob
		}
		org, err := s.store.OrgByID(ctx, member.OrgID)
		if err != nil {
			return state.Org{}, api.ErrCapacity("could not resolve analytics workspace")
		}
		if org.Personal {
			org.Plan = acct.Plan
		}
		return org, nil
	}
	if strings.TrimSpace(r.Header.Get("X-Active-Org")) != "" || strings.TrimSpace(r.URL.Query().Get("org")) != "" {
		return state.Org{}, api.ErrValidation("could not resolve the requested analytics workspace")
	}
	org, err := s.store.OrgByPersonalAccount(ctx, acct.ID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return state.Org{}, api.ErrCapacity("could not resolve personal workspace")
	}
	org.Personal, org.Plan = true, acct.Plan
	return org, nil
}

func (s *server) slowRoutesApps(r *http.Request, acct state.Account, org state.Org) ([]state.App, *api.Problem) {
	ctx := r.Context()
	var apps []state.App
	var err error
	if org.Personal {
		apps, err = s.store.ListApps(ctx, acct.ID)
		apps = slices.DeleteFunc(apps, func(app state.App) bool {
			return app.OrgID != "" && app.OrgID != org.ID
		})
	} else {
		lister, ok := s.store.(state.OrgAppLister)
		if !ok {
			return nil, api.ErrCapacity("workspace app inventory is unavailable")
		}
		apps, err = lister.ListAppsByOrg(ctx, org.ID)
	}
	if err != nil {
		return nil, api.ErrCapacity("could not list analytics apps")
	}

	if slug := r.URL.Query().Get("project"); slug != "" {
		projectID, prob := s.slowRoutesProjectID(ctx, acct, org, slug)
		if prob != nil {
			return nil, prob
		}
		apps = slices.DeleteFunc(apps, func(app state.App) bool { return app.ProjectID != projectID })
	}
	apps, err = appaccess.VisibleApps(r, s.store, actorAccount(r, acct), apps)
	if err != nil {
		return nil, api.ErrCapacity("could not authorize analytics apps")
	}
	return apps, nil
}

func (s *server) slowRoutesProjectID(ctx context.Context, acct state.Account, org state.Org, slug string) (string, *api.Problem) {
	if slug == "_standalone" {
		return "", nil
	}
	if len(slug) > 63 {
		return "", api.ErrValidation("project must be a project slug")
	}
	var project state.Project
	var err error
	if org.Personal {
		project, err = s.store.ProjectBySlug(ctx, acct.ID, slug)
	} else {
		project, err = s.store.ProjectByOrgSlug(ctx, org.ID, slug)
	}
	if errors.Is(err, state.ErrNotFound) {
		return "", projectNotFound(slug)
	}
	if err != nil {
		return "", api.ErrCapacity("could not resolve analytics project")
	}
	if project.OrgID != org.ID && (!org.Personal || project.OrgID != "") {
		return "", projectNotFound(slug)
	}
	return project.ID, nil
}

func (s *server) readSlowRoutes(ctx context.Context, apps []state.App, window requestAnalyticsWindow, budget int) (api.SlowRoutesResponse, error) {
	out := api.SlowRoutesResponse{
		From:             window.From.Format(time.RFC3339Nano),
		Until:            window.Until.Format(time.RFC3339Nano),
		WindowClamped:    window.WindowClamped,
		BudgetMS:         budget,
		IngestionPending: window.Until.After(window.AsOf.Add(-api.RequestAnalyticsSettleLag)),
		Routes:           []api.SlowRoute{},
	}
	if len(apps) == 0 {
		return out, nil
	}
	reader, ok := optional.As[slowRoutesReader](s.store)
	if !ok {
		return out, errors.New("retained request telemetry is unavailable")
	}
	appIDs, accountIDs, slugs := slowRoutesScope(apps)
	arg := sqlc.RequestTelemetrySlowRoutesParams{
		AppIds: appIDs, AccountIds: accountIDs,
		ReceivedFrom: state.NewPgtypeTime(window.From), ReceivedUntil: state.NewPgtypeTime(window.Until),
		BudgetMs: int32(budget),
	}
	rows, err := reader.RequestTelemetrySlowRoutes(ctx, arg)
	if err != nil {
		return out, err
	}
	for _, row := range rows {
		out.SampleTruncated = row.SampleTruncated
		out.MoreRoutes = row.MoreRoutes
		out.RepresentedRequests = row.RepresentedRequests
		if slug, ok := slugs[row.AppID]; ok {
			out.Routes = append(out.Routes, api.SlowRoute{
				App: slug, Route: row.Route, Method: row.Method,
				Requests: row.Requests, OverBudget: row.OverBudget,
				BreachRatePct:       requestErrorRatePct(row.Requests, row.OverBudget),
				OverBudgetAfterWake: row.OverBudgetAfterWake,
				OverBudgetUnknown:   row.OverBudgetUnknown, ObservedWakes: row.ObservedWakes,
			})
		}
	}
	return out, nil
}

type regressionImpactReader interface {
	RequestAnalyticsRegressionImpact(context.Context, sqlc.RequestAnalyticsRegressionImpactParams) ([]sqlc.RequestAnalyticsRegressionImpactRow, error)
}

func (s *server) getSlowRoutesRegressionImpact(w http.ResponseWriter, r *http.Request, acct state.Account, org state.Org) {
	query := r.URL.Query()
	if query.Has("since") || query.Has("until") {
		api.WriteProblem(w, api.ErrValidation("regression impact uses the latest two settled 24-hour windows"))
		return
	}
	budget, err := parseExecutionBudget(r)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	apps, prob := s.slowRoutesApps(r, acct, org)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	retention := time.Duration(api.MustLimitsFor(org.Plan).DebugTelemetryRetentionDays) * 24 * time.Hour
	_, until := analyticsrollup.ExecutionPathHistoryBounds(time.Now().UTC(), retention)
	previousFrom, currentFrom := analyticsrollup.ExecutionPathComparisonStarts(until)
	impact := &api.RegressionImpactResponse{
		PreviousFrom: previousFrom, CurrentFrom: currentFrom, Until: until,
		Routes: []api.RegressionImpactRoute{},
	}
	if len(apps) != 0 {
		if err := s.readSlowRoutesRegressionImpact(r.Context(), apps, budget, impact); err != nil {
			s.log.Warn("regression impact read failed", "err", err)
			api.WriteProblem(w, routeAnalyticsProblem(err, "regression impact"))
			return
		}
	}
	writeJSON(w, http.StatusOK, api.SlowRoutesResponse{
		From: previousFrom.Format(time.RFC3339), Until: until.Format(time.RFC3339),
		BudgetMS: budget, Routes: []api.SlowRoute{}, RegressionImpact: impact,
	})
}

func (s *server) readSlowRoutesRegressionImpact(ctx context.Context, apps []state.App, budget int, out *api.RegressionImpactResponse) error {
	reader, ok := optional.As[regressionImpactReader](s.store)
	if !ok {
		return errors.New("workspace rollups are unavailable")
	}
	known, ambiguous := analyticsrollup.ExecutionPathBudgetBuckets(budget)
	appIDs, accountIDs, slugs := slowRoutesScope(apps)
	arg := sqlc.RequestAnalyticsRegressionImpactParams{
		AppIds: appIDs, AccountIds: accountIDs,
		BudgetMs: int32(budget), KnownFrom: int32(known), AmbiguousBucket: int32(ambiguous),
		WindowFrom: state.NewPgtypeTime(out.PreviousFrom), CurrentFrom: state.NewPgtypeTime(out.CurrentFrom),
		WindowUntil: state.NewPgtypeTime(out.Until),
	}
	rows, err := reader.RequestAnalyticsRegressionImpact(ctx, arg)
	if err != nil {
		return err
	}
	for _, row := range rows {
		out.InsufficientBaselines = row.InsufficientBaselines
		out.IncompleteTelemetry = row.IncompleteTelemetry
		out.ComparedRoutes = row.ComparedRoutes
		out.MoreRoutes = row.MoreRoutes
		if slug, ok := slugs[row.AppID]; ok {
			out.Routes = append(out.Routes, api.RegressionImpactRoute{
				App: slug, Route: row.Route, Method: row.Method, Status: row.Status,
				Previous: api.ExecutionPathHistoryStats{
					Requests: row.PreviousRequests, OverBudgetMin: row.PreviousMin, OverBudgetMax: row.PreviousMax,
				},
				Current: api.ExecutionPathHistoryStats{
					Requests: row.CurrentRequests, OverBudgetMin: row.CurrentMin, OverBudgetMax: row.CurrentMax,
				},
			})
		}
	}
	return nil
}

func slowRoutesScope(apps []state.App) (appIDs, accountIDs []pgtype.UUID, slugs map[string]string) {
	appIDs = make([]pgtype.UUID, 0, len(apps))
	accountIDs = make([]pgtype.UUID, 0, len(apps))
	slugs = make(map[string]string, len(apps))
	for _, app := range apps {
		id := stringToPgUUID(app.ID)
		appIDs = append(appIDs, id)
		accountIDs = append(accountIDs, stringToPgUUID(app.AccountID))
		slugs[id.String()] = app.Slug
	}
	return appIDs, accountIDs, slugs
}
