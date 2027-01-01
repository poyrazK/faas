// Package platformflags is Gregale's operator-managed release gating for
// platform features (ADR-1700): which accounts may use a preview, a canary or
// a staged rollout, changed at runtime without a deploy.
//
// A platform flag is a runtime-configuration row (runtime_config_entries)
// whose JSON value is a Definition. apid validates and writes it; every daemon
// that gates on it keeps a compiled Snapshot current through the shared
// runtime-config watcher. Platform flags never grant a plan entitlement: a
// caller checks the flag AND the plan (pkg/productcap), so turning a flag on
// for a Free account does not unlock a paid capability.
//
// They are not customer Flags (pkg/flags, ADR-377), which release a customer's
// own application behavior to that customer's end users. Platform flags only
// reuse its stable rollout hash.
package platformflags

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	// configKeyPrefix namespaces platform-flag rows inside the shared
	// runtime-configuration table and catalog.
	configKeyPrefix = "platform_flag."
	// GroupsConfigKey is the runtime-configuration row holding the shared
	// account groups.
	GroupsConfigKey = "platform_flag_groups"
)

// Flag keys. Each one is consumed through Set.Enabled by the daemons listed
// in its Spec.Consumers.
const (
	AIGateway = "ai_gateway"

	AIGatewayModelComparisons    = "ai_gateway_model_comparisons"
	AIGatewayDevCredentialsAndCI = "ai_gateway_dev_credentials_and_ci"
	AIGatewayTaskOutcomes        = "ai_gateway_task_outcomes"
	AIGatewayTaskCanaries        = "ai_gateway_task_canaries"
	AIGatewayCanaryPlanning      = "ai_gateway_canary_planning"
	AIGatewayAgentRehearsals     = "ai_gateway_agent_rehearsals"
	AIGatewayCostPerQualityPass  = "ai_gateway_cost_per_quality_pass"
	AIGatewaySimulatedToolTrials = "ai_gateway_simulated_tool_trials"
	AIGatewayFallbackAnalysis    = "ai_gateway_fallback_analysis"
	// GregaleModels releases the AI models Gregale supplies.
	GregaleModels = "gregale_models"
	// AIGatewayFreeAgents admits plans without the AI gateway to the agent
	// allowance (ADR-20261223163000 slice 3).
	AIGatewayFreeAgents = "ai_gateway_free_agents"

	// AgentRunContexts admits agent runs that name an agent context
	// (ADR-20261027090019 amendment 5). Off until every agentd, schedd and
	// vmmd runs a release that attaches context drives.
	AgentRunContexts = "agent_run_contexts"
	// AgentRunWorkspaces lets agent versions keep their runs' workspaces and
	// runs continue one (ADR-20261223080000). Off until every agentd, schedd,
	// vmmd and agent guest runs a release that saves and restores them.
	AgentRunWorkspaces = "agent_run_workspaces"
	// AgentRunFanout lets agent runs fan out into several candidates
	// (ADR-20261224162000). Off until every agentd and outboundd runs a
	// release that scores them and holds their shared budget.
	AgentRunFanout = "agent_run_fanout"
	// AgentMemory lets agent versions remember facts between runs
	// (ADR-20261224201500). Off until every agentd and outboundd runs a
	// release that recalls and extracts them.
	AgentMemory = "agent_memory"
	// AgentAutoScoring lets a model grade a sample of an agent's runs
	// (ADR-20261222121500 amendment 8). Off until outboundd grades them.
	AgentAutoScoring = "agent_auto_scoring"
	// AgentRunCheckpoints lets agent versions keep a checkpoint before each
	// model call and runs go back to one (ADR-20261224211500). Off until every
	// agentd, schedd, vmmd and agent guest runs a release that takes them.
	AgentRunCheckpoints = "agent_run_checkpoints"
	// AgentEnvironments lets a harness preset run in the agent's own image
	// (ADR-20261231150500). Off until every agentd, schedd, vmmd and agent
	// guest runs a release that supports it.
	AgentEnvironments = "agent_environments"
	// AgentConversationTurns lets accounts hold conversations with hosted
	// agents (ADR-20261224213000).
	AgentConversationTurns = "agent_conversation_turns"
	// AgentConversationFiles lets users send files in conversations
	// (ADR-20261224213000 amendment 6). Off until every agentd, schedd, vmmd
	// and agent guest runs a release that takes them.
	AgentConversationFiles = "agent_conversation_files"

	CustomerFlags        = "customer_flags"
	ApplicationAuth      = "application_auth"
	LiveQueries          = "live_queries"
	ChangeTimeline       = "change_timeline"
	AnomalyAlerts        = "anomaly_alerts"
	TriggerBatchDelivery = "trigger_batch_delivery"
	APIMonetization      = "api_monetization"
	RealtimePreview      = "realtime_preview"

	OperationSchedules = "operation_schedules"
	OperationChildren  = "operation_children"
	ServiceMap         = "service_map"
	GuestTracing       = "guest_tracing"
	StaticEgressIP     = "static_egress_ip"
	RealtimeResume     = "realtime_resume"
	RealtimeTickets    = "realtime_tickets"
	RealtimeAccess     = "realtime_access"
	RealtimeOccupancy  = "realtime_occupancy"
	StrictBudgets      = "strict_budgets"
	// AppHealthWorkers assesses worker pools in app health
	// (ADR-20261102091500) for the accounts it releases.
	AppHealthWorkers = "app_health_workers"
	// IssueAutoCapture reports unhandled framework errors to Issues without
	// code (ADR-20261223211542). Read by apid and imaged.
	IssueAutoCapture = "issue_auto_capture"
	// IssueRuntimeFailures opens Issues from runtime failures (OOM kills,
	// failed boots, liveness failures, restart-loop parks;
	// ADR-20261215205834) for the accounts it releases.
	IssueRuntimeFailures = "issue_runtime_failures"
	// AgentMissions lists and runs the hosted agent mission tools
	// (ADR-20261218143724) for the accounts it releases.
	AgentMissions = "agent_missions"
	// AgentDirectory serves hosted agent cards, gregale_find_agent and
	// handoffs to a skill (ADR-20261218143724 §2) for the accounts it
	// releases.
	AgentDirectory = "agent_directory"
	// AgentMissionChannel lists and runs the mission channel tools
	// (ADR-20261218143724 §4) for the accounts it releases.
	AgentMissionChannel = "agent_mission_channel"
	// AgentMissionTasks lets a mission start without a hosted agent and
	// gives it participants and tasks (ADR-20261225073835 slices 1 and 2).
	AgentMissionTasks = "agent_mission_tasks"
	// AgentMissionWorkers lets a hosted agent's runs take a mission's tasks
	// (ADR-20261225073835 slice 3).
	AgentMissionWorkers = "agent_mission_workers"
	// AgentExternalTraces lets an account send traces of agents that run
	// outside Gregale, and read them (ADR-20261228150000).
	AgentExternalTraces = "agent_external_traces"
	// AgentRunScores lets an account score its agent runs, and its web pages'
	// visitors with a token (ADR-20261222121500 amendment 7).
	AgentRunScores = "agent_run_scores"
	// AgentMissionModelStop lets the AI gateway refuse model calls of a
	// mission that reached its budget or ended (ADR-20261225073835 slice 5).
	AgentMissionModelStop = "agent_mission_model_stop"
	// AgentTeams lets a gregale.yaml declare agent teams and start them
	// (ADR-20261229103500).
	AgentTeams = "agent_teams"
	// AgentCrossAccount lets hosted agents hand work to listed agents of
	// other accounts (ADR-20261218143724 §3) for the accounts it releases.
	AgentCrossAccount = "agent_cross_account"
	// AgentA2A serves listed hosted agents as A2A 1.0 servers and lets
	// hosted agents send tasks to outside A2A agents their organization
	// allows (ADR-20261218143724 §5) for the accounts it releases.
	AgentA2A = "agent_a2a"
	// AppHealthMemory warns in app health when an app's guests ran short of
	// memory (ADR-20261102124306) for the accounts it releases.
	AppHealthMemory = "app_health_memory"
	// PostgresSchemaRuns releases on-demand schema runs
	// (ADR-20261201151132): `gregale postgres migrate` and the app task
	// SQL built-in that runs a script with one migration credential.
	PostgresSchemaRuns = "postgres_schema_runs"
	// PostgresMigrationTunnels releases migration tunnels (ADR-20261201151132
	// amendment 1): the app task built-in that relays PostgreSQL connections
	// with one migration credential kept in the task VM, which `gregale
	// data-api move` and `data-api import` use.
	PostgresMigrationTunnels = "postgres_migration_tunnels"
	// PostgresDatabaseTasks releases database tasks (ADR-20261204214006):
	// SQL on a managed database that no app is bound to, run in a task VM
	// that belongs to the database.
	PostgresDatabaseTasks = "postgres_database_tasks"
	// PostgresChanges releases database-change workers (ADR-20261112140000):
	// the postgres-changes API and the manifest block that captures Postgres
	// row changes into a worker's queue.
	PostgresChanges = "postgres_changes"
	// QueueMessageGroups releases the group_key queue send field
	// (ADR-20261112193306).
	QueueMessageGroups = "queue_message_groups"
	// PostgresPoolSizing stamps GREGALE_POSTGRES_POOL_MAX, the pool size an
	// instance can use, on the deployments imaged builds for the accounts it
	// releases (ADR-20261104141122).
	PostgresPoolSizing = "postgres_pool_sizing"
	// UpstreamSharedBases keeps an image built on a popular public base
	// (node:22-alpine, python:3.12-slim, oven/bun, temurin, dotnet, debian,
	// ...; catalog in pkg/api/upstream_bases.go) as its own layers over that
	// base as a shared drive0, instead of a full rootfs, for the accounts it
	// releases (ADR-20261205152258).
	UpstreamSharedBases = "upstream_shared_bases"
	// SharedSandboxImages lets sandbox sessions and image runs of the accounts
	// it releases start from one prepared copy of a public image, shared
	// across accounts, and has imaged prepare popular images ahead of time
	// (ADR-20261225133000).
	SharedSandboxImages = "shared_sandbox_images"
	// PostgresCustomRoles releases custom group roles on managed databases
	// (ADR-20261116213000): the roles API and CLI.
	PostgresCustomRoles = "postgres_custom_roles"

	// QuietPauseUnbilled releases unbilled quiet pause (ADR-20261023171905)
	// to accounts where meterd's quiet_pause_unbilled mode is on.
	QuietPauseUnbilled = "quiet_pause_unbilled"

	// TrafficRevocationFence is the ADR-570 security revocation fence kill
	// switch: on by default, an operator turns it off for an account or the
	// platform when the fence itself refuses healthy traffic.
	TrafficRevocationFence = "traffic_revocation_fence"

	// SupportGrants releases customer-granted support access
	// (ADR-20261116163508). Its kill switch refuses every grant at once.
	SupportGrants = "support_grants"

	// ProductAnalytics keeps raw track() events and serves event series,
	// funnels and retention (ADR-20261117084505). Off, events still feed
	// experiments and no raw event is stored.
	ProductAnalytics = "product_analytics"

	// FreeProductAnalytics gives Free its event quota and analytics retention
	// (ADR-20261210122852 am. 5).
	FreeProductAnalytics = "free_product_analytics"
	// AnalyticsAnonymousVisitors accepts browser events that name no customer
	// (ADR-20261220100138 §3). Turn it on only once every apid and meterd
	// runs a release that reads events without one.
	AnalyticsAnonymousVisitors = "analytics_anonymous_visitors"

	// AnalyticsImport releases imports of event history from other tools
	// (ADR-20270101182500). Turn it on only once every apid and meterd runs a
	// release that keeps imported events out of experiments and cohorts.
	AnalyticsImport = "analytics_import"

	// FlagExperimentAICost releases the ai_cost experiment metric kind and
	// the AI cost guardrail (ADR-20261215190241 §6). Off, apid refuses both;
	// experiments that already use them keep running.
	FlagExperimentAICost = "flag_experiment_ai_cost"

	// EdgeFlags releases gateway-evaluated variant routing of customer flags
	// (ADR-20261124212701): apid accepts edge routes, the gateway applies
	// them. Off, the gateway serves requests unchanged.
	EdgeFlags = "edge_flags"

	// FlagNotifications sends experiment decisions and problems, weekly flag
	// lifecycle digests and flag expiries to notification channels
	// (ADR-20261125085913).
	FlagNotifications = "flag_notifications"

	// SavedInsights releases saved insights, their CSV/JSON export,
	// scheduled digests and threshold alerts (ADR-20261122190000). It
	// needs ProductAnalytics as well.
	SavedInsights = "saved_insights"

	// FunnelDeploymentComparison releases before-and-after funnels around an
	// ordinary deploy (ADR-20261225220000). It needs SavedInsights as well.
	FunnelDeploymentComparison = "funnel_deployment_comparison"
	// FunnelDeploymentMonitor lets the funnel release monitor check ordinary
	// deploys (ADR-20261225220000 amendment 1).
	FunnelDeploymentMonitor = "funnel_deployment_monitor"

	// RouteResourcePeaks keeps each app instance's per-minute memory and CPU
	// and its route activity, and serves which routes the app's peaks come
	// from (ADR-20261121170000).
	RouteResourcePeaks = "route_resource_peaks"

	// CrossAppBindings lets producer routes accept gregale:bindings workload
	// tokens, authorized by the caller app's gregale.yaml `uses:` grants
	// (ADR-20261122191423).
	CrossAppBindings = "cross_app_bindings"
	// MCPGatewayAuth releases api-key and oauth-proxy MCP access, MCP tool
	// limits and "mcp:" consumer-key scopes (ADR-20261122194324).
	MCPGatewayAuth = "mcp_gateway_auth"
	// MCPToolInsights releases per-tool cost and argument-mismatch reads for
	// hosted MCP servers (ADR-20261122194324).
	MCPToolInsights = "mcp_tool_insights"
	// MCPConsumerCredentials lets sellers declare per-consumer upstream
	// credentials (ADR-20261206150000).
	MCPConsumerCredentials = "mcp_consumer_credentials"
	// AgentPlanPurchase releases plan mandates and an agent's own plan
	// upgrade (ADR-20261225143614).
	AgentPlanPurchase = "agent_plan_purchase"
	// MCPServerStatus releases a sold MCP server's status (availability,
	// errors, latency from real calls) to its seller and, opted in, its
	// listing, and consumer email (ADR-20261209184217).
	MCPServerStatus = "mcp_server_status"
	// APIConsumerTeams lets a seller give consumer plans more than one seat,
	// so one subscription has members (ADR-20261209184216).
	APIConsumerTeams = "api_consumer_teams"
	// PublicSourceDeploys lets source-ref deploys and scans read a public
	// GitHub repository no installation of the account sees
	// (ADR-20261126164847).
	PublicSourceDeploys = "public_source_deploys"
	// FirstGitFrameworks lets first Git deploy plan every inferred HTTP
	// server framework, not only FastAPI (ADR-20261218222848).
	FirstGitFrameworks = "first_git_frameworks"
	// OneClickStarters lets the console deploy a starter that needs no setup
	// from the archive the CLI uploads (ADR-20261206162856).
	OneClickStarters = "one_click_starters"

	// LocalImageDeploys releases uploaded image archives
	// (`deploy --local-image`, ADR-20261127120000).
	LocalImageDeploys = "local_image_deploys"

	// Edge rule features released by platform flags (ADR-20261023113721).
	EdgeWAFBlocking = "edge_waf_blocking"
	EdgeChallenge   = "edge_challenge"
	EdgePenaltyBox  = "edge_penalty_box"
	EdgeAttackMode  = "edge_attack_mode"
	EdgeAICrawlers  = "edge_ai_crawlers"
	// EdgeWAFStrictInspection releases ADR-831 amendment 21's in-path WAF
	// changes: a URI past the inspection bound is a detection, and warn and
	// block rules check the wider CRS rule set.
	EdgeWAFStrictInspection = "edge_waf_strict_inspection"
	// EdgeWAFInlineBody releases ADR-831 amendment 22: under strict
	// inspection, warn and block rules also score the body's first 12 fields
	// (within 2 KiB) in-path.
	EdgeWAFInlineBody = "edge_waf_inline_body"
	// EdgeWAFSampledPenalty releases ADR-831 amendment 24: a block rule's
	// off-path detections count toward its penalty box like its refusals.
	EdgeWAFSampledPenalty = "edge_waf_sampled_penalty"
	// EdgeWAFGraphQLValues releases ADR-831 amendment 26: checks score a
	// GraphQL request's values, not its query text.
	EdgeWAFGraphQLValues = "edge_waf_graphql_values"
	// OrgResourceMoves releases moving a project or a standalone app into
	// another organization (ADR-20261129140000).
	OrgResourceMoves = "org_resource_moves"
	// OrgMultipleOwners releases adding more owners to an organization
	// (ADR-20261201201442).
	OrgMultipleOwners = "org_multiple_owners"
	// ProtectedEnvironmentApprovals releases holding a developer's change to
	// a protected project environment for an owner's or admin's approval
	// (ADR-20261205155648).
	ProtectedEnvironmentApprovals = "protected_environment_approvals"
	// ProductControl releases Gregale Product Control (ADR-1701) to the
	// accounts that own the apps selling through it (ADR-20261215133653). It
	// replaces the FAAS_PRODUCT_CONTROL_ENABLED startup switch.
	ProductControl = "product_control"
)

