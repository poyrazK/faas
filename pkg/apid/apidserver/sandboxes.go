package apidserver

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/sandboxconnector"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// The sandbox handler finds sandbox tools (ADR-20261218142233) by asserting
// its store; this keeps the Postgres store from silently losing them.
var _ sandboxes.ToolStore = (*agentstore.Store)(nil)
var _ sandboxes.ToolGrantStore = (*agentstore.Store)(nil)

var _ sandboxes.ToolStatementStore = (*agentstore.Store)(nil)

// startSandboxToolWorkers runs the sandbox tool publish pipeline and calls
// (ADR-20261218142233 §4, §6) with their metrics; both return at once while
// FAAS_SANDBOX_TOOLS is off.
func (s *server) startSandboxToolWorkers(ctx context.Context) {
	if s.ops != nil {
		s.sandboxAPI.ToolMetrics = sandboxes.NewToolMetrics(s.ops.Registry())
	}
	go s.sandboxAPI.RunTools(ctx)
	go s.sandboxAPI.RunToolCalls(ctx)
}

var _ sandboxes.PreviewDomainStore = (*agentstore.Store)(nil)

// sandboxPreviewDomains wires previews on customers' own domains
// (ADR-20261225220552 §7), on once gatewayd-public, every gatewayd-internal,
// edgednsd and the edge's Caddy site carry them.
// sandboxPackageMalwareDefault is the malware mode of accounts without
// package rules of their own (ADR-20270101150000 §6); anything but report or
// block is off.
func sandboxPackageMalwareDefault(getenv func(string) string) string {
	switch mode := strings.TrimSpace(getenv("FAAS_SANDBOX_PACKAGE_MALWARE_DEFAULT")); mode {
	case api.SandboxPackageMalwareReport, api.SandboxPackageMalwareBlock:
		return mode
	}
	return api.SandboxPackageMalwareOff
}

func sandboxPreviewDomains(getenv func(string) string) sandboxes.PreviewDomainOptions {
	target := api.CustomDomainTarget()
	if target == "" {
		target = appsDomainFunc()
	}
	return sandboxes.PreviewDomainOptions{
		On:            strings.TrimSpace(getenv("FAAS_SANDBOX_PREVIEW_DOMAINS")) == "1",
		Target:        target,
		ChallengeZone: strings.ToLower(strings.Trim(strings.TrimSpace(getenv("FAAS_SANDBOX_PREVIEW_CHALLENGE_ZONE")), ".")),
		Owned:         func() []string { return ownedDomainsFunc() },
	}
}

