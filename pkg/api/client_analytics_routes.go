package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
)

// Product Analytics preview routes (flags tag) without a hand-written
// client. Responses whose types live in pkg/apid/insights come back as raw
// JSON, and their request bodies are any JSON-encodable value.

// analyticsQueryPath appends query parameters to a route path.
func analyticsQueryPath(path string, query url.Values) string {
	if len(query) == 0 {
		return path
	}
	return path + "?" + query.Encode()
}

// DeleteOrgProjectAnalyticsDashboard calls DELETE /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/dashboards/{dashboard}: delete an organization project dashboard.
func (c *Client) DeleteOrgProjectAnalyticsDashboard(ctx context.Context, org string, project string, environment string, dashboard string) error {
	return c.do(ctx, http.MethodDelete, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/dashboards/"+url.PathEscape(dashboard), nil, nil)
}

// DeleteOrgProjectFunnelReleaseMonitor calls DELETE /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/funnel-release-monitor: disable production funnel release monitoring.
func (c *Client) DeleteOrgProjectFunnelReleaseMonitor(ctx context.Context, org string, project string, environment string) error {
	return c.do(ctx, http.MethodDelete, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/funnel-release-monitor", nil, nil)
}

// DeleteOrgProjectSavedAccountCohort calls DELETE /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved-cohorts/{cohort_id}: delete a saved account cohort in an organization project.
func (c *Client) DeleteOrgProjectSavedAccountCohort(ctx context.Context, org string, project string, environment string, cohortId string) error {
	return c.do(ctx, http.MethodDelete, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved-cohorts/"+url.PathEscape(cohortId), nil, nil)
}

// DeleteProjectAnalyticsDashboard calls DELETE /v1/projects/{slug}/environments/{environment}/insights/dashboards/{dashboard}: delete a dashboard.
func (c *Client) DeleteProjectAnalyticsDashboard(ctx context.Context, project string, environment string, dashboard string) error {
	return c.do(ctx, http.MethodDelete, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/dashboards/"+url.PathEscape(dashboard), nil, nil)
}

// DeleteFunnelReleaseMonitor calls DELETE /v1/projects/{slug}/environments/{environment}/insights/funnel-release-monitor: disable production funnel release monitoring.
func (c *Client) DeleteFunnelReleaseMonitor(ctx context.Context, project string, environment string) error {
	return c.do(ctx, http.MethodDelete, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/funnel-release-monitor", nil, nil)
}

// DeleteSavedAccountCohort calls DELETE /v1/projects/{slug}/environments/{environment}/insights/saved-cohorts/{cohort_id}: delete a saved account cohort.
func (c *Client) DeleteSavedAccountCohort(ctx context.Context, project string, environment string, cohortId string) error {
	return c.do(ctx, http.MethodDelete, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved-cohorts/"+url.PathEscape(cohortId), nil, nil)
}

// ListOrgProjectInsightCohorts calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/cohorts: list the environment's cohorts.
func (c *Client) ListOrgProjectInsightCohorts(ctx context.Context, org string, project string, environment string) (InsightCohortList, error) {
	var out InsightCohortList
	err := c.do(ctx, http.MethodGet, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/cohorts", nil, &out)
	return out, err
}

// GetOrgProjectFlags calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/flags: read current or historical feature flag configuration.
func (c *Client) GetOrgProjectFlags(ctx context.Context, org string, project string, environment string, query url.Values) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/flags", query), nil, &out)
	return out, err
}

// ListOrgProjectFlagVersions calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/flags/versions: list up to 100 immutable configuration versions.
func (c *Client) ListOrgProjectFlagVersions(ctx context.Context, org string, project string, environment string, query url.Values) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/flags/versions", query), nil, &out)
	return out, err
}

// GetOrgProjectInsightAccountActivity calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/accounts/{customer}/activity: list tracked product events for one customer account.
func (c *Client) GetOrgProjectInsightAccountActivity(ctx context.Context, org string, project string, environment string, customer string, query url.Values) (InsightAccountActivityPage, error) {
	var out InsightAccountActivityPage
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/accounts/"+url.PathEscape(customer)+"/activity", query), nil, &out)
	return out, err
}

// ListOrgProjectAnalyticsDashboards calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/dashboards: list dashboards in this environment.
func (c *Client) ListOrgProjectAnalyticsDashboards(ctx context.Context, org string, project string, environment string) (AnalyticsDashboardList, error) {
	var out AnalyticsDashboardList
	err := c.do(ctx, http.MethodGet, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/dashboards", nil, &out)
	return out, err
}

// GetOrgProjectInsightEventCatalog calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/event-catalog: list recently observed product events.
func (c *Client) GetOrgProjectInsightEventCatalog(ctx context.Context, org string, project string, environment string) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/event-catalog", nil, &out)
	return out, err
}

// GetOrgProjectInsightEvents calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/events: read a product analytics event series.
func (c *Client) GetOrgProjectInsightEvents(ctx context.Context, org string, project string, environment string, query url.Values) (InsightEventSeries, error) {
	var out InsightEventSeries
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/events", query), nil, &out)
	return out, err
}

// GetOrgProjectFunnelReleaseMonitor calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/funnel-release-monitor: read the production funnel release monitor.
func (c *Client) GetOrgProjectFunnelReleaseMonitor(ctx context.Context, org string, project string, environment string) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/funnel-release-monitor", nil, &out)
	return out, err
}

// ListOrgProjectSavedInsightChannels calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/notification-channels: list the available notification channels for saved insights.
func (c *Client) ListOrgProjectSavedInsightChannels(ctx context.Context, org string, project string, environment string) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/notification-channels", nil, &out)
	return out, err
}

// ListOrgProjectFunnelReleaseReviews calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews: list the 50 most recent product analytics release reviews.
func (c *Client) ListOrgProjectFunnelReleaseReviews(ctx context.Context, org string, project string, environment string) (AnalyticsReleaseReviewList, error) {
	var out AnalyticsReleaseReviewList
	err := c.do(ctx, http.MethodGet, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews", nil, &out)
	return out, err
}

// GetOrgProjectFunnelReleaseReview calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}: read a saved product analytics release review.
func (c *Client) GetOrgProjectFunnelReleaseReview(ctx context.Context, org string, project string, environment string, review string) (AnalyticsReleaseReview, error) {
	var out AnalyticsReleaseReview
	err := c.do(ctx, http.MethodGet, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review), nil, &out)
	return out, err
}

// ListOrgProjectReleaseRecoveries calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries: list recovery reports attached to a saved release review.
func (c *Client) ListOrgProjectReleaseRecoveries(ctx context.Context, org string, project string, environment string, review string) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries", nil, &out)
	return out, err
}

// GetOrgProjectReleaseRecovery calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}: read the same cohort’s recovery within seven days after the selected fix.
func (c *Client) GetOrgProjectReleaseRecovery(ctx context.Context, org string, project string, environment string, review string, recovery string, query url.Values) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries/"+url.PathEscape(recovery), query), nil, &out)
	return out, err
}

// ListOrgProjectReleaseRecoveryAccounts calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/accounts: list accounts for one outcome of a saved release recovery report.
func (c *Client) ListOrgProjectReleaseRecoveryAccounts(ctx context.Context, org string, project string, environment string, review string, recovery string, query url.Values) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries/"+url.PathEscape(recovery)+"/accounts", query), nil, &out)
	return out, err
}

