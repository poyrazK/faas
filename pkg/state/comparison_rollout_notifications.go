package state

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// The verifier's successful lease update and its webhook fan-out commit together.
// The saved traffic timestamp and original path fence late and unrelated GETs.
func (s *PgStore) completeComparisonRolloutCheck(ctx context.Context, params sqlc.CompleteProductionPromotionCheckParams, result api.PromotionServingVerification) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlc.New()
	// The webhook delivery fence locks the app. Acquire that lock before
	// updating the receipt to preserve the traffic transaction's lock order.
	if _, err := q.LockComparisonRolloutNotificationApp(ctx, tx, params.AppID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	rows, err := q.CompleteProductionPromotionCheck(ctx, tx, params)
	if err != nil {
		return err
	}
	if rows == 1 && (result.Status == api.PromotionServingVerified || result.Status == api.PromotionServingFailed) {
		if err := enqueueComparisonRolloutVerification(ctx, tx, q, params, result); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func enqueueComparisonRolloutVerification(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, params sqlc.CompleteProductionPromotionCheckParams, result api.PromotionServingVerification) error {
	transition, err := q.ReadComparisonRolloutCompletion(ctx, tx, sqlc.ReadComparisonRolloutCompletionParams{
		AppID: params.AppID, AttemptID: params.AttemptID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !api.ValidPreviewReviewPath(transition.Path) ||
		exactComparisonResponse(&result, transition.DeploymentID, transition.Path, transition.FinishedAt.Time) == nil {
		return nil
	}
	if result.Status == api.PromotionServingFailed && result.HTTPStatus >= 500 && result.HTTPStatus <= 599 {
		if err := q.EnqueueComparisonRolloutInvestigation(ctx, tx, sqlc.EnqueueComparisonRolloutInvestigationParams{
			AppID: params.AppID, AttemptID: params.AttemptID,
		}); err != nil {
			return err
		}
	}
	proof, err := json.Marshal(api.RolloutOutcomeWebhookVerification{
		ObservedDeploymentID: result.ObservedDeploymentID, HTTPStatus: result.HTTPStatus, CheckedAt: result.CheckedAt,
	})
	if err != nil {
		return err
	}
	return q.EnqueueComparisonRolloutOutcome(ctx, tx, sqlc.EnqueueComparisonRolloutOutcomeParams{
		AppID: params.AppID, AttemptID: params.AttemptID, Outcome: result.Status, Proof: proof,
	})
}

type RolloutOutcomeSubscriptionStore interface {
	SubscribeAppWebhookToRolloutOutcomes(context.Context, string, string, string) (string, error)
}

func (s *PgStore) SubscribeAppWebhookToRolloutOutcomes(ctx context.Context, accountID, appID, webhookID string) (string, error) {
	status, err := sqlc.New().SubscribeAppWebhookToRolloutOutcomes(ctx, s.pool, sqlc.SubscribeAppWebhookToRolloutOutcomesParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), WebhookID: mustPgUUID(webhookID),
		FilterLimit: api.AppWebhookEventFilterLenMax, ReservedUrlPrefix: api.APISandboxWebhookReceiverPrefix,
	})
	return status, mapErr(err)
}

func (m *MemStore) SubscribeAppWebhookToRolloutOutcomes(_ context.Context, accountID, appID, webhookID string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	row, ok := m.appWebhooks[webhookID]
	if !ok || row.AppID != appID || row.AccountID != accountID ||
		(row.Scope != "" && row.Scope != AppWebhookScopeApp) || strings.HasPrefix(row.TargetURL, api.APISandboxWebhookReceiverPrefix) {
		return "", ErrNotFound
	}
	switch {
	case !row.Enabled:
		return "disabled", nil
	case string(row.DeliveryFormat) == api.AppWebhookDeliveryFormatDatadog:
		return "unsupported_format", nil
	case len(row.EventFilter) == 0 || slices.Contains(row.EventFilter, api.RolloutOutcomeRecordedWebhookEvent):
		return "already_subscribed", nil
	case len(row.EventFilter) >= api.AppWebhookEventFilterLenMax:
		return "filter_full", nil
	}
	row.EventFilter = append(slices.Clone(row.EventFilter), api.RolloutOutcomeRecordedWebhookEvent)
	row.UpdatedAt = time.Now().UTC()
	m.appWebhooks[webhookID] = row
	return "subscribed", nil
}
