// adr: 20261130214124
package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// CodePlanLimitSecretGroups is returned when a new group would exceed the
// plan's SecretGroupCountMax for its owner.
const CodePlanLimitSecretGroups = "plan_limit_secret_groups"

// CodePlanLimitSecretGroupKeys is returned when a new key would exceed the
// plan's SecretGroupKeyCountMax for one group.
const CodePlanLimitSecretGroupKeys = "plan_limit_secret_group_keys"

// CodeSecretGroupOwnershipRequired is returned for an organization group
// while the organization does not yet own its resources: a group must seal
// under the namespace its apps and projects use.
const CodeSecretGroupOwnershipRequired = "secret_group_ownership_required"

// SecretGroup describes one secret group (ADR-20261130214124). Values are
// never returned; Keys is how many the group holds.
type SecretGroup struct {
	Name      string `json:"name"`
	Keys      int    `json:"keys"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// SecretGroupValue describes one key of a group. Values are write-only: no
// response carries plaintext or ciphertext. ValueHash is the per-owner HMAC
// fingerprint, for comparing values without revealing them.
type SecretGroupValue struct {
	Key       string `json:"key"`
	Version   int64  `json:"version"`
	Kid       string `json:"kid"`
	ValueHash string `json:"value_hash"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	// ValueChangedAt is when the value last changed: a reseal or the same
	// value set again does not count. Absent from older servers.
	ValueChangedAt string `json:"value_changed_at,omitempty"`
	// SyncedBy is the source of the secret sync that owns the key
	// (doppler:<project>/<config> or op://<vault>/<item>); empty for a key set
	// by hand (ADR-20261218082208 §4).
	SyncedBy string `json:"synced_by,omitempty"`
}

// CreateSecretGroupRequest creates an empty group.
type CreateSecretGroupRequest struct {
	Name string `json:"name"`
}

// SecretGroupsResponse lists an owner's groups.
type SecretGroupsResponse struct {
	Groups []SecretGroup `json:"groups"`
	Limit  int           `json:"limit"`
}

// SecretGroupResponse is one group with its keys (metadata only).
type SecretGroupResponse struct {
	Group    SecretGroup        `json:"group"`
	Values   []SecretGroupValue `json:"values"`
	KeyLimit int                `json:"key_limit"`
}

// SetSecretGroupValueRequest sets or rotates one key of a group.
type SetSecretGroupValueRequest struct {
	Value string `json:"value"`
}

// SecretGroupValueResponse is the stored key after a write.
type SecretGroupValueResponse struct {
	Group string           `json:"group"`
	Value SecretGroupValue `json:"value"`
}

// ErrPlanLimitSecretGroups is the 403 for a group past the plan's limit.
func ErrPlanLimitSecretGroups(l Limits, observed int) *Problem {
	return NewProblem(http.StatusForbidden, CodePlanLimitSecretGroups,
		"Secret group limit reached",
		fmt.Sprintf("%s plan allows %d secret group(s); this owner has %d.", l.Plan, l.SecretGroupCountMax, observed)).
		WithLimit(int64(l.SecretGroupCountMax), int64(observed)).
		WithDocs(docsBase + "/secrets#secret-groups")
}

// ErrPlanLimitSecretGroupKeys is the 403 for a new key past the plan's
// per-group limit.
func ErrPlanLimitSecretGroupKeys(l Limits, observed int) *Problem {
	return NewProblem(http.StatusForbidden, CodePlanLimitSecretGroupKeys,
		"Secret group key limit reached",
		fmt.Sprintf("%s plan allows %d key(s) per secret group; this group has %d.", l.Plan, l.SecretGroupKeyCountMax, observed)).
		WithLimit(int64(l.SecretGroupKeyCountMax), int64(observed)).
		WithDocs(docsBase + "/secrets#secret-groups")
}

// SecretGroupsPath is the collection path of the caller's own groups, or of
// organization org's groups when org is set.
func SecretGroupsPath(org string) string {
	if org == "" {
		return "/v1/secret-groups"
	}
	return "/v1/orgs/" + url.PathEscape(org) + "/secret-groups"
}

func secretGroupPath(org, name string) string {
	return SecretGroupsPath(org) + "/" + url.PathEscape(name)
}

// CreateSecretGroup creates an empty group; org selects an organization owner.
func (c *Client) CreateSecretGroup(ctx context.Context, org, name string) (SecretGroup, error) {
	var out SecretGroup
	return out, c.do(ctx, http.MethodPost, SecretGroupsPath(org), CreateSecretGroupRequest{Name: name}, &out)
}

// ListSecretGroups lists the owner's groups.
func (c *Client) ListSecretGroups(ctx context.Context, org string) (SecretGroupsResponse, error) {
	var out SecretGroupsResponse
	return out, c.do(ctx, http.MethodGet, SecretGroupsPath(org), nil, &out)
}

// GetSecretGroup reads one group and its keys (metadata only).
func (c *Client) GetSecretGroup(ctx context.Context, org, name string) (SecretGroupResponse, error) {
	var out SecretGroupResponse
	return out, c.do(ctx, http.MethodGet, secretGroupPath(org, name), nil, &out)
}

// DeleteSecretGroup deletes a group and its values.
func (c *Client) DeleteSecretGroup(ctx context.Context, org, name string) error {
	return c.do(ctx, http.MethodDelete, secretGroupPath(org, name), nil, nil)
}

// SetSecretGroupValue creates a key or replaces its value.
func (c *Client) SetSecretGroupValue(ctx context.Context, org, name, key, value string) (SecretGroupValueResponse, error) {
	var out SecretGroupValueResponse
	path := secretGroupPath(org, name) + "/values/" + url.PathEscape(key)
	return out, c.do(ctx, http.MethodPut, path, SetSecretGroupValueRequest{Value: value}, &out)
}

// RotateSecretGroupValue replaces the value of an existing key; an unknown
// key is an error.
func (c *Client) RotateSecretGroupValue(ctx context.Context, org, name, key, value string) (SecretGroupValueResponse, error) {
	var out SecretGroupValueResponse
	path := secretGroupPath(org, name) + "/values/" + url.PathEscape(key) + "/rotate"
	return out, c.do(ctx, http.MethodPost, path, SetSecretGroupValueRequest{Value: value}, &out)
}

// DeleteSecretGroupValue removes one key of a group.
func (c *Client) DeleteSecretGroupValue(ctx context.Context, org, name, key string) error {
	return c.do(ctx, http.MethodDelete, secretGroupPath(org, name)+"/values/"+url.PathEscape(key), nil, nil)
}
