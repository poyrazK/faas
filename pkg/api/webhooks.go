package api

// Outbound webhook DTOs (issue #476 / ADR-076).
//
// Plaintext webhook_secret only appears in create, update, and rotate
// request bodies; the response shape (AppWebhookResponse)
// carries a masked constant (AppWebhookSecretMasked) — same posture
// as pkg/api/alerts.go.
//
// Naming mirrors the alert resource shape so the CLI (cmd/gregale)
// and the dashboard can use the same JSON tags verbatim. Update uses
// pointer-everything optionals for the partial-update pattern.
//
// Closed-set vocabularies (retry_policy / event) are typed as plain
// strings here so the DTO file can stay in pkg/api without dragging
// the pkg/state dependency into the cycle. The handler in cmd/apid
// validates each field against the corresponding state.* closed set
// and rejects drift with 400 ErrAppWebhookInvalid.

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"time"
)

// RedactURLUserinfo replaces the credentials in a URL's userinfo
// (https://user:pass@host) with "redacted" so a stored webhook target is never
// shown or audited with them. Webhook targets with userinfo are refused since
// prod hunt r81 (2026-11-28); rows created before then still carry it. A value
// that does not parse, or has no userinfo, is returned unchanged.
func RedactURLUserinfo(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	u.User = url.User("redacted")
	return u.String()
}

// AppWebhookSecretMaxBytes bounds the plaintext webhook_secret the
// customer may submit on create / update. 256 mirrors the alert-rule
// cap (AlertRuleWebhookSecretMaxBytes) — generous for pasted values
// from secret managers, rejects megabyte uploads.
const AppWebhookSecretMaxBytes = 256

// AppWebhookSecretNamespace is the secretbox namespace an app webhook's
// signing secret is sealed under; schedd's dispatcher accepts no other.
const AppWebhookSecretNamespace = "APP_WEBHOOK"

// AppWebhookSecretMasked is the literal returned in every response
// shape that carries the webhook_secret field. Never echo the
// plaintext back to the customer — same posture as
// pkg/api/alerts.go.
const AppWebhookSecretMasked = "***"

// AllowedAppWebhookRetryPolicies is the closed set for the
// `retry_policy` field. Must match state.AppWebhookRetryPolicy's
// enumerated values byte-for-byte; the handler validates membership
// before persisting.
var AllowedAppWebhookRetryPolicies = []string{"default", "aggressive", "none"}

// DeliverAppEventRequest is the application-outbox contract. Destination is
// either a webhook subscription id or the exact target URL of a webhook
// already registered for the source app. The configured subscription supplies
// signing, delivery-format, and retry policy.
type DeliverAppEventRequest struct {
	Destination string          `json:"destination"`
	Type        string          `json:"type"`
	Data        json.RawMessage `json:"data"`
}

// DeliverAppEventResponse confirms that an outbound delivery is durably
// queued in the existing webhook ledger.
type DeliverAppEventResponse struct {
	ID          string `json:"id"`
	WebhookID   string `json:"webhook_id"`
	Destination string `json:"destination"`
	Event       string `json:"event"`
	Status      string `json:"status"`
	StatusURL   string `json:"status_url"`
}

// AllowedAppWebhookDeliveryFormats is the closed set for the
// `delivery_format` field. `json` preserves the historical Gregale envelope;
// `cloudevents` opts a subscription into CloudEvents 1.0 structured mode.
var AllowedAppWebhookDeliveryFormats = []string{"json", "cloudevents"}

