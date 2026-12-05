package api

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"time"
)

const ReleaseEventRoutingRetryBatchMaxItems = EventReplayPreviewPageMax

const ReleaseEventRoutingRetryBatchFinishedWebhook = "deployment.event_routing_retry_batch_finished"
const ReleaseEventRoutingRetryHandlerFinishedWebhook = "deployment.event_routing_retry_handler_finished"
const ReleaseEventRoutingHandlerRetrySelectionFinishedWebhook = "deployment.event_routing_handler_retry_selection_finished"
const ReleaseEventRoutingHandlerRetryProtectionExpiringWebhook = "deployment.event_routing_handler_retry_protection_expiring"

type ReleaseEventRoutingRetryBatchFinishedWebhookPayload struct {
	EventID      string                                     `json:"event_id"`
	BatchID      string                                     `json:"batch_id"`
	IncidentID   string                                     `json:"incident_id"`
	DeploymentID string                                     `json:"deployment_id"`
	FinishedAt   time.Time                                  `json:"finished_at"`
	Counts       ReleaseEventRoutingRetryBatchOutcomeCounts `json:"counts"`
	ResultsURL   string                                     `json:"results_url"`
}

type ReleaseEventRoutingRetryBatchOutcomeCounts struct {
	Total         int `json:"total"`
	Succeeded     int `json:"succeeded"`
	RoutingFailed int `json:"routing_failed"`
	HandlerFailed int `json:"handler_failed"`
	Cancelled     int `json:"cancelled"`
	Filtered      int `json:"filtered"`
	Stopped       int `json:"stopped"`
	Unavailable   int `json:"unavailable"`
}

type ReleaseEventRoutingRetryHandlerFinishedWebhookPayload struct {
	EventID      string                                      `json:"event_id"`
	BatchID      string                                      `json:"batch_id"`
	IncidentID   string                                      `json:"incident_id"`
	DeploymentID string                                      `json:"deployment_id"`
	FinishedAt   time.Time                                   `json:"finished_at"`
	Item         ReleaseEventRoutingRetryHandlerFinishedItem `json:"item"`
	Original     ReleaseEventRoutingRetryBatchHandlerReplay  `json:"original"`
	Replay       ReleaseEventRoutingRetryBatchHandlerReplay  `json:"replay"`
	ResultsURL   string                                      `json:"results_url"`
}

type ReleaseEventRoutingRetryHandlerFinishedItem struct {
	Position          int       `json:"position"`
	JobID             string    `json:"job_id"`
	AcceptanceID      string    `json:"acceptance_id"`
	AcceptedAt        time.Time `json:"accepted_at"`
	RoutingGeneration string    `json:"routing_generation"`
}

type ReleaseEventRoutingHandlerRetrySelectionFinishedWebhookPayload struct {
	EventID      string                                                `json:"event_id"`
	BatchID      string                                                `json:"batch_id"`
	SelectionID  string                                                `json:"selection_id"`
	IncidentID   string                                                `json:"incident_id"`
	DeploymentID string                                                `json:"deployment_id"`
	FinishedAt   time.Time                                             `json:"finished_at"`
	Counts       ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts `json:"counts"`
	ResultsURL   string                                                `json:"results_url"`
	DashboardURL string                                                `json:"dashboard_url,omitempty"`
}

type ReleaseEventRoutingHandlerRetryProtectionExpiringWebhookPayload struct {
	EventID                string    `json:"event_id"`
	BatchID                string    `json:"batch_id"`
	SelectionID            string    `json:"selection_id"`
	IncidentID             string    `json:"incident_id"`
	DeploymentID           string    `json:"deployment_id"`
	TargetDeploymentID     string    `json:"target_deployment_id"`
	ObservedAt             time.Time `json:"observed_at"`
	ReceiptProtectionUntil time.Time `json:"receipt_protection_until"`
	ProtectedItemCount     int       `json:"protected_item_count"`
	ResultsURL             string    `json:"results_url"`
	DashboardURL           string    `json:"dashboard_url"`
}

type ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts struct {
	Total       int `json:"total"`
	Succeeded   int `json:"succeeded"`
	Failed      int `json:"failed"`
	Cancelled   int `json:"cancelled"`
	Skipped     int `json:"skipped"`
	Unavailable int `json:"unavailable"`
}

