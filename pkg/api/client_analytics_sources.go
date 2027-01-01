package api

import (
	"context"
	"net/http"
	"net/url"
)

// Analytics event sources (ADR 20261205221000 §1, §4).

// RegisterProjectInsightEventNames registers event names and property keys,
// so events of visitors who have not signed up can use them.
func (c *Client) RegisterProjectInsightEventNames(ctx context.Context, project, environment string, req RegisterInsightEventNamesRequest) (InsightEventNamesRegistered, error) {
	var out InsightEventNamesRegistered
	err := c.do(ctx, http.MethodPost, insightsPath(project, environment)+"/event-names", req, &out)
	return out, err
}

// ListProjectAnalyticsIngestKeys lists an environment's active ingest keys.
func (c *Client) ListProjectAnalyticsIngestKeys(ctx context.Context, project, environment string) (AnalyticsIngestKeyList, error) {
	var out AnalyticsIngestKeyList
	err := c.do(ctx, http.MethodGet, insightsPath(project, environment)+"/keys", nil, &out)
	return out, err
}

// CreateProjectAnalyticsIngestKey creates an ingest key; the response holds
// the key once.
func (c *Client) CreateProjectAnalyticsIngestKey(ctx context.Context, project, environment string, req CreateAnalyticsIngestKeyRequest) (AnalyticsIngestKey, error) {
	var out AnalyticsIngestKey
	err := c.do(ctx, http.MethodPost, insightsPath(project, environment)+"/keys", req, &out)
	return out, err
}

// RevokeProjectAnalyticsIngestKey revokes an ingest key by ID.
func (c *Client) RevokeProjectAnalyticsIngestKey(ctx context.Context, project, environment, id string) error {
	return c.do(ctx, http.MethodDelete, insightsPath(project, environment)+"/keys/"+url.PathEscape(id), nil, nil)
}

// GetProjectAnalyticsSettings reads an environment's analytics settings.
func (c *Client) GetProjectAnalyticsSettings(ctx context.Context, project, environment string) (AnalyticsSettings, error) {
	var out AnalyticsSettings
	err := c.do(ctx, http.MethodGet, insightsPath(project, environment)+"/settings", nil, &out)
	return out, err
}

// UpdateProjectAnalyticsSettings changes an environment's analytics
// settings.
func (c *Client) UpdateProjectAnalyticsSettings(ctx context.Context, project, environment string, req UpdateAnalyticsSettingsRequest) (AnalyticsSettings, error) {
	var out AnalyticsSettings
	err := c.do(ctx, http.MethodPatch, insightsPath(project, environment)+"/settings", req, &out)
	return out, err
}
