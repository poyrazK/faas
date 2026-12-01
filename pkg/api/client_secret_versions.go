package api

import (
	"context"
	"net/http"
	"net/url"
)

// UndoAppSecret restores the newest retained earlier value of a sealed secret
// (ADR-20261128195037 §2) as a config rollback, and returns that rollback.
func (c *Client) UndoAppSecret(ctx context.Context, slug, key, scope string) (ConfigRollbackResponse, error) {
	var out ConfigRollbackResponse
	path := c.configWriteQuery("/v1/apps/"+url.PathEscape(slug)+"/secrets/"+url.PathEscape(key)+"/undo", scope)
	return out, c.do(ctx, http.MethodPost, path, nil, &out)
}

// UnsetSecretPurgingHistory deletes a secret and every retained earlier value
// of it, returning the runtime acknowledgement snapshot.
func (c *Client) UnsetSecretPurgingHistory(ctx context.Context, slug, key, scope string) (AppSecretRevocationResponse, error) {
	return c.WithPurgeHistory().UnsetSecretWithScopeAndStatus(ctx, slug, key, scope)
}