// configureSandboxes wires ADR-20261027090013's sandbox session intents.
// Their routes belong to the agents capability, like the agent API. The
// token key derives from the session key, which every apid replica shares;
// the data plane (rollout step 4) verifies the same tokens.
func (s *server) configureSandboxes(pool *pgxpool.Pool, getenv func(string) string) error {
	// ADR-20261027090013 §11: preview URLs are off until the operator
	// names a preview domain.
	domain, err := api.NormalizeSandboxPreviewDomain(getenv("FAAS_SANDBOX_PREVIEW_DOMAIN"))
	if err != nil {
		return err
	}
	h := &sandboxes.Handler{
		PreviewDomain: domain,
		// Turn on after all sandbox agentd and schedd replicas honor job build pins.
		JobTemplates:      strings.TrimSpace(getenv("FAAS_SANDBOX_JOB_TEMPLATES")) == "1",
		JobPullRequests:   strings.TrimSpace(getenv("FAAS_SANDBOX_JOB_PULL_REQUESTS")) == "1",
		JobTriggerSecrets: strings.TrimSpace(getenv("FAAS_SANDBOX_JOB_TRIGGER_SECRETS")) == "1",
		JobPipelines:      strings.TrimSpace(getenv("FAAS_SANDBOX_JOB_PIPELINES")) == "1",
		JobSteps:          strings.TrimSpace(getenv("FAAS_SANDBOX_JOB_STEPS")) == "1",
		JobQueue:          strings.TrimSpace(getenv("FAAS_SANDBOX_JOB_QUEUE")) == "1",
		// ADR-20261027090013 item 17: public TCP ports are on once the
		// operator names the edge host gatewayd-public's sandbox tcpd
		// listens on.
		TCPHost: strings.TrimSpace(getenv("FAAS_SANDBOX_TCP_HOST")),
		// ADR-20261112121456 §6: web egress is on only where the operator
		// says the fleet routes tenant egress through its gateway.
		WebNetwork: strings.TrimSpace(getenv("FAAS_SANDBOX_WEB_NETWORK")) == "1",
		Docker:     strings.TrimSpace(getenv("FAAS_SANDBOX_DOCKER")) == "1",
		// ADR-20261223130000 §5: private app calls and session groups, on
		// once every node's vmmd and gatewayd-internal carry them.
		PrivateApps:   strings.TrimSpace(getenv("FAAS_SANDBOX_PRIVATE_APPS")) == "1",
		PrivateGroups: strings.TrimSpace(getenv("FAAS_SANDBOX_PRIVATE_GROUPS")) == "1",
		// ADR-20261231093237: MCP servers, once outboundd and every vmmd carry them.
		MCP: strings.TrimSpace(getenv("FAAS_SANDBOX_MCP")) == "1",
		// ADR-20261226073706 §6: connectors to a customer's own network, once
		// bridged and every node's gatewayd-internal, vmmd and agent base image
		// carry them.
		Connectors:      sandboxConnectorsOn(getenv),
		ConnectorStatus: sandboxconnector.StatusClient{Relay: devBridgeRelayURL(getenv), HTTP: http.DefaultClient}.Status,
		// ADR-20261225075804 §5: apps that connect to sessions,
		// organizations' apps, and platform tenants' sessions.
		PrivateCallers: strings.TrimSpace(getenv("FAAS_SANDBOX_PRIVATE_CALLERS")) == "1",
		PrivateOrgApps: strings.TrimSpace(getenv("FAAS_SANDBOX_PRIVATE_ORG_APPS")) == "1",
		PrivateTenants: strings.TrimSpace(getenv("FAAS_SANDBOX_PRIVATE_TENANTS")) == "1",
		// ADR-20261027090013 step 14: the code interpreter is on once the
		// operator names its published image.
		CodeInterpreterImage: strings.TrimSpace(getenv("FAAS_SANDBOX_CODE_INTERPRETER_IMAGE")),
		// ADR-20261128180407: the Ubuntu sandbox computer is on once the
		// operator names its published image.
		UbuntuImage: strings.TrimSpace(getenv("FAAS_SANDBOX_UBUNTU_IMAGE")),
		UbuntuBase:  strings.TrimSpace(getenv("FAAS_SANDBOX_UBUNTU_BASE")) == "1",
		// Hosted repair runs in Ubuntu sessions, behind its own switch.
		Repair: strings.TrimSpace(getenv("FAAS_SANDBOX_REPAIR")) == "1",
		// ADR-20261027090013 §12 amendment 2026-12-17: the SDK package
		// files the signed release carries beside apid.
		SDKArchive: sandboxSDKArchive(),
		// ADR-20261128180407 §3: ephemeral caps from hot runtime config.
		EphemeralShape: s.sandboxEphemeralShape,
		// ADR-20261124075005 amendment 2: desktops are on once agent-pool
		// imaged stages the desktop base and schedd enables it.
		DesktopBase: strings.TrimSpace(getenv("FAAS_SANDBOX_DESKTOP_BASE")) == "1",
		// ADR-20261122132055: persistent sessions are on once agentd,
		// schedd and vmmd pause and resume them.
		Persistent:  strings.TrimSpace(getenv("FAAS_SANDBOX_PERSISTENT")) == "1",
		Checkpoints: strings.TrimSpace(getenv("FAAS_SANDBOX_CHECKPOINTS")) == "1",
		// ADR-20261224185300: filesystem pauses, once agentd, schedd and every
		// vmmd capture and boot the disk alone.
		KeepAwake:       strings.TrimSpace(getenv("FAAS_SANDBOX_KEEP_AWAKE")) == "1",
		FilesystemPause: strings.TrimSpace(getenv("FAAS_SANDBOX_FILESYSTEM_PAUSE")) == "1",
		// ADR-20261227171500: a session's own paused retention, once every
		// agentd keeps it.
		PausedRetention: strings.TrimSpace(getenv("FAAS_SANDBOX_PAUSED_RETENTION")) == "1",
		// ADR-20261209094558 §2: named volumes, once agentd and vmmd mount them.
		NamedVolumes: strings.TrimSpace(getenv("FAAS_SANDBOX_NAMED_VOLUMES")) == "1",
		// ADR-20261228053000: rollbacks and files without a session.
		VolumeFiles: strings.TrimSpace(getenv("FAAS_SANDBOX_VOLUME_FILES")) == "1",
		// ADR-20261227150000 §4.
		ForkWrittenVolumes: strings.TrimSpace(getenv("FAAS_SANDBOX_FORK_WRITTEN_VOLUMES")) == "1",
		// ADR-20261218142233: sandbox tools, once agentd, schedd and vmmd
		// boot a checkpoint's disk only.
		Tools: strings.TrimSpace(getenv("FAAS_SANDBOX_TOOLS")) == "1",
		// ADR-20261209094558: each also has an account flag of its own
		// (pkg/productcap sandbox-checkpoints, sandbox-named-volumes).
		CapabilityOn: s.sandboxCapabilityOn,
		// ADR-20261116182615 rollout: browser sessions are on once vmmd,
		// schedd and agentd carry them.
		Browser: strings.TrimSpace(getenv("FAAS_SANDBOX_BROWSER")) == "1",
		// ADR-20261128180713 rollout: the browser actions API is on once
		// vmmd, schedd and agentd carry its kinds.
		BrowserActions: strings.TrimSpace(getenv("FAAS_SANDBOX_BROWSER")) == "1" &&
			strings.TrimSpace(getenv("FAAS_SANDBOX_BROWSER_ACTIONS_API")) == "1",
		// ADR-20261210083758 §7: extract actions are on once outboundd runs
		// its extraction worker.
		BrowserExtract: strings.TrimSpace(getenv("FAAS_SANDBOX_BROWSER_EXTRACT")) == "1",
		// ADR-20261215080439 §10: desktop runs are on once agentd and
		// outboundd work them and the desktop image has help-status.
		DesktopRuns: strings.TrimSpace(getenv("FAAS_SANDBOX_DESKTOP_RUNS")) == "1",
		// Amendment 8: a one-call desktop run keeps its files once agentd,
		// outboundd and every vmmd store them.
		DesktopRunFiles: strings.TrimSpace(getenv("FAAS_SANDBOX_DESKTOP_RUN_FILES")) == "1",
		// Amendment 10: their batches and schedules, once every apid runs a
		// release that starts them.
		DesktopBatches: strings.TrimSpace(getenv("FAAS_SANDBOX_DESKTOP_BATCHES")) == "1",
		// ADR-20261223230500 §9: browser runs are on once agentd, outboundd
		// and vmmd carry them and the agent base image has help_status.
		BrowserRuns: strings.TrimSpace(getenv("FAAS_SANDBOX_BROWSER_RUNS")) == "1",
		// ADR-20261226090000 §6: recipes are on once outboundd plays them.
		BrowserRecipes: strings.TrimSpace(getenv("FAAS_SANDBOX_BROWSER_RECIPES")) == "1",
		// ADR-20261226110000 §6: batches and schedules, once every apid runs
		// a release that starts them.
		BrowserBatches: strings.TrimSpace(getenv("FAAS_SANDBOX_BROWSER_BATCHES")) == "1",
		// ADR-20261211201414 §8: form and page actions are on once vmmd and
		// the agent base image carry them.
		BrowserFormActions: strings.TrimSpace(getenv("FAAS_SANDBOX_BROWSER_FORM_ACTIONS")) == "1",
		// ADR-20261202083459 amendment 1: a browser agent's request_help is on
		// once meterd, agentd and vmmd carry it.
		BrowserHelp: strings.TrimSpace(getenv("FAAS_SANDBOX_BROWSER_HELP")) == "1",
		// Amendment 2: its type_secret, once agentd, vmmd and the agent base
		// image carry it. Typed credentials are brokered credentials.
		BrowserTypeSecret: strings.TrimSpace(getenv("FAAS_SANDBOX_CREDENTIALS")) == "1" &&
			strings.TrimSpace(getenv("FAAS_SANDBOX_BROWSER_TYPE_SECRET")) == "1",
		// ADR-20261214102716 §8: request rules are on once vmmd and the
		// agent base image carry them.
		BrowserRequestRules: strings.TrimSpace(getenv("FAAS_SANDBOX_BROWSER_REQUEST_RULES")) == "1",
		// ADR-20261226130000: signed requests are on once vmmd has the signing
		// key, the agent base image signs, and the directory is registered.
		BrowserSigning: strings.TrimSpace(getenv("FAAS_SANDBOX_BROWSER_SIGNING")) == "1",
		// ADR-20261128180713 rollout: the live view is on once vmmd starts
		// the browser's live server and gateways name the preview mode.
		BrowserLive: strings.TrimSpace(getenv("FAAS_SANDBOX_BROWSER")) == "1" &&
			strings.TrimSpace(getenv("FAAS_SANDBOX_BROWSER_LIVE")) == "1",
		// ADR-20261128180713 rollout: browser profiles are on once vmmd
		// loads and saves them and agentd reserves their saves.
		BrowserProfiles: strings.TrimSpace(getenv("FAAS_SANDBOX_BROWSER")) == "1" &&
			strings.TrimSpace(getenv("FAAS_SANDBOX_BROWSER_PROFILES")) == "1",
		// ADR-20261124075005 amendment 10 rollout: desktop profiles are on
		// once the desktop image, vmmd and agentd load and save them.
		DesktopProfiles: strings.TrimSpace(getenv("FAAS_SANDBOX_DESKTOP_PROFILES")) == "1",
		// ADR-20261201081510 rollout: browser recordings are on once vmmd
		// uploads them and agentd reserves their segments.
		BrowserRecording: strings.TrimSpace(getenv("FAAS_SANDBOX_BROWSER")) == "1" &&
			strings.TrimSpace(getenv("FAAS_SANDBOX_BROWSER_RECORDING")) == "1",
		// Amendment 1: a key of its own for each recording, once vmmd,
		// schedd and agentd pass it on and every apid reads both forms.
		RecordingKeys: sandboxes.RecordingKeys{Seal: strings.TrimSpace(getenv("FAAS_SANDBOX_BROWSER_RECORDING_SEALED")) == "1",
			Recipients: func() ([]*agekey.Recipient, error) { return accountRecipients(hostSecretRecipient()) },
			Identities: func(ctx context.Context) []*agekey.Identity {
				return accountIdentitiesWith(hostIdentitiesForUnseal(ctx))
			}},
		// ADR-20261117091026 rollout: domain policies are on once vmmd,
		// schedd and agentd enforce them.
		EgressPolicy: strings.TrimSpace(getenv("FAAS_SANDBOX_EGRESS_POLICY")) == "1",
		// ADR-20261210094342 §7 rollout: live network changes are on once
		// vmmd, schedd and agentd apply them.
		NetworkUpdate:      strings.TrimSpace(getenv("FAAS_SANDBOX_NETWORK_UPDATE")) == "1",
		EgressAddressRules: strings.TrimSpace(getenv("FAAS_SANDBOX_EGRESS_ADDRESS_RULES")) == "1",
		// ADR-20261226104500: address:port/udp, once every vmmd renders it.
		TrafficLog:     strings.TrimSpace(getenv("FAAS_SANDBOX_TRAFFIC_LOG")) == "1",
		EgressUDPRules: strings.TrimSpace(getenv("FAAS_SANDBOX_EGRESS_UDP_RULES")) == "1",
		EgressIPv6:     strings.TrimSpace(getenv("FAAS_SANDBOX_EGRESS_IPV6")) == "1",
		// ADR-20261220090000 §1: dedicated sandbox egress addresses, built
		// with their charge but not offered until the operator turns this on.
		DedicatedEgress: strings.TrimSpace(getenv("FAAS_SANDBOX_DEDICATED_EGRESS")) == "1",
		// ADR-20261224140700 §6 rollout: IP allowlists on ports are on once
		// every gateway enforces them; an older one serves anyone.
		PreviewAllowlist: strings.TrimSpace(getenv("FAAS_SANDBOX_PREVIEW_ALLOWLIST")) == "1",
		PreviewDomains:   sandboxPreviewDomains(getenv),
		// ADR-20261230143000 §4: named network policies.
		NetworkPolicies: strings.TrimSpace(getenv("FAAS_SANDBOX_NETWORK_POLICIES")) == "1",
		// ADR-20261202083459 §1 rollout: customer egress proxies are on once
		// vmmd, schedd and agentd carry them and the agent egress gateway
		// runs.
		EgressProxies: strings.TrimSpace(getenv("FAAS_SANDBOX_EGRESS_PROXIES")) == "1",
		// Sealed to the fleet recipient, which every vmmd opens.
		SealEgressProxy: func(namespace string, plain []byte) ([]byte, error) {
			if outboundCredentialRecipient == nil {
				return nil, errors.New("apid: FAAS_FLEET_AGE_RECIPIENT_PATH unset")
			}
			return secretbox.SealBytes(outboundCredentialRecipient(), namespace, plain, agentproxy.UpstreamURLMaxBytes)
		},
		// ADR-20261226103000 rollout: telemetry destinations are on once
		// meterd sends to them. meterd opens the alerting domain.
		Telemetry:            strings.TrimSpace(getenv("FAAS_SANDBOX_TELEMETRY")) == "1",
		CheckTelemetryEgress: resolveAndCheckEgress,
		SealTelemetryHeaders: func(namespace string, plain []byte) ([]byte, error) {
			recipients, err := alertingCredentialRecipients()
			if err != nil {
				return nil, err
			}
			return secretbox.SealBytesTo(recipients, namespace, plain, api.SandboxTelemetryHeadersMaxBytes)
		},
		// ADR-20270101150000 §6: package rules are on once agentproxyd and
		// vmmd carry them; the default mode is for accounts without rules.
		PackageRules:          strings.TrimSpace(getenv("FAAS_SANDBOX_PACKAGE_RULES")) == "1",
		PackageMalwareDefault: sandboxPackageMalwareDefault(getenv),
		// ADR-20261208174206 rollout: brokered credentials are on once
		// agentproxyd, vmmd, schedd and agentd carry them.
		Credentials: strings.TrimSpace(getenv("FAAS_SANDBOX_CREDENTIALS")) == "1",
		// ADR-20261224200000 rollout: request rules, npm, model and forward
		// credentials are on once agentproxyd and vmmd carry them.
		CredentialRules:  strings.TrimSpace(getenv("FAAS_SANDBOX_CREDENTIAL_RULES")) == "1",
		ModelIntegration: s.sandboxModelIntegration,
		// ADR-20261124075005 amendment 27: typed credentials and
		// type_secret, and request_help, once meterd, agentd, vmmd and the
		// desktop image carry them.
		TypeSecrets: strings.TrimSpace(getenv("FAAS_AGENT_DESKTOP_TYPE_SECRET")) == "1",
		DesktopHelp: strings.TrimSpace(getenv("FAAS_AGENT_DESKTOP_HELP")) == "1",
		// Sealed to the fleet recipient, which every vmmd opens.
		SealCredentials: func(namespace string, plain []byte) ([]byte, error) {
			if outboundCredentialRecipient == nil {
				return nil, errors.New("apid: FAAS_FLEET_AGE_RECIPIENT_PATH unset")
			}
			return secretbox.SealBytes(outboundCredentialRecipient(), namespace, plain, sandboxes.SandboxCredentialsPlainMax)
		},
		// Sealed by secretd from the group's value, never opened here.
		SealGroupCredential: func(ctx context.Context, acct state.Account, group, key, set, by string) ([]byte, *api.Problem) {
			sealer := s.sandboxGroupSealer.Load()
			if sealer == nil {
				return nil, api.ErrSandboxUnsupported("credentials.secret",
					"secret group credentials are not on for this control plane yet; pass value")
			}
			return (*sealer)(ctx, acct, group, key, set, by)
		},
		// ADR-20261207161113 §12: a Docker session's project registry
		// credentials, once vmmd and guest-init write the Docker config.
		DockerRegistryCredentials: strings.TrimSpace(getenv("FAAS_SANDBOX_DOCKER_REGISTRY_CREDENTIALS")) == "1",
		// Sealed by secretd from the project's stored password.
		SealRegistryCredential: func(ctx context.Context, acct state.Account, projectID, registry, set, by string) ([]byte, string, *api.Problem) {
			sealer := s.sandboxRegistrySealer.Load()
			if sealer == nil {
				return nil, "", api.ErrSandboxUnsupported("registry_credentials",
					"registry credentials for Docker sessions are not on for this control plane yet")
			}
			return (*sealer)(ctx, acct, projectID, registry, set, by)
		},
		ResolveProject: s.sandboxRegistryProject,
		Audit: func(ctx context.Context, action, accountID string, fields map[string]any) {
			s.audit.Emit(ctx, action, &accountID, fields)
		},
		Log: s.log,
	}
	if pool != nil {
		store := agentstore.New(pool).WithLogger(s.log)
		h.Store, h.Jobs, h.SourceSnapshots = store, store, store
		h.JobSecrets = &sandboxes.SandboxJobSecretService{
			Enabled: strings.TrimSpace(getenv("FAAS_SANDBOX_JOB_SECRETS")) == "1",
			Vault:   store, Environments: s.store,
			Seal: sealSandboxJobSecret, Open: openSandboxJobSecret,
			Authorize: authorizeSandboxJobSecretRead,
		}
	}
	// ADR-20261122132055 §8 amendment 2: closing months of sandbox storage
	// is off until the operator turns it on. Delivering the charges to the
	// billing provider is then gated again by its own policy.
	if pool != nil && s.store != nil && strings.TrimSpace(getenv("FAAS_SANDBOX_STORAGE_BILLING")) == "record" {
		s.sandboxStorageBilling = &sandboxes.StorageBilling{Store: agentstore.New(pool), Accounts: s.store,
			Log: s.log, Now: time.Now}
		h.StorageBilling = s.sandboxStorageBilling
	}
	if s.store != nil {
		h.JobAccount = s.store.AccountByID
		h.JobWorkflowEvents = s.store
		h.JobWorkflows = s.store
		h.JobWorkflowsEnabled = func() bool { return s.workflowRuntimeEnabled }
		h.JobApp = s.store.AppByID
		// ADR-20261220090000 rollout: static egress is on once schedd and
		// agentd carry the field; an N-1 one would place the session anywhere.
		if strings.TrimSpace(getenv("FAAS_SANDBOX_STATIC_EGRESS")) == "1" {
			h.StaticEgress, _ = s.store.(state.SandboxStaticEgressStore)
		}
		h.ToolAccounts = s.store
		h.ToolStatementExports = &s.statementInvoices
		h.WorkspaceCaptures, _ = s.store.(sandboxes.WorkspaceCaptureStore)
		// ADR-20261220090000 §6: dedicated addresses are charged per day
		// they are assigned; while the option is dark the months are only
		// recorded.
		if store, ok := s.store.(state.SandboxDedicatedEgressBillingStore); ok && h.DedicatedEgress {
			s.sandboxDedicatedEgressBilling = &sandboxes.DedicatedEgressBilling{Store: store, Log: s.log, Now: time.Now}
		}
	}
	domain = strings.TrimPrefix(strings.TrimSpace(s.platformHost()), ".")
	if domain != "" && domain != domainUnset {
		h.JobClient = api.NewClient("https://api."+domain, "").SetCompletionCache(nil)
	}
	h.PersistJobWorkspace = func(ctx context.Context, id, token, directory, attemptID string) (api.PersistSandboxWorkspaceResponse, error) {
		return persistSandboxJobWorkspace(ctx, s.gatewayControlURLs(ctx), h.JobClient, id, token, directory, attemptID)
	}
	h.EnsureImage = s.ensureSessionImage
	h.OpenCheckout = s.openSandboxCheckout
	h.CheckJobCheckout = s.resolveSandboxCheckout
	h.TriggerRepository = s.resolveTriggerRepository
	h.BranchProtection = s.githubBranchProtection
	h.JobPullRequest = s.sandboxJobPullRequest
	h.JobSchedulesAllowed = s.agentStepsAllowed
	h.JobFailureMail = s.sandboxJobFailureMail()
	h.BrowserRunsAllowed = s.runsAllowed(browserRunsCapability)
	h.DesktopRunsAllowed = s.runsAllowed(desktopRunsCapability)
	h.BrowserRunCaller = s.browserRunCaller
	h.PipelineHead = s.resolveCIAutomationHead
	h.PipelineChanges = s.resolveCIAutomationChanges
	h.PublishCheckout = s.publishSandboxCheckout
	h.TemplateApps = s.sandboxTemplateApps()
	if s.store != nil {
		if l, ok := s.store.(sandboxes.ChannelLister); ok {
			h.Channels = l
		}
		if o, ok := s.store.(sandboxes.OrgProfileOrgs); ok {
			h.Orgs = o
			h.OrgAudit = loadOrgAuditFrom(s.audit)
		}
		h.ReadableOrgApp = s.sandboxReadableOrgApp
	}
	if s.sessions != nil {
		// Ed25519, derived from apid's session key: gateways verify with
		// the public key from Auth.SandboxTokenKeys and cannot mint.
		if issuer, err := sandboxtoken.NewIssuer(s.sessions.BindingKey()); err == nil {
			h.Tokens = issuer
		} else {
			s.log.Warn("sandbox tokens disabled", "err", err)
		}
	}
	// ADR-20261209153953 §4: an agent key at its budget starts no sandbox.
	h.BudgetExhausted = s.sandboxBudgetExhausted
	// ADR-20261214155209 amendment 4: an account at its spend cap resumes no
	// paused session.
	h.SpendCapReached = s.sandboxSpendCapReached
	// ADR-20261213183141 §1–§2: an agent connection, and a keyless run,
	// hold a capped number of open sessions.
	h.CreatorCaps = s.sandboxCreatorCaps
	s.sandboxKeys, _ = h.Store.(sandboxKeyGuardStore)
	// ADR-20261214155209 amendment 1: a session's usage shows its charge.
	s.sandboxBilling, _ = h.Store.(sandboxBillingStore)
	h.UsageCharge = s.sandboxUsageCharge
	s.sandboxAPI = h
	// ADR-20261218233807 §7.3: a context suite's trials are sessions from a
	// checkpoint.
	if s.agentContexts != nil && h.Store != nil {
		s.agentContexts.SuiteCheckpoint = h.CheckpointStartable
	}
	// ADR-20261116182615 §4: gregale_browse admits its tasks as browser
	// sessions, under the same switches and plan limits.
	if s.agentAPI != nil && h.Store != nil {
		s.agentAPI.Browse = h.AdmitBrowse
		// ADR-20261027090016 amendment 4: an agent run's gregale_browse
		// through the capability gateway admits the same task.
		s.agentAPI.RunBrowse = h.AdmitRunBrowse
		// Rollout step 5: a run's gregale_browser sessions and actions.
		s.agentAPI.RunBrowserOpen, s.agentAPI.RunSessionAct = h.AdmitRunBrowserSession, h.RunSessionAction
		// ADR-20261117065818 §3: gregale_browser opens its sessions the
		// same way.
		s.agentAPI.BrowserOpen = h.AdmitBrowserSession
		// ADR-20261210083758: its extract action, under the same switch.
		s.agentAPI.BrowserExtract = h.BrowserExtract
		// ADR-20261211201414 §6: its form and page actions, likewise.
		s.agentAPI.BrowserFormActions = h.BrowserFormActions
		// ADR-20261202083459 amendment 1: its request_help, which needs the
		// live view too.
		s.agentAPI.BrowserHelp = h.BrowserHelp && h.BrowserLive
		// Amendment 2: its type_secret, likewise.
		s.agentAPI.BrowserTypeSecret = h.BrowserTypeSecret
		// ADR-20261124075005 amendment 4: gregale_desktop, once desktops
		// are on.
		if h.DesktopBase {
			s.agentAPI.DesktopOpen = h.AdmitDesktopSession
			// ADR-20261027090016 amendment 4, rollout step 5: an agent
			// run's gregale_desktop, and its screenshots for the gateway.
			s.agentAPI.RunDesktopOpen, s.agentAPI.RunScreenshots = h.AdmitRunDesktopSession, h.RunActionScreenshot
			// Amendment 23: its steps action, once the runtime runs them.
			s.agentAPI.DesktopSteps = strings.TrimSpace(getenv("FAAS_AGENT_DESKTOP_STEPS")) == "1"
			// Amendment 25: find_text and clicks by text, likewise.
			s.agentAPI.DesktopText = strings.TrimSpace(getenv("FAAS_AGENT_DESKTOP_TEXT")) == "1"
			// Amendment 26: choose_file, likewise.
			s.agentAPI.DesktopChooseFile = strings.TrimSpace(getenv("FAAS_AGENT_DESKTOP_CHOOSE_FILE")) == "1"
			// Amendment 27: request_help and type_secret, likewise.
			s.agentAPI.DesktopHelp, s.agentAPI.DesktopTypeSecret = h.DesktopHelp, h.TypeSecrets
		}
		// ADR-20261207200000: gregale_sandbox, once its switch is on.
		if strings.TrimSpace(getenv("FAAS_AGENT_SANDBOX_TOOL")) == "1" {
			s.agentAPI.ExecOpen = h.AdmitExecSession
			// ADR-20261027090016 amendment 4, rollout step 5: an agent
			// run's gregale_sandbox, under the same switch.
			s.agentAPI.RunExecOpen = h.AdmitRunExecSession
		}
	}
	return nil
}

