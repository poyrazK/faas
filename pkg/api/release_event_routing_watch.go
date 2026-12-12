package api

import "time"

const (
	ReleaseEventRoutingDriftWebhook    = "deployment.event_routing_drift_detected"
	ReleaseEventRoutingRestoredWebhook = "deployment.event_routing_restored"
)

// ReleaseEventRoutingIncident is the evidence shared by the release timeline
// and routing drift webhooks.
type ReleaseEventRoutingIncident struct {
	ID             string     `json:"incident_id"`
	DeploymentID   string     `json:"deployment_id"`
	Publisher      string     `json:"publisher"`
	Code           string     `json:"code"`
	Fixture        string     `json:"fixture,omitempty"`
	App            string     `json:"app,omitempty"`
	SubscriptionID string     `json:"subscription_id,omitempty"`
	Reason         string     `json:"reason"`
	OpenedAt       time.Time  `json:"opened_at"`
	ResolvedAt     *time.Time `json:"resolved_at,omitempty"`
}