// AllowedAppWebhookEvents is the closed set for events a customer may select
// on a new or updated subscription. Keep this list limited to events with a
// production producer (pkg/webhook.Emit or a transactional status trigger);
// accepting a future event before its source-of-truth producer exists creates
// a subscription that can never fire.
//
// The delivery ledger intentionally retains its wider historical enum so old
// rows remain readable during upgrades.
var AllowedAppWebhookEvents = []string{
	"realtime.replay_job.completed",
	"realtime.replay_job.cancelled",
	"realtime.replay_job.processing_failed",

	"realtime.channel.published",
	"realtime.channel.acknowledged",
	"realtime.consumer_group.dead_lettered",
	"realtime.consumer_group.dead_letter_expiring",
	"realtime.consumer_group.delivery_expired",
	"realtime.consumer_group.worker_lost",
	"realtime.consumer_group.worker_recovered",
	"realtime.consumer_group.circuit_opened",
	"realtime.consumer_group.circuit_half_open",
	"realtime.consumer_group.circuit_closed",
	"realtime.consumer_group.lag_exceeded",
	"realtime.consumer_group.lag_recovered",
	"realtime.schedule.published", "realtime.schedule.failed", "realtime.schedule.skipped",
	"realtime.notification.sent",
	"realtime.notification.failed",
	"realtime.notification.expired",
	"realtime.notification.cancelled",
	"realtime.notification.superseded",

	"realtime.message.read",
	"realtime.inbox.acknowledged", "realtime.inbox.gap", "realtime.inbox.fallback_required",
	"profile.route_regressed", "profile.route_recovered",
	"profile.capture_ready", "profile.capture_oom_linked",
	"operation.effect",
	"app.parked", "app.woken",
	"app.health.changed",
	"deployment.live", "deployment.failed",
	ReleaseEventLossWebhookEvent,
	ReleaseEventExecutionFailureWebhook,
	ReleaseEventRoutingDriftWebhook,
	ReleaseEventRoutingRestoredWebhook,
	ReleaseEventRoutingReceiptUpdatedWebhook,
	ReleaseEventRoutingRecoveryFinishedWebhook,
	ReleaseEventRoutingRetryBatchFinishedWebhook,
	ReleaseEventRoutingRetryHandlerFinishedWebhook,
	ReleaseEventRoutingHandlerRetrySelectionFinishedWebhook,
	ReleaseEventRoutingHandlerRetryProtectionExpiringWebhook,
	"rollout.completed", "rollout.aborted", ReleaseNotesReadyWebhookEvent, RolloutOutcomeRecordedWebhookEvent, RolloutInvestigationReadyWebhookEvent,
	"job.finished",
	PostgresBackupFirstRunWebhookEvent,
	PostgresBackupFirstRunOverdueWebhookEvent,
	PostgresBackupScheduleRecoveryWebhookEvent,
	PostgresPromotionQueryRegressionWebhookEvent,
	"operation.finished",
	"usage_statement.finalized",
	"consumer.usage_threshold",
	"consumer.signed_up",
	"consumer.plan_changed",
	"consumer.closed",
	WebhookEventConsumerMemberJoined, WebhookEventConsumerMemberRemoved,
	"mcp.contract.changed",
	"outbound.ai_budget.threshold",
	"outbound.ai_quality.drift",
	"debug.regression.detected", "debug.regression.resolved",
	"routes.requirements.changed", "routes.requirements.violated",
	"routes.requirements.recovered",
	"routes.health.blocked", "routes.health.resumed", "routes.health.aborted",
	"routes.monitor.violated", "routes.monitor.escalated", "routes.monitor.recovered",
	"routes.insight.detected", "routes.insight.resolved",
	"issue.created", "issue.assigned", "issue.resolved", "issue.reopened", "issue.ignored", "issue.regressed", "issue.impact_threshold_reached", "issue.frequency_threshold_reached", "issue.compound_threshold_reached", "issue.tracker_sync.attention", "issue.tracker_sync.recovered",
	"workflow.finished", "stored_workflow.paused",
	"event_recovery.completed", "event_recovery.cancelled", "event_recovery.expired", "event_recovery.execution_finished",
	"event_recovery.execution_attention",
	"stored_workflow.recovery_review_ready", "stored_workflow.recovery_review_finished",
	"stored_workflow.recovery_polling_status", "stored_workflow.recovery_policy_paused", "stored_workflow.recovery_queue_blocked",
	"stored_workflow.recovery_health_alert", "stored_workflow.recovery_health_recovered",
	DataAPIChangeWebhookEvent,
}

// Account receivers intentionally cannot use the app-level all-events
// wildcard. Their filter is a non-empty subset of these account release and
// environment events.
var AllowedAccountReleaseWebhookEvents = []string{
	"deployment.live", "deployment.failed", "rollout.completed", "rollout.aborted", ReleaseNotesReadyWebhookEvent,
	"environment.gitops.changed",
	AgentApprovalRequestedWebhookEvent, AgentApprovalApprovedWebhookEvent, AgentApprovalDeniedWebhookEvent,
	AgentConnectionPausedWebhookEvent,
}

// Agent approval events (ADR-20261107140000 §4): an agent key's request waits
// for a person, and a person approved or denied it. Expiry is not an event.
const (
	AgentApprovalRequestedWebhookEvent = "agent.approval.requested"
	AgentApprovalApprovedWebhookEvent  = "agent.approval.approved"
	AgentApprovalDeniedWebhookEvent    = "agent.approval.denied"
)

// AgentConnectionPausedWebhookEvent reaches account receivers when an agent
// connection's failure breaker pauses its writes, at most once per
// connection per AgentFailureBreakerNotifyCooldown (ADR-20261213183141 §4).
const AgentConnectionPausedWebhookEvent = "agent.connection.paused"

// AgentConnectionPausedWebhookPayload is the payload of an
// agent.connection.paused delivery. It never carries request or response
// bodies.
type AgentConnectionPausedWebhookPayload struct {
	KeyID       string `json:"key_id"`
	OrgID       string `json:"org_id,omitempty"`
	AgentName   string `json:"agent_name"`
	Failures    int    `json:"failures"`
	LastMethod  string `json:"last_method"`
	LastPath    string `json:"last_path"`
	LastStatus  int    `json:"last_status"`
	PausedUntil string `json:"paused_until"`
}

// AgentApprovalWebhookPayload is the payload of an agent.approval.* delivery.
// It never carries the request body.
type AgentApprovalWebhookPayload struct {
	ApprovalID string `json:"approval_id"`
	KeyID      string `json:"key_id"`
	OrgID      string `json:"org_id,omitempty"`
	Category   string `json:"category"`
	Method     string `json:"method"`
	Path       string `json:"path"`
	Status     string `json:"status"`
	ExpiresAt  string `json:"expires_at"`
	// ReviewURL is set on agent.approval.requested.
	ReviewURL string `json:"review_url,omitempty"`
	DecidedAt string `json:"decided_at,omitempty"`
	// Note is the person's reason on agent.approval.denied, when given.
	Note string `json:"note,omitempty"`
	// Reason is what the agent said the request is for, when it said
	// (ADR-20261110182236). Untrusted agent text.
	Reason string `json:"reason,omitempty"`
}

