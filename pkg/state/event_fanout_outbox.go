package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/workpolicy"
)

// PublishedEventWork is one durable fanout receipt. A claim token prevents a
// worker whose lease expired from acknowledging another worker's claim.
type PublishedEventWork struct {
	ID           int64
	Payload      []byte
	StorageBytes int64
	// A nil database snapshot marks a receipt accepted before the snapshot
	// migration. SnapshotCaptured distinguishes it from an empty recipient set.
	RecipientSnapshot []PublishedEventRecipient
	SnapshotCaptured  bool
	RecipientProgress map[string]PublishedEventRecipientProgress
	ClaimToken        string
	Attempts          int
	AvailableAt       time.Time
	CreatedAt         time.Time
	LeaseUntil        time.Time
	Delivered         bool
	DeliveredAt       time.Time
	RecipientClaims   bool
	routingRecipients map[string]*PublishedEventRecipientWork
	replayRecipients  map[string]PublishedEventRecipient
}

// PublishedEventRecipient is an immutable source/type candidate captured when
// the event was accepted. The data filter is evaluated by the scheduler.
type PublishedEventRecipient struct {
	AcknowledgmentLeaseSeconds int                          `json:"acknowledgment_lease_seconds,omitempty"`
	SchemaVersions             []string                     `json:"schema_versions,omitempty"`
	DeliveryAgeOverride        bool                         `json:"delivery_age_override,omitempty"`
	RoutingRetryPolicy         *api.EventRoutingRetryPolicy `json:"routing_retry_policy,omitempty"`
	WebhookEndpointID          string                       `json:"webhook_endpoint_id,omitempty"`
	// WebhookProvider preserves provider-specific event-source identity in the
	// immutable fanout snapshot. Empty legacy values mean Stripe.
	WebhookProvider InboundWebhookProvider `json:"webhook_provider,omitempty"`
	// Workflow is an acceptance-time definition; absent for ordinary subscriptions.
	Workflow             json.RawMessage                    `json:"workflow,omitempty"`
	DeploymentID         string                             `json:"deployment_id,omitempty"`
	ID                   string                             `json:"id"`
	AccountID            string                             `json:"account_id"`
	AppID                string                             `json:"app_id"`
	PlatformTenantID     string                             `json:"platform_tenant_id,omitempty"`
	Source               string                             `json:"source"`
	Type                 string                             `json:"type"`
	Filter               json.RawMessage                    `json:"filter"`
	WorkSnapshotCaptured bool                               `json:"work_snapshot_captured,omitempty"`
	Work                 *PublishedEventWorkBindingSnapshot `json:"work,omitempty"`
	ObjectNotification   *ObjectNotificationSnapshot        `json:"object_notification,omitempty"`
	// DeploymentScope and EnvironmentID are the subscription's environment
	// (ADR-20261104120000); empty is production. Delivery runs the work in
	// that environment.
	DeploymentScope string `json:"deployment_scope,omitempty"`
	EnvironmentID   string `json:"environment_id,omitempty"`
}

// PublishedEventWorkBindingSnapshot keeps event routing stable when a binding
// changes after the event was accepted. Old snapshots have no captured flag
// and continue to use the live binding for backward compatibility.
type PublishedEventWorkBindingSnapshot struct {
	PolicyName       string `json:"policy_name"`
	KeySelector      string `json:"key_selector"`
	FairnessSelector string `json:"fairness_selector,omitempty"`
	Action           string `json:"action"`
	Ordered          bool   `json:"ordered,omitempty"`
	RoutingOrder     int64  `json:"routing_order,omitempty"`
	// Nil on receipts accepted before policy snapshots were introduced.
	Policy *PublishedEventWorkPolicySnapshot `json:"policy,omitempty"`
}

// PublishedEventWorkPolicySnapshot preserves the admission settings of an
// accepted event even if the named policy changes or is removed before fanout.
type PublishedEventWorkPolicySnapshot struct {
	Revision                 int64                     `json:"revision"`
	MaxRunningPerKey         int                       `json:"max_running_per_key"`
	MaxRunningPerFairnessKey int                       `json:"max_running_per_fairness_key"`
	PendingUpdates           workpolicy.PendingUpdates `json:"pending_updates"`
	DebounceMS               int64                     `json:"debounce_ms"`
	ExpiresAfterMS           int64                     `json:"expires_after_ms"`
}

func snapshotPublishedEventWorkPolicy(record AppWorkPolicy) *PublishedEventWorkPolicySnapshot {
	return &PublishedEventWorkPolicySnapshot{
		Revision: record.Revision, MaxRunningPerKey: record.Policy.MaxRunningPerKey,
		MaxRunningPerFairnessKey: record.Policy.MaxRunningPerFairnessKey,
		PendingUpdates:           record.Policy.PendingUpdates,
		DebounceMS:               record.Policy.Debounce.Milliseconds(),
		ExpiresAfterMS:           record.Policy.ExpiresAfter.Milliseconds(),
	}
}

func (snapshot PublishedEventWorkPolicySnapshot) EffectivePolicy(name string) (workpolicy.Policy, error) {
	policy := workpolicy.Policy{
		Name: name, MaxRunningPerKey: snapshot.MaxRunningPerKey,
		MaxRunningPerFairnessKey: snapshot.MaxRunningPerFairnessKey,
		PendingUpdates:           snapshot.PendingUpdates,
		Debounce:                 time.Duration(snapshot.DebounceMS) * time.Millisecond,
		ExpiresAfter:             time.Duration(snapshot.ExpiresAfterMS) * time.Millisecond,
	}
	if snapshot.Revision < 1 {
		return workpolicy.Policy{}, fmt.Errorf("event work policy snapshot has invalid revision")
	}
	if err := policy.Validate(); err != nil {
		return workpolicy.Policy{}, err
	}
	return policy, nil
}

// PublishedEventRecipientProgress records scheduler-side fanout progress for
// one candidate. Invocation execution retries are tracked on the invocation.
type PublishedEventRecipientProgress struct {
	DeliveryAgeOverride   bool       `json:"delivery_age_override,omitempty"`
	RetrySpentMS          int64      `json:"retry_spent_ms,omitempty"`
	RetryGeneration       int64      `json:"retry_generation,omitempty"`
	FilterReason          string     `json:"filter_reason,omitempty"`
	FilterReasonCode      string     `json:"filter_reason_code,omitempty"`
	RetryStopReason       string     `json:"retry_stop_reason,omitempty"`
	DeliveryControlReason string     `json:"delivery_control_reason,omitempty"`
	CapacityDeferrals     int        `json:"capacity_deferrals,omitempty"`
	CapacityScope         string     `json:"capacity_scope,omitempty"`
	NextAttemptAt         *time.Time `json:"next_attempt_at,omitempty"`
	State                 string     `json:"state"`
	Attempts              int        `json:"attempts"`
	FailureCode           string     `json:"failure_code,omitempty"`
	Retryable             bool       `json:"retryable,omitempty"`
	LastError             string     `json:"last_error,omitempty"`
	UpdatedAt             time.Time  `json:"updated_at"`
	// DeliveryID is the delivery a re-accepted event routed to when an earlier
	// acceptance's delivery still held the original identity
	// (PublishedEventReacceptanceID). Empty means the original identity.
	DeliveryID string `json:"delivery_id,omitempty"`
}

