package apidserver

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	projectEnvironmentPromotionHistoryLimitDefault = 50
	projectEnvironmentPromotionHistoryLimitMax     = 100
)

// projectEnvironmentPromotionHistoryLister is optional on the large Store
// interface so narrow embedders remain source-compatible. PgStore and
// MemStore both implement the indexed, cursor-shaped path.
type projectEnvironmentPromotionHistoryLister interface {
	ListProjectEnvironmentPromotionsBefore(ctx context.Context, accountID, projectSlug, targetEnvironment, sourceEnvironment, status string, before time.Time, beforeID string, limit int) ([]state.ProjectEnvironmentPromotion, error)
}

func (s *server) getProjectEnvironmentReleases(w http.ResponseWriter, r *http.Request, acct state.Account) {
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return
	}
	environmentSlug := r.PathValue("environment")
	environment, err := s.store.ProjectEnvironmentBySlug(r.Context(), acct.ID, project.ID, environmentSlug)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, projectEnvironmentNotFound(project.Slug, environmentSlug))
		} else {
			api.WriteProblem(w, api.ErrCapacity("could not load project environment"))
		}
		return
	}
	apps, err := s.store.AppsForProject(r.Context(), acct.ID, project.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list project workloads"))
		return
	}
	sort.Slice(apps, func(i, j int) bool { return apps[i].Slug < apps[j].Slug })

	workloads := make([]api.ProjectEnvironmentReleaseWorkloadResponse, 0, len(apps))
	for _, app := range apps {
		workload := api.ProjectEnvironmentReleaseWorkloadResponse{
			WorkloadSlug: app.Slug,
			WorkloadName: app.WorkloadName,
			Status:       "not_deployed",
			URL:          projectEnvironmentWorkloadURL(environment.ID, app.ID),
		}
		deployment, err := s.store.LiveDeploymentForScope(r.Context(), app.ID, environment.Slug)
		if errors.Is(err, state.ErrNotFound) && environment.Slug == "production" {
			// Production also serves from the legacy default lane, where a
			// normal deploy and a direct promotion land (PR 7340).
			deployment, err = state.ResolveProductionDeployment(r.Context(), s.store, app.ID)
		}
		if errors.Is(err, state.ErrNotFound) {
			workloads = append(workloads, workload)
			continue
		}
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not inspect project environment releases"))
			return
		}
		workload.Status = "live"
		workload.DeploymentID = deployment.ID
		workload.BuildID = deployment.BuildID
		workload.ImageDigest = deployment.ImageDigest
		workload.SourceURL = deployment.SourceURL
		workload.CommitSHA = deployment.CommitSHA
		workload.SourceSHA256 = deployment.SourceSHA256
		workload.TrafficPercent = deployment.TrafficPercent
		workload.CreatedAt = deployment.CreatedAt.UTC().Format(time.RFC3339Nano)
		workloads = append(workloads, workload)
	}
	writeJSON(w, http.StatusOK, api.ProjectEnvironmentReleaseListResponse{
		ProjectSlug: project.Slug,
		Environment: environment.Slug,
		Workloads:   workloads,
	})
}

func (s *server) listProjectEnvironmentPromotions(w http.ResponseWriter, r *http.Request, acct state.Account) {
	withPostgres, problem := postgresPromotionHistoryRequested(r)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if withPostgres && !s.canReadPostgresPromotionCapture(r) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Account-wide PostgreSQL access required",
			"promotion capture history covers every app using the selected database"))
		return
	}
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return
	}
	environmentSlug := r.PathValue("environment")
	environment, err := s.store.ProjectEnvironmentBySlug(r.Context(), acct.ID, project.ID, environmentSlug)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, projectEnvironmentNotFound(project.Slug, environmentSlug))
		} else {
			api.WriteProblem(w, api.ErrCapacity("could not load project environment"))
		}
		return
	}

	limit, ok := parseProjectEnvironmentPromotionHistoryLimit(w, r)
	if !ok {
		return
	}
	before, beforeID, ok := parseProjectEnvironmentPromotionHistoryCursor(w, r)
	if !ok {
		return
	}
	sourceEnvironment := strings.TrimSpace(r.URL.Query().Get("from"))
	if sourceEnvironment != "" && !api.ValidProjectEnvironmentSlug(sourceEnvironment) {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid source environment", "from must be a lowercase project environment slug"))
		return
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	if status != "" && status != "running" && status != "succeeded" && status != "failed" {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid promotion status", "status must be running, succeeded, or failed"))
		return
	}
	lister, ok := s.store.(projectEnvironmentPromotionHistoryLister)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("project environment promotion history is unavailable"))
		return
	}
	rows, err := lister.ListProjectEnvironmentPromotionsBefore(r.Context(), acct.ID, project.Slug,
		environment.Slug, sourceEnvironment, status, before, beforeID, limit+1)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list project environment promotions"))
		return
	}
	response := api.ProjectEnvironmentPromotionListResponse{
		Items: make([]api.ProjectEnvironmentPromotionSummaryResponse, 0, len(rows)),
	}
	for _, promotion := range rows {
		if len(response.Items) == limit {
			break
		}
		response.Items = append(response.Items, projectEnvironmentPromotionSummaryResponse(promotion))
	}
	if len(rows) > limit && len(response.Items) > 0 {
		last := rows[limit-1]
		response.NextBefore = cursor.Encode(cursor.Key{CreatedAt: last.CreatedAt, ID: last.ID})
	}
	if withPostgres {
		if problem := s.attachPostgresPromotionHistory(r.Context(), acct, environment.ID, response.Items); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
	}
	writeJSON(w, http.StatusOK, response)
}