type ReleaseEventRoutingRetryBatchRequest struct {
	IdempotencyKey string                                    `json:"idempotency_key"`
	Items          []ReleaseEventRoutingRecoveryRetryRequest `json:"items"`
}

type ReleaseEventRoutingRetryBatchSummary struct {
	BatchID      string                                     `json:"batch_id"`
	CreatedAt    time.Time                                  `json:"created_at"`
	ItemCount    int                                        `json:"item_count"`
	PendingCount int                                        `json:"pending_count"`
	WaitingCount int                                        `json:"waiting_count"`
	QueuedCount  int                                        `json:"queued_count"`
	StoppedCount int                                        `json:"stopped_count"`
	Cancellation *ReleaseEventRoutingRetryBatchCancellation `json:"cancellation,omitempty"`
}

type ReleaseEventRoutingRetryBatchCancellation struct {
	ActorAccountID string    `json:"actor_account_id"`
	CancelledAt    time.Time `json:"cancelled_at"`
	CancelledCount int       `json:"cancelled_count"`
}

type ReleaseEventRoutingRetryBatchItem struct {
	JobID               string                                 `json:"job_id"`
	AcceptanceID        string                                 `json:"acceptance_id"`
	Generation          string                                 `json:"generation"`
	AcceptedAt          time.Time                              `json:"accepted_at"`
	EventSource         string                                 `json:"event_source,omitempty"`
	EventID             string                                 `json:"event_id,omitempty"`
	ItemURL             string                                 `json:"item_url,omitempty"`
	State               string                                 `json:"state"`
	Reason              string                                 `json:"reason,omitempty"`
	CancelledByOperator bool                                   `json:"cancelled_by_operator,omitempty"`
	Delivery            *ReleaseEventRoutingRetryBatchDelivery `json:"delivery,omitempty"`
}

type ReleaseEventRoutingRetryBatchDelivery struct {
	RoutingGeneration string                                       `json:"routing_generation,omitempty"`
	Status            string                                       `json:"status"`
	RoutingState      string                                       `json:"routing_state,omitempty"`
	RoutingReason     string                                       `json:"routing_reason,omitempty"`
	Execution         *EventRecoveryExecution                      `json:"execution,omitempty"`
	HandlerRetry      *ReleaseEventRoutingRetryBatchHandlerRequest `json:"handler_retry,omitempty"`
	HandlerReplay     *ReleaseEventRoutingRetryBatchHandlerReplay  `json:"handler_replay,omitempty"`
}

type ReleaseEventRoutingRetryBatchHandlerRequest struct {
	Position                    int       `json:"position"`
	ExpectedAcceptedAt          time.Time `json:"expected_accepted_at"`
	ExpectedRoutingGeneration   string    `json:"expected_routing_generation"`
	ExpectedInvocationID        string    `json:"expected_invocation_id"`
	ExpectedInvocationCreatedAt time.Time `json:"expected_invocation_created_at"`
	ExpectedReplayGeneration    string    `json:"expected_replay_generation"`
}

type ReleaseEventRoutingRetryBatchHandlerReplay struct {
	InvocationID string                 `json:"invocation_id"`
	Execution    EventRecoveryExecution `json:"execution"`
}

type ReleaseEventRoutingRetryBatch struct {
	Batch              ReleaseEventRoutingRetryBatchSummary      `json:"batch"`
	Items              []ReleaseEventRoutingRetryBatchItem       `json:"items"`
	CanCancel          bool                                      `json:"can_cancel,omitempty"`
	LatestHandlerRetry *ReleaseEventRoutingHandlerRetrySelection `json:"latest_handler_retry,omitempty"`
}

type ReleaseEventRoutingHandlerRetrySelectionRequest struct {
	IdempotencyKey string                                        `json:"idempotency_key"`
	Items          []ReleaseEventRoutingRetryBatchHandlerRequest `json:"items"`
}

