-- filename: 20261211171809400_sandbox_desktop_help_challenges_validate.sql
-- migration-compat: expand
-- ADR-20261124075005 amendment 27: validates the challenge kind and reason
-- CHECKs 20261211171809300 added NOT VALID. Each runs in its own
-- transaction, so the scan holds a lock that never blocks writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE sandbox_browser_challenges VALIDATE CONSTRAINT sandbox_browser_challenges_kind_check;

ALTER TABLE sandbox_browser_challenges VALIDATE CONSTRAINT sandbox_browser_challenges_reason_check;

-- +goose Down
-- Nothing: an unvalidated CHECK still checks new rows, and
-- 20261211171809300's down drops both.
SELECT 1;
