// Package sealdomain is the registry of seal domains (ADR 20261022111812).
//
// A sealed value is sealed to the domain of the service that reads it. Each
// domain is an age X25519 identity with a fixed list of reader daemons and
// the node roles that stage it. Writers hold only public recipients, so the
// daemon that seals a customer's AI provider key (apid) cannot open it, and a
// node that never runs the reader never holds the identity.
//
// A domain is "wired" once its identity is loaded by its readers and its
// writers seal to it. Unwired domains are still sealed to the shared fleet
// identity (ADR-178); their rows in this registry say where they are going.
package sealdomain

import (
	"fmt"
	"sort"
)

// Domain names one seal domain. The name is part of identity file names,
// credential names and probe rows, so it never changes once shipped.
type Domain string

const (
	Runtime  Domain = "runtime"
	Outbound Domain = "outbound"
	Build    Domain = "build"
	Source   Domain = "source"
	Edge     Domain = "edge"
	// EdgeTLS holds the key of the apps domains' publicly trusted
	// certificate (ADR-20261103163954 §3). edgednsd seals it on the control
	// plane and only the compute edges' gatewayd-public open it, so neither
	// the daemon that talks to guests nor the one that reads customer
	// credentials holds it.
	EdgeTLS Domain = "edge-tls"
	// PreviewTLS holds the keys of sandbox preview domains' certificates
	// (ADR-20261225220552 §4), customers' own names. edgednsd seals them;
	// only the control plane's gatewayd-public opens them, never a compute
	// edge.
	PreviewTLS Domain = "preview-tls"
	Alerting   Domain = "alerting"
	Storage    Domain = "storage"
	Delivery   Domain = "delivery"
	Control    Domain = "control"
	Account    Domain = "account"
	// Neon holds the per-project Neon API keys (ADR-20261112160000 §3).
	// neond seals and opens them on the control plane; apid, which asks
	// neond to call Neon, never holds the identity.
	Neon Domain = "neon"
	// Consumer holds API consumers' upstream credentials for sold MCP
	// servers (ADR-20261206150000). apid seals with the recipient alone;
	// only secretd on the control plane opens a value, per call.
	Consumer Domain = "consumer"

	// Dedicated identities that predate the registry (ADR-1737, ADR
	// 20261016151947, ADR-1591). They are listed so every sealed column has
	// an owner.
	Mail             Domain = "mail"
	MailVerification Domain = "mail-verification"
	LiveQuery        Domain = "livequery"
	Pipeline         Domain = "pipeline"
)

// Node roles, as pkg/daemonunitspec names them.
const (
	RoleControlPlane = "control-plane"
	RoleCompute      = "compute-only"
)

// Column is one sealed column.
type Column struct {
	Table string
	Name  string
}

func (c Column) String() string { return c.Table + "." + c.Name }

// Spec describes one domain.
type Spec struct {
	Domain Domain
	// Readers are the daemons that open the domain's envelopes.
	Readers []string
	// Roles are the node roles whose nodes stage the private identity.
	Roles []string
	// Columns are the columns whose envelopes belong to the domain.
	Columns []Column
	// Wired reports that the domain has its own identity in this release.
	Wired bool
	// Dedicated marks an identity that predates the registry and never
	// used the fleet identity.
	Dedicated bool
	// File is a dedicated domain's identity path; empty means
	// IdentityPath(DefaultDir, Domain).
	File string
}

// IdentityFile is where nodes stage the domain's private identity.
func (s Spec) IdentityFile() string {
	if s.File != "" {
		return s.File
	}
	return IdentityPath(DefaultDir, s.Domain)
}

func cols(table string, names ...string) []Column {
	out := make([]Column, 0, len(names))
	for _, n := range names {
		out = append(out, Column{Table: table, Name: n})
	}
	return out
}

func join(groups ...[]Column) []Column {
	var out []Column
	for _, g := range groups {
		out = append(out, g...)
	}
	return out
}

var cpOnly = []string{RoleControlPlane}
var computeOnly = []string{RoleCompute}
var bothRoles = []string{RoleControlPlane, RoleCompute}

