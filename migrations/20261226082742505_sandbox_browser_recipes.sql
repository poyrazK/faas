-- filename: 20261226082742505_sandbox_browser_recipes.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261226090000: a succeeded browser run saved as a named recipe, and
-- the runs that repeat one. A run keeps its own copy of the steps with its
-- inputs filled in (replay), so saving or deleting the recipe changes no run
-- that already started. outboundd sets replay_stop_step when the repeat ends:
-- without a reason every step ran, with one the model took over at that step.
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_browser_recipes (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 name text NOT NULL CHECK (name ~ '^[a-z0-9][a-z0-9_-]{0,62}$'),
 revision integer NOT NULL DEFAULT 1 CHECK (revision > 0),
 goal text NOT NULL CHECK (char_length(goal) BETWEEN 1 AND 16000),
 start_url text NOT NULL DEFAULT '' CHECK (octet_length(start_url) <= 16384),
 integration_id uuid NOT NULL,
 model text NOT NULL CHECK (char_length(model) BETWEEN 1 AND 200),
 schema jsonb CHECK (schema IS NULL OR (jsonb_typeof(schema) = 'object' AND octet_length(schema::text) <= 32768)),
 confirm text NOT NULL CHECK (confirm IN ('ask', 'never')),
 inputs jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(inputs) = 'array' AND octet_length(inputs::text) <= 8192),
 steps jsonb NOT NULL CHECK (jsonb_typeof(steps) = 'array' AND octet_length(steps::text) <= 1048576),
 source_run_id uuid NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 CONSTRAINT sandbox_browser_recipes_name_key UNIQUE (account_id, name)
);
COMMENT ON TABLE sandbox_browser_recipes IS
 'ADR-20261226090000 browser runs saved to repeat; apid inserts, replaces and deletes rows.';
ALTER TABLE sandbox_desktop_runs ADD COLUMN IF NOT EXISTS recipe text;
ALTER TABLE sandbox_desktop_runs ADD COLUMN IF NOT EXISTS recipe_revision integer;
ALTER TABLE sandbox_desktop_runs ADD COLUMN IF NOT EXISTS replay jsonb;
ALTER TABLE sandbox_desktop_runs ADD COLUMN IF NOT EXISTS skip_answer boolean NOT NULL DEFAULT false;
ALTER TABLE sandbox_desktop_runs ADD COLUMN IF NOT EXISTS replay_stop_step integer;
ALTER TABLE sandbox_desktop_runs ADD COLUMN IF NOT EXISTS replay_stop_reason text;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_desktop_runs DROP COLUMN IF EXISTS replay_stop_reason;
ALTER TABLE sandbox_desktop_runs DROP COLUMN IF EXISTS replay_stop_step;
ALTER TABLE sandbox_desktop_runs DROP COLUMN IF EXISTS skip_answer;
ALTER TABLE sandbox_desktop_runs DROP COLUMN IF EXISTS replay;
ALTER TABLE sandbox_desktop_runs DROP COLUMN IF EXISTS recipe_revision;
ALTER TABLE sandbox_desktop_runs DROP COLUMN IF EXISTS recipe;
DROP TABLE IF EXISTS sandbox_browser_recipes;
