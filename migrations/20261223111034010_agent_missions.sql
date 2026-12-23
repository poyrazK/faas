-- filename: 20261223111034010_agent_missions.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 1a. A mission groups hosted agent threads under
-- one goal. Membership is keyed by the thread, so a thread belongs to at most
-- one mission. Handoffs stay in agent_handoffs; membership points at the
-- handoff that created a thread without a foreign key, because handoffs are
-- deleted after their own retention while the mission is kept longer.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_missions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    org_id uuid,
    root_app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    root_app text NOT NULL,
    root_endpoint uuid NOT NULL REFERENCES managed_realtime_endpoints(id) ON DELETE CASCADE,
    root_thread text NOT NULL CHECK (char_length(root_thread) BETWEEN 1 AND 64),
    root_call text NOT NULL CHECK (char_length(root_call) BETWEEN 1 AND 512),
    root_org text NOT NULL DEFAULT '',
    root_account text NOT NULL DEFAULT '',
    title text NOT NULL CHECK (char_length(title) BETWEEN 1 AND 200),
    state text NOT NULL DEFAULT 'open' CHECK (state IN ('open','finished','cancelled','expired')),
    max_depth integer NOT NULL CHECK (max_depth BETWEEN 1 AND 8),
    max_threads integer NOT NULL CHECK (max_threads BETWEEN 1 AND 128),
    max_handoffs integer NOT NULL CHECK (max_handoffs BETWEEN 1 AND 1024),
    max_jobs integer NOT NULL DEFAULT 512 CHECK (max_jobs BETWEEN 1 AND 4096),
    allow_revisits boolean NOT NULL DEFAULT false,
    budget_cents bigint NOT NULL DEFAULT 1 CHECK (budget_cents BETWEEN 1 AND 100000000),
    spent_millicents bigint NOT NULL DEFAULT 0 CHECK (spent_millicents >= 0),
    spend_checked_at timestamptz,
    budget_reached_at timestamptz,
    created_at timestamptz NOT NULL,
    deadline_at timestamptz NOT NULL CHECK (deadline_at > created_at AND deadline_at <= created_at + interval '30 days'),
    finished_at timestamptz,
    UNIQUE (root_endpoint, root_thread),
    CHECK ((state = 'open') = (finished_at IS NULL))
);

CREATE INDEX IF NOT EXISTS agent_missions_open_idx ON agent_missions (account_id) WHERE state = 'open';
CREATE INDEX IF NOT EXISTS agent_missions_account_idx ON agent_missions (account_id, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS agent_missions_deadline_idx ON agent_missions (deadline_at) WHERE state = 'open';
CREATE INDEX IF NOT EXISTS agent_missions_gc_idx ON agent_missions (finished_at) WHERE finished_at IS NOT NULL;
-- Slice 1c: the spend sweep refreshes the open missions checked longest ago.
CREATE INDEX IF NOT EXISTS agent_missions_spend_idx ON agent_missions (spend_checked_at NULLS FIRST) WHERE state = 'open';

CREATE TABLE IF NOT EXISTS agent_mission_threads (
    endpoint_id uuid NOT NULL REFERENCES managed_realtime_endpoints(id) ON DELETE CASCADE,
    thread_id text NOT NULL CHECK (char_length(thread_id) BETWEEN 1 AND 64),
    mission_id uuid NOT NULL REFERENCES agent_missions(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    depth integer NOT NULL CHECK (depth BETWEEN 0 AND 8),
    lineage uuid[] NOT NULL DEFAULT '{}' CHECK (cardinality(lineage) = depth),
    handoff_id uuid,
    work_id uuid,
    joined_at timestamptz NOT NULL,
    PRIMARY KEY (endpoint_id, thread_id),
    CHECK ((depth = 0) = (handoff_id IS NULL AND work_id IS NULL)),
    CHECK (handoff_id IS NULL OR work_id IS NULL)
);

CREATE INDEX IF NOT EXISTS agent_mission_threads_mission_idx ON agent_mission_threads (mission_id);
CREATE UNIQUE INDEX IF NOT EXISTS agent_mission_threads_handoff_idx ON agent_mission_threads (handoff_id) WHERE handoff_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS agent_mission_events (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    mission_id uuid NOT NULL REFERENCES agent_missions(id) ON DELETE CASCADE,
    at timestamptz NOT NULL,
    kind text NOT NULL CHECK (kind IN ('started','handoff_offered','handoff_accepted','handoff_completed',
        'handoff_cancelled','handoff_expired','handoff_declined','refused','finished','cancelled','expired',
        'work_started','job_claimed','work_cancelled','budget_reached','budget_raised')),
    app text NOT NULL DEFAULT '',
    thread_id text NOT NULL DEFAULT '' CHECK (char_length(thread_id) <= 64),
    depth integer NOT NULL DEFAULT 0 CHECK (depth BETWEEN 0 AND 8),
    handoff_id uuid,
    peer_app text NOT NULL DEFAULT '',
    reason text NOT NULL DEFAULT '' CHECK (char_length(reason) <= 64),
    ref text NOT NULL DEFAULT '' CHECK (char_length(ref) <= 64)
);

CREATE INDEX IF NOT EXISTS agent_mission_events_mission_idx ON agent_mission_events (mission_id, id);

-- Slice 1b. Work a member thread started outside handoffs: queue jobs, agent
-- runs, Run tasks and pipelines, and sandbox sessions. A call reserves its
-- units under the mission lock before it starts anything, so concurrent
-- calls cannot pass the limit together. The call ID keys the reservation,
-- so a retried call finds it instead of counting twice.
CREATE TABLE IF NOT EXISTS agent_mission_work (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    mission_id uuid NOT NULL REFERENCES agent_missions(id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('job','run','task','pipeline','sandbox')),
    endpoint_id uuid NOT NULL REFERENCES managed_realtime_endpoints(id) ON DELETE CASCADE,
    thread_id text NOT NULL CHECK (char_length(thread_id) BETWEEN 1 AND 64),
    call_id text NOT NULL CHECK (char_length(call_id) BETWEEN 1 AND 512),
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    app text NOT NULL,
    depth integer NOT NULL CHECK (depth BETWEEN 0 AND 8),
    lineage uuid[] NOT NULL DEFAULT '{}',
    units integer NOT NULL CHECK (units BETWEEN 1 AND 16),
    queue text NOT NULL DEFAULT '',
    refs text[] NOT NULL DEFAULT '{}' CHECK (cardinality(refs) <= 16),
    issued_at timestamptz NOT NULL,
    issuer_org text NOT NULL DEFAULT '',
    issuer_account text NOT NULL DEFAULT '',
    issuer_revision bigint NOT NULL DEFAULT 0,
    state text NOT NULL DEFAULT 'reserved' CHECK (state IN ('reserved','started','released')),
    created_at timestamptz NOT NULL,
    cancel_attempt_at timestamptz,
    cancelled_at timestamptz,
    UNIQUE (endpoint_id, thread_id, call_id)
);

CREATE INDEX IF NOT EXISTS agent_mission_work_mission_idx ON agent_mission_work (mission_id, created_at);
CREATE INDEX IF NOT EXISTS agent_mission_work_refs_idx ON agent_mission_work USING gin (refs) WHERE kind = 'job';
CREATE INDEX IF NOT EXISTS agent_mission_work_cancel_idx ON agent_mission_work (mission_id)
    WHERE state = 'started' AND cancelled_at IS NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS agent_mission_work;
DROP TABLE IF EXISTS agent_mission_events;
DROP TABLE IF EXISTS agent_mission_threads;
DROP TABLE IF EXISTS agent_missions;
-- +goose StatementEnd
