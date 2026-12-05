package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	ReleaseEventRoutingRecoveryRoutingPending   = "routing_pending"
	ReleaseEventRoutingRecoveryRoutingRetryable = "routing_retryable"
	ReleaseEventRoutingRecoveryRoutingTerminal  = "routing_terminal"
	ReleaseEventRoutingRecoveryHandlerPending   = "handler_pending"
	ReleaseEventRoutingRecoveryHandlerTerminal  = "handler_terminal"
	ReleaseEventRoutingRecoveryUnknown          = "unknown"
)

type ReleaseEventRoutingRecoveryStatusOptions struct {
	After         string
	Limit         int
	RetryableOnly bool
}

type ReleaseEventRoutingRecoveryStatus struct {
	IncidentID string                                  `json:"incident_id"`
	ObservedAt time.Time                               `json:"observed_at"`
	Items      []ReleaseEventRoutingRecoveryStatusItem `json:"items"`
	NextCursor string                                  `json:"next_cursor,omitempty"`
}

type ReleaseEventRoutingRecoveryStatusItem struct {
	JobID            string                                   `json:"job_id"`
	EventSource      string                                   `json:"event_source"`
	EventID          string                                   `json:"event_id"`
	AcceptedAt       time.Time                                `json:"accepted_at"`
	ReceiptAvailable bool                                     `json:"receipt_available"`
	ItemURL          string                                   `json:"item_url"`
	Status           string                                   `json:"status"`
	RoutingState     string                                   `json:"routing_state"`
	RoutingAttempts  int                                      `json:"routing_attempts"`
	RoutingReason    string                                   `json:"routing_reason,omitempty"`
	Execution        *EventRecoveryExecution                  `json:"execution,omitempty"`
	Retry            *ReleaseEventRoutingRecoveryRetryRequest `json:"retry,omitempty"`
	DeferredRetry    *ReleaseEventRoutingDeferredRetry        `json:"deferred_retry,omitempty"`
	RetryBatchID     string                                   `json:"retry_batch_id,omitempty"`
}

type ReleaseEventRoutingDeferredRetry struct {
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

// ReleaseEventRoutingRecoveryRetryRequest identifies one observed failed attempt.
// The acceptance ID and routing generation use decimal strings for exact JSON round trips.
type ReleaseEventRoutingRecoveryRetryRequest struct {
	JobID              string    `json:"job_id"`
	AcceptanceID       string    `json:"acceptance_id"`
	ExpectedAcceptedAt time.Time `json:"expected_accepted_at"`
	ExpectedGeneration string    `json:"expected_generation"`
	DeferOnCapacity    bool      `json:"defer_on_capacity,omitempty"`
}

func (c *Client) GetReleaseEventRoutingRecoveryStatus(ctx context.Context, deploymentID, incidentID string, options ReleaseEventRoutingRecoveryStatusOptions) (ReleaseEventRoutingRecoveryStatus, error) {
	var out ReleaseEventRoutingRecoveryStatus
	query := url.Values{}
	if options.After != "" {
		query.Set("after", options.After)
	}
	if options.Limit != 0 {
		query.Set("limit", strconv.Itoa(options.Limit))
	}
	if options.RetryableOnly {
		query.Set("retryable_only", "true")
	}
	path := releaseEventRoutingRecoveryURL(deploymentID, incidentID) + "/status"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

func (c *Client) RetryReleaseEventRoutingRecoveryItem(ctx context.Context, deploymentID, incidentID string, request ReleaseEventRoutingRecoveryRetryRequest) (EventReplayBackfillRetryResponse, error) {
	var out EventReplayBackfillRetryResponse
	err := c.do(ctx, http.MethodPost, releaseEventRoutingRecoveryURL(deploymentID, incidentID)+"/retry", request, &out)
	return out, err
}
