package api

import (
	"context"
	"net/url"
	"time"
)

// GetReleaseEfficiency compares the settled production windows before and
// after one deployment of an app was rolled out.
func (c *Client) GetReleaseEfficiency(ctx context.Context, slug, deploymentID string) (ReleaseEfficiencyResponse, error) {
	var out ReleaseEfficiencyResponse
	err := c.do(ctx, "GET", "/v1/apps/"+url.PathEscape(slug)+"/deployments/"+url.PathEscape(deploymentID)+"/efficiency", nil, &out)
	return out, err
}

// ReleaseEfficiencyResponse compares two settled production windows around a rollout.
type ReleaseEfficiencyResponse struct {
	Status               string                   `json:"status"`
	DeploymentID         string                   `json:"deployment_id"`
	MinimumSuccesses     int64                    `json:"minimum_successes"`
	Baseline             *ReleaseEfficiencyWindow `json:"baseline,omitempty"`
	Current              *ReleaseEfficiencyWindow `json:"current,omitempty"`
	ComputeChangePercent *float64                 `json:"compute_change_percent,omitempty"`
}

// ReleaseEfficiencyWindow describes the exact interval and its observed traffic.
type ReleaseEfficiencyWindow struct {
	DeploymentID       string                         `json:"deployment_id,omitempty"`
	From               time.Time                      `json:"from"`
	Until              time.Time                      `json:"until"`
	Requests           int64                          `json:"requests"`
	SuccessfulRequests int64                          `json:"successful_requests"`
	Measurements       *ReleaseEfficiencyMeasurements `json:"measurements,omitempty"`
}

type ReleaseEfficiencyMeasurements struct {
	ComputeGBSecondsPer1000Successes float64  `json:"compute_gb_seconds_per_1000_successes"`
	WakesPer1000Requests             *float64 `json:"wakes_per_1000_requests,omitempty"`
	P95MS                            int32    `json:"p95_ms"`
	ServerErrorRatePercent           float64  `json:"server_error_rate_percent"`
}
