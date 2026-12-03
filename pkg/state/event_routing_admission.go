package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/workpolicy"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// PublishedEventRoutingClaim identifies authority, never caller-supplied work.
// Generation zero denotes a whole-receipt lease; positive generations denote
// independent recipient leases. All routing inputs come from stored snapshots.
type PublishedEventRoutingClaim struct {
	OutboxID       int64
	SubscriptionID string
	ClaimToken     string
	Generation     int64
	BackfillJobID  string
}

type PublishedEventRoutingResult struct {
	Matched           bool
	DeliveryID        string
	AppID             string
	InvocationCreated bool
	CapacityDeferred  bool
	Progress          PublishedEventRecipientProgress
	ReceiptSettled    bool
}

type PublishedEventRecipientAdmissionStore interface {
	AdmitPublishedEventRecipient(context.Context, PublishedEventRoutingClaim) (PublishedEventRoutingResult, error)
}

// EventRecipientAdmissionError preserves routing failure classification for
// scheduler retries and the existing operator receipt/failure projections.
type EventRecipientAdmissionError struct {
	FailureCode string
	Retryable   bool
	Err         error
}

func (e *EventRecipientAdmissionError) Error() string { return e.Err.Error() }
func (e *EventRecipientAdmissionError) Unwrap() error { return e.Err }

func admissionError(code string, retryable bool, err error) error {
	return &EventRecipientAdmissionError{FailureCode: code, Retryable: retryable, Err: err}
}

type eventAdmissionLookup interface {
	InvocationByID(context.Context, string) (Invocation, error)
	WorkCancellationByID(context.Context, string) (WorkCancellation, error)
	EventWorkBindingsByIDs(context.Context, []string) (map[string]EventWorkBinding, error)
	AppWorkPolicyByName(context.Context, string, string) (AppWorkPolicy, error)
}

type eventAdmissionPlan struct {
	routingRecovery  bool
	filterReason     eventcontract.MatchReason
	deliveryDeadline time.Time
	claim            PublishedEventRoutingClaim
	recipient        PublishedEventRecipient
	invocation       Invocation
	matched          bool
	prior            bool
	policy           workpolicy.Policy
	key              string
	fairness         []string
	cancel           bool
	// reaccepted marks a delivery under PublishedEventReacceptanceID: an
	// earlier acceptance of the identity kept the original delivery.
	reaccepted bool
}

// unsubscribe settles a recipient whose subscription was disabled or removed
// after the event was accepted as filtered (ADR-20261031130000).
func (p *eventAdmissionPlan) unsubscribe() {
	p.matched = false
	p.filterReason = api.EventRoutingFilterReasonSubscriptionDisabledOrRemoved
}

// eventAdmissionChecksSubscription reports whether admission must confirm the
// recipient's subscription is still enabled: an application subscription
// matched by this event, with no delivery already created for it.
func eventAdmissionChecksSubscription(p eventAdmissionPlan) bool {
	return p.matched && !p.prior && isEventSubscriptionUUID(p.recipient.ID)
}

func routingRecipient(receipt *PublishedEventWork, claim PublishedEventRoutingClaim) (PublishedEventRecipient, error) {
	r, err := capturedRoutingRecipient(receipt, claim)
	if err == nil && (r.ObjectNotification != nil || len(r.Workflow) != 0) {
		return PublishedEventRecipient{}, ErrInvalidArgument
	}
	return r, err
}

func capturedRoutingRecipient(receipt *PublishedEventWork, claim PublishedEventRoutingClaim) (PublishedEventRecipient, error) {
	if receipt == nil || !receipt.SnapshotCaptured || claim.OutboxID != receipt.ID || claim.Generation < 0 ||
		receipt.RecipientClaims != (claim.Generation > 0) {
		return PublishedEventRecipient{}, ErrConflict
	}
	if _, err := uuid.Parse(claim.ClaimToken); err != nil {
		return PublishedEventRecipient{}, ErrConflict
	}
	if claim.BackfillJobID != "" {
		if recipient, ok := receipt.replayRecipients[claim.SubscriptionID]; ok && recipient.ID == claim.SubscriptionID {
			return recipient, nil
		}
		return PublishedEventRecipient{}, ErrNotFound
	}
	for _, r := range receipt.RecipientSnapshot {
		if r.ID == claim.SubscriptionID {
			return r, nil
		}
	}
	return PublishedEventRecipient{}, ErrNotFound
}

