package api

import (
	"context"
	"net/url"
)

// CreateSandboxCheckpoint checkpoints a running session (ADR-20261209094558
// §1). The checkpoint is saving until its capture is in object storage;
// read it with GetSandboxCheckpoint to see it ready.
func (c *Client) CreateSandboxCheckpoint(ctx context.Context, sandboxID string, req CreateSandboxCheckpointRequest) (SandboxCheckpoint, error) {
	var out SandboxCheckpoint
	return out, c.do(ctx, "POST", "/v1/sandboxes/"+url.PathEscape(sandboxID)+"/checkpoints", req, &out)
}

// ListSandboxCheckpoints lists the account's checkpoints, newest first.
func (c *Client) ListSandboxCheckpoints(ctx context.Context) (SandboxCheckpointList, error) {
	var out SandboxCheckpointList
	return out, c.do(ctx, "GET", "/v1/sandbox-checkpoints", nil, &out)
}

// GetSandboxCheckpoint reads one checkpoint by id or name.
func (c *Client) GetSandboxCheckpoint(ctx context.Context, ref string) (SandboxCheckpoint, error) {
	var out SandboxCheckpoint
	return out, c.do(ctx, "GET", "/v1/sandbox-checkpoints/"+url.PathEscape(ref), nil, &out)
}

// DeleteSandboxCheckpoint deletes a checkpoint by id or name; sessions
// already started from it keep running.
func (c *Client) DeleteSandboxCheckpoint(ctx context.Context, ref string) error {
	return c.do(ctx, "DELETE", "/v1/sandbox-checkpoints/"+url.PathEscape(ref), nil, nil)
}

// StartSandboxCheckpoint starts req.Count sessions from a ready checkpoint.
func (c *Client) StartSandboxCheckpoint(ctx context.Context, ref string, req StartSandboxCheckpointRequest) (StartSandboxCheckpointResponse, error) {
	var out StartSandboxCheckpointResponse
	return out, c.do(ctx, "POST", "/v1/sandbox-checkpoints/"+url.PathEscape(ref)+"/start", req, &out)
}
