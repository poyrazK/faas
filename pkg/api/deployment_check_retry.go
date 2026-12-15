package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

const (
	DeploymentCheckRetryPlanned  = "planned"
	DeploymentCheckRetryUnknown  = "outcome_unknown"
	DeploymentCheckRetryAccepted = "accepted"
	DeploymentCheckRetryObserved = "attempt_observed"
	DeploymentCheckRetryRejected = "rejected"
)

type DeploymentCheckRetryRequest struct {
	Selector string `json:"selector"`
}

// DeploymentCheckRetry is an expiring review and a durable receipt once claimed.
type DeploymentCheckRetry struct {
	ID              string    `json:"retry_id"`
	App             string    `json:"app"`
	DeploymentID    string    `json:"deployment_id"`
	PolicyRevision  int64     `json:"policy_revision"`
	Selector        string    `json:"selector"`
	Repository      string    `json:"repository"`
	CommitSHA       string    `json:"commit_sha"`
	RunID           string    `json:"run_id"`
	JobID           string    `json:"job_id"`
	Attempt         int64     `json:"attempt"`
	RunURL          string    `json:"run_url"`
	Status          string    `json:"status"`
	ExpiresAt       time.Time `json:"expires_at"`
	ObservedAttempt int64     `json:"observed_attempt,omitempty"`
	AttemptURL      string    `json:"attempt_url,omitempty"`
	Reason          string    `json:"reason,omitempty"`
}

func deploymentCheckRetriesPath(deployment string) string {
	return "/v1/deployments/" + url.PathEscape(deployment) + "/check-retries"
}

func (c *Client) PlanDeploymentCheckRetry(ctx context.Context, deployment, selector string) (DeploymentCheckRetry, error) {
	var out DeploymentCheckRetry
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, deploymentCheckRetriesPath(deployment), DeploymentCheckRetryRequest{Selector: selector}, &out)
	return out, err
}

func (c *Client) GetDeploymentCheckRetry(ctx context.Context, deployment, id string) (DeploymentCheckRetry, error) {
	var out DeploymentCheckRetry
	err := c.do(ctx, http.MethodGet, deploymentCheckRetriesPath(deployment)+"/"+url.PathEscape(id), nil, &out)
	return out, err
}

func (c *Client) ApplyDeploymentCheckRetry(ctx context.Context, deployment, id string) (DeploymentCheckRetry, error) {
	var out DeploymentCheckRetry
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, deploymentCheckRetriesPath(deployment)+"/"+url.PathEscape(id)+"/apply", nil, &out)
	return out, err
}
