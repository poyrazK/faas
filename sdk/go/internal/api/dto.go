package api

import (
	"encoding/json"
	"fmt"
	"time"
)

const (
	ConsumerAuthModeOptional = "optional"
	ConsumerAuthModeRequired = "required"
)

// Wire DTOs for the v1 REST API (spec Appendix A). Defined once here so apid and
// the faas CLI share exactly one contract; `--json` output stability (UX §3.2)
// depends on these shapes.

// ResourceProfile is a named RAM/CPU shape supported by the public API.
type ResourceProfile string

const (
	ResourceProfileMicro  ResourceProfile = "micro"
	ResourceProfileSmall  ResourceProfile = "small"
	ResourceProfileMedium ResourceProfile = "medium"
	ResourceProfileLarge  ResourceProfile = "large"
	ResourceProfileXLarge ResourceProfile = "xlarge"
)

type ResourceProfileSpec struct {
	Name          ResourceProfile
	MemoryMB      int
	CPUMillicores int
}

// AppRestartResponse is returned when a customer restart request is accepted.
type AppRestartResponse struct {
	WakeID string `json:"wake_id"`
}

type AppWakeResponse struct {
	WakeID         string `json:"wake_id"`
	AlreadyRunning bool   `json:"already_running,omitempty"`
	InstanceID     string `json:"instance_id,omitempty"`
}

// RetryPolicyDTO configures exponential retry behavior for invocations.
type RetryPolicyDTO struct {
	MaxAttempts   int     `json:"max_attempts,omitempty"`
	BaseSeconds   float64 `json:"base_seconds,omitempty"`
	MaxSeconds    float64 `json:"max_seconds,omitempty"`
	JitterSeconds float64 `json:"jitter_seconds,omitempty"`
}

type SendAppMessageRequest struct {
	Environment     string          `json:"environment,omitempty"`
	ID              string          `json:"id,omitempty"`
	Source          string          `json:"source,omitempty"`
	Type            string          `json:"type"`
	Time            *time.Time      `json:"time,omitempty"`
	DataContentType string          `json:"datacontenttype,omitempty"`
	Data            json.RawMessage `json:"data"`
	// FlagContext carries a bounded Gregale Flags context from the producer
	// request into the queued synthetic request. It is validated and bound to
	// an active platform tenant before admission.
	FlagContext string          `json:"flag_context,omitempty"`
	QueueName   string          `json:"queue_name,omitempty"`
	RetryPolicy *RetryPolicyDTO `json:"retry_policy,omitempty"`
	Work        *InvokeWork     `json:"work,omitempty"`
}

type SendAppMessageResponse struct {
	Environment    string `json:"environment,omitempty"`
	QueueBindingID string `json:"queue_binding_id,omitempty"`
	ID             string `json:"id"`
	EventID        string `json:"event_id"`
	TargetApp      string `json:"target_app"`
	Status         string `json:"status"`
	StatusURL      string `json:"status_url"`
	TraceID        string `json:"trace_id,omitempty"`
}

// CreateAppRequest creates an app or function.
type CreateAppRequest struct {
	Slug string `json:"slug"`
	// Service discovery, caller authorization, transport, and reliability policy.
	ServiceBindingTargets    *[]string                           `json:"service_binding_targets,omitempty"`
	ServiceBindingPolicy     *ServiceBindingPolicy               `json:"service_binding_policy,omitempty"`
	AllowedServiceCallers    *[]string                           `json:"allowed_service_callers,omitempty"`
	AllowedServiceCallScopes *ServiceCallerScopes                `json:"allowed_service_call_scopes,omitempty"`
	ServiceBindingTransport  *ServiceBindingTransport            `json:"service_binding_transport,omitempty"`
	ServiceReliability       map[string]ServiceReliabilityPolicy `json:"service_reliability,omitempty"`
	Visibility               string                              `json:"visibility,omitempty"`
	Type                     string                              `json:"type,omitempty"`    // "app" (default) | "function"
	Runtime                  string                              `json:"runtime,omitempty"` // node22|python312|go124|go124-alpine|node24|python313|binary for functions
	RAMMB                    int                                 `json:"ram_mb,omitempty"`  // 0 => plan default
	VCPU                     int                                 `json:"vcpu,omitempty"`    // 0 => plan default; explicit values must match the plan shape
	CPUMillicores            int                                 `json:"cpu_millicores,omitempty"`
	ResourceProfile          string                              `json:"resource_profile,omitempty"`
	MaxConcurrency           int                                 `json:"max_concurrency,omitempty"`
	IdleTimeoutS             int                                 `json:"idle_timeout_s,omitempty"`
	// Lifecycle fields are optional at create-time. Empty values preserve the
	// request-driven default; service_replicas is valid only for service mode.
	ExecutionMode          string                `json:"execution_mode,omitempty"`
	RestartPolicy          string                `json:"restart_policy,omitempty"`
	AfterRestore           *AfterRestoreHook     `json:"after_restore,omitempty"`
	BeforeCheckpoint       *BeforeCheckpointHook `json:"before_checkpoint,omitempty"`
	Warmup                 *WarmupHook           `json:"warmup,omitempty"`
	Pause                  string                `json:"pause,omitempty"`
	Profiling              *ProfilingConfig      `json:"profiling,omitempty"`
	Tracing                *TracingConfig        `json:"tracing,omitempty"`
	StartupDeadlineS       int                   `json:"startup_deadline_s,omitempty"`
	MaxRetries             int                   `json:"max_retries,omitempty"`
	RetryPolicy            *RetryPolicyDTO       `json:"retry_policy,omitempty"`
	ServiceReplicas        *ServiceReplicas      `json:"service_replicas,omitempty"`
	HealthPath             string                `json:"health_path,omitempty"`
	HealthPathWakes        bool                  `json:"health_path_wakes,omitempty"`
	SessionAffinity        *bool                 `json:"session_affinity,omitempty"`
	PlatformTenantRequired *bool                 `json:"platform_tenant_required,omitempty"`
	// OverflowNode (Tier A10 / ADR-088) is the customer's per-app
	// preferred spill target. The wire form is a
	// compute_nodes.name (the operator-supplied human-readable
	// label), NOT a UUID — apid resolves the name to the
	// underlying compute_nodes.id server-side. nil → no
	// preference (the engine's A9 first-peer-with-headroom
	// fallback). The string-shape rejects a silent "" at
	// create-time (the column starts NULL), so callers that
	// mean "no preference" should leave the field nil.
	OverflowNode *string `json:"overflow_node,omitempty"`
}

// UpdateAppRequest is the partial-update payload for PATCH /v1/apps/{slug}.
// Optional fields distinguish omission from explicit updates; raw JSON fields
// additionally support null resets.
type UpdateAppRequest struct {
	ExpectedServiceBindingFingerprint *string               `json:"expected_service_binding_fingerprint,omitempty"`
	Visibility                        *string               `json:"visibility,omitempty"`
	ServiceBindingTargets             *[]string             `json:"service_binding_targets,omitempty"`
	ServiceBindingPolicy              *ServiceBindingPolicy `json:"service_binding_policy,omitempty"`
	// Caller policies: omit to retain, null to remove restrictions, [] or {}
	// respectively to deny all. Marshal typed slices/maps for nonempty grants.
	AllowedServiceCallers    json.RawMessage          `json:"allowed_service_callers,omitempty"`
	AllowedServiceCallScopes json.RawMessage          `json:"allowed_service_call_scopes,omitempty"`
	ServiceBindingTransport  *ServiceBindingTransport `json:"service_binding_transport,omitempty"`
	// ServiceReliability is a full replacement: omit to retain, null or {}
	// to clear. ServiceBindingTargets controls which names may be present.
	ServiceReliability json.RawMessage `json:"service_reliability,omitempty"`
	RAMMB              *int            `json:"ram_mb,omitempty"`
	CPUMillicores      *int            `json:"cpu_millicores,omitempty"`
	ResourceProfile    *string         `json:"resource_profile,omitempty"`
	IdleTimeoutS       *int            `json:"idle_timeout_s,omitempty"`
	MaxConcurrency     *int            `json:"max_concurrency,omitempty"`
	// Lifecycle fields are tri-state: nil leaves the current value unchanged.
	// service_replicas replaces the complete replica policy when present.
	ExecutionMode    *string               `json:"execution_mode,omitempty"`
	RestartPolicy    *string               `json:"restart_policy,omitempty"`
	AfterRestore     *AfterRestoreHook     `json:"after_restore,omitempty"`
	BeforeCheckpoint *BeforeCheckpointHook `json:"before_checkpoint,omitempty"`
	Warmup           *WarmupHook           `json:"warmup,omitempty"`
	// Pause replaces the declared pause value; "" restores the default.
	Pause            *string          `json:"pause,omitempty"`
	Profiling        *ProfilingConfig `json:"profiling,omitempty"`
	Tracing          *TracingConfig   `json:"tracing,omitempty"`
	StartupDeadlineS *int             `json:"startup_deadline_s,omitempty"`
	MaxRetries       *int             `json:"max_retries,omitempty"`
	RetryPolicy      *RetryPolicyDTO  `json:"retry_policy,omitempty"`
	ServiceReplicas  *ServiceReplicas `json:"service_replicas,omitempty"`
	HealthPath       *string          `json:"health_path,omitempty"`
	HealthPathWakes  *bool            `json:"health_path_wakes,omitempty"`
	SessionAffinity  *bool            `json:"session_affinity,omitempty"`
	// MinInstances is the per-app cold-wake floor (ux_spec §6.5).
	// 0 / unset => scale to zero; >0 => keep at least this many
	// RUNNING instances alive. Pro/Scale only — Free/Hobby get
	// 403 plan_min_instances_not_allowed (apid gate). Must be <=
	// plan MaxConcurrency (422 invalid_min_instances).
	MinInstances *int `json:"min_instances,omitempty"`
	// EgressAllowlist (ADR-031 + ADR-032, tier-2 of the network
	// roadmap) is the per-app outbound IP allowlist. Each entry is
	// a CIDR string ("1.2.3.0/24" for v4, "2001:db8::/32" for v6);
	// the slice replaces the full list (atomic full-overwrite at the
	// apps row). Plan-gated upstream (Free returns 403
	// plan_egress_allowlist_not_allowed); size-capped at
	// plan.EgressAllowlistMaxSize() (Hobby 8, Pro 16, Scale 64) — v4 + v6
	// entries share the same count budget. Empty slice / nil
	// pointer = clear the allowlist (back to the default-accept
	// chain policy). The non-/0 contract is enforced by the DB
	// trigger `apps_egress_allowlist_cidr` (migration 00033).
	EgressAllowlist *[]string `json:"egress_allowlist,omitempty"`
	// EvictionPriority (issue #475) is the per-app eviction tier
	// classification. Values: 'best_effort' (default, pre-#475
	// behaviour) or 'reserved' (opt-in protected tier). The plan
	// gate is enforced server-side — Free PATCH 'reserved' returns
	// 402 plan_eviction_priority_reserved_not_allowed. The
	// per-account cap (Hobby 1, Pro 2, Scale 4) returns 422
	// plan_eviction_priority_reserved_quota. nil → keep current
	// value. Use Client.SetAppEvictionPriority for the common
	// one-liner; this field is exposed for callers that bundle
	// eviction_priority into a wider PATCH.
	EvictionPriority *string `json:"eviction_priority,omitempty"`
	// OnlyAllowDeclaredRoutes enables gateway-side rejection of paths that are
	// absent from the imported OpenAPI document or explicit route list.
	OnlyAllowDeclaredRoutes *bool            `json:"only_allow_declared_routes,omitempty"`
	DeclaredRoutes          *[]DeclaredRoute `json:"declared_routes,omitempty"`
	// ConsumerAuthMode controls whether app requests may omit an
	// end-customer consumer key. Values are "optional" and "required".
	ConsumerAuthMode *string `json:"consumer_auth_mode,omitempty"`
	// PlatformTenantRequired gates app traffic on verified customer identity.
	PlatformTenantRequired *bool `json:"platform_tenant_required,omitempty"`
	// OverflowNode (Tier A10 / ADR-088) is the customer's per-app
	// preferred spill target. The wire form is a
	// compute_nodes.name; apid resolves to a UUID server-side.
	// Tri-state: nil → don't touch the column; "" → clear the
	// preference; non-empty → resolve + set. Same surface
	// contract as EvictionPriority (pointer-to-string with
	// omitempty). Use Client.SetAppOverflowNode for the common
	// one-liner.
	OverflowNode *string `json:"overflow_node,omitempty"`
	// AutoscaleTargetRPS is the per-instance RPS target for the
	// reactive scale-up trigger (issue #169 / #172 / pkg/sched/scaleup).
	// When measured RPS / live_instance_count exceeds this value,
	// schedd admits another instance up to plan.MaxConcurrency. Plan-gated
	// upstream: Free returns 403 CodePlanScaleUpNotAllowed. Hobby/Pro/Scale
	// accept values > 0; values <= 0 return 422 CodeInvalidAutoscaleTargetRPS.
	// Autoscale is "enabled" iff at least one of AutoscaleTargetRPS /
	// AutoscaleTargetCPUPct is non-nil (no separate boolean, per user
	// direction).
	AutoscaleTargetRPS *int `json:"autoscale_target_rps,omitempty"`
	// AutoscaleTargetCPUPct is the per-instance CPU% target (1..100)
	// for the scale-up trigger. Same semantics as AutoscaleTargetRPS
	// but the signal source is pkg/sched/instancestats.Reader (PR #205);
	// nil reader falls back to RPS-only mode (PR #169 never lands the
	// CPU path). Pro/Scale only; Free/Hobby return 403 CodePlanScaleUpNotAllowed.
	// Values outside [1, 100] return 422 CodeInvalidAutoscaleTargetCPUPct.
	AutoscaleTargetCPUPct *int `json:"autoscale_target_cpu_pct,omitempty"`
	// PublicAuth (issue #477 / ADR-079) is the per-app
	// public-URL auth configuration write shape. nil →
	// leave the column untouched (the apid path's
	// SetPublicAuth=false semantics). When present, Mode
	// is the closed enum {open, bearer, basic}; BasicUser
	// + BasicPass are PLAINTEXT at PATCH time — the apid
	// seal step encrypts them under the APP_BASIC_AUTH
	// secretbox namespace before persistence. Both
	// fields are required iff Mode='basic'. Plan-gated
	// upstream: Free + bearer/basic = 402
	// plan_public_auth_*_not_allowed (Free/Hobby + basic =
	// 402; Hobby + bearer = ok). Use
	// Client.SetAppPublicAuth for the common one-liner;
	// this field is exposed for callers that bundle
	// public_auth into a wider PATCH.
	PublicAuth *PublicAuthBlock `json:"public_auth,omitempty"`
}

// CreateAPIConsumerRequest creates a stable API consumer identity within an app.
type CreateAPIConsumerRequest struct {
	ExternalRef string `json:"external_ref"`
	Name        string `json:"name"`
}