func routingAdmissionRecorded(progress PublishedEventRecipientProgress) bool {
	return progress.State == PublishedEventRecipientEnqueued || progress.State == PublishedEventRecipientFiltered
}

func newEventAdmissionPlan(ctx context.Context, receipt *PublishedEventWork, claim PublishedEventRoutingClaim) (eventAdmissionPlan, error) {
	r, err := routingRecipient(receipt, claim)
	if err != nil {
		return eventAdmissionPlan{}, err
	}
	p := eventAdmissionPlan{recipient: r, claim: claim, deliveryDeadline: EventDeliveryDeadline(r, receipt.CreatedAt, receipt.RecipientProgress[r.ID])}
	var envelope eventcontract.Envelope
	if err := json.Unmarshal(receipt.Payload, &envelope); err != nil {
		return p, err
	}
	if err := envelope.Validate(); err != nil {
		return p, err
	}
	if !sameMemUUID(envelope.AccountID, r.AccountID) {
		return p, admissionError(EventFanoutFailureCodeTargetUnavailable, false, ErrNotFound)
	}
	p.filterReason, err = (eventcontract.Subscription{ID: r.ID, AccountID: r.AccountID, Source: r.Source, Type: r.Type, Filter: r.Filter, SchemaVersions: r.SchemaVersions}).ExplainMatch(envelope)
	if err != nil {
		return p, admissionError(EventFanoutFailureCodeInvalidSubscription, false, err)
	}
	p.matched = p.filterReason == eventcontract.MatchReasonWouldDeliver
	payload, err := json.Marshal(envelope)
	if err != nil {
		return p, err
	}
	traceContext := otel.GetTextMapPropagator().Extract(ctx, propagation.MapCarrier{
		"traceparent": envelope.Traceparent, "tracestate": envelope.Tracestate, "baggage": envelope.Baggage,
	})
	headerMap := propagation.MapCarrier{"x-gregale-event-id": envelope.ID, "x-gregale-event-source": envelope.Source,
		"x-gregale-event-type": envelope.Type, "x-gregale-event-subscription-id": r.ID,
		"x-gregale-event-acceptance-id": strconv.FormatInt(receipt.ID, 10)}
	// ADR-1411: a subscription with an acknowledgment lease gets
	// it on every delivery, so the scheduler issues the consumer a token.
	// Only the legacy routeSubscription path stamped it before.
	if receipt.ID > 0 && r.AcknowledgmentLeaseSeconds > 0 {
		headerMap[eventAcknowledgmentSecondsHeader] = strconv.Itoa(r.AcknowledgmentLeaseSeconds)
	}
	otel.GetTextMapPropagator().Inject(traceContext, headerMap)
	if span := trace.SpanContextFromContext(traceContext); span.IsValid() {
		headerMap[api.TraceIDHeader] = span.TraceID().String()
	}
	headers, err := json.Marshal(headerMap)
	if err != nil {
		return p, err
	}
	now := time.Now().UTC()
	p.invocation = Invocation{ID: PublishedEventInvocationID(envelope.AccountID, envelope.Source, envelope.ID, r.ID),
		AppID: r.AppID, AccountID: r.AccountID, Source: InvocationAsyncInvoke, State: InvocationPending,
		Method: "POST", Path: "/", Payload: payload, Headers: headers, CreatedAt: now, DueAt: now}
	return p, nil
}

