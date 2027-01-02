// export_test.go exposes unexported identifiers to the external test package
// apidserver_test (ADR-982). External tests compile as a separate unit from
// the package and its internal tests, so `go test` never holds all of
// apidserver's tests in one compiler process. Package-level vars are exposed
// as pointers ((*apidserver.V)) and struct fields as pointer accessors
// ((*x.F())) so tests can read and write them.
//
// When an external test needs another unexported identifier, add it here.

package apidserver

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/apid/analyticsarchive"
	"github.com/onebox-faas/faas/pkg/apid/attention"
	"github.com/onebox-faas/faas/pkg/apid/envvars"
	"github.com/onebox-faas/faas/pkg/apid/issueslack"
	"github.com/onebox-faas/faas/pkg/apid/operatorobs"
	"github.com/onebox-faas/faas/pkg/apid/outboundai"
	"github.com/onebox-faas/faas/pkg/apid/postgresexport"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/apid/secretrotation"
	"github.com/onebox-faas/faas/pkg/apid/tenantconnections"
	"github.com/onebox-faas/faas/pkg/apid/toolregistry"
	"github.com/onebox-faas/faas/pkg/mcphosting"
	"github.com/onebox-faas/faas/pkg/objectreadprobe"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/apid/analyticsrollup"
	"github.com/onebox-faas/faas/pkg/apid/apidsource"
	"github.com/onebox-faas/faas/pkg/apid/appevents"
	"github.com/onebox-faas/faas/pkg/apid/billingruns"
	"github.com/onebox-faas/faas/pkg/apid/billingsync"
	"github.com/onebox-faas/faas/pkg/apid/claim"
	"github.com/onebox-faas/faas/pkg/apid/consumerbilling"
	"github.com/onebox-faas/faas/pkg/apid/consumercontrols"
	"github.com/onebox-faas/faas/pkg/apid/consumercredits"
	"github.com/onebox-faas/faas/pkg/apid/consumersignup"
	"github.com/onebox-faas/faas/pkg/apid/datapipelines"
	"github.com/onebox-faas/faas/pkg/apid/durable"
	"github.com/onebox-faas/faas/pkg/apid/edgerules"
	"github.com/onebox-faas/faas/pkg/apid/issuetrackers"
	"github.com/onebox-faas/faas/pkg/apid/logerasure"
	"github.com/onebox-faas/faas/pkg/apid/managedpg"
	"github.com/onebox-faas/faas/pkg/apid/managedrealtime"
	"github.com/onebox-faas/faas/pkg/apid/market"
	"github.com/onebox-faas/faas/pkg/apid/object"
	"github.com/onebox-faas/faas/pkg/apid/oidcrepo"
	"github.com/onebox-faas/faas/pkg/apid/operation"
	"github.com/onebox-faas/faas/pkg/apid/product"
	"github.com/onebox-faas/faas/pkg/apid/promotion"
	"github.com/onebox-faas/faas/pkg/apid/statementinvoices"
	"github.com/onebox-faas/faas/pkg/apid/tenantplans"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/environmentgitops"
	"github.com/onebox-faas/faas/pkg/environmentsync"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/gitlabsource"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/issuetracker"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/oidc"
	"github.com/onebox-faas/faas/pkg/profiling"
	"github.com/onebox-faas/faas/pkg/promql"
	"github.com/onebox-faas/faas/pkg/realtime"
	objruntime "github.com/onebox-faas/faas/pkg/rehearsalobj/runtime"
	pgruntime "github.com/onebox-faas/faas/pkg/rehearsalpg/runtime"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/sessioncookie"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/state/statetest"
	"github.com/onebox-faas/faas/pkg/wire"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
	"net/url"
)

var ResolveAlertmanagerURL = resolveAlertmanagerURL

var NarrowTarGz = narrowTarGz

var StagedContextsOverLimit = stagedContextsOverLimit

var DeploymentChangeSummary = deploymentChangeSummary

var AuditChangeLabel = auditChangeLabel

var HealthConfidenceFlap = healthConfidenceFlap

var ValidateWebhookURL = validateWebhookURL

var WebhookTargetProblem = webhookTargetProblem

var CronResidentSecondsPerMonth = cronResidentSecondsPerMonth

// SealNotificationChannel validates a channel create request (ADR-749).
var SealNotificationChannel = sealChannel

var BuildDebugRequestCorrelation = buildDebugRequestCorrelation
var DashboardDebugStatusView = dashboardDebugStatusView

// ManifestDeclaresManagedBinding is the deploy-time bound-app check
// (ADR-20261110120000).
var ManifestDeclaresManagedBinding = manifestDeclaresManagedBinding

// Package-level types
type AffectedPartition = affectedPartition
type AnnotationForm = annotationForm
type AuditFailedOps = auditFailedOps
type Auditor = auditor
type BatchCreateResponse = batchCreateResponse
type CachedSource = cachedSource
type CaptureNotifier = captureNotifier
type ChannelDeliverer = channelDeliverer
type CloneCaptureBarrierObservation = cloneCaptureBarrierObservation
type CloneCoordinatorFixture = cloneCoordinatorFixture
type ComputeNodeHeartbeatsResponse = computeNodeHeartbeatsResponse
type ComputeNodeResponse = computeNodeResponse
type ConsumeRefundProvider = consumeRefundProvider
type DebugEvidenceSpan = debugEvidenceSpan
type DebugRunningEvent = debugRunningEvent
type DebugTelemetryCursorFilters = debugTelemetryCursorFilters
type DebugTelemetryFilters = debugTelemetryFilters
type ErrEnvClassifier = errEnvClassifier
type ErrorsCursorShape = errorsCursorShape
type ExtractLimits = extractLimits
type FailedLoginRow = failedLoginRow
type FakeObjectProvider = fakeObjectProvider
type FeatureFlagEvidencePage = featureFlagEvidencePage
type FeatureFlagOutcome = featureFlagOutcome
type FeatureFlagOutcomesResponse = featureFlagOutcomesResponse
type FeatureFlagRequestEvidence = featureFlagRequestEvidence
type FeatureFlagRolloutPromotionResponse = featureFlagRolloutPromotionResponse
type GithubActivityResponse = githubActivityResponse
type GithubCheckActivityResponse = githubCheckActivityResponse
type GithubWebhookActivityResponse = githubWebhookActivityResponse
type GoogleJWKSVerifier = googleJWKSVerifier
type InspectFeatureFlagRequest = inspectFeatureFlagRequest
type LiveClient = liveClient
type ManagedWorkflowDependencyInput = managedWorkflowDependencyInput
type ManagedWorkflowObservedStep = managedWorkflowObservedStep
type NoopMailer = noopMailer
type NoopNotifier = noopNotifier
type NopReadCloser = nopReadCloser
type PendingHostnameRow = pendingHostnameRow
type PgHandlerEnv = pgHandlerEnv
type PlanCron = planCron
type PlanTokenWire = planTokenWire

var CachedProjectApplyFields = cachedProjectApplyFields

type ProjectEnvironmentBindingClone = projectEnvironmentBindingClone
type PrometheusTargetGroup = prometheusTargetGroup
type PromoteFeatureFlagRolloutRequest = promoteFeatureFlagRolloutRequest
type RecordingMailer = recordingMailer
type ResendEvent = resendEvent
type RollbackFeatureFlagsRequest = rollbackFeatureFlagsRequest
type RouteStats = routeStats
type RuntimeConfigEntryResponse = runtimeConfigEntryResponse
type RuntimeConfigManager = runtimeConfigManager
type RuntimeConfigRestartNotifier = runtimeConfigRestartNotifier
type ScanPlanResponse = scanPlanResponse
type Server = server

func (s *server) DataPipelines() **datapipelines.Handler { return &s.dataPipelines }

func (s *server) ConfigurePipelineAPIApp(ctx context.Context, a state.Account, app state.App) error {
	return s.configurePipelineAPIApp(ctx, a, app)
}

type SourceRefManagedPostgresProvider = sourceRefManagedPostgresProvider
type SourceRefTestEnv = sourceRefTestEnv
type SpyNotifier = spyNotifier
type StartUploadRequest = startUploadRequest
type StartUploadResponse = startUploadResponse
type StubGithubdClient = stubGithubdClient
type StubRollbackArtifactVerifier = stubRollbackArtifactVerifier
type TestEnv = testEnv
type UpdateFeatureFlagsRequest = updateFeatureFlagsRequest

// Package-level consts
const AppTaskTestDigest = appTaskTestDigest
const AppWebhookSecretSealLabel = appWebhookSecretSealLabel
const BuilderdMetricsDiscoveryPath = builderdMetricsDiscoveryPath
const CertStatusPending = certStatusPending
const ComputeMetricsDiscoveryPath = computeMetricsDiscoveryPath
const CsrfActionLogout = csrfActionLogout
const CsrfActionSessionRevoke = csrfActionSessionRevoke
const CsrfActionSessionsRevokeAll = csrfActionSessionsRevokeAll
const DashboardAsyncInvocationPath = dashboardAsyncInvocationPath
const DashboardDataAPICookie = dashboardDataAPICookie
const DashboardAuthSettingsCookie = dashboardAuthSettingsCookie
const DashboardPreviewDestroyCSRFCookie = dashboardPreviewDestroyCSRFCookie
const DashboardDebugReplayCSRFCookie = dashboardDebugReplayCSRFCookie
const DashboardDevBridgeAction = dashboardDevBridgeAction
const DashboardDevBridgeCSRFCookie = dashboardDevBridgeCSRFCookie
const DashboardEdgeRulesAction = dashboardEdgeRulesAction
const DashboardEdgeRulesCSRFCookie = dashboardEdgeRulesCSRFCookie
const DashboardFailedEventsAction = dashboardFailedEventsAction
const DashboardFailedEventsCSRFCookie = dashboardFailedEventsCSRFCookie
const DashboardFailedEventsPageSize = dashboardFailedEventsPageSize
const DashboardInstanceAction = dashboardInstanceAction
const DashboardInstanceCSRFCookie = dashboardInstanceCSRFCookie
const DashboardIssueCookie = dashboardIssueCookie
const DashboardJobSchedulePolicyAction = dashboardJobSchedulePolicyAction
const DashboardJobSchedulePolicyCookie = dashboardJobSchedulePolicyCookie
const DashboardJobsAction = dashboardJobsAction
const DashboardJobsCSRFCookie = dashboardJobsCSRFCookie
const DashboardKeyConfirmField = dashboardKeyConfirmField
const DashboardKeyDeleteCSRFCookie = dashboardKeyDeleteCSRFCookie
const DashboardMFAPath = dashboardMFAPath
const DashboardMCPAlertCookie = dashboardMCPAlertCookie
const DashboardMirrorsCSRFCookie = dashboardMirrorsCSRFCookie
const DashboardReplayFailedAction = dashboardReplayFailedAction
const DashboardReplayFailedCSRFCookie = dashboardReplayFailedCSRFCookie
const DashboardRollbackCSRFCookie = dashboardRollbackCSRFCookie
const DashboardSecretCSRFCookie = dashboardSecretCSRFCookie
const DashboardStorageCSRFCookie = dashboardStorageCSRFCookie
const DashboardTenantSurfacesCSRFCookie = dashboardTenantSurfacesCSRFCookie
const DashboardWebhooksAction = dashboardWebhooksAction
const DashboardWebhooksCSRFCookie = dashboardWebhooksCSRFCookie
const DebugDependencyComparisonMaxItems = debugDependencyComparisonMaxItems
const DebugDependencyHistoryMaxGroups = debugDependencyHistoryMaxGroups
const DebugDependencyHistoryMaxOutput = debugDependencyHistoryMaxOutput
const DebugRunningEventKind = debugRunningEventKind
const DebugTelemetryAnonymousConsumer = debugTelemetryAnonymousConsumer
const DefaultCLIAuthURLBase = defaultCLIAuthURLBase
const DevPatchDeliveryEnv = devPatchDeliveryEnv
const DevSourceManifestsKept = devSourceManifestsKept
const EmailVerificationPath = emailVerificationPath
const FeatureFlagAutoAdvanceActor = featureFlagAutoAdvanceActor
const GithubBindAction = githubBindAction
const GithubBindCSRFCookie = githubBindCSRFCookie
const GithubConnectAction = githubConnectAction
const GithubConnectCSRFCookie = githubConnectCSRFCookie
const GithubConnectReturnCookie = githubConnectReturnCookie
const GithubNoAppInstallError = githubNoAppInstallError
const GithubWizardCreateAction = githubWizardCreateAction
const GithubWizardCreateCSRFCookie = githubWizardCreateCSRFCookie
const GoodSidecarImage = goodSidecarImage
const GoogleAuthNonceCookie = googleAuthNonceCookie
const GoogleAuthPKCECookie = googleAuthPKCECookie
const GoogleAuthStateCookie = googleAuthStateCookie
const GoogleCallbackPath = googleCallbackPath
const ImagedMetricsDiscoveryPath = imagedMetricsDiscoveryPath
const InboundWebhookSignatureTolerance = inboundWebhookSignatureTolerance
const ListAuditLogLimitDefault = listAuditLogLimitDefault
const LoginPath = loginPath
const MaxMetricsDiscoveryTargets = maxMetricsDiscoveryTargets
const NodeMetricsDiscoveryPath = nodeMetricsDiscoveryPath
const OauthCodeCallbackPath = oauthCodeCallbackPath
const OauthCodeStateCookie = oauthCodeStateCookie
const OauthHTTPTimeout = oauthHTTPTimeout
const OauthResponseMaxBytes = oauthResponseMaxBytes
const PassedObjectStorageVerification = passedObjectStorageVerification
const PassedPostgresVerification = passedPostgresVerification
const PlanCacheTTL = planCacheTTL
const Pr3AdminEmail = pr3AdminEmail
const ProbeFail = probeFail
const ProfileDeploymentPolicyAction = profileDeploymentPolicyAction
const ProfileDeploymentPolicyCookie = profileDeploymentPolicyCookie
const ProfileInvestigationCSRFAction = profileInvestigationCSRFAction
const ProfileInvestigationCSRFCookie = profileInvestigationCSRFCookie
const PromtailMetricsDiscoveryPath = promtailMetricsDiscoveryPath
const RealtimedMetricsDiscoveryPath = realtimedMetricsDiscoveryPath
const RequestAnalyticsRouteMaxLength = requestAnalyticsRouteMaxLength
const RouteCostByRequestTime = routeCostByRequestTime
const RouteCostByRequests = routeCostByRequests
const RuntimeConfigAppNameBlocklist = runtimeConfigAppNameBlocklist
const RuntimeConfigAppTaskConcurrency = runtimeConfigAppTaskConcurrency

const RuntimeConfigAppTaskQueueDepth = runtimeConfigAppTaskQueueDepth
const RuntimeConfigDataPlacement = runtimeConfigDataPlacement
const RuntimeConfigDomainDoctor = runtimeConfigDomainDoctor
const RuntimeConfigDomainDoctorTTL = runtimeConfigDomainDoctorTTL
const RuntimeConfigHSTS = runtimeConfigHSTS
const RuntimeConfigMixedCaseSecretKeys = runtimeConfigMixedCaseSecretKeys
const RuntimeConfigS3 = runtimeConfigS3
const RuntimeConfigPlatformReleasePause = runtimeConfigPlatformReleasePause
const SafeReleaseEmergencyGrace = safeReleaseEmergencyGrace
const ScanSpoolRootEnv = scanSpoolRootEnv
const ScheddMetricsDiscoveryPath = scheddMetricsDiscoveryPath
const GatewaydPublicEdgeMetricsDiscoveryPath = gatewaydPublicEdgeMetricsDiscoveryPath
const CloudflaredMetricsDiscoveryPath = cloudflaredMetricsDiscoveryPath
const S3GatewayComputeMetricsDiscoveryPath = s3GatewayComputeMetricsDiscoveryPath
const CloudflaredS3MetricsDiscoveryPath = cloudflaredS3MetricsDiscoveryPath
const AgentproxydNodeMetricsDiscoveryPath = agentproxydNodeMetricsDiscoveryPath
const ForwarddMetricsDiscoveryPath = forwarddMetricsDiscoveryPath
const ServiceCallerKeysCacheControl = serviceCallerKeysCacheControl

// sessionCookie is the legacy session cookie name test fixtures send; the
// handlers read both names through pkg/sessioncookie (ADR-20261026112500).
const sessionCookie = sessioncookie.LegacyName

const SessionCookie = sessionCookie
const SessionCookieLifetime = sessionCookieLifetime
const SourceSpoolRootEnv = sourceSpoolRootEnv
const StripeWebhookSecretForTest = stripeWebhookSecretForTest
const SweepDefaultReason = sweepDefaultReason
const UploadSessionOpenCap = uploadSessionOpenCap
const VmmdMetricsDiscoveryPath = vmmdMetricsDiscoveryPath

// Package-level vars
var ProjectDashboardDomainsForTest = (*server).projectDashboardDomains
var SendCertIssuanceFailedEmailForTest = (*server).sendCertIssuanceFailedEmail
var AppsDomainFunc = &appsDomainFunc
var BuildPlanCacheOnce = &buildPlanCacheOnce
var CapsDecl = &capsDecl
var CertDialContextFunc = &certDialContextFunc
var CertLookupIPFunc = &certLookupIPFunc
var ChannelSender = &channelSender
var TestRelayPoll = &testRelayPoll
var ChannelTestRelayWait = &channelTestRelayWait
var CnameLookupFunc = &cnameLookupFunc
var DialCertFunc = &dialCertFunc
var ErrCertAddressBlocked = &errCertAddressBlocked
var ErrCDNCert = &errCDNCert
var ErrCertFailure = &errCertFailure
var ErrClassifierHostHashFailed = &errClassifierHostHashFailed
var ErrClassifierInsert = &errClassifierInsert
var ErrClassifierInternal = &errClassifierInternal
var ErrClassifierPortRange = &errClassifierPortRange
var ErrClassifierUUIDParse = &errClassifierUUIDParse
var ErrCloneCompensationUnavailable = &errCloneCompensationUnavailable
var ErrGithubdNotReady = &errGithubdNotReady
var ErrIsolatedObjectStorageCloneUnsupported = &errIsolatedObjectStorageCloneUnsupported
var HostHMACKey = &hostHMACKey
var HostIdentitiesForUnseal = &hostIdentitiesForUnseal
var MfaIdentities = &mfaIdentities
var MfaIdentity = &mfaIdentity
var MfaRecipient = &mfaRecipient
var ObsJailInternalMarkers = &obsJailInternalMarkers
var ObsSealedBlobMarkers = &obsSealedBlobMarkers
var OutboundCredentialRecipient = &outboundCredentialRecipient
var OutboundDomainRecipient = &outboundDomainRecipient
var OutboundWriteMode = &outboundWriteMode
var RuntimeDomainRecipient = &runtimeDomainRecipient
var RuntimeWriteMode = &runtimeWriteMode
var RuntimeSecretRecipient = runtimeSecretRecipient
var RuntimeSealDomainBlocksRekey = runtimeSealDomainBlocksRekey
var RuntimeSecretsBound = &runtimeSecretsBound
var LoadRuntimeSecretBinding = loadRuntimeSecretBinding
var LoadCloneWorkerSealing = loadCloneWorkerSealing
var RuntimeSecretBinding = runtimeSecretBinding
var InstallRuntimeSigner = installRuntimeSigner
var PgBackupStateRoot = &pgBackupStateRoot
var PlanCache = &planCache
var PlanCacheRoot = &planCacheRoot
var PlanCacheRootErr = &planCacheRootErr
var PlanCacheRootOnce = &planCacheRootOnce
var PlanSourceCache = &planSourceCache
var RouteProbeChallengeDelay = &routeProbeChallengeDelay
var SetSecretRecipient = &setSecretRecipient
var SourceDomainRecipient = &sourceDomainRecipient
var HostHMACKeyBytes = hostHMACKeyBytes
var BuildDomainRecipient = &buildDomainRecipient
var BuildWriteMode = &buildWriteMode
var EdgeDomainRecipient = &edgeDomainRecipient
var EdgeWriteMode = &edgeWriteMode
var AlertingDomainRecipient = &alertingDomainRecipient
var AlertingWriteMode = &alertingWriteMode
var StorageDomainRecipient = &storageDomainRecipient
var StorageWriteMode = &storageWriteMode
var StorageCredentialRecipients = storageCredentialRecipients
var DeliveryDomainRecipient = &deliveryDomainRecipient
var DeliveryWriteMode = &deliveryWriteMode
var CommitConnectionRecipients = commitConnectionRecipients
var ExecutionPayloadRecipients = executionPayloadRecipients
var SealAppWebhookSecret = sealAppWebhookSecret
var AccountDomainIdentities = &accountDomainIdentities
var AccountWriteMode = &accountWriteMode
var AccountRecipients = accountRecipients
var AccountIdentities = accountIdentities
var WorkflowPlanRecipients = workflowPlanRecipients
var CloneSealRecipient = cloneSealRecipient
var HoldsIdentityFor = holdsIdentityFor
var SealInboundWebhookSigningSecret = sealInboundWebhookSigningSecret
var SealGitLabTokens = sealGitLabTokens
var OpenGitLabTokens = openGitLabTokens
var OpenIssueSlackToken = openIssueSlackToken

// RealtimeHostKeys exposes the keys apid gives managed realtime.
func RealtimeHostKeys() (func() ([]*agekey.Recipient, error), func(context.Context) []*agekey.Identity) {
	h := realtimeHost{}
	return h.SecretRecipients, h.HostIdentitiesForUnseal
}

var VerifyInboundWebhook = verifyInboundWebhook
var SealMCPPagerDutyWebhookSecret = sealMCPPagerDutyWebhookSecret

// StatementInvoicesHostSecrets exposes the billing-key seal and open apid
// gives statement invoices.
func StatementInvoicesHostSecrets() (func(string, []byte, int) ([]byte, error), func([]byte) (string, []byte, error)) {
	return statementInvoicesHost{}.SealSecret, statementInvoicesHost{}.OpenSecret
}

var SealPresetWebhookSecret = sealPresetWebhookSecret
var SealMCPFallbackSecret = sealMCPFallbackSecret
var SealMCPPagerDutyKey = sealMCPPagerDutyKey
var SealAppLogDrainAuthHeader = sealAppLogDrainAuthHeader
var SourceWriteMode = &sourceWriteMode
var SseChannels = &sseChannels
var TimeNow = &timeNow
var TxtLookupFunc = &txtLookupFunc

