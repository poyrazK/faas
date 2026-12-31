-- filename: 20261228052600600_agent_prompt_fixes.sql
-- migration-compat: expand

-- +goose Up
-- New tables only; the foreign keys take a brief lock on the tables they name.
SET LOCAL lock_timeout = '5s';

-- ADR-20261227160000 §3: a suggested prompt, tested on past runs before it
-- becomes a draft pull request, or a draft the owner applies.
CREATE TABLE IF NOT EXISTS agent_prompt_fixes (
    id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id           uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    agent_id             uuid NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    explanation_run_id   uuid NOT NULL,
    group_id             text NOT NULL CHECK (char_length(group_id) BETWEEN 1 AND 64),
    base_version         integer NOT NULL CHECK (base_version > 0),
    prompt               text NOT NULL CHECK (octet_length(prompt) BETWEEN 1 AND 65536),
    untrusted            boolean NOT NULL,
    budget_millicents    bigint NOT NULL CHECK (budget_millicents > 0),
    state                text NOT NULL DEFAULT 'testing'
        CHECK (state IN ('testing', 'opening', 'ready', 'rejected', 'failed', 'applied')),
    detail               text NOT NULL DEFAULT '' CHECK (octet_length(detail) <= 2048),
    pull_request_number  bigint,
    pull_request_url     text,
    applied_version      integer,
    due_at               timestamptz NOT NULL DEFAULT now(),
    opening_at           timestamptz,
    created_at           timestamptz NOT NULL DEFAULT now(),
    finished_at          timestamptz,
    CHECK ((finished_at IS NULL) = (state IN ('testing', 'opening')))
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_prompt_fixes_active_idx ON agent_prompt_fixes (agent_id) WHERE finished_at IS NULL;
CREATE INDEX IF NOT EXISTS agent_prompt_fixes_agent_idx ON agent_prompt_fixes (agent_id, created_at DESC);
CREATE INDEX IF NOT EXISTS agent_prompt_fixes_account_idx ON agent_prompt_fixes (account_id, created_at DESC);
CREATE INDEX IF NOT EXISTS agent_prompt_fixes_due_idx ON agent_prompt_fixes (due_at) WHERE finished_at IS NULL;
COMMENT ON TABLE agent_prompt_fixes IS
    'ADR-20261227160000 §3: prompts a model suggested for an agent, with how their tests ended. prompt is model text.';

CREATE TABLE IF NOT EXISTS agent_prompt_fix_replays (
    fix_id         uuid NOT NULL REFERENCES agent_prompt_fixes(id) ON DELETE CASCADE,
    position       integer NOT NULL CHECK (position > 0),
    past_run_id    uuid NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,
    replay_run_id  uuid REFERENCES agent_runs(id) ON DELETE SET NULL,
    -- capped: what was left of the fix's budget was less than the run's own.
    capped         boolean NOT NULL DEFAULT false,
    verdict        text NOT NULL DEFAULT ''
        CHECK (verdict IN ('', 'fixed', 'still_fails', 'same', 'changed', 'worse', 'not_judged')),
    changes        integer NOT NULL DEFAULT 0 CHECK (changes >= 0),
    detail         text NOT NULL DEFAULT '' CHECK (octet_length(detail) <= 2048),
    PRIMARY KEY (fix_id, position)
);
CREATE INDEX IF NOT EXISTS agent_prompt_fix_replays_past_idx ON agent_prompt_fix_replays (past_run_id);
CREATE INDEX IF NOT EXISTS agent_prompt_fix_replays_replay_idx ON agent_prompt_fix_replays (replay_run_id);

-- +goose Down
DROP TABLE IF EXISTS agent_prompt_fix_replays;
DROP TABLE IF EXISTS agent_prompt_fixes;