// ListOrgProjectReleaseRecoveryValidationAccounts calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts: list post-fix drop-off accounts for a segment in a saved comparison.
func (c *Client) ListOrgProjectReleaseRecoveryValidationAccounts(ctx context.Context, org string, project string, environment string, review string, recovery string, query url.Values) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries/"+url.PathEscape(recovery)+"/validation/accounts", query), nil, &out)
	return out, err
}

// CompareOrgProjectReleaseRecoveryValidationRetention calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention: compare how often affected accounts return before and after a fix.
func (c *Client) CompareOrgProjectReleaseRecoveryValidationRetention(ctx context.Context, org string, project string, environment string, review string, recovery string, query url.Values) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries/"+url.PathEscape(recovery)+"/validation/retention", query), nil, &out)
	return out, err
}

// GetOrgProjectReleaseRecoveryRetentionSnapshot calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot: read one saved fix retention comparison.
func (c *Client) GetOrgProjectReleaseRecoveryRetentionSnapshot(ctx context.Context, org string, project string, environment string, review string, recovery string, query url.Values) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries/"+url.PathEscape(recovery)+"/validation/retention/snapshot", query), nil, &out)
	return out, err
}

// GetOrgProjectInsightRequests calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/requests: read request telemetry by flag value.
func (c *Client) GetOrgProjectInsightRequests(ctx context.Context, org string, project string, environment string, query url.Values) (InsightRequests, error) {
	var out InsightRequests
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/requests", query), nil, &out)
	return out, err
}

// ListOrgProjectSavedInsights calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved: list the environment's saved insights.
func (c *Client) ListOrgProjectSavedInsights(ctx context.Context, org string, project string, environment string) (SavedInsightList, error) {
	var out SavedInsightList
	err := c.do(ctx, http.MethodGet, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved", nil, &out)
	return out, err
}

// ListOrgProjectInsightSavedAccountCohorts calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved-cohorts: list saved account cohorts for the environment.
func (c *Client) ListOrgProjectInsightSavedAccountCohorts(ctx context.Context, org string, project string, environment string) (InsightSavedAccountCohortList, error) {
	var out InsightSavedAccountCohortList
	err := c.do(ctx, http.MethodGet, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved-cohorts", nil, &out)
	return out, err
}

// ListOrgProjectSavedFunnelAlerts calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history: list a saved funnel’s regression alert transitions, most recent first.
func (c *Client) ListOrgProjectSavedFunnelAlerts(ctx context.Context, org string, project string, environment string, keyKey string, query url.Values) (FunnelAlertHistoryPage, error) {
	var out FunnelAlertHistoryPage
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved/"+url.PathEscape(keyKey)+"/alert-history", query), nil, &out)
	return out, err
}

// GetOrgProjectSavedFunnelAlert calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}: read the saved comparison for a funnel alert transition.
func (c *Client) GetOrgProjectSavedFunnelAlert(ctx context.Context, org string, project string, environment string, keyKey string, alertId string) (FunnelAlertSnapshot, error) {
	var out FunnelAlertSnapshot
	err := c.do(ctx, http.MethodGet, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved/"+url.PathEscape(keyKey)+"/alert-history/"+url.PathEscape(alertId), nil, &out)
	return out, err
}

// CompareOrgProjectSavedFunnelAlertRelease calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation}: compare the saved funnel before and after a captured release.
func (c *Client) CompareOrgProjectSavedFunnelAlertRelease(ctx context.Context, org string, project string, environment string, keyKey string, alertId string, activation string) (FunnelReleaseComparisonPreview, error) {
	var out FunnelReleaseComparisonPreview
	err := c.do(ctx, http.MethodGet, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved/"+url.PathEscape(keyKey)+"/alert-history/"+url.PathEscape(alertId)+"/release-comparison/"+url.PathEscape(activation), nil, &out)
	return out, err
}

// CompareOrgProjectSavedFunnelRelease calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/release-comparison/{activation}: compare the saved funnel before and after a release in the environment.
func (c *Client) CompareOrgProjectSavedFunnelRelease(ctx context.Context, org string, project string, environment string, keyKey string, activation string, query url.Values) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved/"+url.PathEscape(keyKey)+"/release-comparison/"+url.PathEscape(activation), query), nil, &out)
	return out, err
}

// RunOrgProjectSavedInsight calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/run: run a saved insight now.
func (c *Client) RunOrgProjectSavedInsight(ctx context.Context, org string, project string, environment string, keyKey string, query url.Values) (SavedInsightResult, error) {
	var out SavedInsightResult
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved/"+url.PathEscape(keyKey)+"/run", query), nil, &out)
	return out, err
}

// GetProjectInsightAccountActivity calls GET /v1/projects/{slug}/environments/{environment}/insights/accounts/{customer}/activity: list tracked product events for one customer account.
func (c *Client) GetProjectInsightAccountActivity(ctx context.Context, project string, environment string, customer string, query url.Values) (InsightAccountActivityPage, error) {
	var out InsightAccountActivityPage
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/accounts/"+url.PathEscape(customer)+"/activity", query), nil, &out)
	return out, err
}

// ListProjectAnalyticsDashboards calls GET /v1/projects/{slug}/environments/{environment}/insights/dashboards: list dashboards in this environment.
func (c *Client) ListProjectAnalyticsDashboards(ctx context.Context, project string, environment string) (AnalyticsDashboardList, error) {
	var out AnalyticsDashboardList
	err := c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/dashboards", nil, &out)
	return out, err
}

// GetProjectInsightEventCatalog calls GET /v1/projects/{slug}/environments/{environment}/insights/event-catalog: list recently observed product events.
func (c *Client) GetProjectInsightEventCatalog(ctx context.Context, project string, environment string) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/event-catalog", nil, &out)
	return out, err
}

// GetFunnelReleaseMonitor calls GET /v1/projects/{slug}/environments/{environment}/insights/funnel-release-monitor: read the production funnel release monitor.
func (c *Client) GetFunnelReleaseMonitor(ctx context.Context, project string, environment string) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/funnel-release-monitor", nil, &out)
	return out, err
}

// ListSavedInsightChannels calls GET /v1/projects/{slug}/environments/{environment}/insights/notification-channels: list the available notification channels for saved insights.
func (c *Client) ListSavedInsightChannels(ctx context.Context, project string, environment string) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/notification-channels", nil, &out)
	return out, err
}

