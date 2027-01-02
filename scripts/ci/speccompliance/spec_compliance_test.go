package speccompliance

// spec_compliance_test.go is the CI gate that keeps api/openapi.yaml honest.
// It walks the Go AST of cmd/apid/server.go (routes), the pkg/api/* DTO files
// (schemas), and pkg/api/errors.go (Code* constants + StatusForCode) and
// asserts every entry has a matching entry in the spec — and vice versa.
//
// Three tests, each scoped to a single drift surface so a failure message
// points at the problem precisely. The tests are pure AST + YAML parsing:
// no reflection, no codegen, no I/O. Runs in <100 ms on a laptop.
//
// Run via: make spec-check (this file is the gate).

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const (
	serverSrcPath                    = "server.go"
	dtoFile                          = "dto.go"
	eventReplayBackfillFile          = "event_replay_backfill.go"
	workflowFile                     = "workflow_dag.go" // ADR-081 — workflow deployment DTOs and validation
	secretsFile                      = "secrets.go"
	envFile                          = "env.go"             // issue #395 / ADR-045
	registryFile                     = "registry_auth.go"   // issue #461 / ADR-062
	alertsFile                       = "alerts.go"          // issue #396 PR 3 / ADR-045
	alertsDeliveryFile               = "alerts_delivery.go" // ADR-123 PR-D — AlertDeliveryResponse wire DTO
	alertsPresetsFile                = "alerts_presets.go"  // ADR-123 / issue #1233 — alert-preset catalog DTOs
	canaryCustomStageFile            = "canary/dto.go"      // issue #976 / ADR-122 / production-leveling Stream F — CustomStage wire DTO
	manifestFile                     = "appmanifest.go"
	cliauthFile                      = "cliauth.go"
	mfaFile                          = "mfa.go"
	sessionsFile                     = "sessions.go" // IAM-3 (ADR-039)
	errorsFile                       = "errors.go"
	wakeTLFile                       = "wake_timeline.go"    // issue #517 PR-C / ADR-064
	sidecarTimelineFile              = "sidecar_timeline.go" // issue #463 / ADR-069 — sidecar lifecycle timeline DTOs
	orgsFile                         = "orgs.go"             // issue #190 / IAM-6 / ADR-061 PR 5
	orgBillingFile                   = "org_billing.go"      // ADR-202610171904 organization financial subject DTO
	scanFile                         = "dto_scan.go"         // issue #464 / ADR-055 — per-deploy grype CVE scan DTOs
	webhooksFile                     = "webhooks.go"         // issue #476 / ADR-076
	inboundWebhooksFile              = "inbound_webhooks.go" // ADR-212 — durable provider webhook ingress DTOs
	realtimeFile                     = "realtime.go"         // ADR-156 — managed realtime endpoint DTOs
	logDrainsFile                    = "logdrains.go"        // issue #1398 O4 — customer runtime log destinations
	billingFile                      = "billing.go"          // PR-P3 — admin reconcile + future billing DTOs
	diffFile                         = "diff.go"             // PR-1 of the deploy-diff cluster — DiffRequest / DiffResponse wire DTOs
	upstreamsFile                    = "upstreams.go"        // ADR-098 §9.A PR-B
	triggerFile                      = "trigger.go"          // issue #757 / ADR-100 — trigger primitive wire DTOs
	oidcFile                         = "oidc.go"             // ADR-101 / PR-A — OIDC / keyless deploy auth DTOs
	envDiffFile                      = "env_diff.go"         // ADR-117 PR-C — EnvDiffResponse / EnvDiffRow / EnvDiffCell wire DTOs
	operatorConfigFile               = "operator_config.go"  // ADR-132 — operator runtime configuration
	obsFile                          = "obs.go"              // Obs-Meta + Trace-IDs Mega-PR / C7 — operator obs backend DTOs + ObsHealthResponse
	corsPresetsFile                  = "cors_preset_dto.go"  // issue #975 #4 PR-B / ADR-129 — CORS preset DTOs
	aiModelsFile                     = "ai_models.go"        // ADR-20261223123851 — models supplied by Gregale
	uploadSessionFile                = "upload_session.go"   // issue #1182 §P1 PR-1 — resumable upload session DTOs
	managedPostgresFile              = "managed_postgres.go"
	envBatchFile                     = "env_batch.go"        // ADR-20261103171917
	agentInspectionFile              = "agent_inspection.go" // ADR-20261103211147
	openapiContractFile              = "openapi_contract.go"
	executionsFile                   = "executions.go"                  // ADR-171 — disposable one-shot execution DTOs
	appTasksFile                     = "app_tasks.go"                   // ADR-230 — deployment-attached one-off command DTOs
	projectsFile                     = "projects.go"                    // issue #2201 — durable project lifecycle and recovery DTOs
	devSyncFile                      = "dev_sync.go"                    // developer edit-to-live history
	privateNetworkFile               = "private_network.go"             // Gregale-owned private network fabric DTOs
	queueBindingFile                 = "queue_bindings.go"              // first-class queue binding DTOs
	outboundBindingsFile             = "outbound_bindings.go"           // managed outbound binding DTOs
	platformTenantsFile              = "platform_tenants.go"            // ADR-226 account-level platform customers
	platformTenantCredentialsFile    = "platform_tenant_credentials.go" // ADR-236 account-level customer credentials
	runtimePolicyFile                = "runtime_policy.go"              // app and traffic control-plane convergence status
	serviceMapFile                   = "service_map.go"                 // ADR-1131 account service map DTOs
	applicationStandardsFile         = "application_standards.go"       // ADR-435 immutable application standards
	applicationStandardResourcesFile = "application_standard_resources.go"
	applicationStandardMutationsFile = "application_standard_mutations.go"
	standardAssignmentsFile          = "application_standard_assignments.go"
	standardRolloutMutationsFile     = "application_standard_operation_mutations.go"
	executionCapabilitiesFile        = "execution_capabilities.go"    // ADR-171 — Runs preflight capability DTOs
	executionArtifactGrantsFile      = "execution_artifact_grants.go" // ADR-171 — one-time cross-agent artifact capabilities
	executionPipelineFile            = "execution_pipelines.go"
	executionWorkflowManagedFile     = "execution_workflow_managed.go" // ADR-171 — server-managed sequential workflow DTOs
	runtimeReleasesFile              = "runtime_releases.go"           // ADR-736 immutable runtime identity and update preview DTOs
	devBucketsFile                   = "dev_buckets.go"
	imageRunsFile                    = "image_runs.go"           // ADR-1161 — docker-run-shaped image run DTOs
	rolloutDecisionFile              = "rollout_decision.go"     // ADR-1447 explained rollout decisions
	releaseRollbackFile              = "release_rollback.go"     // ADR-1448 releases that change the database
	configRevisionsFile              = "config_revisions.go"     // ADR-1451 guarded, reversible config changes
	releaseFreezesFile               = "release_freezes.go"      // ADR-20261019071733 deploy freezes
	releaseGatesFile                 = "release_gates.go"        // ADR-20261019071734 release gates
	releaseApprovalsFile             = "release_approvals.go"    // ADR-20261020085706 release approvals
	releaseDiffFile                  = "release_diff.go"         // ADR-20261021101117 release diff
	releaseOutcomeFile               = "release_outcome.go"      // ADR-1448 amendment 1 release outcome checks
	releaseTimelineFile              = "release_timeline.go"     // ADR-20261022120744 release page timeline
	scheduledReleasesFile            = "scheduled_releases.go"   // ADR-20261021152201 scheduled releases
	databaseSwitchFile               = "database_switch.go"      // ADR-20261023181931 rollbacks that restore the database
	changeTimelineFile               = "change_timeline.go"      // ADR-751 app change timeline DTOs
	customMetricSeriesFile           = "custom_metric_series.go" // ADR-745 custom metric history DTOs
	operatorPlatformFlagsFile        = "operator_platform_flags.go"
)

// previewFields are DTO fields that apid shows only to accounts in a
// preview's rollout and omits for everyone else, so they stay out of the
// public spec and generated SDKs until launch.
var previewFields = map[string]map[string]bool{
	// ADR-1027 storage growth (FAAS_MANAGED_POSTGRES_STORAGE_RESIZE_ACCOUNTS).
	"ResizeManagedPostgresDatabaseRequest": {"storage_limit_bytes": true},
	"ManagedPostgresResize":                {"from_storage_limit_bytes": true, "target_storage_limit_bytes": true},
	"ManagedPostgresCapabilities":          {"storage_resize": true},
	// Agent outcome checks, agent connections and private app access are internal capabilities.
	"HostedAgentVersionSpec": {"outcome_checks": true},
	// code_tools is set by the build of an agent written in code; a request that carries it is refused.
	"HostedAgentCapabilityPolicy": {"code_tools": true, "data": true, "private": true},
	// Sandbox checkpoints, named volumes, private networking and MCP servers are internal capabilities.
	"CreateSandboxRequest": {"checkpoint": true, "mcp": true, "private": true, "volumes": true},
	"Sandbox":              {"checkpoint_id": true, "mcp": true, "private": true, "volumes": true},
	"ResumeSandboxRequest": {"accept_older_volume_versions": true},
}

