package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

const RolloutOutcomeRecordedWebhookEvent = "rollout.outcome.recorded"

const RolloutInvestigationReadyWebhookEvent = "rollout.investigation.ready"

type RolloutInvestigationReadyWebhookPayload struct {
	EventID                 string                             `json:"event_id"`
	InvestigationID         string                             `json:"investigation_id"`
	AppID                   string                             `json:"app_id"`
	App                     string                             `json:"app"`
	Status                  string                             `json:"status"`
	PromotionAttemptID      string                             `json:"promotion_attempt_id"`
	DeploymentID            string                             `json:"deployment_id"`
	PredecessorDeploymentID string                             `json:"predecessor_deployment_id"`
	CandidateHTTPStatus     int                                `json:"candidate_http_status"`
	CompletedAt             time.Time                          `json:"completed_at"`
	HistoryPath             string                             `json:"history_path"`
	Restoration             *RolloutOutcomeWebhookVerification `json:"restoration,omitempty"`
	RepairLookup            *RolloutInvestigationRepairLookup  `json:"repair_lookup,omitempty"`
}

type RolloutInvestigationRepairLookup struct {
	Tool      string                         `json:"tool"`
	Arguments RolloutInvestigationRepairArgs `json:"arguments"`
}

type RolloutInvestigationRepairArgs struct {
	App                string `json:"app"`
	PromotionAttemptID string `json:"promotion_attempt_id"`
}

// RolloutOutcomeWebhookPayload identifies the exact terminal comparison
// rollout. Current traffic and possible rollback actions are read via HistoryPath.
type RolloutOutcomeWebhookPayload struct {
	EventID                 string                             `json:"event_id"`
	AppID                   string                             `json:"app_id"`
	App                     string                             `json:"app"`
	Status                  string                             `json:"status"`
	PromotionAttemptID      string                             `json:"promotion_attempt_id"`
	DeploymentID            string                             `json:"deployment_id"`
	PredecessorDeploymentID string                             `json:"predecessor_deployment_id"`
	ComparisonID            string                             `json:"comparison_id"`
	FinishedAt              time.Time                          `json:"finished_at"`
	Path                    string                             `json:"path"`
	HistoryPath             string                             `json:"history_path"`
	Verification            *RolloutOutcomeWebhookVerification `json:"verification,omitempty"`
}

type RolloutOutcomeWebhookVerification struct {
	ObservedDeploymentID string    `json:"observed_deployment_id"`
	HTTPStatus           int       `json:"http_status"`
	CheckedAt            time.Time `json:"checked_at"`
}

type RolloutOutcomeSubscription struct {
	App       string `json:"app"`
	AppID     string `json:"app_id"`
	WebhookID string `json:"webhook_id"`
	Event     string `json:"event"`
	Status    string `json:"status"`
}

func (c *Client) SubscribeAppWebhookToRolloutOutcomes(ctx context.Context, app, webhookID string) (RolloutOutcomeSubscription, error) {
	var out RolloutOutcomeSubscription
	path := "/v1/apps/" + url.PathEscape(app) + "/webhooks/" + url.PathEscape(webhookID) + "/rollout-outcomes"
	err := c.do(ctx, http.MethodPost, path, nil, &out)
	return out, err
}
