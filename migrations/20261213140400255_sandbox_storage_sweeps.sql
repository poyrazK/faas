-- filename: 20261213140400255_sandbox_storage_sweeps.sql
-- migration-compat: expand
-- ADR-20261122132055 §8 amendment 1: the UTC hours agentd's sandbox storage
-- sweep ran in. A sweep fills the hours since the last one it finds here
-- (agentd was down for them) from the stored bytes it sees at recovery. The
-- previous release never reads or writes it.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_storage_sweeps (
 -- hour is a truncated UTC hour.
 hour timestamptz PRIMARY KEY
   CHECK (hour = date_trunc('hour', hour AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'),
 swept_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS sandbox_storage_sweeps;