// ListFunnelReleaseReviews calls GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews: list the 50 most recent product analytics release reviews.
func (c *Client) ListFunnelReleaseReviews(ctx context.Context, project string, environment string) (AnalyticsReleaseReviewList, error) {
	var out AnalyticsReleaseReviewList
	err := c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews", nil, &out)
	return out, err
}

// GetFunnelReleaseReview calls GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}: read a saved product analytics release review.
func (c *Client) GetFunnelReleaseReview(ctx context.Context, project string, environment string, review string) (AnalyticsReleaseReview, error) {
	var out AnalyticsReleaseReview
	err := c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review), nil, &out)
	return out, err
}

// ListReleaseRecoveries calls GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries: list recovery reports attached to a saved release review.
func (c *Client) ListReleaseRecoveries(ctx context.Context, project string, environment string, review string) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries", nil, &out)
	return out, err
}

// GetReleaseRecovery calls GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}: read the same cohort’s recovery within seven days after the selected fix.
func (c *Client) GetReleaseRecovery(ctx context.Context, project string, environment string, review string, recovery string, query url.Values) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries/"+url.PathEscape(recovery), query), nil, &out)
	return out, err
}

// ListReleaseRecoveryAccounts calls GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/accounts: list accounts for one outcome of a saved release recovery report.
func (c *Client) ListReleaseRecoveryAccounts(ctx context.Context, project string, environment string, review string, recovery string, query url.Values) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries/"+url.PathEscape(recovery)+"/accounts", query), nil, &out)
	return out, err
}

// ListReleaseRecoveryValidationAccounts calls GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts: list post-fix drop-off accounts for a segment in a saved comparison.
func (c *Client) ListReleaseRecoveryValidationAccounts(ctx context.Context, project string, environment string, review string, recovery string, query url.Values) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries/"+url.PathEscape(recovery)+"/validation/accounts", query), nil, &out)
	return out, err
}

// CompareReleaseRecoveryValidationRetention calls GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention: compare how often affected accounts return before and after a fix.
func (c *Client) CompareReleaseRecoveryValidationRetention(ctx context.Context, project string, environment string, review string, recovery string, query url.Values) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries/"+url.PathEscape(recovery)+"/validation/retention", query), nil, &out)
	return out, err
}

// GetReleaseRecoveryRetentionSnapshot calls GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot: read one saved fix retention comparison.
func (c *Client) GetReleaseRecoveryRetentionSnapshot(ctx context.Context, project string, environment string, review string, recovery string, query url.Values) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries/"+url.PathEscape(recovery)+"/validation/retention/snapshot", query), nil, &out)
	return out, err
}

// ListProjectInsightSavedAccountCohorts calls GET /v1/projects/{slug}/environments/{environment}/insights/saved-cohorts: list saved account cohorts for the environment.
func (c *Client) ListProjectInsightSavedAccountCohorts(ctx context.Context, project string, environment string) (InsightSavedAccountCohortList, error) {
	var out InsightSavedAccountCohortList
	err := c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved-cohorts", nil, &out)
	return out, err
}

// ListSavedFunnelAlerts calls GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history: list a saved funnel’s regression alert transitions, most recent first.
func (c *Client) ListSavedFunnelAlerts(ctx context.Context, project string, environment string, keyKey string, query url.Values) (FunnelAlertHistoryPage, error) {
	var out FunnelAlertHistoryPage
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved/"+url.PathEscape(keyKey)+"/alert-history", query), nil, &out)
	return out, err
}

// GetSavedFunnelAlert calls GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}: read the saved comparison for a funnel alert transition.
func (c *Client) GetSavedFunnelAlert(ctx context.Context, project string, environment string, keyKey string, alertId string) (FunnelAlertSnapshot, error) {
	var out FunnelAlertSnapshot
	err := c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved/"+url.PathEscape(keyKey)+"/alert-history/"+url.PathEscape(alertId), nil, &out)
	return out, err
}