// APIConsumerResponse is the public representation of an API consumer.
type APIConsumerResponse struct {
	ID          string     `json:"id"`
	AppID       string     `json:"app_id"`
	ExternalRef string     `json:"external_ref"`
	Name        string     `json:"name"`
	Status      string     `json:"status"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
}

// CreateConsumerKeyRequest creates a credential for an API consumer.
type CreateConsumerKeyRequest struct {
	Name      string     `json:"name"`
	Scopes    []string   `json:"scopes"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// ConsumerKeyResponse is the public representation of a consumer key. Key is
// populated only in the response that creates it.
type ConsumerKeyResponse struct {
	ID         string     `json:"id"`
	ConsumerID string     `json:"consumer_id,omitempty"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	Scopes     []string   `json:"scopes"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	Key        string     `json:"key,omitempty"`
}

// APIConsumerListResponse wraps the consumers for an app.
type APIConsumerListResponse struct {
	Consumers []APIConsumerResponse `json:"consumers"`
}

// ConsumerKeyListResponse wraps the keys for a consumer.
type ConsumerKeyListResponse struct {
	Keys []ConsumerKeyResponse `json:"keys"`
}

// APIConsumerUsageBucketResponse is one durable UTC minute of consumer usage.
type APIConsumerUsageBucketResponse struct {
	WindowStart   time.Time `json:"window_start"`
	RequestCount  int64     `json:"request_count"`
	ErrorCount    int64     `json:"error_count"`
	BillableUnits int64     `json:"billable_units"`
}

// APIConsumerUsageResponse is the durable usage projection for one consumer.
type APIConsumerUsageResponse struct {
	ConsumerID    string                           `json:"consumer_id"`
	PeriodStart   time.Time                        `json:"period_start"`
	PeriodEnd     time.Time                        `json:"period_end"`
	RequestCount  int64                            `json:"request_count"`
	ErrorCount    int64                            `json:"error_count"`
	BillableUnits int64                            `json:"billable_units"`
	Buckets       []APIConsumerUsageBucketResponse `json:"buckets"`
	AsOf          string                           `json:"as_of"`
}

// CreateAPIConsumerRateCardRequest creates an immutable request price for an app.
type CreateAPIConsumerRateCardRequest struct {
	Currency               string     `json:"currency"`
	PriceMillicentsPerUnit int64      `json:"price_millicents_per_unit"`
	EffectiveFrom          *time.Time `json:"effective_from,omitempty"`
}

// APIConsumerRateCardResponse is one versioned request price.
type APIConsumerRateCardResponse struct {
	ID                     string    `json:"id"`
	AppID                  string    `json:"app_id"`
	Currency               string    `json:"currency"`
	Unit                   string    `json:"unit"`
	PriceMillicentsPerUnit int64     `json:"price_millicents_per_unit"`
	EffectiveFrom          time.Time `json:"effective_from"`
	CreatedAt              time.Time `json:"created_at"`
}

// APIConsumerRateCardListResponse wraps an app's versioned request prices.
type APIConsumerRateCardListResponse struct {
	RateCards []APIConsumerRateCardResponse `json:"rate_cards"`
}

// APIConsumerUsageQuoteBucketResponse is one priced usage segment.
type APIConsumerUsageQuoteBucketResponse struct {
	WindowStart            time.Time `json:"window_start"`
	BillableUnits          int64     `json:"billable_units"`
	RateCardID             string    `json:"rate_card_id,omitempty"`
	Currency               string    `json:"currency,omitempty"`
	PriceMillicentsPerUnit int64     `json:"price_millicents_per_unit,omitempty"`
	AmountMillicents       int64     `json:"amount_millicents"`
}

// APIConsumerUsageQuoteResponse is a usage estimate under the app's rate cards.
type APIConsumerUsageQuoteResponse struct {
	ConsumerID       string                                `json:"consumer_id"`
	PeriodStart      time.Time                             `json:"period_start"`
	PeriodEnd        time.Time                             `json:"period_end"`
	Currency         string                                `json:"currency,omitempty"`
	BillableUnits    int64                                 `json:"billable_units"`
	UnpricedUnits    int64                                 `json:"unpriced_units"`
	AmountMillicents int64                                 `json:"amount_millicents"`
	Priced           bool                                  `json:"priced"`
	Buckets          []APIConsumerUsageQuoteBucketResponse `json:"buckets"`
	AsOf             string                                `json:"as_of"`
}

// CreateAPIConsumerUsageStatementRequest snapshots an explicit period.
type CreateAPIConsumerUsageStatementRequest struct {
	PeriodStart *time.Time `json:"period_start"`
	PeriodEnd   *time.Time `json:"period_end"`
}

// APIConsumerUsageStatementBucketResponse is one durable statement bucket.
type APIConsumerUsageStatementBucketResponse struct {
	WindowStart            time.Time `json:"window_start"`
	BillableUnits          int64     `json:"billable_units"`
	RateCardID             string    `json:"rate_card_id,omitempty"`
	Currency               string    `json:"currency,omitempty"`
	PriceMillicentsPerUnit int64     `json:"price_millicents_per_unit,omitempty"`
	AmountMillicents       int64     `json:"amount_millicents"`
}

// APIConsumerUsageStatementResponse is an immutable usage snapshot.
type APIConsumerUsageStatementResponse struct {
	ID               string                                    `json:"id"`
	ConsumerID       string                                    `json:"consumer_id"`
	PeriodStart      time.Time                                 `json:"period_start"`
	PeriodEnd        time.Time                                 `json:"period_end"`
	Status           string                                    `json:"status"`
	Currency         string                                    `json:"currency,omitempty"`
	BillableUnits    int64                                     `json:"billable_units"`
	UnpricedUnits    int64                                     `json:"unpriced_units"`
	AmountMillicents int64                                     `json:"amount_millicents"`
	Priced           bool                                      `json:"priced"`
	Buckets          []APIConsumerUsageStatementBucketResponse `json:"buckets"`
	AsOf             string                                    `json:"as_of"`
	CreatedAt        time.Time                                 `json:"created_at"`
	FinalizedAt      *time.Time                                `json:"finalized_at,omitempty"`
}

// APIConsumerUsageStatementListResponse wraps durable statements.
type APIConsumerUsageStatementListResponse struct {
	Statements []APIConsumerUsageStatementResponse `json:"statements"`
}

// ClaimAPIConsumerUsageStatementRequest records the customer's external
// invoice reference for a finalized statement.
type ClaimAPIConsumerUsageStatementRequest struct {
	ExternalInvoiceID string `json:"external_invoice_id"`
}

// APIConsumerUsageStatementHandoffResponse is the immutable invoice-handoff
// receipt for a finalized statement.
type APIConsumerUsageStatementHandoffResponse struct {
	ID                string    `json:"id"`
	StatementID       string    `json:"statement_id"`
	ExternalInvoiceID string    `json:"external_invoice_id"`
	Currency          string    `json:"currency,omitempty"`
	AmountMillicents  int64     `json:"amount_millicents"`
	CreatedAt         time.Time `json:"created_at"`
}

// RenameAppRequest is the body of POST /v1/apps/{slug}/rename (issue #63).
// Validated server-side via the same validSlug regex used at CreateApp
// time; rejected on conflict with 409 CodeAppRenameFailed when another
// live app already holds NewSlug.
type RenameAppRequest struct {
	NewSlug string `json:"new_slug"`
}

// AppEffectiveLimits is the effective resource and request envelope for an app.
type AppEffectiveLimits struct {
	MemoryLimitMB          int   `json:"memory_limit_mb"`
	PlanMemoryMaxMB        int   `json:"plan_memory_max_mb"`
	EphemeralDiskMaxMB     int   `json:"ephemeral_disk_max_mb"`
	GuestVCPUs             int   `json:"guest_vcpus"`
	CPULimitMillicores     int   `json:"cpu_limit_millicores"`
	PlanCPUMaxMillicores   int   `json:"plan_cpu_max_millicores"`
	CPUWeight              int   `json:"cpu_weight"`
	MaxInstances           int   `json:"max_instances"`
	ConcurrencyPerInstance int   `json:"concurrency_per_instance"`
	ConcurrencyQueueDepth  int   `json:"concurrency_queue_depth"`
	ConcurrencyQueueWaitMS int64 `json:"concurrency_queue_wait_ms"`
	AppRequestRateRPS      int   `json:"app_request_rate_rps"`
	AppRequestBurst        int   `json:"app_request_burst"`
	AccountRequestRateRPM  int   `json:"account_request_rate_rpm"`
	RequestBudgetMS        int64 `json:"request_budget_ms"`
	RequestBudgetMaxMS     int64 `json:"request_budget_max_ms"`
	ResponseWriteTimeoutS  int64 `json:"response_write_timeout_s"`
	RequestBodyMaxBytes    int64 `json:"request_body_max_bytes"`
}

type AppConfiguredResources struct {
	MemoryMB      int `json:"memory_mb"`
	CPUMillicores int `json:"cpu_millicores"`
}

type AppServiceBinding struct {
	Binding string `json:"binding"`
	Service string `json:"service"`
}

type ServiceReliabilityPolicy struct {
	TimeoutMS          int  `json:"timeout_ms,omitempty"`
	MaxAttempts        int  `json:"max_attempts,omitempty"`
	MinRemainingMS     int  `json:"min_remaining_ms,omitempty"`
	RetryBudgetPercent int  `json:"retry_budget_percent,omitempty"`
	AllowNonIdempotent bool `json:"allow_non_idempotent,omitempty"`
}

// ServiceBindingTransport selects the canonical injected service URL scheme.
// HTTPS does not by itself enforce HTTPS-only access.
type ServiceBindingTransport string

const (
	ServiceBindingTransportHTTP  ServiceBindingTransport = "http"
	ServiceBindingTransportHTTPS ServiceBindingTransport = "https"
)

// ServiceCallScope grants methods and decoded path prefixes to a caller.
// Prefixes match themselves and slash-delimited descendants; "*" permits all methods.
type ServiceCallScope struct {
	Methods      []string `json:"methods" yaml:"methods"`
	PathPrefixes []string `json:"path_prefixes" yaml:"path_prefixes"`
}

// ServiceCallerScopes maps logical caller names to grants. An empty map denies all.
type ServiceCallerScopes map[string]ServiceCallScope

type ServiceBindingPolicy string

const (
	ServiceBindingPolicyAccount  ServiceBindingPolicy = "account"
	ServiceBindingPolicyDeclared ServiceBindingPolicy = "declared"
	ServiceBindingPolicyProject  ServiceBindingPolicy = "project"
)

type PreviewServiceCallsPolicy string

const (
	PreviewServiceCallsAllow PreviewServiceCallsPolicy = "allow"
	PreviewServiceCallsDeny  PreviewServiceCallsPolicy = "deny"
)

// AppResponse is an app as returned by the API.
// RepoResponse is one repository visible to the account's GitHub App
// installation. Installation credentials are never returned.
type RepoResponse struct {
	ID            int64  `json:"id"`
	FullName      string `json:"full_name"`
	DefaultBranch string `json:"default_branch"`
	Private       bool   `json:"private"`
}

type AppResponse struct {
	ServiceBindingFingerprint string `json:"service_binding_fingerprint,omitempty"`
	ID                        string `json:"id"`
	Slug                      string `json:"slug"`
	Type                      string `json:"type"`
	Visibility                string `json:"visibility"`
	Runtime                   string `json:"runtime,omitempty"`
	RAMMB                     int    `json:"ram_mb"`
	VCPU                      int    `json:"vcpu"`
	CPUMillicores             int    `json:"cpu_millicores"`
	ResourceProfile           string `json:"resource_profile,omitempty"`
	MaxConcurrency            int    `json:"max_concurrency"`
	// ConcurrencyPerVMBound (issue #559) is the platform-advertised
	// per-VM concurrency cap for the customer's plan. Distinct from
	// MaxConcurrency (the per-app instance cap, spec §6.2-1) — this
	// is per-VM. Free 4, Hobby 5, Pro 25, Scale 80. Surfaced so
	// dashboards / CLI can show "what's the bound for one VM on
	// this plan" without the customer reading limits.go. Concurrency
	// above 1 is the customer's runner/process responsibility — see
	// spec §4.9 for the per-runtime concurrency model (Node
	// single-event-loop, Python asyncio, Go net/http are
	// concurrency-safe; sync subprocess-per-request handlers are
	// not).
	ConcurrencyPerVMBound int                    `json:"concurrency_per_vm"`
	EffectiveLimits       AppEffectiveLimits     `json:"effective_limits"`
	ConfiguredResources   AppConfiguredResources `json:"configured_resources"`
	// RequireAuthn (issue #560) is the per-deployment token-
	// gate flag. When true, every incoming request to this
	// app must carry a valid `Authorization: Bearer <token>`
	// header whose key belongs to the app's owning account
	// (cross-account tokens receive 403 insufficient_scope
	// at gatewayd-internal). Pro/Scale only — Free/Hobby
	// PATCH-true is rejected with 403
	// plan_require_authn_not_allowed at apid. Default false
	// at create-time (preserves the existing
	// public-by-default behaviour). Surfaced so the dashboard
	// can render a "Token-gated" badge without a second
	// round-trip; the SDK's WithToken() helper (client.go:110)
	// already injects the bearer header on every request,
	// so a customer calling CreateApp with RequireAuthn=true
	// on the CLI just needs the token set on the client.
	RequireAuthn bool `json:"require_authn"`
	// SessionAffinity enables best-effort cookie-based routing to the same
	// healthy instance while it remains available. It is disabled by default.
	SessionAffinity bool `json:"session_affinity"`
	// ConsumerAuthMode is the app's end-customer credential policy:
	// "optional" accepts anonymous requests and "required" mandates
	// a valid consumer key.
	ConsumerAuthMode       string `json:"consumer_auth_mode"`
	PlatformTenantRequired bool   `json:"platform_tenant_required"`
	// PublicAuth (issue #477 / ADR-079) is the per-app
	// public-URL auth configuration. Mode is the closed
	// enum {open, bearer, basic}; HasBasicCreds is true
	// iff the row carries a sealed APP_BASIC_AUTH blob.
	// The plaintext basic_user / basic_pass are NEVER
	// returned on this surface — the apid redaction
	// posture is a load-bearing invariant (see
	// ADR-079 §Decision "re-redaction invariant"). To
	// rotate credentials, the customer PATCHes a fresh
	// public_auth block.
	PublicAuth   *PublicAuthStatus `json:"public_auth,omitempty"`
	IdleTimeoutS int               `json:"idle_timeout_s,omitempty"`
	// MinInstances is the per-app cold-wake floor (ux_spec §6.5).
	// 0 => scale to zero; >0 => keep N warm. Pro/Scale only.
	MinInstances     int             `json:"min_instances"`
	Status           string          `json:"status"`
	URL              string          `json:"url"`
	PreviewOfSlug    string          `json:"preview_of_slug,omitempty"`
	PreviewPRNumber  int             `json:"preview_pr_number,omitempty"`
	PreviewPRState   string          `json:"preview_pr_state,omitempty"`
	PreviewExpiresAt *time.Time      `json:"preview_expires_at,omitempty"`
	RetryPolicy      *RetryPolicyDTO `json:"retry_policy,omitempty"`
	// Manifest is the runner-scaffold payload (env, healthz path,
	// entrypoint). Surfaced so the dashboard's app detail page can
	// show the function handler + env without a separate round-trip.
	// The DTO reuses the existing api.AppManifest (defined in
	// appmanifest.go) so the wire shape stays a single source of truth.
	Manifest AppManifest `json:"manifest"`
	// ServiceBindings are repository-declared discovery edges. They do not
	// change authorization under the account policy and become the outbound
	// allowlist under the declared policy.
	ServiceBindings    []AppServiceBinding                 `json:"service_bindings,omitempty"`
	ServiceReliability map[string]ServiceReliabilityPolicy `json:"service_reliability,omitempty"`
	// Nil caller policies are unrestricted; non-nil empty policies deny all.
	AllowedServiceCallers    *[]string               `json:"allowed_service_callers,omitempty"`
	AllowedServiceCallScopes *ServiceCallerScopes    `json:"allowed_service_call_scopes,omitempty"`
	ServiceBindingTransport  ServiceBindingTransport `json:"service_binding_transport,omitempty"`
	// ServiceBindingPolicy is the caller-side internal-service authorization policy.
	ServiceBindingPolicy      ServiceBindingPolicy      `json:"service_binding_policy,omitempty"`
	PreviewServiceCallsPolicy PreviewServiceCallsPolicy `json:"preview_service_calls_policy,omitempty"`
	// EgressAllowlist (ADR-031 + ADR-032, tier-2 of the network
	// roadmap) is the per-app outbound CIDR allowlist. Each entry
	// is the canonical CIDR string form: v4 ("1.2.3.0/24") or v6
	// ("2001:db8::/32"). The v4-mapped v6 form ("::ffff:1.2.3.0/120")
	// is silently rewritten to its v4 form at PATCH time by
	// validateUpdateApp, so the read-back never carries a
	// "::ffff:" prefix. Materialised as `[]` (never `null`) at
	// the conversion boundary (cmd/apid/handlers.go::appResponse)
	// so Free / Hobby and pre-PATCH apps always have a predictable
	// JSON shape — the per-netns renderer treats the empty list as
	// "no allowlist rule" (the chain falls back to default-accept).
	// The list is first-seen-wins-dedup'd at write time; the read
	// order matches insertion order. NOT in `required:` because the
	// empty-slice case is the contract.
	EgressAllowlist []string `json:"egress_allowlist"`
	// OnlyAllowDeclaredRoutes reports whether the gateway rejects paths that
	// are absent from the app's declared OpenAPI/route contract.
	OnlyAllowDeclaredRoutes bool            `json:"only_allow_declared_routes"`
	DeclaredRoutes          []DeclaredRoute `json:"declared_routes,omitempty"`
	// AutoscaleTargetRPS / AutoscaleTargetCPUPct are the per-app
	// reactive scale-up targets (issue #169 / #172 / pkg/sched/scaleup).
	// Each is 0 when unset ("disabled") and > 0 when configured.
	// Surfaces on GET /v1/apps/{slug} so dashboards can show the
	// current target. Plan-gated upstream.
	AutoscaleTargetRPS    int `json:"autoscale_target_rps"`
	AutoscaleTargetCPUPct int `json:"autoscale_target_cpu_pct"`
	// EvictionPriority (issue #475) is the per-app eviction tier
	// classification. 'best_effort' (default for every pre-#475
	// row, applied by the column DEFAULT at migration time) keeps
	// the historical LRU-by-last_request_at reaper behaviour;
	// 'reserved' (Hobby+ only, per-account cap enforced) protects
	// the app from cross-account RAM-pressure eviction.
	EvictionPriority string `json:"eviction_priority"`
	// OverflowNode (Tier A10 / ADR-088) is the resolved UUID of
	// the customer's per-app preferred spill target for the
	// pressure-rebalance path (pkg/sched/engine.RebalancePressuredApps).
	// nil when no preference is set — the engine falls back to
	// the A9 first-peer-with-headroom path. The wire is a UUID
	// string (the server resolved the customer-supplied
	// compute_nodes.name at create / PATCH time, so the value
	// on this surface is unambiguous across operator-deployed
	// fleets).
	OverflowNode *string `json:"overflow_node,omitempty"`
}

// DeclaredRoute is an explicit pre-wake route declaration.
type DeclaredRoute struct {
	Path    string   `json:"path"`
	Methods []string `json:"methods"`
}

// CreateDeploymentRequest ships a version (JSON variant; the multipart
// variant is used for tarball/dockerfile deploys). TrafficPercent is
// the canary weight (issue #556 PR-A); nil = server default 100,
// explicit 0..100 = opt into split (Pro/Scale only).
type CreateDeploymentRequest struct {
	Image          string `json:"image,omitempty"` // registry.gregale.dev/...@sha256:...
	TrafficPercent *int   `json:"traffic_percent,omitempty"`
}

// StartupProbeFailure is an observed, unsuccessful HTTP startup probe.
type StartupProbeFailure struct {
	Method     string `json:"method"`
	Path       string `json:"path"`
	HTTPStatus int    `json:"http_status"`
}

// DeploymentFailureEvidence describes the failed stage and currently serving releases.
type DeploymentFailureEvidence struct {
	Stage string `json:"stage,omitempty"`
	// Nil means traffic could not be read. An empty list means no release was serving.
	ServingReleases *[]DeploymentServingRelease `json:"serving_releases,omitempty"`
}

type DeploymentServingRelease struct {
	DeploymentID   string `json:"deployment_id"`
	Revision       int    `json:"revision,omitempty"`
	TrafficPercent int    `json:"traffic_percent"`
}

// DeploymentResponse is a deployment as returned by the API.
type DeploymentResponse struct {
	StartupProbeFailure *StartupProbeFailure       `json:"startup_probe_failure,omitempty"`
	FailureEvidence     *DeploymentFailureEvidence `json:"failure_evidence,omitempty"`

	DurableEntityValidator *DurableEntityValidatorDeploymentInfo `json:"durable_entity_validator,omitempty"`
	ID                     string                                `json:"id"`
	AppID                  string                                `json:"app_id"`
	BuildID                string                                `json:"build_id,omitempty"`
	ImageDigest            string                                `json:"image_digest"`
	Kind                   string                                `json:"kind"`
	Status                 string                                `json:"status"`
	Error                  string                                `json:"error,omitempty"`
	// ErrorCode carries the RFC 7807 code ADR-021 lifted from the
	// puller-side sentinels (image_not_found / image_egress_denied /
	// image_manifest_invalid). Empty for every deployment created
	// before migrations/00021 OR that is not in a failure state —
	// api/state.SerializeDeployment knows the column is a string and
	// that "" is the canonical empty value, so the dashboard /
	// programmatic consumer can branch on ErrorCode != "".
	ErrorCode string `json:"error_code,omitempty"`
	// ErrorHint / ErrorWhy / ErrorFix are the customer-facing
	// explanation prose (spec §6.4 amendment 1) stamped alongside
	// ErrorCode. Mirrors the wire-side Problem.Hint / Why / Fix
	// fields so third-party Go SDK consumers see the same 3-5 line
	// shape that the deploy-time Problem emits. Empty for
	// deployments created before migrations/00290 OR that are not
	// in a failure state — callers branch on the same
	// ErrorCode != "" test and render the four together.
	ErrorHint string `json:"error_hint,omitempty"`
	ErrorWhy  string `json:"error_why,omitempty"`
	ErrorFix  string `json:"error_fix,omitempty"`
	// ErrorRelevantLogs is the last N log lines that explain the
	// failure, surfaced inline when the deployment row carries
	// them. Capped at 20 entries × 512 bytes each (CLI tripwire;
	// see pkg/whycopy.Render for the catalogue row).
	ErrorRelevantLogs []LogExcerpt `json:"error_relevant_logs,omitempty"`
	CreatedAt         string       `json:"created_at"`
	// HostingReceipt is the non-secret deployment evidence captured after
	// readiness. Raw JSON keeps the Go SDK forward-compatible with receipt
	// schema additions.
	HostingReceipt        json.RawMessage                `json:"hosting_receipt,omitempty"`
	SourceRoot            string                         `json:"source_root,omitempty"`
	TrafficPercent        int                            `json:"traffic_percent,omitempty"`
	RolloutState          string                         `json:"rollout_state,omitempty"`
	CanaryStep            int                            `json:"canary_step,omitempty"`
	CanaryTotalSteps      int                            `json:"canary_total_steps,omitempty"`
	RolloutStartedAt      *time.Time                     `json:"rollout_started_at,omitempty"`
	RolloutCompletedAt    *time.Time                     `json:"rollout_completed_at,omitempty"`
	PromotedAt            *time.Time                     `json:"promoted_at,omitempty"`
	RolloutAbortedAt      *time.Time                     `json:"rollout_aborted_at,omitempty"`
	RolloutAbortedReason  string                         `json:"rollout_aborted_reason,omitempty"`
	RollbackOperation     *RollbackOperation             `json:"rollback_operation,omitempty"`
	ServiceRolloutHandoff *ServiceRolloutHandoffResponse `json:"service_rollout_handoff,omitempty"`
}

// UpdateDeploymentTrafficRequest is the body for
// PATCH /v1/deployments/{id}/traffic (issue #556 PR-A). Required
// field — handler rejects an absent body at 400 before the plan
// gate (403) and range check (422).
type UpdateDeploymentTrafficRequest struct {
	TrafficPercent int `json:"traffic_percent"`
}

// AccountResponse is the whoami payload. Limits is the plan's
// quota/limit table (RAM MB, max concurrency, included GB-h,
// deployed-app cap) so the dashboard /account page can show
// "you have X of Y apps" without a second round trip. UsageGBHours
// is the roll-up for the current month (caller-aggregated from
// Store.UsageByHour in apid; included here so the dashboard can
// render the meter in one fetch).
type AccountResponse struct {
	ID                string        `json:"id"`
	Email             string        `json:"email"`
	Plan              string        `json:"plan"`
	Status            string        `json:"status"`
	Limits            AccountLimits `json:"limits"`
	UsageGBHours      float64       `json:"usage_gb_hours"`
	AppCount          int           `json:"app_count"`
	DeveloperAppCount int           `json:"developer_app_count"`
	GitHubInstall     string        `json:"github_install_id,omitempty"`
	PlanChangeStatus  string        `json:"plan_change_status,omitempty"`
	RequestedPlan     string        `json:"requested_plan,omitempty"`
	EffectiveAt       *time.Time    `json:"effective_at,omitempty"`
}

// CapabilityStatus is a customer-visible capability with the account plan
// entitlement and runtime gate resolved by the API.
type CapabilityStatus struct {
	Key         string   `json:"key"`
	Name        string   `json:"name"`
	Category    string   `json:"category"`
	Description string   `json:"description"`
	Maturity    string   `json:"maturity"`
	Plans       []string `json:"plans"`
	DocsURL     string   `json:"docs_url"`
	Acceptance  string   `json:"acceptance"`
	Enabled     bool     `json:"enabled"`
	// Optional explanations are omitted for enabled capabilities and may be
	// absent when communicating with older servers.
	UnavailableReason string `json:"unavailable_reason,omitempty"`
	UnavailableDetail string `json:"unavailable_detail,omitempty"`
}

// CapabilitiesResponse is the account-scoped capability registry returned by
// GET /v1/capabilities.
type CapabilitiesResponse struct {
	// ConditionalParking reports support on the serving control plane; omission means unsupported.
	ConditionalParking bool               `json:"conditional_parking"`
	RegistryVersion    int                `json:"registry_version"`
	Plan               string             `json:"plan"`
	Capabilities       []CapabilityStatus `json:"capabilities"`
	// HiddenCapabilities are the capabilities whose platform flag is off for
	// this account; omitted when nothing is hidden and by older servers.
	HiddenCapabilities []string `json:"hidden_capabilities,omitempty"`
}

// AccountLimits is the read-only copy of api.Limits that survives
// serialization. Stripped of fields the dashboard doesn't need
// (eg. internal ops); mirror pkg/api/limits.go for the wiring.
type AccountLimits struct {
	Plan               string `json:"plan"`
	RAMMB              int    `json:"ram_mb"`
	VCPU               int    `json:"vcpu"`
	MaxConcurrency     int    `json:"max_concurrency"`
	DeployedApps       int    `json:"deployed_apps"`
	DeveloperApps      int    `json:"developer_apps"`
	IncludedGBHours    int64  `json:"included_gb_hours"`
	AppLayerMaxMB      int    `json:"app_layer_max_mb"`
	EphemeralDiskMaxMB int    `json:"ephemeral_disk_max_mb"`
}

// APIKeyResponse is an API key returned to the customer. The plaintext
// appears ONLY on creation (POST /v1/keys), never on GET — only the prefix
// + label + scopes + last_used_at + id are returned thereafter. Scopes is
// the explicit permission set attached to the key (e.g. ["admin"],
// ["apps:read", "deploy:write"]); see ADR-034 rev2.
type APIKeyResponse struct {
	ID         string   `json:"id"`
	Prefix     string   `json:"prefix"` // "fp_live_abc12345…" (first 16 chars)
	Label      string   `json:"label,omitempty"`
	Scopes     []string `json:"scopes"`
	LastUsedAt string   `json:"last_used_at,omitempty"`
	CreatedAt  string   `json:"created_at"`
	// Plaintext appears ONLY on the create response, never persisted.
	Plaintext string `json:"plaintext,omitempty"`
}

// CreateKeyRequest is the body of POST /v1/keys. Label is optional
// (max 100 chars per spec); empty label is allowed and renders as
// `{}` so the server's optional-field handling stays in scope. Scopes
// is the requested permission set; the server validates each entry
// against the closed vocabulary (admin, apps:read, deploy:write,
// secrets:read, secrets:write, usage:read) and defaults to
// ["admin"] when omitted so existing callers keep full access. See
// ADR-034 rev2.
type CreateKeyRequest struct {
	Label  string   `json:"label,omitempty"`
	Scopes []string `json:"scopes,omitempty"`
}

// CustomDomainResponse is a custom domain's wire shape. VerifiedAt is the
// zero time on unverified rows; the verifier goroutine polls DNS and updates
// it (spec §7).
type CustomDomainResponse struct {
	Domain         string `json:"domain"`
	AppID          string `json:"app_id"`
	Environment    string `json:"environment,omitempty"`
	ChallengeToken string `json:"challenge_token,omitempty"`
	Verified       bool   `json:"verified"`
	VerifiedAt     string `json:"verified_at,omitempty"`
	TXTRecord      string `json:"txt_record,omitempty"` // convenience for the customer
	// DNSRecords lists the records to publish (ADR-520): the TXT ownership
	// proof, the routing CNAME, and A/AAAA alternatives for a zone apex.
	DNSRecords []DNSRecordInstruction `json:"dns_records,omitempty"`
}

// DNSRecordInstruction is one DNS record a customer publishes for a custom
// domain. Purpose is "verification" or "routing"; Alternative marks an A/AAAA
// record that replaces the CNAME where a CNAME is not allowed.
type DNSRecordInstruction struct {
	Type        string `json:"type"`
	Name        string `json:"name"`
	Value       string `json:"value"`
	Purpose     string `json:"purpose"`
	Alternative bool   `json:"alternative,omitempty"`
}

// CreateCustomDomainRequest accepts a domain to bind.
type CreateCustomDomainRequest struct {
	Domain      string `json:"domain"`
	AppID       string `json:"app_id"`
	Environment string `json:"environment,omitempty"`
}

// DomainDoctorReport (ADR-120) is the wire shape for
// GET /v1/domains/{domain}/doctor. Five Render-style check
// lines (dns_record / points_to_gregale / tls_certificate /
// caa_permits / ipv6_conflict) plus the durable row's app_id
// and observed_at. Stale=true means the cached observation
// row was older than FAAS_DOMAIN_DOCTOR_TTL_SECONDS (default
// 300) when the handler ran a synchronous re-probe.
type DomainDoctorReport struct {
	Domain     string              `json:"domain"`
	AppID      string              `json:"app_id"`
	Stale      bool                `json:"stale,omitempty"`
	ObservedAt string              `json:"observed_at"`
	Healthy    bool                `json:"healthy"`
	Checks     []DomainDoctorCheck `json:"checks"`
}

// DomainDoctorCheck is one row of the doctor report. Stable
// Name tokens (dns_record / points_to_gregale /
// tls_certificate / caa_permits / ipv6_conflict) so the CLI
// can filter by name without parsing the human Detail field.
// Remediation is the exact record to change when Status is
// fail — the load-bearing field for the activation drop-off.
type DomainDoctorCheck struct {
	Name        string `json:"name"`
	Status      string `json:"status"`
	Detail      string `json:"detail"`
	Observed    string `json:"observed,omitempty"`
	Remediation string `json:"remediation,omitempty"`
	CheckedAt   string `json:"checked_at,omitempty"`
}

// CronResponse mirrors the crons table. Kind selects an HTTP-path
// schedule or a deployment-attached command schedule. LastFiredAt
// is the most recent fire stamp schedd wrote.
type CronResponse struct {
	SchedulePolicy      *SchedulePolicy `json:"schedule_policy,omitempty"`
	FailureRules        *FailureRules   `json:"failure_rules,omitempty"`
	ID                  string          `json:"id"`
	AppID               string          `json:"app_id"`
	Kind                string          `json:"kind"`
	Schedule            string          `json:"schedule"`
	Path                string          `json:"path,omitempty"`
	Command             []string        `json:"command,omitempty"`
	CommandShell        bool            `json:"command_shell,omitempty"`
	TimeoutSeconds      int             `json:"timeout_seconds,omitempty"`
	MaxOutputBytes      int             `json:"max_output_bytes,omitempty"`
	RetryMax            int             `json:"retry_max,omitempty"`
	RetryBackoffSeconds int             `json:"retry_backoff_seconds,omitempty"`
	Enabled             bool            `json:"enabled"`
	SuspendedReason     string          `json:"suspended_reason,omitempty"`
	Timezone            string          `json:"timezone"`
	SkipIfRunning       bool            `json:"skip_if_running"`
	CreatedAt           string          `json:"created_at"`
	LastFiredAt         string          `json:"last_fired_at,omitempty"`
}

// CreateCronRequest creates a scheduled HTTP request or deployment command.
type CreateCronRequest struct {
	SchedulePolicy      *SchedulePolicy `json:"schedule_policy,omitempty"`
	FailureRules        *FailureRules   `json:"failure_rules,omitempty"`
	AppID               string          `json:"app_id"`
	Schedule            string          `json:"schedule"`
	Path                string          `json:"path,omitempty"`
	Command             []string        `json:"command,omitempty"`
	CommandShell        bool            `json:"command_shell,omitempty"`
	TimeoutSeconds      int             `json:"timeout_seconds,omitempty"`
	MaxOutputBytes      int             `json:"max_output_bytes,omitempty"`
	RetryMax            int             `json:"retry_max,omitempty"`
	RetryBackoffSeconds int             `json:"retry_backoff_seconds,omitempty"`
	Enabled             *bool           `json:"enabled,omitempty"`
	Timezone            string          `json:"timezone,omitempty"`
	SkipIfRunning       *bool           `json:"skip_if_running,omitempty"`
}

// UpdateCronRequest is a partial update.
type UpdateCronRequest struct {
	SchedulePolicy      *SchedulePolicy `json:"schedule_policy,omitempty"`
	FailureRules        *FailureRules   `json:"failure_rules,omitempty"`
	Schedule            *string         `json:"schedule,omitempty"`
	Path                *string         `json:"path,omitempty"`
	Enabled             *bool           `json:"enabled,omitempty"`
	Timezone            *string         `json:"timezone,omitempty"`
	SkipIfRunning       *bool           `json:"skip_if_running,omitempty"`
	RetryMax            *int            `json:"retry_max,omitempty"`
	RetryBackoffSeconds *int            `json:"retry_backoff_seconds,omitempty"`
	// ClearSchedulePolicy and ClearFailureRules remove them from the cron.
	ClearSchedulePolicy bool `json:"clear_schedule_policy,omitempty"`
	ClearFailureRules   bool `json:"clear_failure_rules,omitempty"`
}

// SchedulePolicy controls overlap and missed-run handling for recurring work.
type SchedulePolicy struct {
	Version              int    `json:"version"`
	Overlap              string `json:"overlap"`
	StartDeadlineSeconds int    `json:"start_deadline_seconds,omitempty"`
	MissedRuns           string `json:"missed_runs"`
}

// FailureRule maps explicit guest evidence to a retry or permanent partition failure.
type FailureRule struct {
	ExitCodes    []int    `json:"exit_codes,omitempty"`
	OutcomeCodes []string `json:"outcome_codes,omitempty"`
	Action       string   `json:"action"`
}

// FailureRules is the versioned classification policy for batch partitions.
type FailureRules struct {
	Version          int           `json:"version"`
	Rules            []FailureRule `json:"rules"`
	UnmatchedFailure string        `json:"unmatched_failure"`
	UncertainOutcome string        `json:"uncertain_outcome"`
}

// WorkDecision is the persisted classification for one execution result.
type WorkDecision struct {
	Classification string `json:"classification"`
	Action         string `json:"action"`
	Reason         string `json:"reason"`
	PolicyVersion  int    `json:"policy_version"`
}

// ScheduleOccurrenceResponse is the durable lifecycle view for one nominal schedule time.
type ScheduleOccurrenceResponse struct {
	ID                   string          `json:"id"`
	ScheduleRevision     int64           `json:"schedule_revision"`
	ScheduledFor         time.Time       `json:"scheduled_for"`
	StartDeadlineAt      *time.Time      `json:"start_deadline_at,omitempty"`
	SchedulePolicy       *SchedulePolicy `json:"schedule_policy"`
	Status               string          `json:"status"`
	Reason               string          `json:"reason,omitempty"`
	BlockingOccurrenceID string          `json:"blocking_occurrence_id,omitempty"`
	JobRunID             string          `json:"job_run_id,omitempty"`
	InvocationID         string          `json:"invocation_id,omitempty"`
	AppTaskID            string          `json:"app_task_id,omitempty"`
	StartedAt            *time.Time      `json:"started_at,omitempty"`
	FinishedAt           *time.Time      `json:"finished_at,omitempty"`
	CreatedAt            time.Time       `json:"created_at"`
}

// ListScheduleOccurrencesResponse is a cursor page of newest-first outcomes.
type ListScheduleOccurrencesResponse struct {
	Occurrences []ScheduleOccurrenceResponse `json:"occurrences"`
	Limit       int                          `json:"limit"`
	Before      string                       `json:"before,omitempty"`
	NextBefore  string                       `json:"next_before,omitempty"`
}

// CronRunOutcome classifies one cron run. Mirrors pkg/api.CronRunOutcome.
type CronRunOutcome string

const (
	CronRunSuccess    CronRunOutcome = "success"
	CronRunFailed     CronRunOutcome = "failed"
	CronRunTimeout    CronRunOutcome = "timeout"
	CronRunDeadLetter CronRunOutcome = "dead_letter"
	CronRunCancelled  CronRunOutcome = "cancelled"
	CronRunUncertain  CronRunOutcome = "uncertain"
	CronRunRunning    CronRunOutcome = "running"
)

// CronRun is one row of GET /v1/crons/{id}/runs. Branch on Outcome, never
// on Error.
type CronRun struct {
	ID          string         `json:"id"`
	StartedAt   time.Time      `json:"started_at"`
	CompletedAt *time.Time     `json:"completed_at,omitempty"`
	DurationMs  *int64         `json:"duration_ms,omitempty"`
	Outcome     CronRunOutcome `json:"outcome"`
	Attempts    int            `json:"attempts"`
	InstanceID  string         `json:"instance_id,omitempty"`
	TaskID      string         `json:"task_id,omitempty"`
	Error       string         `json:"error,omitempty"`
}

// ListCronRunsResponse is a newest-first page of cron runs.
type ListCronRunsResponse struct {
	Runs []CronRun `json:"runs"`
}

// FireCronResponse is the 202 body of POST /v1/crons/{id}/run.
type FireCronResponse struct {
	RequestID string `json:"request_id"`
	CronID    string `json:"cron_id"`
	Status    string `json:"status"`
}

// FireCronRequestResponse is a manual run's status. Timestamps are
// RFC3339Nano UTC strings; the optional fields are nil until set.
type FireCronRequestResponse struct {
	RequestID    string  `json:"request_id"`
	CronID       string  `json:"cron_id"`
	Status       string  `json:"status"`
	RequestedAt  string  `json:"requested_at"`
	FinishedAt   *string `json:"finished_at,omitempty"`
	InvocationID *string `json:"invocation_id,omitempty"`
	OperationID  *string `json:"operation_id,omitempty"`
	TaskID       *string `json:"task_id,omitempty"`
	Error        *string `json:"error,omitempty"`
	AccountID    string  `json:"account_id"`
}

// InstanceResponse is the read-only instance view (spec §4.2 / §6).
type InstanceResponse struct {
	ID            string `json:"id"`
	AppID         string `json:"app_id"`
	DeploymentID  string `json:"deployment_id"`
	State         string `json:"state"`
	HostIP        string `json:"host_ip,omitempty"`
	RAMMB         int    `json:"ram_mb"`
	StartedAt     string `json:"started_at,omitempty"`
	LastRequestAt string `json:"last_request_at,omitempty"`
	ParkedAt      string `json:"parked_at,omitempty"`
	// WakeID is the per-wake stable identifier minted by schedd at
	// CreateInstance time (UUIDv7). Distinct from `id` (the row PK):
	// one row can carry many WakeIDs over its lifetime as the app is
	// parked and re-woken. Surfaced on `faas ps` and the dashboard
	// detail page so operators can correlate the request that woke
	// the app against gateway logs and slog entries (which also
	// carry this field).
	WakeID string `json:"wake_id,omitempty"`
}

// UsageResponse is one app's monthly usage slice (spec §10).
type UsageResponse struct {
	AppID     string `json:"app_id"`
	MBSeconds int64  `json:"mb_seconds"`
	Requests  int64  `json:"requests"`
	// IncludedGBHours is the included quota for the account's plan at the
	// requested month; the CLI computes the overage from this and the rows.
	IncludedGBHours int64 `json:"included_gb_hours"`
}

// DeploymentListResponse is the page shape for GET /v1/deployments.
// Items is the page (in created_at DESC order); NextBefore is the
// cursor the caller should pass on the next request to page BACKWARDS
// (the dashboard's "older deploys" link). Empty NextBefore means the
// page is the end of the list.
//
// Cursor format: RFC3339Nano (matches state.Deployment.CreatedAt).
type DeploymentListResponse struct {
	Items      []DeploymentResponse `json:"items"`
	NextBefore string               `json:"next_before,omitempty"`
}

// SetDeploymentAliasRequest points a customer-managed name at one exact
// deployment belonging to the app.
type SetDeploymentAliasRequest struct {
	DeploymentID string `json:"deployment_id"`
}

// DeploymentAliasResponse is a named pointer to an immutable deployment.
type DeploymentAliasResponse struct {
	Name         string    `json:"name"`
	DeploymentID string    `json:"deployment_id"`
	Revision     int       `json:"revision"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// DeploymentAliasListResponse is the bounded per-app alias list shape.
type DeploymentAliasListResponse struct {
	Items []DeploymentAliasResponse `json:"items"`
}

// LatestDeploymentsByAppResponse is the account-scoped batch shape returned
// by GET /v1/deployments/latest-by-app.
type LatestDeploymentsByAppResponse struct {
	Items []DeploymentResponse `json:"items"`
}

// --- Dashboard auth (issue #165, ADR-032 PR #2) ----------------------------

// OAuthProvider is the issuer name used by the dashboard OAuth flows
// (the email/identity brokers). The set is intentionally closed — adding
// a new provider is a Store + handler + OpenAPI change, not a config
// flag. "google" and "github" are wired in PR #2.
type OAuthProvider string

const (
	OAuthProviderGoogle OAuthProvider = "google"
	OAuthProviderGitHub OAuthProvider = "github"
)

// PasswordLoginRequest is the body of POST /login. The email is the
// canonical handle (lowercase + trim — the handler runs the same
// canonicalisation the account-create path uses so an "alice@example.com
// vs ALICE@example.com" login pair collapses to one row). Password is
// the plaintext the client sent over TLS; the Argon2id verify is in
// pkg/auth.Verify and runs on the server only.
type PasswordLoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// PasswordLoginResponse is what POST /login (and POST /signup) return
// on success. The session cookie rides on the Set-Cookie header — the
// body deliberately carries NO api_key field. Pre-#165 (PR #1) the
// response minted a "web-console" key and returned it in the body; that
// was the takeover surface. The SDK path is the device-code CLI
// (MintCliAuthCode / ExchangeCliAuthCode), not a login-bundled key, so
// removing the field here doesn't break programmatic auth.
type PasswordLoginResponse struct {
	AccountID string `json:"account_id"`
	Plan      string `json:"plan"`
}

// PasswordSignupRequest is the body of POST /signup. Same shape as
// PasswordLoginRequest — we accept the same argon2id-shaped ciphertext
// at signup and re-verify at login, so the handler-side error
// equivalence ("wrong password" vs "no account" vs "weak password") is
// kept intact under the same JSON keys.
type PasswordSignupRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// ProgrammaticAuthResponse is the body for the JSON-only
// POST /v1/auth/{signup,login} pair (issue #311). Distinct from
// PasswordLoginResponse: this one carries the api_key payload so the
// bearer-key CLI can use the result without a dashboard round-trip.
//
// Email is echoed back so SDK callers can render "Logged in as
// <email>" without an extra Whoami round-trip. Mirrors pkg/api's
// ProgrammaticAuthResponse — drift fix tracked in PR #793
// (pre-existing from PR #786).
type ProgrammaticAuthResponse struct {
	AccountID string             `json:"account_id"`
	Email     string             `json:"email"`
	Plan      string             `json:"plan"`
	APIKey    ProgrammaticAPIKey `json:"api_key"`
}

// ProgrammaticAPIKey is the freshly minted API key returned on the
// first request. Plaintext is returned ONCE; the caller persists it.
type ProgrammaticAPIKey struct {
	Plaintext string `json:"plaintext"`
	Prefix    string `json:"prefix"`
	ID        string `json:"id"`
}

// MagicLinkSignupRequest is the body of POST /v1/auth/signup/magic-link.
// The email is optional — the handler accepts a missing or unparseable
// email and still returns 200 so the response cannot be used to
// enumerate accounts.
type MagicLinkSignupRequest struct {
	Email string `json:"email"`
}

// PasswordResetRequest is the body of POST /login/forgot. The email
// is optional — the same-shape internal handler is hit by the form
// page (no body) and the SDK (email in body). The handler always
// returns 200 with an identical body and identical timing whether or
// not the email exists, so the surface does not leak account presence.
type PasswordResetRequest struct {
	Email string `json:"email,omitempty"`
}

// PasswordResetConfirm is the body of POST /auth/reset. Token is the
// 32-byte value the email link carried (base64url-encoded, NOT the
// SHA-256 hash the server stored). NewPassword is the plaintext the
// user is opting into; the server Argon2id-encodes it server-side and
// runs ConsumeLoginToken atomically so a replay returns 410.
type PasswordResetConfirm struct {
	Token       string `json:"token"`
	NewPassword string `json:"new_password"`
}

// SetPasswordRequest is the body of POST /dashboard/account/set-password.
// Lets OAuth-only users opt into password login. Same shape as the
// reset-confirm NewPassword field — the handler runs auth
// (sessionAuth) before encoding, so this is an authenticated surface.
type SetPasswordRequest struct {
	Password  string `json:"password"`
	CSRFToken string `json:"csrf_token"`
	// CurrentPassword is required when the account already has a
	// password and the session carries no fresh step-up (ADR-140).
	// Ignored for OAuth-only accounts, which have nothing to verify.
	CurrentPassword string `json:"current_password,omitempty"`
}

// ExecutionUsageSummaryResponse is the account-level usage roll-up for
// disposable executions in one UTC calendar month.
type ExecutionUsageSummaryResponse struct {
	Runs         int64 `json:"runs"`
	WallTimeMS   int64 `json:"wall_time_ms"`
	CPUTimeMS    int64 `json:"cpu_time_ms"`
	PeakMemoryMB int64 `json:"peak_memory_mb"`
	OutputBytes  int64 `json:"output_bytes"`
	Succeeded    int64 `json:"succeeded"`
	Failed       int64 `json:"failed"`
	TimedOut     int64 `json:"timed_out"`
	OutOfMemory  int64 `json:"out_of_memory"`
	Cancelled    int64 `json:"cancelled"`
}

// UsageSummaryResponse is the roll-up for the current month (or any
// month passed as a query param). Used by the dashboard usage page so
// the customer sees a single number ("used X of Y GB-h, overage $Z")
// without having to sum rows.
//
// Overage math: anything above IncludedGBHours is billable at the
// overage rate in the financial model ($0.05/GB-h). Cents are integer.
type UsageSummaryResponse struct {
	Month           string                         `json:"month"`             // YYYY-MM
	UsedGBHours     float64                        `json:"used_gb_hours"`     // Σ mb_seconds / 3_600_000
	IncludedGBHours int64                          `json:"included_gb_hours"` // from plan limits
	OverageGBHours  float64                        `json:"overage_gb_hours"`  // max(0, used - included)
	OverageCents    int64                          `json:"overage_cents"`     // overage priced at $0.05/GB-h, in cents
	Executions      *ExecutionUsageSummaryResponse `json:"executions,omitempty"`
	// QuietPausedGBHours is quiet-paused time that was not billed; not part
	// of UsedGBHours. Zero until unbilled quiet pause reaches the account.
	QuietPausedGBHours float64 `json:"quiet_paused_gb_hours,omitempty"`
}

// AccountUsageResponse is the account-level usage projection. Optional
// service views are omitted when the corresponding service is not enabled.
type AccountUsageResponse struct {
	Month           string                        `json:"month"`
	Compute         UsageSummaryResponse          `json:"compute"`
	ObjectStorage   *ObjectStorageUsageResponse   `json:"object_storage,omitempty"`
	ManagedPostgres *ManagedPostgresUsageResponse `json:"managed_postgres,omitempty"`
}

type ObjectStoragePolicy struct {
	MaxAccountBytes          int64 `json:"max_account_bytes"`
	MaxBucketBytes           int64 `json:"max_bucket_bytes"`
	MaxAccountKeys           int64 `json:"max_account_keys"`
	MaxMonthlyCostMillicents int64 `json:"max_monthly_cost_millicents"`
	MaxMonthlyRequests       int64 `json:"max_monthly_requests"`
	MaxMonthlyEgressBytes    int64 `json:"max_monthly_egress_bytes"`
	MaxMonthlyAuthorizations int64 `json:"max_monthly_authorizations"`
	MaxReportAgeSeconds      int64 `json:"max_report_age_seconds"`
}

type ObjectStorageUsage struct {
	ObservedBytes   int64     `json:"observed_bytes"`
	CapacityBytes   int64     `json:"capacity_bytes"`
	CapacityKeys    int64     `json:"capacity_keys"`
	StoredByteHours int64     `json:"stored_byte_hours"`
	RequestCount    int64     `json:"request_count"`
	EgressBytes     int64     `json:"egress_bytes"`
	CostMillicents  int64     `json:"cost_millicents"`
	Authorizations  int64     `json:"authorizations"`
	Fresh           bool      `json:"fresh"`
	PeriodStart     time.Time `json:"period_start"`
}

type ObjectStorageCharge struct {
	Currency           string `json:"currency"`
	StorageMillicents  int64  `json:"storage_millicents"`
	RequestsMillicents int64  `json:"requests_millicents"`
	EgressMillicents   int64  `json:"egress_millicents"`
	TotalMillicents    int64  `json:"total_millicents"`
}

type ObjectStorageUsageResponse struct {
	Usage   ObjectStorageUsage   `json:"usage"`
	Policy  ObjectStoragePolicy  `json:"policy"`
	Charges *ObjectStorageCharge `json:"charges,omitempty"`
}

type ManagedPostgresUsageResponse struct {
	PeriodStart                 time.Time  `json:"period_start"`
	ObservedAt                  *time.Time `json:"observed_at,omitempty"`
	PolicyEnabled               bool       `json:"policy_enabled"`
	Fresh                       bool       `json:"fresh"`
	GuardrailState              string     `json:"guardrail_state"`
	ReadyDatabases              int        `json:"ready_databases"`
	DatabaseLimit               int        `json:"database_limit"`
	StorageLimitBytes           int64      `json:"storage_limit_bytes"`
	ComputeUnitSeconds          int64      `json:"compute_unit_seconds"`
	StorageByteSeconds          int64      `json:"storage_byte_seconds"`
	StorageByteSecondsLimit     int64      `json:"storage_byte_seconds_limit"`
	StorageByteSecondsRemaining int64      `json:"storage_byte_seconds_remaining"`
	HistoryByteSeconds          int64      `json:"history_byte_seconds"`
	EgressBytes                 int64      `json:"egress_bytes"`
	ComputeAllowanceUnitSeconds int64      `json:"compute_allowance_unit_seconds,omitempty"`
	ComputeCeilingUnitSeconds   int64      `json:"compute_ceiling_unit_seconds,omitempty"`
	ComputeCapState             string     `json:"compute_cap_state,omitempty"`
	OverageEnabled              bool       `json:"overage_enabled,omitempty"`
	ComputeSuspendedAt          *time.Time `json:"compute_suspended_at,omitempty"`
}

// ValidateAppConfig checks a requested app config against its plan caps (spec
// §4.2: validation before work). It returns the first violating *Problem, or nil.
// The deployed-app COUNT check is done in apid (it needs the store).
func ValidateAppConfig(l Limits, ramMB, maxConcurrency int) *Problem {
	if ramMB > l.RAMMB {
		return ErrPlanLimitRAM(l, ramMB)
	}
	if maxConcurrency > l.MaxConcurrency {
		return NewProblem(403, CodePlanLimitConcur,
			"Concurrency over plan limit",
			fmt.Sprintf("%s plan caps max_concurrency at %d; requested %d.", l.Plan, l.MaxConcurrency, maxConcurrency)).
			WithLimit(int64(l.MaxConcurrency), int64(maxConcurrency)).
			WithDocs(docsBase + "/plans#at-a-glance")
	}
	return nil
}

// --- G6 account self-service (spec §17 G6, ADR-021) -------------------------

// AccountExportResponse is the GET /v1/account/export bundle. A
// single JSON document with one slice per resource type the customer
// owns (apps, deployments, builds, instances, usage, domains, crons,
// API keys, app_secrets). Ciphertext passthrough for the secrets
// slice — the plaintext VALUE never lands in PG (ADR-020), so the
// customer can rotate their host age key after a restore-from-export
// without losing the per-secret envelope.
type AccountExportResponse struct {
	ExportedAt  string                    `json:"exported_at"`
	Account     AccountResponse           `json:"account"`
	Apps        []AppResponse             `json:"apps"`
	Deployments []DeploymentResponse      `json:"deployments"`
	Builds      []BuildExportResponse     `json:"builds"`
	Instances   []InstanceResponse        `json:"instances"`
	Usage       []UsageExportResponse     `json:"usage"`
	Domains     []CustomDomainResponse    `json:"domains"`
	Crons       []CronResponse            `json:"crons"`
	APIKeys     []APIKeyExportResponse    `json:"api_keys"`
	AppSecrets  []AppSecretExportResponse `json:"app_secrets"`
	// AuditTrail is the customer's own GDPR ledger slice: every
	// export/delete/restore the customer has hit. Surfaced in the
	// bundle so the export is self-describing (the customer can see
	// "yes, my last deletion request fired at <ts>") without a
	// separate GET round trip.
	AuditTrail []GdprAuditExportResponse `json:"audit_trail,omitempty"`
}

// BuildExportResponse is the per-build row in the export bundle.
// Reduced shape (no internal IDs the customer can't act on).
type BuildExportResponse struct {
	ID           string `json:"id"`
	DeploymentID string `json:"deployment_id"`
	AppID        string `json:"app_id"`
	Kind         string `json:"kind"`
	Status       string `json:"status"`
	SourceBytes  int64  `json:"source_bytes"`
	StartedAt    string `json:"started_at,omitempty"`
	FinishedAt   string `json:"finished_at,omitempty"`
}

// UsageExportResponse is the per-month roll-up in the export bundle.
// `month` is YYYY-MM (matches the dashboard's usage page render).
type UsageExportResponse struct {
	AppID     string `json:"app_id"`
	Month     string `json:"month"`
	MBSeconds int64  `json:"mb_seconds"`
	Requests  int64  `json:"requests"`
}

// APIKeyExportResponse is one row in the export's API key slice.
// The plaintext key never appears here (and never reappears after
// the create response, per §4.2). Only the prefix + label + scopes +
// timestamps. Scopes is included so the customer's GDPR export carries
// the full audit trail of which keys had which permissions at the
// moment of export (ADR-034 rev2).
type APIKeyExportResponse struct {
	ID        string   `json:"id"`
	Prefix    string   `json:"prefix"`
	Label     string   `json:"label,omitempty"`
	Scopes    []string `json:"scopes"`
	CreatedAt string   `json:"created_at"`
	LastUsed  string   `json:"last_used_at,omitempty"`
}

// GdprAuditExportResponse is one row of the customer's own audit trail
// as surfaced in the export bundle. Two row kinds live here:
//
//   - source="gdpr"   — a self-service GDPR action (export/delete/restore
//     from the gdpr_requests table). Action is "export" | "delete" |
//     "restore"; CompletedAt is empty when the action is still in
//     flight.
//   - source="event"  — a security event from the events table (IAM-4,
//     ADR-035). Kind is the namespaced event kind (e.g. "auth.login",
//     "key.created"); Data is the original jsonb payload.
//
// Rows from both sources are interleaved by timestamp descending in
// the bundle so a reviewer sees one ordered timeline. Existing GDPR
// consumers can ignore unknown fields per the standard JSON rule.
type GdprAuditExportResponse struct {
	Source      string          `json:"source"`           // "gdpr" | "event"
	Action      string          `json:"action,omitempty"` // "export" | "delete" | "restore" (gdpr)
	RequestedAt string          `json:"requested_at"`     // RFC 3339 (event.at for source="event")
	CompletedAt string          `json:"completed_at,omitempty"`
	Kind        string          `json:"kind,omitempty"` // auth.*|key.*|account.*|secret.* (event)
	Data        json.RawMessage `json:"data,omitempty"` // kind-specific payload (event)
}

// AppSecretExportResponse is one row in the export's app_secrets slice.
// Ciphertext is the age-sealed envelope (base64). Plaintext never
// lands here — the customer imports the envelope into another faas
// install (or their own age tool) to unseal.
type AppSecretExportResponse struct {
	AppID      string `json:"app_id"`
	Key        string `json:"key"`
	Ciphertext string `json:"ciphertext"` // base64
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

// AccountDeletionResponse is the response from DELETE /v1/account
// (and the same shape is replayed on every repeat call — the
// idempotent endpoint guarantees the response body is identical
// across retries inside the 24 h window).
type AccountDeletionResponse struct {
	Status       string `json:"status"`        // always "deleted_pending"
	ScheduledAt  string `json:"scheduled_at"`  // deletion_requested_at, RFC 3339
	RestoreUntil string `json:"restore_until"` // scheduled_at + 30 d, RFC 3339
}

// StatusPage is the JSON shape served by GET /status/slo.json (spec
// §12, M8 acceptance). Lives in pkg/api so the CLI can import it
// without a back-reference into cmd/apid; cmd/apid/status.go embeds
// the same JSON tags so the wire shape stays identical.
//
// Fields are documented in deploy/statuspage/index.html; renames here
// must propagate to that file (and to the statusCache JSON encoder in
// cmd/apid/status.go).
type StatusPage struct {
	// APIAvailabilityPct is the rolling 5-minute 2xx rate over
	// gateway_requests_total, expressed 0..100.
	APIAvailabilityPct float64 `json:"api_availability_pct"`
	// WakeP95MS is the p95 of gateway_wake_latency_seconds over the
	// last 5 minutes, in milliseconds.
	WakeP95MS float64 `json:"wake_p95_ms"`
	// BuildSuccessPct is the rolling 5-minute success rate of
	// builderd builds (completed/success ÷ (completed/success +
	// completed/failure)).
	BuildSuccessPct float64 `json:"build_success_pct"`
	// Uptime30dPct is the weighted terminal-invocation success rate over
	// the last 30 calendar days.
	Uptime30dPct float64 `json:"uptime_30d_pct"`
	// Uptime30d contains daily buckets, oldest first, for the public
	// status page sparkline.
	Uptime30d []StatusUptimeBucket `json:"uptime_30d"`
	// Incidents contains recent public status incidents, newest first.
	Incidents []StatusIncident `json:"incidents"`
	// Degraded is true when at least one page- or warn-severity alert
	// is currently firing on the local Prometheus. The public status
	// page renders a "degraded" pill when this is true so prospects
	// and customers see the same picture the operator's pager sees.
	//
	// The flag is intentionally conservative: a transient PromQL
	// error against ALERTS{} is treated as "no firing alerts" rather
	// than poisoning the snapshot. Prometheus being completely
	// unreachable still surfaces via Source = "degraded: <reason>"
	// (the pre-existing contract).
	Degraded bool `json:"degraded"`
	// AsOf is the UTC timestamp the snapshot was taken. The HTML
	// renders "Updated 3 min ago" off this.
	AsOf time.Time `json:"as_of"`
	// Source is "prometheus", "degraded: firing alerts", or
	// "degraded: <reason>" so an operator tailing the JSON can tell
	// at a glance why a snapshot is or isn't trustworthy.
	Source string `json:"source"`
}

// StatusUptimeBucket is one daily point in StatusPage.Uptime30d.
type StatusUptimeBucket struct {
	Date       time.Time `json:"date"`
	UptimePct  float64   `json:"uptime_pct"`
	Successful int64     `json:"successful"`
	Total      int64     `json:"total"`
}

// StatusIncident is the public projection of an operator-posted incident.
type StatusIncident struct {
	Component  string     `json:"component,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	ResolvedAt *time.Time `json:"resolved_at"`
	Severity   string     `json:"severity"`
	Summary    string     `json:"summary"`
}

// --- Move 2: event-driven surface response shapes ----------------------------
//
// AsyncInvokeResponse is the 202-side of POST /v1/apps/{slug}/invoke/async.
// StatusURL is the well-known read endpoint so the dashboard (and the
// SDK) can poll without parsing the id.
type AsyncInvokeResponse struct {
	ID        string `json:"id"`
	StatusURL string `json:"status_url"`
}

// InvokeResponse is the sync-side of POST /v1/apps/{slug}/invoke.
// Status is the final row state (one of "completed" | "failed"
// | "cancelled"); Result is the per-app payload the drain stamped
// (nil while pending, populated by drain.emitDone).
type InvokeResponse struct {
	ID     string          `json:"id"`
	Status string          `json:"status"`
	Result json.RawMessage `json:"result,omitempty"`
}

// QueueSendResponse is returned on POST /v1/apps/{slug}/queues/invocations:send.
// 201 Created with the new id; the customer pairs this with the
// /receive long-poll.
type QueueSendResponse struct {
	Environment    string `json:"environment,omitempty"`
	QueueBindingID string `json:"queue_binding_id,omitempty"`
	ID             string `json:"id"`
	TraceID        string `json:"trace_id,omitempty"`
}

// QueueReceiveResponse is returned on POST /v1/apps/{slug}/queues/invocations:receive.
// 200 with the dequeued row's payload + result; 204 on timeout.
type QueueReceiveResponse struct {
	Environment    string          `json:"environment,omitempty"`
	QueueBindingID string          `json:"queue_binding_id,omitempty"`
	ID             string          `json:"id"`
	Payload        json.RawMessage `json:"payload"`
	Result         json.RawMessage `json:"result,omitempty"`
	// State is how the message settled: completed, failed or cancelled.
	State       string `json:"state,omitempty"`
	TraceID     string `json:"trace_id,omitempty"`
	Traceparent string `json:"traceparent,omitempty"`
}

// DelayedTaskResponse is the create/get/list shape for delayed tasks.
type DelayedTaskResponse struct {
	ID          string          `json:"id"`
	AppID       string          `json:"app_id,omitempty"`
	ScheduledAt time.Time       `json:"scheduled_at"`
	State       string          `json:"state"`
	Method      string          `json:"method,omitempty"`
	Path        string          `json:"path,omitempty"`
	Attempts    int             `json:"attempts,omitempty"`
	LastError   string          `json:"last_error,omitempty"`
	Result      json.RawMessage `json:"result,omitempty"`
	CreatedAt   time.Time       `json:"created_at,omitempty"`
	CompletedAt *time.Time      `json:"completed_at,omitempty"`
}

type ListDelayedTasksResponse struct {
	Tasks      []DelayedTaskResponse `json:"tasks"`
	NextBefore string                `json:"next_before,omitempty"`
}

// ListInvocationsResponse lives in cmd/apid because pkg/api cannot
// import pkg/state (cyclic). The handler-local type is `[]state.Invocation`
// — the wire shape is identical, only the package differs.

// InvokeRequest is the body for POST /v1/apps/{slug}/invoke[/async].
// Method defaults to POST; path defaults to `/` (the handler fills
// defaults; the zero values are not persisted).
type InvokeRequest struct {
	Payload json.RawMessage `json:"payload,omitempty"`
	Headers json.RawMessage `json:"headers,omitempty"`
	Method  string          `json:"method,omitempty"`
	Path    string          `json:"path,omitempty"`
}

type ExclusiveOperationRequest struct {
	Policy         string          `json:"policy"`
	Key            json.RawMessage `json:"key"`
	EquivalenceKey string          `json:"equivalence_key,omitempty"`
	Invocation     InvokeRequest   `json:"invocation"`
}
type ExclusiveJobOperationRequest struct {
	Policy         string              `json:"policy"`
	Key            json.RawMessage     `json:"key"`
	EquivalenceKey string              `json:"equivalence_key,omitempty"`
	Run            CreateJobRunRequest `json:"run"`
}
type ExclusiveAppTaskOperationRequest struct {
	Policy         string               `json:"policy"`
	Key            json.RawMessage      `json:"key"`
	EquivalenceKey string               `json:"equivalence_key,omitempty"`
	Task           CreateAppTaskRequest `json:"task"`
}
type ExclusiveTriggerBindingRequest struct {
	Policy           string          `json:"policy"`
	Key              json.RawMessage `json:"key"`
	PlatformTenantID string          `json:"platform_tenant_id,omitempty"`
	EquivalenceKey   string          `json:"equivalence_key,omitempty"`
}
type ExclusiveTriggerBindingRecord struct {
	Source           string          `json:"source"`
	TriggerID        string          `json:"trigger_id"`
	AppID            string          `json:"app_id,omitempty"`
	JobID            string          `json:"job_id,omitempty"`
	Policy           string          `json:"policy"`
	PlatformTenantID string          `json:"platform_tenant_id,omitempty"`
	Key              json.RawMessage `json:"key"`
	EquivalenceKey   string          `json:"equivalence_key,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
}
type ExclusiveOperationAccepted struct {
	ID        string `json:"id"`
	Joined    bool   `json:"joined"`
	StatusURL string `json:"status_url"`
}
type ExclusiveOperationPolicy struct {
	Name              string   `json:"name"`
	Scope             string   `json:"scope"`
	EnvironmentID     string   `json:"environment_id,omitempty"`
	MemberAppIDs      []string `json:"member_app_ids,omitempty"`
	MemberJobIDs      []string `json:"member_job_ids,omitempty"`
	Contention        string   `json:"contention"`
	LeaseSeconds      int      `json:"lease_seconds"`
	MaxAttemptSeconds int      `json:"max_attempt_seconds"`
	MaxAttempts       int      `json:"max_attempts,omitempty"`
	RetryAfterSeconds int      `json:"retry_after_seconds,omitempty"`
}
type ExclusiveWorkPolicyRecord struct {
	ID        string                   `json:"id"`
	Revision  int64                    `json:"revision"`
	Policy    ExclusiveOperationPolicy `json:"policy"`
	Retired   bool                     `json:"retired"`
	CreatedAt time.Time                `json:"created_at"`
	UpdatedAt time.Time                `json:"updated_at"`
}
type ExclusiveWorkPolicyList struct {
	Policies []ExclusiveWorkPolicyRecord `json:"policies"`
}
type ExclusiveOperationRecord struct {
	ID               string                  `json:"id"`
	AppID            string                  `json:"app_id,omitempty"`
	JobID            string                  `json:"job_id,omitempty"`
	PlatformTenantID string                  `json:"platform_tenant_id,omitempty"`
	Sequence         int64                   `json:"sequence"`
	State            string                  `json:"state"`
	PolicyRevision   int64                   `json:"policy_revision"`
	Generation       int64                   `json:"generation"`
	LeaseExpiresAt   *time.Time              `json:"lease_expires_at,omitempty"`
	AttemptDeadline  *time.Time              `json:"attempt_deadline,omitempty"`
	Result           json.RawMessage         `json:"result,omitempty"`
	Effects          []OperationEffectRecord `json:"effects,omitempty"`
	LastError        string                  `json:"last_error,omitempty"`
	CreatedAt        time.Time               `json:"created_at"`
	CompletedAt      *time.Time              `json:"completed_at,omitempty"`
}

// QueueSendRequest is the body for POST /v1/apps/{slug}/queues/send.
// Cap-checked against MaxQueueDepth at the handler.
type QueueSendRequest struct {
	// Environment requires an enabled binding in this registered project environment.
	Environment string          `json:"environment,omitempty"`
	Payload     json.RawMessage `json:"payload,omitempty"`
	// FlagContext carries decisions explicitly marked used by the producer.
	// The queue handler validates it and retains the customer attribution.
	FlagContext string          `json:"flag_context,omitempty"`
	QueueName   string          `json:"queue_name,omitempty"`
	RetryPolicy *RetryPolicyDTO `json:"retry_policy,omitempty"`
	Work        *InvokeWork     `json:"work,omitempty"`
}

// DelayedTaskRequest is the body for POST /v1/apps/{slug}/delayed-tasks.
// ScheduledAt must be in the future (UTC); the handler rejects past
// timestamps with invalid_scheduled_at.
type DelayedTaskRequest struct {
	Payload          json.RawMessage         `json:"payload,omitempty"`
	ScheduledAt      time.Time               `json:"scheduled_at,omitzero"`
	DelaySeconds     int64                   `json:"delay_seconds,omitempty"`
	Headers          json.RawMessage         `json:"headers,omitempty"`
	Method           string                  `json:"method,omitempty"`
	Path             string                  `json:"path,omitempty"`
	RetryPolicy      *RetryPolicyDTO         `json:"retry_policy,omitempty"`
	RetentionSeconds *int                    `json:"retention_seconds,omitempty"`
	Destinations     *InvocationDestinations `json:"destinations,omitempty"`
}

type InvocationDestinations struct {
	OnSuccess string `json:"on_success,omitempty"`
	OnFailure string `json:"on_failure,omitempty"`
}

// Invocation is the SDK-side mirror of state.Invocation. The wire
// is the same JSON the handler emits (writeJSON(w, 200, inv) where
// inv is a state.Invocation), but pkg/api cannot import pkg/state
// (import cycle — state pkg is the lowest layer). The mirror is
// exhaustive: every field with a JSON tag on state.Invocation gets a
// typed row here so the SDK gets proper Go types and JSON tags. The
// name `Invocation` matches the OpenAPI schema (api/openapi.yaml
// `Invocation`) so the spec_compliance test sees a 1:1 mapping.
type Invocation struct {
	ID             string          `json:"id"`
	AppID          string          `json:"app_id"`
	AccountID      string          `json:"account_id"`
	InstanceID     string          `json:"instance_id,omitempty"`
	Source         string          `json:"source"`
	State          string          `json:"state"`
	Method         string          `json:"method"`
	Path           string          `json:"path"`
	Payload        json.RawMessage `json:"payload"`
	Headers        json.RawMessage `json:"headers"`
	DueAt          time.Time       `json:"due_at"`
	ScheduledAt    *time.Time      `json:"scheduled_at,omitempty"`
	AckURL         string          `json:"ack_url,omitempty"`
	Result         json.RawMessage `json:"result,omitempty"`
	LeaseExpiresAt *time.Time      `json:"lease_expires_at,omitempty"`
	ReceivedAt     *time.Time      `json:"received_at,omitempty"`
	CompletedAt    *time.Time      `json:"completed_at,omitempty"`
	Attempts       int             `json:"attempts"`
	LastError      string          `json:"last_error,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
}

// ListInvocationsResponse is the wire shape for GET /v1/invocations.
// The handler emits a `[]state.Invocation` under the `invocations`
// key; here we declare the same shape with the SDK-side mirror type
// so pkg/api stays decoupled from pkg/state. NextBefore is the id of
// the last row when the page reaches its limit; pass it as `before`
// to continue with older rows.
type ListInvocationsResponse struct {
	Invocations []Invocation `json:"invocations"`
	NextBefore  string       `json:"next_before,omitempty"`
}

// --- IAM-4 (ADR-035) — auth audit event surface -----------------------------
//
// AuditEventResponse is one row of the customer's own security event
// timeline. The kind taxonomy is documented in
// docs/adr/035-auth-audit-events.md; common values include
// "auth.login", "auth.logout", "key.created", "key.deleted",
// "secret.set", "secret.deleted", "account.plan_changed",
// "account.deletion_scheduled", "account.deletion_restored".
//
// Subject is the account_id the event was recorded against (string,
// not the raw uuid UUID type — pkg/api stays string-typed for wire
// stability). Data is the raw jsonb the apid auditor wrote; the schema
// varies by kind and is documented per-kind in the ADR.
//
// Severity (Mega-PR B) is the highest-severity classification for
// stateless.advisory rows; "" for all other kinds. omitempty keeps
// the wire shape stable for non-stateless kinds and pre-PR-427 rows.
// Mirrors pkg/api.AuditEventResponse — keep in lockstep with the
// canonical DTO via the spec-sync invariant
// (`make sdk-check`).
type AuditEventResponse struct {
	ID       string          `json:"id"`    // bigint as string
	At       string          `json:"at"`    // RFC 3339
	Actor    string          `json:"actor"` // "apid" today; "schedd" for state-transition events
	Kind     string          `json:"kind"`
	Subject  string          `json:"subject,omitempty"` // account_id (uuid string form)
	Severity string          `json:"severity,omitempty"`
	Data     json.RawMessage `json:"data"`
}

// ListAuditEventsResponse is the wire shape for GET /v1/audit-events.
// Limit echoes the effective limit applied by the handler (capped at
// 100), so the SDK can display "showing 50 of N" without re-issuing
// the request.
type ListAuditEventsResponse struct {
	Events []AuditEventResponse `json:"events"`
	Limit  int                  `json:"limit"`
}

// WakeTimelineEvent is one frame in the canonical wake timeline
// (issue #517 / PR-C / ADR-064). The SDK treats Data as a generic
// map (the canonical vocabulary — queue_accepted, admitted,
// boot_started, boot_completed, boot_failed, readiness_200,
// proxy_first_byte, park_started, park_completed, stalled,
// build_succeeded, build_failed, deploy_failed — is documented in
// ADR-064; a typed accessor that downcasts the Data map is
// straightforward but not provided here to keep the SDK surface
// schematic).
//
// At is RFC 3339 with nanosecond precision so frames that land in
// the same wall-clock second still preserve at-ordering in
// lexicographic string compare (the handler orders at ASC, oldest
// first).
type WakeTimelineEvent struct {
	At    string         `json:"at"`
	Kind  string         `json:"kind"`
	Actor string         `json:"actor"`
	Data  map[string]any `json:"data"`
}

// WakeTimelineResponse is the wire shape for
// GET /v1/apps/{slug}/wakes/{wake_id}/timeline. NextCursor is the
// last row's `at` formatted as RFC 3339 Nano — the caller passes
// it back as ?since= to read the next page.
type WakeTimelineResponse struct {
	WakeID     string              `json:"wake_id"`
	AppID      string              `json:"app_id"`
	Events     []WakeTimelineEvent `json:"events"`
	NextCursor string              `json:"next_cursor,omitempty"`
	Limit      int                 `json:"limit"`
}

// AppMetricsResponse is the per-app metrics payload returned by
// GET /v1/apps/{slug}/metrics?range= (issue #273 / ADR-042). Field-
// for-field mirror of pkg/api.AppMetricsResponse — the SDK parity
// gate (cmd/sdk-coverage) enforces byte-identical JSON output.
type AppMetricsResponse struct {
	AppID        string  `json:"app_id"`
	Range        string  `json:"range"`
	Source       string  `json:"source"`
	AsOf         string  `json:"as_of"`
	RequestCount int64   `json:"request_count"`
	LatencyP50MS float64 `json:"latency_p50_ms"`
	LatencyP95MS float64 `json:"latency_p95_ms"`
	LatencyP99MS float64 `json:"latency_p99_ms"`
	ErrorRatePct float64 `json:"error_rate_pct"`
	ColdStartPct float64 `json:"cold_start_pct"`
	WakeP95MS    float64 `json:"wake_p95_ms"`
}

// SLODuration is the shared latency sub-shape used by
// AppSLOResponse and AccountSLOResponse. Field-for-field
// mirror of pkg/api.SLODuration — the SDK parity gate
// (cmd/sdk-coverage) enforces byte-identical JSON output.
type SLODuration struct {
	P50MS float64 `json:"p50_ms"`
	P95MS float64 `json:"p95_ms"`
	P99MS float64 `json:"p99_ms"`
}

// AppSLOResponse is the per-app SLO panel returned by
// GET /v1/apps/{slug}/slo?window= (issue #696 / ADR-082).
// Field-for-field mirror of pkg/api.AppSLOResponse.
type AppSLOResponse struct {
	AppID                 string      `json:"app_id"`
	AppSlug               string      `json:"app_slug"`
	Window                string      `json:"window"`
	Source                string      `json:"source"`
	AsOf                  string      `json:"as_of"`
	RequestDuration       SLODuration `json:"request_duration"`
	ErrorRatePct          float64     `json:"error_rate_pct"`
	ColdBootRatePct       float64     `json:"cold_boot_rate_pct"`
	InstanceHours         float64     `json:"instance_hours"`
	GBHours               float64     `json:"gb_hours"`
	WakeQueueP95MS        *float64    `json:"wake_queue_p95_ms"`
	WakeQueueSampleStatus string      `json:"wake_queue_sample_status"`
	RequestsTotal         int64       `json:"requests_total"`
	ThrottledTotal        int64       `json:"throttled_total"`
}

// AccountSLOResponse is the account-wide SLO rollup returned
// by GET /v1/account/slo?window= (issue #696 / ADR-082).
// Field-for-field mirror of pkg/api.AccountSLOResponse.
type AccountSLOResponse struct {
	Window                string      `json:"window"`
	Source                string      `json:"source"`
	AsOf                  string      `json:"as_of"`
	RequestDuration       SLODuration `json:"request_duration"`
	ErrorRatePct          float64     `json:"error_rate_pct"`
	ColdBootRatePct       float64     `json:"cold_boot_rate_pct"`
	InstanceHours         float64     `json:"instance_hours"`
	GBHours               float64     `json:"gb_hours"`
	WakeQueueP95MS        *float64    `json:"wake_queue_p95_ms"`
	WakeQueueSampleStatus string      `json:"wake_queue_sample_status"`
	RequestsTotal         int64       `json:"requests_total"`
	ThrottledTotal        int64       `json:"throttled_total"`
}

// Org surface (issue #190 / IAM-6 / ADR-061, PR 5). The wire
// shapes mirror pkg/api/orgs.go (the canonical source) byte-for-byte
// so the public SDK surface stays consistent with pkg/api.Client —
// the sdk-coverage gate (cmd/sdk-coverage) reads pkg/api/*.go and
// fails on any spec-route/method drift, which is the contract
// we're upholding here. The redeclaration (rather than type-aliasing)
// is forced by the separate-module layout: sdk/go is its own Go
// module (module github.com/gregale-dev/gregale-go) and cannot import
// pkg/api (which lives in module github.com/onebox-faas/faas).

// CreateOrgRequest is the body of POST /v1/orgs.
type CreateOrgRequest struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

// PatchOrgRequest is the body of PATCH /v1/orgs/{slug}. Both fields
// are pointer-typed so the wire form distinguishes "not set" from
// "clear".
type PatchOrgRequest struct {
	Name *string `json:"name,omitempty"`
	Plan *string `json:"plan,omitempty"`
}

// InviteMemberRequest is the body of POST /v1/orgs/{slug}/members.
// Role cannot be `owner`; transfer-ownership is the only path.
type InviteMemberRequest struct {
	Email string `json:"email"`
	Role  string `json:"role"`
}

// ChangeMemberRoleRequest is the body of PATCH
// /v1/orgs/{slug}/members/{user_id}. Role cannot be `owner`.
type ChangeMemberRoleRequest struct {
	Role string `json:"role"`
}

// TransferOwnershipRequest is the body of POST
// /v1/orgs/{slug}/transfer_ownership.
type TransferOwnershipRequest struct {
	NewOwnerAccountID string `json:"new_owner_account_id"`
}

// OrgResponse is the canonical org wire shape.
type OrgResponse struct {
	ID        string `json:"id"`
	Slug      string `json:"slug"`
	Name      string `json:"name"`
	Personal  bool   `json:"personal"`
	Plan      string `json:"plan"`
	Status    string `json:"status"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// OrgListResponse is the body of GET /v1/orgs. Sorted by slug.
type OrgListResponse struct {
	Orgs []OrgResponse `json:"orgs"`
}

// ActivityActorResponse is the captured identity shown beside one global
// organization activity item.
type ActivityActorResponse struct {
	Type      string `json:"type"`
	Label     string `json:"label"`
	AccountID string `json:"account_id,omitempty"`
}

// ActivityResourceResponse identifies the primary affected infrastructure
// object. ID can be absent for external resources such as domains.
type ActivityResourceResponse struct {
	Type  string `json:"type"`
	ID    string `json:"id,omitempty"`
	Label string `json:"label"`
}

// OrgActivityResponse is one display-ready organization activity fact.
type OrgActivityResponse struct {
	ID           string                   `json:"id"`
	OccurredAt   string                   `json:"occurred_at"`
	Kind         string                   `json:"kind"`
	Summary      string                   `json:"summary"`
	Actor        ActivityActorResponse    `json:"actor"`
	Resource     ActivityResourceResponse `json:"resource"`
	AppID        string                   `json:"app_id,omitempty"`
	ProjectID    string                   `json:"project_id,omitempty"`
	DeploymentID string                   `json:"deployment_id,omitempty"`
	Data         json.RawMessage          `json:"data"`
}

// ListOrgActivityResponse is a newest-first keyset page.
type ListOrgActivityResponse struct {
	Items      []OrgActivityResponse `json:"items"`
	NextBefore string                `json:"next_before,omitempty"`
}

// OrgMemberResponse is the wire shape for a single org membership row.
type OrgMemberResponse struct {
	AccountID string `json:"account_id"`
	Email     string `json:"email"`
	Role      string `json:"role"`
	JoinedAt  string `json:"joined_at"`
}

// MemberListResponse is the body of GET /v1/orgs/{slug}/members.
type MemberListResponse struct {
	Members []OrgMemberResponse `json:"members"`
}

// OrgInvitationResponse is the wire shape for a single invitation row.
// Plaintext token is NEVER re-served — returned ONCE on the create
// call via InvitationWithTokenResponse.
type OrgInvitationResponse struct {
	ID        string `json:"id"`
	OrgID     string `json:"org_id"`
	OrgSlug   string `json:"org_slug"`
	Email     string `json:"email"`
	Role      string `json:"role"`
	Status    string `json:"status"`
	ExpiresAt string `json:"expires_at"`
	CreatedAt string `json:"created_at"`
}

// InvitationWithTokenResponse is the body of POST
// /v1/orgs/{slug}/members — the canonical invitation shape plus the
// one-time plaintext token.
type InvitationWithTokenResponse struct {
	OrgInvitationResponse
	Token string `json:"token"`
}

// InvitationListResponse is the body of GET
// /v1/orgs/{slug}/invitations. Sorted by created_at DESC.
type InvitationListResponse struct {
	Invitations []OrgInvitationResponse `json:"invitations"`
}

// SeatUsageResponse is the body of GET
// /v1/orgs/{slug}/seat_usage. Visibility-only — PR 9 ships the
// per-seat pricing cut-over per ADR-061 §"Out of scope". `limit`
// returns 0 for the free plan (the fail-closed accessor shape
// the dashboard renders as "personal org only").
type SeatUsageResponse struct {
	Used  int    `json:"used"`
	Limit int    `json:"limit"`
	Plan  string `json:"plan"`
}

// ChangeMemberRoleRequest is the body of PATCH
// /v1/orgs/{slug}/members/{user_id}. Role cannot be `owner`.

// ScanSeverityCounts is the per-severity CVE tally on a per-deploy
// grype scan (issue #464 / ADR-075). Each counter is the number of
// findings at that severity level; a deploy with no findings has all
// five at zero.
type ScanSeverityCounts struct {
	Critical int `json:"critical"`
	High     int `json:"high"`
	Medium   int `json:"medium"`
	Low      int `json:"low"`
	Unknown  int `json:"unknown"`
}

// ScanVulnerability is a single CVE finding on a per-deploy grype
// scan. The fields mirror the grype JSON shape the apid handler
// (`cmd/apid/handlers_scan.go`) forwards verbatim — see
// pkg/imaged.Vulnerability for the upstream definition.
//
// Extension (issue #464 / PR-B acceptance): Paths carries the
// per-file path list from grype's artifact.locations[].path. The
// PR-651 review finding #54 ("customers don't need internal
// grype match paths") was revisited when the dashboard's "Path"
// column was added; the per-file paths help customers identify
// which shared library to rebuild or replace. pkg/api's
// marshalling is `paths,omitempty`, so a no-path CVE stays
// compact on the wire.
type ScanVulnerability struct {
	ID       string   `json:"id"`
	Severity string   `json:"severity"` // CRITICAL|HIGH|MEDIUM|LOW|UNKNOWN
	Package  string   `json:"package"`
	Version  string   `json:"version"`
	FixedIn  string   `json:"fixed_in,omitempty"`
	Paths    []string `json:"paths,omitempty"`
}

// ScanResult is the wire shape returned by GET
// /v1/deployments/{id}/scan (issue #464 / ADR-075 — per-deploy
// grype CVE scan surface). The Status field is the closed enum
// (complete|failed|skipped); see pkg/api.ScanResult for the full
// shape and `pkg/api/limits.go` for the closed-enum definition.
// Err is populated only when Status="failed"; grype exit message
// is the value.
type ScanResult struct {
	Status           string              `json:"status"`
	ScannedAt        string              `json:"scanned_at,omitempty"`
	ScannerVersion   string              `json:"scanner_version,omitempty"`
	ArtifactDigest   string              `json:"artifact_digest,omitempty"`
	ImageDigest      string              `json:"image_digest,omitempty"`
	ScannerDBStatus  string              `json:"scanner_db_status,omitempty"`
	ScannerDBVersion string              `json:"scanner_db_version,omitempty"`
	ScannerDBBuiltAt string              `json:"scanner_db_built_at,omitempty"`
	SeverityCounts   ScanSeverityCounts  `json:"severity_counts"`
	Vulnerabilities  []ScanVulnerability `json:"vulnerabilities"`
	Err              string              `json:"error,omitempty"`
}

// --- Webhook delivery (issue #476 / ADR-076) -----------------------------
// --- Webhook delivery (issue #476 / ADR-076) -----------------------------
//
// Wire shape mirrors pkg/api/webhooks.go. Field names follow the
// openapi.yaml kebab-case convention (target_url, event_filter, …)
// so the embedded copy in pkg/apid/openapi.yaml stays in sync with
// `make spec-sync`. All secret fields are surfaced as
// `WebhookSecretSealedMasked: "***"` constants — the plaintext
// never appears in any response (NOT even on rotate-secret — see
// ADR-076 §3.7).

// CreateAppWebhookRequest is the body of POST
// /v1/apps/{slug}/webhooks. The plaintext WebhookSecret is sent
// over the wire and is NEVER echoed in any other response.
type CreateAppWebhookRequest struct {
	TargetURL     string   `json:"target_url"`
	WebhookSecret string   `json:"webhook_secret"`
	EventFilter   []string `json:"event_filter,omitempty"`
	RetryPolicy   string   `json:"retry_policy,omitempty"`
	Enabled       *bool    `json:"enabled,omitempty"`
}

type DeliverAppEventRequest struct {
	Destination string          `json:"destination"`
	Type        string          `json:"type"`
	Data        json.RawMessage `json:"data"`
}

type DeliverAppEventResponse struct {
	ID          string `json:"id"`
	WebhookID   string `json:"webhook_id"`
	Destination string `json:"destination"`
	Event       string `json:"event"`
	Status      string `json:"status"`
	StatusURL   string `json:"status_url"`
}

// UpdateAppWebhookRequest is the body of PATCH
// /v1/apps/{slug}/webhooks/{id}. Pointer fields let the caller
// distinguish "leave as-is" from "set to empty". Setting
// WebhookSecret to a non-nil string inlines a secret rotation
// (the existing secret is overwritten in place; no plaintext
// is returned).
type UpdateAppWebhookRequest struct {
	TargetURL     *string   `json:"target_url,omitempty"`
	WebhookSecret *string   `json:"webhook_secret,omitempty"`
	EventFilter   *[]string `json:"event_filter,omitempty"`
	RetryPolicy   *string   `json:"retry_policy,omitempty"`
	Enabled       *bool     `json:"enabled,omitempty"`
}

// RotateAppWebhookSecretRequest carries the replacement signing secret. The
// response never echoes this value.
type RotateAppWebhookSecretRequest struct {
	WebhookSecret string `json:"webhook_secret"`
}

// AppWebhookResponse is the read shape for a single subscription.
// WebhookSecretSealedMasked is always the literal "***"; the
// plaintext never appears here.
type AppWebhookResponse struct {
	ID                        string    `json:"id"`
	AppID                     string    `json:"app_id"`
	AccountID                 string    `json:"account_id"`
	TargetURL                 string    `json:"target_url"`
	WebhookSecretSealedMasked string    `json:"webhook_secret_sealed_masked"`
	EventFilter               []string  `json:"event_filter"`
	RetryPolicy               string    `json:"retry_policy"`
	Enabled                   bool      `json:"enabled"`
	CreatedAt                 time.Time `json:"created_at"`
	UpdatedAt                 time.Time `json:"updated_at"`
}

// Account release subscriptions follow all current and future account apps.
// The secret remains write-only and is masked in every read response.
type CreateAccountReleaseWebhookRequest struct {
	TargetURL      string   `json:"target_url"`
	WebhookSecret  string   `json:"webhook_secret"`
	EventFilter    []string `json:"event_filter"`
	RetryPolicy    string   `json:"retry_policy,omitempty"`
	DeliveryFormat string   `json:"delivery_format,omitempty"`
	Enabled        *bool    `json:"enabled,omitempty"`
}

type UpdateAccountReleaseWebhookRequest struct {
	TargetURL      *string   `json:"target_url,omitempty"`
	WebhookSecret  *string   `json:"webhook_secret,omitempty"`
	EventFilter    *[]string `json:"event_filter,omitempty"`
	RetryPolicy    *string   `json:"retry_policy,omitempty"`
	DeliveryFormat *string   `json:"delivery_format,omitempty"`
	Enabled        *bool     `json:"enabled,omitempty"`
}

type AccountReleaseWebhookResponse struct {
	ID                        string    `json:"id"`
	Scope                     string    `json:"scope"`
	AccountID                 string    `json:"account_id"`
	TargetURL                 string    `json:"target_url"`
	WebhookSecretSealedMasked string    `json:"webhook_secret_sealed_masked"`
	EventFilter               []string  `json:"event_filter"`
	RetryPolicy               string    `json:"retry_policy"`
	DeliveryFormat            string    `json:"delivery_format"`
	Enabled                   bool      `json:"enabled"`
	CreatedAt                 time.Time `json:"created_at"`
	UpdatedAt                 time.Time `json:"updated_at"`
}

// RotateAppWebhookSecretResponse is the body of POST
// /v1/apps/{slug}/webhooks/{id}/rotate-secret. The wire carries only the
// masked constant and the rotated_at timestamp.
type RotateAppWebhookSecretResponse struct {
	WebhookSecretSealedMasked string    `json:"webhook_secret_sealed_masked"`
	RotatedAt                 time.Time `json:"rotated_at"`
}

// AppWebhookDeliveryResponse is one row of the delivery ledger.
type AppWebhookDeliveryResponse struct {
	ID               string     `json:"id"`
	WebhookID        string     `json:"webhook_id"`
	AppID            string     `json:"app_id"`
	AccountID        string     `json:"account_id"`
	Event            string     `json:"event"`
	Attempt          int        `json:"attempt"`
	Status           string     `json:"status"`
	LastError        string     `json:"last_error,omitempty"`
	LastResponseCode int        `json:"last_response_code"`
	NextAttemptAt    time.Time  `json:"next_attempt_at"`
	DeliveredAt      *time.Time `json:"delivered_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// AppWebhookDeliveryListResponse is the body of GET
// /v1/apps/{slug}/webhooks/{id}/deliveries. NextToken is empty
// when the listing is exhausted.
type AppWebhookDeliveryListResponse struct {
	Deliveries []AppWebhookDeliveryResponse `json:"deliveries"`
	NextToken  string                       `json:"next_token,omitempty"`
}

// AppWebhookRetryDeliveryResponse is the body of POST
// /v1/apps/{slug}/webhooks/{id}/deliveries/{did}/retry.
type AppWebhookRetryDeliveryResponse struct {
	Delivery AppWebhookDeliveryResponse `json:"delivery"`
}

// ListAppWebhookDeliveriesOptions are the query knobs for
// Client.ListAppWebhookDeliveries.
type ListAppWebhookDeliveriesOptions struct {
	Status    string
	PageSize  int
	PageToken string
}

// SetAccountEgressAllowlistExtraRequest is the body of PATCH
// /v1/account/egress_allowlist_extra (issue #679 / PR-B / ADR-082).
// Extra is the per-account additive budget on top of the plan's
// apps.egress_allowlist cap. 0 = no override; the plan cap is
// authoritative.
type SetAccountEgressAllowlistExtraRequest struct {
	Extra int `json:"extra"`
}

// AccountEgressAllowlistExtraResponse is the body of GET/PATCH
// /v1/account/egress_allowlist_extra. The PlanCap and MaxExtra
// fields are unconditionally populated so the dashboard can render
// the "Override: N / Plan cap: 16 / Max extra: 1024" trio without
// a second round-trip.
type AccountEgressAllowlistExtraResponse struct {
	Extra    int `json:"extra"`
	PlanCap  int `json:"plan_cap"`
	MaxExtra int `json:"max_extra"`
}

// --- Triggers (issue #757 / ADR-100) ----------------------------------------
// Wire shape for the unified event-source-mapping primitive. The
// discriminator is TriggerKind. Five non-cron kinds share the same
// batch/filter/retry/ReportBatchItemFailures machinery; cron keeps
// (schedule, path) for backward compat with the robfig schedule
// parser.

// TriggerKind is the closed-vocabulary discriminator.
type TriggerKind string

const (
	TriggerKindCron         TriggerKind = "cron"
	TriggerKindKafka        TriggerKind = "kafka"
	TriggerKindNATS         TriggerKind = "nats"
	TriggerKindRedisStreams TriggerKind = "redis_streams"
	TriggerKindSQSCompat    TriggerKind = "sqs_compat"
	TriggerKindQueue        TriggerKind = "queue"
	// TriggerKindRealtime delivers a bound realtime consumer group's messages
	// as invocations (ADR-1322).
	TriggerKindRealtime TriggerKind = "realtime"
)

// Trigger is the wire shape returned by GET/POST/PATCH /v1/triggers.
type Trigger struct {
	ID            string          `json:"id"`
	AccountID     string          `json:"account_id"`
	AppID         string          `json:"app_id"`
	Kind          TriggerKind     `json:"kind"`
	Slug          string          `json:"slug,omitempty"`
	Enabled       bool            `json:"enabled"`
	Config        json.RawMessage `json:"config"`
	BatchSizeMax  int             `json:"batch_size_max"`
	BatchWindowMs int             `json:"batch_window_ms"`
	MaxAttempts   int             `json:"max_attempts"`
	Schedule      string          `json:"schedule,omitempty"`
	Path          string          `json:"path,omitempty"`
	CronID        string          `json:"cron_id,omitempty"`
	Source        *string         `json:"source,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
}

// CreateTriggerRequest creates a new trigger. Kind is immutable.
type CreateTriggerRequest struct {
	AppID         string          `json:"app_id"`
	Kind          TriggerKind     `json:"kind"`
	Slug          string          `json:"slug,omitempty"`
	Enabled       *bool           `json:"enabled,omitempty"`
	Config        json.RawMessage `json:"config,omitempty"`
	BatchSizeMax  *int            `json:"batch_size_max,omitempty"`
	BatchWindowMs *int            `json:"batch_window_ms,omitempty"`
	MaxAttempts   *int            `json:"max_attempts,omitempty"`
	Schedule      string          `json:"schedule,omitempty"`
	Path          string          `json:"path,omitempty"`
}

// UpdateTriggerRequest is a partial update.
type UpdateTriggerRequest struct {
	Enabled       *bool           `json:"enabled,omitempty"`
	Config        json.RawMessage `json:"config,omitempty"`
	BatchSizeMax  *int            `json:"batch_size_max,omitempty"`
	BatchWindowMs *int            `json:"batch_window_ms,omitempty"`
	MaxAttempts   *int            `json:"max_attempts,omitempty"`
	Schedule      *string         `json:"schedule,omitempty"`
	Path          *string         `json:"path,omitempty"`
}

// TriggerRecord is the per-record audit row surfaced via GET
// /v1/triggers/{id}/records.
type TriggerRecord struct {
	ID               string     `json:"id"`
	TriggerID        string     `json:"trigger_id"`
	ItemIdentifier   string     `json:"item_identifier"`
	Payload          string     `json:"payload"`
	Headers          string     `json:"headers"`
	Metadata         string     `json:"metadata"`
	State            string     `json:"state"`
	Attempts         int        `json:"attempts"`
	NextFireAt       time.Time  `json:"next_fire_at"`
	ReceivedAt       time.Time  `json:"received_at"`
	LastError        *string    `json:"last_error,omitempty"`
	LastDispatchedAt *time.Time `json:"last_dispatched_at,omitempty"`
}

// TriggerRecordRetryRequest is the body of POST
// /v1/triggers/{id}/records/{rid}/retry.
type TriggerRecordRetryRequest struct{}

// TriggerDeadLetter is the wire shape for one trigger_dead_letter row.
type TriggerDeadLetter struct {
	RecordID  string    `json:"record_id"`
	TriggerID string    `json:"trigger_id"`
	Reason    string    `json:"reason"`
	RoutedTo  string    `json:"routed_to"`
	Detail    string    `json:"detail"`
	CreatedAt time.Time `json:"created_at"`
}

// ListTriggerRecordsResponse answers GET /v1/triggers/{id}/records.
type ListTriggerRecordsResponse struct {
	Records []TriggerRecord `json:"records"`
}

// ListTriggerDeadLetterResponse answers GET /v1/triggers/{id}/dlq.
type ListTriggerDeadLetterResponse struct {
	Records []TriggerDeadLetter `json:"records"`
}

// CreateTriggerBatchRequest is the body of POST
// /v1/triggers:batch_create.
type CreateTriggerBatchRequest struct {
	AppID        string `json:"app_id"`
	ManifestYAML string `json:"manifest_yaml"`
}

// TriggerMetricsResponse is the body of GET /v1/triggers/{id}/metrics.
type TriggerMetricsResponse struct {
	TriggerID       string `json:"trigger_id"`
	PendingCount    int    `json:"pending_count"`
	ClaimedCount    int    `json:"claimed_count"`
	SucceededCount  int    `json:"succeeded_count"`
	RetryCount      int    `json:"retry_count"`
	DeadLetterCount int    `json:"dead_letter_count"`
}

// --- Jobs (issue #1184 Workstream A) ----------------------------------------
// Mirrors the canonical Job DTOs in pkg/api/dto.go. Field tags + ordering
// + omitempty are part of the wire contract — the spec_compliance_test
// gate (TestSpecCompliance in scripts/ci/speccompliance) pins the OpenAPI schema's
// `required` arrays, so any drift between this file and pkg/api/dto.go
// breaks the gatewayd-public edge case.

// CreateJobRequest is the body of POST /v1/jobs.
type CreateJobRequest struct {
	SchedulePolicy *SchedulePolicy   `json:"schedule_policy,omitempty"`
	FailureRules   *FailureRules     `json:"failure_rules,omitempty"`
	Name           string            `json:"name"`
	Kind           string            `json:"kind,omitempty"`
	Schedule       string            `json:"schedule,omitempty"`
	Timezone       string            `json:"timezone,omitempty"`
	ImageRef       string            `json:"image_ref"`
	Command        []string          `json:"command"`
	EnvOverrides   map[string]string `json:"env_overrides,omitempty"`
	RAMMB          int               `json:"ram_mb,omitempty"`
	TaskTimeoutSec int               `json:"task_timeout_sec,omitempty"`
	MaxParallelism int               `json:"max_parallelism,omitempty"`
	RetryMax       int               `json:"retry_max,omitempty"`
}

// UpdateJobRequest is the body of PATCH /v1/jobs/{name}.
type UpdateJobRequest struct {
	SchedulePolicy *SchedulePolicy   `json:"schedule_policy,omitempty"`
	FailureRules   *FailureRules     `json:"failure_rules,omitempty"`
	ImageRef       *string           `json:"image_ref,omitempty"`
	Command        []string          `json:"command,omitempty"`
	EnvOverrides   map[string]string `json:"env_overrides,omitempty"`
	RAMMB          *int              `json:"ram_mb,omitempty"`
	TaskTimeoutSec *int              `json:"task_timeout_sec,omitempty"`
	MaxParallelism *int              `json:"max_parallelism,omitempty"`
	RetryMax       *int              `json:"retry_max,omitempty"`
	Status         *string           `json:"status,omitempty"`
	Schedule       *string           `json:"schedule,omitempty"`
	Timezone       *string           `json:"timezone,omitempty"`
}

// CreateJobRunRequest is the body of POST /v1/jobs/{name}/runs.
type CreateJobRunRequest struct {
	FailureRules        *FailureRules     `json:"failure_rules,omitempty"`
	Tasks               int               `json:"tasks"`
	Parallelism         *int              `json:"parallelism,omitempty"`
	RetryMax            *int              `json:"retry_max,omitempty"`
	TaskTimeoutSec      *int              `json:"task_timeout_sec,omitempty"`
	EnvOverrides        map[string]string `json:"env_overrides,omitempty"`
	Arguments           *[]string         `json:"arguments,omitempty"`
	Inputs              []JobRunInput     `json:"inputs,omitempty"`
	InputManifestURI    string            `json:"input_manifest_uri,omitempty"`
	InputManifestSHA256 string            `json:"input_manifest_sha256,omitempty"`
	ExecutionClass      string            `json:"execution_class,omitempty"`
	FailurePolicy       string            `json:"failure_policy,omitempty"`
	EligibleAt          *time.Time        `json:"eligible_at,omitempty"`
	LatestStartAt       *time.Time        `json:"latest_start_at,omitempty"`
}

type JobRunInput struct {
	ID  string `json:"input_id"`
	Ref string `json:"input_ref"`
}

// JobResponse is the wire projection of state.Job.
type JobResponse struct {
	SchedulePolicy  *SchedulePolicy   `json:"schedule_policy,omitempty"`
	FailureRules    *FailureRules     `json:"failure_rules,omitempty"`
	ID              string            `json:"id"`
	AccountID       string            `json:"account_id"`
	Name            string            `json:"name"`
	Kind            string            `json:"kind"`
	Schedule        string            `json:"schedule,omitempty"`
	Timezone        string            `json:"timezone,omitempty"`
	LastScheduledAt string            `json:"last_scheduled_at,omitempty"`
	ImageRef        string            `json:"image_ref"`
	Command         []string          `json:"command"`
	EnvOverrides    map[string]string `json:"env_overrides,omitempty"`
	RAMMB           int               `json:"ram_mb"`
	TaskTimeoutSec  int               `json:"task_timeout_sec"`
	MaxParallelism  int               `json:"max_parallelism"`
	RetryMax        int               `json:"retry_max"`
	Status          string            `json:"status"`
	CreatedAt       string            `json:"created_at"`
	UpdatedAt       string            `json:"updated_at"`
}

// JobRunResponse is the wire projection of state.JobRun.
type JobRunResponse struct {
	ID                          string            `json:"id"`
	JobID                       string            `json:"job_id"`
	AccountID                   string            `json:"account_id"`
	TriggerKind                 string            `json:"trigger_kind"`
	OccurrenceID                string            `json:"occurrence_id,omitempty"`
	StartDeadlineAt             *time.Time        `json:"start_deadline_at,omitempty"`
	FailureRules                *FailureRules     `json:"failure_rules,omitempty"`
	EnvOverrides                map[string]string `json:"env_overrides,omitempty"`
	Tasks                       int               `json:"tasks"`
	InputManifestVersion        int               `json:"input_manifest_version"`
	InputDigest                 string            `json:"input_digest,omitempty"`
	InputManifestURI            string            `json:"input_manifest_uri,omitempty"`
	InputManifestSHA256         string            `json:"input_manifest_sha256,omitempty"`
	Parallelism                 int               `json:"parallelism"`
	ExecutionClass              string            `json:"execution_class"`
	FailurePolicy               string            `json:"failure_policy"`
	EligibleAt                  string            `json:"eligible_at,omitempty"`
	LatestStartAt               string            `json:"latest_start_at,omitempty"`
	RetryMax                    int               `json:"retry_max"`
	TaskTimeoutSec              int               `json:"task_timeout_sec"`
	Command                     []string          `json:"command,omitempty"`
	ImageRefSnapshot            string            `json:"image_ref_snapshot,omitempty"`
	ImageResolvedDigestSnapshot string            `json:"image_resolved_digest_snapshot,omitempty"`
	RAMMBSnapshot               int               `json:"ram_mb_snapshot,omitempty"`
	EffectiveEnvSnapshot        map[string]string `json:"effective_env_snapshot,omitempty"`
	SourceRunID                 string            `json:"source_run_id,omitempty"`
	AggregateStatus             string            `json:"aggregate_status"`
	TasksSucceeded              int               `json:"tasks_succeeded"`
	TasksFailed                 int               `json:"tasks_failed"`
	TasksCancelled              int               `json:"tasks_cancelled"`
	TasksRunning                int               `json:"tasks_running"`
	DeadLetterCount             int               `json:"dead_letter_count"`
	StartedAt                   string            `json:"started_at,omitempty"`
	FinishedAt                  string            `json:"finished_at,omitempty"`
	CreatedAt                   string            `json:"created_at"`
}

// JobTaskResponse is the wire projection of state.JobTask.
// LeaseToken is intentionally OMITTED (internal dispatch primitive).
type JobTaskResponse struct {
	WorkDecision    *WorkDecision   `json:"work_decision,omitempty"`
	OutcomeCode     string          `json:"outcome_code,omitempty"`
	RunID           string          `json:"run_id"`
	TaskIndex       int             `json:"task_index"`
	InputID         string          `json:"input_id,omitempty"`
	InputRef        string          `json:"input_ref,omitempty"`
	SourceTaskIndex *int            `json:"source_task_index,omitempty"`
	OutputManifest  json.RawMessage `json:"output_manifest,omitempty"`
	Status          string          `json:"status"`
	Attempt         int             `json:"attempt"`
	InstanceID      string          `json:"instance_id,omitempty"`
	ErrorClass      string          `json:"error_class,omitempty"`
	ErrorMessage    string          `json:"error_message,omitempty"`
	ExitCode        int             `json:"exit_code,omitempty"`
	StartedAt       string          `json:"started_at,omitempty"`
	FinishedAt      string          `json:"finished_at,omitempty"`
	CreatedAt       string          `json:"created_at"`
}

// JobTaskLogResponse is the body of GET /v1/jobs/{name}/runs/{id}/
// tasks/{idx}/logs.
type JobTaskLogResponse struct {
	TaskStatus string `json:"task_status"`
	LogContent string `json:"log_content"`
	Truncated  bool   `json:"truncated"`
	MaxBytes   int    `json:"max_bytes"`
}

type JobTaskAttemptResponse struct {
	WorkDecision   *WorkDecision   `json:"work_decision,omitempty"`
	OutcomeCode    string          `json:"outcome_code,omitempty"`
	RunID          string          `json:"run_id"`
	TaskIndex      int             `json:"task_index"`
	Attempt        int             `json:"attempt"`
	InputID        string          `json:"input_id,omitempty"`
	InputRef       string          `json:"input_ref,omitempty"`
	Status         string          `json:"status"`
	InstanceID     string          `json:"instance_id,omitempty"`
	ErrorClass     string          `json:"error_class,omitempty"`
	ErrorMessage   string          `json:"error_message,omitempty"`
	ExitCode       *int            `json:"exit_code,omitempty"`
	StartedAt      string          `json:"started_at,omitempty"`
	FinishedAt     string          `json:"finished_at"`
	LogContent     string          `json:"log_content"`
	LogTruncated   bool            `json:"log_truncated"`
	OutputManifest json.RawMessage `json:"output_manifest,omitempty"`
}

type ListJobTaskAttemptsResponse struct {
	Attempts   []JobTaskAttemptResponse `json:"attempts"`
	Limit      int                      `json:"limit"`
	Offset     int                      `json:"offset"`
	NextOffset int                      `json:"next_offset"`
}

type JobArtifactDownloadResponse struct {
	Name       string `json:"name"`
	SizeBytes  int64  `json:"size_bytes"`
	SHA256     string `json:"sha256"`
	VerifiedAt string `json:"verified_at"`
	Download   struct {
		URL       string            `json:"url"`
		Method    string            `json:"method"`
		Headers   map[string]string `json:"headers"`
		ExpiresAt time.Time         `json:"expires_at"`
	} `json:"download"`
}

// JobTaskRetryResponse is returned by POST
// /v1/jobs/{name}/runs/{id}/tasks/{idx}/retry.
type JobTaskRetryResponse struct {
	Task          JobTaskResponse `json:"task"`
	Run           JobRunResponse  `json:"run"`
	RetriedAt     string          `json:"retried_at"`
	NextAttemptAt string          `json:"next_attempt_at"`
}

// ListJobsResponse is the body of GET /v1/jobs.
type ListJobsResponse struct {
	Jobs       []JobResponse `json:"jobs"`
	Limit      int           `json:"limit"`
	Offset     int           `json:"offset"`
	NextOffset int           `json:"next_offset"`
	Total      int           `json:"total"`
}

// ListJobRunsResponse is the body of GET /v1/jobs/{name}/runs.
type ListJobRunsResponse struct {
	Runs       []JobRunResponse `json:"runs"`
	Limit      int              `json:"limit"`
	Offset     int              `json:"offset"`
	NextOffset int              `json:"next_offset"`
	Total      int              `json:"total"`
}

// ListJobTasksResponse is the body of GET /v1/jobs/{name}/runs/{id}/tasks.
type ListJobTasksResponse struct {
	Tasks      []JobTaskResponse `json:"tasks"`
	Limit      int               `json:"limit"`
	Offset     int               `json:"offset"`
	NextOffset int               `json:"next_offset"`
	Total      int               `json:"total"`
}

// JobRunCancelledResponse is the body of POST /v1/jobs/{name}/runs/{id}/cancel.
type JobRunCancelledResponse struct {
	Run         JobRunResponse `json:"run"`
	CancelledAt string         `json:"cancelled_at"`
}

// JobDeletedResponse is the body of DELETE /v1/jobs/{name}.
type JobDeletedResponse struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	DeletedAt string `json:"deleted_at"`
}

// CancelDeploymentRequest is the optional body of POST
// /v1/apps/{slug}/deployments/{id}/cancel. Reason must be one of
// the closed CancelReason values (empty → "user" server-side).
type CancelDeploymentRequest struct {
	Reason string `json:"reason,omitempty"`
}

// CancelDeploymentResponse is the wire shape for POST
// /v1/apps/{slug}/deployments/{id}/cancel. CancelledAt is the
// RFC3339 timestamp; CancelledBuilds is the list of
// cascade-cancelled build IDs (empty when no builds were
// in-flight).
type CancelDeploymentResponse struct {
	ID              string    `json:"id"`
	Status          string    `json:"status"`
	CancelledAt     time.Time `json:"cancelled_at"`
	CancelReason    string    `json:"cancel_reason"`
	CancelledBuilds []string  `json:"cancelled_builds"`
}

// ReorderDeploymentResponse is the wire shape for POST
// /v1/deployments/{id}/reorder. Priority is the server-applied
// value (echo of the request body after the row flip).
type ReorderDeploymentResponse struct {
	ID       string `json:"id"`
	Priority int    `json:"priority"`
}

// ClearObsoleteReport is the response shape for POST
// /v1/apps/{slug}/deployments/clear-obsolete. Count is the
// number of soft-deleted rows in this call; OlderThan echoes the
// cutoff the store applied (default 168h).
type ClearObsoleteReport struct {
	AppSlug   string `json:"app_slug"`
	Count     int    `json:"count"`
	OlderThan string `json:"older_than"`
}

type ManagedOperationResult struct {
	Version int                      `json:"gregale_operation_result"`
	Result  json.RawMessage          `json:"result"`
	Effects []ManagedOperationEffect `json:"effects"`
}

// OperationEffectRecord correlates immutable effect identity with the existing
// webhook ledger. Unavailable means the delivery history was deleted or pruned.
type OperationEffectRecord struct {
	RehearsalRunID string `json:"rehearsal_run_id,omitempty"`
	ID             string `json:"id"`
	Name           string `json:"name"`
	Generation     int64  `json:"generation"`
	WebhookID      string `json:"webhook_id,omitempty"`
	DeliveryID     string `json:"delivery_id,omitempty"`
	Type           string `json:"type,omitempty"`
	Status         string `json:"status"`
	Attempt        int    `json:"attempt"`
	LastError      string `json:"last_error,omitempty"`
}

// OperationEffectPayload is the data in an operation.effect webhook. Scope and
// identifiers are supplied by the control plane, not the handler response.
type OperationEffectPayload struct {
	OperationID      string          `json:"operation_id"`
	AppID            string          `json:"app_id"`
	PlatformTenantID string          `json:"platform_tenant_id,omitempty"`
	Generation       int64           `json:"generation"`
	Name             string          `json:"name"`
	Type             string          `json:"type"`
	Data             json.RawMessage `json:"data"`
}

type ManagedOperationEffect struct {
	Name      string          `json:"name"`
	Payload   json.RawMessage `json:"payload"`
	WebhookID string          `json:"webhook_id"`
	Type      string          `json:"type"`
}

type InvokeWork struct {
	Policy      string          `json:"policy"`
	Key         json.RawMessage `json:"key"`
	FairnessKey json.RawMessage `json:"fairness_key,omitempty"`
}

// ServiceRolloutHandoffResponse exposes the durable scheduler barrier state
// for readiness-gated service deployments. Gateway lists contain registered
// node names only; request or customer identifiers are never used as metric
// labels or placed in this status payload.
type ServiceRolloutHandoffResponse struct {
	BindingsCheck           *ServiceRolloutBindingGate `json:"bindings_check,omitempty"`
	Action                  string                     `json:"action"`
	Phase                   string                     `json:"phase"`
	PredecessorDeploymentID string                     `json:"predecessor_deployment_id,omitempty"`
	Generation              int64                      `json:"generation,omitempty"`
	ExpectedGateways        []string                   `json:"expected_gateways,omitempty"`
	AcknowledgedGateways    []string                   `json:"acknowledged_gateways,omitempty"`
	MissingGateways         []string                   `json:"missing_gateways,omitempty"`
	RetryCount              int                        `json:"retry_count"`
	LastError               string                     `json:"last_error,omitempty"`
	Reason                  string                     `json:"reason,omitempty"`
	StartedAt               *time.Time                 `json:"started_at,omitempty"`
	UpdatedAt               *time.Time                 `json:"updated_at,omitempty"`
	AcknowledgedAt          *time.Time                 `json:"acknowledged_at,omitempty"`
	CompletedAt             *time.Time                 `json:"completed_at,omitempty"`
}

type EventOrderingBlocker struct {
	EventSource    string     `json:"event_source"`
	EventID        string     `json:"event_id"`
	SubscriptionID string     `json:"subscription_id"`
	AcceptedAt     time.Time  `json:"accepted_at"`
	State          string     `json:"state"`
	NextAttemptAt  *time.Time `json:"next_attempt_at,omitempty"`
	AgeSeconds     float64    `json:"age_seconds"`
	ReceiptURL     string     `json:"receipt_url"`
}

type EventBacklogRecipient struct {
	DeliveryControlReason string                `json:"-"`
	OrderingBlocker       *EventOrderingBlocker `json:"ordering_blocker,omitempty"`
	EventSource           string                `json:"event_source"`
	EventID               string                `json:"event_id"`
	EventType             string                `json:"event_type"`
	AcceptedAt            time.Time             `json:"accepted_at"`
	AppID                 string                `json:"app_id"`
	AppSlug               string                `json:"app_slug"`
	TargetAvailable       bool                  `json:"target_available"`
	SubscriptionID        string                `json:"subscription_id"`
	ConsumerKind          string                `json:"consumer_kind"`
	Origin                string                `json:"origin"`
	WorkflowName          string                `json:"workflow_name,omitempty"`
	RoutingMode           string                `json:"routing_mode"`
	State                 string                `json:"state"`
	CapacityScope         string                `json:"capacity_scope,omitempty"`
	Attempts              int                   `json:"attempts"`
	CapacityDeferrals     int                   `json:"capacity_deferrals"`
	NextAttemptAt         *time.Time            `json:"next_attempt_at,omitempty"`
	LeaseUntil            *time.Time            `json:"lease_until,omitempty"`
	PendingAgeSeconds     float64               `json:"pending_age_seconds"`
	WaitingReason         string                `json:"waiting_reason"`
	ReceiptURL            string                `json:"receipt_url"`
	FanoutHistoryURL      string                `json:"fanout_history_url,omitempty"`
}

type EventBacklogConsumer struct {
	PendingWaitingReasons             map[string]int64 `json:"pending_waiting_reasons,omitempty"`
	CapacityConsumerWaitingRecipients int64            `json:"capacity_consumer_waiting_recipients"`
	CapacityAppWaitingRecipients      int64            `json:"capacity_app_waiting_recipients"`
	CapacityAccountWaitingRecipients  int64            `json:"capacity_account_waiting_recipients"`
	OrderingWaitingRecipients         int64            `json:"ordering_waiting_recipients"`
	AppID                             string           `json:"app_id"`
	AppSlug                           string           `json:"app_slug"`
	TargetAvailable                   bool             `json:"target_available"`
	SubscriptionID                    string           `json:"subscription_id"`
	ConsumerKind                      string           `json:"consumer_kind"`
	WaitingRecipients                 int64            `json:"waiting_recipients"`
	PendingRecipients                 int64            `json:"pending_recipients"`
	ProcessingRecipients              int64            `json:"processing_recipients"`
	CapacityWaitingRecipients         int64            `json:"capacity_waiting_recipients"`
	OldestAcceptedAt                  time.Time        `json:"oldest_accepted_at"`
	OldestAgeSeconds                  float64          `json:"oldest_age_seconds"`
}

// Counts cover matching live recipients, independently of the recipient page.
// WindowAt anchors acceptance/age filtering; ObservedAt describes this read.
type EventBacklogResponse struct {
	ObservedAt           time.Time               `json:"observed_at"`
	WindowAt             time.Time               `json:"window_at"`
	Coverage             string                  `json:"coverage"`
	Recipients           []EventBacklogRecipient `json:"recipients"`
	Consumers            []EventBacklogConsumer  `json:"consumers"`
	UnattributedReceipts int64                   `json:"unattributed_receipts"`
	NextAfter            string                  `json:"next_after,omitempty"`
	NextConsumersAfter   string                  `json:"next_consumers_after,omitempty"`
}
