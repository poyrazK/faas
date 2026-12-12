package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// EventReplayBackfillRequest creates a durable historical delivery job.
type EventReplayBackfillRequest struct {
	AllowExpired bool      `json:"allow_expired,omitempty"`
	From         time.Time `json:"from"`
	Until        time.Time `json:"until"`
}

func (r EventReplayBackfillRequest) Validate() error {
	if r.From.IsZero() || r.Until.IsZero() || !r.From.Before(r.Until) {
		return fmt.Errorf("from and until must define a nonempty acceptance-time range")
	}
	return nil
}

// WorkflowEventReplayBackfillRequest creates a historical workflow-start job.
// The current workflow definition is captured when the job is created.
type WorkflowEventReplayBackfillRequest struct {
	WorkflowName string    `json:"workflow_name"`
	From         time.Time `json:"from"`
	Until        time.Time `json:"until"`
}

func (r WorkflowEventReplayBackfillRequest) Validate() error {
	if strings.TrimSpace(r.WorkflowName) == "" || len(r.WorkflowName) > 256 {
		return fmt.Errorf("workflow_name must contain 1 to 256 non-whitespace bytes")
	}
	return (EventReplayBackfillRequest{From: r.From, Until: r.Until}).Validate()
}

// EventReplayBackfillProgress reports durable per-envelope routing outcomes.
type EventReplayBackfillProgress struct {
	Scanned          int64 `json:"scanned"`
	Matched          int64 `json:"matched"`
	Filtered         int64 `json:"filtered"`
	Pending          int64 `json:"pending"`
	Processing       int64 `json:"processing"`
	Enqueued         int64 `json:"enqueued"`
	Failed           int64 `json:"failed"`
	RetryableFailed  int64 `json:"retryable_failed"`
	SkippedCaptured  int64 `json:"skipped_captured"`
	SkippedUnknown   int64 `json:"skipped_unknown"`
	SkippedExisting  int64 `json:"skipped_existing"`
	SkippedUnsettled int64 `json:"skipped_unsettled"`
	Cancelled        int64 `json:"cancelled,omitempty"`
}

type EventReplayBackfillJobResponse struct {
	ReleaseDeploymentID  string                         `json:"release_deployment_id,omitempty"`
	Execution            *EventRecoveryExecutionSummary `json:"execution,omitempty"`
	ID                   string                         `json:"id"`
	AppSlug              string                         `json:"app_slug"`
	ConsumerKind         string                         `json:"consumer_kind"`
	WorkflowName         string                         `json:"workflow_name,omitempty"`
	WorkflowRevision     string                         `json:"workflow_revision,omitempty"`
	SubscriptionID       string                         `json:"subscription_id,omitempty"`
	SubscriptionRevision string                         `json:"subscription_revision,omitempty"`
	From                 time.Time                      `json:"from"`
	Until                time.Time                      `json:"until"`
	CutoffAt             time.Time                      `json:"cutoff_at"`
	EarliestRetainedAt   *time.Time                     `json:"earliest_retained_at,omitempty"`
	HistoryComplete      bool                           `json:"history_complete"`
	DuplicatePolicy      string                         `json:"duplicate_policy"`
	State                string                         `json:"state"`
	LastFailure          string                         `json:"last_failure,omitempty"`
	ScanComplete         bool                           `json:"scan_complete"`
	Progress             EventReplayBackfillProgress    `json:"progress"`
	CreatedAt            time.Time                      `json:"created_at"`
	UpdatedAt            time.Time                      `json:"updated_at"`
	CompletedAt          *time.Time                     `json:"completed_at,omitempty"`
}

type EventReplayBackfillRetryResponse struct {
	RetriedCount            int64                          `json:"retried_count"`
	RemainingRetryableCount int64                          `json:"remaining_retryable_count"`
	WaitingForCapacity      bool                           `json:"waiting_for_capacity,omitempty"`
	Job                     EventReplayBackfillJobResponse `json:"job"`
}

type EventReplayBackfillRetryRequest struct {
	Limit *int `json:"limit,omitempty"`
}

// EventReplayBackfillItem is the metadata-only outcome for one envelope in a
// durable backfill. It remains useful after the source envelope is pruned.
type EventReplayBackfillItem struct {
	InvocationID      string                  `json:"invocation_id,omitempty"`
	ReplayGeneration  *int64                  `json:"replay_generation,omitempty"`
	Execution         *EventRecoveryExecution `json:"execution,omitempty"`
	EventSource       string                  `json:"event_source"`
	EventID           string                  `json:"event_id"`
	EventType         string                  `json:"event_type"`
	SchemaVersion     string                  `json:"schema_version,omitempty"`
	AcceptedAt        time.Time               `json:"accepted_at"`
	State             string                  `json:"state"`
	Attempts          int                     `json:"attempts"`
	FailureCode       string                  `json:"failure_code,omitempty"`
	LastError         string                  `json:"last_error,omitempty"`
	DetailsTruncated  bool                    `json:"details_truncated,omitempty"`
	Retryable         bool                    `json:"retryable"`
	UpdatedAt         time.Time               `json:"updated_at"`
	ReceiptURL        string                  `json:"receipt_url,omitempty"`
	AttemptHistoryURL string                  `json:"attempt_history_url,omitempty"`
	WorkflowRunID     string                  `json:"workflow_run_id,omitempty"`
	WorkflowRunStatus string                  `json:"workflow_run_status,omitempty"`
}

