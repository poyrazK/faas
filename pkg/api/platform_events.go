package api

// Platform event sources Gregale publishes to an account's event bus
// (ADR-20261207230000). Their data carries resource IDs and small facts only.
const (
	DeploymentEventSource = "gregale.deployments"

	DeploymentEventLive             = "deployment.live"
	DeploymentEventFailed           = "deployment.failed"
	DeploymentEventRolloutCompleted = "rollout.completed"
	DeploymentEventRolloutAborted   = "rollout.aborted"

	ProductEventSource  = "gregale.product"
	IssueEventSource    = "gregale.issues"
	JobEventSource      = "gregale.jobs"
	BuildEventSource    = "gregale.builds"
	AppEventSource      = "gregale.apps"
	AlertEventSource    = "gregale.alerts"
	BudgetEventSource   = "gregale.budgets"
	PostgresEventSource = "gregale.postgres"
	DomainEventSource   = "gregale.domains"
	SandboxEventSource  = "gregale.sandboxes"
	EmailEventSource    = "gregale.email"
	// AIEventSource carries AI gateway events (ADR-20261212122309).
	AIEventSource = "gregale.ai"
	// AnalyticsEventSource carries cohort membership changes
	// (ADR-20261218100941).
	AnalyticsEventSource = "gregale.analytics"
	// SecretEventSource carries secret sync runs (ADR-20261218082208 §6).
	SecretEventSource = "gregale.secrets"

	AnalyticsEventCohortEntered = "cohort.entered"
	AnalyticsEventCohortLeft    = "cohort.left"
	AnalyticsEventCohortChanged = "cohort.changed"

	// SecretEventSyncApplied is a sync run that changed at least one key;
	// SecretEventSyncFailed is a sync that starts failing, changes error
	// code, or is disabled. Neither carries a value.
	SecretEventSyncApplied = "secret.sync.applied"
	SecretEventSyncFailed  = "secret.sync.failed"

	ProductEventCustomerCreated              = "product.customer.created"
	ProductEventCustomerPlanChanged          = "product.customer.plan_changed"
	ProductEventCustomerTrialConverted       = "product.customer.trial_converted"
	ProductEventCustomerTrialFellBack        = "product.customer.trial_fell_back"
	ProductEventCustomerPaymentMethodSaved   = "product.customer.payment_method_saved"
	ProductEventCustomerPaymentMethodRemoved = "product.customer.payment_method_removed"
	ProductEventCustomerSuspended            = "product.customer.suspended"
	ProductEventCustomerUnsuspended          = "product.customer.unsuspended"
	ProductEventCustomerOverdueBlocked       = "product.customer.overdue_blocked"
	ProductEventCustomerOverdueUnblocked     = "product.customer.overdue_unblocked"

	// Run, key and billing events (ADR-20261217075549), also delivered to
	// the product app's webhooks that name them.
	ProductEventRunFinished     = "product.run.finished"
	ProductEventKeyCreated      = "product.key.created"
	ProductEventKeyRotated      = "product.key.rotated"
	ProductEventKeyRevoked      = "product.key.revoked"
	ProductEventStatementIssued = "product.statement.issued"
	ProductEventCreditIssued    = "product.credit.issued"
	ProductEventCapReached      = "product.cap_reached"

	JobEventRunFinished = "job.run_finished"
	BuildEventSucceeded = "build.succeeded"
	BuildEventFailed    = "build.failed"
	AppEventParked      = "app.parked"
	AppEventWoken       = "app.woken"
	AlertEventOpened    = "alert.opened"
	AlertEventResolved  = "alert.resolved"

	BudgetEventThresholdCrossed = "budget.threshold_crossed"
	BudgetEventStopped          = "budget.stopped"

	DomainEventVerified          = "domain.verified"
	DomainEventCertificateIssued = "domain.certificate_issued"
	DomainEventCertificateFailed = "domain.certificate_failed"

	// Sandbox events (ADR-20261210083328). Account webhooks may name them too.
	SandboxEventReady                  = "sandbox.ready"
	SandboxEventPaused                 = "sandbox.paused"
	SandboxEventResumed                = "sandbox.resumed"
	SandboxEventEnded                  = "sandbox.ended"
	SandboxEventExpiring               = "sandbox.expiring"
	SandboxEventJobFinished            = "sandbox.job.finished"
	SandboxEventActionFinished         = "sandbox.action.finished"
	SandboxEventRecordingFinished      = "sandbox.recording.finished"
	SandboxEventRunFinished            = "sandbox.run.finished"
	SandboxEventPipelineFinished       = "sandbox.pipeline.finished"
	SandboxEventPipelineSuperseded     = "sandbox.pipeline.superseded"
	SandboxEventStageRetryScheduled    = "sandbox.stage.retry_scheduled"
	SandboxEventPipelineBudgetExceeded = "sandbox.pipeline.budget_exceeded"
	// ADR-20270101090000 §4–§5.
	SandboxEventUploadLimitReached = "sandbox.upload_limit_reached"
	SandboxEventConnectionsRefused = "sandbox.connections_refused"
	// Customer email recipient events (ADR-20261209094951 §8), published by
	// a trigger on internal_mail_events for customer namespaces only.
	EmailEventDelivered  = "email.delivered"
	EmailEventBounced    = "email.bounced"
	EmailEventComplained = "email.complained"
	EmailEventDeferred   = "email.deferred"
	EmailEventExpired    = "email.expired"
	EmailEventSuppressed = "email.suppressed"

	// AI customer limit events (ADR-20261212122309): a customer's UTC day
	// first crossing OutboundAICustomerThresholdPercent of a limit, and its
	// first refused call. Each at most once per integration, customer, day
	// and limit kind.
	AIEventCustomerLimitThreshold = "ai.customer_limit_threshold"
	AIEventCustomerLimitReached   = "ai.customer_limit_reached"
)

