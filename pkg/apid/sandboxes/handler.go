// Package sandboxes serves the control-plane routes of sandbox sessions
// (ADR-20261027090013 §3): create, list, read, change and close. apid stores
// intents only; agentd claims a queued session and owns every later
// transition (ADR-20261027090014). Creating or reading a live session returns
// a fresh session token for the data plane. The routes belong to the internal
// agents capability and answer like unregistered routes to every account it
// is not released to.
package sandboxes

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/resourcelabels"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/labels"
	"github.com/onebox-faas/faas/pkg/sandboxbucket"
	"github.com/onebox-faas/faas/pkg/sandboxconnector"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// Store is the state the handlers need; *agentstore.Store implements it.
type Store interface {
	CreateSandbox(ctx context.Context, a agentstore.SandboxAdmission) (agentstore.Sandbox, error)
	SandboxCLIAppGrantsEnabled(ctx context.Context) (bool, error)
	Sandbox(ctx context.Context, accountID, id string) (agentstore.Sandbox, error)
	Sandboxes(ctx context.Context, accountID string, f agentstore.SandboxFilter) ([]agentstore.Sandbox, error)
	UpdateSandboxTimeouts(ctx context.Context, accountID, id string, idleTimeoutSec, lifetimeSec int, expiresAt time.Time) (agentstore.Sandbox, error)
	SetSandboxPausedRetention(ctx context.Context, accountID, id string, seconds int64, planRetention time.Duration) (agentstore.Sandbox, error)
	CloseSandbox(ctx context.Context, accountID, id string) (agentstore.Sandbox, error)
	OpenSandboxNamed(ctx context.Context, accountID, name string) (agentstore.Sandbox, error)
	PauseSandbox(ctx context.Context, accountID, id string) (agentstore.Sandbox, error)
	PauseSandboxFilesystem(ctx context.Context, accountID, id string) (agentstore.Sandbox, error)
	ResumeSandbox(ctx context.Context, accountID, id string) (agentstore.Sandbox, error)
	ResumeSandboxAccepting(ctx context.Context, accountID, id string) (agentstore.Sandbox, error)
	GrowPausedSandboxVolume(ctx context.Context, accountID, id string, volumeGB int) (bool, error)
	ForkSandbox(ctx context.Context, a agentstore.SandboxForkAdmission) ([]agentstore.Sandbox, error)
	SandboxStorageHours(ctx context.Context, accountID string, from, to time.Time) ([]agentstore.SandboxStorageHour, error)
	SandboxSnapshot(ctx context.Context, accountID, id string) (agentstore.SandboxSnapshot, error)
	SandboxSnapshots(ctx context.Context, accountID string, f agentstore.SandboxSnapshotFilter) ([]agentstore.SandboxSnapshot, error)
	RequestSandboxSnapshotDelete(ctx context.Context, accountID, id string) error
	CancelSandboxSnapshot(ctx context.Context, accountID, id string) error
	ExposeSandboxPort(ctx context.Context, accountID, sandboxID string, port int, visibility string, allowedIPs *[]string, max int, releaseTCP bool, opts ...agentstore.PortOption) (agentstore.SandboxPort, error)
	ExposeSandboxTCPPort(ctx context.Context, accountID, sandboxID string, port int, visibility string, allowedIPs *[]string, max, tcpMax int, opts ...agentstore.PortOption) (agentstore.SandboxPort, error)
	SandboxPorts(ctx context.Context, accountID, sandboxID string) ([]agentstore.SandboxPort, error)
	UnexposeSandboxPort(ctx context.Context, accountID, sandboxID string, port int) error
}

