package gateway

// Service-to-service proxying for the container networking contract.
//
// The proxy deliberately sits above the existing ForwardHTTPStream bridge:
// endpoint discovery chooses a live instance, while the vmmd transport keeps
// the network-namespace and mTLS boundary in one place. This file owns only
// service-name resolution, caller authorization, endpoint leases, and stale
// target retry policy.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/chaos"
	"github.com/onebox-faas/faas/pkg/circuit"
	"github.com/onebox-faas/faas/pkg/dependencytrace"
	"github.com/onebox-faas/faas/pkg/devbridge"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/reqbudget"
	"github.com/onebox-faas/faas/pkg/trafficdeadline"
	"github.com/onebox-faas/faas/pkg/trafficrevocation"
	"github.com/onebox-faas/faas/pkg/wire"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	oteltrace "go.opentelemetry.io/otel/trace"
)

const (
	// ServiceProxyCallerAppHeader is the platform-owned caller identity header
	// used on the trusted node-local hop. The authorizer must validate it before
	// a request is forwarded; the header is stripped before the guest hop.
	ServiceProxyCallerAppHeader = "X-Faas-Caller-App"

	// ServiceDiscoveryDomain is the private DNS suffix exposed to workloads.
	// The node-local resolver answers <slug>.svc.gregale with the tenant
	// bridge address; the HTTP proxy then authorizes the slug before forwarding.
	ServiceDiscoveryDomain = "svc.gregale"
	// ServiceAliasDomain is the binding-scoped short name. Unlike the legacy
	// suffix, it is available only to callers that declare that service.
	ServiceAliasDomain = "internal"

	// ServiceCallerEnvHeader tells the target guest which environment the
	// calling workload belongs to. Only set when it is not production, so a
	// normal call carries nothing new.
	ServiceCallerEnvHeader = "X-Faas-Caller-Env"

	// ServiceCallerPreviewOfHeader names the production app the calling
	// preview was created from. A service receiving it is being exercised by
	// a PR preview, not by production traffic — useful for skipping
	// side effects, tagging writes, or refusing the call outright.
	ServiceCallerPreviewOfHeader = "X-Faas-Caller-Preview-Of"

	serviceProxyDefaultEndpointTTL = 5 * time.Second
	serviceProxyErrorBodyLimit     = 64 * 1024
	serviceProxyIdleRetention      = 10 * time.Minute
	serviceProxySweepInterval      = time.Minute
)

var (
	// ErrServiceProxyUnavailable is returned by injected resolvers when the
	// service registry or node identity source cannot answer a request.
	ErrServiceProxyUnavailable = errors.New("service proxy unavailable")
	// ErrServiceProxyNotFound distinguishes an unknown service name from a
	// transient registry failure so callers receive a stable 404.
	ErrServiceProxyNotFound = errors.New("service proxy service not found")
	// ErrServiceProxyDenied is the stable authorization failure sentinel.
	ErrServiceProxyDenied = errors.New("service proxy access denied")
	// ErrServiceProxyPreviewProductionDenied is the customer-owned policy
	// verdict for a preview caller crossing into a production dependency.
	// Keep it distinct from ErrServiceProxyDenied: cross-account access is an
	// identity failure, while this one has an actionable project setting.
	ErrServiceProxyPreviewProductionDenied = errors.New("preview-to-production service call denied")
	// ErrServiceProxyBindingDenied is returned after the same-account boundary
	// succeeds when a strict caller has not declared the target service.
	ErrServiceProxyBindingDenied = errors.New("service proxy binding denied")
	// ErrServiceProxyCallerDenied is a target-side allowlist rejection.
	ErrServiceProxyCallerDenied = errors.New("service proxy caller denied")
	// ErrServiceProxyPreviewDenied is returned when a production target does
	// not accept calls from preview apps.
	ErrServiceProxyPreviewDenied = errors.New("service proxy preview call denied")
)

// ServiceTarget is the resolved routing identity of a named service. It
// carries the target's wire-protocol posture alongside its app id so the
// proxy can pick the guest bridge (ADR-197) without a second store read on
// the request path.
type ServiceTarget struct {
	AppID     string
	ProjectID string `json:",omitempty"`
	// Scope is the target's environment when supplied by a verified binding.
	Scope string `json:",omitempty"`
	// ScenarioTestRunID is set only when the resolver selected a member of a
	// registered scenario test namespace. It scopes chaos lookup to that run.
	ScenarioTestRunID string
	// PreviewScoped distinguishes a target selected from the caller's PR scope
	// from the production fallback. It is not a routing input: the resolver
	// already chose the app. The hop uses it only to publish truthful
	// preview-to-preview versus preview-to-production telemetry.
	PreviewScoped bool
	// AppProtocol mirrors apps.app_protocol (ADR-124): http1, http2, or grpc.
	// Empty is treated as http1, which preserves the behaviour of every
	// caller written before the protocol became part of this contract.
	AppProtocol string
	// WebSocketEnabled mirrors apps.websocket_enabled. It gates the raw-bytes
	// Upgrade bridge for internal callers exactly as it does at the public
	// edge, so a customer who turned WebSockets off does not silently get
	// them back through the service mesh.
	WebSocketEnabled bool
}

// ServiceProxyResolver maps a service name to its routing identity in the
// caller's environment. Production callers retain global slug resolution;
// project PR previews may first resolve a workload from their own
// account/project/PR scope. The context is part of the contract so production
// implementations can use the request deadline for store lookups.
type ServiceProxyResolver func(ctx context.Context, callerAppID, service string) (target ServiceTarget, ok bool, err error)

// ServiceCaller is what the authorizer learned about the calling workload
// while checking the tenant boundary. It is returned rather than discarded so
// the hop does not need a third store read for facts already in hand.
type ServiceCaller struct {
	// Retained, platform-authorized containment identity; never a guest header.
	RehearsalRunID string
	AppID          string
	// PreviewOfSlug is non-empty when the caller is a PR preview app, naming
	// the production app it previews.
	//
	// Project previews resolve a same-PR workload first, then may fall back to
	// production under policy. This field lets either target learn that its
	// caller is preview code instead of trusting a guest-supplied marker.
	PreviewOfSlug string
	// AccountID and InstanceID are carried for the ADR-206 assertion claims.
	// The authorizer already loaded the caller row to check the tenant
	// boundary, so these cost nothing extra.
	AccountID  string
	InstanceID string
	// DeploymentID is populated only from node-local instance identity, never
	// from a guest-supplied header. It lets internal service-proxy outcomes be
	// attributed to the exact calling revision for rollout health checks.
	DeploymentID string
	// RequireHTTPS is set when the caller selected the HTTPS service-binding
	// transport. Plain-HTTP calls are denied before endpoint lookup or wake.
	RequireHTTPS bool
	// CallScope is the target-owned method/path grant for this logical caller.
	// Nil preserves the existing app-level authorization contract.
	CallScope *api.ServiceCallScope
	// SandboxID is the sandbox session that called; AppID is then empty
	// (ADR-20261223130000 §3). Never a guest header.
	SandboxID string
	// SandboxTenantID is that session's platform tenant, empty for the
	// account's own.
	SandboxTenantID string
	// AgentRunID and AgentName are the hosted agent run that called; AppID is
	// then empty (ADR-20261230130000). Never guest headers.
	AgentRunID, AgentName string
	// Reliability is a caller-owned override for this declared dependency.
	Reliability *api.ServiceReliabilityPolicy
}

// ServiceProxyAuthorizer enforces the tenant boundary and any caller-side
// declared-binding policy. A nil authorizer is a wiring error and fails closed.
type ServiceProxyAuthorizer func(ctx context.Context, callerAppID, targetAppID string) (ServiceCaller, error)

// ServiceProxyDevBridge handles a scoped development call after ordinary
// binding and caller authorization, before production endpoint selection.
type ServiceProxyDevBridge func(http.ResponseWriter, *http.Request, ServiceCaller, ServiceTarget, string)

// ServiceAliasAllowed checks whether a caller declared the target named by
// a short .internal Host. It is checked even when the caller's legacy
// outbound policy is account, so direct Host requests cannot bypass DNS.
type ServiceAliasAllowed func(ctx context.Context, callerAppID, service string) (bool, error)

// ServiceProxyCallerResolver binds the caller header to the network identity
// observed by the node-local listener. When it is configured, the resolved
// identity is authoritative and the caller header becomes an optional
// compatibility assertion. This lets guest requests omit a spoofable
// platform header while preserving the header contract for trusted callers.
type ServiceProxyCallerResolver func(ctx context.Context, remoteAddr string) (appID string, err error)

// ServiceProxyCallerIdentityResolver additionally binds the source IP to the
// actual deployment. Release graph membership may never trust a guest header.
type ServiceProxyCallerIdentityResolver func(ctx context.Context, remoteAddr string) (appID, deploymentID string, err error)

type ServiceProxyReleaseResolver func(ctx context.Context, callerAppID, callerDeploymentID, targetAppID, requestedReleaseID string) (releaseID, deploymentID string, err error)

// ServiceProxyEnvironmentBinding is a deployment-scoped route produced from
// an active reviewed environment graph. TargetDeploymentID and ReleaseSetID
// are selected by the platform store, never by a guest header.
type ServiceProxyEnvironmentBinding struct {
	// FrozenPolicy means the resolver already enforced the deployment's
	// immutable caller and target policies. The bound authorizer still checks
	// live tenant ownership and deletion before any endpoint lookup.
	FrozenPolicy       bool
	Target             ServiceTarget
	TargetDeploymentID string
	ReleaseSetID       string
	AccountID          string
	RequireHTTPS       bool
	CallScope          *api.ServiceCallScope
	Reliability        *api.ServiceReliabilityPolicy
}

// ServiceProxyEnvironmentBindingResolver reports whether the caller deployment
// is GitOps-managed, whether the requested service is bound, and the exact
// active release route. A managed caller with no matching binding must not
// fall back to app-slug resolution.
type ServiceProxyEnvironmentBindingResolver func(ctx context.Context, callerAppID, callerDeploymentID, service string) (binding ServiceProxyEnvironmentBinding, managed, found bool, err error)

// ServiceCallerMintInput is what the proxy knows about a call it has already
// authorized, handed to the minter so pkg/gateway does not import the token
// library or care about its key material.
type ServiceCallerMintInput struct {
	CallerAppID      string
	TargetAppID      string
	AccountID        string
	CallerInstanceID string
	CallerEnv        string
}

// ServiceCallerMinter produces the ADR-206 assertion attesting the caller the
// proxy verified. nil attaches nothing, which is the default: the assertion
// has no consumer yet, so an operator without a verifier should not pay for a
// signature on every call.
type ServiceCallerMinter func(ServiceCallerMintInput) (string, error)

// ServiceCallerAssertionHeader carries the ADR-206 assertion to the target. It
// is deliberately not Authorization: that header belongs to the customer's own
// scheme, and overwriting it would break an app that authenticates its callers
// itself.
const ServiceCallerAssertionHeader = "X-Faas-Caller-Assertion"

// servicecallerEnvPreview mirrors servicecaller.EnvPreview without importing
// the token package into the request path.
const servicecallerEnvPreview = "preview"

// ServiceProxyWaker holds the caller while the scheduler brings a parked
// target service back (ADR-196). It returns nil once the wake attempt has
// finished — successfully or at capacity — and the proxy then re-reads the
// endpoint registry to decide whether a replica is actually routable.
//
// A non-nil error is a real admission failure (no headroom, scheduler
// unreachable, store error) and is surfaced as 503. nil disables
// wake-on-demand entirely, restoring the pre-ADR-196 fail-fast behaviour for
// wiring that has no scheduler seam (tests, single-box dev without schedd).
type ServiceProxyWaker func(ctx context.Context, appID string) error

// ServiceProxyDeploymentWaker restores one rollout bucket when a keyed
// service call selects a cold revision while a sibling revision is warm.
type ServiceProxyDeploymentWaker func(ctx context.Context, appID, deploymentID string) error

// ServiceProxyDeploymentValidator confirms an explicit target is a currently
// live deployment of the already-resolved, authorized service app. A false
// result is a customer error; a store error is a platform failure.
type ServiceProxyDeploymentValidator func(ctx context.Context, appID, deploymentID string) (bool, error)

// ServiceProxyChaosResolver returns the active run-scoped fault plan for one
// authorized internal service call.
type ServiceProxyChaosResolver func(ctx context.Context, runID, callerAppID, targetWorkload string) (chaos.Lease, error)

// ServiceProxyChaosObserver receives a matched request or connection. Its
// implementation must be fast and non-blocking because the proxy invokes it
// on the fault path.
type ServiceProxyChaosObserver func(runID, callerAppID, generation string, rule chaos.Rule)
type ServiceProxyRequestAttemptObserver func(runID, callerAppID, generation string, rule chaos.Rule, requestID string)

