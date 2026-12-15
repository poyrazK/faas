package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/state"
)

type rolloutHistoryRequest struct {
	Status, AttemptID string
	Limit             int
	Before            cursor.Key
}

func (s *server) listProductionRolloutOutcomes(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	query := r.URL.Query()
	request, err := parseRolloutHistoryRequest(query.Get("status"), query.Get("attempt_id"), query.Get("before"), query.Get("limit"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	out, err := s.productionRolloutHistory(r.Context(), app, request)
	if err != nil {
		writeCustomerInternalProblem(w, r, s.log, "read production rollout history", "Gregale could not read production rollout history.", "Retry in a moment.", err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func parseRolloutHistoryRequest(status, attempt, before, limit string) (rolloutHistoryRequest, error) {
	request := rolloutHistoryRequest{Status: status, AttemptID: attempt, Limit: api.ProductionRolloutHistoryDefaultLimit}
	if status != "" && !api.ValidProductionRolloutOutcomeStatus(status) {
		return request, errors.New("status must be verified, failed or aborted")
	}
	if attempt != "" && !api.ValidDeploymentAttemptID(attempt) {
		return request, errors.New("attempt_id must be a promotion attempt ID")
	}
	if before != "" {
		if len(before) > 256 || attempt != "" {
			return request, errors.New("before must be a next_before cursor for a history list")
		}
		key, err := cursor.Decode(before)
		if err != nil || !api.ValidDeploymentAttemptID(key.ID) {
			return request, errors.New("before must be a next_before cursor for a history list")
		}
		request.Before = key
	}
	if limit != "" {
		n, err := strconv.Atoi(limit)
		if err != nil || n < 1 || n > api.ProductionRolloutHistoryMaxLimit {
			return request, errors.New("limit must be between 1 and 100")
		}
		request.Limit = n
	}
	return request, nil
}

func supportsComparisonRolloutHistory(app state.App) bool {
	return app.PreviewOfSlug == "" && api.NormalizeAppVisibility(app.Visibility) == api.AppVisibilityPublic &&
		app.AcceptsRequestInvocations() && app.AppProtocol != api.AppProtocolGRPC
}

func (s *server) productionRolloutHistory(ctx context.Context, app state.App, request rolloutHistoryRequest) (api.ProductionRolloutHistory, error) {
	out := api.ProductionRolloutHistory{App: app.Slug, AppID: app.ID, Scope: api.DefaultEnvScope, Items: []api.ProductionRolloutHistoryEntry{}}
	store, ok := s.store.(state.ComparisonRolloutHistoryStore)
	if !ok || !supportsComparisonRolloutHistory(app) {
		return out, nil
	}
	rows, next, err := store.ListComparisonRolloutOutcomes(ctx, app.ID, request.Status, request.AttemptID, request.Before, request.Limit)
	if err != nil {
		return out, err
	}
	live, err := s.store.LiveDeployments(ctx, app.ID)
	if err != nil {
		return out, err
	}
	now := time.Now().UTC()
	out.CurrentTraffic = releaseTrafficSnapshot(live, now)
	out.NextBefore = cursor.Encode(next)
	serving := soleReleaseEvidenceTarget(out.CurrentTraffic)
	for _, row := range rows {
		row.RollbackAvailable = row.Status == api.ReleaseGitHubCheckFailed && sameReleaseEvidenceID(serving, row.DeploymentID) &&
			s.servingFailedRolloutAttempt(ctx, app.ID, live, row.ProductionRolloutOutcome)
		row.AttemptPath = api.ProductionRolloutAttemptPath(app.Slug, row.PromotionAttemptID)
		projectRolloutInvestigationLinks(&row, app.Slug, now)
		out.Items = append(out.Items, row)
	}
	return out, nil
}

// A deployment ID can serve again after a different promotion. Review may
// only target the failed attempt that owns the current production cutover.
func (s *server) servingFailedRolloutAttempt(ctx context.Context, appID string, live []state.Deployment, row api.ProductionRolloutOutcome) bool {
	if _, ok := s.store.(state.CheckedRollbackStore); !ok {
		return false
	}
	receipts, ok := s.store.(state.DeploymentPromotionReceiptLookupStore)
	if !ok {
		return false
	}
	for _, deployment := range live {
		if deployment.ID != row.DeploymentID || deployment.RolloutState != "complete" || deployment.CanaryPreset != api.ReleaseAutomationBalanced {
			continue
		}
		var stage struct {
			Attempt string `json:"comparison_canary_attempt"`
		}
		if json.Unmarshal(deployment.StageState, &stage) != nil || stage.Attempt != row.PromotionAttemptID {
			return false
		}
		latest, err := receipts.LatestDefaultDeploymentPromotion(ctx, appID, row.DeploymentID)
		return err == nil && latest.AttemptID == row.PromotionAttemptID
	}
	return false
}

func dashboardRolloutHistoryPath(app string, query url.Values) string {
	return "/dashboard/apps/" + url.PathEscape(app) + "?" + query.Encode() + "#production-rollout-history"
}

// The dashboard loads a page on demand from the same read path as CLI and MCP.
func (s *server) dashboardProductionRolloutHistory(w http.ResponseWriter, r *http.Request, app state.App) *dashboard.ProductionRolloutHistoryData {
	query := r.URL.Query()
	if !query.Has("rollout_history") && !query.Has("rollout_attempt") {
		return nil
	}
	status, attempt, limit := query.Get("rollout_status"), query.Get("rollout_attempt"), query.Get("rollout_limit")
	panel := &dashboard.ProductionRolloutHistoryData{
		Status: status, AttemptID: attempt, Limit: limit,
		AllURL: dashboardRolloutHistoryPath(app.Slug, url.Values{"rollout_history": {"1"}}),
	}
	request, err := parseRolloutHistoryRequest(status, attempt, query.Get("rollout_before"), limit)
	if err != nil {
		panel.Notice = err.Error()
		return panel
	}
	panel.Page, err = s.productionRolloutHistory(r.Context(), app, request)
	if err != nil {
		s.log.Warn("dashboard: read production rollout history", "app_id", app.ID, "err", err)
		panel.Notice = "Production rollout history is temporarily unavailable. Refresh to try again."
		return panel
	}
	if attempt != "" && len(panel.Page.Items) == 1 {
		panel.Repair = s.dashboardRolloutRepair(w, r, app, panel.Page.Items[0])
	}
	if panel.Page.NextBefore != "" {
		values := url.Values{"rollout_history": {"1"}, "rollout_before": {panel.Page.NextBefore}}
		if status != "" {
			values.Set("rollout_status", status)
		}
		if limit != "" {
			values.Set("rollout_limit", limit)
		}
		panel.NextURL = dashboardRolloutHistoryPath(app.Slug, values)
	}
	return panel
}
