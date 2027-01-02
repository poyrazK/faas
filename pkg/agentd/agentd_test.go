// adr: 20261027090010, 20261027090014
package agentd_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// account differs from pkg/state/agents' fixtures: the per-account advisory
// lock is cluster-wide, so packages sharing a test cluster must not share it.
const account = "a9e17d00-0000-4000-8000-000000000001"

func openStore(t *testing.T) (*pgxpool.Pool, *agentstore.Store) {
	t.Helper()
	pool := pgtest.Open(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `CREATE TABLE accounts (id uuid PRIMARY KEY, plan text NOT NULL DEFAULT 'pro',
			status text NOT NULL DEFAULT 'active', suspended_reason text, abuse_hold_at timestamptz, overage_cap_cents bigint);
		CREATE TABLE account_spend_cap_holds (account_id uuid PRIMARY KEY, month date NOT NULL, cap_cents bigint NOT NULL,
			observed_cents bigint NOT NULL, reached_at timestamptz NOT NULL DEFAULT now());
		CREATE TABLE idempotency_keys (key text NOT NULL, account_id uuid NOT NULL,
			response_status integer NOT NULL, response_body bytea NOT NULL, created_at timestamptz NOT NULL DEFAULT now(),
			PRIMARY KEY (account_id, key));
		CREATE TABLE orgs (id uuid PRIMARY KEY, plan text NOT NULL DEFAULT 'pro', personal_org boolean NOT NULL DEFAULT false,
			status text NOT NULL DEFAULT 'active', suspended_reason text, deleted_pending boolean NOT NULL DEFAULT false, abuse_hold_at timestamptz,
			overage_cap_cents bigint);
		CREATE TABLE resource_namespaces (id uuid PRIMARY KEY);
		CREATE TABLE platform_tenants (id uuid PRIMARY KEY, account_id uuid NOT NULL REFERENCES accounts(id), status text NOT NULL,
			UNIQUE (account_id, id));
		CREATE TABLE platform_tenant_plans (id uuid PRIMARY KEY, account_id uuid NOT NULL, currency text NOT NULL DEFAULT 'USD');
		CREATE TABLE platform_tenant_rate_cards (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), account_id uuid NOT NULL, platform_tenant_id uuid NOT NULL,
			currency text NOT NULL, unit text NOT NULL DEFAULT 'request', effective_from timestamptz NOT NULL, created_at timestamptz NOT NULL DEFAULT now());
		CREATE TABLE platform_tenant_statements (id uuid PRIMARY KEY);
		CREATE TABLE platform_tenant_credit_grants (id uuid PRIMARY KEY);
		CREATE TABLE outbound_integrations (id uuid PRIMARY KEY, account_id uuid NOT NULL REFERENCES accounts(id),
			enabled boolean NOT NULL DEFAULT true, owner_kind text NOT NULL DEFAULT 'operator', ai_provider text, origin text NOT NULL DEFAULT 'https://api.openai.com');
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
		CREATE TABLE object_buckets (id uuid PRIMARY KEY, account_id uuid NOT NULL, app_id uuid NOT NULL, state text NOT NULL DEFAULT 'ready');
		CREATE TABLE api_keys (id uuid PRIMARY KEY, account_id uuid NOT NULL, org_id uuid NOT NULL,
			scopes text[] NOT NULL, status text NOT NULL DEFAULT 'active', expires_at timestamptz, label text);
		CREATE TABLE platform_mail_agent_run_observations (delivery_id uuid PRIMARY KEY, account_id uuid NOT NULL, disposition text NOT NULL);
		CREATE TABLE workflow_runs (id uuid PRIMARY KEY, status text NOT NULL);
		CREATE TABLE workflow_events (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), run_id uuid NOT NULL, event_name text NOT NULL);
		CREATE TABLE jobs (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), account_id uuid NOT NULL, status text NOT NULL DEFAULT 'active',
			image_ref text, image_storage_key text, image_materialization_status text NOT NULL DEFAULT 'pending', image_materialization_error text);
		CREATE TABLE job_runs (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), job_id uuid NOT NULL, account_id uuid NOT NULL,
			tasks integer NOT NULL DEFAULT 1, aggregate_status text NOT NULL DEFAULT 'queued');
		CREATE TABLE apps (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), account_id uuid NOT NULL, slug text NOT NULL, status text NOT NULL DEFAULT 'active', deleted_at timestamptz, delete_grace_until timestamptz);
		CREATE TABLE app_issues (id uuid PRIMARY KEY, app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE);
		CREATE TABLE layer_artifact_retention (storage_key text PRIMARY KEY, state text NOT NULL DEFAULT 'retained');
		CREATE TABLE deployments (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), app_id uuid NOT NULL, status text NOT NULL,
			error text, rootfs_key text NOT NULL DEFAULT '', serving_ended_at timestamptz, deleted_at timestamptz, created_at timestamptz NOT NULL DEFAULT now(),
			scope text NOT NULL DEFAULT 'default', traffic_percent integer NOT NULL DEFAULT 0, rollout_state text NOT NULL DEFAULT 'pending');
		CREATE TABLE agent_missions (id uuid PRIMARY KEY);
		CREATE TABLE managed_realtime_endpoints (id uuid PRIMARY KEY);`); err != nil {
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
	for _, name := range []string{"20261029093503390_agent_runs.sql", "20261029093510563_agent_run_execution.sql",
		"20261029093517736_agent_run_model_access.sql", "20261029093524909_agent_run_checkout.sql",
		// ADR-20261231160000: a checkout may name a branch.
		"20270102095536100_agent_checkout_branch.sql", "20270102095536200_agent_checkout_branch_validate.sql", "20270102095536300_agent_checkout_branch_swap.sql",
		"20261029093538256_agent_deliveries.sql", "20261029093545429_agent_delivery_destinations.sql", "20261029093606948_agent_run_workflow_steps.sql",
		"20261030205907043_agent_version_pause_during_model_calls.sql",
		"20261119124526531_agent_capability_policy.sql",
		"20261031122245453_agent_run_usage.sql", "20261110153935524_sandbox_sessions.sql",
		"20261110153935557_sandbox_workspace_snapshots.sql", "20261110153935586_sandbox_ports.sql",
		"20261110153935627_sandbox_session_images.sql", "20261110153935666_sandbox_templates.sql",
		"20261110153935695_sandbox_session_templates.sql", "20261110153935721_sandbox_session_usage.sql",
		"20261117075028100_sandbox_sessions_browser.sql", "20261117075028200_sandbox_tasks.sql",
		"20261117075028300_sandbox_actions.sql", "20261117084816832_sandbox_action_screenshots.sql",
		"20261117164722100_sandbox_egress_policies.sql", "20261117164722200_sandbox_session_domains.sql",
		"20261119101645200_sandbox_sessions_placed_node.sql", "20261119125548984_agent_run_capability_ledger.sql", "20261119171603970_agent_run_approvals.sql",
		"20261120021243382_agent_run_approval_deadline_credit.sql",
		"20261222084955100_agent_run_taint.sql", "20261222163611100_agent_run_timeline.sql", "20261223201003100_agent_run_content.sql", "20261223201003300_agent_run_workspaces.sql",
		"20261226230600100_agent_run_memories.sql", "20261226230600200_agent_run_memory_jobs.sql", "20261226230600300_agent_run_failure_explanations.sql",
		"20261224201203200_agent_offers.sql", "20261224201203300_platform_tenant_model_keys.sql", "20261224201203600_agent_customer_starts.sql",
		"20261225193535100_agent_run_restarts.sql", "20261227122333100_agent_run_checkpoints.sql", "20270101095547100_agent_run_saved_checkouts.sql", "20261228001103100_agent_run_fanouts.sql",
		"20261229160546100_agent_run_fanout_stopped.sql", "20261229160546200_agent_run_fanout_stopped_validate.sql", "20261229160546300_agent_run_fanout_stopped_swap.sql",
		"20261230100526100_agent_run_fanout_chosen.sql",
		// ADR-20261227160000.
		"20261228052600100_agent_long_runs.sql", "20261228052600200_agent_long_runs_validate.sql", "20261228052600300_agent_run_caller_calls.sql", "20261228052600600_agent_prompt_fixes.sql",
		// ADR-20261228090000.
		"20261229101647100_agent_tool_rules.sql", "20261229101647200_agent_tool_rules_validate.sql"} {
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
	for _, name := range []string{"20261225155208100_agent_conversations.sql", "20261228043124100_agent_conversation_questions.sql", "20261229073511100_agent_conversation_files.sql", "20261229073511200_agent_conversation_files_validate.sql", "20261223135145100_agent_run_issues.sql", "20261223135145200_agent_run_issue_erasure.sql", "20261227200529100_agent_run_issue_fixes.sql",
		"20261126171607100_sandbox_sessions_persistent.sql", "20261126171607200_sandbox_session_captures.sql",
		"20261126171607300_sandbox_volumes.sql", "20261127074004247_sandbox_session_forks.sql", "20261128170918790_sandbox_storage_hours.sql",
		"20261130084554100_sandbox_browser_profiles.sql", "20261130084554200_sandbox_browser_profiles_idx.sql",
		// ADR-20261128180713: the actions API's columns and kinds.
		"20261130084554300_sandbox_actions_api.sql", "20261130084554400_sandbox_actions_api_idx.sql",
		"20261130084554500_sandbox_actions_api_validate.sql",
		"20261130084554700_sandbox_storage_hours_browser_profiles.sql", "20261201164451100_sandbox_browser_recordings.sql", "20261226005632100_sandbox_recording_keys.sql",
		"20261201164451200_sandbox_storage_hours_browser_recordings.sql", "20261213140400255_sandbox_storage_sweeps.sql", "20261214110257100_sandbox_storage_billing_periods.sql",
		"20261202085353100_sandbox_sessions_desktop.sql",
		"20261202085353200_sandbox_actions_desktop.sql", "20261202085353300_sandbox_actions_desktop_validate.sql",
		// ADR-20261202083459: browser challenges, egress proxies.
		"20261203080756100_sandbox_browser_challenges.sql", "20261203080756200_sandbox_egress_proxies.sql",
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
		// ADR-20261124075005 amendment 21: claimable sessions notify.
		"20261207150631100_sandbox_session_claimable_notify.sql",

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
		// ADR-20261209153953: creator key, budget charges; amendment 1: close reasons.
		"20261210135403100_sandbox_session_creator_key.sql", "20261210135403200_sandbox_session_creator_key_index.sql",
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
		// ADR-20261206154100: session claims share dispatch turns with workflow stages.
		"20261219195938030_sandbox_job_waiters.sql",
		"20261219195938040_sandbox_workflow_stages.sql",
		"20261219195938110_sandbox_pipeline_capacity.sql",
		"20261220145917100_sandbox_static_egress.sql",
		// ADR-20261027090016 amendment 4: a run's gateway tool calls.
		"20261221110913100_agent_run_sandbox_task_calls.sql",
		// Amendment 4, rollout step 5: the sessions a run opens.
		"20261221110913200_agent_run_sandbox_sessions.sql",
		// ADR-20261218142233: sandbox tools; disk-only checkpoint boots.
		"20261221232534100_sandbox_tools.sql",
		// ADR-20261128180713 §4: a session's agents may type into payment frames.
		"20261222073826100_sandbox_browser_payment_frames.sql", "20261224110200100_sandbox_session_lifetime.sql",
		"20261225022833100_sandbox_session_identity.sql",
		// ADR-20261202083459 amendment 1: request_help (kind CHECK v18).
		"20261223172339100_sandbox_browser_help.sql", "20261223172339200_sandbox_browser_help_validate.sql",
		// ADR-20261223120000: agents released with an app.
		// §11: gradual rollouts. Not at the end, where every branch adds its own.
		"20261226012107100_agent_rollouts.sql", "20261226012107300_agent_runs_version_fixed.sql",
		"20261223202430200_agents_as_code.sql",
		"20261223202430500_agent_dev_runs.sql", "20261223202430600_agent_release_tests.sql",
		"20261223202430700_agent_dev_run_checks.sql", "20261223202430800_agent_images.sql",
		// ADR-20261223130000: private app calls and session groups.
		"20261224200711100_sandbox_private_access.sql",
		// ADR-20261202083459 amendment 2: type_secret (kind CHECK v19).
		"20261224202511400_sandbox_browser_type_secret.sql", "20261224202511500_sandbox_browser_type_secret_validate.sql",
		// ADR-20261225073835: a run's claim reads the mission task it works on.
		"20261227143718200_agent_mission_task_records.sql", "20261228200232100_agent_mission_files.sql", "20261230115026100_agent_team_versions.sql", "20261230115026200_agent_mission_teams.sql",
		// ADR-20261128180713 §2 amendment 1: warn before deleting an unused profile.
		"20261225100958100_sandbox_profile_expiry_notice.sql",
		"20261225125553100_sandbox_browser_runs.sql", "20261225125553200_sandbox_browser_runs_validate.sql",
		// ADR-20261224190100: checked results, GitHub results, budget stops.
		"20261225144905100_agent_run_results.sql", "20261227213909714_agent_run_mission_refusal.sql",
		// ADR-20261224185300: filesystem pauses.
		"20261225215120100_sandbox_filesystem_pause.sql", "20261225215120200_sandbox_filesystem_pause_validate.sql",
		// ADR-20261223230500 §6: a browser run in one call.
		"20261225223134100_sandbox_browser_run_one_call.sql",
		"20261226161953200_sandbox_browser_run_batches.sql",
		// ADR-20261226103000: OpenTelemetry destinations and their queue.
		"20261227143748100_sandbox_telemetry_export.sql",
		// ADR-20261226130000: signed browser requests.
		"20261226195912100_sandbox_browser_signed_requests.sql",
		// ADR-20261224200000: session names and the expiry warning.
		"20261227090410100_sandbox_names_and_expiring.sql", "20261227090410400_sandbox_names_open_index.sql",
		// ADR-20261222164500 amendment 9: customers' files, conversations and events.
		"20261227145927100_agent_offer_files_chat.sql", "20261227145927300_agent_customer_webhooks.sql",
		// ADR-20261225075804: apps that connect to sessions.
		"20261227225632100_sandbox_private_callers.sql", "20261227225632200_sandbox_protected_save_tenants.sql",
		"20261228010000100_agent_public_page.sql",
		// ADR-20261225220552, ADR-20261226073706: preview domains, and the private services a claim reads.
		"20261228030022100_sandbox_preview_domains.sql", "20261228030022200_sandbox_connectors.sql",
		// ADR-20261227171500: a session's own paused retention.
		"20261228185438100_sandbox_paused_retention.sql", "20261228185438200_sandbox_paused_retention_validate.sql",
		// ADR-20261215080439 amendment 8: files a desktop run leaves (kind CHECK v21).
		"20261228185910100_sandbox_desktop_run_files.sql", "20261228185910200_sandbox_desktop_run_files_validate.sql",
		// ADR-20261230130000: a connector ticket may be an agent run's.
		"20270101204933100_agent_private_access.sql",
		// ADR-20261228185458: the sandbox traffic log.
		"20261230085523100_sandbox_traffic.sql",
		// ADR-20270101075000: the history of private calls.
		"20270102073616100_sandbox_private_calls.sql",
		"20261231205127100_sandbox_network_policies.sql",
		"20270101071451593_sandbox_mcp.sql",
		// ADR-20261222121500 amendment 5: claims, versions and grants read the loops.
		"20261229130249100_agent_run_loops.sql", "20261229130249200_agent_run_loops_validate.sql", "20261229130249400_agent_run_callers.sql", "20261229130249500_agent_run_scores.sql", "20261229130249600_agent_external_traces.sql",
		"20261229164000100_sandbox_desktop_run_input_files_batches.sql", "20261229164000200_sandbox_desktop_run_input_files_batches_validate.sql",
		// ADR-20261226200000 §3: reading a version looks up its code.
		"20270101092000100_agent_code_versions.sql", "20270101092000200_agent_version_egress.sql",
		"20270101184203123_sandbox_desktop_run_goal_reached.sql", "20270101184204123_sandbox_desktop_run_goal_reached_validate.sql",
		// ADR-20261225110748: outcome checks.
		"20261230081624100_agent_outcome_checks.sql", "20261230081624200_agent_runs_live_v2_idx.sql",
		// ADR-20261229103500 §4: a checkout and files on one run.
		"20261230215024480_agent_run_checkout_with_files.sql",
		"20261231090000100_agent_outcome_check_kinds.sql",
		"20261231120408100_agent_offer_failed_checks.sql", "20261231120408200_agent_charge_disputes.sql",
		// ADR-20261222121500 amendment 8: automatic scores and score rules.
		"20261231194239100_agent_run_scoring.sql", "20261231194239200_agent_rollout_scores.sql",
		"20261224201203800_agent_page_sessions.sql", "20270101090500100_agent_widgets.sql", "20270101090500300_agent_conversation_visitors.sql",
	} {
		raw, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := pgtest.ExecMigration(ctx, t, pool, string(raw), true); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}
	// 20261130084554500, not applied here, drops the first kind CHECK; the
	// later kinds (extract, ADR-20261210083758) pass only the versioned one.
	if _, err := pool.Exec(ctx, `ALTER TABLE sandbox_actions DROP CONSTRAINT IF EXISTS sandbox_actions_kind_check`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO accounts (id) VALUES ($1)`, account); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO orgs (id, plan) VALUES ($1, 'scale')`, agentdTestOrg); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO resource_namespaces VALUES ($1), ($2)`, account, agentdTestOrg); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO github_installations (account_id, installation_id) VALUES ($1, 42)`, account); err != nil {
		t.Fatal(err)
	}
	return pool, agentstore.New(pool)
}

// queueRun defines an agent whose command names the fake schedd's script,
// and admits one run of it.
func queueRun(t *testing.T, s *agentstore.Store, script string) string {
	t.Helper()
	return queueRunWith(t, s, script, nil)
}

func queueRunWith(t *testing.T, s *agentstore.Store, script string, checkout *agentstore.Checkout) string {
	t.Helper()
	ctx := context.Background()
	spec := agentstore.VersionSpec{Harness: agentstore.Harness{Image: "ghcr.io/acme/agent:1", Run: []string{script, "{prompt}"}},
		PromptTemplate: "Triage {{inputs.title}}: {{prompt}}", RAMMB: 1024, TimeoutSec: 60}
	if _, _, err := s.CreateAgent(ctx, account, script, "", spec, 10); err != nil {
		t.Fatal(err)
	}
	prompt := "be brief"
	run, _, err := s.AdmitRun(ctx, agentstore.Admission{AccountID: account, Agent: script, Trigger: "api", Prompt: &prompt,
		Inputs: json.RawMessage(`{"title":"PR 7"}`), Checkout: checkout,
		Limits: agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
	if err != nil {
		t.Fatal(err)
	}
	return run.ID
}

// fakeSchedd scripts RunAgent by the run's first argument.
type fakeSchedd struct {
	scheddpb.UnimplementedScheddServer
	mu             sync.Mutex
	start          *scheddpb.AgentRunStart
	run            agentrunproto.Request
	proceededFirst bool
	// usage, when set, is sent after the output: before the result, or
	// before the error of the "drop-measured" script.
	usage *scheddpb.AgentRunUsage
	// running, when set, is called once the run proceeds; credit is the
	// first approval-wait credit the "wait-extend" script received.
	running func(runID string)
	credit  int64
	// workspace, when set, is what the guest saves for a run asked to keep
	// one; badWorkspace makes it report another digest.
	workspace    []byte
	badWorkspace bool
	// sinceCheckout makes it save only what changed since the checkout when
	// asked to; without it, it is a guest from before that.
	sinceCheckout bool
	// steps are the checkpoints the guest takes of a run asked for them;
	// lost ends the stream after them, without a result.
	steps []fakeStep
	lost  bool
	// result and files, when set, replace those of a run that succeeds.
	result json.RawMessage
	files  []agentrunproto.OutputFile
}

type fakeStep struct {
	agentrunproto.Checkpoint
	archive string
	cut     bool // the last chunk never comes
}

func (f *fakeSchedd) sendSteps(stream scheddpb.Schedd_RunAgentServer, sinceCheckout bool) {
	for _, s := range f.steps {
		s.FromCheckout = sinceCheckout && s.Step == 0
		if s.SHA256 == "" {
			sum := sha256.Sum256([]byte(s.archive))
			s.SHA256 = hex.EncodeToString(sum[:])
		}
		s.Bytes = int64(len(s.archive))
		head, _ := json.Marshal(s.Checkpoint)
		for _, out := range []*scheddpb.AgentRunOutput{{Stream: agentrunproto.StreamCheckpoint, Chunk: head},
			{Stream: agentrunproto.StreamCheckpointData, Chunk: []byte(s.archive[:2])}, {Stream: agentrunproto.StreamCheckpointData, Chunk: []byte(s.archive[2:])}} {
			if s.cut && string(out.Chunk) == s.archive[2:] {
				continue
			}
			_ = stream.Send(&scheddpb.AgentRunEvent{Frame: &scheddpb.AgentRunEvent_Output{Output: out}})
		}
	}
}

func (f *fakeSchedd) RunAgent(stream scheddpb.Schedd_RunAgentServer) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	var run agentrunproto.Request
	if err := json.Unmarshal(first.GetStart().GetRun(), &run); err != nil {
		return err
	}
	f.mu.Lock()
	f.start, f.run = first.GetStart(), run
	f.mu.Unlock()
	switch run.Command[0] {
	case "full":
		return status.Error(codes.ResourceExhausted, "no capacity")
	case "reject":
		return status.Error(codes.FailedPrecondition, "outside the plan")
	}
	if err := stream.Send(&scheddpb.AgentRunEvent{Frame: &scheddpb.AgentRunEvent_Placed{Placed: &scheddpb.AgentRunPlaced{Instance: "agent-" + run.RunID, NodeId: "agents-1"}}}); err != nil {
		return err
	}
	frame, err := stream.Recv()
	if err != nil || frame.GetProceed() == nil {
		return status.Error(codes.Aborted, "not told to proceed")
	}
	f.mu.Lock()
	f.proceededFirst = true
	running := f.running
	f.mu.Unlock()
	if running != nil {
		running(run.RunID)
	}
	if run.Command[0] == "drop" {
		return status.Error(codes.Unavailable, "vmmd went away")
	}
	_ = stream.Send(&scheddpb.AgentRunEvent{Frame: &scheddpb.AgentRunEvent_Booted{Booted: &scheddpb.AgentRunBooted{Method: "WAKE_COLD_BOOT", BootMs: 900}}})
	_ = stream.Send(&scheddpb.AgentRunEvent{Frame: &scheddpb.AgentRunEvent_Output{Output: &scheddpb.AgentRunOutput{Stream: "stdout", Chunk: []byte("working on " + run.Command[1])}}})
	if run.Command[0] == "leaky" {
		// A key split over two chunks of one line.
		for _, chunk := range []string{"\nkey AKIAQQQQQQQQ", "QQQQQQQQ found\n", "bye"} {
			_ = stream.Send(&scheddpb.AgentRunEvent{Frame: &scheddpb.AgentRunEvent_Output{Output: &scheddpb.AgentRunOutput{Stream: "stdout", Chunk: []byte(chunk)}}})
		}
	}
	if f.usage != nil {
		_ = stream.Send(&scheddpb.AgentRunEvent{Frame: &scheddpb.AgentRunEvent_Usage{Usage: f.usage}})
	}
	if run.Command[0] == "drop-measured" {
		return status.Error(codes.Unavailable, "vmmd went away")
	}
	result := agentrunproto.Result{Status: agentrunproto.StatusSucceeded, Result: json.RawMessage(`{"verdict":"ok"}`),
		Files: []agentrunproto.OutputFile{agentrunproto.NewOutputFile("report.md", []byte("# ok"))}}
	if f.result != nil {
		result.Result = f.result
	}
	if f.files != nil {
		result.Files = f.files
	}
	if run.Command[0] == "partial" {
		result.Status, result.ExitCode = agentrunproto.StatusTimedOut, 143
		if !run.PartialOutputs {
			result.Result, result.Files = nil, nil
		}
	}
	if run.Command[0] == "comment" {
		result.Result = json.RawMessage(`{"verdict":"ok","comment":"Looks good."}`)
	}
	if run.Command[0] == "wait-extend" {
		for {
			frame, err := stream.Recv()
			if err != nil {
				return status.Error(codes.Internal, "expected an extend")
			}
			if frame.GetExtend() != nil {
				f.mu.Lock()
				f.credit = frame.GetExtend().GetCreditMs()
				f.mu.Unlock()
				break
			}
		}
	}
	if run.Command[0] == "wait-cancel" {
		frame, err := stream.Recv()
		if err != nil || frame.GetCancel() == nil {
			return status.Error(codes.Internal, "expected a cancel")
		}
		exit := int32(143)
		result = agentrunproto.Result{Status: agentrunproto.StatusCancelled, ExitCode: exit}
	}
	sinceCheckout := f.sinceCheckout && run.Env[agentrunproto.SinceCheckoutEnv] == "1"
	if run.Checkpoints != nil {
		f.sendSteps(stream, sinceCheckout)
		if f.lost {
			return status.Error(codes.Unavailable, "vmmd went away")
		}
	}
	if run.KeepWorkspace != nil && len(f.workspace) > 0 {
		half := len(f.workspace) / 2
		for _, chunk := range [][]byte{f.workspace[:half], f.workspace[half:]} {
			_ = stream.Send(&scheddpb.AgentRunEvent{Frame: &scheddpb.AgentRunEvent_Output{Output: &scheddpb.AgentRunOutput{
				Stream: agentrunproto.StreamWorkspace, Chunk: chunk}}})
		}
		sum := sha256.Sum256(f.workspace)
		if f.badWorkspace {
			sum[0]++
		}
		result.Workspace = &agentrunproto.Workspace{SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(f.workspace)), Session: true, FromCheckout: sinceCheckout}
	}
	body, _ := json.Marshal(result)
	return stream.Send(&scheddpb.AgentRunEvent{Frame: &scheddpb.AgentRunEvent_Result{Result: &scheddpb.AgentRunResult{Result: body}}})
}

func newAgentd(t *testing.T, store agentd.Store, fake *fakeSchedd) *agentd.Agentd {
	t.Helper()
	return newAgentdWith(t, store, fake, func(*agentd.Config) {})
}

func newAgentdWith(t *testing.T, store agentd.Store, fake *fakeSchedd, tune func(*agentd.Config)) *agentd.Agentd {
	t.Helper()
	srv := grpc.NewServer()
	scheddpb.RegisterScheddServer(srv, fake)
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() { srv.Stop(); _ = lis.Close() })
	conn, err := grpc.NewClient("passthrough://bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	cfg := agentd.Config{Owner: "agentd-test", LeaseTTL: 300 * time.Millisecond, PollInterval: 10 * time.Millisecond}
	tune(&cfg)
	return agentd.New(store, scheddpb.NewScheddClient(conn), cfg, nil)
}

func runState(t *testing.T, s *agentstore.Store, id string) agentstore.Run {
	t.Helper()
	run, err := s.Run(context.Background(), account, id)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

// A run no node has room for does not pause the replica: the next account's
// run starts at once (ADR-20261027090010 §4).
func TestNoCapacityDoesNotPauseOtherAccounts(t *testing.T) {
	pool, store := openStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	other := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO accounts (id, plan) VALUES ($1, 'pro')`, other); err != nil {
		t.Fatal(err)
	}
	queueRun(t, store, "full")
	spec := agentstore.VersionSpec{Harness: agentstore.Harness{Image: "ghcr.io/acme/agent:1", Run: []string{"ok", "{prompt}"}},
		PromptTemplate: "{{prompt}}", RAMMB: 1024, TimeoutSec: 60}
	if _, _, err := store.CreateAgent(ctx, other, "ok", "", spec, 10); err != nil {
		t.Fatal(err)
	}
	prompt := "be brief"
	run, _, err := store.AdmitRun(ctx, agentstore.Admission{AccountID: other, Agent: "ok", Trigger: "api", Prompt: &prompt,
		Limits: agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
	if err != nil {
		t.Fatal(err)
	}
	// One slot, and a pause far longer than the test waits.
	a := newAgentdWith(t, store, &fakeSchedd{}, func(c *agentd.Config) { c.Concurrency, c.PollInterval = 1, time.Hour })
	loop := make(chan error, 1)
	go func() { loop <- a.Run(ctx) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		got, err := store.Run(ctx, other, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.State == agentstore.StateSucceeded {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the other account's run is %s behind one no node has room for", got.State)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-loop; err != nil {
		t.Fatal(err)
	}
}

func TestRunSucceeds(t *testing.T) {
	pool, store := openStore(t)
	fake := &fakeSchedd{}
	id := queueRun(t, store, "ok")
	if claimed, err := newAgentd(t, store, fake).ClaimOnce(context.Background()); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	run := runState(t, store, id)
	if run.State != agentstore.StateSucceeded || run.FinishedAt == nil {
		t.Fatalf("run %+v", run)
	}
	if !fake.proceededFirst || fake.start.GetRamMb() != 1024 || fake.start.GetVcpu() != 2 || fake.start.GetPlan() != "pro" {
		t.Fatalf("start %+v proceeded %v", fake.start, fake.proceededFirst)
	}
	if prompt := fake.run.Command[1]; prompt != "Triage PR 7: be brief" {
		t.Fatalf("rendered prompt %q", prompt)
	}
	out, err := store.RunOutputs(context.Background(), account, id)
	if err != nil || string(out.LogTail) != "working on Triage PR 7: be brief" || len(out.Files) != 1 || out.Files[0].Name != "report.md" {
		t.Fatalf("outputs %+v %v", out, err)
	}
	var node, instance string
	var boot int
	var budget int64
	if err := pool.QueryRow(context.Background(), `SELECT node_id, instance_id, boot_ms, ai_budget_millicents FROM agent_runs WHERE id=$1`, id).
		Scan(&node, &instance, &boot, &budget); err != nil || node != "agents-1" || instance != "agent-"+id || boot != 900 ||
		budget != api.AgentRunAIBudgetDefaultMillicents[api.PlanPro.PlanIndex()] {
		t.Fatalf("placement %q %q %d %d %v", node, instance, boot, budget, err)
	}
	relay := fake.start.GetRelay()
	if relay.GetLeaseToken() == "" || relay.GetAgentId() == "" || relay.GetAgentVersion() != 1 {
		t.Fatalf("relay identity %+v", relay)
	}
}

// adr: 20261027090010 amendment 2 — a run that did not succeed keeps what it
// left behind only with the switch, and still ends as it did.
func TestRunKeepsPartialOutputs(t *testing.T) {
	for _, on := range []bool{false, true} {
		_, store := openStore(t)
		fake := &fakeSchedd{}
		id := queueRun(t, store, "partial")
		a := newAgentdWith(t, store, fake, func(c *agentd.Config) { c.PartialOutputs = on })
		if claimed, err := a.ClaimOnce(context.Background()); err != nil || !claimed {
			t.Fatalf("claim %v %v", claimed, err)
		}
		if run := runState(t, store, id); run.State != agentstore.StateTimedOut || fake.run.PartialOutputs != on {
			t.Fatalf("switch %v: asked %v, run %+v", on, fake.run.PartialOutputs, run)
		}
		out, err := store.RunOutputs(context.Background(), account, id)
		if err != nil || (len(out.Result) > 0) != on || (len(out.Files) == 1) != on {
			t.Fatalf("switch %v: outputs %+v %v", on, out, err)
		}
	}
}

func TestRunOutcomesBeforeAndAfterPlacement(t *testing.T) {
	_, store := openStore(t)
	fake := &fakeSchedd{}
	a := newAgentd(t, store, fake)
	for script, want := range map[string]struct {
		state, outcome string
	}{
		"full":   {agentstore.StateQueued, ""},                 // nothing booted: back to the queue
		"reject": {agentstore.StateFailed, "rejected"},         // outside the plan
		"drop":   {agentstore.StateFailed, "transport_failed"}, // may have reached a VM: never replayed
	} {
		id := queueRun(t, store, script)
		if claimed, err := a.ClaimOnce(context.Background()); err != nil || !claimed {
			t.Fatalf("%s: claim %v %v", script, claimed, err)
		}
		run := runState(t, store, id)
		if run.State != want.state || run.OutcomeCode != want.outcome {
			t.Errorf("%s: %s %q, want %s %q", script, run.State, run.OutcomeCode, want.state, want.outcome)
		}
		if script == "full" {
			// Leave it queued but out of the way of the next claims.
			if _, err := store.CancelRun(context.Background(), account, id); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// A replica with metrics counts terminal states and requeues, times the
// start stages and the placed run, and reports the queue on each sweep tick.
func TestRunMetrics(t *testing.T) {
	_, store := openStore(t)
	reg := prometheus.NewRegistry()
	metrics, err := agentd.NewMetrics(reg)
	if err != nil {
		t.Fatal(err)
	}
	a := newAgentd(t, store, &fakeSchedd{}).WithMetrics(metrics)
	for _, script := range []string{"ok", "full", "reject"} {
		id := queueRun(t, store, script)
		if claimed, err := a.ClaimOnce(context.Background()); err != nil || !claimed {
			t.Fatalf("%s: claim %v %v", script, claimed, err)
		}
		if script == "full" {
			if _, err := store.CancelRun(context.Background(), account, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		name   string
		labels map[string]string
		want   float64
	}{
		{"agent_runs_total", map[string]string{"outcome": agentstore.StateSucceeded}, 1},
		{"agent_runs_total", map[string]string{"outcome": agentstore.StateFailed}, 1},
		{"agent_run_requeues_total", map[string]string{"cause": codes.ResourceExhausted.String()}, 1},
	} {
		if got := counterValue(t, reg, c.name, c.labels); got != c.want {
			t.Errorf("%s %v = %v, want %v", c.name, c.labels, got, c.want)
		}
	}
	// Three claims waited in the queue; one run was placed, booted and ran.
	for stage, want := range map[string]uint64{"queue": 3, "place": 1, "boot": 1} {
		if got := histogramCount(t, reg, "agent_run_start_seconds", map[string]string{"stage": stage}); got != want {
			t.Errorf("stage %s observed %d times, want %d", stage, got, want)
		}
	}
	if got := histogramCount(t, reg, "agent_run_duration_seconds", nil); got != 1 {
		t.Errorf("run duration observed %d times, want 1", got)
	}

	queueRun(t, store, "queued-only")
	if err := a.SweepOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := metricOf(t, reg, "agent_run_queue_depth", nil).GetGauge().GetValue(); got != 1 {
		t.Errorf("queue depth %v, want 1", got)
	}
	if got := metricOf(t, reg, "agent_run_queue_oldest_seconds", nil).GetGauge().GetValue(); got <= 0 || got > 60 {
		t.Errorf("oldest queued run waited %vs", got)
	}
}

// histogramCount is how many observations one histogram of a family holds.
func histogramCount(t *testing.T, reg *prometheus.Registry, name string, labels map[string]string) uint64 {
	t.Helper()
	return metricOf(t, reg, name, labels).GetHistogram().GetSampleCount()
}

// metricOf finds the series of a family in reg whose labels include labels.
func metricOf(t *testing.T, reg *prometheus.Registry, name string, labels map[string]string) *dto.Metric {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
	series:
		for _, m := range f.GetMetric() {
			for _, l := range m.GetLabel() {
				if v, ok := labels[l.GetName()]; ok && v != l.GetValue() {
					continue series
				}
			}
			return m
		}
	}
	t.Fatalf("no %s %v", name, labels)
	return nil
}

func TestCancelReachesARunningRun(t *testing.T) {
	_, store := openStore(t)
	fake := &fakeSchedd{}
	a := newAgentd(t, store, fake)
	id := queueRun(t, store, "wait-cancel")
	done := make(chan error, 1)
	go func() {
		_, err := a.ClaimOnce(context.Background())
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for runState(t, store, id).State != agentstore.StateRunning {
		if time.Now().After(deadline) {
			t.Fatal("run never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := store.CancelRun(context.Background(), account, id); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the cancel never reached the run")
	}
	if run := runState(t, store, id); run.State != agentstore.StateCancelled {
		t.Fatalf("run %+v", run)
	}
}

func TestSweepAndRunLoop(t *testing.T) {
	pool, store := openStore(t)
	fake := &fakeSchedd{}
	a := newAgentd(t, store, fake)
	stuck := queueRun(t, store, "ok")
	if _, err := pool.Exec(context.Background(), `UPDATE agent_runs SET state='running', started_at=now(), running_at=now(),
		lease_token='gone', lease_expires_at=now()-interval '1 second' WHERE id=$1`, stuck); err != nil {
		t.Fatal(err)
	}
	if err := a.SweepOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if run := runState(t, store, stuck); run.State != agentstore.StateFailed || run.OutcomeCode != "lease_lost" {
		t.Fatalf("expired running run %+v", run)
	}
	ids := []string{queueRun(t, store, "ok2"), queueRun(t, store, "ok3")}
	ctx, stop := context.WithCancel(context.Background())
	loop := make(chan error, 1)
	go func() { loop <- a.Run(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for _, id := range ids {
		for runState(t, store, id).State != agentstore.StateSucceeded {
			if time.Now().After(deadline) {
				t.Fatalf("run %s is %s", id, runState(t, store, id).State)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	stop()
	if err := <-loop; err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// adr: 20261224110000 — with restarts on, a run whose stream or lease is lost
// runs again as attempt 2, on another node if there is one, and the second
// loss ends it. One that acted outside its VM fails at once.
func TestLostRunsRestart(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	fake := &fakeSchedd{}
	reg := prometheus.NewRegistry()
	metrics, err := agentd.NewMetrics(reg)
	if err != nil {
		t.Fatal(err)
	}
	a := newAgentdWith(t, store, fake, func(c *agentd.Config) { c.RestartLostRuns = true }).WithMetrics(metrics)
	claim := func() {
		t.Helper()
		// A restarted run waits before its next start.
		if _, err := pool.Exec(ctx, `UPDATE agent_runs SET updated_at=now()-interval '1 hour' WHERE state='queued'`); err != nil {
			t.Fatal(err)
		}
		if claimed, err := a.ClaimOnce(ctx); err != nil || !claimed {
			t.Fatalf("claim %v %v", claimed, err)
		}
	}
	dropped := queueRun(t, store, "drop")
	claim()
	if fake.start.GetAttempt() != 1 || fake.start.GetAvoidNodeId() != "" {
		t.Fatalf("first start %+v", fake.start)
	}
	if run := runState(t, store, dropped); run.State != agentstore.StateQueued || run.Attempt != 2 {
		t.Fatalf("dropped run %+v", run)
	}
	claim()
	if fake.start.GetAttempt() != 2 || fake.start.GetAvoidNodeId() != "agents-1" {
		t.Fatalf("second start %+v", fake.start)
	}
	if run := runState(t, store, dropped); run.State != agentstore.StateFailed || run.OutcomeCode != agentstore.LostTransport {
		t.Fatalf("run dropped twice %+v", run)
	}

	fake.running = func(runID string) {
		if _, err := pool.Exec(ctx, `INSERT INTO agent_run_capability_summaries (run_id, account_id, tool_calls) VALUES ($1, $2, 1)`, runID, account); err != nil {
			t.Error(err)
		}
	}
	acted := queueRun(t, store, "drop-measured")
	claim()
	if run := runState(t, store, acted); run.State != agentstore.StateFailed || run.Attempt != 1 {
		t.Fatalf("a run that acted %+v", run)
	}
	fake.running = nil

	expired := queueRun(t, store, "ok")
	if _, err := pool.Exec(ctx, `UPDATE agent_runs SET state='running', started_at=now(), running_at=now(),
		lease_token='gone', lease_expires_at=now()-interval '1 second' WHERE id=$1`, expired); err != nil {
		t.Fatal(err)
	}
	if err := a.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	claim()
	if run := runState(t, store, expired); run.State != agentstore.StateSucceeded || run.Attempt != 2 {
		t.Fatalf("expired run %+v", run)
	}
	for _, reason := range []string{agentstore.LostTransport, agentstore.LostLease} {
		if got := counterValue(t, reg, "agent_run_restarts_total", map[string]string{"reason": reason}); got != 1 {
			t.Errorf("restarts by %s = %v, want 1", reason, got)
		}
	}
}

// A run with a checkout gets its input drive key and the archive's digest,
// or fails at once when this replica cannot prepare checkouts.
func TestRunWithCheckout(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	without := queueRunWith(t, store, "ok", &agentstore.Checkout{Repository: "acme/app", Commit: commit})
	if claimed, err := newAgentd(t, store, &fakeSchedd{}).ClaimOnce(ctx); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	if run := runState(t, store, without); run.State != agentstore.StateFailed || run.OutcomeCode != "checkout_failed" {
		t.Fatalf("run without a checkout source %+v", run)
	}

	fake := &fakeSchedd{}
	c, _ := checkouts(t, &fakeSource{archive: repoArchive(t)})
	id := queueRunWith(t, store, "ok-checkout", &agentstore.Checkout{Repository: "acme/app", Commit: commit})
	if claimed, err := newAgentd(t, store, fake).WithCheckouts(c).ClaimOnce(ctx); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	if run := runState(t, store, id); run.State != agentstore.StateSucceeded || run.Checkout == nil || run.Checkout.InstallationID != 42 {
		t.Fatalf("run %+v", run)
	}
	if !agentrunproto.ValidInputKey(fake.start.GetInputKey(), account) || fake.run.Checkout == nil || fake.run.Checkout.Bytes < 1 {
		t.Fatalf("start %+v checkout %+v", fake.start, fake.run.Checkout)
	}
}

// adr: 20261231160000 §1 — a run that names a branch gets the branch's head
// when it starts, and fails at once when the repository has no such branch.
func TestRunWithABranchCheckout(t *testing.T) {
	_, store := openStore(t)
	source := &fakeSource{archive: repoArchive(t)}
	c, _ := checkouts(t, source)
	for _, tc := range []struct{ script, branch, state, code string }{
		{"ok", "gone", agentstore.StateFailed, "checkout_failed"}, {"ok-checkout", "main", agentstore.StateSucceeded, ""},
	} {
		fake := &fakeSchedd{}
		id := queueRunWith(t, store, tc.script, &agentstore.Checkout{Repository: "acme/app", Branch: tc.branch})
		if run := runState(t, store, id); run.Checkout == nil || run.Checkout.Commit != "" || run.Checkout.Branch != tc.branch {
			t.Fatalf("queued %+v", run.Checkout)
		}
		if claimed, err := newAgentd(t, store, fake).WithCheckouts(c).ClaimOnce(context.Background()); err != nil || !claimed {
			t.Fatalf("claim %v %v", claimed, err)
		}
		run := runState(t, store, id)
		if run.State != tc.state || run.OutcomeCode != tc.code {
			t.Fatalf("%s: run %+v", tc.branch, run)
		}
		if tc.state == agentstore.StateSucceeded && (run.Checkout.Commit != commit || run.Checkout.Branch != "main" || fake.run.Checkout == nil || source.calls != 1) {
			t.Fatalf("checkout %+v, fetches %d", run.Checkout, source.calls)
		}
	}
}

// An explanation whose source can never be fetched goes on with the issue's
// evidence; one whose issue was deleted while it waited never boots.
func TestIssueExplanationWithoutSourceOrIssue(t *testing.T) {
	const app, issue, erased = "a0000000-0000-4000-8000-000000000001", "b0000000-0000-4000-8000-000000000001", "b0000000-0000-4000-8000-000000000002"
	pool, store := openStore(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO apps (id, account_id, slug) VALUES ('`+app+`', '`+account+`', 'shop');
		INSERT INTO app_issues (id, app_id) VALUES ('`+issue+`', '`+app+`'), ('`+erased+`', '`+app+`');`); err != nil {
		t.Fatal(err)
	}
	spec := agentstore.VersionSpec{Harness: agentstore.Harness{Image: "ghcr.io/acme/agent:1", Run: []string{"ok", "{prompt}"}},
		PromptTemplate: "Explain", RAMMB: 1024, TimeoutSec: 60}
	if _, _, err := store.CreateAgent(ctx, account, "explainer", "", spec, 10); err != nil {
		t.Fatal(err)
	}
	admit := func(issueID string) string {
		run, _, err := store.AdmitRun(ctx, agentstore.Admission{AccountID: account, Agent: "explainer", Trigger: "api",
			Inputs:   json.RawMessage(`{"title":"boom","source_commit":"` + commit + `","omitted":["previous_release"]}`),
			Checkout: &agentstore.Checkout{Repository: "acme/app", Commit: commit},
			Issue:    &agentstore.IssueLink{AppID: app, IssueID: issueID, PerDay: 10},
			Limits:   agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
		if err != nil {
			t.Fatal(err)
		}
		return run.ID
	}
	claim := func(fake *fakeSchedd, source *fakeSource) {
		c, _ := checkouts(t, source)
		if claimed, err := newAgentd(t, store, fake).WithCheckouts(c).ClaimOnce(ctx); err != nil || !claimed {
			t.Fatalf("claim %v %v", claimed, err)
		}
	}

	fake := &fakeSchedd{}
	id := admit(issue)
	claim(fake, &fakeSource{err: status.Error(codes.NotFound, "no such commit")})
	if run := runState(t, store, id); run.State != agentstore.StateSucceeded || run.Checkout != nil || strings.Contains(string(run.Inputs), commit) ||
		!strings.Contains(string(run.Inputs), `"source"`) || !strings.Contains(string(run.Inputs), "previous_release") {
		t.Fatalf("without its source: %+v inputs %s", run, run.Inputs)
	}
	if fake.start.GetInputKey() != "" || fake.run.Checkout != nil {
		t.Fatalf("start %+v checkout %+v", fake.start, fake.run.Checkout)
	}
	for _, f := range fake.run.Files {
		if strings.Contains(string(f.Content), commit) {
			t.Fatalf("%s still names the commit: %s", f.Path, f.Content)
		}
	}

	fake, source := &fakeSchedd{}, &fakeSource{archive: repoArchive(t)}
	id = admit(erased)
	if _, err := pool.Exec(ctx, `DELETE FROM app_issues WHERE id=$1`, erased); err != nil {
		t.Fatal(err)
	}
	claim(fake, source)
	if run := runState(t, store, id); run.State != agentstore.StateCancelled || fake.start != nil || source.calls != 0 {
		t.Fatalf("issue deleted while queued: %s, started %v, %d fetches", run.State, fake.start != nil, source.calls)
	}
}

// fakeRunContexts pins every run to one version's images, or fails.
type fakeRunContexts struct {
	images agentcontexts.RunImages
	err    error
	runs   []string
}

func (f *fakeRunContexts) PinRunContext(_ context.Context, _, runID string) (agentcontexts.RunImages, error) {
	f.runs = append(f.runs, runID)
	return f.images, f.err
}

// queueContextRun admits a run of a new agent named script that names the
// shop context.
func queueContextRun(t *testing.T, pool *pgxpool.Pool, s *agentstore.Store, script string) string {
	t.Helper()
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO agent_contexts (account_id, name)
		SELECT $1, 'shop' WHERE NOT EXISTS (SELECT 1 FROM agent_contexts WHERE name = 'shop')`, account); err != nil {
		t.Fatal(err)
	}
	spec := agentstore.VersionSpec{Harness: agentstore.Harness{Image: "ghcr.io/acme/agent:1", Run: []string{script, "{prompt}"}},
		PromptTemplate: "{{prompt}}", RAMMB: 1024, TimeoutSec: 60}
	if _, _, err := s.CreateAgent(ctx, account, script, "", spec, 10); err != nil {
		t.Fatal(err)
	}
	prompt := "be brief"
	run, _, err := s.AdmitRun(ctx, agentstore.Admission{AccountID: account, Agent: script, Trigger: "api", Prompt: &prompt,
		Context: &agentstore.RunContext{Name: "shop"},
		Limits:  agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
	if err != nil {
		t.Fatal(err)
	}
	return run.ID
}

// A run that names a context starts with the pinned version's image keys
// and the guest's context request; it fails at once when this replica does
// not attach contexts or the context has no ready version, and is queued
// again when the pin could not be read.
func TestRunWithContext(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	src := agentrunproto.ContextImageKey(account, agentrunproto.ContextImageSource, strings.Repeat("a", 64))
	deps := agentrunproto.ContextImageKey(account, agentrunproto.ContextImageDeps, strings.Repeat("b", 64))

	off := queueContextRun(t, pool, store, "ok")
	if claimed, err := newAgentd(t, store, &fakeSchedd{}).ClaimOnce(ctx); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	if run := runState(t, store, off); run.State != agentstore.StateFailed || run.OutcomeCode != "context_unavailable" {
		t.Fatalf("run on a replica without contexts %+v", run)
	}

	unready := queueContextRun(t, pool, store, "ok-unready")
	none := &fakeRunContexts{err: agentcontexts.ErrRunContextUnavailable}
	if claimed, err := newAgentd(t, store, &fakeSchedd{}).WithRunContexts(none).ClaimOnce(ctx); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	if run := runState(t, store, unready); run.State != agentstore.StateFailed || run.OutcomeCode != "context_unavailable" || !strings.Contains(run.OutcomeMessage, "shop") {
		t.Fatalf("run of an unbuilt context %+v", run)
	}

	fake := &fakeSchedd{}
	pins := &fakeRunContexts{images: agentcontexts.RunImages{Version: 2, SrcKey: src, DepsKey: deps}}
	id := queueContextRun(t, pool, store, "ok-context")
	if claimed, err := newAgentd(t, store, fake).WithRunContexts(pins).ClaimOnce(ctx); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	if run := runState(t, store, id); run.State != agentstore.StateSucceeded || run.Context == nil || run.Context.Name != "shop" {
		t.Fatalf("run %+v", run)
	}
	if len(pins.runs) != 1 || pins.runs[0] != id || fake.start.GetContextSrcKey() != src || fake.start.GetContextDepsKey() != deps ||
		fake.start.GetInputKey() != "" || fake.run.Context == nil || !fake.run.Context.Deps || fake.run.Checkout != nil {
		t.Fatalf("pins %v start %+v context %+v", pins.runs, fake.start, fake.run.Context)
	}

	if fake.start.GetContextPkgKey() != "" || fake.run.Context.Packages {
		t.Fatalf("a version without packages sent %q %+v", fake.start.GetContextPkgKey(), fake.run.Context)
	}

	// A version with a package image and no deps sends the package key
	// (ADR-20261218233807 §2) and no deps key.
	fake = &fakeSchedd{}
	queueContextRun(t, pool, store, "ok-src-only")
	pkg := agentrunproto.ContextImageKey(account, agentrunproto.ContextImagePackages, strings.Repeat("c", 64))
	srcOnly := &fakeRunContexts{images: agentcontexts.RunImages{Version: 1, SrcKey: src, PkgKey: pkg}}
	if claimed, err := newAgentd(t, store, fake).WithRunContexts(srcOnly).ClaimOnce(ctx); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	if fake.start.GetContextDepsKey() != "" || fake.start.GetContextPkgKey() != pkg || fake.run.Context == nil || fake.run.Context.Deps || !fake.run.Context.Packages {
		t.Fatalf("source-and-packages start %+v context %+v", fake.start, fake.run.Context)
	}

	// A failed read is transient: the run goes back to the queue.
	again := queueContextRun(t, pool, store, "ok-requeue")
	down := &fakeRunContexts{err: errors.New("database is down")}
	if claimed, err := newAgentd(t, store, &fakeSchedd{}).WithRunContexts(down).ClaimOnce(ctx); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	if run := runState(t, store, again); run.State != agentstore.StateQueued {
		t.Fatalf("run after a failed pin read %+v", run)
	}
}

// vmmd's usage frame is recorded on the run, also when the run fails after
// it, and counted beside the configured-RAM measure (ADR-20261027090011).
func TestRunRecordsUsage(t *testing.T) {
	_, store := openStore(t)
	reg := prometheus.NewRegistry()
	metrics, err := agentd.NewMetrics(reg)
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeSchedd{usage: &scheddpb.AgentRunUsage{Method: 1, Samples: 9, ExpectedSamples: 10, MeasuredMs: 10_000, PausedMs: 4_000,
		PrivateMbMs: 3_072_000, UnpausedPrivateMbMs: 1_843_200, BillableMbMs: 1_892_352, PeakPrivateMb: 410, ColdBoot: true}}
	want := agentstore.Usage{Method: 1, Samples: 9, ExpectedSamples: 10, MeasuredMillis: 10_000, PausedMillis: 4_000,
		PrivateMBMillis: 3_072_000, UnpausedPrivateMBMillis: 1_843_200, BillableMBMillis: 1_892_352, PeakPrivateMB: 410, ColdBoot: true}
	a := newAgentd(t, store, fake).WithMetrics(metrics)
	for script, state := range map[string]string{"ok": agentstore.StateSucceeded, "drop-measured": agentstore.StateFailed} {
		id := queueRun(t, store, script)
		if claimed, err := a.ClaimOnce(context.Background()); err != nil || !claimed {
			t.Fatalf("%s: claim %v %v", script, claimed, err)
		}
		if run := runState(t, store, id); run.State != state {
			t.Fatalf("%s: state %s, want %s", script, run.State, state)
		}
		if got, found, err := store.Usage(context.Background(), account, id); err != nil || !found || got != want {
			t.Fatalf("%s: usage %+v %v %v", script, got, found, err)
		}
	}
	// Two runs of 3,000 MB·s private and 10 s at 1,024 + 8 MB configured.
	for measure, gbSeconds := range map[string]float64{"private": 6, "unpaused_private": 3.6, "configured": 2 * 10 * 1032.0 / 1024} {
		if got := counterValue(t, reg, "agent_run_memory_gb_seconds_total", map[string]string{"measure": measure}); got != gbSeconds {
			t.Errorf("%s = %v GB-s, want %v", measure, got, gbSeconds)
		}
	}
}

// usageDown is a store whose usage write fails while the run runs.
type usageDown struct{ *agentstore.Store }

func (usageDown) RecordUsage(context.Context, string, string, agentstore.Usage) error {
	return errors.New("connection reset")
}

// A sold run is charged for its memory by its usage record, so a failed write
// is made up when the run ends (ADR-20261222164500).
func TestUsageWriteIsMadeUpAtFinish(t *testing.T) {
	_, store := openStore(t)
	fake := &fakeSchedd{usage: &scheddpb.AgentRunUsage{Method: 1, Samples: 9, ExpectedSamples: 10, MeasuredMs: 10_000, BillableMbMs: 1_892_352}}
	a := newAgentd(t, usageDown{store}, fake)
	for script, state := range map[string]string{"ok": agentstore.StateSucceeded, "drop-measured": agentstore.StateFailed} {
		id := queueRun(t, store, script)
		if claimed, err := a.ClaimOnce(context.Background()); err != nil || !claimed {
			t.Fatalf("%s: claim %v %v", script, claimed, err)
		}
		if run := runState(t, store, id); run.State != state {
			t.Fatalf("%s: state %s, want %s", script, run.State, state)
		}
		if got, found, err := store.Usage(context.Background(), account, id); err != nil || !found || got.BillableMBMillis != 1_892_352 {
			t.Fatalf("%s: usage %+v %v %v", script, got, found, err)
		}
	}
}

// ADR-20261027090016 amendment 3: with the switch on, a version with an
// approve tool gets a guest ceiling above its timeout, schedd gets the
// seller deadline, the run row records its credit cap, and approval waits
// reach schedd as credit.
func TestApprovalWaitsExtendTheDeadline(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	fake := &fakeSchedd{}
	fake.running = func(runID string) {
		// Its approval below waited in the past, so the run has run that long.
		if _, err := pool.Exec(ctx, `UPDATE agent_runs SET running_at = now() - interval '5 minutes' WHERE id = $1`, runID); err != nil {
			t.Error(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO agent_run_approvals (run_id, account_id, tool, arguments_sha256, created_at, expires_at)
			VALUES ($1, $2, 'web_fetch', $3, now() - interval '30 seconds', now() + interval '1 hour')`,
			runID, account, strings.Repeat("a", 64)); err != nil {
			t.Error(err)
		}
	}
	a := newAgentdWith(t, store, fake, func(c *agentd.Config) {
		c.ApprovalDeadlineCredit, c.CreditPoll = true, 10*time.Millisecond
	})
	spec := agentstore.VersionSpec{Harness: agentstore.Harness{Image: "ghcr.io/acme/agent:1", Run: []string{"wait-extend", "{prompt}"}},
		PromptTemplate: "go", RAMMB: 1024, TimeoutSec: 60,
		CapabilityPolicy: &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilityWebFetch, Mode: api.AgentCapabilityApprove}}}}
	if _, _, err := store.CreateAgent(ctx, account, "approver", "", spec, 10); err != nil {
		t.Fatal(err)
	}
	run, _, err := store.AdmitRun(ctx, agentstore.Admission{AccountID: account, Agent: "approver", Trigger: "api",
		Limits: agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ClaimOnce(ctx); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	start, req, credit := fake.start, fake.run, fake.credit
	fake.mu.Unlock()
	if start.GetDeadlineSec() != 60 || req.TimeoutSec != 60+api.AgentRunApprovalCreditMaxSec {
		t.Errorf("deadline %d s, guest timeout %d s; want 60 and 60 + %d", start.GetDeadlineSec(), req.TimeoutSec, api.AgentRunApprovalCreditMaxSec)
	}
	if credit < 30_000 || credit > 40_000 {
		t.Errorf("credit %d ms, want about 30 s", credit)
	}
	var capSec int
	if err := pool.QueryRow(ctx, `SELECT deadline_credit_max_sec FROM agent_runs WHERE id = $1`, run.ID).Scan(&capSec); err != nil ||
		capSec != api.AgentRunApprovalCreditMaxSec {
		t.Errorf("credit cap %d %v", capSec, err)
	}
	if got := runState(t, store, run.ID); got.State != agentstore.StateSucceeded {
		t.Errorf("run %+v", got)
	}
}

// With the switch off, nothing changes for an approve-mode version.
func TestApprovalCreditOffKeepsTheTimeout(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	fake := &fakeSchedd{}
	a := newAgentd(t, store, fake)
	spec := agentstore.VersionSpec{Harness: agentstore.Harness{Image: "ghcr.io/acme/agent:1", Run: []string{"ok", "{prompt}"}},
		PromptTemplate: "go", RAMMB: 1024, TimeoutSec: 60,
		CapabilityPolicy: &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilityWebFetch, Mode: api.AgentCapabilityApprove}}}}
	if _, _, err := store.CreateAgent(ctx, account, "approver", "", spec, 10); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.AdmitRun(ctx, agentstore.Admission{AccountID: account, Agent: "approver", Trigger: "api",
		Limits: agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ClaimOnce(ctx); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.start.GetDeadlineSec() != 0 || fake.run.TimeoutSec != 60 {
		t.Errorf("deadline %d, guest timeout %d; want 0 and 60", fake.start.GetDeadlineSec(), fake.run.TimeoutSec)
	}
}

// A run queued while the replica waits is claimed at once, not at its next
// poll (ADR-20261224213000 amendment 1).
func TestQueuedRunIsClaimedAtOnce(t *testing.T) {
	_, store := openStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := newAgentdWith(t, store, &fakeSchedd{}, func(c *agentd.Config) { c.PollInterval = time.Hour })
	loop := make(chan error, 1)
	go func() { loop <- a.Run(ctx) }()
	time.Sleep(300 * time.Millisecond) // the first claim finds nothing
	run := queueRun(t, store, "ok")
	for deadline := time.Now().Add(10 * time.Second); runState(t, store, run).State != agentstore.StateSucceeded; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the run is still %s", runState(t, store, run).State)
		}
	}
	cancel()
	if err := <-loop; err != nil {
		t.Fatal(err)
	}
}
