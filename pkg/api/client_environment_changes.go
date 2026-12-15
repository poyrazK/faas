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

func orgEnvironmentChangesPath(orgSlug, projectSlug, environmentSlug string) string {
	return orgProjectPath(orgSlug) + "/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(environmentSlug) + "/changes"
}

func decideVerb(approve bool) string {
	if approve {
		return "/approve"
	}
	return "/reject"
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

// DecideEnvironmentChange approves or rejects a held change. An owner or
// admin decides in person (a session or their own CLI login); a rejection
// needs a comment.
func (c *Client) DecideEnvironmentChange(ctx context.Context, projectSlug, environmentSlug, id string, approve bool, comment string) (DecideEnvironmentChangeResponse, error) {
	var out DecideEnvironmentChangeResponse
	path := environmentChangesPath(projectSlug, environmentSlug) + "/" + url.PathEscape(id) + decideVerb(approve)
	return out, c.do(ctx, http.MethodPost, path, DecideEnvironmentChangeRequest{Comment: comment}, &out)
}

// ListOrgEnvironmentChanges lists the changes held in a protected
// environment of a project in the named organization, newest first.
func (c *Client) ListOrgEnvironmentChanges(ctx context.Context, orgSlug, projectSlug, environmentSlug string, limit int) (ListEnvironmentChangesResponse, error) {
	var out ListEnvironmentChangesResponse
	path := orgEnvironmentChangesPath(orgSlug, projectSlug, environmentSlug)
	if limit > 0 {
		path += "?limit=" + strconv.Itoa(limit)
	}
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// GetOrgEnvironmentChange reads one held change of a project in the named
// organization.
func (c *Client) GetOrgEnvironmentChange(ctx context.Context, orgSlug, projectSlug, environmentSlug, id string) (EnvironmentChange, error) {
	var out EnvironmentChange
	path := orgEnvironmentChangesPath(orgSlug, projectSlug, environmentSlug) + "/" + url.PathEscape(id)
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// ApproveOrgEnvironmentChange approves a held change of a project in the
// named organization.
func (c *Client) ApproveOrgEnvironmentChange(ctx context.Context, orgSlug, projectSlug, environmentSlug, id, comment string) (DecideEnvironmentChangeResponse, error) {
	return c.decideOrgEnvironmentChange(ctx, orgSlug, projectSlug, environmentSlug, id, true, comment)
}

// RejectOrgEnvironmentChange rejects a held change of a project in the named
// organization; comment says why.
func (c *Client) RejectOrgEnvironmentChange(ctx context.Context, orgSlug, projectSlug, environmentSlug, id, comment string) (DecideEnvironmentChangeResponse, error) {
	return c.decideOrgEnvironmentChange(ctx, orgSlug, projectSlug, environmentSlug, id, false, comment)
}

func (c *Client) decideOrgEnvironmentChange(ctx context.Context, orgSlug, projectSlug, environmentSlug, id string, approve bool, comment string) (DecideEnvironmentChangeResponse, error) {
	var out DecideEnvironmentChangeResponse
	path := orgEnvironmentChangesPath(orgSlug, projectSlug, environmentSlug) + "/" + url.PathEscape(id) + decideVerb(approve)
	return out, c.do(ctx, http.MethodPost, path, DecideEnvironmentChangeRequest{Comment: comment}, &out)
}

// ApproveEnvironmentChange approves a held change.
func (c *Client) ApproveEnvironmentChange(ctx context.Context, projectSlug, environmentSlug, id, comment string) (DecideEnvironmentChangeResponse, error) {
	return c.DecideEnvironmentChange(ctx, projectSlug, environmentSlug, id, true, comment)
}

// RejectEnvironmentChange rejects a held change; comment says why.
func (c *Client) RejectEnvironmentChange(ctx context.Context, projectSlug, environmentSlug, id, comment string) (DecideEnvironmentChangeResponse, error) {
	return c.DecideEnvironmentChange(ctx, projectSlug, environmentSlug, id, false, comment)
}
