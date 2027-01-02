package outbound

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/onebox-faas/faas/pkg/aimodels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/credhash"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/trace"
)

const (
	TokenHeader = "X-Gregale-Outbound-Token"
	AppHeader   = "X-Gregale-App-ID"
	Prefix      = "/i/"

	defaultMaxBodyBytes           int64 = 25 << 20
	defaultMaxResponseBytes       int64 = 25 << 20
	defaultMaxResponseHeaderBytes int64 = 64 << 10
	defaultMaxResponseHeaders           = 128
)

var errResponseBodyTooLarge = errors.New("outbound response body exceeds gateway limit")

var hopByHopHeaders = map[string]struct{}{
	"Connection": {}, "Keep-Alive": {}, "Proxy-Authenticate": {},
	"Proxy-Authorization": {}, "Te": {}, "Trailer": {},
	"Transfer-Encoding": {}, "Upgrade": {},
}

// Handler is an explicit request-aware outbound gateway. A request to
// /i/{integrationID}/path is sent only to that integration's configured origin.
type Handler struct {
	// aiAccountRates bounds each account's AI calls per second.
	aiAccountRates aiAccountRates
	// aiCustomers caches resolved X-Gregale-AI-Customer values
	// (ADR-20261212122309).
	aiCustomers aiCustomerCache
	// aiDrain ends billable AI calls still running when the daemon stops,
	// so they settle (DrainAICalls).
	aiDrain aiDrain
	// TenantUpgradeLinks, when set, adds a tenant's plan page to a refusal
	// by a daily AI limit its plan set (ADR-20261219084814 §5).
	TenantUpgradeLinks TenantUpgradeLinker
	tenantLinks        tenantLinkCache
	// Log, when set, records failures the caller only sees as a generic 503.
	Log                       *slog.Logger
	SimulationHandler         http.Handler
	Resolver                  Resolver
	Backend                   Backend
	Client                    *http.Client
	Metrics                   *Metrics
	MaxBodyBytes              int64
	MaxResponseBytes          int64
	MaxResponseHeaderBytes    int64
	MaxResponseHeaders        int
	IdentityVerifier          IdentityVerifier
	ExecutionIdentityVerifier ExecutionIdentityVerifier
	ExecutionAuthorizer       ExecutionAuthorizer
	// AgentRunAuthorizer and AgentRunSpend serve agent run relays (ADR-20261027090010
	// §7); without them agent run calls are refused.
	AgentRunAuthorizer AgentRunAuthorizer
	AgentRunSpend      AgentRunSpendLedger
	// MissionStops refuses model calls of an agent mission that reached its
	// budget or ended, for accounts MissionStopEnabled releases
	// (ADR-20261225073835 §6); either nil refuses none.
	MissionStops       MissionStops
	MissionStopEnabled func(accountID string, plan api.Plan) bool
	// Capabilities serves CapabilityMCPPath to agent runs (ADR-20261027090016);
	// without it the path is not found.
	Capabilities http.Handler
	// SandboxMCP serves CapabilityMCPPath to sandbox sessions
	// (ADR-20261231093237); without it a session reaches nothing here.
	SandboxMCP         http.Handler
	WorkflowAuthorizer WorkflowAuthorizer
	workflowClient     *http.Client
	CredentialResolver ManagedCredentialResolver
	// Routes resolves AI fallback routes (ADR-990); nil disables /r/.
	Routes RouteResolver
	// Prompts resolves managed prompts (ADR 20261114180740); nil disables
	// /p/.
	Prompts              PromptResolver
	managedAuthorization map[string]string
	responseCache        *outboundResponseCache
	// semanticIndex is the semantic cache's index (ADR 20261112194947).
	semanticIndex *aiSemanticIndex
	// vertexTokens caches exchanged Google access tokens (ADR-991).
	vertexTokens vertexTokenCache
	// keyPools holds local key cooldowns and round-robin positions.
	keyPools keyPoolState
	// AIGatewayEnabled is the AI gateway release gate (ADR-991). While it
	// is off, AI integrations and routes are refused rather than served
	// without their budgets and accounting. NewHandler turns it on; the
	// daemon sets it from its configuration, where it defaults to off.
	AIGatewayEnabled bool
	// AIGatewayRollout limits customer AI integrations to listed accounts
	// during the staged preview rollout; nil admits every account
	// (ADR-998).
	AIGatewayRollout AIGatewayRollout
	// AIGatewayFlags, when set, is the live ai_gateway platform flag
	// (ADR-1700). It replaces AIGatewayEnabled and AIGatewayRollout, so an
	// operator change applies to the next call without a restart.
	AIGatewayFlags *platformflags.Set
	// AgentContextTurns records AI calls of context runs, and
	// AgentContextsEnabled decides the agent-contexts capability for an
	// account (ADR-20261218233807 §4–5); either nil records nothing.
	AgentContextTurns    AgentContextTurnRecorder
	AgentContextsEnabled func(accountID string, plan api.Plan) bool
	// AgentContextPins resolves packages for X-Gregale-Agent-Context
	// injection (ADR-20261218233807 §3); nil answers 503 to that header.
	AgentContextPins AgentContextPinner
	contextRenders   contextRenders
	nearestRules     nearestRules
	storedRuns       runMemory[storedRun]
	Development      DevelopmentLedger
	// aiContainers charges each code-interpreter container once per
	// session window (ADR-1433).
	aiContainers aiContainerSessions
	// promptPrefixes remembers repeated prompt prefixes for automatic
	// prompt caching (ADR-1437).
	promptPrefixes promptPrefixes
	// routeRandom replaces the routing draw in tests (ADR-1434).
	routeRandom func(int) int
}

// aiGatewayOn reports the AI gateway kill switch.
func (h *Handler) aiGatewayOn() bool {
	if h.AIGatewayFlags != nil {
		return h.AIGatewayFlags.Snapshot().GloballyEnabled(platformflags.AIGateway)
	}
	return h.AIGatewayEnabled
}

// ManagedCredentialResolver supplies a customer-sealed Authorization value
// only inside outboundd. It must never return this value to the caller app.
type ManagedCredentialResolver interface {
	Authorization(context.Context, string) (string, error)
}

// SetManagedAuthorizations configures provider Authorization values held by
// outboundd. Call it before serving requests. Values are copied so callers
// cannot change a live handler's credentials through the input map.
func (h *Handler) SetManagedAuthorizations(values map[string]string) error {
	if h == nil {
		return errors.New("outbound handler is nil")
	}
	copyValues := make(map[string]string, len(values))
	for integrationID, value := range values {
		if strings.TrimSpace(integrationID) == "" || !ValidManagedAuthorization(value) {
			return errors.New("outbound managed authorization has an invalid integration ID or value")
		}
		copyValues[integrationID] = value
	}
	h.managedAuthorization = copyValues
	return nil
}

// ValidManagedAuthorization accepts one bounded HTTP Authorization value.
// Never include the value in an error: it is a provider credential.
func ValidManagedAuthorization(value string) bool {
	if value == "" || len(value) > ManagedAuthorizationMaxBytes || strings.TrimSpace(value) != value {
		return false
	}
	for i := range len(value) {
		if value[i] < 0x20 || value[i] > 0x7e {
			return false
		}
	}
	return true
}

