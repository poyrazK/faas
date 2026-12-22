-- filename: 20261222075403100_agent_context_packages.sql
-- migration-compat: expand
-- ADR-20261218233807 §1: agent context packages. apid writes every row:
-- a package, its immutable numbered versions, each version's files, the
-- account's content-addressed file bytes (deduplicated across versions and
-- packages), and resolutions pinned to exact versions; then context runs
-- (§4–5, below), the context an AI binding injects (§3), needs and
-- proposals (§6, §8), and replay evaluations and canaries (§7); then the
-- agent contexts of ADR-20261027090019 (declarations, build requests and
-- versions, which agentd writes). New tables
-- only, so older binaries keep working while this lands.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_context_packages (
    id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id            uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name                  text NOT NULL CHECK (name ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    description           text NOT NULL DEFAULT '' CHECK (octet_length(description) <= 280),
    live_version          integer CHECK (live_version IS NULL OR live_version >= 1),
    previous_live_version integer CHECK (previous_live_version IS NULL OR previous_live_version >= 1),
    next_version          integer NOT NULL DEFAULT 1 CHECK (next_version >= 1),
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_context_packages_name_key UNIQUE (account_id, name)
);

CREATE TABLE IF NOT EXISTS agent_context_package_versions (
    package_id    uuid NOT NULL REFERENCES agent_context_packages(id) ON DELETE CASCADE,
    version       integer NOT NULL CHECK (version >= 1),
    account_id    uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    digest        text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    manifest      jsonb NOT NULL CHECK (octet_length(manifest::text) <= 65536),
    warnings      jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(warnings) = 'array'),
    file_count    integer NOT NULL CHECK (file_count BETWEEN 1 AND 1024),
    total_bytes   bigint NOT NULL CHECK (total_bytes BETWEEN 0 AND 16777216),
    total_tokens  integer NOT NULL CHECK (total_tokens >= 0),
    note          text NOT NULL DEFAULT '' CHECK (octet_length(note) <= 280),
    created_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (package_id, version)
);
CREATE INDEX IF NOT EXISTS agent_context_package_versions_account_idx ON agent_context_package_versions (account_id);

CREATE TABLE IF NOT EXISTS agent_context_version_files (
    package_id  uuid NOT NULL,
    version     integer NOT NULL,
    account_id  uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    path        text NOT NULL CHECK (octet_length(path) BETWEEN 1 AND 512),
    sha256      text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    size        integer NOT NULL CHECK (size >= 0),
    tokens      integer NOT NULL CHECK (tokens >= 0),
    title       text NOT NULL DEFAULT '' CHECK (octet_length(title) <= 512),
    description text NOT NULL DEFAULT '' CHECK (octet_length(description) <= 512),
    PRIMARY KEY (package_id, version, path),
    FOREIGN KEY (package_id, version) REFERENCES agent_context_package_versions (package_id, version) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_context_version_files_blob_idx ON agent_context_version_files (account_id, sha256);

CREATE TABLE IF NOT EXISTS agent_context_blobs (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    sha256     text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    body       bytea NOT NULL CHECK (octet_length(body) <= 16777216),
    size       integer NOT NULL CHECK (size = octet_length(body)),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, sha256)
);

CREATE TABLE IF NOT EXISTS agent_context_resolutions (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id      uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    digest          text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    root_package_id uuid NOT NULL REFERENCES agent_context_packages(id) ON DELETE CASCADE,
    root_version    integer NOT NULL CHECK (root_version >= 1),
    body            jsonb NOT NULL CHECK (octet_length(body::text) <= 1048576),
    created_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_context_resolutions_digest_key UNIQUE (account_id, digest)
);
CREATE INDEX IF NOT EXISTS agent_context_resolutions_root_idx ON agent_context_resolutions (root_package_id, root_version);

COMMENT ON TABLE agent_context_packages IS 'ADR-20261218233807 §1 agent context packages; apid only.';
COMMENT ON TABLE agent_context_blobs IS 'ADR-20261218233807 §1 content-addressed package file bytes per account; plain text, never sealed; apid only.';