// AgentRunFinishedWebhookEvent reaches account receivers when an agent run
// ends in any terminal state (ADR-20261027090010 §8). Only accounts in the agent_runs
// rollout may subscribe; it stays out of the CLI and the public spec until
// launch.
const AgentRunFinishedWebhookEvent = "agent_run.finished"

// AgentRunApprovalRequestedWebhookEvent reaches account receivers when a
// run's tool call waits for the seller's decision (ADR-20261027090016
// amendment 2). Like agent_run.finished, it stays out of the CLI and the
// public spec until launch.
const AgentRunApprovalRequestedWebhookEvent = "agent_run.approval_requested"

// AgentRunToolCallRequestedWebhookEvent reaches account receivers when a run
// calls a tool that the account's own code runs (ADR-20261227160000 §2).
const AgentRunToolCallRequestedWebhookEvent = "agent_run.tool_call_requested"

// Conversation events (ADR-20261224213000 amendment 7) reach account
// receivers when a user's message ends. Each message ends in one of them: the
// agent answered or asked a question, or no answer comes because its turn
// failed, was stopped or never started.
const (
	AgentConversationRepliedWebhookEvent       = "agent_conversation.replied"
	AgentConversationMessageFailedWebhookEvent = "agent_conversation.message_failed"
)

// Tenant connection events (ADR-20261027090017 amendment 1): a customer
// connected an account, or has to connect it again.
const (
	TenantConnectionConnectedWebhookEvent         = "tenant_connection.connected"
	TenantConnectionReconnectRequiredWebhookEvent = "tenant_connection.reconnect_required"
)

// AllowedAccountAgentWebhookEvents are the account events hosted agents add.
var AllowedAccountAgentWebhookEvents = []string{AgentRunFinishedWebhookEvent, AgentRunApprovalRequestedWebhookEvent,
	AgentRunToolCallRequestedWebhookEvent,
	AgentConversationRepliedWebhookEvent, AgentConversationMessageFailedWebhookEvent,
	TenantConnectionConnectedWebhookEvent, TenantConnectionReconnectRequiredWebhookEvent,
	AgentSchedulePausedWebhookEvent, AgentCustomerLimitWebhookEvent, AgentChargeDisputedWebhookEvent,
	AgentPurchasePaidWebhookEvent, AgentPurchaseRefusedWebhookEvent, AgentPurchaseUnknownWebhookEvent, AgentPurchaseNotPaidWebhookEvent}

// AllowedAccountSandboxWebhookEvents are the sandbox lifecycle, pipeline, job, action
// and recording events account receivers may name (ADR-20261210083328). The
// same events reach the account's bus as source gregale.sandboxes.
var AllowedAccountSandboxWebhookEvents = []string{
	SandboxEventReady, SandboxEventPaused, SandboxEventResumed, SandboxEventEnded, SandboxEventExpiring,
	SandboxEventJobFinished, SandboxEventActionFinished, SandboxEventRecordingFinished, SandboxEventRunFinished,
	SandboxEventPipelineFinished, SandboxEventPipelineSuperseded, SandboxEventStageRetryScheduled, SandboxEventPipelineBudgetExceeded,
}

// ReservedAppWebhookEvent reports whether typ names an event Gregale itself
// delivers to webhooks. An app's explicit outbox delivery cannot use one: it
// is signed with the same secret and sent with the same envelope and
// headers, so a receiver could not tell it from Gregale's own event
// (event-driven hunt #16). Account run events and every platform-tenant
// event (the platform_tenant. prefix, whose names live in pkg/state) are
// reserved too, since a receiver URL can sit behind more than one scope.
func ReservedAppWebhookEvent(typ string) bool {
	if strings.HasPrefix(typ, ReservedPlatformTenantWebhookEventPrefix) {
		return true
	}
	for _, set := range [][]string{AllowedAppWebhookEvents, AllowedAccountReleaseWebhookEvents, AllowedAccountAgentWebhookEvents, AllowedAccountRunWebhookEvents, AllowedAccountSandboxWebhookEvents, ProductWebhookEvents, DatadogWebhookEvents} {
		if slices.Contains(set, typ) {
			return true
		}
	}
	return false
}

// ReservedPlatformTenantWebhookEventPrefix names Gregale's platform-tenant
// webhook events (platform_tenant.statement.finalized, ...).
const ReservedPlatformTenantWebhookEventPrefix = "platform_tenant."

// DeploymentLiveWebhookPayload is the payload stored for a deployment.live
// delivery. The delivery id in the webhook envelope is stable across retries.
type DeploymentLiveWebhookPayload struct {
	AppID        string `json:"app_id"`
	DeploymentID string `json:"deployment_id"`
	Status       string `json:"status"`
	// Environment is the environment the deployment serves (`production`
	// for the default scope), so a receiver can ignore staging releases
	// (prod hunt r109). Older deliveries omit it.
	Environment string `json:"environment,omitempty"`
}