// Handler serves the sandbox routes. Without a store or a token signer they
// answer capacity_unavailable. Now is time.Now unless set.
type Handler struct {
	SourceSnapshots   SandboxSourceStore
	WorkspaceCaptures WorkspaceCaptureStore
	Jobs              SandboxJobStore
	JobSecrets        *SandboxJobSecretService
	// JobTemplates is enabled after agentd and schedd honor pinned builds.
	JobTemplates bool
	// JobPullRequests admits triggers that run saved jobs on pull requests
	// (ADR-20261223224611).
	JobPullRequests bool
	// JobTriggerSecrets lets triggers with allow_secrets give a definition's
	// secrets to runs on named branches (ADR-20261223224611 amendment 12).
	JobTriggerSecrets bool
	// JobSchedulesAllowed reports whether the account may still use sandbox
	// jobs when a schedule is due. Nil allows every account.
	JobSchedulesAllowed func(state.Account) bool
	// JobFailureMail emails an account when a saved job starts to fail on a push
	// branch or on its schedule; nil sends nothing.
	JobFailureMail *JobFailureMail
	// JobPullRequest reads a pull request's current state from GitHub.
	JobPullRequest func(ctx context.Context, accountID string, installationID int64, repository string, number int64) (ci.PullRequestState, error)
	// JobSteps gates admission until all apid workers understand step progress.
	JobSteps          bool
	JobQueue          bool
	JobPipelines      bool
	JobWorkflowEvents SandboxWorkflowEvents
	JobApp            func(context.Context, string) (state.App, error)
	// JobWorkflows starts and cancels the pipelines of triggers with a workflow.
	JobWorkflows JobWorkflowRuns
	// JobWorkflowsEnabled reports whether this control plane executes workflows.
	JobWorkflowsEnabled func() bool
	PipelineHead        func(context.Context, ci.GitHubBinding, string) (string, bool, error)
	PipelineChanges     ci.AutomationChangesResolver
	JobClient           *api.Client
	JobAccount          func(context.Context, string) (state.Account, error)
	// ToolAccounts resolves sandbox tool grantees and owner handles
	// (ADR-20261218142233 §7); nil turns grants off.
	ToolAccounts ToolAccountStore
	// ToolStatementExports exports sandbox tool statements to the owner's
	// billing provider (ADR-20261218142233 §9); nil turns invoicing off.
	ToolStatementExports ToolStatementExports
	// ToolMetrics counts sandbox tool publishes and calls; nil records
	// nothing.
	ToolMetrics *ToolMetrics
	// PersistJobWorkspace uses the private compute gateway for job archives.
	PersistJobWorkspace func(context.Context, string, string, string, string) (api.PersistSandboxWorkspaceResponse, error)
	// OpenCheckout and PublishCheckout import source from a connected GitHub
	// installation into the account's workspace using its sandbox token.
	OpenCheckout     func(context.Context, state.Account, api.SandboxCheckoutRequest, int64) (CheckoutArchive, *api.Problem)
	CheckJobCheckout func(context.Context, state.Account, api.SandboxCheckoutRequest) (api.SandboxCheckoutRequest, *api.Problem)
	// TriggerRepository resolves a repository the account can read to GitHub's
	// spelling, its installation and GitHub's repository ID.
	TriggerRepository func(context.Context, state.Account, api.SandboxCheckoutRequest) (api.SandboxCheckoutRequest, int64, *api.Problem)
	// BranchProtection reports whether GitHub protects a branch of an account's
	// repository, and whether the branch exists.
	BranchProtection func(ctx context.Context, account string, installation int64, repository, branch string) (protected, found bool, err error)
	PublishCheckout  func(context.Context, string, string, string, io.Reader) error
	Store            Store
	Tokens           *sandboxtoken.Issuer
	Audit            func(ctx context.Context, action, accountID string, fields map[string]any)
	// BudgetExhausted refuses a new session for a calling agent key already
	// at its monthly budget (ADR-20261209153953 §4); nil checks nothing.
	BudgetExhausted func(ctx context.Context, acct state.Account) *api.Problem
	// SpendCapReached refuses resuming a paused session for an account at
	// its monthly spend cap (ADR-20261214155209 amendment 4); nil checks
	// nothing. BudgetExhausted refuses a new session at the cap.
	SpendCapReached func(ctx context.Context, acct state.Account) *api.Problem
	// CreatorCaps returns the open-session caps a session the calling key
	// starts counts against (ADR-20261213183141 §1–§2); nil caps nothing.
	CreatorCaps func(ctx context.Context, acct state.Account) (agentstore.CreatorCaps, *api.Problem)
	// UsageCharge prices a session's billable MB-seconds against the
	// account's month (ADR-20261214155209 amendment 1); nil prices it all
	// at the overage rate, unbilled.
	UsageCharge func(ctx context.Context, acct state.Account, mbSeconds int64) (api.SandboxUsageCharge, error)
	Log         *slog.Logger
	Now         func() time.Time
	// PreviewDomain is FAAS_SANDBOX_PREVIEW_DOMAIN: preview hosts are
	// <port>-<sandbox id>.<domain>. Without it the port routes answer
	// sandbox_previews_off.
	PreviewDomain string
	// TCPHost is FAAS_SANDBOX_TCP_HOST: the edge host public sandbox TCP
	// ports listen on (ADR-20261027090013 item 17). Without it tcp: true is
	// sandbox_unsupported.
	TCPHost string
	// EnsureImage gets or creates the image-run runner job caching a
	// seller image and returns its ID and the normalized reference. Nil
	// makes image sessions sandbox_unsupported.
	EnsureImage func(ctx context.Context, acct state.Account, src api.SandboxImageSource) (jobID, ref string, prob *api.Problem)
	// TemplateApps creates and deletes sandbox templates' build apps.
	TemplateApps TemplateApps
	// Channels reads the account's notification channels, which CAPTCHA
	// alerts bind to (ADR-20261202083459 §3).
	Channels ChannelLister
	// Orgs resolves an organization and the caller's membership for its
	// browser profiles (ADR-20261203195815 §2); nil refuses them.
	Orgs OrgProfileOrgs
	// OrgAudit records organization authorization denials (authz.denied).
	OrgAudit authz.AuditEmitter
	// Browser is FAAS_SANDBOX_BROWSER: it admits browser: true
	// (ADR-20261116182615 §1). Off, browser is sandbox_unsupported.
	Browser bool
	// Docker is FAAS_SANDBOX_DOCKER: it admits docker: true
	// (ADR-20261207161113 §1). Off, docker is sandbox_unsupported.
	Docker bool
	// PrivateApps is FAAS_SANDBOX_PRIVATE_APPS and PrivateGroups is
	// FAAS_SANDBOX_PRIVATE_GROUPS: they admit private.apps and private.group
	// (ADR-20261223130000 §5).
	PrivateApps, PrivateGroups bool
	// BucketMounts is FAAS_SANDBOX_BUCKET_MOUNTS: sessions may read the
	// account's buckets as folders (ADR-20261231182920 §9).
	BucketMounts bool
	// IssueBucketCredential makes a short-lived credential for a folder.
	IssueBucketCredential func(ctx context.Context, g agentstore.SandboxBucketGrant) (sandboxbucket.Credential, error)
	// MCP is FAAS_SANDBOX_MCP: sessions may name the account's MCP servers
	// (ADR-20261231093237).
	MCP bool
	// Connectors is FAAS_SANDBOX_CONNECTORS: sessions may reach services of the
	// account's own network through a connector (ADR-20261226073706).
	// ConnectorStatus asks bridged which connectors run.
	Connectors      bool
	ConnectorStatus func(ctx context.Context, accountID string) (map[string]sandboxconnector.Status, error)
	// PrivateCallers, PrivateOrgApps and PrivateTenants are
	// FAAS_SANDBOX_PRIVATE_CALLERS, _ORG_APPS and _TENANTS: they admit
	// private.callers, organizations' apps in private access, and private
	// access to and from apps in a platform tenant's session
	// (ADR-20261225075804 §5).
	PrivateCallers, PrivateOrgApps, PrivateTenants bool
	// ReadableOrgApp returns the id of the organization app slug names when
	// the account may read it, empty when there is none.
	ReadableOrgApp func(ctx context.Context, accountID, slug string) (string, error)
	// BrowserActions is FAAS_SANDBOX_BROWSER_ACTIONS_API: the HTTP browser
	// actions routes (ADR-20261128180713 §3), once vmmd, schedd and agentd
	// carry the new kinds. Off, they are sandbox_unsupported.
	BrowserActions bool
	// BrowserExtract is FAAS_SANDBOX_BROWSER_EXTRACT: the extract action
	// (ADR-20261210083758 §7), once outboundd runs its extraction worker.
	// Off, extract is sandbox_extract_unavailable.
	BrowserExtract bool
	// DesktopRuns is FAAS_SANDBOX_DESKTOP_RUNS: hosted computer-use runs on
	// desktop sessions (ADR-20261215080439 §10).
	DesktopRuns bool
	// DesktopRunFiles is FAAS_SANDBOX_DESKTOP_RUN_FILES: a one-call desktop
	// run keeps the files in its output folder (amendment 8).
	DesktopRunFiles bool
	// BrowserRuns is FAAS_SANDBOX_BROWSER_RUNS: hosted runs on browser
	// sessions (ADR-20261223230500 §9).
	BrowserRuns bool
	// BrowserRecipes is FAAS_SANDBOX_BROWSER_RECIPES: browser runs saved and
	// repeated (ADR-20261226090000 §6). It needs BrowserRuns.
	BrowserRecipes bool
	// BrowserBatches is FAAS_SANDBOX_BROWSER_BATCHES: batches and schedules of
	// one-call browser runs (ADR-20261226110000 §6). It needs BrowserRuns.
	BrowserBatches bool
	// BrowserRunsAllowed reports whether the account may still use browser
	// runs when one of a batch or schedule is due. Nil allows every account.
	BrowserRunsAllowed func(state.Account) bool
	// DesktopBatches is FAAS_SANDBOX_DESKTOP_BATCHES: batches and schedules of
	// one-call desktop runs (ADR-20261215080439 amendment 10). It needs
	// DesktopRuns.
	DesktopBatches bool
	// DesktopRunsAllowed is BrowserRunsAllowed for desktop runs.
	DesktopRunsAllowed func(state.Account) bool
	// BrowserRunCaller is ctx for a request by the stored API key keyID of
	// keyAccountID, or ErrBrowserRunKeyEnded once the key may not start runs.
	BrowserRunCaller func(ctx context.Context, keyAccountID, keyID string) (context.Context, error)
	// BrowserFormActions is FAAS_SANDBOX_BROWSER_FORM_ACTIONS: drag, check,
	// CSS selectors, click buttons and counts, and the selector and
	// network_idle waits (ADR-20261211201414 §8), once vmmd and the agent
	// base image carry them. Off, they are
	// sandbox_browser_form_actions_unavailable.
	BrowserFormActions bool
	// BrowserHelp is FAAS_SANDBOX_BROWSER_HELP: request_help, which asks the
	// account holder to help in the live view (ADR-20261202083459 amendment
	// 1), once meterd, agentd, schedd and vmmd carry it. It needs
	// BrowserLive; off, it is sandbox_browser_help_unavailable.
	BrowserHelp bool
	// BrowserTypeSecret is FAAS_SANDBOX_BROWSER_TYPE_SECRET: type_secret and
	// typed credentials on browser sessions (ADR-20261202083459 amendment
	// 2), once vmmd and the agent base image carry them. It needs
	// Credentials.
	BrowserTypeSecret bool
	// BrowserRequestRules is FAAS_SANDBOX_BROWSER_REQUEST_RULES: request
	// rules on create and the request-rules route (ADR-20261214102716 §8),
	// once vmmd and the agent base image carry them. Off, they are
	// sandbox_browser_request_rules_unavailable.
	BrowserRequestRules bool
	// BrowserSigning is FAAS_SANDBOX_BROWSER_SIGNING: signed_requests on
	// create (ADR-20261226130000), once schedd, vmmd and the agent base image
	// carry it and the key directory is served. Off, it is
	// sandbox_browser_signing_unavailable.
	BrowserSigning bool
	// BrowserLive is FAAS_SANDBOX_BROWSER_LIVE: the live view route
	// (ADR-20261128180713 §1), once vmmd starts the browser with its live
	// server and gateways name the preview mode. Off, it is
	// sandbox_unsupported.
	BrowserLive bool
	// BrowserProfiles is FAAS_SANDBOX_BROWSER_PROFILES: browser_profile at
	// create and the profile routes (ADR-20261128180713 §2), once vmmd
	// loads and saves profiles and agentd reserves their saves. Off, they
	// are sandbox_unsupported.
	BrowserProfiles bool
	// DesktopProfiles is FAAS_SANDBOX_DESKTOP_PROFILES: desktop_profile at
	// create and the /v1/desktop-profiles routes (ADR-20261124075005
	// amendment 10), once the desktop image, vmmd and agentd load and save
	// them. Off, they are sandbox_unsupported.
	DesktopProfiles bool
	// BrowserRecording is FAAS_SANDBOX_BROWSER_RECORDING: record at create
	// and the recording routes (ADR-20261201081510), once vmmd uploads
	// recordings and agentd reserves their segments. Off, they are
	// sandbox_unsupported.
	BrowserRecording bool
	// RecordingKeys makes and opens the recordings' keys (amendment 1).
	RecordingKeys RecordingKeys
	// WebNetwork is FAAS_SANDBOX_WEB_NETWORK: it admits network.mode web
	// (ADR-20261112121456 §6). Off, web is sandbox_unsupported.
	WebNetwork bool
	// StaticEgress reads the sandbox static egress inventory
	// (ADR-20261220090000 §2); nil refuses network.static_egress.
	StaticEgress state.SandboxStaticEgressStore
	// DedicatedEgress is FAAS_SANDBOX_DEDICATED_EGRESS: it admits
	// network.static_egress "dedicated" (ADR-20261220090000 §1).
	DedicatedEgress bool
	// PreviewAllowlist is FAAS_SANDBOX_PREVIEW_ALLOWLIST: it admits a
	// non-empty allowed_ips on a port (ADR-20261224140700 §6), once every
	// gateway enforces it. Off, it is sandbox_unsupported.
	PreviewAllowlist bool
	// NetworkPolicies is FAAS_SANDBOX_NETWORK_POLICIES: it admits named
	// network policies (ADR-20261230143000). They need EgressPolicy, and
	// NetworkUpdate for edits to reach running sessions.
	NetworkPolicies bool
	// PreviewDomains wires previews on customers' own domains
	// (ADR-20261225220552).
	PreviewDomains PreviewDomainOptions
	// Persistent is FAAS_SANDBOX_PERSISTENT: it admits kind persistent and
	// the pause and resume routes (ADR-20261122132055), once agentd, schedd
	// and vmmd serve them. Off, they are sandbox_unsupported.
	Persistent bool
	// KeepAwake is FAAS_SANDBOX_KEEP_AWAKE: session tokens allow keep_awake
	// commands (ADR-20261227143703 amendment 1).
	KeepAwake bool
	// FilesystemPause is FAAS_SANDBOX_FILESYSTEM_PAUSE: a pause may keep the
	// disk alone (ADR-20261224185300). Off, mode filesystem is
	// sandbox_unsupported.
	FilesystemPause bool
	// PausedRetention is FAAS_SANDBOX_PAUSED_RETENTION: a persistent session
	// may set how long it stays paused (ADR-20261227171500). Off,
	// paused_retention_s is sandbox_unsupported.
	PausedRetention bool
	// StorageBilling reports whether paused storage is billed now; nil is
	// not billed (ADR-20261122132055 §8 amendment 2).
	StorageBilling interface{ Billable() bool }
	// Checkpoints is FAAS_SANDBOX_CHECKPOINTS: the checkpoint routes and
	// create {checkpoint} (ADR-20261209094558 §1), once agentd and vmmd
	// serve them. They need Persistent too. Off, they are
	// sandbox_unsupported.
	Checkpoints bool
	// NamedVolumes is FAAS_SANDBOX_NAMED_VOLUMES: the volume routes and
	// create {volumes} (ADR-20261209094558 §2), once agentd and vmmd mount
	// them. They need Persistent too. Off, they are sandbox_unsupported.
	NamedVolumes bool
	// ForkWrittenVolumes is FAAS_SANDBOX_FORK_WRITTEN_VOLUMES: a session
	// that writes named volumes can be forked, each fork with private copies
	// (ADR-20261227150000 §4). Set only after agentd, schedd and every
	// compute node's vmmd know them.
	ForkWrittenVolumes bool
	// Tools is FAAS_SANDBOX_TOOLS: the sandbox tool routes and their
	// publish worker (ADR-20261218142233), once agentd, schedd and vmmd boot
	// a checkpoint's disk only. They need Checkpoints too. Off, they are
	// sandbox_unsupported.
	Tools bool
	// CapabilityOn decides a product capability's flag for an account
	// (ADR-20261023115741); nil decides on. POST /v1/sandboxes belongs to
	// the agents capability, so a create from a checkpoint or with named
	// volumes asks it for sandbox-checkpoints or sandbox-named-volumes, and
	// presets code-interpreter and ubuntu for sandbox-code-interpreter and
	// sandbox-ubuntu. private.apps, callers and group ask it for
	// sandbox-private-networking.
	CapabilityOn func(r *http.Request, acct state.Account, capability string) bool
	// SDKArchive is the signed release's sandbox-sdk.tar beside apid: the
	// SDK package files GET /v1/sandbox-sdk serves. Missing, the routes
	// answer sandbox_unsupported.
	SDKArchive string
	// CodeInterpreterImage is FAAS_SANDBOX_CODE_INTERPRETER_IMAGE: the
	// image preset code-interpreter boots (ADR-20261027090013 step 14).
	// Empty, the preset is sandbox_unsupported.
	CodeInterpreterImage string
	// UbuntuImage is FAAS_SANDBOX_UBUNTU_IMAGE: the image preset ubuntu
	// boots, the glibc sandbox computer (ADR-20261128180407). Empty, the
	// preset is sandbox_unsupported.
	UbuntuImage string
	// UbuntuBase is FAAS_SANDBOX_UBUNTU_BASE=1: preset ubuntu is a preset
	// session booting the platform Ubuntu base that agent-pool imaged
	// stages, ahead of UbuntuImage (ADR-20261128180407 amendment 2).
	UbuntuBase bool
	// Repair is FAAS_SANDBOX_REPAIR=1: hosted repair (GitHub repair
	// proposals and promotion repair patches) runs in Ubuntu repair
	// sandboxes. It needs the Ubuntu preset (UbuntuImage or UbuntuBase), so
	// the operator turns the preset on without launching repair.
	Repair bool
	// EphemeralShape returns the operator's sandbox_ephemeral_shape for a
	// plan (ADR-20261128180407 §3); nil or a disabled shape keeps today's
	// caps.
	EphemeralShape func(api.Plan) api.SandboxEphemeralShape
	// DesktopBase is FAAS_SANDBOX_DESKTOP_BASE=1: preset desktop is a preset
	// session booting the desktop base that agent-pool imaged stages
	// (ADR-20261124075005 amendment 2). Off, the preset is
	// sandbox_unsupported.
	DesktopBase bool
	// Files is the artifact store gregale_browser's screenshots are kept in
	// (ADR-20261117065818 §5); nil: they cannot be read from this host.
	Files storage.StorageBackend
	// EgressPolicy is FAAS_SANDBOX_EGRESS_POLICY: it admits web-mode domain
	// policies (ADR-20261117091026 §3). Off, a non-empty one is
	// sandbox_unsupported.
	EgressPolicy bool
	// NetworkUpdate is FAAS_SANDBOX_NETWORK_UPDATE: PATCH
	// /v1/sandboxes/{id}/network changes a running session's network
	// (ADR-20261210094342 §7), on once vmmd, schedd and agentd carry it.
	NetworkUpdate bool
	// EgressAddressRules is FAAS_SANDBOX_EGRESS_ADDRESS_RULES: web-mode
	// rules with a port or an address range (ADR-20261211105334 §4), on
	// once vmmd, schedd and agentd enforce them.
	EgressAddressRules bool
	// TrafficLog is FAAS_SANDBOX_TRAFFIC_LOG: sessions' traffic logs can be
	// read (ADR-20261228185458), on once agentd keeps them.
	TrafficLog bool
	// EgressUDPRules is FAAS_SANDBOX_EGRESS_UDP_RULES: allow rules that open
	// one UDP port of one address (ADR-20261226104500), once every vmmd
	// renders them.
	EgressUDPRules bool
	// EgressIPv6 is FAAS_SANDBOX_EGRESS_IPV6: IPv6 ranges in those rules
	// (ADR-20261213134629 §7), on once nodes have IPv6 egress.
	EgressIPv6 bool
	// EgressProxies is FAAS_SANDBOX_EGRESS_PROXIES: customer egress
	// proxies (ADR-20261202083459 §1), on once vmmd, schedd and agentd
	// carry them. SealEgressProxy seals a proxy URL to the fleet recipient
	// under namespace; nil refuses registering one.
	EgressProxies   bool
	SealEgressProxy func(namespace string, plain []byte) ([]byte, error)
	// Telemetry is FAAS_SANDBOX_TELEMETRY: OpenTelemetry destinations
	// (ADR-20261226103000), on once meterd, agentd, schedd and vmmd carry
	// them. SealTelemetryHeaders seals a destination's headers to the
	// alerting domain; nil refuses headers. CheckTelemetryEgress refuses an
	// endpoint on a private address; nil skips the check, which delivery
	// makes again.
	Telemetry            bool
	SealTelemetryHeaders func(namespace string, plain []byte) ([]byte, error)
	CheckTelemetryEgress func(ctx context.Context, endpoint string) *api.Problem
	// Credentials is FAAS_SANDBOX_CREDENTIALS: brokered credentials
	// (ADR-20261208174206), on once agentproxyd, vmmd, schedd and agentd
	// carry them. SealCredentials seals a session's credentials to the
	// fleet recipient under namespace; SealGroupCredential has secretd seal
	// one secret group value the same way (nil refuses group sources).
	Credentials         bool
	SealCredentials     func(namespace string, plain []byte) ([]byte, error)
	SealGroupCredential GroupCredentialSealer
	// CredentialRules is FAAS_SANDBOX_CREDENTIAL_RULES: request rules and the
	// npm, model and forward uses (ADR-20261224200000), on with Credentials
	// once vmmd and agentproxyd carry them. ModelIntegration finds a model
	// credential's AI integration; nil refuses them.
	CredentialRules  bool
	ModelIntegration ModelIntegration
	// DockerRegistryCredentials is FAAS_SANDBOX_DOCKER_REGISTRY_CREDENTIALS:
	// a Docker session's project registry credentials (ADR-20261207161113
	// §12), on with Credentials once vmmd and guest-init write the Docker
	// config. SealRegistryCredential has secretd seal one; ResolveProject
	// finds the project.
	DockerRegistryCredentials bool
	SealRegistryCredential    RegistryCredentialSealer
	ResolveProject            ProjectResolver
	// TypeSecrets is FAAS_AGENT_DESKTOP_TYPE_SECRET: typed credentials and
	// the type_secret action on desktops (ADR-20261124075005 amendment 27).
	TypeSecrets bool
	// DesktopHelp is FAAS_AGENT_DESKTOP_HELP: the request_help action on
	// desktops (amendment 27 §1).
	DesktopHelp bool

	// VolumeFiles is FAAS_SANDBOX_VOLUME_FILES: rolling a named volume back,
	// and its files without a session (ADR-20261228053000), on with
	// NamedVolumes once agentd, schedd and vmmd carry them. It needs Files.
	VolumeFiles bool

	volumeReads volumeReads
	// volumeReceives counts the uploads being received.
	volumeReceives   volumeUses
	captureSlotsOnce sync.Once
	// creates paces each account's new sessions.
	creates      createPacer
	captureSlots chan struct{}

	// toolCallWake wakes an idle call worker for a call just queued.
	toolCallWakeOnce sync.Once
	toolCallWake     chan struct{}

	// implicitResumes throttles implicit resume requests per session.
	implicitResumes resumeThrottle
}

