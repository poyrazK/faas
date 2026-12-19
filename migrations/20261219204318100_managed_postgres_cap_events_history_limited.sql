-- migration-compat: expand
-- filename: 20261219204318100_managed_postgres_cap_events_history_limited.sql
--
-- ADR-20261123062111 D2: the cap sweep records the month's restore history
-- limit as cap event threshold 'history_limited', so its email is mailed
-- once like the compute thresholds. The threshold CHECK is widened in three
-- steps, each its own transaction: the wider constraint is added NOT VALID
-- under a new name, validated (every existing row passes), and then the
-- narrower one is dropped. The previous release writes only values both
-- constraints allow, and never writes 'history_limited'. Every step is
-- re-runnable.
--
-- Skew: the previous release ranks every threshold but 'egress_held' when it
-- picks the most severe one to mail, so while it sweeps beside this one a
-- recorded 'history_limited' row can hide that month's compute email from
-- it. The history limit records only in mode on, which the rollout turns on
-- after this release is everywhere (docs/managed-postgres.md).
-- +goose NO TRANSACTION
-- +goose Up
-- +goose StatementBegin
SET lock_timeout = '5s';
DO $widen$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
    WHERE conrelid = 'managed_postgres_cap_events'::regclass
      AND conname = 'managed_postgres_cap_events_threshold_v3_check'
  ) THEN
    ALTER TABLE managed_postgres_cap_events
      ADD CONSTRAINT managed_postgres_cap_events_threshold_v3_check
      CHECK (threshold IN ('warning', 'allowance', 'ceiling_warning', 'suspended', 'egress_held', 'history_limited')) NOT VALID;
  END IF;
END
$widen$;
-- +goose StatementEnd
-- +goose StatementBegin
SET lock_timeout = '5s';
ALTER TABLE managed_postgres_cap_events VALIDATE CONSTRAINT managed_postgres_cap_events_threshold_v3_check;
-- +goose StatementEnd
-- +goose StatementBegin
SET lock_timeout = '5s';
ALTER TABLE managed_postgres_cap_events DROP CONSTRAINT IF EXISTS managed_postgres_cap_events_threshold_v2_check;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET lock_timeout = '5s';
DELETE FROM managed_postgres_cap_events WHERE threshold = 'history_limited';
-- +goose StatementEnd
-- +goose StatementBegin
SET lock_timeout = '5s';
DO $narrow$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
    WHERE conrelid = 'managed_postgres_cap_events'::regclass
      AND conname = 'managed_postgres_cap_events_threshold_v2_check'
  ) THEN
    ALTER TABLE managed_postgres_cap_events
      ADD CONSTRAINT managed_postgres_cap_events_threshold_v2_check
      CHECK (threshold IN ('warning', 'allowance', 'ceiling_warning', 'suspended', 'egress_held')) NOT VALID;
  END IF;
END
$narrow$;
-- +goose StatementEnd
-- +goose StatementBegin
SET lock_timeout = '5s';
ALTER TABLE managed_postgres_cap_events DROP CONSTRAINT IF EXISTS managed_postgres_cap_events_threshold_v3_check;
-- +goose StatementEnd
