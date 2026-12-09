package api

import (
	"context"
	"net/http"
	"net/url"
)

const (
	ReleaseAutomationDisabled = "disabled"
	ReleaseAutomationEnabled  = "enabled"
	ReleaseAutomationPaused   = "paused"
	ReleaseAutomationDirect   = "direct"
	ReleaseAutomationBalanced = "balanced"
)

type ReleaseAutomation struct {
	Rollout          string `json:"rollout,omitempty"`
	CanaryStep       int    `json:"canary_step,omitempty"`
	CanaryTotalSteps int    `json:"canary_total_steps,omitempty"`
	Mode             string `json:"mode"`
	Generation       int64  `json:"generation"`
	DeploymentID     string `json:"deployment_id,omitempty"`
	Phase            string `json:"phase,omitempty"`
	Blocker          string `json:"blocker,omitempty"`
	Message          string `json:"message,omitempty"`
}

type SetReleaseAutomationRequest struct {
	Rollout            string `json:"rollout,omitempty"`
	Enabled            *bool  `json:"enabled"`
	ExpectedGeneration *int64 `json:"expected_generation"`
}

func (c *Client) GetReleaseAutomation(ctx context.Context, app string) (ReleaseAutomation, error) {
	var out ReleaseAutomation
	err := c.doWithoutIdempotencyKey(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(app)+"/release-automation", nil, &out)
	return out, err
}

func (c *Client) SetReleaseAutomation(ctx context.Context, app string, req SetReleaseAutomationRequest) (ReleaseAutomation, error) {
	var out ReleaseAutomation
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPut, "/v1/apps/"+url.PathEscape(app)+"/release-automation", req, &out)
	return out, err
}
