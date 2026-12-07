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

// SecretHistoryPurgeResponse reports a history purge: how many retained
// earlier values of one key were destroyed. The key's current value is left
// as it is (ADR-20261128195037, amendment 2026-12-07).
type SecretHistoryPurgeResponse struct {
	Key string `json:"key"`
	// Scope is the deployment scope of an app key; empty for a group key.
	Scope string `json:"scope,omitempty"`
	// Group names the secret group of a group key; empty for an app key.
	Group  string `json:"group,omitempty"`
	Purged int64  `json:"purged"`
	// ProjectEnvironment names the app's project environment when it also
	// shares the key: its earlier values are retained apart, and this purge
	// does not reach them.
	ProjectEnvironment string `json:"project_environment,omitempty"`
}

// PurgeAppSecretHistory destroys every retained earlier value of an app
// secret and keeps its current value, so a leaked value can be removed after
// a rotation without deleting the key the app still reads.
func (c *Client) PurgeAppSecretHistory(ctx context.Context, slug, key, scope string) (SecretHistoryPurgeResponse, error) {
	var out SecretHistoryPurgeResponse
	path := "/v1/apps/" + url.PathEscape(slug) + "/secrets/" + url.PathEscape(key) + "/versions"
	if scope != "" {
		path += "?scope=" + url.QueryEscape(scope)
	}
	return out, c.do(ctx, http.MethodDelete, path, nil, &out)
}