type ReleaseEventRoutingHandlerRetrySelection struct {
	ReceiptProtectionUntil *time.Time                                             `json:"receipt_protection_until,omitempty"`
	ParentSelectionID      string                                                 `json:"parent_selection_id,omitempty"`
	TargetDeploymentID     string                                                 `json:"target_deployment_id,omitempty"`
	SelectionID            string                                                 `json:"selection_id"`
	CreatedAt              time.Time                                              `json:"created_at"`
	Items                  []ReleaseEventRoutingHandlerRetrySelectionItem         `json:"items"`
	Counts                 *ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts `json:"counts,omitempty"`
	CanCancel              bool                                                   `json:"can_cancel,omitempty"`
	Cancellation           *ReleaseEventRoutingRetryBatchCancellation             `json:"cancellation,omitempty"`
}

type ReleaseEventRoutingHandlerRetrySelectionItem struct {
	WaitReason             string                                       `json:"wait_reason,omitempty"`
	CapacityWaitScope      string                                       `json:"capacity_wait_scope,omitempty"`
	CapacityWaitStartedAt  *time.Time                                   `json:"capacity_wait_started_at,omitempty"`
	NextAttemptAt          *time.Time                                   `json:"next_attempt_at,omitempty"`
	LastAttemptTrigger     string                                       `json:"last_attempt_trigger,omitempty"`
	LastAttemptAt          *time.Time                                   `json:"last_attempt_at,omitempty"`
	ReceiptProtectionUntil *time.Time                                   `json:"receipt_protection_until,omitempty"`
	Recovery               *ReleaseEventRoutingHandlerRetryItemRecovery `json:"recovery,omitempty"`
	Position               int                                          `json:"position"`
	State                  string                                       `json:"state"`
	Reason                 string                                       `json:"reason,omitempty"`
	Outcome                string                                       `json:"outcome,omitempty"`
	ReplayInvocationID     string                                       `json:"replay_invocation_id,omitempty"`
	ReplayExecution        *EventRecoveryExecution                      `json:"replay_execution,omitempty"`
	CancelledByOperator    bool                                         `json:"cancelled_by_operator,omitempty"`
}

type ReleaseEventRoutingHandlerRetryItemRecovery struct {
	Status                     string `json:"status"`
	FollowupSelectionID        string `json:"followup_selection_id,omitempty"`
	FollowupReplayInvocationID string `json:"followup_replay_invocation_id,omitempty"`
	FollowupResultsURL         string `json:"followup_results_url,omitempty"`
	FollowupDashboardURL       string `json:"followup_dashboard_url,omitempty"`
}

type ReleaseEventRoutingHandlerFollowupPreview struct {
	TargetWindowID     string                                          `json:"target_window_id,omitempty"`
	TargetDeploymentID string                                          `json:"target_deployment_id,omitempty"`
	Items              []ReleaseEventRoutingHandlerFollowupPreviewItem `json:"items"`
	CanConfirm         bool                                            `json:"can_confirm,omitempty"`
}

type ReleaseEventRoutingHandlerFollowupPreviewItem struct {
	Position           int    `json:"position"`
	ReplayInvocationID string `json:"replay_invocation_id,omitempty"`
	Eligible           bool   `json:"eligible"`
	Reason             string `json:"reason,omitempty"`
}

type ReleaseEventRoutingHandlerFollowupRequest struct {
	ProtectReceipts bool   `json:"protect_receipts,omitempty"`
	IdempotencyKey  string `json:"idempotency_key"`
	TargetWindowID  string `json:"target_window_id"`
	Positions       []int  `json:"positions"`
}

type ReleaseEventRoutingHandlerRetrySelectionSummary struct {
	NeedsAttentionCount int                                                    `json:"needs_attention_count"`
	BatchID             string                                                 `json:"batch_id,omitempty"`
	SelectionID         string                                                 `json:"selection_id"`
	CreatedAt           time.Time                                              `json:"created_at"`
	ItemCount           int                                                    `json:"item_count"`
	Status              string                                                 `json:"status"`
	Counts              *ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts `json:"counts,omitempty"`
	ResultsURL          string                                                 `json:"results_url"`
	DashboardURL        string                                                 `json:"dashboard_url"`
}

type ReleaseEventRoutingHandlerRetrySelectionPage struct {
	Selections []ReleaseEventRoutingHandlerRetrySelectionSummary `json:"selections"`
	NextCursor string                                            `json:"next_cursor,omitempty"`
}

