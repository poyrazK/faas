-- filename: 20261222183034100_post_quantum_age_key_limits.sql
-- migration-compat: contract
-- ADR-20261203090749 slice 2: hybrid post-quantum age keys (ML-KEM-768 +
-- X25519, `age1pq1…`, 1,959 characters) fit every column that stores a
-- sealed value, a key id or a recipient. Sealed-value caps up to 64 KiB
-- grow by 3072 bytes (a hybrid stanza adds 1,459; two add 2,918); key id and recipient
-- columns accept `age1pq1…` up to 2048 characters. Classic rows already
-- satisfy every new CHECK. Each wider CHECK is added NOT VALID under a
-- temporary name and validated, the old one dropped, and the new one renamed
-- to the old name, so code and later migrations that look a constraint up by
-- name still find it; re-runnable. The rename makes this a contract
-- migration: between the drop and the rename the old name is missing, so only
-- a full release applies it. Plaintext limits do not change.
-- 77 constraints; the two on platform_mail_producer_outbox are in
-- 20261222183034200_post_quantum_mail_outbox_limits.sql.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $pq1$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_execution_workflows'::regclass AND conname = 'agent_execution_workflows_payload_kid_check_pq') THEN
    ALTER TABLE agent_execution_workflows ADD CONSTRAINT agent_execution_workflows_payload_kid_check_pq
      CHECK ((((payload_kid = ''::text) AND (status = ANY (ARRAY['succeeded'::text, 'failed'::text]))) OR (((length(payload_kid) >= 1) AND (length(payload_kid) <= 2048)) AND (status = ANY (ARRAY['queued'::text, 'running'::text]))))) NOT VALID;
  END IF;
END
$pq1$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq2$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'application_standard_log_destinations'::regclass AND conname = 'application_standard_log_destinations_auth_header_sealed_che_pq') THEN
    ALTER TABLE application_standard_log_destinations ADD CONSTRAINT application_standard_log_destinations_auth_header_sealed_che_pq
      CHECK ((octet_length(auth_header_sealed) <= 11264)) NOT VALID;
  END IF;
END
$pq2$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq3$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'crash_captures'::regclass AND conname = 'crash_captures_encryption_chk_pq') THEN
    ALTER TABLE crash_captures ADD CONSTRAINT crash_captures_encryption_chk_pq
      CHECK (((plaintext_state = ANY (ARRAY['present'::text, 'purging'::text, 'absent'::text, 'staging'::text, 'staged'::text, 'sealed'::text])) AND ((encrypted_at IS NULL) OR (status = ANY (ARRAY['ready'::text, 'expired'::text]))) AND ((status = 'expired'::text) OR ((encrypted_at IS NULL) = (plaintext_state = 'present'::text))) AND ((status = 'expired'::text) OR ((encrypted_at IS NULL) = (sealed_key IS NULL))) AND ((status <> 'expired'::text) OR ((sealed_key IS NULL) AND (plaintext_state = 'absent'::text))) AND ((plaintext_state <> 'sealed'::text) OR (status = 'ready'::text)) AND ((sealed_key IS NULL) OR ((octet_length(sealed_key) >= 1) AND (octet_length(sealed_key) <= 7168))))) NOT VALID;
  END IF;
END
$pq3$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq4$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'data_api_mcp_keys'::regclass AND conname = 'data_api_mcp_keys_sealed_key_check_pq') THEN
    ALTER TABLE data_api_mcp_keys ADD CONSTRAINT data_api_mcp_keys_sealed_key_check_pq
      CHECK (((octet_length(sealed_key) >= 1) AND (octet_length(sealed_key) <= 11264))) NOT VALID;
  END IF;
END
$pq4$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq5$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'data_pipeline_alerts'::regclass AND conname = 'data_pipeline_alerts_ciphertext_check_pq') THEN
    ALTER TABLE data_pipeline_alerts ADD CONSTRAINT data_pipeline_alerts_ciphertext_check_pq
      CHECK ((octet_length(ciphertext) <= 19456)) NOT VALID;
  END IF;
END
$pq5$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq6$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'data_pipeline_connections'::regclass AND conname = 'data_pipeline_connections_ciphertext_check_pq') THEN
    ALTER TABLE data_pipeline_connections ADD CONSTRAINT data_pipeline_connections_ciphertext_check_pq
      CHECK (((octet_length(ciphertext) >= 1) AND (octet_length(ciphertext) <= 19456))) NOT VALID;
  END IF;
END
$pq6$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq7$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'deployment_sidecar_env_reseals'::regclass AND conname = 'deployment_sidecar_env_reseals_kid_check_pq') THEN
    ALTER TABLE deployment_sidecar_env_reseals ADD CONSTRAINT deployment_sidecar_env_reseals_kid_check_pq
      CHECK ((kid ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]{1,2041})$'::text)) NOT VALID;
  END IF;
END
$pq7$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq8$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'edge_rule_header_secrets'::regclass AND conname = 'edge_rule_header_secrets_ciphertext_check_pq') THEN
    ALTER TABLE edge_rule_header_secrets ADD CONSTRAINT edge_rule_header_secrets_ciphertext_check_pq
      CHECK (((octet_length(ciphertext) >= 1) AND (octet_length(ciphertext) <= 19456))) NOT VALID;
  END IF;
END
$pq8$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq9$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'edge_tls_certificates'::regclass AND conname = 'edge_tls_certificates_key_kid_check_pq') THEN
    ALTER TABLE edge_tls_certificates ADD CONSTRAINT edge_tls_certificates_key_kid_check_pq
      CHECK (((octet_length(key_kid) >= 1) AND (octet_length(key_kid) <= 2048))) NOT VALID;
  END IF;
END
$pq9$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq10$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'edge_tls_certificates'::regclass AND conname = 'edge_tls_certificates_key_sealed_check_pq') THEN
    ALTER TABLE edge_tls_certificates ADD CONSTRAINT edge_tls_certificates_key_sealed_check_pq
      CHECK (((octet_length(key_sealed) >= 1) AND (octet_length(key_sealed) <= 68608))) NOT VALID;
  END IF;
END
$pq10$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq11$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'execution_files'::regclass AND conname = 'execution_files_sealed_key_check_pq') THEN
    ALTER TABLE execution_files ADD CONSTRAINT execution_files_sealed_key_check_pq
      CHECK (((octet_length(sealed_key) >= 1) AND (octet_length(sealed_key) <= 11264))) NOT VALID;
  END IF;
END
$pq11$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq12$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'execution_payloads'::regclass AND conname = 'execution_payloads_kid_check_pq') THEN
    ALTER TABLE execution_payloads ADD CONSTRAINT execution_payloads_kid_check_pq
      CHECK (((length(kid) >= 1) AND (length(kid) <= 2048))) NOT VALID;
  END IF;
END
$pq12$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq13$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'execution_task_versions'::regclass AND conname = 'execution_task_versions_kid_check_pq') THEN
    ALTER TABLE execution_task_versions ADD CONSTRAINT execution_task_versions_kid_check_pq
      CHECK (((length(kid) >= 1) AND (length(kid) <= 2048))) NOT VALID;
  END IF;
END
$pq13$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq14$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'github_webhook_secrets'::regclass AND conname = 'github_webhook_secrets_secret_sealed_chk_pq') THEN
    ALTER TABLE github_webhook_secrets ADD CONSTRAINT github_webhook_secrets_secret_sealed_chk_pq
      CHECK (((secret_sealed IS NULL) OR ((octet_length(secret_sealed) >= 1) AND (octet_length(secret_sealed) <= 7168)))) NOT VALID;
  END IF;
END
$pq14$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq15$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'issue_slack_installations'::regclass AND conname = 'issue_slack_installations_token_sealed_check_pq') THEN
    ALTER TABLE issue_slack_installations ADD CONSTRAINT issue_slack_installations_token_sealed_check_pq
      CHECK ((octet_length(token_sealed) <= 11264)) NOT VALID;
  END IF;
END
$pq15$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq16$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'issue_slack_interaction_policies'::regclass AND conname = 'issue_slack_interaction_policies_secret_sealed_check_pq') THEN
    ALTER TABLE issue_slack_interaction_policies ADD CONSTRAINT issue_slack_interaction_policies_secret_sealed_check_pq
      CHECK (((octet_length(secret_sealed) >= 1) AND (octet_length(secret_sealed) <= 11264))) NOT VALID;
  END IF;
END
$pq16$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq17$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'issue_slack_oauth_flows'::regclass AND conname = 'issue_slack_oauth_flows_sealed_check_pq') THEN
    ALTER TABLE issue_slack_oauth_flows ADD CONSTRAINT issue_slack_oauth_flows_sealed_check_pq
      CHECK (((octet_length(sealed) >= 1) AND (octet_length(sealed) <= 19456))) NOT VALID;
  END IF;
END
$pq17$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq18$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'managed_postgres_live_keys'::regclass AND conname = 'managed_postgres_live_keys_recipient_check_pq') THEN
    ALTER TABLE managed_postgres_live_keys ADD CONSTRAINT managed_postgres_live_keys_recipient_check_pq
      CHECK ((recipient ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]{1,2041})$'::text)) NOT VALID;
  END IF;
END
$pq18$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq19$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'managed_postgres_live_keys'::regclass AND conname = 'managed_postgres_live_keys_sealed_secret_check_pq') THEN
    ALTER TABLE managed_postgres_live_keys ADD CONSTRAINT managed_postgres_live_keys_sealed_secret_check_pq
      CHECK (((octet_length(sealed_secret) >= 1) AND (octet_length(sealed_secret) <= 7168))) NOT VALID;
  END IF;
END
$pq19$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq20$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'managed_postgres_live_logins'::regclass AND conname = 'managed_postgres_live_logins_recipient_check_pq') THEN
    ALTER TABLE managed_postgres_live_logins ADD CONSTRAINT managed_postgres_live_logins_recipient_check_pq
      CHECK ((recipient ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]{1,2041})$'::text)) NOT VALID;
  END IF;
END
$pq20$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq21$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'managed_postgres_live_logins'::regclass AND conname = 'managed_postgres_live_logins_sealed_login_check_pq') THEN
    ALTER TABLE managed_postgres_live_logins ADD CONSTRAINT managed_postgres_live_logins_sealed_login_check_pq
      CHECK (((octet_length(sealed_login) >= 1) AND (octet_length(sealed_login) <= 11264))) NOT VALID;
  END IF;
END
$pq21$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq22$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'managed_realtime_endpoints'::regclass AND conname = 'managed_realtime_tokens_len_chk_pq') THEN
    ALTER TABLE managed_realtime_endpoints ADD CONSTRAINT managed_realtime_tokens_len_chk_pq
      CHECK (((octet_length(callback_auth_token_sealed) <= 7168) AND (octet_length(auth_token_sealed) <= 7168) AND (octet_length(auth_token_previous_sealed) <= 7168))) NOT VALID;
  END IF;
END
$pq22$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq23$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'mcp_readiness_fallback_policies'::regclass AND conname = 'mcp_readiness_fallback_policies_integration_key_sealed_check_pq') THEN
    ALTER TABLE mcp_readiness_fallback_policies ADD CONSTRAINT mcp_readiness_fallback_policies_integration_key_sealed_check_pq
      CHECK ((octet_length(integration_key_sealed) <= 7168)) NOT VALID;
  END IF;
END
$pq23$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq24$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'mcp_readiness_pagerduty_acknowledgements'::regclass AND conname = 'mcp_readiness_pagerduty_acknowledge_signing_secret_sealed_ch_pq') THEN
    ALTER TABLE mcp_readiness_pagerduty_acknowledgements ADD CONSTRAINT mcp_readiness_pagerduty_acknowledge_signing_secret_sealed_ch_pq
      CHECK ((octet_length(signing_secret_sealed) <= 7168)) NOT VALID;
  END IF;
END
$pq24$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq25$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'mcp_readiness_pagerduty_policies'::regclass AND conname = 'mcp_readiness_pagerduty_policies_integration_key_sealed_chec_pq') THEN
    ALTER TABLE mcp_readiness_pagerduty_policies ADD CONSTRAINT mcp_readiness_pagerduty_policies_integration_key_sealed_chec_pq
      CHECK ((octet_length(integration_key_sealed) <= 7168)) NOT VALID;
  END IF;
END
$pq25$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq26$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'neon_project_keys'::regclass AND conname = 'neon_project_keys_sealed_key_check_pq') THEN
    ALTER TABLE neon_project_keys ADD CONSTRAINT neon_project_keys_sealed_key_check_pq
      CHECK (((octet_length(sealed_key) >= 1) AND (octet_length(sealed_key) <= 11264))) NOT VALID;
  END IF;
END
$pq26$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq27$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'object_storage_s3_credentials'::regclass AND conname = 'object_storage_s3_credentials_kid_check_pq') THEN
    ALTER TABLE object_storage_s3_credentials ADD CONSTRAINT object_storage_s3_credentials_kid_check_pq
      CHECK (((length(kid) >= 1) AND (length(kid) <= 2048))) NOT VALID;
  END IF;
END
$pq27$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq28$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'object_storage_workload_credentials'::regclass AND conname = 'object_storage_workload_credentials_kid_check_pq') THEN
    ALTER TABLE object_storage_workload_credentials ADD CONSTRAINT object_storage_workload_credentials_kid_check_pq
      CHECK (((length(kid) >= 1) AND (length(kid) <= 2048))) NOT VALID;
  END IF;
END
$pq28$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq29$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'outbound_integration_credential_keys'::regclass AND conname = 'outbound_integration_credential_keys_sealed_chk_pq') THEN
    ALTER TABLE outbound_integration_credential_keys ADD CONSTRAINT outbound_integration_credential_keys_sealed_chk_pq
      CHECK (((octet_length(authorization_sealed) >= 1) AND (octet_length(authorization_sealed) <= 68608))) NOT VALID;
  END IF;
END
$pq29$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq30$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'outbound_integration_credentials'::regclass AND conname = 'outbound_integration_credentials_authorization_sealed_check_pq') THEN
    ALTER TABLE outbound_integration_credentials ADD CONSTRAINT outbound_integration_credentials_authorization_sealed_check_pq
      CHECK (((octet_length(authorization_sealed) >= 1) AND (octet_length(authorization_sealed) <= 68608))) NOT VALID;
  END IF;
END
$pq30$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq31$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'product_control_email_deliveries'::regclass AND conname = 'product_control_email_deliveries_recipient_sealed_check_pq') THEN
    ALTER TABLE product_control_email_deliveries ADD CONSTRAINT product_control_email_deliveries_recipient_sealed_check_pq
      CHECK ((octet_length(recipient_sealed) <= 7168)) NOT VALID;
  END IF;
END
$pq31$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq32$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'product_control_email_deliveries'::regclass AND conname = 'product_control_email_deliveries_unsubscribe_sealed_check_pq') THEN
    ALTER TABLE product_control_email_deliveries ADD CONSTRAINT product_control_email_deliveries_unsubscribe_sealed_check_pq
      CHECK ((octet_length(unsubscribe_sealed) <= 7168)) NOT VALID;
  END IF;
END
$pq32$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq33$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'product_control_email_subscriptions'::regclass AND conname = 'product_control_email_subscription_pause_recipient_sealed_ch_pq') THEN
    ALTER TABLE product_control_email_subscriptions ADD CONSTRAINT product_control_email_subscription_pause_recipient_sealed_ch_pq
      CHECK ((octet_length(pause_recipient_sealed) <= 7168)) NOT VALID;
  END IF;
END
$pq33$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq34$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'product_control_email_subscriptions'::regclass AND conname = 'product_control_email_subscriptions_grant_sealed_check_pq') THEN
    ALTER TABLE product_control_email_subscriptions ADD CONSTRAINT product_control_email_subscriptions_grant_sealed_check_pq
      CHECK ((octet_length(grant_sealed) <= 7168)) NOT VALID;
  END IF;
END
$pq34$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq35$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_checkpoint_pg_connection_values'::regclass AND conname = 'project_environment_clone_checkpoint_pg_connec_ciphertext_ch_pq') THEN
    ALTER TABLE project_environment_clone_checkpoint_pg_connection_values ADD CONSTRAINT project_environment_clone_checkpoint_pg_connec_ciphertext_ch_pq
      CHECK (((octet_length(ciphertext) >= 1) AND (octet_length(ciphertext) <= 7168))) NOT VALID;
  END IF;
END
$pq35$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq36$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_checkpoint_pg_connection_values'::regclass AND conname = 'project_environment_clone_checkpoint_pg_connection_key_id_ch_pq') THEN
    ALTER TABLE project_environment_clone_checkpoint_pg_connection_values ADD CONSTRAINT project_environment_clone_checkpoint_pg_connection_key_id_ch_pq
      CHECK (((length(key_id) >= 1) AND (length(key_id) <= 2048))) NOT VALID;
  END IF;
END
$pq36$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq37$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_checkpoint_postgres_credentials'::regclass AND conname = 'project_environment_clone_checkpoint_postgres__ciphertext_ch_pq') THEN
    ALTER TABLE project_environment_clone_checkpoint_postgres_credentials ADD CONSTRAINT project_environment_clone_checkpoint_postgres__ciphertext_ch_pq
      CHECK (((octet_length(ciphertext) >= 1) AND (octet_length(ciphertext) <= 7168))) NOT VALID;
  END IF;
END
$pq37$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq38$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_checkpoint_postgres_credentials'::regclass AND conname = 'project_environment_clone_checkpoint_postgres_cred_key_id_ch_pq') THEN
    ALTER TABLE project_environment_clone_checkpoint_postgres_credentials ADD CONSTRAINT project_environment_clone_checkpoint_postgres_cred_key_id_ch_pq
      CHECK (((length(key_id) >= 1) AND (length(key_id) <= 2048))) NOT VALID;
  END IF;
END
$pq38$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq39$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_archives'::regclass AND conname = 'project_environment_clone_postgres_archives_key_id_check_pq') THEN
    ALTER TABLE project_environment_clone_postgres_archives ADD CONSTRAINT project_environment_clone_postgres_archives_key_id_check_pq
      CHECK ((key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]{1,2041})$'::text)) NOT VALID;
  END IF;
END
$pq39$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq40$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_checkpoint_selections'::regclass AND conname = 'project_environment_clone_postgres_checkpoint_sele_key_id_ch_pq') THEN
    ALTER TABLE project_environment_clone_postgres_checkpoint_selections ADD CONSTRAINT project_environment_clone_postgres_checkpoint_sele_key_id_ch_pq
      CHECK (((key_id <> ''::text) AND (length(key_id) <= 2048))) NOT VALID;
  END IF;
END
$pq40$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq41$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_contents'::regclass AND conname = 'project_environment_clone_postgres_contents_key_id_check_pq') THEN
    ALTER TABLE project_environment_clone_postgres_contents ADD CONSTRAINT project_environment_clone_postgres_contents_key_id_check_pq
      CHECK ((key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]{1,2041})$'::text)) NOT VALID;
  END IF;
END
$pq41$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq42$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_database_plans'::regclass AND conname = 'project_environment_clone_postgres_database_plans_key_id_che_pq') THEN
    ALTER TABLE project_environment_clone_postgres_database_plans ADD CONSTRAINT project_environment_clone_postgres_database_plans_key_id_che_pq
      CHECK ((key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]{1,2041})$'::text)) NOT VALID;
  END IF;