var sandboxArchiveControlTransport = sync.OnceValue(func() http.RoundTripper {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return http.DefaultTransport
	}
	transport := base.Clone()
	transport.Proxy = nil
	transport.DialContext = (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	transport.ResponseHeaderTimeout = api.SandboxWorkspacePersistTimeout()
	return transport
})

func persistSandboxJobWorkspace(ctx context.Context, gateways []string, fallback *api.Client, id, token, directory, attemptID string) (api.PersistSandboxWorkspaceResponse, error) {
	for _, base := range gateways {
		if err := ctx.Err(); err != nil {
			return api.PersistSandboxWorkspaceResponse{}, err
		}
		client := api.NewClient(base, "").SetCompletionCache(nil).WrapTransport(func(http.RoundTripper) http.RoundTripper {
			return sandboxArchiveControlTransport()
		})
		result, err := client.PersistSandboxJobArchive(ctx, id, token, directory, attemptID)
		if !sandboxes.ArchiveRequestUnsent(err) {
			return result, err
		}
	}
	if fallback != nil {
		return fallback.PersistSandboxJobArchive(ctx, id, token, directory, attemptID)
	}
	return api.PersistSandboxWorkspaceResponse{}, api.ErrCapacity("the sandbox compute gateway is unavailable")
}

// A private archive link carries its own snapshot-scoped authorization.
func (s *server) downloadSandboxArchive(w http.ResponseWriter, r *http.Request) {
	if s.sandboxAPI == nil {
		http.NotFound(w, r)
		return
	}
	s.sandboxAPI.DownloadArchive(w, r)
}

