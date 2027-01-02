package api

import (
	"net/http"
	"net/textproto"
	"strings"
	"unicode/utf8"
)

// Request-scoped response headers shared by the gateway and optional edge
// adapters. Keep these names stable: a CDN/Worker may need to recover a
// platform response after replacing an origin error page.
const (
	// RequestIDHeader carries the platform correlation id for every request.
	RequestIDHeader = "X-Faas-Request-Id"
	// FlagEvidenceHeader is consumed from app responses and never exposed to clients.
	FlagEvidenceHeader = "X-Faas-Flag-Evidence"
	// FlagContextHeader carries bounded, SDK-generated decisions across an
	// authorized Gregale service call or a customer-bound durable invocation.
	// Public ingress always clears it.
	FlagContextHeader = "X-Faas-Flag-Context"
	// FlagSDKCapabilitiesHeader identifies optional runtime evaluation features
	// understood by an SDK. The runtime endpoint gates unsupported bundles.
	FlagSDKCapabilitiesHeader = "X-Faas-Flags-Capabilities"
	// FlagSDKSubjectTargetingCapability advertises safe per-subject evaluation.
	FlagSDKSubjectTargetingCapability = "subject-targeting-v1"
	// FlagSDKAttributeTargetingCapability advertises rule attribute
	// conditions (ADR 20261114150000 §2).
	FlagSDKAttributeTargetingCapability = "attribute-targeting-v1"
	// ClientCountryHeader and ClientUAFamilyHeader carry the gateway-verified
	// request attributes Flags rules can target: the client's ISO 3166-1
	// alpha-2 country and its request-analytics browser family. Omitted when
	// unknown; clients cannot author them.
	ClientCountryHeader  = "X-Faas-Client-Country"
	ClientUAFamilyHeader = "X-Faas-Client-Ua-Family"
	// FlagKillsHeader lists, comma-separated and sorted, the flags killed in
	// the environment of the request's deployment. SDKs serve the
	// application fallback for them before consulting their cached bundle
	// (ADR 20261114150000 §3). Clients cannot author it.
	FlagKillsHeader = "X-Faas-Flag-Kills"
	// FlagCohortsHeader lists, comma-separated and sorted, the analytics
	// cohorts of the request's deployment environment that contain the
	// verified customer, or "-" for none. SDKs read it as the gregale.cohort
	// attribute (ADR 20261119102741 §4). Clients cannot author it.
	FlagCohortsHeader = "X-Faas-Flag-Cohorts"
	// FlagSDKCohortCapability advertises an SDK that reads gregale.cohort.
	FlagSDKCohortCapability = "cohort-targeting-v1"
	// FlagTenantPlanHeader is the name of the verified customer's tenant
	// plan in effect, or "-" for none. SDKs read it as the
	// gregale.tenant_plan attribute (ADR-20261217171317 §1). Clients cannot
	// author it.
	FlagTenantPlanHeader = "X-Faas-Flag-Tenant-Plan"
	// FlagSDKTenantPlanCapability advertises an SDK that reads
	// gregale.tenant_plan.
	FlagSDKTenantPlanCapability = "tenant-plan-targeting-v1"
	// FlagSDKKillCapability advertises an SDK that understands killed flags;
	// older SDKs get bundles without them, so they fall back as flag_missing.
	FlagSDKKillCapability = "kill-v1"
	// FlagSDKExperimentLayersCapability advertises an SDK that applies a
	// rule experiment's layer slice and the environment holdout;
	// FlagSDKSubjectExposuresCapability one that reports subject exposures
	// (ADR 20261119173702).
	FlagSDKExperimentLayersCapability = "experiment-layers-v1"
	FlagSDKSubjectExposuresCapability = "subject-exposures-v1"
	// TraceIDHeader carries the canonical W3C trace id for a request. Unlike
	// RequestIDHeader, this value is always the 32-character lowercase OTel
	// trace id when tracing is active.
	TraceIDHeader = "X-Gregale-Trace-Id"
	// AppIDHeader identifies the application selected by the gateway.
	AppIDHeader = "X-Faas-App-Id"
	// DeploymentIDHeader identifies the deployment selected by the gateway.
	// The gateway overwrites guest attempts to author this reserved header.
	DeploymentIDHeader = "X-Faas-Deployment-Id"
	// TenantIDHeader identifies the owning account for the selected app.
	TenantIDHeader = "X-Faas-Tenant-Id"
	// PlatformTenantIDHeader is the authenticated end-customer tenant, distinct
	// from TenantIDHeader (the app's owning account). Empty for anonymous or
	// unlinked requests; clients cannot author this claim.
	PlatformTenantIDHeader = "X-Faas-Platform-Tenant-Id"
	// EdgeJWTSubjectHeader and EdgeJWTIssuerHeader carry the caller a
	// kind=jwt edge rule verified, on direct requests and on the async route
	// invocations they enqueue (ADR-091 amendment 2026-11-04, round 11). Only
	// the gateway authors them; a client's copies never reach the guest.
	EdgeJWTSubjectHeader = "X-Faas-Edge-Jwt-Subject"
	EdgeJWTIssuerHeader  = "X-Faas-Edge-Jwt-Issuer"
	// InstanceIDHeader identifies the VM that handled the request.
	InstanceIDHeader = "X-Faas-Instance-Id"
	// NodeIDHeader identifies the compute node hosting the VM.
	NodeIDHeader = "X-Faas-Node-Id"
	// RegionHeader carries the compute locality when the edge has it.
	RegionHeader = "X-Faas-Region"
	// CommitSHAHeader carries the immutable source revision when available.
	CommitSHAHeader = "X-Faas-Commit-Sha"
	// DeploymentTagHeader carries the deployment's operator/customer tag.
	DeploymentTagHeader = "X-Faas-Deployment-Tag"
	// DeploymentCreatedAtHeader carries the deployment creation timestamp.
	DeploymentCreatedAtHeader = "X-Faas-Deployment-Created-At"
	// ImageDigestHeader carries the immutable image/artifact digest when the
	// deployment was built from an OCI image.
	ImageDigestHeader = "X-Faas-Image-Digest"
	// InvocationIDHeader carries the durable invocation id for synthetic work
	// and the public request id for direct HTTP function calls.
	InvocationIDHeader = "X-Faas-Invocation-Id"
	// InvocationSourceHeader identifies the platform-authored source of a
	// synthetic invocation; it must not be forwarded from customer requests.
	InvocationSourceHeader = "X-Faas-Invocation-Source"
	// InvocationCompletionHeader marks a send() completion delivery and names
	// the invocation it reports on (ADR-20261112160000). Only the platform
	// sets it: the public gateway drops a caller's copy, so a handler can
	// trust it.
	InvocationCompletionHeader = "X-Gregale-Invocation-Completion"
	// Invocation attempt metadata is scheduler-authored and transient.
	InvocationAttemptHeader          = "X-Faas-Invocation-Attempt"
	InvocationReplayGenerationHeader = "X-Faas-Invocation-Replay-Generation"
	InvocationReplayedFromHeader     = "X-Faas-Invocation-Replayed-From"
	InvocationReplayRootHeader       = "X-Faas-Invocation-Replay-Root"
	// InvocationReplayOfHeader is "cron" on a replay of a cron run
	// (ADR-20261026201726 amendment 2026-12-10), so a guest can run it as
	// the scheduled job; any other replay never carries it.
	InvocationReplayOfHeader = "X-Faas-Invocation-Replay-Of"
	// DeadlineHeader carries the request budget left, in milliseconds, when
	// the gateway hands a request to the guest (ADR-1150). The function
	// runner bounds the invocation by it; handlers may read it to stop
	// early. A customer-supplied value never reaches the guest.
	DeadlineHeader = "X-Faas-Deadline-Ms"
	// Workflow step headers identify the run, step and attempt a workflow
	// step request belongs to (docs/event-driven.md). Only scheduler-authored
	// workflow invocations carry them to the guest.
	WorkflowRunIDHeader                = "X-Faas-Workflow-Run-Id"
	WorkflowStepHeader                 = "X-Faas-Workflow-Step"
	WorkflowAttemptHeader              = "X-Faas-Workflow-Attempt"
	ExclusiveOperationIDHeader         = "X-Gregale-Operation-Id"
	ExclusiveOperationGenerationHeader = "X-Gregale-Operation-Generation"
	// Advertised only for a managed request whose scheduler and gateway both
	// understand the result protocol. Handlers should require value "1".
	ManagedOperationResultVersionHeader = "X-Gregale-Operation-Result-Version"
	// ErrorCodeHeader identifies a platform-owned error independently of the
	// response body. Every problem WriteProblem renders carries it, and
	// gatewayd-internal drops a guest's copy, so the public edge can tell a
	// platform 502/504 from an app's own (ADR-20261030115139).
	ErrorCodeHeader = "X-Faas-Error-Code"
	// QueueWaitHeader reports warm saturation delay for a successfully
	// admitted request. It is customer-facing diagnostic metadata; Server-
	// Timing carries the same value for browser tooling.
	QueueWaitHeader = "X-Gregale-Queue-Wait-Ms"
	// ScheduledOutcomeCodeHeader is an application-supplied structured result
	// for scheduled HTTP Cron invocations. Gregale uses it only when an explicit
	// FailureRules policy is configured; HTTP status alone never selects a
	// business retry action.
	ScheduledOutcomeCodeHeader = "X-Gregale-Outcome-Code"
	// VersionKeyHeader carries a customer-provided rollout cohort key. The
	// gateway hashes it to a weighted deployment bucket; it is not a direct
	// deployment selector and grants no access to otherwise unroutable code.
	VersionKeyHeader = "Gregale-Version-Key"
	// TargetDeploymentHeader selects one exact live deployment for a managed
	// service call. The service proxy validates it after binding authorization;
	// unlike VersionKeyHeader, it is not a weighted cohort key.
	TargetDeploymentHeader = "Gregale-Target-Deployment"
	// RevisionHeader is an app-scoped, exact deployment pin for public API
	// clients. It is only honored on apps with a revision pin window enabled.
	// The edge also returns the selected immutable deployment ID under this
	// name so clients can store and replay it across deploys. API sandbox
	// responses use it as evidence of which deployment served the request.
	RevisionHeader = "X-Gregale-Revision"
	// ReleaseHeader identifies an immutable project deployment graph.
	ReleaseHeader = "X-Gregale-Release"
	// ManagedReleaseSubprotocolPrefix is the reserved WebSocket subprotocol
	// prefix used by browser clients to carry a project release without custom
	// handshake headers. The gateway consumes this token before guest forwarding.
	ManagedReleaseSubprotocolPrefix = "gregale.release."
)

