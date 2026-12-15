package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

const (
	ReleaseEventRoutingImpactMissed     = "missed_subscriber"
	ReleaseEventRoutingImpactExtra      = "extra_subscriber"
	ReleaseEventRoutingImpactUnverified = "unverified"
)

// ReleaseEventRoutingImpact reports the publisher's retained receipt evidence
// for one routing incident. Counts represent receipts and can overlap.
type ReleaseEventRoutingImpact struct {
	IncidentID            string                             `json:"incident_id"`
	DeploymentID          string                             `json:"deployment_id"`
	WindowStart           time.Time                          `json:"window_start"`
	WindowEnd             time.Time                          `json:"window_end"`
	ObservedAt            time.Time                          `json:"observed_at"`
	ScannedFrom           *time.Time                         `json:"scanned_from,omitempty"`
	ScannedThrough        *time.Time                         `json:"scanned_through,omitempty"`
	Coverage              string                             `json:"coverage"`
	CoverageReasons       []string                           `json:"coverage_reasons,omitempty"`
	ExaminedCount         int                                `json:"examined_count"`
	MatchedCount          int                                `json:"matched_count"`
	MissedSubscriberCount int                                `json:"missed_subscriber_count"`
	ExtraSubscriberCount  int                                `json:"extra_subscriber_count"`
	UnverifiedCount       int                                `json:"unverified_count"`
	Findings              []ReleaseEventRoutingImpactFinding `json:"findings"`
}

type ReleaseEventRoutingImpactFinding struct {
	Kind    string                      `json:"kind"`
	Receipt ReleaseEventRecoveryReceipt `json:"receipt"`
}

func ReleaseEventRoutingImpactURL(deploymentID, incidentID string) string {
	return "/v1/deployments/" + url.PathEscape(deploymentID) + "/event-routing-incidents/" + url.PathEscape(incidentID) + "/impact"
}

func (c *Client) GetReleaseEventRoutingImpact(ctx context.Context, deploymentID, incidentID string) (ReleaseEventRoutingImpact, error) {
	var out ReleaseEventRoutingImpact
	return out, c.do(ctx, http.MethodGet, ReleaseEventRoutingImpactURL(deploymentID, incidentID), nil, &out)
}
