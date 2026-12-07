// adr: 20261130214124
package api

import (
	"context"
	"net/http"
	"net/url"
)

// SecretGroupValueVersion is one retained earlier value of a group key
// (ADR-20261130214124 §7): metadata only, never the value.
type SecretGroupValueVersion struct {
	Version   int64  `json:"version"`
	Kid       string `json:"kid"`
	ValueHash string `json:"value_hash"`
	// ReplacedBy is "set" when a new value replaced it and "delete" when the
	// key was removed.
	ReplacedBy string `json:"replaced_by"`
	ReplacedAt string `json:"replaced_at"`
}

// SecretGroupValueVersionsResponse lists one key's retained earlier values,
// newest first. Current is the key's live value, absent once it is unset.
type SecretGroupValueVersionsResponse struct {
	Group    string                    `json:"group"`
	Key      string                    `json:"key"`
	Current  *SecretGroupValue         `json:"current,omitempty"`
	Versions []SecretGroupValueVersion `json:"versions"`
}

// SecretGroupValueUndoResponse is the key after an undo, and the retained
// version it restored.
type SecretGroupValueUndoResponse struct {
	Group    string                  `json:"group"`
	Value    SecretGroupValue        `json:"value"`
	Restored SecretGroupValueVersion `json:"restored"`
}

// ListSecretGroupValueVersions lists a key's retained earlier values.
func (c *Client) ListSecretGroupValueVersions(ctx context.Context, org, name, key string) (SecretGroupValueVersionsResponse, error) {
	var out SecretGroupValueVersionsResponse
	path := secretGroupPath(org, name) + "/values/" + url.PathEscape(key) + "/versions"
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// UndoSecretGroupValue restores the newest retained value of a key that
// differs from its current one, everywhere the group reaches.
func (c *Client) UndoSecretGroupValue(ctx context.Context, org, name, key string) (SecretGroupValueUndoResponse, error) {
	var out SecretGroupValueUndoResponse
	path := secretGroupPath(org, name) + "/values/" + url.PathEscape(key) + "/undo"
	return out, c.do(ctx, http.MethodPost, path, nil, &out)
}

// DeleteSecretGroupValuePurgingHistory removes a key and every retained
// earlier value of it, so undo can no longer bring it back.
func (c *Client) DeleteSecretGroupValuePurgingHistory(ctx context.Context, org, name, key string) error {
	path := secretGroupPath(org, name) + "/values/" + url.PathEscape(key) + "?purge_history=true"
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

// PurgeSecretGroupValueHistory destroys every retained earlier value of a
// group key and keeps its current value.
func (c *Client) PurgeSecretGroupValueHistory(ctx context.Context, org, name, key string) (SecretHistoryPurgeResponse, error) {
	var out SecretHistoryPurgeResponse
	path := secretGroupPath(org, name) + "/values/" + url.PathEscape(key) + "/versions"
	return out, c.do(ctx, http.MethodDelete, path, nil, &out)
}