func NewHandler(resolver Resolver, backend Backend, client *http.Client) (*Handler, error) {
	if resolver == nil || backend == nil {
		return nil, errors.New("outbound resolver and backend are required")
	}
	if client == nil {
		defaultTransport, ok := http.DefaultTransport.(*http.Transport)
		if !ok {
			defaultTransport = &http.Transport{}
		}
		transport := defaultTransport.Clone()
		// Do not inherit HTTP(S)_PROXY from the daemon environment: a proxy
		// would resolve the destination outside this process's public-IP guard.
		transport.Proxy = nil
		transport.DialContext = NewPublicDestinationDialer().DialContext
		transport.DialTLSContext = nil
		transport.TLSClientConfig = nil
		client = &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	} else {
		clone := *client
		// A shared cookie jar could leak one integration's provider session to
		// another. The gateway is token/header based, so cookies are disabled.
		clone.Jar = nil
		// Redirects would turn a fixed-origin policy into an origin hop and
		// can replay a request body. The gateway owns this invariant even when
		// a caller supplies a custom HTTP client.
		clone.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client = &clone
	}
	if client.Transport == nil {
		client.Transport = http.DefaultTransport
	}
	workflowClient := newWorkflowHTTPClient(client)
	client.Transport = newDependencyTransport(client.Transport)
	responseCache, err := newOutboundResponseCache()
	if err != nil {
		return nil, errors.New("outbound response cache key could not be initialized")
	}
	return &Handler{
		Resolver:               resolver,
		Backend:                backend,
		Client:                 client,
		workflowClient:         workflowClient,
		responseCache:          responseCache,
		semanticIndex:          newAISemanticIndex(),
		MaxBodyBytes:           defaultMaxBodyBytes,
		MaxResponseBytes:       defaultMaxResponseBytes,
		MaxResponseHeaderBytes: defaultMaxResponseHeaderBytes,
		MaxResponseHeaders:     defaultMaxResponseHeaders,
		AIGatewayEnabled:       true,
	}, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if principal, ok := relayPrincipalFromContext(r.Context()); ok && principal.rehearsalRunID != "" {
		if h.SimulationHandler == nil {
			writeProblem(w, http.StatusServiceUnavailable, "rehearsal_simulation_unavailable", "Rehearsal simulation unavailable", "")
			return
		}
		h.SimulationHandler.ServeHTTP(w, r)
		return
	}
	if _, ok := relaySandboxFromContext(r.Context()); ok {
		h.serveSandbox(w, r)
		return
	}
	if r.URL.Path == "/readyz" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeProblem(w, http.StatusMethodNotAllowed, "outbound_method_not_allowed", "Only GET and HEAD are supported for readiness", "")
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = io.WriteString(w, "ok\n")
		}
		return
	}
	if r.Method == http.MethodConnect {
		writeProblem(w, http.StatusMethodNotAllowed, "outbound_method_not_allowed", "CONNECT is not supported", "")
		return
	}
	if r.URL.EscapedPath() == CapabilityMCPPath && h.Capabilities != nil {
		h.Capabilities.ServeHTTP(w, r)
		return
	}
	if strings.HasPrefix(r.URL.EscapedPath(), taskRolloutPrefix) {
		h.serveTaskRollout(w, r)
		return
	}
	if strings.HasPrefix(r.URL.EscapedPath(), RoutePrefix) {
		h.serveRoute(w, r)
		return
	}
	if strings.HasPrefix(r.URL.EscapedPath(), api.OutboundAIPromptPrefix) {
		h.servePrompt(w, r)
		return
	}
	// Split before unescaping so an encoded slash remains part of a provider
	// path segment instead of becoming a different resource hierarchy.
	id, path, ok := parsePath(r.URL.EscapedPath())
	id, pathErr := url.PathUnescape(id)
	if !ok || pathErr != nil {
		writeProblem(w, http.StatusNotFound, "outbound_integration_not_found", "Outbound integration not found", "")
		return
	}
	integration, err := h.Resolver.Integration(r.Context(), id)
	if errors.Is(err, ErrIntegrationNotFound) {
		writeProblem(w, http.StatusNotFound, "outbound_integration_not_found", "Outbound integration not found", "")
		return
	}
	if errors.Is(err, ErrIntegrationDisabled) {
		writeProblem(w, http.StatusServiceUnavailable, "outbound_integration_disabled", "Outbound integration is disabled", "60")
		return
	}
	if err != nil {
		writeProblem(w, http.StatusServiceUnavailable, "outbound_integration_unavailable", "Outbound integration is unavailable", "1")
		return
	}
	metricIntegrationID := integration.MetricLabel()
	if integration.OwnerKind == IntegrationOwnerCustomer && accountSuspended(integration.AccountStatus) {
		// ADR 20261027132936: a suspended account's integrations call nothing,
		// from its apps or from outside with an access token.
		h.Metrics.ObserveRejection(metricIntegrationID, "account_suspended")
		writeProblem(w, http.StatusForbidden, "outbound_account_suspended", "The account is suspended", "")
		return
	}
	if integration.AIProvider != "" && !h.aiGatewayOn() {
		h.Metrics.ObserveRejection(metricIntegrationID, "ai_gateway_disabled")
		writeProblem(w, http.StatusServiceUnavailable, "outbound_ai_gateway_disabled", "The AI gateway is not enabled on this platform", "")
		return
	}
	access, _ := accessTokenFromContext(r.Context())
	dev := access.development
	if dev != nil {
		if !h.allowsDevelopment(dev, integration, path) {
			writeProblem(w, 403, "outbound_ai_development_scope", "Development access is unavailable", "")
			return
		}
		// The scope has a private metadata log. Never write content, exports,
		// online samples or semantic entries into the app's production stores.
		integration.AIRequestLogEnabled, integration.AIRequestLogContent, integration.AILogExport = false, false, false
		integration.AISemanticCache, integration.AIAutoPromptCache, integration.AIOnlineEvalPercent = nil, false, 0
		integration.MaxRetries = 0
	} else if integration.AIProvider != "" && !h.aiGatewayAdmitsAccount(integration) && !h.aiAgentAllowed(r, integration, path) {
		// ADR-998: the staged rollout and the account's plan.
		h.Metrics.ObserveRejection(metricIntegrationID, "ai_gateway_not_enabled_for_account")
		writeProblem(w, http.StatusForbidden, "outbound_ai_gateway_unavailable", "The AI gateway is not enabled for this account", "")
		return
	}
	// ADR-997: the replay worker calls in process for an account's own
	// customer AI integrations; nothing else can carry its principal.
	replay, isReplay := replayPrincipalFromContext(r.Context())
	if isReplay && !replayAllowed(integration, replay) {
		writeProblem(w, http.StatusForbidden, "outbound_replay_not_authorized", "The replay cannot use this outbound integration", "")
		return
	}
	// ADR-1340, ADR-1431: the gateway's own checks, evaluations and batch
	// reads call in process for the account's own customer AI
	// integrations, like a replay.
	internal, isInternal := internalPrincipalFromContext(r.Context())
	if internal.trial != nil || internal.comparison != nil {
		// Trials and comparisons must reach the model on every call: a cached
		// answer would be scored as the model's. Keep their data (captured
		// production prompts, for comparisons) out of request logs, exports,
		// online samples and the production response cache.
		integration.AIRequestLogEnabled, integration.AIRequestLogContent, integration.AILogExport = false, false, false
		integration.AISemanticCache, integration.AIAutoPromptCache, integration.AIOnlineEvalPercent = nil, false, 0
	}
	if isInternal && !internalAllowed(integration, internal) {
		writeProblem(w, http.StatusForbidden, "outbound_internal_not_authorized", "The gateway's own call cannot use this outbound integration", "")
		return
	}
	// ADR-20261019152416: the gateway's own probe of an enforced candidate's
	// binding calls in process as the candidate's app.
	qualification, isQualification := qualificationPrincipalFromContext(r.Context())
	if isQualification && !qualificationAllowed(integration, qualification, r.Method, path) {
		writeProblem(w, http.StatusForbidden, "outbound_qualification_not_authorized", "The qualification probe cannot use this outbound integration", "")
		return
	}
	var workflowIdentity *WorkflowIdentity
	var executionIdentity ExecutionIdentity
	var isExecution bool
	agentRun, isAgentRun := relayAgentRunFromContext(r.Context())
	if !isReplay && !isInternal && !isQualification && !isAgentRun {
		if workflowIdentity, ok = h.callerWorkflowIdentity(w, r, integration, path); !ok {
			return
		}
		if executionIdentity, isExecution, ok = h.callerExecutionIdentity(w, r, integration); !ok {
			return
		}
		if isExecution && dev == nil && integration.AIAgentAllowance && !h.aiGatewayAdmitsAccount(integration) {
			// The agent allowance is for an app's own calls, not Runs.
			writeProblem(w, http.StatusForbidden, "outbound_ai_gateway_unavailable", "The AI gateway is not enabled for this account", "")
			return
		}
	}
	var agentRunGrant AgentRunGrant
	var runCall *runModelCall
	appID := ""
	// callerInstance is the calling app instance a verified workload
	// identity names, which attributes AI calls to its deployment (ADR
	// 20261022153155).
	callerInstance := ""
	principalID := ""
	if isReplay {
		principalID = "replay:" + replay.replayID
	} else if isInternal {
		principalID = internal.caller + ":" + internal.accountID
	} else if isAgentRun {
		if agentRunGrant, ok = h.authorizeAgentRun(w, r, agentRun, integration); !ok {
			return
		}
		principalID = AgentRunPrincipalPrefix + agentRun.RunID
		if runCallsModel(r, integration, path) {
			runCall = &runModelCall{ResponseWriter: w, run: agentRun, provider: integration.AIProvider}
			w = runCall
			defer h.noteRefusal(r.Context(), runCall)
		}
		if agentRunGrant.CustomerKey {
			if !h.guardCustomerKeyOrigin(w, integration, metricIntegrationID) {
				return
			}
			integration = withoutSellerCost(integration)
			r = r.WithContext(withCustomerKeyCall(r.Context()))
		}
	} else if isQualification {
		appID = qualification.appID
		principalID = "qualification:" + qualification.requestID
	} else if isExecution {
		if h.ExecutionAuthorizer == nil {
			writeProblem(w, http.StatusServiceUnavailable, "outbound_execution_authorization_unavailable", "Runs outbound authorization is unavailable", "1")
			return
		}
		allowed, authorizeErr := h.ExecutionAuthorizer.AuthorizeExecution(r.Context(), executionIdentity, integration.ID)
		if authorizeErr != nil {
			writeProblem(w, http.StatusServiceUnavailable, "outbound_execution_authorization_unavailable", "Runs outbound authorization is unavailable", "1")
			return
		}
		if !allowed {
			writeProblem(w, http.StatusForbidden, "outbound_execution_not_authorized", "This Run is not authorized for the outbound integration", "")
			return
		}
		principalID = "execution:" + executionIdentity.ExecutionID
	} else if workflowIdentity != nil {
		appID = workflowIdentity.AppID
		principalID = "workflow:" + workflowIdentity.RunID
	} else {
		appID, callerInstance, ok = h.callerAppID(w, r, integration)
		if !ok {
			return
		}
		if !integration.AllowsApp(appID) {
			writeProblem(w, http.StatusForbidden, "outbound_app_not_attached", "The app is not attached to this outbound integration", "")
			return
		}
		principalID = appID
	}
	if integration.AIProvider != "" && path == AIFeedbackPath && !isReplay && !isInternal {
		h.serveAIFeedback(w, r, integration, appID)
		return
	}
	var allowedRoute bool
	if isExecution || isAgentRun || isReplay || isInternal {
		allowedRoute = integration.AllowsRequest(r.Method, path)
	} else {
		allowedRoute = integration.AllowsAppRequest(appID, r.Method, path)
	}
	if !allowedRoute || (integration.ProviderAuthMode == ProviderAuthManaged && hasMethodOverride(r)) {
		writeProblem(w, http.StatusForbidden, "outbound_route_not_allowed", "Outbound method or path is not allowed", "")
		return
	}
	// ADR 20261027132936 amendment 2: one account's AI calls per second
	// across all its integrations, counted only once the caller is
	// authorized so nobody else can spend an account's allowance. The
	// gateway's own checks and probes are not the account's traffic.
	if integration.AIProvider != "" && integration.OwnerKind == IntegrationOwnerCustomer && !isInternal && !isQualification &&
		!h.aiAccountRates.allow(integration.AccountID, integration.AccountPlan, time.Now()) {
		h.Metrics.ObserveRejection(metricIntegrationID, "outbound_ai_account_rate_limited")
		w.Header().Set(outboundRejectionHeader, "outbound_ai_account_rate_limited")
		writeProblem(w, http.StatusTooManyRequests, "outbound_ai_account_rate_limited",
			"The account's AI calls per second are at the plan limit", "1")
		return
	}
	if integration.GregaleSupplied() {
		if !h.suppliedModelsOn(integration) {
			h.Metrics.ObserveRejection(metricIntegrationID, codeSuppliedUnavailable)
			w.Header().Set("X-Gregale-Outbound-Rejection", codeSuppliedUnavailable)
			writeProblem(w, http.StatusForbidden, codeSuppliedUnavailable, "Models supplied by Gregale are not available to this account", "")
			return
		}
		if r.Method == http.MethodGet && path == aimodels.PathModels {
			writeSuppliedModels(w, integration)
			return
		}
	}
	aiEndUser, aiAffinity, ok := aiCallerKeys(r, integration)
	if !ok {
		h.Metrics.ObserveRejection(metricIntegrationID, "outbound_ai_user_invalid")
		writeProblem(w, http.StatusBadRequest, "outbound_ai_user_invalid",
			"X-Gregale-AI-User and X-Gregale-AI-Session must each be one ID of 1 to 64 letters, digits or . _ : @ + = / | -", "")
		return
	}
	// ADR-20261212122309: the platform tenant the call serves.
	// An agent run's customer is the tenant agentd started it for, never a
	// value the guest sends (ADR-20261222164500 §2).
	aiCustomer, customerProblem := agentRunGrant.TenantID, (*aiCustomerProblem)(nil)
	if !isAgentRun {
		aiCustomer, customerProblem = h.aiCallCustomer(r.Context(), r, integration)
	}
	if customerProblem != nil {
		h.Metrics.ObserveRejection(metricIntegrationID, customerProblem.code)
		writeProblem(w, customerProblem.status, customerProblem.code, customerProblem.title, "")
		return
	}
	aiTags, ok := aiCallTags(r, integration)
	if !ok {
		h.Metrics.ObserveRejection(metricIntegrationID, "outbound_ai_tags_invalid")
		writeProblem(w, http.StatusBadRequest, "outbound_ai_tags_invalid",
			"X-Gregale-AI-Tags must be one header of at most 5 key=value tags with distinct keys: keys of 1 to 32 lowercase "+
				"letters, digits, _ . or - starting with a letter, values of 1 to 64 letters, digits or . _ : @ + / -", "")
		return
	}
	// ADR 20261020202035: the call's AI trace, kept when the integration
	// records traces.
	aiTrace, ok := aiCallTrace(r, integration)
	if !ok {
		h.Metrics.ObserveRejection(metricIntegrationID, "outbound_ai_trace_invalid")
		writeProblem(w, http.StatusBadRequest, "outbound_ai_trace_invalid",
			"X-Gregale-AI-Trace must be one ID of 1 to 64 letters, digits or . _ : @ + = / | -", "")
		return
	}
	var taskTrace string
	if dev == nil && !isInternal && !isReplay && !isQualification {
		taskTrace = h.taskTrace(integration, aiTrace)
	}
	if dev != nil || !integration.recordsAITraces() {
		aiTrace = ""
	}
	// ADR 20261019072722: a WebSocket upgrade on an AI integration is a
	// realtime session, metered or let through unmetered, or refused.
	realtime, realtimeRejection := planRealtime(r, integration, path)
	if realtimeRejection != nil {
		h.Metrics.ObserveRejection(metricIntegrationID, realtimeRejection.code)
		writeProblem(w, realtimeRejection.status, realtimeRejection.code, realtimeRejection.title, "")
		return
	}
	var managedAuthorization string
	var poolKeys []ManagedKey
	if integration.ProviderAuthMode == ProviderAuthManaged && integration.CredentialSource != CredentialSourceCustomerSealed && !integration.GregaleSupplied() {
		managedAuthorization = h.managedAuthorization[integration.ID]
		if !ValidManagedAuthorization(managedAuthorization) {
			writeProblem(w, http.StatusServiceUnavailable, "outbound_provider_credential_unavailable", "Outbound provider credential is unavailable", "1")
			return
		}
	}
	if h.MaxBodyBytes > 0 && r.ContentLength > h.MaxBodyBytes {
		writeProblem(w, http.StatusRequestEntityTooLarge, "outbound_request_too_large", "Outbound request body exceeds the gateway limit", "")
		return
	}
	if h.MaxBodyBytes > 0 && r.Body != nil && r.Body != http.NoBody {
		// ContentLength is -1 for chunked requests. Always wrap the body so
		// the same cap applies when the caller omits a length or lies about it.
		r.Body = http.MaxBytesReader(w, r.Body, h.MaxBodyBytes)
	}
	aiReq, aiForm, err := readAIRequest(r, integration, path)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeProblem(w, http.StatusRequestEntityTooLarge, "outbound_request_too_large", "Outbound request body exceeds the gateway limit", "")
			return
		}
		writeProblem(w, http.StatusBadRequest, "outbound_request_unreadable", "Outbound request body could not be read", "")
		return
	}
	// ADR-20261218233807 §3: an opted-in call gets its context's pinned
	// files as the first system block, before guardrails and admission.
	runCaller := contextRunCaller{}
	if isAgentRun {
		runCaller.agentRunID = agentRun.RunID
	} else if isExecution {
		runCaller.executionID = executionIdentity.ExecutionID
	}
	var injection *contextInjection
	if !isReplay && !isInternal {
		_, runKey := contextRunKey(r, runCaller)
		if injection, ok = h.injectAgentContext(w, r, integration, boundContext(integration, appID, agentRunGrant), path, aiReq, runKey); !ok {
			h.Metrics.ObserveRejection(metricIntegrationID, "agent_context_injection")
			return
		}
	}
	bindingAppID := ""
	var bindingDailyRequestLimit, bindingDailyAITokenLimit *int64
	_, explicitlyBound := integration.BindingAppIDs[appID]
	if appID != "" && (integration.OwnerKind == IntegrationOwnerCustomer || explicitlyBound) {
		bindingAppID = appID
		bindingDailyRequestLimit = integration.BindingDailyRequestLimits[appID]
		bindingDailyAITokenLimit = integration.BindingDailyAITokenLimits[appID]
	}
	// ADR-991: guardrails run before admission; the plan carries the call's
	// reservation into it.
	if internal.trial != nil {
		bindingAppID = internal.trial.app
		bindingDailyRequestLimit = integration.BindingDailyRequestLimits[bindingAppID]
		bindingDailyAITokenLimit = integration.BindingDailyAITokenLimits[bindingAppID]
	}
	if integration.GregaleSupplied() {
		var refused *aiCallRejection
		if integration, refused = selectSuppliedModel(r, integration, path, aiReq); refused != nil {
			h.Metrics.ObserveRejection(metricIntegrationID, refused.code)
			w.Header().Set("X-Gregale-Outbound-Rejection", refused.code)
			writeProblem(w, refused.status, refused.code, refused.title, "")
			return
		}
	}
	aiPlan, rejection := planAICall(r, integration, bindingAppID, path, aiReq, aiForm)
	if aiPlan != nil {
		h.observeContentPolicy(w, metricIntegrationID, aiPlan.content)
		if aiPlan.unmetered {
			// ADR-1432: the AI policy lets this write through outside the caps.
			w.Header().Set(AIUnmeteredHeader, "allowed")
			h.Metrics.ObserveAIUnmetered(metricIntegrationID)
		}
	}
	if rejection == nil {
		// ADR 20261027132936: a cost cap cannot count a model with no price.
		rejection = checkAICallPriced(integration, aiPlan, aiEndUser, aiTags, aiTrace)
	}
	if runCall != nil && aiPlan != nil {
		runCall.model = aiPlan.facts.model
	}
	if rejection != nil {
		h.Metrics.ObserveRejection(metricIntegrationID, rejection.code)
		w.Header().Set(outboundRejectionHeader, rejection.code)
		writeProblem(w, rejection.status, rejection.code, rejection.title, "")
		return
	}
	if agentRunGrant.CustomerKey && !h.guardCustomerKeyEndpoint(w, r.Method, path, realtime, aiPlan, metricIntegrationID) {
		return
	}
	if !isInternal && !isReplay && !isQualification && missionStoppable(aiPlan, realtime) {
		var missionRun *AgentRunIdentity
		if isAgentRun {
			missionRun = &agentRun
		}
		if !h.admitMissionCall(w, r, integration, missionRun, aiTags, metricIntegrationID) {
			return
		}
	}
	if dev != nil {
		if !h.reserveDevelopment(w, r, dev, integration, aiPlan, aiReq) {
			return
		}
		defer h.finishDevelopment(r.Context(), dev)
	}
	marks := h.applyPromptCache(r, integration, aiPlan, aiReq)
	if markInjectedBreakpoint(injection, aiReq) {
		marks = append(marks, promptCacheMarkContext)
	}
	if len(marks) > 0 {
		// ADR-1437: the breakpoints the gateway added for the provider's cache.
		w.Header().Set(AIPromptCacheHeader, strings.Join(marks, ","))
		for _, mark := range marks {
			h.Metrics.ObserveAIPromptCacheMark(metricIntegrationID, mark)
		}
	}
	// ADR-20261218233807 §4: the call's context run, segmented when it settles.
	contextRun, ok := h.contextRunFor(w, r, integration, aiPlan, aiReq, runCaller, injection)
	if !ok {
		h.Metrics.ObserveRejection(metricIntegrationID, "agent_context_run_invalid")
		return
	}
	// ADR-1431: a batch creation is admitted at the batch's estimate.
	var batch *AIBatch
	if aiPlan != nil && aiPlan.endpoint.batch {
		if agentRunGrant.TenantID != "" {
			// A run counts a batch at its reservation, which is mostly more
			// than it costs; a customer's run is charged and reported by what
			// it used (ADR-20261222164500 §2).
			h.Metrics.ObserveRejection(metricIntegrationID, "outbound_agent_run_batch_unsupported")
			writeProblem(w, http.StatusForbidden, "outbound_agent_run_batch_unsupported",
				"An agent run for a customer cannot create AI batches: their real cost is known only after the run", "")
			return
		}
		if batch, ok = h.planBatch(w, r, integration, aiPlan, aiReq, path, appID, bindingAppID, metricIntegrationID); !ok {
			return
		}
		// ADR-20261212122309: the batch's settled use is the customer's.
		batch.PlatformTenantID = aiCustomer
	}
	if internal.trial != nil && !h.admitTrial(internal.trial, integration, aiPlan, aiReq) {
		writeProblem(w, http.StatusForbidden, "outbound_trial_unavailable", "Model trial unavailable", "")
		return
	}
	if isInternal && internal.comparison != nil && !h.admitComparison(w, internal, integration, aiPlan) {
		return
	}
	var reserve aiReservation
	var guard AIGuardrails
	if aiPlan != nil {
		reserve, guard = aiPlan.reserve, aiPlan.guard
	}
	spec := AdmissionSpec{
		IntegrationID: integration.ID, RatePerSecond: integration.RatePerSecond,
		Burst: integration.Burst, MaxInFlight: integration.MaxInFlight,
		DailyRequestLimit:              integration.DailyRequestLimit,
		DailyAITokenLimit:              copyInt64Pointer(integration.DailyAITokenLimit),
		BindingDailyAITokenLimit:       copyInt64Pointer(bindingDailyAITokenLimit),
		DailyAICostLimit:               copyInt64Pointer(integration.DailyAICostLimit),
		MonthlyAICostLimit:             copyInt64Pointer(integration.MonthlyAICostLimit),
		AIReservedTokens:               reserve.tokens,
		AIReservedCostMillicents:       reserve.cost,
		BindingRequestsPerMinute:       copyInt64Pointer(guard.RequestsPerMinute),
		BindingTokensPerMinute:         copyInt64Pointer(guard.TokensPerMinute),
		AIEndUser:                      aiEndUser,
		UserDailyAITokenLimit:          copyInt64Pointer(integration.AIUserDailyTokenLimit),
		UserDailyAICostLimit:           copyInt64Pointer(integration.AIUserDailyCostLimit),
		AICustomer:                     aiCustomer,
		CustomerDailyAITokenLimit:      copyInt64Pointer(integration.AICustomerDailyTokenLimit),
		CustomerDailyAICostLimit:       copyInt64Pointer(integration.AICustomerDailyCostLimit),
		AITags:                         aiTags,
		AITagDailyCostLimits:           tagDailyCostLimits(integration, aiTags),
		AITraceID:                      aiTrace,
		AITraceLimits:                  integration.traceLimits(),
		AITraceNamed:                   aiTrace != "" && r.Header.Get(api.OutboundAITraceHeader) != "",
		BindingAppID:                   bindingAppID,
		BindingDailyRequestLimit:       copyInt64Pointer(bindingDailyRequestLimit),
		CircuitBreakerFailureThreshold: integration.CircuitBreakerFailureThreshold,
		CircuitBreakerOpenSeconds:      integration.CircuitBreakerOpenSeconds,
		RetryBudgetPerMinute:           integration.RetryBudgetPerMinute,
		LeaseTTL:                       integration.RequestTimeout,
		PolicyRevision:                 integration.PolicyRevision,
		AgentRun:                       isAgentRun,
		GatewayOwn:                     (isInternal || isReplay) && appID == "",
		CustomerKey:                    agentRunGrant.CustomerKey,
	}
	if integration.Supplied != nil {
		spec.SupplierID = integration.Supplied.SupplierID
	}
	if aiPlan != nil && aiPlan.endpoint.billable() && batch == nil && realtime == realtimeNone {
		spec.lost = newAILostCall(r.Context(), integration, appID, callerInstance, taskTrace).reserving(reserve, aiPlan.facts.model)
	}
	decision, err := h.Backend.Admit(r.Context(), spec)
	if err == nil && !decision.Granted && batch == nil && realtime == realtimeNone {
		decision, err = h.admitWithOutputCap(w, r, spec, decision, integration, aiPlan, aiReq)
	}
	if err != nil {
		if h.Log != nil {
			h.Log.Warn("outbound: admission failed", "integration_id", metricIntegrationID, "principal", principalID, "err", err)
		}
		h.Metrics.ObserveAdmission(metricIntegrationID, "error")
		h.Metrics.ObserveRejection(metricIntegrationID, "backend_unavailable")
		writeProblem(w, http.StatusServiceUnavailable, "outbound_admission_unavailable", "Outbound admission is temporarily unavailable", "1")
		return
	}
	if !decision.Granted {
		h.Metrics.ObserveAdmission(metricIntegrationID, "rejected")
		h.Metrics.ObserveRejection(metricIntegrationID, decision.Reason)
		if decision.Reason == ReasonAppNotAttached {
			writeProblem(w, http.StatusForbidden, "outbound_app_not_attached", "The app is not attached to this outbound integration", "")
			return
		}
		retry := retryAfterSeconds(decision.RetryAfter)
		if traceRejection(decision.Reason) || strings.HasSuffix(decision.Reason, ReasonReservationSuffix) {
			// Retrying the same call cannot succeed: a trace cap, or a
			// reservation larger than the budget left until it resets.
			retry = ""
		}
		w.Header().Set("X-Gregale-Outbound-Rejection", decision.Reason)
		if decision.AICustomerLimit != nil {
			// ADR-20261212122309: the customer's limit and use today;
			// ADR-20261219084814 §5: its plan page when its plan set it.
			upgradeURL := ""
			if decision.AICustomerLimit.FromPlan {
				upgradeURL = h.tenantUpgradeURL(r.Context(), integration.AccountID, spec.AICustomer)
			}
			writeAICustomerLimitRefusal(w, decision.AICustomerLimit, retry, upgradeURL)
			return
		}
		writeAdmissionRefusal(w, decision.Reason, retry)
		return
	}
	if integration.Supplied != nil {
		// Cooldown and breaker state belong to the integration, whose models
		// can have different suppliers: one failing must not stop the others.
		decision.CircuitBreakerFailureThreshold = 0
	}
	h.Metrics.ObserveAdmission(metricIntegrationID, "granted")
	h.Metrics.IncInFlight(metricIntegrationID)
	var aiCallID string
	if aiPlan != nil {
		// ADR 20261021171712: the call's ID, which feedback names.
		if dev != nil {
			aiCallID = dev.id
		} else {
			aiCallID = uuid.NewString()
		}
		w.Header().Set(api.OutboundAICallHeader, aiCallID)
	}

	ctx := r.Context()
	requestTimeout := decision.RequestTimeout
	if requestTimeout <= 0 {
		requestTimeout = integration.RequestTimeout
	}
	if _, public := accessTokenFromContext(r.Context()); public {
		requestTimeout = publicHeaderTimeout(requestTimeout)
	}
	// ADR 20261027132936: a billable AI call's request timeout bounds the
	// wait for its response headers; its answer may take longer.
	var aiCall *aiCallContext
	if aiPlan != nil && aiPlan.endpoint.billable() && batch == nil && realtime == realtimeNone {
		aiCall = newAICallContext(ctx, requestTimeout, time.Now())
		defer aiCall.Close()
		// Deferred before the settlement, so it runs after it.
		defer h.aiDrain.track(aiCall)()
		ctx = aiCall //nolint:contextcheck // aiCall is derived from ctx through context.WithDeadline and WithCancelCause.
		defer h.renewAILease(integration.ID, decision.LeaseID, requestTimeout)()
	} else if requestTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, requestTimeout)
		defer cancel()
	}
	// ADR 20261027132936: a billable call the provider received settles
	// even when its answer never comes back.
	var requestSent atomic.Bool
	var unsettled atomic.Bool
	defer func() {
		h.Metrics.DecInFlight(metricIntegrationID)
		if unsettled.Load() && spec.lost != nil {
			// Its settlement failed; the lost call sweep settles it.
			return
		}
		// A call answered from the cache or refused here costs the account none
		// of its agent allowance.
		h.releaseLease(ctx, integration.ID, decision.LeaseID, integration.AIAgentAllowance && !requestSent.Load())
	}()
	if isAgentRun {
		if !h.checkAgentRunLoop(ctx, w, agentRun, agentRunGrant, aiReq, metricIntegrationID) {
			return
		}
		if !h.reserveAgentRunSpend(ctx, w, r, admittedAgentRunCall{run: agentRun, grant: agentRunGrant, integration: integration, plan: aiPlan,
			ai: aiReq, lost: spec.lost, leaseID: decision.LeaseID, timeout: requestTimeout, metricID: metricIntegrationID}) {
			return
		}
		// Settlement, deferred later, runs first and turns the reservation
		// into spend; this frees it when nothing settled.
		defer h.releaseAgentRunSpend(context.WithoutCancel(ctx), decision.LeaseID, metricIntegrationID)
		if !h.noteAgentRunAction(ctx, w, agentRun, modelCallActs(r, aiPlan, aiReq, batch != nil || realtime != realtimeNone)) {
			return
		}
	}
	if batch != nil {
		// The batch's reservation is stored before the provider sees the
		// batch, so no batch the provider runs is ever uncounted.
		if !h.reserveBatch(ctx, w, *batch, metricIntegrationID) {
			return
		}
		defer h.dropUnconfirmedBatch(ctx, batch)
	}
	var moderation aiModerationOutcome
	if integration.Supplied != nil {
		if managedAuthorization, ok = h.prepareSuppliedCall(ctx, w, integration, aiPlan, aiReq); !ok {
			return
		}
	}
	if agentRunGrant.CustomerKey {
		if managedAuthorization, ok = h.customerKeyAuthorization(ctx, w, integration, agentRunGrant.TenantID); !ok {
			return
		}
	} else if integration.ProviderAuthMode == ProviderAuthManaged && integration.CredentialSource == CredentialSourceCustomerSealed {
		if h.CredentialResolver == nil {
			writeProblem(w, http.StatusServiceUnavailable, "outbound_provider_credential_unavailable", "Outbound provider credential is unavailable", "1")
			return
		}
		if pool, ok := h.CredentialResolver.(ManagedKeyPoolResolver); ok && h.aiGatewayOn() {
			// ADR-991: a pool of keys rotates per call and on 429s.
			keys, poolErr := pool.Authorizations(ctx, integration.ID)
			if keys = validManagedKeys(keys); poolErr == nil && len(keys) > 0 {
				poolKeys = h.keyPools.order(integration.ID, keys, time.Now(), aiAffinity)
				managedAuthorization = poolKeys[0].Value
			}
		} else {
			managedAuthorization, err = h.CredentialResolver.Authorization(ctx, integration.ID)
			if err != nil {
				managedAuthorization = ""
			}
		}
		if !ValidManagedAuthorization(managedAuthorization) {
			writeProblem(w, http.StatusServiceUnavailable, "outbound_provider_credential_unavailable", "Outbound provider credential is unavailable", "1")
			return
		}
	}
	if workflowIdentity != nil && workflowIdentity.Attempt > 1 && !h.consumeRetryBudget(ctx, integration.ID, metricIntegrationID, decision.RetryBudgetPerMinute) {
		writeProblem(w, http.StatusTooManyRequests, "outbound_retry_budget_exhausted", "Outbound retry budget is exhausted", "60")
		return
	}
	upstreamStarted := time.Now()
	upstreamURL, err := targetURL(integration.Origin, path, r.URL.RawQuery)
	if err != nil {
		h.Metrics.ObserveUpstreamError(metricIntegrationID, time.Since(upstreamStarted))
		writeProblem(w, http.StatusBadGateway, "outbound_target_invalid", "Outbound integration target is invalid", "")
		return
	}
	dependencyCtx, dependencySpan := trace.StartSpan(ctx, dependencySpanName(integration), dependencySpanAttributes(integration, appID)...)
	defer dependencySpan.End()
	if aiCall != nil {
		dependencyCtx = httptrace.WithClientTrace(dependencyCtx, &httptrace.ClientTrace{
			WroteRequest: func(info httptrace.WroteRequestInfo) {
				if info.Err == nil {
					requestSent.Store(true)
				}
			},
		})
	}
	upstreamReq, err := http.NewRequestWithContext(dependencyCtx, r.Method, upstreamURL, r.Body)
	if err != nil {
		dependencySpan.RecordError(err)
		dependencySpan.SetStatus(codes.Error, "request construction failed")
		h.Metrics.ObserveUpstreamError(metricIntegrationID, time.Since(upstreamStarted))
		writeProblem(w, http.StatusBadGateway, "outbound_request_invalid", "Outbound request could not be constructed", "")
		return
	}
	upstreamReq.Header = forwardedHeaders(r.Header)
	if integration.Supplied != nil {
		upstreamReq.Header = suppliedRequestHeaders(r.Header)
	}
	if integration.AIProvider != "" {
		// ADR-1435: the transport negotiates compression and decompresses, so
		// usage and response checks read plain bytes.
		upstreamReq.Header.Del("Accept-Encoding")
	}
	// NewRequest cannot infer the length of a server-side ReadCloser (or
	// MaxBytesReader). Preserve known lengths and the explicit empty-body
	// sentinel so providers do not unexpectedly receive chunked uploads.
	upstreamReq.ContentLength = r.ContentLength
	if r.ContentLength == 0 {
		upstreamReq.Body = http.NoBody
	}
	var runMCP bool
	var runMCPID json.RawMessage
	if isExecution && integration.AIProvider == "" {
		runMCPID, runMCP, err = prepareRunMCP(upstreamReq)
		if err != nil {
			writeProblem(w, http.StatusBadRequest, "outbound_request_invalid", "Run request body could not be read", "")
			return
		}
	}
	var cacheBody []byte
	if aiReq != nil {
		// ADR-990: a buffered AI body is replayable for retries and fallback.
		setReplayableBody(upstreamReq, aiReq.body)
		cacheBody = aiReq.body
	}
	cacheEligible := internal.trial == nil && internal.comparison == nil && workflowIdentity == nil && batch == nil && !isQualification && (outboundCacheRequestEligible(upstreamReq, integration.ResponseCacheTTLSeconds) ||
		aiCacheEligible(upstreamReq, aiReq, integration.ResponseCacheTTLSeconds))
	if integration.Supplied != nil && requestCacheControlDisablesCaching(r.Header) {
		// The supplier's request does not carry the caller's header.
		cacheEligible = false
	}
	cacheKey := ""
	if cacheEligible {
		// Keyed before the credential is applied: every key of a pool, and
		// every signed or exchanged token, shares one entry (ADR-991).
		cachePrincipal := principalID
		if dev != nil {
			cachePrincipal = "ai-development:" + dev.token.ID
		}
		cacheKey = h.responseCache.key(integration.ID, cachePrincipal, integration.PolicyRevision, integration.ResponseCacheTTLSeconds, upstreamReq, cacheBody)
	}
	// ADR 20261112194947: the semantic partition is keyed here too, before
	// the credential is applied.
	var semantic *aiSemanticCandidate
	var semanticErr error
	if cacheEligible && integration.AISemanticCache != nil && !isReplay && !isInternal {
		semantic, semanticErr = h.semanticCandidate(integration, aiPlan, aiReq, upstreamReq, principalID, aiEndUser)
	}
	if integration.ProviderAuthMode == ProviderAuthManaged {
		// The guest may send an Authorization header, but it cannot replace
		// or read the provider credential held by outboundd.
		if err := h.applyProviderCredential(dependencyCtx, upstreamReq, integration, managedAuthorization, cacheBody); err != nil {
			dependencySpan.SetStatus(codes.Error, "provider credential unusable")
			writeProblem(w, http.StatusServiceUnavailable, "outbound_provider_credential_unavailable", "Outbound provider credential is unavailable", "1")
			return
		}
	}
	if realtime != realtimeNone {
		// The upgrade itself was admitted like a call, with no reservation;
		// each response is admitted with its own (ADR 20261019072722). The
		// session holds its in-flight slot until it ends, so its lease is
		// renewed (ADR 20261027132936 amendment 1).
		defer h.renewAILease(integration.ID, decision.LeaseID, requestTimeout)()
		spec.lost = newAILostCall(ctx, integration, appID, callerInstance, "")
		spec.lost.Session = decision.LeaseID
		h.serveRealtime(w, r, &realtimeSession{h: h, integration: integration, appID: appID, instanceID: callerInstance, metricID: metricIntegrationID,
			metered: realtime == realtimeMetered, spec: spec, endUser: aiEndUser, customer: aiCustomer, tags: aiTags, traceID: aiTrace,
			model: realtimeURLModel(r.URL.Query()), live: livePath(integration.AIProvider, path)}, upstreamReq)
		return
	}
	var resp *http.Response
	attempts := 0
	cacheHit := false
	if cacheEligible {
		if cached, ok := h.responseCache.get(cacheKey, time.Now()); ok {
			resp = cached
			cacheHit = true
			h.Metrics.ObserveCache(metricIntegrationID, "hit")
		} else {
			h.Metrics.ObserveCache(metricIntegrationID, "miss")
		}
	}
	dependencySpan.SetAttributes(attribute.Bool("gregale.outbound.cache_hit", cacheHit))
	// ADR-1340: the moderation check runs after admission, so a call its
	// caps refuse never pays for one. Replays and checks are not checked.
	// It runs only on a cache miss: a hit matched a call already checked
	// under the same policy revision (ADR 20261027132936).
	if !cacheHit && aiPlan != nil && aiPlan.endpoint.billable() && !isReplay && !isInternal && integration.AIContentPolicy.Moderation.Active() {
		var proceed bool
		if moderation, proceed = h.moderateAICall(ctx, w, integration, aiReq, metricIntegrationID); !proceed {
			return
		}
		upstreamStarted = time.Now()
	}
	// ADR 20261112194947: the semantic index is searched after the check,
	// since a similar prompt was never checked.
	var semanticVector []float32
	switch {
	case cacheHit:
	case semantic != nil:
		var cached *http.Response
		if cached, semanticVector = h.semanticLookup(ctx, w, integration, semantic, metricIntegrationID); cached != nil {
			resp, cacheHit = cached, true
			dependencySpan.SetAttributes(attribute.Bool("gregale.outbound.cache_hit", true),
				attribute.String("gregale.ai.semantic_similarity", w.Header().Get(AISimilarityHeader)))
		}
		upstreamStarted = time.Now()
	case semanticErr != nil:
		h.Metrics.ObserveAISemanticCache(metricIntegrationID, aiSemanticSkipped)
	}
	if !cacheHit {
		// A customer's key has its own provider limits: it neither waits for
		// the integration's cooldown and breaker nor trips them for others.
		sharedHealth := !agentRunGrant.CustomerKey
		cooldown, ok := h.Backend.(ProviderCooldownBackend)
		if integration.Supplied != nil {
			h.Metrics.ObserveProviderCooldown(metricIntegrationID, "skipped")
		} else if !sharedHealth {
			h.Metrics.ObserveProviderCooldown(metricIntegrationID, "customer_key")
		} else if !ok {
			h.Metrics.ObserveProviderCooldown(metricIntegrationID, "unavailable")
		} else {
			// ADR-1120: admission read the cooldown under this policy
			// revision; otherwise the cooldown backend resets a stale one.
			var gate ProviderCooldownDecision
			var gateErr error
			if decision.ProviderGate != nil {
				gate = *decision.ProviderGate
			} else {
				gate, gateErr = allowProviderRequestCurrent(r.Context(), cooldown, integration.ID, integration.PolicyRevision)
			}
			if gateErr != nil {
				h.Metrics.ObserveProviderCooldown(metricIntegrationID, "state_error")
				h.Metrics.ObserveRejection(metricIntegrationID, "provider_cooldown_unavailable")
				w.Header().Set("X-Gregale-Outbound-Rejection", "provider_cooldown_unavailable")
				writeProblem(w, http.StatusServiceUnavailable, "outbound_provider_cooldown_unavailable", "Outbound provider cooldown state is unavailable", "1")
				return
			}
			if !gate.Allowed {
				h.Metrics.ObserveProviderCooldown(metricIntegrationID, "blocked")
				h.Metrics.ObserveRejection(metricIntegrationID, ReasonProviderCooldown)
				dependencySpan.SetStatus(codes.Error, "provider requested cooldown")
				w.Header().Set("X-Gregale-Outbound-Rejection", ReasonProviderCooldown)
				writeProblem(w, http.StatusTooManyRequests, "outbound_provider_cooldown", "Outbound provider requested a cooldown", retryAfterSeconds(gate.RetryAfter))
				return
			}
		}
		var breaker CircuitBreakerBackend
		breakerProbe := false
		if sharedHealth && decision.CircuitBreakerFailureThreshold > 0 {
			var ok bool
			breaker, ok = h.Backend.(CircuitBreakerBackend)
			if !ok {
				h.Metrics.ObserveRejection(metricIntegrationID, "circuit_breaker_unavailable")
				writeProblem(w, http.StatusServiceUnavailable, "outbound_circuit_breaker_unavailable", "Outbound circuit breaker is unavailable", "1")
				return
			}
			// ADR-1120: a breaker admission saw closed needs no second check.
			gate := CircuitBreakerDecision{Allowed: true}
			var gateErr error
			if !decision.CircuitClosed {
				gate, gateErr = breaker.AllowCircuit(r.Context(), integration.ID, decision.LeaseID,
					decision.CircuitBreakerFailureThreshold, decision.CircuitBreakerOpenSeconds)
			}
			if gateErr != nil {
				h.Metrics.ObserveRejection(metricIntegrationID, "circuit_breaker_unavailable")
				h.Metrics.ObserveCircuit(metricIntegrationID, "state_error")
				writeProblem(w, http.StatusServiceUnavailable, "outbound_circuit_breaker_unavailable", "Outbound circuit breaker is unavailable", "1")
				return
			}
			if !gate.Allowed {
				h.Metrics.ObserveRejection(metricIntegrationID, ReasonCircuitOpen)
				h.Metrics.ObserveCircuit(metricIntegrationID, "open_rejected")
				retry := retryAfterSeconds(gate.RetryAfter)
				w.Header().Set("X-Gregale-Outbound-Rejection", ReasonCircuitOpen)
				writeProblem(w, http.StatusServiceUnavailable, "outbound_circuit_breaker_open", "Outbound provider is temporarily unavailable", retry)
				return
			}
			breakerProbe = gate.Probe
			if breakerProbe {
				h.Metrics.ObserveCircuit(metricIntegrationID, "probe")
			} else {
				h.Metrics.ObserveCircuit(metricIntegrationID, "closed")
			}
		}
		maxRetries := integration.MaxRetries
		client := h.Client
		var keys *credentialRing
		if workflowIdentity != nil {
			maxRetries = 0
			client = h.workflowClient
		} else if len(poolKeys) > 1 {
			keys = &credentialRing{
				integrationID: integration.ID, metricIntegrationID: metricIntegrationID, keys: poolKeys, pools: &h.keyPools, metrics: h.Metrics,
				apply: func(req *http.Request, credential string) error {
					return h.applyProviderCredential(dependencyCtx, req, integration, credential, cacheBody)
				},
			}
		}
		if dev != nil {
			if !h.developmentEnabled(dev.token) {
				writeProblem(w, 403, "outbound_ai_development_scope", "Development access is unavailable", "")
				return
			}
			dev.status, dev.cost = 502, dev.reserved
		}
		if trial := internal.trial; trial != nil {
			if !h.trialEnabled(integration) || ctx.Err() != nil {
				trial.stop = "interrupted"
				writeProblem(w, 403, "outbound_trial_unavailable", "Model trial unavailable", "")
				return
			}
			maxRetries, keys = 0, nil
			trial.sent = true
		}
		// Every return above refused the call before the provider saw it.
		expectRolloutCharge(ctx, 1)
		resp, attempts, err = h.doWithRetries(dependencyCtx, client, upstreamReq, integration.ID, metricIntegrationID,
			integration.PolicyRevision, maxRetries, decision.RetryBudgetPerMinute, keys, aiCall != nil, integration.Supplied == nil)
		if breaker != nil {
			outcome := outboundCircuitOutcome(resp, err)
			if outcome != CircuitOutcomeNeutral {
				h.Metrics.ObserveCircuit(metricIntegrationID, string(outcome))
			}
			observeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			if recordErr := breaker.RecordCircuitOutcome(observeCtx, integration.ID, decision.LeaseID,
				decision.CircuitBreakerFailureThreshold, decision.CircuitBreakerOpenSeconds, outcome); recordErr != nil {
				h.Metrics.ObserveCircuit(metricIntegrationID, "state_error")
			}
			cancel()
		}
		cacheTTL := integration.ResponseCacheTTLSeconds
		if integration.Supplied != nil {
			h.observeSupplierCall(r.Context(), integration.Supplied.Supplier, resp, err)
		}
		if err == nil && integration.Supplied != nil {
			// Before the cache stores it, so a cached answer is clean too.
			cacheTTL = suppliedCacheTTL(resp, cacheTTL, time.Now())
			hideSupplier(resp)
		}
		if err == nil && cacheEligible {
			h.responseCache.storeResponse(cacheKey, resp, cacheTTL, time.Now(), h.MaxResponseHeaderBytes, h.MaxResponseHeaders, h.MaxResponseBytes)
			if semanticVector != nil && resp.StatusCode == http.StatusOK {
				// A hit still needs the answer in the response cache.
				h.semanticIndex.add(integration.ID, semantic.partition, cacheKey, semanticVector)
			}
		}
	}
	if cacheHit {
		expectRolloutCharge(ctx, 1)
	}
	dependencySpan.SetAttributes(attribute.Int("gregale.outbound.attempt_count", attempts))
	if aiCall != nil {
		aiCall.headersArrived()
	}
	// aiSettlementFor is the settlement of this call's AI usage.
	aiSettlementFor := func(status int, check *aiResponseCheck) aiSettlement {
		settlement := aiSettlement{
			status: status, attempts: attempts, started: upstreamStarted, routeID: routeIDFromContext(r.Context()), taskTrace: taskTrace,
			endUser: aiEndUser, customer: aiCustomer, tags: aiTags, traceID: aiTrace, leaseID: decision.LeaseID, callID: aiCallID,
			instanceID: callerInstance, unsettled: &unsettled,
			route:      routeAttemptFromContext(r.Context()),
			prompt:     promptCallFromContext(r.Context()),
			moderation: moderation,
			response:   check, cacheHit: cacheHit,
			contextRun: contextRun,
		}
		if aiPlan != nil {
			settlement.reserve, settlement.billable = aiPlan.reserve, aiPlan.endpoint.billable()
			settlement.free = !aiPlan.endpoint.metered() && aiFreeQuestion(aiPlan.path)
			settlement.media, settlement.characters = aiPlan.endpoint.media, aiPlan.facts.characters
			settlement.videoSeconds, settlement.videoResolution = aiPlan.facts.videoSeconds, aiPlan.facts.videoResolution
			settlement.codeGB = aiPlan.facts.tools.codeGB
			settlement.requestModel = aiPlan.facts.model
			settlement.outlivesCaller = aiPlan.facts.background || aiPlan.bodyUnread
			settlement.choices = aiPlan.facts.choiceCount()
		}
		return settlement
	}
	if err != nil {
		dependencySpan.RecordError(err)
		dependencySpan.SetStatus(codes.Error, "upstream request failed")
		if status, unanswered := unansweredAIStatus(err); aiCall != nil && unanswered && requestSent.Load() {
			h.settleUnansweredAICall(ctx, integration, appID, aiSettlementFor(status, nil), dependencySpan, metricIntegrationID)
		}
		if aiCall != nil && !requestSent.Load() {
			// The provider never got it, so nothing settles.
			expectRolloutCharge(ctx, -1)
		}
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeProblem(w, http.StatusRequestEntityTooLarge, "outbound_request_too_large", "Outbound request body exceeds the gateway limit", "")
			return
		}
		writeProblem(w, http.StatusBadGateway, "outbound_upstream_unavailable", "Outbound provider could not be reached", "1")
		return
	}
	dependencySpan.SetAttributes(attribute.Int("http.response.status_code", resp.StatusCode))
	if resp.StatusCode >= http.StatusBadRequest {
		dependencySpan.SetStatus(codes.Error, http.StatusText(resp.StatusCode))
	}
	defer func() { _ = resp.Body.Close() }()
	if !responseHeadersWithinBounds(resp.Header, h.MaxResponseHeaderBytes, h.MaxResponseHeaders, resp.Trailer) {
		h.Metrics.ObserveUpstreamError(metricIntegrationID, time.Since(upstreamStarted))
		writeProblem(w, http.StatusBadGateway, "outbound_response_headers_too_large", "Outbound provider response headers exceed the gateway limit", "")
		return
	}
	if r.Method != http.MethodHead && resp.StatusCode != http.StatusNotModified && h.MaxResponseBytes > 0 && resp.ContentLength > h.MaxResponseBytes {
		h.Metrics.ObserveUpstreamError(metricIntegrationID, time.Since(upstreamStarted))
		writeProblem(w, http.StatusBadGateway, "outbound_response_too_large", "Outbound provider response exceeds the gateway limit", "")
		return
	}
	if batch != nil {
		h.finishBatchCreation(ctx, w, resp, batch, decision.LeaseID, metricIntegrationID)
		return
	}
	if aiCall != nil {
		// ADR 20261027132936: a streamed answer ends after a long silence,
		// and the answer may be written until the call's end.
		if streamingMediaType(resp.Header.Get("Content-Type")) {
			resp.Body = boundStreamIdle(resp.Body, aiCall, aiStreamIdleBound)
		}
		if deadline, ok := aiCall.Deadline(); ok {
			_ = http.NewResponseController(w).SetWriteDeadline(deadline)
		}
	}
	var responseCheck *aiResponseCheck
	if responseCheckApplies(integration, r, aiPlan, resp, isReplay, isInternal) {
		responseCheck = &aiResponseCheck{}
	}
	if aiObserver := observeAIResponse(integration, r, resp, cacheHit, aiReq, aiPlan); aiObserver != nil {
		if _, isRun := relayAgentRunFromContext(ctx); isRun && aiReq != nil {
			aiObserver.runRequest = aiReq.body
		}
		if agentRunGrant.RecordContent {
			aiObserver.runCapture = newRunModelCapture(aiReq, resp.Header.Get("Content-Type"))
		}
		if agentRunGrant.TurnMessage != "" {
			aiObserver.draft = h.conversationDraft(ctx, agentRun, agentRunGrant, aiReq, resp.Header.Get("Content-Type"))
			defer aiObserver.draft.Close()
		}
		// Deferred so an aborted stream still settles the tokens it used.
		defer h.settleAIUsage(ctx, integration, appID, aiSettlementFor(resp.StatusCode, responseCheck), aiObserver, dependencySpan, metricIntegrationID)
	}
	if responseCheck != nil && !h.applyResponseCheck(ctx, w, integration, aiPlan, resp, responseCheck, metricIntegrationID) {
		return
	}
	if workflowIdentity != nil {
		writeBoundedOutboundResponse(w, resp, managedAuthorization, r.Header.Get(WorkflowIdentityHeader), api.WorkflowOutboundBodyMaxBytes)
		return
	}
	if runMCP {
		if resp.Header.Get("Mcp-Session-Id") != "" {
			writeProblem(w, http.StatusBadGateway, "outbound_mcp_session", "MCP connections require a stateless server", "")
			return
		}
		if mediaType(resp.Header.Get("Content-Type")) == "text/event-stream" {
			stream, err := readMCPEventStream(resp.Body, runMCPID, api.MCPProbeMaxResponseBytes)
			if err != nil {
				writeProblem(w, http.StatusBadGateway, "outbound_response_too_large", "Outbound response is incomplete or exceeds the limit", "")
				return
			}
			_ = resp.Body.Close()
			resp.Body = io.NopCloser(bytes.NewReader(stream))
		}
		writeBoundedOutboundResponse(w, resp, managedAuthorization, r.Header.Get(ExecutionIdentityHeader), api.MCPProbeMaxResponseBytes)
		return
	}
	if runCall != nil {
		runCall.answered = true
	}
	for k, values := range resp.Header {
		if isHopByHop(resp.Header, k) {
			continue
		}
		for _, value := range values {
			w.Header().Add(k, value)
		}
	}
	allowTrailers := r.Method != http.MethodHead && resp.StatusCode >= 200 && resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusNotModified
	if allowTrailers {
		declareProviderTrailers(w, resp)
	}
	streamController := prepareStreamingResponse(ctx, w, resp.Header.Get("Content-Type"))
	w.WriteHeader(resp.StatusCode)
	var downstream io.Writer = w
	if h.MaxResponseBytes > 0 {
		downstream = &responseBodyCapWriter{ResponseWriter: w, limit: h.MaxResponseBytes}
	}
	if streamController != nil {
		_ = streamController.Flush()
		downstream = &flushingWriter{dst: downstream, flush: streamController.Flush}
	}
	_, copyErr := io.Copy(downstream, resp.Body)
	if copyErr == nil && allowTrailers {
		copyErr = finishProviderTrailers(w, resp, h.MaxResponseHeaderBytes, h.MaxResponseHeaders)
	}
	if copyErr != nil {
		// The provider status is already committed. Returning normally would
		// mark a truncated chunked response as a complete success. Abort the
		// downstream stream, as ReverseProxy does on copy failures, so callers
		// can detect the incomplete response without a second error envelope.
		h.Metrics.ObserveUpstreamError(metricIntegrationID, time.Since(upstreamStarted))
		dependencySpan.RecordError(copyErr)
		dependencySpan.SetStatus(codes.Error, "incomplete provider response")
		panic(http.ErrAbortHandler)
	}
}

