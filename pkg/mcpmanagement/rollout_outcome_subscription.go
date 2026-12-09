package mcpmanagement

import (
	"context"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

const subscribeRolloutOutcomesTool = "gregale_subscribe_rollout_outcomes"

type rolloutOutcomeSubscriptionArgs struct {
	App       string `json:"app" jsonschema:"Production app slug with diagnostic consent"`
	WebhookID string `json:"webhook_id" jsonschema:"Existing signed webhook ID on the selected app"`
}

func (m *management) subscribeRolloutOutcomes(ctx context.Context, args rolloutOutcomeSubscriptionArgs) (any, error) {
	if err := m.defaultAccess(true); err != nil {
		return nil, err
	}
	id, err := uuid.Parse(args.WebhookID)
	if err != nil || id == uuid.Nil {
		return nil, invalid("invalid_argument", "webhook_id must be an existing webhook UUID")
	}
	app, err := m.requestApp(ctx, args.App)
	if err != nil {
		return nil, err
	}
	if !app.SupportsProductionServingVerification() {
		return nil, invalid("invalid_argument", "select the production app for the comparison rollout")
	}
	out, err := m.client.SubscribeAppWebhookToRolloutOutcomes(ctx, args.App, id.String())
	if err != nil {
		return nil, err
	}
	if out.AppID != app.ID || out.App != args.App || out.WebhookID != id.String() || out.Event != api.RolloutOutcomeRecordedWebhookEvent ||
		(out.Status != "subscribed" && out.Status != "already_subscribed") {
		return nil, invalid("invalid_response", "subscription did not match the selected app, webhook and event")
	}
	return out, nil
}
