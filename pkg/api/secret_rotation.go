// adr: 20261205144951
package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// CodeSecretRotationPolicyLimit is returned when a new rotation policy would
// exceed SecretRotationPolicyCountMax for its owner.
const CodeSecretRotationPolicyLimit = "secret_rotation_policy_limit"

// Secret rotation policy kinds (ADR-20261205144951 §2).
const (
	SecretRotationKindDefault            = "default"
	SecretRotationKindApp                = "app"
	SecretRotationKindGroup              = "group"
	SecretRotationKindProjectEnvironment = "project_environment"
)

// SecretRotationTarget names what a rotation policy covers: one key of an app
// scope, of a secret group or of a project environment, or the owner default
// (Default, no key) that covers every key without its own policy.
type SecretRotationTarget struct {
	App         string `json:"app,omitempty"`
	Scope       string `json:"scope,omitempty"`
	Group       string `json:"group,omitempty"`
	Project     string `json:"project,omitempty"`
	Environment string `json:"environment,omitempty"`
	Default     bool   `json:"default,omitempty"`
	Key         string `json:"key,omitempty"`
}

// Query is the target as the DELETE query string.
func (t SecretRotationTarget) Query() url.Values {
	q := url.Values{}
	for name, value := range map[string]string{
		"app": t.App, "scope": t.Scope, "group": t.Group, "project": t.Project, "environment": t.Environment, "key": t.Key,
	} {
		if value != "" {
			q.Set(name, value)
		}
	}
	if t.Default {
		q.Set("default", "true")
	}
	return q
}

// SecretRotationTargetFromQuery reads a target from a DELETE query string.
func SecretRotationTargetFromQuery(q url.Values) SecretRotationTarget {
	def, _ := strconv.ParseBool(q.Get("default"))
	return SecretRotationTarget{
		App: q.Get("app"), Scope: q.Get("scope"), Group: q.Get("group"), Project: q.Get("project"),
		Environment: q.Get("environment"), Default: def, Key: q.Get("key"),
	}
}

// SetSecretRotationPolicyRequest creates or replaces one policy.
type SetSecretRotationPolicyRequest struct {
	SecretRotationTarget
	EveryDays int `json:"every_days"`
}

// SecretRotationPolicy is one stored policy, its target named by slug.
type SecretRotationPolicy struct {
	Kind string `json:"kind"`
	SecretRotationTarget
	EveryDays int    `json:"every_days"`
	UpdatedAt string `json:"updated_at"`
}

// SecretRotationPoliciesResponse lists an owner's policies; DefaultDays is
// the owner default's interval, 0 when there is none.
type SecretRotationPoliciesResponse struct {
	Policies    []SecretRotationPolicy `json:"policies"`
	DefaultDays int                    `json:"default_days"`
	Limit       int                    `json:"limit"`
}

// ErrSecretRotationPolicyLimitReached is the 403 for a new policy past the
// owner's maximum.
func ErrSecretRotationPolicyLimitReached(observed int) *Problem {
	return NewProblem(http.StatusForbidden, CodeSecretRotationPolicyLimit, "Rotation policy limit reached",
		fmt.Sprintf("an owner may keep %d rotation policies; this owner has %d. Clear unused ones or set an owner default.",
			SecretRotationPolicyCountMax, observed)).
		WithLimit(int64(SecretRotationPolicyCountMax), int64(observed)).
		WithDocs(docsBase + "/secrets#rotation")
}

// ParseRotationEvery reads an interval such as "90d", "12w" or "90" (days)
// and checks it against SecretRotationEveryMinDays..SecretRotationEveryMaxDays.
func ParseRotationEvery(s string) (int, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	mult := 1
	switch {
	case strings.HasSuffix(s, "d"):
		s = strings.TrimSuffix(s, "d")
	case strings.HasSuffix(s, "w"):
		s, mult = strings.TrimSuffix(s, "w"), 7
	case strings.HasSuffix(s, "y"):
		s, mult = strings.TrimSuffix(s, "y"), 365
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("rotation interval must be a whole number of days, weeks or years, such as 90d, 12w or 1y")
	}
	days := n * mult
	if days < SecretRotationEveryMinDays || days > SecretRotationEveryMaxDays {
		return 0, fmt.Errorf("rotation interval must be %d to %d days", SecretRotationEveryMinDays, SecretRotationEveryMaxDays)
	}
	return days, nil
}

// SecretRotationPoliciesPath is the collection path of the caller's own
// policies, or of an organization's when org is set.
func SecretRotationPoliciesPath(org string) string {
	if org == "" {
		return "/v1/secret-rotation-policies"
	}
	return "/v1/orgs/" + url.PathEscape(org) + "/secret-rotation-policies"
}

// SetSecretRotationPolicy creates or replaces one policy.
func (c *Client) SetSecretRotationPolicy(ctx context.Context, org string, req SetSecretRotationPolicyRequest) (SecretRotationPolicy, error) {
	var out SecretRotationPolicy
	return out, c.do(ctx, http.MethodPut, SecretRotationPoliciesPath(org), req, &out)
}

// DeleteSecretRotationPolicy clears one policy.
func (c *Client) DeleteSecretRotationPolicy(ctx context.Context, org string, target SecretRotationTarget) error {
	return c.do(ctx, http.MethodDelete, SecretRotationPoliciesPath(org)+"?"+target.Query().Encode(), nil, nil)
}

// ListSecretRotationPolicies lists the owner's policies.
func (c *Client) ListSecretRotationPolicies(ctx context.Context, org string) (SecretRotationPoliciesResponse, error) {
	var out SecretRotationPoliciesResponse
	return out, c.do(ctx, http.MethodGet, SecretRotationPoliciesPath(org), nil, &out)
}