// sandboxRoute serves a sandbox route, or capacity_unavailable on an apid
// configured without them.
func (s *server) sandboxRoute(next func(*sandboxes.Handler, http.ResponseWriter, *http.Request, state.Account)) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if s.sandboxAPI == nil {
			api.WriteProblem(w, api.ErrCapacity("sandbox sessions are unavailable on this control-plane host"))
			return
		}
		if id := r.PathValue("id"); id != "" && strings.HasPrefix(r.URL.Path, "/v1/sandboxes/") {
			if s.sandboxAPI.Store != nil {
				session, err := s.sandboxAPI.Store.Sandbox(r.Context(), acct.ID, id)
				if err == nil && sandboxes.RepairSession(session) {
					s.notFound(w, "no such sandbox")
					return
				}
				if err != nil && !errors.Is(err, agentstore.ErrNotFound) {
					api.WriteProblem(w, api.ErrCapacity("could not read the sandbox"))
					return
				}
			}
			if prob := s.sandboxAPI.CheckJobSandboxAccess(r.Context(), acct.ID, id); prob != nil {
				api.WriteProblem(w, prob)
				return
			}
		}
		next(s.sandboxAPI, w, r, acct)
	}
}

func sandboxJobAdmissionDeadline(next accountHandler) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(api.SandboxJobSnapshotAdmissionTimeout))
		next(w, r, acct)
	}
}