END
$pq42$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq43$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_database_sql_pins'::regclass AND conname = 'project_environment_clone_postgres_database_sql_pi_key_id_ch_pq') THEN
    ALTER TABLE project_environment_clone_postgres_database_sql_pins ADD CONSTRAINT project_environment_clone_postgres_database_sql_pi_key_id_ch_pq
      CHECK ((key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]{1,2041})$'::text)) NOT VALID;
  END IF;
END
$pq43$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq44$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_inventories'::regclass AND conname = 'project_environment_clone_postgres_inventories_key_id_check_pq') THEN
    ALTER TABLE project_environment_clone_postgres_inventories ADD CONSTRAINT project_environment_clone_postgres_inventories_key_id_check_pq
      CHECK ((key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]{1,2041})$'::text)) NOT VALID;
  END IF;
END
$pq44$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq45$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_membership_plans'::regclass AND conname = 'project_environment_clone_postgres_membership_plan_key_id_ch_pq') THEN
    ALTER TABLE project_environment_clone_postgres_membership_plans ADD CONSTRAINT project_environment_clone_postgres_membership_plan_key_id_ch_pq
      CHECK ((key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]{1,2041})$'::text)) NOT VALID;
  END IF;
END
$pq45$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq46$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_role_plans'::regclass AND conname = 'project_environment_clone_postgres_role_plans_key_id_check_pq') THEN
    ALTER TABLE project_environment_clone_postgres_role_plans ADD CONSTRAINT project_environment_clone_postgres_role_plans_key_id_check_pq
      CHECK ((key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]{1,2041})$'::text)) NOT VALID;
  END IF;
END
$pq46$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq47$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_target_sql_pins'::regclass AND conname = 'project_environment_clone_postgres_target_sql_pins_key_id_ch_pq') THEN
    ALTER TABLE project_environment_clone_postgres_target_sql_pins ADD CONSTRAINT project_environment_clone_postgres_target_sql_pins_key_id_ch_pq
      CHECK ((key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]{1,2041})$'::text)) NOT VALID;
  END IF;
END
$pq47$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq48$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_verification_attempts'::regclass AND conname = 'project_environment_clone_postgres_verification_at_key_id_ch_pq') THEN
    ALTER TABLE project_environment_clone_postgres_verification_attempts ADD CONSTRAINT project_environment_clone_postgres_verification_at_key_id_ch_pq
      CHECK ((key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]{1,2041})$'::text)) NOT VALID;
  END IF;
END
$pq48$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq49$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_verifications'::regclass AND conname = 'project_environment_clone_postgres_verifications_key_id_chec_pq') THEN
    ALTER TABLE project_environment_clone_postgres_verifications ADD CONSTRAINT project_environment_clone_postgres_verifications_key_id_chec_pq
      CHECK ((key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]{1,2041})$'::text)) NOT VALID;
  END IF;
END
$pq49$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq50$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_secrets'::regclass AND conname = 'project_environment_secrets_kid_shape_pq') THEN
    ALTER TABLE project_environment_secrets ADD CONSTRAINT project_environment_secrets_kid_shape_pq
      CHECK (((kid ~ '^age1[a-z0-9]+$'::text) AND (length(kid) <= 2048))) NOT VALID;
  END IF;
END
$pq50$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq51$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'release_secret_key_retirements'::regclass AND conname = 'release_secret_key_retirements_kid_check_pq') THEN
    ALTER TABLE release_secret_key_retirements ADD CONSTRAINT release_secret_key_retirements_kid_check_pq
      CHECK ((kid ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]{1,2041})$'::text)) NOT VALID;
  END IF;
END
$pq51$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq52$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_browser_profiles'::regclass AND conname = 'sandbox_browser_profiles_sealed_key_check_pq') THEN
    ALTER TABLE sandbox_browser_profiles ADD CONSTRAINT sandbox_browser_profiles_sealed_key_check_pq
      CHECK (((sealed_key IS NULL) OR ((octet_length(sealed_key) >= 1) AND (octet_length(sealed_key) <= 7168)))) NOT VALID;
  END IF;
END
$pq52$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq53$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'secret_group_values'::regclass AND conname = 'secret_group_values_kid_shape_pq') THEN
    ALTER TABLE secret_group_values ADD CONSTRAINT secret_group_values_kid_shape_pq
      CHECK (((kid ~ '^age1[a-z0-9]+$'::text) AND (length(kid) <= 2048))) NOT VALID;
  END IF;
END
$pq53$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq54$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'snapshots'::regclass AND conname = 'snapshots_sealed_key_check_pq') THEN
    ALTER TABLE snapshots ADD CONSTRAINT snapshots_sealed_key_check_pq
      CHECK ((((sealed_key IS NULL) AND (sealed_capture_id IS NULL)) OR ((sealed_key IS NOT NULL) AND (sealed_capture_id IS NOT NULL) AND ((octet_length(sealed_key) >= 1) AND (octet_length(sealed_key) <= 7168)) AND (storage_key ~~ (('%/captures/'::text || (sealed_capture_id)::text) || '/v2/mem'::text))))) NOT VALID;
  END IF;
END
$pq54$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq55$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'tool_oauth_authorizations'::regclass AND conname = 'tool_oauth_authorizations_flow_ciphertext_check_pq') THEN
    ALTER TABLE tool_oauth_authorizations ADD CONSTRAINT tool_oauth_authorizations_flow_ciphertext_check_pq
      CHECK (((flow_ciphertext IS NULL) OR ((octet_length(flow_ciphertext) >= 1) AND (octet_length(flow_ciphertext) <= 19456)))) NOT VALID;
  END IF;
END
$pq55$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq56$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_egress_proxies'::regclass AND conname = 'sandbox_egress_proxies_sealed_url_check_pq') THEN
    ALTER TABLE sandbox_egress_proxies ADD CONSTRAINT sandbox_egress_proxies_sealed_url_check_pq
      CHECK (((octet_length(sealed_url) >= 1) AND (octet_length(sealed_url) <= 11264))) NOT VALID;
  END IF;
END
$pq56$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq57$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'account_subject_keys'::regclass AND conname = 'account_subject_keys_key_sealed_chk_pq') THEN
    ALTER TABLE account_subject_keys ADD CONSTRAINT account_subject_keys_key_sealed_chk_pq
      CHECK (((octet_length(key_sealed) >= 1) AND (octet_length(key_sealed) <= 7168))) NOT VALID;
  END IF;
END
$pq57$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq58$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'consumer_credentials'::regclass AND conname = 'consumer_credentials_sealed_chk_pq') THEN
    ALTER TABLE consumer_credentials ADD CONSTRAINT consumer_credentials_sealed_chk_pq
      CHECK (((octet_length(sealed_value) >= 1) AND (octet_length(sealed_value) <= 19456))) NOT VALID;
  END IF;
END
$pq58$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq59$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'postgres_database_tasks'::regclass AND conname = 'postgres_database_tasks_login_chk_pq') THEN
    ALTER TABLE postgres_database_tasks ADD CONSTRAINT postgres_database_tasks_login_chk_pq
      CHECK ((((credential_ciphertext IS NULL) OR ((login_issued_at IS NOT NULL) AND ((octet_length(credential_ciphertext) >= 1) AND (octet_length(credential_ciphertext) <= 19456)))) AND ((login_disabled_at IS NULL) OR (status = ANY (ARRAY['succeeded'::text, 'failed'::text, 'timed_out'::text, 'cancelled'::text]))) AND ((login_disabled_at IS NULL) OR (credential_ciphertext IS NULL)))) NOT VALID;
  END IF;
END
$pq59$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq60$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_job_secrets'::regclass AND conname = 'sandbox_job_secrets_ciphertext_check_pq') THEN
    ALTER TABLE sandbox_job_secrets ADD CONSTRAINT sandbox_job_secrets_ciphertext_check_pq
      CHECK (((octet_length(ciphertext) >= 1) AND (octet_length(ciphertext) <= 11264))) NOT VALID;
  END IF;
END
$pq60$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq61$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'consumer_credentials'::regclass AND conname = 'consumer_credentials_key_id_chk_pq') THEN
    ALTER TABLE consumer_credentials ADD CONSTRAINT consumer_credentials_key_id_chk_pq
      CHECK ((char_length(key_id) <= 2048)) NOT VALID;
  END IF;
END
$pq61$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq62$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_handoffs'::regclass AND conname = 'agent_handoffs_request_body_check_pq') THEN
    ALTER TABLE agent_handoffs ADD CONSTRAINT agent_handoffs_request_body_check_pq
      CHECK (((octet_length(request_body) >= 1) AND (octet_length(request_body) <= 5376))) NOT VALID;
  END IF;
END
$pq62$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq63$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_handoffs'::regclass AND conname = 'agent_handoffs_result_body_check_pq') THEN
    ALTER TABLE agent_handoffs ADD CONSTRAINT agent_handoffs_result_body_check_pq
      CHECK (((octet_length(result_body) >= 1) AND (octet_length(result_body) <= 5376))) NOT VALID;
  END IF;
END
$pq63$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq64$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_human_inputs'::regclass AND conname = 'agent_human_inputs_answer_check_pq') THEN
    ALTER TABLE agent_human_inputs ADD CONSTRAINT agent_human_inputs_answer_check_pq
      CHECK (((octet_length(answer) >= 1) AND (octet_length(answer) <= 5216))) NOT VALID;
  END IF;
END
$pq64$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq65$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_human_inputs'::regclass AND conname = 'agent_human_inputs_definition_check_pq') THEN
    ALTER TABLE agent_human_inputs ADD CONSTRAINT agent_human_inputs_definition_check_pq
      CHECK (((octet_length(definition) >= 1) AND (octet_length(definition) <= 5696))) NOT VALID;
  END IF;
END
$pq65$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq66$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_inbox_payloads'::regclass AND conname = 'agent_inbox_payloads_body_check_pq') THEN
    ALTER TABLE agent_inbox_payloads ADD CONSTRAINT agent_inbox_payloads_body_check_pq
      CHECK (((octet_length(body) >= 1) AND (octet_length(body) <= 11264))) NOT VALID;
  END IF;
END
$pq66$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq67$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_mcp_actions'::regclass AND conname = 'agent_mcp_actions_sealed_request_check_pq') THEN
    ALTER TABLE agent_mcp_actions ADD CONSTRAINT agent_mcp_actions_sealed_request_check_pq
      CHECK (((octet_length(sealed_request) >= 1) AND (octet_length(sealed_request) <= 68608))) NOT VALID;
  END IF;
END
$pq67$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq68$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_mcp_actions'::regclass AND conname = 'agent_mcp_actions_sealed_result_check_pq') THEN
    ALTER TABLE agent_mcp_actions ADD CONSTRAINT agent_mcp_actions_sealed_result_check_pq
      CHECK (((octet_length(sealed_result) >= 1) AND (octet_length(sealed_result) <= 68608))) NOT VALID;
  END IF;
END
$pq68$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq69$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_webhook_receipts'::regclass AND conname = 'agent_webhook_receipts_event_body_check_pq') THEN
    ALTER TABLE agent_webhook_receipts ADD CONSTRAINT agent_webhook_receipts_event_body_check_pq
      CHECK (((octet_length(event_body) >= 1) AND (octet_length(event_body) <= 6144))) NOT VALID;
  END IF;
END
$pq69$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq70$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_queue_calls'::regclass AND conname = 'agent_queue_calls_receipt_check_pq') THEN
    ALTER TABLE agent_queue_calls ADD CONSTRAINT agent_queue_calls_receipt_check_pq
      CHECK (((octet_length(receipt) >= 1) AND (octet_length(receipt) <= 5120))) NOT VALID;
  END IF;
END
$pq70$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq71$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_work_checkpoints'::regclass AND conname = 'agent_work_checkpoints_check_pq') THEN
    ALTER TABLE agent_work_checkpoints ADD CONSTRAINT agent_work_checkpoints_check_pq
      CHECK ((((state_data IS NULL) AND (completed = 0) AND (total = 0)) OR ((state_data IS NOT NULL) AND ((octet_length(state_data) >= 1) AND (octet_length(state_data) <= 5120)) AND (total > 0) AND ((completed >= 0) AND (completed <= total))))) NOT VALID;
  END IF;
END
$pq71$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq72$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_work_contracts'::regclass AND conname = 'agent_work_contracts_result_schema_check_pq') THEN
    ALTER TABLE agent_work_contracts ADD CONSTRAINT agent_work_contracts_result_schema_check_pq
      CHECK (((octet_length(result_schema) >= 1) AND (octet_length(result_schema) <= 5120))) NOT VALID;
  END IF;
END
$pq72$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq73$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_work_contracts'::regclass AND conname = 'agent_work_contracts_validation_errors_check_pq') THEN
    ALTER TABLE agent_work_contracts ADD CONSTRAINT agent_work_contracts_validation_errors_check_pq
      CHECK (((octet_length(validation_errors) >= 1) AND (octet_length(validation_errors) <= 4864))) NOT VALID;
  END IF;
END
$pq73$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq74$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_work_items'::regclass AND conname = 'agent_work_items_result_data_check_pq') THEN
    ALTER TABLE agent_work_items ADD CONSTRAINT agent_work_items_result_data_check_pq
      CHECK (((octet_length(result_data) >= 1) AND (octet_length(result_data) <= 5120))) NOT VALID;
  END IF;
END
$pq74$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq75$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'data_api_mcp_environment_keys'::regclass AND conname = 'data_api_mcp_environment_keys_sealed_key_check_pq') THEN
    ALTER TABLE data_api_mcp_environment_keys ADD CONSTRAINT data_api_mcp_environment_keys_sealed_key_check_pq
      CHECK (((octet_length(sealed_key) >= 1) AND (octet_length(sealed_key) <= 11264))) NOT VALID;
  END IF;
END
$pq75$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq76$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'secret_syncs'::regclass AND conname = 'secret_syncs_token_present_pq') THEN
    ALTER TABLE secret_syncs ADD CONSTRAINT secret_syncs_token_present_pq
      CHECK (((octet_length(token_sealed) >= 1) AND (octet_length(token_sealed) <= 11264))) NOT VALID;
  END IF;
END
$pq76$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $pq77$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'secret_syncs'::regclass AND conname = 'secret_syncs_webhook_secret_size_pq') THEN
    ALTER TABLE secret_syncs ADD CONSTRAINT secret_syncs_webhook_secret_size_pq
      CHECK (((webhook_secret_sealed IS NULL) OR ((octet_length(webhook_secret_sealed) >= 1) AND (octet_length(webhook_secret_sealed) <= 11264)))) NOT VALID;
  END IF;
