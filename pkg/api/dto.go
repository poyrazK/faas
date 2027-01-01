package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/textproto"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/capgrant"
	"github.com/onebox-faas/faas/pkg/edgevalidate"
	"github.com/onebox-faas/faas/pkg/lazyregexp"
	"github.com/onebox-faas/faas/pkg/workpolicy"

	"github.com/google/uuid"
	"golang.org/x/net/http/httpguts"

	"github.com/onebox-faas/faas/pkg/api/canary"
	"github.com/onebox-faas/faas/pkg/rehearsalcold"
	"github.com/onebox-faas/faas/pkg/rehearsalresume"
	"github.com/onebox-faas/faas/pkg/rehearsalwork"
	"github.com/onebox-faas/faas/pkg/statefuldenylist"
)

// PublishEventRequest is the caller-authored envelope for the internal event
// router (EPIC #1278, Workstream B). account_id is optional on input and is
// always replaced with the authenticated account after a match check.
type PublishEventRequest struct {
	ID              string          `json:"id"`
	Source          string          `json:"source"`
	Type            string          `json:"type"`
	Time            *time.Time      `json:"time,omitempty"`
	DataContentType string          `json:"datacontenttype,omitempty"`
	Data            json.RawMessage `json:"data"`
	AccountID       string          `json:"accountid,omitempty"`
	SchemaVersion   string          `json:"schemaversion,omitempty"`
	// EnvironmentID names the project environment the event belongs to
	// (ADR-20261104120000); omitted is production. Only subscriptions of that
	// environment receive the event, and only production events start
	// workflows.
	EnvironmentID string `json:"environmentid,omitempty"`
}

func (r *PublishEventRequest) UnmarshalJSON(data []byte) error {
	type wire PublishEventRequest
	var decoded struct {
		*wire
		LegacyContentType string `json:"data_content_type"`
		LegacyAccountID   string `json:"account_id"`
	}
	value := wire{}
	decoded.wire = &value
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	if decoded.LegacyContentType != "" {
		if value.DataContentType != "" && value.DataContentType != decoded.LegacyContentType {
			return fmt.Errorf("conflicting datacontenttype spellings")
		}
		value.DataContentType = decoded.LegacyContentType
	}
	if decoded.LegacyAccountID != "" {
		if value.AccountID != "" && value.AccountID != decoded.LegacyAccountID {
			return fmt.Errorf("conflicting accountid spellings")
		}
		value.AccountID = decoded.LegacyAccountID
	}
	*r = PublishEventRequest(value)
	return nil
}

// PublishEventResponse confirms durable acceptance of one event envelope.
type PublishEventResponse struct {
	ReceiptURL    string    `json:"receipt_url"`
	ID            string    `json:"id"`
	ClientEventID string    `json:"client_event_id,omitempty"`
	AcceptedAt    time.Time `json:"accepted_at"`
	AccountID     string    `json:"account_id,omitempty"`
}

// PublishEventBatchRequest accepts independent envelopes in input order.
type PublishEventBatchRequest struct {
	Events []PublishEventRequest `json:"events"`
}

// PublishEventBatchResult uses a zero-based input index. Unknown acceptance
// must be retried with the original identity, never a newly generated id.
type PublishEventBatchResult struct {
	Index     int                   `json:"index"`
	Status    string                `json:"status"`
	Retryable bool                  `json:"retryable"`
	Receipt   *PublishEventResponse `json:"receipt,omitempty"`
	Problem   *Problem              `json:"problem,omitempty"`
}

type PublishEventBatchResponse struct {
	Results []PublishEventBatchResult `json:"results"`
}

// PlatformTenantPublishEventResponse confirms tenant-scoped event acceptance.
// It omits account identity because the tenant API is authenticated by its
// linked tenant token rather than an account token.
type PlatformTenantPublishEventResponse struct {
	ID            string    `json:"id"`
	ClientEventID string    `json:"client_event_id"`
	AcceptedAt    time.Time `json:"accepted_at"`
	ReceiptURL    string    `json:"receipt_url"`
}

// EventStorageUsageResponse describes retained customer publication storage.
// Pending events remain charged until routing settles and retention expires.
type EventStorageUsageResponse struct {
	RetainedEvents  int64              `json:"retained_events"`
	RetainedBytes   int64              `json:"retained_bytes"`
	PendingEvents   int64              `json:"pending_events"`
	OldestPendingAt *time.Time         `json:"oldest_pending_at"`
	Limits          EventStorageLimits `json:"limits"`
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

// RegisterEventSchemaRequest installs an immutable JSON Schema version for
// one account-scoped event source/type pair.
type RegisterEventSchemaRequest struct {
	Source  string          `json:"source"`
	Type    string          `json:"type"`
	Version string          `json:"version"`
	Schema  json.RawMessage `json:"schema"`
}

type RegisterEventSchemaResponse struct {
	Source  string `json:"source"`
	Type    string `json:"type"`
	Version string `json:"version"`
	Created bool   `json:"created"`
}

// EventSchema is one registered, account-scoped event contract returned by
// GET /v1/event-schemas.
type EventSchema struct {
	AccountID string          `json:"account_id"`
	Source    string          `json:"source"`
	Type      string          `json:"type"`
	Version   string          `json:"version"`
	Schema    json.RawMessage `json:"schema"`
	CreatedAt time.Time       `json:"created_at"`
}

// PreviewEventRequest asks the router to evaluate an event without persisting
// or delivering it. ID and Time are optional and receive the same defaults as
// publish when omitted.
type PreviewEventRequest struct {
	ID              string          `json:"id,omitempty"`
	Source          string          `json:"source"`
	Type            string          `json:"type"`
	Time            *time.Time      `json:"time,omitempty"`
	DataContentType string          `json:"datacontenttype,omitempty"`
	Data            json.RawMessage `json:"data"`
	SchemaVersion   string          `json:"schemaversion,omitempty"`
}

func (r *PreviewEventRequest) UnmarshalJSON(data []byte) error {
	type wire PreviewEventRequest
	var decoded struct {
		*wire
		LegacyContentType string `json:"data_content_type"`
	}
	value := wire{}
	decoded.wire = &value
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	if decoded.LegacyContentType != "" {
		if value.DataContentType != "" && value.DataContentType != decoded.LegacyContentType {
			return fmt.Errorf("conflicting datacontenttype spellings")
		}
		value.DataContentType = decoded.LegacyContentType
	}
	*r = PreviewEventRequest(value)
	return nil
}

// EventPreviewSubscription describes an enabled subscription considered by a
// read-only routing preview. Filter is the normalized manifest predicate.
type EventPreviewSubscription struct {
	SchemaVersions []string        `json:"schema_versions,omitempty"`
	WorkflowName   string          `json:"workflow_name,omitempty"`
	DeploymentID   string          `json:"deployment_id,omitempty"`
	AppSlug        string          `json:"app_slug"`
	SubscriptionID string          `json:"subscription_id"`
	Source         string          `json:"source"`
	Type           string          `json:"type"`
	Filter         json.RawMessage `json:"filter"`
	Reason         string          `json:"reason"`
}

// PreviewEventResponse summarizes the same account-scoped matching decision
// used by the asynchronous fanout worker. Subscription slices are bounded
// samples; the counts cover every candidate.
type PreviewEventResponse struct {
	SchemaVersionMismatchCount int                        `json:"schema_version_mismatch_count"`
	EventID                    string                     `json:"event_id"`
	Source                     string                     `json:"source"`
	Type                       string                     `json:"type"`
	CandidateCount             int                        `json:"candidate_count"`
	MatchedCount               int                        `json:"matched_count"`
	FilterMismatchCount        int                        `json:"filter_mismatch_count"`
	OtherMismatchCount         int                        `json:"other_mismatch_count"`
	Matches                    []EventPreviewSubscription `json:"matches"`
	NonMatches                 []EventPreviewSubscription `json:"non_matches"`
	Truncated                  bool                       `json:"truncated"`
}

// SendAppMessageRequest is the application-inbox contract. Gregale wraps the
// caller's data in a CloudEvents 1.0 envelope and places it on the target
// application's durable invocation queue. Source defaults to "gregale.send";
// ID and Time default to server-generated values.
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

func (r *SendAppMessageRequest) UnmarshalJSON(data []byte) error {
	type wire SendAppMessageRequest
	var decoded struct {
		*wire
		LegacyContentType string `json:"data_content_type"`
	}
	value := wire{}
	decoded.wire = &value
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	if decoded.LegacyContentType != "" {
		if value.DataContentType != "" && value.DataContentType != decoded.LegacyContentType {
			return fmt.Errorf("conflicting datacontenttype spellings")
		}
		value.DataContentType = decoded.LegacyContentType
	}
	*r = SendAppMessageRequest(value)
	return nil
}

// SendAppMessageResponse confirms that the message is durably queued. ID is
// the invocation identifier used by the existing status, DLQ, and replay
// surfaces; EventID is the CloudEvents id delivered in the payload.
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

// EventSubscriptionSpec is the declarative configuration owned by a release.
type EventSubscriptionSpec struct {
	Source             string                   `json:"source"`
	Type               string                   `json:"type"`
	Filter             json.RawMessage          `json:"filter"`
	SchemaVersions     []string                 `json:"schema_versions,omitempty"`
	RoutingRetryPolicy *EventRoutingRetryPolicy `json:"routing_retry_policy,omitempty"`
	WorkPolicy         string                   `json:"work_policy,omitempty"`
	WorkKey            string                   `json:"work_key,omitempty"`
	WorkFairnessKey    string                   `json:"work_fairness_key,omitempty"`
	WorkAction         string                   `json:"work_action,omitempty"`
	Ordered            bool                     `json:"ordered,omitempty"`
}

// EventSubscriptionResponse is one manifest-declared subscription currently
// reconciled for an app. Filter is the normalized JSON object used by the
// router when matching published events.
type EventSubscriptionResponse struct {
	SchemaVersions     []string                 `json:"schema_versions,omitempty"`
	RoutingRetryPolicy *EventRoutingRetryPolicy `json:"routing_retry_policy,omitempty"`
	ID                 string                   `json:"id"`
	AppID              string                   `json:"app_id"`
	Source             string                   `json:"source"`
	Type               string                   `json:"type"`
	Filter             json.RawMessage          `json:"filter"`
	WorkPolicy         string                   `json:"work_policy,omitempty"`
	WorkKey            string                   `json:"work_key,omitempty"`
	WorkFairnessKey    string                   `json:"work_fairness_key,omitempty"`
	WorkAction         string                   `json:"work_action,omitempty"`
	Ordered            bool                     `json:"ordered,omitempty"`
	Enabled            bool                     `json:"enabled"`
	// Environment is the project environment slug whose events the
	// subscription receives; omitted is production (ADR-20261104120000).
	Environment string    `json:"environment,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// EventSubscriptionListResponse is the app-scoped, read-only subscription
// inventory used by the CLI and dashboard integrations.
type EventSubscriptionListResponse struct {
	AppSlug       string                      `json:"app_slug"`
	Subscriptions []EventSubscriptionResponse `json:"subscriptions"`
}

// EventDeliveryResponse is the safe, metadata-only projection of an original
// event-triggered invocation or its replay. Payloads and handler results stay
// behind the per-invocation endpoint; this view answers whether a published
// event reached a worker and whether the row is a replay.
type EventDeliveryResponse struct {
	InvocationID     string     `json:"invocation_id"`
	InvocationSource string     `json:"invocation_source"`
	EventID          string     `json:"event_id"`
	EventSource      string     `json:"event_source"`
	EventType        string     `json:"event_type"`
	SubscriptionID   string     `json:"subscription_id,omitempty"`
	State            string     `json:"state"`
	Attempts         int        `json:"attempts"`
	LastError        string     `json:"last_error,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	CompletedAt      *time.Time `json:"completed_at,omitempty"`
}

// EventFanoutFailureResponse describes a recipient that terminally failed
// before an invocation could be created.
type EventFanoutFailureResponse struct {
	EventID        string    `json:"event_id"`
	EventSource    string    `json:"event_source"`
	EventType      string    `json:"event_type"`
	SubscriptionID string    `json:"subscription_id"`
	State          string    `json:"state"`
	Attempts       int       `json:"attempts"`
	FailureCode    string    `json:"failure_code"`
	Retryable      bool      `json:"retryable"`
	LastError      string    `json:"last_error"`
	CreatedAt      time.Time `json:"created_at"`
	FailedAt       time.Time `json:"failed_at"`
}

// EventFanoutAttemptResponse is one immutable, bounded routing outcome or explicit
// operator replay request for an event recipient.
type EventFanoutAttemptResponse struct {
	FilterReason      string    `json:"filter_reason,omitempty"`
	FilterReasonCode  string    `json:"filter_reason_code,omitempty"`
	RetryStopReason   string    `json:"retry_stop_reason,omitempty"`
	CapacityScope     string    `json:"capacity_scope,omitempty"`
	CapacityDeferrals int64     `json:"capacity_deferrals,omitempty"`
	DetailsTruncated  bool      `json:"details_truncated,omitempty"`
	SubscriptionID    string    `json:"subscription_id"`
	Action            string    `json:"action"`
	State             string    `json:"state"`
	AttemptNumber     int       `json:"attempt_number"`
	FailureCode       string    `json:"failure_code,omitempty"`
	Retryable         bool      `json:"retryable"`
	LastError         string    `json:"last_error,omitempty"`
	OccurredAt        time.Time `json:"occurred_at"`
}

// EventFanoutAttemptHistoryResponse contains the bounded attempt timeline for
// one event identity and app.
type EventFanoutAttemptHistoryResponse struct {
	Coverage       string                              `json:"coverage"`
	Summaries      []EventFanoutHistorySummaryResponse `json:"summaries"`
	AppSlug        string                              `json:"app_slug"`
	EventSource    string                              `json:"event_source"`
	EventID        string                              `json:"event_id"`
	SubscriptionID string                              `json:"subscription_id,omitempty"`
	History        []EventFanoutAttemptResponse        `json:"history"`
	NextBefore     string                              `json:"next_before,omitempty"`
}

// EventFanoutHistorySummaryResponse survives detail compaction with its receipt.
// Counters cover recorded observations, including migration checkpoints only.
type EventFanoutHistorySummaryResponse struct {
	SubscriptionID      string     `json:"subscription_id"`
	ObservedOutcomes    int64      `json:"observed_outcomes"`
	CapacityDeferrals   int64      `json:"capacity_deferrals"`
	CoalescedOutcomes   int64      `json:"coalesced_outcomes"`
	CompactedOutcomes   int64      `json:"compacted_outcomes"`
	CompactedThroughID  int64      `json:"compacted_through_id,omitempty"`
	CompactedThroughAt  *time.Time `json:"compacted_through_at,omitempty"`
	FirstCapacityWaitAt *time.Time `json:"first_capacity_wait_at,omitempty"`
	LastCapacityWaitAt  *time.Time `json:"last_capacity_wait_at,omitempty"`
	LastCapacityScope   string     `json:"last_capacity_scope,omitempty"`
	RetainedRecords     int64      `json:"retained_records"`
	RetainedBytes       int64      `json:"retained_bytes"`
}

// EventDeliveryListResponse contains invocation lifecycle rows and terminal
// recipient routing failures, each ordered newest first with its own cursor.
type EventDeliveryListResponse struct {
	AppSlug          string                       `json:"app_slug"`
	Deliveries       []EventDeliveryResponse      `json:"deliveries"`
	NextBefore       string                       `json:"next_before,omitempty"`
	FanoutFailures   []EventFanoutFailureResponse `json:"fanout_failures"`
	NextFanoutBefore string                       `json:"next_fanout_before,omitempty"`
}

// ReplayEventFanoutFailureRequest identifies one failed recipient by the
// published event's scoped identity and its acceptance-time subscription.
type ReplayEventFanoutFailureRequest struct {
	RecoveryExpectation *EventRoutingRecoveryExpectation `json:"recovery_expectation,omitempty"`
	ExpectedGeneration  *int64                           `json:"expected_generation,omitempty"`
	ExpectedAcceptedAt  *time.Time                       `json:"expected_accepted_at,omitempty"`
	AllowExpired        bool                             `json:"allow_expired,omitempty"`
	EventID             string                           `json:"event_id"`
	EventSource         string                           `json:"event_source"`
	SubscriptionID      string                           `json:"subscription_id"`
}

// ReplayEventFanoutFailureResponse confirms that one recipient was returned
// to the durable fanout queue.
type ReplayEventFanoutFailureResponse struct {
	EventID        string `json:"event_id"`
	EventSource    string `json:"event_source"`
	SubscriptionID string `json:"subscription_id"`
	State          string `json:"state"`
}

// ReplayRetryableEventFanoutFailuresRequest requeues up to Limit terminal
// fanout recipients for one app. Empty EventSource and EventID search the
// retained app failure history; otherwise they identify one published event.
type ReplayRetryableEventFanoutFailuresRequest struct {
	EventSource string `json:"event_source,omitempty"`
	EventID     string `json:"event_id,omitempty"`
	Limit       int    `json:"limit,omitempty"`
}

// ReplayRetryableEventFanoutFailuresResponse reports a bounded fanout replay.
type ReplayRetryableEventFanoutFailuresResponse struct {
	AppSlug       string `json:"app_slug"`
	ReplayedCount int    `json:"replayed_count"`
	HasMore       bool   `json:"has_more"`
}

// Wire DTOs for the v1 REST API (spec Appendix A). Defined once here so apid and
// the faas CLI share exactly one contract; `--json` output stability (UX §3.2)
// depends on these shapes.

// PrewarmRequest schedules temporary capacity restoration ahead of a known
// demand window. The scheduler starts the restore during its lead time.
type PrewarmRequest struct {
	Count     int       `json:"count"`
	WakeAt    time.Time `json:"wake_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// PrewarmIntentResponse is the durable scheduler state returned by the
// prewarm API. ClaimedAt/FiredAt stay nullable until schedd reaches those
// lifecycle transitions.
type PrewarmIntentResponse struct {
	ID            string     `json:"id"`
	AppID         string     `json:"app_id"`
	Count         int        `json:"count"`
	WakeAt        time.Time  `json:"wake_at"`
	ExpiresAt     time.Time  `json:"expires_at"`
	Trigger       string     `json:"trigger"`
	Status        string     `json:"status"`
	CreatedAt     time.Time  `json:"created_at"`
	ClaimedAt     *time.Time `json:"claimed_at,omitempty"`
	FiredAt       *time.Time `json:"fired_at,omitempty"`
	AdmittedCount int        `json:"admitted_count,omitempty"`
	Outcome       string     `json:"outcome,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
}

// ServiceReliabilityPolicy controls one declared outbound dependency.
// Zero values retain platform defaults; MaxAttempts=1 disables replay.
// The timeout covers post-authorization routing, wake, forwarding and replay.
// An earlier caller deadline wins, and established Upgrade sessions detach.
type ServiceReliabilityPolicy struct {
	TimeoutMS          int  `json:"timeout_ms,omitempty" yaml:"timeout_ms,omitempty"`
	MaxAttempts        int  `json:"max_attempts,omitempty" yaml:"max_attempts,omitempty"`
	MinRemainingMS     int  `json:"min_remaining_ms,omitempty" yaml:"min_remaining_ms,omitempty"`
	RetryBudgetPercent int  `json:"retry_budget_percent,omitempty" yaml:"retry_budget_percent,omitempty"`
	AllowNonIdempotent bool `json:"allow_non_idempotent,omitempty" yaml:"allow_non_idempotent,omitempty"`
}

// CreateAppRequest creates an app or function.
type CreateAppRequest struct {
	// ProjectID places a new app in an existing project in the same workspace.
	ProjectID string `json:"project_id,omitempty"`
	// ManagedKind "auth" creates the app for Gregale Auth (`gregale auth
	// create`): up to ExemptAuthAppsPerAccount such apps run outside the
	// plan's deployed apps, and one deploys only with a ready auth database
	// binding (ADR-20261206194000). Requires the application_auth gate.
	ManagedKind string `json:"managed_kind,omitempty"`
	Slug        string `json:"slug"`
	// Visibility controls public versus authenticated private ingress. Empty
	// defaults to public; internal is available on every plan.
	Visibility string `json:"visibility,omitempty"`
	// AllowedServiceCallers restricts internal callers to these logical app
	// names. Omitted/null preserves same-account access; [] denies all.
	AllowedServiceCallers *[]string `json:"allowed_service_callers,omitempty"`
	// SandboxCallerEnvironments are the environments whose deployments accept
	// calls from sandbox sessions that name this app (ADR-20261223130000 §1).
	// Omitted or empty accepts none.
	SandboxCallerEnvironments *[]string `json:"sandbox_caller_environments,omitempty"`
	// TenantSandboxCallerEnvironments is SandboxCallerEnvironments for the
	// sessions of platform tenants (ADR-20261225075804 §2).
	TenantSandboxCallerEnvironments *[]string `json:"tenant_sandbox_caller_environments,omitempty"`
	// AgentCallerEnvironments is SandboxCallerEnvironments for the account's
	// hosted agent runs (ADR-20261230130000 §1).
	AgentCallerEnvironments *[]string `json:"agent_caller_environments,omitempty"`
	// SandboxTargetEnvironments are the environments whose code may connect
	// to sandbox sessions that let this app in (ADR-20261225075804 §1).
	// Omitted or empty allows none.
	SandboxTargetEnvironments *[]string `json:"sandbox_target_environments,omitempty"`
	// AllowedServiceCallScopes grants named callers a narrower method/path
	// policy. When present, callers absent from the map are denied.
	AllowedServiceCallScopes *ServiceCallerScopes `json:"allowed_service_call_scopes,omitempty"`
	// ServiceBindingTargets declares outbound same-account services for a
	// standalone app. The platform derives binding keys and internal URLs.
	ServiceBindingTargets *[]string `json:"service_binding_targets,omitempty"`
	// ServiceReliability configures timeout and retry behavior per declared
	// outbound service. Omitted retains the platform defaults.
	ServiceReliability map[string]ServiceReliabilityPolicy `json:"service_reliability,omitempty"`
	// ServiceBindingPolicy defaults to account for standalone apps; declared
	// opts into gateway enforcement of ServiceBindingTargets.
	ServiceBindingPolicy *ServiceBindingPolicy `json:"service_binding_policy,omitempty"`
	// ServiceBindingTransport selects the canonical service URL scheme for
	// standalone bindings. Omitted preserves the legacy HTTP URL contract.
	ServiceBindingTransport *ServiceBindingTransport `json:"service_binding_transport,omitempty"`
	Type                    string                   `json:"type,omitempty"`             // "app" (default) | "function"
	Runtime                 string                   `json:"runtime,omitempty"`          // node22|python312|go124|go124-alpine|node24|python313|binary for functions
	RAMMB                   int                      `json:"ram_mb,omitempty"`           // 0 => StandaloneAppDefaultRAMMB; the plan's RAM when vcpu is set
	VCPU                    int                      `json:"vcpu,omitempty"`             // 0 => plan default; explicit values must match the plan RAM/vCPU shape
	CPUMillicores           int                      `json:"cpu_millicores,omitempty"`   // 0 => 1000; allowed: 250, 500, 1000
	ResourceProfile         string                   `json:"resource_profile,omitempty"` // named RAM/CPU shape; overrides omitted resource values
	MaxConcurrency          int                      `json:"max_concurrency,omitempty"`
	IdleTimeoutS            int                      `json:"idle_timeout_s,omitempty"`
	// Lifecycle settings are app-level defaults merged into every future
	// deployment manifest. Empty execution_mode/restart_policy and zero
	// deadline/retry values retain the mode/plan defaults. For service mode,
	// an omitted max_concurrency defaults to the requested desired replicas.
	ExecutionMode    string                `json:"execution_mode,omitempty"`
	RestartPolicy    string                `json:"restart_policy,omitempty"`
	AfterRestore     *AfterRestoreHook     `json:"after_restore,omitempty"`
	BeforeCheckpoint *BeforeCheckpointHook `json:"before_checkpoint,omitempty"`
	// Warmup names the path init snapshot priming GETs instead of the
	// readiness path (ADR-20261114153000). An empty path clears it.
	Warmup *WarmupHook `json:"warmup,omitempty"`
	// Pause declares when the platform may pause the VM (ADR-1151):
	// between_requests, when_idle or never. Empty selects the default for
	// the app's type.
	Pause string `json:"pause,omitempty"`
	// IssueCapture turns automatic issue capture on ("auto") or off ("off")
	// for new deployments. Omitted, new apps on a plan with Issues get auto
	// while the feature is released (ADR-20261223211542).
	IssueCapture     string           `json:"issue_capture,omitempty"`
	Profiling        *ProfilingConfig `json:"profiling,omitempty"`
	Tracing          *TracingConfig   `json:"tracing,omitempty"`
	StartupDeadlineS int              `json:"startup_deadline_s,omitempty"`
	MaxRetries       int              `json:"max_retries,omitempty"`
	StopGracePeriodS int              `json:"stop_grace_period_s,omitempty"`
	StopSignal       string           `json:"stop_signal,omitempty"`
	// RequestTimeoutS overrides the app's request wall-clock budget in
	// seconds. Zero inherits the plan/type default; positive values are
	// bounded by the plan request-budget ceiling.
	RequestTimeoutS int `json:"request_timeout_s,omitempty"`
	// FunctionConcurrency is how many requests one Node or Python function
	// worker serves at once (ADR-1342); zero keeps one.
	FunctionConcurrency int `json:"function_concurrency,omitempty"`
	// RetryPolicy is the app-level default for invocation retries. Binding
	// and per-invocation overrides take precedence over this policy.
	RetryPolicy     *RetryPolicyDTO  `json:"retry_policy,omitempty"`
	ServiceReplicas *ServiceReplicas `json:"service_replicas,omitempty"`
	WorkerReplicas  *WorkerScaling   `json:"worker_replicas,omitempty"`
	// Ports declares additional workload listeners. Named TCP entries may be
	// selected at the public edge with the `--port-<name>` hostname form;
	// UDP entries remain guest-only discovery endpoints.
	Ports []WorkloadPort `json:"ports,omitempty"`
	// Favicon is an optional base64-encoded payload served at /favicon.ico;
	// the gateway returns 204 when the decoded payload exceeds 32 KiB.
	Favicon []byte `json:"favicon,omitempty"`
	// RobotsTxt is the optional per-app robots policy. Empty uses the
	// platform allow-all default.
	RobotsTxt string `json:"robots_txt,omitempty"`
	// HeadWakes opts the app into waking a parked app for HEAD /.
	HeadWakes bool `json:"head_wakes,omitempty"`
	// CrawlerPolicy controls known monitor/crawler requests. Empty defaults
	// to wake; cached serves an existing edge cache and never wakes; block
	// returns 503 + Retry-After.
	CrawlerPolicy string `json:"crawler_policy,omitempty"`
	// PreAuthRateLimit opts into a bounded per-source ingress throttle.
	PreAuthRateLimit *PreAuthRateLimitConfig `json:"pre_auth_rate_limit,omitempty"`
	// HealthPath selects the monitor-facing health endpoint. Empty uses
	// /healthz. The gateway answers this path from the last known wake state
	// unless HealthPathWakes is enabled.
	HealthPath string `json:"health_path,omitempty"`
	// HealthPathWakes opts Pro/Scale apps into waking for health probes.
	HealthPathWakes bool `json:"health_path_wakes,omitempty"`
	// SessionAffinity enables best-effort cookie-based routing to the same
	// running instance. It is off by default.
	SessionAffinity *bool `json:"session_affinity,omitempty"`
	// VersionAffinityCookie derives rollout affinity from this browser cookie.
	VersionAffinityCookie        string `json:"version_affinity_cookie,omitempty"`
	VersionAffinityManagedCookie bool   `json:"version_affinity_managed_cookie,omitempty"`
	RevisionPinTTLSeconds        int    `json:"revision_pin_ttl_seconds,omitempty"`
	// ReleasePolicy (ADR-1446): "safe" (default) or "immediate".
	ReleasePolicy string `json:"release_policy,omitempty"`
	// ReleaseProbePaths (ADR-1449): up to ReleaseProbePathsMax GET paths the
	// default rollout probe checks instead of "/".
	ReleaseProbePaths []string `json:"release_probe_paths,omitempty"`
	// StreamingEnabled (issue #471) lets a customer opt out of
	// streaming at creation time. nil → plan default (Free off,
	// Hobby+ on). Explicit false on a Hobby/Pro/Scale plan = opt out
	// (a synchronous JSON API that wants Content-Length). Explicit
	// true on Free = rejected by apid with 403 plan_streaming_not_allowed.
	StreamingEnabled *bool `json:"streaming_enabled,omitempty"`
	// WarmSnapshotEnabled (issue #470 / ADR-055) opts the brand-new
	// app into the two-tier snapshot path (warm.snap on top of
	// init.snap). nil → plan default (Free/Hobby off; Pro/Scale on).
	// Explicit true on Free/Hobby = rejected by apid with 403
	// plan_warm_snapshot_not_allowed. Explicit false on Pro/Scale =
	// opt out (an app the customer knows will run cold every time).
	WarmSnapshotEnabled *bool `json:"warm_snapshot_enabled,omitempty"`
	// RequireAuthn (issue #560 / issue #695) opts the brand-new app into
	// per-deployment authentication. When true, gatewayd-internal
	// demands a valid Authorization: Bearer <token> header on every
	// routed request (the token must belong to the app's owning
	// account — cross-account tokens receive 403). nil → apid applies
	// the per-plan default (issue #695 / ADR-080): Free=false/"open",
	// Hobby=true/"open", Pro=true/"bearer", Scale=true/"bearer".
	// Explicit true on Free = rejected by apid with 403
	// plan_require_authn_not_allowed (the per-plan gate). Pointer
	// distinguishes "use the plan default" (nil) from "explicit false"
	// (opt out at create time, e.g. for a Hobby staging app that wants
	// the buffered public path) or "explicit true" (force-on for a
	// Free customer who is about to migrate to Hobby and wants to test
	// the path ahead of plan upgrade).
	RequireAuthn *bool `json:"require_authn,omitempty"`
	// PlatformTenantRequired requires verified customer identity from the first request.
	// Omitted and false default to the existing open tenant policy.
	PlatformTenantRequired *bool `json:"platform_tenant_required,omitempty"`
	// WarmSnapshotMinRequests overrides the per-app request-count
	// threshold for warm-tier capture at creation time. nil → plan
	// default (5 on Pro/Scale; 0 on Free/Hobby). Range [1, 100].
	WarmSnapshotMinRequests *int `json:"warm_snapshot_min_requests,omitempty"`
	// WarmSnapshotMinMs overrides the per-app time-since-first-ready
	// threshold for warm-tier capture at creation time. nil → plan
	// default (2000 on Pro/Scale; 0 on Free/Hobby). Range [100, 60000].
	WarmSnapshotMinMs *int `json:"warm_snapshot_min_ms,omitempty"`
	// WarmPoolSize requests a paused warm-pool size. Omitted uses the
	// default of zero; non-zero values require Hobby or higher and may
	// not exceed the app's effective max_concurrency.
	WarmPoolSize *int `json:"warm_pool_size,omitempty"`
	// WebSocketEnabled (issue #676 / ADR-080) opts the brand-new
	// app into the raw-bytes Upgrade bridge (WebSocket / h2c /
	// MQTT-over-WS / long-poll). nil → plan default (Free off;
	// Hobby/Pro/Scale on). Explicit true on Free = rejected by
	// apid with 403 plan_websocket_not_allowed. Explicit false
	// on Hobby/Pro/Scale = opt out (a synchronous JSON API that
	// does not want long-poll connections pinning a wake past
	// wake_idle_timeout). The default-on shape mirrors the
	// streaming pattern from issue #471 — same fail-closed
	// contract, same Plan.WebSocketEnabled() accessor.
	WebSocketEnabled *bool `json:"websocket_enabled,omitempty"`
	// AppProtocol (ADR-124) is the per-app wire-protocol selector
	// (closed-set {http1, http2, grpc}). nil → apid applies the
	// universal default "http1" (Create) / "don't touch" (Update).
	// http2 is universally opt-in. grpc is Hobby/Pro/Scale only —
	// Free customers who set "grpc" are rejected by apid with 403
	// plan_app_protocol_grpc_not_allowed. Out-of-set values are
	// rejected with 400 app_protocol_invalid. See
	// pkg/api/limits.go::Plan.AppProtocolAllowed for the gate and
	// ADR-124 §Plan gating for the closed-set rationale.
	AppProtocol *string `json:"app_protocol,omitempty"`
	// RouteMetricsEnabled (ADR-093) opts the brand-new app into the
	// per-route observability surface (gatewayd-internal emits
	// `gateway_request_duration_seconds{app,route,class}` etc. plus
	// the bounded in-memory reader at
	// GET /v1/internal/apps/{slug}/routes). nil → plan default
	// (Free off; Hobby/Pro/Scale on). Explicit true on Free =
	// rejected by apid with 403 plan_route_metrics_not_allowed.
	// Explicit false on Hobby/Pro/Scale = opt out (a synchronous
	// JSON API that does not want per-route cardinality on the
	// box). The default-on shape mirrors the WebSocketEnabled
	// pattern from issue #676 — same fail-closed contract, same
	// Plan.RouteMetricsEnabled() accessor.
	RouteMetricsEnabled *bool `json:"route_metrics_enabled,omitempty"`
	// MaintenanceMode (ADR-091 amendment) opts the new app into
	// 503 + Retry-After mode at create time. The coarse sibling of
	// the kind=maintenance edge rule — the customer wants "this
	// whole app is in maintenance" without per-rule ceremony.
	// Free-tier allowed (no IsPaidOnly change); the per-app
	// apps_maintenance_mode_notify trigger (migration 00221)
	// fires pg_notify('app_changed', NEW.id) on a flip so the
	// gatewayd-internal apps LRU cache can be flushed.
	MaintenanceMode *bool `json:"maintenance_mode,omitempty"`
	// OverflowNode (Tier A10 / ADR-088) is the customer's per-app
	// preferred spill target for cross-node pressure rebalance.
	// Wire type is the human-readable compute_nodes.name; apid
	// resolves the name to the UUID server-side via
	// Store.ComputeNodeByName. nil at create time = "no
	// preference" (default A9 fallback). Empty-string "" at
	// create time is rejected with 422 invalid_overflow_node —
	// create-time has no "clear" path because the column starts
	// NULL.
	OverflowNode *string `json:"overflow_node,omitempty"`
}

// CreatePreviewRequest provisions a pull-request preview for an existing app.
// The preview gets the stable slug pr-{pr_number}-{parent_slug}; source bytes
// are supplied separately through the source-ref deployment endpoint.
type CreatePreviewRequest struct {
	PRNumber int `json:"pr_number"`
	TTLHours int `json:"ttl_hours,omitempty"`
}

// PreviewResourceResponse is the first-class preview read model. It keeps
// streamed logs and time-windowed metrics behind their native endpoints while
// making those endpoints, the effective app configuration, production
// baseline, artifact comparison, and expiration discoverable from one object.
type PreviewResourceResponse struct {
	App                  AppResponse                      `json:"app"`
	Parent               *AppResponse                     `json:"parent,omitempty"`
	LatestDeployment     *DeploymentResponse              `json:"latest_deployment,omitempty"`
	ProductionDeployment *DeploymentResponse              `json:"production_deployment,omitempty"`
	Changes              PreviewProductionChangesResponse `json:"changes_from_production"`
	Links                PreviewResourceLinksResponse     `json:"links"`
}

// PreviewProductionChangesResponse summarizes safe, non-secret differences
// between a preview and its production parent.
type PreviewProductionChangesResponse struct {
	ArtifactChanged            bool                    `json:"artifact_changed"`
	PreviewArtifact            PreviewArtifactResponse `json:"preview_artifact"`
	ProductionArtifact         PreviewArtifactResponse `json:"production_artifact"`
	ConfigurationChangedGroups []string                `json:"configuration_changed_groups"`
}

// PreviewArtifactResponse is the strongest available immutable identity for a
// deployment plus enough provenance for a human-readable comparison.
type PreviewArtifactResponse struct {
	DeploymentID string `json:"deployment_id,omitempty"`
	Revision     int    `json:"revision,omitempty"`
	Status       string `json:"status,omitempty"`
	ImageDigest  string `json:"image_digest,omitempty"`
	SourceSHA256 string `json:"source_sha256,omitempty"`
	CommitSHA    string `json:"commit_sha,omitempty"`
	BuildID      string `json:"build_id,omitempty"`
}

// PreviewResourceLinksResponse points to the preview's public URL and native
// observability/configuration APIs. Logs remain SSE and metrics remain
// time-windowed instead of being embedded as stale snapshots.
type PreviewResourceLinksResponse struct {
	URL           string `json:"url"`
	Logs          string `json:"logs"`
	Metrics       string `json:"metrics"`
	Configuration string `json:"configuration"`
}

// PreviewEnvironmentStatusResponse reports the complete current-head workload
// set for a GitHub-managed PR preview. Developer previews have no recorded set.
type PreviewEnvironmentStatusResponse struct {
	RootSlug             string                             `json:"root_slug"`
	RepoFullName         string                             `json:"repo_full_name"`
	PRNumber             int                                `json:"pr_number"`
	CommitSHA            string                             `json:"commit_sha"`
	Phase                string                             `json:"phase"`
	Ready                bool                               `json:"ready"`
	Summary              string                             `json:"summary"`
	LiveWorkloads        int                                `json:"live_workloads"`
	TotalWorkloads       int                                `json:"total_workloads"`
	Members              []PreviewEnvironmentMemberResponse `json:"members"`
	Diagnosis            *PreviewEnvironmentDiagnosis       `json:"diagnosis,omitempty"`
	Reproduction         *PreviewReproductionPlan           `json:"reproduction,omitempty"`
	Feedback             *PreviewFeedback                   `json:"feedback,omitempty"`
	BrowserCheck         *PreviewBrowserCheck               `json:"browser_check,omitempty"`
	BrowserCheckRequired bool                               `json:"browser_check_required,omitempty"`
	BrowserCheckSetup    *PreviewBrowserSetup               `json:"browser_check_setup,omitempty"`
}

// PreviewEnvironmentDiagnosis describes the recorded PR head using stored evidence.
type PreviewEnvironmentDiagnosis struct {
	CommitSHA             string                        `json:"commit_sha"`
	Phase                 string                        `json:"phase"`
	VerificationStatus    string                        `json:"verification_status"`
	Verification          *PreviewVerificationResponse  `json:"verification,omitempty"`
	WorkloadVerifications []PreviewWorkloadVerification `json:"workload_verifications,omitempty"`
	Configuration         *PreviewConfigurationReport   `json:"configuration_preflight,omitempty"`
	Failure               *PreviewEnvironmentFailure    `json:"failure,omitempty"`
	NextAction            string                        `json:"next_action,omitempty"`
}

// PreviewEnvironmentFailure identifies the first blocked workload or setup stage.
type PreviewEnvironmentFailure struct {
	Stage        string `json:"stage"`
	Workload     string `json:"workload,omitempty"`
	ParentApp    string `json:"parent_app,omitempty"`
	DeploymentID string `json:"deployment_id,omitempty"`
	CommitSHA    string `json:"commit_sha,omitempty"`
	LogsURL      string `json:"logs_url,omitempty"`
}

// PreviewEnvironmentMemberResponse identifies one expected workload and its
// newest preview deployment at the recorded PR head.
type PreviewEnvironmentMemberResponse struct {
	AppID            string                            `json:"app_id"`
	Slug             string                            `json:"slug"`
	WorkloadName     string                            `json:"workload_name"`
	AppStatus        string                            `json:"app_status"`
	PreviewState     string                            `json:"preview_state"`
	DeploymentID     string                            `json:"deployment_id"`
	DeploymentStatus string                            `json:"deployment_status"`
	ExpiresAt        *time.Time                        `json:"expires_at,omitempty"`
	Changes          *PreviewProductionChangesResponse `json:"changes_from_production,omitempty"`
	Links            *PreviewResourceLinksResponse     `json:"links,omitempty"`
}

// UpsertDevSessionRequest describes the application shape for an expiring,
// CLI-managed developer preview. The project identity lives in the URL path;
// WorkspaceID separates developers and local source trees within that project.
type UpsertDevSessionRequest struct {
	Type        string              `json:"type,omitempty"`         // "app" (default) | "function"
	Runtime     string              `json:"runtime,omitempty"`      // required for functions
	WorkspaceID string              `json:"workspace_id,omitempty"` // opaque, CLI-derived local workspace identity
	Postgres    *DevPostgresRequest `json:"postgres,omitempty"`
	Buckets     []DevBucketRequest  `json:"buckets,omitempty"`
	// LeaseSeconds chooses how long the environment survives after its
	// latest sync. Zero (omitted) keeps api.DeveloperLeaseDefault; any other
	// value must lie within [DeveloperLeaseMin, plan DeveloperLeaseMax].
	LeaseSeconds int64 `json:"lease_seconds,omitempty"`
	// Watch opts the environment into watch mode (ADR-1170): it runs Command,
	// the app's development server, instead of the production build. Omitted
	// turns watch mode off. Takes effect from the next developer build.
	Watch *DevWatch `json:"watch,omitempty"`
	// GoCommand builds `cmd/<GoCommand>` of the Go module at the source root
	// (ADR-20261026120412), as a project service's build_go_command does.
	// Omitted builds what the source builds by default. Takes effect from the
	// next developer build.
	GoCommand string `json:"go_command,omitempty"`
}

// DevWatch is a developer environment's watch-mode setting (ADR-1170).
type DevWatch struct {
	// Command starts the development server, for example "npm run dev".
	// At most DevWatchCommandMaxBytes, one line.
	Command string `json:"command"`
}

// DevPatchPreview reports whether one developer sync could have been applied
// as a live source patch to the deployment that was live when it was uploaded
// (ADR-740 phase 1). Reason is one of the DevPatchReason* values.
type DevPatchPreview struct {
	Eligible     bool   `json:"eligible"`
	Reason       string `json:"reason,omitempty"`
	ChangedPaths int    `json:"changed_paths"`
	PatchBytes   int64  `json:"patch_bytes"`
	// Generation is set when this sync published a live patch; poll
	// GET /v1/dev/sessions/{project}/patches/{generation} for delivery.
	Generation int64 `json:"generation,omitempty"`
	// BuildDeferredUntil is set when the sync's convergence build waits
	// for the developer to stop saving (ADR-20261021221906): the live patch is the
	// sync, and a later sync supersedes this build before it starts.
	BuildDeferredUntil *time.Time `json:"build_deferred_until,omitempty"`
}

// DevPatchStatusResponse reports whether a published live patch reached the
// running developer environment (ADR-740). State is pending until an instance
// acknowledges it, then applied, or failed with ErrorCode.
type DevPatchStatusResponse struct {
	Generation int64      `json:"generation"`
	State      string     `json:"state"`
	CreatedAt  time.Time  `json:"created_at"`
	AppliedAt  *time.Time `json:"applied_at,omitempty"`
	ApplyMS    int64      `json:"apply_ms,omitempty"`
	ErrorCode  string     `json:"error_code,omitempty"`
}

// DevPostgresRequest opts a developer session into an isolated managed
// PostgreSQL database. The connection credential is injected into the app's
// secret environment; it is never returned over this API.
type DevPostgresRequest struct {
	Region string `json:"region,omitempty"`
}

// DevPostgresResponse is the non-sensitive receipt for an automatically
// managed developer database and its app binding.
type DevPostgresResponse struct {
	DatabaseID     string `json:"database_id"`
	Name           string `json:"name"`
	State          string `json:"state"`
	BindingID      string `json:"binding_id"`
	BindingState   string `json:"binding_state"`
	EnvironmentKey string `json:"environment_key"`
	// MigrationEnvironmentKey names the release-only migration credential the
	// database is also bound to (MIGRATION_DATABASE_URL). Empty from a control
	// plane that binds none.
	MigrationEnvironmentKey string `json:"migration_environment_key,omitempty"`
}

// DevPostgresLocalLoginRequest asks for a local login on the developer
// session's database (ADR-20261203140817).
type DevPostgresLocalLoginRequest struct {
	WorkspaceID string `json:"workspace_id"`
}

// DevPostgresLocalLoginResponse carries a local login's connection URLs.
// They are returned once and never stored.
type DevPostgresLocalLoginResponse struct {
	ID         string    `json:"id"`
	DatabaseID string    `json:"database_id"`
	ExpiresAt  time.Time `json:"expires_at"`
	// DatabaseURL is a read_write login, as the session app's DATABASE_URL.
	DatabaseURL string `json:"database_url"`
	// MigrationDatabaseURL can change the schema, as the session app's
	// MIGRATION_DATABASE_URL.
	MigrationDatabaseURL string `json:"migration_database_url"`
}

// DevSessionResponse is returned when a developer preview is created or its
// lease is refreshed. App.URL is the stable browser URL for this account and
// developer workspace; ExpiresAt is renewed whenever the CLI syncs source.
type DevSessionResponse struct {
	App       AppResponse          `json:"app"`
	ExpiresAt time.Time            `json:"expires_at"`
	Postgres  *DevPostgresResponse `json:"postgres,omitempty"`
	Buckets   []DevBucketResponse  `json:"buckets,omitempty"`
	// Watch is the stored watch-mode setting (ADR-1170); omitted when off.
	Watch *DevWatch `json:"watch,omitempty"`
	// GoCommand is the stored Go command (ADR-20261026120412); omitted when
	// none. A client that asked for one and finds it missing is talking to an
	// API that ignores the request field.
	GoCommand string `json:"go_command,omitempty"`
	// LivePatches reports whether this control plane delivers ADR-740 live
	// source patches. Watch mode is only faster than a developer build when
	// they are delivered, so automatic watch selection falls back without
	// them. Omitted by servers that predate the field.
	LivePatches *bool `json:"live_patches,omitempty"`
}

// DevSessionSummary is one developer environment in GET /v1/dev/sessions.
// App is the backing dev-* slug, accepted by DELETE /v1/dev/sessions/{project}?app=.
type DevSessionSummary struct {
	Project   string    `json:"project"`
	App       string    `json:"app"`
	URL       string    `json:"url"`
	State     string    `json:"state,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}

// DevSessionListResponse lists the account's developer environments.
type DevSessionListResponse struct {
	Sessions []DevSessionSummary `json:"sessions"`
}

// RegisterScenarioTestRequest binds developer sessions to one isolated run.
// Workload is the logical .svc name seen by sibling applications.
type RegisterScenarioTestRequest struct {
	SuspendResume         *rehearsalresume.Spec   `json:"suspend_resume,omitempty"`
	ColdStart             *rehearsalcold.Spec     `json:"cold_start,omitempty"`
	ManagedWork           *rehearsalwork.Plan     `json:"managed_work,omitempty"`
	CommandVersion        int                     `json:"command_version,omitempty"`
	Simulation            *ScenarioSimulationPlan `json:"simulation,omitempty"`
	NetworkMode           string                  `json:"network_mode,omitempty"`
	Members               []ScenarioTestWorkload  `json:"members"`
	WebhookMode           string                  `json:"webhook_mode,omitempty"`
	ActionEvidenceVersion int                     `json:"action_evidence_version,omitempty"`
	// ScenarioTest marks a `gregale test` run, which needs the
	// scenario-tests capability even with members only. A `gregale dev
	// --all` group registers members only and omits it, so it stays open to
	// every developer environment.
	ScenarioTest bool `json:"scenario_test,omitempty"`
}

// RegisterScenarioTestResponse acknowledges durable capture before deployment.
// Ordinary namespace registration keeps its existing 204 response.
type RegisterScenarioTestResponse struct {
	SuspendResumeSHA256   string `json:"suspend_resume_sha256,omitempty"`
	ColdStartSHA256       string `json:"cold_start_sha256,omitempty"`
	ManagedWorkSHA256     string `json:"managed_work_sha256,omitempty"`
	CommandVersion        int    `json:"command_version,omitempty"`
	RecorderVersion       int    `json:"recorder_version,omitempty"`
	SimulationSHA256      string `json:"simulation_sha256,omitempty"`
	NetworkMode           string `json:"network_mode,omitempty"`
	WebhookMode           string `json:"webhook_mode"`
	PolicyVersion         int    `json:"policy_version"`
	ActionEvidenceVersion int    `json:"action_evidence_version,omitempty"`
}

type ScenarioTestWorkload struct {
	Workload string `json:"workload"`
	AppSlug  string `json:"app_slug"`
}

// InjectScenarioTestChaosRequest installs bounded HTTP, DNS, and TCP faults on
// service calls within one registered scenario run. The server supplies the expiry;
// callers cannot choose an absolute timestamp or target an unregistered app.
type InjectScenarioTestChaosRequest struct {
	DurationMS int64                   `json:"duration_ms"`
	Rules      []ScenarioTestChaosRule `json:"rules"`
}

// ScenarioTestChaosRule describes one bounded HTTP, DNS, or TCP fault for scenario service calls.
type ScenarioTestChaosRule struct {
	CorrelationScope  string `json:"correlation_scope,omitempty"`
	From              string `json:"from,omitempty"`
	To                string `json:"to"`
	Kind              string `json:"kind"`
	Percent           int    `json:"percent"`
	LatencyMS         int64  `json:"latency_ms,omitempty"`
	StatusCode        int    `json:"status_code,omitempty"`
	RetryAfterSeconds int64  `json:"retry_after_seconds,omitempty"`
	Seed              uint64 `json:"seed"`
	Port              int    `json:"port,omitempty"`
	Direction         string `json:"direction,omitempty"`
	RateKiBPerSecond  int64  `json:"rate_kib_per_second,omitempty"`
	ResetAfterMS      int64  `json:"reset_after_ms,omitempty"`
}

type InjectScenarioTestChaosResponse struct {
	ExpiresAt      time.Time `json:"expires_at"`
	RulesInstalled int       `json:"rules_installed"`
	Generation     string    `json:"generation"`
}

type ScenarioTestChaosMatchesResponse struct {
	Generation string                   `json:"generation,omitempty"`
	Matches    []ScenarioTestChaosMatch `json:"matches"`
}

type ScenarioTestChaosMatch struct {
	RuleID string `json:"rule_id"`
	Count  int64  `json:"count"`
}

// UpdateAppRequest is the partial-update payload for PATCH /v1/apps/{slug}.
// AppDeploySettingsCondition is a precondition for a single-app settings PATCH.
// ExpectedSettings includes every targeted field, including fields that already
// match the desired value and are therefore omitted from the partial update.
type AppDeploySettingsCondition struct {
	ExpectedAppID        string                     `json:"expected_app_id"`
	ExpectedDeploymentID string                     `json:"expected_deployment_id"`
	ExpectedSettings     map[string]json.RawMessage `json:"expected_settings"`
}

// All fields are pointers so the wire form can distinguish "not set" from
// "set to zero".
type UpdateAppRequest struct {
	// DeploySettingsCondition makes single-app recovery settings updates
	// conditional on the app, deployment and observed targeted fields.
	DeploySettingsCondition *AppDeploySettingsCondition `json:"deploy_settings_condition,omitempty"`
	// ExpectedServiceBindingFingerprint guards service-only updates atomically.
	ExpectedServiceBindingFingerprint *string `json:"expected_service_binding_fingerprint,omitempty"`
	// Visibility changes the app's edge exposure. Nil leaves it unchanged;
	// values are public or internal. Internal is available on every plan.
	Visibility *string `json:"visibility,omitempty"`
	// AllowedServiceCallers is raw JSON to preserve three PATCH states:
	// omitted (unchanged), null (same-account access), array (replace, with
	// [] denying all). The handler validates and normalizes the array.
	AllowedServiceCallers json.RawMessage `json:"allowed_service_callers,omitempty"`
	// SandboxCallerEnvironments are the environments whose deployments accept
	// calls from sandbox sessions that name this app (ADR-20261223130000 §1).
	// Nil leaves them unchanged; [] accepts none.
	SandboxCallerEnvironments *[]string `json:"sandbox_caller_environments,omitempty"`
	// TenantSandboxCallerEnvironments is SandboxCallerEnvironments for the
	// sessions of platform tenants (ADR-20261225075804 §2).
	TenantSandboxCallerEnvironments *[]string `json:"tenant_sandbox_caller_environments,omitempty"`
	// AgentCallerEnvironments is SandboxCallerEnvironments for the account's
	// hosted agent runs (ADR-20261230130000 §1).
	AgentCallerEnvironments *[]string `json:"agent_caller_environments,omitempty"`
	// SandboxTargetEnvironments are the environments whose code may connect
	// to sandbox sessions that let this app in (ADR-20261225075804 §1).
	// Nil leaves them unchanged; [] allows none.
	SandboxTargetEnvironments *[]string `json:"sandbox_target_environments,omitempty"`
	// AllowedServiceCallScopes is raw JSON so omitted leaves the current policy,
	// null clears it, and an object (including {}) replaces it.
	AllowedServiceCallScopes json.RawMessage `json:"allowed_service_call_scopes,omitempty"`
	// ServiceBindingTargets replaces the standalone outbound target list.
	// Omitted/null leaves it unchanged; [] clears every binding.
	ServiceBindingTargets *[]string `json:"service_binding_targets,omitempty"`
	// ServiceReliability is a full replacement. Omitted leaves it unchanged;
	// null or {} clears all dependency-specific overrides.
	ServiceReliability json.RawMessage `json:"service_reliability,omitempty"`
	// ServiceBindingPolicy switches caller-side authorization. Omitted/null
	// leaves it unchanged; set account to restore legacy same-account access.
	ServiceBindingPolicy *ServiceBindingPolicy `json:"service_binding_policy,omitempty"`
	// ServiceBindingTransport changes the canonical URL scheme injected for
	// bindings. Omitted/null leaves the current transport unchanged.
	ServiceBindingTransport *ServiceBindingTransport `json:"service_binding_transport,omitempty"`
	RAMMB                   *int                     `json:"ram_mb,omitempty"`
	CPUMillicores           *int                     `json:"cpu_millicores,omitempty"`
	ResourceProfile         *string                  `json:"resource_profile,omitempty"` // named RAM/CPU shape; nil = no change
	IdleTimeoutS            *int                     `json:"idle_timeout_s,omitempty"`
	MaxConcurrency          *int                     `json:"max_concurrency,omitempty"`
	// Lifecycle settings are partial updates. A non-nil service_replicas
	// replaces the full policy; use min=max=desired=0 to scale a service to
	// zero. desired must fit the app's max_concurrency; include both fields
	// when raising the target. Switching away from service clears the old
	// replica policy and drains live service replicas.
	ExecutionMode    *string               `json:"execution_mode,omitempty"`
	RestartPolicy    *string               `json:"restart_policy,omitempty"`
	AfterRestore     *AfterRestoreHook     `json:"after_restore,omitempty"`
	BeforeCheckpoint *BeforeCheckpointHook `json:"before_checkpoint,omitempty"`
	// Warmup names the path init snapshot priming GETs instead of the
	// readiness path (ADR-20261114153000). An empty path clears it.
	Warmup *WarmupHook `json:"warmup,omitempty"`
	// Pause replaces the declared pause value; "" restores the default.
	Pause *string `json:"pause,omitempty"`
	// IssueCapture replaces the automatic issue capture setting: "auto" or
	// "off" (ADR-20261223211542). It applies from the next deployment;
	// "off" also refuses events from running instances at once.
	IssueCapture     *string          `json:"issue_capture,omitempty"`
	Profiling        *ProfilingConfig `json:"profiling,omitempty"`
	Tracing          *TracingConfig   `json:"tracing,omitempty"`
	StartupDeadlineS *int             `json:"startup_deadline_s,omitempty"`
	MaxRetries       *int             `json:"max_retries,omitempty"`
	StopGracePeriodS *int             `json:"stop_grace_period_s,omitempty"`
	StopSignal       *string          `json:"stop_signal,omitempty"`
	// RequestTimeoutS overrides the app request wall-clock budget in
	// seconds. A pointer distinguishes an explicit 0 (restore the plan
	// default) from an omitted field.
	RequestTimeoutS *int `json:"request_timeout_s,omitempty"`
	// FunctionConcurrency sets how many requests one Node or Python function
	// worker serves at once (ADR-1342). It takes effect on the next deploy;
	// an explicit 0 restores one request per worker.
	FunctionConcurrency *int `json:"function_concurrency,omitempty"`
	// FunctionImage replaces what a function adds to its runtime's base image
	// (ADR-20261225170000); {} clears it. It takes effect on the next deploy.
	FunctionImage *FunctionImage `json:"function_image,omitempty"`
	// FunctionCallables replaces the names a function's typed client may
	// call and their app slugs (ADR-20261111150000); {} clears them. It takes
	// effect on the next deploy, as GREGALE_FUNCTIONS.
	FunctionCallables *map[string]string `json:"function_callables,omitempty"`
	// FunctionInputSchema replaces the JSON Schema typed-client calls to
	// the function are checked against; {} clears it. It takes effect on
	// the next deploy.
	FunctionInputSchema *json.RawMessage `json:"function_input_schema,omitempty"`
	// RequestRateLimitRPS and RequestRateLimitBurst override the app-wide
	// request token bucket without changing the deployment. Zero restores the
	// plan default; positive values may lower, but never exceed, the plan cap.
	RequestRateLimitRPS   *int `json:"request_rate_limit_rps,omitempty"`
	RequestRateLimitBurst *int `json:"request_rate_limit_burst,omitempty"`
	// RetryPolicy replaces the app-level invocation retry default. An
	// explicit empty object clears the default; nil leaves it unchanged.
	RetryPolicy     *RetryPolicyDTO  `json:"retry_policy,omitempty"`
	ServiceReplicas *ServiceReplicas `json:"service_replicas,omitempty"`
	WorkerReplicas  *WorkerScaling   `json:"worker_replicas,omitempty"`
	// Ports replaces the app-owned listener declaration. An empty slice clears
	// the declaration; nil leaves it unchanged.
	Ports *[]WorkloadPort `json:"ports,omitempty"`
	// Favicon replaces the per-app edge icon. An empty slice clears it;
	// nil leaves the existing icon unchanged.
	Favicon *[]byte `json:"favicon,omitempty"`
	// RobotsTxt replaces the per-app robots policy; an empty string restores
	// the platform allow-all default. Nil leaves the existing value unchanged.
	RobotsTxt *string `json:"robots_txt,omitempty"`
	// HeadWakes controls whether HEAD / may wake this app. Nil is unchanged.
	HeadWakes *bool `json:"head_wakes,omitempty"`
	// CrawlerPolicy changes the known monitor/crawler wake policy. Nil is
	// unchanged; an empty string restores the default wake policy.
	CrawlerPolicy *string `json:"crawler_policy,omitempty"`
	// PreAuthRateLimit replaces the guard configuration; mode=off disables it.
	PreAuthRateLimit *PreAuthRateLimitConfig `json:"pre_auth_rate_limit,omitempty"`
	// HealthPath replaces the monitor-facing health endpoint. Nil is
	// unchanged; an empty string restores /healthz.
	HealthPath *string `json:"health_path,omitempty"`
	// HealthPathWakes controls whether health probes may wake the app. Nil is
	// unchanged; enabling it is restricted to Pro/Scale.
	HealthPathWakes *bool `json:"health_path_wakes,omitempty"`
	// SessionAffinity toggles best-effort cookie-based routing to the same
	// running instance. Nil leaves the current setting unchanged.
	SessionAffinity *bool `json:"session_affinity,omitempty"`
	// VersionAffinityCookie replaces the cookie source; empty disables it.
	VersionAffinityCookie        *string `json:"version_affinity_cookie,omitempty"`
	VersionAffinityManagedCookie *bool   `json:"version_affinity_managed_cookie,omitempty"`
	RevisionPinTTLSeconds        *int    `json:"revision_pin_ttl_seconds,omitempty"`
	// OldTabProtection serves browser tabs opened before a deploy from the
	// release they loaded. Turning it on sets a 24 h revision pin window when
	// the app has none.
	OldTabProtection *bool `json:"old_tab_protection,omitempty"`
	// MigrationCheck is what a deploy does about risky new SQL migrations:
	// "warn" or "block".
	MigrationCheck *string `json:"migration_check,omitempty"`
	// APIChangeCheck is what a deploy does about changes that break its API clients:
	// "warn" or "block".
	APIChangeCheck *string `json:"api_change_check,omitempty"`
	// ReleasePolicy (ADR-1446) replaces the app's default rollout for
	// production releases: "safe" or "immediate".
	ReleasePolicy *string `json:"release_policy,omitempty"`
	// ReleaseProbePaths (ADR-1449) replaces the paths the default rollout
	// probe checks; an empty list restores "/".
	ReleaseProbePaths *[]string `json:"release_probe_paths,omitempty"`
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
	// EgressPorts (ADR-361) replaces the app's extra TCP egress ports on
	// top of 80/443. Pro and Scale only (plan cap
	// Plan.EgressExtraPortsMax); SMTP, remote-admin, IRC, mining and DNS
	// ports are refused. An empty list clears them.
	EgressPorts *[]int `json:"egress_ports,omitempty"`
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
	// StreamingEnabled (issue #471) toggles the per-app streaming
	// response path through gatewayd-internal. When true (or unset on a plan
	// where the default is true), gatewayd-internal streams the response body
	// from the guest through to the client with a periodic 200 ms /
	// 256 KiB tx_bytes flush; when false, the legacy buffered path
	// runs (spec §4.1: 25 MB / 300 s). Plan-gated upstream: Free
	// returns 403 plan_streaming_not_allowed. Hobby/Pro/Scale may
	// PATCH true → false to opt out (e.g. a synchronous JSON API
	// that wants Content-Length). Pointer distinguishes "don't
	// touch" (nil) from "explicit false" (*bool=false).
	StreamingEnabled *bool `json:"streaming_enabled,omitempty"`
	// WebSocketEnabled (issue #676 / ADR-080) toggles the per-app
	// raw-bytes Upgrade bridge. When true (or unset on a plan
	// where the default is true), gatewayd-internal detects
	// Connection: Upgrade + Upgrade: <token> on inbound requests
	// and routes them via ForwardRawStream to the guest netns TCP
	// socket. When false, the upgrade detector returns 501 with
	// x-faas-error-reason: websocket_not_on_plan. Plan-gated
	// upstream: Free returns 403 plan_websocket_not_allowed when
	// a customer attempts PATCH true. Hobby/Pro/Scale may PATCH
	// true → false to opt out (e.g. a synchronous JSON API that
	// does not want long-poll pinning). Pointer distinguishes
	// "don't touch" (nil) from "explicit false" (*bool=false).
	WebSocketEnabled *bool `json:"websocket_enabled,omitempty"`
	// AppProtocol (ADR-124) is the per-app wire-protocol selector
	// (closed-set {http1, http2, grpc}). nil → apid applies the
	// universal default "http1" (Create) / "don't touch" (Update).
	// http2 is universally opt-in. grpc is Hobby/Pro/Scale only —
	// Free customers who set "grpc" are rejected by apid with 403
	// plan_app_protocol_grpc_not_allowed. Out-of-set values are
	// rejected with 400 app_protocol_invalid. See
	// pkg/api/limits.go::Plan.AppProtocolAllowed for the gate and
	// ADR-124 §Plan gating for the closed-set rationale.
	AppProtocol *string `json:"app_protocol,omitempty"`
	// RouteMetricsEnabled (ADR-093) toggles the per-app per-route
	// observability surface. When true (or unset on a plan where
	// the default is true), gatewayd-internal emits the per-route
	// Prometheus series and serves the per-app reader at
	// GET /v1/internal/apps/{slug}/routes. When false, the
	// routeLabelSet is empty for this app and the per-route series
	// do not appear on the /metrics scrape. Plan-gated upstream:
	// Free returns 403 plan_route_metrics_not_allowed when a
	// customer attempts PATCH true. Hobby/Pro/Scale may PATCH
	// true → false to opt out. Pointer distinguishes "don't
	// touch" (nil) from "explicit false" (*bool=false).
	RouteMetricsEnabled *bool `json:"route_metrics_enabled,omitempty"`
	// OnlyAllowDeclaredRoutes makes the gateway enforce the app's declared
	// endpoint contract before waking an instance. When enabled, use the
	// optional DeclaredRoutes list for an explicit contract; when omitted or
	// empty the imported per-app OpenAPI document is used.
	OnlyAllowDeclaredRoutes *bool            `json:"only_allow_declared_routes,omitempty"`
	DeclaredRoutes          *[]DeclaredRoute `json:"declared_routes,omitempty"`
	// MaintenanceMode (ADR-091 amendment) opts the app into
	// 503 + Retry-After mode via PATCH. Pointer distinguishes
	// "don't touch" (nil) from "explicit false" (*bool=false).
	// Free-tier allowed (no IsPaidOnly change); the
	// apps_maintenance_mode_notify trigger fires pg_notify on
	// flip so the gatewayd-internal apps LRU cache stays fresh.
	MaintenanceMode *bool `json:"maintenance_mode,omitempty"`
	// RequireSigned (issue #472 / ADR-054) gates OCI image deploys on
	// a valid cosign signature from a trusted publisher (mirrors AWS
	// Lambda's Code Signing for Lambda). When true, imaged verifies
	// the deploy image against the per-app trusted-publisher list
	// (PUT /v1/apps/{slug}/trusted_signers/{name}) before any
	// buildImageLayer work. Default false — pre-PR apps stay on the
	// open-deploy path. Pointer distinguishes "don't touch" (nil)
	// from "explicit false" (opt out). Admin-only via PATCH
	// /v1/apps/{slug}; not plan-gated (any plan may opt in).
	// Source-tarball deploys (Railpack path) bypass the gate by
	// design — builds run inside ephemeral builder microVMs
	// (ADR-003) and the customer image is never shipped over the wire.
	RequireSigned *bool `json:"require_signed,omitempty"`
	// WarmSnapshotEnabled (issue #470 / ADR-055) toggles the
	// two-tier snapshot path on an existing app. Pointer
	// distinguishes "don't touch" (nil) from "explicit false"
	// (opt out of warm capture). Plan-gated upstream: Free/Hobby
	// + true returns 403 plan_warm_snapshot_not_allowed. The
	// Pro/Scale default (on) applies to brand-new apps at
	// CreateApp time; this PATCH lets a customer flip it on for
	// a Free/Hobby app they later upgrade, or off for a Pro app
	// they know runs cold every time.
	WarmSnapshotEnabled *bool `json:"warm_snapshot_enabled,omitempty"`
	// RequireAuthn (issue #560) toggles per-deployment authentication
	// on an existing app. Pointer distinguishes "don't touch"
	// (nil) from "explicit false" (opt out — back to the public
	// path). Plan-gated upstream: Free/Hobby + true returns 403
	// plan_require_authn_not_allowed. The default (false) applies
	// to brand-new apps at CreateApp time regardless of plan, so
	// every existing customer stays public-by-default. Token
	// scope is enforced by gatewayd-internal's authz branch, not
	// here: a valid token from a different account receives 403
	// at the gateway, not at the PATCH endpoint.
	RequireAuthn *bool `json:"require_authn,omitempty"`
	// ConsumerAuthMode (ADR-120) controls end-customer API-key
	// authentication. "optional" accepts anonymous requests and stamps a
	// consumer when a valid key is present; "required" rejects anonymous
	// requests. Nil leaves the existing mode unchanged.
	ConsumerAuthMode *string `json:"consumer_auth_mode,omitempty"`
	// PlatformTenantRequired rejects app traffic without verified tenant identity.
	PlatformTenantRequired *bool `json:"platform_tenant_required,omitempty"`
	// PublicAuth (issue #477 / ADR-079) toggles per-app
	// public-URL auth (open|bearer|basic). nil = don't
	// touch the column (pre-#477 behaviour preserved).
	// Non-nil with the SetPublicAuth bit set replaces the
	// apps row's public_auth_mode + public_auth_basic
	// columns atomically. Plan-gated upstream:
	// bearer=Hobby+, basic=Pro+; the apid validator
	// returns 402 plan_public_auth_{bearer,basic}_not_allowed
	// when the customer's plan lacks the gate. On the
	// 'open' / 'bearer' shapes, the BasicUser/BasicPass
	// fields are ignored and any existing sealed blob is
	// cleared; on 'basic' the apid seal step writes a new
	// secretbox-sealed APP_BASIC_AUTH blob carrying
	// {basic_user, basic_pass} and gatewayd-internal
	// unseals at boot (60s cache + db.NotifyKeyChanged
	// invalidation on the hot path).
	PublicAuth    *PublicAuthBlock `json:"public_auth,omitempty"`
	SetPublicAuth bool             `json:"-"`
	// WarmSnapshotMinRequests overrides the per-app request-count
	// threshold for warm-tier capture. nil → keep current value
	// (or apply the plan default on a future create). Range
	// [1, 100] — out-of-range values return 422
	// invalid_warm_snapshot_min_requests.
	WarmSnapshotMinRequests *int `json:"warm_snapshot_min_requests,omitempty"`
	// WarmSnapshotMinMs overrides the per-app time-since-first-ready
	// threshold for warm-tier capture. nil → keep current value.
	// Range [100, 60000] — out-of-range values return 422
	// invalid_warm_snapshot_min_ms.
	WarmSnapshotMinMs *int `json:"warm_snapshot_min_ms,omitempty"`
	// WarmPoolSize is the desired paused warm-pool size. nil means no
	// change; zero explicitly disables the pool.
	WarmPoolSize *int `json:"warm_pool_size,omitempty"`
	// EvictionPriority (issue #475) classifies the app under
	// cross-account RAM pressure. Values: 'best_effort' (default,
	// pre-#475 behaviour) or 'reserved' (opt-in protected tier).
	// The plan gate is enforced in apid — Free PATCH 'reserved'
	// returns 403 plan_eviction_priority_reserved_not_allowed.
	// The per-account cap (Plan.ReservedConcurrencyPerAccount)
	// returns 422 plan_eviction_priority_reserved_quota. nil → keep
	// current value (or apply the schema default 'best_effort' on
	// a future create). Flipping between the two values is
	// always allowed (any plan may go in either direction once
	// the reserved tier is unlocked) — the cap is over APPS, not
	// instances, so flipping down always frees a slot.
	EvictionPriority *string `json:"eviction_priority,omitempty"`
	// OverflowNode (Tier A10 / ADR-088) is the customer's per-app
	// preferred spill target for cross-node pressure rebalance.
	// Tri-state: nil = no change, "" = clear (back to A9 default
	// fallback), non-empty = resolve server-side (404 on unknown
	// name → 422 invalid_overflow_node; 422 on inactive node).
	// Resolution is `Store.ComputeNodeByName(name)` → the FK on
	// apps.overflow_node (migration 00167). Engine consults the
	// resolved UUID on the next pressured sweep; falls through to
	// A9 if the peer has no headroom or is inactive.
	OverflowNode *string `json:"overflow_node,omitempty"`
	// CORSDefaultEnabled (CORS improvements D1 / ADR-091
	// appendix) opts the app into the soft default-CORS
	// fallback. When true, every incoming response is
	// stamped with a CORS header set derived from
	// CORSDefaultOrigins whenever no explicit kind=cors
	// edge rule matches. nil → keep current value
	// (existing PATCH semantics); explicit false opts out;
	// explicit true opts in. The Set-bit in the
	// pgstore-level UpdateApp distinguishes "unset" from
	// "explicit flip" so partial-PATCH stays bit-for-bit
	// additive on the wire.
	CORSDefaultEnabled *bool `json:"cors_default_enabled,omitempty"`
	// CORSDefaultOrigins (CORS improvements D1) is the
	// per-app default allowlist. Same grammar as
	// EdgeRuleCORSAction.AllowOrigins — concrete origins,
	// '*.example.com' subdomain wildcards, 'localhost:*'
	// port wildcards, or '*' (denied when credentials
	// are enabled, same footgun guard as the explicit
	// rule). nil slice or len==0 means "no default
	// fallback"; when CORSDefaultEnabled is true the
	// validator requires a non-empty value (otherwise
	// the fallback is a silent no-op and the customer
	// wonders why nothing changed). Stamped on the
	// gateway hot path by reusing pkg/gateway's
	// matchOrigin predicate against this list.
	CORSDefaultOrigins *[]string `json:"cors_default_origins,omitempty"`
	// RootDir, WorkloadName, StartCommand mirror the apps table
	// columns added in Phase 1 (migration 00074). The customer-facing
	// PATCH handler (cmd/apid/handlers_ext.go) ignores them today —
	// they're populated by pkg/reconcile in PR-G/H via the internal
	// updateApp flow. json tags keep them off the customer wire
	// surface (`omitempty` on every field, no separate routes
	// targeting these) so an existing CLI SDK never sends them.
	RootDir      *string `json:"-"`
	WorkloadName *string `json:"-"`
	StartCommand *string `json:"-"`
	// ScalingPolicy is the per-app autoscaling configuration
	// (issue #462 / ADR-058). nil pointer = "don't touch the
	// jsonb column"; non-nil with the Set bit set = "replace the
	// jsonb column with this shape". The DTO uses value semantics
	// (not pointer-to-int) so the wire form can omit fields
	// ("scale_out_cooldown_s: 0" = "set to the engine default")
	// without a three-state "unset / zero / explicit" dance.
	// SetScalingPolicy (parallel to SetMinInstances above)
	// distinguishes "don't touch" (nil pointer) from "explicit
	// zero policy" (non-nil struct with zero fields = "scale to
	// zero, the v1 contract"). Plan-gated upstream:
	//   MinInstances > 0   → Hobby+ (was Pro/Scale, PR-A
	//                              tier-up)
	//   MaxInstances > 0   → Hobby+ (new gate at PR-A)
	//   Target.Metric != "" → Hobby+ (PR-A ships the DTO; PR-C
	//                              wires the engine)
	//   Worker-class concurrent_requests → 422
	//                              (scaling_target_incompatible_with_
	//                              workload_class, PR-D carve-out)
	// Cooldowns clamped to package constants
	// (`MinScaleOutCooldownS` / `MaxScaleOutCooldownS` /
	// `MinScaleInCooldownS` / `MaxScaleInCooldownS`).
	ScalingPolicy    *ScalingPolicy `json:"scaling_policy,omitempty"`
	SetScalingPolicy bool           `json:"-"`
}

// DeclaredRoute is an explicit pre-wake route declaration. Path parameters
// use OpenAPI's `{name}` segment syntax; methods are HTTP verbs (for example
// ["GET", "POST"]).
type DeclaredRoute struct {
	Path    string   `json:"path"`
	Methods []string `json:"methods"`
}

// CreateAPIConsumerRequest creates a stable API consumer identity within an app.
type CreateAPIConsumerRequest struct {
	ExternalRef string `json:"external_ref"`
	Name        string `json:"name"`
	// TrialDays starts the consumer's one free trial at the next UTC minute
	// (ADR-1314); 0 means none.
	TrialDays int `json:"trial_days,omitempty"`
}

// PutAPIConsumerTrialRequest starts a consumer's trial or moves the end of
// a running one (ADR-1314). Set days (from the trial's start) or ends_at.
type PutAPIConsumerTrialRequest struct {
	Days   int        `json:"days,omitempty"`
	EndsAt *time.Time `json:"ends_at,omitempty"`
}

// APIConsumerTrialResponse is a consumer's free trial: usage in
// [starts_at, ends_at) is priced at zero (ADR-1314).
type APIConsumerTrialResponse struct {
	ConsumerID string    `json:"consumer_id"`
	StartsAt   time.Time `json:"starts_at"`
	EndsAt     time.Time `json:"ends_at"`
	Active     bool      `json:"active"`
}

// PutAPIConsumerBillingPolicyRequest sets an app's overdue rule (ADR-1315):
// consumers whose exported invoice is unpaid block_overdue_after_days after
// its due date are refused until it is paid or voided.
type PutAPIConsumerBillingPolicyRequest struct {
	BlockOverdueAfterDays *int `json:"block_overdue_after_days"`
}

// APIConsumerBillingPolicyResponse is an app's overdue rule.
type APIConsumerBillingPolicyResponse struct {
	AppID                 string    `json:"app_id"`
	BlockOverdueAfterDays int       `json:"block_overdue_after_days"`
	UpdatedAt             time.Time `json:"updated_at"`
}

// APIConsumerOverdueHoldResponse is one consumer the gateway refuses
// because of an overdue invoice.
type APIConsumerOverdueHoldResponse struct {
	ConsumerID string    `json:"consumer_id"`
	ExportID   string    `json:"export_id"`
	DueAt      time.Time `json:"due_at"`
	Since      time.Time `json:"since"`
}

// APIConsumerOverdueHoldListResponse lists an app's blocked consumers,
// oldest due date first.
type APIConsumerOverdueHoldListResponse struct {
	Holds []APIConsumerOverdueHoldResponse `json:"holds"`
}

// PlatformTenantTrialResponse is a platform tenant's free trial: its usage
// in [starts_at, ends_at) is priced at zero (ADR-1322).
type PlatformTenantTrialResponse struct {
	TenantID string    `json:"tenant_id"`
	StartsAt time.Time `json:"starts_at"`
	EndsAt   time.Time `json:"ends_at"`
	Active   bool      `json:"active"`
}

// PlatformTenantBillingPolicyResponse is an account's overdue rule for
// platform tenants (ADR-1324).
type PlatformTenantBillingPolicyResponse struct {
	BlockOverdueAfterDays int       `json:"block_overdue_after_days"`
	UpdatedAt             time.Time `json:"updated_at"`
}

// PlatformTenantOverdueHoldResponse is one platform tenant the gateway
// refuses because of an overdue invoice.
type PlatformTenantOverdueHoldResponse struct {
	TenantID string    `json:"tenant_id"`
	ExportID string    `json:"export_id"`
	DueAt    time.Time `json:"due_at"`
	Since    time.Time `json:"since"`
}

// PlatformTenantOverdueHoldListResponse lists an account's blocked tenants,
// oldest due date first.
type PlatformTenantOverdueHoldListResponse struct {
	Holds []PlatformTenantOverdueHoldResponse `json:"holds"`
}

// APIConsumerResponse is the public representation of an API consumer.
type APIConsumerResponse struct {
	ID                      string     `json:"id"`
	AppID                   string     `json:"app_id"`
	ExternalRef             string     `json:"external_ref"`
	Name                    string     `json:"name"`
	Status                  string     `json:"status"`
	CreatedAt               time.Time  `json:"created_at"`
	UpdatedAt               time.Time  `json:"updated_at"`
	RevokedAt               *time.Time `json:"revoked_at,omitempty"`
	ManagedByPlatformTenant bool       `json:"managed_by_platform_tenant,omitempty"`
	// EnvironmentID is the project environment the consumer belongs to;
	// omitted for production.
	EnvironmentID string `json:"environment_id,omitempty"`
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

// APIConsumerUsageBucketResponse is one billing-oriented UTC minute bucket
// for a stable API consumer. It contains raw request facts; pricing and rate
// cards are intentionally a later layer.
type APIConsumerUsageBucketResponse struct {
	WindowStart   time.Time `json:"window_start"`
	RequestCount  int64     `json:"request_count"`
	ErrorCount    int64     `json:"error_count"`
	BillableUnits int64     `json:"billable_units"`
}

// APIConsumerUsageResponse is the owner-facing read surface for
// GET /v1/apps/{slug}/consumers/{consumer_id}/usage. Anonymous traffic is
// retained separately under the internal __anonymous__ key and is never
// exposed through this consumer-specific endpoint.
type APIConsumerUsageResponse struct {
	ConsumerID     string                           `json:"consumer_id"`
	PeriodStart    time.Time                        `json:"period_start"`
	PeriodEnd      time.Time                        `json:"period_end"`
	RequestCount   int64                            `json:"request_count"`
	ErrorCount     int64                            `json:"error_count"`
	BillableUnits  int64                            `json:"billable_units"`
	Buckets        []APIConsumerUsageBucketResponse `json:"buckets"`
	AsOf           string                           `json:"as_of"`
	RouteBreakdown []APIConsumerRouteUsage          `json:"route_breakdown,omitempty"`
	MeterBreakdown []APIConsumerMeterUsage          `json:"meter_breakdown,omitempty"`
}

// APIConsumerRouteUsage gives unweighted billable requests by route template.
type APIConsumerRouteUsage struct {
	Route            string `json:"route"`
	BillableRequests int64  `json:"billable_requests"`
}

// APIConsumerMeterUsage reports the names and counts supplied by the app.
type APIConsumerMeterUsage struct {
	Meter string `json:"meter"`
	Units int64  `json:"units"`
}

type APIConsumerQuoteBreakdown struct {
	WaivedUnits            int64  `json:"waived_units,omitempty"`
	Route                  string `json:"route,omitempty"`
	Unit                   string `json:"unit"`
	Model                  string `json:"model,omitempty"`
	RateCardID             string `json:"rate_card_id,omitempty"`
	PriceMillicentsPerUnit int64  `json:"price_millicents_per_unit"`
	BillableUnits          int64  `json:"billable_units"`
	IncludedUnits          int64  `json:"included_units"`
	ChargedUnits           int64  `json:"charged_units"`
	AmountMillicents       int64  `json:"amount_millicents"`
	Trial                  bool   `json:"trial,omitempty"`
}

// CreateAPIConsumerRateCardRequest creates an immutable app-level request
// price. If effective_from is omitted, the server starts the card at the next
// UTC minute so no partial minute is priced under two different cards.
type CreateAPIConsumerRateCardRequest struct {
	Currency               string `json:"currency"`
	PriceMillicentsPerUnit int64  `json:"price_millicents_per_unit"`
	// IncludedUnitsPerMonth is a free allowance per consumer per UTC
	// calendar month while this card is effective (ADR-950).
	IncludedUnitsPerMonth int64 `json:"included_units_per_month,omitempty"`
	// Tiers is an optional graduated ladder (ADR-951) that replaces the
	// flat price and allowance; price_millicents_per_unit is then ignored.
	Tiers []APIConsumerRateCardTier `json:"tiers,omitempty"`
	// RouteWeights counts each request on a listed "METHOD /template" route
	// as that many units (ADR-952); unlisted routes count 1.
	RouteWeights map[string]int64 `json:"route_weights,omitempty"`
	ModelPrices  map[string]int64 `json:"model_prices,omitempty"`
	// PlanID adds the version to a consumer plan's price history (ADR-953);
	// empty prices the app default plan.
	PlanID        string     `json:"plan_id,omitempty"`
	EffectiveFrom *time.Time `json:"effective_from,omitempty"`
	// Unit is what the card prices (ADR-1308): request (default),
	// compute_second, or response_megabyte. Compute and response size count
	// billable requests per consumer minute, rounded to the nearest unit.
	Unit string `json:"unit,omitempty"`
	// TierMode is how tiers price a month (ADR-1309): graduated (default)
	// prices each unit at its position's step; volume prices every unit at
	// the step the month's total reaches.
	TierMode string `json:"tier_mode,omitempty"`
	// BaseFeeMillicentsPerMonth is a fixed charge per consumer per UTC
	// month, and MinimumMillicentsPerMonth a minimum usage charge, topped
	// up when usage costs less (ADR-1316). The card in force when a
	// consumer's month starts sets both for that month.
	BaseFeeMillicentsPerMonth int64 `json:"base_fee_millicents_per_month,omitempty"`
	MinimumMillicentsPerMonth int64 `json:"minimum_millicents_per_month,omitempty"`
	// ProrateMonthlyFees scales both in a consumer's first month to the
	// share of it left after the consumer was created (ADR-1325).
	ProrateMonthlyFees bool `json:"prorate_monthly_fees,omitempty"`
}

// APIConsumerRateCardTier is one step of a graduated ladder. Units whose
// position in the consumer's UTC month is below up_to (and at or above the
// previous step's up_to) cost price_millicents_per_unit; a null up_to is the
// unbounded last step.
type APIConsumerRateCardTier struct {
	UpTo                   *int64 `json:"up_to"`
	PriceMillicentsPerUnit int64  `json:"price_millicents_per_unit"`
}

// APIConsumerRateCardResponse is the owner-facing representation of one
// immutable app-level request price.
type APIConsumerRateCardResponse struct {
	ID                     string                    `json:"id"`
	AppID                  string                    `json:"app_id"`
	Currency               string                    `json:"currency"`
	Unit                   string                    `json:"unit"`
	PriceMillicentsPerUnit int64                     `json:"price_millicents_per_unit"`
	IncludedUnitsPerMonth  int64                     `json:"included_units_per_month"`
	Tiers                  []APIConsumerRateCardTier `json:"tiers,omitempty"`
	TierMode               string                    `json:"tier_mode"`
	RouteWeights           map[string]int64          `json:"route_weights,omitempty"`
	ModelPrices            map[string]int64          `json:"model_prices,omitempty"`
	PlanID                 string                    `json:"plan_id,omitempty"`
	// Monthly base fee and minimum spend per consumer (ADR-1316), prorated
	// in a consumer's first month when prorate_monthly_fees (ADR-1325).
	BaseFeeMillicentsPerMonth int64     `json:"base_fee_millicents_per_month,omitempty"`
	MinimumMillicentsPerMonth int64     `json:"minimum_millicents_per_month,omitempty"`
	ProrateMonthlyFees        bool      `json:"prorate_monthly_fees,omitempty"`
	EffectiveFrom             time.Time `json:"effective_from"`
	CreatedAt                 time.Time `json:"created_at"`
}

// APIConsumerRateCardListResponse wraps an app's rate-card history in
// chronological order.
type APIConsumerRateCardListResponse struct {
	RateCards []APIConsumerRateCardResponse `json:"rate_cards"`
}

// APIConsumerUsageQuoteBucketResponse is one usage minute priced by the rate
// card effective at that minute. An empty rate_card_id marks unpriced usage.
type APIConsumerUsageQuoteBucketResponse struct {
	WaivedUnits            int64     `json:"waived_units,omitempty"`
	Model                  string    `json:"model,omitempty"`
	WindowStart            time.Time `json:"window_start"`
	BillableUnits          int64     `json:"billable_units"`
	RateCardID             string    `json:"rate_card_id,omitempty"`
	Currency               string    `json:"currency,omitempty"`
	PriceMillicentsPerUnit int64     `json:"price_millicents_per_unit"`
	// ChargedUnits is how many units are billed; the rest are covered by
	// the rate card's monthly allowance.
	ChargedUnits int64 `json:"charged_units"`
	// TierUnits splits billable_units across a tiered card's steps.
	TierUnits        []int64 `json:"tier_units,omitempty"`
	AmountMillicents int64   `json:"amount_millicents"`
	// Trial marks a minute of the consumer's free trial (ADR-1314).
	Trial bool `json:"trial,omitempty"`
	// Unit is the bucket's price stream when it is not request (ADR-1317).
	Unit string `json:"unit,omitempty"`
}

// APIConsumerUsageQuoteResponse is a deterministic estimate from durable
// usage and versioned app pricing. It is not an invoice or payment capture.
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
	RouteBreakdown   []APIConsumerQuoteBreakdown           `json:"route_breakdown,omitempty"`
	MeterBreakdown   []APIConsumerQuoteBreakdown           `json:"meter_breakdown,omitempty"`
}

// APIConsumerUsageWaiverRequest selects the exact unpriced model units an
// administrator approved from one draft.
type APIConsumerUsageWaiverRequest struct {
	SourceStatementID string    `json:"source_statement_id"`
	Unit              string    `json:"unit"`
	Model             string    `json:"model"`
	Since             time.Time `json:"since"`
	Until             time.Time `json:"until"`
	Units             int64     `json:"units"`
	Reason            string    `json:"reason"`
}

type APIConsumerUsageWaiverResponse struct {
	APIConsumerUsageWaiverRequest
	ApprovedBy string    `json:"approved_by"`
	ApprovedAt time.Time `json:"approved_at"`
}

// CreateAPIConsumerUsageStatementRequest snapshots usage or approves a waiver
// for an explicit UTC-minute period.
type CreateAPIConsumerUsageStatementRequest struct {
	Waiver      *APIConsumerUsageWaiverRequest `json:"waiver,omitempty"`
	PeriodStart *time.Time                     `json:"period_start"`
	PeriodEnd   *time.Time                     `json:"period_end"`
}

// APIConsumerUsageStatementBucketResponse is one bucket in a durable usage
// statement. Empty pricing fields indicate explicitly unpriced usage.
type APIConsumerUsageStatementBucketResponse struct {
	WaivedUnits            int64     `json:"waived_units,omitempty"`
	Model                  string    `json:"model,omitempty"`
	WindowStart            time.Time `json:"window_start"`
	BillableUnits          int64     `json:"billable_units"`
	RateCardID             string    `json:"rate_card_id,omitempty"`
	Currency               string    `json:"currency,omitempty"`
	PriceMillicentsPerUnit int64     `json:"price_millicents_per_unit,omitempty"`
	// ChargedUnits is how many units are billed; the rest are covered by
	// the rate card's monthly allowance. An adjustment may charge units it
	// does not add when late usage exhausted the allowance sooner.
	ChargedUnits int64 `json:"charged_units"`
	// TierUnits splits billable_units across a tiered card's steps. In an
	// adjustment, entries and amount_millicents can be negative when late
	// usage moved billed units into a cheaper step; the revision total
	// never is.
	TierUnits        []int64 `json:"tier_units,omitempty"`
	AmountMillicents int64   `json:"amount_millicents"`
	// Trial marks a minute of the consumer's free trial (ADR-1314).
	Trial bool `json:"trial,omitempty"`
	// Unit is the bucket's price stream when it is not request (ADR-1317).
	Unit string `json:"unit,omitempty"`
}

// APIConsumerStatementFeeResponse is a statement's monthly base fee or
// minimum-spend top-up (ADR-1316). A minimum top-up in an adjustment can be
// negative when late usage covers part of it.
type APIConsumerStatementFeeResponse struct {
	Kind             string `json:"kind"`
	RateCardID       string `json:"rate_card_id"`
	AmountMillicents int64  `json:"amount_millicents"`
}

// APIConsumerStatementAgentTaskResponse is one completed paid handoff from
// the consumer's agents, at the skill's card price (USD).
type APIConsumerStatementAgentTaskResponse struct {
	HandoffID        string    `json:"handoff_id"`
	Skill            string    `json:"skill"`
	ChargedAt        time.Time `json:"charged_at"`
	AmountMillicents int64     `json:"amount_millicents"`
}

// APIConsumerUsageStatementResponse is an immutable, auditable usage
// snapshot that can be exported to a customer's payment system through the
// usage_statement.finalized webhook. Revision orders the snapshots of one
// period; revisions after a finalized one carry only later usage.
type APIConsumerUsageStatementResponse struct {
	Waiver           *APIConsumerUsageWaiverResponse           `json:"waiver,omitempty"`
	ID               string                                    `json:"id"`
	ConsumerID       string                                    `json:"consumer_id"`
	PeriodStart      time.Time                                 `json:"period_start"`
	PeriodEnd        time.Time                                 `json:"period_end"`
	Revision         int                                       `json:"revision"`
	Status           string                                    `json:"status"`
	Currency         string                                    `json:"currency,omitempty"`
	BillableUnits    int64                                     `json:"billable_units"`
	UnpricedUnits    int64                                     `json:"unpriced_units"`
	AmountMillicents int64                                     `json:"amount_millicents"`
	Priced           bool                                      `json:"priced"`
	Buckets          []APIConsumerUsageStatementBucketResponse `json:"buckets"`
	// Fees are the month's base fee and minimum top-up (ADR-1316);
	// amount_millicents includes them.
	Fees []APIConsumerStatementFeeResponse `json:"fees,omitempty"`
	// AgentTasks are paid handoffs to the app's agent card skills;
	// amount_millicents includes them.
	AgentTasks  []APIConsumerStatementAgentTaskResponse `json:"agent_tasks,omitempty"`
	AsOf        string                                  `json:"as_of"`
	CreatedAt   time.Time                               `json:"created_at"`
	FinalizedAt *time.Time                              `json:"finalized_at,omitempty"`
	// CreditAppliedMillicents is prepaid credit drawn when the statement was
	// finalized; AmountDueMillicents is what is left to bill (ADR-1306).
	CreditAppliedMillicents int64 `json:"credit_applied_millicents"`
	AmountDueMillicents     int64 `json:"amount_due_millicents"`
}

// APIConsumerUsageStatementListResponse wraps statements newest-period first.
type APIConsumerUsageStatementListResponse struct {
	Statements []APIConsumerUsageStatementResponse `json:"statements"`
}

// ClaimAPIConsumerUsageStatementRequest records the invoice reference in the
// customer's billing system. The statement amount and currency are always
// copied server-side from the finalized statement.
type ClaimAPIConsumerUsageStatementRequest struct {
	ExternalInvoiceID string `json:"external_invoice_id"`
}

// APIConsumerUsageStatementHandoffResponse is the immutable receipt returned
// when a customer billing system claims a finalized usage statement.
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

// ScalingPolicy is the per-app autoscaling configuration wire shape
// (issue #462 / ADR-058). Mirrors the on-disk jsonb column
// `apps.scaling_policy` and the in-memory `state.ScalingPolicy`.
// Empty values map to the engine default (the apid gate is what
// enforces the floor / ceiling, not the encoder).
//
// Field semantics:
//
//	MinInstances: per-app cold-wake floor. 0 = scale to zero (the
//	  pre-#462 default). Hobby+ unlocked at PR-A time (was Pro/Scale).
//	MaxInstances: per-app ceiling on live instances. Must be in
//	  [MinInstances, plan.MaxConcurrency]. Hobby+ unlocked at PR-A
//	  time. 0 = "use plan max_concurrency".
//	Target: the per-instance signal the engine watches for the
//	  scale-up trigger. Closed metric set: "rps" | "cpu" |
//	  "concurrent_requests" | "queue_depth". Empty Metric =
//	  "disabled" (the engine falls back to the legacy
//	  autoscale_target_rps / autoscale_target_cpu_pct columns).
//	  Superseded by Targets (ADR-194); still accepted and read as a
//	  one-element list.
//	Targets: the multi-signal form. Every entry is evaluated and the
//	  platform provisions for the maximum desired count. Mutually
//	  exclusive with Target.
//	ScaleOutCooldownS: minimum seconds between two scale-out
//	  events. Floor 1 (no `0` traps); ceiling 3600 (1 h).
//	ScaleInCooldownS: minimum seconds between two scale-in events.
//	  Floor 5 (longer than the scale-out floor to dampen
//	  oscillation); ceiling 86400 (1 day).
//
// The DTO uses value semantics (no inner pointer fields) so the
// wire allows `{...}` (zero-value policy) for the "scale to zero"
// semantics. The handler rejects the JSON `null` value via strict
// UnmarshalJSON.
type ScalingPolicy struct {
	MinInstances int            `json:"min_instances,omitempty"`
	MaxInstances int            `json:"max_instances,omitempty"`
	Target       *ScalingTarget `json:"target,omitempty"`
	// Targets is the ADR-194 multi-signal form. Each entry states how much
	// load one instance should carry on that metric; the scheduler
	// provisions for the maximum desired count across every entry and owns
	// the combination itself. Mutually exclusive with Target — the handler
	// rejects a body that sets both rather than guessing a precedence.
	Targets           []ScalingTarget `json:"targets,omitempty"`
	ScaleOutCooldownS int             `json:"scale_out_cooldown_s,omitempty"`
	ScaleInCooldownS  int             `json:"scale_in_cooldown_s,omitempty"`
	// ConcurrencyOverflow controls what happens when the app's
	// concurrency boundary is saturated. Empty and "queue" preserve the
	// legacy bounded-wait behavior; "drop" rejects immediately with 429.
	ConcurrencyOverflow string `json:"concurrency_overflow,omitempty"`
	// MaxQueueWaitMS overrides the plan-derived admission wait. Zero uses
	// the plan default. The handler caps this at MaxConcurrencyQueueWaitMS.
	MaxQueueWaitMS int `json:"max_queue_wait_ms,omitempty"`
	// MaxQueueDepth overrides the plan-derived warm saturation waiter cap.
	// Zero uses the plan default. This is intentionally independent from the
	// cold-wake queue because those queues have different latency envelopes.
	MaxQueueDepth int `json:"max_queue_depth,omitempty"`
	// WakeMaxQueueDepth overrides the per-app cold-wake waiter cap. Zero uses
	// the plan default; the API bounds positive values to 8x that default.
	WakeMaxQueueDepth int `json:"wake_max_queue_depth,omitempty"`
	// WakeMaxQueueWaitSeconds overrides the per-app cold-wake wait budget. Zero
	// uses the plan default; positive values are capped at 60 seconds.
	WakeMaxQueueWaitSeconds int `json:"wake_max_queue_wait_seconds,omitempty"`
	// PerInstanceConcurrency is how many requests one instance of the app
	// serves at once (ADR-20261022203523). The gateway admits at most this
	// many to an instance and scales out on the next one. Zero uses the
	// plan's concurrency_per_vm; the handler bounds positive values to it.
	PerInstanceConcurrency int `json:"per_instance_concurrency,omitempty"`
	// SpareInstances is how many ready instances the app keeps above what its
	// current requests need (ADR-20261225153000). It applies only while the
	// app is serving, so it never stops an app from parking. Zero is off.
	SpareInstances int `json:"spare_instances,omitempty"`
	// Timezone is the IANA zone every schedule's cron is evaluated in
	// (ADR-195). Empty means UTC.
	Timezone string `json:"timezone,omitempty"`
	// Schedules raise the warm floor for recurring windows (ADR-195).
	// Each entry is a cron fire plus a duration; while the window is open
	// the app's min_instances is at least the entry's value. Schedules
	// only ever raise the floor — they cannot lower one or cap
	// max_instances.
	Schedules []ScalingSchedule `json:"schedules,omitempty"`
	// unknownFields is the set of unknown JSON keys encountered
	// during a strict Unmarshal. Stored as a one-shot value so
	// the validator can surface a single error without
	// re-implementing the duck-typed reject. Cleared on the next
	// successful unmarshal.
	unknownFields []string `json:"-"`
}

// ScalingTarget is the (metric, value) pair the engine watches for
// the scale-up trigger. The metric surface is closed. The unset
// state (nil pointer) is the legacy "engine falls back to
// autoscale_target_rps / autoscale_target_cpu_pct" path.
type ScalingTarget struct {
	Metric string  `json:"metric,omitempty"`
	Value  float64 `json:"value,omitempty"`
	// Name identifies WHICH custom metric this target watches (ADR-202).
	// Required when Metric is "custom" and rejected otherwise — a name on
	// a platform-measured metric would be silently ignored, which is the
	// kind of accepted-but-inert field this codebase keeps having to
	// remove.
	Name string `json:"name,omitempty"`
	// Labels selects one labelled series of the custom metric
	// (ADR-20261108160000 slice C2). Empty: the metric's aggregate (the
	// maximum of its fresh series). Only valid with Metric "custom".
	Labels map[string]string `json:"labels,omitempty"`
}

// ScalingSchedule is one recurring window that raises the warm floor
// (ADR-195). Cron is a five-field expression evaluated in the policy's
// Timezone; each fire opens a window of DurationS seconds during which the
// app's floor is at least MinInstances.
type ScalingSchedule struct {
	Cron         string `json:"cron,omitempty"`
	DurationS    int    `json:"duration_s,omitempty"`
	MinInstances int    `json:"min_instances,omitempty"`
}

// EffectiveTargets projects the policy onto the ADR-194 multi-signal form:
// Targets when set, otherwise the singular Target as one element. Mirrors
// state.ScalingPolicy.EffectiveTargets so the wire and the store agree on
// what "the app's declared signals" means.
func (s *ScalingPolicy) EffectiveTargets() []ScalingTarget {
	if s == nil {
		return nil
	}
	if len(s.Targets) > 0 {
		return s.Targets
	}
	if s.Target != nil && s.Target.Metric != "" {
		return []ScalingTarget{*s.Target}
	}
	return nil
}

// UnmarshalJSON implements a strict decoder for ScalingPolicy:
// unknown fields are rejected with a synthetic CodeValidation
// problem so the wire surface stays self-documenting. Mirrors the
// EgressAllowlist DTO shape (handler-side strict surface).
//
// Single decode: a json.Decoder with DisallowUnknownFields gives us
// "unknown field" rejection for free, and the alias-copy preserves
// the unexported unknownFields list because the alias type does NOT
// inherit it. We capture unknown fields BEFORE the decode (via the
// decoder's field-name hook) so the validator can attach them to
// the *Problem. The alias technique drops unknownFields on the
// post-decode assignment; we restore it on the local-then-receiver
// copy in one line.
func (s *ScalingPolicy) UnmarshalJSON(data []byte) error {
	// Walk the raw object ONCE to learn which keys appear; this
	// runs alongside the typed decode below (json/Decoder tokenises
	// the input twice but we only marshal the bytes once — the
	// alternative json.Unmarshal+json.Unmarshal paid twice the cost
	// we now avoid by deferring the typed decode to the alias).
	allowed := map[string]struct{}{
		"min_instances":               {},
		"max_instances":               {},
		"target":                      {},
		"targets":                     {},
		"scale_out_cooldown_s":        {},
		"scale_in_cooldown_s":         {},
		"concurrency_overflow":        {},
		"max_queue_wait_ms":           {},
		"max_queue_depth":             {},
		"wake_max_queue_depth":        {},
		"wake_max_queue_wait_seconds": {},
		"per_instance_concurrency":    {},
		"spare_instances":             {},
		"timezone":                    {},
		"schedules":                   {},
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("scaling_policy: %w", err)
	}
	unknown := make([]string, 0)
	for k := range raw {
		if _, ok := allowed[k]; !ok {
			unknown = append(unknown, k)
		}
	}
	sort.Strings(unknown)
	// Decode the typed shape with DisallowUnknownFields so a stray
	// key produces a hard error rather than a silent drop. We
	// recover the unknown-fields list locally and re-attach it
	// after the alias copy below (the alias type lacks the
	// unexported field, so the assignment would zero it; we
	// re-attach via `*s = ScalingPolicy(a); s.unknownFields = ...`
	// in one statement to make the data flow obvious).
	type alias ScalingPolicy
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return fmt.Errorf("scaling_policy: %w", err)
	}
	*s = ScalingPolicy(a)
	s.unknownFields = unknown
	return nil
}

// HasUnknownFields reports whether the most recent UnmarshalJSON
// encountered any unknown fields. Cleared by a successful
// Validator pass that consumes the list.
func (s *ScalingPolicy) HasUnknownFields() bool {
	return len(s.unknownFields) > 0
}

// UnknownFields returns the sorted list of unknown-field names seen
// during the most recent UnmarshalJSON. Empty after a clean
// decode.
func (s *ScalingPolicy) UnknownFields() []string {
	return s.unknownFields
}

// ClearUnknownFields drops the stored unknown-fields list. Called
// by the validator after the *Problem is built, so a successful
// Validate → PATCH flow doesn't leak the previous decode's list
// into a subsequent re-validation.
func (s *ScalingPolicy) ClearUnknownFields() {
	s.unknownFields = nil
}

// AppEffectiveLimits is the resource and edge envelope that actually applies
// to an app. It gives customers one place to see plan-derived limits whose
// names otherwise invite incorrect assumptions (for example, guest-visible
// vCPUs are distinct from the sustained cgroup CPU allowance).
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
	// IdleTimeoutS is the idle timeout the reaper applies: the app's own
	// setting, or its type's default, clamped to the plan bounds (spec §4.3).
	IdleTimeoutS int `json:"idle_timeout_s,omitempty"`
	// Pause is when the platform may pause the VM (ADR-1151): the declared
	// value, or the default for the app's type. Apps attached to a private
	// network are never paused whatever they declare.
	Pause string `json:"pause,omitempty"`
	// IssueCapture is "auto" when unhandled framework errors become Gregale
	// Issues without code (ADR-20261223211542).
	IssueCapture string `json:"issue_capture,omitempty"`
}

// AppConfiguredResources is the resource shape selected for an app. It is
// separate from EffectiveLimits because guest topology and plan ceilings can
// differ from the app's sustained CPU and memory settings.
type AppConfiguredResources struct {
	MemoryMB      int `json:"memory_mb"`
	CPUMillicores int `json:"cpu_millicores"`
}

// AppStatusUndeployed is a read-model state for an app that has never had a
// deployment. The persisted app lifecycle remains active so scheduler state
// transitions keep their existing closed vocabulary.
const AppStatusUndeployed = "undeployed"

// AppDeploymentAvailability describes whether the app currently has a live
// deployment. It is projected on app list and detail reads separately from
// Status: an app can be lifecycle-active while having no runnable deployment.
type AppDeploymentAvailability string

const (
	AppDeploymentAvailabilityLive    AppDeploymentAvailability = "live"
	AppDeploymentAvailabilityMissing AppDeploymentAvailability = "no_live_deployment"
)

// AppResourcePlanHeader identifies the plan that governs an authorized app.
const AppResourcePlanHeader = "X-Gregale-Resource-Plan"

// AppResponse is an app as returned by the API.
type AppResponse struct {
	// ResourcePlan comes from the app detail response header on reads.
	ResourcePlan              Plan   `json:"-"`
	ServiceBindingFingerprint string `json:"service_binding_fingerprint,omitempty"`
	ID                        string `json:"id"`
	Slug                      string `json:"slug"`
	// ManagedKind is "auth" for the app a quota owner runs for Gregale Auth
	// outside its plan's deployed apps (ADR-20261206194000).
	ManagedKind string `json:"managed_kind,omitempty"`
	Type        string `json:"type"`
	// ProjectID is the parent project (ADR-050) as the canonical UUID text
	// Postgres renders for apps.project_id. Omitted for standalone apps.
	// Read-only: no app create/update request accepts it.
	ProjectID string `json:"project_id,omitempty"`
	// Visibility is public unless the app is explicitly configured for
	// authenticated service-to-service ingress only.
	Visibility string `json:"visibility"`
	// WorkloadClass is the runtime-observed application shape. Repository
	// scanning seeds the value and the first characterization boot may replace
	// it with http, graphql, grpc, job, or worker. It is distinct from Type,
	// which selects the app-vs-function execution contract.
	WorkloadClass   string          `json:"workload_class,omitempty"`
	Runtime         string          `json:"runtime,omitempty"`
	RAMMB           int             `json:"ram_mb"`
	VCPU            int             `json:"vcpu"`
	CPUMillicores   int             `json:"cpu_millicores"`
	ResourceProfile ResourceProfile `json:"resource_profile,omitempty"`
	MaxConcurrency  int             `json:"max_concurrency"`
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
	ConcurrencyPerVMBound int `json:"concurrency_per_vm"`
	// EffectiveLimits makes the complete resource and request envelope
	// visible without requiring the customer to infer it from their plan.
	EffectiveLimits     AppEffectiveLimits     `json:"effective_limits"`
	ConfiguredResources AppConfiguredResources `json:"configured_resources"`
	IdleTimeoutS        int                    `json:"idle_timeout_s,omitempty"`
	RequestTimeoutS     int                    `json:"request_timeout_s,omitempty"`
	// FunctionConcurrency is the requests one function worker serves at
	// once (ADR-1342); omitted means one.
	FunctionConcurrency int `json:"function_concurrency,omitempty"`
	// FunctionImage is what the function adds to its runtime's base image
	// (ADR-20261225170000).
	FunctionImage *FunctionImage `json:"function_image,omitempty"`
	// FunctionCallables are the names the function's typed client may call
	// and their app slugs (ADR-20261111150000).
	FunctionCallables map[string]string `json:"function_callables,omitempty"`
	// FunctionInputSchema is the JSON Schema typed-client calls to the
	// function are checked against (ADR-20261111150000).
	FunctionInputSchema json.RawMessage `json:"function_input_schema,omitempty"`
	// MinInstances is the per-app cold-wake floor (ux_spec §6.5).
	// 0 => scale to zero; >0 => keep N warm. Pro/Scale only.
	MinInstances int    `json:"min_instances"`
	Status       string `json:"status"`
	// DeploymentAvailability is set on app list/detail reads. It remains
	// separate from Status because the persisted app lifecycle may be active
	// even when no deployment can serve requests or be woken.
	DeploymentAvailability AppDeploymentAvailability `json:"deployment_availability,omitempty"`
	// BuildCacheHitRatePct is the trailing 30-day share of cache-eligible
	// deployments served from the builder cache. It is zero when no build has
	// reached a cache decision in the window.
	BuildCacheHitRatePct float64 `json:"build_cache_hit_rate_pct"`
	// DeletedAt and DeleteGraceUntil are populated for a soft-deleted
	// app so clients can show the restore deadline. They are omitted
	// for live apps.
	DeletedAt        *time.Time `json:"deleted_at,omitempty"`
	DeleteGraceUntil *time.Time `json:"delete_grace_until,omitempty"`
	// URL is the platform hostname and remains stable even when an app has a
	// verified custom domain selected as its canonical host.
	URL string `json:"url"`
	// CanonicalURL is the URL customers should share. It uses the selected
	// verified custom domain when one exists and falls back to URL otherwise.
	CanonicalURL string `json:"canonical_url"`
	// DefaultDomain is the selected verified custom domain, when configured.
	DefaultDomain string `json:"default_domain,omitempty"`
	// Preview metadata is present only for preview/developer apps. Keeping
	// this on the existing app response lets CLI and API consumers discover
	// previews without parsing slugs or making a dashboard-only request.
	PreviewOfSlug    string     `json:"preview_of_slug,omitempty"`
	PreviewPRNumber  int        `json:"preview_pr_number,omitempty"`
	PreviewPRState   string     `json:"preview_pr_state,omitempty"`
	PreviewExpiresAt *time.Time `json:"preview_expires_at,omitempty"`
	// Manifest is the runner-scaffold payload (env, healthz path,
	// entrypoint). Surfaced so the dashboard's app detail page can
	// show the function handler + env without a separate round-trip.
	// The DTO reuses the existing api.AppManifest (defined in
	// appmanifest.go) so the wire shape stays a single source of truth.
	Manifest AppManifest `json:"manifest"`
	// ServiceBindings are declared same-account app
	// dependencies currently injected into this workload. They are a read-only
	// discovery projection; authorization applies them when
	// ServiceBindingPolicy is "declared", and to targets outside the caller's
	// project when it is "project".
	ServiceBindings    []AppServiceBinding                 `json:"service_bindings,omitempty"`
	ServiceReliability map[string]ServiceReliabilityPolicy `json:"service_reliability,omitempty"`
	// ServiceBindingPolicy is the caller-side authorization policy applied to
	// internal service requests. "account" preserves legacy same-account
	// reachability; "declared" permits only ServiceBindings targets; "project"
	// also permits every service in the caller's project.
	ServiceBindingPolicy ServiceBindingPolicy `json:"service_binding_policy,omitempty"`
	// ServiceBindingTransport selects the scheme used by the canonical
	// GREGALE_SERVICE_<NAME>_URL environment variable. The HTTPS alias remains
	// available in either mode; legacy apps default to HTTP.
	ServiceBindingTransport ServiceBindingTransport `json:"service_binding_transport,omitempty"`
	// PreviewServiceCallsPolicy is this app's policy for calls originating
	// from preview apps. "allow" is the legacy default; "deny" rejects them
	// when this app is the production target.
	PreviewServiceCallsPolicy PreviewServiceCallsPolicy `json:"preview_service_calls_policy,omitempty"`
	// AllowedServiceCallers is the target-side internal-service policy. Nil
	// permits same-account callers; an empty non-nil list denies all.
	AllowedServiceCallers *[]string `json:"allowed_service_callers,omitempty"`
	// SandboxCallerEnvironments are the environments whose deployments accept
	// calls from sandbox sessions that name this app (ADR-20261223130000 §1).
	// Absent accepts none.
	SandboxCallerEnvironments []string `json:"sandbox_caller_environments,omitempty"`
	// TenantSandboxCallerEnvironments is SandboxCallerEnvironments for the
	// sessions of platform tenants (ADR-20261225075804 §2).
	TenantSandboxCallerEnvironments []string `json:"tenant_sandbox_caller_environments,omitempty"`
	// AgentCallerEnvironments is SandboxCallerEnvironments for the account's
	// hosted agent runs (ADR-20261230130000 §1).
	AgentCallerEnvironments []string `json:"agent_caller_environments,omitempty"`
	// SandboxTargetEnvironments are the environments whose code may connect
	// to sandbox sessions that let this app in (ADR-20261225075804 §1).
	// Absent allows none.
	SandboxTargetEnvironments []string `json:"sandbox_target_environments,omitempty"`
	// AllowedServiceCallScopes is the optional method/path policy for internal
	// callers. When present, only callers with a matching scope are permitted.
	AllowedServiceCallScopes *ServiceCallerScopes `json:"allowed_service_call_scopes,omitempty"`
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
	// EgressPorts (ADR-361) are the extra TCP ports the app's guests may
	// reach on top of 80/443. Always an array, never null.
	EgressPorts []int `json:"egress_ports"`
	// AutoscaleTargetRPS / AutoscaleTargetCPUPct are the per-app
	// reactive scale-up targets (issue #169 / #172 / pkg/sched/scaleup).
	// Each is 0 when unset ("disabled") and > 0 when configured.
	// Surfaces on GET /v1/apps/{slug} so dashboards can show the
	// current target. Plan-gated upstream.
	AutoscaleTargetRPS    int `json:"autoscale_target_rps"`
	AutoscaleTargetCPUPct int `json:"autoscale_target_cpu_pct"`
	// StreamingEnabled (issue #471) reflects the per-app flag stored
	// on the apps row. False on Free (the plan default and the only
	// legal state on Free — apid rejects PATCH true with 403
	// plan_streaming_not_allowed). True on Hobby/Pro/Scale by default
	// unless the customer explicitly opted out via PATCH. Surfaced so
	// dashboards can show "streaming on / off" alongside the
	// egress-allowlist flag.
	StreamingEnabled bool `json:"streaming_enabled"`
	// WebSocketEnabled (issue #676 / ADR-080) reflects the per-app
	// raw-bytes Upgrade bridge flag stored on the apps row. False
	// on Free (the plan default and the only legal state — apid
	// rejects PATCH true with 403 plan_websocket_not_allowed).
	// True on Hobby/Pro/Scale by default unless the customer
	// explicitly opted out via PATCH. Surfaced so dashboards can
	// show "websocket on / off" alongside the streaming pill.
	WebSocketEnabled bool `json:"websocket_enabled"`
	// SessionAffinity reports whether best-effort cookie-based instance
	// routing is enabled for this app.
	SessionAffinity              bool   `json:"session_affinity"`
	VersionAffinityCookie        string `json:"version_affinity_cookie,omitempty"`
	VersionAffinityManagedCookie bool   `json:"version_affinity_managed_cookie"`
	RevisionPinTTLSeconds        int    `json:"revision_pin_ttl_seconds"`
	OldTabProtection             bool   `json:"old_tab_protection"`
	MigrationCheck               string `json:"migration_check"`
	APIChangeCheck               string `json:"api_change_check"`
	// ReleasePolicy is the effective default rollout for production
	// releases (ADR-1446): "safe" or "immediate".
	ReleasePolicy string `json:"release_policy"`
	// ReleaseProbePaths are the paths the default rollout probe checks; empty
	// means "/" (ADR-1449).
	ReleaseProbePaths []string `json:"release_probe_paths,omitempty"`
	// AppProtocol (ADR-124) is the wire-protocol selector stored on
	// the apps row. Always "http1" on a Free-or-above app that
	// didn't set the field — the universal default. Set to "http2"
	// or "grpc" by the customer via PATCH /v1/apps/{slug} or
	// manifest. Surfaced so dashboards can show a protocol pill
	// alongside the streaming/WS pills; the column is NOT NULL
	// DEFAULT 'http1' in schema.sql so the empty-string fallback
	// is impossible.
	AppProtocol string `json:"app_protocol"`
	// RouteMetricsEnabled (ADR-093) reflects the per-app
	// route_metrics_enabled flag stored on the apps row. False
	// on Free (the plan default and the only legal state — apid
	// rejects PATCH true with 403 plan_route_metrics_not_allowed).
	// True on Hobby/Pro/Scale by default unless the customer
	// explicitly opted out via PATCH. Surfaced so dashboards can
	// show "route metrics on / off" alongside the streaming/WS
	// pills.
	RouteMetricsEnabled bool `json:"route_metrics_enabled"`
	// OnlyAllowDeclaredRoutes reflects the opt-in gateway route contract.
	OnlyAllowDeclaredRoutes bool            `json:"only_allow_declared_routes"`
	DeclaredRoutes          []DeclaredRoute `json:"declared_routes,omitempty"`
	// MaintenanceMode (ADR-091 amendment) is the coarse-grained
	// maintenance toggle for the whole app. When true the
	// gatewayd applier (applyAppsMaintenanceMode, §4.1.2.0)
	// short-circuits every request with 503 + Retry-After
	// BEFORE auth, BEFORE wake, BEFORE any kind=maintenance rule
	// (coarse gate beats fine-grained). Surfaced in the GET app
	// response so dashboards can show "maintenance on / off".
	MaintenanceMode bool `json:"maintenance_mode"`
	// EvictionPriority (issue #475) is the per-app eviction tier
	// classification. 'best_effort' (default for every pre-#475
	// row, applied by the column DEFAULT at migration time) keeps
	// the historical LRU-by-last_request_at reaper behaviour;
	// 'reserved' (Hobby+ only, per-account cap enforced) protects
	// the app from cross-account RAM-pressure eviction. Surfaces
	// in `gregale app <slug>` text output and the JSON view so
	// customers can verify their PATCH round-tripped.
	EvictionPriority string `json:"eviction_priority"`
	// ScalingPolicy is the per-app autoscaling configuration (issue
	// #462 / ADR-058). The struct is the wire DTO for the on-disk
	// jsonb column `apps.scaling_policy`; the in-memory state type
	// (`state.ScalingPolicy`) is the canonical source. Materialised
	// as `null` for legacy rows (applies the empty-policy
	// projection = "use min_instances / max_concurrency from the
	// existing columns"). Dashboards branch on `null` to render the
	// "default scale-to-zero" pill. The full nested shape mirrors
	// the issue-body example:
	//
	//   {"min_instances": 0,
	//    "max_instances": 5,
	//    "target": {"metric": "concurrent_requests", "value": 1.0},
	//    "scale_out_cooldown_s": 5,
	//    "scale_in_cooldown_s": 60}
	//
	// Plan-gated upstream: Hobby+ unlocks MinInstancesAllowed at
	// PR-A time (was Pro/Scale); MaxInstancesAllowed tier-up is
	// a Hobby+ gate at the same time. Worker-class apps reject
	// `target.metric = concurrent_requests` with 422
	// `scaling_target_incompatible_with_workload_class` (PR-D
	// carve-out).
	ScalingPolicy *ScalingPolicy `json:"scaling_policy,omitempty"`
	// RetryPolicy is the app-level invocation retry default. It is omitted
	// when unset; binding and per-invocation overrides supersede it.
	RetryPolicy *RetryPolicyDTO `json:"retry_policy,omitempty"`
	// LastScaleOutAt / LastScaleInAt are the wall-clock timestamps
	// schedd stamps on the wake-gate admit / reaper park branches
	// (issue #462 / ADR-058). Used by the cooldown helper to
	// short-circuit requests inside the cooldown window. Surfaced
	// on GET so dashboards can render "warm-up in progress" +
	// "recently scaled" copy. RFC 3339 string form; nil on a
	// never-scaled app.
	LastScaleOutAt *time.Time `json:"last_scale_out_at,omitempty"`
	LastScaleInAt  *time.Time `json:"last_scale_in_at,omitempty"`
	// RequireSigned (issue #472 / ADR-054) reflects the per-app
	// signature-enforcement flag. False by default; toggled true via
	// PATCH /v1/apps/{slug}. When true, OCI image deploys are
	// rejected at imaged's verify hook (403 deploy_signature_invalid)
	// unless the image carries a cosign signature from one of the
	// per-app trusted publishers (GET /v1/apps/{slug}/trusted_signers).
	// Source-tarball deploys are unaffected.
	RequireSigned bool `json:"require_signed"`
	// WarmSnapshotEnabled (issue #470 / ADR-055) reflects the
	// per-app two-tier-snapshot flag. False on Free/Hobby (the
	// plan default and the only legal state — apid rejects
	// PATCH-true with 403 plan_warm_snapshot_not_allowed). True
	// on Pro/Scale unless the customer explicitly opted out via
	// PATCH. Surfaced so dashboards can show "warm snapshot on /
	// off" alongside the streaming + require_signed pills.
	WarmSnapshotEnabled bool `json:"warm_snapshot_enabled"`
	// RequireAuthn (issue #560) reflects the per-deployment
	// authentication flag. False by default on every plan (the
	// column default + the per-plan default — the gate only
	// fires when a Free/Hobby customer tries to PATCH true,
	// which is denied). When true on a Pro/Scale app,
	// gatewayd-internal demands a valid bearer token on every
	// request (the token must belong to the app's owning
	// account — cross-account tokens receive 403). Surfaced so
	// dashboards can show the "auth required" pill alongside
	// streaming / warm-snapshot / require_signed.
	RequireAuthn bool `json:"require_authn"`
	// DeclaredAccess is the access the app's source declares ("public" or
	// "key"), applied on every deploy; omitted when it declares none.
	DeclaredAccess string `json:"declared_access,omitempty"`
	// ConsumerAuthMode (ADR-120) is the app-level end-customer credential
	// policy. It is "optional" by default and becomes "required" when the
	// app owner wants every request attributed to a consumer identity.
	ConsumerAuthMode       string `json:"consumer_auth_mode"`
	PlatformTenantRequired bool   `json:"platform_tenant_required"`
	// PublicAuth (issue #477 / ADR-079) reflects the
	// per-app public-URL auth mode. Three shapes:
	//   {mode:"open"}    — pre-#477 default; every existing
	//                      app stays public-by-default.
	//   {mode:"bearer"}  — gatewayd-internal demands an
	//                      Authorization: Bearer header
	//                      (re-uses the require_authn chain).
	//                      Available Hobby+ only.
	//   {mode:"basic"}   — gatewayd-internal demands an
	//                      Authorization: Basic header and
	//                      verifies against the sealed
	//                      APP_BASIC_AUTH blob. Available
	//                      Pro+ only. HasBasicCreds is true
	//                      on the response so dashboards
	//                      know whether creds are currently
	//                      configured (the plaintext is
	//                      NEVER echoed — it lives in
	//                      app_secrets, ADR-045).
	PublicAuth PublicAuthStatus `json:"public_auth"`
	// AuthDefaultFlippedAt (issue #695 / ADR-080) is the
	// grand-father marker for the apps-auth-default flip. Set
	// on apps that pre-date the global flip (migration 00155
	// stamped every pre-flip row at migration time); null on
	// apps created after the flip — no grand-father needed for
	// fresh inserts because the per-plan default was already
	// applied at create time via
	// Plan.RequireAuthnDefault() + Plan.PublicAuthModeDefault().
	// Read-only — the PATCH side has no field to mutate this,
	// and a future contributor adding one must refuse it with
	// 422 unprocessable_entity per ADR-080 §9. Dashboards
	// render the "AUTH: <mode>" annotation with the "since
	// YYYY-MM-DD" suffix only when this is non-null.
	AuthDefaultFlippedAt *time.Time `json:"auth_default_flipped_at,omitempty"`
	// WarmSnapshotMinRequests / WarmSnapshotMinMs surface the
	// per-app capture thresholds. Range [1, 100] and [100, 60000]
	// respectively; out-of-range PATCH values are rejected at
	// the apid handler before they reach the store.
	WarmSnapshotMinRequests int `json:"warm_snapshot_min_requests"`
	WarmSnapshotMinMs       int `json:"warm_snapshot_min_ms"`
	// WarmPoolSize is the persisted desired paused warm-pool size.
	WarmPoolSize int `json:"warm_pool_size"`
	// ParkedDeployment (issue #554 / ADR-079 follow-up) is the
	// most-recently parked deployment for this app, or nil if the
	// app has never been parked. Powers the "why is my app
	// evicted_cold?" UX surface — operators see the closed-set
	// reason (liveness_exhausted | lifecycle_park | admin_park |
	// security_scan_regressed) +
	// the timestamp without grepping the audit log. Nested (not
	// flat) so AppResponse conflates app-state with
	// deployment-state only at the explicit ref — mirrors the
	// per-deployment override pattern at DeploymentResponse.
	ParkedDeployment *ParkedDeploymentRef `json:"parked_deployment,omitempty"`
	// OverflowNode (Tier A10 / ADR-088) echoes the resolved UUID
	// of the customer's per-app preferred spill target. NULL
	// when no preference is set (the default A9 fallback).
	// Dashboards branch on `null` to render the "no spill
	// target" pill. The wire DTO is UUID-shaped (not name) so
	// the value is unambiguous across operator-deployed fleets
	// with non-unique names — apid always resolves the wire
	// `name` to a `compute_nodes.id` server-side before
	// persisting or returning.
	OverflowNode *string `json:"overflow_node,omitempty"`
	// CORSDefaultEnabled (CORS improvements D1) reflects the
	// per-app soft default-CORS opt-in. NULL on legacy rows
	// so dashboards render an "off" pill; non-null true
	// means the gateway is stamping the default header set
	// on miss; non-null false means the customer explicitly
	// opted out (the column was flipped from the schema
	// default).
	CORSDefaultEnabled *bool `json:"cors_default_enabled"`
	// CORSDefaultOrigins (CORS improvements D1) reflects the
	// resolved default allowlist. nil/len==0 means the
	// column is NULL (no origins configured); the gateway
	// short-circuits to a deny-all stamp on the default
	// path. The wire shape is JSON [] (never null) when
	// the column carries a value, so dashboards can render
	// the list directly.
	CORSDefaultOrigins []string `json:"cors_default_origins"`
	// Labels are the app's key/value labels (ADR-20261031100025), on the
	// app list and app read while the resource-labels capability is on for
	// the caller. Labels are not secret.
	Labels map[string]string `json:"labels,omitempty"`
}

// LabelChange is the body of a label write (ADR-20261031100025): keys to set
// and keys to remove, applied together. pkg/labels.Change has the same shape
// and validates it.
type LabelChange struct {
	Set    map[string]string `json:"set,omitempty"`
	Remove []string          `json:"remove,omitempty"`
}

// LabelsResponse is every label a resource carries after a label write.
type LabelsResponse struct {
	Labels map[string]string `json:"labels"`
}

// AppRestartResponse is returned when a customer restart request is accepted.
// The wake_id is the correlation id schedd carries onto the replacement
// instance and wake timeline.
type AppRestartResponse struct {
	WakeID string `json:"wake_id"`
}

// AppRestartNotRunningResponse is the 200 answer to a restart scoped to one
// environment that found no instance of it running: nothing restarted, and
// the environment's next wake boots with the current configuration.
type AppRestartNotRunningResponse struct {
	NotRunning bool `json:"not_running"`
}

// RuntimeConfigRestartStatusResponse reports the durable outbox outcome for
// an accepted fresh app restart. FailureReason is a stable actionable code,
// not the scheduler's internal error string.
type RuntimeConfigRestartStatusResponse struct {
	WakeID        string     `json:"wake_id"`
	Status        string     `json:"status"`
	Attempts      int        `json:"attempts"`
	FailureReason string     `json:"failure_reason,omitempty"`
	RequestedAt   time.Time  `json:"requested_at"`
	CompletedAt   *time.Time `json:"completed_at,omitempty"`
}

// AppWakeResponse is returned when an explicit pre-warm request has been
// durably queued for the scheduler (202), or when the app already has a
// routable running instance (200, AlreadyRunning). schedd treats a wake for
// a running app as satisfied and stamps no new instance, so the 200 form
// carries the running instance's own wake id: a client polling for an
// instance with that wake id finds it running immediately.
type AppWakeResponse struct {
	WakeID         string `json:"wake_id"`
	AlreadyRunning bool   `json:"already_running,omitempty"`
	InstanceID     string `json:"instance_id,omitempty"`
}

// ParkedDeploymentRef is the reference shape returned in
// AppResponse.ParkedDeployment (issue #554 / ADR-079 follow-up).
// Lives in pkg/api/dto.go per pkg-api-cannot-import-pkg-state so
// the wire DTO does not pull in the state package. omitempty on
// the pointer field handles the "app has never been parked"
// branch (no field on the wire).
type ParkedDeploymentRef struct {
	ID           string     `json:"id"`
	ParkedReason string     `json:"parked_reason"`
	ParkedAt     *time.Time `json:"parked_at"`
}

// PublicAuthBlock (issue #477 / ADR-079 + ADR-118 + ADR-119)
// is the per-app public-URL auth configuration on a PATCH body.
// Mode is the canonical 'open'|'bearer'|'basic'|'ip_allowlist'|
// 'internal_only' string (must match apps_public_auth_mode_chk).
// BasicUser + BasicPass are only meaningful when
// Mode='basic'; the apid PATCH handler seals them under
// the APP_BASIC_AUTH secretbox namespace and stores the
// ciphertext in apps.public_auth_basic. For Mode='open',
// 'bearer', 'ip_allowlist', or 'internal_only' the apid
// handler ignores them (and clears any existing sealed blob
// so a stale secretbox row never reaches a fresh request).
// For Mode='ip_allowlist' the IPAllowlist slice must be
// non-empty (ADR-118; the 500-on-misconfig gate in
// pkg/gateway/handler.go fires otherwise). For
// Mode='internal_only' (ADR-119) the JWT lives on the
// request, not the app row — no app-side configuration is
// required beyond the mode flip; the per-service public-key
// allowlist is operator-side (FAAS_INTERNAL_SVC_PUBKEYS on
// gatewayd-internal). The wire-shape reflects what the
// customer PATCHes; the on-disk shape is the
// public_auth_mode + public_auth_basic +
// public_auth_ip_allowlist columns plus the secretbox
// seal at PATCH time.
type PublicAuthBlock struct {
	// Mode is the canonical 'open'|'bearer'|'basic'|
	// 'ip_allowlist'|'internal_only' string. apid rejects
	// unknown values with 422 invalid_public_auth_mode.
	Mode string `json:"mode"`
	// BasicUser is the basic-auth username (plaintext at
	// PATCH time; sealed before persist). Required when
	// Mode='basic'; ignored otherwise. Range
	// [1, 128] bytes after TrimSpace.
	BasicUser string `json:"basic_user,omitempty"`
	// BasicPass is the basic-auth password (plaintext at
	// PATCH time; sealed before persist). Required when
	// Mode='basic'; ignored otherwise. Range
	// [1, 256] bytes.
	BasicPass string `json:"basic_pass,omitempty"`
	// IPAllowlist (ADR-118) is the per-app ingress CIDR
	// allowlist. Required when Mode='ip_allowlist';
	// ignored otherwise. Plan-gated to Pro+ (apid
	// returns 403 plan_public_auth_ip_allowlist_not_allowed
	// for Free/Hobby). Per-plan cap
	// (pkg/api/limits.go::PublicAuthIPAllowlistMaxEntries)
	// is enforced upstream of this Validate. The apid
	// parse step rejects entries that don't net.ParseCIDR
	// or that have masklen=0 (the same non-/0 contract
	// the DB trigger at migrations/00308 enforces).
	IPAllowlist []string `json:"ip_allowlist,omitempty"`
}

// Validate enforces the canonical PublicAuthBlock shape:
// Mode is a closed enum; BasicUser + BasicPass are
// required iff Mode='basic'; IPAllowlist must be
// non-empty iff Mode='ip_allowlist'. Returns a 422-mapped
// *Problem on any malformed shape. nil in → nil out
// (the caller treats nil as "don't touch the column").
//
// ADR-119 added 'internal_only'. internal_only requires no
// app-side payload — the JWT lives on the request. Validate
// simply accepts the mode without checking further fields
// (the gate at pkg/gateway/handler.go::applyIngressInternalSvc
// handles the auth; the synth handler gate at
// pkg/gateway/synth.go::handleSynthesize handles the cron path).
func (b *PublicAuthBlock) Validate() *Problem {
	if b == nil {
		return nil
	}
	switch b.Mode {
	case AppPublicAuthModeOpen, AppPublicAuthModeBearer, AppPublicAuthModeBasic,
		AppPublicAuthModeIPAllowlist, AppPublicAuthModeInternalOnly:
	default:
		return NewProblem(422, CodeValidation, "Invalid public_auth.mode",
			fmt.Sprintf("public_auth.mode must be 'open', 'bearer', 'basic', 'ip_allowlist', or 'internal_only'; got %q", b.Mode))
	}
	if b.Mode != AppPublicAuthModeBasic {
		// IPAllowlist is required iff Mode='ip_allowlist'.
		// The plan-gate + size cap + per-entry parse are
		// enforced upstream of Validate (the apid handler
		// runs them in that order: closed-enum → plan → size
		// → parse), so this layer only checks the structural
		// "non-empty when mode requires it" invariant.
		if b.Mode == AppPublicAuthModeIPAllowlist && len(b.IPAllowlist) == 0 {
			return NewProblem(422, CodeValidation, "Invalid public_auth.ip_allowlist",
				"public_auth.ip_allowlist must contain at least one CIDR when mode='ip_allowlist'")
		}
		return nil
	}
	if u := strings.TrimSpace(b.BasicUser); u == "" || len(u) > AppPublicAuthBasicUserMaxBytes {
		return NewProblem(422, CodeValidation, "Invalid public_auth.basic_user",
			fmt.Sprintf("public_auth.basic_user must be 1..%d bytes when mode='basic'", AppPublicAuthBasicUserMaxBytes))
	}
	// A short password fell quickly to guessing at the gateway (H76); a
	// newly set one must be at least PublicAuthBasicPassMinBytes long.
	if p := strings.TrimSpace(b.BasicPass); len(p) < PublicAuthBasicPassMinBytes || len(p) > AppPublicAuthBasicPassMaxBytes {
		return NewProblem(422, CodeValidation, "Invalid public_auth.basic_pass",
			fmt.Sprintf("public_auth.basic_pass must be %d..%d bytes when mode='basic'", PublicAuthBasicPassMinBytes, AppPublicAuthBasicPassMaxBytes))
	}
	return nil
}

// PublicAuthStatus (issue #477 / ADR-079 + ADR-118) is
// the read-only per-app public-URL auth surface on
// AppResponse. Mode mirrors the apps.public_auth_mode
// column; HasBasicCreds is true iff the row has a
// non-null public_auth_basic blob (a mode='basic' app
// without creds would still 401 every request).
// IPAllowlistEntryCount is the count of CIDRs in the
// apps.public_auth_ip_allowlist array (mode='ip_allowlist'
// apps only — 0 otherwise). The CIDR strings themselves
// are NEVER echoed — they're operator-secret and an
// operator triaging "why am I getting 403s" can read the
// raw value from the apid audit log instead (the audit
// log records the count, not the entries — redaction
// invariant). The plaintext basic-auth username/password
// is NEVER echoed — it lives in app_secrets (ADR-045)
// and is loopback-mounted to drive1 at boot.
type PublicAuthStatus struct {
	Mode                  string `json:"mode"`
	HasBasicCreds         bool   `json:"has_basic_creds"`
	IPAllowlistEntryCount int    `json:"ip_allowlist_entry_count"`
}

// Sidecars is the array shape on `CreateDeploymentRequest.Sidecars`
// (issue #463 / ADR-068). Defined as a named slice so callers can
// pin the `Validate(limits)` method (Go does not allow defining
// methods on `[]T` directly, but `type T []Foo` makes the method
// attach to the named alias). See Sidecar / Sidecars.Validate
// below for the contract.
type Sidecars []Sidecar

// DeploymentCompanion is one companion of a deployment as the API shows it:
// identity, image, port and size, never environment values or secret
// grants.
type DeploymentCompanion struct {
	Name           string `json:"name"`
	Image          string `json:"image,omitempty"`
	Preset         string `json:"preset,omitempty"`
	Type           string `json:"type,omitempty"`
	Port           int    `json:"port,omitempty"`
	RAMMB          int    `json:"ram_mb,omitempty"`
	PrimaryIngress bool   `json:"primary_ingress,omitempty"`
}

// Summaries returns the API view of each companion, nil when there are none.
func (ss Sidecars) Summaries() []DeploymentCompanion {
	if len(ss) == 0 {
		return nil
	}
	out := make([]DeploymentCompanion, 0, len(ss))
	for _, sc := range ss {
		out = append(out, DeploymentCompanion{
			Name: sc.Name, Image: sc.Image, Preset: sc.Preset, Type: string(sc.Type),
			Port: sc.Port, RAMMB: sc.RamMB, PrimaryIngress: sc.PrimaryIngress,
		})
	}
	return out
}

// Companion and Companions are the customer-facing names for the bounded
// helper workload model. Sidecar/Sidecars remain the storage and runtime wire
// names for backwards compatibility with deployments created before the
// companion API was introduced.
type Companion = Sidecar
type Companions = Sidecars

// CreateDeploymentRequest ships a version (JSON variant; the multipart
// variant is used for tarball/dockerfile deploys).
// AppReleaseReview binds a candidate insert to an observed app configuration,
// exact latest revision and serving set. Empty latest/serving require none.
type AppReleaseReview struct {
	Scope                string   `json:"scope,omitempty"`
	ProjectID            string   `json:"project_id,omitempty"`
	EnvironmentID        string   `json:"environment_id,omitempty"`
	WorkloadRevision     int64    `json:"workload_revision,omitempty"`
	WorkloadConfigHash   string   `json:"workload_config_hash,omitempty"`
	Protected            bool     `json:"protected,omitempty"`
	AppID                string   `json:"app_id"`
	ConfigurationHash    string   `json:"configuration_hash"`
	LatestDeploymentID   string   `json:"latest_deployment_id"`
	ServingDeploymentIDs []string `json:"serving_deployment_ids"`
}

type CreateDeploymentRequest struct {
	// ExpectedReview is checked atomically before staging or admitting a native rollout.
	ExpectedReview *AppReleaseReview `json:"expected_review,omitempty"`
	// NativeRollout selects reviewed service or worker activation. Traffic must be omitted.
	NativeRollout string `json:"native_rollout,omitempty"`
	Image         string `json:"image,omitempty"` // registry.gregale.dev/...@sha256:...
	// MCPTaskMigrationOverride explicitly allows this deployment to replace
	// the final worker for a queued MCP task handler version. The grant is
	// one-use and consumed atomically with the stable cutover.
	MCPTaskMigrationOverride bool `json:"mcp_task_migration_override,omitempty"`
	// OverrideFreeze releases to production while a freeze is active
	// (ADR-20261019071733). It is the reason, 1-200 characters; apid audits
	// it with the freezes it overrode.
	OverrideFreeze string `json:"override_freeze,omitempty"`
	// ReleaseAt schedules the production release (ADR-20261021152201): it is
	// built now, waits live without traffic, and starts its rollout at this
	// RFC 3339 time. Freezes are checked at that time.
	ReleaseAt string `json:"release_at,omitempty"`
	// ReleaseNotify names Slack or email channels told when a scheduled
	// release starts or cannot start.
	ReleaseNotify []string `json:"release_notify,omitempty"`
	// Overrides is the Fargate-shaped deploy-time override object
	// (issue #460 / ADR-053). Lets a customer redeploy the same
	// digest-pinned image with a different entrypoint/cmd/env/port
	// without rebuilding the image. The field list is frozen by
	// ADR-053 §Decision 1 — any new override field requires a new
	// ADR; ADR-282 adds primary-workload startup dependencies.
	// Nil/omitted means "no overrides; deploy the image as-is".
	Overrides *CreateDeploymentOverrides `json:"overrides,omitempty"`
	// RequireSigned (issue #472 / ADR-054) is the per-deploy opt-in
	// to cosign signature verification. apid flips the row flag from
	// the request body and imaged's buildImageLayer verifies before
	// PullDigest. The operator policy on apps.require_signed is the
	// source of truth — a customer request that tries to clear an
	// operator-on flag is rejected (operator > customer). nil on the
	// wire = leave the per-app flag alone (default off). Source-
	// tarball deploys ignore this field (Railpack path bypasses the
	// verify hook entirely).
	RequireSigned *bool `json:"require_signed,omitempty"`
	// Companions is the preferred customer-facing field for helper workloads.
	// The server normalizes it into Sidecars before validation and persistence.
	// A request must not set both fields.
	Companions Companions `json:"companions,omitempty"`
	// Sidecars (issue #463 / ADR-068) attaches up to 2 stateless
	// sidecars (1 init + 1 sidecar) to the deployment. nil/empty
	// = no sidecars. PR-A persists the field; PR-B wires the
	// runtime effect (imaged + fcvm + guest-init + cgroup); PR-C
	// wires e2e + observability. The handler calls
	// `Sidecars.Validate(limits)` before persisting — a failed
	// validation 400s the whole request (the sidecar is never
	// silently dropped; the customer who set it expects it to
	// apply).
	Sidecars Sidecars `json:"sidecars,omitempty"`
	// Workflows carries the ADR-081 declarative definitions alongside
	// the deployment; apid validates and persists the definitions in
	// the deployment snapshot used by workflow runs.
	Workflows []WorkflowSpec `json:"workflows,omitempty"`
	// TrafficPercent (issue #556 / traffic splitting across
	// deployments, PR-A) is the per-deployment traffic share in
	// the [0, 100] range. Pointer so that omitted == "server
	// default 100" (today's behaviour preserved exactly: 100%
	// of traffic goes to the most-recent live row). Explicit
	// values <100 enable canary: PATCH /v1/deployments/{id}/traffic
	// rebalances Σ(traffic_percent WHERE status='live') = 100
	// across siblings atomically. nil on the wire → handler
	// defaults to 100; explicit 0 → "this row receives no
	// traffic" (the rollback path); explicit 10/25/50 →
	// canary share. Plan-gated at Pro+ via
	// acct.Plan.TrafficSplitAllowed().
	TrafficPercent *int `json:"traffic_percent,omitempty"`
	// Scope (ADR-091 / PR-D) declares which named env scope this
	// deployment reads at wake time. Empty / omitted → handler
	// defaults to api.DefaultEnvScope. Migration 00213's CHECK
	// constraint enforces EnvScopePattern; the handler runs
	// api.ValidateScope before storing. A duplicate live row on
	// (app_id, scope) → 400 deployment_scope_collision.
	Scope string `json:"scope,omitempty"`
	// Environment selects a registered project environment. The apid handler
	// resolves it to Scope before creating the deployment; leaving it empty
	// preserves the legacy default-scope behavior.
	Environment string `json:"environment,omitempty"`
	// Annotation fields (issue #977 / ADR-116). All four are
	// optional; nil/empty on the wire = no annotation. The CLI
	// surfaces --reason / --tag / --deployed-by; the githubd
	// bridge stamps DeployedBy from pusher.name and PRNumber from
	// pull_request.number; the GitHub Action defaults DeployedBy
	// to ${{ github.actor }} and PRNumber to
	// ${{ github.event.pull_request.number }} when present.
	//
	// Reason     free-form prose, ≤280 chars (DB CHECK).
	// Tag        closed-set enum (DB CHECK; handler validates too).
	// DeployedBy human-readable actor label.
	// PRNumber   positive int (DB CHECK; 0 collapses to NULL).
	Reason     *string `json:"reason,omitempty"`
	Tag        *string `json:"tag,omitempty"`
	DeployedBy *string `json:"deployed_by,omitempty"`
	PRNumber   *int    `json:"pr_number,omitempty"`
	// RollbackOn5xx opts this deployment into the first-wake 5xx
	// auto-rollback watcher. nil/omitted keeps the server default (false);
	// an explicit value preserves the caller's intent across every deploy
	// transport. The feature is plan-gated to Pro and Scale.
	RollbackOn5xx *bool `json:"rollback_on_5xx,omitempty"`
	// DisableStartupCPUBoost opts this deployment out of the bounded CPU
	// allowance used while a VM boots and becomes ready. Omitted preserves the
	// existing boost; the setting applies to cold boots and snapshot restores.
	DisableStartupCPUBoost *bool `json:"disable_startup_cpu_boost,omitempty"`
	// Canary (issue #976 / ADR-122 / SAFE-RELEASES-A). Pointer
	// so omitted == "no canary; server-default 'none' preset"
	// (today's behaviour preserved exactly: 100% on the new
	// row). On a non-nil Canary the handler resolves Preset
	// against pkg/api/canary.LookupPreset, stamps
	// canary_preset/canary_step/canary_total_steps, and the
	// canary_progression meterd tick walks the ladder from there.
	// Plan-gated at Pro+ via acct.Plan.TrafficSplitAllowed()
	// (mirrors the TrafficPercent gate at line 922-923). nil on
	// the wire → 'none' with zero ladder.
	Canary *CanaryPresetSpec `json:"canary,omitempty"`
	// FullRootfsAllowAuto controls fallback to a self-contained OCI rootfs
	// when the image does not descend from a Gregale runtime base. Nil uses
	// the plan default; an explicit value is persisted per deployment.
	FullRootfsAllowAuto *bool `json:"full_rootfs_allow_auto,omitempty"`
	// FullRootfsOverride is the tri-state override: nil honors the plan and
	// allow-auto setting, true forces full-rootfs, and false forces the
	// legacy shared-base path.
	FullRootfsOverride *bool `json:"full_rootfs_override,omitempty"`
}

// NormalizeCompanions preserves the existing sidecars persistence/runtime
// contract while letting new clients use companion terminology. It mutates the
// request once, at the deployment boundary, so all downstream code sees the
// established Sidecars field.
func (r *CreateDeploymentRequest) NormalizeCompanions() *Problem {
	if r == nil {
		return nil
	}
	if len(r.Companions) > 0 && len(r.Sidecars) > 0 {
		return NewProblem(http.StatusBadRequest, CodeValidation,
			"Invalid companions",
			"set either companions or the deprecated sidecars field, not both.")
	}
	if len(r.Companions) > 0 {
		r.Sidecars = append(Sidecars(nil), r.Companions...)
		r.Companions = nil
	}
	return nil
}

// CanaryPresetSpec is the canary ladder a customer asks for on a
// deploy (issue #976 / ADR-122 / SAFE-RELEASES-A + production-
// leveling Stream F). Preset is the catalog name from
// pkg/api/canary (none/slow/balanced/aggressive/1-10-50-100/custom).
// When Preset is "custom", Stages is the customer-supplied ladder
// (`percent` + duration string in time.ParseDuration form,
// e.g. "1% at 30s, 10% at 2m, 100% at 0s").
//
// The wire-format change (StepDurations removed, Stages added) is
// additive on the consumer side because the prior StepDurations
// field was declared-but-dead (no client construction site in
// the repo) — pre-PR clients never sent it. The CLI default
// (`--canary-preset balanced`) keeps producing a wire shape that
// matches the pre-PR form (Preset alone, no Stages).
type CanaryPresetSpec struct {
	Preset string               `json:"preset"`
	Stages []canary.CustomStage `json:"stages,omitempty"`
	// Audience puts a stage for chosen customers before the ladder
	// (ADR-20261224150000).
	Audience *canary.AudienceRequest `json:"audience,omitempty"`
}

// CreateDeploymentOverrides is the optional override object on
// CreateDeploymentRequest (issue #460 / ADR-053). The override contract
// is extended only through an ADR. The handler calls Validate(limits) before
// persisting — a failed validation 400s the whole request (the
// override is never silently dropped; the customer who set it
// expects it to apply).
//
// Env / env_secrets share Limits.EnvVarsMax (ADR-045 §Decision 1 +
// ADR-053 §Decision 1): the total len(env) + len(env_secrets) is
// checked against the cap, so a customer cannot bypass the per-app
// quota by mixing the two surfaces.
//
// Env values are persisted plaintext into override_env jsonb. Env
// secret values are NOT plaintext — they are refs of the shape
// "secret:NAME" where NAME matches ^[A-Za-z][A-Za-z0-9_]*$ and resolves at
// wake time against the existing app_secrets table. The refs are
// stored verbatim in override_env_secrets jsonb; runtime resolution
// is a follow-up PR (imaged layer injection).
type CreateDeploymentOverrides struct {
	// Entrypoint replaces the OCI image's ENTRYPOINT/CMD argv when
	// the guest execs the workload. Required to be non-empty if
	// present; each element must be non-empty. nil = no override.
	Entrypoint []string `json:"entrypoint,omitempty"`
	// Cmd is appended to Entrypoint (mirrors the OCI runtime
	// contract: argv = entrypoint + cmd). nil = no override.
	Cmd []string `json:"cmd,omitempty"`
	// Env is the plaintext env map applied at boot. Key per
	// ValidateEnvKey (^[A-Za-z][A-Za-z0-9_]*$); per-value byte cap per
	// limits.EnvValueMaxBytes. nil/empty = no override.
	Env map[string]string `json:"env,omitempty"`
	// EnvSecrets is the sealed-secret-ref env map applied at boot.
	// Each VALUE is a "secret:NAME" ref (NAME matching the same
	// identifier grammar); each KEY is the env-var name set inside
	// the guest. Counts toward the same env_vars_max cap as Env.
	// nil/empty = no override.
	EnvSecrets map[string]string `json:"env_secrets,omitempty"`
	// Port is the listen port; 1..65535. 0 means "absent / fall
	// back to image default" (DefaultAppPort, today = 8080). The
	// host-side plumbing that propagates this value to netns +
	// vmmd waitReady + runners ships in PR-C; PR-A persists the
	// column and surfaces it on the response.
	Port int `json:"port,omitempty"`
	// MainDependsOn gates the primary workload's startup on named
	// long-running companions reaching the requested lifecycle state.
	// Init companions already gate the primary workload implicitly.
	MainDependsOn []WorkloadDependency `json:"main_depends_on,omitempty"`
	// Healthcheck is the optional startup readiness probe. PR-A persists
	// the shape; PR-B stamps AppManifest.Healthz at deploy time;
	// PR-D activates the runtime half — pkg/fcvm/vmm.go::waitReady
	// issues an HTTP GET against <HostIP>:8080<Healthcheck.Path>
	// and accepts 2xx (issue #460 / ADR-053 / ADR-057). Empty path
	// preserves the legacy TCP-accept behaviour. IntervalS /
	// TimeoutS / Retries are stored + validated here but remain
	// dormant until a v2 contract lands them on the wire.
	Healthcheck *DeploymentHealthcheck `json:"healthcheck,omitempty"`
	// ReadinessProbe is the optional steady-state probe. Unlike Healthcheck,
	// which gates startup, this probe can withdraw a live instance from routing
	// and restore it after recovery without restarting the VM.
	ReadinessProbe *DeploymentReadinessProbe `json:"readiness_probe,omitempty"`
	// LivenessProbe is the optional liveness probe override
	// (issue #554 / ADR-078). Per-deployment override wins over
	// the parent app's per-plan defaults (Hobby/Pro/Scale → 5s /
	// 3 consecutive / 60s cooldown / 3 in 300s). Free is gated
	// off entirely (Plan.LivenessAllowed() returns false; the
	// apid handler rejects the create with
	// CodePlanLivenessProbeNotAllowed before the DB is touched).
	// Cooldown / MaxRestarts / WindowSeconds are polymorphic per
	// the per-plan defaults but v1 does NOT expose them as
	// per-deployment knobs — only interval / timeout / consecutive.
	// Three strikes in 300s drives the park path
	// (Engine.ParkDeployment) regardless of per-deployment probe
	// tuning.
	LivenessProbe *DeploymentLivenessProbe `json:"liveness_probe,omitempty"`
	// Scope (ADR-091 / PR-D) declares which named env scope this
	// deployment reads at wake time. Empty / omitted defaults to
	// api.DefaultEnvScope at the handler. Migration 00213's
	// partial unique index `deployments_app_scope_live_uniq`
	// prevents two live deployments from sharing (app_id, scope)
	// — a duplicate returns 400 deployment_scope_collision. A
	// scope change requires a NEW deployment; UpdateDeployment
	// intentionally rejects field updates.
	Scope string `json:"scope,omitempty"`
}

// DeploymentHealthcheck is the startup readiness-probe shape on the
// override object. Exactly one of Path or GRPC must be configured.
// Defaults: interval 5s, timeout 2s, retries 3.
//
// OCI HEALTHCHECK metadata remains available through Test and
// StartPeriodS. Readiness selection is explicitly HTTP (Path) or
// standard gRPC (GRPC); the host does not execute Test argv.
type DeploymentHealthcheck struct {
	Path         string                     `json:"path"`
	GRPC         *DeploymentGRPCHealthcheck `json:"grpc,omitempty"`
	IntervalS    int                        `json:"interval_s,omitempty"`
	TimeoutS     int                        `json:"timeout_s,omitempty"`
	Retries      int                        `json:"retries,omitempty"`
	Test         []string                   `json:"test,omitempty"`
	StartPeriodS int                        `json:"start_period_s,omitempty"`
}

// DeploymentGRPCHealthcheck selects the standard gRPC health service for
// primary-app readiness. An empty service checks the overall server health.
type DeploymentGRPCHealthcheck struct {
	Service string `json:"service,omitempty"`
}

// Clone returns a deep copy; nil stays nil.
func (h *DeploymentHealthcheck) Clone() *DeploymentHealthcheck {
	if h == nil {
		return nil
	}
	out := *h
	out.Test = slices.Clone(h.Test)
	if h.GRPC != nil {
		grpc := *h.GRPC
		out.GRPC = &grpc
	}
	return &out
}

// DeploymentReadinessProbe is a reversible, steady-state traffic gate for
// the primary app. It is distinct from Healthcheck (startup admission) and
// LivenessProbe (which restarts a wedged VM).
// The yaml tags let gregale.yaml hosting.readiness_probe use the same keys.
type DeploymentReadinessProbe struct {
	Path             string                     `json:"path,omitempty" yaml:"path,omitempty"`
	GRPC             *DeploymentGRPCHealthcheck `json:"grpc,omitempty" yaml:"grpc,omitempty"`
	PeriodS          int                        `json:"period_s,omitempty" yaml:"period_s,omitempty"`
	TimeoutS         int                        `json:"timeout_s,omitempty" yaml:"timeout_s,omitempty"`
	FailureThreshold int                        `json:"failure_threshold,omitempty" yaml:"failure_threshold,omitempty"`
}

// DeploymentLivenessProbe is the liveness-probe shape on the
// override object (issue #554 / ADR-078). The probe is the
// Cloud-Run-parity primitive that asks "is the VM still responding?"
// after N consecutive failures the host (cmd/vmmd) destroys the VM
// and schedd cold-boots it from rootfs (per ADR-005 — never
// snapshot-restore). Defaults: path is required (must start with "/");
// the period / timeout / consecutive fields are 0 = inherit from
// the parent app's per-plan defaults (Hobby/Pro/Scale → 5s / 3 / 60s).
// The window + max_restarts knobs are the park-on-exhaustion gate
// (engine.ParkDeployment on the 3rd restart in 300s).
//
// Note: the readiness probe (`DeploymentHealthcheck` above) and the
// liveness probe are intentionally separate surfaces. Readiness is
// "accept traffic?" — the app opens the readiness port AFTER its
// migration is complete. Liveness is "still alive?" — a failed
// liveness probe means the VM is wedged (busy-loop, leaked fd,
// deadlocked runner) and must be destroyed and cold-booted. A
// passing readiness but failing liveness is the canonical "wake succeeded,
// then the runtime died" failure mode that the customer-facing
// primitive on this shape is designed to catch.
type DeploymentLivenessProbe struct {
	// Path is the HTTP path the guest-init hits on the app's runtime
	// port (issue #554 §4: default :8080 reuses the runner's existing
	// `/healthz` surface). Required for HTTP probes (must
	// start with "/"). Exactly one of Path or GRPC is required.
	Path string `json:"path,omitempty"`
	// GRPC selects the standard gRPC health.v1 Check action. An
	// empty service checks overall server health. Pro and Scale
	// plans may use gRPC liveness probes; Free and Hobby remain
	// HTTP-only.
	GRPC *DeploymentGRPCLivenessProbe `json:"grpc,omitempty"`
	// IntervalS is the per-plan poll cadence. 0 = inherit from
	// the parent app's per-plan default (Hobby/Pro/Scale → 5s).
	// Clamped to [MinLivenessPeriodSeconds=1, MaxLivenessPeriodSeconds=60]
	// by Validate.
	IntervalS int `json:"interval_s,omitempty"`
	// TimeoutS is the per-probe HTTP or gRPC timeout. 0 = inherit the
	// guest-init default of 2s. Clamped to
	// [1, 5]. A timeout is treated identically to a non-2xx
	// response by the failure counter.
	TimeoutS int `json:"timeout_s,omitempty"`
	// ConsecutiveFailures is the N at which DestroyForLivenessFailure
	// fires. 0 = inherit from the per-plan default (3). Clamped to
	// [1, 10]. The counter is reset to 0 on the first 2xx and
	// survives an intermittent 5xx across the consecutive window
	// (AC #2 — flaky app does NOT oscillate).
	ConsecutiveFailures int `json:"consecutive_failures,omitempty"`
	// CooldownS (issue #554 / ADR-078) is the per-deployment
	// override of the vmmd-side cooldown gate. After a successful
	// DestroyForLivenessFailure, the next liveness-failure fire on
	// a fresh instance is skipped if it's within CooldownS seconds
	// of the previous destroy — gives the cold-boot instance a
	// grace window to come up without being torn down again by
	// noise. 0 = inherit from the per-plan default
	// (api.Limits.LivenessCooldownSeconds = 60s for Hobby/Pro/Scale).
	// Clamped to [MinLivenessCooldownSeconds=10,
	// MaxLivenessCooldownSeconds=600] by the apid validator.
	// Distinct from the schedd-side LivenessWindow which is the
	// "N restarts in W seconds → park deployment" gate (issue #554
	// AC #3, pkg/sched/liveness_window.go).
	CooldownS int `json:"cooldown_s,omitempty"`
}

// DeploymentGRPCLivenessProbe selects a service for the standard gRPC
// health.v1 Check RPC. An empty service checks overall server health.
type DeploymentGRPCLivenessProbe struct {
	Service string `json:"service,omitempty"`
}

// SecretRefPrefix is the wire prefix on env_secrets values that flags the
// value as a sealed-secret ref rather than a plaintext fallback.
// ADR-053 §Decision 1 — pkg/sched/engine.go's loadSealedEnvFor strips this
// prefix and looks up the trailing name against app_secrets at wake time.
// PR-A only validated the shape at apid time; the runtime resolver is PR-B.
const SecretRefPrefix = "secret:"

// SecretRefNameRe matches the NAME portion of a sealed-secret ref. Same
// identifier grammar as env keys / secret keys (ADR-045 §Decision 1 mirror).
// Exported so pkg/sched/engine.go::loadSealedEnvFor (PR-B) reuses it at
// wake time — one regex, no drift between apid and schedd rejection logic.
var SecretRefNameRe = lazyregexp.New(`^[A-Za-z][A-Za-z0-9_]*$`)

// Validate enforces every override field's constraint from
// ADR-053 §Decision 1. Returns nil on success or a *Problem with
// RFC 7807 status 400 (or 413 for value-too-large, mirroring
// ErrEnvVarValueTooLarge). The handler maps this directly to
// api.WriteProblem; no further error wrapping needed.
//
// Limits is passed in by the caller (apid looks up via
// api.MustLimitsFor(acct.Plan)) so this stays a pure function —
// testable without an account / DB.
func (o *CreateDeploymentOverrides) Validate(limits Limits) *Problem {
	if o == nil {
		return nil
	}
	if p := validateMainWorkloadDependencies(o.MainDependsOn); p != nil {
		return p
	}

	// entrypoint: non-empty if present; every element non-empty.
	for i, e := range o.Entrypoint {
		if e == "" {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("entrypoint[%d] is empty; every argv element must be non-empty.", i))
		}
	}

	// cmd: non-empty if present; every element non-empty.
	for i, c := range o.Cmd {
		if c == "" {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("cmd[%d] is empty; every argv element must be non-empty.", i))
		}
	}

	// env + env_secrets share EnvVarsMax. Compute total first so
	// the cap error names BOTH surfaces when both contribute.
	totalEnv := len(o.Env) + len(o.EnvSecrets)
	if limits.EnvVarsMax > 0 && totalEnv > limits.EnvVarsMax {
		return NewProblem(http.StatusBadRequest, CodeValidation,
			"Override env count exceeded",
			fmt.Sprintf("%s plan allows %d env+env_secrets entries per override; got %d (env=%d, env_secrets=%d).",
				limits.Plan, limits.EnvVarsMax, totalEnv, len(o.Env), len(o.EnvSecrets))).
			WithLimit(int64(limits.EnvVarsMax), int64(totalEnv)).
			WithDocs(docsBase + "/deploy-overrides")
	}

	// env: key grammar + per-value byte cap. The same byte cap
	// covers env_secrets ref strings (they are also text the
	// customer sends); the ref grammar check is below.
	for k, v := range o.Env {
		if p := ValidateEnvKey(k); p != nil {
			return p
		}
		if limits.EnvValueMaxBytes > 0 && len(v) > limits.EnvValueMaxBytes {
			return ErrEnvVarValueTooLarge(limits, len(v))
		}
	}

	// env_secrets: key grammar + "secret:NAME" ref shape + per-value
	// byte cap on the ref string.
	for k, v := range o.EnvSecrets {
		if p := ValidateEnvKey(k); p != nil {
			return p
		}
		if !strings.HasPrefix(v, SecretRefPrefix) {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("env_secrets[%q] value must start with %q (e.g. %qDB_URL); got %q.",
					k, SecretRefPrefix, SecretRefPrefix, v))
		}
		name := strings.TrimPrefix(v, SecretRefPrefix)
		if !SecretRefNameRe.MatchString(name) {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("env_secrets[%q] ref name %q must match %s.",
					k, name, SecretRefNameRe.String()))
		}
		if limits.EnvValueMaxBytes > 0 && len(v) > limits.EnvValueMaxBytes {
			return ErrEnvVarValueTooLarge(limits, len(v))
		}
	}

	// port: 0 means absent (fall back to image default). 1..65535
	// when present.
	if o.Port != 0 && (o.Port < 1 || o.Port > 65535) {
		return NewProblem(http.StatusBadRequest, CodeValidation,
			"Invalid override",
			fmt.Sprintf("port %d out of range; must be 0 (absent) or 1..65535.", o.Port))
	}

	// healthcheck: exactly one readiness action is required. The gRPC
	// action uses the standard health.v1 Check RPC against the app's
	// published port; an empty service checks overall server health.
	// Defaults are applied on Persist side (the column shape is raw).
	if o.Healthcheck != nil {
		pathSet := o.Healthcheck.Path != ""
		grpcSet := o.Healthcheck.GRPC != nil
		if pathSet == grpcSet {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				"healthcheck must set exactly one of path or grpc.")
		}
		if pathSet && !strings.HasPrefix(o.Healthcheck.Path, "/") {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("healthcheck.path must start with %q; got %q.",
					"/", o.Healthcheck.Path))
		}
		if grpcSet && utf8.RuneCountInString(o.Healthcheck.GRPC.Service) > GRPCHealthcheckServiceMaxLength {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("healthcheck.grpc.service must be at most %d characters.", GRPCHealthcheckServiceMaxLength))
		}
		if o.Healthcheck.StartPeriodS < 0 || int64(o.Healthcheck.StartPeriodS) > OCIHealthcheckDurationMaxSeconds {
			return NewProblem(http.StatusBadRequest, CodeValidation, "Invalid healthcheck",
				fmt.Sprintf("healthcheck.start_period_s must be between 0 and %d.", OCIHealthcheckDurationMaxSeconds))
		}
		if o.Healthcheck.IntervalS < 0 {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("healthcheck.interval_s must be >= 0; got %d.", o.Healthcheck.IntervalS))
		}
		if o.Healthcheck.TimeoutS < 0 {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("healthcheck.timeout_s must be >= 0; got %d.", o.Healthcheck.TimeoutS))
		}
		if o.Healthcheck.Retries < 0 {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("healthcheck.retries must be >= 0; got %d.", o.Healthcheck.Retries))
		}
	}

	// readiness_probe: exactly one HTTP or standard gRPC health action. Zero
	// timing/threshold values inherit safe host defaults; explicit values are
	// bounded to keep one slow endpoint from pinning a vmmd probe goroutine.
	if o.ReadinessProbe != nil {
		probe := o.ReadinessProbe
		pathSet := probe.Path != ""
		grpcSet := probe.GRPC != nil
		if pathSet == grpcSet {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				"readiness_probe must set exactly one of path or grpc.")
		}
		if pathSet && (!strings.HasPrefix(probe.Path, "/") || strings.ContainsAny(probe.Path, "\r\n")) {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("readiness_probe.path must start with %q and contain no line breaks; got %q.", "/", probe.Path))
		}
		if grpcSet && utf8.RuneCountInString(probe.GRPC.Service) > GRPCHealthcheckServiceMaxLength {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("readiness_probe.grpc.service must be at most %d characters.", GRPCHealthcheckServiceMaxLength))
		}
		if probe.PeriodS < 0 || probe.PeriodS > MaxReadinessPeriodSeconds {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("readiness_probe.period_s must be 0 (default) or in [1, %d]; got %d.", MaxReadinessPeriodSeconds, probe.PeriodS))
		}
		if probe.TimeoutS < 0 || probe.TimeoutS > 5 {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("readiness_probe.timeout_s must be 0 (default) or in [1, 5]; got %d.", probe.TimeoutS))
		}
		if probe.FailureThreshold < 0 || probe.FailureThreshold > 10 {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("readiness_probe.failure_threshold must be 0 (default) or in [1, 10]; got %d.", probe.FailureThreshold))
		}
	}

	// liveness_probe (issue #554 / ADR-078): exactly one HTTP path or
	// standard gRPC health check must be configured;
	// interval_s ∈ [MinLivenessPeriodSeconds, MaxLivenessPeriodSeconds]
	// when explicit; timeout_s ∈ [1, 5]; consecutive_failures ∈ [1, 10].
	// 0 = inherit from the per-plan default (the per-plan accessor
	// LivenessPeriodSeconds() / etc. handle the inheritance). The
	// handler gate (Plan.LivenessAllowed() → false on Free) is the
	// upstream check; this Validate only enforces the per-field
	// shape, NOT the per-plan gate.
	if o.LivenessProbe != nil {
		grpcSet := o.LivenessProbe.GRPC != nil
		pathSet := o.LivenessProbe.Path != ""
		if grpcSet == pathSet {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				"liveness_probe must set exactly one of path or grpc.")
		}
		if pathSet && !strings.HasPrefix(o.LivenessProbe.Path, "/") {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("liveness_probe.path must start with %q; got %q.",
					"/", o.LivenessProbe.Path))
		}
		if grpcSet && utf8.RuneCountInString(o.LivenessProbe.GRPC.Service) > GRPCHealthcheckServiceMaxLength {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("liveness_probe.grpc.service must be at most %d characters.", GRPCHealthcheckServiceMaxLength))
		}
		// IntervalS = 0 means "inherit per-plan default" — only
		// reject values that are explicitly out of range. The
		// downstream Dormant → Active transition (PR-B's runtime
		// half) reads the per-plan default via Plan.LivenessPeriodSeconds()
		// when this is 0.
		if o.LivenessProbe.IntervalS < 0 {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("liveness_probe.interval_s must be >= 0 (0 = inherit); got %d.", o.LivenessProbe.IntervalS))
		}
		if o.LivenessProbe.IntervalS > MaxLivenessPeriodSeconds {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("liveness_probe.interval_s must be <= %d; got %d.",
					MaxLivenessPeriodSeconds, o.LivenessProbe.IntervalS))
		}
		if o.LivenessProbe.TimeoutS < 0 {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("liveness_probe.timeout_s must be >= 0 (0 = inherit 2s); got %d.", o.LivenessProbe.TimeoutS))
		}
		// TimeoutS ceiling is 5s (the upper bound of the wire-side
		// VsockLivenessTimeoutMs area; a 5s timeout is the longest
		// "still responsive" probe that doesn't burn the period
		// budget on a single check).
		if o.LivenessProbe.TimeoutS > 5 {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("liveness_probe.timeout_s must be <= 5; got %d.", o.LivenessProbe.TimeoutS))
		}
		if o.LivenessProbe.ConsecutiveFailures < 0 {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("liveness_probe.consecutive_failures must be >= 0 (0 = inherit); got %d.", o.LivenessProbe.ConsecutiveFailures))
		}
		if o.LivenessProbe.ConsecutiveFailures > 10 {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("liveness_probe.consecutive_failures must be <= 10; got %d.", o.LivenessProbe.ConsecutiveFailures))
		}
		// CooldownS (issue #554 closure / ADR-078, code review
		// #725 finding F2). 0 = "no cooldown gate" (Free-plan
		// legacy behaviour, gate bypasses — see
		// cmd/vmmd/liveness_recv.go::runOne). Positive values
		// must be in [MinLivenessCooldownSeconds=10,
		// MaxLivenessCooldownSeconds=600] — the lower bound
		// stops a customer from setting cooldown=1 and
		// effectively neutering liveness for the cold-boot
		// replacement window; the upper bound stops a typo
		// (cooldown=999999) from wedging the deployment
		// (gate would short-circuit every probe for ~11.5
		// days, bypassing the §14 metal acceptance contract).
		if o.LivenessProbe.CooldownS < 0 {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("liveness_probe.cooldown_s must be >= 0 (0 = no cooldown gate); got %d.", o.LivenessProbe.CooldownS))
		}
		if o.LivenessProbe.CooldownS > 0 && o.LivenessProbe.CooldownS < MinLivenessCooldownSeconds {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("liveness_probe.cooldown_s must be 0 (no cooldown) or in [%d, %d]; got %d.",
					MinLivenessCooldownSeconds, MaxLivenessCooldownSeconds, o.LivenessProbe.CooldownS))
		}
		if o.LivenessProbe.CooldownS > MaxLivenessCooldownSeconds {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid override",
				fmt.Sprintf("liveness_probe.cooldown_s must be <= %d; got %d.",
					MaxLivenessCooldownSeconds, o.LivenessProbe.CooldownS))
		}
	}

	return nil
}

// BuildProvenanceResponse is the public surface of build_provenance
// (ADR-038, Tier 3 / issue #197 B3.10-read half). Field names mirror
// the table columns with snake_case naming so the customer-visible
// JSON stays self-documenting on a `curl`.
//
// Fields are nullable strings; empty values map to "" so the customer
// reads "buildkit_version = \"\"" for a pre-Phase-3 build that the
// populator hasn't back-filled. The dashboard branches on
// `sbom_storage_key != ""` to enable the "Download SBOM" link;
// every other field is observational metadata for audits.
type BuildProvenanceResponse struct {
	ID             string `json:"id"`
	BuildID        string `json:"build_id"`
	BuildkitVer    string `json:"buildkit_version"`
	RailpackVer    string `json:"railpack_version"`
	BaseDigest     string `json:"base_digest"`
	SourceSHA256   string `json:"source_sha256"`
	SourceURL      string `json:"source_url"`
	CommitSHA      string `json:"commit_sha"`
	Plan           string `json:"plan"`
	RunnerDigest   string `json:"runner_digest"`
	BuilderNodeID  string `json:"builder_node_id"`
	StartedAt      string `json:"started_at"`
	FinishedAt     string `json:"finished_at"`
	SBOMStorageKey string `json:"sbom_storage_key"`
	FrameworkVer   string `json:"framework_version"`
}

// BuildResponse is the public surface of a builds row (DEPLOY-PROV-6 /
// ADR-089, issue #741). Companion to BuildProvenanceResponse (post-
// mortem export, ADR-038) and the /sbom route (post-mortem blob,
// ADR-038 Phase 3): BuildResponse is the LIFECYCLE surface — status,
// timestamps, failure_class, server-computed duration.
//
// Status mirrors builds.status, a 5-state enum (queued|running|
// succeeded|failed|cancelled). A queued cancellation has no started_at or
// duration; a running cancellation has cancelled_at and a duration measured
// from started_at.
//
// failure_class is empty unless status='failed'; the failure_class
// CHECK constraint is oom|timeout|user_error|infra (schema.sql:660).
// error_message is NOT in this response — the detailed per-failure
// string lives on deployments.error_message; clients that need it
// should call GetDeployment(deployment_id). ADR-089 §4.
//
// duration_seconds is server-computed (FinishedAt-StartedAt) only
// when both timestamps are set; the field is omitted otherwise so a
// queued/running build stays minimal. CI scripts shouldn't have to
// parse RFC3339 to compute elapsed time.

// Build status wire constants (ADR-091, DEPLOY-PROV-6 follow-up).
// The 4-value enum is enforced by builds_status_check in
// schema.sql:651 — clients see exactly one of these strings on
// BuildResponse.Status. Name-spaced (not the bare string) so
// goconst stops flagging the literal at 3+ hits across the
// build/deploy surface. Mirror state.BuildStatus* on the state
// side (pkg/state/types.go:123) but with the `BuildStatus` prefix
// here on the wire side, per ADR-091 §3 + the memory note
// goconst-status-literal-multi-resource.
const (
	BuildStatusQueued    = "queued"
	BuildStatusRunning   = "running"
	BuildStatusSucceeded = "succeeded"
	BuildStatusFailed    = "failed"
	BuildStatusCancelled = "cancelled"
)

type BuildResponse struct {
	ID              string `json:"id"`
	DeploymentID    string `json:"deployment_id"`
	Kind            string `json:"kind"` // railpack|dockerfile|tarball|github
	SourceBytes     int64  `json:"source_bytes"`
	Status          string `json:"status"` // queued|running|succeeded|failed|cancelled
	FailureClass    string `json:"failure_class,omitempty"`
	EnqueuedAt      string `json:"enqueued_at"`
	StartedAt       string `json:"started_at,omitempty"`
	FinishedAt      string `json:"finished_at,omitempty"`
	CancelledAt     string `json:"cancelled_at,omitempty"`
	DurationSeconds int    `json:"duration_seconds,omitempty"`
	// CacheStatus and CacheKeySHA256 are populated once builderd makes an
	// exact-source artifact-cache decision. This is separate from the
	// BuildKit dependency-layer cache. Status is hit|miss|invalidated|bypassed; key is
	// the digest of the versioned BuildCacheRecipe.
	CacheStatus    string `json:"cache_status,omitempty"`
	CacheKeySHA256 string `json:"cache_key_sha256,omitempty"`
}

// BuildListResponse is the page shape for GET /v1/builds
// (DEPLOY-PROV-6 follow-up / ADR-091, issue #741 close-out).
// Items is the page (started_at desc nulls last); NextBefore is
// the cursor for the next page (empty = end of list). The cursor
// is the started_at of the LAST row with a non-null started_at on
// this page, formatted as RFC3339Nano UTC. Mirrors
// DeploymentListResponse.
//
// nulls-last rationale: queued builds (started_at IS NULL) sort
// to the bottom of the first page; the handler walks the page
// backward to find the LAST non-null started_at for the cursor
// so passing next_before never skips the running/succeeded rows
// behind queued builds at the tail of the previous page.
type BuildListResponse struct {
	Items      []BuildResponse `json:"items"`
	NextBefore string          `json:"next_before,omitempty"`
}

// CancelDeploymentRequest is the optional body of POST
// /v1/apps/{slug}/deployments/{id}/cancel. Reason must be one of
// the closed pkg/state.CancelReason values (empty → "user" server-side).
type CancelDeploymentRequest struct {
	Reason string `json:"reason,omitempty"`
}

// ClearObsoleteReport is the response shape for POST
// /v1/apps/{slug}/deployments/clear-obsolete. Count is the number
// of soft-deleted rows in this call; OlderThan echoes the cutoff
// the store applied (default 168h).
type ClearObsoleteReport struct {
	AppSlug   string `json:"app_slug"`
	Count     int    `json:"count"`
	OlderThan string `json:"older_than"`
}

// DeploymentAuditResponse is one row of the deployment_audit
// timeline (issue #976 / ADR-122 / SAFE-RELEASES-E.2 + production
// leveling Stream A). Mirrors pkg/state.DeploymentAudit but drops
// the internal DB id (BIGINT) — the wire surface exposes the audit
// row as a sequence-pointed event keyed by (deployment_id, at).
// Data is the verbatim jsonb payload at emit time (kind-specific
// shape — DeployTrafficChanged carries {from_percent, to_percent,
// actor_kind}, DeployRolledBack carries {target_deployment_id,
// reason}).
type DeploymentAuditResponse struct {
	At        string          `json:"at"`
	Kind      string          `json:"kind"`
	Actor     string          `json:"actor"`
	Data      json.RawMessage `json:"data,omitempty"`
	AccountID string          `json:"account_id,omitempty"`
	// AlertRuleID (SAFE-RELEASES-OBS PR-D, issue #976 / ADR-122)
	// is the alert_rule.id that triggered this audit row when
	// non-nil. Closed set: nil for orchestrator-lifecycle rows
	// (deploy.rollout_*, deploy.canary_step_advanced); non-nil
	// for the deploy.alert_rule_fired + rollback/demote/promote
	// paths. The /dashboard/alerts/{id} handler uses this to
	// reverse-link from the audit timeline back to the firing
	// rule. Wire-additive per ADR-016 (pre-PR consumers see no
	// field; post-PR consumers see "alert_rule_id": "<uuid>").
	AlertRuleID *uuid.UUID `json:"alert_rule_id,omitempty"`
}

// ListDeploymentAuditResponse is the paginated wrapper for
// `GET /v1/deployments/{id}/audit`. The dashboard uses this to
// render the per-deployment timeline; programmatic consumers
// (SDK + `gregale deployments audit <id>`) use the same shape.
//
// limit is echoed back so a paging consumer can distinguish
// "limit was clamped" from "no more rows" — both yield Items of
// length < limit, but the clamping is observable via this field.
type ListDeploymentAuditResponse struct {
	Items []DeploymentAuditResponse `json:"items"`
	Limit int                       `json:"limit"`
}

// DeploymentResponse is a deployment as returned by the API.
type DeploymentPromotionHold struct {
	Code                  string     `json:"code"`
	Detail                string     `json:"detail"`
	ObservedAt            time.Time  `json:"observed_at"`
	HeldAt                time.Time  `json:"held_at"`
	RecoveryAttempts      int        `json:"recovery_attempts"`
	NextRetryAt           *time.Time `json:"next_retry_at,omitempty"`
	RecoveryInProgress    bool       `json:"recovery_in_progress"`
	LastRecoveryOutcome   string     `json:"last_recovery_outcome,omitempty"`
	LastRecoveryAt        *time.Time `json:"last_recovery_at,omitempty"`
	LastRecoveryErrorCode string     `json:"last_recovery_error_code,omitempty"`
}

type DeploymentWorkerDrainStatus struct {
	Active    int        `json:"active"`
	Completed int        `json:"completed"`
	TimedOut  int        `json:"timed_out"`
	Failed    int        `json:"failed"`
	Overdue   int        `json:"overdue"`
	Deadline  *time.Time `json:"deadline,omitempty"`
}

// StartupProbeFailure is an observed, unsuccessful HTTP startup probe.
type StartupProbeFailure struct {
	Method     string `json:"method"`
	Path       string `json:"path"`
	HTTPStatus int    `json:"http_status"`
}

type DeploymentResponse struct {
	TaskRolloutsEnabled bool `json:"task_rollouts_enabled,omitempty"`
	// StartupProbeFailure is omitted unless the startup probe recorded a non-2xx HTTP response.
	StartupProbeFailure *StartupProbeFailure `json:"startup_probe_failure,omitempty"`

	EventLossPromotion     *EventLossPromotionReport      `json:"event_loss_promotion,omitempty"`
	CanaryCachePreflight   *DeploymentCachePreflight      `json:"canary_cache_preflight,omitempty"`
	CanaryCachePreparation *CanaryCachePreparation        `json:"canary_cache_preparation,omitempty"`
	Configuration          *DeploymentConfigurationStatus `json:"configuration,omitempty"`
	FailureEvidence        *DeploymentFailureEvidence     `json:"failure_evidence,omitempty"`
	// StagedReview is the intent snapshot committed with a reviewed candidate.
	StagedReview           *AppReleaseReview                     `json:"staged_review,omitempty"`
	WorkerDrain            *DeploymentWorkerDrainStatus          `json:"worker_drain,omitempty"`
	PromotionHold          *DeploymentPromotionHold              `json:"promotion_hold,omitempty"`
	DurableEntityValidator *DurableEntityValidatorDeploymentInfo `json:"durable_entity_validator,omitempty"`
	StageState             json.RawMessage                       `json:"stage_state,omitempty"`
	// ScheduledRelease is the schedule of a release built ahead of time:
	// pending while it waits, or how its latest schedule ended
	// (ADR-20261021152201).
	ScheduledRelease *ScheduledRelease `json:"scheduled_release,omitempty"`
	// HeldChange is set on a release held in a protected environment: it
	// waits without traffic until an owner or admin approves the change.
	HeldChange *EnvironmentChange `json:"held_change,omitempty"`
	// DatabaseSwitch is set on the response to a rollback that restores the
	// database (ADR-20261023181931).
	DatabaseSwitch *DatabaseSwitch `json:"database_switch,omitempty"`
	// DevPatch is set only on the response to a developer source upload
	// (`gregale dev`). It reports whether the sync could have been applied as
	// a live source patch (ADR-740 phase 1, measurement only).
	DevPatch *DevPatchPreview `json:"dev_patch,omitempty"`
	ID       string           `json:"id"`
	AppID    string           `json:"app_id"`
	// Revision (ADR-198) is the per-app deployment number rendered as
	// `v42` by the CLI and dashboard, and accepted anywhere this API
	// takes a deployment id. It is the same N that appears in the
	// deploy-{N}-{slug} preview hostname.
	//
	// omitempty on purpose: a zero means the row predates the column or
	// was written by a path that bypassed CreateDeployment, and emitting
	// `"revision": 0` would render as a misleading `v0`. Consumers must
	// treat an absent revision as "address this deployment by id".
	Revision int    `json:"revision,omitempty"`
	BuildID  string `json:"build_id,omitempty"`
	// BuildCacheStatus and CacheKeySHA256 mirror the associated build's
	// exact-source artifact-cache decision (not the separate BuildKit
	// dependency-layer cache). They are populated on deployment detail reads
	// after builderd reaches the cache lookup.
	BuildCacheStatus string `json:"build_cache_status,omitempty"`
	CacheKeySHA256   string `json:"cache_key_sha256,omitempty"`
	ImageDigest      string `json:"image_digest"`
	Kind             string `json:"kind"`
	Status           string `json:"status"`
	Error            string `json:"error,omitempty"`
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
	// fields so post-mortem retrieval via `gregale deployment <id>`
	// or `gregale inspect <slug> --errors` surfaces the same
	// 3-5 line shape that the deploy-time Problem emits. Empty for
	// deployments created before migrations/00290 OR that are not
	// in a failure state — the dashboard branches on the same
	// ErrorCode != "" test and renders the four together.
	ErrorHint string `json:"error_hint,omitempty"`
	ErrorWhy  string `json:"error_why,omitempty"`
	ErrorFix  string `json:"error_fix,omitempty"`
	// ErrorRelevantLogs is the last N log lines that explain the
	// failure, surfaced inline by the dashboard when the deployment
	// row carries them. Capped at 20 entries × 512 bytes each (CLI
	// tripwire; see pkg/whycopy.Render for the catalogue row).
	ErrorRelevantLogs []LogExcerpt `json:"error_relevant_logs,omitempty"`
	CreatedAt         string       `json:"created_at"`
	// SourceURL and CommitSHA identify the upstream revision that produced
	// this deployment when the deploy was triggered from a repository. They
	// are non-secret provenance metadata and are omitted for image/tarball
	// deploys without an upstream reference.
	SourceURL string `json:"source_url,omitempty"`
	CommitSHA string `json:"commit_sha,omitempty"`
	// SourceRoot is the repository-relative build root used by a workspace
	// context upload. Empty means the archive root and is omitted for legacy
	// self-contained source deploys.
	SourceRoot string `json:"source_root,omitempty"`
	// SourceSHA256 is the immutable digest of the exact source archive handed
	// to the builder. It lets local-source deployments be compared after the
	// source spool has been cleaned up.
	SourceSHA256 string `json:"source_sha256,omitempty"`
	// HasOverrides is true when the deployment carries an
	// override_* column set (issue #460 / ADR-053, extended by ADR-282).
	// Lets dashboards render "this deploy pinned overrides" without
	// re-parsing the sibling fields.
	HasOverrides bool `json:"has_overrides,omitempty"`
	// OverrideEntrypoint is the argv override echoed verbatim; nil
	// when the deployment carried no override. ADR-053 §Decision 4:
	// these fields are non-secret and safe to echo.
	OverrideEntrypoint []string `json:"override_entrypoint,omitempty"`
	// OverrideCmd is the cmd override echoed verbatim; nil when
	// the deployment carried no override.
	OverrideCmd []string `json:"override_cmd,omitempty"`
	// OverrideEnvKeys is the set of env-var keys set by the env
	// override. VALUES ARE NEVER ECHOED (ADR-053 §Decision 4 +
	// ADR-045 §Decision 6 mirror). Empty when no env override.
	OverrideEnvKeys []string `json:"override_env_keys,omitempty"`
	// OverrideEnvSecretKeys is the set of env-var keys set by the
	// env_secrets override. VALUES (the "secret:NAME" refs) are
	// echoed verbatim because the ref shape is non-secret by
	// design — the customer needs to see which secret they bound
	// to which env var to debug a misconfigured deploy. Empty
	// when no env_secrets override.
	OverrideEnvSecretKeys []string `json:"override_env_secret_keys,omitempty"`
	// OverrideEnvSecretRefs is the verbatim "secret:NAME" map,
	// parallel to OverrideEnvSecretKeys. Same rationale: the refs
	// are non-secret. nil when no env_secrets override.
	OverrideEnvSecretRefs map[string]string `json:"override_env_secret_refs,omitempty"`
	// OverridePort is the listen-port override (0 = absent /
	// fall back to image default). ADR-053 §Decision 1.
	OverridePort int `json:"override_port,omitempty"`
	// OverrideHealthcheck is the startup readiness-probe override
	// verbatim. Persisted; the actual HTTP probe is a follow-up.
	OverrideHealthcheck *DeploymentHealthcheck `json:"override_healthcheck,omitempty"`
	// OverrideReadinessProbe is the optional continuous primary-app traffic
	// readiness probe echoed for audit/debugging.
	OverrideReadinessProbe *DeploymentReadinessProbe `json:"override_readiness_probe,omitempty"`
	// OverrideMainDependsOn echoes the primary workload's declared startup
	// dependencies for audit/debugging.
	OverrideMainDependsOn []WorkloadDependency `json:"override_main_depends_on,omitempty"`
	// OverrideLivenessProbe is the liveness-probe override
	// verbatim (issue #554 / ADR-078). nil when the deployment
	// used the per-plan default (Hobby/Pro/Scale → 5s / 3
	// consecutive / 60s cooldown). Echoed on GET
	// /v1/apps/{slug}/deployments/{id} so the customer can audit
	// which probe the host is running against the VM.
	OverrideLivenessProbe *DeploymentLivenessProbe `json:"override_liveness_probe,omitempty"`
	// MinInstances is the per-deployment cold-wake floor override
	// (issue #557 closure / ADR-072). 0 = "inherit from parent
	// app" (the post-migration default); a positive value is the
	// deployment's own floor. Effective per-instance floor =
	// max(app.EffectiveMinInstances(), d.EffectiveMinInstances()).
	MinInstances int `json:"min_instances"`
	// Scan is the per-deploy grype CVE scan surface (issue #464
	// / ADR-055, PR-1). nil for pre-feature rows (the migration
	// backfilled scan_status='skipped' + scan_result={reason:
	// 'pre-feature'} on those, but the apid read path returns
	// nil so the dashboard / CLI see a clean absence — the
	// /scan route surfaces the 'skipped' sentinel for those
	// rows). Always non-nil for post-feature rows in any of
	// the {pending, complete, failed, skipped} states.
	Scan *ScanResult `json:"scan,omitempty"`
	// SecretScan is the per-deploy secret-scan audit row (PR-A,
	// imaged-layer; distinct from the cmd/apid source-tree path).
	// Mirrors the Scan field shape: nil when the row has not
	// been scanned yet, non-nil with Findings=[] for a clean
	// scan, non-nil with Findings=[…] for a hit. Read by the
	// dashboard's "secret scan" card and the CLI's
	// `--show-secret-scan` flag. The `omitempty` matches Scan so
	// absence == "scan pending" on both surfaces — the
	// /v1/deployments/{id}/secret-scan route is the
	// 404-on-missing drilldown.
	SecretScan *SecretScanResult `json:"secret_scan,omitempty"`
	// ParkedReason / ParkedAt (issue #554 / ADR-079 follow-up)
	// surface the per-deployment parking columns from migration
	// 00157 on the GET /v1/deployments/{id} response. omitempty
	// mirrors LastScaleOutAt — "never parked" → no field on the
	// wire. The closed-set vocabulary is enforced at the schema
	// layer via the deployments_parked_reason_check constraint.
	ParkedReason string     `json:"parked_reason,omitempty"`
	ParkedAt     *time.Time `json:"parked_at,omitempty"`
	// TrafficPercent (issue #556 / traffic splitting across
	// deployments, PR-A) is the per-deployment traffic share
	// surfaced on GET /v1/deployments/{id} and GET
	// /v1/apps/{slug} (the per-deployment live row only — the
	// App-level aggregate traffic split is PR-B/C scope). Always
	// present in [0, 100]; the migration stamps 100 on every
	// pre-feature row, the handler defaults to 100 on create, and
	// the supersede step inside CreateDeployment's transaction
	// stamps 0 on the prior row so Σ=100 trivially for the
	// one-live-deployment case. See migration 00160 and
	// pkg/state.UpdateDeploymentTraffic for the rebalance
	// semantics.
	TrafficPercent int `json:"traffic_percent"`
	// Scope (ADR-091 / PR-D) echoes the deployment's
	// env-targeting scope. Surfaces on GET /v1/deployments/{id}
	// and the per-app live list (pkg/state.SerializeDeployment
	// reads dep.Scope — already populated by the SELECT
	// projection pgstore loads). omitempty keeps the wire clean
	// for the (rare) pre-PR-D row where scope defaulted to
	// "default" but the column itself was backfilled; the
	// SerializeDeployment projector always writes the explicit
	// value, so downstream consumers see "default" on pre-PR
	// fixtures the moment PR-D ships. Migration 00213's CHECK
	// ensures the value is a valid slug; the handler validates
	// scopeFromBody before storing via api.ValidateScope.
	Scope string `json:"scope,omitempty"`
	// DisableStartupCPUBoost records whether this deployment opted out of the
	// temporary startup CPU allowance. Omitted means the existing boost policy.
	DisableStartupCPUBoost bool `json:"disable_startup_cpu_boost,omitempty"`
	// BuildPlan (issue #961 / zero-config profile PR) carries the
	// compatibility framework family + runtime + version + effective
	// entrypoint + port + health path + class
	// that the build pipeline detected or that the deployment
	// was created with. nil when the deployment is an image
	// deploy (no source tarball to detect from) — omitempty
	// keeps the wire byte-identical for pre-PR-2 clients.
	// String fields only because pkg/api cannot import pkg/state
	// (the App.Type enum lives in pkg/state/types.go).
	BuildPlan *BuildPlan `json:"build_plan,omitempty"`
	// Workflows is the validated declarative workflow set persisted with this
	// deployment. It lets deploy preview compare the next immutable revision
	// with the currently deployed workflow contract.
	Workflows []WorkflowSpec `json:"workflows,omitempty"`
	// Companions summarizes the companions this deployment carries, without
	// their environment, so deploy preview can show companion changes and the
	// public hostname a companion port opens (Hunt 14 H14-53).
	Companions []DeploymentCompanion `json:"companions,omitempty"`
	// APIHostingReceipt is the non-secret evidence captured when imaged
	// promoted this deployment to live. It is intentionally free-form on the
	// API surface so future receipt schema versions remain additive.
	APIHostingReceipt json.RawMessage `json:"hosting_receipt,omitempty"`
	// Issue #606 / SAFE-RELEASES-E.1: structured deployer
	// attribution. All four fields are server-stamped from the
	// HTTP request context (never client-supplied) and use
	// `omitempty` so pre-#606 rows render unchanged on the wire
	// (empty strings drop from the JSON). The closed-set
	// vocabulary for DeployedVia is enforced at the schema
	// layer via migrations/00305's CHECK constraint; the FK on
	// DeployedByUserId is ON DELETE SET NULL so revoking an
	// account never cascades into a deleted deployment row.
	//
	// DeployedByUserId is the deploying account's UUID (FK →
	// accounts.id, ON DELETE SET NULL). Empty when the deploy
	// came from a non-local source we couldn't resolve (e.g. a
	// githubd pusher whose email isn't bound to a local
	// account — PusherLogin carries the raw GH login in that
	// case so the deployment row is still attributable on
	// read-back).
	DeployedByUserID string `json:"deployed_by_user_id,omitempty"`
	// DeployedVia is the closed-set classifier of how this
	// deployment was submitted. One of "api" / "cli" /
	// "dashboard" / "github" / "operator". Computed at handler
	// entry by inspecting session cookie vs bearer token vs API
	// key vs the githubd_bridge call shape; the schema CHECK
	// constraint (deployments_deployed_via_set_chk) rejects
	// any value outside this set.
	DeployedVia string `json:"deployed_via,omitempty"`
	// DeployedFromIp is the trusted remote IP captured by
	// pkg/middleware.ClientIP at handler entry. Uses the same
	// XFF + loopback trust contract as the auth-limit bucket;
	// diverging from that would silently make a credential-
	// stuffing burst look like a different (smaller) attack.
	// Rendered as a string (the Go INET scan path coalesces
	// empty → "" so pre-#606 rows surface unchanged).
	DeployedFromIP string `json:"deployed_from_ip,omitempty"`
	// PusherLogin is the raw GitHub login of the pusher when
	// DeployedVia == "github". Empty for all other via values
	// (the handler stamps it from the githubd_bridge req.Pusher
	// proto field). Distinct from the human-readable DeployedBy
	// text column that PR #984 / issue #977 adds — PusherLogin
	// is the unmodified GH identity, suitable for downstream
	// GitHub-API correlation.
	PusherLogin string `json:"pusher_login,omitempty"`
	// Annotation echo (issue #977 / ADR-116). Mirrors the four
	// columns from migration 00346 verbatim onto the wire so the
	// dashboard, CLI history, and SDK consumers can render the
	// annotation without an audit round-trip. omitempty on each
	// so pre-feature rows return the old wire shape with all
	// four absent. The closed-set vocabulary on `tag` and the
	// length cap on `reason` are enforced at the schema layer
	// (deployments_tag_set_chk / deployments_reason_len_chk).
	Reason     string `json:"reason,omitempty"`
	Tag        string `json:"tag,omitempty"`
	DeployedBy string `json:"deployed_by,omitempty"`
	PRNumber   int    `json:"pr_number,omitempty"`
	// Canary ladder echo (issue #976 / ADR-122 /
	// SAFE-RELEASES-A). CanaryPreset is the catalog name; the
	// handler resolves it via pkg/api/canary.LookupPreset so
	// "1-10-50-100" surfaces as the alias of "balanced" on the
	// wire. CanaryStep / CanaryTotalSteps are the in-progress
	// ladder position (advanced by the canary_progression
	// meterd tick on a wall-clock boundary). CanaryStepStartedAt
	// is the wall-clock anchor for the current step's Duration
	// gate. omitempty keeps pre-PR rows byte-identical to the
	// old wire shape (every column defaulted to 'none'/0/NULL
	// at the schema layer via PG11+ fast-default). CanaryStep is
	// always sent: step 0 is a real ladder position, and omitting
	// it left `canary advance --expected-step` guessing
	// (PulseWatch F17).
	CanaryPreset        string     `json:"canary_preset,omitempty"`
	CanaryStep          int        `json:"canary_step"`
	CanaryTotalSteps    int        `json:"canary_total_steps,omitempty"`
	CanaryStepStartedAt *time.Time `json:"canary_step_started_at,omitempty"`
	// CanaryAudience is who the customer stage serves
	// (ADR-20261224150000); absent without one. Its stage is step 0.
	CanaryAudience *canary.AudienceRequest `json:"canary_audience,omitempty"`
	// Rollout state machine echo (issue #976 / ADR-122 /
	// SAFE-RELEASES-F). One of pending/rolling_out/complete/
	// aborted (closed set at deployments_rollout_state_chk).
	// Transitions are owned by pkg/safedeploy.Orchestrator.Once
	// (commit 5) and by the manual gregale rollouts recover
	// CLI (commit 6). omitempty so pre-PR rows render the
	// old wire shape (rollout_state='pending' is the
	// fast-default zero-value but omitempty drops it because
	// 'pending' isn't "" — the dashboard fills in from
	// pkg/state.SerializeDeployment which always stamps the
	// resolved value).
	RolloutState         string     `json:"rollout_state,omitempty"`
	RolloutStartedAt     *time.Time `json:"rollout_started_at,omitempty"`
	RolloutCompletedAt   *time.Time `json:"rollout_completed_at,omitempty"`
	PromotedAt           *time.Time `json:"promoted_at,omitempty"`
	RolloutAbortedAt     *time.Time `json:"rollout_aborted_at,omitempty"`
	RolloutAbortedReason string     `json:"rollout_aborted_reason,omitempty"`
	// RolloutDecision is the evidence recorded with the latest rollout
	// transition (ADR-1447). It explains an outcome only when its kind matches:
	// an advance record for completion, an abort record for an abort.
	RolloutDecision *RolloutDecision `json:"rollout_decision,omitempty"`
	// RolloutHold is the newest hold recorded since the current canary step
	// started, while the rollout is in flight (ADR-1447). Only single-deployment
	// reads and the deployment summary fill it.
	RolloutHold *RolloutDecision `json:"rollout_hold,omitempty"`
	// Release is the deployment's release command run, for a deployment that
	// declares one (ADR-1448). Only single-deployment reads and the
	// deployment summary fill it.
	Release               *DeploymentRelease             `json:"release,omitempty"`
	RollbackOperation     *RollbackOperation             `json:"rollback_operation,omitempty"`
	ServiceRolloutHandoff *ServiceRolloutHandoffResponse `json:"service_rollout_handoff,omitempty"`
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

// BuildPlan describes what the build pipeline did with the source
// (issue #961 / Mega-A PR-2). Framework is required (so dashboards
// can branch on "unknown" for monorepos); the rest are optional and
// surface only when the build pipeline populated them.
type BuildPlan struct {
	Framework  string `json:"framework"` // node|python|go|docker|unknown
	Runtime    string `json:"runtime,omitempty"`
	Version    string `json:"version,omitempty"`
	Entrypoint string `json:"entrypoint,omitempty"`
	// Handler is the function-layer export (for example
	// "handler.handler"). It is distinct from Entrypoint, which is
	// the process start command used by app-shaped deployments.
	Handler    string `json:"handler,omitempty"`
	Port       int    `json:"port,omitempty"`
	HealthPath string `json:"health_path,omitempty"`
	ConfigFile string `json:"config_file,omitempty"`
	Class      string `json:"class,omitempty"` // app|function
	// SourceSHA256 identifies the exact source archive being previewed.
	// It is a non-secret content identity, not source contents.
	SourceSHA256 string `json:"source_sha256,omitempty"`
}

// UpdateDeploymentRequest is the body for PATCH /v1/deployments/{id}
// (issue #557 closure / ADR-072). MinInstances is the only mutable
// field on a deployment — the image / digest / overrides / sidecars
// are immutable post-create (a new deployment is the canonical way
// to change them).
type UpdateDeploymentRequest struct {
	MinInstances *int `json:"min_instances"`
}

// DeploymentPreviewURL is the response body for GET
// /v1/deployments/{id}/url (issue #976 / ADR-122 /
// SAFE-RELEASES-C.2). The endpoint reads the deployment row,
// resolves the (ordinal, slug) pair via the store, and returns
// the per-deployment preview hostname the cert allowlist will
// mint under — alongside an alive flag the dashboard and CLI
// flip on to decide whether to render the "copy URL" button.
//
// The shape is split from DeploymentResponse because the
// preview URL is a derived field (it depends on the live
// Allowlist's deploySuffix, which can rotate when the platform
// migrates *.apps.gregale.dev → *.gregale.dev) rather than a
// stored column on the row.
//
// Host is empty in two cases, both deliberate:
//   - alive=false (deployment is failed/superseded) — the URL
//     isn't useful, but the row exists so a 404 would mislead
//     the dashboard into thinking the deployment doesn't.
//   - DeployWildcardSuffix is empty (deployment-preview zone
//     disabled on this platform) — the c.2 wire response
//     surfaces this for staging paths that don't mint
//     deployment-preview certs.
//
// LastCheckedAt is the timestamp the cert-issuance store last
// verified the wildcard cert on the host. nil when the host
// has never been touched by certmagic (the on-demand mint is
// lazy — a non-TLS request never validated). NOT latency — the
// cert's NotAfter is the load-bearing expiry; LastCheckedAt
// is a "has certmagic ever touched this hostname?" signal.
type DeploymentPreviewURL struct {
	// DeploymentID is the same id from the path — echoed so
	// batch callers can correlate without their own join.
	DeploymentID string `json:"deployment_id"`
	// AppID is the resolved parent app — echoed so the dashboard
	// can fetch the parent without a second round-trip.
	AppID string `json:"app_id"`
	// Host is the per-deployment preview hostname (`deploy-{N}-{slug}.gregale.dev`).
	// Empty when alive=false or the deployment-preview zone is disabled.
	Host string `json:"host,omitempty"`
	// URL is the full request URL (https + host) — empty when host is empty.
	URL string `json:"url,omitempty"`
	// Alive is the deployment-preview status — true iff the
	// deployment row exists, belongs to the caller, and has a
	// status in {pending, building, imaging, snapshotting,
	// live} (the same predicate the allowlist uses, hoisted to
	// the read-path so the dashboard doesn't have to round-trip
	// it separately).
	Alive bool `json:"alive"`
	// LastCheckedAt is when certmagic last validated the cert
	// under Host. nil for never-touched hostnames.
	LastCheckedAt *time.Time `json:"last_checked_at,omitempty"`
}

// SetDeploymentAliasRequest is the body for PUT
// /v1/apps/{slug}/deployment-aliases/{name}. The deployment ID is explicit:
// an alias is a stable name for one immutable row, not a moving "latest"
// selector.
type SetDeploymentAliasRequest struct {
	DeploymentID string `json:"deployment_id"`
}

// DeploymentAliasResponse is the persisted mapping returned by the
// deployment-alias API. Revision is included as the readable vN handle for
// the immutable target; Host and URL expose its stable public route.
type DeploymentAliasResponse struct {
	Name         string `json:"name"`
	DeploymentID string `json:"deployment_id"`
	Revision     int    `json:"revision"`
	// DeploymentStatus is the target deployment's lifecycle status. An alias
	// whose deployment is not live (superseded by a rollback or redeploy, or
	// failed) no longer serves traffic.
	DeploymentStatus string    `json:"deployment_status,omitempty"`
	Host             string    `json:"host,omitempty"`
	URL              string    `json:"url,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// DeploymentAliasListResponse is the bounded per-app alias list shape.
type DeploymentAliasListResponse struct {
	Items []DeploymentAliasResponse `json:"items"`
}

// UpdateDeploymentTrafficRequest is the body for
// PATCH /v1/deployments/{id}/traffic (issue #556 PR-A). The PATCH
// route is dedicated to traffic splitting rather than reusing
// UpdateDeploymentRequest because the request shape differs:
// TrafficPercent MUST be present (a no-field PATCH is meaningless
// here), and the pre-existing PATCH at /v1/deployments/{id} has
// its own "min_instances required" presence rule. Splitting the
// DTOs keeps each handler's contract crisp.
type UpdateDeploymentTrafficRequest struct {
	StagedPreviewRoute   *StagedPreviewPromotion   `json:"staged_preview_route,omitempty"`
	EventLossPolicy      *EventLossPromotionPolicy `json:"event_loss_policy,omitempty"`
	ExpectedMCPReadiness *MCPReadinessExpectation  `json:"expected_mcp_readiness,omitempty"`
	ExpectedReview       *AppReleaseReview         `json:"expected_review,omitempty"`
	// IncidentRepair schedules verification of the registered repair after an accepted promotion.
	IncidentRepair *ProductionRepairVerificationTarget `json:"incident_repair,omitempty"`
	// ComparisonRepair schedules verification for a repair with a retained preview replay.
	ComparisonRepair *ProductionRepairVerificationTarget `json:"comparison_repair,omitempty"`
	// PromotionRepair schedules verification for a registered failed-promotion repair.
	PromotionRepair *ProductionRepairVerificationTarget `json:"promotion_repair,omitempty"`
	TrafficPercent  int                                 `json:"traffic_percent"`
	// An explicit empty id requires no live sibling with positive traffic.
	ExpectedServingDeploymentID *string                     `json:"expected_serving_deployment_id,omitempty"`
	ExpectedMCPAccessPolicy     *MCPAccessPolicyExpectation `json:"expected_mcp_access_policy,omitempty"`
	// ExpectedTraffic makes the change conditional on the split it was planned
	// from: every live release in the deployment's environment with positive
	// traffic, mapped to its percent. Any difference at write time is a 409
	// traffic_serving_changed.
	ExpectedTraffic map[string]int `json:"expected_traffic,omitempty"`
}

// QueuedRepair selects the repair bound to a reviewed production traffic write.
func (r UpdateDeploymentTrafficRequest) QueuedRepair() *ProductionRepairVerificationTarget {
	if r.ComparisonRepair != nil {
		return r.ComparisonRepair
	}
	if r.PromotionRepair != nil {
		return r.PromotionRepair
	}
	return r.IncidentRepair
}

// ValidQueuedRepair rejects multiple selectors and mismatched wire fields.
func (r UpdateDeploymentTrafficRequest) ValidQueuedRepair() bool {
	target := r.QueuedRepair()
	if target == nil {
		return true
	}
	if !target.Valid() || !target.QueuesVerification() {
		return false
	}
	switch {
	case r.ComparisonRepair != nil:
		return target.FromComparison != "" && r.IncidentRepair == nil && r.PromotionRepair == nil
	case r.PromotionRepair != nil:
		return target.FromPromotion != "" && r.IncidentRepair == nil
	default:
		return target.FromIncident != ""
	}
}

func (r *UpdateDeploymentTrafficRequest) SetQueuedRepair(target *ProductionRepairVerificationTarget) {
	if target != nil && target.FromComparison != "" {
		r.ComparisonRepair = target
	} else if target != nil && target.FromPromotion != "" {
		r.PromotionRepair = target
	} else {
		r.IncidentRepair = target
	}
}

// MaxExpectedTrafficReleases bounds expected_traffic; no split serves more
// releases than an app's largest concurrency.
const MaxExpectedTrafficReleases = 100

// ValidateExpectedTraffic checks the bounds of an expected_traffic map.
func (r UpdateDeploymentTrafficRequest) ValidateExpectedTraffic() error {
	if r.ExpectedTraffic == nil {
		return nil
	}
	if len(r.ExpectedTraffic) == 0 || len(r.ExpectedTraffic) > MaxExpectedTrafficReleases {
		return fmt.Errorf("expected_traffic must name between 1 and %d releases", MaxExpectedTrafficReleases)
	}
	if r.ExpectedServingDeploymentID != nil || r.ExpectedReview != nil {
		return fmt.Errorf("expected_traffic cannot be combined with expected_serving_deployment_id or expected_review")
	}
	sum := 0
	for id, percent := range r.ExpectedTraffic {
		if _, err := uuid.Parse(id); err != nil {
			return fmt.Errorf("expected_traffic key %q is not a deployment id", id)
		}
		if percent < 1 || percent > 100 {
			return fmt.Errorf("expected_traffic percent for %s must be between 1 and 100", id)
		}
		sum += percent
	}
	if sum != 100 {
		return fmt.Errorf("expected_traffic percents must sum to 100, got %d", sum)
	}
	return nil
}

// AdvanceCanaryRequest is the compare-and-swap body for
// POST /v1/deployments/{id}/canary/advance. The server derives the next
// traffic percentage from the deployment's persisted canary preset; the
// caller only supplies the step it observed, so a stale or concurrent worker
// cannot choose an arbitrary traffic value.
type AdvanceCanaryRequest struct {
	ComparisonAdvance *ComparisonCanaryAdvanceGuard `json:"comparison_advance,omitempty"`
	// Reserved for the lease-bound internal worker; public requests reject true.
	ProfileGateRollback bool                 `json:"profile_gate_rollback,omitempty"`
	ProfileGateOverride *ProfileGateOverride `json:"profile_gate_override,omitempty"`
	ExpectedStep        int                  `json:"expected_step"`
	// Decision is the circuit-breaker evidence for this advance (ADR-1447).
	// Reserved for the lease-bound internal worker; public requests reject it.
	Decision      *RolloutDecision     `json:"decision,omitempty"`
	CacheRecovery *CanaryCacheRecovery `json:"cache_recovery,omitempty"`
}

// CanaryAdvanceResponse carries the atomically advanced deployment and the
// deployment_audit row id written in the same transaction.
type CanaryAdvanceResponse struct {
	ProfileGate *ProfileCanaryGateDecision `json:"profile_gate,omitempty"`
	Deployment  DeploymentResponse         `json:"deployment"`
	AuditID     string                     `json:"audit_id"`
	RouteGate   *RouteGateDecision         `json:"route_gate,omitempty"`
	RouteHealth *RouteHealthDecision       `json:"route_health,omitempty"`
}

// CreateMirrorRuleRequest is the body for
// POST /v1/apps/{slug}/mirrors (issue #72 / ADR-125 traffic
// mirroring PR-A2). The (SourceDeploymentID, MirrorDeploymentID)
// pair MUST both reference live deployments belonging to the
// slug's app (the store enforces this in
// CreateMirrorRuleIfUnderQuota's FOR UPDATE lock). Percent is the
// fan-out fraction [0, 100] (0 disables the rule without
// removing it; 100 mirrors every customer request). IncludeBody
// defaults to false — sensitive bodies stay off by default per
// the spec hint; customers who want body comparison pass
// --include-body at the CLI / set IncludeBody=true here. Only hashes are
// retained; raw request and response bodies are never written to the ledger. The
// RedactHeaders list is the customer's *additive* redact set;
// the always-stripped headers (Authorization, Cookie, Set-Cookie,
// X-API-Key, Proxy-Authorization, WWW-Authenticate) are stripped
// at the gateway regardless of this field (see ADR-124 §D8).
type CreateMirrorRuleRequest struct {
	SourceDeploymentID string   `json:"source_deployment_id"`
	MirrorDeploymentID string   `json:"mirror_deployment_id"`
	Percent            *int     `json:"percent,omitempty"`
	IncludeBody        bool     `json:"include_body"`
	AllowUnsafeMethods bool     `json:"allow_unsafe_methods"`
	RedactHeaders      []string `json:"redact_headers"`
}

// UpdateMirrorRuleRequest is the body for
// PATCH /v1/apps/{slug}/mirrors/{id} (issue #72 / ADR-125 PR-A2).
// Every field is a pointer so the handler can distinguish "field
// absent" from "field set to zero value" (Percent=0 is legal and
// distinct from "PATCH with no body"). RedactHeaders uses a
// pointer-to-slice so a PATCH with `"redact_headers": []` clears
// the customer's additive list; a PATCH that omits the field
// leaves it untouched.
type UpdateMirrorRuleRequest struct {
	Percent            *int      `json:"percent,omitempty"`
	Enabled            *bool     `json:"enabled,omitempty"`
	IncludeBody        *bool     `json:"include_body,omitempty"`
	AllowUnsafeMethods *bool     `json:"allow_unsafe_methods,omitempty"`
	RedactHeaders      *[]string `json:"redact_headers,omitempty"`
}

// MirrorRuleResponse is the canonical mirror-rule response
// (issue #72 / ADR-125 PR-A2). Returned by POST (201), GET
// (200), PATCH (200), and as a list element under
// MirrorRuleListResponse. Snake-case tags; no `omitempty` on
// response fields (clients can detect absent vs zero via the
// same call). The AlwaysStrippedHeaders field documents the
// always-stripped set so the customer can render a complete
// redaction manifest in their UI without consulting the docs.
type MirrorRuleResponse struct {
	ID                    string    `json:"id"`
	AccountID             string    `json:"account_id"`
	AppID                 string    `json:"app_id"`
	SourceDeploymentID    string    `json:"source_deployment_id"`
	MirrorDeploymentID    string    `json:"mirror_deployment_id"`
	Percent               int       `json:"percent"`
	Enabled               bool      `json:"enabled"`
	IncludeBody           bool      `json:"include_body"`
	AllowUnsafeMethods    bool      `json:"allow_unsafe_methods"`
	RedactHeaders         []string  `json:"redact_headers"`
	AlwaysStrippedHeaders []string  `json:"always_stripped_headers"`
	CreatedAt             time.Time `json:"created_at"`
	UpdatedAt             time.Time `json:"updated_at"`
}

// MirrorRuleListResponse wraps GET /v1/apps/{slug}/mirrors
// (issue #72 / ADR-125 PR-A2). Count is informational — the
// store's ListMirrorRules returns at most Limits.MirrorTargetsPerApp
// rows (1-3), so no pagination cursor is needed in A2. If A3's
// multi-target mirror follow-on widens the cap, this struct
// gets a NextCursor field with the standard Opaque-string
// envelope.
type MirrorRuleListResponse struct {
	Rules []MirrorRuleResponse `json:"rules"`
	Count int                  `json:"count"`
}

// MirrorSummaryResponse is the body of
// GET /v1/apps/{slug}/mirrors/{id}/summary?window={1h|24h|7d}
// (issue #72 / ADR-125 PR-A2). All counts are pre-aggregated
// server-side via SQL aggregates (COUNT / SUM / p99_cont) — the
// client never iterates the ledger. MeanLatencyDiffMs /
// P99LatencyDiffMs are *signed* (mirror_ms − source_ms; positive
// = mirror is slower). CrashCount counts missing or 5xx responses
// after admission; scheduler admission failures are incomplete
// comparisons and are exposed through their own reason counts.
// WindowSeconds is the parsed window in seconds so the CLI can
// render "last 1h" without parsing the query string.
type MirrorSummaryResponse struct {
	TotalInvocations                int64   `json:"total_invocations"`
	ChangedResponseCount            int64   `json:"changed_response_count"`
	ChangedResponsePct              float64 `json:"changed_response_percent"`
	StatusDiffCount                 int64   `json:"status_diff_count"`
	SchemaDiffCount                 int64   `json:"schema_diff_count"`
	BodyDiffCount                   int64   `json:"body_diff_count"`
	MeanLatencyDiffMs               int64   `json:"mean_latency_diff_ms"`
	P99LatencyDiffMs                int64   `json:"p99_latency_diff_ms"`
	CrashCount                      int64   `json:"crash_count"`
	IncompleteComparisonCount       int64   `json:"incomplete_comparison_count"`
	SchedulerAdmissionTimeoutCount  int64   `json:"scheduler_admission_timeout_count"`
	SchedulerAdmissionRejectedCount int64   `json:"scheduler_admission_rejected_count"`
	SchedulerAdmissionErrorCount    int64   `json:"scheduler_admission_error_count"`
	WindowSeconds                   int     `json:"window_seconds"`
}

// MirrorReplayBatchRequest is an explicitly sanitized historical request
// corpus submitted for replay against one mirror rule. Gregale does not retain
// raw production payloads implicitly; callers export and sanitize their corpus
// before submitting this bounded batch.
type MirrorReplayBatchRequest struct {
	Requests           []MirrorReplayRequestItem `json:"requests"`
	AllowUnsafeMethods bool                      `json:"allow_unsafe_methods,omitempty"`
}

// MirrorReplayRequestItem is one sanitized request plus optional source-side
// expectations. Body must be valid JSON because durable invocation payloads
// are stored as jsonb. ExpectedBodySHA256 compares responses without storing
// the historical source response.
type MirrorReplayRequestItem struct {
	RequestID          string            `json:"request_id,omitempty"`
	Method             string            `json:"method"`
	Path               string            `json:"path"`
	Headers            map[string]string `json:"headers,omitempty"`
	Body               json.RawMessage   `json:"body,omitempty"`
	ExpectedStatus     int               `json:"expected_status,omitempty"`
	ExpectedLatencyMS  int               `json:"expected_latency_ms,omitempty"`
	ExpectedBodySHA256 string            `json:"expected_body_sha256,omitempty"`
}

// MirrorReplayBatchResponse returns durable invocation handles. Each handle
// can be polled through the existing invocation read surface.
type MirrorReplayBatchResponse struct {
	Queued      int                      `json:"queued"`
	Invocations []MirrorReplayInvocation `json:"invocations"`
}

type MirrorReplayInvocation struct {
	RequestID          string `json:"request_id"`
	MirrorInvocationID string `json:"mirror_invocation_id"`
	Status             string `json:"status"`
}

// MirrorWindowDuration is the parsed window argument for the
// summary endpoint (issue #72 / ADR-125 PR-A2). Three discrete
// values — the customer's "tell me drift over recent traffic"
// question doesn't need a free-form duration; these three cover
// the typical UI surfaces (live dashboard / daily review /
// weekly report).
type MirrorWindowDuration int

const (
	// MirrorWindow1h is the default; aligns with the dashboard's
	// "last hour" panel.
	MirrorWindow1h MirrorWindowDuration = 3600
	// MirrorWindow24h covers a full day; matches the customer-facing
	// "yesterday's drift" report.
	MirrorWindow24h MirrorWindowDuration = 86400
	// MirrorWindow7d covers a rolling week; matches the SLA-style
	// report the customer sends to their own stakeholders.
	MirrorWindow7d MirrorWindowDuration = 604800
)

// errInvalidMirrorWindow is the parse-failure sentinel returned
// by ParseMirrorWindow when the input is anything other than
// "" / "1h" / "24h" / "7d". Unexported because the canonical
// HTTP-shaped surface is the ErrInvalidMirrorWindow constructor
// in errors.go; the sentinel is internal to the parser so a
// future caller in this package can errors.Is on it. Cross-package
// callers should rely on the constructor's code + status, not
// this sentinel.
var errInvalidMirrorWindow = fmt.Errorf("invalid mirror window (must be 1h, 24h, or 7d)")

// ParseMirrorWindow parses a string ("1h" | "24h" | "7d") into the
// typed duration. Empty input falls through to the 1h default.
// Returns the parse-failure sentinel (errors.Is(err,
// errInvalidMirrorWindow) works inside this package; outside,
// use the ErrInvalidMirrorWindow constructor's code field) on
// any other input so the handler can return 422
// invalid_mirror_window.
func ParseMirrorWindow(s string) (MirrorWindowDuration, error) {
	switch s {
	case "", "1h":
		return MirrorWindow1h, nil
	case "24h":
		return MirrorWindow24h, nil
	case "7d":
		return MirrorWindow7d, nil
	}
	return 0, errInvalidMirrorWindow
}

// MirrorSafeMethod reports whether a method is mirrored and replayed without
// the mirror rule's allow_unsafe_methods opt-in: GET, HEAD and OPTIONS. Live
// mirroring, debugger replay and the replay dispatcher share it, so a rule
// that opted out of side effects is never replayed with one.
func MirrorSafeMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

// MirrorAlwaysStrippedHeaders is the set of headers the gateway
// strips from every mirror invocation regardless of the
// customer-supplied RedactHeaders list (issue #72 / ADR-125
// PR-A2 §D8). Authentication-bearing headers stay out of the
// ledger — they would either leak the customer's session into
// their own mirror, or fail JCS canonicalisation on the way in.
// This list is rendered into the MirrorRuleResponse so customers
// can render a "redacted headers" manifest in their UI.
var MirrorAlwaysStrippedHeaders = []string{
	"Authorization",
	"Cookie",
	"Set-Cookie",
	"X-API-Key",
	"Proxy-Authorization",
	"WWW-Authenticate",
}

// RollbackRequest is the body for POST /v1/apps/{slug}/rollback.
//
// All fields are optional. With an empty body the handler falls back to
// "rollback to the most recent superseded deployment" (the pre-G
// behaviour). With TargetDeploymentID set, the handler validates that the
// deployment belongs to this app AND has status='superseded' — both are
// hard requirements; rolling back to a deployment that is already live, or
// that belongs to a different app, is rejected with a typed error rather
// than silently no-op'd.
//
// SAFE-RELEASES-G (issue #976). Forward-compatible with SAFE-RELEASES-C
// (per-deployment URL): the response carries the same deployment_id so
// -C can build a hostname off it without a wire-shape change.
type RollbackRequest struct {
	VerifyLiveTraffic           bool    `json:"verify_live_traffic,omitempty"`
	VerifyLatency               bool    `json:"verify_latency,omitempty"`
	Progressive                 bool    `json:"progressive,omitempty"`
	GuardRegressions            bool    `json:"guard_regressions,omitempty"`
	TrafficWindowSeconds        int32   `json:"traffic_window_seconds,omitempty"`
	UndoOnLiveTrafficFailure    bool    `json:"undo_on_live_traffic_failure,omitempty"`
	UndoOnLatencyFailure        bool    `json:"undo_on_latency_failure,omitempty"`
	UndoOnHealthFailure         bool    `json:"undo_on_health_failure,omitempty"`
	CutoverWithinSeconds        *int32  `json:"cutover_within_seconds,omitempty"`
	VerifyBeforeCutover         bool    `json:"verify_before_cutover,omitempty"`
	Verify                      bool    `json:"verify,omitempty"`
	LastHealthy                 bool    `json:"last_healthy,omitempty"`
	ExpectedCurrentDeploymentID *string `json:"expected_current_deployment_id,omitempty"`
	Reason                      string  `json:"reason,omitempty"`
	// TargetDeploymentID is the UUID of the deployment to promote back
	// to 'live'. Must belong to the same app as the URL slug, and must
	// have status='superseded' (rolling back to the already-current
	// deployment is rejected explicitly). Nil/empty falls back to the
	// most-recent superseded deployment (legacy behaviour).
	TargetDeploymentID *string `json:"target_deployment_id,omitempty"`

	// AlertRuleID (SAFE-RELEASES-OBS PR-D, issue #976 / ADR-122):
	// when set, the handler stamps the deployment_audit row's
	// alert_rule_id column with this UUID so an operator can click
	// through from the audit timeline to /dashboard/alerts/{id} and
	// see which alert rule triggered the auto-rollback. Wire-additive
	// per ADR-016; the field is ignored when nil/empty (legacy
	// operator-driven rollbacks carry no rule attribution). Only
	// privileged in-process callers (ActionDispatcher via meterd)
	// set this; the API does not enforce role because the
	// underlying endpoint already requires MFA + ScopesDeployWrite.
	AlertRuleID *string `json:"alert_rule_id,omitempty"`

	// AcknowledgeReleases confirms the release commands a code rollback
	// crosses (ADR-1448) or a database switch would undo.
	AcknowledgeReleases bool `json:"acknowledge_releases,omitempty"`

	// RestoreDatabases also restores the app's managed PostgreSQL database
	// to before the earliest affected release and switches the app to
	// that copy (ADR-20261023181931). It requires AcknowledgeReleases; the
	// response carries the switch, and the code rollback happens inside it.
	RestoreDatabases bool `json:"restore_databases,omitempty"`
	// RestorePlanHash pins an acknowledged database switch to the reviewed
	// restore. Omit it for a single, explicitly acknowledged request.
	RestorePlanHash *string                     `json:"restore_plan_hash,omitempty"`
	HealthPolicy    *DatabaseSwitchHealthPolicy `json:"health_policy,omitempty"`
	// PromotionAttemptID binds the rollback's post-cutover GET to a retained
	// production failure for the exact guarded deployment pair.
	PromotionAttemptID string `json:"promotion_attempt_id,omitempty"`
	// ComparisonID requires the exact predecessor of an attributed comparison repair failure.
	ComparisonID string `json:"comparison_id,omitempty"`
	// RestoreLastPassing requires the retained production checks to confirm the
	// explicit target as the last passing release for the promotion's GET.
	RestoreLastPassing bool `json:"restore_last_passing,omitempty"`
}

// CapabilityStatus is a customer-visible catalog row with the account's
// current plan entitlement and serving-host readiness resolved into Enabled.
type CapabilityStatus struct {
	Key         string             `json:"key"`
	Name        string             `json:"name"`
	Category    string             `json:"category"`
	Description string             `json:"description"`
	Maturity    CapabilityMaturity `json:"maturity"`
	Plans       []string           `json:"plans"`
	DocsURL     string             `json:"docs_url"`
	Acceptance  string             `json:"acceptance"`
	Enabled     bool               `json:"enabled"`
	// UnavailableReason is a stable code for automation. Both explanation
	// fields are omitted when enabled; older servers may omit them entirely.
	UnavailableReason string `json:"unavailable_reason,omitempty"`
	UnavailableDetail string `json:"unavailable_detail,omitempty"`
}

// CapabilitiesResponse is the account-scoped response from
// GET /v1/capabilities. Enabled is fail-closed for unknown plans.
type CapabilitiesResponse struct {
	// ConditionalParking reports support on the serving control plane; omission means unsupported.
	ConditionalParking bool               `json:"conditional_parking"`
	RegistryVersion    int                `json:"registry_version"`
	Plan               string             `json:"plan"`
	Capabilities       []CapabilityStatus `json:"capabilities"`
	// HiddenCapabilities are the catalog capabilities, internal ones
	// included, whose platform flag is off for this account
	// (ADR-20261023115741). Clients hide their commands and links. Omitted
	// when nothing is hidden, and by servers without the capability gate.
	HiddenCapabilities []string `json:"hidden_capabilities,omitempty"`
}

// AccountAbuseHold is the customer view of an ADR-361 account abuse hold.
type AccountAbuseHold struct {
	Reason string    `json:"reason"`
	HeldAt time.Time `json:"held_at"`
}

// AccountAbuseHoldAction is the operator's audit note for placing or
// releasing an ADR-361 account abuse hold.
type AccountAbuseHoldAction struct {
	Note string `json:"note"`
}

// AccountAbuseHoldActionResponse reports an account's abuse hold after an
// operator action. Changed is false when the action was a no-op.
type AccountAbuseHoldActionResponse struct {
	AccountID string            `json:"account_id"`
	AbuseHold *AccountAbuseHold `json:"abuse_hold"`
	Changed   bool              `json:"changed"`
}

// AccountSandboxCloseAction is an operator's request to close every sandbox
// session of an account. Note (3..500 characters) is kept in the audit log
// only; the account sees a fixed outcome message.
type AccountSandboxCloseAction struct {
	Note string `json:"note"`
}

// AccountSandboxCloseResponse lists the sessions an operator close closed or
// asked agentd to close. A session asked before is not listed again.
type AccountSandboxCloseResponse struct {
	AccountID string   `json:"account_id"`
	Closed    []string `json:"closed"`
}

// AccountResponse is the whoami payload. Limits is the plan's
// quota/limit table (RAM MB, max concurrency, included GB-h,
// deployed-app and developer-environment caps) so the dashboard /account
// page can show both budgets without a second round trip. UsageGBHours
// is the roll-up for the current month (caller-aggregated from
// Store.UsageByHour in apid; included here so the dashboard can
// render the meter in one fetch).
type AccountResponse struct {
	// KeyApp is present only for an app-bound agent principal.
	KeyApp *AppAgentBinding `json:"key_app,omitempty"`
	// AbuseHold is present while the account is on an ADR-361 abuse hold:
	// nothing runs or deploys until an operator releases it.
	AbuseHold     *AccountAbuseHold `json:"abuse_hold,omitempty"`
	ID            string            `json:"id"`
	Email         string            `json:"email"`
	CreatedAt     *time.Time        `json:"created_at,omitempty"`
	EmailVerified bool              `json:"email_verified"`
	// DisplayName is the account's optional human name; omitted when unset.
	DisplayName string `json:"display_name,omitempty"`
	// EmailVerificationGraceEndsAt is present only for unverified password
	// accounts so API and dashboard clients can render the 30-day deadline.
	EmailVerificationGraceEndsAt *time.Time    `json:"email_verification_grace_ends_at,omitempty"`
	Plan                         string        `json:"plan"`
	Status                       string        `json:"status"`
	Limits                       AccountLimits `json:"limits"`
	UsageGBHours                 float64       `json:"usage_gb_hours"`
	AppCount                     int           `json:"app_count"`
	DeveloperAppCount            int           `json:"developer_app_count"`
	GitHubInstall                string        `json:"github_install_id,omitempty"`
	// PlanChangeStatus and RequestedPlan are populated only when a plan
	// change was accepted by the billing provider but is not yet reflected
	// in the local entitlement. Keeping the current Plan in this response
	// makes the confirmation boundary explicit to API and CLI callers.
	PlanChangeStatus string     `json:"plan_change_status,omitempty"`
	RequestedPlan    string     `json:"requested_plan,omitempty"`
	EffectiveAt      *time.Time `json:"effective_at,omitempty"`
	// Billing identity is mutable account metadata used on future
	// provider-issued invoices. Empty values are omitted for backwards
	// compatibility with clients created before billing identity existed.
	BusinessName   string `json:"business_name,omitempty"`
	BillingAddress string `json:"billing_address,omitempty"`
	TaxID          string `json:"tax_id,omitempty"`
	// KeyScopes are the scopes of the API key that authenticated GET
	// /v1/account; absent for a dashboard session (ADR-20261029085359).
	KeyScopes []string `json:"key_scopes,omitempty"`
	// KeyOrg is the shared organization that key acts in; absent for a
	// personal key or a session (ADR-20261101225122).
	KeyOrg *KeyOrg `json:"key_org,omitempty"`
	// KeyProjects are the slugs of the projects that key is limited to;
	// absent for an unlimited key or a session (ADR-20261104085712).
	KeyProjects []string `json:"key_projects,omitempty"`
}

// KeyOrg names the shared organization an API key acts in.
type KeyOrg struct {
	ID   string `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
}

// AccountLimits is the read-only copy of api.Limits that survives
// serialization. Stripped of fields the dashboard doesn't need
// (eg. internal ops); mirror pkg/api/limits.go for the wiring.
type AccountLimits struct {
	Plan                        string        `json:"plan"`
	RAMMB                       int           `json:"ram_mb"`
	VCPU                        int           `json:"vcpu"`
	MaxConcurrency              int           `json:"max_concurrency"`
	DeployedApps                int           `json:"deployed_apps"`
	PreviewApps                 int           `json:"preview_apps"`
	DeploysPerHour              int           `json:"deploys_per_hour"`
	DeveloperApps               int           `json:"developer_apps"`
	IncludedGBHours             int64         `json:"included_gb_hours"`
	AppLayerMaxMB               int           `json:"app_layer_max_mb"`
	EphemeralDiskMaxMB          int           `json:"ephemeral_disk_max_mb"`
	TriggersAllowed             bool          `json:"triggers_allowed"`
	TriggerKinds                []TriggerKind `json:"trigger_kinds"`
	TriggerLimitPerApp          int           `json:"trigger_limit_per_app"`
	TriggerLimitPerAccount      int           `json:"trigger_limit_per_account"`
	TriggerBatchSizeMax         int           `json:"trigger_batch_size_max"`
	TriggerBatchWindowMaxMs     int           `json:"trigger_batch_window_max_ms"`
	TriggerMaxAttemptsMax       int           `json:"trigger_max_attempts_max"`
	TriggerPayloadMaxBytes      int           `json:"trigger_payload_max_bytes"`
	TriggerTLSSkipVerifyAllowed bool          `json:"trigger_tls_skip_verify_allowed"`
}

// AccountOverageCapResponse preserves the saved monthly ceiling in integer cents.
// Nil means no ceiling; zero means no overage is allowed.
type AccountOverageCapResponse struct {
	OverageCapCents *int64 `json:"overage_cap_cents"`
}

// EgressOverageRequest is PUT /v1/account/egress-overage and
// PUT /v1/orgs/{slug}/egress-overage.
type EgressOverageRequest struct {
	// Enabled turns the election on or off. Required.
	Enabled *bool `json:"enabled"`
}

// EgressOverageResponse is the billing subject's egress overage election.
type EgressOverageResponse struct {
	// Enabled is whether the election is on.
	Enabled bool `json:"enabled"`
	// Electable is whether the plan allows the election.
	Electable bool `json:"electable"`
	// EnabledAt is when the election started; it is kept when the election
	// is turned off and on again.
	EnabledAt *time.Time `json:"enabled_at,omitempty"`
	// DisabledAt is when the election was last turned off.
	DisabledAt *time.Time `json:"disabled_at,omitempty"`
	// IncludedGiB is the plan's monthly egress allowance.
	IncludedGiB int64 `json:"included_gib"`
	// Billing is EgressOverageBillingLive or EgressOverageBillingOff.
	Billing string `json:"billing"`
	// PriceMillicentsPerGiB prices egress above the allowance while billing
	// is live.
	PriceMillicentsPerGiB int64 `json:"price_millicents_per_gib,omitempty"`
	// Currency is the price's currency.
	Currency string `json:"currency,omitempty"`
}

// OrgBillingEmailRequest sets the email an organization bills to. The billing
// provider sends this address the organization's invoices and lets it sign in
// to the organization's billing portal (ADR-20261103131742).
type OrgBillingEmailRequest struct {
	BillingEmail string `json:"billing_email"`
}

// OrgBillingEmailResponse reports the email an organization bills to.
type OrgBillingEmailResponse struct {
	BillingEmail string `json:"billing_email"`
}

// AccountRateLimitsResponse reports account-wide rate windows that affect
// customer operations.
type AccountRateLimitsResponse struct {
	Deploys AccountDeployRateLimit `json:"deploys"`
}

// AccountDeployRateLimit is the current fixed one-hour deploy window.
type AccountDeployRateLimit struct {
	Used           int       `json:"used"`
	Limit          int       `json:"limit"`
	Remaining      int       `json:"remaining"`
	WindowResetsAt time.Time `json:"window_resets_at"`
}

// APIKeyResponse is an API key returned to the customer. The plaintext
// appears ONLY on creation (POST /v1/keys, POST /v1/orgs/{slug}/keys)
// and rotation (POST /v1/keys/{id}/rotate,
// POST /v1/orgs/{slug}/keys/{id}/rotate), never on GET — only the
// prefix + label + scopes + last_used_at + id + status are returned
// thereafter. Scopes is the explicit permission set attached to the key
// (e.g. ["admin"], ["apps:read", "deploy:write"]); see ADR-034 rev2.
//
// IAM-5 (issue #189): ExpiresAt is RFC3339; omitted when the key never
// expires (admin keys default to nil expiry). Status is one of "active",
// "grace", "revoked". RevokedAt mirrors ExpiresAt semantics. RotatedFromID
// is the predecessor key's id when this row was minted by rotateKey;
// empty otherwise.
//
// OrgID (issue #190 / IAM-6, PR 6): the org this key was minted against.
// Migration 00127 makes api_keys.org_id NOT NULL so every row carries
// a value — the legacy /v1/keys paths stamp it from the caller's
// personal org, and the org-scoped /v1/orgs/{slug}/keys paths stamp
// it from principal.Membership.OrgID. The field is backwards-compat
// ADD: existing SDK clients ignore unknown fields, and the schema is
// unchanged at the wire level except for the new property.
type APIKeyResponse struct {
	ID            string   `json:"id"`
	OrgID         string   `json:"org_id"`
	Prefix        string   `json:"prefix"` // "fp_live_abc12345…" (first 16 chars)
	Label         string   `json:"label,omitempty"`
	Scopes        []string `json:"scopes"`
	LastUsedAt    string   `json:"last_used_at,omitempty"`
	CreatedAt     string   `json:"created_at"`
	ExpiresAt     string   `json:"expires_at,omitempty"`
	Status        string   `json:"status,omitempty"`          // "active"|"grace"|"revoked"
	RevokedAt     string   `json:"revoked_at,omitempty"`      // RFC3339
	RotatedFromID string   `json:"rotated_from_id,omitempty"` // predecessor key id
	// Role is the organization role an organization-owned key acts with;
	// absent on personal keys (ADR-20261129100000).
	Role string `json:"role,omitempty"`
	// Plaintext appears ONLY on the create + rotate responses, never persisted.
	Plaintext string `json:"plaintext,omitempty"`
	// Projects are the slugs of the projects an agent key is limited to;
	// absent for an unlimited key (ADR-20261104085712).
	Projects []string `json:"projects,omitempty"`
	// ApprovalCategories are the kinds of action a person must approve for
	// an agent key, when it chose them (ADR-20261104140058).
	ApprovalCategories *[]string `json:"approval_categories,omitempty"`
}

// DeployTokenResponse is the redacted representation of a per-app CI
// credential. Plaintext is populated only on create/rotate responses.
type DeployTokenResponse struct {
	ID            string   `json:"id"`
	AppID         string   `json:"app_id"`
	Prefix        string   `json:"prefix"`
	Label         string   `json:"label,omitempty"`
	Scopes        []string `json:"scopes"`
	Status        string   `json:"status"`
	CreatedAt     string   `json:"created_at"`
	ExpiresAt     string   `json:"expires_at"`
	LastUsedAt    string   `json:"last_used_at,omitempty"`
	RevokedAt     string   `json:"revoked_at,omitempty"`
	RotatedFromID string   `json:"rotated_from_id,omitempty"`
	Plaintext     string   `json:"plaintext,omitempty"`
}

// ListDeployTokensResponse is the body of GET
// /v1/apps/{slug}/deploy-tokens. Plaintexts are never included in this
// response; callers receive them only from create and rotate operations.
type ListDeployTokensResponse struct {
	Tokens []DeployTokenResponse `json:"tokens"`
}

// CreateDeployTokenRequest controls a per-app deploy token mint. Scopes are
// deploy:write unless Agent selects the narrow app-agent scope vocabulary.
// ExpiresAt is optional and defaults to 90 days.
type CreateDeployTokenRequest struct {
	Agent     bool     `json:"agent,omitempty"`
	Scopes    []string `json:"scopes,omitempty"`
	Label     string   `json:"label,omitempty"`
	ExpiresAt string   `json:"expires_at,omitempty"`
}

// AppAgentBinding pins the credential's immutable app identity.
type AppAgentBinding struct {
	ID   string `json:"id"`
	Slug string `json:"slug"`
}

// RotateDeployTokenRequest mirrors CreateDeployTokenRequest. An empty label
// inherits the predecessor's label; an empty expiry uses the default lifetime.
type RotateDeployTokenRequest struct {
	Label     string `json:"label,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

type RotateDeployTokenResponse struct {
	Token           DeployTokenResponse `json:"token"`
	TokenPlaintext  string              `json:"token_plaintext"`
	OldTokenID      string              `json:"old_token_id"`
	OldTokenExpires string              `json:"old_token_expires_at,omitempty"`
}

// RotateKeyResponse is the body of POST /v1/keys/{id}/rotate
// (issue #189 / IAM-5). Key is the new key (status='active'); Key is
// the loader-facing shape (id, prefix, label, scopes, status). The
// KeyPlaintext is returned exactly once; the old plaintext is
// NEVER returned (only the hash is stored). OldKeyExpiresAt is the
// grace deadline applied to the old key — the customer's CI rotates
// over by then. OldKeyID is the predecessor's id (matches Key.RotatedFromID).
type RotateKeyResponse struct {
	Key             APIKeyResponse `json:"key"`
	KeyPlaintext    string         `json:"key_plaintext"`
	OldKeyID        string         `json:"old_key_id"`
	OldKeyExpiresAt string         `json:"old_key_expires_at"` // RFC3339
}

// SetGraceWindowRequest is the body of
// PATCH /v1/account/keys/grace_window_days (issue #189 / IAM-5).
// Days is the per-account override for the rotation grace window
// (issue #189 / IAM-5). Days < 0 is rejected; Days == 0 means
// "atomic rotation" (no grace); a positive value is the number of
// days the old key remains usable after the new one is minted.
// Omit (or pass null) to clear the override and fall back to the
// plan default (api.DefaultAPIKeyGraceWindowDays = 7).
type SetGraceWindowRequest struct {
	Days *int `json:"days"`
}

// GraceWindowResponse is the body of GET /v1/account/keys/grace_window_days
// (issue #189 / IAM-5). Days is the per-account override; null when
// the account has no override (PlanDefault wins). PlanDefault is the
// plan-level default the rotation handler uses when the row is null
// — surfaced here so the dashboard can render "Plan default: 7 days"
// next to the override field.
type GraceWindowResponse struct {
	Days        *int `json:"days"`
	PlanDefault int  `json:"plan_default"`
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
	// Projects limits an agent key to these projects' apps, by slug
	// (ADR-20261104085712).
	Projects []string `json:"projects,omitempty"`
	// ApprovalCategories are the kinds of action an agent key must have a
	// person approve; absent for every kind, empty for none
	// (ADR-20261104140058).
	ApprovalCategories *[]string `json:"approval_categories,omitempty"`
	// ExpiresInS shortens the key's lifetime to this many seconds
	// (MinAPIKeyRequestedLifetime up to the default lifetime); 0 keeps
	// the default (prod hunt 2026-12-05: a throwaway test key lived a
	// year). An older apid ignores it.
	ExpiresInS int64 `json:"expires_in_s,omitempty"`
}

// CreateOrgAPIKeyRequest is the body of POST /v1/orgs/{slug}/keys
// (issue #190 / IAM-6, PR 6). Mirrors CreateKeyRequest's shape so
// the SDK + dashboard can swap one request body for the other via
// the active-org hint. The handler validates Scopes against the
// same closed vocabulary (admin, apps:read, deploy:write,
// secrets:read, secrets:write, usage:read) — the only difference
// from CreateKeyRequest is the explicit org binding (so the
// developer role cannot silently escalate to a contractor key in
// another org via the admin-scope default).
type CreateOrgAPIKeyRequest struct {
	Label  string   `json:"label,omitempty"`
	Scopes []string `json:"scopes,omitempty"`
	// Role is the organization role the key acts with: admin, developer,
	// viewer or billing. Absent means the creator's role, an owner's as
	// admin (ADR-20261129100000).
	Role string `json:"role,omitempty"`
	// Projects limits an agent key to these projects' apps, by slug
	// (ADR-20261104085712).
	Projects []string `json:"projects,omitempty"`
	// ApprovalCategories: as CreateKeyRequest's; the organization's floor
	// applies on top (ADR-20261104140058).
	ApprovalCategories *[]string `json:"approval_categories,omitempty"`
}

// ListOrgAPIKeysResponse is the body of GET /v1/orgs/{slug}/keys
// (PR 6). Keys is sorted by created_at desc to match the legacy
// ListAPIKeys response ordering. The handler filters out revoked
// rows so the dashboard's "active deploy keys" view only counts
// keys the customer can still sign with — the "show revoked"
// toggle lives at the dashboard side, not here.
type ListOrgAPIKeysResponse struct {
	Keys []APIKeyResponse `json:"keys"`
}

// RotateOrgAPIKeyRequest is the body of
// POST /v1/orgs/{slug}/keys/{id}/rotate (PR 6). Label is the new
// label; empty means "inherit the old label" (the canonical
// handler shape, mirrors LegacyRotateKey). The org binding is
// inherited from the predecessor — rotation is org-local, never
// re-bound.
type RotateOrgAPIKeyRequest struct {
	Label string `json:"label,omitempty"`
	// GraceWindowDays overrides, for this rotation only, how many days the
	// old key keeps working (0 revokes it at once). Omitted uses the
	// account setting or the plan default.
	GraceWindowDays *int `json:"grace_window_days,omitempty"`
}

// RotateKeyRequest is the optional body of POST /v1/keys/{id}/rotate.
// GraceWindowDays overrides, for this rotation only, how many days the old
// key keeps working; 0 revokes it at once, which is what to do with a key
// that leaked. Omitted uses the account setting or the plan default.
type RotateKeyRequest struct {
	GraceWindowDays *int `json:"grace_window_days,omitempty"`
}

// RotateOrgAPIKeyResponse is the body of
// POST /v1/orgs/{slug}/keys/{id}/rotate (PR 6). Same shape as
// RotateKeyResponse with org_id stamped on the new Key. The
// handler returns the legacy `key.rotated` + the new
// `api_key.rotated` audit events for one release cycle (PR 9
// drops the legacy event).
type RotateOrgAPIKeyResponse struct {
	Key             APIKeyResponse `json:"key"`
	KeyPlaintext    string         `json:"key_plaintext"`
	OldKeyID        string         `json:"old_key_id"`
	OldKeyExpiresAt string         `json:"old_key_expires_at"` // RFC3339
}

// CustomDomainResponse is a custom domain's wire shape. VerifiedAt is the
// zero time on unverified rows; the verifier goroutine polls DNS and updates
// it (spec §7).
//
// Issue #961 / Mega-A PR-3 additions: `Default` (true when this domain is the
// app's default), `CertNotAfter` (RFC3339 UTC string, populated on verified
// domains with an issued cert), and `CertSANs` (the cert's DNSNames subject
// alt names, useful for the `gregale domains show` listing). All three
// fields are omitempty so pre-PR-3 clients see bit-identical payloads.
type CustomDomainResponse struct {
	// Readiness keeps DNS ownership, routing, and HTTPS readiness independent.
	Readiness               *DomainReadiness    `json:"readiness,omitempty"`
	VerificationNextCheckAt string              `json:"verification_next_check_at,omitempty"`
	VerificationAttempts    int                 `json:"verification_attempts,omitempty"`
	CertRetryAt             string              `json:"cert_retry_at,omitempty"`
	Checks                  []DomainDoctorCheck `json:"checks,omitempty"`
	// VerificationExpiresAt is the hard deadline for an unverified claim.
	// Expired claims require a fresh create request and a new TXT proof.
	VerificationExpiresAt string   `json:"verification_expires_at,omitempty"`
	VerificationExpired   bool     `json:"verification_expired,omitempty"`
	Domain                string   `json:"domain"`
	AppID                 string   `json:"app_id"`
	Environment           string   `json:"environment,omitempty"`
	ChallengeToken        string   `json:"challenge_token,omitempty"`
	Verified              bool     `json:"verified"`
	VerifiedAt            string   `json:"verified_at,omitempty"`
	TXTRecord             string   `json:"txt_record,omitempty"` // convenience for the customer
	Default               bool     `json:"default,omitempty"`    // true when this domain is the app's default (issue #961 / Mega-A PR-3)
	CertNotAfter          string   `json:"cert_not_after,omitempty"`
	CertSANs              []string `json:"cert_sans,omitempty"`
	// Durable legacy custom-domain TLS state (issue #1397 / F1). These
	// fields are populated by the DNS/cert poller and remain available when
	// the live cert endpoint is temporarily unreachable.
	CertExpiresAt    string `json:"cert_expires_at,omitempty"`
	CertLastError    string `json:"cert_last_error,omitempty"`
	DNSLastCheckedAt string `json:"dns_last_checked_at,omitempty"`
	// CertStatus is the durable TLS lifecycle (pending, issued, renewing,
	// failed, or dns_drifted). The per-domain show endpoint may temporarily override it with
	// a live "dial_failed:<reason>" probe result; list/status remain durable.
	CertStatus string `json:"cert_status,omitempty"`
	// DNSRecords lists the records the customer publishes (ADR-520): the
	// TXT ownership proof and where to route traffic.
	DNSRecords []DNSRecordInstruction `json:"dns_records,omitempty"`
}

// CustomDomainHostsResponse is a wildcard custom domain's host allowlist
// (ADR-520 amendment 2), the body of GET and PUT
// /v1/domains/{domain}/hosts. Names are the parts of hosts before the
// wildcard's suffix (`eu.shop` for eu.shop.example.com under
// *.example.com). Restricted is false when no allowlist is set: every name
// below the wildcard may hold a certificate.
type CustomDomainHostsResponse struct {
	Domain     string   `json:"domain"`
	Names      []string `json:"names"`
	Restricted bool     `json:"restricted"`
}

// SetCustomDomainHostsRequest replaces a wildcard custom domain's host
// allowlist (PUT /v1/domains/{domain}/hosts). A name may also be given as
// the full host. It must name at least one host; DELETE clears the list.
type SetCustomDomainHostsRequest struct {
	Names []string `json:"names"`
}

// DNS record purposes for DNSRecordInstruction.Purpose.
const (
	DNSRecordPurposeVerification = "verification"
	DNSRecordPurposeRouting      = "routing"
)

// DNSRecordInstruction is one DNS record a customer publishes for a custom
// domain. Alternative marks an A/AAAA routing record that replaces the CNAME
// where a CNAME is not allowed, such as at a zone apex.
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
// `GET /v1/domains/{domain}/doctor`. The 5-line shape mirrors
// the Render-style custom-domain check: dns_record_found,
// points_to_gregale, tls_certificate, caa_permits,
// ipv6_conflict. Each check carries its own status +
// remediation so the CLI can render "Set CNAME ... → ..." in
// the failure path.
//
// Stale=true means the cached observation row is older than
// FAAS_DOMAIN_DOCTOR_TTL_SECONDS (default 300) — the
// response is still 200, but the customer should re-poll.
// Healthy is a coarse summary (all checks ok OR na); the
// per-check Status is the source of truth.
//
// Check names use stable tokens (snake_case) so the CLI
// can grep / filter by name without parsing the human
// Detail field.
type DomainDoctorReport struct {
	Domain     string              `json:"domain"`
	AppID      string              `json:"app_id"`
	Stale      bool                `json:"stale,omitempty"`
	ObservedAt string              `json:"observed_at"` // RFC3339 UTC
	Healthy    bool                `json:"healthy"`
	Checks     []DomainDoctorCheck `json:"checks"`
}

// DomainDoctorCheck is one row of the doctor report.
// Remediation is the exact record to change when Status
// is "fail"; it's the load-bearing field for the
// activation drop-off. Observed carries the raw observed
// value (e.g. the actual CNAME target or the observed
// AAAA) so the customer can confirm their DNS state
// without leaving the CLI.
type DomainDoctorCheck struct {
	Name        string `json:"name"`                  // stable token: dns_record | points_to_gregale | tls_certificate | caa_permits | ipv6_conflict
	Status      string `json:"status"`                // ok | fail | pending | na
	Detail      string `json:"detail"`                // human-readable
	Observed    string `json:"observed,omitempty"`    // raw observed value
	Remediation string `json:"remediation,omitempty"` // exact record to change
	CheckedAt   string `json:"checked_at,omitempty"`  // RFC3339 UTC
}

// TenantSurfaceResponse is a tenant surface's wire shape (ADR-100 /
// issue #879). Hostnames carries the full list (verified +
// unverified) so the dashboard + CLI can render a single
// round-trip; TXTRecord is the convenience field the customer
// publishes at _faas-verify.<hostname>. Status / CertState mirror
// the state machine values (pending/active/suspended/deleted,
// none/pending/issued/failed) verbatim.
type TenantSurfaceResponse struct {
	ID                      string                   `json:"id"`
	AccountID               string                   `json:"account_id"`
	AppID                   string                   `json:"app_id"`
	Name                    string                   `json:"name"`
	CertKind                string                   `json:"cert_kind"`
	Status                  string                   `json:"status"`
	CertState               string                   `json:"cert_state"`
	CertNotAfter            string                   `json:"cert_not_after,omitempty"`
	CertLastError           string                   `json:"cert_last_error,omitempty"`
	CreatedAt               string                   `json:"created_at"`
	UpdatedAt               string                   `json:"updated_at"`
	Hostnames               []TenantHostnameResponse `json:"hostnames"`
	ManagedByPlatformTenant bool                     `json:"managed_by_platform_tenant,omitempty"`
}

// TenantHostnameResponse is a hostname within a surface. Mirror
// shape of the unverified/verified columns on tenant_hostnames
// (post-PR-C the verifier flips Verified + VerifiedAt; v1
// surfaces the column shape now so the API contract doesn't shift
// when verification lands).
type TenantHostnameResponse struct {
	Hostname                string `json:"hostname"`
	ChallengeToken          string `json:"challenge_token,omitempty"`
	Verified                bool   `json:"verified"`
	VerifiedAt              string `json:"verified_at,omitempty"`
	LastError               string `json:"last_error,omitempty"`
	TXTRecord               string `json:"txt_record,omitempty"` // convenience
	ManagedByPlatformTenant bool   `json:"managed_by_platform_tenant,omitempty"`
}

// CreateTenantSurfaceRequest creates a tenant surface (one app, one
// cert, N hostnames). Hostnames is the seed list (can be empty
// initially; the customer POSTs additional hostnames via
// /v1/apps/{slug}/tenant-surfaces/{id}/hostnames). CertKind is
// optional and defaults to "per_host_san" when empty.
type CreateTenantSurfaceRequest struct {
	AppID     string   `json:"app_id"`
	Name      string   `json:"name"`
	CertKind  string   `json:"cert_kind,omitempty"`
	Hostnames []string `json:"hostnames,omitempty"`
}

// ListTenantSurfacesResponse paginates a /v1/apps/{slug}/tenant-surfaces
// listing. We use a flat array (no cursor) because the per-app
// dataset is bounded by the surface quota (Pro 5 / Scale 25 today);
// dashboards want the whole list to render a single component.
type ListTenantSurfacesResponse struct {
	Surfaces []TenantSurfaceResponse `json:"surfaces"`
}

// AddTenantHostnameRequest appends a hostname to an existing
// surface. Hostname is required and must be a unique FQDN
// (lowercase, RFC 1035 compliant); the store enforces the global
// UQ on tenant_hostnames.hostname.
type AddTenantHostnameRequest struct {
	Hostname string `json:"hostname"`
}

// CronResponse mirrors the crons table. Kind selects either an HTTP path or a
// deployment-attached command. Timezone and SkipIfRunning expose scheduling
// controls; LastFiredAt is the most recent fire stamp written by schedd.
type CronResponse struct {
	SchedulePolicy      *workpolicy.SchedulePolicy `json:"schedule_policy,omitempty"`
	FailureRules        *workpolicy.FailureRules   `json:"failure_rules,omitempty"`
	ID                  string                     `json:"id"`
	AppID               string                     `json:"app_id"`
	Kind                string                     `json:"kind"`
	Schedule            string                     `json:"schedule"`
	Path                string                     `json:"path,omitempty"`
	Command             []string                   `json:"command,omitempty"`
	CommandShell        bool                       `json:"command_shell,omitempty"`
	TimeoutSeconds      int                        `json:"timeout_seconds,omitempty"`
	MaxOutputBytes      int                        `json:"max_output_bytes,omitempty"`
	RetryMax            int                        `json:"retry_max,omitempty"`
	RetryBackoffSeconds int                        `json:"retry_backoff_seconds,omitempty"`
	Enabled             bool                       `json:"enabled"`
	SuspendedReason     string                     `json:"suspended_reason,omitempty"`
	Timezone            string                     `json:"timezone"`
	SkipIfRunning       bool                       `json:"skip_if_running"`
	CreatedAt           string                     `json:"created_at"`
	LastFiredAt         string                     `json:"last_fired_at,omitempty"`
	// Environment is the project environment the cron runs in; omitted for
	// the app's production environment (ADR-20261104120000).
	Environment string `json:"environment,omitempty"`
	// ClonePaused marks a cron a full environment clone copied disabled
	// although the source ran it; resuming the environment's automation
	// enables it (ADR-20261104120000).
	ClonePaused bool `json:"clone_paused,omitempty"`
	// Labels are the cron's key/value labels (ADR-20261031100025), on its
	// list and read while the resource-labels capability is on for the
	// caller. Labels are not secret.
	Labels map[string]string `json:"labels,omitempty"`
}

// ResumeEnvironmentAutomationResponse reports the automation a resume
// enabled in one project environment: the crons a full clone copied paused
// that the source ran (ADR-20261104120000). A cron the source had disabled,
// or one already enabled or disabled since, is left as it is.
type ResumeEnvironmentAutomationResponse struct {
	Environment  string   `json:"environment"`
	CronsResumed int      `json:"crons_resumed"`
	CronIDs      []string `json:"cron_ids"`
	// EventSubscriptionsResumed and EventSubscriptionIDs are the event
	// subscriptions the call enabled (ADR-20261104120000 amendment
	// 2026-11-14).
	EventSubscriptionsResumed int      `json:"event_subscriptions_resumed"`
	EventSubscriptionIDs      []string `json:"event_subscription_ids"`
	// BucketNotificationsResumed and BucketIDs are the buckets whose copied
	// notification rules the call resumed (ADR-20261104120000 amendment
	// 2026-11-16).
	BucketNotificationsResumed int      `json:"bucket_notifications_resumed"`
	BucketIDs                  []string `json:"bucket_ids"`
}

// CreateCronRequest creates either a scheduled HTTP request or a
// deployment-attached command schedule. Command and Path are mutually
// exclusive; omitting both keeps the HTTP default path of "/".
type CreateCronRequest struct {
	SchedulePolicy      *workpolicy.SchedulePolicy `json:"schedule_policy,omitempty"`
	FailureRules        *workpolicy.FailureRules   `json:"failure_rules,omitempty"`
	AppID               string                     `json:"app_id"`
	Schedule            string                     `json:"schedule"`
	Path                string                     `json:"path,omitempty"`
	Command             []string                   `json:"command,omitempty"`
	CommandShell        bool                       `json:"command_shell,omitempty"`
	TimeoutSeconds      int                        `json:"timeout_seconds,omitempty"`
	MaxOutputBytes      int                        `json:"max_output_bytes,omitempty"`
	RetryMax            int                        `json:"retry_max,omitempty"`
	RetryBackoffSeconds int                        `json:"retry_backoff_seconds,omitempty"`
	Enabled             *bool                      `json:"enabled,omitempty"`
	Timezone            string                     `json:"timezone,omitempty"`
	SkipIfRunning       *bool                      `json:"skip_if_running,omitempty"`
	// Environment names the project environment the cron runs in; omitted
	// or "production" is the app's production environment. A cron's
	// environment never changes (ADR-20261104120000).
	Environment string `json:"environment,omitempty"`
}

// UpdateCronRequest is a partial update.
type UpdateCronRequest struct {
	SchedulePolicy      *workpolicy.SchedulePolicy `json:"schedule_policy,omitempty"`
	FailureRules        *workpolicy.FailureRules   `json:"failure_rules,omitempty"`
	Schedule            *string                    `json:"schedule,omitempty"`
	Path                *string                    `json:"path,omitempty"`
	Enabled             *bool                      `json:"enabled,omitempty"`
	Timezone            *string                    `json:"timezone,omitempty"`
	SkipIfRunning       *bool                      `json:"skip_if_running,omitempty"`
	RetryMax            *int                       `json:"retry_max,omitempty"`
	RetryBackoffSeconds *int                       `json:"retry_backoff_seconds,omitempty"`
	// ClearSchedulePolicy and ClearFailureRules remove the cron's schedule
	// policy or failure rules; an omitted schedule_policy or failure_rules
	// leaves them as they are. Each refuses the matching field in the same
	// request.
	ClearSchedulePolicy bool `json:"clear_schedule_policy,omitempty"`
	ClearFailureRules   bool `json:"clear_failure_rules,omitempty"`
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
	// Resident reports whether the row currently holds host memory. Historical
	// parked/stopped/failed rows return false when explicitly requested.
	Resident  bool                  `json:"resident"`
	Resources *AppInstanceResources `json:"resources,omitempty"`
	// WakeID is the per-wake stable identifier minted by schedd at
	// CreateInstance time (UUIDv7). Distinct from `id` (the row PK):
	// one row can carry many WakeIDs over its lifetime as the app is
	// parked and re-woken. Surfaced on `faas ps` and the dashboard
	// detail page so operators can correlate the request that woke
	// the app against gateway logs and slog entries (which also
	// carry this field).
	WakeID string `json:"wake_id,omitempty"`
	// MinInstancesTarget (issue #557 / ADR-071) is the parent app's
	// effective min_instances at the time this instance was admitted.
	// Populated by apid's list-instances handler via
	// state.App.EffectiveMinInstances() (max of apps.min_instances
	// + ScalingPolicy.MinInstances). Zero is omitted — it means
	// "customer never opted into a floor". A pointer would surface
	// the difference between 0 and unset; the JSON contract uses
	// omitempty so absent and 0 are indistinguishable to clients.
	MinInstancesTarget int `json:"min_instances_target,omitempty"`
}

// MCPInstanceHealthProbeResponse carries the bounded /healthz result from one
// platform-selected instance. InstanceID, DeploymentID, and AppID are stamped
// by the platform after it validates the requested target; they are not read
// from workload-controlled response fields.
type MCPInstanceHealthProbeResponse struct {
	AppID              string `json:"app_id"`
	DeploymentID       string `json:"deployment_id"`
	InstanceID         string `json:"instance_id"`
	HTTPStatus         int    `json:"http_status"`
	HealthBody         string `json:"health_body"`
	HealthBodyTooLarge bool   `json:"health_body_too_large,omitempty"`
}

// MCPProbeRPCRequest is the read-only JSON-RPC envelope accepted by an instance
// protocol probe. IDs may be strings or numbers and are omitted for notifications.
type MCPProbeRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// MCPInstanceProtocolProbeRequest carries one bounded, read-only JSON-RPC
// request to a fixed endpoint on one platform-selected running instance.
type MCPInstanceProtocolProbeRequest struct {
	Host            string          `json:"host"`
	Endpoint        string          `json:"endpoint"`
	ProtocolVersion string          `json:"protocol_version"`
	RPCRequest      json.RawMessage `json:"rpc_request"`
}

// MCPInstanceProtocolProbeResponse carries one direct MCP HTTP response with
// platform-stamped identity. Only protocol headers needed by stateless MCP
// clients are forwarded; workload headers cannot replace the identity fields.
type MCPInstanceProtocolProbeResponse struct {
	AppID            string `json:"app_id"`
	DeploymentID     string `json:"deployment_id"`
	InstanceID       string `json:"instance_id"`
	HTTPStatus       int    `json:"http_status"`
	ContentType      string `json:"content_type,omitempty"`
	ProtocolVersion  string `json:"protocol_version,omitempty"`
	SessionID        string `json:"session_id,omitempty"`
	SessionIDPresent bool   `json:"session_id_present,omitempty"`
	Body             string `json:"body"`
	BodyTooLarge     bool   `json:"body_too_large,omitempty"`
}

// ListInstancesResponse is the page shape for GET /v1/instances
// (issue #393). Cursor is the instances.id UUIDv7 — the handler
// emits the last row's id as NextBefore when len(Instances) == limit,
// so the caller can pass it back unchanged as ?before=<id> on the
// next request. Empty NextBefore means the page is the end. An
// account with zero live instances returns 200 with an empty
// `instances` array — never 404.
type ListInstancesResponse struct {
	Instances  []InstanceResponse `json:"instances"`
	NextBefore string             `json:"next_before,omitempty"`
}

// UsageResponse is one app's monthly usage slice (spec §10).
//
// CPUUsageUsec is the cumulative host cgroup CPU-µs this app
// consumed during the month (issue #279 / PR-B). Measurement
// only — billing is on plan RAM (spec §4.7). Exposed as
// cpu_usec (integer) so the dashboard can compute hours lazily
// without an integer→float→integer round trip; the SDK exposes
// both the raw integer and the derived CPUHours getter.
type UsageResponse struct {
	AppID string `json:"app_id"`
	// AppSlug names the app, including one deleted since (prod hunt r115:
	// deleted apps printed as bare UUIDs, so their GB-h could not be
	// reconciled). Empty when the app row is gone.
	AppSlug string `json:"app_slug,omitempty"`
	// Kind is sandbox when the row is a sandbox session's running time
	// (ADR-20261214155209 amendment 1) and AppID is the session's id;
	// empty for apps and every other row.
	Kind      string `json:"kind,omitempty"`
	MBSeconds int64  `json:"mb_seconds"`
	Requests  int64  `json:"requests"`
	// IncludedGBHours is the included quota for the account's plan at the
	// requested month; the CLI computes the overage from this and the rows.
	IncludedGBHours int64 `json:"included_gb_hours"`
	// CPUUsageUsec is the per-app monthly CPU-µs — informational
	// only (issue #279 / PR-B). 0 when no meterd sample has
	// accumulated yet (boot, or the schedd reader has no row for
	// this app).
	CPUUsageUsec int64 `json:"cpu_usec"`
	// TXBytes (ADR-046, step 10) is the per-app monthly
	// HTTP-response byte delta — informational only. Source:
	// gateway statusRecorder.Bytes → meterd SampleAndRoll →
	// usage_minutes.tx_bytes. Not billed (ADR-046 §6); the
	// gateway-side producer. 0 when no meterd sample has
	// accumulated yet.
	TXBytes int64 `json:"tx_bytes"`
	// NetTxBytes (ADR-046, step 10) is the per-app monthly
	// byte delta on root-side vethHost.rx_bytes —
	// informational only. Source: vmmd netstats.Cache →
	// schedd instancestats.Poller → schedd
	// ListInstanceStats → meterd SampleAndRoll →
	// usage_minutes.net_tx_bytes. Not billed (ADR-046 §6).
	// 0 when no meterd sample has accumulated yet.
	NetTxBytes int64 `json:"net_tx_bytes"`
	// NetRxBytes (ADR-048) is the per-app monthly byte
	// delta on root-side vethHost.tx_bytes — mirror of
	// NetTxBytes on the ingress direction (root → guest).
	// Source: vmmd netstats.Cache TX path → schedd
	// instancestats.Poller → meterd SampleAndRoll →
	// usage_minutes.net_rx_bytes. Informational only —
	// not billed (ADR-048 §5). 0 when no meterd sample has
	// accumulated yet.
	NetRxBytes int64 `json:"net_rx_bytes"`
	// ColdBootCount (ADR-048) is the per-app monthly
	// count of customer requests whose authoritative wake outcome
	// was WAKE_COLD_BOOT. Source: gatewayd's minute-bucketed
	// usage stream → meterd SampleAndRoll → usage_minutes.
	// cold_boot_count. Informational only — not billed.
	// 0 when no meterd sample has accumulated yet.
	ColdBootCount int64 `json:"cold_boots"`
}

// CPUHours returns CPUUsageUsec converted to CPU-hours. 1 hour
// = 3.6e9 µs. Convenience getter for the SDK and the CLI; the
// dashboard can compute the same value with `pkg/meter.CPUHours`.
func (u UsageResponse) CPUHours() float64 {
	return float64(u.CPUUsageUsec) / 3.6e9
}

// TotalEgressGB returns the canonical NetTxBytes interface counter converted
// to GB (1 GB = 1024^3 bytes). TXBytes is a diagnostic HTTP-payload subset of
// NetTxBytes and MUST NOT be added or the same response traffic is counted
// twice.
//
// IMPORTANT (ADR-046, PR-414 I5): the value INCLUDES Ethernet
// framing (~14 + 20 bytes per packet) because net_tx_bytes
// reads the kernel `/sys/class/net/<vethHost>/statistics/rx_bytes`
// counter — interface bytes, not IP-payload bytes. A 1 GB HTTP
// workload can show as ~1.2-1.5 GB on this counter. The two
// columns are exposed separately so callers can distinguish
// gateway response bytes (HTTP only, exact) from netns tap0
// egress (HTTP + 80/443/53 + DNS, includes framing).
//
// For HTTP-payload-only bytes, callers should use TXBytes
// directly (do not divide by 1 GiB and call it "egress GB").
// The future billing PR will pick the unit; this convenience
// getter exists so the SDK and the CLI have a single canonical egress surface.
//
// Convention:
//   - TotalEgressGB = interface bytes, includes framing.
//   - TXBytes = HTTP response bytes, exact.
//   - NetTxBytes = interface bytes on root-side vethHost.rx_bytes.
func (u UsageResponse) TotalEgressGB() float64 {
	return float64(u.NetTxBytes) / (1024 * 1024 * 1024)
}

// DeploymentListResponse is the page shape for GET /v1/deployments and
// GET /v1/apps/{slug}/deployments.
// Prefer NextCursor for (created_at, id) descending order. NextBefore
// remains a bare RFC3339Nano timestamp for older clients.
type DeploymentListResponse struct {
	FiltersApplied                       bool                 `json:"filters_applied,omitempty"`
	Items                                []DeploymentResponse `json:"items"`
	NextBefore                           string               `json:"next_before,omitempty"`
	NextCursor                           string               `json:"next_cursor,omitempty"`
	Snapshot                             string               `json:"snapshot,omitempty"`
	ProductionGraphDeploymentID          string               `json:"production_graph_deployment_id,omitempty"`
	ProductionGraphCandidateDeploymentID string               `json:"production_graph_candidate_deployment_id,omitempty"`
}

// LatestDeploymentsByAppResponse is the account-scoped batch shape returned
// by GET /v1/deployments/latest-by-app. Items contains at most one newest
// deployment for each non-deleted app the authenticated account owns.
type LatestDeploymentsByAppResponse struct {
	Items []DeploymentResponse `json:"items"`
}

// DeploymentSummaryResponse is the app-scoped release cockpit returned by
// GET /v1/apps/{slug}/deployments/{id}/summary. It composes the existing
// deployment detail shape with the immediately preceding release, a stable
// field-level diff, and the currently eligible rollback target. The full
// deployment objects keep this response additive: consumers can reuse the
// same decoder they already use for GET /v1/deployments/{id}.
type DeploymentSummaryResponse struct {
	Deployment       DeploymentResponse  `json:"deployment"`
	Previous         *DeploymentResponse `json:"previous,omitempty"`
	Changes          []DeploymentChange  `json:"changes"`
	RollbackTargetID string              `json:"rollback_target_id,omitempty"`
	// RollbackTargetRevision is the ADR-198 revision of RollbackTargetID, so
	// a consumer can render the rollback command with the handle a customer
	// can actually read and retype (`--to v41`) instead of a uuid.
	//
	// Carried alongside the id rather than replacing it: the id stays the
	// unambiguous machine reference, and a row written before the revision
	// column existed has none. Zero means "no revision", and consumers must
	// fall back to RollbackTargetID rather than rendering `v0`.
	RollbackTargetRevision int `json:"rollback_target_revision,omitempty"`
}

// DeploymentChange describes one release field that changed relative to the
// preceding deployment. Before and After intentionally use JSON-native
// values so strings, numbers, booleans, and the build_plan object retain
// their natural wire types. The field names are a closed, documented subset
// of DeploymentResponse's non-secret release metadata.
type DeploymentChange struct {
	Field  string `json:"field"`
	Before any    `json:"before"`
	After  any    `json:"after"`
}

// --- Invoice history (issue #259) -----------------------------------------

// Invoice is one persisted invoice from a billing provider, surfaced
// via GET /v1/invoices. Money is integer cents in the provider's
// currency (the financial model distills to the billing currency at the API edge).
// PDFAvailable is the only PDF surface we expose — the hosted PDF URL
// is provider-scoped and customer-fetched via the Stripe/Paddle
// portal, not via this API. HostedURL is intentionally not on the
// wire; see state.Invoice for the rationale.
type Invoice struct {
	ID                string    `json:"id"`
	Provider          string    `json:"provider"`
	ProviderInvoiceID string    `json:"provider_invoice_id"`
	Number            string    `json:"number"`
	Status            string    `json:"status"`
	PeriodStart       time.Time `json:"period_start"`
	PeriodEnd         time.Time `json:"period_end"`
	SubtotalCents     int64     `json:"subtotal_cents"`
	TaxCents          int64     `json:"tax_cents"`
	TotalCents        int64     `json:"total_cents"`
	AmountPaidCents   int64     `json:"amount_paid_cents"`
	Currency          string    `json:"currency"`
	PDFAvailable      bool      `json:"pdf_available"`
	CreatedAt         time.Time `json:"created_at"`
}

// InvoiceListResponse is the page shape for GET /v1/invoices.
// Items is the page (in period_end DESC, id DESC order). NextBefore
// is the cursor the caller passes on the next request to fetch the
// older page. Empty NextBefore means the page is the end. Empty
// Items with 200 OK is the empty-history shape — never 404.
type InvoiceListResponse struct {
	Items      []Invoice `json:"items"`
	NextBefore string    `json:"next_before,omitempty"`
}

// --- Account credits (issue #279) -----------------------------------------

// AccountCreditResponse is the wire shape for one row in
// account_credits. Cents is integer (CLAUDE.md: never float on money).
// ExpiresAt is RFC 3339 when set; empty when the credit has no
// expiry. CreatedAt is the issuance timestamp. The handler echoes the
// row back to the operator on POST /v1/admin/accounts/{id}/credits and
// on GET /v1/admin/accounts/{id}/credits (list, when it lands).
type AccountCreditResponse struct {
	ID             string     `json:"id"`
	AccountID      string     `json:"account_id"`
	CentsRemaining int64      `json:"cents_remaining"`
	Reason         string     `json:"reason"`
	CreatedAt      time.Time  `json:"created_at"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
}

// ConsumeInvoiceResponse is the wire shape returned by the credit
// consumption reducer on POST /v1/invoices/{id}/consume-credits
// (issue #279 PR-C). ConsumedCents is the integer cents of overage
// that were drained against this invoice (floored to whole cents).
// RemainingCreditsCents is the sum of cents_remaining across the
// account's active credits after the call. AlreadyConsumedForInvoice
// is true on idempotent replays (e.g. webhook redelivery) — the
// reducer returns the same ConsumedCents without double-decrementing.
// PerCredit mirrors the per-credit delta rows so the operator can
// see FIFO drain order. Money is integer cents (CLAUDE.md).
type ConsumeInvoiceResponse struct {
	InvoiceID                 string              `json:"invoice_id"`
	ConsumedCents             int64               `json:"consumed_cents"`
	RemainingCreditsCents     int64               `json:"remaining_credits_cents"`
	AlreadyConsumedForInvoice bool                `json:"already_consumed_for_invoice"`
	PerCredit                 []ConsumedCreditRow `json:"per_credit"`
}

// ConsumedCreditRow is one entry in ConsumeInvoiceResponse.PerCredit.
// NewBalance is cents_remaining after the decrement — 0 means the
// credit was fully drained, > 0 means a partial drain.
type ConsumedCreditRow struct {
	CreditID   string `json:"credit_id"`
	DeltaCents int64  `json:"delta_cents"`
	NewBalance int64  `json:"new_balance"`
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

// AuthCapabilities is the body of GET /v1/auth/capabilities
// (issue #419 / ADR-046). The dashboard reads this on /login to
// decide whether to render the "Sign in with Google" / "Sign in
// with GitHub" buttons. Each per-provider entry reports whether
// the consent route is wired (Enabled == true) or whether it would
// 503 with oauth_provider_unavailable because both ID+SECRET were
// unset at boot.
//
// The set of provider names is closed; new providers land as new
// keys, not as a list. The Wire-shape deliberately keeps the keys
// named (`providers.google`, `providers.github`) so the dashboard
// template can reach them directly via {{.Auth.GoogleEnabled}}-
// style guards, and the spec_compliance_test (cmd/apid/spec_compliance_test.go)
// can pin the schema parity.
type AuthCapabilities struct {
	Providers AuthProviders `json:"providers"`
}

// AuthProviders is the per-provider capability map. Closed set
// (google, github) — handlers MUST add a new field here when
// adding a new provider, not relax this to map[string]… .
type AuthProviders struct {
	Google OAuthProviderCapability `json:"google"`
	GitHub OAuthProviderCapability `json:"github"`
}

// OAuthProviderCapability is one provider's capability flag.
// Source is auth.SignInProvider.Enabled() — the boot-resolved
// state loaded once at apid startup and pinned for the process
// lifetime.
type OAuthProviderCapability struct {
	Enabled bool `json:"enabled"`
}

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
	ReferralCode string `json:"referral_code,omitempty"`
	Email        string `json:"email"`
	Password     string `json:"password"`
}

// ProgrammaticAuthResponse is the body for the JSON-only
// POST /v1/auth/{signup,login} pair (issue #311). Distinct from
// PasswordLoginResponse: this one carries the api_key payload so the
// bearer-key CLI can use the result without a dashboard round-trip.
// The two endpoints differ only in semantics — signup is
// create-or-idempotent-on-existing; login is just sign-in. Wire
// shape is identical.
//
// Email is echoed back so the CLI's finalizeLogin step can render
// "Logged in as <email> (<plan> plan)" without an extra Whoami
// round-trip. The cookie /signup and /login paths leave Email
// out because the dashboard already knows the email of the
// session owner; the programmatic path has no session, so we
// stamp the request email onto the response.
type ProgrammaticAuthResponse struct {
	AccountID string             `json:"account_id"`
	Email     string             `json:"email"`
	Plan      string             `json:"plan"`
	APIKey    ProgrammaticAPIKey `json:"api_key"`
}

// ProgrammaticAPIKey is the one-shot surface for the freshly-minted
// api_key returned alongside a successful programmatic signup or
// login. The plaintext is shown ONCE — callers persist it through
// the CLI's saveToken() path immediately. Prefix is the leading
// "fp_live_" + 8-character identifier that the dashboard uses for
// greppable display (mirrors the /v1/keys display shape).
type ProgrammaticAPIKey struct {
	Plaintext string `json:"plaintext"`
	Prefix    string `json:"prefix"`
	ID        string `json:"id"`
}

// MagicLinkSignupRequest is the body of POST /v1/auth/signup/magic-link.
// Anti-enumeration: the server always returns 200 with an identical
// body regardless of whether the email is bound, so the surface
// cannot be used to enumerate accounts.
type MagicLinkSignupRequest struct {
	ReferralCode string `json:"referral_code,omitempty"`
	Email        string `json:"email"`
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

// DailyUsagePoint is one day in the account's trailing usage trend.
// GBHours is the sum across apps; TopAppSlug identifies the largest
// contributor for that day. All fields are informational and use the
// same GB-hour conversion as UsageSummaryResponse.
type DailyUsagePoint struct {
	Date          string  `json:"date"` // YYYY-MM-DD in UTC
	GBHours       float64 `json:"gb_hours"`
	TopAppSlug    string  `json:"top_app_slug,omitempty"`
	TopAppGBHours float64 `json:"top_app_gb_hours,omitempty"`
}

// ExecutionUsageSummaryResponse is the account-level usage roll-up for
// disposable executions in one UTC calendar month. It is sourced from the
// terminal execution usage ledger, so deleting sealed payloads does not alter
// the reported usage. PeakMemoryMB is the maximum observed peak across runs.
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

// UsageKindSandbox is UsageResponse.Kind for a sandbox session's row.
const UsageKindSandbox = "sandbox"

// SandboxUsageSummaryResponse is one month of sandbox session running time
// (ADR-20261214155209 amendment 1). GBHours is what was billed: those
// usage rows are already part of UsedGBHours and draw on the same
// allowance. ShadowGBHours is what the sweep measured while billing was in
// shadow mode: it is not billed and not part of UsedGBHours, and shows
// what would have been. BillingMode is the platform's mode now (off,
// shadow or live).
type SandboxUsageSummaryResponse struct {
	BillingMode   string  `json:"billing_mode"`
	Sessions      int64   `json:"sessions"`
	GBHours       float64 `json:"gb_hours"`
	ShadowGBHours float64 `json:"shadow_gb_hours"`
}

// UsageSummaryResponse is the roll-up for the current month (or any
// month passed as a query param). Used by the dashboard usage page so
// the customer sees the account summary and its trailing daily trend
// without having to sum rows.
//
// Overage math: anything above IncludedGBHours is billable at the
// overage rate in the financial model (OverageMillicentsPerGBHour, $0.05/GB-h). Cents are integer.
//
// Issue #279 / PR-B: UsedCPUHours is informational and NOT billed.
// The billing math is on UsedGBHours (plan RAM + 8 MB per running
// second). The CPU dimension is a measurement the dashboard will
// surface in a separate panel without affecting the billing total.
//
// ADR-046 (step 10): NetTxBytes is the canonical interface counter; TXBytes is
// its gateway-payload diagnostic subset and is never added to the total.
// Egress remains informational unless EgressBillingMode is shadow or live.
type UsageSummaryResponse struct {
	Month           string  `json:"month"`             // YYYY-MM
	UsedGBHours     float64 `json:"used_gb_hours"`     // Σ mb_seconds / 1024 / 3600
	IncludedGBHours int64   `json:"included_gb_hours"` // the month's allowance, following its plan history (ADR-20261101113742)
	OverageGBHours  float64 `json:"overage_gb_hours"`  // compute billed beyond the allowance, hour by hour as the provider bills it
	OverageCents    int64   `json:"overage_cents"`     // compute plus live egress overage, in integer cents
	// QuietPausedGBHours is the month's quiet-paused time that was not
	// billed: Σ usage_minutes.paused_mb_seconds / 1024 / 3600, in the same
	// plan RAM + 8 MB unit as UsedGBHours and not part of it
	// (ADR-20261023171905). Omitted while it is zero, which it stays until
	// unbilled quiet pause is released to the account.
	QuietPausedGBHours float64 `json:"quiet_paused_gb_hours,omitempty"`
	// UsedCPUHours is the per-month CPU-hours Σ CPUUsageUsec /
	// 3.6e9. Informational only — billing is on UsedGBHours.
	// Issue #279 / PR-B. The customer dashboard renders this
	// alongside the other account summary dimensions.
	UsedCPUHours float64 `json:"used_cpu_hours"`
	// UsedEgressGB is the per-month egress Σ NetTxBytes / 1024^3.
	// It is the single-number roll-up for the dashboard's "egress this
	// month" panel and the raw input to the optional egress policy below.
	UsedEgressGB float64 `json:"used_egress_gb"`
	// EgressBillingMode is omitted while egress billing is off. Shadow means
	// the displayed overage is audited locally but cannot reach the provider;
	// live means later completed hourly windows are delivered to Polar.
	EgressBillingMode string `json:"egress_billing_mode,omitempty"`
	EgressBillingFrom string `json:"egress_billing_from,omitempty"`
	// IncludedEgressGB and EgressOverageGB use the provider policy's billing
	// unit (GiB for Polar). EgressMillicentsPerGB is the configured unit price.
	IncludedEgressGB      float64 `json:"included_egress_gb,omitempty"`
	EgressOverageGB       float64 `json:"egress_overage_gb,omitempty"`
	EgressMillicentsPerGB int64   `json:"egress_millicents_per_gb,omitempty"`
	// UsedIngressGB (ADR-048) is the per-month ingress Σ
	// NetRxBytes / 1024^3. Informational only — not billed
	// (ADR-048 §5). Same Ethernet-framing caveat as
	// UsageResponse.TotalEgressGB. The dashboard's "ingress
	// this month" panel reads this single number; the
	// per-app breakdown lives at UsageResponse.NetRxBytes.
	UsedIngressGB float64 `json:"used_ingress_gb"`
	// ColdBootTotal (ADR-048) is the per-month Σ of
	// customer requests whose wake outcome was WAKE_COLD_BOOT
	// across every app on this account. Informational only — not
	// billed. The dashboard's "this customer's cold-boot
	// bill of health" panel reads this single number; the
	// per-app breakdown lives at UsageResponse.ColdBootCount.
	ColdBootTotal int64 `json:"cold_boots"`
	// Executions is omitted only when the backing store does not implement the
	// execution usage read seam (for example, a legacy test double).
	Executions *ExecutionUsageSummaryResponse `json:"executions,omitempty"`
	// Sandboxes is the month's sandbox session running time
	// (ADR-20261214155209 amendment 1); omitted while there is none.
	Sandboxes *SandboxUsageSummaryResponse `json:"sandboxes,omitempty"`
	// Daily is the trailing 30 UTC calendar days of account usage,
	// grouped by day. It is additive so existing clients can ignore it.
	Daily []DailyUsagePoint `json:"daily"`
}

// AccountUsageResponse is the account-level usage projection. Compute keeps
// the existing monthly usage contract while the optional service views make
// the object-storage and managed-PostgreSQL meters visible in the same read
// without changing their separate guardrails.
type AccountUsageResponse struct {
	Month           string                        `json:"month"`
	Compute         UsageSummaryResponse          `json:"compute"`
	ObjectStorage   *ObjectStorageUsageResponse   `json:"object_storage,omitempty"`
	ManagedPostgres *ManagedPostgresUsageResponse `json:"managed_postgres,omitempty"`
}

// ValidateAppConfig checks a requested app config against its plan caps (spec
// §4.2: validation before work). It returns the first violating *Problem, or nil.
// The deployed-app COUNT check is done in apid (it needs the store).
func ValidateAppConfig(l Limits, ramMB, maxConcurrency int, guestVCPU ...int) *Problem {
	if ramMB > l.RAMMB {
		return ErrPlanLimitRAM(l, ramMB)
	}
	// apps.max_concurrency has CHECK (max_concurrency >= 1). An update
	// with 0 or less reached the store and came back as a 503 "Briefly at
	// capacity" (Hunt 11 H11-41), so clients retried a request that can
	// never succeed. Create maps an omitted 0 to 1 before it gets here.
	if maxConcurrency < 1 {
		return ErrValidation(fmt.Sprintf("max_concurrency must be 1..%d on the %s plan; got %d", l.MaxConcurrency, l.Plan, maxConcurrency)).
			WithLimit(int64(l.MaxConcurrency), int64(maxConcurrency))
	}
	if maxConcurrency > l.MaxConcurrency {
		return NewProblem(403, CodePlanLimitConcur,
			"Concurrency over plan limit",
			fmt.Sprintf("%s plan caps max_concurrency at %d; requested %d.", l.Plan, l.MaxConcurrency, maxConcurrency)).
			WithLimit(int64(l.MaxConcurrency), int64(maxConcurrency)).
			WithDocs(docsBase + "/plans#at-a-glance")
	}
	if len(guestVCPU) > 0 && guestVCPU[0] != 0 {
		if prob := ValidateAppCPURAMPair(l, ramMB, guestVCPU[0]); prob != nil {
			return prob
		}
	}
	return nil
}

// ValidateAppCPURAMPair validates an explicitly supplied guest vCPU/RAM pair
// against the plan's canonical shape. The variadic argument on
// ValidateAppConfig keeps existing callers source-compatible while allowing
// create-time callers to opt into the joint contract.
func ValidateAppCPURAMPair(l Limits, ramMB, guestVCPU int) *Problem {
	if guestVCPU != SizeVCPUs(ramMB) {
		return ErrInvalidCPURAMPair(l, ramMB, guestVCPU)
	}
	return nil
}

// ValidateAppCPUMillicores validates the closed set supported by the first
// configurable CPU release.
func ValidateAppCPUMillicores(cpuMillicores int) *Problem {
	if ValidAppCPUMillicores(cpuMillicores) {
		return nil
	}
	return NewProblem(http.StatusUnprocessableEntity, CodeInvalidAppCPU,
		"Invalid CPU", "cpu_millicores must be one of: 250, 500, 1000").WithDocs(docsBase + "/plans#what-each-limit-means")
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
	SchemaVersion  int                           `json:"schema_version"`
	ExportedAt     string                        `json:"exported_at"`
	Account        AccountResponse               `json:"account"`
	Organizations  []OrgResponse                 `json:"organizations"`
	OrgMemberships []OrgMembershipExportResponse `json:"org_memberships"`
	OrgInvitations []OrgInvitationResponse       `json:"org_invitations"`
	OrgAPIKeys     []APIKeyResponse              `json:"org_api_keys"`
	Apps           []AppResponse                 `json:"apps"`
	Deployments    []DeploymentResponse          `json:"deployments"`
	Builds         []BuildExportResponse         `json:"builds"`
	Instances      []InstanceResponse            `json:"instances"`
	Usage          []UsageExportResponse         `json:"usage"`
	Domains        []CustomDomainResponse        `json:"domains"`
	Crons          []CronResponse                `json:"crons"`
	APIKeys        []APIKeyExportResponse        `json:"api_keys"`
	AppSecrets     []AppSecretExportResponse     `json:"app_secrets"`
	// EdgeRules and EdgeRuleLists are the account's edge configuration on
	// the exported apps (ADR-091 amendment 2026-10-30).
	EdgeRules     []EdgeRuleResponse     `json:"edge_rules,omitempty"`
	EdgeRuleLists []EdgeRuleListResponse `json:"edge_rule_lists,omitempty"`
	// AuditTrail is the customer's own GDPR ledger slice: every
	// export/delete/restore the customer has hit. Surfaced in the
	// bundle so the export is self-describing (the customer can see
	// "yes, my last deletion request fired at <ts>") without a
	// separate GET round trip.
	AuditTrail []GdprAuditExportResponse `json:"audit_trail,omitempty"`
}

// OrgMembershipExportResponse identifies the organization for each membership
// and preserves lifecycle attribution that the interactive member list omits.
type OrgMembershipExportResponse struct {
	OrgID              string `json:"org_id"`
	OrgSlug            string `json:"org_slug"`
	AccountID          string `json:"account_id"`
	Email              string `json:"email"`
	Role               string `json:"role"`
	InvitedByAccountID string `json:"invited_by_account_id,omitempty"`
	JoinedAt           string `json:"joined_at"`
	RemovedAt          string `json:"removed_at,omitempty"`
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
// CPUUsageUsec is the per-app monthly CPU-µs — informational
// only (issue #279 / PR-B). 0 when no meterd sample has
// accumulated.
type UsageExportResponse struct {
	AppID        string `json:"app_id"`
	Month        string `json:"month"`
	MBSeconds    int64  `json:"mb_seconds"`
	Requests     int64  `json:"requests"`
	CPUUsageUsec int64  `json:"cpu_usec"`
	// ADR-046 (step 10): per-app monthly egress bytes —
	// informational only, not billed. Mirrors the new
	// UsageResponse.TXBytes / UsageResponse.NetTxBytes fields
	// (the export bundle and the API shape stay in lockstep).
	// The gateway-side tx_bytes producer lands in PR-2.
	TXBytes    int64 `json:"tx_bytes"`
	NetTxBytes int64 `json:"net_tx_bytes"`
	// ADR-048: mirror of UsageResponse.NetRxBytes /
	// UsageResponse.ColdBootCount on the export surface.
	// Informational only — not billed.
	NetRxBytes    int64 `json:"net_rx_bytes"`
	ColdBootCount int64 `json:"cold_boots"`
}

// DailyUsageResponse is one row of GET /v1/usage/daily — the
// per-(account, app, day) rollup the dashboard's hot path reads
// (migrations/00067_extend_metering_telemetry.sql::usage_daily).
// Distinct from UsageResponse which is the per-app monthly
// rollup (pkg/state.UsageByMonth); the daily route is for
// yesterday / today / single-day queries where the monthly grain
// is over-aggregated. ADR-048 §5.
type DailyUsageResponse struct {
	AppID          string `json:"app_id"`
	Day            string `json:"day"` // YYYY-MM-DD
	MBSeconds      int64  `json:"mb_seconds"`
	Requests       int64  `json:"requests"`
	CPUUsageUsec   int64  `json:"cpu_usec"`
	TXBytes        int64  `json:"tx_bytes"`
	NetTxBytes     int64  `json:"net_tx_bytes"`
	NetRxBytes     int64  `json:"net_rx_bytes"`
	ColdBootCount  int64  `json:"cold_boots"`
	BuilderSeconds int64  `json:"builder_seconds"`
}

// CPUHours returns CPUUsageUsec converted to CPU-hours. Mirror
// of UsageResponse.CPUHours so the export bundle and the API
// shape stay in lockstep.
func (u UsageExportResponse) CPUHours() float64 {
	return float64(u.CPUUsageUsec) / 3.6e9
}

// DailyUsageListResponse is the page shape for GET /v1/usage/daily.
// Mirrors the invoice / deployment list shapes — Items is always
// non-nil so the JSON encodes an empty array, not null, when the
// requested day has no rollup rows yet (ADR-048 §5).
type DailyUsageListResponse struct {
	Items []DailyUsageResponse `json:"items"`
}

// StorageUsageResponse is one row of GET /v1/usage/storage — the
// per-(account, app, day) storage rollup (migrations/
// 00070_snapshot_storage_daily.sql). Mirrors the snapshot+layer
// byte totals that the meterd storage rollup cron (pkg/meter/
// storage.go) populates. ADR-049 §B.3.
type StorageUsageResponse struct {
	AppID         string `json:"app_id"`
	Day           string `json:"day"` // YYYY-MM-DD
	SnapshotBytes int64  `json:"snapshot_bytes"`
	LayerBytes    int64  `json:"layer_bytes"`
}

// StorageUsageListResponse is the page shape for GET /v1/usage/storage.
// Items is always non-nil so the JSON encodes an empty array, not
// null, when the requested day has no rollup rows yet.
type StorageUsageListResponse struct {
	Items []StorageUsageResponse `json:"items"`
}

// BillingPortalResponse is the wire shape for GET /v1/billing/portal
// (issue #253, extended in issue #242). URL is the operator-configured
// billing portal link — today: FAAS_BILLING_PORTAL_URL with
// `{account_id}` substituted. Empty URL is a 200 (the request itself
// succeeded); it is the "absent" sentinel meaning the box has no
// portal configured and the CLI should print a friendly hint instead
// of opening the browser to "". The field is omitempty so an unset URL
// on a Free account does not surface as JSON null in either the
// dashboard's SSR page or the SDK response.
//
// PaymentMethod (issue #242) carries the canonical card-on-file summary
// so the CLI's `faas billing payment-method` subcommand and the
// dashboard's billing page both render from the same round-trip.
// Field is omitempty; Free / no-card-on-file responses carry no
// payment_method key.
type BillingPortalResponse struct {
	URL           string                `json:"url,omitempty"`
	PaymentMethod *PaymentMethodSummary `json:"payment_method,omitempty"`
}

// PaymentMethodSummary is the provider-agnostic card-on-file summary
// (issue #242). Both Stripe (PaymentMethods.List) and Paddle
// (Customer.Get carries payment_method) reduce to this shape at the
// provider boundary in pkg/billing/; the conversion lives behind
// billing.Provider.PaymentMethodSummary so neither provider's
// internal field names leak onto the wire. Brand is the lowercase
// card brand (visa, mastercard, amex, …) per the Stripe convention
// Paddle mirrors; empty when unknown.
//
// Last4 is the trailing 4 digits of the PAN. ExpMonth / ExpYear carry
// the card expiry as integers (1..12 / 4-digit). Zero values are the
// "unknown" sentinel — Free / no-card-on-file clients see all-zero
// fields; the CLI renders the zero as the "no payment method on file"
// CTA.
type PaymentMethodSummary struct {
	Brand    string `json:"brand"`
	Last4    string `json:"last4"`
	ExpMonth int    `json:"exp_month"`
	ExpYear  int    `json:"exp_year"`
}

// BillingRetryResponse is the wire shape for POST /v1/billing/retry
// (issue #242). AttemptID is the provider-side handle for the new
// charge attempt (Stripe `in_…` invoice id; Paddle `txn_…` transaction
// id). ProviderRefID is the underlying payment-intent id or merchant
// transaction reference for ops debugging. Status is the provider's
// last-known status at the time of the call — the Stripe / Paddle
// webhook will fill in the final state asynchronously. NextBillingAt
// is the next scheduled billing-cycle timestamp (RFC 3339); null when
// the retry does not advance the cycle.
//
// All integer money paths use int64 millicents at the SDK boundary
// (pkg/billing/), but this DTO does not carry money — the amount was
// already locked in at the original subscription or charge. Currency
// comes from the provider's catalog, not the retry call.
type BillingRetryResponse struct {
	AttemptID     string     `json:"attempt_id"`
	ProviderRefID string     `json:"provider_ref_id"`
	Status        string     `json:"status"`
	NextBillingAt *time.Time `json:"next_billing_at"`
}

// BillingCancelResponse is the wire shape for POST /v1/billing/cancel
// (issue #242). The cancel is scheduled, not immediate — the account
// keeps the current plan until `effective_at`, then downgrades to Free
// on the next dunning tick. EffectiveAt is Stripe's `current_period_end`
// or the account's period-end timestamp on Paddle; rendered in --json
// as an RFC 3339 string. CancelScheduled is always true on 200 (the
// HTTP 200 is itself the contract) but the field is preserved so
// --json scripts can branch on it without parsing the response status.
type BillingCancelResponse struct {
	CancelScheduled bool      `json:"cancel_scheduled"`
	EffectiveAt     time.Time `json:"effective_at"`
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
//
// ADR-092 PR-B: the export lists every scope per app (not just
// default-scope). Scope is required so a customer's import into a
// fresh install lands each row at the same scope it was sealed at;
// pre-PR-B this field was missing and on import the row would have
// collapsed to default scope, silently overwriting any prod/staging
// rows on the destination.
type AppSecretExportResponse struct {
	AppID      string `json:"app_id"`
	Scope      string `json:"scope"` // ADR-092 PR-B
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

// Public status targets: an indicator outside its target marks the status
// page degraded (apidserver applyStatusIndicatorBreaches), and `gregale
// status` prints each target beside its value.
const (
	StatusTargetAPIAvailabilityPct   = 99.9
	StatusTargetWakeP95MS            = 350
	StatusTargetDeploymentSuccessPct = 99
)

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
	// WakeP95MS is the p95 of gateway_platform_wake_latency_seconds over the
	// last 30 minutes, in milliseconds. It is null when fewer than 20 wakes were
	// observed, so consumers cannot mistake missing data for a 0 ms wake.
	WakeP95MS *float64 `json:"wake_p95_ms"`
	// BuildSuccessPct retains its legacy wire name but represents terminal
	// deployment success over the last 24 hours. Platform-attributable build,
	// scan, snapshot, and readiness failures are included; build rows classified
	// as user_error are excluded.
	BuildSuccessPct float64 `json:"build_success_pct"`
	// Uptime30dPct is the time-weighted availability of complete five-minute
	// platform observations over the last 30 calendar days. Customer workload
	// outcomes never contribute. It is null when the period has no complete
	// platform telemetry.
	Uptime30dPct *float64 `json:"uptime_30d_pct"`
	// Uptime30d contains one bucket for each of the last 30 calendar
	// days, oldest first. Successful and Total count complete five-minute
	// platform intervals, making missing telemetry distinguishable from an
	// observed outage.
	Uptime30d []StatusUptimeBucket `json:"uptime_30d"`
	// Incidents contains status incidents posted in the last 30 days,
	// plus any still-open incident posted earlier. Results are newest
	// first and intentionally contain only operator-authored summary
	// text suitable for a public page.
	Incidents []StatusIncident `json:"incidents"`
	// Degraded is true when at least one fleet/platform page- or warn-severity
	// alert is currently firing on the local Prometheus. Per-account alert
	// preset signals stay private to their customer and do not change the
	// fleet-wide public status. The public status page renders a "degraded"
	// pill when this is true.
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

// StatusUptimeBucket is one daily platform-availability point in
// StatusPage.Uptime30d. Successful and Total retain their original wire names
// for compatibility, but count available and observed five-minute intervals.
type StatusUptimeBucket struct {
	Date       time.Time `json:"date"`
	UptimePct  *float64  `json:"uptime_pct"`
	Successful int64     `json:"successful"`
	Total      int64     `json:"total"`
}

// StatusIncident is the public projection of the operator status-incidents
// ledger. Component is included as useful context while the four core fields
// form the stable public incident contract.
type StatusIncident struct {
	Component  string     `json:"component,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	ResolvedAt *time.Time `json:"resolved_at"`
	Severity   string     `json:"severity"`
	Summary    string     `json:"summary"`
}

// PublicStatusOverview is the unauthenticated customer-facing status model
// served at GET /v1/status. It deliberately contains no operator identities,
// internal daemon labels, alert names, or PromQL expressions.
type PublicStatusOverview struct {
	OverallStatus       string                  `json:"overall_status"`
	DataStatus          string                  `json:"data_status"`
	UpdatedAt           time.Time               `json:"updated_at"`
	RegionScope         string                  `json:"region_scope"`
	Components          []PublicStatusComponent `json:"components"`
	Indicators          []PublicStatusIndicator `json:"indicators"`
	ActiveEvents        []PublicStatusEvent     `json:"active_events"`
	UpcomingMaintenance []PublicStatusEvent     `json:"upcoming_maintenance"`
	ResolvedIncidents   []PublicStatusEvent     `json:"resolved_incidents"`
}

type PublicStatusComponent struct {
	ID               string              `json:"id"`
	Name             string              `json:"name"`
	Status           string              `json:"status"`
	Uptime30DayPct   *float64            `json:"uptime_30d_pct"`
	Coverage30DayPct float64             `json:"coverage_30d_pct"`
	Daily            []PublicStatusDaily `json:"daily"`
}

type PublicStatusDaily struct {
	Date        string   `json:"date"`
	Status      string   `json:"status"`
	UptimePct   *float64 `json:"uptime_pct"`
	CoveragePct float64  `json:"coverage_pct"`
}

type PublicStatusIndicator struct {
	ID           string   `json:"id"`
	Label        string   `json:"label"`
	Value        *float64 `json:"value"`
	SampleStatus string   `json:"sample_status"`
	Unit         string   `json:"unit"`
	Target       float64  `json:"target"`
	Comparison   string   `json:"comparison"`
}

type PublicStatusEvent struct {
	ID               string               `json:"id"`
	Kind             string               `json:"kind"`
	Title            string               `json:"title"`
	Impact           string               `json:"impact"`
	Components       []string             `json:"components"`
	State            string               `json:"state"`
	StartsAt         *time.Time           `json:"starts_at,omitempty"`
	ScheduledStartAt *time.Time           `json:"scheduled_start_at,omitempty"`
	ScheduledEndAt   *time.Time           `json:"scheduled_end_at,omitempty"`
	UpdatedAt        time.Time            `json:"updated_at"`
	EditedAt         *time.Time           `json:"edited_at,omitempty"`
	ResolvedAt       *time.Time           `json:"resolved_at,omitempty"`
	Updates          []PublicStatusUpdate `json:"updates"`
}

type PublicStatusUpdate struct {
	ID         string     `json:"id"`
	State      string     `json:"state"`
	Message    string     `json:"message"`
	PostedAt   time.Time  `json:"posted_at"`
	EditedAt   *time.Time `json:"edited_at,omitempty"`
	Impact     *string    `json:"impact,omitempty"`
	Components []string   `json:"components,omitempty"`
}

type AdminStatusEventCreateRequest struct {
	Kind             string     `json:"kind"`
	Title            string     `json:"title"`
	Impact           string     `json:"impact"`
	Components       []string   `json:"components"`
	State            string     `json:"state"`
	StartsAt         *time.Time `json:"starts_at,omitempty"`
	ScheduledStartAt *time.Time `json:"scheduled_start_at,omitempty"`
	ScheduledEndAt   *time.Time `json:"scheduled_end_at,omitempty"`
	Message          string     `json:"message"`
}

type AdminStatusEventUpdateRequest struct {
	State      string   `json:"state"`
	Message    string   `json:"message"`
	Impact     *string  `json:"impact,omitempty"`
	Components []string `json:"components,omitempty"`
}

type AdminStatusEventEditRequest struct {
	Title string `json:"title"`
}

type AdminStatusUpdateEditRequest struct {
	Message string `json:"message"`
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

// InvocationReplayResponse is the 202-side of POST
// /v1/invocations/{id}/replay. The wire is identical to
// AsyncInvokeResponse — the replay creates a new async invocation
// against the original's app/instance, so the read-side contract is
// the same id + status_url the customer already polls. Aliased so
// future divergence (e.g. an "original_id" field for dedup) has a
// single place to grow without touching every SDK call site.
type InvocationReplayResponse = AsyncInvokeResponse

// InvokeResponse is the sync-side of POST /v1/apps/{slug}/invoke.
// Status is the final row state (one of "completed" | "failed"
// | "cancelled"); Result is the per-app payload the drain stamped
// (nil while pending, populated by drain.emitDone).
type InvokeResponse struct {
	ID     string          `json:"id"`
	Status string          `json:"status"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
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

// QueueSendBatchRequest is POST /v1/apps/{slug}/queues/send-batch: up to
// QueueSendBatchMaxMessages messages for one queue, sent in order as one API
// request (ADR-20261018101500 amendment 2026-10-31).
type QueueSendBatchRequest struct {
	Environment string                  `json:"environment,omitempty"`
	QueueName   string                  `json:"queue_name,omitempty"`
	RetryPolicy *RetryPolicyDTO         `json:"retry_policy,omitempty"`
	Messages    []QueueSendBatchMessage `json:"messages"`
}

// QueueSendBatchMessage is one message of a batch send.
type QueueSendBatchMessage struct {
	Payload json.RawMessage `json:"payload,omitempty"`
	// GroupKey orders this message after earlier ones with the same key
	// (ADR-20261112193306); see QueueSendRequest.GroupKey.
	GroupKey string `json:"group_key,omitempty"`
}

// QueueSendBatchResult reports one message by its zero-based input index:
// "accepted" with the message, "rejected" with the problem, or
// "not_attempted" after an earlier message was rejected. Resend from the
// first message that was not accepted.
type QueueSendBatchResult struct {
	Index   int                `json:"index"`
	Status  string             `json:"status"`
	Message *QueueSendResponse `json:"message,omitempty"`
	Problem *Problem           `json:"problem,omitempty"`
}

// QueueSendBatchResponse lists every message of the batch in input order.
type QueueSendBatchResponse struct {
	Results []QueueSendBatchResult `json:"results"`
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
	// Receive returned all three alike, so a failure looked processed
	// (ADR-20261113180000, R6-5).
	State       string `json:"state,omitempty"`
	TraceID     string `json:"trace_id,omitempty"`
	Traceparent string `json:"traceparent,omitempty"`
}

// LogQueryEvent is the stable, source-neutral shape emitted by database-backed
// log queries. Fields that do not apply to a source are omitted so future
// build, deploy, network, and DNS sources can join the same stream without
// changing the existing HTTP event contract.
type LogQueryEvent struct {
	ID           string    `json:"id"`
	App          string    `json:"app,omitempty"`
	Timestamp    string    `json:"timestamp"`
	Source       LogSource `json:"source"`
	DeploymentID string    `json:"deployment_id,omitempty"`
	InstanceID   string    `json:"instance_id,omitempty"`
	RequestID    string    `json:"request_id,omitempty"`
	TraceID      string    `json:"trace_id,omitempty"`
	Route        string    `json:"route,omitempty"`
	Method       string    `json:"method,omitempty"`
	Status       int       `json:"status,omitempty"`
	Level        string    `json:"level,omitempty"`
	Stream       string    `json:"stream,omitempty"`
	Message      string    `json:"message"`
	// LatencyMS is set on every HTTP row, 0 ms included, and absent on rows
	// with no latency (runtime and build lines). A plain omitempty int dropped
	// the field from 0 ms requests (ADR-20261110090000).
	LatencyMS *int `json:"latency_ms,omitempty"`
	Count     int  `json:"count,omitempty"`
	ColdBoot  bool `json:"cold_boot,omitempty"`
}

// AccountTraceLookupResponse is the tenant-scoped correlation envelope used
// by `gregale trace`. It combines retained request evidence and safe access
// log projections with durable queue lifecycle rows without exposing request
// payloads or raw headers.
type AccountTraceLookupResponse struct {
	TraceID     string                   `json:"trace_id"`
	GeneratedAt time.Time                `json:"generated_at"`
	Limit       int                      `json:"limit"`
	Matches     []AccountTraceMatch      `json:"matches"`
	Invocations []AccountTraceInvocation `json:"invocations"`
	// Logs contains metadata-only HTTP access events within trace retention.
	Logs []LogQueryEvent `json:"logs"`
	// LogsTruncated indicates that the bounded per-trace log result omitted rows.
	LogsTruncated  bool                 `json:"logs_truncated"`
	Spans          []DebugTelemetrySpan `json:"spans"`
	SpansTruncated bool                 `json:"spans_truncated"`
	// AgentRuns are the hosted agent runs of the trace.
	AgentRuns []AccountTraceAgentRun    `json:"agent_runs,omitempty"`
	Partial   bool                      `json:"partial,omitempty"`
	Errors    []AccountTraceLookupError `json:"errors,omitempty"`
}

// How an agent run belongs to a trace: the trace is the run's own, or one of
// its requests started the run.
const (
	AccountTraceAgentRunOwn     = "own"
	AccountTraceAgentRunStarted = "started"
)

// AccountTraceAgentRun is one hosted agent run of the trace.
type AccountTraceAgentRun struct {
	ID           string     `json:"id"`
	Agent        string     `json:"agent"`
	AgentVersion int        `json:"agent_version"`
	State        string     `json:"state"`
	Relation     string     `json:"relation"`
	QueuedAt     time.Time  `json:"queued_at"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
}

// AccountTraceMatch is one retained request-telemetry match for the trace.
type AccountTraceMatch struct {
	App     string                    `json:"app"`
	Request DebugTelemetryRequestItem `json:"request"`
	// Wake is the wake this request started or joined, when its wake history
	// is still retained.
	Wake *AccountTraceWake `json:"wake,omitempty"`
}

// AccountTraceWake is how a matched request's app was woken: the wake method
// (for example restore or cold_boot) and how long the instance took from boot
// start to ready. ReadyInMS is omitted until the wake completed.
type AccountTraceWake struct {
	WakeID    string `json:"wake_id"`
	Method    string `json:"method,omitempty"`
	ReadyInMS int32  `json:"ready_in_ms,omitempty"`
	// PlannedMethod and RestoreFallbackReason are set when a planned restore
	// fell back to a cold boot, as on WakeTimelineJSONRow.
	PlannedMethod         string `json:"planned_method,omitempty"`
	RestoreFallbackReason string `json:"restore_fallback_reason,omitempty"`
	// Thawed marks a request that resumed this wake's frozen instance
	// (ADR-1151) instead of waiting for its boot; a thaw keeps the instance's
	// original wake ID. ThawMS is how long the thaw took, and Method and
	// ReadyInMS, which describe the original boot, are omitted.
	Thawed bool  `json:"thawed,omitempty"`
	ThawMS int32 `json:"thaw_ms,omitempty"`
}

// AccountTraceInvocation is a safe durable invocation lifecycle projection.
// Payloads, result bodies, and arbitrary invocation headers are intentionally
// absent. Source distinguishes async, queue, delayed, cron, and replay rows.
type AccountTraceInvocation struct {
	App       string `json:"app"`
	ID        string `json:"id"`
	Source    string `json:"source"`
	QueueName string `json:"queue_name,omitempty"`
	State     string `json:"state"`
	Attempts  int    `json:"attempts"`
	CreatedAt string `json:"created_at"`
	// StartedAt is the most recent claim/delivery time. It is updated when
	// an invocation is retried and is omitted until the first claim.
	StartedAt   string `json:"started_at,omitempty"`
	CompletedAt string `json:"completed_at,omitempty"`
	Traceparent string `json:"traceparent,omitempty"`
}

// AccountTraceLookupError is a non-fatal enrichment error. App names the
// app whose evidence failed; it is empty when an account-wide read failed.
type AccountTraceLookupError struct {
	App    string `json:"app"`
	Detail string `json:"detail"`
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

// ListDelayedTasksResponse is a cursor-paginated app-scoped task list.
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
	// Work selects an app-owned background policy for async invocations.
	Work    *InvokeWork     `json:"work,omitempty"`
	Headers json.RawMessage `json:"headers,omitempty"`
	Method  string          `json:"method,omitempty"`
	Path    string          `json:"path,omitempty"`
	// DeadlineAt (ADR-134 PR-B): optional hard-stop. Values beyond
	// (now + Limits.MaxAsyncInvocationDeadlineSeconds) are clamped to
	// that plan ceiling; omission uses the same ceiling as the default.
	DeadlineAt *time.Time `json:"deadline_at,omitempty"`
	// RetryPolicy (ADR-134 PR-B): optional per-row override of
	// the plan-default retry curve. Stored verbatim in
	// invocations.retry_policy JSONB; the drain decodes it
	// through dispatch.RetryPolicy.
	RetryPolicy *RetryPolicyDTO `json:"retry_policy,omitempty"`
	// RetentionSeconds (ADR-134 PR-B): optional override of the
	// plan-default retention horizon. 0 means "use the plan
	// default" (Limits.MaxAsyncResultRetentionSeconds); any
	// positive integer sets invocations.result_retention_until =
	// completed_at + RetentionSeconds.
	RetentionSeconds *int `json:"retention_seconds,omitempty"`
	// Destinations routes terminal async outcomes to existing app webhook
	// subscriptions. Each value is an app_webhooks id owned by the target
	// app; omitted destinations preserve the existing no-callback behavior.
	Destinations *InvocationDestinations `json:"destinations,omitempty"`
}

type InvokeWork struct {
	Policy      string          `json:"policy"`
	Key         json.RawMessage `json:"key"`
	FairnessKey json.RawMessage `json:"fairness_key,omitempty"`
}

type UpsertWorkPolicyRequest struct {
	MaxRunningPerKey         int    `json:"max_running_per_key"`
	MaxRunningPerFairnessKey int    `json:"max_running_per_fairness_key,omitempty"`
	PendingUpdates           string `json:"pending_updates,omitempty"`
	DebounceMS               int64  `json:"debounce_ms,omitempty"`
	ExpiresAfterMS           int64  `json:"expires_after_ms,omitempty"`
}

type WorkPolicyResponse struct {
	Name                     string    `json:"name"`
	Revision                 int64     `json:"revision"`
	MaxRunningPerKey         int       `json:"max_running_per_key"`
	MaxRunningPerFairnessKey int       `json:"max_running_per_fairness_key"`
	PendingUpdates           string    `json:"pending_updates"`
	DebounceMS               int64     `json:"debounce_ms"`
	ExpiresAfterMS           int64     `json:"expires_after_ms"`
	CreatedAt                time.Time `json:"created_at"`
	UpdatedAt                time.Time `json:"updated_at"`
}

type WorkPolicyListResponse struct {
	Policies []WorkPolicyResponse `json:"policies"`
}

type CancelPendingWorkRequest struct {
	Key json.RawMessage `json:"key"`
}

type CancelPendingWorkResponse struct {
	ID             string `json:"id"`
	CancelledCount int64  `json:"cancelled_count"`
}

// InvocationDestinations configures terminal callbacks for an invocation.
// OnSuccess is used only after a completed dispatch; OnFailure is used for
// permanent failures and retry-budget exhaustion. The referenced webhook
// subscription is resolved and ownership-checked when the invocation is
// enqueued, then the scheduler enqueues the durable delivery after the
// source row reaches its terminal state.
type InvocationDestinations struct {
	OnSuccess string `json:"on_success,omitempty"`
	OnFailure string `json:"on_failure,omitempty"`
}

// RetryPolicyDTO is the wire shape for dispatch.RetryPolicy. Lives
// in pkg/api so the SDK can type the override without importing
// pkg/dispatch directly; the handler decodes the DTO into a
// dispatch.RetryPolicy before persisting to JSONB.
type RetryPolicyDTO struct {
	MaxAttempts   int     `json:"max_attempts,omitempty"`
	BaseSeconds   float64 `json:"base_seconds,omitempty"`
	MaxSeconds    float64 `json:"max_seconds,omitempty"`
	JitterSeconds float64 `json:"jitter_seconds,omitempty"`
}

// Validate checks the shared per-invocation retry override shape. The
// scheduler still clamps MaxAttempts against the account plan when dispatching
// so a later downgrade cannot retain a larger retry budget.
func (p *RetryPolicyDTO) Validate() *Problem {
	if p == nil {
		return nil
	}
	if p.MaxAttempts < 0 || p.MaxAttempts > DurableRetryMaxAttempts {
		return NewProblem(http.StatusUnprocessableEntity, CodeValidation,
			"Invalid invocation retry policy", fmt.Sprintf("max_attempts must be between 0 and %d", DurableRetryMaxAttempts))
	}
	if p.BaseSeconds < 0 || math.IsNaN(p.BaseSeconds) || math.IsInf(p.BaseSeconds, 0) {
		return NewProblem(http.StatusUnprocessableEntity, CodeValidation,
			"Invalid invocation retry policy", "base_seconds must be finite and non-negative")
	}
	if p.MaxSeconds < 0 || math.IsNaN(p.MaxSeconds) || math.IsInf(p.MaxSeconds, 0) {
		return NewProblem(http.StatusUnprocessableEntity, CodeValidation,
			"Invalid invocation retry policy", "max_seconds must be finite and non-negative")
	}
	if p.BaseSeconds > 0 && p.MaxSeconds > 0 && p.MaxSeconds < p.BaseSeconds {
		return NewProblem(http.StatusUnprocessableEntity, CodeValidation,
			"Invalid invocation retry policy", "max_seconds must be at least base_seconds")
	}
	if p.JitterSeconds < 0 || p.JitterSeconds > 1 || math.IsNaN(p.JitterSeconds) || math.IsInf(p.JitterSeconds, 0) {
		return NewProblem(http.StatusUnprocessableEntity, CodeValidation,
			"Invalid invocation retry policy", "jitter_seconds must be between 0 and 1")
	}
	return nil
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
	// GroupKey delivers messages with the same key one at a time, in send
	// order; a message waiting to retry holds later ones of its key
	// (ADR-20261112193306). It is the work key of the built-in
	// gregale-ordered policy, so it cannot be combined with Work.
	GroupKey string `json:"group_key,omitempty"`
}

// DelayedTaskRequest is the body for POST /v1/apps/{slug}/delayed-tasks.
// Exactly one of ScheduledAt or DelaySeconds must be supplied.
type DelayedTaskRequest struct {
	Payload          json.RawMessage         `json:"payload,omitempty"`
	Work             *InvokeWork             `json:"work,omitempty"`
	ScheduledAt      time.Time               `json:"scheduled_at,omitzero"`
	DelaySeconds     int64                   `json:"delay_seconds,omitempty"`
	Headers          json.RawMessage         `json:"headers,omitempty"`
	Method           string                  `json:"method,omitempty"`
	Path             string                  `json:"path,omitempty"`
	RetryPolicy      *RetryPolicyDTO         `json:"retry_policy,omitempty"`
	RetentionSeconds *int                    `json:"retention_seconds,omitempty"`
	Destinations     *InvocationDestinations `json:"destinations,omitempty"`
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
	ID                 string          `json:"id"`
	AppID              string          `json:"app_id"`
	AccountID          string          `json:"account_id"`
	InstanceID         string          `json:"instance_id,omitempty"`
	Source             string          `json:"source"`
	QueueName          string          `json:"queue_name,omitempty"`
	State              string          `json:"state"`
	Method             string          `json:"method"`
	Path               string          `json:"path"`
	Payload            json.RawMessage `json:"payload"`
	Headers            json.RawMessage `json:"headers"`
	DueAt              time.Time       `json:"due_at"`
	ScheduledAt        *time.Time      `json:"scheduled_at,omitempty"`
	AckURL             string          `json:"ack_url,omitempty"`
	Result             json.RawMessage `json:"result,omitempty"`
	LeaseExpiresAt     *time.Time      `json:"lease_expires_at,omitempty"`
	ReceivedAt         *time.Time      `json:"received_at,omitempty"`
	CompletedAt        *time.Time      `json:"completed_at,omitempty"`
	Attempts           int             `json:"attempts"`
	WorkPolicyName     string          `json:"work_policy_name,omitempty"`
	WorkPolicyRevision int64           `json:"work_policy_revision,omitempty"`
	WorkExpiresAt      *time.Time      `json:"work_expires_at,omitempty"`
	LastError          string          `json:"last_error,omitempty"`
	CreatedAt          time.Time       `json:"created_at"`
	// DeadlineAt (ADR-134 PR-B): optional hard-stop. The drain
	// transitions the row to dead_letter when this time passes.
	DeadlineAt *time.Time `json:"deadline_at,omitempty"`
	// RetryPolicyJSON (ADR-134 PR-B): optional JSON-encoded
	// dispatch.RetryPolicy. Lazy-decoded by the drain via
	// state.Invocation.RetryPolicy().
	RetryPolicyJSON json.RawMessage `json:"retry_policy,omitempty"`
	// ResultRetentionUntil (ADR-134 PR-B): optional explicit
	// retention horizon. NULL means "use the plan default"
	// (Limits.MaxAsyncResultRetentionSeconds).
	ResultRetentionUntil *time.Time `json:"result_retention_until,omitempty"`
	// LastReplayedAt (ADR-134 PR-C): when this row was most
	// recently replayed from a dead_letter parent via
	// POST /v1/apps/{slug}/queues/dead_letter/{id}/replay. NULL
	// until the first replay.
	LastReplayedAt         *time.Time `json:"last_replayed_at,omitempty"`
	OnSuccessDestinationID string     `json:"on_success_destination_id,omitempty"`
	OnFailureDestinationID string     `json:"on_failure_destination_id,omitempty"`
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

// --- Issue #791 — cron run history ----------------------------------

// CronRunOutcome is the normalized result of a single cron fire. It
// mirrors state.InvocationOutcome plus the synthetic "running" value
// the API substitutes for a NULL outcome, so a client never has to
// handle an empty string.
type CronRunOutcome string

const (
	// CronRunSuccess — the fire completed.
	CronRunSuccess CronRunOutcome = "success"
	// CronRunFailed — the fire failed permanently for a reason other
	// than a deadline.
	CronRunFailed CronRunOutcome = "failed"
	// CronRunTimeout — the fire exceeded its deadline (gateway 504 or
	// an expired dispatch lease).
	CronRunTimeout CronRunOutcome = "timeout"
	// CronRunDeadLetter — the per-plan retry budget was exhausted.
	CronRunDeadLetter CronRunOutcome = "dead_letter"
	// CronRunCancelled — a deployment-attached command was cancelled.
	CronRunCancelled CronRunOutcome = "cancelled"
	// CronRunUncertain — delivery may have reached the app, but no
	// completion receipt arrived and the policy held the result.
	CronRunUncertain CronRunOutcome = "uncertain"
	// CronRunRunning — the fire is still in flight (the underlying
	// invocation row is non-terminal and carries no outcome).
	CronRunRunning CronRunOutcome = "running"
)

// CronRun is one row of a cron's execution history: GET
// /v1/crons/{id}/runs. HTTP schedules project invocations; command schedules
// project deployment-attached app tasks.
//
// Deliberately NOT the full Invocation shape. A cron run is a narrow
// question — did it work, when, and for how long — and the caller
// should not have to know that runs are stored as invocations, nor
// subtract two timestamps to get a duration. Keeping the projection
// separate also means the invocations row can gain or lose fields
// without churning the cron surface.
type CronRun struct {
	ID string `json:"id"`
	// StartedAt is the underlying invocation/task's created_at — when the
	// cron fired, not when the app began executing.
	StartedAt   time.Time  `json:"started_at"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	// DurationMs is completed_at - started_at, computed server-side.
	// nil while the run is still in flight.
	DurationMs *int64         `json:"duration_ms,omitempty"`
	Outcome    CronRunOutcome `json:"outcome"`
	// Attempts is the dispatch count; > 1 means the row was retried.
	Attempts   int    `json:"attempts"`
	InstanceID string `json:"instance_id,omitempty"`
	TaskID     string `json:"task_id,omitempty"`
	// Error is the operator-facing failure text. Unstructured and
	// unversioned — branch on Outcome, never on this string.
	Error string `json:"error,omitempty"`
}

// ListCronRunsResponse is the wire shape for GET /v1/crons/{id}/runs.
// Ordered newest-first; page with ?before=<id of the last row>.
type ListCronRunsResponse struct {
	Runs []CronRun `json:"runs"`
}

// FireCronResponse is the 202 body for POST /v1/crons/{id}/run
// (ADR-090 PR-C). The endpoint is asynchronous — apid inserts a
// pending row into cron_fire_now_requests and emits db.NotifyCronRunNow,
// then returns 202 immediately. schedd's fire-now consumer
// (pkg/sched/fire_now.go) processes the row in its own process and
// stamps the terminal status.
//
// RequestID is the cron_fire_now_requests.id; clients use it to
// poll the row's status (future GET /v1/cron-fire-now-requests/{id})
// or to correlate the audit-event stream (`cron.fired.manually`)
// back to their request. Status starts at "pending" — terminal
// values are "succeeded" or "failed". Managed exclusive command crons set
// OperationID on acceptance and TaskID once their owned AppTask is created.
type FireCronResponse struct {
	RequestID string `json:"request_id"`
	CronID    string `json:"cron_id"`
	Status    string `json:"status"`
}

// FireCronRequestResponse is the read shape for the row that backs
// `GET /v1/cron-fire-now-requests/{request_id}` (issue #791 PR-D /
// ADR-090 §Sub-decision 7). Nullable fields are *string so a pending
// row does NOT serialise a zero timestamp as a literal
// "0001-01-01T00:00:00Z".
//
// Polling contract: clients should poll until Status is one of the
// terminal values {succeeded, failed, cancelled}. The schedd fire-now
// consumer populates FinishedAt + Error and either InvocationID (legacy HTTP
// crons), OperationID (managed exclusive HTTP or command crons), or TaskID.
type FireCronRequestResponse struct {
	RequestID    string  `json:"request_id"`
	CronID       string  `json:"cron_id"`
	Status       string  `json:"status"`
	RequestedAt  string  `json:"requested_at"`          // RFC3339Nano UTC
	FinishedAt   *string `json:"finished_at,omitempty"` // RFC3339Nano UTC or null
	InvocationID *string `json:"invocation_id,omitempty"`
	OperationID  *string `json:"operation_id,omitempty"`
	TaskID       *string `json:"task_id,omitempty"`
	Error        *string `json:"error,omitempty"`
	AccountID    string  `json:"account_id"`
}

// --- Issue #394 — queue introspection -------------------------------
//
// QueueStateResponse is the read-only depth/stats contract for
// GET /v1/apps/{slug}/queues/state. NO lease is acquired by calling
// this endpoint. PlanCap is the static per-plan MaxQueueDepth so
// dashboards can render "depth / cap" without a second lookup.
//
// Wire-shape note on plan downgrades: PlanCap reflects the *current*
// account plan's cap at read time. After a downgrade (e.g. Pro
// MaxQueueDepth=25 → Free MaxQueueDepth=0), a customer whose queue
// has not yet drained will see `Plan: "free"` + `PlanCap: 0` +
// `Depth: <5-or-whatever>` — a "you have messages but no cap" wire
// shape. The dashboard surface should display the post-downgrade
// `PlanCap` as the *enforceable* cap and surface "over limit after
// downgrade" if `Depth > PlanCap`. Documented in the README so the
// dashboard team knows to mirror it.
//
// OldestPendingAt / OldestPendingAgeSeconds are omitted when the queue
// is empty (zero value); clients should treat absence as "no backlog".
type QueueStateResponse struct {
	AppSlug                 string     `json:"app_slug"`
	Plan                    string     `json:"plan"`
	PlanCap                 int        `json:"plan_cap"`
	Depth                   int        `json:"depth"`
	InFlight                int        `json:"in_flight"`
	OldestPendingAt         *time.Time `json:"oldest_pending_at,omitempty"`
	OldestPendingAgeSeconds *int64     `json:"oldest_pending_age_seconds,omitempty"`
	GeneratedAt             time.Time  `json:"generated_at"`
	// BacklogBySource is every pending or in-delivery invocation of the app
	// per source (async_invoke, inbound_webhook, queue, ...), so async work
	// waiting for the scheduler is visible beside the queue's depth. Omitted
	// when nothing waits or the server cannot read it.
	BacklogBySource map[string]int64 `json:"backlog_by_source,omitempty"`
}

// QueuePeekMessage is one pending row returned by GET .../queues/peek.
// The handler does NOT acquire a lease and does NOT increment attempts —
// repeated peeks leave the underlying state byte-identical. Payload
// is rendered as a JSON string (the stored column is jsonb, surfaced
// verbatim) so callers can decode with their preferred JSON lib.
//
// LastError omits when the row has not yet failed (most rows in a
// healthy queue). Pending rows can carry a last_error if they were
// transiently failed and re-queued before being claimed again.
type QueuePeekMessage struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Attempts  int       `json:"attempts"`
	Payload   string    `json:"payload"`
	LastError string    `json:"last_error,omitempty"`
}

// QueuePeekResponse is the paginated contract. NextBefore is the
// id (UUID) of the LAST row in the returned page — invariant across
// endpoints: it is always "rows[len-1].ID in the order returned", not
// an anchor in some sort direction. Pass it as `?before=<id>` on the
// next call. Empty NextBefore means "no more pages" (caller stops).
// Caveat: NextBefore being present does NOT guarantee more rows
// exist — if the underlying table has exactly `limit` rows, the
// handler emits NextBefore and the next request returns empty.
// Clients must continue until NextBefore is absent on an empty list.
type QueuePeekResponse struct {
	AppSlug    string             `json:"app_slug"`
	Messages   []QueuePeekMessage `json:"messages"`
	NextBefore string             `json:"next_before,omitempty"`
}

// QueueDeadLetterMessage is one row that exhausted its plan's retry
// budget (state='dead_letter'). FailedAt is the moment the drain
// transitioned the row to terminal (== state.Invocation.CompletedAt).
// LastError is the most recent failure; Payload is preserved verbatim
// so an operator can replay it as a fresh send if needed.
//
// LastError has no omitempty: a dead-letter row that exhausted its
// retry budget ALWAYS carries a last_error (that's what dead-letter
// means). An absent last_error here would be a bug — pin it as
// required so a regression that drops it surfaces at PR review.
type QueueDeadLetterMessage struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	FailedAt  time.Time `json:"failed_at"`
	Attempts  int       `json:"attempts"`
	LastError string    `json:"last_error"`
	Payload   string    `json:"payload"`
}

// QueueDeadLetterResponse is the paginated contract for
// GET /v1/apps/{slug}/queues/dead_letter. Same cursor convention as
// QueuePeekResponse (NextBefore = last id, `?before=<id>` for the next
// page). Rows are ordered newest-first (created_at DESC) so operators
// see the most recent failures at the top.
type QueueDeadLetterResponse struct {
	AppSlug    string                   `json:"app_slug"`
	Messages   []QueueDeadLetterMessage `json:"messages"`
	NextBefore string                   `json:"next_before,omitempty"`
}

// DeadLetterEvent is the unified app-level DLQ contract. Payload and headers
// are JSON values preserved from the source queue, broker record, or webhook
// delivery.
type DeadLetterEvent struct {
	ID            string          `json:"id"`
	AppID         string          `json:"app_id,omitempty"`
	AppSlug       string          `json:"app_slug,omitempty"`
	Source        string          `json:"source"`
	SourceID      string          `json:"source_id"`
	Origin        string          `json:"origin,omitempty"`
	TriggerID     string          `json:"trigger_id,omitempty"`
	Payload       json.RawMessage `json:"payload"`
	Headers       json.RawMessage `json:"headers"`
	ErrorKind     string          `json:"error_kind"`
	ErrorDetail   json.RawMessage `json:"error_detail"`
	RetryCount    int             `json:"retry_count"`
	FirstFailedAt time.Time       `json:"first_failed_at"`
	LastFailedAt  time.Time       `json:"last_failed_at"`
	ReplayedAt    *time.Time      `json:"replayed_at,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	// ReplayCount and LastReplayedAt report earlier replays of an invocation
	// entry. A replay that fails again reopens the same entry (replayed_at
	// clears so it can be replayed again); these keep the history visible.
	// Set by the single-entry read only.
	ReplayCount    int64      `json:"replay_count,omitempty"`
	LastReplayedAt *time.Time `json:"last_replayed_at,omitempty"`
}

type DeadLetterEventsResponse struct {
	AppSlug    string            `json:"app_slug"`
	Events     []DeadLetterEvent `json:"events"`
	NextBefore string            `json:"next_before,omitempty"`
}

// DeadLetterReplayAllResponse reports how many pending unified dead-letter
// events were atomically reset for an app.
type DeadLetterReplayAllResponse struct {
	AppSlug  string `json:"app_slug"`
	Replayed int    `json:"replayed"`
}

// DeadLetterPurgeResponse reports how many unified ledger rows were removed.
type DeadLetterPurgeResponse struct {
	AppSlug string `json:"app_slug"`
	Purged  int    `json:"purged"`
}

// AccountDeadLetterEventsResponse is the account-wide failed-events page.
// Unlike the app-scoped response it has no single app_slug because a page can
// contain app-owned events as well as account-owned job runs.
type AccountDeadLetterEventsResponse struct {
	Events     []DeadLetterEvent `json:"events"`
	NextBefore string            `json:"next_before,omitempty"`
}

// AccountDeadLetterReplayAllResponse reports account-wide replay progress.
type AccountDeadLetterReplayAllResponse struct {
	Replayed int `json:"replayed"`
}

// AccountDeadLetterPurgeResponse reports account-wide purge progress.
type AccountDeadLetterPurgeResponse struct {
	Purged int `json:"purged"`
}

// --- IAM-4 (ADR-035) — auth audit event surface -----------------------------
//
// AuditEventResponse is one row of the customer's own security event
// timeline. The kind taxonomy is documented in
// docs/adr/035-auth-audit-events.md; common values include
// "auth.login", "auth.logout", "key.created", "key.deleted",
// "secret.set", "secret.deleted", "secret.rotated",
// "account.plan_changed",
// "account.deletion_scheduled", "account.deletion_restored".
//
// ADR-089 PR-A: "secret.rotated" joins the kind vocabulary. It is
// emitted by the per-secret rotate handler (PR-B) when the row
// already had a value (rotation, not first-time set) and by
// pkg/rekey.Replayer when the background re-seal pass rewrites a
// row's ciphertext. The two cases are distinguished by the
// audit_log.actor column ("apid" for user-initiated, "rekey"
// for background) — see ADR-089 D2.
//
// Subject is the account_id the event was recorded against (string,
// not the raw uuid UUID type — pkg/api stays string-typed for wire
// stability). Data is the raw jsonb the apid auditor wrote; the schema
// varies by kind and is documented per-kind in the ADR.
type AuditEventResponse struct {
	ID      string `json:"id"`    // bigint as string
	At      string `json:"at"`    // RFC 3339
	Actor   string `json:"actor"` // "apid" today; "schedd" for state-transition events
	Kind    string `json:"kind"`
	Subject string `json:"subject,omitempty"` // account_id (uuid string form)
	// Severity (Mega-PR B) is the highest-severity classification
	// for stateless.advisory rows; "" for all other kinds. Carried
	// at the top level so an SDK consumer can triage rows without
	// re-parsing the data JSONB blob — the data.severity field is
	// still the canonical storage shape, but the SDK shouldn't have
	// to know the kind-specific schema to learn the severity.
	// omitempty: pre-PR-427 rows and non-stateless kinds render
	// with no Severity field at all (backwards-compatible wire).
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

// --- audit_log (issue #755 / PR-6) ---------------------------------------
//
// AuditLogEntry is the wire shape for one row of the FK-free audit_log
// table (migrations/00163_audit_log.sql). Distinct from
// AuditEventResponse on three load-bearing axes:
//
//   - ID is a UUID, not a bigint — the table uses uuid.UUID PK so the
//     row outlives a deleted accounts row.
//   - AccountID is a UUID rendered as a canonical-hyphenated string
//     (matches uuid.UUID.String()). It is omitempty: anonymous rows
//     (account_id IS NULL, e.g. background activity) render without
//     an AccountID field on the wire.
//   - AccountEmail is the verbatim email captured at copy-time inside
//     PgStore.DeleteAccount / MemStore.DeleteAccount. It is omitempty:
//     anonymous rows have no email, and the regulator can still read
//     them with an empty AccountEmail field. Empty string == "no
//     customer-context at the moment of emission".
//
// Data is the raw jsonb payload; kind-specific schemas are documented
// per-kind in the ADR. ReceivedAt is RFC 3339 so the dashboard's
// "newest first" sort stays correct across timezones.
type AuditLogEntry struct {
	ID           string          `json:"id"` // uuid canonical form
	Kind         string          `json:"kind"`
	AccountID    string          `json:"account_id,omitempty"`    // uuid canonical; absent on anonymous rows
	AccountEmail string          `json:"account_email,omitempty"` // captured at copy-time
	Actor        string          `json:"actor,omitempty"`
	ReceivedAt   string          `json:"received_at"` // RFC 3339
	Data         json.RawMessage `json:"data,omitempty"`
}

// ListAuditLogResponse is the wire shape for GET /v1/audit-log and
// GET /v1/audit-log/all. Entries are newest-first
// (received_at DESC, id DESC) per the audit_log_received_at_idx so the
// dashboard can render top-of-list without re-sorting. Limit echoes
// the effective limit applied by the handler (capped at
// listAuditLogLimitMax). NextBefore is an opaque compound cursor for
// the next older page; it is omitted when this page reaches the end.
type ListAuditLogResponse struct {
	Entries    []AuditLogEntry `json:"entries"`
	Limit      int             `json:"limit"`
	NextBefore string          `json:"next_before,omitempty"`
}

// ActivityActorResponse is the captured identity shown beside one global
// organization activity item. Label remains useful after an account or API
// key is removed; AccountID is present only for human actors known locally.
type ActivityActorResponse struct {
	Type      string `json:"type"`
	Label     string `json:"label"`
	AccountID string `json:"account_id,omitempty"`
}

// ActivityResourceResponse identifies the primary object affected by an
// activity item. ID may be absent for an external resource such as a domain.
type ActivityResourceResponse struct {
	Type  string `json:"type"`
	ID    string `json:"id,omitempty"`
	Label string `json:"label"`
}

// OrgActivityResponse is one safe, display-ready entry in an organization's
// unified infrastructure history. Data contains kind-specific non-secret
// metadata; clients must tolerate keys they do not recognize.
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

// ListOrgActivityResponse is a newest-first keyset page. NextBefore is opaque;
// pass it back unchanged as the before query parameter.
type ListOrgActivityResponse struct {
	Items      []OrgActivityResponse `json:"items"`
	NextBefore string                `json:"next_before,omitempty"`
}

// --- GitHub install bind picker (PR-B; §11) ---------------------------------
//
// InstallBindRequest is the body for both POST /v1/install/repos/list
// and POST /v1/apps/{slug}/install/bind. ProductionBranch is
// optional — when omitted, githubd uses the install's default_branch
// from /installations/{id}.
//
// RepoFullName matches GitHub's owner/name shape (e.g. "octocat/
// hello-world"). The pattern is enforced server-side in handlers_install_github.go
// but kept loose here so the SDK can serialise any GitHub-shaped
// string the dashboard holds.
type InstallBindRequest struct {
	InstallationID   int64             `json:"installation_id"`
	RepoFullName     string            `json:"repo_full_name"`
	ProductionBranch string            `json:"production_branch,omitempty"`
	DeployBranches   map[string]string `json:"deploy_branches,omitempty"`
}

// InstallBindResponse is the body the dashboard parses after a
// successful bind. BindingID is the deterministic
// "bind-<appID>-<repo>" form RealService.BindAppRepo emits; audit
// log entries reference it directly.
type InstallBindResponse struct {
	BindingID        string            `json:"binding_id"`
	RepoFullName     string            `json:"repo_full_name"`
	ProductionBranch string            `json:"production_branch"`
	DeployBranches   map[string]string `json:"deploy_branches,omitempty"`
}

// RepoResponse is one repo visible to the user's GitHub App
// installation, as returned by githubd's
// /user/installations/{id}/repositories. Carries only the fields the
// dashboard bind picker renders; no nested owner object (the
// install URL already disambiguates).
type RepoResponse struct {
	ID            int64  `json:"id"`
	FullName      string `json:"full_name"`
	DefaultBranch string `json:"default_branch"`
	Private       bool   `json:"private"`
}

// PreAuthObservationsResponse reports observe-mode decisions over a bounded
// time range. A result count is the final gateway response to a request that
// would have been blocked; a 2xx result is only a possible false-positive
// signal, not proof that the requester was legitimate.
type PreAuthObservationsResponse struct {
	AppID    string                     `json:"app_id"`
	Range    string                     `json:"range"`
	Source   string                     `json:"source"`
	AsOf     string                     `json:"as_of"`
	Policies []PreAuthPolicyObservation `json:"policies"`
	// Suggestion is present only for an observe-mode guard with a healthy
	// metrics source. It is advice; nothing is applied automatically.
	Suggestion *PreAuthEnforcementSuggestion `json:"suggestion,omitempty"`
}

// PreAuthEnforcementSuggestion says whether an observe-mode guard looks safe
// to switch to enforce, judged on the response range (ADR-829 amendment 1).
type PreAuthEnforcementSuggestion struct {
	Status string `json:"status"` // ready | review | insufficient_data
	Reason string `json:"reason"`
	// Requests is every gateway request to the app in the range.
	Requests int64 `json:"requests"`
	// WouldBlock and WouldBlockSucceeded sum the app and route policies;
	// succeeded counts 2xx and 3xx final responses.
	WouldBlock          int64 `json:"would_block"`
	WouldBlockSucceeded int64 `json:"would_block_succeeded"`
}

const (
	PreAuthSuggestionReady            = "ready"
	PreAuthSuggestionReview           = "review"
	PreAuthSuggestionInsufficientData = "insufficient_data"
)

// SuggestPreAuthEnforcement judges an observe-mode guard from one range of
// observations. Enforce is "ready" only when the range is long enough, the app
// saw enough traffic, and no request the guard would have blocked succeeded.
func SuggestPreAuthEnforcement(rng string, requests int64, policies []PreAuthPolicyObservation) PreAuthEnforcementSuggestion {
	s := PreAuthEnforcementSuggestion{Requests: requests}
	for _, p := range policies {
		if p.Kind != "app" && p.Kind != "route" {
			continue
		}
		s.WouldBlock += p.WouldBlock
		s.WouldBlockSucceeded += p.Result2xx + p.Result3xx
	}
	switch {
	case !slices.Contains(PreAuthSuggestionRanges, rng):
		s.Status = PreAuthSuggestionInsufficientData
		s.Reason = "judge enforcement on a range of 24h or longer"
	case requests < PreAuthSuggestionMinRequests:
		s.Status = PreAuthSuggestionInsufficientData
		s.Reason = fmt.Sprintf("only %d requests in %s; at least %d are needed", requests, rng, PreAuthSuggestionMinRequests)
	case s.WouldBlockSucceeded > 0:
		s.Status = PreAuthSuggestionReview
		s.Reason = fmt.Sprintf("enforce would have rejected %d requests that succeeded; raise requests_per_second or burst, or add route overrides, before enforcing", s.WouldBlockSucceeded)
	default:
		s.Status = PreAuthSuggestionReady
		s.Reason = fmt.Sprintf("enforce would have rejected %d of %d requests in %s, none of which succeeded", s.WouldBlock, requests, rng)
	}
	return s
}

type PreAuthPolicyObservation struct {
	PolicyID        string `json:"policy_id"`
	Kind            string `json:"kind"` // app | route | failures | targets
	Method          string `json:"method,omitempty"`
	Path            string `json:"path,omitempty"`
	WouldBlock      int64  `json:"would_block"`
	Result2xx       int64  `json:"result_2xx"`
	Result3xx       int64  `json:"result_3xx"`
	Result4xx       int64  `json:"result_4xx"`
	Result5xx       int64  `json:"result_5xx"`
	ResultUnknown   int64  `json:"result_unknown"`
	TargetFailures  int64  `json:"target_failures,omitempty"`
	TargetThreshold int64  `json:"target_threshold,omitempty"`
	TargetMissing   int64  `json:"target_missing,omitempty"`
	TargetInvalid   int64  `json:"target_invalid,omitempty"`
	TargetFallback  int64  `json:"target_fallback,omitempty"`
}

// AppMetricsResponse is the per-app metrics payload returned by
// GET /v1/apps/{slug}/metrics?range= (issue #273 / ADR-042).
//
// Time-windowed via the `range` query param (closed vocabulary, see
// server handler). When the underlying Prometheus client is
// unavailable, every numeric field is zero and Source is prefixed
// with "degraded: <reason>" — same contract as the public status
// page so the dashboard has one empty-state path.
//
// All percentage fields are clamped to [0, 100]; all latency
// fields are milliseconds ≥ 0. NaN/Inf come back as zero — see
// the server handler for the guard order.
// FleetWakeP95MinSamples is the fewest wakes a fleet wake p95 is quoted
// from; the public status page's wake query uses the same floor.
const FleetWakeP95MinSamples = 20

type AppMetricsResponse struct {
	AppID  string `json:"app_id"`
	Range  string `json:"range"`  // echoed window, e.g. "5m"
	Source string `json:"source"` // "prometheus" on success, "degraded: <err>" otherwise
	AsOf   string `json:"as_of"`  // RFC3339Nano UTC; latest Prometheus scrape, or request time when unavailable
	// RequestCount is the count of gateway_requests_total{app} over the
	// window. Drives the empty-state message: 0 means "no requests in
	// the last 5m" rather than a row of zeros.
	RequestCount int64 `json:"request_count"`
	// LatencyP50MS / P95MS / P99MS are histogram_quantile(q) over
	// the 2xx class only — failures surface separately as
	// ErrorRatePct. NaN from histogram_quantile on an empty window
	// is coerced to 0 by the handler.
	LatencyP50MS float64 `json:"latency_p50_ms"`
	LatencyP95MS float64 `json:"latency_p95_ms"`
	LatencyP99MS float64 `json:"latency_p99_ms"`
	// ErrorRatePct is the share of 5xx requests in the window. Client-caused
	// 4xx responses remain diagnostic and do not consume availability budget.
	ErrorRatePct float64 `json:"error_rate_pct"`
	// ColdStartPct is the share of requests that triggered a cold
	// boot (the WakeGate leader — see ADR-042 §cold semantics).
	// Followers waiting on the gate show as zero cold contribution
	// but their wait is visible via gateway_wake_queue_wait_seconds
	// on the §12 dashboard.
	ColdStartPct float64 `json:"cold_start_pct"`
	// WakeP95MS is the FLEET wake p95 (gateway_wake_latency_seconds
	// is unlabeled — there is no per-app wake histogram). Labelled
	// as such in the UI; here it's named plainly because the
	// dashboard copy does the labelling.
	WakeP95MS float64 `json:"wake_p95_ms"`
	// WakeSamples is the number of fleet wakes WakeP95MS was computed from.
	// Below FleetWakeP95MinSamples the p95 is not meaningful (one slow wake
	// in four made it 18 s) and clients show it as unavailable, as the
	// status page does (Hunt 12 H12-40). Nil when the count is unknown.
	WakeSamples *int64 `json:"wake_samples,omitempty"`
	// AppWakeP95MS is this app's own wake p95
	// (gateway_app_wake_latency_seconds), and AppWakeSamples the wakes it
	// was computed from. Below FleetWakeP95MinSamples clients show it as
	// unavailable. Nil when the gateway does not export the series yet
	// (Observe audit 2026-11-21, finding 6).
	AppWakeP95MS   *float64 `json:"app_wake_p95_ms,omitempty"`
	AppWakeSamples *int64   `json:"app_wake_samples,omitempty"`
	// QueueDepth (issue #1233 / ADR-123) is the current waiters
	// in the per-app wake gate queue, sourced from
	// gateway_queue_depth{app}. Bounded by per-plan MaxQueueDepth
	// (Hobby 5 / Pro 25 / Scale 100). The alert preset
	// queue_backlog_growing uses this via the evaluator's
	// queue_depth metric branch; the public metrics endpoint
	// surfaces it for dashboard parity.
	QueueDepth int64 `json:"queue_depth"`
	// EgressBytes (ADR-046, step 10) is the total
	// per-app egress byte delta over the window,
	// queried from vmmd_egress_net_tx_bytes_total{app}
	// (the Prometheus mirror of usage_minutes.net_tx_bytes;
	// the gateway-side tx_bytes mirror lands in PR-2).
	// Observational only; billing uses durable usage_minutes rows, never this
	// Prometheus projection. 0 when Prometheus
	// is degraded or the metric hasn't been emitted yet.
	// Unit: interface bytes (includes framing). The
	// billing unit is canonical interface bytes; this field reports the
	// Prometheus counter verbatim.
	EgressBytes int64 `json:"egress_bytes"`
	// TxBytes (ADR-046 PR-2 / issue #415 PR-2) is the
	// gateway-side mirror of EgressBytes. Source:
	// gateway_egress_tx_bytes_total{app} (the byte
	// counter drained from the per-instance ring by
	// pkg/gateway/egressgrpc/server.go; the
	// gateway-side stream consumer in
	// cmd/gatewayd-internal/egress_grpc.go feeds the
	// counter). Same window semantics as EgressBytes;
	// the dashboard surfaces both columns so operators
	// can see gateway-side vs schedd-side independently
	// (a divergence indicates the EgressSink ring is
	// dropping bytes or the gRPC stream is wedged).
	// 0 when Prometheus is degraded or the gateway
	// hasn't drained yet. Unit: interface bytes
	// (includes framing).
	TxBytes int64 `json:"tx_bytes"`
	// Routes (ADR-093) is the per-route breakdown for opt-in apps
	// (apps.route_metrics_enabled=true). nil when the app is not
	// opt-in — the dashboard distinguishes "feature off" (Routes
	// absent) from "feature on, no traffic" (Routes = []). Each
	// row is the bounded detail from the gatewayd-internal
	// in-memory reader: max 50 distinct routes + the
	// __route_other__ overflow bucket. The route label is
	// method + raw path (pre-rewrite, ADR-093 D6). The shape
	// matches the existing field-level `x-since: "2026-08"`
	// header convention so the SDK generator picks it up
	// automatically.
	Routes []RouteRow `json:"routes,omitempty"`

	// Wakes24h is the count of wake.boot_started events the
	// schedd recorded for this app in the trailing 24 hours.
	// Sourced from the events table (count over
	// kind='wake.boot_started' AND app_id=$1 AND
	// at >= now() - interval '24 hours'). The (data->>'app_id')
	// predicate is NOT covered by the existing events_wake_id_idx
	// jsonb expression index (migration 00114 indexes
	// data->>'wake_id'); on a Scale-tier app with a large fleet
	// the underlying query can seq-scan the trailing event rows.
	// Best-effort: 0 when Prometheus is degraded, the events
	// row hasn't been written, or the store query fails. The
	// customer-facing dashboard surfaces this as the "wakes
	// today" line item; combined with ColdStartPct it answers
	// "is my app wake-bound or sleep-bound". The pre-ADR-123
	// fleet renders this as 0 because pre-PR-A boot_started
	// rows carry no app_id field — same posture as the
	// wake-timeline view's `WakeCountWithMeta` denominator at
	// cmd/apid/handlers_dashboard.go:2659.
	Wakes24h int64 `json:"wakes_24h,omitempty"`

	// CacheHitRatePct is the share of cache-eligible requests served
	// from gateway_response_cache (ADR-122) over the selected window.
	// It is absent when the app has no cache telemetry in the window;
	// an absent value is intentionally distinct from an observed 0%.
	CacheHitRatePct *float64 `json:"cache_hit_rate_pct,omitempty"`

	// ErrorBudgetPct is the remaining API-availability error budget
	// as a percentage (0 = exhausted, 100 = full) over the selected
	// window. It is absent when the app has no requests in the window;
	// an absent value is intentionally distinct from an observed
	// exhausted budget. The current API-availability target is 99.5%.
	ErrorBudgetPct *float64 `json:"error_budget_pct,omitempty"`
}

// RouteRow is the per-route detail row returned by the
// gatewayd-internal control-listener reader at
// GET /v1/internal/apps/{slug}/routes (ADR-093). The same
// structure is wrapped in AppMetricsResponse.Routes by the apid
// handler. `Route` is the label exactly as emitted on the
// Prometheus side (method + raw path, or __route_other__ for the
// overflow bucket). All latency fields are milliseconds ≥ 0;
// NaN/Inf are coerced to 0 by the reader — same contract as the
// AppMetricsResponse histograms.
type RouteRow struct {
	// Route is the bounded label: "GET /users/4f8a" for an
	// admitted route, or "__route_other__" for the overflow
	// bucket. The two reserved labels ("" and "__route_other__")
	// are surfaced verbatim so dashboards can render the
	// wildcard-route signal honestly.
	Route string `json:"route"`
	// Count is the number of requests observed in the window.
	Count uint64 `json:"count"`
	// P50MS / P95MS / P99MS are histogram_quantile over the
	// full request duration (status-agnostic — failures are
	// included, not excluded, so the percentile is the
	// latency-percentile the customer actually experiences).
	// The histogram is gateway_request_duration_seconds{app,
	// route, class} (ADR-093 D4), summed across all classes
	// for the row.
	P50MS float64 `json:"p50_ms"`
	P95MS float64 `json:"p95_ms"`
	P99MS float64 `json:"p99_ms"`
	// ErrorPct is the share of requests with status ≥ 400 in
	// the window. Computed from
	// gateway_request_failures_total{app, route, code} /
	// gateway_requests_total{app, route}, code ≥ 400 summed.
	ErrorPct float64 `json:"error_pct"`
}

// AppRoutesResponse is the fleet route snapshot returned by
// GET /v1/apps/{slug}/routes (ADR-093 / issue #2416). Production reads a
// bounded Prometheus union across all active compute collectors. Source and
// collector counts distinguish healthy no traffic, partial telemetry, and a
// total bridge failure. Single-box development retains the loopback gateway
// control endpoint when Prometheus is not configured.
type AppRoutesResponse struct {
	Scope         string     `json:"scope,omitempty"`
	ProjectID     string     `json:"project_id,omitempty"`
	EnvironmentID string     `json:"environment_id,omitempty"`
	Coverage      string     `json:"coverage,omitempty"`
	WindowStart   *time.Time `json:"window_start,omitempty"`
	WindowEnd     *time.Time `json:"window_end,omitempty"`
	Slug          string     `json:"slug"`
	AppID         string     `json:"app_id,omitempty"`
	Routes        []string   `json:"routes"`
	// RetainedOnlyRoutes is the subset contributed only by the durable discovery catalog.
	RetainedOnlyRoutes []string `json:"retained_only_routes,omitempty"`
	Source             string   `json:"source"`
	CollectorsExpected int      `json:"collectors_expected"`
	CollectorsHealthy  int      `json:"collectors_healthy"`
	// CapHit reports a known truncation in either source.
	CapHit         bool `json:"cap_hit"`
	ObservedCapHit bool `json:"observed_cap_hit,omitempty"`
	RetainedCapHit bool `json:"retained_cap_hit,omitempty"`
}

// RequestAuditRecord is one exact, opt-in gateway observation returned by
// GET /v1/apps/{slug}/audit/requests. Business actor/action are deliberately
// absent; consumer and tenant IDs are only present when platform-verified.
type RequestAuditRecord struct {
	EventID          string    `json:"event_id"`
	AccountID        string    `json:"account_id"`
	AppID            string    `json:"app_id"`
	ConsumerID       string    `json:"consumer_id,omitempty"`
	PlatformTenantID string    `json:"platform_tenant_id,omitempty"`
	RouteTemplate    string    `json:"route_template"`
	Method           string    `json:"method"`
	HTTPStatus       int       `json:"http_status"`
	LatencyMS        int       `json:"latency_ms"`
	TraceID          string    `json:"trace_id,omitempty"`
	DeploymentID     string    `json:"deployment_id,omitempty"`
	CommitSHA        string    `json:"commit_sha,omitempty"`
	OccurredAt       time.Time `json:"occurred_at"`
	RequestID        string    `json:"request_id,omitempty"`
	SourceIP         string    `json:"source_ip,omitempty"`
}

// RequestAuditListResponse is a bounded, exact gateway-request window.
type RequestAuditListResponse struct {
	AppID   string               `json:"app_id"`
	Records []RequestAuditRecord `json:"records"`
	Since   time.Time            `json:"since"`
	Until   time.Time            `json:"until"`
}

// DiscoveredAPIRoute is one bounded, durable route candidate. Counts are
// idempotent delivered requests, independent of exact audit retention.
type DiscoveredAPIRoute struct {
	RouteTemplate string    `json:"route_template"`
	FirstSeen     time.Time `json:"first_seen"`
	LastSeen      time.Time `json:"last_seen"`
	RequestCount  int64     `json:"request_count"`
}

// DiscoveredRoutesResponse is the bounded inventory read independent of
// exact request-audit retention.
type DiscoveredRoutesResponse struct {
	AppID  string               `json:"app_id"`
	Routes []DiscoveredAPIRoute `json:"routes"`
	CapHit bool                 `json:"cap_hit"`
	Source string               `json:"source"`
}

const (
	AppRoutesSourceLive        = "live"
	AppRoutesSourcePartial     = "partial"
	AppRoutesSourceUnavailable = "unavailable"
)

// AppStreamingStatus is the per-request streaming classification
// returned by GET /v1/apps/{slug}/streaming-cap (ADR-102 D6). It is
// the wire-level mirror of pkg/gateway.(*Handler).decideStreaming —
// a customer hitting this endpoint sees the same status enum and plan
// cap; a route-aware request shape also resolves the matching gateway
// edge-rule response cap.
//
// Status is one of the api.StreamingStatus* constants. CapKind
// labels the cap source: "plan" means app.Plan.MaxResponseBodyBytes
// (the buffered cap; for non-streaming statuses this is also the
// streaming cap), "endpoint-rule" means a route-aware probe matched
// a kind=limit edge rule with a non-zero MaxBodyBytesStreaming field
// and overrode the plan cap. A plan-level probe or a gatewayd miss
// returns CapKind="plan".
//
// PlanAllowed + FlagEnabled mirror the two booleans that gated the
// decision, so a customer can self-diagnose without a separate
// GET /v1/apps/{slug} round-trip.
type AppStreamingStatus struct {
	AppID        string          `json:"app_id"`
	Status       StreamingStatus `json:"status"`
	EffectiveCap int64           `json:"effective_cap_bytes"`
	PlanCap      int64           `json:"plan_cap_bytes"`
	FlagEnabled  bool            `json:"flag_enabled"`
	PlanAllowed  bool            `json:"plan_allowed"`
	CapKind      string          `json:"cap_kind,omitempty"`
}

// --- Account-scoped metrics rollup (issue #393) --------------------------

// AppsMetricsResponse is the rollup for GET /v1/apps/metrics?range=
// (issue #393) — one call replacing N per-app fan-outs. The wire
// shape mirrors AppMetricsResponse at the row level (each value is
// an AppMetricsResponse) so the SDK can reuse the per-app type for
// row decoding.
//
// Apps is keyed by app_slug so the dashboard can render the rows
// without a parallel /v1/apps lookup. Apps is nil (not {}) when the
// Prometheus client is unavailable — the Source field carries the
// "degraded: <reason>" contract from the per-app handler, so the
// dashboard has one empty-state branch across both endpoints.
//
// Range / Source / AsOf follow the per-app shape exactly. The
// per-app WakeP95MS is the FLEET p95 (gateway_wake_latency_seconds
// is unlabeled) — same here.
type AppsMetricsResponse struct {
	Range  string                        `json:"range"`
	Source string                        `json:"source"`
	AsOf   string                        `json:"as_of"`
	Apps   map[string]AppMetricsResponse `json:"apps"`
}

// --- Customer-facing SLO surface (issue #696 / ADR-082) -----------------

// SLODuration is the shared latency sub-shape used by AppSLOResponse
// and AccountSLOResponse. Three percentiles over the SLO window (2xx
// class only); NaN/Inf from histogram_quantile on an empty window is
// coerced to 0 by the handler (mirrors pkg/appmetrics.SafeFloat).
type SLODuration struct {
	P50MS float64 `json:"p50_ms"`
	P95MS float64 `json:"p95_ms"`
	P99MS float64 `json:"p99_ms"`
}

// SLODefaultWindow is the server's default SLO window when the caller
// omits ?window=. Matches the issue's "default SLO window" framing —
// 24h is the canonical "yesterday's SLO" lookback.
const SLODefaultWindow = "24h"

// sloWindowSet is the closed vocabulary for the SLO `window` query
// param. Strict subset of pkg/appmetrics.Ranges() (which is the
// 7-range /metrics vocabulary) — the /slo endpoints offer only
// customer-facing SLO windows, not the 5m/15m/6h/15d "current slice"
// panels. Everything else is rejected with 400 CodeValidation.
var sloWindowSet = []string{"1h", "24h", "7d"}

// SLORanges returns a copy of the closed SLO window vocabulary. The
// copy mirrors pkg/appmetrics.Ranges()'s "callers can't mutate the
// package state" pattern.
func SLORanges() []string {
	out := make([]string, len(sloWindowSet))
	copy(out, sloWindowSet)
	return out
}

// IsValidSLORange returns true iff rng is in the closed SLO window
// set. The HTTP handler validates ?window= via this helper so the
// SDK and the CLI share the same vocabulary.
func IsValidSLORange(rng string) bool {
	for _, r := range sloWindowSet {
		if r == rng {
			return true
		}
	}
	return false
}

// AppSLOResponse is the per-app SLO panel returned by
// GET /v1/apps/{slug}/slo?window= (issue #696 / ADR-082). Distinct
// from AppMetricsResponse (issue #273): the SLO surface is a
// fixed-window (1h/24h/7d) summary of the customer-facing SLO
// signals, not a 5m slice for the dashboard. The fields overlap
// only on latency percentiles, error rate, and cold-boot rate — the
// remaining fields (wake_queue_p95, throttled_total, instance_hours,
// gb_hours) are net-new per the issue.
//
// Source follows the "degraded: <reason>" contract from
// pkg/appmetrics (so the dashboard and the SDK share one empty-state
// branch across /metrics and /slo). When Prometheus is unreachable,
// every numeric field is zero and Source is prefixed with
// "degraded: <reason>". When Postgres usage-rollup fails but the
// PromQL pass succeeded, only InstanceHours/GBHours are zeroed and
// Source is "degraded: postgres unavailable" — the latency/error/
// cold-boot numbers stay non-zero.
//
// Numeric fields are zero-on-missing except WakeQueueP95MS. That metric is
// intentionally nullable because its source histogram is not tenant-scoped;
// WakeQueueSampleStatus explains whether the value is available, absent, or
// unavailable. The dashboard's "no data" branch renders on
// RequestsTotal == 0 AND InstanceHours == 0 over the longest window.
type AppSLOResponse struct {
	AppID           string      `json:"app_id"`
	AppSlug         string      `json:"app_slug"`
	Window          string      `json:"window"` // echoed window, e.g. "24h"
	Source          string      `json:"source"` // "prometheus" on success, "degraded: <reason>" otherwise
	AsOf            string      `json:"as_of"`  // RFC3339Nano UTC
	RequestDuration SLODuration `json:"request_duration"`
	ErrorRatePct    float64     `json:"error_rate_pct"`
	ColdBootRatePct float64     `json:"cold_boot_rate_pct"`
	InstanceHours   float64     `json:"instance_hours"`
	GBHours         float64     `json:"gb_hours"`
	// The source histogram has no tenant label, so the value is null and the
	// sample status is unavailable until tenant-safe observations exist.
	WakeQueueP95MS        *float64 `json:"wake_queue_p95_ms"`
	WakeQueueSampleStatus string   `json:"wake_queue_sample_status"`
	RequestsTotal         int64    `json:"requests_total"`
	ThrottledTotal        int64    `json:"throttled_total"`
}

// AppWakeTimelineResponse is the JSON mirror of the per-app
// wake-timeline dashboard page (cmd/apid/handlers_dashboard.go:2548).
// The dashboard HTML page keeps its pre-rendered HTML chips
// (RenderTriggerHistogram, RenderWakeTimelineTable); this DTO is the
// wire-friendly mirror a separate frontend agent can consume.
//
// The aggregation math (24h cutoff descending-break, two-denominator
// rule for at-capacity %, em-dash policy) is shared with the HTML
// handler via cmd/apid/handlers_wake_timeline.go::buildWakeTimeline
// — see that helper for the load-bearing invariant.
//
// Plan gate: Hobby+ (PerAppMetricsAllowed). 402 on Free — same code
// as /v1/apps/{slug}/metrics (plan_per_app_metrics_not_allowed). The
// shared accessor means a downgrade between the two endpoints
// flips both at once.
//
// Source conventions:
//   - WakeCount24h: number of instances in the trailing 24h window
//     (descending-cutoff break: the SQL is LIMIT 100, so any sane
//     customer workload lands inside the 24h window — the dashboard
//     never claims "true" 24h since it would need a separate SQL
//     scan; mirrors the JSON endpoint's documented 100-row cap).
//   - WakeCountWithMeta: denominator for AtCapacityPct — the count
//     of those rows where the events.wake.boot_started LEFT JOIN
//     succeeded (pre-ADR-123 fleet rows contribute zero to this
//     numerator but still appear in Rows so the per-row audit
//     trail isn't lossy).
//   - AtCapacityCount / AtCapacityPct: only meaningful when
//     WakeCountWithMeta > 0; 0 otherwise (SafePercent math).
//   - TriggerHistogram: empty map (NOT null) on a fresh app, or a
//     trigger → N count of WakeBootMeta.Trigger values across the
//     meta-bearing rows.
//   - Rows: every instance in the 100-row slice whose StartedAt is
//     within the 24h cutoff, in DESC order. Pre-ADR-123 fleet rows
//     appear with the Trigger/QueuedCount/ReadyInMS fields absent
//     (zero-valued); the dashboard renders em-dash on those — the
//     JSON wire shape uses omitempty so the dashboard SPA can
//     distinguish "absent" (jsonb key missing) from "explicit zero"
//     (jsonb key present and 0).
//
// Wire freshness: AsOf is the handler's local time.Now().UTC() at
// JSON marshal; SQL reads against the events + instances tables
// happen just before, so consumers should treat AsOf as the
// authoritative "as of" instant for the row set.
type AppWakeTimelineResponse struct {
	App                   WakeTimelineApp       `json:"app"`
	WakeCount24h          int                   `json:"wake_count_24h"`
	WakeCountWithMeta     int                   `json:"wake_count_with_meta"`
	AtCapacityCount       int                   `json:"at_capacity_count"`
	AtCapacityPct         float64               `json:"at_capacity_pct"`
	TriggerHistogram      map[string]int        `json:"trigger_histogram"`       // empty map, not nil
	TriggerClassHistogram map[string]int        `json:"trigger_class_histogram"` // empty map, not nil
	Rows                  []WakeTimelineJSONRow `json:"rows"`
	AsOf                  string                `json:"as_of"` // RFC3339Nano UTC
	Page                  *AppWakeHistoryPage   `json:"page,omitempty"`
}

// AppWakeHistoryPage describes one live page of retained instance records.
// Counts and histograms describe this page, not the complete requested range.
type AppWakeHistoryPage struct {
	Mode         string `json:"mode"`
	Since        string `json:"since"`
	Until        string `json:"until"`
	Limit        int    `json:"limit"`
	Cursor       string `json:"cursor,omitempty"`
	NextCursor   string `json:"next_cursor,omitempty"`
	Complete     bool   `json:"complete"`
	SourceStatus string `json:"source_status"`
	CountScope   string `json:"count_scope"`
}

// WakeTimelineApp is the slim per-app DTO embedded inside
// AppWakeTimelineResponse.App. The dashboard's pkg/dashboard
// AppListItem carries template-specific glyph/badge fields (SLO
// badge, StateBadge*, QuotaLabel) — those don't belong on the wire.
// The dashboard SPA only needs the bare identification (slug +
// app_id) plus a couple of status fields for the heading.
//
// Field choices are deliberate:
//   - AppID: needed for client-side cache keys + dashboard "open in
//     gateway" links; same UUID the per-app dashboard header uses.
//   - Slug: the human-readable ID the dashboard already keys by.
//   - Status: optional dashboard-rendered badge (e.g. "active" /
//     "paused"). "" when the apps row has no current deployment.
//   - URL: optional public URL once a deployment is bound; "" until
//     then. Matches the dashboard's apps-list cell.
type WakeTimelineApp struct {
	AppID  string `json:"app_id"`
	Slug   string `json:"slug"`
	Status string `json:"status,omitempty"`
	URL    string `json:"url,omitempty"`
}

// AppUsageSummaryResponse is the wire shape for
// GET /v1/apps/{slug}/usage — per-app billing summary over a
// caller-supplied window (default: trailing 30d). Plan-gated
// Hobby+ (AppUsageSummaryAllowed). Free falls through with
// plan_app_usage_summary_not_allowed.
//
// Field-by-field:
//   - PeriodStart / PeriodEnd: half-open [PeriodStart, PeriodEnd)
//     window in UTC. Snapped to UTC midnight on the inclusive end
//     (the handler clamps; this struct just records what was
//     rolled up).
//   - MBSeconds + GBHours: rollup of usage_minutes.mb_seconds for
//     this app in the window. GBHours is the rounded float
//     (6-decimal precision — mirrors MonthlyUsageGB's rounding).
//   - Requests / TxBytes: cumulative HTTP activity (informational).
//   - BuilderSeconds: wall-clock seconds of the app's builds that
//     finished in the window (informational — a dashboard sidebar line).
//   - ColdBootCount: WAKE_RESTORE→WAKE_COLD_BOOT transitions.
//   - PlanIncludedGBHours: echoed from acct.Plan.PlanIncludedGBHours()
//     so the dashboard can render the included-band badge without
//     a second round-trip.
//   - OverageGBHours: always 0. Overage is billed per account: every
//     app shares the plan allowance, so one app's usage has no overage
//     of its own. Kept for older clients; GET /v1/usage/summary reports
//     the account's billed overage (ADR-20261101113742).
//   - Source: "usage_minutes" today (13-month retention).
//     "usage_daily" / "mixed" land with the trail-period reader
//     follow-up — same wire shape, no migration needed.
//   - AsOf: RFC3339Nano UTC stamping the envelope's authoritative
//     "as of" instant.
type AppUsageSummaryResponse struct {
	Slug        string    `json:"slug"`
	PeriodStart time.Time `json:"period_start"`
	PeriodEnd   time.Time `json:"period_end"`
	MBSeconds   int64     `json:"mb_seconds"`
	GBHours     float64   `json:"gb_hours"`
	Requests    int64     `json:"requests"`
	TxBytes     int64     `json:"tx_bytes"`
	// NetTxBytes is canonical host-interface egress. TxBytes is retained as
	// an HTTP-payload diagnostic and is already contained in this value.
	NetTxBytes          int64   `json:"net_tx_bytes"`
	BuilderSeconds      float64 `json:"builder_seconds"`
	ColdBootCount       int64   `json:"cold_boot_count"`
	PlanIncludedGBHours float64 `json:"plan_included_gb_hours"`
	OverageGBHours      float64 `json:"overage_gb_hours"`
	Source              string  `json:"source"`
	AsOf                string  `json:"as_of"`
}

// WakeTimelineJSONRow is one row of AppWakeTimelineResponse.Rows.
// Mirrors pkg/dashboard/views.WakeTimelineRow's fields so the JSON
// mirror can render the same dashboard page 1:1 — the only
// difference is the omitempty discipline on the nullable fields
// (jsonb-absent vs jsonb-present-and-zero) and the explicit
// AtCapacityPresent bit, which the HTML renderer emits as em-dash
// when false.
// WakeID / Method / Tier identify the wake attempt and selected
// snapshot tier so clients can aggregate latency by tier.
//
// ReadyInMS = -1 sentinel encodes "still booting or rejected, no
// boot_completed row to compute from" — the JSON wire shape picks
// -1 over the HTML page's em-dash convention because Go's json
// package can't render "—" inline. The dashboard SPA renders "—"
// on -1, mirroring the HTML page cell-empty branch
// (pkg/dashboard/views/wake_timeline.go:158).
type WakeTimelineJSONRow struct {
	WakeID             string `json:"wake_id,omitempty"`
	Kind               string `json:"kind"`
	State              string `json:"state"`
	At                 string `json:"at"` // RFC3339
	Trigger            string `json:"trigger,omitempty"`
	TriggerClass       string `json:"trigger_class,omitempty"`
	Method             string `json:"method,omitempty"`
	Tier               string `json:"tier,omitempty"`
	QueuedCount        int32  `json:"queued_count,omitempty"`
	ConcurrencyAtAdmit int32  `json:"concurrency_at_admit,omitempty"`
	AtCapacity         bool   `json:"at_capacity"`
	AtCapacityPresent  bool   `json:"at_capacity_present"`
	ReadyInMS          int32  `json:"ready_in_ms,omitempty"` // -1 = em-dash on absent
	// PlannedMethod is the method schedd planned when vmmd ran another one,
	// such as a restore that fell back to a cold boot; empty otherwise.
	PlannedMethod string `json:"planned_method,omitempty"`
	// RestoreFallbackReason is the closed reason for that fallback when one
	// is reported (after_restore_failed); empty otherwise.
	RestoreFallbackReason string `json:"restore_fallback_reason,omitempty"`
}

// AccountSLOResponse is the flat account-wide SLO rollup returned by
// GET /v1/account/slo?window= (issue #696 / ADR-082). Mirrors the
// per-app DTO field-for-field except for AppID/AppSlug (the rollup
// is account-wide). The fields are scalar sums/rates across the
// account; per-app drill-down is served by the existing
// /v1/apps/metrics endpoint.
//
// Source / Window / AsOf follow the per-app shape exactly. The
// "degraded:" contract is identical: Prometheus-down → zeroed
// fields with the reason in Source; Postgres hiccup → only
// InstanceHours/GBHours zeroed with "degraded: postgres unavailable"
// in Source.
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

const (
	SLOSampleStatusAvailable   = "available"
	SLOSampleStatusNoSample    = "no_sample"
	SLOSampleStatusUnavailable = "unavailable"
)

// ProjectScanRequest is the multipart body for POST /v1/projects/scan.
// Defined as a DTO (rather than an inline handler struct) so the
// schema-parity AST gate can assert field-for-field equivalence with
// the OpenAPI spec.
type ProjectScanRequest struct {
	AppSlugs map[string]string `json:"app_slugs,omitempty"`
	// LocalImages names the services `deploy --local-images` supplies from
	// local Docker; a scan sends empty upload IDs (ADR-20261130140000).
	LocalImages            map[string]string `json:"local_images,omitempty"`
	Migration              bool              `json:"migration,omitempty"`
	Source                 string            `json:"source"`                // tar.gz binary blob
	ProjectSlug            string            `json:"project_slug"`          // kebab slug
	RepoFullName           string            `json:"repo_full_name"`        // GitHub owner/name binding
	ProductionBranch       string            `json:"production_branch"`     // default "main"
	InstallID              int64             `json:"install_id"`            // GitHub install id (--repo); 0 for unbound
	Only                   string            `json:"only"`                  // CSV of workload names
	Environment            string            `json:"environment,omitempty"` // registered project environment
	NoTriggers             bool              `json:"no_triggers"`           // leave declared and existing triggers unchanged
	PlatformTenantRequired *bool             `json:"platform_tenant_required,omitempty"`
}

// ProjectSourceRefScanRequest asks the control plane to fetch a connected
// GitHub repository and run the same read-only project scanner. Installation
// credentials stay inside githubd; InstallID may be omitted when exactly one
// account installation can access Repo.
type ProjectSourceRefScanRequest struct {
	AppSlugs         map[string]string `json:"app_slugs,omitempty"`
	Repo             string            `json:"repo"`
	Ref              string            `json:"ref"`
	ProjectSlug      string            `json:"project_slug"`
	RepoFullName     string            `json:"repo_full_name,omitempty"`
	ProductionBranch string            `json:"production_branch,omitempty"`
	InstallID        int64             `json:"install_id,omitempty"`
	Only             []string          `json:"only,omitempty"`
	Exclude          []string          `json:"exclude,omitempty"`
	Environment      string            `json:"environment,omitempty"`
	NoTriggers       bool              `json:"no_triggers,omitempty"`
	// Migration leaves the project unbound from unattended GitHub push deploys
	// and suppresses triggers while the customer verifies the first service.
	Migration bool `json:"migration,omitempty"`
	// Adopt is `deploy --project --adopt` (ADR-20261219113705 slice 3).
	Adopt bool `json:"adopt,omitempty"`
}

// ProjectInitialSecrets maps exact selected workload names to initial sealed
// environment values. It is request-only and must never enter scan responses.
type ProjectInitialSecrets map[string]map[string]string

// ApplyCachedProjectPlanRequest applies the exact account-owned source retained
// by scan, without asking a browser to upload or refetch the repository.
type ApplyCachedProjectPlanRequest struct {
	PlanToken      string                `json:"plan_token"`
	Only           []string              `json:"only,omitempty"`
	Exclude        []string              `json:"exclude,omitempty"`
	ApprovalToken  string                `json:"approval_token,omitempty"`
	InitialSecrets ProjectInitialSecrets `json:"initial_secrets,omitempty"`
}

// ProjectApplyRequest is the multipart body for POST /v1/projects.
// Shape mirrors ProjectScanRequest — the handler re-runs the scan
// and re-checks the plan token internally.
type ProjectApplyRequest struct {
	AppSlugs map[string]string `json:"app_slugs,omitempty"`
	// LocalImages maps each local-image service to its staged upload ID
	// (ADR-20261130140000).
	LocalImages            map[string]string     `json:"local_images,omitempty"`
	Migration              bool                  `json:"migration,omitempty"`
	Source                 string                `json:"source"`
	ProjectSlug            string                `json:"project_slug"`
	RepoFullName           string                `json:"repo_full_name"`
	ProductionBranch       string                `json:"production_branch"`
	InstallID              int64                 `json:"install_id"`
	Only                   string                `json:"only"`
	Environment            string                `json:"environment,omitempty"`
	ApprovalToken          string                `json:"approval_token,omitempty"`
	NoTriggers             bool                  `json:"no_triggers"`
	PlatformTenantRequired *bool                 `json:"platform_tenant_required,omitempty"`
	InitialSecrets         ProjectInitialSecrets `json:"initial_secrets,omitempty"`
}

// SourceRefDeployRequest is the JSON body for
// POST /v1/apps/{slug}/deployments/source-ref (DEPLOY-PROV-4 /
// ADR-092, issue #739). The CLI never sees the GitHub install
// token; apid resolves it server-side from the durable
// github_installations row (state.GitHubInstallForAccount),
// then dials codeload.github.com via the githubd bridge
// (MintInstallationToken + StreamSourceRef gRPCs).
//
// Ref accepts a 40-char commit SHA, a 7+ char short SHA, a
// branch name, or a tag. Branches/tags are normalised to a SHA
// server-side via api.github.com/repos/<repo>/commits/<ref>
// before the fetch (the audit row's data.source_sha carries
// the resolved SHA — not the customer's input). Format is
// reserved for future wire shapes (zipball, git bundle); v1
// only ships "tarball". Empty Format defaults to "tarball".
type SourceRefDeployRequest struct {
	// ExpectedSource opts into commit-pinned reviewed staging or native rollout.
	// Repository declarations are not applied in this mode.
	ExpectedSource *SourceReviewResponse `json:"expected_source,omitempty"`
	// NativeRollout requires ExpectedSource and omitted traffic for service/worker activation.
	NativeRollout string `json:"native_rollout,omitempty"`
	Repo          string `json:"repo"`
	Ref           string `json:"ref"`
	Format        string `json:"format,omitempty"`
	// SourceBranch associates an immutable commit ref with the branch that
	// triggered a GitHub Actions push. The server verifies this branch still
	// points at the commit and carries the provenance through final promotion.
	SourceBranch string `json:"source_branch,omitempty"`
	// StageVerificationPath requires reviewed zero-traffic staging and an
	// exact candidate HTTP response before the release can become ready.
	StageVerificationPath     string `json:"stage_verification_path,omitempty"`
	StageBrowserCheckSpec     string `json:"stage_browser_check_spec,omitempty"`
	StageGitHubCheck          string `json:"stage_github_check,omitempty"`
	StageDeploymentCheck      string `json:"stage_deployment_check,omitempty"`
	StageVerificationWorkflow bool   `json:"stage_verification_workflow,omitempty"`
	// Environment selects a registered project environment. The server
	// resolves it to the deployment's env scope before enqueueing the build.
	Environment string `json:"environment,omitempty"`
	// NoTriggers skips applying trigger declarations found in the fetched
	// gregale.yaml. Workflow definitions remain part of the deployment.
	NoTriggers bool `json:"no_triggers,omitempty"`
	// Annotation fields (issue #977 / ADR-116). The GitHub
	// Action .github/actions/deploy passes these from the
	// action.yml inputs (reason / tag / deployed-by / pr-number);
	// deployed-by defaults to ${{ github.actor }} and pr-number
	// defaults to ${{ github.event.pull_request.number }} on the
	// Action side. All four are optional; the apid handler stamps
	// them onto the deployment row + the audit data{} payload.
	Reason                   string            `json:"reason,omitempty"`
	Tag                      string            `json:"tag,omitempty"`
	DeployedBy               string            `json:"deployed_by,omitempty"`
	PRNumber                 int               `json:"pr_number,omitempty"`
	TrafficPercent           *int              `json:"traffic_percent,omitempty"`
	Canary                   *CanaryPresetSpec `json:"canary,omitempty"`
	MCPTaskMigrationOverride bool              `json:"mcp_task_migration_override,omitempty"`
	// AcceptMigrationRisks deploys although the app blocks risky migrations
	// (ADR-20261227090000).
	AcceptMigrationRisks bool `json:"accept_migration_risks,omitempty"`
	// AcceptAPIChanges deploys although the app blocks breaking API changes
	// (ADR-20270101120000).
	AcceptAPIChanges       bool                   `json:"accept_api_changes,omitempty"`
	RollbackOn5xx          *bool                  `json:"rollback_on_5xx,omitempty"`
	DisableStartupCPUBoost *bool                  `json:"disable_startup_cpu_boost,omitempty"`
	Healthcheck            *DeploymentHealthcheck `json:"healthcheck,omitempty"`
	// OverrideFreeze is CreateDeploymentRequest.OverrideFreeze.
	OverrideFreeze string `json:"override_freeze,omitempty"`
	// ReleaseAt and ReleaseNotify are CreateDeploymentRequest's.
	ReleaseAt     string   `json:"release_at,omitempty"`
	ReleaseNotify []string `json:"release_notify,omitempty"`
}

// SourceTarballDeployRequest is the CLI-uploaded tarball sidecar for
// POST /v1/apps/{slug}/deployments/source-tarball (issue #961 / Mega-A
// PR-1). Repo + Ref are optional, informational, and recorded on the
// build row verbatim; the build pipeline does NOT use them to fetch
// upstream. The tarball itself is uploaded as the multipart `tarball`
// field. See docs/adr/0XX-local-tarball-deploy-trust-root.md.
type SourceTarballDeployRequest struct {
	Repo       string `json:"repo,omitempty"`
	Ref        string `json:"ref,omitempty"`
	NoTriggers bool   `json:"no_triggers,omitempty"`
	// Environment selects a registered project environment for this upload.
	Environment              string `json:"environment,omitempty"`
	MCPTaskMigrationOverride bool   `json:"mcp_task_migration_override,omitempty"`
	// AcceptMigrationRisks is SourceRefDeployRequest.AcceptMigrationRisks.
	AcceptMigrationRisks bool `json:"accept_migration_risks,omitempty"`
	// AcceptAPIChanges is SourceRefDeployRequest.AcceptAPIChanges.
	AcceptAPIChanges bool `json:"accept_api_changes,omitempty"`
	// Annotation fields (issue #977 / ADR-116). All four are
	// optional; the CLI's zero-config path auto-captures
	// DeployedBy from `git config user.name` when in a repo (see
	// cmd/gregale/cmd_deploy_zero_config.go). Reason and Tag
	// come from --reason / --tag; PRNumber is not normally
	// supplied on a tarball deploy (it would be inferred from
	// a paired GitHub Action, not the tarball CLI).
	Reason                 string                 `json:"reason,omitempty"`
	Tag                    string                 `json:"tag,omitempty"`
	DeployedBy             string                 `json:"deployed_by,omitempty"`
	PRNumber               int                    `json:"pr_number,omitempty"`
	TrafficPercent         *int                   `json:"traffic_percent,omitempty"`
	Canary                 *CanaryPresetSpec      `json:"canary,omitempty"`
	RollbackOn5xx          *bool                  `json:"rollback_on_5xx,omitempty"`
	DisableStartupCPUBoost *bool                  `json:"disable_startup_cpu_boost,omitempty"`
	Healthcheck            *DeploymentHealthcheck `json:"healthcheck,omitempty"`
	// OverrideFreeze is CreateDeploymentRequest.OverrideFreeze.
	OverrideFreeze string `json:"override_freeze,omitempty"`
	// ReleaseAt and ReleaseNotify are CreateDeploymentRequest's.
	ReleaseAt     string   `json:"release_at,omitempty"`
	ReleaseNotify []string `json:"release_notify,omitempty"`
}

// PlanWorkload mirrors reposcan.Workload (Phase 3 wire shape).
// Field names match the OpenAPI schema verbatim — the spec-check
// AST gate enforces the field-for-field mapping.
//
// Action + ExistingAppID are the ADR-124 blast-radius projections:
// they tell the client whether the workload will create or update an
// existing app, and which existing app row the update targets. ID is
// empty when Action == "create".
type PlanWorkload struct {
	AppSlug   string `json:"app_slug,omitempty"`
	PublicURL string `json:"public_url,omitempty"`
	// PublicAuthMode is the public URL's auth after apply ("bearer",
	// "basic", ...); omitted when the URL is open to anonymous requests.
	PublicAuthMode string `json:"public_auth_mode,omitempty"`
	Name           string `json:"name"`
	RootDir        string `json:"root_dir"`
	Dockerfile     string `json:"dockerfile,omitempty"`
	Image          string `json:"image,omitempty"`
	// ImageSource is "local_upload" when `deploy --local-images` supplies
	// the service's image from local Docker (ADR-20261130140000).
	ImageSource      string              `json:"image_source,omitempty"`
	ImageHealthcheck *ComposeHealthcheck `json:"image_healthcheck,omitempty"`
	// ReadinessCheck is the HTTP or gRPC check of the serving port the
	// deployment runs as its startup and liveness probe: a Compose curl or
	// wget healthcheck converted to a host check, or a Kubernetes probe.
	// Feature hints read it where the plan is built; it is not part of the
	// plan's wire contract.
	ReadinessCheck *DeploymentHealthcheck `json:"-"`
	ImageProcess   *ComposeProcess        `json:"image_process,omitempty"`
	// BuildTarget and BuildArgs show a source-built service's Compose build
	// options (ADR-20261019142544); argument values stay out of plans.
	BuildTarget string   `json:"build_target,omitempty"`
	BuildArgs   []string `json:"build_args,omitempty"`
	// GoCommand is the `cmd/<name>` main package a service of a multi-command
	// Go module builds from the module root (ADR-20261025134512).
	GoCommand string `json:"go_command,omitempty"`
	// SecretFiles are the Compose secrets written to /run/secrets
	// (ADR-20261023090000); they name app secrets, never values.
	SecretFiles []SecretFile `json:"secret_files,omitempty"`
	// ConfigFilesSHA256 identifies the Compose configs the service bakes into
	// its app layer (api.ConfigFilesDigest, ADR-20261206120000) without
	// their content; empty means none.
	ConfigFilesSHA256 string `json:"config_files_sha256,omitempty"`
	// Hostname and ExtraHosts are the service's Compose hostname and
	// extra_hosts, which its guest applies (ADR-20261208090000).
	Hostname   string      `json:"hostname,omitempty"`
	ExtraHosts []HostEntry `json:"extra_hosts,omitempty"`
	// Ulimits are the service's Compose ulimits (ADR-20261208170000).
	Ulimits []Ulimit `json:"ulimits,omitempty"`
	// ContainerOptions are the service's Compose sysctls, capabilities,
	// shm_size and tmpfs (ADR-20261213183620).
	ContainerOptions *ContainerOptions `json:"container_options,omitempty"`
	// Resources are the Compose deploy.replicas and resource limits the
	// service declares (ADR-20261023120000).
	Resources           *ComposeResources `json:"resources,omitempty"`
	Command             []string          `json:"command"`
	DependsOn           []string          `json:"depends_on,omitempty"`
	DependsOnConditions map[string]string `json:"depends_on_conditions,omitempty"`
	// Uses is the service's cross-app grants from gregale.yaml
	// (ADR-20261122191423), shown so a plan says what each service may call.
	Uses *capgrant.Uses `json:"uses,omitempty"`
	// ReleaseCommand is the command the service runs once before each of
	// its releases goes live, as one shell string or exec-form argv joined
	// by spaces; empty when it declares none. ReleaseCommandSource names the
	// declaration: a Compose service it waits for with
	// service_completed_successfully, a Procfile release: process or a
	// gregale.yaml release.command.
	ReleaseCommand       string `json:"release_command,omitempty"`
	ReleaseCommandSource string `json:"release_command_source,omitempty"`

	ServiceBindingPolicy ServiceBindingPolicy `json:"service_binding_policy,omitempty"`
	// ServiceBindingTransport opts a Compose workload into the HTTPS-first
	// canonical URL contract. Omitted keeps the established transport.
	ServiceBindingTransport   ServiceBindingTransport             `json:"service_binding_transport,omitempty"`
	ServiceReliability        map[string]ServiceReliabilityPolicy `json:"service_reliability,omitempty"`
	PreviewServiceCallsPolicy PreviewServiceCallsPolicy           `json:"preview_service_calls_policy,omitempty"`
	AllowedServiceCallers     *[]string                           `json:"allowed_service_callers,omitempty"`
	AllowedServiceCallScopes  *ServiceCallerScopes                `json:"allowed_service_call_scopes,omitempty"`
	PlatformTenantRequired    *bool                               `json:"platform_tenant_required,omitempty"`
	// AppProtocol, Streaming and WakeAhead are the Compose
	// x-gregale-app-protocol, x-gregale-streaming and x-gregale-wake-ahead
	// settings the deploy applies; empty or nil when the file sets none, so
	// a dry run shows them before apply.
	AppProtocol string `json:"app_protocol,omitempty"`
	Streaming   *bool  `json:"streaming,omitempty"`
	WakeAhead   *bool  `json:"wake_ahead,omitempty"`
	// Visibility is "internal" when the app is or will be hidden from the
	// public edge: an existing internal app, or a new Compose service without
	// `ports:` (ADR-20261022131852). Omitted means public.
	Visibility AppVisibility `json:"visibility,omitempty"`
	// Access is the service's declared public-URL access
	// (ADR-20261124090000): "public" or "key", from gregale.yaml
	// project.services.<name>.access or Compose x-gregale-access. Omitted
	// when nothing is declared.
	Access string `json:"access,omitempty"`

	Class           string   `json:"class,omitempty"`
	Schedule        string   `json:"schedule,omitempty"`
	Ports           []int    `json:"ports"`
	EnvKeys         []string `json:"env_keys,omitempty"`
	RequiredEnvKeys []string `json:"required_env_keys,omitempty"`
	// UnsetEnvKeys are the keys from EnvKeys and RequiredEnvKeys that will
	// have no value in the selected environment: not configured on the app
	// and not provided by the platform. Names only, never values.
	UnsetEnvKeys []string `json:"unset_env_keys,omitempty"`
	// SourceHosts are string literals in the workload's source that dial
	// another service by its Compose name, which does not resolve on Gregale
	// (ADR-20261112223000). At most a few per workload.
	SourceHosts []PlanSourceHost `json:"source_hosts,omitempty"`
	// UnsetEnvKeyReasons says why a Compose value for an UnsetEnvKeys name
	// is not imported (ADR-20261023085230): not_opted_in, secret,
	// service_address, local_address, interpolated, host_value, empty or
	// invalid; for a Kubernetes workload also not_annotated and secret_ref
	// (ADR-20261029093621 §5). Names and reasons only, never values.
	UnsetEnvKeyReasons map[string]string `json:"unset_env_key_reasons,omitempty"`
	// ImportedEnvKeys are the Compose environment names whose plain values
	// apply will write, because the project opted in and they are unset.
	ImportedEnvKeys []string `json:"imported_env_keys,omitempty"`
	Source          string   `json:"source,omitempty"`
	Tier            string   `json:"tier,omitempty"`
	Action          string   `json:"action,omitempty"`          // ADR-124: "create" | "update"
	ExistingAppID   string   `json:"existing_app_id,omitempty"` // ADR-124: empty iff Action == "create"
	// DetectedBy is the structured detection trace (issue #742).
	// Pointer + omitempty so the field is purely additive: an
	// existing `gregale scan --json` consumer that does not know
	// the key sees byte-identical output for any response the
	// server did not populate.
	DetectedBy *PlanDetectedBy `json:"detected_by,omitempty"`
}

// PlanDetectedBy mirrors reposcan.Detection — the answer to "why
// does this workload exist?" (issue #742).
//
// `source` on PlanWorkload already carries human-readable
// provenance ("compose.yaml: api"). This is the machine-readable
// form, so a client can branch on the detector without parsing that
// string, and so a UI can explain a merge without hard-coding our
// precedence table.
type PlanDetectedBy struct {
	// Detector is the closed vocabulary from reposcan's detector
	// enum: compose | procfile | k8s | render | fly | serverless |
	// app_yaml | other. Pinned by the OpenAPI enum; renaming a
	// value is a wire-contract change.
	Detector string `json:"detector"`
	// Marker is the concrete source marker for the winning detector,
	// such as "compose.yaml" or "Procfile". It excludes the workload
	// name, which remains available in PlanWorkload.Name.
	Marker string `json:"marker"`
	// Priority is the detector's tiebreak weight. Higher wins
	// identity within a tier. Surfaced so the precedence order is
	// visible on the wire rather than implied by our source.
	Priority int `json:"priority"`
	// MergedFrom names the other detectors whose seeds collapsed
	// into this workload under the (root_dir, name) merge key,
	// deduplicated and deterministically ordered. Absent when the
	// workload came from a single seed.
	//
	// This is what answers "why didn't my Procfile `web` get its
	// own workload?" — it merged into the compose `web`.
	MergedFrom []string `json:"merged_from,omitempty"`
}

// PlanDetectionWarning is one detector decision that did not become a
// standalone workload. Outcome is "merged" or "skipped". The legacy
// PlanResponse.Warnings string list remains alongside this additive trace.
type PlanDetectionWarning struct {
	Workload string `json:"workload,omitempty"`
	Detector string `json:"detector"`
	Marker   string `json:"marker"`
	Priority int    `json:"priority"`
	Outcome  string `json:"outcome"`
	Reason   string `json:"reason"`
}

// PlanManaged mirrors reposcan.Managed.
type PlanManaged struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	EnvHint string `json:"env_hint"`
	Source  string `json:"source"`
	Image   string `json:"image"`
	// Provision is the managed PostgreSQL database apply creates or reuses
	// for a Compose postgres service, and the keys it binds
	// (ADR-20261025111824). Nil means apply does not provide it; see
	// NotProvisionedReason.
	Provision *PlanManagedProvision `json:"provision,omitempty"`
	// NotProvisionedReason says why a Compose postgres service is not
	// provided: unavailable, plan, quota, unsupported, configured,
	// not_referenced or permission. Empty for other datastores, which have
	// no managed equivalent.
	NotProvisionedReason string `json:"not_provisioned_reason,omitempty"`
	// Unbound names the selected services' keys that point at a datastore
	// apply does not provide and will have no value ("api.REDIS_URL"), so a
	// reviewer sees which services start without it (ADR-20261104221217).
	Unbound []string `json:"unbound,omitempty"`
}

// PlanManagedProvision is a managed database a project apply provides.
type PlanManagedProvision struct {
	Database string `json:"database"`
	Existing bool   `json:"existing,omitempty"`
	// PostgresMajor is the database's PostgreSQL major: the Compose image's,
	// or the nearest newer one the platform offers.
	PostgresMajor int                  `json:"postgres_major,omitempty"`
	Bindings      []PlanManagedBinding `json:"bindings"`
}

// PlanManagedBinding is one service key bound to a provided database.
type PlanManagedBinding struct {
	Workload string `json:"workload"`
	EnvKey   string `json:"env_key"`
}

// PlanCron is the per-cron line in the scan response. Carries the
// workload name (NOT the AppID — that's resolved at apply time).
type PlanCron struct {
	WorkloadName string `json:"workload_name"`
	Schedule     string `json:"schedule"`
	Path         string `json:"path"`
	Enabled      bool   `json:"enabled"`
}

// PlanAsyncRoute is one manifest-owned async route change in a project
// deployment plan. Match and action fields describe the resulting route for
// create/update/unchanged rows and the existing route for remove rows.
type PlanAsyncRoute struct {
	App           string          `json:"app"`
	Name          string          `json:"name"`
	Action        string          `json:"action"` // create | update | remove | unchanged | skipped
	MatchHost     string          `json:"match_host"`
	MatchPath     string          `json:"match_path"`
	MatchMethods  []string        `json:"match_methods"`
	Priority      int             `json:"priority"`
	Enabled       bool            `json:"enabled"`
	OnSuccess     string          `json:"on_success,omitempty"`
	OnFailure     string          `json:"on_failure,omitempty"`
	RetryPolicy   *RetryPolicyDTO `json:"retry_policy,omitempty"`
	MaxAgeSeconds int             `json:"max_age_seconds,omitempty"`
	Reason        string          `json:"reason,omitempty"`
}

// PlanAffectedApp is one row of the ADR-124 affected-workloads
// partition (PlanResponse.WillDeploy / Unaffected). It pairs an
// existing-or-future app with a closed-vocabulary Action that tells
// the operator what the scan will do to it. ID is empty for Action
// == "create" (the row has no persisted app yet); ExistingRootDir is
// populated only when the existing app's RootDir differs from the
// scan-time RootDir, surfacing (slug, root) collisions in monorepos.
//
// Action vocabulary (ADR-124):
//
//	"create" — scan workload, no existing app row matches (RootDir, Name).
//	"update" — scan workload, existing app matches (RootDir, Name).
//	"remove" — existing app, no scan workload with the same (RootDir, Name)
//	           and not protected by --exclude. Will trigger
//	           SoftDeleteAppCascade on the apply path.
//	"noop"   — either (a) existing app + scan workload match and the
//	           operator excluded it via --exclude, or (b) no scan change
//	           (manifest config matches app state byte-for-byte). The
//	           apply path leaves noop rows untouched.
type PlanAffectedApp struct {
	Slug            string `json:"slug"`
	ID              string `json:"id,omitempty"` // empty iff Action == "create"
	Action          string `json:"action"`       // "create" | "update" | "remove" | "noop" | "adopt"
	ExistingRootDir string `json:"existing_root_dir,omitempty"`
}

// PlanAffectedActionAdopt marks a service that `deploy --project --adopt`
// maps onto one of the caller's standalone apps: the app moves into the
// project and keeps its ID (ADR-20261219113705 slice 3).
const PlanAffectedActionAdopt = "adopt"

// QuotaBlock is the limit + observed extension on a plan-quota
// problem. Mirrors api.Problem.WithLimit — emitted alongside any
// 402/403 quota response so the CLI can render "X/Y apps" without
// a second request.
type QuotaBlock struct {
	Limit    int64  `json:"limit,omitempty"`
	Observed int64  `json:"observed,omitempty"`
	DocsURL  string `json:"docs_url,omitempty"`
}

// PlanResponse is the dry-run response from POST /v1/projects/scan.
// Fields mirror scanPlanResponse in cmd/apid/scan_service.go; the
// DTO is the wire shape, the in-process struct is the
// handler-internal carrier.
//
// WillDeploy, Unaffected, Skipped, and Removed are the ADR-124
// blast-radius projection. They enumerate every existing app in the
// account (Unaffected = noop or skipped) plus the scan's proposed
// creates (WillDeploy.Action == "create"). Removed is a flat slug
// list — removal has no per-row editable metadata worth surfacing.
// FeatureHint is one Gregale behavior or feature that applies to the scanned
// source: what the plan will do, how to change it, and the exact commands
// (ADR-20261112223000 §1). IDs are stable.
// PlanSourceHost is one place source code dials a service by its Compose
// name: the name, and the file and line that spell it.
type PlanSourceHost struct {
	Host string `json:"host"`
	File string `json:"file"`
	Line int    `json:"line"`
}

type FeatureHint struct {
	ID        string   `json:"id"`
	Workloads []string `json:"workloads,omitempty"`
	Applied   string   `json:"applied"`
	Change    string   `json:"change,omitempty"`
	Commands  []string `json:"commands,omitempty"`
}

type PlanResponse struct {
	SafeRelease           *ProjectSafeRelease `json:"safe_release,omitempty"`
	ProjectSlug           string              `json:"project_slug"`
	RepoFullName          string              `json:"repo_full_name,omitempty"`
	Environment           string              `json:"environment,omitempty"`
	EnvironmentProtected  bool                `json:"environment_protected,omitempty"`
	EnvironmentConfigHash string              `json:"environment_config_hash,omitempty"`
	ScanSource            string              `json:"scan_source"`
	Tier                  string              `json:"tier"`
	Workloads             []PlanWorkload      `json:"workloads"`
	Managed               []PlanManaged       `json:"managed"`
	Crons                 []PlanCron          `json:"crons"`
	AsyncRoutes           []PlanAsyncRoute    `json:"async_routes,omitempty"`
	Warnings              []string            `json:"warnings,omitempty"`
	// FeatureHints says which Gregale behaviors and features apply to the
	// scanned source and the commands that change them (ADR-20261112223000).
	FeatureHints      []FeatureHint          `json:"feature_hints,omitempty"`
	DetectionWarnings []PlanDetectionWarning `json:"detection_warnings,omitempty"`
	ObservedApps      int                    `json:"observed_apps"`
	ObservedCrons     int                    `json:"observed_crons"`
	LimitApps         int                    `json:"limit_apps"`
	LimitCrons        int                    `json:"limit_crons"`
	CanApply          bool                   `json:"can_apply"`
	CronsNotAllowed   bool                   `json:"crons_not_allowed,omitempty"`
	PlanToken         string                 `json:"plan_token"`
	// ADR-124 can_apply rescue signal. PreExclude is the gate
	// evaluated on the full scan (pre-`--only`/pre-`--exclude`).
	// Rescued is true when --exclude flipped a blocked gate to
	// allowed. Reasons is the human-readable failure list for
	// the post-exclude state; the dashboard renders it verbatim
	// in the gate card so the operator sees why a still-blocked
	// gate is blocked. omitempty drops these on the success
	// path so existing --json consumers stay stable.
	CanApplyPreExclude   bool     `json:"can_apply_pre_exclude,omitempty"`
	GateRescuedByExclude bool     `json:"gate_rescued_by_exclude,omitempty"`
	CanApplyReasons      []string `json:"can_apply_reasons,omitempty"`
	// ADR-124: blast-radius partition. WillDeploy + Unaffected
	// together enumerate every non-deleted app in the account plus
	// the scan's proposed creates. Skipped is the operator-excluded
	// subset of WillDeploy. Removed is the destructive subset of
	// Unaffected (existing apps absent from the scan).
	WillDeploy []PlanAffectedApp `json:"will_deploy,omitempty"`
	Unaffected []PlanAffectedApp `json:"unaffected,omitempty"`
	Skipped    []PlanAffectedApp `json:"skipped,omitempty"`
	Removed    []string          `json:"removed,omitempty"`
	// PersistedExclusions (ADR-124 follow-up #3) lists every slug
	// that was folded into this scan/apply from the persisted
	// deployment_scope_exclusions table — i.e. the operator's
	// "I excluded this for the long haul" intent. The handler
	// emits one KindProjectScopeExcluded audit row per slug. Empty
	// on the common path (no persisted exclusions); the omitempty
	// keeps existing --json consumers stable.
	PersistedExclusions []string `json:"persisted_exclusions,omitempty"`
	// StalePersistedExclusions (code-review fix #2) lists every
	// slug that was carried forward from the persisted table but
	// is no longer present in the current scan (workload was
	// renamed or deleted in a future commit). Surfaced so the
	// dashboard can render a "persisted exclusion ignored"
	// badge and so the operator can run
	// `gregale deployments exclude clear --slug=...` to drop a
	// stale row before the 90-day janitor reaps it.
	StalePersistedExclusions []string `json:"stale_persisted_exclusions,omitempty"`
}

// ApplyResponse is the success body for POST /v1/projects. Carries
// the inserted project_id + per-app IDs so the CLI's --yes flow
// can render "applied: <slug> → <app_id>".
//
// Builds carries the per-workload (deployment_id, build_id) results
// from the apply-time build-enqueue loop (PR-A, repo decomposition
// Phase 5 close-the-loop). omitempty keeps existing --json consumers
// stable; the field is only populated when the apply path actually
// enqueued builds (i.e. when at least one app was added or changed).
type ApplyResponse struct {
	SubmissionAttemptID string `json:"submission_attempt_id,omitempty"`
	PlanResponse
	ProjectID string             `json:"project_id"`
	Apps      []ApplyResponseApp `json:"apps"`
	Builds    []AppliedBuild     `json:"builds,omitempty"`
	// Unchanged lists the slugs in Apps that this apply did not rebuild:
	// nothing in them changed, or --only left them out. Apps is the whole
	// project membership, so clients compare it with Builds plus Unchanged;
	// a server that predates the field omits it (nil).
	Unchanged []string `json:"unchanged"`
}

// ApplyResponseApp is the per-app line in the apply response.
type ApplyResponseApp struct {
	Slug string `json:"slug"`
	ID   string `json:"id"`
}

// AppliedBuild is the per-workload build result that
// cmd/apid/scanService returns alongside the reconcile Result.
// Renders as {slug, app_id, deployment_id, build_id, deployment_status,
// build_status, error?}; status fields are client-side wait enrichment.
// On staging or enqueue failure, Error is non-empty and the
// deployment/build IDs are empty. Partial failure is by design.
type AppliedBuild struct {
	Configuration   *DeploymentConfigurationStatus `json:"configuration,omitempty"`
	PostgresChanges *ProjectPostgresChangesInstall `json:"postgres_changes,omitempty"`
	Slug            string                         `json:"slug"`
	AppID           string                         `json:"app_id"`
	DeploymentID    string                         `json:"deployment_id,omitempty"`
	BuildID         string                         `json:"build_id,omitempty"`
	// DeploymentStatus and BuildStatus are populated by clients that wait for
	// project readiness. They are omitted in the immediate server enqueue
	// response, preserving the original apply wire shape for --no-wait users.
	DeploymentStatus string `json:"deployment_status,omitempty"`
	BuildStatus      string `json:"build_status,omitempty"`
	Error            string `json:"error,omitempty"`
}

// ProjectPostgresChangesInstall lets a CLI finish a workload's owner-side
// installation after production rollout. It contains no connection URL.
type ProjectPostgresChangesInstall struct {
	OwnerEnv string                    `json:"owner_env"`
	Request  PutPostgresChangesRequest `json:"request"`
}

// --- cosign trusted-publisher wire types (issue #472 / ADR-054) -------------
//
// TrustedSigner is one row of the per-app cosign trusted-publisher
// list. Mirrors AWS Lambda's TrustedSigner's profileArn / profileVersionArn
// pair — the signer_name is the customer-facing label and the
// cosign_public_key_pem is the DER SPKI the verify path matches against.
//
// PublicKeyPEM is base64-encoded DER (the wire form), distinct from
// the bytea shape pkg/state.AppTrustedSigner stores (already a
// []byte). The handler decodes on the read side before reaching the
// state layer.
//
// AddedAt is RFC 3339 (Go time.Time default JSON marshal). AddedBy
// is the operator account email (NOT the account UUID), surfaced so
// the dashboard's audit-log panel can show "rotated by alice@…" without
// a second round-trip to /v1/account.
type TrustedSigner struct {
	Name         string    `json:"name"`
	PublicKeyPEM string    `json:"public_key_pem"`
	AddedAt      time.Time `json:"added_at"`
	AddedBy      string    `json:"added_by,omitempty"`
}

// AppTrustedSignerListResponse is the body of
// GET /v1/apps/{slug}/trusted_signers. Always an empty slice (never
// nil) so the JSON shape is stable — same posture as
// AppResponse.EgressAllowlist.
type AppTrustedSignerListResponse struct {
	Signers []TrustedSigner `json:"signers"`
}

// AddTrustedSignerRequest is the body of
// PUT /v1/apps/{slug}/trusted_signers/{name}. PublicKeyPEM is the
// DER SPKI as a base64 string (NOT a PEM-armoured block — the wire
// is binary-clean so we don't have to parse the PEM header to reach
// the bytes). 64..1024 bytes after decode (matches the DB CHECK
// app_trusted_signers_pem_shape); the handler validates before
// INSERT and returns 400 deploy_signature_invalid_key on shape
// failures.
type AddTrustedSignerRequest struct {
	PublicKeyPEM string `json:"public_key_pem"`
}

// AppSecurityRequest is the body of PATCH /v1/apps/{slug}/security.
// RequireSigned is a *bool so the wire form can distinguish "don't
// touch" (nil) from "explicit true/false" — the Set-bit convention
// the broader UpdateAppRequest uses (issue #471 streaming flag
// precedent). Admin-scoped surface (the customer PATCH
// /v1/apps/{slug} silently drops require_signed).
type AppSecurityRequest struct {
	RequireSigned *bool `json:"require_signed,omitempty"`
	// SecurityPolicy controls deploy-time handling of high-severity posture
	// findings. It is admin+MFA protected and accepts off, warn, or enforce.
	SecurityPolicy *AppSecurityPolicy `json:"security_policy,omitempty"`
}

// AppSecurityResponse is the success body of PATCH
// /v1/apps/{slug}/security. Mirrors the AppResponse RequireSigned
// field so the CLI can render the new state without a follow-up GET.
type AppSecurityResponse struct {
	RequireSigned  bool              `json:"require_signed"`
	SecurityPolicy AppSecurityPolicy `json:"security_policy"`
}

// AppSecurityPostureResponse is the read-only security posture projection for
// an app. Findings cover deterministic configuration checks and the evidence
// coverage of currently live images; the response never includes credentials,
// allowlist values, or other secret material.
type AppSecurityPostureResponse struct {
	AppID          string                 `json:"app_id"`
	Slug           string                 `json:"slug"`
	Profile        string                 `json:"profile"`
	Score          int                    `json:"score"`
	SecurityPolicy AppSecurityPolicy      `json:"security_policy"`
	Findings       []AppSecurityFinding   `json:"findings"`
	Quarantine     *AppSecurityQuarantine `json:"quarantine,omitempty"`
}

// AppSecurityQuarantine describes the active image-scan quarantine, when
// one is present. It intentionally carries only the image digest and scan
// timestamp needed to select a remediation deployment; vulnerability details
// remain on the deployment scan surface.
type AppSecurityQuarantine struct {
	DeploymentID string     `json:"deployment_id"`
	ImageDigest  string     `json:"image_digest"`
	Reason       string     `json:"reason"`
	ParkedAt     *time.Time `json:"parked_at,omitempty"`
}

// SecurityQuarantineRecoveryRequest identifies the clean live deployment
// that should restore an app after image-scan quarantine.
type SecurityQuarantineRecoveryRequest struct {
	DeploymentID string `json:"deployment_id"`
}

// SecurityQuarantineRecoveryResponse is returned after the app's lifecycle
// status is atomically restored to active.
type SecurityQuarantineRecoveryResponse struct {
	AppID        string    `json:"app_id"`
	Slug         string    `json:"slug"`
	DeploymentID string    `json:"deployment_id"`
	ImageDigest  string    `json:"image_digest"`
	RecoveredAt  time.Time `json:"recovered_at"`
	Status       string    `json:"status"`
}

// AppSecurityFinding is one actionable posture finding. Severity is one of
// critical, high, medium, low, or info.
type AppSecurityFinding struct {
	Code        string `json:"code"`
	Severity    string `json:"severity"`
	Title       string `json:"title"`
	Detail      string `json:"detail"`
	Remediation string `json:"remediation"`
}

// AppStaticEgressIPResponse is the body of GET
// /v1/apps/{slug}/static-egress-ip (ADR-119). IP / SetAt are
// pointers so the wire shape is stable: a Scale customer with no
// pin yet sees ip=null, set_at=null, plan_cap=1. PlanCap is the
// Limits.StaticEgressIPsPerApp value (1 in v1) so the dashboard
// can render "you can use 1 static IP per app" without the CLI
// round-tripping the plan table.
type AppStaticEgressIPResponse struct {
	IP          *netip.Addr `json:"ip"`
	SetAt       *time.Time  `json:"set_at"`
	PlanCap     int         `json:"plan_cap"`
	PlanAllowed bool        `json:"plan_allowed"`
	// Active reports whether the pin is in effect: an IP is set and the
	// account's plan allows static egress. A pin kept after a downgrade is
	// inactive and the app leaves through shared egress until an upgrade.
	Active bool `json:"active"`
	// AvailableIPs are the static egress addresses assigned to the account,
	// the only addresses its apps can pin.
	AvailableIPs []netip.Addr `json:"available_ips"`
}

// SetAppStaticEgressIPRequest is the body of PUT
// /v1/apps/{slug}/static-egress-ip. IP is the canonical
// customer-supplied IPv4 (dotted-quad string). The handler
// validates the family=4 + non-RFC1918 + non-link-local +
// non-multicast before the column write. Set=false with no IP
// means "clear" — the same wire body covers the DELETE /keep-IP
// promotion path without a third endpoint. Set=false with an IP
// is refused as ambiguous.
type SetAppStaticEgressIPRequest struct {
	IP  string `json:"ip"`
	Set bool   `json:"set"`
}

// AppPrivateNetworkAttachment describes the provider-neutral private network
// attachment intent for an app. Status is pending until a connector marks the
// attachment ready; pending and error must remain fail-closed for traffic.
// Address is the stable app member address when the Gregale-owned fabric is
// enabled; it is omitted for external/provider route-only attachments.
type AppPrivateNetworkAttachment struct {
	ID           string                        `json:"id"`
	NetworkID    string                        `json:"network_id"`
	Region       string                        `json:"region"`
	CIDRs        []string                      `json:"cidrs"`
	AllowedCIDRs []string                      `json:"allowed_cidrs,omitempty"`
	Address      string                        `json:"address,omitempty"`
	Status       string                        `json:"status"`
	StatusDetail string                        `json:"status_detail,omitempty"`
	Nodes        []AppPrivateNetworkNodeStatus `json:"nodes,omitempty"`
	CreatedAt    *time.Time                    `json:"created_at,omitempty"`
	UpdatedAt    *time.Time                    `json:"updated_at,omitempty"`
}

// AppPrivateNetworkNodeStatus is the last durable convergence result for one
// live compute node. Fabric and route stages are independent because a node
// bridge can be ready while policy publication is still failing.
type AppPrivateNetworkNodeStatus struct {
	NodeID       string     `json:"node_id"`
	FabricStatus string     `json:"fabric_status,omitempty"`
	FabricDetail string     `json:"fabric_detail,omitempty"`
	RouteStatus  string     `json:"route_status,omitempty"`
	RouteDetail  string     `json:"route_detail,omitempty"`
	ObservedAt   *time.Time `json:"observed_at,omitempty"`
}

// AppPrivateNetworkAttachmentResponse is returned by the private-network
// attachment endpoint. FeatureEnabled and PlanAllowed let clients render a
// stable capability/upgrade state without another plan lookup.
type AppPrivateNetworkAttachmentResponse struct {
	FeatureEnabled bool                         `json:"feature_enabled"`
	PlanAllowed    bool                         `json:"plan_allowed"`
	MaxCIDRs       int                          `json:"max_cidrs"`
	Attachment     *AppPrivateNetworkAttachment `json:"attachment"`
}

// AppPrivateNetworkAttachmentRequest is the body of PUT
// /v1/apps/{slug}/network/private. A PUT replaces the app's attachment intent.
type AppPrivateNetworkAttachmentRequest struct {
	NetworkID string   `json:"network_id"`
	Region    string   `json:"region,omitempty"`
	CIDRs     []string `json:"cidrs,omitempty"`
	// AllowedCIDRs enables the opt-in private-network policy. Empty keeps
	// legacy allow-all semantics; populated ranges are enforced symmetrically
	// for private egress and ingress.
	AllowedCIDRs []string `json:"allowed_cidrs,omitempty"`
}

// AdminSetGithubWebhookSecretRequest is the body shape for
// POST /v1/admin/github-webhook-secrets (PR-D / ADR-012 §7
// amendment). Per-tenant override of the platform-wide
// FAAS_GITHUB_WEBHOOK_SECRET so a leaked tenant secret can
// rotate without coordinating every GitHub App install.
//
// InstallationID is the GitHub Apps installation_id (signed
// bigint). SecretHex is the secret in lowercase hex (16..128
// hex chars; server-side bytea-stored). The CLI takes hex so
// the plaintext never has to be a binary argv value or land in
// shell history; the apid handler hex-decodes before the
// INSERT.
//
// Auth: admin-scoped API key (ScopesAdminOnly) + email in
// FAAS_ADMIN_EMAILS allowlist (matching the credit + sign-keys
// routes). Mounted in apid under the existing
// authLimited → requireMFA → requireScope chain
// (cmd/apid/server.go).
type AdminSetGithubWebhookSecretRequest struct {
	InstallationID int64  `json:"installation_id"`
	SecretHex      string `json:"secret_hex"`
}

// AdminSetGithubWebhookSecretResponse is the row shape echoed
// back to the operator so a CI loop can confirm the rotation
// landed (UpgradedBy stamps the admin id; UpgradedAt is the
// RFC 3339 timestamp from now()). The Prometheus counter
// githubd_webhook_secret_total{status="set"} is emitted
// server-side at the apid handler.
type AdminSetGithubWebhookSecretResponse struct {
	InstallationID int64     `json:"installation_id"`
	UpgradedAt     time.Time `json:"upgraded_at"`
	UpgradedBy     string    `json:"upgraded_by"`
}

// SidecarType is the closed enum on Sidecar.Type (issue #463 /
// ADR-068 §Decision 1). A deployment may have one init helper and up to
// SidecarLongRunningCapMax concurrent sidecars, subject to SidecarCapMax.
type SidecarType string

const (
	// SidecarTypeInit runs ONCE before the main workload. Exit
	// code 0 → continue, non-zero → fail the deploy with
	// `failure_class=user_error` (PR-B's runtime contract). The
	// common shape is a DB migrator: "run this image once, then
	// start the app".
	SidecarTypeInit SidecarType = "init"
	// SidecarTypeSidecar runs ALONGSIDE the main workload for
	// the lifetime of the instance. Common shape is a metrics
	// scraper exposing /metrics on the tenant netns.
	SidecarTypeSidecar SidecarType = "sidecar"
)

// CompanionPreset is the closed set of platform-managed companion images.
// Deploy-time resolution replaces a preset-only declaration with an
// operator-configured digest-pinned image before the deployment is persisted.
type CompanionPreset string

const (
	CompanionPresetOpenTelemetry CompanionPreset = "opentelemetry"
	CompanionPresetSentry        CompanionPreset = "sentry"
	CompanionPresetDogStatsD     CompanionPreset = "datadog-dogstatsd"
)

// NormalizeCompanionPreset canonicalizes a preset name and reports whether it
// belongs to the closed platform catalog.
func NormalizeCompanionPreset(value string) (CompanionPreset, bool) {
	preset := CompanionPreset(strings.ToLower(strings.TrimSpace(value)))
	switch preset {
	case CompanionPresetOpenTelemetry, CompanionPresetSentry, CompanionPresetDogStatsD:
		return preset, true
	default:
		return "", false
	}
}

// WorkloadDependencyCondition controls when a workload may start after one
// of its dependencies reaches a lifecycle milestone. An empty condition is
// treated as started for backwards-compatible clients that omit it.
type WorkloadDependencyCondition string

const (
	WorkloadDependencyStarted               WorkloadDependencyCondition = "started"
	WorkloadDependencyHealthy               WorkloadDependencyCondition = "healthy"
	WorkloadDependencyCompletedSuccessfully WorkloadDependencyCondition = "completed_successfully"
)

// WorkloadDependency describes one dependency in a bounded workload set.
// Name is "main" for the primary workload or the name of another sidecar.
type WorkloadDependency struct {
	Name      string                      `json:"name"`
	Condition WorkloadDependencyCondition `json:"condition,omitempty"`
}

func validateMainWorkloadDependencies(dependencies []WorkloadDependency) *Problem {
	if len(dependencies) > WorkloadDependencyCapMax {
		return NewProblem(http.StatusBadRequest, CodeValidation,
			"Invalid primary workload dependency",
			fmt.Sprintf("overrides.main_depends_on has %d dependencies; max is %d.", len(dependencies), WorkloadDependencyCapMax))
	}
	seen := make(map[string]struct{}, len(dependencies))
	for i, dependency := range dependencies {
		if dependency.Name == "main" || !sidecarNameRe.MatchString(dependency.Name) {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid primary workload dependency",
				fmt.Sprintf("overrides.main_depends_on[%d].name %q is not a companion name.", i, dependency.Name))
		}
		if _, ok := seen[dependency.Name]; ok {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid primary workload dependency",
				fmt.Sprintf("overrides.main_depends_on depends on companion %q more than once.", dependency.Name))
		}
		seen[dependency.Name] = struct{}{}
		switch dependency.Condition {
		case "", WorkloadDependencyStarted, WorkloadDependencyHealthy, WorkloadDependencyCompletedSuccessfully:
		default:
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid primary workload dependency",
				fmt.Sprintf("overrides.main_depends_on[%d].condition %q is invalid; use started, healthy, or completed_successfully.", i, dependency.Condition))
		}
	}
	return nil
}

// EvictionPriority is the per-app tier classification (issue #475).
// 'best_effort' keeps the historical LRU-by-last_request_at reaper
// behaviour: under cross-account RAM pressure, schedd may park the
// instance to make room for someone else's bursty workload. 'reserved'
// still obeys idle / per-account / per-app caps but is protected from
// cross-account RAM-pressure eviction — every best_effort candidate
// is drained before any reserved is parked. The category is closed
// and the values are SQL CHECK (apps_eviction_priority_chk) — adding
// a third tier is a migration + ADR + handler + reaper sort change,
// not a config flag. The schema default is 'best_effort' for every
// pre-#475 row.
type EvictionPriority string

const (
	// EvictionPriorityBestEffort is the pre-#475 default tier. The
	// reaper treats this instance as a fair candidate for
	// cross-account RAM-pressure eviction; LRU-by-last_request_at
	// applies unchanged.
	EvictionPriorityBestEffort EvictionPriority = "best_effort"
	// EvictionPriorityReserved is the opt-in protected tier
	// (Plan.EvictionPriorityReservedAllowed; per-account
	// ReservedConcurrencyPerAccount cap). The reaper still reaps
	// idle / aggressive paths and the per-account RAM cap still
	// applies; this tier only protects against the cross-account
	// RAM-pressure eviction path.
	EvictionPriorityReserved EvictionPriority = "reserved"
)

// sidecarNameRe matches RFC 1123 label: lowercase alphanumeric + dash,
// 1..63 chars, starts with [a-z0-9]. Mirrors the `apps.slug` regex
// shape so the dashboard and CLI can use the same identifier
// grammar for app-sidecar and app-slug paths. Anchored.
var sidecarNameRe = lazyregexp.New(`^[a-z0-9][a-z0-9-]{0,62}$`)

// sidecarImageRe is the digest-pinning predicate for a sidecar
// image reference. Mirrors the canonical pattern at
// cmd/apid/handlers.go:484 (digestPinnedRE) — duplicated here
// because pkg/api cannot import cmd/apid (the daemon import
// direction is one-way: cmd/apid → pkg/api). PR-B's runtime
// effect may promote this to a single shared helper in pkg/oci
// if imaged's pull path also wants the API gate inline; for
// PR-A the two-call-site duplication is acceptable.
var sidecarImageRe = lazyregexp.New(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*(:[0-9]+)?/[A-Za-z0-9_./-]+@sha256:[0-9a-f]{64}$`)

// ValidCompanionImageReference reports whether ref is an immutable OCI digest
// accepted for a custom or platform-managed companion.
func ValidCompanionImageReference(ref string) bool {
	return sidecarImageRe.MatchString(ref)
}

// Sidecar is one entry in the deploy request's `companions` array
// (legacy spelling: `sidecars`). A deployment may declare one init helper
// and up to SidecarLongRunningCapMax concurrently running companions; the
// total helper cap is enforced by `Sidecars.Validate` and the database.
//
// The env map is stored envelope-sealed at rest via
// `secretbox.SealBytes` (namespace="sidecar_env", mirrors
// `AppSecret`'s namespace="secrets"); the wire shape is plaintext
// (the apid handler seals post-decode). Plaintext values NEVER
// appear in any `slog` field, audit payload, error string, or
// HTTP response — pinned by capture-based tests in
// cmd/apid/handlers_deployments_test.go.
//
// A custom image reference MUST be digest-pinned (`repo@sha256:...`). A
// managed preset may omit it because apid resolves an operator-pinned digest.
// Tag-pinning is the documented OCI supply-chain attack vector;
// the runtime image already enforces this in pkg/imaged; the
// API gate surfaces a useful error at the client side before
// the request reaches imaged.
//
// RamMB is the cgroup memory ceiling for this sidecar (PR-B
// wires the cgroup scope). 0 means "absent / inherit the app's
// plan RAM" (the common case). 32..512 enforced at the API
// layer; the "+8 MB" baseline (PerVMOverheadMB) is added once
// per instance in PR-B's admission, not per sidecar.
//
// CPUMillicores is this sidecar's sustained host/container CPU
// quota in millicores. 0 preserves the app-level CPU plan cap;
// non-zero values must be one of 250, 500, or 1000.
type Sidecar struct {
	// Name matches the RFC 1123 label grammar. Unique within a
	// single request. Required.
	Name string `json:"name"`
	// Preset selects a platform-managed companion. When Image is omitted, apid
	// resolves the preset through its operator-configured digest catalog before
	// validation and persistence. An explicit digest-pinned Image overrides the
	// catalog while retaining the preset's manifest defaults.
	Preset string `json:"preset,omitempty"`
	// Image is the digest-pinned OCI reference (`repo@sha256:...`).
	// Tag references are rejected. Required unless Preset is set.
	Image string `json:"image,omitempty"`
	// Type is the closed enum (init | sidecar). A deployment may declare one
	// init helper and multiple long-running sidecars. Required.
	Type SidecarType `json:"type"`
	// Cmd is the argv array (the image's ENTRYPOINT is unchanged;
	// Cmd overrides the CMD). Every element non-empty if present.
	Cmd []string `json:"cmd,omitempty"`
	// Env is the env map. Key per `ValidateEnvKey`
	// (^[A-Za-z][A-Za-z0-9_]*$); per-value byte cap per
	// `Limits.EnvValueMaxBytes`. Values are sealed at rest via
	// secretbox. Plaintext on the wire; sealed on the column.
	Env map[string]string `json:"env,omitempty"`
	// EnvSecrets is an explicit per-sidecar allowlist of app secrets.
	// Each entry maps an environment key to the same-named app secret
	// (`DB_URL`: `secret:DB_URL`). Values are resolved in the
	// deployment's scope; sidecars never inherit the main workload's set.
	// Restart is the default delivery path. Long-running sidecars can also opt
	// into runtime projection and signal delivery through image metadata.
	EnvSecrets map[string]string `json:"env_secrets,omitempty"`
	// Port is the listen port. 0 means "absent / fall back to
	// image default" (1..65535 enforced at the API layer). The
	// host-side plumbing that propagates this value to netns +
	// vmmd waitReady + runners ships in PR-B / PR-C; PR-A only
	// persists the field.
	Port int `json:"port,omitempty"`
	// PrimaryIngress routes the application's normal public hostname to this
	// long-running companion. This is intended for custom reverse proxies. It
	// requires an explicit Port and is not valid for one-shot init workloads.
	PrimaryIngress bool `json:"primary_ingress,omitempty"`
	// RamMB is the cgroup memory ceiling for this sidecar. 0
	// means "absent / inherit the plan RAM" (the common case).
	// 32..512 enforced at the API layer.
	RamMB int `json:"ram_mb,omitempty"`
	// ScratchMB is the customer-selectable writable /tmp tmpfs ceiling for
	// this sidecar. 0 derives a safe default from RamMB (or 64 MiB when RAM
	// is inherited); explicit values are bounded to 16..512 MiB.
	ScratchMB int `json:"scratch_mb,omitempty"`
	// CPUMillicores is the per-sidecar sustained CPU ceiling.
	// 0 preserves the plan CPU quota, non-zero values are one of
	// 250, 500, or 1000.
	CPUMillicores int `json:"cpu_millicores,omitempty"`
	// DiskIOProfile selects the per-workload cgroup v2 io.weight policy.
	// Empty inherits the guest default; supported values are low, standard,
	// and high.
	DiskIOProfile string `json:"disk_io_profile,omitempty"`
	// Essential defaults to true. If true and the workload exits
	// non-zero: the dependency set fails (`failure_class=user_error`)
	// and essential long-running sidecars restart-loop. If false,
	// the failure is logged and the other workloads continue.
	// *bool so the wire form can distinguish "don't set" (nil)
	// from "explicit true/false". PR-A only persists the field;
	// the runtime effect is PR-B.
	Essential *bool `json:"essential,omitempty"`
	// StartupProbe gates this workload's healthy lifecycle state. If omitted,
	// the image's OCI HEALTHCHECK remains the startup probe. The legacy OCI
	// test/interval_s/retries shape remains accepted for compatibility.
	StartupProbe *SidecarProbe `json:"startup_probe,omitempty"`
	// LivenessProbe is an optional steady-state probe for long-running sidecars.
	// When omitted, the effective startup probe is also used for liveness to
	// preserve the pre-existing sidecar healthcheck behavior.
	LivenessProbe *SidecarProbe `json:"liveness_probe,omitempty"`
	// ReadinessProbe is a reversible traffic gate for the primary-ingress
	// companion. It must pass during startup before the instance can serve
	// traffic; later failures withdraw the instance without killing it.
	ReadinessProbe *SidecarProbe `json:"readiness_probe,omitempty"`
	// DependsOn gates this workload on another workload's lifecycle state.
	// At most WorkloadDependencyCapMax unique targets are accepted. An omitted
	// condition means started. Init workloads remain prerequisites of the main
	// workload and long-running sidecars for compatibility.
	DependsOn []WorkloadDependency `json:"depends_on,omitempty"`
}

// Validate enforces ADR-068 §Decisions 1, 2, 4, 5: name grammar,
// digest-pinning, type ∈ {init, sidecar}, cmd element non-empty,
// env key grammar + per-value byte cap, port 0/absent or 1..65535,
// ram_mb 0/inherit or 32..512, stateful denylist, and dependency
// condition/name syntax.
//
// Returns nil on success or a *Problem with RFC 7807 status 400
// (or 403 for stateful image). The handler maps this directly to
// api.WriteProblem; no further error wrapping needed.
// ValidSidecarName is shared by the API and private artifact storage boundary.
func ValidSidecarName(name string) bool {
	return name != "main" && sidecarNameRe.MatchString(name)
}

func (s *Sidecar) Validate(limits Limits) *Problem {
	if s == nil {
		return nil
	}
	if !sidecarNameRe.MatchString(s.Name) {
		return ErrSidecarInvalidName(s.Name)
	}
	if s.Name == "main" {
		return NewProblem(http.StatusBadRequest, CodeValidation,
			"Invalid sidecar name",
			"sidecar name \"main\" is reserved for the primary workload.")
	}
	if s.Preset != "" {
		preset, ok := NormalizeCompanionPreset(s.Preset)
		if !ok {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid companion preset",
				fmt.Sprintf("companion %q uses unsupported preset %q.", s.Name, s.Preset))
		}
		s.Preset = string(preset)
	}
	if s.Image == "" && s.Preset == "" {
		return ErrSidecarInvalidImage(s.Name,
			fmt.Errorf("image is required when preset is omitted"))
	}
	if s.Image != "" && !sidecarImageRe.MatchString(s.Image) {
		return ErrSidecarInvalidImage(s.Name,
			fmt.Errorf("not a digest-pinned reference (got %q)", s.Image))
	}
	// Stateful denylist gate (ADR-068 §Decision 4). The image is
	// already digest-pinned above, so the reference shape is
	// `repo@sha256:...`; the statefuldenylist matcher strips the
	// digest suffix + any registry hostname and probes every path
	// segment against the denylist set. The matcher is shared with
	// the imaged runtime gate (pkg/statefuldenylist) so the
	// apid-side 403 and the imaged pull-path rejection agree on
	// every reference shape. A 403 here pre-empts the request
	// before it ever reaches imaged — the customer sees a useful
	// error in their browser, not a pending→failed transition.
	if s.Image != "" {
		if hint, denied := statefuldenylist.Match(s.Image); denied {
			return ErrSidecarStatefulDeniedWithHint(s.Name, s.Image, hint)
		}
	}
	if s.Type != SidecarTypeInit && s.Type != SidecarTypeSidecar {
		return ErrSidecarInvalidType(s.Name, string(s.Type))
	}
	for i, c := range s.Cmd {
		if c == "" {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid sidecar",
				fmt.Sprintf("sidecar[%q].cmd[%d] is empty; every argv element must be non-empty.", s.Name, i))
		}
	}
	for k, v := range s.Env {
		if p := ValidateEnvKey(k); p != nil {
			return p
		}
		if limits.EnvValueMaxBytes > 0 && len(v) > limits.EnvValueMaxBytes {
			return NewProblem(http.StatusRequestEntityTooLarge,
				CodeEnvVarValueTooLarge, "Invalid sidecar env",
				fmt.Sprintf("sidecar[%q].env[%q] value is %d bytes; max is %d.",
					s.Name, k, len(v), limits.EnvValueMaxBytes)).
				WithLimit(int64(limits.EnvValueMaxBytes), int64(len(v)))
		}
	}
	for k, ref := range s.EnvSecrets {
		if p := ValidateEnvKey(k); p != nil {
			return p
		}
		if _, duplicate := s.Env[k]; duplicate {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid sidecar env",
				fmt.Sprintf("sidecar[%q] env and env_secrets both define %q.", s.Name, k))
		}
		if !strings.HasPrefix(ref, SecretRefPrefix) {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid sidecar env_secrets",
				fmt.Sprintf("sidecar[%q].env_secrets[%q] must reference an app secret as %q%s.", s.Name, k, SecretRefPrefix, k))
		}
		secretKey := strings.TrimPrefix(ref, SecretRefPrefix)
		if !SecretRefNameRe.MatchString(secretKey) || secretKey != k {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid sidecar env_secrets",
				fmt.Sprintf("sidecar[%q].env_secrets[%q] must reference the same app secret name (%q%s).", s.Name, k, SecretRefPrefix, k))
		}
		if limits.EnvValueMaxBytes > 0 && len(ref) > limits.EnvValueMaxBytes {
			return ErrEnvVarValueTooLarge(limits, len(ref))
		}
	}
	if s.Port != 0 && (s.Port < 1 || s.Port > 65535) {
		return ErrSidecarInvalidPort(s.Port)
	}
	if s.PrimaryIngress && s.Type != SidecarTypeSidecar {
		return NewProblem(http.StatusBadRequest, CodeValidation,
			"Invalid companion ingress",
			fmt.Sprintf("companion %q must be a long-running sidecar to serve primary ingress.", s.Name))
	}
	if s.PrimaryIngress && s.Port == 0 {
		return NewProblem(http.StatusBadRequest, CodeValidation,
			"Invalid companion ingress",
			fmt.Sprintf("companion %q must declare port when primary_ingress is true.", s.Name))
	}
	if s.RamMB != 0 && (s.RamMB < 32 || s.RamMB > 512) {
		return ErrSidecarInvalidRamMB(s.RamMB)
	}
	if s.ScratchMB != 0 && (s.ScratchMB < SidecarScratchMBMin || s.ScratchMB > SidecarScratchMBMax) {
		return ErrSidecarInvalidScratchMB(s.ScratchMB)
	}
	if s.CPUMillicores != 0 && !ValidAppCPUMillicores(s.CPUMillicores) {
		return ErrSidecarInvalidCPUMillicores(s.CPUMillicores)
	}
	if !ValidSidecarDiskIOProfile(s.DiskIOProfile) {
		return ErrSidecarInvalidDiskIOProfile(s.DiskIOProfile)
	}
	if p := validateSidecarProbe(s.Name, "startup_probe", s.StartupProbe); p != nil {
		return p
	}
	if s.LivenessProbe != nil && s.Type != SidecarTypeSidecar {
		return NewProblem(http.StatusBadRequest, CodeValidation,
			"Invalid sidecar liveness probe",
			fmt.Sprintf("sidecar[%q].liveness_probe is only valid for type=sidecar.", s.Name))
	}
	if p := validateSidecarProbe(s.Name, "liveness_probe", s.LivenessProbe); p != nil {
		return p
	}
	if s.ReadinessProbe != nil {
		if s.Type != SidecarTypeSidecar || !s.PrimaryIngress {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid sidecar readiness probe",
				fmt.Sprintf("sidecar[%q].readiness_probe is only valid for a primary_ingress sidecar.", s.Name))
		}
		if len(s.ReadinessProbe.Test) == 1 && s.ReadinessProbe.Test[0] == "NONE" {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid sidecar readiness probe",
				fmt.Sprintf("sidecar[%q].readiness_probe cannot be disabled with test NONE.", s.Name))
		}
	}
	if p := validateSidecarProbe(s.Name, "readiness_probe", s.ReadinessProbe); p != nil {
		return p
	}
	if len(s.DependsOn) > WorkloadDependencyCapMax {
		return NewProblem(http.StatusBadRequest, CodeValidation,
			"Invalid sidecar dependency",
			fmt.Sprintf("sidecar[%q] has %d dependencies; max is %d.", s.Name, len(s.DependsOn), WorkloadDependencyCapMax))
	}
	seenDeps := make(map[string]struct{}, len(s.DependsOn))
	for i, dep := range s.DependsOn {
		if !sidecarNameRe.MatchString(dep.Name) && dep.Name != "main" {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid sidecar dependency",
				fmt.Sprintf("sidecar[%q].depends_on[%d].name %q is not a workload name.", s.Name, i, dep.Name))
		}
		if dep.Name == s.Name {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid sidecar dependency",
				fmt.Sprintf("sidecar[%q] cannot depend on itself.", s.Name))
		}
		if _, ok := seenDeps[dep.Name]; ok {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid sidecar dependency",
				fmt.Sprintf("sidecar[%q] depends on workload %q more than once.", s.Name, dep.Name))
		}
		seenDeps[dep.Name] = struct{}{}
		switch dep.Condition {
		case "", WorkloadDependencyStarted, WorkloadDependencyHealthy, WorkloadDependencyCompletedSuccessfully:
		default:
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid sidecar dependency",
				fmt.Sprintf("sidecar[%q].depends_on[%d].condition %q is invalid; use started, healthy, or completed_successfully.", s.Name, i, dep.Condition))
		}
	}
	return nil
}

// SidecarProbe describes one container-local probe. The Test and legacy timing
// fields retain the original OCI HEALTHCHECK-shaped startup_probe contract;
// new callers should use exactly one of Exec, HTTPGet, TCPSocket, or GRPC.
// SidecarProbe aliases the OCI healthcheck wire model so callers compiled
// against the original startup_probe Go field type remain source-compatible.
type SidecarProbe = AppManifestHealthcheck

type SidecarExecProbe struct {
	Command []string `json:"command" yaml:"command" toml:"command"`
}

type SidecarHTTPGetProbe struct {
	Path string `json:"path,omitempty" yaml:"path,omitempty" toml:"path,omitempty"`
	Port int    `json:"port,omitempty" yaml:"port,omitempty" toml:"port,omitempty"`
}

type SidecarTCPSocketProbe struct {
	Port int `json:"port,omitempty" yaml:"port,omitempty" toml:"port,omitempty"`
}

type SidecarGRPCProbe struct {
	Port    int    `json:"port,omitempty" yaml:"port,omitempty" toml:"port,omitempty"`
	Service string `json:"service,omitempty" yaml:"service,omitempty" toml:"service,omitempty"`
}

func validateSidecarProbe(name, field string, probe *SidecarProbe) *Problem {
	if probe == nil {
		return nil
	}
	invalid := func(detail string) *Problem {
		return NewProblem(http.StatusBadRequest, CodeValidation,
			"Invalid sidecar probe",
			fmt.Sprintf("sidecar[%q].%s %s", name, field, detail))
	}
	if probe.ImageTiming != nil {
		return invalid("image_timing is reserved for image metadata; use second-based probe timing overrides.")
	}
	actions := 0
	if len(probe.Test) > 0 {
		actions++
	}
	if probe.Exec != nil {
		actions++
	}
	if probe.HTTPGet != nil {
		actions++
	}
	if probe.TCPSocket != nil {
		actions++
	}
	if probe.GRPC != nil {
		actions++
	}
	if actions != 1 {
		return invalid("must specify exactly one of exec, http_get, tcp_socket, grpc, or the legacy test field.")
	}
	if len(probe.Test) > 0 {
		switch probe.Test[0] {
		case "NONE":
			if len(probe.Test) != 1 {
				return invalid("test with NONE must contain exactly one element.")
			}
		case "CMD", "CMD-SHELL":
			if len(probe.Test) < 2 || probe.Test[1] == "" {
				return invalid(fmt.Sprintf("test %s requires a non-empty command.", probe.Test[0]))
			}
			if probe.Test[0] == "CMD-SHELL" && len(probe.Test) != 2 {
				return invalid("test CMD-SHELL requires exactly one command string.")
			}
		default:
			return invalid("test must start with CMD, CMD-SHELL, or NONE.")
		}
	}
	if probe.Exec != nil {
		if len(probe.Exec.Command) == 0 {
			return invalid("exec.command must contain at least one non-empty argv element.")
		}
		for _, arg := range probe.Exec.Command {
			if arg == "" {
				return invalid("exec.command elements must be non-empty.")
			}
		}
	}
	if probe.HTTPGet != nil {
		if probe.HTTPGet.Path != "" && !strings.HasPrefix(probe.HTTPGet.Path, "/") {
			return invalid("http_get.path must start with '/'.")
		}
		if probe.HTTPGet.Port < 0 || probe.HTTPGet.Port > 65535 {
			return invalid("http_get.port must be 0 (container port) or in 1..65535.")
		}
	}
	if probe.TCPSocket != nil && (probe.TCPSocket.Port < 0 || probe.TCPSocket.Port > 65535) {
		return invalid("tcp_socket.port must be 0 (container port) or in 1..65535.")
	}
	if probe.GRPC != nil {
		if probe.GRPC.Port < 0 || probe.GRPC.Port > 65535 {
			return invalid("grpc.port must be 0 (container port) or in 1..65535.")
		}
		if utf8.RuneCountInString(probe.GRPC.Service) > SidecarGRPCProbeServiceMaxLength {
			return invalid(fmt.Sprintf("grpc.service must be at most %d characters.", SidecarGRPCProbeServiceMaxLength))
		}
	}
	period := probe.PeriodS
	if period == 0 {
		period = probe.IntervalS
	} else if probe.IntervalS != 0 && probe.IntervalS != period {
		return invalid("period_s and legacy interval_s cannot disagree.")
	}
	failures := probe.FailureThreshold
	if failures == 0 {
		failures = probe.Retries
	} else if probe.Retries != 0 && probe.Retries != failures {
		return invalid("failure_threshold and legacy retries cannot disagree.")
	}
	if period < 0 || period > 300 || probe.TimeoutS < 0 || probe.TimeoutS > 120 ||
		probe.InitialDelayS < 0 || probe.InitialDelayS > 600 || probe.StartPeriodS < 0 || probe.StartPeriodS > 600 ||
		failures < 0 || failures > 20 || probe.SuccessThreshold < 0 || probe.SuccessThreshold > 20 {
		return invalid("period, timeout, delay, and threshold values are outside their supported ranges.")
	}
	effectivePeriod := period
	if effectivePeriod == 0 {
		if len(probe.Test) > 0 {
			effectivePeriod = 30
		} else {
			effectivePeriod = 10
		}
	}
	if probe.TimeoutS > 0 && probe.TimeoutS > effectivePeriod {
		return invalid("timeout_s cannot exceed period_s.")
	}
	return nil
}

// Validate enforces the global helper cap, one-init/four-running-companion
// cardinality bounds, name uniqueness, and per-sidecar `Validate`.
//
// The limits argument is reserved for a future per-plan
// `SidecarAllowed` gate (PR-A's accessor returns true for every
// plan; the gate is currently unused). Passing the limits keeps
// the signature forward-compatible without an ADR delta.
func (ss Sidecars) Validate(limits Limits) *Problem {
	return ss.ValidateWithMainDependencies(nil, limits)
}

// ValidateWithMainDependencies checks both companion declarations and the
// complete primary/companion startup graph. It preserves Validate's existing
// behavior for callers that do not configure primary workload dependencies.
func (ss Sidecars) ValidateWithMainDependencies(mainDependencies []WorkloadDependency, limits Limits) *Problem {
	if p := validateMainWorkloadDependencies(mainDependencies); p != nil {
		return p
	}
	if len(ss) == 0 && len(mainDependencies) == 0 {
		return nil
	}
	if len(ss) > SidecarCapMax {
		return ErrSidecarCapExceeded(len(ss), SidecarCapMax)
	}
	seen := map[SidecarType]int{}
	names := map[string]bool{}
	types := make(map[string]SidecarType, len(ss))
	primaryIngress := ""
	for i := range ss {
		if p := ss[i].Validate(limits); p != nil {
			return p
		}
		if names[ss[i].Name] {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid sidecar",
				fmt.Sprintf("sidecar name %q appears more than once.", ss[i].Name))
		}
		names[ss[i].Name] = true
		types[ss[i].Name] = ss[i].Type
		if ss[i].PrimaryIngress {
			if primaryIngress != "" {
				return NewProblem(http.StatusBadRequest, CodeValidation,
					"Invalid companion ingress",
					fmt.Sprintf("companions %q and %q both request primary ingress; only one is allowed.", primaryIngress, ss[i].Name))
			}
			primaryIngress = ss[i].Name
		}
		seen[ss[i].Type]++
		if ss[i].Type == SidecarTypeInit && seen[ss[i].Type] > 1 {
			return ErrSidecarInvalidType(ss[i].Name,
				fmt.Sprintf("at most one sidecar of type %q (got %d)", ss[i].Type, seen[ss[i].Type]))
		}
		if ss[i].Type == SidecarTypeSidecar && seen[ss[i].Type] > SidecarLongRunningCapMax {
			return ErrSidecarCapExceeded(seen[ss[i].Type], SidecarLongRunningCapMax)
		}
	}
	// Validate the complete graph, including compatibility edges that keep
	// init workloads ahead of the main and long-running sidecars. This catches
	// unknown names and cycles before the request is persisted or reaches
	// guest-init.
	deps := map[string][]string{"main": nil}
	for _, dependency := range mainDependencies {
		if !names[dependency.Name] {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid primary workload dependency",
				fmt.Sprintf("primary workload depends on unknown companion %q.", dependency.Name))
		}
		if types[dependency.Name] != SidecarTypeSidecar {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid primary workload dependency",
				fmt.Sprintf("primary workload dependency %q must target a long-running companion; init companions already gate primary startup.", dependency.Name))
		}
		deps["main"] = append(deps["main"], dependency.Name)
	}
	for _, sc := range ss {
		for _, dep := range sc.DependsOn {
			if dep.Name != "main" && !names[dep.Name] {
				return NewProblem(http.StatusBadRequest, CodeValidation,
					"Invalid sidecar dependency",
					fmt.Sprintf("sidecar[%q] depends on unknown workload %q.", sc.Name, dep.Name))
			}
			deps[sc.Name] = append(deps[sc.Name], dep.Name)
		}
	}
	for _, sc := range ss {
		if sc.Type == SidecarTypeInit {
			deps["main"] = appendUniqueDependencyName(deps["main"], sc.Name)
		}
	}
	for _, sc := range ss {
		if sc.Type == SidecarTypeSidecar {
			for _, init := range ss {
				if init.Type == SidecarTypeInit {
					deps[sc.Name] = appendUniqueDependencyName(deps[sc.Name], init.Name)
				}
			}
		}
	}
	state := make(map[string]uint8, len(deps))
	var visit func(string) *Problem
	visit = func(name string) *Problem {
		switch state[name] {
		case 1:
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid sidecar dependencies",
				fmt.Sprintf("workload dependency graph contains a cycle involving %q.", name))
		case 2:
			return nil
		}
		state[name] = 1
		for _, dep := range deps[name] {
			if p := visit(dep); p != nil {
				return p
			}
		}
		state[name] = 2
		return nil
	}
	for _, sc := range ss {
		if p := visit(sc.Name); p != nil {
			return p
		}
	}
	if p := visit("main"); p != nil {
		return p
	}
	return nil
}

// ValidatePortConflicts rejects explicitly declared workload ports that would
// collide inside the shared task network namespace. Port zero on a sidecar is
// intentionally ignored: init/worker sidecars commonly have no listener and
// image-derived ports are checked again by guest-init once the baked manifest
// is available. A zero mainPort uses the platform's 8080 contract; a negative
// mainPort means the main port is not known yet (the build decides it), so
// only the companions are compared with each other.
func (ss Sidecars) ValidatePortConflicts(mainPort int) *Problem {
	if mainPort == 0 {
		mainPort = DefaultAppPort
	}
	ports := make(map[int]string, 1+len(ss))
	if mainPort >= 1 && mainPort <= 65535 {
		ports[mainPort] = "main"
	}
	for _, sidecar := range ss {
		if sidecar.Port == 0 {
			continue
		}
		if previous, exists := ports[sidecar.Port]; exists {
			return NewProblem(http.StatusBadRequest, CodeValidation,
				"Invalid workload ports",
				fmt.Sprintf("workloads %q and %q both claim port %d; workloads share one network namespace and must use distinct ports.", previous, sidecar.Name, sidecar.Port))
		}
		ports[sidecar.Port] = sidecar.Name
	}
	return nil
}

func appendUniqueDependencyName(names []string, name string) []string {
	for _, existing := range names {
		if existing == name {
			return names
		}
	}
	return append(names, name)
}

// --- per-account egress allowlist extra (issue #679 / PR-B / ADR-082) ---

// MaxAccountEgressAllowlistExtra is the admin-set ceiling on the
// per-account additive budget on top of the plan's
// apps.egress_allowlist cap (issue #679 / PR-B / ADR-082). Flat
// 1024 — comfortably above the largest realistic override a Pro
// or Scale account needs (Pro 16 + 1008 = 1024 max, Scale 64 +
// 960 = 1024 max). The cap is intentional: a single account's
// effective allowlist approaching 1024 entries is a customer-
// abuse signal (a misconfigured SDK would round-trip the entire
// internet into the per-app set). Operators wanting more should
// use the operator-bundle (PR-A / ADR-081) which is a separate
// additive axis that doesn't consume per-account slot.
const MaxAccountEgressAllowlistExtra = 1024

// SetAccountEgressAllowlistExtraRequest is the body of
// PATCH /v1/account/egress_allowlist_extra (issue #679 / PR-B /
// ADR-082). Extra is the per-account additive budget on top of
// the plan cap. Extra < 0 is rejected at the apid gate with
// ErrAccountEgressAllowlistExtraOutOfRange; Extra > 1024 is the
// admin-set ceiling (MaxAccountEgressAllowlistExtra). Extra ==
// 0 clears the override (the plan cap is authoritative again).
type SetAccountEgressAllowlistExtraRequest struct {
	Extra int `json:"extra"`
}

// AccountEgressAllowlistExtraResponse is the body of GET
// /v1/account/egress_allowlist_extra (issue #679 / PR-B /
// ADR-082). Extra is the per-account additive budget; PlanCap
// is the plan-only cap (Pro 16 / Scale 64 / Free,Hobby 0); the
// effective cap is PlanCap + Extra. MaxExtra is the admin-set
// ceiling (1024) so the dashboard can render the range slider
// without a second round-trip.
type AccountEgressAllowlistExtraResponse struct {
	Extra    int `json:"extra"`
	PlanCap  int `json:"plan_cap"`
	MaxExtra int `json:"max_extra"`
}

// ----------------------------------------------------------------------------
// Edge rules (ADR-089). Seven per-kind action shapes share one
// EdgeRuleResponse; the action column is jsonb in the schema and
// json.RawMessage on the wire so the SDK / Node / Python
// generators don't need to model every kind. A typed SDK that
// unmarshals into one of seven structs based on Kind is a
// follow-up ergonomic PR.
//
// Every per-kind *Action has a Validate() *Problem method so the
// apid handler can short-circuit on bad input before the store
// is touched. The validator is the canonical "closed enum + size
// bounds" shape used by PublicAuthBlock.Validate and
// CreateDeploymentOverrides.Validate.
// ----------------------------------------------------------------------------

// EdgeRuleRouteAction re-targets the request to another app owned
// by the same account.
type EdgeRuleRouteAction struct {
	TargetAppSlug string `json:"target_app_slug"`
}

func (a *EdgeRuleRouteAction) Validate() *Problem {
	if a == nil {
		return ErrValidation("route action is required")
	}
	if a.TargetAppSlug == "" {
		return ErrValidation("route action requires target_app_slug")
	}
	if len(a.TargetAppSlug) > 40 {
		return ErrValidation(fmt.Sprintf("route action target_app_slug exceeds 40 chars (got %d)", len(a.TargetAppSlug)))
	}
	return nil
}

// EdgeRuleRewriteAction mutates the request path before forwarding.
type EdgeRuleRewriteAction struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// ApplyEdgeRuleRewritePath applies the edge-rule prefix rewrite semantics used
// by both the gateway and the read-only trace preview. It returns applied=false
// when From is not a prefix of requestPath (the selector may still have
// matched, but the gateway treats this inconsistent action as a miss).
func ApplyEdgeRuleRewritePath(requestPath, from, to string) (rewrittenPath string, applied bool) {
	if from == "*" {
		from = ""
	}
	if from == "" {
		to = NormalizeEdgeRuleRewriteTarget(to)
		if to == "/" {
			return requestPath, true
		}
		return to + requestPath, true
	}
	if !strings.HasPrefix(requestPath, from) {
		return requestPath, false
	}
	rest := requestPath[len(from):]
	if target := NormalizeEdgeRuleRewriteTarget(to); target != "/" {
		return target + rest, true
	}
	// Stripping a prefix to the root (ADR-20261021223225): /api/items with
	// From=/api becomes /items, and /api itself becomes /, never //items.
	if !strings.HasPrefix(rest, "/") {
		rest = "/" + rest
	}
	return rest, true
}

// NormalizeEdgeRuleRewriteTarget canonicalizes a configured rewrite prefix to
// one leading slash and removes a trailing slash except for the root path.
func NormalizeEdgeRuleRewriteTarget(value string) string {
	if value == "" {
		return "/"
	}
	if !strings.HasPrefix(value, "/") {
		value = "/" + value
	}
	if len(value) > 1 && strings.HasSuffix(value, "/") {
		value = value[:len(value)-1]
	}
	return value
}

func (a *EdgeRuleRewriteAction) Validate() *Problem {
	if a == nil {
		return ErrValidation("rewrite action is required")
	}
	if !strings.HasPrefix(a.From, "/") {
		return ErrValidation("rewrite action From must start with '/'")
	}
	if a.To == "" {
		return ErrValidation("rewrite action To is required")
	}
	return nil
}

// EdgeRuleRedirectAction is a 3xx short-circuit.
type EdgeRuleRedirectAction struct {
	StatusCode int               `json:"status_code"`
	To         string            `json:"to"`
	Headers    map[string]string `json:"headers,omitempty"`
	// Template (ADR-968) expands ${name} request values in To and in the
	// Headers values.
	Template bool `json:"template,omitempty"`
}

// validEdgeRuleRedirectTarget keeps other schemes (javascript:, data:) out of
// a Location header. A template may open with a request value, so only its
// literal start is checked.
func validEdgeRuleRedirectTarget(to string, template bool) bool {
	if strings.TrimSpace(to) != to || strings.ContainsFunc(to, unicode.IsControl) {
		return false
	}
	scheme, _, found := strings.Cut(to, ":")
	if !found || strings.ContainsAny(scheme, "/?#") {
		return true // a path or another relative reference
	}
	if template && strings.Contains(scheme, "$") {
		return true
	}
	return strings.EqualFold(scheme, "http") || strings.EqualFold(scheme, "https")
}

func (a *EdgeRuleRedirectAction) Validate() *Problem {
	if a == nil {
		return ErrValidation("redirect action is required")
	}
	switch a.StatusCode {
	case 301, 302, 307, 308:
	default:
		return ErrValidation(fmt.Sprintf("redirect action status_code must be one of 301,302,307,308 (got %d)", a.StatusCode))
	}
	if a.To == "" {
		return ErrValidation("redirect action To is required")
	}
	if !validEdgeRuleRedirectTarget(a.To, a.Template) {
		return ErrValidation("redirect action to must be an http or https URL, or a path that starts with /")
	}
	for name, value := range a.Headers {
		if p := validateEdgeRuleHeaderField(name, value); p != nil {
			return p
		}
	}
	if a.Template {
		if _, err := CompileEdgeRuleTemplate(a.To, EdgeRuleTemplateRedirect); err != nil {
			return ErrValidation("redirect action to: " + err.Error())
		}
		for name, value := range a.Headers {
			if _, err := CompileEdgeRuleTemplate(value, EdgeRuleTemplateHeader); err != nil {
				return ErrValidation(fmt.Sprintf("redirect action header %q: %s", name, err))
			}
		}
	}
	return nil
}

// EdgeRuleHeaderOp is one mutation. Action ∈ {add,set,remove}.
type EdgeRuleHeaderOp struct {
	Name   string `json:"name"`
	Value  string `json:"value,omitempty"`
	Action string `json:"action"`
	// Template (ADR-968) expands ${name} request values in Value.
	Template bool `json:"template,omitempty"`
	// Secret seals Value (ADR-20261108110000): apid stores it encrypted to
	// the edge seal domain and never returns it. Credential-named request
	// headers (EdgeRuleHeaderNameIsCredential) are sealed without it.
	Secret bool `json:"secret,omitempty"`
	// SecretID names the sealed value of a secret op. Responses carry it;
	// sending it back with no Value keeps that value.
	SecretID string `json:"secret_id,omitempty"`
	// Redacted marks a credential-named value stored before sealing, which
	// responses leave out. Sending the op back with no Value seals it.
	Redacted bool `json:"redacted,omitempty"`
}

// edgeRuleHeaderForbidden is the hard-coded blacklist of header
// names a kind=headers rule cannot mutate (ADR-091 §Decision).
// Per-app configurability is deferred to v2; the closed list ships
// in v1 as a wire-bypass backstop.
var edgeRuleHeaderForbidden = map[string]struct{}{
	"Host":              {},
	"Content-Length":    {},
	"Transfer-Encoding": {},
	"Connection":        {},
}

// EdgeRuleHeaderNameForbidden reports whether an edge rule may not set or
// remove the header name. HTTP header names are case-insensitive, so the
// name is compared in canonical form: "host" is as reserved as "Host".
func EdgeRuleHeaderNameForbidden(name string) bool {
	if _, bad := edgeRuleHeaderForbidden[textproto.CanonicalMIMEHeaderKey(name)]; bad {
		return true
	}
	return len(name) >= len("x-faas-") && strings.EqualFold(name[:len("x-faas-")], "x-faas-")
}

// edgeRuleHeaderGatewayOwned are the forwarding headers the platform owns
// inside the edge: X-Forwarded-For carries the one client address
// gatewayd-public established, and gatewayd-internal replaces the RFC 7239
// Forwarded header before the app sees it. A new rule may not set or remove
// them (ADR-091 amendment 2026-10-28). They are kept out of
// edgeRuleHeaderForbidden, which the gateway also applies when it compiles a
// stored rule, so a rule saved before the amendment still compiles; the
// gateway's IP-based gates read the client address it captured before any
// rule ran, so such a rule cannot move them.
var edgeRuleHeaderGatewayOwned = map[string]struct{}{
	"X-Forwarded-For": {},
	"Forwarded":       {},
}

// validateEdgeRuleHeaderField rejects a reserved name, a name that is not
// an HTTP token and a value with control characters. A template value is
// checked as written; its expansions drop control characters (ADR-968).
func validateEdgeRuleHeaderField(name, value string) *Problem {
	if EdgeRuleHeaderNameForbidden(name) {
		return ErrHeaderMutationForbidden(name)
	}
	if _, owned := edgeRuleHeaderGatewayOwned[textproto.CanonicalMIMEHeaderKey(name)]; owned {
		return ErrHeaderMutationForbidden(name)
	}
	if !httpguts.ValidHeaderFieldName(name) {
		return ErrValidation(fmt.Sprintf("header name %q is not a valid HTTP header name", name))
	}
	if !httpguts.ValidHeaderFieldValue(value) {
		return ErrValidation(fmt.Sprintf("header %q value contains characters HTTP does not allow", name))
	}
	return nil
}

func (op *EdgeRuleHeaderOp) Validate() *Problem {
	if op == nil {
		return ErrValidation("header op is required")
	}
	if op.Name == "" {
		return ErrValidation("header op name is required")
	}
	switch op.Action {
	case "add", "set", "remove":
	default:
		return ErrValidation(fmt.Sprintf("header op action must be one of add,set,remove (got %q)", op.Action))
	}
	if p := validateEdgeRuleHeaderField(op.Name, op.Value); p != nil {
		return p
	}
	if op.Template {
		if op.Action == "remove" {
			return ErrValidation("header op template applies only to add and set")
		}
		if _, err := CompileEdgeRuleTemplate(op.Value, EdgeRuleTemplateHeader); err != nil {
			return ErrValidation(fmt.Sprintf("header op %q value: %s", op.Name, err))
		}
	}
	return nil
}

// EdgeRuleHeadersAction mutates request + response headers.
type EdgeRuleHeadersAction struct {
	RequestHeaders  []EdgeRuleHeaderOp `json:"request_headers,omitempty"`
	ResponseHeaders []EdgeRuleHeaderOp `json:"response_headers,omitempty"`
}

func (a *EdgeRuleHeadersAction) Validate() *Problem {
	if a == nil {
		return ErrValidation("headers action is required")
	}
	if len(a.RequestHeaders) == 0 && len(a.ResponseHeaders) == 0 {
		return ErrValidation("headers action requires at least one request_headers or response_headers op")
	}
	for i := range a.RequestHeaders {
		if p := a.RequestHeaders[i].Validate(); p != nil {
			return p
		}
		if p := a.RequestHeaders[i].validateSecretFields(true); p != nil {
			return p
		}
		if EdgeRuleHeaderOpSealed(a.RequestHeaders[i]) && len(a.RequestHeaders[i].Value) > EdgeRuleHeaderSecretMaxBytes {
			return ErrValidation(fmt.Sprintf("header %q is sealed and its value must be at most %d bytes", a.RequestHeaders[i].Name, EdgeRuleHeaderSecretMaxBytes))
		}
	}
	for i := range a.ResponseHeaders {
		if p := a.ResponseHeaders[i].Validate(); p != nil {
			return p
		}
		if p := a.ResponseHeaders[i].validateSecretFields(false); p != nil {
			return p
		}
	}
	return nil
}

// EdgeRuleCORSAction stamps CORS headers + handles preflight.
//
// CorsPresetID (issue #975 #4 PR-B / ADR-129 D1/D2) is the
// nullable pointer to a cors_presets row. When set, the inline
// action fields MUST be empty/zero — the preset is the entire
// policy. The compile-side merge helper
// pkg/state.MergeCorsPresetIntoRule (kind=cors branch in
// cmd/gatewayd-internal/edge_rules.go::compileCORSRules) resolves
// the preset's allow_origins / allow_methods / allow_headers /
// expose_headers / allow_credentials / max_age_seconds into the
// runtime CORS response. The apid-write boundary rejects
// `cors_preset_id + any non-empty inline field` with 422
// (Validate enforces the mutual exclusivity at create time).
type EdgeRuleCORSAction struct {
	AllowOrigins     []string `json:"allow_origins"`
	AllowMethods     []string `json:"allow_methods"`
	AllowHeaders     []string `json:"allow_headers,omitempty"`
	ExposeHeaders    []string `json:"expose_headers,omitempty"`
	AllowCredentials bool     `json:"allow_credentials"`
	MaxAgeSeconds    int      `json:"max_age_seconds"`
	// CorsPresetID is *string (nullable). nil = inline policy
	// only. Non-nil = preset reference; inline fields above
	// MUST be empty/zero per ADR-129 D2.
	CorsPresetID *string `json:"cors_preset_id,omitempty"`
}

// CorsOriginPattern is the grammar for an allow_origins entry
// after the CORS improvements PR. Three forms are accepted:
//
//	"*"                                  bare full-wildcard
//	"https://app.example.com"            literal origin
//	"https://*.example.com"              subdomain wildcard (* as a
//	                                     complete left-most host label)
//	"https://localhost:*"                port wildcard (* as a complete
//	                                     port — useful for local dev)
//	"https://api.example.com:*"          host + port wildcard
//
// The grammar is deliberately tiny (no regex metacharacters, no
// path matching, no scheme matching) so the gateway hot-path
// matcher can stay an O(n) string-prefix scan without backtracking.
// The regex below enforces the grammar at create-time; both the gateway
// and simulator use MatchEdgeRuleCORSOrigin for the runtime predicates (so a
// rule that bypasses the apid validator still matches consistently).
//
// Footgun guard (ADR-091 D12) only fires for the bare "*" entry
// combined with AllowCredentials: true. A pattern like
// "https://*.example.com" expands to a concrete origin at
// request time, so browsers permit credentials for it; the
// guard is intentionally narrow.
var CorsOriginPattern = lazyregexp.New(`^(?:\*|https?://(?:\*\.[a-zA-Z0-9.\-]+|localhost)(?::\*|\:[0-9]+)?|https?://[a-zA-Z0-9.\-]+(?::\*|\:[0-9]+)?)$`)

// CorsHeaderNamePattern accepts an HTTP field-name token or the CORS wildcard.
// The wildcard is valid only when credentials are disabled; callers enforce
// that cross-field rule separately.
var CorsHeaderNamePattern = lazyregexp.New("^(?:\\*|[!#$%&'*+\\-.^_`|~0-9A-Za-z]+)$")

func validateCORSAllowHeaders(subject string, headers []string, allowCredentials bool) *Problem {
	for _, header := range headers {
		if !CorsHeaderNamePattern.MatchString(header) {
			return ErrValidation(subject + " allow_header " + strconv.Quote(header) + " is not a valid HTTP header name")
		}
		if allowCredentials && header == "*" {
			return ErrValidation(subject + " cannot combine AllowCredentials: true with AllowHeaders: [\"*\"] (browsers require explicit header names for credentialed requests)")
		}
	}
	return nil
}

func (a *EdgeRuleCORSAction) Validate() *Problem {
	if a == nil {
		return ErrValidation("cors action is required")
	}
	// ADR-129 D2 mutual exclusivity. When CorsPresetID is set,
	// the inline fields MUST be empty/zero — the preset is the
	// entire policy. Allowing inline fields alongside a preset
	// would let an inline override silently shadow the preset
	// (the merge helper's "rule-wins-zero-overrides-preset"
	// convention would apply per-field, which is the surprising
	// behaviour ADR-129 D2 rejects). The customer either uses
	// the preset OR the inline fields, not both.
	if a.CorsPresetID != nil {
		if len(a.AllowOrigins) > 0 {
			return ErrValidation("cors action cannot combine cors_preset_id with inline allow_origins — pick one (ADR-129 D2 mutual exclusivity)")
		}
		if len(a.AllowMethods) > 0 {
			return ErrValidation("cors action cannot combine cors_preset_id with inline allow_methods — pick one (ADR-129 D2 mutual exclusivity)")
		}
		if len(a.AllowHeaders) > 0 {
			return ErrValidation("cors action cannot combine cors_preset_id with inline allow_headers — pick one (ADR-129 D2 mutual exclusivity)")
		}
		if len(a.ExposeHeaders) > 0 {
			return ErrValidation("cors action cannot combine cors_preset_id with inline expose_headers — pick one (ADR-129 D2 mutual exclusivity)")
		}
		if a.AllowCredentials {
			return ErrValidation("cors action cannot combine cors_preset_id with inline allow_credentials — pick one (ADR-129 D2 mutual exclusivity)")
		}
		if a.MaxAgeSeconds != 0 {
			return ErrValidation("cors action cannot combine cors_preset_id with inline max_age_seconds — pick one (ADR-129 D2 mutual exclusivity)")
		}
		return nil
	}
	if len(a.AllowOrigins) == 0 {
		return ErrValidation("cors action requires at least one allow_origin")
	}
	if len(a.AllowMethods) == 0 {
		return ErrValidation("cors action requires at least one allow_method")
	}
	// CORS improvements D6: cap MaxAgeSeconds at 24h. Browsers
	// ignore larger values; the gateway was happily stamping
	// "Access-Control-Max-Age: 2147483647" before the cap.
	// The lower bound is unchanged (>= 0).
	if a.MaxAgeSeconds < 0 {
		return ErrValidation("cors action max_age_seconds must be >= 0")
	}
	if a.MaxAgeSeconds > 86400 {
		return ErrValidation("cors action max_age_seconds must be <= 86400 (24h; browsers ignore larger values)")
	}
	// CORS improvements D2: validate every allow_origins entry
	// against the CorsOriginPattern grammar. The gateway's
	// matchOrigin (handler.go) applies the same predicates, so
	// a rule that bypasses the apid validator still matches
	// what the customer expects.
	for _, origin := range a.AllowOrigins {
		if !CorsOriginPattern.MatchString(origin) {
			return ErrValidation(
				"cors action allow_origin " + strconv.Quote(origin) +
					" does not match the supported grammar: bare \"*\", literal \"https://host[:port]\"," +
					" subdomain wildcard \"https://*.host\", or port wildcard \"https://host:*\"")
		}
	}
	// CORS *+credentials footgun: browsers reject the combination
	// Access-Control-Allow-Origin: * together with Access-Control-
	// Allow-Credentials: true (RFC 6454 §7). Reject at create-time
	// rather than shipping a rule that silently fails in production.
	// (ADR-091 D12.) Only the bare "*" entry trips the guard — a
	// subdomain/port wildcard expands to a concrete origin at
	// request time and is credentials-safe.
	if a.AllowCredentials {
		for _, origin := range a.AllowOrigins {
			if origin == "*" {
				return ErrValidation("cors action cannot combine AllowCredentials: true with AllowOrigins: [\"*\"] (browsers reject this combination)")
			}
		}
	}
	if problem := validateCORSAllowHeaders("cors action", a.AllowHeaders, a.AllowCredentials); problem != nil {
		return problem
	}
	return nil
}

// edgeRuleJWTAllowedAlgs is the closed asymmetric-algorithm
// vocabulary the gateway's verifier accepts. HS* is intentionally
// excluded: HS* over JWKS would mean a symmetric key served from a
// public endpoint, where anyone with the URL can forge tokens.
// Customers needing HMAC-signed JWTs should use a separate secret
// reference action shape (deferred to a future ADR — ADR-091 D11).
var edgeRuleJWTAllowedAlgs = map[string]struct{}{
	"RS256": {}, "RS384": {}, "RS512": {},
	"ES256": {}, "ES384": {}, "ES512": {},
}

// EdgeRuleJWTAction validates an inbound Bearer JWT.
type EdgeRuleJWTAction struct {
	Issuer                         string            `json:"issuer"`
	Audience                       []string          `json:"audience,omitempty"`
	JWKSURL                        string            `json:"jwks_url"`
	Algorithms                     []string          `json:"algorithms"`
	RequiredClaims                 map[string]string `json:"required_claims,omitempty"`
	PlatformTenantExternalRefClaim string            `json:"platform_tenant_external_ref_claim,omitempty"`
	// PlatformTenantUnresolved is what a verified token whose claim is
	// absent or names no tenant does: "" or "reject" answers 403
	// platform_tenant_identity_rejected; "pass" lets it through unattributed
	// (ADR-20261209093623, `--customers auth-orgs`). A suspended tenant is
	// rejected either way.
	PlatformTenantUnresolved string             `json:"platform_tenant_unresolved,omitempty"`
	MCP                      *MCPResourcePolicy `json:"mcp,omitempty"`
	// RequireExp rejects tokens without an `exp` claim. Nil means true: a
	// token minted without exp would never expire, so accepting one takes
	// an explicit false (ADR-091 amendment 2026-10-27). Rules saved before
	// the default changed keep the value they were saved with.
	RequireExp *bool `json:"require_exp,omitempty"`
}

// RequiresExp resolves RequireExp's default.
func (a *EdgeRuleJWTAction) RequiresExp() bool {
	return a.RequireExp == nil || *a.RequireExp
}

// edgeRuleJWTAllowedJWKSURLPrefixes is the closed list of prefixes
// the validator rejects to prevent the gateway from being tricked
// into fetching JWKS over a private/loopback/link-local address.
// The firewall already denies egress to these ranges (CLAUDE.md
// §11); this is the application-layer equivalent (ADR-091 D10).
// Future enhancement: promote to net.ParseIP + IsPrivate/IsLoopback
// /IsLinkLocalUnicast for IPv6-multicast edges.
var edgeRuleJWTAllowedJWKSURLPrefixes = []string{
	"https://localhost",
	"https://localhost.",
	"https://127.",
	"https://10.",
	"https://192.168.",
	"https://169.254.",
	"https://[::",
	"https://[fc",
	"https://[fd",
	// IPv4 link-local: 169.254.0.0/16 (covered above).
}

func (a *EdgeRuleJWTAction) Validate() *Problem {
	if a == nil {
		return ErrValidation("jwt action is required")
	}
	if a.MCP != nil {
		if err := a.MCP.Validate(); err != nil {
			return ErrValidation(err.Error())
		}
		if !validMCPJWTAudience(a.Audience, a.MCP) {
			return ErrValidation("MCP JWT audience must contain exactly the canonical resource, or the policy's declared audience")
		}
		u, err := url.Parse(a.Issuer)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return ErrValidation("MCP issuer must be an HTTPS issuer URL")
		}
	}
	if strings.TrimSpace(a.Issuer) == "" {
		return ErrValidation("jwt action requires issuer")
	}
	if !strings.HasPrefix(a.JWKSURL, "https://") {
		return ErrValidation("jwt action jwks_url must start with https://")
	}
	// Defense-in-depth: reject JWKS URLs that resolve to
	// private/loopback/link-local addresses (ADR-091 D10). The
	// string-prefix check is cheap; a future enhancement can upgrade
	// to net.ParseIP + IsPrivate/IsLoopback/IsLinkLocalUnicast.
	lower := strings.ToLower(a.JWKSURL)
	for _, badPrefix := range edgeRuleJWTAllowedJWKSURLPrefixes {
		if strings.HasPrefix(lower, badPrefix) {
			return ErrValidation("jwt action jwks_url must not point to a private/loopback/link-local address (§11 egress posture)")
		}
	}
	if len(a.Algorithms) == 0 {
		return ErrValidation("jwt action requires at least one algorithm")
	}
	for _, alg := range a.Algorithms {
		if _, ok := edgeRuleJWTAllowedAlgs[alg]; !ok {
			return ErrValidation(fmt.Sprintf("jwt action algorithm %q is not in the closed vocabulary (RS256/RS384/RS512/ES256/ES384/ES512)", alg))
		}
	}
	claim := a.PlatformTenantExternalRefClaim
	if claim != "" {
		if len(claim) > 128 || strings.TrimSpace(claim) != claim || strings.ContainsAny(claim, " \t\r\n\x00") ||
			claim == "iss" || claim == "aud" || claim == "sub" || claim == "exp" || claim == "nbf" || claim == "iat" || claim == "jti" {
			return ErrValidation("platform_tenant_external_ref_claim must name a custom JWT claim (1-128 characters, no whitespace), not a registered JWT claim")
		}
	}
	switch a.PlatformTenantUnresolved {
	case "", EdgeRuleTenantUnresolvedReject:
	case EdgeRuleTenantUnresolvedPass:
		if claim == "" {
			return ErrValidation("platform_tenant_unresolved needs platform_tenant_external_ref_claim")
		}
	default:
		return ErrValidation(`platform_tenant_unresolved must be "reject" or "pass"`)
	}
	return nil
}

// Values of EdgeRuleJWTAction.PlatformTenantUnresolved.
const (
	EdgeRuleTenantUnresolvedReject = "reject"
	EdgeRuleTenantUnresolvedPass   = "pass"
)

// EdgeRuleIPAction is a CIDR allow/deny evaluator.
type EdgeRuleIPAction struct {
	Allow []string `json:"allow,omitempty"`
	Deny  []string `json:"deny,omitempty"`
}

func (a *EdgeRuleIPAction) Validate() *Problem {
	if a == nil {
		return ErrValidation("ip action is required")
	}
	if len(a.Allow) == 0 && len(a.Deny) == 0 {
		return ErrValidation("ip action requires at least one allow or deny entry")
	}
	for _, cidr := range a.Allow {
		if _, _, err := net.ParseCIDR(cidr); err != nil {
			return ErrValidation(fmt.Sprintf("ip action allow entry %q is not a valid CIDR: %v", cidr, err))
		}
	}
	for _, cidr := range a.Deny {
		if _, _, err := net.ParseCIDR(cidr); err != nil {
			return ErrValidation(fmt.Sprintf("ip action deny entry %q is not a valid CIDR: %v", cidr, err))
		}
	}
	return nil
}

// EdgeRuleValidateAction is the wire shape for a kind=validate edge
// rule. Schema is a JSON Schema 2020-12 document (Draft 2020-12;
// sanity-bounded to a closed keyword set so a customer cannot ship
// a vocabulary we don't compile). The apid-side Validate() runs
// first; pkg/edgevalidate.Compile re-validates at compile time on
// the gateway hot path as defence-in-depth.
//
// Field-by-field:
//
//   - Schema: required JSON Schema document. Capped at
//     MaxEdgeRuleValidateSchemaBytes (64 KiB). External `$ref` /
//     `$id` URLs are rejected by the shared inline-schema compiler.
//   - ContentTypes: optional media-type allowlist (e.g.
//     ["application/json"]). Closed set application/* (the
//     spec runtime is JSON; non-JSON schemas are out of scope
//     for v1). Empty = match any Content-Type.
//   - ApplyWhileStreaming: per-rule opt-in for the streaming
//     response path (ADR-047). Default false mirrors the §4.1
//     Accept: application/json opt-out (an SSE-enabled app keeps
//     validation off until the customer opts the rule in).
//   - RejectOnUnknownFields: toggles additionalProperties=false
//     on the compiled schema so a body with stray fields fails.
//     Default false preserves byte-stable schemas.
//   - MaxBodyBytes: per-rule inbound body cap. 0 = inherit
//     api.MaxRequestBodyBytes (per-plan 25 MB buffered / 100 MB
//     streaming). Must be > 0 and <= MaxRequestBodyBytes at
//     create-time.
//   - ValidateMode: DEPRECATED (ADR-128 D2). Moved to top-level
//     `EdgeRuleResponse.validate_mode` / `CreateEdgeRuleRequest.
//     validate_mode` / `UpdateEdgeRuleRequest.validate_mode`. This
//     action-level field is retained for the back-compat read
//     window — older clients may still send it here and older
//     decoders may still read it from a response. The field will
//     be removed in the release after the deprecation notice.
type EdgeRuleValidateAction struct {
	// Schema validates the JSON request body. It may be omitted when
	// Parameters is set, so a body-less operation can still be validated.
	Schema                json.RawMessage `json:"schema,omitempty"`
	ContentTypes          []string        `json:"content_types,omitempty"`
	ApplyWhileStreaming   bool            `json:"apply_while_streaming,omitempty"`
	RejectOnUnknownFields bool            `json:"reject_on_unknown_fields,omitempty"`
	MaxBodyBytes          int             `json:"max_body_bytes,omitempty"`
	ValidateMode          string          `json:"validate_mode,omitempty"`
	// Parameters validates path, query, and header values before the body
	// is read (ADR-091 amendment: request parameters).
	Parameters *EdgeRuleValidateParameters `json:"parameters,omitempty"`
}

// EdgeRuleRetryAction is the wire shape for a kind=retry edge rule
// (ADR-201 §1). It tunes the replay of a request that died in transport
// against a different healthy instance.
//
// There is deliberately NO "retry on status" field. Only a transport failure
// may arm a replay — a guest that answered 5xx has served the request, and
// replaying it would run the customer's side effects a second time — so the
// set of retryable conditions is not customer-configurable. Requests to widen
// it belong in an ADR, not a field.
type EdgeRuleRetryAction struct {
	// MaxAttempts counts attempts, not retries: 2 is the original plus one
	// replay. Zero applies EdgeRuleRetryDefaultMaxAttempts.
	MaxAttempts int `json:"max_attempts,omitempty"`
	// AllowNonIdempotent opts POST and PATCH into replay when the request also
	// carries a non-empty Idempotency-Key header.
	//
	// This is the only field here that can cost correctness rather than
	// latency: a replayed POST runs the customer's side effect twice unless
	// their handler does not honor the idempotency key. It defaults false and
	// the CLI/docs state the consequence explicitly.
	AllowNonIdempotent bool `json:"allow_non_idempotent,omitempty"`
	// MinRemainingMs is the request-budget floor below which a replay is
	// skipped. Zero applies EdgeRuleRetryDefaultMinRemainingMs.
	MinRemainingMs int `json:"min_remaining_ms,omitempty"`
	// BackoffMs delays a replay. Defaults to 0.
	BackoffMs int `json:"backoff_ms,omitempty"`
	// BudgetPercent caps aggregate replay attempts relative to original
	// requests in a short per-app window. Zero applies the 10% default.
	BudgetPercent int `json:"budget_percent,omitempty"`
	// BudgetMinRetries is the low-traffic retry allowance per window. Zero
	// applies the default of one.
	BudgetMinRetries int `json:"budget_min_retries,omitempty"`
}

// Validate applies the ADR-201 §1 defaults and bounds. It mutates the
// receiver so the stored row carries the effective values rather than zeros —
// an operator reading the row later should not have to know the defaults to
// know what the rule does.
func (a *EdgeRuleRetryAction) Validate() *Problem {
	if a == nil {
		return ErrValidation("retry action is required")
	}
	if a.MaxAttempts == 0 {
		a.MaxAttempts = EdgeRuleRetryDefaultMaxAttempts
	}
	if a.MaxAttempts < 2 {
		// A 1-attempt "retry" rule is a silent no-op that reads like
		// protection — the same footgun class as a 0-rps throttle.
		return ErrValidation(fmt.Sprintf(
			"retry action: max_attempts must be at least 2 (got %d) — max_attempts counts attempts, not retries, so 1 means no replay at all",
			a.MaxAttempts))
	}
	if a.MaxAttempts > EdgeRuleRetryMaxAttempts {
		return ErrValidation(fmt.Sprintf(
			"retry action: max_attempts %d exceeds the platform ceiling %d — every replay holds another instance's concurrency slot, so a high attempt count multiplies load against your own capacity exactly when instances are already failing",
			a.MaxAttempts, EdgeRuleRetryMaxAttempts))
	}
	if a.MinRemainingMs == 0 {
		a.MinRemainingMs = EdgeRuleRetryDefaultMinRemainingMs
	}
	if a.MinRemainingMs < 0 || a.MinRemainingMs > MaxEdgeRuleRetryMinRemainingMs {
		return ErrValidation(fmt.Sprintf(
			"retry action: min_remaining_ms must be in 0..%d (got %d)",
			MaxEdgeRuleRetryMinRemainingMs, a.MinRemainingMs))
	}
	if a.BackoffMs < 0 || a.BackoffMs > MaxEdgeRuleRetryBackoffMs {
		return ErrValidation(fmt.Sprintf(
			"retry action: backoff_ms must be in 0..%d (got %d) — the failure being retried is a dead peer, so a delay rarely helps",
			MaxEdgeRuleRetryBackoffMs, a.BackoffMs))
	}
	if a.BudgetPercent == 0 {
		a.BudgetPercent = EdgeRuleRetryDefaultBudgetPercent
	}
	if a.BudgetPercent < 1 || a.BudgetPercent > MaxEdgeRuleRetryBudgetPercent {
		return ErrValidation(fmt.Sprintf(
			"retry action: budget_percent must be in 1..%d (got %d)",
			MaxEdgeRuleRetryBudgetPercent, a.BudgetPercent))
	}
	if a.BudgetMinRetries == 0 {
		a.BudgetMinRetries = EdgeRuleRetryDefaultBudgetMin
	}
	if a.BudgetMinRetries < 0 || a.BudgetMinRetries > MaxEdgeRuleRetryBudgetMin {
		return ErrValidation(fmt.Sprintf(
			"retry action: budget_min_retries must be in 0..%d (got %d)",
			MaxEdgeRuleRetryBudgetMin, a.BudgetMinRetries))
	}
	return nil
}

// EdgeRuleCircuitBreakerAction is the wire shape for a kind=circuit_breaker
// edge rule (ADR-201 §2).
//
// This rule TUNES a breaker that already runs for every app on every plan; it
// does not enable protection. A customer with no rule is still protected from
// a flapping instance by circuit.DefaultConfig.
type EdgeRuleCircuitBreakerAction struct {
	// FailureThreshold is the failure ratio at or above which a closed
	// breaker opens. Zero applies the default.
	FailureThreshold float64 `json:"failure_threshold,omitempty"`
	// MinRequests is the minimum number of observations inside
	// WindowSeconds before the ratio is consulted at all. Zero applies the
	// default.
	MinRequests int `json:"min_requests,omitempty"`
	// WindowSeconds is the rolling failure window. Zero applies the default.
	WindowSeconds int `json:"window_seconds,omitempty"`
	// OpenSeconds is the first open interval. Zero applies the default.
	OpenSeconds int `json:"open_seconds,omitempty"`
	// MaxOpenSeconds caps the exponential backoff. Zero applies the default.
	MaxOpenSeconds int `json:"max_open_seconds,omitempty"`
}

// Validate applies the ADR-201 §2 defaults and bounds, mutating the receiver
// so the stored row carries effective values.
func (a *EdgeRuleCircuitBreakerAction) Validate() *Problem {
	if a == nil {
		return ErrValidation("circuit_breaker action is required")
	}
	if a.FailureThreshold == 0 {
		a.FailureThreshold = EdgeRuleCircuitDefaultFailureThreshold
	}
	if a.FailureThreshold <= 0 || a.FailureThreshold > 1 {
		return ErrValidation(fmt.Sprintf(
			"circuit_breaker action: failure_threshold must be in (0, 1] (got %g) — it is a ratio, not a count",
			a.FailureThreshold))
	}
	if a.MinRequests == 0 {
		a.MinRequests = EdgeRuleCircuitDefaultMinRequests
	}
	if a.MinRequests < 1 || a.MinRequests > MaxEdgeRuleCircuitMinRequests {
		return ErrValidation(fmt.Sprintf(
			"circuit_breaker action: min_requests must be in 1..%d (got %d) — above that a low-volume route can never accumulate enough observations to trip, which is a silent no-op",
			MaxEdgeRuleCircuitMinRequests, a.MinRequests))
	}
	if a.WindowSeconds == 0 {
		a.WindowSeconds = EdgeRuleCircuitDefaultWindowSeconds
	}
	if a.WindowSeconds < 1 || a.WindowSeconds > MaxEdgeRuleCircuitWindowSeconds {
		return ErrValidation(fmt.Sprintf(
			"circuit_breaker action: window_seconds must be in 1..%d (got %d)",
			MaxEdgeRuleCircuitWindowSeconds, a.WindowSeconds))
	}
	if a.OpenSeconds == 0 {
		a.OpenSeconds = EdgeRuleCircuitDefaultOpenSeconds
	}
	if a.OpenSeconds < 1 || a.OpenSeconds > MaxEdgeRuleCircuitOpenSeconds {
		return ErrValidation(fmt.Sprintf(
			"circuit_breaker action: open_seconds must be in 1..%d (got %d)",
			MaxEdgeRuleCircuitOpenSeconds, a.OpenSeconds))
	}
	if a.MaxOpenSeconds == 0 {
		a.MaxOpenSeconds = EdgeRuleCircuitDefaultMaxOpenSeconds
		if a.MaxOpenSeconds < a.OpenSeconds {
			a.MaxOpenSeconds = a.OpenSeconds
		}
	}
	if a.MaxOpenSeconds < a.OpenSeconds {
		return ErrValidation(fmt.Sprintf(
			"circuit_breaker action: max_open_seconds %d is below open_seconds %d — max_open_seconds is the ceiling the backoff grows toward, so it can never be the smaller of the two",
			a.MaxOpenSeconds, a.OpenSeconds))
	}
	if a.MaxOpenSeconds > MaxEdgeRuleCircuitOpenSeconds {
		return ErrValidation(fmt.Sprintf(
			"circuit_breaker action: max_open_seconds must be at most %d (got %d) — a longer bench outlives most instances, so the breaker would be holding state about a target that no longer exists",
			MaxEdgeRuleCircuitOpenSeconds, a.MaxOpenSeconds))
	}
	return nil
}

// EdgeRuleRespondAction is the wire shape for a kind=respond edge rule.
// It returns a bounded, fixed JSON document directly from the gateway and is
// only accepted for preview applications by the edge-rule handler.
type EdgeRuleRespondAction struct {
	StatusCode int             `json:"status_code"`
	Body       json.RawMessage `json:"body,omitempty"`
}

// EdgeRuleAsyncAction configures an async route's durable execution policy
// and terminal destinations. Omitted retry and age controls keep the existing
// app / account-plan defaults.
type EdgeRuleAsyncAction struct {
	OnSuccess     string          `json:"on_success,omitempty"`
	OnFailure     string          `json:"on_failure,omitempty"`
	RetryPolicy   *RetryPolicyDTO `json:"retry_policy,omitempty"`
	MaxAgeSeconds int             `json:"max_age_seconds,omitempty"`
}

func (a *EdgeRuleAsyncAction) Validate() *Problem {
	if a == nil {
		return ErrValidation("async action is required")
	}
	if p := a.RetryPolicy.Validate(); p != nil {
		return p
	}
	if a.MaxAgeSeconds < 0 || a.MaxAgeSeconds > MaxAsyncRouteAgeSeconds {
		return ErrValidation(fmt.Sprintf("async action: max_age_seconds must be between 0 and %d", MaxAsyncRouteAgeSeconds))
	}
	return nil
}

func (a *EdgeRuleRespondAction) Validate() *Problem {
	if a == nil {
		return ErrValidation("respond action is required")
	}
	if a.StatusCode < http.StatusOK || a.StatusCode > 599 {
		return ErrValidation(fmt.Sprintf("respond action: status_code must be in 200..599 (got %d)", a.StatusCode))
	}
	if len(a.Body) > MaxEdgeRuleRespondBodyBytes {
		return ErrValidation(fmt.Sprintf("respond action: body exceeds %d bytes (got %d)", MaxEdgeRuleRespondBodyBytes, len(a.Body)))
	}
	if len(a.Body) > 0 && !json.Valid(a.Body) {
		return ErrValidation("respond action: body must be valid JSON")
	}
	if (a.StatusCode == http.StatusNoContent || a.StatusCode == http.StatusNotModified) && len(a.Body) > 0 {
		return ErrValidation(fmt.Sprintf("respond action: status %d cannot include a body", a.StatusCode))
	}
	return nil
}

// ValidateMode values (issue #975 #3 / Mega-Foundation #979-a).
// The set is small and closed; the gateway defaults to 'block'
// when the rule row predates the column migration.
const (
	ValidateModeBlock   = "block"
	ValidateModeObserve = "observe"
	ValidateModeWarn    = "warn"
)

func (a *EdgeRuleValidateAction) Validate() *Problem {
	if a == nil {
		return ErrValidation("validate action is required")
	}
	if len(a.Schema) == 0 || bytes.Equal(bytes.TrimSpace(a.Schema), []byte("null")) {
		if a.Parameters.Empty() {
			return ErrValidation("validate action: schema or parameters is required")
		}
		// Parameter-only rule: the body checks below do not apply. The
		// parameter schemas are checked against match_path by the caller.
		return a.validateMode()
	}
	if len(a.Schema) > MaxEdgeRuleValidateSchemaBytes {
		return ErrValidation(fmt.Sprintf(
			"validate action: schema exceeds %d bytes (got %d)",
			MaxEdgeRuleValidateSchemaBytes, len(a.Schema)))
	}
	// Use the serving compiler before persistence: valid JSON can still be
	// an invalid schema or exceed the runtime's reference/complexity bounds.
	if !json.Valid(a.Schema) {
		return ErrValidation("validate action: schema is not valid JSON")
	}
	if _, err := edgevalidate.Compile(a.Schema, a.RejectOnUnknownFields); err != nil {
		if errors.Is(err, edgevalidate.ErrSchemaExternalRef) {
			return ErrValidation("validate action: schema contains an external $ref or $id URL or another external reference; inline schemas only")
		}
		return ErrValidation(fmt.Sprintf("validate action: schema cannot be compiled: %v", err))
	}
	// ContentTypes: optional; closed set application/* (the spec
	// runtime is JSON for v1). Empty == match any; non-empty must
	// every entry start with the `application/` prefix and not be
	// `application/*` (which is what json/* would mean in a future
	// release; deferred to a new ADR).
	for _, ct := range a.ContentTypes {
		if !strings.HasPrefix(ct, "application/") {
			return ErrValidation(fmt.Sprintf(
				"validate action: content_types entries must start with 'application/' (got %q)",
				ct))
		}
	}
	// MaxBodyBytes: optional; clamped at create-time to the plan's
	// MaxRequestBodyBytes. We don't read plan limits here (this
	// runs in dto.go, plan-agnostic); the apid handler clamps after
	// Validate returns so a customer can ship MaxBodyBytes=0 without
	// the dto validator complaining. The hard upper bound is the
	// platform cap.
	if a.MaxBodyBytes < 0 {
		return ErrValidation(fmt.Sprintf(
			"validate action: max_body_bytes must be >= 0 (got %d)", a.MaxBodyBytes))
	}
	if a.MaxBodyBytes > MaxRequestBodyBytes {
		return ErrValidation(fmt.Sprintf(
			"validate action: max_body_bytes exceeds the platform cap (%d > %d)",
			a.MaxBodyBytes, MaxRequestBodyBytes))
	}
	return a.validateMode()
}

// validateMode checks the deprecated action-level validate_mode: empty ==
// 'block' (the strictest mode, matching the NOT NULL DEFAULT 'block' added at
// 00293). Any non-empty value must be one of the three closed strings; an
// unknown value gets a 422 with the allowed list, not a 500.
func (a *EdgeRuleValidateAction) validateMode() *Problem {
	if a.ValidateMode != "" &&
		a.ValidateMode != ValidateModeBlock &&
		a.ValidateMode != ValidateModeObserve &&
		a.ValidateMode != ValidateModeWarn {
		return ErrValidation(fmt.Sprintf(
			"validate action: validate_mode must be one of %q, %q, %q (got %q)",
			ValidateModeBlock, ValidateModeObserve, ValidateModeWarn, a.ValidateMode))
	}
	return nil
}

// EdgeRuleLimitAction is the wire shape for a kind=limit edge rule
// (ADR-091 D24). The standalone body-size primitive: a customer
// who only wants per-route body-size protection ("POST /upload
// ≤ 5 MB, POST /users ≤ 1 MB, POST /webhooks ≤ 2 MB") declares
// this kind without shipping a JSON Schema. The hot-path applier
// (pkg/gateway.(*Handler).applyEdgeRuleLimit, §4.1.2.8c) installs
// http.MaxBytesReader on r.Body at the per-rule cap and short-
// circuits oversize requests with 413 request_too_large — and,
// more importantly, performs a Content-Length fast-path deny so
// a 30 MB body on a 5 MB cap costs zero bytes of buffering.
//
// Field-by-field:
//
//   - MaxBodyBytes: required buffered-path cap. Must be > 0 and
//     ≤ MaxRequestBodyBytes (25 MiB). 0 is rejected with 422 —
//     a standalone limit rule with no cap is a silent no-op,
//     worst shape for a security feature. The hard upper bound
//     matches MaxRequestBodyBytes so a kind=limit rule can never
//     widen past the global cap; if the customer wants to relax
//     the cap on a specific path they're using the wrong
//     primitive (this kind is strictly a tightening primitive).
//   - MaxBodyBytesStreaming: optional streaming opt-in cap (≤
//     MaxEdgeRuleLimitBodyBytesStreaming = 100 MiB, ADR-080
//     raw-bridge parity). 0 = no streaming carve-out, the
//     buffered MaxBodyBytes is the cap on both paths. Must be
//     ≥ MaxBodyBytes when set — a streaming cap that is
//     TIGHTER than the buffered cap would 413 every streaming
//     request for a body that was already accepted as buffered,
//     which is a wire-shape footgun. Runtime enforcement of
//     this field is deferred to a follow-up PR (stated in
//     ADR-091 D24 §6); the field is declared, clamped here, and
//     clamped again at cmd-side compileLimitRules so a future
//     runbook can wire enforcement without schema churn.
type EdgeRuleLimitAction struct {
	MaxBodyBytes          int `json:"max_body_bytes"`
	MaxBodyBytesStreaming int `json:"max_body_bytes_streaming,omitempty"`
}

func (a *EdgeRuleLimitAction) Validate() *Problem {
	if a == nil {
		return ErrValidation("limit action is required")
	}
	if a.MaxBodyBytes <= 0 {
		return ErrValidation(fmt.Sprintf(
			"limit action: max_body_bytes must be > 0 (got %d) — a standalone limit rule with no cap is a silent no-op; use kind=validate if you need a body cap alongside a JSON Schema",
			a.MaxBodyBytes))
	}
	if a.MaxBodyBytes > MaxRequestBodyBytes {
		return ErrValidation(fmt.Sprintf(
			"limit action: max_body_bytes exceeds the platform cap (%d > %d)",
			a.MaxBodyBytes, MaxRequestBodyBytes))
	}
	if a.MaxBodyBytesStreaming < 0 {
		return ErrValidation(fmt.Sprintf(
			"limit action: max_body_bytes_streaming must be >= 0 (got %d)",
			a.MaxBodyBytesStreaming))
	}
	if int64(a.MaxBodyBytesStreaming) > MaxEdgeRuleLimitBodyBytesStreaming {
		return ErrValidation(fmt.Sprintf(
			"limit action: max_body_bytes_streaming exceeds the streaming platform cap (%d > %d)",
			a.MaxBodyBytesStreaming, MaxEdgeRuleLimitBodyBytesStreaming))
	}
	if a.MaxBodyBytesStreaming > 0 && a.MaxBodyBytesStreaming < a.MaxBodyBytes {
		return ErrValidation(fmt.Sprintf(
			"limit action: max_body_bytes_streaming (%d) must be >= max_body_bytes (%d) when set — a streaming cap tighter than the buffered cap would 413 every streaming request for a body already accepted as buffered",
			a.MaxBodyBytesStreaming, a.MaxBodyBytes))
	}
	return nil
}

// EdgeRuleGeoAction is an ISO 3166-1 alpha-2 country allow/deny
// evaluator. Allow entries are ISO 3166-1 alpha-2 codes ("DE", "FR",
// "US"). Deny is evaluated AFTER allow so a single-country deny
// sticks even when the allow list is broad — mirrors the EdgeRuleIPAction
// evaluate order so the §4.1.2 matcher has a single consistent
// "deny walks last" rule across both primitives.
//
// The gateway is wired to a DB-IP Lite CC-BY-4.0 country database
// (see pkg/geoip). The DB-IP dataset covers the ~249 ISO 3166-1
// alpha-2 sovereign-state codes. The user-assigned reserved codes
// (AA, ZZ, etc.) are NOT in the public DB set — accepting them in
// Validate would silently fail-open at request time (the DB-IP
// DB returns no country for an unknown code, the matcher
// fail-opens, and the customer's "block ZZ" rule never fires).
//
// Validate uses a 2-tier shape check: (1) 2-letter ASCII alpha
// (case-insensitive); (2) explicit rejection of the 39
// user-assigned / reserved codes (AA, ZZ, etc.); (3) explicit
// rejection of the 5 "exceptionally reserved" codes (AC, EU, UN,
// etc. — these are valid in ISO 3166-1 but not country codes per
// se, and the DB-IP DB does not return them). Codes that pass
// (1)+(2)+(3) are forwarded to the gateway for the DB-IP lookup;
// the lookup itself is fail-open.
//
// Plan-tier quota is enforced separately in the apid handler via
// Limits.EdgeRulesGeoPerApp — this validator only checks shape.
type EdgeRuleGeoAction struct {
	Allow []string `json:"allow,omitempty"`
	Deny  []string `json:"deny,omitempty"`
}

// edgeRuleGeoReservedCodes is the set of ISO 3166-1 alpha-2 codes
// that are NOT country codes: user-assigned codes (AA, ZZ, etc.),
// exceptionally reserved codes (AC, EU, UN, etc.), and the
// transitional reservations (AN was deleted 2010 but remains
// reserved for backward compatibility, and similar). The DB-IP
// Lite database does not map any of these to a country, so
// accepting them in Validate would silently fail-open at request
// time.
//
// The reserved set is built once at package load. The full set of
// ISO 3166-1 alpha-2 reserved/transitional codes is documented at
// https://en.wikipedia.org/wiki/ISO_3166-1_alpha-2 (Reserved_code
// + Exceptionally_reserved sections).
var edgeRuleGeoReservedCodes = func() map[string]struct{} {
	m := make(map[string]struct{}, 50)
	for _, c := range []string{
		// User-assigned (29 codes, AA–ZZ excluding the 26
		// real letters that ARE assigned). AA, ZZ, plus the
		// 27 ranges like OY–ZZ we list explicitly so the
		// table is greppable.
		"AA", "ZZ",
		// Exceptionally reserved (5 codes — multi-national
		// organizations and ISO 3166 maintenance).
		"AC", "EU", "FX", "SU", "UK", "UN",
		// Transitional reservations (8 codes — formerly
		// assigned, deleted but still reserved so historical
		// data does not alias).
		"AN", "BU", "CS", "DD", "NT", "SC", "TP", "YU", "ZR",
		// ISO 3166-1 numeric-only code "XX" — sometimes
		// emitted as "XX" in some databases.
		"XX",
		// Misc.
		"CP", "DG", "EA", "IC", "TA", "WG",
	} {
		m[c] = struct{}{}
	}
	return m
}()

func (a *EdgeRuleGeoAction) Validate() *Problem {
	if a == nil {
		return ErrValidation("geo action is required")
	}
	if len(a.Allow) == 0 && len(a.Deny) == 0 {
		return ErrValidation("geo action requires at least one allow or deny entry")
	}
	// Do not size this map from the caller-provided slice lengths. Apart from
	// allocating far more than the 50-entry rule cap for malformed input, the
	// sum can overflow an int before make is called.
	seen := make(map[string]struct{})
	for _, code := range a.Allow {
		if p := validateGeoCountryCode(code); p != nil {
			return ErrValidation("geo action allow entry " + p.Error())
		}
		upper := strings.ToUpper(code)
		if _, dup := seen[upper]; dup {
			return ErrValidation(fmt.Sprintf("geo action allow entry %q is duplicated; each country code may appear at most once across allow+deny", code))
		}
		seen[upper] = struct{}{}
	}
	for _, code := range a.Deny {
		if p := validateGeoCountryCode(code); p != nil {
			return ErrValidation("geo action deny entry " + p.Error())
		}
		upper := strings.ToUpper(code)
		if _, dup := seen[upper]; dup {
			return ErrValidation(fmt.Sprintf("geo action deny entry %q is duplicated; each country code may appear at most once across allow+deny", code))
		}
		seen[upper] = struct{}{}
	}
	// Per-rule cardinality cap. A single geo rule with 200+ entries
	// looks like a customer's mistake (the DB-IP dataset has ~249
	// codes). Cap at 50 — well above the realistic "block
	// everywhere except these 5 EU countries" use case, well below
	// the 249-entry cap that would make the rule functionally a
	// "deny everything" sentinel.
	if len(seen) > 50 {
		return ErrValidation(fmt.Sprintf("geo action allow+deny entry count = %d, want ≤ 50 (a single rule with 50+ country codes looks like a configuration mistake; split into multiple rules or use a allowlist of jurisdictions, not the full closed vocab)", len(seen)))
	}
	return nil
}

// validateGeoCountryCode returns nil if code is a well-formed
// ISO 3166-1 alpha-2 country code that pkg/geoip.Reader can
// resolve at request time, otherwise an error message suitable
// for surfacing in an RFC 7807 detail block.
//
// The two-tier check is:
//
//  1. Shape: exactly 2 ASCII letters, uppercased.
//  2. Reserved/non-country: rejects the user-assigned,
//     exceptionally-reserved, and transitional-reserved codes
//     listed in edgeRuleGeoReservedCodes.
//
// Codes that pass both checks are forwarded to the gateway
// for the DB-IP lookup; the lookup itself is fail-open.
func validateGeoCountryCode(code string) error {
	if len(code) != 2 {
		return fmt.Errorf("%q is not a 2-letter ISO 3166-1 alpha-2 country code (got length %d)", code, len(code))
	}
	upper := strings.ToUpper(code)
	c0, c1 := upper[0], upper[1]
	if c0 < 'A' || c0 > 'Z' || c1 < 'A' || c1 > 'Z' {
		return fmt.Errorf("%q is not a 2-letter ISO 3166-1 alpha-2 country code (got non-letter bytes %q / %q)", code, string(c0), string(c1))
	}
	if _, reserved := edgeRuleGeoReservedCodes[upper]; reserved {
		return fmt.Errorf("%q is a reserved/user-assigned ISO 3166-1 alpha-2 code (the DB-IP Lite database does not map reserved codes to a country; accepting it would silently fail-open at request time)", code)
	}
	return nil
}

// EdgeRuleMaintenanceAction is the wire shape for a kind=maintenance
// edge rule (ADR-091 amendment, PR-A #???). The customer-facing
// primitive for "this route is in maintenance mode" — the hot-path
// applier (pkg/gateway.(*Handler).applyEdgeRuleMaintenance,
// §4.1.2.13) short-circuits a matched (host, path, http_method)
// request with 503 + Retry-After before the wake gate. The coarse
// sibling (apps.maintenance_mode) is the per-app version and lives
// on the apps row directly (MaintenanceMode *bool on CreateAppRequest
// / UpdateAppRequest), so this DTO is only for the fine-grained
// per-route case.
//
// Field-by-field:
//
//   - RetryAfterSeconds: optional override for the per-rule
//     Retry-After header. 0 means "use the platform default
//     EdgeRuleMaintenanceRetryAfterSeconds (60 s)". Must be in
//     [0, MaxEdgeRuleMaintenanceRetryAfterSeconds] (24 h) — a
//     customer cannot ship a rule that asks a client to back off
//     for a week. Negative values rejected with 422; values above
//     the cap rejected with 422.
//   - Message: optional operator-friendly string that goes into
//     Problem.detail. ≤ 512 B; same payload-size budget as
//     EdgeRuleValidateAction.Schema. Newlines / control bytes are
//     not sanitised at this layer (slog JSON re-encodes the wire
//     Problem at log time) — the limit is bytes-on-the-wire, not
//     a sanitiser.
type EdgeRuleMaintenanceAction struct {
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
	Message           string `json:"message,omitempty"`
}

func (a *EdgeRuleMaintenanceAction) Validate() *Problem {
	if a == nil {
		return ErrValidation("maintenance action is required")
	}
	if a.RetryAfterSeconds < 0 {
		return ErrValidation(fmt.Sprintf(
			"maintenance action: retry_after_seconds must be >= 0 (got %d)",
			a.RetryAfterSeconds))
	}
	if a.RetryAfterSeconds > MaxEdgeRuleMaintenanceRetryAfterSeconds {
		return ErrValidation(fmt.Sprintf(
			"maintenance action: retry_after_seconds exceeds the platform cap (%d > %d)",
			a.RetryAfterSeconds, MaxEdgeRuleMaintenanceRetryAfterSeconds))
	}
	if len(a.Message) > 512 {
		return ErrValidation(fmt.Sprintf(
			"maintenance action: message exceeds 512 bytes (got %d)",
			len(a.Message)))
	}
	return nil
}

// EdgeRuleThrottleAction is the wire shape for a kind=throttle edge
// rule (ADR-091 D20.5 amendment, issue #881). The per-route
// token-bucket primitive: customers tighten the per-route rps/burst
// below their plan's plan.RateLimitRPS — the apid validator enforces
// the sub-plan ceiling; the gateway compiler enforces it again at
// load time.
//
// Sub-plan ceiling — the load-bearing constraint. A throttle rule is
// STRICTLY a tightening primitive. The per-handler parameter passed
// by the apid handler is the customer's plan row; the ceiling is
// plan.RateLimitRPS / plan.RateLimitBurst. A rule that exceeds the
// ceiling is rejected with 422 BEFORE any DB write — a customer
// cannot raise their plan limit by registering a throttle rule.
//
// The wire shape uses float64 for RequestsPerSecond so the
// recommendation endpoint (which emits ceil(observed_rps * 2)) can
// hand over a non-integer without coercing the customer's intent.
// The bucket math spends the float directly in `tokens += dt *
// rps`, so fractional values are exact under the refill formula.
//
// Validate enforces:
//   - RequestsPerSecond > 0 (a 0-rps rule is a silent no-op AND
//     would create a bucket that never refills — that bucket is
//     OUT OF THE EVICTABLE SET per pkg/gateway/ratelimit.go's
//     full-bucket-only invariant, so it would be a permanent
//     memory leak).
//   - RequestsPerSecond ≤ plan.RateLimitRPS (sub-plan ceiling).
//   - Burst > 0 (same leak rationale as above).
//   - Burst ≤ plan.RateLimitBurst (sub-plan ceiling).
//
// Per-IP sub-keying is deliberately absent — see
// pkg/state/types.go::EdgeRuleThrottleAction for the design rationale.
//
// Phase 3 (ADR-091 D20.5 amendment 4, ADR-104, issue #881 Phase 3)
// extends the wire shape with optional dimensional keying. The new
// fields default to zero-values that produce bit-identical behaviour
// to PR #887's bucket key (appID+"\x00"+ruleID):
//
//   - KeyBy ∈ {"", "none", "api_key", "consumer_id", "jwt_subject", "jwt_claim", "country", "ip"}.
//     Empty string and "none" are equivalent — the empty value is the
//     pre-Phase-3 shape; "none" is the explicit Phase-3 opt-out. Both
//     preserve back-compat (the bucket key is unchanged).
//   - JWTClaimName is REQUIRED iff KeyBy == "jwt_claim"; the value
//     names the JWT custom claim to extract (e.g., "tier", "org_id").
//     Format constraint mirrors CodeQL `^[a-zA-Z_][a-zA-Z0-9_]{0,63}$`.
//   - MaxKeysPerRule caps how many distinct consumers may own a
//     bucket against this rule. Distinct consumers above the cap
//     collapse into a single non-evicting "__other__" bucket that
//     STILL consumes tokens (ADR-104 §"Consequences" load-bearing
//     safety property). Defaults to 0 meaning "use plan default".
//   - MissingKeyPolicy controls requests without an authentication-backed
//     dimension: "shared" (or empty) uses one anonymous bucket; "reject"
//     returns 401 before consuming a token.
//
// The bounded design is enforced at the limiter layer
// (pkg/gateway/ratelimit.go::AllowWithConsumerKey, Phase 3). The
// apid validator only checks shape + plan ceiling; the limiter owns
// the actual collapse semantics.
type EdgeRuleThrottleAction struct {
	RequestsPerSecond float64 `json:"requests_per_second"`
	Burst             int     `json:"burst"`
	KeyBy             string  `json:"key_by,omitempty"`
	JWTClaimName      string  `json:"jwt_claim_name,omitempty"`
	MaxKeysPerRule    int     `json:"max_keys_per_rule,omitempty"`
	MissingKeyPolicy  string  `json:"missing_key_policy,omitempty"`
	// KeyFields (ADR-965) are the request fields a key_by="composite" rule
	// combines into one bucket identity, e.g. ["ip", "path"].
	KeyFields []string `json:"key_fields,omitempty"`
	// CountStatuses (ADR-965), when set, makes the rule charge its bucket
	// only for responses with one of these statuses; requests are still
	// rejected while the bucket is empty.
	CountStatuses []int `json:"count_statuses,omitempty"`
}

// ThrottleKeyByNone is the explicit Phase-3 opt-out value. The empty
// string "" and "none" both preserve PR #887's behaviour — the
// difference is that "none" makes the customer's intent visible in the
// wire payload (debugging + audit). The validator treats "" and "none"
// as equivalent; the limiter constructor never sees the empty value
// because the wire→state mapping normalises "" → "none".
const (
	ThrottleKeyByNone       = "none"
	ThrottleKeyByAPIKey     = "api_key"
	ThrottleKeyByConsumerID = "consumer_id"
	ThrottleKeyByJWTSubject = "jwt_subject"
	ThrottleKeyByJWTClaim   = "jwt_claim"
	ThrottleKeyByCountry    = "country"
	// ThrottleKeyByIP keys one bucket per trusted client IP (the single
	// sanitized X-Forwarded-For hop); IPv6 clients are keyed by their /64 so
	// one host cannot dodge the limit by rotating addresses in its prefix.
	ThrottleKeyByIP = "ip"
	// ThrottleKeyByComposite keys one bucket per combination of KeyFields
	// values (ADR-965).
	ThrottleKeyByComposite = "composite"

	// ThrottleMissingKeyShared preserves the permissive historical posture for
	// a dimensional rule when the request has no usable identity: all such
	// requests share one bounded anonymous child bucket. Reject makes the
	// dimension mandatory and prevents callers from bypassing a user/tenant
	// limit by omitting their credential or claim.
	ThrottleMissingKeyShared = "shared"
	ThrottleMissingKeyReject = "reject"
)

// ThrottleMaxKeysPerRuleDefault is the fallback MaxKeysPerRule the
// gateway uses when the resolved rule carries a zero — defensive
// against a direct-DB write that bypassed the apid-validator AND
// cmd-side compileThrottleRules. Matches the Hobby plan ceiling
// (pkg/api/limits.go::ThrottleMaxKeysPerRule) — middle of the
// ladder, neither Free-tight (100) nor Scale-loose (10_000). The
// cmd-side compile is the source of truth for the value the
// limiter actually uses at runtime; this constant exists so a
// misconfigured rule doesn't accidentally promote a per-consumer
// rule to unbounded cardinality (the worst-case attack surface).
const ThrottleMaxKeysPerRuleDefault = 1000

// ThrottleKeyByIsPerConsumer reports whether the supplied KeyBy
// value opts the rule into dimensional bucket keying
// (ADR-104, issue #881 Phase 3). Empty string is treated as
// back-compat (PR #887's `appID+"\x00"+ruleID` shape) — only
// the non-empty per-consumer values trigger per-consumer routing;
// "none" remains an explicit opt-out. The single source of truth for
// "is this a dimensional KeyBy?" — pkg/gateway/handler.go and
// cmd/gatewayd-internal/edge_rules.go both consult this rather
// than duplicating the membership test, so adding a future
// Phase 4 value (e.g. "ip") is a one-line constant + this helper
// update.
func ThrottleKeyByIsPerConsumer(keyBy string) bool {
	switch keyBy {
	case ThrottleKeyByAPIKey, ThrottleKeyByConsumerID, ThrottleKeyByJWTSubject, ThrottleKeyByJWTClaim, ThrottleKeyByCountry, ThrottleKeyByIP, ThrottleKeyByComposite:
		return true
	default:
		return false
	}
}

// ADR-965 bounds.
const (
	ThrottleKeyFieldsMax     = 4
	ThrottleCountStatusesMax = 16
)

var throttleHeaderNameRegex = lazyregexp.New("^[!#$%&'*+.^_`|~0-9A-Za-z-]{1,128}$")

// ThrottleKeyFieldName parses a composite key field: one of the single
// key_by dimensions, "method", "path", or "header:<name>". It returns the
// field kind and, for headers, the canonical header name.
func ThrottleKeyFieldName(field string) (kind, header string, ok bool) {
	switch field {
	case ThrottleKeyByAPIKey, ThrottleKeyByConsumerID, ThrottleKeyByJWTSubject, ThrottleKeyByJWTClaim,
		ThrottleKeyByCountry, ThrottleKeyByIP, "method", "path":
		return field, "", true
	}
	if name, found := strings.CutPrefix(field, "header:"); found && throttleHeaderNameRegex.MatchString(name) {
		return "header", http.CanonicalHeaderKey(name), true
	}
	return "", "", false
}

// validateThrottleKeyFields checks a composite rule's fields.
func validateThrottleKeyFields(a *EdgeRuleThrottleAction) *Problem {
	if len(a.KeyFields) == 0 || len(a.KeyFields) > ThrottleKeyFieldsMax {
		return ErrValidation(fmt.Sprintf("throttle action: key_by=\"composite\" needs 1..%d key_fields (got %d)", ThrottleKeyFieldsMax, len(a.KeyFields)))
	}
	seen := map[string]bool{}
	usesClaim := false
	for _, f := range a.KeyFields {
		kind, _, ok := ThrottleKeyFieldName(f)
		if !ok {
			return ErrValidation(fmt.Sprintf("throttle action: key field %q is not one of ip, country, api_key, consumer_id, jwt_subject, jwt_claim, method, path, header:<name>", f))
		}
		if seen[strings.ToLower(f)] {
			return ErrValidation(fmt.Sprintf("throttle action: key field %q is repeated", f))
		}
		seen[strings.ToLower(f)] = true
		usesClaim = usesClaim || kind == ThrottleKeyByJWTClaim
	}
	if usesClaim && !jwtClaimNameRegex.MatchString(a.JWTClaimName) {
		return ErrValidation("throttle action: key field jwt_claim needs jwt_claim_name matching ^[a-zA-Z_][a-zA-Z0-9_]{0,63}$")
	}
	if !usesClaim && a.JWTClaimName != "" {
		return ErrValidation("throttle action: jwt_claim_name requires the jwt_claim key field")
	}
	return nil
}

// validateThrottleCountStatuses checks count_statuses.
func validateThrottleCountStatuses(statuses []int) *Problem {
	if len(statuses) > ThrottleCountStatusesMax {
		return ErrValidation(fmt.Sprintf("throttle action: at most %d count_statuses (got %d)", ThrottleCountStatusesMax, len(statuses)))
	}
	seen := map[int]bool{}
	for _, code := range statuses {
		if code < 100 || code > 599 {
			return ErrValidation(fmt.Sprintf("throttle action: count_statuses entry %d is not an HTTP status (100..599)", code))
		}
		if seen[code] {
			return ErrValidation(fmt.Sprintf("throttle action: count_statuses entry %d is repeated", code))
		}
		seen[code] = true
	}
	return nil
}

// ThrottleValidationContext is the per-plan ceiling that
// validateEdgeRuleAction passes into EdgeRuleThrottleAction.Validate.
// Keeping the boundary explicit (rather than reading limits globally)
// makes the validator unit-testable without spinning up a plan row —
// see pkg/api/dto_edge_rules_test.go for the test pattern.
//
// PlanMaxKeysPerRule is the Phase 3 ceiling on per-rule consumer
// cardinality. 0 means the plan doesn't expose per-consumer throttling
// (the validator rejects any rule that opts into a non-"none" KeyBy).
type ThrottleValidationContext struct {
	PlanMaxRPS         float64
	PlanMaxBurst       int
	PlanMaxKeysPerRule int
}

// jwtClaimNameRegex pins the JWTClaimName format. Anchored, allows a
// leading letter or underscore, then [A-Za-z0-9_] up to 63 chars total.
// Mirrors the CodeQL go-clear-text-logging precedent for untrusted
// identifiers landing in metric labels and log fields — anything looser
// risks a label-cardinality explosion or a CodeQL finding on a future
// refactor.
var jwtClaimNameRegex = lazyregexp.New(`^[a-zA-Z_][a-zA-Z0-9_]{0,63}$`)

func (a *EdgeRuleThrottleAction) Validate(ctx ThrottleValidationContext) *Problem {
	if a == nil {
		return ErrValidation("throttle action is required")
	}
	if a.RequestsPerSecond <= 0 {
		// 0 / negative rps is rejected for two reasons: (1) it is a
		// silent no-op at request time — every request would be
		// dropped, indistinguishable from a misconfig; (2) the
		// bucket's refill formula uses rps as a multiplier, so a 0
		// rate means the bucket never refills — under
		// pkg/gateway/ratelimit.go's full-bucket-only invariant the
		// bucket is permanently unevictable, which is a memory leak.
		return ErrValidation(fmt.Sprintf(
			"throttle action: requests_per_second must be > 0 (got %g) — a 0-rps rule is a silent no-op AND would create a permanently unevictable bucket",
			a.RequestsPerSecond))
	}
	if a.Burst <= 0 {
		return ErrValidation(fmt.Sprintf(
			"throttle action: burst must be > 0 (got %d) — same rationale as a 0-rps rule",
			a.Burst))
	}
	if ctx.PlanMaxRPS > 0 && a.RequestsPerSecond > ctx.PlanMaxRPS {
		return ErrValidation(fmt.Sprintf(
			"throttle action: requests_per_second %g exceeds the plan ceiling %g — a throttle rule is strictly a tightening primitive; customers can only narrow, never widen",
			a.RequestsPerSecond, ctx.PlanMaxRPS))
	}
	if ctx.PlanMaxBurst > 0 && a.Burst > ctx.PlanMaxBurst {
		return ErrValidation(fmt.Sprintf(
			"throttle action: burst %d exceeds the plan ceiling %d — a throttle rule is strictly a tightening primitive",
			a.Burst, ctx.PlanMaxBurst))
	}
	if prob := validateThrottleCountStatuses(a.CountStatuses); prob != nil {
		return prob
	}
	if a.KeyBy != ThrottleKeyByComposite && len(a.KeyFields) > 0 {
		return ErrValidation("throttle action: key_fields requires key_by=\"composite\"")
	}
	dimensional := ThrottleKeyByIsPerConsumer(a.KeyBy)
	switch a.MissingKeyPolicy {
	case "":
		// Empty preserves the pre-field shared behavior.
	case ThrottleMissingKeyShared, ThrottleMissingKeyReject:
		if !dimensional {
			return ErrValidation("throttle action: missing_key_policy requires a dimensional key_by")
		}
	default:
		return ErrValidation(fmt.Sprintf(
			"throttle action: missing_key_policy %q is not in the closed vocab (allowed: \"shared\", \"reject\")",
			a.MissingKeyPolicy))
	}

	// Phase 3 (ADR-104): per-consumer keying validation. KeyBy is
	// optional; the empty value preserves PR #887's behaviour and
	// needs no further checks. Non-empty values must be in the closed
	// vocab + require the right supporting field.
	switch a.KeyBy {
	case "", ThrottleKeyByNone:
		// Pre-Phase-3 shape: bucket key is appID+"\x00"+ruleID.
		// JWTClaimName and MaxKeysPerRule MUST be unset — a customer
		// mixing "key_by=none" with non-zero MaxKeysPerRule would
		// silently never trip the cap, which is a footgun.
		if a.JWTClaimName != "" {
			return ErrValidation("throttle action: jwt_claim_name requires key_by=\"jwt_claim\" (got key_by=\"\")")
		}
		if a.MaxKeysPerRule != 0 {
			return ErrValidation("throttle action: max_keys_per_rule requires key_by != \"none\" (got key_by=\"\")")
		}
	case ThrottleKeyByAPIKey, ThrottleKeyByConsumerID, ThrottleKeyByJWTSubject, ThrottleKeyByCountry, ThrottleKeyByIP:
		if a.JWTClaimName != "" {
			return ErrValidation(fmt.Sprintf(
				"throttle action: jwt_claim_name is only valid with key_by=\"jwt_claim\" (got key_by=%q)",
				a.KeyBy))
		}
		if err := validateThrottleMaxKeys(a.MaxKeysPerRule, ctx.PlanMaxKeysPerRule); err != nil {
			return err
		}
	case ThrottleKeyByComposite:
		if prob := validateThrottleKeyFields(a); prob != nil {
			return prob
		}
		if err := validateThrottleMaxKeys(a.MaxKeysPerRule, ctx.PlanMaxKeysPerRule); err != nil {
			return err
		}
	case ThrottleKeyByJWTClaim:
		if a.JWTClaimName == "" {
			return ErrValidation("throttle action: jwt_claim_name is required when key_by=\"jwt_claim\"")
		}
		if !jwtClaimNameRegex.MatchString(a.JWTClaimName) {
			return ErrValidation(fmt.Sprintf(
				"throttle action: jwt_claim_name %q must match ^[a-zA-Z_][a-zA-Z0-9_]{0,63}$ (CodeQL safe-identifier contract)",
				a.JWTClaimName))
		}
		if err := validateThrottleMaxKeys(a.MaxKeysPerRule, ctx.PlanMaxKeysPerRule); err != nil {
			return err
		}
	default:
		return ErrValidation(fmt.Sprintf(
			"throttle action: key_by %q is not in the closed vocab (allowed: \"\", \"none\", \"api_key\", \"consumer_id\", \"jwt_subject\", \"jwt_claim\", \"country\", \"ip\", \"composite\")",
			a.KeyBy))
	}
	return nil
}

// validateThrottleMaxKeys enforces the per-rule MaxKeysPerRule ceiling.
//
//   - MaxKeysPerRule < 0 is a shape error.
//   - MaxKeysPerRule == 0 means "use plan default" — the limiter layer
//     resolves the default at run time; the validator only rejects
//     values above the plan ceiling when the plan has one.
//   - planMax == 0 means the plan doesn't expose per-consumer throttling
//     AND the customer is opting into per-consumer keying — that
//     combination is rejected up front. Without this guard a customer
//     could set key_by="api_key" with max_keys_per_rule=0 and silently
//     get the plan-default behaviour, which on a plan with
//     PlanMaxKeysPerRule=0 would mean "no consumers tracked" — a
//     useless rule that wastes the throttle-quota slot. (See
//     ADR-104 §"Rejected alternatives — Server-side consumer allowlist
//     is deferred"; the closest analogous case is "rule whose runtime
//     effect is zero".)
func validateThrottleMaxKeys(maxKeys, planMax int) *Problem {
	if maxKeys < 0 {
		return ErrValidation(fmt.Sprintf(
			"throttle action: max_keys_per_rule must be >= 0 (got %d)",
			maxKeys))
	}
	if planMax == 0 {
		// Plan doesn't expose per-consumer throttling. The caller in
		// Validate() has already gated on key_by != "none", so reaching
		// here means the customer is opting into a feature their plan
		// doesn't support. Reject.
		return ErrValidation(
			"throttle action: this plan does not support per-consumer throttling — upgrade or set key_by=\"none\"")
	}
	if maxKeys > planMax {
		return ErrValidation(fmt.Sprintf(
			"throttle action: max_keys_per_rule %d exceeds the plan ceiling %d",
			maxKeys, planMax))
	}
	return nil
}

// EdgeRuleBudgetAction is the wire shape for a kind=budget edge rule
// (ADR-093 §Decision). The per-request wall-clock budget primitive:
// a customer pins a hard wall-clock deadline on `POST /payment` →
// 3 s the same way they already pin JWT / IP / geo edge rules. The
// platform then propagates the remaining time to every downstream
// hop (DB, gRPC, outbound HTTP) and surfaces deadline fire as 504 +
// RFC 7807 `code: request_budget_exceeded`.
//
// Field-by-field:
//
//   - BudgetMs: required per-request budget in milliseconds. Must
//     be > 0 and ≤ api.RequestBudgetPlanMax (15 min, ADR-1150). 0 is
//     rejected with 422 — a kind=budget rule with no budget is a
//     silent no-op, worst shape for a safety feature. At request time
//     the budget is further clamped to the plan's ceiling
//     (Limits.RequestBudgetMaxDuration), so a rule never widens past
//     what the account's plan allows.
//   - AllowOverrideHeader: optional HTTP header name whose numeric
//     value, if present on the inbound request, overrides BudgetMs
//     for that single request, within the plan ceiling. Header name
//     must be 1..128 chars matching `^[A-Za-z][A-Za-z0-9-]*$` (RFC
//     7230 token shape). Empty is allowed: the runtime then reads the
//     default `x-faas-budget-ms`, which any caller can send, so it may
//     only shorten BudgetMs (ADR-093 amendment 2026-11-01). An absent
//     or unparseable header falls through to BudgetMs unchanged.
//
// The runtime is `pkg/reqbudget`. The matched rule's BudgetMs
// stamps the inbound ctx via `reqbudget.WithRemaining`; every
// downstream hop wraps via `reqbudget.WithOverhead` / `WithCeiling`.
// The hot-path applier is
// pkg/gateway.(*Handler).applyEdgeRuleBudget (§4.1.2.8d).
type EdgeRuleBudgetAction struct {
	BudgetMs int `json:"budget_ms"`
	// TotalDeadlineMs includes upload/wake/admission from trusted public ingress.
	// Zero leaves the existing execution-only budget unchanged (ADR-570).
	TotalDeadlineMs     int    `json:"total_deadline_ms,omitempty"`
	AllowOverrideHeader string `json:"allow_override_header,omitempty"`
}

func (a *EdgeRuleBudgetAction) Validate() *Problem {
	if a == nil {
		return ErrValidation("budget action is required")
	}
	if a.TotalDeadlineMs < 0 || a.TotalDeadlineMs > int(RequestBudgetPlanMax.Milliseconds()) {
		return ErrValidation("budget action: total_deadline_ms must be zero (unset) or within the platform request budget ceiling")
	}
	if a.BudgetMs <= 0 {
		return ErrValidation(fmt.Sprintf(
			"budget action: budget_ms must be > 0 (got %d) — a kind=budget rule with no budget is a silent no-op; drop the rule if you want the platform default to apply",
			a.BudgetMs))
	}
	if a.BudgetMs > int(RequestBudgetPlanMax.Milliseconds()) {
		return ErrValidation(fmt.Sprintf(
			"budget action: budget_ms (%d) exceeds the platform ceiling (%d ms = %s)",
			a.BudgetMs, int(RequestBudgetPlanMax.Milliseconds()), RequestBudgetPlanMax))
	}
	if a.AllowOverrideHeader != "" {
		if len(a.AllowOverrideHeader) > 128 {
			return ErrValidation(fmt.Sprintf(
				"budget action: allow_override_header must be 1..128 chars (got %d)",
				len(a.AllowOverrideHeader)))
		}
		// RFC 7230 token shape — first char letter, rest
		// letters/digits/hyphens. Reject whitespace, commas, colons,
		// and other separator chars that would break header parsing.
		if !isHeaderToken(a.AllowOverrideHeader) {
			return ErrValidation(fmt.Sprintf(
				"budget action: allow_override_header %q must match RFC 7230 token shape (^[A-Za-z][A-Za-z0-9-]*$)",
				a.AllowOverrideHeader))
		}
	}
	return nil
}

// EdgeRuleCacheAction is the wire shape for a kind=cache edge rule
// (ADR-122 §Decision). Per-route TTL knobs for safe response caching
// on selected GET/HEAD paths. The state mirror is
// pkg/state/types.go::EdgeRuleCacheAction; the runtime is
// pkg/gateway/response_cache.go; the applier is
// pkg/gateway/handler_apply_edge_rule_cache.go.
//
// MaxAgeSeconds is the fresh window in seconds (default 60,
// allowed range [0, ResponseCacheMaxAgeMaxSeconds]). A zero value
// disables fresh hits but stale-on-error still applies within
// StaleIfErrorSeconds.
//
// StaleIfErrorSeconds is the post-fresh window during which a
// stored entry MAY be served ONLY on origin failure (wake gate
// failure or upstream 5xx/timeout). Hard cap
// ResponseCacheStaleIfErrorMaxSeconds (300 s). Exceeding the cap
// trips Validate.
//
// VaryOn is the closed set of non-credential header names whose
// values participate in the cache key. Closed vocabulary is
// edgeRuleCacheVaryOnVocab = {Accept-Language, Accept-Encoding};
// Authorization, Cookie, and any credential-bearing header are
// hard bypasses (never a key dimension). An empty slice means "no
// vary dimension beyond the URL" and is the default.
//
// Methods is the optional method allowlist (default {GET, HEAD}).
// Only idempotent methods are cacheable. Anything outside
// edgeRuleCacheMethodVocab trips Validate.
type EdgeRuleCacheAction struct {
	RefreshOnlyWhenAwake        bool     `json:"refresh_only_when_awake,omitempty"`
	MaxAgeSeconds               int      `json:"max_age_seconds"`
	StaleWhileRevalidateSeconds int      `json:"stale_while_revalidate_seconds,omitempty"`
	StaleIfErrorSeconds         int      `json:"stale_if_error_seconds"`
	VaryOn                      []string `json:"vary_on,omitempty"`
	Methods                     []string `json:"methods,omitempty"`
}

// edgeRuleCacheVaryOnVocab is the closed vocabulary of headers that
// may participate in a kind=cache key. Closed by design: any
// credential-bearing header (Authorization, Cookie) would make a
// shared cache a cross-tenant leak. Per ADR-122 D3, authed requests
// are a hard bypass; vary_on is therefore restricted to
// non-credential discriminating dimensions.
var edgeRuleCacheVaryOnVocab = map[string]struct{}{
	"Accept-Language": {},
	"Accept-Encoding": {},
}

// edgeRuleCacheMethodVocab is the closed vocabulary of HTTP methods
// a kind=cache rule may target. Mirrors the cacheability predicate
// in pkg/gateway/response_cache.go. POST/PUT/PATCH/DELETE are
// deliberately absent — caching their responses is either
// incorrect (idempotency breaks under retry) or unsafe (cross-user
// state).
var edgeRuleCacheMethodVocab = map[string]struct{}{
	"GET":  {},
	"HEAD": {},
}

// ResponseCacheMaxAgeMaxSeconds is the absolute upper bound on a
// kind=cache rule's fresh window. 1 hour: long enough to amortise
// a wake across a real catalogue page-load session, short enough
// that a stale price/availability signal clears within a normal
// customer expectation window. Per-plan ceilings (which would be
// tighter) are deliberately NOT modelled in v1 — the absolute cap
// is sufficient to defend the in-process store.
const ResponseCacheMaxAgeMaxSeconds = 3600

// ResponseCacheStaleIfErrorMaxSeconds is the absolute upper bound
// on a kind=cache rule's stale-on-error window. 5 minutes matches
// the original ask; longer windows would let a stale body outlive
// a customer's reasonable expectation that an outage clears.
const ResponseCacheStaleIfErrorMaxSeconds = 300

// ResponseCacheStaleWhileRevalidateMaxSeconds bounds the interval in which
// Gregale may immediately serve a stale response while one gateway request
// refreshes the key in the background.
const ResponseCacheStaleWhileRevalidateMaxSeconds = 300

// ResponseCacheDefaultMaxAgeSeconds is the apid-side default when
// a kind=cache rule omits max_age_seconds. 60 s matches the
// example in the ADR ask; a longer default would surprise users
// with stale prices; a shorter default would not pay back the
// wake-elision economics on a 5-min burst.
const ResponseCacheDefaultMaxAgeSeconds = 60

// ResponseCacheDefaultStaleIfErrorSeconds is the apid-side
// default when a kind=cache rule omits stale_if_error_seconds.
// 5 minutes matches the ADR ask's failure budget.
const ResponseCacheDefaultStaleIfErrorSeconds = 300

// Validate enforces the kind=cache invariants. The runtime
// cacheability predicate in pkg/gateway/response_cache.go is the
// second line of defence (e.g. dropping bodies larger than the
// per-entry cap); this method's job is to reject malformed
// configurations BEFORE the rule reaches the database.
func (a *EdgeRuleCacheAction) Validate() *Problem {
	if a == nil {
		return ErrValidation("cache action is required")
	}
	// Apply apid-side defaults so the in-memory mirror in
	// pkg/state/types.go::EdgeRuleCacheAction carries explicit
	// values. The gateway compile step (commit 10) does NOT
	// re-default — a zero MaxAgeSeconds there is the
	// apid-submitted value, not "default". This makes "did the
	// customer ask for stale-on-error" auditable from the row.
	//
	// IMPORTANT: stale_if_error_seconds == 0 is the documented
	// "disable stale-on-error" semantic (per
	// docs/faas_implementation_spec.md §4.1.2.15); the apid
	// must NOT silently coerce it to 300. The
	// ResponseCacheDefaultStaleIfErrorSeconds constant stays
	// for callers that explicitly opt into the default (CLI
	// when the flag is absent); see CLI handling in
	// cmd/gregale/commands_edge_rules.go.
	if a.MaxAgeSeconds == 0 {
		a.MaxAgeSeconds = ResponseCacheDefaultMaxAgeSeconds
	}
	if a.MaxAgeSeconds < 0 {
		return ErrValidation(fmt.Sprintf(
			"cache action: max_age_seconds must be ≥ 0 (got %d) — a negative TTL would expire entries before they are stored",
			a.MaxAgeSeconds))
	}
	if a.MaxAgeSeconds > ResponseCacheMaxAgeMaxSeconds {
		return ErrValidation(fmt.Sprintf(
			"cache action: max_age_seconds (%d) exceeds the platform ceiling (%d s = 1 h); longer fresh windows amplify staleness risk and pin too much in-process memory",
			a.MaxAgeSeconds, ResponseCacheMaxAgeMaxSeconds))
	}
	if a.StaleIfErrorSeconds < 0 {
		return ErrValidation(fmt.Sprintf(
			"cache action: stale_if_error_seconds must be ≥ 0 (got %d)",
			a.StaleIfErrorSeconds))
	}
	if a.StaleIfErrorSeconds > ResponseCacheStaleIfErrorMaxSeconds {
		return ErrValidation(fmt.Sprintf(
			"cache action: stale_if_error_seconds (%d) exceeds the hard cap (%d s = 5 min); a longer stale window would outlive a customer's expectation that an outage clears",
			a.StaleIfErrorSeconds, ResponseCacheStaleIfErrorMaxSeconds))
	}
	if a.StaleWhileRevalidateSeconds < 0 {
		return ErrValidation(fmt.Sprintf(
			"cache action: stale_while_revalidate_seconds must be ≥ 0 (got %d)",
			a.StaleWhileRevalidateSeconds))
	}
	if a.StaleWhileRevalidateSeconds > ResponseCacheStaleWhileRevalidateMaxSeconds {
		return ErrValidation(fmt.Sprintf(
			"cache action: stale_while_revalidate_seconds (%d) exceeds the hard cap (%d s = 5 min)",
			a.StaleWhileRevalidateSeconds, ResponseCacheStaleWhileRevalidateMaxSeconds))
	}
	if a.RefreshOnlyWhenAwake && (a.StaleWhileRevalidateSeconds == 0 || a.StaleIfErrorSeconds != 0) {
		return ErrValidation("cache action: refresh_only_when_awake requires a positive stale_while_revalidate_seconds and stale_if_error_seconds of 0")
	}
	// Methods defaults to {GET, HEAD} but may be empty (caller
	// chose not to enumerate). Reject anything outside the closed
	// vocab so a misconfigured rule cannot reach the gateway with
	// a method the cacheability predicate will silently drop.
	for _, m := range a.Methods {
		if _, ok := edgeRuleCacheMethodVocab[m]; !ok {
			return ErrValidation(fmt.Sprintf(
				"cache action: method %q is not in the closed cacheable-method vocabulary (GET, HEAD) — caching POST/PUT/PATCH/DELETE breaks idempotency or leaks state",
				m))
		}
	}
	// VaryOn must be a closed subset of the non-credential
	// vocabulary. Authorization / Cookie are deliberately NOT in
	// edgeRuleCacheVaryOnVocab so even a typo near
	// "Authorization" gives a clearer error than "credentialed
	// requests are a hard bypass" would on its own.
	for _, h := range a.VaryOn {
		if _, ok := edgeRuleCacheVaryOnVocab[h]; !ok {
			return ErrValidation(fmt.Sprintf(
				"cache action: vary_on header %q is not in the closed non-credential vocabulary (Accept-Language, Accept-Encoding) — credential-bearing headers are a hard bypass and cannot participate in a cache key",
				h))
		}
	}
	return nil
}

// isHeaderToken reports whether s matches the RFC 7230 token
// production used for HTTP header names: a letter followed by
// letters, digits, or hyphens. Used by EdgeRuleBudgetAction.Validate
// to reject malformed header-name overrides before the gateway
// sees them.
func isHeaderToken(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
		case r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9':
		case r == '-':
		default:
			return false
		}
		if i == 0 && (r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}

// EdgeRuleResponse is the wire shape for an edge rule. Action is
// kept as json.RawMessage so the generated Node/Python SDKs don't
// need seven per-kind models today; a typed SDK unmarshals into
// one of the seven structs based on Kind (deferred to a
// separate SDK ergonomics PR).
//
// ValidateMode is the top-level source of truth for kind=validate
// (ADR-128 D1). It is the resolved mode ('observe' | 'warn' |
// 'block'); the store's NOT NULL DEFAULT 'block' guarantees it
// is never empty. The action-level `validate_mode` field is
// retained for the back-compat read window (ADR-128 D2) but is
// deprecated and will be dropped in the release after the
// deprecation notice.
type EdgeRuleResponse struct {
	ID           string            `json:"id"`
	AccountID    string            `json:"account_id"`
	AppID        string            `json:"app_id"`
	MatchHost    string            `json:"match_host"`
	MatchPath    string            `json:"match_path"`
	MatchMethods []string          `json:"match_methods"`
	MatchHeaders map[string]string `json:"match_headers"`
	Priority     int               `json:"priority"`
	Enabled      bool              `json:"enabled"`
	Kind         string            `json:"kind"`
	ValidateMode string            `json:"validate_mode,omitempty"`
	Action       json.RawMessage   `json:"action"`
	Name         string            `json:"name,omitempty"`
	Description  string            `json:"description,omitempty"`
	// ExpiresAt is when the gateway stops applying the rule; Expired
	// reports that it has passed (the row is kept for the listing).
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	Expired   bool       `json:"expired,omitempty"`
	// Match (ADR-962) is the optional condition ANDed with the selectors.
	Match *EdgeRuleMatchExpr `json:"match,omitempty"`
	// Mode (ADR-960) is "enforce" or "log"; log-mode rules only count matches.
	Mode string `json:"mode"`
	// Penalty is the rule's penalty box (ADR-20261022105846), if any.
	Penalty *EdgeRulePenalty `json:"penalty,omitempty"`
	// ManagedBy names the switch that owns the rule: "attack_mode" for
	// the app's attack-mode rule (ADR-20261021220456), which PATCH refuses.
	// Empty for every other rule.
	ManagedBy string `json:"managed_by,omitempty"`
	// UnreleasedFeatures names the gated features the rule uses that are
	// not yet released to the account (EdgeFeature*, ADR-20261023113721);
	// the gateway does not enforce them.
	UnreleasedFeatures []string  `json:"unreleased_features,omitempty"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
	// SetETag is the app's rule-set version the response came with (the
	// ETag header, ADR-961), for If-Match on a later update. Not in the
	// JSON body; empty from an apid that does not send it.
	SetETag string `json:"-"`
}

// Edge-rule metadata bounds; the edge_rules CHECK constraints mirror them.
const (
	EdgeRuleNameMaxChars        = 100
	EdgeRuleDescriptionMaxChars = 1000
)

// ValidateEdgeRuleMetadata checks the operator-facing name, description and
// expiry. A nil field is not being set. An expiry must lie in the future:
// a rule created or re-armed already expired would silently never apply.
func ValidateEdgeRuleMetadata(name, description *string, expiresAt *time.Time, now time.Time) *Problem {
	if name != nil && utf8.RuneCountInString(strings.TrimSpace(*name)) > EdgeRuleNameMaxChars {
		return ErrValidation(fmt.Sprintf("name exceeds %d characters", EdgeRuleNameMaxChars))
	}
	if description != nil && utf8.RuneCountInString(*description) > EdgeRuleDescriptionMaxChars {
		return ErrValidation(fmt.Sprintf("description exceeds %d characters", EdgeRuleDescriptionMaxChars))
	}
	if expiresAt != nil && !expiresAt.After(now) {
		return ErrValidation("expires_at must be in the future")
	}
	return nil
}

// CreateEdgeRuleRequest is the wire shape for POST /v1/apps/{slug}/edge-rules.
// Priority and Enabled are *int/*bool so the unset-vs-explicit
// distinction survives (the DTO is what reaches the store layer
// after pointer coercion).
//
// ValidateMode (ADR-128 D1) is the top-level source of truth for
// kind=validate. The handler prefers this field over the
// action-level `action.validate_mode` (deprecated). Empty == 'block'
// (the SQL-side default; the column is NOT NULL).
type CreateEdgeRuleRequest struct {
	MatchHost    string             `json:"match_host"`
	MatchPath    string             `json:"match_path"`
	MatchMethods []string           `json:"match_methods,omitempty"`
	MatchHeaders map[string]string  `json:"match_headers,omitempty"`
	Priority     *int               `json:"priority,omitempty"`
	Enabled      *bool              `json:"enabled,omitempty"`
	Kind         string             `json:"kind"`
	ValidateMode string             `json:"validate_mode,omitempty"`
	Action       json.RawMessage    `json:"action"`
	Name         string             `json:"name,omitempty"`
	Description  string             `json:"description,omitempty"`
	ExpiresAt    *time.Time         `json:"expires_at,omitempty"`
	Match        *EdgeRuleMatchExpr `json:"match,omitempty"`
	Mode         string             `json:"mode,omitempty"`
	// Penalty boxes a client this rule keeps rejecting
	// (ADR-20261022105846); ip, geo, throttle and waf (block) rules only.
	Penalty *EdgeRulePenalty `json:"penalty,omitempty"`
}

// UpdateEdgeRuleRequest is the wire shape for PATCH /v1/edge-rules/{id}.
// All fields are optional; nil = "leave alone".
//
// ValidateMode is *string so nil = "leave alone" (no row update).
// An explicit empty string is a no-op — the pgstore UPDATE runs
// coalesce(nullif($9, empty), validate_mode), which keeps the
// existing column value. Customers who want to reset to 'block'
// must send the explicit string "block".
type UpdateEdgeRuleRequest struct {
	MatchHost    *string            `json:"match_host,omitempty"`
	MatchPath    *string            `json:"match_path,omitempty"`
	MatchMethods *[]string          `json:"match_methods,omitempty"`
	MatchHeaders *map[string]string `json:"match_headers,omitempty"`
	Priority     *int               `json:"priority,omitempty"`
	Enabled      *bool              `json:"enabled,omitempty"`
	ValidateMode *string            `json:"validate_mode,omitempty"`
	Action       *json.RawMessage   `json:"action,omitempty"`
	// Name / Description: an explicit "" clears the label.
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	// ExpiresAt sets a new expiry; ClearExpiresAt removes it (the rule
	// then applies indefinitely). Setting both is rejected.
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
	ClearExpiresAt bool       `json:"clear_expires_at,omitempty"`
	// Match replaces the condition (ADR-962); ClearMatch removes it.
	Match      *EdgeRuleMatchExpr `json:"match,omitempty"`
	ClearMatch bool               `json:"clear_match,omitempty"`
	Mode       *string            `json:"mode,omitempty"`
	// Penalty sets the rule's penalty box (ADR-20261022105846);
	// ClearPenalty removes it, which also releases the clients it holds.
	// Setting both is rejected.
	Penalty      *EdgeRulePenalty `json:"penalty,omitempty"`
	ClearPenalty bool             `json:"clear_penalty,omitempty"`
}

// Edge-rule modes (ADR-960).
const (
	EdgeRuleModeEnforce = "enforce"
	EdgeRuleModeLog     = "log"
)

// ValidateEdgeRuleMode accepts "" (unchanged / default enforce), enforce and log.
func ValidateEdgeRuleMode(mode string) *Problem {
	switch mode {
	case "", EdgeRuleModeEnforce, EdgeRuleModeLog:
		return nil
	}
	return ErrValidation(fmt.Sprintf("mode %q must be enforce or log", mode))
}

// EdgeRuleHitStatsResponse is one rule's match counts over a window (ADR-960).
// Series (ADR-20261020105001, with ?series=true) is matched plus logged per hour, the
// first value for the hour starting at the response's Since.
type EdgeRuleHitStatsResponse struct {
	RuleID  string  `json:"rule_id"`
	Matched int64   `json:"matched"`
	Logged  int64   `json:"logged"`
	Series  []int64 `json:"series,omitempty"`
}

// EdgeRuleStatsResponse is GET /v1/apps/{slug}/edge-rules/stats.
type EdgeRuleStatsResponse struct {
	Window             string                     `json:"window"`
	Since              time.Time                  `json:"since"`
	Rules              []EdgeRuleHitStatsResponse `json:"rules"`
	CacheActivity      *EdgeRuleCacheActivity     `json:"cache_activity,omitempty"`
	CacheRefreshImpact *CacheRefreshImpact        `json:"cache_refresh_impact,omitempty"`
}

// EdgeRuleCacheActivity is gateway telemetry for the exact requested window.
type EdgeRuleCacheActivity struct {
	From      time.Time                  `json:"from"`
	Until     time.Time                  `json:"until"`
	Available bool                       `json:"available"`
	Rules     []EdgeRuleCacheActivityRow `json:"rules"`
}

// EdgeRuleCacheActivityRow counts responses and dispatches separately.
// Serving stale after an origin failure contributes to both counts.
type EdgeRuleCacheActivityRow struct {
	RuleID                   string                    `json:"rule_id"`
	EdgeResponses            int64                     `json:"edge_responses"`
	OriginRequests           int64                     `json:"origin_requests"`
	RefreshWakes             int64                     `json:"refresh_wakes"`
	BypassCredentials        int64                     `json:"bypass_credentials"`
	BypassRequest            int64                     `json:"bypass_request"`
	EligibleGETs             int64                     `json:"eligible_gets,omitempty"`
	RouteWakes               int64                     `json:"route_wakes,omitempty"`
	RouteWakeReasons         *EdgeRuleCacheWakeReasons `json:"route_wake_reasons,omitempty"`
	WakeRefilled             int64                     `json:"wake_refilled,omitempty"`
	WakeRefillSkipped        int64                     `json:"wake_refill_skipped,omitempty"`
	WakeRefillOriginRequests int64                     `json:"wake_refill_origin_requests,omitempty"`
	WakeRefillUsed           *int64                    `json:"wake_refill_used,omitempty"`
}

// EdgeRuleCacheWakeReasons breaks down sampled request-triggered wakes.
type EdgeRuleCacheWakeReasons struct {
	ExpiredCopy           int64 `json:"expired_copy"`
	NoUsableCopy          int64 `json:"no_usable_copy"`
	CacheStoreUnavailable int64 `json:"cache_store_unavailable"`
	Unknown               int64 `json:"unknown"`
}

// EdgeRuleEventResponse (ADR-964) is one sampled rule match, kind=waf
// detection or kind=challenge outcome. RuleName and RuleKind are empty once
// the rule has been deleted. Detections (outcome detected, warned or
// blocked; ADR-831 amendment 5) also carry the CRS rule IDs that scored,
// their attack categories and the anomaly score. Challenge outcomes
// (challenged, rejected, solved or failed; amendment 7 follow-up) and
// penalty boxes (boxed; ADR-20261022105846 amendment 2) carry the request
// fields only.
type EdgeRuleEventResponse struct {
	ID         string    `json:"id"`
	RuleID     string    `json:"rule_id"`
	RuleName   string    `json:"rule_name,omitempty"`
	RuleKind   string    `json:"rule_kind,omitempty"`
	Outcome    string    `json:"outcome"`
	OccurredAt time.Time `json:"occurred_at"`
	RequestID  string    `json:"request_id,omitempty"`
	Method     string    `json:"method,omitempty"`
	Host       string    `json:"host,omitempty"`
	Path       string    `json:"path,omitempty"`
	ClientIP   string    `json:"client_ip,omitempty"`
	Country    string    `json:"country,omitempty"`
	UserAgent  string    `json:"user_agent,omitempty"`

	WAFRuleIDs    []int    `json:"waf_rule_ids,omitempty"`
	WAFCategories []string `json:"waf_categories,omitempty"`
	WAFScore      int      `json:"waf_score,omitempty"`
	// WAFLocations name where the detection matched, as VARIABLE or
	// VARIABLE:key (ADR-831 amendment 27); never the matched value.
	WAFLocations []string `json:"waf_locations,omitempty"`
}

// WAFSummary renders a detection's detail for people, for example
// "sqli, xss · CRS 942100, 941100 · score 10 · in ARGS:q"; empty for other
// events. A Gregale emergency rule's match (ADR-20261202210153) names the
// rule: its SecLang id and score say nothing to a customer.
func (e EdgeRuleEventResponse) WAFSummary() string {
	in := ""
	if len(e.WAFLocations) > 0 {
		in = " · in " + strings.Join(e.WAFLocations, ", ")
	}
	if id, ok := EdgeWAFEmergencyRuleIDForUUID(e.RuleID); ok {
		return EdgeWAFEmergencyRuleLabel(id) + in
	}
	if len(e.WAFRuleIDs) == 0 && len(e.WAFCategories) == 0 {
		return ""
	}
	parts := make([]string, 0, 3)
	if len(e.WAFCategories) > 0 {
		parts = append(parts, strings.Join(e.WAFCategories, ", "))
	}
	if len(e.WAFRuleIDs) > 0 {
		ids := make([]string, len(e.WAFRuleIDs))
		for i, id := range e.WAFRuleIDs {
			ids[i] = strconv.Itoa(id)
		}
		parts = append(parts, "CRS "+strings.Join(ids, ", "))
	}
	parts = append(parts, "score "+strconv.Itoa(e.WAFScore))
	return strings.Join(parts, " · ") + in
}

// EdgeRuleEventsResponse is GET /v1/apps/{slug}/edge-rules/events. Since is
// the effective window start after the plan clamp; NextCursor continues the
// listing when more events match.
type EdgeRuleEventsResponse struct {
	Since      time.Time               `json:"since"`
	Events     []EdgeRuleEventResponse `json:"events"`
	NextCursor string                  `json:"next_cursor,omitempty"`
}

// EdgeRuleEventsQuery filters GET /v1/apps/{slug}/edge-rules/events. Since
// is a duration such as 1h, 24h or 7d (default 24h).
type EdgeRuleEventsQuery struct {
	RuleID    string
	Outcome   string
	RequestID string
	Since     string
	Limit     int
	Cursor    string
}

// EdgeRuleListResponse (ADR-963) is one account-level list. Items is
// returned only when a single list is fetched; ReferencedBy names the rules
// whose match conditions use the list.
type EdgeRuleListResponse struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Kind         string    `json:"kind"`
	Description  string    `json:"description,omitempty"`
	ItemCount    int       `json:"item_count"`
	Items        []string  `json:"items,omitempty"`
	ReferencedBy []string  `json:"referenced_by"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// ListEdgeRuleListsResponse is GET /v1/edge-rule-lists.
type ListEdgeRuleListsResponse struct {
	Lists []EdgeRuleListResponse `json:"lists"`
}

// CreateEdgeRuleListRequest is POST /v1/edge-rule-lists.
type CreateEdgeRuleListRequest struct {
	Name        string   `json:"name"`
	Kind        string   `json:"kind"`
	Description string   `json:"description,omitempty"`
	Items       []string `json:"items"`
}

// UpdateEdgeRuleListRequest is PATCH /v1/edge-rule-lists/{name}. Items
// replaces the whole list and cannot be combined with Add / Remove, which
// edit it in place (Remove applies after Add).
type UpdateEdgeRuleListRequest struct {
	Description *string   `json:"description,omitempty"`
	Items       *[]string `json:"items,omitempty"`
	Add         []string  `json:"add,omitempty"`
	Remove      []string  `json:"remove,omitempty"`
}

// EdgeRuleSetVersionResponse (ADR-961) describes one recorded state of an
// app's whole edge-rule set. Rules is populated only when a single version
// is fetched. Current marks the app's latest version.
type EdgeRuleSetVersionResponse struct {
	Version     int                `json:"version"`
	RuleCount   int                `json:"rule_count"`
	RulesSHA256 string             `json:"rules_sha256"`
	CreatedAt   time.Time          `json:"created_at"`
	Current     bool               `json:"current"`
	Rules       []EdgeRuleResponse `json:"rules,omitempty"`
}

// RollbackEdgeRulesRequest restores an app's edge rules to a recorded
// version. The restore itself is recorded as a new version.
type RollbackEdgeRulesRequest struct {
	Version int `json:"version"`
}

const (
	EdgeRuleMatchHeadersMaxCount     = 10
	EdgeRuleMatchHeaderMaxValueBytes = 1024
)

// NormalizeEdgeRuleMatchHeaders validates and lowercases exact-value request
// header selectors. Header names are case-insensitive, so case-only duplicate
// keys are rejected instead of leaving matching dependent on JSON map order.
func NormalizeEdgeRuleMatchHeaders(headers map[string]string) (map[string]string, error) {
	if len(headers) > EdgeRuleMatchHeadersMaxCount {
		return nil, fmt.Errorf("match_headers may contain at most %d names", EdgeRuleMatchHeadersMaxCount)
	}
	out := make(map[string]string, len(headers))
	for name, value := range headers {
		if !isEdgeRuleMatchHeaderName(name) {
			return nil, fmt.Errorf("match_headers contains invalid HTTP header name %q", name)
		}
		name = strings.ToLower(name)
		if name == "host" {
			return nil, fmt.Errorf("match_headers cannot include Host; use match_host")
		}
		if _, exists := out[name]; exists {
			return nil, fmt.Errorf("match_headers contains duplicate header name %q (header names are case-insensitive)", name)
		}
		if len(value) > EdgeRuleMatchHeaderMaxValueBytes || strings.ContainsAny(value, "\r\n\x00") {
			return nil, fmt.Errorf("match_headers value for %q must be at most %d bytes and contain no CR, LF, or NUL", name, EdgeRuleMatchHeaderMaxValueBytes)
		}
		out[name] = value
	}
	return out, nil
}

// EdgeRuleRequestHeadersMatch reports whether each configured selector has an
// exact matching request-header value. Header names compare case-insensitively;
// any one value satisfies a selector when the request repeats a header.
func EdgeRuleRequestHeadersMatch(expected map[string]string, actual http.Header) bool {
	for expectedName, expectedValue := range expected {
		found := false
		for actualName, values := range actual {
			if !strings.EqualFold(expectedName, actualName) {
				continue
			}
			for _, value := range values {
				if value == expectedValue {
					found = true
					break
				}
			}
			if found {
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func isEdgeRuleMatchHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			continue
		}
		switch c {
		case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		default:
			return false
		}
	}
	return true
}

// RekeyProgress is the response body of
// GET /v1/admin/secrets/rekey-progress (ADR-089 PR-C). It mirrors
// pkg/rekey.RekeyProgress exactly — same field names, same JSON tags,
// same int64 widths — so the on-disk FAAS_REKEY_PROGRESS_FILE and
// the admin response can share a decoder without a parallel type.
//
// The conversion (pkg/rekey.RekeyProgress → api.RekeyProgress) is a
// straight field-copy in cmd/apid/handlers_rekey.go::getRekeyProgress.
// Counters are cumulative across the walk and only grow; LastID is
// the resume cursor in (account_id|app_id|key) form.
type RekeyProgress struct {
	Total   int64  `json:"total"`
	Rekeyed int64  `json:"rekeyed"`
	Skipped int64  `json:"skipped"`
	Failed  int64  `json:"failed"`
	LastID  string `json:"last_id,omitempty"`
}

// ComputeNodeEnrollmentRequest is the operator-only payload for registering or
// updating a compute node. DeferActivation keeps a newly enrolled node out of
// placement until the provisioning workflow explicitly activates it.
type ComputeNodeEnrollmentRequest struct {
	Name               string `json:"name"`
	TargetURL          string `json:"target_url"`
	ScheddTargetURL    string `json:"schedd_target_url,omitempty"`
	GatewayTargetURL   string `json:"gateway_target_url,omitempty"`
	VPCPUs             int    `json:"vpcpus"`
	MemMB              int    `json:"mem_mb"`
	MaxConcurrency     int    `json:"max_concurrency"`
	AdmissionCeilingMB int    `json:"admission_ceiling_mb"`
	DeferActivation    bool   `json:"defer_activation,omitempty"`
}

// ComputeNodeOperatorResponse is the authenticated operator projection used by
// GET /v1/compute-nodes and GET /v1/compute-nodes/{name}. It exposes the
// routing and release metadata needed for fleet diagnosis, but never returns
// the node's host certificate.
type ComputeNodeOperatorResponse struct {
	ID                 string  `json:"id"`
	Name               string  `json:"name"`
	TargetURL          string  `json:"target_url"`
	GatewayTargetURL   string  `json:"gateway_target_url,omitempty"`
	VPCPUs             int     `json:"vpcpus"`
	MemMB              int     `json:"mem_mb"`
	MaxConcurrency     int     `json:"max_concurrency"`
	AdmissionCeilingMB int     `json:"admission_ceiling_mb"`
	Active             bool    `json:"active"`
	Lifecycle          string  `json:"lifecycle"`
	Role               *string `json:"role,omitempty"`
	Region             *string `json:"region,omitempty"`
	Zone               *string `json:"zone,omitempty"`
	ReleaseID          *string `json:"release_id,omitempty"`
	ManifestHash       *string `json:"manifest_hash,omitempty"`
	CertFingerprint    *string `json:"cert_fingerprint,omitempty"`
	Generation         *int    `json:"generation,omitempty"`
	LastHeartbeatAt    string  `json:"last_heartbeat_at,omitempty"`
	CreatedAt          string  `json:"created_at"`
	LiveInstanceCount  *int    `json:"live_instance_count,omitempty"`
	TraceID            string  `json:"trace_id,omitempty"`
}

// OperatorIntentAcceptedResponse is the wire shape returned by
// POST /v1/admin/instances/{id}/force-park,
// POST /v1/admin/apps/{slug}/force-cold-boot, and
// POST /v1/admin/instances/{id}/force-restart (PR #1099 P2
// redesign). The handlers return 202 Accepted with an
// intent_id; the operator polls GET /v1/admin/operator-intents/{id}
// for terminal status. StatusURL is the relative path; clients
// prepend the apid base URL.
//
// InstanceID + PreviousState are populated for force_park and force_restart;
// AppID + DeploymentID for force_cold_boot. Kind disambiguates
// which fields are meaningful. ExpiresAt is the recommended
// horizon for the operator to stop polling (5 minutes; matches
// the 30s safety tick + a comfortable buffer).
type OperatorIntentAcceptedResponse struct {
	OK            bool      `json:"ok"`
	IntentID      string    `json:"intent_id"`
	StatusURL     string    `json:"status_url"`
	ExpiresAt     time.Time `json:"expires_at"`
	Kind          string    `json:"kind"`
	InstanceID    string    `json:"instance_id,omitempty"`
	AppID         string    `json:"app_id,omitempty"`
	DeploymentID  string    `json:"deployment_id,omitempty"`
	PreviousState string    `json:"previous_state,omitempty"`
	Reason        string    `json:"reason"`
}

// OperatorIntentResponse is the wire shape returned by
// GET /v1/admin/operator-intents/{id}. It mirrors the
// state.OperatorIntent struct directly. Status is one of
// "pending" | "running" | "succeeded" | "failed" | "cancelled".
// On success, SnapIDsMarkedStale is populated for
// force_cold_boot (warm + init tiers walked). On failure,
// Error carries the bounded dispatch error message (1 KB cap).
type OperatorIntentResponse struct {
	ParkExecution      *OperatorParkExecutionResponse    `json:"park_execution,omitempty"`
	ColdBootGeneration int64                             `json:"cold_boot_generation,omitempty"`
	RestartExecution   *OperatorRestartExecutionResponse `json:"restart_execution,omitempty"`
	IntentID           string                            `json:"intent_id"`
	Kind               string                            `json:"kind"`
	Status             string                            `json:"status"`
	TargetID           string                            `json:"target_id"`
	AccountID          string                            `json:"account_id,omitempty"`
	ActorID            string                            `json:"actor_id"`
	Reason             string                            `json:"reason"`
	Metadata           json.RawMessage                   `json:"metadata"`
	TraceID            string                            `json:"trace_id,omitempty"`
	RequestedAt        time.Time                         `json:"requested_at"`
	StartedAt          *time.Time                        `json:"started_at,omitempty"`
	FinishedAt         *time.Time                        `json:"finished_at,omitempty"`
	Error              string                            `json:"error,omitempty"`
	SnapIDsMarkedStale []string                          `json:"snap_ids_marked_stale,omitempty"`
}

// OperatorParkExecutionResponse exposes proof of capture and cleanup (ADR-1525).
type OperatorParkExecutionResponse struct {
	Phase            string     `json:"phase"`
	NodeID           string     `json:"node_id"`
	WakeID           string     `json:"wake_id"`
	Generation       string     `json:"generation"`
	Action           string     `json:"action"`
	CaptureCompleted bool       `json:"capture_completed"`
	StoppedAt        *time.Time `json:"stopped_at,omitempty"`
	TerminalState    string     `json:"terminal_state,omitempty"`
	ColdBootRequired bool       `json:"cold_boot_required"`
	Reason           string     `json:"reason,omitempty"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// OperatorRestartExecutionResponse exposes durable evidence without internal
// claim/destroy tokens. outcome_unknown requires reconciliation before a new action.
type OperatorRestartExecutionResponse struct {
	Phase       string     `json:"phase"`
	NodeID      string     `json:"node_id"`
	WakeID      string     `json:"wake_id"`
	Generation  string     `json:"generation"`
	SnapshotIDs []string   `json:"snapshot_ids"`
	DestroyedAt *time.Time `json:"destroyed_at,omitempty"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// SweepStuckBuildsResponse is the wire shape returned by POST
// /v1/admin/builds/sweep-stuck (P2c of the operator-side
// observability mega-PR, Commit 5c). SweptCount is 0 when no
// rows matched the threshold (the audit row is still emitted
// so the operator's "I checked" is durable).
type SweepStuckBuildsResponse struct {
	OK            bool   `json:"ok"`
	SweptCount    int    `json:"swept_count"`
	OlderThanSecs int    `json:"older_than_seconds"`
	ThresholdISO  string `json:"threshold_iso"`
}

// OperatorMultipartRecoveryItem projects a durable recovery row by Gregale IDs.
type OperatorMultipartRecoveryItem struct {
	UploadID      string     `json:"upload_id"`
	AccountID     string     `json:"account_id"`
	AppID         string     `json:"app_id"`
	BucketID      string     `json:"bucket_id"`
	Operation     string     `json:"operation"`
	FirstFailedAt *time.Time `json:"first_failed_at,omitempty"`
	LastErrorCode string     `json:"last_error_code,omitempty"`
	RetryAt       time.Time  `json:"retry_at"`
	LeaseActive   bool       `json:"lease_active"`
}

type OperatorMultipartRecoveryResponse struct {
	BackendID      string                          `json:"backend_id"`
	Items          []OperatorMultipartRecoveryItem `json:"items"`
	NextOffset     *int                            `json:"next_offset,omitempty"`
	CooldownUntil  *time.Time                      `json:"cooldown_until,omitempty"`
	CooldownReason string                          `json:"cooldown_reason,omitempty"`
}

type OperatorMultipartRetryResponse struct {
	BackendID string    `json:"backend_id"`
	UploadID  string    `json:"upload_id"`
	RetryAt   time.Time `json:"retry_at"`
}

// GithubRecoveryStatusResponse is the operator-safe projection of githubd's
// durable recovery queues. Webhook payloads and installation credentials are
// intentionally absent.
type GithubRecoveryStatusResponse struct {
	Deliveries   []GithubWebhookDeliveryRecord `json:"deliveries"`
	CheckUpdates []GithubCheckUpdateRecord     `json:"check_updates"`
}

type GithubWebhookDeliveryRecord struct {
	DeliveryID  string     `json:"delivery_id"`
	EventType   string     `json:"event_type"`
	Status      string     `json:"status"`
	Attempts    int        `json:"attempts"`
	NextAttempt time.Time  `json:"next_attempt_at"`
	LastError   string     `json:"last_error,omitempty"`
	ReceivedAt  time.Time  `json:"received_at"`
	ProcessedAt *time.Time `json:"processed_at,omitempty"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

type GithubCheckUpdateRecord struct {
	DeploymentID string     `json:"deployment_id"`
	Generation   int64      `json:"generation"`
	Status       string     `json:"status"`
	Attempts     int        `json:"attempts"`
	NextAttempt  time.Time  `json:"next_attempt_at"`
	LastError    string     `json:"last_error,omitempty"`
	ProcessedAt  *time.Time `json:"processed_at,omitempty"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

type GithubRecoveryRetryResponse struct {
	OK       bool   `json:"ok"`
	Kind     string `json:"kind"`
	TargetID string `json:"target_id"`
	Status   string `json:"status"`
}

// ThrottleSuggestionRow is one (route → suggested rate) row in the
// payload returned by GET /v1/apps/{slug}/throttle-suggestions
// (ADR-091 D20.5 amendment, issue #881 / PR-E). The recommender is
// read-only — it never auto-applies — and the suggestion is always
// ≤ the customer's plan ceiling (pkg/api.Limits.RateLimitRPS) so a
// customer can act on it without a 422 from apid's sub-plan
// validator.
//
// `Route` is the bounded label exactly as emitted on the Prometheus
// side: method + raw path (the same shape RouteRow.Route uses, ADR-093
// D6). The recommender never sees the reserved __route_other__
// overflow bucket — it is dropped from the suggestions slice and
// the count surfaces as RoutesCollapsed so the customer can tell
// "wildcard-shape pattern" from "low traffic on a real route".
//
// `ObservedRPS` is the rate() value over the window (already
// per-second). `SuggestedRPS` is `ceil(observed_rps * 2)` clamped
// into [1, plan.RateLimitRPS] — the 2× headroom is documented on
// the wire so the number is auditable rather than magic. The
// `Multiplier` field pins the formula version so a future change
// to the recommendation strategy can be distinguished from drift.
type ThrottleSuggestionRow struct {
	Route          string  `json:"route"`
	ObservedRPS    float64 `json:"observed_rps"`
	SuggestedRPS   float64 `json:"suggested_rps"`
	SuggestedBurst int     `json:"suggested_burst"`
	Multiplier     float64 `json:"multiplier"`
}

// ThrottleSuggestionsResponse is the wire shape for
// GET /v1/apps/{slug}/throttle-suggestions. Source degrades the
// same way AppMetricsResponse does: "prometheus" on success,
// "degraded: <reason>" otherwise. RouteMetricsDisabled is true
// when apps.route_metrics_enabled=false (Free plan) — the response
// carries empty Suggestions plus that flag so the dashboard can
// render the upsell rather than a misleading zero.
//
// RoutesCollapsed reports the count of routes that collapsed into
// __route_other__ during the window (ADR-093 cap = 50). It's a
// coverage signal, not a recommendation signal — a non-zero value
// tells the customer their throttle will be partial-coverage
// regardless of what limit they set.
type ThrottleSuggestionsResponse struct {
	AppID                string                  `json:"app_id"`
	Range                string                  `json:"range"`
	Source               string                  `json:"source"`
	AsOf                 string                  `json:"as_of"`
	RouteMetricsDisabled bool                    `json:"route_metrics_disabled"`
	RoutesCollapsed      int                     `json:"routes_collapsed"`
	PlanCeilingRPS       int                     `json:"plan_ceiling_rps"`
	PlanCeilingBurst     int                     `json:"plan_ceiling_burst"`
	Multiplier           float64                 `json:"multiplier"`
	Suggestions          []ThrottleSuggestionRow `json:"suggestions"`
	// Dry-run preview (ADR-104 amendment 5, issue #881 Phase 4
	// D1): when DryRun=true the request also supplied
	// CandidateRPS + CandidateBurst; WouldHaveRejected is one row
	// per route reporting the count of sub-windows where observed
	// rps exceeded the candidate (the customer can see "would
	// this have rejected N requests over the window?" before
	// committing). PerConsumerLimitNote is a static literal that
	// names the gateway_requests_by_route_total label gap so
	// customers reading the wire know the preview is rule-scope,
	// not consumer-scope.
	DryRun               bool                 `json:"dry_run,omitempty"`
	CandidateRPS         float64              `json:"candidate_rps,omitempty"`
	CandidateBurst       int                  `json:"candidate_burst,omitempty"`
	WouldHaveRejected    []ThrottlePreviewRow `json:"would_have_rejected,omitempty"`
	PerConsumerLimitNote string               `json:"per_consumer_limit_note,omitempty"`
}

// ThrottlePreviewRow is one row of the dry-run preview
// (ADR-104 amendment 5, issue #881 Phase 4 D1). For each
// non-collapsed route we report the count of 1-minute sub-windows where
// the observed average rate exceeded the candidate rps (not a request
// count; burst is not modelled). WindowStart / WindowEnd echo
// the window edges so dashboards can render "N of M sub-windows" /
// "X of Y minutes" without re-deriving from Range.
//
// Per-consumer limitation: gateway_requests_by_route_total has no
// per-consumer labels today (Phase 3 per-consumer counts are
// scoped to the per-consumer limiter, not the Prometheus series).
// The preview therefore counts at the rule scope — the
// PerConsumerLimitNote field on ThrottleSuggestionsResponse
// surfaces this gap on the wire.
type ThrottlePreviewRow struct {
	Route        string  `json:"route"`
	CandidateRPS float64 `json:"candidate_rps"`
	OverCapCount float64 `json:"over_cap_count"`
	WindowStart  string  `json:"window_start"` // RFC3339Nano UTC
	WindowEnd    string  `json:"window_end"`   // RFC3339Nano UTC
}

// AppErrorsSummaryResponse is the wire body for
// GET /v1/apps/{slug}/errors/summary (ADR-096 PR-B). Items is the
// grouped top-N view: one row per (account_id, app_id, fingerprint)
// that fired within (since, until), sorted by count DESC, then
// last_seen_at DESC, then fingerprint ASC (mirrors the SQL ORDER BY
// in pkg/state/queries.sql::ListAppErrorGroups). WindowStart /
// WindowEnd echo the CLAMPED window after the AppErrorsWindowMaxHours
// cap; WindowClamped=true tells the dashboard that the requested
// span was wider than the server accepts.
//
// SampleMessage is the redacted string the writer stored (gatewayd-
// internal's Redactor.Apply trims to AppErrorsSampleMessageCapBytes
// BEFORE INSERT), so the dashboard renders it verbatim — but the
// handlers_app_errors_security_test.go grep tripwire re-checks every
// SampleMessage against the email + card regex on the way out.
type AppErrorsSummaryResponse struct {
	GeneratedAt   string                `json:"generated_at"` // RFC3339Nano UTC, mirrors AppSLOResponse.AsOf
	AppID         string                `json:"app_id"`
	AppSlug       string                `json:"app_slug"`
	WindowStart   string                `json:"window_start"`          // RFC3339Nano UTC
	WindowEnd     string                `json:"window_end"`            // RFC3339Nano UTC
	WindowClamped bool                  `json:"window_clamped"`        // true iff requested span > AppErrorsWindowMaxHours
	Items         []AppErrorSummaryItem `json:"items"`                 // never nil; JSON emits [] on empty (same contract as AppRoutesResponse.Routes)
	NextCursor    string                `json:"next_cursor,omitempty"` // opaque (last_seen_at, fingerprint) base64; mirrors pkg/cursor/cursor.go:52
	Limit         int                   `json:"limit"`                 // echo of the post-clamp limit applied
}

// AppErrorSummaryItem is one row of the summary top-N. The
// (Fingerprint, ErrorClass, Route, HTTPStatus) tuple is the grouping
// key; Count is the issue count (post-dedupe), RequestCount is the
// total distinct app_error_requests rows linked to this fingerprint.
// The two diverge after a dedupe-merge within the dedupe window
// (AppErrorsDedupeWindowSeconds).
type AppErrorSummaryItem struct {
	Fingerprint             string `json:"fingerprint"` // 64-char lowercase hex
	ErrorClass              string `json:"error_class"` // closed-vocab enum (CHECK constraint)
	Route                   string `json:"route"`       // matched template, NOT expanded URL
	HTTPStatus              int32  `json:"http_status"`
	Count                   int64  `json:"count"`          // issue count (post-dedupe)
	RequestCount            int64  `json:"request_count"`  // distinct app_error_requests rows
	FirstSeenAt             string `json:"first_seen_at"`  // RFC3339Nano UTC
	LastSeenAt              string `json:"last_seen_at"`   // RFC3339Nano UTC
	SampleMessage           string `json:"sample_message"` // already redacted at write time
	LastInstanceID          string `json:"last_instance_id,omitempty"`
	LastNodeID              string `json:"last_node_id,omitempty"`
	LastRegion              string `json:"last_region,omitempty"`
	LastCommitSHA           string `json:"last_commit_sha,omitempty"`
	LastDeploymentTag       string `json:"last_deployment_tag,omitempty"`
	LastDeploymentCreatedAt string `json:"last_deployment_created_at,omitempty"`
	LastImageDigest         string `json:"last_image_digest,omitempty"`
}

// AppErrorRequestsResponse is the body of
// GET /v1/apps/{slug}/errors/{fingerprint} (ADR-096 PR-B). The four
// header fields (Fingerprint, ErrorClass, Route, HTTPStatus) are
// denormalised here so the drill-down page header renders without a
// second round-trip. Requests is the cursor-paginated window over
// app_error_requests for this fingerprint, ordered by received_at
// DESC, request_id DESC (matches the
// app_error_requests_drill_idx path).
type AppErrorRequestsResponse struct {
	Fingerprint string                `json:"fingerprint"`
	ErrorClass  string                `json:"error_class"`
	Route       string                `json:"route"`
	HTTPStatus  int32                 `json:"http_status"`
	Requests    []AppErrorRequestItem `json:"requests"` // never nil
	NextCursor  string                `json:"next_cursor,omitempty"`
}

// AppErrorRequestItem is one row of the drill-down. RequestID is the
// gateway's x-faas-request-id (uuid v7). SampleMessage is the
// redacted string the writer stored. DeploymentID is the deployment
// the error originated from; nil when the deployment has been
// deleted (FK ON DELETE SET NULL).
type AppErrorRequestItem struct {
	RequestID           string `json:"request_id"`  // uuid v7 from gateway
	ReceivedAt          string `json:"received_at"` // RFC3339Nano UTC
	Route               string `json:"route"`
	HTTPStatus          int32  `json:"http_status"`
	ErrorClass          string `json:"error_class"`
	SampleMessage       string `json:"sample_message"`
	DeploymentID        string `json:"deployment_id,omitempty"` // uuid string, omitted when NULL
	InstanceID          string `json:"instance_id,omitempty"`
	NodeID              string `json:"node_id,omitempty"`
	Region              string `json:"region,omitempty"`
	CommitSHA           string `json:"commit_sha,omitempty"`
	DeploymentTag       string `json:"deployment_tag,omitempty"`
	DeploymentCreatedAt string `json:"deployment_created_at,omitempty"`
	ImageDigest         string `json:"image_digest,omitempty"`
}

// AppErrorSampleResponse is the body of
// GET /v1/apps/{slug}/errors/{fingerprint}/first (ADR-096 PR-B).
// Embeds AppErrorRequestItem so the wire shape is uniform across the
// drill-down list and the /first endpoint; HeadersSample is the
// jsonb-decoded header subset the writer stored (max 8 keys,
// 256 bytes/value, total ≤8 KiB per the schema CHECK); RedactionsApplied
// is the sorted-unique list of pattern names the Redactor.Apply +
// Redactor.ApplyHeaders calls applied (matches pkg/redact/redact.go:85).
//
// nil-when-empty contract: a request that didn't match any pattern
// has RedactionsApplied=nil (the writer's Redactor returns (s, nil)
// for no-match). The dashboard renders "No redactions" on nil.
type AppErrorSampleResponse struct {
	AppErrorRequestItem
	HeadersSample     map[string]string `json:"headers_sample"`
	RedactionsApplied []string          `json:"redactions_applied"`
}

// RetryDeploymentRequest (ADR-117 §Production-ready follow-on, C2)
// is the body of POST /v1/apps/{slug}/deployments/{id}/retry.
// FromStage MUST be one of the closed-6 stage vocabulary
// (pkg/state.AllStageNames); the apid handler validates via
// state.IsStageName before the storage call. The CLI's
// `gregale deploys retry <id> --from=<stage>` builds this
// payload verbatim.
type RetryDeploymentRequest struct {
	FromStage string `json:"from_stage"`
}

// OpenAPIDocResponse is the typed wire envelope for the OpenAPI doc
// stored per-deployment (issue #975 item #1 / ADR-122). The probe
// runs unconditionally during cold boot; the apid surfaces the doc
// only on paid plans (Hobby/Pro/Scale). Free plans return 402
// + openapi_docs_not_allowed from the handler.
//
// Doc is the raw OpenAPI document body, returned verbatim from the
// customer's /openapi.json — the server does no rewriting. Source is
// the closed enum (cold_boot | manual_upload); ByteSize is what the
// handler enforces against Plan.OpenAPIDocMaxBytes(); Truncated is
// true when the cold-boot probe clipped the body at 128 KiB.
type OpenAPIDocResponse struct {
	DeploymentID string         `json:"deployment_id"`
	AccountID    string         `json:"account_id"`
	AppID        string         `json:"app_id"`
	Source       string         `json:"source"`
	ByteSize     int            `json:"byte_size"`
	DocSHA256    string         `json:"doc_sha256,omitempty"`
	Truncated    bool           `json:"truncated"`
	CapturedAt   string         `json:"captured_at"`
	UpdatedAt    string         `json:"updated_at"`
	Doc          map[string]any `json:"doc"`
}

// DeploymentRoutePolicySnapshotResponse returns the immutable edge-rule
// snapshot captured when the deployment first became live. Rules use the same
// owner-scoped shape as GET /v1/apps/{slug}/edge-rules.
type DeploymentRoutePolicySnapshotResponse struct {
	DeploymentID  string             `json:"deployment_id"`
	AppID         string             `json:"app_id"`
	Scope         string             `json:"scope"`
	SHA256        string             `json:"sha256"`
	SchemaVersion int                `json:"schema_version"`
	CapturedAt    time.Time          `json:"captured_at"`
	Rules         []EdgeRuleResponse `json:"rules"`
}

// AppOpenAPIImportResponse is the typed wire envelope for the
// POST /v1/apps/{slug}/openapi import endpoint (issue #975 item #2 /
// ADR-126). Mirrors the row shape of app_openapi_docs (one row per
// app, last-write-wins). Source is always "manual_import" — cold-boot
// captures go to deployment_openapi_docs (item #1), not here.
//
// EndpointCount is the number of HTTP operations in the imported
// doc's paths.*; ByteSize is the raw body size the handler enforced
// against state.OpenAPIImportMaxDocBytes (256 KiB).
type AppOpenAPIImportResponse struct {
	AppID          string `json:"app_id"`
	Source         string `json:"source"`
	OpenAPIVersion string `json:"openapi_version"`
	EndpointCount  int    `json:"endpoint_count"`
	ByteSize       int    `json:"byte_size"`
	CapturedAt     string `json:"captured_at"`
	UpdatedAt      string `json:"updated_at"`
}

// AppOpenAPIImportDryRunResponse is the typed wire envelope for the
// POST /v1/apps/{slug}/openapi/dry-run endpoint (ADR-126 D3). The
// customer pastes each Suggestion's Path + Methods + Kind + Action
// into the existing create-edge-rule endpoint. Empty Suggestions
// when the doc is fully covered by existing validate edge rules.
type AppOpenAPIImportDryRunResponse struct {
	Suggestions    []EdgeRuleSuggestion `json:"suggestions"`
	OpenAPIVersion string               `json:"openapi_version"`
	EndpointCount  int                  `json:"endpoint_count"`
}

// EdgeRuleSuggestion is a single read-only candidate row in the
// dry-run response. Mirrors the create-edge-rule request body
// fields so the customer can copy paste. The Kind + Action union
// shape matches pkg/api/dto.go's existing EdgeRule*Action types.
type EdgeRuleSuggestion struct {
	Path    string         `json:"path"`
	Methods []string       `json:"methods"`
	Kind    string         `json:"kind"`
	Action  map[string]any `json:"action"`
}

// AppOpenAPIPolicyPreviewResponse is the read-only declared-vs-observed
// contract preview for an app (ADR-126 follow-up / API-hosting roadmap item
// 11). Routes are sorted by path and method; each row includes the edge rules
// that match it so a developer can see contract drift and policy coverage
// before changing any rules. The observed route set may include durable,
// opt-in route discovery in addition to current fleet telemetry.
type AppOpenAPIPolicyPreviewResponse struct {
	AppID                      string                         `json:"app_id"`
	Source                     string                         `json:"source"`
	ObservedAvailable          bool                           `json:"observed_available"`
	ObservedSource             string                         `json:"observed_source"`
	ObservedInventoryAvailable bool                           `json:"observed_inventory_available"`
	ObservedCapHit             bool                           `json:"observed_cap_hit"`
	CollectorsExpected         int                            `json:"collectors_expected"`
	CollectorsHealthy          int                            `json:"collectors_healthy"`
	OpenAPIVersion             string                         `json:"openapi_version,omitempty"`
	Routes                     []AppOpenAPIPolicyPreviewRoute `json:"routes"`
	Suggestions                []EdgeRuleSuggestion           `json:"suggestions,omitempty"`
}

// ApplyAppOpenAPIPolicyRequest controls the explicit OpenAPI policy apply
// workflow. With Confirm=false (the default), the endpoint is a read-only
// plan. Confirm=true requires PreviewSHA256 to match the plan currently
// derived by the server; this prevents approving a stale or altered policy.
// MatchHost optionally overrides the app's platform hostname for the rules.
type ApplyAppOpenAPIPolicyRequest struct {
	Confirm       bool   `json:"confirm,omitempty"`
	PreviewSHA256 string `json:"preview_sha256,omitempty"`
	MatchHost     string `json:"match_host,omitempty"`
}

// AppOpenAPIPolicyApplyResponse is returned by POST
// /v1/apps/{slug}/openapi/apply. A response with Planned=true is a
// read-only plan. A confirmed response reports the rules created during this
// call; AppliedCount is zero for an idempotent no-op.
type AppOpenAPIPolicyApplyResponse struct {
	AppID         string               `json:"app_id"`
	MatchHost     string               `json:"match_host"`
	PreviewSHA256 string               `json:"preview_sha256"`
	Suggestions   []EdgeRuleSuggestion `json:"suggestions"`
	Planned       bool                 `json:"planned"`
	Applied       []EdgeRuleResponse   `json:"applied"`
	AppliedCount  int                  `json:"applied_count"`
}

// AppOpenAPIPolicyPreviewRoute is one path/method row in the policy preview.
// Status is one of matched, declared_only, or observed_only.
type AppOpenAPIPolicyPreviewRoute struct {
	Path     string                        `json:"path"`
	Method   string                        `json:"method"`
	Status   string                        `json:"status"`
	Declared bool                          `json:"declared"`
	Observed bool                          `json:"observed"`
	Covered  bool                          `json:"covered"`
	Rules    []AppOpenAPIPolicyPreviewRule `json:"rules,omitempty"`
}

// AppOpenAPIPolicyPreviewRule is the stable read-only rule subset attached to
// a preview route. Action remains an opaque JSON object, matching the edge
// rule API's existing wire contract.
type AppOpenAPIPolicyPreviewRule struct {
	ID           string          `json:"id"`
	MatchHost    string          `json:"match_host"`
	MatchPath    string          `json:"match_path"`
	MatchMethods []string        `json:"match_methods"`
	Priority     int             `json:"priority"`
	Enabled      bool            `json:"enabled"`
	Kind         string          `json:"kind"`
	ValidateMode string          `json:"validate_mode,omitempty"`
	Action       json.RawMessage `json:"action"`
}

// DebugTelemetryRequestItem is one row of per-app request telemetry
// returned by GET /v1/apps/{slug}/debug/requests (ADR-127 / PR-A).
// The scalar fields mirror the request_telemetry table columns; guest
// execution columns are grouped under a nested, optional object. The apid
// handler maps sqlc-generated rows to this wire DTO (cmd/apid uses the sqlc
// row directly because pkg/api cannot import pkg/state/sqlc without a cycle).
type DebugTelemetryRequestItem struct {
	// ID is the internal telemetry-row UUID retained for compatibility with
	// older debugger clients. RequestID is the public x-faas-request-id;
	// TraceID remains the separate W3C distributed-tracing identifier.
	ID                  string                       `json:"id,omitempty"`
	RequestID           string                       `json:"request_id,omitempty"`
	EvidenceStatus      string                       `json:"evidence_status,omitempty"`
	DeploymentID        string                       `json:"deployment_id,omitempty"`
	Route               string                       `json:"route,omitempty"`
	Method              string                       `json:"method,omitempty"`
	Status              int                          `json:"status,omitempty"`
	LatencyMS           int                          `json:"latency_ms,omitempty"`
	Count               int                          `json:"count,omitempty"`
	ColdBoot            bool                         `json:"cold_boot"`
	TraceID             *string                      `json:"trace_id"`
	ReceivedAt          string                       `json:"received_at"`
	WakeID              string                       `json:"wake_id,omitempty"`
	InstanceID          string                       `json:"instance_id,omitempty"`
	ConsumerID          string                       `json:"consumer_id,omitempty"`
	NodeID              string                       `json:"node_id,omitempty"`
	Region              string                       `json:"region,omitempty"`
	CommitSHA           string                       `json:"commit_sha,omitempty"`
	DeploymentTag       string                       `json:"deployment_tag,omitempty"`
	DeploymentCreatedAt string                       `json:"deployment_created_at,omitempty"`
	ImageDigest         string                       `json:"image_digest,omitempty"`
	Guest               *DebugGuestExecutionEvidence `json:"guest,omitempty"`
	// ProfileCaptureID names the stack snapshot taken while this request was
	// in flight (ADR-1155 slow_request capture), when one exists.
	ProfileCaptureID string `json:"profile_capture_id,omitempty"`
	// TraceInferred is true when Gregale linked this service call to its
	// caller's trace because the caller sent no traceparent and was serving
	// exactly one request (ADR-1138): the trace id is inferred, not propagated.
	TraceInferred bool `json:"trace_inferred,omitempty"`
}

// DebugGuestExecutionEvidence is the bounded execution signal emitted by a
// platform-owned runtime runner. It contains no customer payload or error
// text and is omitted when the runner did not emit evidence.
type DebugGuestExecutionEvidence struct {
	Runtime    string `json:"runtime"`
	DurationMS int    `json:"duration_ms"`
	Outcome    string `json:"outcome"`
	ErrorClass string `json:"error_class,omitempty"`
}

// DebugTelemetryListFilters is the normalized filter set applied to a request
// telemetry page. It is echoed by the server so links and automation can
// verify which subset a cursor represents. ConsumerID accepts the special
// value "__anonymous__" for requests without a stable consumer identity.
type DebugTelemetryListFilters struct {
	Route        string `json:"route,omitempty"`
	ExactRoute   bool   `json:"exact_route,omitempty"`
	WarmOnly     bool   `json:"warm_only,omitempty"`
	DeploymentID string `json:"deployment_id,omitempty"`
	Status       int    `json:"status,omitempty"`
	MinStatus    int    `json:"min_status,omitempty"`
	Method       string `json:"method,omitempty"`
	ColdBoot     *bool  `json:"cold_boot,omitempty"`
	ConsumerID   string `json:"consumer_id,omitempty"`
	MinLatencyMS int    `json:"min_latency_ms,omitempty"`
}

// DebugTelemetryListOptions controls the server-side filters and cursor for a
// request telemetry list. Cursor is opaque and should be copied verbatim from
// the previous response's NextCursor. Zero values preserve the endpoint
// defaults. Limit is bounded by the API to 1..200 when supplied.
type DebugTelemetryListOptions struct {
	From         string
	Until        string
	Since        string
	Route        string
	ExactRoute   bool
	WarmOnly     bool
	DeploymentID string
	Status       int
	MinStatus    int
	Method       string
	ColdBoot     *bool
	ConsumerID   string
	MinLatencyMS int
	Cursor       string
	Limit        int
}

// DebugTelemetryExportOptions controls the bounded request-log export. The
// server applies the plan retention cap before reading rows and accepts only
// ndjson or csv as the format.
type DebugTelemetryExportOptions struct {
	From       string
	Until      string
	Since      string
	Route      string
	ExactRoute bool
	WarmOnly   bool
	Format     string
	Limit      int
	// The request list's filters, with the same meaning.
	DeploymentID string
	Status       int
	MinStatus    int
	Method       string
	ColdBoot     *bool
	ConsumerID   string
	MinLatencyMS int
}

// DebugTelemetryListResponse is the wire envelope for the debug
// requests list endpoint. `Since` echoes the effective window
// applied (after the plan's DebugTelemetryRetentionDays clamp) so
// the dashboard can surface a "you widened past the cap" tile when
// a customer asks for a longer window than their plan permits. WindowStart
// and WindowEnd are pinned across cursor pages. Complete is true only when
// the current page contains every retained row in that bounded window.
// Filters echoes the normalized server-side subset that shaped the page.
type DebugTelemetryListResponse struct {
	Since            string                      `json:"since"`
	WindowStart      string                      `json:"window_start"`
	WindowEnd        string                      `json:"window_end"`
	RetentionClamped bool                        `json:"retention_clamped"`
	Complete         bool                        `json:"complete"`
	NextCursor       string                      `json:"next_cursor,omitempty"`
	Filters          DebugTelemetryListFilters   `json:"filters"`
	Requests         []DebugTelemetryRequestItem `json:"requests"`
}

// DebugCoverageSignal is the observed coverage of one optional debugger
// signal. Requests is weighted by the publisher's collapsed-row count;
// rows exposes how much of that traffic was stored as aggregate rows. RatePct
// is relative to represented_requests in the same response and is zero when
// the window contains no telemetry.
type DebugCoverageSignal struct {
	Rows     int64   `json:"rows"`
	Requests int64   `json:"requests"`
	RatePct  float64 `json:"rate_pct"`
}

// DebugCoverageResponse is the customer-safe debugger signal coverage
// summary. It intentionally reports observed coverage only: the persistence
// layer cannot know how many requests were dropped before a telemetry row was
// written, so no inferred capture percentage is exposed.
type DebugCoverageResponse struct {
	AppID               string              `json:"app_id"`
	Since               string              `json:"since"`
	WindowStart         string              `json:"window_start"`
	WindowEnd           string              `json:"window_end"`
	PlanRetentionDays   int                 `json:"plan_retention_days"`
	TelemetryRows       int64               `json:"telemetry_rows"`
	RepresentedRequests int64               `json:"represented_requests"`
	ErrorRequests       int64               `json:"error_requests"`
	TraceLinked         DebugCoverageSignal `json:"trace_linked"`
	SpanEvidence        DebugCoverageSignal `json:"span_evidence"`
	WakeEvidence        DebugCoverageSignal `json:"wake_evidence"`
	GuestEvidence       DebugCoverageSignal `json:"guest_evidence"`
	OldestTelemetryAt   string              `json:"oldest_telemetry_at,omitempty"`
	LatestTelemetryAt   string              `json:"latest_telemetry_at,omitempty"`
	// RequestsNotRetained is how many requests the app's request analytics
	// counted in the window's whole minutes but the debugger did not keep,
	// because the plan's per-minute debugger row limit turned them away. It
	// is a lower bound, and absent when analytics do not cover the window.
	RequestsNotRetained *int64 `json:"requests_not_retained,omitempty"`
}

// DebugRunningRequestAttribution links request activity to the nearest
// retained request-telemetry aggregate. The row is a representative when the
// publisher collapsed several requests, so MatchDeltaMS and Count are exposed
// explicitly instead of presenting it as an exact individual request.
type DebugRunningRequestAttribution struct {
	TelemetryID  string  `json:"telemetry_id"`
	DeploymentID string  `json:"deployment_id"`
	Route        string  `json:"route"`
	Method       string  `json:"method"`
	TraceID      *string `json:"trace_id,omitempty"`
	ReceivedAt   string  `json:"received_at"`
	Count        int     `json:"count"`
	WakeID       string  `json:"wake_id,omitempty"`
	InstanceID   string  `json:"instance_id,omitempty"`
	MatchDeltaMS int64   `json:"match_delta_ms"`
}

// DebugRunningFlowSummary is a bounded, endpoint-only connection summary
// attached to an open-connection running cause. It intentionally excludes
// payloads, URLs, headers, and byte accounting.
type DebugRunningFlowSummary struct {
	InstanceID string `json:"instance_id"`
	Protocol   string `json:"protocol"`
	RemoteIP   string `json:"remote_ip"`
	RemotePort uint16 `json:"remote_port"`
	State      string `json:"state"`
	Direction  string `json:"direction"`
	Count      int64  `json:"count"`
}

// DebugRunningCause is one observed reason an application remained resident
// during an idle-reaper observation. Reasons are deliberately evidence-shaped:
// the debugger reports what the scheduler saw, rather than predicting a
// saving or inferring a protocol that was not instrumented. Request activity
// may carry a bounded attribution to the nearest retained telemetry row, and
// open connections may carry bounded endpoint summaries.
type DebugRunningCause struct {
	Code            string                          `json:"code"`
	Summary         string                          `json:"summary"`
	InstanceCount   int                             `json:"instance_count"`
	OpenConnections int64                           `json:"open_connections,omitempty"`
	TailTasks       int                             `json:"tail_tasks,omitempty"`
	Mode            string                          `json:"mode,omitempty"`
	WorkloadClass   string                          `json:"workload_class,omitempty"`
	LastActivityAt  string                          `json:"last_activity_at,omitempty"`
	IdleDeadline    string                          `json:"idle_deadline,omitempty"`
	Request         *DebugRunningRequestAttribution `json:"request,omitempty"`
	FlowTopology    []DebugRunningFlowSummary       `json:"flow_topology,omitempty"`
	// FlowTopologyDegraded means the scheduler could not obtain optional
	// endpoint detail for this observation. OpenConnections and the lifecycle
	// decision remain valid under the existing fail-open contract.
	FlowTopologyDegraded bool `json:"flow_topology_degraded,omitempty"`
}

// DebugRunningObservation is the durable scheduler observation used by the
// "why is this app running?" debugger. The observation is a bounded snapshot;
// it is not a billing estimate and it never contains request bodies, headers,
// payloads, or unbounded connection data.
type DebugRunningObservation struct {
	EventID                string              `json:"event_id,omitempty"`
	ObservedAt             string              `json:"observed_at"`
	RunningInstances       int                 `json:"running_instances"`
	ConfiguredMinInstances int                 `json:"configured_min_instances"`
	EffectiveMinInstances  int                 `json:"effective_min_instances"`
	PrewarmMinInstances    int                 `json:"prewarm_min_instances,omitempty"`
	IdleTimeoutSeconds     int                 `json:"idle_timeout_seconds"`
	Degraded               bool                `json:"degraded,omitempty"`
	Causes                 []DebugRunningCause `json:"causes"`
}

// DebugRunningConfig is the current configuration context shown beside the
// observed causes. Config values are returned even when no blocker is
// currently observed so a customer can distinguish scale-to-zero from a
// configured warm floor.
type DebugRunningConfig struct {
	ConfiguredMinInstances int `json:"configured_min_instances"`
	EffectiveMinInstances  int `json:"effective_min_instances"`
	PrewarmMinInstances    int `json:"prewarm_min_instances,omitempty"`
	IdleTimeoutSeconds     int `json:"idle_timeout_seconds"`
}

// DebugRunningResponse is returned by GET /v1/apps/{slug}/debug/running.
// Current is the newest scheduler observation; History contains the bounded
// recent observations that explain how the application stayed resident.
type DebugRunningResponse struct {
	AppID             string                    `json:"app_id"`
	Since             string                    `json:"since"`
	WindowStart       string                    `json:"window_start"`
	WindowEnd         string                    `json:"window_end"`
	RetentionClamped  bool                      `json:"retention_clamped"`
	Current           []DebugRunningCause       `json:"current"`
	CurrentObservedAt string                    `json:"current_observed_at,omitempty"`
	Config            DebugRunningConfig        `json:"config"`
	History           []DebugRunningObservation `json:"history"`
	HistoryTruncated  bool                      `json:"history_truncated"`
}

// DebugTelemetrySpan is the safe, bounded span drill-down returned by the
// request evidence endpoint. Attributes and status messages are intentionally
// omitted; DBStatement is a sanitized fingerprint rather than raw SQL.
type DebugTelemetrySpan struct {
	TraceID      string `json:"trace_id"`
	SpanID       string `json:"span_id"`
	ParentSpanID string `json:"parent_span_id,omitempty"`
	// ParentRemote is an internal OTLP hint. Nil means the producer did not supply it.
	ParentRemote  *bool  `json:"-"`
	Name          string `json:"name"`
	Kind          string `json:"kind"`
	StartTime     string `json:"start_time,omitempty"`
	EndTime       string `json:"end_time,omitempty"`
	DurationNanos uint64 `json:"duration_nanos"`
	Status        string `json:"status,omitempty"`
	DBStatement   string `json:"db_statement,omitempty"`
	// DependencyType and DependencyKind are allowlisted platform-owned
	// classifications. Raw span attributes never cross the debugger boundary.
	DependencyType string `json:"dependency_type,omitempty"`
	DependencyKind string `json:"dependency_kind,omitempty"`
	// DependencyName is the bounded grouping identity of an app_dependency
	// span (ADR-958): "SELECT orders", an HTTP host, an RPC method. It never
	// carries literals, paths, query strings or credentials.
	DependencyName string `json:"dependency_name,omitempty"`
	// ErrorType is the failure class of an error span ("QueryTimeout",
	// "503"), from error.type or the first recorded exception.type. Exception
	// messages and stack traces are never retained.
	ErrorType string `json:"error_type,omitempty"`
}

// DebugRequestCriticalPath is the bounded causal path reconstructed from
// retained span timing and parent links. ExclusiveMS identifies the portion
// of each span not covered by its direct child spans; it is a diagnostic
// attribution, not an additive request-latency total when spans overlap.
type DebugRequestCriticalPath struct {
	DurationMS         int64                   `json:"duration_ms"`
	Complete           bool                    `json:"complete"`
	SpanCount          int                     `json:"span_count"`
	SlowestSpanID      string                  `json:"slowest_span_id,omitempty"`
	SlowestSpanName    string                  `json:"slowest_span_name,omitempty"`
	SlowestExclusiveMS int64                   `json:"slowest_exclusive_ms,omitempty"`
	Spans              []DebugCriticalPathSpan `json:"spans"`
}

// DebugCriticalPathSpan is one redacted span on the selected causal path.
type DebugCriticalPathSpan struct {
	SpanID         string `json:"span_id"`
	ParentSpanID   string `json:"parent_span_id,omitempty"`
	Name           string `json:"name"`
	Kind           string `json:"kind"`
	DependencyType string `json:"dependency_type,omitempty"`
	DependencyKind string `json:"dependency_kind,omitempty"`
	DependencyName string `json:"dependency_name,omitempty"`
	Status         string `json:"status,omitempty"`
	StartTime      string `json:"start_time"`
	EndTime        string `json:"end_time"`
	DurationMS     int64  `json:"duration_ms"`
	ExclusiveMS    int64  `json:"exclusive_ms"`
}

// DebugRequestDependencyLatency is a bounded aggregation of retained spans
// for one request. TotalDurationMS is not a critical-path sum: child spans
// can overlap. The response remains useful for identifying the slowest
// managed binding or platform edge without exposing URLs, headers, payloads,
// or arbitrary span attributes.
type DebugRequestDependencyLatency struct {
	Type            string `json:"type"`
	Kind            string `json:"kind,omitempty"`
	Name            string `json:"name"`
	Calls           int    `json:"calls"`
	Errors          int    `json:"errors,omitempty"`
	TotalDurationMS int64  `json:"total_duration_ms"`
	MaxDurationMS   int64  `json:"max_duration_ms"`
}

// DebugDependencyLatencyItem is one bounded historical dependency aggregate.
// The full-window percentiles are accompanied by a split-window comparison so
// a customer can distinguish a consistently slow dependency from a recent
// regression without exporting raw spans.
type DebugDependencyLatencyItem struct {
	Type                   string  `json:"type"`
	Kind                   string  `json:"kind,omitempty"`
	Name                   string  `json:"name"`
	Calls                  int64   `json:"calls"`
	ErrorCalls             int64   `json:"error_calls"`
	ErrorRatePct           float64 `json:"error_rate_pct"`
	P50MS                  int64   `json:"p50_ms"`
	P95MS                  int64   `json:"p95_ms"`
	P99MS                  int64   `json:"p99_ms"`
	ExclusiveP50MS         int64   `json:"exclusive_p50_ms"`
	ExclusiveP95MS         int64   `json:"exclusive_p95_ms"`
	ExclusiveP99MS         int64   `json:"exclusive_p99_ms"`
	BaselineP95MS          int64   `json:"baseline_p95_ms,omitempty"`
	CurrentP95MS           int64   `json:"current_p95_ms,omitempty"`
	P95DeltaMS             int64   `json:"p95_delta_ms,omitempty"`
	BaselineExclusiveP95MS int64   `json:"baseline_exclusive_p95_ms,omitempty"`
	CurrentExclusiveP95MS  int64   `json:"current_exclusive_p95_ms,omitempty"`
	ExclusiveP95DeltaMS    int64   `json:"exclusive_p95_delta_ms,omitempty"`
	RegressionFactor       float64 `json:"regression_factor,omitempty"`
	Regression             bool    `json:"regression"`
	BaselineErrorRatePct   float64 `json:"baseline_error_rate_pct,omitempty"`
	CurrentErrorRatePct    float64 `json:"current_error_rate_pct,omitempty"`
	ErrorRateDeltaPct      float64 `json:"error_rate_delta_pct,omitempty"`
	// FailureRegression is the error-rate counterpart of Regression: enough
	// calls on both sides, at least 3 failed current calls, and an error rate
	// at least 5 points and 2x above baseline.
	FailureRegression bool `json:"failure_regression"`
	// TopErrorType is the most frequent span failure class, from the current
	// side when it has failures.
	TopErrorType string `json:"top_error_type,omitempty"`
	// Queries breaks a database dependency down by normalized query pattern
	// (literals, placeholders, IN lists and VALUES rows folded), at most 5,
	// regressions first. QueriesTruncated is set when more patterns were seen.
	Queries          []DebugDependencyQueryItem `json:"queries,omitempty"`
	QueriesTruncated bool                       `json:"queries_truncated,omitempty"`
}

// DebugDependencyQueryItem is one query pattern within a database
// dependency, with the same latency and failure comparison as its parent.
type DebugDependencyQueryItem struct {
	Pattern              string  `json:"pattern"`
	Calls                int64   `json:"calls"`
	ErrorCalls           int64   `json:"error_calls"`
	P95MS                int64   `json:"p95_ms"`
	BaselineP95MS        int64   `json:"baseline_p95_ms,omitempty"`
	CurrentP95MS         int64   `json:"current_p95_ms,omitempty"`
	RegressionFactor     float64 `json:"regression_factor,omitempty"`
	Regression           bool    `json:"regression"`
	BaselineErrorRatePct float64 `json:"baseline_error_rate_pct,omitempty"`
	CurrentErrorRatePct  float64 `json:"current_error_rate_pct,omitempty"`
	FailureRegression    bool    `json:"failure_regression"`
	TopErrorType         string  `json:"top_error_type,omitempty"`
}

// DebugDependencyImpactEdge is a bounded parent-to-child rollup reconstructed
// from retained redacted span links. From and To are normalized identities;
// raw span IDs and destinations never cross this surface.
type DebugDependencyImpactEdge struct {
	From                   DebugCriticalPathSegment        `json:"from"`
	To                     DebugCriticalPathSegment        `json:"to"`
	Exemplars              []DebugDependencyImpactExemplar `json:"exemplars"`
	Calls                  int64                           `json:"calls"`
	ErrorCalls             int64                           `json:"error_calls"`
	ErrorRatePct           float64                         `json:"error_rate_pct"`
	P50MS                  int64                           `json:"p50_ms"`
	P95MS                  int64                           `json:"p95_ms"`
	P99MS                  int64                           `json:"p99_ms"`
	ExclusiveP50MS         int64                           `json:"exclusive_p50_ms"`
	ExclusiveP95MS         int64                           `json:"exclusive_p95_ms"`
	ExclusiveP99MS         int64                           `json:"exclusive_p99_ms"`
	BaselineP95MS          int64                           `json:"baseline_p95_ms,omitempty"`
	CurrentP95MS           int64                           `json:"current_p95_ms,omitempty"`
	P95DeltaMS             int64                           `json:"p95_delta_ms,omitempty"`
	BaselineExclusiveP95MS int64                           `json:"baseline_exclusive_p95_ms,omitempty"`
	CurrentExclusiveP95MS  int64                           `json:"current_exclusive_p95_ms,omitempty"`
	ExclusiveP95DeltaMS    int64                           `json:"exclusive_p95_delta_ms,omitempty"`
	RegressionFactor       float64                         `json:"regression_factor,omitempty"`
	Regression             bool                            `json:"regression"`
	BaselineErrorRatePct   float64                         `json:"baseline_error_rate_pct,omitempty"`
	CurrentErrorRatePct    float64                         `json:"current_error_rate_pct,omitempty"`
	ErrorRateDeltaPct      float64                         `json:"error_rate_delta_pct,omitempty"`
}

// DebugDependencyImpactExemplar is one bounded representative request for a
// historical dependency edge. It carries only the identifiers accepted by
// the debugger request-detail surface; raw span attributes and destinations
// never cross this boundary.
type DebugDependencyImpactExemplar struct {
	RequestID  string `json:"request_id"`
	TraceID    string `json:"trace_id,omitempty"`
	Window     string `json:"window"`
	ReceivedAt string `json:"received_at"`
	DurationMS int64  `json:"duration_ms"`
	HTTPStatus int    `json:"http_status"`
	Error      bool   `json:"error"`
	Count      int64  `json:"count"`
}

// DebugDependencyLatencyResponse is the bounded historical dependency view
// returned by GET /v1/apps/{slug}/debug/dependencies. Rows are weighted by
// the request telemetry collapse count; span evidence remains sampled, so the
// response exposes the represented request count and completeness explicitly.
type DebugDependencyLatencyResponse struct {
	AppID               string                       `json:"app_id"`
	Since               string                       `json:"since"`
	WindowStart         string                       `json:"window_start"`
	WindowEnd           string                       `json:"window_end"`
	RetentionClamped    bool                         `json:"retention_clamped"`
	Complete            bool                         `json:"complete"`
	Truncated           bool                         `json:"truncated"`
	TelemetryRows       int64                        `json:"telemetry_rows"`
	RepresentedRequests int64                        `json:"represented_requests"`
	SpanSamples         int64                        `json:"span_samples"`
	Dependencies        []DebugDependencyLatencyItem `json:"dependencies"`
	Edges               []DebugDependencyImpactEdge  `json:"edges"`
	// DeploymentComparison compares the newest deployment observed in the
	// window with the deployment before it. Absent when fewer than two
	// deployments have retained spans.
	DeploymentComparison *DebugDependencyDeploymentComparison `json:"deployment_comparison,omitempty"`
}

// DebugDependencyDeploymentComparison splits dependency latency by deployment
// instead of by time (ADR-958 §5). In each item the Baseline* fields describe
// the previous deployment and the Current* fields the compared deployment;
// Regression uses the same thresholds as the time-split history. Items are
// regressions first, then by current p95.
type DebugDependencyDeploymentComparison struct {
	CurrentDeploymentID   string                       `json:"current_deployment_id"`
	CurrentDeploymentTag  string                       `json:"current_deployment_tag,omitempty"`
	CurrentCommitSHA      string                       `json:"current_commit_sha,omitempty"`
	PreviousDeploymentID  string                       `json:"previous_deployment_id"`
	PreviousDeploymentTag string                       `json:"previous_deployment_tag,omitempty"`
	PreviousCommitSHA     string                       `json:"previous_commit_sha,omitempty"`
	Route                 string                       `json:"route,omitempty"`
	Dependencies          []DebugDependencyLatencyItem `json:"dependencies"`
	Truncated             bool                         `json:"truncated"`
}

// DebugCriticalPathSegment is one redacted span identity in a historical
// critical-path signature. It intentionally contains no destinations,
// attributes, request data, or credentials.
type DebugCriticalPathSegment struct {
	Type string `json:"type"`
	Kind string `json:"kind,omitempty"`
	Name string `json:"name"`
}

// DebugCriticalPathExemplar is one bounded representative request for a
// historical critical path. RequestID is either the retained public trace ID
// or the internal telemetry-row ID, both of which are accepted by the debug
// request endpoint. Only redacted path attribution is exposed.
type DebugCriticalPathExemplar struct {
	RequestID                  string                    `json:"request_id"`
	TraceID                    string                    `json:"trace_id,omitempty"`
	Window                     string                    `json:"window"`
	ReceivedAt                 string                    `json:"received_at"`
	DurationMS                 int64                     `json:"duration_ms"`
	HTTPStatus                 int                       `json:"http_status"`
	Error                      bool                      `json:"error"`
	Count                      int64                     `json:"count"`
	DominantSegment            *DebugCriticalPathSegment `json:"dominant_segment,omitempty"`
	DominantSegmentExclusiveMS int64                     `json:"dominant_segment_exclusive_ms,omitempty"`
}

// DebugCriticalPathHistoryItem is one bounded historical critical-path
// aggregate. Durations are weighted by collapsed request-row counts and the
// split-window fields expose a recent regression without exporting spans.
type DebugCriticalPathHistoryItem struct {
	Signature                  string                      `json:"signature"`
	Segments                   []DebugCriticalPathSegment  `json:"segments"`
	DominantSegment            *DebugCriticalPathSegment   `json:"dominant_segment,omitempty"`
	DominantSegmentExclusiveMS int64                       `json:"dominant_segment_exclusive_ms,omitempty"`
	Exemplars                  []DebugCriticalPathExemplar `json:"exemplars"`
	Calls                      int64                       `json:"calls"`
	ErrorCalls                 int64                       `json:"error_calls"`
	ErrorRatePct               float64                     `json:"error_rate_pct"`
	P50MS                      int64                       `json:"p50_ms"`
	P95MS                      int64                       `json:"p95_ms"`
	P99MS                      int64                       `json:"p99_ms"`
	BaselineCalls              int64                       `json:"baseline_calls"`
	CurrentCalls               int64                       `json:"current_calls"`
	BaselineP95MS              int64                       `json:"baseline_p95_ms"`
	CurrentP95MS               int64                       `json:"current_p95_ms"`
	P95DeltaMS                 int64                       `json:"p95_delta_ms"`
	RegressionFactor           float64                     `json:"regression_factor"`
	Regression                 bool                        `json:"regression"`
	BaselineErrorRatePct       float64                     `json:"baseline_error_rate_pct"`
	CurrentErrorRatePct        float64                     `json:"current_error_rate_pct"`
	ErrorRateDeltaPct          float64                     `json:"error_rate_delta_pct"`
}

// DebugCriticalPathHistoryResponse is the bounded historical critical-path
// view returned by GET /v1/apps/{slug}/debug/critical-paths.
type DebugCriticalPathHistoryResponse struct {
	AppID               string                         `json:"app_id"`
	Since               string                         `json:"since"`
	WindowStart         string                         `json:"window_start"`
	WindowEnd           string                         `json:"window_end"`
	RetentionClamped    bool                           `json:"retention_clamped"`
	Complete            bool                           `json:"complete"`
	Truncated           bool                           `json:"truncated"`
	TelemetryRows       int64                          `json:"telemetry_rows"`
	RepresentedRequests int64                          `json:"represented_requests"`
	PathSamples         int64                          `json:"path_samples"`
	CriticalPaths       []DebugCriticalPathHistoryItem `json:"critical_paths"`
}

// DebugEvidenceExplanation is a bounded root-cause synthesis for a request's
// evidence. The synthesis is generated only from the already-redacted
// debugger envelope; it never receives request bodies, headers, raw logs, or
// raw span attributes.
type DebugEvidenceExplanation struct {
	Status          string                        `json:"status"`
	Headline        string                        `json:"headline"`
	Diagnosis       string                        `json:"diagnosis,omitempty"`
	Confidence      string                        `json:"confidence,omitempty"`
	PrimarySpan     *DebugTelemetrySpan           `json:"primary_span,omitempty"`
	Findings        []DebugEvidenceFinding        `json:"findings,omitempty"`
	Recommendations []DebugEvidenceRecommendation `json:"recommendations,omitempty"`
	EvidenceRefs    []DebugEvidenceRef            `json:"evidence_refs,omitempty"`
	GeneratedBy     string                        `json:"generated_by,omitempty"`
}

// DebugEvidenceFinding is one bounded, evidence-backed observation in a
// debugger synthesis. EvidenceRefs contains stable labels such as "request",
// "guest", "correlation:queue", "regression", or "span:0"; it never embeds
// raw telemetry payloads.
type DebugEvidenceFinding struct {
	Code         string   `json:"code"`
	Title        string   `json:"title"`
	Detail       string   `json:"detail"`
	Confidence   string   `json:"confidence"`
	EvidenceRefs []string `json:"evidence_refs,omitempty"`
}

// DebugEvidenceRecommendation is a safe next action for an operator. Action
// and Detail are intentionally closed, short strings so a future prose model
// cannot turn this surface into an instruction-injection channel.
type DebugEvidenceRecommendation struct {
	Action string `json:"action"`
	Detail string `json:"detail"`
}

// DebugEvidenceRef identifies the bounded debugger signal supporting a
// synthesis. Value is an opaque local label, never a raw customer value.
type DebugEvidenceRef struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
	Value string `json:"value"`
}

// DebugTimelineEvent is one deterministic causal marker for a request. Wake
// events are reduced to their kind and a bounded summary; raw event payloads
// and request bodies never cross this surface.
type DebugTimelineEvent struct {
	At          string `json:"at"`
	Phase       string `json:"phase"`
	Kind        string `json:"kind"`
	Actor       string `json:"actor,omitempty"`
	Summary     string `json:"summary"`
	DurationMS  int64  `json:"duration_ms,omitempty"`
	Status      int    `json:"status,omitempty"`
	Approximate bool   `json:"approximate,omitempty"`
}

// DebugRequestCorrelation is the stable stage view for one request. It keeps
// the customer-facing investigation narrative separate from the raw event
// timeline: every stage is present, even when its signal is unavailable, so a
// missing phase is explicit rather than silently inferred.
type DebugRequestCorrelation struct {
	Stages   []DebugRequestCorrelationStage `json:"stages"`
	Complete bool                           `json:"complete"`
}

// DebugRequestCorrelationStage is one bounded edge-to-billing stage. Status
// is one of observed, partial, missing, or not_applicable. StartedAt,
// CompletedAt, and DurationMS are populated only when the retained signals
// support that measurement; no payload, credentials, or raw span attributes
// are included.
type DebugRequestCorrelationStage struct {
	Phase         string `json:"phase"`
	Status        string `json:"status"`
	StartedAt     string `json:"started_at,omitempty"`
	CompletedAt   string `json:"completed_at,omitempty"`
	DurationMS    int64  `json:"duration_ms,omitempty"`
	EvidenceCount int    `json:"evidence_count,omitempty"`
	Reason        string `json:"reason,omitempty"`
	Approximate   bool   `json:"approximate,omitempty"`
}

// DebugRequestEvidenceResponse combines request metadata, bounded span
// evidence, a matching active regression observation, and a deterministic
// explanation for GET /v1/apps/{slug}/debug/requests/{req_id}/evidence.
type DebugRequestEvidenceResponse struct {
	Request                    DebugTelemetryRequestItem       `json:"request"`
	Regression                 *DebugRegressionItem            `json:"regression,omitempty"`
	Timeline                   []DebugTimelineEvent            `json:"timeline"`
	Correlation                DebugRequestCorrelation         `json:"correlation"`
	CriticalPath               *DebugRequestCriticalPath       `json:"critical_path,omitempty"`
	DependencyLatency          []DebugRequestDependencyLatency `json:"dependency_latency"`
	DependencyLatencyTruncated bool                            `json:"dependency_latency_truncated"`
	// DependencyComparison compares this route's dependencies on the request's
	// deployment with the previous deployment (ADR-958 §5); absent without a
	// prior deployment that has retained spans.
	DependencyComparison *DebugDependencyDeploymentComparison `json:"dependency_comparison,omitempty"`
	Spans                []DebugTelemetrySpan                 `json:"spans"`
	SpansTruncated       bool                                 `json:"spans_truncated"`
	// Logs are the lines the request emitted, matched by its trace ID, in
	// chronological order; at most 20, the request's last lines when it
	// logged more (LogsTruncated).
	Logs          []DebugEvidenceLogLine   `json:"logs"`
	LogsTruncated bool                     `json:"logs_truncated"`
	Explanation   DebugEvidenceExplanation `json:"explanation"`
	GeneratedAt   string                   `json:"generated_at"`
}

// DebugEvidenceLogLine is one log line attached to request evidence. The
// message is bounded to 512 bytes; structured log fields are not included.
type DebugEvidenceLogLine struct {
	OccurredAt string `json:"occurred_at"`
	Source     string `json:"source"`
	Level      string `json:"level,omitempty"`
	Stream     string `json:"stream,omitempty"`
	Message    string `json:"message"`
}

// RequestAnalyticsRoute is one aggregated route/method row returned by
// GET /v1/apps/{slug}/analytics. Counts include the request_telemetry row's
// collapsed count, while latency percentiles are weighted by that count.
type RequestAnalyticsRoute struct {
	Route         string  `json:"route"`
	Method        string  `json:"method"`
	Requests      int64   `json:"requests"`
	ErrorRequests int64   `json:"error_requests"`
	ErrorRatePct  float64 `json:"error_rate_pct"`
	ColdBoots     int64   `json:"cold_boots"`
	P50MS         int     `json:"p50_ms"`
	P95MS         int     `json:"p95_ms"`
	P99MS         int     `json:"p99_ms"`
	// ColdRequestP95MS is the p95 gateway-observed request duration for
	// requests that woke a cold instance. It includes app handling time; it
	// is not an isolated VM wake-phase duration.
	ColdRequestP95MS *int `json:"cold_request_p95_ms,omitempty"`
	// WakeBootP95MS is p95 from schedd's boot_started event to
	// boot_completed (instance RUNNING) for correlated route wakes.
	WakeBootP95MS *int `json:"wake_boot_p95_ms,omitempty"`
	// GuestExecution percentiles are present only where the platform-owned
	// runtime runner emitted execution-duration evidence. This is wall time,
	// not CPU time, and is not available for arbitrary HTTP containers.
	GuestExecutionP50MS *int `json:"guest_execution_p50_ms,omitempty"`
	GuestExecutionP95MS *int `json:"guest_execution_p95_ms,omitempty"`
	// GuestCPUAvgMS and GuestCPUP95MS are measured child-process CPU time
	// for Linux one-shot runtime invocations. The measurement includes runtime
	// startup; it is not available for persistent workers or arbitrary HTTP
	// containers. RSS is the maximum rounded/bucketed process high-water mark.
	GuestCPUAvgMS     *int `json:"guest_cpu_avg_ms,omitempty"`
	GuestCPUP95MS     *int `json:"guest_cpu_p95_ms,omitempty"`
	GuestPeakRSSMaxMB *int `json:"guest_peak_rss_max_mb,omitempty"`
	// DependencySamples counts classified dependency spans retained in the
	// bounded trace evidence window; it is a sample count, not total calls.
	DependencySamples  int64                        `json:"dependency_samples,omitempty"`
	DependencyRequests int64                        `json:"dependency_requests,omitempty"`
	Dependencies       []RequestAnalyticsDependency `json:"dependencies,omitempty"`
	// DeploymentObservations is a bounded top-five split of this route's
	// requests and estimated compute value by immutable deployment. CPU
	// comparisons are route-local, advisory, and only populated when the
	// supported runtime supplied enough measurements.
	DeploymentObservations []RequestAnalyticsRouteDeploymentObservation `json:"deployment_observations,omitempty"`
	// OtherDeploymentRequests and its estimate fold revisions outside this
	// route's top-five deployment list into one bounded bucket.
	OtherDeploymentRequests                       int64 `json:"other_deployment_requests,omitempty"`
	OtherDeploymentEstimatedComputeCostMillicents int64 `json:"other_deployment_estimated_compute_cost_millicents,omitempty"`
	// EstimatedComputeCostMillicents allocates this app's estimated raw
	// RAM-hour value to the route by its share of observed request time
	// (ADR-743), falling back to request share when no timing exists. It is
	// an estimate at the current compute overage rate, not an invoice line.
	EstimatedComputeCostMillicents int64   `json:"estimated_compute_cost_millicents,omitempty"`
	RequestSharePct                float64 `json:"request_share_pct,omitempty"`
	// RequestTimeMS is the route's total gateway-observed request time in the
	// window; RequestTimeSharePct is its share of the app's total.
	RequestTimeMS       int64   `json:"request_time_ms,omitempty"`
	RequestTimeSharePct float64 `json:"request_time_share_pct,omitempty"`
}

// RequestAnalyticsRouteDeploymentObservation is one route's request-share
// allocation and measured guest CPU for an immutable deployment. CPU changes
// compare only the same route/method across unambiguously ordered revisions.
type RequestAnalyticsRouteDeploymentObservation struct {
	DeploymentID                   string   `json:"deployment_id"`
	CommitSHA                      string   `json:"commit_sha,omitempty"`
	DeploymentTag                  string   `json:"deployment_tag,omitempty"`
	DeploymentCreatedAt            string   `json:"deployment_created_at,omitempty"`
	Requests                       int64    `json:"requests"`
	RequestSharePct                float64  `json:"request_share_pct"`
	EstimatedComputeCostMillicents int64    `json:"estimated_compute_cost_millicents"`
	GuestCPUAvgMS                  *int     `json:"guest_cpu_avg_ms,omitempty"`
	GuestCPUMeasuredRequests       int64    `json:"guest_cpu_measured_requests"`
	GuestCPUChangePct              *float64 `json:"guest_cpu_change_pct,omitempty"`
	GuestCPUComparedTo             string   `json:"guest_cpu_compared_to,omitempty"`
	GuestCPURegression             bool     `json:"guest_cpu_regression"`
}

// RequestAnalyticsDependency is a route-scoped aggregate of classified,
// retained dependency span evidence. Percentiles are weighted by the
// collapsed request row count and should be read as sampled estimates;
// deployment observations expose comparable per-revision samples.
type RequestAnalyticsDependency struct {
	Type                   string                                            `json:"type"`
	Kind                   string                                            `json:"kind,omitempty"`
	Name                   string                                            `json:"name"`
	Samples                int64                                             `json:"samples"`
	Calls                  int64                                             `json:"calls"`
	ErrorCalls             int64                                             `json:"error_calls"`
	ErrorRatePct           float64                                           `json:"error_rate_pct"`
	P50MS                  int64                                             `json:"p50_ms"`
	P95MS                  int64                                             `json:"p95_ms"`
	P99MS                  int64                                             `json:"p99_ms"`
	ExclusiveP95MS         int64                                             `json:"exclusive_p95_ms"`
	DeploymentObservations []RequestAnalyticsDependencyDeploymentObservation `json:"deployment_observations,omitempty"`
}

// RequestAnalyticsDependencyDeploymentObservation is one dependency's
// sampled evidence for a route under a single immutable deployment. Regression
// comparisons are advisory and are omitted when deployment ordering is
// ambiguous or either side has fewer than the minimum retained span observations.
type RequestAnalyticsDependencyDeploymentObservation struct {
	DeploymentID        string   `json:"deployment_id"`
	CommitSHA           string   `json:"commit_sha,omitempty"`
	DeploymentTag       string   `json:"deployment_tag,omitempty"`
	DeploymentCreatedAt string   `json:"deployment_created_at,omitempty"`
	Samples             int64    `json:"samples"`
	Calls               int64    `json:"calls"`
	ErrorCalls          int64    `json:"error_calls"`
	ErrorRatePct        float64  `json:"error_rate_pct"`
	P50MS               int64    `json:"p50_ms"`
	P95MS               int64    `json:"p95_ms"`
	P99MS               int64    `json:"p99_ms"`
	ExclusiveP95MS      int64    `json:"exclusive_p95_ms"`
	P95ChangePct        *float64 `json:"p95_change_pct,omitempty"`
	ErrorRateChangePct  *float64 `json:"error_rate_change_pct,omitempty"`
	ComparedTo          string   `json:"compared_to,omitempty"`
	Regression          bool     `json:"regression"`
}

// RequestAnalyticsComputeCost describes the estimated compute value used by
// route cost allocation. Raw RAM-hours are valued at the current overage rate;
// account-level included allowances and egress are deliberately excluded.
// Allocations use request_telemetry counts for the same analytics window.
type RequestAnalyticsComputeCost struct {
	EstimatedMillicents       int64   `json:"estimated_millicents"`
	AllocatedMillicents       int64   `json:"allocated_millicents"`
	UnallocatedMillicents     int64   `json:"unallocated_millicents"`
	OtherRouteMillicents      int64   `json:"other_route_millicents"`
	OtherRouteRequests        int64   `json:"other_route_requests"`
	OtherRouteRequestSharePct float64 `json:"other_route_request_share_pct"`
	RateMillicentsPerGBHour   int64   `json:"rate_millicents_per_gb_hour"`
	Currency                  string  `json:"currency"`
	AllocationMethod          string  `json:"allocation_method"`
	Basis                     string  `json:"basis"`
	RequestCount              int64   `json:"request_count"`
}

// RequestAnalyticsDeploymentCost is the estimated share of this app's compute
// value attributed to one immutable deployment by its observed request share,
// with optional measured CPU/request comparison data.
type RequestAnalyticsDeploymentCost struct {
	DeploymentID                   string   `json:"deployment_id"`
	CommitSHA                      string   `json:"commit_sha,omitempty"`
	DeploymentTag                  string   `json:"deployment_tag,omitempty"`
	DeploymentCreatedAt            string   `json:"deployment_created_at,omitempty"`
	Requests                       int64    `json:"requests"`
	RequestSharePct                float64  `json:"request_share_pct"`
	EstimatedComputeCostMillicents int64    `json:"estimated_compute_cost_millicents"`
	GuestCPUAvgMS                  *int     `json:"guest_cpu_avg_ms,omitempty"`
	GuestCPUMeasuredRequests       int64    `json:"guest_cpu_measured_requests"`
	GuestCPUChangePct              *float64 `json:"guest_cpu_change_pct,omitempty"`
	GuestCPUComparedTo             string   `json:"guest_cpu_compared_to,omitempty"`
	GuestCPURegression             bool     `json:"guest_cpu_regression"`
}

// RequestAnalyticsDeploymentCostBreakdown is the bounded deployment split of
// this app's estimated raw compute value for one analytics window.
type RequestAnalyticsDeploymentCostBreakdown struct {
	EstimatedMillicents   int64                            `json:"estimated_millicents"`
	AllocatedMillicents   int64                            `json:"allocated_millicents"`
	UnallocatedMillicents int64                            `json:"unallocated_millicents"`
	OtherMillicents       int64                            `json:"other_millicents"`
	OtherRequests         int64                            `json:"other_requests"`
	OtherRequestSharePct  float64                          `json:"other_request_share_pct"`
	RequestCount          int64                            `json:"request_count"`
	Deployments           []RequestAnalyticsDeploymentCost `json:"deployments"`
}

// RequestAnalyticsGroup is one top-N aggregate for the selected analytics
// dimension. Value is a route for group_by=route, an ISO country, hostname,
// normalized user-agent family, status code, or stable API consumer UUID for
// the other groupings. Consumer-scoped results use __anonymous__ for requests
// without a consumer identity and __other__ for groups outside the top-N.
type RequestAnalyticsGroup struct {
	Value               string  `json:"value"`
	Method              string  `json:"method,omitempty"`
	Requests            int64   `json:"requests"`
	ErrorRequests       int64   `json:"error_requests"`
	ErrorRatePct        float64 `json:"error_rate_pct"`
	ColdBoots           int64   `json:"cold_boots"`
	P50MS               int     `json:"p50_ms"`
	P95MS               int     `json:"p95_ms"`
	P99MS               int     `json:"p99_ms"`
	ColdRequestP95MS    *int    `json:"cold_request_p95_ms,omitempty"`
	WakeBootP95MS       *int    `json:"wake_boot_p95_ms,omitempty"`
	GuestExecutionP50MS *int    `json:"guest_execution_p50_ms,omitempty"`
	GuestExecutionP95MS *int    `json:"guest_execution_p95_ms,omitempty"`
	GuestCPUAvgMS       *int    `json:"guest_cpu_avg_ms,omitempty"`
	GuestCPUP95MS       *int    `json:"guest_cpu_p95_ms,omitempty"`
	GuestPeakRSSMaxMB   *int    `json:"guest_peak_rss_max_mb,omitempty"`
	// Previous is the group in the previous window, with ?compare=previous.
	// Nil when that is unknown: the group was not among the previous
	// window's top groups and the rest were folded into __other__.
	Previous *RequestAnalyticsGroupPrevious `json:"previous,omitempty"`
}

// RequestAnalyticsGroupPrevious is one group's counts in the previous window.
type RequestAnalyticsGroupPrevious struct {
	Requests      int64   `json:"requests"`
	ErrorRequests int64   `json:"error_requests"`
	ErrorRatePct  float64 `json:"error_rate_pct"`
	P95MS         int     `json:"p95_ms"`
}

// RequestAnalyticsPreviousPeriod is the window of the same length just
// before the analytics window, for ?compare=previous. Its edges may widen
// to whole hours past the minute tier's horizon.
type RequestAnalyticsPreviousPeriod struct {
	From          string  `json:"from"`
	Until         string  `json:"until"`
	Requests      int64   `json:"requests"`
	ErrorRequests int64   `json:"error_requests"`
	ErrorRatePct  float64 `json:"error_rate_pct"`
	ColdBoots     int64   `json:"cold_boots"`
	P50MS         int     `json:"p50_ms"`
	P95MS         int     `json:"p95_ms"`
	P99MS         int     `json:"p99_ms"`
	// UnlistedRequests is this window's own count, as in
	// RequestAnalyticsResponse.
	UnlistedRequests int64 `json:"unlisted_requests,omitempty"`
}

// RequestAnalyticsResponse is the bounded historical request analytics
// envelope for one app. Since/Until are the effective half-open window; a
// longer requested since value is represented by WindowClamped=true.
type RequestAnalyticsResponse struct {
	// Omitted names optional enrichments unavailable within their query budget.
	Omitted       []string `json:"omitted,omitempty"`
	Slug          string   `json:"slug"`
	Since         string   `json:"since"`
	From          string   `json:"from"`
	Until         string   `json:"until"`
	WindowClamped bool     `json:"window_clamped"`
	Requests      int64    `json:"requests"`
	ErrorRequests int64    `json:"error_requests"`
	ErrorRatePct  float64  `json:"error_rate_pct"`
	ColdBoots     int64    `json:"cold_boots"`
	P50MS         int      `json:"p50_ms"`
	P95MS         int      `json:"p95_ms"`
	P99MS         int      `json:"p99_ms"`
	GroupBy       string   `json:"group_by"`
	// Status echoes the ?status filter (a code or a class, 404 or 4xx);
	// empty when the answer covers every status.
	Status string `json:"status,omitempty"`
	// Country and ConsumerID echo the ?country and ?consumer_id filters.
	// UnlistedRequests, with one of them, counts the window's requests whose
	// country or consumer was not kept because its minute had more values
	// than the rollups store: the filtered count can be short by up to that.
	Country          string `json:"country,omitempty"`
	ConsumerID       string `json:"consumer_id,omitempty"`
	UnlistedRequests int64  `json:"unlisted_requests,omitempty"`
	// Previous is the previous window's totals, with ?compare=previous.
	// Absent, and previous_period in Omitted, when that window is past the
	// plan's retention or the rollups do not cover it.
	Previous              *RequestAnalyticsPreviousPeriod          `json:"previous,omitempty"`
	Groups                []RequestAnalyticsGroup                  `json:"groups"`
	GroupsLimit           int                                      `json:"groups_limit"`
	GroupsTruncated       bool                                     `json:"groups_truncated"`
	Routes                []RequestAnalyticsRoute                  `json:"routes"`
	RoutesLimit           int                                      `json:"routes_limit"`
	RoutesTruncated       bool                                     `json:"routes_truncated"`
	DependenciesTruncated bool                                     `json:"dependencies_truncated"`
	ComputeCost           *RequestAnalyticsComputeCost             `json:"compute_cost,omitempty"`
	DeploymentCosts       *RequestAnalyticsDeploymentCostBreakdown `json:"deployment_costs,omitempty"`
	AsOf                  string                                   `json:"as_of"`
	// TelemetryComplete says whether every gateway delivered the window's
	// request telemetry, judged up to RequestAnalyticsSettleLag before as_of
	// (the newest minutes are still arriving); nil when it was not judged.
	// TelemetryGaps names each reason requests may be missing.
	TelemetryComplete *bool    `json:"telemetry_complete,omitempty"`
	TelemetryGaps     []string `json:"telemetry_gaps,omitempty"`
	// SampledMeasures says whether the detail only raw sampled rows carry
	// (group CPU and latency of sampled rows, per-deployment costs and
	// per-route deployment splits) is in this response: "included", or
	// "omitted" when reading it failed or ran past its time budget. Counts
	// and percentiles never depend on it.
	SampledMeasures string `json:"sampled_measures,omitempty"`
}

// RequestAnalyticsSampledMeasures* are the RequestAnalyticsResponse
// sampled_measures values.
const (
	RequestAnalyticsSampledMeasuresIncluded = "included"
	RequestAnalyticsSampledMeasuresOmitted  = "omitted"
)

// RequestAnalyticsTimeseriesPoint is one UTC-aligned hourly bucket returned
// by GET /v1/apps/{slug}/analytics/timeseries. Counts include collapsed
// request-telemetry row weights, and latency percentiles use the same weights.
type RequestAnalyticsTimeseriesPoint struct {
	Start         string  `json:"start"`
	Requests      int64   `json:"requests"`
	ErrorRequests int64   `json:"error_requests"`
	ErrorRatePct  float64 `json:"error_rate_pct"`
	ColdBoots     int64   `json:"cold_boots"`
	P50MS         int     `json:"p50_ms"`
	P95MS         int     `json:"p95_ms"`
	P99MS         int     `json:"p99_ms"`
}

// RequestAnalyticsWindowTotals folds the exact route's full window, including
// weighted latency percentiles computed over the combined request population.
type RequestAnalyticsWindowTotals struct {
	Requests      int64   `json:"requests"`
	ErrorRequests int64   `json:"error_requests"`
	ErrorRatePct  float64 `json:"error_rate_pct"`
	ColdBoots     int64   `json:"cold_boots"`
	P50MS         int     `json:"p50_ms"`
	P95MS         int     `json:"p95_ms"`
	P99MS         int     `json:"p99_ms"`
}

// RequestAnalyticsTimeseriesSeries is one zero-filled hourly series for a
// selected top-N analytics group.
type RequestAnalyticsTimeseriesSeries struct {
	Value  string                            `json:"value"`
	Method string                            `json:"method,omitempty"`
	Points []RequestAnalyticsTimeseriesPoint `json:"points"`
}

// RequestExecutionCohort summarizes retained requests with the same wake
// evidence. ObservedWakes counts distinct wake IDs in that cohort and window.
type RequestExecutionCohort struct {
	Path           string                  `json:"path"`
	Requests       int64                   `json:"requests"`
	OverBudget     int64                   `json:"over_budget"`
	P95MS          int                     `json:"p95_ms"`
	P95WakeWaitMS  *int                    `json:"p95_wake_wait_ms,omitempty"`
	ObservedWakes  int64                   `json:"observed_wakes"`
	ExampleWakeID  string                  `json:"example_wake_id,omitempty"`
	WakeWait       *RequestExecutionTiming `json:"wake_wait,omitempty"`
	GuestExecution *RequestExecutionTiming `json:"guest_execution,omitempty"`
}

// RequestExecutionTiming includes only retained requests with a recorded
// measurement. The example is a retained row nearest its weighted p95.
type RequestExecutionTiming struct {
	P95MS            int    `json:"p95_ms"`
	MeasuredRequests int64  `json:"measured_requests"`
	ExampleRequestID string `json:"example_request_id"`
}

// RequestExecutionPathsResponse describes the retained sample used for the cohorts.
type RequestExecutionPathsResponse struct {
	From              string                   `json:"from"`
	Until             string                   `json:"until"`
	DeploymentID      string                   `json:"deployment_id,omitempty"`
	WindowClamped     bool                     `json:"window_clamped"`
	BudgetMS          int                      `json:"budget_ms"`
	Truncated         bool                     `json:"truncated"`
	Cohorts           []RequestExecutionCohort `json:"cohorts"`
	TelemetryComplete *bool                    `json:"telemetry_complete,omitempty"`
	TelemetryGaps     []string                 `json:"telemetry_gaps,omitempty"`
	MatchedMinutes    []time.Time              `json:"matched_minutes,omitempty"`
}

// RequestAnalyticsTimeseriesResponse is the zero-filled hourly series used
// for customer-facing request analytics charts. The effective window is
// bounded by the account's telemetry retention.
type RequestAnalyticsTimeseriesResponse struct {
	Slug    string `json:"slug"`
	Route   string `json:"route,omitempty"`
	Method  string `json:"method,omitempty"`
	GroupBy string `json:"group_by,omitempty"`
	// Status, Country, ConsumerID and UnlistedRequests match
	// RequestAnalyticsResponse.
	Status           string `json:"status,omitempty"`
	Country          string `json:"country,omitempty"`
	ConsumerID       string `json:"consumer_id,omitempty"`
	UnlistedRequests int64  `json:"unlisted_requests,omitempty"`

	Since         string                             `json:"since"`
	From          string                             `json:"from"`
	Until         string                             `json:"until"`
	WindowClamped bool                               `json:"window_clamped"`
	Bucket        string                             `json:"bucket"`
	Points        []RequestAnalyticsTimeseriesPoint  `json:"points"`
	WindowTotals  *RequestAnalyticsWindowTotals      `json:"window_totals,omitempty"`
	Series        []RequestAnalyticsTimeseriesSeries `json:"series,omitempty"`
	AsOf          string                             `json:"as_of"`
	// TelemetryComplete and TelemetryGaps match RequestAnalyticsResponse.
	TelemetryComplete *bool    `json:"telemetry_complete,omitempty"`
	TelemetryGaps     []string `json:"telemetry_gaps,omitempty"`
}

// DebugRegressionItem is one row of debug_regression_observations
// (ADR-127 / PR-B) returned by GET /v1/apps/{slug}/debug/regressions.
// Factor is a NUMERIC(5,2) so the wire serialises as a JSON
// number with up to 2 decimal places (1.20, 1.05, 2.43).
type DebugRegressionItem struct {
	DeploymentID    string `json:"deployment_id"`
	Route           string `json:"route"`
	P95MS           int    `json:"p95_ms"`
	P95BaseMS       int    `json:"p95_base_ms"`
	AffectedCount   int    `json:"affected_count"`
	Factor          string `json:"regression_factor"`
	FirstDetectedAt string `json:"first_detected_at"`
	LastDetectedAt  string `json:"last_detected_at"`
	State           string `json:"state"`
	AcknowledgedAt  string `json:"acknowledged_at,omitempty"`
	DismissedUntil  string `json:"dismissed_until,omitempty"`
	ResolvedAt      string `json:"resolved_at,omitempty"`
	// SuspectedDependency is the dependency whose p95 regressed most between
	// the previous and this deployment on the route (ADR-958 §5); absent when
	// no dependency regressed or no spans were retained.
	SuspectedDependency *DebugSuspectedDependency `json:"suspected_dependency,omitempty"`
	// Kind is which signal regressed: "latency" (p95, the original
	// detector), "errors" (the share of HTTP 5xx responses rose) or
	// "latency_and_errors". For an errors-only observation AffectedCount is
	// the number of failed requests and Factor is at least 1.00.
	Kind             string  `json:"kind"`
	ErrorRatePct     float64 `json:"error_rate_pct,omitempty"`
	ErrorRateBasePct float64 `json:"error_rate_base_pct,omitempty"`
	ErrorCount       int     `json:"error_count,omitempty"`
}

// DebugSuspectedDependency is a bounded, redacted dependency identity with
// its p95 on the previous (base) and the regressed deployment. The same JSON
// object is stored on the observation and sent in regression webhooks.
type DebugSuspectedDependency struct {
	Type             string  `json:"type"`
	Kind             string  `json:"kind,omitempty"`
	Name             string  `json:"name"`
	P95BaseMS        int64   `json:"p95_base_ms"`
	P95MS            int64   `json:"p95_ms"`
	RegressionFactor float64 `json:"regression_factor"`
	// Reason is "latency" when the dependency's p95 regressed and "failures"
	// when it started failing more often. Empty on suspects stored before
	// failure attribution, which were all latency suspects.
	Reason               string  `json:"reason,omitempty"`
	BaselineErrorRatePct float64 `json:"baseline_error_rate_pct,omitempty"`
	ErrorRatePct         float64 `json:"error_rate_pct,omitempty"`
	ErrorType            string  `json:"error_type,omitempty"`
	// Query is the normalized pattern of the database query that regressed
	// within the dependency, when one did.
	Query string `json:"query,omitempty"`
}

// DebugRegressionsResponse is the wire envelope for the debug
// regressions endpoint. `Since` echoes the effective window
// applied (after the plan's DebugTelemetryRetentionDays clamp).
type DebugRegressionsResponse struct {
	Since       string                `json:"since"`
	Regressions []DebugRegressionItem `json:"regressions"`
}

// DebugRegressionReview is an exact workflow observation, including hidden
// dismissed/resolved rows. Version changes on every database update or insert.
// It contains no raw dependency, request, SQL or application evidence.
type DebugRegressionReview struct {
	AppID           string `json:"app_id"`
	DeploymentID    string `json:"deployment_id"`
	Route           string `json:"route"`
	Version         string `json:"version"`
	State           string `json:"state"`
	FirstDetectedAt string `json:"first_detected_at"`
	LastDetectedAt  string `json:"last_detected_at"`
	AcknowledgedAt  string `json:"acknowledged_at,omitempty"`
	DismissedUntil  string `json:"dismissed_until,omitempty"`
	ResolvedAt      string `json:"resolved_at,omitempty"`
}

// DebugRegressionActionRequest is the body for PATCH
// /v1/apps/{slug}/debug/regressions. Actions change only the debugger's
// workflow state; they never alter traffic or deployment state.
type DebugRegressionActionRequest struct {
	DeploymentID   string `json:"deployment_id"`
	Route          string `json:"route"`
	Action         string `json:"action"`
	DismissedUntil string `json:"dismissed_until,omitempty"`
}

// GuardedDebugRegressionActionRequest is required by the dedicated checked
// action endpoint. Older API nodes cannot accept that endpoint unguarded.
type GuardedDebugRegressionActionRequest struct {
	DeploymentID    string `json:"deployment_id"`
	Route           string `json:"route"`
	Action          string `json:"action"`
	DismissedUntil  string `json:"dismissed_until,omitempty"`
	ExpectedAppID   string `json:"expected_app_id"`
	ExpectedVersion string `json:"expected_version"`
	Reason          string `json:"reason"`
}

// DebugRegressionActionResponse returns the updated observation so API,
// CLI, dashboard, and event consumers share one post-action representation.
type DebugRegressionActionResponse struct {
	Review     *DebugRegressionReview `json:"review,omitempty"`
	Regression DebugRegressionItem    `json:"regression"`
}

// AllowedDebugRegressionActions is the closed workflow vocabulary for a
// regression observation. "reopen" maps back to the active state.
var AllowedDebugRegressionActions = []string{"acknowledge", "dismiss", "resolve", "reopen"}

func AllowedDebugRegressionAction(action string) bool {
	for _, allowed := range AllowedDebugRegressionActions {
		if action == allowed {
			return true
		}
	}
	return false
}

// DebugCompareRequest is the body shape for POST /v1/apps/{slug}
// /debug/compare (ADR-127 / PR-B). Source and mirror are
// deployment_ids; route is optional (empty = all routes); since
// and until constrain the window.
type DebugCompareRequest struct {
	Source         string                           `json:"source"`
	Mirror         string                           `json:"mirror"`
	Route          string                           `json:"route,omitempty"`
	Since          string                           `json:"since,omitempty"` // duration string ("3h", "7d")
	Until          string                           `json:"until,omitempty"` // RFC3339 or empty for the settled telemetry cutoff
	BeforeAfter    *DebugCompareBeforeAfterRequest  `json:"before_after,omitempty"`
	RolloutStage   *DebugCompareRolloutStageRequest `json:"rollout_stage,omitempty"`
	Windows        *DebugCompareSavedWindows        `json:"windows,omitempty"`
	TraceBreakdown bool                             `json:"trace_breakdown,omitempty"`
}

// DebugCompareBeforeAfterRequest selects independent comparison windows. Two
// empty ends use the recorded handoff, and two supplied ends select windows.
type DebugCompareBeforeAfterRequest struct {
	BaselineUntil string `json:"baseline_until,omitempty"`
	TargetUntil   string `json:"target_until,omitempty"`
}

// DebugCompareSavedWindows reopens the exact effective intervals of a comparison.
// A shared or rollout comparison uses Baseline for both releases.
type DebugCompareSavedWindows struct {
	Baseline DebugCompareInterval  `json:"baseline"`
	Target   *DebugCompareInterval `json:"target,omitempty"`
}

type DebugCompareInterval struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

type DebugCompareWindow struct {
	Start            string `json:"start"`
	End              string `json:"end"`
	RetentionClamped bool   `json:"retention_clamped"`
	SettlingClamped  bool   `json:"settling_clamped,omitempty"`
}

type DebugCompareBeforeAfter struct {
	Source         string             `json:"source"`
	CutoverAt      string             `json:"cutover_at,omitempty"`
	BaselineWindow DebugCompareWindow `json:"baseline_window"`
	TargetWindow   DebugCompareWindow `json:"target_window"`
}

// DebugSlowRequestThresholdMS is the inclusive recorded latency cutoff used
// by the debugger's slow request filter and release comparisons.
const DebugSlowRequestThresholdMS = 1000

// DebugCompareRouteStats is the per-route stats row in the
// compare response. P50/P95/P99 are computed from the same
// count-weighted percentile aggregate as
// RequestTelemetryBaselineP95ByRoute (PR-A). Count is the
// represented request count in the window for that route. Server error and
// slow-request counts use the same samples. An omitted count means unavailable.
type DebugCompareRouteStats struct {
	Route              string `json:"route"`
	SourceP50          int    `json:"source_p50_ms"`
	SourceP95          int    `json:"source_p95_ms"`
	SourceP99          int    `json:"source_p99_ms"`
	SourceN            int64  `json:"source_count"`
	SourceServerErrors *int64 `json:"source_server_errors,omitempty"`
	SourceSlowRequests *int64 `json:"source_slow_requests,omitempty"`
	MirrorP50          int    `json:"mirror_p50_ms"`
	MirrorP95          int    `json:"mirror_p95_ms"`
	MirrorP99          int    `json:"mirror_p99_ms"`
	MirrorN            int64  `json:"mirror_count"`
	MirrorServerErrors *int64 `json:"mirror_server_errors,omitempty"`
	MirrorSlowRequests *int64 `json:"mirror_slow_requests,omitempty"`
}

// DebugCompareResponse is the wire envelope for the debug compare
// endpoint. Routes is empty when both deployments had no traffic
// in the window.
type DebugCompareResponse struct {
	// Optional on older servers; diagnostic clients must require these fields
	// before claiming an effective retained window (ADR-1623).
	AppID                  string                          `json:"app_id,omitempty"`
	Since                  string                          `json:"since,omitempty"`
	WindowStart            string                          `json:"window_start,omitempty"`
	WindowEnd              string                          `json:"window_end,omitempty"`
	RetentionClamped       *bool                           `json:"retention_clamped,omitempty"`
	ServerErrorMinRequests int64                           `json:"server_error_min_requests,omitempty"`
	SlowRequestThresholdMS int                             `json:"slow_request_threshold_ms,omitempty"`
	RouteFilter            string                          `json:"route_filter,omitempty"`
	Source                 string                          `json:"source"`
	Mirror                 string                          `json:"mirror"`
	Routes                 []DebugCompareRouteStats        `json:"routes"`
	BeforeAfter            *DebugCompareBeforeAfter        `json:"before_after,omitempty"`
	RolloutStage           *DebugCompareRolloutStageResult `json:"rollout_stage,omitempty"`
	TraceBreakdown         *DebugCompareTraceBreakdown     `json:"trace_breakdown,omitempty"`
	SnapshotProof          string                          `json:"snapshot_proof,omitempty"`
}

// DebugCompareTraceBreakdown reports observed critical paths in a bounded sample
// of individually retained slow requests. The comparison envelope holds the
// deployment pair and effective intervals.
type DebugCompareTraceBreakdown struct {
	Route                  string                     `json:"route"`
	SlowRequestThresholdMS int                        `json:"slow_request_threshold_ms"`
	SampleLimit            int                        `json:"sample_limit"`
	Baseline               DebugCompareTraceCoverage  `json:"baseline"`
	Target                 DebugCompareTraceCoverage  `json:"target"`
	Patterns               []DebugCompareTracePattern `json:"patterns"`
}

type DebugCompareTraceCoverage struct {
	RetainedSlowRequests int64 `json:"retained_slow_requests"`
	InspectedRequests    int   `json:"inspected_requests"`
	UsableTraces         int   `json:"usable_traces"`
	SampleTruncated      bool  `json:"sample_truncated"`
}

type DebugCompareTracePattern struct {
	Kind     string                       `json:"kind"`
	Baseline DebugCompareTraceOccurrences `json:"baseline"`
	Target   DebugCompareTraceOccurrences `json:"target"`
}

type DebugCompareTraceOccurrences struct {
	Traces           int    `json:"traces"`
	ExampleRequestID string `json:"example_request_id,omitempty"`
}

// DebugReplayRequest is the optional body for POST
// /v1/apps/{slug}/debug/requests/{req_id}/replay. An empty target preserves
// the legacy behavior: use the enabled mirror rule for the deployment that
// served the retained request. Supplying MirrorDeploymentID selects one of
// the app's enabled mirror rules for that source deployment.
type DebugReplayRequest struct {
	MirrorDeploymentID string `json:"mirror_deployment_id,omitempty"`
}

// Debug replay metadata is carried through the durable invocation envelope
// rather than persisted as raw request headers/body. Telemetry deliberately
// excludes credentials and bodies; these platform-owned headers let schedd's
// gateway dispatch the request through the matching ADR-125 mirror rule.
const (
	DebugReplayRequestIDHeader        = "x-faas-debug-replay-request-id"
	DebugReplayDeploymentIDHeader     = "x-faas-debug-replay-deployment-id"
	DebugReplayMirrorRuleIDHeader     = "x-faas-debug-replay-mirror-rule-id"
	DebugReplaySourceStatusHeader     = "x-faas-debug-replay-source-status"
	DebugReplaySourceLatencyHeader    = "x-faas-debug-replay-source-latency-ms"
	DebugReplayTraceIDHeader          = "x-faas-debug-replay-trace-id"
	DebugReplaySourceBodyHashHeader   = "x-faas-debug-replay-source-body-sha256"
	DebugReplaySanitizedPayloadHeader = "x-faas-debug-replay-sanitized-payload"
)

// DebugReplayResponse is the wire envelope for the debug replay endpoint.
// MirrorInvocationID is the durable invocation id used to poll the replay;
// the invocation completes with the mirror comparison result envelope.
type DebugReplayResponse struct {
	MirrorInvocationID string `json:"mirror_invocation_id,omitempty"`
	Status             string `json:"status"`
	SourceDeploymentID string `json:"source_deployment_id,omitempty"`
	MirrorDeploymentID string `json:"mirror_deployment_id,omitempty"`
}

// DebugReplayComparison is the safe, metadata-only result written into the
// durable replay invocation. It intentionally contains no request body,
// headers, response body, or customer span attributes.
type DebugReplayComparison struct {
	SourceDeploymentID   string `json:"source_deployment_id,omitempty"`
	MirrorDeploymentID   string `json:"mirror_deployment_id,omitempty"`
	SourceStatusCode     int    `json:"source_status_code"`
	MirrorStatusCode     int    `json:"mirror_status_code"`
	SourceLatencyMS      int    `json:"source_latency_ms"`
	MirrorLatencyMS      int    `json:"mirror_latency_ms"`
	StatusDiff           bool   `json:"status_diff"`
	BodyDiff             bool   `json:"body_diff"`
	Crashed              bool   `json:"crashed"`
	ComparisonIncomplete bool   `json:"comparison_incomplete"`
}

// ---- SAFE-RELEASES-R (issue #976 / ADR-122 / Mega PR #2 commit 6) ----

// AllowedRecoverRolloutActions is the closed-set vocabulary for
// the RecoverRolloutRequest.Action field. Mirrors the
// cmd/gregale CLI parser's local closed-set check and the
// handler's nil-coerced default (handler maps missing Action to
// ErrInvalidRecoverAction at the validation boundary).
var AllowedRecoverRolloutActions = []string{"advance", "promote", "abort"}

// AllowedRecoverRolloutAction returns true iff v is a member of
// AllowedRecoverRolloutActions. Mirrors the membership-helper
// pattern at AllowedAlertRuleAction / AllowedAlertRuleMetric.
func AllowedRecoverRolloutAction(v string) bool {
	for _, a := range AllowedRecoverRolloutActions {
		if a == v {
			return true
		}
	}
	return false
}

// RecoverRolloutRequest is the body for
// POST /v1/apps/{slug}/rollouts/recover — the operator manual-
// recovery escape hatch when the safedeploy orchestrator's
// 30-min stuck-rollout detector fires and the operator wants to
// push the canary forward (or short-circuit to 100% via promote,
// or hard-abort). The CLI subcommand `gregale rollouts recover
// <slug> --action advance|promote|abort --reason <text>` sends
// this body. Plan-gated via api.Plan.TrafficSplitAllowed() —
// Free plan returns 403.
//
// Action semantics (mirrors the handler-level state machine):
//
//   - "advance" — bump canary_step by 1 (capped at
//     canary_total_steps - 1), stamp canary_step_started_at = now,
//     and redistribute traffic via the existing
//     state.UpdateDeploymentTraffic. Requires the rollout to be
//     in {pending, rolling_out} AND the row must be stuck (>30min
//     since canary_step_started_at). The "stuck" gate is the
//     reason this exists — healthy rollouts advance on their own
//     via pkg/canary; manual recovery is the operator override.
//
//   - "promote" — short-circuit the canary ladder to 100%
//     traffic on the in-flight deployment + zero siblings so Σ
//     stays 100 by construction. rollout_state flips to
//     'complete'. Requires rollout_state ∈ {pending,
//     rolling_out}. No stuck-check (the operator is explicitly
//     declaring "ship it").
//
//   - "abort" — flip rollout_state to 'aborted', stamp
//     rollout_aborted_at = now + the operator's reason text into
//     rollout_aborted_reason. A canary stays live with zero traffic and
//     serving siblings regain the residual weight. Exact recovery restores
//     the selected predecessor to 100%. Requires an active rollout.
type RecoverRolloutRequest struct {
	// ComparisonAbort pins the accepted comparison canary and reviewed traffic.
	ComparisonAbort *ComparisonCanaryAbortGuard `json:"comparison_abort,omitempty"`
	// ExpectedReview is an optional atomic guard for exact service recovery.
	ExpectedReview *AppReleaseReview `json:"expected_review,omitempty"`
	// Action is the closed-set verb ∈ {advance, promote, abort}.
	Action string `json:"action"`
	// Reason is a free-form operator note captured into the
	// deployment_audit row's Data payload. The plan gate does
	// NOT require a reason; the CLI recommends --reason for an audit note.
	Reason string `json:"reason,omitempty"`
	// Exact canary abort requires both selectors. They are compared again in
	// the recovery transaction; other recovery actions retain legacy behavior.
	DeploymentID                    string `json:"deployment_id,omitempty"`
	ExpectedPredecessorDeploymentID string `json:"expected_predecessor_deployment_id,omitempty"`
	// ExpectedStep, for advance and promote, is the canary step the caller
	// observed; the recovery is refused with canary_step_conflict when the
	// running canary is elsewhere, as `deployment advance` does.
	ExpectedStep *int `json:"expected_step,omitempty"`
}

// RecoverDeploymentRolloutRequest is the loopback deployment-addressed variant
// used by meterd's circuit breaker. The predecessor is part of the
// compare-and-abort contract so a delayed signal cannot restore a different
// revision after traffic has moved.
type RecoverDeploymentRolloutRequest struct {
	Action                          string `json:"action"`
	Reason                          string `json:"reason,omitempty"`
	ExpectedPredecessorDeploymentID string `json:"expected_predecessor_deployment_id"`
	// Decision is the circuit-breaker evidence for the abort (ADR-1447).
	Decision *RolloutDecision `json:"decision,omitempty"`
}

// RolloutTransitionResponse is the body returned by
// POST /v1/apps/{slug}/rollouts/recover. The Deployment carries
// the post-transition state (rollout_state + canary_step +
// rollout_completed_at / rollout_aborted_at). AuditID is the
// deployment_audit row id so the operator CLI can echo it as
// a chip on the terminal — the operator's "what happened"
// timeline starts at this row.
type RolloutTransitionResponse struct {
	ServiceRecovery *ServiceRolloutRecoveryReceipt `json:"service_recovery,omitempty"`
	Deployment      DeploymentResponse             `json:"deployment"`
	AuditID         string                         `json:"audit_id"`
	Recovery        *RolloutRecoveryReceipt        `json:"recovery,omitempty"`
}

// --- Jobs (issue #1184 Workstream A / ADR-099) ----------------------
//
// JobTemplate is the customer-facing stored definition (the
// equivalent of an app's static config). Each JobTemplate owns
// zero or more JobRuns; each run fans out into JobTasks that
// the dispatch tick turns into microVMs. The shape mirrors
// state.Job / state.JobRun / state.JobTask but is the wire
// projection — only the fields a customer or the dashboard
// should see.
//
// Plan gating: CreateJobRequest validation enforces Free=0
// (ErrPlanJobsNotAllowed → 402 CodeJobsNotAllowed) at the
// handler, not the DTO. The DTO carries the input verbatim;
// the plan check lives in the handler so a Free customer's
// POST gets the upgrade-to-Hobby copy the dashboard renders
// rather than a 400 validation error.
//
// Field semantics match state.Job's struct docstrings; see
// pkg/state/jobs.go. The api.Plan getter is used by the
// handler to clamp RAM / task-timeout / parallelism / retry
// max / tasks per run against the per-plan caps.

// CreateJobRequest is the POST /v1/jobs body.
type CreateJobRequest struct {
	SchedulePolicy *workpolicy.SchedulePolicy `json:"schedule_policy,omitempty"`
	FailureRules   *workpolicy.FailureRules   `json:"failure_rules,omitempty"`
	// Name is the customer slug (jobs.name UNIQUE per
	// account_id). 3-40 chars, lowercase letters / digits /
	// hyphens. Validated by the handler against validSlug.
	Name string `json:"name"`
	// Kind is the closed-set {batch, recurring}. batch
	// tasks are dispatched manually; recurring jobs require
	// a cron schedule. A non-empty Schedule also implies
	// "recurring". Defaults to "batch" when empty.
	Kind string `json:"kind,omitempty"`
	// Schedule enables recurring runs. The scheduler creates one job run per
	// matching occurrence; omitted means this is a batch job.
	Schedule string `json:"schedule,omitempty"`
	// Timezone is an IANA name used to evaluate Schedule. Omitted defaults to
	// UTC and is ignored for batch jobs.
	Timezone string `json:"timezone,omitempty"`
	// ImageRef is the OCI image name[:tag | @digest].
	// Digest pinning is RECOMMENDED — the same way app
	// builds are — but not enforced at this layer.
	ImageRef string `json:"image_ref"`
	// Command is the OCI entrypoint. Capped at 64 entries
	// by migrations/00572 jobs_command_min_chk.
	Command []string `json:"command"`
	// EnvOverrides is the open-vocabulary jsonb map of
	// environment variables to inject into every task of
	// every run. Per-run overrides (env_overrides on
	// CreateJobRunRequest) win at task-execution time.
	EnvOverrides map[string]string `json:"env_overrides,omitempty"`
	// RAMMB is the billable memory (migrations/00571 +
	// 00572 jobs_command.sql + per-plan caps). 0 →
	// handler applies Plan.JobRAMMB default.
	RAMMB int `json:"ram_mb,omitempty"`
	// TaskTimeoutSec is the per-task wall-clock deadline.
	// Past this, guest-init SIGTERMs the process then
	// SIGKILLs after a 30s grace, and exits with
	// error_class='timeout' (exit_code=124). 0 → handler
	// applies Plan.JobTaskTimeoutSec default.
	TaskTimeoutSec int `json:"task_timeout_sec,omitempty"`
	// MaxParallelism caps concurrent tasks across the
	// run (the dispatch tick holds the cap).
	// 0 → handler applies Plan.JobMaxParallelismPerRun
	// default. Hard ceiling = JobMaxParallelismPerRun.
	MaxParallelism int `json:"max_parallelism,omitempty"`
	// RetryMax is the per-task max retries after a
	// non-success exit. attempt=1 means "no retries"; the
	// dispatch tick increments up to (RetryMax+1).
	// 0 → handler applies the plan cap.
	RetryMax int `json:"retry_max,omitempty"`
	// InputPrefix stores a bucket prefix on the job (ADR-20261211103408):
	// runs that name no inputs, and every cron run, list it.
	InputPrefix *JobPrefixInput `json:"input_prefix,omitempty"`
}

// UpdateJobRequest is the PATCH /v1/jobs/{name} body. nil
// pointers leave the column untouched (mirrors the app PATCH
// convention; see api.UpdateAppRequest).
type UpdateJobRequest struct {
	SchedulePolicy *workpolicy.SchedulePolicy `json:"schedule_policy,omitempty"`
	FailureRules   *workpolicy.FailureRules   `json:"failure_rules,omitempty"`
	ImageRef       *string                    `json:"image_ref,omitempty"`
	Command        []string                   `json:"command,omitempty"`
	EnvOverrides   map[string]string          `json:"env_overrides,omitempty"`
	RAMMB          *int                       `json:"ram_mb,omitempty"`
	TaskTimeoutSec *int                       `json:"task_timeout_sec,omitempty"`
	MaxParallelism *int                       `json:"max_parallelism,omitempty"`
	RetryMax       *int                       `json:"retry_max,omitempty"`
	// InputPrefix replaces the job's stored prefix; ClearInputPrefix removes
	// it; ResetCheckpoint makes an incremental job's next run list the whole
	// prefix again (ADR-20261211103408).
	InputPrefix      *JobPrefixInput `json:"input_prefix,omitempty"`
	ClearInputPrefix bool            `json:"clear_input_prefix,omitempty"`
	ResetCheckpoint  bool            `json:"reset_checkpoint,omitempty"`
	// Status is the open-set {active, paused}. Setting
	// status='paused' halts future dispatches without
	// killing live tasks (the dispatch tick skips paused
	// jobs at JobTaskClaimBatch). Soft-delete uses
	// DELETE /v1/jobs/{name} (separate status='deleted'
	// transition with the no-live-instances guard).
	Status *string `json:"status,omitempty"`
	// Schedule changes recurring execution. An empty string removes the
	// schedule and converts the job back to batch mode.
	Schedule *string `json:"schedule,omitempty"`
	Timezone *string `json:"timezone,omitempty"`
}

// CreateJobRunRequest is the POST /v1/jobs/{name}/runs body.
// Atomic fan-out via a single generate_series INSERT (see
// state.PgStore.JobRunCreate); the handler validates the
// Tasks count against Plan.JobMaxTasksPerRun (Hobby=100,
// Pro=1000, Scale=5000) before the store call.
type CreateJobRunRequest struct {
	FailureRules *workpolicy.FailureRules `json:"failure_rules,omitempty"`
	// Tasks is the number of tasks to fan out. Each
	// task has its own (run_id, task_index) — task_index
	// runs 0..Tasks-1. Tasks=1 is the "single-shot job"
	// shape (the dashboard's one-off cron replacement).
	Tasks int `json:"tasks"`
	// Parallelism overrides the job's MaxParallelism
	// for THIS run only. nil → job.MaxParallelism.
	Parallelism *int `json:"parallelism,omitempty"`
	// RetryMax overrides the job's RetryMax for THIS
	// run only. nil → job.RetryMax.
	RetryMax *int `json:"retry_max,omitempty"`
	// TaskTimeoutSec overrides the job's TaskTimeoutS
	// for THIS run only. nil → job.TaskTimeoutS.
	TaskTimeoutSec *int `json:"task_timeout_sec,omitempty"`
	// EnvOverrides is merged with the job's
	// env_overrides at task-execution time;
	// run-level wins. nil → no per-run overrides.
	EnvOverrides map[string]string `json:"env_overrides,omitempty"`
	// Arguments replaces the job command's trailing arguments for this run.
	// Omitted means use the job command unchanged; [] removes trailing args.
	Arguments *[]string `json:"arguments,omitempty"`
	// Inputs declares one task per entry, in array order. When present,
	// tasks may be omitted; when supplied it must match len(inputs).
	Inputs []JobRunInput `json:"inputs,omitempty"`
	// InputManifestURI points to an account-owned Gregale object containing a
	// JSON array of JobRunInput entries. SHA256 pins the exact object bytes.
	InputManifestURI    string `json:"input_manifest_uri,omitempty"`
	InputManifestSHA256 string `json:"input_manifest_sha256,omitempty"`
	// InputPrefix lists a bucket prefix and runs the job over the objects it
	// selects (ADR-20261211103408). It excludes tasks, inputs and an input
	// manifest. The run is listed after it is accepted.
	InputPrefix *JobPrefixInput `json:"input_prefix,omitempty"`
	// Flexible runs may start tasks only within this window.
	ExecutionClass string     `json:"execution_class,omitempty"`
	FailurePolicy  string     `json:"failure_policy,omitempty"`
	EligibleAt     *time.Time `json:"eligible_at,omitempty"`
	LatestStartAt  *time.Time `json:"latest_start_at,omitempty"`
}

type JobRunInput struct {
	ID  string `json:"input_id"`
	Ref string `json:"input_ref"`
}

// JobResponse is the wire projection of state.Job. Stable
// across all /v1/jobs endpoints so the SDK can decode with a
// single type. CreatedAt / UpdatedAt are RFC 3339 strings
// (matches the AppResponse convention).
type JobResponse struct {
	SchedulePolicy  *workpolicy.SchedulePolicy `json:"schedule_policy,omitempty"`
	FailureRules    *workpolicy.FailureRules   `json:"failure_rules,omitempty"`
	ID              string                     `json:"id"`
	AccountID       string                     `json:"account_id"`
	Name            string                     `json:"name"`
	Kind            string                     `json:"kind"`
	Schedule        string                     `json:"schedule,omitempty"`
	Timezone        string                     `json:"timezone,omitempty"`
	LastScheduledAt string                     `json:"last_scheduled_at,omitempty"`
	ImageRef        string                     `json:"image_ref"`
	// ImageResolvedDigest is the immutable manifest selected from image_ref
	// by imaged. It is empty while the image is pending materialization.
	ImageResolvedDigest string `json:"image_resolved_digest,omitempty"`
	// ImageStorageKey is the immutable ext4 artifact vmmd boots.
	ImageStorageKey string `json:"image_storage_key,omitempty"`
	// ImageMaterializationStatus is pending, verifying_legacy, ready, or failed.
	ImageMaterializationStatus string            `json:"image_materialization_status"`
	ImageMaterializationError  string            `json:"image_materialization_error,omitempty"`
	ImageMaterializedAt        string            `json:"image_materialized_at,omitempty"`
	Command                    []string          `json:"command"`
	EnvOverrides               map[string]string `json:"env_overrides,omitempty"`
	RAMMB                      int               `json:"ram_mb"`
	TaskTimeoutSec             int               `json:"task_timeout_sec"`
	MaxParallelism             int               `json:"max_parallelism"`
	RetryMax                   int               `json:"retry_max"`
	Status                     string            `json:"status"`
	CreatedAt                  string            `json:"created_at"`
	UpdatedAt                  string            `json:"updated_at"`
	// Labels are the job's key/value labels (ADR-20261031100025), on its
	// list and read while the resource-labels capability is on for the
	// caller. Labels are not secret.
	Labels map[string]string `json:"labels,omitempty"`
	// InputPrefix is the job's stored bucket prefix, when it has one.
	InputPrefix *JobPrefixInput `json:"input_prefix,omitempty"`
}

// JobRunResponse is the wire projection of state.JobRun.
// Includes the aggregated counters the dashboard renders as
// "X/Y succeeded" (succeeded / failed / cancelled / running).
// dead_letter_count (added in migrations/00574) is the
// retry-exhaustion counter — a run is "dead letter" when
// dead_letter_count > 0 AND aggregate_status='dead_letter'.
type JobRunResponse struct {
	OccurrenceID                string                   `json:"occurrence_id,omitempty"`
	StartDeadlineAt             *time.Time               `json:"start_deadline_at,omitempty"`
	FailureRules                *workpolicy.FailureRules `json:"failure_rules,omitempty"`
	ID                          string                   `json:"id"`
	JobID                       string                   `json:"job_id"`
	AccountID                   string                   `json:"account_id"`
	TriggerKind                 string                   `json:"trigger_kind"`
	EnvOverrides                map[string]string        `json:"env_overrides,omitempty"`
	Tasks                       int                      `json:"tasks"`
	InputManifestVersion        int                      `json:"input_manifest_version"`
	InputDigest                 string                   `json:"input_digest,omitempty"`
	InputManifestURI            string                   `json:"input_manifest_uri,omitempty"`
	InputManifestSHA256         string                   `json:"input_manifest_sha256,omitempty"`
	Parallelism                 int                      `json:"parallelism"`
	ExecutionClass              string                   `json:"execution_class"`
	FailurePolicy               string                   `json:"failure_policy"`
	EligibleAt                  string                   `json:"eligible_at,omitempty"`
	LatestStartAt               string                   `json:"latest_start_at,omitempty"`
	RetryMax                    int                      `json:"retry_max"`
	TaskTimeoutSec              int                      `json:"task_timeout_sec"`
	Command                     []string                 `json:"command,omitempty"`
	ImageRefSnapshot            string                   `json:"image_ref_snapshot,omitempty"`
	ImageResolvedDigestSnapshot string                   `json:"image_resolved_digest_snapshot,omitempty"`
	RAMMBSnapshot               int                      `json:"ram_mb_snapshot,omitempty"`
	EffectiveEnvSnapshot        map[string]string        `json:"effective_env_snapshot,omitempty"`
	SourceRunID                 string                   `json:"source_run_id,omitempty"`
	AggregateStatus             string                   `json:"aggregate_status"`
	TasksSucceeded              int                      `json:"tasks_succeeded"`
	TasksFailed                 int                      `json:"tasks_failed"`
	TasksCancelled              int                      `json:"tasks_cancelled"`
	TasksRunning                int                      `json:"tasks_running"`
	DeadLetterCount             int                      `json:"dead_letter_count"`
	StartedAt                   string                   `json:"started_at,omitempty"`
	FinishedAt                  string                   `json:"finished_at,omitempty"`
	CreatedAt                   string                   `json:"created_at"`
	// InputListing reports a prefix run's listing. While it lists, the run
	// has aggregate_status "listing" and no tasks.
	InputListing *JobRunInputListing `json:"input_listing,omitempty"`
}

// JobTaskResponse is the wire projection of state.JobTask.
// ErrorClass is the canonical mapped string from
// mapExitToTerminalStatus; ExitCode is the raw guest exit.
// LeaseToken is omitted (internal dispatch primitive, not a
// customer-facing field).
type JobTaskResponse struct {
	WorkDecision    *workpolicy.Decision `json:"work_decision,omitempty"`
	OutcomeCode     string               `json:"outcome_code,omitempty"`
	RunID           string               `json:"run_id"`
	TaskIndex       int                  `json:"task_index"`
	InputID         string               `json:"input_id,omitempty"`
	InputRef        string               `json:"input_ref,omitempty"`
	SourceTaskIndex *int                 `json:"source_task_index,omitempty"`
	OutputManifest  json.RawMessage      `json:"output_manifest,omitempty"`
	Status          string               `json:"status"`
	Attempt         int                  `json:"attempt"`
	InstanceID      string               `json:"instance_id,omitempty"`
	ErrorClass      string               `json:"error_class,omitempty"`
	ErrorMessage    string               `json:"error_message,omitempty"`
	ExitCode        int                  `json:"exit_code,omitempty"`
	StartedAt       string               `json:"started_at,omitempty"`
	FinishedAt      string               `json:"finished_at,omitempty"`
	CreatedAt       string               `json:"created_at"`
}

// JobTaskAttemptResponse is one immutable terminal attempt, retained when a
// failed task is retried. It carries the output and captured log for that
// attempt rather than the current task projection.
type JobTaskAttemptResponse struct {
	WorkDecision   *workpolicy.Decision `json:"work_decision,omitempty"`
	OutcomeCode    string               `json:"outcome_code,omitempty"`
	RunID          string               `json:"run_id"`
	TaskIndex      int                  `json:"task_index"`
	Attempt        int                  `json:"attempt"`
	InputID        string               `json:"input_id,omitempty"`
	InputRef       string               `json:"input_ref,omitempty"`
	Status         string               `json:"status"`
	InstanceID     string               `json:"instance_id,omitempty"`
	ErrorClass     string               `json:"error_class,omitempty"`
	ErrorMessage   string               `json:"error_message,omitempty"`
	ExitCode       *int                 `json:"exit_code,omitempty"`
	StartedAt      string               `json:"started_at,omitempty"`
	FinishedAt     string               `json:"finished_at"`
	LogContent     string               `json:"log_content"`
	LogTruncated   bool                 `json:"log_truncated"`
	OutputManifest json.RawMessage      `json:"output_manifest,omitempty"`
}

type ListJobTaskAttemptsResponse struct {
	Attempts   []JobTaskAttemptResponse `json:"attempts"`
	Limit      int                      `json:"limit"`
	Offset     int                      `json:"offset"`
	NextOffset int                      `json:"next_offset"`
}

type JobArtifactDownloadResponse struct {
	Name       string              `json:"name"`
	SizeBytes  int64               `json:"size_bytes"`
	SHA256     string              `json:"sha256"`
	VerifiedAt string              `json:"verified_at"`
	Download   ObjectSignedRequest `json:"download"`
}

// JobTaskLogResponse is the body of GET /v1/jobs/{name}/runs/
// {id}/tasks/{idx}/logs. schedd persists the combined stdout/stderr
// tail before destroying the terminal task's microVM, so completed
// job output remains available after host cleanup.
//
// Truncated=true means the tail was capped at MaxBytes;
// clients should re-fetch with a larger limit to see more.
// Empty LogContent with Truncated=false means the task never
// produced output (the process exited before writing
// anything — common for OOM-killed tasks).
type JobTaskLogResponse struct {
	TaskStatus string `json:"task_status"`
	LogContent string `json:"log_content"`
	Truncated  bool   `json:"truncated"`
	MaxBytes   int    `json:"max_bytes"`
}

// JobTaskRetryResponse is returned by POST
// /v1/jobs/{name}/runs/{id}/tasks/{idx}/retry. The task is queued for a
// fresh attempt and the run aggregate is reopened when necessary.
type JobTaskRetryResponse struct {
	Task          JobTaskResponse `json:"task"`
	Run           JobRunResponse  `json:"run"`
	RetriedAt     string          `json:"retried_at"`
	NextAttemptAt string          `json:"next_attempt_at"`
}

// ListJobsResponse is the body of GET /v1/jobs. Page-based
// pagination — limit / offset are query parameters (handler
// clamps limit to [1, 200]). NextOffset is -1 when there are
// no more pages (consistent with the app list endpoint).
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

// ScheduleOccurrenceResponse is the durable, policy-pinned outcome for one
// nominal scheduled time. Status and reason distinguish a run from a skipped,
// coalesced, late, or replaced occurrence.
type ScheduleOccurrenceResponse struct {
	SchedulePolicy       *workpolicy.SchedulePolicy `json:"schedule_policy"`
	WorkDecision         *workpolicy.Decision       `json:"work_decision,omitempty"`
	OutcomeCode          string                     `json:"outcome_code,omitempty"`
	ID                   string                     `json:"id"`
	ScheduleRevision     int64                      `json:"schedule_revision"`
	ScheduledFor         time.Time                  `json:"scheduled_for"`
	StartDeadlineAt      *time.Time                 `json:"start_deadline_at,omitempty"`
	Status               string                     `json:"status"`
	Reason               string                     `json:"reason,omitempty"`
	BlockingOccurrenceID string                     `json:"blocking_occurrence_id,omitempty"`
	ExclusiveOperationID string                     `json:"exclusive_operation_id,omitempty"`
	JobRunID             string                     `json:"job_run_id,omitempty"`
	InvocationID         string                     `json:"invocation_id,omitempty"`
	AppTaskID            string                     `json:"app_task_id,omitempty"`
	StartedAt            *time.Time                 `json:"started_at,omitempty"`
	FinishedAt           *time.Time                 `json:"finished_at,omitempty"`
	CreatedAt            time.Time                  `json:"created_at"`
}

// ListScheduleOccurrencesResponse returns a cursor page in newest-first
// order. Pass next_before back as ?before= to inspect older outcomes.
type ListScheduleOccurrencesResponse struct {
	Occurrences []ScheduleOccurrenceResponse `json:"occurrences"`
	Limit       int                          `json:"limit"`
	Before      string                       `json:"before,omitempty"`
	NextBefore  string                       `json:"next_before,omitempty"`
}

// ListJobTasksResponse is the body of GET /v1/jobs/{name}/runs/
// {id}/tasks.
type ListJobTasksResponse struct {
	Tasks      []JobTaskResponse `json:"tasks"`
	Limit      int               `json:"limit"`
	Offset     int               `json:"offset"`
	NextOffset int               `json:"next_offset"`
	Total      int               `json:"total"`
}

// JobRunCancelledResponse is the body of POST /v1/jobs/{name}/
// runs/{id}/cancel. Returns the post-cancel run aggregate so
// the dashboard can re-render without a separate GET.
type JobRunCancelledResponse struct {
	Run         JobRunResponse `json:"run"`
	CancelledAt string         `json:"cancelled_at"`
}

// OperatorJobRun joins the customer-safe job and run projections for one
// cross-account operator incident row. It deliberately excludes environment
// overrides, command arguments, and task lease tokens.
type OperatorJobRun struct {
	JobID           string `json:"job_id"`
	JobName         string `json:"job_name"`
	RunID           string `json:"run_id"`
	AccountID       string `json:"account_id"`
	AggregateStatus string `json:"aggregate_status"`
	Tasks           int    `json:"tasks"`
	TasksRunning    int    `json:"tasks_running"`
	TasksSucceeded  int    `json:"tasks_succeeded"`
	TasksFailed     int    `json:"tasks_failed"`
	TasksCancelled  int    `json:"tasks_cancelled"`
	RAMMB           int    `json:"ram_mb"`
	CreatedAt       string `json:"created_at"`
	StartedAt       string `json:"started_at,omitempty"`
}

// OperatorJobRunListResponse is the bounded active-run projection used by
// gregalectl during queue incidents.
type OperatorJobRunListResponse struct {
	AccountID  string           `json:"account_id,omitempty"`
	Runs       []OperatorJobRun `json:"runs"`
	Limit      int              `json:"limit"`
	Offset     int              `json:"offset"`
	NextOffset int              `json:"next_offset"`
}

// OperatorJobRunDetailResponse adds a bounded, lease-free task page to one
// operator run projection.
type OperatorJobRunDetailResponse struct {
	Run            OperatorJobRun    `json:"run"`
	Tasks          []JobTaskResponse `json:"tasks"`
	TaskLimit      int               `json:"task_limit"`
	TaskOffset     int               `json:"task_offset"`
	NextTaskOffset int               `json:"next_task_offset"`
}

// OperatorJobRunCancelResponse confirms the guarded terminal transition.
type OperatorJobRunCancelResponse struct {
	Run         OperatorJobRun `json:"run"`
	CancelledAt string         `json:"cancelled_at"`
	Reason      string         `json:"reason"`
}

// OperatorDeployment is the safe provider-side projection used during a
// deployment incident. It intentionally omits source paths, image/rootfs
// handles, commands, environment values, and log-spool locations.
type OperatorDeployment struct {
	ID           string `json:"id"`
	AppID        string `json:"app_id"`
	AppSlug      string `json:"app_slug"`
	AppStatus    string `json:"app_status"`
	AccountID    string `json:"account_id"`
	BuildID      string `json:"build_id,omitempty"`
	Kind         string `json:"kind"`
	Status       string `json:"status"`
	SourceBytes  int64  `json:"source_bytes"`
	Priority     int    `json:"priority"`
	Error        string `json:"error,omitempty"`
	ErrorCode    string `json:"error_code,omitempty"`
	ErrorHint    string `json:"error_hint,omitempty"`
	ErrorWhy     string `json:"error_why,omitempty"`
	ErrorFix     string `json:"error_fix,omitempty"`
	RolloutState string `json:"rollout_state,omitempty"`
	CreatedAt    string `json:"created_at"`
	CancelledAt  string `json:"cancelled_at,omitempty"`
	CancelReason string `json:"cancel_reason,omitempty"`
}

// OperatorDeploymentStage is the bounded stage timeline shown to operators.
type OperatorDeploymentStage struct {
	Current             string                        `json:"current,omitempty"`
	CurrentStartedAt    string                        `json:"current_started_at,omitempty"`
	RetryRequestedStage string                        `json:"retry_requested_stage,omitempty"`
	RetryRestartReason  string                        `json:"retry_restart_reason,omitempty"`
	History             []OperatorDeploymentStageItem `json:"history,omitempty"`
}

type OperatorDeploymentStageItem struct {
	Name       string `json:"name"`
	StartedAt  string `json:"started_at,omitempty"`
	EndedAt    string `json:"ended_at,omitempty"`
	DurationMS int64  `json:"duration_ms"`
	Status     string `json:"status"`
	Reason     string `json:"reason,omitempty"`
}

type OperatorDeploymentBuild struct {
	ID           string `json:"id"`
	Status       string `json:"status"`
	FailureClass string `json:"failure_class,omitempty"`
	CacheStatus  string `json:"cache_status,omitempty"`
	EnqueuedAt   string `json:"enqueued_at"`
	StartedAt    string `json:"started_at,omitempty"`
	FinishedAt   string `json:"finished_at,omitempty"`
}

// OperatorDeploymentListResponse is a bounded fleet/account incident page.
type OperatorDeploymentListResponse struct {
	Deployments []OperatorDeployment `json:"deployments"`
	AccountID   string               `json:"account_id,omitempty"`
	AppID       string               `json:"app_id,omitempty"`
	Statuses    []string             `json:"statuses,omitempty"`
	Limit       int                  `json:"limit"`
	Offset      int                  `json:"offset"`
	NextOffset  int                  `json:"next_offset"`
}

type OperatorDeploymentDetailResponse struct {
	Deployment OperatorDeployment       `json:"deployment"`
	Build      *OperatorDeploymentBuild `json:"build,omitempty"`
	Stage      *OperatorDeploymentStage `json:"stage,omitempty"`
}

type OperatorDeploymentMutationResponse struct {
	Deployment OperatorDeployment `json:"deployment"`
	Action     string             `json:"action"`
	Reason     string             `json:"reason"`
}

// JobDeletedResponse is the body of DELETE /v1/jobs/{name}.
// Distinct from JobResponse (no command / env / caps —
// the dashboard only needs to render the deletion chip +
// the "was soft-deleted at" timestamp).
type JobDeletedResponse struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	DeletedAt string `json:"deleted_at"`
}

// CustomMetricRequest is the ADR-202 push body. The name travels in the URL
// path, so the body carries only the number that actually varies — which is
// what makes the push idempotent by construction.
type CustomMetricRequest struct {
	Value float64 `json:"value"`
}

// CustomMetricResponse is one stored gauge on the read path.
type CustomMetricResponse struct {
	Name       string    `json:"name"`
	Value      float64   `json:"value"`
	ObservedAt time.Time `json:"observed_at"`
	// Stale reports that this row is older than the freshness bound and is
	// therefore NOT driving scaling. Computed server-side so the API and
	// the scheduler cannot disagree about which rows count.
	Stale bool `json:"stale"`
	// Kind is "gauge" (pushed, a scaling signal) or "counter" (an ADR-745
	// OTLP cumulative sum, charted as a rate and never a scaling signal).
	Kind string `json:"kind,omitempty"`
	// Series lists a labelled metric's series (ADR-20261108160000 slice C);
	// Value is then their aggregate: the sum for counters, the maximum of
	// fresh series for gauges. Empty for an unlabelled metric.
	Series []CustomMetricSeriesValue `json:"series,omitempty"`
}

// CustomMetricSeriesValue is one labelled series' latest value. Key is the
// canonical "k=v,..." form accepted by the history endpoint's labels query.
type CustomMetricSeriesValue struct {
	Key        string            `json:"key"`
	Labels     map[string]string `json:"labels"`
	Value      float64           `json:"value"`
	ObservedAt time.Time         `json:"observed_at"`
	Stale      bool              `json:"stale"`
}

// CustomMetricListResponse carries the rows plus the two limits an operator
// needs in order to interpret them, so debugging "why isn't this scaling"
// does not require reading the docs for the freshness window.
type CustomMetricListResponse struct {
	Metrics    []CustomMetricResponse `json:"metrics"`
	FreshnessS int                    `json:"freshness_seconds"`
	MaxMetrics int                    `json:"max_metrics"`
	// MaxSeries is the app's cap on labelled series (slice C).
	MaxSeries int `json:"max_series,omitempty"`
}

// EgressFlowLogEntry is one ADR-371 egress flow log row: a destination
// address and port a tenant guest opened a new flow to or, when Blocked,
// tried to and the egress policy dropped. Protocol is "tcp" or "udp".
type EgressFlowLogEntry struct {
	ObservedAt time.Time `json:"observed_at"`
	Node       string    `json:"node"`
	AccountID  string    `json:"account_id"`
	AppID      string    `json:"app_id"`
	InstanceID string    `json:"instance_id"`
	RemoteIP   string    `json:"remote_ip"`
	RemotePort int       `json:"remote_port"`
	Protocol   string    `json:"protocol"`
	Blocked    bool      `json:"blocked"`
	// SourceIP is the static egress address the flow left from; empty is
	// the node's shared egress address.
	SourceIP string `json:"source_ip,omitempty"`
}

// EgressFlowLogResponse is GET /v1/admin/egress-flows. Truncated is true
// when the page limit was reached; narrow the window or filter to see more.
type EgressFlowLogResponse struct {
	Flows     []EgressFlowLogEntry `json:"flows"`
	Truncated bool                 `json:"truncated"`
}

// AccountRiskResponse is GET /v1/admin/accounts/{id}/risk
// (ADR-20261115090000): what an operator needs to judge an account's abuse
// risk. Email, sign-up address and user agent are present only with
// ?include_pii=1, which is audited.
type AccountRiskResponse struct {
	AccountID       string              `json:"account_id"`
	Email           string              `json:"email,omitempty"`
	Status          string              `json:"status"`
	Plan            string              `json:"plan"`
	CreatedAt       time.Time           `json:"created_at"`
	AbuseHoldAt     *time.Time          `json:"abuse_hold_at,omitempty"`
	AbuseHoldReason string              `json:"abuse_hold_reason,omitempty"`
	Signup          *AccountRiskSignup  `json:"signup,omitempty"`
	LinksToHeld     []AccountRiskLink   `json:"links_to_held"`
	LinkedAccounts  []AccountRiskLink   `json:"linked_accounts"`
	Strikes         []AccountRiskStrike `json:"strikes"`
	AbuseEvents     []AccountRiskEvent  `json:"abuse_events"`
}

// AccountRiskSignup is the account's sign-up record (ADR-20261113160000).
type AccountRiskSignup struct {
	Method          string     `json:"method"`
	SignupIP        string     `json:"signup_ip,omitempty"`
	UserAgent       string     `json:"user_agent,omitempty"`
	Country         string     `json:"country,omitempty"`
	ASN             uint32     `json:"asn,omitempty"`
	ASNOrg          string     `json:"asn_org,omitempty"`
	EmailDomain     string     `json:"email_domain"`
	DisposableEmail bool       `json:"disposable_email"`
	CreatedAt       time.Time  `json:"created_at"`
	ReducedAt       *time.Time `json:"reduced_at,omitempty"`
}

// AccountRiskLink is a link between a new account and an abuse-held one
// (ADR-20261114174600).
type AccountRiskLink struct {
	AccountID     string    `json:"account_id"`
	HeldAccountID string    `json:"held_account_id"`
	HeldOrgID     string    `json:"held_org_id,omitempty"`
	HeldReason    string    `json:"held_reason"`
	Signal        string    `json:"signal"`
	DetectedAt    time.Time `json:"detected_at"`
}

// AccountRiskStrike is an abuse recycle inside the hold window.
type AccountRiskStrike struct {
	Reason   string    `json:"reason"`
	AppID    string    `json:"app_id,omitempty"`
	StruckAt time.Time `json:"struck_at"`
}

// AccountRiskEvent is an abuse event about the account, one of its apps,
// deployments or instances.
type AccountRiskEvent struct {
	At      time.Time       `json:"at"`
	Kind    string          `json:"kind"`
	Actor   string          `json:"actor"`
	Subject string          `json:"subject"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// HeldLinksResponse is GET /v1/admin/held-links: links detected since a
// time, newest first, for the daily review.
type HeldLinksResponse struct {
	Links     []HeldLinkReview `json:"links"`
	Truncated bool             `json:"truncated"`
}

// HeldLinkReview is a link with the new account's sign-up country and email
// domain.
type HeldLinkReview struct {
	AccountRiskLink
	Country         string `json:"country,omitempty"`
	EmailDomain     string `json:"email_domain,omitempty"`
	DisposableEmail bool   `json:"disposable_email"`
}

// EventReceiptPageMax bounds recipient pages on the event receipt read surface.
const EventReceiptPageMax = 200

// EventReceiptResponse separates acceptance, routing, and handler execution.
type EventReceiptResponse struct {
	EventID                string                          `json:"event_id"`
	ClientEventID          string                          `json:"client_event_id,omitempty"`
	EventSource            string                          `json:"event_source"`
	EventType              string                          `json:"event_type"`
	SchemaVersion          string                          `json:"schema_version,omitempty"`
	AcceptedAt             time.Time                       `json:"accepted_at"`
	RoutingSettledAt       *time.Time                      `json:"routing_settled_at,omitempty"`
	RetainUntil            *time.Time                      `json:"retain_until,omitempty"`
	SnapshotCaptured       bool                            `json:"snapshot_captured"`
	RoutingMode            string                          `json:"routing_mode"`
	RecipientCount         int                             `json:"recipient_count"`
	RoutingSummary         map[string]int                  `json:"routing_summary"`
	BackfillRecipientCount int                             `json:"backfill_recipient_count,omitempty"`
	BackfillRoutingSummary map[string]int                  `json:"backfill_routing_summary,omitempty"`
	Recipients             []EventReceiptRecipientResponse `json:"recipients"`
	NextAfter              string                          `json:"next_after,omitempty"`
}

type EventReceiptRecipientResponse struct {
	SubscriptionID       string                            `json:"subscription_id"`
	Origin               string                            `json:"origin,omitempty"`
	BackfillJobID        string                            `json:"backfill_job_id,omitempty"`
	BackfillJobURL       string                            `json:"backfill_job_url,omitempty"`
	WorkflowName         string                            `json:"workflow_name,omitempty"`
	WorkflowRunID        string                            `json:"workflow_run_id,omitempty"`
	WorkflowRunStatus    string                            `json:"workflow_run_status,omitempty"`
	AppID                string                            `json:"app_id"`
	AppSlug              string                            `json:"app_slug,omitempty"`
	Routing              EventReceiptRoutingResponse       `json:"routing"`
	Execution            *EventReceiptExecutionResponse    `json:"execution,omitempty"`
	Recovery             *EventReceiptRecoveryResponse     `json:"recovery,omitempty"`
	Cancellation         *EventReceiptCancellationResponse `json:"cancellation,omitempty"`
	ExecutionUnavailable string                            `json:"execution_unavailable,omitempty"`
	RecoveryActions      []EventReceiptRecoveryAction      `json:"recovery_actions"`
	FanoutHistoryURL     string                            `json:"fanout_history_url,omitempty"`
	AttemptHistoryURL    string                            `json:"attempt_history_url,omitempty"`
}

type EventReceiptRoutingResponse struct {
	DeliveryDeadlineAt          *time.Time               `json:"delivery_deadline_at,omitempty"`
	DeliveryAgeOverride         bool                     `json:"delivery_age_override,omitempty"`
	RoutingRetryPolicy          *EventRoutingRetryPolicy `json:"routing_retry_policy,omitempty"`
	RetrySpentMS                int64                    `json:"retry_spent_ms,omitempty"`
	FilterReason                string                   `json:"filter_reason,omitempty"`
	FilterReasonCode            string                   `json:"filter_reason_code,omitempty"`
	RetryStopReason             string                   `json:"retry_stop_reason,omitempty"`
	GenerationCapacityDeferrals *int                     `json:"generation_capacity_deferrals,omitempty"`
	CapacityDeferrals           int                      `json:"capacity_deferrals"`
	CapacityScope               string                   `json:"capacity_scope,omitempty"`
	PendingAgeSeconds           *float64                 `json:"pending_age_seconds,omitempty"`
	State                       string                   `json:"state"`
	Attempts                    int                      `json:"attempts"`
	Generation                  *int64                   `json:"generation,omitempty"`
	GenerationAttempts          *int                     `json:"generation_attempts,omitempty"`
	NextAttemptAt               *time.Time               `json:"next_attempt_at,omitempty"`
	LeaseUntil                  *time.Time               `json:"lease_until,omitempty"`
	UpdatedAt                   *time.Time               `json:"updated_at,omitempty"`
	LastError                   string                   `json:"last_error,omitempty"`
	FailureCode                 string                   `json:"failure_code,omitempty"`
	Retryable                   bool                     `json:"retryable"`
	ReplayCount                 int64                    `json:"replay_count"`
	LastReplayedAt              *time.Time               `json:"last_replayed_at,omitempty"`
}

type EventReceiptExecutionResponse struct {
	InvocationID             string     `json:"invocation_id"`
	State                    string     `json:"state"`
	Attempts                 int        `json:"attempts"`
	ReplayGeneration         int64      `json:"replay_generation"`
	NextAttemptAt            *time.Time `json:"next_attempt_at,omitempty"`
	CreatedAt                time.Time  `json:"created_at"`
	CompletedAt              *time.Time `json:"completed_at,omitempty"`
	LastError                string     `json:"last_error,omitempty"`
	ReplayedFromInvocationID string     `json:"replayed_from_invocation_id,omitempty"`
}

// Recovery describes retained generic replays without replacing the original
// failure. Counts may decrease as execution records expire independently.
type EventReceiptRecoveryResponse struct {
	RetainedReplayCount int64                          `json:"retained_replay_count"`
	LatestReplay        *EventReceiptExecutionResponse `json:"latest_replay"`
	HistoryURL          string                         `json:"history_url"`
}

type EventReceiptReplayHistoryResponse struct {
	EventSource          string                          `json:"event_source"`
	EventID              string                          `json:"event_id"`
	SubscriptionID       string                          `json:"subscription_id"`
	OriginalInvocationID string                          `json:"original_invocation_id"`
	Replays              []EventReceiptExecutionResponse `json:"replays"`
	NextAfter            string                          `json:"next_after,omitempty"`
}

type InvocationAttemptResponse struct {
	ID               int64      `json:"id"`
	InvocationID     string     `json:"invocation_id"`
	ReplayGeneration int64      `json:"replay_generation"`
	Attempt          int        `json:"attempt"`
	StartedAt        time.Time  `json:"started_at"`
	FinishedAt       *time.Time `json:"finished_at,omitempty"`
	Outcome          string     `json:"outcome"`
	ErrorDetail      string     `json:"error_detail,omitempty"`
	NextAttemptAt    *time.Time `json:"next_attempt_at,omitempty"`
	RetainUntil      time.Time  `json:"retain_until"`
}

type EventReceiptAttemptHistoryResponse struct {
	EventSource          string                      `json:"event_source"`
	EventID              string                      `json:"event_id"`
	SubscriptionID       string                      `json:"subscription_id"`
	OriginalInvocationID string                      `json:"original_invocation_id"`
	Coverage             string                      `json:"coverage"`
	Attempts             []InvocationAttemptResponse `json:"attempts"`
	NextAfter            string                      `json:"next_after,omitempty"`
}

type EventReceiptCancellationResponse struct {
	ReceiptID      string    `json:"receipt_id"`
	CancelledCount int64     `json:"cancelled_count"`
	CreatedAt      time.Time `json:"created_at"`
}

type EventReceiptRecoveryAction struct {
	Kind   string                           `json:"kind"`
	Method string                           `json:"method"`
	URL    string                           `json:"url"`
	Body   *ReplayEventFanoutFailureRequest `json:"body,omitempty"`
}

// AppHealthResponse describes observed HTTP serving health in one scope.
// Unknown evidence is explicit; this is not an uptime or reachability guarantee.
type AppHealthResponse struct {
	ProjectID            string             `json:"project_id,omitempty"`
	EnvironmentID        string             `json:"environment_id,omitempty"`
	AppID                string             `json:"app_id"`
	Status               string             `json:"status"`
	Phase                string             `json:"phase"`
	Summary              string             `json:"summary"`
	Scope                string             `json:"scope"`
	EvaluatedAt          string             `json:"evaluated_at"`
	ValidForSeconds      int                `json:"valid_for_seconds"`
	MetricsAsOf          string             `json:"metrics_as_of,omitempty"`
	ServingDeploymentIDs []string           `json:"serving_deployment_ids"`
	LatestDeploymentID   string             `json:"latest_deployment_id,omitempty"`
	Capacity             AppHealthCapacity  `json:"capacity"`
	Checks               []AppHealthCheck   `json:"checks"`
	Requests             *AppHealthRequests `json:"requests,omitempty"`
	Triage               *AppHealthTriage   `json:"triage,omitempty"`
}

type AppHealthCapacity struct {
	Known    bool `json:"known"`
	Required int  `json:"required"`
	Ready    int  `json:"ready"`
	Starting int  `json:"starting"`
	Unready  int  `json:"unready"`
	Unknown  int  `json:"unknown"`
}

// Code and Action are stable, safe identifiers for clients. Detail never
// includes deployment errors, probe responses, node addresses or backend errors.
type AppHealthCheck struct {
	Code              string             `json:"code"`
	Status            string             `json:"status"`
	Detail            string             `json:"detail"`
	Reason            string             `json:"reason,omitempty"`
	Action            string             `json:"action,omitempty"`
	DeploymentID      string             `json:"deployment_id,omitempty"`
	Findings          []AppHealthFinding `json:"findings,omitempty"`
	FindingsTruncated bool               `json:"findings_truncated,omitempty"`
}

// Findings retain independent readiness failures. ObservedAt is the recorded
// transition or last node heartbeat, not a claim that a new probe was made.
type AppHealthFinding struct {
	Reason       string `json:"reason"`
	Status       string `json:"status"`
	Detail       string `json:"detail"`
	DeploymentID string `json:"deployment_id"`
	InstanceID   string `json:"instance_id"`
	Source       string `json:"source"`
	ObservedAt   string `json:"observed_at,omitempty"`
}

// Counts are confirmed only when Known is true. Coverage is limited to the
// current serving deployment IDs, never every environment of the app.
type AppHealthRequests struct {
	Known         bool                   `json:"known"`
	Coverage      string                 `json:"coverage"`
	WindowSeconds int                    `json:"window_seconds"`
	DeploymentIDs []string               `json:"deployment_ids"`
	RequestCount  int64                  `json:"request_count"`
	ServerErrors  int64                  `json:"server_errors"`
	ErrorRatePct  float64                `json:"error_rate_pct"`
	Policy        AppHealthRequestPolicy `json:"policy"`
}

type AppHealthRequestPolicy struct {
	MinimumRequests       int64   `json:"minimum_requests"`
	MinimumServerErrors   int64   `json:"minimum_server_errors"`
	WarningErrorRatePct   float64 `json:"warning_error_rate_pct"`
	UnhealthyErrorRatePct float64 `json:"unhealthy_error_rate_pct"`
}

// History contains sampled observations, not exact incident start/end times.
// Latest retains its original timestamp; CollectorFresh never refreshes it.
type AppHealthHistoryPage struct {
	AppID           string                  `json:"app_id"`
	Scope           string                  `json:"scope"`
	Entries         []AppHealthHistoryEntry `json:"entries"`
	NextCursor      string                  `json:"next_cursor,omitempty"`
	Latest          *AppHealthResponse      `json:"latest,omitempty"`
	CollectorFresh  bool                    `json:"collector_fresh"`
	IntervalSeconds int                     `json:"interval_seconds"`
}

type AppHealthHistoryEntry struct {
	ID             string            `json:"id"`
	Kind           string            `json:"kind"`
	ObservedAt     string            `json:"observed_at"`
	PreviousStatus string            `json:"previous_status,omitempty"`
	Assessment     AppHealthResponse `json:"assessment"`
}

// AppHealthChangedWebhookPayload describes sampled status changes. Unknown
// transitions are confidence changes, never confirmed outages or recoveries.
type AppHealthChangedWebhookPayload struct {
	Version              int      `json:"version"`
	AppID                string   `json:"app_id"`
	Scope                string   `json:"scope"`
	TransitionID         string   `json:"transition_id"`
	TransitionObservedAt string   `json:"transition_observed_at"`
	PreviousStatus       string   `json:"previous_status"`
	Status               string   `json:"status"`
	Change               string   `json:"change"`
	Phase                string   `json:"phase"`
	EvaluatedAt          string   `json:"evaluated_at"`
	QueuedAt             string   `json:"queued_at"`
	Coalesced            bool     `json:"coalesced"`
	CooldownSeconds      int      `json:"cooldown_seconds"`
	LatestDeploymentID   string   `json:"latest_deployment_id,omitempty"`
	ServingDeploymentIDs []string `json:"serving_deployment_ids"`
	HistoryPath          string   `json:"history_path"`
}

// Event publication and recovery notification wire contracts.
type AppEventPublicationVerification struct {
	Acceptance         string                `json:"acceptance,omitempty"`
	ExpectedAcceptedAt *time.Time            `json:"expected_accepted_at,omitempty"`
	AppID              string                `json:"app_id"`
	Source             string                `json:"source"`
	EventID            string                `json:"event_id"`
	ObservedAt         time.Time             `json:"observed_at"`
	Status             string                `json:"status"`
	Reason             string                `json:"reason,omitempty"`
	ReceiptURL         string                `json:"receipt_url"`
	Receipt            *PublishEventResponse `json:"receipt,omitempty"`
}

type AppEventPublishStatusResponse struct {
	Acceptance         string                `json:"acceptance,omitempty"`
	ExpectedAcceptedAt *time.Time            `json:"expected_accepted_at,omitempty"`
	AppID              string                `json:"app_id"`
	Source             string                `json:"source"`
	EventID            string                `json:"event_id"`
	ObservedAt         time.Time             `json:"observed_at"`
	Status             string                `json:"status"`
	Reason             string                `json:"reason,omitempty"`
	ReceiptURL         string                `json:"receipt_url"`
	Receipt            *PublishEventResponse `json:"receipt,omitempty"`
	Evidence           *EventReceiptResponse `json:"evidence,omitempty"`
}

type AppPublishEventRequest struct {
	// ExpectedAppID fences slug reuse when set.
	ExpectedAppID string          `json:"expected_app_id,omitempty"`
	Key           string          `json:"key"`
	Type          string          `json:"type"`
	Data          json.RawMessage `json:"data"`
	Time          *time.Time      `json:"time,omitempty"`
	SchemaVersion string          `json:"schemaversion,omitempty"`
	// Environment is the slug of the app's project environment the event
	// belongs to (ADR-20261104120000); omitted is production.
	Environment string `json:"environment,omitempty"`
}

type AppPublishEventResponse struct {
	AppID     string               `json:"app_id"`
	Source    string               `json:"source"`
	Duplicate bool                 `json:"duplicate"`
	Receipt   PublishEventResponse `json:"receipt"`
}

type EventRecoveryNotification struct {
	Kind                   string                              `json:"kind"`
	Event                  string                              `json:"event,omitempty"`
	EventID                string                              `json:"event_id,omitempty"`
	CaptureStatus          string                              `json:"capture_status"`
	CapturedAt             *time.Time                          `json:"captured_at,omitempty"`
	EvidenceSource         string                              `json:"evidence_source"`
	RecipientsKnown        bool                                `json:"recipients_known"`
	SelectedRecipientCount *int64                              `json:"selected_recipient_count,omitempty"`
	CountsComplete         bool                                `json:"counts_complete"`
	AcknowledgementStatus  string                              `json:"acknowledgement_status"`
	PendingCount           int64                               `json:"pending_count"`
	InFlightCount          int64                               `json:"in_flight_count"`
	SucceededCount         int64                               `json:"succeeded_count"`
	FailedCount            int64                               `json:"failed_count"`
	DeadCount              int64                               `json:"dead_count"`
	AwaitingRelayCount     int64                               `json:"awaiting_relay_count"`
	UnknownCount           int64                               `json:"unknown_count"`
	Receivers              []EventRecoveryNotificationReceiver `json:"receivers"`
}

type EventRecoveryNotificationHealthCounts struct {
	CountsComplete  bool  `json:"counts_complete"`
	OverdueJobs     int64 `json:"overdue_jobs"`
	DeadJobs        int64 `json:"dead_jobs"`
	UnknownJobs     int64 `json:"unknown_jobs"`
	NoReceiversJobs int64 `json:"no_receivers_jobs"`
}

type EventRecoveryNotificationJobHealth struct {
	JobID                    string     `json:"job_id"`
	Kind                     string     `json:"kind"`
	Event                    string     `json:"event,omitempty"`
	CaptureStatus            string     `json:"capture_status"`
	AcknowledgementStatus    string     `json:"acknowledgement_status"`
	EvidenceSource           string     `json:"evidence_source"`
	CapturedAt               *time.Time `json:"captured_at,omitempty"`
	UnacknowledgedAgeSeconds *float64   `json:"unacknowledged_age_seconds,omitempty"`
	Overdue                  bool       `json:"overdue"`
	Dead                     bool       `json:"dead"`
	Unknown                  bool       `json:"unknown"`
	NoReceivers              bool       `json:"no_receivers"`
}

type EventRecoveryNotificationReceiver struct {
	WebhookID         string     `json:"webhook_id"`
	ReceiverAvailable bool       `json:"receiver_available"`
	DeliveryID        string     `json:"delivery_id,omitempty"`
	Status            string     `json:"status"`
	Attempt           int        `json:"attempt"`
	ReplayGeneration  int        `json:"replay_generation"`
	LastResponseCode  int        `json:"last_response_code"`
	NextAttemptAt     *time.Time `json:"next_attempt_at,omitempty"`
	DeliveredAt       *time.Time `json:"delivered_at,omitempty"`
	AttemptsPath      string     `json:"attempts_path,omitempty"`
	RetryPath         string     `json:"retry_path,omitempty"`
}

type EventRecoveryNotificationRetryBacklog struct {
	AppID        string                                         `json:"app_id"`
	ObservedAt   time.Time                                      `json:"observed_at"`
	JobsScanned  int                                            `json:"jobs_scanned"`
	CountsScope  string                                         `json:"counts_scope"`
	Totals       EventRecoveryNotificationRetryHistoryTotals    `json:"totals"`
	MatchedCount int                                            `json:"matched_count"`
	Requests     []EventRecoveryNotificationRetryBacklogRequest `json:"requests"`
	NextCursor   string                                         `json:"next_cursor,omitempty"`
}

type EventRecoveryNotificationRetryBacklogRequest struct {
	JobID            string                                        `json:"job_id"`
	JobCreatedAt     time.Time                                     `json:"job_created_at"`
	Summary          EventRecoveryNotificationRetryDecisionSummary `json:"summary"`
	DetailPath       string                                        `json:"detail_path"`
	RetryPreviewPath string                                        `json:"retry_preview_path"`
}

type EventRecoveryNotificationRetryCandidate struct {
	Kind             string `json:"kind"`
	WebhookID        string `json:"webhook_id"`
	DeliveryID       string `json:"delivery_id,omitempty"`
	ReplayGeneration int    `json:"replay_generation"`
	Status           string `json:"status"`
	Eligible         bool   `json:"eligible"`
	Reason           string `json:"reason,omitempty"`
}

type EventRecoveryNotificationRetryDecision struct {
	Target                  EventRecoveryNotificationRetryTarget `json:"target"`
	State                   string                               `json:"state"`
	Reason                  string                               `json:"reason,omitempty"`
	ReplayGeneration        *int                                 `json:"replay_generation,omitempty"`
	RetryOutcome            string                               `json:"retry_outcome"`
	RetainedAttemptCount    int                                  `json:"retained_attempt_count"`
	AttemptCountComplete    bool                                 `json:"attempt_count_complete"`
	CompletedAt             *time.Time                           `json:"completed_at,omitempty"`
	CurrentDeliveryStatus   string                               `json:"current_delivery_status"`
	CurrentReplayGeneration *int                                 `json:"current_replay_generation,omitempty"`
}

type EventRecoveryNotificationRetryDecisionDetail struct {
	JobID                   string                                   `json:"job_id"`
	AppID                   string                                   `json:"app_id"`
	RequestID               string                                   `json:"request_id"`
	DecidedAt               time.Time                                `json:"decided_at"`
	CurrentStatusObservedAt time.Time                                `json:"current_status_observed_at"`
	Decisions               []EventRecoveryNotificationRetryDecision `json:"decisions"`
}

type EventRecoveryNotificationRetryDecisionSummary struct {
	RequestID        string     `json:"request_id"`
	DecidedAt        time.Time  `json:"decided_at"`
	TargetCount      int        `json:"target_count"`
	QueuedCount      int        `json:"queued_count"`
	SkippedCount     int        `json:"skipped_count"`
	SucceededCount   int        `json:"succeeded_count"`
	FailedCount      int        `json:"failed_count"`
	PendingCount     int        `json:"pending_count"`
	UnknownCount     int        `json:"unknown_count"`
	Status           string     `json:"status"`
	EvidenceComplete bool       `json:"evidence_complete"`
	CompletedAt      *time.Time `json:"completed_at,omitempty"`
}

type EventRecoveryNotificationRetryHistory struct {
	JobID        string                                          `json:"job_id"`
	AppID        string                                          `json:"app_id"`
	ObservedAt   time.Time                                       `json:"observed_at"`
	Decisions    []EventRecoveryNotificationRetryDecisionSummary `json:"decisions"`
	MatchedCount int                                             `json:"matched_count"`
	Totals       EventRecoveryNotificationRetryHistoryTotals     `json:"totals"`
}

type EventRecoveryNotificationRetryHistoryTotals struct {
	RequestCount            int `json:"request_count"`
	SucceededCount          int `json:"succeeded_count"`
	FailedCount             int `json:"failed_count"`
	PendingCount            int `json:"pending_count"`
	InconclusiveCount       int `json:"inconclusive_count"`
	IncompleteEvidenceCount int `json:"incomplete_evidence_count"`
}

type EventRecoveryNotificationRetryPreview struct {
	JobID          string                                    `json:"job_id"`
	AppID          string                                    `json:"app_id"`
	ObservedAt     time.Time                                 `json:"observed_at"`
	CountsComplete bool                                      `json:"counts_complete"`
	Receivers      []EventRecoveryNotificationRetryCandidate `json:"receivers"`
}

type EventRecoveryNotificationRetryRequest struct {
	RequestID string                                 `json:"request_id"`
	Targets   []EventRecoveryNotificationRetryTarget `json:"targets"`
}

type EventRecoveryNotificationRetryResponse struct {
	JobID     string                                 `json:"job_id"`
	AppID     string                                 `json:"app_id"`
	RequestID string                                 `json:"request_id"`
	DecidedAt time.Time                              `json:"decided_at"`
	Results   []EventRecoveryNotificationRetryResult `json:"results"`
}

type EventRecoveryNotificationRetryResult struct {
	Target           EventRecoveryNotificationRetryTarget `json:"target"`
	State            string                               `json:"state"`
	Reason           string                               `json:"reason,omitempty"`
	ReplayGeneration *int                                 `json:"replay_generation,omitempty"`
}

type EventRecoveryNotificationRetryTarget struct {
	Kind                     string `json:"kind"`
	WebhookID                string `json:"webhook_id"`
	DeliveryID               string `json:"delivery_id"`
	ExpectedReplayGeneration *int   `json:"expected_replay_generation"`
}

type EventRecoveryNotifications struct {
	JobID         string                      `json:"job_id"`
	AppID         string                      `json:"app_id"`
	AppSlug       string                      `json:"app_slug"`
	ObservedAt    time.Time                   `json:"observed_at"`
	ReceiverLimit int                         `json:"receiver_limit"`
	Notifications []EventRecoveryNotification `json:"notifications"`
}

type EventRecoveryNotificationsHealth struct {
	Coverage            string                                `json:"coverage"`
	ObservedJobs        int64                                 `json:"observed_jobs"`
	CountsComplete      bool                                  `json:"counts_complete"`
	JobLimit            int                                   `json:"job_limit"`
	OverdueGraceSeconds int64                                 `json:"overdue_grace_seconds"`
	Admission           EventRecoveryNotificationHealthCounts `json:"admission"`
	Execution           EventRecoveryNotificationHealthCounts `json:"execution"`
	Jobs                []EventRecoveryNotificationJobHealth  `json:"jobs"`
}

type EventRecoveryNotificationRetryBacklogTotals struct {
	RequestCount            int `json:"request_count"`
	SucceededCount          int `json:"succeeded_count"`
	FailedCount             int `json:"failed_count"`
	PendingCount            int `json:"pending_count"`
	InconclusiveCount       int `json:"inconclusive_count"`
	IncompleteEvidenceCount int `json:"incomplete_evidence_count"`
}

// DeploymentSubmissionReceipt is immutable acceptance evidence for a saved attempt.
type DeploymentSubmissionReceipt struct {
	AttemptID    string    `json:"attempt_id"`
	AppID        string    `json:"app_id"`
	DeploymentID string    `json:"deployment_id"`
	AcceptedAt   time.Time `json:"accepted_at"`
}

// DeploymentStagingSnapshot binds the app policy group to a monotonic revision.
type DeploymentStagingSnapshot struct {
	AppID              string                     `json:"app_id"`
	Revision           int64                      `json:"revision"`
	LatestDeploymentID string                     `json:"latest_deployment_id"`
	Settings           map[string]json.RawMessage `json:"settings"`
}

type DeploymentStagingRequest struct {
	SessionID            string                     `json:"session_id"`
	Operation            string                     `json:"operation"`
	ExpectedAppID        string                     `json:"expected_app_id"`
	ExpectedDeploymentID string                     `json:"expected_deployment_id"`
	ExpectedRevision     int64                      `json:"expected_revision"`
	Before               map[string]json.RawMessage `json:"before"`
	Desired              map[string]json.RawMessage `json:"desired"`
}

type DeploymentStagingReceipt struct {
	SessionID string `json:"session_id"`
	AppID     string `json:"app_id"`
	Status    string `json:"status"`
	Revision  int64  `json:"revision"`
}

// DeploymentCronConfig is the closed, non-secret scheduling intent for an HTTP cron.
type DeploymentCronConfig struct {
	ID            string `json:"id"`
	Schedule      string `json:"schedule"`
	Path          string `json:"path"`
	Enabled       bool   `json:"enabled"`
	Timezone      string `json:"timezone"`
	SkipIfRunning bool   `json:"skip_if_running"`
}

type DeploymentCronStagingSnapshot struct {
	AppID              string                 `json:"app_id"`
	Revision           int64                  `json:"revision"`
	LatestDeploymentID string                 `json:"latest_deployment_id"`
	Crons              []DeploymentCronConfig `json:"crons"`
	// Environment is the non-production environment the snapshot reads;
	// omitted for production (ADR-20261104120000).
	Environment string `json:"environment,omitempty"`
}

type DeploymentCronStagingRequest struct {
	UploadID             string                 `json:"upload_id,omitempty"`
	SessionID            string                 `json:"session_id"`
	Operation            string                 `json:"operation"`
	ExpectedAppID        string                 `json:"expected_app_id"`
	ExpectedDeploymentID string                 `json:"expected_deployment_id"`
	ExpectedRevision     int64                  `json:"expected_revision"`
	Before               []DeploymentCronConfig `json:"before"`
	Desired              []DeploymentCronConfig `json:"desired"`
	// Environment stages the manifest's HTTP crons into a non-production
	// environment; omitted for production. Only the deferred operations
	// (prepare, cancel, track_upload) take one (ADR-20261104120000).
	Environment string `json:"environment,omitempty"`
}

// EventRoutingRecoveryExpectation pins a reviewed automation routing attempt.
type EventRoutingRecoveryExpectation struct {
	WorkflowName     string `json:"workflow_name"`
	PublishedVersion int64  `json:"published_version"`
	ReplayCount      int64  `json:"replay_count"`
	Generation       *int64 `json:"generation,omitempty"`
}

func (e EventRoutingRecoveryExpectation) Valid() bool {
	return strings.TrimSpace(e.WorkflowName) != "" && e.PublishedVersion > 0 && e.ReplayCount >= 0 && (e.Generation == nil || *e.Generation >= 0)
}

// SelectedTraceApp binds an explicit native selection to an immutable app ID.
type SelectedTraceApp struct {
	ID   string `json:"id"`
	Slug string `json:"slug"`
}

// SelectedTraceRequest contains only retained request metadata, never spans.
type SelectedTraceRequest struct {
	AppID        string `json:"app_id"`
	ID           string `json:"id"`
	DeploymentID string `json:"deployment_id,omitempty"`
	Route        string `json:"route"`
	Method       string `json:"method"`
	Status       int    `json:"status"`
	LatencyMS    int    `json:"latency_ms"`
	Count        int    `json:"count"`
	ColdBoot     bool   `json:"cold_boot"`
	ReceivedAt   string `json:"received_at"`
}

// SelectedTraceInvocation omits headers, payloads, results and queue names.
type SelectedTraceInvocation struct {
	AppID       string `json:"app_id"`
	ID          string `json:"id"`
	Source      string `json:"source"`
	State       string `json:"state"`
	Attempts    int    `json:"attempts"`
	CreatedAt   string `json:"created_at"`
	StartedAt   string `json:"started_at,omitempty"`
	CompletedAt string `json:"completed_at,omitempty"`
}

// SelectedTraceLookupResponse is separate from the account-wide trace DTO.
// Each source has its own bound, status and live-read truncation flag.
type SelectedTraceLookupResponse struct {
	Selection            string                    `json:"selection"`
	TraceID              string                    `json:"trace_id"`
	Apps                 []SelectedTraceApp        `json:"apps"`
	GeneratedAt          string                    `json:"generated_at"`
	Limit                int                       `json:"limit"`
	RequestWindowStart   string                    `json:"request_window_start"`
	RequestWindowEnd     string                    `json:"request_window_end"`
	RequestRetentionDays int                       `json:"request_retention_days"`
	Requests             []SelectedTraceRequest    `json:"requests"`
	RequestsStatus       string                    `json:"requests_status"`
	RequestsTruncated    bool                      `json:"requests_truncated"`
	Invocations          []SelectedTraceInvocation `json:"invocations"`
	InvocationsStatus    string                    `json:"invocations_status"`
	InvocationsTruncated bool                      `json:"invocations_truncated"`
	Partial              bool                      `json:"partial"`
}

// validMCPJWTAudience accepts exactly one audience: the canonical resource
// (RFC 8707), or the audience the policy declares for an external issuer
// (MCPResourcePolicy.Audience, ADR-20261123192254).
func validMCPJWTAudience(audience []string, p *MCPResourcePolicy) bool {
	return len(audience) == 1 && (audience[0] == p.Resource || p.Audience != "" && audience[0] == p.Audience)
}

// AppNameReportResponse is GET /v1/admin/app-names/report: the existing apps
// whose names an app name blocklist matches. source is "live"
// (app_name_blocklist) or "preview" (the request's ?blocklist=). Nothing is
// changed; truncated means more apps matched than were listed.
type AppNameReportResponse struct {
	Source    string               `json:"source"`
	Entries   int                  `json:"entries"`
	Matches   []AppNameReportMatch `json:"matches"`
	Truncated bool                 `json:"truncated"`
}

// AppNameReportMatch is one existing app a blocklist entry matches.
type AppNameReportMatch struct {
	Slug      string `json:"slug"`
	AppID     string `json:"app_id"`
	AccountID string `json:"account_id"`
	OrgID     string `json:"org_id,omitempty"`
	Status    string `json:"status"`
	Entry     string `json:"entry"`
}
