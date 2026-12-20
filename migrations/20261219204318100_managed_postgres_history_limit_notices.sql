-- filename: 20261219204318100_managed_postgres_history_limit_notices.sql
-- migration-compat: expand
--
-- ADR-20261123062111 D2: once a subject with overage off passes twice its
-- included restore history, the cap sweep shortens its databases' restore
-- window. The account is told once a month: one row per subject and UTC
-- month, recorded the first time a sweep in mode on shortens one of its
-- windows, with the month's restore history and snapshots, the included
-- history and the limit in byte-seconds. The email (template
-- managed_postgres_cap) links its send to the row, so it is mailed at most
-- once. apid is the only writer; rows go with their subject.
--
-- The notice has its own table, not a managed_postgres_cap_events threshold:
-- the previous release ranks every cap event but egress_held as a compute
-- threshold, so a history row there would hide that month's compute email
-- from it. This table is new and the previous release never reads it.
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS managed_postgres_history_limit_notices (
    subject_id uuid NOT NULL REFERENCES resource_namespaces(id) ON DELETE CASCADE,
    period_start timestamptz NOT NULL
        CHECK (period_start = (date_trunc('month', period_start AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')),
    reached_at timestamptz NOT NULL CHECK (isfinite(reached_at) AND reached_at >= period_start),
    used_byte_seconds bigint NOT NULL CHECK (used_byte_seconds >= 0),
    included_byte_seconds bigint NOT NULL CHECK (included_byte_seconds > 0),
    limit_byte_seconds bigint NOT NULL CHECK (limit_byte_seconds >= included_byte_seconds),
    mail_intent_id uuid,
    PRIMARY KEY (subject_id, period_start)
);
COMMENT ON TABLE managed_postgres_history_limit_notices IS 'Managed PostgreSQL subjects whose restore window the history limit shortened, one row per subject and UTC month; written only by apid (ADR-20261123062111 D2).';

-- +goose Down
DROP TABLE IF EXISTS managed_postgres_history_limit_notices;