// platformImage turns a preset the platform serves from its own image into
// an image session of that image: code-interpreter, whose image carries the
// driver guest-init runs code with (ADR-20261027090013 step 14), and ubuntu,
// the glibc sandbox computer (ADR-20261128180407). Each is
// sandbox_unsupported until the operator names its published image and the
// account's flag for it is on. A repair sandbox (body.platform) is Gregale's
// own use of ubuntu and has its own switch, so it needs no flag.
func (h *Handler) platformImage(r *http.Request, acct state.Account, body *createBody) *api.Problem {
	ubuntuOn := body.platform || body.Preset == api.SandboxPresetUbuntu && h.capabilityOn(r, acct, ubuntuCapability)
	if body.Preset == api.SandboxPresetUbuntu && h.UbuntuBase && ubuntuOn {
		// The base is the preset's own drive0: no image run, and the
		// browser runs only on the agent base.
		if body.Image != "" || body.Template != "" || body.Pull != "" || body.RegistryAuth != nil || body.Browser {
			return api.ErrValidation("preset " + body.Preset + " takes no image, template, pull, registry_auth or browser")
		}
		return nil
	}
	var image, what string
	switch body.Preset {
	case api.SandboxPresetCodeInterpreter:
		image, what = h.CodeInterpreterImage, "the code interpreter"
		if !h.capabilityOn(r, acct, codeInterpreterCapability) {
			image = ""
		}
	case api.SandboxPresetUbuntu:
		image, what = h.UbuntuImage, "the Ubuntu sandbox"
		if !ubuntuOn {
			image = ""
		}
	default:
		return nil
	}
	switch {
	case image == "":
		return api.ErrSandboxUnsupported("preset", what+" is not available on this platform yet")
	case body.Image != "" || body.Template != "" || body.Pull != "" || body.RegistryAuth != nil || body.Browser:
		return api.ErrValidation("preset " + body.Preset + " takes no image, template, pull, registry_auth or browser")
	}
	body.Preset, body.Image = "", image
	return nil
}

