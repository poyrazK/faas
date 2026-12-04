package api

import "time"

// Internal mail safeguards are independent of customer plans. The service is
// an operator-only experiment; these are not customer email entitlements.
const (
	InternalMailProducerOutboxMaxPending       = 1000
	InternalMailProducerOutboxMaxAttempts      = 32
	InternalMailProducerOutboxTTL              = 24 * time.Hour
	InternalMailProducerOutboxLease            = time.Minute
	InternalMailProducerOutboxPoll             = 5 * time.Second
	InternalMailProducerOutboxPassTimeout      = 20 * time.Second
	InternalMailProducerOutboxRetryBase        = 30 * time.Second
	InternalMailProducerOutboxRetryMax         = 30 * time.Minute
	InternalMailProducerOutboxMaintenanceBatch = 100
	InternalMailOutboxOperatorMaxConnections   = 1
	InternalMailVerificationIdentityMaxBytes   = 4096
	InternalMailVerificationCipherMaxBytes     = 4096 + SealedHybridOverheadBytes // the outbox sealed-value CHECKs (ADR-20261203090749 §4)
	InternalMailVerificationOriginMaxBytes     = 2048
	InternalMailMFARecoveryAlertTTL            = 24 * time.Hour
	InternalMailMFARecoveryAlertMaxBytes       = 512

	InternalMailMaxRequestBytes            = 1 << 20
	InternalMailMaxDSNBytes                = 1 << 20
	InternalMailMaxDSNStatusBytes          = 64 << 10
	InternalMailMaxFeedbackBytes           = 1 << 20
	InternalMailMaxFeedbackConfigBytes     = 32 << 10
	InternalMailMaxFeedbackSources         = 8
	InternalMailMaxFeedbackDomains         = 16
	InternalMailMaxFeedbackSourceBytes     = 32
	InternalMailMaxFeedbackSignatures      = 5
	InternalMailMaxProducerConfigBytes     = 32 << 10
	InternalMailMaxProducers               = 16
	InternalMailMaxProducerIDBytes         = 32
	InternalMailMaxProducerSenders         = 16
	InternalMailMaxEncryptionKeys          = 8
	InternalMailMaxKeyringConfigBytes      = 32 << 10
	InternalMailEncryptionBatchSize        = 10
	InternalMailMaxEncryptionBatchSize     = 25
	InternalMailMaxSuppressionAddressBytes = 254
	InternalMailCredentialOverlap          = time.Hour
	InternalMailMaxCredentialOverlap       = 24 * time.Hour
	InternalMailEventFeedBatchSize         = 100
	InternalMailEventFeedPageSize          = 25
	InternalMailEventFeedMaxPageSize       = 100
	InternalMailEventFeedMaxConsumers      = 8
	InternalMailEventConsumerNameBytes     = 32
	InternalMailEventFeedPollInterval      = time.Second
	InternalMailEventFeedPublishTimeout    = 15 * time.Second
	InternalMailProducerDailyRecipients    = 10
	InternalMailProducerPending            = 100
	InternalMailProducerDispatch           = 10
	InternalMailMaxProducerDispatch        = 100
	InternalMailProducerDispatchWindow     = time.Minute
	InternalMailMaxQueueInventoryBytes     = 8 << 20
	InternalMailMaxMonitoringBytes         = 4 << 20
	InternalMailMonitoringTimeout          = 3 * time.Second
	InternalMailMaxPilotRecipients         = 25
	InternalMailPilotDailyRecipients       = 10
	InternalMailMaxBodyBytes               = 256 << 10
	InternalMailMaxPayloadBytes            = 2 << 20
	InternalMailMaxRecipients              = 10
	InternalMailMaxHeaders                 = 16
	InternalMailMaxHeaderBytes             = 1024
	InternalMailMaxSubjectBytes            = 500
	InternalMailMaxIdempotencyBytes        = 128
	InternalMailMaxDiagnosticBytes         = 512
	InternalMailDailyRecipients            = 100
	InternalMailMaxPending                 = 1000
	InternalMailMaxAttempts                = 8
	InternalMailTokenMinBytes              = 32
	InternalMailMaxEvents                  = 1000
	InternalMailOperatorPageSize           = 25
	InternalMailMaxOperatorPageSize        = 100
	InternalMailMaxOperatorCursorBytes     = 320
	InternalMailMaxOperatorResponseBytes   = 1 << 20
	InternalMailOperatorRollbackTimeout    = 5 * time.Second
	InternalMailPollInterval               = time.Second
	InternalMailLeaseDuration              = time.Minute
	InternalMailSMTPTimeout                = 20 * time.Second
	InternalMailWorkerPassTimeout          = 30 * time.Second
	InternalMailAPITimeout                 = 15 * time.Second
	InternalMailDNSVerifyTimeout           = 10 * time.Second
	InternalMailMaxQueueAge                = 24 * time.Hour
	InternalMailMaxScheduleDelay           = 24 * time.Hour
	InternalMailDomainPacingInterval       = 5 * time.Second
	InternalMailMinDomainPacingInterval    = time.Second
	InternalMailMaxDomainPacingInterval    = 5 * time.Minute
	InternalMailMaxRelayHealthBytes        = 4096
	InternalMailRelayMaxSampleAge          = 90 * time.Second
	InternalMailRelayClockSkew             = 5 * time.Second
	InternalMailRelayRecoveryWindow        = 2 * time.Minute
	InternalMailRelayQueueHighWater        = 100
	InternalMailRelayQueueMaxAge           = 10 * time.Minute
	InternalMailRelayMaxObservedMessages   = 1000000
	InternalMailRelayMaxObservedAge        = 365 * 24 * time.Hour
	InternalMailRelayProbeTimeout          = 3 * time.Second
	InternalMailRelayCollectionTimeout     = 10 * time.Second
	InternalMailReputationWindow           = 24 * time.Hour
	InternalMailReputationMinRecipients    = 20
	InternalMailReputationMinBounces       = 3
	InternalMailReputationMinComplaints    = 2
	InternalMailReputationRateScale        = 10000
	InternalMailReputationBounceRate       = 500 // basis points: 5%
	InternalMailReputationComplaintRate    = 10  // basis points: 0.1%
	InternalMailRetentionDays              = 7
	InternalMailMaxRetentionDays           = 365
	InternalMailRetentionBatchSize         = 25
	InternalMailMaxRetentionBatchSize      = 100
	InternalMailRetentionInterval          = time.Hour
	InternalMailRetentionTimeout           = 15 * time.Second
	InternalMailRetentionRollbackTimeout   = 5 * time.Second
	InternalMailMaxLiveDKIMKeys            = 4
	InternalMailDKIMPropagationWait        = time.Hour
	InternalMailDKIMOverlap                = 7 * 24 * time.Hour
	InternalMailDKIMStageWarningAge        = 24 * time.Hour
	InternalMailDomainCheckInterval        = time.Hour
	InternalMailDomainCheckMaxAge          = 24 * time.Hour
	InternalMailDomainFailureSeparation    = 5 * time.Minute
	InternalMailDomainCheckPoll            = time.Minute
	InternalMailDomainCheckBatchSize       = 10
	InternalMailDomainCheckPassTimeout     = 30 * time.Second
	InternalMailDrainWaitTimeout           = 30 * time.Second
	InternalMailMaxDrainWaitTimeout        = 5 * time.Minute
	InternalMailDrainPollInterval          = time.Second
	InternalMailRetryBase                  = time.Minute
	InternalMailRetryMax                   = time.Hour
)

