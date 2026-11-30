package apidserver

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routemonitor"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type workspaceRouteRegressionsReader interface {
	ListWorkspaceRouteRegressions(context.Context, sqlc.ListWorkspaceRouteRegressionsParams) ([]sqlc.ListWorkspaceRouteRegressionsRow, error)
}

func (s *server) getWorkspaceRouteRegressions(w http.ResponseWriter, r *http.Request, acct state.Account) {
	org, prob := s.slowRoutesOrganization(r, acct)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if !api.MustLimitsFor(org.Plan).DebugTelemetryEnabled {
		api.WriteProblem(w, api.ErrPlanFeatureGated("analytics", org.Plan))
		return
	}
	view := r.URL.Query().Get("view")
	if view != "" && view != "open" && view != "history" {
		api.WriteProblem(w, api.ErrValidation("view must be open or history"))
		return
	}
	apps, prob := s.slowRoutesApps(r, acct, org)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if view == "history" {
		s.getWorkspaceRouteRegressionHistory(w, r, apps)
		return
	}
	out := api.WorkspaceRouteRegressionsResponse{Findings: []api.WorkspaceRouteRegression{}}
	reader, ok := s.store.(workspaceRouteRegressionsReader)
	if !ok || len(apps) == 0 {
		writeJSON(w, http.StatusOK, out)
		return
	}
	appIDs, accountIDs, slugs := slowRoutesScope(apps)
	rows, err := reader.ListWorkspaceRouteRegressions(r.Context(), sqlc.ListWorkspaceRouteRegressionsParams{
		AppIds: appIDs, AccountIds: accountIDs,
		Since: state.NewPgtypeTime(routemonitor.RegressionWindowEnd(time.Now()).Add(-routemonitor.RegressionWindow)),
	})
	if err != nil {
		s.log.Warn("workspace route regressions read failed")
		api.WriteProblem(w, routeAnalyticsProblem(err, "workspace route regressions"))
		return
	}
	for _, row := range rows {
		slug, visible := slugs[row.AppID]
		if !visible {
			continue
		}
		var incident api.RouteMonitorRegressionIncident
		if err := json.Unmarshal(row.Incident, &incident); err != nil {
			s.log.Warn("workspace route regression decode failed")
			api.WriteProblem(w, routeAnalyticsProblem(err, "workspace route regressions"))
			return
		}
		if len(out.Findings) == api.WorkspaceRouteRegressionsLimit {
			out.More = true
			break
		}
		out.Findings = append(out.Findings, api.WorkspaceRouteRegression{
			App: slug, DeploymentID: row.DeploymentID, Incident: incident,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

type workspaceRouteRegressionHistoryReader interface {
	ListWorkspaceRouteRegressionHistory(context.Context, sqlc.ListWorkspaceRouteRegressionHistoryParams) ([]sqlc.ListWorkspaceRouteRegressionHistoryRow, error)
}

func (s *server) getWorkspaceRouteRegressionHistory(w http.ResponseWriter, r *http.Request, apps []state.App) {
	query := r.URL.Query()
	app := strings.ToLower(strings.TrimSpace(query.Get("app")))
	route := strings.TrimSpace(query.Get("route"))
	release := strings.ToLower(strings.TrimSpace(query.Get("release")))
	outcome := query.Get("outcome")
	var affectedRelease string
	if value := query.Get("affected_release"); value != "" {
		id, err := uuid.Parse(value)
		if err != nil {
			api.WriteProblem(w, api.ErrValidation("affected_release must be a UUID"))
			return
		}
		affectedRelease = id.String()
	}
	if len(app) > 128 || len(route) > 256 || len(release) > 36 ||
		strings.IndexFunc(release, func(r rune) bool { return !strings.ContainsRune("0123456789abcdef-", r) }) >= 0 {
		api.WriteProblem(w, api.ErrValidation("invalid app, route, or release filter"))
		return
	}
	switch outcome {
	case "", "open", "waiting", "still_regressed", "recovered", "inconclusive", "superseded":
	default:
		api.WriteProblem(w, api.ErrValidation("invalid regression outcome filter"))
		return
	}
	var offset int32
	if value := query.Get("offset"); value != "" {
		n, err := strconv.ParseUint(value, 10, 32)
		if err != nil || n > api.WorkspaceRouteRegressionHistoryMaxOffset {
			api.WriteProblem(w, api.ErrValidation("invalid regression history offset"))
			return
		}
		offset = int32(n)
	}
	if app != "" {
		apps = slices.DeleteFunc(apps, func(item state.App) bool {
			return !strings.Contains(strings.ToLower(item.Slug), app)
		})
	}
	out := api.WorkspaceRouteRegressionsResponse{Findings: []api.WorkspaceRouteRegression{}}
	reader, ok := s.store.(workspaceRouteRegressionHistoryReader)
	if !ok || len(apps) == 0 {
		writeJSON(w, http.StatusOK, out)
		return
	}
	appIDs, accountIDs, slugs := slowRoutesScope(apps)
	rows, err := reader.ListWorkspaceRouteRegressionHistory(r.Context(), sqlc.ListWorkspaceRouteRegressionHistoryParams{
		AppIds: appIDs, AccountIds: accountIDs, RouteSearch: route, ReleasePrefix: release, AffectedRelease: affectedRelease, OutcomeFilter: outcome, RowOffset: offset,
	})
	if err != nil {
		s.log.Warn("workspace route regression history read failed")
		api.WriteProblem(w, routeAnalyticsProblem(err, "workspace route regression history"))
		return
	}
	for _, row := range rows {
		slug, visible := slugs[row.AppID]
		if !visible {
			continue
		}
		if len(out.Findings) == api.WorkspaceRouteRegressionsLimit {
			out.More = int(offset)+api.WorkspaceRouteRegressionsLimit <= api.WorkspaceRouteRegressionHistoryMaxOffset
			break
		}
		item := api.WorkspaceRouteRegression{
			App: slug, DeploymentID: row.DeploymentID, Outcome: row.Outcome, UpdatedAt: &row.SavedAt.Time,
		}
		if err := json.Unmarshal(row.Incident, &item.Incident); err != nil {
			s.log.Warn("workspace route regression history incident decode failed")
			api.WriteProblem(w, routeAnalyticsProblem(err, "workspace route regression history"))
			return
		}
		if len(row.Rollback) > 0 {
			if err := json.Unmarshal(row.Rollback, &item.Rollback); err != nil {
				s.log.Warn("workspace route regression history rollback decode failed")
				api.WriteProblem(w, routeAnalyticsProblem(err, "workspace route regression history"))
				return
			}
		}
		if len(row.CustomerImpact) > 0 {
			if err := json.Unmarshal(row.CustomerImpact, &item.CustomerImpact); err != nil {
				s.log.Warn("workspace route regression customer summary decode failed")
				api.WriteProblem(w, routeAnalyticsProblem(err, "workspace route regression history"))
				return
			}
		}
		out.Findings = append(out.Findings, item)
	}
	writeJSON(w, http.StatusOK, out)
}