// requestMaxBytes bounds a create or change request.
const requestMaxBytes = 16 << 10

// Create handles POST /v1/sandboxes.
func (h *Handler) Create(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	var body createBody
	if !httpkit.DecodeJSONLimit(w, r, &body, int64(api.SandboxCreateRequestMaxBytes)) {
		return
	}
	if prob := validName(body.CreateSandboxRequest); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if body.Checkpoint != "" {
		h.createFromCheckpoint(w, r, acct, body)
		return
	}
	if body.GetOrCreate && h.answerNamed(w, r, acct, body, body.Tenant) {
		return
	}
	admission, prob := h.createAdmission(r, acct, &body)
	if prob == nil {
		prob = h.createPace(acct, 1)
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	admission.Name = body.Name
	sb, err := h.Store.CreateSandbox(r.Context(), admission)
	if err != nil {
		h.unpace(acct, 1)
	}
	if errors.Is(err, agentstore.ErrSandboxNameTaken) {
		// Another create took the name after the lookup.
		if body.GetOrCreate && h.answerNamed(w, r, acct, body, body.Tenant) {
			return
		}
		api.WriteProblem(w, api.ErrSandboxNameTaken(body.Name))
		return
	}
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.create", err))
		return
	}
	h.audit(r.Context(), "sandbox.created", sb)
	httpkit.WriteJSON(w, http.StatusCreated, h.view(acct, sb, true))
}