// routeExclude lists server.go routes that are deliberately not in the
// public OpenAPI spec. Keep this in sync with the explanatory comments in
// server.go's handler() method. Sorted alphabetically for diff stability.
//
// PR #2 (issue #165, ADR-032) moved /login, /signup, /login/forgot,
// /auth/reset, /v1/auth/google, /v1/auth/github, and
// /dashboard/account/set-password into the public spec — the
// dashboard auth surface is now real auth, not a backstop fallback.
var routeExclude = map[string]bool{
	// Browser-only views and the session form for the deployment-check policy.
	"GET /dashboard/apps/{slug}/preview-production/{id}":                                      true,
	"GET /dashboard/apps/{slug}/preview-request-comparisons/{before_request}/{after_request}": true,
	"GET /dashboard/apps/{slug}/preview-requests/{request_id}":                                true,
	"POST /dashboard/apps/{slug}/deployment-check-policy":                                     true,

	// ADR-20261122194324: fixed empty key set for old gateways' fail-closed api-key MCP policies.
	"GET /v1/mcp/consumer-key-jwks.json":                      true,
	"GET /v1/referrals/checkout":                              true, // private browser checkout hint; mounted in sales.go
	"GET /v1/orgs/{slug}/referrals/checkout":                  true, // private browser checkout hint for an organization's first purchase
	"GET /v1/sales/templates":                                 true, // private sales message tools; session authentication
	"POST /v1/sales/templates":                                true,
	"GET /v1/sales/templates/{template}":                      true,
	"PUT /v1/sales/templates/{template}":                      true,
	"GET /v1/sales/leads/{lead}/templates/{template}/preview": true,

	"GET /v1/sales/qualification":              true, // private qualification and closing analysis
	"GET /v1/sales/leads/{lead}/qualification": true,
	"PUT /v1/sales/leads/{lead}/qualification": true,

	"GET /v1/sales/alerts":                   true, // private sales attention and history
	"GET /v1/sales/leads/{lead}/activities":  true,
	"POST /v1/sales/leads/{lead}/activities": true,

	"GET /v1/sales/inquiries/challenge":            true, // website intake; x-internal contract
	"POST /v1/sales/inquiries":                     true,
	"GET /v1/sales/inquiries":                      true, // private sales inbox
	"PUT /v1/sales/inquiries/{inquiry}/assignment": true,
	"PUT /v1/sales/inquiries/{inquiry}/close":      true,

	// ADR-20261112134100: private staff inbox metadata; public customer counterparts remain documented.
	"GET /v1/admin/support/notifications":          true,
	"POST /v1/admin/support/tickets/{ticket}/read": true,
	// ADR-20261115175927: the private staff inbox API, now registered literally; the operator console reads it.
	"GET /v1/admin/support/tickets":                                               true,
	"GET /v1/admin/support/tickets/{ticket}":                                      true,
	"GET /v1/admin/support/tickets/{ticket}/messages":                             true,
	"POST /v1/admin/support/tickets/{ticket}/messages":                            true,
	"POST /v1/admin/support/tickets/{ticket}/notes":                               true,
	"GET /v1/admin/support/tickets/{ticket}/events":                               true,
	"POST /v1/admin/support/tickets/{ticket}/close":                               true,
	"POST /v1/admin/support/tickets/{ticket}/reopen":                              true,
	"POST /v1/admin/support/tickets/{ticket}/pause":                               true,
	"POST /v1/admin/support/tickets/{ticket}/resume":                              true,
	"POST /v1/admin/support/tickets/{ticket}/triage":                              true,
	"POST /v1/admin/support/availability":                                         true,
	"GET /v1/admin/support/policies":                                              true,
	"POST /v1/admin/support/policies":                                             true,
	"GET /v1/admin/support/teams":                                                 true,
	"POST /v1/admin/support/teams":                                                true,
	"GET /v1/admin/support/staff":                                                 true,
	"POST /v1/admin/support/staff":                                                true,
	"GET /v1/admin/support/events":                                                true,
	"GET /v1/admin/support/report":                                                true,
	"GET /v1/admin/support/tickets/{ticket}/engineering":                          true,
	"POST /v1/admin/support/tickets/{ticket}/engineering":                         true,
	"POST /v1/admin/support/tickets/{ticket}/engineering/preview":                 true,
	"POST /v1/admin/support/tickets/{ticket}/engineering/publish":                 true,
	"POST /v1/admin/support/tickets/{ticket}/redactions/preview":                  true,
	"POST /v1/admin/support/tickets/{ticket}/redactions/apply":                    true,
	"GET /v1/admin/support/tickets/{ticket}/customer":                             true,
	"DELETE /v1/apps/{slug}/operation-approval-forms/{id}":                        true, // ADR-20261019001500 approval input forms; gated by FAAS_OPERATION_APPROVAL_INPUTS_ACCOUNTS until prod-tested
	"DELETE /v1/apps/{slug}/operation-concurrency/{id}":                           true, // ADR-20261018210500 per-customer Operation concurrency; gated by FAAS_OPERATION_CONCURRENCY_ACCOUNTS until prod-tested
	"GET /v1/apps/{slug}/operation-approval-forms":                                true, // ADR-20261019001500 approval input forms; gated by FAAS_OPERATION_APPROVAL_INPUTS_ACCOUNTS until prod-tested
	"GET /v1/apps/{slug}/operation-concurrency":                                   true, // ADR-20261018210500 per-customer Operation concurrency; gated by FAAS_OPERATION_CONCURRENCY_ACCOUNTS until prod-tested
	"GET /v1/apps/{slug}/operation-schedules":                                     true, // ADR-20261018161833 Operation schedules; gated by FAAS_OPERATION_SCHEDULES_ACCOUNTS until prod-tested
	"GET /v1/apps/{slug}/operations/{id}/approvals/{step}/form":                   true, // ADR-20261019001500 approval input forms; gated by FAAS_OPERATION_APPROVAL_INPUTS_ACCOUNTS until prod-tested
	"GET /v1/apps/{slug}/operations/{id}/children":                                true, // ADR-20261018183000 child Operations; gated by FAAS_OPERATION_CHILDREN_ACCOUNTS until prod-tested
	"GET /v1/platform-tenant-self/customer-operation-queue":                       true, // ADR-20261018210500 per-customer Operation concurrency; gated by FAAS_OPERATION_CONCURRENCY_ACCOUNTS until prod-tested
	"GET /v1/platform-tenant-self/customer-operation-schedules":                   true, // ADR-20261018161833 Operation schedules; gated by FAAS_OPERATION_SCHEDULES_ACCOUNTS until prod-tested
	"GET /v1/platform-tenant-self/customer-operation-schedules/{id}":              true, // ADR-20261018161833 Operation schedules; gated by FAAS_OPERATION_SCHEDULES_ACCOUNTS until prod-tested
	"GET /v1/platform-tenant-self/customer-operations/{id}/approvals/{step}/form": true, // ADR-20261019001500 approval input forms; gated by FAAS_OPERATION_APPROVAL_INPUTS_ACCOUNTS until prod-tested
	"GET /v1/platform-tenant-self/customer-operations/{id}/children":              true, // ADR-20261018183000 child Operations; gated by FAAS_OPERATION_CHILDREN_ACCOUNTS until prod-tested
	"GET /v1/runtime/job-operations/{id}/children":                                true, // ADR-20261018183000 child Operations; gated by FAAS_OPERATION_CHILDREN_ACCOUNTS until prod-tested
	"GET /v1/runtime/operations/{id}/children":                                    true, // ADR-20261018183000 child Operations; gated by FAAS_OPERATION_CHILDREN_ACCOUNTS until prod-tested
	"GET /v1/runtime/workflow-operations/{id}/children":                           true, // ADR-20261018183000 child Operations; gated by FAAS_OPERATION_CHILDREN_ACCOUNTS until prod-tested
	"POST /dashboard/apps/{slug}/issues/{issue_id}/split-rules":                   true, // session + CSRF adapter for the public split-rule creation API
	"POST /dashboard/apps/{slug}/issues/{issue_id}/split-rules/{rule_id}":         true, // session + CSRF adapter for the public split-rule update API
	"POST /dashboard/apps/{slug}/issues/{issue_id}/split-rules/{rule_id}/undo":    true, // session + CSRF adapter for the public split-rule undo API
	"POST /dashboard/apps/{slug}/profiles/deployment-policy":                      true, // session + CSRF adapter for automatic profiling policy
	"POST /dashboard/apps/{slug}/profiles/investigations/{id}/check":              true, // session + CSRF adapter for the profiling regression API
	"POST /dashboard/apps/{slug}/profiles/investigations":                         true, // session + CSRF adapter for the profiling investigation API
	"POST /dashboard/apps/{slug}/issues/{issue_id}/actions":                       true, // scoped HTML/CSRF adapter for the public issue action API
	"POST /dashboard/apps/{slug}/issues/impact-alert-policy":                      true, // scoped HTML/CSRF adapter for issue impact alert policy updates
	"POST /dashboard/apps/{slug}/issues/ownership-rules":                          true, // scoped HTML/CSRF adapter for issue ownership routing policy updates
	"POST /dashboard/postgres/overage":                                            true, // session + CSRF adapter for PUT /v1/postgres/overage (ADR-20261025094915)
	// Fixed-executor repair preview routes are documented in docs/data-repair.md;
	// they are not part of the public SDK contract until native qualification.
	"GET /v1/apps/{slug}/data-repair/review":                            true,
	"GET /v1/apps/{slug}/data-repair/sources":                           true,
	"GET /v1/apps/{slug}/data-repair/doctor":                            true,
	"GET /v1/apps/{slug}/data-repair/sources/{id}/history":              true,
	"GET /v1/apps/{slug}/data-repair/sources/{id}/plans/{plan}":         true,
	"POST /v1/apps/{slug}/data-repair/sources/{id}/plans/{plan}/verify": true,
	"GET /v1/apps/{slug}/data-repair/source-scopes":                     true,
	"GET /v1/apps/{slug}/data-repair/{asset}":                           true,
	"POST /v1/apps/{slug}/data-repair/operations":                       true,
	"GET /v1/apps/{slug}/data-repair/operations/{id}":                   true,
	"POST /v1/apps/{slug}/data-repair/operations/{id}/validate":         true,
	"POST /v1/apps/{slug}/data-repair/operations/{id}/verify":           true,
	"POST /v1/apps/{slug}/data-repair/operations/{id}/replace":          true,
	"POST /v1/apps/{slug}/data-repair/operations/{id}/resolve":          true,
	"POST /v1/apps/{slug}/data-repair/operations/{id}/{action}":         true,
	// ADR-202610171453: default-off internal hosting is absent from public OpenAPI/SDK discovery.
	"DELETE /v1/internal/hosting/sites/{site}":                                     true,
	"DELETE /v1/internal/hosting/sites/{site}/automation-credentials/{credential}": true,
	"DELETE /v1/internal/hosting/sites/{site}/domains/{domain}":                    true,
	"DELETE /v1/internal/hosting/sites/{site}/oidc-trusts/{trust}":                 true,
	"DELETE /v1/internal/hosting/sites/{site}/previews/{preview}":                  true,
	"DELETE /v1/internal/hosting/sites/{site}/releases/{release}":                  true,
	"GET /v1/internal/hosting/capabilities":                                        true,
	"GET /v1/internal/hosting/sites":                                               true,
	"GET /v1/internal/hosting/sites/{site}":                                        true,
	"GET /v1/internal/hosting/sites/{site}/automation-credentials":                 true,
	"GET /v1/internal/hosting/sites/{site}/ci/{run}":                               true,
	"GET /v1/internal/hosting/sites/{site}/cleanup":                                true,
	"GET /v1/internal/hosting/sites/{site}/diagnostics":                            true,
	"GET /v1/internal/hosting/sites/{site}/domains":                                true,
	"GET /v1/internal/hosting/sites/{site}/history":                                true,
	"GET /v1/internal/hosting/sites/{site}/oidc-trusts":                            true,
	"GET /v1/internal/hosting/sites/{site}/preview-capacity":                       true,
	"GET /v1/internal/hosting/sites/{site}/previews":                               true,
	"GET /v1/internal/hosting/sites/{site}/releases":                               true,
	"GET /v1/internal/hosting/sites/{site}/runs":                                   true,
	"GET /v1/internal/hosting/sites/{site}/status":                                 true,
	"GET /v1/internal/hosting/sites/{site}/traffic":                                true,
	"GET /v1/internal/hosting/usage":                                               true,
	"POST /v1/internal/hosting/oidc/exchange":                                      true,
	"POST /v1/internal/hosting/sites":                                              true,
	"POST /v1/internal/hosting/sites/{site}/automation-credentials":                true,
	"POST /v1/internal/hosting/sites/{site}/ci-setup":                              true,
	"POST /v1/internal/hosting/sites/{site}/ci/{run}/cancel":                       true,
	"POST /v1/internal/hosting/sites/{site}/ci/{run}/preview":                      true,
	"POST /v1/internal/hosting/sites/{site}/domains":                               true,
	"POST /v1/internal/hosting/sites/{site}/domains/{domain}/recover":              true,
	"POST /v1/internal/hosting/sites/{site}/oidc-trusts":                           true,
	"POST /v1/internal/hosting/sites/{site}/previews":                              true,
	"POST /v1/internal/hosting/sites/{site}/promotions":                            true,
	"POST /v1/internal/hosting/sites/{site}/releases":                              true,
	"POST /v1/internal/hosting/sites/{site}/releases/{release}/finalize":           true,
	"POST /v1/internal/hosting/sites/{site}/releases/{release}/uploads":            true,
	"POST /v1/runtime/job-operations/{id}/children":                                true, // ADR-20261018183000 child Operations; gated by FAAS_OPERATION_CHILDREN_ACCOUNTS until prod-tested
	"POST /v1/runtime/workflow-operations/{id}/children":                           true, // ADR-20261018183000 child Operations; gated by FAAS_OPERATION_CHILDREN_ACCOUNTS until prod-tested
	"PUT /v1/internal/hosting/sites/{site}/ci/{run}":                               true,
	"PUT /v1/internal/hosting/sites/{site}/retention":                              true,
	"PUT /v1/internal/hosting/sites/{site}/suspension":                             true,

	// ADR-1027 in-place major upgrades: a preview gated by
	// FAAS_MANAGED_POSTGRES_UPGRADE_ACCOUNTS and answering like unregistered
	// routes outside it, so it stays out of the public OpenAPI spec and
	// generated SDKs until launch. pkg/api keeps its client for the CLI.
	// Mirror across this list AND cmd/sdk-coverage/main.go::routeExclude.
	"POST /v1/postgres/databases/{id}/upgrade":              true,
	"GET /v1/postgres/databases/{id}/upgrades/{upgrade_id}": true,
	// ADR-20261102123523 PR preview databases: behind the preview-databases
	// capability until launch. Mirror in cmd/sdk-coverage/main.go::routeExclude.
	"PUT /v1/postgres/databases/{id}/previews": true,

	"POST /integrations/slack/actions":                     true, // ADR-1497 signed managed Slack actions.
	"POST /integrations/slack/events":                      true, // ADR-1497 signed Slack uninstall/revocation callbacks.
	"POST /integrations/slack/issues/{app_id}":             true, // ADR-1496 Slack-signed provider callback; no account credentials
	"GET /dashboard/apps/{slug}/issues/responses":          true, // ADR-1495 authenticated browser-only response inbox
	"GET /dashboard/orgs/{slug}/transfer":                  true, // ADR-20261128150000 browser-only ownership transfer confirm page
	"GET /dashboard/orgs/{slug}/delete":                    true, // ADR-20261128150000 browser-only organization delete confirm page
	"GET /dashboard/orgs/{slug}/move":                      true, // ADR-20261129140000 browser-only org resource move confirm page
	"GET /dashboard/orgs/{slug}/convert":                   true, // ADR-20261204061753 browser-only org convert-to-personal confirm page
	"GET /dashboard/orgs/{slug}/owners/add":                true, // ADR-20261201201442 browser-only add-owner confirm page
	"GET /dashboard/orgs/{slug}/owners/remove":             true, // ADR-20261201201442 browser-only remove-owner confirm page
	"GET /dashboard/apps/{slug}/issues/{issue_id}/triage":  true, // ADR-1492 authenticated browser-only native response surface
	"POST /dashboard/apps/{slug}/issues/{issue_id}/triage": true, // ADR-1492 authenticated browser-only native response surface

	"GET /dashboard/apps/{slug}/issues/tracker-notifications":                           true, // authenticated browser-only tracker review/notification surface
	"POST /dashboard/apps/{slug}/issues/tracker-notifications":                          true, // authenticated browser-only tracker review/notification surface
	"GET /dashboard/apps/{slug}/issues/tracker-notifications/triage/{notification_id}":  true, // authenticated browser-only tracker review/notification surface
	"POST /dashboard/apps/{slug}/issues/tracker-notifications/triage/{notification_id}": true, // authenticated browser-only tracker review/notification surface
	"GET /dashboard/apps/{slug}/issues/tracker-review":                                  true, // authenticated browser-only tracker review/notification surface
	"GET /dashboard/apps/{slug}/issues/{issue_id}/tracker-sync/{link_id}":               true, // authenticated browser-only tracker review/notification surface
	// Browser session and named-CSRF adapters for documented MCP APIs.
	"POST /dashboard/mcp/apps/{slug}/alerts":                           true,
	"POST /dashboard/mcp/apps/{slug}/alerts/{id}":                      true,
	"POST /dashboard/mcp/apps/{slug}/incidents/{id}/attention-actions": true,
	"POST /dashboard/mcp/apps/{slug}/alerts/{id}/pagerduty":            true,
	"POST /dashboard/mcp/apps/{slug}/alerts/{id}/reminder-defaults":    true,
	"POST /dashboard/mcp/apps/{slug}/alerts/{id}/fallback":             true,
	"POST /dashboard/mcp/apps/{slug}/maintenance":                      true,
	"POST /dashboard/mcp/apps/{slug}/maintenance/{id}/cancel":          true,
	"POST /dashboard/mcp/apps/{slug}/notifications/actions":            true,
	"POST /dashboard/mcp/apps/{slug}/oauth":                            true,
	"POST /dashboard/mcp/retirements/{id}":                             true,

	"GET /dashboard/apps/{slug}/profiles/captures":                           true, // ADR-1155 HTML captures page over the profile capture API
	"POST /dashboard/apps/{slug}/profiles/captures":                          true, // ADR-1155 session + CSRF adapter for the profile capture API
	"POST /dashboard/apps/{slug}/profiles/captures/{id}/delete":              true, // ADR-1155 session + CSRF adapter for capture delete
	"GET /dashboard/apps/{slug}/profiles/captures/{id}":                      true, // ADR-1155 HTML capture page over the profile capture API
	"GET /dashboard/apps/{slug}/profiles/captures/{id}/pprof":                true, // ADR-1155 session-authenticated download adapter
	"GET /dashboard/apps/{slug}/profiles/captures/{id}/diff":                 true, // ADR-1155 HTML comparison page over the capture diff API
	"POST /dashboard/apps/{slug}/issues/frequency-alerts":                    true, // scoped HTML/CSRF frequency alert policy adapter
	"POST /dashboard/apps/{slug}/issues/bulk-actions":                        true, // session/CSRF HTML adapter for the corresponding public Issues API
	"POST /dashboard/apps/{slug}/issues/saved-views":                         true, // session/CSRF HTML adapter for the corresponding public Issues API
	"POST /dashboard/apps/{slug}/issues/teams":                               true, // session/CSRF HTML adapter for the corresponding public Issues API
	"POST /dashboard/apps/{slug}/issues/{issue_id}/tracker-links":            true, // session/CSRF HTML adapter for the corresponding public Issues API
	"GET /v1/product-control/email/unsubscribe":                              true,
	"POST /v1/product-control/email/unsubscribe":                             true,
	"GET /v1/product-control/email-unsubscribe.js":                           true,
	"GET /v1/apps/{slug}/product/email-opt-outs":                             true,
	"GET /v1/product-control/customer/{slug}/email-opt-outs":                 true,
	"POST /v1/product-control/email/resend-events":                           true,
	"GET /v1/apps/{slug}/product/email-deliveries":                           true,
	"POST /v1/apps/{slug}/product/email-deliveries/{delivery}/retry":         true,
	"GET /v1/apps/{slug}/product/billing/documents":                          true,
	"GET /v1/apps/{slug}/product/billing/documents/{document}/handoff":       true,
	"GET /v1/apps/{slug}/product/billing/receipts":                           true,
	"POST /v1/apps/{slug}/product/onboarding/workspaces":                     true,
	"POST /v1/apps/{slug}/product/onboarding/preview":                        true,
	"POST /v1/apps/{slug}/product/onboarding/confirm":                        true,
	"GET /v1/apps/{slug}/product/onboarding/{onboarding}":                    true,
	"GET /v1/apps/{slug}/product/team-policy":                                true,
	"POST /v1/apps/{slug}/product/team-policy/preview":                       true,
	"PUT /v1/apps/{slug}/product/team-policy":                                true,
	"GET /v1/product-control/portal-guidance.js":                             true,
	"GET /v1/product-control/portal-email.js":                                true,
	"GET /v1/product-control/customer/{slug}/email-preferences":              true,
	"PUT /v1/product-control/customer/{slug}/email-preferences":              true,
	"GET /v1/apps/{slug}/product/email-recoveries":                           true,
	"POST /v1/product-control/customer/{slug}/email-recovery":                true,
	"GET /v1/product-control/customer/{slug}/email-recoveries":               true,
	"GET /v1/product-control/customer/{slug}/email-deliveries":               true,
	"GET /v1/product-control/portal-activity.js":                             true,
	"GET /v1/product-control/portal-history.js":                              true,
	"GET /v1/product-control/customer/{slug}/work-history":                   true,
	"GET /v1/product-control/portal-run.js":                                  true,
	"GET /v1/product-control/customer/{slug}/operations/{operation}/details": true,
	"GET /v1/product-control/customer/{slug}/activity":                       true,
	"GET /v1/product-control/portal-notifications.js":                        true,
	"GET /v1/product-control/customer/{slug}/notifications":                  true,
	"POST /v1/product-control/customer/{slug}/notifications/read":            true,
	"GET /v1/product-control/portal-help.js":                                 true,
	"POST /v1/product-control/customer/{slug}/help":                          true,
	"GET /v1/product-control/customer/{slug}/help":                           true,
	"GET /v1/product-control/customer/{slug}/help/{request}":                 true,
	"GET /v1/apps/{slug}/product/help":                                       true,
	"GET /v1/apps/{slug}/product/help/{request}":                             true,
	"PUT /v1/apps/{slug}/product/help/{request}":                             true,
	"GET /v1/product-control/portal-team.js":                                 true,
	"GET /v1/product-control/customer/{slug}/team":                           true,
	"POST /v1/product-control/customer/{slug}/team/preview":                  true,
	"POST /v1/product-control/customer/{slug}/team/confirm":                  true,
	"GET /v1/product-control/customer/{slug}/team/actions":                   true,
	"GET /v1/product-control/customer/{slug}/team/actions/{change}":          true,
	"GET /v1/product-control/portal-plans.js":                                true,
	"GET /v1/apps/{slug}/product/plan-policy":                                true,
	"POST /v1/apps/{slug}/product/plan-policy/preview":                       true,
	"PUT /v1/apps/{slug}/product/plan-policy":                                true,
	"GET /v1/product-control/customer/{slug}/plans":                          true,
	"POST /v1/product-control/customer/{slug}/plans/preview":                 true,
	"POST /v1/product-control/customer/{slug}/plans/confirm":                 true,
	"GET /v1/product-control/customer/{slug}/plans/changes":                  true,
	"GET /v1/product-control/customer/{slug}/plans/changes/{change}":         true,
	"GET /v1/apps/{slug}/product/access":                                     true,
	"POST /v1/apps/{slug}/product/access/preview":                            true,
	"PUT /v1/apps/{slug}/product/access":                                     true,
	"GET /v1/apps/{slug}/product/doctor":                                     true,
	"GET /v1/apps/{slug}/product/billing/review":                             true,
	"GET /v1/platform-tenant-self/product/billing":                           true,
	"GET /v1/product-control/customer/{slug}/billing":                        true,
	"POST /v1/apps/{slug}/product/billing/credits":                           true,
	"POST /v1/apps/{slug}/product/billing/documents/{document}/handoff":      true,
	"POST /v1/apps/{slug}/product/billing/receipts/{operation}/waive":        true,
	"POST /v1/apps/{slug}/product/billing/statements/finalize":               true,
	"GET /v1/apps/{slug}/product/billing/documents/{document}/invoice":       true,
	"GET /v1/apps/{slug}/product/billing/documents/{document}/credit-note":   true,
	"GET /v1/apps/{slug}/product/billing/overdue-policy":                     true,
	"PUT /v1/apps/{slug}/product/billing/overdue-policy":                     true,
	"DELETE /v1/apps/{slug}/product/billing/overdue-policy":                  true,
	"GET /v1/apps/{slug}/product/billing/overdue-holds":                      true,
	"GET /v1/product-control/customer/{slug}/billing-details":                true,
	"PUT /v1/product-control/customer/{slug}/billing-details":                true,
	"GET /v1/product-control/customer/{slug}/offer":                          true,
	"POST /v1/product-control/customer/{slug}/signup":                        true,
	"GET /v1/product-control/customer/{slug}/payment-method":                 true,
	"POST /v1/product-control/customer/{slug}/payment-method/checkout":       true,
	"POST /v1/product-control/customer/{slug}/payment-method/complete":       true,
	"GET /v1/product-control/portal-signup.js":                               true,
	"POST /v1/apps/{slug}/product/billing/documents/{document}/invoice":      true,
	"POST /v1/apps/{slug}/product/billing/documents/{document}/credit-note":  true,
	// ADR-20261209093623: Customer 360 is internal until it joins preview;
	// absent from the public SDK contract like the ADR-1712 overview.
	"GET /v1/account/customers":                                     true,
	"GET /v1/account/customers/{id}":                                true,
	"GET /v1/apps/{slug}/auth-customers":                            true,
	"PUT /v1/apps/{slug}/auth-customers":                            true,
	"DELETE /v1/apps/{slug}/auth-customers":                         true,
	"GET /v1/apps/{slug}/issues/{issue_id}/customers":               true,
	"POST /v1/apps/{slug}/issues/{issue_id}/customers":              true,
	"DELETE /v1/apps/{slug}/issues/{issue_id}/customers/{customer}": true,
	// ADR-1701: internal Product Control pilot; absent from the public SDK contract.
	"POST /v1/platform-tenant-self/product/start":                                  true,
	"GET /v1/apps/{slug}/product":                                                  true,
	"PUT /v1/apps/{slug}/product":                                                  true,
	"GET /v1/apps/{slug}/product/customers":                                        true,
	"GET /v1/apps/{slug}/product/customers/activity":                               true,
	"GET /v1/apps/{slug}/product/customers/overview":                               true,
	"PUT /v1/apps/{slug}/product/customers/{tenant}":                               true,
	"GET /v1/apps/{slug}/product/usage":                                            true,
	"GET /v1/apps/{slug}/product/operations/{operation}/explain":                   true,
	"GET /v1/platform-tenant-self/product":                                         true,
	"GET /v1/product-control/portal":                                               true,
	"GET /v1/product-control/portal.js":                                            true,
	"GET /v1/product-control/portal.css":                                           true,
	"GET /v1/consumer-signup/{slug}/page":                                          true, // hosted HTML sign-up page over the public sign-up API (ADR-20261021143000)
	"GET /v1/consumer-signup/{slug}/signup.js":                                     true,
	"GET /v1/consumer-signup/{slug}/signup.css":                                    true,
	"GET /v1/consumer-signup/{slug}/upgrade":                                       true, // hosted HTML upgrade page over the documented upgrade API (ADR-20261124094745)
	"GET /v1/consumer-signup/{slug}/upgrade.js":                                    true,
	"GET /v1/consumer-signup/{slug}/listing/page":                                  true, // hosted HTML MCP listing page over the documented listing API (ADR-20261126175800)
	"GET /v1/consumer-signup/{slug}/listing.js":                                    true,
	"GET /v1/consumer-signup/{slug}/listing.css":                                   true,
	"GET /v1/platform-tenant-upgrade":                                              true, // hosted HTML tenant plan page over the documented page API (ADR-20261219084814)
	"GET /v1/platform-tenant-upgrade.js":                                           true,
	"GET /v1/platform-tenant-upgrade.css":                                          true,
	"GET /v1/consumer-email/{slug}/unsubscribe":                                    true,
	"POST /v1/consumer-email/{slug}/unsubscribe":                                   true,
	"GET /v1/customer-outreach/stop":                                               true, // hosted HTML stop page (ADR-20261224150000)
	"POST /v1/customer-outreach/stop":                                              true,
	"GET /v1/consumer-signup/{slug}/credentials":                                   true, // hosted HTML credentials page over the documented credential API (ADR-20261206150000)
	"GET /v1/consumer-signup/{slug}/credentials.js":                                true,
	"GET /v1/consumer-signup/{slug}/join":                                          true, // hosted HTML join page over the documented join API (ADR-20261209184216)
	"GET /v1/consumer-signup/{slug}/join.js":                                       true,
	"GET /v1/consumer-signup/{slug}/team":                                          true, // hosted HTML team page; its JSON mirrors the documented consumer team API with the page's signed link (ADR-20261209184216)
	"GET /v1/consumer-signup/{slug}/team.js":                                       true,
	"GET /v1/consumer-signup/{slug}/team/state":                                    true,
	"GET /v1/consumer-signup/{slug}/team/usage":                                    true,
	"POST /v1/consumer-signup/{slug}/team/members":                                 true,
	"PATCH /v1/consumer-signup/{slug}/team/members/{member_id}":                    true,
	"DELETE /v1/consumer-signup/{slug}/team/members/{member_id}":                   true,
	"POST /v1/consumer-signup/{slug}/team/transfer":                                true,
	"POST /v1/platform-tenant-self/product/submissions/lookup":                     true,
	"POST /v1/product-control/customer/{slug}/session":                             true,
	"GET /v1/product-control/customer/{slug}/account-recovery":                     true,
	"POST /v1/product-control/customer/{slug}/session/refresh":                     true,
	"DELETE /v1/product-control/customer/{slug}/session":                           true,
	"GET /v1/product-control/customer/{slug}/workspaces":                           true,
	"GET /v1/product-control/customer/{slug}/guidance":                             true,
	"GET /v1/product-control/customer/{slug}/product":                              true,
	"POST /v1/product-control/customer/{slug}/start":                               true,
	"POST /v1/product-control/customer/{slug}/submissions/lookup":                  true,
	"GET /v1/product-control/customer/{slug}/operations/{id}":                      true,
	"GET /v1/product-control/customer/{slug}/operations/{id}/events":               true,
	"POST /v1/product-control/customer/{slug}/operations/{id}/cancel":              true,
	"GET /v1/product-control/customer/{slug}/operations/{id}/artifacts/{artifact}": true,
	"GET /v1/product-control/portal-core.js":                                       true,

	"GET /v1/dev/bridges/{id}/connect":                                true, // ADR-378 scoped WebSocket transport, described in docs/dev-bridge.md
	"GET /v1/dev/bridges/{id}/status":                                 true, // attachment-authenticated CLI readiness protocol
	"GET /v1/account/dpa":                                             true, // public markdown (no auth)
	"POST /dashboard/apps/{slug}/issues/{issue_id}/tracker-sync":      true, // ADR-1474: authenticated HTML review/recovery form with named CSRF.
	"POST /dashboard/apps/{slug}/issues/{issue_id}/linear-connection": true, // ADR-1474: owner HTML credential form with session MFA and CSRF.
	"POST /hooks/issue-trackers/linear/{app_id}":                      true, // ADR-1476: raw-body HMAC provider protocol, outside the Bearer-auth DTO/SDK surface.
	"GET /dashboard/apps/{slug}/issues/lifecycle-alerts":              true, // ADR-1499: authenticated HTML policy editor; JSON API remains checked.
	"POST /dashboard/apps/{slug}/issues/lifecycle-alerts":             true, // ADR-1499: session/MFA/CSRF HTML adapter for public update/preview APIs.
	"GET /dashboard/apps/{slug}/issues/compound-alerts":               true, // ADR-1745 authenticated compound alert editor.
	"POST /dashboard/apps/{slug}/issues/compound-alerts":              true, // ADR-1745 session/MFA/CSRF adapter for policy and preview.
	"GET /dashboard/apps/{slug}/issues/slack-routing":                 true, // ADR-1498 owner-only Slack routing editor.
	"GET /oauth/slack/callback":                                       true, // ADR-1497 owner session and one-use state confirmation.
	"GET /oauth/linear/callback":                                      true, // ADR-1478: owner session OAuth callback and HTML team picker with PKCE and one-use state.
	"POST /v1/webhooks/stripe":                                        true, // HMAC-signed webhook
	"POST /v1/webhooks/paddle":                                        true, // HMAC-signed webhook (PR #3 / ADR-025)
	"POST /v1/webhooks/polar":                                         true, // Standard Webhooks-signed webhook
	"POST /v1/webhooks/resend":                                        true, // Svix-signed webhook (issue #246 / ADR-115)
	"GET /v1/compute-nodes":                                           true, // operator-only (ADR-029)
	"GET /v1/compute-nodes/{name}":                                    true, // operator-only node detail
	"POST /v1/compute-nodes":                                          true, // operator-only
	"DELETE /v1/compute-nodes/{name}":                                 true, // operator-only
	"GET /v1/compute-nodes/{name}/heartbeats":                         true, // CP-1: operator-only (heartbeat history; schedd-owned)
	"GET /v1/compute-nodes/events":                                    true, // CP-1: operator-only SSE on compute_node_changed
	"GET /v1/internal/metrics/targets":                                true, // issue #1219 — loopback Prometheus HTTP-SD endpoint
	"GET /v1/internal/metrics/vmmd-targets":                           true, // compute daemon metrics use the active node registry
	"GET /v1/internal/metrics/imaged-targets":                         true, // compute daemon metrics use the active node registry
	"GET /v1/internal/metrics/builderd-targets":                       true, // compute daemon metrics use the active node registry
	"GET /v1/internal/metrics/realtimed-targets":                      true, // compute daemon metrics use the active node registry
	"GET /v1/internal/metrics/promtail-targets":                       true, // issue #274 — loopback Promtail HTTP-SD endpoint

	"POST /v1/webhooks/mcp-readiness/pagerduty/{id}":                         true, // Provider HMAC authentication, not Bearer HTTP.
	"POST /v1/webhooks/mcp-readiness/pagerduty/{id}/{destination}":           true, // Destination-scoped provider HMAC ingress (ADR-20261017191529).
	"POST /dashboard/mcp/apps/{slug}/alerts/{id}/pagerduty-acknowledgements": true, // Named-CSRF browser adapter.

	// ADR-20261016151947 live queries: a preview gated by FAAS_LIVE_QUERIES_ACCOUNTS
	// and answering like unregistered routes outside it, so it stays out of
	// the public OpenAPI spec and generated SDKs until launch. pkg/api keeps
	// its client for the operator CLI. Mirror across this list AND cmd/sdk-coverage/main.go::routeExclude.
	"GET /v1/postgres/databases/{id}/live":         true,
	"POST /v1/postgres/databases/{id}/live":        true,
	"DELETE /v1/postgres/databases/{id}/live":      true,
	"POST /v1/postgres/databases/{id}/live/rotate": true,

	// ADR-20261027090010 agents: the internal agents capability, answering like
	// unregistered routes to every account it is not released to, so it stays
	// out of the public OpenAPI spec and generated SDKs until launch. Mirror
	// across this list AND cmd/sdk-coverage/main.go::routeExclude.
	// ADR-20261224150000: the internal customer-outreach capability.
	"GET /v1/account/customer-outreach":                                true,
	"PUT /v1/account/customer-outreach/triggers/{trigger}":             true,
	"PUT /v1/account/customer-outreach/keys/{app}":                     true,
	"DELETE /v1/account/customer-outreach/keys/{app}":                  true,
	"GET /v1/account/customer-outreach/messages":                       true,
	"GET /v1/account/customer-outreach/messages/{message_id}":          true,
	"POST /v1/account/customer-outreach/messages/{message_id}/approve": true,
	"POST /v1/account/customer-outreach/messages/{message_id}/dismiss": true,
	"PUT /v1/account/platform-tenants/{id}/outreach-stop":              true,
	"DELETE /v1/account/platform-tenants/{id}/outreach-stop":           true,
	// ADR-20261222164500 slice 2: the internal agent-offers capability.
	"GET /v1/agent-offers":                                                  true,
	"GET /v1/agent-offers/{agent}":                                          true,
	"PUT /v1/agent-offers/{agent}":                                          true,
	"DELETE /v1/agent-offers/{agent}":                                       true,
	"GET /v1/account/platform-tenant-plans/{plan_id}/agents":                true,
	"PUT /v1/account/platform-tenant-plans/{plan_id}/agents/{agent}":        true,
	"DELETE /v1/account/platform-tenant-plans/{plan_id}/agents/{agent}":     true,
	"GET /v1/account/platform-tenants/{id}/agent-charges":                   true,
	"POST /v1/account/platform-tenants/{id}/agent-charges/{run_id}/waive":   true,
	"POST /v1/account/platform-tenants/{id}/agent-charges/{run_id}/dispute": true,
	"GET /v1/account/agent-charge-disputes":                                 true,
	"GET /v1/account/platform-tenants/{id}/agent-model-keys":                true,
	"DELETE /v1/account/platform-tenants/{id}/agent-model-keys/{provider}":  true,
	"GET /v1/platform-tenant-self/agent-model-keys":                         true,
	"PUT /v1/platform-tenant-self/agent-model-keys/{provider}":              true,
	"DELETE /v1/platform-tenant-self/agent-model-keys/{provider}":           true,
	"GET /v1/account/agent-customer-settings":                               true,
	"PUT /v1/account/agent-customer-settings":                               true,
	"GET /v1/account/platform-tenants/{id}/agent-settings":                  true,
	"PUT /v1/account/platform-tenants/{id}/agent-settings":                  true,
	"GET /v1/platform-tenant-self/agents":                                   true,
	"GET /v1/platform-tenant-self/agent-usage":                              true,
	"GET /v1/platform-tenant-self/agent-runs":                               true,
	"GET /v1/platform-tenant-self/agent-runs/{id}":                          true,
	"GET /v1/platform-tenant-self/agent-runs/{id}/events":                   true,
	"GET /v1/platform-tenant-self/agent-runs/{id}/outputs":                  true,
	"GET /v1/platform-tenant-self/agent-runs/{id}/outputs/files/{name...}":  true,
	"POST /v1/platform-tenant-self/agents/{agent}/runs":                     true,
	"DELETE /v1/platform-tenant-self/agent-runs/{id}":                       true,
	"GET /v1/platform-tenant-self/agent-runs/{id}/approvals":                true,
	"POST /v1/platform-tenant-self/agent-runs/{id}/approvals/{approval_id}": true,
	// ADR-20261228160000: customer ratings, part of agent-offers.
	"GET /v1/agent-offers/{agent}/ratings":                                   true,
	"PUT /v1/platform-tenant-self/agent-runs/{id}/rating":                    true,
	"DELETE /v1/platform-tenant-self/agent-runs/{id}/rating":                 true,
	"POST /v1/platform-tenant-self/agent-runs/{id}/dispute":                  true,
	"POST /v1/account/platform-tenants/{id}/agents-link":                     true,
	"DELETE /v1/account/platform-tenants/{id}/agents-link":                   true,
	"GET /v1/platform-tenant-self/agent-schedules":                           true,
	"POST /v1/platform-tenant-self/agents/{agent}/schedules":                 true,
	"PUT /v1/platform-tenant-self/agent-schedules/{id}":                      true,
	"DELETE /v1/platform-tenant-self/agent-schedules/{id}":                   true,
	"GET /v1/platform-tenant-self/agent-webhook":                             true,
	"PUT /v1/platform-tenant-self/agent-webhook":                             true,
	"DELETE /v1/platform-tenant-self/agent-webhook":                          true,
	"POST /v1/platform-tenant-self/agents/{agent}/files":                     true,
	"POST /v1/platform-tenant-self/agents/{agent}/conversations":             true,
	"GET /v1/platform-tenant-self/agent-conversations":                       true,
	"GET /v1/platform-tenant-self/agent-conversations/{id}":                  true,
	"DELETE /v1/platform-tenant-self/agent-conversations/{id}":               true,
	"GET /v1/platform-tenant-self/agent-conversations/{id}/messages":         true,
	"POST /v1/platform-tenant-self/agent-conversations/{id}/messages":        true,
	"POST /v1/platform-tenant-self/agent-conversations/{id}/stop":            true,
	"GET /v1/account/platform-tenants/{id}/agent-schedules":                  true,
	"DELETE /v1/account/platform-tenants/{id}/agent-schedules/{schedule_id}": true,
	"GET /v1/account/agent-page":                                             true,
	"PUT /v1/account/agent-page":                                             true,
	"PUT /v1/account/agent-page/logo":                                        true,
	"DELETE /v1/account/agent-page/logo":                                     true,
	"POST /v1/customer-agents/email":                                         true,
	"GET /v1/account/agent-signups":                                          true,
	"GET /v1/account/agent-widget":                                           true,
	"PUT /v1/account/agent-widget":                                           true,
	"DELETE /v1/account/agent-widget":                                        true,
	"GET /v1/customer-agents/widget.js":                                      true,
	"GET /v1/customer-agents/widget":                                         true,
	"GET /v1/customer-agents/widget/public":                                  true,
	"GET /v1/customer-agents/widget/logo":                                    true,
	"POST /v1/customer-agents/widget/signup":                                 true,
	"POST /v1/customer-agents/widget/session":                                true,
	"GET /v1/customer-agents/widget/session":                                 true,
	"DELETE /v1/customer-agents/widget/session":                              true,
	"POST /v1/customer-agents/widget/page-link":                              true,
	"GET /v1/customer-agents/widget/self/{path...}":                          true,
	"POST /v1/customer-agents/widget/self/{path...}":                         true,
	"PUT /v1/customer-agents/widget/self/{path...}":                          true,
	"DELETE /v1/customer-agents/widget/self/{path...}":                       true,
	"PUT /v1/account/platform-tenants/{id}/agent-standing":                   true,
	"GET /v1/customer-agents/public":                                         true,
	"GET /v1/customer-agents/public/logo":                                    true,
	"POST /v1/customer-agents/signup":                                        true,
	"POST /v1/customer-agents/signup/auth":                                   true,
	"POST /v1/customer-agents/signup/link":                                   true,
	"GET /v1/customer-agents":                                                true,
	"GET /v1/customer-agents.js":                                             true,
	"GET /v1/customer-agents.css":                                            true,
	"POST /v1/customer-agents/session":                                       true,
	"GET /v1/customer-agents/session":                                        true,
	"DELETE /v1/customer-agents/session":                                     true,
	"GET /v1/customer-agents/self/{path...}":                                 true,
	"POST /v1/customer-agents/self/{path...}":                                true,
	"PUT /v1/customer-agents/self/{path...}":                                 true,
	"DELETE /v1/customer-agents/self/{path...}":                              true,
	// ADR-20261116163508 customer-granted support access: dark behind the
	// support_grants platform flag, so it stays out of the public OpenAPI spec
	// and generated SDKs until launch. Mirror across this list AND
	// cmd/sdk-coverage/main.go::routeExclude (scripts/ci/speccompliance).
	"GET /v1/orgs/{slug}/support-access":                        true,
	"POST /v1/orgs/{slug}/support-access/grants":                true,
	"POST /v1/orgs/{slug}/support-access/grants/{id}/revoke":    true,
	"POST /v1/orgs/{slug}/support-access/requests/{id}/approve": true,
	"POST /v1/orgs/{slug}/support-access/requests/{id}/decline": true,
	"POST /v1/admin/support-access/requests":                    true, // operator-only
	"GET /v1/admin/support-access/grants":                       true, // operator-only
	"POST /v1/agent-callbacks":                                  true,
	"POST /v1/agent-callbacks/{token}":                          true,
	"POST /v1/agent-callbacks/revocations":                      true,
	"GET /v1/agent-tools/.well-known/rap-toolset":               true,
	"POST /v1/agent-tools/invoke":                               true,
	"POST /v1/agent-tools/close_thread":                         true,
	"POST /v1/agent-tools/run-calls":                            true, // host-to-host: capability gateway
	"POST /v1/agent-tools/run-screenshots":                      true, // host-to-host: capability gateway
	"POST /v1/agent-tools/webhooks/{id}":                        true, // internal signed agent event delivery
	"POST /v1/agent-tools/inbox/resolve":                        true, // authenticated runtime delivery for the internal agents capability
	"POST /v1/agent-tools/webhooks/{id}/signing-key":            true, // internal app setup for the delivery endpoint
	"GET /v1/apps/{slug}/agent-artifacts/{id}":                  true, // private downloads under the internal agents capability
	// ADR-20261209094558 §1, dark behind FAAS_SANDBOX_CHECKPOINTS.
	"POST /v1/sandboxes/{id}/checkpoints":     true,
	"GET /v1/sandbox-checkpoints":             true,
	"GET /v1/sandbox-checkpoints/{id}":        true,
	"DELETE /v1/sandbox-checkpoints/{id}":     true,
	"POST /v1/sandbox-checkpoints/{id}/start": true,
	// ADR-20261228093500: volumes of apps and jobs, off until launch.
	"GET /v1/apps/{slug}/volumes":            true,
	"PUT /v1/apps/{slug}/volumes":            true,
	"POST /v1/apps/{slug}/volumes/refresh":   true,
	"GET /v1/jobs/{name}/volumes":            true,
	"PUT /v1/jobs/{name}/volumes":            true,
	"GET /v1/jobs/{name}/runs/{id}/volumes":  true,
	"POST /v1/sandbox-volumes":               true,
	"GET /v1/sandbox-volumes":                true,
	"GET /v1/sandbox-volumes/{id}":           true,
	"GET /v1/sandbox-volumes/{id}/versions":  true,
	"POST /v1/sandbox-volumes/{id}/versions": true,
	"PATCH /v1/sandbox-volumes/{id}":         true,
	"DELETE /v1/sandbox-volumes/{id}":        true,
	// ADR-20261228053000, dark behind FAAS_SANDBOX_VOLUME_FILES.
	"POST /v1/sandbox-volumes/{id}/rollback":           true,
	"GET /v1/sandbox-volumes/{id}/files:list":          true,
	"GET /v1/sandbox-volumes/{id}/files":               true,
	"PUT /v1/sandbox-volumes/{id}/files":               true,
	"GET /v1/sandbox-volumes/{id}/uploads/{upload_id}": true,
	"DELETE /v1/sandbox-volumes/{id}/files":            true,
	"POST /v1/sandbox-volumes/{id}/files:move":         true,
	"POST /v1/sandbox-volumes/{id}/files:mkdir":        true,
	"GET /v1/sandbox-volumes/{id}/files:diff":          true,
	"GET /v1/sandbox-storage":                          true,
	// ADR-20261218142233, dark behind FAAS_SANDBOX_TOOLS.
	"POST /v1/sandbox-tools":                            true,
	"GET /v1/sandbox-tools":                             true,
	"GET /v1/sandbox-tools-granted":                     true,
	"GET /v1/sandbox-tools/{name}":                      true,
	"DELETE /v1/sandbox-tools/{name}":                   true,
	"GET /v1/sandbox-tools/{name}/versions/{n}":         true,
	"DELETE /v1/sandbox-tools/{name}/versions/{n}":      true,
	"PUT /v1/sandbox-tools/{name}/price":                true,
	"PUT /v1/sandbox-tools/{name}/spend-cap":            true,
	"DELETE /v1/sandbox-tools/{name}/spend-cap":         true,
	"GET /v1/sandbox-tool-statements/billing-policy":    true,
	"PUT /v1/sandbox-tool-statements/billing-policy":    true,
	"DELETE /v1/sandbox-tool-statements/billing-policy": true,
	"POST /v1/sandbox-tools/{name}/calls":               true,
	"GET /v1/sandbox-tools/{name}/calls":                true,
	"GET /v1/sandbox-tools/{name}/calls/{id}":           true,
	"POST /v1/sandbox-tools/{name}/grants":              true,
	"GET /v1/sandbox-tools/{name}/grants":               true,
	"DELETE /v1/sandbox-tools/{name}/grants/{id}":       true,
	"GET /v1/sandbox-tool-statements":                   true,
	"POST /v1/sandbox-tool-statements/finalize":         true,
	"GET /v1/sandbox-tool-statements/{id}":              true,
	"POST /v1/sandbox-tool-statements/{id}/invoice":     true,
	// ADR-20261027090013 §12 amendment 2026-12-17: beta SDK package files.

	// Tenant connections belong to the same internal agents capability
	// (ADR-20261027090017).
	"GET /v1/oauth-clients":              true,
	"POST /v1/oauth-clients":             true,
	"DELETE /v1/oauth-clients/{id}":      true,
	"GET /v1/tenant-connections":         true,
	"POST /v1/tenant-connections":        true,
	"GET /v1/tenant-connections/{id}":    true,
	"DELETE /v1/tenant-connections/{id}": true,

	"GET /v1/sandbox-sdk":                                                 true,
	"GET /v1/sandbox-sdk/{file}":                                          true,
	"GET /v1/sandbox-snapshots":                                           true,
	"GET /v1/sandbox-snapshots/{id}":                                      true,
	"DELETE /v1/sandbox-snapshots/{id}":                                   true,
	"GET /v1/sandbox-templates":                                           true,
	"GET /v1/sandbox-templates/{name}":                                    true,
	"PUT /v1/sandbox-templates/{name}":                                    true,
	"DELETE /v1/sandbox-templates/{name}":                                 true,
	"POST /v1/sandboxes/{id}/file-links":                                  true, // ADR-20261027090013 amendment "file links"
	"GET /v1/sandboxes/{id}/task":                                         true,
	"POST /v1/sandboxes/{id}/actions":                                     true, // ADR-20261128180713, dark behind FAAS_SANDBOX_BROWSER_ACTIONS_API
	"GET /v1/sandboxes/{id}/actions":                                      true,
	"POST /v1/sandboxes/{id}/live":                                        true, // dark behind FAAS_SANDBOX_BROWSER_LIVE
	"GET /v1/browser-profiles":                                            true, // dark behind FAAS_SANDBOX_BROWSER_PROFILES
	"DELETE /v1/browser-profiles/{name}":                                  true,
	"GET /v1/desktop-profiles":                                            true, // dark behind FAAS_SANDBOX_DESKTOP_PROFILES
	"DELETE /v1/desktop-profiles/{name}":                                  true,
	"GET /v1/browser-recordings":                                          true, // dark behind FAAS_SANDBOX_BROWSER_RECORDING
	"GET /v1/sandboxes/{id}/recording":                                    true,
	"GET /v1/sandboxes/{id}/recording/timeline":                           true,
	"GET /v1/sandboxes/{id}/recording/segments/{n}":                       true,
	"GET /v1/sandboxes/{id}/recording/player":                             true,
	"DELETE /v1/sandboxes/{id}/recording":                                 true,
	"GET /v1/sandboxes/{id}/actions/{seq}":                                true,
	"GET /v1/sandboxes/{id}/actions/{seq}/screenshot":                     true,
	"GET /v1/sandboxes/{id}/actions/{seq}/pdf":                            true,
	"POST /v1/browser-recipes":                                            true, // ADR-20261226090000, dark behind FAAS_SANDBOX_BROWSER_RECIPES
	"GET /v1/browser-recipes":                                             true,
	"GET /v1/browser-recipes/{name}":                                      true,
	"DELETE /v1/browser-recipes/{name}":                                   true,
	"POST /v1/browser-run-batches":                                        true, // ADR-20261226110000, dark behind FAAS_SANDBOX_BROWSER_BATCHES
	"GET /v1/browser-run-batches":                                         true,
	"GET /v1/browser-run-batches/{id}":                                    true,
	"POST /v1/browser-run-batches/{id}/cancel":                            true,
	"PUT /v1/browser-run-schedules/{name}":                                true,
	"GET /v1/browser-run-schedules":                                       true,
	"GET /v1/browser-run-schedules/{name}":                                true,
	"DELETE /v1/browser-run-schedules/{name}":                             true,
	"POST /v1/desktop-run-batches":                                        true, // ADR-20261215080439 amendment 10, dark behind FAAS_SANDBOX_DESKTOP_BATCHES
	"GET /v1/desktop-run-batches":                                         true,
	"GET /v1/desktop-run-batches/{id}":                                    true,
	"POST /v1/desktop-run-batches/{id}/cancel":                            true,
	"PUT /v1/desktop-run-schedules/{name}":                                true,
	"GET /v1/desktop-run-schedules":                                       true,
	"GET /v1/desktop-run-schedules/{name}":                                true,
	"DELETE /v1/desktop-run-schedules/{name}":                             true,
	"GET /v1/sandboxes/{id}/runs/{run_id}/files/{name...}":                true,
	"GET /v1/sandboxes/{id}/egress":                                       true,
	"GET /v1/sandboxes/{id}/egress/suggestion":                            true, // ADR-20261228185458, dark behind FAAS_SANDBOX_TRAFFIC_LOG
	"GET /v1/sandboxes/{id}/traffic":                                      true, // ADR-20261228185458, dark behind FAAS_SANDBOX_TRAFFIC_LOG
	"GET /v1/sandboxes/{id}/traffic/refusals":                             true, // ADR-20261228185458, dark behind FAAS_SANDBOX_TRAFFIC_LOG
	"GET /v1/sandboxes/{id}/private-calls":                                true, // ADR-20270101075000, dark behind FAAS_SANDBOX_TRAFFIC_LOG
	"GET /v1/sandboxes/{id}/private-calls/refusals":                       true, // ADR-20270101075000, dark behind FAAS_SANDBOX_TRAFFIC_LOG
	"GET /v1/apps/{slug}/sandbox-calls":                                   true, // ADR-20270101075000, dark behind FAAS_SANDBOX_TRAFFIC_LOG
	"GET /v1/apps/{slug}/sandbox-calls/refusals":                          true, // ADR-20270101075000, dark behind FAAS_SANDBOX_TRAFFIC_LOG
	"PATCH /v1/sandboxes/{id}/network":                                    true, // ADR-20261210094342, dark behind FAAS_SANDBOX_NETWORK_UPDATE
	"GET /v1/sandboxes/{id}/browser/request-rules":                        true, // ADR-20261214102716, dark behind FAAS_SANDBOX_BROWSER_REQUEST_RULES
	"PUT /v1/sandboxes/{id}/browser/request-rules":                        true, // ADR-20261214102716, dark behind FAAS_SANDBOX_BROWSER_REQUEST_RULES
	"GET /v1/sandbox-egress-policy":                                       true,
	"PUT /v1/sandbox-egress-policy":                                       true,
	"GET /v1/sandbox-network-policies":                                    true, // ADR-20261230143000, dark behind FAAS_SANDBOX_NETWORK_POLICIES
	"GET /v1/sandbox-network-policies/{name}":                             true,
	"PUT /v1/sandbox-network-policies/{name}":                             true,
	"DELETE /v1/sandbox-network-policies/{name}":                          true,
	"GET /v1/sandbox-preview-policy":                                      true, // ADR-20261224140700, dark behind FAAS_SANDBOX_PREVIEW_ALLOWLIST
	"PUT /v1/sandbox-preview-policy":                                      true,
	"GET /v1/sandbox-preview-domains":                                     true,
	"POST /v1/sandbox-preview-domains":                                    true,
	"GET /v1/sandbox-preview-domains/{domain}":                            true,
	"POST /v1/sandbox-preview-domains/{domain}/verify":                    true,
	"DELETE /v1/sandbox-preview-domains/{domain}":                         true,
	"GET /v1/sandbox-connectors":                                          true, // ADR-20261226073706, dark behind FAAS_SANDBOX_CONNECTORS
	"POST /v1/sandbox-connectors":                                         true,
	"DELETE /v1/sandbox-connectors/{name}":                                true,
	"GET /v1/sandbox-connectors/connect":                                  true,
	"GET /v1/sandbox-connectors/dial":                                     true,
	"GET /v1/sandbox-egress-proxies":                                      true,
	"POST /v1/sandbox-egress-proxies":                                     true,
	"DELETE /v1/sandbox-egress-proxies/{name}":                            true,
	"GET /v1/sandbox-telemetry":                                           true,
	"POST /v1/sandbox-telemetry":                                          true,
	"PATCH /v1/sandbox-telemetry/{name}":                                  true,
	"DELETE /v1/sandbox-telemetry/{name}":                                 true,
	"GET /v1/sandbox-egress-addresses":                                    true, // ADR-20261220090000, dark behind FAAS_SANDBOX_STATIC_EGRESS
	"GET /v1/sandbox-browser-challenge-channels":                          true,
	"PUT /v1/sandbox-browser-challenge-channels":                          true,
	"GET /v1/orgs/{organization}/browser-profiles":                        true,
	"POST /v1/orgs/{organization}/browser-profiles":                       true,
	"DELETE /v1/orgs/{organization}/browser-profiles/{name}":              true,
	"POST /v1/agents/{agent}/adoption":                                    true,
	"GET /v1/agent-tests/{deployment}":                                    true,
	"POST /v1/agents/{agent}/dev-runs":                                    true,
	"PUT /v1/agents/{agent}/dev-sources/{sha256}":                         true,
	"GET /v1/agent-missions":                                              true, // ADR-20261218143724 slice 1b, dark behind agent_missions
	"GET /v1/agent-missions/{id}":                                         true, // ADR-20261218143724 slice 1b, dark behind agent_missions
	"GET /v1/agent-missions/{id}/events":                                  true, // ADR-20261218143724 slice 1b, dark behind agent_missions
	"POST /v1/agent-missions/{id}/cancel":                                 true, // ADR-20261218143724 slice 1b, dark behind agent_missions
	"POST /v1/agent-missions/{id}/budget":                                 true, // ADR-20261218143724 slice 1c, dark behind agent_missions
	"GET /v1/agent-missions/{id}/posts":                                   true, // ADR-20261218143724 slice 4, dark behind agent_missions
	"POST /v1/agent-missions":                                             true, // ADR-20261225073835 slice 1, dark behind agent_mission_tasks
	"POST /v1/agent-missions/{id}/finish":                                 true, // ADR-20261225073835 slice 1, dark behind agent_mission_tasks
	"GET /v1/agent-missions/{id}/participants":                            true, // ADR-20261225073835 slice 1, dark behind agent_mission_tasks
	"POST /v1/agent-missions/{id}/participants":                           true, // ADR-20261225073835 slice 1, dark behind agent_mission_tasks
	"DELETE /v1/agent-missions/{id}/participants/{name}":                  true, // ADR-20261225073835 slice 1, dark behind agent_mission_tasks
	"GET /v1/agent-missions/{id}/tasks":                                   true, // ADR-20261225073835 slice 1, dark behind agent_mission_tasks
	"POST /v1/agent-missions/{id}/tasks":                                  true, // ADR-20261225073835 slice 1, dark behind agent_mission_tasks
	"GET /v1/agent-missions/{id}/tasks/{number}":                          true, // ADR-20261225073835 slice 1, dark behind agent_mission_tasks
	"GET /v1/agent-missions/{id}/tasks/{number}/messages":                 true, // ADR-20261225073835 slice 1, dark behind agent_mission_tasks
	"DELETE /v1/agent-missions/{id}/tasks/{number}/messages/{seq}":        true, // ADR-20261225073835 slice 1, dark behind agent_mission_tasks
	"POST /v1/agent-missions/{id}/claims":                                 true, // ADR-20261225073835 slice 1, dark behind agent_mission_tasks
	"POST /v1/agent-missions/{id}/tasks/{number}/{action}":                true, // ADR-20261225073835 slice 1, dark behind agent_mission_tasks
	"PUT /v1/agent-missions/{id}/tasks/{number}/files/{name}":             true, // ADR-20261225073835 slice 4, dark behind agent_mission_tasks
	"GET /v1/agent-missions/{id}/tasks/{number}/files/{name}":             true, // ADR-20261225073835 slice 4, dark behind agent_mission_tasks
	"DELETE /v1/agent-missions/{id}/tasks/{number}/files/{name}":          true, // ADR-20261225073835 slice 4, dark behind agent_mission_tasks
	"GET /v1/agent-missions/{id}/feed":                                    true, // ADR-20261225073835 slice 1, dark behind agent_mission_tasks
	"POST /v1/web-agents":                                                 true, // ADR-20261223163000 slice 11, internal capability web-agents
	"GET /v1/runtime/web-agent":                                           true, // ADR-20261223163000 slice 11, internal capability web-agents
	"GET /v1/apps/{slug}/web-agent":                                       true, // ADR-20261223163000 slice 11, internal capability web-agents
	"PATCH /v1/apps/{slug}/web-agent":                                     true, // ADR-20261223163000 slice 11, internal capability web-agents
	"GET /v1/apps/{slug}/web-agent/versions":                              true, // ADR-20261223163000 slice 11, internal capability web-agents
	"POST /v1/apps/{slug}/web-agent/versions/{revision}/restore":          true, // ADR-20261223163000 slice 11, internal capability web-agents
	"POST /v1/apps/{slug}/web-agent/site":                                 true, // ADR-20261223163000 slice 11, internal capability web-agents
	"DELETE /v1/apps/{slug}/web-agent/site":                               true, // ADR-20261223163000 slice 11, internal capability web-agents
	"GET /v1/apps/{slug}/web-agent/site/pages":                            true, // ADR-20261223163000 slice 11, internal capability web-agents
	"POST /v1/apps/{slug}/web-agent/update":                               true, // ADR-20261223163000 slice 11, internal capability web-agents
	"GET /v1/apps/{slug}/web-agent/tests":                                 true, // ADR-20261223163000 slice 12, internal capability web-agents
	"PUT /v1/apps/{slug}/web-agent/tests":                                 true, // ADR-20261223163000 slice 12, internal capability web-agents
	"GET /v1/apps/{slug}/web-agent/test-runs":                             true, // ADR-20261223163000 slice 12, internal capability web-agents
	"POST /v1/apps/{slug}/web-agent/test-runs":                            true, // ADR-20261223163000 slice 12, internal capability web-agents
	"GET /v1/apps/{slug}/web-agent/test-runs/{run}":                       true, // ADR-20261223163000 slice 12, internal capability web-agents
	"POST /v1/apps/{slug}/web-agent/key-requests":                         true, // ADR-20261223163000 slice 12, internal capability web-agents
	"POST /v1/runtime/web-agent/test-runs/{run}/start":                    true, // ADR-20261223163000 slice 12, internal capability web-agents
	"GET /v1/runtime/web-agent/test-runs/{run}":                           true, // ADR-20261223163000 slice 12, internal capability web-agents
	"POST /v1/runtime/web-agent/test-runs/{run}/results":                  true, // ADR-20261223163000 slice 12, internal capability web-agents
	"GET /v1/apps/{slug}/agent-teams":                                     true, // ADR-20261229103500, dark behind agent_teams
	"POST /v1/apps/{slug}/agent-teams/{name}/missions":                    true, // ADR-20261229103500, dark behind agent_teams
	"PUT /v1/market/publisher":                                            true, // ADR-20261224104108, internal capability service-marketplace
	"GET /v1/market/publisher":                                            true, // ADR-20261224104108, internal capability service-marketplace
	"GET /v1/market/listings":                                             true, // ADR-20261224104108, internal capability service-marketplace
	"PUT /v1/market/listings/{name}":                                      true, // ADR-20261224104108, internal capability service-marketplace
	"DELETE /v1/market/listings/{name}":                                   true, // ADR-20261224104108, internal capability service-marketplace
	"GET /v1/market/earnings":                                             true, // ADR-20261224104108, internal capability service-marketplace
	"GET /v1/market/profit":                                               true, // ADR-20261224104108, internal capability service-marketplace
	"POST /v1/market/calls/{id}/refund":                                   true, // ADR-20261224104108, internal capability service-marketplace
	"GET /v1/market/services/{publisher}/{name}":                          true, // ADR-20261224104108, internal capability service-marketplace
	"GET /v1/market/services":                                             true, // ADR-20261224104108, internal capability service-marketplace
	"GET /v1/market/listings/{name}/calls":                                true, // ADR-20261224104108, internal capability service-marketplace
	"GET /v1/market/balance":                                              true, // ADR-20261224104108, internal capability service-marketplace
	"GET /v1/orgs/{slug}/market-subscriptions/{id}/calls":                 true, // ADR-20261224104108, internal capability service-marketplace
	"POST /v1/orgs/{slug}/market-subscriptions":                           true, // ADR-20261224104108, internal capability service-marketplace
	"GET /v1/orgs/{slug}/market-subscriptions":                            true, // ADR-20261224104108, internal capability service-marketplace
	"PATCH /v1/orgs/{slug}/market-subscriptions/{id}":                     true, // ADR-20261224104108, internal capability service-marketplace
	"DELETE /v1/orgs/{slug}/market-subscriptions/{id}":                    true, // ADR-20261224104108, internal capability service-marketplace
	"POST /v1/agent-listings":                                             true, // ADR-20261218143724 slice 3a, dark behind agent_cross_account
	"GET /v1/agent-listings":                                              true, // ADR-20261218143724 slice 3a, dark behind agent_cross_account
	"POST /v1/agent-listings/{id}/revoke":                                 true, // ADR-20261218143724 slice 3a, dark behind agent_cross_account
	"GET /v1/agent-listing-offers":                                        true, // ADR-20261218143724 slice 3a, dark behind agent_cross_account
	"POST /v1/agent-listing-offers/{id}/accept":                           true, // ADR-20261218143724 slice 3a, dark behind agent_cross_account
	"POST /v1/agent-listing-offers/{id}/decline":                          true, // ADR-20261218143724 slice 3a, dark behind agent_cross_account
	"POST /v1/orgs/{slug}/agent-allowances":                               true, // ADR-20261218143724 slice 3a, dark behind agent_cross_account
	"GET /v1/orgs/{slug}/agent-allowances":                                true, // ADR-20261218143724 slice 3a, dark behind agent_cross_account
	"POST /v1/orgs/{slug}/agent-allowances/{id}/revoke":                   true, // ADR-20261218143724 slice 3a, dark behind agent_cross_account
	"POST /v1/orgs/{slug}/agent-allowances/{id}/update":                   true, // ADR-20261218143724 slice 3c, dark behind agent_cross_account
	"POST /v1/orgs/{slug}/agent-remotes":                                  true, // ADR-20261218143724 slice 5c, dark behind agent_a2a
	"GET /v1/orgs/{slug}/agent-remotes":                                   true, // ADR-20261218143724 slice 5c, dark behind agent_a2a
	"POST /v1/orgs/{slug}/agent-remotes/{id}/update":                      true, // ADR-20261218143724 slice 5c, dark behind agent_a2a
	"POST /v1/orgs/{slug}/agent-remotes/{id}/revoke":                      true, // ADR-20261218143724 slice 5c, dark behind agent_a2a
	"GET /v1/orgs/{slug}/agent-approvals":                                 true, // ADR-20261218143724 slice 3a, dark behind agent_cross_account
	"POST /v1/orgs/{slug}/agent-approvals/{id}/approve":                   true, // ADR-20261218143724 slice 3a, dark behind agent_cross_account
	"POST /v1/orgs/{slug}/agent-approvals/{id}/deny":                      true, // ADR-20261218143724 slice 3a, dark behind agent_cross_account
	"GET /v1/agent-directory":                                             true, // ADR-20261218143724 slice 2, dark behind agent_directory
	"GET /v1/agent-directory/{app}":                                       true, // ADR-20261218143724 slice 2, dark behind agent_directory
	"GET /v1/agent-runs":                                                  true,
	"GET /v1/agent-runs/{id}":                                             true,
	"DELETE /v1/agent-runs/{id}":                                          true,
	"POST /v1/agent-runs/{id}/winner":                                     true,
	"GET /v1/agent-runs/{id}/approvals":                                   true,
	"POST /v1/agent-runs/{id}/approvals/{approval_id}":                    true,
	"GET /v1/agent-runs/{id}/events":                                      true,
	"GET /v1/agent-runs/{id}/events/{seq}/content":                        true,
	"GET /v1/agent-runs/{id}/outputs":                                     true,
	"GET /v1/agent-runs/{id}/outputs/files/{name...}":                     true,
	"GET /v1/agent-tools/pipelines/{id}/events":                           true, // internal app/workload Agent progress
	"GET /v1/agent-tools/pipelines/{id}":                                  true, // internal app/workload Agent continuation receipt
	"GET /v1/agent-tools/runs/{id}":                                       true,
	"GET /v1/agent-tools/runs/{id}/artifacts/{artifact...}":               true,
	"GET /v1/apps/{slug}/issues/{issue_id}/explanations":                  true,
	"POST /v1/apps/{slug}/issues/{issue_id}/explanations":                 true,
	"GET /v1/apps/{slug}/issues/{issue_id}/explanations/{id}":             true,
	"GET /v1/outbound/ai-routes/{route}/evaluation-schedules":             true, // ADR-20261223220000
	"PUT /v1/outbound/ai-routes/{route}/evaluation-schedules/{target}":    true, // ADR-20261223220000
	"DELETE /v1/outbound/ai-routes/{route}/evaluation-schedules/{target}": true, // ADR-20261223220000
	"GET /v1/sandbox-usage":                                               true, // ADR-20261223210000 §3
	"POST /v1/sandboxes/{id}/ports/{port}/tokens":                         true,
	"GET /v1/agent-tool-calls":                                            true, // ADR-20261227160000
	"GET /v1/agent-runs/{id}/tool-calls":                                  true,
	"POST /v1/agent-runs/{id}/tool-calls/{call_id}":                       true,
	"POST /v1/agents/{agent}/failures/{group}/fixes":                      true,
	"GET /v1/agents/{agent}/fixes":                                        true,
	"GET /v1/agents/{agent}/fixes/{id}":                                   true,
	"POST /v1/agents/{agent}/fixes/{id}/apply":                            true,
	"GET /v1/agents/{agent}/failures/{group}/explanations":                true,
	"POST /v1/agents/{agent}/failures/{group}/explanations":               true,
	"POST /v1/agents/{agent}/conversations":                               true,
	"GET /v1/agent-conversations":                                         true,
	"GET /v1/agent-conversations/{id}":                                    true,
	"DELETE /v1/agent-conversations/{id}":                                 true,
	"GET /v1/agent-conversations/{id}/messages":                           true,
	"POST /v1/agent-conversations/{id}/messages":                          true,
	"GET /v1/agent-conversations/{id}/stream":                             true,
	"POST /v1/agent-conversations/{id}/stop":                              true,
	"POST /v1/agent-conversations/{id}/tokens":                            true,
	"DELETE /v1/agent-conversations/{id}/tokens":                          true,
	"GET /v1/agent-chat":                                                  true,
	"GET /v1/agent-chat/messages":                                         true,
	"POST /v1/agent-chat/messages":                                        true,
	"PATCH /v1/agent-conversations/{id}":                                  true,
	"POST /v1/agent-conversations/{id}/files":                             true,
	"GET /v1/agent-conversations/{id}/messages/{seq}/files/{name...}":     true,
	"POST /v1/agent-chat/files":                                           true,
	"GET /v1/agent-chat/messages/{seq}/files/{name...}":                   true,
	"OPTIONS /v1/agent-chat/files":                                        true,
	"OPTIONS /v1/agent-chat/messages/{seq}/files/{name...}":               true,
	"GET /v1/agent-chat/stream":                                           true,
	"POST /v1/agent-chat/stop":                                            true,
	"OPTIONS /v1/agent-chat":                                              true,
	"OPTIONS /v1/agent-chat/messages":                                     true,
	"OPTIONS /v1/agent-chat/stream":                                       true,
	"OPTIONS /v1/agent-chat/stop":                                         true,
	"GET /v1/agent-runs/{id}/scores":                                      true,
	"PUT /v1/agent-runs/{id}/scores/{name}":                               true,
	"DELETE /v1/agent-runs/{id}/scores/{name}":                            true,
	"POST /v1/agent-runs/{id}/score-tokens":                               true,
	"DELETE /v1/agent-runs/{id}/score-tokens":                             true,
	"GET /v1/agent-score":                                                 true,
	"PUT /v1/agent-score":                                                 true,
	"OPTIONS /v1/agent-score":                                             true,
	"POST /v1/agent-traces/v1/traces":                                     true,
	"GET /v1/agent-traces":                                                true,
	"GET /v1/agent-traces/{trace}":                                        true,
	"GET /v1/agent-traces/{trace}/spans/{span}/content":                   true,
	"DELETE /v1/agent-traces/{trace}":                                     true,
	"GET /v1/agent-trace-stats":                                           true,
	"GET /v1/agent-trace-settings":                                        true,
	"PATCH /v1/agent-trace-settings":                                      true,
	"GET /v1/agent-telemetry":                                             true,
	"POST /v1/agent-telemetry":                                            true,
	"PATCH /v1/agent-telemetry/{name}":                                    true,
	"DELETE /v1/agent-telemetry/{name}":                                   true,
	"GET /v1/agents/{agent}/scoring":                                      true,
	"GET /v1/agents/{agent}/rollout":                                      true,
	"POST /v1/agents/{agent}/rollout":                                     true,
	"GET /v1/agent-runs/{id}/inputs":                                      true,
	// ADR-20261218233807: agent context packages, internal capability agent-contexts.
	"POST /v1/agent-contexts":                                                  true,
	"GET /v1/agent-contexts":                                                   true,
	"GET /v1/agent-contexts/{name}":                                            true,
	"PATCH /v1/agent-contexts/{name}":                                          true,
	"DELETE /v1/agent-contexts/{name}":                                         true,
	"POST /v1/agent-contexts/{name}/builds":                                    true,
	"GET /v1/agent-contexts/{name}/builds":                                     true,
	"GET /v1/agent-contexts/{name}/versions":                                   true,
	"GET /v1/agent-context-packages":                                           true,
	"GET /v1/agent-context-packages/{name}":                                    true,
	"DELETE /v1/agent-context-packages/{name}":                                 true,
	"POST /v1/agent-context-packages/{name}/versions":                          true,
	"GET /v1/agent-context-packages/{name}/versions":                           true,
	"GET /v1/agent-context-packages/{name}/versions/{version}":                 true,
	"PUT /v1/agent-context-packages/{name}/live":                               true,
	"POST /v1/agent-context-packages/{name}/rollback":                          true,
	"GET /v1/agent-context-packages/{name}/usage":                              true,
	"GET /v1/agent-context-packages/{name}/diff":                               true,
	"POST /v1/agent-context-packages/{name}/versions/{version}/resolve":        true,
	"GET /v1/agent-context-packages/{name}/versions/{version}/index":           true,
	"GET /v1/agent-context-packages/{name}/versions/{version}/files/{path...}": true,
	"POST /v1/agent-context-packages/{name}/versions/{version}/search":         true,
	"GET /v1/agent-context-resolutions/{id}":                                   true,
	"GET /v1/agent-context-resolutions/{id}/index":                             true,
	"GET /v1/agent-context-resolutions/{id}/files/{path...}":                   true,
	"POST /v1/agent-context-resolutions/{id}/search":                           true,
	"GET /v1/agent-context-runs":                                               true,
	"GET /v1/agent-context-runs/{key}":                                         true,
	"GET /v1/agent-context-runs/{key}/turns/{n}":                               true,
	"GET /v1/agent-context-runs/{key}/diff":                                    true,
	"POST /v1/agent-context-runs/{key}/outcome":                                true,
	"PUT /v1/agent-context-agent-bindings/{agent}":                             true,
	"DELETE /v1/agent-context-agent-bindings/{agent}":                          true,
	"GET /v1/agent-context-bindings":                                           true,
	"PUT /v1/agent-context-bindings/{slug}/{integration}":                      true,
	"DELETE /v1/agent-context-bindings/{slug}/{integration}":                   true,
	"POST /v1/agent-context-runs/{key}/needs":                                  true,
	"GET /v1/agent-context-needs":                                              true,
	"POST /v1/agent-context-needs/answer":                                      true,
	"POST /v1/agent-context-needs/dismiss":                                     true,
	"POST /v1/agent-context-packages/{name}/proposals":                         true,
	"GET /v1/agent-context-packages/{name}/proposals":                          true,
	"GET /v1/agent-context-packages/{name}/proposals/{id}":                     true,
	"POST /v1/agent-context-packages/{name}/proposals/{id}/promote":            true,
	"POST /v1/agent-context-packages/{name}/proposals/{id}/discard":            true,
	"POST /v1/agent-context-packages/{name}/proposals/{id}/pull-request":       true,
	"POST /v1/agent-context-packages/{name}/proposals/{id}/redraft":            true,
	"POST /v1/agent-context-packages/{name}/suggestions":                       true,
	"GET /v1/agent-context-packages/{name}/suggestions/{id}":                   true,
	"POST /v1/agent-context-packages/{name}/evaluations":                       true,
	"GET /v1/agent-context-packages/{name}/evaluations":                        true,
	"GET /v1/agent-context-packages/{name}/evaluations/{id}":                   true,
	"PUT /v1/agent-context-packages/{name}/git":                                true,
	"PUT /v1/agent-context-packages/{name}/semantic-search":                    true,
	"GET /v1/agent-context-packages/{name}/git":                                true,
	"GET /v1/agent-context-packages/{name}/semantic-search":                    true,
	"DELETE /v1/agent-context-packages/{name}/git":                             true,
	"DELETE /v1/agent-context-packages/{name}/semantic-search":                 true,
	"POST /v1/agent-context-packages/{name}/git/sync":                          true,
	"PUT /v1/agent-context-packages/{name}/git/checks":                         true,
	"GET /v1/agent-context-packages/{name}/git/checks":                         true,
	"DELETE /v1/agent-context-packages/{name}/git/checks":                      true,
	"GET /v1/agent-context-packages/{name}/git/checks/{id}":                    true,
	"PUT /v1/agent-context-packages/{name}/canary":                             true,
	"GET /v1/agent-context-packages/{name}/canary":                             true,
	"DELETE /v1/agent-context-packages/{name}/canary":                          true,
	"POST /v1/agent-context-packages/{name}/suites":                            true,
	"GET /v1/agent-context-packages/{name}/suites":                             true,
	"GET /v1/agent-context-packages/{name}/suites/{id}":                        true,
	"DELETE /v1/agent-context-packages/{name}/suites/{id}":                     true,

	"POST /v1/apps/{slug}/operation-schedules/{id}/cancel":                   true, // ADR-20261018161833 Operation schedules; gated by FAAS_OPERATION_SCHEDULES_ACCOUNTS until prod-tested
	"POST /v1/platform-tenant-self/customer-operation-schedules":             true, // ADR-20261018161833 Operation schedules; gated by FAAS_OPERATION_SCHEDULES_ACCOUNTS until prod-tested
	"POST /v1/platform-tenant-self/customer-operation-schedules/{id}/cancel": true, // ADR-20261018161833 Operation schedules; gated by FAAS_OPERATION_SCHEDULES_ACCOUNTS until prod-tested
	"POST /v1/platform-tenant-self/customer-operation-schedules/{id}/pause":  true, // ADR-20261018161833 Operation schedules; gated by FAAS_OPERATION_SCHEDULES_ACCOUNTS until prod-tested
	"POST /v1/platform-tenant-self/customer-operation-schedules/{id}/resume": true, // ADR-20261018161833 Operation schedules; gated by FAAS_OPERATION_SCHEDULES_ACCOUNTS until prod-tested
	"POST /v1/runtime/operations/{id}/children":                              true, // ADR-20261018183000 child Operations; gated by FAAS_OPERATION_CHILDREN_ACCOUNTS until prod-tested
	// Issue #777 / ADR-091: operator observability backend.
	// Mirror the operator-only exclusion across both this list
	// AND cmd/sdk-coverage/main.go::routeExclude. The two lists
	// must move together; the SDK does not model operator-only
	// surfaces, and the public OpenAPI spec does not document
	// them.
	"GET /v1/admin/obs/overview":                     true, // ADR-091 — operator-only
	"GET /v1/admin/obs/capacity":                     true, // operator-only capacity projection
	"GET /v1/admin/obs/tenants":                      true, // ADR-091 — operator-only
	"GET /v1/admin/obs/tenants/{id}/360":             true, // operator-only tenant 360 projection
	"GET /v1/admin/obs/lookup":                       true, // operator-only identifier lookup (ADR-20261112170000)
	"GET /v1/admin/obs/attention":                    true, // operator-only customer attention signals (ADR-20261113123000)
	"GET /v1/admin/obs/attention/summary":            true, // operator console signal actions (ADR-20261115175927)
	"GET /v1/admin/obs/attention/{id}/contact-draft": true,
	"POST /v1/admin/obs/attention/{id}/dismiss":      true,
	"POST /v1/admin/obs/attention/{id}/contact":      true,
	"GET /v1/admin/obs/tenants/{id}/health":          true,
	"GET /v1/admin/obs/instances":                    true, // operator fleet instance list (ADR-20261121161842)
	"GET /v1/admin/obs/instances/{id}":               true,
	"GET /v1/admin/obs/wake-latency":                 true, // operator wake-latency report (ADR-20261121200409)
	"GET /v1/admin/obs/snapshot-health":              true, // operator snapshot health report (ADR-20261122135018)
	"GET /v1/admin/obs/build-queue":                  true, // operator build queue report (ADR-20261123163340)
	"GET /v1/admin/obs/memory-pressure":              true, // operator memory pressure report (ADR-20261123190507)
	"GET /v1/admin/obs/gateway-traffic":              true, // operator gateway traffic report (ADR-20261124093000)
	"GET /v1/admin/obs/disk-pressure":                true, // operator disk pressure report (ADR-20261124150000)
	"GET /v1/admin/obs/control-plane":                true, // operator control-plane health report (ADR-20261126120000)
	"GET /v1/admin/obs/egress":                       true, // operator egress denials and abuse report (ADR-20261127100000)
	"GET /v1/admin/obs/waf-emergency":                true, // operator WAF emergency rule report (ADR-20261202210153 amendment 2)
	"GET /v1/admin/obs/tenants/{id}":                 true, // ADR-091 — operator-only
	"GET /v1/admin/obs/tenants/{id}/activity":        true, // operator-only tenant activity drill-down
	"GET /v1/admin/obs/apps/{id}":                    true, // operator-only app workload drill-down
	"GET /v1/admin/obs/nodes":                        true, // ADR-091 — operator-only
	"GET /v1/admin/obs/nodes/{name}/detail":          true, // operator-only node workload drill-down
	"GET /v1/admin/obs/nodes/{name}/heartbeats":      true, // ADR-091 — operator-only
	"GET /v1/admin/obs/nodes/events":                 true, // ADR-091 — operator-only SSE (PR #3; successor to /v1/compute-nodes/events)
	"GET /v1/admin/obs/nodes/wake-latency":           true, // ADR-092 — operator-only per-node wake-latency quantiles (PR #4)
	"GET /v1/admin/obs/anomalies":                    true, // ADR-091 — operator-only (PR #2)
	"GET /v1/admin/obs/audit-log/search":             true, // ADR-091 — operator-only (PR #3)
	"GET /v1/admin/obs/events":                       true, // ADR-091 — operator-only (PR #3)
	"GET /v1/admin/obs/traces/{trace_id}":            true, // operator-only exact trace correlation
	"GET /v1/admin/obs/rate-limits":                  true, // ADR-091 — operator-only (PR #2)
	"GET /v1/admin/obs/builder-heartbeats":           true, // ADR-091 — operator-only (operator-side mega-PR Commit 7 / P5)
	"GET /v1/admin/obs/health":                       true, // Obs-Meta + Trace-IDs Mega-PR / C7 — operator-only meta-obs health snapshot
	"GET /v1/admin/obs/incidents":                    true, // operator-only bounded incident correlation inbox

	"GET /v1/admin/obs/incidents/{kind}/{id}/evidence":               true,
	"GET /v1/admin/obs/incidents/platform_alert/recurrence":          true, // private retained-episode recurrence diagnostics
	"GET /v1/admin/obs/incidents/platform_alert/response-times":      true, // private retained-episode response analytics
	"GET /v1/admin/obs/wakes/{wake_id}":                              true, // private one-wake event timeline (gregalectl obs wake)
	"GET /v1/admin/obs/notification-health":                          true, // private notification pipeline health
	"GET /v1/admin/obs/serving-health":                               true, // private serving-probe coverage evidence
	"GET /v1/admin/obs/collection-history":                           true, // private prospective collection evidence
	"GET /v1/admin/obs/rule-health":                                  true, // private current alert-rule diagnostics
	"GET /v1/admin/obs/rule-coverage":                                true, // private explicitly selected rule coverage
	"GET /v1/admin/obs/recording-coverage":                           true, // private explicitly selected recording coverage
	"GET /v1/admin/obs/input-health":                                 true, // private explicitly selected telemetry inputs
	"GET /v1/admin/obs/incidents/platform_alert/summary":             true, // private retained-alert workload summary
	"GET /v1/admin/obs/incidents/platform_alert/{id}/triage-history": true, // private sanitized operator triage receipts
	"GET /v1/admin/obs/incidents/{kind}/{id}/context":                true, // private operator incident context
	"POST /v1/admin/obs/incidents/platform_alert/{id}/triage":        true, // operator cookie session + recent MFA; outside tenant SDK // operator-only bounded incident evidence

	// Operator-side observability mega-PR (PR #1099) P2 recovery
	// primitives. Mirror the cmd/sdk-coverage/main.go::routeExclude
	// entries for these same routes — both lists must move
	// together (operator-only surface, admin scope +
	// FAAS_ADMIN_EMAILS allowlist).
	"POST /v1/admin/instances/{id}/force-park":                      true, // PR #1099 P2a
	"POST /v1/admin/apps/{slug}/force-cold-boot":                    true, // PR #1099 P2b
	"POST /v1/admin/instances/{id}/force-restart":                   true, // PR #1105 P2d
	"POST /v1/admin/builds/sweep-stuck":                             true, // PR #1099 P2c
	"GET /v1/admin/ops/jobs/runs":                                   true, // operator-only active job-run projection
	"GET /v1/admin/ops/data-repairs":                                true, // operator-only repair health projection
	"GET /v1/admin/ops/jobs/runs/{id}":                              true, // operator-only job-run inspection
	"POST /v1/admin/ops/jobs/runs/{id}/cancel":                      true, // operator-only job-run cancellation
	"GET /v1/admin/ops/deployments":                                 true, // operator-only deployment incident projection
	"GET /v1/admin/ops/deployments/{id}":                            true, // operator-only deployment inspection
	"POST /v1/admin/ops/deployments/{id}/cancel":                    true, // operator-only deployment cancellation
	"POST /v1/admin/ops/deployments/{id}/retry":                     true, // operator-only deployment retry
	"GET /v1/admin/ops/github/recovery":                             true, // operator-only githubd queue projection
	"POST /v1/admin/ops/github/deliveries/{id}/retry":               true, // operator-only githubd delivery recovery
	"POST /v1/admin/ops/github/check-updates/{id}/retry":            true, // operator-only githubd Check Run recovery
	"POST /v1/admin/ops/accounts/{id}/suspend":                      true, // operator-only tenant lifecycle control
	"POST /v1/admin/ops/accounts/{id}/restore":                      true, // operator-only tenant lifecycle control
	"POST /v1/admin/ops/accounts/{id}/revoke-sessions":              true, // operator-only tenant security control
	"POST /v1/admin/ops/accounts/{id}/reset-mfa":                    true, // operator-only account recovery (ADR-20261108160000)
	"POST /v1/admin/ops/accounts/{id}/revert-email":                 true, // operator-only account recovery (ADR-20261110100000)
	"POST /v1/admin/ops/accounts/{id}/make-org-owner":               true, // operator-only org recovery (ADR-20261114170352)
	"POST /v1/admin/ops/accounts/{id}/object-storage-ceiling":       true, // operator-only support grant (ADR-20261101214152)
	"POST /v1/admin/ops/accounts/{id}/market-credit":                true, // operator-only marketplace test money (ADR-20261224104108)
	"POST /v1/admin/ops/market/{publisher}/{name}/{action}":         true, // operator-only marketplace suspension (ADR-20261224104108)
	"POST /v1/admin/ops/accounts/{id}/complimentary":                true, // operator-only complimentary plan (ADR-20261111140000)
	"POST /v1/admin/ops/nodes/{name}/drain":                         true, // operator-only node lifecycle control
	"POST /v1/admin/ops/nodes/{name}/force-drain":                   true, // operator-only destructive node lifecycle control
	"POST /v1/admin/ops/nodes/{name}/activate":                      true, // operator-only node lifecycle control
	"POST /v1/admin/ops/nodes/{name}/retire":                        true, // operator-only terminal node lifecycle control
	"POST /v1/compute-nodes/{name}/drain":                           true, // Workstream B: canonical admin-scoped drain surface (ADR-137)
	"GET /v1/compute-nodes/{name}/drain":                            true, // Workstream B: drain progress endpoint (ADR-137)
	"GET /v1/admin/operator-intents/{id}":                           true, // PR #1099 P2.3
	"GET /v1/events":                                                true, // SSE (cookie+Bearer, not s.auth)
	"GET /login":                                                    true, // dashboard magic-link GET (HTML form, browser-only)
	"POST /logout":                                                  true, // dashboard logout (HTML form, browser-only)
	"GET /auth/verify":                                              true, // magic-link consume (legacy; PR #1 closed; kept for compat)
	"POST /auth/verify":                                             true, // magic-link confirm page for a link reached from another site
	"GET /oauth/callback":                                           true, // GitHub App install callback
	"GET /oauth/code-callback":                                      true, // GitHub App user-to-server OAuth callback (PR-C)
	"POST /v1/gitlab/connect":                                       true, // GitLab.com OAuth session + CSRF form
	"GET /v1/gitlab/callback":                                       true, // GitLab.com OAuth browser callback
	"GET /v1/gitlab/connection":                                     true, // GitLab.com session-only dashboard status
	"DELETE /v1/gitlab/connection":                                  true, // GitLab.com session-only disconnect
	"POST /v1/gitlab/disconnect":                                    true, // GitLab.com session + CSRF form
	"POST /dashboard/install/connect":                               true, // GitHub App "Connect GitHub" button (PR-C)
	"GET /dashboard/agent-mcp":                                      true, // Session-authenticated approval inbox.
	"GET /dashboard/agent-mcp/{id}":                                 true, // Session-authenticated approval review.
	"POST /dashboard/agent-mcp/{id}":                                true, // Fresh session and CSRF-protected decision.
	"GET /dashboard/dev-bridges":                                    true, // ADR-379 HTML session inventory
	"GET /dashboard/service-map":                                    true, // ADR-1131 HTML view of GET /v1/service-map
	"GET /dashboard/dev-bridges/{id}":                               true, // ADR-379 HTML activity projection
	"POST /dashboard/dev-bridges/{id}/revoke":                       true, // ADR-379 cookie + CSRF form
	"GET /dashboard/support-access":                                 true, // ADR-20261116163508 HTML page
	"POST /dashboard/support-access/{org}/grants":                   true, // ADR-20261116163508 cookie + CSRF form
	"POST /dashboard/support-access/{org}/grants/{id}/revoke":       true, // ADR-20261116163508 cookie + CSRF form
	"POST /dashboard/support-access/{org}/requests/{id}/approve":    true, // ADR-20261116163508 cookie + CSRF form
	"POST /dashboard/support-access/{org}/requests/{id}/decline":    true, // ADR-20261116163508 cookie + CSRF form
	"POST /dashboard/apps/new":                                      true, // dashboard-only create + GitHub bind form adapter
	"POST /dashboard/apps/{slug}/github/sync":                       true, // GitHub connection repair form; session-cookie + CSRF-only
	"POST /dashboard/apps/{slug}/github/disconnect":                 true, // GitHub connection disconnect form; session-cookie + CSRF-only
	"POST /dashboard/apps/{slug}/github/activity/retry":             true, // GitHub activity recovery form; session-cookie + CSRF-only
	"POST /dashboard/apps/{slug}/preview/{previewSlug}/destroy":     true, // ADR-20261026090000 previews-page Tear down form; session-cookie + CSRF adapter for POST /v1/preview/{slug}/destroy
	"GET /dashboard/apps/{slug}/data-api":                           true, // ADR-968 session-auth owner HTML workspace
	"GET /dashboard/apps/{slug}/tasks":                              true, // ADR-230 session-auth read-only task history HTML
	"GET /dashboard/data":                                           true, // ADR-1591 session-auth connection onboarding HTML
	"POST /dashboard/data":                                          true, // ADR-1591 account-bound CSRF form adapter
	"GET /dashboard/apps/{slug}/auth":                               true, // ADR-1190 session-auth owner page; the browser calls the Auth app
	"POST /dashboard/apps/{slug}/auth/settings":                     true, // ADR-1190 session + CSRF typed Auth settings form
	"POST /dashboard/apps/{slug}/auth/providers":                    true, // ADR-1190 session + CSRF OAuth provider form
	"POST /dashboard/apps/{slug}/auth/providers/{provider}/disable": true, // ADR-1190 session + CSRF provider removal form
	"POST /dashboard/apps/{slug}/auth/keys":                         true, // ADR-1190 session + CSRF standby signing key
	"POST /dashboard/apps/{slug}/auth/keys/{id}/activate":           true, // ADR-1190 session + CSRF signing key activation
	"POST /dashboard/apps/{slug}/auth/keys/{id}/revoke":             true, // ADR-1190 session + CSRF signing key revocation
	"GET /dashboard/apps/{slug}/data-api/types/{id}":                true, // ADR-968 session-auth type download
	"POST /dashboard/apps/{slug}/data-api/refresh":                  true, // ADR-968 session + CSRF contract refresh adapter
	"POST /dashboard/apps/{slug}/data-api/{operation}":              true, // ADR-968 session + CSRF schema/type task adapter
	"GET /dashboard":                                                true, // HTML dashboard
	"GET /dashboard/":                                               true, // HTML dashboard
	"POST /dashboard/account/delete":                                true, // HTML form
	"POST /dashboard/account/display-name":                          true, // HTML form (ADR-20261107103000)
	"POST /dashboard/account/email":                                 true, // HTML form (ADR-20261107103000)
	"POST /dashboard/account/providers/{provider}/unlink":           true, // HTML form (ADR-20261107103000)
	"POST /dashboard/account/providers/{provider}/link":             true, // HTML form starting an OAuth link (ADR-20261108150000)
	"POST /dashboard/account/trusted-browsers/{id}/forget":          true, // HTML form forgetting a remembered browser (ADR-20261108150000)
	"POST /dashboard/account/trusted-browsers/forget-all":           true, // HTML form forgetting every remembered browser (ADR-20261108150000)
	"POST /dashboard/account/sessions/{id}/revoke":                  true, // HTML form (ADR-20261107103000)
	"POST /dashboard/account/verify-email/resend":                   true, // HTML form (ADR-20261107103000)
	"GET /auth/email-change":                                        true, // email-change confirm page (browser-only)
	"POST /auth/email-change":                                       true, // email-change confirm submit (browser-only)
	"POST /login/magic-link":                                        true, // /login magic-link form (browser-only)
	"POST /dashboard/account/keys/{id}/delete":                      true, // HTML form (issue #248)
	"POST /dashboard/account/plan":                                  true, // HTML form (issue #248)
	"POST /dashboard/account/restore":                               true, // HTML form
	"GET /dashboard/mfa":                                            true, // TOTP challenge page for mfa_pending sessions
	"POST /dashboard/mfa":                                           true, // HTML form, TOTP challenge
	"GET /dashboard/account/export":                                 true, // session-auth twin of /v1/account/export
	"GET /dashboard/account/mfa":                                    true, // ADR-20261103202000: browser-only session form over the documented /v1/account/mfa actions
	"GET /dashboard/invitations/{token}":                            true, // ADR-20261106210000: browser-only review page over the documented invitation peek/accept APIs
	"GET /dashboard/account/dpa":                                    true, // session-auth twin of DPA
	"POST /dashboard/raise-overage-cap":                             true, // HTML form (issue #561)
	"POST /dashboard/upgrade":                                       true, // HTML form (hosted-checkout hand-off)
	"POST /dashboard/apps/{slug}/crons/{id}/fire-now":               true, // HTML form, cron fire-now (issue #791 PR-E / ADR-090)
	"POST /dashboard/apps/{slug}/crons/{id}/policy":                 true, // HTML form, scheduled-work policy editor (ADR-385)
	"POST /dashboard/apps/{slug}/env":                               true, // HTML form, env editor (issue #1397 G2)
	"POST /dashboard/apps/{slug}/env/{key}/delete":                  true, // HTML form, env editor (issue #1397 G2)
	"POST /dashboard/apps/{slug}/secrets":                           true, // HTML form, write-only secrets editor (issue #1397 G2)
	"POST /dashboard/apps/{slug}/secrets/{key}/delete":              true, // HTML form, write-only secrets editor (issue #1397 G2)
	"POST /dashboard/apps/{slug}/secrets/{key}/rotate":              true, // HTML form, write-only secrets editor (issue #1397 G2)
	"POST /dashboard/apps/{slug}/secret-references":                 true, // HTML reference form; JSON API is documented separately
	"POST /dashboard/apps/{slug}/secret-references/{key}/delete":    true, // HTML reference removal; JSON API is documented separately
	"POST /dashboard/apps/{slug}/instances/{action}":                true, // HTML form, app lifecycle controls (issue #1397 G6)
	"POST /dashboard/apps/{slug}/edge-rules":                        true, // HTML form, edge-rule create (issue #1397 G4)
	"POST /dashboard/apps/{slug}/edge-rules/trace":                  true, // HTML form, read-only edge-rule request trace
	"POST /dashboard/apps/{slug}/edge-rules/{id}/toggle":            true, // HTML form, edge-rule enabled toggle (issue #1397 G4)
	"POST /dashboard/apps/{slug}/edge-rules/{id}/mode":              true, // HTML form, edge-rule enforce/log switch (ADR-960)
	"POST /dashboard/apps/{slug}/edge-rules/{id}/delete":            true, // HTML form, edge-rule delete (issue #1397 G4)
	"POST /dashboard/apps/{slug}/edge-rules/{id}/waf-exclusions":    true, // HTML form, WAF review exclude button (ADR-831 amendment 13)
	"POST /dashboard/apps/{slug}/edge-rules/{id}/waf-block":         true, // HTML form, WAF "Switch to block" (ADR-20261020105000 amendment 2)
	"POST /dashboard/apps/{slug}/edge-rules/security-headers":       true, // HTML form, security-headers preset (issue #1397 G4)
	"POST /dashboard/apps/{slug}/edge-rules/recipes":                true, // HTML form, protection recipe (ADR-986)
	"POST /dashboard/apps/{slug}/edge-rules/{id}/edit":              true, // HTML form, edge-rule edit (ADR-091 amendment 2026-10-30)
	"POST /dashboard/apps/{slug}/edge-rules/rollback":               true, // HTML form, rule-set rollback (ADR-091 amendment 2026-10-30)
	"POST /dashboard/apps/{slug}/edge-rule-lists":                   true, // HTML form, rule list create (ADR-091 amendment 2026-10-30)
	"POST /dashboard/apps/{slug}/edge-rule-lists/{name}/update":     true, // HTML form, rule list edit (ADR-091 amendment 2026-10-30)
	"POST /dashboard/apps/{slug}/edge-rule-lists/{name}/delete":     true, // HTML form, rule list delete (ADR-091 amendment 2026-10-30)
	"POST /dashboard/apps/{slug}/edge-protection/attack-mode":       true, // HTML form, attack mode switch (ADR-20261021220456)
	"POST /dashboard/apps/{slug}/queues/dead_letter/{id}/replay":    true, // HTML form, queue DLQ replay (issue #1397 G7)
	"POST /dashboard/jobs/{name}/policy":                            true, // HTML form, scheduled-work policy editor (ADR-385)
	"POST /dashboard/jobs/{name}/runs/{id}/replay-failed":           true, // HTML form, failed job partition replay (ADR-385)
	"POST /dashboard/apps/{slug}/rollback":                          true, // HTML form, app rollback (issue #248)
	"POST /dashboard/apps/{slug}/routes/insights/{id}/fix":          true, // HTML form, route insight fix (ADR-20261020161310); same core as the /v1 fix
	"POST /dashboard/apps/{slug}/deployments/{id}/retry":            true, // HTML form, per-stage retry (ADR-117 §Production-ready follow-on C4); CSRF sealed envelope, no SDK twin
	"POST /dashboard/apps/{slug}/alert-presets/{name}/enable":       true, // ADR-123 — dashboard form post; programatic enable is /v1 with SDK wrapper EnableAlertPreset
	"GET /dashboard/apps/{slug}/changes":                            true, // ADR-751 HTML view of GET /v1/apps/{slug}/changes
	"GET /dashboard/apps/{slug}/release-safety":                     true, // ADR-20261019071733 amd 1 HTML view of the freeze, gate, approval and schedule /v1 reads
	"GET /dashboard/releases/{id}/approval":                         true, // ADR-20261020085706 HTML page over GET/POST /v1/deployments/{id}/approvals
	"GET /dashboard/changes/{id}":                                   true, // ADR-20261205155648 HTML page over the held-change routes of a project environment
	"GET /dashboard/apps/{slug}/log-search":                         true, // ADR-20261018083536 HTML view of GET /v1/apps/{slug}/log-events
	"GET /dashboard/dashboards":                                     true, // ADR-20261022173833 HTML view of GET /v1/dashboards
	"GET /dashboard/dashboards/{id}":                                true, // ADR-20261022173833 HTML view of GET /v1/dashboards/{id}/data
	"GET /dashboard/incidents":                                      true, // ADR-20261022193512 HTML view of GET /v1/incidents
	"GET /dashboard/incidents/{id}":                                 true, // ADR-20261022193512 HTML view of GET /v1/incidents/{id}
	"POST /dashboard/incidents/{id}/acknowledge":                    true, // ADR-20261022193512 CSRF form over POST /v1/incidents/{id}/acknowledge
	"POST /dashboard/incidents/{id}/notes":                          true, // ADR-20261022193512 CSRF form over POST /v1/incidents/{id}/notes
	"GET /dashboard/releases/{id}":                                  true, // ADR-20261022120744 HTML page over GET /v1/deployments/{id}/timeline
	"GET /dashboard/apps/{slug}/custom-metrics":                     true, // ADR-745 HTML view of custom metric history
	"GET /dashboard/apps/{slug}/workflows/stored":                   true, // ADR-1285 HTML authoring console
	"POST /dashboard/apps/{slug}/workflows/stored/{action}":         true, // ADR-1285 app-bound CSRF forms
	// Issue #1233 / ADR-123 PR-C commit 2 — "Send test alert" form
	// (session-cookie dashboard twin of the JSON route). Mirror the
	// cmd/sdk-coverage/main.go::routeExclude entry for the same
	// route — both lists must move together (session-cookie auth
	// surface, no SDK wrapper, no programmatic bearer-key entrypoint).
	"POST /dashboard/apps/{slug}/alert-presets/{name}/test": true,
	// Dashboard debugger replay is a session-cookie form post protected by
	// CSRF. The public SDK exposes the JSON sibling at
	// POST /v1/apps/{slug}/debug/requests/{req_id}/replay instead.
	// Mirror cmd/sdk-coverage/main.go::routeExclude.
	"POST /dashboard/apps/{slug}/debug/requests/{req_id}/replay": true,
	// Unified Failed Events actions are dashboard-only form posts protected
	// by the session cookie and CSRF token. The public SDK does not model
	// browser form surfaces; mirror cmd/sdk-coverage/main.go::routeExclude.
	"POST /dashboard/failed-events/discard-all":          true,
	"POST /dashboard/failed-events/discard-selected":     true,
	"POST /dashboard/failed-events/replay-all":           true,
	"POST /dashboard/failed-events/replay-selected":      true,
	"POST /dashboard/failed-events/{slug}/{id}/discard":  true,
	"POST /dashboard/failed-events/{slug}/{id}/replay":   true,
	"POST /dashboard/failed-events/account/{id}/discard": true,
	"POST /dashboard/failed-events/account/{id}/replay":  true,
	// ADR-124 affected-workloads preview. Dashboard HTML form endpoints
	// parallel to the cron fire-now + retry entries. The /preview POST
	// re-renders the preview; /preview/apply commits. Both share the
	// multipart envelope + CSRF posture of the cron/retry handlers.
	"POST /dashboard/projects/{slug}/preview":                                    true, // ADR-124 HTML form, preview re-render
	"POST /dashboard/projects/{slug}/preview/apply":                              true, // ADR-124 HTML form, apply-with-exclude
	"POST /dashboard/projects/{slug}/update":                                     true, // issue #2201 HTML project recovery form
	"POST /dashboard/projects/{slug}/delete":                                     true, // issue #2201 HTML project deletion form
	"GET /dashboard/projects/{slug}/environments/{environment}/gitops":           true, // ADR-379 session-authenticated HTML review
	"POST /dashboard/projects/{slug}/environments/{environment}/gitops/{action}": true, // ADR-379 CSRF-protected HTML controls
	"POST /v1/cli-auth/code":                                                     true, // CLI device-code mint
	"POST /v1/cli-auth/exchange":                                                 true, // CLI device-code exchange
	"GET /cli-auth":                                                              true, // dashboard claim form
	"POST /cli-auth":                                                             true, // dashboard claim form submit
	"GET /docs":                                                                  true, // anonymous Swagger UI metadata page; no SDK method
	"GET /docs/":                                                                 true, // slash alias of the documented /docs route
	"GET /docs/assets/{file}":                                                    true, // vendored Swagger UI for /docs; static files, no SDK method
	"GET /dashboard/assets/{file}":                                               true, // vendored htmx for the dashboard; static files, no SDK method
	"GET /status":                                                                true, // public HTML status page
	"GET /status/slo.json":                                                       true, // public status JSON
	"GET /healthz":                                                               true, // loopback infra probe
	"GET /readyz":                                                                true, // loopback dependency-aware readiness probe (PR #1038 pre-release-readiness-gates)
	"GET /v1/orgs/me":                                                            true, // PR-4 LoadOrg seam (issue #190 / IAM-6 / ADR-061); documented in PR 5 alongside the rest of /v1/orgs/{slug}
	"GET /v1/traces/{trace_id}":                                                  true, // issue #555: gatewayd-public trace endpoint (mounted via bare /v1/traces/ prefix; the scanner doesn't match it)

	// Issue #961 / Mega-B PR-3 / ADR-116. The dashboard's
	// /dashboard/apps/new wizard renders GET /v1/templates as the
	// "Starting template" dropdown. Cookie-session-authenticated
	// (NOT API-key) — the dashboard is the install-token trust root
	// per ADR-116. Mirror the exclusion in
	// cmd/sdk-coverage/main.go::routeExclude; the two lists must
	// move together.
	"GET /v1/templates":                true, // dashboard wizard hydrates from this; session-cookie-only
	"GET /v1/templates/{name}/archive": true, // ADR-20261206162856: one-click starter archive; session-cookie-only

	// ADR-127 PR-D: OTLP sidecar protocol — not a REST endpoint
	// consumed by the generated SDK. OTel SDKs speak OTLP/HTTP
	// directly; the SDK would never mint IngestOtlpSpans as a
	// typed wrapper. Mirror the exclusion in
	// cmd/sdk-coverage/main.go::routeExclude; the two lists must
	// move together.
	"POST /v1/otel/v1/traces":                      true,
	"PUT /v1/apps/{slug}/operation-approval-forms": true, // ADR-20261019001500 approval input forms; gated by FAAS_OPERATION_APPROVAL_INPUTS_ACCOUNTS until prod-tested
	"PUT /v1/apps/{slug}/operation-concurrency":    true, // ADR-20261018210500 per-customer Operation concurrency; gated by FAAS_OPERATION_CONCURRENCY_ACCOUNTS until prod-tested

	// ADR-1293: session-bound HTML progress and CSRF result-check fragments.
	"GET /dashboard/apps/{slug}/workflows/stored/live-verifications/{run_id}":     true, // ADR-1293 session-authenticated HTML progress fragment
	"POST /dashboard/apps/{slug}/workflows/stored/live-verifications/{run_id}":    true, // ADR-1293 CSRF-protected assertion check fragment
	"POST /dashboard/apps/{slug}/workflows/stored/live-suites/{suite_id}/advance": true, // ADR-1297: session-only HTML continuation with CSRF.

	// ADR-20261110200000: CSRF-protected HTML form on the organization page.
	"POST /dashboard/orgs/{slug}/github/{installationID}/disconnect": true,

	// Sandbox workflows remain under the internal agents capability.
	"POST /v1/sandboxes/{id}/checkout":                             true,
	"POST /v1/sandboxes/{id}/folders":                              true,
	"PUT /v1/sandbox-job-secrets/{project}/{environment}/{key}":    true,
	"DELETE /v1/sandbox-job-secrets/{project}/{environment}/{key}": true,
	"GET /v1/sandbox-job-definitions":                              true,
	"GET /v1/sandbox-job-definitions/{name}":                       true,
	"GET /v1/sandbox-job-definitions/{name}/history":               true,
	"GET /v1/sandbox-job-definitions/{name}/reliability":           true,
	"GET /v1/sandbox-job-definitions/{name}/compare":               true,
	"POST /v1/sandbox-job-definitions/{name}/evaluate-gate":        true,
	"POST /v1/sandbox-job-definitions/{name}/simulate-test-gate":   true,
	"POST /v1/sandbox-job-definitions/{name}/simulate-retries":     true,
	"POST /v1/sandbox-job-definitions/{name}/simulate-timeouts":    true,
	"PUT /v1/sandbox-job-definitions/{name}":                       true,
	"DELETE /v1/sandbox-job-definitions/{name}":                    true,
	"PUT /v1/sandbox-job-definitions/{name}/draft":                 true,
	"GET /v1/sandbox-job-definitions/{name}/protection":            true,
	"PUT /v1/sandbox-job-definitions/{name}/protection":            true,
	"DELETE /v1/sandbox-job-definitions/{name}/protection":         true,
	"GET /v1/sandbox-job-definitions/{name}/trigger":               true,
	"PUT /v1/sandbox-job-definitions/{name}/trigger":               true,
	"DELETE /v1/sandbox-job-definitions/{name}/trigger":            true,
	"POST /v1/sandbox-job-definitions/{name}/preview-promotion":    true,
	"POST /v1/sandbox-job-definitions/{name}/promote":              true,
	"POST /v1/sandbox-job-definitions/{name}/rollback":             true,
	"POST /v1/sandbox-job-definitions/{name}/check":                true,
	"POST /v1/sandbox-job-definitions/{name}/run":                  true,
	"GET /v1/sandbox-jobs":                                         true,
	"POST /v1/sandbox-jobs":                                        true,
	"GET /v1/sandbox-pipelines/{id}/insights":                      true,
	"GET /v1/sandbox-pipelines/{id}/compare":                       true,
	"POST /v1/sandbox-pipelines/{id}/simulate-gate":                true,
	"GET /v1/sandbox-storage/insights":                             true,
	"POST /v1/sandbox-storage/cleanup-preview":                     true,
	"PUT /v1/sandbox-storage/cache-policy":                         true,
	"DELETE /v1/sandbox-storage/cache-policy":                      true,
	"GET /v1/sandbox-pipelines/apps/{id}/daily-usage":              true,
	"PUT /v1/sandbox-pipelines/apps/{id}/daily-usage":              true,
	"DELETE /v1/sandbox-pipelines/apps/{id}/daily-usage":           true,
	"POST /v1/sandbox-pipelines/check":                             true,
	"POST /v1/sandbox-jobs/check":                                  true,
	"POST /v1/sandbox-jobs/replay-local-source":                    true,
	"GET /v1/sandbox-jobs/{id}":                                    true,
	"POST /v1/sandbox-jobs/{id}/cancel":                            true,
	"POST /v1/sandbox-jobs/{id}/debug":                             true,
	"GET /v1/sandbox-jobs/{id}/insights":                           true,
	"GET /v1/sandbox-jobs/{id}/logs":                               true,
	"GET /v1/sandbox-jobs/{id}/patch":                              true,
	"POST /v1/sandbox-jobs/{id}/rerun":                             true,
	"POST /v1/sandbox-jobs/{id}/rerun-workspace":                   true,
	"POST /v1/sandbox-jobs/{id}/workspace-source":                  true,
	"GET /v1/sandbox-snapshots/source/lookup":                      true,
	"POST /v1/sandbox-snapshots/source":                            true,
	"GET /v1/sandbox-snapshots/{id}/archive":                       true,
	"POST /v1/sandbox-snapshots/{id}/archive-link":                 true,
}