// ServiceProxyConfig wires the narrow seams around ServiceProxy. Forward is
// normally gateway.ForwardingReverseProxyWithEvents(...); tests inject a
// small handler factory so selection and retry behavior can be exercised
// without a live gRPC server.
type ServiceProxyConfig struct {
	// Policy pins discovery, alias access, authorization and transport inputs
	// together. Production wires this; legacy callback seams support fixtures.
	Policy         ServicePolicyPinner
	AuthorizeBound ServiceProxyAuthorizer
	// AdmitRuntime checks current budget holds after selecting the runtime.
	AdmitRuntime              func(context.Context, string, string) error
	AdmitManagedAsync         ServiceProxyAsyncAdmitter
	Provider                  ServiceEndpointProvider
	Resolve                   ServiceProxyResolver
	Authorize                 ServiceProxyAuthorizer
	AllowAlias                ServiceAliasAllowed
	ResolveCaller             ServiceProxyCallerResolver
	ResolveCallerIdentity     ServiceProxyCallerIdentityResolver
	ResolveRelease            ServiceProxyReleaseResolver
	ResolveEnvironmentBinding ServiceProxyEnvironmentBindingResolver
	DevBridge                 ServiceProxyDevBridge
	Forward                   func(Target) http.Handler
	// RawForward is the optional verbatim-bytes bridge used for Upgrade
	// traffic (ADR-197). nil rejects internal upgrade requests with 501
	// rather than letting the ordinary forwarder strip the handshake.
	RawForward func(Target) http.Handler
	// APIMonetization is the API monetization release gate
	// (ADR-20261018090210): while it reports true Gregale-Usage is consumed
	// like on public requests. Nil leaves the header untouched.
	APIMonetization func() bool
	// APIMonetizationFor releases monetization to one account's service
	// calls (ADR-20261020170649). Nil follows APIMonetization alone.
	APIMonetizationFor func(accountID string) bool
	// Wake is the optional wake-on-demand seam (ADR-196). nil keeps the
	// legacy fail-fast behaviour for a parked target.
	Wake ServiceProxyWaker
	// ObserveCall is the optional ADR-977 learner seam. It receives every
	// call that reached the target's guest from a production caller, with
	// woken true when the call itself restored the target.
	ObserveCall func(callerAppID, targetAppID string, woken bool)
	// WakeDeployment is the optional deployment-scoped wake seam used by
	// version-affinity calls. It prevents a warm sibling from suppressing the
	// selected cohort's restore.
	WakeDeployment ServiceProxyDeploymentWaker
	// EvictEndpoint drops one instance from the gateway routing cache once the
	// bridge has proved it gone, the same eviction the public edge performs.
	// Without it a stopped instance stays listed until the next control-plane
	// replay, so a retry or the next call is routed to it again instead of
	// waking the app. nil keeps only the proxy-local quarantine.
	EvictEndpoint func(appID, instanceID string)
	// ValidateDeployment is required only for exact deployment overrides. Nil
	// fails closed when the override header is present.
	ValidateDeployment    ServiceProxyDeploymentValidator
	ResolveChaos          ServiceProxyChaosResolver
	ObserveChaosMatch     ServiceProxyChaosObserver
	ObserveRequestAttempt ServiceProxyRequestAttemptObserver
	ObserveTCPAttempt     ServiceProxyChaosObserver
	// ObserveRequest receives only an actual vmmd response from the selected
	// target, never a platform rejection or synthetic chaos response (ADR-429).
	ObserveRequest func(*http.Request, ServiceRequestObservation)
	// InferCallerRequest returns what the local vmmd knows of the one request
	// the calling instance (identified by remoteAddr) is serving: its
	// traceparent, for a call that arrived without trace context (ADR-1138),
	// and its deadline (ADR-20261102082606). Nil disables both.
	InferCallerRequest func(ctx context.Context, remoteAddr string) InferredCallerRequest
	// CallerDeadlines bounds each service call by the calling request's
	// remaining budget (ADR-20261102082606, FAAS_SERVICE_CALL_DEADLINES).
	CallerDeadlines bool
	// Metrics observes internal call outcomes, cold-path wake latency, and
	// ADR-201 §2 breaker transitions. nil is allowed and every observation
	// is a no-op — the breaker keeps working and simply publishes nothing.
	Metrics     *Metrics
	EndpointTTL time.Duration
	Now         func() time.Time
	Log         *slog.Logger
	// MintCallerAssertion attaches a verifiable statement of who called
	// (ADR-206). nil attaches nothing.
	MintCallerAssertion ServiceCallerMinter
	// LocalNodeID is this gateway's compute node. When set, endpoint
	// selection prefers a replica on this node before crossing the network
	// (ADR-168 refinement). Empty preserves flat round-robin.
	LocalNodeID string
	// Breaker is the endpoint health breaker (ADR-201 §2). Nil installs
	// circuit.LegacyQuarantineConfig, which reproduces the fixed-TTL
	// quarantine this field replaced: one failure benches an endpoint for
	// EndpointTTL with no backoff growth. cmd/gatewayd-internal passes a
	// DefaultConfig group when FAAS_GATEWAY_CIRCUIT_BREAKER is on.
	Breaker *circuit.Group
	// RetryPolicy applies the same attempt, idempotency, request-deadline,
	// and aggregate-budget contract as public edge retries. The zero value
	// preserves the historical service-proxy default of one replay.
	RetryPolicy RetryPolicy
	// RetryBudget may be shared with the public handler so all platform-
	// generated retries for an app draw from the same aggregate allowance.
	RetryBudget        *RetryBudget
	TrafficDeadlines   *trafficdeadline.Signer
	TrafficRevocations *trafficrevocation.Registry
	// TrafficFenceFlags is the revocation fence kill switch; nil enforces it.
	TrafficFenceFlags *platformflags.Set
}

// ServiceProxy is an HTTP service-name router backed by the gateway's live
// endpoint registry. It caches registry snapshots for a short lease, avoids
// endpoints that recently failed transport, and retries one alternate target
// for safe idempotent requests.
type ServiceProxy struct {
	authorizeBound            ServiceProxyAuthorizer
	admitRuntime              func(context.Context, string, string) error
	apiMonetization           func() bool
	apiMonetizationFor        func(accountID string) bool
	admitManagedAsync         ServiceProxyAsyncAdmitter
	mintAssertion             ServiceCallerMinter
	localNodeID               string
	provider                  ServiceEndpointProvider
	policy                    ServicePolicyPinner
	resolve                   ServiceProxyResolver
	authorize                 ServiceProxyAuthorizer
	allowAlias                ServiceAliasAllowed
	resolveCaller             ServiceProxyCallerResolver
	resolveCallerIdentity     ServiceProxyCallerIdentityResolver
	resolveRelease            ServiceProxyReleaseResolver
	devBridge                 ServiceProxyDevBridge
	forward                   func(Target) http.Handler
	rawForward                func(Target) http.Handler
	wake                      ServiceProxyWaker
	wakeDeployment            ServiceProxyDeploymentWaker
	evictEndpoint             func(appID, instanceID string)
	validateDeployment        ServiceProxyDeploymentValidator
	resolveChaos              ServiceProxyChaosResolver
	observeChaosMatch         ServiceProxyChaosObserver
	observeRequestAttempt     ServiceProxyRequestAttemptObserver
	observeTCPAttempt         ServiceProxyChaosObserver
	observeRequest            func(*http.Request, ServiceRequestObservation)
	inferCallerRequest        func(context.Context, string) InferredCallerRequest
	callerDeadlines           bool
	metrics                   *Metrics
	endpointTTL               time.Duration
	now                       func() time.Time
	log                       *slog.Logger
	policyRefusals            publicRoutingRefusalLog
	resolveEnvironmentBinding ServiceProxyEnvironmentBindingResolver
	observeCall               func(callerAppID, targetAppID string, woken bool)

	breaker            *circuit.Group
	retryPolicy        RetryPolicy
	retryBudget        *RetryBudget
	trafficDeadlines   *trafficdeadline.Signer
	trafficRevocations *trafficrevocation.Registry
	trafficFenceFlags  *platformflags.Set

	mu           sync.Mutex
	snapshots    map[string]serviceProxySnapshot
	next         map[string]uint64
	nextSeen     map[string]time.Time
	lastSweep    time.Time
	chaosOrdinal atomic.Uint64
}

type serviceProxySnapshot struct {
	fetchedAt time.Time
	endpoints []ServiceEndpoint
}

