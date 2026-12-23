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

// SecretHistoryPurgeResponse reports a history purge: how many retained
// earlier values of one key were destroyed. The key's current value is left
// as it is (ADR-20261128195037, amendment 2026-12-07).
type SecretHistoryPurgeResponse struct {
	Key string `json:"key"`
	// Scope is the deployment scope of an app key; empty for a group key.
	Scope string `json:"scope,omitempty"`
	// Group names the secret group of a group key; empty for an app key.
	Group string `json:"group,omitempty"`
	// Project and Environment name the project environment of a shared
	// project secret; empty for an app or group key.
	Project     string `json:"project,omitempty"`
	Environment string `json:"environment,omitempty"`
	Purged      int64  `json:"purged"`
	// ProjectEnvironment names the app's project environment when it also
	// shares the key: its earlier values are retained apart, and this purge
	// does not reach them; `environment env version purge` does.
	ProjectEnvironment string `json:"project_environment,omitempty"`
}