func init() {
	// Issue #1397 G9: dashboard form routes are session-cookie surfaces,
	// intentionally absent from the public OpenAPI document.
	for _, route := range []string{
		"POST /dashboard/apps/{slug}/tenant-surfaces",
		"POST /dashboard/apps/{slug}/tenant-surfaces/{id}/delete",
		"POST /dashboard/apps/{slug}/tenant-surfaces/{id}/hostnames",
		"POST /dashboard/apps/{slug}/tenant-surfaces/{id}/hostnames/{hostname}/delete",
		"POST /dashboard/apps/{slug}/mirrors",
		"POST /dashboard/apps/{slug}/mirrors/{id}/toggle",
		"POST /dashboard/apps/{slug}/mirrors/{id}/delete",
	} {
		routeExclude[route] = true
	}
	// Issue #1397 G10: dashboard storage forms are session-cookie
	// surfaces, intentionally absent from the public OpenAPI document.
	for _, route := range []string{
		"POST /dashboard/apps/{slug}/storage/buckets",
		"POST /dashboard/apps/{slug}/storage/buckets/{bucket}/delete",
		"POST /dashboard/apps/{slug}/storage/objects/delete",
		"POST /dashboard/apps/{slug}/storage/signed-url",
	} {
		routeExclude[route] = true
	}
	// Issue #1397 G8: dashboard form routes are session-cookie surfaces,
	// intentionally absent from the public OpenAPI document.
	for _, route := range []string{
		"POST /dashboard/apps/{slug}/webhooks",
		"POST /dashboard/apps/{slug}/webhooks/{id}/toggle",
		"POST /dashboard/apps/{slug}/webhooks/{id}/delete",
		"POST /dashboard/apps/{slug}/webhooks/{id}/rotate-secret",
		"POST /dashboard/apps/{slug}/webhooks/{id}/deliveries/{did}/retry",
	} {
		routeExclude[route] = true
	}
}