// PlatformIdentity is the immutable identity of the workload that is about
// to receive a request. It is intentionally transport-neutral: the gateway
// renders it as HTTP headers, while the scheduler renders the equivalent
// FAAS_* environment variables. Keeping the shape here prevents each daemon
// from growing a subtly different list of deployment fields.
//
// Optional provenance fields are left empty when the deployment source does
// not provide them (for example, an image deploy has no Git commit). Callers
// must never fill an unavailable value from customer-controlled input.
type PlatformIdentity struct {
	RequestID        string
	AppID            string
	DeploymentID     string
	TenantID         string
	PlatformTenantID string
	// PlatformTenantFeatures is the verified customer's
	// PlatformTenantFeaturesHeader value (ADR-20261221215854 §6).
	PlatformTenantFeatures string
	InstanceID             string
	NodeID                 string
	Region                 string
	CommitSHA              string
	DeploymentTag          string
	DeploymentCreatedAt    string
	ImageDigest            string
	// ClientCountry and ClientUAFamily are gateway-verified request
	// attributes for Flags targeting (ADR 20261114150000 §2). They describe
	// the public caller, so only public-ingress paths set them.
	ClientCountry  string
	ClientUAFamily string
	// FlagKills is the sorted, comma-separated kill list of the target
	// deployment's environment (ADR 20261114150000 §3).
	FlagKills string
	// FlagCohorts is the cohorts of the verified customer in the target
	// deployment's environment (ADR 20261119102741 §4).
	FlagCohorts string
	// FlagTenantPlan is the verified customer's tenant plan name, or "-"
	// (ADR-20261217171317 §1).
	FlagTenantPlan string
}