// NewServiceProxy constructs a fail-closed service proxy.
func NewServiceProxy(cfg ServiceProxyConfig) *ServiceProxy {
	ttl := cfg.EndpointTTL
	if ttl <= 0 {
		ttl = serviceProxyDefaultEndpointTTL
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	breaker := cfg.Breaker
	if breaker == nil {
		// Flag-off equivalence: the legacy config is a single-failure,
		// flat-TTL bench, which is byte-for-byte what the quarantine map
		// did. Pinned by TestLegacyConfigMatchesQuarantine.
		legacy := circuit.LegacyQuarantineConfig()
		legacy.Window = ttl
		legacy.OpenDuration = ttl
		legacy.MaxOpenDuration = ttl
		breaker = circuit.NewGroup(legacy, now)
	}
	// Transitions are observed here rather than at each call site so the
	// metric cannot drift from the state machine: every state change goes
	// through the group, including the ones settled lazily inside Allow and
	// State.
	if cfg.Metrics != nil {
		breaker = breaker.WithTransitionObserver(func(key string, from, to circuit.State) {
			cfg.Metrics.IncCircuitTransition(string(from), string(to))
		})
	}
	retryPolicy := cfg.RetryPolicy
	if retryPolicy.MaxAttempts == 0 {
		retryPolicy.MaxAttempts = 2
		retryPolicy.MinRemaining = time.Duration(api.EdgeRuleRetryDefaultMinRemainingMs) * time.Millisecond
	}
	if retryPolicy.MaxAttempts < 1 {
		retryPolicy.MaxAttempts = 1
	}
	if retryPolicy.MaxAttempts > api.EdgeRuleRetryMaxAttempts {
		retryPolicy.MaxAttempts = api.EdgeRuleRetryMaxAttempts
	}
	retryPolicy.Enabled = retryPolicy.MaxAttempts >= 2
	if retryPolicy.BudgetPercent <= 0 {
		retryPolicy.BudgetPercent = api.EdgeRuleRetryDefaultBudgetPercent
	} else if retryPolicy.BudgetPercent > api.MaxEdgeRuleRetryBudgetPercent {
		retryPolicy.BudgetPercent = api.MaxEdgeRuleRetryBudgetPercent
	}
	if retryPolicy.BudgetMinRetries <= 0 {
		retryPolicy.BudgetMinRetries = api.EdgeRuleRetryDefaultBudgetMin
	} else if retryPolicy.BudgetMinRetries > api.MaxEdgeRuleRetryBudgetMin {
		retryPolicy.BudgetMinRetries = api.MaxEdgeRuleRetryBudgetMin
	}
	retryBudget := cfg.RetryBudget
	if retryBudget == nil {
		retryBudget = NewRetryBudget(0, now)
	}
	return &ServiceProxy{
		admitRuntime:              cfg.AdmitRuntime,
		apiMonetization:           cfg.APIMonetization,
		apiMonetizationFor:        cfg.APIMonetizationFor,
		mintAssertion:             cfg.MintCallerAssertion,
		localNodeID:               strings.TrimSpace(cfg.LocalNodeID),
		provider:                  cfg.Provider,
		policy:                    cfg.Policy,
		resolve:                   cfg.Resolve,
		authorize:                 cfg.Authorize,
		admitManagedAsync:         cfg.AdmitManagedAsync,
		allowAlias:                cfg.AllowAlias,
		resolveCaller:             cfg.ResolveCaller,
		resolveCallerIdentity:     cfg.ResolveCallerIdentity,
		resolveRelease:            cfg.ResolveRelease,
		authorizeBound:            cfg.AuthorizeBound,
		devBridge:                 cfg.DevBridge,
		forward:                   cfg.Forward,
		rawForward:                cfg.RawForward,
		wake:                      cfg.Wake,
		wakeDeployment:            cfg.WakeDeployment,
		evictEndpoint:             cfg.EvictEndpoint,
		validateDeployment:        cfg.ValidateDeployment,
		resolveChaos:              cfg.ResolveChaos,
		observeChaosMatch:         cfg.ObserveChaosMatch,
		observeRequestAttempt:     cfg.ObserveRequestAttempt,
		observeTCPAttempt:         cfg.ObserveTCPAttempt,
		observeRequest:            cfg.ObserveRequest,
		inferCallerRequest:        cfg.InferCallerRequest,
		callerDeadlines:           cfg.CallerDeadlines,
		metrics:                   cfg.Metrics,
		endpointTTL:               ttl,
		now:                       now,
		log:                       log,
		breaker:                   breaker,
		retryPolicy:               retryPolicy,
		retryBudget:               retryBudget,
		trafficDeadlines:          cfg.TrafficDeadlines,
		trafficRevocations:        cfg.TrafficRevocations,
		trafficFenceFlags:         cfg.TrafficFenceFlags,
		snapshots:                 make(map[string]serviceProxySnapshot),
		next:                      make(map[string]uint64),
		nextSeen:                  make(map[string]time.Time),
		observeCall:               cfg.ObserveCall,
		resolveEnvironmentBinding: cfg.ResolveEnvironmentBinding,
	}
}

// ServeHTTP accepts /v1/internal/services/{service}[/{path...}], the
// guest-facing <service>.svc.gregale Host form, and a bound
// <service>.internal alias. The service segment is resolved to an app; the
// remaining path is forwarded unchanged.
func (p *ServiceProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Outermost: a gRPC caller gets the platform's errors as gRPC statuses;
	// the trace and dependency-health writers still see the HTTP status.
	w, finishGRPC := wrapGRPCPlatformErrors(w, r)
	defer finishGRPC()
	defer func() { cancelStampedRequestBudget(r.Context()) }() //nolint:contextcheck // release every timer on the final rebound request context.
	dependencyStarted := p.now()
	service, targetPath, alias, ok := parseServiceProxyRequest(r)
	if !ok {
		serviceProxyProblem(w, http.StatusNotFound, "service request must use /v1/internal/services/<name>[/<path>], <name>.svc.gregale, or a bound <name>.internal")
		return
	}
	// A service call uses the same bounded guest-evidence sink as public
	// requests so target flag decisions can be attached to this dependency span.
	r = withGuestExecutionEvidence(r, p.apiMonetization != nil && p.apiMonetization())
	r = withServiceWakeRecorder(r)
	// A caller that forwarded no trace context joins the trace of the one
	// request its instance is serving, marked as inferred (ADR-1138); the same
	// lookup names that request's deadline (ADR-20261102082606).
	r, inferredDeadline := p.withInferredCaller(r)
	// The guest-facing service-proxy listener is a standalone http.Server, not
	// wrapped by otelhttp. Extract W3C context here so a caller that forwards
	// its inbound traceparent joins the original request instead of always
	// starting a new service-call trace.
	parentCtx := propagation.TraceContext{}.Extract(r.Context(), propagation.HeaderCarrier(r.Header))
	parentCtx = WithStartTime(parentCtx, dependencyStarted)
	parentCtx = withTrafficDecision(parentCtx, true)
	dependencyCtx, dependencySpan := dependencytrace.StartClientSpan(parentCtx, serviceProxySpanName(service), //nolint:contextcheck // extracted W3C trace context inherits r.Context() through propagation.Extract.
		attribute.String("gregale.dependency.type", "managed_binding"),
		attribute.String("gregale.dependency.kind", "service_proxy"),
		attribute.String("http.request.method", r.Method),
	)
	if traceInferredOf(r) {
		dependencySpan.SetAttributes(attribute.Bool("gregale.trace.inferred", true))
	}
	if validServiceDNSLabel(service) {
		dependencySpan.SetAttributes(attribute.String("gregale.service.name", service))
	}
	upgrade := isUpgradeRequest(r)
	traceWriter := &serviceProxyTraceResponseWriter{ResponseWriter: w}
	var dependencyHealthCaller ServiceCaller
	// dependencyWoke records that the call found its target parked and held
	// while it was restored (ADR-196), for the per-edge wake counter that the
	// service map's cold-call share reads (ADR-1131).
	dependencyWoke := false
	var dependencyHealthTarget ServiceTarget
	dependencyCallEligible := false
	dispatchWriter := http.ResponseWriter(traceWriter)
	if upgrade {
		// A hijacked response needs the original writer. The ordinary trace
		// writer intentionally records HTTP response status only and does not
		// impersonate net.Hijacker.
		dispatchWriter = w
	}
	// ADR-20261019200059: an HTTP caller probes over its canonical
	// <service>.svc.gregale URL; the binding stage below still requires its
	// declared binding, as the .internal alias always has.
	hostService, hostForm := parseServiceProxyHost(r.Host)
	probe := isServiceBindingProbeRequest(r, targetPath, alias || hostForm && hostService == service)
	if probe {
		dependencySpan.SetAttributes(attribute.Bool("gregale.service.probe", true))
	}
	setProbeStage := func(stage string) {
		if probe {
			dispatchWriter.Header().Set(api.ServiceBindingProbeResponseHeader, api.ServiceBindingProbeVersion)
			dispatchWriter.Header().Set(api.ServiceBindingProbeStageHeader, stage)
		}
	}
	setProbeStage("identity")
	defer func() {
		status := traceWriter.status
		if status == 0 {
			// net/http implicitly commits 200 when a handler returns without
			// writing a response.
			status = http.StatusOK
		}
		if !upgrade {
			dependencySpan.SetAttributes(attribute.Int("http.response.status_code", status))
			if status >= http.StatusBadRequest {
				dependencySpan.SetStatus(codes.Error, strconv.Itoa(status))
			}
			if dependencyCallEligible {
				failed := serviceProxyDependencyFailed(status, dependencyHealthTarget.AppProtocol, traceWriter.Header())
				if failed && status < http.StatusInternalServerError {
					// Native gRPC can fail in its terminal trailer while the HTTP
					// status remains 200. Keep the span status aligned with the
					// final dependency outcome recorded in the edge metric.
					dependencySpan.SetStatus(codes.Error, "service dependency failed")
				}
				p.metrics.ObserveServiceDependencyEdge(
					dependencyHealthCaller.AppID,
					dependencyHealthTarget.AppID,
					failed,
					p.now().Sub(dependencyStarted),
					traceIDFromContext(dependencyCtx),
				)
				if dependencyWoke {
					p.metrics.IncServiceDependencyEdgeWake(dependencyHealthCaller.AppID, dependencyHealthTarget.AppID)
				}
				if dependencyHealthCaller.DeploymentID != "" {
					p.metrics.ObserveServiceDependencyCall(dependencyHealthCaller.AppID, dependencyHealthCaller.DeploymentID, failed)
				}
			}
		}
		decision := trafficDecisionEvidence(r.Context(), status, true) //nolint:contextcheck // final rebound context includes lifetime fences added after span entry.
		dependencySpan.SetAttributes(decision.attributes()...)
		p.metrics.observeTrafficDecision(decision)
		if evidence, ok := guestExecutionEvidenceFromContext(r.Context()); ok { //nolint:contextcheck // the deferred read observes the shared evidence sink through the dependency request context.
			addServiceFlagEvidenceEvents(dependencySpan, evidence.FlagEvidenceJSON)
		}
		dependencySpan.End()
	}()
	r = r.WithContext(dependencyCtx)
	if p.consumeManagedDeadline(dispatchWriter, r) {
		return
	}
	dependencyCtx = r.Context()
	caller := strings.TrimSpace(r.Header.Get(ServiceProxyCallerAppHeader))
	callerDeploymentID := ""
	if p.resolveCallerIdentity != nil || p.resolveCaller != nil {
		var resolved string
		var err error
		if p.resolveCallerIdentity != nil {
			resolved, callerDeploymentID, err = p.resolveCallerIdentity(dependencyCtx, r.RemoteAddr)
		} else {
			resolved, err = p.resolveCaller(dependencyCtx, r.RemoteAddr)
		}
		if err != nil {
			if handleForwardRequestCancellation(dispatchWriter, r, true) {
				return
			}
			// The guest only sees a generic 503, and the call's span is dropped
			// before authorization stamps a tenant, so this line is the only
			// record of why (production-us e2e Bug 4: every service call from a
			// draining node failed after the 2 s lookup bound, unexplained).
			p.log.Warn("gateway: service caller identity lookup failed", "service", service, "remote", r.RemoteAddr, "err", err)
			p.metrics.IncServiceCall(ServiceCallUnauthenticated)
			serviceProxyProblem(dispatchWriter, http.StatusServiceUnavailable, "caller identity is unavailable")
			return
		}
		if resolved == "" {
			p.metrics.IncServiceCall(ServiceCallUnauthenticated)
			serviceProxyProblem(dispatchWriter, http.StatusForbidden, "caller identity is unknown")
			return
		}
		if caller != "" && resolved != caller {
			p.metrics.IncServiceCall(ServiceCallDenied)
			serviceProxyProblem(dispatchWriter, http.StatusForbidden, "caller identity does not match the node identity")
			return
		}
		caller = resolved
	}
	if caller == "" {
		p.metrics.IncServiceCall(ServiceCallUnauthenticated)
		serviceProxyProblem(dispatchWriter, http.StatusUnauthorized, "caller identity is required")
		return
	}
	if p.policy != nil && p.trafficRevocations != nil {
		// Durable policy and security stores use UUID app identities. Reject
		// malformed callers before requesting a security epoch for them.
		if _, err := uuid.Parse(caller); err != nil {
			p.metrics.IncServiceCall(ServiceCallDenied)
			serviceProxyProblem(dispatchWriter, http.StatusForbidden, "caller identity is unknown")
			return
		}
	}
	if validateManagedDeadlineCaller(dispatchWriter, r, caller) {
		return
	}
	// Only the caller app is known here: a platform-wide switch covers the
	// whole call, and an account rule applies once authorization names it.
	if trafficFenceOff(p.trafficFenceFlags, "") {
		markTrafficFenceOff(r, p.metrics, "managed_service")
	}
	callerScopes := []trafficrevocation.Scope{{Kind: "app", ID: caller}}
	if callerDeploymentID != "" {
		callerScopes = append(callerScopes, trafficrevocation.Scope{Kind: "deployment", ID: callerDeploymentID})
	}
	if enrollTrafficScopes(dispatchWriter, r, p.trafficRevocations, callerScopes...) {
		return
	}
	dependencyCtx = r.Context()
	if requested, present, valid := serviceReleaseFromRequest(r); present && valid {
		dependencyCtx = context.WithValue(dependencyCtx, requestedServiceReleaseKey{}, requested)
		r = r.WithContext(dependencyCtx)
	}
	var environmentBinding *ServiceProxyEnvironmentBinding
	if p.resolveEnvironmentBinding != nil {
		binding, managed, found, err := p.resolveEnvironmentBinding(dependencyCtx, caller, callerDeploymentID, service)
		if err != nil {
			if handleForwardRequestCancellation(dispatchWriter, r, true) {
				return
			}
			if errors.Is(err, ErrServiceProxyBindingDenied) || errors.Is(err, ErrServiceProxyDenied) {
				p.metrics.IncServiceCall(ServiceCallBindingDenied)
				serviceProxyProblem(dispatchWriter, http.StatusForbidden, "caller has no active GitOps binding for this service")
				return
			}
			serviceProxyProblem(dispatchWriter, http.StatusServiceUnavailable, "GitOps service route is unavailable")
			return
		}
		if managed && !found {
			p.metrics.IncServiceCall(ServiceCallBindingDenied)
			serviceProxyProblem(dispatchWriter, http.StatusForbidden, "caller has no active GitOps binding for this service")
			return
		}
		if found {
			if !managed || binding.Target.AppID == "" || binding.TargetDeploymentID == "" || binding.ReleaseSetID == "" ||
				binding.AccountID == "" || callerDeploymentID == "" {
				serviceProxyProblem(dispatchWriter, http.StatusServiceUnavailable, "GitOps service route is incomplete")
				return
			}
			environmentBinding = &binding
		}
	}
	setProbeStage("binding")
	p.withServiceRoutingInputs(r, callerDeploymentID, targetPath, probe)
	if p.pinServicePolicy(dispatchWriter, r, caller, service, alias, environmentBinding) {
		return
	}
	dependencyCtx = r.Context()
	traceWriter.policyRevision = TrafficPolicyRevision(dependencyCtx)
	if traceWriter.policyRevision != "" {
		dependencySpan.SetAttributes(attribute.String("gregale.traffic.policy_revision", traceWriter.policyRevision))
	}
	if alias || probe {
		markTrafficPhase(r.Context(), trafficAuthentication)
		if environmentBinding != nil {
			// The exact deployment-scoped resolver already proved this alias
			// against the active reviewed graph.
		} else if p.allowAlias == nil && p.policy == nil {
			serviceProxyProblem(dispatchWriter, http.StatusServiceUnavailable, "service alias authorizer is not wired")
			return
		} else {
			allowed, err := p.serviceAliasAllowed(dependencyCtx, caller, service)
			if err != nil {
				if handleForwardRequestCancellation(dispatchWriter, r, true) {
					return
				}
				serviceProxyProblem(dispatchWriter, http.StatusServiceUnavailable, "service alias authorization is unavailable")
				return
			}
			if !allowed {
				p.metrics.IncServiceCall(ServiceCallBindingDenied)
				serviceProxyProblem(dispatchWriter, http.StatusForbidden, "caller has not declared this service binding")
				return
			}
		}
	}
	setProbeStage("discovery")
	markTrafficPhase(r.Context(), trafficOwnership)
	var target ServiceTarget
	var err error
	if environmentBinding != nil {
		target = environmentBinding.Target
	} else {
		target, err = p.resolveTarget(dependencyCtx, caller, service)
		if err != nil {
			if handleForwardRequestCancellation(dispatchWriter, r, true) {
				return
			}
			if errors.Is(err, ErrServiceProxyNotFound) {
				p.metrics.IncServiceCall(ServiceCallNotFound)
				serviceProxyProblem(dispatchWriter, http.StatusNotFound, "service is not registered")
				return
			}
			// The cause can name internal hosts or store errors; tenant
			// code gets a stable detail and operators get the log.
			if p.log != nil {
				p.log.Warn("service proxy: resolve target failed", "service", service, "err", err)
			}
			serviceProxyProblem(dispatchWriter, http.StatusServiceUnavailable, "service target is unavailable; retry shortly")
			return
		}
	}
	dependencyHealthTarget = target
	setProbeStage("authorization")
	markTrafficPhase(r.Context(), trafficAuthentication)
	if p.authorize == nil && p.policy == nil {
		serviceProxyProblem(dispatchWriter, http.StatusServiceUnavailable, "service proxy authorizer is not wired")
		return
	}
	dependencySpan.SetAttributes(attribute.String("gregale.service.target_app_id", target.AppID))
	authorize := p.authorizeServiceCaller
	if environmentBinding != nil && environmentBinding.FrozenPolicy && p.policy == nil {
		authorize = p.authorizeBound
		if authorize == nil {
			serviceProxyProblem(dispatchWriter, http.StatusServiceUnavailable, "frozen service authorization is unavailable")
			return
		}
	}
	callerInfo, err := authorize(dependencyCtx, caller, target.AppID)
	if err != nil {
		if handleForwardRequestCancellation(dispatchWriter, r, true) {
			return
		}
		if errors.Is(err, ErrServiceProxyPreviewProductionDenied) {
			p.metrics.IncServiceCall(ServiceCallPreviewDenied)
			api.WriteProblem(dispatchWriter, api.NewProblem(
				http.StatusForbidden,
				api.CodePreviewProductionDependencyDenied,
				"Preview dependency denied",
				"this project blocks preview applications from calling production services; use an isolated preview dependency or explicitly set preview_service_policy to allow_marked",
			))
			return
		}
		if errors.Is(err, ErrServiceProxyBindingDenied) {
			p.metrics.IncServiceCall(ServiceCallBindingDenied)
			serviceProxyProblem(dispatchWriter, http.StatusForbidden, "caller has not declared this service binding")
			return
		}
		if errors.Is(err, ErrServiceProxyCallerDenied) {
			p.metrics.IncServiceCall(ServiceCallCallerDenied)
			serviceProxyProblem(dispatchWriter, http.StatusForbidden, "target does not allow this service caller")
			return
		}
		if errors.Is(err, ErrServiceProxyPreviewDenied) {
			p.metrics.IncServiceCall(ServiceCallPreviewDenied)
			serviceProxyProblem(dispatchWriter, http.StatusForbidden, "production service does not accept calls from preview apps")
			return
		}
		if errors.Is(err, ErrServiceProxyDenied) {
			p.metrics.IncServiceCall(ServiceCallDenied)
			serviceProxyProblem(dispatchWriter, http.StatusForbidden, "caller is not allowed to reach this service")
			return
		}
		serviceProxyProblem(dispatchWriter, http.StatusServiceUnavailable, "service authorization is unavailable")
		return
	}
	if callerInfo.AppID == caller && callerDeploymentID != "" {
		// The resolver binds this ID to the live source instance. Copy it only
		// after the tenant authorizer confirms the caller app.
		callerInfo.DeploymentID = callerDeploymentID
	}
	if environmentBinding != nil {
		if callerInfo.AppID != caller || callerInfo.AccountID != environmentBinding.AccountID {
			p.metrics.IncServiceCall(ServiceCallDenied)
			serviceProxyProblem(dispatchWriter, http.StatusForbidden, "caller is not allowed to reach this GitOps service")
			return
		}
		callerInfo.RequireHTTPS = environmentBinding.RequireHTTPS
		callerInfo.CallScope = environmentBinding.CallScope
		callerInfo.Reliability = environmentBinding.Reliability
	}
	dependencyHealthCaller = callerInfo
	if validateManagedDeadlineAccount(dispatchWriter, r, callerInfo.AccountID) {
		return
	}
	if !trafficFenceIsOff(r.Context()) && trafficFenceOff(p.trafficFenceFlags, callerInfo.AccountID) {
		markTrafficFenceOff(r, p.metrics, "managed_service")
	}
	if enrollTrafficScopes(dispatchWriter, r, p.trafficRevocations,
		trafficrevocation.Scope{Kind: "account", ID: callerInfo.AccountID}, trafficrevocation.Scope{Kind: "app", ID: target.AppID}) {
		return
	}
	dependencyCtx = r.Context()
	if callerInfo.AppID != "" {
		// This identity is sourced from the tenant authorizer and stamped only
		// after authorization, so trace search cannot trust a guest header.
		dependencySpan.SetAttributes(attribute.String("gregale.service.caller_app_id", callerInfo.AppID))
	}
	if callerInfo.Reliability != nil && callerInfo.Reliability.TimeoutMS > 0 {
		if p.trafficDeadlines == nil || callerInfo.AccountID == "" {
			writeTrafficDeadlineError(dispatchWriter, r, trafficdeadline.ErrUnavailable)
			return
		}
		callTimeout := time.Duration(callerInfo.Reliability.TimeoutMS) * time.Millisecond
		callTimeout = min(callTimeout, time.Duration(api.MaxServiceReliabilityTimeoutMS)*time.Millisecond)
		boundedCtx, cancel, _ := reqbudget.WithStarted(dependencyCtx, dependencyStarted, callTimeout, callTimeout, "service_proxy", target.AppID)
		defer cancel()
		dependencyCtx = boundedCtx
		r = r.WithContext(newManagedDeadlineChain(boundedCtx, callerInfo.AccountID))
		dependencyCtx = r.Context()
	}
	// The call may run only as long as the request that made it
	// (ADR-20261102082606). WithStarted only tightens, so a forwarded value
	// can shorten the call and never extend it.
	if deadline, known := callerDeadline(r, inferredDeadline, dependencyStarted); p.callerDeadlines && known {
		now := p.now()
		remaining := deadline.Sub(now) - api.ServiceCallDeadlineHopOverhead
		if remaining <= 0 {
			writeRequestBudgetExceeded(dispatchWriter, r, "the calling request's deadline has passed; the service call was not made")
			return
		}
		boundedCtx, cancel, _ := reqbudget.WithStarted(dependencyCtx, now, remaining, remaining, "service_proxy_caller", target.AppID)
		defer cancel()
		r = r.WithContext(boundedCtx)
		dependencyCtx = r.Context()
	}
	// Only the authorizer can establish the tenant identity. Stamp it after a
	// successful authorization so the in-process retained-span exporter can
	// route this platform-owned span to apid without a customer API key.
	if callerInfo.AccountID != "" {
		dependencySpan.SetAttributes(attribute.String(retainedSpanAccountIDAttribute, callerInfo.AccountID))
		if p.apiMonetizationFor != nil && p.apiMonetizationFor(callerInfo.AccountID) {
			ownUsageHeader(r)
		}
	}
	if !probe && callerInfo.CallScope != nil && !callerInfo.CallScope.Allows(r.Method, targetPath) {
		p.metrics.IncServiceCall(ServiceCallScopeDenied)
		serviceProxyProblem(dispatchWriter, http.StatusForbidden, "target service does not allow this caller method and path")
		return
	}
	if callerInfo.RequireHTTPS && r.TLS == nil {
		p.metrics.IncServiceCall(ServiceCallTransportDenied)
		serviceProxyProblem(dispatchWriter, http.StatusForbidden, "this caller requires HTTPS for service bindings")
		return
	}
	setProbeStage("routing")
	if r.Header.Get(devbridge.ContextHeader) != "" || r.Header.Get(devbridge.SessionHeader) != "" || r.Header.Get(devbridge.TokenHeader) != "" {
		if callerInfo.RehearsalRunID != "" {
			serviceProxyProblem(dispatchWriter, http.StatusForbidden, "rehearsal apps cannot use development tunnels")
			return
		}
		if p.devBridge == nil || p.resolveCallerIdentity == nil {
			serviceProxyProblem(dispatchWriter, http.StatusServiceUnavailable, "development service routing is unavailable")
			return
		}
		if probe {
			serviceProxyProblem(dispatchWriter, http.StatusConflict, "development session calls cannot use a production binding probe")
			return
		}
		dependencyCallEligible = true
		p.devBridge(dispatchWriter, r, callerInfo, target, targetPath)
		return
	}
	if probe {
		p.serveServiceBindingProbe(dispatchWriter, r, target, environmentBinding)
		return
	}
	if p.admitManagedAsync != nil && p.admitManagedAsync(dispatchWriter, r, callerInfo, target, targetPath) {
		return
	}
	if p.provider == nil || p.forward == nil {
		serviceProxyProblem(dispatchWriter, http.StatusServiceUnavailable, "service proxy transport is not wired")
		return
	}
	releaseID, releasePresent, releaseValid := serviceReleaseFromRequest(r)
	if releasePresent && !releaseValid {
		serviceProxyProblem(dispatchWriter, http.StatusBadRequest, "X-Gregale-Release must contain one release ID")
		return
	}
	releaseDeploymentID := ""
	if environmentBinding != nil {
		if releasePresent && releaseID != environmentBinding.ReleaseSetID {
			serviceProxyProblem(dispatchWriter, http.StatusConflict, "GitOps service bindings only route the active reviewed release")
			return
		}
		releaseID = environmentBinding.ReleaseSetID
		releaseDeploymentID = environmentBinding.TargetDeploymentID
		r = r.WithContext(context.WithValue(dependencyCtx, serviceReleaseContextKey{}, releaseID))
		dispatchWriter.Header().Set(api.ReleaseHeader, releaseID)
	}
	if releasePresent && (p.resolveRelease == nil || callerDeploymentID == "") {
		serviceProxyProblem(dispatchWriter, http.StatusForbidden, "release pin requires verified caller deployment identity")
		return
	}
	if environmentBinding == nil && p.resolveRelease != nil && p.resolveCallerIdentity != nil {
		requested := ""
		if releasePresent {
			requested = releaseID
		}
		var releaseErr error
		releaseID, releaseDeploymentID, releaseErr = p.resolveServiceRelease(dependencyCtx, caller, callerDeploymentID, target.AppID, requested)
		if releaseErr != nil {
			status := http.StatusServiceUnavailable
			switch {
			case errors.Is(releaseErr, ErrReleaseGone):
				status = http.StatusGone
			case errors.Is(releaseErr, ErrReleaseConflict):
				status = http.StatusConflict
			}
			serviceProxyProblem(dispatchWriter, status, "project release cannot route this service call")
			return
		}
		if releaseID != "" {
			r = r.WithContext(context.WithValue(dependencyCtx, serviceReleaseContextKey{}, releaseID))
			dispatchWriter.Header().Set(api.ReleaseHeader, releaseID)
		}
	}
	overrideID, overridePresent, overrideValid := serviceDeploymentOverrideFromRequest(r)
	if overridePresent && releaseDeploymentID != "" {
		serviceProxyProblem(dispatchWriter, http.StatusConflict, "exact deployment override conflicts with the project release")
		return
	}
	if releaseDeploymentID != "" {
		overrideID, overridePresent, overrideValid = releaseDeploymentID, true, true
	}
	if overridePresent && releaseDeploymentID == "" {
		if !overrideValid {
			p.metrics.IncServiceCall(ServiceCallOverrideRejected)
			serviceProxyProblem(dispatchWriter, http.StatusBadRequest, "Gregale-Target-Deployment must contain one deployment ID")
			return
		}
		if p.validateDeployment == nil && p.policy == nil {
			p.metrics.IncServiceCall(ServiceCallOverrideUnavailable)
			serviceProxyProblem(dispatchWriter, http.StatusServiceUnavailable, "service deployment validation is unavailable")
			return
		}
		live, err := p.validateServiceDeployment(dependencyCtx, target.AppID, overrideID)
		if err != nil {
			p.metrics.IncServiceCall(ServiceCallOverrideUnavailable)
			p.log.Warn("gateway: service deployment validation failed", "app", target.AppID, "err", err)
			serviceProxyProblem(dispatchWriter, http.StatusServiceUnavailable, "service deployment validation is unavailable")
			return
		}
		if !live {
			p.metrics.IncServiceCall(ServiceCallOverrideRejected)
			serviceProxyProblem(dispatchWriter, http.StatusUnprocessableEntity, "deployment is not live for the target service")
			return
		}
		recordTrafficDeploymentPinned(r.Context())
	}
	versionKey, versionKeyOutcome := versionAffinityKeyFromRequest(r)
	p.metrics.ObserveVersionAffinityKey(versionAffinitySurfaceService, versionKeyOutcome)
	versionDeploymentID := overrideID
	if p.policy != nil {
		var err error
		versionDeploymentID, err = p.serviceSnapshotDeployment(r.Context(), target.AppID)
		var missing *ServiceEnvironmentMissingError
		if errors.As(err, &missing) {
			p.metrics.IncServiceCall(ServiceCallEnvironmentDenied)
			serviceProxyProblem(dispatchWriter, http.StatusForbidden,
				fmt.Sprintf("service %q has no deployment in environment %q; deploy it to %q", service, missing.Environment, missing.Environment))
			return
		}
		if err != nil {
			serviceProxyProblem(dispatchWriter, http.StatusServiceUnavailable, "service routing policy has no admitted deployment")
			return
		}
	} else if !overridePresent && versionKey != "" {
		if resolver, ok := p.provider.(versionAffinityResolver); ok {
			versionDeploymentID, _ = resolver.AffinityDeployment(target.AppID, versionKey)
		}
	}
	if versionDeploymentID != "" {
		dependencySpan.SetAttributes(attribute.String("gregale.traffic.selected_deployment_id", versionDeploymentID))
	}
	if p.admitRuntime != nil {
		if err := p.admitRuntime(dependencyCtx, target.AppID, versionDeploymentID); err != nil {
			var problem *api.Problem
			if errors.As(err, &problem) {
				api.WriteProblem(dispatchWriter, problem)
			} else {
				serviceProxyProblem(dispatchWriter, http.StatusServiceUnavailable, "budget admission is unavailable")
			}
			return
		}
	}
	var responseFault *scenarioHTTPResponseFault
	if !probe && !upgrade && target.ScenarioTestRunID != "" && p.resolveChaos != nil {
		var handled bool
		handled, responseFault = p.applyScenarioChaos(dispatchWriter, r, dependencySpan, target.ScenarioTestRunID, callerInfo.AppID, service)
		if handled {
			dependencyCallEligible = true
			return
		}
	}
	// From this point, the request has passed identity, target, and binding
	// checks and is an actual managed dependency attempt. Count route/wake
	// failures as well as final upstream responses, but exclude malformed or
	// unauthorized requests from release health.
	dependencyCallEligible = true
	if versionDeploymentID != "" && enrollTrafficScopes(dispatchWriter, r, p.trafficRevocations,
		trafficrevocation.Scope{Kind: "deployment", ID: versionDeploymentID}) {
		return
	}
	endpoints, woken, served := p.routableEndpoints(dispatchWriter, r, target.AppID, versionDeploymentID)
	dependencyWoke = woken
	if !served {
		return
	}
	if responseFault != nil {
		capture := newScenarioHTTPResponseWriter(dispatchWriter)
		if p.dispatch(capture, r, targetPath, target, callerInfo, endpoints, woken, versionDeploymentID) { //nolint:contextcheck // dispatch retains the inbound request and its existing budget.
			dependencyWoke = true
		}
		capture.finish(r.Context(), func() {
			p.observeScenarioHTTPFault(dependencySpan, responseFault.runID, responseFault.callerAppID, responseFault.generation, responseFault.rule)
			dispatchWriter.Header().Set("X-Gregale-Chaos-Injected", responseFault.rule.Kind)
		})
		return
	}
	if p.dispatch(dispatchWriter, r, targetPath, target, callerInfo, endpoints, woken, versionDeploymentID) { //nolint:contextcheck // the inbound request carries the canonical ctx; forwardOnce wraps it with request-local stale-target state rather than taking a separate ctx parameter.
		dependencyWoke = true
	}
}

// applyScenarioChaos runs only after the normal identity, namespace, tenant,
// binding, and target-policy checks. Returning true means it wrote a synthetic
// response or the caller canceled during an injected delay. A selected deferred
// fault is returned separately for application after normal forwarding.
func (p *ServiceProxy) applyScenarioChaos(w http.ResponseWriter, r *http.Request, span oteltrace.Span, runID, callerAppID, targetWorkload string) (bool, *scenarioHTTPResponseFault) {
	lease, err := p.resolveChaos(r.Context(), runID, callerAppID, targetWorkload)
	if err != nil {
		p.log.Warn("gateway: scenario chaos policy unavailable", "run_id", runID, "err", err)
		serviceProxyProblem(w, http.StatusServiceUnavailable, "scenario chaos policy is unavailable")
		return true, nil
	}
	if len(lease.Rules) == 0 || !lease.ExpiresAt.After(p.now()) {
		return false, nil
	}
	traceID := traceIDFromContext(r.Context())
	for _, rule := range lease.Rules {
		if err := chaos.ValidateRule(rule); err != nil {
			p.log.Error("gateway: invalid stored scenario chaos rule", "run_id", runID, "err", err)
			serviceProxyProblem(w, http.StatusServiceUnavailable, "scenario chaos policy is invalid")
			return true, nil
		}
		if rule.IsTCP() || rule.IsDNS() || (r.Method == http.MethodHead && (rule.Kind == chaos.KindHTTPMalformedJSON || rule.Kind == chaos.KindHTTPTruncatedBody || rule.Kind == chaos.KindHTTPResponseLost)) {
			continue
		}
		if !chaos.Select(rule, p.chaosOrdinal.Add(1), traceID) {
			continue
		}
		if rule.Kind == chaos.KindHTTPResponseLost {
			return false, &scenarioHTTPResponseFault{rule: rule, runID: runID, callerAppID: callerAppID, generation: lease.Generation}
		}
		if rule.CorrelationScope != "" && p.observeRequestAttempt != nil {
			p.observeRequestAttempt(runID, callerAppID, lease.Generation, rule, r.Header.Get(chaos.RequestCorrelationHeader))
		}
		p.observeScenarioHTTPFault(span, runID, callerAppID, lease.Generation, rule)
		w.Header().Set("X-Gregale-Chaos-Injected", rule.Kind)
		switch rule.Kind {
		case chaos.KindLatency:
			timer := time.NewTimer(time.Duration(rule.LatencyMS) * time.Millisecond)
			select {
			case <-r.Context().Done():
				timer.Stop()
				return true, nil
			case <-timer.C:
			}
		case chaos.KindHTTPMalformedJSON, chaos.KindHTTPTruncatedBody:
			writeScenarioHTTPBodyFault(w, rule.Kind)
			return true, nil
		case chaos.KindHTTPStatus:
			if rule.RetryAfterSeconds > 0 {
				w.Header().Set("Retry-After", strconv.FormatInt(rule.RetryAfterSeconds, 10))
			}
			http.Error(w, "synthetic Gregale scenario fault", rule.StatusCode)
			return true, nil
		}
	}
	return false, nil
}

// A short Content-Length response makes real HTTP clients detect an incomplete
// entity body. net/http closes HTTP/1 connections whose declared body is short;
// HTTP/2 clients validate the declared length when the stream ends.
func writeScenarioHTTPBodyFault(w http.ResponseWriter, kind string) {
	const prefix = `{"available":`
	const complete = `{"available":true}`
	length := len(prefix)
	if kind == chaos.KindHTTPTruncatedBody {
		length = len(complete)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(length))
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, prefix)
}

