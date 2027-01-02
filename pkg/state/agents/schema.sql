-- Compile-time projection of the tables the agent queries read. Runtime
-- schema is owned by migrations 20261029093503390, 20261029093510563,
-- 20261029093517736 and 20261029093524909 (and, for accounts,
-- platform_tenants, outbound_integrations, github_installations and the
-- ADR-076 webhook ledger, earlier migrations). This file never executes against a database.
CREATE TABLE accounts (
 id uuid NOT NULL,
 email text NOT NULL,
 plan text NOT NULL,
 status text NOT NULL,
 suspended_reason text,
 abuse_hold_at timestamptz,
 abuse_hold_reason text,
 overage_cap_cents bigint
);
CREATE TABLE account_spend_cap_holds (
 account_id uuid NOT NULL PRIMARY KEY,
 month date NOT NULL,
 cap_cents bigint NOT NULL,
 observed_cents bigint NOT NULL,
 reached_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE account_abuse_strikes (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 account_id uuid NOT NULL,
 reason text NOT NULL,
 app_id uuid,
 struck_at timestamptz NOT NULL
);
CREATE TABLE orgs (
 id uuid NOT NULL,
 personal_org boolean NOT NULL,
 personal_owner_account_id uuid,
 deleted_pending boolean NOT NULL,
 plan text NOT NULL,
 slug text NOT NULL,
 status text NOT NULL,
 suspended_reason text,
 abuse_hold_at timestamptz,
 abuse_hold_reason text,
 overage_cap_cents bigint,
 updated_at timestamptz NOT NULL
);
CREATE TABLE org_memberships (
 org_id uuid NOT NULL,
 account_id uuid NOT NULL,
 role text NOT NULL,
 removed_at timestamptz
);
CREATE TABLE api_consumers (
 id uuid NOT NULL DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 app_id uuid NOT NULL,
 external_ref text NOT NULL,
 name text NOT NULL,
 status text NOT NULL DEFAULT 'active',
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 revoked_at timestamptz,
 environment_id uuid
);
CREATE UNIQUE INDEX api_consumers_app_environment_external_ref_uniq
 ON api_consumers (app_id, (COALESCE(environment_id, '00000000-0000-0000-0000-000000000000'::uuid)), external_ref);
CREATE TABLE api_keys (
 id uuid NOT NULL,
 account_id uuid NOT NULL,
 org_id uuid NOT NULL,
 scopes text[] NOT NULL,
 label text,
 status text NOT NULL,
 expires_at timestamptz,
 runs_principal_id uuid NOT NULL DEFAULT gen_random_uuid()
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
 status text NOT NULL,
 name text NOT NULL,
 external_ref text NOT NULL,
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE app_webhooks (
 id uuid NOT NULL,
 account_id uuid NOT NULL,
 scope text NOT NULL DEFAULT 'app',
 enabled boolean NOT NULL DEFAULT true,
 event_filter text[] NOT NULL DEFAULT '{}',
 platform_tenant_id uuid
);
CREATE TABLE app_webhook_deliveries (
 id uuid NOT NULL DEFAULT gen_random_uuid(),
 webhook_id uuid NOT NULL,
 app_id uuid,
 account_id uuid NOT NULL,
 event text NOT NULL,
 payload jsonb NOT NULL,
 source_event_id uuid,
 status text NOT NULL DEFAULT 'pending'
);

-- Dead webhook deliveries leave a copy here (faas_capture_app_webhook_dead_letter_event).
CREATE TABLE dead_letter_events (
    source text NOT NULL,
    source_id uuid NOT NULL,
    event_payload jsonb NOT NULL
);
CREATE TABLE github_installations (
 account_id uuid NOT NULL,
 installation_id bigint NOT NULL,
 sealed_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE outbound_integration_credentials (
 integration_id uuid NOT NULL,
 account_id uuid NOT NULL,
 updated_at timestamptz NOT NULL
);
CREATE TABLE outbound_integrations (
 updated_at timestamptz NOT NULL,
 name text NOT NULL,
 origin text NOT NULL,
 provider_auth_mode text NOT NULL,
 credential_source text NOT NULL,
 allowed_methods text[] NOT NULL,
 allowed_path_prefixes text[] NOT NULL,
 daily_request_limit bigint,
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
 deleted_at timestamptz,
 app_id uuid,
 adopted_version integer,
 adopted_at timestamptz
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
 record_content boolean NOT NULL DEFAULT false,
 keep_workspace boolean NOT NULL DEFAULT false,
 memory jsonb,
 checkpoints boolean NOT NULL DEFAULT false,
 loop_limit integer,
 scoring jsonb,
 spec_digest text,
 triggers jsonb NOT NULL DEFAULT '[]',
 tests jsonb NOT NULL DEFAULT '[]',
 fanout jsonb,
 result_schema jsonb,
 rollout jsonb,
 offer json,
 outcome_checks jsonb,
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
 workflow_event text,
 workflow_wait_until timestamptz,
 input_untrusted boolean NOT NULL DEFAULT false,
 source_sha256 text,
 source_bytes bigint,
 requested_ai_budget_millicents bigint,
 version_fixed boolean NOT NULL DEFAULT false,
 outcome_checks_skip text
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
CREATE TABLE agent_run_issues (
 run_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 app_id uuid,
 issue_id uuid,
 deployment_id uuid,
 created_at timestamptz NOT NULL DEFAULT now(),
 kind text NOT NULL DEFAULT 'explanation',
 explanation_run_id uuid,
 pull_request_number bigint,
 pull_request_url text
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
-- ADR-20261214155209 amendment 3: apid's cursor over agent_run_usage; a run
-- is metered once, under the sandbox_running_billing_mode then in effect.
CREATE TABLE agent_run_billing (
 run_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 mode text NOT NULL CHECK (mode IN ('off', 'shadow', 'live')),
 metered_mb_ms bigint NOT NULL CHECK (metered_mb_ms >= 0),
 billed_mb_ms bigint NOT NULL CHECK (billed_mb_ms >= 0 AND billed_mb_ms <= metered_mb_ms),
 metered_at timestamptz NOT NULL DEFAULT now()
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
CREATE TABLE agent_run_outcome_checks (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 run_id uuid NOT NULL,
 ordinal smallint NOT NULL,
 name text NOT NULL,
 kind text NOT NULL,
 advisory boolean NOT NULL DEFAULT false,
 app_id uuid,
 target text NOT NULL DEFAULT '',
 params jsonb,
 state text NOT NULL,
 attempts integer NOT NULL DEFAULT 0,
 next_attempt_at timestamptz NOT NULL DEFAULT now(),
 deadline_at timestamptz NOT NULL,
 give_up_at timestamptz NOT NULL,
 lease_token text,
 lease_expires_at timestamptz,
 code text,
 message text,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 finished_at timestamptz
);
CREATE TABLE object_buckets (
 id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 app_id uuid NOT NULL,
 name text NOT NULL,
 scope text NOT NULL,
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
 updated_at timestamptz NOT NULL,
 last_error text,
 app_id uuid NOT NULL,
 workflow_name text NOT NULL DEFAULT '',
 definition_snapshot jsonb NOT NULL DEFAULT '{}',
 scheduled_for timestamptz NOT NULL,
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
 event_name text NOT NULL,
 payload jsonb NOT NULL DEFAULT '{}',
 received_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE agent_callback_revocations (
 endpoint_id uuid NOT NULL,
 thread_id text NOT NULL,
 account_id uuid NOT NULL,
 revoked_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (endpoint_id, thread_id)
);
CREATE TABLE sandbox_preview_policies (
 account_id uuid PRIMARY KEY,
 allowed_ips text[] NOT NULL DEFAULT '{}',
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE sandbox_preview_domains (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 domain text NOT NULL,
 challenge_token text NOT NULL,
 verified_at timestamptz,
 missing_since timestamptz,
 routing_ok boolean NOT NULL DEFAULT false,
 delegation_ok boolean NOT NULL DEFAULT false,
 checked_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE (account_id, domain)
);
CREATE UNIQUE INDEX sandbox_preview_domains_verified ON sandbox_preview_domains (domain) WHERE verified_at IS NOT NULL;
CREATE TABLE sandbox_preview_certificates (
 domain_id uuid PRIMARY KEY REFERENCES sandbox_preview_domains(id) ON DELETE CASCADE,
 ca text NOT NULL,
 failures integer NOT NULL DEFAULT 0,
 last_error text NOT NULL DEFAULT '',
 attempted_at timestamptz NOT NULL DEFAULT now(),
 next_attempt_at timestamptz,
 sha256 text,
 chain_pem text,
 key_sealed bytea,
 key_kid text,
 not_before timestamptz,
 not_after timestamptz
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
 identity_name text,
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
 egress_report_allow text[],
 egress_report_deny text[],
 network_policy_id uuid,
 network_policy_revision bigint NOT NULL DEFAULT 0,
 own_egress_allow text[],
 own_egress_deny text[],
 own_egress_report boolean NOT NULL DEFAULT false,
 browser boolean NOT NULL DEFAULT false,
 record boolean NOT NULL DEFAULT false,
 record_recipient text,
 record_key_sealed bytea,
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
 checkpoint_disk_only boolean NOT NULL DEFAULT false,
 checkpoint_disk_only_booted boolean NOT NULL DEFAULT false,
 pause_requested_at timestamptz,
 pause_disk_only boolean NOT NULL DEFAULT false,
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
 browser_payment_frames boolean NOT NULL DEFAULT false,
 browser_signed_requests boolean NOT NULL DEFAULT false,
 browser_dialogs text CHECK (browser_dialogs IS NULL OR browser_dialogs IN ('accept', 'dismiss', 'leave')),
 browser_request_rules jsonb,
 browser_request_rules_revision bigint NOT NULL DEFAULT 0,
 browser_request_rules_applied bigint NOT NULL DEFAULT 0,
 credentials_sealed bytea CHECK (credentials_sealed IS NULL OR octet_length(credentials_sealed) BETWEEN 1 AND 262144),
 credentials_set uuid,
 credentials jsonb CHECK (credentials IS NULL OR jsonb_typeof(credentials) = 'array'),
 docker boolean NOT NULL DEFAULT false,
 created_by_key_id uuid,
 created_by_run_token_id uuid,
 network_revision bigint NOT NULL DEFAULT 0,
 network_applied_revision bigint NOT NULL DEFAULT 0,
 network_live_update boolean NOT NULL DEFAULT false,
 network_credentials_update boolean NOT NULL DEFAULT false,
 network_live_lease text,
 network_ipv6 boolean NOT NULL DEFAULT false,
 static_egress text CHECK (static_egress IS NULL OR static_egress IN ('shared', 'dedicated')),
 -- The admitted run time; agentd counts it from the claim that starts the
 -- session (ADR-20261027090013 amendment 2026-12-24). NULL keeps expires_at as admitted.
 lifetime_sec integer,
 -- Unique among the account's open sessions (ADR-20261224200000).
 name text,
 expiring_at timestamptz,
 expiring_reason text,
 -- How long a persistent session stays paused before it ends; NULL is the
 -- plan's (ADR-20261227171500).
 paused_retention_sec bigint,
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
 delta_depth smallint NOT NULL DEFAULT 0,
 disk_only boolean NOT NULL DEFAULT false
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
 deleted_at timestamptz,
 tool_version_id uuid
);
CREATE UNIQUE INDEX sandbox_checkpoints_name ON sandbox_checkpoints (account_id, name) WHERE deleted_at IS NULL;
CREATE TABLE sandbox_tools (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 name text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 deleted_at timestamptz,
 spend_cap_millicents bigint
);
CREATE UNIQUE INDEX sandbox_tools_name ON sandbox_tools (account_id, name) WHERE deleted_at IS NULL;
CREATE TABLE sandbox_tool_versions (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 tool_id uuid NOT NULL,
 account_id uuid NOT NULL,
 n integer NOT NULL,
 state text NOT NULL DEFAULT 'publishing',
 step text NOT NULL DEFAULT 'source_checkpoint',
 source_session_id uuid NOT NULL,
 command text[] NOT NULL,
 description text NOT NULL,
 input_schema jsonb NOT NULL,
 output_schema jsonb,
 examples jsonb NOT NULL,
 timeout_sec integer NOT NULL,
 price_millicents bigint NOT NULL,
 progress jsonb NOT NULL DEFAULT '{}',
 error_code text,
 error_message text,
 lease_token text,
 lease_until timestamptz,
 next_at timestamptz NOT NULL DEFAULT now(),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 ready_at timestamptz,
 deleted_at timestamptz
);
CREATE UNIQUE INDEX sandbox_tool_versions_n ON sandbox_tool_versions (tool_id, n);
CREATE TABLE sandbox_tool_calls (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 tool_id uuid NOT NULL,
 version_id uuid NOT NULL,
 caller_account_id uuid NOT NULL,
 grant_id uuid,
 price_millicents bigint NOT NULL,
 idempotency_key text,
 state text NOT NULL DEFAULT 'queued',
 input jsonb NOT NULL,
 progress jsonb NOT NULL DEFAULT '{}',
 output jsonb,
 files jsonb,
 exit_code integer,
 stderr_tail text,
 error_code text,
 error_message text,
 lease_token text,
 lease_until timestamptz,
 next_at timestamptz NOT NULL DEFAULT now(),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 started_at timestamptz,
 finished_at timestamptz,
 session_id uuid,
 reserved_mb_ms bigint NOT NULL DEFAULT 0,
 settled_at timestamptz
);
CREATE UNIQUE INDEX sandbox_tool_calls_idempotency ON sandbox_tool_calls (caller_account_id, idempotency_key)
 WHERE idempotency_key IS NOT NULL;
CREATE TABLE sandbox_tool_grants (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 tool_id uuid NOT NULL,
 account_id uuid NOT NULL,
 grantee_kind text NOT NULL,
 grantee_id uuid NOT NULL,
 grantee_label text NOT NULL,
 min_version integer NOT NULL DEFAULT 1,
 max_version integer,
 calls_per_day integer NOT NULL,
 price_millicents bigint,
 expires_at timestamptz NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 revoked_at timestamptz
);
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
 writer_job_run_id uuid,
 version_requested_at timestamptz,
 latest_version_id uuid,
 copy_from_version_id uuid,
 unsaved_writes boolean NOT NULL DEFAULT false,
 private_session_id uuid,
 fork_of_volume_id uuid,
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
 job_run_id uuid,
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
 older_version_accepted_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (session_id, volume_id)
);
CREATE TABLE app_volume_attachments (
 app_id uuid NOT NULL,
 volume_id uuid NOT NULL,
 account_id uuid NOT NULL,
 version_id uuid,
 mount_path text NOT NULL,
 position smallint NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (app_id, volume_id)
);
CREATE TABLE deployment_volume_attachments (
 deployment_id uuid NOT NULL,
 volume_id uuid NOT NULL,
 account_id uuid NOT NULL,
 version_id uuid NOT NULL,
 mount_path text NOT NULL,
 position smallint NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (deployment_id, volume_id)
);
CREATE TABLE job_volume_attachments (
 job_id uuid NOT NULL,
 volume_id uuid NOT NULL,
 account_id uuid NOT NULL,
 mode text NOT NULL,
 version_id uuid,
 mount_path text NOT NULL,
 position smallint NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (job_id, volume_id)
);
CREATE TABLE job_run_volume_attachments (
 run_id uuid NOT NULL,
 volume_id uuid NOT NULL,
 account_id uuid NOT NULL,
 mode text NOT NULL,
 version_id uuid,
 mount_path text NOT NULL,
 position smallint NOT NULL,
 publishing_instance_id uuid,
 output_manifest jsonb,
 published_version_id uuid,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (run_id, volume_id)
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
CREATE TABLE sandbox_storage_billing_progress (
 provider text NOT NULL,
 account_id uuid NOT NULL,
 period_start timestamptz NOT NULL,
 mode text NOT NULL,
 delivered_millicents bigint NOT NULL,
 pending_millicents bigint NOT NULL,
 pending_fixed boolean NOT NULL,
 closed_at timestamptz,
 version bigint NOT NULL,
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (provider, account_id, period_start, mode)
);
CREATE TABLE sandbox_storage_billing_periods (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 period_start timestamptz NOT NULL,
 period_end timestamptz NOT NULL,
 stored_byte_hours bigint NOT NULL,
 included_byte_hours bigint NOT NULL,
 millicents_per_gib_month bigint NOT NULL,
 storage_millicents bigint NOT NULL,
 finalized_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE (account_id, period_start)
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
CREATE TABLE agent_run_sandbox_task_calls (
 sandbox_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 run_id uuid NOT NULL,
 call_id text NOT NULL,
 tool text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE agent_run_sandbox_sessions (
 sandbox_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 run_id uuid NOT NULL,
 call_id text NOT NULL,
 tool text NOT NULL,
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
-- ADR-20261215080439 §1–§7 (migration 20261216191258100).
CREATE TABLE sandbox_desktop_runs (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 session_id uuid NOT NULL,
 account_id uuid NOT NULL,
 idempotency_key text NOT NULL,
 goal text NOT NULL,
 integration_id uuid NOT NULL,
 model text NOT NULL,
 schema jsonb,
 max_steps integer NOT NULL,
 typed_credentials jsonb NOT NULL DEFAULT '[]'::jsonb,
 steps integer NOT NULL DEFAULT 0,
 state text NOT NULL DEFAULT 'queued',
 claimed_at timestamptz,
 help_reason text,
 help_asked_at timestamptz,
 answer text,
 data jsonb,
 error_code text,
 error_detail text,
 calls integer NOT NULL DEFAULT 0,
 input_tokens bigint NOT NULL DEFAULT 0,
 output_tokens bigint NOT NULL DEFAULT 0,
 cache_read_tokens bigint NOT NULL DEFAULT 0,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 finished_at timestamptz,
 view text,
 confirm text,
 start_url text,
 closes_session boolean NOT NULL DEFAULT false,
 recipe text,
 recipe_revision integer,
 replay jsonb,
 skip_answer boolean NOT NULL DEFAULT false,
 replay_stop_step integer,
 replay_stop_reason text,
 files_mode text,
 ending jsonb,
 files jsonb,
 files_left_out integer NOT NULL DEFAULT 0,
 files_error text,
 files_deleted_at timestamptz,
 input_files jsonb,
 goal_reached boolean,
 goal_problem text,
 CONSTRAINT sandbox_desktop_runs_idempotency_key UNIQUE (session_id, idempotency_key)
);
CREATE TABLE sandbox_browser_recipes (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 name text NOT NULL,
 revision integer NOT NULL DEFAULT 1,
 goal text NOT NULL,
 start_url text NOT NULL DEFAULT '',
 integration_id uuid NOT NULL,
 model text NOT NULL,
 schema jsonb,
 confirm text NOT NULL,
 inputs jsonb NOT NULL DEFAULT '[]'::jsonb,
 steps jsonb NOT NULL,
 source_run_id uuid NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 CONSTRAINT sandbox_browser_recipes_name_key UNIQUE (account_id, name)
);
CREATE TABLE sandbox_browser_run_schedules (
 account_id uuid NOT NULL,
 name text NOT NULL,
 cron text NOT NULL,
 timezone text NOT NULL,
 paused boolean NOT NULL DEFAULT false,
 request jsonb NOT NULL,
 key_account_id uuid,
 key_id uuid,
 next_at timestamptz,
 try_at timestamptz,
 last_error text NOT NULL DEFAULT '',
 kind text NOT NULL DEFAULT 'browser',
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (account_id, name)
);
CREATE TABLE sandbox_browser_run_batches (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 schedule text NOT NULL DEFAULT '',
 request jsonb NOT NULL,
 key_account_id uuid,
 key_id uuid,
 next_at timestamptz DEFAULT now(),
 kind text NOT NULL DEFAULT 'browser',
 created_at timestamptz NOT NULL DEFAULT now(),
 cancelled_at timestamptz
);
CREATE TABLE sandbox_browser_run_batch_items (
 batch_id uuid NOT NULL,
 n integer NOT NULL,
 inputs jsonb NOT NULL DEFAULT '{}'::jsonb,
 state text NOT NULL DEFAULT 'waiting',
 session_id uuid,
 run_id uuid,
 error_code text NOT NULL DEFAULT '',
 error_detail text NOT NULL DEFAULT '',
 PRIMARY KEY (batch_id, n)
);
CREATE TABLE sandbox_desktop_run_steps (
 run_id uuid NOT NULL,
 n integer NOT NULL,
 content jsonb NOT NULL,
 results jsonb,
 note text NOT NULL DEFAULT '',
 ai_request_id text,
 input_tokens bigint NOT NULL DEFAULT 0,
 output_tokens bigint NOT NULL DEFAULT 0,
 created_at timestamptz NOT NULL DEFAULT now(),
 acted_at timestamptz,
 PRIMARY KEY (run_id, n)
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
 unpacked_bytes bigint,
 app_read_tenant_id uuid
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
 expiry_notice_at timestamptz, expiry_mail_after timestamptz, expiry_mailed_at timestamptz,
 kind text NOT NULL DEFAULT 'browser',
 app_read_tenant_id uuid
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
 sealed boolean NOT NULL DEFAULT false,
 PRIMARY KEY (recording_id, n)
);
CREATE TABLE sandbox_network_policies (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 name text NOT NULL,
 allow_rules text[] NOT NULL DEFAULT '{}',
 deny_rules text[] NOT NULL DEFAULT '{}',
 enforcement text NOT NULL DEFAULT 'enforce',
 revision bigint NOT NULL DEFAULT 1,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE (account_id, name)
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
 allowed_ips text[] NOT NULL DEFAULT '{}',
 PRIMARY KEY (sandbox_id, port)
);
CREATE TABLE sandbox_preview_names (
 domain_id uuid NOT NULL,
 label text NOT NULL,
 account_id uuid NOT NULL,
 sandbox_id uuid NOT NULL,
 port integer NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (domain_id, label),
 UNIQUE (sandbox_id, port)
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
CREATE TABLE job_runs (
 id uuid NOT NULL,
 job_id uuid NOT NULL,
 account_id uuid NOT NULL,
 tasks integer NOT NULL,
 aggregate_status text NOT NULL
);
CREATE TABLE job_tasks (
 run_id uuid NOT NULL,
 task_index integer NOT NULL,
 status text NOT NULL,
 instance_id uuid,
 lease_token text,
 lease_expires_at timestamptz
);
CREATE TABLE apps (
 id uuid NOT NULL,
 account_id uuid NOT NULL,
 org_id uuid,
 project_id uuid,
 preview_of_slug text,
 slug text NOT NULL,
 status text NOT NULL,
 sandbox_template boolean NOT NULL DEFAULT false,
 service_address_index integer,
 deleted_at timestamptz
);
CREATE TABLE deployments (
 id uuid NOT NULL,
 app_id uuid NOT NULL,
 status text NOT NULL,
 scope text NOT NULL DEFAULT '',
 traffic_percent integer NOT NULL DEFAULT 100,
 error text,
 rootfs_key text NOT NULL DEFAULT '',
 serving_ended_at timestamptz,
 deleted_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 agents jsonb,
 agent_teams jsonb
);
CREATE FUNCTION app_released_deployment(p_app uuid, p_scope text) RETURNS uuid LANGUAGE sql AS $$ SELECT NULL::uuid $$;
CREATE FUNCTION app_released_agents(p_app uuid, p_scope text) RETURNS jsonb LANGUAGE sql AS $$ SELECT '{}'::jsonb $$;
CREATE TABLE inbound_webhook_endpoints (
 id uuid NOT NULL,
 app_id uuid NOT NULL,
 account_id uuid NOT NULL,
 name text NOT NULL,
 provider text NOT NULL
);
CREATE TABLE workflow_webhook_bindings (
 endpoint_id uuid NOT NULL,
 workflow_name text NOT NULL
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
CREATE TABLE agent_run_capability_summaries (
 run_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 tool_calls integer NOT NULL DEFAULT 0,
 refused_calls integer NOT NULL DEFAULT 0,
 first_call_at timestamptz NOT NULL DEFAULT now(),
 last_call_at timestamptz NOT NULL DEFAULT now(),
 tainted_at timestamptz,
 taint_source text
);
CREATE TABLE agent_run_caller_calls (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    run_id      uuid NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,
    account_id  uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    tool        text NOT NULL CHECK (char_length(tool) BETWEEN 1 AND 64),
    arguments   text NOT NULL CHECK (octet_length(arguments) <= 65536),
    tainted     boolean NOT NULL DEFAULT false,
    answered    boolean NOT NULL DEFAULT false,
    created_at  timestamptz NOT NULL DEFAULT now(),
    expires_at  timestamptz NOT NULL,
    closed_at   timestamptz,
    CHECK (expires_at > created_at),
    CHECK (NOT answered OR closed_at IS NOT NULL)
);

CREATE TABLE agent_run_caller_answers (
    call_id      uuid PRIMARY KEY REFERENCES agent_run_caller_calls(id) ON DELETE CASCADE,
    account_id   uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    content      text NOT NULL CHECK (octet_length(content) <= 262144),
    is_error     boolean NOT NULL DEFAULT false,
    answered_at  timestamptz NOT NULL DEFAULT now()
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
 released_at timestamptz,
 reason text NOT NULL DEFAULT 'policy',
 detail text NOT NULL DEFAULT ''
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

CREATE TABLE sandbox_job_pull_request_triggers (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name text NOT NULL,
    repository text NOT NULL CHECK (repository <> ''),
    repository_id bigint NOT NULL CHECK (repository_id > 0),
    installation_id bigint NOT NULL CHECK (installation_id > 0),
    base_branches text[] NOT NULL DEFAULT '{}' CHECK (cardinality(base_branches) <= 16),
    push_branches text[] NOT NULL DEFAULT '{}' CHECK (cardinality(push_branches) <= 16),
    skip_pull_requests boolean NOT NULL DEFAULT false,
    schedule_cron text NOT NULL DEFAULT '',
    schedule_timezone text NOT NULL DEFAULT '',
    schedule_branch text NOT NULL DEFAULT '',
    schedule_next_at timestamptz,
    schedule_try_at timestamptz,
    schedule_error text NOT NULL DEFAULT '',
    matrix jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(matrix) = 'object'),
    workflow text NOT NULL DEFAULT '',
    changes jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(changes) = 'object'),
    merge_result boolean NOT NULL DEFAULT false,
    skip_failure_email boolean NOT NULL DEFAULT false,
    allow_secrets boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, name)
);

-- Whether a trigger's push branch or schedule passes, and the email about it.
CREATE TABLE sandbox_job_branch_health (
    account_id uuid NOT NULL,
    name text NOT NULL,
    repository_id bigint NOT NULL CHECK (repository_id > 0),
    event text NOT NULL CHECK (event IN ('push','schedule')),
    branch text NOT NULL CHECK (branch <> ''),
    head_sha text NOT NULL,
    state text NOT NULL CHECK (state IN ('failing','passing')),
    changed_at timestamptz NOT NULL DEFAULT now(),
    notice text NOT NULL CHECK (notice IN ('none','pending','sent','skipped','failed')),
    due_at timestamptz NOT NULL DEFAULT now(),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    subject text NOT NULL DEFAULT '',
    body text NOT NULL DEFAULT '',
    failing_notice_at timestamptz,
    PRIMARY KEY (account_id, name, repository_id, event, branch),
    FOREIGN KEY (account_id, name) REFERENCES sandbox_job_pull_request_triggers(account_id, name) ON DELETE CASCADE
);
CREATE INDEX sandbox_job_branch_health_due_idx ON sandbox_job_branch_health (due_at) WHERE notice = 'pending';

CREATE TABLE sandbox_job_pull_request_runs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name text NOT NULL,
    repository text NOT NULL CHECK (repository <> ''),
    repository_id bigint NOT NULL CHECK (repository_id > 0),
    installation_id bigint NOT NULL CHECK (installation_id > 0),
    pull_number bigint NOT NULL,
    event text NOT NULL DEFAULT 'pull_request' CHECK (event IN ('pull_request','push','schedule')),
    branch text NOT NULL DEFAULT '',
    head_sha text NOT NULL CHECK (head_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
    matrix text NOT NULL DEFAULT '',
    workflow text NOT NULL DEFAULT '',
    workflow_run_id uuid,
    forced boolean NOT NULL DEFAULT false,
    state text NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting','running','done')),
    result text CHECK (result IN ('success','failure','timed_out','cancelled','action_required')),
    reason text NOT NULL DEFAULT '',
    stop_reason text NOT NULL DEFAULT '' CHECK (stop_reason IN ('','superseded','pull_request_closed')),
    recheck boolean NOT NULL DEFAULT true,
    generation integer NOT NULL DEFAULT 0 CHECK (generation >= 0),
    infrastructure_retry integer NOT NULL DEFAULT 0 CHECK (infrastructure_retry >= 0),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    revision integer,
    job_id uuid,
    claim uuid,
    next_at timestamptz NOT NULL DEFAULT now(),
    recorded_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (account_id, name, repository_id, event, pull_number, branch, head_sha, matrix),
    CHECK (CASE WHEN event = 'pull_request' THEN pull_number > 0 AND branch = '' ELSE pull_number = 0 AND branch <> '' END),
    CHECK ((state = 'done') = (result IS NOT NULL)),
    CONSTRAINT sandbox_job_pull_request_runs_started_check CHECK (state <> 'running' OR job_id IS NOT NULL OR workflow_run_id IS NOT NULL)
);
CREATE INDEX sandbox_job_pull_request_runs_due_idx ON sandbox_job_pull_request_runs (next_at, id) WHERE state <> 'done';
CREATE INDEX sandbox_job_pull_request_runs_done_idx ON sandbox_job_pull_request_runs (updated_at) WHERE state = 'done';
-- githubd's delivery of a run's GitHub Check.
CREATE TABLE sandbox_job_pull_request_checks (
    run_id uuid PRIMARY KEY REFERENCES sandbox_job_pull_request_runs(id) ON DELETE CASCADE,
    check_id bigint CHECK (check_id > 0),
    number integer NOT NULL DEFAULT 1 CHECK (number > 0),
    completed boolean NOT NULL DEFAULT false,
    settled boolean NOT NULL DEFAULT false,
    seen text NOT NULL DEFAULT '',
    delivered text NOT NULL DEFAULT '',
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    claim uuid,
    next_at timestamptz NOT NULL DEFAULT now(),
    CHECK (NOT completed OR check_id IS NOT NULL)
);
CREATE INDEX sandbox_job_pull_request_checks_open_idx ON sandbox_job_pull_request_checks (run_id) WHERE NOT settled;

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

CREATE TABLE sandbox_private_apps (
 sandbox_id uuid NOT NULL,
 app_id uuid NOT NULL,
 environment text NOT NULL,
 issuer_key_id uuid,
 issued_by_account_session boolean NOT NULL DEFAULT false,
 PRIMARY KEY (sandbox_id, app_id, environment)
);

CREATE TABLE sandbox_private_callers (
 sandbox_id uuid NOT NULL,
 app_id uuid NOT NULL,
 environment text NOT NULL,
 address_index integer NOT NULL,
 issuer_key_id uuid,
 issued_by_account_session boolean NOT NULL DEFAULT false,
 PRIMARY KEY (sandbox_id, app_id, environment)
);
CREATE UNIQUE INDEX sandbox_private_callers_address_uniq ON sandbox_private_callers (app_id, address_index);

CREATE TABLE sandbox_private_caller_cursors (
 app_id uuid PRIMARY KEY,
 last_index integer NOT NULL
);

CREATE TABLE sandbox_private_members (
 sandbox_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 group_name text NOT NULL,
 name text NOT NULL
);

CREATE TABLE sandbox_connectors (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 name text NOT NULL,
 token_sha256 bytea NOT NULL UNIQUE,
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE (account_id, name)
);

CREATE TABLE sandbox_private_services (
 sandbox_id uuid NOT NULL,
 connector_id uuid NOT NULL,
 service text NOT NULL,
 issuer_key_id uuid,
 issued_by_account_session boolean NOT NULL DEFAULT false,
 PRIMARY KEY (sandbox_id, connector_id, service)
);

CREATE TABLE sandbox_mcp_grants (
 sandbox_id uuid PRIMARY KEY,
 servers jsonb NOT NULL,
 calls_per_day integer NOT NULL DEFAULT 0,
 issuer_key_id uuid,
 issued_by_account_session boolean NOT NULL DEFAULT false,
 calls_day date NOT NULL DEFAULT CURRENT_DATE,
 calls_count integer NOT NULL DEFAULT 0,
 refused_calls bigint NOT NULL DEFAULT 0
);

CREATE TABLE sandbox_connector_dials (
 ticket_sha256 bytea PRIMARY KEY,
 connector_id uuid NOT NULL,
 sandbox_id uuid,
 service text NOT NULL,
 expires_at timestamptz NOT NULL,
 agent_run_id uuid
);

CREATE TABLE sandbox_traffic (
 sandbox_id uuid NOT NULL,
 minute timestamptz NOT NULL,
 host text NOT NULL,
 port integer NOT NULL,
 protocol text NOT NULL,
 result text NOT NULL,
 connections bigint NOT NULL,
 bytes_up bigint NOT NULL,
 bytes_down bigint NOT NULL,
 addresses text[] NOT NULL DEFAULT '{}',
 expires_at timestamptz NOT NULL,
 PRIMARY KEY (sandbox_id, minute, host, port, protocol, result)
);

CREATE TABLE sandbox_traffic_refusals (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 sandbox_id uuid NOT NULL,
 refused_at timestamptz NOT NULL,
 host text NOT NULL,
 port integer NOT NULL,
 protocol text NOT NULL DEFAULT '',
 reason text NOT NULL,
 expires_at timestamptz NOT NULL
);

CREATE TABLE sandbox_private_calls (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 sandbox_id uuid NOT NULL,
 minute timestamptz NOT NULL,
 direction text NOT NULL,
 kind text NOT NULL,
 peer_id text NOT NULL,
 peer text NOT NULL,
 environment text NOT NULL,
 port integer NOT NULL,
 result text NOT NULL,
 calls bigint NOT NULL,
 responses_2xx bigint NOT NULL,
 responses_3xx bigint NOT NULL,
 responses_4xx bigint NOT NULL,
 responses_5xx bigint NOT NULL,
 bytes_up bigint NOT NULL,
 bytes_down bigint NOT NULL,
 expires_at timestamptz NOT NULL,
 CONSTRAINT sandbox_private_calls_group_key UNIQUE (sandbox_id, minute, direction, kind, peer_id, peer, environment, port, result)
);

CREATE TABLE sandbox_private_refusals (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 sandbox_id uuid NOT NULL,
 refused_at timestamptz NOT NULL,
 direction text NOT NULL,
 kind text NOT NULL,
 peer_id text NOT NULL,
 peer text NOT NULL,
 environment text NOT NULL,
 port integer NOT NULL,
 reason text NOT NULL,
 attempts bigint NOT NULL,
 expires_at timestamptz NOT NULL
);

CREATE TABLE agent_event_webhooks (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL,
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL CHECK (char_length(thread_id) BETWEEN 1 AND 64),
    tool_call_id text NOT NULL CHECK (char_length(tool_call_id) BETWEEN 1 AND 512),
    source text NOT NULL CHECK (source IN ('web-watch', 'external')),
    issued_at timestamptz NOT NULL,
    issuer_org text NOT NULL DEFAULT '',
    issuer_account text NOT NULL DEFAULT '',
    issuer_revision bigint NOT NULL DEFAULT 0,
    expires_at timestamptz NOT NULL CHECK (expires_at > issued_at)
);

CREATE TABLE agent_event_subscriptions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    webhook_id uuid NOT NULL,
    tool_call_id text NOT NULL CHECK (char_length(tool_call_id) BETWEEN 1 AND 512),
    event_type text NOT NULL CHECK (char_length(event_type) BETWEEN 1 AND 64),
    watch_id text NOT NULL DEFAULT '' CHECK (char_length(watch_id) <= 36),
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL CHECK (expires_at > created_at),
    cancelled_at timestamptz
);

CREATE TABLE agent_webhook_receipts (
    webhook_id uuid NOT NULL,
    event_id text NOT NULL CHECK (char_length(event_id) BETWEEN 1 AND 128),
    subscription_id uuid NOT NULL,
    received_at timestamptz NOT NULL,
    event_body bytea NOT NULL CHECK (octet_length(event_body) BETWEEN 1 AND 3072),
    delivered_at timestamptz,
    PRIMARY KEY(webhook_id, event_id)
);

CREATE TABLE managed_realtime_endpoints (
    id uuid PRIMARY KEY, account_id uuid NOT NULL, app_id uuid NOT NULL, enabled boolean NOT NULL, slug text
);

CREATE TABLE scenario_test_action_policies (app_id uuid NOT NULL);

CREATE TABLE managed_realtime_consumer_groups (
    endpoint_id uuid NOT NULL, channel text NOT NULL, ordering_metadata_key text NOT NULL,
    paused_at timestamptz, draining boolean NOT NULL
);

CREATE TABLE agent_platform_subscriptions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL,
    endpoint_id uuid NOT NULL,
    inbox_app_id uuid NOT NULL,
    app_id uuid NOT NULL,
    org_id uuid,
    thread_id text NOT NULL CHECK (char_length(thread_id) BETWEEN 1 AND 64),
    tool_call_id text NOT NULL CHECK (char_length(tool_call_id) BETWEEN 1 AND 512),
    source text NOT NULL,
    event_type text NOT NULL,
    issued_at timestamptz NOT NULL,
    issuer_org text NOT NULL DEFAULT '',
    issuer_account text NOT NULL DEFAULT '',
    issuer_revision bigint NOT NULL DEFAULT 0,
    expires_at timestamptz NOT NULL,
    cancelled_at timestamptz,
    UNIQUE (endpoint_id, thread_id, tool_call_id)
);

CREATE TABLE agent_platform_receipts (
    subscription_id uuid NOT NULL,
    event_id text NOT NULL,
    event_body bytea NOT NULL,
    received_at timestamptz NOT NULL,
    next_attempt_at timestamptz NOT NULL,
    attempts integer NOT NULL DEFAULT 0,
    delivered_at timestamptz,
    PRIMARY KEY (subscription_id, event_id)
);

-- Projection of the live ownership and revocation view.
CREATE VIEW agent_platform_current AS
SELECT s.*, a.slug AS app_slug FROM agent_platform_subscriptions s JOIN apps a ON a.id = s.app_id;

CREATE TABLE agent_handoffs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL,
    org_id uuid,
    sender_app_id uuid NOT NULL,
    sender_app text NOT NULL,
    sender_endpoint uuid NOT NULL,
    sender_thread text NOT NULL CHECK (char_length(sender_thread) BETWEEN 1 AND 64),
    sender_call text NOT NULL CHECK (char_length(sender_call) BETWEEN 1 AND 512),
    sender_issued_at timestamptz NOT NULL,
    sender_org text NOT NULL DEFAULT '',
    sender_account text NOT NULL DEFAULT '',
    sender_revision bigint NOT NULL DEFAULT 0,
    recipient_app_id uuid NOT NULL,
    recipient_app text NOT NULL,
    recipient_endpoint uuid NOT NULL,
    recipient_call text NOT NULL DEFAULT '',
    recipient_issued_at timestamptz,
    recipient_org text NOT NULL DEFAULT '',
    recipient_account text NOT NULL DEFAULT '',
    recipient_revision bigint NOT NULL DEFAULT 0,
    request_body bytea NOT NULL CHECK (octet_length(request_body) BETWEEN 1 AND 2304),
    result_body bytea CHECK (octet_length(result_body) BETWEEN 1 AND 2304),
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','accepted','completed','cancelled','expired','declined')),
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL CHECK (expires_at > created_at AND expires_at <= created_at + interval '24 hours'),
    accepted_at timestamptz,
    finished_at timestamptz,
    next_attempt_at timestamptz,
    UNIQUE (sender_endpoint, sender_thread, sender_call),
    CHECK (sender_app_id <> recipient_app_id OR a2a_consumer_id IS NOT NULL OR a2a_remote_id IS NOT NULL),
    result_schema jsonb,
    required_artifacts text[] NOT NULL DEFAULT '{}',
    recipient_account_id uuid,
    listing_id uuid,
    allowance_id uuid,
    holds text[] NOT NULL DEFAULT '{}',
    share_topics text[] NOT NULL DEFAULT '{}',
    skill text NOT NULL DEFAULT '',
    price_cents bigint NOT NULL DEFAULT 0,
    a2a_consumer_id uuid,
    a2a_caller_account uuid,
    a2a_context_id text NOT NULL DEFAULT '',
    a2a_question bytea,
    a2a_answer bytea,
    a2a_answer_message text NOT NULL DEFAULT '',
    a2a_question_key text NOT NULL DEFAULT '',
    a2a_turns integer NOT NULL DEFAULT 0,
    a2a_answered integer NOT NULL DEFAULT 0,
    a2a_delivered integer NOT NULL DEFAULT 0,
    a2a_remote_id uuid,
    a2a_remote_state text NOT NULL DEFAULT '',
    a2a_poll_at timestamptz,
    a2a_depth integer NOT NULL DEFAULT 0,
    a2a_ancestors uuid[] NOT NULL DEFAULT '{}',
    CHECK ((state IN ('completed','expired','cancelled','declined')) = (finished_at IS NOT NULL)),
    CHECK ((state IN ('completed','declined')) = (result_body IS NOT NULL)),
    CHECK ((accepted_at IS NOT NULL) = (recipient_issued_at IS NOT NULL AND recipient_call <> '')),
    CHECK (state NOT IN ('accepted','completed') OR accepted_at IS NOT NULL)
);

CREATE TABLE agent_human_inputs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL,
    app_id uuid NOT NULL,
    org_id uuid,
    app_slug text NOT NULL,
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL CHECK (char_length(thread_id) BETWEEN 1 AND 64),
    tool_call_id text NOT NULL CHECK (octet_length(tool_call_id) BETWEEN 1 AND 512),
    issued_at timestamptz NOT NULL,
    issuer_org text NOT NULL,
    issuer_account text NOT NULL,
    issuer_revision bigint NOT NULL,
    definition bytea NOT NULL CHECK (octet_length(definition) BETWEEN 1 AND 2624),
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL CHECK (expires_at > created_at AND expires_at <= created_at + interval '24 hours'),
    registered boolean NOT NULL DEFAULT false,
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','answered','cancelled','expired')),
    answer bytea CHECK (octet_length(answer) BETWEEN 1 AND 2144),
    answered_by text,
    closed_at timestamptz,
    next_attempt_at timestamptz,
    UNIQUE (endpoint_id, thread_id, tool_call_id),
    CHECK ((state = 'pending') = (closed_at IS NULL)),
    CHECK ((state = 'answered') = (answer IS NOT NULL)),
    CHECK ((state = 'answered') = (answered_by IS NOT NULL)),
    CHECK (state <> 'answered' OR registered)
);
CREATE VIEW agent_live_inputs AS SELECT id FROM agent_human_inputs;

CREATE TABLE agent_resource_locks (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    ticket bigint NOT NULL,
    account_id uuid NOT NULL,
    org_id uuid,
    resource text NOT NULL CHECK (resource ~ '^[a-z0-9][a-z0-9._:/-]{0,127}$'),
    app_id uuid NOT NULL,
    app_slug text NOT NULL,
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL CHECK (char_length(thread_id) BETWEEN 1 AND 64),
    tool_call_id text NOT NULL CHECK (octet_length(tool_call_id) BETWEEN 1 AND 512),
    issued_at timestamptz NOT NULL,
    issuer_org text NOT NULL,
    issuer_account text NOT NULL,
    issuer_revision bigint NOT NULL,
    ttl_seconds integer NOT NULL CHECK (ttl_seconds BETWEEN 1 AND 3600),
    state text NOT NULL CHECK (state IN ('waiting','held','released','expired','cancelled','timed_out','revoked')),
    created_at timestamptz NOT NULL,
    wait_until timestamptz NOT NULL,
    granted_at timestamptz,
    expires_at timestamptz,
    closed_at timestamptz,
    registered boolean NOT NULL DEFAULT false,
    next_attempt_at timestamptz,
    UNIQUE (endpoint_id,thread_id,tool_call_id),
    CHECK (wait_until BETWEEN created_at AND created_at + interval '24 hours'),
    CHECK ((state IN ('waiting','held')) = (closed_at IS NULL)),
    CHECK ((granted_at IS NULL) = (expires_at IS NULL)),
    CHECK (state <> 'held' OR granted_at IS NOT NULL),
    CHECK (state <> 'waiting' OR granted_at IS NULL),
    CHECK (expires_at > granted_at AND expires_at <= granted_at + interval '24 hours')
);

CREATE TABLE agent_lock_calls (
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL,
    tool_call_id text NOT NULL,
    account_id uuid NOT NULL,
    issued_at timestamptz NOT NULL,
    request_hash bytea NOT NULL,
    result bytea NOT NULL,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (endpoint_id,thread_id,tool_call_id)
);
CREATE VIEW agent_lock_routes AS
 SELECT e.id AS endpoint_id,e.account_id,e.app_id,a.org_id,a.slug AS app_slug
 FROM managed_realtime_endpoints e JOIN apps a ON a.id=e.app_id AND a.account_id=e.account_id
 WHERE e.enabled AND a.status <> 'deleted' AND a.preview_of_slug IS NULL
 AND NOT EXISTS (SELECT 1 FROM scenario_test_action_policies p WHERE p.app_id=a.id);
CREATE VIEW agent_live_locks AS SELECT id FROM agent_resource_locks;

CREATE TABLE agent_artifacts (
    id uuid PRIMARY KEY,
    account_id uuid NOT NULL,
    org_id uuid,
    app_id uuid NOT NULL,
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL,
    issuer_org text NOT NULL,
    issuer_account text NOT NULL,
    issuer_revision bigint NOT NULL,
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 128),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    deleted_at timestamptz,
    sweep_after timestamptz NOT NULL,
    copy_of uuid,
    copy_handoff_id uuid,
    copied_by_account uuid,
    copy_receipt bytea,
    copied_at timestamptz
);
CREATE INDEX agent_artifact_owner_idx ON agent_artifacts(account_id,endpoint_id,thread_id,created_at DESC);
CREATE INDEX agent_artifact_sweep_idx ON agent_artifacts(sweep_after);
CREATE TABLE agent_artifact_grants (
    artifact_id uuid NOT NULL REFERENCES agent_artifacts(id) ON DELETE CASCADE,
    handoff_id uuid NOT NULL REFERENCES agent_handoffs(id) ON DELETE CASCADE,
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL,
    issuer_org text NOT NULL,
    issuer_account text NOT NULL,
    issuer_revision bigint NOT NULL,
    tool_call_id text NOT NULL,
    ttl_seconds integer NOT NULL CHECK (ttl_seconds BETWEEN 1 AND 86400),
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (artifact_id,handoff_id)
);
CREATE INDEX agent_artifact_grant_reader_idx ON agent_artifact_grants(endpoint_id,thread_id,expires_at);
CREATE INDEX agent_artifact_grant_handoff_idx ON agent_artifact_grants(handoff_id);

-- Pin both app identities and their organization. A new callback on the
-- same thread can read saved work after the previous callback is retired.
CREATE VIEW agent_artifact_readers AS
 SELECT f.id, f.endpoint_id, f.thread_id, f.issuer_org, f.issuer_account, f.issuer_revision,
        f.expires_at, (f.copy_of IS NULL)::boolean AS owned
 FROM agent_artifacts f
 UNION ALL
 SELECT f.id, g.endpoint_id, g.thread_id, g.issuer_org, g.issuer_account, g.issuer_revision,
        g.expires_at, false AS owned
 FROM agent_artifact_grants g JOIN agent_artifacts f ON f.id=g.artifact_id
 JOIN agent_handoffs h ON h.id=g.handoff_id AND h.account_id=f.account_id AND h.org_id IS NOT DISTINCT FROM f.org_id
 JOIN agent_lock_routes r ON r.endpoint_id=g.endpoint_id AND r.account_id=f.account_id
   AND r.org_id IS NOT DISTINCT FROM f.org_id AND r.app_id IN (h.sender_app_id,h.recipient_app_id)
 WHERE h.state IN ('accepted','completed') AND g.expires_at>now() AND h.expires_at>now();

-- Projection of the owner, handoff and lease access view, ADR-20261215071800.
CREATE VIEW agent_file_access AS
 SELECT a.*, ''::text AS access_id, NULL::uuid AS message_id, ''::text AS direction
 FROM agent_artifact_readers a;

-- Only the stable claim-to-binding link and the current queue name are
-- needed here. The live view checks the rest of the dependency grant.
CREATE TABLE agent_queue_calls (id uuid NOT NULL, binding_id uuid NOT NULL);
CREATE TABLE queue_bindings (id uuid NOT NULL, queue_name text NOT NULL);

-- Projection of the live claim view from ADR-20261215140800.
CREATE VIEW agent_dependency_artifacts AS
 SELECT NULL::uuid AS publication_id,NULL::uuid AS producer_id,''::text AS name,
 NULL::uuid AS artifact_id,NULL::uuid AS message_id,NULL::uuid AS claim_id,
 NULL::uuid AS account_id,NULL::uuid AS app_id,NULL::uuid AS endpoint_id,
 ''::text AS thread_id,''::text AS queue_name,''::text AS issuer_org,
 ''::text AS issuer_account,0::bigint AS issuer_revision,0::int AS position_index,
 NULL::timestamptz AS expires_at,NULL::bytea AS receipt,''::text AS access_id;

CREATE TABLE agent_object_import_batches (
    id uuid PRIMARY KEY,
    account_id uuid NOT NULL,
    inbox_app_id uuid NOT NULL,
    org_id uuid,
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL CHECK (char_length(thread_id) BETWEEN 1 AND 64),
    issuer_org text NOT NULL,
    issuer_account text NOT NULL,
    issuer_revision bigint NOT NULL,
    tool_call_id text NOT NULL CHECK (octet_length(tool_call_id) BETWEEN 1 AND 512),
    request_sha256 bytea NOT NULL CHECK (octet_length(request_sha256)=32),
    session_id uuid NOT NULL,
    items bytea CHECK (octet_length(items)<=4096),
    expires_at timestamptz NOT NULL,
    UNIQUE (endpoint_id,thread_id,tool_call_id)
);
CREATE INDEX agent_object_import_batches_expiry_idx ON agent_object_import_batches(expires_at,id);

CREATE TABLE agent_postgres_exports (
    artifact_id uuid PRIMARY KEY REFERENCES agent_artifacts(id) ON DELETE CASCADE,
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL,
    tool_call_id text NOT NULL CHECK (octet_length(tool_call_id) BETWEEN 1 AND 512),
    request_sha256 bytea NOT NULL CHECK (octet_length(request_sha256)=32),
    receipt bytea CHECK (octet_length(receipt)<=1024),
    UNIQUE (endpoint_id,thread_id,tool_call_id)
);

CREATE VIEW agent_ready_artifacts AS
 SELECT f.id, f.account_id, f.org_id, f.app_id, f.endpoint_id, f.thread_id, f.issuer_org, f.issuer_account,
        f.issuer_revision, f.name, f.created_at, f.expires_at, f.deleted_at, f.sweep_after,
        coalesce(x.receipt,a.output) AS receipt, r.app_slug
 FROM agent_artifacts f
 LEFT JOIN agent_postgres_exports x ON x.artifact_id=f.id
 LEFT JOIN sandbox_actions a ON a.id=f.id AND a.account_id=f.account_id AND a.endpoint_id=f.endpoint_id AND a.thread_id=f.thread_id
   AND a.kind='artifact_save' AND a.state='done' AND a.exit_code=0
 JOIN agent_lock_routes r ON r.account_id=f.account_id AND r.endpoint_id=f.endpoint_id AND r.app_id=f.app_id
   AND r.org_id IS NOT DISTINCT FROM f.org_id
 WHERE (x.receipt IS NOT NULL OR a.id IS NOT NULL) AND f.deleted_at IS NULL AND f.expires_at>now()
 UNION ALL
 SELECT f.id, f.account_id, f.org_id, f.app_id, f.endpoint_id, f.thread_id, f.issuer_org, f.issuer_account,
        f.issuer_revision, f.name, f.created_at, f.expires_at, f.deleted_at, f.sweep_after,
        f.copy_receipt AS receipt, r.app_slug
 FROM agent_artifacts f
 JOIN agent_handoffs h ON h.id=f.copy_handoff_id AND h.state IN ('accepted','completed') AND h.expires_at>now()
 JOIN agent_lock_routes r ON r.account_id=f.account_id AND r.endpoint_id=f.endpoint_id AND r.app_id=f.app_id
   AND r.org_id IS NOT DISTINCT FROM f.org_id
 WHERE f.copy_of IS NOT NULL AND f.copied_at IS NOT NULL AND f.deleted_at IS NULL AND f.expires_at>now();

CREATE TABLE projects (id uuid NOT NULL, account_id uuid NOT NULL, org_id uuid NOT NULL);
CREATE TABLE agent_memories (
    version uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    org_id uuid,
    scope text NOT NULL CHECK (scope IN ('thread','agent','project')),
    app_id uuid REFERENCES apps(id) ON DELETE CASCADE,
    endpoint_id uuid REFERENCES managed_realtime_endpoints(id) ON DELETE CASCADE,
    thread_id text NOT NULL DEFAULT '' CHECK (char_length(thread_id) <= 64),
    project_id uuid REFERENCES projects(id) ON DELETE CASCADE,
    memory_key text NOT NULL CHECK (memory_key ~ '^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,127}$'),
    value jsonb NOT NULL CHECK (octet_length(value::text) <= 2048),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at timestamptz,
    CHECK ((scope = 'thread' AND app_id IS NOT NULL AND endpoint_id IS NOT NULL AND thread_id <> '' AND project_id IS NULL)
        OR (scope = 'agent' AND app_id IS NOT NULL AND endpoint_id IS NULL AND thread_id = '' AND project_id IS NULL)
        OR (scope = 'project' AND app_id IS NULL AND endpoint_id IS NULL AND thread_id = '' AND project_id IS NOT NULL AND org_id IS NOT NULL)),
    UNIQUE NULLS NOT DISTINCT (account_id, org_id, scope, app_id, endpoint_id, thread_id, project_id, memory_key)
);
CREATE INDEX agent_memories_expiry_idx ON agent_memories(expires_at) WHERE expires_at IS NOT NULL;
CREATE INDEX agent_memories_app_idx ON agent_memories(app_id) WHERE app_id IS NOT NULL;
CREATE INDEX agent_memories_endpoint_idx ON agent_memories(endpoint_id) WHERE endpoint_id IS NOT NULL;
CREATE INDEX agent_memories_project_idx ON agent_memories(project_id) WHERE project_id IS NOT NULL;

-- A retry can recover the original mutation receipt without retaining the value.
CREATE TABLE agent_memory_calls (
    endpoint_id uuid NOT NULL REFERENCES managed_realtime_endpoints(id) ON DELETE CASCADE,
    thread_id text NOT NULL CHECK (char_length(thread_id) BETWEEN 1 AND 64),
    tool_call_id text NOT NULL CHECK (octet_length(tool_call_id) BETWEEN 1 AND 512),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    request_hash bytea NOT NULL CHECK (octet_length(request_hash)=32),
    receipt bytea NOT NULL CHECK (octet_length(receipt) BETWEEN 1 AND 1024),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (endpoint_id,thread_id,tool_call_id)
);
CREATE INDEX agent_memory_calls_account_idx ON agent_memory_calls(account_id,created_at);
CREATE INDEX agent_memory_calls_expiry_idx ON agent_memory_calls(created_at);

-- ADR-20261214155209 amendment 1: the running-time billing sweep.
CREATE TABLE sandbox_session_billing (
 sandbox_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 metered_mb_ms bigint NOT NULL DEFAULT 0,
 shadow_mb_ms bigint NOT NULL DEFAULT 0,
 billed_mb_ms bigint NOT NULL DEFAULT 0,
 updated_at timestamptz NOT NULL DEFAULT now()
);
-- ADR-20261214155209 amendment 5: a session VM's transmitted bytes.
CREATE TABLE sandbox_session_egress (
 sandbox_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 node_id text NOT NULL,
 counter_tx_bytes bigint NOT NULL,
 counter_internal_tx_bytes bigint NOT NULL,
 tx_bytes bigint NOT NULL DEFAULT 0,
 internal_tx_bytes bigint NOT NULL DEFAULT 0,
 metered_tx_bytes bigint NOT NULL DEFAULT 0,
 observed_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE sandbox_running_billing_notices (
 account_id uuid NOT NULL,
 live_date date NOT NULL,
 mail_id uuid NOT NULL,
 sent_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (account_id, live_date)
);
CREATE TABLE sandbox_running_shadow_usage (
 account_id uuid NOT NULL,
 month date NOT NULL,
 mb_seconds bigint NOT NULL DEFAULT 0,
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (account_id, month)
);
CREATE TABLE usage_minutes (
 account_id uuid NOT NULL,
 instance_id uuid NOT NULL,
 minute timestamptz NOT NULL,
 mb_seconds bigint NOT NULL,
 net_tx_bytes bigint NOT NULL DEFAULT 0,
 meter_kind text NOT NULL DEFAULT 'app',
 sandbox_id uuid,
 PRIMARY KEY (instance_id, minute)
);

-- ADR-20261218143724 slice 1a: missions.
CREATE TABLE agent_missions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL,
    org_id uuid,
    root_app_id uuid,
    root_app text NOT NULL,
    root_endpoint uuid,
    root_thread text NOT NULL,
    root_call text NOT NULL,
    root_org text NOT NULL DEFAULT '',
    root_account text NOT NULL DEFAULT '',
    title text NOT NULL,
    state text NOT NULL DEFAULT 'open',
    max_depth integer NOT NULL,
    max_threads integer NOT NULL,
    max_handoffs integer NOT NULL,
    max_jobs integer NOT NULL DEFAULT 512,
    allow_revisits boolean NOT NULL DEFAULT false,
    budget_cents bigint NOT NULL DEFAULT 1,
    spent_millicents bigint NOT NULL DEFAULT 0,
    spend_checked_at timestamptz,
    budget_reached_at timestamptz,
    created_at timestamptz NOT NULL,
    deadline_at timestamptz NOT NULL,
    finished_at timestamptz,
    posts integer NOT NULL DEFAULT 0,
    topics integer NOT NULL DEFAULT 0,
    a2a_consumer_id uuid,
    a2a_context_id text NOT NULL DEFAULT '',
    started_by uuid,
    started_key uuid,
    started_name text NOT NULL DEFAULT '',
    tasks integer NOT NULL DEFAULT 0,
    task_seq bigint NOT NULL DEFAULT 0,
    task_posts integer NOT NULL DEFAULT 0,
    UNIQUE (root_endpoint, root_thread)
);

-- ADR-20261225073835 slice 1: mission tasks.
CREATE TABLE agent_mission_participants (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    mission_id uuid NOT NULL,
    name text NOT NULL,
    kind text NOT NULL,
    account_id uuid NOT NULL,
    key_principal uuid,
    app_id uuid,
    added_by text NOT NULL DEFAULT '',
    joined_at timestamptz NOT NULL,
    removed_at timestamptz
);

CREATE TABLE agent_mission_tasks (
    mission_id uuid NOT NULL,
    number integer NOT NULL,
    title text NOT NULL,
    brief text NOT NULL DEFAULT '',
    labels text[] NOT NULL DEFAULT '{}',
    needs integer[] NOT NULL DEFAULT '{}',
    assignee_id uuid,
    result_schema jsonb,
    state text NOT NULL,
    created_by uuid NOT NULL,
    created_by_name text NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    attempts integer NOT NULL DEFAULT 0,
    claim_number integer NOT NULL DEFAULT 0,
    claimed_by uuid,
    claim_hash bytea,
    lease_until timestamptz,
    result jsonb,
    finished_at timestamptz,
    output_files text[] NOT NULL DEFAULT '{}',
    added_by_task integer,
    needs_plans integer[] NOT NULL DEFAULT '{}',
    plan jsonb,
    reviews integer,
    approve jsonb,
    max_rounds integer NOT NULL DEFAULT 0,
    round integer NOT NULL DEFAULT 0,
    PRIMARY KEY (mission_id, number)
);

CREATE TABLE agent_mission_files (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL,
    mission_id uuid,
    number integer NOT NULL,
    name text NOT NULL,
    bytes bigint NOT NULL,
    sha256 text NOT NULL,
    author_id uuid NOT NULL,
    author text NOT NULL,
    author_kind text NOT NULL,
    created_at timestamptz NOT NULL,
    ready_at timestamptz,
    removed_at timestamptz
);

CREATE TABLE agent_mission_task_claims (
    mission_id uuid NOT NULL,
    number integer NOT NULL,
    claim_number integer NOT NULL,
    participant_id uuid NOT NULL,
    participant text NOT NULL,
    claimed_at timestamptz NOT NULL,
    ended_at timestamptz,
    outcome text NOT NULL DEFAULT '',
    reported_millicents bigint,
    run_id uuid,
    run_budget_millicents bigint,
    run_open boolean NOT NULL DEFAULT false,
    PRIMARY KEY (mission_id, number, claim_number)
);

CREATE TABLE agent_mission_task_messages (
    mission_id uuid NOT NULL,
    seq bigint NOT NULL,
    number integer NOT NULL,
    kind text NOT NULL,
    state text NOT NULL DEFAULT '',
    author_id uuid,
    author text NOT NULL,
    author_kind text NOT NULL,
    body text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    redacted_at timestamptz,
    redacted_by text NOT NULL DEFAULT '',
    PRIMARY KEY (mission_id, seq)
);

CREATE TABLE agent_mission_task_subscriptions (
    mission_id uuid NOT NULL,
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL,
    app_id uuid NOT NULL,
    account_id uuid NOT NULL,
    issuer_org text NOT NULL DEFAULT '',
    issuer_account text NOT NULL DEFAULT '',
    issuer_revision bigint NOT NULL DEFAULT 0,
    issued_at timestamptz NOT NULL,
    tool_call_id text NOT NULL,
    states text[] NOT NULL,
    labels text[] NOT NULL DEFAULT '{}',
    notified_seq bigint NOT NULL DEFAULT 0,
    due_seq bigint NOT NULL DEFAULT 0,
    due_task integer NOT NULL DEFAULT 0,
    due_state text NOT NULL DEFAULT '',
    next_attempt_at timestamptz,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (mission_id, endpoint_id, thread_id)
);

CREATE TABLE agent_mission_workers (
    participant_id uuid PRIMARY KEY,
    mission_id uuid NOT NULL,
    account_id uuid NOT NULL,
    agent text NOT NULL,
    labels text[] NOT NULL DEFAULT '{}',
    max_runs integer NOT NULL,
    next_attempt_at timestamptz NOT NULL,
    stopped_reason text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    agent_version integer NOT NULL DEFAULT 0,
    assigned_only boolean NOT NULL DEFAULT false
);

-- ADR-20261229103500: teams of an app's gregale.yaml.
CREATE TABLE agent_team_versions (
    app_id uuid NOT NULL,
    name text NOT NULL,
    version integer NOT NULL,
    digest text NOT NULL,
    definition jsonb NOT NULL,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (app_id, name, version),
    UNIQUE (app_id, name, digest)
);

CREATE TABLE agent_mission_teams (
    mission_id uuid PRIMARY KEY,
    account_id uuid NOT NULL,
    app_id uuid NOT NULL,
    app text NOT NULL,
    name text NOT NULL,
    version integer NOT NULL,
    result_task integer NOT NULL,
    inputs jsonb,
    idempotency_key text,
    created_at timestamptz NOT NULL,
    trigger text,
    workflow_run_id uuid,
    triggered_at timestamptz,
    untrusted boolean NOT NULL DEFAULT false,
    github_repository text,
    github_number bigint,
    checkout_commit text
);

CREATE TABLE agent_mission_team_notices (
    mission_id uuid NOT NULL,
    seq bigint NOT NULL,
    reason text NOT NULL,
    number integer NOT NULL,
    state text NOT NULL DEFAULT 'pending',
    attempts integer NOT NULL DEFAULT 0,
    available_at timestamptz NOT NULL,
    lease_until timestamptz,
    channels_notified_at timestamptz,
    last_error text,
    review_url text NOT NULL,
    created_at timestamptz NOT NULL,
    finished_at timestamptz,
    PRIMARY KEY (mission_id, seq)
);

CREATE TABLE agent_mission_topics (
    mission_id uuid NOT NULL,
    name text NOT NULL,
    audience text NOT NULL,
    last_seq bigint NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (mission_id, name)
);

CREATE TABLE agent_mission_posts (
    mission_id uuid NOT NULL,
    seq bigint NOT NULL,
    topic text NOT NULL,
    app text NOT NULL,
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL,
    call_id text NOT NULL,
    body jsonb NOT NULL,
    artifacts text[] NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL,
    PRIMARY KEY (mission_id, seq),
    UNIQUE (endpoint_id, thread_id, call_id)
);

CREATE TABLE agent_mission_subscriptions (
    mission_id uuid NOT NULL,
    topic text NOT NULL,
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL,
    account_id uuid NOT NULL,
    issuer_org text NOT NULL DEFAULT '',
    issuer_account text NOT NULL DEFAULT '',
    issuer_revision bigint NOT NULL DEFAULT 0,
    issued_at timestamptz NOT NULL,
    tool_call_id text NOT NULL,
    notified_seq bigint NOT NULL DEFAULT 0,
    due_seq bigint NOT NULL DEFAULT 0,
    next_attempt_at timestamptz,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (mission_id, topic, endpoint_id, thread_id)
);

CREATE TABLE agent_mission_threads (
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL,
    mission_id uuid NOT NULL REFERENCES agent_missions(id) ON DELETE CASCADE,
    app_id uuid NOT NULL,
    depth integer NOT NULL,
    lineage uuid[] NOT NULL DEFAULT '{}',
    handoff_id uuid,
    work_id uuid,
    joined_at timestamptz NOT NULL,
    outside boolean NOT NULL DEFAULT false,
    member_ref uuid NOT NULL DEFAULT gen_random_uuid(),
    PRIMARY KEY (endpoint_id, thread_id)
);

CREATE TABLE agent_mission_events (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    mission_id uuid NOT NULL REFERENCES agent_missions(id) ON DELETE CASCADE,
    at timestamptz NOT NULL,
    kind text NOT NULL,
    app text NOT NULL DEFAULT '',
    thread_id text NOT NULL DEFAULT '',
    depth integer NOT NULL DEFAULT 0,
    handoff_id uuid,
    peer_app text NOT NULL DEFAULT '',
    reason text NOT NULL DEFAULT '',
    ref text NOT NULL DEFAULT '',
    outside boolean NOT NULL DEFAULT false
);

CREATE TABLE agent_mission_work (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    mission_id uuid NOT NULL REFERENCES agent_missions(id) ON DELETE CASCADE,
    kind text NOT NULL,
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL,
    call_id text NOT NULL,
    app_id uuid NOT NULL,
    app text NOT NULL,
    depth integer NOT NULL,
    lineage uuid[] NOT NULL DEFAULT '{}',
    units integer NOT NULL,
    queue text NOT NULL DEFAULT '',
    refs text[] NOT NULL DEFAULT '{}',
    issued_at timestamptz NOT NULL,
    issuer_org text NOT NULL DEFAULT '',
    issuer_account text NOT NULL DEFAULT '',
    issuer_revision bigint NOT NULL DEFAULT 0,
    state text NOT NULL DEFAULT 'reserved',
    created_at timestamptz NOT NULL,
    cancel_attempt_at timestamptz,
    cancelled_at timestamptz,
    market_call_id uuid,
    max_millicents bigint NOT NULL DEFAULT 0,
    UNIQUE (endpoint_id, thread_id, call_id)
);

-- Slice 1c (ADR-20261218143724): the usage a mission's spend sums. Only
-- the columns the mission queries read.
CREATE TABLE executions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL,
    memory_mb integer NOT NULL,
    wall_time_ms bigint NOT NULL DEFAULT 0,
    workflow_id text,
    finished_at timestamptz
);

CREATE TABLE invocations (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL,
    state text NOT NULL DEFAULT 'pending',
    completed_at timestamptz
);

CREATE TABLE agent_execution_workflows (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL,
    workflow_id text NOT NULL,
    finished_at timestamptz
);

CREATE TABLE outbound_ai_tag_usage_daily (
    integration_id uuid NOT NULL,
    usage_date date NOT NULL,
    tag text NOT NULL,
    cost_millicents bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (integration_id, usage_date, tag)
);

-- Slice 2 (ADR-20261218143724 §2): cards stored with production deployments.
CREATE TABLE agent_cards (
    deployment_id uuid PRIMARY KEY,
    app_id uuid NOT NULL,
    account_id uuid NOT NULL,
    card jsonb NOT NULL,
    search text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE agent_mission_parked_calls (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    mission_id uuid NOT NULL,
    account_id uuid NOT NULL,
    endpoint_id uuid NOT NULL,
    thread_id text NOT NULL,
    call_id text NOT NULL,
    operation text NOT NULL,
    invocation bytea NOT NULL,
    park_budget_cents bigint NOT NULL,
    budget_full boolean NOT NULL DEFAULT false,
    parked_at timestamptz NOT NULL,
    lease_until timestamptz,
    lease_token uuid,
    attempts integer NOT NULL DEFAULT 0,
    UNIQUE (endpoint_id, thread_id, call_id)
);

CREATE TABLE agent_mission_estimates (
    handoff_id uuid PRIMARY KEY,
    mission_id uuid NOT NULL,
    app text NOT NULL,
    estimate_cents bigint NOT NULL
);

CREATE TABLE agent_mission_budget_notices (
    mission_id uuid NOT NULL,
    budget_cents bigint NOT NULL,
    account_id uuid NOT NULL,
    org_id uuid,
    title text NOT NULL,
    review_url text NOT NULL,
    state text NOT NULL DEFAULT 'pending',
    attempts integer NOT NULL DEFAULT 0,
    available_at timestamptz NOT NULL,
    lease_until timestamptz,
    channels_notified_at timestamptz,
    last_error text,
    created_at timestamptz NOT NULL,
    finished_at timestamptz,
    PRIMARY KEY (mission_id, budget_cents)
);

CREATE TABLE agent_listings (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL,
    app_id uuid NOT NULL,
    skills text[] NOT NULL DEFAULT '{}',
    public boolean NOT NULL DEFAULT false,
    accounts uuid[] NOT NULL DEFAULT '{}',
    max_concurrent integer NOT NULL DEFAULT 4,
    manual_accept boolean NOT NULL DEFAULT false,
    created_by uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz,
    oauth_issuer text NOT NULL DEFAULT '',
    oauth_audience text NOT NULL DEFAULT '',
    oauth_jwks_url text NOT NULL DEFAULT '',
    mission_budget_cents bigint NOT NULL DEFAULT 1000
);

CREATE TABLE agent_a2a_remotes (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL,
    org_id uuid NOT NULL,
    name text NOT NULL,
    card_url text NOT NULL,
    endpoint_url text NOT NULL,
    card jsonb NOT NULL,
    card_digest text NOT NULL,
    skills text[] NOT NULL DEFAULT '{}',
    approval text NOT NULL DEFAULT 'first',
    first_approved_at timestamptz,
    estimate_cents bigint NOT NULL,
    auth_scheme text NOT NULL,
    auth_header text NOT NULL DEFAULT '',
    token_url text NOT NULL DEFAULT '',
    client_id text NOT NULL DEFAULT '',
    scopes text NOT NULL DEFAULT '',
    credential bytea,
    secret_account uuid,
    secret_group text NOT NULL DEFAULT '',
    secret_key text NOT NULL DEFAULT '',
    changed_digest text NOT NULL DEFAULT '',
    changed_at timestamptz,
    created_by uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz
);
CREATE TABLE agent_allowances (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL,
    org_id uuid NOT NULL,
    listing_id uuid NOT NULL,
    approval text NOT NULL DEFAULT 'first',
    first_approved_at timestamptz,
    created_by uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz,
    monthly_limit_cents bigint NOT NULL DEFAULT 0
);

CREATE TABLE agent_task_charges (
    handoff_id uuid PRIMARY KEY,
    account_id uuid NOT NULL,
    app_id uuid NOT NULL,
    consumer_id uuid NOT NULL,
    caller_account_id uuid,
    caller_org_id uuid,
    allowance_id uuid,
    mission_id uuid,
    skill text NOT NULL,
    price_cents bigint NOT NULL,
    charged_at timestamptz NOT NULL
);

-- ADR-20261218143724 slice 5b-3.
CREATE TABLE agent_a2a_push_configs (
    handoff_id uuid NOT NULL,
    config_id text NOT NULL,
    consumer_id uuid NOT NULL,
    url text NOT NULL,
    token text NOT NULL DEFAULT '',
    auth_scheme text NOT NULL DEFAULT '',
    credentials bytea,
    created_at timestamptz NOT NULL,
    delivered_key text NOT NULL DEFAULT '',
    attempts integer NOT NULL DEFAULT 0,
    next_attempt_at timestamptz,
    last_status integer NOT NULL DEFAULT 0,
    PRIMARY KEY (handoff_id, config_id)
);

-- ADR-20261027090019 §3: a run may name an agent context (migration
-- 20261222214633100). Only the columns admission and claims read.
CREATE TABLE agent_contexts (
 id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 name text NOT NULL,
 deleted_at timestamptz
);
CREATE TABLE agent_run_contexts (
 run_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 context_id uuid NOT NULL,
 requested_version integer,
 version_id uuid,
 pinned_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now()
);
-- Stored workflows a sandbox job definition delete checks for references
-- (ADR-20261206154100); owned by the stored workflow migrations.
CREATE TABLE stored_workflows (
 app_id uuid NOT NULL,
 name text NOT NULL,
 draft jsonb NOT NULL,
 published jsonb
);

CREATE TABLE sandbox_tool_charges (
 account_id uuid NOT NULL,
 grantee_kind text NOT NULL,
 grantee_id uuid NOT NULL,
 period_start timestamptz NOT NULL,
 tool_name text NOT NULL,
 version_n integer NOT NULL,
 price_millicents bigint NOT NULL,
 calls bigint NOT NULL,
 grantee_label text NOT NULL,
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (account_id, period_start, grantee_kind, grantee_id, tool_name, version_n, price_millicents)
);
CREATE TABLE sandbox_tool_statements (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 grantee_kind text NOT NULL,
 grantee_id uuid NOT NULL,
 grantee_label text NOT NULL,
 period_start timestamptz NOT NULL,
 currency text NOT NULL DEFAULT 'usd',
 lines jsonb NOT NULL,
 total_millicents bigint NOT NULL,
 handoff_invoice_id text,
 finalized_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX sandbox_tool_statements_period ON sandbox_tool_statements (account_id, period_start, grantee_kind, grantee_id);
-- ADR-20261222164500 slice 2 (migration 20261224201203200).
ALTER TABLE agent_runs ADD COLUMN offer_revision integer;
ALTER TABLE agent_runs ADD COLUMN customer_started boolean NOT NULL DEFAULT false;
CREATE TABLE agent_offers (
 agent_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 state text NOT NULL DEFAULT 'active',
 latest_revision integer NOT NULL DEFAULT 1,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 managed_version integer
);
CREATE TABLE agent_offer_revisions (
 agent_id uuid NOT NULL,
 revision integer NOT NULL,
 title text NOT NULL,
 description text NOT NULL DEFAULT '',
 agent_version integer,
 pricing_model text NOT NULL,
 price_millicents bigint NOT NULL,
 ai_markup_basis_points integer NOT NULL DEFAULT 0,
 compute_millicents_per_gb_hour bigint NOT NULL DEFAULT 0,
 charge_failed_runs boolean NOT NULL DEFAULT false,
 charge_failed_checks boolean,
 model_key text NOT NULL DEFAULT 'seller',
 input_schema json,
 customer_start boolean NOT NULL DEFAULT false,
 trial_runs integer NOT NULL DEFAULT 0,
 connections json,
 files text NOT NULL DEFAULT 'none',
 chat boolean NOT NULL DEFAULT false,
 chat_pricing text NOT NULL DEFAULT 'message',
 chat_messages_max integer,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE platform_tenant_model_keys (
 id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 tenant_id uuid NOT NULL,
 provider text NOT NULL,
 authorization_sealed bytea NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE (tenant_id, provider)
);
CREATE TABLE agent_run_charge_queue (
 run_id uuid PRIMARY KEY,
 max_millicents bigint NOT NULL,
 trial boolean NOT NULL DEFAULT false,
 conversation_id uuid
);
CREATE TABLE platform_tenant_rate_cards (
 platform_tenant_id uuid NOT NULL,
 currency text NOT NULL,
 unit text NOT NULL,
 effective_from timestamptz NOT NULL
);
CREATE TABLE platform_tenant_plans (
 id uuid NOT NULL,
 account_id uuid NOT NULL,
 currency text NOT NULL
);
CREATE TABLE platform_tenant_plan_agents (
 plan_id uuid NOT NULL,
 agent_id uuid NOT NULL,
 account_id uuid NOT NULL,
 included_runs_per_month bigint NOT NULL DEFAULT 0,
 max_runs_per_day integer,
 max_concurrent integer,
 updated_at timestamptz NOT NULL DEFAULT now()
);
-- ADR-20261222164500 slice 4 (migration 20261224201203600).
CREATE TABLE agent_customer_settings (
 id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 tenant_id uuid,
 starts_paused boolean NOT NULL DEFAULT false,
 monthly_spend_millicents bigint,
 updated_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE NULLS NOT DISTINCT (account_id, tenant_id)
);
-- meterd writes charges and pkg/state owns the tables below; only the
-- columns a customer's runs and limits read.
CREATE TABLE agent_run_charges (
 run_id uuid PRIMARY KEY,
 tenant_id uuid NOT NULL,
 agent_id uuid NOT NULL,
 amount_millicents bigint NOT NULL,
 reason text NOT NULL,
 conversation_id uuid,
 finished_at timestamptz NOT NULL
);
CREATE TABLE agent_run_charge_waivers (
 run_id uuid PRIMARY KEY
);
CREATE TABLE agent_run_charge_disputes (
 run_id uuid PRIMARY KEY,
 state text NOT NULL,
 reason text NOT NULL,
 reply text NOT NULL,
 created_at timestamptz NOT NULL,
 decided_at timestamptz
);
CREATE TABLE platform_tenant_plan_assignments (
 tenant_id uuid NOT NULL,
 plan_id uuid NOT NULL,
 effective_from timestamptz NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE platform_tenant_spend_caps (
 platform_tenant_id uuid PRIMARY KEY,
 capped boolean NOT NULL DEFAULT false,
 month_start timestamptz
);
CREATE TABLE platform_tenant_overdue_holds (
 platform_tenant_id uuid PRIMARY KEY
);
CREATE TABLE sandbox_tool_spend (
 tool_id uuid NOT NULL,
 period_start timestamptz NOT NULL,
 billable_mb_ms bigint NOT NULL,
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (tool_id, period_start)
);
CREATE TABLE sandbox_tool_billing_policies (
 account_id uuid PRIMARY KEY,
 block_overdue_after_days integer NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);
-- pkg/state owns this table; only the columns the overdue rule reads.
CREATE TABLE usage_statement_invoice_exports (
 id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 source_kind text NOT NULL,
 statement_id uuid NOT NULL,
 status text NOT NULL,
 payment_status text,
 amount_remaining_minor bigint,
 due_at timestamptz,
 status_synced_at timestamptz,
 next_status_sync_at timestamptz
);
CREATE TABLE sandbox_warm_snapshots (
 capture_id text PRIMARY KEY,
 slot_id text NOT NULL,
 state text NOT NULL,
 node_id uuid NOT NULL,
 account_id uuid,
 base_key text NOT NULL,
 drive_id text NOT NULL,
 drive_key text NOT NULL,
 vcpu integer NOT NULL,
 ram_mb integer NOT NULL,
 cpu_millicores integer NOT NULL,
 network text NOT NULL,
 browser boolean NOT NULL,
 cpu_platform text NOT NULL,
 storage_key text NOT NULL,
 vmstate_storage_key text NOT NULL,
 fc_version text NOT NULL DEFAULT '',
 mem_bytes bigint NOT NULL DEFAULT 0,
 changed_at timestamptz NOT NULL DEFAULT now(),
 last_used_at timestamptz NOT NULL DEFAULT now(),
 docker boolean NOT NULL DEFAULT false
);
CREATE UNIQUE INDEX sandbox_warm_snapshots_live_slot ON sandbox_warm_snapshots (slot_id) WHERE state IN ('capturing', 'ready');

CREATE TABLE agent_run_ai_spend (
 run_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 spent_millicents bigint NOT NULL DEFAULT 0,
 calls bigint NOT NULL DEFAULT 0,
 updated_at timestamptz NOT NULL DEFAULT now(),
 refused_at timestamptz,
 mission_refusal text
);
CREATE TABLE agent_run_ai_reservations (
 lease_id text PRIMARY KEY,
 run_id uuid NOT NULL,
 reserved_millicents bigint NOT NULL,
 expires_at timestamptz NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE agent_run_callers (
 run_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 trace_id text NOT NULL,
 span_id text NOT NULL
);
CREATE TABLE agent_run_loops (
 run_id uuid NOT NULL,
 tool text NOT NULL,
 account_id uuid NOT NULL,
 repeats integer NOT NULL,
 calls integer NOT NULL,
 first_at timestamptz NOT NULL DEFAULT now(),
 last_at timestamptz NOT NULL DEFAULT now(),
 stopped_at timestamptz,
 PRIMARY KEY (run_id, tool)
);
CREATE TABLE agent_run_gradings (
 run_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 agent_id uuid NOT NULL,
 rubric_version integer NOT NULL,
 state text NOT NULL DEFAULT 'pending',
 reason text,
 attempts integer NOT NULL DEFAULT 0,
 claimed_until timestamptz,
 claimed_at timestamptz,
 next_attempt_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 finished_at timestamptz
);
CREATE TABLE agent_scoring_days (
 agent_id uuid NOT NULL,
 day date NOT NULL,
 account_id uuid NOT NULL,
 graded integer NOT NULL DEFAULT 0,
 spent_millicents bigint NOT NULL DEFAULT 0,
 PRIMARY KEY (agent_id, day)
);
CREATE TABLE agent_run_scores (
 run_id uuid NOT NULL,
 name text NOT NULL,
 source text NOT NULL,
 rater text NOT NULL DEFAULT '',
 account_id uuid NOT NULL,
 value double precision NOT NULL,
 comment text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (run_id, name, source, rater)
);
CREATE TABLE agent_run_score_tokens (
 token_hash bytea PRIMARY KEY,
 run_id uuid NOT NULL,
 name text NOT NULL,
 rater text NOT NULL,
 allowed_origins text[] NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL
);
CREATE TABLE agent_run_timelines (
 run_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 last_seq bigint NOT NULL DEFAULT 0,
 dropped bigint NOT NULL DEFAULT 0,
 finished_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 content_bytes bigint NOT NULL DEFAULT 0,
 content_dropped bigint NOT NULL DEFAULT 0
);
CREATE TABLE agent_run_events (
 run_id uuid NOT NULL,
 seq bigint NOT NULL,
 type text NOT NULL,
 data jsonb NOT NULL DEFAULT '{}',
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY (run_id, seq)
);
CREATE TABLE agent_run_event_contents (
 run_id uuid NOT NULL,
 seq bigint NOT NULL,
 input text,
 input_truncated boolean NOT NULL DEFAULT false,
 output text,
 output_truncated boolean NOT NULL DEFAULT false,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY (run_id, seq)
);
CREATE TABLE agent_run_workspaces (
 run_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 status text NOT NULL,
 reason text,
 storage_key text,
 sha256 text,
 size_bytes bigint,
 has_session boolean NOT NULL DEFAULT false,
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL,
 checkpoints_stopped text,
 conversation_id uuid,
 checkout_sha256 text,
 checkout_bytes bigint,
 image_key text,
 image_sha256 text,
 image_bytes bigint
);
CREATE TABLE agent_conversations (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 agent_id uuid NOT NULL,
 agent_version integer NOT NULL,
 tenant_id uuid,
 dedupe_key text,
 inputs jsonb NOT NULL DEFAULT '{}',
 checkout_repository text,
 checkout_commit text,
 checkout_installation_id bigint,
 input_untrusted boolean NOT NULL DEFAULT false,
 next_seq bigint NOT NULL DEFAULT 1,
 created_at timestamptz NOT NULL DEFAULT now(),
 last_message_at timestamptz,
 expires_at timestamptz NOT NULL,
 deleted_at timestamptz,
 version_fixed boolean NOT NULL DEFAULT false,
 customer_started boolean NOT NULL DEFAULT false,
 customer_files_id uuid,
 offer_revision integer,
 ai_budget_millicents bigint,
 visitor boolean NOT NULL DEFAULT false
);
CREATE TABLE agent_conversation_tokens (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 conversation_id uuid NOT NULL,
 token_hash bytea NOT NULL,
 allowed_origins text[] NOT NULL,
 messages_left integer NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL,
 files boolean NOT NULL DEFAULT false
);
CREATE TABLE agent_conversation_files (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 conversation_id uuid NOT NULL,
 message_seq bigint,
 name text NOT NULL,
 bytes bigint NOT NULL,
 sha256 text,
 object_key text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE agent_run_fanouts (
 run_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 spec jsonb NOT NULL,
 ai_budget_millicents bigint,
 winner_run_id uuid,
 picked_by text,
 reason text,
 created_at timestamptz NOT NULL DEFAULT now(),
 decided_at timestamptz,
 workflow_event text,
 chosen_run_id uuid,
 chosen_at timestamptz
);
CREATE TABLE agent_run_fanout_members (
 run_id uuid PRIMARY KEY,
 fanout_run_id uuid NOT NULL,
 account_id uuid NOT NULL,
 role text NOT NULL,
 ordinal smallint NOT NULL,
 verdict text,
 reason text
);
CREATE TABLE agent_run_overrides (
 run_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 harness_preset text,
 test_command text,
 keep_workspace boolean NOT NULL DEFAULT false,
 models_only boolean NOT NULL DEFAULT false
);
CREATE TABLE agent_conversation_drafts (
 run_id uuid PRIMARY KEY,
 call_id uuid NOT NULL,
 content text NOT NULL,
 updated_at timestamptz NOT NULL DEFAULT now(),
 activity text NOT NULL DEFAULT '',
 question jsonb
);
CREATE TABLE agent_conversation_messages (
 conversation_id uuid NOT NULL,
 seq bigint NOT NULL,
 role text NOT NULL,
 content text NOT NULL,
 truncated boolean NOT NULL DEFAULT false,
 untrusted boolean NOT NULL DEFAULT false,
 dedupe_key text,
 run_id uuid,
 error_code text,
 created_at timestamptz NOT NULL DEFAULT now(),
 question jsonb,
 PRIMARY KEY (conversation_id, seq)
);
CREATE TABLE agent_run_continuations (
 run_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 from_run_id uuid NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 from_step integer
);
CREATE TABLE agent_run_checkpoints (
 run_id uuid NOT NULL,
 attempt integer NOT NULL,
 step integer NOT NULL,
 account_id uuid NOT NULL,
 status text NOT NULL,
 storage_key text NOT NULL,
 sha256 text NOT NULL,
 size_bytes bigint NOT NULL,
 has_session boolean NOT NULL DEFAULT false,
 image_key text,
 image_sha256 text,
 image_bytes bigint,
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL,
 checkout_sha256 text,
 checkout_bytes bigint,
 PRIMARY KEY (run_id, attempt, step)
);
CREATE FUNCTION append_agent_run_event_content(p_run uuid, p_account uuid, p_type text, p_data jsonb, p_max bigint,
 p_input text, p_input_truncated boolean, p_output text, p_output_truncated boolean, p_run_bytes bigint, p_day_bytes bigint)
RETURNS bigint LANGUAGE sql AS $$ SELECT 1::bigint $$;
CREATE FUNCTION append_agent_run_event(p_run uuid, p_account uuid, p_type text, p_data jsonb, p_max bigint)
RETURNS bigint LANGUAGE sql AS $$ SELECT 1::bigint $$;

CREATE TABLE agent_dev_sources (
 account_id uuid NOT NULL,
 sha256 text NOT NULL,
 bytes bigint NOT NULL,
 ready_at timestamptz,
 last_used_at timestamptz NOT NULL
);

CREATE TABLE deployment_agent_tests (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 deployment_id uuid NOT NULL,
 account_id uuid NOT NULL,
 agent_id uuid NOT NULL,
 agent_version integer NOT NULL,
 agent_name text NOT NULL,
 case_name text NOT NULL,
 advisory boolean NOT NULL DEFAULT false,
 state text NOT NULL DEFAULT 'pending',
 attempt integer NOT NULL DEFAULT 0,
 run_id uuid,
 detail text,
 next_check_at timestamptz NOT NULL DEFAULT now(),
 created_at timestamptz NOT NULL DEFAULT now(),
 finished_at timestamptz,
 UNIQUE (deployment_id, agent_id, case_name)
);
CREATE TABLE agent_images (
 account_id uuid NOT NULL,
 digest text NOT NULL,
 app_id uuid NOT NULL,
 deployment_id uuid,
 created_at timestamptz NOT NULL DEFAULT now(),
 last_used_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (account_id, digest)
);
CREATE TABLE agent_run_failure_explanations (
 run_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 agent_id uuid NOT NULL,
 group_id text NOT NULL,
 version integer NOT NULL,
 untrusted boolean NOT NULL,
 had_content boolean NOT NULL,
 inputs_cleared boolean NOT NULL DEFAULT false,
 created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE agent_prompt_fixes (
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

CREATE TABLE agent_prompt_fix_replays (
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

CREATE TABLE agent_rollouts (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 agent_id uuid NOT NULL,
 from_version integer,
 to_version integer NOT NULL,
 state text NOT NULL,
 reason text,
 share_percent integer,
 runs_wanted integer,
 max_spend_increase integer,
 max_score_drop integer,
 settling_since timestamptz,
 runs_admitted bigint NOT NULL DEFAULT 0,
 runs_new bigint NOT NULL DEFAULT 0,
 evidence jsonb,
 next_check_at timestamptz NOT NULL DEFAULT now(),
 started_at timestamptz NOT NULL DEFAULT now(),
 finished_at timestamptz,
 notice_at timestamptz,
 notice_attempts integer NOT NULL DEFAULT 0
);

-- migrations/20261224201203800_agent_page_sessions.sql
CREATE TABLE agent_page_sessions (
 id uuid NOT NULL,
 account_id uuid NOT NULL,
 tenant_id uuid NOT NULL,
 seller_name text NOT NULL,
 scopes text[] NOT NULL,
 link_sha256 text,
 session_sha256 text,
 expires_at timestamptz NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 site text,
 visitor boolean NOT NULL DEFAULT false,
 conversation_id uuid
);
CREATE TABLE sandbox_telemetry_destinations (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL,
    name text NOT NULL,
    endpoint text NOT NULL,
    header_names text[] NOT NULL DEFAULT '{}',
    headers_sealed bytea,
    signals text[] NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    started_total bigint DEFAULT 0 NOT NULL,
    dropped_total bigint DEFAULT 0 NOT NULL,
    lease_until timestamptz,
    next_attempt_at timestamptz DEFAULT now() NOT NULL,
    failing_since timestamptz,
    last_success_at timestamptz,
    last_error text DEFAULT ''::text NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    updated_at timestamptz DEFAULT now() NOT NULL,
    UNIQUE (account_id, name),
    CONSTRAINT sandbox_telemetry_destinations_chk CHECK (
        name ~ '^[a-z0-9][a-z0-9-]{0,62}$'
        AND endpoint LIKE 'https://%' AND char_length(endpoint) <= 2048
        AND cardinality(signals) > 0 AND signals <@ ARRAY['metrics', 'logs']
        AND (cardinality(header_names) > 0) = (headers_sealed IS NOT NULL)
        AND started_total >= 0 AND dropped_total >= 0 AND char_length(last_error) <= 512)
);
CREATE TABLE sandbox_telemetry_outbox (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    destination_id uuid NOT NULL REFERENCES sandbox_telemetry_destinations(id) ON DELETE CASCADE,
    kind text NOT NULL,
    payload jsonb NOT NULL,
    observed_at timestamptz NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT sandbox_telemetry_outbox_chk CHECK (kind IN ('metric', 'event', 'start') AND jsonb_typeof(payload) = 'object')
);
-- ADR-20261222164500 amendment 8 (migration 20261226074231400).
CREATE TABLE agent_customer_files (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 tenant_id uuid NOT NULL,
 sha256 text NOT NULL,
 bytes bigint NOT NULL,
 files jsonb NOT NULL,
 ready_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL,
 UNIQUE (account_id, sha256)
);
CREATE TABLE agent_customer_limit_events (
 account_id uuid NOT NULL,
 tenant_id uuid NOT NULL,
 limit_name text NOT NULL,
 agent text NOT NULL DEFAULT '',
 period_start date NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (tenant_id, limit_name, agent, period_start)
);
CREATE TABLE agent_customer_schedules (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 tenant_id uuid NOT NULL,
 agent_id uuid NOT NULL,
 cron text NOT NULL,
 timezone text NOT NULL,
 inputs jsonb NOT NULL,
 state text NOT NULL DEFAULT 'active',
 paused_reason text NOT NULL DEFAULT '',
 due_at timestamptz NOT NULL,
 next_at timestamptz NOT NULL,
 lease_until timestamptz,
 last_run_id uuid,
 last_refusal text NOT NULL DEFAULT '',
 refusals integer NOT NULL DEFAULT 0,
 failures integer NOT NULL DEFAULT 0,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE agent_customer_emails (
 tenant_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 email text NOT NULL DEFAULT '',
 runs text NOT NULL DEFAULT 'scheduled',
 confirm_sha256 text UNIQUE,
 confirm_expires_at timestamptz,
 confirmed_at timestamptz,
 stop_token text UNIQUE,
 count_day date NOT NULL DEFAULT (now() AT TIME ZONE 'UTC')::date,
 confirms_sent integer NOT NULL DEFAULT 0,
 notices_sent integer NOT NULL DEFAULT 0,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE agent_run_notices (
 run_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 tenant_id uuid NOT NULL,
 attempts integer NOT NULL DEFAULT 0,
 next_at timestamptz NOT NULL DEFAULT now(),
 created_at timestamptz NOT NULL DEFAULT now()
);
-- pkg/state/tenantconnections owns this table; only the columns a customer's
-- start checks.
CREATE TABLE tenant_connections (
 account_id uuid NOT NULL,
 platform_tenant_id uuid NOT NULL,
 provider text NOT NULL,
 scopes text[] NOT NULL,
 state text NOT NULL
);

-- ADR-20261222121500 amendment 4: OpenTelemetry destinations of agent runs.
CREATE TABLE agent_trace_destinations (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL,
    name text NOT NULL,
    preset text NOT NULL DEFAULT '',
    endpoint text NOT NULL,
    auth text NOT NULL DEFAULT 'none',
    auth_header text NOT NULL DEFAULT '',
    secret_group text NOT NULL DEFAULT '',
    secret_key text NOT NULL DEFAULT '',
    headers jsonb NOT NULL DEFAULT '{}',
    include_content boolean NOT NULL DEFAULT false,
    enabled boolean NOT NULL DEFAULT true,
    sent_total bigint NOT NULL DEFAULT 0,
    dropped_total bigint NOT NULL DEFAULT 0,
    lease_until timestamptz,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    failing_since timestamptz,
    last_success_at timestamptz,
    last_error text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (account_id, name)
);
CREATE TABLE agent_trace_exports (
    destination_id uuid NOT NULL REFERENCES agent_trace_destinations(id) ON DELETE CASCADE,
    run_id uuid NOT NULL,
    ready_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (destination_id, run_id)
);
-- ADR-20261224201500 (search and its index are read by outboundd only).
CREATE TABLE agent_run_memories (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 agent_id uuid NOT NULL,
 tenant_id uuid,
 body text NOT NULL,
 state text NOT NULL,
 source_run_id uuid NOT NULL,
 replaces uuid,
 decided_by text,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 confirmed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 expires_at timestamptz NOT NULL
);
CREATE TABLE agent_run_memory_jobs (
 run_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 attempts integer NOT NULL DEFAULT 0,
 claimed_until timestamptz,
 created_at timestamptz NOT NULL DEFAULT now()
);

-- ADR-20261228053000 §3: files uploaded to a named volume.
CREATE TABLE sandbox_volume_uploads (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 volume_id uuid NOT NULL REFERENCES sandbox_named_volumes(id) ON DELETE CASCADE,
 path text NOT NULL CHECK (path ~ '^/' AND octet_length(path) BETWEEN 2 AND 1024),
 mode integer NOT NULL CHECK (mode BETWEEN 0 AND 511),
 size_bytes bigint NOT NULL DEFAULT 0 CHECK (size_bytes >= 0),
 sha256 text NOT NULL DEFAULT '',
 state text NOT NULL DEFAULT 'receiving' CHECK (state IN ('receiving', 'pending', 'applied', 'failed')),
 seq bigint GENERATED ALWAYS AS IDENTITY,
 attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
 claimed_until timestamptz,
 retry_at timestamptz,
 version_id uuid,
 tried_version_ids uuid[] NOT NULL DEFAULT '{}',
 operation text NOT NULL DEFAULT 'upload' CHECK (operation IN ('upload', 'delete', 'move', 'mkdir')),
 to_path text NOT NULL DEFAULT '',
 recursive boolean NOT NULL DEFAULT false,
 writer_node_ids text[] NOT NULL DEFAULT '{}',
 error text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 CHECK (state <> 'pending' OR sha256 ~ '^[0-9a-f]{64}$'),
 CHECK ((state = 'applied') = (version_id IS NOT NULL)),
 CHECK ((state = 'failed') = (error <> ''))
);
-- ADR-20261227203000: a seller's public page.
CREATE TABLE agent_public_pages (
 account_id uuid PRIMARY KEY,
 slug text NOT NULL UNIQUE,
 signup_plan_id uuid,
 signups_per_day integer NOT NULL,
 auth_app text,
 show_ratings boolean NOT NULL DEFAULT false,
 updated_at timestamptz NOT NULL DEFAULT now()
);
-- ADR-20261231165000: the widget on the seller's sites.
CREATE TABLE agent_widgets (
 account_id uuid PRIMARY KEY,
 widget_key text NOT NULL UNIQUE,
 sites text[] NOT NULL,
 visitor_messages integer NOT NULL DEFAULT 0,
 visitor_messages_per_day integer NOT NULL,
 visitor_tenant_id uuid UNIQUE,
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE agent_signup_links (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 email text NOT NULL,
 subject_sha256 text NOT NULL,
 mailbox_sha256 text NOT NULL,
 new_customer boolean NOT NULL,
 emailed boolean NOT NULL,
 link_sha256 text NOT NULL UNIQUE,
 expires_at timestamptz NOT NULL,
 used_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE agent_customer_logins (
 account_id uuid NOT NULL,
 subject_sha256 text NOT NULL,
 mailbox_sha256 text NOT NULL,
 tenant_id uuid NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (account_id, subject_sha256),
 UNIQUE (account_id, mailbox_sha256)
);
CREATE TABLE agent_customer_standing (
 tenant_id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 state text NOT NULL DEFAULT 'trial',
 stripe_customer text,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE agent_trace_accounts (
    account_id     uuid PRIMARY KEY REFERENCES accounts (id) ON DELETE CASCADE,
    record_content boolean NOT NULL DEFAULT false,
    usage_month    date NOT NULL,
    spans          bigint NOT NULL DEFAULT 0 CHECK (spans >= 0),
    refused_spans  bigint NOT NULL DEFAULT 0 CHECK (refused_spans >= 0),
    content_bytes  bigint NOT NULL DEFAULT 0 CHECK (content_bytes >= 0)
);
CREATE TABLE agent_traces (
    account_id    uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    trace_id      uuid NOT NULL,
    agent         text NOT NULL DEFAULT '' CHECK (octet_length(agent) <= 256),
    service       text NOT NULL DEFAULT '' CHECK (octet_length(service) <= 256),
    name          text NOT NULL DEFAULT '' CHECK (octet_length(name) <= 256),
    conversation  text NOT NULL DEFAULT '' CHECK (octet_length(conversation) <= 256),
    failed        boolean NOT NULL DEFAULT false,
    started_at    timestamptz NOT NULL,
    ended_at      timestamptz NOT NULL,
    spans         integer NOT NULL DEFAULT 0,
    model_calls   integer NOT NULL DEFAULT 0,
    tool_calls    integer NOT NULL DEFAULT 0,
    errors        integer NOT NULL DEFAULT 0,
    input_tokens  bigint NOT NULL DEFAULT 0,
    output_tokens bigint NOT NULL DEFAULT 0,
    created_at    timestamptz NOT NULL DEFAULT now(),
    cost_micros   bigint NOT NULL DEFAULT 0,
    unpriced_calls integer NOT NULL DEFAULT 0,
    settle_at     timestamptz,
    root_seen     boolean NOT NULL DEFAULT false,
    loop_tool     text,
    loop_repeats  integer,
    loop_calls    integer,
    updated_at    timestamptz,
    failed_at     timestamptz,
    loop_at       timestamptz,
    PRIMARY KEY (account_id, trace_id)
);
CREATE TABLE agent_trace_spans (
    account_id    uuid NOT NULL,
    trace_id      uuid NOT NULL,
    span_id       text NOT NULL CHECK (span_id ~ '^[0-9a-f]{16}$'),
    parent_id     text NOT NULL DEFAULT '' CHECK (parent_id ~ '^([0-9a-f]{16})?$'),
    name          text NOT NULL CHECK (octet_length(name) <= 256),
    kind          text NOT NULL CHECK (kind IN ('agent', 'model', 'tool', 'step')),
    agent         text NOT NULL DEFAULT '' CHECK (octet_length(agent) <= 256),
    provider      text NOT NULL DEFAULT '' CHECK (octet_length(provider) <= 256),
    model         text NOT NULL DEFAULT '' CHECK (octet_length(model) <= 256),
    tool          text NOT NULL DEFAULT '' CHECK (octet_length(tool) <= 256),
    failed        boolean NOT NULL DEFAULT false,
    error_type    text NOT NULL DEFAULT '' CHECK (octet_length(error_type) <= 256),
    started_at    timestamptz NOT NULL,
    ended_at      timestamptz NOT NULL,
    input_tokens  bigint NOT NULL DEFAULT 0,
    output_tokens bigint NOT NULL DEFAULT 0,
    cached_tokens bigint NOT NULL DEFAULT 0,
    cost_micros   bigint,
    PRIMARY KEY (account_id, trace_id, span_id),
    FOREIGN KEY (account_id, trace_id) REFERENCES agent_traces (account_id, trace_id) ON DELETE CASCADE
);
CREATE TABLE agent_trace_span_contents (
    account_id       uuid NOT NULL,
    trace_id         uuid NOT NULL,
    span_id          text NOT NULL,
    input            text NOT NULL DEFAULT '' CHECK (octet_length(input) <= 32768),
    input_truncated  boolean NOT NULL DEFAULT false,
    output           text NOT NULL DEFAULT '' CHECK (octet_length(output) <= 32768),
    output_truncated boolean NOT NULL DEFAULT false,
    error            text NOT NULL DEFAULT '' CHECK (octet_length(error) <= 32768),
    created_at       timestamptz NOT NULL DEFAULT now(),
    loop_key         text NOT NULL DEFAULT '',
    PRIMARY KEY (account_id, trace_id, span_id),
    FOREIGN KEY (account_id, trace_id, span_id) REFERENCES agent_trace_spans (account_id, trace_id, span_id) ON DELETE CASCADE
);
CREATE TABLE agent_trace_scores (
    account_id uuid NOT NULL,
    trace_id   uuid NOT NULL,
    name       text NOT NULL CHECK (name ~ '^[a-z0-9][a-z0-9_-]{0,63}$'),
    source     text NOT NULL CHECK (source IN ('api', 'auto')),
    rater      text NOT NULL DEFAULT '' CHECK (char_length(rater) <= 128),
    value      double precision NOT NULL CHECK (value >= 0 AND value <= 1),
    comment    text NOT NULL DEFAULT '' CHECK (octet_length(comment) <= 4096),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, trace_id, name, source, rater),
    FOREIGN KEY (account_id, trace_id) REFERENCES agent_traces (account_id, trace_id) ON DELETE CASCADE
);
CREATE TABLE agent_trace_scoring (
    account_id     uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    agent          text NOT NULL CHECK (octet_length(agent) BETWEEN 1 AND 256),
    integration_id uuid NOT NULL,
    scoring        jsonb NOT NULL,
    updated_at     timestamptz NOT NULL DEFAULT now(),
    rubric_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, agent)
);
CREATE TABLE agent_trace_gradings (
    account_id      uuid NOT NULL,
    trace_id        uuid NOT NULL,
    agent           text NOT NULL CHECK (octet_length(agent) BETWEEN 1 AND 256),
    state           text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'done', 'skipped', 'failed')),
    reason          text CHECK (reason IS NULL OR char_length(reason) BETWEEN 1 AND 64),
    attempts        integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    claimed_until   timestamptz,
    claimed_at      timestamptz,
    next_attempt_at timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now(),
    finished_at     timestamptz,
    PRIMARY KEY (account_id, trace_id),
    FOREIGN KEY (account_id, trace_id) REFERENCES agent_traces (account_id, trace_id) ON DELETE CASCADE,
    CONSTRAINT agent_trace_gradings_finished_check CHECK ((finished_at IS NULL) = (state = 'pending')),
    CONSTRAINT agent_trace_gradings_why_check CHECK ((reason IS NOT NULL) = (state IN ('skipped', 'failed')))
);
CREATE TABLE agent_trace_scoring_days (
    account_id       uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    agent            text NOT NULL,
    day              date NOT NULL,
    graded           integer NOT NULL DEFAULT 0 CHECK (graded >= 0),
    spent_millicents bigint NOT NULL DEFAULT 0 CHECK (spent_millicents >= 0),
    PRIMARY KEY (account_id, agent, day)
);