END
$pq77$;
-- +goose StatementEnd
ALTER TABLE agent_execution_workflows VALIDATE CONSTRAINT agent_execution_workflows_payload_kid_check_pq;
ALTER TABLE application_standard_log_destinations VALIDATE CONSTRAINT application_standard_log_destinations_auth_header_sealed_che_pq;
ALTER TABLE crash_captures VALIDATE CONSTRAINT crash_captures_encryption_chk_pq;
ALTER TABLE data_api_mcp_keys VALIDATE CONSTRAINT data_api_mcp_keys_sealed_key_check_pq;
ALTER TABLE data_pipeline_alerts VALIDATE CONSTRAINT data_pipeline_alerts_ciphertext_check_pq;
ALTER TABLE data_pipeline_connections VALIDATE CONSTRAINT data_pipeline_connections_ciphertext_check_pq;
ALTER TABLE deployment_sidecar_env_reseals VALIDATE CONSTRAINT deployment_sidecar_env_reseals_kid_check_pq;
ALTER TABLE edge_rule_header_secrets VALIDATE CONSTRAINT edge_rule_header_secrets_ciphertext_check_pq;
ALTER TABLE edge_tls_certificates VALIDATE CONSTRAINT edge_tls_certificates_key_kid_check_pq;
ALTER TABLE edge_tls_certificates VALIDATE CONSTRAINT edge_tls_certificates_key_sealed_check_pq;
ALTER TABLE execution_files VALIDATE CONSTRAINT execution_files_sealed_key_check_pq;
ALTER TABLE execution_payloads VALIDATE CONSTRAINT execution_payloads_kid_check_pq;
ALTER TABLE execution_task_versions VALIDATE CONSTRAINT execution_task_versions_kid_check_pq;
ALTER TABLE github_webhook_secrets VALIDATE CONSTRAINT github_webhook_secrets_secret_sealed_chk_pq;
ALTER TABLE issue_slack_installations VALIDATE CONSTRAINT issue_slack_installations_token_sealed_check_pq;
ALTER TABLE issue_slack_interaction_policies VALIDATE CONSTRAINT issue_slack_interaction_policies_secret_sealed_check_pq;
ALTER TABLE issue_slack_oauth_flows VALIDATE CONSTRAINT issue_slack_oauth_flows_sealed_check_pq;
ALTER TABLE managed_postgres_live_keys VALIDATE CONSTRAINT managed_postgres_live_keys_recipient_check_pq;
ALTER TABLE managed_postgres_live_keys VALIDATE CONSTRAINT managed_postgres_live_keys_sealed_secret_check_pq;
ALTER TABLE managed_postgres_live_logins VALIDATE CONSTRAINT managed_postgres_live_logins_recipient_check_pq;
ALTER TABLE managed_postgres_live_logins VALIDATE CONSTRAINT managed_postgres_live_logins_sealed_login_check_pq;
ALTER TABLE managed_realtime_endpoints VALIDATE CONSTRAINT managed_realtime_tokens_len_chk_pq;
ALTER TABLE mcp_readiness_fallback_policies VALIDATE CONSTRAINT mcp_readiness_fallback_policies_integration_key_sealed_check_pq;
ALTER TABLE mcp_readiness_pagerduty_acknowledgements VALIDATE CONSTRAINT mcp_readiness_pagerduty_acknowledge_signing_secret_sealed_ch_pq;
ALTER TABLE mcp_readiness_pagerduty_policies VALIDATE CONSTRAINT mcp_readiness_pagerduty_policies_integration_key_sealed_chec_pq;
ALTER TABLE neon_project_keys VALIDATE CONSTRAINT neon_project_keys_sealed_key_check_pq;
ALTER TABLE object_storage_s3_credentials VALIDATE CONSTRAINT object_storage_s3_credentials_kid_check_pq;
ALTER TABLE object_storage_workload_credentials VALIDATE CONSTRAINT object_storage_workload_credentials_kid_check_pq;
ALTER TABLE outbound_integration_credential_keys VALIDATE CONSTRAINT outbound_integration_credential_keys_sealed_chk_pq;
ALTER TABLE outbound_integration_credentials VALIDATE CONSTRAINT outbound_integration_credentials_authorization_sealed_check_pq;
ALTER TABLE product_control_email_deliveries VALIDATE CONSTRAINT product_control_email_deliveries_recipient_sealed_check_pq;
ALTER TABLE product_control_email_deliveries VALIDATE CONSTRAINT product_control_email_deliveries_unsubscribe_sealed_check_pq;
ALTER TABLE product_control_email_subscriptions VALIDATE CONSTRAINT product_control_email_subscription_pause_recipient_sealed_ch_pq;
ALTER TABLE product_control_email_subscriptions VALIDATE CONSTRAINT product_control_email_subscriptions_grant_sealed_check_pq;
ALTER TABLE project_environment_clone_checkpoint_pg_connection_values VALIDATE CONSTRAINT project_environment_clone_checkpoint_pg_connec_ciphertext_ch_pq;
ALTER TABLE project_environment_clone_checkpoint_pg_connection_values VALIDATE CONSTRAINT project_environment_clone_checkpoint_pg_connection_key_id_ch_pq;
ALTER TABLE project_environment_clone_checkpoint_postgres_credentials VALIDATE CONSTRAINT project_environment_clone_checkpoint_postgres__ciphertext_ch_pq;
ALTER TABLE project_environment_clone_checkpoint_postgres_credentials VALIDATE CONSTRAINT project_environment_clone_checkpoint_postgres_cred_key_id_ch_pq;
ALTER TABLE project_environment_clone_postgres_archives VALIDATE CONSTRAINT project_environment_clone_postgres_archives_key_id_check_pq;
ALTER TABLE project_environment_clone_postgres_checkpoint_selections VALIDATE CONSTRAINT project_environment_clone_postgres_checkpoint_sele_key_id_ch_pq;
ALTER TABLE project_environment_clone_postgres_contents VALIDATE CONSTRAINT project_environment_clone_postgres_contents_key_id_check_pq;
ALTER TABLE project_environment_clone_postgres_database_plans VALIDATE CONSTRAINT project_environment_clone_postgres_database_plans_key_id_che_pq;
ALTER TABLE project_environment_clone_postgres_database_sql_pins VALIDATE CONSTRAINT project_environment_clone_postgres_database_sql_pi_key_id_ch_pq;
ALTER TABLE project_environment_clone_postgres_inventories VALIDATE CONSTRAINT project_environment_clone_postgres_inventories_key_id_check_pq;
ALTER TABLE project_environment_clone_postgres_membership_plans VALIDATE CONSTRAINT project_environment_clone_postgres_membership_plan_key_id_ch_pq;
ALTER TABLE project_environment_clone_postgres_role_plans VALIDATE CONSTRAINT project_environment_clone_postgres_role_plans_key_id_check_pq;
ALTER TABLE project_environment_clone_postgres_target_sql_pins VALIDATE CONSTRAINT project_environment_clone_postgres_target_sql_pins_key_id_ch_pq;
ALTER TABLE project_environment_clone_postgres_verification_attempts VALIDATE CONSTRAINT project_environment_clone_postgres_verification_at_key_id_ch_pq;
ALTER TABLE project_environment_clone_postgres_verifications VALIDATE CONSTRAINT project_environment_clone_postgres_verifications_key_id_chec_pq;
ALTER TABLE project_environment_secrets VALIDATE CONSTRAINT project_environment_secrets_kid_shape_pq;
ALTER TABLE release_secret_key_retirements VALIDATE CONSTRAINT release_secret_key_retirements_kid_check_pq;
ALTER TABLE sandbox_browser_profiles VALIDATE CONSTRAINT sandbox_browser_profiles_sealed_key_check_pq;
ALTER TABLE secret_group_values VALIDATE CONSTRAINT secret_group_values_kid_shape_pq;
ALTER TABLE snapshots VALIDATE CONSTRAINT snapshots_sealed_key_check_pq;
ALTER TABLE tool_oauth_authorizations VALIDATE CONSTRAINT tool_oauth_authorizations_flow_ciphertext_check_pq;
ALTER TABLE sandbox_egress_proxies VALIDATE CONSTRAINT sandbox_egress_proxies_sealed_url_check_pq;
ALTER TABLE account_subject_keys VALIDATE CONSTRAINT account_subject_keys_key_sealed_chk_pq;
ALTER TABLE consumer_credentials VALIDATE CONSTRAINT consumer_credentials_sealed_chk_pq;
ALTER TABLE postgres_database_tasks VALIDATE CONSTRAINT postgres_database_tasks_login_chk_pq;
ALTER TABLE sandbox_job_secrets VALIDATE CONSTRAINT sandbox_job_secrets_ciphertext_check_pq;
ALTER TABLE consumer_credentials VALIDATE CONSTRAINT consumer_credentials_key_id_chk_pq;
ALTER TABLE agent_handoffs VALIDATE CONSTRAINT agent_handoffs_request_body_check_pq;
ALTER TABLE agent_handoffs VALIDATE CONSTRAINT agent_handoffs_result_body_check_pq;
ALTER TABLE agent_human_inputs VALIDATE CONSTRAINT agent_human_inputs_answer_check_pq;
ALTER TABLE agent_human_inputs VALIDATE CONSTRAINT agent_human_inputs_definition_check_pq;
ALTER TABLE agent_inbox_payloads VALIDATE CONSTRAINT agent_inbox_payloads_body_check_pq;
ALTER TABLE agent_mcp_actions VALIDATE CONSTRAINT agent_mcp_actions_sealed_request_check_pq;
ALTER TABLE agent_mcp_actions VALIDATE CONSTRAINT agent_mcp_actions_sealed_result_check_pq;
ALTER TABLE agent_webhook_receipts VALIDATE CONSTRAINT agent_webhook_receipts_event_body_check_pq;
ALTER TABLE agent_queue_calls VALIDATE CONSTRAINT agent_queue_calls_receipt_check_pq;
ALTER TABLE agent_work_checkpoints VALIDATE CONSTRAINT agent_work_checkpoints_check_pq;
ALTER TABLE agent_work_contracts VALIDATE CONSTRAINT agent_work_contracts_result_schema_check_pq;
ALTER TABLE agent_work_contracts VALIDATE CONSTRAINT agent_work_contracts_validation_errors_check_pq;
ALTER TABLE agent_work_items VALIDATE CONSTRAINT agent_work_items_result_data_check_pq;
ALTER TABLE data_api_mcp_environment_keys VALIDATE CONSTRAINT data_api_mcp_environment_keys_sealed_key_check_pq;
ALTER TABLE secret_syncs VALIDATE CONSTRAINT secret_syncs_token_present_pq;
ALTER TABLE secret_syncs VALIDATE CONSTRAINT secret_syncs_webhook_secret_size_pq;
ALTER TABLE agent_execution_workflows DROP CONSTRAINT IF EXISTS agent_execution_workflows_payload_kid_check;
ALTER TABLE application_standard_log_destinations DROP CONSTRAINT IF EXISTS application_standard_log_destinations_auth_header_sealed_check;
ALTER TABLE crash_captures DROP CONSTRAINT IF EXISTS crash_captures_encryption_chk;
ALTER TABLE data_api_mcp_keys DROP CONSTRAINT IF EXISTS data_api_mcp_keys_sealed_key_check;
ALTER TABLE data_pipeline_alerts DROP CONSTRAINT IF EXISTS data_pipeline_alerts_ciphertext_check;
ALTER TABLE data_pipeline_connections DROP CONSTRAINT IF EXISTS data_pipeline_connections_ciphertext_check;
ALTER TABLE deployment_sidecar_env_reseals DROP CONSTRAINT IF EXISTS deployment_sidecar_env_reseals_kid_check;
ALTER TABLE edge_rule_header_secrets DROP CONSTRAINT IF EXISTS edge_rule_header_secrets_ciphertext_check;
ALTER TABLE edge_tls_certificates DROP CONSTRAINT IF EXISTS edge_tls_certificates_key_kid_check;
ALTER TABLE edge_tls_certificates DROP CONSTRAINT IF EXISTS edge_tls_certificates_key_sealed_check;
ALTER TABLE execution_files DROP CONSTRAINT IF EXISTS execution_files_sealed_key_check;
ALTER TABLE execution_payloads DROP CONSTRAINT IF EXISTS execution_payloads_kid_check;
ALTER TABLE execution_task_versions DROP CONSTRAINT IF EXISTS execution_task_versions_kid_check;
ALTER TABLE github_webhook_secrets DROP CONSTRAINT IF EXISTS github_webhook_secrets_secret_sealed_chk;
ALTER TABLE issue_slack_installations DROP CONSTRAINT IF EXISTS issue_slack_installations_token_sealed_check;
ALTER TABLE issue_slack_interaction_policies DROP CONSTRAINT IF EXISTS issue_slack_interaction_policies_secret_sealed_check;
ALTER TABLE issue_slack_oauth_flows DROP CONSTRAINT IF EXISTS issue_slack_oauth_flows_sealed_check;
ALTER TABLE managed_postgres_live_keys DROP CONSTRAINT IF EXISTS managed_postgres_live_keys_recipient_check;
ALTER TABLE managed_postgres_live_keys DROP CONSTRAINT IF EXISTS managed_postgres_live_keys_sealed_secret_check;
ALTER TABLE managed_postgres_live_logins DROP CONSTRAINT IF EXISTS managed_postgres_live_logins_recipient_check;
ALTER TABLE managed_postgres_live_logins DROP CONSTRAINT IF EXISTS managed_postgres_live_logins_sealed_login_check;
ALTER TABLE managed_realtime_endpoints DROP CONSTRAINT IF EXISTS managed_realtime_tokens_len_chk;
ALTER TABLE mcp_readiness_fallback_policies DROP CONSTRAINT IF EXISTS mcp_readiness_fallback_policies_integration_key_sealed_check;
ALTER TABLE mcp_readiness_pagerduty_acknowledgements DROP CONSTRAINT IF EXISTS mcp_readiness_pagerduty_acknowledge_signing_secret_sealed_check;
ALTER TABLE mcp_readiness_pagerduty_policies DROP CONSTRAINT IF EXISTS mcp_readiness_pagerduty_policies_integration_key_sealed_check;
ALTER TABLE neon_project_keys DROP CONSTRAINT IF EXISTS neon_project_keys_sealed_key_check;
ALTER TABLE object_storage_s3_credentials DROP CONSTRAINT IF EXISTS object_storage_s3_credentials_kid_check;
ALTER TABLE object_storage_workload_credentials DROP CONSTRAINT IF EXISTS object_storage_workload_credentials_kid_check;
ALTER TABLE outbound_integration_credential_keys DROP CONSTRAINT IF EXISTS outbound_integration_credential_keys_sealed_chk;
ALTER TABLE outbound_integration_credentials DROP CONSTRAINT IF EXISTS outbound_integration_credentials_authorization_sealed_check;
ALTER TABLE product_control_email_deliveries DROP CONSTRAINT IF EXISTS product_control_email_deliveries_recipient_sealed_check;
ALTER TABLE product_control_email_deliveries DROP CONSTRAINT IF EXISTS product_control_email_deliveries_unsubscribe_sealed_check;
ALTER TABLE product_control_email_subscriptions DROP CONSTRAINT IF EXISTS product_control_email_subscription_pause_recipient_sealed_check;
ALTER TABLE product_control_email_subscriptions DROP CONSTRAINT IF EXISTS product_control_email_subscriptions_grant_sealed_check;
ALTER TABLE project_environment_clone_checkpoint_pg_connection_values DROP CONSTRAINT IF EXISTS project_environment_clone_checkpoint_pg_connec_ciphertext_check;
ALTER TABLE project_environment_clone_checkpoint_pg_connection_values DROP CONSTRAINT IF EXISTS project_environment_clone_checkpoint_pg_connection_key_id_check;
ALTER TABLE project_environment_clone_checkpoint_postgres_credentials DROP CONSTRAINT IF EXISTS project_environment_clone_checkpoint_postgres__ciphertext_check;
ALTER TABLE project_environment_clone_checkpoint_postgres_credentials DROP CONSTRAINT IF EXISTS project_environment_clone_checkpoint_postgres_cred_key_id_check;
ALTER TABLE project_environment_clone_postgres_archives DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_archives_key_id_check;
ALTER TABLE project_environment_clone_postgres_checkpoint_selections DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_checkpoint_sele_key_id_check;
ALTER TABLE project_environment_clone_postgres_contents DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_contents_key_id_check;
ALTER TABLE project_environment_clone_postgres_database_plans DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_database_plans_key_id_check;
ALTER TABLE project_environment_clone_postgres_database_sql_pins DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_database_sql_pi_key_id_check;
ALTER TABLE project_environment_clone_postgres_inventories DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_inventories_key_id_check;
ALTER TABLE project_environment_clone_postgres_membership_plans DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_membership_plan_key_id_check;
ALTER TABLE project_environment_clone_postgres_role_plans DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_role_plans_key_id_check;
ALTER TABLE project_environment_clone_postgres_target_sql_pins DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_target_sql_pins_key_id_check;
ALTER TABLE project_environment_clone_postgres_verification_attempts DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_verification_at_key_id_check;
ALTER TABLE project_environment_clone_postgres_verifications DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_verifications_key_id_check;
ALTER TABLE project_environment_secrets DROP CONSTRAINT IF EXISTS project_environment_secrets_kid_shape;
ALTER TABLE release_secret_key_retirements DROP CONSTRAINT IF EXISTS release_secret_key_retirements_kid_check;
ALTER TABLE sandbox_browser_profiles DROP CONSTRAINT IF EXISTS sandbox_browser_profiles_sealed_key_check;
ALTER TABLE secret_group_values DROP CONSTRAINT IF EXISTS secret_group_values_kid_shape;
ALTER TABLE snapshots DROP CONSTRAINT IF EXISTS snapshots_sealed_key_check;
ALTER TABLE tool_oauth_authorizations DROP CONSTRAINT IF EXISTS tool_oauth_authorizations_flow_ciphertext_check;
ALTER TABLE sandbox_egress_proxies DROP CONSTRAINT IF EXISTS sandbox_egress_proxies_sealed_url_check;
ALTER TABLE account_subject_keys DROP CONSTRAINT IF EXISTS account_subject_keys_key_sealed_chk;
ALTER TABLE consumer_credentials DROP CONSTRAINT IF EXISTS consumer_credentials_sealed_chk;
ALTER TABLE postgres_database_tasks DROP CONSTRAINT IF EXISTS postgres_database_tasks_login_chk;
ALTER TABLE sandbox_job_secrets DROP CONSTRAINT IF EXISTS sandbox_job_secrets_ciphertext_check;
ALTER TABLE consumer_credentials DROP CONSTRAINT IF EXISTS consumer_credentials_key_id_chk;
ALTER TABLE agent_handoffs DROP CONSTRAINT IF EXISTS agent_handoffs_request_body_check;
ALTER TABLE agent_handoffs DROP CONSTRAINT IF EXISTS agent_handoffs_result_body_check;
ALTER TABLE agent_human_inputs DROP CONSTRAINT IF EXISTS agent_human_inputs_answer_check;
ALTER TABLE agent_human_inputs DROP CONSTRAINT IF EXISTS agent_human_inputs_definition_check;
ALTER TABLE agent_inbox_payloads DROP CONSTRAINT IF EXISTS agent_inbox_payloads_body_check;
ALTER TABLE agent_mcp_actions DROP CONSTRAINT IF EXISTS agent_mcp_actions_sealed_request_check;
ALTER TABLE agent_mcp_actions DROP CONSTRAINT IF EXISTS agent_mcp_actions_sealed_result_check;
ALTER TABLE agent_webhook_receipts DROP CONSTRAINT IF EXISTS agent_webhook_receipts_event_body_check;
ALTER TABLE agent_queue_calls DROP CONSTRAINT IF EXISTS agent_queue_calls_receipt_check;
ALTER TABLE agent_work_checkpoints DROP CONSTRAINT IF EXISTS agent_work_checkpoints_check;
ALTER TABLE agent_work_contracts DROP CONSTRAINT IF EXISTS agent_work_contracts_result_schema_check;
ALTER TABLE agent_work_contracts DROP CONSTRAINT IF EXISTS agent_work_contracts_validation_errors_check;
ALTER TABLE agent_work_items DROP CONSTRAINT IF EXISTS agent_work_items_result_data_check;
ALTER TABLE data_api_mcp_environment_keys DROP CONSTRAINT IF EXISTS data_api_mcp_environment_keys_sealed_key_check;
ALTER TABLE secret_syncs DROP CONSTRAINT IF EXISTS secret_syncs_token_present;
ALTER TABLE secret_syncs DROP CONSTRAINT IF EXISTS secret_syncs_webhook_secret_size;
ALTER TABLE agent_execution_workflows RENAME CONSTRAINT agent_execution_workflows_payload_kid_check_pq TO agent_execution_workflows_payload_kid_check;
ALTER TABLE application_standard_log_destinations RENAME CONSTRAINT application_standard_log_destinations_auth_header_sealed_che_pq TO application_standard_log_destinations_auth_header_sealed_check;
ALTER TABLE crash_captures RENAME CONSTRAINT crash_captures_encryption_chk_pq TO crash_captures_encryption_chk;
ALTER TABLE data_api_mcp_keys RENAME CONSTRAINT data_api_mcp_keys_sealed_key_check_pq TO data_api_mcp_keys_sealed_key_check;
ALTER TABLE data_pipeline_alerts RENAME CONSTRAINT data_pipeline_alerts_ciphertext_check_pq TO data_pipeline_alerts_ciphertext_check;
ALTER TABLE data_pipeline_connections RENAME CONSTRAINT data_pipeline_connections_ciphertext_check_pq TO data_pipeline_connections_ciphertext_check;
ALTER TABLE deployment_sidecar_env_reseals RENAME CONSTRAINT deployment_sidecar_env_reseals_kid_check_pq TO deployment_sidecar_env_reseals_kid_check;
ALTER TABLE edge_rule_header_secrets RENAME CONSTRAINT edge_rule_header_secrets_ciphertext_check_pq TO edge_rule_header_secrets_ciphertext_check;
ALTER TABLE edge_tls_certificates RENAME CONSTRAINT edge_tls_certificates_key_kid_check_pq TO edge_tls_certificates_key_kid_check;
ALTER TABLE edge_tls_certificates RENAME CONSTRAINT edge_tls_certificates_key_sealed_check_pq TO edge_tls_certificates_key_sealed_check;
ALTER TABLE execution_files RENAME CONSTRAINT execution_files_sealed_key_check_pq TO execution_files_sealed_key_check;
ALTER TABLE execution_payloads RENAME CONSTRAINT execution_payloads_kid_check_pq TO execution_payloads_kid_check;
ALTER TABLE execution_task_versions RENAME CONSTRAINT execution_task_versions_kid_check_pq TO execution_task_versions_kid_check;
ALTER TABLE github_webhook_secrets RENAME CONSTRAINT github_webhook_secrets_secret_sealed_chk_pq TO github_webhook_secrets_secret_sealed_chk;
ALTER TABLE issue_slack_installations RENAME CONSTRAINT issue_slack_installations_token_sealed_check_pq TO issue_slack_installations_token_sealed_check;
ALTER TABLE issue_slack_interaction_policies RENAME CONSTRAINT issue_slack_interaction_policies_secret_sealed_check_pq TO issue_slack_interaction_policies_secret_sealed_check;
ALTER TABLE issue_slack_oauth_flows RENAME CONSTRAINT issue_slack_oauth_flows_sealed_check_pq TO issue_slack_oauth_flows_sealed_check;
ALTER TABLE managed_postgres_live_keys RENAME CONSTRAINT managed_postgres_live_keys_recipient_check_pq TO managed_postgres_live_keys_recipient_check;
ALTER TABLE managed_postgres_live_keys RENAME CONSTRAINT managed_postgres_live_keys_sealed_secret_check_pq TO managed_postgres_live_keys_sealed_secret_check;
ALTER TABLE managed_postgres_live_logins RENAME CONSTRAINT managed_postgres_live_logins_recipient_check_pq TO managed_postgres_live_logins_recipient_check;
ALTER TABLE managed_postgres_live_logins RENAME CONSTRAINT managed_postgres_live_logins_sealed_login_check_pq TO managed_postgres_live_logins_sealed_login_check;
ALTER TABLE managed_realtime_endpoints RENAME CONSTRAINT managed_realtime_tokens_len_chk_pq TO managed_realtime_tokens_len_chk;
ALTER TABLE mcp_readiness_fallback_policies RENAME CONSTRAINT mcp_readiness_fallback_policies_integration_key_sealed_check_pq TO mcp_readiness_fallback_policies_integration_key_sealed_check;
ALTER TABLE mcp_readiness_pagerduty_acknowledgements RENAME CONSTRAINT mcp_readiness_pagerduty_acknowledge_signing_secret_sealed_ch_pq TO mcp_readiness_pagerduty_acknowledge_signing_secret_sealed_check;
ALTER TABLE mcp_readiness_pagerduty_policies RENAME CONSTRAINT mcp_readiness_pagerduty_policies_integration_key_sealed_chec_pq TO mcp_readiness_pagerduty_policies_integration_key_sealed_check;
ALTER TABLE neon_project_keys RENAME CONSTRAINT neon_project_keys_sealed_key_check_pq TO neon_project_keys_sealed_key_check;
ALTER TABLE object_storage_s3_credentials RENAME CONSTRAINT object_storage_s3_credentials_kid_check_pq TO object_storage_s3_credentials_kid_check;
ALTER TABLE object_storage_workload_credentials RENAME CONSTRAINT object_storage_workload_credentials_kid_check_pq TO object_storage_workload_credentials_kid_check;
ALTER TABLE outbound_integration_credential_keys RENAME CONSTRAINT outbound_integration_credential_keys_sealed_chk_pq TO outbound_integration_credential_keys_sealed_chk;
ALTER TABLE outbound_integration_credentials RENAME CONSTRAINT outbound_integration_credentials_authorization_sealed_check_pq TO outbound_integration_credentials_authorization_sealed_check;
ALTER TABLE product_control_email_deliveries RENAME CONSTRAINT product_control_email_deliveries_recipient_sealed_check_pq TO product_control_email_deliveries_recipient_sealed_check;
ALTER TABLE product_control_email_deliveries RENAME CONSTRAINT product_control_email_deliveries_unsubscribe_sealed_check_pq TO product_control_email_deliveries_unsubscribe_sealed_check;
ALTER TABLE product_control_email_subscriptions RENAME CONSTRAINT product_control_email_subscription_pause_recipient_sealed_ch_pq TO product_control_email_subscription_pause_recipient_sealed_check;
ALTER TABLE product_control_email_subscriptions RENAME CONSTRAINT product_control_email_subscriptions_grant_sealed_check_pq TO product_control_email_subscriptions_grant_sealed_check;
ALTER TABLE project_environment_clone_checkpoint_pg_connection_values RENAME CONSTRAINT project_environment_clone_checkpoint_pg_connec_ciphertext_ch_pq TO project_environment_clone_checkpoint_pg_connec_ciphertext_check;
ALTER TABLE project_environment_clone_checkpoint_pg_connection_values RENAME CONSTRAINT project_environment_clone_checkpoint_pg_connection_key_id_ch_pq TO project_environment_clone_checkpoint_pg_connection_key_id_check;
ALTER TABLE project_environment_clone_checkpoint_postgres_credentials RENAME CONSTRAINT project_environment_clone_checkpoint_postgres__ciphertext_ch_pq TO project_environment_clone_checkpoint_postgres__ciphertext_check;
ALTER TABLE project_environment_clone_checkpoint_postgres_credentials RENAME CONSTRAINT project_environment_clone_checkpoint_postgres_cred_key_id_ch_pq TO project_environment_clone_checkpoint_postgres_cred_key_id_check;
ALTER TABLE project_environment_clone_postgres_archives RENAME CONSTRAINT project_environment_clone_postgres_archives_key_id_check_pq TO project_environment_clone_postgres_archives_key_id_check;
ALTER TABLE project_environment_clone_postgres_checkpoint_selections RENAME CONSTRAINT project_environment_clone_postgres_checkpoint_sele_key_id_ch_pq TO project_environment_clone_postgres_checkpoint_sele_key_id_check;
ALTER TABLE project_environment_clone_postgres_contents RENAME CONSTRAINT project_environment_clone_postgres_contents_key_id_check_pq TO project_environment_clone_postgres_contents_key_id_check;
ALTER TABLE project_environment_clone_postgres_database_plans RENAME CONSTRAINT project_environment_clone_postgres_database_plans_key_id_che_pq TO project_environment_clone_postgres_database_plans_key_id_check;
ALTER TABLE project_environment_clone_postgres_database_sql_pins RENAME CONSTRAINT project_environment_clone_postgres_database_sql_pi_key_id_ch_pq TO project_environment_clone_postgres_database_sql_pi_key_id_check;
ALTER TABLE project_environment_clone_postgres_inventories RENAME CONSTRAINT project_environment_clone_postgres_inventories_key_id_check_pq TO project_environment_clone_postgres_inventories_key_id_check;
ALTER TABLE project_environment_clone_postgres_membership_plans RENAME CONSTRAINT project_environment_clone_postgres_membership_plan_key_id_ch_pq TO project_environment_clone_postgres_membership_plan_key_id_check;
ALTER TABLE project_environment_clone_postgres_role_plans RENAME CONSTRAINT project_environment_clone_postgres_role_plans_key_id_check_pq TO project_environment_clone_postgres_role_plans_key_id_check;
ALTER TABLE project_environment_clone_postgres_target_sql_pins RENAME CONSTRAINT project_environment_clone_postgres_target_sql_pins_key_id_ch_pq TO project_environment_clone_postgres_target_sql_pins_key_id_check;
ALTER TABLE project_environment_clone_postgres_verification_attempts RENAME CONSTRAINT project_environment_clone_postgres_verification_at_key_id_ch_pq TO project_environment_clone_postgres_verification_at_key_id_check;
ALTER TABLE project_environment_clone_postgres_verifications RENAME CONSTRAINT project_environment_clone_postgres_verifications_key_id_chec_pq TO project_environment_clone_postgres_verifications_key_id_check;
ALTER TABLE project_environment_secrets RENAME CONSTRAINT project_environment_secrets_kid_shape_pq TO project_environment_secrets_kid_shape;
ALTER TABLE release_secret_key_retirements RENAME CONSTRAINT release_secret_key_retirements_kid_check_pq TO release_secret_key_retirements_kid_check;
ALTER TABLE sandbox_browser_profiles RENAME CONSTRAINT sandbox_browser_profiles_sealed_key_check_pq TO sandbox_browser_profiles_sealed_key_check;
ALTER TABLE secret_group_values RENAME CONSTRAINT secret_group_values_kid_shape_pq TO secret_group_values_kid_shape;
ALTER TABLE snapshots RENAME CONSTRAINT snapshots_sealed_key_check_pq TO snapshots_sealed_key_check;
ALTER TABLE tool_oauth_authorizations RENAME CONSTRAINT tool_oauth_authorizations_flow_ciphertext_check_pq TO tool_oauth_authorizations_flow_ciphertext_check;
ALTER TABLE sandbox_egress_proxies RENAME CONSTRAINT sandbox_egress_proxies_sealed_url_check_pq TO sandbox_egress_proxies_sealed_url_check;
ALTER TABLE account_subject_keys RENAME CONSTRAINT account_subject_keys_key_sealed_chk_pq TO account_subject_keys_key_sealed_chk;
ALTER TABLE consumer_credentials RENAME CONSTRAINT consumer_credentials_sealed_chk_pq TO consumer_credentials_sealed_chk;
ALTER TABLE postgres_database_tasks RENAME CONSTRAINT postgres_database_tasks_login_chk_pq TO postgres_database_tasks_login_chk;
ALTER TABLE sandbox_job_secrets RENAME CONSTRAINT sandbox_job_secrets_ciphertext_check_pq TO sandbox_job_secrets_ciphertext_check;
ALTER TABLE consumer_credentials RENAME CONSTRAINT consumer_credentials_key_id_chk_pq TO consumer_credentials_key_id_chk;
ALTER TABLE agent_handoffs RENAME CONSTRAINT agent_handoffs_request_body_check_pq TO agent_handoffs_request_body_check;
ALTER TABLE agent_handoffs RENAME CONSTRAINT agent_handoffs_result_body_check_pq TO agent_handoffs_result_body_check;
ALTER TABLE agent_human_inputs RENAME CONSTRAINT agent_human_inputs_answer_check_pq TO agent_human_inputs_answer_check;
ALTER TABLE agent_human_inputs RENAME CONSTRAINT agent_human_inputs_definition_check_pq TO agent_human_inputs_definition_check;
ALTER TABLE agent_inbox_payloads RENAME CONSTRAINT agent_inbox_payloads_body_check_pq TO agent_inbox_payloads_body_check;
ALTER TABLE agent_mcp_actions RENAME CONSTRAINT agent_mcp_actions_sealed_request_check_pq TO agent_mcp_actions_sealed_request_check;
ALTER TABLE agent_mcp_actions RENAME CONSTRAINT agent_mcp_actions_sealed_result_check_pq TO agent_mcp_actions_sealed_result_check;
ALTER TABLE agent_webhook_receipts RENAME CONSTRAINT agent_webhook_receipts_event_body_check_pq TO agent_webhook_receipts_event_body_check;
ALTER TABLE agent_queue_calls RENAME CONSTRAINT agent_queue_calls_receipt_check_pq TO agent_queue_calls_receipt_check;
ALTER TABLE agent_work_checkpoints RENAME CONSTRAINT agent_work_checkpoints_check_pq TO agent_work_checkpoints_check;
ALTER TABLE agent_work_contracts RENAME CONSTRAINT agent_work_contracts_result_schema_check_pq TO agent_work_contracts_result_schema_check;
ALTER TABLE agent_work_contracts RENAME CONSTRAINT agent_work_contracts_validation_errors_check_pq TO agent_work_contracts_validation_errors_check;
ALTER TABLE agent_work_items RENAME CONSTRAINT agent_work_items_result_data_check_pq TO agent_work_items_result_data_check;
ALTER TABLE data_api_mcp_environment_keys RENAME CONSTRAINT data_api_mcp_environment_keys_sealed_key_check_pq TO data_api_mcp_environment_keys_sealed_key_check;
ALTER TABLE secret_syncs RENAME CONSTRAINT secret_syncs_token_present_pq TO secret_syncs_token_present;
ALTER TABLE secret_syncs RENAME CONSTRAINT secret_syncs_webhook_secret_size_pq TO secret_syncs_webhook_secret_size;