// CompareSavedFunnelAlertRelease calls GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation}: compare the saved funnel before and after a captured release.
func (c *Client) CompareSavedFunnelAlertRelease(ctx context.Context, project string, environment string, keyKey string, alertId string, activation string) (FunnelReleaseComparisonPreview, error) {
	var out FunnelReleaseComparisonPreview
	err := c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved/"+url.PathEscape(keyKey)+"/alert-history/"+url.PathEscape(alertId)+"/release-comparison/"+url.PathEscape(activation), nil, &out)
	return out, err
}

// CompareSavedFunnelRelease calls GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/release-comparison/{activation}: compare the saved funnel before and after a release in the environment.
func (c *Client) CompareSavedFunnelRelease(ctx context.Context, project string, environment string, keyKey string, activation string, query url.Values) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved/"+url.PathEscape(keyKey)+"/release-comparison/"+url.PathEscape(activation), query), nil, &out)
	return out, err
}

// CreateOrgProjectInsightCohort calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/cohorts: save a cohort.
func (c *Client) CreateOrgProjectInsightCohort(ctx context.Context, org string, project string, environment string, req InsightCohortRequest) (InsightCohort, error) {
	var out InsightCohort
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/cohorts", req, &out)
	return out, err
}

// RefreshOrgProjectInsightCohort calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/cohorts/{key}/refresh: recompute a cohort now.
func (c *Client) RefreshOrgProjectInsightCohort(ctx context.Context, org string, project string, environment string, keyKey string) (InsightCohort, error) {
	var out InsightCohort
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/cohorts/"+url.PathEscape(keyKey)+"/refresh", nil, &out)
	return out, err
}

// CreateOrgProjectAnalyticsDashboard calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/dashboards: create a named dashboard.
func (c *Client) CreateOrgProjectAnalyticsDashboard(ctx context.Context, org string, project string, environment string, req AnalyticsDashboardCreateRequest) (AnalyticsDashboard, error) {
	var out AnalyticsDashboard
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/dashboards", req, &out)
	return out, err
}

// PostOrgProjectInsightEventAccounts calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/events/accounts: list the accounts behind an event trend period.
func (c *Client) PostOrgProjectInsightEventAccounts(ctx context.Context, org string, project string, environment string, req InsightEventAccountsRequest) (InsightEventAccountsPage, error) {
	var out InsightEventAccountsPage
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/events/accounts", req, &out)
	return out, err
}

// CompareOrgProjectInsightTrendCohorts calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/events/compare: compare event trends for two live cohorts.
func (c *Client) CompareOrgProjectInsightTrendCohorts(ctx context.Context, org string, project string, environment string, req InsightTrendComparisonRequest) (InsightTrendComparison, error) {
	var out InsightTrendComparison
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/events/compare", req, &out)
	return out, err
}

// CompareOrgProjectInsightTrendEvents calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/events/pair: compare trends for two tracked events.
func (c *Client) CompareOrgProjectInsightTrendEvents(ctx context.Context, org string, project string, environment string, req InsightTrendEventPairRequest) (InsightTrendComparison, error) {
	var out InsightTrendComparison
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/events/pair", req, &out)
	return out, err
}

// CompareOrgProjectInsightTrendPeriods calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/events/periods: compare event metrics with the previous complete period.
func (c *Client) CompareOrgProjectInsightTrendPeriods(ctx context.Context, org string, project string, environment string, req InsightTrendPeriodRequest) (InsightTrendPeriodComparison, error) {
	var out InsightTrendPeriodComparison
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/events/periods", req, &out)
	return out, err
}

// CompareOrgProjectInsightTrendRelease calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/events/release-comparison: compare event metrics before and after a project release.
func (c *Client) CompareOrgProjectInsightTrendRelease(ctx context.Context, org string, project string, environment string, req InsightTrendReleaseRequest) (InsightTrendReleaseComparison, error) {
	var out InsightTrendReleaseComparison
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/events/release-comparison", req, &out)
	return out, err
}

// PostOrgProjectInsightFunnel calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/funnel: compute a product analytics funnel.
func (c *Client) PostOrgProjectInsightFunnel(ctx context.Context, org string, project string, environment string, req InsightFunnelRequest) (InsightFunnel, error) {
	var out InsightFunnel
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/funnel", req, &out)
	return out, err
}

// PostOrgProjectInsightFunnelAccounts calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/funnel/accounts: list the customer accounts behind a funnel step.
func (c *Client) PostOrgProjectInsightFunnelAccounts(ctx context.Context, org string, project string, environment string, req any) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/funnel/accounts", req, &out)
	return out, err
}

// PostOrgProjectInsightFunnelDropOff calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/funnel/drop-off: rank first subsequent tracked events after a missed funnel step.
func (c *Client) PostOrgProjectInsightFunnelDropOff(ctx context.Context, org string, project string, environment string, req any) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/funnel/drop-off", req, &out)
	return out, err
}

// PostOrgProjectInsightFunnelPeriods calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/funnel/periods: compare two periods of funnel entries.
func (c *Client) PostOrgProjectInsightFunnelPeriods(ctx context.Context, org string, project string, environment string, req InsightFunnelPeriodRequest) (InsightFunnelPeriodComparison, error) {
	var out InsightFunnelPeriodComparison
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/funnel/periods", req, &out)
	return out, err
}

// QueryOrgProjectEventPaths calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/paths: explore event paths after a starting event.
func (c *Client) QueryOrgProjectEventPaths(ctx context.Context, org string, project string, environment string, req InsightEventPathsRequest) (InsightEventPaths, error) {
	var out InsightEventPaths
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/paths", req, &out)
	return out, err
}

// ListOrgProjectEventPathAccounts calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/paths/accounts: list the accounts in an event path branch.
func (c *Client) ListOrgProjectEventPathAccounts(ctx context.Context, org string, project string, environment string, req InsightEventPathAccountsRequest) (InsightEventPathAccountsPage, error) {
	var out InsightEventPathAccountsPage
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/paths/accounts", req, &out)
	return out, err
}

