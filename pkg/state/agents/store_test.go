package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	account = "11111111-1111-1111-1111-111111111111"
	other   = "22222222-2222-2222-2222-222222222222"
	// testOrg is an organization's resource namespace (ADR-20261203195815).
	testOrg   = "99999999-9999-9999-9999-999999999999"
	tenant    = "33333333-3333-3333-3333-333333333333"
	suspended = "44444444-4444-4444-4444-444444444444"
	foreign   = "55555555-5555-5555-5555-555555555555" // a tenant of the other account
)

// open applies the agent migration over minimal accounts and tenants tables,
// so the store runs against the real constraints without the full schema.
func open(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := pgtest.Open(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `CREATE TABLE accounts (id uuid PRIMARY KEY, plan text NOT NULL DEFAULT 'pro',
			status text NOT NULL DEFAULT 'active', suspended_reason text, abuse_hold_at timestamptz, abuse_hold_reason text,
			overage_cap_cents bigint);
		CREATE TABLE account_spend_cap_holds (account_id uuid PRIMARY KEY, month date NOT NULL, cap_cents bigint NOT NULL,
			observed_cents bigint NOT NULL, reached_at timestamptz NOT NULL DEFAULT now());
		-- ADR-20270101150000: admission also reads the owner's budget holds.
		CREATE TABLE financial_budget_policies (id uuid PRIMARY KEY, account_id uuid NOT NULL, revision bigint NOT NULL,
			spec jsonb NOT NULL, deleted_at timestamptz);
		CREATE TABLE financial_budget_stops (id uuid PRIMARY KEY, account_id uuid NOT NULL, policy_id uuid NOT NULL, revision bigint NOT NULL,
			period_start timestamptz NOT NULL, period_end timestamptz NOT NULL, requested_at timestamptz NOT NULL,
			drain_deadline timestamptz NOT NULL, resume_rule text NOT NULL, payload jsonb NOT NULL);
		CREATE TABLE account_abuse_strikes (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, account_id uuid NOT NULL,
			reason text NOT NULL, app_id uuid, struck_at timestamptz NOT NULL);
		CREATE TABLE idempotency_keys (key text NOT NULL, account_id uuid NOT NULL,
			response_status integer NOT NULL, response_body bytea NOT NULL, created_at timestamptz NOT NULL DEFAULT now(),
			PRIMARY KEY (account_id, key));
		CREATE TABLE orgs (id uuid PRIMARY KEY, plan text NOT NULL DEFAULT 'pro', personal_org boolean NOT NULL DEFAULT false,
			personal_owner_account_id uuid, deleted_pending boolean NOT NULL DEFAULT false,
			status text NOT NULL DEFAULT 'active', suspended_reason text, abuse_hold_at timestamptz, abuse_hold_reason text,
			overage_cap_cents bigint, updated_at timestamptz NOT NULL DEFAULT now());
		CREATE TABLE api_keys (id uuid PRIMARY KEY, account_id uuid NOT NULL, org_id uuid NOT NULL,
			scopes text[] NOT NULL, status text NOT NULL DEFAULT 'active', expires_at timestamptz, label text);
		CREATE TABLE runtime_config_entries (config_key text NOT NULL, scope text NOT NULL, scope_id text NOT NULL,
			effective_value jsonb, PRIMARY KEY (config_key,scope,scope_id));
		CREATE TABLE resource_namespaces (id uuid PRIMARY KEY);
		CREATE TABLE platform_tenants (id uuid PRIMARY KEY, account_id uuid NOT NULL REFERENCES accounts(id), status text NOT NULL,
			UNIQUE (account_id, id), name text NOT NULL DEFAULT 'Acme', external_ref text NOT NULL DEFAULT gen_random_uuid()::text,
			updated_at timestamptz NOT NULL DEFAULT now());
		CREATE TABLE platform_tenant_plans (id uuid PRIMARY KEY, account_id uuid NOT NULL, currency text NOT NULL DEFAULT 'USD');
		CREATE TABLE platform_tenant_rate_cards (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), account_id uuid NOT NULL, platform_tenant_id uuid NOT NULL,
			currency text NOT NULL, unit text NOT NULL DEFAULT 'request', effective_from timestamptz NOT NULL, created_at timestamptz NOT NULL DEFAULT now());
		CREATE TABLE platform_tenant_plan_assignments (tenant_id uuid NOT NULL, plan_id uuid NOT NULL, effective_from timestamptz NOT NULL,
			created_at timestamptz NOT NULL DEFAULT now());
		CREATE TABLE platform_tenant_spend_caps (platform_tenant_id uuid PRIMARY KEY, capped boolean NOT NULL DEFAULT false, month_start timestamptz);
		CREATE TABLE platform_tenant_overdue_holds (platform_tenant_id uuid PRIMARY KEY);
		CREATE TABLE platform_tenant_statements (id uuid PRIMARY KEY);
		CREATE TABLE platform_tenant_credit_grants (id uuid PRIMARY KEY);
		CREATE TABLE outbound_integrations (id uuid PRIMARY KEY, account_id uuid NOT NULL REFERENCES accounts(id),
			enabled boolean NOT NULL DEFAULT true, owner_kind text NOT NULL DEFAULT 'operator', ai_provider text,
			name text NOT NULL DEFAULT '', origin text NOT NULL DEFAULT 'https://api.openai.com');
		CREATE TABLE agent_contexts (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), account_id uuid NOT NULL, name text NOT NULL, deleted_at timestamptz);
		CREATE TABLE agent_run_contexts (run_id uuid PRIMARY KEY, account_id uuid NOT NULL, context_id uuid NOT NULL,
			requested_version integer, version_id uuid, pinned_at timestamptz, created_at timestamptz NOT NULL DEFAULT now());
		CREATE TABLE github_installations (account_id uuid NOT NULL, installation_id bigint NOT NULL,
			sealed_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (account_id, installation_id));
		CREATE TABLE app_webhooks (id uuid PRIMARY KEY, account_id uuid NOT NULL, scope text NOT NULL DEFAULT 'app',
			enabled boolean NOT NULL DEFAULT true, event_filter text[] NOT NULL DEFAULT '{}', platform_tenant_id uuid,
			CONSTRAINT app_webhooks_scope_chk CHECK (true OR (cardinality(event_filter) <= 8) OR event_filter <@ ARRAY['agent_run.finished'::text] OR event_filter <@ ARRAY['platform_tenant.statement.finalized'::text]));
		CREATE TABLE dead_letter_events (source text NOT NULL, source_id uuid NOT NULL, event_payload jsonb NOT NULL);
		CREATE TABLE app_webhook_deliveries (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), webhook_id uuid NOT NULL, app_id uuid,
			account_id uuid NOT NULL, event text NOT NULL, payload jsonb NOT NULL, source_event_id uuid,
			status text NOT NULL DEFAULT 'pending');
		CREATE TABLE object_buckets (id uuid PRIMARY KEY, account_id uuid NOT NULL, app_id uuid NOT NULL, state text NOT NULL DEFAULT 'ready',
			name text NOT NULL DEFAULT '', scope text NOT NULL DEFAULT 'default');
		CREATE TABLE platform_mail_agent_run_observations (delivery_id uuid PRIMARY KEY, account_id uuid NOT NULL, disposition text NOT NULL);
		CREATE TABLE workflow_runs (id uuid PRIMARY KEY, app_id uuid, resume_count integer NOT NULL DEFAULT 0, platform_tenant_id uuid, status text NOT NULL,
			workflow_name text NOT NULL DEFAULT '', definition_snapshot jsonb NOT NULL DEFAULT '{}', finished_at timestamptz,
			scheduled_for timestamptz NOT NULL DEFAULT now());
		ALTER TABLE workflow_runs ADD COLUMN operation_id uuid, ADD COLUMN cancelled_at timestamptz, ADD COLUMN updated_at timestamptz NOT NULL DEFAULT now(), ADD COLUMN last_error text, ADD COLUMN create_idempotency_key text;
		CREATE TABLE workflow_steps (run_id uuid NOT NULL, step_name text NOT NULL, status text NOT NULL, input jsonb, output jsonb, error text,
			started_at timestamptz, finished_at timestamptz, next_retry_at timestamptz);
		CREATE TABLE workflow_event_receipts (run_id uuid, outbox_id bigint NOT NULL);
		CREATE TABLE workflow_events (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), run_id uuid NOT NULL, event_name text NOT NULL,
			payload jsonb NOT NULL DEFAULT '{}', received_at timestamptz NOT NULL DEFAULT now());
		CREATE TABLE managed_realtime_endpoints (id uuid PRIMARY KEY, account_id uuid, app_id uuid, enabled boolean DEFAULT true);
		CREATE TABLE scenario_test_action_policies (app_id uuid);
		CREATE TABLE events (actor text, kind text, subject uuid, data jsonb);
		CREATE TABLE notification_channels (id uuid PRIMARY KEY, account_id uuid NOT NULL);
		CREATE TABLE jobs (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), account_id uuid NOT NULL, status text NOT NULL DEFAULT 'active',
			image_ref text, image_storage_key text, image_materialization_status text NOT NULL DEFAULT 'pending', image_materialization_error text);
		CREATE TABLE job_runs (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), job_id uuid NOT NULL, account_id uuid NOT NULL,
			tasks integer NOT NULL DEFAULT 1, aggregate_status text NOT NULL DEFAULT 'queued');
		CREATE TABLE job_tasks (run_id uuid NOT NULL, task_index integer NOT NULL DEFAULT 0, status text NOT NULL DEFAULT 'queued', instance_id uuid,
			lease_token text, lease_expires_at timestamptz, PRIMARY KEY (run_id, task_index));
		CREATE TABLE apps (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), account_id uuid NOT NULL, slug text NOT NULL,
			status text NOT NULL DEFAULT 'active', org_id uuid, preview_of_slug text, sandbox_template boolean NOT NULL DEFAULT false, service_address_index integer, deleted_at timestamptz, delete_grace_until timestamptz);
		CREATE TABLE app_issues (id uuid PRIMARY KEY, app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE);
		CREATE TABLE layer_artifact_retention (storage_key text PRIMARY KEY, state text NOT NULL DEFAULT 'retained');
		CREATE TABLE deployments (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), app_id uuid NOT NULL, status text NOT NULL,
			error text, rootfs_key text NOT NULL DEFAULT '', serving_ended_at timestamptz, deleted_at timestamptz, created_at timestamptz NOT NULL DEFAULT now(),
			scope text NOT NULL DEFAULT 'default', traffic_percent integer NOT NULL DEFAULT 0, rollout_state text NOT NULL DEFAULT 'pending');
		CREATE TABLE inbound_webhook_endpoints (id uuid PRIMARY KEY, app_id uuid NOT NULL, account_id uuid NOT NULL, name text NOT NULL, provider text NOT NULL);
		CREATE TABLE workflow_webhook_bindings (endpoint_id uuid PRIMARY KEY, workflow_name text NOT NULL);
		CREATE TABLE compute_node_db_logins (login text PRIMARY KEY, node_name text NOT NULL);
		CREATE TABLE stored_workflows (app_id uuid NOT NULL, name text NOT NULL, draft jsonb NOT NULL, published jsonb);`); err != nil {
		t.Fatal(err)
	}
	// The sandbox pin trigger reuses the production layer retention fence.
	retention, err := migrations.FS.ReadFile("20261004095153116_clone_layer_artifact_retention.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, fence, ok := strings.Cut(string(retention), "CREATE OR REPLACE FUNCTION require_retained_layer_artifact")
	if !ok {
		t.Fatal("layer retention migration lacks its reference fence")
	}
	fence, _, _ = strings.Cut(fence, "CREATE OR REPLACE FUNCTION guard_deployment_layer_artifacts")
	if _, err := pool.Exec(ctx, "CREATE OR REPLACE FUNCTION require_retained_layer_artifact"+fence); err != nil {
		t.Fatalf("apply layer reference fence: %v", err)
	}
	for _, name := range agentMigrations {
		raw, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		up, _, _ := strings.Cut(string(raw), "-- +goose Down")
		if _, err := pool.Exec(ctx, up); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}
	// Persistent sessions (ADR-20261122132055): the first is NO TRANSACTION,
	// so each runs statement by statement as goose runs it.
	for _, name := range []string{"20261126171607100_sandbox_sessions_persistent.sql", "20261126171607200_sandbox_session_captures.sql",
		"20261126171607300_sandbox_volumes.sql", "20261127074004247_sandbox_session_forks.sql", "20261128170918790_sandbox_storage_hours.sql",
		"20261201173507100_sandbox_tcp_public_ports.sql",
		// ADR-20261128180713: browser profiles, then the HTTP actions API.
		"20261130084554100_sandbox_browser_profiles.sql", "20261130084554200_sandbox_browser_profiles_idx.sql",
		"20261130084554300_sandbox_actions_api.sql", "20261130084554400_sandbox_actions_api_idx.sql",
		"20261130084554500_sandbox_actions_api_validate.sql", "20261130084554600_sandbox_browser_profiles_validate.sql",
		"20261130084554700_sandbox_storage_hours_browser_profiles.sql", "20261130084554800_sandbox_storage_hours_browser_profiles_validate.sql",
		"20261201164451100_sandbox_browser_recordings.sql", "20261226005632100_sandbox_recording_keys.sql", "20261201164451200_sandbox_storage_hours_browser_recordings.sql", "20261213140400255_sandbox_storage_sweeps.sql", "20261214110257100_sandbox_storage_billing_periods.sql", "20261214180902100_sandbox_storage_billing_progress.sql",
		"20261201164451300_sandbox_storage_hours_browser_recordings_validate.sql",
		"20261202085353100_sandbox_sessions_desktop.sql",
		"20261202085353200_sandbox_actions_desktop.sql", "20261202085353300_sandbox_actions_desktop_validate.sql",
		// ADR-20261202083459: browser challenges, egress proxies.
		"20261203080756100_sandbox_browser_challenges.sql", "20261203080756200_sandbox_egress_proxies.sql",
		"20261203101757100_sandbox_browser_challenge_channels.sql",
		// ADR-20261124075005 amendment 10: desktop profiles.
		"20261204070303100_sandbox_desktop_profiles.sql", "20261204070303200_sandbox_desktop_profiles_validate.sql",
		// ADR-20261203195815: organization profiles and session caps.
		"20261204101334100_sandbox_browser_org_profiles_caps.sql", "20261205121410100_sandbox_session_locale.sql",
		// ADR-20261205144118: browser viewport and device.
		"20261205203354100_sandbox_session_device.sql",
		// ADR-20261124075005 amendment 9 (kind CHECK v4), then ADR-20261206083500:
		// browser network capture (kind CHECK v5, browser_capture_bodies).
		"20261203092001501_sandbox_actions_desktop_tree.sql", "20261203092010122_sandbox_actions_desktop_tree_validate.sql",
		"20261206084319100_sandbox_browser_capture.sql", "20261206084319200_sandbox_browser_capture_validate.sql",
		// ADR-20261206152828: browser dialogs.
		"20261206152828100_sandbox_browser_dialogs.sql", "20261206152828200_sandbox_browser_dialogs_validate.sql",
		"20261206202656100_sandbox_cli_apps.sql", "20261206202656200_sandbox_cli_authorization.sql",
		"20261206202656300_sandbox_app_read_boundaries.sql", "20261206202656400_sandbox_app_read_backfill.sql",
		"20261206202656500_sandbox_protected_storage.sql", "20261206202656600_sandbox_protected_storage_indexes.sql",
		"20261206202656700_sandbox_profile_app_read_backfill.sql",
		"20261208094833100_sandbox_jobs.sql",
		"20261208094833400_sandbox_job_template_build.sql",
		"20261208094833800_sandbox_source_unpacked_size.sql",
		// ADR-20261206194509: storage state kinds (kind CHECK v6).
		"20261208090000100_sandbox_browser_storage_state.sql", "20261208090000200_sandbox_browser_storage_state_validate.sql",
		// ADR-20261207200000: gregale_sandbox exec kinds (kind CHECK v7).
		"20261208091358100_sandbox_exec_actions.sql", "20261208091358200_sandbox_exec_actions_validate.sql",
		// ADR-20261124075005 amendment 23: desktop_steps (kind CHECK v8).
		"20261208100512100_sandbox_desktop_steps.sql", "20261208100512200_sandbox_desktop_steps_validate.sql",
		// ADR-20261207161113 §1: docker on sandbox sessions.
		"20261208163339100_sandbox_docker.sql",
		// ADR-20261124075005 amendment 25: desktop_find_text (kind CHECK v9).
		"20261209161822100_sandbox_desktop_find_text.sql", "20261209161822200_sandbox_desktop_find_text_validate.sql",
		// ADR-20261208072512: pdf kind (kind CHECK v10) and kept PDFs.
		"20261209180000100_sandbox_browser_pdf.sql", "20261209180000200_sandbox_browser_pdf_validate.sql",
		// ADR-20261208174206: brokered credentials on sandbox sessions.
		"20261209235620100_sandbox_credentials.sql", "20261209235620200_sandbox_credentials_validate.sql",
		// ADR-20261122132055 memory delta amendment: capture delta bases.
		"20261210095318100_sandbox_capture_delta_base.sql",
		// ADR-20261209153953: creator key, budget charges.
		"20261210135403100_sandbox_session_creator_key.sql", "20261210135403200_sandbox_session_creator_key_index.sql",
		// ADR-20261209153953 amendment 1: close reasons.
		"20261210204129100_sandbox_session_close_reason.sql", "20261210204129200_sandbox_session_close_reason_validate.sql",
		// ADR-20261209094558 §1: checkpoints.
		"20261211072955100_sandbox_checkpoints.sql", "20261211072955200_sandbox_checkpoints_validate.sql",
		// ADR-20261209094558 §2: named volumes.
		"20261211072955300_sandbox_named_volumes.sql",
		// ADR-20261227150000 §4: private volumes of forks.
		"20261228004452100_sandbox_fork_volumes.sql", "20261228004452200_sandbox_fork_volumes_index.sql",
		// ADR-20261228053000: rollback and file uploads.
		"20261229094248100_sandbox_volume_uploads.sql", "20261229094248200_sandbox_volume_uploads_validate.sql",
		"20261230105348100_sandbox_volume_file_edits.sql", "20261230105348200_sandbox_volume_file_edits_validate.sql",
		// ADR-20261228093500: volumes of apps, deployments and jobs.
		"20261231120532100_app_volumes.sql", "20261231120532200_deployment_volumes.sql",
		"20261231120532300_job_volumes.sql", "20261231120532400_job_run_volumes.sql",
		// ADR-20261209094558 amendment 1: owner acceptance of older volume versions.
		"20261215075646100_sandbox_volume_resume_accept.sql",
		// ADR-20261124075005 amendment 26: desktop_choose_file (kind CHECK v11).
		"20261210152323100_sandbox_desktop_choose_file.sql", "20261210152323200_sandbox_desktop_choose_file_validate.sql",
		// ADR-20261210094342: live network revisions.
		"20261211091145100_sandbox_network_revision.sql", "20261211091145200_sandbox_network_revision_validate.sql",
		// ADR-20261210083758: extract kind and sandbox_extractions.
		"20261211163609100_sandbox_browser_extract.sql", "20261211163609200_sandbox_browser_extract_validate.sql",
		// Kind CHECK v12: both kinds the two v11 migrations added.
		"20261211191342100_sandbox_actions_kind_v12.sql", "20261211191342200_sandbox_actions_kind_v12_validate.sql",
		// ADR-20261124075005 amendment 27: desktop_request_help, desktop_type_secret (kind CHECK v13).
		"20261211195818100_sandbox_desktop_help_type_secret.sql", "20261211195818200_sandbox_desktop_help_type_secret_validate.sql",
		"20261211195818300_sandbox_desktop_help_challenges.sql", "20261211195818400_sandbox_desktop_help_challenges_validate.sql",
		// ADR-20261211201414: drag and check (kind CHECK v14).
		"20261213211424100_sandbox_browser_form_actions.sql", "20261213211424200_sandbox_browser_form_actions_validate.sql",
		// ADR-20261214102716: browser request rules (kind CHECK v15).
		"20261215162504100_sandbox_browser_request_rules.sql", "20261215162504200_sandbox_browser_request_rules_validate.sql",
		// ADR-20261213183141: the run token creating a session.
		"20261216064421100_agent_runaway_guardrails.sql",
		// ADR-20261215080439: computer-use runs and desktop_help_status (kind CHECK v16).
		"20261216191258100_sandbox_desktop_runs.sql", "20261216191258200_sandbox_desktop_runs_validate.sql",
		// Kind CHECK v17: the artifact actions.
		"20261217122042090_agent_artifact_actions.sql", "20261217122042100_agent_artifact_actions_validate.sql",
		// ADR-20261213134629 §7: whether a session VM has IPv6 egress.
		"20261219140324100_sandbox_network_ipv6.sql",
		"20261219195938010_sandbox_job_cache_entries.sql",
		"20261219195938020_sandbox_job_definitions.sql",
		"20261219195938030_sandbox_job_waiters.sql",
		"20261219195938040_sandbox_workflow_stages.sql",
		"20261219195938050_sandbox_pipeline_plans.sql",
		"20261219195938060_sandbox_pipeline_attempts.sql",
		"20261219195938070_sandbox_pipeline_reuse.sql",
		"20261219195938080_sandbox_pipeline_dispatch.sql",
		"20261219195938110_sandbox_pipeline_capacity.sql",
		"20261219195938120_sandbox_pipeline_daily_usage.sql",
		"20261219195938130_sandbox_cache_policies.sql",
		"20261219195938140_sandbox_job_definition_drafts.sql",
		"20261219195938150_sandbox_job_definition_protection.sql",
		"20261219195938160_sandbox_job_definition_publications.sql",
		"20261220145917100_sandbox_static_egress.sql",
		// ADR-20261223224611: saved jobs on pull requests.
		"20261224090133100_sandbox_job_pull_request_triggers.sql",
		"20261224132350032_sandbox_job_pull_request_runs.sql",
		"20261224143726254_sandbox_job_pull_request_checks.sql",
		"20261225103616366_sandbox_job_push_triggers.sql",
		"20261225145148856_sandbox_job_schedules.sql",
		"20261225155219680_sandbox_job_matrix.sql",
		"20261225165643438_sandbox_job_pipelines.sql",
		"20261227072625576_sandbox_job_trigger_changes.sql",
		"20261227080357100_sandbox_job_trigger_merge_result.sql",
		"20261227133409100_sandbox_job_failure_emails.sql",
		"20261230072853100_sandbox_job_trigger_secrets.sql",
		// ADR-20261027090016 amendment 4: a run's gateway tool calls.
		"20261221110913100_agent_run_sandbox_task_calls.sql",
		// Amendment 4, rollout step 5: the sessions a run opens.
		"20261221110913200_agent_run_sandbox_sessions.sql",
		// ADR-20261218142233: sandbox tools, their calls and grants; disk-only checkpoint boots.
		"20261221232534100_sandbox_tools.sql",
		"20261223095508100_sandbox_tool_spend.sql", "20261223095508200_sandbox_tool_calls_unsettled.sql",
		// ADR-20261128180713 §4: a session's agents may type into payment frames.
		"20261222073826100_sandbox_browser_payment_frames.sql", "20261224110200100_sandbox_session_lifetime.sql",
		"20261225202438100_sandbox_port_allowed_ips.sql",
		"20261228030022100_sandbox_preview_domains.sql",
		// ADR-20261202083459 amendment 1: request_help (kind CHECK v18).
		"20261223172339100_sandbox_browser_help.sql", "20261223172339200_sandbox_browser_help_validate.sql",
		// ADR-20261223120000: agents released with an app.
		"20261223202430200_agents_as_code.sql", "20261223202430300_agent_versions_spec_digest_idx.sql",
		"20261223202430500_agent_dev_runs.sql", "20261223202430600_agent_release_tests.sql",
		"20261223202430700_agent_dev_run_checks.sql", "20261223202430800_agent_images.sql",
		// ADR-20261224213000: conversations.
		"20261225155208100_agent_conversations.sql", "20261228043124100_agent_conversation_questions.sql", "20261229073511100_agent_conversation_files.sql", "20261229073511200_agent_conversation_files_validate.sql",
		// ADR-20261223120000 §11: gradual rollouts. Not at the end, where every branch adds its own.
		"20261226012107100_agent_rollouts.sql", "20261226012107200_agent_runs_version_idx.sql", "20261226012107300_agent_runs_version_fixed.sql",
		// ADR-20261226200000 §3: agents written in code.
		"20270101092000100_agent_code_versions.sql", "20270101092000200_agent_version_egress.sql",
		// ADR-20261223130000: private app calls and session groups.
		"20261224200711100_sandbox_private_access.sql",
		// ADR-20261226073706: connectors to a customer's network.
		"20261228030022200_sandbox_connectors.sql",
		// ADR-20261230130000: a connector ticket may be an agent run's.
		"20270101204933100_agent_private_access.sql",
		// ADR-20261228185458: the sandbox traffic log.
		"20261230085523100_sandbox_traffic.sql",
		"20270102073616100_sandbox_private_calls.sql",
		"20261231205127100_sandbox_network_policies.sql",
		"20270101071451593_sandbox_mcp.sql",
		// ADR-20261202083459 amendment 2: type_secret (kind CHECK v19).
		"20261224202511400_sandbox_browser_type_secret.sql", "20261224202511500_sandbox_browser_type_secret_validate.sql",
		// ADR-20261128180713 §2 amendment 1: warn before deleting an unused profile.
		"20261225100958100_sandbox_profile_expiry_notice.sql",
		// ADR-20261223213000: a session's OIDC identity.
		"20261225022833100_sandbox_session_identity.sql",
		// ADR-20261225073835: a run's claim reads the mission task it works on.
		"20261227143718200_agent_mission_task_records.sql", "20261228200232100_agent_mission_files.sql", "20261230115026100_agent_team_versions.sql", "20261230115026200_agent_mission_teams.sql",
		"20261225125553100_sandbox_browser_runs.sql", "20261225125553200_sandbox_browser_runs_validate.sql",
		// ADR-20261224190100: checked results, GitHub results, budget stops.
		"20261225144905100_agent_run_results.sql", "20261227213909714_agent_run_mission_refusal.sql",
		// ADR-20261224185300: filesystem pauses.
		"20261225215120100_sandbox_filesystem_pause.sql", "20261225215120200_sandbox_filesystem_pause_validate.sql",
		// ADR-20261223230500 §6: a browser run in one call.
		"20261225223134100_sandbox_browser_run_one_call.sql",
		// ADR-20261226103000: OpenTelemetry destinations and their queue.
		"20261227143748100_sandbox_telemetry_export.sql",
		// ADR-20261226090000: browser recipes and the runs that repeat them.
		"20261226161953100_sandbox_browser_recipes.sql",
		// ADR-20261226110000: batches and schedules of browser runs.
		"20261226161953200_sandbox_browser_run_batches.sql",
		// ADR-20261226130000: signed browser requests.
		"20261226195912100_sandbox_browser_signed_requests.sql",
		// ADR-20261222121500 amendment 4: OpenTelemetry destinations.
		"20261227163245100_agent_trace_destinations.sql",
		// ADR-20261224200000: session names and the expiry warning.
		"20261227090410100_sandbox_names_and_expiring.sql", "20261227090410400_sandbox_names_open_index.sql",
		// ADR-20261222164500 amendment 9: customers' files, conversations and events.
		"20261227145927100_agent_offer_files_chat.sql", "20261227145927200_agent_offer_files_chat_validate.sql",
		"20261227145927300_agent_customer_webhooks.sql", "20261227145927400_agent_customer_webhooks_validate.sql",
		// ADR-20261225075804: apps that connect to sessions.
		"20261227225632100_sandbox_private_callers.sql", "20261227225632200_sandbox_protected_save_tenants.sql",
		"20261228010000100_agent_public_page.sql",
		// ADR-20261227171500: a session's own paused retention.
		"20261228185438100_sandbox_paused_retention.sql", "20261228185438200_sandbox_paused_retention_validate.sql",
		// ADR-20261215080439 amendment 8: files a desktop run leaves (kind CHECK v21).
		"20261228185910100_sandbox_desktop_run_files.sql", "20261228185910200_sandbox_desktop_run_files_validate.sql",
		// ADR-20261222121500 amendment 5: claims, versions and grants read the loops.
		"20261229130249100_agent_run_loops.sql", "20261229130249200_agent_run_loops_validate.sql", "20261229130249400_agent_run_callers.sql", "20261229130249500_agent_run_scores.sql", "20261229130249600_agent_external_traces.sql",
		"20261229164000100_sandbox_desktop_run_input_files_batches.sql", "20261229164000200_sandbox_desktop_run_input_files_batches_validate.sql",
		"20270101184203123_sandbox_desktop_run_goal_reached.sql", "20270101184204123_sandbox_desktop_run_goal_reached_validate.sql",
		"20261229191105100_agent_customer_ratings.sql", "20261229191105200_agent_customer_ratings_source.sql",
		// ADR-20261225110748: outcome checks.
		"20261230081624100_agent_outcome_checks.sql", "20261230081624200_agent_runs_live_v2_idx.sql", "20261231090000100_agent_outcome_check_kinds.sql",
		// ADR-20261224213000 amendment 7: conversation events.
		"20261231090227100_agent_conversation_webhooks.sql", "20261231090227200_agent_conversation_webhooks_validate.sql",
		// ADR-20261230092924: failed checks and charge disputes.
		"20261231120408100_agent_offer_failed_checks.sql", "20261231120408200_agent_charge_disputes.sql", "20261231120408300_agent_charge_disputes_validate.sql",
		// ADR-20261222121500 amendment 8: automatic scores and score rules.
		"20261231194239100_agent_run_scoring.sql", "20261231194239200_agent_rollout_scores.sql",
		"20270101090500100_agent_widgets.sql", "20270101090500200_agent_widgets_validate.sql", "20270101090500300_agent_conversation_visitors.sql",
	} {
		raw, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := pgtest.ExecMigration(ctx, t, pool, string(raw), true); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO accounts VALUES ($1), ($2)`, account, other); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO orgs (id, plan) VALUES ($1, 'scale')`, testOrg); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO resource_namespaces VALUES ($1), ($2), ($3)`, testOrg, account, other); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO platform_tenants VALUES ($1, $4, 'active'), ($2, $4, 'suspended'), ($3, $5, 'active')`,
		tenant, suspended, foreign, account, other); err != nil {
		t.Fatal(err)
	}
	return pool
}