// Package-level funcs
var LoadSealDomains = loadSealDomains
var CheckAccountRecipients = checkAccountRecipients
var SealOutboundCredential = sealOutboundCredential
var AccountAbuseHoldView = accountAbuseHoldView
var ActivatedAPIDListener = activatedAPIDListener
var AggregateWakeTimeline = aggregateWakeTimeline
var AlertChannelItem = alertChannelItem
var AlertRuleReq = alertRuleReq
var AllocateRequestAnalyticsRouteCost = allocateRequestAnalyticsRouteCost
var AllocateRequestAnalyticsRouteCostByTime = allocateRequestAnalyticsRouteCostByTime
var AnnotateDeploymentCPURegressions = annotateDeploymentCPURegressions
var AnnotateRouteDeploymentCPURegressions = annotateRouteDeploymentCPURegressions
var ApiManifestFromState = apiManifestFromState
var ApidListener = apidListener
var AppDeclaresTCPListener = appDeclaresTCPListener
var AppInternalTCPPort = appInternalTCPPort
var AppDeclaresUDPListener = appDeclaresUDPListener
var AppHostForDomain = appHostForDomain
var AppIDFromPayload = appIDFromPayload
var ApplyProjectOneWorkloadTarGz = applyProjectOneWorkloadTarGz
var AssertCloneCaptureHasNoPoint = assertCloneCaptureHasNoPoint
var AssertProblem = assertProblem
var AssertPromotionWeights = assertPromotionWeights
var AttachRequestAnalyticsRouteDeploymentObservations = attachRequestAnalyticsRouteDeploymentObservations
var AuditEventResponse = auditEventResponse
var BeginVerificationTask = beginVerificationTask
var BoolJSON = boolJSON
var BoolPtr = boolPtr
var BucketResponse = bucketResponse
var BuildCachedSourceRequest = buildCachedSourceRequest
var BuildCapturedProjectEnvironmentDatabasePlans = buildCapturedProjectEnvironmentDatabasePlans
var BuildCapturedProjectEnvironmentObjectPlans = buildCapturedProjectEnvironmentObjectPlans
var BuildDebugCriticalPathHistory = buildDebugCriticalPathHistory
var BuildDebugDependencyComparisonBetween = buildDebugDependencyComparisonBetween
var BuildDebugDependencyDeploymentComparison = buildDebugDependencyDeploymentComparison
var BuildDebugDependencyLatencyHistory = buildDebugDependencyLatencyHistory
var BuildEnvDiffResponse = buildEnvDiffResponse
var BuildObsTenantUsageProfiles = buildObsTenantUsageProfiles
var BuildSourceRefTarGz = buildSourceRefTarGz
var BuildTestAlertEvent = buildTestAlertEvent
var BuildTestTarGz = buildTestTarGz
var CapturedCloneConfigurationResources = capturedCloneConfigurationResources
var CapturedCloneObjectWorkerContract = capturedCloneObjectWorkerContract
var CapturedProjectEnvironmentDatabaseResources = capturedProjectEnvironmentDatabaseResources
var CapturedProjectEnvironmentObjectResources = capturedProjectEnvironmentObjectResources
var CheckTXT = checkTXT
var CheckedRollbackAPIFixture = checkedRollbackAPIFixture
var ClaimAppRestart = claimAppRestart
var ClassifierFailureMetricReason = classifierFailureMetricReason
var ClientIPFromRequest = clientIPFromRequest
var CloneCaptureBarrierFixture = cloneCaptureBarrierFixture
var CloneConfigurationFenceMatches = cloneConfigurationFenceMatches
var ClosePoolAfterCancel = closePoolAfterCancel

var StartFinalFlusher = startFinalFlusher
var CompletePromotionProbe = completePromotionProbe
var CompleteVerificationTask = completeVerificationTask
var CompletenessWindow = completenessWindow
var ComputeAffectedPartition = computeAffectedPartition
var ComputeMetricsTarget = computeMetricsTarget
var ConfigureSourceRefManagedPostgres = configureSourceRefManagedPostgres
var Contains = contains
var CookieDo = cookieDo
var CountAffectedRequests = countAffectedRequests
var RegressionBaselineRoutes = regressionBaselineRoutes

var DebugCursorWindow = debugCursorWindow
var CreateApp = createApp

// CustomHistoryEnv is setup with custom metric history (and so OTLP ingest) on.
var CustomHistoryEnv = customHistoryEnv

// PostOTLPEncoded sends one OTLP metrics export to app shop with a
// Content-Encoding (ADR-20261029203000).
func PostOTLPEncoded(t *testing.T, e testEnv, contentType, encoding string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/v1/apps/shop/otlp/v1/metrics", bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+e.key)
	r.Header.Set("Content-Type", contentType)
	r.Header.Set("Content-Encoding", encoding)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	return rec
}

var CreateAppTaskForTest = createAppTaskForTest
var CreateExecutionAs = createExecutionAs
var CreateProjectEnvironmentConfigFixture = createProjectEnvironmentConfigFixture
var CreateRunsOnlyKey = createRunsOnlyKey
var DaemonMetricsTarget = daemonMetricsTarget
var DashboardCronSchedulePolicyAction = dashboardCronSchedulePolicyAction
var DashboardCronSchedulePolicyCookie = dashboardCronSchedulePolicyCookie
var DashboardCustomerOperationsURL = dashboardCustomerOperationsURL
var DashboardInputToken = dashboardInputToken
var DashboardLogDrainPageItem = dashboardLogDrainPageItem
var DashboardOperationListOptions = dashboardOperationListOptions
var DashboardOperationSubjectURL = dashboardOperationSubjectURL
var DashboardPOST = dashboardPOST
var DataAPITaskCommand = dataAPITaskCommand
var DataAPITaskKind = dataAPITaskKind
var DataUpstreamResponseFromState = dataUpstreamResponseFromState
var DebugCoverageSignal = debugCoverageSignal
var DebugCoverageTimestamp = debugCoverageTimestamp
var DebugRegressionCandidateRoutes = debugRegressionCandidateRoutes
var DebugRegressionObservationToItem = debugRegressionObservationToItem
var DebugRegressionParams = debugRegressionParams
var DebugRequestIDCandidates = debugRequestIDCandidates
var DebugReplayRequestPath = debugReplayRequestPath
var DebugRouteMatches = debugRouteMatches
var RegressionAppsAfter = regressionAppsAfter
var DebugTelemetryCursorParams = debugTelemetryCursorParams
var DebugTelemetryExportFilename = debugTelemetryExportFilename
var DecodeBindingInventory = decodeBindingInventory
var DecodeDebugTelemetryCursor = decodeDebugTelemetryCursor
var DecodePlanToken = decodePlanToken
var DecodePlatformTenantActivityCursor = decodePlatformTenantActivityCursor
var DecodeProjectEnvironmentPromotionToken = decodeProjectEnvironmentPromotionToken
var DefaultDeps = defaultDeps
var DegradedAccountSLO = degradedAccountSLO
var DelayedTaskSchedule = delayedTaskSchedule
var DeriveLast4FromHash = deriveLast4FromHash
var DevPatchEntriesToState = devPatchEntriesToState
var DevSessionSlug = devSessionSlug
var DialCert = dialCert
var DiscardLogger = discardLogger
var DoctorReportFromObs = doctorReportFromObs
var DrainAuditOutboxOnce = drainAuditOutboxOnce
var DrainOrgActivityOutboxOnce = drainOrgActivityOutboxOnce
var DurableMetric = durableMetric
var EchoDebugSince = echoDebugSince
var EdgeRuleRouteReq = edgeRuleRouteReq
var EffectiveInvocationRetryPolicy = effectiveInvocationRetryPolicy
var EmergencyAbortSweep = emergencyAbortSweep
var EmitSkippedAuditRows = emitSkippedAuditRows
var EmitWorkloadSkippedRow = emitWorkloadSkippedRow
var EnableAppTaskAPIForTest = enableAppTaskAPIForTest
var EnableExecutionAPIForTest = enableExecutionAPIForTest
var EncodeDebugTelemetryCursor = encodeDebugTelemetryCursor
var EncodeDebugTelemetryCursorWithFilters = encodeDebugTelemetryCursorWithFilters
var EncodeErrorsCursor = encodeErrorsCursor
var EncodePlatformTenantActivityCursor = encodePlatformTenantActivityCursor
var EncodeSuspectedDependency = encodeSuspectedDependency
var EnforceCreateTriggerCaps = enforceCreateTriggerCaps
var EnvironmentAppsWithoutLiveDeployment = environmentAppsWithoutLiveDeployment
var ProductionAppsWithoutRelease = productionAppsWithoutRelease
var EvaluateProjectedQuotaGate = evaluateProjectedQuotaGate
var EvaluateQuotaGate = evaluateQuotaGate
var ExecutionRequest = executionRequest
var ExtractInputValue = extractInputValue
var ExtractTarGzToDir = extractTarGzToDir
var FailedStageFromJSON = failedStageFromJSON
var RuntimeBundleForSDK = runtimeBundleForSDK

// RunFeatureFlagLifecycleCheck runs the lifecycle reconciler for one
// environment at now (ADR 20261114150000 §4).
func RunFeatureFlagLifecycleCheck(s *server, env state.FeatureFlagAutoRolloutCandidate, now time.Time) {
	r := &featureFlagLifecycleReconciler{server: s}
	r.checkEnvironment(context.Background(), s.store.(state.AuditEventOutboxStore), env, now)
}

// RunFlagExperimentPass runs one pass of the experiment reconciler at now
// (ADR 20261115163113 §3).
func RunFlagExperimentPass(s *server, now time.Time) {
	events, _ := s.store.(state.FlagEventStore)
	r := &flagExperimentReconciler{server: s, store: s.store.(state.FlagExperimentStore), events: events}
	r.runPass(context.Background(), now)
	// Cohorts refresh in their own loop (startCohortRefresher); a test pass
	// runs it too.
	r.refreshCohorts(context.Background(), now)
}

// StartCohortRefresher starts the cohort refresher loop until ctx ends.
func StartCohortRefresher(ctx context.Context, s *server) {
	startCohortRefresher(ctx, s, nil)
}

func FeatureFlagRequiredCapabilities(config flags.Config) []string {
	var out []string
	for _, c := range featureFlagRequiredCapabilities(config) {
		out = append(out, c.capability)
	}
	return out
}

var FeatureFlagOutcomeQuery = featureFlagOutcomeQuery
var FetchAccountMetricsSnapshot = fetchAccountMetricsSnapshot
var FindDashboardCookie = findDashboardCookie
var FindEventByKind = findEventByKind
var FinishExecutionWithArtifact = finishExecutionWithArtifact
var FlagEvidenceQuery = flagEvidenceQuery
var FocusExportProblem = focusExportProblem
var GetCachedBuildPlan = getCachedBuildPlan
var GithubAppInstallURL = githubAppInstallURL
var GithubDeploysAvailabilityProbe = githubDeploysAvailabilityProbe
var HasDeclaredRouteSource = hasDeclaredRouteSource
var HexPrefix = hexPrefix
var IdempotencyReplayable = idempotencyReplayable
var IdempotencyResponseReplayable = idempotencyResponseReplayable
var InjectCSRFToken = injectCSRFToken
var InstallPromFixture = installPromFixture
var IntPtr = intPtr
var IsDigestPinned = isDigestPinned
var IsPublicCertAddress = isPublicCertAddress
var IsSecurityHeadersRule = isSecurityHeadersRule
var IssueCreateToken = issueCreateToken

func IssueDecode[T any](p0 *testing.T, p1 *httptest.ResponseRecorder, p2 int) T {
	return issueDecode[T](p0, p1, p2)
}

var IssueSeedDeployment = issueSeedDeployment
var IssueSend = issueSend
var Itoa = itoa
var KafkaSkipVerifyRequested = kafkaSkipVerifyRequested
var KeyPrefixFromHash = keyPrefixFromHash
var KeyedReplayProblem = keyedReplayProblem
var LifecycleObserverLinkProblem = lifecycleObserverLinkProblem
var LoadHostHMACKey = loadHostHMACKey
var LoadManagedPostgres = loadManagedPostgres
var LoadSessionManager = loadSessionManager

// LoadSourceRefManifest loads a manifest for an account that may use
// everything about agents, or nothing.
func LoadSourceRefManifest(sourcePath string, app state.App, plan api.Plan, agents bool) (*gregalemanifest.Manifest, *api.Problem) {
	return loadSourceRefManifest(sourcePath, app, plan, manifestAgents{steps: agents, declared: agents})
}

var LookupPlanCache = lookupPlanCache
var MakeFeatureFlagOutcomesResponse = makeFeatureFlagOutcomesResponse
var ManagedExecutionWorkflowStepLabel = managedExecutionWorkflowStepLabel
var ManagedPostgresAccountingDiagnosticsView = managedPostgresAccountingDiagnosticsView
var ManagedPostgresCapabilitiesView = managedPostgresCapabilitiesView
var ProjectManagedPostgresDashboard = projectManagedPostgresDashboard
var ManagedPostgresConnectionURL = managedPostgresConnectionURL
var ManagedPostgresNotConfiguredProblem = managedPostgresNotConfiguredProblem
var ManagedPostgresPlanAllows = managedPostgresPlanAllows
var ManagedPostgresProblem = managedPostgresProblem
var ManagedPostgresSpecFromRequest = managedPostgresSpecFromRequest
var ManagedPostgresUsageCeilings = managedPostgresUsageCeilings

// ManagedPostgresUsageOperatorView and ManagedPostgresUsageView build the
// usage views with the history limit off (ADR-20261123062111 D2 has its own
// test).
func ManagedPostgresUsageOperatorView(accountID string, summary managedpostgres.UsageSummary, limits api.ManagedPostgresPlanLimits, capMode managedpostgres.CapEnforcementMode, overage bool) (api.ManagedPostgresUsageOperatorResponse, error) {
	return managedPostgresUsageOperatorView(accountID, summary, limits, capMode, managedpostgres.CapEnforcementOff, overage)
}

func ManagedPostgresUsageView(summary managedpostgres.UsageSummary, limits api.ManagedPostgresPlanLimits, capMode managedpostgres.CapEnforcementMode, overage bool) api.ManagedPostgresUsageResponse {
	return managedPostgresUsageView(summary, limits, capMode, managedpostgres.CapEnforcementOff, overage)
}

var ManagedPostgresUsageHoldView = managedPostgresUsageHoldView
var ManagedPostgresView = managedPostgresView
var ManagedWorkflowCanConsumeFailedDependencies = managedWorkflowCanConsumeFailedDependencies
var MapReconcileError = mapReconcileError
var MarshalAppRetryPolicy = marshalAppRetryPolicy
var MillicentsAsCurrency = millicentsAsCurrency
var MintDashboardSession = mintDashboardSession
var MustCreateAlertRule = mustCreateAlertRule
var MustSeedApp = mustSeedApp
var MustSeedAppFor = mustSeedAppFor
var MustSeedDeployment = mustSeedDeployment
var LockUploadSession = lockUploadSession

// UploadSessionLockTracked reports whether key still has an entry in the
// upload-session lock map.
func UploadSessionLockTracked(key string) bool {
	uploadSessionLocksMu.Lock()
	defer uploadSessionLocksMu.Unlock()
	_, ok := uploadSessionLocks[key]
	return ok
}

var MustSeedEdgeRuleApp = mustSeedEdgeRuleApp
var NearestRunningTelemetryRow = nearestRunningTelemetryRow
var NewAppSecretCredentialSink = newAppSecretCredentialSink

func NewPostgresCutoverVerifierFixture(identity *agekey.Identity, key []byte, probe func(context.Context, string, managedpostgres.CredentialAccess, int) error, client secretdpb.SecretdClient) managedpostgres.CutoverCredentialVerifier {
	return &appSecretCredentialSink{
		identities:   func() []*agekey.Identity { return []*agekey.Identity{identity} },
		hmacKey:      func() []byte { return key },
		probe:        probe,
		cutoverProbe: postgresRemoteVerifier(client),
	}
}

func CheckPostgresCutoverVerifierConfigurationForTest(ctx context.Context, getenv func(string) string) error {
	return configurePostgresCutoverVerifier(ctx, &appSecretCredentialSink{}, getenv)
}

var NewAuditor = newAuditor
var NewAuthedDashboardServer = newAuthedDashboardServer
var NewAuthedDashboardServerFull = newAuthedDashboardServerFull
var NewCloneCoordinatorFixture = newCloneCoordinatorFixture

// NewCloneSourceFixture builds a clone source with no configuration write
// fence; postgres binds a point-in-time-restorable managed database.
func NewCloneSourceFixture(t *testing.T, postgres bool) cloneCoordinatorFixture {
	return newCloneSourceFixture(t, cloneSourceData{postgres: postgres}, false)
}

// NewKeylessCloneSourceFixture builds a clone source whose first workload
// holds a keyless binding to a bucket (ADR-20261208152756 amendment 1).
func NewKeylessCloneSourceFixture(t *testing.T) cloneCoordinatorFixture {
	return newCloneSourceFixture(t, cloneSourceData{objects: true, keylessBinding: true}, true)
}

var NewForceHarness = newForceHarness
var NewGithubdClient = newGithubdClient
var NewGoogleIDTokenVerifier = newGoogleIDTokenVerifier
var NewInvocationCompletionWaiter = newInvocationCompletionWaiter
var NewIssueCreditEnv = newIssueCreditEnv
var NewMailerAdapter = newMailerAdapter
var NewObsEnv = newObsEnv
var NewObsPR3Env = newObsPR3Env
var NewPgBackupPushedSampler = newPgBackupPushedSampler
var NewPreviewJanitor = newPreviewJanitor
var NewProjectLifecycleFixture = newProjectLifecycleFixture

var CopyPromotedArtifactStamps = copyPromotedArtifactStamps
var NewRuntimeConfigManager = newRuntimeConfigManager

func (s *server) ConfigureHostingForTest(getenv func(string) string) error {
	return s.configureHosting(getenv)
}

// EnvExecOpener is the env exec opener (env_exec.go).
type EnvExecOpener = envvars.Opener

// SetEnvExecForTest installs an env exec opener.
func (s *server) SetEnvExecForTest(o EnvExecOpener) { s.envExec = o }

func (s *server) InboundWebhookURLForTest(token string) string { return s.inboundWebhookURL(token) }

// ProfilePlanForTest exposes the plan profiling judges app by (ADR-1155).
func (s *server) ProfilePlanForTest(ctx context.Context, fallback api.Plan, app state.App) api.Plan {
	return s.profilePlan(ctx, fallback, app)
}
func (s *server) IsWebDashboardOriginForTest(origin *url.URL) bool {
	return s.isWebDashboardOrigin(origin)
}

var PlatformDomainFromConfig = platformDomainFromConfig

var NewSafeReleaseLeaseMetrics = newSafeReleaseLeaseMetrics
var NewServer = newServer
var NewServerWithDeps = newServerWithDeps
var NewSourceRefTestServer = newSourceRefTestServer
var NewStatusMetrics = newStatusMetrics
var NewTestServerWithCapturingNotifier = newTestServerWithCapturingNotifier
var NormalizeBillingField = normalizeBillingField
var NormalizeCLIAuthURLBase = normalizeCLIAuthURLBase
var NormalizedEventsFrameForAccount = normalizedEventsFrameForAccount
var NullableAnalyticsInt = nullableAnalyticsInt
var OauthHTTPClient = oauthHTTPClient
var ObjectRegistry = objectRegistry
var ObserveSafeReleaseLease = observeSafeReleaseLease
var OpenAPIDocHarness = openAPIDocHarness
var OpenDevSourceArchive = openDevSourceArchive
var OwnedBucketCleanupSuite = ownedBucketCleanupSuite
var ParseAppDomainsPath = parseAppDomainsPath
var ParseAppErrorsPath = parseAppErrorsPath
var ParseAppInstancesPath = parseAppInstancesPath
var ParseAppJobsPath = parseAppJobsPath
var ParseAppLogDrainsPath = parseAppLogDrainsPath
var ParseAppLogsPath = parseAppLogsPath
var ParseAppMirrorsPath = parseAppMirrorsPath
var ParseAppPreAuthPath = parseAppPreAuthPath
var ParseAppStoragePath = parseAppStoragePath
var ParseAppTenantSurfacesPath = parseAppTenantSurfacesPath
var ParseAppWebhooksPath = parseAppWebhooksPath
var ParseAuditLogQuery = parseAuditLogQuery
var ParseDataUpstreamHistoryQuery = parseDataUpstreamHistoryQuery
var ParseDebugSinceFromString = parseDebugSinceFromString
var ParseDebugSinceStrict = parseDebugSinceStrict
var ParseDebugTelemetryFilters = parseDebugTelemetryFilters
var ParseDomainDoctorPath = parseDomainDoctorPath
var ParseEgressFlowFilter = parseEgressFlowFilter
var ParseImageDigest = parseImageDigest
var ParseIssueListFilter = parseIssueListFilter
var ParseRequestAnalyticsGroupBy = parseRequestAnalyticsGroupBy
var ParseRequestAnalyticsRouteFilter = parseRequestAnalyticsRouteFilter
var ParseRequestAnalyticsValueFilter = parseRequestAnalyticsValueFilter
var ParseRequestAnalyticsWindow = parseRequestAnalyticsWindow

// RequestAnalyticsCompleteness judges the window [from, until) read at asOf.
func RequestAnalyticsCompleteness(ctx context.Context, reader interface {
	RequestTelemetryCompleteness(context.Context, string, time.Time, time.Time) ([]string, error)
}, appID string, from, until, asOf time.Time) (*bool, []string) {
	return requestAnalyticsCompletenessFrom(ctx, reader, nil, appID, requestAnalyticsWindow{From: from, Until: until, AsOf: asOf})
}

// RequestAnalyticsSampledRead runs read as the analytics handler runs a
// sampled-detail read; bounded is whether the rollups answer the window.
func RequestAnalyticsSampledRead(ctx context.Context, bounded bool, read func(context.Context) (int, error)) (int, bool, error) {
	return requestAnalyticsSampledRead(ctx, &server{}, bounded, "test", read)
}

var RequestAnalyticsSampledMeasuresState = requestAnalyticsSampledMeasuresState

