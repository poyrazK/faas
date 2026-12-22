package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// Product analytics client (ADR 20261117084505 §4).

func insightsPath(project, environment string) string {
	return "/v1/projects/" + url.PathEscape(project) + "/environments/" + url.PathEscape(environment) + "/insights"
}

// ProjectInsightEvents reads an event series; query holds event, from,
// until, interval, unit, by and repeated where=KEY:VALUE parameters.
func (c *Client) ProjectInsightEvents(ctx context.Context, project, environment string, query url.Values) (InsightEventSeries, error) {
	var out InsightEventSeries
	err := c.do(ctx, http.MethodGet, insightsPath(project, environment)+"/events?"+query.Encode(), nil, &out)
	return out, err
}

// ProjectInsightFunnel runs a funnel.
func (c *Client) ProjectInsightFunnel(ctx context.Context, project, environment string, req InsightFunnelRequest) (InsightFunnel, error) {
	var out InsightFunnel
	err := c.do(ctx, http.MethodPost, insightsPath(project, environment)+"/funnel", req, &out)
	return out, err
}

// ProjectInsightRetention runs a retention query.
func (c *Client) ProjectInsightRetention(ctx context.Context, project, environment string, req InsightRetentionRequest) (InsightRetention, error) {
	var out InsightRetention
	err := c.do(ctx, http.MethodPost, insightsPath(project, environment)+"/retention", req, &out)
	return out, err
}

// ProjectInsightRequests reads requests, server errors and p95 latency by
// flag value; query holds flag, from and until.
func (c *Client) ProjectInsightRequests(ctx context.Context, project, environment string, query url.Values) (InsightRequests, error) {
	var out InsightRequests
	err := c.do(ctx, http.MethodGet, insightsPath(project, environment)+"/requests?"+query.Encode(), nil, &out)
	return out, err
}

// Cohorts (ADR 20261119102741 §3).

func cohortsPath(project, environment string) string {
	return "/v1/projects/" + url.PathEscape(project) + "/environments/" + url.PathEscape(environment) + "/cohorts"
}

// ListProjectInsightCohorts lists an environment's cohorts.
func (c *Client) ListProjectInsightCohorts(ctx context.Context, project, environment string) (InsightCohortList, error) {
	var out InsightCohortList
	err := c.do(ctx, http.MethodGet, cohortsPath(project, environment), nil, &out)
	return out, err
}

// CreateProjectInsightCohort saves a cohort; Gregale computes its members
// on the next reconciler pass.
func (c *Client) CreateProjectInsightCohort(ctx context.Context, project, environment string, req InsightCohortRequest) (InsightCohort, error) {
	var out InsightCohort
	err := c.do(ctx, http.MethodPost, cohortsPath(project, environment), req, &out)
	return out, err
}

// GetProjectInsightCohort reads one cohort.
func (c *Client) GetProjectInsightCohort(ctx context.Context, project, environment, key string) (InsightCohort, error) {
	var out InsightCohort
	err := c.do(ctx, http.MethodGet, cohortsPath(project, environment)+"/"+url.PathEscape(key), nil, &out)
	return out, err
}

// DeleteProjectInsightCohort deletes a cohort; rules that target it stop
// matching its customers.
func (c *Client) DeleteProjectInsightCohort(ctx context.Context, project, environment, key string) error {
	return c.do(ctx, http.MethodDelete, cohortsPath(project, environment)+"/"+url.PathEscape(key), nil, nil)
}

// Saved insights (ADR-20261122190000).

func savedInsightsPath(project, environment string) string {
	return insightsPath(project, environment) + "/saved"
}

// ListProjectSavedInsights lists an environment's saved insights.
func (c *Client) ListProjectSavedInsights(ctx context.Context, project, environment string) (SavedInsightList, error) {
	var out SavedInsightList
	err := c.do(ctx, http.MethodGet, savedInsightsPath(project, environment), nil, &out)
	return out, err
}

// SaveProjectInsight creates a saved insight, or replaces the one with
// req.Key when replace is set.
func (c *Client) SaveProjectInsight(ctx context.Context, project, environment string, req SavedInsightRequest, replace bool) (SavedInsight, error) {
	var out SavedInsight
	if replace {
		err := c.do(ctx, http.MethodPut, savedInsightsPath(project, environment)+"/"+url.PathEscape(req.Key), req, &out)
		return out, err
	}
	err := c.do(ctx, http.MethodPost, savedInsightsPath(project, environment), req, &out)
	return out, err
}

// GetProjectSavedInsight reads one saved insight and its last scheduled run.
func (c *Client) GetProjectSavedInsight(ctx context.Context, project, environment, key string) (SavedInsight, error) {
	var out SavedInsight
	err := c.do(ctx, http.MethodGet, savedInsightsPath(project, environment)+"/"+url.PathEscape(key), nil, &out)
	return out, err
}

// GetProjectSavedRetentionAlert reads the comparison saved when a retention alert fired.
func (c *Client) GetProjectSavedRetentionAlert(ctx context.Context, project, environment, key, id string) (RetentionAlertSnapshot, error) {
	return c.getSavedRetentionAlert(ctx, savedInsightsPath(project, environment), key, id)
}

// GetOrgProjectSavedRetentionAlert reads the comparison for an organization project.
func (c *Client) GetOrgProjectSavedRetentionAlert(ctx context.Context, org, project, environment, key, id string) (RetentionAlertSnapshot, error) {
	return c.getSavedRetentionAlert(ctx, orgSavedInsightsPath(org, project, environment), key, id)
}

func (c *Client) getSavedRetentionAlert(ctx context.Context, path, key, id string) (RetentionAlertSnapshot, error) {
	var out RetentionAlertSnapshot
	err := c.do(ctx, http.MethodGet, savedRetentionAlertPath(path, key, id), nil, &out)
	return out, err
}