// CreateOrgProjectFunnelReleaseReview calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews: capture a saved funnel or week-one account retention for a flag rollout.
func (c *Client) CreateOrgProjectFunnelReleaseReview(ctx context.Context, org string, project string, environment string, req AnalyticsReleaseReviewRequest) (AnalyticsReleaseReview, error) {
	var out AnalyticsReleaseReview
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews", req, &out)
	return out, err
}

// CompareOrgProjectReleaseFunnelDropOff calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/funnel/drop-off: compare the next events of accounts that dropped off around a release.
func (c *Client) CompareOrgProjectReleaseFunnelDropOff(ctx context.Context, org string, project string, environment string, review string, req any) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/funnel/drop-off", req, &out)
	return out, err
}

// ListOrgProjectReleaseFunnelDropOffAccounts calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/funnel/drop-off/accounts: list accounts in one drop-off path from a release review.
func (c *Client) ListOrgProjectReleaseFunnelDropOffAccounts(ctx context.Context, org string, project string, environment string, review string, req any) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/funnel/drop-off/accounts", req, &out)
	return out, err
}

// CreateOrgProjectReleaseRecovery calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries: capture an after-release drop-off path as a fixed recovery cohort.
func (c *Client) CreateOrgProjectReleaseRecovery(ctx context.Context, org string, project string, environment string, review string, req any) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries", req, &out)
	return out, err
}

// ValidateOrgProjectReleaseRecoveryFix calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation: save a comparison of the original drop-off path around the selected fix.
func (c *Client) ValidateOrgProjectReleaseRecoveryFix(ctx context.Context, org string, project string, environment string, review string, recovery string, req any) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries/"+url.PathEscape(recovery)+"/validation", req, &out)
	return out, err
}

// CreateOrgProjectReleaseRecoveryValidationCohort calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts/cohort: save the post-fix affected accounts in a segment as a cohort.
func (c *Client) CreateOrgProjectReleaseRecoveryValidationCohort(ctx context.Context, org string, project string, environment string, review string, recovery string, req any) (InsightSavedAccountCohort, error) {
	var out InsightSavedAccountCohort
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries/"+url.PathEscape(recovery)+"/validation/accounts/cohort", req, &out)
	return out, err
}

// PostOrgProjectRetentionReleaseAccounts calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/retention/accounts: list returned or missed accounts for a saved retention review variant.
func (c *Client) PostOrgProjectRetentionReleaseAccounts(ctx context.Context, org string, project string, environment string, review string, req RetentionReleaseAccountsRequest) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/retention/accounts", req, &out)
	return out, err
}

// PostOrgProjectInsightRetention calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/retention: compute product analytics retention.
func (c *Client) PostOrgProjectInsightRetention(ctx context.Context, org string, project string, environment string, req InsightRetentionRequest) (InsightRetention, error) {
	var out InsightRetention
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/retention", req, &out)
	return out, err
}

// PostOrgProjectInsightRetentionAccounts calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/retention/accounts: list the customer accounts behind a retention cell.
func (c *Client) PostOrgProjectInsightRetentionAccounts(ctx context.Context, org string, project string, environment string, req any) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/retention/accounts", req, &out)
	return out, err
}

// PostOrgProjectInsightRetentionComparison calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/retention/compare: compare retention for two saved account cohorts.
func (c *Client) PostOrgProjectInsightRetentionComparison(ctx context.Context, org string, project string, environment string, req InsightRetentionComparisonRequest) (InsightRetentionComparison, error) {
	var out InsightRetentionComparison
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/retention/compare", req, &out)
	return out, err
}

// CreateOrgProjectSavedInsight calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved: save an insight.
func (c *Client) CreateOrgProjectSavedInsight(ctx context.Context, org string, project string, environment string, req SavedInsightRequest) (SavedInsight, error) {
	var out SavedInsight
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved", req, &out)
	return out, err
}

// CreateOrgProjectInsightSavedAccountCohort calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved-cohorts: save the accounts in a funnel drop-off path.
func (c *Client) CreateOrgProjectInsightSavedAccountCohort(ctx context.Context, org string, project string, environment string, req InsightSavedAccountCohortRequest) (InsightSavedAccountCohort, error) {
	var out InsightSavedAccountCohort
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved-cohorts", req, &out)
	return out, err
}

// SaveOrgProjectFunnelAlertReleaseComparison calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation}: save the displayed funnel release comparison to Release reviews.
func (c *Client) SaveOrgProjectFunnelAlertReleaseComparison(ctx context.Context, org string, project string, environment string, keyKey string, alertId string, activation string, req SaveFunnelReleaseComparisonRequest) (AnalyticsReleaseReview, error) {
	var out AnalyticsReleaseReview
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved/"+url.PathEscape(keyKey)+"/alert-history/"+url.PathEscape(alertId)+"/release-comparison/"+url.PathEscape(activation), req, &out)
	return out, err
}

// SaveOrgProjectSavedFunnelReleaseComparison calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/release-comparison/{activation}: save the displayed funnel release comparison to Release reviews.
func (c *Client) SaveOrgProjectSavedFunnelReleaseComparison(ctx context.Context, org string, project string, environment string, keyKey string, activation string, req SaveFunnelReleaseComparisonRequest) (AnalyticsReleaseReview, error) {
	var out AnalyticsReleaseReview
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved/"+url.PathEscape(keyKey)+"/release-comparison/"+url.PathEscape(activation), req, &out)
	return out, err
}

// CreateProjectAnalyticsDashboard calls POST /v1/projects/{slug}/environments/{environment}/insights/dashboards: create a named dashboard.
func (c *Client) CreateProjectAnalyticsDashboard(ctx context.Context, project string, environment string, req AnalyticsDashboardCreateRequest) (AnalyticsDashboard, error) {
	var out AnalyticsDashboard
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/dashboards", req, &out)
	return out, err
}