// DeploymentWebhookEnvironment names the environment a deployment scope
// serves in lifecycle webhook payloads, as the database trigger does.
func DeploymentWebhookEnvironment(scope string) string {
	if scope == "" || scope == "default" || scope == "production" {
		return "production"
	}
	return scope
}

// DeploymentFailedWebhookPayload is the payload stored for a deployment.failed
// delivery. Optional fields preserve the build explainer details when present.
type DeploymentFailedWebhookPayload struct {
	AppID        string   `json:"app_id"`
	DeploymentID string   `json:"deployment_id"`
	Status       string   `json:"status"`
	Environment  string   `json:"environment,omitempty"`
	ErrorCode    string   `json:"error_code,omitempty"`
	ErrorHint    string   `json:"error_hint,omitempty"`
	ErrorWhy     string   `json:"error_why,omitempty"`
	ErrorFix     string   `json:"error_fix,omitempty"`
	RelevantLogs []string `json:"relevant_logs,omitempty"`
}

// RolloutCompletedWebhookPayload is the payload stored when a deployment's
// configured rollout completes. Explicit traffic splits can complete below
// 100%, so consumers must read TrafficPercent rather than assume full traffic.
type RolloutCompletedWebhookPayload struct {
	AppID          string `json:"app_id"`
	DeploymentID   string `json:"deployment_id"`
	RolloutState   string `json:"rollout_state"`
	TrafficPercent int    `json:"traffic_percent"`
	CompletedAt    string `json:"completed_at"`
	// Decision is the advance evidence that completed the rollout (ADR-1447).
	Decision *RolloutDecision `json:"decision,omitempty"`
}

// RolloutAbortedWebhookPayload is the payload stored for a rollout.aborted
// delivery. Pre-live build failures emit deployment.failed instead.
type RolloutAbortedWebhookPayload struct {
	AppID          string `json:"app_id"`
	DeploymentID   string `json:"deployment_id"`
	RolloutState   string `json:"rollout_state"`
	TrafficPercent int    `json:"traffic_percent"`
	Reason         string `json:"reason"`
	AbortedAt      string `json:"aborted_at"`
	// Decision is the abort evidence when the circuit breaker or a recorded
	// manual or lease-expiry transition aborted the rollout (ADR-1447).
	Decision *RolloutDecision `json:"decision,omitempty"`
}

// ErrorNewWebhookPayload is the payload stored for an error.new delivery.
type ErrorNewWebhookPayload struct {
	AppID       string `json:"app_id"`
	Fingerprint string `json:"fingerprint"`
	Route       string `json:"route,omitempty"`
	Class       string `json:"class,omitempty"`
	Sample      string `json:"sample,omitempty"`
	FirstSeenAt string `json:"first_seen_at,omitempty"`
}

// JobFinishedWebhookPayload is the payload stored for a job.finished delivery.
type JobFinishedWebhookPayload struct {
	JobID      string `json:"job_id,omitempty"`
	RunID      string `json:"run_id,omitempty"`
	Status     string `json:"status"`
	FinishedAt string `json:"finished_at,omitempty"`
	AccountID  string `json:"account_id,omitempty"`
	DurationMS int64  `json:"duration_ms"`
}

// WorkflowFinishedWebhookPayload is the safe run metadata stored for a
// workflow.finished delivery. Run input, output, and error text stay out of
// the notification; consumers can use run_id to fetch authorized details.
type WorkflowFinishedWebhookPayload struct {
	AppID        string    `json:"app_id"`
	RunID        string    `json:"run_id"`
	WorkflowName string    `json:"workflow_name"`
	Status       string    `json:"status"`
	FinishedAt   time.Time `json:"finished_at"`
	ResumeCount  int       `json:"resume_count"`
}

// PreviewCreatedWebhookPayload is the payload stored for a preview.created
// delivery.
type PreviewCreatedWebhookPayload struct {
	AppID       string `json:"app_id,omitempty"`
	URL         string `json:"url"`
	PullRequest int    `json:"pull_request,omitempty"`
	CreatedAt   string `json:"created_at,omitempty"`
}

// BudgetThresholdWebhookPayload is the payload stored for a budget.threshold
// delivery.
type BudgetThresholdWebhookPayload struct {
	AppID         string  `json:"app_id,omitempty"`
	Pct           float64 `json:"pct"`
	Cap           int64   `json:"cap"`
	Metric        string  `json:"metric,omitempty"`
	ObservedCents int64   `json:"observed_cents,omitempty"`
	Period        string  `json:"period,omitempty"`
}

// APIConsumerUsageStatementFinalizedWebhookPayload is the immutable billing
// snapshot delivered when an API consumer usage statement becomes payable.
// It intentionally carries the complete statement so a customer can create
// its own invoice or entitlement without another Gregale API round trip.
type APIConsumerUsageStatementFinalizedWebhookPayload struct {
	AppID            string                                    `json:"app_id"`
	ConsumerID       string                                    `json:"consumer_id"`
	StatementID      string                                    `json:"statement_id"`
	PeriodStart      time.Time                                 `json:"period_start"`
	PeriodEnd        time.Time                                 `json:"period_end"`
	Currency         string                                    `json:"currency,omitempty"`
	BillableUnits    int64                                     `json:"billable_units"`
	UnpricedUnits    int64                                     `json:"unpriced_units"`
	AmountMillicents int64                                     `json:"amount_millicents"`
	Priced           bool                                      `json:"priced"`
	Buckets          []APIConsumerUsageStatementBucketResponse `json:"buckets"`
	AsOf             string                                    `json:"as_of"`
	FinalizedAt      time.Time                                 `json:"finalized_at"`
	// Prepaid credit drawn at finalization and what is left to bill
	// (ADR-1306).
	CreditAppliedMillicents int64 `json:"credit_applied_millicents"`
	AmountDueMillicents     int64 `json:"amount_due_millicents"`
}