// agentMigrations are the agent migrations, in order.
var agentMigrations = []string{"20261029093503390_agent_runs.sql", "20261029093510563_agent_run_execution.sql",
	"20261029093517736_agent_run_model_access.sql", "20261029093524909_agent_run_checkout.sql", "20261029093538256_agent_deliveries.sql", "20261029093545429_agent_delivery_destinations.sql", "20261029093606948_agent_run_workflow_steps.sql",
	"20261030205907043_agent_version_pause_during_model_calls.sql",
	"20261031122245453_agent_run_usage.sql", "20261031215544747_agent_callback_revocations.sql",
	"20261102075456168_agent_run_callbacks.sql", "20261110153935524_sandbox_sessions.sql",
	"20261110153935557_sandbox_workspace_snapshots.sql", "20261110153935586_sandbox_ports.sql",
	"20261110153935627_sandbox_session_images.sql", "20261110153935666_sandbox_templates.sql",
	"20261110153935695_sandbox_session_templates.sql", "20261110153935721_sandbox_session_usage.sql",
	"20261112074016981_agent_github_subscriptions.sql", "20261117075028100_sandbox_sessions_browser.sql",
	"20261117075028200_sandbox_tasks.sql", "20261117075028300_sandbox_actions.sql",
	"20261117084816832_sandbox_action_screenshots.sql",
	"20261117164722100_sandbox_egress_policies.sql", "20261117164722200_sandbox_session_domains.sql",
	"20261119101645200_sandbox_sessions_placed_node.sql", "20261119124526531_agent_capability_policy.sql",
	"20261119125548984_agent_run_capability_ledger.sql", "20261119171603970_agent_run_approvals.sql", "20261120021243382_agent_run_approval_deadline_credit.sql",
	"20261217122042010_agent_event_subscriptions.sql", "20261217122042020_agent_platform_events.sql",
	"20261217122042030_capture_agent_platform_events.sql", "20261217122042040_agent_handoffs.sql",
	"20261217122042050_agent_human_inputs.sql", "20261217122042060_agent_resource_locks.sql",
	"20261222084955100_agent_run_taint.sql", "20261222163611100_agent_run_timeline.sql", "20261223201003100_agent_run_content.sql", "20261223201003300_agent_run_workspaces.sql",
	"20261226230600100_agent_run_memories.sql", "20261226230600200_agent_run_memory_jobs.sql", "20261226230600300_agent_run_failure_explanations.sql",
	"20261223191826010_agent_missions.sql",
	"20261224201203200_agent_offers.sql", "20261224201203300_platform_tenant_model_keys.sql", "20261224201203600_agent_customer_starts.sql",
	"20261224201203800_agent_page_sessions.sql", "20261225193535100_agent_run_restarts.sql",
	"20261226074231100_agent_offer_trials_connections.sql", "20261226074231200_agent_offer_trials_connections_validate.sql",
	"20261226074231400_agent_customer_schedules.sql",
	// ADR-20261223090000: reading a run looks up its issue.
	"20261223135145100_agent_run_issues.sql", "20261223135145200_agent_run_issue_erasure.sql", "20261227200529100_agent_run_issue_fixes.sql", "20261227200529200_agent_run_issue_fixes_validate.sql",
	"20261227122333100_agent_run_checkpoints.sql", "20270101095547100_agent_run_saved_checkouts.sql", "20261228001103100_agent_run_fanouts.sql",
	"20261229160546100_agent_run_fanout_stopped.sql", "20261229160546200_agent_run_fanout_stopped_validate.sql", "20261229160546300_agent_run_fanout_stopped_swap.sql",
	"20261230100526100_agent_run_fanout_chosen.sql",
	// ADR-20261227160000.
	"20261228052600100_agent_long_runs.sql", "20261228052600200_agent_long_runs_validate.sql", "20261228052600300_agent_run_caller_calls.sql", "20261228052600600_agent_prompt_fixes.sql",
	// ADR-20261228090000.
	"20261229101647100_agent_tool_rules.sql", "20261229101647200_agent_tool_rules_validate.sql"}