// PostProjectInsightEventAccounts calls POST /v1/projects/{slug}/environments/{environment}/insights/events/accounts: list the accounts behind an event trend period.
func (c *Client) PostProjectInsightEventAccounts(ctx context.Context, project string, environment string, req InsightEventAccountsRequest) (InsightEventAccountsPage, error) {
	var out InsightEventAccountsPage
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/events/accounts", req, &out)
	return out, err
}

// CompareProjectInsightTrendCohorts calls POST /v1/projects/{slug}/environments/{environment}/insights/events/compare: compare event trends for two live cohorts.
func (c *Client) CompareProjectInsightTrendCohorts(ctx context.Context, project string, environment string, req InsightTrendComparisonRequest) (InsightTrendComparison, error) {
	var out InsightTrendComparison
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/events/compare", req, &out)
	return out, err
}

// CompareProjectInsightTrendEvents calls POST /v1/projects/{slug}/environments/{environment}/insights/events/pair: compare trends for two tracked events.
func (c *Client) CompareProjectInsightTrendEvents(ctx context.Context, project string, environment string, req InsightTrendEventPairRequest) (InsightTrendComparison, error) {
	var out InsightTrendComparison
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/events/pair", req, &out)
	return out, err
}

// CompareProjectInsightTrendPeriods calls POST /v1/projects/{slug}/environments/{environment}/insights/events/periods: compare event metrics with the previous complete period.
func (c *Client) CompareProjectInsightTrendPeriods(ctx context.Context, project string, environment string, req InsightTrendPeriodRequest) (InsightTrendPeriodComparison, error) {
	var out InsightTrendPeriodComparison
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/events/periods", req, &out)
	return out, err
}

// CompareProjectInsightTrendRelease calls POST /v1/projects/{slug}/environments/{environment}/insights/events/release-comparison: compare event metrics before and after a project release.
func (c *Client) CompareProjectInsightTrendRelease(ctx context.Context, project string, environment string, req InsightTrendReleaseRequest) (InsightTrendReleaseComparison, error) {
	var out InsightTrendReleaseComparison
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/events/release-comparison", req, &out)
	return out, err
}

// PostProjectInsightFunnelAccounts calls POST /v1/projects/{slug}/environments/{environment}/insights/funnel/accounts: list the customer accounts behind a funnel step.
func (c *Client) PostProjectInsightFunnelAccounts(ctx context.Context, project string, environment string, req any) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/funnel/accounts", req, &out)
	return out, err
}

// PostProjectInsightFunnelDropOff calls POST /v1/projects/{slug}/environments/{environment}/insights/funnel/drop-off: rank first subsequent tracked events after a missed funnel step.
func (c *Client) PostProjectInsightFunnelDropOff(ctx context.Context, project string, environment string, req any) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/funnel/drop-off", req, &out)
	return out, err
}

// PostProjectInsightFunnelPeriods calls POST /v1/projects/{slug}/environments/{environment}/insights/funnel/periods: compare two periods of funnel entries.
func (c *Client) PostProjectInsightFunnelPeriods(ctx context.Context, project string, environment string, req InsightFunnelPeriodRequest) (InsightFunnelPeriodComparison, error) {
	var out InsightFunnelPeriodComparison
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/funnel/periods", req, &out)
	return out, err
}

// QueryProjectEventPaths calls POST /v1/projects/{slug}/environments/{environment}/insights/paths: explore event paths after a starting event.
func (c *Client) QueryProjectEventPaths(ctx context.Context, project string, environment string, req InsightEventPathsRequest) (InsightEventPaths, error) {
	var out InsightEventPaths
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/paths", req, &out)
	return out, err
}

// ListProjectEventPathAccounts calls POST /v1/projects/{slug}/environments/{environment}/insights/paths/accounts: list the accounts in an event path branch.
func (c *Client) ListProjectEventPathAccounts(ctx context.Context, project string, environment string, req InsightEventPathAccountsRequest) (InsightEventPathAccountsPage, error) {
	var out InsightEventPathAccountsPage
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/paths/accounts", req, &out)
	return out, err
}

// CreateFunnelReleaseReview calls POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews: capture a saved funnel or week-one account retention for a flag rollout.
func (c *Client) CreateFunnelReleaseReview(ctx context.Context, project string, environment string, req AnalyticsReleaseReviewRequest) (AnalyticsReleaseReview, error) {
	var out AnalyticsReleaseReview
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews", req, &out)
	return out, err
}

// CompareReleaseFunnelDropOff calls POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/funnel/drop-off: compare the next events of accounts that dropped off around a release.
func (c *Client) CompareReleaseFunnelDropOff(ctx context.Context, project string, environment string, review string, req any) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/funnel/drop-off", req, &out)
	return out, err
}

// ListReleaseFunnelDropOffAccounts calls POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/funnel/drop-off/accounts: list accounts in one drop-off path from a release review.
func (c *Client) ListReleaseFunnelDropOffAccounts(ctx context.Context, project string, environment string, review string, req any) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/funnel/drop-off/accounts", req, &out)
	return out, err
}

// CreateReleaseRecovery calls POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries: capture an after-release drop-off path as a fixed recovery cohort.
func (c *Client) CreateReleaseRecovery(ctx context.Context, project string, environment string, review string, req any) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries", req, &out)
	return out, err
}

// ValidateReleaseRecoveryFix calls POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation: save a comparison of the original drop-off path around the selected fix.
func (c *Client) ValidateReleaseRecoveryFix(ctx context.Context, project string, environment string, review string, recovery string, req any) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries/"+url.PathEscape(recovery)+"/validation", req, &out)
	return out, err
}

// CreateReleaseRecoveryValidationCohort calls POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts/cohort: save the post-fix affected accounts in a segment as a cohort.
func (c *Client) CreateReleaseRecoveryValidationCohort(ctx context.Context, project string, environment string, review string, recovery string, req any) (InsightSavedAccountCohort, error) {
	var out InsightSavedAccountCohort
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries/"+url.PathEscape(recovery)+"/validation/accounts/cohort", req, &out)
	return out, err
}