// dtoExclude lists pkg/api exported DTOs that are intentionally not in the
// public OpenAPI spec. These are valid types — they live in pkg/api because
// they cross the apid/CLI boundary — but they belong to non-public surfaces
// (CLI device-code, public status page).
var dtoExclude = map[string]bool{
	"ManagedPostgresRestoreDrillPinnedCheck": true, // Client-side verdict for CLI and MCP. The REST response is ManagedPostgresRestoreDrillCheck.

	"DeploymentRebuildSource":           true, // Inline in DeploymentStageState and embedded in DeploymentRebuild.
	"GitHubPushRunSelection":            true, // Client-side query options.
	"PreviewBrowserFixRequest":          true, // Path and query parameters of the browser comparison.
	"PreviewBuildLogCursor":             true, // Client-side query options.
	"PreviewReleaseSelector":            true, // Client-side query options.
	"PreviewRequestURLLookup":           true, // Client-side query options.
	"PreviewRouteComparisonLookup":      true, // Embedded request selectors.
	"ProductionRolloutHistoryOptions":   true, // Client-side query options.
	"RolloutInvestigationEvidence":      true, // Inline in ProductionRolloutInvestigation.
	"RolloutInvestigationRepairArgs":    true, // Inline in RolloutInvestigationReadyWebhookPayload.
	"RolloutInvestigationRepairLookup":  true, // Inline in RolloutInvestigationReadyWebhookPayload.
	"RolloutOutcomeWebhookVerification": true, // Inline in RolloutOutcomeWebhookPayload.

	// Outbound webhook event data lives outside the management API schemas.
	"PostgresBackupFirstRunOverdueWebhookPayload":  true,
	"PostgresBackupFirstRunWebhookPayload":         true,
	"PostgresBackupScheduleRecoveryWebhookPayload": true,
	"PostgresPromotionQueryRegressionPayload":      true,
	// Go query builders and filters are expressed as parameters on their routes.
	"PostgresPromotionQueryAlertPreviewOptions":  true,
	"ProjectBackupSchedulePageOptions":           true,
	"ProjectBackupScheduleRecoveryScope":         true,
	"ProjectBackupScheduleRecoveryStatusOptions": true,
	"ProjectEnvironmentBackupAlertListOptions":   true,
	"ProjectEnvironmentBackupBatchPlanOptions":   true,
	"ProjectEnvironmentBackupRefreshRef":         true,
	"ReleaseEventHandlerCheckPolicy":             true, // Source manifest declaration.
	"ReleaseEventHandlerFixture":                 true, // Source manifest fixture.
	"ReleaseEventHandlerExpectedEvent":           true, // Source manifest assertion.
	"ReleaseEventExecutionWatchPolicy":           true, // Source manifest declaration.
	"ListReleasePerformanceSnapshotsOptions":     true, // Client-side query options, represented as parameters.
	"ProjectReleaseActivationDiffOptions":        true, // Client-side query options, represented as parameters.
	"ReleasePerformanceSnapshotEvidence":         true, // Embedded in ReleasePerformanceSnapshot.
	"APISandboxPartnerStep":                      true, // internal permit for an in-flight guest request
	"ImageBaseLayer":                             true, // declared inline as ImageBase.layers items
	// Gateway control listener messages are internal.
	"CacheInspectControlRequest":  true,
	"CacheInspectControlResponse": true,
	"CacheInspectFreshnessTiming": true,
	// Client query builders; their filters are declared on the slow-route and
	// workspace regression history routes.
	"SlowRoutesOptions":                    true,
	"WorkspaceRouteRegressionHistoryQuery": true,
	"DebugRouteRecoveryOptions":            true, // Client query parameters are declared on the route.
	// ADR-20261130140000: the slice of a change event apid reads to match
	// webhook rules; the payload's data is documented as an open object.
	"DataAPIChangeData": true,
	// ADR-20261124094745: bodies of the consumer link path the gateway
	// serves on an app's own host, not an apid route.
	"LinkConsumerRequest":  true,
	"LinkConsumerResponse": true,
	"RunHistoryFilter":     true, // Go-only URL query options; selectors are declared on the route.
	// ADR-20261117215858: a query result column, declared inline in the
	// ManagedPostgresQueryResponse schema.
	"ManagedPostgresQueryColumn": true,

	// ADR-20261204214006: the JSON lines a database task prints on its
	// attach stream, not an apid body, and two Go-only values with no JSON
	// form: the built-in's parsed argv and apid's checked request.
	"PostgresTaskSQLResult":               true,
	"PostgresTaskSQLColumn":               true,
	"PostgresTaskSQLCommandArgs":          true,
	"ResolvedPostgresDatabaseTaskRequest": true,

	"DataAPIInspectionIdentity":      true, // Nested inline in DataAPIInspectionResponse.
	"NormalizedIssueTrackerLink":     true, // internal provider identity canonicalizer; never a wire DTO
	"EventSubscriptionDeadlineQuery": true, // client-only query builder; wire parameters are declared on the route
	// ADR 20261114180740: the body of an app's call to outboundd's /p/{name}, not an apid route.
	"OutboundAIPromptCallRequest": true,
	// ADR-20261116120000: the reconciler's internal baseline item list, never a wire DTO.
	"ProtectionBaselineItem": true,

	"DurableEntityInspectRequest": true, // Inspection selectors are query parameters declared on the route, not a JSON body.
	"EventRetentionQuery":         true, // client-only retention query options; route parameters are the wire contract
	// Capacity command history uses URL query parameters, not a JSON request body.
	"EventSubscriptionCapacityCommandsQuery": true,
	"BindingVerificationRunListOptions":      true, // Client query builder; filters are declared on the list routes.
	// ADR-964: client-only filter/paging options; the wire parameters are declared on the route.
	"EdgeRuleEventsQuery": true,
	// ADR-732: a fork's and a fork command's failure is an inline object
	// of their responses in the spec, not a named schema.
	"AppForkFailure": true,
	// Edge-protection summary parts are inline objects of
	// EdgeProtectionResponse in the spec, not named schemas.
	"EdgeProtectionChallenge": true,
	"EdgeProtectionCount":     true,
	"EdgeProtectionPenalty":   true,
	"EdgeProtectionPreAuth":   true,
	"EdgeProtectionRejection": true,
	"EdgeProtectionWAF":       true,
	// EdgeRuleParamKind is an internal enum for kind=validate parameter
	// locations (path, query, header); it never appears on the wire alone.
	"EdgeRuleParamKind": true,
	// ADR-1320: a plan's included object storage in month-close billing
	// units; internal to pricing and never serialized.
	"ObjectStorageAllowance": true,

	"WorkflowInitialFailureOptions":  true, // client-only inbox query parameters; documented on the route
	"WorkflowRecoveryHistoryOptions": true, // client-only history query parameters; documented on the route
	"WorkflowRecoveryReportOptions":  true, // client-only report query parameters; documented on the route
	// Workflow list options encode URL query parameters, not JSON request bodies.
	"OperationWorkflowReadinessQueueOptions":      true, // Go query builder; parameters are described on each queue route.
	"OperationWorkflowAttentionOptions":           true,
	"OperationWorkflowAttentionSummaryOptions":    true,
	"OperationWorkflowOutcomeOptions":             true,
	"OperationWorkflowOutcomeSummaryOptions":      true,
	"OperationWorkflowPerformanceOptions":         true,
	"OperationWorkflowPerformanceInstanceOptions": true,

	"ReleaseEventRecoveryPreviewOptions":       true, // client-only query options; parameters are declared on the route
	"ReleaseEventRoutingReceiptQuery":          true, // client-only query options; parameters are declared on the route
	"ReleaseEventRoutingRecoveryStatusOptions": true, // query parameters are declared on the recovery status route
	"ReleaseEventLossWatchPolicy":              true, // deployment manifest policy
	"EventLossCanaryPolicy":                    true, // deployment manifest policy
	"CanaryEventLossRecoveryRequest":           true, // worker-only Safe Deploy request
	"CanaryEventLossRecoveryResponse":          true, // worker-only Safe Deploy response
	"EventReplayPreviewOptions":                true, // client-only query options; the wire parameters are declared on the route
	"EventReplayBackfillItemsQuery":            true, // client-only pagination/filter options; the wire parameters are declared on the route
	"WorkflowSchedulePreviewInput":             true, // client-side request builder input; the wire parameters are query fields
	"WorkflowSchedulePreviewOptions":           true, // client-only query options; the wire parameters are declared on the route
	// Version listing carries these fields as individual query parameters,
	// documented on the GET route; it has no JSON request body.
	"ObjectVersionListRequest":          true,
	"EventRecoveryListQuery":            true, // client-only recovery pagination and filters; wire parameters live on the route
	"WorkflowEventReplayPreviewOptions": true, // client-only preview query options; wire parameters live on the route
	"IncidentsQuery":                    true, // client-only incident list filters; wire parameters live on the route
	// ADR-563 native adapter primitives. Customer per-version lock management
	// is not part of the ADR-564 bucket API capability.
	"ObjectVersionRetention": true,
	"ObjectVersionLegalHold": true,
	// Parsed ARN routing helper; notification wire requests carry a string destination.
	"ObjectNotificationTarget":            true,
	"ObjectWriteConditions":               true, // internal S3 protocol validators, not a JSON wire DTO
	"ScenarioSimulationRequest":           true, // ADR-20261017201006: authenticated host-to-store command; never a customer JSON request.
	"ScenarioSimulationDecision":          true, // ADR-20261017201006: internal persisted decision and fixture response; not a public response DTO.
	"ApplyResponseApp":                    true, // inline {slug,id} row in ApplyResponse.apis schema
	"CliAuthCodeRequest":                  true, // Optional purpose on the private browser/device-code mint
	"CliAuthCodeResponse":                 true, // POST /v1/cli-auth/code (anonymous)
	"CliAuthExchangeRequest":              true, // POST /v1/cli-auth/exchange
	"CliAuthExchangeResponse":             true, // POST /v1/cli-auth/exchange
	"CliAuthStatus":                       true, // enum used by CLI auth
	"ComputeNodeEnrollmentRequest":        true, // authenticated operator-only compute-node mutation payload
	"ComputeNodeOperatorResponse":         true, // authenticated operator-only compute-node projection
	"StatusPage":                          true, // GET /status/slo.json (public status)
	"SessionsRevokeRequest":               true, // IAM-3 (ADR-039): the only field is csrf_token, which is inlined in the OpenAPI spec rather than $ref'd
	"ManagedPostgresPlanLimits":           true, // internal plan policy, not a wire DTO
	"ManagedPostgresPreviewOwner":         true, // ADR-20261102123523 preview-databases capability; documented at launch
	"SetManagedPostgresPreviewsRequest":   true, // ADR-20261102123523 preview-databases capability; documented at launch
	"ManagedPostgresPreviewMaskingPolicy": true, // Request body for the same preview capability.
	// ADR-20261116213000 postgres_custom_roles flag; documented at launch.
	"ManagedPostgresCustomRole":           true,
	"ManagedPostgresCustomRoleList":       true,
	"PutManagedPostgresCustomRoleRequest": true,
	"RealtimeLimits":                      true, // internal plan policy, not a wire DTO
	"ExecutionSnapshotShape":              true, // internal snapshot compatibility key, not a wire DTO
	"ResolvedExecutionRequest":            true, // sealed scheduler intent, not a public DTO
	"MigrationDependencyReport":           true, // Private guest task protocol, not an HTTP DTO.
	"ResolvedCreateAppTaskRequest":        true, // validated state admission input, not a public DTO
	"RecoverDeploymentRolloutRequest":     true, // loopback-only meterd ↔ apid contract; intentionally absent from the public OpenAPI spec
	"RecordRolloutHoldRequest":            true, // ADR-1447 loopback-only meterd ↔ apid hold route; intentionally absent from the public OpenAPI spec
	"RecordRolloutHoldResponse":           true, // ADR-1447 loopback-only meterd ↔ apid hold route
	"AlertRuleRow":                        true, // internal conversion struct (state row → wire DTO); never sent over the wire on its own
	"RouteCapturedOperation":              true, // ADR-446: internal inventory rows are excluded from reports with json:"-".
	"CanaryRouteHealthRecoveryRequest":    true, // loopback-only fresh check and recovery contract
	"CanaryRouteHealthRecoveryResponse":   true, // loopback-only worker result
	// Canary and smoke reports are emitted through app-task stdout for the CLI
	// to decode; these structs are not standalone HTTP request/response DTOs.
	"ServiceBindingProbeCheck":  true,
	"ServiceBindingProbeReport": true,
	"ServiceBindingSmokeReport": true,
	// Issue #190 / IAM-6 / ADR-061 PR 5 — typed inputs at the
	// pkg/api ↔ pkg/state seam. The wire DTOs are OrgResponse /
	// OrgMemberResponse / OrgInvitationResponse; the *Row types
	// are the typed counterparts (state row → wire DTO).
	"OrgRow":           true,
	"OrgMemberRow":     true,
	"OrgInvitationRow": true,
	// Issue #476 / ADR-076 — internal conversion structs (state row
	// → wire DTO) and client-only option bags. The
	// wire DTOs are AppWebhookResponse / AppWebhookDeliveryResponse
	// etc.; the *Row types are the typed counterparts at the
	// pkg/api ↔ pkg/state seam. ListAppWebhookDeliveriesOptions is a
	// client-only query bag and never appears in the wire spec.
	"AppWebhookRow":                                   true,
	"AppWebhookDeliveryRow":                           true,
	"ListAppWebhookDeliveriesOptions":                 true,
	"ListAppWebhookDeliveryAttemptsOptions":           true,
	"PostgresAppRehearsalTarget":                      true, // typed admission query parameters, not a JSON body
	"ListPlatformTenantReconciliationReceiptsOptions": true, // client-only pagination query parameters, not a wire DTO
	"ListPlatformTenantOffboardingReceiptsOptions":    true, // client-only pagination query parameters, not a wire DTO
	"PlatformTenantActivityOptions":                   true, // client-only query parameters; the response DTOs are in the public spec
	"ManagedPostgresRestoreDrillCheckOptions":         true, // typed query parameters; the check response has a schema
	"ManagedPostgresRestoreDrillPlanRequest":          true, // typed query parameters; the plan response has a schema
	"OperationMilestoneListOptions":                   true, // client-only milestone query selectors
	"OperationListOptions":                            true, // client-only history query parameters; OperationListResponse is the wire DTO
	"ExplainServiceBindingOptions":                    true, // client-only explanation query parameters; ServiceBindingExplanation is the wire DTO
	// ADR-1194: the decision payload delivered to the workflow, not an apid request or response.
	"OperationApprovalPayload":  true,
	"OperationApprovalDecision": true,
	"OperationApprovalActor":    true,
	// ADR-1193: the operation input delivered to the app, not an apid request or response.
	"OperationWebhookInput":                  true,
	"OperationWebhookEvent":                  true,
	"StoredWorkflowHealthOptions":            true, // client-only query parameters for the documented automation health response
	"WorkflowRunListOptions":                 true, // client-only history query parameters for the documented run list response
	"ListWorkflowScheduleOccurrencesOptions": true, // client-only history query parameters; the occurrence response DTOs are in the public spec
	"InboundWebhookEndpointRow":              true,
	"AppLogDrainRow":                         true,
	"QueueBindingRow":                        true,
	// ADR-091 D20.5 amendment / issue #881 — per-route throttle
	// validator context. The EdgeRuleThrottleAction.Validate() takes
	// a per-plan ceiling argument bag (RateLimitRPS / RateLimitBurst)
	// rather than reading limits globally; the context is the
	// boundary that makes the validator unit-testable without a
	// plan row. It is a server-side concern that never crosses
	// the wire — apid inlines the per-plan values from the
	// acct.Plan row at validateEdgeRuleAction time.
	"ThrottleValidationContext": true,
	// Issue #879 / ADR-100 PR-A — the wire DTOs for tenant surfaces
	// are declared in pkg/api/dto.go so the state surface + cert
	// engine + dns_poller extension have a typed contract, but the
	// HTTP routes are dark until PR-C lights them behind
	// FAAS_TENANT_SURFACES_ENABLED. The OpenAPI schemas ship with
	// PR-C so the spec is updated in lockstep with the routes.
	"TenantSurfaceResponse":      true,
	"TenantHostnameResponse":     true,
	"CreateTenantSurfaceRequest": true,
	"ListTenantSurfacesResponse": true,
	"AddTenantHostnameRequest":   true,
	// Issue #757 / ADR-100 — typed empty placeholder for
	// POST /v1/triggers/{id}/records/{rid}/{retry,drop}. The route
	// takes no body, but the handler signature prefers a typed
	// request struct over `any` for spec-check parity. The spec
	// documents the 204 response only; this struct does not
	// traverse the wire.
	"TriggerRecordRetryRequest": true,
	// CreateTriggerBatchResult is the per-row shape inside the
	// CreateTriggerBatchResponse.Created array. Defined as a
	// distinct Go struct so the JSON tag layout reads cleanly,
	// but the spec describes it inline (api/openapi.yaml:9567-9576
	// uses `items: { type: object, ... }` rather than a $ref).
	// Single-use inline shape — no SDK callers reference it by
	// name, so no standalone schema.
	"CreateTriggerBatchResult": true,
	// Issue #975 item #1 / ADR-122 — the PATCH response shape is
	// inlined in the OpenAPI spec (api/openapi.yaml PATCH /v1/apps/
	// {slug}/deployments/{deployment}/openapi 200 response) rather
	// than $ref'd to a standalone schema, because the inline shape
	// keeps the response body self-documenting for SDK generators
	// and avoids a vacuum lint panic on the schema's $ref chain.
	// The Go DTO is the typed wire shape that the SDK method
	// unmarshals into.
	"OpenAPIDocResponse": true,
	// Issue #1233 / ADR-123 — internal conversion struct for the
	// alert_presets catalog. The wire DTO is AlertPresetResponse;
	// AlertPresetRow is the typed counterpart at the pkg/api ↔
	// pkg/state seam (state row → wire DTO). It does not cross the
	// wire on its own.
	"AlertPresetRow": true,
	// Issue #777 / ADR-091 — operator observability backend DTOs
	// are admin-only (/v1/admin/obs/*); they belong to a non-public
	// surface and are not registered in the customer-facing OpenAPI
	// spec. The Mega-PR #1099 shipped the DTOs but did not register
	// the routes in api/openapi.yaml (admin surface is intentionally
	// undocumented for public consumers). The C7 follow-on
	// registers ONLY the new ObsHealthResponse — every other Obs*
	// DTO stays admin-only and is excluded here.
	"ObsOverviewResponse":             true,
	"ObsOverviewTotals":               true,
	"ObsBetaFunnel":                   true,
	"ObsCodingAgent":                  true,
	"ObsOverviewRateLimited":          true,
	"ObsOverviewNodeHealth":           true,
	"ObsOverviewFailureKind":          true,
	"ObsTenantRow":                    true,
	"ObsTenantListResponse":           true,
	"ObsTenantDetailResponse":         true,
	"ObsTenantApp":                    true,
	"ObsTenantOrg":                    true,
	"ObsTenantCounts":                 true,
	"ObsNodeRow":                      true,
	"ObsNodeListResponse":             true,
	"ObsHeartbeatListResponse":        true,
	"ObsWakeLatencyQuantile":          true,
	"ObsNodeWakeLatencyResponse":      true,
	"ObsHeartbeatRow":                 true,
	"ObsAnomalyRow":                   true,
	"ObsAnomalyListResponse":          true,
	"ObsRateLimitDurableRow":          true,
	"ObsRateLimitLiveRow":             true,
	"ObsRateLimitResponse":            true,
	"ObsAuditLogSearchResponse":       true,
	"ObsAuditLogRow":                  true,
	"ObsEventListResponse":            true,
	"ObsEventRow":                     true,
	"ObsTraceLookupResponse":          true,
	"ObsBuilderHeartbeatListResponse": true,
	"ObsBuilderHeartbeatRow":          true,
	"ObsIncident":                     true,
	"ObsIncidentListResponse":         true,
	"ObsIncidentEvidenceResponse":     true, // same private incident surface
	"ObsIncidentEvidenceEntry":        true,
	// P2d / C5/C7 mega-PR follow-on DTOs (Obs-Meta + Trace-IDs
	// Mega-PR / PR #1111): admin-only shapes for /v1/admin/obs/*
	// surface; intentionally undocumented for public consumers.
	// The C7 follow-on registers ONLY the new ObsHealthResponse —
	// every other Obs* DTO stays admin-only and is excluded here.
	"ObsAccountMutationResponse":      true,
	"ObsObjectStorageCeilingResponse": true, // operator-only support grant view (ADR-20261101214152)
	"ObsMarketCreditResponse":         true, // operator-only marketplace test money (ADR-20261224104108)
	"ObsComplimentaryResponse":        true, // operator-only complimentary plan view (ADR-20261111140000)
	"ObsAppDetail":                    true,
	"ObsAppDetailResponse":            true,
	"ObsAppHealth":                    true,
	"ObsAppSnapshot":                  true, // obs app snapshot rows, same private surface
	"ObsAuditActivityRow":             true,
	// ADR-115 capacity PR (post-PR #1111): admin-only capacity
	// snapshot shapes — same admin-only posture as the other
	// Obs* DTOs above; not registered in api/openapi.yaml.
	"ObsCapacityNode":     true,
	"ObsCapacityProfile":  true,
	"ObsCapacityResponse": true,
	"ObsCapacitySummary":  true,
	// ADR-422: this aggregate belongs to the same operator capacity response.
	"ServiceCapacityProtection": true,
	"ObsDeploymentRow":          true,
	"ObsInstanceRow":            true,
	"ObsInstanceListResponse":   true, // ADR-20261121161842 operator fleet instance list
	// ADR-20261121200409 operator wake-latency report.
	"ObsWakeLatencyReport": true,
	"ObsWakeTotals":        true,
	"ObsWakeMethodStat":    true,
	"ObsWakeNodeStat":      true,
	"ObsWakePhaseStat":     true,
	"ObsWakeReasonCount":   true,
	"ObsWakeSample":        true,
	"ObsWakeAppStat":       true,
	// ADR-20261123190507 operator memory pressure report.
	"ObsMemoryPressureReport": true,
	"ObsMemoryPressureTotals": true,
	"ObsMemoryNode":           true,
	"ObsMemoryReasonCount":    true,
	"ObsMemoryApp":            true,
	"ObsMemoryEvent":          true,
	// ADR-20261124093000 operator gateway traffic report.
	"ObsGatewayTrafficReport":  true,
	"ObsGatewayTrafficTotals":  true,
	"ObsGatewayNodeTraffic":    true,
	"ObsGatewayStatusCount":    true,
	"ObsGatewayAdmissionCount": true,
	"ObsGatewayEdgeRejection":  true,
	"ObsGatewayReasonCount":    true,
	"ObsGatewayAppTraffic":     true,
	// ADR-20261124150000 operator disk pressure report.
	"ObsDiskPressureReport": true,
	"ObsDiskTotals":         true,
	"ObsDiskNode":           true,
	"ObsDiskFilesystem":     true,
	"ObsDiskGuest":          true,
	// ADR-20261126120000 operator control-plane health report.
	"ObsControlPlaneReport":    true,
	"ObsControlPlaneTotals":    true,
	"ObsControlPlaneCheck":     true,
	"ObsControlPlanePostgres":  true,
	"ObsControlPlaneBackend":   true,
	"ObsControlPlaneStatement": true,
	"ObsControlPlanePool":      true,
	"ObsControlPlaneNotifyHub": true,
	"ObsControlPlaneTarget":    true,
	"ObsControlPlaneHost":      true,
	"ObsEgressReport":          true,
	"ObsEgressTotals":          true,
	"ObsEgressCount":           true,
	"ObsEgressApp":             true,
	"ObsEgressRecycle":         true,
	"ObsEgressCPUSignal":       true,
	"ObsEgressScanFinding":     true,
	"ObsEgressDenylistDrop":    true,
	// ADR-20261123163340 operator build queue report.
	"ObsBuildQueueReport":  true,
	"ObsBuildQueueTotals":  true,
	"ObsBuildKindStat":     true,
	"ObsBuildFailureCount": true,
	"ObsBuilderNodeSlots":  true,
	"ObsBuildRow":          true,
	// ADR-20261122135018 operator snapshot health report.
	"ObsSnapshotHealthReport":    true,
	"ObsSnapshotTotals":          true,
	"ObsSnapshotGroup":           true,
	"ObsSnapshotRow":             true,
	"ObsUnsnapshottedDeployment": true,
	"ObsInvocationRow":           true,
	// ObsInvoiceSummary: PR #1099 P3 follow-on (post-PR #1111);
	// admin-only billing summary shape.
	"ObsInvoiceSummary":       true,
	"ObsNodeApp":              true,
	"ObsNodeDetailResponse":   true,
	"ObsNodeDrainStatus":      true,
	"ObsNodeMutationResponse": true,
	// ADR-1027 operator moves, restarts and switchovers of native
	// databases (/v1/admin/ops/databases/*): admin-only, like the node
	// mutations.
	"ObsDatabaseMoveResponse":       true,
	"ObsDatabaseRestartResponse":    true,
	"ObsDatabaseSwitchoverResponse": true,
	// ObsTenant360Response / ObsTenantBilling / ObsTenantUsage*:
	// PR #1099 P4 (post-PR #1111); admin-only tenant 360 + billing
	// + usage shapes; intentionally undocumented.
	"ObsTenant360Response":      true,
	"ObsTenantActivityResponse": true,
	"ObsTenantBilling":          true,
	"ObsTenantUsage":            true,
	"ObsTenantUsageApp":         true,
	"ObsTenantUsageProfile":     true,
	// Operator job-run incident projections are intentionally absent from the
	// public customer OpenAPI and generated SDKs.
	"OperatorJobRun":                     true,
	"OperatorJobRunListResponse":         true,
	"OperatorJobRunDetailResponse":       true,
	"OperatorJobRunCancelResponse":       true,
	"OperatorDeployment":                 true,
	"OperatorDeploymentStage":            true,
	"OperatorDeploymentStageItem":        true,
	"OperatorDeploymentBuild":            true,
	"OperatorDeploymentListResponse":     true,
	"OperatorDeploymentDetailResponse":   true,
	"OperatorDeploymentMutationResponse": true,
	// Issue #975 #4 / ADR-129 — query parameter struct for
	// GET /v1/cors-presets (the `app_id` filter). The wire
	// surface inlines the field directly in the query parameter
	// list (api/openapi.yaml) rather than $ref'ing a
	// standalone schema — single-use shape, no SDK callers
	// reference it by name. Mirrors the inline query shape
	// pattern at handlers_alerts.go.
	"CorsPresetListFilter": true,
	// ADR-127: debug request filters are represented as inline query
	// parameters rather than a standalone OpenAPI schema.
	"DebugTelemetryListOptions": true,
	// Export options are encoded as inline query parameters on the binary
	// export endpoint, not as a standalone wire object.
	"DebugTelemetryExportOptions": true,
	// Route SDK options are encoded as inline query parameters.
	"RouteTrafficOptions":       true,
	"RouteReleaseOptions":       true,
	"RouteReleaseReviewOptions": true,
}