func spec() agents.VersionSpec {
	return agents.VersionSpec{Harness: agents.Harness{Preset: "codex"}, PromptTemplate: "Triage {{event.title}}", TimeoutSec: 300}
}

var roomy = agents.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096, FanoutMax: 8}

func admit(t *testing.T, s *agents.Store, a agents.Admission) agents.Run {
	t.Helper()
	if a.AccountID == "" {
		a.AccountID = account
	}
	if a.Agent == "" {
		a.Agent = "triage"
	}
	if a.Trigger == "" {
		a.Trigger = "api"
	}
	if a.Limits == (agents.AdmitLimits{}) {
		a.Limits = roomy
	}
	run, _, err := s.AdmitRun(context.Background(), a)
	if err != nil {
		t.Fatalf("admit: %v", err)
	}
	return run
}

func TestAgentsAndVersions(t *testing.T) {
	s := agents.New(open(t))
	ctx := context.Background()
	agent, v1, err := s.CreateAgent(ctx, account, "triage", "PR triage", spec(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if agent.LatestVersion != 1 || v1.Version != 1 || v1.Harness.Preset != "codex" || v1.Harness.Models == nil {
		t.Fatalf("created %+v %+v", agent, v1)
	}
	if _, _, err := s.CreateAgent(ctx, account, "triage", "", spec(), 2); !errors.Is(err, agents.ErrNameTaken) {
		t.Fatalf("duplicate name: %v", err)
	}
	if _, _, err := s.CreateAgent(ctx, other, "triage", "", spec(), 2); err != nil {
		t.Fatalf("names are per account: %v", err)
	}
	if _, _, err := s.CreateAgent(ctx, account, "review", "", spec(), 2); err != nil {
		t.Fatal(err)
	}
	var limit *agents.LimitError
	if _, _, err := s.CreateAgent(ctx, account, "third", "", spec(), 2); !errors.As(err, &limit) || limit.Limit != "AgentsPerAccount" || limit.Observed != 2 {
		t.Fatalf("agent limit: %v", err)
	}

	policy := &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilityWebFetch, Mode: api.AgentCapabilityAllow}},
		Budgets: &api.AgentCapabilityBudgets{ToolCalls: 40}}
	image := agents.VersionSpec{Harness: agents.Harness{Image: "ghcr.io/acme/agent:1.4", Run: []string{"agent", "{prompt}"},
		Models: map[string]string{"openai": "OPENAI_BASE_URL"}}, PromptTemplate: "Go", RAMMB: 2048, TimeoutSec: 600,
		CapabilityPolicy: policy}
	agent, v2, err := s.AddVersion(ctx, account, "triage", image, 2)
	if err != nil {
		t.Fatal(err)
	}
	if agent.LatestVersion != 2 || v2.Version != 2 || v2.Harness.Image == "" || v2.Harness.Models["openai"] != "OPENAI_BASE_URL" || v2.RAMMB != 2048 {
		t.Fatalf("version 2: %+v %+v", agent, v2)
	}
	// ADR-20261027090016 amendment 1: the policy round-trips; a version
	// without one reads back none.
	if got, err := s.Version(ctx, account, "triage", 2); err != nil || !reflect.DeepEqual(got.CapabilityPolicy, policy) {
		t.Fatalf("version 2 policy: %+v %v", got.CapabilityPolicy, err)
	}
	if v1.CapabilityPolicy != nil {
		t.Fatalf("version 1 has a policy: %+v", v1.CapabilityPolicy)
	}
	if _, _, err := s.AddVersion(ctx, account, "triage", spec(), 2); !errors.As(err, &limit) || limit.Limit != "AgentVersionsPerAgent" {
		t.Fatalf("version limit: %v", err)
	}
	got, err := s.Version(ctx, account, "triage", 1)
	if err != nil || got.Harness.Preset != "codex" || got.PromptTemplate != "Triage {{event.title}}" {
		t.Fatalf("version 1 is immutable: %+v %v", got, err)
	}
	if _, err := s.Version(ctx, other, "triage", 2); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account's version: %v", err)
	}
	// Versions are int4: a number past it used to wrap, so 1<<32+1 read version 1.
	for _, n := range []int{1<<32 + 1, 1 << 31, 0, -1} {
		if got, err := s.Version(ctx, account, "triage", n); !errors.Is(err, agents.ErrNotFound) {
			t.Fatalf("version %d: got %+v, %v; want not found", n, got, err)
		}
	}
	list, err := s.Agents(ctx, account, "", 10)
	if err != nil || len(list) != 2 || list[0].Name != "review" || list[1].Name != "triage" {
		t.Fatalf("list: %+v %v", list, err)
	}
	if page, _ := s.Agents(ctx, account, "review", 10); len(page) != 1 || page[0].Name != "triage" {
		t.Fatalf("page after review: %+v", page)
	}
}