// publicHeaderTimeout caps the header wait of a call through the public
// host, whose proxy stops waiting for an origin's response at 100 seconds
// (ADR 20261027132936 amendment 1).
func publicHeaderTimeout(requestTimeout time.Duration) time.Duration {
	publicCap := api.OutboundAIPublicHeaderTimeoutSeconds * time.Second
	if requestTimeout <= 0 || requestTimeout > publicCap {
		return publicCap
	}
	return requestTimeout
}

// callerAppID returns the calling app and, when a verified workload
// identity names it, the calling instance.
func (h *Handler) callerAppID(w http.ResponseWriter, r *http.Request, integration Integration) (string, string, bool) {
	if token, ok := accessTokenFromContext(r.Context()); ok {
		// ADR-1431: an access token acts as its app, on AI integrations only.
		if !token.allows(integration) {
			writeProblem(w, http.StatusForbidden, "outbound_access_token_not_allowed", "This access token cannot use this outbound integration", "")
			return "", "", false
		}
		return token.AppID, "", true
	}
	if identity, ok := relayIdentityFromContext(r.Context()); ok {
		// ADR-989: the relay connection's platform identity is the caller.
		// Token-authenticated integrations stay unreachable through it.
		if integration.ProviderAuthMode != ProviderAuthManaged {
			writeProblem(w, http.StatusForbidden, "outbound_relay_not_supported", "This outbound integration is not available through the app relay", "")
			return "", "", false
		}
		if !productionWorkloadEnvironment(identity.Environment) {
			writeProblem(w, http.StatusForbidden, "outbound_stage_not_allowed", "Outbound integrations serve production deployments; a stage calls the provider with its own credentials", "")
			return "", "", false
		}
		return identity.AppID, identity.InstanceID, true
	}
	if integration.ProviderAuthMode == ProviderAuthManaged {
		if h.IdentityVerifier == nil {
			writeProblem(w, http.StatusServiceUnavailable, "outbound_identity_unavailable", "Outbound workload identity is unavailable", "1")
			return "", "", false
		}
		identity, err := h.IdentityVerifier.Verify(r.Header.Get(WorkloadIdentityHeader), integration.ID)
		if err != nil {
			writeProblem(w, http.StatusUnauthorized, "outbound_unauthorized", "Outbound workload identity is invalid", "")
			return "", "", false
		}
		if !productionWorkloadEnvironment(identity.Environment) {
			writeProblem(w, http.StatusForbidden, "outbound_stage_not_allowed", "Outbound integrations serve production deployments; a stage calls the provider with its own credentials", "")
			return "", "", false
		}
		return identity.AppID, identity.InstanceID, true
	}
	if !validToken(r.Header.Get(TokenHeader), integration) {
		writeProblem(w, http.StatusUnauthorized, "outbound_unauthorized", "Outbound token is invalid", "")
		return "", "", false
	}
	return r.Header.Get(AppHeader), "", true
}