// MFA disable links allow one confirmation day after the existing one-day
// cooldown. Delivery stops at that original cooldown; retries extend neither.
// MFADisableLegacyTokenMaxBytes bounds the age-sealed token the legacy inline
// path mails, which the confirmation page accepts beside the raw durable one.
const (
	MFADisableTokenBytes          = 32
	MFADisableLegacyTokenMaxBytes = 2048
	MFADisableEmailCooldown       = 24 * time.Hour
	MFADisableEmailConfirmWindow  = 24 * time.Hour
	InternalMailMFADisableTTL     = 24 * time.Hour
)

const (
	InternalMailDeploymentFailedTTL                = 24 * time.Hour
	InternalMailDeploymentFailedMaxBytes           = 2048
	InternalMailDeploymentFailedDiagnosticMaxBytes = 192
	InternalMailDeploymentFailedSourceMaxBytes     = 4096
	InternalMailDeploymentFailedOriginMaxBytes     = 256
	InternalMailDeploymentFailedCaptureBatch       = 25
	InternalMailDeploymentFailedCooldown           = time.Hour
	// An agent run's mailed summary (ADR-20261027090010 §8): the sealed payload stays
	// within the outbox's 4 KiB ciphertext bound, so only the first
	// InternalMailAgentRunSummaryMaxBytes of the result field travel; the
	// rest stays behind the authenticated outputs endpoint.
	InternalMailAgentRunDeliveredTTL              = 24 * time.Hour
	InternalMailAgentRunDeliveredMaxBytes         = 2048
	InternalMailAgentRunSummaryMaxBytes           = 1200
	InternalMailAgentRunNameMaxBytes              = 64
	InternalMailAgentRunCaptureBatch              = 25
	InternalMailSubscriptionEndedTTL              = 24 * time.Hour
	InternalMailSubscriptionEndedMaxBytes         = 512
	InternalMailSubscriptionEndedIDMaxBytes       = 256
	InternalMailQuotaWarningTTL                   = 24 * time.Hour
	InternalMailQuotaWarningMaxBytes              = 3072
	InternalMailQuotaWarningUnsubscribeMaxBytes   = 2048
	InternalMailQuotaWarningFollowupLease         = 5 * time.Minute
	InternalMailQuotaWarningCommandTimeout        = 5 * time.Second
	InternalMailQuotaWarningCommandMaxBytes       = 4096
	InternalMailQuotaWarningTokenMinBytes         = 32
	InternalMailQuotaWarningTokenMaxBytes         = 4096
	InternalMailNonpaymentDeletionTTL             = 24 * time.Hour
	InternalMailNonpaymentDeletionMaxBytes        = 512
	InternalMailNonpaymentDeletionFollowupLease   = 5 * time.Minute
	InternalMailNonpaymentDeletionCommandTimeout  = 5 * time.Second
	InternalMailNonpaymentDeletionCommandMaxBytes = 4096
	InternalMailNonpaymentDeletionTokenMinBytes   = 32
	InternalMailNonpaymentDeletionTokenMaxBytes   = 4096
	InternalMailAccountSuspendedTTL               = 24 * time.Hour
	InternalMailAccountSuspendedMaxBytes          = 512
	// A compute cap warning is useful for a day; later sweeps never resend it.
	InternalMailManagedPostgresCapTTL         = 24 * time.Hour
	InternalMailManagedPostgresCapMaxBytes    = 512
	InternalMailDunningSuspendAfter           = 7 * 24 * time.Hour
	InternalMailDunningDeleteAfter            = 21 * 24 * time.Hour
	InternalMailSuspensionFollowupLease       = 5 * time.Minute
	InternalMailSuspensionCommandTimeout      = 5 * time.Second
	InternalMailSuspensionCommandMaxBytes     = 4096
	InternalMailSuspensionTokenMinBytes       = 32
	InternalMailSuspensionTokenMaxBytes       = 4096
	InternalMailAccountRestoredTTL            = 24 * time.Hour
	InternalMailAccountRestoredMaxBytes       = 512
	InternalMailPaymentFailureEventIDMaxBytes = 256
	InternalMailPaymentFailedTTL              = 24 * time.Hour
	InternalMailPaymentFailedMaxBytes         = 512
	InternalMailMFAEnabledAlertTTL            = 24 * time.Hour
	InternalMailMFAEnabledAlertMaxBytes       = 512
	InternalMailPasswordChangedAlertTTL       = 24 * time.Hour
	InternalMailPasswordChangedAlertMaxBytes  = 512
	InternalMailMFADisabledAlertTTL           = 24 * time.Hour
	InternalMailMFADisabledAlertMaxBytes      = 512

	// A restore slot notice is useful for a day; an 'ending' notice no later
	// than the slot's end (ADR-20261031123259).
	InternalMailManagedPostgresRestoreSlotTTL      = 24 * time.Hour
	InternalMailManagedPostgresRestoreSlotMaxBytes = 512

	// A plan excess notice is useful for a day (ADR-20261102125208).
	InternalMailManagedPostgresPlanExcessTTL      = 24 * time.Hour
	InternalMailManagedPostgresPlanExcessMaxBytes = 512

	// A weekly awake notice is useful for two days (ADR-20261125231222); its
	// payload carries a cron path, so it gets more room.
	InternalMailManagedPostgresAwakeTTL      = 48 * time.Hour
	InternalMailManagedPostgresAwakeMaxBytes = 1024

	// A weekly secret rotation digest is useful for two days
	// (ADR-20261205144951 §5). It names up to SecretRotationDigestItemsMax
	// keys; the producer drops the last ones until the payload fits, so its
	// sealed form stays under InternalMailVerificationCipherMaxBytes.
	InternalMailSecretRotationDueTTL      = 48 * time.Hour
	InternalMailSecretRotationDueMaxBytes = 3400
)