// EventFanoutFailure is a terminal routing failure recorded before an
// invocation exists. OutboxID is only used to build a stable page cursor.
type EventFanoutFailure struct {
	OutboxID       int64
	EventID        string
	EventSource    string
	EventType      string
	SubscriptionID string
	Attempts       int
	FailureCode    string
	Retryable      bool
	LastError      string
	CreatedAt      time.Time
	FailedAt       time.Time
}

// EventFanoutFailureCursor is the keyset cursor for failed recipients. One
// outbox event can contribute multiple failures, so the subscription ID
// disambiguates rows with the same outbox ID.
type EventFanoutFailureCursor struct {
	CreatedAt      time.Time
	OutboxID       int64
	SubscriptionID string
}

// EventFanoutAttempt records one routing outcome or an operator replay
// request for a captured event recipient. The mutable recipient progress is
// still the scheduler checkpoint; these rows retain the inspection history.
type EventFanoutAttempt struct {
	FilterReason      string `json:"filter_reason,omitempty"`
	FilterReasonCode  string `json:"filter_reason_code,omitempty"`
	RetryStopReason   string
	ID                int64
	OutboxID          int64
	AppID             string
	EventID           string
	EventSource       string
	EventType         string
	SubscriptionID    string
	Action            string
	State             string
	Attempts          int
	FailureCode       string
	Retryable         bool
	LastError         string
	OccurredAt        time.Time
	CapacityScope     string
	CapacityDeferrals int64
	DetailsTruncated  bool
	HistoryBytes      int64
}

type EventFanoutAttemptCursor struct {
	ID int64
}

const (
	EventFanoutAttemptActionAttempt  = "fanout_attempt"
	EventFanoutAttemptActionReplay   = "operator_replay"
	EventFanoutAttemptActionBackfill = "backfill_attempt"
)

// EventFanoutReplayBatch reports a bounded operator replay. HasMore means
// retryable terminal recipients remain and may become eligible after an
// in-progress event fanout settles.
type EventFanoutReplayBatch struct {
	Replayed int
	HasMore  bool
}

const (
	PublishedEventRecipientPending  = "pending"
	PublishedEventRecipientFiltered = "filtered"
	PublishedEventRecipientEnqueued = "enqueued"
	PublishedEventRecipientFailed   = "failed"
)

// Event fanout failure codes are a stable operator-facing classification.
const (
	EventFanoutFailureCodeUnknown                 = "unknown"
	EventFanoutFailureCodeInvalidSubscription     = "invalid_subscription"
	EventFanoutFailureCodeTargetUnavailable       = "target_unavailable"
	EventFanoutFailureCodeTargetLookupFailed      = "target_lookup_failed"
	EventFanoutFailureCodeInvocationEnqueueFailed = "invocation_enqueue_failed"
	EventFanoutFailureCodeInternal                = "internal_error"
)

type PublishedEventWorkStore interface {
	ClaimDuePublishedEvent(context.Context, time.Time) (*PublishedEventWork, error)
	FinishPublishedEvent(context.Context, int64, string, error) error
}

// PublishedEventRecipientProgressStore persists each recipient outcome while
// an event receipt is claimed, so one failed candidate cannot replay successful
// candidates after a worker restart.
type PublishedEventRecipientProgressStore interface {
	RecordPublishedEventRecipientProgress(context.Context, int64, string, string, PublishedEventRecipientProgress) error
}

// EventFanoutFailureStore exposes bounded, app-scoped inspection of terminal
// recipient failures that did not reach the invocation lifecycle.
type EventFanoutFailureStore interface {
	ListEventFanoutFailuresForApp(context.Context, string, int, EventFanoutFailureCursor, string, string) ([]EventFanoutFailure, error)
}

// EventFanoutAttemptHistoryStore exposes a bounded, event-scoped history of
// scheduler outcomes and explicit replay requests for one app's recipients.
type EventFanoutAttemptHistoryStore interface {
	ListEventFanoutAttemptsForApp(context.Context, string, int, EventFanoutAttemptCursor, string, string, string) ([]EventFanoutAttempt, error)
}

// EventFanoutReplayStore retries one terminal recipient using the exact
// acceptance-time candidate captured on the published event receipt.
type EventFanoutReplayStore interface {
	ReplayFailedPublishedEventRecipientForApp(context.Context, string, string, string, string, string) error
}

// EventFanoutReplayBatchStore requeues a bounded set of terminal recipients
// classified as retryable. Empty eventSource and eventID search the app's
// retained failure history; when either is non-empty, both scope the replay
// to one published event identity.
type EventFanoutReplayBatchStore interface {
	ReplayRetryablePublishedEventRecipientsForApp(context.Context, string, string, string, string, int) (EventFanoutReplayBatch, error)
}

// PublishedEventLease is how long a receipt or recipient claim lasts; a
// sweep renews the claims it still holds every PublishedEventLeaseRenewal
// (ADR-20261028131500). The claim queries use the same interval.
const PublishedEventLease = time.Minute
const EventFanoutReplayBatchMax = 100

// PublishedEventRetentionStore prunes settled receipts past their owner's
// plan window (ADR-20261023215834), at most limit per call.
type PublishedEventRetentionStore interface {
	PruneSettledPublishedEvents(ctx context.Context, now time.Time, limit int) (int64, error)
}

func (s *PgStore) ClaimDuePublishedEvent(ctx context.Context, now time.Time) (*PublishedEventWork, error) {
	return s.claimDuePublishedEvent(ctx, now, false)
}
func (s *PgStore) ClaimDuePublishedEventForRecipientAdoption(ctx context.Context, now time.Time) (*PublishedEventWork, error) {
	return s.claimDuePublishedEvent(ctx, now, true)
}
func (s *PgStore) claimDuePublishedEvent(ctx context.Context, now time.Time, adopt bool) (*PublishedEventWork, error) {
	row, err := sqlc.New().EventRoutingClaimReceipt(ctx, s.pool, sqlc.EventRoutingClaimReceiptParams{NowAt: pgtypeFromTime(now), ForRecipientAdoption: adopt})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("claim published event: %w", err)
	}
	return publishedEventWorkFromClaim(sqlc.EventRoutingClaimReceiptsForAdoptionRow{ID: row.ID, ClaimToken: row.ClaimToken,
		Attempts: row.Attempts, LeaseUntil: row.LeaseUntil, CreatedAt: row.CreatedAt, Payload: row.Payload,
		RecipientSnapshot: row.RecipientSnapshot, RecipientProgress: row.RecipientProgress})
}

// PublishedEventAdoptionBatchClaimStore claims up to limit receipts for
// recipient adoption in one scan, in the order that many single adoption
// claims would take them. Release returns a claim the caller did not adopt.
type PublishedEventAdoptionBatchClaimStore interface {
	ClaimDuePublishedEventsForRecipientAdoption(ctx context.Context, now time.Time, limit int) ([]*PublishedEventWork, error)
	ReleasePublishedEventAdoptionClaim(context.Context, *PublishedEventWork) error
}