var ParseScanMultipart = parseScanMultipart
var ParseSuspectedDependency = parseSuspectedDependency
var ParseSweepOlderThan = parseSweepOlderThan
var ParseSweepReason = parseSweepReason
var PathStaysUnder = pathStaysUnder
var PlainReplayProblem = plainReplayProblem
var PlanCanApplyReasons = planCanApplyReasons
var PolicyPtrFromReq = policyPtrFromReq
var PostStripeEvent = postStripeEvent
var PrepareMirrorReplayInvocation = prepareMirrorReplayInvocation
var PreviewHostnameFor = previewHostnameFor
var PreviewSlugOK = previewSlugOK
var ProblemCode = problemCode
var ProductionQueueBindingHandler = productionQueueBindingHandler
var ProfileSourceProvenance = profileSourceProvenance
var ProjectAsyncRoutesPlanProblem = projectAsyncRoutesPlanProblem
var ProjectCronsWithPreserved = projectCronsWithPreserved
var ProjectDashboardGitHubActivity = projectDashboardGitHubActivity
var ProjectDashboardOperationEvent = projectDashboardOperationEvent
var ProjectEnvironmentPromotionDeploymentReason = projectEnvironmentPromotionDeploymentReason
var ProjectEnvironmentPromotionHash = projectEnvironmentPromotionHash
var ProjectEnvironmentSecretOwner = projectEnvironmentSecretOwner
var ProjectObsDrainStatus = projectObsDrainStatus
var ProjectObsNodeApps = projectObsNodeApps
var ProjectRequest = projectRequest
var ProjectWorkloadCrons = projectWorkloadCrons
var ProjectedAppCount = projectedAppCount
var PromotionFixture = promotionFixture
var BindingPromotionDeadline = bindingPromotionDeadline
var PromtailMetricsTarget = promtailMetricsTarget
var PtrInt64 = ptrInt64
var QualifyObjectAccounting = qualifyObjectAccounting
var QueueBindingConsumerLiveness = queueBindingConsumerLiveness
var QueueBindingTriggerID = queueBindingTriggerID
var ReadOAuthBody = readOAuthBody
var ReadyObjectStorageVerificationBinding = readyObjectStorageVerificationBinding
var ReadyVerificationBinding = readyVerificationBinding
var ReconcileProductionEnvironment = reconcileProductionEnvironment
var ReissueWithMFAFlag = reissueWithMFAFlag
var ReleaseAppRestartClaim = releaseAppRestartClaim
var RenderRevision = renderRevision
var Repeat = repeat
var ReplayIdempotent = replayIdempotent
var ResendReason = resendReason
var ReserveRecoveryBucket = reserveRecoveryBucket
var ResolveManagedPostgresDatabaseRecord = resolveManagedPostgresDatabaseRecord
var ResolveSourceOperations = resolveSourceOperations
var ArchiveHasSourceRoot = archiveHasSourceRoot
var ArchiveHasRootDockerfileAtRoot = archiveHasRootDockerfileAtRoot
var RestartProgressDashboardCookie = restartProgressDashboardCookie
var RestartProgressDashboardGET = restartProgressDashboardGET
var RollbackOn5xxBreached = rollbackOn5xxBreached
var RouteCustomerHealthOptions = routeCustomerHealthOptions
var RouteCustomerWindow = routeCustomerWindow
var RoutePolicyInventory = routePolicyInventory
var RoutePolicyServerPlan = routePolicyServerPlan
var RunWithDeps = runWithDeps
var RuntimeReleaseResponse = runtimeReleaseResponse
var RuntimeUpgradePreview = runtimeUpgradePreview
var SafeReleasesAlertMetric = safeReleasesAlertMetric
var SafeReleasesAuditKind = safeReleasesAuditKind
var SanContains = sanContains
var ScanExtractedTreeSecrets = scanExtractedTreeSecrets

func ScanSourceTarballSecrets(sourcePath string, limits api.Limits) *api.Problem {
	return (&server{log: slog.New(slog.DiscardHandler)}).scanSourceTarballSecrets(sourcePath, limits)
}

var ScopeGenericRootWorkload = scopeGenericRootWorkload
var ScrapeOpsMetrics = scrapeOpsMetrics
var SeedActivityPersonalOrg = seedActivityPersonalOrg
var SeedApp = seedApp
var SeedAppForAudit = seedAppForAudit
var SeedAppForTimeline = seedAppForTimeline
var SeedAppTaskDeployment = seedAppTaskDeployment
var SeedAuditLogRow = seedAuditLogRow
var SeedBindingCandidate = seedBindingCandidate
var SeedDeadLetterRow = seedDeadLetterRow
var SeedImport = seedImport
var SeedJob = seedJob
var SeedPGApp = seedPGApp
var SeedPreviewAppForTest = seedPreviewAppForTest
var SeedSharedOrgWithOwner = seedSharedOrgWithOwner
var SeedTenantSurface = seedTenantSurface
var SelectDebugReplayMirrorRule = selectDebugReplayMirrorRule
var SetS3Flag = setS3Flag
var SeedCanaryFixture = seedCanaryFixture
var Setup = setup
var ValidateAppNameBlocklist = validateAppNameBlocklist
var SetupAlerts = setupAlerts
var SetupChangePlan = setupChangePlan
var SetupMW = setupMW
var SetupPGHandler = setupPGHandler
var IssueHasBrowserEvidence = issueHasBrowserEvidence
var SetupWithMFA = setupWithMFA
var SetupWithScopes = setupWithScopes
var SourceDeltaLimits = sourceDeltaLimits
var SourceRefAsyncRouteTestFixture = sourceRefAsyncRouteTestFixture
var SourceRefManifestNeedsRollback = sourceRefManifestNeedsRollback
var SourceRefEventSubscriptionProblem = sourceRefEventSubscriptionProblem
var SpoolRoot = spoolRoot
var SseFanIn = sseFanIn
var StartSSEStream = startSSEStream
var StateManifestForUpdate = stateManifestForUpdate
var StateManifestFromAPI = stateManifestFromAPI
var StatePolicyToDTO = statePolicyToDTO
var StoreAsAuthenticator = storeAsAuthenticator
var StoreAsSessionLookup = storeAsSessionLookup
var StorePlanCache = storePlanCache
var StripeWebhookHarness = stripeWebhookHarness
var SummarizeDevSyncHistory = summarizeDevSyncHistory
var SummarizeRuntimePolicyComponent = summarizeRuntimePolicyComponent
var SummarizeRuntimePolicySchedulerStatus = summarizeRuntimePolicySchedulerStatus
var SummarizeRuntimePolicyStatus = summarizeRuntimePolicyStatus
var SummarizeTrafficRuntime = summarizeTrafficRuntime
var SuspectedDependency = suspectedDependency
var SuspectedDependencyFor = suspectedDependencyFor
var SweepExpiredCacheEntries = sweepExpiredCacheEntries
var SweepUploadSessions = sweepUploadSessions
var TcpListenerTLSStatusResponse = tcpListenerTLSStatusResponse
var TenantWorkflowScheduleResponse = tenantWorkflowScheduleResponse
var TestLogger = testLogger
var ToComputeNodeResponse = toComputeNodeResponse
var ToPlanDetectionWarnings = toPlanDetectionWarnings
var ToPlanWorkload = toPlanWorkload
var ToProjectPreviewAffected = toProjectPreviewAffected
var ToProjectPreviewAsyncRoutes = toProjectPreviewAsyncRoutes
var TriggerResponse = triggerResponse
var UnsealAlertRuleWebhookSecret = unsealAlertRuleWebhookSecret
var UsageAppData = usageAppData
var UsageDailyPoints = usageDailyPoints
var UsageDailyRowsForMonth = usageDailyRowsForMonth
var UuidFromPgtype = uuidFromPgtype
var V1AuthJSONRequest = v1AuthJSONRequest
var V1AuthTestHarness = v1AuthTestHarness

// V1AuthPGTestHarness is V1AuthTestHarness on a migrated Postgres store.
func V1AuthPGTestHarness(t *testing.T) (*server, *recordingMailer, state.Store) {
	t.Helper()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(context.Background(), pool); err != nil {
		t.Fatalf("MigrateUp: %v", err)
	}
	store := state.NewPgStore(pool)
	mailer := &recordingMailer{}
	srv := newServerWithDeps(store, slog.New(slog.NewTextHandler(io.Discard, nil)),
		"example.com", noopNotifier{}, "", mailer, nil, nil, nil, 0, "")
	return srv, mailer, store
}

var ValidDataUpstreamHistoryRegion = validDataUpstreamHistoryRegion
var ValidProjectBranch = validProjectBranch
var ValidProjectRepoFullName = validProjectRepoFullName
var ValidSlug = validSlug
var ValidateAndDeriveEnablePresetOpts = validateAndDeriveEnablePresetOpts
var ValidateAnnotationForm = validateAnnotationForm
var ValidateCapturedProjectEnvironmentDatabaseResources = validateCapturedProjectEnvironmentDatabaseResources
var ValidateCapturedProjectEnvironmentObjectResources = validateCapturedProjectEnvironmentObjectResources
var ValidateCloneCoordinatorInventory = validateCloneCoordinatorInventory
var FullProjectEnvironmentCloneAdmissionProblem = fullProjectEnvironmentCloneAdmissionProblem
var ValidateOverrides = validateOverrides
var ValidateProjectEnvironmentPromotionResume = validateProjectEnvironmentPromotionResume
var ValidateScannedSchedules = validateScannedSchedules
var ValidateUpdateApp = validateUpdateApp
var WakeTimelineWindow = wakeTimelineWindow
var WithBillingKeysForTest = withBillingKeysForTest
var WithDomainDoctorDisabled = withDomainDoctorDisabled
var WithDomainDoctorEnabled = withDomainDoctorEnabled
var WithSeams = withSeams
var WithTenantSurfacesEnabled = withTenantSurfacesEnabled
var WithTestHMACFiles = withTestHMACFiles
var WithTestIdentities = withTestIdentities
var WithTestMailTransport = withTestMailTransport
var WithTestRecipient = withTestRecipient
var WithTestSidecarRecipient = withTestSidecarRecipient
var WithTestStore = withTestStore
var WorkflowScheduleResponses = workflowScheduleResponses
var WriteDashboardBadRequest = writeDashboardBadRequest
var WriteDashboardUnauthorized = writeDashboardUnauthorized
var WriteDebugTelemetryCSV = writeDebugTelemetryCSV
var WriteDebugTelemetryNDJSON = writeDebugTelemetryNDJSON
var WriteJSON = writeJSON
var WriteListAuditLogResponse = writeListAuditLogResponse

// Members of accountMetricsSnapshot
func (r *accountMetricsSnapshot) ColdBootsErr() *error { return &r.coldBootsErr }
func (r *accountMetricsSnapshot) LatencyErr() *error   { return &r.latencyErr }
func (r *accountMetricsSnapshot) RequestsErr() *error  { return &r.requestsErr }

// Members of adminAllowlist
func (r *adminAllowlist) Emails() *map[string]struct{} { return &r.emails }

// Members of appSecretCredentialSink
func (r *appSecretCredentialSink) Identities() *func() []*agekey.Identity { return &r.identities }
func (r *appSecretCredentialSink) Probe() *func(context.Context, string, managedpostgres.CredentialAccess, int) error {
	return &r.probe
}
func (r *appSecretCredentialSink) CutoverProbe() *func(context.Context, managedpostgres.Cutover, managedpostgres.CutoverCredential, managedpostgres.Database) error {
	return &r.cutoverProbe
}

// Members of auditor
func (r *auditor) CloseSignal() *chan struct{}    { return &r.closeSignal }
func (r *auditor) FailedCh() *chan failedLoginRow { return &r.failedCh }
func (r *auditor) FailedOps() *auditFailedOps     { return &r.failedOps }
func (r *auditor) FlushBatch() *int               { return &r.flushBatch }
func (r *auditor) FlushEvery() *time.Duration     { return &r.flushEvery }
func (r *auditor) Ops() *auditOps                 { return &r.ops }

// Members of buildPlanCache
func (r *buildPlanCache) Entries() *map[string]*buildPlanCacheEntry { return &r.entries }
func (r *buildPlanCache) Mu() *sync.Mutex                           { return &r.mu }

// Members of buildPlanCacheEntry
func (r *buildPlanCacheEntry) Mtime() *time.Time { return &r.mtime }

// Members of cachedSource
func (r *cachedSource) ExpiresAt() *time.Time { return &r.expiresAt }

// Members of captureNotifier
func (r *captureNotifier) ByChannel(p0 string) []captured { return r.byChannel(p0) }

// Members of captured
func (r *captured) Payload() *string { return &r.payload }

// Members of capturedProjectEnvironmentDatabasePlan
func (r *capturedProjectEnvironmentDatabasePlan) Hash() *string                     { return &r.hash }
func (r *capturedProjectEnvironmentDatabasePlan) Name() *string                     { return &r.name }
func (r *capturedProjectEnvironmentDatabasePlan) Source() *managedpostgres.Database { return &r.source }

// Members of capturedProjectEnvironmentObjectPlan
func (r *capturedProjectEnvironmentObjectPlan) Source() *state.ProjectEnvironmentCloneObjectBucket {
	return &r.source
}

// Members of capturingNotifier
func (r *capturingNotifier) Emitted() *[]capturedNotification { return &r.emitted }
func (r *capturingNotifier) Mu() *sync.Mutex                  { return &r.mu }

// Members of cloneCaptureBarrierObservation
func (r *cloneCaptureBarrierObservation) ConfigurationFence() *state.ProjectEnvironmentCloneConfigurationFence {
	return &r.configurationFence
}
func (r *cloneCaptureBarrierObservation) InstrumentedWritersDrained() *bool {
	return &r.instrumentedWritersDrained
}

// Members of cloneCheckpointClosureProvider
func (r *cloneCheckpointClosureProvider) Closes() *int   { return &r.closes }
func (r *cloneCheckpointClosureProvider) Drained() *bool { return &r.drained }
func (r *cloneCheckpointClosureProvider) OnDiscover() *func(context.Context) error {
	return &r.onDiscover
}
func (r *cloneCheckpointClosureProvider) Roles() *int { return &r.roles }

// Members of cloneCoordinatorFailureStore
func (r *cloneCoordinatorFailureStore) LoseCaptureAck() *bool { return &r.loseCaptureAck }

// Members of cloneCoordinatorFixture
func (r *cloneCoordinatorFixture) Account() *state.Account                    { return &r.account }
func (r *cloneCoordinatorFixture) Apps() *[]state.App                         { return &r.apps }
func (r *cloneCoordinatorFixture) Lease() *state.ProjectEnvironmentCloneLease { return &r.lease }
func (r *cloneCoordinatorFixture) Pool() **pgxpool.Pool                       { return &r.pool }
func (r *cloneCoordinatorFixture) Postgres() **managedpostgres.Service        { return &r.postgres }
func (r *cloneCoordinatorFixture) Database() **cloneDatabaseDeadlineProvider  { return &r.database }
func (r *cloneCoordinatorFixture) Project() *state.Project                    { return &r.project }
func (r *cloneCoordinatorFixture) Srv() **server                              { return &r.srv }
func (r *cloneCoordinatorFixture) Store() **statetest.Pg                      { return &r.store }
func (r *cloneCoordinatorFixture) Faults() *cloneCoordinatorFailureStore      { return r.faults }
func (r cloneCoordinatorFixture) Targets(p0 *testing.T) []state.ProjectEnvironmentCloneWorkload {
	return r.targets(p0)
}

// Members of debugTelemetryCursor
func (r debugTelemetryCursor) Filters() debugTelemetryCursorFilters { return r.filters() }

// Members of debugTelemetryFilters
func (r debugTelemetryFilters) Cursor() debugTelemetryCursorFilters      { return r.cursor() }
func (r debugTelemetryFilters) Same(p0 debugTelemetryCursorFilters) bool { return r.same(p0) }
func (r debugTelemetryFilters) SqlColdBootFilter() int32                 { return r.sqlColdBootFilter() }
func (r debugTelemetryFilters) SqlConsumerAnonymous() bool               { return r.sqlConsumerAnonymous() }
func (r debugTelemetryFilters) SqlConsumerID() string                    { return r.sqlConsumerID() }

// Members of devPatchPlan
func (r *devPatchPlan) Preview() **api.DevPatchPreview { return &r.preview }

// Members of fakeObjectProvider
func (r *fakeObjectProvider) Accessed() *[]string           { return &r.accessed }
func (r *fakeObjectProvider) MultipartAborted() *[]string   { return &r.multipartAborted }
func (r *fakeObjectProvider) MultipartCompleted() *[]string { return &r.multipartCompleted }
func (r *fakeObjectProvider) MultipartConditions() *[]api.ObjectWriteConditions {
	return &r.multipartConditions
}
func (r *fakeObjectProvider) MultipartErr() *error { return &r.multipartErr }
func (r *fakeObjectProvider) MultipartParts() *objectstorage.MultipartPartsPage {
	return &r.multipartParts
}
func (r *fakeObjectProvider) Objects() *map[string][]byte { return &r.objects }

// Members of googleJWKSVerifier
func (r *googleJWKSVerifier) JwksURL() *string { return &r.jwksURL }

// StartMarketJob queues an agent's paid marketplace call.
func (r *server) StartMarketJob(ctx context.Context, job market.Job) (string, error) {
	return r.startMarketJob(ctx, job)
}

// MarketBuyer is who an app's hosted agents call services for.
func (r *server) MarketBuyer(ctx context.Context, acct state.Account, appID string) (market.Buyer, error) {
	return r.marketBuyer(ctx, acct, appID)
}

// Members of invocationCompletionWaiter
func (r *invocationCompletionWaiter) Mu() *sync.Mutex { return &r.mu }
func (r *invocationCompletionWaiter) Waiters() *map[string]map[*completionWait]struct{} {
	return &r.waiters
}
func (r *invocationCompletionWaiter) CompleteFromPayload(p0 string) { r.completeFromPayload(p0) }
func (r *invocationCompletionWaiter) WakeAll()                      { r.wakeAll() }
func (r *invocationCompletionWaiter) RecentCount() int              { return len(r.recent) }
func (r *invocationCompletionWaiter) AppWaiterCount(appID string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.appWaiters[appID])
}

const InvocationCompletionRecentCap = invocationCompletionRecentCap

var NextExecutionEventsPoll = nextExecutionEventsPoll

// StatusJSONHandler serves GET /status/slo.json from a server over store
// whose status cache reads prometheusURL.
func StatusJSONHandler(store state.Store, prometheusURL string) http.HandlerFunc {
	return newServer(store, slog.Default(), "gregale.dev", nil).WithStatusCache(prometheusURL, "").statusJSONHandler
}

func NewAPIRequestBudgetAt(now func() time.Time) *apiRequestBudget {
	b := newAPIRequestBudget()
	b.now = now
	return b
}

func (b *apiRequestBudget) Take(accountID string, capacity int) (time.Duration, bool) {
	return b.take(accountID, capacity)
}

type QueueReceiveSlots = queueReceiveSlots

func (q *queueReceiveSlots) Acquire(accountID string) (func(), int, int, bool) {
	return q.acquire(accountID)
}

// Members of mfaTestEnv
func (r *mfaTestEnv) Acct() *state.Account    { return &r.acct }
func (r *mfaTestEnv) Cookie() **http.Cookie   { return &r.cookie }
func (r *mfaTestEnv) H() *http.Handler        { return &r.h }
func (r *mfaTestEnv) Srv() **server           { return &r.srv }
func (r *mfaTestEnv) Store() **state.MemStore { return &r.store }
func (r mfaTestEnv) GenerateEnrolledAccount(p0 *testing.T) ([]string, string, *http.Cookie) {
	return r.generateEnrolledAccount(p0)
}
func (r mfaTestEnv) MfaIssueWithPending(p0 *testing.T, p1 bool) *http.Cookie {
	return r.mfaIssueWithPending(p0, p1)
}

// Members of pgBackupPushedSampler
func (r *pgBackupPushedSampler) Run(p0 context.Context) { r.run(p0) }
func (r *pgBackupPushedSampler) Tick()                  { r.tick() }

// Members of pgHandlerEnv
func (r pgHandlerEnv) EnableBackupRefreshForTest(t *testing.T, exports *postgresexport.Service, schedules *postgresexport.BackupSchedules, verifications *postgresexport.BackupVerifications) {
	t.Helper()
	if _, err := r.store.UpsertRuntimeConfig(t.Context(), state.RuntimeConfigUpdate{Key: runtimeConfigS3, Scope: state.RuntimeConfigScopeGlobal, DesiredValue: boolJSON(true), ApplyMode: state.RuntimeConfigApplyHot, Reason: "storage test"}); err != nil {
		t.Fatal(err)
	}
	if err := r.s.runtimeConfig.reconcile(t.Context(), r.store); err != nil {
		t.Fatal(err)
	}
	r.s.postgresExports = exports
	r.s.postgresBackupSchedules = schedules
	r.s.postgresBackupVerifications = verifications
}

func (r pgHandlerEnv) RunBackupBatchWorker(ctx context.Context) {
	r.s.runEnvironmentBackupBatches(ctx, r.s.log)
}

func (r *pgHandlerEnv) Acct() *state.Account                           { return &r.acct }
func (r *pgHandlerEnv) H() *http.Handler                               { return &r.h }
func (r *pgHandlerEnv) Key() *string                                   { return &r.key }
func (r *pgHandlerEnv) Pool() **pgxpool.Pool                           { return &r.pool }
func (r *pgHandlerEnv) S() **server                                    { return &r.s }
func (r *pgHandlerEnv) Store() *state.Store                            { return &r.store }
func (r pgHandlerEnv) AddAdminSession(p0 *testing.T, p1 *http.Request) { r.addAdminSession(p0, p1) }
func (r pgHandlerEnv) Do(p0 *testing.T, p1 string, p2 string, p3 any, p4 map[string]string) *httptest.ResponseRecorder {
	return r.do(p0, p1, p2, p3, p4)
}

// Members of previewJanitor
func (r *previewJanitor) SweepOnce(p0 context.Context) error            { return r.sweepOnce(p0) }
func (r *previewJanitor) WithClock(p0 func() time.Time) *previewJanitor { return r.withClock(p0) }
func (r *previewJanitor) WithResourceCleanup(p0 func(context.Context, state.App) error) *previewJanitor {
	return r.withResourceCleanup(p0)
}

// Members of recordingMailer
func (r *recordingMailer) Snapshot() []Message { return r.snapshot() }

// Members of runDeps
func (r *runDeps) CaptureDialTLS() *func(name string, cfg *tls.Config)              { return &r.captureDialTLS }
func (r *runDeps) Config() **Config                                                 { return &r.config }
func (r *runDeps) Listen() *func(network string, addr string) (net.Listener, error) { return &r.listen }
func (r *runDeps) PreLoadedConfig() **Config                                        { return &r.preLoadedConfig }
func (r *runDeps) PreLoadedNodeVerifier() *wire.NodeVerifier                        { return &r.preLoadedNodeVerifier }