// groupCredentialAccess is what using a secret group in a session needs
// (ADR-20261208174206 §4): what linking a group needs, the secrets:write
// scope (a dashboard session acts as admin). An organization's or an app's
// key is refused: organization groups need org.manage_secret_groups, which
// sessions do not check yet. A key bound to the caller's own personal
// organization is a personal key: POST /v1/keys binds every key it mints
// to it, so refusing any key with an organization refused them all.
func (h *Handler) groupCredentialAccess(r *http.Request) *api.Problem {
	acct, key, _ := middleware.AccountFromContext(r)
	if key == nil {
		return nil
	}
	personal := key.OrgID == ""
	if !personal && key.AppID == "" {
		var err error
		if personal, err = h.personalOrgKey(r.Context(), key.OrgID, acct.ID); err != nil {
			if h.Log != nil {
				h.Log.Error("sandbox group credentials: look up the key's organization", "key_id", key.ID, "org_id", key.OrgID, "err", err)
			}
			return api.ErrCapacity("could not check the key's organization; retry shortly")
		}
	}
	if key.AppID != "" || !personal {
		return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Secret groups unavailable to this key",
			"a session's secret group credentials need a personal API key; organization and app keys cannot use them yet")
	}
	if !slices.ContainsFunc(key.Scopes, func(s string) bool { return slices.Contains(api.ScopesSecretsWriteSurface, s) }) {
		return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Insufficient scope",
			"a session's secret group credentials need the secrets:write scope, as linking a group does")
	}
	return nil
}

// personalOrgKey reports whether orgID is accountID's personal organization.
// An organization that does not exist, or a store that cannot resolve one by
// ID, is not personal; any other lookup failure is returned, so a store
// outage is not answered as a permission refusal.
func (h *Handler) personalOrgKey(ctx context.Context, orgID, accountID string) (bool, error) {
	orgs, ok := h.Orgs.(middleware.OrgByIDResolver)
	if !ok {
		return false, nil
	}
	org, err := orgs.OrgByID(ctx, orgID)
	if errors.Is(err, state.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("look up organization %s: %w", orgID, err)
	}
	return org.Personal && org.PersonalOwnerAccountID != nil && *org.PersonalOwnerAccountID == accountID, nil
}

// sessionCreator names who creates a session for secretd's record of a
// group credential open (ADR-20261208174206 §4): the API key, else the
// account.
func sessionCreator(r *http.Request, acct state.Account) string {
	if _, key, _ := middleware.AccountFromContext(r); key != nil {
		return "key:" + key.ID
	}
	return "account:" + acct.ID
}

// createAdmission checks a create request and returns the session to admit:
// the platform image, the plan, then the seller image and the template.
func (h *Handler) createAdmission(r *http.Request, acct state.Account, body *createBody) (agentstore.SandboxAdmission, *api.Problem) {
	ctx := r.Context()
	if prob := h.platformImage(r, acct, body); prob != nil {
		return agentstore.SandboxAdmission{}, prob
	}
	if prob := h.desktop(body); prob != nil {
		return agentstore.SandboxAdmission{}, prob
	}
	if prob := h.privateOff(r, acct, body.Private); prob != nil {
		return agentstore.SandboxAdmission{}, prob
	}
	if len(body.Buckets) > 0 && !h.BucketMounts {
		return agentstore.SandboxAdmission{}, api.ErrSandboxBucketsDisabled()
	}
	admission, prob := h.admission(ctx, acct, *body)
	admission.AppReadAllowed = CanAccessLinkedApp(r, acct)
	if prob == nil && body.CLIApp != "" {
		if admission.TenantID != "" || !admission.AppReadAllowed {
			return agentstore.SandboxAdmission{}, linkedAppAccessDenied()
		}
		active, err := h.Store.SandboxCLIAppGrantsEnabled(ctx)
		if err != nil {
			return agentstore.SandboxAdmission{}, h.problem(acct, "sandbox.cli.activation", err)
		}
		if !active {
			return agentstore.SandboxAdmission{}, sandboxCLIAppGrantsDisabled()
		}
		admission.CLIApp = body.CLIApp
		if _, key, _ := middleware.AccountFromContext(r); key != nil {
			admission.CLIAppIssuerKeyID = key.ID
		}
	}
	if prob == nil {
		prob = h.identity(r, acct, body, &admission)
	}
	if prob == nil {
		prob = h.privateAccess(r, body.Private, &admission)
	}
	if prob == nil {
		prob = h.mcpAccess(r, acct, body.MCP, &admission)
	}
	if prob == nil {
		prob = bucketAccess(r, acct, body, &admission)
	}
	if prob == nil && body.Template != "" {
		prob = h.template(ctx, acct, body.Template, &admission)
	}
	// Credentials after every check but the image cache, which may evict
	// another image: secretd records each group value it seals, which a
	// request refused later should not leave behind.
	if prob == nil {
		caller := credentialCaller{By: sessionCreator(r, acct), Groups: h.groupCredentialAccess(r), Registry: body.RegistryCredentials}
		if body.RegistryCredentials != nil {
			caller.RegistryKey, caller.RegistryAccess = registryCredentialAccess(r)
		}
		prob = h.credentials(ctx, acct, body.Credentials, caller, &admission)
	}
	if prob == nil && body.Image != "" {
		prob = h.image(ctx, acct, api.SandboxImageSource{Image: body.Image, Pull: body.Pull, RegistryAuth: body.RegistryAuth}, &admission)
	}
	return admission, prob
}

// image caches a seller image for the session after every other check
// passed, since ensuring may evict another cached image.
func (h *Handler) image(ctx context.Context, acct state.Account, src api.SandboxImageSource, a *agentstore.SandboxAdmission) *api.Problem {
	if h.EnsureImage == nil {
		return api.ErrSandboxUnsupported("image", "seller images need image runs, which are off on this control-plane host; name a preset")
	}
	if src.Pull == api.ImageRunPullAlways {
		if a.CLIApp != "" || a.MCP != nil || a.Private != nil && len(a.Private.Apps)+len(a.Private.Callers)+len(a.Private.Connectors) > 0 || len(a.Buckets) > 0 {
			return protectedSandboxPullAlways()
		}
		if a.WorkspaceSnapshotID != "" {
			snapshot, err := h.Store.SandboxSnapshot(ctx, acct.ID, a.WorkspaceSnapshotID)
			if errors.Is(err, agentstore.ErrNotFound) {
				err = agentstore.ErrSnapshotUnavailable
			}
			if err != nil {
				return h.problem(acct, "sandbox.snapshot.restore", err)
			}
			if snapshot.RequiresAppRead {
				if !a.AppReadAllowed || !snapshot.UsableIn(a.TenantID) {
					return linkedAppAccessDenied()
				}
				return protectedSandboxPullAlways()
			}
		}
	}
	jobID, ref, prob := h.EnsureImage(ctx, acct, src)
	if prob != nil {
		return prob
	}
	a.ImageRef, a.ImageJobID = ref, jobID
	return nil
}

func protectedSandboxPullAlways() *api.Problem {
	return api.ErrSandboxUnsupported("pull", "refresh the registry image separately, then create the protected sandbox with the default pull policy")
}

// template boots the session from the newest build of the account's template.
func (h *Handler) template(ctx context.Context, acct state.Account, name string, a *agentstore.SandboxAdmission) *api.Problem {
	t, prob := h.readyTemplate(ctx, acct, name)
	if prob != nil {
		return prob
	}
	a.ImageRef, a.TemplateID = api.SandboxTemplateRefPrefix+name, t.ID
	a.TemplatePin = &agentstore.SandboxTemplatePin{RootfsKey: t.LiveRootfsKey, SandboxTemplateSpec: t.SandboxTemplateSpec}
	return nil
}

// readyTemplate resolves the account's newest available build.
func (h *Handler) readyTemplate(ctx context.Context, acct state.Account, name string) (agentstore.SandboxTemplate, *api.Problem) {
	store, ok := h.Store.(TemplateStore)
	if !ok {
		return agentstore.SandboxTemplate{}, api.ErrSandboxUnsupported("template", "sandbox templates are unavailable on this control-plane host; name a preset")
	}
	t, err := store.SandboxTemplate(ctx, acct.ID, name)
	if errors.Is(err, agentstore.ErrNotFound) {
		return t, api.ErrSandboxTemplateNotFound(name)
	}
	if err != nil {
		return t, h.problem(acct, "sandbox.template.read", err)
	}
	if !t.Ready() {
		return t, api.ErrSandboxTemplateNotReady(name)
	}
	return t, nil
}

