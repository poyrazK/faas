-- migration-compat: expand
-- ADR-20261218142233: a sandbox session published as a versioned tool. A
-- version's publish pipeline (apid worker, leased steps) checkpoints the
-- source session, boots its disk only into a clean session, checkpoints that
-- as the version's ready checkpoint and runs the examples from it. A call runs
-- in one session from the ready checkpoint and records its result.
-- Checkpoints a version owns carry tool_version_id: the account's own
-- checkpoint list, count and starts skip them. A disk-only session from a
-- checkpoint cold boots the capture's drive1 without its memory.
--
-- The previous release never reads the new tables and never writes the new
-- columns; it lists and counts every checkpoint, which only overcounts the
-- account's checkpoints while a pipeline runs during a rolling release.
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_tools (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 name text NOT NULL CHECK (name ~ '^[a-z][a-z0-9_-]{0,62}$'),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 deleted_at timestamptz
);
CREATE UNIQUE INDEX IF NOT EXISTS sandbox_tools_name ON sandbox_tools (account_id, name) WHERE deleted_at IS NULL;
CREATE TABLE IF NOT EXISTS sandbox_tool_versions (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 tool_id uuid NOT NULL REFERENCES sandbox_tools(id) ON DELETE CASCADE,
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 n integer NOT NULL CHECK (n > 0),
 -- publishing: the pipeline runs (step says where); ready: calls may use
 -- it; failed: it never became ready (error_code says why).
 state text NOT NULL DEFAULT 'publishing' CHECK (state IN ('publishing','ready','failed')),
 step text NOT NULL DEFAULT 'source_checkpoint'
   CHECK (step IN ('source_checkpoint','clean_boot','ready_checkpoint','examples','cleanup','done')),
 source_session_id uuid NOT NULL,
 command text[] NOT NULL CHECK (cardinality(command) BETWEEN 1 AND 64),
 description text NOT NULL CHECK (char_length(description) BETWEEN 1 AND 4096),
 input_schema jsonb NOT NULL,
 output_schema jsonb,
 examples jsonb NOT NULL,
 timeout_sec integer NOT NULL CHECK (timeout_sec > 0),
 -- What another account pays the owner per succeeded call, in USD
 -- millicents; 0 is free. A grant can override it.
 price_millicents bigint NOT NULL DEFAULT 0 CHECK (price_millicents >= 0),
 -- The pipeline's durable progress: the sessions and checkpoints it made,
 -- the example it is on, each example's outcome.
 progress jsonb NOT NULL DEFAULT '{}',
 error_code text CHECK (error_code IS NULL OR char_length(error_code) BETWEEN 1 AND 64),
 error_message text CHECK (error_message IS NULL OR char_length(error_message) <= 4096),
 lease_token text,
 lease_until timestamptz,
 next_at timestamptz NOT NULL DEFAULT now(),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 ready_at timestamptz,
 deleted_at timestamptz,
 CHECK (state <> 'failed' OR error_code IS NOT NULL),
 CHECK (state <> 'ready' OR ready_at IS NOT NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS sandbox_tool_versions_n ON sandbox_tool_versions (tool_id, n);
CREATE INDEX IF NOT EXISTS sandbox_tool_versions_work ON sandbox_tool_versions (next_at)
 WHERE step <> 'done';
CREATE TABLE IF NOT EXISTS sandbox_tool_calls (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 tool_id uuid NOT NULL REFERENCES sandbox_tools(id) ON DELETE CASCADE,
 version_id uuid NOT NULL REFERENCES sandbox_tool_versions(id) ON DELETE CASCADE,
 -- The account that made the call: the owner (account_id), or a grantee
 -- through grant_id. The call runs in, and is billed to, the owner.
 caller_account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 grant_id uuid,
 -- The per-call price agreed when the call was made (USD millicents):
 -- the grant's or the version's, 0 for the owner's own calls. Only a
 -- succeeded call is charged it.
 price_millicents bigint NOT NULL DEFAULT 0 CHECK (price_millicents >= 0),
 CHECK (grant_id IS NOT NULL OR price_millicents = 0),
 idempotency_key text CHECK (idempotency_key IS NULL OR char_length(idempotency_key) BETWEEN 1 AND 255),
 -- queued: no session yet; running: its session started; succeeded: the
 -- command exited 0 with a valid result; failed: error_code says why
 -- (tool_error is the command's own failure, the rest the platform's).
 state text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued','running','succeeded','failed')),
 input jsonb NOT NULL,
 -- The run's durable progress: its session, command handle and output.
 progress jsonb NOT NULL DEFAULT '{}',
 output jsonb,
 -- The archive of /workspace/.gregale/out when the command left files.
 files jsonb,
 exit_code integer,
 stderr_tail text CHECK (stderr_tail IS NULL OR octet_length(stderr_tail) <= 4096),
 error_code text CHECK (error_code IS NULL OR char_length(error_code) BETWEEN 1 AND 64),
 error_message text CHECK (error_message IS NULL OR char_length(error_message) <= 4096),
 lease_token text,
 lease_until timestamptz,
 next_at timestamptz NOT NULL DEFAULT now(),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 started_at timestamptz,
 finished_at timestamptz,
 CHECK (state <> 'failed' OR error_code IS NOT NULL),
 CHECK (state <> 'succeeded' OR output IS NOT NULL),
 CHECK ((state IN ('succeeded','failed')) = (finished_at IS NOT NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS sandbox_tool_calls_idempotency ON sandbox_tool_calls (caller_account_id, idempotency_key)
 WHERE idempotency_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS sandbox_tool_calls_work ON sandbox_tool_calls (next_at)
 WHERE state IN ('queued','running');
CREATE INDEX IF NOT EXISTS sandbox_tool_calls_tool ON sandbox_tool_calls (tool_id, created_at DESC);
CREATE INDEX IF NOT EXISTS sandbox_tool_calls_finished ON sandbox_tool_calls (finished_at)
 WHERE finished_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS sandbox_tool_calls_grant ON sandbox_tool_calls (grant_id, created_at)
 WHERE grant_id IS NOT NULL;
CREATE TABLE IF NOT EXISTS sandbox_tool_grants (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 tool_id uuid NOT NULL REFERENCES sandbox_tools(id) ON DELETE CASCADE,
 -- account_id owns the tool and pays for the grantee's calls.
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 grantee_kind text NOT NULL CHECK (grantee_kind IN ('account','org')),
 grantee_id uuid NOT NULL,
 -- What the owner named the grantee by (an email or an org slug), shown
 -- back to the owner.
 grantee_label text NOT NULL CHECK (char_length(grantee_label) BETWEEN 1 AND 320),
 min_version integer NOT NULL DEFAULT 1 CHECK (min_version > 0),
 max_version integer CHECK (max_version IS NULL OR max_version >= min_version),
 calls_per_day integer NOT NULL CHECK (calls_per_day > 0),
 -- A price for this grantee only (USD millicents per succeeded call);
 -- NULL means the version's price.
 price_millicents bigint CHECK (price_millicents IS NULL OR price_millicents >= 0),
 expires_at timestamptz NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 revoked_at timestamptz
);
CREATE UNIQUE INDEX IF NOT EXISTS sandbox_tool_grants_grantee ON sandbox_tool_grants (tool_id, grantee_kind, grantee_id)
 WHERE revoked_at IS NULL;
CREATE INDEX IF NOT EXISTS sandbox_tool_grants_lookup ON sandbox_tool_grants (grantee_id)
 WHERE revoked_at IS NULL;
-- The priced calls grantees owe, per owner, grantee, UTC month, tool,
-- version and price: the call worker adds one in the transaction that
-- records a priced grantee call succeeded, so a charge outlives the call's
-- short retention.
CREATE TABLE IF NOT EXISTS sandbox_tool_charges (
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 grantee_kind text NOT NULL CHECK (grantee_kind IN ('account','org')),
 grantee_id uuid NOT NULL,
 period_start timestamptz NOT NULL CHECK (period_start = date_trunc('month', period_start AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'),
 tool_name text NOT NULL CHECK (tool_name ~ '^[a-z][a-z0-9_-]{0,62}$'),
 version_n integer NOT NULL CHECK (version_n > 0),
 price_millicents bigint NOT NULL CHECK (price_millicents > 0),
 calls bigint NOT NULL CHECK (calls > 0),
 -- What the owner called the grantee when the latest charge was added.
 grantee_label text NOT NULL CHECK (char_length(grantee_label) BETWEEN 1 AND 320),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (account_id, period_start, grantee_kind, grantee_id, tool_name, version_n, price_millicents)
);
-- One grantee's charges of one closed month, frozen when the owner
-- finalizes the month; exported to the owner's billing provider like other
-- statements (usage_statement_invoice_exports, source sandbox_tool).
CREATE TABLE IF NOT EXISTS sandbox_tool_statements (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 grantee_kind text NOT NULL CHECK (grantee_kind IN ('account','org')),
 grantee_id uuid NOT NULL,
 grantee_label text NOT NULL CHECK (char_length(grantee_label) BETWEEN 1 AND 320),
 period_start timestamptz NOT NULL CHECK (period_start = date_trunc('month', period_start AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'),
 currency text NOT NULL DEFAULT 'usd' CHECK (currency = 'usd'),
 -- [{tool, version, price_millicents, calls, amount_millicents}]
 lines jsonb NOT NULL CHECK (jsonb_typeof(lines) = 'array'),
 total_millicents bigint NOT NULL CHECK (total_millicents > 0),
 -- The provider invoice it was handed off to, once exported.
 handoff_invoice_id text CHECK (handoff_invoice_id IS NULL OR char_length(handoff_invoice_id) BETWEEN 1 AND 255),
 finalized_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS sandbox_tool_statements_period ON sandbox_tool_statements
 (account_id, period_start, grantee_kind, grantee_id);
ALTER TABLE sandbox_checkpoints ADD COLUMN IF NOT EXISTS tool_version_id uuid;
-- migration-lint: allow index-build sandbox_checkpoints: checkpoints are dark (FAAS_SANDBOX_CHECKPOINTS off), so the table holds no rows on production
CREATE INDEX IF NOT EXISTS sandbox_checkpoints_tool_version ON sandbox_checkpoints (tool_version_id)
 WHERE tool_version_id IS NOT NULL;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS checkpoint_disk_only boolean NOT NULL DEFAULT false;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS checkpoint_disk_only_booted boolean NOT NULL DEFAULT false;
COMMENT ON TABLE sandbox_tools IS
    'ADR-20261218142233 §1: an account-owned tool name whose versions are frozen sandbox sessions.';
COMMENT ON TABLE sandbox_tool_versions IS
    'ADR-20261218142233 §1, §4: one immutable tool version and its publish pipeline.';
COMMENT ON TABLE sandbox_tool_calls IS
    'ADR-20261218142233 §6: one call of a ready tool version, run in a session from its ready checkpoint.';
COMMENT ON TABLE sandbox_tool_grants IS
    'ADR-20261218142233 §7: an owner''s grant of one tool to another account or an org, with a version range, a daily call cap and an expiry.';
COMMENT ON TABLE sandbox_tool_charges IS
    'ADR-20261218142233 §9: priced succeeded grantee calls, counted per owner, grantee, month, tool version and price.';
COMMENT ON TABLE sandbox_tool_statements IS
    'ADR-20261218142233 §9: one grantee''s charges of one closed month, frozen at finalize and exported to the owner''s provider.';
COMMENT ON COLUMN sandbox_checkpoints.tool_version_id IS
    'ADR-20261218142233 §4: the tool version that owns this checkpoint; NULL for the account''s own.';
COMMENT ON COLUMN sandbox_sessions.checkpoint_disk_only IS
    'ADR-20261218142233 §5: this session from a checkpoint boots its captured disk without its memory.';
COMMENT ON COLUMN sandbox_sessions.checkpoint_disk_only_booted IS
    'ADR-20261218142233 §5: an agentd that checks disk-only starts saw this session boot its disk only; an older one never sets it.';

-- +goose Down
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS checkpoint_disk_only_booted;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS checkpoint_disk_only;
DROP INDEX IF EXISTS sandbox_checkpoints_tool_version;
ALTER TABLE sandbox_checkpoints DROP COLUMN IF EXISTS tool_version_id;
DROP TABLE IF EXISTS sandbox_tool_statements;
DROP TABLE IF EXISTS sandbox_tool_charges;
DROP TABLE IF EXISTS sandbox_tool_grants;
DROP TABLE IF EXISTS sandbox_tool_calls;
DROP TABLE IF EXISTS sandbox_tool_versions;
DROP TABLE IF EXISTS sandbox_tools;