// boundHost is a .internal alias or the request's own <service>.svc.gregale
// host; the path form never carries a probe.
func isServiceBindingProbeRequest(r *http.Request, targetPath string, boundHost bool) bool {
	if r == nil || !boundHost || r.Method != http.MethodHead || targetPath != api.ServiceBindingProbePath {
		return false
	}
	values := r.Header.Values(api.ServiceBindingProbeRequestHeader)
	return len(values) == 1 && values[0] == api.ServiceBindingProbeVersion
}

// serviceDeploymentOverrideFromRequest rejects ambiguous headers before the
// store lookup. Deployment IDs are canonical UUIDs; normalizing uppercase
// hex is safe, while a comma-joined or duplicate header is not.
func serviceDeploymentOverrideFromRequest(r *http.Request) (id string, present, valid bool) {
	if r == nil {
		return "", false, true
	}
	values, present := r.Header[http.CanonicalHeaderKey(api.TargetDeploymentHeader)]
	if !present {
		return "", false, true
	}
	if len(values) != 1 {
		return "", true, false
	}
	raw := strings.TrimSpace(values[0])
	if len(raw) != 36 {
		return "", true, false
	}
	parsed, err := uuid.Parse(raw)
	if err != nil {
		return "", true, false
	}
	return parsed.String(), true, true
}