// codeExclude lists Code* constants that are intentionally not in the
// public OpenAPI spec. These are real code values used inside the
// CLI auth flow (which is anonymous on purpose), not part of the
// customer /v1/* API.
var codeExclude = map[string]bool{
	"CodeCliAuthPending":     true, // /v1/cli-auth/* (anonymous)
	"CodeCliAuthUnavailable": true, // /v1/cli-auth/* (anonymous)
}

// schemaSpecOnly lists schemas that the struct-only DTO scanner cannot map
// to a standalone Go struct: aliases, inline anonymous structs, or pure-
// documentation shapes (such as error envelopes).
var schemaSpecOnly = map[string]bool{
	// AI evaluation pilot envelopes are built inline by their handlers.
	"AIDevelopmentSecret": true,
	"AITaskRolloutList":   true,
	"AITaskStudyList":     true,
	"AITaskRolloutLaunch": true, // RolloutConfig plus a write-only agent receipt.
	"AgentHumanAnswer":    true, // String or field map carried as json.RawMessage.
	"RunBudgetKind":       true, // Closed route selector; Go clients use a string.
	"RunBindingKind":      true, // Closed route selector; Go clients use a string.
	// Canary modes are string values in ObjectStorageReleaseRequirements.
	"ObjectStorageReleaseRequirementsAdditionalProperty": true,
	// Browser management envelopes are anonymous structs in
	// handlers_github_accounts.go and middleware's named-CSRF decoder.
	"GitHubAccountConnections":      true,
	"GitHubConnectionManageRequest": true,
	// Baseline policy uses the strictly parsed version-2 CoveragePolicy in
	// pkg/storedworkflowgate; the API carries canonical policy JSON in its DTOs.
	"StoredWorkflowLiveBaselinePolicy":      true,
	"ApplicationStandardSettings":           true, // appstandards field map checked by TestApplicationStandardSpecContracts.
	"ApplicationStandardAdoption":           true, // appstandards wire types checked by TestApplicationStandardSpecContracts.
	"ApplicationStandardSource":             true,
	"ApplicationStandardViolation":          true,
	"ApplicationStandardEffective":          true,
	"ApplicationStandardDefinition":         true, // appstandards.Definition is a field-typed map; checked by TestApplicationStandardSpecContracts.
	"ApplicationStandardLogDestinationRule": true, // Field-typed appstandards.Rule checked by TestApplicationStandardSpecContracts.
	"ApplicationStandardSignatureRule":      true, // Field-typed appstandards.Rule checked by TestApplicationStandardSpecContracts.
	"ApplicationStandardSecurityPolicyRule": true, // Field-typed appstandards.Rule checked by TestApplicationStandardSpecContracts.
	"ApplicationStandardPublisherRule":      true, // Field-typed appstandards.Rule checked by TestApplicationStandardSpecContracts.
	"ApplicationStandardCIDRRule":           true, // Field-typed appstandards.Rule checked by TestApplicationStandardSpecContracts.
	"ApplicationStandardExtraPortRule":      true, // Field-typed appstandards.Rule checked by TestApplicationStandardSpecContracts.
	"DevBridgeScope":                        true, // wire types live in pkg/devbridge; digests never cross the wire
	"DevBridgeSession":                      true,
	"DevBridgeActivity":                     true, // ADR-379 wire observer types live in pkg/devbridge
	"DevBridgeRequestRecord":                true,
	"DevBridgeCredentials":                  true,
	"DevBridgeWebhookReplay":                true,
	"WorkloadUses":                          true, // ADR-20261122191423 wire type is capgrant.Uses in pkg/capgrant
	"EdgeRuleMatchExpr":                     true, // ADR-962 condition type lives in pkg/api/edge_rule_match.go with its compiler
	"ObjectStorageReleaseRequirements":      true, // Bounded prefix map, validated by pkg/api.ValidateObjectStorageRequirements; not a struct.
	"BulkIssueLifecycleAction":              true, // restricted SDK shape of IssueActionRequest for the four supported bulk lifecycle operations
	"QueueReleaseRequirements":              true, // Bounded binding-name map, validated by pkg/api.ValidateQueueReleaseRequirements.
	// ADR-377: evaluator contracts live in pkg/flags; publication metadata
	// lives in pkg/state/feature_flags.go and handler-local request/evidence
	// DTOs in handlers_feature_flags.go and handlers_feature_flag_evidence.go.
	// TestFeatureFlagsSpecContracts checks these actual encoded shapes,
	// including their flattened embedded fields, against the OpenAPI schemas.
	"FlagRule": true, "FlagCondition": true, "FlagLifecycle": true, "FlagLifecycleReport": true, "FlagVariant": true, "ProgressiveRollout": true, "FeatureFlag": true, "FlagsConfig": true,
	"FlagsBundle": true, "FeatureFlagVersion": true, "FlagEvent": true, "FlagEventsRequest": true, "FlagEventsResponse": true, "FlagExperimentCreateRequest": true, "FlagExperiment": true, "FlagExperimentList": true, "FlagExperimentArm": true, "FlagExperimentVariantResult": true, "FlagExperimentResults": true, "FlagExperimentGuardrail": true, "FlagExperimentGuardrailRequest": true, "FlagExperimentGuardrailSetting": true, "FlagExperimentGuardrailSettings": true, "FlagExperimentGuardrailVariant": true, "FlagExperimentGuardrailsRequest": true, "FlagExperimentLatency": true, "FlagExperimentRecommendation": true, "FlagExperimentShipRequest": true, "FlagExperimentShipResponse": true,
	"InsightEventNamesRegistered": true, "RegisterInsightEventNamesRequest": true, "InsightEventPoint": true, "InsightEventSeries": true, "InsightStepRequest": true, "InsightFunnelRequest": true, "InsightFunnelStep": true, "InsightFunnelBreakdown": true, "InsightFunnel": true, "InsightRetentionRequest": true, "InsightRetentionRow": true, "InsightRetention": true, "InsightRequestVariant": true, "InsightRequests": true, "InsightCohortRequest": true, "InsightCohortUpdate": true, "InsightCohort": true, "InsightCohortList": true, "InsightEventsQuery": true, "SavedInsightAlert": true, "SavedInsightRequest": true, "SavedInsight": true, "SavedInsightList": true, "SavedInsightResult": true, "FlagNotificationSettings": true, "FlagNotificationSettingsRequest": true, "FlagEdge": true, "FlagEdgeAction": true, "FlagEdgeRoute": true, "FlagExperimentFunnel": true, "FlagExperimentRetention": true, "FlagExperimentCuped": true, "FlagExperimentComparison": true,
	"FlagExperimentBandit": true, "FlagExperimentBanditArm": true, "FlagExperimentHoldout": true, "FlagExperimentHoldoutReport": true, "FlagExperimentLayer": true, "FlagExperimentLayerList": true, "FlagExperimentLayerRequest": true, "FlagExperimentLayerSlice": true, "FlagExperimentSegment": true, "FlagExperimentSpend": true, "FlagExperimentAISpend": true, "FlagExperimentIssuesSpend": true, "FlagExposure": true, "FlagHoldout": true, "FlagLayer": true, "FlagRolloutMetric": true, "FlagRuleExperiment": true,
	"FlagDecision": true, "FlagEvidence": true,
	// Product analytics release reviews, recoveries, retention follow-ups and
	// dashboards encode pkg/apid/insights and pkg/api values; the insights and
	// apidserver HTTP tests check their encoded shapes.
	"AnalyticsDashboard": true, "AnalyticsDashboardCard": true, "AnalyticsDashboardCreateRequest": true, "AnalyticsDashboardFixRetention": true,
	"AnalyticsDashboardList": true, "AnalyticsDashboardRetentionFollowUp": true, "AnalyticsDashboardRetentionRecoveryTrend": true,
	"AnalyticsDashboardUpdateRequest": true, "AnalyticsReleaseReview": true, "AnalyticsReleaseReviewList": true, "AnalyticsReleaseReviewRequest": true,
	"AnalyticsReleaseReviewSummary": true, "CreateReleaseRecoveryRequest": true, "CreateReleaseRecoveryValidationCohortRequest": true,
	"CreateReleaseRecoveryValidationRequest": true, "FunnelAlertHistoryEntry": true, "FunnelAlertHistoryPage": true, "FunnelAlertReleaseTimeline": true,
	"FunnelAlertSnapshot": true, "FunnelReleaseComparisonEvidence": true, "FunnelReleaseComparisonPending": true, "FunnelReleaseComparisonPreview": true,
	"FunnelReleaseMonitor": true, "FunnelReleaseMonitorResponse": true, "FunnelReleaseMonitorSettings": true, "InsightAccountActivityEvent": true,
	"InsightAccountActivityPage": true, "InsightDropOffCohortSource": true, "InsightEventAccount": true, "InsightEventAccountsPage": true,
	"InsightEventAccountsRequest": true, "InsightEventPathAccount": true, "InsightEventPathAccountsPage": true, "InsightEventPathAccountsRequest": true,
	"InsightEventPathBranch": true, "InsightEventPaths": true, "InsightEventPathsRequest": true, "InsightEventPropertySeries": true,
	"InsightFixValidationCohortSource": true, "InsightFunnelAccount": true, "InsightFunnelAccountEvent": true, "InsightFunnelAccountsPage": true,
	"InsightFunnelAccountsRequest": true, "InsightFunnelCohortComparison": true, "InsightFunnelDropOffPath": true, "InsightFunnelDropOffRequest": true,
	"InsightFunnelDropOffResult": true, "InsightFunnelFollowingEvent": true, "InsightFunnelPeriodComparison": true, "InsightFunnelPeriodRequest": true,
	"InsightFunnelPeriodSegment": true, "InsightFunnelPeriodSegmentCounts": true, "InsightFunnelPeriodSegments": true, "InsightFunnelReleaseComparison": true,
	"InsightFunnelSegmentFilter": true, "InsightFunnelSegmentImpact": true, "InsightFunnelStepTiming": true, "InsightRetentionAccount": true,
	"InsightRetentionAccountsPage": true, "InsightRetentionAccountsRequest": true, "InsightRetentionComparison": true, "InsightRetentionComparisonRequest": true,
	"InsightRetentionFollowUpCohortSource": true, "InsightSavedAccountCohort": true, "InsightSavedAccountCohortFunnel": true,
	"InsightSavedAccountCohortList": true, "InsightSavedAccountCohortRequest": true, "InsightSavedAccountCohortSource": true, "InsightTrendCohort": true,
	"InsightTrendComparison": true, "InsightTrendComparisonRequest": true, "InsightTrendEventPairRequest": true, "InsightTrendPeriodComparison": true,
	"InsightTrendPeriodRequest": true, "InsightTrendPeriodSeries": true, "InsightTrendReleaseComparison": true, "InsightTrendReleaseRequest": true,
	"InsightTrendSettings": true, "ReleaseFunnelDropOffAccountsRequest": true, "ReleaseFunnelDropOffComparison": true, "ReleaseFunnelDropOffRequest": true,
	"ReleaseRecovery": true, "ReleaseRecoveryAccount": true, "ReleaseRecoveryAccountsPage": true, "ReleaseRecoveryCounts": true, "ReleaseRecoveryDetail": true,
	"ReleaseRecoveryList": true, "ReleaseRecoveryOverlapAccount": true, "ReleaseRecoveryProgress": true, "ReleaseRecoveryRetentionEvidence": true,
	"ReleaseRecoveryRetentionGroup": true, "ReleaseRecoveryRetentionSnapshot": true, "ReleaseRecoveryValidation": true,
	"ReleaseRecoveryValidationAssessment": true, "ReleaseRecoveryValidationHistoryEntry": true, "ReleaseRecoveryValidationOption": true,
	"ReleaseRecoveryValidationPeriod": true, "ReleaseRecoveryValidationRetention": true, "ReleaseRecoveryValidationSchedule": true,
	"ReleaseRecoveryValidationSegment": true, "ReleaseRecoveryValidationSegmentCounts": true, "ReleaseRecoveryValidationSegments": true,
	"ReleaseRecoveryValidationSetup": true, "ReleaseRecoveryValidationTarget": true, "ReleaseRetentionAssessment": true, "ReleaseRetentionCapture": true,
	"ReleaseRetentionTarget": true, "RetentionAlertAccount": true, "RetentionAlertAccountsPage": true, "RetentionAlertCohort": true,
	"RetentionAlertFollowUp": true, "RetentionAlertSegment": true, "RetentionAlertSegmentCounts": true, "RetentionAlertSegments": true,
	"RetentionAlertSnapshot": true, "RetentionFollowUpBaseline": true, "RetentionFollowUpProgress": true, "RetentionReleaseAccountsRequest": true,
	"DeploymentTrafficChange": true, "DeploymentTrafficChangeList": true, "InsightFunnelDeploymentComparison": true,
	"FunnelDeploymentComparisonEvidence": true, "FunnelDeploymentComparisonPreview": true,
	"RetentionReleaseEvidence": true, "SaveFunnelReleaseComparisonRequest": true, "SaveReleaseRecoveryRetentionSnapshotRequest": true,
	"SaveRetentionFollowUpRequest": true, "SavedFunnelReleaseComparisonPreview": true, "SavedInsightChannel": true, "SetReleaseRecoveryFixRequest": true,
	"UpdateFeatureFlagsRequest": true, "RollbackFeatureFlagsRequest": true,
	"InspectFeatureFlagRequest": true, "FlagRolloutPromotionRequest": true, "FlagRolloutPromotion": true,
	"FlagRequestEvidence": true, "FlagEvidencePage": true,
	"FlagOutcome": true, "FlagOutcomesResponse": true,
	// Migration preflight verdict level is a typed string, not a struct, so
	// the DTO scanner does not surface it. Same pattern as TriggerKind and
	// ResourceProfile below.
	"PreflightLevel": true,
	// SidecarProbe is a source-compatible Go alias for AppManifestHealthcheck;
	// the underlying fields are checked against the shared schema above.
	"SidecarProbe": true,
	// Status create is decoded into the shared Go request DTO, while the
	// OpenAPI discriminator exposes stricter kind-specific SDK request shapes.
	"AdminStatusIncidentCreateRequest":    true,
	"AdminStatusMaintenanceCreateRequest": true,
	// Delayed-task create is decoded into api.DelayedTaskRequest. The two
	// spec-only variants preserve the exactly-one schedule contract while
	// giving generated SDKs concrete absolute/relative request types instead
	// of the Python generator's untyped Any fallback for inline oneOf arms.
	"DelayedTaskAtRequest":    true,
	"DelayedTaskAfterRequest": true,
	"ChangePlanRequest":       true, // inline {Plan string} in cmd/apid/handlers_ext.go
	"CreateKeyRequest":        true, // inline {Label string} in cmd/apid/handlers_ext.go
	"RateLimitPlain":          true, // documentation-only shape for the authlimiter 429
	"Trace":                   true, // issue #555: gatewayd-public GET /v1/traces/{trace_id} response; gateway-internal type, not a pkg/api DTO
	"TraceSpan":               true, // issue #555: subtree of Trace; gateway-internal type
	"RaiseOverageCapRequest":  true, // issue #561: inline {OverageCapCents *int64} in cmd/apid/handlers_ext.go
	// Issue #757 / ADR-100 — trigger-enum schemas. Each is the
	// typed string from pkg/api/trigger.go (TriggerKind,
	// TriggerRecordState, TriggerRoutedTo, TriggerDeadLetterReason).
	// The DTO scanner walks struct types only; a `type X string`
	// definition isn't a struct, so it doesn't surface as a
	// scanner name. The spec lists each as a standalone schema
	// so SDK callers can `$ref` it from elsewhere; the runtime
	// value is the constant set in pkg/api/trigger.go itself.
	"TriggerKind":             true,
	"TriggerRecordState":      true,
	"TriggerRoutedTo":         true,
	"TriggerDeadLetterReason": true,
	"TemplateView":            true, // issue #961 / Mega-B PR-3: inline {Name, Category, Description string} in cmd/apid/handlers_templates.go
	"TemplateDeploy":          true, // ADR-20261206162856: unexported templateDeploy in pkg/apid/apidserver/handlers_templates.go
	// Issue #757 / ADR-118 — typed string DTOs in pkg/api/trigger.go.
	// Same pattern as TriggerKind above: the DTO scanner walks
	// struct types only; a `type X string` definition isn't a
	// struct so it doesn't surface as a scanner name.
	"FilterCriteriaOp":                   true,
	"KafkaSASLMechanism":                 true,
	"EnvDiffKind":                        true, // ADR-117 PR-C: typed-string discriminator in pkg/api/env_diff.go (scanner only sees *ast.StructType)
	"RequestAnalyticsTelemetryGap":       true, // closed string enum for RequestAnalytics*Response.telemetry_gaps ([]string in pkg/api)
	"ProjectReleaseChangeKind":           true, // Typed-string timeline event kind in pkg/api/project_release_change_timeline.go.
	"ProjectReleaseConfigAdoptionStatus": true, // Typed-string adoption status in pkg/api/project_release_config_adoption.go.
	"ProjectReleaseImpactEvidence":       true, // Typed-string coverage status in pkg/api/project_release_impact.go.
	"ReleaseDiffConfigOrigin":            true, // Typed-string config origin in pkg/api/release_diff.go.
	"ReleasePerformanceCaptureSource":    true, // String enum for the snapshot capture source.
	"ReleasePerformanceEvidenceStatus":   true, // String enum for available snapshot evidence.
	"ResourceProfile":                    true, // Named resource profile is a typed string; the scanner registers struct DTOs only.
	"ServiceBindingPolicy":               true, // Typed-string enum in pkg/api/service_bindings.go; the schema is still part of the wire contract.
	"ServiceBindingTransport":            true, // Typed-string enum in pkg/api/service_bindings.go; the schema is part of the binding transport wire contract.
	"ServiceReliabilityPolicies":         true, // Named map schema for the per-binding policy object.
	"PreviewServiceCallsPolicy":          true, // Typed-string enum in pkg/api/preview_service_calls.go; the schema is still part of the wire contract.
	"ServiceCallerScopes":                true, // Named map DTO; its additionalProperties shape is documented directly in OpenAPI.
	"ProjectInitialSecrets":              true, // Named nested map DTO; request serialization is covered by Go, Node and Python wire tests.
	"ProjectServiceConnections":          true, // Named nested map DTO; connection choices are covered by migration wire and persistence tests.
	"ProjectPublicBuildURLs":             true, // Named nested map; public URL wire and validation coverage.
	"BillingRunExport":                   true, // ADR-1503: enum shared by run and schedule DTOs, which carry it as a string field.
	"BillingRunSources":                  true, // ADR-1503: array enum shared by run and schedule DTOs, which carry it as []string.
	"BillingProvider":                    true, // ADR-1507: enum shared by connection and export DTOs, which carry it as a string field.
	"DebugRouteStartupGroup":             true, // String field validated by api.ValidDebugRouteStartupGroup.
	// Scheduled-work policy structs live in pkg/workpolicy and are embedded
	// in the pkg/api request/response DTOs. This scanner only indexes structs
	// declared directly in pkg/api; request field parity still checks them.
	"SchedulePolicy": true,
	"FailureRule":    true,
	"FailureRules":   true,
	"WorkDecision":   true,
	// deployments.stage_state is served from pkg/state and
	// pkg/apihostingreceipt structs, not pkg/api DTOs.
	// TestSpecComplianceDeploymentStageState checks their fields and enums.
	"DeploymentStageState":          true,
	"DeploymentRetryIntent":         true,
	"DeploymentStageHistoryEntry":   true,
	"DeploymentDependencyGate":      true,
	"DeploymentDependencyPin":       true,
	"DeploymentBuildDependencyGate": true,
	"DeploymentHostingVerification": true,
	"HostingRouteCheckSet":          true,
	"HostingRouteCheckResult":       true,
}

// findRepoRoot walks up from the working directory until it finds a go.mod.
// Returns the directory containing go.mod. Used to anchor the spec path
// regardless of cwd, including when this standalone test runs from its package.
func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for i := 0; i < 16; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found above %s", dir)
		}
		dir = parent
	}
	return "", fmt.Errorf("go.mod not found (walked up 16 levels)")
}

// --- Test entry point ------------------------------------------------------

func TestSpecCompliance(t *testing.T) {
	// Locate the repo root by walking up from this test package until we find
	// a go.mod, rather than assuming a fixed number of parent directories.
	root, err := findRepoRoot()
	if err != nil {
		t.Fatalf("find repo root: %v", err)
	}

	spec, err := loadSpec(filepath.Join(root, "api", "openapi.yaml"))
	if err != nil {
		t.Fatalf("load spec: %v", err)
	}

	t.Run("Routes", func(t *testing.T) {
		testRoutesParity(t, root, spec)
	})
	t.Run("Schemas", func(t *testing.T) {
		testSchemasParity(t, root, spec)
	})
	t.Run("ErrorCodes", func(t *testing.T) {
		testErrorCodesParity(t, root, spec)
	})
	t.Run("EdgeRuleKinds", func(t *testing.T) {
		testEdgeRuleKindsParity(t, root, spec)
	})
}