// EdgeFeatures are the edge rule features apid refuses to configure and
// gatewayd-internal stops enforcing while their flag is off for an account.
var EdgeFeatures = []string{EdgeWAFBlocking, EdgeChallenge, EdgePenaltyBox, EdgeAttackMode, EdgeAICrawlers}

// RealtimePreviews are the flags apid decides per endpoint and sends to
// realtimed with the endpoint's registration (ADR 20261021080640).
var RealtimePreviews = []string{RealtimeResume, RealtimeTickets, RealtimeAccess, RealtimeOccupancy}

// Attribute is a subject attribute a rule can constrain beyond the account,
// which every consumer always knows (ADR 20261021080640).
type Attribute string

const (
	// AttributePlan means every consumer knows the account's plan.
	AttributePlan Attribute = "plan"
	// AttributeOrg means every consumer knows the organization the request
	// acts under.
	AttributeOrg Attribute = "org"
)

// Spec declares one platform flag. Adding a flag is a code change: the
// catalog is the contract between the operator surface and the daemons that
// evaluate it.
type Spec struct {
	Key         string
	Label       string
	Description string
	// Capability is the pkg/productcap capability the flag releases, if any.
	Capability string
	// ADR is the decision that introduced the gate.
	ADR string
	// Consumers are the daemons that evaluate the flag.
	Consumers []string
	// Attributes are the subject attributes every consumer can supply. A
	// rule that constrains any other attribute is refused when written, so it
	// can never silently match nobody.
	Attributes []Attribute
	// RetireBy is the date (YYYY-MM-DD) by which a preview flag should be
	// removed or folded into general availability; empty for a kill switch
	// with no planned end.
	RetireBy string
	// LegacyEnv names the environment variables read as the boot fallback
	// before an operator has written a value.
	LegacyEnv []string
	// HealthRoutes are the apid route patterns whose error rate judges an
	// automatic ramp of the flag. A flag without them refuses a ramp.
	HealthRoutes []string
	// Default applies when neither the environment nor an operator value is
	// present.
	Default Definition
	// Core marks a platform-core capability flag: writing it off needs an
	// explicit force (ADR-20261023115741).
	Core bool
	// Generated reports a flag derived from the product capability catalog
	// rather than declared by hand.
	Generated bool
	// Parent is the capability whose flag must also be on: a sub-feature
	// flag never releases more than its parent does.
	Parent string
}

