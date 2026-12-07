// adr: 20261130214124
package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// CodePlanLimitSecretGroupLinks is returned when a new link would exceed
// SecretGroupLinkCountMax for one group.
const CodePlanLimitSecretGroupLinks = "plan_limit_secret_group_links"

// CodeSecretGroupKeyConflict is returned when a link or a new key would give
// one target the same key from two groups linked at the same level: neither
// outranks the other, so the write is refused (ADR-20261130214124 §4).
const CodeSecretGroupKeyConflict = "secret_group_key_conflict"

// CodeSecretGroupLinked is returned when deleting a group that still has
// links; unlink it first so no target loses keys unannounced.
const CodeSecretGroupLinked = "secret_group_linked"

// Secret group link targets.
const (
	SecretGroupTargetEnvironment = "environment"
	SecretGroupTargetApp         = "app"
)

// SecretGroupLink is one place a group's keys reach: every service of a
// project environment (Target "environment", Project and Environment set) or
// one app in one deployment scope (Target "app", App and Scope set).
type SecretGroupLink struct {
	ID          string `json:"id"`
	Target      string `json:"target"`
	Project     string `json:"project,omitempty"`
	Environment string `json:"environment,omitempty"`
	App         string `json:"app,omitempty"`
	Scope       string `json:"scope,omitempty"`
	CreatedAt   string `json:"created_at"`
}

// CreateSecretGroupLinkRequest links a group to a project environment
// (Project and Environment) or to an app scope (App, and Scope, default
// "default"). Linking an existing link returns it.
type CreateSecretGroupLinkRequest struct {
	Project     string `json:"project,omitempty"`
	Environment string `json:"environment,omitempty"`
	App         string `json:"app,omitempty"`
	Scope       string `json:"scope,omitempty"`
}

// SecretGroupLinksResponse lists one group's links.
type SecretGroupLinksResponse struct {
	Group string            `json:"group"`
	Links []SecretGroupLink `json:"links"`
	Limit int               `json:"limit"`
}

// ErrPlanLimitSecretGroupLinks is the 403 for a link past the per-group limit.
func ErrPlanLimitSecretGroupLinks(l Limits, observed int) *Problem {
	return NewProblem(http.StatusForbidden, CodePlanLimitSecretGroupLinks,
		"Secret group link limit reached",
		fmt.Sprintf("%s plan allows %d link(s) per secret group; this group has %d.", l.Plan, l.SecretGroupLinkCountMax, observed)).
		WithLimit(int64(l.SecretGroupLinkCountMax), int64(observed)).
		WithDocs(docsBase + "/secrets#secret-groups")
}

// ErrSecretGroupKeyConflict is the 409 for a key two same-level groups would
// both give one target.
func ErrSecretGroupKeyConflict(key, otherGroup string) *Problem {
	return NewProblem(http.StatusConflict, CodeSecretGroupKeyConflict, "Secret group key conflict",
		fmt.Sprintf("secret group %s already provides %s to a target this group reaches; remove the key from one group or unlink one of them", otherGroup, key))
}

// ErrSecretGroupLinked is the 409 for deleting a group that still has links.
func ErrSecretGroupLinked(name string) *Problem {
	return NewProblem(http.StatusConflict, CodeSecretGroupLinked, "Secret group is linked",
		"secret group "+name+" still has links; unlink it from every project environment and app first")
}

// SecretGroupReachApp is one app scope a group's keys reach. Instances is
// how many of its instances have booted and hold their environment;
// StaleInstances how many of those booted before the group's latest value
// change and keep an older value until they boot again.
type SecretGroupReachApp struct {
	App            string `json:"app"`
	Scope          string `json:"scope"`
	Instances      int    `json:"instances"`
	StaleInstances int    `json:"stale_instances"`
	// OverriddenKeys are the group's keys this app scope sets itself. Its
	// own value wins, so the group's value never reaches it there.
	OverriddenKeys []string `json:"overridden_keys,omitempty"`
}

// SecretGroupReachResponse lists every app scope a group reaches.
type SecretGroupReachResponse struct {
	Group string                `json:"group"`
	Apps  []SecretGroupReachApp `json:"apps"`
}

// SecretGroupReach lists the app scopes a group reaches and which still hold
// an older value.
func (c *Client) SecretGroupReach(ctx context.Context, org, name string) (SecretGroupReachResponse, error) {
	var out SecretGroupReachResponse
	return out, c.do(ctx, http.MethodGet, secretGroupPath(org, name)+"/reach", nil, &out)
}

// ListSecretGroupLinks lists a group's links.
func (c *Client) ListSecretGroupLinks(ctx context.Context, org, name string) (SecretGroupLinksResponse, error) {
	var out SecretGroupLinksResponse
	return out, c.do(ctx, http.MethodGet, secretGroupPath(org, name)+"/links", nil, &out)
}

// LinkSecretGroup links a group to a project environment or an app scope.
func (c *Client) LinkSecretGroup(ctx context.Context, org, name string, req CreateSecretGroupLinkRequest) (SecretGroupLink, error) {
	var out SecretGroupLink
	return out, c.do(ctx, http.MethodPost, secretGroupPath(org, name)+"/links", req, &out)
}

// UnlinkSecretGroup removes one link by ID.
func (c *Client) UnlinkSecretGroup(ctx context.Context, org, name, linkID string) error {
	return c.do(ctx, http.MethodDelete, secretGroupPath(org, name)+"/links/"+url.PathEscape(linkID), nil, nil)
}