func TestInternalHostingRoutesRemainPrivate(t *testing.T) {
	// adr: 202610171453 — private routes must not be added to public discovery to satisfy parity.
	root, err := findRepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	spec, err := loadSpec(filepath.Join(root, "api", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	routes, err := scanServerRoutes(filepath.Join(root, "pkg/apid/apidserver", serverSrcPath))
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, route := range routes {
		if strings.Contains(route, " /v1/internal/hosting/") {
			count++
			if !routeExclude[route] {
				t.Errorf("internal hosting route lacks an explicit private exclusion: %s", route)
			}
		}
	}
	if count == 0 {
		t.Fatal("no hosting routes inspected")
	}
	for p := range spec.Paths {
		if p == "/v1/internal/hosting" || strings.HasPrefix(p, "/v1/internal/hosting/") {
			t.Errorf("internal hosting route advertised in public OpenAPI: %s", p)
		}
	}
}

// --- Spec loader -----------------------------------------------------------

// specDoc is a plain Go view of the OpenAPI spec. We decode via map[string]any
// rather than yaml.Node because the YAML we consume is simple (string keys only)
// and Go maps are easier to inspect. The map[interface{}]interface{} complication
// is avoided by forcing the decoder to use string keys.
type specDoc struct {
	// Paths: path -> method -> responses (see below)
	Paths map[string]map[string]map[string]any
	// Schemas: schema name -> { properties: {field: ...} }
	Schemas map[string]map[string]any
	// Responses: status -> {media-type present: true}
	// Merged from per-operation responses + global components.responses
	// (resolved via $ref).
	Responses map[string]map[string]bool
	// componentsResponses: name -> raw response object. Used by
	// Methods() to resolve per-operation $ref entries into the
	// correct media-type list under Responses[status].
	componentsResponses map[string]any
}

func loadSpec(path string) (*specDoc, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// First unmarshal into a generic map; yaml.v3 still produces map[string]any
	// for string keys by default.
	var raw map[string]any
	if err := yaml.Unmarshal(b, &raw); err != nil {
		return nil, err
	}

	d := &specDoc{
		Paths:               map[string]map[string]map[string]any{},
		Schemas:             map[string]map[string]any{},
		Responses:           map[string]map[string]bool{},
		componentsResponses: map[string]any{},
	}

	// Pass 1: collect components.responses so per-operation $ref
	// resolution can use them.
	if comps, ok := raw["components"].(map[string]any); ok {
		if responses, ok := comps["responses"].(map[string]any); ok {
			for name, body := range responses {
				d.componentsResponses[name] = body
			}
		}
	}

	// Pass 2: walk paths and resolve $refs against the now-populated
	// componentsResponses map.
	if paths, ok := raw["paths"].(map[string]any); ok {
		for p, methods := range paths {
			mop, ok := methods.(map[string]any)
			if !ok {
				continue
			}
			d.Methods(p, mop)
		}
	}

	// Pass 3: schemas (used by Schemas parity).
	if comps, ok := raw["components"].(map[string]any); ok {
		if schemas, ok := comps["schemas"].(map[string]any); ok {
			for name, body := range schemas {
				if m, ok := body.(map[string]any); ok {
					d.Schemas[name] = m
				}
			}
		}
	}

	return d, nil
}

// wire methods into Paths and collect responses into Responses.
// Per-operation $ref entries are resolved through components.responses
// so we record the resolved content media types under the numeric
// status key (e.g. Responses["400"]). Without this resolution the
// parity test would only see literal responses, not the named
// ValidationFailed / NotFound / Unauthorized reuse the spec actually
// relies on, and CI would drown in false "no response" errors.
func (d *specDoc) Methods(path string, methods map[string]any) {
	opmap := map[string]map[string]any{}
	for m, op := range methods {
		mm, ok := op.(map[string]any)
		if !ok {
			continue
		}
		opmap[m] = mm
		if resp, ok := mm["responses"].(map[string]any); ok {
			for status, val := range resp {
				collectResponse(status, val, d)
			}
		}
	}
	d.Paths[path] = opmap
}

// collectResponse records the media types for a single per-operation
// response object under d.Responses[status]. The OpenAPI shape is
//
//	'400': { $ref: '#/components/responses/ValidationFailed' }
//
// or inline:
//
//	'200': { content: { 'application/json': {schema: ...} } }
//
// We resolve the $ref against d.componentsResponses so the media
// types get recorded under the numeric status key.
func collectResponse(status string, val any, d *specDoc) {
	mp, ok := val.(map[string]any)
	if !ok {
		return
	}
	if content, ok := mp["content"].(map[string]any); ok {
		recordMedia(status, content, d.Responses)
		return
	}
	if ref, ok := mp["$ref"].(string); ok {
		const prefix = "#/components/responses/"
		if !strings.HasPrefix(ref, prefix) {
			return
		}
		name := ref[len(prefix):]
		body, ok := d.componentsResponses[name].(map[string]any)
		if !ok {
			return
		}
		if content, ok := body["content"].(map[string]any); ok {
			recordMedia(status, content, d.Responses)
		}
	}
}

func recordMedia(status string, content map[string]any, into map[string]map[string]bool) {
	ct, ok := into[status]
	if !ok {
		ct = map[string]bool{}
		into[status] = ct
	}
	for media := range content {
		ct[media] = true
	}
}

// --- Routes parity ---------------------------------------------------------

func testRoutesParity(t *testing.T, root string, spec *specDoc) {
	t.Helper()

	// `serverSrcPath` is the canonical apid route table. After
	// issue #254 / Move 4 PR-2 (gatewayd-internal AppLogsHandler) the
	// `GET /v1/apps/{slug}/logs` route is owned by cmd/gatewayd-internal
	// (ADR-043 + ADR-068 / Tier A7 split: gatewayd-internal is the
	// routing + wake + proxy daemon and imports pkg/scheddgrpc). The
	// scanner therefore walks both daemons' route tables — apid's
	// server.go plus the gatewayd-internal run.go that mounts a
	// `mux.Handle` for customer-facing routes. The AppLogsHandler
	// dispatch is wired via `mux.Handle("GET /v1/apps/{slug}/logs", ...)`
	// in cmd/gatewayd-internal/run.go (moved from cmd/gatewayd/main.go
	// in tier-a7 PR-A); the applogs route is the only route the two
	// daemons share today.
	sources := []string{
		filepath.Join(root, "pkg/apid/apidserver", serverSrcPath),
		filepath.Join(root, "pkg/apid/apidserver", "org_project_routes.go"),
		filepath.Join(root, "pkg/apid/apidserver", "org_postgres_routes.go"),
		filepath.Join(root, "pkg/apid/apidserver", "org_object_routes.go"),
		filepath.Join(root, "pkg/apid/apidserver", "org_queue_routes.go"),
		filepath.Join(root, "pkg/apid/apidserver", "secretgroups_host.go"),   // ADR-20261130214124
		filepath.Join(root, "pkg/apid/apidserver", "secretrotation_host.go"), // ADR-20261205144951
		filepath.Join(root, "pkg/apid/apidserver", "secretsync_host.go"),     // ADR-20261218082208
		filepath.Join(root, "pkg/apid/apidserver", "handlers_issues.go"),
		filepath.Join(root, "pkg/apid/apidserver", "handlers_redis.go"),
		filepath.Join(root, "pkg/apid/apidserver", "issue_browser.go"),
		filepath.Join(root, "pkg/apid/apidserver", "issue_browser_source_maps.go"),
		filepath.Join(root, "pkg/apid/apidserver", "release_notes.go"),           // ADR-20261225190000
		filepath.Join(root, "pkg/apid/apidserver", "visual_check.go"),            // ADR-20261229210000
		filepath.Join(root, "pkg/apid/apidserver", "release_notes_delivery.go"),  // ADR-20261225190000
		filepath.Join(root, "pkg/apid/apidserver", "migration_check.go"),         // ADR-20261227090000
		filepath.Join(root, "pkg/apid/apidserver", "handlers_customer_email.go"), // ADR-20261209094951
		filepath.Join(root, "pkg/apid/apidserver", "customer_support.go"),
		filepath.Join(root, "pkg/apid/apidserver", "support_notifications.go"),
		filepath.Join(root, "cmd/gatewayd-internal", "run.go"),
	}
	var codeRoutes []string
	for _, p := range sources {
		rs, err := scanServerRoutes(p)
		if err != nil {
			t.Fatalf("scan %s: %v", p, err)
		}
		codeRoutes = append(codeRoutes, rs...)
	}
	// Apply exclude list.
	var kept []string
	for _, r := range codeRoutes {
		if routeExclude[r] {
			continue
		}
		const promotionControl = "POST /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/{action}"
		const orgPromotionControl = "POST /v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotions/{promotion}/{action}"
		if r == promotionControl || r == orgPromotionControl {
			actions, err := scanPromotionControlActions(filepath.Join(root, "pkg", "apid", "promotion", "control.go"))
			if err != nil {
				t.Fatalf("scan promotion control actions: %v", err)
			}
			for _, action := range actions {
				kept = append(kept, strings.TrimSuffix(r, "{action}")+action)
			}
			continue
		}
		kept = append(kept, r)
	}
	sort.Strings(kept)

	specRoutes := flattenSpecPaths(spec.Paths)
	// Apply the same exclude list to spec routes (issue #555: the
	// trace route is mounted via a bare /v1/traces/ prefix in
	// gatewayd-public, which the scanner doesn't see — the spec
	// route is real but the code route can't be parsed).
	var specKept []string
	for _, r := range specRoutes {
		if routeExclude[r] {
			continue
		}
		specKept = append(specKept, r)
	}
	sort.Strings(specKept)
	specRoutes = specKept

	// orgProjectMirror serves every /v1/orgs/{organization}/projects/{slug}/...
	// path no organization route registers by dispatching it to the matching
	// /v1/projects/{slug}/... route (projectaccess authorizes the member's role).
	// A documented organization route is in code when its personal route is.
	kept = append(kept, orgProjectMirrorRoutes(kept, specRoutes)...)
	sort.Strings(kept)

	// Both directions: missing in spec, extra in code.
	var missingInSpec, extraInCode []string
	i, j := 0, 0
	for i < len(kept) && j < len(specRoutes) {
		switch {
		case kept[i] == specRoutes[j]:
			i++
			j++
		case kept[i] < specRoutes[j]:
			missingInSpec = append(missingInSpec, kept[i])
			i++
		default:
			extraInCode = append(extraInCode, specRoutes[j])
			j++
		}
	}
	for ; i < len(kept); i++ {
		missingInSpec = append(missingInSpec, kept[i])
	}
	for ; j < len(specRoutes); j++ {
		extraInCode = append(extraInCode, specRoutes[j])
	}

	if len(missingInSpec) > 0 || len(extraInCode) > 0 {
		t.Errorf("route parity failed:")
		for _, r := range missingInSpec {
			t.Errorf("  missing in spec: %s", r)
		}
		for _, r := range extraInCode {
			t.Errorf("  missing in code: %s", r)
		}
	}
}

// orgProjectMirrorRoutes returns the organization project routes in spec that
// no source registers but orgProjectMirror serves through a registered
// personal project route.
func orgProjectMirrorRoutes(code, spec []string) []string {
	const orgPrefix, personalPrefix = "/v1/orgs/{organization}/projects/{slug}/", "/v1/projects/{slug}/"
	registered := make(map[string]bool, len(code))
	for _, r := range code {
		registered[r] = true
	}
	var served []string
	for _, r := range spec {
		method, path, ok := strings.Cut(r, " ")
		rest, isOrg := strings.CutPrefix(path, orgPrefix)
		if !ok || !isOrg || registered[r] {
			continue
		}
		if registered[method+" "+personalPrefix+rest] {
			served = append(served, r)
		}
	}
	return served
}

// scanServerRoutes extracts literal mux registrations and explicit request patterns
// assigned by handlers that dispatch overlapping routes.
func scanServerRoutes(path string) ([]string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	var routes []string
	ast.Inspect(f, func(n ast.Node) bool {
		var pattern ast.Expr
		switch n := n.(type) {
		case *ast.CallExpr:
			sel, ok := n.Fun.(*ast.SelectorExpr)
			if ok && (sel.Sel.Name == "HandleFunc" || sel.Sel.Name == "Handle") && len(n.Args) > 0 {
				pattern = n.Args[0]
			}
		case *ast.AssignStmt:
			if len(n.Lhs) == 1 && len(n.Rhs) == 1 {
				sel, ok := n.Lhs[0].(*ast.SelectorExpr)
				if ok && sel.Sel.Name == "Pattern" {
					pattern = n.Rhs[0]
				}
			}
		}
		lit, ok := pattern.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		s, err := strconvUnquote(lit.Value)
		if err != nil {
			return true
		}
		method, path, ok := strings.Cut(s, " ")
		if ok {
			routes = append(routes, strings.ToUpper(method)+" "+path)
		}
		return true
	})
	return routes, nil
}

func flattenSpecPaths(paths map[string]map[string]map[string]any) []string {
	var out []string
	methods := []string{"get", "post", "put", "patch", "delete", "head", "options"}
	for p, ops := range paths {
		for _, m := range methods {
			if _, ok := ops[m]; ok {
				out = append(out, strings.ToUpper(m)+" "+p)
			}
		}
	}
	return out
}

// strconvUnquote is a minimal unquote that handles the backtick + double-quote
// forms Go uses for raw and interpreted string literals.
func strconvUnquote(s string) (string, error) {
	if len(s) < 2 {
		return "", fmt.Errorf("too short")
	}
	if s[0] == '`' && s[len(s)-1] == '`' {
		return s[1 : len(s)-1], nil
	}
	if s[0] == '"' && s[len(s)-1] == '"' {
		return strconvUnescape(s[1 : len(s)-1])
	}
	return "", fmt.Errorf("unknown quote style: %s", s)
}

func strconvUnescape(s string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' {
			b.WriteByte(c)
			continue
		}
		if i+1 >= len(s) {
			return "", fmt.Errorf("trailing backslash")
		}
		i++
		switch s[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case '\\':
			b.WriteByte('\\')
		case '"':
			b.WriteByte('"')
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String(), nil
}

// --- Schemas parity --------------------------------------------------------

// previewFieldExclude lists preview fields of public DTOs that stay out of
// the spec until launch, by schema and JSON name.
var previewFieldExclude = map[string]map[string]bool{
	// ADR-20261220191127 §4: private marks owner-only reasons, which the
	// tenant's own health route (the public schema) never returns.
	"CustomerHealthReason": {"private": true},
	// ADR-20261027090010 §9 and ADR-20261206154100: agent and sandbox
	// stages are previews behind the agents capability. Sandbox pipelines
	// additionally require an opt-in on apid and schedd.
	"WorkflowSpec":         {"budget": true, "supersession": true, "regression_gate": true, "usage_policy": true},
	"WorkflowStepSpec":     {"agent": true, "team": true, "sandbox": true, "changes": true, "reuse": true},
	"CreateTriggerRequest": {"agent": true},
	"Trigger":              {"agent": true},
	// ADR-20261031100025: labels on apps, databases, crons and jobs, behind the
	// resource-labels capability; the PATCH .../labels routes document them
	// until beta.
	"AppResponse":  {"labels": true},
	"CronResponse": {"labels": true},
	"JobResponse":  {"labels": true},
	// ADR-20261102123523: PR preview databases, behind the preview-databases
	// capability until launch.
	"ManagedPostgresDatabase": {"labels": true, "previews": true, "preview": true},
}

func testSchemasParity(t *testing.T, root string, spec *specDoc) {
	t.Helper()

	files := []string{
		filepath.Join(root, "pkg", "api", "docs_feedback.go"),
		filepath.Join(root, "pkg", "api", "api_sandbox.go"),
		filepath.Join(root, "pkg", "api", "api_sandbox_approval.go"),
		filepath.Join(root, "pkg", "api", "api_sandbox_comparison.go"),
		filepath.Join(root, "pkg", "api", "api_sandbox_run.go"),
		filepath.Join(root, "pkg", "api", "api_sandbox_scenario.go"),
		filepath.Join(root, "pkg", "api", "api_sandbox_suite.go"),
		filepath.Join(root, "pkg", "api", "api_sandbox_webhook_partner.go"),
		filepath.Join(root, "pkg", "api", "app_resources.go"),
		filepath.Join(root, "pkg", "api", "data_api_runtime_connections.go"), // ADR-1730 private runtime reporting.
		filepath.Join(root, "pkg", "api", "data_api_connection_budget.go"),   // ADR-650 read-only shared database planning DTOs.
		filepath.Join(root, "pkg", "api", "data_api_pool_evidence.go"),       // Scoped serving-replica pool evidence for scale previews.
		filepath.Join(root, "pkg", "api", "database_restore_switch_preview.go"),
		filepath.Join(root, "pkg", "api", "postgres_restore_switch_verification.go"),
		filepath.Join(root, "pkg", "api", "postgres_restore_switch_check.go"),
		filepath.Join(root, "pkg", "api", "postgres_app_rehearsal.go"),
		filepath.Join(root, "pkg", "api", "postgres_app_rehearsal_check.go"),
		filepath.Join(root, "pkg", "api", "postgres_app_rehearsal_probe.go"),
		filepath.Join(root, "pkg", "api", "postgres_migration_rehearsal.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_restore_drill_runs.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_restore_drill_schedule.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_recovery.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_recovery_alerts.go"),
		filepath.Join(root, "pkg", "api", "data_api_usage.go"),          // ADR-20261019102108 runtime usage reports and owner views.
		filepath.Join(root, "pkg", "api", "data_api_change_events.go"),  // ADR-20261022121642 runtime change hook publications.
		filepath.Join(root, "pkg", "api", "data_api_access.go"),         // ADR-20261016151947 access settings for live reads without a token.
		filepath.Join(root, "pkg", "api", "data_api_inspection.go"),     // Data API inspection request and response.
		filepath.Join(root, "pkg", "api", "data_api_contract_tasks.go"), // ADR-20261027123814 Data API contract tasks.
		filepath.Join(root, "pkg", "api", "data_api_runtime.go"),        // ADR-20261031095954 runtime served by apid.
		filepath.Join(root, "pkg", "api", "data_api_status.go"),         // ADR-20261022121642 amd 1: Data API status and change hook reports.
		filepath.Join(root, "pkg", "api", "data_api_embeddings.go"),     // ADR-20261129170000 Data API embedding progress reports.
		filepath.Join(root, "pkg", "api", "data_api_webhooks.go"),       // ADR-20261129210000 Data API change rules on app webhooks.
		filepath.Join(root, "pkg", "api", "data_api_mcp.go"),            // ADR-20261129150000 MCP data tools.
		filepath.Join(root, "pkg", "api", "data_api_mcp_agents.go"),     // ADR-20261205134954 agent scopes.
		filepath.Join(root, "pkg", "api", "compose_healthcheck.go"),
		filepath.Join(root, "pkg", "api", "upload_image_archive.go"), // ADR-20261127120000 amendment 1 image base.
		filepath.Join(root, "pkg", "api", "project_local_images.go"), // ADR-20261130140000 Compose local images.
		filepath.Join(root, "pkg", "api", "compose_process.go"),      // ADR-1337 Compose process overrides for prebuilt images.
		filepath.Join(root, "pkg", "api", "compose_resources.go"),    // ADR-20261023120000 Compose deploy resources and replicas.
		filepath.Join(root, "pkg", "api", "secret_files.go"),         // ADR-20261023090000 Compose secrets written to /run/secrets.
		filepath.Join(root, "pkg", "api", "config_files.go"),         // ADR-20261206120000 Compose configs baked into the app layer.
		filepath.Join(root, "pkg", "api", "guest_hosts.go"),          // ADR-20261208090000 Compose hostname and extra_hosts.
		filepath.Join(root, "pkg", "api", "ulimits.go"),              // ADR-20261208170000 Compose ulimits.
		filepath.Join(root, "pkg", "api", "container_options.go"),    // ADR-20261213183620 Compose sysctls, capabilities, shm_size and tmpfs.
		filepath.Join(root, "pkg", "api", "environment_gitops.go"),
		filepath.Join(root, "pkg", "api", "environment_gitops_explanation.go"),
		filepath.Join(root, "pkg", "api", "environment_workload_retirement.go"), // ADR-1331 retained workload retirement and recovery DTO
		filepath.Join(root, "pkg", "api", "environment_gitops_preview.go"),
		filepath.Join(root, "pkg", "api", "environment_gitops_promotion.go"),
		filepath.Join(root, "pkg", "api", "environment_gitops_rollback.go"),
		filepath.Join(root, "pkg", "api", "environment_gitops_releases.go"),
		filepath.Join(root, "pkg", "api", "environment_recovery_retention.go"),
		filepath.Join(root, "pkg", "api", "environment_gitops_notifications.go"),
		filepath.Join(root, "pkg", "api", "environment_definition.go"),
		filepath.Join(root, "pkg", "api", dtoFile),
		filepath.Join(root, "pkg", "api", "support.go"),
		filepath.Join(root, "pkg", "api", "deleted_apps.go"),
		filepath.Join(root, "pkg", "api", "app_health_triage.go"),
		filepath.Join(root, "pkg", "api", "debug_route_discovery.go"),
		filepath.Join(root, "pkg", "api", "deployment_failure.go"),
		filepath.Join(root, "pkg", "api", "deployment_response_check.go"),
		filepath.Join(root, "pkg", "api", "active_production_rollout.go"),
		filepath.Join(root, "pkg", "api", "comparison_canary_abort.go"),
		filepath.Join(root, "pkg", "api", "comparison_canary_advance.go"),
		filepath.Join(root, "pkg", "api", "deployment_check_policy.go"),
		filepath.Join(root, "pkg", "api", "deployment_check_retry.go"),
		filepath.Join(root, "pkg", "api", "deployment_rebuild.go"),
		filepath.Join(root, "pkg", "api", "github_ci_gate.go"),
		filepath.Join(root, "pkg", "api", "github_push_release.go"),
		filepath.Join(root, "pkg", "api", "first_git_preview.go"),
		filepath.Join(root, "pkg", "api", "unfinished.go"),
		filepath.Join(root, "pkg", "api", "first_git_actions.go"),
		filepath.Join(root, "pkg", "api", "first_git_production_tracking.go"),
		filepath.Join(root, "pkg", "api", "github_release_check.go"),
		filepath.Join(root, "pkg", "api", "preview_browser_check.go"),
		filepath.Join(root, "pkg", "api", "preview_browser_fix.go"),
		filepath.Join(root, "pkg", "api", "preview_browser_retry.go"),
		filepath.Join(root, "pkg", "api", "preview_browser_setup.go"),
		filepath.Join(root, "pkg", "api", "preview_build_logs.go"),
		filepath.Join(root, "pkg", "api", "preview_feedback.go"),
		filepath.Join(root, "pkg", "api", "preview_inspection.go"),
		filepath.Join(root, "pkg", "api", "preview_production.go"),
		filepath.Join(root, "pkg", "api", "preview_release_lookup.go"),
		filepath.Join(root, "pkg", "api", "preview_request_evidence.go"),
		filepath.Join(root, "pkg", "api", "preview_route_comparison.go"),
		filepath.Join(root, "pkg", "api", "preview_route_production.go"),
		filepath.Join(root, "pkg", "api", "preview_url_inspection.go"),
		filepath.Join(root, "pkg", "api", "production_replay.go"),
		filepath.Join(root, "pkg", "api", "production_replay_comparison.go"),
		filepath.Join(root, "pkg", "api", "production_replay_draft.go"),
		filepath.Join(root, "pkg", "api", "production_replay_repair.go"),
		filepath.Join(root, "pkg", "api", "production_rollout_history.go"),
		filepath.Join(root, "pkg", "api", "promotion_repair_patch.go"),
		filepath.Join(root, "pkg", "api", "promotion_repair_submission.go"),
		filepath.Join(root, "pkg", "api", "promotion_serving_verification.go"),
		filepath.Join(root, "pkg", "api", "regression_incident.go"),
		filepath.Join(root, "pkg", "api", "release_automation.go"),
		filepath.Join(root, "pkg", "api", "release_evidence.go"),
		filepath.Join(root, "pkg", "api", "release_github_production_check.go"),
		filepath.Join(root, "pkg", "api", "release_open.go"),
		filepath.Join(root, "pkg", "api", "rollout_outcome_webhook.go"),
		filepath.Join(root, "pkg", "api", "preview_configuration.go"),
		filepath.Join(root, "pkg", "api", "preview_fix_tracking.go"),
		filepath.Join(root, "pkg", "api", "preview_reproduction.go"),
		filepath.Join(root, "pkg", "api", "preview_request.go"),
		filepath.Join(root, "pkg", "api", "preview_verification.go"),
		filepath.Join(root, "pkg", "api", "route_recovery.go"),
		filepath.Join(root, "pkg", "api", devBucketsFile),
		filepath.Join(root, "pkg", "api", "mcp_policy.go"),
		filepath.Join(root, "pkg", "api", "mcp_access_fingerprint.go"),
		filepath.Join(root, "pkg", "api", "mcp_admission.go"),
		filepath.Join(root, "pkg", "api", "mcp_admission_history.go"),
		filepath.Join(root, "pkg", "api", "mcp_convergence.go"),
		filepath.Join(root, "pkg", "api", "mcp_catalog_monitor.go"),
		filepath.Join(root, "pkg", "api", "tool_publications.go"),
		filepath.Join(root, "pkg", "api", "task_tool_releases.go"),
		filepath.Join(root, "pkg", "api", "task_tool_source_intents.go"),
		filepath.Join(root, "pkg", "api", "task_tool_binding_verification.go"),
		filepath.Join(root, "pkg", "api", "task_tool_rehearsal.go"),
		filepath.Join(root, "pkg", "api", "task_tool_quarantine.go"),
		filepath.Join(root, "pkg", "api", "task_tool_retirement.go"),
		filepath.Join(root, "pkg", "api", "tool_publication_verification.go"),
		filepath.Join(root, "pkg", "api", "tool_publication_readiness.go"),
		filepath.Join(root, "pkg", "api", "tool_invocations.go"),
		filepath.Join(root, "pkg", "api", "tool_grants.go"),
		filepath.Join(root, "pkg", "api", "tool_connections.go"),
		filepath.Join(root, "pkg", "api", "tool_authorization.go"),
		filepath.Join(root, "pkg", "api", "mcp_catalog_observer.go"),
		filepath.Join(root, "pkg", "api", "mcp_catalog_renewal.go"),
		filepath.Join(root, "pkg", "api", "mcp_connection_health.go"),
		filepath.Join(root, "pkg", "api", "mcp_oauth_retirement.go"),
		filepath.Join(root, "pkg", "api", "mcp_task_compatibility.go"),
		filepath.Join(root, "pkg", "api", "mcp_readiness.go"),
		filepath.Join(root, "pkg", "api", "mcp_readiness_policy_history.go"),
		filepath.Join(root, "pkg", "api", "mcp_readiness_incidents.go"),
		filepath.Join(root, "pkg", "api", "mcp_readiness_maintenance.go"),
		filepath.Join(root, "pkg", "api", "mcp_readiness_notifications.go"),
		filepath.Join(root, "pkg", "api", "mcp_readiness_attention.go"),
		filepath.Join(root, "pkg", "api", "mcp_readiness_reminder_defaults.go"),
		filepath.Join(root, "pkg", "api", "mcp_readiness_pagerduty.go"),
		filepath.Join(root, "pkg", "api", "mcp_readiness_pagerduty_acknowledgements.go"),
		filepath.Join(root, "pkg", "api", "mcp_readiness_fallback.go"),

		filepath.Join(root, "pkg", "api", "event_replay_preview.go"),
		filepath.Join(root, "pkg", "api", "event_routing_impact.go"),
		filepath.Join(root, "pkg", "api", "release_event_recovery.go"),
		filepath.Join(root, "pkg", "api", "release_event_loss_watch.go"),
		filepath.Join(root, "pkg", "api", "release_event_execution_watch.go"),
		filepath.Join(root, "pkg", "api", "release_event_handler_check.go"),
		filepath.Join(root, "pkg", "api", "release_event_routing_impact.go"),
		filepath.Join(root, "pkg", "api", "release_event_routing_recovery.go"),
		filepath.Join(root, "pkg", "api", "release_event_routing_recovery_status.go"),
		filepath.Join(root, "pkg", "api", "release_event_routing_retry_batch.go"),
		filepath.Join(root, "pkg", "api", "release_event_routing_receipt_watch.go"),
		filepath.Join(root, "pkg", "api", eventReplayBackfillFile),
		filepath.Join(root, "pkg", "api", "event_circuit_breaker.go"),
		filepath.Join(root, "pkg", "api", "event_consumer_execution_health.go"),
		filepath.Join(root, "pkg", "api", "event_consumer_delivery_health.go"),
		filepath.Join(root, "pkg", "api", "event_recipient_blocker.go"),
		filepath.Join(root, "pkg", "api", "event_consumer_health.go"),
		filepath.Join(root, "pkg", "api", "event_recovery.go"),
		filepath.Join(root, "pkg", "api", "event_workflow_recovery.go"),
		filepath.Join(root, "pkg", "api", "workflow_run_recovery.go"),
		filepath.Join(root, "pkg", "api", "workflow_initial_recovery.go"),
		filepath.Join(root, "pkg", "api", "workflow_initial_review.go"),
		filepath.Join(root, "pkg", "api", "workflow_initial_evidence.go"),
		filepath.Join(root, "pkg", "api", "workflow_retry_evidence.go"),
		filepath.Join(root, "pkg", "api", "event_recovery_health.go"),
		filepath.Join(root, "pkg", "api", "event_recovery_history.go"),
		filepath.Join(root, "pkg", "api", "workflow_recovery_policy.go"),
		filepath.Join(root, "pkg", "api", "workflow_recovery_policy_change.go"),
		filepath.Join(root, "pkg", "api", "workflow_recovery_initial_policy_change.go"),
		filepath.Join(root, "pkg", "api", "workflow_recovery_policy_evaluation.go"),
		filepath.Join(root, "pkg", "api", "workflow_recovery_health.go"),
		filepath.Join(root, "pkg", "api", "workflow_recovery_health_alerts.go"),
		filepath.Join(root, "pkg", "api", "workflow_recovery_history.go"),
		filepath.Join(root, "pkg", "api", "workflow_recovery_report.go"),
		filepath.Join(root, "pkg", "api", "workflow_recovery_overview.go"),
		filepath.Join(root, "pkg", "api", "workflow_recovery_polling_alert.go"),
		filepath.Join(root, "pkg", "api", "event_recovery_list.go"),
		filepath.Join(root, "pkg", "api", "event_recovery_notifications.go"),
		filepath.Join(root, "pkg", "api", "event_recovery_preflight.go"),
		filepath.Join(root, "pkg", "api", "event_retention.go"),
		filepath.Join(root, "pkg", "api", "event_routing_retry_policy.go"),
		filepath.Join(root, "pkg", "api", "event_acknowledgment.go"),
		filepath.Join(root, "pkg", "api", "event_schema_rollout.go"),
		filepath.Join(root, "pkg", "api", "event_schema_versions.go"),
		filepath.Join(root, "pkg", "api", "event_subscription_control.go"),
		filepath.Join(root, "pkg", "api", "event_subscription_rate.go"),
		filepath.Join(root, "pkg", "api", "event_subscription_rate_preview.go"),
		filepath.Join(root, "pkg", "api", "event_subscription_pending_summary.go"),
		filepath.Join(root, "pkg", "api", "event_subscription_deadline_window.go"),
		filepath.Join(root, "pkg", "api", "event_subscription_deadlines.go"),
		filepath.Join(root, "pkg", "api", "workflow_event_replay_preview.go"),
		filepath.Join(root, "pkg", "api", "app_operational_summary.go"),
		filepath.Join(root, "pkg", "api", "app_forks.go"),       // ADR-732 production forks
		filepath.Join(root, "pkg", "api", "app_fork_execs.go"),  // ADR-732 fork exec
		filepath.Join(root, "pkg", "api", "crash_snapshots.go"), // ADR-733 crash snapshots
		filepath.Join(root, "pkg", "api", "worker_recovery.go"),
		filepath.Join(root, "pkg", "api", "commit.go"),
		filepath.Join(root, "pkg", "api", "issues.go"),
		filepath.Join(root, "pkg", "api", "issue_browser.go"),
		filepath.Join(root, "pkg", "api", "issue_browser_source_maps.go"),
		filepath.Join(root, "pkg", "api", "issue_frequency_alerts.go"),
		filepath.Join(root, "pkg", "api", "issue_compound_alerts.go"),
		filepath.Join(root, "pkg", "api", "issue_lifecycle_alerts.go"),
		filepath.Join(root, "pkg", "api", "issue_context.go"),
		filepath.Join(root, "pkg", "api", "issue_source_maps.go"),
		filepath.Join(root, "pkg", "api", "issue_triage.go"),
		filepath.Join(root, "pkg", "api", "issue_saved_views.go"),
		filepath.Join(root, "pkg", "api", "issue_teams.go"),
		filepath.Join(root, "pkg", "api", "issue_tracker_links.go"),
		filepath.Join(root, "pkg", "api", "issue_tracker_native.go"),
		filepath.Join(root, "pkg", "api", "issue_tracker_create_native.go"),
		filepath.Join(root, "pkg", "api", "issue_tracker_auto_sync.go"),
		filepath.Join(root, "pkg", "api", "issue_tracker_linear_connection.go"),
		filepath.Join(root, "pkg", "api", "issue_tracker_linear_create_native.go"),
		filepath.Join(root, "pkg", "api", "issue_tracker_linear_native.go"),

		filepath.Join(root, "pkg", "api", "service_bindings.go"),
		filepath.Join(root, "pkg", "api", "object_storage.go"),
		filepath.Join(root, "pkg", "api", "object_derive.go"),
		filepath.Join(root, "pkg", "api", "object_versions.go"),
		filepath.Join(root, "pkg", "api", "job_prefix_runs.go"), // jobs over a bucket prefix (ADR-20261211103408)
		filepath.Join(root, "pkg", "api", "durable_entities.go"),
		filepath.Join(root, "pkg", "api", "durable_entity_inspection.go"),
		filepath.Join(root, "pkg", "api", "durable_entity_recovery.go"),
		filepath.Join(root, "pkg", "api", "durable_entity_export.go"),
		filepath.Join(root, "pkg", "api", "durable_entity_backups.go"),
		filepath.Join(root, "pkg", "api", "durable_entity_validator_deployment.go"),
		filepath.Join(root, "pkg", "api", "deployment_configuration.go"),
		filepath.Join(root, "pkg", "api", "project_submission.go"),
		filepath.Join(root, "pkg", "api", "project_safe_release.go"),
		filepath.Join(root, "pkg", "api", "project_release_configuration.go"),
		filepath.Join(root, "pkg", "api", "project_release_command.go"),
		filepath.Join(root, "pkg", "api", "project_release_start.go"), // ADR-20261223170000 first production release.
		filepath.Join(root, "pkg", "api", "project_release_worker.go"),
		filepath.Join(root, "pkg", "api", "project_release_additions.go"),
		filepath.Join(root, "pkg", "api", "project_release_control.go"),
		filepath.Join(root, "pkg", "api", "project_release_secrets.go"),
		filepath.Join(root, "pkg", "api", "project_release_stabilization.go"),
		filepath.Join(root, "pkg", "api", "project_migration_recovery.go"),
		filepath.Join(root, "pkg", "api", "project_promotion_admission.go"),
		filepath.Join(root, "pkg", "api", "project_promotion_control.go"),
		filepath.Join(root, "pkg", "api", "project_promotion_health.go"),
		filepath.Join(root, "pkg", "api", "project_promotion_migration_recovery.go"),
		filepath.Join(root, "pkg", "api", "project_promotion_postgres_recovery.go"),
		filepath.Join(root, "pkg", "api", "project_promotion_postgres_backup_policy.go"),
		filepath.Join(root, "pkg", "api", "project_promotion_postgres_schema.go"),
		filepath.Join(root, "pkg", "api", "project_promotion_postgres_writer.go"),
		filepath.Join(root, "pkg", "api", "project_promotion_secrets.go"),
		filepath.Join(root, "pkg", "api", "deployment_readiness.go"),
		filepath.Join(root, "pkg", "api", "domain_readiness.go"),
		filepath.Join(root, "pkg", "api", "domain_plan.go"),
		filepath.Join(root, "pkg", "api", "object_encryption_capabilities.go"),
		filepath.Join(root, "pkg", "api", "object_encryption.go"),
		filepath.Join(root, "pkg", "api", "object_lock.go"),
		filepath.Join(root, "pkg", "api", "object_bucket_object_lock.go"),
		filepath.Join(root, "pkg", "api", "object_version_protection.go"),
		filepath.Join(root, "pkg", "api", "object_write_protection.go"),
		filepath.Join(root, "pkg", "api", "object_bucket_versioning.go"),
		filepath.Join(root, "pkg", "api", "object_bucket_cors.go"),
		filepath.Join(root, "pkg", "api", "object_bucket_encryption.go"),
		filepath.Join(root, "pkg", "api", "object_s3_copy_sources.go"),
		filepath.Join(root, "pkg", "api", "object_lifecycle.go"),
		filepath.Join(root, "pkg", "api", "object_notifications.go"),
		filepath.Join(root, "pkg", "api", "object_compute_triggers.go"),
		filepath.Join(root, "pkg", "api", "object_version_delete.go"),
		filepath.Join(root, "pkg", "api", "object_deletion.go"),
		filepath.Join(root, "pkg", "api", "object_tagging.go"),
		filepath.Join(root, "pkg", "api", "object_write_receipts.go"),
		filepath.Join(root, "pkg", "api", "object_capacity_reconciliation.go"),
		filepath.Join(root, "pkg", "api", "object_storage_usage.go"),
		filepath.Join(root, "pkg", "api", workflowFile),
		filepath.Join(root, "pkg", "api", "workflow_code.go"), // ADR-20261021204307 code-first workflow spec
		filepath.Join(root, "pkg", "api", "workflow_schedules.go"),
		filepath.Join(root, "pkg", "api", "workflow_queued_cancel.go"),
		filepath.Join(root, "pkg", "api", "stored_workflows.go"),
		filepath.Join(root, "pkg", "api", "stored_workflow_simulation.go"),
		filepath.Join(root, "pkg", "api", "stored_workflow_check_evidence.go"),
		filepath.Join(root, "pkg", "api", "stored_workflow_publish_checks.go"),
		filepath.Join(root, "pkg", "api", "stored_workflow_tests.go"),
		filepath.Join(root, "pkg", "api", "stored_workflow_live.go"),
		filepath.Join(root, "pkg", "api", "stored_workflow_live_baselines.go"),
		filepath.Join(root, "pkg", "api", "stored_workflow_live_baseline_listing.go"),
		filepath.Join(root, "pkg", "api", "stored_workflow_live_baseline_retirement.go"),

		filepath.Join(root, "pkg", "api", "stored_workflow_live_suites.go"),
		filepath.Join(root, "pkg", "api", "stored_workflow_live_suite_execution.go"),
		filepath.Join(root, "pkg", "api", "stored_workflow_live_suite_comparison.go"),
		filepath.Join(root, "pkg", "api", "stored_workflow_failure_policy.go"),
		filepath.Join(root, "pkg", "api", "workflow_outbound.go"),
		filepath.Join(root, "pkg", "api", "workflow_guard.go"),
		filepath.Join(root, "pkg", "api", "workflow_join.go"),
		filepath.Join(root, "pkg", "api", "workflow_foreach.go"),
		filepath.Join(root, "pkg", "api", "workflow_resume.go"),
		filepath.Join(root, "pkg", "api", "workflow_diagnostics.go"),
		filepath.Join(root, "pkg", "api", "workflow_schedule_preview.go"),
		filepath.Join(root, "pkg", "api", secretsFile),
		filepath.Join(root, "pkg", "api", "secret_references.go"),
		filepath.Join(root, "pkg", "api", envFile),
		filepath.Join(root, "pkg", "api", registryFile),
		filepath.Join(root, "pkg", "api", alertsFile),
		filepath.Join(root, "pkg", "api", "alert_anomaly_evaluation.go"),
		filepath.Join(root, "pkg", "api", alertsDeliveryFile),
		filepath.Join(root, "pkg", "api", alertsPresetsFile),
		filepath.Join(root, "pkg", "api", "notification_channels.go"), // ADR-749 channel DTOs
		filepath.Join(root, "pkg", "api", "slos.go"),                  // ADR-747 customer SLO DTOs
		filepath.Join(root, "pkg", "api", "synthetic_checks.go"),      // ADR-748 synthetic check DTOs
		filepath.Join(root, "pkg", "api", "app_protection.go"),        // ADR-20261116120000 protection DTOs
		filepath.Join(root, "pkg", "api", manifestFile),
		filepath.Join(root, "pkg", "api", "profiles.go"), // ADR-819
		filepath.Join(root, "pkg", "api", "profile_investigations.go"),
		filepath.Join(root, "pkg", "api", "profile_captures.go"), // ADR-1155
		filepath.Join(root, "pkg", "api", "profile_regressions.go"),
		filepath.Join(root, "pkg", "api", "profile_deployment_checks.go"),
		filepath.Join(root, "pkg", "api", "profile_attribution.go"),
		filepath.Join(root, "pkg", "api", "profile_canary_gate.go"),
		filepath.Join(root, "pkg", "api", "profile_periodic_checks.go"),
		filepath.Join(root, "pkg", "api", "profile_routes.go"),
		filepath.Join(root, "pkg", "api", "profile_route_regressions.go"),
		filepath.Join(root, "pkg", "api", "profile_route_labels.go"),
		filepath.Join(root, "pkg", "api", "profile_request_mix.go"),
		filepath.Join(root, "pkg", "api", "profile_alerts.go"),
		filepath.Join(root, "pkg", "api", "edge_protection.go"),                 // edge-protection summary (ADR-831 WAF section)
		filepath.Join(root, "pkg", "api", "edge_rule_validate_params.go"),       // kind=validate parameter schemas
		filepath.Join(root, "pkg", "api", "edge_rule_waf.go"),                   // kind=waf action (ADR-831)
		filepath.Join(root, "pkg", "api", "edge_waf_review.go"),                 // WAF false-positive review (ADR-831 amendment 13)
		filepath.Join(root, "pkg", "api", "edge_waf_field_exclusion.go"),        // WAF field exclusions (ADR-831 amendment 30)
		filepath.Join(root, "pkg", "api", "edge_waf_emergency_app.go"),          // WAF emergency rules an app sees (ADR-20261202210153)
		filepath.Join(root, "pkg", "api", "edge_rule_recipe_suggestion_dto.go"), // suggested protections (ADR-20261020105000)
		filepath.Join(root, "pkg", "api", "edge_rule_challenge.go"),             // kind=challenge action (ADR-831)
		filepath.Join(root, "pkg", "api", "edge_attack_mode.go"),                // attack mode (ADR-20261021220456)
		filepath.Join(root, "pkg", "api", "edge_rule_penalty.go"),               // rule penalty box (ADR-20261022105846)
		filepath.Join(root, "pkg", "api", "conditions.go"),                      // resource conditions (ADR-20261030151810)
		filepath.Join(root, "pkg", "api", "postgres_changes.go"),                // Postgres change workers (ADR-20261112140000)
		filepath.Join(root, "pkg", "api", "app_egress_blocked.go"),              // an app's blocked outbound connections
		filepath.Join(root, "pkg", "api", "environment_changes.go"),             // changes held in protected environments (ADR-20261205155648)
		filepath.Join(root, "pkg", "api", cliauthFile),
		filepath.Join(root, "pkg", "api", "browser_approvals.go"),
		filepath.Join(root, "pkg", "api", "source_review.go"),
		filepath.Join(root, "pkg", "api", "scoped_telemetry.go"),
		filepath.Join(root, "pkg", "api", "environment_route_budgets.go"),
		filepath.Join(root, "pkg", "api", "deployment_promotion_receipts.go"),
		filepath.Join(root, "pkg", "api", "environment_promotion_receipts.go"), // ADR-20261105153007
		filepath.Join(root, "pkg", "api", "environment_rollback_receipts.go"),  // ADR-20261105102920
		filepath.Join(root, "pkg", "api", "service_abort_attempts.go"),         // ADR-20261104144000
		filepath.Join(root, "pkg", "api", "environment_route_budget_receipts.go"),
		filepath.Join(root, "pkg", "api", mfaFile),
		filepath.Join(root, "pkg", "api", sessionsFile),
		filepath.Join(root, "pkg", "api", errorsFile),
		filepath.Join(root, "pkg", "api", wakeTLFile),
		filepath.Join(root, "pkg", "api", sidecarTimelineFile),
		filepath.Join(root, "pkg", "api", orgsFile),
		filepath.Join(root, "pkg", "api", "account_profile.go"), // ADR-20261107103000 account flow DTOs
		filepath.Join(root, "pkg", "api", "unclaimed.go"),       // ADR-20261124080000 anonymous deploy + claim DTOs
		filepath.Join(root, "pkg", "api", orgBillingFile),
		filepath.Join(root, "pkg", "api", "org_queues.go"),
		filepath.Join(root, "pkg", "api", scanFile),
		filepath.Join(root, "pkg", "api", webhooksFile),
		filepath.Join(root, "pkg", "api", inboundWebhooksFile),
		filepath.Join(root, "pkg", "api", "workflow_webhooks.go"),
		filepath.Join(root, "pkg", "api", realtimeFile),
		filepath.Join(root, "pkg", "api", "realtime_access.go"),
		filepath.Join(root, "pkg", "api", "realtime_tickets.go"),
		filepath.Join(root, "pkg", "api", "realtime_usage.go"),
		filepath.Join(root, "pkg", "api", "realtime_release_sdk_models.go"),
		filepath.Join(root, "pkg", "api", "realtime_push.go"),
		filepath.Join(root, "pkg", "api", "realtime_push_preferences.go"),
		filepath.Join(root, "pkg", "api", "realtime_schedules.go"),
		filepath.Join(root, "pkg", "api", "realtime_signals.go"),
		filepath.Join(root, "pkg", "api", "realtime_reducers.go"),
		filepath.Join(root, "pkg", "api", "realtime_schemas.go"),
		filepath.Join(root, "pkg", "api", "realtime_mutations.go"),
		filepath.Join(root, "pkg", "api", "realtime_read_progress.go"),
		filepath.Join(root, "pkg", "api", logDrainsFile),
		filepath.Join(root, "pkg", "api", billingFile),
		filepath.Join(root, "pkg", "api", "financial.go"),
		filepath.Join(root, "pkg", "api", diffFile),
		filepath.Join(root, "pkg", "api", upstreamsFile),
		filepath.Join(root, "pkg", "api", triggerFile),
		filepath.Join(root, "pkg", "api", oidcFile),
		filepath.Join(root, "pkg", "api", envDiffFile),
		filepath.Join(root, "pkg", "api", operatorConfigFile),
		filepath.Join(root, "pkg", "api", operatorPlatformFlagsFile), // ADR-1700 — platform flags
		filepath.Join(root, "pkg", "api", "previews.go"),             // ADR 20261021080640 — self-serve previews
		filepath.Join(root, "pkg", "api", obsFile),
		filepath.Join(root, "pkg", "api", "obs_triage.go"),
		filepath.Join(root, "pkg", "api", "obs_triage_history.go"),
		filepath.Join(root, "pkg", "api", "obs_workload.go"),
		filepath.Join(root, "pkg", "api", "obs_response_times.go"),
		filepath.Join(root, "pkg", "api", "obs_recurrence.go"),
		filepath.Join(root, "pkg", "api", "obs_collection_history.go"),
		filepath.Join(root, "pkg", "api", "obs_notifications.go"),
		filepath.Join(root, "pkg", "api", "obs_serving_health.go"),
		filepath.Join(root, "pkg", "api", "obs_serving_probe_notifications.go"),
		filepath.Join(root, "pkg", "api", "obs_rule_health.go"),
		filepath.Join(root, "pkg", "api", "obs_rule_coverage.go"),
		filepath.Join(root, "pkg", "api", "obs_recording_coverage.go"),
		filepath.Join(root, "pkg", "api", "obs_input_health.go"),
		filepath.Join(root, "pkg", "api", "obs_wake.go"),
		filepath.Join(root, "pkg", "api", corsPresetsFile),
		filepath.Join(root, "pkg", "api", aiModelsFile),
		filepath.Join(root, "pkg", "api", canaryCustomStageFile),
		filepath.Join(root, "pkg", "api", uploadSessionFile),
		filepath.Join(root, "pkg", "api", managedPostgresFile),
		filepath.Join(root, "pkg", "api", "managed_postgres_recovery_region.go"),
		filepath.Join(root, "pkg", "api", envBatchFile),
		filepath.Join(root, "pkg", "api", "app_scaling.go"), // ADR-20261104104521
		filepath.Join(root, "pkg", "api", agentInspectionFile),
		filepath.Join(root, "pkg", "api", "app_resource_inventory.go"),
		filepath.Join(root, "pkg", "api", "data_pipelines.go"),
		filepath.Join(root, "pkg", "api", "data_pipeline_serving.go"),
		filepath.Join(root, "pkg", "api", "data_pipeline_evolution.go"),
		filepath.Join(root, "pkg", "api", "data_pipeline_operations.go"),
		filepath.Join(root, "pkg", "api", "data_pipeline_freshness.go"),
		filepath.Join(root, "pkg", "api", "data_pipeline_setups.go"),
		filepath.Join(root, "pkg", "api", "data_pipeline_indexes.go"),
		filepath.Join(root, "pkg", "api", "data_connection_checks.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_diagnostics.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_table_health.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_binding_timeouts.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_backup_refresh.go"),
		filepath.Join(root, "pkg", "api", "postgres_migration_traffic_budget.go"),
		filepath.Join(root, "pkg", "api", "postgres_migration_traffic_coverage.go"),
		filepath.Join(root, "pkg", "api", "postgres_migration_traffic_setup.go"),
		filepath.Join(root, "pkg", "api", "postgres_migration_traffic_workload.go"),
		filepath.Join(root, "pkg", "api", "postgres_migration_writers.go"),
		filepath.Join(root, "pkg", "api", "postgres_promotion_capture_history.go"),
		filepath.Join(root, "pkg", "api", "postgres_promotion_capture_readiness.go"),
		filepath.Join(root, "pkg", "api", "postgres_promotion_query_alert.go"),
		filepath.Join(root, "pkg", "api", "postgres_promotion_query_alert_preview.go"),
		filepath.Join(root, "pkg", "api", "postgres_promotion_query_capture.go"),
		filepath.Join(root, "pkg", "api", "postgres_promotion_timeline.go"),
		filepath.Join(root, "pkg", "api", "postgres_promotion_verification.go"),
		filepath.Join(root, "pkg", "api", "project_backup_schedule_change.go"),
		filepath.Join(root, "pkg", "api", "project_backup_schedule_first_run.go"),
		filepath.Join(root, "pkg", "api", "project_backup_schedule_first_run_follow_up.go"),
		filepath.Join(root, "pkg", "api", "project_backup_schedule_first_run_webhook.go"),
		filepath.Join(root, "pkg", "api", "project_backup_schedule_history.go"),
		filepath.Join(root, "pkg", "api", "project_backup_schedule_impact.go"),
		filepath.Join(root, "pkg", "api", "project_backup_schedule_issues.go"),
		filepath.Join(root, "pkg", "api", "project_backup_schedule_pending_diagnostics.go"),
		filepath.Join(root, "pkg", "api", "project_backup_schedule_promotion_recheck.go"),
		filepath.Join(root, "pkg", "api", "project_backup_schedule_recommendations.go"),
		filepath.Join(root, "pkg", "api", "project_backup_schedule_recovery.go"),
		filepath.Join(root, "pkg", "api", "project_backup_schedule_recovery_next_step.go"),
		filepath.Join(root, "pkg", "api", "project_backup_schedule_recovery_status.go"),
		filepath.Join(root, "pkg", "api", "project_environment_backup_alert.go"),
		filepath.Join(root, "pkg", "api", "project_environment_backup_alert_list.go"),
		filepath.Join(root, "pkg", "api", "project_environment_backup_batch.go"),
		filepath.Join(root, "pkg", "api", "project_environment_backup_batch_follow_up.go"),
		filepath.Join(root, "pkg", "api", "project_environment_backup_batch_progress.go"),
		filepath.Join(root, "pkg", "api", "project_environment_backup_completion_forecast.go"),
		filepath.Join(root, "pkg", "api", "project_environment_backup_coverage.go"),
		filepath.Join(root, "pkg", "api", "project_environment_backup_refresh.go"),
		filepath.Join(root, "pkg", "api", "project_environment_backup_schedule_preview.go"),
		filepath.Join(root, "pkg", "api", "project_environment_backup_schedule_timing.go"),
		filepath.Join(root, "pkg", "api", "project_environment_backup_steps.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_backup_schedule.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_error_history.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_restore_drill.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_upgrade_rehearsal.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_autovacuum.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_sessions.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_capabilities.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_resize.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_compute_policy.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_usage_import.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_accounting_reconciliation.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_activity.go"), // ADR-20261125231222: why a database is awake
		filepath.Join(root, "pkg", "api", openapiContractFile),
		filepath.Join(root, "pkg", "api", executionsFile),
		filepath.Join(root, "pkg", "api", executionWorkflowManagedFile),
		filepath.Join(root, "pkg", "api", executionPipelineFile),
		filepath.Join(root, "pkg", "api", "execution_pipeline_completion.go"),
		filepath.Join(root, "pkg", "api", "execution_pipeline_progress.go"),
		filepath.Join(root, "pkg", "api", executionCapabilitiesFile),
		filepath.Join(root, "pkg", "api", "execution_files.go"),
		filepath.Join(root, "pkg", "api", "agent_execution_files.go"),
		filepath.Join(root, "pkg", "api", "execution_contracts.go"),
		filepath.Join(root, "pkg", "api", "execution_tasks.go"),
		filepath.Join(root, "pkg", "api", "run_controls.go"),
		filepath.Join(root, "pkg", "api", "run_artifact_deliveries.go"),
		filepath.Join(root, "pkg", "api", "execution_environments.go"),
		filepath.Join(root, "pkg", "api", "execution_environment_diagnostics.go"),
		filepath.Join(root, "pkg", "api", executionArtifactGrantsFile),
		filepath.Join(root, "pkg", "api", appTasksFile),
		filepath.Join(root, "pkg", "api", imageRunsFile),
		filepath.Join(root, "pkg", "api", projectsFile),
		filepath.Join(root, "pkg", "api", "project_environment_clones.go"),   // ADR-590
		filepath.Join(root, "pkg", "api", "project_environment_branches.go"), // ADR-20261031193635
		filepath.Join(root, "pkg", "api", "project_environment_queues.go"),
		filepath.Join(root, "pkg", "api", "project_environment_secrets.go"), // ADR-1139
		filepath.Join(root, "pkg", "api", "secret_groups.go"),               // ADR-20261130214124
		filepath.Join(root, "pkg", "api", "customer_email.go"),              // ADR-20261209094951
		filepath.Join(root, "pkg", "api", "secret_rotation.go"),             // ADR-20261205144951
		filepath.Join(root, "pkg", "api", "secret_group_links.go"),          // ADR-20261130214124
		filepath.Join(root, "pkg", "api", "secret_sync.go"),                 // ADR-20261218082208
		filepath.Join(root, "pkg", "api", "secret_group_versions.go"),       // ADR-20261130214124
		filepath.Join(root, "pkg", "api", "project_release_bindings.go"),
		filepath.Join(root, "pkg", "api", "project_release_staging.go"),
		filepath.Join(root, "pkg", "api", "queue_binding_canary.go"),
		filepath.Join(root, "pkg", "api", "binding_verification_run.go"),
		filepath.Join(root, "pkg", "api", "migration_verification.go"),
		filepath.Join(root, "pkg", "api", "migration_connections.go"),
		filepath.Join(root, "pkg", "api", "public_build_urls.go"),
		filepath.Join(root, "pkg", "api", "migration_cutover.go"),
		filepath.Join(root, "pkg", "api", "project_migration.go"),
		filepath.Join(root, "pkg", "api", "binding_verification_run_list.go"),
		filepath.Join(root, "pkg", "api", "binding_verification_qualification.go"),
		filepath.Join(root, "pkg", "api", "binding_verification_review.go"),
		filepath.Join(root, "pkg", "api", "restored_object_probe.go"),
		filepath.Join(root, "pkg", "api", "binding_verification_diagnostics.go"),
		filepath.Join(root, "pkg", "api", "project_binding_verification_run.go"),
		filepath.Join(root, "pkg", "api", devSyncFile),
		filepath.Join(root, "pkg", "api", "dev_bridge.go"),
		filepath.Join(root, "pkg", "api", "tracing.go"), // ADR-958 — zero-config guest tracing manifest DTO
		filepath.Join(root, "pkg", "api", privateNetworkFile),
		filepath.Join(root, "pkg", "api", queueBindingFile),
		filepath.Join(root, "pkg", "api", "queue_leases.go"), // ADR-1140 pull-lease DTOs
		filepath.Join(root, "pkg", "api", "binding_inventory.go"),
		filepath.Join(root, "pkg", "api", "service_binding_explanation.go"),
		filepath.Join(root, "pkg", "api", "managed_service_probe.go"),
		filepath.Join(root, "pkg", "api", "binding_release_policy.go"),
		filepath.Join(root, "pkg", "api", "rollout_recovery.go"),
		filepath.Join(root, "pkg", "api", "service_rollout_bindings.go"),
		filepath.Join(root, "pkg", "api", "checked_rollback.go"),
		filepath.Join(root, "pkg", "api", "app_rollback_targets.go"),
		filepath.Join(root, "pkg", "api", "app_rollback_undo.go"),
		filepath.Join(root, "pkg", "api", "database_switch_verification.go"),
		filepath.Join(root, "pkg", "api", "rollback_health.go"),
		filepath.Join(root, "pkg", "api", "rollback_live_traffic.go"),
		filepath.Join(root, "pkg", "api", "rollback_pre_cutover.go"),
		filepath.Join(root, "pkg", "api", "rollback_routing.go"),
		filepath.Join(root, "pkg", "api", "rollback_stage.go"),
		filepath.Join(root, "pkg", "api", "rollback_stage_comparison.go"),
		filepath.Join(root, "pkg", "api", "cache_check.go"),
		filepath.Join(root, "pkg", "api", "cache_preflight.go"),
		filepath.Join(root, "pkg", "api", "cache_refresh.go"),
		filepath.Join(root, "pkg", "api", "cache_inspect.go"),
		filepath.Join(root, "pkg", "api", "cache_saved_checks.go"),
		filepath.Join(root, "pkg", "api", "project_rollback_operations.go"),
		filepath.Join(root, "pkg", "api", "alert_rollbacks.go"),
		filepath.Join(root, "pkg", "api", "binding_application_adoption.go"),
		filepath.Join(root, "pkg", "api", outboundBindingsFile),
		filepath.Join(root, "pkg", "api", "outbound_ai.go"),            // ADR-990/991 AI gateway prices, routes, guardrails, keys, alerts and request log
		filepath.Join(root, "pkg", "api", "outbound_ai_canary.go"),     // ADR-1340 model canaries
		filepath.Join(root, "pkg", "api", "outbound_ai_moderation.go"), // ADR-1340 moderation checks
		filepath.Join(root, "pkg", "api", "outbound_ai_evaluations.go"),
		filepath.Join(root, "pkg", "api", "outbound_ai_access_tokens.go"),
		filepath.Join(root, "pkg", "api", "outbound_ai_tags.go"),           // ADR-1436 usage tags and tag limits
		filepath.Join(root, "pkg", "api", "outbound_ai_traces.go"),         // ADR 20261020202035 AI traces
		filepath.Join(root, "pkg", "api", "outbound_ai_quality.go"),        // ADR 20261021171712 quality signals
		filepath.Join(root, "pkg", "api", "outbound_ai_deployments.go"),    // ADR 20261022153155 AI calls by deployment
		filepath.Join(root, "pkg", "api", "outbound_ai_semantic_cache.go"), // ADR 20261112194947 semantic cache
		filepath.Join(root, "pkg", "api", "outbound_ai_prompts.go"),        // ADR 20261114180740 managed prompts
		filepath.Join(root, "pkg", "api", runtimeReleasesFile),
		filepath.Join(root, "pkg", "api", rolloutDecisionFile),
		filepath.Join(root, "pkg", "api", releaseRollbackFile),
		filepath.Join(root, "pkg", "api", configRevisionsFile),
		filepath.Join(root, "pkg", "api", releaseFreezesFile),
		filepath.Join(root, "pkg", "api", releaseGatesFile),
		filepath.Join(root, "pkg", "api", releaseApprovalsFile),
		filepath.Join(root, "pkg", "api", releaseDiffFile),
		filepath.Join(root, "pkg", "api", "release_notes.go"),
		filepath.Join(root, "pkg", "api", "visual_check.go"),
		filepath.Join(root, "pkg", "api", "release_notes_delivery.go"),
		filepath.Join(root, "pkg", "api", "migration_check.go"),
		filepath.Join(root, "pkg", "api", "release_report.go"),
		filepath.Join(root, "pkg", "api", "release_diff_activations.go"),
		filepath.Join(root, "pkg", "api", "project_release_activations.go"),
		filepath.Join(root, "pkg", "api", "project_release_change_timeline.go"),
		filepath.Join(root, "pkg", "api", "project_release_config_adoption.go"),
		filepath.Join(root, "pkg", "api", "project_release_effective_config.go"),
		filepath.Join(root, "pkg", "api", "project_release_environment_config.go"),
		filepath.Join(root, "pkg", "api", "project_release_impact.go"),
		filepath.Join(root, "pkg", "api", "project_release_sealed_variables.go"),
		filepath.Join(root, "pkg", "api", "debug_compare_rollout.go"),
		filepath.Join(root, "pkg", "api", "release_performance_snapshot.go"),
		filepath.Join(root, "pkg", "api", "route_release_traffic.go"),
		filepath.Join(root, "pkg", "api", "route_traffic.go"),
		filepath.Join(root, "pkg", "api", releaseOutcomeFile),
		filepath.Join(root, "pkg", "api", releaseTimelineFile),
		filepath.Join(root, "pkg", "api", scheduledReleasesFile),
		filepath.Join(root, "pkg", "api", databaseSwitchFile),
		filepath.Join(root, "pkg", "api", platformTenantsFile),
		filepath.Join(root, "pkg", "api", platformTenantCredentialsFile),
		filepath.Join(root, "pkg", "api", runtimePolicyFile),
		filepath.Join(root, "pkg", "api", serviceMapFile),
		filepath.Join(root, "pkg", "api", changeTimelineFile),
		filepath.Join(root, "pkg", "api", "log_search.go"), // ADR-20261018083536 log search DTOs
		filepath.Join(root, "pkg", "api", "dashboards.go"), // ADR-20261022173833 custom dashboard DTOs
		filepath.Join(root, "pkg", "api", "incidents.go"),  // ADR-20261022193512 unified incident DTOs
		filepath.Join(root, "pkg", "api", customMetricSeriesFile),
		filepath.Join(root, "pkg", "api", applicationStandardsFile),
		filepath.Join(root, "pkg", "api", applicationStandardResourcesFile),
		filepath.Join(root, "pkg", "api", applicationStandardMutationsFile),
		filepath.Join(root, "pkg", "api", standardRolloutMutationsFile),
		filepath.Join(root, "pkg", "api", standardAssignmentsFile),
		filepath.Join(root, "pkg", "api", "platform_tenant_consumer_policy.go"),
		filepath.Join(root, "pkg", "api", "consumer_plans.go"),        // ADR-953 consumer plan DTOs
		filepath.Join(root, "pkg", "api", "consumer_completeness.go"), // ADR-954 usage completeness DTO
		filepath.Join(root, "pkg", "api", "statement_invoices.go"),    // ADR-1502, ADR-1507 statement invoice exports
		filepath.Join(root, "pkg", "api", "billing_runs.go"),          // ADR-1503 month-end billing runs
		filepath.Join(root, "pkg", "api", "billing_run_draft_exports.go"),
		filepath.Join(root, "pkg", "api", "billing_run_collections.go"),
		filepath.Join(root, "pkg", "api", "consumer_billing.go"), // ADR-1506 consumer billing self-service
		filepath.Join(root, "pkg", "api", "consumer_billing_progress.go"),
		filepath.Join(root, "pkg", "apid", "apidserver", "handlers_api_monetization_funnel.go"),
		filepath.Join(root, "pkg", "api", "consumer_signup.go"),      // ADR-20261021143000 consumer self-service sign-up
		filepath.Join(root, "pkg", "api", "consumer_credentials.go"), // ADR-20261206150000 per-consumer upstream credentials
		filepath.Join(root, "pkg", "api", "consumer_team.go"),        // ADR-20261209184216 consumer teams
		filepath.Join(root, "pkg", "api", "mcp_server_status.go"),    // ADR-20261209184217 server status
		filepath.Join(root, "pkg", "api", "mcp_consumer_email.go"),   // ADR-20261209184217 §5 consumer email
		filepath.Join(root, "pkg", "api", "mcp_seller_stats.go"),     // ADR-20261126082046 seller stats
		filepath.Join(root, "pkg", "api", "mcp_listing.go"),          // ADR-20261126175800 server listing
		filepath.Join(root, "pkg", "api", "mcp_server_status.go"),    // ADR-20261209184217 seller server status
		filepath.Join(root, "pkg", "api", "mcp_consumer_email.go"),   // ADR-20261209184217 §5 consumer email setting
		filepath.Join(root, "pkg", "api", "mcp_contract.go"),         // ADR-20261127191645 tool contract gate
		filepath.Join(root, "pkg", "api", "consumer_credit_packs.go"),
		filepath.Join(root, "pkg", "api", "consumer_credits.go"),         // ADR-1306 prepaid credit and spend caps
		filepath.Join(root, "pkg", "api", "platform_tenant_plans.go"),    // ADR-1307 tenant plans
		filepath.Join(root, "pkg", "api", "platform_tenant_features.go"), // ADR-20261221215854 tenant plan features
		filepath.Join(root, "pkg", "api", "platform_tenant_invocations.go"),
		filepath.Join(root, "pkg", "api", "tcp_listeners.go"),
		filepath.Join(root, "pkg", "api", "tcp_listener_tls.go"),
		filepath.Join(root, "pkg", "api", "udp_listeners.go"),
		filepath.Join(root, "pkg", "api", "preflight.go"),
		filepath.Join(root, "pkg", "api", "exclusive_operations.go"),
		filepath.Join(root, "pkg", "api", "scenario_actions.go"),
		filepath.Join(root, "pkg", "api", "scenario_simulation.go"),
		filepath.Join(root, "pkg", "api", "operations.go"),
		filepath.Join(root, "pkg", "api", "data_repair.go"),
		filepath.Join(root, "pkg", "api", "data_repair_health.go"),
		filepath.Join(root, "pkg", "api", "operations_job.go"),
		filepath.Join(root, "pkg", "api", "operations_recovery.go"),
		filepath.Join(root, "pkg", "api", "operations_submission.go"),
		filepath.Join(root, "pkg", "api", "operation_subject.go"),
		filepath.Join(root, "pkg", "api", "operation_workflows.go"),
		filepath.Join(root, "pkg", "api", "operation_milestones.go"),
		filepath.Join(root, "pkg", "api", "operation_business_compensation.go"),
		filepath.Join(root, "pkg", "api", "operation_business_decisions.go"),
		filepath.Join(root, "pkg", "api", "operation_business_effects.go"),
		filepath.Join(root, "pkg", "api", "operation_business_invariants.go"),
		filepath.Join(root, "pkg", "api", "operation_workflow_action_preview.go"),
		filepath.Join(root, "pkg", "api", "operation_workflow_attention.go"),
		filepath.Join(root, "pkg", "api", "operation_workflow_bottlenecks.go"),
		filepath.Join(root, "pkg", "api", "operation_workflow_performance.go"),
		filepath.Join(root, "pkg", "api", "operation_workflow_condition_coverage.go"),
		filepath.Join(root, "pkg", "api", "operation_workflow_missing_progress.go"),
		filepath.Join(root, "pkg", "api", "operation_workflow_new_missing_progress.go"),
		filepath.Join(root, "pkg", "api", "operation_workflow_performance_instances.go"),
		filepath.Join(root, "pkg", "api", "operation_workflow_sla.go"),
		filepath.Join(root, "pkg", "api", "operation_workflow_invariants.go"),
		filepath.Join(root, "pkg", "api", "operation_workflow_outcomes.go"),
		filepath.Join(root, "pkg", "api", "operation_workflow_policies.go"),
		filepath.Join(root, "pkg", "api", "operation_workflow_readiness.go"),
		filepath.Join(root, "pkg", "api", "operation_workflow_readiness_subscriptions.go"),
		filepath.Join(root, "pkg", "api", "operation_workflow_retained_milestones.go"),
		filepath.Join(root, "pkg", "api", "operation_workflow_reconciliation.go"),
		filepath.Join(root, "pkg", "api", "operations_doctor.go"),
		filepath.Join(root, "pkg", "api", "operations_delivery.go"),
		filepath.Join(root, "pkg", "api", "operation_timeline.go"),       // ADR-1195 timeline DTOs
		filepath.Join(root, "pkg", "api", "operation_limits.go"),         // ADR-1196 operation limit DTOs
		filepath.Join(root, "pkg", "api", "operation_signals.go"),        // ADR-1197 operation signal DTOs
		filepath.Join(root, "pkg", "api", "operation_tenant_signals.go"), // ADR-20261017100853 customer signal DTOs
		filepath.Join(root, "pkg", "api", "operation_waits.go"),          // ADR-1194 operation wait and approval DTOs
		filepath.Join(root, "pkg", "api", "operation_webhooks.go"),       // ADR-1193 operation webhook binding DTOs
		filepath.Join(root, "pkg", "api", "route_policy.go"),
		filepath.Join(root, "pkg", "api", "route_check_history.go"),
		filepath.Join(root, "pkg", "api", "route_gate.go"),
		filepath.Join(root, "pkg", "api", "route_removal.go"),
		filepath.Join(root, "pkg", "api", "route_lifecycle_approval.go"),
		filepath.Join(root, "pkg", "api", "route_lifecycle_history.go"),
		filepath.Join(root, "pkg", "api", "route_health.go"),
		filepath.Join(root, "pkg", "api", "route_monitor.go"),
		filepath.Join(root, "pkg", "api", "route_monitor_regression.go"),
		filepath.Join(root, "pkg", "api", "route_regression_evidence.go"),
		filepath.Join(root, "pkg", "api", "route_regression_customer_impact.go"),
		filepath.Join(root, "pkg", "api", "route_traffic.go"),
		filepath.Join(root, "pkg", "api", "route_release_traffic.go"),
		filepath.Join(root, "pkg", "api", "route_release_review.go"),
		filepath.Join(root, "pkg", "api", "route_release_verdict_snapshot.go"),
		filepath.Join(root, "pkg", "api", "canary_impact.go"),
		filepath.Join(root, "pkg", "api", "execution_path_history.go"),
		filepath.Join(root, "pkg", "api", "release_efficiency.go"),
		filepath.Join(root, "pkg", "api", "scenario_efficiency.go"),
		filepath.Join(root, "pkg", "api", "slow_routes.go"),
		filepath.Join(root, "pkg", "api", "route_client_errors.go"),
		filepath.Join(root, "pkg", "api", "route_investigation.go"),
		filepath.Join(root, "pkg", "api", "route_customers.go"),
		filepath.Join(root, "pkg", "api", "route_customer_health.go"),
		filepath.Join(root, "pkg", "api", "route_health_history.go"),
		filepath.Join(root, "pkg", "api", "route_health_notifications.go"),
		filepath.Join(root, "pkg", "api", "route_advice.go"),
		filepath.Join(root, "pkg", "api", "service_wake_ahead.go"),
		filepath.Join(root, "pkg", "api", "route_priority.go"),
		filepath.Join(root, "pkg", "api", "verification_contracts.go"), // ADR-20261122220000: verification contracts
		filepath.Join(root, "pkg", "api", "route_awake.go"),
		filepath.Join(root, "pkg", "api", "route_insights.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_auto_grow.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_maintenance.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_restore_check.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_native_diagnostics.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_extensions.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_query_insights.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_masked_branch.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_import.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_export.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_backup_verification.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_backup_check.go"),
		filepath.Join(root, "pkg", "api", "managed_postgres_migration.go"),
		filepath.Join(root, "pkg", "api", "debug_rollout.go"),          // ADR-1447 amendment: rollout explanation + debug status
		filepath.Join(root, "pkg", "api", "agent_connections.go"),      // ADR-20261030133644: connected agents
		filepath.Join(root, "pkg", "api", "agent_approvals.go"),        // ADR-20261104140058: approvals for risky agent actions
		filepath.Join(root, "pkg", "api", "agent_activity.go"),         // ADR-20261107220000: agent activity log
		filepath.Join(root, "pkg", "api", "agent_budget.go"),           // ADR-20261111114059: agent budgets
		filepath.Join(root, "pkg", "api", "agent_guardrails.go"),       // ADR-20261213183141: agent runaway guardrails
		filepath.Join(root, "pkg", "api", "agent_plan_mandate.go"),     // ADR-20261225143614: agent plan mandates and upgrades
		filepath.Join(root, "pkg", "api", "plan_upgrade.go"),           // ADR-20261225143614: the plan that lifts a refusal
		filepath.Join(root, "pkg", "api", "agent_github_actions.go"),   // ADR-20261211105719: keyless CI agents
		filepath.Join(root, "pkg", "api", "agent_undo.go"),             // ADR-20261112080601: agent undo
		filepath.Join(root, "pkg", "api", "account_health.go"),         // ADR-20261112210000: customer account health
		filepath.Join(root, "pkg", "api", "feature_flag_kill.go"),      // ADR-20261117215858: flag kill switch
		filepath.Join(root, "pkg", "api", "managed_postgres_query.go"), // ADR-20261117215858: read-only queries
		filepath.Join(root, "pkg", "api", "env_exec.go"),               // ADR-20261128195037: env exec
		filepath.Join(root, "pkg", "api", "analytics_sources.go"),      // ADR-20261205221000: analytics event sources and export
		filepath.Join(root, "pkg", "api", "postgres_database_task.go"), // ADR-20261204214006: database tasks
	}
	dtos, err := scanDTOs(files)
	if err != nil {
		t.Fatalf("scan DTOs: %v", err)
	}
	// Problem.sync_conflicts (ADR-20261218140941) carries the sandbox sync
	// conflict DTO, which lives beside the other sandbox types.
	// Sandbox sessions, their runs and managed Redis share files with types of
	// capabilities that stay out of the spec, so only the documented ones count.
	var sandboxFiles []string
	for _, name := range []string{
		"managed_valkey.go",
		"managed_valkey_session.go",
		"sandbox_browser_recipes.go",
		"sandbox_browser_request_rules.go",
		"sandbox_browser_runs.go",
		"sandbox_credential_rules.go",
		"sandbox_credentials.go",
		"sandbox_desktop_run_files.go",
		"sandbox_desktop_runs.go",
		"sandbox_device.go",
		"sandbox_locale.go",
		"sandbox_volumes.go",
		"sandboxes.go",
	} {
		sandboxFiles = append(sandboxFiles, filepath.Join(root, "pkg", "api", name))
	}
	sandboxDTOs, err := scanDTOs(sandboxFiles)
	if err != nil {
		t.Fatalf("scan sandbox DTOs: %v", err)
	}
	for _, name := range []string{
		"SandboxSyncConflict",
		"BindRedisCacheRequest",
		"CreateRedisCacheRequest",
		"CreateRedisSessionRequest",
		"CreateSandboxRequest",
		"CreateSandboxesRequest",
		"CreateSandboxesResponse",
		"ExposeSandboxPortRequest",
		"ForkSandboxRequest",
		"ForkSandboxResponse",
		"ListRedisCachesResponse",
		"PauseSandboxRequest",
		"RedisCache",
		"RedisCacheBinding",
		"RedisCacheBindingInfo",
		"RedisCacheChange",
		"RedisCacheUnbinding",
		"RedisCacheUsage",
		"RedisSessionResponse",
		"ResumeSandboxRequest",
		"Sandbox",
		"SandboxBrowserProfileRef",
		"SandboxBrowserRequestRule",
		"SandboxBrowserRunRecipe",
		"SandboxBrowserRunRequest",
		"SandboxCredential",
		"SandboxCredentialRule",
		"SandboxCredentialSecret",
		"SandboxCredentialView",
		"SandboxDesktopOneCallRunRequest",
		"SandboxDesktopRun",
		"SandboxDesktopRunAction",
		"SandboxDesktopRunError",
		"SandboxDesktopRunFile",
		"SandboxDesktopRunHelp",
		"SandboxDesktopRunList",
		"SandboxDesktopRunRequest",
		"SandboxDesktopRunStep",
		"SandboxDesktopRunUsage",
		"SandboxEgressPolicy",
		"SandboxGeolocation",
		"SandboxList",
		"SandboxNetwork",
		"SandboxOutcome",
		"SandboxPort",
		"SandboxPortList",
		"SandboxRegistryCredentials",
		"SandboxRunList",
		"SandboxUsage",
		"SandboxUsageCharge",
		"SandboxUsageEstimate",
		"SandboxViewport",
		"UpdateRedisCacheRequest",
		"UpdateSandboxRequest",
	} {
		if sandboxDTOs[name] == nil {
			t.Fatalf("missing sandbox DTO %s", name)
		}
		dtos[name] = sandboxDTOs[name]
	}
	// Both scenario save handlers decode the same DTO, while the library
	// endpoint always requires expected_revision and has a separate schema.
	dtos["APISandboxLibraryScenarioSaveRequest"] = dtos["APISandboxScenarioSaveRequest"]
	// Migration activation keeps the serving release, so its response omits
	// the rollback health verification fields of the embedded switch.
	for field := range dtos["DatabaseSwitch"] {
		if field == "health_status" || field == "verification" {
			continue
		}
		dtos["MigrationDatabaseSwitch"][field] = true
	}
	// The latency sample also serializes the embedded request evidence fields.
	for field := range dtos["DebugRouteRecoveryExample"] {
		dtos["DebugRouteLatencySample"][field] = true
	}
	addRuntimeBuildSchemas(t, root, spec, dtos)
	// The guest, scheduler and API share diagnostic DTOs. Check their
	// fields under the OpenAPI names.
	diagnosticsDTOs, err := scanDTOs([]string{
		filepath.Join(root, "pkg", "dbguest", "diagnostics.go"),
		filepath.Join(root, "pkg", "dbguest", "table_health.go"),
		filepath.Join(root, "pkg", "dbguest", "autovacuum.go"),
		filepath.Join(root, "pkg", "dbguest", "sessions.go"),
	})
	if err != nil {
		t.Fatalf("scan native PostgreSQL diagnostic DTOs: %v", err)
	}
	for field, required := range diagnosticsDTOs["Diagnostics"] {
		dtos["ManagedPostgresDiagnostics"][field] = required
	}
	dtos["ManagedPostgresActivitySample"] = diagnosticsDTOs["ActivitySample"]
	dtos["ManagedPostgresLockWait"] = diagnosticsDTOs["LockWait"]
	for field, required := range diagnosticsDTOs["TableHealth"] {
		dtos["ManagedPostgresTableHealth"][field] = required
	}
	dtos["ManagedPostgresTableHealthSample"] = diagnosticsDTOs["TableHealthSample"]
	dtos["ManagedPostgresTableHealthRow"] = diagnosticsDTOs["TableHealthRow"]
	for field, required := range diagnosticsDTOs["AutovacuumStatus"] {
		dtos["ManagedPostgresAutovacuum"][field] = required
	}
	dtos["ManagedPostgresAutovacuumSettings"] = diagnosticsDTOs["AutovacuumSettings"]
	for field, required := range diagnosticsDTOs["Sessions"] {
		dtos["ManagedPostgresSessions"][field] = required
	}
	dtos["ManagedPostgresSessionSample"] = diagnosticsDTOs["SessionSample"]
	dtos["ManagedPostgresLockBlockerSession"] = diagnosticsDTOs["LockBlockerSession"]
	// The wire names distinguish these uses of shared PostgreSQL DTOs.
	dtos["ManagedPostgresErrorHistoryExactWindow"] = dtos["ManagedPostgresErrorHistoryWindow"]
	delete(dtos, "ManagedPostgresErrorHistoryWindow")
	dtos["BackupScheduleFirstRunWindowArgs"] = dtos["ProjectBackupScheduleRecommendationArgs"]
	delete(dtos, "ProjectBackupScheduleRecommendationArgs")
	dtos["ProjectEnvironmentBackupCoverageAction"] = dtos["ProjectEnvironmentBackupAlertAction"]
	for field := range dtos["PostgresMigrationWriterCaseResult"] {
		dtos["PostgresMigrationWriterCase"][field] = true
	}
	delete(dtos, "PostgresMigrationWriterCaseResult")
	for field := range dtos["PostgresPromotionQueryCaptureMetadata"] {
		dtos["PostgresPromotionQueryCapture"][field] = true
	}
	dtos["ManagedPostgresSession"] = diagnosticsDTOs["SessionRow"]
	// This public SDK schema names an inline Go map. Verify its actual wire
	// shape before including it in both directions of schema parity.
	checkReleaseSecretVersionMap(t, root, spec)
	dtos["ProjectReleaseSecretVersionMap"] = map[string]bool{}
	// adr: 566 — financial domain structs are embedded directly in the API.
	// Check their actual JSON fields rather than excluding their schemas.
	financialDTOs, err := scanDTOs([]string{
		filepath.Join(root, "pkg", "financial", "cost.go"),
		filepath.Join(root, "pkg", "financial", "contracts.go"),
		filepath.Join(root, "pkg", "financial", "forecast.go"),
		filepath.Join(root, "pkg", "financial", "budget.go"),
		filepath.Join(root, "pkg", "financial", "monitor.go"),
		filepath.Join(root, "pkg", "financial", "stop.go"),
		filepath.Join(root, "pkg", "financial", "compute.go"),
		filepath.Join(root, "pkg", "financial", "egress.go"),
	})
	if err != nil {
		t.Fatalf("scan financial DTOs: %v", err)
	}
	for name, schema := range map[string]string{
		"Price": "FinancialPrice", "Attribution": "FinancialAttribution", "Allocation": "FinancialAllocation",
		"MeterCost": "FinancialMeterCost", "ContractCosts": "FinancialContractCosts", "Forecast": "FinancialForecast",
		"BudgetSpec": "FinancialBudgetSpec", "BudgetScope": "FinancialBudgetScope",
		"BudgetEvaluation": "FinancialBudgetEvaluation", "BudgetAlert": "FinancialBudgetAlert", "BudgetRuntime": "FinancialBudgetRuntime",
		"BudgetStop": "FinancialBudgetStop", "BudgetStopTarget": "FinancialBudgetStopTarget", "ComputeBalance": "FinancialComputeBalance", "EgressBalance": "FinancialEgressBalance",
	} {
		dtos[schema] = financialDTOs[name]
	}
	// ADR-20261121170000: the route resource peaks response embeds
	// routeresources.Report and names its attribution and split types.
	routePeakDTOs, err := scanDTOs([]string{
		filepath.Join(root, "pkg", "api", "route_resources.go"),
		filepath.Join(root, "pkg", "routeresources", "analyze.go"),
		filepath.Join(root, "pkg", "routeresources", "split.go"),
	})
	if err != nil {
		t.Fatalf("scan route resource DTOs: %v", err)
	}
	routePeaksResponse := map[string]bool{}
	for _, name := range []string{"RouteResourcesResponse", "Report"} {
		for field := range routePeakDTOs[name] {
			routePeaksResponse[field] = true
		}
	}
	dtos["RouteResourcesResponse"] = routePeaksResponse
	dtos["RouteResourceAttribution"] = routePeakDTOs["RouteReport"]
	dtos["RouteResourceSplit"] = routePeakDTOs["Split"]

	// ADR-20261121170000 amendment 2: applied route splits.
	routeSplitDTOs, err := scanDTOs([]string{filepath.Join(root, "pkg", "api", "route_splits.go")})
	if err != nil {
		t.Fatalf("scan route split DTOs: %v", err)
	}
	dtos["CreateRouteSplitRequest"] = routeSplitDTOs["CreateRouteSplitRequest"]
	dtos["RouteSplit"] = routeSplitDTOs["RouteSplitResponse"]
	dtos["RouteSplitsResponse"] = routeSplitDTOs["RouteSplitsResponse"]

	// ADR-20261123110137: per-tool MCP insights.
	mcpInsightDTOs, err := scanDTOs([]string{filepath.Join(root, "pkg", "api", "mcp_tool_insights.go")})
	if err != nil {
		t.Fatalf("scan MCP insight DTOs: %v", err)
	}
	for _, name := range []string{"MCPToolInsightsResponse", "MCPToolInsight"} {
		dtos[name] = mcpInsightDTOs[name]
	}
	objectDTOs, err := scanDTOs([]string{filepath.Join(root, "pkg", "rehearsalobj", "protocol.go")})
	if err != nil {
		t.Fatalf("scan rehearsal object DTOs: %v", err)
	}
	for name, schema := range map[string]string{"Spec": "ScenarioObjectsSpec", "Data": "ScenarioObjectsData", "Object": "ScenarioObjectsObject", "CreateRequest": "CreateScenarioObjectsRequest", "SealRequest": "SealScenarioObjectsRequest", "Receipt": "ScenarioObjectsReceipt", "Mutation": "ScenarioObjectsMutation", "Evidence": "ScenarioObjectsEvidence"} {
		dtos[schema] = objectDTOs[name]
	}
	resumeDTOs, err := scanDTOs([]string{filepath.Join(root, "pkg", "rehearsalresume", "protocol.go")})
	if err != nil {
		t.Fatal(err)
	}
	for name, schema := range map[string]string{"Spec": "ScenarioSuspendResumeSpec", "Receipt": "ScenarioSuspendResumeReceipt", "Evidence": "ScenarioSuspendResumeEvidence"} {
		dtos[schema] = resumeDTOs[name]
	}
	coldDTOs, err := scanDTOs([]string{filepath.Join(root, "pkg", "rehearsalcold", "protocol.go")})
	if err != nil {
		t.Fatal(err)
	}
	for name, schema := range map[string]string{"Spec": "ScenarioColdStartSpec", "Preparation": "ScenarioColdPreparation", "Evidence": "ScenarioColdStartEvidence"} {
		dtos[schema] = coldDTOs[name]
	}
	workDTOs, err := scanDTOs([]string{filepath.Join(root, "pkg", "rehearsalwork", "protocol.go"), filepath.Join(root, "pkg", "rehearsalwork", "fault.go")})
	if err != nil {
		t.Fatal(err)
	}
	for name, schema := range map[string]string{"Plan": "ScenarioManagedWorkPlan", "Participant": "ScenarioManagedWorkParticipant", "Binding": "ScenarioManagedWorkBinding", "Attempt": "ScenarioManagedWorkAttempt", "Job": "ScenarioManagedWorkJob", "Evidence": "ScenarioManagedWorkEvidence"} {
		dtos[schema] = workDTOs[name]
	}
	for name, schema := range map[string]string{"WorkerTermination": "ScenarioWorkerTermination", "WorkerFault": "ScenarioWorkerFault"} {
		dtos[schema] = workDTOs[name]
	}
	postgresFaultDTOs, err := scanDTOs([]string{filepath.Join(root, "pkg", "rehearsalfault", "postgres.go")})
	if err != nil {
		t.Fatalf("scan rehearsal PostgreSQL fault DTOs: %v", err)
	}
	for name, schema := range map[string]string{"Postgres": "ScenarioPostgresFaultSpec", "Receipt": "ScenarioPostgresFaultReceipt"} {
		dtos[schema] = postgresFaultDTOs[name]
	}
	postgresDTOs, err := scanDTOs([]string{filepath.Join(root, "pkg", "rehearsalpg", "protocol.go")})
	if err != nil {
		t.Fatalf("scan rehearsal PostgreSQL DTOs: %v", err)
	}
	for name, schema := range map[string]string{"Table": "ScenarioPostgresTable", "Spec": "ScenarioPostgresSpec", "CreateRequest": "CreateScenarioPostgresRequest", "SealRequest": "SealScenarioPostgresRequest", "Receipt": "ScenarioPostgresReceipt", "Snapshot": "ScenarioPostgresSnapshot", "Delta": "ScenarioPostgresDelta", "Evidence": "ScenarioPostgresEvidence"} {
		dtos[schema] = postgresDTOs[name]
	}

	// The promotion error exposes one SDK summary that embeds the four
	// optional metrics. scanDTOs only reads explicitly tagged fields.
	revisionDTOs, err := scanDTOs([]string{filepath.Join(root, "pkg", "api", "client_sandbox_job_revision_comparison.go")})
	if err != nil {
		t.Fatalf("scan sandbox revision summary: %v", err)
	}
	summary := revisionDTOs["SandboxJobRevisionSummary"]
	if summary == nil || revisionDTOs["SandboxJobRevisionMetrics"] == nil {
		t.Fatal("missing sandbox revision fields")
	}
	for field := range revisionDTOs["SandboxJobRevisionMetrics"] {
		summary[field] = true
	}
	dtos["SandboxJobRevisionSummary"] = summary

	// Browser connection DTOs live in their domain and state packages, rather
	// than pkg/api. Check those actual JSON fields under the OpenAPI names.
	connectionDTOs, err := scanDTOs([]string{filepath.Join(root, "pkg", "apid", "githubconnect", "accounts.go")})
	if err != nil {
		t.Fatalf("scan GitHub connection DTOs: %v", err)
	}
	verificationDTOs, err := scanDTOs([]string{filepath.Join(root, "pkg", "state", "github_account_connections.go")})
	if err != nil {
		t.Fatalf("scan GitHub verification DTOs: %v", err)
	}
	dtos["GitHubAccountConnection"] = connectionDTOs["Connection"]
	dtos["GitHubConnectionVerification"] = verificationDTOs["GitHubConnectionVerification"]

	// Git approval evidence is shared with githubd and the state transaction
	// without importing pkg/api there. Check its actual JSON fields under the
	// public schema names rather than exempting the nested evidence contracts.
	approvalDTOs, err := scanDTOs([]string{filepath.Join(root, "pkg", "gitapproval", "evidence.go")})
	if err != nil {
		t.Fatalf("scan Git approval DTOs: %v", err)
	}
	for goName, schemaName := range map[string]string{
		"PolicyEvidence": "EnvironmentGitProtectedBranchEvidence",
		"ReviewEvidence": "EnvironmentGitReviewEvidence",
		"MergeEvidence":  "EnvironmentGitReviewedMergeEvidence",
	} {
		fields, ok := approvalDTOs[goName]
		if !ok {
			t.Fatalf("Git approval DTO %s is missing", goName)
		}
		dtos[schemaName] = fields
	}

	// The public workflow step schema represents the resolved projection that
	// the Go API names OperationWorkflowSpec. Keep its fields under the wire
	// schema name for both directions of parity checking.
	workflowStepFields, ok := dtos["OperationWorkflowSpec"]
	if !ok {
		t.Fatalf("operation workflow spec DTO is missing")
	}
	delete(dtos, "OperationWorkflowSpec")
	dtos["OperationWorkflowStep"] = workflowStepFields

	// The Go API calls the nested outcome EventReplayBackfillItem, while the
	// standalone OpenAPI schema uses the response-oriented name so SDKs can
	// reference it directly.
	backfillItemFields, ok := dtos["EventReplayBackfillItem"]
	if !ok {
		t.Fatalf("event replay backfill item DTO is missing")
	}
	delete(dtos, "EventReplayBackfillItem")
	dtos["EventReplayBackfillItemResponse"] = backfillItemFields

	// Push metadata schemas retain their public names while Go uses response suffixes.
	for goName, schemaName := range map[string]string{
		"ManagedRealtimePushProviderResponse": "ManagedRealtimePushProvider",
		"ManagedRealtimePushDeviceResponse":   "ManagedRealtimePushDevice",
		"ManagedRealtimePushDeviceRequest":    "ManagedRealtimePushRegistration",
		"ManagedRealtimePushDeliveryResponse": "ManagedRealtimePushDelivery",
		"PostgresDatabaseTaskResponse":        "PostgresDatabaseTask",
	} {
		dtos[schemaName] = dtos[goName]
		delete(dtos, goName)
	}

	// AgentInput embeds AgentQuestion. The AST scanner only sees tagged fields.
	inputs, err := scanDTOs([]string{filepath.Join(root, "pkg", "api", "agent_inputs.go")})
	if err != nil {
		t.Fatalf("scan agent input DTOs: %v", err)
	}
	if inputs["AgentInput"] == nil || inputs["AgentQuestion"] == nil {
		t.Fatal("missing agent input or question DTO")
	}
	for field := range inputs["AgentQuestion"] {
		inputs["AgentInput"][field] = true
	}
	dtos["AgentHumanInput"] = inputs["AgentInput"]

	// The abort guard uses the same wire shape as the captured comparison stage.
	dtos["ComparisonCanaryAbortGuard"] = dtos["ComparisonCanaryStage"]
	delete(dtos, "ComparisonCanaryStage")

	// Workflow agent sessions and hosted agent runs keep Go names in their
	// packages; the full spec (hidden from the public one) uses these names.
	agentDTOs, err := scanDTOs([]string{
		filepath.Join(root, "pkg", "agentsessions", "store.go"),
		filepath.Join(root, "pkg", "agentsessions", "catalog.go"),
		filepath.Join(root, "pkg", "api", "agents.go"),
		filepath.Join(root, "pkg", "api", "agent_fanout.go"),
		filepath.Join(root, "pkg", "api", "agent_outcome_checks.go"),
		filepath.Join(root, "pkg", "api", "agent_charge_disputes.go"),
		filepath.Join(root, "pkg", "api", "agent_caller_tools.go"),
		filepath.Join(root, "pkg", "api", "agent_scoring.go"),
		filepath.Join(root, "pkg", "api", "agent_stats.go"),
		filepath.Join(root, "pkg", "api", "agent_tests.go"),
		filepath.Join(root, "pkg", "api", "agent_tool_rules.go"),
	})
	if err != nil {
		t.Fatalf("scan agent DTOs: %v", err)
	}
	for goName, schemaName := range map[string]string{
		"Session":                       "WorkflowAgentSession",
		"Turn":                          "WorkflowAgentTurn",
		"Limits":                        "WorkflowAgentSessionBudget",
		"Options":                       "WorkflowAgentSessionOptions",
		"SessionSummary":                "WorkflowAgentSessionSummary",
		"AgentRun":                      "HostedAgentRun",
		"AgentRunFanout":                "HostedAgentRunFanout",
		"AgentRunFanoutCandidate":       "HostedAgentRunFanoutCandidate",
		"ChooseAgentRunWinnerRequest":   "ChooseHostedAgentRunWinnerRequest",
		"AgentRunList":                  "HostedAgentRunList",
		"AgentRunUsage":                 "HostedAgentRunUsage",
		"AgentRunWorkspace":             "HostedAgentRunWorkspace",
		"AgentRunCheckpoints":           "HostedAgentRunCheckpoints",
		"AgentRunEvent":                 "HostedAgentRunEvent",
		"AgentRunEventList":             "HostedAgentRunEventList",
		"AgentRunEventContent":          "HostedAgentRunEventContent",
		"AgentRunOutcome":               "HostedAgentOutcome",
		"AgentRunOutcomeCheck":          "HostedAgentRunOutcomeCheck",
		"AgentRunOutputs":               "HostedAgentOutputs",
		"AgentRunApproval":              "HostedAgentApproval",
		"AgentRunApprovalList":          "HostedAgentApprovalList",
		"DecideAgentRunApprovalRequest": "HostedAgentDecision",
		"Agent":                         "HostedAgent",
		"AgentCallerTool":               "HostedAgentCallerTool",
		"AgentCapabilityBudgets":        "HostedAgentCapabilityBudgets",
		"AgentCapabilityPolicy":         "HostedAgentCapabilityPolicy",
		"AgentCapabilityTool":           "HostedAgentCapabilityTool",
		"AgentCheckout":                 "HostedAgentCheckout",
		"AgentDelivery":                 "HostedAgentDelivery",
		"AgentFanout":                   "HostedAgentFanout",
		"AgentFanoutJudge":              "HostedAgentFanoutJudge",
		"AgentGitHubTarget":             "HostedAgentGitHubTarget",
		"AgentHarness":                  "HostedAgentHarness",
		"AgentList":                     "HostedAgentList",
		"AgentMemory":                   "HostedAgentMemory",
		"AgentPresetStats":              "HostedAgentPresetStats",
		"AgentRunFailureGroup":          "HostedAgentRunFailureGroup",
		"AgentRunFailures":              "HostedAgentRunFailures",
		"AgentRunMemory":                "HostedAgentRunMemory",
		"AgentRunMemoryList":            "HostedAgentRunMemoryList",
		"AgentScoreStats":               "HostedAgentScoreStats",
		"AgentScoring":                  "HostedAgentScoring",
		"AgentScoringCriterion":         "HostedAgentScoringCriterion",
		"AgentStats":                    "HostedAgentStats",
		"AgentTestExpect":               "HostedAgentTestExpect",
		"AgentToolCondition":            "HostedAgentToolCondition",
		"AgentToolLimit":                "HostedAgentToolLimit",
		"AgentToolRule":                 "HostedAgentToolRule",
		"AgentToolStats":                "HostedAgentToolStats",
		"AgentToolSum":                  "HostedAgentToolSum",
		"AgentVersion":                  "HostedAgentVersion",
		"AgentVersionSpec":              "HostedAgentVersionSpec",
		"AgentVersionStats":             "HostedAgentVersionStats",
		"ChangeAgentRunMemoryRequest":   "ChangeHostedAgentRunMemoryRequest",
		"CreateAgentRequest":            "CreateHostedAgentRequest",
		"CreateAgentRunRequest":         "CreateHostedAgentRunRequest",
		"DeletedAgentRunMemories":       "DeletedHostedAgentRunMemories",
	} {
		if agentDTOs[goName] == nil {
			t.Fatalf("missing agent DTO %s", goName)
		}
		dtos[schemaName] = agentDTOs[goName]
	}

	// AI evaluation pilot types keep Go names in their own packages.
	for _, pkg := range []struct {
		files []string
		names map[string]string
	}{
		{[]string{"pkg/aitasks/types.go", "pkg/aitasks/report.go", "pkg/aitasks/fallback_review.go", "pkg/aitasks/quality_cost.go",
			"pkg/aitasks/rollout.go", "pkg/aitasks/rollout_review.go", "pkg/aitasks/plan.go"}, map[string]string{
			"Config": "AITaskConfig", "Study": "AITaskStudy", "Assignment": "AITaskAssignment", "Outcome": "AITaskOutcome",
			"Metrics": "AITaskMetrics", "Group": "AITaskGroup", "Recommendation": "AITaskRecommendation", "Report": "AITaskReport",
			"FallbackReview": "AITaskFallbackReview", "FallbackGroup": "AITaskFallbackGroup", "FallbackArm": "AITaskFallbackArm",
			"QualityArm": "AITaskQualityArm", "QualityProjection": "AITaskQualityProjection", "QualityReview": "AITaskQualityReview",
			"RolloutConfig": "AITaskRolloutConfig", "CIEvidence": "AITaskCIEvidence", "Rollout": "AITaskRollout", "Review": "AITaskRolloutReview",
			"Decision": "AITaskRolloutDecision", "PlanRequest": "AITaskPlanRequest", "Plan": "AITaskPlan",
		}},
		{[]string{"pkg/aidev/store.go"}, map[string]string{
			"Issue": "AIDevelopmentIssue", "Token": "AIDevelopmentToken", "Call": "AIDevelopmentCall",
			"Overview": "AIDevelopmentOverview", "Suite": "AIDevelopmentSuite",
		}},
		{[]string{"pkg/agenttrial/store.go", "pkg/agenttrial/simulation.go"}, map[string]string{
			"Request": "AIAgentTrialRequest", "Target": "AIAgentTrialTarget", "Arm": "AIAgentTrialArm", "Job": "AIAgentTrialJob",
		}},
		{[]string{"pkg/agentcheck/evidence.go"}, map[string]string{"Pins": "AITaskAgentPins"}},
		{[]string{"pkg/api/outbound_ai_comparisons.go"}, map[string]string{
			"AIComparison": "AIComparison", "AIComparisonAnswer": "AIComparisonAnswer", "AIComparisonPair": "AIComparisonPair",
			"AIComparisonRequest": "AIComparisonRequest", "AIComparisonTarget": "AIComparisonTarget",
		}},
	} {
		var files []string
		for _, f := range pkg.files {
			files = append(files, filepath.Join(root, filepath.FromSlash(f)))
		}
		found, err := scanDTOs(files)
		if err != nil {
			t.Fatalf("scan AI evaluation DTOs: %v", err)
		}
		for goName, schemaName := range pkg.names {
			if found[goName] == nil {
				t.Fatalf("missing AI evaluation DTO %s", goName)
			}
			dtos[schemaName] = found[goName]
		}
	}

	// ADR-20261220191127: a tenant's own health score. The file's other
	// types back internal routes and events, not public schemas.
	healthDTOs, err := scanDTOs([]string{filepath.Join(root, "pkg", "api", "customer_health.go")})
	if err != nil {
		t.Fatalf("scan customer health DTOs: %v", err)
	}
	for _, name := range []string{"CustomerHealthReason", "PlatformTenantSelfHealthResponse"} {
		if healthDTOs[name] == nil {
			t.Fatalf("missing customer health DTO %s", name)
		}
		dtos[name] = healthDTOs[name]
	}

	// adr: 20261224150000 — a canary's audience lives with its ladder.
	audienceDTOs, err := scanDTOs([]string{filepath.Join(root, "pkg", "api", "canary", "audience.go")})
	if err != nil {
		t.Fatalf("scan canary audience DTOs: %v", err)
	}
	for goName, schemaName := range map[string]string{"Audience": "CanaryAudience", "AudienceRequest": "CanaryAudienceRequest"} {
		if audienceDTOs[goName] == nil {
			t.Fatalf("missing canary audience DTO %s", goName)
		}
		dtos[schemaName] = audienceDTOs[goName]
	}

	// adr: 20261225170000 — a function's image lives with its validation.
	imageDTOs, err := scanDTOs([]string{filepath.Join(root, "pkg", "api", "function_image.go")})
	if err != nil {
		t.Fatalf("scan function image DTOs: %v", err)
	}
	if imageDTOs["FunctionImage"] == nil {
		t.Fatal("missing function image DTO FunctionImage")
	}
	dtos["FunctionImage"] = imageDTOs["FunctionImage"]

	var missingInSpec []string
	for name := range dtos {
		if dtoExclude[name] {
			continue
		}
		if _, ok := spec.Schemas[name]; !ok {
			missingInSpec = append(missingInSpec, name)
		}
	}
	sort.Strings(missingInSpec)

	// Reverse: every spec schema should have a Go DTO OR be in the
	// spec-only allowlist. This catches dead schemas left over from
	// refactors.
	dtoNames := map[string]bool{}
	for n := range dtos {
		dtoNames[n] = true
	}
	var extraInCode []string
	for name := range spec.Schemas {
		if dtoNames[name] || schemaSpecOnly[name] {
			continue
		}
		extraInCode = append(extraInCode, name)
	}
	sort.Strings(extraInCode)

	if len(missingInSpec) > 0 || len(extraInCode) > 0 {
		t.Errorf("schema parity failed:")
		for _, r := range missingInSpec {
			t.Errorf("  DTO in code but no schema in spec: %s", r)
		}
		for _, r := range extraInCode {
			t.Errorf("  schema in spec but no DTO in code: %s", r)
		}
	}

	// Per-schema: every JSON-named field must appear in the spec properties.
	// Catches: field added to DTO but not to spec, renamed, etc. Preview
	// fields of public DTOs stay out of the spec until launch.
	for name, fields := range dtos {
		for f := range previewFields[name] {
			delete(fields, f)
		}
		specBody, ok := spec.Schemas[name]
		if !ok {
			continue
		}
		propSet, ok := extractSchemaProperties(specBody)
		if !ok {
			continue
		}
		var missing []string
		for f := range fields {
			if !propSet[f] && !previewFieldExclude[name][f] {
				missing = append(missing, f)
			}
		}
		if len(missing) > 0 {
			sort.Strings(missing)
			t.Errorf("schema %s: missing properties in spec: %v", name, missing)
		}
	}
}

// scanDTOs returns name -> set of JSON field names for every exported struct
// in the given files.
func scanDTOs(paths []string) (map[string]map[string]bool, error) {
	out := map[string]map[string]bool{}
	for _, p := range paths {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			return nil, err
		}
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, spec := range gd.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				if !ts.Name.IsExported() {
					continue
				}
				if ts.Name.Name == "Problem" && !strings.HasSuffix(p, "errors.go") {
					continue
				}
				st, ok := ts.Type.(*ast.StructType)
				if !ok {
					continue
				}
				fields := map[string]bool{}
				for _, f := range st.Fields.List {
					if f.Tag == nil {
						continue
					}
					tag := f.Tag.Value
					name := jsonFieldName(tag)
					if name == "" || name == "-" {
						continue
					}
					fields[name] = true
				}
				out[ts.Name.Name] = fields
			}
		}
	}
	return out, nil
}

