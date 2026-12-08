package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// Analytics export (ADR 20261205221000 §5).

// AnalyticsExportQuery selects a page of exported events; empty fields use
// the server's defaults.
type AnalyticsExportQuery struct {
	From, Until, Event, Cursor string
}

// ExportProjectAnalyticsEvents writes one NDJSON page of an environment's
// events to dst and returns the next page's cursor ("" on the last page).
func (c *Client) ExportProjectAnalyticsEvents(ctx context.Context, project, environment string, q AnalyticsExportQuery, dst io.Writer) (string, error) {
	v := url.Values{}
	for k, val := range map[string]string{"from": q.From, "until": q.Until, "event": q.Event, "cursor": q.Cursor} {
		if val != "" {
			v.Set(k, val)
		}
	}
	path := insightsPath(project, environment) + "/export"
	if len(v) > 0 {
		path += "?" + v.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return "", err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	clone := *c.http
	clone.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := clone.Do(req)
	if err != nil {
		return "", fmt.Errorf("could not reach the API: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, err := readBoundedResponse(resp, maxResponseBodyBytes)
		if err != nil {
			return "", err
		}
		return "", apiErrorFromResponse(resp, data)
	}
	if _, err := io.Copy(dst, resp.Body); err != nil {
		return "", err
	}
	return resp.Header.Get(AnalyticsExportNextCursorHeader), nil
}

// ListProjectAnalyticsExportDestinations lists an environment's export
// destinations.
func (c *Client) ListProjectAnalyticsExportDestinations(ctx context.Context, project, environment string) (AnalyticsExportDestinationList, error) {
	var out AnalyticsExportDestinationList
	err := c.do(ctx, http.MethodGet, insightsPath(project, environment)+"/export/destinations", nil, &out)
	return out, err
}

// CreateProjectAnalyticsExportDestination creates a bucket or webhook
// export; a webhook's signing secret is in the response once.
func (c *Client) CreateProjectAnalyticsExportDestination(ctx context.Context, project, environment string, req CreateAnalyticsExportDestinationRequest) (AnalyticsExportDestination, error) {
	var out AnalyticsExportDestination
	err := c.do(ctx, http.MethodPost, insightsPath(project, environment)+"/export/destinations", req, &out)
	return out, err
}

// DeleteProjectAnalyticsExportDestination deletes an export destination by
// name.
func (c *Client) DeleteProjectAnalyticsExportDestination(ctx context.Context, project, environment, name string) error {
	return c.do(ctx, http.MethodDelete, insightsPath(project, environment)+"/export/destinations/"+url.PathEscape(name), nil, nil)
}