// ApplyGuestHeaders clears any inbound platform claims and stamps the
// authoritative identity. It also preserves the legacy short headers used by
// the vmmd bridge (x-faas-app/instance/node); those are transport hints, not
// customer-visible identity fields.
func (i PlatformIdentity) ApplyGuestHeaders(h http.Header) {
	if h == nil {
		return
	}
	ClearGuestIdentityHeaders(h)
	stamps := [...]struct{ name, value string }{
		{RequestIDHeader, i.RequestID},
		{AppIDHeader, i.AppID},
		{DeploymentIDHeader, i.DeploymentID},
		{TenantIDHeader, i.TenantID},
		{PlatformTenantIDHeader, i.PlatformTenantID},
		{PlatformTenantFeaturesHeader, i.PlatformTenantFeatures},
		{InstanceIDHeader, i.InstanceID},
		{NodeIDHeader, i.NodeID},
		{RegionHeader, i.Region},
		{CommitSHAHeader, i.CommitSHA},
		{DeploymentTagHeader, i.DeploymentTag},
		{DeploymentCreatedAtHeader, i.DeploymentCreatedAt},
		{ImageDigestHeader, i.ImageDigest},
		{ClientCountryHeader, i.ClientCountry},
		{ClientUAFamilyHeader, i.ClientUAFamily},
		{FlagKillsHeader, i.FlagKills},
		{FlagCohortsHeader, i.FlagCohorts},
		{FlagTenantPlanHeader, i.FlagTenantPlan},
		{"X-Faas-App", i.AppID},
		{"X-Faas-Instance", i.InstanceID},
		{"X-Faas-Node", i.NodeID},
	}
	n := 0
	for _, s := range stamps {
		if s.value != "" {
			n++
		}
	}
	// h.Set allocates a one-element slice per header; every request is
	// stamped with most of these. One backing array serves them all, and each
	// header gets its own capacity-1 window of it, so a later Add copies
	// instead of writing into a neighbour (net/textproto's reader does the
	// same). The result is exactly what h.Set would leave.
	vals := make([]string, 0, n)
	for _, s := range stamps {
		if s.value == "" {
			continue
		}
		vals = append(vals, s.value)
		h[textproto.CanonicalMIMEHeaderKey(s.name)] = vals[len(vals)-1 : len(vals) : len(vals)]
	}
}

