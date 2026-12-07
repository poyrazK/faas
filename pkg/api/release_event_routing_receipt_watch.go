package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

const (
	ReleaseEventRoutingReceiptUpdatedWebhook   = "deployment.event_routing_receipt_updated"
	ReleaseEventRoutingRecoveryFinishedWebhook = "deployment.event_routing_recovery_finished"
	ReleaseEventRoutingReceiptWatching         = "watching"
	ReleaseEventRoutingReceiptExpired          = "receipt_expired"
	ReleaseEventRoutingReceiptUnavailable      = "receipt_unavailable"
)

// ReleaseEventRoutingRecoveryFinishedWebhookPayload identifies a saved outcome for one approved backfill item.
type ReleaseEventRoutingRecoveryFinishedWebhookPayload struct {
	WatchID       string     `json:"watch_id"`
	IncidentID    string     `json:"incident_id"`
	DeploymentID  string     `json:"deployment_id"`
	JobID         string     `json:"job_id"`
	EventSource   string     `json:"event_source"`
	EventID       string     `json:"event_id"`
	AcceptedAt    time.Time  `json:"accepted_at"`
	Stage         string     `json:"stage,omitempty"`
	Outcome       string     `json:"outcome"`
	RoutingReason string     `json:"routing_reason,omitempty"`
	Attempts      int        `json:"attempts"`
	CompletedAt   *time.Time `json:"completed_at,omitempty"`
	RecordedAt    time.Time  `json:"recorded_at"`
	ItemURL       string     `json:"item_url"`
	ReviewURL     string     `json:"review_url"`
}

type ReleaseEventRoutingReceiptWatchRequest struct {
	EventSource        string    `json:"event_source"`
	EventID            string    `json:"event_id"`
	ExpectedAcceptedAt time.Time `json:"expected_accepted_at"`
}

type ReleaseEventRoutingReceiptWatch struct {
	ID           string                      `json:"id"`
	IncidentID   string                      `json:"incident_id"`
	DeploymentID string                      `json:"deployment_id"`
	Receipt      ReleaseEventRecoveryReceipt `json:"receipt"`
	Status       string                      `json:"status"`
	StartedAt    time.Time                   `json:"started_at"`
	FinishedAt   *time.Time                  `json:"finished_at,omitempty"`
	ReviewURL    string                      `json:"review_url,omitempty"`
}

func (c *Client) StartReleaseEventRoutingReceiptWatch(ctx context.Context, deploymentID, incidentID string, req ReleaseEventRoutingReceiptWatchRequest) (ReleaseEventRoutingReceiptWatch, error) {
	var out ReleaseEventRoutingReceiptWatch
	path := releaseEventRoutingRecoveryURL(deploymentID, incidentID) + "/receipt-watches"
	err := c.do(ctx, http.MethodPost, path, req, &out)
	return out, err
}

func (c *Client) ReviewReleaseEventRoutingReceiptWatch(ctx context.Context, deploymentID, incidentID, watchID string) (ReleaseEventRoutingReceiptEvidence, error) {
	var out ReleaseEventRoutingReceiptEvidence
	path := releaseEventRoutingRecoveryURL(deploymentID, incidentID) + "/receipt-watches/" + url.PathEscape(watchID) + "/review"
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

// ReleaseEventRoutingReceiptReviewURL is a dashboard path that identifies the watch without a recovery selection.
func ReleaseEventRoutingReceiptReviewURL(deploymentID, incidentID, watchID string) string {
	query := url.Values{"routing_incident": {incidentID}, "receipt_watch": {watchID}}
	return "/dashboard/releases/" + url.PathEscape(deploymentID) + "?" + query.Encode() + "#receipt-review"
}