// PostRetentionReleaseAccounts calls POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/retention/accounts: list returned or missed accounts for a saved retention review variant.
func (c *Client) PostRetentionReleaseAccounts(ctx context.Context, project string, environment string, review string, req RetentionReleaseAccountsRequest) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/retention/accounts", req, &out)
	return out, err
}

// PostProjectInsightRetentionAccounts calls POST /v1/projects/{slug}/environments/{environment}/insights/retention/accounts: list the customer accounts behind a retention cell.
func (c *Client) PostProjectInsightRetentionAccounts(ctx context.Context, project string, environment string, req any) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/retention/accounts", req, &out)
	return out, err
}

// PostProjectInsightRetentionComparison calls POST /v1/projects/{slug}/environments/{environment}/insights/retention/compare: compare retention for two saved account cohorts.
func (c *Client) PostProjectInsightRetentionComparison(ctx context.Context, project string, environment string, req InsightRetentionComparisonRequest) (InsightRetentionComparison, error) {
	var out InsightRetentionComparison
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/retention/compare", req, &out)
	return out, err
}

// CreateProjectInsightSavedAccountCohort calls POST /v1/projects/{slug}/environments/{environment}/insights/saved-cohorts: save the accounts in a funnel drop-off path.
func (c *Client) CreateProjectInsightSavedAccountCohort(ctx context.Context, project string, environment string, req InsightSavedAccountCohortRequest) (InsightSavedAccountCohort, error) {
	var out InsightSavedAccountCohort
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved-cohorts", req, &out)
	return out, err
}

// SaveFunnelAlertReleaseComparison calls POST /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation}: save the displayed funnel release comparison to Release reviews.
func (c *Client) SaveFunnelAlertReleaseComparison(ctx context.Context, project string, environment string, keyKey string, alertId string, activation string, req SaveFunnelReleaseComparisonRequest) (AnalyticsReleaseReview, error) {
	var out AnalyticsReleaseReview
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved/"+url.PathEscape(keyKey)+"/alert-history/"+url.PathEscape(alertId)+"/release-comparison/"+url.PathEscape(activation), req, &out)
	return out, err
}

// SaveSavedFunnelReleaseComparison calls POST /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/release-comparison/{activation}: save the displayed funnel release comparison to Release reviews.
func (c *Client) SaveSavedFunnelReleaseComparison(ctx context.Context, project string, environment string, keyKey string, activation string, req SaveFunnelReleaseComparisonRequest) (AnalyticsReleaseReview, error) {
	var out AnalyticsReleaseReview
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved/"+url.PathEscape(keyKey)+"/release-comparison/"+url.PathEscape(activation), req, &out)
	return out, err
}

// UpdateOrgProjectAnalyticsDashboard calls PUT /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/dashboards/{dashboard}: replace the dashboard’s ordered report list or rename it.
func (c *Client) UpdateOrgProjectAnalyticsDashboard(ctx context.Context, org string, project string, environment string, dashboard string, req AnalyticsDashboardUpdateRequest) (AnalyticsDashboard, error) {
	var out AnalyticsDashboard
	err := c.do(ctx, http.MethodPut, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/dashboards/"+url.PathEscape(dashboard), req, &out)
	return out, err
}

// PutOrgProjectFunnelReleaseMonitor calls PUT /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/funnel-release-monitor: configure the production funnel release monitor.
func (c *Client) PutOrgProjectFunnelReleaseMonitor(ctx context.Context, org string, project string, environment string, req any) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPut, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/funnel-release-monitor", req, &out)
	return out, err
}

// SetOrgProjectReleaseRecoveryFix calls PUT /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/fix: select the fix release that starts the recovery window.
func (c *Client) SetOrgProjectReleaseRecoveryFix(ctx context.Context, org string, project string, environment string, review string, recovery string, req any) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPut, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries/"+url.PathEscape(recovery)+"/fix", req, &out)
	return out, err
}

// ScheduleOrgProjectReleaseRecoveryRetention calls PUT /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/schedule: schedule a fix retention snapshot.
func (c *Client) ScheduleOrgProjectReleaseRecoveryRetention(ctx context.Context, org string, project string, environment string, review string, recovery string, query url.Values, req any) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPut, analyticsQueryPath("/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries/"+url.PathEscape(recovery)+"/validation/retention/schedule", query), req, &out)
	return out, err
}

// SaveOrgProjectReleaseRecoveryRetentionSnapshot calls PUT /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot: save the completed fix retention comparison.
func (c *Client) SaveOrgProjectReleaseRecoveryRetentionSnapshot(ctx context.Context, org string, project string, environment string, review string, recovery string, query url.Values, req any) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPut, analyticsQueryPath("/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries/"+url.PathEscape(recovery)+"/validation/retention/snapshot", query), req, &out)
	return out, err
}

// ReplaceOrgProjectSavedInsight calls PUT /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}: replace a saved insight.
func (c *Client) ReplaceOrgProjectSavedInsight(ctx context.Context, org string, project string, environment string, keyKey string, query url.Values, req SavedInsightRequest) (SavedInsight, error) {
	var out SavedInsight
	err := c.do(ctx, http.MethodPut, analyticsQueryPath("/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved/"+url.PathEscape(keyKey), query), req, &out)
	return out, err
}

// UpdateProjectAnalyticsDashboard calls PUT /v1/projects/{slug}/environments/{environment}/insights/dashboards/{dashboard}: replace the dashboard’s ordered report list or rename it.
func (c *Client) UpdateProjectAnalyticsDashboard(ctx context.Context, project string, environment string, dashboard string, req AnalyticsDashboardUpdateRequest) (AnalyticsDashboard, error) {
	var out AnalyticsDashboard
	err := c.do(ctx, http.MethodPut, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/dashboards/"+url.PathEscape(dashboard), req, &out)
	return out, err
}

// PutFunnelReleaseMonitor calls PUT /v1/projects/{slug}/environments/{environment}/insights/funnel-release-monitor: configure the production funnel release monitor.
func (c *Client) PutFunnelReleaseMonitor(ctx context.Context, project string, environment string, req any) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPut, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/funnel-release-monitor", req, &out)
	return out, err
}

