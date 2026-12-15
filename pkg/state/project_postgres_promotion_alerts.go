package state

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type PostgresPromotionQueryAlertTarget struct {
	api.PostgresPromotionQueryAlertPolicy
	Receiver ProjectBackupScheduleFirstRunWebhookTarget
}

var ErrPostgresPromotionQueryAlertReceiver = errors.New("PostgreSQL promotion regression webhook unavailable")

type PostgresPromotionQueryAlertDeliveryGuard interface {
	PostgresPromotionQueryAlertDeliveryAllowed(context.Context, AppWebhookDelivery, AppWebhook) (bool, error)
}

func setPostgresPromotionQueryAlertPolicy(ctx context.Context, tx pgx.Tx, env ProjectEnvironment, orgID, bindingID, appID string, target *PostgresPromotionQueryAlertTarget) error {
	q := sqlc.New()
	environment, binding := mustPgUUID(env.ID), mustPgUUID(bindingID)
	if target == nil {
		return q.DeletePostgresPromotionQueryAlertPolicy(ctx, tx, sqlc.DeletePostgresPromotionQueryAlertPolicyParams{
			EnvironmentID: environment, KeepBindingID: binding,
		})
	}
	policy := target.PostgresPromotionQueryAlertPolicy
	if policy.WebhookID == "" {
		return q.DeletePostgresPromotionQueryAlertPolicy(ctx, tx, sqlc.DeletePostgresPromotionQueryAlertPolicyParams{EnvironmentID: environment})
	}
	if target.Receiver.AppID != appID || target.Receiver.WebhookID != policy.WebhookID {
		return ErrPostgresPromotionQueryAlertReceiver
	}
	app, webhook := mustPgUUID(appID), mustPgUUID(policy.WebhookID)
	_, err := q.GetProjectBackupScheduleFirstRunWebhookReceiver(ctx, tx, sqlc.GetProjectBackupScheduleFirstRunWebhookReceiverParams{
		AppID: app, WebhookID: webhook, ProjectID: mustPgUUID(env.ProjectID),
		OrganizationID: mustPgUUID(orgID), ReceiverSha256: target.Receiver.ReceiverSHA256[:], EventType: api.PostgresPromotionQueryRegressionWebhookEvent,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrPostgresPromotionQueryAlertReceiver
	}
	if err != nil {
		return err
	}
	return q.SavePostgresPromotionQueryAlertPolicy(ctx, tx, sqlc.SavePostgresPromotionQueryAlertPolicyParams{
		EnvironmentID: environment, BindingID: binding, AppID: app, WebhookID: webhook,
		ReceiverSha256: target.Receiver.ReceiverSHA256[:], MinLatencyIncreasePercent: int32(policy.MinLatencyIncreasePercent),
		MinAddedExecutionMsPerMinute: int32(policy.MinAddedExecutionMSPerMinute),
	})
}

// Use the same delivery lifecycle projection in the promotion detail and history.
func postgresPromotionQueryNotification(promotionID, alertStatus, code, deliveryID, deliveryStatus string, attempt int32) *api.PostgresPromotionQueryNotification {
	if alertStatus == "" {
		return nil
	}
	status := alertStatus
	if alertStatus == "queued" {
		switch deliveryStatus {
		case "succeeded":
			status = "delivered"
		case "dead", "failed":
			status = "failed"
		case "pending", "in_flight":
			if attempt > 0 {
				status = "retrying"
			}
		case "":
			if deliveryID == "" {
				return nil
			}
			status = "delivery_unavailable"
		}
	}
	out := &api.PostgresPromotionQueryNotification{Status: status, Code: code, DeliveryID: deliveryID}
	if status != "not_triggered" {
		out.EventID = promotionID
	}
	return out
}

func postgresPromotionQueryAlertDecision(result api.PostgresPromotionQueryImpact, percent, addedMS int) (string, string) {
	return evaluatePostgresPromotionQueryAlert(result, percent, addedMS, nil)
}

func evaluatePostgresPromotionQueryAlert(result api.PostgresPromotionQueryImpact, percent, addedMS int, onMatch func(api.PostgresQueryComparisonRow)) (string, string) {
	if result.Status != "compared" || result.Comparison == nil || result.Comparison.Verdict != "compared" {
		return "not_triggered", "insufficient_evidence"
	}
	matched := false
	for _, row := range result.Comparison.Queries {
		if row.Verdict != "slower" || row.Before == nil || row.After == nil || row.Before.MeanExecutionMS <= 0 {
			continue
		}
		if row.After.MeanExecutionMS >= row.Before.MeanExecutionMS*float64(100+percent)/100 &&
			row.After.ExecutionMSPerMinute-row.Before.ExecutionMSPerMinute >= float64(addedMS) {
			matched = true
			if onMatch == nil {
				break
			}
			onMatch(row)
		}
	}
	if matched {
		return "pending", "query_regression_detected"
	}
	return "not_triggered", "below_notification_threshold"
}

func (s *PgStore) RelayPostgresPromotionQueryAlert(ctx context.Context, now time.Time) error {
	ctx = WithBackgroundWork(ctx)
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		promotion, err := q.ClaimPostgresPromotionQueryAlert(ctx, tx, pgtype.Timestamptz{Time: now, Valid: true})
		if err != nil {
			return mapErr(err)
		}
		target, err := q.ReadPostgresPromotionQueryAlertTarget(ctx, tx, sqlc.ReadPostgresPromotionQueryAlertTargetParams{PromotionID: promotion})
		if errors.Is(err, pgx.ErrNoRows) {
			return skipPostgresPromotionQueryAlert(ctx, tx, promotion, "notification_policy_changed")
		}
		if err != nil {
			return err
		}
		receiver, err := q.GetProjectBackupScheduleFirstRunWebhookReceiver(ctx, tx, postgresPromotionQueryAlertReceiver(target))
		if errors.Is(err, pgx.ErrNoRows) {
			return skipPostgresPromotionQueryAlert(ctx, tx, promotion, "notification_receiver_changed")
		}
		if err != nil {
			return err
		}
		payload := api.PostgresPromotionQueryRegressionPayload{
			SchemaVersion: 1, EventID: promotion.String(), PromotionID: promotion.String(), DatabaseID: target.DatabaseID.String(),
			Scope: "database_wide", Code: "query_regression_detected", Organization: receiver.OrganizationSlug,
			FollowUp: api.PostgresPromotionQueryIncidentCall{
				Tool: api.PostgresPromotionQueryIncidentTool,
				Arguments: api.PostgresPromotionQueryIncidentArguments{
					App: target.AppSlug, Project: receiver.ProjectSlug, Environment: target.ToEnvironment,
					Database: target.DatabaseID.String(), PromotionID: promotion.String(),
				},
			},
		}
		var snapshot api.PostgresPromotionTimelineSnapshot
		if len(target.TimelineSnapshot) > 0 && json.Unmarshal(target.TimelineSnapshot, &snapshot) == nil &&
			snapshot.Status == "saved" && snapshot.SchemaVersion == postgresPromotionTimelineSchemaVersion &&
			snapshot.ExpiresAt != nil && target.ExpiresAt.Valid && snapshot.ExpiresAt.Equal(target.ExpiresAt.Time) {
			payload.TimelineFollowUp = savedPostgresPromotionTimelineFollowUp(receiver.ProjectSlug, target.ToEnvironment, promotion.String())
			payload.TimelineExpiresAt = snapshot.ExpiresAt
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		id, err := enqueuePinnedProjectWebhookDelivery(ctx, tx, receiver, target.AppID, target.WebhookID,
			AppWebhookEventPostgresPromotionQueryRegression, raw, now)
		switch {
		case errors.Is(err, ErrNotFound):
			return skipPostgresPromotionQueryAlert(ctx, tx, promotion, "notification_receiver_unavailable")
		case errors.Is(err, ErrQuotaExceeded):
			return q.ReschedulePostgresPromotionQueryAlert(ctx, tx, sqlc.ReschedulePostgresPromotionQueryAlertParams{
				PromotionID: promotion, AvailableAt: pgtype.Timestamptz{Time: now.Add(time.Minute), Valid: true},
			})
		case err != nil:
			return err
		}
		return q.MarkPostgresPromotionQueryAlertQueued(ctx, tx, sqlc.MarkPostgresPromotionQueryAlertQueuedParams{
			PromotionID: promotion, DeliveryID: id,
		})
	})
}