func (s *PgStore) ClaimDuePublishedEventsForRecipientAdoption(ctx context.Context, now time.Time, limit int) ([]*PublishedEventWork, error) {
	if limit <= 0 {
		return nil, nil
	}
	rows, err := sqlc.New().EventRoutingClaimReceiptsForAdoption(ctx, s.pool, sqlc.EventRoutingClaimReceiptsForAdoptionParams{
		NowAt: pgtypeFromTime(now), BatchLimit: int32(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("claim published events for adoption: %w", err)
	}
	works := make([]*PublishedEventWork, 0, len(rows))
	for _, row := range rows {
		work, err := publishedEventWorkFromClaim(row)
		if err != nil {
			return nil, err
		}
		works = append(works, work)
	}
	return works, nil
}

func (s *PgStore) ReleasePublishedEventAdoptionClaim(ctx context.Context, work *PublishedEventWork) error {
	if work == nil {
		return ErrConflict
	}
	n, err := sqlc.New().EventRoutingReleaseAdoptionClaim(ctx, s.pool, sqlc.EventRoutingReleaseAdoptionClaimParams{
		ID: work.ID, ClaimToken: mustPgUUID(work.ClaimToken),
	})
	if err != nil {
		return fmt.Errorf("release published event adoption claim: %w", err)
	}
	if n == 0 {
		return ErrConflict
	}
	return nil
}

func publishedEventWorkFromClaim(row sqlc.EventRoutingClaimReceiptsForAdoptionRow) (*PublishedEventWork, error) {
	var work PublishedEventWork
	work.ID, work.ClaimToken, work.Attempts = row.ID, uuidString(row.ClaimToken), int(row.Attempts)
	work.LeaseUntil, work.CreatedAt = timeFromPgtype(row.LeaseUntil), timeFromPgtype(row.CreatedAt)
	payload, snapshot, progress := row.Payload, row.RecipientSnapshot, row.RecipientProgress
	work.Payload = payload
	if snapshot != nil {
		work.SnapshotCaptured = true
		if err := json.Unmarshal(snapshot, &work.RecipientSnapshot); err != nil {
			return nil, fmt.Errorf("decode published event recipient snapshot: %w", err)
		}
	}
	if progress != nil {
		if err := json.Unmarshal(progress, &work.RecipientProgress); err != nil {
			return nil, fmt.Errorf("decode published event recipient progress: %w", err)
		}
	}
	return &work, nil
}

func (s *PgStore) RecordPublishedEventRecipientProgress(ctx context.Context, id int64, token, recipientID string, progress PublishedEventRecipientProgress) error {
	if err := validatePublishedEventRecipientProgress(progress); err != nil {
		return err
	}
	encoded, err := json.Marshal(progress)
	if err != nil {
		return err
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin published event recipient progress: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() //nolint:errcheck
	q := sqlc.New()
	appID, err := q.EventRoutingRecordProgress(ctx, tx, sqlc.EventRoutingRecordProgressParams{
		ID: id, ClaimToken: mustPgUUID(token), SubscriptionID: recipientID, Progress: encoded,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrConflict
	}
	if err != nil {
		return fmt.Errorf("record published event recipient progress: %w", err)
	}
	if err := appendEventRecipientHistory(ctx, q, tx, id, appID, recipientID, EventFanoutAttemptActionAttempt, progress); err != nil {
		return fmt.Errorf("append published event recipient attempt: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit published event recipient progress: %w", err)
	}
	return nil
}

func validatePublishedEventRecipientProgress(progress PublishedEventRecipientProgress) error {
	switch progress.State {
	case PublishedEventRecipientPending, PublishedEventRecipientFiltered,
		PublishedEventRecipientEnqueued, PublishedEventRecipientFailed:
	default:
		return fmt.Errorf("state: invalid published event recipient state %q", progress.State)
	}
	if progress.RetrySpentMS < 0 || progress.RetryGeneration < 0 {
		return ErrInvalidArgument
	}
	if progress.FilterReason != "" && (progress.FilterReason != api.EventRoutingFilterReasonSchemaVersionMismatch || progress.State != PublishedEventRecipientFiltered) {
		return ErrInvalidArgument
	}
	switch progress.FilterReasonCode {
	case "":
	case api.EventRoutingFilterReasonContentMismatch, api.EventRoutingFilterReasonSubscriptionDisabledOrRemoved:
		if progress.State != PublishedEventRecipientFiltered || progress.FilterReason != "" {
			return ErrInvalidArgument
		}
	default:
		return ErrInvalidArgument
	}
	switch progress.RetryStopReason {
	case "", "non_retryable", "max_attempts", "max_duration", "delivery_expired":
	default:
		return ErrInvalidArgument
	}
	if progress.Attempts < 0 || progress.CapacityDeferrals < 0 {
		return fmt.Errorf("state: published event recipient attempts cannot be negative")
	}
	return nil
}

func (s *PgStore) FinishPublishedEvent(ctx context.Context, id int64, token string, routeErr error) error {
	if routeErr == nil {
		result, err := s.pool.Exec(ctx, `UPDATE event_fanout_outbox AS o SET state = 'delivered',
			delivered_at = now(), claim_token = NULL, lease_until = NULL,
			last_error = (SELECT left('subscription ' || progress.key || ': ' ||
				coalesce(progress.outcome->>'last_error', 'recipient failed'), 1024)
				FROM jsonb_each(o.recipient_progress) AS progress(key, outcome)
				WHERE progress.outcome->>'state' = 'failed'
				ORDER BY progress.key LIMIT 1)
			WHERE o.id = $1 AND o.claim_token = $2::uuid AND o.state = 'processing'`, id, token)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return ErrConflict
		}
		return nil
	}
	if errors.Is(routeErr, ErrEventDeliveryCapacity) {
		n, err := sqlc.New().EventRoutingDeferReceipt(ctx, s.pool, sqlc.EventRoutingDeferReceiptParams{ID: id, ClaimToken: mustPgUUID(token)})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrConflict
		}
		return nil
	}
	n, err := sqlc.New().EventRetryFinishReceipt(ctx, s.pool, sqlc.EventRetryFinishReceiptParams{ID: id, ClaimToken: mustPgUUID(token), LastError: routeErr.Error()})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrConflict
	}
	return nil
}

func (s *PgStore) PruneSettledPublishedEvents(ctx context.Context, now time.Time, limit int) (int64, error) {
	if limit <= 0 {
		return 0, nil
	}
	q := sqlc.New()
	now = now.UTC()
	cutoff := now.Add(-api.EventReplayBackfillJobRetention)
	plans, seconds := eventSettledRetentionPlans()
	// ADR-20261029012000: rounds repeat until the limit is spent or a round
	// removes nothing, so one account's backlog drains at up to the whole
	// limit per call, while each round still gives every due account a page.
	var removed int64
	for removed < int64(limit) {
		accounts, err := q.EventReplayBackfillPruneAccounts(ctx, s.pool, sqlc.EventReplayBackfillPruneAccountsParams{
			Plans: plans, RetentionSeconds: seconds, MaxRetentionSeconds: int64(api.EventSettledRetentionMax() / time.Second),
			JobCutoffAt: pgtypeFromTime(cutoff), NowAt: pgtypeFromTime(now), PageLimit: int32(min(limit-int(removed), api.EventReplayBackfillPruneBatch)),
		})
		if err != nil {
			return removed, fmt.Errorf("select receipt pruning accounts: %w", err)
		}
		var round int64
		for _, account := range accounts {
			if removed >= int64(limit) {
				break
			}
			n, err := s.pruneEventReceiptsForAccount(ctx, q, sqlc.EventReplayBackfillPruneEnvelopesParams{
				AccountID: account.AccountID, BeforeAt: account.BeforeAt, JobCutoffAt: pgtypeFromTime(cutoff), NowAt: pgtypeFromTime(now), PageLimit: int32(min(limit-int(removed), api.EventReplayBackfillPruneBatch)),
			})
			if err != nil {
				return removed, err
			}
			removed += n
			round += n
		}
		if round == 0 {
			break
		}
	}
	return removed, nil
}

func (s *PgStore) pruneEventReceiptsForAccount(ctx context.Context, q *sqlc.Queries, params sqlc.EventReplayBackfillPruneEnvelopesParams) (int64, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	acquired, err := q.EventReplayBackfillTryLockAccountRange(ctx, tx, params.AccountID)
	if err != nil {
		return 0, err
	}
	if !acquired {
		return 0, nil
	}
	// Acquire before taking the deletion snapshot; creation cannot add a hold
	// between this statement and commit while the account range lock is held.
	removed, err := q.EventReplayBackfillPruneEnvelopes(ctx, tx, params)
	if err != nil {
		return 0, fmt.Errorf("prune account event receipts: %w", err)
	}
	if err = tx.Commit(ctx); err != nil {
		return 0, err
	}
	return removed, nil
}

// ListEventFanoutFailuresForApp returns failed recipient outcomes newest
// first, optionally filtered by source and event ID. The app/account
// predicates are tied to the immutable acceptance-time recipient snapshot, so
// removed subscriptions remain inspectable without widening the authenticated
// app scope.
func (s *PgStore) ListEventFanoutFailuresForApp(ctx context.Context, appID string, limit int, before EventFanoutFailureCursor, eventSource, eventID string) ([]EventFanoutFailure, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.pool.Query(ctx, `SELECT o.id, o.event_id, o.source, o.event_type,
		p.key, COALESCE(NULLIF(p.outcome->>'attempts', '')::int, 0),
		COALESCE(NULLIF(p.outcome->>'failure_code', ''), 'unknown'),
		COALESCE(NULLIF(p.outcome->>'retryable', '')::boolean, false),
		COALESCE(p.outcome->>'last_error', ''), o.created_at,
		COALESCE((p.outcome->>'updated_at')::timestamptz, o.created_at)
	FROM event_fanout_outbox o
	JOIN apps a ON a.id = $1 AND a.account_id = o.account_id
	CROSS JOIN LATERAL jsonb_array_elements(COALESCE(o.recipient_snapshot, '[]'::jsonb)) AS r(recipient)
	CROSS JOIN LATERAL jsonb_each(COALESCE(o.recipient_progress, '{}'::jsonb)) AS p(key, outcome)
	WHERE o.last_error IS NOT NULL
	  AND r.recipient->>'app_id' = a.id::text
	  AND r.recipient->>'id' = p.key
	  AND p.outcome->>'state' = 'failed'
	  AND ($2 = '' OR o.source = $2)
	  AND ($3 = '' OR o.event_id = $3)
	  AND ($4::bigint = 0 OR (o.created_at, o.id, p.key) < ($5::timestamptz, $4, $6))
	ORDER BY o.created_at DESC, o.id DESC, p.key DESC
	LIMIT $7`, appID, eventSource, eventID, before.OutboxID, before.CreatedAt, before.SubscriptionID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]EventFanoutFailure, 0)
	for rows.Next() {
		var failure EventFanoutFailure
		if err := rows.Scan(&failure.OutboxID, &failure.EventID, &failure.EventSource, &failure.EventType,
			&failure.SubscriptionID, &failure.Attempts, &failure.FailureCode, &failure.Retryable,
			&failure.LastError, &failure.CreatedAt, &failure.FailedAt); err != nil {
			return nil, err
		}
		out = append(out, failure)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ListEventFanoutAttemptsForApp returns recent routing outcomes and operator
// replay requests for one event identity. The captured recipient app and
// outbox account jointly enforce the authenticated app boundary.
func (s *PgStore) ListEventFanoutAttemptsForApp(ctx context.Context, appID string, limit int, before EventFanoutAttemptCursor, eventSource, eventID, subscriptionID string) ([]EventFanoutAttempt, error) {
	return s.listEventHistory(ctx, appID, limit, before, eventSource, eventID, subscriptionID)

}

// ReplayFailedPublishedEventRecipientForApp resets only the selected terminal
// candidate. Legacy receipts must settle first; recipient-owned receipts allow
// replay while siblings route. The original recipient snapshot is kept.
func (s *PgStore) ReplayFailedPublishedEventRecipientForApp(ctx context.Context, accountID, appID, eventSource, eventID, subscriptionID string) error {
	return s.ReplayFailedPublishedEventRecipientWithAgeOverride(ctx, accountID, appID, eventSource, eventID, subscriptionID, false)
}
func (s *PgStore) ReplayFailedPublishedEventRecipientWithAgeOverride(ctx context.Context, accountID, appID, eventSource, eventID, subscriptionID string, allowExpired bool) error {
	if handled, err := s.replayClaimedEventRecipient(ctx, accountID, appID, eventSource, eventID, subscriptionID, allowExpired); handled || err != nil {
		return err
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin published event recipient replay: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() //nolint:errcheck
	var outboxID int64
	var recipientAppID string
	var priorJSON []byte
	err = tx.QueryRow(ctx, `SELECT o.id, r.recipient->>'app_id', o.recipient_progress -> $5
		FROM event_fanout_outbox AS o
		CROSS JOIN LATERAL jsonb_array_elements(COALESCE(o.recipient_snapshot, '[]'::jsonb)) AS r(recipient)
		WHERE o.account_id = $1::uuid AND o.source = $3 AND o.event_id = $4
		  AND NOT o.recipient_claims AND o.state = 'delivered'
		  AND (o.recipient_progress -> $5)->>'state' = 'failed'
		  AND r.recipient->>'app_id' = $2::text AND r.recipient->>'id' = $5
		FOR UPDATE OF o`, accountID, appID, eventSource, eventID, subscriptionID).Scan(&outboxID, &recipientAppID, &priorJSON)
	if errors.Is(err, pgx.ErrNoRows) {
		var failed bool
		err = tx.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM event_fanout_outbox AS o
			WHERE o.account_id = $1::uuid AND o.source = $3 AND o.event_id = $4
			  AND (o.recipient_progress -> $5)->>'state' = 'failed'
			  AND EXISTS (SELECT 1 FROM jsonb_array_elements(COALESCE(o.recipient_snapshot, '[]'::jsonb)) AS r(recipient)
			              WHERE r.recipient->>'app_id' = $2::text AND r.recipient->>'id' = $5)
		)`, accountID, appID, eventSource, eventID, subscriptionID).Scan(&failed)
		if err != nil {
			return fmt.Errorf("inspect published event recipient replay: %w", err)
		}
		if failed {
			return ErrConflict
		}
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("load published event recipient replay: %w", err)
	}
	if err := replayEventRecipientTx(ctx, sqlc.New(), tx, outboxID, recipientAppID, subscriptionID, priorJSON, false, time.Now().UTC(), allowExpired); err != nil {
		return fmt.Errorf("replay published event recipient: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit published event recipient replay: %w", err)
	}
	return nil
}

func normalizeEventFanoutReplayLimit(limit int) int {
	if limit <= 0 {
		return EventFanoutReplayBatchMax
	}
	if limit > EventFanoutReplayBatchMax {
		return EventFanoutReplayBatchMax
	}
	return limit
}

type publishedEventIdentity struct {
	Source           string          `json:"source"`
	ID               string          `json:"id"`
	Type             string          `json:"type"`
	SchemaVersion    string          `json:"schemaversion"`
	Data             json.RawMessage `json:"data"`
	AppID            string          `json:"appid,omitempty"`
	PlatformTenantID string          `json:"platformtenantid,omitempty"`
	TenantEventID    string          `json:"tenanteventid,omitempty"`
	Producer         string          `json:"producer,omitempty"`
	EnvironmentID    string          `json:"environmentid,omitempty"`
}

// appendEventFanoutAttemptLocked mirrors the durable attempt-history insert.
// Callers hold m.mu while changing the corresponding recipient checkpoint.
func (m *MemStore) appendEventFanoutAttemptLocked(work *PublishedEventWork, recipientID, action string, progress PublishedEventRecipientProgress) {
	var event publishedEventIdentity
	if json.Unmarshal(work.Payload, &event) != nil {
		return
	}
	var appID string
	for _, recipient := range work.RecipientSnapshot {
		if recipient.ID == recipientID {
			appID = recipient.AppID
			break
		}
	}
	if appID == "" {
		return
	}
	m.recordEventFanoutHistoryLocked(work, appID, event, recipientID, action, progress)

}

func (m *MemStore) enqueuePublishedEventLocked(subject *uuid.UUID, payload []byte, now time.Time) (bool, error) {
	if subject == nil {
		return false, fmt.Errorf("event.published requires an account subject")
	}
	var event publishedEventIdentity
	if err := json.Unmarshal(payload, &event); err != nil {
		return false, err
	}
	if event.Source == "" || event.ID == "" || event.Type == "" || len(event.Data) == 0 {
		return false, fmt.Errorf("event.published requires source, id, type and data")
	}
	key := subject.String() + "\x00" + event.Source + "\x00" + event.ID
	if previous := m.eventFanout[key]; previous != nil {
		var prior publishedEventIdentity
		_ = json.Unmarshal(previous.Payload, &prior)
		if prior.Type != event.Type || prior.SchemaVersion != event.SchemaVersion || !jsonEqual(prior.Data, event.Data) {
			return false, ErrConflict
		}
		return false, nil
	}
	if m.eventFanout == nil {
		m.eventFanout = make(map[string]*PublishedEventWork)
	}
	if (event.AppID == "") != (event.PlatformTenantID == "") {
		return false, fmt.Errorf("tenant event requires both app and platform tenant identity")
	}
	// ADR-20261104120000: mirrors enqueue_event_fanout. An event's
	// environment must be one of its account's; subscriptions receive only
	// their own environment's events, and workflows only production's.
	eventEnvironment := ""
	if event.EnvironmentID != "" {
		env, ok := m.projectEnvironments[event.EnvironmentID]
		if !ok {
			env, ok = m.projectEnvironments[canonicalMemUUID(event.EnvironmentID)]
		}
		if !ok || !sameMemUUID(env.AccountID, subject.String()) {
			return false, fmt.Errorf("event environment is not a project environment of its account: %w", ErrConflict)
		}
		eventEnvironment = env.ID
	}
	candidates := make([]EventSubscription, 0)
	if event.PlatformTenantID == "" {
		for _, subscription := range m.eventSubscriptions {
			app, exists := m.eventSubscriptionAppLocked(subscription.AppID)
			if !sameMemUUID(subscription.AccountID, subject.String()) || !subscription.Enabled || !exists || app.Status == AppDeleted ||
				subscription.EnvironmentID != eventEnvironment {
				continue
			}
			if eventSubscriptionPatternMatches(subscription.Source, event.Source) && eventSubscriptionPatternMatches(subscription.Type, event.Type) {
				candidates = append(candidates, subscription)
			}
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].CreatedAt.Equal(candidates[j].CreatedAt) {
			return candidates[i].ID < candidates[j].ID
		}
		return candidates[i].CreatedAt.Before(candidates[j].CreatedAt)
	})
	recipients := make([]PublishedEventRecipient, 0, len(candidates))
	for _, row := range candidates {
		recipient := PublishedEventRecipient{ID: row.ID, AccountID: row.AccountID,
			AppID: row.AppID, Source: row.Source, Type: row.Type, Filter: bytes.Clone(row.Filter),
			AcknowledgmentLeaseSeconds: row.AcknowledgmentLeaseSeconds, SchemaVersions: append([]string(nil), row.SchemaVersions...), WorkSnapshotCaptured: true, RoutingRetryPolicy: cloneEventRoutingRetryPolicy(row.RoutingRetryPolicy),
			DeploymentScope: row.DeploymentScope, EnvironmentID: row.EnvironmentID}
		if binding, ok := m.eventWorkBindings[row.ID]; ok {
			recipient.Work = &PublishedEventWorkBindingSnapshot{
				PolicyName: binding.PolicyName, KeySelector: binding.KeySelector,
				FairnessSelector: binding.FairnessSelector, Action: binding.Action, Ordered: binding.Ordered,
			}
			if policy, exists := m.workPolicies[memWorkPolicyKey(row.AppID, binding.PolicyName)]; exists {
				recipient.Work.Policy = snapshotPublishedEventWorkPolicy(policy)
			}
		}
		recipients = append(recipients, recipient)
	}
	if event.PlatformTenantID != "" {
		recipients = append(recipients, m.tenantWorkflowEventRecipientsLocked(subject.String(), event.AppID, event.PlatformTenantID, event.Source, event.Type)...)
	} else {
		if eventEnvironment == "" {
			recipients = append(recipients, m.workflowEventRecipientsLocked(subject.String(), event.Source, event.Type)...)
		}
		var err error
		if recipients, err = m.recipientsInProducerReachLocked(subject.String(), event.Producer, recipients); err != nil {
			return false, err
		}
	}
	// ADR-20261021210000: an app enrolled in a rehearsal never receives the
	// account's events, mirroring enqueue_event_fanout.
	kept := recipients[:0]
	for _, recipient := range recipients {
		if _, enrolled := m.scenarioActionPolicyLocked(recipient.AppID); !enrolled {
			kept = append(kept, recipient)
		}
	}
	recipients = kept
	// Mirrors enqueue_event_fanout: a platform event nobody receives is not
	// kept (ADR-614 amendment 2026-11-13, ADR-20261207230000 §2). Object
	// notifications create the entry themselves (publishObjectEventLocked).
	if len(recipients) == 0 && api.PlatformEventDropsUnreceived(event.Source) {
		return false, nil
	}
	nextID := m.eventFanoutNextID + 1
	for index := range recipients {
		work := recipients[index].Work
		if work == nil || (!work.Ordered && !m.memEventWorkLaneOrderedLocked(recipients[index].AppID, work.PolicyName)) {
			continue
		}
		selector, err := workpolicy.ParseSelector(work.KeySelector)
		if err != nil {
			continue
		}
		if _, err := selector.Resolve(json.RawMessage(payload)); err == nil {
			work.RoutingOrder = int64(nextID)
		}
	}
	var storageBytes int64
	if !strings.HasPrefix(event.Source, "gregale.") {
		snapshot, err := json.Marshal(recipients)
		if err != nil {
			return false, err
		}
		storageBytes = eventJSONStorageBytes(payload) + eventJSONStorageBytes(event.Data) + eventJSONStorageBytes(snapshot)
		usage, err := m.eventStorageUsageLocked(subject.String())
		if err != nil {
			return false, err
		}
		if err = eventStorageExceeded(usage.Limits, usage.RetainedEvents+1, usage.RetainedBytes+storageBytes); err != nil {
			return false, err
		}
	}
	if err := m.pinWorkflowEventRecipientsLocked(recipients); err != nil {
		return false, err
	}
	m.eventFanoutNextID = nextID
	m.eventFanout[key] = &PublishedEventWork{ID: nextID, Payload: bytes.Clone(payload), StorageBytes: storageBytes, RecipientSnapshot: recipients,
		SnapshotCaptured: true, RecipientProgress: make(map[string]PublishedEventRecipientProgress),
		AvailableAt: now, CreatedAt: time.Now().UTC()}
	m.captureCanaryEventLossLocked(subject.String(), key, nextID, payload)
	return true, nil
}

func jsonEqual(a, b []byte) bool {
	var left, right any
	leftDecoder := json.NewDecoder(bytes.NewReader(a))
	leftDecoder.UseNumber()
	rightDecoder := json.NewDecoder(bytes.NewReader(b))
	rightDecoder.UseNumber()
	if leftDecoder.Decode(&left) != nil || rightDecoder.Decode(&right) != nil {
		return false
	}
	canonicalLeft, _ := json.Marshal(left)
	canonicalRight, _ := json.Marshal(right)
	return bytes.Equal(canonicalLeft, canonicalRight)
}

func (m *MemStore) ClaimDuePublishedEvent(ctx context.Context, now time.Time) (*PublishedEventWork, error) {
	return m.claimDuePublishedEvent(ctx, now, false)
}
func (m *MemStore) ClaimDuePublishedEventForRecipientAdoption(ctx context.Context, now time.Time) (*PublishedEventWork, error) {
	return m.claimDuePublishedEvent(ctx, now, true)
}

func (m *MemStore) ClaimDuePublishedEventsForRecipientAdoption(ctx context.Context, now time.Time, limit int) ([]*PublishedEventWork, error) {
	var works []*PublishedEventWork
	for len(works) < limit {
		work, err := m.claimDuePublishedEvent(ctx, now, true)
		if errors.Is(err, ErrNotFound) {
			break
		}
		if err != nil {
			return nil, err
		}
		works = append(works, work)
	}
	return works, nil
}

func (m *MemStore) ReleasePublishedEventAdoptionClaim(_ context.Context, claimed *PublishedEventWork) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if claimed == nil {
		return ErrConflict
	}
	work := m.routingReceiptLocked(claimed.ID)
	if work == nil || work.RecipientClaims || work.ClaimToken == "" || work.ClaimToken != claimed.ClaimToken {
		return ErrConflict
	}
	work.ClaimToken = ""
	work.LeaseUntil = time.Time{}
	work.Attempts--
	return nil
}
func (m *MemStore) claimDuePublishedEvent(_ context.Context, now time.Time, adopt bool) (*PublishedEventWork, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var chosen *PublishedEventWork
	for _, work := range m.eventFanout {
		if work.RecipientClaims || work.Delivered || (work.ClaimToken != "" && work.LeaseUntil.After(now)) || work.AvailableAt.After(now) {
			continue
		}
		blocked := false
		for recipientIndex, recipient := range work.RecipientSnapshot {
			state := work.RecipientProgress[recipient.ID].State
			if state == "" {
				state = PublishedEventRecipientPending
			}
			if state != PublishedEventRecipientEnqueued && state != PublishedEventRecipientFiltered && state != PublishedEventRecipientFailed &&
				m.orderedEventRecipientBlockedLocked(work, recipientIndex, false) {
				blocked = true
				break
			}
		}
		if blocked && !adopt {
			continue
		}
		currentFair := m.eventFairTimeLocked(eventRoutingAccount(work), "")
		chosenFair := time.Time{}
		if chosen != nil {
			chosenFair = m.eventFairTimeLocked(eventRoutingAccount(chosen), "")
		}
		consumerFair := m.eventReceiptConsumerFairTimeLocked(work, now)
		chosenConsumerFair := time.Time{}
		if chosen != nil {
			chosenConsumerFair = m.eventReceiptConsumerFairTimeLocked(chosen, now)
		}
		if chosen == nil || currentFair.Before(chosenFair) || (currentFair.Equal(chosenFair) && (consumerFair.Before(chosenConsumerFair) || (consumerFair.Equal(chosenConsumerFair) && work.ID < chosen.ID))) {
			chosen = work
		}
	}
	if chosen == nil {
		return nil, ErrNotFound
	}
	m.recordEventFairClaimLocked(eventRoutingAccount(chosen), "")
	for _, r := range chosen.RecipientSnapshot {
		if eventRecipientDue(chosen.RecipientProgress[r.ID], now) {
			m.recordEventFairClaimLocked(eventRoutingAccount(chosen), r.ID)
		}
	}
	chosen.ClaimToken = uuid.NewString()
	chosen.LeaseUntil = now.Add(PublishedEventLease)
	chosen.Attempts++
	copy := *chosen
	copy.Payload = bytes.Clone(chosen.Payload)
	copy.RecipientSnapshot = make([]PublishedEventRecipient, len(chosen.RecipientSnapshot))
	for i, recipient := range chosen.RecipientSnapshot {
		copy.RecipientSnapshot[i] = recipient
		copy.RecipientSnapshot[i].SchemaVersions = append([]string(nil), recipient.SchemaVersions...)
		copy.RecipientSnapshot[i].RoutingRetryPolicy = cloneEventRoutingRetryPolicy(recipient.RoutingRetryPolicy)
		copy.RecipientSnapshot[i].Filter = bytes.Clone(recipient.Filter)
		if recipient.ObjectNotification != nil {
			n := cloneObjectNotificationSnapshot(*recipient.ObjectNotification)
			copy.RecipientSnapshot[i].ObjectNotification = &n
		}
		copy.RecipientSnapshot[i].Workflow = bytes.Clone(recipient.Workflow)
		if recipient.Work != nil {
			binding := *recipient.Work
			if recipient.Work.Policy != nil {
				policy := *recipient.Work.Policy
				binding.Policy = &policy
			}
			copy.RecipientSnapshot[i].Work = &binding
		}
	}
	copy.RecipientProgress = make(map[string]PublishedEventRecipientProgress, len(chosen.RecipientProgress))
	for id, progress := range chosen.RecipientProgress {
		copy.RecipientProgress[id] = progress
	}
	return &copy, nil
}

func (m *MemStore) RecordPublishedEventRecipientProgress(_ context.Context, id int64, token, recipientID string, progress PublishedEventRecipientProgress) error {
	if err := validatePublishedEventRecipientProgress(progress); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, work := range m.eventFanout {
		if work.ID != id {
			continue
		}
		if work.ClaimToken != token || token == "" || work.Delivered || work.RecipientClaims || !work.LeaseUntil.After(time.Now().UTC()) || routingAdmissionRecorded(work.RecipientProgress[recipientID]) || progress.CapacityDeferrals < work.RecipientProgress[recipientID].CapacityDeferrals {
			return ErrConflict
		}
		found := false
		for _, recipient := range work.RecipientSnapshot {
			if recipient.ID == recipientID {
				found = true
				break
			}
		}
		if !found {
			return ErrNotFound
		}
		if work.RecipientProgress == nil {
			work.RecipientProgress = make(map[string]PublishedEventRecipientProgress)
		}
		m.appendEventFanoutAttemptLocked(work, recipientID, EventFanoutAttemptActionAttempt, progress)
		work.RecipientProgress[recipientID] = progress
		return nil
	}
	return ErrNotFound
}

func (m *MemStore) FinishPublishedEvent(_ context.Context, id int64, token string, routeErr error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, work := range m.eventFanout {
		if work.ID != id {
			continue
		}
		if work.ClaimToken != token || token == "" {
			return ErrConflict
		}
		work.ClaimToken = ""
		work.LeaseUntil = time.Time{}
		if routeErr == nil {
			work.Delivered = true
			work.DeliveredAt = time.Now().UTC()
		} else {
			work.AvailableAt = time.Now().Add(5 * time.Second)
			if work.SnapshotCaptured {
				var next time.Time
				for _, r := range work.RecipientSnapshot {
					p := work.RecipientProgress[r.ID]
					if p.State != PublishedEventRecipientPending && p.State != "" {
						continue
					}
					at := time.Now().Add(5 * time.Second)
					if p.NextAttemptAt != nil {
						at = *p.NextAttemptAt
					}
					if deadline := EventDeliveryDeadline(r, work.CreatedAt, p); !deadline.IsZero() && deadline.Before(at) {
						at = deadline
					}
					if next.IsZero() || at.Before(next) {
						next = at
					}
				}
				if !next.IsZero() {
					work.AvailableAt = next
				}
			}
		}
		return nil
	}
	return ErrNotFound
}

func (m *MemStore) PruneSettledPublishedEvents(_ context.Context, now time.Time, limit int) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	holds := m.eventRecoveryReceiptHoldsLocked("", now)
	var pruned int64
	for key, work := range m.eventFanout {
		if int(pruned) >= limit {
			break
		}
		_, held := holds[work.ID]
		if work.Delivered && work.DeliveredAt.Before(now.Add(-m.eventSettledRetentionLocked(memEventFanoutOwner(key)))) && !held {
			m.captureEventRouteDeadLettersLocked(memEventFanoutOwner(key), work)
			for _, recipient := range work.RecipientSnapshot {
				m.loseSubscriptionExecutionCoverageLocked(recipient.ID, "receipt_deleted", time.Now().UTC())
			}
			for _, recipient := range work.routingRecipients {
				m.loseSubscriptionExecutionCoverageLocked(recipient.Recipient.ID, "receipt_deleted", time.Now().UTC())
			}
			delete(m.eventFanout, key)
			for receiptKey, receipt := range m.webhookWorkflowReceipts {
				if receipt.outboxID == work.ID {
					delete(m.webhookWorkflowReceipts, receiptKey)
				}
			}
			for _, recipient := range work.RecipientSnapshot {
				delete(m.eventWorkflowReceipts, eventWorkflowReceiptKey(work.ID, recipient.ID))
			}
			pruned++
		}
	}
	if pruned > 0 {
		liveOutboxIDs := make(map[int64]struct{}, len(m.eventFanout))
		for _, work := range m.eventFanout {
			liveOutboxIDs[work.ID] = struct{}{}
		}
		attempts := m.eventFanoutAttempts[:0]
		for _, attempt := range m.eventFanoutAttempts {
			if _, ok := liveOutboxIDs[attempt.OutboxID]; ok {
				attempts = append(attempts, attempt)
			}
		}
		m.eventFanoutAttempts = attempts
		for key := range m.eventFanoutHistorySummaries {
			if _, ok := liveOutboxIDs[key.outboxID]; !ok {
				delete(m.eventFanoutHistorySummaries, key)
			}
		}
	}
	return pruned, nil
}

// ListEventFanoutFailuresForApp mirrors the PostgreSQL projection for tests
// and in-memory API use.
func (m *MemStore) ListEventFanoutFailuresForApp(_ context.Context, appID string, limit int, before EventFanoutFailureCursor, eventSource, eventID string) ([]EventFanoutFailure, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if limit <= 0 {
		limit = 20
	}
	out := make([]EventFanoutFailure, 0)
	for _, work := range m.eventFanout {
		var event publishedEventIdentity
		if json.Unmarshal(work.Payload, &event) != nil ||
			(eventSource != "" && event.Source != eventSource) || (eventID != "" && event.ID != eventID) {
			continue
		}
		for _, recipient := range work.RecipientSnapshot {
			if !sameMemUUID(recipient.AppID, appID) {
				continue
			}
			progress, ok := work.RecipientProgress[recipient.ID]
			if !ok || progress.State != PublishedEventRecipientFailed {
				continue
			}
			if before.OutboxID > 0 && (work.CreatedAt.After(before.CreatedAt) ||
				(work.CreatedAt.Equal(before.CreatedAt) && (work.ID > before.OutboxID ||
					(work.ID == before.OutboxID && recipient.ID >= before.SubscriptionID)))) {
				continue
			}
			failureCode := progress.FailureCode
			if failureCode == "" {
				failureCode = EventFanoutFailureCodeUnknown
			}
			out = append(out, EventFanoutFailure{
				OutboxID: work.ID, EventID: event.ID, EventSource: event.Source, EventType: event.Type,
				SubscriptionID: recipient.ID, Attempts: progress.Attempts,
				FailureCode: failureCode, Retryable: progress.Retryable, LastError: progress.LastError,
				CreatedAt: work.CreatedAt, FailedAt: progress.UpdatedAt,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		if out[i].OutboxID == out[j].OutboxID {
			return out[i].SubscriptionID > out[j].SubscriptionID
		}
		return out[i].OutboxID > out[j].OutboxID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// ListEventFanoutAttemptsForApp mirrors the PostgreSQL attempt-history
// projection for API and state tests.
func (m *MemStore) ListEventFanoutAttemptsForApp(_ context.Context, appID string, limit int, before EventFanoutAttemptCursor, eventSource, eventID, subscriptionID string) ([]EventFanoutAttempt, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if limit <= 0 {
		limit = 20
	}
	out := make([]EventFanoutAttempt, 0)
	app, exists := m.eventSubscriptionAppLocked(appID)
	if !exists {
		return out, nil
	}
	owned := make(map[int64]bool)
	for _, work := range m.eventFanout {
		for _, r := range work.RecipientSnapshot {
			if sameMemUUID(r.AppID, appID) && sameMemUUID(r.AccountID, app.AccountID) {
				owned[work.ID] = true
				break
			}
		}
	}
	for _, attempt := range m.eventFanoutAttempts {
		if !owned[attempt.OutboxID] || !sameMemUUID(attempt.AppID, appID) ||
			(eventSource != "" && attempt.EventSource != eventSource) ||
			(eventID != "" && attempt.EventID != eventID) ||
			(subscriptionID != "" && attempt.SubscriptionID != subscriptionID) ||
			(before.ID > 0 && attempt.ID >= before.ID) {
			continue
		}
		out = append(out, attempt)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// ReplayFailedPublishedEventRecipientForApp mirrors the PostgreSQL state
// transition and preserves all other recipient outcomes and the snapshot.
func (m *MemStore) ReplayFailedPublishedEventRecipientForApp(ctx context.Context, accountID, appID, eventSource, eventID, subscriptionID string) error {
	return m.ReplayFailedPublishedEventRecipientWithAgeOverride(ctx, accountID, appID, eventSource, eventID, subscriptionID, false)
}
func (m *MemStore) ReplayFailedPublishedEventRecipientWithAgeOverride(ctx context.Context, accountID, appID, eventSource, eventID, subscriptionID string, allowExpired bool) error {
	return m.replayFailedPublishedEventRecipient(ctx, accountID, appID, eventSource, eventID, subscriptionID, allowExpired, nil, nil)
}

func (m *MemStore) replayFailedPublishedEventRecipient(_ context.Context, accountID, appID, eventSource, eventID, subscriptionID string, allowExpired bool, expected *time.Time, generation *int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.replayFailedEventRecipientWithGuardsLocked(accountID, appID, eventSource, eventID, subscriptionID, allowExpired, nil, expected, generation)
}

func (m *MemStore) replayFailedEventRecipientLocked(accountID, appID, eventSource, eventID, subscriptionID string, allowExpired bool, expectation *api.EventRoutingRecoveryExpectation, observedAt ...time.Time) error {
	return m.replayFailedEventRecipientWithGuardsLocked(accountID, appID, eventSource, eventID, subscriptionID, allowExpired, expectation, nil, nil, observedAt...)
}

func (m *MemStore) replayFailedEventRecipientWithGuardsLocked(accountID, appID, eventSource, eventID, subscriptionID string, allowExpired bool, expectation *api.EventRoutingRecoveryExpectation, expected *time.Time, generation *int64, observedAt ...time.Time) error {
	now := time.Now().UTC()
	if len(observedAt) > 0 {
		now = observedAt[0]
	}
	for key, work := range m.eventFanout {
		if expected != nil && key != canonicalMemUUID(accountID)+"\x00"+eventSource+"\x00"+eventID {
			continue
		}
		var event publishedEventIdentity
		if json.Unmarshal(work.Payload, &event) != nil || event.ID != eventID || event.Source != eventSource {
			continue
		}
		if expected != nil && !work.CreatedAt.Equal(*expected) {
			return ErrEventReplayAcceptanceChanged
		}
		var replayRecipient PublishedEventRecipient
		var recipientFound bool
		for _, recipient := range work.RecipientSnapshot {
			if recipient.ID == subscriptionID && sameMemUUID(recipient.AppID, appID) && sameMemUUID(recipient.AccountID, accountID) {
				replayRecipient = recipient
				recipientFound = true
				break
			}
		}
		if !recipientFound {
			continue
		}
		if generation != nil {
			own := work.routingRecipients[subscriptionID]
			if !work.RecipientClaims || own == nil {
				return ErrInvalidArgument
			}
			if own.State == "enqueued" {
				return ErrNotFound
			}
			if own.Generation != *generation {
				return ErrEventReplayGenerationChanged
			}
			if own.State != "failed" {
				return ErrConflict
			}
		}
		if expectation != nil {
			if err := m.checkEventRecoveryLocked(work, replayRecipient, *expectation); err != nil {
				return err
			}
		}
		progress, failed := work.RecipientProgress[subscriptionID]
		if !failed || progress.State != PublishedEventRecipientFailed {
			return ErrNotFound
		}
		if !work.Delivered && !work.RecipientClaims {
			return ErrConflict
		}
		if !allowExpired && EventDeliveryExpired(replayRecipient, work.CreatedAt, PublishedEventRecipientProgress{}, now) {
			return ErrEventDeliveryExpired
		}
		progress.DeliveryAgeOverride = allowExpired
		replay := progress
		replay.State = PublishedEventRecipientPending
		replay.UpdatedAt = now
		m.appendEventFanoutAttemptLocked(work, subscriptionID, EventFanoutAttemptActionReplay, replay)
		progress.RetryStopReason = ""
		progress.State = PublishedEventRecipientPending
		progress.FailureCode = ""
		progress.Retryable = false
		progress.LastError = ""
		progress.CapacityScope = ""
		progress.NextAttemptAt = nil
		progress.UpdatedAt = now
		work.RecipientProgress[subscriptionID] = progress
		if work.RecipientClaims {
			resetEventRecipientForReplay(work, subscriptionID, progress.UpdatedAt)
		}
		work.Delivered = false
		work.DeliveredAt = time.Time{}
		work.AvailableAt = now
		work.ClaimToken = ""
		work.LeaseUntil = time.Time{}
		return nil
	}
	return ErrNotFound
}

func (m *MemStore) ReplayRetryablePublishedEventRecipientsForApp(_ context.Context, accountID, appID, eventSource, eventID string, limit int) (EventFanoutReplayBatch, error) {
	limit = normalizeEventFanoutReplayLimit(limit)
	type candidate struct {
		work           *PublishedEventWork
		subscriptionID string
		failedAt       time.Time
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	candidates := make([]candidate, 0)
	for _, work := range m.eventFanout {
		if !work.Delivered && work.ClaimToken != "" {
			continue
		}
		var event publishedEventIdentity
		if json.Unmarshal(work.Payload, &event) != nil ||
			((eventSource != "" || eventID != "") && (event.Source != eventSource || event.ID != eventID)) {
			continue
		}
		for _, recipient := range work.RecipientSnapshot {
			if !sameMemUUID(recipient.AccountID, accountID) || !sameMemUUID(recipient.AppID, appID) {
				continue
			}
			if EventDeliveryExpired(recipient, work.CreatedAt, PublishedEventRecipientProgress{}, time.Now().UTC()) {
				continue
			}
			progress, ok := work.RecipientProgress[recipient.ID]
			if !ok || progress.State != PublishedEventRecipientFailed || !progress.Retryable {
				continue
			}
			candidates = append(candidates, candidate{work: work, subscriptionID: recipient.ID, failedAt: progress.UpdatedAt})
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].failedAt.Equal(candidates[j].failedAt) {
			return candidates[i].failedAt.Before(candidates[j].failedAt)
		}
		if candidates[i].work.ID != candidates[j].work.ID {
			return candidates[i].work.ID < candidates[j].work.ID
		}
		return candidates[i].subscriptionID < candidates[j].subscriptionID
	})
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	result := EventFanoutReplayBatch{}
	now := time.Now().UTC()
	for _, item := range candidates {
		progress := item.work.RecipientProgress[item.subscriptionID]
		replay := progress
		replay.State = PublishedEventRecipientPending
		replay.UpdatedAt = now
		m.appendEventFanoutAttemptLocked(item.work, item.subscriptionID, EventFanoutAttemptActionReplay, replay)
		progress.DeliveryAgeOverride = false
		progress.RetryStopReason = ""
		progress.State = PublishedEventRecipientPending
		progress.FailureCode = ""
		progress.Retryable = false
		progress.LastError = ""
		progress.CapacityScope = ""
		progress.NextAttemptAt = nil
		progress.UpdatedAt = now
		item.work.RecipientProgress[item.subscriptionID] = progress
		if item.work.RecipientClaims {
			resetEventRecipientForReplay(item.work, item.subscriptionID, now)
		}
		item.work.Delivered = false
		item.work.DeliveredAt = time.Time{}
		item.work.AvailableAt = now
		item.work.ClaimToken = ""
		item.work.LeaseUntil = time.Time{}
		result.Replayed++
	}
	for _, work := range m.eventFanout {
		var event publishedEventIdentity
		if json.Unmarshal(work.Payload, &event) != nil ||
			((eventSource != "" || eventID != "") && (event.Source != eventSource || event.ID != eventID)) {
			continue
		}
		for _, recipient := range work.RecipientSnapshot {
			if !sameMemUUID(recipient.AccountID, accountID) || !sameMemUUID(recipient.AppID, appID) {
				continue
			}
			progress, ok := work.RecipientProgress[recipient.ID]
			if ok && progress.State == PublishedEventRecipientFailed && progress.Retryable {
				result.HasMore = true
				break
			}
		}
		if result.HasMore {
			break
		}
	}
	return result, nil
}

// Initialization does not admit invocations. Ordering gates are applied by the
// independent recipient claim path after the receipt has been materialized.
type PublishedEventRecipientAdoptionClaimStore interface {
	ClaimDuePublishedEventForRecipientAdoption(context.Context, time.Time) (*PublishedEventWork, error)
}

func (r PublishedEventRecipient) EffectiveRoutingRetryPolicy() api.EventRoutingRetryPolicy {
	if r.RoutingRetryPolicy != nil {
		return *r.RoutingRetryPolicy
	}
	return api.DefaultEventRoutingRetryPolicy()
}
