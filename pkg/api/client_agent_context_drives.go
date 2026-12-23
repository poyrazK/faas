package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// Agent contexts (ADR-20261027090019): declarations, builds and versions.

const agentContextDrivesPath = "/v1/agent-contexts"

func agentContextDrivePath(name string, tail ...string) string {
	p := agentContextDrivesPath + "/" + url.PathEscape(name)
	for _, t := range tail {
		p += "/" + t
	}
	return p
}

// CreateAgentContextDrive declares an agent context and requests its first build.
func (c *Client) CreateAgentContextDrive(ctx context.Context, req CreateAgentContextRequest) (AgentContext, error) {
	var out AgentContext
	return out, c.do(ctx, http.MethodPost, agentContextDrivesPath, req, &out)
}

// ListAgentContextDrives lists the account's agent contexts.
func (c *Client) ListAgentContextDrives(ctx context.Context) (AgentContextDriveList, error) {
	var out AgentContextDriveList
	return out, c.do(ctx, http.MethodGet, agentContextDrivesPath, nil, &out)
}

// GetAgentContextDrive returns one agent context with its newest version and build.
func (c *Client) GetAgentContextDrive(ctx context.Context, name string) (AgentContext, error) {
	var out AgentContext
	return out, c.do(ctx, http.MethodGet, agentContextDrivePath(name), nil, &out)
}

// PatchAgentContextDrive changes an agent context.
func (c *Client) PatchAgentContextDrive(ctx context.Context, name string, req PatchAgentContextRequest) (AgentContext, error) {
	var out AgentContext
	return out, c.do(ctx, http.MethodPatch, agentContextDrivePath(name), req, &out)
}

// DeleteAgentContextDrive deletes an agent context.
func (c *Client) DeleteAgentContextDrive(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodDelete, agentContextDrivePath(name), nil, nil)
}

// BuildAgentContextDrive requests a build, or returns the open one.
func (c *Client) BuildAgentContextDrive(ctx context.Context, name string) (AgentContextBuild, error) {
	var out AgentContextBuild
	return out, c.do(ctx, http.MethodPost, agentContextDrivePath(name, "builds"), struct{}{}, &out)
}

// ListAgentContextDriveBuilds lists a context's newest builds; limit 0 is the default.
func (c *Client) ListAgentContextDriveBuilds(ctx context.Context, name string, limit int) (AgentContextBuildList, error) {
	p := agentContextDrivePath(name, "builds")
	if limit > 0 {
		p += "?limit=" + strconv.Itoa(limit)
	}
	var out AgentContextBuildList
	return out, c.do(ctx, http.MethodGet, p, nil, &out)
}

// ListAgentContextDriveVersions lists a context's versions, newest first.
func (c *Client) ListAgentContextDriveVersions(ctx context.Context, name string) (AgentContextDriveVersionList, error) {
	var out AgentContextDriveVersionList
	return out, c.do(ctx, http.MethodGet, agentContextDrivePath(name, "versions"), nil, &out)
}
