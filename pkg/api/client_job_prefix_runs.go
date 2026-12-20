package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// Runtime calls of a prefix run's task (ADR-20261211103408). The capability
// is the task's AWS_CONTAINER_AUTHORIZATION_TOKEN; the client needs no
// account login.

func jobPrefixTaskPath(runID string, taskIndex int, leaf string) string {
	return "/v1/runtime/job-runs/" + url.PathEscape(runID) + "/tasks/" + strconv.Itoa(taskIndex) + "/" + leaf
}

// GetJobPrefixTaskObjects lists a prefix run task's objects.
func (c *Client) GetJobPrefixTaskObjects(ctx context.Context, runID string, taskIndex int, capability string) (JobPrefixTaskObjectsResponse, error) {
	var out JobPrefixTaskObjectsResponse
	err := c.doWithHeaders(ctx, http.MethodGet, jobPrefixTaskPath(runID, taskIndex, "objects"), nil, &out, http.Header{"Authorization": {capability}})
	return out, err
}

// GetJobPrefixTaskCredential fetches a prefix run task's S3 credential.
func (c *Client) GetJobPrefixTaskCredential(ctx context.Context, runID string, taskIndex int, capability string) (JobPrefixTaskCredentialResponse, error) {
	var out JobPrefixTaskCredentialResponse
	err := c.doWithHeaders(ctx, http.MethodGet, jobPrefixTaskPath(runID, taskIndex, "object-credentials"), nil, &out, http.Header{"Authorization": {capability}})
	return out, err
}
