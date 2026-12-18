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
	SandboxEventJobFinished            = "sandbox.job.finished"
	SandboxEventActionFinished         = "sandbox.action.finished"
	SandboxEventRecordingFinished      = "sandbox.recording.finished"
	SandboxEventPipelineFinished       = "sandbox.pipeline.finished"
	SandboxEventPipelineSuperseded     = "sandbox.pipeline.superseded"
	SandboxEventStageRetryScheduled    = "sandbox.stage.retry_scheduled"
	SandboxEventPipelineBudgetExceeded = "sandbox.pipeline.budget_exceeded"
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
		PostgresEventSource, DomainEventSource, SandboxEventSource, EmailEventSource, AIEventSource:
		return true
	}
	return false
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