// List handles GET /v1/sandboxes, filtered by state and by a label
// selector.
func (h *Handler) List(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	if name := r.URL.Query().Get("name"); name != "" {
		h.listNamed(w, r, acct, name)
		return
	}
	f, selector, prob := h.filter(r, acct)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	out, err := h.listPage(r.Context(), acct, f, selector)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.list", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// sandboxListScanMax bounds the rows one filtered page reads. A selector
// that matches rarely answers a shorter page with next_before set, and the
// next page goes on from where this one stopped.
const sandboxListScanMax = 1000

// listPage reads rows in batches until the page holds f.Limit sessions the
// selector matches, so a selector filters before the page is cut, not after.
func (h *Handler) listPage(ctx context.Context, acct state.Account, f agentstore.SandboxFilter, selector labels.Selector) (api.SandboxList, error) {
	out := api.SandboxList{Items: []api.Sandbox{}}
	limit, batch := f.Limit, f.Limit+1
	if !selector.Empty() {
		batch = max(batch, 100)
	}
	var lastItem string
	scanned := 0
	for {
		rows, err := h.Store.Sandboxes(ctx, acct.ID, agentstore.SandboxFilter{State: f.State, Before: f.Before, Limit: batch})
		if err != nil {
			return out, err
		}
		for i := range rows {
			scanned++
			if RepairSession(rows[i]) || !selector.Matches(rows[i].Labels) {
				continue
			}
			if len(out.Items) == limit {
				// One more match exists: the next page starts after the last item.
				out.NextBefore = lastItem
				return out, nil
			}
			out.Items = append(out.Items, h.view(acct, rows[i], false))
			lastItem = rows[i].ID
		}
		if len(rows) < batch {
			return out, nil
		}
		last := rows[len(rows)-1]
		if scanned >= sandboxListScanMax {
			out.NextBefore = last.ID
			return out, nil
		}
		f.Before = &last
	}
}

// Get handles GET /v1/sandboxes/{id}. A live session's view carries a
// fresh token, which is how a client resumes a session it serialized.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	sb, ok := h.executionSandbox(w, r, acct, "sandbox.get")
	if !ok {
		return
	}
	out := h.view(acct, sb, true)
	volumes, err := h.sessionVolumes(r.Context(), sb.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.get", err))
		return
	}
	out.Volumes = volumes
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// CanAccessLinkedApp reports whether the caller can read a personal app
// through a sandbox. It also partitions idempotent creation responses.
func CanAccessLinkedApp(r *http.Request, acct state.Account) bool {
	actor, key, ok := middleware.AccountFromContext(r)
	return ok && actor.ID == acct.ID && middleware.HasScope(r, api.ScopesReadSurface...) &&
		(key == nil || key.ID != "" && key.HostingSiteID == "" && key.PlatformTenantID == "" &&
			key.AppID == "" && !key.ProjectLimited && key.OrgRole == "")
}

func linkedAppAccessDenied() *api.Problem {
	return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Sandbox CLI app access denied",
		"access to a sandbox linked to an app requires personal account access and app read scope")
}

// executionSandbox protects routes that grant entry to, or expose data
// from, a sandbox whose guest processes can use the linked app or identity.
func (h *Handler) executionSandbox(w http.ResponseWriter, r *http.Request, acct state.Account, operation string) (agentstore.Sandbox, bool) {
	return h.accessibleSandbox(w, r, acct, operation, sessionAccess)
}

// readableSandbox protects routes that only report on a sandbox and give no
// way into it, so its identity needs no scope of its own.
func (h *Handler) readableSandbox(w http.ResponseWriter, r *http.Request, acct state.Account, operation string) (agentstore.Sandbox, bool) {
	return h.accessibleSandbox(w, r, acct, operation, linkedAppAccess)
}

func (h *Handler) accessibleSandbox(w http.ResponseWriter, r *http.Request, acct state.Account, operation string,
	access func(*http.Request, state.Account, agentstore.Sandbox) *api.Problem) (agentstore.Sandbox, bool) {
	sb, err := h.Store.Sandbox(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, operation, err))
		return agentstore.Sandbox{}, false
	}
	if prob := access(r, acct, sb); prob != nil {
		api.WriteProblem(w, prob)
		return agentstore.Sandbox{}, false
	}
	return sb, true
}

// Update handles PATCH /v1/sandboxes/{id}: a live session's idle timeout
// or lifetime, within the plan's limits, or a persistent session's volume
// size, while paused (ADR-20261122132055 §4), or paused retention
// (ADR-20261227171500).
func (h *Handler) Update(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	var body api.UpdateSandboxRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	if body.IdleTimeoutS == nil && body.LifetimeS == nil && body.VolumeGB == nil && body.PausedRetentionS == nil {
		api.WriteProblem(w, api.ErrValidation("give idle_timeout_s, lifetime_s, volume_gb or paused_retention_s"))
		return
	}
	sb, err := h.Store.Sandbox(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.update", err))
		return
	}
	// The timeouts are checked before the volume grows, so a refused
	// request changes nothing.
	timed := body.IdleTimeoutS != nil || body.LifetimeS != nil
	var idle int
	var expires time.Time
	var lifetime int
	if timed {
		var prob *api.Problem
		if idle, lifetime, expires, prob = h.timeouts(acct, sb, body); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	}
	if body.PausedRetentionS != nil {
		if prob := h.validPausedRetentionChange(acct, sb, *body.PausedRetentionS); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	}
	if body.VolumeGB != nil {
		sb, err = h.growVolume(r.Context(), acct, sb, *body.VolumeGB)
	}
	if err == nil && body.PausedRetentionS != nil {
		sb, err = h.setPausedRetention(r.Context(), acct, sb, *body.PausedRetentionS)
	}
	if err == nil && timed {
		sb, err = h.Store.UpdateSandboxTimeouts(r.Context(), acct.ID, sb.ID, idle, lifetime, expires)
	}
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.update", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, h.view(acct, sb, false))
}

// growVolume sets a paused persistent session's volume size: never
// smaller, within the plan. The session then resumes cold (resumed_cold):
// its files are kept, its processes start again.
func (h *Handler) growVolume(ctx context.Context, acct state.Account, sb agentstore.Sandbox, gb int) (agentstore.Sandbox, error) {
	idx := acct.Plan.PlanIndex()
	switch {
	case sb.Kind != api.SandboxKindPersistent:
		return sb, api.ErrValidation("volume_gb sizes persistent sessions only")
	case gb < sb.VolumeGB:
		return sb, api.ErrValidation(fmt.Sprintf("volume_gb never shrinks: the volume is %d GB; got %d", sb.VolumeGB, gb))
	case gb > api.SandboxVolumeMaxGB[idx]:
		return sb, api.ErrAgentLimit(acct.Plan, "SandboxVolumeMaxGB", api.SandboxVolumeMaxGB[idx], gb)
	case gb == sb.VolumeGB:
		return sb, nil
	}
	grown, err := h.Store.GrowPausedSandboxVolume(ctx, acct.ID, sb.ID, gb)
	if err != nil {
		return sb, err
	}
	if !grown {
		return sb, api.NewProblem(http.StatusConflict, api.CodeSandboxNotPausable, "Pause the session first",
			"a volume grows only while its session is paused and no checkpoint of it is saving; pause it, set volume_gb, then resume it")
	}
	h.audit(ctx, "sandbox.volume_grown", sb)
	return h.Store.Sandbox(ctx, acct.ID, sb.ID)
}

// Close handles DELETE /v1/sandboxes/{id}. A queued session closes at once;
// a live one closes when agentd tears its VM down. Closing an ended session
// changes nothing.
func (h *Handler) Close(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	sb, err := h.Store.CloseSandbox(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.close", err))
		return
	}
	h.audit(r.Context(), "sandbox.closed", sb)
	httpkit.WriteJSON(w, http.StatusOK, h.view(acct, sb, false))
}