// PlatformTenantStatementFinalizedWebhookPayload is the cross-app billing
// snapshot emitted once a platform tenant statement becomes payable.
type PlatformTenantStatementFinalizedWebhookPayload struct {
	PlatformTenantID string    `json:"platform_tenant_id"`
	ExternalRef      string    `json:"external_ref"`
	StatementID      string    `json:"statement_id"`
	Revision         int       `json:"revision"`
	Status           string    `json:"status"`
	PeriodStart      time.Time `json:"period_start"`
	PeriodEnd        time.Time `json:"period_end"`
	Currency         string    `json:"currency"`
	BillableUnits    int64     `json:"billable_units"`
	UnpricedUnits    int64     `json:"unpriced_units"`
	AmountMillicents int64     `json:"amount_millicents"`
	// CreditAppliedMillicents and AmountDueMillicents split the amount into
	// prepaid credit and what is left to invoice (ADR-20261019100331).
	CreditAppliedMillicents int64                                 `json:"credit_applied_millicents"`
	AmountDueMillicents     int64                                 `json:"amount_due_millicents"`
	Priced                  bool                                  `json:"priced"`
	Lines                   []PlatformTenantStatementLineResponse `json:"lines"`
	Fees                    []APIConsumerStatementFeeResponse     `json:"fees"`
	AsOf                    time.Time                             `json:"as_of"`
	FinalizedAt             time.Time                             `json:"finalized_at"`
}

// PlatformTenantHostnameVerifiedWebhookPayload records the ownership check
// transition for a hostname on a surface explicitly linked to a platform
// tenant. Verification proves DNS control only; it does not imply that a TLS
// certificate has been issued or that the hostname is routable.
type PlatformTenantHostnameVerifiedWebhookPayload struct {
	PlatformTenantID string    `json:"platform_tenant_id"`
	ExternalRef      string    `json:"external_ref"`
	SurfaceID        string    `json:"surface_id"`
	SurfaceName      string    `json:"surface_name"`
	AppID            string    `json:"app_id"`
	HostnameID       string    `json:"hostname_id"`
	Hostname         string    `json:"hostname"`
	VerifiedAt       time.Time `json:"verified_at"`
}

// PlatformTenantSurfaceCertificateChangedWebhookPayload records a persisted
// certificate-state transition for a surface explicitly linked to a platform
// tenant. It contains status and expiry metadata only, never certificate or
// private-key material or provider error text.
type PlatformTenantSurfaceCertificateChangedWebhookPayload struct {
	PlatformTenantID string     `json:"platform_tenant_id"`
	ExternalRef      string     `json:"external_ref"`
	SurfaceID        string     `json:"surface_id"`
	SurfaceName      string     `json:"surface_name"`
	AppID            string     `json:"app_id"`
	CertState        string     `json:"cert_state"`
	CertNotAfter     *time.Time `json:"cert_not_after"`
	ChangedAt        time.Time  `json:"changed_at"`
}

// PlatformTenantSurfaceDeploymentChangedWebhookPayload records a terminal
// deployment outcome for a surface explicitly linked to a platform tenant.
// It intentionally omits app/deployment IDs, source metadata, logs, and raw
// deployment errors. A failed latest attempt does not imply that no older
// deployment is currently serving traffic.
type PlatformTenantSurfaceDeploymentChangedWebhookPayload struct {
	PlatformTenantID string    `json:"platform_tenant_id"`
	ExternalRef      string    `json:"external_ref"`
	SurfaceID        string    `json:"surface_id"`
	SurfaceName      string    `json:"surface_name"`
	Revision         int       `json:"revision"`
	DeploymentStatus string    `json:"deployment_status"`
	StartedAt        time.Time `json:"started_at"`
	ChangedAt        time.Time `json:"changed_at"`
}

// PlatformTenantCustomerLifecycleWebhookPayload records a linked or
// offboarded app-local customer identity for a platform tenant. The stable
// customer_external_ref joins identities across apps; consumer_id and app_id
// identify the specific app-local row.
type PlatformTenantCustomerLifecycleWebhookPayload struct {
	PlatformTenantID    string    `json:"platform_tenant_id"`
	ExternalRef         string    `json:"external_ref"`
	ConsumerID          string    `json:"consumer_id"`
	AppID               string    `json:"app_id"`
	CustomerExternalRef string    `json:"customer_external_ref"`
	CustomerName        string    `json:"customer_name"`
	CustomerStatus      string    `json:"customer_status"`
	ChangedAt           time.Time `json:"changed_at"`
}