// Customer email on maild (ADR-20261209094951). Tenant namespaces hold one
// customer's mail each. apid enforces plan allowances and trust limits; these
// are maild's own ceilings per tenant namespace.
const (
	CustomerMailDefaultDailyRecipients = 10_000
	CustomerMailMaxDailyRecipients     = 1_000_000
	// CustomerMailStandingNoticeBatch is how many unnotified standings apid
	// reads per notifier pass.
	CustomerMailStandingNoticeBatch = 100
	CustomerMailMaxPending          = 10_000
	// CustomerMailMaxMonthlyRecipients bounds the monthly limit apid may
	// pass on a tenant send.
	CustomerMailMaxMonthlyRecipients = 100_000_000
	// InternalMailMaxDeliveryWorkers bounds the concurrent delivery loops in
	// one maild process. Claims use FOR UPDATE SKIP LOCKED, so workers never
	// take the same recipient.
	InternalMailMaxDeliveryWorkers = 64
	// CustomerMailDueTenantBatch is how many tenant namespaces with due mail a
	// worker pass visits.
	CustomerMailDueTenantBatch = 256
	// CustomerMailTestDomainDailyRecipients caps what one account sends from
	// its Gregale test domain per UTC day. Test mail reaches only the
	// account's own verified address.
	CustomerMailTestDomainDailyRecipients = 50
	// CustomerMailBatchMaxMessages and CustomerMailBatchMaxBytes bound one
	// POST /v1/email/batch request.
	CustomerMailBatchMaxMessages = 100
	CustomerMailBatchMaxBytes    = 4 << 20
)