-- +goose Down
SET lock_timeout = '5s';
-- The rollback runs only while every row still fits the narrower CHECKs
-- (the guard below), so it deletes nothing and leaves no row that a later
-- UPDATE would fail. The restored CHECKs stay NOT VALID, so no swap holds a
-- lock for a scan the guard already made, and they refuse new hybrid writes
-- again. Each takes its old name back the same way the Up gave it to the
-- wider one.

-- +goose StatementBegin
-- Refuse the rollback while any row needs a wider CHECK (a hybrid key id or
-- envelope): Postgres checks a NOT VALID CHECK on every UPDATE, so a restored
-- narrow CHECK would fail each later update of such a row. Re-seal those rows
-- to a classic key first.
DO $pq_guard$
DECLARE
  blocked text[] := '{}';
BEGIN
  IF EXISTS (SELECT 1 FROM agent_execution_workflows WHERE NOT ((((payload_kid = ''::text) AND (status = ANY (ARRAY['succeeded'::text, 'failed'::text]))) OR (((length(payload_kid) >= 1) AND (length(payload_kid) <= 255)) AND (status = ANY (ARRAY['queued'::text, 'running'::text])))))) THEN
    blocked := array_append(blocked, 'agent_execution_workflows');
  END IF;
  IF EXISTS (SELECT 1 FROM application_standard_log_destinations WHERE NOT ((octet_length(auth_header_sealed) <= 8192))) THEN
    blocked := array_append(blocked, 'application_standard_log_destinations');
  END IF;
  IF EXISTS (SELECT 1 FROM crash_captures WHERE NOT (((plaintext_state = ANY (ARRAY['present'::text, 'purging'::text, 'absent'::text, 'staging'::text, 'staged'::text, 'sealed'::text])) AND ((encrypted_at IS NULL) OR (status = ANY (ARRAY['ready'::text, 'expired'::text]))) AND ((status = 'expired'::text) OR ((encrypted_at IS NULL) = (plaintext_state = 'present'::text))) AND ((status = 'expired'::text) OR ((encrypted_at IS NULL) = (sealed_key IS NULL))) AND ((status <> 'expired'::text) OR ((sealed_key IS NULL) AND (plaintext_state = 'absent'::text))) AND ((plaintext_state <> 'sealed'::text) OR (status = 'ready'::text)) AND ((sealed_key IS NULL) OR ((octet_length(sealed_key) >= 1) AND (octet_length(sealed_key) <= 4096)))))) THEN
    blocked := array_append(blocked, 'crash_captures');
  END IF;
  IF EXISTS (SELECT 1 FROM data_api_mcp_keys WHERE NOT (((octet_length(sealed_key) >= 1) AND (octet_length(sealed_key) <= 8192)))) THEN
    blocked := array_append(blocked, 'data_api_mcp_keys');
  END IF;
  IF EXISTS (SELECT 1 FROM data_pipeline_alerts WHERE NOT ((octet_length(ciphertext) <= 16384))) THEN
    blocked := array_append(blocked, 'data_pipeline_alerts');
  END IF;
  IF EXISTS (SELECT 1 FROM data_pipeline_connections WHERE NOT (((octet_length(ciphertext) >= 1) AND (octet_length(ciphertext) <= 16384)))) THEN
    blocked := array_append(blocked, 'data_pipeline_connections');
  END IF;
  IF EXISTS (SELECT 1 FROM deployment_sidecar_env_reseals WHERE NOT ((kid ~ '^age1[0-9a-z]{58}$'::text))) THEN
    blocked := array_append(blocked, 'deployment_sidecar_env_reseals');
  END IF;
  IF EXISTS (SELECT 1 FROM edge_rule_header_secrets WHERE NOT (((octet_length(ciphertext) >= 1) AND (octet_length(ciphertext) <= 16384)))) THEN
    blocked := array_append(blocked, 'edge_rule_header_secrets');
  END IF;
  IF EXISTS (SELECT 1 FROM edge_tls_certificates WHERE NOT (((octet_length(key_kid) >= 1) AND (octet_length(key_kid) <= 256))) OR NOT (((octet_length(key_sealed) >= 1) AND (octet_length(key_sealed) <= 65536)))) THEN
    blocked := array_append(blocked, 'edge_tls_certificates');
  END IF;
  IF EXISTS (SELECT 1 FROM execution_files WHERE NOT (((octet_length(sealed_key) >= 1) AND (octet_length(sealed_key) <= 8192)))) THEN
    blocked := array_append(blocked, 'execution_files');
  END IF;
  IF EXISTS (SELECT 1 FROM execution_payloads WHERE NOT (((length(kid) >= 1) AND (length(kid) <= 255)))) THEN
    blocked := array_append(blocked, 'execution_payloads');
  END IF;
  IF EXISTS (SELECT 1 FROM execution_task_versions WHERE NOT (((length(kid) >= 1) AND (length(kid) <= 200)))) THEN
    blocked := array_append(blocked, 'execution_task_versions');
  END IF;
  IF EXISTS (SELECT 1 FROM github_webhook_secrets WHERE NOT (((secret_sealed IS NULL) OR ((octet_length(secret_sealed) >= 1) AND (octet_length(secret_sealed) <= 4096))))) THEN
    blocked := array_append(blocked, 'github_webhook_secrets');
  END IF;
  IF EXISTS (SELECT 1 FROM issue_slack_installations WHERE NOT ((octet_length(token_sealed) <= 8192))) THEN
    blocked := array_append(blocked, 'issue_slack_installations');
  END IF;
  IF EXISTS (SELECT 1 FROM issue_slack_interaction_policies WHERE NOT (((octet_length(secret_sealed) >= 1) AND (octet_length(secret_sealed) <= 8192)))) THEN
    blocked := array_append(blocked, 'issue_slack_interaction_policies');
  END IF;
  IF EXISTS (SELECT 1 FROM issue_slack_oauth_flows WHERE NOT (((octet_length(sealed) >= 1) AND (octet_length(sealed) <= 16384)))) THEN
    blocked := array_append(blocked, 'issue_slack_oauth_flows');
  END IF;
  IF EXISTS (SELECT 1 FROM managed_postgres_live_keys WHERE NOT ((recipient ~ '^age1[0-9a-z]{58}$'::text)) OR NOT (((octet_length(sealed_secret) >= 1) AND (octet_length(sealed_secret) <= 4096)))) THEN
    blocked := array_append(blocked, 'managed_postgres_live_keys');
  END IF;
  IF EXISTS (SELECT 1 FROM managed_postgres_live_logins WHERE NOT ((recipient ~ '^age1[0-9a-z]{58}$'::text)) OR NOT (((octet_length(sealed_login) >= 1) AND (octet_length(sealed_login) <= 8192)))) THEN
    blocked := array_append(blocked, 'managed_postgres_live_logins');
  END IF;
  IF EXISTS (SELECT 1 FROM managed_realtime_endpoints WHERE NOT (((octet_length(callback_auth_token_sealed) <= 4096) AND (octet_length(auth_token_sealed) <= 4096) AND (octet_length(auth_token_previous_sealed) <= 4096)))) THEN
    blocked := array_append(blocked, 'managed_realtime_endpoints');
  END IF;
  IF EXISTS (SELECT 1 FROM mcp_readiness_fallback_policies WHERE NOT ((octet_length(integration_key_sealed) <= 4096))) THEN
    blocked := array_append(blocked, 'mcp_readiness_fallback_policies');
  END IF;
  IF EXISTS (SELECT 1 FROM mcp_readiness_pagerduty_acknowledgements WHERE NOT ((octet_length(signing_secret_sealed) <= 4096))) THEN
    blocked := array_append(blocked, 'mcp_readiness_pagerduty_acknowledgements');
  END IF;
  IF EXISTS (SELECT 1 FROM mcp_readiness_pagerduty_policies WHERE NOT ((octet_length(integration_key_sealed) <= 4096))) THEN
    blocked := array_append(blocked, 'mcp_readiness_pagerduty_policies');
  END IF;
  IF EXISTS (SELECT 1 FROM neon_project_keys WHERE NOT (((octet_length(sealed_key) >= 1) AND (octet_length(sealed_key) <= 8192)))) THEN
    blocked := array_append(blocked, 'neon_project_keys');
  END IF;
  IF EXISTS (SELECT 1 FROM object_storage_s3_credentials WHERE NOT (((length(kid) >= 1) AND (length(kid) <= 255)))) THEN
    blocked := array_append(blocked, 'object_storage_s3_credentials');
  END IF;
  IF EXISTS (SELECT 1 FROM object_storage_workload_credentials WHERE NOT (((length(kid) >= 1) AND (length(kid) <= 255)))) THEN
    blocked := array_append(blocked, 'object_storage_workload_credentials');
  END IF;
  IF EXISTS (SELECT 1 FROM outbound_integration_credential_keys WHERE NOT (((octet_length(authorization_sealed) >= 1) AND (octet_length(authorization_sealed) <= 65536)))) THEN
    blocked := array_append(blocked, 'outbound_integration_credential_keys');
  END IF;
  IF EXISTS (SELECT 1 FROM outbound_integration_credentials WHERE NOT (((octet_length(authorization_sealed) >= 1) AND (octet_length(authorization_sealed) <= 65536)))) THEN
    blocked := array_append(blocked, 'outbound_integration_credentials');
  END IF;
  IF EXISTS (SELECT 1 FROM product_control_email_deliveries WHERE NOT ((octet_length(recipient_sealed) <= 4096)) OR NOT ((octet_length(unsubscribe_sealed) <= 4096))) THEN
    blocked := array_append(blocked, 'product_control_email_deliveries');
  END IF;
  IF EXISTS (SELECT 1 FROM product_control_email_subscriptions WHERE NOT ((octet_length(pause_recipient_sealed) <= 4096)) OR NOT ((octet_length(grant_sealed) <= 4096))) THEN
    blocked := array_append(blocked, 'product_control_email_subscriptions');
  END IF;
  IF EXISTS (SELECT 1 FROM project_environment_clone_checkpoint_pg_connection_values WHERE NOT (((octet_length(ciphertext) >= 1) AND (octet_length(ciphertext) <= 4096))) OR NOT (((length(key_id) >= 1) AND (length(key_id) <= 255)))) THEN
    blocked := array_append(blocked, 'project_environment_clone_checkpoint_pg_connection_values');
  END IF;
  IF EXISTS (SELECT 1 FROM project_environment_clone_checkpoint_postgres_credentials WHERE NOT (((octet_length(ciphertext) >= 1) AND (octet_length(ciphertext) <= 4096))) OR NOT (((length(key_id) >= 1) AND (length(key_id) <= 255)))) THEN
    blocked := array_append(blocked, 'project_environment_clone_checkpoint_postgres_credentials');
  END IF;
  IF EXISTS (SELECT 1 FROM project_environment_clone_postgres_archives WHERE NOT ((key_id ~ '^age1[0-9a-z]{58}$'::text))) THEN
    blocked := array_append(blocked, 'project_environment_clone_postgres_archives');
  END IF;
  IF EXISTS (SELECT 1 FROM project_environment_clone_postgres_checkpoint_selections WHERE NOT (((key_id <> ''::text) AND (length(key_id) <= 255)))) THEN
    blocked := array_append(blocked, 'project_environment_clone_postgres_checkpoint_selections');
  END IF;
  IF EXISTS (SELECT 1 FROM project_environment_clone_postgres_contents WHERE NOT ((key_id ~ '^age1[0-9a-z]{58}$'::text))) THEN
    blocked := array_append(blocked, 'project_environment_clone_postgres_contents');
  END IF;
  IF EXISTS (SELECT 1 FROM project_environment_clone_postgres_database_plans WHERE NOT ((key_id ~ '^age1[0-9a-z]{58}$'::text))) THEN
    blocked := array_append(blocked, 'project_environment_clone_postgres_database_plans');
  END IF;
  IF EXISTS (SELECT 1 FROM project_environment_clone_postgres_database_sql_pins WHERE NOT ((key_id ~ '^age1[0-9a-z]{58}$'::text))) THEN
    blocked := array_append(blocked, 'project_environment_clone_postgres_database_sql_pins');
  END IF;
  IF EXISTS (SELECT 1 FROM project_environment_clone_postgres_inventories WHERE NOT ((key_id ~ '^age1[0-9a-z]{58}$'::text))) THEN
    blocked := array_append(blocked, 'project_environment_clone_postgres_inventories');
  END IF;
  IF EXISTS (SELECT 1 FROM project_environment_clone_postgres_membership_plans WHERE NOT ((key_id ~ '^age1[0-9a-z]{58}$'::text))) THEN
    blocked := array_append(blocked, 'project_environment_clone_postgres_membership_plans');
  END IF;
  IF EXISTS (SELECT 1 FROM project_environment_clone_postgres_role_plans WHERE NOT ((key_id ~ '^age1[0-9a-z]{58}$'::text))) THEN
    blocked := array_append(blocked, 'project_environment_clone_postgres_role_plans');
  END IF;
  IF EXISTS (SELECT 1 FROM project_environment_clone_postgres_target_sql_pins WHERE NOT ((key_id ~ '^age1[0-9a-z]{58}$'::text))) THEN
    blocked := array_append(blocked, 'project_environment_clone_postgres_target_sql_pins');
  END IF;
  IF EXISTS (SELECT 1 FROM project_environment_clone_postgres_verification_attempts WHERE NOT ((key_id ~ '^age1[0-9a-z]{58}$'::text))) THEN
    blocked := array_append(blocked, 'project_environment_clone_postgres_verification_attempts');
  END IF;
  IF EXISTS (SELECT 1 FROM project_environment_clone_postgres_verifications WHERE NOT ((key_id ~ '^age1[0-9a-z]{58}$'::text))) THEN
    blocked := array_append(blocked, 'project_environment_clone_postgres_verifications');
  END IF;
  IF EXISTS (SELECT 1 FROM project_environment_secrets WHERE NOT (((kid ~ '^age1[a-z0-9]+$'::text) AND (length(kid) <= 128)))) THEN
    blocked := array_append(blocked, 'project_environment_secrets');
  END IF;
  IF EXISTS (SELECT 1 FROM release_secret_key_retirements WHERE NOT ((kid ~ '^age1[0-9a-z]{58}$'::text))) THEN
    blocked := array_append(blocked, 'release_secret_key_retirements');
  END IF;
  IF EXISTS (SELECT 1 FROM sandbox_browser_profiles WHERE NOT (((sealed_key IS NULL) OR ((octet_length(sealed_key) >= 1) AND (octet_length(sealed_key) <= 4096))))) THEN
    blocked := array_append(blocked, 'sandbox_browser_profiles');
  END IF;
  IF EXISTS (SELECT 1 FROM secret_group_values WHERE NOT (((kid ~ '^age1[a-z0-9]+$'::text) AND (length(kid) <= 128)))) THEN
    blocked := array_append(blocked, 'secret_group_values');
  END IF;
  IF EXISTS (SELECT 1 FROM snapshots WHERE NOT ((((sealed_key IS NULL) AND (sealed_capture_id IS NULL)) OR ((sealed_key IS NOT NULL) AND (sealed_capture_id IS NOT NULL) AND ((octet_length(sealed_key) >= 1) AND (octet_length(sealed_key) <= 4096)) AND (storage_key ~~ (('%/captures/'::text || (sealed_capture_id)::text) || '/v2/mem'::text)))))) THEN
    blocked := array_append(blocked, 'snapshots');
  END IF;
  IF EXISTS (SELECT 1 FROM tool_oauth_authorizations WHERE NOT (((flow_ciphertext IS NULL) OR ((octet_length(flow_ciphertext) >= 1) AND (octet_length(flow_ciphertext) <= 16384))))) THEN
    blocked := array_append(blocked, 'tool_oauth_authorizations');
  END IF;
  IF EXISTS (SELECT 1 FROM sandbox_egress_proxies WHERE NOT (((octet_length(sealed_url) >= 1) AND (octet_length(sealed_url) <= 8192)))) THEN
    blocked := array_append(blocked, 'sandbox_egress_proxies');
  END IF;
  IF EXISTS (SELECT 1 FROM account_subject_keys WHERE NOT (((octet_length(key_sealed) >= 1) AND (octet_length(key_sealed) <= 4096)))) THEN
    blocked := array_append(blocked, 'account_subject_keys');
  END IF;
  IF EXISTS (SELECT 1 FROM consumer_credentials WHERE NOT (((octet_length(sealed_value) >= 1) AND (octet_length(sealed_value) <= 16384)))) THEN
    blocked := array_append(blocked, 'consumer_credentials');
  END IF;
  IF EXISTS (SELECT 1 FROM postgres_database_tasks WHERE NOT ((((credential_ciphertext IS NULL) OR ((login_issued_at IS NOT NULL) AND ((octet_length(credential_ciphertext) >= 1) AND (octet_length(credential_ciphertext) <= 16384)))) AND ((login_disabled_at IS NULL) OR (status = ANY (ARRAY['succeeded'::text, 'failed'::text, 'timed_out'::text, 'cancelled'::text]))) AND ((login_disabled_at IS NULL) OR (credential_ciphertext IS NULL))))) THEN
    blocked := array_append(blocked, 'postgres_database_tasks');
  END IF;
  IF EXISTS (SELECT 1 FROM sandbox_job_secrets WHERE NOT (((octet_length(ciphertext) >= 1) AND (octet_length(ciphertext) <= 8192)))) THEN
    blocked := array_append(blocked, 'sandbox_job_secrets');
  END IF;
  IF EXISTS (SELECT 1 FROM consumer_credentials WHERE NOT ((char_length(key_id) <= 128))) THEN
    blocked := array_append(blocked, 'consumer_credentials');
  END IF;
  IF EXISTS (SELECT 1 FROM agent_handoffs WHERE NOT (((octet_length(request_body) >= 1) AND (octet_length(request_body) <= 2304)))) THEN
    blocked := array_append(blocked, 'agent_handoffs');
  END IF;
  IF EXISTS (SELECT 1 FROM agent_handoffs WHERE NOT (((octet_length(result_body) >= 1) AND (octet_length(result_body) <= 2304)))) THEN
    blocked := array_append(blocked, 'agent_handoffs');
  END IF;
  IF EXISTS (SELECT 1 FROM agent_human_inputs WHERE NOT (((octet_length(answer) >= 1) AND (octet_length(answer) <= 2144)))) THEN
    blocked := array_append(blocked, 'agent_human_inputs');
  END IF;
  IF EXISTS (SELECT 1 FROM agent_human_inputs WHERE NOT (((octet_length(definition) >= 1) AND (octet_length(definition) <= 2624)))) THEN
    blocked := array_append(blocked, 'agent_human_inputs');
  END IF;
  IF EXISTS (SELECT 1 FROM agent_inbox_payloads WHERE NOT (((octet_length(body) >= 1) AND (octet_length(body) <= 8192)))) THEN
    blocked := array_append(blocked, 'agent_inbox_payloads');
  END IF;
  IF EXISTS (SELECT 1 FROM agent_mcp_actions WHERE NOT (((octet_length(sealed_request) >= 1) AND (octet_length(sealed_request) <= 65536)))) THEN
    blocked := array_append(blocked, 'agent_mcp_actions');
  END IF;
  IF EXISTS (SELECT 1 FROM agent_mcp_actions WHERE NOT (((octet_length(sealed_result) >= 1) AND (octet_length(sealed_result) <= 65536)))) THEN
    blocked := array_append(blocked, 'agent_mcp_actions');
  END IF;
  IF EXISTS (SELECT 1 FROM agent_webhook_receipts WHERE NOT (((octet_length(event_body) >= 1) AND (octet_length(event_body) <= 3072)))) THEN
    blocked := array_append(blocked, 'agent_webhook_receipts');
  END IF;
  IF EXISTS (SELECT 1 FROM agent_queue_calls WHERE NOT (((octet_length(receipt) >= 1) AND (octet_length(receipt) <= 2048)))) THEN
    blocked := array_append(blocked, 'agent_queue_calls');
  END IF;
  IF EXISTS (SELECT 1 FROM agent_work_checkpoints WHERE NOT ((((state_data IS NULL) AND (completed = 0) AND (total = 0)) OR ((state_data IS NOT NULL) AND ((octet_length(state_data) >= 1) AND (octet_length(state_data) <= 2048)) AND (total > 0) AND ((completed >= 0) AND (completed <= total)))))) THEN
    blocked := array_append(blocked, 'agent_work_checkpoints');
  END IF;
  IF EXISTS (SELECT 1 FROM agent_work_contracts WHERE NOT (((octet_length(result_schema) >= 1) AND (octet_length(result_schema) <= 2048)))) THEN
    blocked := array_append(blocked, 'agent_work_contracts');
  END IF;
  IF EXISTS (SELECT 1 FROM agent_work_contracts WHERE NOT (((octet_length(validation_errors) >= 1) AND (octet_length(validation_errors) <= 1792)))) THEN
    blocked := array_append(blocked, 'agent_work_contracts');
  END IF;
  IF EXISTS (SELECT 1 FROM agent_work_items WHERE NOT (((octet_length(result_data) >= 1) AND (octet_length(result_data) <= 2048)))) THEN
    blocked := array_append(blocked, 'agent_work_items');
  END IF;
  IF EXISTS (SELECT 1 FROM data_api_mcp_environment_keys WHERE NOT (((octet_length(sealed_key) >= 1) AND (octet_length(sealed_key) <= 8192)))) THEN
    blocked := array_append(blocked, 'data_api_mcp_environment_keys');
  END IF;
  IF EXISTS (SELECT 1 FROM secret_syncs WHERE NOT (((octet_length(token_sealed) >= 1) AND (octet_length(token_sealed) <= 8192)))) THEN
    blocked := array_append(blocked, 'secret_syncs');
  END IF;
  IF EXISTS (SELECT 1 FROM secret_syncs WHERE NOT (((webhook_secret_sealed IS NULL) OR ((octet_length(webhook_secret_sealed) >= 1) AND (octet_length(webhook_secret_sealed) <= 8192))))) THEN
    blocked := array_append(blocked, 'secret_syncs');
  END IF;
  IF cardinality(blocked) > 0 THEN
    RAISE EXCEPTION 'ADR-20261203090749 rollback: rows in % need the hybrid limits; re-seal them to a classic key first', array_to_string(blocked, ', ');
  END IF;
