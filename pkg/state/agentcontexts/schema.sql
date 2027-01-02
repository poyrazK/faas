-- Compile-time projection of the tables the agent context queries read.
-- Runtime schema is owned by migration 20261222214633100 (and, for
-- accounts, earlier migrations). This file never executes against a database.
CREATE TABLE accounts (
 id uuid NOT NULL,
 plan text NOT NULL,
 status text NOT NULL
);

CREATE TABLE agent_context_packages (
    id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id            uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name                  text NOT NULL CHECK (name ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    description           text NOT NULL DEFAULT '' CHECK (octet_length(description) <= 280),
    live_version          integer CHECK (live_version IS NULL OR live_version >= 1),
    previous_live_version integer CHECK (previous_live_version IS NULL OR previous_live_version >= 1),
    next_version          integer NOT NULL DEFAULT 1 CHECK (next_version >= 1),
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now(),
    check_of              text,
    CONSTRAINT agent_context_packages_name_key UNIQUE (account_id, name)
);

CREATE TABLE agent_context_package_versions (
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

CREATE TABLE agent_context_version_files (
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

CREATE TABLE agent_context_blobs (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    sha256     text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    body       bytea NOT NULL CHECK (octet_length(body) <= 16777216),
    size       integer NOT NULL CHECK (size = octet_length(body)),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, sha256)
);

CREATE TABLE agent_context_resolutions (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id      uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    digest          text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    root_package_id uuid NOT NULL REFERENCES agent_context_packages(id) ON DELETE CASCADE,
    root_version    integer NOT NULL CHECK (root_version >= 1),
    body            jsonb NOT NULL CHECK (octet_length(body::text) <= 1048576),
    created_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_context_resolutions_digest_key UNIQUE (account_id, digest)
);


CREATE TABLE agent_context_digest_keys (
    account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    key        bytea NOT NULL CHECK (octet_length(key) = 32),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE agent_context_runs (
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

CREATE TABLE agent_context_turns (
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

CREATE TABLE agent_context_run_events (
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

CREATE TABLE agent_context_run_outcomes (
    run_id      uuid PRIMARY KEY REFERENCES agent_context_runs(id) ON DELETE CASCADE,
    result      text NOT NULL CHECK (result IN ('success', 'failure', 'abandoned')),
    score       double precision CHECK (score IS NULL OR (score >= 0 AND score <= 1)),
    note        text NOT NULL DEFAULT '' CHECK (octet_length(note) <= 280),
    recorded_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE apps (
 id uuid NOT NULL,
 account_id uuid NOT NULL,
 slug text NOT NULL,
 status text NOT NULL
);

CREATE TABLE outbound_integrations (
 id uuid NOT NULL,
 account_id uuid,
 name text NOT NULL,
 ai_provider text
);

CREATE TABLE outbound_app_bindings (
 account_id uuid NOT NULL,
 app_id uuid NOT NULL,
 integration_id uuid NOT NULL
);

CREATE TABLE agent_context_bindings (
    app_id         uuid NOT NULL,
    integration_id uuid NOT NULL,
    account_id     uuid NOT NULL,
    package        text NOT NULL,
    version        integer NOT NULL DEFAULT 0,
    inject         text NOT NULL DEFAULT 'pinned',
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (app_id, integration_id)
);

CREATE TABLE agent_context_needs (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id      uuid NOT NULL,
    run_id          uuid,
    run_key         text NOT NULL,
    resolution_id   uuid,
    topic           text NOT NULL,
    topic_key       text NOT NULL,
    question        text NOT NULL,
    reason          text NOT NULL DEFAULT '',
    status          text NOT NULL,
    hits            jsonb NOT NULL DEFAULT '[]',
    answer_package  text NOT NULL DEFAULT '',
    answer_version  integer NOT NULL DEFAULT 0,
    answer_path     text NOT NULL DEFAULT '',
    answered_at     timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE agent_context_proposals (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id         uuid NOT NULL,
    package_id         uuid NOT NULL,
    base_version       integer NOT NULL,
    version            integer,
    status             text NOT NULL,
    run_key            text NOT NULL DEFAULT '',
    correction         text NOT NULL,
    path               text NOT NULL DEFAULT '',
    draft_with         uuid,
    model              text NOT NULL DEFAULT '',
    draft_diff         text NOT NULL DEFAULT '',
    error_code         text NOT NULL DEFAULT '',
    claimed_until      timestamptz,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    pull_request_number bigint NOT NULL DEFAULT 0,
    pull_request_url   text NOT NULL DEFAULT '',
    tests_state        text NOT NULL DEFAULT '',
    tests_error        text NOT NULL DEFAULT ''
);

CREATE TABLE agent_context_evaluations (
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
CREATE INDEX agent_context_evaluations_package_idx ON agent_context_evaluations (package_id, created_at DESC);
CREATE INDEX agent_context_evaluations_account_idx ON agent_context_evaluations (account_id, created_at);
CREATE INDEX agent_context_evaluations_pending_idx ON agent_context_evaluations (created_at) WHERE state IN ('pending', 'running');

CREATE TABLE agent_context_evaluation_items (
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
CREATE TABLE agent_context_canaries (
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
CREATE UNIQUE INDEX agent_context_canaries_active_key ON agent_context_canaries (package_id) WHERE state = 'active';
CREATE INDEX agent_context_canaries_package_idx ON agent_context_canaries (package_id, started_at DESC);

-- ADR-20261027090019 §1–2: agent contexts, their build requests and
-- versions. apid writes contexts and inserts builds; agentd claims builds and
-- writes versions.
CREATE TABLE github_installations (
 account_id uuid NOT NULL,
 installation_id bigint NOT NULL,
 sealed_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE agent_contexts (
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
CREATE UNIQUE INDEX agent_contexts_name_key ON agent_contexts (account_id, name) WHERE deleted_at IS NULL;

CREATE TABLE agent_context_versions (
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

CREATE INDEX agent_context_versions_building_idx ON agent_context_versions (created_at) WHERE status = 'building';

-- ADR-20261027090019 §2 step 3: images builderd built, per account, keyed by
-- what made them (an archive and path for source; base, command and lockfile
-- digests for dependencies), so a later version reuses them.
CREATE TABLE agent_context_images (
    account_id  uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    kind        text NOT NULL CHECK (kind IN ('src', 'deps', 'pkg')),
    key         text NOT NULL CHECK (key ~ '^[0-9a-f]{64}$'),
    storage_key text NOT NULL CHECK (storage_key <> ''),
    bytes       bigint NOT NULL CHECK (bytes > 0),
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, kind, key)
);

CREATE TABLE agent_context_builds (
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
CREATE UNIQUE INDEX agent_context_builds_open_key ON agent_context_builds (context_id) WHERE state IN ('pending', 'resolving');
CREATE INDEX agent_context_builds_context_idx ON agent_context_builds (context_id, requested_at DESC);
CREATE INDEX agent_context_builds_queue_idx ON agent_context_builds (requested_at) WHERE state IN ('pending', 'resolving');
CREATE INDEX agent_context_builds_sweep_idx ON agent_context_builds (finished_at) WHERE finished_at IS NOT NULL;

-- ADR-20261027090019 §3 rollout step 4: the context a run names. apid
-- inserts the row with the run; agentd pins the version the run's VM gets
-- when it starts the run, and a run queued again keeps its pin.
CREATE TABLE agent_runs (
    id              uuid PRIMARY KEY,
    account_id      uuid NOT NULL,
    agent_id        uuid NOT NULL,
    state           text NOT NULL,
    outcome_message text
);

CREATE TABLE agent_run_contexts (
    run_id            uuid PRIMARY KEY,
    account_id        uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    context_id        uuid NOT NULL REFERENCES agent_contexts(id) ON DELETE CASCADE,
    requested_version integer CHECK (requested_version IS NULL OR requested_version >= 1),
    version_id        uuid REFERENCES agent_context_versions(id) ON DELETE SET NULL,
    pinned_at         timestamptz,
    created_at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX agent_run_contexts_version_idx ON agent_run_contexts (version_id) WHERE version_id IS NOT NULL;

-- ADR-20261218233807 §7.3 suite evaluations: tasks (a prompt and a check
-- command) run as trials in sandbox sessions started from one checkpoint,
-- for the live version and a candidate. apid records a suite and its
-- trials and works them.
CREATE TABLE agent_context_suites (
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
    automatic             boolean NOT NULL DEFAULT false,
    max_cost_millicents   bigint NOT NULL DEFAULT 0,
    CHECK (candidate_version <> base_version),
    CHECK ((runner = 'command') = (checkpoint <> '')),
    CHECK ((state = 'done') = (pass IS NOT NULL)),
    CHECK ((state IN ('done', 'failed', 'cancelled')) = (finished_at IS NOT NULL))
);
CREATE INDEX agent_context_suites_package_idx ON agent_context_suites (package_id, created_at DESC);
CREATE INDEX agent_context_suites_account_idx ON agent_context_suites (account_id, created_at);
CREATE INDEX agent_context_suites_open_idx ON agent_context_suites (created_at) WHERE state IN ('pending', 'running');

CREATE TABLE agent_context_suite_trials (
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
CREATE INDEX agent_context_suite_trials_open_idx ON agent_context_suite_trials (suite_id, n) WHERE state IN ('queued', 'running');

CREATE TABLE agent_context_git_sources (
    account_id      uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name            text NOT NULL CHECK (name ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    installation_id bigint NOT NULL CHECK (installation_id > 0),
    repository      text NOT NULL CHECK (repository ~ '^[^/[:space:]]+/[^/[:space:]]+$' AND octet_length(repository) <= 255),
    branch          text NOT NULL CHECK (branch <> '' AND octet_length(branch) <= 255),
    path            text NOT NULL DEFAULT '' CHECK (octet_length(path) <= 512),
    live            boolean NOT NULL DEFAULT false,
    synced_commit   text NOT NULL DEFAULT '' CHECK (synced_commit ~ '^([0-9a-f]{40})?$'),
    synced_kind     text NOT NULL DEFAULT '' CHECK (synced_kind IN ('', 'package', 'import')),
    synced_reads    text[] NOT NULL DEFAULT '{}',
    synced_version  integer CHECK (synced_version >= 1),
    synced_at       timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    checks          jsonb,
    PRIMARY KEY (account_id, name),
    CHECK ((synced_commit = '') = (synced_at IS NULL))
);
CREATE INDEX agent_context_git_sources_repository_idx ON agent_context_git_sources (installation_id, lower(repository));

CREATE TABLE agent_context_git_syncs (
    account_id   uuid NOT NULL,
    name         text NOT NULL,
    pr_number    integer NOT NULL DEFAULT 0 CHECK (pr_number >= 0),
    commit_sha   text NOT NULL DEFAULT '' CHECK (commit_sha ~ '^([0-9a-f]{40})?$'),
    seq          bigint NOT NULL DEFAULT 1 CHECK (seq >= 1),
    state        text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'running', 'done', 'failed')),
    attempts     integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    owner        text NOT NULL DEFAULT '',
    lease_until  timestamptz,
    run_after    timestamptz NOT NULL DEFAULT now(),
    commented    boolean NOT NULL DEFAULT false,
    error_code   text NOT NULL DEFAULT '' CHECK (octet_length(error_code) <= 64),
    error        text NOT NULL DEFAULT '' CHECK (octet_length(error) <= 1024),
    finished_at  timestamptz,
    PRIMARY KEY (account_id, name, pr_number),
    FOREIGN KEY (account_id, name) REFERENCES agent_context_git_sources (account_id, name) ON DELETE CASCADE,
    CHECK ((pr_number = 0) = (commit_sha = '')),
    CHECK ((state = 'running') = (lease_until IS NOT NULL)),
    CHECK ((state IN ('done', 'failed')) = (finished_at IS NOT NULL))
);
CREATE INDEX agent_context_git_syncs_open_idx ON agent_context_git_syncs (run_after) WHERE state IN ('pending', 'running');
CREATE INDEX agent_context_git_syncs_sweep_idx ON agent_context_git_syncs (finished_at) WHERE finished_at IS NOT NULL AND pr_number > 0;

-- ADR-20261218233807 amendment 10: a hosted agent's context package.
CREATE TABLE agents (
    id         uuid PRIMARY KEY,
    account_id uuid NOT NULL,
    name       text NOT NULL,
    state      text NOT NULL
);

CREATE TABLE agent_context_agent_bindings (
    agent_id   uuid PRIMARY KEY REFERENCES agents(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    package    text NOT NULL CHECK (package ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    version    integer NOT NULL DEFAULT 0 CHECK (version >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- ADR-20261218233807 amendment 11: checks on pull requests.
CREATE TABLE agent_context_checks (
    id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id           uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    package              text NOT NULL CHECK (package ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    installation_id      bigint NOT NULL CHECK (installation_id > 0),
    repository           text NOT NULL CHECK (repository ~ '^[^/[:space:]]+/[^/[:space:]]+$' AND octet_length(repository) <= 255),
    pr_number            integer NOT NULL CHECK (pr_number > 0),
    commit_sha           text NOT NULL CHECK (commit_sha ~ '^[0-9a-f]{40}$'),
    inputs_digest        text NOT NULL DEFAULT '' CHECK (inputs_digest ~ '^([0-9a-f]{64})?$'),
    scratch_package_id   uuid,
    suite_id             uuid,
    state                text NOT NULL DEFAULT 'running' CHECK (state IN ('running', 'done')),
    conclusion           text NOT NULL DEFAULT '' CHECK (conclusion IN ('', 'success', 'failure', 'neutral', 'cancelled')),
    title                text NOT NULL CHECK (octet_length(title) BETWEEN 1 AND 255),
    summary              text NOT NULL CHECK (octet_length(summary) BETWEEN 1 AND 8192),
    result               jsonb CHECK (result IS NULL OR jsonb_typeof(result) = 'object'),
    max_cost_millicents  bigint NOT NULL DEFAULT 0 CHECK (max_cost_millicents >= 0),
    cost_millicents      bigint NOT NULL DEFAULT 0 CHECK (cost_millicents >= 0),
    created_at           timestamptz NOT NULL DEFAULT now(),
    finished_at          timestamptz,
    seq                  bigint NOT NULL DEFAULT 1 CHECK (seq >= 1),
    delivered_seq        bigint NOT NULL DEFAULT 0 CHECK (delivered_seq >= 0),
    check_run_id         bigint NOT NULL DEFAULT 0 CHECK (check_run_id >= 0),
    delivery_attempts    integer NOT NULL DEFAULT 0 CHECK (delivery_attempts >= 0),
    deliver_after        timestamptz NOT NULL DEFAULT now(),
    CHECK ((state = 'done') = (finished_at IS NOT NULL)),
    CHECK ((state = 'done') = (conclusion <> '')),
    CHECK ((suite_id IS NULL) = (scratch_package_id IS NULL)),
    CHECK (state = 'done' OR suite_id IS NOT NULL)
);
CREATE INDEX agent_context_checks_package_idx ON agent_context_checks (account_id, package, created_at DESC);
CREATE INDEX agent_context_checks_account_idx ON agent_context_checks (account_id, created_at) WHERE suite_id IS NOT NULL;
CREATE UNIQUE INDEX agent_context_checks_running_idx ON agent_context_checks (account_id, package, pr_number) WHERE state = 'running';
CREATE INDEX agent_context_checks_deliver_idx ON agent_context_checks (deliver_after) WHERE delivered_seq < seq;
CREATE INDEX agent_context_checks_sweep_idx ON agent_context_checks (finished_at) WHERE finished_at IS NOT NULL;

-- ADR-20261218233807 amendment 13: search by meaning.
CREATE TABLE agent_context_semantic_search (
    package_id     uuid PRIMARY KEY REFERENCES agent_context_packages(id) ON DELETE CASCADE,
    account_id     uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    integration_id uuid NOT NULL REFERENCES outbound_integrations(id) ON DELETE CASCADE,
    model          text NOT NULL CHECK (octet_length(model) BETWEEN 1 AND 128),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX agent_context_semantic_search_account_idx ON agent_context_semantic_search (account_id);
CREATE INDEX agent_context_semantic_search_integration_idx ON agent_context_semantic_search (integration_id);

CREATE TABLE agent_context_embeddings (
    integration_id uuid NOT NULL REFERENCES outbound_integrations(id) ON DELETE CASCADE,
    model          text NOT NULL CHECK (octet_length(model) BETWEEN 1 AND 128),
    kind           text NOT NULL CHECK (kind IN ('file', 'query')),
    sha256         text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    account_id     uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    query          text NOT NULL DEFAULT '' CHECK (octet_length(query) <= 1024),
    state          text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'done', 'failed')),
    attempts       integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    claimed_until  timestamptz,
    error_code     text NOT NULL DEFAULT '' CHECK (octet_length(error_code) <= 64),
    dimensions     integer NOT NULL DEFAULT 0 CHECK (dimensions >= 0),
    lines          integer[] NOT NULL DEFAULT '{}',
    vectors        bytea NOT NULL DEFAULT ''::bytea CHECK (octet_length(vectors) <= 33554432),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    used_at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (integration_id, model, kind, sha256),
    CHECK (state <> 'done' OR query = '')
);
CREATE INDEX agent_context_embeddings_account_idx ON agent_context_embeddings (account_id);
CREATE INDEX agent_context_embeddings_pending_idx ON agent_context_embeddings (kind, attempts, updated_at) WHERE state = 'pending';
CREATE INDEX agent_context_embeddings_used_idx ON agent_context_embeddings (used_at);

-- ADR-20261218233807 amendment 15: suggested fixes.
CREATE TABLE agent_context_suggestions (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id     uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    package_id     uuid NOT NULL REFERENCES agent_context_packages(id) ON DELETE CASCADE,
    base_version   integer NOT NULL CHECK (base_version >= 1),
    integration_id uuid NOT NULL,
    model          text NOT NULL CHECK (octet_length(model) BETWEEN 1 AND 256),
    fixes_max      integer NOT NULL CHECK (fixes_max BETWEEN 1 AND 5),
    test_samples   integer NOT NULL CHECK (test_samples BETWEEN 0 AND 20),
    failures       integer NOT NULL CHECK (failures >= 0),
    questions      integer NOT NULL CHECK (questions >= 0),
    evidence       jsonb NOT NULL CHECK (octet_length(evidence::text) <= 262144),
    drafts         jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(drafts) = 'array' AND octet_length(drafts::text) <= 131072),
    state          text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'answered', 'done', 'failed')),
    error_code     text NOT NULL DEFAULT '' CHECK (octet_length(error_code) <= 64),
    claimed_until  timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now(),
    finished_at    timestamptz
);

CREATE TABLE agent_context_suggestion_fixes (
    suggestion_id uuid NOT NULL REFERENCES agent_context_suggestions(id) ON DELETE CASCADE,
    n             integer NOT NULL CHECK (n >= 1),
    proposal_id   uuid NOT NULL REFERENCES agent_context_proposals(id) ON DELETE CASCADE,
    reason        text NOT NULL DEFAULT '' CHECK (octet_length(reason) <= 1024),
    run_keys      text[] NOT NULL DEFAULT '{}',
    topics        text[] NOT NULL DEFAULT '{}',
    evaluation_id uuid REFERENCES agent_context_evaluations(id) ON DELETE SET NULL,
    test_state    text NOT NULL DEFAULT 'waiting' CHECK (test_state IN ('waiting', 'started', 'skipped')),
    test_error    text NOT NULL DEFAULT '' CHECK (octet_length(test_error) <= 64),
    PRIMARY KEY (suggestion_id, n)
);

CREATE TABLE agent_context_saved_tests (
    package_id          uuid PRIMARY KEY REFERENCES agent_context_packages(id) ON DELETE CASCADE,
    suite               jsonb NOT NULL CHECK (jsonb_typeof(suite) = 'object'),
    max_cost_millicents bigint NOT NULL CHECK (max_cost_millicents > 0),
    automatic_since     timestamptz,
    updated_at          timestamptz NOT NULL DEFAULT now()
);