type serviceReleaseContextKey struct{}

func serviceReleaseFromRequest(r *http.Request) (id string, present, valid bool) {
	if r == nil {
		return "", false, true
	}
	values, present := r.Header[http.CanonicalHeaderKey(api.ReleaseHeader)]
	if !present {
		return "", false, true
	}
	if len(values) != 1 || len(values[0]) != 36 {
		return "", true, false
	}
	parsed, err := uuid.Parse(values[0])
	if err != nil {
		return "", true, false
	}
	return parsed.String(), true, true
}

func serviceProxySpanName(service string) string {
	if validServiceDNSLabel(service) {
		return "service." + service
	}
	return "service.proxy"
}

// serviceProxyTraceResponseWriter records the final HTTP status while
// preserving streaming through http.Flusher and response-controller
// unwrapping. Upgrade requests bypass it because they need net.Hijacker.
type serviceProxyTraceResponseWriter struct {
	http.ResponseWriter
	status         int
	policyRevision string
}

func (w *serviceProxyTraceResponseWriter) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	if w.policyRevision != "" {
		stripTrafficControlTrailerDeclarations(w.Header())
		stripTrafficPolicyProof(w.Header())
		w.Header().Set(TrafficPolicyRevisionHeader, w.policyRevision)
	}
	if !isInformationalStatus(status) {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *serviceProxyTraceResponseWriter) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(body)
}

