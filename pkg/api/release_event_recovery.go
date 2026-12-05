package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	CodeReleaseEventRecoveryUnavailable = "release_event_recovery_unavailable"
	CodeReleaseEventRecoveryChanged     = "release_event_recovery_changed"
)

type ReleaseEventRecoveryPreviewOptions struct {
	SubscriptionID string
	After          string
	Limit          int
}

type ReleaseEventRecoveryTarget struct {
	SubscriptionID string `json:"subscription_id"`
	Source         string `json:"source"`
	Type           string `json:"type"`
}

type ReleaseEventRecoveryReceipt struct {
	RoutingFailureCode string     `json:"routing_failure_code,omitempty"`
	RoutingFailedAt    *time.Time `json:"routing_failed_at,omitempty"`
	EventSource        string     `json:"event_source"`
	EventID            string     `json:"event_id"`
	AcceptedAt         time.Time  `json:"accepted_at"`
	ReceiptURL         string     `json:"receipt_url"`
}

type ReleaseEventRecoveryPreview struct {
	DeploymentID         string                        `json:"deployment_id"`
	RestoredDeploymentID string                        `json:"restored_deployment_id"`
	CutoverAt            time.Time                     `json:"cutover_at"`
	RollbackAt           time.Time                     `json:"rollback_at"`
	EarliestRetainedAt   *time.Time                    `json:"earliest_retained_at,omitempty"`
	RetentionGap         bool                          `json:"retention_gap"`
	Targets              []ReleaseEventRecoveryTarget  `json:"targets"`
	SubscriptionID       string                        `json:"subscription_id,omitempty"`
	ExaminedCount        int                           `json:"examined_count"`
	Skipped              map[string]int                `json:"skipped"`
	Receipts             []ReleaseEventRecoveryReceipt `json:"receipts"`
	NextCursor           string                        `json:"next_cursor,omitempty"`
	Selection            string                        `json:"selection,omitempty"`
}

type ReleaseEventRecoveryRequest struct {
	Selection string `json:"selection"`
}

type ReleaseEventExecutionRecoveryPreview struct {
	DeploymentID         string              `json:"deployment_id"`
	RestoredDeploymentID string              `json:"restored_deployment_id"`
	CutoverAt            time.Time           `json:"cutover_at"`
	RollbackAt           time.Time           `json:"rollback_at"`
	ExaminedCount        int                 `json:"examined_count"`
	Skipped              map[string]int      `json:"skipped"`
	Executions           []EventRecoveryItem `json:"executions"`
	NextCursor           string              `json:"next_cursor,omitempty"`
	Selection            string              `json:"selection,omitempty"`
}

// ReleaseEventRecoveryStatus shows the newest retained recovery jobs approved for a release.
type ReleaseEventRecoveryStatus struct {
	Jobs                []ReleaseEventRecoveryJob `json:"jobs"`
	Truncated           bool                      `json:"truncated,omitempty"`
	ExecutionJobs       []EventRecoveryJob        `json:"execution_jobs,omitempty"`
	ExecutionsTruncated bool                      `json:"executions_truncated,omitempty"`
}

type ReleaseEventRecoveryJob struct {
	RoutingIncidentID string                        `json:"routing_incident_id,omitempty"`
	JobID             string                        `json:"job_id"`
	SubscriptionID    string                        `json:"subscription_id"`
	ItemsURL          string                        `json:"items_url"`
	State             string                        `json:"state"`
	CreatedAt         time.Time                     `json:"created_at"`
	CompletedAt       *time.Time                    `json:"completed_at,omitempty"`
	VerifiedAt        *time.Time                    `json:"verified_at,omitempty"`
	SelectedCount     int64                         `json:"selected_count"`
	RoutingPending    int64                         `json:"routing_pending"`
	RoutingFailed     int64                         `json:"routing_failed"`
	RoutingSkipped    int64                         `json:"routing_skipped"`
	RoutingCancelled  int64                         `json:"routing_cancelled"`
	Execution         EventRecoveryExecutionSummary `json:"execution"`
}

func (c *Client) PreviewReleaseEventRecovery(ctx context.Context, deploymentID string, opts ReleaseEventRecoveryPreviewOptions) (ReleaseEventRecoveryPreview, error) {
	values := url.Values{}
	if opts.SubscriptionID != "" {
		values.Set("subscription_id", opts.SubscriptionID)
	}
	if opts.After != "" {
		values.Set("after", opts.After)
	}
	if opts.Limit != 0 {
		values.Set("limit", strconv.Itoa(opts.Limit))
	}
	var out ReleaseEventRecoveryPreview
	path := "/v1/deployments/" + url.PathEscape(deploymentID) + "/event-recovery"
	if len(values) != 0 {
		path += "?" + values.Encode()
	}
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

func (c *Client) ApplyReleaseEventRecovery(ctx context.Context, deploymentID, selection string) (EventReplayBackfillJobResponse, error) {
	var out EventReplayBackfillJobResponse
	err := c.do(ctx, http.MethodPost, "/v1/deployments/"+url.PathEscape(deploymentID)+"/event-recovery", ReleaseEventRecoveryRequest{Selection: selection}, &out)
	return out, err
}

func (c *Client) PreviewReleaseEventExecutionRecovery(ctx context.Context, deploymentID, after string, limit int) (ReleaseEventExecutionRecoveryPreview, error) {
	values := url.Values{}
	if after != "" {
		values.Set("after", after)
	}
	if limit != 0 {
		values.Set("limit", strconv.Itoa(limit))
	}
	path := releaseEventExecutionRecoveryPath(deploymentID)
	if len(values) > 0 {
		path += "?" + values.Encode()
	}
	var out ReleaseEventExecutionRecoveryPreview
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

func (c *Client) ApplyReleaseEventExecutionRecovery(ctx context.Context, deploymentID, selection string) (EventRecoveryJob, error) {
	var out EventRecoveryJob
	err := c.do(ctx, http.MethodPost, releaseEventExecutionRecoveryPath(deploymentID), ReleaseEventRecoveryRequest{Selection: selection}, &out)
	return out, err
}

func (c *Client) ListReleaseEventExecutionRecoveryItems(ctx context.Context, deploymentID, jobID string, after int64, limit int) (EventRecoveryItems, error) {
	values := url.Values{}
	if after != 0 {
		values.Set("after", strconv.FormatInt(after, 10))
	}
	if limit != 0 {
		values.Set("limit", strconv.Itoa(limit))
	}
	path := releaseEventExecutionRecoveryPath(deploymentID) + "/" + url.PathEscape(jobID) + "/items"
	if len(values) > 0 {
		path += "?" + values.Encode()
	}
	var out EventRecoveryItems
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

func releaseEventExecutionRecoveryPath(deploymentID string) string {
	return "/v1/deployments/" + url.PathEscape(deploymentID) + "/event-recovery/executions"
}