// Members of runtimeConfigManager
func (r *runtimeConfigManager) Mu() *sync.RWMutex                         { return &r.mu }
func (r *runtimeConfigManager) Versions() *map[string]int64               { return &r.versions }
func (r *runtimeConfigManager) Apply(p0 string, p1 json.RawMessage) error { return r.apply(p0, p1) }
func (r *runtimeConfigManager) AppNameBlocklist() []string                { return r.appNameBlocklist() }
func (r *runtimeConfigManager) ApplyVersion(p0 string, p1 json.RawMessage, p2 int64) (bool, error) {
	return r.applyVersion(p0, p1, p2)
}
func (r *runtimeConfigManager) Reconcile(p0 context.Context, p1 state.Store) error {
	return r.reconcile(p0, p1)
}

// Members of runtimeConfigRestartNotifier
func (r *runtimeConfigRestartNotifier) Channel() *string { return &r.channel }
func (r *runtimeConfigRestartNotifier) Payload() *string { return &r.payload }

// Members of safeReleaseLeaseMetrics
func (r *safeReleaseLeaseMetrics) CheckSuccess() *prometheus.Gauge { return &r.checkSuccess }
func (r *safeReleaseLeaseMetrics) LastCheck() *prometheus.Gauge    { return &r.lastCheck }
func (r *safeReleaseLeaseMetrics) Ready() *prometheus.Gauge        { return &r.ready }
func (r *safeReleaseLeaseMetrics) SecondsLeft() *prometheus.Gauge  { return &r.secondsLeft }

// Members of server
func (r *server) AdminAllowlist() **adminAllowlist                   { return &r.adminAllowlist }
func (r *server) AppEvents() *appevents.Service                      { return &r.appEvents }
func (r *server) Audit() **auditor                                   { return &r.audit }
func (r *server) DevBridgeEnabled() *bool                            { return &r.devBridgeEnabled }
func (r *server) DevBridgeURL() *string                              { return &r.devBridgeURL }
func (r *server) Domain() *string                                    { return &r.domain }
func (r *server) Durable() *durable.Service                          { return &r.durable }
func (r *server) EdgeRules() *edgerules.Service                      { return &r.edgeRules }
func (r *server) FlagsWorkloadVerifier() **workloadidentity.Verifier { return &r.flagsWorkloadVerifier }
func (r *server) WorkloadVerifier() **workloadidentity.Verifier      { return &r.workloadVerifier }
func (r *server) Log() **slog.Logger                                 { return &r.log }
func (r *server) MailBounce() *mailBounceHandler                     { return &r.mailBounce }
func (r *server) Mailer() *Mailer                                    { return &r.mailer }
func (r *server) ManagedPostgres() **managedpostgres.Service         { return &r.managedPostgres }
func (r *server) PostgresUpgrades() *managedpg.Rollout               { return &r.postgresUpgrades }
func (r *server) PostgresStorage() *managedpg.Rollout                { return &r.postgresStorage }
func (r *server) LogArchive() *logerasure.Objects                    { return &r.logArchive }
func (r *server) BeforeAccountDelete(ctx context.Context, acct state.Account) error {
	return r.beforeAccountDelete(ctx, acct)
}
func (r *server) ManagedPostgresBindings() **managedpostgres.BindingService {
	return &r.managedPostgresBindings
}
func (r *server) ManagedPostgresCutovers() **managedpostgres.CutoverService {
	return &r.managedPostgresCutovers
}
func (r *server) DrainRouteProbes(ctx context.Context) error {
	return r.drainRouteProbes(ctx)
}
func (r *server) Notif() *Notifier                              { return &r.notif }
func (r *server) Object() *object.Service                       { return &r.object }
func (r *server) ObjectStorage() **objectstorage.Registry       { return &r.objectStorage }
func (r *server) Operation() *operation.Service                 { return &r.operation }
func (r *server) Ops() **wire.OpsMetrics                        { return &r.ops }
func (r *server) OutboundProbeGatewayURL() *string              { return &r.outboundProbeGatewayURL }
func (r *server) ProfileBackend() *profiling.Backend            { return &r.profileBackend }
func (r *server) ProfileQuerySlots() *chan struct{}             { return &r.profileQuerySlots }
func (r *server) PromqlClient() **promql.Client                 { return &r.promqlClient }
func (r *server) Realtime() *managedrealtime.Service            { return &r.realtime }
func (r *server) ResendWebhookSecret() *string                  { return &r.resendWebhookSecret }
func (r *server) RuntimeConfig() **runtimeConfigManager         { return &r.runtimeConfig }
func (r *server) CloneDataPointSettle() *time.Duration          { return &r.cloneDataPointSettle }
func (r *server) Sessions() **session.Manager                   { return &r.sessions }
func (r *server) StatementInvoices() *statementinvoices.Service { return &r.statementInvoices }
func (r *server) BillingRuns() *billingruns.Service             { return &r.billingRuns }
func (r *server) BillingSync() *billingsync.Service             { return &r.billingSync }
func (r *server) ConsumerBilling() *consumerbilling.Service     { return &r.consumerBilling }
func (r *server) ConsumerCredits() *consumercredits.Service     { return &r.consumerCredits }
func (r *server) ConsumerControls() *consumercontrols.Service   { return &r.consumerControls }
func (r *server) ConsumerSignup() *consumersignup.Service       { return &r.consumerSignup }
func (r *server) TenantPlans() *tenantplans.Service             { return &r.tenantPlans }
func (r *server) Store() *state.Store                           { return &r.store }
func (r *server) StripeWebhookSecret() *string                  { return &r.stripeWebhookSecret }
func (r *server) WorkflowRuntimeEnabled() *bool                 { return &r.workflowRuntimeEnabled }
func (r *server) AbandonProjectEnvironmentCloneConfigurationFence(p0 context.Context, p1 state.ProjectEnvironmentCloneLease) (state.ProjectEnvironmentCloneLease, error) {
	return r.abandonProjectEnvironmentCloneConfigurationFence(p0, p1)
}
func (r *server) AdvanceCanaryByWorker(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.advanceCanaryByWorker(p0, p1, p2)
}
func (r *server) AlertRollbackSweep(p0 context.Context) error           { return r.alertRollbackSweep(p0) }
func (r *server) AppResponse(p0 state.App, p1 api.Plan) api.AppResponse { return r.appResponse(p0, p1) }
func (r *server) AppResponseWithContext(p0 context.Context, p1 state.App, p2 api.Plan) api.AppResponse {
	return r.appResponseWithContext(p0, p1, p2)
}
func (r *server) AppTCPListenerTLSStatus(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.appTCPListenerTLSStatus(p0, p1, p2)
}
func (r *server) ApplyDeploymentEnvironment(p0 context.Context, p1 state.Account, p2 state.App, p3 *api.CreateDeploymentRequest) *api.Problem {
	return r.applyDeploymentEnvironment(p0, p1, p2, p3)
}
func (r *server) ApplyRouteMonitorRollback(p0 context.Context, p1 state.RouteMonitorTarget) {
	r.applyRouteMonitorRollback(p0, p1)
}
func (r *server) ApplySourceRefManifest(p0 context.Context, p1 state.Account, p2 state.App, p3 *gregalemanifest.Manifest, p4 string, p5 bool) (sourceRefManifestStaged, *api.Problem) {
	return r.applySourceRefManifest(p0, p1, p2, p3, p4, p5)
}
func (r *server) AssessProfileDeploymentCheck(p0 context.Context, p1 state.ProfileDeploymentCheckWork) (api.ProfileRegressionAssessment, bool) {
	return r.assessProfileDeploymentCheck(p0, p1)
}
func (r *server) AuditStoredWorkflowMutation(p0 *http.Request, p1 state.Account, p2 string, p3 string, p4 state.StoredWorkflowMutation, p5 state.StoredWorkflow) {
	r.auditStoredWorkflowMutation(p0, p1, p2, p3, p4, p5)
}
func (r *server) AutoAdvanceFeatureFlagRollout(p0 context.Context, p1 state.FeatureFlagAutoRolloutCandidate, p2 time.Time) error {
	return r.autoAdvanceFeatureFlagRollout(p0, p1, p2)
}
func (r *server) BillingPortalURLForProvider(p0 context.Context, p1 state.Account) string {
	return r.billingPortalURLForProvider(p0, p1)
}
func (r *server) BuildProjectEnvironmentPromotionPlan(p0 context.Context, p1 state.Account, p2 string, p3 string, p4 string, p5 bool) (projectEnvironmentPromotionPlan, *api.Problem) {
	return r.buildProjectEnvironmentPromotionPlan(p0, p1, p2, p3, p4, p5)
}
func (r *server) BuildProjectEnvironmentPromotionResumePlan(p0 context.Context, p1 state.Account, p2 state.ProjectEnvironmentPromotion, p3 []state.ProjectEnvironmentPromotionWorkload) (projectEnvironmentPromotionPlan, *api.Problem) {
	return r.buildProjectEnvironmentPromotionResumePlan(p0, p1, p2, p3)
}
func (r *server) BuilderdMetricsDiscovery(p0 http.ResponseWriter, p1 *http.Request) {
	r.builderdMetricsDiscovery(p0, p1)
}
func (r *server) CancelPendingWork(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.cancelPendingWork(p0, p1, p2)
}
func (r *server) CaptureProjectEnvironmentValues(p0 context.Context, p1 state.Account, p2 state.Project, p3 string) ([]state.App, state.ProjectEnvironmentCloneValuesSnapshot, error) {
	return r.captureProjectEnvironmentValues(p0, p1, p2, p3)
}
func (r *server) CheckedRollbackSweep(p0 context.Context) error { return r.checkedRollbackSweep(p0) }
func (r *server) RollbackOutcomeSweep(p0 context.Context, p1 time.Time) error {
	return r.plainRollbacks().Sweep(p0, p1)
}
func (r *server) ConfigureAIGateway(p0 Config, p1 func(string) string) error {
	return r.configureAIGateway(p0, p1)
}
func (r *server) ConfigureDurableEntities(p0 context.Context, p1 func(string) string) error {
	return r.configureDurableEntities(p0, p1)
}
func (r *server) ConfigureOperations(p0 Config, p1 func(string) string) error {
	return r.configureOperations(p0, p1)
}

const RuntimeConfigOperationsGeneralAdmission = runtimeConfigOperationsGeneralAdmission
const RuntimeConfigOperationsGeneralAdmissionKinds = runtimeConfigOperationsGeneralAdmissionKinds

// SetRuntimeValueForTest stores a hot setting's JSON value and applies it, as
// the runtime-config watcher would.
func (r *server) SetRuntimeValueForTest(t *testing.T, key string, value json.RawMessage) {
	t.Helper()
	if _, err := r.store.UpsertRuntimeConfig(t.Context(), state.RuntimeConfigUpdate{Key: key, Scope: state.RuntimeConfigScopeGlobal, DesiredValue: value, ApplyMode: state.RuntimeConfigApplyHot, Reason: "test"}); err != nil {
		t.Fatal(err)
	}
	if err := r.runtimeConfig.reconcile(t.Context(), r.store); err != nil {
		t.Fatal(err)
	}
}
func (r *server) ConfigureQueueWorkload(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.configureQueueWorkload(p0, p1, p2)
}
func (r *server) CreateFinancialBudget(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.createFinancialBudget(p0, p1, p2)
}
func (r *server) CreateFullProjectEnvironmentClone(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.createFullProjectEnvironmentClone(p0, p1, p2)
}
func (r *server) ResumeEnvironmentAutomation(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.resumeEnvironmentAutomation(p0, p1, p2)
}
func (r *server) CreateImageRun(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.createImageRun(p0, p1, p2)
}
func (r *server) GetProjectEnvironment(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.getProjectEnvironment(p0, p1, p2)
}
func (r *server) UpdateProjectEnvironment(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.updateProjectEnvironment(p0, p1, p2)
}
func (r *server) CreateProjectEnvironment(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.createProjectEnvironment(p0, p1, p2)
}
func (r *server) CreateProjectEnvironmentQualification(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.createProjectEnvironmentQualification(p0, p1, p2)
}
func (r *server) CreateQueueBinding(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.createQueueBinding(p0, p1, p2)
}
func (r *server) DashboardCheckProfileRegression(p0 http.ResponseWriter, p1 *http.Request) {
	r.dashboardCheckProfileRegression(p0, p1)
}
func (r *server) DashboardSaveProfileDeploymentPolicy(p0 http.ResponseWriter, p1 *http.Request) {
	r.dashboardSaveProfileDeploymentPolicy(p0, p1)
}
func (r *server) DashboardSaveProfileInvestigation(p0 http.ResponseWriter, p1 *http.Request) {
	r.dashboardSaveProfileInvestigation(p0, p1)
}
func (r *server) DeleteProjectEnvironment(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.deleteProjectEnvironment(p0, p1, p2)
}
func (r *server) DeleteProjectForTest(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.deleteProject(p0, p1, p2)
}
func (r *server) DeleteQueueBinding(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.deleteQueueBinding(p0, p1, p2)
}
func (r *server) DeleteWorkPolicy(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.deleteWorkPolicy(p0, p1, p2)
}
func (r *server) DeploymentResponse(p0 context.Context, p1 state.Deployment, p2 state.App) api.DeploymentResponse {
	return r.deploymentResponse(p0, p1, p2)
}
func (r *server) DeploymentResponseWithBuild(p0 context.Context, p1 state.Deployment, p2 state.App) api.DeploymentResponse {
	return r.deploymentResponseWithBuild(p0, p1, p2)
}
func (r *server) DiffProjectEnvironment(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.diffProjectEnvironment(p0, p1, p2)
}
func (r *server) DrainAutomaticRouteChecks(p0 context.Context) (int, error) {
	return r.drainAutomaticRouteChecks(p0)
}
func (r *server) DrainRouteMonitors(p0 context.Context) (int, error) { return r.drainRouteMonitors(p0) }
func (r *server) DriveManagedExecutionWorkflow(p0 context.Context, p1 state.ExecutionWorkflowJobClaim) error {
	return r.driveManagedExecutionWorkflow(p0, p1)
}
func (r *server) EnqueueRetry(p0 context.Context, p1 state.App, p2 state.Deployment, p3 state.StageName) (state.Deployment, error) {
	return r.enqueueRetry(p0, p1, p2, p3)
}
func (r *server) EnsureProjectEnvironmentObjectStorageCloneBucket(p0 context.Context, p1 state.Account, p2 string, p3 projectEnvironmentBindingClone, p4 *[]func(context.Context) error) (state.ObjectBucket, error) {
	return r.ensureProjectEnvironmentObjectStorageCloneBucket(p0, p1, p2, p3, p4)
}
func (r *server) FetchAccountSLO(p0 context.Context, p1 state.Account, p2 string) (api.AccountSLOResponse, string) {
	return r.fetchAccountSLO(p0, p1, p2)
}
func (r *server) FetchAppSLO(p0 context.Context, p1 state.App, p2 state.Account, p3 string) (api.AppSLOResponse, string) {
	return r.fetchAppSLO(p0, p1, p2, p3)
}
func (r *server) GetActiveProjectReleaseSet(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.getActiveProjectReleaseSet(p0, p1, p2)
}
func (r *server) GetApp(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.getApp(p0, p1, p2)
}
func (r *server) GetDevBridgeActivity(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.getDevBridgeActivity(p0, p1, p2)
}
func (r *server) GetManagedPostgresDatabase(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.getManagedPostgresDatabase(p0, p1, p2)
}
func (r *server) GetProject(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.getProject(p0, p1, p2)
}

var ProjectServiceCalls = projectServiceCalls

func (r *server) RenderProjectDetail(w http.ResponseWriter, req *http.Request, acct state.Account, slug string) {
	r.renderProjectDetail(w, req, r.log, acct, slug)
}
func (r *server) GetProjectEnvironmentApprovalStatus(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.getProjectEnvironmentApprovalStatus(p0, p1, p2)
}
func (r *server) GetProjectEnvironmentCloneOperation(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.getProjectEnvironmentCloneOperation(p0, p1, p2)
}
func (r *server) GetProjectEnvironmentPromotionStatus(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.getProjectEnvironmentPromotionStatus(p0, p1, p2)
}
func (r *server) GetProjectEnvironmentQueueBindings(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.getProjectEnvironmentQueueBindings(p0, p1, p2)
}
func (r *server) GetProjectEnvironmentReleases(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.getProjectEnvironmentReleases(p0, p1, p2)
}
func (r *server) GetProjectEnvironmentState(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.getProjectEnvironmentState(p0, p1, p2)
}
func (r *server) GetProjectReleaseSet(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.getProjectReleaseSet(p0, p1, p2)
}
func (r *server) GetQueueBinding(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.getQueueBinding(p0, p1, p2)
}
func (r *server) GetQueueBindingStatus(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.getQueueBindingStatus(p0, p1, p2)
}
func (r *server) HandleBillingEventWithOptions(p0 context.Context, p1 billing.Event, p2 state.Account, p3 bool) error {
	return r.handleBillingEventWithOptions(p0, p1, p2, p3)
}

// SetPrivateExecutorForTest supplies fixture keys and a catalog dialer before
// the production route table binds its handlers.
func (r *server) SetPrivateExecutorForTest(executor *toolregistry.PrivateExecutor) {
	r.privateToolsOnce.Do(func() { r.privateTools = executor })
}

func (r *server) Handler() http.Handler { return r.handler() }

func (r *server) ConfigureMailOutbox(ctx context.Context, pool *pgxpool.Pool, getenv func(string) string) error {
	return r.configureMailOutbox(ctx, pool, getenv)
}

func (r *server) SendDeployFailedEmail(ctx context.Context, id string) error {
	return sendDeployFailedEmail(ctx, r, deploymentFailedEmailPayload{DeploymentID: id})
}

func (r *server) CaptureDeploymentFailureMail(ctx context.Context) error {
	return r.deletionMailOutbox.CaptureDeploymentFailures(ctx)
}