END
$pq_guard$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $restore1$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_execution_workflows'::regclass AND conname = 'agent_execution_workflows_payload_kid_check_v0') THEN
    ALTER TABLE agent_execution_workflows ADD CONSTRAINT agent_execution_workflows_payload_kid_check_v0
      CHECK ((((payload_kid = ''::text) AND (status = ANY (ARRAY['succeeded'::text, 'failed'::text]))) OR (((length(payload_kid) >= 1) AND (length(payload_kid) <= 255)) AND (status = ANY (ARRAY['queued'::text, 'running'::text]))))) NOT VALID;
  END IF;
END
$restore1$;
-- +goose StatementEnd
ALTER TABLE agent_execution_workflows DROP CONSTRAINT IF EXISTS agent_execution_workflows_payload_kid_check;
ALTER TABLE agent_execution_workflows RENAME CONSTRAINT agent_execution_workflows_payload_kid_check_v0 TO agent_execution_workflows_payload_kid_check;
-- +goose StatementBegin
DO $restore2$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'application_standard_log_destinations'::regclass AND conname = 'application_standard_log_destinations_auth_header_sealed_che_v0') THEN
    ALTER TABLE application_standard_log_destinations ADD CONSTRAINT application_standard_log_destinations_auth_header_sealed_che_v0
      CHECK ((octet_length(auth_header_sealed) <= 8192)) NOT VALID;
  END IF;
END
$restore2$;
-- +goose StatementEnd
ALTER TABLE application_standard_log_destinations DROP CONSTRAINT IF EXISTS application_standard_log_destinations_auth_header_sealed_check;
ALTER TABLE application_standard_log_destinations RENAME CONSTRAINT application_standard_log_destinations_auth_header_sealed_che_v0 TO application_standard_log_destinations_auth_header_sealed_check;
-- +goose StatementBegin
DO $restore3$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'crash_captures'::regclass AND conname = 'crash_captures_encryption_chk_v0') THEN
    ALTER TABLE crash_captures ADD CONSTRAINT crash_captures_encryption_chk_v0
      CHECK (((plaintext_state = ANY (ARRAY['present'::text, 'purging'::text, 'absent'::text, 'staging'::text, 'staged'::text, 'sealed'::text])) AND ((encrypted_at IS NULL) OR (status = ANY (ARRAY['ready'::text, 'expired'::text]))) AND ((status = 'expired'::text) OR ((encrypted_at IS NULL) = (plaintext_state = 'present'::text))) AND ((status = 'expired'::text) OR ((encrypted_at IS NULL) = (sealed_key IS NULL))) AND ((status <> 'expired'::text) OR ((sealed_key IS NULL) AND (plaintext_state = 'absent'::text))) AND ((plaintext_state <> 'sealed'::text) OR (status = 'ready'::text)) AND ((sealed_key IS NULL) OR ((octet_length(sealed_key) >= 1) AND (octet_length(sealed_key) <= 4096))))) NOT VALID;
  END IF;
END
$restore3$;
-- +goose StatementEnd
ALTER TABLE crash_captures DROP CONSTRAINT IF EXISTS crash_captures_encryption_chk;
ALTER TABLE crash_captures RENAME CONSTRAINT crash_captures_encryption_chk_v0 TO crash_captures_encryption_chk;
-- +goose StatementBegin
DO $restore4$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'data_api_mcp_keys'::regclass AND conname = 'data_api_mcp_keys_sealed_key_check_v0') THEN
    ALTER TABLE data_api_mcp_keys ADD CONSTRAINT data_api_mcp_keys_sealed_key_check_v0
      CHECK (((octet_length(sealed_key) >= 1) AND (octet_length(sealed_key) <= 8192))) NOT VALID;
  END IF;
END
$restore4$;
-- +goose StatementEnd
ALTER TABLE data_api_mcp_keys DROP CONSTRAINT IF EXISTS data_api_mcp_keys_sealed_key_check;
ALTER TABLE data_api_mcp_keys RENAME CONSTRAINT data_api_mcp_keys_sealed_key_check_v0 TO data_api_mcp_keys_sealed_key_check;
-- +goose StatementBegin
DO $restore5$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'data_pipeline_alerts'::regclass AND conname = 'data_pipeline_alerts_ciphertext_check_v0') THEN
    ALTER TABLE data_pipeline_alerts ADD CONSTRAINT data_pipeline_alerts_ciphertext_check_v0
      CHECK ((octet_length(ciphertext) <= 16384)) NOT VALID;
  END IF;
END
$restore5$;
-- +goose StatementEnd
ALTER TABLE data_pipeline_alerts DROP CONSTRAINT IF EXISTS data_pipeline_alerts_ciphertext_check;
ALTER TABLE data_pipeline_alerts RENAME CONSTRAINT data_pipeline_alerts_ciphertext_check_v0 TO data_pipeline_alerts_ciphertext_check;
-- +goose StatementBegin
DO $restore6$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'data_pipeline_connections'::regclass AND conname = 'data_pipeline_connections_ciphertext_check_v0') THEN
    ALTER TABLE data_pipeline_connections ADD CONSTRAINT data_pipeline_connections_ciphertext_check_v0
      CHECK (((octet_length(ciphertext) >= 1) AND (octet_length(ciphertext) <= 16384))) NOT VALID;
  END IF;
