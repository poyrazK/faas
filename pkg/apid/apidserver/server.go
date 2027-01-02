package apidserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/onebox-faas/faas/pkg/apid/agentguard"
	"io/fs"
	"os"

	"github.com/onebox-faas/faas/pkg/apid/issuebrowser"
	"github.com/onebox-faas/faas/pkg/apid/issueslack"

	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/apid/analyticsarchive"
	"github.com/onebox-faas/faas/pkg/apid/customeremail"
	"github.com/onebox-faas/faas/pkg/apid/devloop"
	"github.com/onebox-faas/faas/pkg/apid/envvars"
	"github.com/onebox-faas/faas/pkg/apid/imageupload"
	"github.com/onebox-faas/faas/pkg/apid/registrycreds"
	"github.com/onebox-faas/faas/pkg/apid/releasenotes"

	"github.com/onebox-faas/faas/pkg/agentsessions"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid"
	"github.com/onebox-faas/faas/pkg/apid/agentconnections"
	"github.com/onebox-faas/faas/pkg/apid/agentinspect"
	"github.com/onebox-faas/faas/pkg/apid/agentundo"
	"github.com/onebox-faas/faas/pkg/apid/aiconsole"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/appevents"
	"github.com/onebox-faas/faas/pkg/apid/appvolumes"
	"github.com/onebox-faas/faas/pkg/apid/attention"
	"github.com/onebox-faas/faas/pkg/apid/authcustomers"
	"github.com/onebox-faas/faas/pkg/apid/billingruns"
	"github.com/onebox-faas/faas/pkg/apid/billingsync"
	"github.com/onebox-faas/faas/pkg/apid/capgate"
	"github.com/onebox-faas/faas/pkg/apid/ciapi"
	"github.com/onebox-faas/faas/pkg/apid/claim"
	"github.com/onebox-faas/faas/pkg/apid/consumerbilling"
	"github.com/onebox-faas/faas/pkg/apid/consumercontrols"
	"github.com/onebox-faas/faas/pkg/apid/consumercredits"
	"github.com/onebox-faas/faas/pkg/apid/consumercreds"
	"github.com/onebox-faas/faas/pkg/apid/consumersignup"
	"github.com/onebox-faas/faas/pkg/apid/consumerteam"
	"github.com/onebox-faas/faas/pkg/apid/creditdiscount"
	"github.com/onebox-faas/faas/pkg/apid/customererrors"
	"github.com/onebox-faas/faas/pkg/apid/customers"
	"github.com/onebox-faas/faas/pkg/apid/dataapievents"
	pipelineapi "github.com/onebox-faas/faas/pkg/apid/datapipelines"
	repairapi "github.com/onebox-faas/faas/pkg/apid/datarepair"
	"github.com/onebox-faas/faas/pkg/apid/docsassets"
	"github.com/onebox-faas/faas/pkg/apid/docsfeedback"
	"github.com/onebox-faas/faas/pkg/apid/domainverify"
	"github.com/onebox-faas/faas/pkg/apid/durable"
	"github.com/onebox-faas/faas/pkg/apid/edgerules"
	hostingapi "github.com/onebox-faas/faas/pkg/apid/hosting"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/jobvolumes"
	"github.com/onebox-faas/faas/pkg/apid/mailoutbox"
	"github.com/onebox-faas/faas/pkg/apid/managedpg"
	"github.com/onebox-faas/faas/pkg/apid/mcpcontract"
	"github.com/onebox-faas/faas/pkg/apid/mcplisting"
	"github.com/onebox-faas/faas/pkg/apid/outreach"
	"github.com/onebox-faas/faas/pkg/apid/receivers"
	"github.com/onebox-faas/faas/pkg/apid/sales"
	"github.com/onebox-faas/faas/pkg/apid/staticegress"
	"github.com/onebox-faas/faas/pkg/apid/support"
	"github.com/onebox-faas/faas/pkg/apid/supportaccess"
	"github.com/onebox-faas/faas/pkg/capgrant"

	"github.com/onebox-faas/faas/pkg/apid/storedworkflowconsole"

	agentcontextsapi "github.com/onebox-faas/faas/pkg/apid/agentcontexts"
	"github.com/onebox-faas/faas/pkg/apid/agentoffers"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/apid/agenttelemetry"
	"github.com/onebox-faas/faas/pkg/apid/agenttraces"
	"github.com/onebox-faas/faas/pkg/apid/dashboards"
	"github.com/onebox-faas/faas/pkg/apid/dataapimcp"
	"github.com/onebox-faas/faas/pkg/apid/gregalemodels"
	"github.com/onebox-faas/faas/pkg/apid/incidents"
	"github.com/onebox-faas/faas/pkg/apid/issuetrackers"
	"github.com/onebox-faas/faas/pkg/apid/livequeries"
	"github.com/onebox-faas/faas/pkg/apid/logerasure"
	"github.com/onebox-faas/faas/pkg/apid/logsearch"
	"github.com/onebox-faas/faas/pkg/apid/managedrealtime"
	"github.com/onebox-faas/faas/pkg/apid/market"
	"github.com/onebox-faas/faas/pkg/apid/mcpadmission"
	"github.com/onebox-faas/faas/pkg/apid/mcpcatalog"
	"github.com/onebox-faas/faas/pkg/apid/mcpreadiness"
	"github.com/onebox-faas/faas/pkg/apid/object"
	"github.com/onebox-faas/faas/pkg/apid/operation"
	"github.com/onebox-faas/faas/pkg/apid/operatorobs"
	"github.com/onebox-faas/faas/pkg/apid/organic"
	"github.com/onebox-faas/faas/pkg/apid/outboundai"
	"github.com/onebox-faas/faas/pkg/apid/platformflagadmin"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/apid/postgresexport"
	"github.com/onebox-faas/faas/pkg/apid/previews"
	"github.com/onebox-faas/faas/pkg/apid/product"
	"github.com/onebox-faas/faas/pkg/apid/profilecapture"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/apid/promotion"
	"github.com/onebox-faas/faas/pkg/apid/queueleases"
	"github.com/onebox-faas/faas/pkg/apid/releaseevents"
	"github.com/onebox-faas/faas/pkg/apid/routejobs"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/apid/servicemap"
	"github.com/onebox-faas/faas/pkg/apid/statementinvoices"
	"github.com/onebox-faas/faas/pkg/apid/tenantconnections"
	"github.com/onebox-faas/faas/pkg/apid/tenantplans"
	"github.com/onebox-faas/faas/pkg/apid/toolregistry"
	"github.com/onebox-faas/faas/pkg/apid/webagents"
	"github.com/onebox-faas/faas/pkg/apid/webproxy"
	"github.com/onebox-faas/faas/pkg/auth"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/bindinghash"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/devbridge"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/gitlabsource"
	"github.com/onebox-faas/faas/pkg/hosting"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/issuetracker"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/managedpostgres/copycontents"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/oidc"
	"github.com/onebox-faas/faas/pkg/openapidiff"
	"github.com/onebox-faas/faas/pkg/outbound"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/preflight"
	"github.com/onebox-faas/faas/pkg/profiling"
	"github.com/onebox-faas/faas/pkg/promotionrollout"
	"github.com/onebox-faas/faas/pkg/promql"
	"github.com/onebox-faas/faas/pkg/ratelimit/peraccount"
	"github.com/onebox-faas/faas/pkg/realtime"
	"github.com/onebox-faas/faas/pkg/reconcile"
	objruntime "github.com/onebox-faas/faas/pkg/rehearsalobj/runtime"
	pgruntime "github.com/onebox-faas/faas/pkg/rehearsalpg/runtime"
	"github.com/onebox-faas/faas/pkg/releasemetrics"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/state"
	budgetstore "github.com/onebox-faas/faas/pkg/state/dataapibudget"
	usagestore "github.com/onebox-faas/faas/pkg/state/dataapiusage"
	artifactstorage "github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/tenantoauth"
	"github.com/onebox-faas/faas/pkg/webbotauth"
	"github.com/onebox-faas/faas/pkg/wire"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
)

// server is apid's HTTP service: the public REST API and the only writer to
// customer-intent tables (spec §4.2, §Component ownership). It validates plan
// quotas before any work, authenticates every request by API-key hash, and
// publishes row changes via pg_notify (spec §Component ownership).
//
// M5+: handlers are grouped by resource in handlers.go (apps, deployments,
// crons, domains, keys, instances, usage); this file owns the middleware
// (auth, idempotent), the route table, and small request/response helpers.
// M7.5: githubd is the GitHub App integration handle — see ADR-012. Slice 1
// wires a stub that returns 503 for every RPC; slices 7-8 replace with a
// live socket-dialed client.
type server struct {
	releasePerformanceCaptureEnabled func() bool
	// envExec opens non-production values for `gregale env exec`; nil keeps
	// it off (env_exec.go, ADR-20261128195037 §3).
	envExec envvars.Opener
	// registryChecker resolves a project deploy's registry images through
	// secretd (ADR-20261205140000); nil skips the check.
	registryChecker registrycreds.Checker
	// sandboxGroupSealer has secretd seal secret group values for sandbox
	// sessions (ADR-20261208174206 §4); nil refuses group credentials. Set
	// once at startup, after the sandbox handler is built.
	sandboxGroupSealer atomic.Pointer[sandboxes.GroupCredentialSealer]
	// a2aCredentialOpener has secretd open the secret group values
	// organizations send to outside A2A agents (ADR-20261218143724
	// amendment 14); nil until the a2a-credentials leaf is configured.
	a2aCredentialOpener atomic.Pointer[agents.A2ACredentialOpener]
	// agentTelemetry sends finished agent runs to accounts' OpenTelemetry
	// endpoints (ADR-20261222121500 amendment 4).
	agentTelemetry *agenttelemetry.Handler
	// agentTraces holds traces of agents that run outside Gregale
	// (ADR-20261228150000).
	agentTraces *agenttraces.Handler
	// webAgents creates agents for websites and keeps their live settings
	// (ADR-20261223163000 decisions 14 and 15). Nil without Postgres.
	webAgents *webagents.Handler
	// sandboxRegistrySealer has secretd seal a project's registry
	// credentials for Docker sessions (ADR-20261207161113 §12), over the
	// same connection; nil refuses them.
	sandboxRegistrySealer atomic.Pointer[sandboxes.RegistryCredentialSealer]
	// sandboxStorageBilling closes months of paused sandbox storage when
	// FAAS_SANDBOX_STORAGE_BILLING=record (ADR-20261122132055 §8
	// amendment 2); nil while off.
	sandboxStorageBilling *sandboxes.StorageBilling
	// sandboxDedicatedEgressBilling closes months of dedicated sandbox
	// egress addresses (ADR-20261220090000 §6) when the option is on.
	sandboxDedicatedEgressBilling *sandboxes.DedicatedEgressBilling
	apiSandboxProbeClient         *http.Client
	apiSandboxReceiverClient      *http.Client
	privateTools                  *toolregistry.PrivateExecutor
	privateToolsOnce              sync.Once
	// environmentBranchDataWake wakes the branch data reconciler when a
	// branch is created with pending data (environment_branch_data.go).
	environmentBranchDataWake     chan struct{}
	environmentBranchDataWakeOnce sync.Once
	sales                         sales.Service
	customerSupport               *support.Service
	// customerErrors records API problems returned to customers
	// (ADR-20261112170000); nil without PostgreSQL.
	customerErrors *customererrors.Recorder
	// customerErrorSink receives each recorded event; it is
	// customerErrors.Record in production and a capture in tests.
	customerErrorSink func(customererrors.Event)
	// attention evaluates customer attention signals (ADR-20261113123000);
	// nil without PostgreSQL. supportSignals holds their metrics.
	attention      *attention.Evaluator
	supportSignals supportSignalsHolder

	domainChecks domainverify.Checker
	// requestIDLookups resolves request IDs kept on compute nodes
	// (ADR-20261101085552); nil in tests that do not wire it.
	requestIDLookups        *receivers.RequestIDLookupHub
	dataRepair              repairapi.Managed
	rehearsalNetworkEnabled bool
	// environmentBranchContainmentEnabled admits contained environment
	// branches (ADR-20261031193635 slice 6a).
	environmentBranchContainmentEnabled bool
	// environmentBranchContainedObjectsEnabled admits contained branches of
	// environments with object storage through the bridge object relay
	// (ADR-20261031193635 slice 6c).
	environmentBranchContainedObjectsEnabled bool
	rehearsalSimulationEnabled               bool
	rehearsalWorkersEnabled                  bool
	rehearsalWorkerFaultsEnabled             bool
	rehearsalPostgresFaultsEnabled           bool
	rehearsalColdStartEnabled                bool
	rehearsalSuspendResumeEnabled            bool
	rehearsalRunningSuspendEnabled           bool
	rehearsalCommandsEnabled                 bool
	rehearsalObjectsEnabled                  bool
	rehearsalObjects                         *objruntime.Service
	rehearsalPostgresEnabled                 bool
	rehearsalPostgres                        *pgruntime.Service
	ciConfig                                 ci.Config
	ciBlobs                                  *ci.ManagedBlobs
	ciRuntimeOrigin                          string
	ciHealthMetrics                          *ci.HealthMetrics
	hostingConfig                            *hosting.Config
	hostingMetrics                           *hostingapi.Metrics
	hosting                                  hostingapi.Service
	issueSlackResponses                      *issueslack.Client
	issueSlackOAuthConfig                    issueslack.OAuthConfig
	issueSlackOAuthClient                    *issueslack.Client
	linearOAuthConfig                        issuetracker.LinearOAuthConfig
	linearOAuthProvider                      issuetracker.LinearOAuthProvider
	nativeLinearVerifier                     issuetrackers.LinearConnectionVerifier
	nativeTrackerProvider                    issuetracker.StatusProvider
	nativeTicketProvider                     issuetracker.Provider
	dataPipelines                            *pipelineapi.Handler
	environmentGitOpsAcceptanceEnforcement   atomic.Bool
	profileBackend                           profiling.Backend
	profileQuerySlots                        chan struct{}
	guestTracingEnabled                      bool            // ADR-958 broker on (FAAS_GUEST_TRACING_ENABLED=1)
	durable                                  durable.Service // ADR-977; Host wired in newServer
	object                                   object.Service  // ADR-977; Host wired in newServer
	devBridgeEnabled                         bool
	changeTimelineEnabled                    bool // ADR-751 (FAAS_CHANGE_TIMELINE_ENABLED=1)
	anomalyAlertsEnabled                     bool // ADR-744 (FAAS_ANOMALY_ALERTS_ENABLED=1)
	customMetricHistoryEnabled               bool // ADR-745 (FAAS_CUSTOM_METRIC_HISTORY_ENABLED=1)
	datadogIntegrationEnabled                bool // ADR-752 (FAAS_DATADOG_INTEGRATION_ENABLED=1)
	devBridgeURL                             string
	devBridgeObserver                        *devbridge.Observer
	operation                                operation.Service // ADR-977; Host wired in newServer
	productControl                           product.Service
	// productControlLegacy is the retired startup switch, seeded as the
	// product_control flag's boot fallback (ADR-20261215133653).
	productControlLegacy bool
	appEvents            appevents.Service     // ADR-977; Host wired in newServer
	eventPublishLimiter  events.PublishLimiter // ADR-20261026140000
	serviceMap           servicemap.Service    // ADR-1131; Host wired in newServer
	logSearch            logsearch.Service     // ADR-20261018083536; Host wired in newServer
	logReads             *logsearch.ReadLimiter
	dashboards           dashboards.Service // ADR-20261022173833; Host wired in newServer
	incidents            incidents.Service  // ADR-20261022193512; Host wired in newServer
	// configGuardTelemetry overrides the store's request telemetry for
	// config guards (ADR-1451); nil reads it from the store.
	configGuardTelemetry state.ConfigGuardTelemetryStore
	configGuardSweepMu   sync.Mutex
	configGuardCursor    state.ConfigGuardCursor
	// postReleaseTelemetry overrides the store's request telemetry for the
	// post-release watch (ADR-1445); nil reads it from the store.
	postReleaseTelemetry   rollbackOn5xxTelemetry
	postReleaseScanMu      sync.Mutex
	postReleaseCursor      state.ReleaseScanCursor
	scheduledReleaseMu     sync.Mutex
	scheduledReleaseCursor state.ReleaseScanCursor
	gregaleModels          gregalemodels.Service    // Host wired in newServer
	compareCommits         releasenotes.CompareFunc // nil asks GitHub; tests set it
	outboundAI             outboundai.Service       // ADR-977; Host wired in newServer
	profileCaptures        profilecapture.Service   // ADR-1155; Host wired in newServer
	// releaseGateEvidence overrides the store's release gate evidence
	// reader for the post-release watch (ADR-20261019071734; tests).
	releaseGateEvidence   state.ReleaseGateEvidenceStore
	flagsWorkloadVerifier *workloadidentity.Verifier
	// issueBrowserLimit rate-limits POST /v1/issue-events/browser per key.
	issueBrowserLimit issuebrowser.Limiter

	// analyticsIngestLimit rate-limits POST /v1/events per ingest key.
	analyticsIngestLimit analyticsIngestLimiter
	statementInvoices    statementinvoices.Service // ADR-1502; Host wired in newServer
	billingRuns          billingruns.Service       // ADR-1503; Host wired in newServer
	billingSync          billingsync.Service       // ADR-20261029094512; Host wired in newServer
	consumerBilling      consumerbilling.Service   // ADR-1506; Host wired in newServer
	consumerCredits      consumercredits.Service   // ADR-1306; Host wired in newServer
	consumerControls     consumercontrols.Service  // ADR-1314, ADR-1315; Host wired in newServer
	consumerSignup       consumersignup.Service    // ADR-20261021143000; Host wired in newServer
	consumerCreds        consumercreds.Service     // ADR-20261206150000; Host wired in newServer
	consumerTeam         consumerteam.Service      // ADR-20261209184216; Host wired in newServer
	tenantPlans          tenantplans.Service       // ADR-1307; Host wired in newServer
	agentOffers          agentoffers.Service       // ADR-20261222164500 slice 2; Host wired in newServer
	customers            customers.Service         // ADR-20261209093623; Host wired in newServer
	outreach             outreach.Service          // ADR-20261224150000; Host wired in newServer
	authCustomers        authcustomers.Service     // ADR-20261209093623 slice 2; Host wired in newServer
	// platformFlagBootstrap holds the boot-time fallbacks for platform flags
	// (ADR-1700): customer Flags and the AI gateway gate and rollout.
	platformFlagBootstrap map[string]platformflags.Definition
	// capGate releases every route by its capability's platform flag
	// (ADR-20261023115741). Nil (unit tests) releases every route.
	capGate           *capgate.Gate
	platformFlagAdmin platformflagadmin.Service // ADR-1700; Host wired in newServer
	previews          previews.Service          // ADR 20261021080640; Host wired in newServer
	// workloadVerifier is the cluster workload trust (ADR-1141); nil when unset.
	workloadVerifier *workloadidentity.Verifier
	// totp limits TOTP guesses per account (totp_guard.go).
	totp            *totpGuard
	objectStorage   *objectstorage.Registry
	managedPostgres *managedpostgres.Service
	// managedPostgresAwakeClaimer claims awake notices mailed through the
	// platform mailer (account_digest_mail.go); nil without managed Postgres.
	managedPostgresAwakeClaimer managedpostgres.AwakeNoticeMailClaimer
	// managedPostgresNoticeLinker links cap, restore slot and plan excess
	// notices mailed through the platform mailer
	// (managed_postgres_notice_mail.go); nil without managed Postgres.
	managedPostgresNoticeLinker managedpostgres.NoticeMailLinker
	postgresExports             *postgresexport.Service
	postgresBackupSchedules     *postgresexport.BackupSchedules
	postgresBackupVerifications *postgresexport.BackupVerifications
	postgresRehearsals          *managedpg.MigrationRehearsalStore
	retainedPostgresWriter      promotion.RetainedPostgresWriterReader
	postgresRehearsalRollout    managedpg.Rollout

	// managedPostgresUncapped holds the production release to accounts a
	// flag rule names while the compute or storage cap is not on
	// (ADR-20261031091607).
	managedPostgresUncapped bool

	// postgresUpgrades is who sees in-place major upgrades
	// (FAAS_MANAGED_POSTGRES_UPGRADE_ACCOUNTS); nobody until configured.
	postgresUpgrades managedpg.Rollout
	// postgresStorage is who sees storage growth
	// (FAAS_MANAGED_POSTGRES_STORAGE_RESIZE_ACCOUNTS).
	postgresStorage managedpg.Rollout
	liveQueries     *livequeries.Service // ADR-20261016151947 live queries per managed database
	// dataAPIUsage stores ADR-20261019102108 Data API usage; nil without Postgres.
	dataAPIUsage  *usagestore.Store
	dataAPIBudget *budgetstore.Store
	// dataAPIMCPKeys holds ADR-20261129150000 sealed MCP data tool keys;
	// dataAPIMCPClient, when set, replaces the outbound client (tests).
	// dataAPIMCPEnvironmentKeys is the view of one stage environment's keys
	// (ADR-590 amendment 2026-12-18).
	dataAPIMCPKeys            dataapimcp.KeyStore
	dataAPIMCPEnvironmentKeys func(environmentID string) dataapimcp.KeyStore
	dataAPIMCPClient          *http.Client
	// candidatePostgresVerifier checks one enforced candidate's sealed
	// PostgreSQL credential (ADR-20261019072523); nil uses the host identities.
	candidatePostgresVerifier func(context.Context, state.EnvironmentQualificationPostgresCheck) error
	// candidateObjectStorageVerifier checks one candidate's sealed S3 delivery
	// (ADR-20261019121546); nil uses the host identities and bucket canary.
	candidateObjectStorageVerifier func(context.Context, state.EnvironmentQualificationObjectStorageCheck) error
	// liveRollout is who sees live queries (FAAS_LIVE_QUERIES_ACCOUNTS);
	// nobody until configured.
	liveRollout livequeries.Rollout
	// agentAPI serves the agent routes; nil until configureAgents runs.
	agentAPI       *agents.Handler
	agentSessions  *agentsessions.Store
	agentJobGrants hostedJobGrants
	hostedMCP      *toolregistry.HostedMCP
	// agentContexts serves agent context packages (ADR-20261218233807).
	agentContexts *agentcontextsapi.Handler
	// tenantConnections is nil without a database. While
	// FAAS_OUTBOUND_AGENT_CONNECTIONS is off (agentAPI.ConnectionsEnabled) it
	// only lists, reads and revokes.
	tenantConnections *tenantconnections.Handler
	// market serves the service marketplace (ADR-20261224104108); nil
	// without a database.
	market *market.Handler
	// sandboxAPI serves the sandbox session routes; nil until
	// configureSandboxes runs.
	sandboxAPI *sandboxes.Handler
	// browserSigner publishes the key that signs browser sessions' requests
	// (ADR-20261226130000); nil without a key.
	browserSigner *webbotauth.Signer
	// sandboxKeys closes the sessions of dead or over-budget keys and
	// charges agent budgets (ADR-20261209153953); nil without a sandbox store.
	sandboxKeys sandboxKeyGuardStore
	// sandboxBilling reads sandbox running-time billing for usage pages and
	// records billing notices (ADR-20261214155209 amendment 1); nil without
	// a sandbox store.
	sandboxBilling sandboxBillingStore
	// sandboxNoticeAt is when the sandbox billing notice pass last ran.
	sandboxNoticeAt atomic.Int64
	// agentGuard holds agent connections' runaway guardrails
	// (ADR-20261213183141); nil when the store keeps none.
	agentGuard *agentguard.Guard
	// realtimeRollout is who sees the realtime preview until an operator
	// writes the realtime_preview platform flag (ADR-20261019102657).
	realtimeRollout               managedrealtime.PreviewGate
	clonePostgresContentsReadPool *copycontents.ReadPool
	cloneWorkerAdmission          func(context.Context) error
	// cloneDataPointSettle is how old a clone's data point must be before its
	// managed databases are restored (ADR-20261024224230).
	cloneDataPointSettle time.Duration
	// cloneTargetVersioning turns versioning on for a clone's target bucket
	// and reports whether it is on; nil is ensureCloneTargetVersioning.
	// Tests replace it to skip the bucket versioning job.
	cloneTargetVersioning func(context.Context, state.ObjectBucket) (bool, error)
	// cloneObjectCapacity checks a clone's exact copy totals against the
	// account's storage limits; nil is the usage-snapshot check. Tests
	// replace it where the fixture keeps no object usage.
	cloneObjectCapacity func(ctx context.Context, acct state.Account, bytes, keys int64) error
	// Installed only by private wiring for an independently qualified owner.
	cloneWorkloadRetirementDriver cloneCheckpointWorkloadRetirementDriver
	managedPostgresReconciler     *managedpostgres.Reconciler
	managedPostgresBindings       *managedpostgres.BindingService
	managedPostgresCutovers       *managedpostgres.CutoverService
	// devLocalLogins issues developer-database local logins
	// (ADR-20261203140817); built on first use by devPostgresLocalLogins.
	devLocalLoginsMu sync.Mutex
	devLocalLogins   *managedpostgres.LocalLoginService
	// logArchive reaches the runtime-log archive bucket; nil when this apid
	// has none configured. The grace sweep erases archived logs through it.
	logArchive logerasure.Objects
	// analyticsArchive is the same bucket for the analytics cold tier (ADR
	// 20261208165344); nil keeps every analytics day in Postgres.
	analyticsArchive analyticsarchive.Objects
	// cohortWake wakes this replica's cohort refresher when a cohort is
	// created or its refresh requested (ADR 20261119102741 §3).
	cohortWake chan struct{}
	// purgeDeletedApp runs the grace sweep's purge for one app whose restore
	// window the owner closed (POST /v1/deleted-apps/{id}/purge). Nil where
	// no sweep runs: the purge then waits for the sweep elsewhere.
	purgeDeletedApp func(ctx context.Context, appID, actor string) error
	// imageBases keeps each app's latest uploaded image so a redeploy can
	// leave out the layers it shares (ADR-20261127120000 amendment 1);
	// opened on first use by imageBaseStore.
	imageBasesMu sync.Mutex
	imageBases   *imageupload.BaseStore
	// databaseSwitchDrainOverride feeds the database switch worker drain
	// evidence on stores without schedd's drain plans (tests).
	databaseSwitchDrainOverride      state.DatabaseSwitchDrainStore
	managedPostgresBindingReconciler *managedpostgres.BindingReconciler
	managedPostgresUsageCollector    *managedpostgres.UsageCollector
	// managedPostgresCapMode is FAAS_MANAGED_POSTGRES_CAP_ENFORCEMENT, read
	// by the usage views (ADR-20261025094915).
	managedPostgresCapMode managedpostgres.CapEnforcementMode
	// managedPostgresPlanExcessOn is true while the cap sweep suspends
	// databases past their plan (ADR-20261102125208), so the views say so.
	managedPostgresPlanExcessOn bool
	// managedPostgresHistoryMode is FAAS_MANAGED_POSTGRES_HISTORY_LIMIT, read
	// by the usage views (ADR-20261123062111 D2).
	managedPostgresHistoryMode     managedpostgres.CapEnforcementMode
	managedPostgresHealthCollector *managedpostgres.HealthCollector
	// managedPostgresSQLProber probes the canary databases (ADR-20261029172812); nil when unconfigured.
	managedPostgresSQLProber  *managedpostgres.SQLProber
	store                     state.Store
	domainVerificationMetrics *domainVerificationMetrics
	workloadCredentialMetrics *workloadCredentialMetrics
	jobPrefixMetrics          *jobPrefixMetrics
	log                       *slog.Logger
	// devSourceCacheLocks serializes one developer app's reconstruction with
	// its best-effort cache replacement; different apps never wait on each
	// other. devSourcePruneMu keeps one whole-cache prune at a time. The cache
	// is node-local and disposable; these locks are not cross-node
	// coordination and never guard customer-intent state.
	devSourceCacheLocks devSourceLocks
	devSourcePruneMu    sync.Mutex
	domain              string // apps base domain for URLs
	// platformDomain is the domain of the site, dashboard and API hosts when
	// it differs from the apps domain (ADR-20261026100000); see platformHost.
	platformDomain string
	// companionImages is the operator-owned catalog behind preset-only
	// companion declarations. Values are immutable OCI digest references.
	companionImages map[string]string
	// cliAuthURLBase is the public web origin used by the CLI device-code
	// response and as the default GitHub App OAuth callback base.
	cliAuthURLBase string
	notif          Notifier
	// routeProbes sends ADR-847 synthetic route probes; nil disables them.
	routeProbes                  routeProbeSender
	servingPromotionProbe        func(context.Context, string, string, string) (routeprobe.ServingResult, error)
	promotionHealthEnabled       bool
	promotionServiceGraphEnabled bool
	promotionMigrationsEnabled   bool
	promotionWorkersEnabled      bool
	promotionRollout             *promotionrollout.Gate
	// routeProbePrunedAt is the last probe data prune; only the route
	// probe worker goroutine reads or writes it.
	routeProbePrunedAt time.Time
	// edgeRules is the edge rules surface (ADR-977); Host wired in newServer.
	edgeRules edgerules.Service
	// queueLeases is the pull-lease surface (ADR-1140); Host wired in newServer.
	queueLeases queueleases.Service
	// invocationCompletion multiplexes the durable invocation_done
	// notification stream for synchronous invoke waiters. Nil keeps the
	// legacy per-request LISTEN path for tests and degraded boot.
	invocationCompletion *invocationCompletionWaiter
	// stripeWebhookSecret is the endpoint signing secret Stripe uses
	// for the v1 HMAC. Empty disables signature verification (dev mode).
	stripeWebhookSecret string
	// resendWebhookSecret is the Svix / Standard Webhooks signing
	// secret Resend stamps on bounce / complaint deliveries
	// (issue #246 acceptance item 8). Empty fails-closed: the
	// resendWebhook handler returns 503 so a missing env var
	// cannot silently accept unsigned events. Wired via
	// WithResendWebhookSecret from cmd/apid/main.go after
	// the sealed-env loader has resolved the value.
	resendWebhookSecret string
	// mailer emits the dunning + quota-warning emails. nil falls back
	// to the noop sender so callers never need to nil-check.
	deletionMailOutbox              *mailoutbox.Service
	verificationMailOutboxRequested func() bool
	// verificationLinkOrigin is FAAS_INTERNAL_MAIL_VERIFICATION_ORIGIN, the
	// origin the mail outbox builds verification links on; the confirm
	// route accepts links from its host too.
	verificationLinkOrigin           string
	passwordResetMailOutboxRequested func() bool
	passwordResetCredentials         *mailoutbox.ResetCredentials
	// customerEmailClient calls maild's tenant routes (ADR-20261209094951);
	// nil unless maild's tenant gate is on.
	customerEmailClient                 *customeremail.Client
	magicLinkMailOutboxRequested        func() bool
	mfaRecoveryAlertOutboxRequested     func() bool
	mfaDisabledAlertOutboxRequested     func() bool
	deploymentFailedOutboxRequested     func() bool
	subscriptionEndedOutboxRequested    func() bool
	quotaWarningOutboxRequested         func() bool
	nonpaymentDeletionOutboxRequested   func() bool
	accountSuspendedOutboxRequested     func() bool
	accountRestoredOutboxRequested      func() bool
	paymentFailedOutboxRequested        func() bool
	mfaEnabledAlertOutboxRequested      func() bool
	passwordChangedAlertOutboxRequested func() bool
	magicLinkCredentials                *mailoutbox.MagicLinkCredentials
	mfaDisableMailOutboxRequested       func() bool
	mfaDisableCredentials               *mailoutbox.MFADisableCredentials
	mailer                              Mailer
	// mailBounce dispatches Resend bounce / complaint events into
	// the suppression + dunning pipeline (issue #246 acceptance
	// item 8). Wired via WithMailBounce from cmd/apid/main.go
	// after the state store + audit auditor are loaded; the
	// resendWebhook handler returns 500 if it's nil at request
	// time so a misconfiguration is loud rather than silent.
	mailBounce mailBounceHandler
	// githubd is apid's handle to the githubd daemon (ADR-012). Never nil:
	// slice 1 default is stubGithubdClient; slice 7 swaps for a live dial.
	githubd GithubdClient
	gitlab  gitlabsource.Client
	// githubDeploysAvailable probes githubd's credential- and database-aware
	// readiness endpoint. Capability discovery uses it so an installed but
	// unarmed GitHub integration is never advertised to customers.
	githubDeploysAvailable func(context.Context) bool
	// gatewaydControlURL (ADR-093) is the loopback URL apid uses
	// to reach gatewayd-internal's control listener
	// (default http://127.0.0.1:9090). App route, streaming-cap, and exact
	// MCP instance-health readers use it; the quota endpoint at
	// /v1/internal/quota has no apid-side caller yet so it's
	// still operator-curl-only. Empty disables these control
	// hops; getAppRoutes surfaces
	// X-Faas-Routes-State: unavailable so the dashboard
	// distinguishes "gatewayd not reachable" from "no traffic
	// yet". Set via env FAAS_GATEWAYD_CONTROL_URL at boot.
	gatewaydControlURL string
	// gatewaydControlFromRegistry resolves the control URL per request from
	// the compute-node registry (ADR-20261022004500); gatewayControlNext
	// rotates through the active nodes.
	gatewaydControlFromRegistry    bool
	cacheInspectionEdgeTargets     []string
	cacheInspectionEdgeTargetsFile string
	gatewayControlNext             atomic.Uint64
	// realtimeClient is retained so the leased fleet adapter can use the local
	// Unix owner for endpoint registration and connection discovery.
	realtimeClient *realtime.Client
	// realtime is the managed realtime surface (ADR-977): owner, registrar,
	// drain wake, history preview and metrics. Host wired in newServer.
	realtime managedrealtime.Service
	// events is the in-process broadcaster the SSE handlers read from
	// (slice 5/6). nil falls back to a fresh one so callers can defer
	// initialization in unit tests.
	events *events.Broadcaster
	// eventsPlatform is the pkg/events.Platform (issue #517 / PR-C /
	// ADR-064). When non-nil, the deploy handler emits
	// wake.deploy_failed on the events table for every
	// pre-build rejection (signature gate, image format, override
	// cap). nil opts out (pre-PR-C unit tests + dev mode that
	// doesn't want the events row side-effect). The same value
	// lives on the cmd/apid wiring site so a single
	// construction serves every consumer in this binary.
	eventsPlatform *events.Platform
	// specCache is the in-process LRU backing the
	// ?source=auto OpenAPI generation (ADR-126 / issue #975
	// item #2). The cache is keyed on (app_id, sha(doc),
	// sha(routes), sha(rules)) and flushed per-app on either
	// pg_notify channel — NotifyAppOpenAPIDocChanged (new)
	// and NotifyEdgeRuleChanged (existing). nil is safe —
	// the handler just bypasses the cache on every read and
	// never invalidates. Wired via WithSpecCache from
	// cmd/apid/main.go (production) or kept nil (unit tests).
	specCache *openapidiff.SpecCache
	// Workload force-actions and provider compute-node lifecycle actions
	// route through the operator_intents table + pg_notify
	// (migrations/00431). apid never imports pkg/scheddgrpc —
	// the apid-control-plane-only depguard rule
	// (.golangci.yml:41-58) is preserved. The handler flow is
	// INSERT operator_intents row → s.notif.Notify('operator_intent',
	// payload) → return 202 Accepted; schedd (the only writer
	// to instances) claims + dispatches via the
	// pkg/sched/operator_intent_subscriber.go drain.
	// sessions seals + verifies dashboard cookies. nil falls back to an
	// ephemeral manager (so the daemon still boots in dev with no
	// /etc/faas/secrets/session.key) — see cmd/apid/main.go.
	sessions *session.Manager
	// bindingKeyFn is the IAM-hardening-mega-PR (ADR-076) secret used
	// to derive the session binding-hash fingerprint. nil ⇒ binding
	// is not armed (the unix-socket / cli-auth code path), in which
	// case pkg/bindinghash.Compute returns "" and the middleware
	// cross-check is a no-op. Production wires a closure that returns
	// the same AEAD key bytes the sessions.Manager uses so a stolen
	// DB blob can't pre-compute binding hashes offline.
	bindingKeyFn bindinghash.KeyFunc
	// loginTTL is how long a magic-link stays valid. Default 15m.
	loginTTL time.Duration
	// dpaPath is the on-disk path of the DPA template served by
	// GET /v1/account/dpa (spec §17 G6). Default /etc/faas/dpa.md in
	// production; the dev fallback is docs/DPA.md relative to the
	// repo root (set from FAAS_DPA_PATH or left empty to disable).
	dpaPath string
	// apiAuthLimiter is the shared per-IP bucket every /v1/* route
	// draws from (spec §11 "10/min/IP" — the budget is per-IP across
	// the whole API surface, not per (IP, endpoint)). Nil falls back
	// to a fresh bucket in authLimited for unit tests; production
	// wires it in newServer.
	apiAuthLimiter *middleware.Limiter
	// channelTests caps notification channel test sends per account
	// (ADR-20261028101615); built on first use.
	channelTestsOnce sync.Once
	channelTests     *peraccount.Limiter
	// presetTests caps alert preset test sends per account
	// (ADR-20261030214500); built on first use.
	presetTestsOnce sync.Once
	presetTests     *peraccount.Limiter
	// dashboardAuthLimiter is the shared per-IP bucket for the
	// dashboard auth surface (/login, /auth/verify). Separate from
	// apiAuthLimiter because the two surfaces count different
	// statuses (apiAuthLimiter counts 401; dashboardAuthLimiter
	// counts every attempt on /login to defeat anti-enumeration).
	dashboardAuthLimiter *middleware.Limiter
	// cliAuthLimiter is the per-IP bucket for the anonymous
	// /v1/cli-auth/* endpoints (spec §2.2). Separate from
	// apiAuthLimiter + dashboardAuthLimiter so a brute-force on
	// codes cannot starve the bearer-token auth surface OR the
	// dashboard /login bucket.
	cliAuthLimiter *middleware.Limiter
	// cliAuthSubmitLimiter is the per-IP bucket for POST /cli-auth
	// (the dashboard-side claim form). Separate from
	// dashboardAuthLimiter so a customer retrying `faas login` from a
	// corporate NAT does not self-DoS the magic-link /login surface —
	// the two share the 10/min/IP budget otherwise. Eager init mirrors
	// apiAuthLimiter + dashboardAuthLimiter (test-only nil-fallbacks
	// live in the chain methods).
	cliAuthSubmitLimiter *middleware.Limiter
	// connectPageLimiter is the per-IP bucket for the anonymous tenant
	// connection pages (ADR-20261027090017): it counts links that match no
	// sign-in. connectReturnLimiter does so for providers' answers, apart, so
	// used links do not stop a customer who is coming back.
	connectPageLimiter   *middleware.Limiter
	connectReturnLimiter *middleware.Limiter
	// dashboardExportLimiter caps /dashboard/account/export at
	// 3/min/IP (PR #83 review #14). Pulling the export touches ≥7
	// PG queries + a JSON encode; a stuck-refresh tab at a customer
	// site can pin a CPU. AuthLimit's CountEveryAttempt sentinel
	// turns the existing per-IP failure limiter into a generic
	// per-IP rate limiter without dragging in x/time/rate.
	dashboardExportLimiter *middleware.Limiter
	// securityMail caps sign-in mail per account (security_mail_limit.go).
	securityMail *securityMailLimiter
	// publicSourceFetches caps an account's reads of public repositories
	// without an installation (ADR-20261126164847); built on first use.
	publicSourceFetchesOnce sync.Once
	publicSourceFetches     *securityMailLimiter
	// signups caps self-service accounts per address and network a day
	// (signup_network_limit.go).
	signups *signupNetworkLimiter
	// claim serves claimable deploys (ADR-20261124080000); Host wired in
	// newServer.
	claim claim.Service
	// signupGeo resolves a sign-up address to its country and network owner
	// for the sign-up record (signup_facts.go). nil leaves both empty.
	signupGeo *signupGeo
	// webProxy recognises requests the dashboard's web tier proxies and the
	// visitor address it vouches for (ADR-20261129074240). nil trusts no
	// forwarded visitor address but still strips the secret header.
	webProxy *webproxy.Trust
	// loginFailures caps failed password sign-ins per email address across
	// client addresses (login_failure_limit.go).
	loginFailures *loginFailureLimiter
	// verificationClock is the clock the email-verification grace reads;
	// nil means time.Now (test seam).
	verificationClock func() time.Time
	// verificationReminders throttles the deadline reminder mail per account.
	verificationReminders verificationReminders
	// resetMail runs forgot-password lookups and mail off the request path
	// (background_mail.go, H86).
	resetMail *backgroundWork
	// apiRequests is each account's budget of authenticated API requests a
	// minute (api_request_budget.go). Nil (bare test servers) is unlimited.
	apiRequests *apiRequestBudget
	// inboundWebhookAccepts is each account's budget of verified inbound
	// webhook deliveries a minute (ADR-20261101093517). Nil is unlimited.
	inboundWebhookAccepts *apiRequestBudget
	// exportsInFlight holds the account IDs with a REST export bundle being
	// built: one at a time per account.
	exportsInFlight sync.Map
	// exportReplays bounds the retries of one export (handlers_account.go).
	exportReplays exportReplayCounter
	// queueReceives caps queue receive long-polls (handlers_invocations.go).
	queueReceives queueReceiveSlots
	// domainCreateLimiter caps pending DNS challenges per client IP. The
	// durable store separately enforces per-account outstanding-claim quotas;
	// this edge bucket prevents one source from cycling accounts to create an
	// unbounded verification workload.
	domainCreateLimiter *middleware.Limiter
	// adminAllowlist is the email allowlist gating /v1/compute-nodes
	// (issue #98 / ADR-028). nil = no admin access (every route
	// 403s); populated by WithAdminAllowlist from FAAS_ADMIN_EMAILS.
	adminAllowlist *adminAllowlist
	// operatorBearerReadsDeprecated is the one-release grace of ADR
	// 20261023214253: operator keys still read session-only routes, with
	// deprecation headers and an audit row. Set by WithOperatorBearerReads.
	operatorBearerReadsDeprecated bool
	// statusCache backs GET /status/slo.json (spec §12 public status
	// page). Wired in production via WithStatusCache; nil keeps the
	// route functional but degraded (returns source=empty payload).
	statusCache *statusCache
	// statusOverlay caches slo.json's operator-event read (status.go).
	statusOverlay statusOverlayCache

	// preflightOnce guards lazy construction of the public migration
	// preflight handler (GET /v1/preflight). It is built on first use so the
	// egress-guarded HTTP client and verdict cache are not allocated on
	// deployments that never receive a check.
	preflightOnce    sync.Once
	preflightHandler *preflight.Handler
	// supportAccessOnce guards lazy construction of the support-access
	// service (ADR-20261116163508), shared by every request.
	supportAccessOnce  sync.Once
	supportAccessSvc   *supportaccess.Service
	statusMetrics      *statusMetrics
	idempotencyMetrics *idempotencyMetrics
	signupMetrics      *signupMetrics
	devLoopMetrics     *devloop.Metrics
	// releaseMetrics instruments the release guards; nil records nothing.
	releaseMetrics *releasemetrics.Metrics
	// dataAPIEventMetrics counts data-change webhook deliveries a full outbox skipped.
	dataAPIEventMetrics *dataapievents.Metrics
	// promqlClient is the Prometheus HTTP client shared by the
	// statusCache and the per-app metrics endpoint (issue #273 /
	// ADR-042). Owned here so the GET /v1/apps/{slug}/metrics handler
	// reuses the same tested transport; the client is nil-safe (the
	// handler falls back to a degraded zero-valued payload when
	// Prometheus isn't configured). See pkg/promql/client.go.
	promqlClient              *promql.Client
	alertmanagerClient        *operatorobs.AlertmanagerClient
	runtimeDiagnosticsMetrics *operatorobs.RuntimeDiagnosticsMetrics
	runtimeBuildAdmission     operatorobs.RuntimeBuildAdmission
	// statusPagePath is the on-disk path of the static HTML served
	// at GET /status. Empty uses /etc/faas/statuspage/index.html.
	statusPagePath string
	// billingPortalURL is the template URL carried on CodePayment
	// 402 responses from changePlan (issue #142). May contain the
	// substring `{account_id}` which the handler substitutes with
	// acct.ID at write time; an empty template (or one with no
	// placeholder) is returned as-is so the operator can ship a
	// domain-only URL until the customer's id is wired in. Empty
	// means the 402 still goes out but BillingPortalURL is omitted.
	billingPortalURL string
	// sbomRoot is the absolute filesystem directory imaged writes
	// build SBOMs to (imaged populates build_provenance.sbom_storage_key
	// with the relative path inside this root). Empty means the
	// GET /v1/builds/{id}/sbom route 503s (issue #299 / ADR-038 Phase 3
	// — the SBOM populator hadn't landed yet so the storage key is
	// empty for every pre-PR build).
	sbomRoot string
	// sbomStorage reads the same logical artifact keys imaged writes. It
	// is required on split-node/OCI deployments where /srv/fc is not shared.
	sbomStorage artifactstorage.StorageBackend
	// rollbackArtifactVerifier proves a historical deployment's immutable
	// rootfs and signature are both present before apid starts a readiness-
	// gated rollback, without downloading the rootfs (issue #3356). schedd
	// still verifies the full signature before the target boots.
	rollbackArtifactVerifier interface {
		CheckPresent(context.Context, string, string) error
	}
	replayDraftGitHubTransport http.RoundTripper
	repairPatchRunner          promotionRepairPatchRunner
	// billingProvider is the per-deployment Provider apid's webhook
	// + changePlan handlers dispatch through. Wired via WithBillingProvider
	// from cmd/apid/main.go::LoadProviderForAPID. nil = "Stripe path
	// stays inline" (the apid Stripe webhook uses the legacy
	// stripe.VerifySignature check + the BillingPortalURL template, so
	// no *stripe.Client is needed at the apid level). The Paddle path
	// sets this to a *paddle.Provider at boot.
	billingProvider billing.Provider

	// creditDiscounts applies account credit as a discount on the next order
	// (ADR-20261104212028); nil when the provider cannot. Set by
	// WithBillingProvider.
	creditDiscounts *creditdiscount.Syncer
	// billingProviderName retains the configured provider even for the legacy
	// Stripe apid path, where billingProvider is intentionally nil.
	billingProviderName string
	// legacyStripeInvoiceReader enriches invoice facts without switching the
	// legacy Stripe webhook/payment dispatch to a billing.Provider.
	legacyStripeInvoiceReader billing.InvoiceDetailsReader
	billingMode               billing.Mode
	// ops holds the per-daemon Prometheus registry. Wired via
	// WithOpsMetrics so callers (cmd/apid) control the registry
	// lifecycle. A dedicated metric observer middleware sits atop
	// the route mux so every handler emits apid_ops_total +
	// apid_op_duration_seconds without each one wrapping itself.
	// Nil = observation disabled (unit tests).
	ops *wire.OpsMetrics
	// prewarmMetrics shares the daemon registry with ops and records durable
	// scheduled-prewarm lifecycle events emitted by the API handlers.
	prewarmMetrics *wire.PrewarmMetrics
	// routeJobMetrics counts the route monitor and automatic route check
	// workers' outcomes (ADR-20261024154324); nil records nothing.
	routeJobMetrics *routejobs.Metrics
	// honeytokenMetrics counts presented honeytokens (ADR 20261024014500).
	honeytokenMetrics *honeytokenMetrics
	// metricsDiscoveryMetrics is bound to the same per-daemon registry as ops.
	// It records producer-side health for the loopback Prometheus HTTP-SD
	// endpoints; nil keeps tests and degraded construction paths no-op.
	metricsDiscoveryMetrics *metricsDiscoveryMetrics
	// Source health reads durable fleet aggregates, so replicas do not need to
	// own a poll lease to expose freshness. Enablement is configured at startup.
	environmentGitSourceMetrics        *environmentGitSourceMetrics
	environmentGitSourcePollingEnabled atomic.Bool
	// graceWindowCache (issue #189 / IAM-5) caches the per-account
	// rotation grace override (accounts.key_grace_window_days). The
	// bearer-key auth path does NOT read it (the lazy expiry gate
	// is in pkg/state.AuthenticateKey); only rotateKey reads it,
	// and a 60 s TTL bounds the admin-update propagation latency.
	// nil-safe: the rotate handler queries the store directly when
	// the cache is nil (the dev/test boot path).
	graceWindowCache *graceWindowCache
	// rekeyRunner is the background re-seal walker (ADR-089 PR-C).
	// Wired only when FAAS_REKEY_ENABLED=true AND mfaIdentities()
	// is non-empty; nil on daemons where either condition fails.
	// The HTTP handler reads Progress() through this field; a nil
	// value produces a 503 — see rekeyRunnerOptedIn below for the
	// distinction between "feature off" (rekey_disabled) and
	// "flag set but no identities loaded" (rekey_no_identities).
	rekeyRunner *Runner
	// rekeyRunnerOptedIn tracks whether FAAS_REKEY_ENABLED=true was
	// observed at boot, regardless of whether the runner was
	// actually wired (it's skipped when identities are empty —
	// cmd/apid/main.go:944). The handler pairs this with the
	// rekeyRunner nil-check to return the right 503 code, so an
	// operator who set the flag but forgot FAAS_HOST_AGE_IDENTITY_PATH
	// sees rekey_no_identities instead of the misleading
	// "set FAAS_REKEY_ENABLED and restart" detail.
	rekeyRunnerOptedIn bool
	// dataPlacementEnabled (ADR-098 PR-B / C4) is the per-PR
	// feature flag (FAAS_DATA_PLACEMENT=1) that gates the
	// data-upstream handler family
	// (GET/PUT/DELETE /v1/apps/{slug}/upstreams[...]).
	// Default false keeps the v1 byte-for-byte posture — the
	// PR-A pg_notify trigger still fires but no handler reads
	// from it. Wired via WithDataPlacement from
	// cmd/apid/main.go::dataPlacementEnabledFromEnv.
	dataPlacementEnabled bool
	// egressCircuitEnforced mirrors FAAS_EGRESS_CIRCUIT_BREAKER, the switch
	// schedd and vmmd enforce egress circuits with (ADR-570). Off, apid
	// refuses opting an upstream in rather than storing an unenforced breaker.
	egressCircuitEnforced bool
	// workflowRuntimeEnabled mirrors the schedd workflow dispatcher gate.
	// The create-run handler rejects before persistence while the runtime is
	// disabled, so customers never receive a permanently pending run.
	workflowRuntimeEnabled bool
	// executionAPIEnabled is an explicit, fail-closed gate for the public
	// disposable execution admission surface (ADR-171). It remains false by
	// default until the operator has enabled the scheduler/VM isolation path.
	executionAPIEnabled          bool
	executionV2Enabled           bool
	executionTasksEnabled        bool
	executionPipelinesEnabled    bool
	executionExtendedEnabled     bool
	executionPythonDataEnabled   bool
	executionFreePlanEnabled     bool
	executionEnvironmentsEnabled bool
	// executionNetworkAllowlistEnabled admits Runs that name hosts to reach.
	executionNetworkAllowlistEnabled bool
	executionEnvironmentBases        map[api.ExecutionRuntime]string
	executionFileStorage             artifactstorage.StorageBackend
	runArtifactDeliveryOnce          sync.Once
	runArtifactDeliverySlots         chan struct{}
	// appTaskAPIEnabled is the fail-closed public admission gate for commands
	// attached to an app deployment (ADR-230). It remains separate from
	// schedd's dispatch gate so apid cannot enqueue work into a disabled fleet.
	atomicWorkerReleaseEnabled       bool
	projectMigrationContractsEnabled bool
	projectCanariesEnabled           bool
	projectReleaseSecretsEnabled     bool
	atomicServiceAdditionsEnabled    bool
	appTaskAPIEnabled                bool
	// releasePhaseOff refuses deployments that declare a release command and
	// hides the release-commands capability while the release phase is off
	// (FAAS_RELEASE_PHASE_ENABLED on apid, imaged and, with
	// FAAS_APP_TASK_DISPATCH, schedd). The zero value keeps it on for tests;
	// production wiring decides it from the environment.
	releasePhaseOff bool
	// ADR-435: keep standards intent/exception mutations disabled until
	// consumer convergence, rollout recovery and native acceptance pass.
	applicationStandardMutationsEnabled bool
	// interactiveAppTasksEnabled additionally admits ADR-1037 interactive
	// sessions (`gregale app exec -it`). It requires appTaskAPIEnabled.
	interactiveAppTasksEnabled bool
	// redisReadOnlySessionsEnabled admits read-only `gregale redis connect`
	// sessions (ADR-20261116192126 amendment 6, FAAS_REDIS_READ_ONLY_SESSIONS).
	// Main sets it from the env, where it is on unless the operator turns it
	// off; the zero value (off) only serves servers built without that wiring.
	redisReadOnlySessionsEnabled bool
	// imageRunsEnabled is the operator gate for POST /v1/image-runs
	// (ADR-1161, FAAS_IMAGE_RUNS).
	imageRunsEnabled bool
	// appForksEnabled is the fail-closed gate for production forks
	// (ADR-732). It stays off until schedd can restore quarantined forks.
	appForksEnabled bool
	// crashSnapshotsEnabled is the fail-closed gate for ADR-733 crash
	// snapshots (FAAS_CRASH_SNAPSHOTS).
	crashSnapshotsEnabled bool
	// tcpListenersEnabled and udpListenersEnabled say whether the edge
	// runs tcpd/udpd (FAAS_TCP_LISTENERS_ENABLED, FAAS_UDP_LISTENERS_ENABLED,
	// rendered from faas_tcpd_enabled/faas_udpd_enabled). Without them a
	// listener gets a public port nothing serves, so the capability list
	// must not call them available (prod findings 2026-11-15 #25).
	tcpListenersEnabled bool
	udpListenersEnabled bool
	// aiAccessTokenHostEnabled says whether the edge serves the AI
	// gateway's public host (FAAS_AI_ACCESS_TOKEN_HOST_ENABLED, rendered
	// from faas_ai_gateway_public_enabled). Without it an AI access token
	// has nowhere to be used: ai.gregale.dev answered "No such app" while
	// the capability was listed (prod hunt 2026-11-28).
	aiAccessTokenHostEnabled bool
	// interactiveImageRunsEnabled admits `interactive: true` image runs
	// (ADR-1330, FAAS_INTERACTIVE_IMAGE_RUNS).
	interactiveImageRunsEnabled bool
	// triggerBatchDeliveryEnabled admits `delivery: batch` on triggers
	// (ADR-1321, FAAS_TRIGGER_BATCH_DELIVERY_PREVIEW_ENABLED).
	triggerBatchDeliveryEnabled bool
	outboundProbeGatewayURL     string
	// runtimeConfig is the durable operator configuration snapshot. It is
	// deliberately in-memory for request hot paths; the admin handler writes
	// Postgres and the notification reconciler refreshes this snapshot.
	runtimeConfig *runtimeConfigManager
	// hostHashFunc (issue #957) is the test seam for forcing
	// the env-classifier into the silent-skip branch. Nil in
	// production (cmd/apid/main.go does NOT call
	// WithHostHashFunc); runEnvClassifier falls through to
	// secretbox.HashHost. The seam exists only so the
	// handlers_env_classifier_audit_test.go can drive the
	// host_hash_failed audit emit without touching the
	// host_hash_salt on disk.
	hostHashFunc func(host string) (string, error)
	// audit is the IAM-4 (ADR-035) seam that auth-relevant handlers
	// call to record a security event. The seam wraps
	// state.Store.AppendEvent with best-effort failure semantics
	// (log Warn + apid_audit_write_failures_total counter, never
	// roll back the action). nil falls back to a no-op helper so
	// older tests can build a server without an audit handle.
	audit *auditor
	// authMw is the pkg/auth.Middleware that backs the
	// s.requireMFA + s.requireScope facade methods
	// (cmd/apid/auth_facade.go). Constructed in
	// newServerWithDeps from s.store + s.audit + s.log +
	// s.apiAuthLimiter. Nil is tolerated for unit tests that
	// don't exercise the auth chain (the facade is a wrapper
	// around nil-Middleware methods, which is fine — those
	// tests don't call s.requireMFA/Scope either).
	//
	// ADR-044.
	authMw *authmw.Middleware
	// agentUndo captures agent writes and undoes them (ADR-20261112080601);
	// nil when the store keeps no undo records.
	agentUndo *agentundo.Engine
	// oidcHandler is the POST /v1/auth/oidc/exchange handler
	// (issue #270 / ADR-101). Wired from newServerWithDeps so
	// the mutating handler state (the JWKS cache, the trust-policy
	// store, the audit emitter) is constructed once at boot. nil
	// means the OIDC route is not mounted — unit tests that don't
	// exercise the OIDC path can build a server without wiring it.
	// The handler's deps are constructed in newServerWithDeps
	// (cmd/apid/server.go:540+); the production main.go never
	// touches this field directly.
	oidcHandler *oidcHandler
	// orgResolver is the pkg/authz.OrgResolver the LoadOrg
	// middleware reads to resolve (slug, membership) for the
	// X-Active-Org / ?org= hint. Wraps the same pkg/state.Store
	// s.store already holds — see (*server).loadOrg. nil is
	// tolerated for unit tests that don't exercise LoadOrg
	// (cmd/apid/auth_facade.go's s.loadOrg is a no-op when
	// orgResolver is nil; the route table only mounts the
	// middleware when this is non-nil, so a nil pointer never
	// reaches the middleware at runtime).
	//
	// Issue #190 / IAM-6 / ADR-061, PR 4.
	orgResolver *authz.StoreBackedResolver
	// oauthConfig is the boot-resolved sign-in OAuth provider state
	// (issue #419 / ADR-046). Computed once in cmd/apid/main.go
	// via auth.LoadSignInConfigFromEnv, passed into newServerWithDeps,
	// and read by:
	//   - handlers_google.go / handlers_github.go to gate the
	//     consent redirect on a non-empty Enabled() value;
	//   - /v1/auth/capabilities to surface the per-provider bool;
	//   - the dashboard login template (templates/login.html) via
	//     Page.Auth to suppress buttons that would 503.
	// The zero value of SignInConfig (both providers Disabled)
	// is the in-test default so unit tests that don't pass an
	// explicit config behave as if the deploy operator never set
	// any OAuth env — the per-handler 503 path is then exercised
	// on every redirect.
	oauthConfig auth.SignInConfig
	// googleIDVerifier validates the signed Google ID token before the
	// callback uses the access-token userinfo endpoint. It is constructed
	// once per apid process so the JWKS cache is shared across sign-ins;
	// tests may replace it with a deterministic verifier.
	googleIDVerifier googleIDTokenVerifier
	// reconcileSvc is the apid-side workload mutation primitive
	// (PR-G, repo decomposition Phase 5). Built once per daemon
	// from store + audit (actor="apid" via audit.pkgAuditor()) so
	// every reconcile-driven audit row carries the same actor
	// the apid-side audit pipeline emits under. Both scan_service
	// (dry-run via Service.Plan) and applyProject (apply via
	// Service.Reconcile) route through this seam — there is no
	// other workload-mutation path post PR-G.
	reconcileSvc *reconcile.Service
	// imageListening answers whether a prebuilt Compose image listens
	// (ADR-20261029120000 amendment 2); nil scans the repository alone.
	imageListening reposcan.ImageListening
}

// anonymousAccountLabel is the literal value of the `account_id`
// label that the per-request accounting chain assigns to unauthenticated
// requests (the 401 path and the rare cases where principalFrom(r)
// succeeds but p.Acct.ID is empty). The OpsMetrics admission set
// (`accountLabelSet`, pkg/wire/metrics.go) treats this as a real id
// for cardinality purposes: it counts against the 10 000 cap and
// surfaces in /metrics as a normal series — a regression where the
// sentinel is stringified differently across call sites would split
// the anonymous traffic across N series and silently inflate the
// admission set. Kept here (cmd/apid, not pkg/wire) because the
// server-side accounting paths are the only writers; pkg/wire only
// reads the value as a normal label.
//
// goconst: extracted because the three request-accounting call sites
// (requestTotal, requestFailures, observeTopTenantRPS) all open-code
// `acct := anonymousAccountLabel` and golangci-lint's goconst rule
// would otherwise flag the duplication.
const anonymousAccountLabel = "anonymous"

// WithOpsMetrics attaches the daemon-wide Prometheus registry. The
// handler-level observe call in observeHandler hits ops; the chain
// methods stay untouched. Mirrors pkg/builderd/builderd.go's
// WithOpsMetrics (PR #124, ADR-030) and pkg/githubd/server.go's
// WithOpsMetrics (this PR).
//
// Issue #286: also wires the failed-login counter surface on the
// auditor (auditor.SetFailedOps) and starts the async-batched audit
// flusher goroutine (auditor.Start). The flush context is the daemon's
// main cancel context — passed here so the flusher can drain on
// shutdown (and so SIGTERM/abort can short-circuit any in-flight
// AppendEvent calls via contextcheck-friendly ctx propagation
// through drainFlusher/flushOne).
func (s *server) WithOpsMetrics(ctx context.Context, ops *wire.OpsMetrics) *server {
	s.ops = ops
	if ops == nil {
		s.runtimeDiagnosticsMetrics = nil
	} else if s.runtimeDiagnosticsMetrics.Registry() != ops.Registry() {
		s.runtimeDiagnosticsMetrics = operatorobs.NewRuntimeDiagnosticsMetrics(ops.Registry(), &s.runtimeBuildAdmission)
	} else {
		s.runtimeDiagnosticsMetrics.BindAdmission(&s.runtimeBuildAdmission)
	}
	s.configureInternalCIHealthMetrics(ctx)
	if s.agentAPI != nil {
		if ops == nil {
			s.agentAPI.ToolMetrics = nil
		} else if s.agentAPI.ToolMetrics.Registry() != ops.Registry() {
			s.agentAPI.ToolMetrics = agents.NewToolMetrics(ops.Registry(), ops.MetricPrefix())
		}
	}
	if ops == nil {
		s.domainVerificationMetrics = nil
		s.workloadCredentialMetrics = nil
		s.jobPrefixMetrics = nil
		s.supportSignals.Store(nil)
		s.metricsDiscoveryMetrics = nil
		s.prewarmMetrics = nil
		s.statusMetrics = nil
		s.realtime.HistoryMetrics = nil
		s.environmentGitSourceMetrics = nil
		s.durable.Metrics = nil
	} else if s.metricsDiscoveryMetrics == nil || s.metricsDiscoveryMetrics.registry != ops.Registry() {
		s.domainVerificationMetrics = newDomainVerificationMetrics(ops.Registry(), ops.MetricPrefix())
		s.workloadCredentialMetrics = newWorkloadCredentialMetrics(ops.Registry(), ops.MetricPrefix())
		s.jobPrefixMetrics = newJobPrefixMetrics(ops.Registry(), ops.MetricPrefix())
		s.supportSignals.Store(newSupportSignalMetrics(ops.Registry(), ops.MetricPrefix()))
		s.metricsDiscoveryMetrics = newMetricsDiscoveryMetrics(ops.Registry(), ops.MetricPrefix())
		s.prewarmMetrics = wire.NewPrewarmMetrics(ops.Registry())
	}
	if ops == nil {
		s.devLoopMetrics = nil
		s.hostingMetrics = nil
	} else if s.devLoopMetrics == nil || s.devLoopMetrics.Registry() != ops.Registry() {
		s.devLoopMetrics = devloop.NewMetrics(ops.Registry(), ops.MetricPrefix())
	}
	if ops != nil && (s.hostingMetrics == nil || s.hostingMetrics.Registry() != ops.Registry()) {
		s.hostingMetrics = hostingapi.NewMetrics(ops.Registry(), ops.MetricPrefix())
	}
	if ops == nil {
		s.routeJobMetrics = nil
	} else if s.routeJobMetrics.Registry() != ops.Registry() {
		s.routeJobMetrics = routejobs.NewMetrics(ops.Registry(), ops.MetricPrefix())
	}
	if ops == nil {
		s.billingSync.Metrics = nil
	} else if s.billingSync.Metrics.Registry() != ops.Registry() {
		s.billingSync.Metrics = billingsync.NewMetrics(ops.Registry(), ops.MetricPrefix())
	}
	if ops == nil {
		s.edgeRules.Metrics = nil
	} else if s.edgeRules.Metrics.Registry() != ops.Registry() {
		s.edgeRules.Metrics = edgerules.NewMetrics(ops.Registry(), ops.MetricPrefix())
	}
	if ops == nil {
		s.honeytokenMetrics = nil
	} else if s.honeytokenMetrics == nil || s.honeytokenMetrics.registry != ops.Registry() {
		s.honeytokenMetrics = newHoneytokenMetrics(ops.Registry())
	}
	if ops != nil && (s.statusMetrics == nil || s.statusMetrics.registry != ops.Registry()) {
		s.statusMetrics = newStatusMetrics(ops.Registry(), ops.MetricPrefix())
	}
	if ops == nil {
		s.idempotencyMetrics = nil
	} else if s.idempotencyMetrics == nil || s.idempotencyMetrics.registry != ops.Registry() {
		s.idempotencyMetrics = newIdempotencyMetrics(ops.Registry(), ops.MetricPrefix())
	}
	if ops == nil {
		s.signupMetrics = nil
	} else if s.signupMetrics == nil || s.signupMetrics.registry != ops.Registry() {
		s.signupMetrics = newSignupMetrics(ops.Registry(), ops.MetricPrefix())
		registerBackgroundMailDropped(ops.Registry(), ops.MetricPrefix(), s.resetMail)
	}
	if ops == nil {
		s.releaseMetrics = nil
	} else if s.releaseMetrics.Registry() != ops.Registry() {
		s.releaseMetrics = releasemetrics.New(ops.Registry())
	}
	if ops != nil && s.dataAPIEventMetrics.Registry() != ops.Registry() {
		s.dataAPIEventMetrics = dataapievents.NewMetrics(ops.Registry(), ops.MetricPrefix())
	}
	if ops != nil && (s.durable.Metrics == nil || s.durable.Metrics.Registry() != ops.Registry()) {
		s.durable.Metrics = durable.NewMetrics(ops.Registry(), ops.MetricPrefix())
	}
	if ops == nil {
		s.operation.Metrics = nil
	} else if s.operation.Metrics.Registry() != ops.Registry() {
		s.operation.Metrics = operation.NewMetrics(ops.Registry(), ops.MetricPrefix())
	}
	if ops != nil && (s.realtime.HistoryMetrics == nil || s.realtime.HistoryMetrics.Registry() != ops.Registry()) {
		s.realtime.HistoryMetrics = managedrealtime.NewManagedRealtimeHistoryMetrics(ops.Registry(), ops.MetricPrefix())
	}
	if ops != nil && (s.environmentGitSourceMetrics == nil || s.environmentGitSourceMetrics.registry != ops.Registry()) {
		store, _ := s.store.(state.EnvironmentGitSourceHealthStore)
		s.environmentGitSourceMetrics = newEnvironmentGitSourceMetrics(ctx, ops.Registry(), ops.MetricPrefix(), store, &s.environmentGitSourcePollingEnabled)
	}
	// Re-bind the audit counter so the IAM-4 seam can record
	// failures. If ops is nil (unit tests that don't care about
	// metrics), leave the auditor with a nil ops interface so Emit
	// silently skips the .Inc().
	if s.audit != nil {
		s.audit.setOps(ops)
		// Issue #286: bind the failed-login counter surface and
		// start the flusher. The flush context is the daemon's
		// main context — Close() is the canonical shutdown path,
		// but the context cancellation is the safety net for
		// abnormal exits (panic, OOM kill, etc.).
		s.audit.SetFailedOps(ops)
		s.audit.Start(ctx)
	}
	return s
}

// WithStatusCache wires the status-page Prometheus query cache.
// Called from main after the config has loaded the Prometheus URL;
// the route handlers are mounted regardless so a misconfigured
// prometheus URL degrades the JSON to "no source" rather than 5xx.
//
// The Prometheus HTTP client is shared with the per-app metrics
// endpoint (issue #273 / ADR-042) so both consumers use the same
// tested transport. nil promURL keeps both consumers functional but
// degraded — statusCache returns "no source", the metrics handler
// returns zeroed fields with Source="degraded".
func (s *server) WithStatusCache(promURL, htmlPath string) *server {
	s.statusCache = newStatusCacheWithStore(promURL, s.store, s.log)
	// Read at evaluation time: the runtime config manager may be attached
	// after the cache and changes without a restart.
	s.statusCache.excludedAccounts = func() []string { return s.runtimeConfig.statusExcludedAccounts() }
	if promURL != "" {
		s.promqlClient = promql.NewClient(promURL, nil)
	}
	s.statusPagePath = htmlPath
	return s
}

// WithAlertmanagerObservability configures only the bounded read-only API.
// Invalid destinations degrade observations; they never trigger remote reads.
func (s *server) WithAlertmanagerObservability(baseURL string) *server {
	s.alertmanagerClient = operatorobs.NewAlertmanagerClient(baseURL, nil)
	return s
}

// WithBillingPortalURL records the operator-controlled Stripe billing
// portal template used by the changePlan handler (issue #142). The
// template may contain `{account_id}`; the handler substitutes the
// authenticated account id at write time. Empty is allowed (the 402
// still goes out, just without the BillingPortalURL extension).
func (s *server) WithBillingPortalURL(template string) *server {
	s.billingPortalURL = template
	return s
}

// WithSBOMRoot records the absolute directory imaged writes build SBOMs
// to (default /srv/fc on a single-box deploy). Read-side handler joins
// build_provenance.sbom_storage_key against this root and streams the
// blob. Empty disables the route — apid returns 503 build_sbom_unavailable
// rather than 404 so the SDK can distinguish "no SBOM yet" from "no SBOM
// ever". Issue #299 / ADR-038 Phase 3.
func (s *server) WithSBOMRoot(root string) *server {
	s.sbomRoot = root
	return s
}

// WithSBOMStorage wires the shared artifact backend used by imaged. The
// filesystem root remains as a compatibility fallback for single-box tests.
func (s *server) WithSBOMStorage(backend artifactstorage.StorageBackend) *server {
	s.sbomStorage = backend
	return s
}

// WithRollbackArtifactVerifier wires the rollback precheck. CheckPresent
// must not transfer the rootfs body: it runs inside the HTTP request, and
// schedd verifies the full signature before the rollback target boots.
func (s *server) WithRollbackArtifactVerifier(verifier interface {
	CheckPresent(context.Context, string, string) error
}) *server {
	s.rollbackArtifactVerifier = verifier
	return s
}

// WithBillingProvider attaches the per-deployment billing.Provider.
// Called from cmd/apid/main.go after LoadProviderForAPID. When non-nil
// the /v1/webhooks/paddle route is mounted and the changePlan 402 path
// dispatches through it; when nil the apid Stripe path stays inline
// (the legacy stripe.VerifySignature + BillingPortalURL template).
func (s *server) WithBillingProvider(p billing.Provider) *server {
	s.billingProvider = p
	s.wireCreditDiscounts()
	return s
}

// WithBillingProviderName records the provider selected by the deployment
// loader. It is separate from WithBillingProvider because Stripe's legacy
// apid implementation deliberately has no Provider value.
func (s *server) WithBillingProviderName(name string) *server {
	s.billingProviderName = strings.TrimSpace(name)
	return s
}

func (s *server) WithBillingMode(mode billing.Mode) *server {
	s.billingMode = mode.Effective()
	return s
}

// WithResendWebhookSecret attaches the Svix / Standard Webhooks
// signing secret Resend uses for bounce / complaint / delivery
// events (issue #246 acceptance item 8). When empty the
// resendWebhook handler fails closed with 503 — an unsigned
// delivery cannot bypass the suppression + dunning pipeline.
// cmd/apid/main.go resolves this from FAAS_MAIL_RESEND_WEBHOOK_SECRET.
func (s *server) WithResendWebhookSecret(secret string) *server {
	s.resendWebhookSecret = secret
	return s
}

// WithMailBounce attaches the bounce handler the resendWebhook
// route dispatches into (issue #246 acceptance item 8). In
// production this is the meterd-owned *meter.BounceHandler;
// tests inject a fake via the mailBounceHandler interface so
// the route can be exercised without standing up a full
// state.Store + audit auditor.
func (s *server) WithMailBounce(h mailBounceHandler) *server {
	s.mailBounce = h
	return s
}

// WithRekeyRunner attaches the background re-seal walker
// (ADR-089 PR-C). nil is the documented default — the
// /v1/admin/secrets/rekey-progress handler returns 503
// code="rekey_disabled" when this field is nil. The setter
// returns *server so production wiring can chain
//
//	srv := newServer(...).WithRekeyRunner(runner)
//
// matching the WithOpsMetrics / WithBillingProvider style.
func (s *server) WithRekeyRunner(r *Runner) *server {
	s.rekeyRunner = r
	return s
}

// MarkRekeyRunnerOptedIn records that FAAS_REKEY_ENABLED=true was
// observed at boot, even if the runner itself was skipped (e.g.
// because mfaIdentities() was empty). Paired with WithRekeyRunner,
// the HTTP handler returns the right 503 code:
//
//   - runner nil + optedIn=false → rekey_disabled
//   - runner nil + optedIn=true  → rekey_no_identities
//   - runner set                 → 200 + progress
//
// Wired from cmd/apid/main.go at boot, BEFORE WithRekeyRunner so
// the field is correct even if NewRunner fails.
func (s *server) MarkRekeyRunnerOptedIn() *server {
	s.rekeyRunnerOptedIn = true
	return s
}

// WithOAuthConfig attaches the sign-in OAuth provider state
// resolved at boot via auth.LoadSignInConfigFromEnv (issue #419 /
// ADR-046). Distinct from newServerWithDeps's positional args so
// the dozens of existing test call sites keep compiling — the
// setter lives after construction. Production wiring in
// cmd/apid/main.go::runWithDeps:
//
//	oauthCfg, err := auth.LoadSignInConfigFromEnv(deps.getenv)
//	if err != nil { return fmt.Errorf("...: %w", err) }
//	srv := newServer(...).WithOAuthConfig(oauthCfg).
//	    WithOpsMetrics(...).WithBillingProvider(...)
//
// Tests that don't care about OAuth pass nothing and read the
// zero value (both providers Disabled → consent routes 503).
func (s *server) WithOAuthConfig(cfg auth.SignInConfig) *server {
	s.oauthConfig = cfg
	return s
}

// WithImageListening lets project scans ask a registry whether a prebuilt
// Compose image listens (ADR-20261029120000 amendment 2), and gives the
// reconcile service's own scan the same answer. Tests leave it unset and scan
// the repository alone.
func (s *server) WithImageListening(lookup reposcan.ImageListening) *server {
	s.imageListening = lookup
	if s.reconcileSvc != nil {
		s.reconcileSvc.Scan = func(fsys fs.FS, opts reposcan.ScanOptions) (reposcan.Result, error) {
			opts.ImageListening = lookup
			return reposcan.ScanWithOptions(fsys, opts)
		}
	}
	return s
}

// WithCLIAuthURLBase attaches the public web origin used by the CLI device-code
// endpoint and the default GitHub App OAuth callback. The setter keeps existing
// positional server constructors source-compatible while allowing production
// config to supply a provider-specific console hostname.
func (s *server) WithCLIAuthURLBase(base string) *server {
	s.cliAuthURLBase = normalizeCLIAuthURLBase(base)
	return s
}

// WithCompanionImages attaches a defensive copy of the managed-companion
// image catalog. Unknown keys remain inert because request validation uses the
// closed preset vocabulary in pkg/api.
func (s *server) WithCompanionImages(images map[string]string) *server {
	s.companionImages = make(map[string]string, len(images))
	for name, image := range images {
		if preset, ok := api.NormalizeCompanionPreset(name); ok {
			s.companionImages[string(preset)] = strings.TrimSpace(image)
		}
	}
	return s
}

// WithEventsPlatform attaches the pkg/events.Platform
// (issue #517 / PR-C / ADR-064). When non-nil, the deploy
// handler emits wake.deploy_failed on the events table for
// every pre-build rejection (signature gate, image format,
// override cap, missing slug). nil opts out — pre-PR-C
// fixtures + the unit-test default. Mirrors the WithEvents
// setter pattern on pkg/sched.Engine / pkg/fcvm.VMM /
// pkg/builderd.Builderd.
func (s *server) WithEventsPlatform(p *events.Platform) *server {
	s.eventsPlatform = p
	return s
}

// WithDataPlacement (ADR-098 PR-B / C4) attaches the per-PR
// feature flag (FAAS_DATA_PLACEMENT=1) that gates the
// data-upstream handler family. Default false preserves the
// pre-PR-B byte-for-byte posture. Wired once at boot from
// cmd/apid/main.go::dataPlacementEnabledFromEnv. Mirrors the
// WithBillingProvider / WithOpsMetrics chain-method style so
// existing positional call sites in tests don't need editing.
// WithEgressCircuitEnforcement records whether the platform enforces egress
// circuit breakers (FAAS_EGRESS_CIRCUIT_BREAKER on schedd and vmmd).
func (s *server) WithEgressCircuitEnforcement(enabled bool) *server {
	s.egressCircuitEnforced = enabled
	return s
}

func (s *server) WithDataPlacement(enabled bool) *server {
	s.dataPlacementEnabled = enabled
	if s.runtimeConfig == nil {
		s.runtimeConfig = newRuntimeConfigManager(nil)
	}
	_ = s.runtimeConfig.apply(runtimeConfigDataPlacement, boolJSON(enabled))
	return s
}

// WithWorkflowRuntimeEnabled attaches the boot-time runtime availability
// gate shared with schedd's FAAS_WORKFLOWS_ENABLED setting.
func (s *server) WithWorkflowRuntimeEnabled(enabled bool) *server {
	s.workflowRuntimeEnabled = enabled
	return s
}

// WithExecutionAPIEnabled attaches the boot-time gate for the public
// disposable execution API. Keeping this separate from the scheduler's
// dispatch flag lets apid fail closed when the VM isolation path is not ready.
func (s *server) WithExecutionAPIEnabled(enabled bool) *server {
	s.executionAPIEnabled = enabled
	s.refreshRunAgentTools()
	return s
}

// WithExecutionV2Enabled controls new file/contract admissions. Replay and
// retained file reads remain available when new admissions are disabled.
func (s *server) WithExecutionV2Enabled(enabled bool) *server {
	s.executionV2Enabled = enabled
	s.refreshRunAgentTools()
	return s
}

// WithAppTaskAPIEnabled attaches the boot-time gate for public app-task
// admission. Scheduler dispatch remains independently gated.
func (s *server) WithAppTaskAPIEnabled(enabled bool) *server {
	s.appTaskAPIEnabled = enabled
	return s
}

// WithListenersEnabled records whether the edge serves TCP and UDP
// listeners, for the capability list.
func (s *server) WithListenersEnabled(tcp, udp bool) *server {
	s.tcpListenersEnabled, s.udpListenersEnabled = tcp, udp
	return s
}

func (s *server) WithAIAccessTokenHostEnabled(enabled bool) *server {
	s.aiAccessTokenHostEnabled = enabled
	return s
}

func (s *server) WithReleasePhaseEnabled(enabled bool) *server {
	s.releasePhaseOff = !enabled
	return s
}

func (s *server) WithRealtimeAccessPreviewEnabled(enabled bool) *server {
	s.realtime.AccessPreviewEnabled = enabled
	return s
}

// WithInteractiveAppTasksEnabled attaches the boot-time gate for ADR-1037
// interactive app-task admission.
func (s *server) WithInteractiveAppTasksEnabled(enabled bool) *server {
	s.interactiveAppTasksEnabled = enabled
	return s
}

// WithRedisReadOnlySessionsEnabled attaches the read-only Redis session gate.
func (s *server) WithRedisReadOnlySessionsEnabled(enabled bool) *server {
	s.redisReadOnlySessionsEnabled = enabled
	return s
}

// WithImageRunsEnabled attaches the image-run gate (ADR-1161).
func (s *server) WithImageRunsEnabled(enabled bool) *server {
	s.imageRunsEnabled = enabled
	return s
}

// WithInteractiveImageRunsEnabled attaches the interactive image-run gate
// (ADR-1330).
func (s *server) WithInteractiveImageRunsEnabled(enabled bool) *server {
	s.interactiveImageRunsEnabled = enabled
	return s
}

// WithAppForksEnabled attaches the boot-time gate for production forks
// (ADR-732, FAAS_APP_FORKS).
func (s *server) WithAppForksEnabled(enabled bool) *server {
	s.appForksEnabled = enabled
	return s
}

// WithCrashSnapshotsEnabled attaches the boot-time gate for ADR-733 crash
// snapshots (FAAS_CRASH_SNAPSHOTS).
func (s *server) WithCrashSnapshotsEnabled(enabled bool) *server {
	s.crashSnapshotsEnabled = enabled
	return s
}

func (s *server) WithRealtimeHistoryPreviewEnabled(enabled bool) *server {
	s.realtime.HistoryPreviewEnabled = enabled
	return s
}

// WithRealtimeOccupancyPreviewEnabled serves channel occupancy (ADR-1324).
func (s *server) WithRealtimeOccupancyPreviewEnabled(enabled bool) *server {
	s.realtime.OccupancyPreviewEnabled = enabled
	return s
}

// WithRealtimeUsageEnabled serves GET /v1/usage/realtime (ADR-1323).
func (s *server) WithRealtimeUsageEnabled(enabled bool) *server {
	s.realtime.UsageEnabled = enabled
	return s
}

// WithRealtimeFairUseEnabled sends each endpoint's account connection limit
// to realtimed (ADR-1323).
func (s *server) WithRealtimeFairUseEnabled(enabled bool) *server {
	s.realtime.FairUseEnabled = enabled
	return s
}

// WithTriggerBatchDeliveryEnabled admits `delivery: batch` (ADR-1321).
func (s *server) WithTriggerBatchDeliveryEnabled(enabled bool) *server {
	s.triggerBatchDeliveryEnabled = enabled
	return s
}

func (s *server) WithGitHubDeploysAvailable(probe func(context.Context) bool) *server {
	s.githubDeploysAvailable = probe
	return s
}

// WithRuntimeConfigManager replaces the default environment-seeded manager
// with the production manager using the caller's environment seam. The
// setter keeps the existing test constructors source-compatible while making
// runtime configuration injectable in boot tests.
func (s *server) WithRuntimeConfigManager(manager *runtimeConfigManager) *server {
	if manager != nil {
		s.runtimeConfig = manager
		// Apply the bootstrap HSTS value through the same side-effect path
		// used by a later hot update. This keeps the environment fallback
		// and the durable operator override on one source of truth.
		_ = s.runtimeConfig.apply(runtimeConfigHSTS, s.runtimeConfig.Value(runtimeConfigHSTS))
		for key, def := range s.platformFlagBootstrap {
			s.runtimeConfig.seedPlatformFlag(key, def)
		}
	}
	return s
}

func (s *server) runtimeBool(key string, fallback bool) bool {
	if s.runtimeConfig == nil {
		return fallback
	}
	return s.runtimeConfig.Bool(key, fallback)
}

func (s *server) runtimeInt(key string, fallback int) int {
	if s.runtimeConfig == nil {
		return fallback
	}
	return s.runtimeConfig.Int(key, fallback)
}

func boolJSON(value bool) []byte {
	if value {
		return []byte("true")
	}
	return []byte("false")
}

// WithHostHashFunc (issue #957) attaches a stub for the env-
// classifier's host-hash seam. Production wiring does NOT call
// this method — s.hostHashFunc stays nil and runEnvClassifier
// falls through to the canonical secretbox.HashHost (cmd/apid/
// handlers_env.go). The seam exists so handlers_env_classifier
// _audit_test.go can force the silent-skip branch
// (host_hash_failed) and assert that data_upstream.classifier_failed
// fires, without touching /etc/faas/host_hash_salt on disk.
func (s *server) WithHostHashFunc(fn func(host string) (string, error)) *server {
	s.hostHashFunc = fn
	return s
}

// WithGatewaydControlURL (ADR-093) attaches the loopback URL
// apid uses to reach gatewayd-internal's control listener
// (/v1/internal/apps/{slug}/routes and /streaming-cap). Default
// http://127.0.0.1:9090 matches gatewayd-internal's default
// control bind (see pkg/gateway/control.go ControlAddr);
// a split control plane instead sets FAAS_GATEWAYD_CONTROL_FROM_REGISTRY
// and reaches a compute node's private control listener
// (ADR-20261022004500, gatewayControlURL).
func (s *server) WithGatewaydControlURL(url string) *server {
	s.gatewaydControlURL = url
	return s
}

// WithRealtimeSocket attaches the local realtimed management client. The
// socket is deliberately optional so tests and split-box control planes can
// persist endpoint state without assuming a local realtime owner.
func (s *server) WithRealtimeSocket(socket string) *server {
	if socket != "" {
		client := realtime.NewUnixClient(socket)
		s.realtime.Registrar = client
		s.realtime.Owner = managedrealtime.LocalRealtimeOwner{Client: client}
		s.realtimeClient = client
	}
	return s
}

// WithRealtimeOwner attaches the owner resolver used by public managed
// realtime operations. Production installs the leased fleet adapter when the
// persistence boundary supports it; tests can use this seam independently of
// a Unix socket.
func (s *server) WithRealtimeOwner(owner managedrealtime.RealtimeOwner) *server {
	s.realtime.Owner = owner
	return s
}

// WithInvocationCompletionWaiter attaches the process-wide completion
// fan-out used by synchronous invocation handlers. The setter preserves the
// existing server construction seams while allowing production boot to make
// the optimization optional and fail-safe.
func (s *server) WithInvocationCompletionWaiter(w *invocationCompletionWaiter) *server {
	s.invocationCompletion = w
	return s
}

// WithSpecCache attaches the in-process LRU backing the
// ?source=auto OpenAPI generation (ADR-126 / issue #975
// item #2). Production wires a *openapidiff.SpecCache from
// cmd/apid/main.go via openapidiff.NewSpecCache(); tests
// typically leave the field nil so the handler bypasses the
// cache. The subscriber (runOpenAPIDocSubscriber) flushes
// the cache per-app on either pg_notify channel —
// NotifyAppOpenAPIDocChanged and NotifyEdgeRuleChanged — so
// the entry is consistent with the on-disk doc + the
// platform-enforced rules without an explicit per-request
// freshness check.
func (s *server) WithSpecCache(cache *openapidiff.SpecCache) *server {
	s.specCache = cache
	return s
}

// WithEdgeRuleFleetRequired enables the named multi-box policy barrier.
func (s *server) WithEdgeRuleFleetRequired(required bool) *server {
	s.edgeRules.FleetRequired = required
	return s
}

// billingPortalURLFor returns the rendered URL for the customer. Empty
// template yields empty string so the handler can omitempty the field.
func (s *server) billingPortalURLFor(acct state.Account) string {
	if s.billingPortalURL == "" {
		return ""
	}
	return strings.ReplaceAll(s.billingPortalURL, "{account_id}", acct.ID)
}

// billingPortalURLForProvider returns a provider-authenticated portal session when the
// active provider supports it, falling back to the operator-configured URL
// used by the legacy Stripe path. The short timeout keeps plan-change and
// billing reads from hanging on a provider outage.
func (s *server) billingPortalURLForProvider(ctx context.Context, acct state.Account) string {
	if billingPortalWithheld(ctx) || !s.billingMode.Effective().Enabled() {
		return ""
	}
	resolved, err := s.accountForActiveBillingProvider(ctx, acct)
	if err != nil {
		s.log.Warn("billing portal identity unavailable", "account", acct.ID, "err", err)
		return s.billingPortalURLFor(acct)
	}
	acct = resolved
	if acct.ProviderCustomerID != "" {
		if provider, ok := s.billingProvider.(billing.CustomerPortalProvider); ok {
			portalCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			if portalURL, err := provider.CreateCustomerPortalSession(portalCtx, acct, ""); err == nil && portalURL != "" {
				return portalURL
			} else if err != nil {
				s.log.Warn("billing portal session unavailable", "account", acct.ID, "err", err)
			}
		}
	}
	return s.billingPortalURLFor(acct)
}

// Mailer is the slice of pkg/mail.Sender apid depends on. Kept as an
// interface so tests inject a recording stub without importing pkg/mail.
type Mailer interface {
	Send(ctx context.Context, msg Message) error
}

// Message is the cross-component email payload — mirrors pkg/mail.Message
// without the import cycle (apid stays free of pkg/mail so daemons that
// link apid don't pull the mail deps).
//
// Headers carries RFC 8058 List-Unsubscribe etc. on the
// quota-warning template (issue #246 acceptance item 4). The
// mailAdapter in cmd/apid/main.go copies them into mail.Message
// so the transport actually reaches the wire — without this the
// bulk-sender compliance work would be silently dropped at the
// adapter boundary.
//
// MessageID, when non-empty, becomes the Idempotency-Key
// (Resend) / X-Idempotency-Key (Postmark) header so a retry that
// the upstream already accepted is deduplicated inside the
// provider's replay window instead of double-charging. The
// dunning + quota-warning templates derive a stable id from
// (account_id, template, day).
type Message struct {
	To        []string
	Subject   string
	TextBody  string
	HTMLBody  string
	Headers   map[string]string
	MessageID string
}

// Notifier is the slice of pgstore behaviour apid depends on. The production
// server uses a db-backed Notifier; tests inject a no-op so they don't need a
// running Postgres.
//
// Subscribe is added in M7.5 slice 6 to wire the SSE /v1/events
// endpoint. It hands back a buffered channel of db.Notification for the
// requested channels, plus a cancel func. The noop notifier returns an
// empty stream that closes immediately.
//
// WaitFor is the Move 2 long-poll sibling used by the event-driven
// handlers (sync invoke, queueReceive). The production notifier
// delegates to db.WaitForNotification; the test noop returns
// db.ErrWaitTimeout after the timeout so test fixtures stay
// pgx-free.
type Notifier interface {
	Notify(ctx context.Context, channel, payload string) error
	Subscribe(ctx context.Context, channels []string) (<-chan db.Notification, func(), error)
	WaitFor(ctx context.Context, channel string, predicate func(payload string) bool, timeout time.Duration) (string, error)
}

type runtimeConfigRestartStatusReader interface {
	RuntimeConfigRestartStatus(ctx context.Context, appID, wakeID string) (db.RuntimeConfigRestartStatus, error)
}

func newServer(store state.Store, log *slog.Logger, domain string, notif Notifier) *server {
	return newServerWithDeps(store, log, domain, notif, "", nil, nil, nil, nil, 0, "")
}

// newServerWithDeps wires the full server surface including the M7
// stripe-webhook + mailer deps, the M7.5 githubd client (ADR-012),
// the dashboard session manager + login-token TTL, and the G6 DPA
// template path.
//
// Production (cmd/apid/main.go) calls this with env-loaded values;
// tests use the simpler newServer (no secret, noop mailer, stub
// githubd, nil sessions → ephemeral key, default 15m login TTL).
// The sign-in OAuth config (issue #419 / ADR-046) is wired
// separately via (*server).WithOAuthConfig after construction —
// same pattern as WithBillingProvider, WithOpsMetrics, etc. so the
// existing positional call sites in tests don't need editing.
func newServerWithDeps(
	store state.Store,
	log *slog.Logger,
	domain string,
	notif Notifier,
	stripeSecret string,
	mailer Mailer,
	githubd GithubdClient,
	sessions *session.Manager,
	bcaster *events.Broadcaster,
	loginTTL time.Duration,
	dpaPath string,
) *server {
	if domain == "" {
		domain = domainUnset
	}
	if notif == nil {
		notif = noopNotifier{}
	}
	if mailer == nil {
		mailer = noopMailer{}
	}
	if githubd == nil {
		githubd = stubGithubdClient{}
	}
	if sessions == nil {
		sessions, _ = session.NewEphemeralManager(7 * 24 * time.Hour)
	}
	if bcaster == nil {
		bcaster = events.New()
	}
	if loginTTL <= 0 {
		loginTTL = 15 * time.Minute
	}
	// Shared per-IP auth-failure bucket across every /v1/* route. Spec §11
	// "10/min/IP" is per-IP across the entire API surface, not per
	// (IP, endpoint) — a fresh limiter per route would let a brute-force
	// attack hit 10 attempts × N endpoints × 1 min and never trip any
	// single bucket. The Limiter is per-process; a restart resets it
	// (acceptable — gatewayd-public is the primary edge counter).
	apiAuthLimiter := middleware.NewLimiter(middleware.AuthLimitConfig{Log: log})
	// Dashboard auth surface (/login, /auth/verify) gets its own shared
	// bucket so the CountEveryAttempt sentinel on /login doesn't bleed
	// 200s into the API's 401-counter.
	dashboardAuthLimiter := middleware.NewLimiter(middleware.AuthLimitConfig{Log: log})
	// CLI auth surface (spec §2.2). Two buckets:
	//   * cliAuthLimiter      — anonymous /v1/cli-auth/* (mint + exchange)
	//   * cliAuthSubmitLimiter — POST /cli-auth from the dashboard form
	// The submit bucket is separate from dashboardAuthLimiter so a
	// customer retrying `faas login` from a shared NAT doesn't burn the
	// 10/min/IP budget the magic-link /login uses (review finding S2;
	// the same user can hit both surfaces).
	cliAuthLimiter := middleware.NewLimiter(middleware.AuthLimitConfig{Log: log})
	cliAuthSubmitLimiter := middleware.NewLimiter(middleware.AuthLimitConfig{Log: log})
	connectPageLimiter := middleware.NewLimiter(middleware.AuthLimitConfig{Log: log, MaxFailures: api.TenantConnectionPageMissesPerMinute})
	connectReturnLimiter := middleware.NewLimiter(middleware.AuthLimitConfig{Log: log, MaxFailures: api.TenantConnectionPageMissesPerMinute})
	// PR #83 review #14: /dashboard/account/export is expensive
	// (≥7 PG queries + JSON encode) and lives behind sessionAuth,
	// not /v1/* auth — so it needs its own per-IP bucket separate
	// from the dashboard auth bucket. 3 / minute / IP is generous
	// for a human customer clicking "Download"; high enough that
	// one legitimate refresh + retry isn't 429'd.
	dashboardExportLimiter := middleware.NewLimiter(middleware.AuthLimitConfig{
		Log:           log,
		Window:        time.Minute,
		MaxFailures:   3,
		CountStatuses: []int{middleware.CountEveryAttempt},
	})
	domainCreateLimiter := middleware.NewLimiter(middleware.AuthLimitConfig{
		Log:           log,
		Window:        time.Minute,
		MaxFailures:   10,
		CountStatuses: []int{middleware.CountEveryAttempt},
	})
	// IAM-4 (ADR-035): the auth audit seam. Wired here so handlers
	// can call s.audit.Emit(...) without a per-request nil check.
	// ops is passed in via WithOpsMetrics after this returns; until
	// then audit.ops is nil and Emit silently skips the counter
	// increment (the production caller always sets ops before
	// serving traffic; tests can call WithOpsMetrics to opt in).
	//
	// The same auditor is the source of the inner *audit.Auditor
	// that powers reconcileSvc (PR-G, repo decomposition Phase 5).
	// Constructing a temporary here lets the field initializer below
	// pass the inner Auditor into buildReconcileService — the
	// resulting reconcile rows carry actor="apid" in events.actor.
	aud := newAuditor(store, log, nil)
	s := &server{
		cohortWake:             make(chan struct{}, 1),
		devBridgeObserver:      devbridge.NewObserver(api.DevBridgeObservedSessions, api.DevBridgeInspectionRecords, api.DevBridgeInspectionPathBytes),
		store:                  store,
		log:                    log,
		domain:                 domain,
		cliAuthURLBase:         defaultCLIAuthURLBase,
		notif:                  notif,
		stripeWebhookSecret:    stripeSecret,
		mailer:                 mailer,
		githubd:                githubd,
		githubDeploysAvailable: func(context.Context) bool { return false },
		cloneDataPointSettle:   projectEnvironmentCloneDataPointSettle,
		events:                 bcaster,
		bindingKeyFn:           func() []byte { return sessions.BindingKey() },
		sessions:               sessions,
		loginTTL:               loginTTL,
		dpaPath:                dpaPath,
		apiAuthLimiter:         apiAuthLimiter,
		dashboardAuthLimiter:   dashboardAuthLimiter,
		cliAuthLimiter:         cliAuthLimiter,
		cliAuthSubmitLimiter:   cliAuthSubmitLimiter,
		connectPageLimiter:     connectPageLimiter,
		connectReturnLimiter:   connectReturnLimiter,
		dashboardExportLimiter: dashboardExportLimiter,
		securityMail:           newSecurityMailLimiter(),
		signups:                newSignupNetworkLimiter(),
		loginFailures:          newLoginFailureLimiter(),
		resetMail:              newBackgroundWork(api.PasswordResetMailInFlightMax),
		apiRequests:            newAPIRequestBudget(),
		inboundWebhookAccepts:  newAPIRequestBudget(),
		domainCreateLimiter:    domainCreateLimiter,
		audit:                  aud,
		runtimeConfig:          newRuntimeConfigManager(nil),
		// Unit tests exercise the workflow engine by default. Production
		// overwrites this from FAAS_WORKFLOWS_ENABLED before serving.
		workflowRuntimeEnabled: true,
		// Disposable execution admission is intentionally opt-in. Production
		// overwrites this from FAAS_EXECUTION_API_ENABLED after the host
		// scheduler and VM isolation path have been installed.
		executionAPIEnabled: false,
		// Deployment-attached task admission is independently opt-in until
		// the scheduler and app-runtime isolation path are qualified together.
		appTaskAPIEnabled: false,
		// pkg/auth.Middleware backs the s.requireMFA + s.requireScope
		// facade (cmd/apid/auth_facade.go). The auditor's Emit is
		// nil-safe so the auth.mfa_gate_hit audit row fires when the
		// auditor is wired; nil in tests disables the row. The Limiter
		// is the shared apiAuthLimiter that backs s.authLimited (the
		// API surface-level per-IP bucket per spec §11 10/min/IP).
		// ADR-044.
		totp: newTOTPGuard(),
		authMw: authmw.New(
			storeAsAuthenticator(store),
			sessions,
			storeAsSessionLookup(store),
			auditorAsAuthAuditor(newAuditor(store, log, nil)),
			log,
			apiAuthLimiter,
			// IAM-hardening-mega-PR (ADR-076): hand the auth
			// middleware the same 32-byte key bytes the session
			// AEAD uses so the binding-hash cross-check keys off
			// the host secret. Closure pulls a fresh copy on each
			// miss (the AEAD-owned key never escapes session.Manager
			// past the constructor; we read via Manager.BindingKey).
			func() []byte { return sessions.BindingKey() },
		),
		// Issue #190 / IAM-6 / ADR-061, PR 4: org resolver backs
		// s.loadOrg (cmd/apid/auth_facade.go). Wraps the same
		// pkg/state.Store the rest of the daemon uses; PR 7 may
		// add a small LRU cache here when admission pressure
		// makes the per-request SELECT hot.
		//
		// nil when store is nil — a handful of legacy tests
		// (TestStatusJSONHandlerNoPrometheusURL and friends)
		// construct a server with no store to exercise degraded
		// paths. s.loadOrg treats a nil resolver as pass-through
		// (cmd/apid/auth_facade.go::loadOrg), so LoadOrg is
		// inert for those tests — no DB call attempted.
		orgResolver:      maybeStoreBackedResolver(store),
		googleIDVerifier: newGoogleIDTokenVerifier(log),
		// oauthConfig (issue #419 / ADR-046) is left at the
		// zero value here (both providers Disabled); production
		// wires the env-resolved config via (*server).WithOAuthConfig
		// from cmd/apid/main.go, mirroring the With* setter pattern
		// used by WithBillingProvider / WithOpsMetrics so existing
		// positional callers in tests don't need editing.
		//
		// reconcileSvc (PR-G, repo decomposition Phase 5) shares
		// the apid-side *audit.Auditor constructed above. The same
		// store powers both apid audit rows and reconcile audit
		// rows, and they carry the same actor="apid" so dashboards
		// can group by source. Pre-PR-G callers used
		// store.ApplyProjectPlan directly; post-PR-G every
		// workload-mutating path goes through Service.Reconcile.
		reconcileSvc: buildReconcileService(store, aud.pkgAuditor(), log),
		// IAM-5 (issue #189): rotation grace-window cache. 60 s
		// TTL bounds the admin-update propagation latency; the
		// invalidate-on-write path closes the loop. nil in
		// legacy tests that pre-date the cache — the rotateKey
		// handler falls back to the store directly.
		graceWindowCache: newGraceWindowCache(),
	}
	s.authMw.MandatoryMFA = s.isOperator
	// Issue #270 / ADR-101 / PR-A: build the OIDC exchange
	// handler after the struct is wired so the handler can read
	// the apiAuthLimiter / audit / store / log / sessions
	// already on s. The handler is anonymous (no session
	// required); the route is mounted via middleware.AuthLimit
	// (no requireX chain) in cmd/apid/server.go:870 below.
	s.oidcHandler = s.buildOIDCHandler()
	s.durable.Host = durableHost{s}
	s.object.Host = objectHost{s}
	// ADR-20261104140058: a person decides an agent's approval request on the
	// session-authenticated /cli-auth surface.
	s.authMw.ApprovalReviewURL = s.agentApprovalReviewURL
	// ADR-20261112080601: record how to reverse each agent write.
	s.agentUndo = s.agentUndoEngine()
	s.wireAgentUndo(s.agentUndo)
	// ADR-20261213183141: cap an agent connection's writes and pause one
	// that keeps failing.
	s.wireAgentGuard()
	s.authMw.HostingAutomationEnabled = func() bool { return (hostingHost{s}).HostingEnabled() && (hostingHost{s}).HostingAutomationEnabled() }
	s.hosting.Host = hostingHost{s}
	s.hosting.OIDCVerifier = oidc.NewVerifier(s.log)
	s.authMw.HostingOIDCEnabled = func() bool {
		return (hostingHost{s}).HostingOIDCEnabled() && (hostingHost{s}).HostingDurableRoutingEnabled()
	}
	s.object.InventoryWake = make(chan struct{}, 1)
	s.operation.Host = operationHost{s}
	s.operation.SchedulesReleased = func(accountID string) bool {
		return s.platformFlagOr(platformflags.OperationSchedules, platformflags.Subject{AccountID: accountID}, api.OperationSchedulesEnabled(accountID))
	}
	s.operation.ChildrenReleased = func(accountID string) bool {
		return s.platformFlagOr(platformflags.OperationChildren, platformflags.Subject{AccountID: accountID}, api.OperationChildrenEnabled(accountID))
	}
	s.productControl.Host = operationHost{s}
	s.wireProductControlRelease()
	s.productControl.StartOperation = s.operation.StartProductOperation
	s.productControl.AuthOrigin = s.productAuthOrigin
	s.productControl.OwnerSessions = func() *session.Manager { return s.sessions }
	s.productControl.OwnerRender = s.renderProductOwner
	s.productControl.OperationDoctor = s.operation.ObserveProductDefinitionDoctor
	s.productControl.ExportInvoice = s.statementInvoices.ExportProductStatement
	s.productControl.ReviewInvoice = s.statementInvoices.ReviewProductStatementExport
	s.productControl.ConfirmInvoice = s.statementInvoices.ConfirmProductStatementExport
	s.productControl.ReviewInvoiceIssue = s.statementInvoices.ReviewProductPaddleInvoiceIssue
	s.productControl.IssueInvoice = s.statementInvoices.IssueProductPaddleInvoice
	s.productControl.ReviewStripeInvoiceReminder = s.statementInvoices.ReviewProductStripeInvoiceReminder
	s.productControl.SendStripeInvoiceReminder = s.statementInvoices.SendProductStripeInvoiceReminder
	s.productControl.ReviewStripeDraftSend = s.statementInvoices.ReviewProductStripeDraftSend
	s.productControl.ReviewStripeInvoiceSend = s.statementInvoices.ReviewProductStripeInvoiceSend
	s.productControl.SendStripeInvoice = s.statementInvoices.SendProductStripeInvoice
	s.productControl.CheckStripeInvoiceSend = s.statementInvoices.CheckProductStripeInvoiceSend
	s.productControl.RefreshInvoicePayment = s.statementInvoices.RefreshProductInvoicePayment
	s.productControl.RefreshHeldInvoicePayment = s.statementInvoices.RefreshProductHeldInvoicePayment
	s.productControl.InvoiceExport = s.statementInvoices.GetProductStatementExport
	s.productControl.DocumentInvoice = s.statementInvoices.ProductStatementInvoice
	s.productControl.ExportCreditNote = s.statementInvoices.ExportProductCreditNote
	s.productControl.CreditNoteExport = s.statementInvoices.GetProductCreditNoteExport
	s.productControl.DocumentCreditNote = s.statementInvoices.ProductCreditNote
	s.productControl.BillingDetails = s.statementInvoices.PaddleBillingDetails
	s.productControl.PutBillingDetails = s.statementInvoices.PutPaddleBillingDetails
	s.productControl.PlanPricingEnabled = func() bool { return s.runtimeBool(runtimeConfigProductControlPlanPricing, false) }
	s.productControl.UsagePricingEnabled = func() bool { return s.runtimeBool(runtimeConfigProductControlUsagePricing, false) }
	s.productControl.SignupEnabled = func() bool { return s.runtimeBool(runtimeConfigProductControlSignup, false) }
	s.productControl.CustomerMCPEnabled = func() bool { return s.runtimeBool(runtimeConfigProductControlCustomerMCP, false) }
	s.productControl.SignupCustomer = s.statementInvoices.SignupCustomer
	s.productControl.PaymentMethod = s.statementInvoices.StripePaymentMethod
	s.productControl.PaymentMethodCheckout = s.statementInvoices.StripeSetupCheckout
	s.productControl.CompletePaymentMethod = s.statementInvoices.CompleteStripeSetup
	s.dataRepair.Host = operationHost{s}
	s.edgeRules.Host = edgeRulesHost{s}
	s.edgeRules.SettingCheck = s.edgeRuleSettingsProblem
	s.edgeRules.AuthorizeApp = s.authorizeNamedApp
	s.edgeRules.SealHeaderValue = sealEdgeRuleHeaderValue
	s.edgeRules.EnvironmentPolicyHost = s.environmentPolicyHost
	s.edgeRules.RouteSplitGuard = s.routeSplitRuleProblem
	s.edgeRules.EmergencyRules = s.wafEmergencyRuleSet
	s.edgeRules.StoredEmergencyRules = s.configuredWAFEmergencyRuleSet
	s.profileCaptures.Host = profileCaptureHost{s}
	s.queueLeases.Host = queueLeasesHost{s}
	s.queueLeases.Waiters = &queueleases.WaiterSlots{}
	s.realtime.Host = realtimeHost{s}
	s.realtime.AuthLimiter = s.apiAuthLimiter
	s.realtime.DrainWake = make(chan struct{}, 1)
	s.appEvents.Host = appEventsHost{s}
	s.gregaleModels.Host = gregaleModelsHost{s}
	s.gregaleModels.Enabled = func(acct state.Account) bool {
		return s.platformFlagEnabled(platformflags.GregaleModels, acct)
	}
	s.outboundAI.Host = outboundAIHost{s}
	s.outboundAI.FallbackAnalysisEnabled = func(acct state.Account) bool {
		return s.platformFlagEnabled(platformflags.AIGatewayFallbackAnalysis, acct)
	}
	s.outboundAI.TrialsEnabled = func(acct state.Account) bool {
		return s.platformFlagEnabled(platformflags.AIGatewaySimulatedToolTrials, acct)
	}
	s.outboundAI.PlanningEnabled = func(acct state.Account) bool {
		return s.platformFlagEnabled(platformflags.AIGatewayCanaryPlanning, acct)
	}
	s.outboundAI.QualityCostEnabled = func(acct state.Account) bool {
		return s.platformFlagEnabled(platformflags.AIGatewayCostPerQualityPass, acct)
	}
	s.outboundAI.AgentChecksEnabled = func(acct state.Account) bool {
		return s.platformFlagEnabled(platformflags.AIGatewayAgentRehearsals, acct)
	}
	s.outboundAI.RolloutsEnabled = func(acct state.Account) bool {
		return s.platformFlagEnabled(platformflags.AIGatewayTaskCanaries, acct) && s.platformFlagEnabled(platformflags.AIGateway, acct) && outbound.AIGatewayEntitled(acct.Plan)
	}
	s.outboundAI.TasksEnabled = func(acct state.Account) bool {
		return s.platformFlagEnabled(platformflags.AIGatewayTaskOutcomes, acct) &&
			s.platformFlagEnabled(platformflags.AIGateway, acct) && outbound.AIGatewayEntitled(acct.Plan)
	}
	s.outboundAI.DevelopmentEnabled = func(acct state.Account) bool {
		return s.platformFlagEnabled(platformflags.AIGatewayDevCredentialsAndCI, acct) && s.platformFlagEnabled(platformflags.AIGateway, acct) &&
			(acct.Plan == api.PlanFree || outbound.AIGatewayEntitled(acct.Plan))
	}
	s.outboundAI.ComparisonsEnabled = func(acct state.Account) bool {
		return s.platformFlagEnabled(platformflags.AIGatewayModelComparisons, acct)
	}
	s.statementInvoices.Host = statementInvoicesHost{s}
	s.statementInvoices.ProductControlEnabled = s.productControlFor
	s.billingRuns.Host = billingRunsHost{s}
	s.billingSync.Host = billingSyncHost{s}
	s.consumerBilling.Host = consumerBillingHost{s}
	s.consumerCredits.Host = consumerCreditsHost{s}
	s.consumerControls.Host = consumerControlsHost{s}
	s.consumerSignup.Host = consumerSignupHost{s}
	// Tenant upgrade links use their own key from the same secret
	// (ADR-20261219084814 §4).
	if s.sessions != nil {
		if key, err := tenantplans.UpgradeKey(s.sessions.BindingKey()); err == nil {
			s.tenantPlans.UpgradeKey = key
		}
	}
	// Upgrade links are signed with a key derived from the session binding
	// key (ADR-20261124094745); without it no link is minted.
	if s.sessions != nil {
		if key, err := consumersignup.UpgradeKey(s.sessions.BindingKey()); err == nil {
			s.consumerSignup.UpgradeKey = key
		}
	}
	s.consumerCreds.Host = consumerCredsHost{s}
	s.consumerCreds.Recipient = consumerRecipient
	// Credentials page links use their own key from the same secret.
	if s.sessions != nil {
		if key, err := consumercreds.LinkKey(s.sessions.BindingKey()); err == nil {
			s.consumerCreds.LinkKey = key
		}
	}
	s.consumerTeam.Host = consumerTeamHost{s}
	// Team page links use their own key from the same secret.
	if s.sessions != nil {
		if key, err := consumerteam.LinkKey(s.sessions.BindingKey()); err == nil {
			s.consumerTeam.LinkKey = key
		}
	}
	s.claim.Host = claimHost{s}
	s.tenantPlans.Host = tenantPlansHost{s}
	s.agentOffers.Host = agentOffersHost{s}
	s.customers.Host = customersHost{s}
	s.outreach.Host = outreachHost{s}
	s.authCustomers.Host = authCustomersHost{s}
	s.serviceMap.Host = serviceMapHost{s}
	s.serviceMap.Released = func(r *http.Request, acct state.Account) bool {
		return s.platformFlagOr(platformflags.ServiceMap, flagSubject(r, acct), s.serviceMap.Enabled)
	}
	s.platformFlagAdmin.Host = platformFlagAdminHost{s}
	s.logSearch.Host = logSearchHost{s}
	s.logReads = logsearch.NewReadLimiter(api.LogReadsInFlightPerAccount, api.LogReadsInFlightMax, api.LogReadSlotWait)
	s.dashboards.Host = dashboardsHost{s}
	s.dashboards.Reads = dashboards.NewReadSlots(api.DashboardDataReadsPerAccount)
	s.incidents.Host = incidentsHost{s}
	s.previews.Host = previewsHost{s}
	s.realtime.PreviewReleased = func(r *http.Request, acct state.Account, flagKey string, legacy bool) bool {
		return s.platformFlagOr(flagKey, flagSubject(r, acct), legacy)
	}
	s.realtime.EndpointPreviews = s.realtimeEndpointPreviews
	s.realtime.RealtimeReleased = s.realtimeReleased
	// ADR-120: wire the package-level appsDomainFunc seam (declared at
	// cmd/apid/dns_probes.go:125) to the server's apps base domain so
	// checkPointsToGregale has the configured Gregale apex in
	// production. Tests inject a constant via the same var (see
	// cmd/apid/dns_probes_test.go:24-38); that assignment is reverted
	// in t.Cleanup, so the production wire below wins on every real
	// daemon start (the var is reset to the server's domain, not the
	// empty default).
	appsDomainFunc = func() string { return s.domain }
	s.wireHoneytokens()
	return s
}

// noopMailer drops every email. Default when the daemon hasn't wired a
// real transport (gap G4 — the M7 PR uses this everywhere).
type noopMailer struct{}

func (noopMailer) Send(_ context.Context, _ Message) error { return nil }

// noopNotifier is the test/dev default; production wires pkg/db.Notify.
type noopNotifier struct{}

func (noopNotifier) Notify(_ context.Context, _, _ string) error { return nil }

// Subscribe returns a closed channel immediately. The noop notifier
// is the test/dev default; the SSE handler sees an EOF right away
// and exits cleanly.
func (noopNotifier) Subscribe(_ context.Context, _ []string) (<-chan db.Notification, func(), error) {
	ch := make(chan db.Notification)
	close(ch)
	return ch, func() {}, nil
}

// WaitFor is the Move 2 long-poll sibling for the noop notifier. Returns
// db.ErrWaitTimeout after the timeout so test fixtures can exercise
// the "no event during the wait" path without a real Postgres. The
// SetWaitForPayload hook (cmd/apid/handlers_ext.go) lets tests
// pre-queue a successful payload before the handler lands.
func (noopNotifier) WaitFor(_ context.Context, _ string, _ func(payload string) bool, _ time.Duration) (string, error) {
	return "", db.ErrWaitTimeout
}

// handler builds the full Appendix A route table (Go 1.22 method+wildcard).
// New routes append here; do not introduce per-feature sub-muxes.
func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	s.salesRoutes(mux)
	s.registerCustomerSupportRoutes(mux)

	// Company project operations registered only under /v1/projects/{slug}
	// (apps/projects review 2026-11-10, P1); see orgProjectMirror.
	var orgProjectInner http.Handler
	projectMirror := orgProjectMirror(func() http.Handler { return orgProjectInner })
	mux.Handle(orgProjectMirrorPattern, projectMirror)
	for _, name := range orgProjectReleaseSetNames {
		mux.Handle("GET "+orgProjectMirrorPattern+"environments/{environment}/release-sets/"+name, projectMirror)
	}
	// Company storage operations registered only under /v1/apps/{slug}
	// (object storage audit OS-4); see orgObjectMirror.
	for _, pattern := range []string{orgBucketMirrorPattern, orgUploadRoutesMirrorPattern, orgUploadRouteMirrorPattern} {
		mux.Handle(pattern, orgObjectMirror(func() http.Handler { return orgProjectInner }))
	}
	s.registerProductControl(mux)
	s.registerInternalCI(mux)
	s.registerInternalCIRuntime(mux)
	// Fixed-executor internal preview; see docs/data-repair.md. These routes
	// stay outside the public SDK contract until native qualification.
	mux.HandleFunc("GET /v1/apps/{slug}/data-repair/review", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.dataRepair.Review))))
	mux.HandleFunc("GET /v1/apps/{slug}/data-repair/sources", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.dataRepair.Sources))))
	mux.HandleFunc("GET /v1/apps/{slug}/data-repair/doctor", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.dataRepair.Doctor))))
	mux.HandleFunc("GET /v1/apps/{slug}/data-repair/sources/{id}/history", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.dataRepair.History))))
	mux.HandleFunc("GET /v1/apps/{slug}/data-repair/sources/{id}/plans/{plan}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.dataRepair.HistoryPlan))))
	mux.HandleFunc("POST /v1/apps/{slug}/data-repair/sources/{id}/plans/{plan}/verify", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.requireSameOrigin(s.dataRepair.HistoryVerify)))))
	mux.HandleFunc("GET /v1/apps/{slug}/data-repair/source-scopes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.dataRepair.SourceScopes))))
	mux.HandleFunc("GET /v1/apps/{slug}/data-repair/{asset}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.dataRepair.Review))))
	mux.HandleFunc("POST /v1/apps/{slug}/data-repair/operations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireSameOrigin(s.dataRepair.Create)))))
	mux.HandleFunc("GET /v1/apps/{slug}/data-repair/operations/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.dataRepair.Get))))
	mux.HandleFunc("POST /v1/apps/{slug}/data-repair/operations/{id}/validate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.requireSameOrigin(s.dataRepair.Validate)))))
	mux.HandleFunc("POST /v1/apps/{slug}/data-repair/operations/{id}/verify", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.requireSameOrigin(s.dataRepair.Verify)))))
	mux.HandleFunc("POST /v1/apps/{slug}/data-repair/operations/{id}/replace", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireSameOrigin(s.dataRepair.Replace)))))
	mux.HandleFunc("POST /v1/apps/{slug}/data-repair/operations/{id}/resolve", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireSameOrigin(s.dataRepair.Resolve)))))
	mux.HandleFunc("POST /v1/apps/{slug}/data-repair/operations/{id}/{action}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireSameOrigin(s.dataRepair.Action)))))
	mux.HandleFunc("POST /integrations/slack/issues/{app_id}", s.issueSlackInteractionHandler)
	mux.HandleFunc("POST /integrations/slack/actions", s.issueSlackManagedActions)
	mux.HandleFunc("POST /integrations/slack/events", s.issueSlackManagedEvents)
	mux.HandleFunc("GET /v1/apps/{slug}/operational-summary", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAppOperationalSummary))))
	mux.HandleFunc("GET /v1/apps/{slug}/bindings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAppBindingInventory))))
	mux.HandleFunc("GET /v1/apps/{slug}/postgres-bindings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.listAppPostgresBindings))))
	mux.HandleFunc("GET /v1/apps/{slug}/bindings/services/{service}/explanation", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.explainAppServiceBinding))))

	// Internal static hosting remains default-off and operator-only. The
	// handler repeats the gate so direct invocation cannot bypass it.
	mux.HandleFunc("GET /v1/internal/hosting/capabilities", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.requireOperator(s.hosting.Capabilities)))))
	mux.HandleFunc("GET /v1/internal/hosting/usage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.requireOperator(s.hosting.Usage)))))
	mux.HandleFunc("GET /v1/internal/hosting/sites/{site}/previews", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.requireOperator(s.hosting.ListPreviews)))))
	mux.HandleFunc("GET /v1/internal/hosting/sites/{site}/preview-capacity", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.requireOperator(s.hosting.PreviewCapacity))))
	mux.HandleFunc("GET /v1/internal/hosting/sites/{site}/runs", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.requireOperator(s.hosting.ListActivity))))
	mux.HandleFunc("POST /v1/internal/hosting/sites/{site}/ci-setup", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.requireOperator(s.hosting.PrepareCISetup))))
	mux.HandleFunc("GET /v1/internal/hosting/sites/{site}/diagnostics", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.requireOperator(s.hosting.GetDiagnostics))))
	mux.HandleFunc("GET /v1/internal/hosting/sites/{site}/cleanup", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.requireOperator(s.hosting.GetCleanupPlan))))
	mux.HandleFunc("PUT /v1/internal/hosting/sites/{site}/retention", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireOperator(s.hosting.SetRetentionPolicy))))
	mux.Handle("POST /v1/internal/hosting/oidc/exchange", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.hosting.ExchangeOIDC)))
	mux.HandleFunc("GET /v1/internal/hosting/sites/{site}/oidc-trusts", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.requireOperator(s.hosting.ListOIDCTrusts))))
	mux.HandleFunc("POST /v1/internal/hosting/sites/{site}/oidc-trusts", s.authLimited(s.requireAdminCredentialMutation(s.hosting.CreateOIDCTrust)))
	mux.HandleFunc("DELETE /v1/internal/hosting/sites/{site}/oidc-trusts/{trust}", s.authLimited(s.requireAdminCredentialMutation(s.hosting.RevokeOIDCTrust)))
	mux.HandleFunc("GET /v1/internal/hosting/sites/{site}/automation-credentials", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.requireOperator(s.hosting.ListAutomationCredentials))))
	mux.HandleFunc("POST /v1/internal/hosting/sites/{site}/automation-credentials", s.authLimited(s.requireAdminCredentialMutation(s.hosting.CreateAutomationCredential)))
	mux.HandleFunc("DELETE /v1/internal/hosting/sites/{site}/automation-credentials/{credential}", s.authLimited(s.requireAdminCredentialMutation(s.hosting.RevokeAutomationCredential)))
	mux.HandleFunc("POST /v1/internal/hosting/sites/{site}/ci/{run}/cancel", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireOperator(s.hosting.CancelCIRun))))
	mux.HandleFunc("PUT /v1/internal/hosting/sites/{site}/ci/{run}", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireOperator(s.hosting.CreateCIRun))))
	mux.HandleFunc("GET /v1/internal/hosting/sites/{site}/ci/{run}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.requireOperator(s.hosting.GetCIRun))))
	mux.HandleFunc("POST /v1/internal/hosting/sites/{site}/ci/{run}/preview", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireOperator(s.hosting.CreateCIPreview))))
	mux.HandleFunc("GET /v1/internal/hosting/sites/{site}/history", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.requireOperator(s.hosting.ListHistory)))))
	mux.HandleFunc("POST /v1/internal/hosting/sites/{site}/previews", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireOperator(s.hosting.RequirePreviews(s.idempotent(s.hosting.CreatePreview)))))))
	mux.HandleFunc("DELETE /v1/internal/hosting/sites/{site}/previews/{preview}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireOperator(s.hosting.RequirePreviews(s.idempotent(s.hosting.RevokePreview)))))))
	mux.HandleFunc("GET /v1/internal/hosting/sites/{site}/domains", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.requireOperator(s.hosting.ListDomains)))))
	mux.HandleFunc("POST /v1/internal/hosting/sites/{site}/domains", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireOperator(s.hosting.RequireDomains(s.idempotent(s.hosting.CreateDomain)))))))
	mux.HandleFunc("DELETE /v1/internal/hosting/sites/{site}/domains/{domain}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireOperator(s.hosting.RequireDomains(s.idempotent(s.hosting.DeleteDomain)))))))
	mux.HandleFunc("POST /v1/internal/hosting/sites/{site}/domains/{domain}/recover", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireOperator(s.hosting.RequireDomains(s.idempotent(s.hosting.RecoverDomain)))))))
	mux.HandleFunc("GET /v1/internal/hosting/sites", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.requireOperator(s.hosting.ListSites)))))
	mux.HandleFunc("POST /v1/internal/hosting/sites", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireOperator(s.hosting.Require(s.idempotent(s.hosting.CreateSite)))))))
	mux.HandleFunc("GET /v1/internal/hosting/sites/{site}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.requireOperator(s.hosting.GetSite)))))
	mux.HandleFunc("GET /v1/internal/hosting/sites/{site}/status", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.requireOperator(s.hosting.GetStatus)))))
	mux.HandleFunc("GET /v1/internal/hosting/sites/{site}/traffic", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.requireOperator(s.hosting.GetTraffic)))))
	mux.HandleFunc("DELETE /v1/internal/hosting/sites/{site}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireOperator(s.hosting.DeleteSite)))))
	mux.HandleFunc("PUT /v1/internal/hosting/sites/{site}/suspension", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireOperator(s.hosting.Require(s.idempotent(s.hosting.SetSuspended)))))))
	mux.HandleFunc("GET /v1/internal/hosting/sites/{site}/releases", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.requireOperator(s.hosting.ListReleases)))))
	mux.HandleFunc("POST /v1/internal/hosting/sites/{site}/releases", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireOperator(s.hosting.RequireReleaseProvenance(s.idempotent(s.hosting.CreateRelease)))))))
	mux.HandleFunc("POST /v1/internal/hosting/sites/{site}/releases/{release}/uploads", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireOperator(s.hosting.Uploads)))))
	mux.HandleFunc("POST /v1/internal/hosting/sites/{site}/releases/{release}/finalize", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireOperator(s.hosting.Finalize)))))
	mux.HandleFunc("POST /v1/internal/hosting/sites/{site}/promotions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireOperator(s.hosting.Require(s.idempotent(s.hosting.Promote)))))))
	mux.HandleFunc("DELETE /v1/internal/hosting/sites/{site}/releases/{release}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireOperator(s.hosting.Retire)))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageListSurface...)(s.object.ListBuckets))))
	mux.HandleFunc("GET /v1/apps/{slug}/upload-routes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageListSurface...)(s.object.ListObjectUploadRoutes))))
	mux.HandleFunc("POST /v1/apps/{slug}/upload-routes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.CreateObjectUploadRoute))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/upload-routes/{route}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.DeleteObjectUploadRoute))))
	mux.HandleFunc("POST /v1/apps/{slug}/buckets", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.CreateBucket))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/buckets/{bucket}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.DeleteBucket))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/access-grants", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.ListBucketAccessGrants))))
	mux.HandleFunc("PUT /v1/apps/{slug}/buckets/{bucket}/access-grants/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.SetBucketAccessGrant))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/buckets/{bucket}/access-grants/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.DeleteBucketAccessGrant))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/s3-credentials", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.ListObjectS3Credentials))))
	mux.HandleFunc("POST /v1/apps/{slug}/buckets/{bucket}/s3-credentials", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.CreateObjectS3Credential))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/buckets/{bucket}/s3-credentials/{credential}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.RevokeObjectS3Credential))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/s3-credentials/{credential}/copy-sources", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.ListObjectS3CopySources))))
	mux.HandleFunc("PUT /v1/apps/{slug}/buckets/{bucket}/s3-credentials/{credential}/copy-sources/{source}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.SetObjectS3CopySource))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/buckets/{bucket}/s3-credentials/{credential}/copy-sources/{source}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.DeleteObjectS3CopySource))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/compute-bindings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageBindingReadSurface...)(s.object.ListObjectStorageComputeBindings))))
	mux.HandleFunc("POST /v1/apps/{slug}/buckets/{bucket}/compute-bindings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.CreateObjectStorageComputeBinding))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/buckets/{bucket}/compute-bindings/{binding}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.DeleteObjectStorageComputeBinding))))
	mux.HandleFunc("POST /v1/apps/{slug}/buckets/{bucket}/compute-bindings/{binding}/rotate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.RotateObjectStorageComputeBinding))))
	mux.HandleFunc("POST /v1/apps/{slug}/buckets/{bucket}/compute-bindings/{binding}/keyless", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.ConvertObjectStorageComputeBindingToKeyless))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/upload-capacity", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageWriteSurface...)(s.object.GetObjectBucketUploadCapacity))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/objects", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageReadSurface...)(s.object.ListBucketObjects))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/objects/checksum", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageReadSurface...)(s.object.GetBucketObjectSyncChecksum))))
	mux.HandleFunc("POST /v1/apps/{slug}/buckets/{bucket}/objects/sync-head", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageReadSurface...)(s.object.BatchBucketObjectSyncHead))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/buckets/{bucket}/objects", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageWriteSurface...)(s.object.DeleteBucketObject))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/objects/versions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageReadSurface...)(s.object.ListBucketObjectVersions))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/buckets/{bucket}/objects/versions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageWriteSurface...)(s.object.DeleteBucketObjectVersion))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/objects/tags", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageReadSurface...)(s.object.ObjectBucketTags))))
	mux.HandleFunc("PUT /v1/apps/{slug}/buckets/{bucket}/objects/tags", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageWriteSurface...)(s.object.ObjectBucketTags))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/buckets/{bucket}/objects/tags", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageWriteSurface...)(s.object.ObjectBucketTags))))
	mux.HandleFunc("POST /v1/apps/{slug}/buckets/{bucket}/objects/deletions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageWriteSurface...)(s.object.CreateObjectDeletion))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/objects/deletions/{deletion}", s.authLimited(s.requireScope(api.ScopesStorageWriteSurface...)(s.object.GetObjectDeletion)))
	mux.HandleFunc("POST /v1/apps/{slug}/buckets/{bucket}/download-plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageReadSurface...)(s.object.PlanBucketObjectDownload))))
	mux.HandleFunc("POST /v1/apps/{slug}/buckets/{bucket}/download-plan/parts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageReadSurface...)(s.object.SignBucketDownloadParts))))
	mux.HandleFunc("POST /v1/apps/{slug}/buckets/{bucket}/download-plan/parts/release", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageReadSurface...)(s.object.ReleaseBucketDownloadParts))))
	mux.HandleFunc("POST /v1/apps/{slug}/buckets/{bucket}/signed-url", s.authLimited(s.requireMFA(s.requireScope(api.ScopeAdmin, api.ScopeStorageRead, api.ScopeStorageWrite)(s.object.SignBucketObject))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/encryption-capabilities", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageWriteSurface...)(s.object.GetObjectBucketEncryptionCapabilities))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/versioning", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.GetObjectBucketVersioning))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/object-lock-capabilities", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.GetObjectBucketObjectLockCapabilities))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/object-lock", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.GetObjectBucketObjectLock))))
	mux.HandleFunc("PUT /v1/apps/{slug}/buckets/{bucket}/object-lock", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.PutObjectBucketObjectLock))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/objects/protection/retention", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.ObjectVersionRetention))))
	mux.HandleFunc("PUT /v1/apps/{slug}/buckets/{bucket}/objects/protection/retention", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.ObjectVersionRetention))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/objects/protection/legal-hold", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.ObjectVersionLegalHold))))
	mux.HandleFunc("PUT /v1/apps/{slug}/buckets/{bucket}/objects/protection/legal-hold", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.ObjectVersionLegalHold))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/protection-operations/{operation}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.GetVersionProtectionOperation))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/encryption", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.GetObjectBucketEncryption))))
	mux.HandleFunc("PUT /v1/apps/{slug}/buckets/{bucket}/encryption", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.PutObjectBucketEncryption))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/buckets/{bucket}/encryption", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.DeleteObjectBucketEncryption))))
	mux.HandleFunc("PUT /v1/apps/{slug}/buckets/{bucket}/versioning", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.PutObjectBucketVersioning))))
	// ADR-20261025202805: customer bucket CORS, behind the bucket-cors capability.
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/cors", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.GetObjectBucketCORS))))
	mux.HandleFunc("PUT /v1/apps/{slug}/buckets/{bucket}/cors", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.PutObjectBucketCORS))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/buckets/{bucket}/cors", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.DeleteObjectBucketCORS))))
	// ADR-20261207225454: derive rules render missing public objects through the app.
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/derive-rules", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageBindingReadSurface...)(s.object.ListObjectDeriveRules))))
	mux.HandleFunc("PUT /v1/apps/{slug}/buckets/{bucket}/derive-rules", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.PutObjectDeriveRules))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/buckets/{bucket}/derive-rules/{rule}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.DeleteObjectDeriveRule))))
	mux.HandleFunc("POST /v1/apps/{slug}/buckets/{bucket}/derive-rules/{rule}/purge", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.PurgeObjectDeriveRule))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/lifecycle", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.ObjectBucketLifecycle))))
	mux.HandleFunc("PUT /v1/apps/{slug}/buckets/{bucket}/compute-triggers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.ReconcileObjectStorageComputeTriggers))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/notifications", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.ObjectBucketNotifications))))
	mux.HandleFunc("PUT /v1/apps/{slug}/buckets/{bucket}/notifications", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.ObjectBucketNotifications))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/buckets/{bucket}/notifications", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.ObjectBucketNotifications))))
	mux.HandleFunc("PUT /v1/apps/{slug}/buckets/{bucket}/lifecycle", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.ObjectBucketLifecycle))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/buckets/{bucket}/lifecycle", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.ObjectBucketLifecycle))))
	mux.HandleFunc("POST /v1/apps/{slug}/buckets/{bucket}/lifecycle/preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.PreviewObjectBucketLifecycle))))
	mux.HandleFunc("POST /v1/apps/{slug}/buckets/{bucket}/lifecycle/scans", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.CreateObjectLifecycleScan))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/lifecycle/scans", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.ListObjectLifecycleScans))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/lifecycle/scans/{scan}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.GetObjectLifecycleScan))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/lifecycle/scans/{scan}/deletions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageManageSurface...)(s.object.ListObjectLifecycleDeletions))))
	mux.HandleFunc("POST /v1/apps/{slug}/buckets/{bucket}/capacity-reconciliations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageWriteSurface...)(s.object.CreateObjectCapacityReconciliation))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/write-receipts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageWriteSurface...)(s.object.ListObjectWriteReceipts))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/write-receipts/{receipt}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageWriteSurface...)(s.object.GetObjectWriteReceipt))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/capacity-reconciliations/{reconciliation}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageWriteSurface...)(s.object.GetObjectCapacityReconciliation))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/buckets/{bucket}/capacity-reconciliations/{reconciliation}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageWriteSurface...)(s.object.CancelObjectCapacityReconciliation))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/multipart-uploads", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageWriteSurface...)(s.object.ListObjectMultipartUploads))))
	mux.HandleFunc("POST /v1/apps/{slug}/buckets/{bucket}/multipart-uploads", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageWriteSurface...)(s.object.CreateObjectMultipartUpload))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/multipart-uploads/{upload}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageWriteSurface...)(s.object.GetObjectMultipartUpload))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/buckets/{bucket}/multipart-uploads/{upload}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageWriteSurface...)(s.object.AbortObjectMultipartUpload))))
	mux.HandleFunc("GET /v1/apps/{slug}/buckets/{bucket}/multipart-uploads/{upload}/parts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageWriteSurface...)(s.object.ListObjectMultipartParts))))
	mux.HandleFunc("POST /v1/apps/{slug}/buckets/{bucket}/multipart-uploads/{upload}/parts/{part}/signed-url", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageWriteSurface...)(s.object.SignObjectMultipartPart))))
	mux.HandleFunc("POST /v1/apps/{slug}/buckets/{bucket}/multipart-uploads/{upload}/complete", s.authLimited(s.requireMFA(s.requireScope(api.ScopesStorageWriteSurface...)(s.object.CompleteObjectMultipartUpload))))
	s.registerOrgPostgresRoutes(mux)
	s.registerOrgObjectRoutes(mux)
	s.registerOrgQueueRoutes(mux)
	// Managed PostgreSQL has immutable organization ownership. The
	// read/write scopes are intentionally separate from generic app scopes so
	// CI credentials can bind workloads without receiving unrelated access.
	mux.HandleFunc("GET /v1/data/connections", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.pipelineConnections))))
	mux.HandleFunc("POST /v1/data/connections", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.idempotent(s.pipelineCreateConnection))))))
	mux.HandleFunc("PUT /v1/data/connections/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.pipelineRotateConnection))))
	mux.HandleFunc("DELETE /v1/data/connections/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.pipelineDeleteConnection))))
	mux.HandleFunc("GET /v1/data/connections/{id}/check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.pipelineGetCheck))))
	mux.HandleFunc("POST /v1/data/connections/{id}/check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.pipelineRequestCheck)))))
	mux.HandleFunc("GET /v1/data/pipelines", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.pipelineList))))
	mux.HandleFunc("POST /v1/data/pipelines", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.idempotent(s.pipelineCreate))))))
	mux.HandleFunc("GET /v1/data/pipelines/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.pipelineGet))))
	mux.HandleFunc("POST /v1/data/pipelines/{id}/control", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.pipelineControl))))
	mux.HandleFunc("POST /v1/data/pipelines/{id}/tenant-readers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.pipelineTenantReaders))))
	mux.HandleFunc("POST /v1/data/pipeline-setups/plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.pipelinePlanSetup))))
	mux.HandleFunc("POST /v1/data/pipeline-setups", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.idempotent(s.pipelineStartSetup))))))
	mux.HandleFunc("GET /v1/data/pipeline-setups", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.pipelineSetups))))
	mux.HandleFunc("GET /v1/data/pipeline-setups/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.pipelineGetSetup))))
	mux.HandleFunc("POST /v1/data/pipeline-setups/{id}/control", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.pipelineControlSetup))))
	mux.HandleFunc("POST /v1/data/pipelines/{id}/freshness", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.pipelineFreshness))))
	mux.HandleFunc("POST /v1/data/pipelines/{id}/indexes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.pipelineIndexes))))
	mux.HandleFunc("POST /v1/data/pipelines/{id}/evolution", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.pipelineEvolve))))
	mux.HandleFunc("POST /v1/data/pipelines/{id}/operations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.pipelineOperations))))
	mux.HandleFunc("POST /v1/data/pipelines/{id}/schema-approval", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.pipelineApproveSchema))))
	s.registerRedisRoutes(mux)
	s.registerCustomerEmailRoutes(mux)
	mux.HandleFunc("GET /v1/postgres/recovery", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getManagedPostgresRecoveryReport))))
	mux.HandleFunc("GET /v1/postgres/databases", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.listManagedPostgresDatabases))))
	mux.HandleFunc("POST /v1/apps/{slug}/postgres/rehearsals", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.startPostgresMigrationRehearsal)))))
	mux.HandleFunc("GET /v1/apps/{slug}/postgres/rehearsals/{run}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getPostgresMigrationRehearsal))))
	mux.HandleFunc("GET /v1/apps/{slug}/postgres/rehearsals/pull-requests/{number}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getPostgresMigrationPullRequest))))
	mux.HandleFunc("GET /v1/postgres/capabilities", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getManagedPostgresCapabilities))))
	mux.HandleFunc("GET /v1/postgres/overage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getManagedPostgresOverage))))
	mux.HandleFunc("PUT /v1/postgres/overage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireStepUp(5*time.Minute)(s.putManagedPostgresOverage)))))
	mux.HandleFunc("POST /v1/postgres/databases", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.idempotent(s.createManagedPostgresDatabase))))))
	// Resize UUIDs are persisted by the lifecycle store; progress must not be
	// frozen by the generic HTTP idempotency response cache.
	mux.HandleFunc("POST /v1/postgres/databases/{id}/compute-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.changeManagedPostgresComputePolicy)))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/compute-policy-changes/{change_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getManagedPostgresComputePolicyChange))))
	// A database's own scale-to-zero suspend timeout; idempotent by value.
	mux.HandleFunc("PUT /v1/postgres/databases/{id}/suspend-timeout", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.setManagedPostgresSuspendTimeout)))))
	mux.HandleFunc("PUT /v1/postgres/databases/{id}/maintenance-window", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.setManagedPostgresMaintenance)))))
	mux.HandleFunc("PUT /v1/postgres/databases/{id}/auto-grow", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.setManagedPostgresAutoGrow)))))
	// Whether a database starts when a bound app wakes (ADR-20261125105038).
	mux.HandleFunc("PUT /v1/postgres/databases/{id}/wake-with-app", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.setManagedPostgresWakeWithApp)))))
	// Why a database was awake (ADR-20261125231222).
	mux.HandleFunc("GET /v1/postgres/databases/{id}/activity", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getManagedPostgresActivity))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/resize", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.managedPostgresResize(managedpg.Resizes.Post))))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/resizes/{resize_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.managedPostgresResize(managedpg.Resizes.Get)))))
	// ADR-1027 in-place major upgrades, served by pkg/apid/managedpg: hidden
	// like unregistered routes outside FAAS_MANAGED_POSTGRES_UPGRADE_ACCOUNTS.
	mux.HandleFunc("POST /v1/postgres/databases/{id}/upgrade", managedpg.RolloutRoute(s.upgrades, s.authLimited(managedpg.RolloutAccount(s.upgrades, s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.managedPostgresUpgrade(managedpg.Upgrades.Post))))))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/upgrades/{upgrade_id}", managedpg.RolloutRoute(s.upgrades, s.authLimited(managedpg.RolloutAccount(s.upgrades, s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.managedPostgresUpgrade(managedpg.Upgrades.Get)))))))
	mux.HandleFunc("PATCH /v1/postgres/databases/{id}/labels", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.updateDatabaseLabels))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getManagedPostgresDatabase))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/status", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getDatabaseStatus))))
	// ADR-20261117215858 §2: read-only SQL as the database's agent query login.
	mux.HandleFunc("POST /v1/postgres/databases/{id}/query", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDataReadSurface...)(s.queryManagedPostgresDatabase))))
	// Database tasks (ADR-20261204214006): data:read for the route, and
	// postgres:manage as well for write mode, checked in the handler.
	mux.HandleFunc("POST /v1/postgres/databases/{id}/tasks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDataReadSurface...)(s.createPostgresDatabaseTask))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/tasks/{task_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getPostgresDatabaseTask))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/schema", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDataReadSurface...)(s.getManagedPostgresSchema))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/data-api-catalog-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDataReadSurface...)(s.previewManagedPostgresDataAPICatalog))))
	mux.HandleFunc("DELETE /v1/postgres/databases/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.idempotent(s.deleteManagedPostgresDatabase)))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/undelete", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.idempotent(s.undeleteManagedPostgresDatabase))))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/migration-check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.checkManagedPostgresMigration)))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/migration", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.startManagedPostgresMigration)))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/migration/stop", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.stopManagedPostgresMigration)))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/migration/prepare", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.prepareManagedPostgresMigration)))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/migration/verify", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.verifyManagedPostgresMigration)))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/migration", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getManagedPostgresMigration))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/imports/check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.checkManagedPostgresImport)))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/backup-verifications", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.startManagedPostgresBackupVerification)))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/backup-verifications", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getManagedPostgresBackupVerificationStatus))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/backup-verifications/check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getManagedPostgresBackupCheck))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/backup-verifications/{run_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getManagedPostgresBackupVerification))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/backup-refreshes/plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireScope(api.ScopeAdmin, api.ScopeStorageWrite, api.ScopeStorageManage)(s.planManagedPostgresBackupRefresh)))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/backup-refreshes/{operation_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireScope(api.ScopeAdmin, api.ScopeStorageWrite, api.ScopeStorageManage)(s.requireVerifiedEmail(s.startManagedPostgresBackupRefresh))))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/backup-refreshes/{operation_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getManagedPostgresBackupRefresh))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/backup-schedule", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.getManagedPostgresBackupSchedule))))
	mux.HandleFunc("PUT /v1/postgres/databases/{id}/backup-schedule", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireScope(api.ScopesStorageWriteSurface...)(s.requireVerifiedEmail(s.setManagedPostgresBackupSchedule))))))
	mux.HandleFunc("DELETE /v1/postgres/databases/{id}/backup-schedule", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.deleteManagedPostgresBackupSchedule)))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/exports", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.startManagedPostgresExport)))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/exports/{export_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.getManagedPostgresExport)))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/exports/{export_id}/download", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.downloadManagedPostgresExport)))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/imports", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.startManagedPostgresImport)))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/imports/{operation_id}/archive", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.uploadManagedPostgresArchive)))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/imports/{operation_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getManagedPostgresImport))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/restore-check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.checkManagedPostgresRestore))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/restore-drills/{drill_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.managedPostgresRestoreDrill))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/upgrade-rehearsals/{rehearsal_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.managedPostgresUpgradeRehearsal))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/restore-drills", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.managedPostgresRestoreDrill)))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/upgrade-rehearsals", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.managedPostgresUpgradeRehearsal)))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/diagnostics", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getManagedPostgresDiagnostics))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/tables", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getManagedPostgresTableHealth))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/extensions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.managedPostgresExtensions))))
	mux.HandleFunc("PUT /v1/postgres/databases/{id}/extensions/{extension}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.managedPostgresExtensions)))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/errors", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getManagedPostgresErrorHistory))))
	mux.HandleFunc("PUT /v1/postgres/databases/{id}/errors", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.setManagedPostgresErrorHistory)))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/query-insights", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getManagedPostgresQueryInsights))))
	mux.HandleFunc("PUT /v1/postgres/databases/{id}/query-insights", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.setManagedPostgresQueryInsights)))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/autovacuum", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.managedPostgresAutovacuum))))
	mux.HandleFunc("PUT /v1/postgres/databases/{id}/autovacuum", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.managedPostgresAutovacuum)))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/sessions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.listManagedPostgresSessions))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/cancel-query", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.cancelManagedPostgresQuery)))))
	mux.HandleFunc("PUT /v1/postgres/databases/{id}/recovery-region", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.setManagedPostgresRecoveryRegion)))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/restore", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.idempotent(s.restoreManagedPostgresDatabase))))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/masked-branches", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.idempotent(s.createManagedPostgresMaskedBranch))))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/restore-drill-runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.startManagedPostgresRestoreDrill)))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/restore-drill-runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.listManagedPostgresRestoreDrills))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/restore-drill-runs/check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.checkManagedPostgresRestoreDrill))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/restore-drill-runs/plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.planManagedPostgresRestoreDrill))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/restore-drill-runs/alerts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.managedPostgresRecoveryAlerts))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/restore-drill-runs/recovery-status", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getManagedPostgresRecoveryStatus))))
	mux.HandleFunc("PUT /v1/postgres/databases/{id}/restore-drill-runs/alerts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.managedPostgresRecoveryAlerts)))))
	mux.HandleFunc("DELETE /v1/postgres/databases/{id}/restore-drill-runs/alerts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.managedPostgresRecoveryAlerts)))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/restore-drill-runs/schedule", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.managedPostgresRestoreDrillSchedule))))
	mux.HandleFunc("PUT /v1/postgres/databases/{id}/restore-drill-runs/schedule", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.managedPostgresRestoreDrillSchedule)))))
	mux.HandleFunc("PATCH /v1/postgres/databases/{id}/restore-drill-runs/schedule", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.managedPostgresRestoreDrillSchedule)))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/restore-drill-runs/schedule/preview-update", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.managedPostgresRestoreDrillSchedule))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/restore-drill-runs/schedule/run-now", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.runManagedPostgresRestoreDrillSchedule)))))
	mux.HandleFunc("DELETE /v1/postgres/databases/{id}/restore-drill-runs/schedule", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.managedPostgresRestoreDrillSchedule)))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/restore-drill-runs/{run_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getManagedPostgresRestoreDrill))))
	// ADR-20261102123523: PR preview databases; the preview-databases
	// capability hides the route until launch.
	mux.HandleFunc("PUT /v1/postgres/databases/{id}/previews", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.setManagedPostgresPreviews)))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/bindings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.listManagedPostgresBindings))))
	// Custom group roles (ADR-20261116213000).
	mux.HandleFunc("GET /v1/postgres/databases/{id}/roles", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.listManagedPostgresCustomRoles))))
	mux.HandleFunc("PUT /v1/postgres/databases/{id}/roles/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.putManagedPostgresCustomRole)))))
	mux.HandleFunc("DELETE /v1/postgres/databases/{id}/roles/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.deleteManagedPostgresCustomRole))))
	mux.HandleFunc("GET /v1/postgres/databases/{id}/connection-budget", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.managedPostgresConnectionBudget))))
	// Private workload reporting surface; customer API keys cannot publish evidence.
	mux.HandleFunc("POST /v1/runtime/data-api/connection-observations", s.reportDataAPIRuntimeConnections)
	mux.HandleFunc("POST /v1/runtime/data-api/usage", s.reportDataAPIUsage)
	mux.HandleFunc("POST /v1/runtime/data-api/budget", s.admitDataAPIBudget)
	mux.HandleFunc("POST /v1/runtime/data-api/events", s.reportDataAPIChangeEvents)
	mux.HandleFunc("POST /v1/runtime/data-api/change-status", s.reportDataAPIChangeStatus)
	mux.HandleFunc("POST /v1/runtime/data-api/embedding-status", s.reportDataAPIEmbeddingStatus)
	mux.HandleFunc("GET /v1/apps/{slug}/data-api/status", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.appDataAPIStatus)))
	mux.HandleFunc("GET /v1/apps/{slug}/data-api/usage", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.appDataAPIUsage)))
	// ADR-20261129150000 MCP data tools: settings, then reads and (approval-gated) writes.
	mux.HandleFunc("GET /v1/apps/{slug}/data-api/mcp", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.dataAPIMCPApp(dataapimcp.Handler.Settings))))
	mux.HandleFunc("PUT /v1/apps/{slug}/data-api/mcp", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.dataAPIMCPApp(dataapimcp.Handler.Enable)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/data-api/mcp", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.dataAPIMCPApp(dataapimcp.Handler.Disable)))))
	mux.HandleFunc("POST /v1/apps/{slug}/data-api/mcp/read", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDataReadSurface...)(s.dataAPIMCPApp(dataAPIMCPRoute("read"))))))
	mux.HandleFunc("POST /v1/apps/{slug}/data-api/mcp/write", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireScope(api.ScopesDataReadSurface...)(s.dataAPIMCPApp(dataAPIMCPRoute("write")))))))
	mux.HandleFunc("POST /v1/apps/{slug}/data-api/mcp/delete", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireScope(api.ScopesDataReadSurface...)(s.dataAPIMCPApp(dataAPIMCPRoute("delete")))))))
	// Per-agent scopes (ADR-20261205134954): read like the settings, changed
	// like turning the tools on; agent credentials may not change them.
	mux.HandleFunc("GET /v1/apps/{slug}/data-api/mcp/agents", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.dataAPIMCPApp(dataapimcp.Handler.Agents))))
	mux.HandleFunc("PUT /v1/apps/{slug}/data-api/mcp/agents/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.dataAPIMCPApp(dataapimcp.Handler.PutAgent)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/data-api/mcp/agents/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.dataAPIMCPApp(dataapimcp.Handler.DeleteAgent)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/data-api/mcp/agents-mode", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.dataAPIMCPApp(dataapimcp.Handler.SetAgentsMode)))))
	// A stage's own MCP key and agent scopes (ADR-590 am. 2026-12-18): the
	// environment is in the path, so an older apid answers 404 rather than
	// serving production.
	mux.HandleFunc("GET /v1/apps/{slug}/environments/{environment}/data-api/mcp", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.dataAPIMCPApp(dataapimcp.Handler.Settings))))
	mux.HandleFunc("PUT /v1/apps/{slug}/environments/{environment}/data-api/mcp", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.dataAPIMCPApp(dataapimcp.Handler.Enable)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/environments/{environment}/data-api/mcp", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.dataAPIMCPApp(dataapimcp.Handler.Disable)))))
	mux.HandleFunc("POST /v1/apps/{slug}/environments/{environment}/data-api/mcp/read", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDataReadSurface...)(s.dataAPIMCPApp(dataAPIMCPRoute("read"))))))
	mux.HandleFunc("POST /v1/apps/{slug}/environments/{environment}/data-api/mcp/write", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireScope(api.ScopesDataReadSurface...)(s.dataAPIMCPApp(dataAPIMCPRoute("write")))))))
	mux.HandleFunc("POST /v1/apps/{slug}/environments/{environment}/data-api/mcp/delete", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireScope(api.ScopesDataReadSurface...)(s.dataAPIMCPApp(dataAPIMCPRoute("delete")))))))
	mux.HandleFunc("GET /v1/apps/{slug}/environments/{environment}/data-api/mcp/agents", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.dataAPIMCPApp(dataapimcp.Handler.Agents))))
	mux.HandleFunc("PUT /v1/apps/{slug}/environments/{environment}/data-api/mcp/agents/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.dataAPIMCPApp(dataapimcp.Handler.PutAgent)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/environments/{environment}/data-api/mcp/agents/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.dataAPIMCPApp(dataapimcp.Handler.DeleteAgent)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/environments/{environment}/data-api/mcp/agents-mode", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.dataAPIMCPApp(dataapimcp.Handler.SetAgentsMode)))))
	mux.HandleFunc("GET /v1/apps/{slug}/data-api/connection-budget", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.appDataAPIConnectionBudget))))
	mux.HandleFunc("GET /v1/apps/{slug}/data-api/pool-evidence/{binding}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.appDataAPIPoolEvidence))))
	// ADR-20261031095954: the CLI deploys the runtime apid serves.
	mux.HandleFunc("GET /v1/apps/{slug}/data-api/runtime", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.appDataAPIRuntime)))
	// ADR-20261027123814: owner contract inspection, gated by the Data API capability.
	mux.HandleFunc("POST /v1/apps/{slug}/data-api/contract-tasks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createDataAPIContractTask)))))
	mux.HandleFunc("GET /v1/apps/{slug}/data-api/contract-tasks/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getDataAPIContractTask))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/bindings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.idempotent(s.createManagedPostgresBinding))))))
	mux.HandleFunc("GET /v1/postgres/bindings/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getManagedPostgresBinding))))
	mux.HandleFunc("DELETE /v1/postgres/bindings/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.idempotent(s.deleteManagedPostgresBinding)))))
	// ADR-20261016151947 live queries: hidden like unregistered routes outside
	// FAAS_LIVE_QUERIES_ACCOUNTS (liveRoute, liveAccount).
	mux.HandleFunc("GET /v1/postgres/databases/{id}/live", s.liveRoute(s.authLimited(s.liveAccount(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getLiveQueries))))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/live", s.liveRoute(s.authLimited(s.liveAccount(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.enableLiveQueries)))))))
	mux.HandleFunc("POST /v1/postgres/databases/{id}/live/rotate", s.liveRoute(s.authLimited(s.liveAccount(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.rotateLiveSecret)))))))
	mux.HandleFunc("DELETE /v1/postgres/databases/{id}/live", s.liveRoute(s.authLimited(s.liveAccount(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.disableLiveQueries))))))
	mux.HandleFunc("GET /v1/postgres/bindings/{id}/timeouts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getManagedPostgresBindingTimeouts))))
	mux.HandleFunc("PUT /v1/postgres/bindings/{id}/timeouts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.setManagedPostgresBindingTimeouts)))))
	mux.HandleFunc("POST /v1/postgres/bindings/{id}/rotate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.idempotent(s.rotateManagedPostgresBinding))))))
	mux.HandleFunc("POST /v1/postgres/cutovers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.cutoverMutation(s.prepareManagedPostgresCutover))))))
	mux.HandleFunc("GET /v1/postgres/cutovers/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getManagedPostgresCutover))))
	mux.HandleFunc("GET /v1/postgres/cutovers/{id}/preflight", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.managedPostgresPreflight))))
	mux.HandleFunc("POST /v1/postgres/cutovers/{id}/preflight", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.cutoverMutation(s.managedPostgresPreflight))))))
	mux.HandleFunc("POST /v1/postgres/cutovers/{id}/verify", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.cutoverMutation(s.verifyManagedPostgresCutover))))))
	mux.HandleFunc("POST /v1/postgres/cutovers/{id}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.cutoverMutation(s.cancelManagedPostgresCutover)))))
	// Account. The /v1/account/plan change is destructive across the
	// whole account, so it requires the admin scope; the read-only
	// /v1/account carries the method default (read or admin).
	mux.HandleFunc("GET /v1/capabilities", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getCapabilities)))
	mux.HandleFunc("GET /v1/account", s.authLimited(s.requireMFA(s.requireScope(api.ScopeAdmin, api.ScopeAppsRead, api.ScopeLogsRead)(s.whoami))))
	// ADR-20261112210000 — what may stop the calling account from working.
	mux.HandleFunc("GET /v1/account/health", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAccountHealth))))
	// Issue #1278: account-wide unified failed-events ledger. This includes
	// app-owned failures plus account-owned job/workflow runs.
	mux.HandleFunc("GET /v1/account/dlq", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(productionDeadLetterHandler(s.listAccountDeadLetterEvents)))))
	mux.HandleFunc("POST /v1/account/dlq:replay_all", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(productionDeadLetterHandler(s.idempotent(s.replayAllAccountDeadLetterEvents))))))
	mux.HandleFunc("DELETE /v1/account/dlq", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(productionDeadLetterHandler(s.idempotent(s.purgeAccountDeadLetterEvents))))))
	mux.HandleFunc("GET /v1/account/dlq/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(productionDeadLetterHandler(s.getAccountDeadLetterEvent)))))
	mux.HandleFunc("DELETE /v1/account/dlq/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(productionDeadLetterHandler(s.idempotent(s.deleteAccountDeadLetterEvent))))))
	mux.HandleFunc("POST /v1/account/dlq/{id}/replay", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(productionDeadLetterHandler(s.idempotent(s.replayAccountDeadLetterEvent))))))
	mux.HandleFunc("GET /v1/account/rate-limits", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAccountRateLimits))))
	// Account-scoped trace lookup joins retained request evidence with durable
	// queue lifecycle rows; the handler enforces the debugger plan gate.
	mux.HandleFunc("GET /v1/account/traces/{trace_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.accountTraceLookup))))
	mux.HandleFunc("GET /v1/account/traces/{trace_id}/selected-apps", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.selectedAppTrace))))
	mux.HandleFunc("GET /v1/account/usage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesUsageReadSurface...)(s.accountUsage))))
	mux.HandleFunc("GET /v1/account/object-storage-usage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesUsageReadSurface...)(s.object.GetObjectStorageUsage))))
	mux.HandleFunc("GET /v1/account/managed-postgres-usage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesUsageReadSurface...)(s.getManagedPostgresUsage))))
	mux.HandleFunc("GET /v1/account/realtime-history-usage", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesUsageReadSurface...)(s.realtime.GetManagedRealtimeHistoryUsage)))))
	// Disposable one-shot executions (ADR-171). The handlers are mounted
	// behind a separate explicit opt-in so a control-plane upgrade cannot
	// accept work before the restore/execute/destroy path is ready.
	// POST atomically binds its key with admission; DELETE retains
	// response caching. All reads remain account-scoped through
	// the authenticated account argument.
	mux.HandleFunc("GET /v1/executions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsReadSurface...)(s.listExecutions))))
	mux.HandleFunc("GET /v1/execution-workflows/{workflow_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsReadSurface...)(s.getExecutionWorkflow))))
	mux.HandleFunc("POST /v1/execution-workflows", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsWriteSurface...)(s.idempotent(s.createManagedExecutionWorkflow)))))
	mux.HandleFunc("POST /v1/executions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsWriteSurface...)(s.requireVerifiedEmail(s.createExecution)))))
	mux.HandleFunc("GET /v1/run-controls/budgets/{kind}/{ref}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.runBudget))))
	mux.HandleFunc("PUT /v1/run-controls/budgets/{kind}/{ref}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.runBudget))))
	mux.HandleFunc("GET /v1/run-controls/bindings/{kind}/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.runBinding))))
	mux.HandleFunc("PUT /v1/run-controls/bindings/{kind}/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.runBinding))))
	mux.HandleFunc("DELETE /v1/run-controls/bindings/{kind}/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.runBinding))))
	mux.HandleFunc("GET /v1/run-history", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsReadSurface...)(s.runHistory))))
	mux.HandleFunc("POST /v1/run-tasks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.publishExecutionTask))))
	mux.HandleFunc("GET /v1/run-tasks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsReadSurface...)(s.listExecutionTasks))))
	mux.HandleFunc("GET /v1/run-tasks/{name}/versions/{version}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsReadSurface...)(s.getExecutionTask))))
	mux.HandleFunc("DELETE /v1/run-tasks/{name}/versions/{version}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.retireExecutionTask))))
	mux.HandleFunc("POST /v1/run-tasks/invoke", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsWriteSurface...)(s.invokeExecutionTask))))
	mux.HandleFunc("POST /v1/execution-environments", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsWriteSurface...)(s.createExecutionEnvironment))))
	mux.HandleFunc("GET /v1/execution-environments", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsReadSurface...)(s.listExecutionEnvironments))))
	mux.HandleFunc("GET /v1/execution-environments/{id}/events", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsReadSurface...)(s.executionEnvironmentEvents))))
	mux.HandleFunc("GET /v1/execution-environments/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsReadSurface...)(s.getExecutionEnvironment))))
	mux.HandleFunc("DELETE /v1/execution-environments/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsWriteSurface...)(s.deleteExecutionEnvironment))))
	mux.HandleFunc("POST /v1/execution-files", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsWriteSurface...)(s.prepareExecutionFile))))
	mux.HandleFunc("PUT /v1/execution-files/{id}/content", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsWriteSurface...)(s.uploadExecutionFile))))
	mux.HandleFunc("GET /v1/execution-files/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsReadSurface...)(s.getExecutionFile))))
	mux.HandleFunc("GET /v1/execution-files/{id}/content", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsReadSurface...)(s.downloadExecutionFile))))
	mux.HandleFunc("DELETE /v1/execution-files/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsWriteSurface...)(s.deleteExecutionFile))))
	mux.HandleFunc("POST /v1/execution-files/{id}/agent-grants", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createAgentExecutionFileGrant))))
	mux.HandleFunc("POST /v2/executions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsWriteSurface...)(s.requireVerifiedEmail(s.createExecution)))))
	mux.HandleFunc("POST /v2/execution-workflows", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsWriteSurface...)(s.idempotent(s.createManagedExecutionWorkflow)))))
	mux.HandleFunc("GET /v1/execution-pipelines/{id}/events", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsReadSurface...)(s.executionPipelineEvents))))
	mux.HandleFunc("POST /v2/execution-pipelines/{id}/reruns", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsWriteSurface...)(s.rerunExecutionPipeline))))
	mux.HandleFunc("POST /v1/execution-workflows/{workflow_id}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsWriteSurface...)(s.cancelExecutionPipeline))))
	mux.HandleFunc("GET /v1/executions/capabilities", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsReadSurface...)(s.getExecutionCapabilities))))
	mux.HandleFunc("GET /v1/executions/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsReadSurface...)(s.getExecution))))
	mux.HandleFunc("GET /v1/executions/{id}/events", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsReadSurface...)(s.streamExecutionEvents))))
	// Grant creation returns a one-time bearer secret, so it deliberately skips
	// response-caching idempotency middleware. Revocation remains available
	// even when execution admission is disabled on this host.
	mux.HandleFunc("POST /v1/executions/{id}/artifact-grants", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsWriteSurface...)(s.createExecutionArtifactGrant))))
	mux.HandleFunc("DELETE /v1/execution-artifact-grants/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsWriteSurface...)(s.idempotent(s.revokeExecutionArtifactGrant)))))
	mux.HandleFunc("DELETE /v1/executions/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesRunsWriteSurface...)(s.idempotent(s.cancelExecution)))))
	// Deployment-attached one-off commands (ADR-230). The gate is checked
	// before app lookup so a disabled host reveals no app existence. Public
	// admission is manual-only; release tasks remain an internal consumer.
	mux.HandleFunc("GET /v1/apps/{slug}/tasks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAppTasks))))
	mux.HandleFunc("POST /v1/apps/{slug}/data-api-inspections", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createDataAPIInspection)))))
	mux.HandleFunc("GET /v1/apps/{slug}/data-api-inspections/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getDataAPIInspection))))
	mux.HandleFunc("POST /v1/apps/{slug}/migration-cutovers", s.authLimited(s.requireMFA(s.requireVerifiedEmail(s.requireScope(api.ScopesDeployWriteSurface...)(s.createMigrationCutover)))))
	mux.HandleFunc("GET /v1/apps/{slug}/migration-cutovers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listMigrationCutovers))))
	mux.HandleFunc("GET /v1/apps/{slug}/migration-cutovers/{plan}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getMigrationCutover))))
	mux.HandleFunc("POST /v1/apps/{slug}/migration-cutovers/{plan}/actions", s.authLimited(s.requireMFA(s.requireVerifiedEmail(s.requireScope(api.ScopesDeployWriteSurface...)(s.actOnMigrationCutover)))))
	mux.HandleFunc("POST /v1/apps/{slug}/migration-verifications", s.authLimited(s.requireMFA(s.requireVerifiedEmail(s.requireScope(api.ScopesDeployWriteSurface...)(s.createMigrationVerification)))))
	mux.HandleFunc("GET /v1/apps/{slug}/migration-verifications", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listMigrationVerifications))))
	mux.HandleFunc("GET /v1/apps/{slug}/migration-verifications/{run}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getMigrationVerification))))
	mux.HandleFunc("POST /v1/apps/{slug}/migration-verifications/{run}/advance", s.authLimited(s.requireMFA(s.requireVerifiedEmail(s.requireScope(api.ScopesDeployWriteSurface...)(s.advanceMigrationVerification)))))
	mux.HandleFunc("POST /v1/apps/{slug}/migration-verifications/{run}/cancel", s.authLimited(s.requireMFA(s.requireVerifiedEmail(s.requireScope(api.ScopesDeployWriteSurface...)(s.cancelMigrationVerification)))))
	mux.HandleFunc("POST /v1/apps/{slug}/tasks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createAppTask)))))
	mux.HandleFunc("GET /v1/apps/{slug}/tasks/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAppTask))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/tasks/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.cancelAppTask)))))
	// ADR-732 production forks. Creating a fork exposes production memory,
	// secrets included, so it needs deploy:write AND secrets:read.
	mux.HandleFunc("GET /v1/apps/{slug}/forks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAppForks))))
	mux.HandleFunc("POST /v1/apps/{slug}/forks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireScope(api.ScopesAppForkSecretsSurface...)(s.idempotent(s.createAppFork))))))
	mux.HandleFunc("GET /v1/apps/{slug}/forks/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAppFork))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/forks/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.cancelAppFork)))))
	// ADR-732 fork exec: a command and its output can reach production data,
	// so creating and reading one both need deploy:write and secrets:read.
	mux.HandleFunc("POST /v1/apps/{slug}/forks/{id}/execs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireScope(api.ScopesAppForkSecretsSurface...)(s.idempotent(s.createAppForkExec))))))
	mux.HandleFunc("GET /v1/apps/{slug}/forks/{id}/execs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireScope(api.ScopesAppForkSecretsSurface...)(s.listAppForkExecs)))))
	mux.HandleFunc("GET /v1/apps/{slug}/forks/{id}/execs/{exec_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireScope(api.ScopesAppForkSecretsSurface...)(s.getAppForkExec)))))
	// ADR-733 crash snapshots. Opening one as a fork needs the fork route's
	// deploy:write AND secrets:read.
	mux.HandleFunc("GET /v1/apps/{slug}/crash-snapshots/settings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getCrashSnapshotSettings))))
	mux.HandleFunc("PUT /v1/apps/{slug}/crash-snapshots/settings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putCrashSnapshotSettings))))
	mux.HandleFunc("GET /v1/apps/{slug}/crash-snapshots", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listCrashSnapshots))))
	mux.HandleFunc("POST /v1/apps/{slug}/crash-snapshots", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createCrashSnapshot)))))
	mux.HandleFunc("GET /v1/apps/{slug}/crash-snapshots/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getCrashSnapshot))))
	mux.HandleFunc("POST /v1/apps/{slug}/crash-snapshots/{id}/fork", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireScope(api.ScopesAppForkSecretsSurface...)(s.idempotent(s.forkCrashSnapshot))))))
	mux.HandleFunc("POST /v1/admin/object-storage/usage-reports", s.authLimited(s.requireAdminMutation(s.object.RecordObjectStorageUsage)))
	// IAM-6 (issue #190 / ADR-061, PR 4): active-org whoami. The
	// route is undocumented in api/openapi.yaml for PR 4 — PR 5
	// adds the spec coverage + the rest of the /v1/orgs/{slug}/...
	// surface. Loads the org via s.loadOrg (the pkg/authz middleware
	// that resolves X-Active-Org / ?org=) and returns the membership
	// role. No header resolves the caller's personal organization.
	mux.HandleFunc("GET /v1/orgs/me", s.auth(s.loadOrg(s.whoamiActiveOrg)))

	// Orgs (ADR-061 / IAM-6 / issue #190, PR 5 + PR 7). Customer-
	// visible org CRUD + member management + invitations + ownership
	// transfer + seat-usage visibility. The full surface is mounted
	// here in one block so the route table reads top-down by resource.
	// Patterns:
	//   - account-scoped (no s.loadOrg): GET/POST /v1/orgs
	//   - invitation peek/accept (no s.loadOrg, no scope):
	//     GET /v1/invitations/{token}, POST /v1/invitations/{token}/accept
	//   - org-scoped (s.loadOrg mounted inside scope wrapper):
	//     GET/PATCH/DELETE /v1/orgs/{slug}, /v1/orgs/{slug}/members[/...],
	//     /v1/orgs/{slug}/transfer_ownership,
	//     /v1/orgs/{slug}/invitations/{invitation_id} (revoke),
	//     /v1/orgs/{slug}/seat_usage (PR 7 visibility-only)
	// PR 9 ships the per-seat billing cut-over (pricing + Stripe
	// subscription-item quantities) per ADR-061 §"Out of scope";
	// PR 8 ships SSO + invitation-accept step-up.
	mux.HandleFunc("GET /v1/orgs", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listOrgsForCaller)))
	mux.HandleFunc("POST /v1/orgs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.createSharedOrg))))))
	mux.HandleFunc("GET /v1/orgs/{slug}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.getOrg)))))
	mux.HandleFunc("GET /v1/orgs/{slug}/activity", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.listOrgActivity)))))
	mux.HandleFunc("POST /v1/orgs/{slug}/application-standard-reviews", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.loadOrg(s.idempotent(s.previewApplicationStandardAssignment))))))
	mux.HandleFunc("GET /v1/orgs/{slug}/application-standard-reviews/{review}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.getApplicationStandardReview)))))
	mux.HandleFunc("GET /v1/orgs/{slug}/application-standard-operations/{operation}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.getApplicationStandardOperation)))))
	mux.HandleFunc("POST /v1/orgs/{slug}/application-standard-reviews/{review}/approve", s.applicationStandardRolloutRoute("review", s.approveApplicationStandardReview))
	mux.HandleFunc("POST /v1/orgs/{slug}/application-standard-operations/{operation}/pause", s.applicationStandardRolloutRoute("operation", s.controlApplicationStandardOperation(state.ApplicationStandardOperationPause)))
	mux.HandleFunc("POST /v1/orgs/{slug}/application-standard-operations/{operation}/resume", s.applicationStandardRolloutRoute("operation", s.controlApplicationStandardOperation(state.ApplicationStandardOperationResume)))
	mux.HandleFunc("POST /v1/orgs/{slug}/application-standard-operations/{operation}/abort", s.applicationStandardRolloutRoute("operation", s.controlApplicationStandardOperation(state.ApplicationStandardOperationAbort)))
	mux.HandleFunc("GET /v1/orgs/{slug}/application-standard-enrollments/{app}/exceptions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.listApplicationStandardExceptions)))))
	mux.HandleFunc("GET /v1/orgs/{slug}/application-standard-assignments", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.listApplicationStandardAssignments)))))
	mux.HandleFunc("GET /v1/orgs/{slug}/application-standard-assignments/{assignment}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.getApplicationStandardAssignment)))))
	mux.HandleFunc("GET /v1/orgs/{slug}/application-standard-enrollments/{app}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.getApplicationStandardEnrollment)))))
	mux.HandleFunc("PUT /v1/orgs/{slug}/application-standard-enrollments/{app}/local-intent", s.applicationStandardMutationRoute(authz.OrgActionSetApplicationStandardLocalIntent, s.setApplicationStandardLocalIntent))
	mux.HandleFunc("POST /v1/orgs/{slug}/application-standard-enrollments/{app}/exceptions", s.applicationStandardMutationRoute(authz.OrgActionApproveApplicationStandards, s.approveApplicationStandardException))
	mux.HandleFunc("POST /v1/orgs/{slug}/application-standard-enrollments/{app}/exceptions/{exception}/revoke", s.applicationStandardMutationRoute(authz.OrgActionApproveApplicationStandards, s.revokeApplicationStandardException))
	mux.HandleFunc("GET /v1/orgs/{slug}/application-standards", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.listApplicationStandards)))))
	mux.HandleFunc("GET /v1/orgs/{slug}/application-standards/{standard}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.getApplicationStandardVersion)))))
	mux.HandleFunc("POST /v1/orgs/{slug}/application-standards/{standard}/versions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.loadOrg(s.idempotent(s.publishApplicationStandardVersion))))))
	mux.HandleFunc("GET /v1/orgs/{slug}/application-standard-log-destinations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.listApplicationStandardLogDestinations)))))
	mux.HandleFunc("POST /v1/orgs/{slug}/application-standard-log-destinations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.loadOrg(s.idempotent(s.createApplicationStandardLogDestination))))))
	mux.HandleFunc("GET /v1/orgs/{slug}/application-standard-log-destinations/{resource}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.getApplicationStandardLogDestination)))))
	mux.HandleFunc("GET /v1/orgs/{slug}/application-standard-publishers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.listApplicationStandardPublishers)))))
	mux.HandleFunc("POST /v1/orgs/{slug}/application-standard-publishers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.loadOrg(s.idempotent(s.createApplicationStandardPublisher))))))
	mux.HandleFunc("GET /v1/orgs/{slug}/application-standard-publishers/{resource}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.getApplicationStandardPublisher)))))
	mux.HandleFunc("GET /v1/orgs/{slug}/apps", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.listOrgApps)))))
	mux.HandleFunc("POST /v1/orgs/{slug}/apps", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.loadOrg(s.requireVerifiedEmail(s.idempotent(s.createOrgApp)))))))
	mux.HandleFunc("PATCH /v1/orgs/{slug}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.loadOrg(s.patchOrg)))))
	mux.HandleFunc("DELETE /v1/orgs/{slug}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.loadOrg(s.requireStepUp(5*time.Minute)(s.softDeleteOrg))))))
	// ADR-20261114170352: an owner can require two-factor authentication.
	mux.HandleFunc("GET /v1/orgs/{slug}/security-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.getOrgSecurityPolicy)))))
	mux.HandleFunc("PUT /v1/orgs/{slug}/security-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.loadOrg(s.requireStepUp(5*time.Minute)(s.putOrgSecurityPolicy))))))
	// ADR-20261116163508: owners and admins grant Gregale support access.
	// Granting and approving need a signed-in browser and the ownership-transfer
	// step-up rule; revoking and declining work with a key, since taking access
	// away is always safe. Dark behind the support_grants platform flag.
	mux.HandleFunc("GET /v1/orgs/{slug}/support-access", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.supportAccess(supportaccess.HTTP.Overview))))))
	mux.HandleFunc("POST /v1/orgs/{slug}/support-access/grants", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.loadOrg(s.requireStepUp(5*time.Minute)(s.supportAccess(supportaccess.HTTP.Grant)))))))
	mux.HandleFunc("POST /v1/orgs/{slug}/support-access/grants/{id}/revoke", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.loadOrg(s.supportAccess(supportaccess.HTTP.Revoke))))))
	mux.HandleFunc("POST /v1/orgs/{slug}/support-access/requests/{id}/approve", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.loadOrg(s.requireStepUp(5*time.Minute)(s.supportAccess(supportaccess.HTTP.Approve)))))))
	mux.HandleFunc("POST /v1/orgs/{slug}/support-access/requests/{id}/decline", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.loadOrg(s.supportAccess(supportaccess.HTTP.Decline))))))
	mux.HandleFunc("POST /v1/admin/support-access/requests", s.authLimited(s.requireAdminMutation(s.supportAccess(supportaccess.HTTP.OperatorRequest))))
	mux.HandleFunc("GET /v1/admin/support-access/grants", s.authLimited(s.requireOperatorSessionRead(s.supportAccess(supportaccess.HTTP.OperatorGrants))))
	mux.HandleFunc("GET /v1/orgs/{slug}/members", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.listOrgMembers)))))
	mux.HandleFunc("POST /v1/orgs/{slug}/members", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireVerifiedEmail(s.loadOrg(s.inviteOrgMember))))))
	mux.HandleFunc("PATCH /v1/orgs/{slug}/members/{user_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.loadOrg(s.ownerTargetChecks(s.changeOrgMemberRole))))))
	mux.HandleFunc("DELETE /v1/orgs/{slug}/members/{user_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.loadOrg(s.ownerTargetChecks(s.removeOrgMember))))))
	mux.HandleFunc("POST /v1/orgs/{slug}/leave", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.loadOrg(s.leaveOrg)))))
	mux.HandleFunc("POST /v1/orgs/{slug}/owners", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.loadOrg(s.orgOwnersAvailable(s.requireStepUp(5*time.Minute)(s.addOrgOwner)))))))
	mux.HandleFunc("POST /v1/orgs/{slug}/transfer_ownership", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.loadOrg(s.requireStepUp(5*time.Minute)(s.transferOrgOwnership))))))
	mux.HandleFunc("POST /v1/orgs/{slug}/moves", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.loadOrg(s.orgMovesAvailable(s.requireStepUp(5*time.Minute)(s.moveIntoOrg)))))))
	mux.HandleFunc("POST /v1/orgs/{slug}/convert", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.loadOrg(s.orgMovesAvailable(s.requireStepUp(5*time.Minute)(s.convertOrgToPersonal)))))))
	mux.HandleFunc("GET /v1/invitations/{token}", s.authLimited(s.peekInvitation))
	// Invitation acceptance requires the invitee's verified browser session.
	// Bearer keys remain refused; recent MFA follows the invitee's policy.
	mux.HandleFunc("POST /v1/invitations/{token}/accept", s.authLimited(s.requireMFA(s.requireInvitationSession(5*time.Minute)(s.requireVerifiedEmail(s.acceptInvitation)))))
	mux.HandleFunc("DELETE /v1/orgs/{slug}/invitations/{invitation_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.loadOrg(s.revokeInvitation)))))
	// PR-8 §2: list invitations surface (cursor-paginated, every role).
	mux.HandleFunc("GET /v1/orgs/{slug}/invitations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.listOrgInvitations)))))
	mux.HandleFunc("GET /v1/orgs/{slug}/seat_usage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.getOrgSeatUsage)))))

	// Gregale-owned private-network fabric (dark-launched). These account-
	// scoped resources define address space and stable membership allocation;
	// host bridge/overlay activation remains asynchronous and fail-closed.
	mux.HandleFunc("GET /v1/networks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listPrivateNetworks))))
	mux.HandleFunc("POST /v1/networks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createPrivateNetwork)))))
	mux.HandleFunc("GET /v1/networks/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getPrivateNetwork))))
	mux.HandleFunc("GET /v1/networks/{id}/members", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listPrivateNetworkMembers))))
	mux.HandleFunc("GET /v1/networks/{id}/peerings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listPrivateNetworkPeerings))))
	mux.HandleFunc("POST /v1/networks/{id}/peerings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createPrivateNetworkPeering)))))
	mux.HandleFunc("GET /v1/networks/{id}/peerings/{peer_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getPrivateNetworkPeering))))
	mux.HandleFunc("DELETE /v1/networks/{id}/peerings/{peer_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.deletePrivateNetworkPeering)))))
	mux.HandleFunc("PUT /v1/networks/{id}/policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updatePrivateNetworkPolicy))))
	mux.HandleFunc("DELETE /v1/networks/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deletePrivateNetwork))))
	mux.HandleFunc("PATCH /v1/account/plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireVerifiedEmail(s.requireStepUp(5*time.Minute)(s.idempotent(s.changePlan)))))))
	// Billing identity is customer-owned legal metadata used on future
	// invoices. Keep the mutation behind the same admin + MFA + recent
	// step-up chain as plan changes, and persist an idempotent response so a
	// retried browser request cannot create duplicate audit noise.
	mux.HandleFunc("PATCH /v1/account/billing", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireVerifiedEmail(s.requireStepUp(5*time.Minute)(s.idempotent(s.updateAccountBillingInfo)))))))
	// Issue #561 — spend cap pause-workload. Account-self-scoped
	// (mirror restoreAccount: any authenticated principal on the
	// account may set / clear the cap). MFA gate is intentional —
	// a hostile actor with a stolen API key should not be able to
	// silently disable the cap. idempotent() wrap matches rotateKey
	// and changePlan — the OpenAPI spec advertises Idempotency-Key
	// and a retry without one would emit two overage.cap_changed
	// audit rows for the same logical operation (review finding #9).
	mux.HandleFunc("GET /v1/account/overage-cap", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getOverageCap))))
	// Raising or clearing the spend cap is a billing change: admin, like
	// the plan and billing routes, so a deploy-scoped CI key or MCP
	// connection cannot remove the account's spending ceiling. A session
	// also needs a recent step-up, as the dashboard and organization cap
	// routes do (ADR-20261103131742 amendment 1).
	mux.HandleFunc("POST /v1/account/overage-cap", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireStepUp(5*time.Minute)(s.idempotent(s.raiseOverageCap))))))
	// ADR-20261104204500: electing to pay for egress above the plan's
	// allowance is a billing change, guarded like the spend cap.
	mux.HandleFunc("GET /v1/account/egress-overage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getEgressOverage))))
	mux.HandleFunc("PUT /v1/account/egress-overage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireStepUp(5*time.Minute)(s.idempotent(s.putEgressOverage))))))
	// IAM-5 (issue #189): per-account rotation grace-window
	// override. Admin-only because the rotation primitive is
	// admin-only (POST /v1/keys/{id}/rotate mirrors the same
	// scope). GET surfaces the current value (with the plan
	// default alongside so the dashboard can render "Override: 7
	// days / Plan default: 7 days"); PATCH writes the override
	// and invalidates the in-process cache so the next rotation
	// sees the new value.
	mux.HandleFunc("GET /v1/account/keys/grace_window_days", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.getGraceWindow))))
	// Raising the grace window keeps a rotated key working longer, so it
	// needs the same step-up as minting one (ADR 20261109120000).
	mux.HandleFunc("PATCH /v1/account/keys/grace_window_days", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireStepUp(5*time.Minute)(s.setGraceWindow)))))
	// Per-account additive budget on top of the plan's
	// apps.egress_allowlist cap (issue #679 / PR-B / ADR-082).
	// Customers may read it; only a platform operator may write it.
	// The admin scope alone is not that gate: every customer's
	// dashboard session and default key hold it, so a customer could
	// raise their own allowlist cap past the plan limit.
	// requireOperator checks the operator allowlist.
	mux.HandleFunc("GET /v1/account/egress_allowlist_extra", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.getAccountEgressAllowlistExtra))))
	mux.HandleFunc("PATCH /v1/account/egress_allowlist_extra", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireOperator(s.setAccountEgressAllowlistExtra)))))
	// G6 account self-service (spec §17 G6, ADR-021). /v1/account/dpa
	// is intentionally mounted without s.auth — the DPA is a public
	// artefact a prospect reads before signing up. The export + delete
	// + restore paths sit behind s.auth but pass the
	// deleted_pending carve-out in isAccountScopedPath so a customer
	// can take a final export or cancel during the 30-day grace.
	// DELETE /v1/account is admin-only — losing the account is
	// irreversible.
	// The export shares the dashboard twin's 3/min/IP bucket: each bundle
	// scans every per-account table and spools to disk.
	mux.Handle("GET /v1/account/export", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{
		Log:           s.log,
		Window:        time.Minute,
		MaxFailures:   3,
		CountStatuses: []int{middleware.CountEveryAttempt},
	}, s.dashboardExportLimiter)(s.auth(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.exportAccount)))))
	mux.HandleFunc("DELETE /v1/account", s.auth(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireStepUp(5*time.Minute)(s.idempotent(s.deleteAccount))))))
	// Restoring re-enables every key and app the deletion stopped, so it
	// needs a full-access key, like deleting (ADR-20261111150000).
	mux.HandleFunc("POST /v1/account/restore", s.auth(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.restoreAccount))))
	mux.HandleFunc("GET /v1/account/dpa", s.dpaTemplate)

	// IAM-3 server-side session revocation (ADR-039, issue #187
	// + #244 merged). All four routes sit behind s.auth but
	// WITHOUT authLimited — session management is rare and
	// counting 401s would only alarm on a customer who typed
	// their password wrong twice. The MFA allowlist (see
	// mfa_middleware.go) covers these routes, so a customer
	// whose session is mfa_pending can still list and revoke
	// devices (a "lock everything else down" panic path). The
	// wildcard DELETE /v1/auth/sessions/{id} is matched by the
	// prefix-check seam in isMFAAllowlisted.
	mux.HandleFunc("PATCH /v1/account", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.patchAccountProfile))))
	// Email change checks the current password: failures count against
	// the dashboard's per-IP bucket, like set-password.
	mux.Handle("POST /v1/account/email", s.dashboardCredentialLimit(middleware.AuthLimitConfig{
		CountStatuses: []int{http.StatusUnauthorized},
	}, s.auth(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.postAccountEmailChange)))))
	mux.HandleFunc("POST /v1/auth/verify-email/resend", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.resendEmailVerification))))
	// Token refusals (another account's or a dead token) charge the per-IP
	// bucket the browser link routes use. The limiter sits inside the
	// authentication, MFA and scope checks, so a key without full access or
	// a keyed success never charges it and a CI fleet behind one NAT does
	// not lock itself out of /login. (authLimited already runs requireMFA.)
	mux.HandleFunc("POST /v1/auth/verify-email/confirm", s.authLimited(s.requireScope(api.ScopesAdminOnly...)(
		s.accountCredentialLimit(middleware.AuthLimitConfig{
			CountStatuses: []int{http.StatusForbidden, http.StatusGone},
		}, s.confirmEmailVerification))))
	mux.HandleFunc("POST /v1/auth/logout", s.auth(s.requireMFA(s.logout)))
	// The session inventory carries the owner's sign-in IPs and user
	// agents, so a narrow automation key (usage:read, deploy:write, an
	// OIDC CI token) must not read or revoke it. Cookie principals are
	// implicitly admin, so the dashboard is unaffected.
	mux.HandleFunc("GET /v1/auth/sessions", s.auth(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.listSessions))))
	mux.HandleFunc("DELETE /v1/auth/sessions/{id}", s.auth(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.revokeSession))))
	mux.HandleFunc("POST /v1/auth/sessions/revoke_all", s.auth(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.revokeAllSessions))))
	mux.HandleFunc("GET /v1/auth/csrf", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.issueCSRFToken))))

	// Apps. Internal metrics discovery is mounted only on the dedicated
	// loopback metrics listener; see metricsDiscoveryHandler.
	mux.HandleFunc("GET /v1/apps", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listApps))))
	mux.HandleFunc("POST /v1/apps", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.createApp))))))
	mux.HandleFunc("POST /v1/apps/{slug}/previews", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.createPreview))))))
	// `gregale dev`: one stable, expiring preview app per account/project.
	// Source bytes still flow through the normal deployment endpoints; these
	// routes only own the developer-session lease.
	mux.HandleFunc("PUT /v1/dev/sessions/{project}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.upsertDevSession)))))
	mux.HandleFunc("POST /v1/dev/bridges", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.createDevBridge)))))
	mux.HandleFunc("GET /v1/dev/bridges", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listDevBridges))))
	mux.HandleFunc("GET /v1/dev/bridges/{id}/activity", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getDevBridgeActivity))))
	mux.HandleFunc("GET /v1/dev/bridges/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getDevBridge))))
	mux.HandleFunc("DELETE /v1/dev/bridges/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.revokeDevBridge))))
	mux.HandleFunc("POST /v1/dev/bridges/{id}/webhook-replays", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.replayDevBridgeWebhook))))
	mux.HandleFunc("GET /v1/dev/bridges/{id}/webhook-replays/{replay}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getDevBridgeWebhookReplay))))
	// The relay revalidates scoped session credentials from durable state;
	// these traffic endpoints do not accept account API keys as authorization.
	mux.HandleFunc("GET /v1/dev/bridges/{id}/connect", s.proxyDevBridge)
	mux.HandleFunc("GET /v1/dev/bridges/{id}/status", s.proxyDevBridge)
	mux.HandleFunc("/v1/dev/bridges/{id}/traffic/{path...}", s.proxyDevBridge)
	mux.HandleFunc("/v1/dev/bridges/{id}/dependencies/{app}/{path...}", s.proxyDevBridge)
	mux.HandleFunc("GET /v1/dev/sessions/{project}/patches/{generation}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getDevPatchStatus))))
	mux.HandleFunc("GET /v1/dev/sessions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listDevSessions))))
	mux.HandleFunc("GET /v1/dev/sessions/{project}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getDevSession))))
	mux.HandleFunc("DELETE /v1/dev/sessions/{project}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.destroyDevSession))))
	mux.HandleFunc("PUT /v1/dev/test-runs/{run_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.registerScenarioTest))))
	mux.HandleFunc("POST /v1/dev/test-runs/{run_id}/suspend-resume", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.scenarioSuspendResume))))
	mux.HandleFunc("GET /v1/dev/test-runs/{run_id}/suspend-resume", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.scenarioSuspendResume))))
	mux.HandleFunc("GET /v1/dev/test-runs/{run_id}/efficiency", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.getScenarioEfficiency))))
	mux.HandleFunc("POST /v1/dev/test-runs/{run_id}/actions/seal", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.sealScenarioTestActions))))
	mux.HandleFunc("POST /v1/dev/test-runs/{run_id}/objects", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createScenarioObjects))))
	mux.HandleFunc("POST /v1/dev/test-runs/{run_id}/objects/seal", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.sealScenarioObjects))))
	mux.HandleFunc("DELETE /v1/dev/test-runs/{run_id}/objects", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteScenarioObjects))))
	mux.HandleFunc("POST /v1/dev/test-runs/{run_id}/postgres", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createScenarioPostgres))))
	mux.HandleFunc("POST /v1/dev/test-runs/{run_id}/postgres/seal", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.sealScenarioPostgres))))
	mux.HandleFunc("DELETE /v1/dev/test-runs/{run_id}/postgres", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteScenarioPostgres))))
	mux.HandleFunc("PUT /v1/dev/test-runs/{run_id}/chaos", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.injectScenarioTestChaos))))
	mux.HandleFunc("DELETE /v1/dev/test-runs/{run_id}/chaos", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.clearScenarioTestChaos))))
	mux.HandleFunc("GET /v1/dev/test-runs/{run_id}/chaos/matches", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.getScenarioTestChaosMatches))))
	mux.HandleFunc("DELETE /v1/dev/test-runs/{run_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteScenarioTest))))
	mux.HandleFunc("POST /v1/dev/sessions/{project}/syncs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.recordDevSync)))))
	mux.HandleFunc("POST /v1/dev/sessions/{project}/seed", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.seedDevSessionFromEnvironmentBranch)))))
	mux.HandleFunc("POST /v1/dev/sessions/{project}/postgres/local-logins", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.issueDevPostgresLocalLogin)))))
	mux.HandleFunc("DELETE /v1/dev/sessions/{project}/postgres/local-logins/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.revokeDevPostgresLocalLogin)))))
	mux.HandleFunc("GET /v1/dev/sessions/{project}/history", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listDevSyncHistory))))
	mux.HandleFunc("GET /v1/apps/{slug}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployTargetReadSurface...)(s.getApp))))
	// App-owned raw TCP listeners. The public port is stable and the
	// listener can be fail-closed without changing the app deployment.
	mux.HandleFunc("GET /v1/apps/{slug}/tcp-listeners", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAppTCPListeners))))
	mux.HandleFunc("GET /v1/apps/{slug}/tcp-listeners/{name}/tls-status", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appTCPListenerTLSStatus))))
	mux.HandleFunc("POST /v1/apps/{slug}/tcp-listeners", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createAppTCPListener)))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/tcp-listeners/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateAppTCPListener))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/tcp-listeners/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteAppTCPListener))))
	// UDP listeners require an explicit enable after creation.
	mux.HandleFunc("GET /v1/apps/{slug}/udp-listeners", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAppUDPListeners))))
	mux.HandleFunc("POST /v1/apps/{slug}/udp-listeners", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createAppUDPListener)))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/udp-listeners/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateAppUDPListener))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/udp-listeners/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteAppUDPListener))))
	// ADR-120: end-customer identity and credential management. Reads use
	// the normal app-read scope; mutations require deploy-write + MFA and
	// are idempotency-aware so a retry never mints a second plaintext key.
	mux.HandleFunc("GET /v1/apps/{slug}/consumers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAPIConsumers))))
	mux.HandleFunc("POST /v1/apps/{slug}/consumers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createAPIConsumer)))))
	mux.HandleFunc("GET /v1/apps/{slug}/consumers/{consumer_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAPIConsumer))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/consumers/{consumer_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.revokeAPIConsumer))))
	mux.HandleFunc("GET /v1/apps/{slug}/consumers/{consumer_id}/keys", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listConsumerKeys))))
	mux.HandleFunc("GET /v1/apps/{slug}/consumers/{consumer_id}/usage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAPIConsumerUsage))))
	// This endpoint returns plaintext once; generic idempotency storage must not cache it.
	mux.HandleFunc("POST /v1/apps/{slug}/consumers/{consumer_id}/keys", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createConsumerKey))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/consumers/{consumer_id}/keys/{key_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.revokeConsumerKey))))
	// One account-level end customer may own consumers and hostnames across apps.
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/flags", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getFeatureFlags)))
	mux.HandleFunc("PUT /v1/projects/{slug}/environments/{environment}/flags", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateFeatureFlags))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/flags/versions", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listFeatureFlagVersions)))
	// ADR 20261114150000 §4: owner, expiry, staleness and evaluation per flag.
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/flags/lifecycle", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getFeatureFlagLifecycle)))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/flags/notifications", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getFlagNotifications)))
	mux.HandleFunc("PUT /v1/projects/{slug}/environments/{environment}/flags/notifications", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.setFlagNotifications))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/experiments", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listFlagExperiments)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/experiments", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createFlagExperiment))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/experiments/{key}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getFlagExperiment)))
	mux.HandleFunc("DELETE /v1/projects/{slug}/environments/{environment}/experiments/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteFlagExperiment))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/experiments/{key}/start", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.startFlagExperiment))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/experiments/{key}/stop", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.stopFlagExperiment))))
	// ADR 20261117084505: product analytics; every route is a bounded read.
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/events", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getInsightEvents)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/events/compare", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.postInsightTrendComparison)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/events/pair", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.postInsightTrendEventPair)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/events/periods", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.postInsightTrendPeriods)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/events/release-comparison", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.postInsightTrendReleaseComparison))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/events/accounts", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.postInsightEventAccounts)))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/accounts/{customer}/activity", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getInsightAccountActivity)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/paths", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.postInsightEventPaths)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/paths/accounts", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.postInsightEventPathAccounts)))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/event-catalog", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getInsightEventCatalog)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/funnel", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.postInsightFunnel)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/funnel/periods", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.postInsightFunnelPeriods)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/funnel/accounts", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.postInsightFunnelAccounts)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/funnel/drop-off", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.postInsightFunnelDropOff)))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/saved-cohorts", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listSavedAccountCohorts)))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/saved-cohorts/{cohort_id}/retention-follow-up", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getRetentionFollowUp)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/saved-cohorts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createSavedAccountCohort))))
	mux.HandleFunc("DELETE /v1/projects/{slug}/environments/{environment}/insights/saved-cohorts/{cohort_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteSavedAccountCohort))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/retention", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.postInsightRetention)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/retention/compare", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.postInsightRetentionComparison)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/retention/accounts", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.postInsightRetentionAccounts)))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/requests", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getInsightRequests)))
	// ADR-20261122190000: saved insights, run and exported by project readers.
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/notification-channels", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.listSavedInsightChannels))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/saved", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listSavedInsights)))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/dashboards", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listAnalyticsDashboards)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/dashboards", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createAnalyticsDashboard))))
	mux.HandleFunc("PUT /v1/projects/{slug}/environments/{environment}/insights/dashboards/{dashboard}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateAnalyticsDashboard))))
	mux.HandleFunc("DELETE /v1/projects/{slug}/environments/{environment}/insights/dashboards/{dashboard}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteAnalyticsDashboard))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/saved", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createSavedInsight))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getSavedInsight)))
	mux.HandleFunc("PUT /v1/projects/{slug}/environments/{environment}/insights/saved/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.replaceSavedInsight))))
	mux.HandleFunc("DELETE /v1/projects/{slug}/environments/{environment}/insights/saved/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteSavedInsight))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/run", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.runSavedInsight)))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listSavedFunnelAlerts)))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getSavedFunnelAlert)))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/retention-alert-history/{alert_id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getSavedRetentionAlert)))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/missed-accounts", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getSavedRetentionAlertAccounts)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/retention-alert-history/{alert_id}/segments/{segment}/follow-up-cohort", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.saveRetentionFollowUpCohort))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getFunnelAlertReleaseComparison))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/alert-history/{alert_id}/release-comparison/{activation}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.saveFunnelAlertReleaseComparison))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/release-comparison/{activation}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getSavedFunnelReleaseComparison))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/release-comparison/{activation}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.saveSavedFunnelReleaseComparison))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/deployment-changes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listDeploymentTrafficChanges))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/deployment-comparison/{change}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getFunnelDeploymentComparison))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/saved/{key}/deployment-comparison/{change}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.saveFunnelDeploymentComparison))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/funnel-release-monitor", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getFunnelReleaseMonitor))))
	mux.HandleFunc("PUT /v1/projects/{slug}/environments/{environment}/insights/funnel-release-monitor", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putFunnelReleaseMonitor))))
	mux.HandleFunc("DELETE /v1/projects/{slug}/environments/{environment}/insights/funnel-release-monitor", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteFunnelReleaseMonitor))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listAnalyticsReleaseReviews)))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAnalyticsReleaseReview)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createAnalyticsReleaseReview))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/retention/accounts", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.postRetentionReleaseAccounts)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/funnel/drop-off", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.postReleaseFunnelDropOff))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/funnel/drop-off/accounts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.postReleaseFunnelDropOffAccounts))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listReleaseRecoveries))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createReleaseRecovery))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getReleaseRecovery))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/accounts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listReleaseRecoveryAccounts))))
	mux.HandleFunc("PUT /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/fix", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.setReleaseRecoveryFix))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.validateReleaseRecoveryFix))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listReleaseRecoveryValidationAccounts))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.compareReleaseRecoveryValidationRetention))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.releaseRecoveryRetentionSnapshot))))
	mux.HandleFunc("PUT /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/snapshot", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.releaseRecoveryRetentionSnapshot))))
	mux.HandleFunc("PUT /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/retention/schedule", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.scheduleReleaseRecoveryRetention))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/release-reviews/{review}/recoveries/{recovery}/validation/accounts/cohort", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createReleaseRecoveryValidationCohort))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/event-names", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.registerInsightEventNames))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/keys", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listAnalyticsIngestKeys)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/keys", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createAnalyticsIngestKey))))
	mux.HandleFunc("DELETE /v1/projects/{slug}/environments/{environment}/insights/keys/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.revokeAnalyticsIngestKey))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/settings", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAnalyticsSettings)))
	mux.HandleFunc("PATCH /v1/projects/{slug}/environments/{environment}/insights/settings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateAnalyticsSettings))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/export", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.exportAnalyticsEvents)))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/insights/export/destinations", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listAnalyticsExportDestinations)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/insights/export/destinations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createAnalyticsExportDestination))))
	mux.HandleFunc("DELETE /v1/projects/{slug}/environments/{environment}/insights/export/destinations/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteAnalyticsExportDestination))))
	// First-party website counts have a separate limit from account and sign-in traffic.
	mux.Handle("POST /v1/analytics/organic", middleware.AuthLimit(middleware.AuthLimitConfig{
		Log: s.log, MaxFailures: 60, CountStatuses: []int{middleware.CountEveryAttempt},
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.signupMetrics == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		organic.Record(w, r, s.signupMetrics.organic)
	})))
	// Ingest-key authenticated (ADR 20261205221000 §2); no account token.
	mux.HandleFunc("OPTIONS /v1/events", ingestAnalyticsEventsPreflight)
	mux.Handle("POST /v1/events", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.ingestAnalyticsEvents)))
	// ADR 20261119102741 §3: analytics cohorts, targeted with gregale.cohort.
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/cohorts", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listInsightCohorts)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/cohorts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createInsightCohort))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/cohorts/{key}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getInsightCohort)))
	mux.HandleFunc("PATCH /v1/projects/{slug}/environments/{environment}/cohorts/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateInsightCohort))))
	mux.HandleFunc("DELETE /v1/projects/{slug}/environments/{environment}/cohorts/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteInsightCohort))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/cohorts/{key}/refresh", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.refreshInsightCohort))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/experiments/{key}/ship", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.shipFlagExperiment))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/experiments/{key}/results", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getFlagExperimentResults)))
	// ADR 20261119173702 §2: exclusive layers and the environment holdout.
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/experiment-layers", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listFlagExperimentLayers)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/experiment-layers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createFlagExperimentLayer))))
	mux.HandleFunc("DELETE /v1/projects/{slug}/environments/{environment}/experiment-layers/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteFlagExperimentLayer))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/experiment-holdout", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getFlagExperimentHoldout)))
	mux.HandleFunc("PUT /v1/projects/{slug}/environments/{environment}/experiment-holdout", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.setFlagExperimentHoldout))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/experiment-holdout/report", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getFlagExperimentHoldoutReport)))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/flags/rollback", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.rollbackFeatureFlags))))
	// ADR-20261104120000: enable the crons a full clone copied paused into a stage.
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/automation/resume", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.resumeEnvironmentAutomation))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/flags/{key}/rollout/promote", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.promoteFeatureFlagRollout))))
	// ADR-20261117215858 §3: the kill switch, the one flag write agents make without approval.
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/flags/{key}/kill", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.killFeatureFlag))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/flags/{key}/inspect", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.inspectFeatureFlag)))
	mux.Handle("GET /v1/runtime/flags", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.runtimeFeatureFlags)))
	mux.Handle("POST /v1/runtime/flags/events", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.runtimeFeatureFlagEvents)))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/flags/{key}/requests", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listFeatureFlagEvidence)))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/flags/{key}/outcomes", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listFeatureFlagOutcomes)))
	mux.HandleFunc("GET /v1/account/platform-tenants", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listPlatformTenants))))
	mux.HandleFunc("POST /v1/account/platform-tenants", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createPlatformTenant)))))
	mux.HandleFunc("POST /v1/account/platform-tenants/apply", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.applyPlatformTenant)))))
	mux.HandleFunc("POST /v1/account/platform-tenants/{id}/reconciliation-plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.planPlatformTenantReconciliation))))
	mux.HandleFunc("POST /v1/account/platform-tenants/{id}/offboarding-plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.planPlatformTenantOffboarding))))
	mux.HandleFunc("POST /v1/account/platform-tenants/{id}/offboarding-plan/apply", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireIdempotency(s.applyPlatformTenantOffboarding)))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/offboardings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listPlatformTenantOffboardingReceipts))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/offboardings/{receipt_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getPlatformTenantOffboardingReceipt))))
	mux.HandleFunc("POST /v1/account/platform-tenants/{id}/reconciliation-plan/apply", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireIdempotency(s.applyPlatformTenantReconciliation)))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/reconciliations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listPlatformTenantReconciliationReceipts))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/reconciliations/{receipt_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getPlatformTenantReconciliationReceipt))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getPlatformTenant))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/activation", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getPlatformTenantActivation))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/hostname-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getPlatformTenantHostnamePolicy))))
	mux.HandleFunc("PUT /v1/account/platform-tenants/{id}/hostname-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.setPlatformTenantHostnamePolicy))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/credentials", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listPlatformTenantCredentials))))
	mux.HandleFunc("POST /v1/account/platform-tenants/{id}/credentials/apply", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.applyPlatformTenantCredentials))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/credential-policy", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getPlatformTenantCredentialPolicy)))
	mux.HandleFunc("PUT /v1/account/platform-tenants/{id}/credential-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.setPlatformTenantCredentialPolicy))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/consumer-provisioning-policy", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getPlatformTenantConsumerProvisioningPolicy)))
	mux.HandleFunc("PUT /v1/account/platform-tenants/{id}/consumer-provisioning-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.setPlatformTenantConsumerProvisioningPolicy))))
	// Downstream tenant bearers are distinct, tenant-bound capabilities with
	// explicit narrow self-service scopes. Plaintext is returned
	// once and never cached.
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/access-tokens", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.listPlatformTenantAccessTokens))))
	mux.HandleFunc("POST /v1/account/platform-tenants/{id}/access-tokens", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.createPlatformTenantAccessToken))))
	mux.HandleFunc("DELETE /v1/account/platform-tenants/{id}/access-tokens/{token_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.revokePlatformTenantAccessToken))))
	mux.HandleFunc("PATCH /v1/account/platform-tenants/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.setPlatformTenantStatus))))
	mux.HandleFunc("POST /v1/account/platform-tenants/{id}/consumers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.linkPlatformTenantConsumer)))))
	mux.HandleFunc("POST /v1/account/platform-tenants/{id}/surfaces", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.linkPlatformTenantSurface)))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/usage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getPlatformTenantUsage))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/activity", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listPlatformTenantActivity))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/request-budget", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getPlatformTenantRequestBudget))))
	mux.HandleFunc("PUT /v1/account/platform-tenants/{id}/request-budget", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.setPlatformTenantRequestBudget))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/rate-cards", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listPlatformTenantRateCards))))
	// ADR-1307: tenant plans bundle card terms and a request budget.
	mux.HandleFunc("GET /v1/account/platform-tenant-plans", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.tenantPlans.ListPlans))))
	mux.HandleFunc("POST /v1/account/platform-tenant-plans", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.tenantPlans.CreatePlan)))))
	mux.HandleFunc("GET /v1/account/platform-tenant-plans/{plan_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.tenantPlans.GetPlan))))
	mux.HandleFunc("PUT /v1/account/platform-tenant-plans/{plan_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.tenantPlans.UpdatePlan))))
	// ADR-20261221215854: named features, the routes that need them, and grants.
	mux.HandleFunc("GET /v1/account/platform-tenant-features", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.tenantPlans.ListFeatures))))
	mux.HandleFunc("POST /v1/account/platform-tenant-features", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.tenantPlans.CreateFeature)))))
	mux.HandleFunc("PATCH /v1/account/platform-tenant-features/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.tenantPlans.RenameFeature))))
	mux.HandleFunc("DELETE /v1/account/platform-tenant-features/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.tenantPlans.DeleteFeature))))
	mux.HandleFunc("GET /v1/apps/{slug}/tenant-feature-routes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.tenantPlans.ListFeatureRoutes))))
	mux.HandleFunc("POST /v1/apps/{slug}/tenant-feature-routes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.tenantPlans.CreateFeatureRoute)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/tenant-feature-routes/{route_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.tenantPlans.DeleteFeatureRoute))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/features", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.tenantPlans.GetTenantFeatures))))
	mux.HandleFunc("PUT /v1/account/platform-tenants/{id}/feature-grants/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.tenantPlans.GrantFeature))))
	mux.HandleFunc("DELETE /v1/account/platform-tenants/{id}/feature-grants/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.tenantPlans.RevokeFeature))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/plan-assignments", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.tenantPlans.ListAssignments))))
	mux.HandleFunc("POST /v1/account/platform-tenants/{id}/upgrade-link", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.tenantPlans.MintUpgradeLink))))
	// ADR-20261224150000: the internal customer-outreach capability.
	mux.HandleFunc("GET /v1/account/customer-outreach", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.outreach.Get))))
	mux.HandleFunc("PUT /v1/account/customer-outreach/triggers/{trigger}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.outreach.PutTrigger))))
	mux.HandleFunc("PUT /v1/account/customer-outreach/keys/{app}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.outreach.PutKey))))
	mux.HandleFunc("DELETE /v1/account/customer-outreach/keys/{app}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.outreach.DeleteKey))))
	mux.HandleFunc("GET /v1/account/customer-outreach/messages", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.outreach.ListMessages))))
	mux.HandleFunc("GET /v1/account/customer-outreach/messages/{message_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.outreach.GetMessage))))
	mux.HandleFunc("POST /v1/account/customer-outreach/messages/{message_id}/approve", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.outreach.Approve))))
	mux.HandleFunc("POST /v1/account/customer-outreach/messages/{message_id}/dismiss", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.outreach.Dismiss))))
	mux.HandleFunc("PUT /v1/account/platform-tenants/{id}/outreach-stop", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.outreach.PutStop))))
	mux.HandleFunc("DELETE /v1/account/platform-tenants/{id}/outreach-stop", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.outreach.DeleteStop))))
	// ADR-20261222164500 slice 2: the internal agent-offers capability.
	mux.HandleFunc("GET /v1/agent-offers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentOffers.ListOffers))))
	mux.HandleFunc("GET /v1/agent-offers/{agent}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentOffers.GetOffer))))
	mux.HandleFunc("GET /v1/agent-offers/{agent}/ratings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentOffers.ListRatings))))
	mux.HandleFunc("PUT /v1/agent-offers/{agent}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOffers.PutOffer))))
	mux.HandleFunc("DELETE /v1/agent-offers/{agent}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOffers.WithdrawOffer))))
	mux.HandleFunc("GET /v1/account/platform-tenant-plans/{plan_id}/agents", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentOffers.ListPlanAgents))))
	mux.HandleFunc("PUT /v1/account/platform-tenant-plans/{plan_id}/agents/{agent}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOffers.PutPlanAgent))))
	mux.HandleFunc("DELETE /v1/account/platform-tenant-plans/{plan_id}/agents/{agent}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOffers.DeletePlanAgent))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/agent-charges", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentOffers.ListCharges))))
	mux.HandleFunc("POST /v1/account/platform-tenants/{id}/agent-charges/{run_id}/waive", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOffers.WaiveCharge))))
	// ADR-20261230092924: a customer disputes a charge and the seller answers.
	mux.HandleFunc("GET /v1/account/agent-charge-disputes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentOffers.ListDisputes))))
	mux.HandleFunc("POST /v1/account/platform-tenants/{id}/agent-charges/{run_id}/dispute", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOffers.DecideDispute))))
	mux.HandleFunc("POST /v1/platform-tenant-self/agent-runs/{id}/dispute", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRun)(s.agentOffers.OpenSelfDispute)))
	// Slice 3: a tenant's own model keys. Only the tenant can store one.
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/agent-model-keys", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentOffers.ListModelKeys))))
	mux.HandleFunc("DELETE /v1/account/platform-tenants/{id}/agent-model-keys/{provider}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOffers.DeleteModelKey))))
	mux.HandleFunc("GET /v1/platform-tenant-self/agent-model-keys", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentKeysManage)(s.agentOffers.ListSelfModelKeys)))
	mux.HandleFunc("PUT /v1/platform-tenant-self/agent-model-keys/{provider}", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentKeysManage)(s.agentOffers.PutSelfModelKey)))
	mux.HandleFunc("DELETE /v1/platform-tenant-self/agent-model-keys/{provider}", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentKeysManage)(s.agentOffers.DeleteSelfModelKey)))
	// Slice 4: what a customer sees and starts, and the seller's limits on it.
	mux.HandleFunc("GET /v1/account/agent-customer-settings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentOffers.GetCustomerSettings))))
	mux.HandleFunc("PUT /v1/account/agent-customer-settings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOffers.PutCustomerSettings))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/agent-settings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentOffers.GetTenantSettings))))
	mux.HandleFunc("PUT /v1/account/platform-tenants/{id}/agent-settings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOffers.PutTenantSettings))))
	mux.HandleFunc("GET /v1/platform-tenant-self/agents", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRead)(s.agentOffers.ListSelfAgents)))
	mux.HandleFunc("GET /v1/platform-tenant-self/agent-usage", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRead)(s.agentOffers.GetSelfUsage)))
	mux.HandleFunc("GET /v1/platform-tenant-self/agent-runs", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRead)(s.agentOffers.ListSelfRuns)))
	mux.HandleFunc("GET /v1/platform-tenant-self/agent-runs/{id}", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRead)(s.agentOffers.GetSelfRun)))
	mux.HandleFunc("GET /v1/platform-tenant-self/agent-runs/{id}/events", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRead)(s.agentOffers.ListSelfRunEvents)))
	mux.HandleFunc("GET /v1/platform-tenant-self/agent-runs/{id}/outputs", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRead)(s.agentOffers.GetSelfRunOutputs)))
	mux.HandleFunc("GET /v1/platform-tenant-self/agent-runs/{id}/outputs/files/{name...}", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRead)(s.agentOffers.GetSelfRunFile)))
	mux.HandleFunc("POST /v1/platform-tenant-self/agents/{agent}/runs", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRun)(s.agentOffers.CreateSelfRun)))
	mux.HandleFunc("DELETE /v1/platform-tenant-self/agent-runs/{id}", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRun)(s.agentOffers.CancelSelfRun)))
	mux.HandleFunc("PUT /v1/platform-tenant-self/agent-runs/{id}/rating", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRun)(s.agentOffers.PutSelfRating)))
	mux.HandleFunc("DELETE /v1/platform-tenant-self/agent-runs/{id}/rating", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRun)(s.agentOffers.DeleteSelfRating)))
	mux.HandleFunc("GET /v1/platform-tenant-self/agent-runs/{id}/approvals", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsApprove)(s.agentOffers.ListSelfApprovals)))
	mux.HandleFunc("POST /v1/platform-tenant-self/agent-runs/{id}/approvals/{approval_id}", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsApprove)(s.agentOffers.DecideSelfApproval)))
	// Amendment 8: runs a customer schedules, and how the hosted page looks.
	mux.HandleFunc("GET /v1/platform-tenant-self/agent-schedules", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRead)(s.agentOffers.ListSelfSchedules)))
	mux.HandleFunc("POST /v1/platform-tenant-self/agents/{agent}/schedules", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRun)(s.agentOffers.CreateSelfSchedule)))
	mux.HandleFunc("PUT /v1/platform-tenant-self/agent-schedules/{id}", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRun)(s.agentOffers.UpdateSelfSchedule)))
	mux.HandleFunc("DELETE /v1/platform-tenant-self/agent-schedules/{id}", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRun)(s.agentOffers.DeleteSelfSchedule)))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/agent-schedules", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentOffers.ListTenantSchedules))))
	mux.HandleFunc("DELETE /v1/account/platform-tenants/{id}/agent-schedules/{schedule_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOffers.DeleteTenantSchedule))))
	mux.HandleFunc("GET /v1/account/agent-page", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentOffers.GetSellerPage))))
	mux.HandleFunc("PUT /v1/account/agent-page", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOffers.PutSellerPage))))
	mux.HandleFunc("PUT /v1/account/agent-page/logo", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOffers.PutSellerLogo))))
	// ADR-20261227203000: strangers sign up on the seller's public page.
	mux.HandleFunc("GET /v1/account/agent-signups", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentOffers.ListSignups))))
	mux.HandleFunc("PUT /v1/account/platform-tenants/{id}/agent-standing", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOffers.PutStanding))))
	// ADR-20261231165000: the widget on a seller's sites.
	mux.HandleFunc("GET /v1/account/agent-widget", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentOffers.GetWidget))))
	mux.HandleFunc("PUT /v1/account/agent-widget", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOffers.PutWidget))))
	mux.HandleFunc("DELETE /v1/account/agent-widget", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOffers.DeleteWidget))))
	mux.HandleFunc("GET /v1/customer-agents/widget.js", s.agentOffers.WidgetScript)
	mux.HandleFunc("GET /v1/customer-agents/widget", s.agentOffers.Widget)
	mux.HandleFunc("GET /v1/customer-agents/widget/public", s.agentOffers.WidgetView)
	mux.HandleFunc("GET /v1/customer-agents/widget/logo", s.agentOffers.WidgetLogo)
	mux.HandleFunc("POST /v1/customer-agents/widget/signup", s.agentOffers.WidgetSignup)
	mux.HandleFunc("POST /v1/customer-agents/widget/session", s.agentOffers.OpenWidget)
	mux.HandleFunc("GET /v1/customer-agents/widget/session", s.agentOffers.GetWidgetSession)
	mux.HandleFunc("DELETE /v1/customer-agents/widget/session", s.agentOffers.CloseWidgetSession)
	mux.HandleFunc("POST /v1/customer-agents/widget/page-link", s.agentWidgetCall(s.agentOffers.WidgetPageLink))
	mux.HandleFunc("GET /v1/customer-agents/widget/self/{path...}", s.agentWidgetCall(s.agentOffers.WidgetCall))
	mux.HandleFunc("POST /v1/customer-agents/widget/self/{path...}", s.agentWidgetCall(s.agentOffers.WidgetCall))
	mux.HandleFunc("PUT /v1/customer-agents/widget/self/{path...}", s.agentWidgetCall(s.agentOffers.WidgetCall))
	mux.HandleFunc("DELETE /v1/customer-agents/widget/self/{path...}", s.agentWidgetCall(s.agentOffers.WidgetCall))
	mux.HandleFunc("GET /v1/customer-agents/public", s.agentOffers.PublicListing)
	mux.HandleFunc("GET /v1/customer-agents/public/logo", s.agentOffers.PublicLogo)
	mux.HandleFunc("POST /v1/customer-agents/signup", s.agentOffers.Signup)
	mux.HandleFunc("POST /v1/customer-agents/signup/auth", s.agentOffers.SignupAuth)
	mux.HandleFunc("POST /v1/customer-agents/signup/link", s.agentOffers.SignupLink)
	mux.HandleFunc("DELETE /v1/account/agent-page/logo", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOffers.DeleteSellerLogo))))
	// Amendment 9: files, conversations and a webhook of the customer's own.
	mux.HandleFunc("GET /v1/platform-tenant-self/agent-webhook", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRun)(s.agentOffers.GetSelfWebhook)))
	mux.HandleFunc("PUT /v1/platform-tenant-self/agent-webhook", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRun)(s.agentOffers.PutSelfWebhook)))
	mux.HandleFunc("DELETE /v1/platform-tenant-self/agent-webhook", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRun)(s.agentOffers.DeleteSelfWebhook)))
	mux.HandleFunc("POST /v1/platform-tenant-self/agents/{agent}/files", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRun)(s.agentOffers.UploadSelfFiles)))
	mux.HandleFunc("POST /v1/platform-tenant-self/agents/{agent}/conversations", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRun)(s.agentOffers.CreateSelfConversation)))
	mux.HandleFunc("GET /v1/platform-tenant-self/agent-conversations", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRead)(s.agentOffers.ListSelfConversations)))
	mux.HandleFunc("GET /v1/platform-tenant-self/agent-conversations/{id}", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRead)(s.agentOffers.GetSelfConversation)))
	mux.HandleFunc("DELETE /v1/platform-tenant-self/agent-conversations/{id}", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRun)(s.agentOffers.DeleteSelfConversation)))
	mux.HandleFunc("GET /v1/platform-tenant-self/agent-conversations/{id}/messages", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRead)(s.agentOffers.ListSelfMessages)))
	mux.HandleFunc("POST /v1/platform-tenant-self/agent-conversations/{id}/messages", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRun)(s.agentOffers.SendSelfMessage)))
	mux.HandleFunc("POST /v1/platform-tenant-self/agent-conversations/{id}/stop", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRun)(s.agentOffers.StopSelfConversation)))
	// ADR-20270101104445: a person of the seller's takes over a customer's chat.
	mux.HandleFunc("POST /v1/platform-tenant-self/agent-conversations/{id}/person", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRun)(s.agentOffers.AskSelfPerson)))
	mux.HandleFunc("DELETE /v1/platform-tenant-self/agent-conversations/{id}/person", s.authLimited(s.requireScope(api.ScopePlatformTenantAgentsRun)(s.agentOffers.EndSelfPerson)))
	mux.HandleFunc("GET /v1/account/agent-inbox", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentOffers.GetInbox))))
	mux.HandleFunc("PUT /v1/account/agent-inbox", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOffers.PutInbox))))
	mux.HandleFunc("GET /v1/account/agent-chats", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentOffers.Staff(agentoffers.StaffList)))))
	mux.HandleFunc("GET /v1/account/agent-chats/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentOffers.Staff(agentoffers.StaffGet)))))
	mux.HandleFunc("GET /v1/account/agent-chats/{id}/messages", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentOffers.Staff(agentoffers.StaffMessages)))))
	mux.HandleFunc("POST /v1/account/agent-chats/{id}/join", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOffers.Staff(agentoffers.StaffJoin)))))
	mux.HandleFunc("POST /v1/account/agent-chats/{id}/messages", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOffers.Staff(agentoffers.StaffAnswer)))))
	mux.HandleFunc("POST /v1/account/agent-chats/{id}/leave", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOffers.Staff(agentoffers.StaffLeave)))))
	mux.HandleFunc("GET /v1/agent-inbox", s.agentOffers.Inbox)
	mux.HandleFunc("GET /v1/agent-inbox.js", s.agentOffers.InboxScript)
	mux.HandleFunc("POST /v1/agent-inbox/link", s.agentOffers.MailInboxLink)
	mux.HandleFunc("POST /v1/agent-inbox/session", s.agentOffers.OpenInbox)
	mux.HandleFunc("GET /v1/agent-inbox/session", s.agentOffers.GetInboxSession)
	mux.HandleFunc("DELETE /v1/agent-inbox/session", s.agentOffers.CloseInbox)
	mux.HandleFunc("GET /v1/agent-inbox/chats", s.agentInboxCall(agentoffers.StaffList))
	mux.HandleFunc("GET /v1/agent-inbox/chats/{id}", s.agentInboxCall(agentoffers.StaffGet))
	mux.HandleFunc("GET /v1/agent-inbox/chats/{id}/messages", s.agentInboxCall(agentoffers.StaffMessages))
	mux.HandleFunc("POST /v1/agent-inbox/chats/{id}/join", s.agentInboxCall(agentoffers.StaffJoin))
	mux.HandleFunc("POST /v1/agent-inbox/chats/{id}/messages", s.agentInboxCall(agentoffers.StaffAnswer))
	mux.HandleFunc("POST /v1/agent-inbox/chats/{id}/leave", s.agentInboxCall(agentoffers.StaffLeave))
	// Slice 5: the hosted page. A link the seller mints becomes a browser's
	// session, the only credential of the /v1/customer-agents routes.
	mux.HandleFunc("POST /v1/account/platform-tenants/{id}/agents-link", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOffers.MintPageLink))))
	mux.HandleFunc("DELETE /v1/account/platform-tenants/{id}/agents-link", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOffers.EndPageSessions))))
	mux.HandleFunc("POST /v1/customer-agents/email", s.agentOffers.EmailLink)
	mux.HandleFunc("GET /v1/customer-agents", s.agentOffers.Page)
	mux.HandleFunc("GET /v1/customer-agents.js", s.agentOffers.PageScript)
	mux.HandleFunc("GET /v1/customer-agents.css", s.agentOffers.PageStyle)
	mux.HandleFunc("POST /v1/customer-agents/session", s.agentOffers.OpenPage)
	mux.HandleFunc("GET /v1/customer-agents/session", s.agentOffers.GetPageSession)
	mux.HandleFunc("DELETE /v1/customer-agents/session", s.agentOffers.ClosePage)
	mux.HandleFunc("GET /v1/customer-agents/self/{path...}", s.agentPageCall())
	mux.HandleFunc("POST /v1/customer-agents/self/{path...}", s.agentPageCall())
	mux.HandleFunc("PUT /v1/customer-agents/self/{path...}", s.agentPageCall())
	mux.HandleFunc("DELETE /v1/customer-agents/self/{path...}", s.agentPageCall())
	mux.HandleFunc("GET /v1/account/customers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.customers.List))))
	mux.HandleFunc("GET /v1/account/customers/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.customers.Get))))
	mux.HandleFunc("GET /v1/apps/{slug}/auth-customers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.authCustomers.Get))))
	mux.HandleFunc("PUT /v1/apps/{slug}/auth-customers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.authCustomers.Link))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/auth-customers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.authCustomers.Unlink))))
	mux.HandleFunc("POST /v1/account/platform-tenants/{id}/plan-assignments", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.tenantPlans.AssignPlan)))))
	mux.HandleFunc("POST /v1/account/platform-tenants/{id}/rate-cards", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createPlatformTenantRateCard)))))
	// ADR-1322, ADR-1324: tenant trials and the account's tenant overdue rule.
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/trial", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.consumerControls.GetTenantTrial))))
	mux.HandleFunc("PUT /v1/account/platform-tenants/{id}/trial", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.consumerControls.PutTenantTrial))))
	mux.HandleFunc("DELETE /v1/account/platform-tenants/{id}/trial", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.consumerControls.EndTenantTrial))))
	mux.HandleFunc("GET /v1/account/platform-tenant-billing-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.consumerControls.GetTenantBillingPolicy))))
	mux.HandleFunc("PUT /v1/account/platform-tenant-billing-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.consumerControls.PutTenantBillingPolicy))))
	mux.HandleFunc("DELETE /v1/account/platform-tenant-billing-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.consumerControls.DeleteTenantBillingPolicy))))
	mux.HandleFunc("GET /v1/account/platform-tenant-overdue-holds", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.consumerControls.ListTenantOverdueHolds))))
	// ADR-20261019100331: tenant prepaid credit and monthly spend caps.
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/credits", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.consumerCredits.ListTenantCredits))))
	mux.HandleFunc("POST /v1/account/platform-tenants/{id}/credits", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.consumerCredits.CreateTenantCredit)))))
	mux.HandleFunc("DELETE /v1/account/platform-tenants/{id}/credits/{credit_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.consumerCredits.VoidTenantCredit))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/spend-cap", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.consumerCredits.GetTenantSpendCap))))
	mux.HandleFunc("PUT /v1/account/platform-tenants/{id}/spend-cap", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.consumerCredits.PutTenantSpendCap))))
	mux.HandleFunc("DELETE /v1/account/platform-tenants/{id}/spend-cap", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.consumerCredits.DeleteTenantSpendCap))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/usage-statements", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listPlatformTenantStatements))))
	mux.HandleFunc("POST /v1/account/platform-tenants/{id}/usage-statements", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createPlatformTenantStatement)))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/usage-statements/{statement_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getPlatformTenantStatement))))
	mux.HandleFunc("POST /v1/account/platform-tenants/{id}/usage-statements/{statement_id}/finalize", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.finalizePlatformTenantStatement)))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/usage-statements/{statement_id}/handoff", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getPlatformTenantStatementHandoff))))
	mux.HandleFunc("POST /v1/account/platform-tenants/{id}/usage-statements/{statement_id}/handoff", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.claimPlatformTenantStatement)))))
	// ADR-1502: export finalized statements to the account's own Stripe as draft invoices.
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/usage-statements/{statement_id}/invoice", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.statementInvoices.GetPlatformTenantStatementExport))))
	mux.HandleFunc("POST /v1/account/platform-tenants/{id}/usage-statements/{statement_id}/invoice", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireVerifiedEmail(s.requireStepUp(5*time.Minute)(s.idempotent(s.statementInvoices.ExportPlatformTenantStatement)))))))
	mux.HandleFunc("GET /v1/account/billing-connections/{provider}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.statementInvoices.GetBillingConnection))))
	mux.HandleFunc("PUT /v1/account/billing-connections/{provider}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(s.statementInvoices.PutBillingConnection))))
	mux.HandleFunc("PUT /v1/account/billing-connections/stripe/setup", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(s.statementInvoices.PutStripeSetup))))
	mux.HandleFunc("DELETE /v1/account/billing-connections/{provider}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(s.statementInvoices.DeleteBillingConnection))))
	mux.HandleFunc("GET /v1/account/statement-invoices", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.statementInvoices.ListInvoices)))) // ADR-1504
	mux.HandleFunc("POST /v1/account/statement-invoices/{statement_id}/refresh", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.statementInvoices.RefreshStripePayment))))
	mux.HandleFunc("GET /v1/account/statement-invoices/{statement_id}/send", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.statementInvoices.ReviewStripeInvoiceSend))))
	mux.HandleFunc("POST /v1/account/statement-invoices/{statement_id}/send", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireVerifiedEmail(s.requireStepUp(5*time.Minute)(s.statementInvoices.SendReviewedStripeInvoice))))))
	// Month-end billing runs (ADR-1503).
	// Billing runs, their schedule and statement invoice exports can invoice
	// or charge the customer's own end customers through the connected
	// provider, so they need a full-access key, a verified email and a fresh
	// step-up, like a paid-plan change (F13-1, ADR-20261114120000). Deleting
	// the schedule only stops charges and keeps deploy:write.
	mux.HandleFunc("POST /v1/account/billing-runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireVerifiedEmail(s.requireStepUp(5*time.Minute)(s.idempotent(s.billingRuns.CreateRun)))))))
	mux.HandleFunc("GET /v1/account/billing-runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.billingRuns.ListRuns))))
	mux.HandleFunc("GET /v1/account/billing-runs/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.billingRuns.GetRun))))
	mux.HandleFunc("GET /v1/account/billing-runs/{id}/items", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.billingRuns.ListRunItems))))
	mux.HandleFunc("GET /v1/account/billing-runs/{id}/usage-holds/{consumer_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.billingRuns.GetUsageHold))))
	mux.HandleFunc("POST /v1/account/billing-runs/{id}/usage-holds/{consumer_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireVerifiedEmail(s.requireStepUp(5*time.Minute)(s.billingRuns.RecheckUsageHold))))))
	mux.HandleFunc("GET /v1/account/billing-runs/{id}/draft-exports", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.billingRuns.ReviewDraftExports))))
	mux.HandleFunc("GET /v1/account/billing-runs/{id}/collections", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.billingRuns.Collections))))
	mux.HandleFunc("POST /v1/account/billing-runs/{id}/draft-exports", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireVerifiedEmail(s.requireStepUp(5*time.Minute)(s.billingRuns.ApproveDraftExport))))))
	mux.HandleFunc("PUT /v1/account/billing-runs/{id}/draft-exports/{consumer_id}/stripe-customer", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireVerifiedEmail(s.requireStepUp(5*time.Minute)(s.billingRuns.LinkStripeCustomer))))))
	mux.HandleFunc("GET /v1/account/billing-run-schedule", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.billingRuns.GetSchedule))))
	mux.HandleFunc("PUT /v1/account/billing-run-schedule", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireVerifiedEmail(s.requireStepUp(5*time.Minute)(s.billingRuns.PutSchedule))))))
	mux.HandleFunc("DELETE /v1/account/billing-run-schedule", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.billingRuns.DeleteSchedule))))
	mux.HandleFunc("PUT /v1/account/billing-run-schedule/draft", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireVerifiedEmail(s.requireStepUp(5*time.Minute)(s.billingRuns.PutDraftSchedule))))))
	mux.HandleFunc("DELETE /v1/account/billing-run-schedule/draft", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.billingRuns.DeleteDraftSchedule))))
	// Downstream tenants get a separate route namespace and an explicit
	// special-scope gate; account keys cannot use these routes.
	// ADR-521: customer Operations uses a distinct tenant-owned namespace.
	mux.HandleFunc("PUT /v1/apps/{slug}/deployments/{deployment_id}/operation-definitions/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.operation.PutOperationDefinition))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{deployment_id}/operation-doctor", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.GetOperationDoctor))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{deployment_id}/operation-definitions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.ListOperationDefinitions))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{deployment_id}/operation-definitions/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.GetOperationDefinition))))
	mux.HandleFunc("GET /v1/apps/{slug}/operations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.ListAccountOperations))))
	mux.HandleFunc("GET /v1/apps/{slug}/operations/{id}/milestones", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.GetAccountOperationMilestones))))
	mux.HandleFunc("POST /v1/apps/{slug}/workflow-actions/preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.PreviewAccountWorkflowActions))))
	mux.HandleFunc("POST /v1/platform-tenant-self/workflow-actions/preview", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.operation.PreviewPlatformTenantSelfWorkflowActions)))
	mux.HandleFunc("POST /v1/apps/{slug}/workflow-readiness", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.CheckAccountWorkflowReadiness))))
	mux.HandleFunc("POST /v1/platform-tenant-self/workflow-readiness", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.operation.CheckPlatformTenantSelfWorkflowReadiness)))
	mux.HandleFunc("GET /v1/apps/{slug}/workflow-attention", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.ListAccountWorkflowAttention))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflow-performance/instances", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.ListAccountWorkflowPerformanceInstances))))
	mux.HandleFunc("GET /v1/platform-tenant-self/workflow-performance/instances", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.operation.ListPlatformTenantSelfWorkflowPerformanceInstances)))
	mux.HandleFunc("GET /v1/apps/{slug}/workflow-performance/summary", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.SummarizeAccountWorkflowPerformance))))
	mux.HandleFunc("GET /v1/platform-tenant-self/workflow-performance/summary", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.operation.SummarizePlatformTenantSelfWorkflowPerformance)))
	mux.HandleFunc("GET /v1/apps/{slug}/workflow-outcomes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.ListAccountWorkflowOutcomes))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflow-outcomes/summary", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.SummarizeAccountWorkflowOutcomes))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflow-attention/summary", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.SummarizeAccountWorkflowAttention))))
	mux.HandleFunc("GET /v1/platform-tenant-self/workflow-attention", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.operation.ListPlatformTenantSelfWorkflowAttention)))
	mux.HandleFunc("GET /v1/platform-tenant-self/workflow-outcomes", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.operation.ListPlatformTenantSelfWorkflowOutcomes)))
	mux.HandleFunc("GET /v1/platform-tenant-self/workflow-outcomes/summary", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.operation.SummarizePlatformTenantSelfWorkflowOutcomes)))
	mux.HandleFunc("GET /v1/platform-tenant-self/workflow-attention/summary", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.operation.SummarizePlatformTenantSelfWorkflowAttention)))
	mux.HandleFunc("GET /v1/apps/{slug}/operation-milestones", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.ListAccountBusinessMilestones))))
	mux.HandleFunc("GET /v1/platform-tenant-self/customer-operations/{id}/milestones", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.operation.GetPlatformTenantSelfOperationMilestones)))
	mux.HandleFunc("GET /v1/platform-tenant-self/customer-operation-milestones", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.operation.ListPlatformTenantSelfBusinessMilestones)))
	mux.Handle("POST /v1/runtime/operations/{id}/milestones", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.ReportOperationMilestone)))
	mux.Handle("POST /v1/runtime/operations/{id}/milestones/validate", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.ValidateOperationMilestones)))
	mux.Handle("POST /v1/runtime/operations/{id}/workflow-states", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.ReportOperationWorkflowState)))
	mux.Handle("POST /v1/runtime/operations/{id}/workflow-states/validate", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.ValidateOperationWorkflowStates)))
	mux.HandleFunc("GET /v1/apps/{slug}/operations/{id}/events", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.GetAccountOperationEvents))))
	mux.HandleFunc("GET /v1/apps/{slug}/operations/{id}/executions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.GetOperationExecutions))))
	mux.HandleFunc("GET /v1/apps/{slug}/operations/{id}/timeline", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.GetOperationTimeline))))
	mux.HandleFunc("GET /v1/apps/{slug}/operations/{id}/recovery-inspection", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.InspectOperationRecovery))))
	mux.HandleFunc("POST /v1/apps/{slug}/operations/{id}/recovery-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.PreviewOperationRecovery))))
	mux.HandleFunc("GET /v1/apps/{slug}/operations/{id}/delivery", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.GetOperationDelivery))))
	mux.HandleFunc("GET /v1/apps/{slug}/operations/{id}/delivery-attempts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.GetOperationDeliveryAttempts))))
	mux.HandleFunc("POST /v1/apps/{slug}/operations/{id}/delivery-retries", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.operation.RetryOperationDeliveryWithReceipt))))
	mux.HandleFunc("POST /v1/apps/{slug}/operations/{id}/retry-delivery", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.operation.RetryOperationDelivery))))
	mux.HandleFunc("GET /v1/apps/{slug}/operations/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.GetOperation))))
	mux.HandleFunc("POST /v1/apps/{slug}/operations/{id}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.operation.CancelOperation))))
	mux.HandleFunc("POST /v1/apps/{slug}/operations/{id}/signals", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.operation.SignalOperation))))
	mux.HandleFunc("POST /v1/apps/{slug}/operation-signals", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.operation.SignalOperationsBySubject))))
	mux.HandleFunc("POST /v1/apps/{slug}/operations/{id}/approvals/{step}", s.authLimited(s.requireMFA(s.requireScope(api.ScopeAdmin, api.ScopeDeployWrite, api.ScopeManagedPostgresManage)(s.requireSameOrigin(s.operation.DecideOperationApproval)))))
	mux.HandleFunc("POST /v1/platform-tenant-self/customer-operations", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsManage)(s.operation.StartPlatformTenantSelfOperation)))
	mux.HandleFunc("POST /v1/platform-tenant-self/customer-operations/submissions/lookup", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.operation.LookupPlatformTenantSelfOperationSubmission)))
	mux.HandleFunc("GET /v1/platform-tenant-self/customer-operations/identity", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsManage)(s.operation.GetPlatformTenantSelfOperationIdentity)))
	mux.HandleFunc("GET /v1/platform-tenant-self/customer-operations", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.operation.ListPlatformTenantSelfOperations)))
	mux.HandleFunc("GET /v1/platform-tenant-self/customer-operations/{id}", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.operation.GetPlatformTenantSelfOperation)))
	mux.HandleFunc("GET /v1/platform-tenant-self/customer-operations/{id}/events", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.operation.GetPlatformTenantSelfOperationEvents)))
	mux.HandleFunc("POST /v1/platform-tenant-self/customer-operations/{id}/cancel", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsManage)(s.operation.CancelPlatformTenantSelfOperation)))
	mux.HandleFunc("POST /v1/platform-tenant-self/customer-operations/{id}/approvals/{step}", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsManage)(s.operation.DecidePlatformTenantSelfOperationApproval)))
	// ADR-20261017100853: a customer resumes its own waiting Operations.
	mux.HandleFunc("POST /v1/platform-tenant-self/customer-operations/{id}/signals", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsManage)(s.operation.SignalPlatformTenantSelfOperation)))
	mux.HandleFunc("POST /v1/platform-tenant-self/customer-operation-signals", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsManage)(s.operation.SignalPlatformTenantSelfOperationsBySubject)))
	// ADR-20261019001500: approval input forms, gated by FAAS_OPERATION_APPROVAL_INPUTS_ACCOUNTS.
	mux.HandleFunc("PUT /v1/apps/{slug}/operation-approval-forms", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.operation.PutOperationApprovalForm))))
	mux.HandleFunc("GET /v1/apps/{slug}/operation-approval-forms", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.ListOperationApprovalForms))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/operation-approval-forms/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.operation.DeleteOperationApprovalForm))))
	mux.HandleFunc("GET /v1/apps/{slug}/operations/{id}/approvals/{step}/form", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.GetOwnedOperationApprovalForm))))
	mux.HandleFunc("GET /v1/platform-tenant-self/customer-operations/{id}/approvals/{step}/form", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.operation.GetPlatformTenantSelfOperationApprovalForm)))
	// ADR-20261018210500: per-customer Operation concurrency, gated by FAAS_OPERATION_CONCURRENCY_ACCOUNTS.
	mux.HandleFunc("PUT /v1/apps/{slug}/operation-concurrency", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.operation.PutOperationConcurrencyPolicy))))
	mux.HandleFunc("GET /v1/apps/{slug}/operation-concurrency", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.GetOperationConcurrency))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/operation-concurrency/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.operation.DeleteOperationConcurrencyPolicy))))
	mux.HandleFunc("GET /v1/platform-tenant-self/customer-operation-queue", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.operation.GetPlatformTenantSelfOperationQueue)))
	// ADR-20261018183000: child Operations, gated by FAAS_OPERATION_CHILDREN_ACCOUNTS.
	mux.Handle("POST /v1/runtime/operations/{id}/children", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.StartRuntimeChildOperation)))
	mux.Handle("GET /v1/runtime/operations/{id}/children", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.ListRuntimeOperationChildren)))
	mux.Handle("POST /v1/runtime/job-operations/{id}/children", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.StartRuntimeJobChildOperation)))
	mux.Handle("GET /v1/runtime/job-operations/{id}/children", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.ListRuntimeJobOperationChildren)))
	mux.Handle("POST /v1/runtime/workflow-operations/{id}/children", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.StartRuntimeWorkflowChildOperation)))
	mux.Handle("GET /v1/runtime/workflow-operations/{id}/children", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.ListRuntimeWorkflowOperationChildren)))
	mux.HandleFunc("GET /v1/platform-tenant-self/customer-operations/{id}/children", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.operation.ListPlatformTenantSelfOperationChildren)))
	mux.HandleFunc("GET /v1/apps/{slug}/operations/{id}/children", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.ListOwnedOperationChildren))))
	// ADR-20261018161833: Operation schedules, gated by FAAS_OPERATION_SCHEDULES_ACCOUNTS.
	mux.HandleFunc("POST /v1/platform-tenant-self/customer-operation-schedules", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsManage)(s.operation.CreatePlatformTenantSelfOperationSchedule)))
	mux.HandleFunc("GET /v1/platform-tenant-self/customer-operation-schedules", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.operation.ListPlatformTenantSelfOperationSchedules)))
	mux.HandleFunc("GET /v1/platform-tenant-self/customer-operation-schedules/{id}", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.operation.GetPlatformTenantSelfOperationSchedule)))
	mux.HandleFunc("POST /v1/platform-tenant-self/customer-operation-schedules/{id}/pause", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsManage)(s.operation.ChangePlatformTenantSelfOperationSchedule(state.OperationSchedulePause))))
	mux.HandleFunc("POST /v1/platform-tenant-self/customer-operation-schedules/{id}/resume", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsManage)(s.operation.ChangePlatformTenantSelfOperationSchedule(state.OperationScheduleResume))))
	mux.HandleFunc("POST /v1/platform-tenant-self/customer-operation-schedules/{id}/cancel", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsManage)(s.operation.ChangePlatformTenantSelfOperationSchedule(state.OperationScheduleCancel))))
	mux.HandleFunc("GET /v1/apps/{slug}/operation-schedules", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.ListAppOperationSchedules))))
	mux.HandleFunc("POST /v1/apps/{slug}/operation-schedules/{id}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.operation.CancelAppOperationSchedule))))
	mux.HandleFunc("POST /v1/apps/{slug}/operations/{id}/recover-receipt", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.operation.RecoverOperationWithReceipt))))
	mux.HandleFunc("POST /v1/apps/{slug}/operations/{id}/recover", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.operation.RecoverOperation))))
	mux.Handle("POST /v1/runtime/operations/{id}/progress", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.ReportOperationProgress)))
	mux.Handle("GET /v1/runtime/operations/{id}/control", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.GetOperationExecutionControl)))
	mux.Handle("POST /v1/runtime/operations/{id}/artifacts", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.AttachOperationArtifact)))
	mux.Handle("POST /v1/runtime/operations/{id}/artifact-uploads", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.UploadOperationArtifact)))
	mux.Handle("POST /v1/runtime/operations/{id}/artifact-upload-receipts", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.ReuseOperationUpload)))
	mux.Handle("GET /v1/runtime/job-runs/{run}/tasks/{index}/objects", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.getJobPrefixTaskObjects)))
	mux.Handle("GET /v1/runtime/job-runs/{run}/tasks/{index}/object-credentials", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.getJobPrefixTaskCredential)))
	mux.Handle("GET /v1/runtime/job-operations/{id}/control", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.GetJobOperationControl)))
	mux.Handle("POST /v1/runtime/job-operations/{id}/progress", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.ReportJobOperationProgress)))
	mux.Handle("POST /v1/runtime/job-operations/{id}/result", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.ReportJobOperationResult)))
	mux.Handle("POST /v1/runtime/job-operations/{id}/artifacts", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.PrepareJobOperationArtifact)))
	mux.Handle("POST /v1/runtime/job-operations/{id}/artifact-receipts", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.ReuseJobOperationArtifact)))
	mux.Handle("POST /v1/runtime/job-operations/{id}/artifact-uploads", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.UploadJobOperationArtifact)))
	mux.Handle("POST /v1/runtime/job-operations/{id}/artifact-upload-receipts", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.ReuseJobOperationUpload)))
	mux.Handle("GET /v1/runtime/workflow-operations/{id}/control", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.GetWorkflowOperationExecutionControl)))
	mux.Handle("POST /v1/runtime/workflow-operations/{id}/artifact-receipts", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.ReuseWorkflowOperationArtifact)))
	mux.Handle("POST /v1/runtime/workflow-operations/{id}/artifacts", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.PrepareWorkflowOperationArtifact)))
	mux.Handle("POST /v1/runtime/workflow-operations/{id}/artifact-uploads", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.UploadWorkflowOperationArtifact)))
	mux.Handle("POST /v1/runtime/workflow-operations/{id}/artifact-upload-receipts", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.operation.ReuseWorkflowOperationUpload)))
	mux.HandleFunc("GET /v1/platform-tenant-self/customer-operations/{id}/artifacts/{artifact}", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.operation.DownloadPlatformTenantOperationArtifact)))
	mux.HandleFunc("GET /v1/apps/{slug}/operations/{id}/artifacts/{artifact}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.operation.DownloadOwnedOperationArtifact))))
	mux.HandleFunc("POST /v1/apps/{slug}/workflow-readiness/compare", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.compareAccountWorkflowReadiness))))
	mux.HandleFunc("POST /v1/platform-tenant-self/workflow-readiness/compare", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.comparePlatformTenantSelfWorkflowReadiness)))
	mux.HandleFunc("GET /v1/apps/{slug}/workflow-readiness/timeline", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.accountWorkflowCoordinationTimeline))))
	mux.HandleFunc("GET /v1/platform-tenant-self/workflow-readiness/timeline", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.customerWorkflowCoordinationTimeline)))
	mux.HandleFunc("POST /v1/apps/{slug}/workflow-readiness/playbook-progress/{id}/evidence-watch", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.accountWorkflowPlaybookEvidenceWatch))))
	mux.HandleFunc("POST /v1/platform-tenant-self/workflow-readiness/playbook-progress/{id}/evidence-watch", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsManage)(s.customerWorkflowPlaybookEvidenceWatch)))
	mux.HandleFunc("POST /v1/apps/{slug}/workflow-readiness/playbook-progress/{id}/reviews", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.accountWorkflowPlaybookReview))))
	mux.HandleFunc("POST /v1/platform-tenant-self/workflow-readiness/playbook-progress/{id}/reviews", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsManage)(s.customerWorkflowPlaybookReview)))
	mux.HandleFunc("POST /v1/apps/{slug}/workflow-readiness/playbook-progress", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.accountWorkflowPlaybookProgress))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/workflow-readiness/playbook-progress/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.accountWorkflowPlaybookProgress))))
	mux.HandleFunc("POST /v1/platform-tenant-self/workflow-readiness/playbook-progress", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsManage)(s.customerWorkflowPlaybookProgress)))
	mux.HandleFunc("PATCH /v1/platform-tenant-self/workflow-readiness/playbook-progress/{id}", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsManage)(s.customerWorkflowPlaybookProgress)))
	mux.HandleFunc("GET /v1/apps/{slug}/workflow-readiness/case", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.accountWorkflowCase))))
	mux.HandleFunc("GET /v1/platform-tenant-self/workflow-readiness/case", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.customerWorkflowCase)))
	mux.HandleFunc("GET /v1/apps/{slug}/workflow-readiness/follow-ups", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.accountWorkflowReadinessFollowUps))))
	mux.HandleFunc("GET /v1/platform-tenant-self/workflow-readiness/follow-ups", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.customerWorkflowReadinessFollowUps)))
	mux.HandleFunc("POST /v1/apps/{slug}/workflow-readiness/subscriptions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.accountWorkflowReadinessSubscriptions))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflow-readiness/subscriptions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.accountWorkflowReadinessSubscriptions))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/workflow-readiness/subscriptions/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.accountWorkflowReadinessSubscriptions))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflow-readiness/subscriptions/{id}/notifications", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.accountWorkflowReadinessSubscriptions))))
	mux.HandleFunc("POST /v1/platform-tenant-self/workflow-readiness/subscriptions", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsManage)(s.customerWorkflowReadinessSubscriptions)))
	mux.HandleFunc("GET /v1/platform-tenant-self/workflow-readiness/subscriptions", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.customerWorkflowReadinessSubscriptions)))
	mux.HandleFunc("DELETE /v1/platform-tenant-self/workflow-readiness/subscriptions/{id}", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsManage)(s.customerWorkflowReadinessSubscriptions)))
	mux.HandleFunc("GET /v1/platform-tenant-self/workflow-readiness/subscriptions/{id}/notifications", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.customerWorkflowReadinessSubscriptions)))
	mux.HandleFunc("GET /v1/apps/{slug}/workflow-readiness/subscriptions/{id}/notifications/{sequence}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.accountWorkflowReadinessSubscriptions))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/workflow-readiness/subscriptions/{id}/notifications/{sequence}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.accountWorkflowReadinessSubscriptions))))
	mux.HandleFunc("GET /v1/platform-tenant-self/workflow-readiness/subscriptions/{id}/notifications/{sequence}", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.customerWorkflowReadinessSubscriptions)))
	mux.HandleFunc("PATCH /v1/platform-tenant-self/workflow-readiness/subscriptions/{id}/notifications/{sequence}", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsManage)(s.customerWorkflowReadinessSubscriptions)))
	mux.HandleFunc("GET /v1/apps/{slug}/workflow-readiness/queue", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAccountWorkflowReadinessQueue))))
	mux.HandleFunc("GET /v1/platform-tenant-self/workflow-readiness/queue", s.authLimited(s.requireScope(api.ScopePlatformTenantOperationsRead)(s.listPlatformTenantSelfWorkflowReadinessQueue)))
	mux.HandleFunc("GET /v1/platform-tenant-self/invocations/{id}", s.authLimited(s.requireScope(api.ScopePlatformTenantInvocationsRead)(s.getPlatformTenantSelfInvocation)))
	mux.HandleFunc("POST /v1/platform-tenant-self/invocations/{id}/cancel", s.authLimited(s.requireScope(api.ScopePlatformTenantInvocationsManage)(s.cancelPlatformTenantSelfInvocation)))
	mux.HandleFunc("POST /v1/platform-tenant-self/invocations/{id}/replay", s.authLimited(s.requireScope(api.ScopePlatformTenantInvocationsManage)(s.replayPlatformTenantSelfInvocation)))
	mux.HandleFunc("GET /v1/platform-tenant-self/usage", s.authLimited(s.requireScope(api.ScopesPlatformTenantUsageReadSurface...)(s.getPlatformTenantSelfUsage)))
	// A tenant changes its own plan (ADR-20261219084814 §3).
	mux.HandleFunc("GET /v1/platform-tenant-self/plan", s.authLimited(s.requireScope(api.ScopePlatformTenantPlanRead)(s.tenantPlans.SelfPlan)))
	mux.HandleFunc("GET /v1/platform-tenant-self/features", s.authLimited(s.requireScope(api.ScopePlatformTenantPlanRead)(s.tenantPlans.SelfFeatures)))
	mux.HandleFunc("POST /v1/platform-tenant-self/plan-changes", s.authLimited(s.requireScope(api.ScopePlatformTenantPlanManage)(s.tenantPlans.SelfChangePlan)))
	mux.HandleFunc("GET /v1/platform-tenant-self/health", s.authLimited(s.requireScope(api.ScopePlatformTenantHealthRead)(s.customers.SelfHealth)))
	mux.HandleFunc("GET /v1/platform-tenant-self/activation", s.authLimited(s.requireScope(api.ScopesPlatformTenantActivationReadSurface...)(s.getPlatformTenantSelfActivation)))
	mux.HandleFunc("POST /v1/platform-tenant-self/hostnames", s.authLimited(s.requireScope(api.ScopesPlatformTenantHostnamesManageSurface...)(s.createPlatformTenantSelfHostname)))
	mux.HandleFunc("GET /v1/platform-tenant-self/usage-statements", s.authLimited(s.requireScope(api.ScopesPlatformTenantStatementsReadSurface...)(s.listPlatformTenantSelfStatements)))
	mux.HandleFunc("GET /v1/platform-tenant-self/usage-statements/{statement_id}", s.authLimited(s.requireScope(api.ScopesPlatformTenantStatementsReadSurface...)(s.getPlatformTenantSelfStatement)))
	mux.HandleFunc("GET /v1/platform-tenant-self/consumers", s.authLimited(s.requireScope(api.ScopesPlatformTenantCredentialsReadSurface...)(s.listPlatformTenantSelfConsumers)))
	mux.HandleFunc("POST /v1/platform-tenant-self/consumers", s.authLimited(s.requireScope(api.ScopesPlatformTenantConsumersManageSurface...)(s.createPlatformTenantSelfConsumer)))
	mux.HandleFunc("POST /v1/platform-tenant-self/consumers/apply", s.authLimited(s.requireScope(api.ScopesPlatformTenantConsumersManageSurface...)(s.applyPlatformTenantSelfConsumers)))
	mux.HandleFunc("POST /v1/platform-tenant-self/consumers/revoke", s.authLimited(s.requireScope(api.ScopesPlatformTenantConsumersManageSurface...)(s.revokePlatformTenantSelfConsumers)))
	mux.HandleFunc("GET /v1/platform-tenant-self/credentials", s.authLimited(s.requireScope(api.ScopesPlatformTenantCredentialsReadSurface...)(s.listPlatformTenantSelfCredentials)))
	mux.HandleFunc("POST /v1/platform-tenant-self/credentials/apply", s.authLimited(s.requireScope(api.ScopesPlatformTenantCredentialsManageSurface...)(s.applyPlatformTenantSelfCredentials)))
	// Durable statement events belong to the cross-app platform tenant, not
	// any one app's webhook namespace. Each delivery remains inspectable and
	// replayable through the same signed webhook ledger.
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/webhooks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listPlatformTenantWebhooks))))
	mux.HandleFunc("POST /v1/account/platform-tenants/{id}/webhooks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createPlatformTenantWebhook)))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/webhooks/{webhook_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getPlatformTenantWebhook))))
	mux.HandleFunc("PATCH /v1/account/platform-tenants/{id}/webhooks/{webhook_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updatePlatformTenantWebhook))))
	mux.HandleFunc("DELETE /v1/account/platform-tenants/{id}/webhooks/{webhook_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deletePlatformTenantWebhook))))
	mux.HandleFunc("POST /v1/account/platform-tenants/{id}/webhooks/{webhook_id}/rotate-secret", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.rotatePlatformTenantWebhookSecret))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/webhooks/{webhook_id}/deliveries", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listPlatformTenantWebhookDeliveries))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/webhooks/{webhook_id}/health", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getPlatformTenantWebhookDeliveryHealth))))
	mux.HandleFunc("GET /v1/account/platform-tenants/{id}/webhooks/{webhook_id}/deliveries/{did}/attempts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listPlatformTenantWebhookDeliveryAttempts))))
	mux.HandleFunc("POST /v1/account/platform-tenants/{id}/webhooks/{webhook_id}/deliveries/{did}/retry", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.retryPlatformTenantWebhookDelivery))))
	// API consumer monetization: rate cards are immutable versions, so
	// publishing a new price is a POST rather than an in-place update.
	mux.HandleFunc("GET /v1/apps/{slug}/rate-cards", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAPIConsumerRateCards))))
	mux.HandleFunc("POST /v1/apps/{slug}/rate-cards", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createAPIConsumerRateCard)))))
	mux.HandleFunc("GET /v1/apps/{slug}/rate-cards/{rate_card_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAPIConsumerRateCard))))
	// ADR-953: named consumer plans and minute-effective plan assignments.
	mux.HandleFunc("GET /v1/apps/{slug}/consumer-plans", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAPIConsumerPlans))))
	mux.HandleFunc("POST /v1/apps/{slug}/consumer-plans", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createAPIConsumerPlan)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/consumer-plans/{plan_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateAPIConsumerPlanLimits))))
	mux.HandleFunc("GET /v1/apps/{slug}/consumers/{consumer_id}/plan-assignments", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAPIConsumerPlanAssignments))))
	mux.HandleFunc("POST /v1/apps/{slug}/consumers/{consumer_id}/plan-assignments", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.assignAPIConsumerPlan)))))
	// ADR-1306: prepaid credit and monthly spend caps per consumer.
	mux.HandleFunc("GET /v1/apps/{slug}/consumers/{consumer_id}/credits", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.consumerCredits.ListCredits))))
	mux.HandleFunc("POST /v1/apps/{slug}/consumers/{consumer_id}/credits", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.consumerCredits.CreateCredit)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/consumers/{consumer_id}/credits/{credit_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.consumerCredits.VoidCredit))))
	mux.HandleFunc("GET /v1/apps/{slug}/consumers/{consumer_id}/spend-cap", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.consumerCredits.GetSpendCap))))
	mux.HandleFunc("PUT /v1/apps/{slug}/consumers/{consumer_id}/spend-cap", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.consumerCredits.PutSpendCap))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/consumers/{consumer_id}/spend-cap", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.consumerCredits.DeleteSpendCap))))
	mux.HandleFunc("GET /v1/apps/{slug}/consumers/{consumer_id}/trial", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.consumerControls.GetTrial)))
	mux.HandleFunc("PUT /v1/apps/{slug}/consumers/{consumer_id}/trial", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.consumerControls.PutTrial))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/consumers/{consumer_id}/trial", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.consumerControls.EndTrial))))
	mux.HandleFunc("GET /v1/apps/{slug}/consumer-credit-packs", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.consumerBilling.GetCreditPackSettings)))
	mux.HandleFunc("PUT /v1/apps/{slug}/consumer-credit-packs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.consumerBilling.PutCreditPackSettings))))
	mux.HandleFunc("GET /v1/apps/{slug}/consumer-billing-policy", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.consumerControls.GetBillingPolicy)))
	mux.HandleFunc("PUT /v1/apps/{slug}/consumer-billing-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.consumerControls.PutBillingPolicy))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/consumer-billing-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.consumerControls.DeleteBillingPolicy))))
	// ADR-20261206150000: per-consumer upstream credentials.
	mux.HandleFunc("GET /v1/apps/{slug}/consumer-credential-fields", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.consumerCreds.ListFields)))
	mux.HandleFunc("PUT /v1/apps/{slug}/consumer-credential-fields/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.consumerCreds.PutField))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/consumer-credential-fields/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.consumerCreds.DeleteField))))
	mux.HandleFunc("GET /v1/apps/{slug}/consumer-signup", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.consumerSignup.GetSettings)))
	mux.HandleFunc("PUT /v1/apps/{slug}/consumer-signup", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.consumerSignup.PutSettings))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/consumer-signup", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.consumerSignup.DeleteSettings))))
	mux.HandleFunc("GET /v1/apps/{slug}/consumer-signups", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.consumerSignup.List))))
	// ADR-20261126082046: a sold MCP server's seller stats.
	mux.HandleFunc("GET /v1/apps/{slug}/mcp-stats", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getMCPSellerStats))))
	// ADR-20261209184217: a sold MCP server's status from real calls.
	mux.HandleFunc("GET /v1/apps/{slug}/mcp-status", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getMCPServerStatus))))
	// ADR-20261209184217 §5: Gregale emails a server's consumers.
	mux.HandleFunc("GET /v1/apps/{slug}/consumer-email", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.consumerSignup.GetConsumerEmail)))
	mux.HandleFunc("PUT /v1/apps/{slug}/consumer-email", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.consumerSignup.PutConsumerEmail))))
	// MCP listing (ADR-20261126175800): the seller publishes a public page.
	mcpListing := mcplisting.Owner{Host: consumerSignupHost{s: s}, Log: s.log} // ADR-20261126175800
	mux.HandleFunc("GET /v1/apps/{slug}/mcp-listing", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(mcpListing.Get))))
	mux.HandleFunc("PUT /v1/apps/{slug}/mcp-listing", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(mcpListing.Put))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/mcp-listing", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(mcpListing.Delete))))
	// ADR-20261127191645: the tool contract production deploys are held to.
	mcpContract := mcpcontract.Owner{Host: mcpContractHost{consumerSignupHost{s: s}}, Log: s.log}
	mux.HandleFunc("GET /v1/apps/{slug}/mcp-contract", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(mcpContract.Get))))
	mux.HandleFunc("POST /v1/apps/{slug}/mcp-contract/overrides", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(mcpContract.CreateOverride))))
	mux.HandleFunc("GET /v1/apps/{slug}/consumer-identities", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.consumerSignup.ListIdentities))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/consumer-identities/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.consumerSignup.DeleteIdentity))))
	mux.HandleFunc("GET /v1/apps/{slug}/consumer-overdue-holds", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.consumerControls.ListOverdueHolds)))
	mux.HandleFunc("GET /v1/apps/{slug}/consumers/{consumer_id}/usage-alerts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAPIConsumerUsageAlerts))))
	mux.HandleFunc("GET /v1/apps/{slug}/consumers/{consumer_id}/usage/quote", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAPIConsumerUsageQuote))))
	mux.HandleFunc("GET /v1/apps/{slug}/monetization-funnel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAPIMonetizationFunnel))))
	mux.HandleFunc("GET /v1/apps/{slug}/consumers/{consumer_id}/billing-progress", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAPIConsumerBillingProgress))))
	mux.HandleFunc("GET /v1/apps/{slug}/consumers/{consumer_id}/usage-completeness", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAPIConsumerUsageCompleteness))))
	// Durable API consumer usage statements snapshot the quote for an explicit
	// period. Creation is naturally idempotent on (consumer, period); finalize
	// is an idempotent lifecycle transition once all units are priced.
	mux.HandleFunc("GET /v1/apps/{slug}/consumers/{consumer_id}/usage-statements", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAPIConsumerUsageStatements))))
	mux.HandleFunc("POST /v1/apps/{slug}/consumers/{consumer_id}/usage-statements", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createAPIConsumerUsageStatement))))
	mux.HandleFunc("GET /v1/apps/{slug}/consumers/{consumer_id}/usage-statements/{statement_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAPIConsumerUsageStatement))))
	mux.HandleFunc("POST /v1/apps/{slug}/consumers/{consumer_id}/usage-statements/{statement_id}/finalize", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.finalizeAPIConsumerUsageStatement)))))
	// A finalized statement can be claimed exactly once by the customer's
	// billing system. The handoff records an external invoice reference and
	// never charges through Gregale.
	mux.HandleFunc("GET /v1/apps/{slug}/consumers/{consumer_id}/usage-statements/{statement_id}/handoff", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAPIConsumerUsageStatementHandoff))))
	mux.HandleFunc("POST /v1/apps/{slug}/consumers/{consumer_id}/usage-statements/{statement_id}/handoff", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.claimAPIConsumerUsageStatement)))))
	mux.HandleFunc("GET /v1/apps/{slug}/consumers/{consumer_id}/usage-statements/{statement_id}/invoice", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.statementInvoices.GetAppConsumerStatementExport))))
	mux.HandleFunc("POST /v1/apps/{slug}/consumers/{consumer_id}/usage-statements/{statement_id}/invoice", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireVerifiedEmail(s.requireStepUp(5*time.Minute)(s.idempotent(s.statementInvoices.ExportAppConsumerStatement)))))))
	mux.HandleFunc("POST /v1/apps/{slug}/consumers/{consumer_id}/usage-statements/{statement_id}/invoice/draft", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireVerifiedEmail(s.requireStepUp(5*time.Minute)(s.idempotent(s.statementInvoices.ExportAppConsumerStatementDraft)))))))
	// Issue #273 / ADR-042 — per-app metrics endpoint. Read-only,
	// no MFA required (the primary caller is an API key with
	// ScopesReadSurface). Mirrors getApp's IDOR-safe loadApp so a
	// cross-account slug is a 404, not a 200 with another tenant's
	// data.
	mux.HandleFunc("GET /v1/apps/{slug}/rollouts/{id}/observation", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getWorkerRolloutObservation)))
	mux.HandleFunc("GET /v1/apps/{slug}/health", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppHealth)))
	mux.HandleFunc("GET /v1/apps/{slug}/release-review", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppReleaseReview)))
	mux.HandleFunc("GET /v1/apps/{slug}/status", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppStatus)))
	mux.HandleFunc("GET /v1/apps/{slug}/health/history", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listAppHealthHistory)))
	// ADR-751 — app change timeline; same read-only chain as health above.
	mux.HandleFunc("GET /v1/apps/{slug}/changes", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppChangeTimeline)))
	mux.HandleFunc("GET /v1/apps/{slug}/metrics", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppMetrics)))
	// Security policy observations are available on every plan where the
	// optional pre-auth guard can be configured, including Free.
	mux.HandleFunc("GET /v1/apps/{slug}/pre-auth-observations", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppPreAuthObservations)))
	mux.HandleFunc("GET /v1/apps/{slug}/edge-protection", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.edgeRules.GetAppEdgeProtection)))
	// Attack mode (ADR-20261021220456): the emergency switch carries the
	// same scopes and MFA step-up as an edge-rule write.
	mux.HandleFunc("GET /v1/apps/{slug}/edge-protection/attack-mode", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.edgeRules.GetAppEdgeAttackMode))))
	mux.HandleFunc("PUT /v1/apps/{slug}/edge-protection/attack-mode", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.edgeRules.EnableAppEdgeAttackMode))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/edge-protection/attack-mode", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.edgeRules.DisableAppEdgeAttackMode))))
	// Per-app dashboard JSON mirror — wire-friendly emission of the
	// same shape the dashboard HTML page renders (cmd/apid/
	// handlers_dashboard.go:2548 renderAppWakeTimeline). Auth chain
	// matches /v1/apps/{slug}/metrics (read-only, no MFA, primary
	// caller is an API key with ScopesReadSurface). Plan-gated
	// Hobby+ via handlers_app_wake_timeline_json.go::getAppWakeTimeline.
	// Distinct from the per-wake-id endpoint at /v1/apps/{slug}/wakes/
	// {wake_id}/timeline below — that's issue #517 / PR-C, this is
	// the per-app rollup mirror.
	mux.HandleFunc("GET /v1/apps/{slug}/wake-timeline", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppWakeTimeline)))
	// Per-app billing usage summary (commit 4 of the per-app
	// observability PR series). Same auth chain as the other
	// Hobby+-gated surfaces (read-only, no MFA, IDOR-safe via
	// loadApp). Plan-gated Hobby+ via AppUsageSummaryAllowed —
	// same 402 contract as /metrics and /wake-timeline.
	mux.HandleFunc("GET /v1/apps/{slug}/usage", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppUsage)))
	// ADR-093: per-route observability reader. Same auth chain
	// as /v1/apps/{slug}/metrics (read-only, no MFA, primary
	// caller is an API key with ScopesReadSurface). The handler
	// reverse-proxies to gatewayd-internal's control listener
	// /v1/internal/apps/{slug}/routes via the existing
	// apidProxy hop. IDOR-safe via loadApp — cross-account slug
	// is a 404, not a 200 with another tenant's route labels
	// (a customer who shouldn't see a route set on app X
	// cannot enumerate it through this endpoint).
	mux.HandleFunc("GET /v1/apps/{slug}/routes", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppRoutes)))
	mux.HandleFunc("GET /v1/apps/{slug}/routes/traffic", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppRouteTraffic)))
	mux.HandleFunc("GET /v1/apps/{slug}/routes/releases", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAppRouteReleases))))
	mux.HandleFunc("POST /v1/apps/{slug}/routes/verdicts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.saveAppRouteReleaseVerdict))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{id}/route-verdicts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAppRouteReleaseVerdicts))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{id}/route-review", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAppRouteReleaseReview))))
	mux.HandleFunc("POST /v1/apps/{slug}/deployments/{id}/route-review", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.saveAppRouteReleaseReview))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{id}/route-reviews", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAppRouteReleaseReviews))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{id}/route-review-window", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAppRouteReleaseReviewWindow))))
	mux.HandleFunc("GET /v1/apps/{slug}/audit/requests", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAppRequestAudit))))
	mux.HandleFunc("GET /v1/apps/{slug}/discovered-routes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAppDiscoveredRoutes))))
	// ADR-091 D20.5 amendment / issue #881 — per-route throttle
	// recommender (Phase 1). Read-only, no MFA, primary caller is
	// an API key with ScopesReadSurface. IDOR-safe via loadApp —
	// cross-account slug is a 404, not a 200 with another tenant's
	// per-route observations. The recommender is ADVICE-ONLY — it
	// never auto-applies; customers confirm via POST
	// /v1/apps/{slug}/edge-rules.
	mux.HandleFunc("GET /v1/apps/{slug}/throttle-suggestions", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppThrottleSuggestions)))
	// ADR-102 D6 — per-app streaming-cap probe. Read-only, no MFA,
	// primary caller is an API key with ScopesReadSurface. IDOR-safe
	// via loadApp (cross-account slug → 404, not 200 with another
	// tenant's streaming-cap data — leaking cap data lets a
	// customer probe another tenant's plan tier). See
	// handlers_streaming_cap.go for the full decision tree and the
	// deliberate non-dial to gatewayd-internal.
	mux.HandleFunc("GET /v1/apps/{slug}/streaming-cap", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppStreamingCap)))
	// Account-scoped metrics rollup (issue #393). One call replaces
	// N per-app /v1/apps/{slug}/metrics calls. Same auth chain as
	// the per-app endpoint (read-only, no MFA). Cross-account
	// isolation is the SQL JOIN on apps.account_id = $1 in the
	// pgstore helper — there's no (accountID, slug) pair to load
	// because there's no slug path.
	mux.HandleFunc("GET /v1/apps/metrics", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppsMetrics)))
	mux.HandleFunc("GET /v1/service-map", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.serviceMap.Get))) // ADR-1131
	// ADR-20261018083536 — customer log search over the ADR-213 ledger.
	mux.HandleFunc("GET /v1/apps/{slug}/log-events", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.logSearch.Search)))
	mux.HandleFunc("GET /v1/apps/{slug}/log-events/facets", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.logSearch.Facets)))
	mux.HandleFunc("GET /v1/apps/{slug}/log-searches", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.logSearch.ListSaved)))
	mux.HandleFunc("GET /v1/dashboards", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.dashboards.List)))
	mux.HandleFunc("POST /v1/dashboards", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.dashboards.Create)))
	mux.HandleFunc("GET /v1/dashboards/{id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.dashboards.Get)))
	mux.HandleFunc("GET /v1/dashboards/{id}/data", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.dashboards.Data)))
	mux.HandleFunc("PUT /v1/dashboards/{id}", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.dashboards.Replace)))
	mux.HandleFunc("DELETE /v1/dashboards/{id}", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.dashboards.Delete)))
	mux.HandleFunc("GET /v1/incidents", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.incidents.List)))
	mux.HandleFunc("GET /v1/incidents/{id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getCustomerIncident)))
	mux.HandleFunc("POST /v1/incidents/{id}/acknowledge", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.incidents.Acknowledge)))
	mux.HandleFunc("POST /v1/incidents/{id}/notes", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.incidents.AddNote)))
	mux.HandleFunc("PUT /v1/apps/{slug}/log-searches/{name}", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.logSearch.PutSaved)))
	mux.HandleFunc("DELETE /v1/apps/{slug}/log-searches/{name}", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.logSearch.DeleteSaved)))
	// Self-serve previews (ADR 20261021080640).
	mux.HandleFunc("GET /v1/previews", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.previews.List)))
	mux.HandleFunc("PUT /v1/previews/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.previews.Join))))
	mux.HandleFunc("DELETE /v1/previews/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.previews.Leave))))
	mux.HandleFunc("GET /v1/orgs/{slug}/previews", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.previews.OrgList)))))
	mux.HandleFunc("PUT /v1/orgs/{slug}/previews/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.loadOrg(s.previews.OrgJoin)))))
	mux.HandleFunc("DELETE /v1/orgs/{slug}/previews/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.loadOrg(s.previews.OrgLeave)))))
	// Issue #696 / ADR-082 — per-app SLO panel. Closed-set
	// windowed vocabulary (1h | 24h | 7d). Auth chain matches
	// /v1/apps/{slug}/metrics: read-only, NO MFA, primary
	// caller is an API key with ScopesReadSurface. IDOR-safe
	// via loadApp (cross-account slug → 404).
	mux.HandleFunc("GET /v1/apps/{slug}/slo", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppSLO)))
	// ADR-096 / PR-B — customer-facing automatic error
	// grouping. Read-only, no MFA, primary caller is an API key
	// with ScopesReadSurface. IDOR-safe via loadApp
	// (cross-account slug → 404, byte-identical to a real 404).
	// The three handlers delegate sqlc → wire DTO conversion to
	// handlers_app_errors_projection.go.
	s.registerIssueRoutes(mux)
	mux.HandleFunc("GET /v1/apps/{slug}/errors/summary", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppErrorsSummary)))
	mux.HandleFunc("GET /v1/apps/{slug}/errors/{fingerprint}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listAppErrorRequests)))
	mux.HandleFunc("GET /v1/apps/{slug}/errors/{fingerprint}/first", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppErrorSample)))
	// Issue #696 / ADR-082 — account-scoped SLO rollup. Flat
	// scalar responses (Billing-derivable instance_hours /
	// gb_hours), so the auth chain matches /v1/usage (MFA +
	// usage:read). Cross-account isolation is the SQL JOIN
	// on apps.account_id = $1 in the pgstore helper.
	mux.HandleFunc("GET /v1/analytics/slow-routes", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.getSlowRoutes))))
	mux.HandleFunc("GET /v1/analytics/route-regressions", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.getWorkspaceRouteRegressions))))
	mux.HandleFunc("GET /v1/account/slo", s.authLimited(s.requireMFA(s.requireScope(api.ScopesUsageReadSurface...)(s.getAccountSLO))))
	mux.HandleFunc("PATCH /v1/apps/{slug}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateApp))))
	mux.HandleFunc("GET /v1/apps/{slug}/scaling", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.appScalingHandler())))
	mux.HandleFunc("GET /v1/apps/{slug}/scaling/requests/{request_id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.appScalingHandler())))
	mux.HandleFunc("POST /v1/apps/{slug}/scaling", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appScalingHandler()))))
	mux.HandleFunc("GET /v1/apps/{slug}/resource-inventory", s.authLimited(s.requireScope(api.ScopesReadSurface...)(agentinspect.Inventory(s.agentInspection()))))
	mux.HandleFunc("GET /v1/apps/{slug}/operation-preview", s.authLimited(s.requireScope(api.ScopesDeployTargetReadSurface...)(agentinspect.Preview(s.agentInspection()))))
	mux.HandleFunc("GET /v1/apps/{slug}/costs", s.authLimited(s.requireScope(api.ScopesUsageReadSurface...)(agentinspect.Costs(s.agentInspection()))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/labels", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateAppLabels))))
	mux.HandleFunc("GET /v1/apps/{slug}/policy/status", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getRuntimePolicyStatus)))
	mux.HandleFunc("DELETE /v1/apps/{slug}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteApp))))
	mux.HandleFunc("POST /v1/apps/{slug}/restore", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.restoreApp))))
	mux.HandleFunc("GET /v1/deleted-apps", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listDeletedApps))))
	mux.HandleFunc("GET /v1/deleted-apps/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getDeletedApp))))
	mux.HandleFunc("POST /v1/deleted-apps/{id}/restore", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.restoreDeletedApp))))
	mux.HandleFunc("POST /v1/deleted-apps/{id}/purge", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.purgeDeletedAppNow))))
	// First-class preview state keeps URL, expiry, production diff, and
	// observability/configuration links behind the normal read surface.
	mux.HandleFunc("GET /v1/release-report", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getReleaseReport))))
	mux.HandleFunc("GET /v1/unfinished", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listUnfinished))))
	mux.HandleFunc("GET /v1/first-git-previews", s.firstGitPreviewAuth(s.listFirstGitPreviews))
	mux.HandleFunc("POST /v1/first-git-previews/plan", s.firstGitPreviewAuth(s.planFirstGitPreview))
	mux.HandleFunc("POST /v1/first-git-previews/apply", s.firstGitPreviewAuth(s.applyFirstGitPreview))
	mux.HandleFunc("POST /v1/first-git-previews/status", s.firstGitPreviewAuth(s.statusFirstGitPreview))
	mux.HandleFunc("POST /v1/first-git-previews/verify", s.firstGitPreviewAuth(s.verifyFirstGitPreview))
	mux.HandleFunc("POST /v1/first-git-previews/enable-previews", s.firstGitPreviewAuth(s.enableFirstGitPreviewAutomation))
	mux.HandleFunc("POST /v1/first-git-previews/production-tracking", s.firstGitPreviewAuth(s.requireBearer(s.requireScope(api.ScopesGithubManageSurface...)(s.firstGitProductionTracking))))
	mux.HandleFunc("GET /v1/preview/{slug}", s.authLimited(s.requireScope(api.ScopesPreviewStatusReadSurface...)(s.getPreviewStatus)))
	// Mega-C PR-1 / issue #961 leaf 3: one-click preview destroy
	// from a PR comment. Distinct URL from DELETE /v1/apps/{slug}
	// so production apps do not collide with the preview-specific
	// path. Same auth chain (authLimited → requireMFA →
	// requireScope(DeployWriteSurface)) as the production delete
	// — destroying a preview is just as destructive as destroying
	// a production app from the customer's POV.
	mux.HandleFunc("POST /v1/preview/{slug}/destroy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.destroyPreview))))
	mux.HandleFunc("GET /v1/preview/{slug}/environment", s.authLimited(s.requireMFA(s.requireScope(api.ScopesPreviewStatusReadSurface...)(s.getPreviewEnvironmentStatus))))
	mux.HandleFunc("GET /v1/preview/{slug}/production", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getPreviewProduction))))
	mux.HandleFunc("GET /v1/preview/{slug}/browser-checks/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getPreviewEnvironmentBrowserCheck))))
	mux.HandleFunc("GET /v1/preview/{slug}/browser-checks/{id}/compare", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getPreviewBrowserFix))))
	mux.HandleFunc("GET /v1/apps/{slug}/preview-fix-tracks/{preview}/{id}/{commit}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.previewFixTrack))))
	mux.HandleFunc("PUT /v1/apps/{slug}/preview-fix-tracks/{preview}/{id}/{commit}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.previewFixTrack))))
	mux.HandleFunc("POST /v1/preview/{slug}/verify", s.authLimited(s.requireMFA(s.requireScope(api.ScopeAdmin, api.ScopeDeployWrite, api.ScopePreviewsVerify)(s.verifyPreview))))
	mux.HandleFunc("POST /v1/preview/{slug}/request", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.requestPreview)))
	mux.HandleFunc("POST /v1/apps/{slug}/preview-request", s.authLimited(s.requireScope(api.ScopeAdmin, api.ScopeDeployWrite, api.ScopePreviewsRequest)(s.inspectPreview)))
	mux.HandleFunc("POST /v1/previews/request", s.authLimited(s.requireScope(api.ScopeAdmin, api.ScopeDeployWrite, api.ScopePreviewsRequest)(s.inspectPreviewURL)))
	mux.HandleFunc("GET "+publicPreviewReviewPath, previewReviewPage)
	mux.Handle("POST "+publicPreviewReviewPath, middleware.AuthLimit(middleware.AuthLimitConfig{
		Log: s.log, MaxFailures: 30, CountStatuses: []int{middleware.CountEveryAttempt},
	})(http.HandlerFunc(s.redeemPreviewReviewLink)))
	mux.HandleFunc("POST /v1/preview/{slug}/configuration/retry", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.retryPreviewConfiguration))))
	mux.HandleFunc("POST /v1/preview/{slug}/browser-retries", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.planPreviewBrowserRetry))))
	mux.HandleFunc("POST /v1/preview/{slug}/browser-retries/{id}/apply", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.applyPreviewBrowserRetry))))
	mux.HandleFunc("GET /v1/preview/{slug}/browser-retries/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getPreviewBrowserRetry))))
	// Issue #472 / ADR-054 — admin-only signature-enforcement toggle.
	// Mounted with the admin+MFA chain (mirrors PATCH /v1/account/plan
	// at server.go:516) so a customer cannot self-onboard signature
	// enforcement on their own app. The customer PATCH surface above
	// silently drops a customer-set require_signed — see
	// handlers_ext.go::updateApp for the rationale.
	// GET is the customer-scoped, read-only security posture report;
	// it never exposes secrets or raw policy payloads.
	mux.HandleFunc("GET /v1/apps/{slug}/security", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAppSecurity))))
	// Recovery is deploy-scoped but fail-closed: the handler requires a
	// newer live deployment with clean, digest-matched scan evidence across
	// every live canary row before restoring the app to active.
	mux.HandleFunc("POST /v1/apps/{slug}/security/recover", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.recoverAppSecurityQuarantine)))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/security", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.patchAppSecurity))))
	// Issue #472 / ADR-054 — per-app cosign trusted-publisher list
	// (admin + MFA). GET requires admin (read), PUT/DELETE require
	// admin + MFA (write). The mount chain handles both via the
	// admin scope; the same authLimited → requireMFA → requireScope
	// wrapper covers both verbs. Mirrors the env / secrets handlers
	// above for the (slug, name) resource pattern.
	mux.HandleFunc("GET /v1/apps/{slug}/trusted_signers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.listTrustedSigners))))
	mux.HandleFunc("PUT /v1/apps/{slug}/trusted_signers/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.upsertTrustedSigner))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/trusted_signers/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.deleteTrustedSigner))))

	// ADR-119: per-app static egress IP (Scale-only, BYOIP, single-
	// node v1). Customer-scoped (no admin, no MFA) — the customer
	// owns the pin. The feature-flag check (api.StaticEgressIPEnabled)
	// runs inside each handler so a dark-launched cluster signals
	// 402 (not 404) until the operator sets FAAS_STATIC_EGRESS_IP_ENABLED.
	// Same posture as the tenant-surfaces block above.
	mux.HandleFunc("GET /v1/apps/{slug}/static-egress-ip", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAppStaticEgressIP))))
	mux.HandleFunc("PUT /v1/apps/{slug}/static-egress-ip", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.setAppStaticEgressIP))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/static-egress-ip", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.clearAppStaticEgressIP))))

	// Provider-neutral private-network attachment intent. The feature flag is
	// checked inside each handler so the routes can be dark-launched before a
	// provider connector is deployed. Mutations are MFA-protected and scoped
	// like the static-egress customer surface.
	mux.HandleFunc("GET /v1/apps/{slug}/network/private", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAppPrivateNetworkAttachment))))
	mux.HandleFunc("PUT /v1/apps/{slug}/network/private", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.setAppPrivateNetworkAttachment))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/network/private", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.clearAppPrivateNetworkAttachment))))
	// The app's own blocked outbound connections, read like the network
	// surface above.
	mux.HandleFunc("GET /v1/apps/{slug}/egress/blocked", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAppBlockedEgress))))

	// Issue #879 / ADR-100 PR-C — tenant surfaces (customer-facing
	// hostname routing primitive). Feature-flagged via
	// api.TenantSurfacesEnabled(); the flag check runs inside each
	// handler so the routes return a stable 503 feature-unavailable
	// problem (not 404 or a plan denial) when the operator has not
	// yet enabled the cluster-side surface. Auth chain mirrors
	// the closest precedent (custom_domains at server.go:986):
	// authLimited → requireMFA → requireScope(deploy:write) for
	// mutators, requireScope(read) for the list/get.
	mux.HandleFunc("GET /v1/apps/{slug}/tenant-surfaces", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listTenantSurfaces))))
	mux.HandleFunc("POST /v1/apps/{slug}/tenant-surfaces", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createTenantSurface)))))
	mux.HandleFunc("GET /v1/apps/{slug}/tenant-surfaces/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getTenantSurface))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/tenant-surfaces/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteTenantSurface))))
	mux.HandleFunc("POST /v1/apps/{slug}/tenant-surfaces/{id}/hostnames", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.addTenantHostname)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/tenant-surfaces/{id}/hostnames/{hostname}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.removeTenantHostname))))

	// Issue #270 / ADR-101 / PR-A: OIDC / keyless deploy auth.
	// POST /v1/auth/oidc/exchange mints a short-lived opaque bearer
	// from an IdP-issued JWT. The route is anonymous (the caller
	// has no session, no bearer — the JWT IS the auth) so it's
	// mounted via middleware.AuthLimit (per-IP rate limit, no
	// session required) on the shared apiAuthLimiter. The 10/min/IP
	// envelope is shared with the rest of the API surface so an
	// OIDC brute-force contributes to the same counter as the
	// bearer / login endpoints. The handler is built in
	// newServerWithDeps (cmd/apid/server.go:670) and stamped on
	// s.oidcHandler; nil here means a legacy test that hasn't
	// wired the OIDC surface, in which case the route is
	// intentionally not mounted.
	if s.oidcHandler != nil {
		mux.Handle("POST /v1/auth/oidc/exchange", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(s.oidcHandler))
	}

	// Deployments.
	mux.HandleFunc("GET /v1/apps/{slug}/deployment-cron-staging", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.getDeploymentCronStagingSnapshot))))
	mux.HandleFunc("POST /v1/apps/{slug}/deployment-cron-staging", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.applyDeploymentCronStaging))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployment-staging", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.getDeploymentStagingSnapshot))))
	mux.HandleFunc("POST /v1/apps/{slug}/deployment-staging", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.applyDeploymentStaging))))
	// App-scoped deployment history read. The slug is resolved through
	// loadApp so cross-account probes collapse to the same 404 surface as
	// the latest-deployment endpoint; pagination stays on the app's index.
	mux.HandleFunc("GET /v1/apps/{slug}/deployments", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.listAppDeployments))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployment-promotions/{attempt_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.getDeploymentPromotionReceipt))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.promotionRepairSubmission))))
	mux.HandleFunc("PUT /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.promotionRepairSubmission))))
	mux.HandleFunc("POST /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission/apply", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.applyPromotionRepairSubmission))))
	mux.HandleFunc("POST /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission/recover", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.applyPromotionRepairSubmission))))
	mux.HandleFunc("POST /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission/patch-runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.promotionRepairPatch))))
	mux.HandleFunc("POST /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission/patch-runs/revalidate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.revalidatePromotionRepairPatch))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission/patch-runs/{run_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.promotionRepairPatch))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.promotionRepairDraft))))
	mux.HandleFunc("PUT /v1/apps/{slug}/deployment-promotions/{attempt_id}/repair", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.promotionRepairDraft))))
	mux.HandleFunc("POST /v1/apps/{slug}/deployment-promotions/{attempt_id}/verify", s.authLimited(s.requireMFA(s.requireScope(api.ScopeAdmin, api.ScopeDeployWrite)(s.verifyDeploymentPromotion))))
	mux.HandleFunc("PUT /v1/apps/{slug}/postgres/app-recovery-rehearsals/{run}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.startPostgresAppRehearsal))))))
	mux.HandleFunc("GET /v1/apps/{slug}/postgres/app-recovery-rehearsals/check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.checkPostgresAppRehearsalEvidence)))))
	mux.HandleFunc("GET /v1/apps/{slug}/postgres/app-recovery-rehearsals/preflight", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.previewPostgresAppRehearsalAdmission)))))
	mux.HandleFunc("GET /v1/apps/{slug}/postgres/app-recovery-rehearsals/{run}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getPostgresAppRehearsal)))))
	mux.HandleFunc("GET /v1/apps/{slug}/postgres/app-recovery-rehearsals/{run}/probe", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getPostgresAppRehearsalProbe)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/deployment-promotions/{attempt_id}/replays/{run}", s.authLimited(s.requireMFA(s.requireScope(api.ScopeAdmin, api.ScopeDeployWrite)(s.requireVerifiedEmail(s.startProductionReplay)))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployment-promotions/{attempt_id}/replays/{run}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.getProductionReplay))))
	mux.HandleFunc("PUT /v1/apps/{slug}/deployment-promotions/{attempt_id}/replay-comparisons/{comparison}", s.authLimited(s.requireMFA(s.requireScope(api.ScopeAdmin, api.ScopeDeployWrite)(s.requireVerifiedEmail(s.startProductionReplayComparison)))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployment-promotions/{attempt_id}/replay-comparisons/{comparison}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.getProductionReplayComparison))))
	mux.HandleFunc("GET /v1/apps/{slug}/replay-comparisons/{comparison}/repair", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.getProductionReplayRepair))))
	mux.HandleFunc("PUT /v1/apps/{slug}/replay-comparisons/{comparison}/draft", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.prepareProductionReplayDraft))))
	mux.HandleFunc("GET /v1/apps/{slug}/replay-comparisons/{comparison}/draft", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.getProductionReplayDraft))))
	mux.HandleFunc("PUT /v1/apps/{slug}/replay-comparisons/{comparison}/draft/verification", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.verifyProductionReplayDraft)))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployment-submissions/{attempt_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.getDeploymentSubmission))))
	mux.HandleFunc("GET /v1/apps/{slug}/service-aborts/{attempt_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.getServiceAbortReceipt))))
	// Stable customer-managed names for immutable deployment rows. These
	// control-plane operations do not change production traffic; the gateway
	// hostname integration is a follow-up stack PR.
	mux.HandleFunc("GET /v1/apps/{slug}/deployment-aliases", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.listDeploymentAliases))))
	mux.HandleFunc("PUT /v1/apps/{slug}/deployment-aliases/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.setDeploymentAlias))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/deployment-aliases/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteDeploymentAlias))))
	// App-scoped release cockpit: current deployment, predecessor, field-level
	// diff, and the eligible rollback target in one read.
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{id}/summary", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.getAppDeploymentSummary))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{id}/efficiency", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getReleaseEfficiency))))
	mux.HandleFunc("POST /v1/apps/{slug}/deployments", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.withDeploymentSubmission(s.idempotentDeploy(s.createDeployment)))))))
	// Published artifacts have a durable app/scope/digest identity; always read
	// its current row rather than caching a pending HTTP deployment receipt.
	mux.HandleFunc("POST /v1/apps/{slug}/image-published", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.publishAppImage)))))
	// App-scoped latest-deployment read. This is the public counterpart to
	// Store.LatestDeployment already used by the dashboard and deploy pipeline;
	// it avoids forcing app-centric clients through the account-wide list.
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/latest", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.getLatestAppDeployment))))
	mux.HandleFunc("GET /v1/apps/{slug}/rollouts/active", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.getActiveProductionRollout))))
	mux.HandleFunc("GET /v1/apps/{slug}/rollouts/history", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.listProductionRolloutOutcomes))))
	mux.HandleFunc("POST /v1/apps/{slug}/deployments/dev-source", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.withDeploymentSubmission(s.idempotentDeploy(s.handleDevSourceDeploy)))))))
	// ADR-117 §Production-ready follow-on, C2 — per-stage retry.
	// Same auth chain as createDeployment (authLimited → requireMFA
	// → requireScope(ScopesDeployWriteSurface)). NOT wrapped in
	// s.idempotent: every retry call creates a fresh deployments
	// row, so idempotency-key collapse would silently mask the
	// new-row creation. The closed-vocab guard lives in the
	// handler (state.IsStageName) — invalid from_stage returns 400
	// with a structured RFC 7807 problem before the storage call.
	mux.HandleFunc("POST /v1/deployments/{id}/mcp-task-hold/retry", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.retryMCPTaskPromotionHold))))
	mux.HandleFunc("POST /v1/deployments/{id}/retry", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.retryDeployment))))
	// DEPLOY-PROV-4 / ADR-092 / issue #739 — headless source-ref
	// deploy from CI. Same auth chain as the multipart sibling
	// (authLimited → requireMFA → requireScope(ScopesDeployWriteSurface)
	// → idempotent). Idempotency-Key on a CI retry collapses to the
	// same build row; handler resolves the install token via the
	// githubd gRPC bridge (cmd/apid/githubd_client.go) and streams
	// the upstream tarball straight into validateAndSpool.
	mux.HandleFunc("POST /v1/apps/{slug}/deployments/source-ref", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.withDeploymentSubmission(s.idempotentDeploy(s.handleSourceRefDeploy)))))))

	mux.HandleFunc("POST /v1/apps/{slug}/source-review", s.authLimited(s.requireMFA(s.requireScope(api.ScopeAdmin, api.ScopeAppsRead, api.ScopeDeployWrite)(s.reviewSourceRef))))
	// Issue #961 / Mega-A PR-1 — zero-config local-tarball deploy.
	// The CLI is the trust root on this path; apid does NOT consult
	// github_installations and does NOT attempt a server-side git
	// fetch. See docs/adr/0XX-local-tarball-deploy-trust-root.md.
	// Parallel to source-ref, not a replacement — that gate stays
	// load-bearing for `--repo X --ref SHA` semantics.
	// The legacy multipart path remains available during the resumable-upload
	// migration, but advertise the successor on every response (including
	// auth failures) so older clients can move to POST /v1/uploads.
	mux.Handle("POST /v1/apps/{slug}/deployments/source-tarball", s.withDeprecationHTTP(legacySourceTarballLink, s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.withDeploymentSubmission(s.idempotentDeploy(s.handleSourceTarballDeploy))))))))
	// PR-1 of issue #1182 §P1 packaging follow-up — resumable
	// upload protocol. The legacy endpoint above stays active;
	// PR-2 wires the CLI to these 4 endpoints; PR-3 deprecates
	// the legacy one with RFC 9745 Deprecation, RFC 8594 Sunset, and
	// RFC 8288 migration links.
	//
	// upload_sessions.id IS the dedupe key for commit retries
	// (see upload_commit_outcomes companion table), so the
	// Idempotency-Key middleware is intentionally NOT wired
	// here — it would short-circuit a *new* session creation
	// that should otherwise succeed.
	//
	// Start and commit publish code like the legacy endpoint, so they
	// carry its verified-email gate; the handlers apply the
	// organization app check (appaccess.Authorize) once they resolve
	// the app.
	mux.HandleFunc("POST /v1/uploads", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.handleStartUpload)))))
	mux.HandleFunc("GET /v1/uploads/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.handleGetUpload))))
	mux.HandleFunc("PATCH /v1/uploads/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.handleAppendUpload))))
	mux.HandleFunc("POST /v1/uploads/{id}/commit", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.handleCommitUpload)))))
	mux.HandleFunc("DELETE /v1/uploads/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.handleCancelUpload))))
	// Compose local images staged for a project apply (ADR-20261130140000).
	// They share the upload handlers; uploadSessionOwner keeps staged and
	// app sessions on their own routes. Organization forms are registered
	// with the other organization project routes.
	mux.HandleFunc("POST /v1/projects/_image-uploads", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.handleStartProjectImageUpload)))))
	mux.HandleFunc("GET /v1/projects/_image-uploads", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.handleGetUpload))))
	mux.HandleFunc("PATCH /v1/projects/_image-uploads", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.handleAppendUpload))))
	mux.HandleFunc("DELETE /v1/projects/_image-uploads", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.handleCancelUpload))))
	mux.HandleFunc("GET /v1/apps/{slug}/image-base", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.handleGetAppImageBase))))
	// PR-1 of the deploy-diff cluster — server-side pre-deploy
	// preview. Read-only (no DB writes, no audit row, no deployment
	// row), so the auth chain matches GET /v1/apps/{slug}/metrics
	// (server.go:785): authLimited with NO requireMFA. A CI key with
	// `apps:read` is sufficient, and so is deploy:write: a deploy token
	// previews the deploy it may make (rc.318 field report). The diff
	// names env keys, never values, and a deploy token stays bound to its
	// app (ADR-20261031162858). Cross-account isolation is via loadApp at
	// handlers_diff.go:diffApp.
	mux.HandleFunc("POST /v1/apps/{slug}/diff", s.authLimited(s.requireScope(api.ScopesDeployTargetReadSurface...)(s.diffApp)))
	// ADR-126 / issue #975 item #2 — OpenAPI Import + Auto-Generation.
	// Five app-scoped routes keyed on {slug}, distinct from the
	// deployment-keyed getOpenAPIDoc / patchOpenAPIDoc / openAPIDocDelete
	// family above (item #1, lines 1025-1027). The GET accepts
	// ?source=manual_import|auto so the dashboard can fetch either
	// the customer's uploaded doc verbatim or the platform-merged
	// auto-gen spec (cache-backed per app). Plan-tier gate is gone
	// (limits are abuse-surface, not tier — Free can import up to
	// the per-account row cap). The dry-run POST is read-only so it
	// rides the read-scope chain with no requireMFA (same posture
	// as /v1/apps/{slug}/diff just above).
	mux.HandleFunc("GET /v1/apps/{slug}/openapi", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppOpenAPI)))
	// Read-only route-policy preview: declared OpenAPI operations joined with
	// gatewayd-observed routes and matching edge rules. It deliberately stays
	// on the read-scope chain with no MFA because it performs no writes.
	mux.HandleFunc("GET /v1/apps/{slug}/openapi/preview", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppOpenAPIPolicyPreview)))
	// ADR-121: read-only declared contract diff. The endpoint is registered
	// even while dark-launched so clients receive the stable 503 feature code.
	mux.HandleFunc("GET /v1/apps/{slug}/openapi/diff", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppOpenAPIContractDiff)))
	mux.HandleFunc("POST /v1/apps/{slug}/openapi", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.postAppOpenAPIImport))))
	// ADR-20261122220000: the app's gregale.verify.yaml. Writes change what
	// gates a production deploy, so they take MFA and deploy scope.
	mux.HandleFunc("GET /v1/apps/{slug}/verification-contract", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getVerificationContract)))
	mux.HandleFunc("PUT /v1/apps/{slug}/verification-contract", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putVerificationContract))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/verification-contract", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteVerificationContract))))
	mux.HandleFunc("POST /v1/apps/{slug}/openapi/dry-run", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.postAppOpenAPIImportDryRun)))
	// Explicit OpenAPI policy plan/apply. The write path requires MFA and
	// deploy scope; the handler itself remains read-only until confirm=true
	// carries the hash returned by a preceding plan request.
	mux.HandleFunc("POST /v1/apps/{slug}/openapi/apply", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.postAppOpenAPIPolicyApply)))))
	mux.HandleFunc("POST /v1/apps/{slug}/route-policy/plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.postRoutePolicyPlan))))
	mux.HandleFunc("POST /v1/apps/{slug}/route-policy/apply", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.postRoutePolicyApply))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-policy/receipts/{receipt_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getRoutePolicyReceipt))))
	mux.HandleFunc("GET /v1/apps/{slug}/routes/advice", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getRouteAdvice))))
	mux.HandleFunc("GET /v1/apps/{slug}/routes/awake", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getRouteAwake))))
	mux.HandleFunc("GET /v1/apps/{slug}/routes/insights", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getRouteInsights))))
	mux.HandleFunc("POST /v1/apps/{slug}/routes/insights/{id}/fix", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.fixRouteInsight)))))
	mux.HandleFunc("GET /v1/apps/{slug}/service-wake-ahead", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getServiceWakeAhead))))
	mux.HandleFunc("PUT /v1/apps/{slug}/service-wake-ahead", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putServiceWakeAhead))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-priorities", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getRoutePriorities))))
	mux.HandleFunc("PUT /v1/apps/{slug}/route-priorities", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putRoutePriorities))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/route-priorities", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteRoutePriorities))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-budgets/receipts/{request_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getEnvironmentRouteBudgetReceipt))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-budgets", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getEnvironmentRouteBudgets))))
	mux.HandleFunc("PUT /v1/apps/{slug}/route-budgets", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putEnvironmentRouteBudgets))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-monitor", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getRouteMonitor))))
	mux.HandleFunc("PUT /v1/apps/{slug}/route-monitor", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putRouteMonitor))))
	mux.HandleFunc("POST /v1/apps/{slug}/route-monitor/preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.postRouteMonitorPreview))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-monitor/report", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getRouteMonitorReport))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-monitor/incidents", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listRouteMonitorIncidents))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-monitor/incidents/{incident}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getRouteMonitorIncident))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-monitor/regressions/{incident}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getRouteRegressionEvidence))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-health/gate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getRouteHealthGate))))
	mux.HandleFunc("PUT /v1/apps/{slug}/route-health/gate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putRouteHealthGate))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-health/deployments/{deployment}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getRouteHealthReport))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-health/deployments/{deployment}/impact", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getCanaryImpact))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-health/deployments/{deployment}/investigation", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getRouteHealthInvestigation))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-health/deployments/{deployment}/history", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listRouteHealthHistory))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-health/deployments/{deployment}/history/{decision_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getRouteHealthHistoryEntry))))
	mux.HandleFunc("GET /v1/apps/{slug}/bindings/release-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getBindingReleasePolicy))))
	mux.HandleFunc("PUT /v1/apps/{slug}/bindings/release-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putBindingReleasePolicy))))
	mux.HandleFunc("PUT /v1/apps/{slug}/bindings/release-policy-with-object-storage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putObjectStorageBindingReleasePolicy))))
	mux.HandleFunc("PUT /v1/apps/{slug}/bindings/release-policy-with-queues", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putQueueBindingReleasePolicy))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-requirements/gate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getCanaryRouteGate))))
	mux.HandleFunc("PUT /v1/apps/{slug}/route-requirements/gate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putCanaryRouteGate))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-removal/policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getRouteRemovalPolicy))))
	mux.HandleFunc("PUT /v1/apps/{slug}/route-removal/policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireSameOrigin(s.putRouteRemovalPolicy)))))
	mux.HandleFunc("POST /v1/apps/{slug}/route-lifecycle/approvals", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireSameOrigin(s.postRouteLifecycleApproval)))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-lifecycle/history", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getRouteLifecycleHistory))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-lifecycle/approvals/{approval_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getRouteLifecycleApproval))))
	mux.HandleFunc("POST /v1/apps/{slug}/route-removal/approvals", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireSameOrigin(s.postRouteRemovalApproval)))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-removal/check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getRouteRemovalCheck))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-requirements", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getSavedRouteRequirements))))
	mux.HandleFunc("PUT /v1/apps/{slug}/route-requirements", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putSavedRouteRequirements))))
	mux.HandleFunc("POST /v1/apps/{slug}/route-requirements/check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.postCheckRouteRequirements))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-requirements/checks/{deployment}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAutomaticRouteCheck))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-requirements/checks/{deployment}/history", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listRouteCheckHistory))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-requirements/checks/{deployment}/history/{check_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getRouteCheckHistoryEntry))))
	mux.HandleFunc("POST /v1/apps/{slug}/route-requirements/checks/{deployment}/refresh", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.refreshAutomaticRouteCheck))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/openapi", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteAppOpenAPIImport))))
	mux.HandleFunc("GET /v1/deployments/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.getDeployment))))
	// Per-deploy grype scan drill-down (issue #464 / ADR-055).
	// Returns the typed api.ScanResult envelope (status,
	// severity counts, vulnerabilities, error). 404 on
	// not-yet-scanned or cross-account; IDOR posture
	// identical to getDeployment above.
	mux.HandleFunc("GET /v1/deployments/{id}/status", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.getDeploymentStatus))))
	mux.HandleFunc("GET /v1/deployments/{id}/scan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getDeploymentScan))))
	// Per-deployment deployment_audit timeline (issue #976 /
	// ADR-122 / SAFE-RELEASES-E.2 + production-leveling Stream A).
	// Returns the same shape the dashboard's
	// deployment_detail.html audit block reads (api.ListDeploymentAuditResponse).
	// IDOR posture identical to getDeployment above — the handler
	// re-validates the deployment belongs to acct via s.store.AppByDeploymentID.
	mux.HandleFunc("GET /v1/apps/{slug}/mcp-catalog-monitor", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(mcpcatalog.Handler(s.store, s.authMw)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/mcp-catalog-monitor", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(mcpcatalog.Handler(s.store, s.authMw)))))
	mux.HandleFunc("GET /v1/mcp-connection-health", s.authLimited(s.requireScope(api.ScopesAdminOnly...)(mcpcatalog.ConnectionHealthHandler(s.store))))
	mux.HandleFunc("GET /v1/tool-publications/{id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(toolregistry.Handler(s.store, os.Getenv("FAAS_MCP_PRIVATE_TOOL_PUBLICATION") == "1"))))
	mux.HandleFunc("GET /v1/task-tool-source-intents/{id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.privateTools.HostedTaskSourceIntent())))
	mux.HandleFunc("PUT /v1/task-tool-source-intents/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.privateTools.HostedTaskSourceIntent()))))
	// Review changes recheck authority and pins in their own journal transaction;
	// a generic Idempotency-Key response replay must never bypass those checks.
	mux.HandleFunc("POST /v1/task-tool-source-intents/{id}/check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.privateTools.HostedTaskSourceIntent()))))
	mux.HandleFunc("PUT /v1/task-tool-source-intents/{id}/decision", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.privateTools.HostedTaskSourceIntent()))))
	mux.HandleFunc("GET /v1/task-tool-source-intents/{id}/bindings", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.privateTools.HostedTaskBindings())))
	mux.HandleFunc("PUT /v1/task-tool-source-intents/{id}/bindings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.privateTools.HostedTaskBindings()))))
	mux.HandleFunc("POST /v1/task-tool-source-intents/{id}/bindings/check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.privateTools.HostedTaskBindings()))))
	mux.HandleFunc("POST /v1/task-tool-source-intents/{id}/bindings/revoke", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.privateTools.HostedTaskBindings()))))
	mux.HandleFunc("GET /v1/task-tool-source-intents/{id}/rehearsal", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.privateTools.HostedTaskRehearsal()))))
	mux.HandleFunc("PUT /v1/task-tool-source-intents/{id}/rehearsal", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.privateTools.HostedTaskRehearsal()))))
	mux.HandleFunc("PUT /v1/task-tool-source-intents/{id}/rehearsal/decision", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.privateTools.HostedTaskRehearsal()))))

	mux.HandleFunc("GET /v1/task-tool-release-intents/{id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.privateTools.TaskReleaseIntent())))
	mux.HandleFunc("PUT /v1/task-tool-release-intents/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.privateTools.TaskReleaseIntent()))))
	mux.HandleFunc("POST /v1/task-tool-release-intents/{id}/check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.privateTools.TaskReleaseIntent()))))
	mux.HandleFunc("PUT /v1/task-tool-release-intents/{id}/decision", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.privateTools.TaskReleaseIntent()))))
	mux.HandleFunc("POST /v1/task-tool-release-intents/{id}/recovery/retire", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.privateTools.TaskReleaseRetire(s.parkAppIfDeployment)))))
	mux.HandleFunc("POST /v1/task-tool-release-intents/{id}/recovery/restore", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.privateTools.TaskReleaseRestore(s.updateDeploymentTraffic)))))
	mux.HandleFunc("PUT /v1/tool-publications/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(toolregistry.Handler(s.store, os.Getenv("FAAS_MCP_PRIVATE_TOOL_PUBLICATION") == "1")))))
	mux.HandleFunc("POST /v1/tool-publications/{id}/outcome", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(toolregistry.Handler(s.store, os.Getenv("FAAS_MCP_PRIVATE_TOOL_PUBLICATION") == "1")))))
	mux.HandleFunc("GET /v1/tool-registry", s.authLimited(s.requireScope(api.ScopesReadSurface...)(toolregistry.Search(s.store))))
	mux.HandleFunc("GET /v1/tool-registry/{version}/tools/{name}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(toolregistry.Describe(s.store))))
	s.privateToolsOnce.Do(func() { s.privateTools = s.newPrivateTools() })
	mux.HandleFunc("POST /v1/tool-publications/{id}/verification", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.privateTools.PublicationVerification()))))
	mux.HandleFunc("PUT /v1/tool-publications/{id}/verification", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.privateTools.PublicationVerification()))))
	toolConnections := toolregistry.Connections(s.store, s.agentConnectionDeps().Audit)
	mux.HandleFunc("GET /v1/tool-oauth-connections", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(toolConnections))))
	mux.HandleFunc("GET /v1/tool-oauth-connections/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(toolConnections))))
	mux.HandleFunc("PUT /v1/tool-oauth-connections/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(toolConnections))))
	mux.HandleFunc("DELETE /v1/tool-oauth-connections/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(toolConnections))))
	mux.HandleFunc("GET /v1/tool-oauth-connections/{id}/authorization", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.privateTools.AuthorizationHandler()))))
	mux.HandleFunc("POST /v1/tool-oauth-connections/{id}/authorization", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.privateTools.AuthorizationHandler()))))
	mux.HandleFunc("GET /v1/delegated-tool-connections/{grant}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(toolregistry.DelegatedConnection(s.store))))
	mux.HandleFunc("POST /v1/delegated-tool-invocations/{id}/execute", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.privateTools.Handler()))))
	toolGrantAPI := toolregistry.Grants(s.store, s.agentConnectionDeps().Audit)
	delegatedToolsAPI := toolregistry.DelegatedInvocations(s.store, s.agentConnectionDeps().Audit)
	mux.HandleFunc("GET /v1/delegated-tool-invocations/{id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(delegatedToolsAPI)))
	mux.HandleFunc("PUT /v1/delegated-tool-invocations/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(delegatedToolsAPI))))
	mux.HandleFunc("POST /v1/delegated-tool-invocations/{id}/{action}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(delegatedToolsAPI))))
	mux.HandleFunc("GET /v1/tool-grants", s.authLimited(s.requireScope(api.ScopesAdminOnly...)(toolGrantAPI)))
	mux.HandleFunc("GET /v1/tool-grants/{id}", s.authLimited(s.requireScope(api.ScopesAdminOnly...)(toolGrantAPI)))
	mux.HandleFunc("PUT /v1/tool-grants/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(toolGrantAPI))))
	mux.HandleFunc("DELETE /v1/tool-grants/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(toolGrantAPI))))
	mux.HandleFunc("GET /v1/tool-invocations/{id}", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(toolregistry.Invocations(s.store))))
	mux.HandleFunc("PUT /v1/tool-invocations/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(toolregistry.Invocations(s.store)))))
	mux.HandleFunc("POST /v1/tool-invocations/{id}/{action}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(toolregistry.Invocations(s.store)))))
	mux.HandleFunc("GET /v1/mcp-oauth-retirements", s.authLimited(s.requireScope(api.ScopesAdminOnly...)(mcpcatalog.RetirementHandler(s.store))))
	mux.HandleFunc("POST /v1/mcp-oauth-retirements/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(mcpcatalog.RetirementHandler(s.store)))))
	mux.HandleFunc("POST /v1/apps/{slug}/mcp-catalog-monitor/oauth", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(mcpcatalog.OAuthHandler(s.store, s.authMw, hostIdentitiesForUnseal)))))
	mux.HandleFunc("POST /v1/apps/{slug}/mcp-catalog-monitor/observations", s.authLimited(s.requireScope(api.ScopesMetricsWriteSurface...)(mcpcatalog.Handler(s.store, s.authMw))))
	mux.HandleFunc("GET /v1/deployments/{id}/audit", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listDeploymentAudit))))
	readiness := mcpreadiness.New(s.store, s.mcpReadinessPreview, s.authMw)
	readiness.Identities = hostIdentitiesForUnseal
	readiness.AccountIdentities = accountIdentitiesFor
	readiness.FallbackURL = resolveAndCheckEgress
	readiness.FallbackSeal = sealMCPFallbackSecret
	readiness.PagerDutySeal = sealMCPPagerDutyKey
	readiness.PagerDutyAcknowledgementSeal = sealMCPPagerDutyWebhookSecret
	mux.Handle("POST /v1/webhooks/mcp-readiness/pagerduty/{id}", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(readiness.PagerDutyAcknowledgementWebhook)))
	mux.Handle("POST /v1/webhooks/mcp-readiness/pagerduty/{id}/{destination}", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(readiness.PagerDutyAcknowledgementWebhook)))
	mux.HandleFunc("GET /v1/apps/{slug}/alerts/{id}/mcp-readiness-pagerduty-acknowledgements", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(readiness.PagerDutyAcknowledgements))))
	mux.HandleFunc("PUT /v1/apps/{slug}/alerts/{id}/mcp-readiness-pagerduty-acknowledgements", s.authLimited(s.requireMFA(s.requireScope(api.ScopeAdmin)(readiness.PagerDutyAcknowledgements))))
	mux.HandleFunc("GET /v1/apps/{slug}/alerts/{id}/mcp-readiness-pagerduty-acknowledgements/events", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(readiness.PagerDutyAcknowledgementEvents))))
	if s.audit != nil {
		readiness.Audit = s.audit.Emit
	}
	mux.HandleFunc("GET /v1/apps/{slug}/mcp-readiness-maintenance", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(readiness.Maintenance))))
	mux.HandleFunc("POST /v1/apps/{slug}/mcp-readiness-maintenance", s.authLimited(s.requireMFA(s.requireScope(api.ScopeAdmin)(readiness.Maintenance))))
	mux.HandleFunc("POST /v1/apps/{slug}/mcp-readiness-maintenance/{id}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopeAdmin)(readiness.Maintenance))))
	mux.HandleFunc("GET /v1/apps/{slug}/mcp-readiness-notifications", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(readiness.Notifications))))
	mux.HandleFunc("POST /v1/apps/{slug}/mcp-readiness-notifications/actions", s.authLimited(s.requireMFA(s.requireScope(api.ScopeAdmin)(readiness.Notifications))))
	mux.HandleFunc("GET /v1/apps/{slug}/alerts/{id}/mcp-readiness-pagerduty", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(readiness.PagerDuty))))
	mux.HandleFunc("PUT /v1/apps/{slug}/alerts/{id}/mcp-readiness-pagerduty", s.authLimited(s.requireMFA(s.requireScope(api.ScopeAdmin)(readiness.PagerDuty))))
	mux.HandleFunc("GET /v1/apps/{slug}/alerts/{id}/mcp-readiness-reminder-defaults", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(readiness.ReminderDefaults))))
	mux.HandleFunc("PUT /v1/apps/{slug}/alerts/{id}/mcp-readiness-reminder-defaults", s.authLimited(s.requireMFA(s.requireScope(api.ScopeAdmin)(readiness.ReminderDefaults))))
	mux.HandleFunc("GET /v1/apps/{slug}/alerts/{id}/mcp-readiness-fallback", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(readiness.Fallback))))
	mux.HandleFunc("PUT /v1/apps/{slug}/alerts/{id}/mcp-readiness-fallback", s.authLimited(s.requireMFA(s.requireScope(api.ScopeAdmin)(readiness.Fallback))))
	mux.HandleFunc("GET /v1/apps/{slug}/mcp-readiness-attention", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(readiness.Attention))))
	mux.HandleFunc("GET /v1/apps/{slug}/mcp-readiness-incidents/{id}/attention-actions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(readiness.Attention))))
	mux.HandleFunc("POST /v1/apps/{slug}/mcp-readiness-incidents/{id}/attention-actions", s.authLimited(s.requireMFA(s.requireScope(api.ScopeAdmin)(readiness.Attention))))
	mux.HandleFunc("GET /v1/apps/{slug}/mcp-readiness-incidents", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(readiness.Incidents))))
	mux.HandleFunc("GET /v1/apps/{slug}/mcp-readiness-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(readiness.Policy))))
	mux.HandleFunc("PUT /v1/apps/{slug}/mcp-readiness-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopeAdmin)(readiness.Policy))))
	mux.HandleFunc("GET /v1/apps/{slug}/mcp-readiness-policy/history", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(readiness.PolicyHistory))))
	mux.HandleFunc("GET /v1/apps/{slug}/mcp-readiness-policy/history/{revision}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(readiness.PolicyHistory))))
	mux.HandleFunc("GET /v1/apps/{slug}/mcp-readiness-policy/diff", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(readiness.PolicyHistory))))
	mux.HandleFunc("POST /v1/apps/{slug}/mcp-readiness-policy/history/{revision}/restore", s.authLimited(s.requireMFA(s.requireScope(api.ScopeAdmin)(readiness.PolicyHistory))))
	mux.HandleFunc("GET /v1/deployments/{id}/mcp-readiness", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(readiness.Deployment))))
	mux.HandleFunc("POST /v1/deployments/{id}/mcp-readiness", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(readiness.Deployment))))
	mux.HandleFunc("POST /v1/deployments/{id}/mcp-readiness-overrides", s.authLimited(s.requireMFA(s.requireScope(api.ScopeAdmin)(readiness.Override))))
	mux.HandleFunc("GET /v1/deployments/{id}/mcp-admissions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(mcpadmission.Handler(s.store, false)))))
	mux.HandleFunc("GET /v1/mcp/admissions/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(mcpadmission.Handler(s.store, true)))))
	// ADR-122 / issue #975 item #1: per-deployment OpenAPI
	// document discovery surface. Three routes (GET, PATCH,
	// DELETE) under /v1/apps/{slug}/deployments/{deployment}/openapi.
	// The plan-tier gate lives in the handler (free → 402
	// CodePlanOpenAPIDocsNotAllowed) so a Free customer posting
	// to a non-existent slug still gets a clean 402, not a 404
	// slug leak (same pattern as createEdgeRule /
	// createAlertRule). The microVM captures the doc during
	// cold boot on every plan; the apid only SERVES the doc
	// on paid plans.
	// ADR-202 custom application metrics. The PUT is the one scaling-path
	// write a customer's own infrastructure calls directly — a cron, a
	// database trigger — so it takes the ordinary app-write scope rather
	// than a deploy scope.
	mux.HandleFunc("PUT /v1/apps/{slug}/custom-metrics/{name}", s.authLimited(s.requireScope(api.ScopesMetricsWriteSurface...)(s.putCustomMetric)))
	mux.HandleFunc("GET /v1/apps/{slug}/custom-metrics", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listCustomMetrics)))
	mux.HandleFunc("DELETE /v1/apps/{slug}/custom-metrics/{name}", s.authLimited(s.requireScope(api.ScopesMetricsWriteSurface...)(s.deleteCustomMetric)))
	// MCP task compatibility is an observer-owned, bounded aggregate snapshot.
	// The observer publishes it through the existing metrics:write scope; the
	// account read surface lets operators inspect freshness and handler counts.
	mux.HandleFunc("PUT /v1/apps/{slug}/mcp-task-compatibility", s.authLimited(s.requireScope(api.ScopesMetricsWriteSurface...)(s.putMCPTaskCompatibilityReport)))
	mux.HandleFunc("GET /v1/apps/{slug}/mcp-task-compatibility", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getMCPTaskCompatibilityReport)))
	// ADR-745 — custom metric history recorded from the exporter.
	mux.HandleFunc("GET /v1/apps/{slug}/custom-metrics/{name}/series", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getCustomMetricSeries)))
	// ADR-745 — OTLP/HTTP metric exports stored as custom metrics.
	mux.HandleFunc("POST /v1/apps/{slug}/otlp/v1/metrics", s.authLimited(s.requireScope(api.ScopesMetricsWriteSurface...)(s.postOTLPMetrics)))
	// ADR-747: customer-defined SLO definitions.
	mux.HandleFunc("GET /v1/apps/{slug}/slos", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listSLOs)))
	mux.HandleFunc("POST /v1/apps/{slug}/slos", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createSLO))))
	mux.HandleFunc("GET /v1/apps/{slug}/slos/{id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getSLO)))
	mux.HandleFunc("DELETE /v1/apps/{slug}/slos/{id}", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteSLO)))
	// ADR-748: synthetic HTTP checks.
	mux.HandleFunc("GET /v1/apps/{slug}/protection", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppProtection)))
	mux.HandleFunc("PUT /v1/apps/{slug}/protection", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.setAppProtection)))
	mux.HandleFunc("GET /v1/apps/{slug}/synthetics", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listSyntheticChecks)))
	mux.HandleFunc("POST /v1/apps/{slug}/synthetics", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createSyntheticCheck))))
	mux.HandleFunc("GET /v1/apps/{slug}/synthetics/{id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getSyntheticCheck)))
	mux.HandleFunc("PATCH /v1/apps/{slug}/synthetics/{id}", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateSyntheticCheck)))
	mux.HandleFunc("DELETE /v1/apps/{slug}/synthetics/{id}", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteSyntheticCheck)))
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{deployment}/openapi", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getOpenAPIDoc))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{deployment}/route-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getDeploymentRoutePolicySnapshot))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/deployments/{deployment}/openapi", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.patchOpenAPIDoc))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/deployments/{deployment}/openapi", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.openAPIDocDelete))))
	// PR-A: per-deploy image-layer secret-scan audit surface.
	// Mirrors /scan — same auth chain (authLimited + requireMFA +
	// read scope), same IDOR posture (cross-account → 404), same
	// 404-on-pending drilldown shape.
	mux.HandleFunc("GET /v1/deployments/{id}/secret-scan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getDeploymentSecretScan))))
	mux.HandleFunc("GET /v1/deployments/{id}/logs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.streamDeploymentLogs))))
	// Per-deployment closed-stage summary (issue #985 follow-up).
	// Companion to /logs — same auth chain (authLimited + requireMFA +
	// read scope), same IDOR posture (cross-account → 404). The body
	// is the raw deployments.stage_state jsonb re-emitted verbatim;
	// the closed-6-stage vocabulary is enforced by the migration's
	// CHECK constraint, so the handler does no Go-side decoding.
	mux.HandleFunc("GET /v1/deployments/{id}/stages", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getDeploymentStages))))
	// Issue #976 / ADR-122 / SAFE-RELEASES-C.2 — per-deployment
	// preview URL read seam. Same auth chain as the sibling
	// /stages / /scan / /secret-scan routes (authLimited +
	// requireMFA + read scope). Cross-account probes return 404,
	// never 403; non-preview-active rows return 200 with Alive=
	// false so the dashboard renders the closed-state chip
	// without a second round-trip.
	mux.HandleFunc("GET /v1/deployments/{id}/url", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.getDeploymentURL))))
	// Issue #557 closure / ADR-072 — PATCH the per-deployment floor
	// (MinInstances). Reuses the deploy-write scope (the only mutable
	// field is the floor; image / digest / overrides / sidecars stay
	// immutable post-create).
	mux.HandleFunc("PATCH /v1/deployments/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateDeploymentMinInstances))))
	// Issue #556 PR-A — PATCH the per-deployment traffic-split
	// weight. Dedicated route (not a sibling field on the
	// /v1/deployments/{id} PATCH) because the request shape differs
	// (traffic_percent mandatory) and the plan gate is Pro+ only.
	// Same deploy-write scope; the row mutation is at least as
	// powerful as the min_instances PATCH (Σ rebalance affects
	// sibling live rows in the same app).
	mux.HandleFunc("PATCH /v1/deployments/{id}/traffic", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateDeploymentTraffic))))
	mux.HandleFunc("POST /v1/deployments/{id}/promote", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.promoteDeploymentWithBindings))))
	mux.HandleFunc("POST /v1/deployments/{id}/promote-with-application-ack", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.promoteDeploymentWithApplicationAck))))
	mux.HandleFunc("POST /v1/deployments/{id}/promote-with-prepared-cache", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.promoteDeploymentWithPreparedCache))))
	// Issue #976 / ADR-122 — meterd's single-step canary write seam.
	// The endpoint is idempotent and compare-and-swap guarded; APID
	// derives the next stage from persisted state and the store commits
	// traffic, canary state, rollout completion, and audit atomically.
	mux.HandleFunc("GET /v1/deployments/{id}/canary/profile-gate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProfileCanaryGate))))
	mux.HandleFunc("POST /v1/deployments/{id}/canary/advance", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.advanceCanary)))))
	// ADR-124 deployment queue controls. Four routes; cancel is
	// Free-allowed. Reorder and clear-obsolete use ScopeDeployWrite
	// plus Plan.QueueControlsAllowed.
	// The {slug} form on cancel lets us honour the same loadApp
	// IDOR gate that POST /v1/apps/{slug}/deployments uses; the
	// id-only form on the other three mirrors the existing PATCH
	// /v1/deployments/{id} posture (DeploymentByID → AppByID
	// account check inside the handler).
	mux.HandleFunc("POST /v1/apps/{slug}/deployments/{id}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.handleCancelDeployment))))
	mux.HandleFunc("POST /v1/deployments/{id}/reorder", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.handleReorderDeployment))))
	mux.HandleFunc("DELETE /v1/deployments/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.handleClearDeployment))))
	// clear-obsolete is app-scoped (the actual bulk soft-delete
	// operator), not deployment-scoped. Mounted under
	// /v1/apps/{slug}/deployments/clear-obsolete so the slug
	// gate naturally scopes the call. The router reserves
	// "clear-obsolete" as the literal sub-path segment (not a
	// {id} placeholder) so there is no conflict with the
	// sibling {id}-bearing routes above.
	mux.HandleFunc("POST /v1/apps/{slug}/deployments/clear-obsolete", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.handleClearObsoleteDeployments))))
	// Builds (DEPLOY-PROV-6 / ADR-089, issue #741). Lifecycle
	// surface — returns status, timestamps, failure_class,
	// server-computed duration_seconds for a build id. Companion
	// to the ADR-038 /v1/builds/{id}/provenance (post-mortem
	// export) and /v1/builds/{id}/sbom (post-mortem blob) routes;
	// this one is what CI scripts call to fail-fast on build
	// error without scraping SSE. Same auth (api.ScopesReadSurface)
	// + same IDOR-safe Build → Deployment → App → AccountID check
	// as the sibling routes. The status field is the existing
	// 4-state enum (queued|running|succeeded|failed); see ADR-089
	// §1 for why 'cancelled' is out of scope.
	mux.HandleFunc("GET /v1/builds/{id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getBuild)))
	// Builds list (DEPLOY-PROV-6 follow-up / ADR-091, issue #741
	// close-out). Companion to GET /v1/builds/{id} — same auth +
	// scope chain (intentionally NO requireMFA per ADR-089 §6;
	// GET /v1/deployments does use requireMFA but the builds
	// family deliberately does not — see ADR-089). The IDOR
	// chain for ?app=<slug> is AppBySlug + App.AccountID == acct.ID
	// (cross-account slug → 404 app_not_found). Cursor pagination
	// + status filter mirror GET /v1/deployments.
	mux.HandleFunc("GET /v1/builds", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listBuilds)))
	// Builds (ADR-038). The provenance route is the only /v1/builds
	// surface today; deployments.id remains the parent resource.
	// Build:read scope (api.ScopesReadSurface) gates the read.
	mux.HandleFunc("GET /v1/deployments/{id}/runtime", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getDeploymentRuntime)))
	mux.HandleFunc("GET /v1/deployments/{id}/runtime/upgrade-preview", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.previewRuntimeUpgrade)))
	mux.HandleFunc("GET /v1/builds/{id}/provenance", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getBuildProvenance)))
	// PR-D / issue #791: GET /v1/cron-fire-now-requests/{request_id} is
	// the customer-visible read surface for the row that
	// POST /v1/crons/{id}/run inserts. IDOR-safe byte-identical-404:
	// bad UUID, no row, cross-account row all return the same
	// not_found Problem body — no existence oracle. Same auth +
	// deploy:write reads it too: it may POST the run, and `gregale cron run
	// --wait` follows the run through this row (crons audit 2026-11-03).
	// requireMFA matches the rest of the cron family.
	mux.HandleFunc("GET /v1/cron-fire-now-requests/{request_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployTargetReadSurface...)(s.getFireCronRequest))))
	// Builds (issue #299 / ADR-038 Phase 3). The /sbom route is the
	// ADR-038 Phase-3 companion to /provenance — same auth, same
	// scoping, same IDOR-safe Build → Deployment → App → AccountID
	// check; the handler streams the CycloneDX JSON file from
	// FAAS_STORAGE_ROOT/<sbom_storage_key> rather than rendering it
	// through writeJSON. Returns build_sbom_unavailable (503) when
	// the imaged syft populator hasn't run for this build.
	mux.HandleFunc("GET /v1/builds/{id}/sbom", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getBuildSbom)))
	mux.HandleFunc("GET /v1/apps/{slug}/rollbacks/preflight", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.preflightCheckedRollback)))
	mux.HandleFunc("GET /v1/apps/{slug}/rollbacks/targets", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.appRollbackTargets)))
	mux.HandleFunc("POST /v1/apps/{slug}/rollbacks/protect", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.protectAppRollback))))
	mux.HandleFunc("GET /v1/apps/{slug}/rollbacks/{operation}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getCheckedRollback)))
	mux.HandleFunc("POST /v1/apps/{slug}/rollbacks/{operation}/verify", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.verifyRegressionRollback))))
	mux.HandleFunc("POST /v1/apps/{slug}/rollbacks/{operation}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.cancelCheckedRollback))))
	mux.HandleFunc("POST /v1/apps/{slug}/rollbacks/{operation}/recheck", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.recheckRollbackHealth))))
	mux.HandleFunc("GET /v1/apps/{slug}/rollbacks/{operation}/undo/preview", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.appRollbackUndo)))
	mux.HandleFunc("POST /v1/apps/{slug}/rollbacks/{operation}/undo", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appRollbackUndo))))
	mux.HandleFunc("PUT /v1/apps/{slug}/regression-incidents/{id}/repair", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.registerRegressionIncidentRepair))))
	mux.HandleFunc("POST /v1/apps/{slug}/rollback", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.rollbackApp)))))
	// ADR-20261023181931: rollbacks that restore the database.
	mux.HandleFunc("GET /v1/apps/{slug}/database-switches/restore-preview", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.previewRestoreDatabaseSwitch)))
	mux.HandleFunc("GET /v1/apps/{slug}/database-switches/rollback-preview", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.previewRollbackDatabaseRestore)))
	mux.HandleFunc("GET /v1/apps/{slug}/database-switches", s.authLimited(s.requireScope(api.ScopesReadSurface...)(func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		s.listDatabaseSwitches(w, r, acct, false)
	})))
	mux.HandleFunc("GET /v1/apps/{slug}/database-switches/migration", s.authLimited(s.requireScope(api.ScopesReadSurface...)(func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		s.listDatabaseSwitches(w, r, acct, true)
	})))
	mux.HandleFunc("GET /v1/apps/{slug}/database-switches/{id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		s.getDatabaseSwitch(w, r, acct, false)
	})))
	mux.HandleFunc("GET /v1/apps/{slug}/database-switches/migration/{id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		s.getDatabaseSwitch(w, r, acct, true)
	})))
	// Amendment 3: a restore that switches the app and keeps its code.
	mux.HandleFunc("POST /v1/apps/{slug}/database-switches", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createDatabaseSwitch)))))
	mux.HandleFunc("POST /v1/apps/{slug}/database-switches/{id}/restore/verification", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.verifyPostgresRestoreSwitch))))
	mux.HandleFunc("GET /v1/apps/{slug}/database-switches/{id}/restore/verification", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getPostgresRestoreSwitchStatus)))
	mux.HandleFunc("POST /v1/apps/{slug}/database-switches/migration", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.activateManagedPostgresMigration))))
	mux.HandleFunc("POST /v1/apps/{slug}/database-switches/{id}/verify", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.verifyDatabaseSwitch)))))
	mux.HandleFunc("POST /v1/apps/{slug}/database-switches/{id}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		s.cancelDatabaseSwitch(w, r, acct, false)
	}))))
	mux.HandleFunc("POST /v1/apps/{slug}/database-switches/migration/{id}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		s.cancelDatabaseSwitch(w, r, acct, true)
	}))))
	// SAFE-RELEASES-R (issue #976 / ADR-122): the operator
	// manual-rollout-recovery escape hatch. The CLI subcommand
	// `gregale rollouts recover <slug>` is the canonical caller;
	// the route is here for scripting + the rare on-call
	// operator who hits the apid directly. State-machine
	// guards (advance/promote/abort) live in
	// store.RecoverRollout and the closed-set error mapping
	// lives in cmd/apid/handlers_rollouts.go.
	mux.HandleFunc("POST /v1/apps/{slug}/rollouts/recover", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.recoverRollout)))))
	mux.HandleFunc("POST /v1/apps/{slug}/park", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.parkApp))))
	mux.HandleFunc("POST /v1/apps/{slug}/park/conditional", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.parkAppIfDeployment))))
	mux.HandleFunc("POST /v1/apps/{slug}/wake", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.wakeApp))))
	// Scheduled/predicted demand-window capacity restore. The intent is
	// durable, so schedd can claim it after a restart and the API never has to
	// hold a long-lived timer or VM handle.
	mux.HandleFunc("POST /v1/apps/{slug}/prewarm", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createPrewarm)))))
	mux.HandleFunc("GET /v1/apps/{slug}/prewarms", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listPrewarms))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/prewarms/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.cancelPrewarm))))
	mux.HandleFunc("POST /v1/apps/{slug}/restart", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.restartApp)))))
	mux.HandleFunc("GET /v1/apps/{slug}/runtime-config-restarts/{wake_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getRuntimeConfigRestartStatus))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/cache", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.purgeAppCache))))
	mux.HandleFunc("POST /v1/apps/{slug}/rename", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.renameApp)))))

	// Instances (read-only here; schedd is the writer).
	mux.HandleFunc("GET /v1/apps/{slug}/instances", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listInstances))))
	// MCP hosting verification can read the fixed health route or execute an
	// allowlisted, read-only protocol request on one exact running replica.
	// Both handlers validate ownership before asking gatewayd to forward.
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{deployment}/instances/{instance}/mcp-health", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getMCPInstanceHealth))))
	mux.HandleFunc("POST /v1/apps/{slug}/deployments/{deployment}/instances/{instance}/mcp-probe", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.postMCPInstanceProtocolProbe))))
	// Account-scoped instances (issue #393). Cursor: ?before=
	// (instances.id UUIDv7). Default limit 25, max 100 (strict 400
	// on bad input via api.ParseLimit). Additive to the per-app
	// endpoint — dashboards opt in. Per-account rate limit
	// (ADR-040) fires at the gatewayd-internal edge; this route charges 1
	// token via authLimited just like every other /v1/* call.
	mux.HandleFunc("GET /v1/instances", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listInstancesForAccount))))

	// Custom domains.
	mux.HandleFunc("GET /v1/domains", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listDomains))))
	mux.HandleFunc("POST /v1/domains/plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.planDomains))))
	mux.Handle("POST /v1/domains/apply", s.domainCreateLimited(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.applyDomains)))))
	mux.Handle("POST /v1/domains", s.domainCreateLimited(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createDomain))))))
	mux.HandleFunc("DELETE /v1/domains/{domain}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteDomain))))
	// Issue #961 / Mega-A PR-3: per-domain verify + show surfaces for
	// `gregale domains verify | show`. GET /v1/domains/{domain} returns
	// the row + cert (NotAfter, SANs); POST /v1/domains/{domain}/verify
	// re-runs the DNS + cert walk and returns the result. Both mirror
	// the existing custom-domains auth gates (write for verify, read for
	// show).
	mux.HandleFunc("POST /v1/domains/{domain}/verify", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.verifyDomain)))))
	mux.HandleFunc("POST /v1/domains/{domain}/default", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.setDefaultDomain)))))
	mux.HandleFunc("POST /v1/domains/{domain}/retry", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.retryDomainVerification)))))
	mux.HandleFunc("GET /v1/domains/{domain}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getDomain))))
	mux.HandleFunc("GET /v1/domains/{domain}/status", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getDomainStatus))))
	// ADR-120: per-domain doctor surface for `gregale domains doctor`.
	// Read-only; returns the latest observation row from
	// domain_doctor_observations plus a synchronous re-probe if
	// the row is older than FAAS_DOMAIN_DOCTOR_TTL_SECONDS. The
	// route stays registered when FAAS_DOMAIN_DOCTOR_ENABLED is
	// unset; the handler returns 503 CodeDoctorDisabled in that
	// case so the CLI can render a clear "doctor is dark-launched"
	// message rather than a generic 404 (matches the pre-#911
	// pattern in api/flags.go).
	mux.HandleFunc("GET /v1/domains/{domain}/doctor", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getDomainDoctor))))
	// ADR-520 amendment 2: a wildcard domain's optional host allowlist.
	mux.HandleFunc("GET /v1/domains/{domain}/hosts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getDomainHosts))))
	mux.HandleFunc("PUT /v1/domains/{domain}/hosts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.setDomainHosts)))))
	mux.HandleFunc("DELETE /v1/domains/{domain}/hosts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.clearDomainHosts))))

	// Crons.
	mux.HandleFunc("GET /v1/crons", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployTargetReadSurface...)(s.listCrons))))
	mux.HandleFunc("POST /v1/crons", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createCron)))))
	mux.HandleFunc("PATCH /v1/crons/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateCron))))
	mux.HandleFunc("PATCH /v1/crons/{id}/labels", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateCronLabels))))
	mux.HandleFunc("DELETE /v1/crons/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteCron))))
	// Single-cron read (issue #791 PR-E / ADR-090 closure). Backs
	// `gregale crons info <id>` and any dashboard drill-down. Read
	// surface plus requireMFA — keeps the crons family consistent:
	// listCrons, listCronRuns, fireCronNow, createCron, updateCron,
	// deleteCron all use requireMFA, so getCron is the lone exception
	// if we skip it. code-review finding A4.
	mux.HandleFunc("GET /v1/crons/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getCron))))
	mux.HandleFunc("GET /v1/crons/{id}/status", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getCronStatus))))
	// Per-cron execution history (issue #791). Read surface, so
	// ScopesReadSurface and no idempotency wrapper.
	mux.HandleFunc("GET /v1/crons/{id}/runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listCronRuns))))
	mux.HandleFunc("GET /v1/crons/{id}/occurrences", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listCronScheduleOccurrences))))
	// On-demand output and attempt details for one command-cron run.
	mux.HandleFunc("GET /v1/crons/{id}/runs/{run_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getCronCommandRun))))
	// Cancel one command-cron run. Deploy-write scope, optional idempotency
	// replay, and the same account/MFA guards as the other cron mutations.
	mux.HandleFunc("POST /v1/crons/{id}/runs/{run_id}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.cancelCronCommandRun)))))
	// Manual fire-now (issue #791 PR-C / ADR-090). Deploy-write scope
	// (no new cron:write constant per ADR-090 §Sub-decisions 1).
	// idempotent is INNERMOST so the replay lookup happens AFTER
	// auth/scope — a duplicate (account, Idempotency-Key) request
	// returns the stored 202 without inserting a second row.
	mux.HandleFunc("POST /v1/crons/{id}/run", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.fireCronNow)))))

	// Triggers (issue #757 / ADR-0NN; commit #6). Same authLimited +
	// requireMFA + requireScope shape as the cron family. POST routes
	// are idempotent-wrapped so retries are safe (the createTrigger
	// handler is the only state-mutating POST that needs the wrap;
	// pause/resume/records/{rid}/{retry,drop} are operator verbs and
	// run without idempotency — they are tuned for human action, not
	// at-least-once delivery).
	mux.HandleFunc("GET /v1/triggers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listTriggers))))
	mux.HandleFunc("POST /v1/triggers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createTrigger)))))
	mux.HandleFunc("GET /v1/triggers/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getTrigger))))

	// Jobs (issue #1184 Workstream A / ADR-099). Same
	// authLimited + requireMFA + requireScope shape as the
	// cron family. POST routes (createJob + createJobRun) are
	// idempotent-wrapped so retries are safe; PATCH/DELETE
	// are NOT — they're tuned for human action, not at-least-
	// once delivery. Cancel is also NOT idempotent-wrapped: a
	// second cancel after the first is a 200 (the run is
	// already cancelled) but a duplicate Idempotency-Key
	// would skip the second run-cancel audit emit.
	//
	// Plan-tier gate (Free → 402 CodeJobsNotAllowed) lives in
	// createJob / updateJob / deleteJob / createJobRun /
	// cancelJobRun — see handlers_jobs.go::buildJob. The
	// read endpoints (listJobs / getJob / listJobRuns /
	// getJobRun / listJobRunTasks / getJobTaskLogs) return
	// empty lists on Free (read gate is not in the plan).
	mux.HandleFunc("GET /v1/jobs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listJobs))))
	mux.HandleFunc("POST /v1/jobs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createJob)))))
	mux.HandleFunc("POST /v1/image-runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createImageRun)))))
	// ADR-20261027090010 agents: the agents capability owns these routes, so
	// the capability gate hides them like unregistered routes from every
	// account it is off for.
	// ADR-20261027090013: sandbox session intents. Reading a session mints
	// its data-plane token, so it needs the write scope; the list carries no
	// tokens.
	mux.HandleFunc("POST /v1/sandboxes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.sandboxRoute((*sandboxes.Handler).Create)))))))
	mux.HandleFunc("GET /v1/sandboxes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).List)))))
	mux.HandleFunc("GET /v1/sandboxes/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).Get)))))
	// ADR-20261214155209 §1: measured usage and its unbilled estimate.
	mux.HandleFunc("GET /v1/sandboxes/{id}/usage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).Usage)))))
	mux.HandleFunc("PATCH /v1/sandboxes/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).Update)))))
	mux.HandleFunc("DELETE /v1/sandboxes/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).Close)))))
	mux.HandleFunc("POST /v1/sandboxes/{id}/checkout", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(s.idempotent(s.sandboxRoute((*sandboxes.Handler).Checkout)))))))
	// A job's idempotency key is recorded together with sandbox admission.
	mux.HandleFunc("PUT /v1/sandbox-job-secrets/{project}/{environment}/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).PutJobSecret))))))
	mux.HandleFunc("DELETE /v1/sandbox-job-secrets/{project}/{environment}/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).RevokeJobSecret))))))
	mux.HandleFunc("GET /v1/sandbox-job-definitions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).ListJobDefinitions))))))
	mux.HandleFunc("GET /v1/sandbox-job-definitions/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).GetJobDefinition))))))
	mux.HandleFunc("GET /v1/sandbox-job-definitions/{name}/history", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).JobDefinitionHistory))))))
	mux.HandleFunc("GET /v1/sandbox-job-definitions/{name}/reliability", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).JobReliability))))))
	mux.HandleFunc("GET /v1/sandbox-job-definitions/{name}/compare", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).CompareJobRevisions))))))
	mux.HandleFunc("POST /v1/sandbox-job-definitions/{name}/evaluate-gate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).EvaluateJobDefinitionGate))))))
	mux.HandleFunc("POST /v1/sandbox-job-definitions/{name}/simulate-test-gate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).SimulateJobTestGate))))))
	mux.HandleFunc("POST /v1/sandbox-job-definitions/{name}/simulate-retries", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).SimulateJobRetries))))))
	mux.HandleFunc("POST /v1/sandbox-job-definitions/{name}/simulate-timeouts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).SimulateJobTimeouts))))))
	mux.HandleFunc("PUT /v1/sandbox-job-definitions/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).PutJobDefinition))))))
	mux.HandleFunc("DELETE /v1/sandbox-job-definitions/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).DeleteJobDefinition))))))
	mux.HandleFunc("PUT /v1/sandbox-job-definitions/{name}/draft", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).PutJobDefinitionDraft))))))
	mux.HandleFunc("GET /v1/sandbox-job-definitions/{name}/protection", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).JobDefinitionProtection))))))
	mux.HandleFunc("PUT /v1/sandbox-job-definitions/{name}/protection", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireSameOrigin(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).JobDefinitionProtection)))))))
	mux.HandleFunc("DELETE /v1/sandbox-job-definitions/{name}/protection", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireSameOrigin(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).JobDefinitionProtection)))))))
	mux.HandleFunc("GET /v1/sandbox-job-definitions/{name}/trigger", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).JobTrigger))))))
	mux.HandleFunc("PUT /v1/sandbox-job-definitions/{name}/trigger", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).JobTrigger))))))
	mux.HandleFunc("DELETE /v1/sandbox-job-definitions/{name}/trigger", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).JobTrigger))))))
	mux.HandleFunc("POST /v1/sandbox-job-definitions/{name}/preview-promotion", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).PreviewJobDefinitionPromotion))))))
	mux.HandleFunc("POST /v1/sandbox-job-definitions/{name}/promote", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).PromoteJobDefinition))))))
	mux.HandleFunc("POST /v1/sandbox-job-definitions/{name}/rollback", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).RollbackJobDefinition))))))
	mux.HandleFunc("POST /v1/sandbox-job-definitions/{name}/check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(sandboxJobAdmissionDeadline(s.sandboxRoute((*sandboxes.Handler).CheckJobDefinition)))))))
	mux.HandleFunc("POST /v1/sandbox-job-definitions/{name}/run", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(sandboxJobAdmissionDeadline(s.sandboxRoute((*sandboxes.Handler).RunJobDefinition)))))))
	mux.HandleFunc("POST /v1/sandbox-pipelines/check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(sandboxJobAdmissionDeadline(s.sandboxRoute((*sandboxes.Handler).CheckPipeline)))))))
	mux.HandleFunc("POST /v1/sandbox-jobs/check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(sandboxJobAdmissionDeadline(s.sandboxRoute((*sandboxes.Handler).CheckJob)))))))
	mux.HandleFunc("POST /v1/sandbox-jobs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(requireSandboxCheckoutGrant(sandboxJobAdmissionDeadline(s.sandboxRoute((*sandboxes.Handler).CreateJob))))))))
	mux.HandleFunc("POST /v1/sandbox-jobs/replay-local-source", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).ReplayJobLocalSource))))))
	mux.HandleFunc("GET /v1/sandbox-jobs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).ListJobs))))))
	mux.HandleFunc("POST /v1/sandbox-jobs/{id}/rerun", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(sandboxJobAdmissionDeadline(s.sandboxRoute((*sandboxes.Handler).RerunJob)))))))
	mux.HandleFunc("POST /v1/sandbox-jobs/{id}/workspace-source", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).CaptureJobWorkspace))))))
	mux.HandleFunc("POST /v1/sandbox-jobs/{id}/rerun-workspace", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(sandboxJobAdmissionDeadline(s.sandboxRoute((*sandboxes.Handler).SubmitWorkspaceRerun)))))))
	mux.HandleFunc("POST /v1/sandbox-jobs/{id}/debug", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(sandboxJobAdmissionDeadline(s.idempotent(s.sandboxRoute((*sandboxes.Handler).DebugJob))))))))
	mux.HandleFunc("GET /v1/sandbox-jobs/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).GetJob))))))
	mux.HandleFunc("GET /v1/sandbox-jobs/{id}/patch", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).ReadJobPatch))))))
	mux.HandleFunc("GET /v1/sandbox-pipelines/{id}/insights", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).PipelineInsights))))))
	mux.HandleFunc("GET /v1/sandbox-pipelines/{id}/compare", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).ComparePipelines))))))
	mux.HandleFunc("POST /v1/sandbox-pipelines/{id}/simulate-gate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).SimulatePipelineGate))))))
	mux.HandleFunc("GET /v1/sandbox-pipelines/apps/{id}/daily-usage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).PipelineDailyUsage))))))
	mux.HandleFunc("PUT /v1/sandbox-pipelines/apps/{id}/daily-usage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).PipelineDailyUsage))))))
	mux.HandleFunc("DELETE /v1/sandbox-pipelines/apps/{id}/daily-usage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).PipelineDailyUsage))))))
	mux.HandleFunc("GET /v1/sandbox-jobs/{id}/insights", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).JobInsights))))))
	mux.HandleFunc("GET /v1/sandbox-jobs/{id}/logs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).JobLogs))))))
	mux.HandleFunc("POST /v1/sandbox-jobs/{id}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).CancelJob))))))
	// ADR-20261122132055: a persistent session's pause and resume.
	mux.HandleFunc("POST /v1/sandboxes/{id}/pause", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).Pause)))))
	mux.HandleFunc("POST /v1/sandboxes/{id}/resume", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).Resume)))))
	// ADR-20261027090013 §12 amendment 2026-12-17: the beta SDK package files.
	mux.HandleFunc("GET /v1/sandbox-sdk", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).SDK)))))
	mux.HandleFunc("GET /v1/sandbox-sdk/{file}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).SDKFile)))))
	mux.HandleFunc("GET /v1/sandbox-usage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).UsageReport)))))
	mux.HandleFunc("GET /v1/sandbox-storage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).Storage)))))
	mux.HandleFunc("GET /v1/sandbox-storage/insights", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).StorageInsights))))))
	mux.HandleFunc("POST /v1/sandbox-storage/cleanup-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).StorageInsights))))))
	mux.HandleFunc("PUT /v1/sandbox-storage/cache-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).CachePolicy))))))
	mux.HandleFunc("DELETE /v1/sandbox-storage/cache-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).CachePolicy))))))
	mux.HandleFunc("POST /v1/sandboxes:batch_create", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.sandboxRoute((*sandboxes.Handler).BatchCreate)))))))
	mux.HandleFunc("POST /v1/sandboxes/{id}/fork", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.sandboxRoute((*sandboxes.Handler).Fork))))))
	// Checkpoints (ADR-20261209094558 §1), dark behind FAAS_SANDBOX_CHECKPOINTS.
	mux.HandleFunc("POST /v1/sandboxes/{id}/checkpoints", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.sandboxRoute((*sandboxes.Handler).CreateCheckpoint)))))))
	mux.HandleFunc("GET /v1/sandbox-checkpoints", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListCheckpoints)))))
	mux.HandleFunc("GET /v1/sandbox-checkpoints/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetCheckpoint)))))
	mux.HandleFunc("DELETE /v1/sandbox-checkpoints/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).DeleteCheckpoint)))))
	mux.HandleFunc("POST /v1/sandbox-checkpoints/{id}/start", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.idempotent(s.sandboxRoute((*sandboxes.Handler).StartCheckpoint))))))
	// Sandbox tools (ADR-20261218142233), dark behind FAAS_SANDBOX_TOOLS.
	mux.HandleFunc("POST /v1/sandbox-tools", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.sandboxRoute((*sandboxes.Handler).PublishTool)))))))
	mux.HandleFunc("GET /v1/sandbox-tools", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListTools)))))
	mux.HandleFunc("GET /v1/sandbox-tools/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetTool)))))
	mux.HandleFunc("GET /v1/sandbox-tools/{name}/versions/{n}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetToolVersion)))))
	mux.HandleFunc("DELETE /v1/sandbox-tools/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).DeleteTool)))))
	mux.HandleFunc("DELETE /v1/sandbox-tools/{name}/versions/{n}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).DeleteToolVersion)))))
	mux.HandleFunc("POST /v1/sandbox-tools/{name}/calls", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.sandboxRoute((*sandboxes.Handler).CallTool))))))
	mux.HandleFunc("GET /v1/sandbox-tools/{name}/calls", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListToolCalls)))))
	mux.HandleFunc("GET /v1/sandbox-tools/{name}/calls/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetToolCall)))))
	mux.HandleFunc("GET /v1/sandbox-tool-statements", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListToolStatements)))))
	mux.HandleFunc("POST /v1/sandbox-tool-statements/finalize", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.sandboxRoute((*sandboxes.Handler).FinalizeToolStatements))))))
	mux.HandleFunc("GET /v1/sandbox-tool-statements/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetToolStatement)))))
	mux.HandleFunc("POST /v1/sandbox-tool-statements/{id}/invoice", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.sandboxRoute((*sandboxes.Handler).InvoiceToolStatement))))))
	mux.HandleFunc("PUT /v1/sandbox-tools/{name}/price", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.sandboxRoute((*sandboxes.Handler).SetToolPrice))))))
	mux.HandleFunc("PUT /v1/sandbox-tools/{name}/spend-cap", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.sandboxRoute((*sandboxes.Handler).PutToolSpendCap))))))
	mux.HandleFunc("DELETE /v1/sandbox-tools/{name}/spend-cap", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.sandboxRoute((*sandboxes.Handler).DeleteToolSpendCap))))))
	mux.HandleFunc("GET /v1/sandbox-tool-statements/billing-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetToolBillingPolicy)))))
	mux.HandleFunc("PUT /v1/sandbox-tool-statements/billing-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.sandboxRoute((*sandboxes.Handler).PutToolBillingPolicy))))))
	mux.HandleFunc("DELETE /v1/sandbox-tool-statements/billing-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.sandboxRoute((*sandboxes.Handler).DeleteToolBillingPolicy))))))
	mux.HandleFunc("POST /v1/sandbox-tools/{name}/grants", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.sandboxRoute((*sandboxes.Handler).GrantTool))))))
	mux.HandleFunc("GET /v1/sandbox-tools/{name}/grants", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListToolGrants)))))
	mux.HandleFunc("DELETE /v1/sandbox-tools/{name}/grants/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).RevokeToolGrant)))))
	mux.HandleFunc("GET /v1/sandbox-tools-granted", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListGrantedTools)))))
	mux.HandleFunc("POST /v1/sandbox-volumes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.sandboxRoute((*sandboxes.Handler).CreateVolume)))))))
	mux.HandleFunc("GET /v1/sandbox-volumes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListVolumes)))))
	mux.HandleFunc("GET /v1/sandbox-volumes/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetVolume)))))
	mux.HandleFunc("GET /v1/sandbox-volumes/{id}/versions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListVolumeVersions)))))
	mux.HandleFunc("POST /v1/sandbox-volumes/{id}/versions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).RequestVolumeVersion)))))
	mux.HandleFunc("POST /v1/sandbox-volumes/{id}/rollback", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).RollbackVolume)))))
	mux.HandleFunc("GET /v1/sandbox-volumes/{id}/files:list", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListVolumeFiles)))))
	mux.HandleFunc("GET /v1/sandbox-volumes/{id}/files", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).DownloadVolumeFile)))))
	mux.HandleFunc("PUT /v1/sandbox-volumes/{id}/files", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.sandboxRoute((*sandboxes.Handler).UploadVolumeFile))))))
	mux.HandleFunc("DELETE /v1/sandbox-volumes/{id}/files", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).DeleteVolumeFile)))))
	mux.HandleFunc("POST /v1/sandbox-volumes/{id}/files:move", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.sandboxRoute((*sandboxes.Handler).MoveVolumeFile))))))
	mux.HandleFunc("POST /v1/sandbox-volumes/{id}/files:mkdir", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.sandboxRoute((*sandboxes.Handler).MakeVolumeDirectory))))))
	mux.HandleFunc("GET /v1/sandbox-volumes/{id}/files:diff", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).DiffVolume)))))
	mux.HandleFunc("GET /v1/sandbox-volumes/{id}/uploads/{upload_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetVolumeUpload)))))
	mux.HandleFunc("PATCH /v1/sandbox-volumes/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).GrowVolume)))))
	mux.HandleFunc("DELETE /v1/sandbox-volumes/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).DeleteVolume)))))
	mux.HandleFunc("GET /v1/sandboxes/{id}/task", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).Task)))))
	// ADR-20261128180713 §3: the browser actions API.
	mux.HandleFunc("POST /v1/sandboxes/{id}/actions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).CreateAction)))))
	mux.HandleFunc("GET /v1/browser-profiles", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListBrowserProfiles)))))
	mux.HandleFunc("DELETE /v1/browser-profiles/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).DeleteBrowserProfile)))))
	// ADR-20261203195815 §3: an organization's browser profiles.
	mux.HandleFunc("GET /v1/orgs/{organization}/browser-profiles", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListOrgBrowserProfiles)))))
	mux.HandleFunc("POST /v1/orgs/{organization}/browser-profiles", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.idempotent(s.sandboxRoute((*sandboxes.Handler).CreateOrgBrowserProfile))))))
	mux.HandleFunc("DELETE /v1/orgs/{organization}/browser-profiles/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).DeleteOrgBrowserProfile)))))
	mux.HandleFunc("GET /v1/desktop-profiles", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListDesktopProfiles)))))
	mux.HandleFunc("DELETE /v1/desktop-profiles/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).DeleteDesktopProfile)))))
	// ADR-20261201081510 §5: browser session recordings.
	mux.HandleFunc("GET /v1/browser-recordings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListRecordings)))))
	mux.HandleFunc("GET /v1/sandboxes/{id}/recording", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetRecording)))))
	mux.HandleFunc("GET /v1/sandboxes/{id}/recording/timeline", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).RecordingTimeline)))))
	mux.HandleFunc("GET /v1/sandboxes/{id}/recording/segments/{n}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).RecordingSegment)))))
	mux.HandleFunc("GET /v1/sandboxes/{id}/recording/player", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).RecordingPlayer)))))
	mux.HandleFunc("DELETE /v1/sandboxes/{id}/recording", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).DeleteRecording)))))
	mux.HandleFunc("POST /v1/sandboxes/{id}/live", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).OpenLive)))))
	mux.HandleFunc("POST /v1/sandboxes/{id}/runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).CreateRun)))))
	// ADR-20261215080439 amendment 7: a desktop run that opens and closes its own session.
	mux.HandleFunc("POST /v1/desktop-runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.sandboxRoute((*sandboxes.Handler).CreateDesktopRun)))))))
	// ADR-20261223230500 §6: a browser run that opens and closes its own session.
	mux.HandleFunc("POST /v1/browser-runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.sandboxRoute((*sandboxes.Handler).CreateBrowserRun)))))))
	// ADR-20261226090000: browser runs saved to repeat.
	mux.HandleFunc("POST /v1/browser-recipes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.idempotent(s.sandboxRoute((*sandboxes.Handler).SaveBrowserRecipe))))))
	mux.HandleFunc("GET /v1/browser-recipes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListBrowserRecipes)))))
	mux.HandleFunc("GET /v1/browser-recipes/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetBrowserRecipe)))))
	mux.HandleFunc("DELETE /v1/browser-recipes/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).DeleteBrowserRecipe)))))
	// ADR-20261226110000: browser runs from a list of inputs or by cron.
	mux.HandleFunc("POST /v1/browser-run-batches", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.sandboxRoute(sandboxes.BrowserRunKind.CreateBatch)))))))
	mux.HandleFunc("GET /v1/browser-run-batches", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute(sandboxes.BrowserRunKind.ListBatches)))))
	mux.HandleFunc("GET /v1/browser-run-batches/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute(sandboxes.BrowserRunKind.GetBatch)))))
	mux.HandleFunc("POST /v1/browser-run-batches/{id}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute(sandboxes.BrowserRunKind.CancelBatch)))))
	mux.HandleFunc("PUT /v1/browser-run-schedules/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.sandboxRoute(sandboxes.BrowserRunKind.PutSchedule))))))
	mux.HandleFunc("GET /v1/browser-run-schedules", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute(sandboxes.BrowserRunKind.ListSchedules)))))
	mux.HandleFunc("GET /v1/browser-run-schedules/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute(sandboxes.BrowserRunKind.GetSchedule)))))
	mux.HandleFunc("DELETE /v1/browser-run-schedules/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute(sandboxes.BrowserRunKind.DeleteSchedule)))))
	// ADR-20261215080439 amendment 10: desktop runs likewise.
	mux.HandleFunc("POST /v1/desktop-run-batches", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.sandboxRoute(sandboxes.DesktopRunKind.CreateBatch)))))))
	mux.HandleFunc("GET /v1/desktop-run-batches", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute(sandboxes.DesktopRunKind.ListBatches)))))
	mux.HandleFunc("GET /v1/desktop-run-batches/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute(sandboxes.DesktopRunKind.GetBatch)))))
	mux.HandleFunc("POST /v1/desktop-run-batches/{id}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute(sandboxes.DesktopRunKind.CancelBatch)))))
	mux.HandleFunc("PUT /v1/desktop-run-schedules/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.sandboxRoute(sandboxes.DesktopRunKind.PutSchedule))))))
	mux.HandleFunc("GET /v1/desktop-run-schedules", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute(sandboxes.DesktopRunKind.ListSchedules)))))
	mux.HandleFunc("GET /v1/desktop-run-schedules/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute(sandboxes.DesktopRunKind.GetSchedule)))))
	mux.HandleFunc("DELETE /v1/desktop-run-schedules/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute(sandboxes.DesktopRunKind.DeleteSchedule)))))
	mux.HandleFunc("GET /v1/sandboxes/{id}/runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListRuns)))))
	mux.HandleFunc("GET /v1/sandboxes/{id}/runs/{run_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetRun)))))
	mux.HandleFunc("GET /v1/sandboxes/{id}/runs/{run_id}/files/{name...}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetRunFile)))))
	mux.HandleFunc("POST /v1/sandboxes/{id}/runs/{run_id}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).CancelRun)))))
	mux.HandleFunc("GET /v1/sandboxes/{id}/actions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListActions)))))
	mux.HandleFunc("GET /v1/sandboxes/{id}/actions/{seq}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ActionResult)))))
	mux.HandleFunc("GET /v1/sandboxes/{id}/actions/{seq}/screenshot", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ActionScreenshot)))))
	mux.HandleFunc("GET /v1/sandboxes/{id}/actions/{seq}/pdf", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ActionPDF)))))
	mux.HandleFunc("GET /v1/sandboxes/{id}/egress", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).GetEgress)))))
	// ADR-20261228185458: what the session connected to and what it was refused.
	mux.HandleFunc("GET /v1/sandboxes/{id}/egress/suggestion", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetEgressSuggestion)))))
	mux.HandleFunc("GET /v1/sandboxes/{id}/traffic", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetTraffic)))))
	mux.HandleFunc("GET /v1/sandboxes/{id}/traffic/refusals", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetTrafficRefusals)))))
	mux.HandleFunc("PATCH /v1/sandboxes/{id}/network", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).UpdateNetwork)))))
	// ADR-20261214102716 §3: a browser session's request rules.
	mux.HandleFunc("GET /v1/sandboxes/{id}/browser/request-rules", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetRequestRules)))))
	mux.HandleFunc("PUT /v1/sandboxes/{id}/browser/request-rules", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).PutRequestRules)))))
	mux.HandleFunc("GET /v1/sandbox-egress-proxies", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListEgressProxies)))))
	mux.HandleFunc("POST /v1/sandbox-egress-proxies", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.idempotent(s.sandboxRoute((*sandboxes.Handler).CreateEgressProxy))))))
	mux.HandleFunc("DELETE /v1/sandbox-egress-proxies/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).DeleteEgressProxy)))))
	// ADR-20261226073706 §1: connectors to the account's own network. The last
	// two take a connector's token and a gateway's ticket, which bridged checks,
	// not an API key.
	mux.HandleFunc("GET /v1/sandbox-connectors", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListConnectors)))))
	mux.HandleFunc("POST /v1/sandbox-connectors", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.requireVerifiedEmail(s.sandboxRoute((*sandboxes.Handler).CreateConnector))))))
	mux.HandleFunc("DELETE /v1/sandbox-connectors/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).DeleteConnector)))))
	mux.HandleFunc("GET /v1/sandbox-connectors/connect", s.proxySandboxConnector)
	mux.HandleFunc("GET /v1/sandbox-connectors/dial", s.proxySandboxConnector)
	// ADR-20261226103000: OpenTelemetry destinations.
	mux.HandleFunc("GET /v1/sandbox-telemetry", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListTelemetry)))))
	mux.HandleFunc("POST /v1/sandbox-telemetry", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.idempotent(s.sandboxRoute((*sandboxes.Handler).CreateTelemetry))))))
	mux.HandleFunc("PATCH /v1/sandbox-telemetry/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).UpdateTelemetry)))))
	mux.HandleFunc("DELETE /v1/sandbox-telemetry/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).DeleteTelemetry)))))
	mux.HandleFunc("GET /v1/sandbox-browser-challenge-channels", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetChallengeChannels)))))
	mux.HandleFunc("PUT /v1/sandbox-browser-challenge-channels", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.idempotent(s.sandboxRoute((*sandboxes.Handler).PutChallengeChannels))))))
	mux.HandleFunc("GET /v1/sandbox-egress-addresses", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetEgressAddresses)))))
	mux.HandleFunc("GET /v1/sandbox-egress-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetEgressPolicy)))))
	mux.HandleFunc("PUT /v1/sandbox-egress-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.idempotent(s.sandboxRoute((*sandboxes.Handler).PutEgressPolicy))))))
	// ADR-20261230143000: named network policies for web sessions.
	mux.HandleFunc("GET /v1/sandbox-network-policies", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListNetworkPolicies)))))
	mux.HandleFunc("GET /v1/sandbox-network-policies/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetNetworkPolicy)))))
	mux.HandleFunc("PUT /v1/sandbox-network-policies/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.idempotent(s.sandboxRoute((*sandboxes.Handler).PutNetworkPolicy))))))
	mux.HandleFunc("DELETE /v1/sandbox-network-policies/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).DeleteNetworkPolicy)))))
	// ADR-20261224140700 §2: the account's IP allowlist of sandbox ports.
	mux.HandleFunc("GET /v1/sandbox-preview-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetPreviewPolicy)))))
	mux.HandleFunc("PUT /v1/sandbox-preview-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.idempotent(s.sandboxRoute((*sandboxes.Handler).PutPreviewPolicy))))))
	// ADR-20261225220552: the account's own domains for sandbox previews.
	mux.HandleFunc("GET /v1/sandbox-preview-domains", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListPreviewDomains)))))
	mux.HandleFunc("POST /v1/sandbox-preview-domains", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.idempotent(s.sandboxRoute((*sandboxes.Handler).CreatePreviewDomain))))))
	mux.HandleFunc("GET /v1/sandbox-preview-domains/{domain}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetPreviewDomain)))))
	mux.HandleFunc("POST /v1/sandbox-preview-domains/{domain}/verify", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).VerifyPreviewDomain)))))
	mux.HandleFunc("DELETE /v1/sandbox-preview-domains/{domain}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).DeletePreviewDomain)))))
	// ADR-20261027090013 §11: exposed ports. Exposing or reading one port
	// mints its preview token, so both need the write scope.
	mux.HandleFunc("POST /v1/sandboxes/{id}/file-links", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).CreateFileLink)))))
	mux.HandleFunc("POST /v1/sandboxes/{id}/ports", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).ExposePort)))))
	mux.HandleFunc("GET /v1/sandboxes/{id}/ports", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListPorts)))))
	mux.HandleFunc("GET /v1/sandboxes/{id}/ports/{port}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).GetPort)))))
	mux.HandleFunc("POST /v1/sandboxes/{id}/ports/{port}/tokens", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).CreatePreviewToken)))))
	mux.HandleFunc("DELETE /v1/sandboxes/{id}/ports/{port}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).UnexposePort)))))
	// ADR-20261027090013 step 7: persisted workspaces.
	mux.HandleFunc("POST /v1/sandbox-snapshots/source", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).UploadSource))))))
	mux.HandleFunc("GET /v1/sandbox-snapshots/source/lookup", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(requireSandboxCheckoutGrant(s.sandboxRoute((*sandboxes.Handler).LookupSource))))))
	// ADR-20261225190000: a snapshot unpacked into a running session.
	mux.HandleFunc("POST /v1/sandboxes/{id}/folders", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.idempotent(s.sandboxRoute((*sandboxes.Handler).MountFolder))))))
	mux.HandleFunc("GET /v1/sandbox-snapshots", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListSnapshots)))))
	mux.HandleFunc("GET /v1/sandbox-snapshots/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetSnapshot)))))
	mux.HandleFunc("POST /v1/sandbox-snapshots/{id}/archive-link", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).CreateArchiveLink)))))
	mux.HandleFunc("GET /v1/sandbox-snapshots/{id}/archive", s.downloadSandboxArchive)
	mux.HandleFunc("DELETE /v1/sandbox-snapshots/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).DeleteSnapshot)))))
	// Templates (ADR-20261027090013 step 10, part three).
	mux.HandleFunc("GET /v1/sandbox-templates", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).ListTemplates)))))
	mux.HandleFunc("GET /v1/sandbox-templates/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSandboxesReadSurface...)(s.sandboxRoute((*sandboxes.Handler).GetTemplate)))))
	mux.HandleFunc("PUT /v1/sandbox-templates/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.sandboxRoute((*sandboxes.Handler).PutTemplate)))))))
	mux.HandleFunc("DELETE /v1/sandbox-templates/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.sandboxRoute((*sandboxes.Handler).DeleteTemplate)))))
	// ADR-20261027090017: OAuth clients and what tenants connect with them.
	// A start answers with a single-use link, so its response is not kept
	// for an idempotent replay; a repeated start only leaves a link to lapse.
	mux.HandleFunc("POST /v1/oauth-clients", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.tenantConnectionRoute((*tenantconnections.Handler).CreateClient)))))
	mux.HandleFunc("GET /v1/oauth-clients", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.tenantConnectionRoute((*tenantconnections.Handler).ListClients)))))
	mux.HandleFunc("DELETE /v1/oauth-clients/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.tenantConnectionRoute((*tenantconnections.Handler).DeleteClient)))))
	mux.HandleFunc("POST /v1/tenant-connections", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.tenantConnectionRoute((*tenantconnections.Handler).Start)))))
	mux.HandleFunc("GET /v1/tenant-connections", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.tenantConnectionEndRoute((*tenantconnections.Handler).List)))))
	mux.HandleFunc("GET /v1/tenant-connections/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.tenantConnectionEndRoute((*tenantconnections.Handler).Get)))))
	mux.HandleFunc("DELETE /v1/tenant-connections/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.tenantConnectionEndRoute((*tenantconnections.Handler).Revoke)))))
	// The customer's browser: the link, then the provider's cookie-bound
	// answer, authorize it.
	mux.Handle("GET "+tenantconnections.ConnectPath, s.tenantConnectionPage(s.connectPageLimiter, (*tenantconnections.Handler).ConnectPage))
	mux.Handle("POST "+tenantconnections.ConnectPath, s.tenantConnectionPage(s.connectPageLimiter, (*tenantconnections.Handler).Connect))
	mux.Handle("GET "+tenantoauth.CallbackPath, s.tenantConnectionPage(s.connectReturnLimiter, (*tenantconnections.Handler).Callback))
	// ADR-20261218233807 §1–§2: agent context packages and the pull API.
	// ADR-20261027090019 rollout step 2: agent contexts (code and dependency drives).
	mux.HandleFunc("POST /v1/agent-contexts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).CreateContext)))))
	mux.HandleFunc("GET /v1/agent-contexts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).ListContexts)))))
	mux.HandleFunc("GET /v1/agent-contexts/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).GetContext)))))
	mux.HandleFunc("PATCH /v1/agent-contexts/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).PatchContext)))))
	mux.HandleFunc("DELETE /v1/agent-contexts/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).DeleteContext)))))
	mux.HandleFunc("POST /v1/agent-contexts/{name}/builds", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).RequestBuild)))))
	mux.HandleFunc("GET /v1/agent-contexts/{name}/builds", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).ListBuilds)))))
	mux.HandleFunc("GET /v1/agent-contexts/{name}/versions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).ListContextVersions)))))
	mux.HandleFunc("GET /v1/agent-context-packages", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).List)))))
	mux.HandleFunc("GET /v1/agent-context-packages/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).Get)))))
	mux.HandleFunc("DELETE /v1/agent-context-packages/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).Delete)))))
	mux.HandleFunc("POST /v1/agent-context-packages/{name}/versions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).Push)))))
	mux.HandleFunc("GET /v1/agent-context-packages/{name}/versions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).Versions)))))
	mux.HandleFunc("GET /v1/agent-context-packages/{name}/versions/{version}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).Version)))))
	mux.HandleFunc("PUT /v1/agent-context-packages/{name}/live", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).SetLive)))))
	mux.HandleFunc("POST /v1/agent-context-packages/{name}/rollback", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).Rollback)))))
	mux.HandleFunc("GET /v1/agent-context-packages/{name}/diff", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).Diff)))))
	mux.HandleFunc("POST /v1/agent-context-packages/{name}/versions/{version}/resolve", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).Resolve)))))
	mux.HandleFunc("GET /v1/agent-context-packages/{name}/versions/{version}/index", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).Index)))))
	mux.HandleFunc("GET /v1/agent-context-packages/{name}/versions/{version}/files/{path...}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).File)))))
	mux.HandleFunc("POST /v1/agent-context-packages/{name}/versions/{version}/search", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).Search)))))
	mux.HandleFunc("GET /v1/agent-context-resolutions/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).Resolve)))))
	mux.HandleFunc("GET /v1/agent-context-resolutions/{id}/index", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).Index)))))
	mux.HandleFunc("GET /v1/agent-context-resolutions/{id}/files/{path...}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).File)))))
	mux.HandleFunc("POST /v1/agent-context-resolutions/{id}/search", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).Search)))))
	// ADR-20261218233807 §4–5: context runs and the inspector.
	mux.HandleFunc("GET /v1/agent-context-runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).ListRuns)))))
	mux.HandleFunc("GET /v1/agent-context-runs/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).GetRun)))))
	mux.HandleFunc("GET /v1/agent-context-runs/{key}/turns/{n}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).GetTurn)))))
	mux.HandleFunc("GET /v1/agent-context-runs/{key}/diff", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).DiffRuns)))))
	mux.HandleFunc("GET /v1/agent-context-bindings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).ListBindings)))))
	mux.HandleFunc("PUT /v1/agent-context-bindings/{slug}/{integration}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).PutBinding)))))
	mux.HandleFunc("DELETE /v1/agent-context-bindings/{slug}/{integration}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).DeleteBinding)))))
	mux.HandleFunc("PUT /v1/agent-context-agent-bindings/{agent}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).PutAgentBinding)))))
	mux.HandleFunc("DELETE /v1/agent-context-agent-bindings/{agent}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).DeleteAgentBinding)))))
	mux.HandleFunc("POST /v1/agent-context-runs/{key}/outcome", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).SetOutcome)))))
	mux.HandleFunc("POST /v1/agent-context-runs/{key}/needs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).RecordNeed)))))
	mux.HandleFunc("GET /v1/agent-context-needs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).ListNeeds)))))
	mux.HandleFunc("POST /v1/agent-context-needs/answer", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).AnswerNeeds)))))
	mux.HandleFunc("POST /v1/agent-context-needs/dismiss", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).DismissNeeds)))))
	mux.HandleFunc("POST /v1/agent-context-packages/{name}/proposals", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).Propose)))))
	mux.HandleFunc("GET /v1/agent-context-packages/{name}/proposals", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).ListProposals)))))
	mux.HandleFunc("GET /v1/agent-context-packages/{name}/proposals/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).Proposal)))))
	mux.HandleFunc("POST /v1/agent-context-packages/{name}/proposals/{id}/promote", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).PromoteProposal)))))
	mux.HandleFunc("POST /v1/agent-context-packages/{name}/proposals/{id}/discard", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).DiscardProposal)))))
	mux.HandleFunc("POST /v1/agent-context-packages/{name}/proposals/{id}/pull-request", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).OpenProposalPullRequest)))))
	mux.HandleFunc("POST /v1/agent-context-packages/{name}/proposals/{id}/redraft", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).RedraftProposal)))))
	mux.HandleFunc("POST /v1/agent-context-packages/{name}/suggestions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).Suggest)))))
	mux.HandleFunc("GET /v1/agent-context-packages/{name}/suggestions/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).Suggestion)))))
	mux.HandleFunc("POST /v1/agent-context-packages/{name}/evaluations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).CreateEvaluation)))))
	mux.HandleFunc("GET /v1/agent-context-packages/{name}/evaluations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).ListEvaluations)))))
	mux.HandleFunc("GET /v1/agent-context-packages/{name}/evaluations/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).Evaluation)))))
	// §7.3 (amendment 8): suite evaluations in sandbox sessions.
	mux.HandleFunc("POST /v1/agent-context-packages/{name}/suites", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).CreateSuite)))))
	mux.HandleFunc("GET /v1/agent-context-packages/{name}/suites", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).ListSuites)))))
	mux.HandleFunc("GET /v1/agent-context-packages/{name}/suites/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).Suite)))))
	mux.HandleFunc("DELETE /v1/agent-context-packages/{name}/suites/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).CancelSuite)))))
	// Amendment 10: a package that follows a branch.
	mux.HandleFunc("PUT /v1/agent-context-packages/{name}/git", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).PutGitSource)))))
	mux.HandleFunc("PUT /v1/agent-context-packages/{name}/semantic-search", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).PutSemanticSearch)))))
	mux.HandleFunc("GET /v1/agent-context-packages/{name}/git", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).GetGitSource)))))
	mux.HandleFunc("GET /v1/agent-context-packages/{name}/semantic-search", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).GetSemanticSearch)))))
	mux.HandleFunc("DELETE /v1/agent-context-packages/{name}/git", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).DeleteGitSource)))))
	mux.HandleFunc("DELETE /v1/agent-context-packages/{name}/semantic-search", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).DeleteSemanticSearch)))))
	mux.HandleFunc("POST /v1/agent-context-packages/{name}/git/sync", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).SyncGitSource)))))
	mux.HandleFunc("PUT /v1/agent-context-packages/{name}/git/checks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).PutChecks)))))
	mux.HandleFunc("GET /v1/agent-context-packages/{name}/git/checks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).GetChecks)))))
	mux.HandleFunc("DELETE /v1/agent-context-packages/{name}/git/checks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).DeleteChecks)))))
	mux.HandleFunc("GET /v1/agent-context-packages/{name}/git/checks/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).GetCheck)))))
	mux.HandleFunc("PUT /v1/agent-context-packages/{name}/canary", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).PutCanary)))))
	mux.HandleFunc("GET /v1/agent-context-packages/{name}/canary", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).Canary)))))
	mux.HandleFunc("DELETE /v1/agent-context-packages/{name}/canary", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentContextRoute((*agentcontextsapi.Handler).StopCanary)))))
	mux.HandleFunc("POST /v1/agents", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createAgent)))))
	mux.HandleFunc("GET /v1/agents", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAgents))))
	mux.HandleFunc("GET /v1/agents/{agent}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAgent))))
	mux.HandleFunc("DELETE /v1/agents/{agent}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteAgent))))
	mux.HandleFunc("POST /v1/agents/{agent}/versions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createAgentVersion)))))
	mux.HandleFunc("GET /v1/agents/{agent}/versions/{version}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAgentVersion))))
	mux.HandleFunc("POST /v1/agents/{agent}/runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createAgentRun)))))
	mux.HandleFunc("POST /v1/agents/{agent}/dev-runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createAgentDevRun)))))
	mux.HandleFunc("PUT /v1/agents/{agent}/dev-sources/{sha256}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.uploadAgentDevSource))))
	mux.HandleFunc("POST /v1/agents/{agent}/adoption", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.adoptAgent))))
	// ADR-20261222121500 amendment 4. Writing takes the scope of secret groups:
	// the caller picks where a secret is sent.
	// Agents for websites (ADR-20261223163000 decisions 14 and 15).
	mux.HandleFunc("POST /v1/web-agents", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.createWebAgent)))))
	mux.HandleFunc("GET /v1/runtime/web-agent", s.webAgentRuntimeRoute((*webagents.Handler).Live))
	mux.HandleFunc("POST /v1/runtime/web-agent/test-runs/{run}/start", s.webAgentRuntimeRoute((*webagents.Handler).StartRun))
	mux.HandleFunc("GET /v1/runtime/web-agent/test-runs/{run}", s.webAgentRuntimeRoute((*webagents.Handler).Job))
	mux.HandleFunc("POST /v1/runtime/web-agent/test-runs/{run}/results", s.webAgentRuntimeRoute((*webagents.Handler).Report))
	mux.HandleFunc("GET /v1/apps/{slug}/web-agent", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.webAgentRoute((*webagents.Handler).Get)))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/web-agent", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.webAgentRoute((*webagents.Handler).Change)))))
	mux.HandleFunc("GET /v1/apps/{slug}/web-agent/versions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.webAgentRoute((*webagents.Handler).Versions)))))
	mux.HandleFunc("POST /v1/apps/{slug}/web-agent/versions/{revision}/restore", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.webAgentRoute((*webagents.Handler).Restore)))))
	mux.HandleFunc("POST /v1/apps/{slug}/web-agent/site", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.webAgentRoute((*webagents.Handler).ReadAgain))))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/web-agent/site", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.webAgentRoute((*webagents.Handler).Forget)))))
	mux.HandleFunc("GET /v1/apps/{slug}/web-agent/site/pages", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.webAgentRoute((*webagents.Handler).ListPages)))))
	mux.HandleFunc("POST /v1/apps/{slug}/web-agent/update", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.webAgentRoute((*webagents.Handler).Update))))))
	mux.HandleFunc("GET /v1/apps/{slug}/web-agent/tests", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.webAgentRoute((*webagents.Handler).Tests)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/web-agent/tests", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.webAgentRoute((*webagents.Handler).SetTests)))))
	mux.HandleFunc("GET /v1/apps/{slug}/web-agent/test-runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.webAgentRoute((*webagents.Handler).TestRuns)))))
	mux.HandleFunc("POST /v1/apps/{slug}/web-agent/test-runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.webAgentRoute((*webagents.Handler).StartTest))))))
	mux.HandleFunc("GET /v1/apps/{slug}/web-agent/test-runs/{run}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.webAgentRoute((*webagents.Handler).TestRun)))))
	// It opens a page for the owner, as a secret request does, and takes the same scope.
	mux.HandleFunc("POST /v1/apps/{slug}/web-agent/key-requests", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretRequestSurface...)(s.webAgentRoute((*webagents.Handler).RequestKey)))))
	// Traces of agents that run outside Gregale (ADR-20261228150000). The
	// intake asks for no MFA, as other telemetry pushes: exporters are programs.
	mux.HandleFunc("POST /v1/agent-traces/v1/traces", s.authLimited(s.requireScope(api.ScopesTracesWriteSurface...)(s.agentTracesRoute((*agenttraces.Handler).Ingest))))
	mux.HandleFunc("GET /v1/agent-traces", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentTracesRoute((*agenttraces.Handler).List)))))
	mux.HandleFunc("GET /v1/agent-traces/{trace}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentTracesRoute((*agenttraces.Handler).Get)))))
	mux.HandleFunc("GET /v1/agent-traces/{trace}/spans/{span}/content", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentTracesRoute((*agenttraces.Handler).GetContent)))))
	mux.HandleFunc("DELETE /v1/agent-traces/{trace}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentTracesRoute((*agenttraces.Handler).Delete)))))
	mux.HandleFunc("GET /v1/agent-trace-stats", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentTracesRoute((*agenttraces.Handler).Stats)))))
	mux.HandleFunc("GET /v1/agent-trace-settings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentTracesRoute((*agenttraces.Handler).GetSettings)))))
	mux.HandleFunc("PATCH /v1/agent-trace-settings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentTracesRoute((*agenttraces.Handler).UpdateSettings)))))
	mux.HandleFunc("GET /v1/agent-telemetry", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentTelemetryRoute((*agenttelemetry.Handler).List)))))
	mux.HandleFunc("POST /v1/agent-telemetry", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(s.idempotent(s.agentTelemetryRoute((*agenttelemetry.Handler).Create))))))
	mux.HandleFunc("PATCH /v1/agent-telemetry/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(s.agentTelemetryRoute((*agenttelemetry.Handler).Update)))))
	mux.HandleFunc("DELETE /v1/agent-telemetry/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(s.agentTelemetryRoute((*agenttelemetry.Handler).Delete)))))
	mux.HandleFunc("GET /v1/agents/{agent}/stats", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAgentStats))))
	// ADR-20261224201600: failed runs, grouped by how they failed.
	mux.HandleFunc("GET /v1/agents/{agent}/failures", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAgentFailures))))
	mux.HandleFunc("POST /v1/agents/{agent}/failures/{group}/explanations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.explainAgentFailure)))))
	mux.HandleFunc("POST /v1/agents/{agent}/failures/{group}/fixes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createAgentPromptFix)))))
	mux.HandleFunc("GET /v1/agents/{agent}/fixes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAgentPromptFixes))))
	mux.HandleFunc("GET /v1/agents/{agent}/fixes/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAgentPromptFix))))
	mux.HandleFunc("POST /v1/agents/{agent}/fixes/{id}/apply", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.applyAgentPromptFix)))))
	mux.HandleFunc("GET /v1/agents/{agent}/failures/{group}/explanations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAgentFailureExplanations))))
	// ADR-20261224201500: what an agent's runs remember.
	mux.HandleFunc("GET /v1/agents/{agent}/memories", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentRoute((*agents.Handler).ListMemories)))))
	mux.HandleFunc("DELETE /v1/agents/{agent}/memories", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentRoute((*agents.Handler).DeleteMemories)))))
	mux.HandleFunc("PATCH /v1/agents/{agent}/memories/{memory}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentRoute((*agents.Handler).ChangeMemory)))))
	mux.HandleFunc("DELETE /v1/agents/{agent}/memories/{memory}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentRoute((*agents.Handler).DeleteMemory)))))
	mux.HandleFunc("GET /v1/agents/{agent}/scoring", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentRoute((*agents.Handler).GetScoring)))))
	mux.HandleFunc("GET /v1/agents/{agent}/rollout", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAgentRollout))))
	mux.HandleFunc("POST /v1/agents/{agent}/rollout", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.changeAgentRollout))))
	mux.HandleFunc("GET /v1/agent-tests/{deployment}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.listDeploymentAgentTests))))
	// Conversations with hosted agents (ADR-20261224213000).
	mux.HandleFunc("POST /v1/agents/{agent}/conversations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.agentConversation((*agents.Handler).CreateConversation))))))
	mux.HandleFunc("GET /v1/agent-conversations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentConversation((*agents.Handler).ListConversations)))))
	mux.HandleFunc("GET /v1/agent-conversations/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentConversation((*agents.Handler).GetConversation)))))
	mux.HandleFunc("DELETE /v1/agent-conversations/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentConversation((*agents.Handler).DeleteConversation)))))
	mux.HandleFunc("GET /v1/agent-conversations/{id}/messages", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentConversation((*agents.Handler).ListConversationMessages)))))
	mux.HandleFunc("POST /v1/agent-conversations/{id}/messages", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.agentConversation((*agents.Handler).SendConversationMessage))))))
	mux.HandleFunc("GET /v1/agent-conversations/{id}/stream", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentConversation((*agents.Handler).StreamConversation)))))
	mux.HandleFunc("POST /v1/agent-conversations/{id}/stop", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentConversation((*agents.Handler).StopConversation)))))
	mux.HandleFunc("POST /v1/agent-conversations/{id}/tokens", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentConversation((*agents.Handler).CreateConversationToken)))))
	mux.HandleFunc("DELETE /v1/agent-conversations/{id}/tokens", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentConversation((*agents.Handler).RevokeConversationTokens)))))
	mux.HandleFunc("PATCH /v1/agent-conversations/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentConversation((*agents.Handler).UpdateConversation)))))
	mux.HandleFunc("POST /v1/agent-conversations/{id}/files", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentConversation((*agents.Handler).UploadConversationFile)))))
	mux.HandleFunc("GET /v1/agent-conversations/{id}/messages/{seq}/files/{name...}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentConversation((*agents.Handler).GetConversationFile)))))
	// A web page's token for one conversation authorizes these.
	mux.Handle("GET /v1/agent-chat", s.agentChat((*agents.Handler).ChatStatus))
	mux.Handle("GET /v1/agent-chat/messages", s.agentChat((*agents.Handler).ChatMessages))
	mux.Handle("POST /v1/agent-chat/messages", s.agentChat((*agents.Handler).ChatSend))
	mux.Handle("GET /v1/agent-chat/stream", s.agentChat((*agents.Handler).ChatStream))
	mux.Handle("POST /v1/agent-chat/stop", s.agentChat((*agents.Handler).ChatStop))
	mux.Handle("POST /v1/agent-chat/files", s.agentChat((*agents.Handler).ChatUpload))
	mux.Handle("GET /v1/agent-chat/messages/{seq}/files/{name...}", s.agentChat((*agents.Handler).ChatFile))
	mux.HandleFunc("OPTIONS /v1/agent-chat", agents.ChatPreflight)
	mux.HandleFunc("OPTIONS /v1/agent-chat/files", agents.ChatPreflight)
	mux.HandleFunc("OPTIONS /v1/agent-chat/messages/{seq}/files/{name...}", agents.ChatPreflight)
	mux.HandleFunc("OPTIONS /v1/agent-chat/messages", agents.ChatPreflight)
	mux.HandleFunc("OPTIONS /v1/agent-chat/stream", agents.ChatPreflight)
	mux.HandleFunc("OPTIONS /v1/agent-chat/stop", agents.ChatPreflight)
	mux.HandleFunc("GET /v1/agent-runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAgentRuns))))
	mux.HandleFunc("GET /v1/agent-runs/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAgentRun))))
	// ADR-20261222121500 amendment 7: scores. A visitor's token authorizes
	// /v1/agent-score.
	mux.HandleFunc("GET /v1/agent-runs/{id}/scores", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentScore((*agents.Handler).ListScores)))))
	mux.HandleFunc("PUT /v1/agent-runs/{id}/scores/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentScore((*agents.Handler).PutScore)))))
	mux.HandleFunc("DELETE /v1/agent-runs/{id}/scores/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentScore((*agents.Handler).DeleteScore)))))
	mux.HandleFunc("POST /v1/agent-runs/{id}/score-tokens", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentScore((*agents.Handler).CreateScoreToken)))))
	mux.HandleFunc("DELETE /v1/agent-runs/{id}/score-tokens", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentScore((*agents.Handler).RevokeScoreTokens)))))
	mux.Handle("GET /v1/agent-score", s.visitorScore((*agents.Handler).GetVisitorScore))
	mux.Handle("PUT /v1/agent-score", s.visitorScore((*agents.Handler).PutVisitorScore))
	mux.HandleFunc("OPTIONS /v1/agent-score", agents.VisitorScorePreflight)
	mux.HandleFunc("GET /v1/agent-runs/{id}/events", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAgentRunEvents))))
	mux.HandleFunc("GET /v1/agent-runs/{id}/events/{seq}/content", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAgentRunEventContent))))
	mux.HandleFunc("GET /v1/agent-runs/{id}/inputs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAgentRunInputs))))
	mux.HandleFunc("GET /v1/agent-runs/{id}/outputs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAgentRunOutputs))))
	mux.HandleFunc("GET /v1/agent-runs/{id}/outputs/files/{name...}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAgentRunOutputFile))))
	mux.HandleFunc("DELETE /v1/agent-runs/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.cancelAgentRun))))
	mux.HandleFunc("POST /v1/agent-runs/{id}/winner", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.chooseAgentRunWinner)))))
	// ADR-20261027090016 amendment 2: the seller decides a run's waiting tool calls.
	mux.HandleFunc("GET /v1/agent-runs/{id}/approvals", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAgentRunApprovals))))
	mux.HandleFunc("POST /v1/agent-runs/{id}/approvals/{approval_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.decideAgentRunApproval))))
	// ADR-20261227160000 §2: the account's own code answers a run's tool calls.
	mux.HandleFunc("GET /v1/agent-tool-calls", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listWaitingAgentToolCalls))))
	mux.HandleFunc("GET /v1/agent-runs/{id}/tool-calls", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAgentRunToolCalls))))
	mux.HandleFunc("POST /v1/agent-runs/{id}/tool-calls/{call_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.answerAgentRunToolCall))))
	// ADR-20261218143724 slice 1b: the owner's view of hosted agent missions.
	mux.HandleFunc("GET /v1/agent-missions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentMissionRoute((*agents.Handler).ListMissions)))))
	mux.HandleFunc("GET /v1/agent-missions/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentMissionRoute((*agents.Handler).GetMission)))))
	mux.HandleFunc("GET /v1/agent-missions/{id}/events", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentMissionRoute((*agents.Handler).MissionEvents)))))
	// ADR-20261218143724 §3.1: agents in other accounts.
	// ADR-20261224104108: the service marketplace, internal.
	mux.HandleFunc("PUT /v1/market/publisher", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.marketRoute((*market.Handler).SetPublisher)))))
	mux.HandleFunc("GET /v1/market/publisher", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.marketRoute((*market.Handler).GetPublisher)))))
	mux.HandleFunc("GET /v1/market/listings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.marketRoute((*market.Handler).ListListings)))))
	mux.HandleFunc("PUT /v1/market/listings/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.marketRoute((*market.Handler).Publish)))))
	mux.HandleFunc("DELETE /v1/market/listings/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.marketRoute((*market.Handler).Unpublish)))))
	mux.HandleFunc("GET /v1/market/earnings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.marketRoute((*market.Handler).Earnings)))))
	mux.HandleFunc("GET /v1/market/profit", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.marketRoute((*market.Handler).Profit)))))
	mux.HandleFunc("POST /v1/market/calls/{id}/refund", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.marketRoute((*market.Handler).Refund)))))
	mux.HandleFunc("GET /v1/market/listings/{name}/calls", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.marketRoute((*market.Handler).ListingCalls)))))
	mux.HandleFunc("GET /v1/market/services", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.marketRoute((*market.Handler).SearchServices)))))
	mux.HandleFunc("GET /v1/market/services/{publisher}/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.marketRoute((*market.Handler).GetService)))))
	mux.HandleFunc("GET /v1/market/balance", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.marketRoute((*market.Handler).GetBalance)))))
	mux.HandleFunc("POST /v1/orgs/{slug}/market-subscriptions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.marketOrgRoute((*market.Handler).Subscribe)))))
	mux.HandleFunc("GET /v1/orgs/{slug}/market-subscriptions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.marketOrgRoute((*market.Handler).ListSubscriptions)))))
	mux.HandleFunc("GET /v1/orgs/{slug}/market-subscriptions/{id}/calls", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.marketOrgRoute((*market.Handler).SubscriptionCalls)))))
	mux.HandleFunc("PATCH /v1/orgs/{slug}/market-subscriptions/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.marketOrgRoute((*market.Handler).UpdateSubscription)))))
	mux.HandleFunc("DELETE /v1/orgs/{slug}/market-subscriptions/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.marketOrgRoute((*market.Handler).Unsubscribe)))))
	mux.HandleFunc("POST /v1/agent-listings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentListingRoute((*agents.Handler).CreateListing)))))
	mux.HandleFunc("GET /v1/agent-listings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentListingRoute((*agents.Handler).ListListings)))))
	mux.HandleFunc("POST /v1/agent-listings/{id}/revoke", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentListingRoute((*agents.Handler).RevokeListing)))))
	mux.HandleFunc("GET /v1/agent-listing-offers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentListingRoute((*agents.Handler).ListListingOffers)))))
	mux.HandleFunc("POST /v1/agent-listing-offers/{id}/accept", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentListingRoute((*agents.Handler).AcceptListingOffer)))))
	mux.HandleFunc("POST /v1/agent-listing-offers/{id}/decline", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentListingRoute((*agents.Handler).DeclineListingOffer)))))
	mux.HandleFunc("POST /v1/orgs/{slug}/agent-allowances", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOrgRoute((*agents.Handler).CreateAllowance)))))
	mux.HandleFunc("GET /v1/orgs/{slug}/agent-allowances", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentOrgRoute((*agents.Handler).ListAllowances)))))
	mux.HandleFunc("POST /v1/orgs/{slug}/agent-allowances/{id}/update", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOrgRoute((*agents.Handler).UpdateAllowance)))))
	mux.HandleFunc("POST /v1/orgs/{slug}/agent-allowances/{id}/revoke", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOrgRoute((*agents.Handler).RevokeAllowance)))))
	// ADR-20261218143724 slice 5c: outside A2A agents an organization allows.
	mux.HandleFunc("POST /v1/orgs/{slug}/agent-remotes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentRemoteRoute((*agents.Handler).CreateA2ARemote)))))
	mux.HandleFunc("GET /v1/orgs/{slug}/agent-remotes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentRemoteRoute((*agents.Handler).ListA2ARemotes)))))
	mux.HandleFunc("POST /v1/orgs/{slug}/agent-remotes/{id}/update", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentRemoteRoute((*agents.Handler).UpdateA2ARemote)))))
	mux.HandleFunc("POST /v1/orgs/{slug}/agent-remotes/{id}/revoke", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentRemoteRoute((*agents.Handler).RevokeA2ARemote)))))
	mux.HandleFunc("GET /v1/orgs/{slug}/agent-approvals", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentOrgRoute((*agents.Handler).ListHandoffApprovals)))))
	mux.HandleFunc("POST /v1/orgs/{slug}/agent-approvals/{id}/approve", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOrgRoute((*agents.Handler).ApproveHandoff)))))
	mux.HandleFunc("POST /v1/orgs/{slug}/agent-approvals/{id}/deny", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentOrgRoute((*agents.Handler).DenyHandoff)))))
	mux.HandleFunc("GET /v1/agent-missions/{id}/posts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentMissionRoute((*agents.Handler).MissionPosts)))))
	mux.HandleFunc("POST /v1/agent-missions/{id}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentMissionRoute((*agents.Handler).CancelMission)))))
	mux.HandleFunc("POST /v1/agent-missions/{id}/budget", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentMissionRoute((*agents.Handler).RaiseMissionBudget)))))
	// ADR-20261225073835 slice 1: missions started from the API and their tasks.
	mux.HandleFunc("POST /v1/agent-missions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentMissionTaskRoute(startAgentMission)))))
	mux.HandleFunc("POST /v1/agent-missions/{id}/finish", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentMissionTaskRoute((*agents.Handler).FinishMission)))))
	mux.HandleFunc("GET /v1/agent-missions/{id}/participants", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentMissionTaskRoute((*agents.Handler).ListMissionParticipants)))))
	mux.HandleFunc("POST /v1/agent-missions/{id}/participants", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentMissionTaskRoute((*agents.Handler).AddMissionParticipant)))))
	mux.HandleFunc("DELETE /v1/agent-missions/{id}/participants/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentMissionTaskRoute((*agents.Handler).RemoveMissionParticipant)))))
	mux.HandleFunc("GET /v1/agent-missions/{id}/tasks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentMissionTaskRoute((*agents.Handler).ListMissionTasks)))))
	mux.HandleFunc("POST /v1/agent-missions/{id}/tasks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentMissionTaskRoute((*agents.Handler).CreateMissionTasks)))))
	mux.HandleFunc("GET /v1/agent-missions/{id}/tasks/{number}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentMissionTaskRoute((*agents.Handler).GetMissionTask)))))
	mux.HandleFunc("GET /v1/agent-missions/{id}/tasks/{number}/messages", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentMissionTaskRoute((*agents.Handler).MissionTaskMessages)))))
	mux.HandleFunc("DELETE /v1/agent-missions/{id}/tasks/{number}/messages/{seq}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentMissionTaskRoute((*agents.Handler).RedactMissionTaskMessage)))))
	mux.HandleFunc("POST /v1/agent-missions/{id}/claims", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentMissionTaskRoute((*agents.Handler).ClaimMissionTask)))))
	mux.HandleFunc("POST /v1/agent-missions/{id}/tasks/{number}/{action}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentMissionTaskRoute((*agents.Handler).ChangeMissionTask)))))
	mux.HandleFunc("PUT /v1/agent-missions/{id}/tasks/{number}/files/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentMissionTaskRoute((*agents.Handler).PutMissionFile)))))
	mux.HandleFunc("GET /v1/agent-missions/{id}/tasks/{number}/files/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentMissionTaskRoute((*agents.Handler).GetMissionFile)))))
	mux.HandleFunc("DELETE /v1/agent-missions/{id}/tasks/{number}/files/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentMissionTaskRoute((*agents.Handler).DeleteMissionFile)))))
	mux.HandleFunc("GET /v1/agent-missions/{id}/feed", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentMissionTaskRoute((*agents.Handler).MissionFeed)))))
	// ADR-20261229103500: agent teams of an app's gregale.yaml.
	mux.HandleFunc("GET /v1/apps/{slug}/agent-teams", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentTeamRoute((*agents.Handler).ListTeams)))))
	mux.HandleFunc("POST /v1/apps/{slug}/agent-teams/{name}/missions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentTeamRoute(startAgentTeam)))))
	// ADR-20261218143724 slice 5a: A2A 1.0 servers for listed agents.
	mux.HandleFunc("/v1/a2a/agents/{slug}", s.serveA2A)
	mux.HandleFunc("/v1/a2a/agents/{slug}/{rest...}", s.serveA2A)
	mux.HandleFunc("GET /v1/agent-directory", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentDirectoryRoute((*agents.Handler).ListDirectory)))))
	mux.HandleFunc("GET /v1/agent-directory/{app}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.agentDirectoryRoute((*agents.Handler).GetDirectoryAgent)))))
	// ADR-20261030125501 §3: a callback URL for one thread of an agent
	// inbox, and the token-only route a tool posts its result to.
	mux.HandleFunc("POST /v1/agent-callbacks", s.agentCallbackCallerRoute(s.createAgentCallback))
	mux.HandleFunc("POST /v1/agent-callbacks/revocations", s.agentCallbackCallerRoute(s.revokeAgentCallbacks))
	mux.Handle("POST /v1/agent-callbacks/{token}", middleware.AuthLimit(middleware.AuthLimitConfig{
		Log:           s.log,
		Window:        time.Minute,
		MaxFailures:   api.AgentCallbackFailuresPerIPPerMinute,
		CountStatuses: []int{http.StatusNotFound},
	})(http.HandlerFunc(s.receiveAgentCallback)))
	// ADR-20261030125501 §4: Gregale's RAP toolset. Discovery and thread
	// closure carry no credential; an invocation is backed by the callback
	// URL it carries, so a bad one counts like a bad callback token, and by
	// the app's credential when it has one.
	mux.HandleFunc("GET /v1/agent-tools/pipelines/{id}/events", s.agentCallbackCallerRoute(s.getAgentPipelineEvents))
	mux.HandleFunc("POST /v1/apps/{slug}/run-artifact-deliveries/{route}", s.agentCallbackCallerRoute(s.deliverRunArtifact))
	mux.HandleFunc("GET /v1/apps/{slug}/run-artifact-deliveries/{route}/{delivery}", s.agentCallbackCallerRoute(s.getRunArtifactDelivery))
	mux.HandleFunc("POST /v1/apps/{slug}/run-artifact-deliveries/{route}/{delivery}/download-url", s.agentCallbackCallerRoute(s.signRunArtifactDelivery))
	mux.HandleFunc("GET /v1/agent-tools/pipelines/{id}", s.agentCallbackCallerRoute(s.getAgentPipelineReceipt))
	mux.HandleFunc("GET /v1/agent-tools/runs/{id}", s.agentCallbackCallerRoute(s.getAgentTaskReceipt))
	mux.HandleFunc("GET /v1/agent-tools/runs/{id}/artifacts/{artifact...}", s.agentCallbackCallerRoute(s.downloadAgentTaskArtifact))
	mux.HandleFunc("GET /v1/agent-tools/.well-known/rap-toolset", s.getAgentToolset)
	mux.HandleFunc("PUT /v1/agent-tools/mcp/connections/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.bindHostedMCP))))
	mux.HandleFunc("GET /v1/agent-tools/inputs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentInputs))))
	mux.HandleFunc("GET /v1/apps/{slug}/agent-artifacts/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.downloadAgentArtifact))))
	mux.HandleFunc("POST /v1/agent-tools/inputs/{id}/answer", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.agentInputs))))
	mux.HandleFunc("POST /v1/agent-tools/inbox/resolve", s.agentCallbackCallerRoute(func(w http.ResponseWriter, r *http.Request, caller agents.CallbackCaller) {
		if s.agentAPI == nil {
			http.NotFound(w, r)
			return
		}
		caller.AuthorizeInboxAccess = s.agentInboxAccess(r, caller)
		s.agentAPI.ResolveInboxPayload(w, r, caller)
	}))
	mux.HandleFunc("POST /v1/agent-tools/webhooks/{id}/signing-key", s.agentCallbackCallerRoute(s.agentWebhookKey))
	mux.Handle("POST /v1/agent-tools/webhooks/{id}", middleware.AuthLimit(middleware.AuthLimitConfig{
		Log:           s.log,
		Window:        time.Minute,
		MaxFailures:   api.AgentCallbackFailuresPerIPPerMinute,
		CountStatuses: []int{http.StatusNotFound},
	})(http.HandlerFunc(s.receiveAgentWebhook)))
	mux.Handle("POST /v1/agent-tools/invoke", middleware.AuthLimit(middleware.AuthLimitConfig{
		Log:           s.log,
		Window:        time.Minute,
		MaxFailures:   api.AgentCallbackFailuresPerIPPerMinute,
		CountStatuses: []int{http.StatusNotFound},
	})(s.agentToolInvokeRoute()))
	mux.HandleFunc("POST /v1/agent-tools/close_thread", s.closeAgentToolThread)
	// ADR-20261027090016 amendment 4: the capability gateway admits an agent
	// run's tool call. Host-to-host: the run's lease backs it, and any other
	// caller gets the 404 of an unknown route.
	mux.Handle("POST /v1/agent-tools/run-calls", s.agentRunToolRoute(s.agentRunToolCall))         // api.AgentRunToolCallsPath; a literal for the route inventory
	mux.Handle("POST /v1/agent-tools/run-screenshots", s.agentRunToolRoute(s.agentRunScreenshot)) // api.AgentRunScreenshotsPath; likewise
	mux.HandleFunc("GET /v1/jobs/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getJob))))
	mux.HandleFunc("PATCH /v1/jobs/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateJob))))
	mux.HandleFunc("PATCH /v1/jobs/{name}/labels", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateJobLabels))))
	mux.HandleFunc("DELETE /v1/jobs/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteJob))))
	// Per-job private-registry Basic Auth. Jobs are account-scoped, so the
	// credential row is keyed by job + registry rather than app + registry.
	mux.HandleFunc("GET /v1/jobs/{name}/registry-credentials",
		s.authLimited(s.requireMFA(s.requireScope(api.ScopesRegistryCredentialsReadSurface...)(s.listJobRegistryCredentials))))
	mux.HandleFunc("PUT /v1/jobs/{name}/registry-credentials",
		s.authLimited(s.requireMFA(s.requireScope(api.ScopesRegistryCredentialsWriteSurface...)(s.setJobRegistryCredential))))
	mux.HandleFunc("DELETE /v1/jobs/{name}/registry-credentials",
		s.authLimited(s.requireMFA(s.requireScope(api.ScopesRegistryCredentialsWriteSurface...)(s.deleteJobRegistryCredential))))
	mux.HandleFunc("POST /v1/jobs/{name}/runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createJobRun)))))
	mux.HandleFunc("POST /v1/jobs/{name}/operations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createExclusiveJobOperation)))))
	mux.HandleFunc("GET /v1/jobs/{name}/runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listJobRuns))))
	mux.HandleFunc("GET /v1/jobs/{name}/occurrences", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listJobScheduleOccurrences))))
	mux.HandleFunc("GET /v1/jobs/{name}/runs/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getJobRun))))
	mux.HandleFunc("GET /v1/jobs/{name}/runs/{id}/status", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getJobRunStatus))))
	mux.HandleFunc("POST /v1/jobs/{name}/runs/{id}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.cancelJobRun))))
	mux.HandleFunc("POST /v1/jobs/{name}/runs/{id}/replay-failed", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.replayFailedJobRun)))))
	mux.HandleFunc("GET /v1/jobs/{name}/runs/{id}/tasks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listJobRunTasks))))
	mux.HandleFunc("POST /v1/jobs/{name}/runs/{id}/tasks/{idx}/retry", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.retryJobTask)))))
	mux.HandleFunc("GET /v1/jobs/{name}/runs/{id}/tasks/{idx}/logs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getJobTaskLogs))))
	mux.HandleFunc("GET /v1/jobs/{name}/runs/{id}/tasks/{idx}/attempts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listJobTaskAttempts))))
	mux.HandleFunc("GET /v1/jobs/{name}/runs/{id}/tasks/{idx}/artifacts/{artifact}/download", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.requireScope(api.ScopesStorageReadSurface...)(s.downloadJobArtifact)))))

	// Workflows (ADR-081)
	// Internal event ingress (EPIC #1278 / ADR-180). The handler persists a
	// tenant-scoped CloudEvents envelope and wakes schedd's content matcher;
	// the durable events row remains the recovery source.
	mux.HandleFunc("POST /v1/events:preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.PreviewEvent))))
	mux.HandleFunc("GET /v1/events/retention", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventRetentionHealth))))
	mux.HandleFunc("GET /v1/events/storage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventStorageUsage))))
	mux.HandleFunc("GET /v1/events/backlog", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventBacklog))))
	mux.HandleFunc("GET /v1/events/receipt", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventReceipt))))
	mux.HandleFunc("GET /v1/events/receipt/replays", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventReceiptReplays))))
	mux.HandleFunc("GET /v1/events/receipt/attempts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventReceiptAttempts))))
	mux.HandleFunc("GET /v1/events/recipient-blocker", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventRecipientBlocker))))
	mux.HandleFunc("POST /v1/events/recipient-blockers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventRecipientBlockers))))
	mux.HandleFunc("POST /v1/apps/{slug}/events/verify-publication", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.verifyAppEventPublication))))
	mux.HandleFunc("GET /v1/apps/{slug}/events/publish-status", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAppEventPublishStatus))))
	mux.HandleFunc("POST /v1/apps/{slug}/events:publish", s.authLimited(s.requireMFA(s.requireScope(api.ScopesEventsPublishSurface...)(s.publishAppEvent))))
	mux.HandleFunc("POST /v1/events:publish-batch", s.authLimited(s.requireMFA(s.requireScope(api.ScopesEventsPublishSurface...)(s.appEvents.PublishEventBatch))))
	mux.HandleFunc("POST /v1/events:publish", s.authLimited(s.requireMFA(s.requireScope(api.ScopesEventsPublishSurface...)(s.idempotent(s.appEvents.PublishEvent)))))
	mux.HandleFunc("POST /v1/event-schemas", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.appEvents.RegisterEventSchema)))))
	mux.HandleFunc("GET /v1/event-schemas", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.ListEventSchemas))))
	mux.HandleFunc("POST /v1/event-schemas:preview-rollout", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.PreviewEventSchemaRollout))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.ListEventSubscriptions))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/replay-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.PreviewEventReplay))))
	mux.HandleFunc("POST /v1/apps/{slug}/event-subscriptions/impact-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.PreviewEventRoutingImpact))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflow-event-replay-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.previewWorkflowEventReplay))))
	mux.HandleFunc("POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/replays", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.appEvents.CreateEventReplayBackfill)))))
	mux.HandleFunc("POST /v1/apps/{slug}/workflow-event-replays", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.appEvents.CreateWorkflowEventReplayBackfill)))))
	mux.HandleFunc("GET /v1/event-replays/{jobID}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventReplayBackfill))))
	mux.HandleFunc("GET /v1/event-replays/{jobID}/items", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.ListEventReplayBackfillItems))))
	mux.HandleFunc("POST /v1/event-replays/{jobID}/retry-failed", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.appEvents.RetryFailedEventReplayBackfill)))))
	mux.HandleFunc("POST /v1/event-replays/{jobID}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.CancelEventReplayBackfill))))
	mux.HandleFunc("GET /v1/apps/{slug}/work-policies", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listWorkPolicies))))
	mux.HandleFunc("GET /v1/account/operation-policies", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listExclusivePolicies))))
	mux.HandleFunc("PUT /v1/account/operation-policies/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.upsertExclusivePolicy))))
	mux.HandleFunc("DELETE /v1/account/operation-policies/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.retireExclusivePolicy))))
	mux.HandleFunc("PUT /v1/account/operation-trigger-bindings/{source}/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.upsertExclusiveTriggerBinding))))
	mux.HandleFunc("GET /v1/account/operation-trigger-bindings/{source}/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getExclusiveTriggerBinding))))
	mux.HandleFunc("DELETE /v1/account/operation-trigger-bindings/{source}/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteExclusiveTriggerBinding))))
	mux.HandleFunc("POST /v1/apps/{slug}/operations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createExclusiveOperation))))
	mux.HandleFunc("POST /v1/apps/{slug}/operations/tasks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createExclusiveAppTaskOperation)))))
	mux.HandleFunc("POST /v1/account/platform-tenants/{tenant_id}/apps/{slug}/operations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createExclusiveOperation))))
	mux.HandleFunc("POST /v1/platform-tenant-self/apps/{slug}/operations", s.authLimited(s.requireScope(api.ScopePlatformTenantInvocationsManage)(s.createPlatformTenantSelfExclusiveOperation)))
	mux.HandleFunc("POST /v1/platform-tenant-self/apps/{slug}/events:publish", s.authLimited(s.requireScope(api.ScopePlatformTenantEventsManage)(s.publishPlatformTenantSelfEvent)))
	mux.HandleFunc("GET /v1/platform-tenant-self/apps/{slug}/events/receipts/{event_id}", s.authLimited(s.requireScope(api.ScopePlatformTenantEventsRead)(s.getPlatformTenantSelfEventReceipt)))
	mux.HandleFunc("GET /v1/platform-tenant-self/apps/{slug}/workflows/runs", s.authLimited(s.requireScope(api.ScopePlatformTenantInvocationsRead)(s.listPlatformTenantSelfWorkflowRuns)))
	mux.HandleFunc("GET /v1/platform-tenant-self/apps/{slug}/workflows/schedules", s.authLimited(s.requireScope(api.ScopePlatformTenantStoredWorkflowsRead)(s.listPlatformTenantSelfWorkflowSchedules)))
	mux.HandleFunc("GET /v1/platform-tenant-self/apps/{slug}/workflows/schedules/{name}/preview", s.authLimited(s.requireScope(api.ScopePlatformTenantStoredWorkflowsRead)(s.previewPlatformTenantSelfWorkflowSchedule)))
	mux.HandleFunc("PUT /v1/platform-tenant-self/apps/{slug}/workflows/schedules/{name}", s.authLimited(s.requireScope(api.ScopePlatformTenantStoredWorkflowsManage)(s.updatePlatformTenantSelfWorkflowSchedule)))
	mux.HandleFunc("GET /v1/operations/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getExclusiveOperation))))
	mux.HandleFunc("POST /v1/operations/{id}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.cancelExclusiveOperation))))
	mux.HandleFunc("GET /v1/platform-tenant-self/operations/{id}", s.authLimited(s.requireScope(api.ScopePlatformTenantInvocationsRead)(s.getPlatformTenantSelfExclusiveOperation)))
	mux.HandleFunc("POST /v1/platform-tenant-self/operations/{id}/cancel", s.authLimited(s.requireScope(api.ScopePlatformTenantInvocationsManage)(s.cancelPlatformTenantSelfExclusiveOperation)))
	mux.HandleFunc("PUT /v1/apps/{slug}/work-policies/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.upsertWorkPolicy))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/work-policies/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteWorkPolicy))))
	mux.HandleFunc("POST /v1/apps/{slug}/work-policies/{name}/cancel-pending", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.cancelPendingWork))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-deliveries", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.ListEventDeliveries))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-deliveries/attempts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.ListEventFanoutAttemptHistory))))
	mux.HandleFunc("POST /v1/apps/{slug}/event-deliveries:replay-fanout-failure", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.appEvents.ReplayEventFanoutFailure)))))
	mux.HandleFunc("POST /v1/apps/{slug}/event-deliveries:replay-retryable-fanout-failures", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.appEvents.ReplayRetryableEventFanoutFailures)))))

	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/circuit-breaker", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.EventSubscriptionCircuit))))
	mux.HandleFunc("PUT /v1/apps/{slug}/event-subscriptions/{subscriptionID}/circuit-breaker", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.EventSubscriptionCircuit))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/event-subscriptions/{subscriptionID}/circuit-breaker", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.EventSubscriptionCircuit))))
	mux.HandleFunc("POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/circuit-breaker/reset", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.EventSubscriptionCircuit))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventSubscriptionDeliveryControl))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/schema-versions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.EventSubscriptionSchemaVersions))))
	mux.HandleFunc("PUT /v1/apps/{slug}/event-subscriptions/{subscriptionID}/schema-versions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.EventSubscriptionSchemaVersions))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/event-subscriptions/{subscriptionID}/schema-versions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.EventSubscriptionSchemaVersions))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/retry-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.EventSubscriptionRetryPolicy))))
	mux.HandleFunc("PUT /v1/apps/{slug}/event-subscriptions/{subscriptionID}/retry-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.EventSubscriptionRetryPolicy))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/event-subscriptions/{subscriptionID}/retry-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.EventSubscriptionRetryPolicy))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/health", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventConsumerHealth))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-health", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventConsumerExecutionHealth))))
	mux.HandleFunc("POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/case-backfill/{requestID}/pause", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.PauseEventExecutionLineageCaseBackfill))))
	mux.HandleFunc("POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/case-backfill/{requestID}/resume", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.ResumeEventExecutionLineageCaseBackfill))))
	mux.HandleFunc("POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/case-backfill/{requestID}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.CancelEventExecutionLineageCaseBackfill))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/case-backfill", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.EventExecutionLineageCaseBackfill))))
	mux.HandleFunc("POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/case-backfill", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.EventExecutionLineageCaseBackfill))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/retry-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.PreviewEventExecutionLineageRetries))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/retry-jobs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.ListEventExecutionLineageRetryJobs))))
	mux.HandleFunc("POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/retry-jobs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.CreateEventExecutionLineageRetryJob))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/retry-jobs/{requestID}/controls", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.ListEventExecutionLineageRetryJobControls))))
	mux.HandleFunc("POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/retry-jobs/{requestID}/pause", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.PauseEventExecutionLineageRetryJob))))
	mux.HandleFunc("POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/retry-jobs/{requestID}/resume", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.ResumeEventExecutionLineageRetryJob))))
	mux.HandleFunc("POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/retry-jobs/{requestID}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.CancelEventExecutionLineageRetryJob))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/retry-jobs/{requestID}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventExecutionLineageRetryJob))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/cases", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.ListEventExecutionLineageCases))))
	mux.HandleFunc("POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation/cases/{outboxID}/retry", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.RetryEventExecutionLineageCase))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.EventExecutionReconciliation))))
	mux.HandleFunc("POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/execution-reconciliation", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.EventExecutionReconciliation))))
	mux.HandleFunc("POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/pause", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.PauseEventSubscription))))
	mux.HandleFunc("POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/resume", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.ResumeEventSubscription))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/capacity/commands", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.ListEventSubscriptionCapacityCommands))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/capacity/commands/{commandID}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventSubscriptionCapacityCommand))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/acknowledgment-history/pages", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.ListEventAcknowledgmentHistoryPage))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/acknowledgment-history", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.ListEventAcknowledgmentHistory))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/acknowledgment-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.EventAcknowledgmentPolicy))))
	mux.HandleFunc("PUT /v1/apps/{slug}/event-subscriptions/{subscriptionID}/acknowledgment-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.EventAcknowledgmentPolicy))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-deliveries/{invocationID}/acknowledgment", s.eventAckRoute(api.ScopesReadSurface, s.appEvents.EventAcknowledgment))
	mux.HandleFunc("POST /v1/apps/{slug}/event-deliveries/{invocationID}/acknowledgment/renew", s.eventAckRoute(api.ScopesDeployWriteSurface, s.appEvents.RenewEventAcknowledgment))
	mux.HandleFunc("POST /v1/apps/{slug}/event-deliveries/{invocationID}/acknowledgment/complete", s.eventAckRoute(api.ScopesDeployWriteSurface, s.appEvents.CompleteEventAcknowledgment))
	mux.HandleFunc("POST /v1/apps/{slug}/event-deliveries/{invocationID}/acknowledgment/retry", s.eventAckRoute(api.ScopesDeployWriteSurface, s.appEvents.RetryEventAcknowledgment))
	mux.HandleFunc("POST /v1/apps/{slug}/event-deliveries/{invocationID}/acknowledgment/dead-letter", s.eventAckRoute(api.ScopesDeployWriteSurface, s.appEvents.DeadLetterEventAcknowledgment))
	mux.HandleFunc("POST /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/rate-limit/preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.PreviewEventSubscriptionRateLimit))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/pending-summary", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventSubscriptionPendingSummary))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/deadline-window", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventSubscriptionDeadlineWindow))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/deadlines", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.ListEventSubscriptionDeadlines))))
	mux.HandleFunc("PUT /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/rate-limit", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.SetEventSubscriptionRateLimit))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/rate-limit/commands", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.ListEventSubscriptionRateCommands))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/rate-limit/commands/{commandID}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventSubscriptionRateCommand))))
	mux.HandleFunc("PUT /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-control/capacity", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.SetEventSubscriptionCapacity))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-recoveries/notification-retry-backlog", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.ListEventRecoveryNotificationRetryBacklog))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-recoveries/health", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventRecoveryHealth))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-recoveries", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.ListEventRecoveries))))
	mux.HandleFunc("POST /v1/apps/{slug}/event-recoveries/preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.PreviewEventRecovery))))
	mux.HandleFunc("POST /v1/apps/{slug}/event-recoveries", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.appEvents.CreateEventRecovery)))))
	mux.HandleFunc("GET /v1/event-recoveries/{jobID}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventRecovery))))
	mux.HandleFunc("GET /v1/event-recoveries/{jobID}/preflight", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventRecoveryPreflight))))
	mux.HandleFunc("GET /v1/event-recoveries/{jobID}/notifications", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventRecoveryNotifications))))
	mux.HandleFunc("GET /v1/event-recoveries/{jobID}/notifications/retry-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.PreviewEventRecoveryNotificationRetry))))
	mux.HandleFunc("POST /v1/event-recoveries/{jobID}/notifications/retry", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.RetryEventRecoveryNotifications))))
	mux.HandleFunc("GET /v1/event-recoveries/{jobID}/notification-retry-decisions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.ListEventRecoveryNotificationRetryHistory))))
	mux.HandleFunc("GET /v1/event-recoveries/{jobID}/notification-retry-decisions/{requestID}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventRecoveryNotificationRetryDecision))))
	mux.HandleFunc("GET /v1/event-recoveries/{jobID}/history", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.ListEventRecoveryHistory))))
	mux.HandleFunc("GET /v1/event-recoveries/{jobID}/items", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.ListEventRecoveryItems))))
	mux.HandleFunc("POST /v1/event-recoveries/{jobID}/pause", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.PauseEventRecovery))))
	mux.HandleFunc("POST /v1/event-recoveries/{jobID}/resume", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.ResumeEventRecovery))))
	mux.HandleFunc("PUT /v1/event-recoveries/{jobID}/rate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.SetEventRecoveryRate))))
	mux.HandleFunc("POST /v1/event-recoveries/{jobID}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.CancelEventRecovery))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-subscriptions/{subscriptionID}/delivery-health", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventConsumerDeliveryHealth))))

	mux.HandleFunc("GET /v1/apps/{slug}/recovery-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetWorkflowRecoveryPolicy))))
	mux.HandleFunc("GET /v1/apps/{slug}/recovery-policy/health", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetWorkflowRecoveryPolicyHealth))))
	mux.HandleFunc("GET /v1/apps/{slug}/initial-recovery-reviews", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.ListWorkflowInitialRecoveryReviews))))
	mux.HandleFunc("POST /v1/apps/{slug}/workflow-failures/{failureID}/recovery-reviews", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.PrepareWorkflowInitialRecoveryReview))))
	mux.HandleFunc("GET /v1/apps/{slug}/initial-recovery-reviews/{reviewID}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetWorkflowInitialRecoveryReview))))
	mux.HandleFunc("POST /v1/apps/{slug}/initial-recovery-reviews/{reviewID}/decision", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.DecideWorkflowInitialRecoveryReview))))
	mux.HandleFunc("GET /v1/apps/{slug}/recovery-policy/reviews/{reviewID}/actions/{actionID}/evidence/parent", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.DiagnoseWorkflowRetryParentEvidence))))
	mux.HandleFunc("POST /v1/apps/{slug}/recovery-policy/reviews/{reviewID}/actions/{actionID}/evidence/parent/repair", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.RepairWorkflowRetryParentEvidence))))
	mux.HandleFunc("GET /v1/apps/{slug}/recovery-policy/reviews/{reviewID}/actions/{actionID}/evidence", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.DiagnoseWorkflowRetryEvidence))))
	mux.HandleFunc("POST /v1/apps/{slug}/recovery-policy/reviews/{reviewID}/actions/{actionID}/evidence/repair", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.RepairWorkflowRetryEvidence))))
	mux.HandleFunc("GET /v1/apps/{slug}/initial-recovery-reviews/{reviewID}/evidence", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.DiagnoseWorkflowInitialEvidence))))
	mux.HandleFunc("POST /v1/apps/{slug}/initial-recovery-reviews/{reviewID}/evidence/repair", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.RepairWorkflowInitialEvidence))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflow-failures", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.ListWorkflowInitialFailures))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflow-failures/{failureID}/recovery-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.PreviewWorkflowInitialRecovery))))
	mux.HandleFunc("GET /v1/apps/{slug}/recovery-policy/history", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetWorkflowRecoveryHistory))))
	mux.HandleFunc("GET /v1/apps/{slug}/recovery-policy/report", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetWorkflowRecoveryReport))))
	mux.HandleFunc("POST /v1/apps/{slug}/recovery-policy/change-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.PreviewWorkflowRecoveryPolicyChange))))
	mux.HandleFunc("POST /v1/apps/{slug}/recovery-policy/evaluate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.EvaluateWorkflowRecoveryPolicy))))
	mux.HandleFunc("PUT /v1/apps/{slug}/recovery-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.SetWorkflowRecoveryPolicy))))
	mux.HandleFunc("POST /v1/apps/{slug}/recovery-policy/control", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.ControlWorkflowRecoveryPolicy))))
	mux.HandleFunc("POST /v1/apps/{slug}/recovery-policy/reviews/{reviewID}/actions/{actionID}/suppress", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.SuppressWorkflowRecoveryAutomaticAction))))
	mux.HandleFunc("GET /v1/apps/{slug}/recovery-policy/queue", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetWorkflowRecoveryAutomaticQueue))))
	mux.HandleFunc("GET /v1/apps/{slug}/recovery-policy/reviews", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.ListWorkflowRecoveryPolicyReviews))))
	mux.HandleFunc("POST /v1/apps/{slug}/recovery-policy/reviews/{reviewID}/decision", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.DecideWorkflowRecoveryPolicyReview))))
	mux.HandleFunc("GET /v1/apps/{slug}/recovery-policy/reviews/{reviewID}/status", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetWorkflowRecoveryReviewStatus))))
	mux.HandleFunc("GET /v1/apps/{slug}/recovery-policy/reviews/{reviewID}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetWorkflowRecoveryPolicyReview))))
	mux.HandleFunc("GET /v1/event-recoveries/{jobID}/workflow-action-receipts/{requestID}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetWorkflowRecoveryActionReceipt))))
	mux.HandleFunc("GET /v1/apps/{slug}/event-recoveries/by-request/{requestID}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.GetEventRecoveryByRequest))))
	mux.HandleFunc("POST /v1/event-recoveries/{jobID}/workflow-cancellation-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appEvents.PreviewWorkflowRecoveryCancellation))))
	mux.HandleFunc("POST /v1/event-recoveries/{jobID}/workflow-cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appEvents.CancelWorkflowRecoveryExecution))))

	// Workflow creation owns input-aware idempotency in the workflow store. The
	// generic response cache is keyed only by Idempotency-Key and would replay a
	// prior response for a different input before that conflict can be detected.
	mux.HandleFunc("POST /v1/apps/{slug}/workflows/{name}/runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createWorkflowRun))))
	mux.HandleFunc("POST /v1/apps/{slug}/workflows/{name}/agent-sessions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.workflowAgentSession))))
	mux.HandleFunc("GET /v1/apps/{slug}/session-agents", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.workflowAgentSession))))
	// Session lists (/workflows/{name}/agent-sessions) overlap run-start
	// lookups (/workflows/run-starts/{name}) and stored workflow reads
	// (/workflows/stored/{name}), which ServeMux rejects at registration.
	// Dispatch the two-segment reads here; the literal namespaces win, so a
	// workflow named run-starts or stored cannot list sessions by this path.
	listAgentSessions := s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.workflowAgentSession)))
	lookupRunStart := s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.lookupWorkflowRunStart)))
	getStoredWorkflow := s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.storedWorkflowScope(true)(s.getStoredWorkflow))))
	mux.HandleFunc("/v1/apps/{slug}/workflows/{workflow}/{child}", func(w http.ResponseWriter, r *http.Request) {
		first, child := r.PathValue("workflow"), r.PathValue("child")
		isRead := r.Method == http.MethodGet || r.Method == http.MethodHead
		var allow string
		switch {
		case first == "run-starts":
			if isRead {
				r.SetPathValue("name", child)
				r.Pattern = "GET /v1/apps/{slug}/workflows/run-starts/{name}"
				lookupRunStart(w, r)
				return
			}
			allow = "GET, HEAD"
		case first == "stored":
			if isRead {
				r.SetPathValue("name", child)
				r.Pattern = "GET /v1/apps/{slug}/workflows/stored/{name}"
				getStoredWorkflow(w, r)
				return
			}
			allow = "DELETE, GET, HEAD, PUT"
		case first == "schedules" && child == "occurrences":
			allow = "GET, HEAD"
		case first == "schedules" && (child == "occurrences:replay" || child == "occurrences:replay-preview"):
			allow = "POST"
		case child == "agent-sessions":
			if isRead {
				r.SetPathValue("name", first)
				r.Pattern = "GET /v1/apps/{slug}/workflows/{name}/agent-sessions"
				listAgentSessions(w, r)
				return
			}
			allow = "GET, HEAD, POST"
		case child == "runs":
			allow = "POST"
		default:
			r.Pattern = ""
			http.NotFound(w, r)
			return
		}
		r.Pattern = ""
		w.Header().Set("Allow", allow)
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
	})
	// Deeper session routes (/workflows/{name}/agent-sessions/{session}/...)
	// partly overlap literal namespaces such as
	// /workflows/stored/{name}/live-verifications, which ServeMux also
	// rejects. This method-less catch-all is less specific than every
	// registered route under /workflows/{a}/{b}/..., so those still win; it
	// serves session paths itself and answers 404 or 405 for the rest, as
	// the mux would have.
	readSession := s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.workflowAgentSession)))
	writeSession := s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.workflowAgentSession)))
	const deepWorkflowPattern = "/v1/apps/{slug}/workflows/{workflow}/{child}/{rest...}"
	mux.HandleFunc(deepWorkflowPattern, func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("child") == "agent-sessions" && serveAgentSessionRoute(w, r, readSession, writeSession) {
			return
		}
		r.Pattern = ""
		muxFallthrough(w, r, mux, deepWorkflowPattern)
	})
	mux.HandleFunc("POST /v1/account/platform-tenants/{tenant_id}/apps/{slug}/workflows/{name}/runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createTenantWorkflowRun))))
	mux.HandleFunc("POST /v1/platform-tenant-self/apps/{slug}/workflows/{name}/runs", s.authLimited(s.requireScope(api.ScopePlatformTenantInvocationsManage)(s.createPlatformTenantSelfWorkflowRun)))
	mux.HandleFunc("GET /v1/platform-tenant-self/workflows/runs/{id}", s.authLimited(s.requireScope(api.ScopePlatformTenantInvocationsRead)(s.getPlatformTenantSelfWorkflowRun)))
	mux.HandleFunc("GET /v1/platform-tenant-self/workflows/runs/{id}/diagnostics", s.authLimited(s.requireScope(api.ScopePlatformTenantInvocationsRead)(s.getPlatformTenantSelfWorkflowRunDiagnostics)))
	mux.HandleFunc("POST /v1/platform-tenant-self/workflows/runs/{id}/cancel", s.authLimited(s.requireScope(api.ScopePlatformTenantInvocationsManage)(s.idempotent(s.cancelPlatformTenantSelfWorkflowRun))))
	mux.HandleFunc("POST /v1/platform-tenant-self/workflows/runs/{id}/resume", s.authLimited(s.requireScope(api.ScopePlatformTenantInvocationsManage)(s.idempotent(s.resumePlatformTenantSelfWorkflowRun))))
	mux.HandleFunc("GET /v1/platform-tenant-self/workflows/runs/{id}/callbacks", s.authLimited(s.requireScope(api.ScopePlatformTenantInvocationsRead)(s.listPlatformTenantSelfWorkflowCallbacks)))
	mux.HandleFunc("POST /v1/platform-tenant-self/workflows/runs/{id}/callbacks/{callback_id}", s.authLimited(s.requireScope(api.ScopePlatformTenantInvocationsManage)(s.completePlatformTenantSelfWorkflowCallback)))
	mux.HandleFunc("POST /v1/platform-tenant-self/workflows/runs/{id}/events", s.authLimited(s.requireScope(api.ScopePlatformTenantInvocationsManage)(s.idempotent(s.injectPlatformTenantSelfWorkflowEvent))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflows/runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listWorkflowRuns))))
	mux.HandleFunc("POST /v1/apps/{slug}/workflows/runs:cancel-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.previewUnstartedWorkflowRunCancellations))))
	mux.HandleFunc("POST /v1/apps/{slug}/workflows/runs:cancel-queued", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.cancelUnstartedWorkflowRuns))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflows/stored:publish-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getStoredWorkflowPublishPolicy))))
	mux.HandleFunc("PUT /v1/apps/{slug}/workflows/stored:publish-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.setStoredWorkflowPublishPolicy))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflows/stored/{name}/live-verifications", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.storedWorkflowScope(false)(s.listStoredWorkflowLiveVerifications)))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflows/stored/{name}/live-suites", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.storedWorkflowScope(false)(s.listStoredWorkflowLiveSuites)))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflows/stored/{name}/live-suites/{suite_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.storedWorkflowScope(false)(s.getStoredWorkflowLiveSuite)))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflows/stored/{name}/live-baselines", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.storedWorkflowScope(false)(s.listStoredWorkflowLiveBaselines)))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflows/stored/{name}/live-baselines/{baseline}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.storedWorkflowScope(false)(s.getStoredWorkflowLiveBaseline)))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflows/stored/{name}/live-baselines/{baseline}/history", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.storedWorkflowScope(false)(s.getStoredWorkflowLiveBaselineHistory)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/workflows/stored/{name}/live-baselines/{baseline}/promotions/{promotion_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.storedWorkflowScope(false)(s.promoteStoredWorkflowLiveBaseline))))))
	mux.HandleFunc("PUT /v1/apps/{slug}/workflows/stored/{name}/live-baselines/{baseline}/retirements/{retirement_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.storedWorkflowScope(false)(s.retireStoredWorkflowLiveBaseline))))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflows/stored/{name}/live-suites/{suite_id}/compare/{baseline_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.storedWorkflowScope(false)(s.compareStoredWorkflowLiveSuites)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/workflows/stored/{name}/live-suites/{suite_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.storedWorkflowScope(false)(s.saveStoredWorkflowLiveSuite))))))
	mux.HandleFunc("POST /v1/apps/{slug}/workflows/stored/{name}/live-suites/{suite_id}/start", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.storedWorkflowScope(false)(s.startStoredWorkflowLiveSuite))))))
	mux.HandleFunc("POST /v1/apps/{slug}/workflows/stored/{name}/live-suites/{suite_id}/advance", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.storedWorkflowScope(false)(s.advanceStoredWorkflowLiveSuite))))))
	mux.HandleFunc("POST /v1/apps/{slug}/workflows/stored/{name}/live-verifications", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.storedWorkflowScope(false)(s.startStoredWorkflowLiveVerification))))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflows/stored/{name}/live-verifications/{run_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.storedWorkflowScope(false)(s.getStoredWorkflowLiveVerification)))))
	mux.HandleFunc("POST /v1/apps/{slug}/workflows/stored/{name}/live-verifications/{run_id}/check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.storedWorkflowScope(false)(s.checkStoredWorkflowLiveVerification))))))
	mux.HandleFunc("PUT /v1/apps/{slug}/workflows/stored/{name}/tests", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.storedWorkflowScope(false)(s.saveStoredWorkflowTestSuite)))))
	mux.HandleFunc("POST /v1/apps/{slug}/workflows/stored/{name}/tests/run", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.storedWorkflowScope(false)(s.runStoredWorkflowTests)))))
	mux.HandleFunc("POST /v1/apps/{slug}/workflows/stored/{name}/publish-check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.storedWorkflowScope(false)(s.checkStoredWorkflowPublication)))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflows/stored", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.storedWorkflowScope(true)(s.listStoredWorkflows)))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflows/stored/{name}/failure-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.storedWorkflowScope(false)(s.getStoredWorkflowFailurePolicy)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/workflows/stored/{name}/failure-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.storedWorkflowScope(false)(s.setStoredWorkflowFailurePolicy)))))
	mux.HandleFunc("POST /v1/apps/{slug}/workflows/stored/{name}/failure-policy/resume", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.storedWorkflowScope(false)(s.resumeStoredWorkflowFailurePause)))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflows/stored/{name}/health", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.storedWorkflowScope(false)(s.getStoredWorkflowHealth)))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflows/stored/{name}/revisions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.storedWorkflowScope(true)(s.listStoredWorkflowRevisions)))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflows/stored/{name}/revisions/{version}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.storedWorkflowScope(true)(s.getStoredWorkflowRevision)))))
	mux.HandleFunc("POST /v1/apps/{slug}/workflows/stored/{name}/revisions/{version}/restore", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.storedWorkflowScope(false)(s.restoreStoredWorkflowRevision))))))
	mux.HandleFunc("PUT /v1/apps/{slug}/workflows/stored/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.storedWorkflowScope(true)(s.saveStoredWorkflowDraft)))))
	mux.HandleFunc("POST /v1/apps/{slug}/workflows/stored/{name}/publish", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.storedWorkflowScope(true)(s.publishStoredWorkflow))))))
	mux.HandleFunc("PUT /v1/apps/{slug}/workflows/stored/{name}/enabled", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.storedWorkflowScope(true)(s.setStoredWorkflowEnabled)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/workflows/stored/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.storedWorkflowScope(true)(s.deleteStoredWorkflow)))))
	mux.HandleFunc("POST /v1/apps/{slug}/workflows/stored:simulate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.simulateStoredWorkflow))))
	mux.HandleFunc("POST /v1/apps/{slug}/workflows/stored:validate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.validateStoredWorkflow))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflows/schedules", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listWorkflowSchedules))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflows/schedules/{name}/preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.previewWorkflowSchedule))))
	mux.HandleFunc("GET /v1/apps/{slug}/workflows/schedules/occurrences", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listWorkflowScheduleOccurrences))))
	mux.HandleFunc("POST /v1/apps/{slug}/workflows/schedules/occurrences:replay-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.previewWorkflowScheduleReplays))))
	mux.HandleFunc("POST /v1/apps/{slug}/workflows/schedules/occurrences:replay", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.replayWorkflowScheduleOccurrences))))
	mux.HandleFunc("GET /v1/workflows/runs/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getWorkflowRun))))
	mux.HandleFunc("GET /v1/workflows/runs/{id}/diagnostics", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getWorkflowRunDiagnostics))))
	mux.HandleFunc("GET /v1/workflows/runs/{id}/steps", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listWorkflowSteps))))
	mux.HandleFunc("GET /v1/workflows/runs/{id}/steps/{step}/attempts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listWorkflowStepAttempts))))
	mux.HandleFunc("POST /v1/workflows/runs/{id}/steps/{step}/retry", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.retryWorkflowStep)))))
	mux.HandleFunc("GET /v1/workflows/runs/{id}/callbacks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listWorkflowCallbacks))))
	mux.HandleFunc("POST /v1/workflows/runs/{id}/callbacks/{callback_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.completeWorkflowCallback))))
	mux.HandleFunc("PUT /v1/workflows/runs/{id}/callbacks/{callback_id}/webhook-binding", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putWorkflowCallbackWebhookBinding))))
	mux.HandleFunc("GET /v1/workflows/runs/{id}/callbacks/{callback_id}/webhook-binding", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getWorkflowCallbackWebhookBinding))))
	mux.HandleFunc("DELETE /v1/workflows/runs/{id}/callbacks/{callback_id}/webhook-binding", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteWorkflowCallbackWebhookBinding))))
	mux.HandleFunc("POST /v1/workflows/runs/{id}/events", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.injectWorkflowEvent)))))
	mux.HandleFunc("POST /v1/workflows/runs/{id}/resume", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.resumeWorkflowRun)))))
	mux.HandleFunc("GET /v1/workflows/runs/{id}/resumes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listWorkflowResumes))))
	mux.HandleFunc("POST /v1/workflows/runs/{id}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.cancelWorkflowRun)))))
	mux.HandleFunc("PATCH /v1/triggers/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateTrigger))))
	mux.HandleFunc("GET /v1/triggers/{id}/work-binding", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getTriggerWorkBinding))))
	mux.HandleFunc("PUT /v1/triggers/{id}/work-binding", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.putTriggerWorkBinding)))))
	mux.HandleFunc("DELETE /v1/triggers/{id}/work-binding", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteTriggerWorkBinding))))
	mux.HandleFunc("DELETE /v1/triggers/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteTrigger))))
	mux.HandleFunc("POST /v1/triggers/{id}/pause", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.pauseTrigger))))
	mux.HandleFunc("POST /v1/triggers/{id}/resume", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.resumeTrigger))))
	mux.HandleFunc("GET /v1/triggers/{id}/records", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listTriggerRecords))))
	mux.HandleFunc("POST /v1/triggers/{id}/records/{rid}/retry", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.retryTriggerRecord))))
	mux.HandleFunc("POST /v1/triggers/{id}/records/{rid}/drop", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.dropTriggerRecord))))
	mux.HandleFunc("GET /v1/triggers/{id}/dlq", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listTriggerDeadLetter))))
	mux.HandleFunc("GET /v1/triggers/{id}/metrics", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getTriggerMetrics))))
	// Batch-create (POST /v1/triggers:batch_create) accepts an inline
	// gregale.yaml blob. Distinct route path (":batch_create" suffix,
	// not /v1/triggers/{id} with wildcard id) so the mux pattern
	// matcher doesn't conflict with the {id} getTrigger route.
	mux.HandleFunc("POST /v1/triggers:batch_create", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.batchCreateTrigger)))))

	// Projects (ADR-050, Phase 3). Two routes — /scan is dry-run
	// (no writes), / is the transactional apply. Both are deploy-
	// write scoped; / is wrapped in s.idempotent so retries are
	// safe. The middleware order is the same as POST /v1/crons so
	// a Free plan customer gets the same 402/403 surfaces for
	// over-quota on /apply.
	mux.HandleFunc("POST /v1/projects/scan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.scanProject))))
	mux.HandleFunc("POST /v1/projects/scan/source-ref", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.scanProjectSourceRef))))
	mux.HandleFunc("GET /v1/project-submissions/{attempt_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.getProjectSubmission))))
	mux.HandleFunc("POST /v1/project-submissions/{attempt_id}/{action}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.controlProjectRelease))))
	mux.HandleFunc("POST /v1/projects/safe-deploy", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.safeProjectApplySubmission)))))
	mux.HandleFunc("POST /v1/project-migrations", s.authLimited(s.requireMFA(s.requireVerifiedEmail(s.requireScope(api.ScopesDeployWriteSurface...)(s.createProjectMigration)))))
	mux.HandleFunc("GET /v1/project-migrations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listProjectMigrations))))
	mux.HandleFunc("GET /v1/project-migrations/{migration}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProjectMigration))))
	mux.HandleFunc("POST /v1/project-migrations/{migration}/resume", s.authLimited(s.requireMFA(s.requireVerifiedEmail(s.requireScope(api.ScopesDeployWriteSurface...)(s.resumeProjectMigration)))))
	mux.HandleFunc("POST /v1/projects/apply-plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.applyCachedProjectPlan))))))
	mux.HandleFunc("POST /v1/projects", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.projectApplySubmission)))))
	mux.HandleFunc("POST /v1/projects/create", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.createProject))))))
	s.registerOrganizationProjectRoutes(mux)
	s.registerSecretGroupRoutes(mux)
	s.registerSecretSyncRoutes(mux)
	s.registerSecretRotationRoutes(mux)
	mux.HandleFunc("GET /v1/projects", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listProjects))))
	mux.HandleFunc("POST /v1/projects/{slug}/release-secrets", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(s.stageProjectReleaseSecrets))))
	mux.HandleFunc("GET /v1/projects/{slug}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProject))))
	mux.HandleFunc("GET /v1/projects/{slug}/rollbacks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listProjectRollbacks))))
	mux.HandleFunc("GET /v1/projects/{slug}/rollbacks/preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.previewProjectRollback))))
	mux.HandleFunc("GET /v1/projects/{slug}/rollbacks/targets", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listProjectRollbackTargets))))
	mux.HandleFunc("POST /v1/projects/{slug}/rollbacks/targets/{deploy}/protection", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.protectProjectRollbackDeploy))))
	mux.HandleFunc("POST /v1/projects/{slug}/rollbacks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.startProjectRollback))))
	mux.HandleFunc("GET /v1/projects/{slug}/rollbacks/{operation}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProjectRollback))))
	mux.HandleFunc("POST /v1/projects/{slug}/rollbacks/{operation}/resume", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.resumeProjectRollback))))
	mux.HandleFunc("GET /v1/projects/{slug}/rollbacks/{operation}/resume/preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.previewProjectRollbackResume))))
	mux.HandleFunc("POST /v1/projects/{slug}/rollbacks/{operation}/pause", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.pauseProjectRollback))))
	mux.HandleFunc("POST /v1/projects/{slug}/rollbacks/{operation}/undo", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.undoProjectRollback))))
	mux.HandleFunc("GET /v1/projects/{slug}/rollbacks/{operation}/undo/preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.previewProjectRollbackUndo))))
	mux.HandleFunc("POST /v1/projects/{slug}/deployment-readiness", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.checkProjectDeployment))))
	mux.HandleFunc("PATCH /v1/projects/{slug}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateProject))))
	mux.HandleFunc("POST /v1/projects/{slug}/apps", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.addAppToProject)))))
	mux.HandleFunc("POST /v1/apps/{slug}/environments/{environment}/stop", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.stopAppScope))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listProjectEnvironments))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.createProjectEnvironment))))))
	mux.HandleFunc("POST /v1/projects/{slug}/environment-clones", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.createFullProjectEnvironmentClone))))))
	mux.HandleFunc("GET /v1/projects/{slug}/environment-clones/{clone}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProjectEnvironmentCloneOperation))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProjectEnvironment))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/branches", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.createProjectEnvironmentBranch))))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/branches", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listProjectEnvironmentBranches))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/branch", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProjectEnvironmentBranch))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/branch/extend", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.extendProjectEnvironmentBranch))))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/branch/reset", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.resetProjectEnvironmentBranch))))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/releases", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProjectEnvironmentReleases))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/qualifications", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentQualifySurface...)(s.idempotent(s.createProjectEnvironmentQualification)))))
	// Changes held in a protected environment (ADR-20261205155648).
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/changes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.listEnvironmentChanges))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/changes/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.getEnvironmentChange))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/changes/{id}/approve", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.approveEnvironmentChange))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/changes/{id}/reject", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.rejectEnvironmentChange))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/release-sets", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listProjectReleaseSets))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/release-sets/active", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getActiveProjectReleaseSet))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/release-sets/{release}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProjectReleaseSet))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/release-sets/activations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listProjectReleaseActivations))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/release-sets/activations/{activation}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProjectReleaseActivationDiff))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/release-sets/staging", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.stageCheckedProjectRelease))))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/release-sets/staging/{stage}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProjectReleaseStage))))
	mux.HandleFunc("DELETE /v1/projects/{slug}/environments/{environment}/release-sets/staging/{stage}", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.cancelProjectReleaseStage))))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/release-sets/prepare-deactivation", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.prepareCheckedProjectDeactivation)))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/release-sets/deactivate", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.deactivateCheckedProjectRelease))))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/release-sets/prepare-rollback", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.prepareCheckedProjectRollback)))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/release-sets/rollback", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.rollbackCheckedProjectRelease))))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs/{run}/diagnostics", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProjectBindingVerificationRunDiagnostics))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs/review", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.reviewProjectBindingVerification))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listProjectBindingVerificationRuns))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.createProjectBindingVerificationRun))))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs/{run}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.handleProjectBindingVerificationRun))))
	mux.HandleFunc("DELETE /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs/{run}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.handleProjectBindingVerificationRun))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs/{run}/resume", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.resumeProjectBindingVerificationRun))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/release-sets/verification-runs/{run}/complete", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.completeProjectBindingVerificationRun))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/release-sets/prepare", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.prepareCheckedProjectRelease)))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/release-sets/activate", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.activateCheckedProjectRelease))))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/release-sets/start", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.planProjectReleaseStart))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/release-sets/start", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.startProjectRelease))))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/release-sets", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.publishProjectReleaseSet))))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/state", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.getProjectEnvironmentState))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/gitops", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.getEnvironmentGitOps))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/gitops/source", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.createEnvironmentGitSource))))))
	mux.HandleFunc("PATCH /v1/projects/{slug}/environments/{environment}/gitops/source", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.updateEnvironmentGitSource))))))
	mux.HandleFunc("DELETE /v1/projects/{slug}/environments/{environment}/gitops/source", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.detachEnvironmentGitSource))))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/gitops/source/rebind", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.rebindEnvironmentGitSource))))))
	mux.HandleFunc("PUT /v1/environment-field-ownership", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.claimEnvironmentFieldOwnership))))))
	mux.HandleFunc("DELETE /v1/environment-field-ownership", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.releaseEnvironmentFieldOwnership))))))

	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/gitops/revisions/preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.previewEnvironmentGitRevision))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/gitops/plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.previewEnvironmentGitPlan))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/gitops/promotion-plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.previewEnvironmentGitPromotion))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/gitops/releases", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.listEnvironmentGitReleases))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/gitops/rollback-plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.previewEnvironmentGitRollback))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/gitops/revisions/approve", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.approveEnvironmentGitRevision))))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/gitops/adoption-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.previewEnvironmentGitOpsAdoption))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/gitops/adopt", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.adoptEnvironmentGitOps))))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/gitops/overrides", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.createEnvironmentGitOpsOverride))))))
	mux.HandleFunc("DELETE /v1/projects/{slug}/environments/{environment}/gitops/overrides", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.removeEnvironmentGitOpsOverride))))))
	mux.HandleFunc("PUT /v1/projects/{slug}/environments/{environment}/workloads/{workload}/routes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.updateProjectEnvironmentRoutes)))))
	mux.HandleFunc("PUT /v1/projects/{slug}/environments/{environment}/workloads/{workload}/policies", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.updateProjectEnvironmentPolicies)))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/workloads/{workload}/queue-bindings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.getProjectEnvironmentQueueBindings))))
	mux.HandleFunc("PUT /v1/projects/{slug}/environments/{environment}/workloads/{workload}/queue-bindings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.replaceProjectEnvironmentQueueBindings))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/diff", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.diffProjectEnvironment))))
	mux.HandleFunc("PATCH /v1/projects/{slug}/environments/{environment}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateProjectEnvironment))))
	mux.HandleFunc("DELETE /v1/projects/{slug}/environments/{environment}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.deleteProjectEnvironment)))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/config", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProjectEnvironmentConfig))))
	mux.HandleFunc("PUT /v1/projects/{slug}/environments/{environment}/config", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.updateProjectEnvironmentConfig)))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/config/diff", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.diffProjectEnvironmentConfig))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/config/versions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listProjectEnvironmentConfigVersions))))
	// ADR-1139: secrets shared by every service of a project environment.
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/secrets", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.projectSecrets().List))))
	mux.HandleFunc("PUT /v1/projects/{slug}/environments/{environment}/secrets/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(s.projectSecrets().Set))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/secrets/{key}/rotate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(s.projectSecrets().Rotate))))
	mux.HandleFunc("DELETE /v1/projects/{slug}/environments/{environment}/secrets/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(s.projectSecrets().Delete))))
	mux.HandleFunc("DELETE /v1/projects/{slug}/environments/{environment}/secrets/{key}/versions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(s.projectSecrets().PurgeHistory))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/promotion-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.previewProjectEnvironmentPromotionSecrets))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/promotion-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.previewProjectEnvironmentPromotion))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/backup-refreshes/plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireScope(api.ScopeAdmin, api.ScopeStorageWrite, api.ScopeStorageManage)(s.planProjectEnvironmentBackupBatch))))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/backup-refreshes/{batch_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireScope(api.ScopeAdmin, api.ScopeStorageWrite, api.ScopeStorageManage)(s.getProjectEnvironmentBackupBatch))))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/backup-refreshes/{batch_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireScope(api.ScopeAdmin, api.ScopeStorageWrite, api.ScopeStorageManage)(s.requireVerifiedEmail(s.advanceProjectEnvironmentBackupBatch)))))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/backup-check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.getProjectEnvironmentBackupCheck))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/postgres-query-capture", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.postgresPromotionCapturePolicy)))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/postgres-query-capture/preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.previewPostgresPromotionQueryAlert)))))
	mux.HandleFunc("PUT /v1/projects/{slug}/environments/{environment}/postgres-query-capture", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireVerifiedEmail(s.postgresPromotionCapturePolicy))))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/backup-schedule-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.previewProjectEnvironmentBackupSchedule))))
	mux.HandleFunc("GET /v1/projects/{slug}/backup-schedule-impact", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.previewProjectBackupScheduleImpact))))
	mux.HandleFunc("GET /v1/projects/{slug}/backup-schedule-recommendations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.recommendProjectBackupSchedule))))
	mux.HandleFunc("POST /v1/projects/{slug}/backup-schedule-changes/plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireScope(api.ScopeAdmin, api.ScopeStorageWrite, api.ScopeStorageManage)(s.planProjectBackupScheduleChange))))))
	mux.HandleFunc("POST /v1/projects/{slug}/backup-schedule-changes/{plan_id}/apply", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.requireScope(api.ScopesManagedPostgresManageSurface...)(s.requireScope(api.ScopeAdmin, api.ScopeStorageWrite, api.ScopeStorageManage)(s.requireVerifiedEmail(s.applyProjectBackupScheduleChange)))))))
	mux.HandleFunc("GET /v1/projects/{slug}/backup-schedule-changes/{plan_id}/first-run", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.getProjectBackupScheduleFirstRun))))
	mux.HandleFunc("GET /v1/projects/{slug}/backup-schedule-changes/{plan_id}/recovery-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.previewProjectBackupScheduleRecovery))))
	mux.HandleFunc("GET /v1/projects/{slug}/backup-schedule-changes/{plan_id}/recovery-status", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.getProjectBackupScheduleRecoveryStatus))))
	mux.HandleFunc("POST /v1/projects/{slug}/backup-schedule-changes/{plan_id}/recovery/{operation_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.startProjectBackupScheduleRecovery))))
	mux.HandleFunc("GET /v1/projects/{slug}/backup-schedule-changes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.listProjectBackupScheduleHistory))))
	mux.HandleFunc("GET /v1/projects/{slug}/backup-schedule-issues", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.listProjectBackupScheduleIssues))))
	mux.HandleFunc("GET /v1/projects/environments/backup-alerts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.listProjectEnvironmentBackupAlerts))))
	mux.HandleFunc("GET /v1/projects/environments/backup-coverage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.listProjectEnvironmentBackupCoverage))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/approvals", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.approveProjectEnvironment)))))
	// Review minting does not use the plaintext idempotency response cache:
	// the private polling secret lives only in the bridge's encrypted journal.
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/approval-requests", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requestBrowserPromotionApproval))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/approval-requests/exchange", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.exchangeBrowserPromotionApproval))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/approvals/{approval}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProjectEnvironmentApprovalStatus))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/promote", s.authVerifiedLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.promoteProjectEnvironment))))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/rollback-attempts/{attempt_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getEnvironmentRollbackReceipt))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/promotion-attempts/{attempt_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getEnvironmentPromotionReceipt))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/postgres-timeline", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getPostgresPromotionTimeline)))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/postgres-verification", s.authLimited(s.requireMFA(s.requireScope(api.ScopesProjectEnvironmentReadSurface...)(s.requireScope(api.ScopesManagedPostgresReadSurface...)(s.getPostgresPromotionVerification)))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/promotions/{promotion}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProjectEnvironmentPromotionStatus))))
	mux.HandleFunc("GET /v1/projects/{slug}/environments/{environment}/promotions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listProjectEnvironmentPromotions))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/recover-migration", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.recoverProjectPromotionMigration)))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/{action}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.controlProjectPromotion)))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/rollback", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.rollbackProjectEnvironmentPromotion)))))
	mux.HandleFunc("POST /v1/projects/{slug}/environments/{environment}/promotions/{promotion}/resume", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.resumeProjectEnvironmentPromotion)))))
	mux.HandleFunc("GET /v1/projects/{slug}/delete-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.previewDeleteProject))))
	mux.HandleFunc("DELETE /v1/projects/{slug}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteProject))))

	// ADR-124 code-review fix #2 — operator escape hatch. The
	// CLI's `gregale deployments exclude clear --slug=NAME
	// --project-slug=SLUG` calls this when a persisted exclusion
	// is stale (the workload was renamed or deleted in a future
	// commit) and blocking deploys via exclude_unknown_slug.
	// Idempotent at the store level — DELETE on no row returns
	// 404 with code="scope_exclusion_not_found" so the CLI can
	// render "already clear" instead of a hard error. Requires
	// deploy:write because mutating the persisted exclusion set
	// changes which workloads auto-exclude on subsequent
	// deploys.
	mux.HandleFunc("DELETE /v1/projects/{slug}/exclusions/{slug2}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteDeploymentScopeExclusion))))

	// Alert rules (ADR-045 / issue #396 PR 3).
	// CRUD surface under /v1/apps/{slug}/alerts. The rotate-secret
	// action verb is the literal `/rotate-secret` segment (Go 1.22+
	// mux wildcard ends at `}` so a colon-form verb would panic —
	// same precedent as the queues/{id}/ack block at line 642).
	// Plan-tier gate (Free→402) lives inside createAlertRule /
	// listAlertRules so a Free customer posting to a non-existent
	// slug gets a clean 402, not a 404 that would leak the slug
	// (PR review finding F4).
	mux.HandleFunc("GET /v1/apps/{slug}/alert-rollbacks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAlertRollbacks))))
	mux.HandleFunc("GET /v1/apps/{slug}/alert-rollbacks/{fire}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAlertRollback))))
	mux.HandleFunc("GET /v1/apps/{slug}/alerts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAlertRules))))
	mux.HandleFunc("GET /v1/apps/{slug}/alerts/anomaly-preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.previewAlertAnomaly))))
	mux.HandleFunc("POST /v1/apps/{slug}/alerts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createAlertRule)))))
	// ADR-749: account-level alert notification channels. Writes carry the
	// same MFA requirement as alert rules: both hold sealed destinations.
	mux.HandleFunc("GET /v1/notification-channels", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listNotificationChannels))))
	mux.HandleFunc("POST /v1/notification-channels", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createNotificationChannel)))))
	mux.HandleFunc("GET /v1/notification-channels/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getNotificationChannel))))
	mux.HandleFunc("PATCH /v1/notification-channels/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateNotificationChannel))))
	mux.HandleFunc("DELETE /v1/notification-channels/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteNotificationChannel))))
	mux.HandleFunc("POST /v1/notification-channels/{id}/test", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.testNotificationChannel))))
	mux.HandleFunc("GET /v1/apps/{slug}/alerts/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAlertRule))))
	// ADR-123 PR-D: listAlertRuleDeliveries — operator pane for
	// recent alert_deliveries rows. ?include_test=true toggles the
	// IsTest discriminator (default false; production-only rows).
	// Same auth scope as getAlertRule so a customer cannot probe
	// another account's ledger by guessing rule IDs.
	mux.HandleFunc("GET /v1/apps/{slug}/alerts/{id}/deliveries", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAlertRuleDeliveries))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/alerts/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateAlertRule))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/alerts/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteAlertRule))))
	mux.HandleFunc("POST /v1/apps/{slug}/alerts/{id}/rotate-secret", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.rotateAlertRuleSecret))))

	// Alert presets (ADR-123 / issue #1233). Catalog R/O for
	// customers; instantiate-from-preset reuses the alert-rules
	// create path (handlers_alert_presets.go). The enable route
	// is idempotent so SDK retries are safe — the duplicate POST
	// returns 409 "Preset already enabled" so the caller can
	// branch on a stale POST without silently no-op'ing. Plan-tier
	// gate (catalog row's minimum_plan → 402) and disabled-row
	// gate (enabled_in_catalog=false → 400 alert_preset_disabled)
	// both fire BEFORE loadApp for the same slug-leak reason
	// createAlertRule gates on the per-plan cap (PR review F4).
	mux.HandleFunc("GET /v1/alert-presets", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAlertPresets))))
	mux.HandleFunc("POST /v1/apps/{slug}/alert-presets/{name}/enable", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.enableAlertPreset)))))
	// Issue #1233 / ADR-123 PR-C commit 2 — "Send test alert" button.
	// Same auth chain as /enable (authLimited → requireMFA → requireScope)
	// but NOT wrapped in `idempotent` because every POST is a fresh
	// dispatch attempt with a fresh delivery_id (replay safety: a
	// client retry that hits idempotent's de-dup table would mask
	// the legitimate second test fire). The 404-on-no-rule gate runs
	// first inside the handler so a stale POST to a card the customer
	// removed still returns a clean 404, not a 5xx.
	mux.HandleFunc("POST /v1/apps/{slug}/alert-presets/{name}/test", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.sendTestAlertPreset))))

	// Edge rules (ADR-089, planned). Customer-facing resource that
	// runs in pkg/gateway BEFORE host→app resolution. Mirrors the
	// alert-rules decorator chain: authLimited → requireMFA →
	// requireScope (read|deploy-write); POST is also wrapped in
	// idempotent so SDK retries are safe. Plan-kind gate
	// (jwt|ip → 402) and per-app quota (402) live inside
	// createEdgeRule so a Free customer posting to a non-existent
	// slug still gets a clean 402, not a 404 slug leak (same
	// pattern as createAlertRule). The two list routes cover the
	// two read surfaces: account-wide overview for the dashboard
	// pane, app-scoped for the per-app config view.
	mux.HandleFunc("GET /v1/edge-rules", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.edgeRules.ListEdgeRules))))
	mux.HandleFunc("GET /v1/apps/{slug}/edge-rules", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.edgeRules.ListEdgeRulesForApp))))
	mux.HandleFunc("POST /v1/apps/{slug}/edge-rules", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.edgeRules.CreateEdgeRule)))))
	mux.HandleFunc("POST /v1/apps/{slug}/edge-rules/{id}/cache-check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.checkEdgeRuleCache)))))
	mux.HandleFunc("POST /v1/apps/{slug}/edge-rules/{id}/cache-inspect", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.inspectEdgeRuleCache))))
	mux.HandleFunc("GET /v1/apps/{slug}/cache-saved-checks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listCacheSavedChecks))))
	mux.HandleFunc("POST /v1/apps/{slug}/cache-saved-checks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createCacheSavedCheck)))))
	mux.HandleFunc("POST /v1/apps/{slug}/cache-saved-checks/{check_id}/run", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.runCacheSavedCheck))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/cache-saved-checks/{check_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.setCacheSavedCheckVersion))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/cache-saved-checks/{check_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteCacheSavedCheck))))
	mux.HandleFunc("POST /v1/apps/{slug}/edge-rules/{id}/cache-refresh", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createCacheRefresh)))))
	mux.HandleFunc("POST /v1/apps/{slug}/edge-rules/{id}/cache-refresh/{receipt_id}/recheck", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.recheckCacheRefresh))))
	mux.HandleFunc("POST /v1/apps/{slug}/edge-rules/{id}/cache-refresh/{receipt_id}/recheck-all", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.recheckAllCacheRefreshRoutes))))
	mux.HandleFunc("POST /v1/apps/{slug}/edge-rules/{id}/cache-refresh/{receipt_id}/save-check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.saveCacheRefreshCheck))))
	mux.HandleFunc("GET /v1/apps/{slug}/cache-refresh-plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getCacheDeployPlan))))
	mux.HandleFunc("PUT /v1/apps/{slug}/cache-refresh-plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.setCacheDeployPlan))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/cache-refresh-plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.setCacheWakeRefillPause))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{deployment}/cache-refresh", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getDeploymentCacheRefresh))))
	mux.HandleFunc("POST /v1/apps/{slug}/deployments/{deployment}/cache-refresh", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.retryDeploymentCacheRefresh)))))
	mux.HandleFunc("POST /v1/apps/{slug}/deployments/{deployment}/cache-preflight", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.checkDeploymentCache))))
	mux.HandleFunc("POST /v1/apps/{slug}/deployments/{deployment}/cache-preflight/start", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.startDeploymentCacheCandidate)))))
	mux.HandleFunc("POST /v1/apps/{slug}/deployments/{deployment}/cache-preflight/prepare", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.prepareDeploymentCache)))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{deployment}/cache-preflight/edge-readiness", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.getDeploymentCacheStaging))))
	// The version detail and cache-refresh receipt patterns overlap at
	// /edge-rules/versions/cache-refresh. Reserve the versions namespace here.
	getEdgeRuleVersion := s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.edgeRules.GetEdgeRuleSetVersion)))
	getCacheRefresh := s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getCacheRefresh)))
	mux.HandleFunc("/v1/apps/{slug}/edge-rules/{id}/{resource}", func(w http.ResponseWriter, r *http.Request) {
		resource := r.PathValue("resource")
		isRead := r.Method == http.MethodGet || r.Method == http.MethodHead
		var allow string
		switch {
		case r.PathValue("id") == "versions":
			if isRead {
				r.SetPathValue("version", resource)
				r.Pattern = "GET /v1/apps/{slug}/edge-rules/versions/{version}"
				getEdgeRuleVersion(w, r)
				return
			}
			allow = "GET, HEAD"
		case resource == "cache-refresh":
			if isRead {
				r.Pattern = "GET /v1/apps/{slug}/edge-rules/{id}/cache-refresh"
				getCacheRefresh(w, r)
				return
			}
			allow = "GET, HEAD, POST"
		case resource == "cache-check" || resource == "cache-inspect":
			allow = "POST"
		default:
			r.Pattern = ""
			http.NotFound(w, r)
			return
		}
		r.Pattern = ""
		w.Header().Set("Allow", allow)
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
	})
	mux.HandleFunc("GET /v1/edge-rules/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.edgeRules.GetEdgeRule))))
	mux.HandleFunc("PATCH /v1/edge-rules/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.edgeRules.UpdateEdgeRule))))
	mux.HandleFunc("DELETE /v1/edge-rules/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.edgeRules.DeleteEdgeRule))))
	// ADR-961 §2: rule-set versions and rollback.
	mux.HandleFunc("GET /v1/apps/{slug}/edge-rules/versions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.edgeRules.ListEdgeRuleSetVersions))))
	mux.HandleFunc("GET /v1/apps/{slug}/edge-rules/stats", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.edgeRules.GetEdgeRuleStats))))
	// ADR-20261020105000: protection recipes suggested from the app's own traffic.
	mux.HandleFunc("GET /v1/apps/{slug}/edge-rules/suggestions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.edgeRules.GetEdgeRuleSuggestions))))
	mux.HandleFunc("GET /v1/apps/{slug}/edge-rules/events", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.edgeRules.ListEdgeRuleEvents))))
	// ADR-831 amendment 13: the WAF false-positive review and one-step exclusions.
	mux.HandleFunc("GET /v1/apps/{slug}/edge-rules/waf-review", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.edgeRules.GetEdgeWAFReview))))
	mux.HandleFunc("GET /v1/apps/{slug}/edge-rules/waf-emergency", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.edgeRules.GetEdgeWAFEmergency))))
	mux.HandleFunc("PUT /v1/apps/{slug}/edge-rules/waf-emergency/{rule}/exclusion", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.edgeRules.ExcludeEdgeWAFEmergencyRule))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/edge-rules/waf-emergency/{rule}/exclusion", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.edgeRules.IncludeEdgeWAFEmergencyRule))))
	mux.HandleFunc("POST /v1/edge-rules/{id}/waf-exclusions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.edgeRules.UpdateEdgeWAFExclusions)))))
	// ADR-963 reusable edge-rule lists (account scope).
	mux.HandleFunc("GET /v1/edge-rule-lists", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.edgeRules.ListEdgeRuleLists))))
	mux.HandleFunc("POST /v1/edge-rule-lists", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.edgeRules.CreateEdgeRuleList)))))
	mux.HandleFunc("GET /v1/edge-rule-lists/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.edgeRules.GetEdgeRuleList))))
	mux.HandleFunc("PATCH /v1/edge-rule-lists/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.edgeRules.UpdateEdgeRuleList))))
	mux.HandleFunc("DELETE /v1/edge-rule-lists/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.edgeRules.DeleteEdgeRuleList))))
	mux.HandleFunc("POST /v1/apps/{slug}/edge-rules/rollback", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.edgeRules.RollbackEdgeRules)))))

	// Traffic mirroring (issue #72 / ADR-125 PR-A2). Six routes
	// under /v1/apps/{slug}/mirrors. The path is slug-scoped (not
	// deployment-id-scoped) so the IDOR guard is the cheaper
	// s.loadApp path — loadApp resolves to (app, true) only when
	// app.AccountID == acct.ID. The {id} segment is the mirror
	// rule's UUID; loadMirrorRuleIfOwned applies the second
	// cross-account check so a stolen API key cannot probe rule
	// existence across accounts. PR-A2 ships CRUD only; the
	// runtime mirror goroutine (PR-A3) listens on the
	// deployment_changed pg_notify channel for the kind="mirror"
	// discriminant.
	mux.HandleFunc("POST /v1/apps/{slug}/mirrors", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createMirrorRule))))
	mux.HandleFunc("GET /v1/apps/{slug}/mirrors", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listMirrorRules))))
	mux.HandleFunc("GET /v1/apps/{slug}/mirrors/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getMirrorRule))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/mirrors/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateMirrorRule))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/mirrors/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteMirrorRule))))
	mux.HandleFunc("GET /v1/apps/{slug}/mirrors/{id}/summary", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getMirrorRuleSummary))))
	mux.HandleFunc("POST /v1/apps/{slug}/mirrors/{id}/replay", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.replayMirrorRequests))))

	// CORS presets (issue #975 #4 / PR-B / ADR-129). The
	// account-wide + app-scoped read surface is a single
	// /v1/cors-presets endpoint with an optional app_id query
	// parameter; the per-id CRUD is the standard
	// GET/PATCH/DELETE shape. The create + patch + delete
	// paths go through CreateCorsPresetIfUnderQuota /
	// UpdateCorsPreset / DeleteCorsPreset on the Store; the
	// pgstore trigger fires pg_notify('cors_preset_changed',
	// account_id) after every write so the gatewayd-internal
	// listener reloads the affected account's preset overlay
	// (ADR-129 D4). The plan-tier gate fires INSIDE the
	// create handler (402 plan_cors_presets_not_allowed for
	// Free) so the gate precedes the loadStore call.
	mux.HandleFunc("GET /v1/cors-presets", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listCorsPresets))))
	mux.HandleFunc("POST /v1/cors-presets", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createCorsPreset)))))
	mux.HandleFunc("GET /v1/cors-presets/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getCorsPreset))))
	mux.HandleFunc("PATCH /v1/cors-presets/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.patchCorsPreset))))
	mux.HandleFunc("DELETE /v1/cors-presets/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteCorsPreset))))

	// Outbound webhooks (issue #476 / ADR-076). CRUD surface under
	// /v1/apps/{slug}/webhooks mirrors /v1/apps/{slug}/alerts: same
	// plan-tier gate (Free → 402 plan_webhooks_not_allowed), same
	// idempotent + authLimited wrapper, same secretbox.SealBytes
	// + masked-constant response shape. Two extra endpoints:
	// GET /deliveries (visibility) and POST /deliveries/{did}/retry
	// (manual DLQ escape hatch — issue #476 acceptance gate 4).
	mux.HandleFunc("GET /v1/apps/{slug}/webhooks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAppWebhooks))))
	mux.HandleFunc("POST /v1/apps/{slug}/webhooks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createAppWebhook)))))
	mux.HandleFunc("GET /v1/apps/{slug}/webhooks/{id}/realtime-channel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.ManageRealtimeChannelWebhook))))
	mux.HandleFunc("PUT /v1/apps/{slug}/webhooks/{id}/realtime-channel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ManageRealtimeChannelWebhook))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/webhooks/{id}/realtime-channel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ManageRealtimeChannelWebhook))))
	mux.HandleFunc("GET /v1/apps/{slug}/webhooks/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAppWebhook))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/webhooks/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateAppWebhook))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/webhooks/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteAppWebhook))))
	mux.HandleFunc("POST /v1/apps/{slug}/webhooks/{id}/rotate-secret", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.rotateAppWebhookSecret))))
	mux.HandleFunc("POST /v1/apps/{slug}/webhooks/{id}/rollout-outcomes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.subscribeAppWebhookToRolloutOutcomes))))
	mux.HandleFunc("POST /v1/apps/{slug}/webhooks/{id}/data-change-test", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.testAppWebhookDataChange))))
	mux.HandleFunc("GET /v1/apps/{slug}/webhooks/{id}/deliveries", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAppWebhookDeliveries))))
	mux.HandleFunc("GET /v1/apps/{slug}/webhooks/{id}/health", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAppWebhookDeliveryHealth))))
	mux.HandleFunc("GET /v1/apps/{slug}/webhooks/{id}/deliveries/{did}/attempts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAppWebhookDeliveryAttempts))))
	mux.HandleFunc("POST /v1/apps/{slug}/webhooks/{id}/deliveries/{did}/retry", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.retryAppWebhookDelivery))))
	// ADR-224: one account-owned release receiver covers current and future
	// apps. Public writes are enabled only after transactional fan-out landed.
	mux.HandleFunc("GET /v1/account/release-webhooks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAccountReleaseWebhooks))))
	mux.HandleFunc("POST /v1/account/release-webhooks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createAccountReleaseWebhook)))))
	mux.HandleFunc("GET /v1/account/release-webhooks/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAccountReleaseWebhook))))
	mux.HandleFunc("PATCH /v1/account/release-webhooks/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateAccountReleaseWebhook))))
	mux.HandleFunc("DELETE /v1/account/release-webhooks/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteAccountReleaseWebhook))))
	mux.HandleFunc("POST /v1/account/release-webhooks/{id}/rotate-secret", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.rotateAccountReleaseWebhookSecret))))
	mux.HandleFunc("GET /v1/account/release-webhooks/{id}/deliveries", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAccountReleaseWebhookDeliveries))))
	mux.HandleFunc("GET /v1/account/release-webhooks/{id}/health", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAccountReleaseWebhookDeliveryHealth))))
	mux.HandleFunc("GET /v1/account/release-webhooks/{id}/deliveries/{did}/attempts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAccountReleaseWebhookDeliveryAttempts))))
	mux.HandleFunc("POST /v1/account/release-webhooks/{id}/deliveries/{did}/retry", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.retryAccountReleaseWebhookDelivery))))
	mux.HandleFunc("POST /v1/apps/{slug}/outbox", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.deliverAppEvent)))))

	// Durable inbound webhooks. Configuration is authenticated, while the
	// provider-facing ingress route below is authenticated by the provider's
	// signature over the raw request body. The ingress handler returns 202 only
	// after the corresponding invocation row has committed.
	mux.HandleFunc("GET /v1/apps/{slug}/inbound-webhooks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listInboundWebhookEndpoints))))
	mux.HandleFunc("POST /v1/apps/{slug}/inbound-webhooks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createInboundWebhookEndpoint))))
	mux.HandleFunc("GET /v1/apps/{slug}/inbound-webhooks/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getInboundWebhookEndpoint))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/inbound-webhooks/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateInboundWebhookEndpoint))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/inbound-webhooks/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteInboundWebhookEndpoint))))

	// Queue bindings are the durable app-scoped contract consumed by push
	// workers and queue-depth autoscaling. The message ledger remains under
	// /queues/*; these routes manage only binding configuration.
	mux.HandleFunc("PUT /v1/apps/{slug}/queue-workload", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.configureQueueWorkload))))
	mux.HandleFunc("GET /v1/apps/{slug}/bindings/verification-runs/{run}/diagnostics", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getBindingVerificationRunDiagnostics))))
	mux.HandleFunc("POST /v1/apps/{slug}/bindings/verification-runs/review", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.reviewBindingVerification))))
	mux.HandleFunc("GET /v1/apps/{slug}/bindings/verification-runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listBindingVerificationRuns))))
	mux.HandleFunc("POST /v1/apps/{slug}/bindings/verification-runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.createBindingVerificationRun))))))
	mux.HandleFunc("GET /v1/apps/{slug}/bindings/verification-runs/{run}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getBindingVerificationRun))))
	mux.HandleFunc("POST /v1/apps/{slug}/bindings/verification-runs/{run}/resume", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.resumeBindingVerificationRun))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/bindings/verification-runs/{run}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.cancelBindingVerificationRun))))
	mux.HandleFunc("POST /v1/apps/{slug}/bindings/verification-runs/{run}/complete", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.completeBindingVerificationRun))))
	mux.HandleFunc("POST /v1/apps/{slug}/bindings/verification-runs/{run}/steps/{step}/admit", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.admitBindingVerificationRunStep)))))
	mux.HandleFunc("POST /v1/apps/{slug}/bindings/queue-canaries", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.createQueueBindingCanary))))))
	mux.HandleFunc("GET /v1/apps/{slug}/bindings/queue-canaries/{canary}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getQueueBindingCanary))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/bindings/queue-canaries/{canary}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.cancelQueueBindingCanary))))
	mux.HandleFunc("GET /v1/apps/{slug}/queue-bindings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployTargetReadSurface...)(s.listQueueBindings))))
	mux.HandleFunc("POST /v1/apps/{slug}/queue-bindings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(productionQueueBindingHandler(s.idempotentInRequestedEnvironment(defaultJSONBodyLimit, s.createQueueBinding))))))
	mux.HandleFunc("GET /v1/apps/{slug}/queue-bindings/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getQueueBinding))))
	mux.HandleFunc("GET /v1/apps/{slug}/queue-bindings/{id}/status", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getQueueBindingStatus))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/queue-bindings/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateQueueBinding))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/queue-bindings/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteQueueBinding))))

	// Customer intent for managed outbound integrations. Customer integration
	// rows and app bindings are account-scoped; outboundd resolves both live.
	mux.HandleFunc("GET /v1/outbound/integrations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listOutboundIntegrationOffers))))
	mux.HandleFunc("POST /v1/outbound/integrations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createOutboundIntegration))))
	mux.HandleFunc("DELETE /v1/outbound/integrations/{integration}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteOutboundIntegration))))
	mux.HandleFunc("GET /v1/outbound/integrations/{integration}/usage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getOutboundIntegrationUsage))))
	mux.HandleFunc("PUT /v1/outbound/integrations/{integration}/budget", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putOutboundIntegrationDailyBudget))))
	mux.HandleFunc("PUT /v1/outbound/integrations/{integration}/request-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putOutboundRequestPolicy))))
	mux.HandleFunc("PUT /v1/outbound/integrations/{integration}/ai", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiAgentGateway(s.outboundAI.PutPolicy)))))
	mux.HandleFunc("GET /v1/outbound/integrations/{integration}/ai-usage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiAgentGateway(s.outboundAI.GetUsage)))))
	mux.HandleFunc("GET /v1/outbound/integrations/{integration}/ai-prices", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiAgentGateway(s.outboundAI.GetPrices)))))
	mux.HandleFunc("PUT /v1/outbound/integrations/{integration}/ai-prices", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.PutPrices)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/outbound-bindings/{integration}/ai-budget", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.PutBindingBudget)))))
	mux.HandleFunc("GET /v1/outbound/gregale-models", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.gregaleModels.ListModels)))))
	mux.HandleFunc("POST /v1/outbound/gregale-models/connection", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.gregaleModels.Connect)))))
	mux.HandleFunc("GET /v1/outbound/gregale-models/credit", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.gregaleModels.GetCredit)))))
	mux.HandleFunc("POST /v1/outbound/gregale-models/credit/checkouts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireVerifiedEmail(s.requireStepUp(5*time.Minute)(s.aiGateway(s.gregaleModels.BuyCredit)))))))
	mux.HandleFunc("GET /v1/outbound/ai-price-catalog", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiAgentGateway(s.outboundAI.GetPriceCatalog)))))
	mux.HandleFunc("GET /v1/outbound/ai-routes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.ListRoutes)))))
	mux.HandleFunc("POST /v1/outbound/ai-routes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.CreateRoute)))))
	mux.HandleFunc("GET /v1/outbound/ai-routes/{route}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.GetRoute)))))
	mux.HandleFunc("PUT /v1/outbound/ai-routes/{route}/targets", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.PutRouteTargets)))))
	mux.HandleFunc("DELETE /v1/outbound/ai-routes/{route}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.DeleteRoute)))))
	// ADR-1340: a route's model canary.
	mux.HandleFunc("PUT /v1/outbound/ai-routes/{route}/canary", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.PutRouteCanary)))))
	mux.HandleFunc("GET /v1/outbound/ai-routes/{route}/canary", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.GetRouteCanary)))))
	mux.HandleFunc("POST /v1/outbound/ai-routes/{route}/canary/promote", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.PromoteRouteCanary)))))
	mux.HandleFunc("DELETE /v1/outbound/ai-routes/{route}/canary", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.DeleteRouteCanary)))))
	// ADR-1434: each target's attempts over the strategy window.
	mux.HandleFunc("GET /v1/outbound/ai-routes/{route}/stats", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.GetRouteStats)))))
	// ADR-991: per-app guardrails, extra key pools, budget alerts and the
	// opt-in AI request log.
	mux.HandleFunc("PUT /v1/apps/{slug}/outbound-bindings/{integration}/ai-guardrails", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.PutBindingGuardrails)))))
	mux.HandleFunc("GET /v1/outbound/integrations/{integration}/credential-keys", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.ListCredentialKeys)))))
	mux.HandleFunc("POST /v1/outbound/integrations/{integration}/credential-keys", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.CreateCredentialKey)))))
	mux.HandleFunc("DELETE /v1/outbound/integrations/{integration}/credential-keys/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.DeleteCredentialKey)))))
	mux.HandleFunc("GET /v1/outbound/integrations/{integration}/ai-usage/users", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiAgentGateway(s.outboundAI.GetUserUsage)))))
	mux.HandleFunc("GET /v1/outbound/integrations/{integration}/ai-usage/users/export", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.ExportUserUsage)))))
	mux.HandleFunc("GET /v1/outbound/integrations/{integration}/ai-usage/customers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.GetCustomerUsage)))))
	// ADR-1436: usage by tag, and per-tag daily cost limits.
	mux.HandleFunc("GET /v1/outbound/integrations/{integration}/ai-usage/tags", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiAgentGateway(s.outboundAI.GetTagUsage)))))
	mux.HandleFunc("GET /v1/outbound/integrations/{integration}/ai-usage/tags/export", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.ExportTagUsage)))))
	mux.HandleFunc("GET /v1/outbound/integrations/{integration}/ai-customer-limits", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.ListCustomerLimits)))))
	mux.HandleFunc("PUT /v1/outbound/integrations/{integration}/ai-customer-limits/{customer}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.PutCustomerLimit)))))
	mux.HandleFunc("DELETE /v1/outbound/integrations/{integration}/ai-customer-limits/{customer}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.DeleteCustomerLimit)))))
	mux.HandleFunc("GET /v1/outbound/integrations/{integration}/ai-tag-limits", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.GetTagLimits)))))
	mux.HandleFunc("PUT /v1/outbound/integrations/{integration}/ai-tag-limits", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.PutTagLimits)))))
	mux.HandleFunc("GET /v1/outbound/integrations/{integration}/ai-alerts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiAgentGateway(s.outboundAI.ListBudgetAlerts)))))
	mux.HandleFunc("GET /v1/outbound/integrations/{integration}/ai-requests", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.ListRequestLog)))))
	// ADR 20261020202035: AI traces.
	mux.HandleFunc("GET /v1/outbound/integrations/{integration}/ai-traces", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiAgentGateway(s.outboundAI.ListTraces)))))
	mux.HandleFunc("GET /v1/outbound/integrations/{integration}/ai-traces/{trace}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiAgentGateway(s.outboundAI.GetTrace)))))
	mux.HandleFunc("GET /v1/outbound/integrations/{integration}/ai-quality-alerts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.ListQualityAlerts)))))
	mux.HandleFunc("PUT /v1/outbound/integrations/{integration}/ai-requests/{request}/feedback", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.PutRequestFeedback)))))
	mux.HandleFunc("GET /v1/outbound/integrations/{integration}/ai-requests/{request}/content", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAIContentReadSurface...)(s.aiGateway(s.outboundAI.GetRequestContent)))))
	mux.HandleFunc("POST /v1/outbound/integrations/{integration}/ai-requests/{request}/replays", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.CreateReplay)))))
	mux.HandleFunc("GET /v1/outbound/ai-replays/{replay}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.GetReplay)))))
	// ADR-1431: evaluations before a canary, and access tokens for callers
	// outside Gregale.
	mux.HandleFunc("POST /v1/outbound/ai-routes/{route}/comparisons", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.idempotent(s.outboundAI.Compare))))))
	mux.HandleFunc("POST /v1/outbound/ai-routes/{route}/comparisons/preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.PreviewComparison)))))
	mux.HandleFunc("GET /v1/outbound/ai-routes/{route}/comparisons/{comparison}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAIContentReadSurface...)(s.aiGateway(s.outboundAI.GetComparison)))))
	mux.HandleFunc("POST /v1/outbound/ai-routes/{route}/evaluations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.CreateEvaluation)))))
	mux.HandleFunc("GET /v1/outbound/ai-routes/{route}/evaluations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.ListEvaluations)))))
	// ADR-20261223220000: repeated evaluations of a route target.
	mux.HandleFunc("GET /v1/outbound/ai-routes/{route}/evaluation-schedules", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.ListEvaluationSchedules)))))
	mux.HandleFunc("PUT /v1/outbound/ai-routes/{route}/evaluation-schedules/{target}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.PutEvaluationSchedule)))))
	mux.HandleFunc("DELETE /v1/outbound/ai-routes/{route}/evaluation-schedules/{target}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.DeleteEvaluationSchedule)))))
	mux.HandleFunc("GET /v1/outbound/ai-evaluations/{evaluation}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.GetEvaluation)))))
	// ADR 20261114180740: managed prompts.
	mux.HandleFunc("GET /v1/outbound/ai-prompts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.ListPrompts)))))
	mux.HandleFunc("GET /v1/outbound/ai-prompts/{prompt}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.GetPrompt)))))
	mux.HandleFunc("DELETE /v1/outbound/ai-prompts/{prompt}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.DeletePrompt)))))
	mux.HandleFunc("POST /v1/outbound/ai-prompts/{prompt}/versions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.PushPromptVersion)))))
	mux.HandleFunc("GET /v1/outbound/ai-prompts/{prompt}/versions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.ListPromptVersions)))))
	mux.HandleFunc("GET /v1/outbound/ai-prompts/{prompt}/versions/{version}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.GetPromptVersion)))))
	mux.HandleFunc("PUT /v1/outbound/ai-prompts/{prompt}/live", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.PutPromptLive)))))
	mux.HandleFunc("POST /v1/outbound/ai-prompts/{prompt}/rollback", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.RollBackPrompt)))))
	mux.HandleFunc("PUT /v1/outbound/ai-prompts/{prompt}/canary", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.PutPromptCanary)))))
	mux.HandleFunc("POST /v1/outbound/ai-prompts/{prompt}/canary/promote", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.PromotePromptCanary)))))
	mux.HandleFunc("DELETE /v1/outbound/ai-prompts/{prompt}/canary", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.DeletePromptCanary)))))
	mux.HandleFunc("GET /v1/outbound/ai-prompts/{prompt}/stats", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.GetPromptStats)))))
	mux.HandleFunc("POST /v1/outbound/ai-prompts/{prompt}/evaluations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.CreatePromptEvaluation)))))
	mux.HandleFunc("GET /v1/outbound/ai-prompts/{prompt}/evaluations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.ListPromptEvaluations)))))
	mux.HandleFunc("GET /v1/outbound/ai-prompt-evaluations/{evaluation}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.GetPromptEvaluation)))))
	mux.HandleFunc("GET /v1/apps/{slug}/ai-rollouts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.outboundAI.TaskRollout))))
	mux.HandleFunc("POST /v1/apps/{slug}/ai-rollouts/trials", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.outboundAI.AgentTrials))))
	mux.HandleFunc("GET /v1/apps/{slug}/ai-rollouts/trials/{trial}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.outboundAI.AgentTrials))))
	mux.HandleFunc("POST /v1/apps/{slug}/ai-rollouts/agent-pins", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.outboundAI.AgentPins))))
	mux.HandleFunc("POST /v1/apps/{slug}/ai-rollouts/plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.outboundAI.PlanRollout))))
	mux.HandleFunc("POST /v1/apps/{slug}/ai-rollouts", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.outboundAI.TaskRollout)))))
	mux.HandleFunc("GET /v1/apps/{slug}/ai-rollouts/{rollout}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.outboundAI.TaskRollout))))
	mux.HandleFunc("POST /v1/apps/{slug}/ai-rollouts/{rollout}/decision", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.outboundAI.TaskRollout)))))
	mux.HandleFunc("GET /v1/apps/{slug}/ai-task-studies", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.outboundAI.TaskStudies))))
	mux.HandleFunc("POST /v1/apps/{slug}/ai-task-studies", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.outboundAI.TaskStudies))))
	mux.HandleFunc("GET /v1/apps/{slug}/ai-task-studies/{study}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.outboundAI.TaskReport))))
	mux.HandleFunc("PUT /v1/apps/{slug}/ai-task-studies/{study}/tasks/{task}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.outboundAI.StartTask))))
	mux.HandleFunc("PUT /v1/apps/{slug}/ai-task-studies/{study}/tasks/{task}/outcome", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.outboundAI.TaskOutcome))))
	mux.HandleFunc("GET /v1/apps/{slug}/ai-development", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.outboundAI.DevelopmentOverview))))
	mux.HandleFunc("POST /v1/apps/{slug}/ai-development/tokens", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiDevelopmentTokenHost(s.outboundAI.IssueDevelopmentToken)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/ai-development/tokens/{token}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.outboundAI.RevokeDevelopmentToken))))
	mux.HandleFunc("PUT /v1/apps/{slug}/ai-development/suites", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.outboundAI.DevelopmentSuite))))
	mux.HandleFunc("POST /v1/apps/{slug}/ai-development/checks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.outboundAI.DevelopmentSuite))))
	mux.HandleFunc("POST /v1/apps/{slug}/ai-access-tokens", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.aiAccessTokenHost(s.outboundAI.CreateAccessToken))))))
	mux.HandleFunc("GET /v1/apps/{slug}/ai-access-tokens", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.ListAccessTokens)))))
	// ADR 20261022153155: an app's AI calls by deployment.
	mux.HandleFunc("GET /v1/apps/{slug}/ai-deployments", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.aiGateway(s.outboundAI.ListDeployments)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/ai-access-tokens/{token}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiGateway(s.outboundAI.RevokeAccessToken)))))
	mux.HandleFunc("PUT /v1/outbound/integrations/{integration}/ai-content-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.aiAgentGateway(s.outboundAI.PutContentPolicy)))))
	mux.HandleFunc("PUT /v1/outbound/integrations/{integration}/runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putOutboundRunsBinding))))

	mux.HandleFunc("GET /v1/outbound/integrations/{integration}/probe-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getOutboundProbePolicy))))
	mux.HandleFunc("PUT /v1/outbound/integrations/{integration}/probe-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putOutboundProbePolicy))))
	mux.HandleFunc("DELETE /v1/outbound/integrations/{integration}/probe-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteOutboundProbePolicy))))
	mux.HandleFunc("GET /v1/apps/{slug}/outbound-bindings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listOutboundAppBindings))))
	mux.HandleFunc("PUT /v1/apps/{slug}/outbound-bindings/{integration}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putOutboundAppBinding))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/outbound-bindings/{integration}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateOutboundBindingPolicy))))
	mux.HandleFunc("GET /v1/apps/{slug}/outbound-bindings/{integration}/usage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getOutboundBindingUsage))))
	mux.HandleFunc("PUT /v1/apps/{slug}/outbound-bindings/{integration}/budget", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putOutboundBindingDailyBudget))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/outbound-bindings/{integration}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteOutboundAppBinding))))
	mux.HandleFunc("PUT /v1/outbound/integrations/{integration}/credential", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putOutboundCredential))))
	mux.HandleFunc("DELETE /v1/outbound/integrations/{integration}/credential", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteOutboundCredential))))

	// Managed realtime endpoint resources (ADR-156). These routes persist the
	// callback contract and sealed credentials; live connections remain owned by
	// realtimed and are reconciled from this durable source of truth.
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.ListManagedRealtimeEndpoints))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.realtime.CreateManagedRealtimeEndpoint)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.GetManagedRealtimeEndpoint))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/realtime/endpoints/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.UpdateManagedRealtimeEndpoint))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/auth/rotate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.realtime.RotateManagedRealtimeAuth)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/auth/rotate/finalize", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.realtime.FinalizeManagedRealtimeAuth)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/realtime/endpoints/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.DeleteManagedRealtimeEndpoint))))
	// Live managed realtime operations are endpoint-scoped so an API key can
	// never address a connection or channel outside an app it owns. The same
	// owner seam serves the local Unix fast path and leased cross-node resolver.
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/connections", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.ListManagedRealtimeConnections))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/occupancy", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.GetManagedRealtimeOccupancy)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/connections/drain", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.realtime.DrainManagedRealtimeConnections)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/connections/drain/{drain_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.GetManagedRealtimeDrainOperation))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/connections/{connection_id}/send", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.SendManagedRealtimeConnection))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/principals:send", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.SendManagedRealtimePrincipal))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/retained-messages/{message_id}", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.MutateManagedRealtimeMessage)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/retained-messages/{message_id}", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.MutateManagedRealtimeMessage)))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/realtime/endpoints/{id}/principals/inbox/{message_id}", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.MutateManagedRealtimeMessage)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/realtime/endpoints/{id}/principals/inbox/{message_id}", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.MutateManagedRealtimeMessage)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/push/notifications/{message_id}/timeline", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.ManagedRealtimeNotificationTimeline)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/realtime/endpoints/{id}/push/notifications/{message_id}", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ManagedRealtimeNotificationControl)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/realtime/endpoints/{id}/push/notifications/{message_id}", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ManagedRealtimeNotificationControl)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/push/preferences", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.ManagedRealtimePushPreferences)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/realtime/endpoints/{id}/push/preferences", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ManagedRealtimePushPreferences)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/push/providers", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		r.SetPathValue("push_collection", "providers")
		s.realtime.ManagedRealtimePush(w, r, acct)
	})))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/push/devices", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		r.SetPathValue("push_collection", "devices")
		s.realtime.ManagedRealtimePush(w, r, acct)
	})))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/push/deliveries", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		r.SetPathValue("push_collection", "deliveries")
		s.realtime.ManagedRealtimePush(w, r, acct)
	})))))
	mux.HandleFunc("PUT /v1/apps/{slug}/realtime/endpoints/{id}/push/providers/{provider}", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ManagedRealtimePush)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/realtime/endpoints/{id}/push/devices/{device}", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ManagedRealtimePush)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/realtime/endpoints/{id}/push/devices/{device}", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ManagedRealtimePush)))))

	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/read-progress", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.ManagedRealtimeReadProgress)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/principals/inbox/read-progress", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.ManagedRealtimeReadProgress)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/read-progress", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ManagedRealtimeReadProgress)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/principals/inbox/read-progress", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ManagedRealtimeReadProgress)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/principals/inbox", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.ReadManagedRealtimeInbox)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/principals/messages/{message_id}/receipt", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.GetManagedRealtimePrincipalReceipt))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/connections/{connection_id}/close", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.CloseManagedRealtimeConnection))))
	mux.HandleFunc("PUT /v1/apps/{slug}/realtime/endpoints/{id}/connections/{connection_id}/subscriptions/{channel}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.SubscribeManagedRealtimeConnection))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/realtime/endpoints/{id}/connections/{connection_id}/subscriptions/{channel}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.UnsubscribeManagedRealtimeConnection))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/snapshot", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.ManagedRealtimeChannelSnapshot)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/snapshot", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ManagedRealtimeChannelSnapshot)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/snapshot", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ManagedRealtimeChannelSnapshot)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/schedules/{schedule_id}/history", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.ManagedRealtimeSchedules)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/schedules/{schedule_id}/pause", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		r.SetPathValue("recurrence_action", "pause")
		s.realtime.ManagedRealtimeSchedules(w, r, acct)
	})))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/schedules/{schedule_id}/resume", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		r.SetPathValue("recurrence_action", "resume")
		s.realtime.ManagedRealtimeSchedules(w, r, acct)
	})))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/schedules/{schedule_id}/retry", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ManagedRealtimeSchedules)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/schedules/groups/{group}/{group_action}", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ManagedRealtimeScheduleGroup)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/schedules", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.ManagedRealtimeSchedules)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/schedules/{schedule_id}", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ManagedRealtimeSchedules)))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/schedules/{schedule_id}", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ManagedRealtimeSchedules)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/schedules/{schedule_id}", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ManagedRealtimeSchedules)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/reducer", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.ManagedRealtimeReducer)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/reducer", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ManagedRealtimeReducer)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/reducer", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ManagedRealtimeReducer)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/schemas/{event_type}/{version}", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ManagedRealtimeEventSchema)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/schemas/{event_type}/{version}", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.ManagedRealtimeEventSchema)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/publish-batch", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.PublishManagedRealtimeChannelBatch)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/activity-scopes/{activity_scope}/signals", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.PublishManagedRealtimeSignal))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/signals", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.PublishManagedRealtimeSignal))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/publish", s.bindingRoute(capgrant.KindRealtime, realtimeChannelResource, s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.IdempotentManagedRealtimePublish(s.realtime.PublishManagedRealtimeChannel)))), s.realtime.IdempotentManagedRealtimePublish(s.realtime.PublishManagedRealtimeChannel)))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/retained-messages", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.AppendManagedRealtimeRetainedMessage)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/retained-messages", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.ReadManagedRealtimeRetainedMessages)))))

	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/credentials", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.RealtimeWorkerCredentials)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/credentials", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.realtime.RealtimeWorkerCredentials)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/credentials/{credential_id}/rotate", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.realtime.RotateRealtimeWorkerCredential)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/credentials/{credential_id}/revoke", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.realtime.RevokeRealtimeWorkerCredential)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/messages/{sequence}/history", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.RealtimeConsumerGroupDeliveryHistory)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/circuit", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.RealtimeConsumerGroupCircuit)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/circuit", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.realtime.RealtimeConsumerGroupCircuit)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/priority", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.RealtimeConsumerGroupPriority)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/metrics", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.RealtimeConsumerGroupMetrics)))))
	mux.HandleFunc("POST /v1/realtime/workers/groups/{group_id}/heartbeats", s.realtimePreviewRoute(s.realtime.RealtimeWorkerLimited(s.realtime.RealtimeWorkerHeartbeat)))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/heartbeats", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.RealtimeConsumerGroupHeartbeats)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/heartbeats", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.RealtimeConsumerGroupHeartbeats)))))
	mux.HandleFunc("GET /v1/realtime/workers/groups/{group_id}", s.realtimePreviewRoute(s.realtime.RealtimeWorkerLimited(s.realtime.RealtimeWorkerStatus)))
	mux.HandleFunc("DELETE /v1/realtime/workers/groups/{group_id}", s.realtimePreviewRoute(s.realtime.RealtimeWorkerLimited(s.realtime.RealtimeWorkerDelete)))
	mux.HandleFunc("POST /v1/realtime/workers/groups/{group_id}/claims", s.realtimePreviewRoute(s.realtime.RealtimeWorkerLimited(s.realtime.RealtimeWorkerClaim)))
	mux.HandleFunc("POST /v1/realtime/workers/groups/{group_id}/claims/batch", s.realtimePreviewRoute(s.realtime.RealtimeWorkerLimited(s.realtime.RealtimeWorkerClaimBatch)))
	mux.HandleFunc("POST /v1/realtime/workers/groups/{group_id}/claims/settle/batch", s.realtimePreviewRoute(s.realtime.RealtimeWorkerLimited(s.realtime.RealtimeWorkerBatchSettle)))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/claims/settle/batch", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.RealtimeConsumerGroupBatchSettle)))))
	mux.HandleFunc("POST /v1/realtime/workers/groups/{group_id}/claims/settle", s.realtimePreviewRoute(s.realtime.RealtimeWorkerLimited(s.realtime.RealtimeWorkerSettle)))
	mux.HandleFunc("GET /v1/realtime/workers/groups/{group_id}/dead-letters", s.realtimePreviewRoute(s.realtime.RealtimeWorkerLimited(s.realtime.RealtimeWorkerDeadLetters)))
	mux.HandleFunc("POST /v1/realtime/workers/groups/{group_id}/dead-letters/{sequence}/replay", s.realtimePreviewRoute(s.realtime.RealtimeWorkerLimited(s.realtime.RealtimeWorkerReplay)))
	mux.HandleFunc("POST /v1/realtime/workers/groups/{group_id}/resync", s.realtimePreviewRoute(s.realtime.RealtimeWorkerLimited(s.realtime.RealtimeWorkerResync)))
	mux.HandleFunc("POST /v1/realtime/workers/groups/{group_id}/pause", s.realtimePreviewRoute(s.realtime.RealtimeWorkerLimited(s.realtime.RealtimeWorkerPause)))
	mux.HandleFunc("POST /v1/realtime/workers/groups/{group_id}/drain", s.realtimePreviewRoute(s.realtime.RealtimeWorkerLimited(s.realtime.RealtimeWorkerDrain)))
	mux.HandleFunc("POST /v1/realtime/workers/groups/{group_id}/resume", s.realtimePreviewRoute(s.realtime.RealtimeWorkerLimited(s.realtime.RealtimeWorkerResume)))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/publish-credentials", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.RealtimePublisherCredentials)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/publish-credentials", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.realtime.RealtimePublisherCredentials)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/publish-credentials/{credential_id}/rotate", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.realtime.RotateRealtimePublisherCredential)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/publish-credentials/{credential_id}/revoke", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.realtime.RevokeRealtimePublisherCredential)))))
	mux.HandleFunc("POST /v1/realtime/publishers/endpoints/{endpoint_id}/channels/{channel}/publish", s.realtimePreviewRoute(s.realtime.RealtimePublisherLimited(s.realtime.PublishWithRealtimePublisherCredential)))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.RealtimeConsumerGroups)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.RealtimeConsumerGroups)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.RealtimeConsumerGroup)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.RealtimeConsumerGroup)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/claims", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ClaimRealtimeConsumerGroup)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/claims/batch", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ClaimRealtimeConsumerGroupBatch)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/claims/settle", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.SettleRealtimeConsumerGroup)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/dead-letters/preview", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.PreviewRealtimeConsumerGroupDeadLetters)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/dead-letters/replay", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.BulkReplayRealtimeConsumerGroupDeadLetters)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/replay-jobs", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.RealtimeReplayJobs)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/replay-jobs", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.RealtimeReplayJobs)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/replay-jobs/dry-run", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.CreateRealtimeReplayDryRun)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/replay-jobs/{job}/{action}", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.RealtimeReplayJobs)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/dead-letters/export", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.ExportRealtimeConsumerGroupDeadLetters)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/dead-letters", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.RealtimeConsumerGroupDeadLetters)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/dead-letters/{sequence}/replay", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ReplayRealtimeConsumerGroupDeadLetter)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/resync", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ResetRealtimeConsumerGroup)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/dead-letter-retention", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.RealtimeConsumerGroupDeadRetention)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/dead-letter-retention", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.realtime.RealtimeConsumerGroupDeadRetention)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/retry-policy", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.RealtimeConsumerGroupRetryPolicy)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/retry-policy", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.realtime.RealtimeConsumerGroupRetryPolicy)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/claim-rate", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.RealtimeConsumerGroupClaimRate)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/claim-rate", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.realtime.RealtimeConsumerGroupClaimRate)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/lag-alert", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.RealtimeConsumerGroupAlert)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/lag-alert", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.realtime.RealtimeConsumerGroupAlert)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/pause", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.realtime.PauseRealtimeConsumerGroup)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/drain", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.realtime.DrainRealtimeConsumerGroup)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/groups/{group}/resume", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.realtime.ResumeRealtimeConsumerGroup)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/channels/{channel}/acknowledgement", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.ManagedRealtimeAcknowledgement)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/tickets", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.IssueRealtimeTicket)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/realtime/endpoints/{id}/tickets", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.RevokeRealtimeTickets)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/realtime/endpoints/{id}/tickets/{ticket}", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.RevokeRealtimeTicket)))))
	mux.HandleFunc("GET /v1/apps/{slug}/realtime/endpoints/{id}/principals/{principal}/access", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.realtime.ManageRealtimeAccess)))))
	mux.HandleFunc("POST /v1/apps/{slug}/realtime/endpoints/{id}/principals/{principal}/access", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.realtime.ManageRealtimeAccess)))))
	// Customer runtime log drains (issue #1398 O4). Each destination is
	// provider-neutral: HTTP JSON covers compatible intake endpoints, while
	// OTLP targets a collector or any vendor's OTLP/HTTP endpoint (including
	// Datadog through its OTLP-compatible collector path).
	mux.HandleFunc("GET /v1/apps/{slug}/log-drains", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAppLogDrains))))
	mux.HandleFunc("POST /v1/apps/{slug}/log-drains", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createAppLogDrain)))))
	mux.HandleFunc("GET /v1/apps/{slug}/log-drains/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAppLogDrain))))
	mux.HandleFunc("GET /v1/apps/{slug}/log-drains/{id}/health", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAppLogDrainHealth))))
	mux.HandleFunc("GET /v1/apps/{slug}/log-drains/{id}/analytics", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAppLogDrainAnalytics))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/log-drains/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateAppLogDrain))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/log-drains/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteAppLogDrain))))

	// Move 2: event-driven surface (handlers_invocations.go).
	// Charged routes take idempotent so retries are safe; the long-poll
	// ones take authLimited (no idempotent — a network jitter on a
	// long-poll is the customer's retry, not the SDK's).
	//
	// Path note: Go 1.22+ ServeMux requires "{id}" wildcards to end at
	// "}" — the colon-form verbs (`invocations:send`) break the
	// parser. The Move 2 routes use the `action` segment form so the
	// mux can register them. The wire shape matches the spec-level
	// intent (`queueSend`, `queueReceive`, `queueAck` handlers).
	//
	// IAM-1 (ADR-034): every Move 2 route gets the same per-method
	// scope default as the rest of /v1/* — invoke/send/ack/create are
	// write, receive/get/list are read. None are admin-only because
	// they're the customer-facing event surface; the existing
	// adminAllows email gate still narrows /v1/compute-nodes separately.
	mux.HandleFunc("POST /v1/apps/{slug}/invoke", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAppsInvokeSurface...)(s.invokeApp))))
	mux.HandleFunc("POST /v1/apps/{slug}/deployments/{deployment}/response-check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.checkDeploymentResponse))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{deployment}/api-sandbox-scenario", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAPISandboxScenario))))
	mux.HandleFunc("GET /v1/apps/{slug}/api-sandbox-scenarios", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAPISandboxLibraryScenarios))))
	mux.HandleFunc("GET /v1/apps/{slug}/api-sandbox-suite", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAPISandboxSuite))))
	mux.HandleFunc("PUT /v1/apps/{slug}/api-sandbox-suite", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.putAPISandboxSuite)))))
	mux.HandleFunc("GET /v1/apps/{slug}/api-sandbox-scenarios/{scenario}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAPISandboxLibraryScenario))))
	mux.HandleFunc("PUT /v1/apps/{slug}/api-sandbox-scenarios/{scenario}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.putAPISandboxLibraryScenario)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/api-sandbox-scenarios/{scenario}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.deleteAPISandboxLibraryScenario)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/deployments/{deployment}/api-sandbox-scenario", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.putAPISandboxScenario)))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{deployment}/api-sandbox-comparisons", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAPISandboxComparisons))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{deployment}/api-sandbox-comparisons/{comparison}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAPISandboxComparison))))
	mux.HandleFunc("PUT /v1/apps/{slug}/deployments/{deployment}/api-sandbox-comparisons/{comparison}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.createAPISandboxComparison)))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{deployment}/api-sandbox-runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAPISandboxRuns))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{deployment}/api-sandbox-runs/{run}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAPISandboxRun))))
	mux.HandleFunc("PUT /v1/apps/{slug}/deployments/{deployment}/api-sandbox-runs/{run}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.createAPISandboxRun)))))
	mux.HandleFunc("POST /v1/apps/{slug}/deployments/{deployment}/api-sandbox-runs/{run}/invite", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.issueAPISandboxRunInvite)))))
	mux.HandleFunc("POST /v1/apps/{slug}/deployments/{deployment}/api-sandbox-runs/{run}/report-link", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.shareAPISandboxRun)))))
	mux.HandleFunc("POST /v1/apps/{slug}/deployments/{deployment}/api-sandbox-runs/{run}/receiver-invite", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.createAPISandboxReceiverInvite)))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{deployment}/api-sandbox-runs/{run}/receiver-invite", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAPISandboxReceiverInvite))))
	receiverAuthLimit := middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)
	mux.Handle("GET /v1/api-sandbox-runs/{run}/receiver-invite", receiverAuthLimit(http.HandlerFunc(s.getAPISandboxReceiverProof)))
	mux.Handle("POST /v1/api-sandbox-runs/{run}/receiver-invite", receiverAuthLimit(http.HandlerFunc(s.verifyAPISandboxReceiver)))
	mux.Handle("POST /v1/api-sandbox-runs/{run}/receiver-ready", receiverAuthLimit(http.HandlerFunc(s.readyAPISandboxReceiver)))
	mux.Handle("POST /v1/api-sandbox-runs/{run}/receiver-outcome", receiverAuthLimit(http.HandlerFunc(s.recordAPISandboxReceiverOutcome)))
	mux.Handle("GET /v1/api-sandbox-runs/{run}/report", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.readSharedAPISandboxRun)))
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{deployment}/api-sandboxes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAPISandboxes))))
	mux.HandleFunc("PUT /v1/apps/{slug}/deployments/{deployment}/api-sandboxes/{sandbox}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.createAPISandbox)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/deployments/{deployment}/api-sandboxes/{sandbox}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.endAPISandbox))))
	mux.HandleFunc("POST /v1/apps/{slug}/deployments/{deployment}/api-sandboxes/{sandbox}/invites", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.createAPISandboxInvite)))))
	mux.HandleFunc("POST /v1/apps/{slug}/deployments/{deployment}/api-sandboxes/{sandbox}/partner/invite", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.issueAPISandboxPartnerInvite)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/deployments/{deployment}/api-sandboxes/{sandbox}/partner", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.revokeAPISandboxPartner))))
	mux.Handle("POST /v1/api-sandboxes/{sandbox}/redeem", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.redeemAPISandboxPartnerInvite)))
	mux.Handle("GET /v1/api-sandboxes/{sandbox}/invite", middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(http.HandlerFunc(s.readAPISandboxInvite)))
	mux.HandleFunc("GET /v1/deployments/response-check/capabilities", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.getDeploymentResponseCheckCapabilities)))
	mux.HandleFunc("GET /v1/apps/{slug}/entities/quotas", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.durable.App(s.durable.InspectEntityTenantQuotas))))))
	mux.HandleFunc("GET /v1/apps/{slug}/entities/readiness", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.durable.App(s.durable.InspectDurableEntityReadiness))))))
	mux.HandleFunc("GET /v1/apps/{slug}/entities/quota-migration/plan", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.durable.App(s.durable.PlanEntityQuotaMigration))))))
	mux.HandleFunc("GET /v1/apps/{slug}/entities/quota-migration", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.durable.App(s.durable.InspectEntityQuotaMigration))))))
	mux.HandleFunc("POST /v1/apps/{slug}/entities/quota-migration/start", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.durable.App(s.durable.StartEntityQuotaMigration))))))
	mux.HandleFunc("POST /v1/apps/{slug}/entities/quota-migration/step", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.durable.App(s.durable.StepEntityQuotaMigration))))))
	mux.HandleFunc("GET /v1/apps/{slug}/entities/quota-policy", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.durable.App(s.durable.InspectEntityQuotaPolicy))))))
	mux.HandleFunc("GET /v1/apps/{slug}/entities/registry/cleanup", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.durable.App(s.durable.InspectEntityRegistryCleanup))))))
	mux.HandleFunc("POST /v1/apps/{slug}/entities/registry/cleanup/start", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.durable.App(s.durable.StartEntityRegistryCleanup))))))
	mux.HandleFunc("POST /v1/apps/{slug}/entities/registry/cleanup/step", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.durable.App(s.durable.StepEntityRegistryCleanup))))))
	mux.HandleFunc("GET /v1/apps/{slug}/entities/registry", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.durable.App(s.durable.InspectEntityRegistry))))))
	mux.HandleFunc("POST /v1/apps/{slug}/entities/registry/enable", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.durable.App(s.durable.EnableEntityRegistry))))))
	mux.HandleFunc("GET /v1/apps/{slug}/entities/retirement", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.durable.App(s.durable.InspectEntityRetirement))))))
	mux.HandleFunc("POST /v1/apps/{slug}/entities/retirement/start", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.durable.App(s.durable.StartEntityRetirement))))))
	mux.HandleFunc("POST /v1/apps/{slug}/entities/retirement/step", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.durable.App(s.durable.StepEntityRetirement))))))
	mux.HandleFunc("POST /v1/apps/{slug}/entities/quota-policy/preview", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.durable.App(s.durable.PreviewEntityQuotaPolicy))))))
	mux.HandleFunc("POST /v1/apps/{slug}/entities/quota-policy/apply", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.durable.App(s.durable.ApplyEntityQuotaPolicy))))))
	mux.HandleFunc("POST /v1/apps/{slug}/entities/session-grants", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.durable.App(s.mintEntitySessionGrant))))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/entities/session-grants/{grant}", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.durable.App(s.revokeEntitySessionGrant))))))
	mux.HandleFunc("GET /v1/apps/{slug}/entities/session-connect", s.durable.Route(s.connectEntityBrowserSession))
	mux.HandleFunc("GET /v1/apps/{slug}/entities/connect", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.durable.App(s.connectDurableEntity))))))
	mux.HandleFunc("POST /v1/apps/{slug}/entities/invoke", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.durable.App(s.durable.Invoke))))))
	mux.HandleFunc("GET /v1/apps/{slug}/entities/inspect", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.durable.App(s.durable.Inspect))))))
	mux.HandleFunc("GET /v1/apps/{slug}/entities/backups", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.durable.App(s.durable.ListBackups))))))
	mux.HandleFunc("GET /v1/apps/{slug}/entities/backups/get", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.durable.App(s.durable.GetBackup))))))
	mux.HandleFunc("POST /v1/apps/{slug}/entities/restore/preview", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.durable.App(s.durable.PreviewRestore))))))
	mux.HandleFunc("GET /v1/apps/{slug}/entities/export", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.durable.App(s.durable.Export))))))
	mux.HandleFunc("POST /v1/apps/{slug}/entities/restore/validate", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.durable.App(s.durable.ValidateRestore))))))
	mux.HandleFunc("POST /v1/apps/{slug}/entities/restore", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.durable.App(s.durable.Restore))))))
	mux.HandleFunc("POST /v1/apps/{slug}/entities/retry", s.durable.Route(s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.durable.App(s.durable.Retry))))))
	mux.HandleFunc("POST /v1/apps/{slug}/invoke/async", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAppsInvokeSurface...)(s.idempotent(s.invokeAppAsync)))))
	mux.HandleFunc("POST /v1/apps/{slug}/queues/send", s.bindingRoute(capgrant.KindQueues, nil, s.authLimited(s.requireMFA(s.requireScope(api.ScopesQueuesSendSurface...)(productionQueueBindingHandler(s.idempotentInRequestedEnvironment(queueSendBodyLimit, s.queueSend))))), productionQueueBindingHandler(s.idempotentInRequestedEnvironment(queueSendBodyLimit, s.queueSend))))
	mux.HandleFunc("POST /v1/apps/{slug}/queues/send-batch", s.bindingRoute(capgrant.KindQueues, nil, s.authLimited(s.requireMFA(s.requireScope(api.ScopesQueuesSendSurface...)(productionQueueBindingHandler(s.idempotentInRequestedEnvironment(queueSendBatchBodyLimit, s.queueSendBatch))))), productionQueueBindingHandler(s.idempotentInRequestedEnvironment(queueSendBatchBodyLimit, s.queueSendBatch))))
	mux.HandleFunc("POST /v1/apps/{slug}/inbox", s.authLimited(s.requireMFA(s.requireScope(api.ScopesEventsPublishSurface...)(productionQueueBindingHandler(s.idempotentInRequestedEnvironment(queueSendBodyLimit, s.sendAppMessage))))))
	// Volumes apps read (ADR-20261228093500).
	mux.HandleFunc("GET /v1/apps/{slug}/volumes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.appVolumesRoute((*appvolumes.Handler).List)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/volumes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.appVolumesRoute((*appvolumes.Handler).Put)))))
	mux.HandleFunc("POST /v1/apps/{slug}/volumes/refresh", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.refreshAppVolumes)))))
	// Volumes jobs attach (ADR-20261228093500 §4).
	mux.HandleFunc("GET /v1/jobs/{name}/volumes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.jobVolumesRoute((*jobvolumes.Handler).List)))))
	mux.HandleFunc("PUT /v1/jobs/{name}/volumes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.jobVolumesRoute((*jobvolumes.Handler).Put)))))
	mux.HandleFunc("GET /v1/jobs/{name}/runs/{id}/volumes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.jobVolumesRoute((*jobvolumes.Handler).RunList)))))
	// Postgres change workers (ADR-20261112140000).
	mux.HandleFunc("PUT /v1/apps/{slug}/postgres-changes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putPostgresChanges))))
	mux.HandleFunc("GET /v1/apps/{slug}/postgres-changes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getPostgresChanges))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/postgres-changes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deletePostgresChanges))))
	mux.HandleFunc("PUT /v1/apps/{slug}/postgres-changes/connection", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putPostgresChangesConnection))))
	mux.HandleFunc("POST /v1/apps/{slug}/commit-sources", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createCommitSource))))
	mux.HandleFunc("PUT /v1/commit-sources/{source}/connection", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putCommitSourceConnection))))
	mux.HandleFunc("GET /v1/commit-sources/{source}/publications", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listCommitPublications))))
	mux.HandleFunc("GET /v1/commit-sources/{source}/blocked-events", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listCommitBlockedEvents))))
	mux.HandleFunc("POST /v1/commit-sources/{source}/events/{event}/replay", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.replayCommitBlockedEvent)))))
	mux.HandleFunc("GET /v1/commit-sources/{source}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getCommitSource))))
	mux.HandleFunc("PATCH /v1/commit-sources/{source}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.setCommitSourceEnabled))))
	mux.HandleFunc("POST /v1/commit-sources/{source}/events", s.authLimited(s.requireMFA(s.requireScope(api.ScopesEventsPublishSurface...)(s.acceptCommitEvent))))
	mux.HandleFunc("GET /v1/commit-sources/{source}/events/{event}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getCommitReceipt))))
	mux.HandleFunc("POST /v1/apps/{slug}/queues/receive", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.queueReceive))))
	mux.HandleFunc("POST /v1/apps/{slug}/queues/{id}/ack", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(productionQueueBindingHandler(s.idempotent(s.queueAck))))))
	// ADR-1140 pull leases: API key with queues:consume, or a gregale:queues
	// workload token from a live instance of the app.
	mux.HandleFunc("POST /v1/apps/{slug}/queues/{queue}/leases", s.queueLeaseRoute(s.queueLeases.Lease))
	mux.HandleFunc("POST /v1/apps/{slug}/queues/{queue}/leases:ack", s.queueLeaseRoute(s.queueLeases.Ack))
	mux.HandleFunc("POST /v1/apps/{slug}/queues/{queue}/leases:nack", s.queueLeaseRoute(s.queueLeases.Nack))
	mux.HandleFunc("POST /v1/apps/{slug}/queues/{queue}/leases:extend", s.queueLeaseRoute(s.queueLeases.Extend))
	// Issue #394 — queue introspection. Read-only endpoints under
	// the same mount family. No lease is acquired; no row is mutated.
	mux.HandleFunc("GET /v1/apps/{slug}/queues/state", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.queueState))))
	mux.HandleFunc("GET /v1/apps/{slug}/queues/peek", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.queuePeek))))
	mux.HandleFunc("GET /v1/apps/{slug}/queues/dead_letter", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.queueDeadLetter))))
	// Issue #1278: unified app-scoped DLQ ledger. Queue and trigger-specific
	// endpoints remain available for backwards compatibility.
	mux.HandleFunc("GET /v1/apps/{slug}/dlq", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(productionDeadLetterHandler(s.listDeadLetterEvents)))))
	mux.HandleFunc("POST /v1/apps/{slug}/dlq:replay_all", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(productionDeadLetterHandler(s.idempotent(s.replayAllDeadLetterEvents))))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/dlq", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(productionDeadLetterHandler(s.idempotent(s.purgeDeadLetterEvents))))))
	mux.HandleFunc("GET /v1/apps/{slug}/dlq/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(productionDeadLetterHandler(s.getDeadLetterEvent)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/dlq/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(productionDeadLetterHandler(s.idempotent(s.deleteDeadLetterEvent))))))
	mux.HandleFunc("POST /v1/apps/{slug}/dlq/{id}/replay", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(productionDeadLetterHandler(s.idempotent(s.replayDeadLetterEvent))))))
	// ADR-134 PR-C: replay a dead_letter queue row back to
	// pending. Idempotent-wrapped because a retried POST after a
	// network blip must not double-enqueue; the SDK mints
	// Idempotency-Key automatically on POST.
	mux.HandleFunc("POST /v1/apps/{slug}/queues/dead_letter/{id}/replay", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(productionQueueBindingHandler(s.idempotent(s.queueDeadLetterReplay))))))
	mux.HandleFunc("POST /v1/apps/{slug}/delayed-tasks", s.bindingRoute(capgrant.KindDelayedTasks, targetOnlyResource, s.authLimited(s.requireMFA(s.requireScope(api.ScopesDelayedTasksWriteSurface...)(s.idempotent(s.delayedTaskCreate)))), s.idempotent(s.delayedTaskCreate)))
	mux.Handle("POST /v1/workload/object-storage/credentials", s.workloadObjectCredentials())
	mux.HandleFunc("GET /v1/apps/{slug}/delayed-tasks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDelayedTasksReadSurface...)(s.delayedTaskList))))
	mux.HandleFunc("GET /v1/invocations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listInvocations))))
	mux.HandleFunc("GET /v1/invocations/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getInvocation))))
	// ADR-612: parent identity deduplicates replay; ownership is checked on
	// every request before returning the durable child.
	mux.HandleFunc("POST /v1/invocations/{id}/replay", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.replayInvocation))))
	mux.HandleFunc("POST /v1/invocations/{id}/replay-keyed", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.replayKeyedInvocation))))
	mux.HandleFunc("GET /v1/delayed-tasks/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDelayedTasksReadSurface...)(s.delayedTaskGet))))
	mux.HandleFunc("DELETE /v1/delayed-tasks/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDelayedTasksWriteSurface...)(s.delayedTaskCancel))))

	// ADR-127 production debugger — request telemetry, evidence, compare,
	// and replay. The browser dashboard has a separate CSRF-protected form;
	// API writes remain Bearer-key + MFA + deploy-scope gated below.
	mux.HandleFunc("GET /v1/apps/{slug}/analytics/execution-paths", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppRequestExecutionPaths)))
	mux.HandleFunc("GET /v1/apps/{slug}/analytics/execution-path-history", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppExecutionPathHistory)))
	mux.HandleFunc("GET /v1/apps/{slug}/analytics/timeseries", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppRequestAnalyticsTimeseries)))
	mux.HandleFunc("GET /v1/apps/{slug}/analytics/route-customers", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppRouteCustomerUsage)))
	mux.HandleFunc("GET /v1/apps/{slug}/analytics/route-resources", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppRouteResources)))
	// ADR-20261121170000 amendment 2: apply, read and undo a route split.
	mux.HandleFunc("POST /v1/apps/{slug}/route-splits", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.createRouteSplit)))))
	mux.HandleFunc("GET /v1/apps/{slug}/route-splits", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listRouteSplits)))
	mux.HandleFunc("GET /v1/apps/{slug}/route-splits/{id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getRouteSplit)))
	mux.HandleFunc("DELETE /v1/apps/{slug}/route-splits/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.undoRouteSplit))))
	mux.HandleFunc("GET /v1/apps/{slug}/mcp-tool-insights", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getMCPToolInsights)))
	mux.HandleFunc("GET /v1/apps/{slug}/analytics", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAppRequestAnalytics)))
	mux.HandleFunc("GET /v1/apps/{slug}/debug/coverage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.debugTelemetryCoverageHandler))))
	mux.HandleFunc("GET /v1/apps/{slug}/debug/dependencies", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.debugDependencyLatencyHandler))))
	mux.HandleFunc("GET /v1/apps/{slug}/debug/critical-paths", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.debugCriticalPathHistoryHandler))))
	mux.HandleFunc("GET /v1/apps/{slug}/debug/running", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.debugRunningHandler))))
	mux.HandleFunc("GET /v1/apps/{slug}/debug/rollout", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.debugRolloutHandler))))
	mux.HandleFunc("GET /v1/apps/{slug}/debug/status", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.debugStatusHandler))))
	mux.HandleFunc("GET /v1/apps/{slug}/profiles/deployment-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProfileDeploymentPolicy))))
	mux.HandleFunc("PUT /v1/apps/{slug}/profiles/deployment-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.saveProfileDeploymentPolicy))))
	mux.HandleFunc("GET /v1/apps/{slug}/profiles/periodic-monitors", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listProfilePeriodicMonitors))))
	mux.HandleFunc("GET /v1/apps/{slug}/profiles/deployment-checks", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listProfileDeploymentChecks))))
	mux.HandleFunc("GET /v1/apps/{slug}/profiles/deployment-checks/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProfileDeploymentCheck))))
	mux.HandleFunc("GET /v1/apps/{slug}/profiles/canary-checks/{deployment}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listProfileCanaryChecks))))
	mux.HandleFunc("GET /v1/apps/{slug}/profiles/investigations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listProfileInvestigations))))
	mux.HandleFunc("POST /v1/apps/{slug}/profiles/investigations", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.saveProfileInvestigation))))
	mux.HandleFunc("GET /v1/apps/{slug}/profiles/investigations/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getProfileInvestigation))))
	mux.HandleFunc("PUT /v1/apps/{slug}/profiles/investigations/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.saveProfileInvestigation))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/profiles/investigations/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteProfileInvestigation))))
	mux.HandleFunc("POST /v1/apps/{slug}/profiles/investigations/{id}/check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.checkProfileRegression))))
	mux.HandleFunc("GET /v1/apps/{slug}/profiles", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAppProfiles))))
	mux.HandleFunc("POST /v1/apps/{slug}/profiles/compare", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.compareAppProfiles))))
	mux.HandleFunc("GET /v1/apps/{slug}/profiles/heap", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAppHeapProfile))))
	// ADR-1155: on-demand CPU/heap captures, queued for schedd via Postgres.
	mux.HandleFunc("POST /v1/apps/{slug}/profiles/captures", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.profileCaptures.Create))))
	mux.HandleFunc("GET /v1/apps/{slug}/profiles/captures", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.profileCaptures.List))))
	mux.HandleFunc("GET /v1/apps/{slug}/profiles/captures/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.profileCaptures.Get))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/profiles/captures/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.profileCaptures.Delete))))
	mux.HandleFunc("GET /v1/apps/{slug}/profiles/captures/{id}/view", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.profileCaptures.View))))
	mux.HandleFunc("GET /v1/apps/{slug}/profiles/captures/{id}/pprof", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.profileCaptures.Download))))
	mux.HandleFunc("GET /v1/apps/{slug}/profiles/captures/{id}/diff", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.profileCaptures.Diff))))
	mux.HandleFunc("GET /v1/apps/{slug}/debug/requests", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.debugTelemetryListHandler))))
	// Portable incident artifact for the customer debugger. The export uses
	// the same retention and tenant gates as the list endpoint, but is kept on
	// its own path so the request-id route below cannot consume "export" as an
	// id. CSV and NDJSON are both metadata-only; request bodies and headers are
	// never captured.
	mux.HandleFunc("GET /v1/apps/{slug}/debug/requests/export", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.debugTelemetryExportHandler))))
	mux.HandleFunc("GET /v1/apps/{slug}/debug/requests/route-recovery", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.debugRouteRecoveryHandler))))
	mux.HandleFunc("GET /v1/apps/{slug}/debug/requests/route-discovery", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.debugRouteDiscoveryHandler))))
	mux.HandleFunc("GET /v1/apps/{slug}/debug/requests/{req_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.debugTelemetryGetHandler))))
	mux.HandleFunc("GET /v1/previews/request-evidence", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getPreviewRequestEvidenceByURL)))
	mux.HandleFunc("GET /v1/previews/request-comparison", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getPreviewRouteComparison)))
	mux.HandleFunc("POST /v1/previews/request-comparison", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.verifyPreviewRoute)))
	mux.HandleFunc("POST /v1/previews/request-comparison/staged", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.checkStagedPreviewRoute)))
	mux.HandleFunc("GET /v1/apps/{slug}/debug/preview-requests/{request_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getPreviewRequestEvidence))))
	mux.HandleFunc("GET /v1/apps/{slug}/debug/requests/{req_id}/evidence", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.debugRequestEvidenceHandler))))
	mux.HandleFunc("GET /v1/apps/{slug}/debug/requests/{req_id}/sandbox-scenario-draft", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getDebugSandboxScenarioDraft))))
	// ADR-127 PR-B: regression banner feed (dashboard + CLI).
	mux.HandleFunc("GET /v1/apps/{slug}/debug/regressions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.debugRegressionsHandler))))
	// ADR-127 debugger lifecycle: operator workflow state is separate from
	// deployment traffic state and is protected as a debugger write.
	mux.HandleFunc("PATCH /v1/apps/{slug}/debug/regressions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.debugRegressionActionHandler)))))
	mux.HandleFunc("POST /v1/apps/{slug}/debug/regressions/actions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.debugRegressionGuardedActionHandler))))
	mux.HandleFunc("GET /v1/apps/{slug}/debug/regressions/review", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.debugRegressionReviewHandler))))
	// ADR-127 PR-B: deployment-vs-deployment compare (POST body
	// holds the two deployment_ids + optional route filter).
	mux.HandleFunc("POST /v1/apps/{slug}/debug/compare", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.debugCompareHandler))))
	mux.HandleFunc("GET /v1/apps/{slug}/release-performance-snapshots", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listReleasePerformanceSnapshots))))
	mux.HandleFunc("GET /v1/apps/{slug}/release-performance-snapshots/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getReleasePerformanceSnapshot))))
	mux.HandleFunc("POST /v1/apps/{slug}/release-performance-snapshots", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.saveReleasePerformanceSnapshot))))
	// ADR-127: replay a retained request through its enabled mirror rule.
	// Idempotent-wrapped because a retried POST after a network blip must
	// not enqueue duplicate replay invocations.
	mux.HandleFunc("POST /v1/apps/{slug}/debug/requests/{req_id}/replay", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.debugReplayHandler)))))

	// API keys. Minting and revoking keys are admin-only — a leaked
	// write-scoped key must not be able to grant itself more scopes.
	// Listing is read.
	mux.HandleFunc("GET /v1/keys", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listKeys))))
	// Minting needs the same step-up as rotating (and as the org-key
	// twin): a new admin key outlives the session that created it.
	mux.HandleFunc("POST /v1/keys", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireVerifiedEmail(s.requireStepUp(5*time.Minute)(s.createKey))))))
	mux.HandleFunc("DELETE /v1/keys/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.deleteKey))))
	// IAM-5 (issue #189): rotation endpoint. Admin-only because
	// rotation mints a new key that retains the predecessor's
	// scopes — limiting to admin matches the existing key-mint
	// gate (POST /v1/keys) and avoids a non-admin scope-expanding
	// via the rotation path.
	mux.HandleFunc("POST /v1/keys/{id}/rotate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireStepUp(5*time.Minute)(s.rotateKey)))))

	// The agents connected to the account (ADR-20261030133644): listing is
	// read like GET /v1/keys and revoking is admin-only like DELETE
	// /v1/keys/{id}. A hosted MCP key may name its own client and retire
	// itself.
	agentConnections := s.agentConnectionDeps()
	mux.HandleFunc("GET /v1/agent-connections", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(agentconnections.List(agentConnections)))))
	mux.HandleFunc("PUT /v1/agent-connections/self", s.authLimited(s.requireScope(api.ScopesReadSurface...)(agentconnections.Name(agentConnections))))
	mux.HandleFunc("DELETE /v1/agent-connections/self", s.authLimited(s.requireScope(api.ScopesReadSurface...)(agentconnections.Disconnect(agentConnections))))
	mux.HandleFunc("DELETE /v1/agent-connections/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(agentconnections.Revoke(agentConnections)))))
	mux.HandleFunc("POST /v1/agent-connections/revoke_all", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(agentconnections.RevokeAll(agentConnections)))))
	// ADR-20261107220000: an agent's write requests, for the person who
	// connected it and for the agent itself.
	mux.HandleFunc("GET /v1/agent-connections/self/activity", s.authLimited(s.requireScope(api.ScopesReadSurface...)(agentconnections.SelfActivity(agentConnections))))
	mux.HandleFunc("GET /v1/agent-connections/{id}/activity", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(agentconnections.Activity(agentConnections)))))
	// ADR-20261111114059: an agent's monthly budget for committed cost.
	mux.HandleFunc("GET /v1/agent-connections/self/budget", s.authLimited(s.requireScope(api.ScopesReadSurface...)(agentconnections.SelfBudget(agentConnections))))
	mux.HandleFunc("GET /v1/agent-connections/{id}/budget", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(agentconnections.Budget(agentConnections)))))
	mux.HandleFunc("PUT /v1/agent-connections/{id}/budget", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(agentconnections.SetBudget(agentConnections)))))
	// ADR-20261225143614 §2: a person lets one agent upgrade the plan up to a
	// ceiling, with the checks a plan change has; the agent upgrades it.
	mux.HandleFunc("GET /v1/agent-connections/{id}/plan-mandate", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.agentPlanPurchaseRoute(agentconnections.PlanMandate(agentConnections)))))
	mux.HandleFunc("PUT /v1/agent-connections/{id}/plan-mandate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireVerifiedEmail(s.requireStepUp(5*time.Minute)(s.agentPlanPurchaseRoute(agentconnections.SetPlanMandate(agentConnections))))))))
	mux.HandleFunc("DELETE /v1/agent-connections/{id}/plan-mandate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.agentPlanPurchaseRoute(agentconnections.ClearPlanMandate(agentConnections))))))
	mux.HandleFunc("POST /v1/agent-connections/self/plan-upgrade", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.requireVerifiedEmail(s.agentPlanPurchaseRoute(s.idempotent(s.postAgentPlanUpgrade))))))
	// ADR-20261213183141 §5: an agent connection's runaway guardrails.
	mux.HandleFunc("GET /v1/agent-connections/self/limits", s.authLimited(s.requireScope(api.ScopesReadSurface...)(agentconnections.SelfLimits(agentConnections))))
	mux.HandleFunc("GET /v1/agent-connections/{id}/limits", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(agentconnections.Limits(agentConnections)))))
	mux.HandleFunc("PUT /v1/agent-connections/{id}/limits", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(agentconnections.SetLimits(agentConnections)))))
	// ADR-20261211105719: a keyless CI connection trusts one GitHub Actions
	// workflow and branch instead of holding a stored key.
	mux.HandleFunc("PUT /v1/agent-connections/{id}/github-actions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(agentconnections.SetGitHubActions(agentConnections)))))
	// Opt-in approvals (ADR-20261104140058 amendment 2026-12-06).
	mux.HandleFunc("GET /v1/account/agent-approvals", s.authLimited(s.requireScope(api.ScopesReadSurface...)(agentconnections.AccountApprovals(agentConnections))))
	mux.HandleFunc("PUT /v1/account/agent-approvals", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(agentconnections.SetAccountApprovals(agentConnections)))))
	mux.HandleFunc("DELETE /v1/account/agent-approvals", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(agentconnections.ResetAccountApprovals(agentConnections)))))
	mux.HandleFunc("GET /v1/agent-connections/{id}/approvals", s.authLimited(s.requireScope(api.ScopesReadSurface...)(agentconnections.ConnectionApprovals(agentConnections))))
	mux.HandleFunc("PUT /v1/agent-connections/{id}/approvals", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(agentconnections.SetConnectionApprovals(agentConnections)))))
	mux.HandleFunc("DELETE /v1/agent-connections/{id}/approvals", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(agentconnections.ResetConnectionApprovals(agentConnections)))))
	// ADR-20261112080601: a person undoes what one of their agents changed.
	// The agent's own undo: planning is free; applying waits for a person
	// when the connection asks approval for undo, production or delete
	// (category undo, agentapproval.Asks; ADR-20261104140058 am. 2026-12-06).
	mux.HandleFunc("POST /v1/agent-connections/self/undo/plan", s.authLimited(s.requireScope(api.ScopesReadSurface...)(agentconnections.SelfUndoPlan(agentConnections))))
	mux.HandleFunc("POST /v1/agent-connections/self/undo", s.authLimited(s.requireScope(api.ScopesReadSurface...)(agentconnections.SelfUndo(agentConnections))))
	mux.HandleFunc("POST /v1/agent-connections/{id}/undo/plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(agentconnections.UndoPlan(agentConnections)))))
	mux.HandleFunc("POST /v1/agent-connections/{id}/undo", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(agentconnections.Undo(agentConnections)))))
	// ADR-20261104140058: an agent polls its approval requests; a person lists
	// the ones they may decide. Deciding happens only on the review page.
	mux.HandleFunc("GET /v1/agent-approvals", s.authLimited(s.requireScope(api.ScopesReadSurface...)(agentconnections.ListApprovals(agentConnections))))
	mux.HandleFunc("GET /v1/agent-approvals/{id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(agentconnections.GetApproval(agentConnections))))
	// ADR-20261107140000 §3: the channels that also get the account's agents'
	// requests. Only a person (admin scope, which agent keys never hold)
	// changes them, so an agent cannot silence its own requests.
	mux.HandleFunc("GET /v1/agent-approvals/channels", s.authLimited(s.requireScope(api.ScopesReadSurface...)(agentconnections.GetApprovalChannels(agentConnections))))
	mux.HandleFunc("PUT /v1/agent-approvals/channels", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(agentconnections.PutApprovalChannels(agentConnections)))))

	// Per-app deploy tokens. These credentials are minted by an
	// administrator, carry only deploy:write, and are accepted by
	// the bearer middleware solely on /v1/apps/{slug}/... paths.
	// loadApp enforces that the slug matches the token's bound app.
	mux.HandleFunc("GET /v1/apps/{slug}/deploy-tokens", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listDeployTokens))))
	mux.HandleFunc("POST /v1/apps/{slug}/deploy-tokens", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireStepUp(5*time.Minute)(s.createDeployToken)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/deploy-tokens/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.revokeDeployToken))))
	mux.HandleFunc("POST /v1/apps/{slug}/deploy-tokens/{id}/rotate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireStepUp(5*time.Minute)(s.rotateDeployToken)))))

	// PR 6 (issue #190 / IAM-6 / ADR-061) — org-scoped API key surface.
	// Compose s.loadOrg (resolves X-Active-Org / ?org= to a membership)
	// followed by s.authLimited. The OrgAction closed-vocab
	// (OrgActionCreateApiKey, OrgActionRevokeApiKey) gates the member's
	// role; it says nothing about the credential making the call. These
	// routes had no requireScope on the reasoning that the owner/admin
	// role is stricter than api.ScopeAdmin — so an owner's apps:read key
	// minted an admin key here while POST /v1/keys refused it. They
	// carry the same scope and MFA gates as their /v1/keys twins.
	// Cross-org probes collapse to 404 in the Store layer (IDOR-safe).
	// operationIds match the Go SDK method names 1:1 so
	// cmd/sdk-coverage compiles cleanly.
	mux.HandleFunc("GET /v1/orgs/{slug}/keys", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.listOrgAPIKeys)))))
	mux.HandleFunc("POST /v1/orgs/{slug}/keys", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireVerifiedEmail(s.loadOrg(s.requireStepUp(5*time.Minute)(s.createOrgAPIKey)))))))
	mux.HandleFunc("GET /v1/orgs/{slug}/keys/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.getOrgAPIKey)))))
	mux.HandleFunc("DELETE /v1/orgs/{slug}/keys/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.loadOrg(s.revokeOrgAPIKey)))))
	mux.HandleFunc("POST /v1/orgs/{slug}/keys/{id}/rotate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.loadOrg(s.requireStepUp(5*time.Minute)(s.rotateOrgAPIKey))))))
	// An organization's agents and agent policy (ADR-20261101225122): owners
	// and admins manage them, every member reads the policy. The handlers
	// check the role; the scopes match the org key routes above.
	orgAgents := s.orgAgentDeps()
	mux.HandleFunc("GET /v1/orgs/{slug}/agent-connections", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(agentconnections.OrgList(orgAgents))))))
	mux.HandleFunc("DELETE /v1/orgs/{slug}/agent-connections/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.loadOrg(agentconnections.OrgRevoke(orgAgents))))))
	mux.HandleFunc("POST /v1/orgs/{slug}/agent-connections/revoke_all", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.loadOrg(agentconnections.OrgRevokeAll(orgAgents))))))
	mux.HandleFunc("GET /v1/orgs/{slug}/agent-connections/{id}/activity", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(agentconnections.OrgActivity(orgAgents))))))
	mux.HandleFunc("POST /v1/orgs/{slug}/agent-connections/{id}/undo/plan", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(agentconnections.OrgUndoPlan(orgAgents))))))
	mux.HandleFunc("POST /v1/orgs/{slug}/agent-connections/{id}/undo", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.loadOrg(agentconnections.OrgUndo(orgAgents))))))
	mux.HandleFunc("GET /v1/orgs/{slug}/agent-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(agentconnections.GetPolicy(orgAgents))))))
	mux.HandleFunc("PUT /v1/orgs/{slug}/agent-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.loadOrg(agentconnections.PutPolicy(orgAgents))))))

	// Operator-only billing surface (issue #279). The admin allowlist
	// is enforced inside the handler (adminAllows), not just at the
	// middleware — a leaked admin key from a non-operator account
	// would otherwise be able to issue credits.
	mux.HandleFunc("POST /v1/admin/accounts/{id}/credits",
		s.authLimited(s.requireAdminMutation(s.issueCredit)))
	// Operator refund surface. Refunds move money, so this route uses the
	// strict operator-session + recent step-up policy. The handler applies the
	// FAAS_ADMIN_EMAILS allowlist and binds the Polar order to the target
	// account through the local invoice projection before calling the provider.
	mux.HandleFunc("POST /v1/admin/accounts/{id}/refunds",
		s.authLimited(s.requireAdminMutation(s.refundAccount)))
	// AI models Gregale supplies. The supplier write carries a key, so like
	// other credential writes it stays outside the idempotency receipts.
	mux.HandleFunc("GET /v1/admin/ai-models", s.authLimited(s.requireOperatorRead(s.gregaleModels.Catalog)))
	mux.HandleFunc("PUT /v1/admin/ai-models/suppliers/{supplier}", s.authLimited(s.requireAdminCredentialMutation(s.gregaleModels.PutSupplier)))
	mux.HandleFunc("PUT /v1/admin/ai-models/models", s.authLimited(s.requireAdminMutation(s.gregaleModels.PutModel)))
	mux.HandleFunc("PUT /v1/admin/ai-models/allowances", s.authLimited(s.requireAdminMutation(s.gregaleModels.PutAllowances)))
	mux.HandleFunc("POST /v1/admin/accounts/{id}/ai-model-credit", s.authLimited(s.requireAdminRecoveryMutation(s.gregaleModels.GrantCredit)))
	// ADR-361 account abuse hold: an operator places or releases it after
	// reviewing egress abuse. schedd places egress_fanout holds itself.
	mux.HandleFunc("POST /v1/admin/accounts/{id}/abuse-hold",
		s.authLimited(s.requireAdminMutation(s.placeAccountAbuseHold)))
	mux.HandleFunc("DELETE /v1/admin/accounts/{id}/abuse-hold",
		s.authLimited(s.requireAdminMutation(s.releaseAccountAbuseHold)))
	// An operator closes every sandbox session of an account, paused ones
	// included (sandbox beta runbook: revoking the agents flag ends none).
	mux.HandleFunc("POST /v1/admin/accounts/{id}/sandbox-sessions/close",
		s.authLimited(s.requireAdminMutation(s.closeAccountSandboxes)))

	// PR-D / ADR-012 §7 amendment: per-tenant GitHub App webhook
	// secret rotation. Same two-layer gate as issueCredit (scope +
	// email allowlist inside the handler) so a leaked admin key
	// from a non-operator account cannot rotate another tenant's
	// webhook secret.
	mux.HandleFunc("POST /v1/admin/github-webhook-secrets",
		s.authLimited(s.requireAdminMutation(s.handleSetGithubWebhookSecret)))

	// PR-P3: operator-facing billing surface. Same two-layer gate as
	// issueCredit above (scope + email allowlist inside the handler).
	// The Paddle catalog handlers type-assert to paddle.OpProvider; on
	// Stripe the assertion fails and the handler renders a uniform 501.
	// The reconcile endpoint works against any provider that
	// implements billing.Provider.ReconcileUsage (Stripe today; Paddle
	// returns ErrNotImplemented and maps to 501 via the handler).
	mux.HandleFunc("GET /v1/admin/billing-paddle-catalog",
		s.authLimited(s.requireOperatorRead(s.listPaddleCatalog)))
	mux.HandleFunc("POST /v1/admin/billing-paddle-catalog/sync",
		s.authLimited(s.requireAdminMutation(s.syncPaddleCatalog)))
	mux.HandleFunc("DELETE /v1/admin/billing-paddle-catalog",
		s.authLimited(s.requireAdminMutation(s.resetPaddleCatalog)))
	mux.HandleFunc("POST /v1/admin/billing-reconcile/{id}",
		s.authLimited(s.requireAdminMutation(s.reconcileAccount)))
	mux.HandleFunc("GET /v1/admin/billing-paddle-overage/preflight",
		s.authLimited(s.requireOperatorRead(s.paddleOveragePreflight)))

	// Operator observability backend (issue #777 / ADR-091). The
	// /v1/admin/obs/* surface gives the platform owner read-only
	// visibility into fleet state (users, apps, nodes, heartbeats).
	// Every provider read picks one of two policies (ADR
	// 20261023214253): requireOperatorSessionRead for reads that return
	// customer data (an MFA-completed operator session; keys refused),
	// requireOperatorRead for fleet telemetry that names no tenant (an
	// operator key also works). operator_read_policy_test.go pins which
	// route is in which tier. All are GETs; no s.idempotent wrapper.
	// ADR-371: which tenant connected to an address at a time. Operator-only
	// read of the egress flow log.
	mux.HandleFunc("GET /v1/admin/egress-flows",
		s.authLimited(s.requireOperatorSessionRead(s.listEgressFlows)))
	// ADR-20261115090000: an account's abuse risk (hold, sign-up record,
	// links to held accounts, strikes, abuse events) and the recent
	// held-account links for review. Customer data: operator session only.
	mux.HandleFunc("GET /v1/admin/accounts/{id}/risk",
		s.authLimited(s.requireOperatorSessionRead(s.getAccountRisk)))
	mux.HandleFunc("GET /v1/admin/held-links",
		s.authLimited(s.requireOperatorSessionRead(s.listHeldLinks)))
	// ADR-20261223190000: reports about docs pages, from the MCP tool
	// gregale_report_docs_problem. Customer text: operator session only.
	mux.HandleFunc("POST /v1/docs/feedback",
		s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.docsFeedback(docsfeedback.HTTP.Submit)))))
	mux.HandleFunc("GET /v1/admin/docs-feedback",
		s.authLimited(s.requireOperatorSessionRead(s.docsFeedback(docsfeedback.HTTP.List))))
	// Existing apps an app name blocklist matches, for review only; names
	// tenants' apps, so operator session only.
	mux.HandleFunc("GET /v1/admin/app-names/report",
		s.authLimited(s.requireOperatorSessionRead(s.appNameReport)))
	mux.HandleFunc("GET /v1/admin/obs/overview",
		s.authLimited(s.requireOperatorSessionRead(s.obsOverview)))
	mux.HandleFunc("GET /v1/admin/managed-postgres/usage/{account_id}",
		s.authLimited(s.requireOperatorSessionRead(s.getManagedPostgresUsageOperator)))
	mux.HandleFunc("GET /v1/admin/managed-postgres/accounting/{account_id}",
		s.authLimited(s.requireOperatorSessionRead(s.getManagedPostgresAccountingDiagnostics)))
	mux.HandleFunc("POST /v1/admin/managed-postgres/accounting/{account_id}/usage-imports/preview",
		s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireOperator(s.previewManagedPostgresUsageImport)))))
	mux.HandleFunc("POST /v1/admin/managed-postgres/accounting/{account_id}/usage-imports",
		s.authLimited(s.requireAdminMutation(s.applyManagedPostgresUsageImport)))
	mux.HandleFunc("POST /v1/admin/managed-postgres/accounting/{account_id}/reconciliations/preview",
		s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireOperator(s.previewManagedPostgresAccountingReconciliation)))))
	mux.HandleFunc("POST /v1/admin/managed-postgres/accounting/{account_id}/reconciliations",
		s.authLimited(s.requireAdminMutation(s.applyManagedPostgresAccountingReconciliation)))
	mux.HandleFunc("GET /v1/admin/obs/tenants",
		s.authLimited(s.requireOperatorSessionRead(s.obsListTenants)))
	// ADR-20261112170000: resolve a customer-supplied identifier.
	mux.HandleFunc("GET /v1/admin/obs/lookup",
		s.authLimited(s.requireOperatorSessionRead(s.obsLookup)))
	// ADR-20261113123000: customers who are probably stuck.
	mux.HandleFunc("GET /v1/admin/obs/attention",
		s.authLimited(s.requireOperatorSessionRead(s.obsListAttention)))
	// ADR-20261115175927: the operator console's signal actions and the
	// customer's own health view.
	mux.HandleFunc("GET /v1/admin/obs/attention/summary",
		s.authLimited(s.requireOperatorSessionRead(s.obsAttentionSummary)))
	mux.HandleFunc("GET /v1/admin/obs/attention/{id}/contact-draft",
		s.authLimited(s.requireOperatorSessionRead(s.obsAttentionContactDraft)))
	mux.Handle("POST /v1/admin/obs/attention/{id}/dismiss",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.requireSessionPrincipal(s.postObsAttentionDismiss)))))
	mux.Handle("POST /v1/admin/obs/attention/{id}/contact",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.requireSessionPrincipal(s.postObsAttentionContact)))))
	mux.HandleFunc("GET /v1/admin/obs/tenants/{id}/health",
		s.authLimited(s.requireOperatorSessionRead(s.obsTenantHealth)))
	mux.HandleFunc("GET /v1/admin/obs/capacity",
		s.authLimited(s.requireOperatorRead(s.obsCapacity)))
	mux.HandleFunc("GET /v1/admin/obs/tenants/{id}/360",
		s.authLimited(s.requireOperatorSessionRead(s.obsTenant360)))
	mux.HandleFunc("GET /v1/admin/obs/tenants/{id}",
		s.authLimited(s.requireOperatorSessionRead(s.obsGetTenant)))
	mux.HandleFunc("GET /v1/admin/obs/tenants/{id}/activity",
		s.authLimited(s.requireOperatorSessionRead(s.obsTenantActivity)))
	mux.HandleFunc("GET /v1/admin/obs/apps/{id}",
		s.authLimited(s.requireOperatorSessionRead(s.obsAppDetail)))
	mux.HandleFunc("GET /v1/admin/obs/nodes",
		s.authLimited(s.requireOperatorRead(s.obsListNodes)))
	mux.HandleFunc("GET /v1/admin/obs/nodes/{name}/detail",
		s.authLimited(s.requireOperatorSessionRead(s.obsNodeDetail)))
	// ADR-20261121161842: running instances across the fleet, and one by id.
	mux.HandleFunc("GET /v1/admin/obs/instances",
		s.authLimited(s.requireOperatorSessionRead(s.obsListInstances)))
	mux.HandleFunc("GET /v1/admin/obs/instances/{id}",
		s.authLimited(s.requireOperatorSessionRead(s.obsGetInstance)))
	// Fleet wake-latency report (ADR-20261121200409).
	mux.HandleFunc("GET /v1/admin/obs/wake-latency",
		s.authLimited(s.requireOperatorSessionRead(s.obsWakeLatency)))
	// Fleet snapshot health report (ADR-20261122135018).
	mux.HandleFunc("GET /v1/admin/obs/snapshot-health",
		s.authLimited(s.requireOperatorSessionRead(s.obsSnapshotHealth)))
	// Build queue and builder slot report (ADR-20261123163340).
	mux.HandleFunc("GET /v1/admin/obs/build-queue",
		s.authLimited(s.requireOperatorSessionRead(s.obsBuildQueue)))
	// Memory pressure: node headroom, evictions and OOM kills (ADR-20261123190507).
	mux.HandleFunc("GET /v1/admin/obs/memory-pressure",
		s.authLimited(s.requireOperatorSessionRead(s.obsMemoryPressure)))
	// Gateway traffic: status codes, platform errors, wake queues (ADR-20261124093000).
	mux.HandleFunc("GET /v1/admin/obs/gateway-traffic",
		s.authLimited(s.requireOperatorSessionRead(s.obsGatewayTraffic)))
	// Disk pressure: host filesystems, jail tmpfs, journals, guest disks (ADR-20261124150000).
	mux.HandleFunc("GET /v1/admin/obs/disk-pressure",
		s.authLimited(s.requireOperatorSessionRead(s.obsDiskPressure)))
	// Control-plane health: Postgres, backups and WAL, outboxes, pools (ADR-20261126120000).
	mux.HandleFunc("GET /v1/admin/obs/control-plane",
		s.authLimited(s.requireOperatorSessionRead(s.obsControlPlane)))
	// Egress denials and abuse signals, fleet-wide (ADR-20261127100000).
	mux.HandleFunc("GET /v1/admin/obs/egress",
		s.authLimited(s.requireOperatorSessionRead(s.obsEgress)))
	// WAF emergency rule matches by rule and app (ADR-20261202210153 amendment 2).
	mux.HandleFunc("GET /v1/admin/obs/waf-emergency",
		s.authLimited(s.requireOperatorSessionRead(s.obsWAFEmergency)))
	mux.HandleFunc("GET /v1/admin/obs/nodes/{name}/heartbeats",
		s.authLimited(s.requireOperatorRead(s.obsNodeHeartbeats)))
	mux.HandleFunc("GET /v1/admin/obs/nodes/{name}/probe-notifications",
		s.authLimited(s.requireOperatorRead(s.obsNodeProbeNotifications)))
	// PR #4 (ADR-092 §3.6) — per-node wake-latency quantiles.
	// Literal path /wake-latency sits before the SSE /events
	// route; Go 1.22+ mux disambiguates by exact match.
	mux.HandleFunc("GET /v1/admin/obs/nodes/wake-latency",
		s.authLimited(s.requireOperatorRead(s.obsNodeWakeLatency)))
	// PR #2 endpoints (ADR-091 §3.5 + §3.6). Same two-layer gate +
	// MFA as PR #1. Anomalies reads usage_minutes only; rate-limits
	// reads events + the in-process s.apiAuthLimiter snapshot.
	mux.HandleFunc("GET /v1/admin/obs/anomalies",
		s.authLimited(s.requireOperatorSessionRead(s.obsAnomalies)))
	// PR #3 endpoints (ADR-091 §3.7). audit-log/search reads the
	// FK-free audit_log table (the regulator-grade evidence path);
	// events reads the live events table (the live diagnostic path);
	// nodes/events is the SSE mirror of the (deprecated) old
	// /v1/compute-nodes/events path. All three routes inherit the
	// same two-layer gate + MFA chain as PR #1 + PR #2.
	mux.HandleFunc("GET /v1/admin/obs/audit-log/search",
		s.authLimited(s.requireOperatorSessionRead(s.obsAuditLogSearch)))
	mux.HandleFunc("GET /v1/admin/obs/events",
		s.authLimited(s.requireOperatorSessionRead(s.obsEvents)))
	mux.HandleFunc("GET /v1/admin/obs/traces/{trace_id}",
		s.authLimited(s.requireOperatorSessionRead(s.obsTraceLookup)))
	mux.HandleFunc("GET /v1/admin/obs/nodes/events",
		s.authLimited(s.requireOperatorSessionRead(s.obsNodesEventsSSE)))
	mux.HandleFunc("GET /v1/admin/obs/rate-limits",
		s.authLimited(s.requireOperatorSessionRead(s.obsRateLimits)))
	// P5 (operator-side observability mega-PR / Commit 7) —
	// builderd fleet heartbeat + build-queue depth. Today's row
	// count is zero: the underlying writer (pkg/builderd/heartbeat.go)
	// is deferred per the Commit 7 PR risk list — builderd does
	// not currently self-register a compute_nodes row at startup.
	mux.HandleFunc("GET /v1/admin/obs/builder-heartbeats",
		s.authLimited(s.requireOperatorRead(s.obsBuilderHeartbeats)))
	// Obs-Meta + Trace-IDs Mega-PR / C7 — meta-obs health
	// endpoint. Answers the operator's "is the obs stack itself
	// healthy?" question: a JSON snapshot of the audit_log write
	// counters, the operator_intent outcome-missing count, the
	// trace_id completeness ratio, and the Prometheus alert
	// firing count. Same two-layer gate (admin scope + MFA) as
	// the rest of /v1/admin/obs/*; no MFA bypass for this one
	// because the snapshot exposes alert-state metadata.
	mux.HandleFunc("GET /v1/admin/obs/health",
		s.authLimited(s.requireOperatorRead(s.obsHealthHandler)))
	mux.HandleFunc("GET /v1/admin/obs/notification-health", s.authLimited(s.requireOperatorRead(s.obsNotificationHealth)))
	mux.HandleFunc("GET /v1/admin/obs/serving-health", s.authLimited(s.requireOperatorRead(s.obsServingHealth)))
	mux.HandleFunc("GET /v1/admin/obs/rule-health", s.authLimited(s.requireOperatorRead(s.obsRuleHealth)))
	mux.HandleFunc("GET /v1/admin/obs/rule-coverage", s.authLimited(s.requireOperatorRead(s.obsRuleCoverage)))
	mux.HandleFunc("GET /v1/admin/obs/recording-coverage", s.authLimited(s.requireOperatorRead(s.obsRecordingCoverage)))
	mux.HandleFunc("GET /v1/admin/obs/input-health", s.authLimited(s.requireOperatorRead(s.obsInputHealth)))
	mux.HandleFunc("GET /v1/admin/obs/runtime-builds", s.authLimited(s.requireOperatorRead(s.obsRuntimeBuilds)))
	mux.HandleFunc("GET /v1/admin/ops/data-repairs",
		s.authLimited(s.requireOperatorSessionRead(s.getOperatorDataRepairHealth)))
	// Unified incident inbox. This is a read-only correlation projection over
	// the existing deployment, job-run, compute-node, and alert surfaces;
	// it keeps operator triage out of the deployment request path.
	mux.HandleFunc("GET /v1/admin/obs/incidents",
		s.authLimited(s.requireOperatorSessionRead(s.obsIncidents)))
	mux.HandleFunc("GET /v1/admin/obs/incidents/{kind}/{id}/evidence",
		s.authLimited(s.requireOperatorSessionRead(s.obsIncidentEvidence)))
	mux.HandleFunc("GET /v1/admin/obs/incidents/{kind}/{id}/context",
		s.authLimited(s.requireOperatorSessionRead(s.obsIncidentContext)))

	mux.HandleFunc("GET /v1/admin/obs/incidents/platform_alert/response-times", s.authLimited(s.requireOperatorRead(s.obsAlertResponseTimes)))
	mux.HandleFunc("GET /v1/admin/obs/wakes/{wake_id}", s.authLimited(s.requireOperatorSessionRead(s.obsWakeTimeline)))
	mux.HandleFunc("GET /v1/admin/obs/incidents/platform_alert/recurrence", s.authLimited(s.requireOperatorSessionRead(s.obsAlertRecurrence)))
	mux.HandleFunc("GET /v1/admin/obs/collection-history", s.authLimited(s.requireOperatorRead(s.obsAlertCollectionHistory)))
	mux.HandleFunc("GET /v1/admin/obs/incidents/platform_alert/summary", s.authLimited(s.requireOperatorRead(s.obsAlertWorkload)))
	mux.HandleFunc("GET /v1/admin/obs/incidents/platform_alert/{id}/triage-history", s.authLimited(s.requireOperatorRead(s.obsAlertTriageHistory)))

	mux.Handle("POST /v1/admin/obs/incidents/platform_alert/{id}/triage", middleware.TraceID(s.authLimited(s.requireAdminMutation(s.postObsAlertTriage))))

	// P2a + P2b + P2d — operator recovery primitives. All three
	// routes mount under requireScope(admin-only) so the admin
	// allowlist (s.adminAllows at compute_nodes.go:74-86) is the
	// only structural gate. The handlers themselves additionally
	// require ?confirm=true as a tripwire against operator
	// fat-fingering (matches the force-drain --yes ack at
	// commands_compute_nodes.go:249).
	mux.Handle("POST /v1/admin/instances/{id}/force-park",
		middleware.TraceID(s.authLimited(s.requireAdminRecoveryMutation(s.postForcePark))))
	mux.Handle("POST /v1/admin/apps/{slug}/force-cold-boot",
		middleware.TraceID(s.authLimited(s.requireAdminRecoveryMutation(s.postForceColdBoot))))
	// P2d — operator recovery primitive: force-restart kills a
	// wedged live instance + flips the deployment's latest warm +
	// init snapshots stale so the next Wake takes the cold-boot
	// branch. PR #1105 follow-on to PR #1099. Same auth posture
	// (admin scope + MFA + allowlist) and ?confirm=true tripwire
	// as force-park / force-cold-boot above. The TraceID middleware
	// wraps the chain on the same axis as the two above so every
	// inbound force-action carries the same observability trace_id.
	mux.Handle("POST /v1/admin/instances/{id}/force-restart",
		middleware.TraceID(s.authLimited(s.requireAdminRecoveryMutation(s.postForceRestart))))
	// PR #1099 P2 redesign: polling endpoint for the
	// operator_intents rows. NO MFA — mirrors getFireCronRequest
	// at cmd/apid/handlers_fire_cron_request.go:38-83 because the
	// operator is already authenticated via the initial POST; MFA
	// at the polling endpoint would re-auth without operational
	// benefit. Admin scope + s.adminAllows are the only access
	// controls (the admin scope gate is the load-bearing IDOR
	// closure — fleet-level intents with account_id=NULL are
	// visible to any admin).
	mux.HandleFunc("GET /v1/admin/operator-intents/{id}",
		s.authLimited(s.requireOperatorSessionRead(s.getOperatorIntent)))
	// P2c (reclaim-stuck-build) — fleet-level sweep that calls
	// state.Store.SweepStuckRunningBuilds directly (per user
	// decision, NO builderd gRPC server). ?older_than= is
	// clamped to [1m, 60m] so a fat-fingered "1ns" cannot sweep
	// in-flight builds.
	mux.Handle("POST /v1/admin/builds/sweep-stuck",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.postSweepStuckBuilds))))
	// Per-account job-run incident controls. Reads expose bounded lifecycle
	// metadata without task leases or job inputs; cancellation reuses the
	// atomic customer cancellation primitive behind the strict operator policy.
	mux.HandleFunc("GET /v1/admin/ops/jobs/runs",
		s.authLimited(s.requireOperatorSessionRead(s.getOperatorActiveJobRuns)))
	mux.HandleFunc("GET /v1/admin/ops/jobs/runs/{id}",
		s.authLimited(s.requireOperatorSessionRead(s.getOperatorJobRun)))
	mux.Handle("POST /v1/admin/ops/jobs/runs/{id}/cancel",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.postOperatorJobRunCancel))))
	// Deployment incident controls. Reads expose a bounded safe projection;
	// retry/cancel reuse the normal queue primitives behind the strict
	// operator-session policy and are always audited.
	mux.HandleFunc("GET /v1/admin/ops/deployments",
		s.authLimited(s.requireOperatorSessionRead(s.getOperatorDeployments)))
	mux.HandleFunc("GET /v1/admin/ops/deployments/{id}",
		s.authLimited(s.requireOperatorSessionRead(s.getOperatorDeployment)))
	mux.Handle("POST /v1/admin/ops/deployments/{id}/cancel",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.postOperatorDeploymentCancel))))
	mux.Handle("POST /v1/admin/ops/deployments/{id}/retry",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.postOperatorDeploymentRetry))))
	// githubd-owned incident recovery. The read path is MFA-gated and the
	// retry paths use the strict provider-mutation policy; apid never opens or
	// writes githubd's queue tables directly.
	mux.HandleFunc("GET /v1/admin/ops/github/recovery",
		s.authLimited(s.requireOperatorSessionRead(s.getGithubRecoveryStatus)))
	mux.Handle("POST /v1/admin/ops/github/deliveries/{id}/retry",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.postGithubDeliveryRetry))))
	mux.Handle("POST /v1/admin/ops/github/check-updates/{id}/retry",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.postGithubCheckRetry))))
	mux.HandleFunc("GET /v1/admin/ops/object-storage/multipart-recovery",
		s.authLimited(s.requireOperatorSessionRead(s.getOperatorMultipartRecovery)))
	mux.Handle("POST /v1/admin/ops/object-storage/multipart-recovery/{id}/retry",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.postOperatorMultipartRetry))))
	// Account and compute-node lifecycle controls. They are deliberately
	// separate from the read-only /obs namespace and require strict admin
	// mutation authentication plus confirm=true.
	mux.Handle("POST /v1/admin/ops/accounts/{id}/suspend",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.postObsAccountSuspend))))
	mux.Handle("POST /v1/admin/ops/accounts/{id}/restore",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.postObsAccountRestore))))
	mux.Handle("POST /v1/admin/ops/accounts/{id}/revoke-sessions",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.postObsAccountRevokeSessions))))
	mux.Handle("POST /v1/admin/ops/accounts/{id}/reset-mfa",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.postObsAccountResetMFA))))
	mux.Handle("POST /v1/admin/ops/accounts/{id}/revert-email",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.postObsAccountRevertEmail))))
	mux.Handle("POST /v1/admin/ops/accounts/{id}/make-org-owner",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.postObsAccountMakeOrgOwner))))
	// ADR-20261101214152: support raises (or returns to the plan's) a paid
	// billing subject's object-storage ceiling.
	mux.Handle("POST /v1/admin/ops/accounts/{id}/object-storage-ceiling",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.postObsObjectStorageCeiling))))
	// ADR-20261111140000: an operator gives an account a paid plan without a
	// subscription, or ends it.
	mux.Handle("POST /v1/admin/ops/accounts/{id}/complimentary",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.postObsAccountComplimentary))))
	// ADR-20261224104108: an operator grants marketplace test money.
	mux.Handle("POST /v1/admin/ops/accounts/{id}/market-credit",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.postObsMarketCredit))))
	mux.Handle("POST /v1/admin/ops/market/{publisher}/{name}/{action}",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.postObsMarketListing))))
	mux.Handle("POST /v1/admin/ops/nodes/{name}/drain",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.postObsNodeDrain))))
	mux.Handle("POST /v1/admin/ops/nodes/{name}/force-drain",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.postObsNodeForceDrain))))
	mux.Handle("POST /v1/admin/ops/nodes/{name}/activate",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.postObsNodeActivate))))
	mux.Handle("POST /v1/admin/ops/nodes/{name}/retire",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.postObsNodeRetire))))
	// ADR-1027: move or restart a native managed database.
	managedpg.Operations{AdminAllows: s.adminAllows, Intents: s.store, Notifier: s.notif, Audit: s.audit, Log: s.log}.Register(mux, middleware.TraceID, s.authLimited, s.requireAdminMutation)
	// ADR-20261128090000: the operator's static egress address inventory.
	staticegress.Operations{AdminAllows: s.adminAllows, Store: staticEgressInventory(s.store), Notifier: s.notif, Audit: s.audit,
		RestartApp: s.restartAppForStaticEgressMove, Log: s.log}.
		Register(mux, middleware.TraceID, s.authLimited, s.requireOperatorSessionRead, s.requireAdminMutation)

	// ADR-132 — typed runtime configuration. GET is MFA-gated; PATCH and
	// rollback use the strict operator-session policy
	// because the catalog includes security-adjacent deployment posture. Hot
	// values apply in the request; graceful values become durable operations.
	// Filesystem/bootstrap settings remain visible as deployment-managed
	// entries.
	mux.HandleFunc("GET /v1/admin/config",
		s.authLimited(s.requireOperatorSessionRead(s.adminRuntimeConfigList)))
	mux.Handle("PATCH /v1/admin/config/{key}",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.adminRuntimeConfigPatch))))
	mux.Handle("POST /v1/admin/config/{key}/rollback",
		middleware.TraceID(s.authLimited(s.requireAdminMutation(s.adminRuntimeConfigRollback))))
	mux.HandleFunc("GET /v1/admin/config-operations/{id}",
		s.authLimited(s.requireOperatorSessionRead(s.adminRuntimeConfigOperationGet)))
	mux.HandleFunc("GET /v1/admin/config/{key}/revisions",
		s.authLimited(s.requireOperatorSessionRead(s.adminRuntimeConfigRevisions)))
	// ADR-1700 — platform flags. Reads join the catalog, the durable rows,
	// apid's compiled snapshot and per-daemon apply receipts; writes go
	// through PATCH /v1/admin/config/platform_flag.<key>.
	mux.HandleFunc("GET /v1/admin/flags",
		s.authLimited(s.requireOperatorSessionRead(s.platformFlagAdmin.List)))
	mux.HandleFunc("GET /v1/admin/flags/{key}",
		s.authLimited(s.requireOperatorSessionRead(s.platformFlagAdmin.Get)))
	mux.HandleFunc("GET /v1/admin/flags/{key}/decision",
		s.authLimited(s.requireOperatorSessionRead(s.platformFlagAdmin.Decision)))
	mux.HandleFunc("GET /v1/admin/accounts/{id}/flags",
		s.authLimited(s.requireOperatorSessionRead(s.platformFlagAdmin.AccountFlags)))

	// IAM-4 (ADR-035) — auth audit log surface. Read-only; the
	// events table is append-only (spec §5). Scope gating: session
	// cookie (implicitly admin) or any API key carrying {admin,
	// apps:read} (api.ScopesReadSurface). Compute-node admin-only
	// routes are gated separately below.
	mux.HandleFunc("GET /v1/audit-events", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAuditEvents))))
	mux.HandleFunc("GET /v1/audit-events/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAuditEvent))))

	// Issue #755 / PR-6 — audit_log dashboard surface. Reads the
	// FK-free audit_log table (migrations/00163_audit_log.sql),
	// distinct from /v1/audit-events which reads the live events
	// table. Two routes by audience:
	//
	//   - /v1/audit-log: customer-scoped, MFA + apps:read; pinned
	//     to the calling account's ID inside the handler. Same
	//     scope posture as /v1/audit-events.
	//   - /v1/audit-log/all: operator-only; can read across accounts
	//     and opt into account_id IS NULL rows with
	//     ?include_anonymous=true. Cross-tenant data, so an
	//     MFA-completed operator session only (ADR 20261023214253).
	mux.HandleFunc("GET /v1/audit-log", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAuditLog))))
	mux.HandleFunc("GET /v1/audit-log/all", s.authLimited(s.requireOperatorSessionRead(s.listAuditLogAll)))

	// ADR-089 PR-C — background re-seal progress (operator-only,
	// FAAS_REKEY_ENABLED opt-in). Same gate as /v1/audit-log/all
	// (admin scope, no MFA — the operator session is already
	// MFA-gated upstream). The handler returns 503
	// code="rekey_disabled" when the runner is nil (the flag is
	// unset on this host), so the route stays mounted and the
	// operator's dashboard distinguishes "feature is off" from
	// "feature is on and the table is empty". See
	// handlers_rekey.go for the handler body.
	mux.HandleFunc("GET /v1/admin/secrets/rekey-progress",
		s.authLimited(s.requireOperatorRead(s.getRekeyProgress)))

	// Issue #517 / PR-C / ADR-064: customer-facing wake-timeline
	// surface. Sub-resource of /v1/apps/{slug} — same auth chain
	// as the rest of the /v1/apps/* read surface, same §12
	// per-app rate-limit budget. The query keys on the partial
	// index events_wake_id_idx (migrations/00113) for O(frames)
	// latency regardless of events table size.
	mux.HandleFunc("GET /v1/apps/{slug}/wakes/{wake_id}/timeline", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listWakeTimeline))))
	// Issue #463 / ADR-069: customer-facing sidecar lifecycle timeline.
	// The read is backed by the sidecar_name partial indexes and applies
	// the same per-app forge-proof as the wake timeline above.
	mux.HandleFunc("GET /v1/apps/{slug}/sidecars/{sidecar_name}/timeline", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listSidecarTimeline))))

	// Customer secrets (spec §11/G2). Plaintext VALUE flows through PUT
	// over TLS; sealed server-side by handlers_secrets.go.
	mux.HandleFunc("GET /v1/apps/{slug}/secrets", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listSecrets))))
	mux.HandleFunc("GET /v1/apps/{slug}/secret-references", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAppSecretReferences))))
	mux.HandleFunc("PUT /v1/apps/{slug}/secret-references/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(s.setAppSecretReference))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/secret-references/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(s.deleteAppSecretReference))))
	mux.HandleFunc("GET /v1/apps/{slug}/secret-revocations/{revocation_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getSecretRevocation))))
	// Account-scoped sealed-secret list (issue #393). Each row
	// carries the owning app's id and slug so the dashboard can
	// render "foo-app / DATABASE_URL" without a parallel /v1/apps
	// round-trip. Cursor: ?before= is the (app_slug, key) pair
	// encoded as "<slug>|<key>" (the SQL splits it back via
	// split_part). Plaintext NEVER appears in this handler's
	// output (same invariant the per-app handler upholds).
	mux.HandleFunc("GET /v1/secrets", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listSecretsForAccount))))
	mux.HandleFunc("PUT /v1/apps/{slug}/secrets/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(s.duringReleaseStart(s.setSecret)))))
	// ADR-20261026174727: an agent asks the owner for a secret; the value is
	// typed on /cli-auth and never passes through the requester.
	mux.HandleFunc("POST /v1/apps/{slug}/secret-requests", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretRequestSurface...)(s.requestSecretEntry))))
	mux.HandleFunc("POST /v1/apps/{slug}/secret-requests/status", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretRequestSurface...)(s.secretEntryStatus))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/secrets/{key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(s.duringReleaseStart(s.deleteSecret)))))
	// Per-secret rotation (ADR-089 PR-B). Distinct verb from PUT so
	// dashboards filtering on audit kind='secret.rotated' see
	// value-replacement events but not first-time sets. Same
	// scope + MFA posture as secrets:write — losing the new
	// plaintext is the loss-bearing case; the old plaintext was
	// never in a loss position because the row being overwritten
	// is already in the customer's hand.
	mux.HandleFunc("POST /v1/apps/{slug}/secrets/{key}/rotate", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(s.duringReleaseStart(s.rotateAppSecret)))))
	mux.HandleFunc("POST /v1/apps/{slug}/secrets/{key}/undo", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(s.duringReleaseStart(s.undoAppSecret)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/secrets/{key}/versions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(s.purgeAppSecretHistory))))
	// ADR-20261128195037 §3: a person with a fresh authenticator check only.
	mux.HandleFunc("POST /v1/apps/{slug}/env/exec", s.authLimited(s.requireMFA(s.requireEnvExecProof(s.envExecApp))))

	// Per-app private-registry Basic Auth (issue #461 / ADR-062).
	// Password is sealed server-side under namespace "registry_creds";
	// the same host.age recipient apid loads for app secrets is
	// reused — same key file, same in-process lifetime. imaged
	// unseals transiently in the pull path; password NEVER leaves
	// the store plaintext. MFA-gated because the credential can
	// unlock a deploy pipeline.
	mux.HandleFunc("GET /v1/apps/{slug}/registry-credentials",
		s.authLimited(s.requireMFA(s.requireScope(api.ScopesRegistryCredentialsReadSurface...)(s.listRegistryCredentials))))
	mux.HandleFunc("PUT /v1/apps/{slug}/registry-credentials",
		s.authLimited(s.requireMFA(s.requireScope(api.ScopesRegistryCredentialsWriteSurface...)(s.setRegistryCredential))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/registry-credentials",
		s.authLimited(s.requireMFA(s.requireScope(api.ScopesRegistryCredentialsWriteSurface...)(s.deleteRegistryCredential))))
	// The same credentials on a project (ADR-20261205140000): its apps
	// pull with them for the hosts they hold none of their own for.
	mux.HandleFunc("GET /v1/projects/{slug}/registry-credentials",
		s.authLimited(s.requireMFA(s.requireScope(api.ScopesRegistryCredentialsReadSurface...)(s.listProjectRegistryCredentials))))
	mux.HandleFunc("PUT /v1/projects/{slug}/registry-credentials",
		s.authLimited(s.requireMFA(s.requireScope(api.ScopesRegistryCredentialsWriteSurface...)(s.setProjectRegistryCredential))))
	mux.HandleFunc("DELETE /v1/projects/{slug}/registry-credentials",
		s.authLimited(s.requireMFA(s.requireScope(api.ScopesRegistryCredentialsWriteSurface...)(s.deleteProjectRegistryCredential))))

	// Customer env vars (issue #395 / ADR-045). Plaintext VALUE flows
	// through PUT over TLS; persisted as-is (no seal step) by
	// handlers_env.go. env:write is NOT MFA-gated because env vars are
	// explicitly non-sensitive runtime config — the secret surface is
	// the credential store and stays MFA-locked.
	mux.HandleFunc("GET /v1/apps/{slug}/env", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listEnv)))
	mux.HandleFunc("PUT /v1/apps/{slug}/env/{key}", s.authLimited(s.requireScope(api.ScopesEnvWriteSurface...)(s.duringReleaseStart(s.setEnv))))
	mux.HandleFunc("POST /v1/apps/{slug}/env/batch", s.authLimited(s.requireScope(api.ScopesEnvWriteSurface...)(s.duringReleaseStart(s.envBatchHandler()))))
	mux.HandleFunc("GET /v1/apps/{slug}/env/batch/requests/{request_id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.envBatchReceiptHandler())))
	mux.HandleFunc("DELETE /v1/apps/{slug}/env/{key}", s.authLimited(s.requireScope(api.ScopesEnvWriteSurface...)(s.duringReleaseStart(s.deleteEnv))))

	// ADR-117 PR-C: env-diff matrix endpoint. Read-only; not
	// MFA-gated because the surface emits no secret plaintext
	// (only present / value_hash / value-for-env signals). The
	// same ScopesReadSurface gate as listEnv.
	mux.HandleFunc("GET /v1/apps/{slug}/env-diff", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.envDiff)))

	// ADR-1451: config history, rollback and guard. Revisions carry variable
	// values (readable like GET /env) and secret versions, never secret
	// values. Rollback writes variables only, so it takes env:write.
	mux.HandleFunc("GET /v1/apps/{slug}/config/revisions", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listConfigRevisions)))
	mux.HandleFunc("GET /v1/apps/{slug}/config/revisions/{revision}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getConfigRevision)))
	mux.HandleFunc("GET /v1/apps/{slug}/config/guard", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getConfigGuard)))
	mux.HandleFunc("POST /v1/apps/{slug}/config/rollback", s.authLimited(s.requireScope(api.ScopesEnvWriteSurface...)(s.duringReleaseStart(s.rollbackConfig))))
	mux.HandleFunc("GET /v1/apps/{slug}/config/rollback/requests/{request_id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.configRollbackReceiptHandler())))
	// ADR-20261019071733: deploy freezes and release windows. Lifting a
	// freeze, deleting a release gate and changing or removing the approval
	// policy need the admin scope (a person's session or CLI login): a
	// deploy:write key, as CI or an agent holds, cannot switch off the guards
	// it deploys past (ADR-20261020085706 amendment 5).
	mux.HandleFunc("GET /v1/freezes", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listReleaseFreezes)))
	mux.HandleFunc("POST /v1/freezes", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.createReleaseFreeze)))
	mux.HandleFunc("DELETE /v1/freezes/{id}", s.authLimited(s.requireScope(api.ScopesAdminOnly...)(s.liftReleaseFreeze)))
	mux.HandleFunc("GET /v1/apps/{slug}/freeze-status", s.authLimited(s.requireScope(api.ScopesDeploymentReadSurface...)(s.getReleaseFreezeStatus)))
	// Amendment 4: a company organization owns its apps' freezes.
	mux.HandleFunc("GET /v1/apps/{slug}/freezes", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listAppReleaseFreezes)))
	mux.HandleFunc("POST /v1/apps/{slug}/freezes", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.createAppReleaseFreeze)))
	mux.HandleFunc("DELETE /v1/apps/{slug}/freezes/{id}", s.authLimited(s.requireScope(api.ScopesAdminOnly...)(s.liftAppReleaseFreeze)))
	mux.HandleFunc("GET /v1/orgs/{slug}/freezes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.loadOrg(s.listOrgReleaseFreezes)))))
	mux.HandleFunc("POST /v1/orgs/{slug}/freezes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.loadOrg(s.createOrgReleaseFreeze)))))
	mux.HandleFunc("DELETE /v1/orgs/{slug}/freezes/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.loadOrg(s.liftOrgReleaseFreeze)))))
	// ADR-20261019071734: release gates on customer signals.
	mux.HandleFunc("GET /v1/apps/{slug}/release-gates", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listReleaseGates)))
	mux.HandleFunc("POST /v1/apps/{slug}/release-gates", s.authLimited(s.requireScope(api.ScopesDeployWriteSurface...)(s.createReleaseGate)))
	mux.HandleFunc("DELETE /v1/apps/{slug}/release-gates/{name}", s.authLimited(s.requireScope(api.ScopesAdminOnly...)(s.deleteReleaseGate)))
	// Release approvals (ADR-20261020085706).
	mux.HandleFunc("GET /v1/apps/{slug}/release-automation", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.releaseAutomationPolicy)))
	mux.HandleFunc("PUT /v1/apps/{slug}/release-automation", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.releaseAutomationPolicy))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployment-check-policy", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.deploymentCheckPolicy)))
	mux.HandleFunc("PUT /v1/apps/{slug}/deployment-check-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.deploymentCheckPolicy))))
	mux.HandleFunc("GET /v1/apps/{slug}/release-approval-policy", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getReleaseApprovalPolicy)))
	mux.HandleFunc("PUT /v1/apps/{slug}/release-approval-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.putReleaseApprovalPolicy))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/release-approval-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.deleteReleaseApprovalPolicy))))
	mux.HandleFunc("GET /v1/apps/{slug}/release-approvals", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listReleaseApprovals)))
	mux.HandleFunc("GET /v1/deployments/{id}/approvals/sandbox-checks", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listSandboxApprovalChecks)))
	mux.HandleFunc("GET /v1/deployments/{id}/approvals/sandbox-suite-runs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listAPISandboxSuiteRuns))))
	mux.HandleFunc("GET /v1/deployments/{id}/approvals/sandbox-suite-runs/{run}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getAPISandboxSuiteRun))))
	mux.HandleFunc("PUT /v1/deployments/{id}/approvals/sandbox-suite-runs/{run}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.createAPISandboxSuiteRun)))))
	mux.HandleFunc("GET /v1/deployments/{id}/approvals/sandbox-checks/{check}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getSandboxApprovalCheck)))
	mux.HandleFunc("PUT /v1/deployments/{id}/approvals/sandbox-checks/{check}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.createSandboxApprovalCheck)))))
	mux.HandleFunc("GET /v1/deployments/{id}/approvals", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getReleaseApproval)))
	mux.HandleFunc("POST /v1/deployments/{id}/approvals", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.decideReleaseApproval)))))
	// ADR-1448 amendment 1: record a check after a release command whose outcome is unknown.
	mux.HandleFunc("POST /v1/deployments/{id}/release-outcome", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.recordReleaseOutcomeCheck)))))
	// Release diff (ADR-20261021101117).
	mux.HandleFunc("GET /v1/deployments/{id}/diff", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getReleaseDiff)))
	s.registerReleaseNotesRoutes(mux)
	s.registerVisualCheckRoutes(mux)
	s.registerReleaseNotesDeliveryRoutes(mux)
	s.registerMigrationCheckRoutes(mux)
	mux.HandleFunc("GET /v1/deployments/{id}/diff/activations", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listReleaseDiffActivations)))
	// ADR-20261022120744: one release's phase and history.
	mux.HandleFunc("GET /v1/deployments/{id}/timeline", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getReleaseTimeline)))
	mux.HandleFunc("POST /v1/deployments/{id}/check-retries", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.planDeploymentCheckRetry))))
	mux.HandleFunc("POST /v1/deployments/{id}/check-retries/{retry_id}/apply", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.applyDeploymentCheckRetry))))
	mux.HandleFunc("GET /v1/deployments/{id}/check-retries/{retry_id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getDeploymentCheckRetry)))
	mux.HandleFunc("GET /v1/releases/rebuild-lookup", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.lookupReleaseRebuild))))
	mux.HandleFunc("POST /v1/deployments/{id}/rebuilds", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.planDeploymentRebuild)))))
	mux.HandleFunc("POST /v1/deployments/{id}/rebuilds/{rebuild_id}/apply", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.applyDeploymentRebuild)))))
	mux.HandleFunc("GET /v1/deployments/{id}/rebuilds/{rebuild_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getDeploymentRebuild))))
	mux.HandleFunc("GET /v1/deployments/{id}/event-routing-incidents/{incident_id}/impact", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.releaseEventsRoute(releaseevents.Handler.RoutingImpact)))))
	mux.HandleFunc("GET /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.releaseEventsRoute(releaseevents.Handler.RoutingRecovery)))))
	mux.HandleFunc("GET /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/status", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.releaseEventsRoute(releaseevents.Handler.RoutingRecoveryStatus)))))
	mux.HandleFunc("GET /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-handlers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.releaseEventsRoute(releaseevents.Handler.ListIncidentHandlerRetrySelections)))))
	mux.HandleFunc("POST /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.releaseEventsRoute(releaseevents.Handler.RetryRoutingRecoveryItem))))))
	mux.HandleFunc("GET /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.releaseEventsRoute(releaseevents.Handler.ListRetryBatches)))))
	mux.HandleFunc("POST /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.releaseEventsRoute(releaseevents.Handler.CreateRetryBatch)))))
	mux.HandleFunc("GET /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.releaseEventsRoute(releaseevents.Handler.RetryBatch)))))
	mux.HandleFunc("POST /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.releaseEventsRoute(releaseevents.Handler.CancelRetryBatch)))))
	mux.HandleFunc("POST /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handler", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.releaseEventsRoute(releaseevents.Handler.RetryBatchHandler)))))
	mux.HandleFunc("GET /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handlers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.releaseEventsRoute(releaseevents.Handler.ListHandlerRetrySelections)))))
	mux.HandleFunc("POST /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handlers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.releaseEventsRoute(releaseevents.Handler.CreateHandlerRetrySelection)))))
	mux.HandleFunc("GET /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handlers/{selection_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.releaseEventsRoute(releaseevents.Handler.HandlerRetrySelection)))))
	mux.HandleFunc("GET /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handlers/{selection_id}/follow-up", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.releaseEventsRoute(releaseevents.Handler.PreviewHandlerFollowup)))))
	mux.HandleFunc("POST /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handlers/{selection_id}/follow-up", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.releaseEventsRoute(releaseevents.Handler.CreateHandlerFollowup)))))
	mux.HandleFunc("POST /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/retry-batches/{batch_id}/retry-handlers/{selection_id}/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.releaseEventsRoute(releaseevents.Handler.CancelHandlerRetrySelection)))))
	mux.HandleFunc("GET /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/receipt", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.releaseEventsRoute(releaseevents.Handler.RecheckRoutingReceipt)))))
	mux.HandleFunc("POST /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/receipt-watches", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.releaseEventsRoute(releaseevents.Handler.StartReceiptWatch)))))
	mux.HandleFunc("GET /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery/receipt-watches/{watch_id}/review", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.releaseEventsRoute(releaseevents.Handler.ReviewReceiptWatch)))))
	mux.HandleFunc("POST /v1/deployments/{id}/event-routing-incidents/{incident_id}/recovery", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.releaseEventsRoute(releaseevents.Handler.RoutingRecovery)))))
	mux.HandleFunc("GET /v1/deployments/{id}/event-recovery", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.releaseEventsRoute(releaseevents.Handler.PreviewRecovery)))))
	mux.HandleFunc("GET /v1/deployments/{id}/event-handler-check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.releaseEventsRoute(releaseevents.Handler.HandlerCheck)))))
	mux.HandleFunc("POST /v1/deployments/{id}/event-handler-check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.releaseEventsRoute(releaseevents.Handler.HandlerCheck)))))
	mux.HandleFunc("POST /v1/deployments/{id}/event-recovery", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.releaseEventsRoute(releaseevents.Handler.ApplyRecovery))))))
	mux.HandleFunc("GET /v1/deployments/{id}/event-recovery/executions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.releaseEventsRoute(releaseevents.Handler.PreviewExecutionRecovery)))))
	mux.HandleFunc("POST /v1/deployments/{id}/event-recovery/executions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.releaseEventsRoute(releaseevents.Handler.ApplyExecutionRecovery))))))
	mux.HandleFunc("GET /v1/deployments/{id}/event-recovery/executions/{jobID}/items", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.releaseEventsRoute(releaseevents.Handler.ListExecutionRecoveryItems)))))
	// Scheduled releases (ADR-20261021152201).
	mux.HandleFunc("GET /v1/scheduled-releases", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listScheduledReleases)))
	mux.HandleFunc("GET /v1/deployments/{id}/schedule", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getDeploymentSchedule)))
	mux.HandleFunc("PUT /v1/deployments/{id}/schedule", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putDeploymentSchedule))))
	mux.HandleFunc("DELETE /v1/deployments/{id}/schedule", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteDeploymentSchedule))))

	// Data upstreams (ADR-098 §D4 / PR-B). The full handler family is
	// gated on s.dataPlacementEnabled (FAAS_DATA_PLACEMENT=1); when
	// the flag is off, each handler returns 402 plan_feature_gated so
	// pre-PR-B callers see the exact same wire shape as before. The
	// read endpoints (GET) use the read scope; the write endpoints
	// (PUT/DELETE) use ScopesUpstreamWriteSurface, mirroring the env
	// surface's split.
	mux.HandleFunc("GET /v1/apps/{slug}/upstreams", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listUpstreams)))
	mux.HandleFunc("GET /v1/apps/{slug}/upstreams/history", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getUpstreamHistory)))
	mux.HandleFunc("GET /v1/apps/{slug}/upstreams/{id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getUpstream)))
	mux.HandleFunc("PUT /v1/apps/{slug}/upstreams", s.authLimited(s.requireScope(api.ScopesUpstreamWriteSurface...)(s.createUpstream)))
	mux.HandleFunc("DELETE /v1/apps/{slug}/upstreams/{id}", s.authLimited(s.requireScope(api.ScopesUpstreamWriteSurface...)(s.deleteUpstream)))
	mux.HandleFunc("PATCH /v1/apps/{slug}/upstreams/{id}/circuit-breaker", s.authLimited(s.requireScope(api.ScopesUpstreamWriteSurface...)(s.updateUpstreamCircuitBreaker)))

	// Usage.
	// Usage endpoints are narrower than the read surface — a deploy-write
	// CI key doesn't need them. usage:read is the right knob here.
	mux.HandleFunc("GET /v1/usage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesUsageReadSurface...)(s.getUsage))))
	mux.HandleFunc("GET /v1/usage/summary", s.authLimited(s.requireMFA(s.requireScope(api.ScopesUsageReadSurface...)(s.usageSummary))))
	mux.HandleFunc("GET /v1/usage/daily", s.authLimited(s.requireMFA(s.requireScope(api.ScopesUsageReadSurface...)(s.usageDaily))))
	mux.HandleFunc("GET /v1/usage/storage", s.authLimited(s.requireMFA(s.requireScope(api.ScopesUsageReadSurface...)(s.usageStorage))))
	mux.HandleFunc("GET /v1/usage/realtime", s.realtimePreviewRoute(s.authLimited(s.requireMFA(s.requireScope(api.ScopesUsageReadSurface...)(s.realtime.RealtimeUsage)))))
	// Billing history (issue #259). Listing one's own invoices is the
	// same access tier as usage/summary — usage:read is enough.
	// Wrapped in requireMFA for consistency with the other
	// session-cookie routes (IAM-2 / issue #186).
	mux.HandleFunc("GET /v1/invoices", s.authLimited(s.requireMFA(s.requireScope(api.ScopesUsageReadSurface...)(s.listInvoices))))
	mux.HandleFunc("GET /v1/billing/focus", s.authLimited(s.requireMFA(s.requireScope(api.ScopesUsageReadSurface...)(s.exportFOCUSInvoices))))
	mux.HandleFunc("GET /v1/billing/costs", s.authLimited(s.requireMFA(s.requireScope(api.ScopesUsageReadSurface...)(s.getFinancialCosts))))
	mux.HandleFunc("GET /v1/billing/forecast", s.authLimited(s.requireMFA(s.requireScope(api.ScopesUsageReadSurface...)(s.getFinancialForecast))))
	mux.HandleFunc("POST /v1/billing/budgets/preview", s.authLimited(s.requireMFA(s.requireScope(api.ScopesUsageReadSurface...)(s.previewFinancialBudget))))
	mux.HandleFunc("GET /v1/billing/budgets", s.authLimited(s.requireMFA(s.requireScope(api.ScopesUsageReadSurface...)(s.listFinancialBudgets))))
	mux.HandleFunc("POST /v1/billing/budgets", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireFinancialBudgetIdempotency(s.createFinancialBudget)))))
	mux.HandleFunc("GET /v1/billing/budgets/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesUsageReadSurface...)(s.getFinancialBudget))))
	mux.HandleFunc("PUT /v1/billing/budgets/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireFinancialBudgetIdempotency(s.updateFinancialBudget)))))
	mux.HandleFunc("DELETE /v1/billing/budgets/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireFinancialBudgetIdempotency(s.deleteFinancialBudget)))))
	mux.HandleFunc("GET /v1/billing/budgets/{id}/revisions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesUsageReadSurface...)(s.listFinancialBudgetRevisions))))
	mux.HandleFunc("GET /v1/billing/budgets/{id}/channels", s.authLimited(s.requireMFA(s.requireScope(api.ScopesUsageReadSurface...)(s.getFinancialBudgetChannels))))
	mux.HandleFunc("PUT /v1/billing/budgets/{id}/channels", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireFinancialBudgetIdempotency(s.setFinancialBudgetChannels)))))
	mux.HandleFunc("POST /v1/invoices/{id}/refresh", s.authLimited(s.requireMFA(s.requireScope(api.ScopesUsageReadSurface...)(s.postInvoiceRefresh))))
	mux.HandleFunc("POST /v1/invoices/backfill", s.authLimited(s.requireMFA(s.requireScope(api.ScopesUsageReadSurface...)(s.postInvoiceHistoryBackfill))))

	// Billing portal link (issue #253). The URL is a signed-in provider
	// session where the holder cancels the subscription, replaces the card
	// and reads invoices, so it takes what cancelling takes: an admin
	// credential, MFA, a verified email and a recent step-up for a session
	// (ADR-20261103131742 amendment 1). A usage:read key handed it out
	// before. authLimited keeps it open to suspended accounts, which pay
	// through it.
	mux.HandleFunc("GET /v1/billing/portal", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireVerifiedEmail(s.requireStepUp(5*time.Minute)(s.getBillingPortal))))))
	// Customer billing status is a read-only account projection. It must not
	// depend on operator allowlists or provider-specific catalog APIs.

	mux.HandleFunc("GET /v1/orgs/{slug}/billing/status", s.orgBillingRoute(authz.OrgActionView, s.getBillingStatus))
	mux.HandleFunc("GET /v1/orgs/{slug}/usage", s.orgBillingRoute(authz.OrgActionView, s.getUsage))
	mux.HandleFunc("GET /v1/orgs/{slug}/invoices", s.orgBillingRoute(authz.OrgActionManageBilling, s.listInvoices))
	mux.HandleFunc("GET /v1/orgs/{slug}/billing/portal", s.orgBillingRoute(authz.OrgActionChangePlan, s.personOnly("Opening the organization's billing portal", s.getBillingPortal)))
	mux.HandleFunc("PATCH /v1/orgs/{slug}/plan", s.orgBillingRoute(authz.OrgActionChangePlan, s.changeOrgPlan))
	mux.HandleFunc("GET /v1/orgs/{slug}/referrals/checkout", s.orgBillingRoute(authz.OrgActionManageBilling, s.orgReferralCheckout))
	// ADR-20261103131742: invoices and the billing portal follow the
	// organization's billing email, not the member who first paid.
	mux.HandleFunc("PUT /v1/orgs/{slug}/billing/email", s.orgBillingRoute(authz.OrgActionChangePlan, s.putOrgBillingEmail))
	// ADR-20261030093512: an organization billing subject has its own spend cap.
	mux.HandleFunc("GET /v1/orgs/{slug}/overage-cap", s.orgBillingRoute(authz.OrgActionView, s.getOverageCap))
	mux.HandleFunc("POST /v1/orgs/{slug}/overage-cap", s.orgBillingRoute(authz.OrgActionChangePlan, s.personOnly("Raising the organization's overage cap", s.raiseOverageCap)))
	// ADR-20261104204500: an organization billing subject elects egress overage itself.
	mux.HandleFunc("GET /v1/orgs/{slug}/egress-overage", s.orgBillingRoute(authz.OrgActionView, s.getEgressOverage))
	mux.HandleFunc("PUT /v1/orgs/{slug}/egress-overage", s.orgBillingRoute(authz.OrgActionChangePlan, s.personOnly("Changing the organization's egress overage", s.putEgressOverage)))
	// ADR-20261031211500: an organization that owns its resources pays for
	// them, so it holds the costs and budgets for that usage.
	mux.HandleFunc("GET /v1/orgs/{slug}/billing/costs", s.orgFinancialBudgetRoute(false, s.getFinancialCosts))
	mux.HandleFunc("POST /v1/orgs/{slug}/billing/budgets/preview", s.orgFinancialBudgetRoute(false, s.previewFinancialBudget))
	mux.HandleFunc("GET /v1/orgs/{slug}/billing/budgets", s.orgFinancialBudgetRoute(false, s.listFinancialBudgets))
	mux.HandleFunc("POST /v1/orgs/{slug}/billing/budgets", s.orgFinancialBudgetRoute(true, s.createFinancialBudget))
	mux.HandleFunc("GET /v1/orgs/{slug}/billing/budgets/{id}", s.orgFinancialBudgetRoute(false, s.getFinancialBudget))
	mux.HandleFunc("PUT /v1/orgs/{slug}/billing/budgets/{id}", s.orgFinancialBudgetRoute(true, s.updateFinancialBudget))
	mux.HandleFunc("DELETE /v1/orgs/{slug}/billing/budgets/{id}", s.orgFinancialBudgetRoute(true, s.deleteFinancialBudget))
	mux.HandleFunc("GET /v1/orgs/{slug}/billing/budgets/{id}/revisions", s.orgFinancialBudgetRoute(false, s.listFinancialBudgetRevisions))
	mux.HandleFunc("GET /v1/billing/status", s.authLimited(s.requireScope(api.ScopesUsageReadSurface...)(s.getBillingStatus)))

	// Billing retry (issue #242). Closes the customer-trust lie in
	// pkg/mail/account.go:107,150 (the dunning email promises
	// `faas billing retry`; this is what it calls). Session-cookie
	// auth + usage:read scope; the destructive nature of retry is
	// bounded (a single charge attempt against the saved card).
	// MFA-gated for parity with changePlan — retry touches money.
	mux.HandleFunc("POST /v1/billing/retry", s.authLimited(s.requireMFA(s.requireScope(api.ScopesUsageReadSurface...)(s.requireVerifiedEmail(s.postBillingRetry)))))

	// Billing cancel (issue #242). Sets cancel_at_period_end on
	// the account's subscription; account keeps running until
	// period end then downgrades to Free (spec §4.7). Destructive
	// but session-cookie-only — the CLI front-loads the typed-
	// confirm gate from PR #782 ("cancel subscription"). Headless
	// callers can wire their own confirm. MFA-gated for parity
	// with changePlan. Cancelling is a plan change (it downgrades to
	// Free at period end), so it carries changePlan's admin scope and
	// step-up: a usage:read key handed to a cost dashboard must not be
	// able to end the subscription.
	mux.HandleFunc("POST /v1/billing/cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireVerifiedEmail(s.requireStepUp(5*time.Minute)(s.postBillingCancel))))))

	// Credit consumption reducer (issue #279 PR-C). Admin-only +
	// MFA-gated — operator action that mutates money (spec §11). The
	// `idempotent` middleware replays a prior 200 on duplicate
	// Idempotency-Key; the reducer itself is also idempotent at the DB
	// level via the partial unique index on credit_ledger
	// (provider_invoice_id, credit_id) — migration
	// 00058_credit_consumption.sql.
	mux.HandleFunc("POST /v1/invoices/{id}/consume-credits",
		s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.idempotent(s.consumeInvoiceCredits)))))

	// Account-scoped deployments list (M7.5 dashboard).
	mux.HandleFunc("GET /v1/deployments", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listDeployments))))
	mux.HandleFunc("GET /v1/deployments/latest-by-app", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listLatestDeploymentsByApp))))

	// MFA (IAM-2, issue #186). Seven POST endpoints; all on the
	// admin-only scope set because the dashboard never exposes
	// them to non-admin keys. /enroll is NOT wrapped in
	// s.idempotent because the secret + QR + recovery codes
	// must be returned exactly once; replaying a cached response
	// would re-reveal plaintexts the customer already consumed.
	// The /confirm, /verify, /recover, and /disable routes ARE
	// idempotent (no body-shape side effect).
	mux.HandleFunc("POST /v1/account/mfa/enroll", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.mfaEnroll))))
	// Each request must prove its current session's factor. Replaying a
	// cached success would bypass code consumption and CSRF verification.
	mux.HandleFunc("POST /v1/account/mfa/confirm", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.mfaConfirm))))
	mux.HandleFunc("POST /v1/account/mfa/verify", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.mfaVerify))))
	mux.HandleFunc("POST /v1/account/mfa/recover", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.mfaRecover))))
	mux.HandleFunc("POST /v1/account/mfa/recovery-codes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireStepUpStrict(5*time.Minute)(s.mfaRegenerateRecoveryCodes)))))
	mux.HandleFunc("GET /v1/account/sign-in-methods", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listSignInMethods))))
	// Client addresses of past sign-ins: full-access credentials only.
	mux.HandleFunc("GET /v1/account/security-activity", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.getSecurityActivity))))
	mux.HandleFunc("DELETE /v1/account/sign-in-methods/{provider}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireStepUp(5*time.Minute)(s.unlinkSignInMethod)))))
	mux.HandleFunc("POST /v1/account/mfa/disable", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.mfaDisable))))
	mux.HandleFunc("POST /v1/account/mfa/disable-email", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.mfaDisableEmail))))
	// Not on the mfa_pending allowlist: a session from a password reset
	// alone cannot cancel, only one that passed the second factor (F14-1).
	mux.HandleFunc("POST /v1/account/mfa/disable-email-cancel", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.mfaDisableEmailCancel))))
	mux.HandleFunc("/auth/reset/mfa", s.mfaDisableEmailPageRoute())
	mux.HandleFunc("POST /v1/account/mfa/disable-email/confirm", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.mfaDisableEmailConfirm))))

	// Stripe webhook (no auth — Stripe signs requests; for M5 we accept
	// unsigned and trust the network boundary; ADR-007 hardening later).
	mux.HandleFunc("POST /v1/webhooks/stripe", s.stripeWebhook)
	// Paddle webhook (no auth — Paddle signs requests; same trust
	// model as the Stripe path). The handler returns 503 if
	// FAAS_BILLING_PROVIDER != paddle so a misrouted POST from Paddle
	// to a Stripe-only box is visible in logs rather than silently
	// 200'd. Mounted unconditionally so the same apid binary works
	// on either provider; the handler's 503 covers the wrong-provider
	// case.
	mux.HandleFunc("POST /hooks/issue-trackers/linear/{app_id}", s.linearIssueTrackerCallback)
	mux.HandleFunc("POST /v1/webhooks/paddle", s.paddleWebhook)
	// Polar webhook (no auth — Standard Webhooks signs requests). Mounted
	// unconditionally so one apid binary can serve any configured provider.
	mux.HandleFunc("POST /v1/webhooks/polar", s.polarWebhook)

	// Resend bounce/complaint/delivery webhook ingress (issue #246
	// acceptance item 8). Mounted next to the Paddle route — both
	// are HMAC-authenticated public POSTs and the fail-closed 503
	// pattern is identical. The handler reads the raw body, verifies
	// the Svix envelope, replay-checks against webhookdedupe, and
	// dispatches to meter.BounceHandler. No auth middleware — the
	// HMAC *is* the trust boundary.
	mux.HandleFunc("POST /v1/webhooks/resend", s.resendWebhook)

	// Customer inbound webhook ingress (no Gregale auth). The opaque route token
	// identifies an endpoint; the configured provider signature is the trust
	// boundary. Tokens are stored only as SHA-256 digests.
	mux.HandleFunc("PUT /v1/apps/{slug}/inbound-webhooks/{id}/workflow-binding", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.putWebhookWorkflowBinding)))))
	mux.HandleFunc("GET /v1/apps/{slug}/inbound-webhooks/{id}/workflow-binding", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getWebhookWorkflowBinding))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/inbound-webhooks/{id}/workflow-binding", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteWebhookWorkflowBinding))))
	mux.HandleFunc("GET /v1/apps/{slug}/inbound-webhooks/{id}/workflow-receipts/{event_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getWebhookWorkflowReceipt))))
	mux.HandleFunc("PUT /v1/apps/{slug}/inbound-webhooks/{id}/operation-binding", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.endpointOperation(s.operation.PutOperationWebhookBinding))))))
	mux.HandleFunc("GET /v1/apps/{slug}/inbound-webhooks/{id}/operation-binding", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.endpointOperation(s.operation.GetOperationWebhookBinding)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/inbound-webhooks/{id}/operation-binding", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.endpointOperation(s.operation.DeleteOperationWebhookBinding)))))
	// Unauthenticated: any string with the token prefix cost a CP Postgres
	// lookup. Unknown tokens (404) and failed signatures (401) count against
	// a per-IP bucket; a provider delivering valid events is never limited.
	mux.Handle("POST /v1/hooks/{token}", middleware.AuthLimit(middleware.AuthLimitConfig{
		Log:           s.log,
		Window:        time.Minute,
		MaxFailures:   api.InboundWebhookFailuresPerIPPerMinute,
		CountStatuses: []int{http.StatusNotFound, http.StatusUnauthorized},
	})(http.HandlerFunc(s.receiveInboundWebhook)))

	// Operator admin surface (issue #98 / ADR-028). Auth lives in
	// s.adminAllows (email allowlist via FAAS_ADMIN_EMAILS); handlers
	// 403 every request when the allowlist is empty. The scope
	// check is layered on top so a non-admin key never reaches the
	// adminAllows handler. authLimited wraps the per-IP bucket so
	// the routes share the spec §11 10/min/IP budget with the rest
	// of /v1/* — a brute-force on admin routes costs the attacker
	// the same budget they'd burn trying customer keys.
	mux.HandleFunc("GET /v1/compute-nodes", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.listComputeNodes))))
	mux.HandleFunc("GET /v1/compute-nodes/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.getComputeNode))))
	mux.Handle("POST /v1/compute-nodes", middleware.TraceID(s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.idempotent(s.createOrUpdateComputeNode))))))
	mux.Handle("DELETE /v1/compute-nodes/{name}", middleware.TraceID(s.authLimited(s.requireAdminMutation(s.deleteComputeNode))))
	// Workstream B (issue #1184 / ADR-137): drain handler.
	// POST /drain CAS-transitions the node's lifecycle to
	// 'draining' (the recovery arbiter owns the actual
	// instance migration / recreation); GET /drain returns
	// progress (lifecycle + timestamps + drained count).
	// ?wait=1 on POST blocks up to 50s for completion. Auth
	// chain mirrors the rest of /v1/compute-nodes (admin +
	// MFA). The handler lives in handlers_compute_nodes_drain.go
	// — keeping it next to listComputeNodes et al. is the
	// §4 ownership invariant (the apid customer-facing admin
	// CRUD plane, not the legacy /v1/admin/ops/* operator-tools
	// plane).
	mux.HandleFunc("POST /v1/compute-nodes/{name}/drain", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireOperator(s.postComputeNodeDrain)))))
	mux.HandleFunc("GET /v1/compute-nodes/{name}/drain", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireOperator(s.getComputeNodeDrainProgress)))))
	// CP-1: heartbeat history (schedd Heartbeat.Tick writes; the
	// endpoint reads from the append-only compute_node_heartbeats
	// table). Auth chain mirrors the rest of /v1/compute-nodes.
	mux.HandleFunc("GET /v1/compute-nodes/{name}/heartbeats", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.listComputeNodeHeartbeats))))
	// CP-1: SSE stream on compute_node_changed. Operator-only,
	// unfiltered (no per-account scoping — operators want raw
	// fleet upserts, not the dashboard's mixed-workload feed).
	mux.HandleFunc("GET /v1/compute-nodes/events", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.withDeprecation(s.computeNodeEventsHandler)))))

	// M7.5 SSE live-update (ADR-011). Handles session-cookie OR
	// API-key auth itself — the cookie path is for the dashboard,
	// the Bearer path for the CLI. NOT mounted behind s.auth so the
	// cookie flow works without an API-key round trip.
	mux.Handle("GET /v1/events", s.dashboardChain(s.eventsHandler(s.log)))

	// Google OAuth 2.0 Auth (issue #165 PR #2, ADR-032). Routes
	// share the dashboard auth bucket so the §11 10/min/IP budget
	// applies to the OAuth flow as well as the password form.
	mux.Handle("GET /v1/auth/google", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt},
	}, http.HandlerFunc(s.renderGoogleAuthRedirect)))
	mux.Handle("GET /v1/auth/google/callback", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt},
	}, http.HandlerFunc(s.handleGoogleOAuthCallback)))

	// GitHub OAuth dashboard login (issue #165 PR #2, ADR-032).
	// Not the same as /oauth/callback (the GitHub App install-bind
	// flow at handlers_oauth.go). Shares the dashboard auth bucket
	// with the other auth entrypoints so brute-force can't isolate
	// one provider's flow.
	mux.Handle("GET /v1/auth/github", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt},
	}, http.HandlerFunc(s.renderGitHubAuthRedirect)))
	mux.Handle("GET /v1/auth/github/callback", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt},
	}, http.HandlerFunc(s.handleGitHubOAuthCallback)))
	// Issue #419 / ADR-046: sign-in OAuth capability signal for the
	// dashboard. Behind sessionAuth so the response doesn't reveal
	// the configured-provider set to random scanners; behind
	// dashboardChain (not dashboardAuthChain) because the route
	// only returns a 200 with the per-provider enabled flag — it
	// isn't a brute-force surface, and not counting it keeps the
	// §11 auth bucket honest. s.renderAuthCapabilities reads
	// s.oauthConfig (loaded once at boot via (*server).WithOAuthConfig).
	mux.Handle("GET /v1/auth/capabilities", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderAuthCapabilities))))

	// Dashboard surface (M7.5, ADR-011). Lives behind gatewayd-public's
	// /dashboard/* reverse-proxy (spec §11 single-public-listener).
	//
	// Slice 3 wires the magic-link auth flow:
	//   GET  /login            — render the email form
	//   POST /login            — mint token + email it
	//   GET  /auth/verify      — consume token, set session cookie
	//   POST /logout           — clear cookie
	//
	// All other /dashboard/* sit behind sessionAuth → handlers_dashboard.
	auth := &authHandlers{srv: s, log: s.log, loginTTL: s.loginTTL, mailer: s.mailer, domain: s.domain}
	mux.Handle("GET /login", s.dashboardAuthChain(middleware.AuthLimitConfig{
		// CountEveryAttempt: /login returns 200 even for unknown emails
		// (anti-enumeration, see handlers_auth.go), so a 401-only limiter
		// would miss the brute-force signal. Count every attempt instead.
		CountStatuses: []int{middleware.CountEveryAttempt},
	}, http.HandlerFunc(auth.renderLoginForm)))
	// PR #2 (issue #165) replaces the X-Dashboard-Key fallback path
	// with email + password (Argon2id). The new postLoginEmail wires
	// the spec §11 anti-enumeration pad against the same
	// dashboardAuthLimiter as the rest of the auth surface — a
	// brute-force on /login (password path) burns the same bucket as
	// /signup, /login/forgot, /v1/auth/google, and /v1/auth/github.
	mux.Handle("POST /login", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt},
	}, s.fromTrustedOrigin(browserAuthForm(http.HandlerFunc(s.postLoginEmail), auth.finishBrowserLogin))))
	mux.Handle("POST /signup", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt},
	}, s.fromTrustedOrigin(s.sales.WithSignupCode(http.HandlerFunc(s.postSignup)))))
	// GET renders the form the sign-in page's "Forgot password?" link opens
	// (it was 405, production hunt #8).
	mux.Handle("GET "+forgotPasswordPath, s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt},
	}, http.HandlerFunc(auth.renderForgotPasswordForm)))
	mux.Handle("POST /login/forgot", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt},
	}, browserAuthForm(http.HandlerFunc(s.postForgotPassword), auth.finishBrowserForgotPassword)))
	mux.Handle("GET /auth/reset", s.dashboardAuthChain(middleware.AuthLimitConfig{
		// 410 on invalid/expired token; count every attempt so an
		// attacker can't enumerate token shapes faster than the
		// §11 budget.
		CountStatuses: []int{middleware.CountEveryAttempt, http.StatusGone},
	}, http.HandlerFunc(s.renderResetForm)))
	mux.Handle("POST /auth/reset", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt, http.StatusGone},
	}, s.fromTrustedOrigin(http.HandlerFunc(s.postReset))))
	// POST /dashboard/account/set-password is the authed opt-in for
	// OAuth-only customers and the change-password path for everyone
	// else. Behind sessionAuth so the call is anchored to a known
	// account. NOT behind requireStepUpHandler (ADR-140): the only
	// proof may be a password or recent MFA, so a blanket gate
	// locked out the OAuth-only, no-MFA customers the route exists
	// for. The handler picks the proof itself — fresh step-up,
	// current_password, or a 403 when an explicit MFA policy is
	// pending or the account has enrolled MFA. Because
	// current_password is a credential check, the
	// route shares the dashboard's per-IP failure bucket with /login
	// (§11: 10/min/IP, counting the 401s) so a stolen session is not
	// a free oracle for guessing the password.
	mux.Handle("POST /dashboard/account/set-password", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{http.StatusUnauthorized},
	}, s.sessionAuth(http.HandlerFunc(s.postSetPassword))))
	mux.Handle("GET /auth/verify", s.dashboardAuthChain(middleware.AuthLimitConfig{
		// /auth/verify 401s on unknown tokens AND 410s on consumed tokens;
		// count both so an attacker can't cycle through one-time tokens
		// faster than the spec §11 10/min/IP budget.
		CountStatuses: []int{http.StatusUnauthorized, http.StatusGone},
	}, http.HandlerFunc(auth.verify)))
	mux.Handle("POST /auth/verify", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{http.StatusUnauthorized, http.StatusGone},
	}, s.fromTrustedOrigin(http.HandlerFunc(auth.verifyConfirmed))))
	mux.Handle("GET /auth/email-change", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt, http.StatusGone},
	}, http.HandlerFunc(s.emailChangeConfirmForm)))
	mux.Handle("POST /auth/email-change", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt, http.StatusGone},
	}, s.fromTrustedOrigin(http.HandlerFunc(s.confirmEmailChange))))
	mux.Handle("GET /v1/auth/verify-email", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt, http.StatusGone},
	}, http.HandlerFunc(s.verifyEmailConfirm)))
	mux.Handle("POST /v1/auth/verify-email", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt, http.StatusGone},
	}, s.fromTrustedOrigin(http.HandlerFunc(s.verifyEmail))))
	// Programmatic auth surface (issue #311). JSON-only, bearer-key
	// CLI path — three endpoints that share the spec §11 10/min/IP
	// authlimit bucket with the rest of the cookie auth surface.
	// Distinct from the dashboard /login|/signup cookie surface by
	// response shape (ProgrammaticAuthResponse carries api_key, no
	// Set-Cookie header) and by being behind the same authlimit
	// counter so a brute-force on /v1/auth/login burns the same
	// bucket as /login.
	mux.Handle("POST /v1/auth/signup", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt},
	}, s.fromTrustedOrigin(s.sales.WithSignupCode(http.HandlerFunc(s.postV1AuthSignup)))))
	// Claimable deploys (ADR-20261124080000): an agent's anonymous
	// session, an unclaimed account's fresh claim link, and the claim
	// pages. Anonymous sessions count every attempt against the same
	// per-IP auth bucket as sign-up.
	mux.Handle("POST /v1/anonymous/sessions", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt},
	}, http.HandlerFunc(s.claim.Session)))
	mux.HandleFunc("POST /v1/account/claim-link", s.authLimited(func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		s.claim.Link(w, r, actorAccount(r, acct))
	}))
	mux.Handle("GET "+claim.PagePath+"/{token}", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{http.StatusGone},
	}, http.HandlerFunc(s.claim.Page)))
	mux.Handle("POST "+claim.PagePath+"/{token}", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt},
	}, s.fromTrustedOrigin(http.HandlerFunc(s.claim.Request))))
	mux.Handle("GET "+claim.ConfirmPath, s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt, http.StatusGone},
	}, http.HandlerFunc(s.claim.ConfirmPage)))
	mux.Handle("POST "+claim.ConfirmPath, s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt, http.StatusGone},
	}, s.fromTrustedOrigin(http.HandlerFunc(s.claim.Confirm))))
	mux.Handle("POST /v1/auth/login", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt},
	}, s.fromTrustedOrigin(http.HandlerFunc(s.postV1AuthLogin))))
	mux.Handle("POST /v1/referrals/selection", s.dashboardAuthChain(middleware.AuthLimitConfig{CountStatuses: []int{middleware.CountEveryAttempt}}, s.fromTrustedOrigin(http.HandlerFunc(s.sales.SelectCode))))
	mux.Handle("POST /login/magic-link", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt},
	}, s.fromTrustedOrigin(s.sales.WithSignupCode(browserAuthForm(http.HandlerFunc(s.postV1AuthSignupMagicLink), auth.finishBrowserMagicLink)))))
	mux.Handle("POST /v1/auth/signup/magic-link", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt},
	}, s.sales.WithSignupCode(http.HandlerFunc(s.postV1AuthSignupMagicLink))))
	// A logout must come from Gregale itself: a sibling app host could
	// otherwise post it to drop the __Host- session and leave a legacy
	// faas_sid it planted to be read next (security audit 2026-10-27).
	mux.Handle("POST /logout", s.dashboardChain(s.fromTrustedOrigin(http.HandlerFunc(auth.logout))))
	// /oauth/callback is the GitHub App install redirect target
	// (review finding #1+#2 closure for the M7.5 OAuth path).
	// Behind sessionAuth so the bind row is anchored to the
	// logged-in account; behind dashboardChain so it shares the
	// §11 middleware stack with the rest of the cookie-bearing
	// surface. NOT behind s.auth — that's API-key auth, not
	// session-cookie auth, and the redirect URL is hit by a
	// browser.
	mux.Handle("GET "+oauthCallbackPath, s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderOAuthCallback))))
	// Dashboard new-app wizard. The POST is a browser form adapter around
	// the existing app creation and GitHub binding lifecycle; it has its own
	// named CSRF envelope so the installation picker cannot be confused with
	// the account-level Connect GitHub action.
	mux.Handle("POST /dashboard/apps/new", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.createAppFromGitHubWizard))))
	mux.Handle("GET /dashboard/", s.dashboardChain(s.sessionAuth(s.dashboardHandler(s.log))))
	mux.Handle("GET /dashboard", s.dashboardChain(s.sessionAuth(s.dashboardHandler(s.log))))
	mux.Handle("GET /dashboard/agent-mcp", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.reviewHostedMCP))))
	mux.Handle("GET /dashboard/agent-mcp/{id}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.reviewHostedMCP))))
	mux.Handle("POST /dashboard/agent-mcp/{id}", s.dashboardChain(s.sessionAuth(s.requireVerifiedEmailHandler(http.HandlerFunc(s.reviewHostedMCP)))))
	mux.Handle("GET "+dashboardRunPipelinesPath, s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderRunPipelineHistory))))
	mux.Handle("GET "+dashboardRunPipelinesPath+"/{id}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderRunPipelineDetail))))
	mux.Handle("GET "+dashboardRunPipelinesPath+"/{id}/runs/{run}/artifacts/{artifact...}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.downloadDashboardPipelineArtifact))))
	mux.Handle("POST "+dashboardRunPipelinesPath+"/{id}/rerun-preview", s.dashboardChain(s.sessionAuth(s.requireVerifiedEmailHandler(http.HandlerFunc(s.previewDashboardPipelineRerun)))))
	mux.Handle("POST "+dashboardRunPipelinesPath+"/{id}/reruns", s.dashboardChain(s.sessionAuth(s.requireVerifiedEmailHandler(http.HandlerFunc(s.rerunDashboardPipeline)))))
	// ADR 20261022145950: the AI gateway's pages.
	mux.Handle("GET "+aiconsole.Prefix, s.dashboardChain(s.sessionAuth(s.aiConsoleHandler())))
	mux.Handle("GET "+aiconsole.Prefix+"/", s.dashboardChain(s.sessionAuth(s.aiConsoleHandler())))
	console := &storedworkflowconsole.Service{Host: storedWorkflowConsoleHost{server: s}, Log: s.log}
	mux.Handle("GET /dashboard/apps/{slug}/workflows/stored", s.dashboardChain(s.sessionAuth(http.HandlerFunc(console.Show))))
	mux.Handle("GET /dashboard/apps/{slug}/workflows/stored/live-verifications/{run_id}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(console.LiveProgress))))
	mux.Handle("POST /dashboard/apps/{slug}/workflows/stored/live-verifications/{run_id}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(console.CheckLiveProgress))))
	mux.Handle("POST /dashboard/apps/{slug}/workflows/stored/live-suites/{suite_id}/advance", s.dashboardChain(s.sessionAuth(http.HandlerFunc(console.AdvanceLiveSuite))))
	mux.Handle("POST /dashboard/apps/{slug}/workflows/stored/{action}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(console.Act))))
	mux.Handle("GET /dashboard/data", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderDashboardPipelines))))
	mux.Handle("POST /dashboard/data", s.dashboardChain(s.sessionAuth(s.requireVerifiedEmailHandler(http.HandlerFunc(s.dashboardPipelineAction)))))
	mux.Handle("GET /dashboard/apps/{slug}/data-api", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderDashboardDataAPI))))
	mux.Handle("GET /dashboard/apps/{slug}/tasks", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderDashboardAppTasks))))
	mux.Handle("GET /dashboard/apps/{slug}/auth", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderDashboardAuth))))
	mux.Handle("POST /dashboard/apps/{slug}/auth/settings", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardAuthSettings))))
	mux.Handle("POST /dashboard/apps/{slug}/auth/providers", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardAuthProviderEnable))))
	mux.Handle("POST /dashboard/apps/{slug}/auth/providers/{provider}/disable", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardAuthProviderDisable))))
	mux.Handle("POST /dashboard/apps/{slug}/auth/keys", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardAuthKeyCreate))))
	mux.Handle("POST /dashboard/apps/{slug}/auth/keys/{id}/activate", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardAuthKeyActivate))))
	mux.Handle("POST /dashboard/apps/{slug}/auth/keys/{id}/revoke", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardAuthKeyRevoke))))
	mux.Handle("POST /dashboard/apps/{slug}/data-api/refresh", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.refreshDashboardDataAPI))))
	mux.Handle("POST /dashboard/apps/{slug}/data-api/{operation}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.runDashboardDataAPI))))
	mux.Handle("GET /dashboard/apps/{slug}/data-api/types/{id}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.downloadDashboardDataAPITypes))))
	mux.Handle("GET /dashboard/dev-bridges", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderDevBridgesDashboard))))
	mux.Handle("GET /dashboard/service-map", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderServiceMapDashboard))))
	mux.Handle("GET /dashboard/dev-bridges/{id}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderDevBridgesDashboard))))
	mux.Handle("GET /dashboard/apps/{slug}/changes", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderAppChangesDashboard))))
	mux.Handle("GET /dashboard/apps/{slug}/release-safety", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderReleaseSafetyDashboard))))
	// ADR-20261020085706: the page approval notifications link to.
	mux.Handle("GET /dashboard/releases/{id}/approval", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderReleaseApprovalPage))))
	mux.Handle("GET /dashboard/changes/{id}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderEnvironmentChangePage))))
	mux.Handle("GET /dashboard/apps/{slug}/postgres/rehearsals/{run}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardPostgresMigrationRun))))
	mux.Handle("GET /dashboard/apps/{slug}/log-search", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderAppLogSearchDashboard))))
	mux.Handle("GET /dashboard/dashboards", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderCustomDashboards))))
	mux.Handle("GET /dashboard/dashboards/{id}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderCustomDashboard))))
	mux.Handle("GET /dashboard/incidents", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderIncidents))))
	mux.Handle("GET /dashboard/incidents/{id}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderIncident))))
	mux.Handle("POST /dashboard/incidents/{id}/acknowledge", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardIncidentAcknowledge))))
	mux.Handle("POST /dashboard/incidents/{id}/notes", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardIncidentNote))))
	mux.Handle("GET /dashboard/releases/{id}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderReleasePage))))
	mux.Handle("GET /dashboard/apps/{slug}/preview-production/{id}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderPreviewProductionReview))))
	mux.Handle("GET /dashboard/apps/{slug}/custom-metrics", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderCustomMetricsDashboard))))
	mux.Handle("POST /dashboard/dev-bridges/{id}/revoke", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.revokeDevBridgeDashboard))))
	// ADR-20261116163508: the Support access page.
	mux.Handle("GET /dashboard/support-access", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderSupportAccessDashboard))))
	mux.Handle("POST /dashboard/support-access/{org}/grants", s.dashboardChain(s.sessionAuth(s.requireStepUpHandler(5*time.Minute)(http.HandlerFunc(s.dashboardSupportAccessPost)))))
	mux.Handle("POST /dashboard/support-access/{org}/grants/{id}/revoke", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardSupportAccessPost))))
	mux.Handle("POST /dashboard/support-access/{org}/requests/{id}/approve", s.dashboardChain(s.sessionAuth(s.requireStepUpHandler(5*time.Minute)(http.HandlerFunc(s.dashboardSupportAccessPost)))))
	mux.Handle("POST /dashboard/support-access/{org}/requests/{id}/decline", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardSupportAccessPost))))

	// PR-B bind picker UX (handlers_install_github.go). Both routes
	// are cookie-session-authenticated (NOT API-key auth — the
	// dashboard renders them, no Bearer token is in scope) and
	// share the §11 middleware stack via dashboardChain. They live
	// under /v1/* so cmd/gatewayd-internal/proxy.go:isApidPath already
	// forwards them; the §11 anti-takeover proof (session.github_login
	// == install.account.login) is enforced in the handlers.
	mux.Handle("GET /v1/install/connections", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.manageGitHubAccountConnections))))
	mux.Handle("DELETE /v1/install/connections/{installationID}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.manageGitHubAccountConnections))))
	mux.Handle("POST /v1/install/connections/{installationID}/verify", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.manageGitHubAccountConnections))))
	mux.Handle("POST /v1/install/repos/list", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.listInstallableRepos))))
	mux.Handle("POST /v1/apps/{slug}/install/bind", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.bindAppToRepo))))
	// Customer-facing connection management. GET returns the current
	// installation/binding health and mints the named CSRF token used by
	// the sync and disconnect actions. Mutations remain session-cookie
	// authenticated so a GitHub connection cannot be changed with a
	// leaked deploy API key.
	mux.Handle("GET /v1/apps/{slug}/install", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.getGitHubInstallStatus))))
	mux.Handle("GET /v1/apps/{slug}/install/bind", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.getGitHubInstallStatus))))
	mux.Handle("DELETE /v1/apps/{slug}/install/bind", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.unbindGitHubApp))))
	mux.Handle("POST /v1/apps/{slug}/install/sync", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.syncGitHubApp))))
	mux.Handle("POST /v1/apps/{slug}/install/activity/retry", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.retryGitHubActivity))))
	// Customer automation surface. These aliases deliberately use a
	// dedicated bearer scope and reject session cookies, so CLI/CI callers
	// can manage a connection without weakening the browser CSRF contract.
	mux.HandleFunc("GET /v1/github/repos", s.authLimited(s.requireMFA(s.requireBearer(s.requireScope(api.ScopesGithubManageSurface...)(s.listGitHubRepositories)))))
	mux.HandleFunc("GET /v1/apps/{slug}/github", s.authLimited(s.requireMFA(s.requireBearer(s.requireScope(api.ScopesGithubManageSurface...)(s.getGitHubConnection)))))
	mux.HandleFunc("GET /v1/apps/{slug}/github/pushes/{commit_sha}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getGitHubPushRelease))))
	mux.HandleFunc("POST /v1/apps/{slug}/github/pushes/{commit_sha}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getGitHubPushRelease))))
	mux.HandleFunc("GET /v1/apps/{slug}/github/deployment-policy", s.authLimited(s.requireMFA(s.requireBearer(s.requireScope(api.ScopesGithubManageSurface...)(s.getGitHubDeployPolicy)))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/github/deployment-policy", s.authLimited(s.requireMFA(s.requireBearer(s.requireScope(api.ScopesGithubManageSurface...)(s.patchGitHubDeployPolicy)))))
	mux.HandleFunc("POST /v1/apps/{slug}/github/bind", s.authLimited(s.requireMFA(s.requireBearer(s.requireScope(api.ScopesGithubManageSurface...)(s.requireVerifiedEmail(s.idempotent(s.bindGitHubConnection)))))))
	mux.HandleFunc("POST /v1/apps/{slug}/github/sync", s.authLimited(s.requireMFA(s.requireBearer(s.requireScope(api.ScopesGithubManageSurface...)(s.requireVerifiedEmail(s.idempotent(s.syncGitHubConnection)))))))
	mux.HandleFunc("POST /v1/apps/{slug}/github/activity/retry", s.authLimited(s.requireMFA(s.requireBearer(s.requireScope(api.ScopesGithubManageSurface...)(s.idempotent(s.retryGitHubConnectionActivity))))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/github", s.authLimited(s.requireMFA(s.requireBearer(s.requireScope(api.ScopesGithubManageSurface...)(s.idempotent(s.disconnectGitHubConnection))))))
	// Server-rendered dashboard forms for the same customer-scoped
	// connection actions. These redirect back with a flash instead of
	// leaving a browser on a JSON response.
	mux.Handle("POST /dashboard/apps/{slug}/github/sync", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardGitHubSync))))
	mux.Handle("POST /dashboard/apps/{slug}/deployment-check-policy", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardSaveDeploymentChecks))))
	mux.Handle("POST /dashboard/apps/{slug}/github/disconnect", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardGitHubDisconnect))))
	mux.Handle("POST /dashboard/apps/{slug}/github/activity/retry", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardGitHubRetry))))
	mux.Handle("POST /dashboard/apps/{slug}/preview/{previewSlug}/destroy", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardDestroyPreview))))
	// Issue #961 / Mega-B PR-3 — GET /v1/templates is the dashboard's
	// source of truth for the template catalog (handlers_templates.go).
	// Mirrors cmd/gregale/templates.Names without importing the CLI's
	// main package; the dashboard and the CLI read the same
	// 17-entry list through independent paths.
	mux.Handle("GET /v1/templates", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.listTemplates))))
	// ADR-20261206162856: a one-click starter's archive, for the console's
	// new-app wizard to upload. Same cookie-session gate as the catalog.
	mux.Handle("GET /v1/templates/{name}/archive", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.templateArchive))))

	// PR-C: /oauth/code-callback is the user-to-server OAuth callback
	// (the "Connect GitHub" button flow). Sibling of /oauth/callback
	// (the GitHub App install callback). Like /oauth/callback, it
	// sits behind sessionAuth + dashboardChain — cookie-scoped,
	// no Bearer token, same §11 middleware stack. See
	// handlers_oauth_code_callback.go for the full rationale on
	// why this is a separate route from /oauth/callback.
	mux.Handle("GET "+oauthCodeCallbackPath, s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.renderOAuthCodeCallback))))
	mux.Handle("POST /v1/gitlab/connect", s.dashboardChain(s.sessionAuth(s.fromTrustedOrigin(http.HandlerFunc(s.startGitLabOAuth)))))
	mux.Handle("GET "+gitLabOAuthCallbackPath, s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.finishGitLabOAuth))))
	mux.Handle("GET /v1/gitlab/connection", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.getGitLabOAuthConnection))))
	mux.Handle("DELETE /v1/gitlab/connection", s.dashboardChain(s.sessionAuth(s.fromTrustedOrigin(http.HandlerFunc(s.deleteGitLabOAuthConnection)))))
	mux.Handle("POST /v1/gitlab/disconnect", s.dashboardChain(s.sessionAuth(s.fromTrustedOrigin(http.HandlerFunc(s.disconnectGitLabOAuthFromDashboard)))))
	// /dashboard/install/connect mints the CSRF state cookie and
	// redirects the dashboard's "Connect GitHub" button to GitHub's
	// authorize URL. POST so it can't be triggered by an opportunistic
	// <img src=…> (defense-in-depth against CSRF-on-GET).
	mux.Handle("POST /dashboard/install/connect", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.startConnectGitHub))))

	// G6 dashboard delete/restore (spec §17 G6, ADR-021). Both POSTs
	// require the confirm_token form field (validated inside the
	// handler) and sit behind sessionAuth so the call is anchored to
	// the logged-in account. The handlers reuse scheduleDeletion /
	// cancelDeletion from handlers_account.go so audit, email, and
	// notification side-effects match the REST API path bit-for-bit.
	mux.Handle("POST /dashboard/account/delete", s.dashboardChain(s.sessionAuth(s.requireStepUpHandler(5*time.Minute)(http.HandlerFunc(s.dashboardDelete)))))
	mux.Handle("POST /dashboard/account/sessions/{id}/revoke", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardRevokeSession))))
	mux.Handle("POST /dashboard/account/providers/{provider}/unlink", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardUnlinkProvider))))
	mux.Handle("POST /dashboard/account/providers/{provider}/link", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardLinkProvider))))
	mux.Handle("POST /dashboard/account/trusted-browsers/forget-all", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardForgetAllTrustedBrowsers))))
	mux.Handle("POST /dashboard/account/trusted-browsers/{id}/forget", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardForgetTrustedBrowser))))
	mux.Handle("POST /dashboard/account/display-name", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardSetDisplayName))))
	// The form turns a wrong password into a redirect, so every attempt
	// counts against the per-IP bucket shared with /login.
	mux.Handle("POST /dashboard/account/email", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt},
	}, s.sessionAuth(http.HandlerFunc(s.dashboardRequestEmailChange))))
	mux.Handle("POST /dashboard/account/verify-email/resend", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardResendVerification))))
	mux.Handle("POST /dashboard/account/restore", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardRestore))))
	// TOTP challenge for mfa_pending sessions (sessionAuth confines them
	// here). The POST shares the dashboard's per-IP auth-failure bucket
	// and answers a wrong code with 401, so guesses count against §11's
	// 10/min/IP budget like /login does.
	mux.Handle("GET /dashboard/mfa", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardMFA))))
	mux.Handle("GET /dashboard/account/mfa", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardMFASettings))))
	mux.Handle("GET /dashboard/invitations/{token}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardInvitation))))
	// The CLI hands an organization's ownership transfer and deletion to
	// these confirm pages (ADR-20261128150000).
	mux.Handle(postgresaccess.OrganizationDashboardPattern, s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardOrganizationPostgres))))
	mux.Handle("GET /dashboard/orgs/{slug}/transfer", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardOrgTransfer))))
	mux.Handle("GET /dashboard/orgs/{slug}/delete", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardOrgDelete))))
	mux.Handle("GET /dashboard/orgs/{slug}/move", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardOrgMove))))
	mux.Handle("GET /dashboard/orgs/{slug}/convert", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardOrgConvert))))
	mux.Handle("GET /dashboard/orgs/{slug}/owners/add", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardOrgOwnerAdd))))
	mux.Handle("GET /dashboard/orgs/{slug}/owners/remove", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardOrgOwnerRemove))))
	mux.Handle("POST /dashboard/mfa", s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{http.StatusUnauthorized},
	}, s.sessionAuth(http.HandlerFunc(s.dashboardMFAVerify))))
	// Issue #248 slice A: revoke an account-owned API key from the
	// dashboard. The handler verifies its dedicated named CSRF cookie and
	// a typed key-prefix confirmation before calling the REST revocation core.
	mux.Handle("POST /dashboard/account/keys/{id}/delete", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardDeleteKey))))
	// Issue #248 slice B: route account-page plan changes through the
	// provider-confirmed checkout or portal flow. The local plan changes
	// only after the provider webhook confirms the operation.
	mux.Handle("POST /dashboard/postgres/overage", s.dashboardChain(s.sessionAuth(s.requireVerifiedEmailHandler(s.requireStepUpHandler(5*time.Minute)(http.HandlerFunc(s.dashboardPostgresOverage))))))
	mux.Handle("POST /dashboard/orgs/{slug}/github/{installationID}/disconnect", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardDisconnectOrgGitHub))))
	mux.Handle("POST /dashboard/account/plan", s.dashboardChain(s.sessionAuth(s.requireVerifiedEmailHandler(http.HandlerFunc(s.dashboardAccountPlan)))))
	// Issue #561 — spend cap self-service form. Same CSRF-envelope
	// envelope shape as dashboardDelete (see cmd/apid/dashboard_delete.go).
	// Step-up gate matches dashboardDelete: a hostile actor with a
	// stolen post-MFA-clear browser session (PR #653 threat change 6,
	// ADR-077) cannot silently disable the customer's cap. The 5-minute
	// TTL is the standard sensitive-op window (review finding #10).
	mux.Handle("POST /dashboard/raise-overage-cap", s.dashboardChain(s.sessionAuth(s.requireStepUpHandler(5*time.Minute)(http.HandlerFunc(s.dashboardRaiseOverageCap)))))
	// Free → paid hosted-checkout hand-off (dashboard_upgrade.go). Same
	// step-up posture as PATCH /v1/account/plan: starting a checkout is
	// a billing mutation even though the plan only flips on the webhook.
	mux.Handle("POST /dashboard/upgrade", s.dashboardChain(s.sessionAuth(s.requireVerifiedEmailHandler(s.requireStepUpHandler(5*time.Minute)(http.HandlerFunc(s.dashboardUpgrade))))))
	// Issue #791 PR-E / ADR-090 closure — fire-now from the
	// dashboard's cron section. Same CSRF-envelope shape as the
	// form POSTs above (the form-render path in renderAppDetail
	// mints the token via IssueForAuthenticated; the handler
	// verifies via VerifyAuthenticated). No requireStepUp — a
	// fire-now is the same intent as a cron firing on schedule,
	// so the MFA-then-fire posture is correct, not step-up.
	// Parses the cron id out of the URL slug inside the handler
	// (Go 1.22+ mux needs concrete segment counts; the
	// /crons/{id}/fire-now suffix is the path tail).
	mux.Handle("POST /dashboard/apps/{slug}/crons/{id}/fire-now", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardFireCron))))
	mux.Handle("POST /dashboard/apps/{slug}/crons/{id}/policy", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardUpdateCronSchedulePolicy))))
	// G2 / issue #1397 — the combined env + secrets editor uses
	// form-encoded POST adapters because browsers cannot submit PUT or
	// DELETE forms. Each adapter verifies its own named CSRF envelope and
	// then delegates to the corresponding JSON handler, preserving the
	// existing validation, quota, audit, and RFC 7807 behavior.
	mux.Handle("POST /dashboard/apps/{slug}/env", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardSetEnv))))
	mux.Handle("POST /dashboard/apps/{slug}/env/{key}/delete", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardDeleteEnv))))
	mux.Handle("POST /dashboard/apps/{slug}/secrets", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardSetSecret))))
	mux.Handle("POST /dashboard/apps/{slug}/secret-references", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardSetSecretReference))))
	mux.Handle("POST /dashboard/apps/{slug}/secret-references/{key}/delete", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardDeleteSecretReference))))
	mux.Handle("POST /dashboard/apps/{slug}/secrets/{key}/delete", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardDeleteSecret))))
	mux.Handle("POST /dashboard/apps/{slug}/secrets/{key}/rotate", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardRotateSecret))))
	// G8 / issue #1397 — outbound webhook forms. All mutations use the
	// existing JSON handlers through a named dashboard CSRF envelope, so
	// validation, ownership, plan gates, audit rows, and RFC 7807 errors
	// stay identical to the API/CLI paths.
	mux.Handle("POST /dashboard/apps/{slug}/webhooks", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardCreateAppWebhook))))
	mux.Handle("POST /dashboard/apps/{slug}/webhooks/{id}/toggle", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardToggleAppWebhook))))
	mux.Handle("POST /dashboard/apps/{slug}/webhooks/{id}/delete", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardDeleteAppWebhook))))
	mux.Handle("POST /dashboard/apps/{slug}/webhooks/{id}/rotate-secret", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardRotateAppWebhookSecret))))
	mux.Handle("POST /dashboard/apps/{slug}/webhooks/{id}/deliveries/{did}/retry", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardRetryAppWebhookDelivery))))
	// G9 / issue #1397 — tenant-surface and hostname form adapters. The
	// page uses the same JSON handlers as the CLI/API and a named CSRF
	// envelope for every state-changing form.
	mux.Handle("POST /dashboard/apps/{slug}/tenant-surfaces", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardCreateTenantSurface))))
	mux.Handle("POST /dashboard/apps/{slug}/tenant-surfaces/{id}/delete", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardDeleteTenantSurface))))
	mux.Handle("POST /dashboard/apps/{slug}/tenant-surfaces/{id}/hostnames", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardAddTenantHostname))))
	mux.Handle("POST /dashboard/apps/{slug}/tenant-surfaces/{id}/hostnames/{hostname}/delete", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardRemoveTenantHostname))))
	// G9 / issue #1397 — traffic mirror form adapters.
	mux.Handle("POST /dashboard/apps/{slug}/mirrors", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardCreateMirrorRule))))
	mux.Handle("POST /dashboard/apps/{slug}/mirrors/{id}/toggle", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardToggleMirrorRule))))
	mux.Handle("POST /dashboard/apps/{slug}/mirrors/{id}/delete", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardDeleteMirrorRule))))
	// G10 / issue #1397 — object-storage forms. These adapters use the
	// existing bucket/object/signed-URL handlers and a named CSRF envelope;
	// the signed URL is rendered only in the immediate response, never in a
	// redirect query or persisted dashboard state.
	mux.Handle("POST /dashboard/apps/{slug}/storage/buckets", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardCreateStorageBucket))))
	mux.Handle("POST /dashboard/apps/{slug}/storage/buckets/{bucket}/delete", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardDeleteStorageBucket))))
	mux.Handle("POST /dashboard/apps/{slug}/storage/objects/delete", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardDeleteStorageObject))))
	mux.Handle("POST /dashboard/apps/{slug}/storage/signed-url", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardSignStorageObject))))
	// G6 / issue #1397 — app instance lifecycle controls. The GET page
	// mints a named CSRF envelope; this form adapter verifies it before
	// applying the same app-scoped park/wake/restart transitions as the
	// v1 endpoints.
	mux.Handle("POST /dashboard/apps/{slug}/instances/{action}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardInstanceAction))))
	// G4 / issue #1397 — edge-rule forms. Each adapter verifies the
	// named dashboard CSRF envelope and delegates to the existing JSON
	// edge-rule handler, preserving ownership, validation, quotas, and
	// RFC7807 problem responses.
	mux.Handle("POST /dashboard/apps/{slug}/edge-rules", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardCreateEdgeRule))))
	// Request tracing is account-scoped and read-only, but uses the same
	// named CSRF envelope as the other edge-rule forms.
	mux.Handle("POST /dashboard/apps/{slug}/edge-rules/trace", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardTraceEdgeRules))))
	mux.Handle("GET "+api.MCPCatalogOAuthBrowserCallbackPath, s.dashboardChain(http.HandlerFunc(s.dashboardMCPOAuthCallbackAuth)))
	mux.Handle("POST /dashboard/mcp/apps/{slug}/alerts/{id}/pagerduty-acknowledgements", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardMCPPagerDutyAcknowledgementsAction))))
	mux.Handle("POST /dashboard/mcp/apps/{slug}/alerts/{id}/pagerduty", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardMCPPagerDutyAction))))
	mux.Handle("POST /dashboard/mcp/apps/{slug}/alerts/{id}/reminder-defaults", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardMCPReminderDefaultsAction))))
	mux.Handle("POST /dashboard/mcp/apps/{slug}/alerts/{id}/fallback", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardMCPFallbackAction))))
	mux.Handle("POST /dashboard/mcp/apps/{slug}/incidents/{id}/attention-actions", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardMCPAttentionAction))))
	mux.Handle("POST /dashboard/mcp/apps/{slug}/notifications/actions", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardMCPNotificationAction))))
	mux.Handle("POST /dashboard/mcp/apps/{slug}/maintenance", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardMCPMaintenanceAction))))
	mux.Handle("POST /dashboard/mcp/apps/{slug}/maintenance/{id}/cancel", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardMCPMaintenanceAction))))
	mux.Handle("POST /dashboard/mcp/apps/{slug}/alerts", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardMCPAlertAction))))
	mux.Handle("POST /dashboard/mcp/apps/{slug}/alerts/{id}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardMCPAlertAction))))
	mux.Handle("POST /dashboard/mcp/apps/{slug}/oauth", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardMCPOAuthAction))))
	mux.Handle("POST /dashboard/mcp/retirements/{id}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardMCPRetirementAction))))
	mux.Handle("POST /dashboard/apps/{slug}/edge-rules/{id}/toggle", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardToggleEdgeRule))))
	// ADR-960: switch a rule between log and enforce mode.
	mux.Handle("POST /dashboard/apps/{slug}/edge-rules/{id}/mode", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardSetEdgeRuleMode))))
	mux.Handle("POST /dashboard/apps/{slug}/edge-rules/{id}/delete", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardDeleteEdgeRule))))
	// ADR-091 amendment 2026-10-30: edit a rule, roll the set back, manage lists.
	mux.Handle("POST /dashboard/apps/{slug}/edge-rules/{id}/edit", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardEditEdgeRule))))
	mux.Handle("POST /dashboard/apps/{slug}/edge-rules/rollback", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardRollbackEdgeRules))))
	mux.Handle("POST /dashboard/apps/{slug}/edge-rule-lists", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardCreateEdgeRuleList))))
	mux.Handle("POST /dashboard/apps/{slug}/edge-rule-lists/{name}/update", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardUpdateEdgeRuleList))))
	mux.Handle("POST /dashboard/apps/{slug}/edge-rule-lists/{name}/delete", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardDeleteEdgeRuleList))))
	mux.Handle("POST /dashboard/apps/{slug}/edge-rules/{id}/waf-exclusions", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardExcludeEdgeWAFRule))))
	mux.Handle("POST /dashboard/apps/{slug}/edge-rules/{id}/waf-block", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardBlockEdgeWAFRule))))
	mux.Handle("POST /dashboard/apps/{slug}/edge-rules/security-headers", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardSecurityHeaders))))
	// ADR-986: protection recipes add one ordinary rule, in log mode by default.
	// The recipe id is a form field: a path segment would conflict with
	// /edge-rules/{id}/toggle.
	mux.Handle("POST /dashboard/apps/{slug}/edge-rules/recipes", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardApplyEdgeRuleRecipe))))
	mux.Handle("POST /dashboard/apps/{slug}/edge-protection/attack-mode", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardSetEdgeAttackMode))))
	// G7 / issue #1397 — queue dead-letter replay. The handler verifies
	// the dashboard's named CSRF envelope before delegating to the same
	// account-scoped store transition as the JSON API endpoint.
	mux.Handle("POST /dashboard/apps/{slug}/queues/dead_letter/{id}/replay", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardQueueDeadLetterReplay))))
	mux.Handle("POST /dashboard/jobs/{name}/policy", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardUpdateJobSchedulePolicy))))
	mux.Handle("POST /dashboard/jobs/{name}/runs/{id}/replay-failed", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardReplayFailedJobRun))))
	// Unified customer failure inbox. These actions use the same named CSRF
	// envelope and source transition as the app-scoped JSON DLQ endpoints.
	mux.Handle("POST "+dashboardEventDetailReplayPath, s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardReplayEventRecipient))))
	mux.Handle("POST "+dashboardEventRoutingRetryPath, s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardRetryEventRouting))))
	mux.Handle("POST /dashboard/failed-events/replay-all", s.dashboardChain(s.sessionAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.dashboardFailedEventsBulkAction(w, r, "replay")
	}))))
	mux.Handle("POST /dashboard/failed-events/discard-all", s.dashboardChain(s.sessionAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.dashboardFailedEventsBulkAction(w, r, "discard")
	}))))
	mux.Handle("POST /dashboard/failed-events/replay-selected", s.dashboardChain(s.sessionAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.dashboardFailedEventsSelectedAction(w, r, "replay")
	}))))
	mux.Handle("POST /dashboard/failed-events/discard-selected", s.dashboardChain(s.sessionAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.dashboardFailedEventsSelectedAction(w, r, "discard")
	}))))
	mux.Handle("POST /dashboard/failed-events/{slug}/{id}/replay", s.dashboardChain(s.sessionAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.dashboardFailedEventAction(w, r, "replay")
	}))))
	mux.Handle("POST /dashboard/failed-events/{slug}/{id}/discard", s.dashboardChain(s.sessionAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.dashboardFailedEventAction(w, r, "discard")
	}))))
	mux.Handle("POST /dashboard/failed-events/account/{id}/replay", s.dashboardChain(s.sessionAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.dashboardAccountFailedEventAction(w, r, "replay")
	}))))
	mux.Handle("POST /dashboard/failed-events/account/{id}/discard", s.dashboardChain(s.sessionAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.dashboardAccountFailedEventAction(w, r, "discard")
	}))))
	// ADR-127 — debugger replay. The form uses a dedicated named CSRF
	// envelope and redirects back to the selected request so the customer can
	// inspect the durable mirror invocation status without leaving the page.
	mux.Handle("POST /dashboard/apps/{slug}/issues/{issue_id}/split-rules/{rule_id}/undo", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardIssueSplitRuleHandler))))
	mux.Handle("POST /dashboard/apps/{slug}/issues/{issue_id}/split-rules", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardIssueSplitRuleHandler))))
	mux.Handle("POST /dashboard/apps/{slug}/issues/{issue_id}/split-rules/{rule_id}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardIssueSplitRuleHandler))))
	mux.Handle("POST /dashboard/apps/{slug}/issues/saved-views", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardIssueSavedViewHandler))))
	mux.Handle("GET /oauth/slack/callback", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.slackOAuthCallback))))
	mux.Handle("GET /oauth/linear/callback", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.linearOAuthCallback))))
	mux.Handle("GET /dashboard/apps/{slug}/issues/{issue_id}/tracker-sync/{link_id}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardIssueTrackerHealthHandler))))
	// ADR-1492: browser-only response state; deliberately excluded from public OpenAPI.
	mux.Handle("GET /dashboard/apps/{slug}/issues/responses", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardResponseInboxHandler))))
	mux.Handle("GET /dashboard/apps/{slug}/issues/{issue_id}/triage", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardApplicationTriageHandler))))
	mux.Handle("POST /dashboard/apps/{slug}/issues/{issue_id}/triage", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardApplicationTriageActionHandler))))
	mux.Handle("GET /dashboard/apps/{slug}/issues/tracker-notifications/triage/{notification_id}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardTrackerTriageHandler))))
	mux.Handle("POST /dashboard/apps/{slug}/issues/tracker-notifications/triage/{notification_id}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardTrackerTriageActionHandler))))
	mux.Handle("GET /dashboard/apps/{slug}/issues/slack-routing", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardSlackRoutingHandler))))
	mux.Handle("GET /dashboard/apps/{slug}/issues/tracker-notifications", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardTrackerNotificationsHandler))))
	mux.Handle("POST /dashboard/apps/{slug}/issues/tracker-notifications", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardTrackerNotificationPolicyHandler))))
	mux.Handle("GET /dashboard/apps/{slug}/issues/tracker-review", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardIssueTrackerReviewHandler))))
	mux.Handle("POST /dashboard/apps/{slug}/issues/{issue_id}/tracker-sync", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardIssueTrackerSyncHandler))))
	mux.Handle("POST /dashboard/apps/{slug}/issues/{issue_id}/linear-connection", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardIssueTrackerSyncHandler))))
	mux.Handle("POST /dashboard/apps/{slug}/issues/{issue_id}/tracker-links", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardIssueTrackerLinkHandler))))
	mux.Handle("POST /dashboard/apps/{slug}/issues/teams", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardIssueTeamHandler))))
	mux.Handle("POST /dashboard/apps/{slug}/issues/bulk-actions", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardIssueBulkActionHandler))))
	mux.Handle("POST /dashboard/apps/{slug}/issues/{issue_id}/actions", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardIssueActionHandler))))
	mux.Handle("GET /dashboard/apps/{slug}/issues/lifecycle-alerts", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardIssueLifecycleAlerts))))
	mux.Handle("POST /dashboard/apps/{slug}/issues/lifecycle-alerts", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardIssueLifecycleAlerts))))
	mux.Handle("GET /dashboard/apps/{slug}/issues/compound-alerts", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardIssueCompoundAlerts))))
	mux.Handle("POST /dashboard/apps/{slug}/issues/compound-alerts", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardIssueCompoundAlerts))))
	mux.Handle("POST /dashboard/apps/{slug}/issues/frequency-alerts", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardIssueFrequencyAlerts))))
	mux.Handle("POST /dashboard/apps/{slug}/issues/impact-alert-policy", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardIssueImpactAlertPolicyHandler))))
	mux.Handle("POST /dashboard/apps/{slug}/issues/ownership-rules", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardIssueOwnershipRulesHandler))))
	mux.Handle("POST /dashboard/apps/{slug}/profiles/deployment-policy", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardSaveProfileDeploymentPolicy))))
	// ADR-1155: on-demand capture form, capture page and session-authenticated pprof download.
	mux.Handle("GET /dashboard/apps/{slug}/profiles/captures", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardProfileCaptures))))
	mux.Handle("POST /dashboard/apps/{slug}/profiles/captures", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardCreateProfileCapture))))
	mux.Handle("POST /dashboard/apps/{slug}/profiles/captures/{id}/delete", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardDeleteProfileCapture))))
	mux.Handle("GET /dashboard/apps/{slug}/profiles/captures/{id}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardProfileCapture))))
	mux.Handle("GET /dashboard/apps/{slug}/profiles/captures/{id}/pprof", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardDownloadProfileCapture))))
	mux.Handle("GET /dashboard/apps/{slug}/profiles/captures/{id}/diff", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardProfileCaptureDiff))))
	mux.Handle("POST /dashboard/apps/{slug}/profiles/investigations", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardSaveProfileInvestigation))))
	mux.Handle("POST /dashboard/apps/{slug}/profiles/investigations/{id}/check", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardCheckProfileRegression))))
	mux.Handle("POST /dashboard/apps/{slug}/debug/requests/{req_id}/replay", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardDebugReplay))))
	// Issue #248 slice C: app-detail rollback form. It uses a dedicated
	// named CSRF cookie and the same rollback core as the REST endpoint.
	mux.Handle("POST /dashboard/apps/{slug}/rollback", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardRollback))))
	// ADR-20261020161310: the route insights panel's "Apply fix" form.
	mux.Handle("POST /dashboard/apps/{slug}/routes/insights/{id}/fix", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardRouteInsightFix))))
	// ADR-117 §Production-ready follow-on, C4 — dashboard-side
	// retry form handler. The form is <form method="POST"> (not
	// XHR), so the endpoint takes the CSRF sealed-envelope path
	// instead of the v1 Bearer-key envelope. The handler does the
	// same two-step IDOR probe as cmd/apid/handlers_retry.go and
	// calls s.store.RetryDeploymentFromStage; on success it
	// redirects to /dashboard/apps/{slug}/deployments/<new-id>
	// so the customer's next page-load sees the live SSE stream
	// for the fresh row.
	mux.Handle("POST /dashboard/apps/{slug}/deployments/{id}/retry", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardRetryDeployment))))
	mux.Handle(dashboardRepairDraftRoute, s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardPublishRepairDraft))))
	mux.Handle(dashboardRepairRevalidationRoute, s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardPublishRepairDraft))))
	mux.Handle(dashboardRepairPromotionGet, s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardRepairPromotion))))
	mux.Handle(dashboardRepairPromotionPost, s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardRepairPromotion))))
	mux.Handle(dashboardPreviewResponseRoute, s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardCheckPreviewResponse))))
	mux.Handle("GET /dashboard/apps/{slug}/preview-requests/{request_id}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardPreviewRequestEvidence))))
	mux.Handle("GET /dashboard/apps/{slug}/preview-request-comparisons/{before_request}/{after_request}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardPreviewRouteComparison))))
	mux.Handle(dashboardPreviewRoutePublishRoute, s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardPreviewRouteComparison))))
	mux.Handle(dashboardPreviewReviewRoute, s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardCheckPreviewResponse))))
	mux.Handle(dashboardPreviewBrowserRoute, s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardCheckPreviewResponse))))
	mux.Handle(dashboardPreviewFeedbackRoute, s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardCheckPreviewResponse))))
	mux.Handle(dashboardPreviewFixRoute, s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardPreviewFix))))
	mux.Handle(dashboardPreviewBrowserFixRoute, s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardPreviewBrowserFix))))
	mux.Handle(dashboardPreviewBrowserFixTrackRoute, s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardPreviewBrowserFix))))
	mux.Handle(dashboardPreviewFixTracking, s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardTrackedPreviewFix))))
	mux.Handle(dashboardPreviewRegressionRoute, s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardPreviewRegression))))
	mux.Handle(dashboardPublishFixRoute, s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardPreviewFix))))
	// Issue #1233 / ADR-123 — alert-preset enable from the
	// dashboard's preset grid. Same CSRF-envelope shape as
	// dashboardFireCron (form-encoded body, action=
	// "enable_alert_preset"). The handler delegates to
	// enableAlertPresetFromForm after CSRF + auth so the JSON
	// path (POST /v1/apps/{slug}/alert-presets/{name}/enable)
	// and the dashboard path share a single guard order.
	mux.Handle("POST /dashboard/apps/{slug}/alert-presets/{name}/enable", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardEnablePreset))))
	// Issue #1233 / ADR-123 PR-C commit 2 — "Send test alert" form
	// twin of the JSON route at line 1418. dashboardChain wraps
	// the cookie-auth middleware + CSRF envelope verifier, then
	// sessionAuth confirms the cookie. The handler delegates to
	// sendTestAlertPresetCore after CSRF so the JSON path and the
	// dashboard path share a single guard order (slug + name regex
	// gating, then catalog row gate, then rule lookup, then
	// dispatch). Mirrors the enable-path dashboardChain structure
	// at line 2148.
	mux.Handle("POST /dashboard/apps/{slug}/alert-presets/{name}/test", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardSendTestAlertPreset))))
	// GET /dashboard/account/export is the session-authenticated twin
	// of the REST /v1/account/export. The dashboard template's "Download
	// JSON export" link points here because the REST endpoint requires
	// a Bearer API key the dashboard never has. The handler in
	// dashboard_delete.go reuses gatherExport so the wire shape is
	// identical to the REST path.
	//
	// PR #83 review #14: cap at 3/min/IP via the dedicated
	// dashboardExportLimiter. /v1/* routes share apiAuthLimiter
	// (401-counter); this route lives outside /v1/* AND outside
	// the dashboard auth surface, so it needs its own bucket —
	// dashboardAuthLimiter counts auth-failures, not every attempt
	// here, and using it would either under-or-over-share. The
	// limiter sits OUTSIDE sessionAuth so a 4th hit doesn't waste
	// a cookie round-trip; the 429 body is the same negotiated Problem
	// shape AuthLimit emits so dashboards handle it identically.
	mux.Handle("GET /dashboard/account/export", s.dashboardChain(
		middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{
			Log:           s.log,
			Window:        time.Minute,
			MaxFailures:   3,
			CountStatuses: []int{middleware.CountEveryAttempt},
		}, s.dashboardExportLimiter)(s.sessionAuth(http.HandlerFunc(s.dashboardExport)))))
	// Session-authed twin of GET /v1/account/dpa. The dashboard chrome
	// is the right surface when a customer reads the DPA in context
	// (vs. the public route, which streams raw markdown for prospects
	// and pre-signup browsing). Same file, different envelope.
	mux.Handle("GET /dashboard/account/dpa", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardDPA))))

	// ADR-124: dashboard affected-workloads preview. Two POST routes
	// (multipart) + one GET route inside the dashboardHandler
	// dispatcher (handlers_dashboard.go:158). The preview template
	// posts back to /preview (re-render with the partition populated)
	// or to /preview/apply (commit with the exclusion list). CSRF
	// envelopes are minted at GET time (handlers_dashboard_project_preview.go).
	// Note: these routes accept multipart bodies up to the same
	// 100 MB / 250 MB cap the v1 /v1/projects/scan path enforces
	// (pkg/api/limits.go) — the apid request envelope carries that
	// limit so a curl-upload bypass of the dashboard form still hits
	// the same cap.
	mux.Handle("POST /dashboard/projects/{slug}/preview", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.submitProjectPreviewDispatch))))
	mux.Handle("POST /dashboard/projects/{slug}/preview/apply", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.applyProjectPreviewDispatch))))
	mux.Handle("POST /dashboard/projects/{slug}/update", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardUpdateProject))))
	mux.Handle("POST /dashboard/projects/{slug}/delete", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardDeleteProject))))
	mux.Handle("GET /dashboard/projects/{slug}/environments/{environment}/gitops", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardEnvironmentGitOps))))
	mux.Handle("POST /dashboard/projects/{slug}/environments/{environment}/gitops/{action}", s.dashboardChain(s.sessionAuth(http.HandlerFunc(s.dashboardEnvironmentGitOpsMutation))))

	// Status page (spec §12 public status page). Unauthenticated by
	// design — prospects read it before sign-up, customers during
	// incidents. Carries no tenant data; only fleet-wide SLIs. Mounted
	// on the public mux so the operator's HTTPS path serves it.
	mux.HandleFunc("GET /status", s.statusHandler)
	mux.HandleFunc("GET /status/slo.json", s.statusJSONHandler)

	// Terms of Service, Privacy Policy and Acceptable Use Policy
	// (pkg/legal). Public; 404 until legal.json names the operator.
	s.registerLegalPages(mux)

	// Public migration preflight (GET /v1/preflight?source=owner/repo).
	// Unauthenticated by design: it answers "would my app run here" for
	// someone who has not signed up and is deciding whether to. Carries no
	// tenant data, reads only public repositories, and is rate limited per
	// client IP (api.PreflightRateLimitPerHour).
	mux.HandleFunc("GET /v1/preflight", s.servePreflight)
	// Public by design: guest workloads need the platform's public caller
	// assertion keys in order to verify X-Faas-Caller-Assertion. The document
	// contains no tenant metadata and is independently capped per source IP.
	mux.Handle("GET /v1/service-caller-keys", middleware.AuthLimit(middleware.AuthLimitConfig{
		Log:           s.log,
		Window:        time.Minute,
		MaxFailures:   60,
		CountStatuses: []int{middleware.CountEveryAttempt},
	})(http.HandlerFunc(s.serviceCallerKeys)))
	mux.HandleFunc("GET /v1/status", s.publicStatusOverviewHandler)
	// ADR-20261122194324: the empty key set an api-key MCP policy names so
	// gateways that predate consumer-key MCP policies refuse every token.
	mux.HandleFunc("GET "+api.MCPConsumerKeyJWKSPath, serveMCPConsumerKeyJWKS)
	// ADR-1506: an app's customer reads its own billing with its consumer
	// key; no account credential is involved.
	mux.Handle("GET /v1/consumer-billing/{slug}", selfVerified(s.consumerBilling.Summary))
	mux.Handle("GET /v1/consumer-billing/{slug}/usage", selfVerified(s.consumerBilling.Usage))
	mux.Handle("GET /v1/consumer-billing/{slug}/statements", selfVerified(s.consumerBilling.Statements))
	// Customer self-service with a billing-scope key (ADR-20261021183000).
	mux.Handle("GET /v1/consumer-billing/{slug}/plans", selfVerified(s.consumerBilling.Plans))
	mux.Handle("PUT /v1/consumer-billing/{slug}/plan", selfVerified(s.consumerBilling.ChangePlan))
	mux.Handle("GET /v1/consumer-billing/{slug}/credit-packs", selfVerified(s.consumerBilling.CreditPacks))
	mux.Handle("POST /v1/consumer-billing/{slug}/credit-purchases", selfVerified(s.consumerBilling.CreateCreditPurchase))
	mux.Handle("GET /v1/consumer-billing/{slug}/credit-purchases/{purchase_id}", selfVerified(s.consumerBilling.GetCreditPurchase))
	mux.Handle("POST /v1/consumer-billing/{slug}/portal", selfVerified(s.consumerBilling.Portal))
	mux.Handle("POST /v1/consumer-billing/{slug}/close", selfVerified(s.consumerBilling.Close))
	// Consumer self-service sign-up (ADR-20261021143000): no credential; the
	// service limits each client address and answers like an unregistered
	// route unless the app's owner has API monetization.
	mux.HandleFunc("GET /v1/consumer-signup/{slug}", s.consumerSignup.Form)
	mux.HandleFunc("POST /v1/consumer-signup/{slug}", s.consumerSignup.Create)
	mux.HandleFunc("POST /v1/consumer-signup/{slug}/signups/{signup}/complete", s.consumerSignup.Complete)
	mux.HandleFunc("GET /v1/consumer-signup/{slug}/page", s.consumerSignup.Page)
	mux.HandleFunc("GET /v1/consumer-signup/{slug}/signup.js", s.consumerSignup.Script)
	mux.HandleFunc("GET /v1/consumer-signup/{slug}/signup.css", s.consumerSignup.Style)
	// ADR-20261206150000: a consumer's own upstream credentials, with its
	// consumer key or the hosted page's signed link.
	mux.Handle("GET /v1/consumer-credentials/{slug}", selfVerified(s.consumerCreds.List))
	mux.Handle("PUT /v1/consumer-credentials/{slug}/{name}", selfVerified(s.consumerCreds.Put))
	mux.Handle("DELETE /v1/consumer-credentials/{slug}/{name}", selfVerified(s.consumerCreds.Delete))
	mux.HandleFunc("GET /v1/consumer-signup/{slug}/credentials", s.consumerCreds.Page)
	mux.HandleFunc("GET /v1/consumer-signup/{slug}/credentials.js", s.consumerCreds.Script)
	mux.HandleFunc("GET /v1/consumer-signup/{slug}/credentials/state", s.consumerCreds.PageState)
	mux.HandleFunc("PUT /v1/consumer-signup/{slug}/credentials/{name}", s.consumerCreds.PagePut)
	mux.HandleFunc("DELETE /v1/consumer-signup/{slug}/credentials/{name}", s.consumerCreds.PageDelete)
	// ADR-20261209184216: a consumer's team, with a member's consumer key, the
	// hosted page's signed link, or (to join) the invite's token.
	mux.Handle("GET /v1/consumer-team/{slug}/members", selfVerified(s.consumerTeam.Members))
	mux.Handle("POST /v1/consumer-team/{slug}/members", selfVerified(s.consumerTeam.Invite))
	mux.Handle("PATCH /v1/consumer-team/{slug}/members/{member_id}", selfVerified(s.consumerTeam.Update))
	mux.Handle("DELETE /v1/consumer-team/{slug}/members/{member_id}", selfVerified(s.consumerTeam.Remove))
	mux.Handle("POST /v1/consumer-team/{slug}/transfer", selfVerified(s.consumerTeam.Transfer))
	mux.Handle("GET /v1/consumer-team/{slug}/usage", selfVerified(s.consumerTeam.Usage))
	mux.HandleFunc("GET /v1/consumer-signup/{slug}/join", s.consumerTeam.JoinPage)
	mux.HandleFunc("GET /v1/consumer-signup/{slug}/join.js", s.consumerTeam.JoinScript)
	mux.HandleFunc("POST /v1/consumer-signup/{slug}/join", s.consumerTeam.Join)
	mux.HandleFunc("GET /v1/consumer-signup/{slug}/team", s.consumerTeam.Page)
	mux.HandleFunc("GET /v1/consumer-signup/{slug}/team.js", s.consumerTeam.Script)
	mux.HandleFunc("GET /v1/consumer-signup/{slug}/team/state", s.consumerTeam.PageState)
	mux.HandleFunc("GET /v1/consumer-signup/{slug}/team/usage", s.consumerTeam.PageUsage)
	mux.HandleFunc("POST /v1/consumer-signup/{slug}/team/members", s.consumerTeam.PageInvite)
	mux.HandleFunc("PATCH /v1/consumer-signup/{slug}/team/members/{member_id}", s.consumerTeam.PageUpdate)
	mux.HandleFunc("DELETE /v1/consumer-signup/{slug}/team/members/{member_id}", s.consumerTeam.PageRemove)
	mux.HandleFunc("POST /v1/consumer-signup/{slug}/team/transfer", s.consumerTeam.PageTransfer)
	// Unsubscribe from a server's consumer email (ADR-20261209184217 §5): the
	// link's signed token is the credential. Outside the monetization gate,
	// so a link keeps working whatever the feature's state.
	mux.HandleFunc("GET /v1/consumer-email/{slug}/unsubscribe", s.consumerSignup.UnsubscribePage)
	mux.HandleFunc("POST /v1/consumer-email/{slug}/unsubscribe", s.consumerSignup.Unsubscribe)
	// A published MCP listing (ADR-20261126175800): no credential.
	mux.HandleFunc("GET /v1/consumer-signup/{slug}/listing", s.consumerSignup.Listing)
	mux.HandleFunc("GET /v1/consumer-signup/{slug}/listing/page", s.consumerSignup.ListingPage)
	mux.HandleFunc("GET /v1/consumer-signup/{slug}/listing.js", s.consumerSignup.ListingScript)
	mux.HandleFunc("GET /v1/consumer-signup/{slug}/listing.css", s.consumerSignup.ListingStyle)
	mux.HandleFunc("GET /v1/consumer-signup/{slug}/server.json", s.consumerSignup.ServerJSON)
	// Upgrade links (ADR-20261124094745): the link's signed token is the
	// only credential, and opens only the consumer's plan change.
	mux.HandleFunc("GET /v1/consumer-signup/{slug}/upgrade", s.consumerSignup.UpgradePage)
	mux.HandleFunc("GET /v1/consumer-signup/{slug}/upgrade.js", s.consumerSignup.UpgradeScript)
	mux.HandleFunc("GET /v1/consumer-signup/{slug}/upgrade/plans", s.consumerSignup.Upgrade)
	mux.HandleFunc("POST /v1/consumer-signup/{slug}/upgrade", s.consumerSignup.StartUpgrade)
	mux.HandleFunc("POST /v1/consumer-signup/{slug}/upgrade/complete", s.consumerSignup.CompleteUpgrade)
	// Tenant plan page (ADR-20261219084814 §4): the link's signed token is
	// the only credential, and opens only that tenant's plan change.
	mux.HandleFunc("GET /v1/platform-tenant-upgrade", s.tenantPlans.UpgradePage)
	mux.HandleFunc("GET /v1/platform-tenant-upgrade.js", s.tenantPlans.UpgradeScript)
	mux.HandleFunc("GET /v1/platform-tenant-upgrade.css", s.tenantPlans.UpgradeStyle)
	mux.HandleFunc("GET /v1/platform-tenant-upgrade/plans", s.tenantPlans.UpgradePlans)
	mux.HandleFunc("POST /v1/platform-tenant-upgrade/plan-changes", s.tenantPlans.UpgradeChange)
	// Outreach stop page (ADR-20261224150000 §5): the link's token is the
	// only credential, and stops only that customer's outreach emails.
	mux.HandleFunc("GET "+outreach.StopPath, s.outreach.StopPage)
	mux.HandleFunc("POST "+outreach.StopPath, s.outreach.Stop)
	mux.HandleFunc("GET /v1/status/incidents/{public_id}", s.publicStatusIncidentHandler)
	mux.HandleFunc("POST /v1/admin/status/incidents", s.authLimited(s.requireAdminMutation(s.createAdminStatusEvent)))
	mux.HandleFunc("PATCH /v1/admin/status/incidents/{public_id}", s.authLimited(s.requireAdminMutation(s.editAdminStatusEvent)))
	mux.HandleFunc("POST /v1/admin/status/incidents/{public_id}/updates", s.authLimited(s.requireAdminMutation(s.updateAdminStatusEvent)))
	mux.HandleFunc("PATCH /v1/admin/status/incidents/{public_id}/updates/{update_id}", s.authLimited(s.requireAdminMutation(s.editAdminStatusUpdate)))
	// Session only with no FAAS_OPERATOR_BEARER_READS grace: this route was
	// session-only before ADR 20261023214253 (its Migration section).
	mux.HandleFunc("GET /v1/admin/status/incidents", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.requireOperator(s.requireSessionPrincipal(s.requireEnrolledOperatorSession(s.listAdminStatusEvents)))))))

	// CLI auth device-code flow (spec §2.2). Code minting and exchange
	// are anonymous because the CLI has no credential yet; the browser
	// claim is deliberately session-authenticated so it cannot choose an
	// arbitrary email/account. The public console forwards /cli-auth to
	// this listener, keeping the browser on the frontend origin.
	cli := &cliAuthHandlers{srv: s, log: s.log, domain: s.domain, urlBase: s.cliAuthURLBase}
	mux.Handle("POST /v1/cli-auth/code", s.cliAuthChain(http.HandlerFunc(cli.mintCliAuthCode)))
	mux.Handle("POST /v1/cli-auth/exchange", s.cliAuthChain(http.HandlerFunc(cli.exchangeCliAuthCode)))
	// Dashboard-side GET and POST both require a normal session. GET
	// redirects to /login?next=… when the browser is signed out; the
	// login redirect preserves the code query so the authorization page
	// can resume after sign-in. POST uses its own bucket so a customer
	// retrying `faas login` from a shared NAT doesn't burn the /login
	// budget.
	mux.Handle("GET "+cliAuthPath, cli.withMissionPage(s.dashboardAuthChain(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt},
	}, s.sessionAuth(http.HandlerFunc(cli.renderCliAuthPage)))))
	mux.Handle("POST "+cliAuthPath, s.cliAuthSubmitChain(s.sessionAuth(http.HandlerFunc(cli.postCliAuthPage))))

	// Loopback infra probe (issue #85). gatewayd-internal forwards /healthz to
	// apid through the apidProxy chain, so this is what the
	// deploy/digitalocean CD smoke test and the v1
	// deploy/digitalocean/bootstrap.sh health check (RETIRED
	// 2026-08-15 by issue #911 / PR-1; v2 path is PR-X `gregale
	// secrets init`) actually hit on the public listener. No auth,
	// no DB call — the daemon process being up is what we're
	// asserting; richer readiness semantics (DB ping, etc.) belong
	// in /readyz later. Mirrors pkg/gateway/control.go::ControlMux.
	mux.HandleFunc("GET /healthz", s.healthz)
	if s.browserSigner != nil {
		// ADR-20261226130000: verifiers fetch the browsers' public key.
		mux.Handle("GET "+webbotauth.DirectoryPath, s.browserSigner.Handler())
	}
	// Dependency-aware readiness probe (testing PostgreSQL pool ping).
	// Note: this is the CUSTOMER-side /readyz (cookie-auth path) and
	// returns a rich JSON body. The OPERATOR-side /readyz on the
	// metrics mux (cmd/apid/main.go:~1518, issue #571 PR-A2) uses
	// pkg/wire.ControlMuxLite + NewPGPingSignal and returns a short
	// ASCII body for the LB scrape. The two share the same source
	// of truth (the same pgxpool) but different auth shapes.
	mux.HandleFunc("GET /readyz", s.readyz)

	// Spec hosting (anonymous; see pkg/apid/openapi_handler.go).
	// /v1/openapi.yaml and /v1/openapi.json let SDK codegen and
	// `curl` reach the same spec the repo CI gate (make spec-check)
	// keeps the code aligned to.
	// The served spec publishes API monetization only while it is released
	// (ADR-20261018090210), the realtime preview only once every account
	// sees it (ADR-20261019102657), and no capability off by default
	// (ADR-20261023115741).
	openAPI := apid.OpenAPI{Monetization: s.apiMonetizationEnabled, RealtimePreview: s.realtimePreviewPublished, Hidden: s.openAPIHidden}
	mux.HandleFunc("GET /v1/openapi.yaml", openAPI.ServeYAML)
	mux.HandleFunc("GET /v1/openapi.json", openAPI.ServeJSON)
	mux.HandleFunc("GET /docs", openAPI.ServeDocs)
	mux.HandleFunc("GET /docs/", openAPI.ServeDocs)
	// Vendored Swagger UI and htmx, served here so the CSP names no
	// third-party host. Anonymous: login and the API reference load them.
	mux.HandleFunc("GET /docs/assets/{file}", docsassets.Serve)
	mux.HandleFunc("GET /dashboard/assets/{file}", dashboard.ServeAsset)

	// observeWrap (the outermost layer) feeds apid_ops_total +
	// apid_op_duration_seconds. It's last so it sees the final
	// status code from every chain (auth → idempotent → handler).
	// Nil s.ops (no metrics wired) = no-op passthrough. Includes
	// the spec routes above so SDK codegen hits show up on the
	// §12 dashboard's per-route latency panel.
	//
	// Issue #249 / spec §11: security response headers sit OUTERMOST
	// (above observeWrap) so every status code carries them — even
	// the 500 observeWrap's Recovery synthesizes on panic. httpsec.Static sets
	// the five static headers; httpsec.Nonce mints a per-request CSP
	// nonce and stamps it on the context that dashboard.Render reads
	// to mark up <script>/<style> tags. apid serves only dashboard
	// + JSON so the gate is unconditionally true.
	inner := s.hosting.HideDisabled(s.hideDisabledMonetization(operation.OperationCustomerCORS(s.productControl.SurfaceGate(ciapi.HideDisabledRoutes(
		func() ci.Config { return s.ciConfig }, s.capabilityKillSwitch(mux, apiContractHandler(mux, func(r *http.Request) bool {
			return s.durable.Hidden(r) || s.liveGate().Hidden(r) || s.realtimePreviewProbe(r) || s.capabilityPathHidden(r) || s.agentPathHidden(r) || s.upgrades().HidesUpgrade(r)
		})),
	)))))
	// ADR-20261111114059 amendment 2026-11-13: a budget preview reaches
	// only routes that price before writing.
	inner = agentPreviewGuard(mux, inner)
	orgProjectInner = inner
	whole := s.webProxy.Middleware(middleware.RequestID(httpsec.Static(httpsec.Nonce(
		func(*http.Request) bool { return true },
		s.observeWrap(s.sales.HideDisabled(inner)),
	))))
	if s.webAgents != nil {
		s.webAgents.API = whole
	}
	return whole
}

// apiContractHandler replaces net/http's plain-text 404/405 fallbacks for the
// public API namespace with the platform Problem JSON contract. Browser and
// static paths outside /v1 keep ServeMux's native behavior. hidden routes
// (durable.Service.Hidden, live queries and the managed-Postgres upgrade
// preview) answer a method mismatch with 404, not 405.
func apiContractHandler(mux *http.ServeMux, hidden func(*http.Request) bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, pattern := mux.Handler(r)
		if pattern != "" || !strings.HasPrefix(r.URL.Path, "/v1/") {
			mux.ServeHTTP(w, r)
			return
		}
		if hidden(r) {
			httpkit.NoSuchRoute(w)
			return
		}

		probe := &fallbackProbe{header: make(http.Header)}
		h.ServeHTTP(probe, r)
		if probe.status == http.StatusMethodNotAllowed {
			if allow := probe.header.Get("Allow"); allow != "" {
				w.Header().Set("Allow", allow)
			}
			api.WriteProblem(w, api.NewProblem(http.StatusMethodNotAllowed, api.CodeMethodNotAllowed,
				"Method not allowed", "the requested method is not supported for this API route"))
			return
		}
		httpkit.NoSuchRoute(w)
	})
}

type fallbackProbe struct {
	header http.Header
	status int
}

func (p *fallbackProbe) Header() http.Header    { return p.header }
func (p *fallbackProbe) WriteHeader(status int) { p.status = status }
func (p *fallbackProbe) Write(body []byte) (int, error) {
	if p.status == 0 {
		p.status = http.StatusOK
	}
	return len(body), nil
}

// observeWrap returns the mux wrapped in an observe middleware that
// records apid_ops_total{op,code} and apid_op_duration_seconds{op}
// per request. nil-safe — returns the inner handler untouched when
// s.ops is nil (unit tests that don't care about metrics).
//
// op label = the route template (e.g. "GET /v1/apps/{slug}"), the
// same shape Go's http.ServeMux uses for the route pattern, so
// cardinality stays bounded by the route table (not by parameter
// values — that would explode the label set).
//
// code label is "ok" on 2xx / 3xx and "err" on anything else;
// 4xx quota/auth codes are the dominant traffic and the §12
// dashboard's "rejected traffic" panel reads this column.
//
// Unmatched routes (r.Pattern == "" — the 404 path a URL scanner
// hits, e.g. "/wp-login.php", "/.env") are recorded under a single
// fixed op="unmatched" label. Recording under r.URL.Path would let
// a scanner explode the label set unbounded (review finding #2 on
// PR #132); the unmatched bucket still surfaces scanner traffic as
// one series per code so the §12 dashboard can alert on it.
//
// Issue #4385: middleware.Recovery wraps the inner chain here, so a
// handler panic becomes a problem+json 500 that carries the request ID
// and is still counted below as a 5xx. Without it the panic unwound to
// net/http, which dropped the connection and skipped every counter.
func (s *server) observeWrap(h http.Handler) http.Handler {
	h = middleware.Recovery(s.log)(h)
	if s.ops == nil {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &observeWriter{ResponseWriter: w, status: http.StatusOK}
		h.ServeHTTP(rec, r)
		op := r.Pattern
		if op == "" {
			op = "unmatched"
		}
		s.ops.Observe(op, time.Since(start), observeErrFromStatus(rec.status))
		// Issue #303 / ADR-039: feed the per-customer request-total
		// counter on every request (success and failure). The counter
		// is the per-request total — paired with requestFailures
		// (status >= 400 only) for the error-rate view. The §12
		// traffic-anomaly recording rules (faas_apid_request_rate_5m,
		// _error_rate_5m, _3d_baseline, _ratio) read from this
		// counter plus the code label. The code label reserves "err" for
		// 5xx; expected 4xx outcomes remain visible in requestFailures but
		// do not drive the platform error-rate alert.
		//
		// account_id resolution reuses the same principalFrom(r)
		// chain as RequestFailureFor below — empty resolves to
		// "anonymous" via the bounded admission set; ids past the cap
		// collapse to "__other__". The two counters share the same
		// accountLabelSet so a customer is represented by their real
		// id in both, or by "__other__" in both.
		{
			acct := anonymousAccountLabel
			if p, ok := principalFrom(r); ok && p.Acct.ID != "" {
				acct = p.Acct.ID
			}
			s.ops.RequestTotalFor(r, rec.status, acct).Inc()
		}
		// Issue #278: also feed the per-customer request-failure
		// counter when the response status indicates a client or
		// server error. 4xx/5xx are the signal; 1xx-3xx never count.
		// The route label is r.Pattern (or "unmatched") so the
		// cardinality stays bounded by the route table, not by the
		// URL path — same precedent as apid_ops_total.
		//
		// account_id resolution: principalFrom(r) succeeds when the
		// inner chain (s.auth) mutated *r to carry the principal in
		// r.Context() — see s.auth at server.go:962/998. For the
		// unauthenticated 401 branch, principalFrom returns ok=false
		// and the account resolves to "anonymous" via the bounded
		// admission set inside OpsMetrics.RequestFailureFor. Id past
		// the cap → "__other__".
		//
		// RequestFailureFor is preferred over the string-form
		// RequestFailure so the route label's extraction from r.Pattern
		// lives next to the cardinality contract — a future caller
		// cannot accidentally pass a raw URL path and explode the
		// label set (review finding #1 on PR #332).
		if rec.status >= http.StatusBadRequest {
			acct := anonymousAccountLabel
			if p, ok := principalFrom(r); ok && p.Acct.ID != "" {
				acct = p.Acct.ID
			}
			s.ops.RequestFailureFor(r, acct).Inc()
		}
		// Issue #300: feed the per-account rolling count that the
		// 5s topNSampler reads to drive apid_top_tenant_rps. The
		// sampler is the ONLY writer to the gauge; this per-request
		// bump is the cheap path (mutex + map incr). Account_id
		// resolution mirrors the requestTotal branch above so the
		// two views agree on whose request they're attributing.
		{
			acct := anonymousAccountLabel
			if p, ok := principalFrom(r); ok && p.Acct.ID != "" {
				acct = p.Acct.ID
			}
			s.ops.ObserveTopTenantRPS(acct)
		}
	})
}

// observeWriter tees the response so observeWrap can read the final
// status after the chain finishes. WriteHeader is called by every
// handler in the project (no implicit-200 paths), so capturing it is
// sufficient.
type observeWriter struct {
	http.ResponseWriter
	status int
}

func (o *observeWriter) WriteHeader(s int) {
	o.status = s
	o.ResponseWriter.WriteHeader(s)
}

// Unwrap lets http.ResponseController reach optional interfaces implemented
// by the underlying server writer.
func (o *observeWriter) Unwrap() http.ResponseWriter { return o.ResponseWriter }

// Flush preserves SSE and other streaming handlers through the metrics layer.
func (o *observeWriter) Flush() {
	_ = http.NewResponseController(o.ResponseWriter).Flush()
}

// observeErrFromStatus maps a route's terminal status code to an
// error sentinel. observeWrap uses the non-nil sentinel to drive
// apid_ops_total{code="err"}; the sentinel's text isn't on the wire.
func observeErrFromStatus(status int) error {
	if status >= 200 && status < 400 {
		return nil
	}
	return errors.New("apid: http " + http.StatusText(status))
}

// healthz is the loopback-friendly liveness probe. Returns 200 with
// a tiny JSON body so CD pipelines can assert the response shape.
// Intentionally cheap — no DB, no auth — so a healthy /healthz does
// not imply the daemon is ready to serve traffic. See /readyz (TODO)
// for that.
func (s *server) healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

// dashboardChain wraps a dashboard handler in the §11 middleware
// (RequestID + Recovery; slice 3 adds sessionAuth). The full chain is:
//
//	RequestID → Recovery → handler
//
// Order matters: RequestID must come first so even Recovery's 500
// response carries the id, and Recovery must wrap the inner handler
// so a template panic returns 500 instead of taking the daemon down.
//
// Use dashboardAuthChain (below) for /login and /auth/verify — those
// routes need AuthLimit wrapped between Recovery and the handler.
func (s *server) dashboardChain(h http.Handler) http.Handler {
	// http.HandlerFunc is also http.Handler so middleware.RequestID
	// accepts it directly. Build inside-out.
	next := h
	h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(&dashboardProblemWriter{ResponseWriter: w, request: r}, r)
	})
	h = middleware.RequestID(h)
	h = middleware.Recovery(s.log)(h)
	return h
}

// dashboardAuthChain wraps a dashboard handler in the §11 middleware
// plus an AuthLimit limiter. The full chain is:
//
//	RequestID → Recovery → AuthLimit → handler
//
// AuthLimit comes AFTER Recovery so a panic inside the handler still
// returns 500 (limiter sees 500, not 429). AuthLimit comes BEFORE
// the handler so it can 429 without ever invoking the inner logic.
// Spec §11: "rate limit auth failures (10/min/IP)".
func (s *server) dashboardAuthChain(cfg middleware.AuthLimitConfig, h http.Handler) http.Handler {
	return s.dashboardCredentialLimit(cfg, s.dashboardChain(h))
}

// dashboardCredentialLimit charges a route to the dashboard's per-IP
// failure bucket (shared with /login). Routes that check a password behind
// an existing session use it so a stolen session is not a free oracle for
// guessing the password (§11).
func (s *server) dashboardCredentialLimit(cfg middleware.AuthLimitConfig, h http.Handler) http.Handler {
	if s.dashboardAuthLimiter == nil {
		s.dashboardAuthLimiter = middleware.NewLimiter(cfg)
	}
	return middleware.AuthLimitWithLimiter(cfg, s.dashboardAuthLimiter)(h)
}

// cliAuthChain wraps the anonymous /v1/cli-auth/* endpoints in the
// §11 middleware plus an AuthLimit limiter on its own bucket
// (s.cliAuthLimiter, separate from s.apiAuthLimiter and
// s.dashboardAuthLimiter). The full chain is:
//
//	RequestID → Recovery → AuthLimit → handler
//
// Why a separate bucket: a brute-force on codes shouldn't lock out
// the customer's bearer-token flow, and the dashboard's /login
// bucket shouldn't burn from anonymous CLI traffic either. Count
// 429 + 400 so an attacker cycling on shape-rejected bodies still
// hits the limit. (A successful 200 mint happens once per real CLI,
// so it would never naturally exhaust the budget; we don't need to
// count it.)
func (s *server) cliAuthChain(h http.Handler) http.Handler {
	h = middleware.RequestID(h)
	h = middleware.Recovery(s.log)(h)
	h = middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{
		// 410 is an exchange for a code that is unknown, used or expired:
		// what guessing codes produces, and at most once per real login
		// (bug hunt 2026-10-28 H67).
		CountStatuses: []int{http.StatusTooManyRequests, http.StatusBadRequest, http.StatusGone},
		Log:           s.log,
	}, s.cliAuthLimiter)(h)
	return h
}

// cliAuthSubmitChain wraps POST /cli-auth (dashboard-side claim
// form). Same shape as cliAuthChain but a different bucket
// (s.cliAuthSubmitLimiter) so the dashboard's /login bucket is not
// burned by a customer retrying `faas login`. Counts every attempt
// — the form is the brute-force surface (a bot can submit known
// codes + emails without the dashboard ever rendering).
func (s *server) cliAuthSubmitChain(h http.Handler) http.Handler {
	h = middleware.RequestID(h)
	h = middleware.Recovery(s.log)(h)
	h = middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{
		CountStatuses: []int{middleware.CountEveryAttempt},
		Log:           s.log,
	}, s.cliAuthSubmitLimiter)(h)
	return h
}

// accountHandler is a handler that has already resolved the caller's account.
//
// The principal (Account + APIKey + scopes) is stashed in the request
// context by s.auth; middlewares that need to inspect scopes (the
// requireScope wrapper) read it back via principalFrom. Handlers
// themselves only need the Account and continue to receive it as the
// third argument, so this change is invisible to the 38 existing
// accountHandler bodies. See ADR-034.
//
// Pointer mutation (issue #278): s.auth mutates *r in place via
// `*r = *r.WithContext(...)` so the request seen by the outer
// observeWrap carries the principal. Without this, principalFrom
// would always return ok=false from inside observeWrap and the
// per-customer request-failure counter would be useless (every
// authenticated call would land in the "anonymous" bucket).
type accountHandler = httpkit.AccountHandler

// principal is the authenticated caller; see httpkit.Principal (ADR-034).
type principal = httpkit.Principal

// principalFrom returns the principal stashed in r.Context() by s.auth.
// Returns ok=false if s.auth did not run (e.g. tests that wire a
// handler directly to httptest). See httpkit.PrincipalFrom.
func principalFrom(r *http.Request) (principal, bool) { return httpkit.PrincipalFrom(r) }

// principalHasScope reports whether the principal carries at least one
// of the allowed scopes. Session-cookie principals (Key == nil) are
// implicitly admin. An empty allowed set is a no-op (the caller didn't
// ask for any scope check, e.g. internal routes).
//
// INVARIANT: this helper is called only from requireScope, which
// guarantees the principal was populated by s.auth. The Key==nil branch
// relies on that — it short-circuits before consulting allowed, so a
// direct call here without going through the auth middleware would let
// unauthenticated requests reach the handler. Callers other than
// requireScope must guard with principalFrom(...) != (principal{}, true)
// first.
func principalHasScope(p principal, allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	if p.Key == nil {
		// Session-cookie auth = human at the dashboard = full access.
		return true
	}
	for _, want := range allowed {
		for _, have := range p.Key.Scopes {
			if have == want {
				return true
			}
		}
	}
	return false
}

// auth authenticates by API-key hash and rejects inactive accounts (spec §11).
//
// Carve-out for G6 (spec §17 G6, ADR-021): while an account is in
// deleted_pending, the customer still needs to reach
//   - GET    /v1/account          (Whoami — read-only status probe)
//   - GET    /v1/account/export   (final export during grace)
//   - DELETE /v1/account          (idempotent re-DEL)
//   - POST   /v1/account/restore  (cancel the deletion)
//
// All other routes still 402 with CodeBillingPastDue during grace
// because the work surface (deploy, build, park live instances) is
// already torn down.
//
// On success, the resolved principal{Acct, Key} is stashed in r.Context()
// via withPrincipal. The accountHandler that wraps s.auth reads the
// Account out of the principal; the requireScope wrapper reads the
// scopes. Session-cookie auth produces a principal with Key == nil
// (treated as implicit admin by the scope check). See ADR-034.
// auth is the cmd/apid-side facade. The body lives in
// pkg/auth (cmd/apid/auth_facade.go::auth is the bridge).
// Behaviour matches the pre-extraction shape because pkg/auth lifts
// the bearer + cookie branch + debounce + detached-touch machinery
// verbatim. ADR-046.

// requireScope returns a middleware that enforces the API-key scope
// vocabulary on the route. The principal must have at least one of the
// allowed scopes; session-cookie callers are implicitly admin. The
// middleware runs after s.auth (which stashes the principal) so it
// composes inside the auth wrappers as:
//
//	s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.handler)))
//
// Pick the named shape that matches the route
// (api.ScopesAdminOnly / api.ScopesReadSurface /
// api.ScopesDeployWriteSurface / api.ScopesSecretsWriteSurface /
// api.ScopesUsageReadSurface) — admin is in every set, so a session
// cookie or admin key always satisfies. See ADR-034 rev2.

// requireScope is the cmd/apid-side facade. The body lives in
// pkg/auth (cmd/apid/auth_facade.go::requireScope is the bridge).
// Behaviour matches the pre-extraction shape because pkg/auth lifts
// the predicate principalHasScope and the audit path verbatim. ADR-044.

// authLimited wraps an accountHandler in s.auth + AuthLimit (spec §11:
// 10 failed auth attempts per IP per minute). The /v1/* API-key surface
// uses this everywhere; only /login, /auth/verify, and /dashboard/* use
// the cookie-based dashboardAuthChain instead.
//
// Counts ONLY 401s — the inner handler is responsible for any 429
// emission (e.g. quota). CountStatuses=[401] is the explicit default
// (the middleware's nil-means-401 fallback also covers this; we set it
// explicitly for clarity at the wire boundary).
//
// The bucket is s.apiAuthLimiter — shared across every /v1/* route so
// spec §11 "10/min/IP" is enforced across the whole surface, not per
// route. Tests inject a fresh limiter via apiAuthLimiter so each test
// gets an isolated bucket; the nil-fallback keeps the daemon booting
// in dev environments that bypass newServerWithDeps.
// authLimited is the cmd/apid-side facade. The body lives in
// pkg/auth (cmd/apid/auth_facade.go::authLimited is the bridge).
// Behaviour matches the pre-extraction shape — pkg/auth.RequireLimited
// wraps RequireSession in pkg/middleware.AuthLimitWithLimiter with the
// shared s.apiAuthLimiter bucket (spec §11 "10/min/IP"). ADR-046.

// idempotent replays a stored response for a repeated Idempotency-Key, or runs
// the handler and stores its response (spec §4.2: kept 24 h). Without the header
// it is a passthrough.
func (s *server) domainCreateLimited(next http.Handler) http.Handler {
	if s.domainCreateLimiter == nil {
		s.domainCreateLimiter = middleware.NewLimiter(middleware.AuthLimitConfig{
			Log: s.log, Window: time.Minute, MaxFailures: 10,
			CountStatuses: []int{middleware.CountEveryAttempt},
		})
	}
	return middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{
		Log:           s.log,
		CountStatuses: []int{middleware.CountEveryAttempt},
		OnLimited: func(w http.ResponseWriter, _ *http.Request) {
			api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests,
				api.CodeQuotaExhausted,
				"Domain verification rate limited",
				"At most 10 custom-domain challenge requests are allowed per minute from one IP address.").
				WithHeader("Retry-After", "60"))
		},
	}, s.domainCreateLimiter)(next)
}

func (s *server) idempotent(next accountHandler) accountHandler {
	return s.idempotentWithInEnvironment("", next, nil, true)
}

// The legacy method/path identity is preserved for production. An owned
// environment ID separates stage receipts, including after slug recreation.
func (s *server) idempotentInEnvironment(environmentID string, next accountHandler) accountHandler {
	return s.idempotentWithInEnvironment(environmentID, next, nil, true)
}

// idempotentDeploy is idempotent for routes that create a deployment. A
// stored response naming a deployment that has since failed, been
// cancelled, or been superseded is not replayed; the request runs again.
// See deployReplayIsStale. Its keys name a deploy intent, not one request
// (see idempotentIntent).
func (s *server) idempotentDeploy(next accountHandler) accountHandler {
	return s.idempotentWithInEnvironment("", next, s.deployReplayIsStale, false)
}

// idempotentIntent is idempotent for routes whose keys name an intent rather
// than one request, so they are not bound to a request fingerprint
// (ADR-20261022204036). The CLI derives project apply keys from the source
// digest and flags, while a re-run carries a fresh plan token and the current
// commit; meterd's safe-deploy workers retry a deterministic recovery key
// with the reason and evidence of their latest tick. Both must replay.
func (s *server) idempotentIntent(next accountHandler) accountHandler {
	return s.idempotentWithInEnvironment("", next, nil, false)
}

// replayStaleFunc reports whether a stored response no longer describes the
// operation's outcome, so replaying it would mislead the client.
type replayStaleFunc func(ctx context.Context, acct state.Account, status int, body []byte) bool

// idempotentWithInEnvironment replays a keyed request's stored response.
// With bindRequest, the key is bound to the request's fingerprint
// (ADR-20261022204036): the same key sent with a different request is
// refused with idempotency_key_reused instead of replaying a response that
// belongs to another request.
func (s *server) idempotentWithInEnvironment(environmentID string, next accountHandler, stale replayStaleFunc, bindRequest bool) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		key := r.Header.Get("Idempotency-Key")
		if key == "" {
			next(w, r, acct)
			return
		}
		// Shared app handlers use the legacy resource account for storage.
		// Partition receipts by the actual caller and credential so another
		// member cannot replay an earlier member's response under that account.
		key = postgresaccess.IdempotencyKey(r, projectaccess.IdempotencyKey(r, appaccess.IdempotencyKey(r, key)))
		sandboxCreate := r.Method == http.MethodPost && (r.URL.Path == "/v1/sandboxes" || r.URL.Path == "/v1/sandboxes:batch_create")
		if sandboxCreate && !sandboxes.CanAccessLinkedApp(r, acct) {
			key = "sandbox without app reads\n" + key
		}
		if sandboxCreate {
			key = sandboxes.IdentityIdempotencyKey(r, acct, key)
		}
		if strings.HasPrefix(r.URL.Path, "/v1/executions") || strings.HasPrefix(r.URL.Path, "/v1/execution-workflows") || strings.HasPrefix(r.URL.Path, "/v1/execution-pipelines") || strings.HasPrefix(r.URL.Path, "/v2/execution-pipelines") || strings.HasPrefix(r.URL.Path, "/v1/run-tasks") || strings.HasPrefix(r.URL.Path, "/v1/execution-artifact-grants/") {
			access, problem := executionAccessForRequest(r)
			if problem != nil {
				writeExecutionAccessError(w, problem)
				return
			}
			if !access.broad {
				key = "runs-principal:" + access.principalID + "\n" + key
			}
		}
		// A key names one operation: scope it to the method and path so
		// reusing a key on another endpoint runs that request instead of
		// replaying an unrelated cached response.
		key = r.Method + " " + r.URL.Path + "\n" + key
		if environmentID != "" {
			key = "environment " + environmentID + "\n" + key
		}
		if reserver, ok := s.store.(idempotencyReserver); ok {
			var fingerprint []byte
			if bindRequest {
				fingerprint = httpkit.IdempotencyFingerprint(r, hostHMACKeyBytes())
			}
			s.idempotentReserved(w, r, acct, reserver, key, fingerprint, next, stale)
			return
		}
		if status, body, err := s.store.GetIdempotent(r.Context(), acct.ID, key); err == nil {
			s.replayDeploymentSubmission(w, r, acct, status, body)
			return
		}
		cap := &captureWriter{ResponseWriter: w, status: http.StatusOK}
		next(cap, r, acct)
		if cap.replayable() {
			_ = s.store.PutIdempotent(r.Context(), acct.ID, key, cap.status, cap.body.Bytes())
		}
	}
}

// idempotencyReplayable reports whether a response may be stored for
// replay. A refusal that depends on account state or time — sign-in,
// payment, verification or permission, a missing resource, a rate limit,
// temporary unavailability — means the operation did not run, and the
// condition can clear. The CLI derives deploy keys from the deploy's
// content, so a cached refusal kept answering the same deploy for the whole
// 24 h replay window: after paying, verifying the email, or waiting out the
// hourly deploy limit, `gregale deploy` still got the old 402/403/429. A
// cached 404 did the same: `gregale deliver` to a webhook registered after
// the first attempt kept answering "no webhook registered" (H10-54). A 501
// is an operator gate that is not enabled yet (interactive sessions,
// ADR-1037 and ADR-1330); it clears when the operator enables it.
func idempotencyReplayable(status int) bool {
	switch status {
	case http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden, http.StatusNotFound,
		http.StatusTooManyRequests, http.StatusNotImplemented, http.StatusServiceUnavailable:
		return false
	}
	return true
}

// Binding refusals depend on fresh evidence and policy, and must not freeze a
// worker's exact recovery key for 24 hours after the recipient is verified.
// A full clone refusal clears once the source stops using a blocking resource
// or admission opens, so a retry with the same key must be evaluated again.
func idempotencyResponseReplayable(status int, body []byte) bool {
	if !idempotencyReplayable(status) {
		return false
	}
	if status != http.StatusConflict && status != http.StatusUnprocessableEntity {
		return true
	}
	var problem struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(body, &problem) != nil {
		return true
	}
	if status == http.StatusUnprocessableEntity {
		// These operator gates clear when the feature is enabled.
		return problem.Code != api.CodeReleasePhaseUnavailable && problem.Code != api.CodeSandboxCLIAppGrantsDisabled && problem.Code != api.CodeSandboxPrivateDisabled && problem.Code != api.CodeSandboxConnectorsDisabled
	}
	switch problem.Code {
	case "data_connection_check_required", "data_connection_check_busy", api.CodeImageRunCacheFull, "bindings_check_failed", "bindings_check_changed", api.CodeBindingReleaseRequired, api.CodeBindingReleasePolicyChanged, api.CodeRouteRemovalRequired, api.CodeRouteRemovalPolicyChanged,
		api.CodeFullEnvironmentCloneUnavailable, api.CodeCanaryCachePreparing, api.CodeCanaryCacheHeld, api.CodeCanaryCacheHoldChanged,
		api.CodeSandboxBootImageUnavailable, api.CodeSandboxNotReady, firstGitPreviewConfigurationChanged:
		return false
	default:
		return true
	}
}

// idempotencyAbandonAfter is how long an in-flight Idempotency-Key
// reservation blocks retries before it is presumed abandoned (the request
// crashed). It must outlast the slowest idempotent handler, a large source
// upload.
const idempotencyAbandonAfter = 15 * time.Minute

type idempotencyReserver interface {
	ReserveIdempotentRequest(ctx context.Context, accountID, key string, fingerprint []byte, abandonAfter time.Duration) (state.IdempotencyReservation, error)
	ReleaseIdempotent(ctx context.Context, accountID, key string) error
}

// idempotencyReclaimer takes back a completed response whose replay is
// stale. Optional: a store without it always replays.
type idempotencyReclaimer interface {
	ReclaimIdempotent(ctx context.Context, accountID, key string, status int, body []byte) (bool, error)
}

// deployReplayIsStale reports whether a stored deploy response names a
// deployment that has since failed, been cancelled, or been superseded. The
// CLI derives the deploy Idempotency-Key from the source digest and flags.
// Replaying a failed deployment meant that re-running the same `gregale
// deploy` after a transient build failure streamed the old failure again for
// the whole 24 h replay window (production-us, 2026-10-04). Redeploying an
// earlier source after a newer deploy likewise returned the superseded
// deployment instead of deploying it. None of these serve traffic, so
// running the deploy again cannot duplicate a live release.
func (s *server) deployReplayIsStale(ctx context.Context, acct state.Account, status int, body []byte) bool {
	if status < 200 || status > 299 {
		return false
	}
	var stored struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &stored); err != nil || stored.ID == "" {
		return false
	}
	dep, err := s.store.DeploymentByID(ctx, stored.ID)
	if err != nil {
		return false
	}
	if app, err := s.store.AppByID(ctx, dep.AppID); err != nil || app.AccountID != acct.ID {
		return false
	}
	switch dep.Status {
	case state.DeployFailed, state.DeployCancelled, state.DeploySuperseded:
		return true
	}
	return false
}

// idempotentReserved claims the key before running next. Checking for a
// cached response and storing one afterwards let two concurrent requests
// with one key — a client retrying after a timeout while the first is
// still running — both execute the operation. A non-nil fingerprint binds
// the key to this request (ADR-20261022204036).
func (s *server) idempotentReserved(w http.ResponseWriter, r *http.Request, acct state.Account, reserver idempotencyReserver, key string, fingerprint []byte, next accountHandler, stale replayStaleFunc) {
	res, err := reserver.ReserveIdempotentRequest(r.Context(), acct.ID, key, fingerprint, idempotencyAbandonAfter)
	if err == nil && !res.Reserved && !res.InFlight && !res.Conflict && stale != nil && stale(r.Context(), acct, res.Status, res.Body) {
		if reclaimer, ok := reserver.(idempotencyReclaimer); ok {
			reclaimed, reclaimErr := reclaimer.ReclaimIdempotent(r.Context(), acct.ID, key, res.Status, res.Body)
			switch {
			case reclaimErr == nil && reclaimed:
				res = state.IdempotencyReservation{Reserved: true}
			case reclaimErr == nil:
				// A concurrent retry reclaimed it first; report its state.
				res, err = reserver.ReserveIdempotentRequest(r.Context(), acct.ID, key, fingerprint, idempotencyAbandonAfter)
			}
		}
	}
	switch {
	case err != nil:
		// Fail open, as the replay lookup always has: an idempotency
		// store error must not turn every keyed request into an outage.
		next(w, r, acct)
	case res.Conflict:
		// Nothing ran, and the key keeps its first request's outcome: the
		// response is not stored, so retrying that request still replays.
		s.idempotencyMetrics.observeKeyReused(r)
		if s.log != nil {
			s.log.InfoContext(r.Context(), "idempotency key reused with a different request",
				"account_id", acct.ID, "method", r.Method, "route", r.Pattern)
		}
		api.WriteProblem(w, api.ErrIdempotencyKeyReused())
	case res.InFlight:
		code := api.CodeConflict
		if attempted, _ := r.Context().Value(deploymentSubmissionRequestKey{}).(bool); attempted {
			code = api.CodeDeploymentAttemptPending
		}
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, code,
			"Request in progress", "a request with this Idempotency-Key is still being processed; retry once it completes").
			WithHeader("Retry-After", "1"))
	case !res.Reserved:
		s.replayDeploymentSubmission(w, r, acct, res.Status, res.Body)
	default:
		cap := &captureWriter{ResponseWriter: w, status: http.StatusOK}
		next(cap, r, acct)
		ctx := context.WithoutCancel(r.Context())
		// A response with a one-time credential (httpkit.SkipIdempotentReplay)
		// or a refusal that asks to be retried releases the key: a retry runs
		// the operation again.
		if cap.replayable() {
			_ = s.store.PutIdempotent(ctx, acct.ID, key, cap.status, cap.body.Bytes())
			return
		}
		_ = reserver.ReleaseIdempotent(ctx, acct.ID, key)
	}
}

func replayIdempotent(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Idempotent-Replayed", "true")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// requireIdempotency is the stricter companion used by provider-admin
// mutations. A missing key is rejected instead of silently allowing a retry
// to repeat a money or fleet-state operation; the existing idempotent wrapper
// then provides the replay cache for valid keys.
func (s *server) requireIdempotency(next accountHandler) accountHandler {
	idempotent := s.idempotent(next)
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		if key == "" || len(key) > 255 {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Idempotency-Key required", "provider-admin mutations require an Idempotency-Key of 1..255 characters"))
			return
		}
		idempotent(w, r, acct)
	}
}

// captureWriter tees the response so idempotent() can persist it.
//
// Every handler that writes through this wrapper either sets
// application/json/problem+json (api.WriteProblem / explicit
// Content-Type at server.go:1132 / :1361) or is the dashboard HTML path
// which renders through html/template (templates/*.html). CodeQL cannot
// see through the ResponseWriter wrapper so it conservatively flags any
// Write as a possible HTML sink; the upstream content type and renderer
// make that unreachable. See the // lgtm[go/reflected-xss] false-positive
// suppression directly above the Write method.
type captureWriter struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
	// skipReplay is set by httpkit.SkipIdempotentReplay for a response that
	// carries a one-time credential.
	skipReplay bool
}

// SkipIdempotentReplay implements httpkit.IdempotentReplaySkipper.
func (c *captureWriter) SkipIdempotentReplay() { c.skipReplay = true }

// replayable reports whether the captured response may be stored for its
// Idempotency-Key. A refusal with Retry-After says it can clear, like a 429
// or 503: a policy check that ran out of time on a busy control plane kept
// answering the same `gregale deploy` for 24 hours, whose key is the deploy's
// content digest, although its hint said to retry in a few seconds.
func (c *captureWriter) replayable() bool {
	if c.skipReplay || c.status >= 400 && c.Header().Get("Retry-After") != "" {
		return false
	}
	return idempotencyResponseReplayable(c.status, c.body.Bytes())
}

func (c *captureWriter) WriteHeader(status int) {
	c.status = status
	c.ResponseWriter.WriteHeader(status)
}

// lgtm[go/reflected-xss] false-positive: captureWriter is a pass-through; upstream content type + renderer make the XSS sink unreachable. See captureWriter doc-comment.
func (c *captureWriter) Write(b []byte) (int, error) {
	c.body.Write(b)
	// lgtm[go/reflected-xss] false-positive: captureWriter is a pass-through; upstream content type + renderer make the XSS sink unreachable. See captureWriter doc-comment.
	return c.ResponseWriter.Write(b)
}

// --- helpers ---------------------------------------------------------------

// writeJSON, decodeJSON, decodeJSONSized and notFound are facades over
// pkg/apid/httpkit (ADR-982); new and lifted code calls httpkit directly.
func writeJSON(w http.ResponseWriter, status int, v any) { httpkit.WriteJSON(w, status, v) }

const defaultJSONBodyMaxBytes = httpkit.DefaultJSONBodyMaxBytes

func decodeJSON(r *http.Request, v any) error { return httpkit.DecodeJSON(r, v) }

func decodeJSONSized(r *http.Request, v any, maxBytes int64) error {
	return httpkit.DecodeJSONSized(r, v, maxBytes)
}

func (s *server) notFound(w http.ResponseWriter, what string) { httpkit.NotFound(w, what) }

// loadApp resolves a slug to an account-scoped App, collapsing cross-account
// lookups to 404 per the handler convention. Returns the resolved app or
// writes the error and returns false.
// loadApp is the cmd/apid-side facade. The body lives in
// pkg/auth (cmd/apid/auth_facade.go::loadApp is the bridge).
// Behaviour matches the pre-extraction shape — pkg/auth.LoadApp
// does the IDOR-safe slug→App lookup with the ownership predicate
// (app.AccountID == acct.ID) and the 404 "no such app" response on
// a cross-account or missing row. ADR-046.

func (s *server) WithRealtimeTicketsPreviewEnabled(enabled bool) *server {
	s.realtime.TicketsPreviewEnabled = enabled
	return s
}

// WithExtendedExecutionsEnabled gates new five-minute admissions after readers
// and guest protocol v5 have rolled out; replay and retained readers stay live.
func (s *server) WithExtendedExecutionsEnabled(enabled bool) *server {
	s.executionExtendedEnabled = enabled
	return s
}

// WithPythonDataProfileEnabled offers the python-data-v1 profile. Compute
// nodes must stage its base image and pin its artifacts first: without them
// every such run fails before it starts (ADR-171 amendment 8).
func (s *server) WithPythonDataProfileEnabled(enabled bool) *server {
	s.executionPythonDataEnabled = enabled
	return s
}

// WithFreePlanExecutionsEnabled opens plain Runs to the Free plan
// (ADR-20261224120000). Turning it off refuses new and existing Free access;
// Runs already admitted finish.
func (s *server) WithFreePlanExecutionsEnabled(enabled bool) *server {
	s.executionFreePlanEnabled = enabled
	return s
}

// WithExecutionNetworkAllowlistEnabled admits Runs that name hosts to reach
// (ADR-20261224160000). Every node's vmmd, schedd and gatewayd-internal must
// have the allowlist release first.
func (s *server) WithExecutionNetworkAllowlistEnabled(enabled bool) *server {
	s.executionNetworkAllowlistEnabled = enabled
	return s
}

func (s *server) WithExecutionEnvironments(enabled bool, bases map[api.ExecutionRuntime]string) *server {
	s.executionEnvironmentsEnabled = enabled
	s.executionEnvironmentBases = bases
	return s
}

// serveAgentSessionRoute serves one agent session path below
// /v1/apps/{slug}/workflows/{workflow}/agent-sessions/ for the deep workflow
// catch-all. It sets the path values and pattern each route would have had
// as its own registration. It reports false when rest is not a session path,
// so the caller answers 404.
func serveAgentSessionRoute(w http.ResponseWriter, r *http.Request, read, write http.HandlerFunc) bool {
	segs := strings.Split(r.PathValue("rest"), "/")
	for _, seg := range segs {
		if seg == "" {
			return false
		}
	}
	method := r.Method
	if method == http.MethodHead {
		method = http.MethodGet
	}
	var allow string
	var h http.HandlerFunc
	switch {
	case len(segs) == 1:
		allow = "DELETE, GET, HEAD"
		switch method {
		case http.MethodGet:
			r.Pattern = "GET /v1/apps/{slug}/workflows/{name}/agent-sessions/{session}"
			h = read
		case http.MethodDelete:
			r.Pattern = "DELETE /v1/apps/{slug}/workflows/{name}/agent-sessions/{session}"
			h = write
		}
	case len(segs) == 2 && segs[1] == "messages":
		allow = "POST"
		if method == http.MethodPost {
			r.Pattern = "POST /v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/messages"
			h = write
		}
	case len(segs) == 4 && segs[1] == "runs" && segs[3] == "events":
		allow = "GET, HEAD"
		if method == http.MethodGet {
			r.Pattern = "GET /v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/runs/{run}/events"
			h = read
		}
	case len(segs) == 4 && segs[1] == "runs" && segs[3] == "patch":
		allow = "GET, HEAD"
		if method == http.MethodGet {
			r.Pattern = "GET /v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/runs/{run}/patch"
			h = write
		}
	case len(segs) == 4 && segs[1] == "runs" && segs[3] == "model-stream":
		allow = "POST"
		if method == http.MethodPost {
			r.Pattern = "POST /v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/runs/{run}/model-stream"
			h = write
		}
	case len(segs) == 4 && segs[1] == "runs" && segs[3] == "cancel":
		allow = "POST"
		if method == http.MethodPost {
			r.Pattern = "POST /v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/runs/{run}/cancel"
			h = write
		}
	case len(segs) == 4 && segs[1] == "runs" && segs[3] == "retry":
		allow = "POST"
		if method == http.MethodPost {
			r.Pattern = "POST /v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/runs/{run}/retry"
			h = write
		}
	case len(segs) == 5 && segs[1] == "runs" && segs[3] == "approvals":
		allow = "GET, HEAD, POST"
		switch method {
		case http.MethodGet:
			r.Pattern = "GET /v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/runs/{run}/approvals/{approval}"
			h = write
		case http.MethodPost:
			r.Pattern = "POST /v1/apps/{slug}/workflows/{name}/agent-sessions/{session}/runs/{run}/approvals/{approval}"
			h = write
		}
		if h != nil {
			r.SetPathValue("approval", segs[4])
		}
	default:
		return false
	}
	if h == nil {
		r.Pattern = ""
		w.Header().Set("Allow", allow)
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return true
	}
	r.SetPathValue("name", r.PathValue("workflow"))
	r.SetPathValue("session", segs[0])
	if len(segs) > 2 {
		r.SetPathValue("run", segs[2])
	}
	h(w, r)
	return true
}