func (r *server) GitOpsDashboardRequestForTest(request *http.Request) (any, string, error) {
	body, _, method, err := r.environmentGitOpsDashboardRequest(request)
	return body, method, err
}
func (r *server) GitOpsPreviewArchiveForTest(t *testing.T, definition, resolvedSHA string) {
	r.githubd = &environmentGitOpsClient{repositories: []Repo{{ID: 123, FullName: "example/shop"}},
		archive: environmentGitOpsArchiveDefinition(t, definition), resolvedSHA: resolvedSHA}
}
func (r *server) SetAIRolloutsForTest(store outboundai.RolloutStore) { r.outboundAI.Rollouts = store }
func (r *server) Idempotent(p0 accountHandler) accountHandler        { return r.idempotent(p0) }
func (r *server) IdempotentDeploy(p0 accountHandler) accountHandler  { return r.idempotentDeploy(p0) }
func (r *server) IdempotentIntent(p0 accountHandler) accountHandler  { return r.idempotentIntent(p0) }
func (r *server) ImagedMetricsDiscovery(p0 http.ResponseWriter, p1 *http.Request) {
	r.imagedMetricsDiscovery(p0, p1)
}
func (r *server) InvalidateAppSnapshots(p0 context.Context, p1 string) (int, error) {
	return r.invalidateAppSnapshots(p0, p1)
}
func (r *server) IssueProjectEnvironmentPromotionApproval(p0 context.Context, p1 state.Account, p2 string, p3 string, p4 string) (string, state.ProjectEnvironmentApproval, *api.Problem) {
	return r.issueProjectEnvironmentPromotionApproval(p0, p1, p2, p3, p4)
}
func (r *server) ListEgressFlows(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.listEgressFlows(p0, p1, p2)
}
func (r *server) ListJobs(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.listJobs(p0, p1, p2)
}
func (r *server) ListManagedPostgresDatabases(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.listManagedPostgresDatabases(p0, p1, p2)
}
func (r *server) ListProjectEnvironmentPromotions(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.listProjectEnvironmentPromotions(p0, p1, p2)
}
func (r *server) ListProjectReleaseSets(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.listProjectReleaseSets(p0, p1, p2)
}
func (r *server) ListQueueBindings(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.listQueueBindings(p0, p1, p2)
}
func (r *server) ListWorkPolicies(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.listWorkPolicies(p0, p1, p2)
}
func (r *server) LoadAndGateAlertPreset(p0 context.Context, p1 state.Account, p2 string) (state.AlertPreset, *api.Problem) {
	return r.loadAndGateAlertPreset(p0, p1, p2)
}
func (r *server) LoadAndResolveProjectManifest(p0 context.Context, p1 state.Account, p2 string, p3 []string, p4 string) (resolvedProjectManifest, *api.Problem) {
	return r.loadAndResolveProjectManifest(p0, p1, p2, p3, p4)
}
func (r *server) LoadJobManagedObject(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account, p3 string) (state.ObjectBucket, objectstorage.Provider, string, bool) {
	return r.loadJobManagedObject(p0, p1, p2, p3)
}
func (r *server) LoadProjectEnvironmentState(p0 context.Context, p1 state.Account, p2 string, p3 string) (api.ProjectEnvironmentStateResponse, *api.Problem) {
	return r.loadProjectEnvironmentState(p0, p1, p2, p3)
}
func (r *server) MetricsDiscoveryHandler() http.Handler { return r.metricsDiscoveryHandler() }
func (r *server) MountInternalSafeDeploy(p0 *http.ServeMux, p1 string, p2 string, p3 string) error {
	return r.mountInternalSafeDeploy(p0, p1, p2, p3)
}
func (r *server) NodeMetricsDiscovery(p0 http.ResponseWriter, p1 *http.Request) {
	r.nodeMetricsDiscovery(p0, p1)
}
func (r *server) PlanDevPatch(p0 context.Context, p1 state.App, p2 string, p3 string, p4 api.Limits) devPatchPlan {
	return r.planDevPatch(p0, p1, p2, p3, p4)
}
func (r *server) PlanProjectEnvironmentBindingClones(p0 context.Context, p1 state.Account, p2 []state.App, p3 map[string]string, p4 bool) ([]projectEnvironmentBindingClone, error) {
	return r.planProjectEnvironmentBindingClones(p0, p1, p2, p3, p4)
}
func (r *server) PrepareProjectEnvironmentCloneStableCaptureBarriers(p0 context.Context, p1 state.ProjectEnvironmentCloneLease) (state.ProjectEnvironmentCloneLease, cloneCaptureBarrierObservation, error) {
	return r.prepareProjectEnvironmentCloneStableCaptureBarriers(p0, p1)
}
func (r *server) PreviewProjectEnvironmentPromotion(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.previewProjectEnvironmentPromotion(p0, p1, p2)
}
func (r *server) ProcessNextProjectEnvironmentClone(p0 context.Context, p1 projectEnvironmentCloneCoordinatorStore) error {
	return r.processNextProjectEnvironmentClone(p0, p1)
}
func (r *server) ProcessProjectEnvironmentCloneLease(p0 context.Context, p1 projectEnvironmentCloneCoordinatorStore, p2 state.ProjectEnvironmentCloneLease) (state.ProjectEnvironmentCloneLease, error) {
	return r.processProjectEnvironmentCloneLease(p0, p1, p2)
}
func (r *server) ProfileInvestigationResponse(p0 context.Context, p1 state.Account, p2 state.App, p3 api.ProfileInvestigation) api.ProfileInvestigationResponse {
	return r.profileInvestigationResponse(p0, p1, p2, p3)
}
func (r *server) PromoteProjectEnvironment(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.promoteProjectEnvironment(p0, p1, p2)
}
func (r *server) PublishProjectReleaseSet(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.publishProjectReleaseSet(p0, p1, p2)
}
func (r *server) PurgeAppCache(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.purgeAppCache(p0, p1, p2)
}
func (r *server) RealtimedMetricsDiscovery(p0 http.ResponseWriter, p1 *http.Request) {
	r.realtimedMetricsDiscovery(p0, p1)
}
func (r *server) RecordDevPatchSource(p0 context.Context, p1 state.App, p2 string, p3 string, p4 string, p5 devPatchPlan) bool {
	return r.recordDevPatchSource(p0, p1, p2, p3, p4, p5)
}
func (r *server) SettleDeferredDevBuild(p0 context.Context, p1 state.App, p2 string, p3 time.Time, p4 bool, p5 *api.DevPatchPreview) {
	r.settleDeferredDevBuild(p0, p1, p2, p3, p4, p5)
}
func (r *server) CancelSupersededDevBuilds(p0 context.Context, p1 state.Account, p2 state.App, p3 string) {
	r.cancelSupersededDevBuilds(p0, p1, p2, p3)
}
func (r *server) StartDeferredDevBuilds(p0 context.Context, p1 state.App) {
	r.startDeferredDevBuilds(p0, p1)
}
func (r *server) RedirectToGitHubAuthorization(p0 http.ResponseWriter, p1 *http.Request, p2 int64) bool {
	return r.redirectToGitHubAuthorization(p0, p1, p2)
}
func (r *server) ReleaseAccountAbuseHold(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.releaseAccountAbuseHold(p0, p1, p2)
}
func (r *server) RenderAppPreAuth(p0 http.ResponseWriter, p1 *http.Request, p2 *slog.Logger, p3 state.Account, p4 string) {
	r.renderAppPreAuth(p0, p1, p2, p3, p4)
}
func (r *server) RenderAppProfiles(p0 http.ResponseWriter, p1 *http.Request, p2 *slog.Logger, p3 state.Account, p4 string) {
	r.renderAppProfiles(p0, p1, p2, p3, p4)
}
func (r *server) RenderAuthCapabilities(p0 http.ResponseWriter, p1 *http.Request) {
	r.renderAuthCapabilities(p0, p1)
}
func (r *server) RenderDevBridgesDashboard(p0 http.ResponseWriter, p1 *http.Request) {
	r.renderDevBridgesDashboard(p0, p1)
}
func (r *server) RenderDeveloperEnvironments(p0 http.ResponseWriter, p1 *http.Request, p2 *slog.Logger, p3 state.Account) {
	r.renderDeveloperEnvironments(p0, p1, p2, p3)
}
func (r *server) RenderPreviewsList(p0 http.ResponseWriter, p1 *http.Request, p2 *slog.Logger, p3 state.Account) {
	r.renderPreviewsList(p0, p1, p2, p3)
}
func (r *server) RenderReleaseApprovalPage(p0 http.ResponseWriter, p1 *http.Request) {
	r.renderReleaseApprovalPage(p0, p1)
}
func (r *server) RenderReleasePage(p0 http.ResponseWriter, p1 *http.Request) {
	r.renderReleasePage(p0, p1)
}
func (r *server) ReplaceProjectEnvironmentQueueBindings(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.replaceProjectEnvironmentQueueBindings(p0, p1, p2)
}
func (r *server) RequireOperator(p0 accountHandler) accountHandler       { return r.requireOperator(p0) }
func (r *server) ResendWebhook(p0 http.ResponseWriter, p1 *http.Request) { r.resendWebhook(p0, p1) }
func (r *server) ResolveOnBehalfOf(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account, p3 string) (*state.Account, bool) {
	return r.resolveOnBehalfOf(p0, p1, p2, p3)
}
func (r *server) RetryOperationDefinitions(p0 context.Context, p1 state.App, p2 state.Deployment) ([]api.OperationDefinitionSpec, error) {
	return r.retryOperationDefinitions(p0, p1, p2)
}
func (r *server) RevokeDevBridgeDashboard(p0 http.ResponseWriter, p1 *http.Request) {
	r.revokeDevBridgeDashboard(p0, p1)
}
func (r *server) RollbackOn5xxSweep(p0 context.Context, p1 time.Time) error {
	return r.rollbackOn5xxSweep(p0, p1)
}
func (r *server) ConfigGuardSweep(p0 context.Context, p1 time.Time) error {
	return r.configGuardSweep(p0, p1)
}

func (r *server) DatabaseSwitchReleaseGuard(ctx context.Context, sw state.DatabaseSwitch) (string, error) {
	return r.databaseSwitchReleaseGuard(ctx, sw)
}

func (r *server) DatabaseSwitchPromoteRelease(ctx context.Context, sw state.DatabaseSwitch, id string) error {
	return r.databaseSwitchPromoteRelease(ctx, sw, id)
}
func (r *server) SetConfigGuardTelemetry(t state.ConfigGuardTelemetryStore) {
	r.configGuardTelemetry = t
}
func (r *server) PostReleaseWatchSweep(p0 context.Context, p1 time.Time) error {
	return r.postReleaseWatchSweep(p0, p1)
}

// PostReleaseTelemetry is the request summary the post-release watch reads.
type PostReleaseTelemetry = rollbackOn5xxTelemetry

func (r *server) SetPostReleaseTelemetry(t PostReleaseTelemetry) {
	r.postReleaseTelemetry = t
}

// SetReleaseGateEvidence stands in for Postgres release gate evidence
// (ADR-20261019071734).
func (r *server) SetReleaseGateEvidence(e state.ReleaseGateEvidenceStore) {
	r.releaseGateEvidence = e
}

// StartDueScheduledReleases runs one pass of the scheduled release worker
// (ADR-20261021152201) at now.
func (r *server) StartDueScheduledReleases(ctx context.Context, now time.Time) {
	r.startDueScheduledReleases(ctx, now)
}
func (r *server) ResumeProjectEnvironmentPromotion(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.resumeProjectEnvironmentPromotion(p0, p1, p2)
}

func (r *server) RollbackProjectEnvironmentPromotion(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.rollbackProjectEnvironmentPromotion(p0, p1, p2)
}

// SourceRefManifestEventIntent is the declared subscription set a
// production deploy records for go-live (ADR-20261101030512); nil records none.
func SourceRefManifestEventIntent(staged sourceRefManifestStaged) *state.DeploymentEventSubscriptionConfig {
	return staged.eventSubscriptionIntent
}

// WithEventSubscriptionReconcile marks ctx as a production deploy whose
// manifest replaces the app's event subscriptions (ADR-20261031130000).
func WithEventSubscriptionReconcile(ctx context.Context) context.Context {
	return context.WithValue(ctx, sourceManifestReconcileEventsKey{}, true)
}

func (r *server) RollbackSourceRefManifest(p0 context.Context, p1 sourceRefManifestStaged) error {
	return r.rollbackSourceRefManifest(p0, p1)
}
func (r *server) RotateManagedPostgresBinding(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.rotateManagedPostgresBinding(p0, p1, p2)
}
func (r *server) RuleDestinations(p0 context.Context, p1 state.AlertRule) string {
	return r.ruleDestinations(p0, p1)
}
func (r *server) RunVerifyOnce(p0 context.Context, p1 *slog.Logger) { r.runVerifyOnce(p0, p1) }
func (r *server) CreateManagedPostgresBinding(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.createManagedPostgresBinding(p0, p1, p2)
}
func (r *server) SaveOwnedProfileInvestigation(p0 context.Context, p1 state.Account, p2 state.App, p3 state.ProfileInvestigationStore, p4 string, p5 api.SaveProfileInvestigationRequest) (api.ProfileInvestigation, *api.Problem) {
	return r.saveOwnedProfileInvestigation(p0, p1, p2, p3, p4, p5)
}
func (r *server) SavedProfilePage(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account, p3 state.App) (profilePageData, *http.Request, bool) {
	return r.savedProfilePage(p0, p1, p2, p3)
}
func (r *server) ScheddMetricsDiscovery(p0 http.ResponseWriter, p1 *http.Request) {
	r.scheddMetricsDiscovery(p0, p1)
}
func (r *server) GatewaydPublicEdgeMetricsDiscovery(p0 http.ResponseWriter, p1 *http.Request) {
	r.gatewaydPublicEdgeMetricsDiscovery(p0, p1)
}
func (r *server) CloudflaredMetricsDiscovery(p0 http.ResponseWriter, p1 *http.Request) {
	r.cloudflaredMetricsDiscovery(p0, p1)
}
func (r *server) S3GatewayComputeMetricsDiscovery(p0 http.ResponseWriter, p1 *http.Request) {
	r.s3GatewayComputeMetricsDiscovery(p0, p1)
}
func (r *server) CloudflaredS3MetricsDiscovery(p0 http.ResponseWriter, p1 *http.Request) {
	r.cloudflaredS3MetricsDiscovery(p0, p1)
}
func (r *server) AgentproxydNodeMetricsDiscovery(p0 http.ResponseWriter, p1 *http.Request) {
	r.agentproxydNodeMetricsDiscovery(p0, p1)
}
func (r *server) ForwarddMetricsDiscovery(p0 http.ResponseWriter, p1 *http.Request) {
	r.forwarddMetricsDiscovery(p0, p1)
}
func (r *server) SendTestAlertPresetCore(p0 context.Context, p1 state.Account, p2 string, p3 string) (api.TestAlertPresetResponse, *api.Problem) {
	return r.sendTestAlertPresetCore(p0, p1, p2, p3)
}
func (r *server) ServiceRolloutBindingSweep(p0 context.Context, p1 *int) error {
	return r.serviceRolloutBindingSweep(p0, p1)
}
func (r *server) SetAccountPlan(p0 context.Context, p1 state.Account, p2 api.Plan) error {
	return r.setAccountPlan(p0, p1, p2)
}
func (r *server) SyncInvokeTimeoutProblem(p0 context.Context, p1 state.Invocation, p2 time.Duration) *api.Problem {
	return r.syncInvokeTimeoutProblem(p0, p1, p2)
}
func (r *server) UpdateAccountBillingInfo(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.updateAccountBillingInfo(p0, p1, p2)
}
func (r *server) UpdateApp(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.updateApp(p0, p1, p2)
}
func (r *server) UpdateJob(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.updateJob(p0, p1, p2)
}
func (r *server) UpdateProject(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.updateProject(p0, p1, p2)
}
func (r *server) UpdateProjectEnvironmentPolicies(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.updateProjectEnvironmentPolicies(p0, p1, p2)
}
func (r *server) UpdateProjectEnvironmentRoutes(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.updateProjectEnvironmentRoutes(p0, p1, p2)
}
func (r *server) UpdateQueueBinding(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.updateQueueBinding(p0, p1, p2)
}
func (r *server) UpsertWorkPolicy(p0 http.ResponseWriter, p1 *http.Request, p2 state.Account) {
	r.upsertWorkPolicy(p0, p1, p2)
}
func (r *server) ValidateProjectDeploymentEnvironment(p0 context.Context, p1 state.Account, p2 string, p3 string) *api.Problem {
	return r.validateProjectDeploymentEnvironment(p0, p1, p2, p3)
}
func (r *server) VerifyOAuthAccountEmail(p0 context.Context, p1 state.Account, p2 string) (state.Account, error) {
	return r.verifyOAuthAccountEmail(p0, p1, p2)
}
func (r *server) EndOtherAccessAfterMFAEnroll(p0 *http.Request, p1 state.Account) {
	r.endOtherAccessAfterMFAEnroll(p0, p1)
}
func (r *server) KeysLeftAfterReset(p0 context.Context, p1 state.Account) []state.APIKey {
	return r.keysLeftAfterReset(p0, p1)
}
func (r *server) RemoveForeignProviderLinks(p0 context.Context, p1 string, p2 string) {
	r.removeForeignProviderLinks(p0, p1, p2)
}
func (r *server) RemoveOldAddressProviderLinks(p0 context.Context, p1 state.Account, p2 string) {
	r.removeOldAddressProviderLinks(p0, p1, p2)
}
func (r *server) VmmdMetricsDiscovery(p0 http.ResponseWriter, p1 *http.Request) {
	r.vmmdMetricsDiscovery(p0, p1)
}

// Members of sourceRefFake
func (r *sourceRefFake) ListRepoCalls() *[]int64    { return &r.listRepoCalls }
func (r *sourceRefFake) StreamBody() *io.ReadCloser { return &r.streamBody }
func (r *sourceRefFake) StreamCalls() *int          { return &r.streamCalls }
func (r *sourceRefFake) StreamInstID() *int64       { return &r.streamInstID }
func (r *sourceRefFake) StreamRef() *string         { return &r.streamRef }
func (r *sourceRefFake) StreamRepo() *string        { return &r.streamRepo }

// Members of sourceRefManifestStaged
func (r *sourceRefManifestStaged) TriggerWorkChanges() *[]sourceRefTriggerWorkBindingChange {
	return &r.triggerWorkChanges
}

// Members of sourceRefTestEnv
func (r *sourceRefTestEnv) AcctID() *string         { return &r.acctID }
func (r *sourceRefTestEnv) AppID() *string          { return &r.appID }
func (r *sourceRefTestEnv) Gh() **sourceRefFake     { return &r.gh }
func (r *sourceRefTestEnv) H() *http.Handler        { return &r.h }
func (r *sourceRefTestEnv) Key() *string            { return &r.key }
func (r *sourceRefTestEnv) Srv() **server           { return &r.srv }
func (r *sourceRefTestEnv) Store() **state.MemStore { return &r.store }
func (r *sourceRefTestEnv) Tarball() *[]byte        { return &r.tarball }
func (r sourceRefTestEnv) Post(p0 *testing.T, p1 string, p2 any) *httptest.ResponseRecorder {
	return r.post(p0, p1, p2)
}
func (r sourceRefTestEnv) PostWithIdempotency(p0 *testing.T, p1 string, p2 any, p3 string) *httptest.ResponseRecorder {
	return r.postWithIdempotency(p0, p1, p2, p3)
}

// Members of spyNotifier
func (r *spyNotifier) Snapshot() []db.Notification { return r.snapshot() }

// Members of statusMetrics
func (r *statusMetrics) MarkRollupSuccess(p0 time.Time) { r.markRollupSuccess(p0) }
func (r *statusMetrics) ObserveEvaluation(p0 string)    { r.observeEvaluation(p0) }
func (r *statusMetrics) ObserveMutation(p0 string, p1 string, p2 string) {
	r.observeMutation(p0, p1, p2)
}

func (r *server) DrainMigrationVerificationsForTest(ctx context.Context) error {
	worker, ok := r.migrationVerificationWorker()
	if !ok {
		return nil
	}
	return worker.Drain(ctx)
}

func (r *server) RestoreMigrationServiceForTest(ctx context.Context, account, app string, run api.MigrationVerification) (string, error) {
	return r.restoreMigrationService(ctx, account, app, run)
}

// Members of testEnv
func (r *testEnv) Acct() *state.Account                           { return &r.acct }
func (r *testEnv) H() *http.Handler                               { return &r.h }
func (r *testEnv) Key() *string                                   { return &r.key }
func (r *testEnv) Ops() **wire.OpsMetrics                         { return &r.ops }
func (r *testEnv) S() **server                                    { return &r.s }
func (r *testEnv) Store() **state.MemStore                        { return &r.store }
func (r testEnv) AddAdminSession(p0 *testing.T, p1 *http.Request) { r.addAdminSession(p0, p1) }
func (r testEnv) Do(p0 *testing.T, p1 string, p2 string, p3 any, p4 map[string]string) *httptest.ResponseRecorder {
	return r.do(p0, p1, p2, p3, p4)
}
func (r testEnv) DoAdmin(p0 *testing.T, p1 string, p2 string, p3 any, p4 map[string]string) *httptest.ResponseRecorder {
	return r.doAdmin(p0, p1, p2, p3, p4)
}
func (r testEnv) DoSession(p0 *testing.T, p1, p2, p3 string, p4 any, p5 map[string]string) *httptest.ResponseRecorder {
	return r.doSession(p0, p1, p2, p3, p4, p5)
}
func (r testEnv) DoOperator(p0 *testing.T, p1 string, p2 string, p3 any, p4 map[string]string) *httptest.ResponseRecorder {
	return r.doOperator(p0, p1, p2, p3, p4)
}
func (r testEnv) DoAs(p0 *testing.T, p1 string, p2 string, p3 any, p4 map[string]string, p5 string) *httptest.ResponseRecorder {
	return r.doAs(p0, p1, p2, p3, p4, p5)
}
func (r testEnv) FreezeAfterAutomaticRollback(ctx context.Context, app state.App, rolledBackID, cause string) {
	r.s.freezeAfterAutomaticRollback(ctx, app, rolledBackID, cause)
}

// Issues acceptance tests share the original PostgreSQL fixture and evidence setup.
var IssueSeedRequestAttribution = issueSeedRequestAttribution
var PrepareIssueOTLP = prepareIssueOTLP

// Storage integration tests compile in the external unit (ADR-982).
var SetupSecrets = setupSecrets
var EnvironmentBranchSourceVersioned = environmentBranchSourceVersioned
var SelectedObjectStorageVerification = selectedObjectStorageVerification

func (r *fakeObjectProvider) Created() *[]string { return &r.created }
func (r *fakeObjectProvider) CreateErr() *error  { return &r.createErr }
func (r *fakeObjectProvider) DeleteErr() *error  { return &r.deleteErr }
func (r *server) CleanupDevSessionResources(ctx context.Context, app state.App) error {
	return r.cleanupDevSessionResources(ctx, app)
}

// Preview databases (ADR-20261102123523).
var PreviewDatabasesStatus = previewDatabasesStatus
var PreviewDeployDatabasesProblem = previewDeployDatabasesProblem

func (r *server) SweepPreviewDatabases(ctx context.Context, setupBefore time.Time) (int, error) {
	return r.previewDatabaseManager().SweepAll(ctx, r.store, setupBefore)
}

func (r *server) PrepareBuildPreviewDatabases(ctx context.Context, acct state.Account, plan api.Plan, preview state.App) error {
	return r.prepareBuildPreviewDatabases(ctx, acct, plan, preview)
}

func IssueNativeSetClients(e pgHandlerEnv, gh GithubdClient, provider issuetracker.StatusProvider) {
	e.s.githubd = gh
	e.s.nativeTrackerProvider = provider
}
func IssueNativeStore(e pgHandlerEnv) state.Store     { return e.store }
func IssueNativeAccount(e pgHandlerEnv) state.Account { return e.acct }

func IssueNativeSetTicketProvider(e pgHandlerEnv, p issuetracker.Provider) {
	e.s.nativeTicketProvider = p
}

func IssueNativeRunAutoSyncBatch(e pgHandlerEnv, ctx context.Context) {
	e.s.runIssueTrackerAutoSyncBatch(ctx)
}
func IssueNativeAutoSyncDue(e pgHandlerEnv, ctx context.Context, link string) error {
	_, err := e.pool.Exec(ctx, "UPDATE issue_tracker_auto_sync SET next_check_at=now(),claim_until=now()-interval '1 second' WHERE link_id=$1", link)
	return err
}

func IssueNativeSetLinearVerifier(e pgHandlerEnv, p issuetrackers.LinearConnectionVerifier) {
	e.s.nativeLinearVerifier = p
}

func IssueNativeTicketExpire(e pgHandlerEnv, ctx context.Context, account, request string) error {
	_, err := e.pool.Exec(ctx, "UPDATE native_issue_ticket_receipts SET recover_after=now()-interval '1 second' WHERE account_id=$1 AND request_id=$2", account, request)
	return err
}

func IssueNativeSetLinearOAuth(e pgHandlerEnv, cfg issuetracker.LinearOAuthConfig, provider issuetracker.LinearOAuthProvider) {
	e.s.linearOAuthConfig = cfg
	e.s.linearOAuthProvider = provider
}

func (r *server) IssueSlackResponses() **issueslack.Client { return &r.issueSlackResponses }

func IssueSetSlackOAuth(e pgHandlerEnv, cfg issueslack.OAuthConfig, client *issueslack.Client) {
	e.s.issueSlackOAuthConfig = cfg
	e.s.issueSlackOAuthClient = client
}

func (s *server) ConfigureCheckedReleaseCatalog(t *testing.T, accountID string) {
	configureSourceRefManagedPostgres(t, sourceRefTestEnv{acctID: accountID, srv: s})
}

// AddAuthBindingForTest gives appID an `auth` managed PostgreSQL binding,
// which marks it as an application Auth app (ADR-1190). The test provider has
// no auth credential mode, so the binding is reserved directly.
func AddAuthBindingForTest(t *testing.T, e TestEnv, appID string) {
	t.Helper()
	addAuthBindingForTest(t, e, appID, managedpostgres.BindingStateProvisioning)
}

// AddReadyAuthBindingForTest gives appID a ready access=auth binding.
func AddReadyAuthBindingForTest(t *testing.T, e TestEnv, appID string) {
	t.Helper()
	addAuthBindingForTest(t, e, appID, managedpostgres.BindingStateReady)
}

