-- Compile-time projection of the tables the agent queries read. Runtime
-- schema is owned by migrations 20261029093503390, 20261029093510563,
-- 20261029093517736 and 20261029093524909 (and, for accounts,
-- platform_tenants, outbound_integrations, github_installations and the
-- ADR-076 webhook ledger, earlier migrations). This file never executes against a database.
CREATE TABLE accounts (
 id uuid NOT NULL,
 plan text NOT NULL,
 status text NOT NULL,
 abuse_hold_at timestamptz
);
CREATE TABLE orgs (
 id uuid NOT NULL,
 personal_org boolean NOT NULL,
 personal_owner_account_id uuid,
 deleted_pending boolean NOT NULL,
 plan text NOT NULL
);
CREATE TABLE api_keys (
 id uuid NOT NULL,
 account_id uuid NOT NULL,
 org_id uuid NOT NULL,
 scopes text[] NOT NULL,
 label text,
 status text NOT NULL,
 expires_at timestamptz
);
CREATE TABLE runtime_config_entries (
 config_key text NOT NULL,
 scope text NOT NULL,
 scope_id text NOT NULL,
 effective_value jsonb
);
CREATE TABLE notification_channels (
 id uuid NOT NULL,
 account_id uuid NOT NULL
);
CREATE TABLE platform_tenants (
 id uuid NOT NULL,
 account_id uuid NOT NULL,
 status text NOT NULL
);
CREATE TABLE app_webhooks (
 id uuid NOT NULL,
 account_id uuid NOT NULL,
 scope text NOT NULL DEFAULT 'app',
 enabled boolean NOT NULL DEFAULT true,
 event_filter text[] NOT NULL DEFAULT '{}'
);
CREATE TABLE app_webhook_deliveries (
 id uuid NOT NULL DEFAULT gen_random_uuid(),
 webhook_id uuid NOT NULL,
 app_id uuid,
 account_id uuid NOT NULL,
 event text NOT NULL,
 payload jsonb NOT NULL,
 source_event_id uuid
);
CREATE TABLE github_installations (
 account_id uuid NOT NULL,
 installation_id bigint NOT NULL,
 sealed_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE outbound_integrations (
 id uuid NOT NULL,
 account_id uuid NOT NULL,
 enabled boolean NOT NULL DEFAULT true,
 owner_kind text NOT NULL DEFAULT 'operator',
 ai_provider text
);
CREATE TABLE agents (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 name text NOT NULL,
 description text NOT NULL DEFAULT '',
 state text NOT NULL DEFAULT 'active',
 latest_version integer NOT NULL DEFAULT 0,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 deleted_at timestamptz
);
CREATE TABLE agent_versions (
 agent_id uuid NOT NULL,
 version integer NOT NULL,
 account_id uuid NOT NULL,
 harness_preset text,
 harness_image text,
 harness_run text[] NOT NULL DEFAULT '{}',
 harness_models jsonb NOT NULL DEFAULT '{}',
 prompt_template text NOT NULL,
 ram_mb integer,
 timeout_sec integer NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 model_integrations jsonb NOT NULL DEFAULT '{}',
 ai_budget_millicents bigint,
 deliveries jsonb NOT NULL DEFAULT '[]',
 pause_during_model_calls boolean NOT NULL DEFAULT true,
 capability_policy jsonb,
 PRIMARY KEY (agent_id, version)
);
CREATE TABLE agent_runs (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 agent_id uuid NOT NULL,
 agent_version integer NOT NULL,
 tenant_id uuid,
 trigger text NOT NULL,
 dedupe_key text,
 prompt text,
 inputs jsonb NOT NULL DEFAULT '{}',
 state text NOT NULL DEFAULT 'queued',
 ram_mb integer,
 timeout_sec integer NOT NULL,
 deadline_credit_max_sec integer NOT NULL DEFAULT 0,
 attempt integer NOT NULL DEFAULT 1,
 lease_token text,
 lease_expires_at timestamptz,
 cancel_requested_at timestamptz,
 outcome_code text,
 outcome_message text,
 queued_at timestamptz NOT NULL DEFAULT now(),
 started_at timestamptz,
 running_at timestamptz,
 finished_at timestamptz,
 updated_at timestamptz NOT NULL DEFAULT now(),
 lease_owner text,
 node_id text,
 instance_id text,
 exit_code integer,
 signal integer,
 boot_ms integer,
 ai_budget_millicents bigint,
 checkout_repository text,
 checkout_commit text,
 checkout_installation_id bigint,
 github_repository text,
 github_number bigint,
 github_installation_id bigint,
 workflow_run_id uuid,
 workflow_step text,
 workflow_event text
);
CREATE TABLE agent_run_callbacks (
 run_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 endpoint_id uuid NOT NULL,
 thread_id text NOT NULL,
 tool_call_id text NOT NULL,
 provider_call_id text,
 issued_at timestamptz NOT NULL,
 delivered_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE agent_github_subscriptions (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 endpoint_id uuid NOT NULL,
 thread_id text NOT NULL,
 tool_call_id text NOT NULL,
 repository text NOT NULL,
 event_types text[] NOT NULL,
 issued_at timestamptz NOT NULL,
 expires_at timestamptz NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE agent_run_outputs (
 run_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 result jsonb,
 files jsonb NOT NULL DEFAULT '[]',
 log_tail text NOT NULL DEFAULT '',
 log_truncated boolean NOT NULL DEFAULT false,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE agent_run_usage (
 run_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 method smallint NOT NULL,
 samples integer NOT NULL,
 expected_samples integer NOT NULL,
 measured_ms bigint NOT NULL,
 paused_ms bigint NOT NULL,
 private_mb_ms bigint NOT NULL,
 unpaused_private_mb_ms bigint NOT NULL,
 billable_mb_ms bigint NOT NULL,
 peak_private_mb bigint NOT NULL,
 cold_boot boolean NOT NULL,
 recorded_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE agent_deliveries (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 run_id uuid NOT NULL,
 ordinal smallint NOT NULL,
 destination text NOT NULL,
 idempotency_key text NOT NULL,
 installation_id bigint,
 repository text,
 number bigint,
 body text NOT NULL DEFAULT '',
 body_truncated boolean NOT NULL DEFAULT false,
 state text NOT NULL DEFAULT 'pending',
 attempts integer NOT NULL DEFAULT 0,
 next_attempt_at timestamptz NOT NULL DEFAULT now(),
 deadline_at timestamptz NOT NULL,
 lease_token text,
 lease_expires_at timestamptz,
 outcome_code text,
 outcome_message text,
 external_id text,
 external_url text,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 finished_at timestamptz,
 bucket_id uuid,
 bucket_app_id uuid,
 object_prefix text
);
CREATE TABLE object_buckets (
 id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 app_id uuid NOT NULL,
 state text NOT NULL
);
CREATE TABLE platform_mail_agent_run_observations (
 delivery_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 disposition text NOT NULL
);
CREATE TABLE workflow_runs (
 id uuid PRIMARY KEY,
 operation_id uuid,
 cancelled_at timestamptz,
 updated_at timestamptz,
 last_error text,
 app_id uuid,
 workflow_name text NOT NULL DEFAULT '',
 definition_snapshot jsonb NOT NULL DEFAULT '{}',
 finished_at timestamptz,
 resume_count integer NOT NULL DEFAULT 0,
 platform_tenant_id uuid,
 status text NOT NULL
);
CREATE TABLE workflow_steps (run_id uuid NOT NULL, step_name text NOT NULL, status text NOT NULL, output jsonb, error text, finished_at timestamptz, next_retry_at timestamptz);
CREATE TABLE workflow_event_receipts (run_id uuid, outbox_id bigint NOT NULL);
CREATE TABLE workflow_events (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 run_id uuid NOT NULL,
 event_name text NOT NULL
);
CREATE TABLE agent_callback_revocations (
 endpoint_id uuid NOT NULL,
 thread_id text NOT NULL,
 account_id uuid NOT NULL,
 revoked_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (endpoint_id, thread_id)
);
CREATE TABLE sandbox_egress_policies (
 account_id uuid PRIMARY KEY,
 allow_rules text[] NOT NULL DEFAULT '{}',
 deny_rules text[] NOT NULL DEFAULT '{}',
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE sandbox_sessions (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 tenant_id uuid,
 kind text NOT NULL DEFAULT 'ephemeral',
 preset text NOT NULL,
 ram_mb integer NOT NULL,
 network_mode text NOT NULL DEFAULT 'registries',
 state text NOT NULL DEFAULT 'queued',
 idle_timeout_sec integer NOT NULL,
 expires_at timestamptz NOT NULL,
 labels jsonb NOT NULL DEFAULT '{}',
 outcome_code text,
 outcome_message text,
 lease_owner text,
 lease_token text,
 lease_expires_at timestamptz,
 node_id text,
 placed_node_id text CHECK (placed_node_id IS NULL OR (char_length(placed_node_id) >= 1 AND char_length(placed_node_id) <= 128)),
 placed_instance_id text,
 requires_app_read boolean NOT NULL DEFAULT false,
 pinned_template_rootfs_key text,
 pinned_registry_rootfs_key text,
 pinned_template_start_cmd text,
 pinned_template_ready_cmd text,
 pinned_template_ready_timeout_s integer,
 instance_id text,
 close_requested_at timestamptz,
 last_activity_at timestamptz NOT NULL DEFAULT now(),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 closed_at timestamptz,
 workspace_snapshot_id uuid,
 template_id uuid,
 template_build_id uuid,
 template_start_cmd text,
 template_ready_cmd text,
 template_ready_timeout_s integer,
 browser_profile_id uuid,
 browser_profile_mode text,
 image_ref text,
 image_job_id uuid,
 egress_allow text[],
 egress_deny text[],
 browser boolean NOT NULL DEFAULT false,
 record boolean NOT NULL DEFAULT false,
 task_kind text,
 task_url text,
 task_max_chars integer,
 task_exit_code integer,
 task_output bytea,
 vcpu smallint,
 volume_gb integer,
 fork_capture_id uuid,
 fork_requested_at timestamptz,
 fork_local_refused_at timestamptz,
 checkpoint_requested_at timestamptz,
 checkpoint_id uuid,
 pause_requested_at timestamptz,
 resume_requested_at timestamptz,
 paused_at timestamptz,
 durability text,
 resumed_cold boolean NOT NULL DEFAULT false,
 forked_from uuid,
 resume_not_before timestamptz,
 egress_proxy_id uuid,
 max_actions integer,
 locale text,
 timezone text,
 geo_latitude double precision,
 geo_longitude double precision,
 geo_accuracy_m integer,
 device text,
 viewport_width integer,
 viewport_height integer,
 viewport_scale double precision,
 viewport_mobile boolean,
 user_agent text,
 browser_capture_bodies boolean NOT NULL DEFAULT false,
 browser_dialogs text CHECK (browser_dialogs IS NULL OR browser_dialogs IN ('accept', 'dismiss', 'leave')),
 credentials_sealed bytea CHECK (credentials_sealed IS NULL OR octet_length(credentials_sealed) BETWEEN 1 AND 262144),
 credentials_set uuid,
 credentials jsonb CHECK (credentials IS NULL OR jsonb_typeof(credentials) = 'array'),
 docker boolean NOT NULL DEFAULT false,
 created_by_key_id uuid,
 network_revision bigint NOT NULL DEFAULT 0,
 network_applied_revision bigint NOT NULL DEFAULT 0,
 network_live_update boolean NOT NULL DEFAULT false,
 network_credentials_update boolean NOT NULL DEFAULT false,
 network_live_lease text,
 CHECK (network_revision >= 0 AND network_applied_revision >= 0 AND network_applied_revision <= network_revision)
);

CREATE TABLE sandbox_session_budget_charges (
 sandbox_id uuid PRIMARY KEY,
 key_id uuid NOT NULL,
 charged_millicents bigint NOT NULL DEFAULT 0,
 updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE agent_sandbox_spend (
 key_id uuid NOT NULL,
 month date NOT NULL,
 spent_millicents bigint NOT NULL DEFAULT 0,
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (key_id, month)
);

CREATE TABLE sandbox_session_captures (
 id uuid PRIMARY KEY,
 session_id uuid NOT NULL,
 account_id uuid NOT NULL,
 node_id text NOT NULL,
 storage_key text NOT NULL,
 vmstate_storage_key text NOT NULL,
 fc_version text NOT NULL,
 mem_bytes bigint NOT NULL,
 vmstate_bytes bigint NOT NULL DEFAULT 0,
 has_backing boolean NOT NULL DEFAULT false,
 volume_backup_id uuid,
 purpose text NOT NULL DEFAULT 'pause',
 uploaded_at timestamptz,
 state text NOT NULL DEFAULT 'live',
 created_at timestamptz NOT NULL DEFAULT now(),
 consumed_at timestamptz,
 checked_at timestamptz,
 delta_base uuid,
 delta_depth smallint NOT NULL DEFAULT 0
);
CREATE TABLE sandbox_checkpoints (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 name text NOT NULL,
 source_session_id uuid NOT NULL,
 capture_id uuid,
 state text NOT NULL DEFAULT 'saving',
 outcome_code text,
 outcome_message text,
 labels jsonb NOT NULL DEFAULT '{}',
 kind text NOT NULL,
 preset text NOT NULL,
 ram_mb integer NOT NULL,
 vcpu smallint,
 network_mode text NOT NULL,
 volume_gb integer,
 browser boolean NOT NULL DEFAULT false,
 docker boolean NOT NULL DEFAULT false,
 image_ref text,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 ready_at timestamptz,
 deleted_at timestamptz
);
CREATE UNIQUE INDEX sandbox_checkpoints_name ON sandbox_checkpoints (account_id, name) WHERE deleted_at IS NULL;
CREATE TABLE sandbox_volumes (
 session_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 node_id text NOT NULL,
 size_gb integer NOT NULL,
 latest_backup_id uuid,
 node_copy_deleted_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE sandbox_volume_backups (
 id uuid PRIMARY KEY,
 session_id uuid NOT NULL,
 account_id uuid NOT NULL,
 node_id text NOT NULL,
 reason text NOT NULL,
 state text NOT NULL,
 size_bytes bigint NOT NULL DEFAULT 0,
 data_chunks integer NOT NULL DEFAULT 0,
 uploaded_bytes bigint NOT NULL DEFAULT 0,
 created_at timestamptz NOT NULL DEFAULT now(),
 deleted_at timestamptz
);

CREATE TABLE sandbox_named_volumes (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 name text NOT NULL,
 size_gb integer NOT NULL,
 node_id text,
 writer_session_id uuid,
 version_requested_at timestamptz,
 latest_version_id uuid,
 copy_from_version_id uuid,
 labels jsonb NOT NULL DEFAULT '{}',
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 deleted_at timestamptz
);
CREATE UNIQUE INDEX sandbox_named_volumes_name ON sandbox_named_volumes (account_id, name) WHERE deleted_at IS NULL;
CREATE TABLE sandbox_named_volume_versions (
 id uuid PRIMARY KEY,
 volume_id uuid NOT NULL,
 account_id uuid NOT NULL,
 session_id uuid,
 node_id text NOT NULL,
 reason text NOT NULL,
 state text NOT NULL,
 size_bytes bigint NOT NULL DEFAULT 0,
 data_chunks integer NOT NULL DEFAULT 0,
 uploaded_bytes bigint NOT NULL DEFAULT 0,
 created_at timestamptz NOT NULL DEFAULT now(),
 stored_at timestamptz,
 deleted_at timestamptz
);
CREATE TABLE sandbox_checkpoint_volumes (
 checkpoint_id uuid NOT NULL,
 volume_id uuid NOT NULL,
 account_id uuid NOT NULL,
 version_id uuid NOT NULL,
 mount_path text NOT NULL,
 position smallint NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (checkpoint_id, volume_id)
);
CREATE TABLE sandbox_session_volume_attachments (
 session_id uuid NOT NULL,
 volume_id uuid NOT NULL,
 account_id uuid NOT NULL,
 mode text NOT NULL,
 version_id uuid,
 mount_path text NOT NULL,
 position smallint NOT NULL,
 pause_version_missing_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (session_id, volume_id)
);
CREATE TABLE sandbox_storage_hours (
 account_id uuid NOT NULL,
 hour timestamptz NOT NULL,
 paused_sessions integer NOT NULL CHECK (paused_sessions >= 0),
 capture_bytes bigint NOT NULL CHECK (capture_bytes >= 0),
 volume_bytes bigint NOT NULL CHECK (volume_bytes >= 0),
 created_at timestamptz NOT NULL DEFAULT now(),
 browser_profile_bytes bigint NOT NULL DEFAULT 0 CHECK (browser_profile_bytes >= 0),
 browser_recording_bytes bigint NOT NULL DEFAULT 0 CHECK (browser_recording_bytes >= 0),
 PRIMARY KEY (account_id, hour)
);
CREATE TABLE sandbox_storage_sweeps (
 hour timestamptz PRIMARY KEY,
 swept_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE agent_sandbox_task_calls (
 sandbox_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 endpoint_id uuid NOT NULL,
 thread_id text NOT NULL,
 tool_call_id text NOT NULL,
 issued_at timestamptz NOT NULL,
 delivered_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE sandbox_actions (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 session_id uuid NOT NULL,
 account_id uuid NOT NULL,
 seq integer NOT NULL,
 kind text NOT NULL,
 args jsonb NOT NULL DEFAULT '{}'::jsonb,
 endpoint_id uuid NOT NULL,
 thread_id text NOT NULL,
 tool_call_id text NOT NULL,
 issued_at timestamptz NOT NULL,
 state text NOT NULL DEFAULT 'pending',
 exit_code integer,
 output bytea,
 created_at timestamptz NOT NULL DEFAULT now(),
 started_at timestamptz,
 finished_at timestamptz,
 delivered_at timestamptz,
 screenshot_key text,
 screenshot_bytes bigint
);
-- ADR-20261210083758 §3 (migration 20261211163609100).
CREATE TABLE sandbox_extractions (
 action_id uuid PRIMARY KEY,
 session_id uuid NOT NULL,
 account_id uuid NOT NULL,
 integration_id uuid NOT NULL,
 model text NOT NULL,
 schema jsonb NOT NULL,
 instruction text NOT NULL DEFAULT '',
 page_url text NOT NULL,
 page_title text NOT NULL DEFAULT '',
 page_text text NOT NULL,
 page_truncated boolean NOT NULL DEFAULT false,
 state text NOT NULL DEFAULT 'pending',
 claimed_at timestamptz,
 data jsonb,
 error_code text,
 error_detail text,
 ai_request_id text,
 input_tokens bigint NOT NULL DEFAULT 0,
 output_tokens bigint NOT NULL DEFAULT 0,
 calls integer NOT NULL DEFAULT 0,
 created_at timestamptz NOT NULL DEFAULT now(),
 finished_at timestamptz
);
CREATE TABLE sandbox_session_usage (
 sandbox_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 method smallint NOT NULL,
 samples integer NOT NULL,
 expected_samples integer NOT NULL,
 measured_ms bigint NOT NULL,
 paused_ms bigint NOT NULL,
 frozen_ms bigint NOT NULL,
 private_mb_ms bigint NOT NULL,
 unpaused_private_mb_ms bigint NOT NULL,
 billable_mb_ms bigint NOT NULL,
 peak_private_mb bigint NOT NULL,
 cold_boot boolean NOT NULL,
 final boolean NOT NULL DEFAULT false,
 recorded_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 lease_token text,
 base_samples integer NOT NULL DEFAULT 0,
 base_expected_samples integer NOT NULL DEFAULT 0,
 base_measured_ms bigint NOT NULL DEFAULT 0,
 base_paused_ms bigint NOT NULL DEFAULT 0,
 base_frozen_ms bigint NOT NULL DEFAULT 0,
 base_private_mb_ms bigint NOT NULL DEFAULT 0,
 base_unpaused_private_mb_ms bigint NOT NULL DEFAULT 0,
 base_billable_mb_ms bigint NOT NULL DEFAULT 0
);
CREATE TABLE sandbox_session_domains (
 sandbox_id uuid NOT NULL,
 domain text NOT NULL,
 refused text NOT NULL DEFAULT '',
 first_seen timestamptz NOT NULL,
 PRIMARY KEY (sandbox_id, refused, domain)
);
-- Shared idempotency receipts (00001_init.sql).
CREATE TABLE idempotency_keys (
    key text NOT NULL,
    account_id uuid NOT NULL,
    response_status integer NOT NULL,
    response_body bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, key)
);

CREATE TABLE sandbox_workspace_snapshots (
 id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 sandbox_id uuid NOT NULL,
 state text NOT NULL DEFAULT 'pending',
 storage_key text NOT NULL,
 reserved_bytes bigint NOT NULL,
 bytes bigint,
 sha256 text,
 expires_at timestamptz NOT NULL,
 delete_requested_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 ready_at timestamptz,
 requires_app_read boolean NOT NULL DEFAULT false,
 unpacked_bytes bigint
);
CREATE INDEX sandbox_workspace_sources_digest_idx ON sandbox_workspace_snapshots (account_id, sha256)
 WHERE sandbox_id = '00000000-0000-0000-0000-000000000000'::uuid AND delete_requested_at IS NULL;
CREATE TABLE sandbox_browser_profiles (
 requires_app_read boolean NOT NULL DEFAULT false,
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 name text NOT NULL,
 generation integer NOT NULL DEFAULT 0,
 storage_key text,
 sealed_key bytea,
 bytes bigint NOT NULL DEFAULT 0,
 sha256 text,
 writer_session_id uuid,
 delete_requested_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 last_used_at timestamptz NOT NULL DEFAULT now(),
 kind text NOT NULL DEFAULT 'browser'
);
CREATE TABLE sandbox_browser_profile_saves (
 id uuid PRIMARY KEY,
 profile_id uuid NOT NULL,
 account_id uuid NOT NULL,
 sandbox_id uuid NOT NULL,
 state text NOT NULL DEFAULT 'pending',
 storage_key text NOT NULL,
 reserved_bytes bigint NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE sandbox_browser_recordings (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 sandbox_id uuid NOT NULL UNIQUE,
 state text NOT NULL DEFAULT 'recording',
 max_bytes bigint NOT NULL,
 bytes bigint NOT NULL DEFAULT 0,
 frames integer NOT NULL DEFAULT 0,
 duration_ms bigint NOT NULL DEFAULT 0,
 truncated boolean NOT NULL DEFAULT false,
 retention_days integer NOT NULL,
 started_at timestamptz NOT NULL DEFAULT now(),
 ended_at timestamptz,
 expires_at timestamptz,
 delete_requested_at timestamptz
);
CREATE TABLE sandbox_browser_recording_segments (
 recording_id uuid NOT NULL,
 n integer NOT NULL,
 account_id uuid NOT NULL,
 state text NOT NULL DEFAULT 'pending',
 storage_key text NOT NULL UNIQUE,
 reserved_bytes bigint NOT NULL,
 bytes bigint NOT NULL DEFAULT 0,
 sha256 text,
 start_ms bigint NOT NULL,
 end_ms bigint NOT NULL,
 frames integer NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (recording_id, n)
);
CREATE TABLE sandbox_egress_proxies (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 name text NOT NULL,
 host text NOT NULL,
 port integer NOT NULL,
 scheme text NOT NULL,
 sealed_url bytea NOT NULL,
 aup_accepted_by uuid NOT NULL,
 aup_accepted_at timestamptz NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 country text,
 UNIQUE (account_id, name)
);
CREATE TABLE sandbox_browser_challenges (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 sandbox_id uuid NOT NULL,
 provider text NOT NULL,
 page_origin text NOT NULL,
 state text NOT NULL DEFAULT 'pending',
 attempts integer NOT NULL DEFAULT 0,
 available_at timestamptz NOT NULL DEFAULT now(),
 lease_until timestamptz,
 finished_at timestamptz,
 last_error text,
 created_at timestamptz NOT NULL DEFAULT now(),
 channels_notified_at timestamptz,
 channels_delivered boolean NOT NULL DEFAULT false,
 kind text NOT NULL DEFAULT 'captcha',
 reason text
);
CREATE TABLE sandbox_browser_challenge_channels (
 account_id uuid NOT NULL,
 channel_id uuid NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (account_id, channel_id)
);
CREATE TABLE sandbox_ports (
 sandbox_id uuid NOT NULL,
 account_id uuid NOT NULL,
 port integer NOT NULL,
 visibility text NOT NULL DEFAULT 'private',
 created_at timestamptz NOT NULL DEFAULT now(),
 tcp_public_port integer,
 PRIMARY KEY (sandbox_id, port)
);
CREATE TABLE jobs (
 id uuid NOT NULL,
 account_id uuid NOT NULL,
 status text NOT NULL,
 image_ref text,
 image_storage_key text,
 image_materialization_status text NOT NULL,
 image_materialization_error text
);
CREATE TABLE apps (
 id uuid NOT NULL,
 account_id uuid NOT NULL,
 org_id uuid,
 slug text NOT NULL,
 status text NOT NULL,
 sandbox_template boolean NOT NULL DEFAULT false
);
CREATE TABLE deployments (
 id uuid NOT NULL,
 app_id uuid NOT NULL,
 status text NOT NULL,
 error text,
 rootfs_key text NOT NULL DEFAULT '',
 deleted_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE layer_artifact_retention (
 storage_key text PRIMARY KEY,
 state text NOT NULL
);
CREATE TABLE sandbox_templates (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 name text NOT NULL,
 app_id uuid NOT NULL UNIQUE,
 start_cmd text,
 ready_cmd text,
 ready_timeout_s integer NOT NULL DEFAULT 60,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE (account_id, name)
);
CREATE TABLE agent_run_approvals (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 run_id uuid NOT NULL,
 account_id uuid NOT NULL,
 tool text NOT NULL,
 arguments_sha256 text NOT NULL,
 arguments_summary text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL,
 released_at timestamptz
);
CREATE TABLE agent_run_approval_decisions (
 approval_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 decision text NOT NULL,
 note text NOT NULL DEFAULT '',
 decided_by text NOT NULL DEFAULT '',
 decided_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE project_environments (
 id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 slug text NOT NULL
);

CREATE TABLE sandbox_job_secrets (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 environment_id uuid NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
 key text NOT NULL,
 ciphertext bytea NOT NULL,
 version bigint NOT NULL DEFAULT 1,
 UNIQUE (environment_id, key)
);

CREATE TABLE sandbox_job_cache_entries (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    cache_key text NOT NULL CHECK (cache_key ~ '^[0-9a-f]{64}$'),
    snapshot_id uuid NOT NULL UNIQUE REFERENCES sandbox_workspace_snapshots(id) ON DELETE CASCADE,
    last_used_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, cache_key)
);

ALTER TABLE sandbox_job_cache_entries ADD COLUMN restore_until timestamptz;

CREATE TABLE sandbox_cache_policies (
    account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    policy jsonb NOT NULL CHECK (jsonb_typeof(policy) = 'object'),
    next_check_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sandbox_cache_policies_due_idx ON sandbox_cache_policies (next_check_at, account_id);

CREATE TABLE sandbox_job_definitions (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name text NOT NULL CHECK (name ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    revision integer NOT NULL CHECK (revision > 0),
    spec jsonb NOT NULL CHECK (jsonb_typeof(spec) = 'object'),
    created_at timestamptz NOT NULL DEFAULT now(),
    protection_version uuid,
    PRIMARY KEY (account_id, name, revision)
);

CREATE TABLE sandbox_job_definition_protections (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name text NOT NULL,
    version uuid NOT NULL DEFAULT gen_random_uuid(),
    policy jsonb NOT NULL CHECK (jsonb_typeof(policy) = 'object' AND policy @> '{"require_draft":true}'),
    PRIMARY KEY (account_id, name)
);

CREATE TABLE sandbox_job_definition_publications (
    account_id uuid NOT NULL,
    name text NOT NULL,
    revision integer NOT NULL,
    method text NOT NULL CHECK (method IN ('save','promotion','rollback')),
    published_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    published_by text NOT NULL CHECK (published_by <> ''),
    protection jsonb NOT NULL CHECK (jsonb_typeof(protection) = 'object'),
    gate jsonb CHECK (gate IS NULL OR (method = 'promotion' AND jsonb_typeof(gate) = 'object' AND gate @> '{"outcome":"passed"}')),
    PRIMARY KEY (account_id, name, revision),
    FOREIGN KEY (account_id, name, revision)
        REFERENCES sandbox_job_definitions (account_id, name, revision) ON DELETE CASCADE
);

CREATE TABLE sandbox_job_definition_drafts (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name text NOT NULL CHECK (name ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    revision integer NOT NULL CHECK (revision > 1),
    spec jsonb NOT NULL CHECK (jsonb_typeof(spec) = 'object'),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, name, revision)
);

CREATE TABLE sandbox_jobs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    sandbox_id uuid NOT NULL UNIQUE REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
    idempotency_key text NOT NULL CHECK (octet_length(idempotency_key) BETWEEN 1 AND 128),
    request jsonb NOT NULL,
    progress jsonb NOT NULL DEFAULT '{}',
    state text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'ready', 'starting', 'running', 'archiving', 'saving_archive', 'closing', 'succeeded', 'failed', 'cancelled')),
    cancel_requested boolean NOT NULL DEFAULT false,
    lease_token text,
    lease_until timestamptz,
    next_at timestamptz NOT NULL DEFAULT now(),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    UNIQUE (account_id, idempotency_key),
    CHECK ((lease_token IS NULL) = (lease_until IS NULL))
);

CREATE INDEX sandbox_jobs_history_idx ON sandbox_jobs (account_id, created_at DESC, id DESC);
CREATE INDEX sandbox_jobs_runnable_idx ON sandbox_jobs (next_at, id)
    WHERE state NOT IN ('succeeded', 'failed', 'cancelled');
CREATE INDEX sandbox_jobs_expiry_idx ON sandbox_jobs (expires_at)
    WHERE state IN ('succeeded', 'failed', 'cancelled');

CREATE TABLE sandbox_workflow_stages (
    event_name text PRIMARY KEY,
    run_id uuid NOT NULL,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL,
    step_name text NOT NULL,
    generation integer NOT NULL CHECK (generation >= 0),
    definition text NOT NULL,
    revision integer NOT NULL CHECK (revision >= 0),
    previous_job_id uuid,
    next_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (run_id, generation, step_name)
);
CREATE INDEX sandbox_workflow_stages_due_idx ON sandbox_workflow_stages (next_at, event_name);

CREATE TABLE sandbox_dispatch_turns (
    account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    stage_at timestamptz,
    session_at timestamptz
);
ALTER TABLE sandbox_workflow_stages
    ADD COLUMN capacity_since timestamptz,
    ADD COLUMN capacity_rechecks integer NOT NULL DEFAULT 0,
    ADD COLUMN capacity_reason text;

CREATE TABLE sandbox_pipeline_plans (
    run_id uuid PRIMARY KEY REFERENCES workflow_runs(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    workflow_name text NOT NULL,
    plan jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sandbox_pipeline_plans_history_idx ON sandbox_pipeline_plans (account_id, app_id, workflow_name, created_at DESC);

CREATE TABLE sandbox_pipeline_dispatch (
    run_id uuid PRIMARY KEY REFERENCES sandbox_pipeline_plans(run_id) ON DELETE CASCADE,
    branch_key text NOT NULL CHECK (length(branch_key) = 64),
    event_order bigint NOT NULL,
    cancel_in_progress boolean NOT NULL,
    ready_at timestamptz NOT NULL,
    superseded_by uuid
);
CREATE INDEX sandbox_pipeline_dispatch_order_idx ON sandbox_pipeline_dispatch
    (branch_key, event_order DESC) WHERE superseded_by IS NULL;

CREATE TABLE sandbox_pipeline_retries (
    event_name text NOT NULL,
    attempt integer NOT NULL CHECK (attempt BETWEEN 1 AND 2),
    run_id uuid NOT NULL REFERENCES sandbox_pipeline_plans(run_id) ON DELETE CASCADE,
    generation integer NOT NULL CHECK (generation >= 0),
    step_name text NOT NULL,
    job_id uuid NOT NULL,
    reason text NOT NULL,
    retry_at timestamptz NOT NULL,
    usage jsonb,
    PRIMARY KEY (event_name, attempt)
);
CREATE INDEX sandbox_pipeline_retries_run_idx ON sandbox_pipeline_retries (run_id, generation, step_name);

CREATE TABLE sandbox_pipeline_reuse (
    event_name text PRIMARY KEY,
    receipt_id uuid NOT NULL DEFAULT gen_random_uuid() UNIQUE,
    run_id uuid NOT NULL REFERENCES sandbox_pipeline_plans(run_id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    step_name text NOT NULL,
    generation integer NOT NULL CHECK (generation >= 0),
    job_id uuid NOT NULL,
    mode text NOT NULL CHECK (mode IN ('executed','joined','reused')),
    fingerprint text NOT NULL CHECK (length(fingerprint) = 64),
    ttl_seconds integer NOT NULL CHECK (ttl_seconds BETWEEN 1 AND 86400),
    decision jsonb NOT NULL,
    delivered boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (run_id, generation, step_name)
);
CREATE INDEX sandbox_pipeline_reuse_lookup_idx ON sandbox_pipeline_reuse
    (account_id,app_id,fingerprint,created_at DESC) WHERE mode='executed';
CREATE INDEX sandbox_pipeline_reuse_followers_idx ON sandbox_pipeline_reuse
    (account_id,job_id) WHERE mode='joined' AND NOT delivered;

CREATE TABLE sandbox_pipeline_attempts (
    run_id uuid NOT NULL REFERENCES sandbox_pipeline_plans(run_id) ON DELETE CASCADE,
    generation integer NOT NULL CHECK (generation >= 0),
    step_name text NOT NULL,
    job_id uuid NOT NULL UNIQUE,
    usage jsonb,
    PRIMARY KEY (run_id, generation, step_name)
);

ALTER TABLE sandbox_pipeline_plans ADD COLUMN last_admitted_on date;
ALTER TABLE sandbox_pipeline_attempts ADD COLUMN admitted_on date,
    ADD COLUMN reserved_mb_ms bigint;

-- Totals survive individual run deletion. Only the admission UTC day is
-- live. Grouping by workflow keeps application reads independent of run count.
CREATE TABLE sandbox_pipeline_daily_usage (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    usage_day date NOT NULL,
    workflow_name text NOT NULL,
    runs bigint NOT NULL CHECK (runs >= 0),
    reserved_mb_ms bigint NOT NULL CHECK (reserved_mb_ms >= 0),
    used_mb_ms bigint NOT NULL DEFAULT 0 CHECK (used_mb_ms >= 0),
    PRIMARY KEY (account_id, app_id, usage_day, workflow_name)
);
CREATE INDEX sandbox_pipeline_daily_usage_day_idx ON sandbox_pipeline_daily_usage (usage_day);

CREATE TABLE sandbox_pipeline_app_policies (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    policy jsonb NOT NULL,
    PRIMARY KEY (account_id, app_id)
);

CREATE TABLE sandbox_job_waiters (
    job_id uuid PRIMARY KEY REFERENCES sandbox_jobs(id) ON DELETE CASCADE,
    sandbox_id uuid NOT NULL UNIQUE REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    group_name text NOT NULL,
    ticket bigint GENERATED ALWAYS AS IDENTITY,
    deadline timestamptz NOT NULL,
    UNIQUE (account_id, group_name, ticket)
);
CREATE INDEX sandbox_job_waiters_deadline_idx ON sandbox_job_waiters (deadline);

CREATE TABLE sandbox_cli_apps (
 sandbox_id uuid PRIMARY KEY,
 app_id uuid NOT NULL,
 issuer_key_id uuid,
 issued_by_account_session boolean NOT NULL DEFAULT false
);