// PlatformEventDropsUnreceived reports whether an event of source is kept
// only when a subscription or workflow receives it at publish time. It
// mirrors the SQL function platform_event_drops_unreceived.
func PlatformEventDropsUnreceived(source string) bool {
	switch source {
	case ObjectEventSource, DeploymentEventSource, ProductEventSource, IssueEventSource,
		JobEventSource, BuildEventSource, AppEventSource, AlertEventSource, BudgetEventSource,
		PostgresEventSource, DomainEventSource, SandboxEventSource, EmailEventSource, AIEventSource,
		AnalyticsEventSource, SecretEventSource, CustomerEventSource:
		return true
	}
	return false
}

// CohortMemberEvent is the data of cohort.entered and cohort.left: the
// customer is a platform tenant (ADR-20261218100941 §1).
type CohortMemberEvent struct {
	CohortID string `json:"cohort_id"`
	Cohort   string `json:"cohort"`
	TenantID string `json:"tenant_id"`
}

// CohortChangedEvent is the data of cohort.changed, published when a refresh
// changes more members than AnalyticsCohortEventsPerRefresh.
type CohortChangedEvent struct {
	CohortID  string `json:"cohort_id"`
	Cohort    string `json:"cohort"`
	Entered   int    `json:"entered"`
	Left      int    `json:"left"`
	Published int    `json:"published"`
	Truncated bool   `json:"truncated"`
}

// SecretSyncPlatformEvent is the data of a gregale.secrets event: key names
// and codes only, never a value. Environment is "production" for the default
// scope, else the scope; for a project environment target, its environment.
// A secret group target names neither an app nor an environment.
type SecretSyncPlatformEvent struct {
	SyncID      string   `json:"sync_id"`
	Source      string   `json:"source"`
	AppID       string   `json:"app_id,omitempty"`
	Environment string   `json:"environment,omitempty"`
	Status      string   `json:"status"`
	ChangedKeys []string `json:"changed_keys,omitempty"`
	ErrorCode   string   `json:"error_code,omitempty"`
}

// DeploymentPlatformEvent is the data of a gregale.deployments event.
// Environment is "production" for the default scope, else the scope.
type DeploymentPlatformEvent struct {
	AppID          string `json:"app_id"`
	DeploymentID   string `json:"deployment_id"`
	Environment    string `json:"environment"`
	Status         string `json:"status,omitempty"`
	ErrorCode      string `json:"error_code,omitempty"`
	RolloutState   string `json:"rollout_state,omitempty"`
	TrafficPercent *int   `json:"traffic_percent,omitempty"`
}