var catalog = []Spec{
	{
		Key:   AgentRunContexts,
		Label: "Agent runs with contexts",
		Description: "Admit agent runs, and hosted-agent suites, that name an agent context. Turn it on only after every agentd, schedd and vmmd runs a " +
			"release that attaches context drives: an older one starts the run without them.",
		Consumers: []string{"apid"},
		ADR:       "ADR-20261027090019",
		Default:   Definition{Enabled: false, Default: false},
	},
	{
		Key:   AgentRunWorkspaces,
		Label: "Continue agent runs",
		Description: "Let agent versions keep their runs' workspaces, and runs continue a finished one. Turn it on only after every agentd, schedd, vmmd " +
			"and agent guest runs a release with run workspaces, and agentd has FAAS_AGENTD_RUN_WORKSPACES=1: otherwise nothing is kept.",
		Consumers: []string{"apid"},
		ADR:       "ADR-20261223080000",
		Default:   Definition{Enabled: false, Default: false},
	},
	{
		Key:   AgentRunFanout,
		Label: "Agent run fan-out",
		Description: "Let agent versions and runs declare fanout: several candidate runs of one task, scored by checks, a test command or a judge, of which " +
			"the best one's outputs are delivered. Turn it on only after every agentd and outboundd runs a release with it: an older agentd never ends such a " +
			"run. While it is off, the fan-out a version declares is ignored and its runs run once. A test command also needs agent_run_workspaces.",
		Consumers: []string{"apid", "schedd"},
		ADR:       "ADR-20261224162000",
		Default:   Definition{Enabled: false, Default: false},
	},
	{
		Key:   AgentMemory,
		Label: "Agent memory",
		Description: "Let agent versions remember facts between runs, and show the owner what they remember. Turn it on only after every agentd " +
			"runs a release with agent memory, and outboundd has FAAS_OUTBOUND_AGENT_MEMORY=1: otherwise nothing is remembered.",
		Consumers: []string{"apid"},
		ADR:       "ADR-20261224201500",
		Default:   Definition{Enabled: false, Default: false},
	},
	{
		Key:   AgentAutoScoring,
		Label: "Automatic agent scoring",
		Description: "Let agent versions have a model of the account's own grade a sample of their runs, and compare the grades in gradual rollouts. " +
			"Accounts need agent_run_scores too. Turn it on only after outboundd has FAAS_OUTBOUND_AGENT_SCORING=1: otherwise nothing is graded.",
		Consumers: []string{"apid"},
		ADR:       "ADR-20261222121500",
		Default:   Definition{Enabled: false, Default: false},
	},
	{
		Key:   AgentRunCheckpoints,
		Label: "Rewind agent runs",
		Description: "Let agent versions keep a checkpoint before each model call, and runs go back to one. Turn it on only after every agentd, schedd, " +
			"vmmd and agent guest runs a release with run checkpoints, and agentd has FAAS_AGENTD_RUN_CHECKPOINTS=1: otherwise no checkpoint is kept.",
		Consumers: []string{"apid"},
		ADR:       "ADR-20261224211500",
		Parent:    AgentRunWorkspaces,
	},
	{
		Key:   AgentEnvironments,
		Label: "Agent environments",
		Description: "Let an agent use a harness preset in an image built from its own Dockerfile. Turn it on only after every agentd, schedd, " +
			"vmmd and agent guest runs a release with agent environments: otherwise these runs fail.",
		Consumers: []string{"apid"},
		ADR:       "ADR-20261231150500",
		Default:   Definition{Enabled: false, Default: false},
	},
	{
		Key:   AgentConversationTurns,
		Label: "Conversations with hosted agents",
		Description: "Start conversations with hosted agents and send them messages. Turn it on only after every agentd runs a release that saves " +
			"replies: an older one ends a turn with an empty reply. Reading, stopping and deleting work whatever it says.",
		Consumers: []string{"apid"},
		ADR:       "ADR-20261224213000",
		Default:   Definition{Enabled: false, Default: false},
	},
	{
		Key:   AgentConversationFiles,
		Label: "Files in conversations with hosted agents",
		Description: "Send files in conversations. Turn it on only after every agentd, schedd, vmmd and agent guest runs a release that takes them: " +
			"an older one refuses the turn or leaves the files out. Files that were sent can always be read.",
		Consumers: []string{"apid"},
		ADR:       "ADR-20261224213000",
		Parent:    AgentConversationTurns,
		Default:   Definition{Enabled: false, Default: false},
	},
	{
		Key:         AIGatewayModelComparisons,
		Capability:  "ai-model-comparisons",
		Label:       "AI gateway model comparisons",
		Description: "Compare candidate models in the playground, apply stricter evaluation scoring and run extended route canary checks.",
		Consumers:   []string{"apid", "outboundd"},
		ADR:         "ADR-20261217151500",
		Attributes:  []Attribute{AttributePlan},
		// Beta (ADR-20261223121730): on until an operator writes it. The handlers
		// refuse plans without the AI gateway.
		Default: Definition{Enabled: true, Default: true},
	},
	{
		Key:         AIGatewayDevCredentialsAndCI,
		Capability:  "ai-development-credentials",
		Label:       "AI gateway development credentials and CI",
		Description: "Issue scoped development credentials, isolate preview usage and check reviewed fixtures in CI. Includes the bring-your-own-key pilot.",
		Consumers:   []string{"apid", "outboundd"},
		ADR:         "ADR-20261217191000",
		Attributes:  []Attribute{AttributePlan},
		// Beta (ADR-20261223121730): on until an operator writes it, except the
		// Free bring-your-own-key pilot, which stays off.
		Default: Definition{Enabled: true, Default: true, Rules: []Rule{{ID: "no-free-pilot", Plans: []string{"free"}, Value: boolValue(false)}}},
	},
	{
		Key:         GregaleModels,
		Capability:  "gregale-models",
		Label:       "Gregale-supplied AI models",
		Description: "Let paid accounts call models Gregale supplies through the AI gateway, paid from their allowance and prepaid credit.",
		Consumers:   []string{"apid", "outboundd"},
		ADR:         "ADR-20261223123851",
		Default:     Definition{Enabled: false, Default: false},
	},
	{
		Key:         AIGatewayTaskOutcomes,
		Capability:  "ai-task-studies",
		Label:       "AI gateway task outcomes",
		Description: "Record task outcomes and compare cost per completion across two routes without changing traffic.",
		Consumers:   []string{"apid", "outboundd"},
		ADR:         "ADR-20261217222500",
		Attributes:  []Attribute{AttributePlan},
		// Beta (ADR-20261223121730): on until an operator writes it. The handlers
		// refuse plans without the AI gateway.
		Default: Definition{Enabled: true, Default: true},
	},
	{
		Key:         AIGatewayTaskCanaries,
		Capability:  "ai-task-canaries",
		Label:       "AI gateway task canaries",
		Description: "Compare pinned routes on live tasks for one deployment and require manual promotion.",
		Consumers:   []string{"apid", "outboundd"},
		ADR:         "ADR-20261217234800",
		Attributes:  []Attribute{AttributePlan},
		// Beta (ADR-20261223121730): on until an operator writes it. The handlers
		// refuse plans without the AI gateway.
		Default: Definition{Enabled: true, Default: true},
	},
	{
		Key:         AIGatewayCanaryPlanning,
		Label:       "AI gateway canary planning",
		Description: "Estimate sample size, spend and decision feasibility before enrolling tasks.",
		Consumers:   []string{"apid"},
		ADR:         "ADR-20261218003000",
		Default:     Definition{Enabled: false, Default: false},
	},
	{
		Key:         AIGatewayAgentRehearsals,
		Label:       "AI gateway agent rehearsals",
		Description: "Require a verified agent rehearsal to launch a task canary and recheck the evidence before promotion.",
		Consumers:   []string{"apid"},
		ADR:         "ADR-20261218004500",
		Default:     Definition{Enabled: false, Default: false},
	},
	{
		Key:         AIGatewayCostPerQualityPass,
		Label:       "AI gateway cost per quality pass",
		Description: "Show cost per quality pass and compare quality between routes without changing the live promotion rule.",
		Consumers:   []string{"apid"},
		ADR:         "ADR-20261218010000",
		Default:     Definition{Enabled: false, Default: false},
	},
	{
		Key:         AIGatewaySimulatedToolTrials,
		Label:       "AI gateway simulated tool trials",
		Description: "Compare two pinned models on synthetic tickets with simulated tools before a task canary.",
		Consumers:   []string{"apid", "outboundd"},
		ADR:         "ADR-20261218013000",
		Default:     Definition{Enabled: false, Default: false},
	},
	{
		Key:         AIGatewayFallbackAnalysis,
		Label:       "AI gateway fallback analysis",
		Description: "Count tasks that reached a backup model and estimate how price changes affect savings per quality pass.",
		Consumers:   []string{"apid"},
		ADR:         "ADR-20261218020000",
		Default:     Definition{Enabled: false, Default: false},
	},
	{
		Key:         AIGatewayFreeAgents,
		Label:       "Agents on the Free plan",
		Description: "Let Free accounts run one Claude agent through the AI gateway on their own key, within the plan's agent allowance. The AI gateway's kill switch still applies.",
		Consumers:   []string{"apid", "outboundd"},
		Attributes:  []Attribute{AttributePlan},
		ADR:         "ADR-20261223163000",
		Default:     Definition{Enabled: false, Default: false},
	},
	{
		Key:         AIGateway,
		Label:       "AI gateway",
		Description: "Release the AI gateway preview to accounts. The kill switch turns the gateway off platform-wide; plan entitlement is still enforced.",
		Capability:  "ai-gateway",
		ADR:         "ADR-998",
		Consumers:   []string{"apid", "outboundd"},
		Attributes:  []Attribute{AttributePlan},
		LegacyEnv:   []string{"FAAS_AI_GATEWAY_ENABLED", "FAAS_AI_GATEWAY_ACCOUNTS"},
		RetireBy:    "2027-01-31",
	},
	{
		Key:          CustomerFlags,
		Label:        "Customer Flags",
		Description:  "Release customer feature flags (configuration, runtime reads and rollout automation) to accounts.",
		Capability:   "feature-flags",
		ADR:          "ADR-377",
		Consumers:    []string{"apid"},
		Attributes:   []Attribute{AttributePlan, AttributeOrg},
		LegacyEnv:    []string{"FAAS_FLAGS_ENABLED"},
		HealthRoutes: []string{"GET /v1/projects/{slug}/environments/{environment}/flags", "PUT /v1/projects/{slug}/environments/{environment}/flags", "POST /v1/projects/{slug}/environments/{environment}/flags/{key}/inspect"},
		// Beta (ADR-20261210122852): on for every account until an operator writes it.
		Default: Definition{Enabled: true, Default: true},
	},
	{
		Key:         ApplicationAuth,
		Capability:  "application-auth",
		Label:       "Application Auth",
		Description: "Release application Auth (the Auth screens and the auth credential mode) to accounts. Apps already using Auth keep running while it is off.",
		ADR:         "ADR-1190",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		LegacyEnv:   []string{"FAAS_APPLICATION_AUTH_ENABLED", "FAAS_APPLICATION_AUTH_ACCOUNTS"},
		RetireBy:    "2027-01-31",
	},
	{
		Key:         LiveQueries,
		Capability:  "live-queries",
		Label:       "Live queries",
		Description: "Release live queries (incremental SQL results over realtime) to accounts. Decided by account only, because the realtime path knows nothing else, so plan and org rules are refused. Unless every account is included, the live-query routes stay hidden from accounts outside it.",
		ADR:         "ADR-20261016151947",
		Consumers:   []string{"apid"},
		LegacyEnv:   []string{"FAAS_LIVE_QUERIES_ACCOUNTS"},
		RetireBy:    "2027-01-31",
	},
	{
		Key:          ChangeTimeline,
		Capability:   "change-timeline",
		Label:        "Change timeline",
		Description:  "Release the app change timeline preview (GET /v1/apps/{slug}/changes and its dashboard page) to accounts.",
		ADR:          "ADR-751",
		Consumers:    []string{"apid"},
		Attributes:   []Attribute{AttributePlan, AttributeOrg},
		LegacyEnv:    []string{"FAAS_CHANGE_TIMELINE_ENABLED"},
		HealthRoutes: []string{"GET /v1/apps/{slug}/changes"},
		RetireBy:     "2027-01-31",
	},
	{
		Key:         AnomalyAlerts,
		Capability:  "anomaly-alerts",
		Label:       "Anomaly alerts",
		Description: "Release baseline alert comparisons (above_baseline, below_baseline) to accounts. Existing rules keep evaluating while it is off; only creating or changing one is refused.",
		ADR:         "ADR-744",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		LegacyEnv:   []string{"FAAS_ANOMALY_ALERTS_ENABLED"},
		RetireBy:    "2027-01-31",
	},
	{
		Key:         TriggerBatchDelivery,
		Label:       "Trigger batch delivery",
		Description: "Release batch delivery (delivery: batch) on triggers to accounts. Triggers that already deliver in batches keep doing so while it is off; only creating one or switching one to batch is refused.",
		ADR:         "ADR-1321",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		LegacyEnv:   []string{"FAAS_TRIGGER_BATCH_DELIVERY_PREVIEW_ENABLED"},
		RetireBy:    "2027-01-31",
	},
	{
		Key:          OperationSchedules,
		Capability:   "operation-schedules",
		Label:        "Operation schedules",
		Description:  "Release Operation schedules to accounts: the schedule routes, and firing of their schedules. Decided by account only, because the schedule firer knows nothing else.",
		ADR:          "ADR-20261018161833",
		Consumers:    []string{"apid"},
		LegacyEnv:    []string{"FAAS_OPERATION_SCHEDULES_ACCOUNTS"},
		HealthRoutes: []string{"GET /v1/apps/{slug}/operation-schedules", "POST /v1/apps/{slug}/operation-schedules/{id}/cancel", "GET /v1/platform-tenant-self/customer-operation-schedules", "POST /v1/platform-tenant-self/customer-operation-schedules"},
	},
	{
		Key:          OperationChildren,
		Capability:   "operation-children",
		Label:        "Child Operations",
		Description:  "Release child Operations to accounts: starting children and cascading a parent's cancellation to them. Decided by account only.",
		ADR:          "ADR-20261018183000",
		Consumers:    []string{"apid"},
		LegacyEnv:    []string{"FAAS_OPERATION_CHILDREN_ACCOUNTS"},
		HealthRoutes: []string{"GET /v1/apps/{slug}/operations/{id}/children", "GET /v1/platform-tenant-self/customer-operations/{id}/children"},
	},
	{
		Key:          ServiceMap,
		Capability:   "service-map",
		Label:        "Service map",
		Description:  "Release the service map preview (GET /v1/service-map and its dashboard page) to accounts. The plan check for per-app metrics still applies.",
		ADR:          "ADR-1131",
		Consumers:    []string{"apid"},
		Attributes:   []Attribute{AttributePlan, AttributeOrg},
		LegacyEnv:    []string{"FAAS_SERVICE_MAP_ENABLED"},
		HealthRoutes: []string{"GET /v1/service-map"},
		RetireBy:     "2027-01-31",
	},
	{
		Key:         GuestTracing,
		Label:       "Guest request tracing",
		Description: "Release in-guest request tracing to accounts: apps may turn tracing on. vmmd's trace receiver is on by default on every node with a state store (FAAS_GUEST_TRACING_ENABLED=0 turns it off on a node).",
		ADR:         "ADR-958",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan},
		LegacyEnv:   []string{"FAAS_GUEST_TRACING_ENABLED"},
	},
	{
		Key:          StaticEgressIP,
		Capability:   "static-egress-ip",
		Label:        "Static egress IP",
		Description:  "Release static egress IP management for apps to accounts.",
		ADR:          "ADR-119",
		Consumers:    []string{"apid"},
		Attributes:   []Attribute{AttributePlan, AttributeOrg},
		LegacyEnv:    []string{"FAAS_STATIC_EGRESS_IP_ENABLED"},
		HealthRoutes: []string{"GET /v1/apps/{slug}/static-egress-ip", "PUT /v1/apps/{slug}/static-egress-ip", "DELETE /v1/apps/{slug}/static-egress-ip"},
	},
	{
		Key:         RealtimeResume,
		Label:       "Realtime resume protocol",
		Description: "Release the v2 resumable realtime protocol (history, presence, signals) to accounts. apid sends the decision with each endpoint's registration; a realtime node also needs FAAS_REALTIME_RESUME_PREVIEW_ENABLED. Takes effect for new connections within the 30-second endpoint reconcile.",
		ADR:         "ADR-369",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		LegacyEnv:   []string{"FAAS_REALTIME_RESUME_PREVIEW_ENABLED"},
		RetireBy:    "2027-01-31",
	},
	{
		Key:         RealtimeTickets,
		Capability:  "realtime-tickets",
		Label:       "Realtime subscription tickets",
		Description: "Release short-lived channel subscription tickets to accounts: the ticket API on apid and ticket connections on realtime nodes, which also need FAAS_REALTIME_TICKETS_PREVIEW_ENABLED.",
		ADR:         "ADR-1117",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		LegacyEnv:   []string{"FAAS_REALTIME_TICKETS_PREVIEW_ENABLED"},
		RetireBy:    "2027-01-31",
		HealthRoutes: []string{
			"POST /v1/apps/{slug}/realtime/endpoints/{id}/tickets", "DELETE /v1/apps/{slug}/realtime/endpoints/{id}/tickets",
			"DELETE /v1/apps/{slug}/realtime/endpoints/{id}/tickets/{ticket}",
		},
	},
	{
		Key:         RealtimeAccess,
		Capability:  "realtime-access",
		Label:       "Realtime access revocation",
		Description: "Release durable principal channel and session revocation to accounts: the access API on apid and its enforcement on realtime nodes, which also need FAAS_REALTIME_ACCESS_PREVIEW_ENABLED.",
		ADR:         "ADR-1113",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		LegacyEnv:   []string{"FAAS_REALTIME_ACCESS_PREVIEW_ENABLED"},
		RetireBy:    "2027-01-31",
		HealthRoutes: []string{
			"GET /v1/apps/{slug}/realtime/endpoints/{id}/principals/{principal}/access",
			"POST /v1/apps/{slug}/realtime/endpoints/{id}/principals/{principal}/access",
		},
	},
	{
		Key:          RealtimeOccupancy,
		Capability:   "realtime-occupancy",
		Label:        "Realtime channel occupancy",
		Description:  "Release channel occupancy to accounts: the occupancy API on apid and live occupancy frames and SSE events on realtime nodes, which also need FAAS_REALTIME_OCCUPANCY_PREVIEW_ENABLED.",
		ADR:          "ADR-1324",
		Consumers:    []string{"apid"},
		Attributes:   []Attribute{AttributePlan, AttributeOrg},
		LegacyEnv:    []string{"FAAS_REALTIME_OCCUPANCY_PREVIEW_ENABLED"},
		RetireBy:     "2027-01-31",
		HealthRoutes: []string{"GET /v1/apps/{slug}/realtime/endpoints/{id}/occupancy"},
	},
	{
		Key:        APIMonetization,
		Capability: "api-monetization",
		Label:      "API monetization",
		Description: "Release API monetization (rate cards, plans, statements, credits, invoice exports, billing runs and their gateway enforcement) " +
			"to accounts. The api_monetization_enabled runtime switch still releases it to every account. Unless every account is included, " +
			"its routes answer an unregistered route to accounts outside the flag after authentication.",
		ADR:       "ADR-20261020170649",
		Consumers: []string{"apid", "gatewayd-internal"},
	},
	{
		Key:         AppHealthWorkers,
		Label:       "Worker health",
		Description: "Assess worker pools in app health (running replicas against the pool minimum, backlog age, recent dead letters) for the accounts it releases. Off, a worker's health reads unsupported, as before.",
		ADR:         "ADR-20261102091500",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		RetireBy:    "2027-03-31",
	},
	{
		Key:         IssueAutoCapture,
		Label:       "Automatic issue capture",
		Description: "Load the capture hook into Node and Python apps whose issue_capture setting is auto, so unhandled framework errors and deliberate 5xx exceptions open Gregale Issues without code. New apps on a plan with Issues start with auto while this is on. Needs the issues and issue-ingest capabilities too. Off, new deployments get no hook and apid refuses captured events.",
		ADR:         "ADR-20261223211542",
		Consumers:   []string{"apid", "imaged"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		RetireBy:    "2027-06-30",
		Parent:      "issues",
	},
	{
		Key:         IssueRuntimeFailures,
		Label:       "Runtime failure issues",
		Description: "Open Gregale Issues from an app's runtime failures: OOM kills, failed boots, liveness failures and restart-loop parks, leaving out failures the node rule blames on the platform. Needs the issues and issue-ingest capabilities too. Off, runtime failures open no issues, as before.",
		ADR:         "ADR-20261215205834",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		RetireBy:    "2027-06-30",
		Parent:      "issues",
		// On for every account since 2026-12-22, until an operator writes it.
		Default: Definition{Enabled: true, Default: true},
	},
	{
		Key:         AgentMissions,
		Label:       "Agent missions",
		Description: "Let a hosted agent thread start a mission: handoffs from it and from every thread that receives one join the mission, count against its depth, thread and handoff limits, and appear on its timeline, and its root thread can finish or cancel all of it. Needs the agents capability too. Off, the mission tools answer that missions are unavailable; existing missions keep enforcing their limits.",
		ADR:         "ADR-20261218143724",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		RetireBy:    "2027-06-30",
		Parent:      "agents",
	},
	{
		Key:         AgentMissionTasks,
		Label:       "Agent mission tasks",
		Description: "Start a mission from the API or CLI without a hosted agent, add people, API keys and hosted apps to it, and give them numbered tasks to claim, discuss and settle (gregale agent mission start, join, invite, task). People in the mission's organization read it; an agent's key sees only missions it was added to. Agents report the cost of work outside Gregale, which counts toward the budget and is never billed. Needs agent_missions too. Off, the routes do not exist and missions are read per account; stored tasks are kept with their mission, and its cancel still ends them.",
		ADR:         "ADR-20261225073835",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		RetireBy:    "2027-06-30",
		Parent:      "agents",
	},
	{
		Key:         AgentExternalTraces,
		Label:       "Traces of outside agents",
		Description: "Let an account send OpenTelemetry traces of agents that run outside Gregale to /v1/agent-traces/v1/traces, within its plan's monthly quota, and read them over the API, CLI and MCP (gregale agent trace). Off, the routes answer 404, so exporters drop their spans; stored traces are kept until they expire.",
		ADR:         "ADR-20261228150000",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan},
		RetireBy:    "2027-06-30",
		Parent:      "agents",
	},
	{
		Key:         AgentRunScores,
		Label:       "Scores of agent runs",
		Description: "Let an account score its hosted agents' runs from 0 to 1 over the API, CLI and MCP (gregale agent score), compare versions by score, and create short-lived tokens with which a web page's visitor sets one score of one run at /v1/agent-score. Off, the routes answer 404 and visitors' tokens are refused; stored scores are kept.",
		ADR:         "ADR-20261222121500",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan},
		RetireBy:    "2027-06-30",
		Parent:      "agents",
	},
	{
		Key:         AgentMissionWorkers,
		Label:       "Hosted agents as mission workers",
		Description: "Let a person add one of the account's hosted agents to a mission (gregale agent mission worker create). Gregale claims matching tasks for it, starts one run per claim, and settles the task from the run's result.json. The runs are billed to the mission's account like any other run and count toward the mission's budget. Needs agent_missions and agent_mission_tasks too. Off, no worker can be added and no new run starts; runs already started still settle their tasks.",
		ADR:         "ADR-20261225073835",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan},
		RetireBy:    "2027-06-30",
		Parent:      "agents",
	},
	{
		Key:         AgentMissionModelStop,
		Label:       "Missions stop model calls",
		Description: "Let the AI gateway refuse a mission's model calls once the mission reached its budget (mission_budget_reached) or ended (mission_closed): calls tagged mission=<id>, and calls of hosted runs that work for the mission. A stopped run's task goes back to the queue without using an attempt. The gateway lets calls through when it cannot read the mission. It applies to every mission the account has, whatever agent_missions says for it now. Off, model calls are counted toward the budget but not stopped.",
		ADR:         "ADR-20261225073835",
		Consumers:   []string{"outboundd"},
		Attributes:  []Attribute{AttributePlan},
		RetireBy:    "2027-06-30",
		Parent:      "agents",
	},
	{
		Key:         AgentTeams,
		Label:       "Agent teams",
		Description: "Let a gregale.yaml declare teams of hosted agents (teams), released and rolled back with the app, and start one with gregale agent team run. Starting a team creates a mission with its workers and tasks; planner tasks add tasks, and a check sends rejected work back for a limited number of rounds before it asks a person. Needs the agents-as-code capability, agent_missions, agent_mission_tasks and agent_mission_workers too. Off, the teams key is refused as unknown and no team starts; missions already started go on.",
		ADR:         "ADR-20261229103500",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		RetireBy:    "2027-06-30",
		Parent:      "agents",
	},
	{
		Key:         AgentDirectory,
		Label:       "Agent directory",
		Description: "Let hosted agent threads find other agents in their account and organization by the card each declares under agent.card in gregale.yaml (gregale_find_agent, GET /v1/agent-directory), and hand work to one of an agent's skills, with the handoff's context checked against the skill's input schema. Needs the agents capability too. Off, gregale_find_agent answers that the directory is unavailable, handoffs refuse a skill, and the routes do not exist; cards are still stored with deployments.",
		ADR:         "ADR-20261218143724",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		RetireBy:    "2027-06-30",
		Parent:      "agents",
	},
	{
		Key:         AgentMissionChannel,
		Label:       "Agent mission channel",
		Description: "Let the threads of a mission post to, read and subscribe to its topics (gregale_mission_post, gregale_mission_read, gregale_mission_subscribe). Subscribers are woken with the topic and latest sequence number, never a post's body. Needs agent_missions too. Off, the tools answer that the channel is unavailable; stored posts are kept with their mission.",
		ADR:         "ADR-20261218143724",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		RetireBy:    "2027-06-30",
		Parent:      "agents",
	},
	{
		Key:         AgentCrossAccount,
		Label:       "Agents in other accounts",
		Description: "Let an account list a hosted agent for named accounts or everyone (gregale agent listing), let an organization's owners and admins allow a listed agent with an approval mode (gregale agent allow), and let that organization's agents hand work to it, with held offers approved by people on either side. Results only: files, mission membership and pricing across accounts are not in this release. Off, handoffs stay inside the account and the routes do not exist; listings and allowances are kept.",
		ADR:         "ADR-20261218143724",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		RetireBy:    "2027-06-30",
		Parent:      "agents",
	},
	{
		Key:         AgentA2A,
		Label:       "Agents over A2A",
		Description: "Serve a listed hosted agent whose card accepts a2a as an A2A 1.0 server at /v1/a2a/agents/{app}: its agent card, SendMessage, SendStreamingMessage, GetTask, ListTasks, CancelTask and SubscribeToTask over JSON-RPC or HTTP+JSON. Callers use a Gregale API or agent key of an account the listing names, or a consumer key of the app; each task is a handoff to the app's handoffs inbox and paid skills are charged to the caller's consumer statement. Also lets a sending app's agents hand tasks to outside A2A agents its organization allows under /v1/orgs/{slug}/agent-remotes, as gregale_handoff agent \"a2a:<name>\"; apid sends, polls and cancels them. Off, the routes answer not found and outside agents are unreachable; tasks already made stay readable.",
		ADR:         "ADR-20261218143724",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		RetireBy:    "2027-06-30",
		Parent:      "agents",
	},
	{
		Key:         PostgresSchemaRuns,
		Label:       "Postgres schema runs",
		Description: "Run a SQL script against a managed database with an app's migration credential, on demand, as a schema app task (gregale postgres migrate). Off, apid refuses the SQL built-in as an invalid app task request, as before.",
		ADR:         "ADR-20261201151132",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		RetireBy:    "2027-06-30",
	},
	{
		Key:         PostgresMigrationTunnels,
		Label:       "Postgres migration tunnels",
		Description: "Relay PostgreSQL connections to a managed database with an app's migration credential, kept in a schema app task VM (gregale data-api move and data-api import). Turn on only after every compute node runs a runtime release whose guest-init has the tunnel built-in. Off, apid refuses the tunnel built-in as an invalid app task request, as before.",
		ADR:         "ADR-20261201151132",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		RetireBy:    "2027-06-30",
	},
	{
		Key:         PostgresDatabaseTasks,
		Capability:  "postgres-database-tasks",
		Label:       "Postgres database tasks",
		Description: "Run SQL on a managed database that no app is bound to, as a database task in a task VM that belongs to the database (POST /v1/postgres/databases/{id}/tasks). Off, the task routes answer 404 and the CLI keeps needing a bound app, as before.",
		ADR:         "ADR-20261204214006",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		RetireBy:    "2027-06-30",
	},
	{
		Key:         PostgresChanges,
		Capability:  "postgres-changes",
		Label:       "Postgres change workers",
		Description: "Capture Postgres row changes into a worker's queue: the postgres-changes API, CLI and gregale.yaml block, with Gregale installing capture on managed databases. Off, the API refuses and deploys skip the block, as before. schedd also needs FAAS_COMMIT_RELAY_ENABLED.",
		ADR:         "ADR-20261112140000",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		RetireBy:    "2027-06-30",
	},
	{
		Key:         PostgresCustomRoles,
		Capability:  "postgres-custom-roles",
		Label:       "Postgres custom roles",
		Description: "Declare NOLOGIN group roles on a managed database and grant them to its own logins, BYPASSRLS allowed except with Data API or Auth, so tools such as Windmill run with Gregale credentials. Off, the roles API refuses, as before.",
		ADR:         "ADR-20261116213000",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		RetireBy:    "2027-06-30",
		// Beta (ADR-20261125232048): on for every account until an operator writes it.
		Default: Definition{Enabled: true, Default: true},
	},
	{
		Key:         QueueMessageGroups,
		Label:       "Ordered queue message groups",
		Description: "Accept group_key on queue sends: messages with the same key are delivered one at a time in send order, on push and pull consumers, through the built-in gregale-ordered work policy. Off, a send with group_key is refused, as before.",
		ADR:         "ADR-20261112193306",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		RetireBy:    "2027-06-30",
	},
	{
		Key:         AppHealthMemory,
		Label:       "Memory-pressure health",
		Description: "Warn in app health when an app's guests ran short of memory in the last day (available memory at 15% or less), before an OOM kill, for the accounts it releases. Off, app health has no memory check, as before.",
		ADR:         "ADR-20261102124306",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		RetireBy:    "2027-03-31",
	},
	{
		Key:         PostgresPoolSizing,
		Label:       "Postgres pool sizing",
		Description: "Stamp GREGALE_POSTGRES_POOL_MAX (the instance's per-instance concurrency, at most 10) on the deployments imaged builds for the accounts it releases; the SDKs' PostgresPoolBinding hands it to the pool factory as the default size. Off, deployments build as before.",
		ADR:         "ADR-20261104141122",
		Consumers:   []string{"imaged"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		RetireBy:    "2027-03-31",
	},
	{
		Key:         UpstreamSharedBases,
		Label:       "Shared upstream base images",
		Description: "Deploy an image built FROM a cataloged public base (Node, Python, Bun, Temurin, .NET and Debian tags in pkg/api/upstream_bases.go; any digest of a polled tag seen in the last 90 days), whether pulled from a registry, uploaded as an archive or built from a Dockerfile, as only its own layers over a shared copy of that base, for the accounts it releases, so only the customer's layers count toward the plan's image size. Off, those images deploy as a full root filesystem, as before.",
		ADR:         "ADR-20261205152258",
		Consumers:   []string{"imaged"},
		Attributes:  []Attribute{AttributePlan, AttributeOrg},
		RetireBy:    "2027-06-30",
	},
	{
		Key:         SharedSandboxImages,
		Label:       "Shared sandbox images",
		Description: "Start sandboxes and image runs of the accounts it releases from one prepared copy of a public registry image, shared across accounts, instead of downloading and preparing it per account. An image pulled with a registry credential always stays the account's own. While the kill switch is on, imaged also prepares the popular images in pkg/api/shared_images.go ahead of time. Off, each account prepares its own copy, as before; runner jobs already on a shared copy keep it.",
		ADR:         "ADR-20261225133000",
		Consumers:   []string{"imaged"},
		Attributes:  []Attribute{AttributePlan},
		RetireBy:    "2027-06-30",
	},
	{
		Key:         StrictBudgets,
		Capability:  "strict-budgets",
		Label:       "Strict budgets",
		Description: "Release strict (suspend_workloads) compute and egress budgets to accounts. Off by default until native acceptance passes. Strict budgets that are already enabled keep enforcing and stay editable while it is off; only creating or enabling one is refused.",
		ADR:         "ADR-1750",
		Consumers:   []string{"apid"},
		Attributes:  []Attribute{AttributePlan},
		RetireBy:    "2027-01-31",
	},
	{
		Key:   SupportGrants,
		Label: "Support access grants",
		Description: "Let organization owners and admins grant Gregale support time-limited access to deploy, roll back and restart their apps, " +
			"and let support request it. Decided per organization. Off, customers cannot create or approve grants and every existing grant is refused; " +
			"disabling the flag is the kill switch.",
		ADR:        "ADR-20261116163508",
		Consumers:  []string{"apid"},
		Attributes: []Attribute{AttributeOrg},
		RetireBy:   "2027-06-30",
	},
	{
		Key:        ProductAnalytics,
		Capability: "product-analytics",
		Label:      "Product analytics",
		Description: "Keep raw track() events for the plan's analytics retention and serve event series, flag breakdowns, funnels and retention. " +
			"Off, events still feed flag experiments, no raw event is stored and the insights routes refuse.",
		ADR:          "ADR-20261117084505",
		Consumers:    []string{"apid"},
		Attributes:   []Attribute{AttributePlan, AttributeOrg},
		HealthRoutes: []string{"GET /v1/projects/{slug}/environments/{environment}/insights/events"},
		RetireBy:     "2027-06-30",
		// Beta (ADR-20261210122852 amendment 4): on for every account until an
		// operator writes it. Free keeps no events, so its handlers refuse it
		// with 402 plan_feature_gated or 422, not the route gate's 404.
		Default: Definition{Enabled: true, Default: true},
	},
	{
		Key:   FreeProductAnalytics,
		Label: "Product analytics on Free",
		Description: "Give Free accounts their event quota and analytics retention: events, trends, funnels, retention, dashboards and saved insights. " +
			"Experiments, cohorts, profiles, exports and release reviews stay on paid plans. " +
			"Off, Free has no event quota, its analytics routes refuse and its saved insights stop running; events it already sent age out.",
		ADR:        "ADR-20261210122852",
		Consumers:  []string{"apid", "meterd"},
		Attributes: []Attribute{AttributePlan, AttributeOrg},
		RetireBy:   "2027-06-30",
		Parent:     ProductAnalytics,
	},
	{
		Key:   AnalyticsAnonymousVisitors,
		Label: "Analytics anonymous visitors",
		Description: "Accept analytics events sent with a browser key that carry a subject but name no customer: visitors who have not signed up. " +
			"They count in subject insights only, take at most half the monthly event quota and register no event names or property keys. Turn it on only after every apid and meterd runs a release that reads such events. " +
			"Off, an event without a customer is counted invalid; stored ones stay readable.",
		ADR:        "ADR-20261220100138",
		Consumers:  []string{"apid"},
		Attributes: []Attribute{AttributePlan, AttributeOrg},
		RetireBy:   "2027-06-30",
	},
	{
		Key:   AnalyticsImport,
		Label: "Analytics history import",
		Description: "Import past events from PostHog, Mixpanel or a file, up to the plan's analytics retention and a monthly allowance of its own. " +
			"Imported events count in reports only, never in experiments, cohorts or export destinations. Turn it on only after every apid and meterd runs a release that keeps them apart. " +
			"Off, no import starts or goes on; imports can still be listed and undone, and imported events stay.",
		ADR:        "ADR-20270101182500",
		Consumers:  []string{"apid"},
		Attributes: []Attribute{AttributePlan, AttributeOrg},
		RetireBy:   "2027-06-30",
		Parent:     ProductAnalytics,
	},
	{
		Key:   FlagExperimentAICost,
		Label: "Experiment AI cost",
		Description: "Release the ai_cost experiment metric (mean AI gateway cost per exposed customer, lower is better) and the opt-in AI cost guardrail. " +
			"Off, creating an experiment with either is refused; running ones keep their metric and guardrail.",
		ADR:        "ADR-20261215190241",
		Consumers:  []string{"apid"},
		Attributes: []Attribute{AttributePlan, AttributeOrg},
		RetireBy:   "2027-06-30",
	},
	{
		Key:   EdgeFlags,
		Label: "Edge flag routing",
		Description: "Let a variant flag rewrite request paths at the gateway, so apps without an SDK serve its variants; anonymous visitors " +
			"keep their bucket in a first-party cookie. Off, apid refuses edge routes and the gateway serves every request unchanged.",
		ADR:        "ADR-20261124212701",
		Consumers:  []string{"apid", "gatewayd-internal"},
		Attributes: []Attribute{AttributePlan},
		RetireBy:   "2027-06-30",
		// Beta (ADR-20261210122852): on for every account until an operator writes it.
		Default: Definition{Enabled: true, Default: true},
	},
	{
		Key:        FlagNotifications,
		Capability: "flag-notifications",
		Label:      "Flag notifications",
		Description: "Send experiment decisions (ship a variant, keep control) and problems (guardrail rollback, sample ratio mismatch), " +
			"a weekly digest of flags that need a decision and flag expiries to notification channels. Off, the settings routes refuse, " +
			"apid queues nothing and meterd sends nothing; queued notifications wait.",
		ADR:          "ADR-20261125085913",
		Consumers:    []string{"apid", "meterd"},
		Attributes:   []Attribute{AttributePlan, AttributeOrg},
		HealthRoutes: []string{"GET /v1/projects/{slug}/environments/{environment}/flags/notifications"},
		RetireBy:     "2027-06-30",
		// Beta (ADR-20261210122852): on for every account until an operator writes it.
		Default: Definition{Enabled: true, Default: true},
	},
	{
		Key:   FunnelDeploymentComparison,
		Label: "Funnel comparison around a deploy",
		Description: "List a project environment's recent deploys and compare a saved funnel before and after one of them, without a project release set. " +
			"Off, those routes refuse; comparisons that were already saved stay readable.",
		ADR:        "ADR-20261225220000",
		Consumers:  []string{"apid", "meterd"},
		Attributes: []Attribute{AttributePlan, AttributeOrg},
		RetireBy:   "2027-06-30",
		Parent:     "saved_insights",
	},
	{
		Key:   FunnelDeploymentMonitor,
		Label: "Funnel monitor checks deploys",
		Description: "Let the production funnel release monitor check ordinary deploys as well as project releases, and alert on a drop. " +
			"Turn it on only once meterd will not roll back past the release that added it: an older meterd crashes on a queued deploy alert. " +
			"Off, the monitor checks only project releases.",
		ADR:        "ADR-20261225220000",
		Consumers:  []string{"meterd"},
		Attributes: []Attribute{AttributePlan, AttributeOrg},
		RetireBy:   "2027-06-30",
		Parent:     FunnelDeploymentComparison,
	},
	{
		Key:        SavedInsights,
		Capability: "saved-insights",
		Label:      "Saved insights",
		Description: "Save analytics queries per environment, run and export them as CSV or JSON, and send their value to notification channels " +
			"as daily or weekly digests and threshold alerts. Off, the saved insight routes refuse and meterd sends nothing; saved rows are kept.",
		ADR:          "ADR-20261122190000",
		Consumers:    []string{"apid", "meterd"},
		Attributes:   []Attribute{AttributePlan, AttributeOrg},
		HealthRoutes: []string{"GET /v1/projects/{slug}/environments/{environment}/insights/saved"},
		RetireBy:     "2027-06-30",
		// Beta (ADR-20261210122852 amendment 4): on for every account until an
		// operator writes it. Free keeps no events, so its handlers refuse it
		// with 402 plan_feature_gated or 422, not the route gate's 404.
		Default: Definition{Enabled: true, Default: true},
	},
	{
		Key:   QuietPauseUnbilled,
		Label: "Unbilled quiet pause",
		Description: "Bill the seconds a VM runs, not the seconds it is quiet-paused between requests, for the accounts it releases. " +
			"It takes effect only where meterd's quiet_pause_unbilled mode is on; meterd counts every other account's paused seconds as in shadow mode and bills them in full. " +
			"Off by default: release it to internal accounts first, then to every account after the financial-model sign-off.",
		ADR:        "ADR-20261023171905",
		Consumers:  []string{"meterd", "schedd"},
		Attributes: []Attribute{AttributePlan, AttributeOrg},
		RetireBy:   "2027-06-30",
	},
	{
		Key:        EdgeWAFBlocking,
		Capability: "edge-waf-blocking",
		Label:      "Edge WAF warn and block",
		Description: "Release warn and block modes of WAF edge rules (kind=waf) to accounts. Off by default until launch; observe mode is not gated. " +
			"While it is off apid refuses creating a warn or block rule or switching a rule to one, and gateways inspect existing warn and block rules in observe mode only.",
		ADR:        "ADR-20261023113721",
		Consumers:  []string{"apid", "gatewayd-internal"},
		Attributes: []Attribute{AttributePlan},
		RetireBy:   "2027-03-31",
	},
	{
		Key:   EdgeWAFStrictInspection,
		Label: "Edge WAF strict inspection",
		Description: "Release ADR-831 amendment 21's WAF checks to accounts: warn and block rules check the wider in-path CRS rule set " +
			"(method enforcement, PHP, Node.js and generic injection, session fixation, Java incl. Log4Shell), and count a URI over 8 KiB as an uninspected-uri detection; " +
			"observe reports such URIs too. Off by default because rules already in block then start refusing long URIs and methods outside GET, HEAD, POST, OPTIONS, PUT, PATCH and DELETE. " +
			"While it is off, warn and block check the earlier rule set on the first 8 KiB of the URI.",
		ADR:        "ADR-831",
		Consumers:  []string{"gatewayd-internal"},
		Attributes: []Attribute{AttributePlan},
		RetireBy:   "2027-03-31",
	},
	{
		Key:   EdgeWAFInlineBody,
		Label: "Edge WAF in-path body checks",
		Description: "Release ADR-831 amendment 22 to accounts that also have edge_waf_strict_inspection: warn and block rules score the first 12 JSON values or form fields (within 2 KiB) of an uncompressed request body in-path, " +
			"so block refuses a body attack with 403 before the app wakes. Off by default because rules already in block then start refusing bodies observe only reported " +
			"(GraphQL bodies 932235/942290, prose with SQL 942350). While it is off, bodies are sampled and reported only.",
		ADR:        "ADR-831",
		Consumers:  []string{"gatewayd-internal"},
		Attributes: []Attribute{AttributePlan},
		RetireBy:   "2027-03-31",
	},
	{
		Key:   EdgeWAFSampledPenalty,
		Label: "Edge WAF penalties from sampled detections",
		Description: "Release ADR-831 amendment 24 to accounts that also have edge_waf_blocking, edge_penalty_box, edge_waf_strict_inspection and edge_waf_inline_body: when a block-mode waf rule with a penalty lets a request through " +
			"(an attack past the in-path body bound, in a compressed body, or a skipped check) and the off-path check then detects it, the detection counts toward the rule's penalty box " +
			"like a refusal, so the client's next requests are refused. Cookie-only and oversized detections never count. Off by default because existing penalties start boxing clients they did not box before.",
		ADR:        "ADR-831",
		Consumers:  []string{"gatewayd-internal"},
		Attributes: []Attribute{AttributePlan},
		RetireBy:   "2027-03-31",
	},
	{
		Key:   EdgeWAFGraphQLValues,
		Label: "Edge WAF GraphQL value scoring",
		Description: "Release ADR-831 amendment 26: on a GraphQL endpoint path (/graphql, /api/graphql, or a waf rule's graphql_paths) " +
			"WAF checks score the request's values (string literals in the query, variables) instead of the query text, which CRS reads as SQL (942190, 932235, 942290). " +
			"Off by default because it changes what existing rules score on those paths; text that is not GraphQL is still scored as sent.",
		ADR:        "ADR-831",
		Consumers:  []string{"gatewayd-internal"},
		Attributes: []Attribute{AttributePlan},
		RetireBy:   "2027-03-31",
	},
	{
		Key:        EdgeChallenge,
		Capability: "edge-browser-challenge",
		Label:      "Edge challenge rules",
		Description: "Release challenge edge rules (kind=challenge, with difficulty escalation) to accounts. Off by default until launch. " +
			"While it is off apid refuses creating a challenge rule or switching one on, and gateways serve no challenge pages, so existing rules are inert.",
		ADR:        "ADR-20261023113721",
		Consumers:  []string{"apid", "gatewayd-internal"},
		Attributes: []Attribute{AttributePlan},
		RetireBy:   "2027-03-31",
	},
	{
		Key:        EdgePenaltyBox,
		Capability: "edge-penalty-box",
		Label:      "Edge penalty box",
		Description: "Release edge rule penalties (penalty box) to accounts. Off by default until launch. " +
			"While it is off apid refuses adding a penalty to a rule or switching on a rule that has one, and gateways neither box clients nor refuse boxed ones; the rules themselves keep enforcing.",
		ADR:        "ADR-20261023113721",
		Consumers:  []string{"apid", "gatewayd-internal"},
		Attributes: []Attribute{AttributePlan},
		RetireBy:   "2027-03-31",
	},
	{
		Key:        EdgeAttackMode,
		Capability: "edge-attack-mode",
		Label:      "Edge attack mode",
		Description: "Release attack mode (an app-wide managed challenge rule) to accounts. Off by default until launch. Attack mode is a challenge rule, " +
			"so switching it on also needs edge_challenge. While it is off apid refuses switching attack mode on (switching it off always works), " +
			"and gateways leave an active attack-mode rule inert; other challenge rules are unaffected.",
		ADR:        "ADR-20261021220456",
		Consumers:  []string{"apid", "gatewayd-internal"},
		Attributes: []Attribute{AttributePlan},
		RetireBy:   "2027-03-31",
	},
	{
		Key:        EdgeAICrawlers,
		Capability: "edge-ai-crawler-controls",
		Label:      "Edge AI crawler conditions",
		Description: "Release the ai_crawler, ai_crawler_purpose and verified_ai_crawler edge-rule conditions (and the control-ai-crawlers recipe) to accounts. " +
			"Off by default until launch. While it is off apid refuses creating a rule that tests them or switching one on, and gateways evaluate them as absent; " +
			"AI crawler counts in the edge-protection summary and the crawler range refresh are not gated.",
		ADR:        "ADR-20261022083601",
		Consumers:  []string{"apid", "gatewayd-internal"},
		Attributes: []Attribute{AttributePlan},
		RetireBy:   "2027-03-31",
	},
	{
		Key:         RealtimePreview,
		Label:       "Realtime preview",
		Description: "Release the realtime preview (retained history and what builds on it, tickets, access controls, occupancy, usage, endpoint slugs and channel rules, the v2 protocol and SSE) to accounts. Each feature also needs its daemon flag, and the v2 protocol, tickets, access controls and occupancy also need realtime_resume, realtime_tickets, realtime_access and realtime_occupancy. Decided by account only: plan rules never match. Unless every account is included, the served OpenAPI document leaves the preview out.",
		ADR:         "ADR-20261019102657",
		Consumers:   []string{"apid"},
		LegacyEnv:   []string{"FAAS_REALTIME_PREVIEW_ACCOUNTS"},
	},
	{
		Key:        RouteResourcePeaks,
		Capability: "route-resource-peaks",
		Label:      "Route resource peaks",
		Description: "Keep each app instance's per-minute memory and CPU and the routes it served in the same minutes, and serve which routes " +
			"the app's memory and CPU peaks come from. Off, gateways count nothing, apid drops the minutes compute nodes send and the read route refuses.",
		ADR:        "ADR-20261121170000",
		Consumers:  []string{"apid", "gatewayd-internal"},
		Attributes: []Attribute{AttributePlan},
		RetireBy:   "2027-06-30",
	},
	{
		Key:   CrossAppBindings,
		Label: "Cross-app bindings",
		Description: "Let queue send, realtime publish and delayed-task routes accept gregale:bindings workload-identity tokens, authorized by " +
			"the calling app's gregale.yaml `uses:` grants, so apps need no API key to call Gregale on themselves or sibling apps. Decided " +
			"for the target app's resource account. Off, a binding token is refused and API keys are unaffected.",
		ADR:        "ADR-20261122191423",
		Consumers:  []string{"apid"},
		Attributes: []Attribute{AttributePlan, AttributeOrg},
		RetireBy:   "2027-06-30",
	},
	{
		Key:        MCPGatewayAuth,
		Label:      "MCP gateway auth modes",
		Capability: "mcp-gateway-auth",
		Description: "Let hosted MCP servers authorize callers with consumer keys (api-key) or a Gregale Auth app (oauth-proxy), " +
			"limit tool calls per caller, and give consumer keys mcp: scopes. Turn on only after the consumer-key scope contract migration and the gateway release. " +
			"Off, apid refuses those policies and scopes; gateways enforce only policies already stored.",
		ADR:        "ADR-20261122194324",
		Consumers:  []string{"apid"},
		Attributes: []Attribute{AttributePlan},
		RetireBy:   "2027-06-30",
	},
	{
		Key:        MCPToolInsights,
		Label:      "MCP tool insights",
		Capability: "mcp-tool-insights",
		Description: "Serve each hosted MCP tool's estimated compute cost and argument mismatches beside its calls, errors and latency. " +
			"Off, the reads leave those fields out.",
		ADR:        "ADR-20261122194324",
		Consumers:  []string{"apid"},
		Attributes: []Attribute{AttributePlan},
		RetireBy:   "2027-06-30",
	},
	{
		Key:   MCPConsumerCredentials,
		Label: "MCP consumer credentials",
		Description: "Let a seller declare the upstream credentials each API consumer supplies (their own GitHub or provider key), " +
			"sealed per consumer and delivered per call. Off, apid refuses new declarations; gateways keep enforcing stored ones.",
		ADR:        "ADR-20261206150000",
		Consumers:  []string{"apid"},
		Attributes: []Attribute{AttributePlan},
		RetireBy:   "2027-06-30",
	},
	{
		Key:   AgentPlanPurchase,
		Label: "Agent plan purchase",
		Description: "Let a person allow one agent to upgrade the account's plan up to a ceiling, and let agents ask to upgrade it. " +
			"Off, the plan mandate and agent upgrade routes answer 404; stored mandates stay but let nothing through.",
		ADR:        "ADR-20261225143614",
		Consumers:  []string{"apid"},
		Attributes: []Attribute{AttributePlan},
		RetireBy:   "2027-06-30",
	},
	{
		Key:   MCPServerStatus,
		Label: "MCP server status",
		Description: "Show a sold MCP server's availability, error rate and latency from its consumers' real calls to the seller, " +
			"and on its listing once the seller opts in. Off, the status reads are refused; apid keeps recording calls.",
		ADR:        "ADR-20261209184217",
		Consumers:  []string{"apid"},
		Attributes: []Attribute{AttributePlan},
		RetireBy:   "2027-06-30",
	},
	{
		Key:   APIConsumerTeams,
		Label: "API consumer teams",
		Description: "Let a seller give a consumer plan more than one seat, so one subscription has an owner, admins and members " +
			"who share its usage pool. Off, apid refuses new seats above 1 and new invites; existing teams keep working.",
		ADR:        "ADR-20261209184216",
		Consumers:  []string{"apid"},
		Attributes: []Attribute{AttributePlan},
		RetireBy:   "2027-06-30",
	},
	{
		Key:   PublicSourceDeploys,
		Label: "Public repository deploys",
		Description: "Let source-ref deploys and project scans read a public GitHub repository that no installation of the account sees, " +
			"through githubd's public-read path, pinned to one commit and with no push-to-deploy binding. Decided by account and plan. " +
			"Off, apid answers such a repository with the installation refusal it always gave.",
		ADR:        "ADR-20261126164847",
		Consumers:  []string{"apid"},
		Attributes: []Attribute{AttributePlan},
		RetireBy:   "2027-06-30",
	},
	{
		Key:   FirstGitFrameworks,
		Label: "First Git deploy frameworks",
		Description: "Let first Git deploy (start, resume and promote from a GitHub repository or pull request) plan every HTTP server " +
			"framework whose start command is inferred: FastAPI, Django, Flask, Express, Hono, Fastify, NestJS, Node and Go. " +
			"Off, it plans FastAPI workloads only, as before.",
		ADR:        "ADR-20261218222848",
		Consumers:  []string{"apid"},
		Attributes: []Attribute{AttributePlan},
		RetireBy:   "2027-06-30",
	},
	{
		Key:   OneClickStarters,
		Label: "One-click starters",
		Description: "Mark the catalog starters that need no setup in GET /v1/templates and serve their archive at " +
			"GET /v1/templates/{name}/archive, so the console's new-app wizard deploys one when the app is created. " +
			"Decided by account and plan. Off, the catalog has no deploy hints and every starter keeps the CLI step.",
		ADR:        "ADR-20261206162856",
		Consumers:  []string{"apid"},
		Attributes: []Attribute{AttributePlan},
		RetireBy:   "2027-06-30",
	},
	{
		Key:   LocalImageDeploys,
		Label: "Local image deploys",
		Description: "Accept resumable uploads with source_format oci_image_archive (`gregale deploy --local-image` and --image-archive), " +
			"which builderd places without a builder VM. Turn it on only once every builderd runs a release that knows uploaded images: " +
			"an older builderd would treat the archive as source. Decided by account and plan. Off, apid refuses the upload before any bytes move.",
		ADR:        "ADR-20261127120000",
		Consumers:  []string{"apid"},
		Attributes: []Attribute{AttributePlan},
		RetireBy:   "2027-06-30",
	},
	{
		Key:   TrafficRevocationFence,
		Label: "Traffic revocation fence",
		Description: "Kill switch for the ADR-570 security revocation fence. On (the default), gateways verify the account, app and deployment " +
			"security generations before serving and cancel exchanges when one is revoked. Turned off for an account or platform-wide, " +
			"gatewayd-internal serves that account's requests without the fence and marks their answers so the public edge passes them " +
			"unverified: suspension, deletion and deployment quarantine then stop cutting in-flight traffic for those accounts. " +
			"Disable the flag to turn the fence off platform-wide; a value-false account rule turns it off for that account.",
		ADR:       "ADR-570",
		Consumers: []string{"gatewayd-internal"},
		Default:   Definition{Enabled: true, Default: true},
	},
	{
		Key:        OrgResourceMoves,
		Capability: "org-resource-moves",
		Label:      "Organization moves",
		Description: "Release moving a project, or an app that is not in a project, into another organization with its apps. " +
			"Decided by the target organization. Off, the move route answers 404.",
		ADR:          "ADR-20261129140000",
		Consumers:    []string{"apid"},
		Attributes:   []Attribute{AttributeOrg, AttributePlan},
		HealthRoutes: []string{"POST /v1/orgs/{slug}/moves"},
	},
	{
		Key:        ProtectedEnvironmentApprovals,
		Capability: "protected-environment-approvals",
		Label:      "Protected environment approvals",
		Description: "A protected project environment, production included, holds a developer's or API key's deploy as a release staged " +
			"without traffic until an owner or admin approves it; owners and admins deploy there directly. Decided per organization. " +
			"Off, a protected environment other than production refuses direct releases instead, and held changes stay as they are.",
		ADR:          "ADR-20261205155648",
		Consumers:    []string{"apid"},
		Attributes:   []Attribute{AttributeOrg},
		HealthRoutes: []string{"POST /v1/projects/{slug}/environments/{environment}/changes/{id}/approve"},
	},
	{
		Key:   OrgMultipleOwners,
		Label: "Several organization owners",
		Description: "Let an organization's owner make another member an owner from a signed-in browser (POST /v1/orgs/{slug}/owners, " +
			"gregale org owner grant). Owners are equal; the last one cannot step down, leave or be removed. Decided per organization. " +
			"Off, the route answers 404 and organizations keep one owner; owners added while it was on stay owners.",
		ADR:        "ADR-20261201201442",
		Consumers:  []string{"apid"},
		Attributes: []Attribute{AttributeOrg},
		RetireBy:   "2027-06-30",
	},
	{
		Key:        ProductControl,
		Capability: "product-control",
		Label:      "Product Control",
		Description: "Release Product Control (the owner console and API, the customer portal, product starts, its emails, trial and overdue " +
			"handling, and its billing runs and invoices) to the accounts that own the apps. Decided by the app owner's account only, " +
			"because its workers know nothing else, so plan and org rules are refused. While it reaches no account its routes answer 404 " +
			"before authentication and its workers pause; turned off for one account, that account's apps keep their Product Control " +
			"data but its routes answer 404, its starts and emails stop and its billing-run items are held.",
		ADR:       "ADR-20261215133653",
		Consumers: []string{"apid"},
		LegacyEnv: []string{"FAAS_PRODUCT_CONTROL_ENABLED"},
	},
}