// PlatformTenantReconciliationAppliedWebhookPayload identifies a successful
// reconciliation receipt without duplicating its resource changes or any
// submitted desired state. Fetch the immutable receipt for full details.
type PlatformTenantReconciliationAppliedWebhookPayload struct {
	PlatformTenantID string    `json:"platform_tenant_id"`
	ExternalRef      string    `json:"external_ref"`
	ReceiptID        string    `json:"receipt_id"`
	PlanHash         string    `json:"plan_hash"`
	AppliedAt        time.Time `json:"applied_at"`
	ChangeCount      int       `json:"change_count"`
}

type CreatePlatformTenantWebhookRequest struct {
	TargetURL      string   `json:"target_url"`
	WebhookSecret  string   `json:"webhook_secret"`
	EventFilter    []string `json:"event_filter,omitempty"`
	RetryPolicy    string   `json:"retry_policy,omitempty"`
	DeliveryFormat string   `json:"delivery_format,omitempty"`
	Enabled        *bool    `json:"enabled,omitempty"`
}

type UpdatePlatformTenantWebhookRequest struct {
	TargetURL      *string `json:"target_url,omitempty"`
	RetryPolicy    *string `json:"retry_policy,omitempty"`
	DeliveryFormat *string `json:"delivery_format,omitempty"`
	Enabled        *bool   `json:"enabled,omitempty"`
}

type PlatformTenantWebhookResponse struct {
	ID                        string   `json:"id"`
	Scope                     string   `json:"scope"`
	PlatformTenantID          string   `json:"platform_tenant_id"`
	AccountID                 string   `json:"account_id"`
	TargetURL                 string   `json:"target_url"`
	WebhookSecretSealedMasked string   `json:"webhook_secret_sealed_masked"`
	EventFilter               []string `json:"event_filter"`
	RetryPolicy               string   `json:"retry_policy"`
	DeliveryFormat            string   `json:"delivery_format"`
	Enabled                   bool     `json:"enabled"`
	CreatedAt                 string   `json:"created_at"`
	UpdatedAt                 string   `json:"updated_at"`
}

type PlatformTenantWebhookListResponse struct {
	Webhooks []PlatformTenantWebhookResponse `json:"webhooks"`
}

// AppWebhookEventFilterLenMax bounds the number of distinct events a
// single webhook can subscribe to. 32 covers the full closed-set today
// and leaves headroom for future expansion.
const AppWebhookEventFilterLenMax = 32

// CreateAppWebhookRequest is the POST /v1/apps/{slug}/webhooks body.
// AppID is the URL slug, not the body — same shape as the per-app
// alert rule routes.
//
// EventFilter is the optional allowlist: empty/nil subscribes to
// lifecycle event in AllowedAppWebhookEvents. Operation effects require an
// explicit operation.effect entry. When non-empty, every
// entry must be a member of the closed set — the handler rejects
// drift with 400 ErrAppWebhookInvalid.
type CreateAppWebhookRequest struct {
	TargetURL      string   `json:"target_url"`
	WebhookSecret  string   `json:"webhook_secret"`
	EventFilter    []string `json:"event_filter,omitempty"`
	RetryPolicy    string   `json:"retry_policy,omitempty"`
	DeliveryFormat string   `json:"delivery_format,omitempty"`
	Enabled        *bool    `json:"enabled,omitempty"`
	// DataChange selects Data API row changes; it goes with the
	// data_api.change event (ADR-20261129210000).
	DataChange *AppWebhookDataChange `json:"data_change,omitempty"`
}

// UpdateAppWebhookRequest is the PATCH body. Every editable field
// is pointer-typed so the handler can distinguish "omitted" (leave
// alone) from "zero" (clear). Mirrors UpdateAlertRuleRequest and
// state.UpdateAppWebhookParams.
type UpdateAppWebhookRequest struct {
	TargetURL      *string   `json:"target_url,omitempty"`
	WebhookSecret  *string   `json:"webhook_secret,omitempty"`
	EventFilter    *[]string `json:"event_filter,omitempty"`
	RetryPolicy    *string   `json:"retry_policy,omitempty"`
	DeliveryFormat *string   `json:"delivery_format,omitempty"`
	Enabled        *bool     `json:"enabled,omitempty"`
	// DataChange replaces the Data API change rules. An event_filter
	// without data_api.change clears them.
	DataChange *AppWebhookDataChange `json:"data_change,omitempty"`
}

// Account routes use the same write fields but require a non-empty subset of
// account events. Keeping separate DTOs makes that contract explicit in the
// OpenAPI and typed clients.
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

// RotateAppWebhookSecretRequest is the rotate-secret body. The caller supplies
// the replacement so the receiver and Gregale can be updated atomically. The
// plaintext is accepted only on the write path and is never returned.
type RotateAppWebhookSecretRequest struct {
	WebhookSecret string `json:"webhook_secret"`
}

// AppWebhookResponse is the GET / list / create / update shape.
// Mirrors state.AppWebhook but drops the sealed ciphertext and
// renders the masked constant in webhook_secret_sealed_masked.
// Times are RFC3339 strings (precedent: AlertRuleResponse,
// CronResponse).
type AppWebhookResponse struct {
	ID                        string   `json:"id"`
	AppID                     string   `json:"app_id"`
	AccountID                 string   `json:"account_id"`
	TargetURL                 string   `json:"target_url"`
	WebhookSecretSealedMasked string   `json:"webhook_secret_sealed_masked"`
	EventFilter               []string `json:"event_filter"`
	RetryPolicy               string   `json:"retry_policy"`
	DeliveryFormat            string   `json:"delivery_format"`
	Enabled                   bool     `json:"enabled"`
	CreatedAt                 string   `json:"created_at"`
	UpdatedAt                 string   `json:"updated_at"`
	// DataChange is set when the webhook selects data_api.change.
	DataChange *AppWebhookDataChange `json:"data_change,omitempty"`
}

