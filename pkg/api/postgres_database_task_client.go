// adr: 20261204214006 — SQL on a database no app is bound to runs as a
// database task.
package api

import (
	"context"
	"net/http"
	"net/url"
)

// CreatePostgresDatabaseTask admits a database task on a database no app is
// bound to. The response carries the one-time attach credential the script
// travels over.
func (c *Client) CreatePostgresDatabaseTask(ctx context.Context, id string, req CreatePostgresDatabaseTaskRequest) (PostgresDatabaseTaskResponse, error) {
	return c.createPostgresDatabaseTask(ctx, "/v1/postgres", id, req)
}

// CreateOrgPostgresDatabaseTask is CreatePostgresDatabaseTask on an
// organization's database.
func (c *Client) CreateOrgPostgresDatabaseTask(ctx context.Context, org, id string, req CreatePostgresDatabaseTaskRequest) (PostgresDatabaseTaskResponse, error) {
	return c.createPostgresDatabaseTask(ctx, orgPostgresPath(org), id, req)
}

// GetPostgresDatabaseTask returns one database task, without its attach
// credential.
func (c *Client) GetPostgresDatabaseTask(ctx context.Context, id, taskID string) (PostgresDatabaseTaskResponse, error) {
	return c.getPostgresDatabaseTask(ctx, "/v1/postgres", id, taskID)
}

// GetOrgPostgresDatabaseTask is GetPostgresDatabaseTask on an
// organization's database.
func (c *Client) GetOrgPostgresDatabaseTask(ctx context.Context, org, id, taskID string) (PostgresDatabaseTaskResponse, error) {
	return c.getPostgresDatabaseTask(ctx, orgPostgresPath(org), id, taskID)
}

func (c *Client) createPostgresDatabaseTask(ctx context.Context, prefix, id string, req CreatePostgresDatabaseTaskRequest) (PostgresDatabaseTaskResponse, error) {
	var out PostgresDatabaseTaskResponse
	// No Idempotency-Key: net/http replays a request that carries one after
	// an early connection failure, and the replay would meet the first
	// attempt's task (409) without ever seeing its one-time attach token.
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, prefix+"/databases/"+url.PathEscape(id)+"/tasks", req, &out)
	return out, err
}

func (c *Client) getPostgresDatabaseTask(ctx context.Context, prefix, id, taskID string) (PostgresDatabaseTaskResponse, error) {
	var out PostgresDatabaseTaskResponse
	err := c.do(ctx, http.MethodGet, prefix+"/databases/"+url.PathEscape(id)+"/tasks/"+url.PathEscape(taskID), nil, &out)
	return out, err
}
