-- App webhook delivery outbox (ADR-20261101093517).

-- name: AppWebhookDeliveryRecorded :one
-- A retried source event already recorded for this webhook needs no outbox
-- room (ADR-20261129210000).
SELECT EXISTS (
  SELECT 1 FROM app_webhook_deliveries
   WHERE source_event_id = sqlc.arg(source_event_id)::text::uuid
     AND webhook_id = sqlc.arg(webhook_id)::text::uuid
) AS recorded;
