-- filename: 20261220145917400_sandbox_dedicated_egress_billing.sql
-- migration-compat: expand
-- ADR-20261220090000 §6: a dedicated sandbox egress address is charged per
-- day it is assigned to an account. The inventory row goes when the address
-- is removed, so a trigger keeps the assignment history beside it, whoever
-- writes the inventory. apid closes each UTC month into one immutable record
-- per account; the rate is copied into the row, so a later price change
-- cannot rewrite a closed month.

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_dedicated_egress_assignments (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    ip inet NOT NULL CHECK (family(ip) = 4 AND masklen(ip) = 32),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    assigned_at timestamptz NOT NULL DEFAULT now(),
    released_at timestamptz,
    CONSTRAINT sandbox_dedicated_egress_assignments_interval_check CHECK (released_at IS NULL OR released_at >= assigned_at)
);
CREATE UNIQUE INDEX IF NOT EXISTS sandbox_dedicated_egress_assignments_open
    ON sandbox_dedicated_egress_assignments (ip) WHERE released_at IS NULL;
CREATE INDEX IF NOT EXISTS sandbox_dedicated_egress_assignments_account
    ON sandbox_dedicated_egress_assignments (account_id, assigned_at);

CREATE TABLE IF NOT EXISTS sandbox_dedicated_egress_billing_periods (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    period_start timestamptz NOT NULL CHECK (
        period_start = date_trunc('month', period_start AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'
    ),
    period_end timestamptz NOT NULL CHECK (period_end = period_start + interval '1 month'),
    address_days integer NOT NULL CHECK (address_days >= 0),
    cents_per_month bigint NOT NULL CHECK (cents_per_month >= 0),
    amount_cents bigint NOT NULL CHECK (amount_cents >= 0),
    finalized_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (account_id, period_start)
);

-- record_sandbox_dedicated_egress_assignment closes the open assignment of
-- an address that stops being an account's dedicated sandbox address, and
-- opens one when it becomes one.
CREATE OR REPLACE FUNCTION record_sandbox_dedicated_egress_assignment() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    was_dedicated boolean := TG_OP <> 'INSERT' AND OLD.kind = 'sandbox_dedicated' AND OLD.account_id IS NOT NULL;
    is_dedicated boolean := TG_OP <> 'DELETE' AND NEW.kind = 'sandbox_dedicated' AND NEW.account_id IS NOT NULL;
BEGIN
    IF was_dedicated AND is_dedicated AND OLD.ip = NEW.ip AND OLD.account_id = NEW.account_id THEN
        RETURN NULL;
    END IF;
    IF was_dedicated THEN
        UPDATE sandbox_dedicated_egress_assignments SET released_at = now()
         WHERE ip = OLD.ip AND released_at IS NULL;
    END IF;
    IF is_dedicated THEN
        INSERT INTO sandbox_dedicated_egress_assignments (ip, account_id) VALUES (NEW.ip, NEW.account_id);
    END IF;
    RETURN NULL;
END;
$$;
DROP TRIGGER IF EXISTS static_egress_addresses_dedicated_assignment ON static_egress_addresses;
CREATE TRIGGER static_egress_addresses_dedicated_assignment
    AFTER INSERT OR UPDATE OR DELETE ON static_egress_addresses
    FOR EACH ROW EXECUTE FUNCTION record_sandbox_dedicated_egress_assignment();
COMMENT ON TABLE sandbox_dedicated_egress_assignments IS
    'ADR-20261220090000 §6 when each dedicated sandbox egress address was assigned to an account; kept by a trigger on static_egress_addresses.';
COMMENT ON TABLE sandbox_dedicated_egress_billing_periods IS
    'ADR-20261220090000 §6 one closed UTC month of dedicated sandbox egress addresses per account: address-days at the month''s prorated rate, integer cents.';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS static_egress_addresses_dedicated_assignment ON static_egress_addresses;
DROP FUNCTION IF EXISTS record_sandbox_dedicated_egress_assignment();
DROP TABLE IF EXISTS sandbox_dedicated_egress_billing_periods;
DROP TABLE IF EXISTS sandbox_dedicated_egress_assignments;
-- +goose StatementEnd
