package api

import (
	"context"
	"net/http"
	"net/url"
	"slices"
)

const (
	MaxDeploymentPolicyChecks        = 4
	DeploymentCheckPolicyChanged     = "policy_changed"
	CodeDeploymentCheckPolicyChanged = "deployment_check_policy_changed"
)

type DeploymentCheckPolicy struct {
	Revision       int64    `json:"revision"`
	RequiredChecks []string `json:"required_checks"`
}

type SetDeploymentCheckPolicyRequest struct {
	ExpectedRevision *int64   `json:"expected_revision"`
	RequiredChecks   []string `json:"required_checks"`
}

// NormalizeDeploymentPolicyChecks keeps equivalent sets in one stable order.
func NormalizeDeploymentPolicyChecks(checks []string) ([]string, bool) {
	if checks == nil || len(checks) > MaxDeploymentPolicyChecks {
		return nil, false
	}
	checks = append([]string{}, checks...)
	slices.Sort(checks)
	for i, check := range checks {
		if _, _, ok := ParseGitHubReleaseCheck(check); !ok || i > 0 && checks[i-1] == check {
			return nil, false
		}
	}
	return checks, true
}

type DeploymentCheckPolicyEvidence struct {
	Revision        int64                        `json:"revision"`
	CurrentRevision int64                        `json:"current_revision"`
	Status          string                       `json:"status"`
	Checks          []GitHubReleaseCheckEvidence `json:"checks"`
}

func (p DeploymentCheckPolicyEvidence) Blocker() *GitHubReleaseCheckEvidence {
	for _, status := range []string{GitHubReleaseCheckFailed, GitHubReleaseCheckUnavailable, GitHubReleaseCheckPending} {
		for i := range p.Checks {
			if p.Checks[i].Status == status {
				return &p.Checks[i]
			}
		}
	}
	return nil
}

func (c *Client) GetDeploymentCheckPolicy(ctx context.Context, app string) (DeploymentCheckPolicy, error) {
	var out DeploymentCheckPolicy
	err := c.doWithoutIdempotencyKey(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(app)+"/deployment-check-policy", nil, &out)
	return out, err
}

func (c *Client) SetDeploymentCheckPolicy(ctx context.Context, app string, req SetDeploymentCheckPolicyRequest) (DeploymentCheckPolicy, error) {
	var out DeploymentCheckPolicy
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPut, "/v1/apps/"+url.PathEscape(app)+"/deployment-check-policy", req, &out)
	return out, err
}
