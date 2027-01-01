package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/edgerules"
	"github.com/onebox-faas/faas/pkg/builderslots"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/operations/generaladmission"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	runtimeConfigTenantSurfaces  = "tenant_surfaces_enabled"
	runtimeConfigDomainDoctor    = "domain_doctor_enabled"
	runtimeConfigDomainDoctorTTL = "domain_doctor_ttl_seconds"
	// runtimeConfigStatusExcludedAccounts lists the internal accounts (test,
	// probe, release-acceptance) whose deployments the public status page's
	// deployment-success indicator leaves out (prod 2026-11-22: two internal
	// accounts alone met the two-tenant breach rule).
	runtimeConfigStatusExcludedAccounts = "status_excluded_account_ids"
	// runtimeConfigAppNameBlocklist lists app names (and * patterns) no
	// account may newly take: brand and phishing names under the apps
	// domain. A create answers it like a taken name, so deploys fall back
	// to a suffixed name; existing apps keep theirs.
	runtimeConfigAppNameBlocklist                   = "app_name_blocklist"
	runtimeConfigDataPlacement                      = "data_placement_enabled"
	runtimeConfigAppErrors                          = "app_errors_enabled"
	runtimeConfigRekey                              = "rekey_enabled"
	runtimeConfigMixedCaseSecretKeys                = "mixed_case_secret_keys_enabled"
	runtimeConfigProjectAddAppManaged               = "project_add_app_managed_enabled"
	runtimeConfigProjectReleaseStart                = "project_release_start_enabled"
	runtimeConfigHSTS                               = "hsts_enabled"
	runtimeConfigS3                                 = "s3_enabled"
	runtimeConfigPrivateServiceTCP                  = "private_service_tcp_enabled"
	runtimeConfigObjectStorageOverCeiling           = "object_storage_over_ceiling_deletion"
	runtimeConfigFrontendHosting                    = "frontend_hosting_enabled"
	runtimeConfigFrontendHostingDurable             = "frontend_hosting_durable_routing_enabled"
	runtimeConfigFrontendHostingConfig              = "frontend_hosting_config_enabled"
	runtimeConfigFrontendHostingPreviews            = "frontend_hosting_previews_enabled"
	runtimeConfigFrontendHostingHistory             = "frontend_hosting_history_enabled"
	runtimeConfigFrontendHostingRetention           = "frontend_hosting_retention_enabled"
	runtimeConfigFrontendHostingCancellation        = "frontend_hosting_cancellation_enabled"
	runtimeConfigFrontendHostingPreviewReservations = "frontend_hosting_preview_reservations_enabled"
	runtimeConfigFrontendHostingActivity            = "frontend_hosting_activity_enabled"
	runtimeConfigFrontendHostingCISetup             = "frontend_hosting_ci_setup_enabled"
	runtimeConfigFrontendHostingDiagnostics         = "frontend_hosting_diagnostics_enabled"
	runtimeConfigFrontendHostingOIDC                = "frontend_hosting_oidc_enabled"
	runtimeConfigFrontendHostingAutomation          = "frontend_hosting_automation_enabled"
	runtimeConfigFrontendHostingAnalytics           = "frontend_hosting_analytics_enabled"
	runtimeConfigFrontendHostingDomains             = "frontend_hosting_domains_enabled"
	runtimeConfigAPIMonetization                    = "api_monetization_enabled"
	runtimeConfigSandboxRunningBillingMode          = "sandbox_running_billing_mode"
	runtimeConfigSandboxRunningBillingLiveDate      = "sandbox_running_billing_live_date"
	runtimeConfigProductControlPlanPricing          = "product_control_plan_pricing_enabled"
	runtimeConfigProductControlUsagePricing         = "product_control_usage_pricing_enabled"
	runtimeConfigProductControlSignup               = "product_control_signup_enabled"
	runtimeConfigProductControlCustomerMCP          = "product_control_customer_mcp_enabled"
	runtimeConfigProductControlMCPDiscoveryRate     = "product_control_mcp_discovery_per_minute"
	runtimeConfigPlatformReleasePause               = runtimeconfig.KeyPlatformReleasePause
	runtimeConfigFullEnvironmentClones              = runtimeconfig.KeyFullEnvironmentClones
	runtimeConfigOperationsGeneralAdmission         = runtimeconfig.KeyOperationsGeneralAdmission
	runtimeConfigOperationsGeneralAdmissionKinds    = runtimeconfig.KeyOperationsGeneralAdmissionKinds
	runtimeConfigFullEnvironmentCloneAdmission      = "full_environment_clone_admission_enabled"
	runtimeConfigStageAPIConsumers                  = "stage_api_consumers_enabled"
	runtimeConfigStageAlertRules                    = "stage_alert_rules_enabled"
	runtimeConfigStageStoredWorkflows               = "stage_stored_workflows_enabled"
	runtimeConfigStageWorkflowNameReuse             = state.StageWorkflowNameReuseRuntimeKey
	runtimeConfigEnvironmentBranches                = "environment_branches_enabled"
	runtimeConfigEnvironmentBranchPRPreviews        = "environment_branch_pr_previews_enabled"
	runtimeConfigSecretRotationDigest               = "secret_rotation_digest_enabled"
	runtimeConfigManagedPostgresAwakeEmail          = "managed_postgres_awake_email_enabled"
	runtimeConfigManagedPostgresNoticeEmail         = "managed_postgres_notice_email_enabled"

	// Platform flags (ADR-1700) are catalogued from pkg/platformflags; their
	// values are a flag definition or the shared account groups.
	runtimeConfigKindPlatformFlag       = "platform_flag"
	runtimeConfigKindPlatformFlagGroups = "platform_flag_groups"
	runtimeConfigKindPlatformFlagOptIns = "platform_flag_opt_ins"
	runtimeConfigCategoryPlatformFlags  = "Platform flags"

	// runtimeConfigKindBuilderSlots is `builder_slots`' per-node object
	// (ADR-20261118154632); pkg/builderslots validates it.
	runtimeConfigKindBuilderSlots = "builder_slots"

	// runtimeConfigManagedPostgresPolicy is the managed PostgreSQL operator
	// policy apid applies without a restart (managedpostgres.LivePolicy):
	// provisioning switch, per-account limit, fleet, usage ceilings and
	// rates, production approval. Its kind has the same name.
	runtimeConfigManagedPostgresPolicy     = "managed_postgres_policy"
	runtimeConfigKindManagedPostgresPolicy = "managed_postgres_policy"

	// runtimeConfigAppTaskConcurrency caps each account's app tasks running
	// at once, per plan (pkg/api/app_task_concurrency.go). Its kind has the
	// same name.
	runtimeConfigAppTaskConcurrency = "app_task_concurrency"
	// runtimeConfigKindCustomerEmailPolicy is customer_email_policy
	// (api.CustomerEmailPolicy, ADR-20261209094951): trust pools and IP
	// warm-up. maild applies it; apid only validates and stores it.
	runtimeConfigKindCustomerEmailPolicy = "customer_email_policy"
	runtimeConfigKindAppTaskConcurrency  = "app_task_concurrency"
	// runtimeConfigAppTaskQueueDepth is how many more batch commands may
	// wait queued past the cap, per plan. Same object shape as the cap.
	runtimeConfigAppTaskQueueDepth     = "app_task_queue_depth"
	runtimeConfigKindAppTaskQueueDepth = "app_task_queue_depth"

	// runtimeConfigSandboxEphemeralShape raises ephemeral sandbox sessions'
	// RAM and vCPU caps per plan (ADR-20261128180407 §3,
	// api.SandboxEphemeralShapePolicy). Its kind has the same name.
	runtimeConfigSandboxEphemeralShape     = "sandbox_ephemeral_shape"
	runtimeConfigKindSandboxEphemeralShape = "sandbox_ephemeral_shape"

	// runtimeConfigKindEdgeWAFEmergencyRules is api.EdgeWAFEmergencyRulesKey's
	// rule set (ADR-20261202210153). apid checks its shape; gregalectl and
	// every gateway compile the SecLang.
	runtimeConfigKindEdgeWAFEmergencyRules = "edge_waf_emergency_rules"

	// pg_notify is deliberately only a wake-up signal. This repair interval
	// bounds convergence when a notification is lost during a database or
	// listener reconnect, while keeping the hot path independent of a polling
	// request from the operator console.
	runtimeConfigReconcileInterval = 5 * time.Second
)

type runtimeConfigDefinition struct {
	Key         string
	Label       string
	Description string
	Category    string
	Kind        string
	Default     json.RawMessage
	ApplyMode   state.RuntimeConfigApplyMode
	// ControllerEnabled is true only when this deployment has a live
	// consumer for the non-hot apply workflow. Hot settings use the same
	// field to advertise that their watcher/apply path is present.
	ControllerEnabled bool
	Mutable           bool
	Sensitive         bool
	// Validate, when set, checks the value after its kind's check: the
	// key's own bounds (ADR-20261101215228).
	Validate func(json.RawMessage) error
}

