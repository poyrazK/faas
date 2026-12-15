package apidserver

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

type projectEnvironmentBackupAlertLister interface {
	ListProjectEnvironmentBackupAlertCandidates(context.Context, state.ProjectEnvironmentBackupAlertQuery) ([]state.ProjectEnvironmentBackupAlertCandidate, error)
}

func (s *server) listProjectEnvironmentBackupAlerts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.canReadPromotionPostgres(r) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "PostgreSQL read access required", "Use postgres:read or admin and a role with PostgreSQL read access."))
		return
	}
	reader, ok := s.store.(projectEnvironmentBackupAlertLister)
	if !ok || s.managedPostgres == nil {
		api.WriteProblem(w, api.ErrCapacity("The environment backup alert catalog is unavailable."))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	ctx, query, problem := s.environmentBackupInventoryScope(ctx, r, acct)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	grant, shared := projectaccess.From(ctx)
	limit, scope, problem := parseEnvironmentBackupInventoryPage(r, actorAccount(r, acct).ID, "backup-alerts-v1", &query)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	candidates, err := reader.ListProjectEnvironmentBackupAlertCandidates(ctx, query)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("The environment backup alert catalog could not be read."))
		return
	}
	page := api.ProjectEnvironmentBackupAlertPage{Items: make([]api.ProjectEnvironmentBackupAlertItem, 0, min(len(candidates), limit)), CoverageComplete: true}
	if len(candidates) > limit {
		page.NextCursor = environmentBackupInventoryCursor(scope, candidates[limit-1].EnvironmentID)
		candidates = candidates[:limit]
	}
	canPlan := s.postgresExports != nil && s.canPlanEnvironmentBackupRefresh(r)
	for _, candidate := range candidates {
		owner := acct
		if shared {
			owner, err = state.ProjectResourceAccount(ctx, s.store, candidate.Project)
			if err != nil {
				page.CoverageComplete = false
				continue
			}
		}
		options := environmentBackupReadOptions{canPlanRefresh: canPlan, forecastSchedule: true}
		report, problem := s.readProjectEnvironmentBackupCheck(ctx, owner, candidate.Project, candidate.Environment, 0, nil, options)
		if problem != nil || !report.InventoryComplete || report.EnvironmentID != candidate.EnvironmentID ||
			report.ActiveAlert == nil && !report.Ready() {
			page.CoverageComplete = false
			continue
		}
		if alert := report.ActiveAlert; alert != nil {
			item := api.ProjectEnvironmentBackupAlertItem{
				Project: report.ProjectSlug, ProjectID: report.ProjectID, Environment: report.Environment, EnvironmentID: report.EnvironmentID,
				Status: alert.Status, FreshUntil: alert.Databases[0].FreshUntil, EvaluatedAt: report.EvaluatedAt, Workloads: report.Workloads,
				CompletionForecasts: environmentBackupAlertForecasts(report, alert),
			}
			item.FollowUp = item.CheckFollowUp(grant.Org.Slug)
			if plan := report.ProactiveBackupBatchPlanningAction(grant.Org.Slug); plan != nil {
				if len(item.CompletionForecasts) > 0 {
					check := item.FollowUp
					item.BackupCheckFollowUp = &check
				}
				item.FollowUp = api.ProjectEnvironmentBackupAlertAction{
					Code: plan.Code, CommandArgs: plan.CommandArgs, MCPTool: plan.MCPTool, MCPArgs: &plan.MCPArgs,
				}
			}
			page.Items = append(page.Items, item)
		}
	}
	writeJSON(w, http.StatusOK, page)
}