// Catalog returns every declared platform flag in a stable order: the
// hand-written flags, then one generated flag per product capability that no
// hand-written flag claims.
func Catalog() []Spec {
	all := append(slices.Clip(catalog), generatedSpecs()...)
	out := make([]Spec, len(all))
	for i, spec := range all {
		spec.Consumers = slices.Clone(spec.Consumers)
		spec.Attributes = slices.Clone(spec.Attributes)
		spec.LegacyEnv = slices.Clone(spec.LegacyEnv)
		spec.HealthRoutes = slices.Clone(spec.HealthRoutes)
		spec.Default = NormalizeDefinition(spec.Default)
		if spec.Parent == "" && spec.Capability != "" {
			spec.Parent = capabilityParents()[spec.Capability]
		}
		out[i] = spec
	}
	return out
}

// Lookup finds a flag by key.
func Lookup(key string) (Spec, bool) {
	for _, spec := range Catalog() {
		if spec.Key == key {
			return spec, true
		}
	}
	return Spec{}, false
}

// FlagForCapability returns the hand-written flag that releases a
// pkg/productcap capability, if one does. CapabilityFlag also covers the
// generated flags.
func FlagForCapability(capability string) (string, bool) {
	for _, spec := range catalog {
		if capability != "" && spec.Capability == capability {
			return spec.Key, true
		}
	}
	return "", false
}