func orgSavedInsightsPath(org, project, environment string) string {
	return orgInsightsPath(org, project, environment) + "/saved"
}

func orgInsightsPath(org, project, environment string) string {
	return orgProjectPath(org) + "/" + url.PathEscape(project) + "/environments/" + url.PathEscape(environment) + "/insights"
}

func savedRetentionAlertPath(path, key, id string) string {
	return path + "/" + url.PathEscape(key) + "/retention-alert-history/" + url.PathEscape(id)
}

// ListProjectSavedRetentionMissedAccounts lists one saved segment's missed accounts.
func (c *Client) ListProjectSavedRetentionMissedAccounts(ctx context.Context, project, environment, key, id string, segment int, after string) (RetentionAlertAccountsPage, error) {
	return c.listSavedRetentionMissedAccounts(ctx, savedInsightsPath(project, environment), key, id, segment, after)
}

// ListOrgProjectSavedRetentionMissedAccounts lists missed accounts for an organization project.
func (c *Client) ListOrgProjectSavedRetentionMissedAccounts(ctx context.Context, org, project, environment, key, id string, segment int, after string) (RetentionAlertAccountsPage, error) {
	return c.listSavedRetentionMissedAccounts(ctx, orgSavedInsightsPath(org, project, environment), key, id, segment, after)
}

func (c *Client) listSavedRetentionMissedAccounts(ctx context.Context, path, key, id string, segment int, after string) (RetentionAlertAccountsPage, error) {
	path = savedRetentionAlertPath(path, key, id) + "/segments/" + strconv.Itoa(segment) + "/missed-accounts"
	if after != "" {
		path += "?" + url.Values{"after": {after}}.Encode()
	}
	var out RetentionAlertAccountsPage
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

// SaveProjectRetentionFollowUpCohort captures the saved missed accounts as a reusable cohort.
func (c *Client) SaveProjectRetentionFollowUpCohort(ctx context.Context, project, environment, key, alertID string, segment int, req SaveRetentionFollowUpRequest) (InsightSavedAccountCohort, error) {
	return c.saveRetentionFollowUpCohort(ctx, savedInsightsPath(project, environment), key, alertID, segment, req)
}

// SaveOrgProjectRetentionFollowUpCohort captures a follow-up cohort in an organization project.
func (c *Client) SaveOrgProjectRetentionFollowUpCohort(ctx context.Context, org, project, environment, key, alertID string, segment int, req SaveRetentionFollowUpRequest) (InsightSavedAccountCohort, error) {
	return c.saveRetentionFollowUpCohort(ctx, orgSavedInsightsPath(org, project, environment), key, alertID, segment, req)
}

func (c *Client) saveRetentionFollowUpCohort(ctx context.Context, path, key, id string, segment int, req SaveRetentionFollowUpRequest) (InsightSavedAccountCohort, error) {
	var out InsightSavedAccountCohort
	path = savedRetentionAlertPath(path, key, id) + "/segments/" + strconv.Itoa(segment) + "/follow-up-cohort"
	err := c.do(ctx, http.MethodPost, path, req, &out)
	return out, err
}

// GetProjectRetentionFollowUp reads return counts for a saved follow-up cohort.
func (c *Client) GetProjectRetentionFollowUp(ctx context.Context, project, environment, cohortID string) (RetentionFollowUpProgress, error) {
	return c.getRetentionFollowUp(ctx, insightsPath(project, environment), cohortID)
}

// GetOrgProjectRetentionFollowUp reads return counts in an organization project.
func (c *Client) GetOrgProjectRetentionFollowUp(ctx context.Context, org, project, environment, cohortID string) (RetentionFollowUpProgress, error) {
	return c.getRetentionFollowUp(ctx, orgInsightsPath(org, project, environment), cohortID)
}

func (c *Client) getRetentionFollowUp(ctx context.Context, path, id string) (RetentionFollowUpProgress, error) {
	var out RetentionFollowUpProgress
	err := c.do(ctx, http.MethodGet, path+"/saved-cohorts/"+url.PathEscape(id)+"/retention-follow-up", nil, &out)
	return out, err
}

// RunProjectSavedInsight runs a saved insight over its range now.
func (c *Client) RunProjectSavedInsight(ctx context.Context, project, environment, key string) (SavedInsightResult, error) {
	var out SavedInsightResult
	err := c.do(ctx, http.MethodGet, savedInsightsPath(project, environment)+"/"+url.PathEscape(key)+"/run", nil, &out)
	return out, err
}

// DeleteProjectSavedInsight deletes a saved insight; its digests and alert
// stop.
func (c *Client) DeleteProjectSavedInsight(ctx context.Context, project, environment, key string) error {
	return c.do(ctx, http.MethodDelete, savedInsightsPath(project, environment)+"/"+url.PathEscape(key), nil, nil)
}

// RefreshProjectInsightCohort asks for the cohort to be recomputed now.
// UpdateProjectInsightCohort changes a cohort's settings: today, whether it
// publishes membership events.
func (c *Client) UpdateProjectInsightCohort(ctx context.Context, project, environment, key string, req InsightCohortUpdate) (InsightCohort, error) {
	var out InsightCohort
	err := c.do(ctx, http.MethodPatch, cohortsPath(project, environment)+"/"+url.PathEscape(key), req, &out)
	return out, err
}

func (c *Client) RefreshProjectInsightCohort(ctx context.Context, project, environment, key string) (InsightCohort, error) {
	var out InsightCohort
	err := c.do(ctx, http.MethodPost, cohortsPath(project, environment)+"/"+url.PathEscape(key)+"/refresh", nil, &out)
	return out, err
}