func (h *Handler) callerExecutionIdentity(w http.ResponseWriter, r *http.Request, integration Integration) (ExecutionIdentity, bool, bool) {
	if identity, granted, ok := relayExecutionFromContext(r.Context()); ok {
		// ADR-990: a Run's relay connection names the integrations its grant
		// allowed; the execution authorizer below still checks the current
		// grant and lease on every request.
		_, allowed := granted[integration.ID]
		if !allowed || integration.OwnerKind != IntegrationOwnerCustomer || integration.ProviderAuthMode != ProviderAuthManaged || integration.CredentialSource != CredentialSourceCustomerSealed {
			writeProblem(w, http.StatusForbidden, "outbound_execution_not_authorized", "This Run is not authorized for the outbound integration", "")
			return ExecutionIdentity{}, true, false
		}
		return identity, true, true
	}
	rawToken := r.Header.Get(ExecutionIdentityHeader)
	if rawToken == "" {
		return ExecutionIdentity{}, false, true
	}
	if integration.OwnerKind != IntegrationOwnerCustomer || integration.ProviderAuthMode != ProviderAuthManaged || integration.CredentialSource != CredentialSourceCustomerSealed {
		writeProblem(w, http.StatusForbidden, "outbound_execution_not_authorized", "Runs access is unavailable for this outbound integration", "")
		return ExecutionIdentity{}, true, false
	}
	if r.Header.Get(WorkloadIdentityHeader) != "" {
		writeProblem(w, http.StatusUnauthorized, "outbound_unauthorized", "Outbound identity is ambiguous", "")
		return ExecutionIdentity{}, true, false
	}
	if h.ExecutionIdentityVerifier == nil {
		writeProblem(w, http.StatusServiceUnavailable, "outbound_identity_unavailable", "Runs workload identity is unavailable", "1")
		return ExecutionIdentity{}, true, false
	}
	identity, err := h.ExecutionIdentityVerifier.VerifyExecution(rawToken, integration.ID)
	if err != nil {
		writeProblem(w, http.StatusUnauthorized, "outbound_unauthorized", "Runs workload identity is invalid", "")
		return ExecutionIdentity{}, true, false
	}
	return identity, true, true
}