// ClearGuestIdentityHeaders removes every reserved identity header before a
// request crosses a trust boundary. RequestID is included because it is
// platform-authored too; callers that need to preserve it should copy it into
// PlatformIdentity.RequestID and call ApplyGuestHeaders afterwards.
func ClearGuestIdentityHeaders(h http.Header) {
	if h == nil {
		return
	}
	ClearUnderscoredTrustHeaders(h)
	for name := range h {
		// The exact-service selector is guest-authored on a managed service
		// call, never inherited from a public client that an app might
		// blindly forward, so it goes too.
		if IsGuestIdentityHeader(name) || isServiceSelectorHeader(name) {
			// Delete the key as stored. h.Del canonicalizes its argument, so
			// a key stored in another case (a direct map write) would survive
			// it and sit beside the canonical value stamped later.
			delete(h, name)
		}
	}
}

// trustHeaderPrefixes and trustHeaderNames are the headers an app believes
// because only the platform can set them: identity, consumer credentials and
// the client address, in lowercase with dashes.
var (
	trustHeaderPrefixes = [...]string{"x-faas-", "x-gregale-", "gregale-", "x-forwarded-"}
	trustHeaderNames    = map[string]struct{}{
		"forwarded": {}, "x-real-ip": {}, "true-client-ip": {}, "cf-connecting-ip": {}, "cf-connecting-ipv6": {},
		"x-client-ip": {}, "x-cluster-client-ip": {}, "fastly-client-ip": {},
	}
)

// ClearUnderscoredTrustHeaders removes every header that turns into a
// platform-authored one when its underscores are read as dashes. CGI-style
// servers (WSGI, Rack, PHP) give X-Faas-Tenant-Id and x_faas_tenant_id the
// same variable, so a caller's underscored spelling was believed as the
// platform's, or joined to it (prod hunt r193). Other underscored headers are
// the app's own business and stay.
func ClearUnderscoredTrustHeaders(h http.Header) {
	for name := range h {
		if strings.IndexByte(name, '_') < 0 {
			continue
		}
		dashed := strings.ToLower(strings.ReplaceAll(name, "_", "-"))
		_, trusted := trustHeaderNames[dashed]
		for i := 0; !trusted && i < len(trustHeaderPrefixes); i++ {
			trusted = strings.HasPrefix(dashed, trustHeaderPrefixes[i])
		}
		if trusted {
			delete(h, name)
		}
	}
}

// isServiceSelectorHeader reports one of the exact-service selector headers,
// in any case.
func isServiceSelectorHeader(name string) bool {
	return strings.EqualFold(name, "X-Faas-App") || strings.EqualFold(name, "X-Faas-Instance") ||
		strings.EqualFold(name, "X-Faas-Node") || strings.EqualFold(name, TargetDeploymentHeader)
}