const (
	ReleaseEventRoutingHandlerRetryFilterInProgress     = "in_progress"
	ReleaseEventRoutingHandlerRetryFilterFailed         = "failed"
	ReleaseEventRoutingHandlerRetryFilterUnavailable    = "unavailable"
	ReleaseEventRoutingHandlerRetryFilterNeedsAttention = "needs_attention"
)

func (s ReleaseEventRoutingHandlerRetrySelection) HasRemaining() bool {
	return slices.ContainsFunc(s.Items, func(item ReleaseEventRoutingHandlerRetrySelectionItem) bool {
		return item.State == "pending" || item.State == "waiting"
	})
}

type ReleaseEventRoutingRetryBatchPage struct {
	Batches    []ReleaseEventRoutingRetryBatchSummary `json:"batches"`
	NextCursor string                                 `json:"next_cursor,omitempty"`
}

func (c *Client) CreateReleaseEventRoutingRetryBatch(ctx context.Context, deploymentID, incidentID string, request ReleaseEventRoutingRetryBatchRequest) (ReleaseEventRoutingRetryBatch, error) {
	var out ReleaseEventRoutingRetryBatch
	path := releaseEventRoutingRecoveryURL(deploymentID, incidentID) + "/retry-batches"
	err := c.do(ctx, http.MethodPost, path, request, &out)
	return out, err
}