// A retained historical handoff can be reconciled before resolving live
// policies. The checkpoint thereafter remains authoritative if rows are pruned.
func prepareEventAdmission(ctx context.Context, store eventAdmissionLookup, receipt *PublishedEventWork, p *eventAdmissionPlan) error {
	if !p.matched || routingAdmissionRecorded(receipt.RecipientProgress[p.recipient.ID]) {
		return nil
	}
	inv, err := store.InvocationByID(ctx, p.invocation.ID)
	if err == nil {
		if inv.CreatedAt.Before(receipt.CreatedAt) && !p.reaccepted {
			return reacceptEventAdmission(ctx, store, receipt, p)
		}
		if !sameMemUUID(inv.AppID, p.invocation.AppID) || !sameMemUUID(inv.AccountID, p.invocation.AccountID) || inv.Source != InvocationAsyncInvoke ||
			inv.CreatedAt.Before(receipt.CreatedAt) || !jsonEqual(inv.Payload, p.invocation.Payload) {
			return ErrConflict
		}
		p.prior = true
		return nil
	}
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	cancellation, err := store.WorkCancellationByID(ctx, p.invocation.ID)
	if err == nil {
		if cancellation.CreatedAt.Before(receipt.CreatedAt) && !p.reaccepted {
			return reacceptEventAdmission(ctx, store, receipt, p)
		}
		if !sameMemUUID(cancellation.AppID, p.invocation.AppID) || cancellation.CreatedAt.Before(receipt.CreatedAt) {
			return ErrConflict
		}
		p.prior = true
		return nil
	}
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	if !p.deliveryDeadline.IsZero() && !p.deliveryDeadline.After(time.Now().UTC()) {
		return ErrEventDeliveryExpired
	}
	if p.recipient.DeploymentScope != "" {
		return prepareEnvironmentEventAdmission(ctx, store, p)
	}
	binding := p.recipient.Work
	if !p.recipient.WorkSnapshotCaptured {
		byID, err := store.EventWorkBindingsByIDs(ctx, []string{p.recipient.ID})
		if err != nil {
			return err
		}
		if live, ok := byID[p.recipient.ID]; ok {
			binding = &PublishedEventWorkBindingSnapshot{PolicyName: live.PolicyName, KeySelector: live.KeySelector, FairnessSelector: live.FairnessSelector, Action: live.Action}
		}
	}
	if binding == nil {
		return nil
	}
	selector, err := workpolicy.ParseSelector(binding.KeySelector)
	if err != nil {
		return admissionError(EventFanoutFailureCodeInvalidSubscription, false, err)
	}
	p.key, err = selector.Resolve(p.invocation.Payload)
	if err != nil {
		return admissionError(EventFanoutFailureCodeInvalidSubscription, false, err)
	}
	p.cancel = binding.Action == EventWorkCancelPending
	if p.cancel {
		_, digest, err := validateWorkCancellation(p.invocation.AppID, binding.PolicyName, p.key, p.invocation.ID)
		p.invocation.WorkPolicyName, p.invocation.WorkKeyDigest = binding.PolicyName, digest[:]
		return err
	}
	if p.recipient.WorkSnapshotCaptured && binding.Policy != nil {
		p.policy, err = binding.Policy.EffectivePolicy(binding.PolicyName)
		p.invocation.WorkPolicyRevision = binding.Policy.Revision
	} else {
		record, lookupErr := store.AppWorkPolicyByName(ctx, p.invocation.AppID, binding.PolicyName)
		if lookupErr != nil {
			return admissionError(EventFanoutFailureCodeInvalidSubscription, !errors.Is(lookupErr, ErrNotFound), lookupErr)
		}
		p.policy, p.invocation.WorkPolicyRevision = record.Policy, record.Revision
	}
	if err != nil {
		return admissionError(EventFanoutFailureCodeInvalidSubscription, false, err)
	}
	if binding.FairnessSelector != "" {
		selector, err := workpolicy.ParseSelector(binding.FairnessSelector)
		if err != nil {
			return admissionError(EventFanoutFailureCodeInvalidSubscription, false, err)
		}
		key, err := selector.Resolve(p.invocation.Payload)
		if err != nil {
			return admissionError(EventFanoutFailureCodeInvalidSubscription, false, err)
		}
		p.fairness = []string{key}
	}
	p.invocation, err = prepareKeyedInvocation(p.invocation, p.policy, p.key, p.fairness)
	return err
}

func eventAdmissionResult(p eventAdmissionPlan, progress PublishedEventRecipientProgress, created, settled bool) PublishedEventRoutingResult {
	return PublishedEventRoutingResult{Matched: p.matched, DeliveryID: p.invocation.ID, AppID: p.recipient.AppID,
		InvocationCreated: created, Progress: progress, ReceiptSettled: settled}
}