func (w *serviceProxyTraceResponseWriter) Flush() {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *serviceProxyTraceResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// dispatch picks the guest bridge for the resolved target (ADR-197).
//
// An Upgrade request needs the verbatim-bytes path: the ordinary forwarder
// strips Connection/Upgrade as hop-by-hop headers (RFC 7230 §6.1), which
// turns a WebSocket handshake into a confusing upstream error. It also
// cannot be buffered or retried, because the response is a hijacked
// connection rather than a body.
//
// rerouteWoke reports that forwardOnce's re-route had to wake the target
// (ADR-1133), so the call still counts as a cold edge call (ADR-1131).
func (p *ServiceProxy) dispatch(w http.ResponseWriter, r *http.Request, targetPath string, target ServiceTarget, caller ServiceCaller, endpoints []ServiceEndpoint, woken bool, deploymentID string) (rerouteWoke bool) {
	if isUpgradeRequest(r) {
		if !target.WebSocketEnabled {
			p.metrics.IncServiceCall(ServiceCallUpgradeRejected)
			serviceProxyProblem(w, http.StatusNotImplemented, "target service does not accept upgrade requests")
			return
		}
		if p.rawForward == nil {
			p.metrics.IncServiceCall(ServiceCallUpgradeRejected)
			serviceProxyProblem(w, http.StatusNotImplemented, "raw-bytes bridge is not enabled on this node")
			return
		}
		p.countForward(woken)
		p.observeWakeAheadCall(caller, target, woken)
		p.forwardUpgrade(w, r, targetPath, target, caller, endpoints, woken)
		return
	}
	if !bufferReplayableServiceBody(w, r) {
		return
	}
	p.countForward(woken)
	p.observeWakeAheadCall(caller, target, woken)
	return p.forwardOnce(w, r, targetPath, target, caller, endpoints, woken, deploymentID)
}

// observeWakeAheadCall feeds the ADR-977 learner. Preview callers are left
// out: their calls must not teach production wake-ahead.
func (p *ServiceProxy) observeWakeAheadCall(caller ServiceCaller, target ServiceTarget, woken bool) {
	if p.observeCall != nil && caller.PreviewOfSlug == "" && caller.AppID != "" {
		p.observeCall(caller.AppID, target.AppID, woken)
	}
}

// countForward records a call that reached the guest bridge. The warm/cold
// split is the internal cold-start rate, which is the signal ADR-196 defers
// the depends_on wake-ahead decision on.
func (p *ServiceProxy) countForward(woken bool) {
	if woken {
		p.metrics.IncServiceCall(ServiceCallWoken)
		return
	}
	p.metrics.IncServiceCall(ServiceCallForwarded)
}

// parseServiceProxyRequest accepts the original explicit path form and the
// guest-facing DNS/Host forms. They let a workload use a normal URL without
// exposing node addresses or requiring a platform-owned caller header.
func parseServiceProxyRequest(r *http.Request) (service, targetPath string, alias, ok bool) {
	aliasService, aliasHost := parseServiceAliasHost(r.Host)
	if service, targetPath, ok = parseServiceProxyPath(r.URL.Path); ok {
		if aliasHost && aliasService != service {
			return "", "", false, false
		}
		return service, targetPath, aliasHost, true
	}
	if aliasHost {
		service = aliasService
	} else {
		service, ok = parseServiceProxyHost(r.Host)
		if !ok {
			return "", "", false, false
		}
	}
	targetPath = r.URL.Path
	if targetPath == "" {
		targetPath = "/"
	}
	return service, targetPath, aliasHost, true
}

func parseServiceProxyHost(host string) (string, bool) {
	return parseServiceHostWithDomain(host, ServiceDiscoveryDomain)
}

func parseServiceAliasHost(host string) (string, bool) {
	return parseServiceHostWithDomain(host, ServiceAliasDomain)
}

func parseServiceHostWithDomain(host, domain string) (string, bool) {
	host = strings.TrimSpace(host)
	if parsed, _, err := net.SplitHostPort(host); err == nil {
		host = parsed
	} else if strings.HasPrefix(host, "[") || strings.Count(host, ":") > 1 {
		return "", false
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	suffix := "." + domain
	if !strings.HasSuffix(host, suffix) {
		return "", false
	}
	service := strings.TrimSuffix(host, suffix)
	if !validServiceDNSLabel(service) {
		return "", false
	}
	return service, true
}

func validServiceDNSLabel(service string) bool {
	if service == "" || len(service) > 63 || strings.HasPrefix(service, "-") || strings.HasSuffix(service, "-") {
		return false
	}
	for _, r := range service {
		if r < 'a' || r > 'z' {
			if r < '0' || r > '9' {
				if r != '-' {
					return false
				}
			}
		}
	}
	return true
}

func (p *ServiceProxy) resolveTarget(ctx context.Context, callerAppID, service string) (ServiceTarget, error) {
	if pinned, ok := ctx.Value(pinnedServicePolicyKey{}).(pinnedServicePolicy); ok && pinned.caller == callerAppID && pinned.service == service {
		if !pinned.snapshot.Found {
			return ServiceTarget{}, ErrServiceProxyNotFound
		}
		return pinned.snapshot.Target, nil
	}
	if p.policy != nil {
		return ServiceTarget{}, ErrServiceProxyUnavailable
	}
	if p.resolve == nil {
		return ServiceTarget{}, fmt.Errorf("service name resolver is not wired")
	}
	target, ok, err := p.resolve(ctx, callerAppID, service)
	if err != nil {
		return ServiceTarget{}, fmt.Errorf("service name lookup: %w", err)
	}
	if !ok || target.AppID == "" {
		return ServiceTarget{}, fmt.Errorf("%w: %s", ErrServiceProxyNotFound, service)
	}
	return target, nil
}

// serviceGuestProtocol maps the target's app_protocol onto the value vmmd
// reads to choose the guest bridge. It mirrors decideProtocol on the public
// path: http1 and http2/grpc select the H1 and H2C bridges respectively, and
// any value outside the column's closed set degrades to http1 rather than
// failing the call.
func serviceGuestProtocol(target ServiceTarget) string {
	switch target.AppProtocol {
	case api.AppProtocolHTTP2:
		return api.AppProtocolHTTP2
	case api.AppProtocolGRPC:
		return api.AppProtocolGRPC
	default:
		return api.AppProtocolHTTP1
	}
}

func (p *ServiceProxy) endpoints(ctx context.Context, appID string) ([]ServiceEndpoint, error) {
	now := p.now()
	p.pruneIdle(now)
	p.mu.Lock()
	if cached, ok := p.snapshots[appID]; ok && now.Before(cached.fetchedAt.Add(p.endpointTTL)) {
		out := append([]ServiceEndpoint(nil), cached.endpoints...)
		p.mu.Unlock()
		if p.cachedEndpointsRoutable(appID, out) {
			return out, nil
		}
	} else {
		p.mu.Unlock()
	}
	snapshot, err := p.provider.ServiceEndpoints(ctx, appID)
	if err != nil {
		return nil, err
	}
	endpoints := validServiceEndpoints(snapshot.Endpoints)
	p.mu.Lock()
	p.snapshots[appID] = serviceProxySnapshot{fetchedAt: now, endpoints: append([]ServiceEndpoint(nil), endpoints...)}
	p.mu.Unlock()
	return endpoints, nil
}

func (p *ServiceProxy) cachedEndpointsRoutable(appID string, endpoints []ServiceEndpoint) bool {
	validator, ok := p.provider.(ServiceEndpointRoutability)
	if !ok {
		return true
	}
	if len(endpoints) == 0 {
		return false // Observe readiness recovery without waiting for the lease.
	}
	for _, endpoint := range endpoints {
		if !validator.ServiceEndpointRoutable(appID, endpoint) {
			return false
		}
	}
	return true
}

// pruneIdle bounds per-app leases, round-robin cursors, and per-instance
// breaker entries even when no explicit instance-destroy notification reaches
// this gateway. A sweep runs at most once a minute on the request path.
func (p *ServiceProxy) pruneIdle(now time.Time) {
	p.mu.Lock()
	if !p.lastSweep.IsZero() && now.Sub(p.lastSweep) < serviceProxySweepInterval {
		p.mu.Unlock()
		return
	}
	p.lastSweep = now
	for appID, snapshot := range p.snapshots {
		if now.Sub(snapshot.fetchedAt) >= serviceProxyIdleRetention {
			delete(p.snapshots, appID)
		}
	}
	for appID, used := range p.nextSeen {
		if now.Sub(used) >= serviceProxyIdleRetention {
			delete(p.nextSeen, appID)
			delete(p.next, appID)
		}
	}
	p.mu.Unlock()
	for _, key := range p.breaker.PruneIdle(serviceProxyIdleRetention) {
		appID, _, ok := strings.Cut(key, "\x00")
		if ok {
			if count := p.breaker.OpenCount(appID + "\x00"); count > 0 {
				p.metrics.SetCircuitOpenTargets(appID, float64(count))
			} else {
				p.metrics.DeleteCircuitOpenTargets(appID)
			}
		}
	}
}

// routableEndpoints resolves the endpoints the request can be forwarded to,
// waking a parked target on the way (ADR-196). It writes the error response
// itself and reports served=false when nothing is routable, so ServeHTTP
// stays within the handler-length convention.
func (p *ServiceProxy) routableEndpoints(w http.ResponseWriter, r *http.Request, appID, deploymentID string) (_ []ServiceEndpoint, woken, served bool) {
	markTrafficPhase(r.Context(), trafficCapacity)
	if handleForwardRequestCancellation(w, r, true) {
		return nil, false, false
	}
	endpoints, err := p.endpoints(r.Context(), appID)
	if err != nil {
		if handleForwardRequestCancellation(w, r, true) {
			return nil, false, false
		}
		p.metrics.IncServiceCall(ServiceCallRegistryUnavailable)
		serviceProxyProblem(w, http.StatusServiceUnavailable, "service endpoint registry is unavailable")
		return nil, false, false
	}
	endpoints = serviceEndpointsForDeployment(endpoints, deploymentID)
	if len(endpoints) > 0 {
		return endpoints, false, true
	}
	endpoints, err = p.wakeAndRefresh(r.Context(), appID, deploymentID)
	if err != nil {
		if handleForwardRequestCancellation(w, r, true) {
			return nil, false, false
		}
		p.writeWakeFailure(w, appID, err)
		return nil, false, false
	}
	if len(endpoints) == 0 {
		p.metrics.IncServiceCall(ServiceCallNoReplica)
		serviceProxyProblem(w, http.StatusServiceUnavailable, "service has no healthy replicas")
		return nil, false, false
	}
	return endpoints, true, true
}

// writeWakeFailure maps a wake error onto the caller-facing response.
func (p *ServiceProxy) writeWakeFailure(w http.ResponseWriter, appID string, err error) {
	if errors.Is(err, ErrQueueFull) || errors.Is(err, ErrWakeAdmissionQueueFull) || errors.Is(err, ErrWakeQueueWaitTimeout) {
		p.metrics.IncServiceCall(ServiceCallWakeQueueFull)
		writeWakeError(w, err)
		return
	}
	if errors.Is(err, ErrAppNotPlaced) {
		writeWakeError(w, err)
		return
	}
	p.metrics.IncServiceCall(ServiceCallWakeFailed)
	var problem *api.Problem
	if errors.As(err, &problem) {
		writeWakeError(w, err)
		return
	}
	p.log.Warn("gateway: service proxy wake failed", "app", appID, "err", err)
	serviceProxyProblem(w, http.StatusServiceUnavailable, "service could not be woken")
}

// wakeAndRefresh holds the caller while a parked target service is restored
// (ADR-196), then re-reads the endpoint registry.
//
// The cached registry snapshot is invalidated before the re-read. The
// ordinary 5 s endpoint lease exists to keep the hot path off Postgres, but
// the wake has just changed the exact state that lease caches: serving the
// stale empty snapshot back would make every cold internal call a guaranteed
// 503 no matter how fast the restore was.
//
// A nil waker returns no endpoints and no error, so the caller falls through
// to the pre-ADR-196 "no healthy replicas" response.
func (p *ServiceProxy) wakeAndRefresh(ctx context.Context, appID, deploymentID string) ([]ServiceEndpoint, error) {
	defer measureTrafficPhase(ctx, trafficWake)()
	if deploymentID != "" && p.wakeDeployment != nil {
		start := p.now()
		if err := p.wakeDeployment(ctx, appID, deploymentID); err != nil {
			return nil, err
		}
		p.metrics.ObserveServiceWakeLatency(p.now().Sub(start))
		p.invalidateEndpoints(appID)
		endpoints, err := p.endpoints(ctx, appID)
		return serviceEndpointsForDeployment(endpoints, deploymentID), err
	}
	if p.wake == nil {
		return nil, nil
	}
	start := p.now()
	if err := p.wake(ctx, appID); err != nil {
		return nil, err
	}
	p.metrics.ObserveServiceWakeLatency(p.now().Sub(start))
	p.invalidateEndpoints(appID)
	endpoints, err := p.endpoints(ctx, appID)
	return serviceEndpointsForDeployment(endpoints, deploymentID), err
}

// ErrNoServiceTarget reports that an app has no routable instance even after
// a wake.
var ErrNoServiceTarget = errors.New("gateway: no routable instance after wake")

// WakeTarget returns one routable instance of appID, waking the app when none
// is running, addressed at the given guest port. The ADR-741 debugger tunnel
// uses it to reach a developer app's inspector port through the same
// endpoint registry and wake path as internal service calls.
func (p *ServiceProxy) WakeTarget(ctx context.Context, appID string, port int) (Target, error) {
	endpoints, err := p.endpoints(ctx, appID)
	if err != nil {
		return Target{}, err
	}
	if endpoints = serviceEndpointsForDeployment(endpoints, ""); len(endpoints) == 0 {
		if endpoints, err = p.wakeAndRefresh(ctx, appID, ""); err != nil {
			return Target{}, err
		}
	}
	if len(endpoints) == 0 {
		return Target{}, ErrNoServiceTarget
	}
	// A Node inspector client opens one connection to list targets and
	// another to attach by target ID, each through its own tunnel. Pick the
	// same instance every time (lowest instance ID) rather than whichever the
	// registry lists first, so both land on the process that issued the ID.
	endpoint := endpoints[0]
	for _, candidate := range endpoints[1:] {
		if candidate.InstanceID < endpoint.InstanceID {
			endpoint = candidate
		}
	}
	return Target{AppID: appID, NodeID: endpoint.NodeID, InstanceID: endpoint.InstanceID, DeploymentID: endpoint.DeploymentID, Port: port}, nil
}

func serviceEndpointsForDeployment(endpoints []ServiceEndpoint, deploymentID string) []ServiceEndpoint {
	if deploymentID == "" {
		filtered := make([]ServiceEndpoint, 0, len(endpoints))
		for _, endpoint := range endpoints {
			if !endpoint.trafficKnown || endpoint.trafficPercent > 0 {
				filtered = append(filtered, endpoint)
			}
		}
		return filtered
	}
	filtered := make([]ServiceEndpoint, 0, len(endpoints))
	for _, endpoint := range endpoints {
		if endpoint.DeploymentID == deploymentID {
			filtered = append(filtered, endpoint)
		}
	}
	return filtered
}

// invalidateEndpoints drops the cached registry lease for appID so the next
// read goes back to the authoritative provider.
func (p *ServiceProxy) invalidateEndpoints(appID string) {
	p.mu.Lock()
	delete(p.snapshots, appID)
	p.mu.Unlock()
}

// retryAfterSeconds renders a wake budget as an integer-second Retry-After
// value, floored at 1 so a sub-second budget never emits "0" (which clients
// read as "retry immediately" and turn into a hot loop).
func retryAfterSeconds(d time.Duration) string {
	seconds := int(d / time.Second)
	if d%time.Second != 0 {
		seconds++
	}
	if seconds < 1 {
		seconds = 1
	}
	return strconv.Itoa(seconds)
}

func validServiceEndpoints(in []ServiceEndpoint) []ServiceEndpoint {
	out := make([]ServiceEndpoint, 0, len(in))
	for _, endpoint := range in {
		if endpoint.InstanceID == "" || endpoint.NodeID == "" || endpoint.Port < 1 || endpoint.Port > 65535 {
			continue
		}
		out = append(out, endpoint)
	}
	return out
}

// prepareGuestRequest prepares an owned request clone for the guest hop: the caller
// header is stripped, inbound identity claims are cleared before the target
// identity this hop actually knows is applied, and the target's wire protocol
// is stamped so vmmd selects the H1 or H2C guest bridge (ADR-197).
//
// The request id is preserved so an internal hop stays correlated end to end.
// The returned context retains the inherited lifetime and any minted assertion.
func (p *ServiceProxy) prepareGuestRequest(ctx context.Context, request *http.Request, targetPath string, target ServiceTarget, caller ServiceCaller) context.Context {
	request.URL.Path = targetPath
	request.URL.RawPath = ""
	request.RequestURI = ""
	request.Header = request.Header.Clone()
	flagValues := request.Header.Values(api.FlagContextHeader)
	request.Header.Del(api.FlagContextHeader)
	request.Header.Del("X-Faas-Stream")
	request.Header.Del(trafficdeadline.Header)
	request.Header.Del(ServiceProxyCallerAppHeader)
	// An override applies only to this resolved binding. Forwarding it would
	// unintentionally pin a later service hop to this app's deployment ID.
	request.Header.Del(api.TargetDeploymentHeader)
	// A revision pin is scoped to the caller app. Only the verified project
	// release can cross a managed service hop.
	request.Header.Del(api.RevisionHeader)
	request.Header.Del(api.ReleaseHeader)
	if releaseID, ok := ctx.Value(serviceReleaseContextKey{}).(string); ok && releaseID != "" {
		request.Header.Set(api.ReleaseHeader, releaseID)
	}
	// Both caller-environment headers are platform-owned. Strip whatever the
	// guest sent before deciding: otherwise any workload could label its own
	// traffic, and a target that trusts the marker would be trusting the
	// caller's word for it.
	request.Header.Del(ServiceCallerEnvHeader)
	request.Header.Del(ServiceCallerPreviewOfHeader)
	request.Header.Del(ServiceCallerAssertionHeader)
	requestID := request.Header.Get(api.RequestIDHeader)
	api.PlatformIdentity{RequestID: requestID, AppID: target.AppID}.ApplyGuestHeaders(request.Header)
	if len(flagValues) == 1 {
		if inherited, err := flags.DecodePropagationHeader(flagValues[0]); err == nil {
			ctx = context.WithValue(ctx, serviceFlagPropagationContextKey{}, inherited)
			addServiceFlagPropagationEvents(ctx, inherited)
		}
	}
	request.Header.Set("X-Faas-Protocol", serviceGuestProtocol(target))
	// Preview identity is always propagated, including an isolated
	// preview-to-preview hop. The resolver tells us whether the chosen target
	// came from the same PR scope so the fleet counters do not misclassify that
	// isolated traffic as a production dependency.
	callerEnv := ""
	if caller.PreviewOfSlug != "" {
		callerEnv = servicecallerEnvPreview
		request.Header.Set(ServiceCallerEnvHeader, callerEnv)
		request.Header.Set(ServiceCallerPreviewOfHeader, caller.PreviewOfSlug)
		ctx = context.WithValue(ctx, trustedServiceCallerEnvContextKey{}, true)
		if target.PreviewScoped {
			p.metrics.IncServicePreviewToPreview()
		} else {
			p.metrics.IncServicePreviewToProduction()
		}
	}
	ctx = attachSandboxCaller(ctx, request.Header, caller)
	if p.attachCallerAssertion(request, target, caller, callerEnv) {
		ctx = context.WithValue(ctx, trustedServiceCallerAssertionContextKey{}, true)
	}
	return wire.WithPrivateForward(ctx)
}

// attachCallerAssertion adds the ADR-206 statement of who called. A mint
// failure is logged and dropped rather than failing the call: nothing verifies
// the assertion yet, so refusing traffic over a signing problem would trade a
// working mesh for a feature with no consumer.
func (p *ServiceProxy) attachCallerAssertion(request *http.Request, target ServiceTarget, caller ServiceCaller, callerEnv string) bool {
	if p.mintAssertion == nil || caller.AppID == "" {
		return false
	}
	token, err := p.mintAssertion(ServiceCallerMintInput{
		CallerAppID:      caller.AppID,
		TargetAppID:      target.AppID,
		AccountID:        caller.AccountID,
		CallerInstanceID: caller.InstanceID,
		CallerEnv:        callerEnv,
	})
	if err != nil {
		p.log.Warn("gateway: service caller assertion mint failed; forwarding unsigned",
			"caller", caller.AppID, "target", target.AppID, "err", err)
		return false
	}
	if token == "" {
		p.log.Warn("gateway: service caller assertion mint returned an empty token; forwarding unsigned",
			"caller", caller.AppID, "target", target.AppID)
		return false
	}
	request.Header.Set(ServiceCallerAssertionHeader, token)
	return true
}

// forwardUpgrade carries an Upgrade request to the guest over the raw-bytes
// bridge. There is no retry and no response buffering: the response is a
// hijacked connection, so the first endpoint chosen is the only one, and a
// stale-target signal cannot be acted on after bytes have flowed.
func (p *ServiceProxy) forwardUpgrade(w http.ResponseWriter, r *http.Request, targetPath string, target ServiceTarget, caller ServiceCaller, endpoints []ServiceEndpoint, woken bool) {
	endpoint, ok, eligible, reservedProbe := p.pickForAttempt(target.AppID, endpoints)
	p.recordEndpointPick(r.Context(), ok, eligible, len(endpoints))
	if !ok {
		serviceProxyProblem(w, http.StatusServiceUnavailable, "service has no healthy replicas")
		return
	}
	ctx := r.Context()
	request := r.Clone(ctx)
	ctx = p.prepareGuestRequest(ctx, request, targetPath, target, caller)
	request = request.WithContext(ctx)
	request = requestForServiceEndpoint(ctx, request, target, endpoint, caller)
	key := serviceProxyEndpointKey(target.AppID, endpoint.InstanceID)
	if enrollTrafficScopes(w, request, p.trafficRevocations, trafficrevocation.Scope{Kind: "deployment", ID: endpoint.DeploymentID}) {
		if reservedProbe {
			p.breaker.Release(key)
		}
		return
	}
	// Mirrors the public edge (ADR-080): the wake-timeline vocabulary marks a
	// raw-bytes session so observability does not have to re-derive it from
	// the Connection/Upgrade pair.
	request.Header.Set("X-Faas-Upgrade", "true")
	signal := &staleTargetSignal{}
	signal.onStale = func() { p.retireEndpoint(target.AppID, endpoint.InstanceID, signal.frozen.Load()) }
	request = request.WithContext(withStaleTargetSignal(request.Context(), signal)) //nolint:contextcheck // request-local stale-target state inherits the prepared inbound context.
	request, observe := p.withServiceRequestObservation(request, target, caller, endpoint, woken)
	probeWriter := &serviceProxyUpgradeProbeWriter{
		ResponseWriter: w,
		onHandshake:    func() { p.healthy(target.AppID, endpoint.InstanceID) },
	}
	observedHandshake := false
	request = request.WithContext(withRawUpgradeObservation(request.Context(), func(handshake *http.Request) { //nolint:contextcheck // The recorder inherits the forwarded request context and its first-byte marker.
		probeWriter.recordResponse(http.StatusSwitchingProtocols)
		if observe != nil {
			observe(handshake, http.StatusSwitchingProtocols, time.Time{})
			observedHandshake = true
		}
	}))
	completed := false
	defer func() {
		if observe != nil && probeWriter.abortStatus != 0 {
			observe(request, probeWriter.abortStatus, time.Time{})
		}
		// An interrupted fallback or handoff releases its reserved probe.
		if reservedProbe && !signal.stale.Load() && !completed && !probeWriter.handshake {
			p.breaker.Release(key)
		}
	}()
	recordTrafficAttempt(ctx)
	forwardTarget := serviceEndpointTarget(target.AppID, endpoint)
	oteltrace.SpanFromContext(ctx).SetAttributes(completionTargetAttributes(forwardTarget)...)
	p.rawForward(forwardTarget).ServeHTTP(probeWriter, request)
	if probeWriter.status == 0 || probeWriter.abortStatus != 0 {
		return
	}
	completed = true
	if observe != nil && !observedHandshake {
		observe(request, probeWriter.status, time.Time{})
	}
	if !signal.stale.Load() && !probeWriter.handshake {
		// A complete HTTP fallback also settles a half-open probe.
		p.healthy(target.AppID, endpoint.InstanceID)
	}
}

// serviceProxyUpgradeProbeWriter settles a half-open breaker as soon as a
// successful handshake is observed. The raw session may then live for hours;
// waiting for ServeHTTP to return would reject every other call meanwhile.
type serviceProxyUpgradeProbeWriter struct {
	http.ResponseWriter
	onHandshake         func()
	status              int
	abortStatus         int
	handshake           bool
	rawHandshakePending bool
}

func (w *serviceProxyUpgradeProbeWriter) WriteHeader(status int) {
	if status != http.StatusSwitchingProtocols || !w.rawHandshakePending {
		w.recordResponse(status)
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *serviceProxyUpgradeProbeWriter) recordResponse(status int) {
	if w.status != 0 || isInformationalStatus(status) {
		return
	}
	w.status = status
	if status == http.StatusSwitchingProtocols {
		w.handshake = true
		w.onHandshake()
	}
}

func (w *serviceProxyUpgradeProbeWriter) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(body)
}

func (w *serviceProxyUpgradeProbeWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *serviceProxyUpgradeProbeWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (p *ServiceProxy) forwardOnce(w http.ResponseWriter, r *http.Request, targetPath string, target ServiceTarget, caller ServiceCaller, endpoints []ServiceEndpoint, woken bool, deploymentID string) (rerouteWoke bool) {
	appID := target.AppID
	ctx := r.Context()
	request := r.Clone(ctx)
	ctx = p.prepareGuestRequest(ctx, request, targetPath, target, caller)
	request = request.WithContext(ctx)
	if serviceGuestProtocol(target) != "grpc" && stampManagedDeadline(w, request, p.trafficDeadlines, target.AppID, caller.AccountID) {
		return
	}
	policy := p.retryPolicy
	if override := caller.Reliability; override != nil {
		if override.MaxAttempts > 0 {
			policy.MaxAttempts = override.MaxAttempts
			policy.Enabled = override.MaxAttempts >= 2
		}
		if override.MinRemainingMS > 0 {
			policy.MinRemaining = time.Duration(override.MinRemainingMS) * time.Millisecond
		}
		if override.RetryBudgetPercent > 0 {
			policy.BudgetPercent = override.RetryBudgetPercent
		}
		if override.AllowNonIdempotent {
			policy.AllowNonIdempotent = true
		}
	}
	retryable, skipReason := policy.retryable(request)
	maxAttempts := 1
	if policy.Enabled && retryable {
		maxAttempts = policy.MaxAttempts
	}
	if policy.Enabled && !retryable {
		recordTrafficRetryStop(ctx, skipReason)
		p.metrics.IncRetryExhausted(skipReason)
	}
	hasBody := request.Body != nil && request.Body != http.NoBody
	if maxAttempts > 1 && hasBody && request.GetBody == nil {
		maxAttempts = 1
		recordTrafficRetryStop(ctx, RetrySkipBodyNotReplay)
		p.metrics.IncRetryExhausted(RetrySkipBodyNotReplay)
	}
	if maxAttempts > 1 {
		if !p.retryBudget.ObserveOriginal(ctx, appID) {
			maxAttempts = 1
			recordTrafficRetryStop(ctx, RetrySkipAggregate)
			p.metrics.IncRetryExhausted(RetrySkipAggregate)
		}
	}
	// ADR-1133: a request the bridge proved never reached a guest earns one
	// extra attempt on top of the policy's, for any method and outside the
	// aggregate retry budget, provided its body can be replayed.
	bodyReplayable := !hasBody || request.GetBody != nil
	undeliveredGranted := false
	limit := maxAttempts
	rerouted := false
	frozenRetried := false
	var previous *serviceProxyResponseWriter
	retryMinRemaining := policy.MinRemaining
	for attempt := 0; attempt < limit; attempt++ {
		endpoint, ok, eligible, _ := p.pickForAttempt(appID, endpoints)
		candidates := len(endpoints)
		if !ok && !rerouted {
			// Every endpoint in the lease is benched. When an instance
			// stopped (park, restart, rollout drain) inside the lease, the
			// registry no longer lists it; re-route once instead of
			// answering "no healthy replicas" for an app that is parked.
			rerouted = true
			fresh, freshWoken, served := p.rerouteAfterStale(w, ctx, appID, deploymentID)
			if !served {
				// The refusal that ended the call is the empty pick.
				p.recordEndpointPick(ctx, ok, eligible, candidates)
				return
			}
			endpoints, woken = fresh, woken || freshWoken
			rerouteWoke = freshWoken
			endpoint, ok, eligible, _ = p.pickForAttempt(appID, endpoints)
			// The registry omits withdrawn replicas, so an empty refresh of a
			// non-empty lease is still a capacity refusal, not an unknown one.
			candidates = max(candidates, len(endpoints))
		}
		p.recordEndpointPick(ctx, ok, eligible, candidates)
		if !ok {
			if attempt > 0 {
				recordTrafficRetryStop(ctx, RetrySkipNoTarget)
				p.metrics.IncRetryExhausted(RetrySkipNoTarget)
			}
			serviceProxyProblem(w, http.StatusServiceUnavailable, "service has no healthy replicas")
			return
		}
		forwardReq := request
		if attempt > 0 {
			if !retryTimeAvailable(request, retryMinRemaining, p.now()) {
				recordTrafficRetryStop(ctx, RetrySkipBudget)
				p.metrics.IncRetryExhausted(RetrySkipBudget)
				previous.commit()
				previous.commitTrailers()
				return
			}
			var err error
			forwardReq, err = replayRequest(request)
			if err != nil {
				recordTrafficRetryStop(ctx, RetrySkipBodyNotReplay)
				p.metrics.IncRetryExhausted(RetrySkipBodyNotReplay)
				previous.commit()
				previous.commitTrailers()
				return
			}
		}
		retryMinRemaining = policy.MinRemaining
		forwardReq = requestForServiceEndpoint(ctx, forwardReq, target, endpoint, caller)
		if enrollTrafficScopes(w, forwardReq, p.trafficRevocations, trafficrevocation.Scope{Kind: "deployment", ID: endpoint.DeploymentID}) {
			return
		}
		signal := &staleTargetSignal{}
		signal.onStale = func() { p.retireEndpoint(appID, endpoint.InstanceID, signal.frozen.Load()) }
		buffer := newServiceProxyResponseWriter(w)
		// Retain this response until the next request is ready to forward;
		// rewinding its body or refreshing its route can still fail.
		previous = buffer
		// withStaleTargetSignal intentionally inherits the inbound request
		// context so the bridge can report a stale target to this retry loop.
		forwardReq = forwardReq.WithContext(withStaleTargetSignal(forwardReq.Context(), signal)) //nolint:contextcheck // request context is deliberately wrapped with request-local stale-target state.
		var observe func(*http.Request, int, time.Time)
		forwardReq, observe = p.withServiceRequestObservation(forwardReq, target, caller, endpoint, woken)
		recordTrafficAttempt(ctx)
		forwardTarget := serviceEndpointTarget(appID, endpoint)
		oteltrace.SpanFromContext(ctx).SetAttributes(completionTargetAttributes(forwardTarget)...)
		buffer.serveObserved(p.forward(forwardTarget), forwardReq, observe, p.now) //nolint:contextcheck // The response hook runs synchronously with the same forwarded request.
		if attempt > 0 && forwardReq.Body != nil {
			_ = forwardReq.Body.Close()
		}
		if maxAttempts > 1 {
			p.metrics.IncRetryAttempt(attemptOutcome(attempt, signal.stale.Load()))
		}
		if !signal.stale.Load() {
			// Report the healthy transport. Without this the breaker only
			// ever observes failures, the rolling ratio is a constant 1.0,
			// and one blip opens the circuit no matter how much good traffic
			// surrounds it. It also closes a half-open probe.
			p.healthy(appID, endpoint.InstanceID)
		}
		if !signal.stale.Load() {
			buffer.commit()
			buffer.commitTrailers()
			return
		}
		if buffer.committed || buffer.interimSent {
			recordTrafficRetryStop(ctx, RetrySkipCommitted)
			p.metrics.IncRetryExhausted(RetrySkipCommitted)
			buffer.commit()
			buffer.commitTrailers()
			return
		}
		if signal.frozen.Load() && !frozenRetried {
			// The guest never saw a request vmmd refused as frozen, so one
			// retry on a thawed replica sits outside the retry policy.
			// It must still respect cancellation and the request deadline.
			if !retryTimeAvailable(request, 0, p.now()) {
				recordTrafficRetryStop(ctx, RetrySkipBudget)
				p.metrics.IncRetryExhausted(RetrySkipBudget)
				buffer.commit()
				buffer.commitTrailers()
				return
			}
			frozenRetried = true
			if next, ok := p.frozenRetryEndpoints(request, appID, deploymentID, endpoint.InstanceID, endpoints); ok {
				endpoints = next
				limit++
				retryMinRemaining = 0
				continue
			}
		}
		// A frozen refusal is also undelivered; main's frozen retry above
		// already handled it, so it earns no second re-route.
		undelivered := signal.undelivered.Load() && !signal.frozen.Load() && !undeliveredGranted && bodyReplayable
		if !undelivered && attempt+1 >= limit {
			recordTrafficRetryStop(ctx, RetrySkipAttempts)
			p.metrics.IncRetryExhausted(RetrySkipAttempts)
			buffer.commit()
			buffer.commitTrailers()
			return
		}
		if !retryTimeAvailable(request, policy.MinRemaining, p.now()) {
			recordTrafficRetryStop(ctx, RetrySkipBudget)
			p.metrics.IncRetryExhausted(RetrySkipBudget)
			buffer.commit()
			buffer.commitTrailers()
			return
		}
		if undelivered {
			// No guest saw the request, so replaying it cannot duplicate a
			// side effect and adds no load to a struggling target: it is a
			// re-route, not a retry. Skip the aggregate budget and backoff.
			undeliveredGranted = true
			limit++
			continue
		}
		if !p.retryBudget.AllowRetry(ctx, appID, policy.BudgetPercent, policy.BudgetMinRetries) {
			recordTrafficRetryStop(ctx, RetrySkipAggregate)
			p.metrics.IncRetryExhausted(RetrySkipAggregate)
			buffer.commit()
			buffer.commitTrailers()
			return
		}
		if policy.Backoff > 0 {
			stopBackoff := measureTrafficPhase(ctx, trafficBackoff)
			timer := time.NewTimer(policy.Backoff)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				stopBackoff()
				if handleForwardRequestCancellation(w, request, !buffer.committed) {
					return
				}
				buffer.commit()
				buffer.commitTrailers()
				return
			}
			timer.Stop()
			stopBackoff()
		}
	}
	return rerouteWoke
}

// applyServiceEndpointIdentity replaces guest-controlled identity claims with
// the authoritative target replica and the account already checked by the
// service authorizer. The same helper is used by HTTP and Upgrade paths so a
// raw-bytes bridge cannot silently lose deployment provenance.
func applyServiceEndpointIdentity(request *http.Request, target ServiceTarget, endpoint ServiceEndpoint, caller ServiceCaller) {
	if request == nil {
		return
	}
	identity := api.PlatformIdentity{
		RequestID:           request.Header.Get(api.RequestIDHeader),
		AppID:               target.AppID,
		DeploymentID:        endpoint.DeploymentID,
		TenantID:            caller.AccountID,
		InstanceID:          endpoint.InstanceID,
		NodeID:              endpoint.NodeID,
		Region:              endpoint.Region,
		CommitSHA:           endpoint.CommitSHA,
		DeploymentTag:       endpoint.DeploymentTag,
		DeploymentCreatedAt: endpoint.DeploymentCreatedAt,
		ImageDigest:         endpoint.ImageDigest,
	}
	if inherited, ok := request.Context().Value(serviceFlagPropagationContextKey{}).(flags.PropagationContext); ok {
		identity.PlatformTenantID = inherited.CustomerID
	}
	if caller.SandboxID != "" || caller.AgentRunID != "" {
		// A session's tenant is its row's, whatever its request inherited
		// (ADR-20261225075804 §2).
		identity.PlatformTenantID = caller.SandboxTenantID
	}
	identity.ApplyGuestHeaders(request.Header)
	if inherited, ok := request.Context().Value(serviceFlagPropagationContextKey{}).(flags.PropagationContext); ok {
		if encoded, err := flags.EncodePropagationHeader(inherited); err == nil {
			request.Header.Set(api.FlagContextHeader, encoded)
		}
	}
}

type serviceFlagPropagationContextKey struct{}

func addServiceFlagPropagationEvents(ctx context.Context, inherited flags.PropagationContext) {
	span := oteltrace.SpanFromContext(ctx)
	if !span.IsRecording() {
		return
	}
	for _, propagated := range inherited.Decisions {
		decision := propagated.Decision
		attrs := []attribute.KeyValue{
			attribute.String("gregale.flag.key", decision.Flag),
			attribute.String("gregale.flag.value", serviceFlagDecisionValue(decision.Value)),
			attribute.Int64("gregale.flag.config_version", decision.ConfigVersion),
			attribute.String("gregale.flag.reason", decision.Reason),
			attribute.String("gregale.flag.source", decision.Source),
			attribute.Bool("gregale.flag.used", true),
			attribute.String("gregale.flag.origin_app_id", propagated.Origin.AppID),
			attribute.String("gregale.flag.origin_environment_id", propagated.Origin.EnvironmentID),
		}
		if decision.Type != "" {
			attrs = append(attrs, attribute.String("gregale.flag.type", decision.Type))
		}
		if decision.RuleID != "" {
			attrs = append(attrs, attribute.String("gregale.flag.rule_id", decision.RuleID))
		}
		span.AddEvent("gregale.flag.propagated", oteltrace.WithAttributes(attrs...))
	}
}

func addServiceFlagEvidenceEvents(span oteltrace.Span, raw string) {
	if raw == "" || !span.IsRecording() {
		return
	}
	var decisions []flags.Evidence
	if err := json.Unmarshal([]byte(raw), &decisions); err != nil {
		return
	}
	for _, evidence := range decisions {
		decision := evidence.Decision
		attrs := []attribute.KeyValue{
			attribute.String("gregale.flag.key", decision.Flag),
			attribute.String("gregale.flag.value", serviceFlagDecisionValue(decision.Value)),
			attribute.Int64("gregale.flag.config_version", decision.ConfigVersion),
			attribute.String("gregale.flag.reason", decision.Reason),
			attribute.String("gregale.flag.source", decision.Source),
			attribute.Bool("gregale.flag.used", evidence.Used),
		}
		if decision.Type != "" {
			attrs = append(attrs, attribute.String("gregale.flag.type", decision.Type))
		}
		if decision.RuleID != "" {
			attrs = append(attrs, attribute.String("gregale.flag.rule_id", decision.RuleID))
		}
		if decision.InheritedFrom != nil {
			attrs = append(attrs,
				attribute.String("gregale.flag.origin_app_id", decision.InheritedFrom.AppID),
				attribute.String("gregale.flag.origin_environment_id", decision.InheritedFrom.EnvironmentID),
			)
		}
		span.AddEvent("gregale.flag.decision", oteltrace.WithAttributes(attrs...))
	}
}

func serviceFlagDecisionValue(value any) string {
	switch value := value.(type) {
	case bool:
		return strconv.FormatBool(value)
	case string:
		return value
	default:
		return ""
	}
}

func serviceEndpointTarget(appID string, endpoint ServiceEndpoint) Target {
	return Target{
		WakeID:              endpoint.wakeID,
		AppID:               appID,
		NodeID:              endpoint.NodeID,
		InstanceID:          endpoint.InstanceID,
		DeploymentID:        endpoint.DeploymentID,
		Region:              endpoint.Region,
		CommitSHA:           endpoint.CommitSHA,
		DeploymentTag:       endpoint.DeploymentTag,
		DeploymentCreatedAt: endpoint.DeploymentCreatedAt,
		ImageDigest:         endpoint.ImageDigest,
		Port:                endpoint.Port,
	}
}

// pickForAttempt walks the ring, rechecking current readiness and identity
// before asking the breaker. In half-open exactly one caller is admitted as a probe,
// so a recovering endpoint receives a single trial request rather than the
// full share the ring would otherwise hand it.
func (p *ServiceProxy) pickForAttempt(appID string, endpoints []ServiceEndpoint) (endpoint ServiceEndpoint, ok, eligible, probe bool) {
	p.mu.Lock()
	start := p.next[appID]
	p.next[appID]++
	p.nextSeen[appID] = p.now()
	p.mu.Unlock()
	// Prefer a replica on this node before crossing the network. The caller
	// is a workload on this box, so a local target keeps the whole exchange
	// inside one host: no inter-node hop, and no dependency on a peer node
	// staying reachable for a call between two same-account services that
	// both happen to live here.
	//
	// Round-robin still runs within each tier, so local replicas share load
	// evenly and a benched local endpoint falls through to a remote one
	// rather than failing the call.
	endpoint, ok, localEligible, probe := p.pickFrom(appID, endpoints, start, true)
	if ok {
		return endpoint, true, true, probe
	}
	endpoint, ok, eligible, probe = p.pickFrom(appID, endpoints, start, false)
	return endpoint, ok, localEligible || eligible, probe
}

// pickFrom walks the rotation once, considering only endpoints that match the
// requested locality. localOnly=false considers every endpoint, so the second
// pass is a superset of the first and no target is unreachable.
func (p *ServiceProxy) pickFrom(appID string, endpoints []ServiceEndpoint, start uint64, localOnly bool) (endpoint ServiceEndpoint, ok, eligible, probe bool) {
	if localOnly && p.localNodeID == "" {
		return ServiceEndpoint{}, false, false, false
	}
	validator, validates := p.provider.(ServiceEndpointRoutability)
	for i := 0; i < len(endpoints); i++ {
		endpoint := endpoints[(int(start)+i)%len(endpoints)]
		if localOnly && endpoint.NodeID != p.localNodeID {
			continue
		}
		if validates && !validator.ServiceEndpointRoutable(appID, endpoint) {
			continue
		}
		eligible = true
		if ok, probe := p.breaker.Admit(serviceProxyEndpointKey(appID, endpoint.InstanceID)); ok {
			return endpoint, true, true, probe
		}
	}
	return ServiceEndpoint{}, false, eligible, false
}

func (p *ServiceProxy) recordEndpointPick(ctx context.Context, picked, eligible bool, candidates int) {
	if eligible {
		recordTrafficCircuit(ctx, picked)
		if !picked {
			recordTrafficRefusal(ctx, "circuit")
		}
	} else if candidates > 0 {
		recordTrafficRefusal(ctx, "capacity")
	}
}

// rerouteAfterStale re-reads the registry, bypassing the lease, once no
// endpoint the call holds is pickable. A target the registry still lists is
// live and stays behind its breaker; an evicted one leaves the registry empty
// and the app is woken exactly like a first call. It writes the failure
// response itself and reports served=false when the call must end.
func (p *ServiceProxy) rerouteAfterStale(w http.ResponseWriter, ctx context.Context, appID, deploymentID string) (_ []ServiceEndpoint, woken, served bool) {
	p.invalidateEndpoints(appID)
	endpoints, err := p.endpoints(ctx, appID)
	if err != nil {
		p.metrics.IncServiceCall(ServiceCallRegistryUnavailable)
		serviceProxyProblem(w, http.StatusServiceUnavailable, "service endpoint registry is unavailable")
		return nil, false, false
	}
	if endpoints = serviceEndpointsForDeployment(endpoints, deploymentID); len(endpoints) > 0 {
		return endpoints, false, true
	}
	endpoints, err = p.wakeAndRefresh(ctx, appID, deploymentID)
	if err != nil {
		p.writeWakeFailure(w, appID, err)
		return nil, false, false
	}
	return endpoints, true, true
}

// quarantine reports a transport failure for an endpoint. The name is kept
// because every call site reads as "bench this endpoint"; the mechanism
// underneath is now the shared breaker, so repeated failures back off
// geometrically instead of re-admitting the endpoint every endpointTTL.
func (p *ServiceProxy) quarantine(appID, instanceID string) {
	p.breaker.Failure(serviceProxyEndpointKey(appID, instanceID))
	p.publishOpenTargets(appID)
	p.log.Warn("gateway: service proxy quarantined stale endpoint", "app", appID, "instance", instanceID)
}

// retireEndpoint takes a replica out of rotation after a stale-target
// signal. A frozen replica (ADR-1151) is idle, not broken, and thaws under
// the same instance ID: it leaves the cached endpoint list without counting
// as a breaker failure, and a half-open probe it held is released. Any other
// stale replica is quarantined.
//
// A stale replica that is not frozen is also evicted from the gateway
// routing cache, the same eviction the public edge applies to this signal;
// the lease is left alone, and rerouteAfterStale consults the registry once
// nothing in the lease is pickable (ADR-1133).
func (p *ServiceProxy) retireEndpoint(appID, instanceID string, frozen bool) {
	if !frozen {
		p.quarantine(appID, instanceID)
		if p.evictEndpoint != nil {
			p.evictEndpoint(appID, instanceID)
		}
		return
	}
	p.mu.Lock()
	if cached, ok := p.snapshots[appID]; ok {
		cached.endpoints = withoutServiceEndpoint(cached.endpoints, instanceID)
		p.snapshots[appID] = cached
	}
	p.mu.Unlock()
	p.breaker.Release(serviceProxyEndpointKey(appID, instanceID))
	p.log.Info("gateway: service proxy withdrew frozen endpoint", "app", appID, "instance", instanceID)
}

// frozenRetryEndpoints picks where to retry a request vmmd refused because
// its replica is frozen (ADR-1151): another replica when one is left,
// otherwise the target woken, which thaws the frozen one. ok=false means
// there is nowhere to retry or the request body cannot be replayed.
func (p *ServiceProxy) frozenRetryEndpoints(request *http.Request, appID, deploymentID, frozenID string, endpoints []ServiceEndpoint) ([]ServiceEndpoint, bool) {
	if request.Body != nil && request.Body != http.NoBody && request.GetBody == nil {
		return nil, false
	}
	if rest := withoutServiceEndpoint(endpoints, frozenID); len(rest) > 0 {
		return rest, true
	}
	woken, err := p.wakeAndRefresh(request.Context(), appID, deploymentID)
	if err != nil || len(woken) == 0 {
		return nil, false
	}
	return woken, true
}

// withoutServiceEndpoint returns endpoints without instanceID, in order.
func withoutServiceEndpoint(endpoints []ServiceEndpoint, instanceID string) []ServiceEndpoint {
	out := make([]ServiceEndpoint, 0, len(endpoints))
	for _, endpoint := range endpoints {
		if endpoint.InstanceID != instanceID {
			out = append(out, endpoint)
		}
	}
	return out
}

// healthy reports a successful transport for an endpoint, and closes a
// half-open probe. Without it the breaker would only ever observe failures,
// the rolling ratio would be a constant 1.0, and one blip would open the
// circuit no matter how much good traffic surrounded it.
func (p *ServiceProxy) healthy(appID, instanceID string) {
	p.breaker.Success(serviceProxyEndpointKey(appID, instanceID))
	p.publishOpenTargets(appID)
}

func (p *ServiceProxy) publishOpenTargets(appID string) {
	if p.metrics == nil {
		return
	}
	count := p.breaker.OpenCount(appID + "\x00")
	p.metrics.SetCircuitOpenTargets(appID, float64(count))
}

func serviceProxyEndpointKey(appID, instanceID string) string { return appID + "\x00" + instanceID }

func parseServiceProxyPath(path string) (service, targetPath string, ok bool) {
	const prefix = "/v1/internal/services/"
	rest := strings.TrimPrefix(path, prefix)
	if rest == path || rest == "" || strings.HasPrefix(rest, "/") {
		return "", "", false
	}
	parts := strings.SplitN(rest, "/", 2)
	service = parts[0]
	if service == "" || strings.Contains(service, "?") {
		return "", "", false
	}
	targetPath = "/"
	if len(parts) == 2 && parts[1] != "" {
		targetPath = "/" + parts[1]
	}
	return service, targetPath, true
}

func serviceProxyProblem(w http.ResponseWriter, status int, detail string) {
	http.Error(w, detail, status)
}

// serviceProxyDependencyFailed classifies the final managed-call outcome for
// deployment health. Native gRPC uses HTTP 200 for both successful and failed
// RPCs, so its terminal grpc-status trailer is authoritative; a missing or
// malformed status is an UNKNOWN/protocol failure, not a healthy call.
func serviceProxyDependencyFailed(status int, targetProtocol string, responseHeader http.Header) bool {
	if status >= http.StatusInternalServerError {
		return true
	}
	if targetProtocol != api.AppProtocolGRPC {
		return false
	}
	if status != http.StatusOK {
		return true
	}
	grpcStatus, ok := serviceProxyGRPCStatus(responseHeader)
	if !ok {
		return true
	}
	code, err := strconv.Atoi(grpcStatus)
	return err != nil || code != 0
}

func serviceProxyGRPCStatus(header http.Header) (string, bool) {
	for key, values := range header {
		key = strings.TrimPrefix(key, http.TrailerPrefix)
		if !strings.EqualFold(key, "grpc-status") || len(values) == 0 {
			continue
		}
		return strings.TrimSpace(values[len(values)-1]), true
	}
	return "", false
}

type serviceProxyResponseWriter struct {
	onResponse        func(int)
	dst               http.ResponseWriter
	header            http.Header
	status            int
	abortStatus       int
	committed         bool
	interimSent       bool
	clientWriteFailed bool
	buffer            bytes.Buffer
}

func newServiceProxyResponseWriter(dst http.ResponseWriter) *serviceProxyResponseWriter {
	return &serviceProxyResponseWriter{dst: dst, header: make(http.Header)}
}

func (w *serviceProxyResponseWriter) serveObserved(forward http.Handler, r *http.Request, observe func(*http.Request, int, time.Time), now func() time.Time) {
	if observe == nil {
		forward.ServeHTTP(w, r)
		return
	}
	var eventStreamHeadersAt time.Time
	w.onResponse = func(status int) {
		// Classify the stream at the response headers so its terminal
		// outcome counts for reliability without affecting route latency.
		if status >= http.StatusOK && status < http.StatusBadRequest && isEventStream(w.header) {
			recordTrafficLongLivedSession(r.Context())
			eventStreamHeadersAt = now()
		}
	}
	defer func() {
		if w.abortStatus != 0 {
			observe(r, w.abortStatus, eventStreamHeadersAt)
		}
	}()
	forward.ServeHTTP(w, r)
	if w.abortStatus != 0 || w.clientWriteFailed {
		return
	}
	observe(r, grpcObservedStatus(r, w.status, w.header), eventStreamHeadersAt)
}

func (w *serviceProxyResponseWriter) Header() http.Header { return w.header }

func (w *serviceProxyResponseWriter) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	if isInformationalStatus(status) {
		header := w.dst.Header().Clone()
		for key, values := range w.header {
			header[key] = values
		}
		writeInformationalResponse(w.dst, status, header)
		w.interimSent = true
		return
	}
	w.status = status
	if w.onResponse != nil {
		w.onResponse(status)
	}
	if status < http.StatusInternalServerError {
		w.commit()
	}
}

func (w *serviceProxyResponseWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if !w.committed {
		if w.buffer.Len()+len(p) <= serviceProxyErrorBodyLimit {
			return w.buffer.Write(p)
		}
		w.commit()
	}
	n, err := w.dst.Write(p)
	w.clientWriteFailed = w.clientWriteFailed || err != nil
	return n, err
}

func (w *serviceProxyResponseWriter) Flush() {
	w.commit()
	if flusher, ok := w.dst.(http.Flusher); ok {
		flusher.Flush()
	}
}

// commitTrailers copies trailer entries the guest set after the header block
// was already flushed (ADR-197).
//
// commit() snapshots w.header once, but trailers are by definition written
// after the headers. Go records an undeclared trailer as an ordinary header
// key carrying http.TrailerPrefix, and a declared one appears as a new plain
// key after the response starts. Either way it lands in this buffer's own map
// and never reaches the client unless it is copied across afterwards.
// Declared trailer values may also change after commit: replaying an initial
// grpc-status=0 instead of the final error would report a failed RPC as success.
func (w *serviceProxyResponseWriter) commitTrailers() {
	if !w.committed {
		return
	}
	// A guest cannot forge the platform's policy revision through a trailer.
	src := make(http.Header, len(w.header))
	for key, values := range w.header {
		if !isTrafficPolicyProof(key) {
			src[key] = values
		}
	}
	copyBufferedResponseTrailers(w.dst.Header(), src)
}

func (w *serviceProxyResponseWriter) Unwrap() http.ResponseWriter { return w.dst }

func (w *serviceProxyResponseWriter) commit() {
	if w.committed {
		return
	}
	for key, values := range w.header {
		w.dst.Header()[key] = append([]string(nil), values...)
	}
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.dst.WriteHeader(w.status)
	w.committed = true
	if w.buffer.Len() > 0 {
		_, _ = w.dst.Write(w.buffer.Bytes())
		w.buffer.Reset()
	}
}

type requestedServiceReleaseKey struct{}

// RequestedServiceRelease returns a syntactically valid request hint. Resolvers
// must still prove the node-verified caller belongs to that exact graph.
func RequestedServiceRelease(ctx context.Context) string {
	id, _ := ctx.Value(requestedServiceReleaseKey{}).(string)
	return id
}