// SetReleaseRecoveryFix calls PUT /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/fix: select the fix release that starts the recovery window.
func (c *Client) SetReleaseRecoveryFix(ctx context.Context, project string, environment string, review string, recovery string, req any) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPut, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries/"+url.PathEscape(recovery)+"/fix", req, &out)
	return out, err
}

// ScheduleReleaseRecoveryRetention calls PUT /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/schedule: schedule a fix retention snapshot.
func (c *Client) ScheduleReleaseRecoveryRetention(ctx context.Context, project string, environment string, review string, recovery string, query url.Values, req any) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPut, analyticsQueryPath("/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries/"+url.PathEscape(recovery)+"/validation/retention/schedule", query), req, &out)
	return out, err
}

// SaveReleaseRecoveryRetentionSnapshot calls PUT /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot: save the completed fix retention comparison.
func (c *Client) SaveReleaseRecoveryRetentionSnapshot(ctx context.Context, project string, environment string, review string, recovery string, query url.Values, req any) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPut, analyticsQueryPath("/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/release-reviews/"+url.PathEscape(review)+"/recoveries/"+url.PathEscape(recovery)+"/validation/retention/snapshot", query), req, &out)
	return out, err
}

// ListOrgProjectDeploymentTrafficChanges calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/deployment-changes: list recent deploys a saved funnel can be compared around. app and deployment narrow the list; empty matches all.
func (c *Client) ListOrgProjectDeploymentTrafficChanges(ctx context.Context, org string, project, environment, app, deployment string) (DeploymentTrafficChangeList, error) {
	query := url.Values{}
	if app != "" {
		query.Set("app", app)
	}
	if deployment != "" {
		query.Set("deployment", deployment)
	}
	var out DeploymentTrafficChangeList
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/deployment-changes", query), nil, &out)
	return out, err
}

// CompareOrgProjectFunnelDeployment calls GET /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/deployment-comparison/{change}: compare the saved funnel before and after a deploy. Until the first day after it has had time to convert, only the pending result is set.
func (c *Client) CompareOrgProjectFunnelDeployment(ctx context.Context, org string, project, environment, keyKey, change string, query url.Values) (*FunnelDeploymentComparisonPreview, *FunnelReleaseComparisonPending, error) {
	var raw json.RawMessage
	if err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved/"+url.PathEscape(keyKey)+"/deployment-comparison/"+url.PathEscape(change), query), nil, &raw); err != nil {
		return nil, nil, err
	}
	return decodeFunnelDeployment(raw)
}

// SaveOrgProjectFunnelDeploymentComparison calls POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/insights/saved/{key}/deployment-comparison/{change}: save the displayed comparison to Release reviews.
func (c *Client) SaveOrgProjectFunnelDeploymentComparison(ctx context.Context, org string, project, environment, keyKey, change string, req SaveFunnelReleaseComparisonRequest) (AnalyticsReleaseReview, error) {
	var out AnalyticsReleaseReview
	err := c.do(ctx, http.MethodPost, "/v1/orgs/"+url.PathEscape(org)+"/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved/"+url.PathEscape(keyKey)+"/deployment-comparison/"+url.PathEscape(change), req, &out)
	return out, err
}

// ListProjectDeploymentTrafficChanges calls GET /v1/projects/{slug}/environments/{environment}/insights/deployment-changes: list recent deploys a saved funnel can be compared around. app and deployment narrow the list; empty matches all.
func (c *Client) ListProjectDeploymentTrafficChanges(ctx context.Context, project, environment, app, deployment string) (DeploymentTrafficChangeList, error) {
	query := url.Values{}
	if app != "" {
		query.Set("app", app)
	}
	if deployment != "" {
		query.Set("deployment", deployment)
	}
	var out DeploymentTrafficChangeList
	err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/deployment-changes", query), nil, &out)
	return out, err
}

// CompareProjectFunnelDeployment calls GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/deployment-comparison/{change}: compare the saved funnel before and after a deploy. Until the first day after it has had time to convert, only the pending result is set.
func (c *Client) CompareProjectFunnelDeployment(ctx context.Context, project, environment, keyKey, change string, query url.Values) (*FunnelDeploymentComparisonPreview, *FunnelReleaseComparisonPending, error) {
	var raw json.RawMessage
	if err := c.do(ctx, http.MethodGet, analyticsQueryPath("/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved/"+url.PathEscape(keyKey)+"/deployment-comparison/"+url.PathEscape(change), query), nil, &raw); err != nil {
		return nil, nil, err
	}
	return decodeFunnelDeployment(raw)
}

// SaveProjectFunnelDeploymentComparison calls POST /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/deployment-comparison/{change}: save the displayed comparison to Release reviews.
func (c *Client) SaveProjectFunnelDeploymentComparison(ctx context.Context, project, environment, keyKey, change string, req SaveFunnelReleaseComparisonRequest) (AnalyticsReleaseReview, error) {
	var out AnalyticsReleaseReview
	err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/environments/"+url.PathEscape(environment)+"/insights/saved/"+url.PathEscape(keyKey)+"/deployment-comparison/"+url.PathEscape(change), req, &out)
	return out, err
}

// decodeFunnelDeployment tells a comparison from the 202 body, which only has
// ready_at.
func decodeFunnelDeployment(raw json.RawMessage) (*FunnelDeploymentComparisonPreview, *FunnelReleaseComparisonPending, error) {
	var pending FunnelReleaseComparisonPending
	if err := json.Unmarshal(raw, &pending); err != nil {
		return nil, nil, err
	}
	if !pending.ReadyAt.IsZero() {
		return nil, &pending, nil
	}
	var out FunnelDeploymentComparisonPreview
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, nil, err
	}
	return &out, nil, nil
}