END
$restore6$;
-- +goose StatementEnd
ALTER TABLE data_pipeline_connections DROP CONSTRAINT IF EXISTS data_pipeline_connections_ciphertext_check;
ALTER TABLE data_pipeline_connections RENAME CONSTRAINT data_pipeline_connections_ciphertext_check_v0 TO data_pipeline_connections_ciphertext_check;
-- +goose StatementBegin
DO $restore7$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'deployment_sidecar_env_reseals'::regclass AND conname = 'deployment_sidecar_env_reseals_kid_check_v0') THEN
    ALTER TABLE deployment_sidecar_env_reseals ADD CONSTRAINT deployment_sidecar_env_reseals_kid_check_v0
      CHECK ((kid ~ '^age1[0-9a-z]{58}$'::text)) NOT VALID;
  END IF;
END
$restore7$;
-- +goose StatementEnd
ALTER TABLE deployment_sidecar_env_reseals DROP CONSTRAINT IF EXISTS deployment_sidecar_env_reseals_kid_check;
ALTER TABLE deployment_sidecar_env_reseals RENAME CONSTRAINT deployment_sidecar_env_reseals_kid_check_v0 TO deployment_sidecar_env_reseals_kid_check;
-- +goose StatementBegin
DO $restore8$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'edge_rule_header_secrets'::regclass AND conname = 'edge_rule_header_secrets_ciphertext_check_v0') THEN
    ALTER TABLE edge_rule_header_secrets ADD CONSTRAINT edge_rule_header_secrets_ciphertext_check_v0
      CHECK (((octet_length(ciphertext) >= 1) AND (octet_length(ciphertext) <= 16384))) NOT VALID;
  END IF;
END
$restore8$;
-- +goose StatementEnd
ALTER TABLE edge_rule_header_secrets DROP CONSTRAINT IF EXISTS edge_rule_header_secrets_ciphertext_check;
ALTER TABLE edge_rule_header_secrets RENAME CONSTRAINT edge_rule_header_secrets_ciphertext_check_v0 TO edge_rule_header_secrets_ciphertext_check;
-- +goose StatementBegin
DO $restore9$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'edge_tls_certificates'::regclass AND conname = 'edge_tls_certificates_key_kid_check_v0') THEN
    ALTER TABLE edge_tls_certificates ADD CONSTRAINT edge_tls_certificates_key_kid_check_v0
      CHECK (((octet_length(key_kid) >= 1) AND (octet_length(key_kid) <= 256))) NOT VALID;
  END IF;
END
$restore9$;
-- +goose StatementEnd
ALTER TABLE edge_tls_certificates DROP CONSTRAINT IF EXISTS edge_tls_certificates_key_kid_check;
ALTER TABLE edge_tls_certificates RENAME CONSTRAINT edge_tls_certificates_key_kid_check_v0 TO edge_tls_certificates_key_kid_check;
-- +goose StatementBegin
DO $restore10$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'edge_tls_certificates'::regclass AND conname = 'edge_tls_certificates_key_sealed_check_v0') THEN
    ALTER TABLE edge_tls_certificates ADD CONSTRAINT edge_tls_certificates_key_sealed_check_v0
      CHECK (((octet_length(key_sealed) >= 1) AND (octet_length(key_sealed) <= 65536))) NOT VALID;
  END IF;
END
$restore10$;
-- +goose StatementEnd
ALTER TABLE edge_tls_certificates DROP CONSTRAINT IF EXISTS edge_tls_certificates_key_sealed_check;
ALTER TABLE edge_tls_certificates RENAME CONSTRAINT edge_tls_certificates_key_sealed_check_v0 TO edge_tls_certificates_key_sealed_check;
-- +goose StatementBegin
DO $restore11$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'execution_files'::regclass AND conname = 'execution_files_sealed_key_check_v0') THEN
    ALTER TABLE execution_files ADD CONSTRAINT execution_files_sealed_key_check_v0
      CHECK (((octet_length(sealed_key) >= 1) AND (octet_length(sealed_key) <= 8192))) NOT VALID;
  END IF;
END
$restore11$;
-- +goose StatementEnd
ALTER TABLE execution_files DROP CONSTRAINT IF EXISTS execution_files_sealed_key_check;
ALTER TABLE execution_files RENAME CONSTRAINT execution_files_sealed_key_check_v0 TO execution_files_sealed_key_check;
-- +goose StatementBegin
DO $restore12$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'execution_payloads'::regclass AND conname = 'execution_payloads_kid_check_v0') THEN
    ALTER TABLE execution_payloads ADD CONSTRAINT execution_payloads_kid_check_v0
      CHECK (((length(kid) >= 1) AND (length(kid) <= 255))) NOT VALID;
  END IF;
END
$restore12$;
-- +goose StatementEnd
ALTER TABLE execution_payloads DROP CONSTRAINT IF EXISTS execution_payloads_kid_check;
ALTER TABLE execution_payloads RENAME CONSTRAINT execution_payloads_kid_check_v0 TO execution_payloads_kid_check;
-- +goose StatementBegin
DO $restore13$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'execution_task_versions'::regclass AND conname = 'execution_task_versions_kid_check_v0') THEN
    ALTER TABLE execution_task_versions ADD CONSTRAINT execution_task_versions_kid_check_v0
      CHECK (((length(kid) >= 1) AND (length(kid) <= 200))) NOT VALID;
  END IF;
END
$restore13$;
-- +goose StatementEnd
ALTER TABLE execution_task_versions DROP CONSTRAINT IF EXISTS execution_task_versions_kid_check;
ALTER TABLE execution_task_versions RENAME CONSTRAINT execution_task_versions_kid_check_v0 TO execution_task_versions_kid_check;
-- +goose StatementBegin
DO $restore14$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'github_webhook_secrets'::regclass AND conname = 'github_webhook_secrets_secret_sealed_chk_v0') THEN
    ALTER TABLE github_webhook_secrets ADD CONSTRAINT github_webhook_secrets_secret_sealed_chk_v0
      CHECK (((secret_sealed IS NULL) OR ((octet_length(secret_sealed) >= 1) AND (octet_length(secret_sealed) <= 4096)))) NOT VALID;
  END IF;
END
$restore14$;
-- +goose StatementEnd
ALTER TABLE github_webhook_secrets DROP CONSTRAINT IF EXISTS github_webhook_secrets_secret_sealed_chk;
ALTER TABLE github_webhook_secrets RENAME CONSTRAINT github_webhook_secrets_secret_sealed_chk_v0 TO github_webhook_secrets_secret_sealed_chk;
-- +goose StatementBegin
DO $restore15$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'issue_slack_installations'::regclass AND conname = 'issue_slack_installations_token_sealed_check_v0') THEN
    ALTER TABLE issue_slack_installations ADD CONSTRAINT issue_slack_installations_token_sealed_check_v0
      CHECK ((octet_length(token_sealed) <= 8192)) NOT VALID;
  END IF;
END
$restore15$;
-- +goose StatementEnd
ALTER TABLE issue_slack_installations DROP CONSTRAINT IF EXISTS issue_slack_installations_token_sealed_check;
ALTER TABLE issue_slack_installations RENAME CONSTRAINT issue_slack_installations_token_sealed_check_v0 TO issue_slack_installations_token_sealed_check;
-- +goose StatementBegin
DO $restore16$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'issue_slack_interaction_policies'::regclass AND conname = 'issue_slack_interaction_policies_secret_sealed_check_v0') THEN
    ALTER TABLE issue_slack_interaction_policies ADD CONSTRAINT issue_slack_interaction_policies_secret_sealed_check_v0
      CHECK (((octet_length(secret_sealed) >= 1) AND (octet_length(secret_sealed) <= 8192))) NOT VALID;
  END IF;
END
$restore16$;
-- +goose StatementEnd
ALTER TABLE issue_slack_interaction_policies DROP CONSTRAINT IF EXISTS issue_slack_interaction_policies_secret_sealed_check;
ALTER TABLE issue_slack_interaction_policies RENAME CONSTRAINT issue_slack_interaction_policies_secret_sealed_check_v0 TO issue_slack_interaction_policies_secret_sealed_check;
-- +goose StatementBegin
DO $restore17$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'issue_slack_oauth_flows'::regclass AND conname = 'issue_slack_oauth_flows_sealed_check_v0') THEN
    ALTER TABLE issue_slack_oauth_flows ADD CONSTRAINT issue_slack_oauth_flows_sealed_check_v0
      CHECK (((octet_length(sealed) >= 1) AND (octet_length(sealed) <= 16384))) NOT VALID;
  END IF;
END
$restore17$;
-- +goose StatementEnd
ALTER TABLE issue_slack_oauth_flows DROP CONSTRAINT IF EXISTS issue_slack_oauth_flows_sealed_check;
ALTER TABLE issue_slack_oauth_flows RENAME CONSTRAINT issue_slack_oauth_flows_sealed_check_v0 TO issue_slack_oauth_flows_sealed_check;
-- +goose StatementBegin
DO $restore18$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'managed_postgres_live_keys'::regclass AND conname = 'managed_postgres_live_keys_recipient_check_v0') THEN
    ALTER TABLE managed_postgres_live_keys ADD CONSTRAINT managed_postgres_live_keys_recipient_check_v0
      CHECK ((recipient ~ '^age1[0-9a-z]{58}$'::text)) NOT VALID;
  END IF;
END
$restore18$;
-- +goose StatementEnd
ALTER TABLE managed_postgres_live_keys DROP CONSTRAINT IF EXISTS managed_postgres_live_keys_recipient_check;
ALTER TABLE managed_postgres_live_keys RENAME CONSTRAINT managed_postgres_live_keys_recipient_check_v0 TO managed_postgres_live_keys_recipient_check;
-- +goose StatementBegin
DO $restore19$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'managed_postgres_live_keys'::regclass AND conname = 'managed_postgres_live_keys_sealed_secret_check_v0') THEN
    ALTER TABLE managed_postgres_live_keys ADD CONSTRAINT managed_postgres_live_keys_sealed_secret_check_v0
      CHECK (((octet_length(sealed_secret) >= 1) AND (octet_length(sealed_secret) <= 4096))) NOT VALID;
  END IF;
END
$restore19$;
-- +goose StatementEnd
ALTER TABLE managed_postgres_live_keys DROP CONSTRAINT IF EXISTS managed_postgres_live_keys_sealed_secret_check;
ALTER TABLE managed_postgres_live_keys RENAME CONSTRAINT managed_postgres_live_keys_sealed_secret_check_v0 TO managed_postgres_live_keys_sealed_secret_check;
-- +goose StatementBegin
DO $restore20$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'managed_postgres_live_logins'::regclass AND conname = 'managed_postgres_live_logins_recipient_check_v0') THEN
    ALTER TABLE managed_postgres_live_logins ADD CONSTRAINT managed_postgres_live_logins_recipient_check_v0
      CHECK ((recipient ~ '^age1[0-9a-z]{58}$'::text)) NOT VALID;
  END IF;
END
$restore20$;
-- +goose StatementEnd
ALTER TABLE managed_postgres_live_logins DROP CONSTRAINT IF EXISTS managed_postgres_live_logins_recipient_check;
ALTER TABLE managed_postgres_live_logins RENAME CONSTRAINT managed_postgres_live_logins_recipient_check_v0 TO managed_postgres_live_logins_recipient_check;
-- +goose StatementBegin
DO $restore21$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'managed_postgres_live_logins'::regclass AND conname = 'managed_postgres_live_logins_sealed_login_check_v0') THEN
    ALTER TABLE managed_postgres_live_logins ADD CONSTRAINT managed_postgres_live_logins_sealed_login_check_v0
      CHECK (((octet_length(sealed_login) >= 1) AND (octet_length(sealed_login) <= 8192))) NOT VALID;
  END IF;
END
$restore21$;
-- +goose StatementEnd
ALTER TABLE managed_postgres_live_logins DROP CONSTRAINT IF EXISTS managed_postgres_live_logins_sealed_login_check;
ALTER TABLE managed_postgres_live_logins RENAME CONSTRAINT managed_postgres_live_logins_sealed_login_check_v0 TO managed_postgres_live_logins_sealed_login_check;
-- +goose StatementBegin
DO $restore22$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'managed_realtime_endpoints'::regclass AND conname = 'managed_realtime_tokens_len_chk_v0') THEN
    ALTER TABLE managed_realtime_endpoints ADD CONSTRAINT managed_realtime_tokens_len_chk_v0
      CHECK (((octet_length(callback_auth_token_sealed) <= 4096) AND (octet_length(auth_token_sealed) <= 4096) AND (octet_length(auth_token_previous_sealed) <= 4096))) NOT VALID;
  END IF;
END
$restore22$;
-- +goose StatementEnd
ALTER TABLE managed_realtime_endpoints DROP CONSTRAINT IF EXISTS managed_realtime_tokens_len_chk;
ALTER TABLE managed_realtime_endpoints RENAME CONSTRAINT managed_realtime_tokens_len_chk_v0 TO managed_realtime_tokens_len_chk;
-- +goose StatementBegin
DO $restore23$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'mcp_readiness_fallback_policies'::regclass AND conname = 'mcp_readiness_fallback_policies_integration_key_sealed_check_v0') THEN
    ALTER TABLE mcp_readiness_fallback_policies ADD CONSTRAINT mcp_readiness_fallback_policies_integration_key_sealed_check_v0
      CHECK ((octet_length(integration_key_sealed) <= 4096)) NOT VALID;
  END IF;
END
$restore23$;
-- +goose StatementEnd
ALTER TABLE mcp_readiness_fallback_policies DROP CONSTRAINT IF EXISTS mcp_readiness_fallback_policies_integration_key_sealed_check;
ALTER TABLE mcp_readiness_fallback_policies RENAME CONSTRAINT mcp_readiness_fallback_policies_integration_key_sealed_check_v0 TO mcp_readiness_fallback_policies_integration_key_sealed_check;
-- +goose StatementBegin
DO $restore24$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'mcp_readiness_pagerduty_acknowledgements'::regclass AND conname = 'mcp_readiness_pagerduty_acknowledge_signing_secret_sealed_ch_v0') THEN
    ALTER TABLE mcp_readiness_pagerduty_acknowledgements ADD CONSTRAINT mcp_readiness_pagerduty_acknowledge_signing_secret_sealed_ch_v0
      CHECK ((octet_length(signing_secret_sealed) <= 4096)) NOT VALID;
  END IF;
END
$restore24$;
-- +goose StatementEnd
ALTER TABLE mcp_readiness_pagerduty_acknowledgements DROP CONSTRAINT IF EXISTS mcp_readiness_pagerduty_acknowledge_signing_secret_sealed_check;
ALTER TABLE mcp_readiness_pagerduty_acknowledgements RENAME CONSTRAINT mcp_readiness_pagerduty_acknowledge_signing_secret_sealed_ch_v0 TO mcp_readiness_pagerduty_acknowledge_signing_secret_sealed_check;
-- +goose StatementBegin
DO $restore25$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'mcp_readiness_pagerduty_policies'::regclass AND conname = 'mcp_readiness_pagerduty_policies_integration_key_sealed_chec_v0') THEN
    ALTER TABLE mcp_readiness_pagerduty_policies ADD CONSTRAINT mcp_readiness_pagerduty_policies_integration_key_sealed_chec_v0
      CHECK ((octet_length(integration_key_sealed) <= 4096)) NOT VALID;
  END IF;
END
$restore25$;
-- +goose StatementEnd
ALTER TABLE mcp_readiness_pagerduty_policies DROP CONSTRAINT IF EXISTS mcp_readiness_pagerduty_policies_integration_key_sealed_check;
ALTER TABLE mcp_readiness_pagerduty_policies RENAME CONSTRAINT mcp_readiness_pagerduty_policies_integration_key_sealed_chec_v0 TO mcp_readiness_pagerduty_policies_integration_key_sealed_check;
-- +goose StatementBegin
DO $restore26$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'neon_project_keys'::regclass AND conname = 'neon_project_keys_sealed_key_check_v0') THEN
    ALTER TABLE neon_project_keys ADD CONSTRAINT neon_project_keys_sealed_key_check_v0
      CHECK (((octet_length(sealed_key) >= 1) AND (octet_length(sealed_key) <= 8192))) NOT VALID;
  END IF;
END
$restore26$;
-- +goose StatementEnd
ALTER TABLE neon_project_keys DROP CONSTRAINT IF EXISTS neon_project_keys_sealed_key_check;
ALTER TABLE neon_project_keys RENAME CONSTRAINT neon_project_keys_sealed_key_check_v0 TO neon_project_keys_sealed_key_check;
-- +goose StatementBegin
DO $restore27$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'object_storage_s3_credentials'::regclass AND conname = 'object_storage_s3_credentials_kid_check_v0') THEN
    ALTER TABLE object_storage_s3_credentials ADD CONSTRAINT object_storage_s3_credentials_kid_check_v0
      CHECK (((length(kid) >= 1) AND (length(kid) <= 255))) NOT VALID;
  END IF;
END
$restore27$;
-- +goose StatementEnd
ALTER TABLE object_storage_s3_credentials DROP CONSTRAINT IF EXISTS object_storage_s3_credentials_kid_check;
ALTER TABLE object_storage_s3_credentials RENAME CONSTRAINT object_storage_s3_credentials_kid_check_v0 TO object_storage_s3_credentials_kid_check;
-- +goose StatementBegin
DO $restore28$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'object_storage_workload_credentials'::regclass AND conname = 'object_storage_workload_credentials_kid_check_v0') THEN
    ALTER TABLE object_storage_workload_credentials ADD CONSTRAINT object_storage_workload_credentials_kid_check_v0
      CHECK (((length(kid) >= 1) AND (length(kid) <= 255))) NOT VALID;
  END IF;
END
$restore28$;
-- +goose StatementEnd
ALTER TABLE object_storage_workload_credentials DROP CONSTRAINT IF EXISTS object_storage_workload_credentials_kid_check;
ALTER TABLE object_storage_workload_credentials RENAME CONSTRAINT object_storage_workload_credentials_kid_check_v0 TO object_storage_workload_credentials_kid_check;
-- +goose StatementBegin
DO $restore29$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'outbound_integration_credential_keys'::regclass AND conname = 'outbound_integration_credential_keys_sealed_chk_v0') THEN
    ALTER TABLE outbound_integration_credential_keys ADD CONSTRAINT outbound_integration_credential_keys_sealed_chk_v0
      CHECK (((octet_length(authorization_sealed) >= 1) AND (octet_length(authorization_sealed) <= 65536))) NOT VALID;
  END IF;
END
$restore29$;
-- +goose StatementEnd
ALTER TABLE outbound_integration_credential_keys DROP CONSTRAINT IF EXISTS outbound_integration_credential_keys_sealed_chk;
ALTER TABLE outbound_integration_credential_keys RENAME CONSTRAINT outbound_integration_credential_keys_sealed_chk_v0 TO outbound_integration_credential_keys_sealed_chk;
-- +goose StatementBegin
DO $restore30$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'outbound_integration_credentials'::regclass AND conname = 'outbound_integration_credentials_authorization_sealed_check_v0') THEN
    ALTER TABLE outbound_integration_credentials ADD CONSTRAINT outbound_integration_credentials_authorization_sealed_check_v0
      CHECK (((octet_length(authorization_sealed) >= 1) AND (octet_length(authorization_sealed) <= 65536))) NOT VALID;
  END IF;