func TestVersionConstraints(t *testing.T) {
	s := agents.New(open(t))
	ctx := context.Background()
	if _, _, err := s.CreateAgent(ctx, account, "triage", "", spec(), 10); err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]agents.VersionSpec{
		"preset and image":  {Harness: agents.Harness{Preset: "codex", Image: "x:1"}, PromptTemplate: "p", TimeoutSec: 10},
		"neither":           {PromptTemplate: "p", TimeoutSec: 10},
		"unknown preset":    {Harness: agents.Harness{Preset: "aider"}, PromptTemplate: "p", TimeoutSec: 10},
		"image without run": {Harness: agents.Harness{Image: "x:1"}, PromptTemplate: "p", TimeoutSec: 10},
		"odd size":          {Harness: agents.Harness{Preset: "codex"}, PromptTemplate: "p", RAMMB: 700, TimeoutSec: 10},
		"empty prompt":      {Harness: agents.Harness{Preset: "codex"}, TimeoutSec: 10},
		"long timeout":      {Harness: agents.Harness{Preset: "codex"}, PromptTemplate: "p", TimeoutSec: 28_801},
	} {
		if _, _, err := s.AddVersion(ctx, account, "triage", v, 10); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, _, err := s.CreateAgent(ctx, account, "Bad_Name", "", spec(), 10); err == nil {
		t.Error("invalid name accepted")
	}
}