func (c *Client) ListReleaseEventRoutingRetryBatches(ctx context.Context, deploymentID, incidentID, after string) (ReleaseEventRoutingRetryBatchPage, error) {
	var out ReleaseEventRoutingRetryBatchPage
	path := releaseEventRoutingRecoveryURL(deploymentID, incidentID) + "/retry-batches"
	if after != "" {
		path += "?" + url.Values{"after": {after}}.Encode()
	}
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

func (c *Client) GetReleaseEventRoutingRetryBatch(ctx context.Context, deploymentID, incidentID, batchID string) (ReleaseEventRoutingRetryBatch, error) {
	var out ReleaseEventRoutingRetryBatch
	path := ReleaseEventRoutingRetryBatchURL(deploymentID, incidentID, batchID)
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

func (c *Client) CancelReleaseEventRoutingRetryBatch(ctx context.Context, deploymentID, incidentID, batchID string) (ReleaseEventRoutingRetryBatch, error) {
	var out ReleaseEventRoutingRetryBatch
	path := ReleaseEventRoutingRetryBatchURL(deploymentID, incidentID, batchID) + "/cancel"
	err := c.do(ctx, http.MethodPost, path, nil, &out)
	return out, err
}

func (c *Client) RetryReleaseEventRoutingBatchHandler(ctx context.Context, deploymentID, incidentID, batchID string, request ReleaseEventRoutingRetryBatchHandlerRequest) (ReleaseEventRoutingRetryBatch, error) {
	var out ReleaseEventRoutingRetryBatch
	path := ReleaseEventRoutingRetryBatchURL(deploymentID, incidentID, batchID) + "/retry-handler"
	err := c.do(ctx, http.MethodPost, path, request, &out)
	return out, err
}

func ReleaseEventRoutingRetryBatchURL(deploymentID, incidentID, batchID string) string {
	return releaseEventRoutingRecoveryURL(deploymentID, incidentID) + "/retry-batches/" + url.PathEscape(batchID)
}

func (c *Client) CreateReleaseEventRoutingHandlerRetrySelection(ctx context.Context, deploymentID, incidentID, batchID string, request ReleaseEventRoutingHandlerRetrySelectionRequest) (ReleaseEventRoutingHandlerRetrySelection, error) {
	var out ReleaseEventRoutingHandlerRetrySelection
	path := ReleaseEventRoutingRetryBatchURL(deploymentID, incidentID, batchID) + "/retry-handlers"
	err := c.do(ctx, http.MethodPost, path, request, &out)
	return out, err
}

func (c *Client) ListReleaseEventRoutingHandlerRetrySelections(ctx context.Context, deploymentID, incidentID, batchID, after string) (ReleaseEventRoutingHandlerRetrySelectionPage, error) {
	var out ReleaseEventRoutingHandlerRetrySelectionPage
	path := ReleaseEventRoutingRetryBatchURL(deploymentID, incidentID, batchID) + "/retry-handlers"
	if after != "" {
		path += "?" + url.Values{"after": {after}}.Encode()
	}
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

func (c *Client) ListReleaseEventRoutingIncidentHandlerRetrySelections(ctx context.Context, deploymentID, incidentID, filter, after string) (ReleaseEventRoutingHandlerRetrySelectionPage, error) {
	var out ReleaseEventRoutingHandlerRetrySelectionPage
	path := releaseEventRoutingRecoveryURL(deploymentID, incidentID) + "/retry-handlers"
	query := url.Values{}
	if filter != "" {
		query.Set("filter", filter)
	}
	if after != "" {
		query.Set("after", after)
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

func (c *Client) GetReleaseEventRoutingHandlerRetrySelection(ctx context.Context, deploymentID, incidentID, batchID, selectionID string) (ReleaseEventRoutingHandlerRetrySelection, error) {
	var out ReleaseEventRoutingHandlerRetrySelection
	err := c.do(ctx, http.MethodGet, ReleaseEventRoutingHandlerRetrySelectionURL(deploymentID, incidentID, batchID, selectionID), nil, &out)
	return out, err
}

func (c *Client) CancelReleaseEventRoutingHandlerRetrySelection(ctx context.Context, deploymentID, incidentID, batchID, selectionID string) (ReleaseEventRoutingHandlerRetrySelection, error) {
	var out ReleaseEventRoutingHandlerRetrySelection
	path := ReleaseEventRoutingHandlerRetrySelectionURL(deploymentID, incidentID, batchID, selectionID) + "/cancel"
	err := c.do(ctx, http.MethodPost, path, nil, &out)
	return out, err
}

func (c *Client) PreviewReleaseEventRoutingHandlerFollowup(ctx context.Context, deploymentID, incidentID, batchID, selectionID string) (ReleaseEventRoutingHandlerFollowupPreview, error) {
	var out ReleaseEventRoutingHandlerFollowupPreview
	path := ReleaseEventRoutingHandlerRetrySelectionURL(deploymentID, incidentID, batchID, selectionID) + "/follow-up"
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

func (c *Client) CreateReleaseEventRoutingHandlerFollowup(ctx context.Context, deploymentID, incidentID, batchID, selectionID string, request ReleaseEventRoutingHandlerFollowupRequest) (ReleaseEventRoutingHandlerRetrySelection, error) {
	var out ReleaseEventRoutingHandlerRetrySelection
	path := ReleaseEventRoutingHandlerRetrySelectionURL(deploymentID, incidentID, batchID, selectionID) + "/follow-up"
	err := c.do(ctx, http.MethodPost, path, request, &out)
	return out, err
}

func ReleaseEventRoutingHandlerRetrySelectionURL(deploymentID, incidentID, batchID, selectionID string) string {
	return ReleaseEventRoutingRetryBatchURL(deploymentID, incidentID, batchID) + "/retry-handlers/" + url.PathEscape(selectionID)
}

func ReleaseEventRoutingHandlerRetrySelectionDashboardURL(deploymentID, incidentID, batchID, selectionID string) string {
	return releaseEventRoutingHandlerRetrySelectionDashboardURL(deploymentID, incidentID, batchID, selectionID, false)
}

func ReleaseEventRoutingHandlerRetryProtectionDashboardURL(deploymentID, incidentID, batchID, selectionID string) string {
	return releaseEventRoutingHandlerRetrySelectionDashboardURL(deploymentID, incidentID, batchID, selectionID, true)
}

func releaseEventRoutingHandlerRetrySelectionDashboardURL(deploymentID, incidentID, batchID, selectionID string, protectedWaiting bool) string {
	query := url.Values{"routing_incident": {incidentID}, "retry_batch": {batchID}, "handler_selection": {selectionID}}
	if protectedWaiting {
		query.Set("protected_waiting", "true")
	}
	return "/dashboard/releases/" + url.PathEscape(deploymentID) + "?" + query.Encode() + "#handler-selection-results"
}
