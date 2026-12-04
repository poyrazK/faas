package api

import (
	"context"
	"net/url"
)

func postgresChangesPath(slug string, deployment ...string) string {
	path := "/v1/apps/" + url.PathEscape(slug) + "/postgres-changes"
	if len(deployment) != 0 && deployment[0] != "" {
		path += "?" + (url.Values{"deployment_id": {deployment[0]}}).Encode()
	}
	return path
}

// PutPostgresChanges declares the app's Postgres change capture.
func (c *Client) PutPostgresChanges(ctx context.Context, slug string, req PutPostgresChangesRequest, deployment ...string) (PostgresChangesResponse, error) {
	var out PostgresChangesResponse
	err := c.do(ctx, "PUT", postgresChangesPath(slug, deployment...), req, &out)
	return out, err
}

// GetPostgresChanges reads the app's Postgres change capture.
func (c *Client) GetPostgresChanges(ctx context.Context, slug string) (PostgresChangesResponse, error) {
	var out PostgresChangesResponse
	err := c.do(ctx, "GET", postgresChangesPath(slug), nil, &out)
	return out, err
}

// DeletePostgresChanges stops the app's Postgres change capture.
func (c *Client) DeletePostgresChanges(ctx context.Context, slug string, deployment ...string) error {
	return c.do(ctx, "DELETE", postgresChangesPath(slug, deployment...), nil, nil)
}

// PutPostgresChangesConnection stores the relay login a BYO install created.
func (c *Client) PutPostgresChangesConnection(ctx context.Context, slug, connection string) error {
	return c.do(ctx, "PUT", postgresChangesPath(slug)+"/connection", map[string]string{"connection_url": connection}, nil)
}

// CompletePostgresChangesInstall activates the capture already installed in
// the owner database. A running relay login can be kept by omitting connection.
func (c *Client) CompletePostgresChangesInstall(ctx context.Context, slug, captureID, connection string) error {
	body := map[string]string{"capture_id": captureID}
	if connection != "" {
		body["connection_url"] = connection
	}
	return c.do(ctx, "PUT", postgresChangesPath(slug)+"/connection", body, nil)
}