var runtimeConfigCatalog = []runtimeConfigDefinition{
	{Key: runtimeConfigFrontendHostingConfig, Label: "Internal hosting release configuration", Description: "Admit release redirects, response headers and custom 404 pages. Worker serving has a separate default-off switch.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigFrontendHostingPreviews, Label: "Internal hosting private previews", Description: "Admit immutable private release previews. Worker serving has a separate default-off switch.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigFrontendHostingHistory, Label: "Internal hosting release history", Description: "Admit caller-provided provenance, record accepted promotions transactionally, and expose bounded history.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigFrontendHostingRetention, Label: "Internal hosting retention", Description: "Opt in to per-site automatic retirement of abandoned uploads and expired never-published CI releases.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigFrontendHostingCancellation, Label: "Internal hosting CI cancellation", Description: "Cancel an exact owned CI run and queue safe resource cleanup; operator only.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigFrontendHostingPreviewReservations, Label: "Internal hosting preview reservations", Description: "Reserve preview capacity atomically at explicit CI admission and show stored capacity.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigFrontendHostingActivity, Label: "Internal hosting deployment activity", Description: "List bounded stored CI intent and release/preview evidence without mutations or provider probes.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigFrontendHostingCISetup, Label: "Internal hosting GitHub setup", Description: "Render and preflight reviewed deployment configuration without repository writes or deployments.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigFrontendHostingDiagnostics, Label: "Internal hosting diagnostics", Description: "Read stored site and CI evidence with safe recovery guidance. Does not probe or mutate providers.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigFrontendHostingOIDC, Label: "Internal hosting GitHub OIDC", Description: "Exchange explicitly trusted GitHub job identities for short-lived site staging and private preview credentials.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigFrontendHostingAutomation, Label: "Internal hosting automation", Description: "Admit one-site staging/preview credentials and durable CI runs. No production promotion authority.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigFrontendHostingAnalytics, Label: "Internal hosting traffic analytics", Description: "Read approximate provider traffic observations for owned internal sites. Worker collection has an independent default-off switch.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigFrontendHostingDomains, Label: "Internal hosting custom domains", Description: "Admit operator-only custom domain management. Existing domains continue safety reconciliation when disabled; the Worker has an independent serving switch.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigFrontendHosting, Label: "Internal frontend hosting", Description: "Enable operator-only static hosting management. Disabling expires leased routes within 120 seconds; durable sites continue serving. The independent Worker switch stops all traffic.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigFrontendHostingDurable, Label: "Internal durable frontend routing", Description: "Create new static sites with durable edge routing. Existing sites keep their routing mode. Disabling does not stop existing durable sites or their safety reconciliation; the Worker has a separate durable-routing switch.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigAPIMonetization, Label: "API monetization", Description: "Expose rate cards, plans, statements, invoice exports, billing runs and their enforcement for every account. To release it to some accounts only, leave this off and use the api_monetization platform flag. Disabled routes answer 404, background billing pauses and gateways stop enforcing monetization policy; stored data is kept.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigProductControlPlanPricing, Label: "Product Control plan pricing", Description: "Allow Product Control catalogs with plan fees or included starts (ADR-20261021154511). Enable only after every apid replica runs the release that prices them; disabling refuses new such catalogs and keeps published ones.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigProductControlUsagePricing, Label: "Product Control usage pricing", Description: "Allow Product Control catalogs with usage-priced features (ADR-20261216100339 amendment 1); they also need product_control_plan_pricing_enabled. Enable only after every apid replica runs the release that reserves and bills units; disabling refuses new such catalogs and keeps published ones.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigProductControlSignup, Label: "Product Control self-serve signup", Description: "Let visitors sign up and create their own workspace in Product Control products whose catalog offers signup, and keep a card on file through the product's Stripe (ADR-20261022100735). Disabling hides every signup offer and refuses new signups; existing workspaces keep working.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigProductControlCustomerMCP, Label: "Product Control customer MCP server", Description: "Allow Product Control catalogs with an mcp block and serve their customer MCP server (ADR-20261223083954). Enable only after every apid replica runs the release that keeps the block; disabling refuses new such catalogs and answers the server's route as missing.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigOperationsGeneralAdmission, Label: "Operations general admission", Description: "Admit new Operations of every kind (HTTP, workflow and job) for any account whose operations platform flag is on, without a preview cohort (ADR-20261017102231 amendment 2). Off falls back to each node's preview cohort file. Turn on only after every apid and gatewayd-internal runs the release that reads it; turning it off stops new admission and keeps accepted work running.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigOperationsGeneralAdmissionKinds, Label: "Operations general admission kinds", Description: "Comma-separated execution families general admission opens: http, workflow, job (ADR-20261017102231 amendment 2). Remove one to stop admitting new Operations of that kind without closing the others; empty admits none. Accepted work keeps running. Has no effect while operations_general_admission is off.", Category: "Feature flags", Kind: "string", Default: json.RawMessage(`"` + generaladmission.DefaultKinds + `"`), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: generaladmission.ValidateKindsSetting},
	{Key: runtimeConfigFullEnvironmentClones, Label: "Full environment clone machinery", Description: "Run what only full environment clones use (ADR-590): schedd's wake and migration ownership recorders, gateway clone readiness reads for stage URLs, and apid's clone coordinator. Full clones are not admitted yet. Turn this on and wait for every daemon's apply receipt before admitting them; it cannot be turned off while admission is open or a clone is unfinished. Partial environment clones never need it.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigStageAPIConsumers, Label: "Stage API consumers", Description: "Let owners create API consumers in a stage (ADR-20261104120000). Turn on only after every gatewayd-internal runs the release that keeps stage keys off production hosts.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigStageAlertRules, Label: "Stage alert rules", Description: "Let owners create and enable alert rules in a stage (ADR-20261104120000). Turn on only after every meterd and gatewayd-internal runs the release that evaluates a stage rule over the stage's own requests and invocations.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigStageWorkflowNameReuse, Label: "Stage workflow name reuse", Description: "Let a stage's stored workflow take a name production or another stage of the app already uses, and let full environment clones copy the source's stored workflows into the stage disabled (ADR-20261104120000 amendment 2026-11-29). Turn on only after every apid and schedd runs the release that keys stored workflows by app, name and environment.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigStageStoredWorkflows, Label: "Stage stored workflows", Description: "Let owners create, edit, publish and enable stored workflows in a stage (ADR-20261104120000); a stage runs its manual and schedule workflows on its own deployment. Turn on only after every apid and schedd runs the release that keeps a stage's workflows out of production's lists and schedules them on the stage.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigFullEnvironmentCloneAdmission, Label: "Full environment clone admission", Description: "Admit env create --full for sources without managed data (ADR-20261024123122). Turn on only after full_environment_clones_enabled has an apply receipt from every daemon; admission also needs that switch on.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeconfig.KeyGuestVCPUFromCPUApps, Label: "Apps whose CPU follows plan RAM (retired)", Description: "Retired (ADR-20261109172421): every app instance's CPU follows its size, so no daemon reads this; the entry stays read-only for the value already stored. Was: Comma-separated app IDs, or * for every app, that book their plan's CPU baseline and boot one guest vCPU per guest_vcpu_millicores of CPU ceiling (ADR-20261101160231). Empty keeps every app on its plan. A listed app cold-boots once: its snapshots were taken at the other vCPU count. List Scale apps only once every node runs a release that accepts a two-core ceiling.", Category: "Retired", Kind: "string", Default: json.RawMessage(`""`), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: false, Mutable: false, Validate: validateGuestVCPUApps},
	{Key: runtimeconfig.KeyAppCPUBaselineMillicoresPerGB, Label: "CPU baseline per GB of plan RAM (retired)", Description: "Retired (ADR-20261109172421): every app instance's CPU follows its size, so no daemon reads this; the entry stays read-only for the value already stored. Was: Millicores a listed app's instance books per GB of plan RAM, and its share on a busy node (ADR-20261101215228). 1000 gives 250 m Free, 500 m Hobby, 1,000 m Pro, 2,000 m Scale.", Category: "Retired", Kind: "integer", Default: json.RawMessage("1000"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: false, Mutable: false, Validate: validateIntSetting(api.AppCPUBaselineMillicoresPerGBMin, api.AppCPUBaselineMillicoresPerGBMax, api.ValidAppCPUBaselineMillicoresPerGB)},
	{Key: runtimeconfig.KeyAppCPUCeilingFloorMillicores, Label: "Lowest CPU ceiling (retired)", Description: "Retired (ADR-20261109172421): every app instance's CPU follows its size, so no daemon reads this; the entry stays read-only for the value already stored. Was: The lowest burst ceiling (cpu.max) a listed app's plan gets: 250, 500, or whole cores up to 2000 (ADR-20261101215228). A ceiling is never above what this release's vmmd accepts for the plan.", Category: "Retired", Kind: "integer", Default: json.RawMessage("1000"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: false, Mutable: false, Validate: validateIntSetting(api.AppCPUCeilingFloorMillicoresMin, api.AppCPUCeilingFloorMillicoresMax, api.ValidAppCPUCeilingFloorMillicores)},
	{Key: runtimeconfig.KeyGuestVCPUMillicores, Label: "Millicores per guest vCPU (retired)", Description: "Retired (ADR-20261109172421): every app instance's CPU follows its size, so no daemon reads this; the entry stays read-only for the value already stored. Was: A listed app boots one guest vCPU per this many millicores of CPU ceiling, never more than its plan's count (ADR-20261101215228). Changing it makes listed apps cold-boot once.", Category: "Retired", Kind: "integer", Default: json.RawMessage("1000"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: false, Mutable: false, Validate: validateIntSetting(api.GuestVCPUMillicoresMin, api.GuestVCPUMillicoresMax, api.ValidGuestVCPUMillicores)},
	{Key: runtimeconfig.KeyAppRequestConcurrencyDefault, Label: "Requests per instance (default)", Description: "Requests one instance of an app that declares no per_instance_concurrency takes at once, on every plan (ADR-20261101215228). 0 keeps each plan's concurrency_per_vm (Free 4, Hobby 5, Pro 25, Scale 80). Gateways, schedd and apid apply it; it is capped at app_request_concurrency_max when that is set, else at the plan's bound.", Category: "Plan requests", Kind: "integer", Default: json.RawMessage("0"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateRequestConcurrencySetting},
	{Key: runtimeconfig.KeyAppRequestConcurrencyMax, Label: "Requests per instance (maximum)", Description: "The largest per_instance_concurrency an app may declare, on every plan, and what vmmd admits to an instance of an app without one (ADR-20261101215228). 0 keeps each plan's concurrency_per_vm. Set it only once every vmmd runs a release that takes the limit from the wake; an older vmmd keeps the plan bound and answers App busy above it.", Category: "Plan requests", Kind: "integer", Default: json.RawMessage("0"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateRequestConcurrencySetting},
	{Key: runtimeconfig.KeyGatewayAwaitingResponseMax, Label: "Gateway request backlog", Description: "App requests one gatewayd-internal holds before their response head is written, waiting for a wake, a concurrency slot or the guest's first byte. Past it the gateway answers 503 gateway_overloaded with Retry-After at once instead of holding more, so a node saturated on CPU sheds load instead of running gatewayd-internal out of memory. A waiting request holds about 100 KB; raise the unit's MemoryMax and GOMEMLIMIT before raising this far. gateway_requests_awaiting_response shows how close a gateway is.", Category: "Plan requests", Kind: "integer", Default: json.RawMessage(strconv.Itoa(api.GatewayAwaitingResponseMax)), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateIntSetting(api.GatewayAwaitingResponseMaxMin, api.GatewayAwaitingResponseMaxMax, api.ValidGatewayAwaitingResponseMax)},
	{Key: runtimeconfig.KeyCPUAdmission, Label: "CPU admission (retired)", Description: "Retired (ADR-20261109172421): CPU never refuses work, so no daemon reads this; the entry stays read-only for the value already stored. Was: Whether schedd refuses work for the per-node vCPU and CPU budgets (ADR-20261109172421). enforce refuses as before; observe admits on memory alone, prefers nodes with CPU room, and counts what the CPU gates would have refused in schedd_cpu_admission_would_refuse_total.", Category: "Retired", Kind: "enum", Default: json.RawMessage(`"enforce"`), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: false, Mutable: false, Validate: validateCPUAdmission},
	{Key: runtimeconfig.KeyCPUSizeApps, Label: "Apps whose CPU follows instance size (retired)", Description: "Retired (ADR-20261109172421): every app instance's CPU follows its size, so no daemon reads this; the entry stays read-only for the value already stored. Was: Comma-separated app IDs, or * for every app, whose CPU follows instance size instead of plan (ADR-20261109172421): one guest vCPU per GB of instance RAM, a cpu.weight of one per 16 MB, no CPU quota unless the app chose 250 or 500 millicores, and a booking of its RAM's CPU baseline. Empty keeps every app on its plan; it takes precedence over guest_vcpu_from_cpu_apps. A listed app whose vCPU count changes cold-boots once. Before listing apps: every node runs a vmmd that accepts cpu_weight and cpu_uncapped, and cpu_admission is observe (the durable guard still books the plan's vCPUs); turn snapshot_refresh on before listing many.", Category: "Retired", Kind: "string", Default: json.RawMessage(`""`), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: false, Mutable: false, Validate: validateGuestVCPUApps},
	{Key: runtimeconfig.KeySnapshotRefresh, Label: "Snapshot refresh after a release", Description: "After a node takes a release, find the snapshots of recently active apps that the release made stale (ADR-20261106214916). off does nothing; shadow logs and counts them without booting anything; on boots each one on its node, captures a fresh snapshot and parks it, unbilled.", Category: "Snapshots", Kind: "enum", Default: json.RawMessage(`"off"`), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateSnapshotRefresh},
	{Key: runtimeconfig.KeySnapshotCleanRecapture, Label: "Clean init snapshot recapture", Description: "When an instance parks and its deployment has no usable init snapshot on that node (ADR-20261115113000). on destroys the used instance instead of snapshotting its memory and boots, primes, snapshots and parks a fresh instance on the node in the background, unbilled, while the node keeps its headroom; wakes cold-boot until it lands. off snapshots the used instance at park, including the state its requests left in memory.", Category: "Snapshots", Kind: "enum", Default: json.RawMessage(`"on"`), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateSnapshotCleanRecapture},
	{Key: runtimeconfig.KeyBuilderElasticSlots, Label: "Elastic builder slots", Description: "Per-node builder slots that follow builder_slots without a restart (ADR-20261118154632). on lets each node run its reserved builds plus borrowed ones that use only memory its tenant slice is not using, and give it back: builderd cancels and requeues the newest borrowed build above 85% of the tenant slice and vmmd destroys one above 92%, so a build never OOM-kills, refuses or evicts a tenant. off keeps the fixed two-slot builder and the static build slices.", Category: "Builds", Kind: "enum", Default: json.RawMessage(`"` + api.DefaultBuilderElasticSlots + `"`), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateBuilderElasticSlots},
	{Key: runtimeconfig.KeySandboxNodeMinFreeDiskGB, Label: "Sandbox node free-disk floor (GB)", Description: "Free disk, in GB, a compute node keeps for ephemeral sandbox sessions (ADR-20261027090013, amendment workspace disk). Each session's drive1 is sparse-extended to its plan's workspace (2, 4 or 10 GB) and nothing reserves that space, so vmmd refuses a new session for capacity while the filesystem holding its drive1 has less than this free; schedd then tries again. Running sessions are not touched. 0 turns the floor off.", Category: "Operational policies", Kind: "integer", Default: json.RawMessage(strconv.Itoa(api.SandboxNodeMinFreeDiskGBDefault)), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateIntSetting(0, api.SandboxNodeMinFreeDiskGBMax, api.ValidSandboxNodeMinFreeDiskGB)},
	{Key: runtimeconfig.KeySandboxVolumeNodeBudgetGB, Label: "Sandbox volume disk per node (GB)", Description: "Volume disk, in GB, a compute node gives to live sandbox sessions, the copies jobs write and the ones apps read (ADR-20261230101742, ADR-20270101200000). Sessions and jobs count their volumes at full size, whatever they hold yet; one that does not fit is refused for capacity and tried again. Running sessions keep their volumes when this is lowered. The free-disk floor applies as well. 0 lifts the budget; any other value must fit the largest session a plan allows.", Category: "Operational policies", Kind: "integer", Default: json.RawMessage(strconv.Itoa(api.SandboxVolumeNodeBudgetGBDefault)), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateSandboxVolumeBudget},
	{Key: api.CustomerEmailPolicyKey, Label: "Customer email policy", Description: "Customer email pools and IP warm-up, applied by maild without a restart (ADR-20261209094951): {\"trust\": {\"min_age_days\": 30, \"min_delivered\": 1000, \"max_bounce_bp\": 400, \"max_complaint_bp\": 8}, \"warmup\": {\"first_day_per_ip\": 200, \"max_per_ip\": 50000}, \"pools\": {\"new\": {\"ips\": 2, \"warmup_started_on\": \"2026-12-15\"}, \"established\": {\"ips\": 2}}}. An account moves from the new pool to established once it is min_age_days old and has had min_delivered emails delivered over 30 days with bounce and complaint rates (basis points) under the maxima. A pool with warmup_started_on sends at most first_day_per_ip per IP on that day, doubling daily up to max_per_ip; mail past the cap waits for the next UTC day. A field left out keeps its default.", Category: "Operational policies", Kind: runtimeConfigKindCustomerEmailPolicy, Default: api.CustomerEmailPolicyDefaultJSON(), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigAppTaskConcurrency, Label: "App task concurrency", Description: "How many app tasks (`app exec`, interactive sessions, `app cp`, `app port-forward`) one account may have running at once, by plan: {\"free\": 2, \"hobby\": 4, \"pro\": 10, \"scale\": 25}. Past it, batch commands wait queued up to app_task_queue_depth and sessions are refused. A plan left out keeps its default; 0 refuses every new task on that plan. Release commands, command crons and platform probes (binding verification, Data API inspection) are not counted. Lowering a cap never cancels a running task.", Category: "Operational policies", Kind: runtimeConfigKindAppTaskConcurrency, Default: api.AppTaskConcurrencyDefaultsJSON(), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigAppTaskQueueDepth, Label: "App task queue depth", Description: "How many more batch `app exec` commands one account may have waiting queued once it has its app_task_concurrency cap running, by plan: {\"free\": 10, \"hobby\": 25, \"pro\": 100, \"scale\": 250}. schedd starts each as a slot frees; a queued task holds no VM. A plan left out keeps its default; 0 refuses at the cap. Interactive sessions, `app cp` and `app port-forward` never wait. Applies to new tasks: tasks already queued keep the cap they were admitted under.", Category: "Operational policies", Kind: runtimeConfigKindAppTaskQueueDepth, Default: api.AppTaskQueueDepthDefaultsJSON(), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigSandboxEphemeralShape, Label: "Sandbox ephemeral session shape", Description: "Raise ephemeral sandbox sessions' RAM and vCPU caps by plan: {\"enabled\": true, \"plans\": {\"pro\": {\"ram_mb\": 8192, \"vcpu\": 4}}}. Disabled, sessions keep the agent-run caps and may not name vcpu. A plan left out keeps those caps. Sessions above 4096 MB or 2 vCPU start only on FAAS_SCHEDD_SANDBOX_LARGE_NODES. Release agentd and schedd before enabling it (ADR-20261128180407).", Category: "Operational policies", Kind: runtimeConfigKindSandboxEphemeralShape, Default: api.SandboxEphemeralShapeDefaultJSON(), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: api.SandboxIdentityKey, Label: "Sandbox identities", Description: "Let paid plans create sandbox sessions with an OIDC identity, and let those sessions mint tokens for it (ADR-20261223213000). Enable only after every apid and vmmd runs a release that has it and vmmd holds the workload identity key. Disabling refuses new sessions with an identity and new tokens at once; tokens already minted last up to 5 minutes.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: api.SandboxCLIAppGrantsKey, Label: "Sandbox CLI app grants", Description: "Allow new and existing grants for sandbox CLI app reads. Enable only after every sandbox control-plane and compute component enforces app-read restrictions. Disabling stops app reads while keeping existing sandbox and snapshot access restrictions.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigManagedPostgresPolicy, Label: "Managed PostgreSQL policy", Description: "Managed PostgreSQL operator policy, applied without a restart; a field left out keeps the provider registry file's value (FAAS_MANAGED_POSTGRES_CONFIG) or, for the approval, FAAS_MANAGED_POSTGRES_PRODUCTION_*: {\"provisioning_enabled\": true, \"max_databases_per_account\": 10, \"fleet\": {\"max_databases\": 80, \"max_monthly_cost_millicents\": 50000000}, \"usage\": {usage ceilings and provider rates}, \"production_approval\": {\"backend_id\", \"backend_fingerprint\", \"approved_at\", \"until\"} (at most 90 days), \"suspend_timeout_seconds\": 120 (scale-to-zero idle timeout, 60..604800, default 120; new databases take it at once, existing ones the next time their compute is suspended)}. A value this platform's registry would refuse (an unknown backend, an invalid merged usage policy) is not stored. Backends, usage metering on/off and its collection timing stay in the file.", Category: "Managed PostgreSQL", Kind: runtimeConfigKindManagedPostgresPolicy, Default: json.RawMessage(`{}`), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: api.EdgeWAFEmergencyRulesKey, Label: "WAF emergency rules", Description: "Platform WAF rules for a new exploit, checked in-path for every app before its own rules (ADR-20261202210153): {\"rules\": [{\"id\": \"GM-0001\", \"title\", \"reference\" (CVE or advisory), \"mode\": \"observe\"|\"block\"|\"off\", \"rule\": one SecLang SecRule (a chain counts as one) whose id is 10000 + the GM number, phase 1 or 2, no disruptive actions}]}. At most 50 rules of 8 KiB. Use gregalectl waf-emergency, which compiles the set before it is stored; a gateway that cannot compile a value keeps its previous set and reports a failed apply. off is the kill switch.", Category: "Security", Kind: runtimeConfigKindEdgeWAFEmergencyRules, Default: json.RawMessage(`{"rules":[]}`), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeconfig.KeyBuilderSlots, Label: "Builder slots per node", Description: "Each node's builder slots while builder_elastic_slots is on (ADR-20261118154632): {\"default\": {\"reserved\": 1, \"max\": 2}, \"nodes\": {\"<node>\": {\"reserved\": 1, \"max\": 8}}}. reserved slots are funded out of tenant capacity and never give a build back; each node runs the reserved slots it is provisioned with (the deploy manifest's builder_reserved_slots, ADR-20261118154632 amendment 1), so reserved (1 to 4) cannot change that count. max includes them; the slots above reserved borrow idle tenant memory. A node runs at most its online CPUs / 2 builds and reports what it applied. Lowering max never cancels a running build.", Category: "Builds", Kind: runtimeConfigKindBuilderSlots, Default: builderslots.DefaultJSON(), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateBuilderSlots},
	{Key: runtimeconfig.KeyObjectInventoryQuiet, Label: "Quiet bucket inventory", Description: "How long a bucket's inventory stays fresh when nothing was written to it since its last listing, under gateway-safety accounting (ADR-20261110151628). off holds every bucket to 900 s; shadow still does, but classifies quiet buckets and counts drift when one's listing changes (faas_object_storage_inventory_drift_total); on keeps a quiet bucket's inventory for 24 h and lists it once a day. Move to on only after a shadow week with no drift.", Category: "Object storage", Kind: "enum", Default: json.RawMessage(`"off"`), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateObjectInventoryQuiet},
	{Key: runtimeconfig.KeySnapshotRefreshWindowHours, Label: "Snapshot refresh window (hours)", Description: "An app that parked on a node within this many hours is a snapshot refresh candidate on that node (ADR-20261106214916).", Category: "Snapshots", Kind: "integer", Default: json.RawMessage("168"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateIntSetting(api.SnapshotRefreshWindowHoursMin, api.SnapshotRefreshWindowHoursMax, api.ValidSnapshotRefreshWindowHours)},
	{Key: runtimeconfig.KeyDevPrimeServes, Label: "Developer environments serve from their prime", Description: "A gregale dev deployment goes live from its healthy prime instance instead of capturing, uploading and parking a snapshot first (ADR-20261122200000), which took about 25 to 45 s of every first sync and rebuild on prod. Its first snapshot is captured at its first idle park; until then a second instance, a restart or a wake after a failed park cold boots. Production, PR previews, environment branches and rehearsal runs keep the snapshot prime. Turn on only after every imaged accepts the developer_prime activation.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeconfig.KeyDevLayerUploadAsync, Label: "Developer layers upload in the background", Description: "imaged hands a gregale dev deployment off as soon as its app layer is in the build node's cache, and uploads the layer to object storage in the background (ADR-20261204195146); the upload was 3 to 33 s of every first sync and rebuild on prod. Only when the build ran on the app's owner node. Until the upload completes the deployment boots only on that node, and a boot that cannot fit there waits for the upload. Production, PR previews and environment branches always upload first. Turn on only after every schedd honours pending layers.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeconfig.KeyIdleLadderIdleOut, Label: "Idle ladder idle-out", Description: "schedd leaves an instance vmmd holds quiet-paused (idle ladder level 1 or deeper) running past its idle timeout and parks it at the ladder's snapshot level instead of freezing it (ADR-20261107122928 §3, amendment 6). Applies only to accounts the quiet_pause_unbilled platform flag releases, and only on schedds with the quiet pause ledger on. With no row each schedd runs its unit's FAAS_IDLE_LADDER_IDLE_OUT, whatever the default shown here. Deleting a row does not restore that value until schedd restarts: set false (or true) explicitly instead. A schedd without the ledger reports true as a failed apply.", Category: "Operational policies", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeconfig.KeyCronPrewake, Label: "Cron pre-wake", Description: "One minute before an app's next HTTP cron fire, schedd files a prewarm intent for an app with no resident instance, so the run finds it awake instead of restoring a snapshot (ADR-20261107122928 amendment 3, amendment 6). Applies only to accounts the quiet_pause_unbilled platform flag releases, and only on schedds running the prewarm drain. With no row each schedd runs its unit's FAAS_CRON_PREWAKE, whatever the default shown here. Deleting a row does not restore that value until schedd restarts: set false (or true) explicitly instead. Turning it off stops new intents only: intents already filed still wake their apps and hold them until 120 s after the cron fire. A schedd without the prewarm drain reports true as a failed apply.", Category: "Operational policies", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeconfig.KeyIdleInboundFlowsOnly, Label: "Idle parking ignores outbound connections", Description: "schedd's open-connection rule counts only the connections a peer opened toward an instance, so connections the app holds open itself (an agent dialing out, an idle database pool, a tunnel) no longer count as activity: it parks after its idle timeout and can be frozen early, scaled in, pressure-parked or evicted like an idle instance (ADR-20261107122928 amendment 10). Requests in flight, waitUntil tasks and inbound connections still keep it running. Applies to every plan. Nodes whose vmmd does not report the direction keep counting every connection. With no row each schedd runs its unit's FAAS_IDLE_INBOUND_FLOWS_ONLY, whatever the default shown here (on since ADR-20261107122928 amendment 11). Deleting a row does not restore that value until schedd restarts: set false (or true) explicitly instead.", Category: "Operational policies", Kind: "boolean", Default: json.RawMessage("true"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeconfig.KeyQuietPauseAfterMillis, Label: "Quiet pause delay (ms)", Description: "How long a function or between_requests app has nothing in flight before vmmd pauses it (ADR-1151, ADR-20261107122928 amendment 6). Paused time is unbilled where quiet_pause_unbilled releases the account, so a shorter delay bills less of each gap between requests; a resume adds about 1 ms. vmmd pauses within one 250 ms pass of the delay, and with its idle ladder on never waits longer than 1000 ms. A running instance keeps the delay it woke with until its next wake. Apps paused behind the activity guard keep the ladder's 1000 ms. 2000 is the built-in default; set it back to restore that, since deleting a row keeps the last value until schedd restarts. With vmmd's idle ladder in observe mode, below 1000 ms its level metrics still count instances paused for under 1 s as running.", Category: "Operational policies", Kind: "integer", Default: json.RawMessage("2000"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateIntSetting(api.QuietPauseAfterMillisMin, api.QuietPauseAfterMillis, api.ValidQuietPauseAfterMillis)},
	{Key: runtimeConfigEnvironmentBranches, Label: "Environment branches", Description: "Admit environment branches: lazy copies of a project environment whose workloads activate on first request (ADR-20261031193635). Managed PostgreSQL is copied as of the branch point and object storage is overlaid on the parent's buckets.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigEnvironmentBranchPRPreviews, Label: "Branch PR previews", Description: "Let projects choose branch-backed PR previews: each pull request gets environment branch pr-N of production and its head deploys into it (ADR-20261113121342). Needs environment branches; a project that chose them falls back to app previews while this is off.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigSecretRotationDigest, Label: "Secret rotation digest", Description: "Send the weekly secret rotation digest (ADR-20261205144951 §5): once per ISO week, from Monday 00:00 UTC, each account or organization owner with a sealed key overdue or due within a week gets one email naming up to 20 of them, never a value. With FAAS_INTERNAL_MAIL_SECRET_ROTATION_DUE_OUTBOX_ENABLED=1 on apid and maild it is queued in the internal mail outbox; otherwise apid mails it through the platform mailer (amendment 2026-12-10). Turning it off stops the next pass; a digest already queued is still delivered.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigManagedPostgresAwakeEmail, Label: "Managed Postgres awake email", Description: "Mail the weekly managed PostgreSQL awake notice (ADR-20261125231222 amendment 2026-12-10) through the platform mailer when the internal mail outbox is off: once per database and week, to the account that owns a database one cause kept awake for at least the notice threshold. Turning it off stops the next pass; a notice not yet mailed stays pending for its email lifetime.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigManagedPostgresNoticeEmail, Label: "Managed Postgres notice emails", Description: "Mail the managed PostgreSQL compute cap, egress hold, restore slot and plan excess emails (ADR-20261025094915 amendment 2026-12-15) through the platform mailer when the internal mail outbox is off. Each is sent, then recorded as mailed; a plan excess database is deleted only on a date its email named, so with this off (and no outbox) nothing is mailed and nothing is deleted. Turning it off stops the next sweep; a notice not yet mailed stays pending for its email lifetime.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigObjectStorageOverCeiling, Label: "Object storage over-ceiling deletion", Description: "Rollout of deleting object storage held above an account's ceiling after 30 days' notice (ADR-20261111123000). off: nothing. shadow: record each account's clock and log it, with no customer effect. notify: also show the deletion date in the usage API. on: reserved for deletion. Run notify for at least 30 days before on.", Category: "Feature flags", Kind: "enum", Default: json.RawMessage(`"off"`), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateObjectStorageOverCeiling},
	{Key: runtimeConfigPrivateServiceTCP, Label: "Private service TCP", Description: "Kill switch for private TCP between services (ADR-576, the deploy manifest's service_tcp: node, listener and dns). Managed Redis is reached only that way, so while this is off redis create, Compose Redis provisioning and the managed-redis capability are refused instead of creating caches nothing can connect to. Turn it off when a compute node loses the service TCP listener, and back on once service_tcp is converged on every node. Existing caches keep running either way.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("true"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigS3, Label: "S3 object storage", Description: "Allow bucket provisioning and new signed URLs. Disabling preserves metadata and cleanup; existing URLs expire normally. Provider configuration is still required.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigTenantSurfaces, Label: "Tenant surfaces", Description: "Expose the tenant surface and certificate lifecycle API.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigDomainDoctor, Label: "Domain doctor", Description: "Run DNS and certificate readiness probes for customer domains.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("true"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigStatusExcludedAccounts, Label: "Status page: excluded accounts", Description: "Comma-separated account IDs (internal test, probe and release-acceptance accounts) whose deployments the public status page's deployment-success indicator leaves out of both its successes and its failures. Empty counts every account.", Category: "Operational policies", Kind: "string", Default: json.RawMessage(`""`), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateAccountIDList},
	{Key: runtimeConfigMarketFee, Label: "Marketplace fee (basis points)", Description: "Gregale's part of each marketplace charge, in hundredths of a percent, for prices published from now on (ADR-20261224104108). Prices already published keep the fee they were published with. Internal: test money only.", Category: "Operational policies", Kind: "integer", Default: json.RawMessage(strconv.Itoa(api.MarketFeeBasisPointsDefault)), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateIntSetting(0, api.MarketFeeBasisPointsMax, func(v int) bool { return v >= 0 && v <= api.MarketFeeBasisPointsMax })},
	{Key: runtimeConfigUnclaimedTTLHours, Label: "Anonymous deploy claim window (hours)", Description: "How long an account created by an anonymous agent deploy lives before it must be claimed; unclaimed accounts past it are scheduled for deletion. Applies to new anonymous deploys.", Category: "Operational policies", Kind: "integer", Default: json.RawMessage("72"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateIntSetting(1, api.UnclaimedDeployTTLHoursMax, func(v int) bool { return v >= 1 && v <= api.UnclaimedDeployTTLHoursMax })},
	{Key: runtimeConfigUnclaimedLiveMax, Label: "Anonymous deploys alive at once", Description: "Platform-wide cap on unclaimed anonymous-deploy accounts alive at once; 0 refuses every new anonymous deploy.", Category: "Operational policies", Kind: "integer", Default: json.RawMessage("500"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateIntSetting(0, api.UnclaimedAccountsLiveMaxBound, func(v int) bool { return v >= 0 && v <= api.UnclaimedAccountsLiveMaxBound })},
	{Key: runtimeConfigProductControlMCPDiscoveryRate, Label: "Product Control MCP discovery calls per address a minute", Description: "Calls with no credential one IP address may make to a product's customer MCP server in a minute (ADR-20261223083954). Each is answered 401 with where to sign in and does not count as a failed sign-in; over the limit they answer 429, and calls that present a key or token are not affected.", Category: "Operational policies", Kind: "integer", Default: json.RawMessage("120"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateIntSetting(1, api.ProductControlMCPDiscoveryPerMinuteBound, func(v int) bool { return v >= 1 && v <= api.ProductControlMCPDiscoveryPerMinuteBound })},
	{Key: runtimeConfigUnclaimedPerAddress, Label: "Anonymous deploys per address a day", Description: "Anonymous-deploy accounts one IP address may create in 24 hours, counted across apids apart from sign-ups; 0 refuses every new anonymous deploy.", Category: "Operational policies", Kind: "integer", Default: json.RawMessage("3"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateIntSetting(0, api.UnclaimedAccountsPerDayBound, func(v int) bool { return v >= 0 && v <= api.UnclaimedAccountsPerDayBound })},
	{Key: runtimeConfigUnclaimedPerNetwork, Label: "Anonymous deploys per network a day", Description: "Anonymous-deploy accounts one /24 (IPv6 /48) may create in 24 hours, counted across apids apart from sign-ups; 0 refuses every new anonymous deploy.", Category: "Operational policies", Kind: "integer", Default: json.RawMessage("10"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateIntSetting(0, api.UnclaimedAccountsPerDayBound, func(v int) bool { return v >= 0 && v <= api.UnclaimedAccountsPerDayBound })},
	{Key: runtimeConfigAppNameBlocklist, Label: "App name blocklist", Description: "App names no account may newly take under the apps domain (brand and phishing names), separated by commas, spaces or newlines. An entry is an exact name (paypal) or a pattern where * matches any characters (*-login, *paypal*). A deploy asking for a blocked name gets a suffixed name instead (the CLI treats it like a taken name); rename, the dashboard and new project workloads refuse it. Existing apps keep their names: gregalectl accounts app-name-report lists the ones a list would match. Empty blocks nothing.", Category: "Security", Kind: "string", Default: json.RawMessage(`""`), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateAppNameBlocklist},
	{Key: runtimeConfigSecretSyncFailureEmail, Label: "Secret sync failure email", Description: "Mail a secret sync's owner once when the sync is disabled or has been failing for 24 hours (ADR-20261218082208 §6): a personal account, or an organization's owners, through the platform mailer. Names the sync, its target and the error code, never a value or token. A run that succeeds clears the notice, so the next failure mails again.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigSandboxJobFailureEmail, Label: "Sandbox job failure email", Description: "Mail an account once when a saved sandbox job starts to fail on a push branch or on its schedule, and once when it passes again (ADR-20261223224611 amendment 8): a personal account, or an organization's owners, through the platform mailer. Names the job, the branch, the commit and a reason, never output or logs. While off, nothing is recorded; turning it on mails branches that are failing now.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigSecretSyncInterval, Label: "Secret sync interval", Description: "Seconds between runs of each ongoing secret sync from Doppler (ADR-20261218082208). Raise it to slow every sync during a provider incident; values are clamped to 300-3600.", Category: "Operational policies", Kind: "integer", Default: json.RawMessage("300"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateSecretSyncInterval},
	{Key: runtimeConfigDomainDoctorTTL, Label: "Domain doctor TTL", Description: "Maximum age in seconds before a domain doctor result is stale.", Category: "Operational policies", Kind: "integer", Default: json.RawMessage("300"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigDataPlacement, Label: "Data placement", Description: "Enable customer data-upstream placement and affinity behavior.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigAppErrors, Label: "Automatic app errors", Description: "Accept and aggregate gateway error reports; enabling the socket is a graceful daemon change.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("true"), ApplyMode: state.RuntimeConfigApplyGraceful, ControllerEnabled: false, Mutable: true},
	{Key: runtimeConfigPlatformReleasePause, Label: "Break glass: pause releases", Description: "Refuse every new deployment and scheduled release start on the platform, and stop builders claiming queued builds (ADR 20261022140000). Running apps keep serving and rollbacks still work. For incident containment; set with gregalectl break-glass pause.", Category: "Security", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigRekey, Label: "Background secret rekey", Description: "Run the background app-secret re-seal worker when host identities are ready; worker lifecycle is rolling.", Category: "Security", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyRolling, ControllerEnabled: false, Mutable: true},
	{Key: runtimeConfigMixedCaseSecretKeys, Label: "Lower-case sealed keys", Description: "Accept lower-case letters in new sealed keys (ADR-20261128195037). Turn on only once every compute node runs a release whose vmmd and schedd accept them; older runtime units refuse to open such an envelope and the app fails to wake.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigProjectAddAppManaged, Label: "Add apps to managed projects", Description: "Let project add-app, deploy --adopt and project app creation add an app to a repo-linked project or one with an active release set (ADR-20261219113705 amendment 4). The app joins as a pending member: it serves its own deployment and production releases skip it until one includes it. Turn on only once every apid, gatewayd-internal and schedd runs the release with amendment 4; older ones stop routing a pending app.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigProjectReleaseStart, Label: "Start production releases", Description: "Let gregale environment release-sets start publish a project's first production release set from its running deployments (ADR-20261223170000). It copies the default variables and secrets to production. Existing releases keep working when it is off.", Category: "Feature flags", Kind: "boolean", Default: json.RawMessage("false"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: runtimeConfigHSTS, Label: "Strict transport security", Description: "Emit the HSTS response header on the customer-facing API.", Category: "Security", Kind: "boolean", Default: json.RawMessage("true"), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true},
	{Key: "request_read_timeout", Label: "Request read timeout", Description: "HTTP request body read timeout.", Category: "HTTP listener", Kind: "duration", Default: json.RawMessage(`"60s"`), ApplyMode: state.RuntimeConfigApplyGraceful, ControllerEnabled: false, Mutable: true},
	{Key: "request_write_timeout", Label: "Request write timeout", Description: "HTTP response write timeout.", Category: "HTTP listener", Kind: "duration", Default: json.RawMessage(`"300s"`), ApplyMode: state.RuntimeConfigApplyGraceful, ControllerEnabled: false, Mutable: true},
	{Key: "request_idle_timeout", Label: "Request idle timeout", Description: "HTTP keep-alive idle timeout.", Category: "HTTP listener", Kind: "duration", Default: json.RawMessage(`"120s"`), ApplyMode: state.RuntimeConfigApplyGraceful, ControllerEnabled: false, Mutable: true},
	{Key: "listen_addr", Label: "API listen address", Description: "Bootstrap listener address; changes use a rolling listener transition.", Category: "Bootstrap", Kind: "string", Default: json.RawMessage(`"127.0.0.1:8081"`), ApplyMode: state.RuntimeConfigApplyRolling, Mutable: false},
	{Key: "metrics_addr", Label: "Metrics listen address", Description: "Bootstrap metrics listener address; changes use a rolling listener transition.", Category: "Bootstrap", Kind: "string", Default: json.RawMessage(`""`), ApplyMode: state.RuntimeConfigApplyRolling, Mutable: false},
	{Key: runtimeConfigSandboxRunningBillingMode, Label: "Sandbox running-time billing", Description: "What apid does with a running sandbox session's measured use (ADR-20261214155209 amendment 1). off only records how far it has metered; shadow records it as would-have-been-billed on statements; live bills it at k = 1 against the plan's included GB-hours, then as overage. Use measured under one mode is never billed under another.", Category: "Billing", Kind: "enum", Default: json.RawMessage(`"off"`), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateSandboxRunningBillingMode},
	{Key: runtimeConfigSandboxRunningBillingLiveDate, Label: "Sandbox billing live date", Description: "The UTC date (YYYY-MM-DD) sandbox sessions start billing (ADR-20261214155209 amendment 1 rollout). While sandbox_running_billing_mode is shadow and the date is at least 14 days away, apid emails every account with sandbox use in the last 30 days the price and this date, once per account and date. Empty sends nothing. Setting it does not switch billing on: set sandbox_running_billing_mode to live on the day.", Category: "Billing", Kind: "string", Default: json.RawMessage(`""`), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true, Validate: validateSandboxRunningBillingLiveDate},
	{Key: "billing_provider", Label: "Billing provider", Description: "Provider selection is changed through a rolling deployment with credential preflight.", Category: "Billing", Kind: "enum", Default: json.RawMessage(`"polar"`), ApplyMode: state.RuntimeConfigApplyRolling, Mutable: false},
	{Key: "db_url", Label: "Database endpoint", Description: "Database endpoint and credentials are bootstrap secrets and are never edited in the web console.", Category: "Bootstrap", Kind: "secret_reference", Default: json.RawMessage(`""`), ApplyMode: state.RuntimeConfigApplyBreakGlass, Mutable: false, Sensitive: true},
	{Key: "role", Label: "Daemon role", Description: "Daemon topology identity is deployment-managed.", Category: "Bootstrap", Kind: "enum", Default: json.RawMessage(`"single_box"`), ApplyMode: state.RuntimeConfigApplyBreakGlass, Mutable: false},
}

type runtimeConfigManager struct {
	mu       sync.RWMutex
	values   map[string]json.RawMessage
	versions map[string]int64
	defs     map[string]runtimeConfigDefinition
	catalog  []runtimeConfigDefinition
	getenv   func(string) string
	// flags is the compiled platform-flag view (ADR-1700). applyVersion
	// updates it under mu so flag decisions follow version order.
	flags *platformflags.Set
	// repairFingerprint is the global rows' fingerprint as of the last
	// periodic repair that reconciled cleanly; "" until one has.
	repairFingerprint string
	// receiptDaemon, when set, makes this manager record apply receipts
	// (ADR-1700) as that daemon on receiptInstance. failedReceipts holds
	// the last version whose failure was recorded.
	receiptDaemon   string
	receiptInstance string
	failedReceipts  map[string]int64
	// requestConcurrency applies the request keys (ADR-20261101215228).
	requestConcurrency runtimeconfig.RequestConcurrency
	// managedPostgres receives managed_postgres_policy (nil while managed
	// PostgreSQL is not configured; the value is then only stored).
	managedPostgres *managedpostgres.Registry
}

// bindManagedPostgresPolicy hands managed_postgres_policy to the provider
// registry and applies the current value, before the durable reconcile so a
// restart serves the stored policy from the first request.
func (m *runtimeConfigManager) bindManagedPostgresPolicy(registry *managedpostgres.Registry) error {
	if m == nil || registry == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.managedPostgres = registry
	return registry.ApplyLivePolicyJSON(m.values[runtimeConfigManagedPostgresPolicy])
}

// checkManagedPostgresPolicy is the write-time check: would this apid's
// registry accept value? Without managed PostgreSQL only the shape counts.
func (m *runtimeConfigManager) checkManagedPostgresPolicy(value json.RawMessage) error {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	registry := m.managedPostgres
	m.mu.RUnlock()
	if registry == nil {
		return nil
	}
	return registry.CheckLivePolicyJSON(value)
}

// enableReceipts makes the manager report what it applies, as daemon on
// this host. Only the serving apid enables it; one-shot workers that share
// the manager would otherwise overwrite its receipts.
func (m *runtimeConfigManager) enableReceipts(daemon string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.receiptDaemon, m.receiptInstance = daemon, runtimeconfig.DefaultInstance()
}

func (m *runtimeConfigManager) version(key string) int64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.versions[key]
}

// recordReceipt reports an apply outcome for one durable row. A failure is
// recorded once per version so a value that keeps failing does not write on
// every repair pass. A failed receipt write is ignored: receipts are
// evidence, never a condition for serving, and the next version reports
// again.
func (m *runtimeConfigManager) recordReceipt(ctx context.Context, store state.Store, row state.RuntimeConfig, applyErr error) {
	m.mu.Lock()
	daemon, instance := m.receiptDaemon, m.receiptInstance
	if daemon == "" || store == nil {
		m.mu.Unlock()
		return
	}
	status, errText := state.RuntimeConfigReceiptApplied, ""
	if applyErr != nil {
		if m.failedReceipts == nil {
			m.failedReceipts = map[string]int64{}
		}
		if m.failedReceipts[row.Key] == row.Version {
			m.mu.Unlock()
			return
		}
		m.failedReceipts[row.Key] = row.Version
		status, errText = state.RuntimeConfigReceiptFailed, applyErr.Error()
	} else {
		delete(m.failedReceipts, row.Key)
	}
	m.mu.Unlock()
	_ = store.RecordRuntimeConfigApplyReceipt(ctx, state.RuntimeConfigApplyReceipt{
		Key: row.Key, Scope: row.Scope, ScopeID: row.ScopeID, Daemon: daemon, Instance: instance,
		Version: row.Version, Status: status, Error: errText,
	})
}

func newRuntimeConfigManager(getenv func(string) string) *runtimeConfigManager {
	if getenv == nil {
		getenv = os.Getenv
	}
	m := &runtimeConfigManager{
		values:   make(map[string]json.RawMessage),
		versions: make(map[string]int64),
		defs:     make(map[string]runtimeConfigDefinition),
		getenv:   getenv,
		flags:    platformflags.NewSet(nil),
	}
	m.catalog = append(append([]runtimeConfigDefinition(nil), runtimeConfigCatalog...), platformFlagDefinitions()...)
	for _, def := range m.catalog {
		m.defs[def.Key] = def
		m.values[def.Key] = runtimeConfigEnvDefault(def, getenv)
	}
	return m
}

// platformFlagDefinitions catalogues every platform flag, its self-serve
// opt-ins (ADR 20261021080640) and the shared groups row as hot runtime
// configuration, applied through the same versioned path as the other hot
// settings.
func platformFlagDefinitions() []runtimeConfigDefinition {
	specs := platformflags.Catalog()
	defs := make([]runtimeConfigDefinition, 0, 2*len(specs)+1)
	for _, spec := range specs {
		defs = append(defs, runtimeConfigDefinition{
			Key: platformflags.ConfigKey(spec.Key), Label: spec.Label, Description: spec.Description,
			Category: runtimeConfigCategoryPlatformFlags, Kind: runtimeConfigKindPlatformFlag,
			Default: spec.Default.Marshal(), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true,
		}, runtimeConfigDefinition{
			Key: platformflags.OptInsConfigKey(spec.Key), Label: spec.Label + " opt-ins",
			Description: "Accounts and organizations that joined the " + spec.Label + " preview themselves.",
			Category:    runtimeConfigCategoryPlatformFlags, Kind: runtimeConfigKindPlatformFlagOptIns,
			Default: json.RawMessage(`{}`), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true,
		})
	}
	return append(defs, runtimeConfigDefinition{
		Key: platformflags.GroupsConfigKey, Label: "Platform flag groups",
		Description: "Named account sets that platform-flag rules reference.",
		Category:    runtimeConfigCategoryPlatformFlags, Kind: runtimeConfigKindPlatformFlagGroups,
		Default: json.RawMessage(`{}`), ApplyMode: state.RuntimeConfigApplyHot, ControllerEnabled: true, Mutable: true,
	})
}

// PlatformFlags returns the compiled platform-flag holder.
func (m *runtimeConfigManager) PlatformFlags() *platformflags.Set {
	if m == nil {
		return nil
	}
	return m.flags
}

// seedPlatformFlag installs a boot-time fallback definition (version 0). It
// never replaces a durable operator value that has already been reconciled.
func (m *runtimeConfigManager) seedPlatformFlag(flagKey string, def platformflags.Definition) {
	if m == nil {
		return
	}
	_, _ = m.applyVersion(platformflags.ConfigKey(flagKey), def.Marshal(), 0)
}

func runtimeConfigEnvDefault(def runtimeConfigDefinition, getenv func(string) string) json.RawMessage {
	var envName string
	switch def.Key {
	case runtimeConfigFrontendHosting:
		envName = "FAAS_FRONTEND_HOSTING_ENABLED"
	case runtimeConfigFrontendHostingDurable:
		envName = "FAAS_FRONTEND_HOSTING_DURABLE_ROUTING_ENABLED"
	case runtimeConfigFrontendHostingRetention:
		envName = "FAAS_FRONTEND_HOSTING_RETENTION_ENABLED"
	case runtimeConfigFrontendHostingCancellation:
		envName = "FAAS_FRONTEND_HOSTING_CANCELLATION_ENABLED"
	case runtimeConfigFrontendHostingPreviewReservations:
		envName = "FAAS_FRONTEND_HOSTING_PREVIEW_RESERVATIONS_ENABLED"
	case runtimeConfigFrontendHostingActivity:
		envName = "FAAS_FRONTEND_HOSTING_ACTIVITY_ENABLED"
	case runtimeConfigFrontendHostingCISetup:
		envName = "FAAS_FRONTEND_HOSTING_CI_SETUP_ENABLED"
	case runtimeConfigFrontendHostingDiagnostics:
		envName = "FAAS_FRONTEND_HOSTING_DIAGNOSTICS_ENABLED"
	case runtimeConfigFrontendHostingOIDC:
		envName = "FAAS_FRONTEND_HOSTING_OIDC_ENABLED"
	case runtimeConfigFrontendHostingAutomation:
		envName = "FAAS_FRONTEND_HOSTING_AUTOMATION_ENABLED"
	case runtimeConfigFrontendHostingHistory:
		envName = "FAAS_FRONTEND_HOSTING_HISTORY_ENABLED"
	case runtimeConfigFrontendHostingPreviews:
		envName = "FAAS_FRONTEND_HOSTING_PREVIEWS_ENABLED"
	case runtimeConfigFrontendHostingConfig:
		envName = "FAAS_FRONTEND_HOSTING_CONFIG_ENABLED"
	case runtimeConfigFrontendHostingAnalytics:
		envName = "FAAS_FRONTEND_HOSTING_ANALYTICS_ENABLED"
	case runtimeConfigFrontendHostingDomains:
		envName = "FAAS_FRONTEND_HOSTING_DOMAINS_ENABLED"
	case runtimeConfigTenantSurfaces:
		envName = "FAAS_TENANT_SURFACES_ENABLED"
	case runtimeConfigAPIMonetization:
		envName = "FAAS_API_MONETIZATION_ENABLED"
	case runtimeConfigDomainDoctor:
		envName = "FAAS_DOMAIN_DOCTOR_ENABLED"
	case runtimeConfigDataPlacement:
		envName = "FAAS_DATA_PLACEMENT"
	case runtimeConfigAppErrors:
		envName = "FAAS_APP_ERRORS_ENABLED"
	case runtimeConfigRekey:
		envName = "FAAS_REKEY_ENABLED"
	case runtimeConfigHSTS:
		envName = "FAAS_HSTS_ENABLED"
	case runtimeConfigDomainDoctorTTL:
		envName = "FAAS_DOMAIN_DOCTOR_TTL_SECONDS"
	}
	if envName == "" {
		return append(json.RawMessage(nil), def.Default...)
	}
	raw := strings.ToLower(strings.TrimSpace(getenv(envName)))
	if raw == "" {
		return append(json.RawMessage(nil), def.Default...)
	}
	if def.Key == runtimeConfigDomainDoctor || def.Key == runtimeConfigAppErrors || def.Key == runtimeConfigHSTS {
		if raw == "0" || raw == "false" || raw == "no" || raw == "off" {
			return json.RawMessage("false")
		}
		return json.RawMessage("true")
	}
	if def.Key == runtimeConfigDomainDoctorTTL {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			value, _ := json.Marshal(n)
			return value
		}
		return append(json.RawMessage(nil), def.Default...)
	}
	for _, value := range []string{"1", "true", "yes", "on"} {
		if raw == value {
			return json.RawMessage("true")
		}
	}
	return json.RawMessage("false")
}

func (m *runtimeConfigManager) Definitions() []runtimeConfigDefinition {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]runtimeConfigDefinition, 0, len(m.catalog))
	for _, def := range m.catalog {
		def.Default = append(json.RawMessage(nil), def.Default...)
		out = append(out, def)
	}
	return out
}

func (m *runtimeConfigManager) Definition(key string) (runtimeConfigDefinition, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	def, ok := m.defs[key]
	return def, ok
}

func (m *runtimeConfigManager) Value(key string) json.RawMessage {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append(json.RawMessage(nil), m.values[key]...)
}

func (m *runtimeConfigManager) Bool(key string, fallback bool) bool {
	value := m.Value(key)
	var out bool
	if err := json.Unmarshal(value, &out); err != nil {
		return fallback
	}
	return out
}

func (m *runtimeConfigManager) Int(key string, fallback int) int {
	value := m.Value(key)
	var out int
	if err := json.Unmarshal(value, &out); err != nil {
		return fallback
	}
	return out
}

func (m *runtimeConfigManager) Duration(key string, fallback time.Duration) time.Duration {
	value := m.Value(key)
	var raw string
	if err := json.Unmarshal(value, &raw); err != nil {
		return fallback
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return fallback
	}
	return d
}

func (m *runtimeConfigManager) apply(key string, value json.RawMessage) error {
	_, err := m.applyVersion(key, value, 0)
	return err
}

// applyVersion installs a value only when it is at least as new as the
// manager's current durable version. A version of zero is the bootstrap
// environment fallback; it must not overwrite an operator value that has
// already been reconciled. The version check closes the race where two
// concurrent PATCH requests finish their database writes in one order but
// reach the local process in the opposite order.
func (m *runtimeConfigManager) applyVersion(key string, value json.RawMessage, version int64) (bool, error) {
	def, ok := m.Definition(key)
	if !ok {
		return false, fmt.Errorf("unknown runtime config key %q", key)
	}
	if err := validateRuntimeConfigValue(def, value); err != nil {
		return false, err
	}
	m.mu.Lock()
	if version == 0 && m.versions[key] > 0 {
		m.mu.Unlock()
		return false, nil
	}
	if version > 0 && version < m.versions[key] {
		m.mu.Unlock()
		return false, nil
	}
	if key == runtimeConfigManagedPostgresPolicy && m.managedPostgres != nil {
		// Applied first, like the flag snapshot below: a value the registry
		// refuses never becomes the effective value, and the receipt says why.
		if err := m.managedPostgres.ApplyLivePolicyJSON(value); err != nil {
			m.mu.Unlock()
			return false, err
		}
	}
	if platformflags.IsConfigKey(key) {
		// Recompile the flag snapshot first so a value the set rejects never
		// becomes this manager's effective value.
		if err := m.flags.Apply(key, value, version); err != nil {
			m.mu.Unlock()
			return false, err
		}
	}
	m.values[key] = append(json.RawMessage(nil), value...)
	if version > m.versions[key] {
		m.versions[key] = version
	}
	if key == runtimeConfigHSTS {
		var enabled bool
		if err := json.Unmarshal(value, &enabled); err == nil {
			// Keep the package-level header switch ordered with the versioned
			// snapshot. Applying it while the manager lock is held prevents a
			// stale concurrent update from winning after a newer one.
			httpsec.SetHSTSEnabled(enabled)
		}
	}
	// ADR-20261101215228: apid resolves per-instance request limits for
	// validation and effective_limits through the process-wide value.
	if _, err := m.requestConcurrency.Apply(key, value); err != nil {
		m.mu.Unlock()
		return false, err
	}
	m.mu.Unlock()
	return true, nil
}

// repair is the periodic reconcile. When the store fingerprints its rows it
// skips the full read while nothing changed since a clean reconcile; the
// fingerprint is taken before the rows are read, so a write between the two
// only costs one more read (pkg/runtimeconfig Watcher.Repair).
func (m *runtimeConfigManager) repair(ctx context.Context, store state.Store) error {
	fingerprinter, ok := store.(state.RuntimeConfigFingerprinter)
	if !ok {
		return m.reconcile(ctx, store)
	}
	fingerprint, err := fingerprinter.RuntimeConfigFingerprint(ctx, state.RuntimeConfigScopeGlobal)
	if err != nil {
		return m.reconcile(ctx, store)
	}
	m.mu.RLock()
	unchanged := fingerprint == m.repairFingerprint
	m.mu.RUnlock()
	if unchanged {
		return nil
	}
	if err := m.reconcile(ctx, store); err != nil {
		return err
	}
	m.mu.Lock()
	m.repairFingerprint = fingerprint
	m.mu.Unlock()
	return nil
}

func (m *runtimeConfigManager) reconcile(ctx context.Context, store state.Store) error {
	rows, err := store.ListRuntimeConfigs(ctx, state.RuntimeConfigScopeGlobal, "")
	if err != nil {
		return err
	}
	var firstStoreErr error
	for _, row := range rows {
		// A non-hot row is only effective after its durable apply
		// operation reaches a terminal success. Pending/failed/blocked
		// desired values must not become live merely because apid restarted.
		if row.ApplyMode != state.RuntimeConfigApplyHot && row.Status != state.RuntimeConfigApplied {
			continue
		}
		previous := m.version(row.Key)
		applied, applyErr := m.applyVersion(row.Key, row.DesiredValue, row.Version)
		if applyErr != nil {
			m.recordReceipt(ctx, store, row, applyErr)
			// Invalid durable data must become visible as a failed setting,
			// not disappear into a retry loop. The process keeps serving on
			// its last valid snapshot, which preserves availability while
			// the operator repairs the value from the console.
			if row.ApplyMode == state.RuntimeConfigApplyHot {
				if err := store.MarkRuntimeConfigApplied(ctx, row.Key, row.Scope, row.ScopeID, row.Version, nil, applyErr.Error()); err != nil && !errors.Is(err, state.ErrRuntimeConfigConflict) && firstStoreErr == nil {
					firstStoreErr = err
				}
			}
			continue
		}
		if !applied {
			// A newer version is already live in this process. Do not
			// acknowledge this older row; the next durable read will carry
			// the current version and effective value.
			continue
		}
		if row.Version > previous {
			m.recordReceipt(ctx, store, row, nil)
		}
		if row.ApplyMode == state.RuntimeConfigApplyHot && row.Status != state.RuntimeConfigApplied {
			if err := store.MarkRuntimeConfigApplied(ctx, row.Key, row.Scope, row.ScopeID, row.Version, row.DesiredValue, ""); err != nil {
				if !errors.Is(err, state.ErrRuntimeConfigConflict) && firstStoreErr == nil {
					firstStoreErr = err
				}
			}
		}
	}
	return firstStoreErr
}

func validateRuntimeConfigValue(def runtimeConfigDefinition, value json.RawMessage) error {
	if !json.Valid(value) {
		return fmt.Errorf("%s must be valid JSON", def.Key)
	}
	switch def.Kind {
	case "boolean":
		var v bool
		if err := json.Unmarshal(value, &v); err != nil {
			return fmt.Errorf("%s must be boolean", def.Key)
		}
	case "integer":
		var v int
		if err := json.Unmarshal(value, &v); err != nil {
			return fmt.Errorf("%s must be an integer", def.Key)
		}
		// A key with its own bounds checks them in Validate below.
		if def.Validate == nil && (v < 1 || v > 86400) {
			return fmt.Errorf("%s must be an integer between 1 and 86400", def.Key)
		}
	case "duration":
		var v string
		if err := json.Unmarshal(value, &v); err != nil {
			return fmt.Errorf("%s must be a duration string", def.Key)
		}
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 || d > 24*time.Hour {
			return fmt.Errorf("%s must be a positive duration no longer than 24h", def.Key)
		}
	case runtimeConfigKindPlatformFlag:
		if _, err := platformflags.ParseDefinition(value); err != nil {
			return fmt.Errorf("%s: %w", def.Key, err)
		}
	case runtimeConfigKindPlatformFlagGroups:
		if _, err := platformflags.ParseGroups(value); err != nil {
			return fmt.Errorf("%s: %w", def.Key, err)
		}
	case runtimeConfigKindPlatformFlagOptIns:
		if _, err := platformflags.ParseOptIns(value); err != nil {
			return fmt.Errorf("%s: %w", def.Key, err)
		}
	case runtimeConfigKindBuilderSlots:
		// Validate below checks the object.
	case runtimeConfigKindCustomerEmailPolicy:
		if _, err := api.ParseCustomerEmailPolicy(value); err != nil {
			return err
		}
	case runtimeConfigKindAppTaskConcurrency:
		if _, err := api.ParseAppTaskConcurrency(value); err != nil {
			return fmt.Errorf("%s: %w", def.Key, err)
		}
	case runtimeConfigKindAppTaskQueueDepth:
		if _, err := api.ParseAppTaskQueueDepth(value); err != nil {
			return fmt.Errorf("%s: %w", def.Key, err)
		}
	case runtimeConfigKindSandboxEphemeralShape:
		if _, err := api.ParseSandboxEphemeralShapePolicy(value); err != nil {
			return fmt.Errorf("%s: %w", def.Key, err)
		}
	case runtimeConfigKindEdgeWAFEmergencyRules:
		if _, err := api.ParseEdgeWAFEmergencyRuleSet(value); err != nil {
			return err
		}
	case runtimeConfigKindManagedPostgresPolicy:
		if _, err := managedpostgres.ParseLivePolicy(value); err != nil {
			return fmt.Errorf("%s: %w", def.Key, err)
		}
	case "string", "enum", "secret_reference":
		var v string
		if err := json.Unmarshal(value, &v); err != nil {
			return fmt.Errorf("%s must be a string", def.Key)
		}
		if len(v) > 512 {
			return fmt.Errorf("%s is too long", def.Key)
		}
	default:
		return fmt.Errorf("%s has unsupported kind %q", def.Key, def.Kind)
	}
	if def.Validate != nil {
		if err := def.Validate(value); err != nil {
			return fmt.Errorf("%s: %w", def.Key, err)
		}
	}
	return nil
}

// wafEmergencyRuleSet is the WAF emergency rule set the gateways run
// (edgerules.GatewayWAFEmergencyRuleSet, ADR-20261202210153).
func (s *server) wafEmergencyRuleSet(ctx context.Context) api.EdgeWAFEmergencyRuleSet {
	stored := s.configuredWAFEmergencyRuleSet()
	if s.runtimeConfig == nil || s.store == nil {
		return stored
	}
	return edgerules.GatewayWAFEmergencyRuleSet(ctx, s.store, stored, s.runtimeConfig.version(api.EdgeWAFEmergencyRulesKey), s.log)
}

// configuredWAFEmergencyRuleSet is the stored edge_waf_emergency_rules value.
func (s *server) configuredWAFEmergencyRuleSet() api.EdgeWAFEmergencyRuleSet {
	if s.runtimeConfig == nil {
		return api.EdgeWAFEmergencyRuleSet{}
	}
	return edgerules.StoredWAFEmergencyRuleSet(s.runtimeConfig.Value(api.EdgeWAFEmergencyRulesKey))
}

// validateIntSetting checks an integer setting against its bounds and shape.
func validateIntSetting(lo, hi int, valid func(int) bool) func(json.RawMessage) error {
	return func(value json.RawMessage) error {
		v, err := runtimeconfig.Int(value)
		if err != nil || !valid(v) {
			return fmt.Errorf("must be between %d and %d (see pkg/api/limits.go)", lo, hi)
		}
		return nil
	}
}

// validateSandboxVolumeBudget checks sandbox_volume_node_budget_gb.
func validateSandboxVolumeBudget(value json.RawMessage) error {
	gb, err := runtimeconfig.Int(value)
	if err != nil || !api.ValidSandboxVolumeNodeBudgetGB(gb) {
		return fmt.Errorf("must be 0 or between %d and %d (see pkg/api/limits.go)", api.LargestSandboxVolumeSessionGB(), api.SandboxVolumeNodeBudgetGBMax)
	}
	return nil
}

// validateRequestConcurrencySetting checks a request key: 0 (unset) or 1 to
// api.AppRequestConcurrencyBound.
func validateRequestConcurrencySetting(value json.RawMessage) error {
	v, err := runtimeconfig.Int(value)
	if err != nil || !runtimeconfig.ValidRequestConcurrency(v) {
		return fmt.Errorf("must be 0 (unset) or between 1 and %d", api.AppRequestConcurrencyBound)
	}
	return nil
}

// validateSnapshotRefresh checks a `snapshot_refresh` mode (ADR-20261106214916).
func validateObjectInventoryQuiet(value json.RawMessage) error {
	mode, err := runtimeconfig.String(value)
	if err != nil {
		return err
	}
	if !api.ValidObjectInventoryQuiet(mode) {
		return fmt.Errorf("%q is not off, shadow or on", mode)
	}
	return nil
}

func validateSnapshotRefresh(value json.RawMessage) error {
	mode, err := runtimeconfig.String(value)
	if err != nil {
		return err
	}
	if !api.ValidSnapshotRefresh(mode) {
		return fmt.Errorf("%q is not off, shadow or on", mode)
	}
	return nil
}

func validateSandboxRunningBillingMode(value json.RawMessage) error {
	mode, err := runtimeconfig.String(value)
	if err != nil {
		return err
	}
	if !api.SandboxRunningBillingMode(mode).Valid() {
		return fmt.Errorf("%q is not off, shadow or live", mode)
	}
	return nil
}

func validateSandboxRunningBillingLiveDate(value json.RawMessage) error {
	date, err := runtimeconfig.String(value)
	if err != nil {
		return err
	}
	if date == "" {
		return nil
	}
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return fmt.Errorf("%q is not a YYYY-MM-DD date", date)
	}
	return nil
}

// sandboxRunningBillingLiveDate is the announced live date; ok is false
// while none is set or the value is unreadable.
func (m *runtimeConfigManager) sandboxRunningBillingLiveDate() (time.Time, bool) {
	date, err := runtimeconfig.String(m.Value(runtimeConfigSandboxRunningBillingLiveDate))
	if err != nil || date == "" {
		return time.Time{}, false
	}
	at, err := time.Parse(time.DateOnly, date)
	return at, err == nil
}

// sandboxRunningBillingMode is the mode in effect; an unreadable value
// reads as off.
func (m *runtimeConfigManager) sandboxRunningBillingMode() api.SandboxRunningBillingMode {
	mode, err := runtimeconfig.String(m.Value(runtimeConfigSandboxRunningBillingMode))
	if err != nil || !api.SandboxRunningBillingMode(mode).Valid() {
		return api.SandboxRunningBillingOff
	}
	return api.SandboxRunningBillingMode(mode)
}

func validateBuilderElasticSlots(value json.RawMessage) error {
	mode, err := runtimeconfig.String(value)
	if err != nil {
		return err
	}
	if !api.ValidBuilderElasticSlots(mode) {
		return fmt.Errorf("%q is not off or on", mode)
	}
	return nil
}

func validateBuilderSlots(value json.RawMessage) error {
	_, err := builderslots.Parse(value)
	return err
}

func validateSnapshotCleanRecapture(value json.RawMessage) error {
	mode, err := runtimeconfig.String(value)
	if err != nil {
		return err
	}
	if !api.ValidSnapshotCleanRecapture(mode) {
		return fmt.Errorf("%q is not off or on", mode)
	}
	return nil
}

func validateCPUAdmission(value json.RawMessage) error {
	mode, err := runtimeconfig.String(value)
	if err != nil {
		return err
	}
	if !api.ValidCPUAdmission(mode) {
		return fmt.Errorf("%q is not enforce or observe", mode)
	}
	return nil
}

// validateGuestVCPUApps checks a comma-separated list of app IDs or "*".
func validateGuestVCPUApps(value json.RawMessage) error {
	list, err := runtimeconfig.String(value)
	if err != nil {
		return err
	}
	for _, entry := range strings.Split(list, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" || entry == "*" {
			continue
		}
		if _, err := uuid.Parse(entry); err != nil {
			return fmt.Errorf("%q is not an app ID or *", entry)
		}
	}
	return nil
}

// validateAccountIDList accepts a comma-separated list of account IDs.
func validateAccountIDList(value json.RawMessage) error {
	list, err := runtimeconfig.String(value)
	if err != nil {
		return err
	}
	for _, entry := range strings.Split(list, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if _, err := uuid.Parse(entry); err != nil {
			return fmt.Errorf("%q is not an account ID", entry)
		}
	}
	return nil
}

// validateAppNameBlocklist checks app_name_blocklist (api.ParseAppNameBlocklist).
func validateAppNameBlocklist(value json.RawMessage) error {
	list, err := runtimeconfig.String(value)
	if err != nil {
		return err
	}
	_, err = api.ParseAppNameBlocklist(list)
	return err
}

// appNameBlocklist is app_name_blocklist's entries; nil when unset or
// unreadable.
func (m *runtimeConfigManager) appNameBlocklist() []string {
	if m == nil {
		return nil
	}
	list, err := runtimeconfig.String(m.Value(runtimeConfigAppNameBlocklist))
	if err != nil {
		return nil
	}
	entries, err := api.ParseAppNameBlocklist(list)
	if err != nil {
		return nil
	}
	return entries
}

// statusExcludedAccounts is status_excluded_account_ids as canonical IDs.
func (m *runtimeConfigManager) statusExcludedAccounts() []string {
	if m == nil {
		return nil
	}
	list, err := runtimeconfig.String(m.Value(runtimeConfigStatusExcludedAccounts))
	if err != nil {
		return nil
	}
	var out []string
	for _, entry := range strings.Split(list, ",") {
		if id, err := uuid.Parse(strings.TrimSpace(entry)); err == nil {
			out = append(out, id.String())
		}
	}
	return out
}

func runRuntimeConfigSubscriber(ctx context.Context, pool *pgxpool.Pool, srv *server, log *slog.Logger) error {
	if pool == nil || srv == nil || srv.runtimeConfig == nil || srv.store == nil {
		return nil
	}
	const (
		initialSubscribeBackoff  = 250 * time.Millisecond
		maxSubscribeRetryBackoff = 5 * time.Second
	)
	backoff := initialSubscribeBackoff
	var ch <-chan db.Notification
	for {
		var err error
		ch, err = db.SubscribeWithReconnect(ctx, pool, []string{db.NotifyRuntimeConfigChanged}, log)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if log != nil {
			log.Warn("runtime_config subscriber setup failed; retrying", "err", err, "backoff", backoff)
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return ctx.Err()
		case <-timer.C:
		}
		backoff *= 2
		if backoff > maxSubscribeRetryBackoff {
			backoff = maxSubscribeRetryBackoff
		}
	}
	// Reconcile once after LISTEN is established. This closes the startup
	// race where a setting changes between the boot reconciliation and the
	// subscriber registration.
	if err := srv.runtimeConfig.reconcile(ctx, srv.store); err != nil && log != nil {
		log.Error("runtime_config.reconcile_failed", "err", err)
	}
	ticker := time.NewTicker(runtimeConfigReconcileInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			// Notifications reduce propagation latency; this periodic repair
			// guarantees eventual convergence across LISTEN reconnects and
			// transient delivery gaps.
			if err := srv.runtimeConfig.repair(ctx, srv.store); err != nil && log != nil {
				log.Error("runtime_config.reconcile_failed", "err", err)
			}
		case _, ok := <-ch:
			if !ok {
				return nil
			}
			if err := srv.runtimeConfig.reconcile(ctx, srv.store); err != nil && log != nil {
				log.Error("runtime_config.reconcile_failed", "err", err)
			}
		}
	}
}

func validateObjectStorageOverCeiling(value json.RawMessage) error {
	mode, err := runtimeconfig.String(value)
	if err != nil {
		return err
	}
	if !api.ValidObjectStorageOverCeilingMode(mode) {
		return fmt.Errorf("%q is not off, shadow, notify or on", mode)
	}
	return nil
}

// validateSecretSyncInterval keeps the secret sync interval between the
// floor and the ceiling (ADR-20261218082208 §8).
func validateSecretSyncInterval(value json.RawMessage) error {
	var seconds int
	if err := json.Unmarshal(value, &seconds); err != nil {
		return errors.New("secret_sync_interval_seconds must be an integer")
	}
	if seconds < api.SecretSyncIntervalMinSeconds || seconds > api.SecretSyncIntervalMaxSeconds {
		return fmt.Errorf("secret_sync_interval_seconds must be between %d and %d", api.SecretSyncIntervalMinSeconds, api.SecretSyncIntervalMaxSeconds)
	}
	return nil
}