func environmentBackupAlertForecasts(report api.ProjectEnvironmentBackupCheckResponse, alert *api.ProjectEnvironmentBackupAlert) []api.ProjectEnvironmentBackupAlertForecast {
	scheduled := make(map[string]api.ProjectEnvironmentBackupDatabase, len(report.Databases))
	for _, row := range report.Databases {
		if row.ScheduleTiming != nil && row.ScheduleTiming.CompletionForecast != nil {
			scheduled[row.BackupCheck.DatabaseID] = row
		}
	}
	var forecasts []api.ProjectEnvironmentBackupAlertForecast
	for _, database := range alert.Databases {
		row, found := scheduled[database.DatabaseID]
		if !found {
			continue
		}
		timing := row.ScheduleTiming
		forecast := *timing.CompletionForecast
		if forecast.Status == "estimated" && timing.FollowUp != nil && timing.FollowUp.Code == "plan_backup_refresh" {
			forecast.FollowUp = timing.FollowUp
		}
		forecasts = append(forecasts, api.ProjectEnvironmentBackupAlertForecast{
			DatabaseID: database.DatabaseID, DatabaseName: row.DatabaseName, FreshUntil: database.FreshUntil,
			NextRunAt: *timing.NextRunAt, VerifyAfterDelivery: *timing.VerifyAfterDelivery, Forecast: forecast,
		})
	}
	return forecasts
}

func (s *server) environmentBackupInventoryScope(ctx context.Context, r *http.Request, acct state.Account) (context.Context, state.ProjectEnvironmentBackupAlertQuery, *api.Problem) {
	ctx, err := postgresaccess.PersonalContext(ctx, s.store, acct.ID)
	query := state.ProjectEnvironmentBackupAlertQuery{OrganizationID: managedpostgres.Organization(ctx)}
	if err != nil || query.OrganizationID == "" {
		return ctx, query, api.ErrCapacity("The PostgreSQL backup inventory scope could not be established.")
	}
	if _, shared := projectaccess.From(ctx); !shared {
		query.AccountID = acct.ID
	}
	if key := projectaccess.Credential(r); key != nil {
		if key.AppID != "" || key.OrgID != "" && key.OrgID != query.OrganizationID {
			return ctx, query, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "No backup inventory in this scope.")
		}
		if key.OrgID == "" {
			query.AccountID = actorAccount(r, acct).ID
		}
		if key.ProjectLimited {
			query.ProjectIDs = append([]string{}, key.ProjectIDs...)
			slices.Sort(query.ProjectIDs)
		}
	}
	return ctx, query, nil
}

func environmentBackupInventoryCursor(scope, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(scope + ":" + id))
}

func parseEnvironmentBackupInventoryPage(r *http.Request, actorID, cursorNamespace string, query *state.ProjectEnvironmentBackupAlertQuery) (int, string, *api.Problem) {
	params, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return 0, "", api.ErrValidation("invalid backup inventory query")
	}
	limit := api.ProjectEnvironmentBackupAlertsDefaultLimit
	if params.Has("limit") {
		value, err := strconv.Atoi(params.Get("limit"))
		if err != nil || value < 1 || value > api.ProjectEnvironmentBackupAlertsMaxLimit || len(params["limit"]) != 1 {
			return 0, "", api.ErrValidation("limit must be between 1 and 20")
		}
		limit = value
	}
	ids := slices.Clone(params["environment_id"])
	if len(ids) > api.ProjectEnvironmentBackupAlertMaxSelectors {
		return 0, "", api.ErrValidation("too many environment_id selectors")
	}
	for _, id := range ids {
		value, err := uuid.Parse(id)
		if err != nil || value == uuid.Nil || value.String() != id {
			return 0, "", api.ErrValidation("environment_id must be a canonical UUID")
		}
	}
	slices.Sort(ids)
	query.EnvironmentIDs = slices.Compact(ids)
	query.Limit = limit + 1
	scopeFields := []string{cursorNamespace, actorID, query.OrganizationID, query.AccountID, strconv.FormatBool(query.ProjectIDs != nil)}
	scopeFields = append(scopeFields, query.ProjectIDs...)
	scopeFields = append(scopeFields, "environments")
	scope := backupBatchDigest(append(scopeFields, query.EnvironmentIDs...))
	if params.Has("cursor") {
		raw := params.Get("cursor")
		if len(raw) > 256 || len(params["cursor"]) != 1 {
			return 0, "", api.ErrValidation("invalid backup inventory cursor")
		}
		data, err := base64.RawURLEncoding.DecodeString(raw)
		actualScope, after, found := strings.Cut(string(data), ":")
		id, idErr := uuid.Parse(after)
		if err != nil || !found || actualScope != scope || idErr != nil || id == uuid.Nil || id.String() != after {
			return 0, "", api.ErrValidation("invalid backup inventory cursor")
		}
		query.AfterEnvironmentID = after
	}
	return limit, scope, nil
}
