package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

func environmentChangesPath(projectSlug, environmentSlug string) string {
	return "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(environmentSlug) + "/changes"
}

// ListEnvironmentChanges lists the changes held in a protected environment,
// newest first. limit 0 asks for the most the server returns.
func (c *Client) ListEnvironmentChanges(ctx context.Context, projectSlug, environmentSlug string, limit int) (ListEnvironmentChangesResponse, error) {
	var out ListEnvironmentChangesResponse
	path := environmentChangesPath(projectSlug, environmentSlug)
	if limit > 0 {
		path += "?limit=" + strconv.Itoa(limit)
	}
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// GetEnvironmentChange reads one held change.
func (c *Client) GetEnvironmentChange(ctx context.Context, projectSlug, environmentSlug, id string) (EnvironmentChange, error) {
	var out EnvironmentChange
	path := environmentChangesPath(projectSlug, environmentSlug) + "/" + url.PathEscape(id)
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// DecideEnvironmentChange approves or rejects a held change. Deciding needs
// a signed-in owner or admin; a rejection needs a comment.
func (c *Client) DecideEnvironmentChange(ctx context.Context, projectSlug, environmentSlug, id string, approve bool, comment string) (DecideEnvironmentChangeResponse, error) {
	var out DecideEnvironmentChangeResponse
	verb := "/reject"
	if approve {
		verb = "/approve"
	}
	path := environmentChangesPath(projectSlug, environmentSlug) + "/" + url.PathEscape(id) + verb
	return out, c.do(ctx, http.MethodPost, path, DecideEnvironmentChangeRequest{Comment: comment}, &out)
}