func addAuthBindingForTest(t *testing.T, e TestEnv, appID string, bindingState managedpostgres.BindingState) {
	t.Helper()
	store, _, databaseID := configureSourceRefManagedPostgres(t, sourceRefTestEnv{srv: e.s, store: e.store, acctID: e.acct.ID, appID: appID})
	now := time.Now().UTC()
	binding, _, err := store.ReserveBinding(context.Background(), managedpostgres.Binding{
		ID: "auth-binding-" + appID, AccountID: e.acct.ID, DatabaseID: databaseID, AppID: appID, Scope: api.DefaultEnvScope,
		EnvironmentKey: "DATABASE_URL", Access: managedpostgres.CredentialAuth, CredentialGeneration: 1,
		State: managedpostgres.BindingStateProvisioning, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatalf("reserve auth binding: %v", err)
	}
	if bindingState != managedpostgres.BindingStateReady {
		return
	}
	token := "auth-binding-lease-" + appID
	if _, err := store.ClaimBinding(context.Background(), binding.AccountID, binding.ID, token, managedpostgres.BindingStateProvisioning, now, now.Add(time.Minute)); err != nil {
		t.Fatalf("claim auth binding: %v", err)
	}
	if _, err := store.FinishBindingProvision(context.Background(), binding.ID, token, "auth-provider", "auth-secret", now); err != nil {
		t.Fatalf("finish auth binding: %v", err)
	}
}

var ComposeDockerBuildContext = composeDockerBuildContext

func StageApplyTarball(ctx context.Context, scanDir, accountID, projectID string, app state.App, composeContext bool) (string, int64, error) {
	return (&server{}).stageApplyTarball(ctx, scanDir, accountID, projectID, app, composeContext)
}

// WorkloadTrust exposes workload-trust setting precedence (ADR-1141).
func WorkloadTrust(cfg Config, getenv func(string) string, pathEnv, path, issuerEnv, issuer string) (string, string) {
	return workloadTrust(cfg, getenv, pathEnv, path, issuerEnv, issuer)
}

func (s *server) GitLabClientForTest(client gitlabsource.Client) { s.gitlab = client }

var SealGitLabTokensForTest = sealGitLabTokens
var GitOpsBuildArchiveForTest = environmentGitOpsBuildArchive

func (s *server) PrepareGitOpsSourceForTest(ctx context.Context, lease state.EnvironmentGitOpsLease, request state.EnvironmentWorkloadSourceRequest) (state.EnvironmentWorkloadSourceArtifact, error) {
	return s.prepareEnvironmentGitArchive(ctx, lease, request)
}

func (s *server) ReadGitOpsSourceForTest(ctx context.Context, source state.EnvironmentGitSource) (state.EnvironmentGitSourcePollResult, error) {
	return (&environmentGitSourceReader{server: s}).ReadEnvironmentGitSource(ctx, source)
}

func (r *server) MountInternalMailSuspension(mux *http.ServeMux, addr string, getenv func(string) string) error {
	return r.mountInternalMailSuspension(mux, addr, getenv)
}

func (r *server) MountInternalMailNonpaymentDeletion(mux *http.ServeMux, addr string, getenv func(string) string) error {
	return r.mountInternalMailNonpaymentDeletion(mux, addr, getenv)
}

func (r *server) MountInternalMailQuotaWarning(mux *http.ServeMux, addr string, getenv func(string) string) error {
	return r.mountInternalMailQuotaWarning(mux, addr, getenv)
}

func (r *server) ProductControl() *product.Service { return &r.productControl }

func (r *server) ConfigureProductEmail(getenv func(string) string) error {
	return r.configureProductEmail(getenv)
}

func (s *server) RehearsalNetworkEnabled() *bool { return &s.rehearsalNetworkEnabled }

// EnvironmentBranchContainmentEnabled is the contained/simulated branch
// operator gate (ADR-20261031193635 slices 6a and 6b).
func (s *server) EnvironmentBranchContainmentEnabled() *bool {
	return &s.environmentBranchContainmentEnabled
}

// EnvironmentBranchContainedObjectsEnabled is the bridge object relay gate
// (ADR-20261031193635 slice 6c).
func (s *server) EnvironmentBranchContainedObjectsEnabled() *bool {
	return &s.environmentBranchContainedObjectsEnabled
}

// EnableEnvironmentBranchesForTest turns environment_branches_enabled on.
func (s *server) EnableEnvironmentBranchesForTest(t *testing.T) {
	t.Helper()
	s.runtimeConfig = newRuntimeConfigManager(nil)
	if err := s.runtimeConfig.apply(runtimeConfigEnvironmentBranches, json.RawMessage("true")); err != nil {
		t.Fatal(err)
	}
}

// EnableStageAPIConsumersForTest turns stage_api_consumers_enabled on.
func (s *server) EnableStageAPIConsumersForTest(t *testing.T) {
	t.Helper()
	if s.runtimeConfig == nil {
		s.runtimeConfig = newRuntimeConfigManager(nil)
	}
	if err := s.runtimeConfig.apply(runtimeConfigStageAPIConsumers, json.RawMessage("true")); err != nil {
		t.Fatal(err)
	}
}

// EnableStageAlertRulesForTest turns stage_alert_rules_enabled on.
func (s *server) EnableStageAlertRulesForTest(t *testing.T) {
	t.Helper()
	if s.runtimeConfig == nil {
		s.runtimeConfig = newRuntimeConfigManager(nil)
	}
	if err := s.runtimeConfig.apply(runtimeConfigStageAlertRules, json.RawMessage("true")); err != nil {
		t.Fatal(err)
	}
}

// EnableStageStoredWorkflowsForTest turns stage_stored_workflows_enabled on.
func (s *server) EnableStageStoredWorkflowsForTest(t *testing.T) {
	t.Helper()
	if s.runtimeConfig == nil {
		s.runtimeConfig = newRuntimeConfigManager(nil)
	}
	if err := s.runtimeConfig.apply(runtimeConfigStageStoredWorkflows, json.RawMessage("true")); err != nil {
		t.Fatal(err)
	}
}

func (s *server) RehearsalSimulationEnabled() *bool { return &s.rehearsalSimulationEnabled }
func (s *server) RehearsalCommandsEnabled() *bool   { return &s.rehearsalCommandsEnabled }

func (s *server) SetRehearsalPostgresForTest(service *pgruntime.Service, enabled bool) {
	s.rehearsalPostgres, s.rehearsalPostgresEnabled = service, enabled
}

func (s *server) SetRehearsalObjectsForTest(service *objruntime.Service, enabled bool) {
	s.rehearsalObjects, s.rehearsalObjectsEnabled = service, enabled
}

func (s *server) RehearsalWorkersEnabled() *bool        { return &s.rehearsalWorkersEnabled }
func (s *server) RehearsalSuspendResumeEnabled() *bool  { return &s.rehearsalSuspendResumeEnabled }
func (s *server) RehearsalRunningSuspendEnabled() *bool { return &s.rehearsalRunningSuspendEnabled }
func (s *server) RehearsalColdStartEnabled() *bool      { return &s.rehearsalColdStartEnabled }
func (s *server) RehearsalWorkerFaultsEnabled() *bool   { return &s.rehearsalWorkerFaultsEnabled }

func (s *server) StartInternalCIWorker(ctx context.Context, log *slog.Logger) func() {
	return s.startInternalCIWorker(ctx, log)
}

// ConfigureLiveQueriesForTest wires live queries without managed Postgres:
// the rollout gate applies, and admitted accounts meet
// live_queries_unavailable.
func (s *server) ConfigureLiveQueriesForTest(getenv func(string) string) error {
	return s.configureLiveQueries(nil, getenv)
}

// ConfigureAgentsForTest wires the agent API without Postgres: the agents
// capability decides who sees it, and released accounts meet
// capacity_unavailable.
func (s *server) ConfigureAgentsForTest() { s.configureAgents(nil) }

// ConfigureAgentsForTest uses production wiring with the fixture's isolated database.
func (e pgHandlerEnv) ConfigureAgentsForTest(t *testing.T) {
	e.s.configureAgents(e.pool)
	t.Cleanup(e.s.stopPrivateTools)
}

// LiveRoutesForTest lists an app's live routes; accounts outside the rollout
// get none before the store is read.
func (s *server) LiveRoutesForTest(ctx context.Context, accountID, appID string) ([]realtime.LiveRoute, error) {
	return s.liveRoutes(ctx, nil, accountID, appID)
}

// NewGithubdBridgeForTest builds apid's githubd bridge on store; agentSteps
// decides the agents capability for an account.
func NewGithubdBridgeForTest(store githubdBridgeStore, notif githubdBridgeNotifier, agentSteps func(state.Account) bool) githubdpb.GithubdServer {
	return &githubdBridge{store: store, notif: notif, log: slog.New(slog.DiscardHandler), agentSteps: agentSteps}
}

// SetAgentStoreForTest gives the configured agent API a store; call it
// after ConfigureAgentsForTest.
func (s *server) SetAgentStoreForTest(store agents.Store) { s.agentAPI.Store = store }

// SetAgentCallbackRevocationsForTest gives the configured agent API the
// callback revocations it otherwise keeps in Postgres, so the callback
// routes answer; call it after ConfigureAgentsForTest.
func (s *server) SetAgentCallbackRevocationsForTest(r agents.CallbackRevocations) {
	s.agentAPI.Revocations = r
}

// RealtimePreviewEveryone shows realtime preview features to every account
// (ADR-20261019102657).
func RealtimePreviewEveryone() managedrealtime.PreviewRollout {
	r, err := managedrealtime.ParsePreviewRollout("*")
	if err != nil {
		panic(err)
	}
	return r
}

// AppWebhookEventsForTest is the app webhook vocabulary accountID may choose.
func (s *server) AppWebhookEventsForTest(accountID string) []string {
	return s.appWebhookEvents(accountID)
}

// ConfigureRealtimePreviewForTest reads FAAS_REALTIME_PREVIEW_ACCOUNTS from
// getenv, seeding the realtime_preview platform flag.
func (s *server) ConfigureRealtimePreviewForTest(getenv func(string) string) error {
	return s.configureRealtimePreview(getenv)
}

// RealtimePreviewGateForTest is the gate the realtime handlers consult.
func (s *server) RealtimePreviewGateForTest() managedrealtime.PreviewGate {
	return s.realtime.Preview
}

// RealtimePreviewPublishedForTest reports whether the served spec lists the
// realtime preview.
func (s *server) RealtimePreviewPublishedForTest() bool { return s.realtimePreviewPublished() }

// GatewayControlURL exposes gatewayControlURL (ADR-20261022004500).
func (s *server) GatewayControlURL(ctx context.Context) string { return s.gatewayControlURL(ctx) }

// ApplyManifestPathRoutesForTest reconciles manifest routes on app
// (ADR-20261021223225). rollback undoes the changes it recorded.
func (s *server) ApplyManifestPathRoutesForTest(ctx context.Context, acct state.Account, app state.App, routes []gregalemanifest.PathRoute) (rollback func() error, problem *api.Problem) {
	staged := sourceRefManifestStaged{accountID: acct.ID, appID: app.ID}
	problem = s.applySourceRefManifestPathRoutes(ctx, acct, app, routes, &staged)
	return func() error { return s.rollbackSourceRefManifest(ctx, staged) }, problem
}

var ManifestPathRouteKeyPrefix = manifestPathRouteKeyPrefix
var ProjectPathRoutesForApp = projectPathRoutesForApp
var ProjectPathRoutePlanWarning = projectPathRoutePlanWarning
var ValidateProjectManifestPathRoutes = validateProjectManifestPathRoutes

// VerifyCandidatePostgresCredentialsForTest runs the GitOps backend's
// pre-activation credential step (ADR-20261019072523) with an injected verifier.
func VerifyCandidatePostgresCredentialsForTest(ctx context.Context, intent state.EnvironmentGitOpsIntentStore, graphID string,
	verify func(context.Context, state.EnvironmentQualificationPostgresCheck) error) error {
	b := &environmentGitOpsBackend{server: &server{candidatePostgresVerifier: verify}, intent: intent}
	return b.verifyCandidatePostgresCredentials(ctx, graphID)
}

// VerifyCandidatePostgresCredentialForTest runs the production verifier's
// sealed-credential checks with explicit host material and probe.
func VerifyCandidatePostgresCredentialForTest(ctx context.Context, c state.EnvironmentQualificationPostgresCheck, identities []*agekey.Identity,
	hmacKey []byte, probe func(context.Context, string, managedpostgres.CredentialAccess, int) error) error {
	sink := &appSecretCredentialSink{hmacKey: func() []byte { return hmacKey }, identities: func() []*agekey.Identity { return identities }, probe: probe}
	return verifyCandidatePostgresCredentialWith(ctx, sink, c)
}

// VerifyCandidateObjectStorageCredentialsForTest runs the GitOps backend's
// pre-activation bucket credential step (ADR-20261019121546) with an injected verifier.
func VerifyCandidateObjectStorageCredentialsForTest(ctx context.Context, intent state.EnvironmentGitOpsIntentStore, graphID string,
	verify func(context.Context, state.EnvironmentQualificationObjectStorageCheck) error) error {
	b := &environmentGitOpsBackend{server: &server{candidateObjectStorageVerifier: verify}, intent: intent}
	return b.verifyCandidateObjectStorageCredentials(ctx, graphID)
}

// VerifyCandidateObjectStorageCredentialForTest runs the production verifier
// with explicit host material and an injected bucket canary.
func VerifyCandidateObjectStorageCredentialForTest(ctx context.Context, c state.EnvironmentQualificationObjectStorageCheck, identities []*agekey.Identity,
	hmacKey []byte, canary func(context.Context, string, string, func(string) string) api.ObjectStorageBindingProbeReport) error {
	return verifyCandidateObjectStorageCredentialWith(ctx, identities, hmacKey, canary, nil, c)
}

func VerifyCandidateRestoredObjectCredentialForTest(ctx context.Context, c state.EnvironmentQualificationObjectStorageCheck, identities []*agekey.Identity,
	hmacKey []byte, read func(context.Context, objectreadprobe.Spec, func(string) string) api.ObjectStorageReadProbeReport) error {
	return verifyCandidateObjectStorageCredentialWith(ctx, identities, hmacKey, nil, read, c)
}

// Members of cloneDatabaseDeadlineProvider
func (r *cloneDatabaseDeadlineProvider) Restores() []managedpostgres.RestoreRequest {
	return r.restores
}
func (r *cloneDatabaseDeadlineProvider) OnRestore() *func() error { return &r.onRestore }

// SetDatabaseSwitchDrain gives a test server's database switch worker drain
// evidence the in-memory store lacks (ADR-20261023181931).
func (e sourceRefTestEnv) SetDatabaseSwitchDrain(drain state.DatabaseSwitchDrainStore) {
	e.srv.databaseSwitchDrainOverride = drain
	e.srv.rollbackArtifactVerifier = stubRollbackArtifactVerifier{}
}

// DatabaseSwitchWorkerConfigured reports whether the server can run database
// switches.
func (e sourceRefTestEnv) DatabaseSwitchWorkerConfigured() bool {
	return e.srv.databaseSwitchWorker() != nil
}

// PrepareGitOpsWorkloadCandidatesForTest runs the GitOps backend's candidate
// preparation against s's runtime configuration (ADR 20261022140000).
func (s *server) PrepareGitOpsWorkloadCandidatesForTest(ctx context.Context, intent state.EnvironmentGitOpsIntentStore,
	lease state.EnvironmentGitOpsLease, plan environmentsync.Plan) (bool, error) {
	b := &environmentGitOpsBackend{server: s, intent: intent}
	return b.prepareWorkloadCandidates(ctx, lease, plan)
}

// EnvironmentGitOpsBackendForTest exercises the production worker adapters.
func (s *server) EnvironmentGitOpsBackendForTest(intent state.EnvironmentGitOpsIntentStore, effects state.EnvironmentGitOpsEffectStore) environmentgitops.Backend {
	return &environmentGitOpsBackend{server: s, intent: intent, effects: effects}
}

// DashboardWidgetAppForTest resolves a dashboard widget's app as the
// dashboards host does (ADR-20261022173833).
func (s *server) DashboardWidgetAppForTest(ctx context.Context, acct state.Account, slug string) (state.App, bool) {
	return dashboardsHost{s}.AppForAccount(ctx, acct, slug)
}

// IncidentAppVisibleForTest reports whether the incidents host serves an
// app's incidents (ADR-20261022193512).
func (s *server) IncidentAppVisibleForTest(ctx context.Context, acct state.Account, app state.App) bool {
	return incidentsHost{s}.AppVisible(ctx, acct, app)
}

// ServiceMapAppsForTest lists the apps the service map draws (ADR-1131).
func (s *server) ServiceMapAppsForTest(ctx context.Context, accountID string) ([]state.App, error) {
	return serviceMapHost{s}.Apps(ctx, accountID)
}

// EventsAppScopeForTest returns the /v1/events stream's owned and hidden
// app sets for a caller.
func (s *server) EventsAppScopeForTest(ctx context.Context, acct state.Account, key *state.APIKey) (owned, hidden map[string]struct{}) {
	return s.buildOwnedAppCache(ctx, acct, key)
}

var ValidateAndPlanSidecars = validateAndPlanSidecars

// StatusPageFromStore evaluates the public status page against a Prometheus
// URL and a store with the durable deployment-outcome aggregate.
func StatusPageFromStore(ctx context.Context, promURL string, store state.Store) (StatusPage, error) {
	return newStatusCacheWithStore(promURL, store, slog.Default()).Get(ctx)
}

// WriteExclusiveError maps a managed operation store error to its problem.
var WriteExclusiveError = writeExclusiveError

// ResolveAndCheckEgress is the create-time egress check every outbound URL
// (alert, log drain, webhook, channel) passes.
var ResolveAndCheckEgress = resolveAndCheckEgress

// LegacyNumericHost spots "2130706433"-style hosts before resolution.
var LegacyNumericHost = legacyNumericHost

// PlanDowngradeProblemForTest runs the pre-downgrade quota check (Hunt 17
// H17-4) for a subject the HTTP route would resolve, such as an organization.
func (r *server) PlanDowngradeProblemForTest(ctx context.Context, subject state.Account, target api.Plan) *api.Problem {
	return r.planDowngradeProblem(ctx, subject, target)
}

// SetManagedPostgresCapModeForTest sets FAAS_MANAGED_POSTGRES_CAP_ENFORCEMENT
// as configureManagedPostgresCapMode would.
func (r *server) SetManagedPostgresCapModeForTest(mode managedpostgres.CapEnforcementMode) {
	r.managedPostgresCapMode = mode
}

// SetManagedPostgresPlanExcessForTest sets whether the views report databases
// past their plan, as configureManagedPostgresCapMode would with
// FAAS_MANAGED_POSTGRES_PLAN_EXCESS_ENFORCEMENT and the compute cap both on.
func (r *server) SetManagedPostgresPlanExcessForTest(on bool) {
	r.managedPostgresPlanExcessOn = on
}

// EnsureDevPostgresForTest provisions a developer environment's database as
// `gregale dev --postgres` does.
func (r *server) EnsureDevPostgresForTest(ctx context.Context, acct state.Account, app state.App) (*api.DevPostgresResponse, error) {
	return r.ensureDevPostgres(ctx, acct, app, &api.DevPostgresRequest{})
}

// DevPostgresSecretConflictKey reports the key of ensureDevPostgres's refusal
// when the developer app already holds a database variable of its own.
func DevPostgresSecretConflictKey(err error) (string, bool) {
	var conflict devPostgresSecretConflict
	if errors.As(err, &conflict) {
		return conflict.key, true
	}
	return "", false
}

// CleanupDevPostgresForTest tears down a developer environment's database as
// the janitor and `gregale dev --stop` do.
func (r *server) CleanupDevPostgresForTest(ctx context.Context, app state.App) error {
	return r.cleanupDevPostgres(ctx, app)
}

// OrderDevPostgresBindingsForDelete is the order cleanupDevPostgres deletes a
// developer database's bindings in.
func OrderDevPostgresBindingsForDelete(bindings []managedpostgres.Binding) []managedpostgres.Binding {
	return orderDevPostgresBindingsForDelete(bindings)
}

// RequestBillingMailOutboxesForTest selects the three webhook billing-mail
// outboxes without configuring one, so a delivery that reaches an outbox
// fails closed with 503 (Hunt 17 H17-3).
func (r *server) RequestBillingMailOutboxesForTest() {
	on := func() bool { return true }
	r.paymentFailedOutboxRequested, r.accountRestoredOutboxRequested, r.subscriptionEndedOutboxRequested = on, on, on
}

// CreateProviderCustomerForTest creates acct's billing customer, replacing a
// deleted subject's leftover customer that holds the email (ADR-20261103131742).
func (r *server) CreateProviderCustomerForTest(ctx context.Context, acct state.Account) (string, error) {
	return r.createProviderCustomer(ctx, acct)
}

// BillingContactBlocksDeletionForTest is the account-deletion billing
// contact guard (ADR-20261103131742).
func (r *server) BillingContactBlocksDeletionForTest(ctx context.Context, acct state.Account) *api.Problem {
	return r.billingContactBlocksDeletion(ctx, acct)
}

var AppRestartRefusal = appRestartRefusal

// SecurityMailAllow is a fresh per-account sign-in mail limiter on clock now.
func SecurityMailAllow(now func() time.Time) func(accountID, kind string) bool {
	l := newSecurityMailLimiter()
	l.now = now
	return l.allow
}

// AgeSignInsForTest makes every browser session look signed in d earlier to
// the recent-sign-in check (ADR 20261110100000). Not for parallel tests.
func AgeSignInsForTest(t testing.TB, d time.Duration) {
	prev := recentSignInNow
	recentSignInNow = func() time.Time { return time.Now().Add(d) }
	t.Cleanup(func() { recentSignInNow = prev })
}

// ReserveTOTPAttempt counts one TOTP attempt; zero means allowed.
func (r *server) ReserveTOTPAttempt(ctx context.Context, accountID string) time.Duration {
	return r.reserveTOTPAttempt(ctx, accountID)
}

// ResetTOTPAttempts clears the counted TOTP attempts.
func (r *server) ResetTOTPAttempts(ctx context.Context, accountID string) {
	r.resetTOTPAttempts(ctx, accountID)
}

// TOTPMaxFailures is the per-account TOTP attempt limit.
const TOTPMaxFailures = totpMaxFailures

// ExpireComplimentaryAccounts runs one complimentary-account expiry sweep at now.
func (r *server) ExpireComplimentaryAccounts(ctx context.Context, now time.Time) int {
	return r.expireComplimentaryAccounts(ctx, now)
}

// StampActiveBillingSubscription stamps subscriptionID as acct's subscription,
// as a provider webhook does.
func (r *server) StampActiveBillingSubscription(ctx context.Context, acct state.Account, subscriptionID string) error {
	return r.stampActiveBillingSubscription(ctx, acct, subscriptionID)
}

// ManagedPostgresSubjectInactive reports whether account's databases stop
// because the account is not active.
func ManagedPostgresSubjectInactive(ctx context.Context, store any, account state.Account) (bool, error) {
	return managedPostgresSubjectInactive(ctx, store, account)
}

// ExpireUnverifiedAccounts runs one unverified-account expiry sweep.
func (r *server) ExpireUnverifiedAccounts(ctx context.Context) int {
	return r.expireUnverifiedAccounts(ctx)
}

// OperatorRevertEmail exposes the operator email revert.
var OperatorRevertEmail = (*server).operatorRevertEmail

// AdvanceSecurityMailClockForTest moves the per-account sign-in mail
// limiter's clock d ahead, as if the next request came that much later.
func (r *server) AdvanceSecurityMailClockForTest(d time.Duration) {
	r.securityMail.mu.Lock()
	defer r.securityMail.mu.Unlock()
	r.securityMail.now = func() time.Time { return time.Now().Add(d) }
	r.ageSharedMailSlots(d)
}

// ageSharedMailSlots ages the database mail counters of an in-memory store.
func (r *server) ageSharedMailSlots(d time.Duration) {
	if m, ok := r.store.(interface{ AgeAccountMailSlotsForTest(time.Duration) }); ok {
		m.AgeAccountMailSlotsForTest(d)
	}
}

// SealOAuthCodeState mints a Connect GitHub state for accountID (H64).
var SealOAuthCodeState = sealOAuthCodeState

// ProjectReadinessOverrides exposes projectReadinessOverrides to the
// external test package.
var ProjectReadinessOverrides = projectReadinessOverrides

// SetEventPublishClock pins the event publish rate limiter's clock.
func SetEventPublishClock(e TestEnv, now func() time.Time) { e.s.eventPublishLimiter.Now = now }

// XPrepareDeliveryCrons runs the GitHub bridge's cron staging for one push
// against store; staged marks a release staged without traffic.
func XPrepareDeliveryCrons(ctx context.Context, store *state.MemStore, req *githubdpb.EnqueueBuildRequest, resource state.Account, app state.App, m *gregalemanifest.Manifest, kind state.DeploymentKind, staged bool) (context.Context, *api.DeploymentCronStagingRequest, *api.Problem) {
	g := &githubdBridge{store: store, log: slog.Default()}
	params := apidsource.EnqueueParams{}
	if staged {
		params.TrafficPercentExplicit = true
	}
	return g.prepareDeliveryCrons(ctx, req, resource, app, m, kind, params)
}

// GitHub connector bearer handlers (ADR-20261101160300).
func (r *server) ListGitHubRepositoriesForTest(w http.ResponseWriter, req *http.Request, acct state.Account) {
	r.listGitHubRepositories(w, req, acct)
}
func (r *server) GetGitHubDeployPolicyForTest(w http.ResponseWriter, req *http.Request, acct state.Account) {
	r.getGitHubDeployPolicy(w, req, acct)
}
func (r *server) PatchGitHubDeployPolicyForTest(w http.ResponseWriter, req *http.Request, acct state.Account) {
	r.patchGitHubDeployPolicy(w, req, acct)
}
func (r *server) BindGitHubConnectionForTest(w http.ResponseWriter, req *http.Request, acct state.Account) {
	r.bindGitHubConnection(w, req, acct)
}
func (r *server) GetGitHubConnectionForTest(w http.ResponseWriter, req *http.Request, acct state.Account) {
	r.getGitHubConnection(w, req, acct)
}

// AppErrorsPurgeStore is the store the app_errors retention purge needs.
type AppErrorsPurgeStore = appErrorsPurgeStore

// PurgeAppErrorsOnce runs one app_errors retention pass at now over every
// account the store lists.
func PurgeAppErrorsOnce(ctx context.Context, store AppErrorsPurgeStore, now func() time.Time) {
	p := newAppErrorsPurger(store, nil, nil, slog.New(slog.DiscardHandler), true)
	p.now = now
	p.purgeAll(ctx)
}

// LoadOrGenerateAuditHMACKey exposes the boot-time audit HMAC key loader.
var LoadOrGenerateAuditHMACKey = loadOrGenerateAuditHMACKey

// OIDCAccountLookup is the OIDC exchange's account lookup with project
// repository bindings confirmed through repos (ADR-20261101160300,
// amendment 1).
func OIDCAccountLookup(store state.Store, repos oidcrepo.RepoLookup) oidc.AccountLookup {
	return newOIDCAccountLookup(store, repos)
}

// WriteIssueErrorForTest exercises the public issue quota response mapping.
func WriteIssueErrorForTest(w http.ResponseWriter, err error) {
	writeIssueError(w, err)
}

// Inline security alerts (bug hunt H99).
func (r *server) AlertPasswordChangedInline(ctx context.Context, acct state.Account, method string) {
	r.alertPasswordChangedInline(ctx, acct, method)
}
func (r *server) AlertMFAEnabledInline(ctx context.Context, acct state.Account) {
	r.alertMFAEnabledInline(ctx, acct)
}
func (r *server) AlertMFADisabledInline(ctx context.Context, acct state.Account, method string) {
	r.alertMFADisabledInline(ctx, acct, method)
}

// ResolveSourceReleaseCommand exposes the release command precedence of a
// source deployment (ADR-20261102192943).
func ResolveSourceReleaseCommand(sourcePath string, app state.App, manifest *gregalemanifest.Manifest) ([]string, bool, *api.Problem) {
	resolved, problem := resolveSourceReleaseCommand(sourcePath, app, manifest, false)
	return resolved.command, resolved.shell, problem
}

// ProjectWorkloadReleaseCommand exposes a project workload's release command
// resolution (ADR-20261019120007 amendment 1).
func ProjectWorkloadReleaseCommand(sourcePath string, workloads []reposcan.Workload, workload reposcan.Workload, app state.App, manifest *gregalemanifest.Manifest) ([]string, bool, *api.Problem) {
	return ProjectWorkloadReleaseCommandStaged(sourcePath, workloads, workload, app, "", false, manifest)
}

// ProjectWorkloadReleaseCommandStaged is ProjectWorkloadReleaseCommand for a
// service whose Compose build context is contextRoot ("" for none), staged
// on its own as the archive root when archiveNarrowed.
func ProjectWorkloadReleaseCommandStaged(sourcePath string, workloads []reposcan.Workload, workload reposcan.Workload, app state.App, contextRoot string, archiveNarrowed bool, manifest *gregalemanifest.Manifest) ([]string, bool, *api.Problem) {
	resolved, problem := projectWorkloadReleaseCommand(sourcePath, workloads, workload, app, composeReleaseContext{root: contextRoot, archiveNarrowed: archiveNarrowed}, manifest)
	return resolved.command, resolved.shell, problem
}

// ResolveSourceReleaseCommandWithPhase resolves a source deployment's release
// command with the release phase on or off (FAAS_RELEASE_PHASE_ENABLED).
func ResolveSourceReleaseCommandWithPhase(sourcePath string, app state.App, manifest *gregalemanifest.Manifest, enabled bool) ([]string, *api.Problem) {
	resolved, problem := resolveSourceReleaseCommand(sourcePath, app, manifest, !enabled)
	return resolved.command, problem
}

// CapabilitiesWithReleasePhase answers GET /v1/capabilities for a Pro
// account with the release phase on or off.
func CapabilitiesWithReleasePhase(enabled bool) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	(&server{}).WithReleasePhaseEnabled(enabled).getCapabilities(recorder, httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil), state.Account{Plan: api.PlanPro})
	return recorder
}