// Pause handles POST /v1/sandboxes/{id}/pause: agentd captures the
// persistent session's memory and stops its VM (ADR-20261122132055 §1). It
// answers 202 with the session, whose state moves to pausing, then paused.
// Mode filesystem keeps the disk alone (ADR-20261224185300).
func (h *Handler) Pause(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.pauseOrResume(w, r, acct, true)
}

// Resume handles POST /v1/sandboxes/{id}/resume: agentd restores the
// paused session's capture with a new identity, or cold-boots it when the
// capture cannot be restored. Until workspace volumes (ADR-20261122132055
// step 5), a cold resume starts from a fresh workspace (resumed_cold).
func (h *Handler) Resume(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.pauseOrResume(w, r, acct, false)
}

func (h *Handler) pauseOrResume(w http.ResponseWriter, r *http.Request, acct state.Account, pause bool) {
	if !h.configured(w) {
		return
	}
	if !h.Persistent {
		api.WriteProblem(w, api.ErrSandboxUnsupported("pause", "persistent sessions are not available on this platform yet"))
		return
	}
	call, action, op := h.Store.ResumeSandbox, "sandbox.resume_requested", "sandbox.resume"
	if pause {
		var ok bool
		if call, ok = h.pauseCall(w, r); !ok {
			return
		}
		action, op = "sandbox.pause_requested", "sandbox.pause"
	} else {
		body, ok := decodeOptionalBody[api.ResumeSandboxRequest](w, r)
		if !ok {
			return
		}
		if h.SpendCapReached != nil {
			if prob := h.SpendCapReached(r.Context(), acct); prob != nil {
				api.WriteProblem(w, prob)
				return
			}
		}
		if body.AcceptOlderVolumeVersions {
			// ADR-20261209094558 amendment 1: the owner takes the newest
			// version they can reach for a named volume whose newer copy
			// was lost with its node.
			call = h.Store.ResumeSandboxAccepting
		}
	}
	sb, err := call(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, op, err))
		return
	}
	h.audit(r.Context(), action, sb)
	httpkit.WriteJSON(w, http.StatusAccepted, h.view(acct, sb, false))
}

// pauseCall is the store call of a pause request's mode; it answers the
// refusal itself.
func (h *Handler) pauseCall(w http.ResponseWriter, r *http.Request) (func(context.Context, string, string) (agentstore.Sandbox, error), bool) {
	body, ok := decodeOptionalBody[api.PauseSandboxRequest](w, r)
	if !ok {
		return nil, false
	}
	switch {
	case body.Mode == "" || body.Mode == api.SandboxPauseFull:
		return h.Store.PauseSandbox, true
	case body.Mode != api.SandboxPauseFilesystem:
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("mode must be %q or %q", api.SandboxPauseFull, api.SandboxPauseFilesystem)))
		return nil, false
	case !h.FilesystemPause:
		api.WriteProblem(w, api.ErrSandboxUnsupported("mode", "filesystem pauses are not available on this platform yet; omit mode to keep the memory too"))
		return nil, false
	}
	return h.Store.PauseSandboxFilesystem, true
}

func (h *Handler) configured(w http.ResponseWriter) bool {
	if h.Store == nil || h.Tokens == nil {
		api.WriteProblem(w, api.ErrCapacity("sandbox sessions are unavailable on this control-plane host"))
		return false
	}
	return true
}

// filter reads a list request's state, page and selector.
func (h *Handler) filter(r *http.Request, acct state.Account) (agentstore.SandboxFilter, labels.Selector, *api.Problem) {
	q := r.URL.Query()
	f := agentstore.SandboxFilter{State: q.Get("state"), CreatedByKey: q.Get("created_by_key"), Limit: 50}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > api.AgentListPageMax {
			return f, labels.Selector{}, api.ErrValidation("limit must be between 1 and " + strconv.Itoa(api.AgentListPageMax))
		}
		f.Limit = n
	}
	if f.State != "" && !sandboxStates[f.State] {
		return f, labels.Selector{}, api.ErrValidation("state is not a sandbox state")
	}
	if _, err := uuid.Parse(f.CreatedByKey); f.CreatedByKey != "" && err != nil {
		return f, labels.Selector{}, api.ErrValidation("created_by_key must be an API key ID")
	}
	selector, prob := resourcelabels.ParseSelector(q)
	if prob != nil {
		return f, selector, prob
	}
	if before := q.Get("before"); before != "" {
		sb, err := h.Store.Sandbox(r.Context(), acct.ID, before)
		if err != nil {
			return f, selector, h.problem(acct, "sandbox.list", err)
		}
		f.Before = &sb
	}
	return f, selector, nil
}

var sandboxStates = map[string]bool{agentstore.SandboxQueued: true, agentstore.SandboxStarting: true, agentstore.SandboxReady: true,
	agentstore.SandboxFrozen: true, agentstore.SandboxPausing: true, agentstore.SandboxPaused: true, agentstore.SandboxResuming: true,
	agentstore.SandboxClosed: true, agentstore.SandboxExpired: true, agentstore.SandboxFailed: true}

// view is a session as the API shows it. withToken mints a token for a
// live session; it ends with the session at the latest. A placed session's
// token names its node and instance, and carries the plan's command caps.
func (h *Handler) view(acct state.Account, sb agentstore.Sandbox, withToken bool) api.Sandbox {
	return h.viewUntil(acct, sb, withToken, time.Time{})
}

// viewUntil is view with the token expiring by notAfter when it is set.
func (h *Handler) viewUntil(acct state.Account, sb agentstore.Sandbox, withToken bool, notAfter time.Time) api.Sandbox {
	network := networkView(sb.NetworkMode, sb.EgressAllow, sb.EgressDeny, sb.EgressReportAllow, sb.EgressReportDeny)
	network.Policy = sb.NetworkPolicy
	network.EgressProxy, network.StaticEgress = sb.EgressProxy, sb.StaticEgress
	out := api.Sandbox{ID: sb.ID, Name: sb.Name, State: sb.State, Kind: sb.Kind, Preset: sb.Preset, RAMMB: sb.RAMMB,
		Network: network, Tenant: sb.TenantID, IdleTimeoutS: sb.IdleTimeoutSec,
		ExpiresAt: sb.ExpiresAt, Labels: sb.Labels, CloseRequestedAt: sb.CloseRequestedAt, CreatedAt: sb.CreatedAt,
		UpdatedAt: sb.UpdatedAt, ClosedAt: sb.ClosedAt, SnapshotID: sb.WorkspaceSnapshotID, Browser: sb.Browser, Resolution: sb.DesktopResolution,
		VCPU: sb.VCPU, VolumeGB: sb.VolumeGB, PauseRequestedAt: sb.PauseRequestedAt, ResumeRequestedAt: sb.ResumeRequestedAt,
		PausedAt: sb.PausedAt, PausedRetentionS: sb.PausedRetentionSec, Durability: sb.Durability, PauseMode: sb.PauseMode, ResumedCold: sb.ResumedCold, ForkedFrom: sb.ForkedFrom, CheckpointID: sb.CheckpointID,
		StoredBytes: sb.StoredBytes, CreatedByKeyID: sb.CreatedByKeyID, Identity: sb.Identity}
	out.Locale, out.Timezone, out.Geolocation = localeView(sb.Locale)
	out.Device, out.Viewport, out.UserAgent = deviceView(sb.Device)
	out.CaptureBodies = sb.CaptureBodies
	out.AllowPaymentFrames = sb.PaymentFrames
	out.SignedRequests = sb.SignedRequests
	out.Dialogs = sb.Dialogs
	out.RequestRules, out.BlockResourceTypes = sb.RequestRules.RequestRules, sb.RequestRules.BlockResourceTypes
	out.Credentials = sb.Credentials
	out.Docker = sb.Docker
	out.Private = privateView(sb.Private)
	out.Buckets = bucketsView(sb.Buckets)
	out.MCP = mcpView(sb.MCP)
	out.Record, out.MaxActions = sb.Record, sb.MaxActions
	if name, ok := strings.CutPrefix(sb.ImageRef, api.SandboxTemplateRefPrefix); ok {
		out.Template = name
	} else {
		out.Image = sb.ImageRef
	}
	if out.Labels == nil {
		out.Labels = map[string]string{}
	}
	out.EndedInError = api.SandboxEndedInError(sb.State)
	if sb.OutcomeCode != "" {
		out.Outcome = &api.SandboxOutcome{Code: sb.OutcomeCode, Message: sb.OutcomeMessage}
	}
	if !withToken || agentstore.SandboxTerminal(sb.State) || sb.CloseRequestedAt != nil {
		return out
	}
	now := h.now().UTC()
	expires := now.Add(api.SandboxTokenTTLSec * time.Second)
	if sb.ExpiresAt.Before(expires) {
		expires = sb.ExpiresAt
	}
	if !notAfter.IsZero() && notAfter.Before(expires) {
		expires = notAfter.UTC()
	}
	idx := acct.Plan.PlanIndex()
	claims := sandboxtoken.Claims{SandboxID: sb.ID, AccountID: sb.AccountID, TenantID: sb.TenantID,
		NodeID: sb.NodeID, InstanceID: sb.InstanceID, IssuedAt: now, ExpiresAt: expires,
		ExecTimeoutMaxMillis: int64(api.SandboxExecTimeoutMaxSec[idx]) * 1000, ExecOutputMaxBytes: int64(api.SandboxExecOutputMaxBytes[idx]),
		WorkspaceMaxBytes: int64(api.SandboxWorkspaceArchiveMaxMB[idx]) << 20}
	if h.KeepAwake {
		claims.KeepAwakeMaxMillis = int64(api.SandboxKeepAwakeMaxSec(acct.Plan, sb.Kind)) * 1000
		claims.HourMillicentsMax = api.SandboxHourMillicentsMax(sb.RAMMB)
	}
	token, err := h.Tokens.Sign(claims)
	if err != nil {
		if h.Log != nil {
			h.Log.Error("sign sandbox token", "sandbox_id", sb.ID, "err", err)
		}
		return out
	}
	out.Token, out.TokenExpiresAt = token, &expires
	return out
}