-- ADR-20261218233807 §4–5: context runs and the inspector. outboundd
-- upserts runs and appends turns when it settles a context-run call; apid
-- upserts runs and appends events on context reads, and writes outcomes.
-- Turns hold sizes, token shares and keyed digests, never text. The digest
-- key is per account, so digests cannot be compared across accounts or
-- guessed without it; it never leaves the database and the daemons.
CREATE TABLE IF NOT EXISTS agent_context_digest_keys (
    account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    key        bytea NOT NULL CHECK (octet_length(key) = 32),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS agent_context_runs (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id          uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    run_key             text NOT NULL CHECK (run_key ~ '^[A-Za-z0-9._:@+=|-]{1,128}$'),
    source              text NOT NULL CHECK (source IN ('header', 'agent_run', 'execution')),
    resolution_id       uuid REFERENCES agent_context_resolutions(id) ON DELETE SET NULL,
    turn_count          integer NOT NULL DEFAULT 0 CHECK (turn_count >= 0),
    event_count         integer NOT NULL DEFAULT 0 CHECK (event_count >= 0),
    input_tokens        bigint NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    cached_input_tokens bigint NOT NULL DEFAULT 0 CHECK (cached_input_tokens >= 0),
    output_tokens       bigint NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    cost_millicents     bigint NOT NULL DEFAULT 0 CHECK (cost_millicents >= 0),
    context_changes     integer NOT NULL DEFAULT 0 CHECK (context_changes >= 0),
    created_at          timestamptz NOT NULL DEFAULT now(),
    last_at             timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_context_runs_key UNIQUE (account_id, run_key)
);
CREATE INDEX IF NOT EXISTS agent_context_runs_recent_idx ON agent_context_runs (account_id, last_at DESC, id);
CREATE INDEX IF NOT EXISTS agent_context_runs_sweep_idx ON agent_context_runs (last_at);
CREATE INDEX IF NOT EXISTS agent_context_runs_resolution_idx ON agent_context_runs (resolution_id) WHERE resolution_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS agent_context_turns (
    run_id              uuid NOT NULL REFERENCES agent_context_runs(id) ON DELETE CASCADE,
    n                   integer NOT NULL CHECK (n >= 1),
    created_at          timestamptz NOT NULL DEFAULT now(),
    integration_id      uuid,
    call_id             text NOT NULL DEFAULT '' CHECK (octet_length(call_id) <= 128),
    model               text NOT NULL DEFAULT '' CHECK (octet_length(model) <= 256),
    usage_known         boolean NOT NULL,
    input_tokens        bigint NOT NULL CHECK (input_tokens >= 0),
    cached_input_tokens bigint NOT NULL CHECK (cached_input_tokens >= 0),
    output_tokens       bigint NOT NULL CHECK (output_tokens >= 0),
    cost_millicents     bigint NOT NULL CHECK (cost_millicents >= 0),
    content_kept        boolean NOT NULL DEFAULT false,
    segments            jsonb NOT NULL CHECK (jsonb_typeof(segments) = 'array' AND octet_length(segments::text) <= 262144),
    PRIMARY KEY (run_id, n)
);

CREATE TABLE IF NOT EXISTS agent_context_run_events (
    run_id        uuid NOT NULL REFERENCES agent_context_runs(id) ON DELETE CASCADE,
    seq           integer NOT NULL CHECK (seq >= 1),
    created_at    timestamptz NOT NULL DEFAULT now(),
    kind          text NOT NULL CHECK (kind IN ('read', 'index', 'search', 'pin', 'context_change', 'inject', 'outcome', 'need')),
    resolution_id uuid,
    package       text NOT NULL DEFAULT '' CHECK (octet_length(package) <= 64),
    version       integer NOT NULL DEFAULT 0 CHECK (version >= 0),
    path          text NOT NULL DEFAULT '' CHECK (octet_length(path) <= 512),
    PRIMARY KEY (run_id, seq)
);

CREATE TABLE IF NOT EXISTS agent_context_run_outcomes (
    run_id      uuid PRIMARY KEY REFERENCES agent_context_runs(id) ON DELETE CASCADE,
    result      text NOT NULL CHECK (result IN ('success', 'failure', 'abandoned')),
    score       double precision CHECK (score IS NULL OR (score >= 0 AND score <= 1)),
    note        text NOT NULL DEFAULT '' CHECK (octet_length(note) <= 280),
    recorded_at timestamptz NOT NULL DEFAULT now()
);

-- ADR-20261218233807 §3: an app's AI binding can name a context to inject
-- into every call it makes through that integration. The row goes with the
-- binding.
CREATE TABLE IF NOT EXISTS agent_context_bindings (
    app_id         uuid NOT NULL,
    integration_id uuid NOT NULL,
    account_id     uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    package        text NOT NULL CHECK (package ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    version        integer NOT NULL DEFAULT 0 CHECK (version >= 0),
    inject         text NOT NULL DEFAULT 'pinned' CHECK (inject IN ('pinned')),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (app_id, integration_id),
    FOREIGN KEY (app_id, integration_id) REFERENCES outbound_app_bindings (app_id, integration_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_context_bindings_account_idx ON agent_context_bindings (account_id);
COMMENT ON TABLE agent_context_bindings IS 'ADR-20261218233807 §3 the context an AI binding injects (version 0 is live); apid writes, outboundd reads.';

-- ADR-20261218233807 §6: what an agent said its context lacks. apid only.
-- A need outlives its run (runs are swept sooner), so it keeps the key.
CREATE TABLE IF NOT EXISTS agent_context_needs (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id      uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    run_id          uuid REFERENCES agent_context_runs(id) ON DELETE SET NULL,
    run_key         text NOT NULL CHECK (run_key ~ '^[A-Za-z0-9._:@+=|-]{1,128}$'),
    resolution_id   uuid REFERENCES agent_context_resolutions(id) ON DELETE SET NULL,
    topic           text NOT NULL CHECK (octet_length(topic) BETWEEN 1 AND 120),
    topic_key       text NOT NULL CHECK (octet_length(topic_key) BETWEEN 1 AND 120),
    question        text NOT NULL CHECK (octet_length(question) BETWEEN 1 AND 2000),
    reason          text NOT NULL DEFAULT '' CHECK (octet_length(reason) <= 1000),
    status          text NOT NULL CHECK (status IN ('open', 'answered_by_search', 'answered', 'dismissed')),
    hits            jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(hits) = 'array' AND octet_length(hits::text) <= 8192),
    answer_package  text NOT NULL DEFAULT '' CHECK (octet_length(answer_package) <= 64),
    answer_version  integer NOT NULL DEFAULT 0 CHECK (answer_version >= 0),
    answer_path     text NOT NULL DEFAULT '' CHECK (octet_length(answer_path) <= 512),
    answered_at     timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS agent_context_needs_topic_idx ON agent_context_needs (account_id, status, topic_key);
CREATE INDEX IF NOT EXISTS agent_context_needs_run_idx ON agent_context_needs (account_id, run_key);
CREATE INDEX IF NOT EXISTS agent_context_needs_sweep_idx ON agent_context_needs (created_at);
COMMENT ON TABLE agent_context_needs IS 'ADR-20261218233807 §6 needs agents record and owners answer into draft versions; apid only.';

-- ADR-20261218233807 §8: a correction proposed as a draft version. apid
-- writes it; with draft_with, outboundd claims a drafting row, asks the
-- model and stores its diff, and apid turns the diff into the version.
CREATE TABLE IF NOT EXISTS agent_context_proposals (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id         uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    package_id         uuid NOT NULL REFERENCES agent_context_packages(id) ON DELETE CASCADE,
    base_version       integer NOT NULL CHECK (base_version >= 1),
    version            integer CHECK (version IS NULL OR version >= 1),
    status             text NOT NULL CHECK (status IN ('drafting', 'drafted', 'ready', 'failed', 'promoted', 'discarded')),
    run_key            text NOT NULL DEFAULT '' CHECK (run_key = '' OR run_key ~ '^[A-Za-z0-9._:@+=|-]{1,128}$'),
    correction         text NOT NULL CHECK (octet_length(correction) BETWEEN 1 AND 16384),
    path               text NOT NULL DEFAULT '' CHECK (octet_length(path) <= 512),
    draft_with         uuid,
    model              text NOT NULL DEFAULT '' CHECK (octet_length(model) <= 256),
    draft_diff         text NOT NULL DEFAULT '' CHECK (octet_length(draft_diff) <= 131072),
    error_code         text NOT NULL DEFAULT '' CHECK (octet_length(error_code) <= 64),
    claimed_until      timestamptz,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    CHECK ((status = 'ready' OR status = 'promoted') = (version IS NOT NULL) OR status = 'discarded'),
    CHECK (status NOT IN ('drafting', 'drafted') OR draft_with IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS agent_context_proposals_package_idx ON agent_context_proposals (package_id, created_at DESC);
CREATE INDEX IF NOT EXISTS agent_context_proposals_drafting_idx ON agent_context_proposals (created_at) WHERE status IN ('drafting', 'drafted');
COMMENT ON TABLE agent_context_proposals IS 'ADR-20261218233807 §8 proposed corrections as draft versions; apid writes, outboundd stores a draft_with diff.';

-- ADR-20261218233807 §7.1: replay evaluations. apid creates a pending
-- row; outboundd claims it, replays the base version's injected turns with
-- the candidate's text, judges the answers and writes the items and totals.
CREATE TABLE IF NOT EXISTS agent_context_evaluations (
    id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id           uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    package_id           uuid NOT NULL REFERENCES agent_context_packages(id) ON DELETE CASCADE,
    base_version         integer NOT NULL CHECK (base_version >= 1),
    candidate_version    integer NOT NULL CHECK (candidate_version >= 1),
    judge_integration_id uuid NOT NULL,
    judge_model          text NOT NULL CHECK (octet_length(judge_model) BETWEEN 1 AND 256),
    sample_size          integer NOT NULL CHECK (sample_size BETWEEN 1 AND 50),
    max_loss_rate        integer NOT NULL CHECK (max_loss_rate BETWEEN 0 AND 100),
    state                text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'running', 'done', 'failed')),
    pass                 boolean,
    wins                 integer NOT NULL DEFAULT 0 CHECK (wins >= 0),
    ties                 integer NOT NULL DEFAULT 0 CHECK (ties >= 0),
    losses               integer NOT NULL DEFAULT 0 CHECK (losses >= 0),
    candidate_errors     integer NOT NULL DEFAULT 0 CHECK (candidate_errors >= 0),
    judge_errors         integer NOT NULL DEFAULT 0 CHECK (judge_errors >= 0),
    skipped              integer NOT NULL DEFAULT 0 CHECK (skipped >= 0),
    error_code           text NOT NULL DEFAULT '' CHECK (octet_length(error_code) <= 64),
    created_at           timestamptz NOT NULL DEFAULT now(),
    started_at           timestamptz,
    finished_at          timestamptz,
    CHECK (candidate_version <> base_version),
    CHECK ((state = 'done') = (pass IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS agent_context_evaluations_package_idx ON agent_context_evaluations (package_id, created_at DESC);
CREATE INDEX IF NOT EXISTS agent_context_evaluations_account_idx ON agent_context_evaluations (account_id, created_at);
CREATE INDEX IF NOT EXISTS agent_context_evaluations_pending_idx ON agent_context_evaluations (created_at) WHERE state IN ('pending', 'running');

CREATE TABLE IF NOT EXISTS agent_context_evaluation_items (
    evaluation_id             uuid NOT NULL REFERENCES agent_context_evaluations(id) ON DELETE CASCADE,
    n                         integer NOT NULL CHECK (n >= 1),
    run_key                   text NOT NULL CHECK (octet_length(run_key) BETWEEN 1 AND 128),
    turn                      integer NOT NULL CHECK (turn >= 1),
    verdict                   text NOT NULL CHECK (verdict IN ('win', 'tie', 'loss', 'candidate_error', 'judge_error')),
    candidate_status          integer NOT NULL DEFAULT 0 CHECK (candidate_status BETWEEN 0 AND 599),
    base_cost_millicents      bigint NOT NULL DEFAULT 0 CHECK (base_cost_millicents >= 0),
    candidate_cost_millicents bigint NOT NULL DEFAULT 0 CHECK (candidate_cost_millicents >= 0),
    PRIMARY KEY (evaluation_id, n)
);

-- ADR-20261218233807 §7.2: a package canary. apid writes it and judges it;
-- outboundd reads the active one when it injects name@live.
CREATE TABLE IF NOT EXISTS agent_context_canaries (
    id                          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id                  uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    package_id                  uuid NOT NULL REFERENCES agent_context_packages(id) ON DELETE CASCADE,
    base_version                integer NOT NULL CHECK (base_version >= 1),
    version                     integer NOT NULL CHECK (version >= 1),
    percent                     integer NOT NULL CHECK (percent BETWEEN 1 AND 50),
    max_success_rate_drop       integer NOT NULL CHECK (max_success_rate_drop BETWEEN 0 AND 100),
    max_tokens_increase_percent integer NOT NULL CHECK (max_tokens_increase_percent BETWEEN 0 AND 1000),
    max_cost_increase_percent   integer NOT NULL CHECK (max_cost_increase_percent BETWEEN 0 AND 1000),
    min_runs                    integer NOT NULL CHECK (min_runs BETWEEN 10 AND 100000),
    min_runs_with_outcome       integer NOT NULL CHECK (min_runs_with_outcome BETWEEN 5 AND 100000),
    state                       text NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'rolled_back', 'stopped', 'ended')),
    reason                      text NOT NULL DEFAULT '' CHECK (reason IN ('', 'success_rate', 'tokens', 'cost')),
    started_at                  timestamptz NOT NULL DEFAULT now(),
    decided_at                  timestamptz,
    CHECK (version <> base_version),
    CHECK ((state = 'active') = (decided_at IS NULL)),
    CHECK ((state = 'rolled_back') = (reason <> ''))
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_context_canaries_active_key ON agent_context_canaries (package_id) WHERE state = 'active';
CREATE INDEX IF NOT EXISTS agent_context_canaries_package_idx ON agent_context_canaries (package_id, started_at DESC);
CREATE INDEX IF NOT EXISTS agent_context_runs_created_idx ON agent_context_runs (resolution_id, created_at) WHERE resolution_id IS NOT NULL;
COMMENT ON TABLE agent_context_evaluations IS 'ADR-20261218233807 §7.1 replay evaluations of a candidate version against live; apid creates, outboundd runs.';
COMMENT ON TABLE agent_context_canaries IS 'ADR-20261218233807 §7.2 package canaries over new context runs; apid writes and judges, outboundd reads.';

-- ADR-20261027090019 §1–2 (rollout step 2): agent contexts, the declared code
-- and dependency drives a run mounts. apid writes the declaration and build
-- requests; agentd claims requests, resolves refs and writes versions.
CREATE TABLE IF NOT EXISTS agent_contexts (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id  uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name        text NOT NULL CHECK (name ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    description text NOT NULL DEFAULT '' CHECK (octet_length(description) <= 280),
    sources     jsonb NOT NULL CHECK (jsonb_typeof(sources) = 'array'),
    permissions jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(permissions) = 'object'),
    refresh     text NOT NULL DEFAULT 'push' CHECK (refresh IN ('push', 'manual')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    deleted_at  timestamptz
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_contexts_name_key ON agent_contexts (account_id, name) WHERE deleted_at IS NULL;

CREATE TABLE IF NOT EXISTS agent_context_versions (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    context_id   uuid NOT NULL REFERENCES agent_contexts(id) ON DELETE CASCADE,
    account_id   uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    version      integer NOT NULL CHECK (version >= 1),
    digest       text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    base_image   text NOT NULL CHECK (base_image <> ''),
    revisions    jsonb NOT NULL CHECK (jsonb_typeof(revisions) = 'array'),
    status       text NOT NULL DEFAULT 'building' CHECK (status IN ('building', 'ready', 'failed', 'retired')),
    src_image_key  text NOT NULL DEFAULT '',
    deps_image_key text NOT NULL DEFAULT '',
    pkg_image_key  text NOT NULL DEFAULT '',
    src_bytes    bigint NOT NULL DEFAULT 0 CHECK (src_bytes >= 0),
    deps_bytes   bigint NOT NULL DEFAULT 0 CHECK (deps_bytes >= 0),
    pkg_bytes    bigint NOT NULL DEFAULT 0 CHECK (pkg_bytes >= 0),
    error_code   text NOT NULL DEFAULT '',
    build_owner  text NOT NULL DEFAULT '',
    build_lease_until timestamptz,
    build_attempts integer NOT NULL DEFAULT 0 CHECK (build_attempts >= 0),
    created_at   timestamptz NOT NULL DEFAULT now(),
    ready_at     timestamptz,
    CONSTRAINT agent_context_versions_number_key UNIQUE (context_id, version),
    CONSTRAINT agent_context_versions_digest_key UNIQUE (context_id, digest),
    CHECK ((status = 'ready') = (ready_at IS NOT NULL)),
    CHECK ((status = 'failed') = (error_code <> ''))
);

CREATE INDEX IF NOT EXISTS agent_context_versions_building_idx ON agent_context_versions (created_at) WHERE status = 'building';

-- ADR-20261027090019 §2 step 3: images builderd built, per account, keyed by
-- what made them (an archive and path for source; base, command and lockfile
-- digests for dependencies), so a later version reuses them.
CREATE TABLE IF NOT EXISTS agent_context_images (
    account_id  uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    kind        text NOT NULL CHECK (kind IN ('src', 'deps', 'pkg')),
    key         text NOT NULL CHECK (key ~ '^[0-9a-f]{64}$'),
    storage_key text NOT NULL CHECK (storage_key <> ''),
    bytes       bigint NOT NULL CHECK (bytes > 0),
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, kind, key)
);

CREATE TABLE IF NOT EXISTS agent_context_builds (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    context_id   uuid NOT NULL REFERENCES agent_contexts(id) ON DELETE CASCADE,
    account_id   uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    reason       text NOT NULL CHECK (reason IN ('create', 'update', 'manual', 'push')),
    state        text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'resolving', 'resolved', 'failed')),
    owner        text NOT NULL DEFAULT '',
    lease_until  timestamptz,
    version_id   uuid REFERENCES agent_context_versions(id) ON DELETE SET NULL,
    reused       boolean NOT NULL DEFAULT false,
    error_code   text NOT NULL DEFAULT '',
    error        text NOT NULL DEFAULT '' CHECK (octet_length(error) <= 1024),
    requested_at timestamptz NOT NULL DEFAULT now(),
    finished_at  timestamptz,
    CHECK ((state IN ('resolved', 'failed')) = (finished_at IS NOT NULL)),
    CHECK ((state = 'failed') = (error_code <> '')),
    CHECK ((state = 'resolving') = (lease_until IS NOT NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_context_builds_open_key ON agent_context_builds (context_id) WHERE state IN ('pending', 'resolving');
CREATE INDEX IF NOT EXISTS agent_context_builds_context_idx ON agent_context_builds (context_id, requested_at DESC);
CREATE INDEX IF NOT EXISTS agent_context_builds_queue_idx ON agent_context_builds (requested_at) WHERE state IN ('pending', 'resolving');
CREATE INDEX IF NOT EXISTS agent_context_builds_sweep_idx ON agent_context_builds (finished_at) WHERE finished_at IS NOT NULL;
-- ADR-20261027090019 §3 rollout step 4: the context a run names. apid
-- inserts the row with the run; agentd pins the version the run's VM gets
-- when it starts the run, and a run queued again keeps its pin.
CREATE TABLE IF NOT EXISTS agent_run_contexts (
    run_id            uuid PRIMARY KEY REFERENCES agent_runs(id) ON DELETE CASCADE,
    account_id        uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    context_id        uuid NOT NULL REFERENCES agent_contexts(id) ON DELETE CASCADE,
    requested_version integer CHECK (requested_version IS NULL OR requested_version >= 1),
    version_id        uuid REFERENCES agent_context_versions(id) ON DELETE SET NULL,
    pinned_at         timestamptz,
    created_at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS agent_run_contexts_version_idx ON agent_run_contexts (version_id) WHERE version_id IS NOT NULL;
-- ADR-20261218233807 §7.3 suite evaluations: tasks (a prompt and a check
-- command) run as trials in sandbox sessions started from one checkpoint,
-- for the live version and a candidate. apid records a suite and its
-- trials and works them.
CREATE TABLE IF NOT EXISTS agent_context_suites (
    id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id            uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    package_id            uuid NOT NULL REFERENCES agent_context_packages(id) ON DELETE CASCADE,
    base_version          integer NOT NULL CHECK (base_version >= 1),
    candidate_version     integer NOT NULL CHECK (candidate_version >= 1),
    checkpoint            text NOT NULL CHECK (octet_length(checkpoint) <= 128),
    runner                text NOT NULL CHECK (runner IN ('command', 'agent')),
    spec                  jsonb NOT NULL CHECK (jsonb_typeof(spec) = 'object'),
    trials                integer NOT NULL CHECK (trials BETWEEN 1 AND 10),
    timeout_seconds       integer NOT NULL CHECK (timeout_seconds BETWEEN 1 AND 1800),
    max_success_rate_drop integer NOT NULL CHECK (max_success_rate_drop BETWEEN 0 AND 100),
    state                 text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'running', 'done', 'failed', 'cancelled')),
    pass                  boolean,
    error_code            text NOT NULL DEFAULT '' CHECK (octet_length(error_code) <= 64),
    cancel_requested      boolean NOT NULL DEFAULT false,
    created_at            timestamptz NOT NULL DEFAULT now(),
    started_at            timestamptz,
    finished_at           timestamptz,
    CHECK (candidate_version <> base_version),
    CHECK ((runner = 'command') = (checkpoint <> '')),
    CHECK ((state = 'done') = (pass IS NOT NULL)),
    CHECK ((state IN ('done', 'failed', 'cancelled')) = (finished_at IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS agent_context_suites_package_idx ON agent_context_suites (package_id, created_at DESC);
CREATE INDEX IF NOT EXISTS agent_context_suites_account_idx ON agent_context_suites (account_id, created_at);
CREATE INDEX IF NOT EXISTS agent_context_suites_open_idx ON agent_context_suites (created_at) WHERE state IN ('pending', 'running');

CREATE TABLE IF NOT EXISTS agent_context_suite_trials (
    suite_id        uuid NOT NULL REFERENCES agent_context_suites(id) ON DELETE CASCADE,
    n               integer NOT NULL CHECK (n >= 1),
    task            integer NOT NULL CHECK (task >= 0),
    arm             text NOT NULL CHECK (arm IN ('live', 'candidate')),
    version         integer NOT NULL CHECK (version >= 1),
    state           text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'running', 'passed', 'failed', 'error', 'cancelled')),
    phase           text NOT NULL DEFAULT '' CHECK (phase IN ('', 'provision', 'deliver', 'run', 'check', 'close')),
    outcome         text NOT NULL DEFAULT '' CHECK (outcome IN ('', 'passed', 'failed', 'error', 'cancelled')),
    sandbox_id      uuid,
    handle          text NOT NULL DEFAULT '' CHECK (octet_length(handle) <= 128),
    run_key         text NOT NULL CHECK (octet_length(run_key) BETWEEN 1 AND 128),
    run_exit        integer,
    check_exit      integer,
    input_tokens    bigint NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    cost_millicents bigint NOT NULL DEFAULT 0 CHECK (cost_millicents >= 0),
    error           text NOT NULL DEFAULT '' CHECK (octet_length(error) <= 512),
    owner           text NOT NULL DEFAULT '',
    lease_until     timestamptz,
    started_at      timestamptz,
    finished_at     timestamptz,
    PRIMARY KEY (suite_id, n),
    CHECK ((state IN ('passed', 'failed', 'error', 'cancelled')) = (finished_at IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS agent_context_suite_trials_open_idx ON agent_context_suite_trials (suite_id, n) WHERE state IN ('queued', 'running');
COMMENT ON TABLE agent_context_suites IS 'ADR-20261218233807 §7.3 suite evaluations of a candidate package version against live; apid only.';
COMMENT ON TABLE agent_context_suite_trials IS 'ADR-20261218233807 §7.3 one trial of a suite task in its own sandbox session; apid only.';
COMMENT ON TABLE agent_run_contexts IS 'ADR-20261027090019 §3 the context a run names: apid inserts, agentd pins the version at start.';
COMMENT ON TABLE agent_contexts IS 'ADR-20261027090019 §1 declared agent contexts (sources, permissions, refresh); apid only.';
COMMENT ON TABLE agent_context_versions IS 'ADR-20261027090019 §2 immutable context versions keyed by digest; agentd inserts, builderd builds their images.';
COMMENT ON TABLE agent_context_images IS 'ADR-20261027090019 §2 context images builderd published, reused by key; builderd only.';
COMMENT ON TABLE agent_context_builds IS 'ADR-20261027090019 §2 build requests: apid inserts, agentd claims and resolves.';

COMMENT ON TABLE agent_context_turns IS 'ADR-20261218233807 §5 one model call of a context run: sizes, token shares and keyed digests, never text; outboundd only.';
COMMENT ON TABLE agent_context_digest_keys IS 'ADR-20261218233807 §5 per-account HMAC key for segment digests; never returned by the API.';
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_context_suite_trials;
DROP TABLE IF EXISTS agent_context_suites;
DROP TABLE IF EXISTS agent_run_contexts;
DROP TABLE IF EXISTS agent_context_builds;
DROP TABLE IF EXISTS agent_context_images;
DROP TABLE IF EXISTS agent_context_versions;
DROP TABLE IF EXISTS agent_contexts;
DROP TABLE IF EXISTS agent_context_canaries;
DROP TABLE IF EXISTS agent_context_evaluation_items;
DROP TABLE IF EXISTS agent_context_evaluations;
DROP TABLE IF EXISTS agent_context_proposals;
DROP TABLE IF EXISTS agent_context_needs;
DROP TABLE IF EXISTS agent_context_bindings;
DROP TABLE IF EXISTS agent_context_run_outcomes;
DROP TABLE IF EXISTS agent_context_run_events;
DROP TABLE IF EXISTS agent_context_turns;
DROP TABLE IF EXISTS agent_context_runs;
DROP TABLE IF EXISTS agent_context_digest_keys;
DROP TABLE IF EXISTS agent_context_resolutions;
DROP TABLE IF EXISTS agent_context_blobs;
DROP TABLE IF EXISTS agent_context_version_files;
DROP TABLE IF EXISTS agent_context_package_versions;
DROP TABLE IF EXISTS agent_context_packages;