func eventAdmissionProgress(p eventAdmissionPlan, attempts int) PublishedEventRecipientProgress {
	state := PublishedEventRecipientFiltered
	if p.matched {
		state = PublishedEventRecipientEnqueued
	}
	if p.filterReason == eventcontract.MatchReasonSchemaVersionMismatch {
		return EventSchemaVersionFilteredProgress(PublishedEventRecipientProgress{}, max(0, attempts-1), time.Now().UTC())
	}
	progress := PublishedEventRecipientProgress{State: state, Attempts: attempts, UpdatedAt: time.Now().UTC()}
	switch p.filterReason {
	case eventcontract.MatchReasonFilterMismatch, api.EventRoutingFilterReasonSubscriptionDisabledOrRemoved:
		progress.FilterReasonCode = string(p.filterReason)
	}
	if p.reaccepted && p.matched {
		progress.DeliveryID = p.invocation.ID
	}
	return progress
}

// reacceptEventAdmission routes a re-accepted event: the receipt of an earlier
// acceptance with the same identity was pruned after its window while its
// delivery (or cancellation) is still retained. Deduplication lasts only as
// long as the receipt (docs/event-driven.md), so this acceptance is a new
// delivery under its own identity. Finding that identity again means an
// earlier attempt of this receipt committed; the usual checks then apply.
func reacceptEventAdmission(ctx context.Context, store eventAdmissionLookup, receipt *PublishedEventWork, p *eventAdmissionPlan) error {
	var envelope eventcontract.Envelope
	if err := json.Unmarshal(receipt.Payload, &envelope); err != nil {
		return err
	}
	p.reaccepted = true
	p.invocation.ID = PublishedEventReacceptanceID(envelope.AccountID, envelope.Source, envelope.ID, p.recipient.ID, receipt.ID)
	return prepareEventAdmission(ctx, store, receipt, p)
}

func eventAdmissionPrepareError(err error) error {
	var classified *EventRecipientAdmissionError
	if errors.As(err, &classified) || errors.Is(err, ErrConflict) {
		return err
	}
	return admissionError(EventFanoutFailureCodeInvocationEnqueueFailed, true, fmt.Errorf("prepare event admission: %w", err))
}

// prepareEnvironmentEventAdmission makes a stage recipient's delivery the
// stage's own work (ADR-20261104120000): it carries the environment and is
// pinned to the stage's live release, as the stage's ingress is. Work
// policies are production's for now, so a stage recipient never has one.
func prepareEnvironmentEventAdmission(ctx context.Context, store eventAdmissionLookup, p *eventAdmissionPlan) error {
	if p.recipient.Work != nil {
		return admissionError(EventFanoutFailureCodeInvalidSubscription, false, errors.New("work policies are not available for environment event subscriptions"))
	}
	reader, ok := any(store).(invocationAppReader)
	if !ok {
		return admissionError(EventFanoutFailureCodeTargetUnavailable, true, errors.New("environment event delivery is unavailable"))
	}
	// Resolve as new ingress, as the gateway does, then keep the delivery's
	// deterministic identity.
	// The recipient's account is canonical and its app belongs to it (the
	// subscription binds them), so the app's own spelling is checked here.
	app, err := reader.AppByID(ctx, p.invocation.AppID)
	if err != nil || !sameMemUUID(app.AccountID, p.invocation.AccountID) {
		return admissionError(EventFanoutFailureCodeTargetUnavailable, err != nil && !errors.Is(err, ErrNotFound), ErrNotFound)
	}
	unidentified := p.invocation
	unidentified.ID, unidentified.AccountID = "", app.AccountID
	prepared, _, err := ResolveInvocationVersionForEnvironment(ctx, reader, unidentified, p.recipient.DeploymentScope)
	if err != nil {
		return admissionError(EventFanoutFailureCodeTargetUnavailable, !errors.Is(err, ErrNotFound), err)
	}
	prepared.ID, prepared.AccountID = p.invocation.ID, p.invocation.AccountID
	p.invocation = prepared
	return nil
}