func responseHeadersWithinBounds(headers http.Header, maxBytes int64, maxCount int, trailers ...http.Header) bool {
	var totalBytes int64
	var count int
	for _, trailer := range trailers {
		for name, values := range trailer {
			// Announced trailer names have nil values until the body reaches
			// EOF. Count those declarations as well as populated fields.
			fields := max(1, len(values))
			count += fields
			totalBytes += int64(len(name)) * int64(fields)
			for _, value := range values {
				totalBytes += int64(len(value))
			}
			if (maxCount > 0 && count > maxCount) || (maxBytes > 0 && totalBytes > maxBytes) {
				return false
			}
		}
	}
	for name, values := range headers {
		for _, value := range values {
			count++
			totalBytes += int64(len(name) + len(value))
			if (maxCount > 0 && count > maxCount) || (maxBytes > 0 && totalBytes > maxBytes) {
				return false
			}
		}
	}
	return true
}

type responseBodyCapWriter struct {
	http.ResponseWriter
	limit   int64
	written int64
}

func (w *responseBodyCapWriter) Write(p []byte) (int, error) {
	remaining := w.limit - w.written
	if remaining <= 0 {
		return 0, errResponseBodyTooLarge
	}
	if int64(len(p)) > remaining {
		n, err := w.ResponseWriter.Write(p[:remaining])
		w.written += int64(n)
		if err != nil {
			return n, err
		}
		return n, errResponseBodyTooLarge
	}
	n, err := w.ResponseWriter.Write(p)
	w.written += int64(n)
	return n, err
}