func skipPostgresPromotionQueryAlert(ctx context.Context, tx pgx.Tx, promotion pgtype.UUID, code string) error {
	return sqlc.New().SkipPostgresPromotionQueryAlert(ctx, tx, sqlc.SkipPostgresPromotionQueryAlertParams{PromotionID: promotion, Code: code})
}

func postgresPromotionQueryAlertReceiver(target sqlc.ReadPostgresPromotionQueryAlertTargetRow) sqlc.GetProjectBackupScheduleFirstRunWebhookReceiverParams {
	return sqlc.GetProjectBackupScheduleFirstRunWebhookReceiverParams{
		AppID: target.AppID, WebhookID: target.WebhookID, ProjectID: target.ProjectID, OrganizationID: target.OrgID,
		ReceiverSha256: target.ReceiverSha256, EventType: api.PostgresPromotionQueryRegressionWebhookEvent,
	}
}

func (s *PgStore) PostgresPromotionQueryAlertDeliveryAllowed(ctx context.Context, delivery AppWebhookDelivery, hook AppWebhook) (bool, error) {
	if delivery.Event != AppWebhookEventPostgresPromotionQueryRegression || hook.ID != delivery.WebhookID ||
		hook.AppID != delivery.AppID || hook.AccountID != delivery.AccountID {
		return false, nil
	}
	q := sqlc.New()
	target, err := q.ReadPostgresPromotionQueryAlertTarget(ctx, s.pool, sqlc.ReadPostgresPromotionQueryAlertTargetParams{DeliveryID: mustPgUUID(delivery.ID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	targetHash := sha256.Sum256([]byte(hook.TargetURL))
	if target.AppID.String() != delivery.AppID || target.WebhookID.String() != delivery.WebhookID || !bytes.Equal(target.ReceiverSha256, targetHash[:]) {
		return false, nil
	}
	receiver, err := q.GetProjectBackupScheduleFirstRunWebhookReceiver(ctx, s.pool, postgresPromotionQueryAlertReceiver(target))
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil && receiver.AccountID.String() == delivery.AccountID, err
}

var _ PostgresPromotionQueryAlertDeliveryGuard = (*PgStore)(nil)