// IsGuestIdentityHeader reports whether a platform-authored identity header
// may cross the gateway→guest boundary. The handler overwrites these values
// immediately before forwarding; keeping the allowlist here makes the same
// trust policy apply to HTTP/1, streaming, and upgrade forwarding paths.
// IsWorkflowStepHeader reports one of the workflow step headers.
func IsWorkflowStepHeader(name string) bool {
	return strings.EqualFold(name, WorkflowRunIDHeader) || strings.EqualFold(name, WorkflowStepHeader) ||
		strings.EqualFold(name, WorkflowAttemptHeader) || strings.EqualFold(name, WorkflowCodeModeHeader)
}

// HasLowerPrefix reports strings.HasPrefix(strings.ToLower(name), prefix) for
// an ASCII-lowercase prefix. strings.ToLower copies any name with capitals,
// which every canonical header name has, and the gateway classifies each
// header of each request. An ASCII name is compared in place; any other
// falls back to strings.ToLower, so the answer is always the same.
func HasLowerPrefix(name, prefix string) bool {
	for i := 0; i < len(name); i++ {
		if name[i] >= utf8.RuneSelf {
			return strings.HasPrefix(strings.ToLower(name), prefix)
		}
	}
	if len(name) < len(prefix) {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		c := name[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != prefix[i] {
			return false
		}
	}
	return true
}

// IsPlatformStampedHeader reports a header the gateway authors on the hop it
// forwards: the guest identity set, the calling sandbox and the vmmd bridge
// hints. A sender
// cannot make one hop-by-hop by naming it in Connection, because the gateway
// stamps it after reading the sender's headers.
func IsPlatformStampedHeader(name string) bool {
	if IsGuestIdentityHeader(name) {
		return true
	}
	switch strings.ToLower(name) {
	case "x-faas-app", "x-faas-instance", "x-faas-node", "x-faas-caller-sandbox":
		return true
	default:
		return false
	}
}

func IsGuestIdentityHeader(name string) bool {
	if IsReservedOperationHeader(name) {
		return true
	}
	// Every name in the set starts x-; the gate spares other headers the lookup.
	if !HasLowerPrefix(name, "x-") {
		return false
	}
	return hasLowerKey(guestIdentityHeaderNames, name)
}

// guestIdentityHeaderNames is IsGuestIdentityHeader's set, in lowercase.
var guestIdentityHeaderNames = map[string]struct{}{
	"x-faas-request-id": {}, "x-faas-app-id": {}, "x-faas-deployment-id": {},
	"x-faas-tenant-id": {}, "x-faas-platform-tenant-id": {}, "x-faas-platform-tenant-features": {}, "x-faas-instance-id": {}, "x-faas-node-id": {},
	"x-faas-region": {}, "x-faas-commit-sha": {}, "x-faas-deployment-tag": {},
	"x-faas-deployment-created-at": {}, "x-faas-image-digest": {}, "x-faas-flag-context": {},
	"x-faas-client-country": {}, "x-faas-client-ua-family": {}, "x-faas-flag-kills": {}, "x-faas-flag-cohorts": {}, "x-faas-flag-tenant-plan": {},
	"x-gregale-operation-id": {}, "x-gregale-operation-generation": {}, "x-gregale-operation-result-version": {},
	"x-gregale-customer-operation-id": {}, "x-gregale-operation-attempt": {}, "x-gregale-operation-capability": {},
}

// hasLowerKey reports whether strings.ToLower(name) is in set. The gateway
// classifies every header of a request several times, and ToLower copies any
// name with capitals, which every canonical header name has: about 1% of
// gatewayd-internal CPU (2026-11-06 profile). An ASCII name of up to 64 bytes
// is lowered on the stack, where a map lookup of string(bytes) does not copy
// it; any other name falls back to strings.ToLower, so the answer is always
// the same.
func hasLowerKey(set map[string]struct{}, name string) bool {
	var lowered [64]byte
	if len(name) > len(lowered) {
		_, ok := set[strings.ToLower(name)]
		return ok
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c >= utf8.RuneSelf {
			_, ok := set[strings.ToLower(name)]
			return ok
		}
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		lowered[i] = c
	}
	_, ok := set[string(lowered[:len(name)])]
	return ok
}

// outboundWebhookHeaders are the headers Gregale's own signed webhooks carry
// (pkg/webhookout: alert rules and release webhooks). A receiver verifies the
// HMAC with its own secret, so they assert nothing by themselves. The guest
// boundary strips every other inbound x-faas-* header, which removed these
// too: an alert receiver hosted on Gregale got the payload without
// X-Faas-Alert-Signature and could not verify it (production-us hunt #7,
// H5-64).
var outboundWebhookHeaders = map[string]struct{}{
	"x-faas-alert-signature":   {},
	"x-faas-alert-id":          {},
	"x-faas-alert-timestamp":   {},
	"x-faas-alert-attempt":     {},
	"x-faas-webhook-signature": {},
	"x-faas-delivery-id":       {},
	"x-faas-webhook-timestamp": {},
	"x-faas-webhook-attempt":   {},
	// The previous secret's signature during a rotation overlap
	// (ADR-20261101093517).
	"x-faas-webhook-signature-previous": {},
}

// IsOutboundWebhookHeader reports a header of a Gregale-signed outbound
// webhook, which may reach a guest unchanged.
func IsOutboundWebhookHeader(name string) bool {
	return hasLowerKey(outboundWebhookHeaders, name)
}

// Platform identity variables are injected by schedd into the workload's
// process environment. They use a reserved namespace so guest-init can keep
// them authoritative even when a customer image or secret uses the same key.
const (
	PlatformAppIDEnv             = "FAAS_APP_ID"
	PlatformDeploymentIDEnv      = "FAAS_DEPLOYMENT_ID"
	PlatformTenantIDEnv          = "FAAS_TENANT_ID"
	PlatformInstanceIDEnv        = "FAAS_INSTANCE_ID"
	PlatformNodeIDEnv            = "FAAS_NODE_ID"
	PlatformRegionEnv            = "FAAS_REGION"
	PlatformCommitSHAEnv         = "FAAS_COMMIT_SHA"
	PlatformDeploymentTagEnv     = "FAAS_DEPLOYMENT_TAG"
	PlatformDeploymentCreatedEnv = "FAAS_DEPLOYMENT_CREATED_AT"
	PlatformImageDigestEnv       = "FAAS_IMAGE_DIGEST"
	// PlatformDeveloperEnvironmentEnv is "1" in a `gregale dev` environment
	// and empty everywhere else. guest-init starts the developer debugger
	// (DevDebugEnv, ADR-741) only under it, so the switch set on a
	// production app through env, secrets or the manifest is inert.
	PlatformDeveloperEnvironmentEnv = "FAAS_DEVELOPER_ENVIRONMENT"
)

// PublicAPIURLEnv names the installation's public API URL in a workload's
// environment. The SDK queue consumers read it; an app may set its own
// (ADR-20261018101500 amendment 2026-10-31).
const PublicAPIURLEnv = "GREGALE_API_URL"

// AppSettablePlatformEnvKey reports the platform keys an app may set itself,
// which then replace Gregale's value: GREGALE_API_URL, so an app can call
// another installation's API. A Compose `environment:` value of one imports
// like any plain value (ADR-20261023085230).
func AppSettablePlatformEnvKey(key string) bool {
	return key == PublicAPIURLEnv
}

// IsPlatformIdentityEnvKey identifies keys that are owned by Gregale rather
// than by the customer app. It is shared by the scheduler and guest-init so
// the precedence rule remains explicit at both ends of the wake pipeline.
func IsPlatformIdentityEnvKey(key string) bool {
	switch key {
	case PlatformAppIDEnv, PlatformDeploymentIDEnv, PlatformTenantIDEnv,
		PlatformInstanceIDEnv, PlatformNodeIDEnv, PlatformRegionEnv,
		PlatformCommitSHAEnv, PlatformDeploymentTagEnv,
		PlatformDeploymentCreatedEnv, PlatformImageDigestEnv,
		PlatformDeveloperEnvironmentEnv:
		return true
	default:
		return false
	}
}

// PlatformProvidedEnvKey reports keys Gregale sets itself: the listener
// port, platform settings, service URLs and identity. A managed binding may
// not claim one (ADR-20261110120000): guest-init drops identity keys and the
// others would shadow platform settings.
func PlatformProvidedEnvKey(key string) bool {
	return key == "PORT" || strings.HasPrefix(key, "GREGALE_") || strings.HasPrefix(key, "FAAS_") || IsPlatformIdentityEnvKey(key)
}

// IsInvocationAttemptHeader identifies volatile dispatch metadata, never guest identity or deduplication keys.
func IsInvocationAttemptHeader(name string) bool {
	return strings.EqualFold(name, InvocationAttemptHeader) || strings.EqualFold(name, InvocationReplayGenerationHeader) || strings.EqualFold(name, InvocationReplayedFromHeader) || strings.EqualFold(name, InvocationReplayRootHeader) || strings.EqualFold(name, InvocationReplayOfHeader)
}