func parsePath(path string) (string, string, bool) {
	if !strings.HasPrefix(path, Prefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(path, Prefix)
	id, suffix, found := strings.Cut(rest, "/")
	if !found {
		suffix = ""
	}
	if id == "" {
		return "", "", false
	}
	if suffix == "" {
		return id, "/", true
	}
	return id, "/" + suffix, true
}

func targetURL(origin *url.URL, path, rawQuery string) (string, error) {
	if origin == nil {
		return "", ErrInvalidIntegration
	}
	u := *origin
	u.RawPath = strings.TrimSuffix(origin.EscapedPath(), "/") + "/" + strings.TrimPrefix(path, "/")
	var err error
	u.Path, err = url.PathUnescape(u.RawPath)
	if err != nil {
		return "", ErrInvalidIntegration
	}
	u.RawQuery = rawQuery
	u.Fragment = ""
	return u.String(), nil
}

// validToken reports whether token is the integration's: against the hash
// the database holds, plain or keyed, or the configured hash of a static
// integration.
func validToken(token string, integration Integration) bool {
	got := sha256.Sum256([]byte(token))
	if len(integration.StoredTokenHash) != 0 {
		return credhash.For(credhash.FamilyOutbound).Matches(IntegrationTokenColumn, got[:], integration.StoredTokenHash)
	}
	return subtle.ConstantTimeCompare(got[:], integration.TokenHash[:]) == 1
}

func forwardedHeaders(in http.Header) http.Header {
	out := make(http.Header, len(in))
	for k, values := range in {
		canonical := http.CanonicalHeaderKey(k)
		if isHopByHop(in, k) || canonical == "Host" || canonical == TokenHeader || canonical == AppHeader || strings.HasPrefix(strings.ToLower(canonical), "x-gregale-") {
			continue
		}
		out[canonical] = append([]string(nil), values...)
	}
	return out
}

func isHopByHop(headers http.Header, name string) bool {
	canonical := http.CanonicalHeaderKey(name)
	if _, ok := hopByHopHeaders[canonical]; ok {
		return true
	}
	for _, connection := range headers.Values("Connection") {
		for _, token := range strings.Split(connection, ",") {
			if http.CanonicalHeaderKey(strings.TrimSpace(token)) == canonical {
				return true
			}
		}
	}
	return false
}

func retryAfterSeconds(d time.Duration) string {
	if d <= 0 {
		return "1"
	}
	seconds := int64((d + time.Second - 1) / time.Second)
	if seconds < 1 {
		seconds = 1
	}
	return strconv.FormatInt(seconds, 10)
}

func writeProblem(w http.ResponseWriter, status int, code, title, retryAfter string) {
	// The gateway's own refusal: no provider answered under a ceiling it
	// wrote (ADR-20261128190000).
	w.Header().Del(AIOutputCappedHeader)
	if call, ok := w.(*runModelCall); ok {
		call.refusedWith(status, code)
	}
	p := api.NewProblem(status, code, title, title)
	p.Type = "https://gregale.dev/docs/errors/" + code
	setRetryAfter(w, retryAfter)
	api.WriteProblem(w, p)
}

// setRetryAfter sets a refusal's Retry-After, if it has one, and tells SDKs not
// to wait out a long one. Every refusal the gateway writes goes through it.
func setRetryAfter(w http.ResponseWriter, retryAfter string) {
	if retryAfter == "" {
		return
	}
	w.Header().Set("Retry-After", retryAfter)
	if seconds, err := strconv.Atoi(retryAfter); err == nil && seconds > sdkRetryWaitLimit {
		w.Header().Set(ShouldRetryHeader, "false")
	}
}

var _ http.Handler = (*Handler)(nil)

// aiGatewayAdmitsAccount applies the staged rollout and plan entitlement to a
// customer AI integration (ADR-998). Operator integrations are not
// customer-entitled and pass.
// accountSuspended reports an account status whose integrations refuse calls.
func accountSuspended(status string) bool {
	return status == "suspended" || status == "deleted_pending"
}

func (h *Handler) aiGatewayAdmitsAccount(integration Integration) bool {
	if integration.OwnerKind != IntegrationOwnerCustomer {
		return true
	}
	if !AIGatewayEntitled(integration.AccountPlan) {
		return false
	}
	if h.AIGatewayFlags != nil {
		return h.AIGatewayFlags.Enabled(platformflags.AIGateway, platformflags.Subject{
			AccountID: integration.AccountID, Plan: string(integration.AccountPlan),
		})
	}
	return h.AIGatewayRollout.Allows(integration.AccountID)
}

// admitWithOutputCap retries a call its own reservation refused with an
// output ceiling that fits the budget left, once (ADR-20261128190000). It
// returns the original refusal when the call cannot take one.
func (h *Handler) admitWithOutputCap(w http.ResponseWriter, r *http.Request, spec AdmissionSpec, refused Decision,
	integration Integration, plan *aiCallPlan, ai *aiRequest) (Decision, error) {
	if refused.AIBudgetLeft == nil {
		return refused, nil
	}
	ceiling, capped := capOutputToBudget(r, integration, plan, ai, *refused.AIBudgetLeft)
	if !capped {
		return refused, nil
	}
	spec.AIReservedTokens, spec.AIReservedCostMillicents = plan.reserve.tokens, plan.reserve.cost
	spec.lost = spec.lost.reserving(plan.reserve, plan.facts.model)
	decision, err := h.Backend.Admit(r.Context(), spec)
	if err == nil && decision.Granted {
		// writeProblem drops it again if the call ends before the provider
		// answers.
		w.Header().Set(AIOutputCappedHeader, strconv.FormatInt(ceiling, 10))
	}
	return decision, err
}

// AIOutputCappedHeader carries the output ceiling the gateway wrote into a
// call so its reservation fits the budget left: one that named none
// (ADR-20261128190000), or any call of an agent run (ADR-20261224143815).
// Each answer stops at it; finish_reason "length" (stop_reason "max_tokens")
// marks one that reached it.
const AIOutputCappedHeader = "X-Gregale-AI-Output-Capped"

// admissionRefusalProblem names a refused admission by what refused it
// (prod hunt 2026-11-28): every refusal used to read "budget is exhausted",
// including rate limits and a call whose own reservation did not fit an
// unspent budget. X-Gregale-Outbound-Rejection still carries the reason.
func admissionRefusalProblem(reason string) (code, title string) {
	switch {
	case strings.HasSuffix(reason, ReasonReservationSuffix):
		return CodeAIReservationExceedsBudget, titleAIReservationExceedsBudget
	case reason == ReasonSuppliedCredit:
		return codeSuppliedCredit, titleSuppliedCredit
	case reason == ReasonSuppliedCredit+ReasonHeldSuffix:
		return codeSuppliedCreditHeld, titleSuppliedCreditHeld
	case reason == ReasonSupplierPaused:
		return codeSupplierPaused, titleSupplierPaused
	case reason == ReasonRate || reason == ReasonConcurrency || reason == ReasonRequestsPerMinute || reason == ReasonTokensPerMinute:
		return CodeOutboundRateLimited, titleOutboundRateLimited
	case reason == ReasonCustomerDailyTokenLimit || reason == ReasonCustomerDailyCostLimit:
		return CodeAICustomerLimit, titleAICustomerLimit
	case reason == ReasonCustomerDailyTokenLimit+ReasonHeldSuffix || reason == ReasonCustomerDailyCostLimit+ReasonHeldSuffix:
		return CodeAICustomerLimitHeld, titleAICustomerLimitHeld
	case reason == ReasonCircuitOpen || reason == ReasonProviderCooldown:
		// The code the provider-requested cooldown already uses.
		return CodeOutboundProviderCooldown, titleOutboundProviderCoolingDown
	}
	return CodeOutboundBudgetExhausted, titleOutboundBudgetExhausted
}

// Admission refusal codes and titles. writeAdmissionRefusal passes each as
// a constant so cmd/errorcodes-md lists it in docs/error-codes.md.
const (
	CodeAIReservationExceedsBudget  = "outbound_ai_reservation_exceeds_budget"
	titleAIReservationExceedsBudget = "The call's reservation does not fit the budget left: set a smaller max_tokens (or the format's output limit), " +
		"since a call that names none reserves its model's longest response"
	CodeOutboundRateLimited          = "outbound_rate_limited"
	titleOutboundRateLimited         = "Outbound integration rate limit reached"
	CodeOutboundProviderCooldown     = "outbound_provider_cooldown"
	titleOutboundProviderCoolingDown = "The provider is cooling down after failing calls"
	CodeOutboundBudgetExhausted      = "outbound_budget_exhausted"
	titleOutboundBudgetExhausted     = "Outbound integration budget is exhausted"
)

// ShouldRetryHeader is the header the OpenAI and Anthropic SDKs read before
// retrying a 429: "false" stops their default retries (two, with backoff).
const ShouldRetryHeader = "X-Should-Retry"

// sdkRetryWaitLimit is the longest Retry-After, in seconds, an SDK should wait
// out. Older OpenAI and Anthropic SDKs honor 0 <= t < 60 s and retry on their
// own short backoff for anything longer; newer ones (@anthropic-ai/sdk 1.25)
// wait whatever they are told, so a limit that resets tomorrow would hold the
// app's request until then. setRetryAfter stops the retry above this limit; a
// per-minute limit can name exactly 60 s and is still worth waiting for.
const sdkRetryWaitLimit = 60

// refusalWorthRetrying reports whether an SDK's default retry of a refusal
// can succeed. A call whose own reservation does not fit, and a budget spent
// until it resets, refuse the same call again; a budget held by calls in
// flight (aiBudgetHeldRetry), a rate limit and a provider cooldown clear
// within the SDK's wait (official SDK compatibility test, 2026-12-06).
func refusalWorthRetrying(code, retryAfter string) bool {
	switch code {
	case CodeAIReservationExceedsBudget, codeSuppliedCredit, codeSupplierPaused:
		return false
	case CodeOutboundBudgetExhausted:
		seconds, err := strconv.Atoi(retryAfter)
		return err == nil && seconds < sdkRetryWaitLimit
	}
	return true
}

// writeAdmissionRefusal writes a refused admission's problem.
func writeAdmissionRefusal(w http.ResponseWriter, reason, retry string) {
	code, _ := admissionRefusalProblem(reason)
	if !refusalWorthRetrying(code, retry) {
		w.Header().Set(ShouldRetryHeader, "false")
	}
	switch code {
	case codeSuppliedCredit:
		writeProblem(w, http.StatusPaymentRequired, codeSuppliedCredit, titleSuppliedCredit, "")
	case codeSuppliedCreditHeld:
		writeProblem(w, http.StatusTooManyRequests, codeSuppliedCreditHeld, titleSuppliedCreditHeld, retry)
	case codeSupplierPaused:
		writeProblem(w, http.StatusServiceUnavailable, codeSupplierPaused, titleSupplierPaused, retry)
	case CodeAIReservationExceedsBudget:
		writeProblem(w, http.StatusTooManyRequests, CodeAIReservationExceedsBudget, titleAIReservationExceedsBudget, retry)
	case CodeOutboundRateLimited:
		writeProblem(w, http.StatusTooManyRequests, CodeOutboundRateLimited, titleOutboundRateLimited, retry)
	case CodeAICustomerLimit:
		writeProblem(w, http.StatusTooManyRequests, CodeAICustomerLimit, titleAICustomerLimit, retry)
	case CodeAICustomerLimitHeld:
		writeProblem(w, http.StatusTooManyRequests, CodeAICustomerLimitHeld, titleAICustomerLimitHeld, retry)
	case CodeOutboundProviderCooldown:
		writeProblem(w, http.StatusTooManyRequests, CodeOutboundProviderCooldown, titleOutboundProviderCoolingDown, retry)
	default:
		writeProblem(w, http.StatusTooManyRequests, CodeOutboundBudgetExhausted, titleOutboundBudgetExhausted, retry)
	}
}