var registry = []Spec{
	{Domain: Runtime, Readers: []string{"vmmd", "secretd"}, Roles: bothRoles, Wired: true, Columns: join(
		cols("app_secrets", "ciphertext"),
		cols("project_environment_secrets", "ciphertext"),
		cols("secret_group_values", "ciphertext"),
		cols("app_config_guard_secrets", "ciphertext"),
		// ADR-20261128195037 §2: replaced values kept up to 30 days so a
		// rollback restores them; copied as stored, never opened by apid.
		cols("app_secret_versions", "ciphertext"),
		cols("project_environment_secret_versions", "ciphertext"),
		// ADR-20261130214124 §7: retained group values, copied back by undo.
		cols("secret_group_value_versions", "ciphertext"),
		cols("managed_postgres_cutover_credentials", "ciphertext"),
		cols("deployment_release_secret_snapshots", "values_json"),
		cols("project_release_secret_bundles", "values_json"),
		// Runtime-domain copies of the sidecar env sealed inside
		// deployments.sidecars, which stays as apid wrote it.
		cols("deployment_sidecar_env_reseals", "ciphertext"),
		// ADR-733: a crash capture's per-capture age key. vmmd seals every
		// capture at the source (schedd always asks it to), to the runtime
		// domain once staged, and opens the key to restore a fork. imaged's
		// at-rest pass seals and opens a key with the fleet identity only
		// for a capture taken in plaintext, which no schedd produces; the
		// build domain's contract check waits for any such capture to
		// expire.
		cols("crash_captures", "sealed_key"),
		// ADR-20261110210000 slice 3d-3: a park or warm snapshot's capture
		// key, sealed at the source by vmmd exactly as a crash capture's,
		// opened by vmmd (or secretd by reference) to restore it.
		cols("snapshots", "sealed_key"),
		// ADR-20261128180713 §2: a browser profile save's key, sealed at
		// the source by vmmd to the fleet recipient (no secretd opener
		// yet), opened by vmmd to load the profile into its next session.
		cols("sandbox_browser_profiles", "sealed_key"),
		// ADR-20261202083459 §1: a customer egress proxy's URL, sealed by
		// apid to the fleet recipient, opened by vmmd to register a
		// session's VM with the agent egress gateway.
		cols("sandbox_egress_proxies", "sealed_url"),
		// ADR-20261208174206 §6: a session's brokered credentials and its
		// broker CA key, sealed by apid to the fleet recipient (a group
		// value inside it resealed by secretd), opened by vmmd to register
		// the session's VM with the agent egress gateway's broker.
		cols("sandbox_sessions", "credentials_sealed"),
		// ADR-20261204214006 §4: a database task's console login, sealed by
		// apid to the runtime domain as binding credentials are, delivered
		// by schedd and opened by vmmd as the task VM's only secret.
		cols("postgres_database_tasks", "credential_ciphertext"),
	)},
	{Domain: Outbound, Readers: []string{"outboundd"}, Roles: cpOnly, Wired: true, Columns: join(
		cols("outbound_integration_credentials", "authorization_sealed"),
		cols("outbound_integration_credential_keys", "authorization_sealed"),
		cols("ai_model_suppliers", "authorization_sealed"),
		// ADR-20261222164500 slice 3: a platform tenant's own model keys.
		cols("platform_tenant_model_keys", "authorization_sealed"),
		// ADR-20261027090017: a seller's OAuth clients and what its tenants
		// connected with them.
		cols("tenant_oauth_clients", "client_secret_sealed"),
		cols("tenant_connections", "tokens_sealed"),
		cols("tenant_connection_attempts", "exchange_sealed"),
		cols("tenant_connection_revocations", "tokens_sealed"),
		// ADR-20261231203032 §5: an agent's signed payment, until it is known
		// whether the seller settled it. It is of no use a minute after it
		// was signed, so a re-seal leaves it out.
		cols("agent_purchases", "signed_payment"),
	)},
	// ADR-20261110210000 slice 3j: the control plane's secretd pulls from
	// apps' private registries with it.
	{Domain: Build, Readers: []string{"imaged", "vmmd", "secretd"}, Roles: bothRoles, Wired: true, Columns: join(
		cols("app_registry_credentials", "password_encrypted"),
		cols("job_registry_credentials", "password_encrypted"),
		// ADR-20261205140000: a Compose project's credentials, opened by the
		// same pullers when an app holds none of its own for the host.
		cols("project_registry_credentials", "password_encrypted"),
	)},
	{Domain: Source, Readers: []string{"githubd"}, Roles: cpOnly, Wired: true, Columns: join(
		cols("github_installations", "sealed_install_token"),
		cols("github_webhook_secrets", "secret_sealed"),
	)},
	// gatewayd-internal on compute opens basic-auth credentials, log drain
	// headers and sealed edge-rule request header values
	// (ADR-20261108110000). gatewayd-public's DNS-provider token is not
	// stored in these columns, so it is not a reader.
	{Domain: Edge, Readers: []string{"gatewayd-internal", "secretd"}, Roles: bothRoles, Wired: true, Columns: join(
		cols("apps", "public_auth_basic"),
		cols("app_log_drains", "auth_header_sealed"),
		cols("application_standard_log_destinations", "auth_header_sealed"),
		cols("edge_rule_header_secrets", "ciphertext"),
	)},
	// The apps domains' certificate key (ADR-20261103163954 §3). edgednsd
	// seals it to this domain alone, never the fleet identity: the table is
	// new, so no reader needs a fleet copy, and a fleet holder must not get a
	// publicly trusted key for every app host.
	{Domain: EdgeTLS, Readers: []string{"gatewayd-public"}, Roles: computeOnly, Wired: true, Columns: join(
		cols("edge_tls_certificates", "key_sealed"),
	)},
	{Domain: PreviewTLS, Readers: []string{"gatewayd-public"}, Roles: cpOnly, Wired: true, Columns: join(
		cols("sandbox_preview_certificates", "key_sealed"),
	)},
	{Domain: Alerting, Readers: []string{"meterd"}, Roles: cpOnly, Wired: true, Columns: join(
		cols("alert_rules", "webhook_secret_sealed"),
		cols("alert_webhook_stand_downs", "webhook_secret_sealed"),
		cols("alert_channel_stand_downs", "pagerduty_target_sealed"),
		cols("notification_channels", "target_sealed"),
		cols("analytics_export_destinations", "secret_sealed"),
		// ADR-20261226103000: OTLP headers, sealed by apid, opened by meterd to deliver.
		cols("sandbox_telemetry_destinations", "headers_sealed"),
		cols("mcp_readiness_pagerduty_policies", "integration_key_sealed"),
		cols("mcp_readiness_fallback_policies", "integration_key_sealed", "webhook_secret_sealed"),
	)},
	// Per-project Neon API keys (ADR-20261112160000 §3). neond seals each
	// key to this domain alone and is its only reader: the table is new, so
	// there is no fleet copy.
	{Domain: Neon, Readers: []string{"neond"}, Roles: cpOnly, Wired: true, Columns: join(
		cols("neon_project_keys", "sealed_key"),
	)},
	// Consumer upstream credentials (ADR-20261206150000 §2). secretd is the
	// only reader; the table is new, so there is no fleet copy.
	{Domain: Consumer, Readers: []string{"secretd"}, Roles: cpOnly, Wired: true, Columns: join(
		cols("consumer_credentials", "sealed_value"),
	)},
	{Domain: Storage, Readers: []string{"s3-gatewayd"}, Roles: cpOnly, Wired: true, Columns: join(
		cols("object_storage_s3_credentials", "secret_sealed"),
		// Short-lived workload credentials (ADR-20261122191423); new
		// table, so there is no fleet copy.
		cols("object_storage_workload_credentials", "secret_sealed"),
	)},
	// Trigger config envelopes (jsonb leaves, not listed here) belong to
	// delivery too. apid merges an update without opening the stored config
	// and seals new credentials to the domain and, for now, the fleet key:
	// a schedd of the previous release opens them with the fleet key alone.
	{Domain: Delivery, Readers: []string{"schedd", "secretd"}, Roles: bothRoles, Wired: true, Columns: join(
		cols("execution_payloads", "sealed_payload"),
		cols("app_webhooks", "secret_sealed", "previous_secret_sealed"),
		cols("api_sandbox_webhook_partners", "signing_secret_sealed"),
		cols("commit_sources", "sealed_connection"),
	)},
	// ADR-20261110210000 slice 3k: the control plane's secretd also opens the
	// cluster key, to mint internal-service tokens for compute schedds.
	{Domain: Control, Readers: []string{"schedd", "secretd"}, Roles: bothRoles, Wired: true, Columns: join(
		cols("cluster_signing_keys", "sealed_blob"),
	)},
	// Account values are wired a group at a time (ADR 20261022111812):
	// apid seals and opens the TOTP secrets, inbound webhook secrets,
	// billing keys, workflow plans, PagerDuty acknowledgement secrets,
	// GitLab, Slack and Linear credentials, product email values and managed
	// realtime credentials through the domain, and apid and its clone worker
	// seal project clone values to it once it is domain-only. Data pipeline
	// values were never on the fleet key: they have their own identity
	// (Pipeline).
	{Domain: Account, Readers: []string{"apid", "apid-clone-worker", "apid-data-pipeline-worker"}, Roles: cpOnly, Wired: true, Columns: join(
		cols("accounts", "mfa_secret_encrypted"),
		// ADR-20261209093623: the per-account key of customer-user digests.
		cols("account_subject_keys", "key_sealed"),
		// ADR-20261224150000: Auth admin keys that only send customer mail,
		// and a message's bytes until it is sent. New tables, no fleet copy.
		cols("customer_outreach_keys", "key_sealed"),
		cols("customer_outreach_messages", "payload_sealed"),
		cols("tool_oauth_connections", "credentials_ciphertext"),
		cols("tool_oauth_authorizations", "flow_ciphertext"),
		cols("hosted_task_source_intents", "ciphertext"),
		cols("sandbox_job_secrets", "ciphertext"),
		// ADR-20261201081510 amendment 1: a recorded session's recording
		// key; vmmd gets only its public half.
		cols("sandbox_sessions", "record_key_sealed"),
		// apid seals a managed workflow's plan and its workflow worker
		// opens it; schedd never reads it.
		cols("agent_execution_workflows", "sealed_plan"),
		// Hosted tool bodies are opened only by apid. Queue replay can
		// include validation details, so its receipt is sealed as well.
		cols("agent_handoffs", "request_body", "result_body", "a2a_question", "a2a_answer"),
		// ADR-20261218143724: credentials for A2A webhooks and outside
		// agents, and mission calls waiting for a budget decision.
		cols("agent_a2a_push_configs", "credentials"),
		cols("agent_a2a_remotes", "credential"),
		cols("agent_mission_parked_calls", "invocation"),
		cols("agent_human_inputs", "definition", "answer"),
		cols("agent_inbox_payloads", "body"),
		cols("agent_mcp_actions", "sealed_request", "sealed_result"),
		cols("agent_webhook_receipts", "event_body"),
		cols("agent_queue_calls", "receipt"),
		cols("agent_work_checkpoints", "state_data"),
		cols("agent_work_contracts", "result_schema", "validation_errors"),
		cols("agent_work_items", "result_data"),
		// apid wraps each immutable Run object key; schedd receives only scoped
		// delegated data keys inside its Delivery envelope (ADR 20261114030000).
		cols("execution_files", "sealed_key"),
		cols("execution_task_versions", "sealed_definition"),
		cols("account_billing_connections", "sealed_secret"),
		// apid keeps the Data API's MCP server key to relay agent requests
		// (ADR-20261129150000); the runtime only ever sees its hash.
		cols("data_api_mcp_keys", "sealed_key"),
		cols("data_api_mcp_environment_keys", "sealed_key"),
		cols("inbound_webhook_endpoints", "signing_secret_sealed", "previous_signing_secret_sealed"),
		cols("gitlab_oauth_connections", "credentials_sealed"),
		cols("issue_slack_installations", "token_sealed"),
		cols("issue_slack_interaction_policies", "secret_sealed"),
		cols("issue_slack_oauth_flows", "sealed"),
		cols("issue_team_slack_destinations", "token_sealed"),
		cols("issue_tracker_linear_connections", "sealed_credential"),
		cols("issue_tracker_linear_oauth_flows", "sealed_state"),
		cols("managed_realtime_endpoints", "auth_token_sealed", "auth_token_previous_sealed", "callback_auth_token_sealed"),
		cols("managed_realtime_push_devices", "sealed"),
		cols("managed_realtime_push_providers", "sealed"),
		cols("mcp_readiness_pagerduty_acknowledgements", "signing_secret_sealed"),
		// apid opens a secret sync's provider token to read the provider and its
		// webhook secret to verify deliveries (ADR-20261218082208).
		cols("secret_syncs", "token_sealed", "webhook_secret_sealed"),
		cols("product_control_email_deliveries", "recipient_sealed", "unsubscribe_sealed"),
		cols("product_control_email_subscriptions", "grant_sealed", "pause_recipient_sealed"),
		cols("project_environment_clone_checkpoint_pg_connection_values", "ciphertext"),
		cols("project_environment_clone_checkpoint_postgres_credentials", "ciphertext"),
		cols("project_environment_clone_postgres_checkpoint_selections", "ciphertext"),
		cols("project_environment_clone_postgres_contents", "ciphertext"),
		cols("project_environment_clone_postgres_database_plans", "ciphertext"),
		cols("project_environment_clone_postgres_database_sql_pins", "ciphertext"),
		cols("project_environment_clone_postgres_inventories", "ciphertext"),
		cols("project_environment_clone_postgres_membership_plans", "ciphertext"),
		cols("project_environment_clone_postgres_role_plans", "ciphertext"),
		cols("project_environment_clone_postgres_target_sql_pins", "ciphertext"),
		cols("project_environment_clone_postgres_verification_attempts", "ciphertext"),
		cols("project_environment_clone_postgres_verifications", "ciphertext"),
	)},
	{Domain: Mail, Readers: []string{"maild"}, Roles: cpOnly, Dedicated: true, File: "/etc/faas/secrets/internal-mail/mail.age", Columns: join(
		cols("internal_mail_dkim_keys", "sealed_key"),
		cols("internal_mail_domains", "sealed_key"),
		cols("internal_mail_messages", "sealed_payload"),
	)},
	{Domain: MailVerification, Readers: []string{"apid"}, Roles: cpOnly, Dedicated: true, File: "/etc/faas/secrets/internal-mail/producer-verification.age", Columns: join(
		cols("platform_mail_producer_outbox", "sealed_security_alert", "sealed_verification"),
	)},
	{Domain: LiveQuery, Readers: []string{"livequeryd"}, Roles: cpOnly, Dedicated: true, File: "/etc/faas/secrets/livequeryd/keys.age", Columns: join(
		cols("managed_postgres_live_keys", "sealed_secret"),
		cols("managed_postgres_live_logins", "sealed_login"),
	)},
	// ADR-1591: apid seals data pipeline credentials and alert targets to
	// the pipeline recipient (apid.toml [data_pipelines] recipient_path) and
	// only the pipeline workers hold the identity (identity_path; this is
	// its documented location).
	{Domain: Pipeline, Readers: []string{"apid-data-pipeline-worker", "apid-data-pipeline-alert-worker"}, Roles: cpOnly, Dedicated: true, File: "/etc/faas/secrets/pipeline.age", Columns: join(
		cols("data_pipeline_alerts", "ciphertext"),
		cols("data_pipeline_connections", "ciphertext"),
	)},
}