// EventReplayBackfillItemsResponse is one stable, acceptance-ordered page of
// per-envelope outcomes for a durable backfill job.
type EventReplayBackfillItemsResponse struct {
	JobID     string                    `json:"job_id"`
	Items     []EventReplayBackfillItem `json:"items"`
	NextAfter string                    `json:"next_after,omitempty"`
}

// EventReplayBackfillItemsQuery controls a bounded metadata-only item read.
type EventReplayBackfillItemsQuery struct {
	State        string
	After        string
	Limit        int
	AcceptanceID int64
}

func (c *Client) CreateEventReplayBackfill(ctx context.Context, appSlug, subscriptionID string, request EventReplayBackfillRequest) (EventReplayBackfillJobResponse, error) {
	var out EventReplayBackfillJobResponse
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(appSlug)+"/event-subscriptions/"+url.PathEscape(subscriptionID)+"/replays", request, &out)
	return out, err
}

func (c *Client) CreateWorkflowEventReplayBackfill(ctx context.Context, appSlug string, request WorkflowEventReplayBackfillRequest) (EventReplayBackfillJobResponse, error) {
	var out EventReplayBackfillJobResponse
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(appSlug)+"/workflow-event-replays", request, &out)
	return out, err
}

func (c *Client) GetEventReplayBackfill(ctx context.Context, jobID string) (EventReplayBackfillJobResponse, error) {
	var out EventReplayBackfillJobResponse
	err := c.do(ctx, http.MethodGet, "/v1/event-replays/"+url.PathEscape(jobID), nil, &out)
	return out, err
}

// CancelEventReplayBackfill ends a running backfill as cancelled
// (ADR-20261028095548); an ended job is returned unchanged.
func (c *Client) CancelEventReplayBackfill(ctx context.Context, jobID string) (EventReplayBackfillJobResponse, error) {
	var out EventReplayBackfillJobResponse
	err := c.do(ctx, http.MethodPost, "/v1/event-replays/"+url.PathEscape(jobID)+"/cancel", nil, &out)
	return out, err
}

func (c *Client) ListEventReplayBackfillItems(ctx context.Context, jobID, state, after string, limit int) (EventReplayBackfillItemsResponse, error) {
	return c.ListEventReplayBackfillItemsPage(ctx, jobID, EventReplayBackfillItemsQuery{State: state, After: after, Limit: limit})
}

func (c *Client) ListEventReplayBackfillItemsPage(ctx context.Context, jobID string, query EventReplayBackfillItemsQuery) (EventReplayBackfillItemsResponse, error) {
	var out EventReplayBackfillItemsResponse
	err := c.do(ctx, http.MethodGet, eventReplayBackfillItemsURL(jobID, query), nil, &out)
	return out, err
}

func EventReplayBackfillItemURL(jobID string, acceptanceID int64) string {
	return eventReplayBackfillItemsURL(jobID, EventReplayBackfillItemsQuery{AcceptanceID: acceptanceID})
}

func eventReplayBackfillItemsURL(jobID string, query EventReplayBackfillItemsQuery) string {
	values := url.Values{}
	if query.State != "" {
		values.Set("state", query.State)
	}
	if query.After != "" {
		values.Set("after", query.After)
	}
	if query.Limit > 0 {
		values.Set("limit", strconv.Itoa(query.Limit))
	}
	if query.AcceptanceID != 0 {
		values.Set("acceptance_id", strconv.FormatInt(query.AcceptanceID, 10))
	}
	path := "/v1/event-replays/" + url.PathEscape(jobID) + "/items"
	if encoded := values.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return path
}

func (c *Client) RetryFailedEventReplayBackfill(ctx context.Context, jobID string, limit int) (EventReplayBackfillRetryResponse, error) {
	var out EventReplayBackfillRetryResponse
	request := EventReplayBackfillRetryRequest{}
	if limit > 0 {
		request.Limit = &limit
	}
	err := c.do(ctx, http.MethodPost, "/v1/event-replays/"+url.PathEscape(jobID)+"/retry-failed", request, &out)
	return out, err
}