// AccountReleaseWebhookResponse omits app_id: one subscription follows the
// current and future apps owned by the account.
type AccountReleaseWebhookResponse struct {
	ID                        string   `json:"id"`
	Scope                     string   `json:"scope"`
	AccountID                 string   `json:"account_id"`
	TargetURL                 string   `json:"target_url"`
	WebhookSecretSealedMasked string   `json:"webhook_secret_sealed_masked"`
	EventFilter               []string `json:"event_filter"`
	RetryPolicy               string   `json:"retry_policy"`
	DeliveryFormat            string   `json:"delivery_format"`
	Enabled                   bool     `json:"enabled"`
	CreatedAt                 string   `json:"created_at"`
	UpdatedAt                 string   `json:"updated_at"`
}

// AppWebhookRow is the closed-set-typed counterpart of
// AppWebhookResponse, mirroring state.AppWebhook verbatim. Used by
// the handler at the pkg/api ↔ pkg/state boundary so the conversion
// from typed to string stays in one place. NOT exported on the wire.
type AppWebhookRow struct {
	ID             string
	AppID          string
	AccountID      string
	TargetURL      string
	EventFilter    []string
	RetryPolicy    string
	DeliveryFormat string
	Enabled        bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
	DataChange     *AppWebhookDataChange
}

// AppWebhookResponseFromRow maps a wire-shaped row (closed sets as
// strings) to the response DTO. Drops the sealed secret; renders the
// masked constant. Times are RFC3339 strings; zero times serialise
// as empty so the omitempty tag drops them.
//
// Load-bearing shape at the pkg/api ↔ pkg/state boundary: pkg/api/
// webhooks.go defines the DTO + converter; pkg/state defines the
// typed row. Mirrors pkg/api/alerts.go::AlertRuleResponseFromRow.
func AppWebhookResponseFromRow(r AppWebhookRow) AppWebhookResponse {
	return AppWebhookResponse{
		ID:                        r.ID,
		AppID:                     r.AppID,
		AccountID:                 r.AccountID,
		TargetURL:                 RedactURLUserinfo(r.TargetURL),
		WebhookSecretSealedMasked: AppWebhookSecretMasked,
		EventFilter:               r.EventFilter,
		RetryPolicy:               r.RetryPolicy,
		DeliveryFormat:            r.DeliveryFormat,
		Enabled:                   r.Enabled,
		CreatedAt:                 FormatAlertTime(r.CreatedAt),
		UpdatedAt:                 FormatAlertTime(r.UpdatedAt),
		DataChange:                r.DataChange,
	}
}

// AppWebhookDeliveryStatus is the closed-set vocabulary for the
// `status` field on AppWebhookDeliveryResponse. Mirrors the DB CHECK
// constraint on app_webhook_deliveries.status.
var AppWebhookDeliveryStatus = []string{
	"pending", "in_flight", "succeeded", "failed", "dead",
}

// AppWebhookDeliveryResponse is the GET /deliveries entry shape.
// Mirrors state.AppWebhookDelivery but renders the status as a plain
// string + RFC3339 timestamps.
//
// DeliveredAt and NextAttemptAt use pointer-everything optionals:
// pending rows have no DeliveredAt (the field is NULL until the
// delivery lands); the field is also NULL for failed rows that have
// not been rescheduled (retry_policy='none' on first failure).
type AppWebhookDeliveryResponse struct {
	ID               string `json:"id"`
	WebhookID        string `json:"webhook_id"`
	AppID            string `json:"app_id,omitempty"`
	AccountID        string `json:"account_id"`
	Event            string `json:"event"`
	Payload          []byte `json:"payload,omitempty"`
	Attempt          int    `json:"attempt"`
	Status           string `json:"status"`
	LastError        string `json:"last_error,omitempty"`
	LastResponseCode int    `json:"last_response_code,omitempty"`
	NextAttemptAt    string `json:"next_attempt_at,omitempty"`
	DeliveredAt      string `json:"delivered_at,omitempty"`
	CreatedAt        string `json:"created_at"`
	UpdatedAt        string `json:"updated_at"`
}

