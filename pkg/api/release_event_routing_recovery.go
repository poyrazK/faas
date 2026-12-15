package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

type ReleaseEventRoutingRecoveryPreview struct {
	UnverifiedReceipts   []ReleaseEventRoutingReceiptEvidence `json:"unverified_receipts,omitempty"`
	WindowStart          time.Time                            `json:"window_start"`
	WindowEnd            time.Time                            `json:"window_end"`
	ScannedFrom          *time.Time                           `json:"scanned_from,omitempty"`
	ScannedThrough       *time.Time                           `json:"scanned_through,omitempty"`
	CoverageReasons      []string                             `json:"coverage_reasons,omitempty"`
	NextCursor           string                               `json:"next_cursor,omitempty"`
	ExaminedCount        int                                  `json:"examined_count"`
	UnverifiedCount      int                                  `json:"unverified_count"`
	IncidentID           string                               `json:"incident_id"`
	SubscriberApp        string                               `json:"subscriber_app"`
	SubscriberDeployment string                               `json:"subscriber_deployment_id"`
	Groups               []ReleaseEventRoutingRecoveryGroup   `json:"groups"`
	Partial              bool                                 `json:"partial,omitempty"`
}

type ReleaseEventRoutingRecoveryGroup struct {
	Target    ReleaseEventRecoveryTarget    `json:"target"`
	Receipts  []ReleaseEventRecoveryReceipt `json:"receipts"`
	Selection string                        `json:"selection"`
}

const (
	ReleaseEventRoutingReceiptUnverified = "unverified"
	ReleaseEventRoutingReceiptVerified   = "verified_delivery"
	ReleaseEventRoutingReceiptEligible   = "eligible_for_recovery"
	ReleaseEventRoutingReceiptIneligible = "ineligible"
	ReleaseEventRoutingReceiptApproved   = "recovery_approved"

	ReleaseEventRoutingReasonRoutingPending       = "routing_pending"
	ReleaseEventRoutingReasonHandlerPending       = "handler_pending"
	ReleaseEventRoutingReasonHistoryMissing       = "history_missing"
	ReleaseEventRoutingReasonDeploymentUnverified = "deployment_unverified"
	ReleaseEventRoutingReasonEvidenceLimit        = "evidence_limit"
)

type ReleaseEventRoutingReceiptEvidence struct {
	Receipt          ReleaseEventRecoveryReceipt         `json:"receipt"`
	Status           string                              `json:"status"`
	Reason           string                              `json:"reason,omitempty"`
	ObservedAt       time.Time                           `json:"observed_at"`
	Recovery         *ReleaseEventRoutingRecoveryGroup   `json:"recovery,omitempty"`
	ApprovedRecovery *ReleaseEventRoutingReceiptRecovery `json:"approved_recovery,omitempty"`
}

// ReleaseEventRoutingReceiptRecovery reports the existing approved backfill's exact item.
type ReleaseEventRoutingReceiptRecovery struct {
	JobID           string                  `json:"job_id"`
	ItemURL         string                  `json:"item_url"`
	RoutingState    string                  `json:"routing_state"`
	RoutingAttempts int                     `json:"routing_attempts"`
	FailureCode     string                  `json:"failure_code,omitempty"`
	Execution       *EventRecoveryExecution `json:"execution,omitempty"`
	InvocationURL   string                  `json:"invocation_url,omitempty"`
}

type ReleaseEventRoutingReceiptQuery struct {
	EventSource        string
	EventID            string
	ExpectedAcceptedAt *time.Time
}

func (c *Client) RecheckReleaseEventRoutingReceipt(ctx context.Context, deploymentID, incidentID string, query ReleaseEventRoutingReceiptQuery) (ReleaseEventRoutingReceiptEvidence, error) {
	values := url.Values{"source": {query.EventSource}, "event_id": {query.EventID}}
	if query.ExpectedAcceptedAt != nil {
		values.Set("expected_accepted_at", query.ExpectedAcceptedAt.Format(time.RFC3339Nano))
	}
	var out ReleaseEventRoutingReceiptEvidence
	path := releaseEventRoutingRecoveryURL(deploymentID, incidentID) + "/receipt?" + values.Encode()
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

func releaseEventRoutingRecoveryURL(deploymentID, incidentID string) string {
	return "/v1/deployments/" + url.PathEscape(deploymentID) + "/event-routing-incidents/" + url.PathEscape(incidentID) + "/recovery"
}

func (c *Client) PreviewReleaseEventRoutingRecovery(ctx context.Context, deploymentID, incidentID string) (ReleaseEventRoutingRecoveryPreview, error) {
	return c.PreviewReleaseEventRoutingRecoveryPage(ctx, deploymentID, incidentID, "")
}

func (c *Client) PreviewReleaseEventRoutingRecoveryPage(ctx context.Context, deploymentID, incidentID, after string) (ReleaseEventRoutingRecoveryPreview, error) {
	var out ReleaseEventRoutingRecoveryPreview
	path := releaseEventRoutingRecoveryURL(deploymentID, incidentID)
	if after != "" {
		path += "?" + url.Values{"after": {after}}.Encode()
	}
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

func (c *Client) ApplyReleaseEventRoutingRecovery(ctx context.Context, deploymentID, incidentID, selection string) (EventReplayBackfillJobResponse, error) {
	var out EventReplayBackfillJobResponse
	err := c.do(ctx, http.MethodPost, releaseEventRoutingRecoveryURL(deploymentID, incidentID), ReleaseEventRecoveryRequest{Selection: selection}, &out)
	return out, err
}
