-- ADR-20261231150500 step 2: the columns of migration-owned tables the
-- queries of this package read and write.
CREATE TABLE accounts (
 id uuid PRIMARY KEY,
 plan text NOT NULL
);
CREATE TABLE agent_runs (
 id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 state text NOT NULL,
 lease_token text,
 input_untrusted boolean NOT NULL DEFAULT false
);
CREATE TABLE agent_run_workspaces (
 run_id uuid PRIMARY KEY,
 status text NOT NULL,
 expires_at timestamptz NOT NULL
);
CREATE TABLE agent_run_checkpoints (
 run_id uuid NOT NULL,
 status text NOT NULL,
 expires_at timestamptz NOT NULL
);
CREATE TABLE agent_setups (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 key text NOT NULL,
 scope text NOT NULL,
 state text NOT NULL DEFAULT 'building',
 spec jsonb NOT NULL,
 storage_key text,
 bytes bigint,
 changed_files jsonb NOT NULL DEFAULT '[]'::jsonb,
 error_code text,
 exit_code integer,
 log_tail text NOT NULL DEFAULT '',
 attempts integer NOT NULL DEFAULT 0,
 lease_owner text,
 lease_expires_at timestamptz,
 requested_at timestamptz NOT NULL DEFAULT now(),
 finished_at timestamptz,
 last_used_at timestamptz NOT NULL DEFAULT now(),
 retired boolean NOT NULL DEFAULT false
);
CREATE UNIQUE INDEX agent_setups_current_idx ON agent_setups (account_id, key) WHERE NOT retired;
CREATE TABLE agent_run_setups (
 run_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 setup_id uuid,
 waited boolean NOT NULL DEFAULT false,
 told_end boolean NOT NULL DEFAULT false,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE FUNCTION append_agent_run_event(p_run uuid, p_account uuid, p_type text, p_data jsonb, p_max bigint)
RETURNS bigint LANGUAGE sql AS $$ SELECT 1::bigint $$;
