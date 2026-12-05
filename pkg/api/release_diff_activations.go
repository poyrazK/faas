package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	ReleaseDiffActivationPageDefault = 20
	ReleaseDiffActivationPageMax     = 100

	ReleaseDiffActivationBaselineAvailable   = "available"
	ReleaseDiffActivationBaselineUnavailable = "unavailable"
	ReleaseDiffActivationBaselineAbsent      = "none"
	ReleaseDiffActivationBaselineSplit       = "split"
)

// ReleaseDiffActivationPage lists the committed graph switches to a deployment.
type ReleaseDiffActivationPage struct {
	Target    ReleaseDiffActivationSide   `json:"target"`
	Items     []ReleaseDiffActivationItem `json:"items"`
	NextAfter string                      `json:"next_after,omitempty"`
}

type ReleaseDiffActivationSide struct {
	DeploymentID string `json:"deployment_id"`
	Revision     int    `json:"revision,omitempty"`
}

type ReleaseDiffActivationItem struct {
	Activation       ReleaseDiffProjectActivation `json:"activation"`
	RecordedAt       time.Time                    `json:"recorded_at"`
	BaselineStatus   string                       `json:"baseline_status"`
	Baseline         *ReleaseDiffActivationSide   `json:"baseline,omitempty"`
	BaselineRetained bool                         `json:"baseline_retained,omitempty"`
	ServingBefore    []ReleaseDiffServingRelease  `json:"serving_before,omitempty"`
	Reactivation     bool                         `json:"reactivation"`
}

// ListReleaseDiffActivations returns the deployment's recorded project switches,
// newest first. Pass NextAfter as after to retrieve the next page.
func (c *Client) ListReleaseDiffActivations(ctx context.Context, deploymentID, after string, limit int) (ReleaseDiffActivationPage, error) {
	query := url.Values{}
	if after != "" {
		query.Set("after", after)
	}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/deployments/" + url.PathEscape(deploymentID) + "/diff/activations"
	if len(query) != 0 {
		path += "?" + query.Encode()
	}
	var out ReleaseDiffActivationPage
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}