// CapabilitiesWithWorkloadVerifier answers GET /v1/capabilities for a Scale
// account with the cluster workload-identity verifier set or nil.
// CapabilitiesWithInstallationGates runs GET /v1/capabilities for a Scale
// account with the given installation gates.
func CapabilitiesWithInstallationGates(crashSnapshots, forks, profiling, imageRuns bool) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	s := &server{crashSnapshotsEnabled: crashSnapshots, appForksEnabled: forks, imageRunsEnabled: imageRuns}
	s.profileCaptures.Enabled = profiling
	s.getCapabilities(recorder, httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil), state.Account{Plan: api.PlanScale})
	return recorder
}

// CapabilitiesWithRuntimeGates runs GET /v1/capabilities for a Pro account
// with the app-task API and the TCP/UDP listener gates set; no managed
// PostgreSQL bindings are configured.
func CapabilitiesWithRuntimeGates(appTasks, tcp, udp bool) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	(&server{}).WithAppTaskAPIEnabled(appTasks).WithListenersEnabled(tcp, udp).getCapabilities(recorder, httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil), state.Account{Plan: api.PlanPro})
	return recorder
}

// CapabilitiesWithAIAccessTokenHost runs GET /v1/capabilities for an
// account on plan with the AI gateway's public host on or off.
func CapabilitiesWithAIAccessTokenHost(enabled bool, plan api.Plan) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	(&server{}).WithAIAccessTokenHostEnabled(enabled).getCapabilities(recorder, httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil), state.Account{Plan: plan})
	return recorder
}

// CreateAIAccessTokenWithHost runs the token-creation host gate with the AI
// gateway's public host on or off and reports whether it let the request
// through to the handler.
func CreateAIAccessTokenWithHost(enabled bool) (*httptest.ResponseRecorder, bool) {
	recorder := httptest.NewRecorder()
	reached := false
	gate := (&server{}).WithAIAccessTokenHostEnabled(enabled).aiAccessTokenHost(func(http.ResponseWriter, *http.Request, state.Account) { reached = true })
	gate(recorder, httptest.NewRequest(http.MethodPost, "/v1/apps/a/ai-access-tokens", nil), state.Account{Plan: api.PlanScale})
	return recorder, reached
}

// CapabilitiesWithAppTaskGates runs GET /v1/capabilities for a Pro account
// with the app-task API and interactive-session gates set.
func CapabilitiesWithAppTaskGates(appTasks, interactive bool) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	(&server{}).WithAppTaskAPIEnabled(appTasks).WithInteractiveAppTasksEnabled(interactive).getCapabilities(recorder, httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil), state.Account{Plan: api.PlanPro})
	return recorder
}

func CapabilitiesWithWorkloadVerifier(verifier *workloadidentity.Verifier) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	(&server{workloadVerifier: verifier}).getCapabilities(recorder, httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil), state.Account{Plan: api.PlanScale})
	return recorder
}

// ReleasePhaseEnabledFromEnv exposes how apid reads FAAS_RELEASE_PHASE_ENABLED.
var ReleasePhaseEnabledFromEnv = releasePhaseEnabledFromEnv

var MintMCPAuthCodeForTest = mintMCPAuthCode
var NormalizeCliAuthCodeForTest = normalizeCliAuthCode
var MCPCodeScopesForTest = mcpCodeScopes

var NewCLIAuthTestServerForTest = newCliAuthTestServer
var RenderCLIAuthForTestAs = renderCliAuthForTestAs

func (h *cliAuthTestServer) IssueBrowserSessionCookieForTest(t *testing.T, email string) *http.Cookie {
	return &http.Cookie{Name: sessionCookie, Value: h.issueBrowserSessionForTest(t, email)}
}

func (h *cliAuthTestServer) SetRetainedPostgresWriterForTest(rollout managedpg.Rollout, read promotion.RetainedPostgresWriterReader) {
	h.apid.SetPromotionWriterRehearsalForTest(new(managedpg.MigrationRehearsalStore), rollout)
	h.apid.retainedPostgresWriter = read
}

func (h *cliAuthTestServer) SetManagedPostgresForTest(service *managedpostgres.Service, bindings *managedpostgres.BindingService) {
	h.apid.WithManagedPostgres(service, nil, bindings, nil, nil, nil)
}

func (h *cliAuthTestServer) SessionCookieForTest(csrf string) *http.Cookie {
	return &http.Cookie{Name: sessionCookie, Value: h.sessionCookies[csrf]}
}

var ALookupFunc = &aLookupFunc
var AAAALookupFunc = &aaaaLookupFunc
var CAALookupFunc = &caaLookupFunc
var OwnedDomainsFunc = &ownedDomainsFunc
var CheckPointsToGregale = checkPointsToGregale

func (s *server) RunDoctorForDomain(ctx context.Context, log *slog.Logger, domain string) error {
	return s.runDoctorForDomain(ctx, log, domain)
}

// WaitPasswordResetMail waits for forgot-password work started off the
// request path (H86).
func (r *server) WaitPasswordResetMail() { r.resetMail.wait() }

// SignInIsNew exposes the new-device check behind the sign-in notice.
func (r *server) SignInIsNew(ctx context.Context, accountID, ip, ua string) bool {
	return r.signInIsNew(ctx, accountID, ip, ua)
}

// ResetSecurityMailLimiter forgets every throttled security-mail send.
func (r *server) ResetSecurityMailLimiter() {
	r.securityMail = newSecurityMailLimiter()
	r.ageSharedMailSlots(-1)
}

// SetVerificationLinkOrigin sets the mail outbox's verification origin.
func (r *server) SetVerificationLinkOrigin(origin string) { r.verificationLinkOrigin = origin }

// SetVerificationClock moves the clock the email-verification grace reads.
func (r *server) SetVerificationClock(now func() time.Time) { r.verificationClock = now }

// VerificationDeadline is when an unverified account becomes restricted.
func VerificationDeadline(acct state.Account) time.Time { return verificationDeadline(acct) }

// FinishOAuthLink runs the callback's account-page link step; handled is
// false when the request carries no link intent.
func (r *server) FinishOAuthLink(w http.ResponseWriter, req *http.Request, provider, sub, email string) (handled bool) {
	return r.finishOAuthLink(w, req, provider, sub, email, true)
}

// OAuthLinkCookie is the link-intent cookie name on a plain-HTTP request.
const OAuthLinkCookie = oauthLinkCookie

// IssueDashboardSession runs the sign-in session issue step and returns the
// sealed cookie value.
func (r *server) IssueDashboardSession(req *http.Request, accountID string, mfaPending bool) (string, error) {
	cookie, _, err := r.issueDashboardSession(req.Context(), req, accountID, mfaPending, "password")
	return cookie, err
}

// MoveBillingEmails runs the billing email move of a confirmed email change
// and returns the subjects it could not move.
func (r *server) MoveBillingEmails(ctx context.Context, change state.EmailChange) []string {
	return r.moveBillingEmails(ctx, change)
}

// MFATrustCookie is the remembered-browser cookie name on a plain-HTTP request.
const MFATrustCookie = mfaTrustCookie

// LinkOAuthByEmail runs the OAuth email-match link step; the bool reports
// a refusal because the owner removed the provider.
func (r *server) LinkOAuthByEmail(req *http.Request, acct state.Account, provider, sub string) (refused bool, err error) {
	err = r.linkOAuthByEmail(req, acct, provider, sub, acct.Email, true)
	if errors.Is(err, errOAuthProviderUnlinked) {
		return true, nil
	}
	return false, err
}

// Login failure limiter internals (bug hunt round 8: eviction when full).
func NewLoginFailureLimiterForTest() *loginFailureLimiter { return newLoginFailureLimiter() }
func (l *loginFailureLimiter) Record(key string) bool {
	return l.record(key, api.LoginFailuresPerEmail)
}
func (l *loginFailureLimiter) RetryAfter(key string) time.Duration {
	return l.retryAfter(key, api.LoginFailuresPerEmail)
}

// LoginNetwork exposes the failed-password budget's client network (F10-1).
var LoginNetwork = loginNetwork

// RouteProbeAccountQueues exposes the per-account probe ordering (H79).
var RouteProbeAccountQueues = routeProbeAccountQueues

func (r *server) SweepReleaseEventWatchRollbacks(ctx context.Context) {
	r.sweepReleaseEventWatchRollbacks(ctx)
}

func (s *server) VerifyPrivateToolPinForTest(ctx context.Context, target api.ToolInvocationTarget, endpoint string) error {
	return s.verifyPrivateToolPin(ctx, target, endpoint)
}

var ToolConnectionRecipientsForTest = toolConnectionRecipients

func (s *server) ConfigureCustomerSupportForTest(ctx context.Context, pool *pgxpool.Pool) error {
	return s.configureCustomerSupport(ctx, pool, func(string) string { return "" })
}

// ConfigureAttentionForTest wires the attention evaluator without starting
// its loop; tests insert signals directly.
func (s *server) ConfigureAttentionForTest(pool *pgxpool.Pool) {
	s.attention = attention.New(pool, slog.Default(), nil)
}

func (s *server) DispatchCustomerSupportNotificationForTest(ctx context.Context) error {
	return s.customerSupport.DispatchNotification(ctx)
}

// RegressionComparison exposes chooseRegressionComparison's choice.
type RegressionComparison struct {
	Cur, Prev          string
	CurStart, CurEnd   time.Time
	PrevStart, PrevEnd time.Time
	OwnStart, OwnEnd   time.Time
	SideBySide         bool
}

func ChooseRegressionComparison(deps []sqlc.ListDeploymentsForCompareRow, now time.Time) (RegressionComparison, bool) {
	c, ok := chooseRegressionComparison(deps, now)
	return RegressionComparison{
		Cur: c.cur.DeploymentID.String(), Prev: c.prev.DeploymentID.String(),
		CurStart: c.curStart, CurEnd: c.curEnd, PrevStart: c.prevStart, PrevEnd: c.prevEnd,
		OwnStart: c.ownStart, OwnEnd: c.ownEnd, SideBySide: c.sideBySide(),
	}, ok
}

var MergeRegressionBaselines = mergeRegressionBaselines

var DebugEvidenceLogWindow = debugEvidenceLogWindow

var CSVSafeCell = csvSafeCell

// ManagedPostgresCapNoticeReady exposes the H88 startup gate on compute cap
// enforcement.
var ManagedPostgresCapNoticeReady = managedPostgresCapNoticeReady

// ManagedPostgresPlanExcessDeleteReady exposes the startup gate on deleting
// databases past their plan (ADR-20261110184700).
var ManagedPostgresPlanExcessDeleteReady = managedPostgresPlanExcessDeleteReady

func (s *server) GetEnvironmentRollbackReceipt(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.getEnvironmentRollbackReceipt(w, r, acct)
}

func (s *server) GetEnvironmentPromotionReceipt(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.getEnvironmentPromotionReceipt(w, r, acct)
}

// AppEffectiveLimits exposes appEffectiveLimits.
func AppEffectiveLimits(a state.App, plan api.Plan) api.AppEffectiveLimits {
	return appEffectiveLimits(a, plan)
}

// ApplySourceFunctionSettingsForTest runs applySourceFunctionSettings on a
// server holding only store.
func ApplySourceFunctionSettingsForTest(ctx context.Context, store state.Store, acct state.Account, app state.App, spec gregalemanifest.FunctionSpec, scope string) (state.App, *api.Problem) {
	return (&server{store: store, log: slog.New(slog.DiscardHandler)}).applySourceFunctionSettings(ctx, acct, app, spec, sourcePush{Scope: scope, Pusher: "octocat"})
}

// WithPendingFunctionSteps exposes withPendingFunctionSteps.
var WithPendingFunctionSteps = withPendingFunctionSteps

// SourceLivenessOverrides is a multipart deploy's liveness_probe override.
var SourceLivenessOverrides = sourceLivenessOverrides

// ValidateCustomMetricAlertLabels exposes the custom_metric rule label check.
var ValidateCustomMetricAlertLabels = validateCustomMetricAlertLabels

func (r *server) ManagedPostgresEgressAllowance(ctx context.Context, subjectID string, now time.Time) (managedpostgres.EgressAllowance, error) {
	return r.managedPostgresEgressAllowance(ctx, subjectID, now)
}

// NewUsageSummaryEgressProvider is a billing provider whose egress meter
// policy is mode for every paid plan.
func NewUsageSummaryEgressProvider(mode billing.MeterDeliveryMode) billing.Provider {
	return &usageSummaryEgressProvider{mode: mode}
}

// PlanWorkloadPublicAuthMode exposes the plan's public URL auth (H32-30).
var PlanWorkloadPublicAuthMode = planWorkloadPublicAuthMode

var AppLogDrainAnalyticsResponseForTest = appLogDrainAnalyticsResponse

func RequestAnalyticsResponseForTest(ctx context.Context, store state.Store, app state.App, acct state.Account, from, until time.Time) (api.RequestAnalyticsResponse, error) {
	return (&server{store: store}).requestAnalyticsResponse(ctx, app, acct, requestAnalyticsWindow{From: from, Until: until, AsOf: until, Since: until.Sub(from), RequestedSince: "1h"}, "route")
}

// RequestAnalyticsPreviousForTest reads the previous period of a window that
// keeps one country and sets the groups' Previous.
func RequestAnalyticsPreviousForTest(ctx context.Context, store state.Store, app state.App, acct state.Account, from, until time.Time, country string, groups []api.RequestAnalyticsGroup) (*api.RequestAnalyticsPreviousPeriod, error) {
	filter, err := analyticsrollup.ParseValueFilter(country, "")
	if err != nil {
		return nil, err
	}
	window := requestAnalyticsWindow{From: from, Until: until, AsOf: until, Value: filter}
	return (&server{store: store}).attachRequestAnalyticsPrevious(ctx, app, acct, window, filter.Kind, groups)
}

var KeyApprovalCategories = keyApprovalCategories