// ProbeColumns hold non-secret probes, each sealed to the domain it proves
// (ADR-178's fleet probe, and one row per domain in seal_domain_probe).
var ProbeColumns = []Column{
	{Table: "fleet_seal_domain_probe", Name: "sealed_blob"},
	{Table: "seal_domain_probe", Name: "sealed_blob"},
}

// PlaintextSecretColumns hold secrets that are not sealed yet. Each has a
// sealed replacement being rolled out and is dropped in a later release.
var PlaintextSecretColumns = []Column{
	{Table: "github_webhook_secrets", Name: "secret_value"},
}

// CallerKeyEncryptedColumns hold ciphertext encrypted by the service with a
// key derived from a caller-supplied secret that is never persisted.
var CallerKeyEncryptedColumns = []Column{
	{Table: "object_download_batch_receipts", Name: "sealed_parts"},
}

// NonSecretColumns hold binary data that does not require a seal domain.
var NonSecretColumns = []Column{
	// SHA-256 digests used for replay and lease identity checks.
	{Table: "agent_lock_calls", Name: "request_hash"},
	{Table: "agent_memory_calls", Name: "request_hash"},
	{Table: "agent_object_import_batches", Name: "request_sha256"},
	{Table: "agent_postgres_exports", Name: "request_sha256"},
	{Table: "agent_queue_calls", Name: "request_hash"},
	{Table: "agent_queue_calls", Name: "lease_fingerprint"},
	{Table: "agent_result_calls", Name: "request_hash"},
	{Table: "agent_worker_pool_calls", Name: "request_hash"},
	{Table: "hosted_agent_approval_threads", Name: "scope_sha256"},
	// Lease status, memory revision (no value) and pool capacity counters.
	{Table: "agent_lock_calls", Name: "result"},
	{Table: "agent_memory_calls", Name: "receipt"},
	{Table: "agent_worker_pool_calls", Name: "receipt"},
	// Artifact receipts carry bounded status, IDs, counts and digests.
	{Table: "agent_artifacts", Name: "copy_receipt"},
	{Table: "agent_object_import_batches", Name: "items"},
	{Table: "agent_postgres_exports", Name: "receipt"},
	// Producer/issuer identity and wait selectors. A wait, cancellation or
	// replay receipt carries job IDs and counts only, never worker output.
	{Table: "agent_queue_calls", Name: "routing"},
	{Table: "agent_result_calls", Name: "routing"},
	{Table: "agent_result_calls", Name: "receipt"},
	// capture_agent_platform_event projects allowlisted, bounded scalar
	// resource metadata from trusted platform producers (including object keys).
	{Table: "agent_platform_receipts", Name: "event_body"},
	// These lookup IDs and fingerprints are domain-separated HMAC digests.
	// The recovery token used to derive them is never persisted.
	{Table: "object_download_batch_receipts", Name: "fingerprint"},
	{Table: "object_download_batch_receipts", Name: "request_id"},
	{Table: "object_download_batch_releases", Name: "request_id"},
	// Only a SHA-256 digest of the short-lived grant is persisted.
	{Table: "response_cache_check_grants", Name: "digest"},
	// These payloads contain anonymous, cache-eligible public responses.
	{Table: "response_cache_preparations", Name: "payload"},
	{Table: "response_cache_publication_undo", Name: "payload"},
	{Table: "response_cache_publications", Name: "payload"},
	// Only a SHA-256 digest of a consumer team invite token is persisted;
	// the token itself goes to the invitee once and is never stored.
	{Table: "api_consumer_members", Name: "invite_token_hash"},
}

// All returns every domain in registry order.
func All() []Spec {
	out := make([]Spec, len(registry))
	copy(out, registry)
	return out
}

// Lookup returns the spec of d.
func Lookup(d Domain) (Spec, bool) {
	for _, s := range registry {
		if s.Domain == d {
			return s, true
		}
	}
	return Spec{}, false
}

// Parse validates a domain name from a flag or config value.
func Parse(name string) (Domain, error) {
	if _, ok := Lookup(Domain(name)); !ok {
		return "", fmt.Errorf("sealdomain: unknown domain %q", name)
	}
	return Domain(name), nil
}

// ColumnDomain returns the domain that owns table.column.
func ColumnDomain(table, column string) (Domain, bool) {
	for _, s := range registry {
		for _, c := range s.Columns {
			if c.Table == table && c.Name == column {
				return s.Domain, true
			}
		}
	}
	return "", false
}

// ReaderDomains returns the domains a daemon opens, sorted by name.
func ReaderDomains(daemon string) []Domain {
	var out []Domain
	for _, s := range registry {
		for _, r := range s.Readers {
			if r == daemon {
				out = append(out, s.Domain)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