func TestAdmitRun(t *testing.T) {
	s := agents.New(open(t))
	ctx := context.Background()
	if _, _, err := s.CreateAgent(ctx, account, "triage", "", spec(), 10); err != nil {
		t.Fatal(err)
	}
	prompt := "look at PR 7"
	run := admit(t, s, agents.Admission{TenantID: tenant, DedupeKey: "pr-7", Prompt: &prompt, Inputs: json.RawMessage(`{"pr":7}`)})
	if run.State != agents.StateQueued || run.AgentName != "triage" || run.AgentVersion != 1 || run.TenantID != tenant ||
		run.TimeoutSec != 300 || run.RAMMB != 0 || *run.Prompt != prompt || run.Attempt != 1 || run.Terminal() {
		t.Fatalf("admitted %+v", run)
	}
	again, existing, err := s.AdmitRun(ctx, agents.Admission{AccountID: account, Agent: "triage", Trigger: "api", TenantID: tenant,
		DedupeKey: "pr-7", Limits: roomy})
	if err != nil || !existing || again.ID != run.ID {
		t.Fatalf("dedupe: %+v %v %v", again, existing, err)
	}
	own := admit(t, s, agents.Admission{DedupeKey: "pr-7"})
	if own.ID == run.ID || own.TenantID != "" {
		t.Fatalf("the seller's own key is separate from the tenant's: %+v", own)
	}
	if _, existing, _ := s.AdmitRun(ctx, agents.Admission{AccountID: account, Agent: "triage", Trigger: "api", DedupeKey: "pr-7", Limits: roomy}); !existing {
		t.Fatal("a tenantless dedupe key matches itself")
	}

	var limit *agents.LimitError
	for name, tc := range map[string]struct {
		a    agents.Admission
		want error
		lim  string
	}{
		"unknown agent":     {a: agents.Admission{Agent: "nope"}, want: agents.ErrNotFound},
		"unknown version":   {a: agents.Admission{Version: 9}, want: agents.ErrNotFound},
		"unknown tenant":    {a: agents.Admission{TenantID: "66666666-6666-6666-6666-666666666666"}, want: agents.ErrTenantNotFound},
		"foreign tenant":    {a: agents.Admission{TenantID: foreign}, want: agents.ErrTenantNotFound},
		"suspended tenant":  {a: agents.Admission{TenantID: suspended}, want: agents.ErrTenantInactive},
		"timeout over plan": {a: agents.Admission{Limits: agents.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 60, RAMMBMax: 4096}}, lim: "AgentRunTimeoutMaxSec"},
		"daily runs":        {a: agents.Admission{Limits: agents.AdmitLimits{RunsPerDay: 2, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}}, lim: "AgentRunsPerDay"},
		"queued runs":       {a: agents.Admission{Limits: agents.AdmitLimits{RunsPerDay: 100, QueuedMax: 2, TimeoutMaxSec: 3600, RAMMBMax: 4096}}, lim: "AgentRunQueuedPerAccount"},
		"free plan":         {a: agents.Admission{Limits: agents.AdmitLimits{}}, lim: "AgentRunTimeoutMaxSec"},
	} {
		a := tc.a
		a.AccountID, a.Trigger = account, "api"
		if a.Agent == "" {
			a.Agent = "triage"
		}
		if a.Limits == (agents.AdmitLimits{}) && name != "free plan" {
			a.Limits = roomy
		}
		_, _, err := s.AdmitRun(ctx, a)
		switch {
		case tc.lim != "":
			if !errors.As(err, &limit) || limit.Limit != tc.lim {
				t.Errorf("%s: %v, want limit %s", name, err, tc.lim)
			}
		case !errors.Is(err, tc.want):
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	if _, _, err := s.AdmitRun(ctx, agents.Admission{AccountID: other, Agent: "triage", Trigger: "api", Limits: roomy}); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account's agent: %v", err)
	}
	if _, err := s.Run(ctx, other, run.ID); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account's run: %v", err)
	}
	if _, err := s.Run(ctx, account, "not-a-uuid"); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("malformed run id: %v", err)
	}
}