// sandboxEphemeralShape is plan's ephemeral sandbox caps from the hot
// sandbox_ephemeral_shape key (ADR-20261128180407 §3); without runtime config,
// or with a stored value that no longer parses, the defaults apply.
func (s *server) sandboxEphemeralShape(plan api.Plan) api.SandboxEphemeralShape {
	var policy api.SandboxEphemeralShapePolicy
	if s.runtimeConfig != nil {
		if parsed, err := api.ParseSandboxEphemeralShapePolicy(s.runtimeConfig.Value(runtimeConfigSandboxEphemeralShape)); err == nil {
			policy = parsed
		}
	}
	return policy.For(plan)
}

// sandboxSDKArchive is the release's sandbox-sdk.tar beside the running apid.
func sandboxSDKArchive() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(exe), sandboxes.SDKArchiveName)
}

// sandboxReadableOrgApp implements sandboxes.Handler.ReadableOrgApp: a company
// organization's app that the account's current role may read.
func (s *server) sandboxReadableOrgApp(ctx context.Context, accountID, slug string) (string, error) {
	app, err := s.store.AppBySlug(ctx, slug)
	if errors.Is(err, state.ErrNotFound) || err == nil && app.OrgID == "" {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	org, err := s.store.OrgByID(ctx, app.OrgID)
	if err != nil {
		return "", err
	}
	standing, err := appaccess.Standing(ctx, s.store, accountID, app, authz.OrgActionReadApp)
	if err != nil || !standing || org.Personal {
		return "", err
	}
	return app.ID, nil
}

// sandboxCapabilityOn decides a sandbox capability's flag for the subject
// GET /v1/capabilities uses, the request's organization included, so a
// create and the view agree. A nil r decides by account and plan alone.
func (s *server) sandboxCapabilityOn(r *http.Request, acct state.Account, capability string) bool {
	return s.capGate == nil || s.capGate.Enabled(capability, flagSubject(r, acct))
}

// appSandboxRoute serves what sandbox sessions know of an app the account may
// read.
func (s *server) appSandboxRoute(next func(*sandboxes.Handler, http.ResponseWriter, *http.Request, state.Account, state.App)) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if s.sandboxAPI == nil {
			api.WriteProblem(w, api.ErrCapacity("sandbox sessions are unavailable on this control-plane host"))
			return
		}
		if app, ok := s.loadApp(w, r, acct, r.PathValue("slug")); ok {
			next(s.sandboxAPI, w, r, acct, app)
		}
	}
}
