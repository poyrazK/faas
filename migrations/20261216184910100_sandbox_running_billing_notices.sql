-- filename: 20261216184910100_sandbox_running_billing_notices.sql
-- migration-compat: expand
--
-- ADR-20261214155209 amendment 1 rollout: the email that tells an account
-- with recent sandbox use the date sandbox sessions start billing is sent
-- once per account and live date. apid sends it, then records it here.

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS sandbox_running_billing_notices (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    live_date  date NOT NULL,
    mail_id    uuid NOT NULL,
    sent_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, live_date)
);
COMMENT ON TABLE sandbox_running_billing_notices IS
    'ADR-20261214155209 amendment 1: sandbox billing notices sent, one per account and live date; apid is the only writer.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS sandbox_running_billing_notices;