END
$restore30$;
-- +goose StatementEnd
ALTER TABLE outbound_integration_credentials DROP CONSTRAINT IF EXISTS outbound_integration_credentials_authorization_sealed_check;
ALTER TABLE outbound_integration_credentials RENAME CONSTRAINT outbound_integration_credentials_authorization_sealed_check_v0 TO outbound_integration_credentials_authorization_sealed_check;
-- +goose StatementBegin
DO $restore31$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'product_control_email_deliveries'::regclass AND conname = 'product_control_email_deliveries_recipient_sealed_check_v0') THEN
    ALTER TABLE product_control_email_deliveries ADD CONSTRAINT product_control_email_deliveries_recipient_sealed_check_v0
      CHECK ((octet_length(recipient_sealed) <= 4096)) NOT VALID;
  END IF;
END
$restore31$;
-- +goose StatementEnd
ALTER TABLE product_control_email_deliveries DROP CONSTRAINT IF EXISTS product_control_email_deliveries_recipient_sealed_check;
ALTER TABLE product_control_email_deliveries RENAME CONSTRAINT product_control_email_deliveries_recipient_sealed_check_v0 TO product_control_email_deliveries_recipient_sealed_check;
-- +goose StatementBegin
DO $restore32$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'product_control_email_deliveries'::regclass AND conname = 'product_control_email_deliveries_unsubscribe_sealed_check_v0') THEN
    ALTER TABLE product_control_email_deliveries ADD CONSTRAINT product_control_email_deliveries_unsubscribe_sealed_check_v0
      CHECK ((octet_length(unsubscribe_sealed) <= 4096)) NOT VALID;
  END IF;
END
$restore32$;
-- +goose StatementEnd
ALTER TABLE product_control_email_deliveries DROP CONSTRAINT IF EXISTS product_control_email_deliveries_unsubscribe_sealed_check;
ALTER TABLE product_control_email_deliveries RENAME CONSTRAINT product_control_email_deliveries_unsubscribe_sealed_check_v0 TO product_control_email_deliveries_unsubscribe_sealed_check;
-- +goose StatementBegin
DO $restore33$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'product_control_email_subscriptions'::regclass AND conname = 'product_control_email_subscription_pause_recipient_sealed_ch_v0') THEN
    ALTER TABLE product_control_email_subscriptions ADD CONSTRAINT product_control_email_subscription_pause_recipient_sealed_ch_v0
      CHECK ((octet_length(pause_recipient_sealed) <= 4096)) NOT VALID;
  END IF;
END
$restore33$;
-- +goose StatementEnd
ALTER TABLE product_control_email_subscriptions DROP CONSTRAINT IF EXISTS product_control_email_subscription_pause_recipient_sealed_check;
ALTER TABLE product_control_email_subscriptions RENAME CONSTRAINT product_control_email_subscription_pause_recipient_sealed_ch_v0 TO product_control_email_subscription_pause_recipient_sealed_check;
-- +goose StatementBegin
DO $restore34$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'product_control_email_subscriptions'::regclass AND conname = 'product_control_email_subscriptions_grant_sealed_check_v0') THEN
    ALTER TABLE product_control_email_subscriptions ADD CONSTRAINT product_control_email_subscriptions_grant_sealed_check_v0
      CHECK ((octet_length(grant_sealed) <= 4096)) NOT VALID;
  END IF;
END
$restore34$;
-- +goose StatementEnd
ALTER TABLE product_control_email_subscriptions DROP CONSTRAINT IF EXISTS product_control_email_subscriptions_grant_sealed_check;
ALTER TABLE product_control_email_subscriptions RENAME CONSTRAINT product_control_email_subscriptions_grant_sealed_check_v0 TO product_control_email_subscriptions_grant_sealed_check;
-- +goose StatementBegin
DO $restore35$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_checkpoint_pg_connection_values'::regclass AND conname = 'project_environment_clone_checkpoint_pg_connec_ciphertext_ch_v0') THEN
    ALTER TABLE project_environment_clone_checkpoint_pg_connection_values ADD CONSTRAINT project_environment_clone_checkpoint_pg_connec_ciphertext_ch_v0
      CHECK (((octet_length(ciphertext) >= 1) AND (octet_length(ciphertext) <= 4096))) NOT VALID;
  END IF;
END
$restore35$;
-- +goose StatementEnd
ALTER TABLE project_environment_clone_checkpoint_pg_connection_values DROP CONSTRAINT IF EXISTS project_environment_clone_checkpoint_pg_connec_ciphertext_check;
ALTER TABLE project_environment_clone_checkpoint_pg_connection_values RENAME CONSTRAINT project_environment_clone_checkpoint_pg_connec_ciphertext_ch_v0 TO project_environment_clone_checkpoint_pg_connec_ciphertext_check;
-- +goose StatementBegin
DO $restore36$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_checkpoint_pg_connection_values'::regclass AND conname = 'project_environment_clone_checkpoint_pg_connection_key_id_ch_v0') THEN
    ALTER TABLE project_environment_clone_checkpoint_pg_connection_values ADD CONSTRAINT project_environment_clone_checkpoint_pg_connection_key_id_ch_v0
      CHECK (((length(key_id) >= 1) AND (length(key_id) <= 255))) NOT VALID;
  END IF;
END
$restore36$;
-- +goose StatementEnd
ALTER TABLE project_environment_clone_checkpoint_pg_connection_values DROP CONSTRAINT IF EXISTS project_environment_clone_checkpoint_pg_connection_key_id_check;
ALTER TABLE project_environment_clone_checkpoint_pg_connection_values RENAME CONSTRAINT project_environment_clone_checkpoint_pg_connection_key_id_ch_v0 TO project_environment_clone_checkpoint_pg_connection_key_id_check;
-- +goose StatementBegin
DO $restore37$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_checkpoint_postgres_credentials'::regclass AND conname = 'project_environment_clone_checkpoint_postgres__ciphertext_ch_v0') THEN
    ALTER TABLE project_environment_clone_checkpoint_postgres_credentials ADD CONSTRAINT project_environment_clone_checkpoint_postgres__ciphertext_ch_v0
      CHECK (((octet_length(ciphertext) >= 1) AND (octet_length(ciphertext) <= 4096))) NOT VALID;
  END IF;
END
$restore37$;
-- +goose StatementEnd
ALTER TABLE project_environment_clone_checkpoint_postgres_credentials DROP CONSTRAINT IF EXISTS project_environment_clone_checkpoint_postgres__ciphertext_check;
ALTER TABLE project_environment_clone_checkpoint_postgres_credentials RENAME CONSTRAINT project_environment_clone_checkpoint_postgres__ciphertext_ch_v0 TO project_environment_clone_checkpoint_postgres__ciphertext_check;
-- +goose StatementBegin
DO $restore38$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_checkpoint_postgres_credentials'::regclass AND conname = 'project_environment_clone_checkpoint_postgres_cred_key_id_ch_v0') THEN
    ALTER TABLE project_environment_clone_checkpoint_postgres_credentials ADD CONSTRAINT project_environment_clone_checkpoint_postgres_cred_key_id_ch_v0
      CHECK (((length(key_id) >= 1) AND (length(key_id) <= 255))) NOT VALID;
  END IF;
END
$restore38$;
-- +goose StatementEnd
ALTER TABLE project_environment_clone_checkpoint_postgres_credentials DROP CONSTRAINT IF EXISTS project_environment_clone_checkpoint_postgres_cred_key_id_check;
ALTER TABLE project_environment_clone_checkpoint_postgres_credentials RENAME CONSTRAINT project_environment_clone_checkpoint_postgres_cred_key_id_ch_v0 TO project_environment_clone_checkpoint_postgres_cred_key_id_check;
-- +goose StatementBegin
DO $restore39$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_archives'::regclass AND conname = 'project_environment_clone_postgres_archives_key_id_check_v0') THEN
    ALTER TABLE project_environment_clone_postgres_archives ADD CONSTRAINT project_environment_clone_postgres_archives_key_id_check_v0
      CHECK ((key_id ~ '^age1[0-9a-z]{58}$'::text)) NOT VALID;
  END IF;
END
$restore39$;
-- +goose StatementEnd
ALTER TABLE project_environment_clone_postgres_archives DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_archives_key_id_check;
ALTER TABLE project_environment_clone_postgres_archives RENAME CONSTRAINT project_environment_clone_postgres_archives_key_id_check_v0 TO project_environment_clone_postgres_archives_key_id_check;
-- +goose StatementBegin
DO $restore40$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_checkpoint_selections'::regclass AND conname = 'project_environment_clone_postgres_checkpoint_sele_key_id_ch_v0') THEN
    ALTER TABLE project_environment_clone_postgres_checkpoint_selections ADD CONSTRAINT project_environment_clone_postgres_checkpoint_sele_key_id_ch_v0
      CHECK (((key_id <> ''::text) AND (length(key_id) <= 255))) NOT VALID;
  END IF;
END
$restore40$;
-- +goose StatementEnd
ALTER TABLE project_environment_clone_postgres_checkpoint_selections DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_checkpoint_sele_key_id_check;
ALTER TABLE project_environment_clone_postgres_checkpoint_selections RENAME CONSTRAINT project_environment_clone_postgres_checkpoint_sele_key_id_ch_v0 TO project_environment_clone_postgres_checkpoint_sele_key_id_check;
-- +goose StatementBegin
DO $restore41$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_contents'::regclass AND conname = 'project_environment_clone_postgres_contents_key_id_check_v0') THEN
    ALTER TABLE project_environment_clone_postgres_contents ADD CONSTRAINT project_environment_clone_postgres_contents_key_id_check_v0
      CHECK ((key_id ~ '^age1[0-9a-z]{58}$'::text)) NOT VALID;
  END IF;
END
$restore41$;
-- +goose StatementEnd
ALTER TABLE project_environment_clone_postgres_contents DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_contents_key_id_check;
ALTER TABLE project_environment_clone_postgres_contents RENAME CONSTRAINT project_environment_clone_postgres_contents_key_id_check_v0 TO project_environment_clone_postgres_contents_key_id_check;
-- +goose StatementBegin
DO $restore42$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_database_plans'::regclass AND conname = 'project_environment_clone_postgres_database_plans_key_id_che_v0') THEN
    ALTER TABLE project_environment_clone_postgres_database_plans ADD CONSTRAINT project_environment_clone_postgres_database_plans_key_id_che_v0
      CHECK ((key_id ~ '^age1[0-9a-z]{58}$'::text)) NOT VALID;
  END IF;
END
$restore42$;
-- +goose StatementEnd
ALTER TABLE project_environment_clone_postgres_database_plans DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_database_plans_key_id_check;
ALTER TABLE project_environment_clone_postgres_database_plans RENAME CONSTRAINT project_environment_clone_postgres_database_plans_key_id_che_v0 TO project_environment_clone_postgres_database_plans_key_id_check;
-- +goose StatementBegin
DO $restore43$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_database_sql_pins'::regclass AND conname = 'project_environment_clone_postgres_database_sql_pi_key_id_ch_v0') THEN
    ALTER TABLE project_environment_clone_postgres_database_sql_pins ADD CONSTRAINT project_environment_clone_postgres_database_sql_pi_key_id_ch_v0
      CHECK ((key_id ~ '^age1[0-9a-z]{58}$'::text)) NOT VALID;
  END IF;
END
$restore43$;
-- +goose StatementEnd
ALTER TABLE project_environment_clone_postgres_database_sql_pins DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_database_sql_pi_key_id_check;
ALTER TABLE project_environment_clone_postgres_database_sql_pins RENAME CONSTRAINT project_environment_clone_postgres_database_sql_pi_key_id_ch_v0 TO project_environment_clone_postgres_database_sql_pi_key_id_check;
-- +goose StatementBegin
DO $restore44$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_inventories'::regclass AND conname = 'project_environment_clone_postgres_inventories_key_id_check_v0') THEN
    ALTER TABLE project_environment_clone_postgres_inventories ADD CONSTRAINT project_environment_clone_postgres_inventories_key_id_check_v0
      CHECK ((key_id ~ '^age1[0-9a-z]{58}$'::text)) NOT VALID;
  END IF;
END
$restore44$;
-- +goose StatementEnd
ALTER TABLE project_environment_clone_postgres_inventories DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_inventories_key_id_check;
ALTER TABLE project_environment_clone_postgres_inventories RENAME CONSTRAINT project_environment_clone_postgres_inventories_key_id_check_v0 TO project_environment_clone_postgres_inventories_key_id_check;
-- +goose StatementBegin
DO $restore45$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_membership_plans'::regclass AND conname = 'project_environment_clone_postgres_membership_plan_key_id_ch_v0') THEN
    ALTER TABLE project_environment_clone_postgres_membership_plans ADD CONSTRAINT project_environment_clone_postgres_membership_plan_key_id_ch_v0
      CHECK ((key_id ~ '^age1[0-9a-z]{58}$'::text)) NOT VALID;
  END IF;
END
$restore45$;
-- +goose StatementEnd
ALTER TABLE project_environment_clone_postgres_membership_plans DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_membership_plan_key_id_check;
ALTER TABLE project_environment_clone_postgres_membership_plans RENAME CONSTRAINT project_environment_clone_postgres_membership_plan_key_id_ch_v0 TO project_environment_clone_postgres_membership_plan_key_id_check;
-- +goose StatementBegin
DO $restore46$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_role_plans'::regclass AND conname = 'project_environment_clone_postgres_role_plans_key_id_check_v0') THEN
    ALTER TABLE project_environment_clone_postgres_role_plans ADD CONSTRAINT project_environment_clone_postgres_role_plans_key_id_check_v0
      CHECK ((key_id ~ '^age1[0-9a-z]{58}$'::text)) NOT VALID;
  END IF;
END
$restore46$;
-- +goose StatementEnd
ALTER TABLE project_environment_clone_postgres_role_plans DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_role_plans_key_id_check;
ALTER TABLE project_environment_clone_postgres_role_plans RENAME CONSTRAINT project_environment_clone_postgres_role_plans_key_id_check_v0 TO project_environment_clone_postgres_role_plans_key_id_check;
-- +goose StatementBegin
DO $restore47$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_target_sql_pins'::regclass AND conname = 'project_environment_clone_postgres_target_sql_pins_key_id_ch_v0') THEN
    ALTER TABLE project_environment_clone_postgres_target_sql_pins ADD CONSTRAINT project_environment_clone_postgres_target_sql_pins_key_id_ch_v0
      CHECK ((key_id ~ '^age1[0-9a-z]{58}$'::text)) NOT VALID;
  END IF;
END
$restore47$;
-- +goose StatementEnd
ALTER TABLE project_environment_clone_postgres_target_sql_pins DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_target_sql_pins_key_id_check;
ALTER TABLE project_environment_clone_postgres_target_sql_pins RENAME CONSTRAINT project_environment_clone_postgres_target_sql_pins_key_id_ch_v0 TO project_environment_clone_postgres_target_sql_pins_key_id_check;
-- +goose StatementBegin
DO $restore48$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_verification_attempts'::regclass AND conname = 'project_environment_clone_postgres_verification_at_key_id_ch_v0') THEN
    ALTER TABLE project_environment_clone_postgres_verification_attempts ADD CONSTRAINT project_environment_clone_postgres_verification_at_key_id_ch_v0
      CHECK ((key_id ~ '^age1[0-9a-z]{58}$'::text)) NOT VALID;
  END IF;
END
$restore48$;
-- +goose StatementEnd
ALTER TABLE project_environment_clone_postgres_verification_attempts DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_verification_at_key_id_check;
ALTER TABLE project_environment_clone_postgres_verification_attempts RENAME CONSTRAINT project_environment_clone_postgres_verification_at_key_id_ch_v0 TO project_environment_clone_postgres_verification_at_key_id_check;
-- +goose StatementBegin
DO $restore49$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_verifications'::regclass AND conname = 'project_environment_clone_postgres_verifications_key_id_chec_v0') THEN
    ALTER TABLE project_environment_clone_postgres_verifications ADD CONSTRAINT project_environment_clone_postgres_verifications_key_id_chec_v0
      CHECK ((key_id ~ '^age1[0-9a-z]{58}$'::text)) NOT VALID;
  END IF;
END
$restore49$;
-- +goose StatementEnd
ALTER TABLE project_environment_clone_postgres_verifications DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_verifications_key_id_check;
ALTER TABLE project_environment_clone_postgres_verifications RENAME CONSTRAINT project_environment_clone_postgres_verifications_key_id_chec_v0 TO project_environment_clone_postgres_verifications_key_id_check;
-- +goose StatementBegin
DO $restore50$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_secrets'::regclass AND conname = 'project_environment_secrets_kid_shape_v0') THEN
    ALTER TABLE project_environment_secrets ADD CONSTRAINT project_environment_secrets_kid_shape_v0
      CHECK (((kid ~ '^age1[a-z0-9]+$'::text) AND (length(kid) <= 128))) NOT VALID;
  END IF;
END
$restore50$;
-- +goose StatementEnd
ALTER TABLE project_environment_secrets DROP CONSTRAINT IF EXISTS project_environment_secrets_kid_shape;
ALTER TABLE project_environment_secrets RENAME CONSTRAINT project_environment_secrets_kid_shape_v0 TO project_environment_secrets_kid_shape;
-- +goose StatementBegin
DO $restore51$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'release_secret_key_retirements'::regclass AND conname = 'release_secret_key_retirements_kid_check_v0') THEN
    ALTER TABLE release_secret_key_retirements ADD CONSTRAINT release_secret_key_retirements_kid_check_v0
      CHECK ((kid ~ '^age1[0-9a-z]{58}$'::text)) NOT VALID;
  END IF;
END
$restore51$;
-- +goose StatementEnd
ALTER TABLE release_secret_key_retirements DROP CONSTRAINT IF EXISTS release_secret_key_retirements_kid_check;
ALTER TABLE release_secret_key_retirements RENAME CONSTRAINT release_secret_key_retirements_kid_check_v0 TO release_secret_key_retirements_kid_check;
-- +goose StatementBegin
DO $restore52$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_browser_profiles'::regclass AND conname = 'sandbox_browser_profiles_sealed_key_check_v0') THEN
    ALTER TABLE sandbox_browser_profiles ADD CONSTRAINT sandbox_browser_profiles_sealed_key_check_v0
      CHECK (((sealed_key IS NULL) OR ((octet_length(sealed_key) >= 1) AND (octet_length(sealed_key) <= 4096)))) NOT VALID;
  END IF;
END
$restore52$;
-- +goose StatementEnd
ALTER TABLE sandbox_browser_profiles DROP CONSTRAINT IF EXISTS sandbox_browser_profiles_sealed_key_check;
ALTER TABLE sandbox_browser_profiles RENAME CONSTRAINT sandbox_browser_profiles_sealed_key_check_v0 TO sandbox_browser_profiles_sealed_key_check;
-- +goose StatementBegin
DO $restore53$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'secret_group_values'::regclass AND conname = 'secret_group_values_kid_shape_v0') THEN
    ALTER TABLE secret_group_values ADD CONSTRAINT secret_group_values_kid_shape_v0
      CHECK (((kid ~ '^age1[a-z0-9]+$'::text) AND (length(kid) <= 128))) NOT VALID;
  END IF;