// problem maps a store error to the customer's problem.
func (h *Handler) problem(acct state.Account, operation string, err error) *api.Problem {
	var limit *agentstore.LimitError
	var problem *api.Problem
	var taken *agentstore.SandboxNameTakenError
	switch {
	case errors.As(err, &problem):
		return problem
	case errors.As(err, &taken):
		return api.ErrSandboxNameInUse(taken.Name)
	case namedVolumeStoreProblem(err) != nil:
		return namedVolumeStoreProblem(err)
	case bucketStoreProblem(err) != nil:
		return bucketStoreProblem(err)
	case privateStoreProblem(err) != nil:
		return privateStoreProblem(err)
	case mcpStoreProblem(err) != nil:
		return mcpStoreProblem(err)
	case errors.As(err, &limit) && (limit.Limit == agentstore.LimitAgentConnectionSandboxes || limit.Limit == agentstore.LimitKeylessRunSandboxes):
		return api.ErrAgentSandboxCap(limit.Limit, limit.Max, limit.Observed)
	case errors.As(err, &limit):
		return api.ErrAgentLimit(acct.Plan, limit.Limit, limit.Max, limit.Observed)
	case errors.Is(err, agentstore.ErrNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeSandboxNotFound, "Sandbox not found", "the account has no such sandbox session")
	case errors.Is(err, agentstore.ErrFinished), errors.Is(err, agentstore.ErrSandboxNotLive):
		return api.NewProblem(http.StatusConflict, api.CodeSandboxEnded, "Sandbox ended", "the session closed, expired or failed")
	case errors.Is(err, agentstore.ErrTenantNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeAgentTenantNotFound, "Tenant not found", "the account has no such platform tenant")
	case errors.Is(err, agentstore.ErrSandboxCLIApp):
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Sandbox CLI app unavailable", "cli_app must name an app in your personal account")
	case errors.Is(err, agentstore.ErrSandboxCLIAppGrantsDisabled):
		return sandboxCLIAppGrantsDisabled()
	case errors.Is(err, agentstore.ErrSandboxAppReadRequired):
		return linkedAppAccessDenied()
	case errors.Is(err, agentstore.ErrSandboxBootImageUnavailable):
		return api.NewProblem(http.StatusConflict, api.CodeSandboxBootImageUnavailable, "Sandbox boot image unavailable",
			"retry after an immutable build is ready")
	case errors.Is(err, agentstore.ErrEgressProxyGone):
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeSandboxEgressProxyNotFound, "Egress proxy not found",
			"the session's egress proxy was deleted while it was being created; list them with GET /v1/sandbox-egress-proxies")
	case errors.Is(err, agentstore.ErrNetworkPolicyGone):
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeSandboxNetworkPolicyNotFound, "Network policy not found",
			"the session's network policy was deleted while the request ran; list them with GET /v1/sandbox-network-policies")
	case errors.Is(err, agentstore.ErrSnapshotUnavailable):
		return api.NewProblem(http.StatusNotFound, api.CodeSandboxSnapshotNotFound, "Snapshot not found",
			"the account has no such snapshot ready to start from; it may have expired or been deleted")
	case errors.Is(err, agentstore.ErrTenantInactive):
		return api.NewProblem(http.StatusConflict, api.CodeAgentTenantInactive, "Tenant not active", "the tenant is suspended")
	case errors.Is(err, agentstore.ErrSandboxNotForkable):
		return api.NewProblem(http.StatusConflict, api.CodeSandboxNotForkable, "Sandbox cannot be forked",
			"only a running session, or a paused one with a capture, forks; not a task or a closing session")
	case errors.As(err, new(*agentstore.BrowserProfileInUseError)), errors.Is(err, agentstore.ErrBrowserProfileDeleting),
		errors.As(err, new(*agentstore.ProfileKindError)):
		return browserProfileProblem(err)
	case errors.Is(err, agentstore.ErrBrowserProfileNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeBrowserProfileNotFound, "Browser profile not found",
			"the organization has no such browser profile; an owner or admin creates it first")
	case errors.Is(err, agentstore.ErrSandboxNotPausable):
		return api.NewProblem(http.StatusConflict, api.CodeSandboxNotPausable, "Sandbox cannot be paused or resumed",
			"only a running persistent session pauses, and only a paused one resumes")
	case errors.Is(err, agentstore.ErrSandboxVolumeVersionBehind):
		return api.ErrSandboxVolumeVersionBehind()
	case errors.Is(err, agentstore.ErrSandboxPlanNoPersistent):
		// The session stays paused with its capture, so an upgrade resumes it.
		return api.ErrAgentLimit(acct.Plan, "SandboxPersistentMax", api.SandboxPersistentMax[acct.Plan.PlanIndex()], 1)
	}
	return httpkit.CustomerInternalProblem(h.Log, operation, "the sandbox request could not be completed", "retry the request", err)
}

func sandboxCLIAppGrantsDisabled() *api.Problem {
	return api.NewProblem(http.StatusUnprocessableEntity, api.CodeSandboxCLIAppGrantsDisabled,
		"Sandbox CLI app grants are disabled", "retry after the operator enables sandbox CLI app grants")
}

func (h *Handler) audit(ctx context.Context, action string, sb agentstore.Sandbox) {
	if h.Audit != nil {
		h.Audit(ctx, action, sb.AccountID, map[string]any{"sandbox_id": sb.ID, "tenant_id": sb.TenantID, "preset": sb.Preset})
	}
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

// decodeOptionalBody reads a pause's or resume's optional body: none, or an
// empty one, is the plain request every client sent before it took options.
func decodeOptionalBody[T any](w http.ResponseWriter, r *http.Request) (T, bool) {
	var body T
	if r.Body == nil || r.ContentLength == 0 {
		return body, true
	}
	// A chunked request carries no length: an empty one is still plain.
	br := bufio.NewReader(r.Body)
	if _, err := br.Peek(1); errors.Is(err, io.EOF) {
		return body, true
	}
	r.Body = struct {
		io.Reader
		io.Closer
	}{br, r.Body}
	return body, httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes)
}
