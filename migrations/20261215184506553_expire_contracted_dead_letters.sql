-- filename: 20261215184506553_expire_contracted_dead_letters.sql
-- migration-compat: expand
-- ADR-20261215160800. Native replay can reopen dead letters. Cancel them
-- when the producer receipt expires so they cannot lose their contract.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION discard_agent_work_contract() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE invocations SET state='cancelled',completed_at=clock_timestamp(),
      lease_expires_at=NULL,instance_id=NULL WHERE id=OLD.message_id AND source='queue'
      AND state IN ('pending','dispatching','dead_letter') AND NOT quota_reserved AND work_policy_name IS NULL;
    RETURN OLD;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION discard_agent_work_contract() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE invocations SET state='cancelled',completed_at=clock_timestamp(),
      lease_expires_at=NULL,instance_id=NULL WHERE id=OLD.message_id AND source='queue'
      AND state IN ('pending','dispatching') AND NOT quota_reserved AND work_policy_name IS NULL;
    RETURN OLD;
END $$;
-- +goose StatementEnd