var jsonTagRE = regexp.MustCompile(`json:"([^"]+)"`)

func jsonFieldName(tag string) string {
	m := jsonTagRE.FindStringSubmatch(tag)
	if len(m) < 2 {
		return ""
	}
	parts := strings.Split(m[1], ",")
	if len(parts) == 0 {
		return ""
	}
	return parts[0]
}

func extractSchemaProperties(m map[string]any) (map[string]bool, bool) {
	props, ok := m["properties"].(map[string]any)
	if !ok {
		return nil, false
	}
	out := map[string]bool{}
	for k := range props {
		out[k] = true
	}
	return out, true
}

// --- Error codes parity ----------------------------------------------------

func testErrorCodesParity(t *testing.T, root string, spec *specDoc) {
	t.Helper()

	path := filepath.Join(root, "pkg", "api", errorsFile)
	codes, err := scanErrorCodes(path)
	if err != nil {
		t.Fatalf("scan error codes: %v", err)
	}

	// Every code in code must have a corresponding response in spec
	// whose status is StatusForCode(code) AND whose content includes
	// application/problem+json.
	// codes is pre-filtered by scanErrorCodes against codeExclude so
	// non-public codes (CLI auth) never reach this loop.
	var missing []string
	for code, status := range codes {
		media, ok := spec.Responses[fmt.Sprintf("%d", status)]
		if !ok {
			missing = append(missing, fmt.Sprintf("%s (status %d): no response in spec", code, status))
			continue
		}
		if !media["application/problem+json"] {
			missing = append(missing, fmt.Sprintf("%s (status %d): no application/problem+json in spec response", code, status))
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("error code parity failed:")
		for _, m := range missing {
			t.Errorf("  %s", m)
		}
	}

	// Authentication throttling uses the same structured Problem contract as
	// every other 429, so the shared response must retain problem+json.
	if media, ok := spec.Responses["429"]; ok {
		if !media["application/problem+json"] {
			t.Errorf("429 must declare application/problem+json")
		}
	}
}

// scanErrorCodes parses errors.go for Code* constants and the
// StatusForCode function's switch cases. Returns code -> status.
//
// Anchored on the StatusForCode FuncDecl name rather than structural
// pattern matching, so a refactor that replaces the switch with a
// map[string]int (or any other shape) fails loudly here with a clear
// message instead of silently producing an empty statusFor and
// surfacing as "no response in spec" for every code in CI.
func scanErrorCodes(path string) (map[string]int, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
	if err != nil {
		return nil, err
	}

	// 1. Collect all Code* constants.
	codes := map[string]string{} // code-name -> string value
	ast.Inspect(f, func(n ast.Node) bool {
		vs, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		for _, name := range vs.Names {
			if !strings.HasPrefix(name.Name, "Code") {
				continue
			}
			if len(vs.Values) == 0 {
				continue
			}
			lit, ok := vs.Values[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				continue
			}
			v, err := strconvUnquote(lit.Value)
			if err != nil {
				continue
			}
			codes[name.Name] = v
		}
		return true
	})

	// 2. Find the StatusForCode function and walk its body's switch.
	// Anchoring by name (instead of structural pattern matching any
	// switch with Code* cases) means a refactor that replaces the
	// switch — e.g. with a map[string]int lookup or a table-driven
	// function — fails here with a clear message rather than
	// silently producing an empty statusFor.
	statusFor, err := walkStatusForCode(f, codes)
	if err != nil {
		return nil, err
	}

	// Sanity: if we found Code* constants but no status mappings, the
	// walker almost certainly lost the function — fail loudly with a
	// pointed message instead of letting CI drown in false positives.
	if len(codes) > 0 && len(statusFor) == 0 {
		return nil, fmt.Errorf(
			"scanErrorCodes: found %d Code* constants but no status mappings — "+
				"StatusForCode(refactor) shape may have changed. Update %s accordingly",
			len(codes), path)
	}

	// Filter out codes that are intentionally not in the customer spec
	// (CLI auth flow). The walker returns all Code* -> status pairs;
	// the parity test sees only the ones we want documented.
	filtered := map[string]int{}
	for stringCode, status := range statusFor {
		if isExcludedCode(stringCode, codes) {
			continue
		}
		filtered[stringCode] = status
	}
	return filtered, nil
}

// isExcludedCode reports whether a string-code value comes from a
// Code* constant in codeExclude. codes is the raw constant-name ->
// string-code map produced by the walker.
func isExcludedCode(stringCode string, codes map[string]string) bool {
	for constName, codeValue := range codes {
		if codeValue != stringCode {
			continue
		}
		if codeExclude[constName] {
			return true
		}
	}
	return false
}

// walkStatusForCode finds the FuncDecl named "StatusForCode" and walks
// the case clauses of its body's (Type)SwitchStmt. Each clause may
// contain both Code* Idents and an http.StatusXxx call; the call
// supplies the status and the Idents supply the codes.
func walkStatusForCode(f *ast.File, codes map[string]string) (map[string]int, error) {
	statusFor := map[string]int{}

	var fn *ast.FuncDecl
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		if gd.Name.Name == "StatusForCode" {
			fn = gd
			break
		}
	}
	if fn == nil {
		return nil, fmt.Errorf("StatusForCode function not found in errors.go")
	}
	body := fn.Body
	if body == nil {
		return nil, fmt.Errorf("StatusForCode has no body (abstract or build-tagged-out? check //go:build tags)")
	}

	// Find the (Type)SwitchStmt. We accept both forms — current
	// implementation is a *ast.SwitchStmt (switch code { ... }) but
	// tolerate a TypeSwitchStmt too in case a future refactor lands.
	var sw ast.Stmt
	for _, stmt := range body.List {
		if _, ok := stmt.(*ast.SwitchStmt); ok {
			sw = stmt
			break
		}
		if _, ok := stmt.(*ast.TypeSwitchStmt); ok {
			sw = stmt
			break
		}
	}
	if sw == nil {
		return nil, fmt.Errorf("StatusForCode body has no (Type)SwitchStmt — refactor may have replaced it; update spec_compliance_test.go")
	}

	// Pick the body of whichever kind we found.
	var cases []ast.Stmt
	switch s := sw.(type) {
	case *ast.SwitchStmt:
		cases = s.Body.List
	case *ast.TypeSwitchStmt:
		// TypeSwitchStmt assigns the tag to an implicit variable; not
		// the current shape. Returned empty to be safe.
		_ = s
		return statusFor, nil
	}

	for _, stmt := range cases {
		cc, ok := stmt.(*ast.CaseClause)
		if !ok {
			continue
		}
		// Case labels: collect Code* Ident references (= the codes
		// that map to this case's status).
		var codesHere []string
		for _, expr := range cc.List {
			id, ok := expr.(*ast.Ident)
			if !ok || !strings.HasPrefix(id.Name, "Code") {
				continue
			}
			if v, ok := codes[id.Name]; ok {
				codesHere = append(codesHere, v)
			}
		}
		// Case body: look for `return http.StatusXxx` and grab the
		// status. The current shape is `case X, Y: return http.StatusZ`
		// but we tolerate `return foo(http.StatusZ)` or an assignment
		// to a status variable — any function call to http.StatusXxx
		// in the case body counts.
		status, hasStatus := extractStatusFromCaseBody(cc.Body)
		if hasStatus {
			for _, c := range codesHere {
				statusFor[c] = status
			}
		}
	}
	return statusFor, nil
}