// AppWebhookDeliveryRow is the closed-set-typed counterpart of
// AppWebhookDeliveryResponse. Used by the handler at the pkg/api ↔
// pkg/state boundary.
type AppWebhookDeliveryRow struct {
	ID               string
	WebhookID        string
	AppID            string
	AccountID        string
	Event            string
	Payload          []byte
	Attempt          int
	Status           string
	LastError        string
	LastResponseCode int
	NextAttemptAt    time.Time
	DeliveredAt      *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// AppWebhookDeliveryResponseFromRow maps a wire-shaped row to the
// response DTO. Payload is dropped when empty so the omitempty tag
// hides the field on retries-after-delivery (the customer has
// already seen the body).
func AppWebhookDeliveryResponseFromRow(r AppWebhookDeliveryRow) AppWebhookDeliveryResponse {
	resp := AppWebhookDeliveryResponse{
		ID:               r.ID,
		WebhookID:        r.WebhookID,
		AppID:            r.AppID,
		AccountID:        r.AccountID,
		Event:            r.Event,
		Payload:          r.Payload,
		Attempt:          r.Attempt,
		Status:           r.Status,
		LastError:        r.LastError,
		LastResponseCode: r.LastResponseCode,
		NextAttemptAt:    formatWebhookNextAttempt(r.NextAttemptAt),
		CreatedAt:        FormatAlertTime(r.CreatedAt),
		UpdatedAt:        FormatAlertTime(r.UpdatedAt),
	}
	if r.DeliveredAt != nil {
		resp.DeliveredAt = FormatAlertTime(*r.DeliveredAt)
	}
	return resp
}

// formatWebhookNextAttempt omits a delivery's next attempt when none is
// scheduled. The store keeps the Unix epoch for a dead delivery, which the
// JSON rendered as "1970-01-01T00:00:00Z" (Hunt 34 H34-9).
func formatWebhookNextAttempt(t time.Time) string {
	if t.Unix() <= 0 {
		return ""
	}
	return FormatAlertTime(t)
}

// RotateAppWebhookSecretResponse is the body of POST
// /v1/apps/{slug}/webhooks/{id}/rotate-secret. Only the masked constant and
// rotation timestamp cross the response boundary.
type RotateAppWebhookSecretResponse struct {
	RotatedAt                 string `json:"rotated_at"`
	WebhookSecretSealedMasked string `json:"webhook_secret_sealed_masked"`
}

// ListAppWebhookDeliveriesOptions are the query knobs for
// Client.ListAppWebhookDeliveries. Status is one of
// pending|in_flight|succeeded|failed|dead or empty for all. PageSize
// caps the response (1..100). PageToken is the opaque cursor from
// the previous page.
type ListAppWebhookDeliveriesOptions struct {
	Status    string
	PageSize  int
	PageToken string
}

// AppWebhookDeliveryListResponse wraps the deliveries slice with a
// cursor-shaped page token (mirrors ListCronRunsResponse shape).
type AppWebhookDeliveryListResponse struct {
	Deliveries []AppWebhookDeliveryResponse `json:"deliveries"`
	NextToken  string                       `json:"next_token,omitempty"`
}

// AppWebhookDeliveryHealthResponse summarizes one subscription at snapshot_at,
// including whether a receiver cooldown or live probe is holding claims.
// The 24-hour success rate counts terminal deliveries only; it is absent when
// the window has no succeeded or dead deliveries.
type AppWebhookDeliveryHealthResponse struct {
	WebhookID             string   `json:"webhook_id"`
	SnapshotAt            string   `json:"snapshot_at"`
	PendingCount          int64    `json:"pending_count"`
	InFlightCount         int64    `json:"in_flight_count"`
	DeadCount             int64    `json:"dead_count"`
	ReceiverState         string   `json:"receiver_state"`
	ReceiverCooldownUntil string   `json:"receiver_cooldown_until,omitempty"`
	OldestOverdueAt       string   `json:"oldest_overdue_at,omitempty"`
	OldestOverdueSeconds  *int64   `json:"oldest_overdue_seconds,omitempty"`
	RecentSucceededCount  int64    `json:"recent_succeeded_count"`
	RecentDeadCount       int64    `json:"recent_dead_count"`
	RecentSuccessRate     *float64 `json:"recent_success_rate,omitempty"`
}

// AppWebhookDeliveryAttemptResponse is one completed dispatch. Response bodies,
// request headers, payloads, and signing secrets are deliberately excluded.
type AppWebhookDeliveryAttemptResponse struct {
	ID               string `json:"id"`
	DeliveryID       string `json:"delivery_id"`
	ReplayGeneration int    `json:"replay_generation"`
	AttemptNumber    int    `json:"attempt_number"`
	Outcome          string `json:"outcome"`
	ResponseCode     int    `json:"response_code"`
	Error            string `json:"error,omitempty"`
	StartedAt        string `json:"started_at"`
	FinishedAt       string `json:"finished_at"`
	DurationMS       int64  `json:"duration_ms"`
	NextAttemptAt    string `json:"next_attempt_at,omitempty"`
}

type AppWebhookDeliveryAttemptListResponse struct {
	Attempts  []AppWebhookDeliveryAttemptResponse `json:"attempts"`
	NextToken string                              `json:"next_token,omitempty"`
}

type ListAppWebhookDeliveryAttemptsOptions struct {
	PageSize  int
	PageToken string
}

// AppWebhookRetryDeliveryResponse is the POST /deliveries/{id}/retry
// response shape. Returns the freshly-reset row so the customer can
// confirm the attempt counter went back to 0.
type AppWebhookRetryDeliveryResponse struct {
	Delivery AppWebhookDeliveryResponse `json:"delivery"`
}

// FormatAlertTime is a thin alias for the existing AlertRuleResponse
// time formatter. Lives in pkg/api/alerts.go; we re-import here so
// the webhook DTO file stays self-contained for spec-sync purposes.
// Mirrors the precedent of pkg/api/cron_dto.go re-using helpers from
// pkg/api/dto.go.