// CapabilityFlag returns the flag that gates a pkg/productcap capability:
// its hand-written flag if one claims it, else its generated flag.
func CapabilityFlag(capability string) (string, bool) {
	if key, ok := FlagForCapability(capability); ok {
		return key, true
	}
	for _, spec := range generatedSpecs() {
		if spec.Capability == capability {
			return spec.Key, true
		}
	}
	return "", false
}

// RetireByTime is RetireBy as the start of that day in UTC.
func (s Spec) RetireByTime() (time.Time, bool) {
	if s.RetireBy == "" {
		return time.Time{}, false
	}
	at, err := time.Parse(time.DateOnly, s.RetireBy)
	return at, err == nil
}

// Supports reports whether every consumer of the flag can supply attr.
func (s Spec) Supports(attr Attribute) bool { return slices.Contains(s.Attributes, attr) }

// ValidateTargeting refuses rules that constrain an attribute some consumer
// of the flag cannot supply: such a rule would match nobody wherever that
// consumer decides, without telling the operator.
func ValidateTargeting(spec Spec, def Definition) error {
	for _, rule := range def.Rules {
		if len(rule.Plans) > 0 && !spec.Supports(AttributePlan) {
			return fmt.Errorf("rule %q targets plans, but %s is decided where the plan is unknown (%s)", rule.ID, spec.Key, strings.Join(spec.Consumers, ", "))
		}
		if len(rule.Orgs) > 0 && !spec.Supports(AttributeOrg) {
			return fmt.Errorf("rule %q targets organizations, but %s is decided where the organization is unknown (%s)", rule.ID, spec.Key, strings.Join(spec.Consumers, ", "))
		}
	}
	if def.SelfServe != nil {
		return validateSelfServe(spec, *def.SelfServe)
	}
	return nil
}

