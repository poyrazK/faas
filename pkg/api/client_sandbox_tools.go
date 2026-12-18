package api

import (
	"context"
	"net/url"
	"strconv"
)

// PublishSandboxTool publishes the session's disk as the next version of a
// sandbox tool (ADR-20261218142233); the version starts publishing.
func (c *Client) PublishSandboxTool(ctx context.Context, req PublishSandboxToolRequest) (PublishSandboxToolResponse, error) {
	var out PublishSandboxToolResponse
	return out, c.do(ctx, "POST", "/v1/sandbox-tools", req, &out)
}

// ListSandboxTools lists the account's sandbox tools.
func (c *Client) ListSandboxTools(ctx context.Context) (ListSandboxToolsResponse, error) {
	var out ListSandboxToolsResponse
	return out, c.do(ctx, "GET", "/v1/sandbox-tools", nil, &out)
}

// GetSandboxTool reads one tool and its versions, newest first.
func (c *Client) GetSandboxTool(ctx context.Context, name string) (SandboxTool, error) {
	var out SandboxTool
	return out, c.do(ctx, "GET", "/v1/sandbox-tools/"+url.PathEscape(name), nil, &out)
}

// GetSandboxToolVersion reads version n of a tool.
func (c *Client) GetSandboxToolVersion(ctx context.Context, name string, n int) (SandboxToolVersion, error) {
	var out SandboxToolVersion
	return out, c.do(ctx, "GET", "/v1/sandbox-tools/"+url.PathEscape(name)+"/versions/"+strconv.Itoa(n), nil, &out)
}

// DeleteSandboxTool deletes a tool and all its versions.
func (c *Client) DeleteSandboxTool(ctx context.Context, name string) error {
	return c.do(ctx, "DELETE", "/v1/sandbox-tools/"+url.PathEscape(name), nil, nil)
}