END
$restore53$;
-- +goose StatementEnd
ALTER TABLE secret_group_values DROP CONSTRAINT IF EXISTS secret_group_values_kid_shape;
ALTER TABLE secret_group_values RENAME CONSTRAINT secret_group_values_kid_shape_v0 TO secret_group_values_kid_shape;
-- +goose StatementBegin
DO $restore54$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'snapshots'::regclass AND conname = 'snapshots_sealed_key_check_v0') THEN
    ALTER TABLE snapshots ADD CONSTRAINT snapshots_sealed_key_check_v0
      CHECK ((((sealed_key IS NULL) AND (sealed_capture_id IS NULL)) OR ((sealed_key IS NOT NULL) AND (sealed_capture_id IS NOT NULL) AND ((octet_length(sealed_key) >= 1) AND (octet_length(sealed_key) <= 4096)) AND (storage_key ~~ (('%/captures/'::text || (sealed_capture_id)::text) || '/v2/mem'::text))))) NOT VALID;
  END IF;
END
$restore54$;
-- +goose StatementEnd
ALTER TABLE snapshots DROP CONSTRAINT IF EXISTS snapshots_sealed_key_check;
ALTER TABLE snapshots RENAME CONSTRAINT snapshots_sealed_key_check_v0 TO snapshots_sealed_key_check;
-- +goose StatementBegin
DO $restore55$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'tool_oauth_authorizations'::regclass AND conname = 'tool_oauth_authorizations_flow_ciphertext_check_v0') THEN
    ALTER TABLE tool_oauth_authorizations ADD CONSTRAINT tool_oauth_authorizations_flow_ciphertext_check_v0
      CHECK (((flow_ciphertext IS NULL) OR ((octet_length(flow_ciphertext) >= 1) AND (octet_length(flow_ciphertext) <= 16384)))) NOT VALID;
  END IF;
END
$restore55$;
-- +goose StatementEnd
ALTER TABLE tool_oauth_authorizations DROP CONSTRAINT IF EXISTS tool_oauth_authorizations_flow_ciphertext_check;
ALTER TABLE tool_oauth_authorizations RENAME CONSTRAINT tool_oauth_authorizations_flow_ciphertext_check_v0 TO tool_oauth_authorizations_flow_ciphertext_check;
-- +goose StatementBegin
DO $restore56$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_egress_proxies'::regclass AND conname = 'sandbox_egress_proxies_sealed_url_check_v0') THEN
    ALTER TABLE sandbox_egress_proxies ADD CONSTRAINT sandbox_egress_proxies_sealed_url_check_v0
      CHECK (((octet_length(sealed_url) >= 1) AND (octet_length(sealed_url) <= 8192))) NOT VALID;
  END IF;
END
$restore56$;
-- +goose StatementEnd
ALTER TABLE sandbox_egress_proxies DROP CONSTRAINT IF EXISTS sandbox_egress_proxies_sealed_url_check;
ALTER TABLE sandbox_egress_proxies RENAME CONSTRAINT sandbox_egress_proxies_sealed_url_check_v0 TO sandbox_egress_proxies_sealed_url_check;
-- +goose StatementBegin
DO $restore57$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'account_subject_keys'::regclass AND conname = 'account_subject_keys_key_sealed_chk_v0') THEN
    ALTER TABLE account_subject_keys ADD CONSTRAINT account_subject_keys_key_sealed_chk_v0
      CHECK (((octet_length(key_sealed) >= 1) AND (octet_length(key_sealed) <= 4096))) NOT VALID;
  END IF;
END
$restore57$;
-- +goose StatementEnd
ALTER TABLE account_subject_keys DROP CONSTRAINT IF EXISTS account_subject_keys_key_sealed_chk;
ALTER TABLE account_subject_keys RENAME CONSTRAINT account_subject_keys_key_sealed_chk_v0 TO account_subject_keys_key_sealed_chk;
-- +goose StatementBegin
DO $restore58$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'consumer_credentials'::regclass AND conname = 'consumer_credentials_sealed_chk_v0') THEN
    ALTER TABLE consumer_credentials ADD CONSTRAINT consumer_credentials_sealed_chk_v0
      CHECK (((octet_length(sealed_value) >= 1) AND (octet_length(sealed_value) <= 16384))) NOT VALID;
  END IF;
END
$restore58$;
-- +goose StatementEnd
ALTER TABLE consumer_credentials DROP CONSTRAINT IF EXISTS consumer_credentials_sealed_chk;
ALTER TABLE consumer_credentials RENAME CONSTRAINT consumer_credentials_sealed_chk_v0 TO consumer_credentials_sealed_chk;
-- +goose StatementBegin
DO $restore59$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'postgres_database_tasks'::regclass AND conname = 'postgres_database_tasks_login_chk_v0') THEN
    ALTER TABLE postgres_database_tasks ADD CONSTRAINT postgres_database_tasks_login_chk_v0
      CHECK ((((credential_ciphertext IS NULL) OR ((login_issued_at IS NOT NULL) AND ((octet_length(credential_ciphertext) >= 1) AND (octet_length(credential_ciphertext) <= 16384)))) AND ((login_disabled_at IS NULL) OR (status = ANY (ARRAY['succeeded'::text, 'failed'::text, 'timed_out'::text, 'cancelled'::text]))) AND ((login_disabled_at IS NULL) OR (credential_ciphertext IS NULL)))) NOT VALID;
  END IF;
END
$restore59$;
-- +goose StatementEnd
ALTER TABLE postgres_database_tasks DROP CONSTRAINT IF EXISTS postgres_database_tasks_login_chk;
ALTER TABLE postgres_database_tasks RENAME CONSTRAINT postgres_database_tasks_login_chk_v0 TO postgres_database_tasks_login_chk;
-- +goose StatementBegin
DO $restore60$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_job_secrets'::regclass AND conname = 'sandbox_job_secrets_ciphertext_check_v0') THEN
    ALTER TABLE sandbox_job_secrets ADD CONSTRAINT sandbox_job_secrets_ciphertext_check_v0
      CHECK (((octet_length(ciphertext) >= 1) AND (octet_length(ciphertext) <= 8192))) NOT VALID;
  END IF;
END
$restore60$;
-- +goose StatementEnd
ALTER TABLE sandbox_job_secrets DROP CONSTRAINT IF EXISTS sandbox_job_secrets_ciphertext_check;
ALTER TABLE sandbox_job_secrets RENAME CONSTRAINT sandbox_job_secrets_ciphertext_check_v0 TO sandbox_job_secrets_ciphertext_check;
-- +goose StatementBegin
DO $restore61$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'consumer_credentials'::regclass AND conname = 'consumer_credentials_key_id_chk_v0') THEN
    ALTER TABLE consumer_credentials ADD CONSTRAINT consumer_credentials_key_id_chk_v0
      CHECK ((char_length(key_id) <= 128)) NOT VALID;
  END IF;
END
$restore61$;
-- +goose StatementEnd
ALTER TABLE consumer_credentials DROP CONSTRAINT IF EXISTS consumer_credentials_key_id_chk;
ALTER TABLE consumer_credentials RENAME CONSTRAINT consumer_credentials_key_id_chk_v0 TO consumer_credentials_key_id_chk;
-- +goose StatementBegin
DO $restore62$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_handoffs'::regclass AND conname = 'agent_handoffs_request_body_check_v0') THEN
    ALTER TABLE agent_handoffs ADD CONSTRAINT agent_handoffs_request_body_check_v0
      CHECK (((octet_length(request_body) >= 1) AND (octet_length(request_body) <= 2304))) NOT VALID;
  END IF;
END
$restore62$;
-- +goose StatementEnd
ALTER TABLE agent_handoffs DROP CONSTRAINT IF EXISTS agent_handoffs_request_body_check;
ALTER TABLE agent_handoffs RENAME CONSTRAINT agent_handoffs_request_body_check_v0 TO agent_handoffs_request_body_check;
-- +goose StatementBegin
DO $restore63$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_handoffs'::regclass AND conname = 'agent_handoffs_result_body_check_v0') THEN
    ALTER TABLE agent_handoffs ADD CONSTRAINT agent_handoffs_result_body_check_v0
      CHECK (((octet_length(result_body) >= 1) AND (octet_length(result_body) <= 2304))) NOT VALID;
  END IF;
END
$restore63$;
-- +goose StatementEnd
ALTER TABLE agent_handoffs DROP CONSTRAINT IF EXISTS agent_handoffs_result_body_check;
ALTER TABLE agent_handoffs RENAME CONSTRAINT agent_handoffs_result_body_check_v0 TO agent_handoffs_result_body_check;
-- +goose StatementBegin
DO $restore64$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_human_inputs'::regclass AND conname = 'agent_human_inputs_answer_check_v0') THEN
    ALTER TABLE agent_human_inputs ADD CONSTRAINT agent_human_inputs_answer_check_v0
      CHECK (((octet_length(answer) >= 1) AND (octet_length(answer) <= 2144))) NOT VALID;
  END IF;
END
$restore64$;
-- +goose StatementEnd
ALTER TABLE agent_human_inputs DROP CONSTRAINT IF EXISTS agent_human_inputs_answer_check;
ALTER TABLE agent_human_inputs RENAME CONSTRAINT agent_human_inputs_answer_check_v0 TO agent_human_inputs_answer_check;
-- +goose StatementBegin
DO $restore65$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_human_inputs'::regclass AND conname = 'agent_human_inputs_definition_check_v0') THEN
    ALTER TABLE agent_human_inputs ADD CONSTRAINT agent_human_inputs_definition_check_v0
      CHECK (((octet_length(definition) >= 1) AND (octet_length(definition) <= 2624))) NOT VALID;
  END IF;
END
$restore65$;
-- +goose StatementEnd
ALTER TABLE agent_human_inputs DROP CONSTRAINT IF EXISTS agent_human_inputs_definition_check;
ALTER TABLE agent_human_inputs RENAME CONSTRAINT agent_human_inputs_definition_check_v0 TO agent_human_inputs_definition_check;
-- +goose StatementBegin
DO $restore66$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_inbox_payloads'::regclass AND conname = 'agent_inbox_payloads_body_check_v0') THEN
    ALTER TABLE agent_inbox_payloads ADD CONSTRAINT agent_inbox_payloads_body_check_v0
      CHECK (((octet_length(body) >= 1) AND (octet_length(body) <= 8192))) NOT VALID;
  END IF;
END
$restore66$;
-- +goose StatementEnd
ALTER TABLE agent_inbox_payloads DROP CONSTRAINT IF EXISTS agent_inbox_payloads_body_check;
ALTER TABLE agent_inbox_payloads RENAME CONSTRAINT agent_inbox_payloads_body_check_v0 TO agent_inbox_payloads_body_check;
-- +goose StatementBegin
DO $restore67$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_mcp_actions'::regclass AND conname = 'agent_mcp_actions_sealed_request_check_v0') THEN
    ALTER TABLE agent_mcp_actions ADD CONSTRAINT agent_mcp_actions_sealed_request_check_v0
      CHECK (((octet_length(sealed_request) >= 1) AND (octet_length(sealed_request) <= 65536))) NOT VALID;
  END IF;
END
$restore67$;
-- +goose StatementEnd
ALTER TABLE agent_mcp_actions DROP CONSTRAINT IF EXISTS agent_mcp_actions_sealed_request_check;
ALTER TABLE agent_mcp_actions RENAME CONSTRAINT agent_mcp_actions_sealed_request_check_v0 TO agent_mcp_actions_sealed_request_check;
-- +goose StatementBegin
DO $restore68$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_mcp_actions'::regclass AND conname = 'agent_mcp_actions_sealed_result_check_v0') THEN
    ALTER TABLE agent_mcp_actions ADD CONSTRAINT agent_mcp_actions_sealed_result_check_v0
      CHECK (((octet_length(sealed_result) >= 1) AND (octet_length(sealed_result) <= 65536))) NOT VALID;
  END IF;
END
$restore68$;
-- +goose StatementEnd
ALTER TABLE agent_mcp_actions DROP CONSTRAINT IF EXISTS agent_mcp_actions_sealed_result_check;
ALTER TABLE agent_mcp_actions RENAME CONSTRAINT agent_mcp_actions_sealed_result_check_v0 TO agent_mcp_actions_sealed_result_check;
-- +goose StatementBegin
DO $restore69$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_webhook_receipts'::regclass AND conname = 'agent_webhook_receipts_event_body_check_v0') THEN
    ALTER TABLE agent_webhook_receipts ADD CONSTRAINT agent_webhook_receipts_event_body_check_v0
      CHECK (((octet_length(event_body) >= 1) AND (octet_length(event_body) <= 3072))) NOT VALID;
  END IF;
END
$restore69$;
-- +goose StatementEnd
ALTER TABLE agent_webhook_receipts DROP CONSTRAINT IF EXISTS agent_webhook_receipts_event_body_check;
ALTER TABLE agent_webhook_receipts RENAME CONSTRAINT agent_webhook_receipts_event_body_check_v0 TO agent_webhook_receipts_event_body_check;
-- +goose StatementBegin
DO $restore70$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_queue_calls'::regclass AND conname = 'agent_queue_calls_receipt_check_v0') THEN
    ALTER TABLE agent_queue_calls ADD CONSTRAINT agent_queue_calls_receipt_check_v0
      CHECK (((octet_length(receipt) >= 1) AND (octet_length(receipt) <= 2048))) NOT VALID;
  END IF;
END
$restore70$;
-- +goose StatementEnd
ALTER TABLE agent_queue_calls DROP CONSTRAINT IF EXISTS agent_queue_calls_receipt_check;
ALTER TABLE agent_queue_calls RENAME CONSTRAINT agent_queue_calls_receipt_check_v0 TO agent_queue_calls_receipt_check;
-- +goose StatementBegin
DO $restore71$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_work_checkpoints'::regclass AND conname = 'agent_work_checkpoints_check_v0') THEN
    ALTER TABLE agent_work_checkpoints ADD CONSTRAINT agent_work_checkpoints_check_v0
      CHECK ((((state_data IS NULL) AND (completed = 0) AND (total = 0)) OR ((state_data IS NOT NULL) AND ((octet_length(state_data) >= 1) AND (octet_length(state_data) <= 2048)) AND (total > 0) AND ((completed >= 0) AND (completed <= total))))) NOT VALID;
  END IF;
END
$restore71$;
-- +goose StatementEnd
ALTER TABLE agent_work_checkpoints DROP CONSTRAINT IF EXISTS agent_work_checkpoints_check;
ALTER TABLE agent_work_checkpoints RENAME CONSTRAINT agent_work_checkpoints_check_v0 TO agent_work_checkpoints_check;
-- +goose StatementBegin
DO $restore72$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_work_contracts'::regclass AND conname = 'agent_work_contracts_result_schema_check_v0') THEN
    ALTER TABLE agent_work_contracts ADD CONSTRAINT agent_work_contracts_result_schema_check_v0
      CHECK (((octet_length(result_schema) >= 1) AND (octet_length(result_schema) <= 2048))) NOT VALID;
  END IF;
END
$restore72$;
-- +goose StatementEnd
ALTER TABLE agent_work_contracts DROP CONSTRAINT IF EXISTS agent_work_contracts_result_schema_check;
ALTER TABLE agent_work_contracts RENAME CONSTRAINT agent_work_contracts_result_schema_check_v0 TO agent_work_contracts_result_schema_check;
-- +goose StatementBegin
DO $restore73$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_work_contracts'::regclass AND conname = 'agent_work_contracts_validation_errors_check_v0') THEN
    ALTER TABLE agent_work_contracts ADD CONSTRAINT agent_work_contracts_validation_errors_check_v0
      CHECK (((octet_length(validation_errors) >= 1) AND (octet_length(validation_errors) <= 1792))) NOT VALID;
  END IF;
END
$restore73$;
-- +goose StatementEnd
ALTER TABLE agent_work_contracts DROP CONSTRAINT IF EXISTS agent_work_contracts_validation_errors_check;
ALTER TABLE agent_work_contracts RENAME CONSTRAINT agent_work_contracts_validation_errors_check_v0 TO agent_work_contracts_validation_errors_check;
-- +goose StatementBegin
DO $restore74$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_work_items'::regclass AND conname = 'agent_work_items_result_data_check_v0') THEN
    ALTER TABLE agent_work_items ADD CONSTRAINT agent_work_items_result_data_check_v0
      CHECK (((octet_length(result_data) >= 1) AND (octet_length(result_data) <= 2048))) NOT VALID;
  END IF;
END
$restore74$;
-- +goose StatementEnd
ALTER TABLE agent_work_items DROP CONSTRAINT IF EXISTS agent_work_items_result_data_check;
ALTER TABLE agent_work_items RENAME CONSTRAINT agent_work_items_result_data_check_v0 TO agent_work_items_result_data_check;
-- +goose StatementBegin
DO $restore75$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'data_api_mcp_environment_keys'::regclass AND conname = 'data_api_mcp_environment_keys_sealed_key_check_v0') THEN
    ALTER TABLE data_api_mcp_environment_keys ADD CONSTRAINT data_api_mcp_environment_keys_sealed_key_check_v0
      CHECK (((octet_length(sealed_key) >= 1) AND (octet_length(sealed_key) <= 8192))) NOT VALID;
  END IF;
END
$restore75$;
-- +goose StatementEnd
ALTER TABLE data_api_mcp_environment_keys DROP CONSTRAINT IF EXISTS data_api_mcp_environment_keys_sealed_key_check;
ALTER TABLE data_api_mcp_environment_keys RENAME CONSTRAINT data_api_mcp_environment_keys_sealed_key_check_v0 TO data_api_mcp_environment_keys_sealed_key_check;
-- +goose StatementBegin
DO $restore76$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'secret_syncs'::regclass AND conname = 'secret_syncs_token_present_v0') THEN
    ALTER TABLE secret_syncs ADD CONSTRAINT secret_syncs_token_present_v0
      CHECK (((octet_length(token_sealed) >= 1) AND (octet_length(token_sealed) <= 8192))) NOT VALID;
  END IF;
END
$restore76$;
-- +goose StatementEnd
ALTER TABLE secret_syncs DROP CONSTRAINT IF EXISTS secret_syncs_token_present;
ALTER TABLE secret_syncs RENAME CONSTRAINT secret_syncs_token_present_v0 TO secret_syncs_token_present;
-- +goose StatementBegin
DO $restore77$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'secret_syncs'::regclass AND conname = 'secret_syncs_webhook_secret_size_v0') THEN
    ALTER TABLE secret_syncs ADD CONSTRAINT secret_syncs_webhook_secret_size_v0
      CHECK (((webhook_secret_sealed IS NULL) OR ((octet_length(webhook_secret_sealed) >= 1) AND (octet_length(webhook_secret_sealed) <= 8192)))) NOT VALID;
  END IF;
END
$restore77$;
-- +goose StatementEnd
ALTER TABLE secret_syncs DROP CONSTRAINT IF EXISTS secret_syncs_webhook_secret_size;
ALTER TABLE secret_syncs RENAME CONSTRAINT secret_syncs_webhook_secret_size_v0 TO secret_syncs_webhook_secret_size;