// extractStatusFromCaseBody walks an AST case-clause body looking for an
// http.StatusXxx identifier — either as a direct return value or as
// an argument to a function call (e.g. return NewProblem(
// http.StatusForbidden, ...)). The first match wins; if none is found,
// returns hasStatus=false so the case is treated as a fall-through and
// the caller doesn't assign codes to it.
func extractStatusFromCaseBody(body []ast.Stmt) (int, bool) {
	var found int
	var seen bool
	ast.Inspect(&ast.BlockStmt{List: body}, func(n ast.Node) bool {
		if seen {
			return false
		}
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		if s, ok := httpStatusByIdent[id.Name]; ok {
			found = s
			seen = true
			return false
		}
		return true
	})
	return found, seen
}

// httpStatusByIdent maps net/http status identifiers to their numeric value.
// StatusContinue, StatusSwitchingProtocols, etc. omitted — only the
// statuses that pkg/api/errors.go actually uses.
var httpStatusByIdent = map[string]int{
	"StatusForbidden":             403,
	"StatusTooManyRequests":       429,
	"StatusRequestEntityTooLarge": 413,
	"StatusBadRequest":            400,
	"StatusServiceUnavailable":    503,
	"StatusUnauthorized":          401,
	"StatusNotFound":              404,
	"StatusConflict":              409,
	"StatusUnprocessableEntity":   422,
	"StatusGone":                  410,
}