func postgresPromotionHistoryRequested(r *http.Request) (bool, *api.Problem) {
	values, present := r.URL.Query()["postgres"]
	switch {
	case !present || len(values) == 1 && values[0] == "false":
		return false, nil
	case len(values) == 1 && values[0] == "true":
		return true, nil
	default:
		return false, api.ErrValidation("postgres must be true or false")
	}
}

func (s *server) attachPostgresPromotionHistory(ctx context.Context, acct state.Account, environmentID string, items []api.ProjectEnvironmentPromotionSummaryResponse) *api.Problem {
	if len(items) == 0 {
		return nil
	}
	reader, ok := s.store.(state.PostgresPromotionCaptureHistoryReader)
	if !ok {
		return api.ErrCapacity("PostgreSQL promotion capture history is unavailable")
	}
	ctx, err := postgresaccess.PersonalContext(ctx, s.store, acct.ID)
	if err != nil || managedpostgres.Organization(ctx) == "" {
		return api.ErrCapacity("could not resolve PostgreSQL ownership")
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.PromotionID)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	captures, err := reader.PostgresPromotionCaptureHistory(ctx, environmentID, managedpostgres.Organization(ctx), ids, time.Now().UTC())
	if err != nil {
		return api.ErrCapacity("could not read PostgreSQL promotion capture history")
	}
	for i := range items {
		item, ok := captures[items[i].PromotionID]
		if !ok {
			item = api.PostgresPromotionCaptureHistoryNotRecorded()
			item.SavedTimeline = &api.PostgresPromotionCaptureTimeline{
				Snapshot: api.PostgresPromotionTimelineSnapshot{Status: "not_recorded", Code: "timeline_not_recorded"},
			}
		}
		items[i].PostgresCapture = &item
	}
	return nil
}

func parseProjectEnvironmentPromotionHistoryLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	limit := projectEnvironmentPromotionHistoryLimitDefault
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid limit", "limit must be a positive integer"))
			return 0, false
		}
		if n > projectEnvironmentPromotionHistoryLimitMax {
			n = projectEnvironmentPromotionHistoryLimitMax
		}
		limit = n
	}
	return limit, true
}

func parseProjectEnvironmentPromotionHistoryCursor(w http.ResponseWriter, r *http.Request) (time.Time, string, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("before"))
	if raw == "" {
		return time.Time{}, "", true
	}
	key, err := cursor.Decode(raw)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid before", "before must be an opaque cursor returned as next_before"))
		return time.Time{}, "", false
	}
	if _, err := uuid.Parse(key.ID); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid before", "before must be an opaque cursor returned as next_before"))
		return time.Time{}, "", false
	}
	return key.CreatedAt, key.ID, true
}

func projectEnvironmentPromotionSummaryResponse(promotion state.ProjectEnvironmentPromotion) api.ProjectEnvironmentPromotionSummaryResponse {
	return api.ProjectEnvironmentPromotionSummaryResponse{
		PromotionID:             promotion.ID,
		ProjectSlug:             promotion.ProjectSlug,
		FromEnvironment:         promotion.FromEnvironment,
		ToEnvironment:           promotion.ToEnvironment,
		SyncConfig:              promotion.SyncConfig,
		PromotionHash:           promotion.PromotionHash,
		Status:                  promotion.Status,
		Error:                   promotion.Error,
		CreatedAt:               promotion.CreatedAt.UTC().Format(time.RFC3339Nano),
		UpdatedAt:               promotion.UpdatedAt.UTC().Format(time.RFC3339Nano),
		CompletedAt:             formatOptionalTime(promotion.CompletedAt),
		RollbackStatus:          promotion.RollbackStatus,
		RollbackError:           promotion.RollbackError,
		VerificationStatus:      promotion.VerificationStatus,
		VerificationError:       promotion.VerificationError,
		VerificationCompletedAt: formatOptionalTime(promotion.VerificationCompletedAt),
	}
}
