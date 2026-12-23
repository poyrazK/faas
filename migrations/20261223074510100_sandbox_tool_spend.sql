-- filename: 20261223074510100_sandbox_tool_spend.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- ADR-20261218142233 amendment 4: a monthly spend cap per tool over what
-- grantees' calls cost its owner, and an owner's rule to refuse grantees
-- with an overdue statement invoice.
ALTER TABLE sandbox_tools ADD COLUMN IF NOT EXISTS spend_cap_millicents bigint;
ALTER TABLE sandbox_tool_calls ADD COLUMN IF NOT EXISTS session_id uuid;
ALTER TABLE sandbox_tool_calls ADD COLUMN IF NOT EXISTS reserved_mb_ms bigint NOT NULL DEFAULT 0;
ALTER TABLE sandbox_tool_calls ADD COLUMN IF NOT EXISTS settled_at timestamptz;
DO $spend$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_tools'::regclass
                    AND conname = 'sandbox_tools_spend_cap_check') THEN
    ALTER TABLE sandbox_tools ADD CONSTRAINT sandbox_tools_spend_cap_check
      CHECK (spend_cap_millicents > 0) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_tool_calls'::regclass
                    AND conname = 'sandbox_tool_calls_reserved_check') THEN
    ALTER TABLE sandbox_tool_calls ADD CONSTRAINT sandbox_tool_calls_reserved_check
      CHECK (reserved_mb_ms >= 0) NOT VALID;
  END IF;
END
$spend$;
CREATE TABLE IF NOT EXISTS sandbox_tool_spend (
 tool_id uuid NOT NULL REFERENCES sandbox_tools(id) ON DELETE CASCADE,
 period_start timestamptz NOT NULL CHECK (period_start = date_trunc('month', period_start AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'),
 billable_mb_ms bigint NOT NULL CHECK (billable_mb_ms >= 0),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (tool_id, period_start)
);
CREATE TABLE IF NOT EXISTS sandbox_tool_billing_policies (
 account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
 block_overdue_after_days integer NOT NULL CHECK (block_overdue_after_days BETWEEN 0 AND 365),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON COLUMN sandbox_tools.spend_cap_millicents IS
    'ADR-20261218142233 amendment 4: the most grantees'' calls may cost the owner in a UTC month (USD millicents); null for no cap.';
COMMENT ON COLUMN sandbox_tool_calls.session_id IS
    'ADR-20261218142233 amendment 4: the session the call ran in, kept after the run clears its progress so its measured use can be settled.';
COMMENT ON COLUMN sandbox_tool_calls.reserved_mb_ms IS
    'ADR-20261218142233 amendment 4: the most a grantee''s call may use, held against the tool''s cap until settled_at.';
COMMENT ON TABLE sandbox_tool_spend IS
    'ADR-20261218142233 amendment 4: the measured sandbox use of grantees'' settled calls, per tool and UTC month of the call.';
COMMENT ON TABLE sandbox_tool_billing_policies IS
    'ADR-20261218142233 amendment 4: refuse a grantee''s calls once its statement invoice is this many days overdue; no row never refuses.';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS sandbox_tool_billing_policies;
DROP TABLE IF EXISTS sandbox_tool_spend;
ALTER TABLE sandbox_tool_calls DROP COLUMN IF EXISTS settled_at;
ALTER TABLE sandbox_tool_calls DROP COLUMN IF EXISTS reserved_mb_ms;
ALTER TABLE sandbox_tool_calls DROP COLUMN IF EXISTS session_id;
ALTER TABLE sandbox_tools DROP COLUMN IF EXISTS spend_cap_millicents;
-- +goose StatementEnd