// ProjectEnvironmentPlanURLs applies the two-service project fixture, adds a
// staging environment and scans it (Hunt 33 H33-33). It returns the staging
// environment ID, the apps' IDs by workload name and the staging plan.
func ProjectEnvironmentPlanURLs(t *testing.T) (string, map[string]string, api.PlanResponse) {
	t.Helper()
	s, store, acct, key := projectSecretsTestServer(t, api.ScopesAdminOnly)
	if rec := projectSecretsRequest(t, s, key, "/v1/projects", "", nil); rec.Code != 200 {
		t.Fatalf("initial apply: %d %s", rec.Code, rec.Body)
	}
	project, err := store.MemStore.ProjectBySlug(t.Context(), acct.ID, "demo")
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.MemStore.CreateProjectEnvironment(t.Context(), state.ProjectEnvironment{AccountID: acct.ID, ProjectID: project.ID, Slug: "staging"})
	if err != nil {
		t.Fatal(err)
	}
	apps, err := store.MemStore.AppsForProject(t.Context(), acct.ID, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, app := range apps {
		ids[app.WorkloadName] = app.ID
	}
	rec := projectSecretsRequest(t, s, key, "/v1/projects/scan", "", map[string]string{"environment": "staging"})
	if rec.Code != 200 {
		t.Fatalf("staging scan: %d %s", rec.Code, rec.Body)
	}
	var plan api.PlanResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	return env.ID, ids, plan
}

// ProjectEnvironmentWorkloadURL exposes the environment URL builder.
var ProjectEnvironmentWorkloadURL = projectEnvironmentWorkloadURL

// PlatformOwnedDomain reports the apps/platform namespace check for a server
// with the given domains.
func PlatformOwnedDomain(apps, platform, domain string) bool {
	return (&server{domain: apps, platformDomain: platform}).platformOwnedDomain(domain)
}

var FinancialBudgetProblem = financialBudgetProblem

// DriveExecutionPipelineForTest exercises the production continuation adapter.
func (s *server) DriveExecutionPipelineForTest(ctx context.Context, claim state.ExecutionWorkflowJobClaim) error {
	return s.pipelineWorker().Drive(ctx, claim)
}

func (s *server) DeliverPipelineCallbacksForTest(ctx context.Context) (int, error) {
	return s.agentAPI.DeliverPipelineCallbacks(ctx)
}

// AppOOMRecommendation is the operational-summary OOM recommendation (2026-11-13).
var AppOOMRecommendation = appOOMRecommendation

// AppStatelessRecommendation is the operational-summary local-disk write
// recommendation (2026-12-05).
var AppStatelessRecommendation = appStatelessRecommendation

func (s *server) PrivatePublicationReplicaClientForTest(ctx context.Context, target api.ToolInvocationTarget, instance, host, token, version string) (*mcphosting.Client, error) {
	app, err := s.store.AppByID(ctx, target.AppID)
	if err != nil {
		return nil, err
	}
	probe, err := mcphosting.NewClient("https://"+host+target.EndpointPath, token, version)
	if err != nil {
		return nil, err
	}
	probe.HTTP = &http.Client{Timeout: 10 * time.Second, Transport: privatePublicationReplicaTransport{server: s, app: app, target: target, instance: instance, host: host, version: version}}
	return probe, nil
}

// SetSignupGeoForTest replaces the sign-up country and network-owner lookups
// (ADR-20261113160000); nil lookups leave the facts empty.
func (s *server) SetSignupGeoForTest(country func(net.IP) string, asn func(net.IP) (uint32, string)) {
	s.signupGeo = &signupGeo{country: country, asn: asn}
}

// SetWebProxySecretForTest configures the web tier's shared secret
// (ADR-20261129074240) as FAAS_WEB_PROXY_SECRET would, and with limits
// FAAS_WEB_PROXY_TRUST_LIMITS=1 (amendment 1).
func (s *server) SetWebProxySecretForTest(secret string, limits bool) {
	s.webProxy = openWebProxy(func(k string) string {
		switch {
		case k == "FAAS_WEB_PROXY_SECRET":
			return secret
		case k == "FAAS_WEB_PROXY_TRUST_LIMITS" && limits:
			return "1"
		}
		return ""
	}, s.log)
}

func (r pgHandlerEnv) DoSession(p0 *testing.T, p1, p2, p3 string, p4 any, p5 map[string]string) *httptest.ResponseRecorder {
	return r.doSession(p0, p1, p2, p3, p4, p5)
}

var SyntheticCheckAuthWarning = syntheticCheckAuthWarning

// Managed Redis Compose helpers (ADR-20261116192126).
var (
	ComposeRedisCacheName = composeRedisCacheName
	ComposeRedisValue     = composeRedisValue
)

func (s *server) RuntimeBuildAdmissionForTest() *operatorobs.RuntimeBuildAdmission {
	return &s.runtimeBuildAdmission
}

// OwnDomainHolderHint explains a domain conflict held by the caller's app.
var OwnDomainHolderHint = ownDomainHolderHint

// AppHasBucketsProblem refuses an app delete that would strand buckets.
var AppHasBucketsProblem = appHasBucketsProblem

// DevPostgresBindingsState exposes devPostgresBindingsState.
func DevPostgresBindingsState(states []managedpostgres.BindingState) string {
	return devPostgresBindingsState(states)
}

// AvailabilityQueryExcluding exposes availabilityQueryExcluding.
func AvailabilityQueryExcluding(appIDs []string) string { return availabilityQueryExcluding(appIDs) }

// StatusAPIAvailabilityQuery exposes statusAPIAvailabilityQuery.
const StatusAPIAvailabilityQuery = statusAPIAvailabilityQuery

// Claim exposes the claimable-deploys service (ADR-20261124080000).
func (r *server) Claim() *claim.Service { return &r.claim }

// StageSourceDeploymentManifest exposes source deploy manifest staging.
func (r *server) StageSourceDeploymentManifest(p0 *http.Request, p1 state.Account, p2 state.App, p3 *gregalemanifest.Manifest, p4 state.Deployment, p5 bool) (sourceRefManifestStaged, *api.Problem) {
	return r.stageSourceDeploymentManifest(p0, p1, p2, p3, p4, p5)
}

// SourceRefManifestStaged is the staged manifest a rollback undoes.
type SourceRefManifestStaged = sourceRefManifestStaged

func (staged sourceRefManifestStaged) BuildContext(ctx context.Context) context.Context {
	return staged.buildContext(ctx)
}

// PlanWorkloadReleaseCommand exposes the dry-run's release command for a
// project workload, read from the scan directory.
func PlanWorkloadReleaseCommand(scanDir string, workloads []reposcan.Workload, workload reposcan.Workload, releasePhaseOff bool) (string, string, string) {
	s := &server{releasePhaseOff: releasePhaseOff}
	return s.planWorkloadReleaseCommand(scanDir, workloads, workload)
}

// ValidateAlertFailureFilter exposes the ADR-045 amendment 1 filter check.
func ValidateAlertFailureFilter(ctx context.Context, store interface {
	JobGetByName(ctx context.Context, accountID, name string) (state.Job, error)
	CronByID(ctx context.Context, id string) (state.Cron, error)
}, rule state.AlertRule, lookup bool) *api.Problem {
	return validateAlertFailureFilter(ctx, store, rule, lookup)
}

var GenericInboundWebhookTimestampProblem = genericInboundWebhookTimestampProblem
var ValidateInboundWebhookDeliveryPath = validateInboundWebhookDeliveryPath

var OverriddenEnvKeyProblem = overriddenEnvKeyProblem

// RunReleaseRouteCheckPass drives the normal verification workers with an
// isolated serving probe for FastAPI integration tests.
func (s *server) RunReleaseRouteCheckPass(ctx context.Context, probe func(context.Context, string, string, string) (routeprobe.ServingResult, error)) {
	previous := s.servingPromotionProbe
	s.servingPromotionProbe = probe
	defer func() { s.servingPromotionProbe = previous }()
	s.runPromotionCheckPass(ctx, s.store.(state.PromotionCheckStore))
	s.runRollbackCheckPass(ctx, s.store.(state.RollbackCheckStore))
}

func (s *server) RunRolloutInvestigationPass(ctx context.Context) {
	s.runRolloutInvestigationPass(ctx, s.store.(state.ComparisonRolloutInvestigationStore))
}

// SetPromotionWriterRehearsalForTest enables the real writer preview gate in HTTP tests.
func (s *server) SetPromotionWriterRehearsalForTest(store *managedpg.MigrationRehearsalStore, rollout managedpg.Rollout) {
	s.postgresRehearsals = store
	s.postgresRehearsalRollout = rollout
}

var RequestEventsForTest = requestEvents

// Redis exec task redaction for read-only keys (prod hunt 2026-12-05).
var RedactRedisTaskForReader = redactRedisTaskForReader

// InlineDockerfileProblem exposes the inline Dockerfile accept check (ADR-20261207190000).
var InlineDockerfileProblem = inlineDockerfileProblem

// ScanForAppStatefulShapeAtRoot exposes the app-aware accept-time stateless check (ADR-20261207190000).
var ScanForAppStatefulShapeAtRoot = scanForAppStatefulShapeAtRoot

// ResolveSourceDockerfileBuildOptions returns the Dockerfile path and options
// resolveSourceDockerfileBuild picks for a source without a gregale.yaml.
func ResolveSourceDockerfileBuildOptions(sourcePath string, app state.App) (string, *api.DockerfileBuildOptions, bool, *api.Problem) {
	build, ok, problem := resolveSourceDockerfileBuild(sourcePath, app.RootDir, app, nil)
	return build.path, build.options, ok, problem
}

// SetAnalyticsArchiveForTest points the analytics cold tier at objects
// (ADR 20261208165344).
func (s *server) SetAnalyticsArchiveForTest(objects analyticsarchive.Objects) {
	s.analyticsArchive = objects
}

// RunAnalyticsArchivePass runs one analytics archive pass at now.
func RunAnalyticsArchivePass(s *server, now time.Time) {
	s.runAnalyticsArchivePass(context.Background(), now, nil, &analyticsarchive.RunState{})
}

// WithJobPrefixMetrics counts prefix listings and task requests on reg
// (ADR-20261215090000).
func (r *server) WithJobPrefixMetrics(reg prometheus.Registerer) {
	r.jobPrefixMetrics = newJobPrefixMetrics(reg, "apid")
}

// Prefix task request results (ADR-20261215090000).
var (
	JobPrefixFailureResult = jobPrefixFailureResult
)

// JobPrefixListingRetry reports whether a listing error is retried (not
// terminal) and the result its attempt counts as.
func JobPrefixListingRetry(err error) (bool, string) {
	var terminal errJobPrefixTerminal
	return !errors.As(jobPrefixSelectError(err), &terminal), jobPrefixRetryResult(err, "retrying")
}

// JobPrefixIssueResultFor writes the credential problem for err, as the
// runtime handlers do, and names its result.
func JobPrefixIssueResultFor(r *http.Request, err error) string {
	return jobPrefixIssueResult(r, err, jobPrefixCredentialProblem(httptest.NewRecorder(), err))
}

// Workload credential metrics (ADR-20261210085843).
var WorkloadCredentialResult = workloadCredentialResult

func RecordWorkloadCredential(reg prometheus.Registerer, grant, result string) {
	newWorkloadCredentialMetrics(reg, "apid").record(grant, result)
}

// Amendment 1 of ADR-20261210085843: caller checks and canceled requests.
var (
	WorkloadStoreFailed         = workloadStoreFailed
	WorkloadCallerResult        = workloadCallerResult
	WorkloadCredentialResultFor = workloadCredentialResultFor
)

// DigestMailHarness is a server over store with a recording mailer and no
// internal mail outbox, the production shape for account_digest_mail.go.
func DigestMailHarness(store state.Store) (*server, *recordingMailer) {
	mailer := &recordingMailer{}
	srv := newServerWithDeps(store, slog.New(slog.NewTextHandler(io.Discard, nil)),
		"example.com", noopNotifier{}, "", mailer, nil, nil, nil, 0, "")
	return srv, mailer
}

// NoticeSecretRotationDue runs the digest sweep's notify hook.
func (s *server) NoticeSecretRotationDue(ctx context.Context, recipient string, notice secretrotation.DigestNotice) error {
	return s.noticeSecretRotationDue(ctx, recipient, notice)
}

// SetSendErr makes every later send fail with err.
func (m *recordingMailer) SetSendErr(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sendErr = err
}

// SubjectKeySealer is apid's customer-user digest key sealer (ADR-20261209093623).
var SubjectKeySealer state.SubjectKeySealer = subjectKeySealer{}

// RefuseCheckpointDirectOnlyPostgresLoginsForTest runs the checkpoint path's
// refusal of migration logins (ADR-590 amendment 2026-12-15).
func (s *server) RefuseCheckpointDirectOnlyPostgresLoginsForTest(ctx context.Context, op state.ProjectEnvironmentCloneOperation) error {
	return s.refuseCheckpointDirectOnlyPostgresLogins(ctx, op)
}

// ErrCloneCheckpointUnavailable is the checkpoint path's refusal.
var ErrCloneCheckpointUnavailable = errCloneCheckpointUnavailable

// CloneCoordinatorErrorCode is the stable failure category a clone records.
var CloneCoordinatorErrorCode = cloneCoordinatorErrorCode

// DirectCloneFailure is the failure code a directly compensable clone ends
// with, or "" while it may still finish.
var DirectCloneFailure = directCloneFailure

// CloneDatabaseRefusal wraps a restore refusal as the clone worker does.
var CloneDatabaseRefusal = cloneDatabaseRefusal

// ManagedPostgresNoticeMailHarness is DigestMailHarness with a notice mail
// linker, and managed_postgres_notice_email_enabled on when enabled.
func ManagedPostgresNoticeMailHarness(t *testing.T, store state.Store, linker managedpostgres.NoticeMailLinker, enabled bool) (*server, *recordingMailer) {
	t.Helper()
	srv, mailer := DigestMailHarness(store)
	srv.managedPostgresNoticeLinker = linker
	srv.runtimeConfig = newRuntimeConfigManager(nil)
	if err := srv.runtimeConfig.apply(runtimeConfigManagedPostgresNoticeEmail, json.RawMessage(strconv.FormatBool(enabled))); err != nil {
		t.Fatal(err)
	}
	return srv, mailer
}

// NoticeManagedPostgresCap runs the cap sweep's notify hook.
func (s *server) NoticeManagedPostgresCap(ctx context.Context, event managedpostgres.CapEvent) error {
	return s.noticeManagedPostgresCap(ctx, event)
}

// NoticeManagedPostgresRestoreSlot runs the restore slot sweep's notify hook.
func (s *server) NoticeManagedPostgresRestoreSlot(ctx context.Context, notice managedpostgres.RestoreSlotNotice) error {
	return s.noticeManagedPostgresRestoreSlot(ctx, notice)
}

// NoticeManagedPostgresPlanExcess runs the plan excess sweep's notify hook.
func (s *server) NoticeManagedPostgresPlanExcess(ctx context.Context, notice managedpostgres.PlanExcessNotice) error {
	return s.noticeManagedPostgresPlanExcess(ctx, notice)
}

// ValidateSandboxRunningBillingModeForTest checks a sandbox_running_billing_mode
// value (ADR-20261214155209 amendment 1).
func ValidateSandboxRunningBillingModeForTest(value json.RawMessage) error {
	return validateSandboxRunningBillingMode(value)
}

// CapabilitiesWithSandboxSwitches runs GET /v1/capabilities for a Pro
// account with apid's persistent-session, checkpoint and named-volume
// switches set (ADR-20261209094558).
func CapabilitiesWithSandboxSwitches(persistent, checkpoints, volumes, tools bool) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	s := &server{sandboxAPI: &sandboxes.Handler{Persistent: persistent, Checkpoints: checkpoints, NamedVolumes: volumes, Tools: tools}}
	s.getCapabilities(recorder, httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil), state.Account{Plan: api.PlanPro})
	return recorder
}

// CapabilitiesWithCodeInterpreterImage answers GET /v1/capabilities for a
// Pro account with apid's FAAS_SANDBOX_CODE_INTERPRETER_IMAGE as given.
func CapabilitiesWithCodeInterpreterImage(image string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	s := &server{sandboxAPI: &sandboxes.Handler{CodeInterpreterImage: image}}
	s.getCapabilities(recorder, httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil), state.Account{Plan: api.PlanPro})
	return recorder
}

// CapabilitiesWithUbuntu answers GET /v1/capabilities for a Pro account with
// apid's FAAS_SANDBOX_UBUNTU_IMAGE and FAAS_SANDBOX_UBUNTU_BASE as given.
func CapabilitiesWithUbuntu(image string, base bool) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	s := &server{sandboxAPI: &sandboxes.Handler{UbuntuImage: image, UbuntuBase: base}}
	s.getCapabilities(recorder, httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil), state.Account{Plan: api.PlanPro})
	return recorder
}

// CapabilitiesWithPrivateNetworking answers GET /v1/capabilities for a Pro
// account with apid's FAAS_SANDBOX_PRIVATE_APPS, _CALLERS and _GROUPS as given.
func CapabilitiesWithPrivateNetworking(apps, callers, groups bool) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	s := &server{sandboxAPI: &sandboxes.Handler{PrivateApps: apps, PrivateCallers: callers, PrivateGroups: groups}}
	s.getCapabilities(recorder, httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil), state.Account{Plan: api.PlanPro})
	return recorder
}

// CapabilitiesWithDesktopRuns answers GET /v1/capabilities for a Pro
// account with apid's FAAS_SANDBOX_DESKTOP_RUNS switch as given.
func CapabilitiesWithDesktopRuns(on bool) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	s := &server{sandboxAPI: &sandboxes.Handler{DesktopRuns: on}}
	s.getCapabilities(recorder, httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil), state.Account{Plan: api.PlanPro})
	return recorder
}

// CapabilitiesWithBrowserRuns answers GET /v1/capabilities for a Pro
// account with apid's FAAS_SANDBOX_BROWSER_RUNS switch as given.
func CapabilitiesWithBrowserRuns(on bool) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	s := &server{sandboxAPI: &sandboxes.Handler{BrowserRuns: on}}
	s.getCapabilities(recorder, httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil), state.Account{Plan: api.PlanPro})
	return recorder
}

// Sandbox running-time billing, slice 2 (ADR-20261214155209 amendment 1).
const (
	RuntimeConfigSandboxRunningBillingModeKey     = runtimeConfigSandboxRunningBillingMode
	RuntimeConfigSandboxRunningBillingLiveDateKey = runtimeConfigSandboxRunningBillingLiveDate
)

// ValidateSandboxRunningBillingLiveDateForTest checks a live date value.
func ValidateSandboxRunningBillingLiveDateForTest(value json.RawMessage) error {
	return validateSandboxRunningBillingLiveDate(value)
}

// SandboxSpendCapReachedForTest runs the sandbox spend cap gate.
func (s *server) SandboxSpendCapReachedForTest(ctx context.Context, acct state.Account) *api.Problem {
	return s.sandboxSpendCapReached(ctx, acct)
}

// SetSandboxBillingForTest swaps the sandbox billing store.
func (s *server) SetSandboxBillingForTest(st sandboxBillingStore) { s.sandboxBilling = st }

// SandboxUsageChargeForTest prices a session's billed MB-seconds.
func (s *server) SandboxUsageChargeForTest(ctx context.Context, acct state.Account, mbSeconds int64) (api.SandboxUsageCharge, error) {
	return s.sandboxUsageCharge(ctx, acct, mbSeconds)
}

// MailSandboxRunningBillingNoticesForTest runs one notice pass.
func (s *server) MailSandboxRunningBillingNoticesForTest(ctx context.Context) {
	s.mailSandboxRunningBillingNotices(ctx)
}

// ResetSandboxNoticeClockForTest lets the next notice pass run at once.
func (s *server) ResetSandboxNoticeClockForTest() { s.sandboxNoticeAt.Store(0) }

// EnvironmentBranchDataStatusForTest is the data error a failed copy attempt
// leaves on a branch.
func EnvironmentBranchDataStatusForTest(err error, attempts int, failed bool) string {
	return environmentBranchDataStatus(err, attempts, failed)
}

// ErrEnvironmentBranchPreviewDatabaseLimitForTest is the preview database
// limit a branch copy reports at once.
var ErrEnvironmentBranchPreviewDatabaseLimitForTest = errEnvironmentBranchPreviewDatabaseLimit

// DirectLoopback exposes directLoopback, the capability gateway's exemption
// from the run-call routes' rate limit.
var DirectLoopback = directLoopback

// TenantConnectionRoutesForTest are the two kinds of API route, past the key.
func (s *server) TenantConnectionRoutesForTest() (use, end http.HandlerFunc) {
	serve := func(route accountHandler) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { route(w, r, state.Account{}) }
	}
	answer := func(_ *tenantconnections.Handler, w http.ResponseWriter, _ *http.Request, _ state.Account) {
		w.WriteHeader(http.StatusOK)
	}
	return serve(s.tenantConnectionRoute(answer)), serve(s.tenantConnectionEndRoute(answer))
}

// ConfigureTenantConnectionPagesForTest mounts the connection pages on store.
func (s *server) ConfigureTenantConnectionPagesForTest(store tenantconnections.Store, on bool) {
	s.tenantConnections = &tenantconnections.Handler{Store: store, Origin: "https://api.gregale.dev", Log: s.log}
	s.agentAPI = &agents.Handler{ConnectionsEnabled: on}
}

// ConfigureAgentStoreForTest serves the hosted agent routes from store.
func (s *server) ConfigureAgentStoreForTest(store agents.Store) {
	s.agentAPI = &agents.Handler{Store: store, Audit: func(context.Context, string, string, map[string]any) {}}
}

// RestartSecretSyncTargetForTest restarts what reads a shared sync target.
func (s *server) RestartSecretSyncTargetForTest(ctx context.Context, owner state.Account, sync state.SecretSync) error {
	return secretSyncHost{s}.RestartShared(ctx, owner, sync)
}

// ValidateSpareInstancesForTest exposes the spare_instances check (ADR-20261225153000).
var ValidateSpareInstancesForTest = validateSpareInstances

// LocalSpansWriterTarget exposes localSpansWriterTarget.
var LocalSpansWriterTarget = localSpansWriterTarget

// BrowserRunCaller is ctx for a stored key's browser run
// (ADR-20261226110000 §3).
func BrowserRunCaller(ctx context.Context, store state.Store, accountID, keyID string) (context.Context, error) {
	return (&server{store: store}).browserRunCaller(ctx, accountID, keyID)
}

// NewPromptRepositoryForTest opens prompt-fix pull requests on fakes
// (ADR-20261227160000 §3).
func NewPromptRepositoryForTest(bindings interface {
	GitHubBindingForApp(ctx context.Context, appID string) (state.GitHubBinding, error)
}, head func(context.Context, string, int64, string, string) (string, bool, error),
	read func(context.Context, string, int64, string, string, int64) (io.ReadCloser, func() bool, error), open githubdgrpc.AgentResultService) agents.PromptRepository {
	return &promptRepository{bindings: bindings, head: head, read: read, open: open}
}

// WithWebAgentsForTest returns the fixture with agents for websites, over its
// database. As in production they are set up before the routes, which they call.
func (e pgHandlerEnv) WithWebAgentsForTest() pgHandlerEnv {
	e.s.configureWebAgents(e.pool)
	e.h = e.s.handler()
	return e
}

// BindFirstDeployRepositoryForTest: what a deploy into an existing project does
// with the repository it names.
var BindFirstDeployRepositoryForTest = (*server).bindFirstDeployRepository

// DashboardRecoveryRoute: the dashboard pages an inactive account may use.
var DashboardRecoveryRoute = dashboardRecoveryRoute