func TestAdmitRunRAMOverPlan(t *testing.T) {
	s := agents.New(open(t))
	ctx := context.Background()
	big := spec()
	big.RAMMB = 4096
	if _, _, err := s.CreateAgent(ctx, account, "triage", "", big, 10); err != nil {
		t.Fatal(err)
	}
	var limit *agents.LimitError
	_, _, err := s.AdmitRun(ctx, agents.Admission{AccountID: account, Agent: "triage", Trigger: "api",
		Limits: agents.AdmitLimits{RunsPerDay: 10, QueuedMax: 10, TimeoutMaxSec: 3600, RAMMBMax: 2048}})
	if !errors.As(err, &limit) || limit.Limit != "AgentRunRAMMBMax" || limit.Observed != 4096 {
		t.Fatalf("ram over plan: %v", err)
	}
}

// TestAdmitRunConcurrentQueueBound is the ADR-20261027090010 invariant that admission
// never exceeds the account's queue bound, however many admissions race.
func TestAdmitRunConcurrentQueueBound(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	if _, _, err := s.CreateAgent(ctx, account, "triage", "", spec(), 10); err != nil {
		t.Fatal(err)
	}
	limits := agents.AdmitLimits{RunsPerDay: 100, QueuedMax: 5, TimeoutMaxSec: 3600, RAMMBMax: 4096}
	var wg sync.WaitGroup
	var mu sync.Mutex
	admitted := 0
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := s.AdmitRun(ctx, agents.Admission{AccountID: account, Agent: "triage", Trigger: "api", Limits: limits}); err == nil {
				mu.Lock()
				admitted++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	var queued int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_runs WHERE state='queued'`).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	if admitted != 5 || queued != 5 {
		t.Fatalf("admitted %d, queued %d, want 5", admitted, queued)
	}
}

func TestCancelAndDelete(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	if _, _, err := s.CreateAgent(ctx, account, "triage", "", spec(), 10); err != nil {
		t.Fatal(err)
	}
	queued := admit(t, s, agents.Admission{})
	started := admit(t, s, agents.Admission{})
	done := admit(t, s, agents.Admission{})
	if _, err := pool.Exec(ctx, `UPDATE agent_runs SET state='running', started_at=now(), running_at=now() WHERE id=$1`, started.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_runs SET state='succeeded', finished_at=now() WHERE id=$1`, done.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAgent(ctx, account, "triage"); !errors.Is(err, agents.ErrBusy) {
		t.Fatalf("delete with live runs: %v", err)
	}

	run, err := s.CancelRun(ctx, account, queued.ID)
	if err != nil || run.State != agents.StateCancelled || run.FinishedAt == nil || run.OutcomeCode != "cancelled" {
		t.Fatalf("cancel queued: %+v %v", run, err)
	}
	if run, err = s.CancelRun(ctx, account, queued.ID); err != nil || run.State != agents.StateCancelled {
		t.Fatalf("cancel twice: %+v %v", run, err)
	}
	if run, err = s.CancelRun(ctx, account, started.ID); err != nil || run.State != agents.StateRunning || run.CancelRequestedAt == nil {
		t.Fatalf("cancel running: %+v %v", run, err)
	}
	if _, err = s.CancelRun(ctx, account, done.ID); !errors.Is(err, agents.ErrFinished) {
		t.Fatalf("cancel finished: %v", err)
	}
	if _, err = s.CancelRun(ctx, other, started.ID); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("cancel another account's run: %v", err)
	}

	if _, err := pool.Exec(ctx, `UPDATE agent_runs SET state='cancelled', finished_at=now() WHERE id=$1`, started.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAgent(ctx, account, "triage"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, _, err := s.Agent(ctx, account, "triage"); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("deleted agent still readable: %v", err)
	}
	if run, err := s.Run(ctx, account, done.ID); err != nil || run.AgentName != "triage" {
		t.Fatalf("a deleted agent's runs stay readable: %+v %v", run, err)
	}
	if _, _, err := s.CreateAgent(ctx, account, "triage", "", spec(), 10); err != nil {
		t.Fatalf("a deleted agent's name is free again: %v", err)
	}
}

func TestRunListing(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	for _, name := range []string{"triage", "review"} {
		if _, _, err := s.CreateAgent(ctx, account, name, "", spec(), 10); err != nil {
			t.Fatal(err)
		}
	}
	var ids []string
	for i := range 5 {
		a := agents.Admission{}
		if i%2 == 1 {
			a.Agent, a.TenantID = "review", tenant
		}
		ids = append(ids, admit(t, s, a).ID)
	}
	all, err := s.Runs(ctx, account, agents.RunFilter{Limit: 10})
	if err != nil || len(all) != 5 || all[0].ID != ids[4] || all[4].ID != ids[0] {
		t.Fatalf("newest first: %v", err)
	}
	page, err := s.Runs(ctx, account, agents.RunFilter{Limit: 2, Before: &all[1]})
	if err != nil || len(page) != 2 || page[0].ID != ids[2] || page[1].ID != ids[1] {
		t.Fatalf("page: %+v %v", page, err)
	}
	for name, tc := range map[string]struct {
		f    agents.RunFilter
		want int
	}{
		"agent":         {agents.RunFilter{Agent: "review", Limit: 10}, 2},
		"tenant":        {agents.RunFilter{TenantID: tenant, Limit: 10}, 2},
		"state":         {agents.RunFilter{State: agents.StateQueued, Limit: 10}, 5},
		"no such state": {agents.RunFilter{State: agents.StateRunning, Limit: 10}, 0},
		"no such agent": {agents.RunFilter{Agent: "nope", Limit: 10}, 0},
	} {
		got, err := s.Runs(ctx, account, tc.f)
		if err != nil || len(got) != tc.want {
			t.Errorf("%s: %d runs (%v), want %d", name, len(got), err, tc.want)
		}
	}
	if got, _ := s.Runs(ctx, other, agents.RunFilter{Limit: 10}); len(got) != 0 {
		t.Fatalf("another account lists %d runs", len(got))
	}
}

func TestRunStateConstraints(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	if _, _, err := s.CreateAgent(ctx, account, "triage", "", spec(), 10); err != nil {
		t.Fatal(err)
	}
	run := admit(t, s, agents.Admission{})
	for name, sql := range map[string]string{
		"unknown state":             `UPDATE agent_runs SET state='paused' WHERE id=$1`,
		"terminal without finish":   `UPDATE agent_runs SET state='failed' WHERE id=$1`,
		"finish while not terminal": `UPDATE agent_runs SET finished_at=now() WHERE id=$1`,
		"lease without expiry":      `UPDATE agent_runs SET lease_token='t' WHERE id=$1`,
		"inputs not an object":      `UPDATE agent_runs SET inputs='[]' WHERE id=$1`,
	} {
		if _, err := pool.Exec(ctx, sql, run.ID); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// adr: 20261222121500 — amendment 6: a trace leads to the run it belongs to
// and to the runs its requests started, in its own account only.
func TestRunsOfTrace(t *testing.T) {
	s := agents.New(open(t))
	ctx := context.Background()
	if _, _, err := s.CreateAgent(ctx, account, "triage", "", spec(), 10); err != nil {
		t.Fatal(err)
	}
	caller := &agents.TraceContext{TraceID: "4bf92f3577b34da6a3ce929d0e0e4736", SpanID: "00f067aa0ba902b7"}
	started, plain := admit(t, s, agents.Admission{Caller: caller}), admit(t, s, agents.Admission{})
	if started.Caller == nil || *started.Caller != *caller || plain.Caller != nil {
		t.Fatalf("callers %+v and %+v", started.Caller, plain.Caller)
	}
	for _, tc := range []struct {
		name, account, trace string
		want                 string
		started              bool
	}{
		{"the caller's trace", account, caller.TraceID, started.ID, true},
		{"the run's own trace", account, strings.ReplaceAll(plain.ID, "-", ""), plain.ID, false},
		{"another account, caller", other, caller.TraceID, "", false},
		{"another account, own", other, strings.ReplaceAll(plain.ID, "-", ""), "", false},
		{"an unknown trace", account, "0af7651916cd43dd8448eb211c80319c", "", false},
	} {
		runs, err := s.RunsOfTrace(ctx, tc.account, tc.trace, 10)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if tc.want == "" {
			if len(runs) != 0 {
				t.Errorf("%s: found %+v", tc.name, runs)
			}
			continue
		}
		if len(runs) != 1 || runs[0].ID != tc.want || runs[0].Started != tc.started || runs[0].Agent != "triage" || runs[0].State != agents.StateQueued {
			t.Errorf("%s: %+v", tc.name, runs)
		}
	}
}