// validateSelfServe keeps a self-serve preview from implying an entitlement:
// a flag that releases a paid capability may only be offered to plans that
// include it, which needs the plan where the flag is decided.
func validateSelfServe(spec Spec, selfServe SelfServe) error {
	if len(selfServe.Plans) > 0 && !spec.Supports(AttributePlan) {
		return fmt.Errorf("self_serve limits plans, but %s is decided where the plan is unknown (%s)", spec.Key, strings.Join(spec.Consumers, ", "))
	}
	if spec.Capability == "" || !selfServe.Enabled {
		return nil
	}
	if len(selfServe.Plans) == 0 {
		return fmt.Errorf("self_serve for %s must list the plans entitled to %s", spec.Key, spec.Capability)
	}
	for _, plan := range selfServe.Plans {
		if entitled, err := api.CapabilityEntitled(spec.Capability, api.Plan(plan)); err != nil || !entitled {
			return fmt.Errorf("self_serve for %s offers the %s plan, which is not entitled to %s", spec.Key, plan, spec.Capability)
		}
	}
	return nil
}

// ConfigKey is the runtime-configuration key that stores a flag.
func ConfigKey(flagKey string) string { return configKeyPrefix + flagKey }

// FlagKeyFromConfigKey reverses ConfigKey.
func FlagKeyFromConfigKey(configKey string) (string, bool) {
	key, ok := strings.CutPrefix(configKey, configKeyPrefix)
	return key, ok && key != ""
}

// IsConfigKey reports whether a runtime-configuration key belongs to platform
// flags (a flag row, an opt-in row or the groups row).
func IsConfigKey(configKey string) bool {
	if configKey == GroupsConfigKey {
		return true
	}
	if _, ok := FlagKeyFromOptInsConfigKey(configKey); ok {
		return true
	}
	_, ok := FlagKeyFromConfigKey(configKey)
	return ok
}

func boolValue(v bool) *bool { return &v }
