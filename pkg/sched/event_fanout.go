package sched

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/state"
	pkgtrace "github.com/onebox-faas/faas/pkg/trace"
	"github.com/onebox-faas/faas/pkg/wire"
	"github.com/onebox-faas/faas/pkg/workpolicy"
)

const eventInvocationMethod = "POST"
const eventInvocationPath = "/"
const eventFanoutRecoveryBatch = 100

// eventReceiptPruneLimit bounds the settled receipts one sweep prunes. A
// sweep that prunes the whole limit prunes again on the next sweep instead
// of waiting out the 10 s prune interval (ADR-20261029012000).
const eventReceiptPruneLimit = 5000
const eventFanoutSubscriptionBatch = 256
const eventFanoutRecipientMaxAttempts = api.EventRoutingRetryDefaultAttempts

// eventFanoutClaimBatch bounds one recipient claim scan; adoption claims the
// sweep's whole receipt budget in one scan, since adopting a receipt is one
// short transaction. Each claim in a batch holds its lease until the sweep
// routes it, and a stopping sweep releases the rest within
// eventFanoutReleaseTimeout.
const eventFanoutClaimBatch = 20
const eventFanoutReleaseTimeout = 5 * time.Second

// eventFanoutSafetyTick re-runs the fanout sweep when no event_published
// wake arrives; a wake that lands while a sweep runs asks the work pool for
// one more sweep after it (workSpec.rerunCoalesced).
const eventFanoutSafetyTick = 5 * time.Second

type eventFanoutRouteError struct {
	code      string
	retryable bool
	err       error
}

func (e *eventFanoutRouteError) Error() string { return e.err.Error() }
func (e *eventFanoutRouteError) Unwrap() error { return e.err }

func eventFanoutFailureDetails(err error) (string, bool) {
	var admissionErr *state.EventRecipientAdmissionError
	if errors.As(err, &admissionErr) {
		return admissionErr.FailureCode, admissionErr.Retryable
	}
	var routeErr *eventFanoutRouteError
	if errors.As(err, &routeErr) {
		return routeErr.code, routeErr.retryable
	}
	return state.EventFanoutFailureCodeInternal, false
}

// routePublishedEvent is the schedd-side fanout seam for the internal event
// fabric. The publish endpoint persists the canonical envelope before sending
// its advisory wake; this worker matches only subscriptions owned by the same
// account and turns each match into an ordinary async invocation. The
// invocation ID is deterministic, so reconnects or duplicate LISTEN delivery
// cannot enqueue a second invocation for the same event/subscription pair.
func (l *Loop) routePublishedEvent(ctx context.Context, payload string) error {
	return l.routePublishedEventAt(ctx, payload, time.Time{})
}

func (l *Loop) routePublishedEventAt(ctx context.Context, payload string, acceptedAt time.Time) error {
	if l == nil || l.engine == nil || l.engine.store == nil {
		return nil
	}
	var envelope events.Envelope
	if err := json.Unmarshal([]byte(payload), &envelope); err != nil {
		return fmt.Errorf("sched: decode event.published payload: %w", err)
	}
	if err := envelope.Validate(); err != nil {
		return fmt.Errorf("sched: validate event.published payload: %w", err)
	}
	store, ok := l.engine.store.(state.EventSubscriptionMatcherStore)
	if !ok {
		// Older test stores and mixed-version boxes have no bounded candidate
		// reader yet. The persisted event remains available for a later recovery
		// sweep, so this notification is intentionally a no-op.
		return nil
	}
	eventPayload, err := json.Marshal(envelope)
	if err != nil {
		return fmt.Errorf("sched: encode event invocation payload: %w", err)
	}
	now := time.Now().UTC()
	var routeErrs []error
	cursor := state.EventSubscriptionCursor{}
	for {
		subscriptions, listErr := store.ListMatchingEventSubscriptionsForAccount(ctx, envelope.AccountID, envelope.Source, envelope.Type, cursor, eventFanoutSubscriptionBatch)
		if listErr != nil {
			return fmt.Errorf("sched: list matching event subscriptions: %w", listErr)
		}
		for _, row := range subscriptions {
			if !acceptedAt.IsZero() && row.CreatedAt.After(acceptedAt) {
				// Candidate pages are ordered by creation time; later rows
				// cannot have subscribed before this event either.
				return errors.Join(routeErrs...)
			}
			// A subscription receives only its own environment's events
			// (ADR-20261104120000).
			if !strings.EqualFold(row.EnvironmentID, envelope.EnvironmentID) {
				continue
			}
			if _, err := l.routeSubscription(ctx, envelope, eventPayload, state.PublishedEventRecipient{
				ID: row.ID, AccountID: row.AccountID, AppID: row.AppID,
				Source: row.Source, Type: row.Type, Filter: row.Filter, SchemaVersions: row.SchemaVersions,
				DeploymentScope: row.DeploymentScope, EnvironmentID: row.EnvironmentID,
			}, now, false, 0); err != nil {
				routeErrs = append(routeErrs, err)
			}
		}
		if len(subscriptions) < eventFanoutSubscriptionBatch {
			break
		}
		last := subscriptions[len(subscriptions)-1]
		cursor = state.EventSubscriptionCursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
	return errors.Join(routeErrs...)
}

func (l *Loop) routePublishedEventSnapshot(ctx context.Context, work *state.PublishedEventWork) error {
	progressStore, ok := l.engine.store.(state.PublishedEventRecipientProgressStore)
	if !ok {
		return errors.New("sched: event recipient progress store is unavailable")
	}
	var envelope events.Envelope
	if err := json.Unmarshal(work.Payload, &envelope); err != nil {
		return fmt.Errorf("sched: decode event.published payload: %w", err)
	}
	if err := envelope.Validate(); err != nil {
		return fmt.Errorf("sched: validate event.published payload: %w", err)
	}
	if work.RecipientProgress == nil {
		work.RecipientProgress = make(map[string]state.PublishedEventRecipientProgress)
	}
	eventPayload, err := json.Marshal(envelope)
	if err != nil {
		return fmt.Errorf("sched: encode event invocation payload: %w", err)
	}
	now := time.Now().UTC()
	if l.now != nil {
		now = l.now().UTC()
	}
	var routeErrs []error
	for _, recipient := range work.RecipientSnapshot {
		previous := work.RecipientProgress[recipient.ID]
		if previous.State == state.PublishedEventRecipientFiltered ||
			previous.State == state.PublishedEventRecipientEnqueued ||
			previous.State == state.PublishedEventRecipientFailed {
			continue
		}
		if state.EventSchemaVersionMismatch(recipient, work.Payload) {
			filtered := state.EventSchemaVersionFilteredProgress(previous, previous.Attempts, now)
			if err := progressStore.RecordPublishedEventRecipientProgress(ctx, work.ID, work.ClaimToken, recipient.ID, filtered); err != nil {
				return err
			}
			work.RecipientProgress[recipient.ID] = filtered
			continue
		}
		if state.EventDeliveryExpired(recipient, work.CreatedAt, previous, now) {
			expired := state.EventDeliveryExpiredProgress(previous, previous.Attempts, now)
			if err := progressStore.RecordPublishedEventRecipientProgress(ctx, work.ID, work.ClaimToken, recipient.ID, expired); err != nil {
				return err
			}
			work.RecipientProgress[recipient.ID] = expired
			continue
		}
		// Legacy receipts schedule default routing retries when the receipt is
		// released. Only explicit policies and admission controls add an
		// independent recipient wait within a claimed legacy receipt.
		if previous.NextAttemptAt != nil && previous.NextAttemptAt.After(now) &&
			(recipient.RoutingRetryPolicy != nil || previous.CapacityScope != "" || previous.DeliveryControlReason != "") {
			routeErrs = append(routeErrs, state.ErrEventDeliveryCapacity)
			continue
		}
		workflowHeld := l.workflowEventHeld(ctx, recipient)
		if l.eventsHeld(ctx, recipient, work.Payload) || workflowHeld {
			if state.EventDeliveryHoldExpired(work.CreatedAt, now) {
				expired := state.EventDeliveryHeldExpiredProgress(previous, previous.Attempts, now)
				if err := progressStore.RecordPublishedEventRecipientProgress(ctx, work.ID, work.ClaimToken, recipient.ID, expired); err != nil {
					return err
				}
				work.RecipientProgress[recipient.ID] = expired
				continue
			}
			next := state.EventDeliveryHoldRecheck(work.CreatedAt, now)
			wait := state.EventCapabilityWaitProgress(previous, previous.Attempts+1, next)
			if workflowHeld {
				wait = state.EventWorkflowWaitProgress(previous, previous.Attempts+1, state.EventWorkflowCapabilityWaitReason, next)
			}
			if err := progressStore.RecordPublishedEventRecipientProgress(ctx, work.ID, work.ClaimToken, recipient.ID, wait); err != nil {
				return err
			}
			work.RecipientProgress[recipient.ID] = wait
			routeErrs = append(routeErrs, state.ErrEventDeliveryCapacity)
			continue
		}
		if len(recipient.Workflow) != 0 && !l.workflowsDispatched {
			// Keep workflow recipients pending while the preview runtime is
			// disabled. Ordinary subscriptions can finish independently.
			routeErrs = append(routeErrs, errors.New("workflow event runtime is disabled"))
			continue
		}
		if breaker, ok := l.engine.store.(state.EventCircuitBreakerStore); ok {
			reason, next, err := breaker.AcquireEventCircuitPermit(ctx, &state.PublishedEventRecipientWork{OutboxID: work.ID, Recipient: recipient, ClaimToken: work.ClaimToken, LeaseUntil: work.LeaseUntil}, now)
			if err != nil {
				return fmt.Errorf("sched: acquire event circuit permit: %w", err)
			}
			if reason != "" {
				wait := state.EventCircuitWaitProgress(previous, previous.Attempts+1, reason, next)
				if err := progressStore.RecordPublishedEventRecipientProgress(ctx, work.ID, work.ClaimToken, recipient.ID, wait); err != nil {
					return err
				}
				work.RecipientProgress[recipient.ID] = wait
				routeErrs = append(routeErrs, state.ErrEventDeliveryCapacity)
				continue
			}
		}
		startedAt := time.Now()
		var matched bool
		var routeErr error
		if len(recipient.Workflow) != 0 {
			matched, routeErr = l.routeWorkflowEvent(ctx, work, envelope, recipient)
			if errors.Is(routeErr, state.ErrWorkflowEventPlanIneligible) {
				expired := state.EventDeliveryHoldExpired(work.CreatedAt, now)
				wait := state.EventWorkflowWaitProgress(previous, previous.Attempts+1, state.EventWorkflowPlanWaitReason, state.EventDeliveryHoldRecheck(work.CreatedAt, now))
				if expired {
					wait = state.EventDeliveryHeldExpiredProgress(previous, previous.Attempts, now)
				}
				if err := progressStore.RecordPublishedEventRecipientProgress(ctx, work.ID, work.ClaimToken, recipient.ID, wait); err != nil {
					return err
				}
				work.RecipientProgress[recipient.ID] = wait
				if !expired {
					routeErrs = append(routeErrs, state.ErrEventDeliveryCapacity)
				}
				continue
			}
			if errors.Is(routeErr, state.ErrWorkflowRunQuotaExceeded) {
				// The app's run limit is capacity: wait without spending a
				// routing attempt, as the recipient-claim path does.
				wait := state.EventWorkflowCapacityWaitProgress(previous, previous.Attempts+1)
				if err := progressStore.RecordPublishedEventRecipientProgress(ctx, work.ID, work.ClaimToken, recipient.ID, wait); err != nil {
					return err
				}
				work.RecipientProgress[recipient.ID] = wait
				l.ops.ObserveEventDeliveryCapacityDeferral(wait.CapacityScope)
				l.ops.ObserveEventRoutingOutcome(wire.EventRoutingWaiting)
				routeErrs = append(routeErrs, state.ErrEventDeliveryCapacity)
				continue
			}
		} else if admission, ok := l.engine.store.(state.PublishedEventRecipientAdmissionStore); ok && recipient.ObjectNotification == nil {
			result, err := l.admitEventRecipient(ctx, admission, state.PublishedEventRoutingClaim{
				OutboxID: work.ID, SubscriptionID: recipient.ID, ClaimToken: work.ClaimToken,
			})
			if err == nil {
				work.RecipientProgress[recipient.ID] = result.Progress
				work.Delivered = result.ReceiptSettled
				l.ops.ObserveEventRoutingOutcome(eventRoutingOutcome(result.Progress))
				if result.Progress.State == state.PublishedEventRecipientPending {
					routeErrs = append(routeErrs, state.ErrEventDeliveryCapacity)
				}
				continue
			}
			matched, routeErr = result.Matched, err
		} else {
			matched, routeErr = l.routeSubscription(ctx, envelope, eventPayload, recipient, now, true, work.ID)
		}
		finishedAt := time.Now().UTC()
		if l.now != nil {
			finishedAt = l.now().UTC()
		}
		outcome, _ := eventRoutingRetryOutcome(recipient, previous, previous.Attempts+1, previous.Attempts+1-previous.CapacityDeferrals, previous.CapacityDeferrals, 0, matched, routeErr, finishedAt, time.Since(startedAt), eventRoutingRetrySeed(work.ID, recipient.ID, 0, previous.Attempts+1-previous.CapacityDeferrals))
		if outcome.State == state.PublishedEventRecipientPending {
			routeErrs = append(routeErrs, fmt.Errorf("subscription %s: %w", recipient.ID, routeErr))
		}
		if len(outcome.LastError) > 1024 {
			outcome.LastError = outcome.LastError[:1024]
		}
		if err := progressStore.RecordPublishedEventRecipientProgress(ctx, work.ID, work.ClaimToken, recipient.ID, outcome); err != nil {
			return fmt.Errorf("sched: record event recipient %s progress: %w", recipient.ID, err)
		}
		l.ops.ObserveEventRoutingOutcome(eventRoutingOutcome(outcome))
		work.RecipientProgress[recipient.ID] = outcome
		if outcome.State == state.PublishedEventRecipientFailed && l.log != nil {
			l.log.Error("sched: event recipient fanout permanently failed", "event_id", envelope.ID,
				"source", envelope.Source, "subscription_id", recipient.ID, "app_id", recipient.AppID,
				"attempts", outcome.Attempts, "error_class", dispatchErrorClass(routeErr))
		}
	}
	err = errors.Join(routeErrs...)
	if eventFanoutCapacityWait(err) {
		return state.ErrEventDeliveryCapacity
	}
	return err
}

func (l *Loop) routeSubscription(ctx context.Context, envelope events.Envelope, eventPayload []byte, row state.PublishedEventRecipient, now time.Time, requireActiveApp bool, acceptanceID int64) (bool, error) {
	if row.ObjectNotification != nil {
		return l.routeObjectNotification(ctx, envelope, row, now)
	}
	matched, err := (events.Subscription{ID: row.ID, AccountID: row.AccountID, Source: row.Source,
		Type: row.Type, Filter: row.Filter, SchemaVersions: row.SchemaVersions}).Match(envelope)
	if err != nil {
		return false, fmt.Errorf("subscription %s: %w", row.ID, &eventFanoutRouteError{
			code: state.EventFanoutFailureCodeInvalidSubscription, err: err,
		})
	}
	if !matched {
		return false, nil
	}
	if requireActiveApp {
		app, appErr := l.engine.store.AppByID(ctx, row.AppID)
		if errors.Is(appErr, state.ErrNotFound) {
			return true, fmt.Errorf("subscription %s target app is missing: %w", row.ID, &eventFanoutRouteError{
				code: state.EventFanoutFailureCodeTargetUnavailable, err: state.ErrNotFound,
			})
		}
		if appErr != nil {
			return true, fmt.Errorf("subscription %s target app lookup: %w", row.ID, &eventFanoutRouteError{
				code: state.EventFanoutFailureCodeTargetLookupFailed, retryable: true, err: appErr,
			})
		}
		if app.Status == state.AppDeleted {
			return true, fmt.Errorf("subscription %s target app is deleted: %w", row.ID, &eventFanoutRouteError{
				code: state.EventFanoutFailureCodeTargetUnavailable, err: state.ErrNotFound,
			})
		}
		envelopeAccountID, eventAccountErr := uuid.Parse(envelope.AccountID)
		appAccountID, appAccountErr := uuid.Parse(app.AccountID)
		if eventAccountErr != nil || appAccountErr != nil || envelopeAccountID != appAccountID {
			return true, fmt.Errorf("subscription %s target app account mismatch: %w", row.ID, &eventFanoutRouteError{
				code: state.EventFanoutFailureCodeTargetUnavailable, err: state.ErrNotFound,
			})
		}
	}
	invocationID := state.PublishedEventInvocationID(envelope.AccountID, envelope.Source, envelope.ID, row.ID)
	if !requireActiveApp || !row.WorkSnapshotCaptured {
		if cancellations, ok := l.engine.store.(state.WorkCancellationStore); ok {
			if _, lookupErr := cancellations.WorkCancellationByID(ctx, invocationID); lookupErr == nil {
				return true, nil
			} else if !errors.Is(lookupErr, state.ErrNotFound) {
				return true, eventWorkRouteError(row.ID, "look up prior cancellation", lookupErr, true)
			}
		}
	}
	producerHeaders := map[string]string{
		"traceparent": envelope.Traceparent,
		"tracestate":  envelope.Tracestate,
		"baggage":     envelope.Baggage,
	}
	eventHeaders := map[string]string{
		"x-gregale-event-id":              envelope.ID,
		"x-gregale-event-source":          envelope.Source,
		"x-gregale-event-type":            envelope.Type,
		"x-gregale-event-subscription-id": row.ID,
		// ADR-20261201020000: the drain dead-letters a delivery past the hop
		// limit; an event published outside a delivery is hop 1.
		strings.ToLower(api.AsyncHopHeader): strconv.Itoa(max(envelope.AsyncHop, 1)),
	}
	if acceptanceID > 0 {
		if row.AcknowledgmentLeaseSeconds > 0 {
			eventHeaders["x-gregale-event-acknowledgment-lease-seconds"] = strconv.Itoa(row.AcknowledgmentLeaseSeconds)
		}
		eventHeaders["x-gregale-event-acceptance-id"] = strconv.FormatInt(acceptanceID, 10)
	}
	headers, err := json.Marshal(pkgtrace.MergeHeaderMap(
		pkgtrace.ExtractHeaders(ctx, producerHeaders),
		eventHeaders,
	))
	if err != nil {
		return true, fmt.Errorf("subscription %s: encode invocation headers: %w", row.ID, &eventFanoutRouteError{
			code: state.EventFanoutFailureCodeInternal, err: err,
		})
	}
	invocation := state.Invocation{
		ID: invocationID, AppID: row.AppID, AccountID: row.AccountID,
		Source: state.InvocationAsyncInvoke, State: state.InvocationPending,
		Method: eventInvocationMethod, Path: eventInvocationPath,
		Payload: eventPayload, Headers: headers, DueAt: now, CreatedAt: now,
	}
	if row.DeploymentScope != "" {
		// ADR-20261104120000: a stage subscription's delivery is the stage's
		// own work, pinned to the stage's live release like any stage ingress.
		// Work policies are still the app's, so a stage binding is refused.
		if row.Work != nil {
			return true, eventWorkRouteError(row.ID, "bind environment work", errors.New("work policies are not available for environment event subscriptions"), false)
		}
		prepared, _, resolveErr := state.ResolveInvocationVersionForEnvironment(ctx, l.engine.store, invocation, row.DeploymentScope)
		if resolveErr != nil {
			return true, fmt.Errorf("subscription %s: resolve environment %s: %w", row.ID, row.DeploymentScope, &eventFanoutRouteError{
				code: state.EventFanoutFailureCodeTargetUnavailable, retryable: !errors.Is(resolveErr, state.ErrNotFound), err: resolveErr,
			})
		}
		invocation = prepared
	}
	if handled, routeErr := l.routeBoundEventWork(ctx, row, invocation, requireActiveApp && row.WorkSnapshotCaptured); handled || routeErr != nil {
		return true, routeErr
	}
	_, err = l.engine.store.EnqueueInvocation(ctx, invocation)
	if err != nil && !errors.Is(err, state.ErrConflict) {
		return true, fmt.Errorf("subscription %s: enqueue invocation: %w", row.ID, &eventFanoutRouteError{
			code: state.EventFanoutFailureCodeInvocationEnqueueFailed, retryable: true, err: err,
		})
	}
	if err == nil && l.pool != nil {
		_ = db.Notify(ctx, l.pool, db.NotifyInvocationDue,
			fmt.Sprintf(`{"invocation_id":"%s","app_id":"%s","source":"%s"}`, invocationID, row.AppID, state.InvocationAsyncInvoke))
	}
	return true, nil
}

func eventWorkRouteError(subscriptionID, operation string, err error, retryable bool) error {
	code := state.EventFanoutFailureCodeInvalidSubscription
	if retryable {
		code = state.EventFanoutFailureCodeInvocationEnqueueFailed
	}
	return fmt.Errorf("subscription %s: %s: %w", subscriptionID, operation,
		&eventFanoutRouteError{code: code, retryable: retryable, err: err})
}

// routeBoundEventWork applies the same app-scoped policy used by explicit
// invocations. A receipt or existing invocation wins over changed selectors
// when an event is replayed.
func (l *Loop) routeBoundEventWork(ctx context.Context, row state.PublishedEventRecipient, invocation state.Invocation, useSnapshot bool) (bool, error) {
	var binding state.PublishedEventWorkBindingSnapshot
	if useSnapshot {
		if row.Work == nil {
			return false, nil
		}
		binding = *row.Work
	} else {
		bindings, ok := l.engine.store.(state.EventWorkBindingStore)
		if !ok {
			return false, nil
		}
		byID, err := bindings.EventWorkBindingsByIDs(ctx, []string{row.ID})
		if err != nil {
			return true, eventWorkRouteError(row.ID, "load work binding", err, true)
		}
		live, ok := byID[row.ID]
		if !ok {
			return false, nil
		}
		binding = state.PublishedEventWorkBindingSnapshot{
			PolicyName: live.PolicyName, KeySelector: live.KeySelector,
			FairnessSelector: live.FairnessSelector, Action: live.Action,
		}
	}
	if _, err := l.engine.store.InvocationByID(ctx, invocation.ID); err == nil {
		return true, nil
	} else if !errors.Is(err, state.ErrNotFound) {
		return true, eventWorkRouteError(row.ID, "look up prior delivery", err, true)
	}
	selector, err := workpolicy.ParseSelector(binding.KeySelector)
	if err != nil {
		return true, eventWorkRouteError(row.ID, "parse work key selector", err, false)
	}
	key, err := selector.Resolve(invocation.Payload)
	if err != nil {
		return true, eventWorkRouteError(row.ID, "resolve work key", err, false)
	}
	if binding.Action == state.EventWorkCancelPending {
		cancellations, ok := l.engine.store.(state.WorkCancellationStore)
		if !ok {
			return true, eventWorkRouteError(row.ID, "work cancellation store unavailable", errors.New("store capability unavailable"), true)
		}
		_, err := cancellations.CancelPendingKeyedInvocations(ctx, row.AppID, binding.PolicyName, key, invocation.ID)
		if err != nil {
			return true, eventWorkRouteError(row.ID, "cancel pending work", err, true)
		}
		return true, nil
	}
	var policy workpolicy.Policy
	if useSnapshot && binding.Policy != nil {
		policy, err = binding.Policy.EffectivePolicy(binding.PolicyName)
		if err != nil {
			return true, eventWorkRouteError(row.ID, "decode accepted work policy", err, false)
		}
		invocation.WorkPolicyRevision = binding.Policy.Revision
	} else {
		// Receipts accepted before policy snapshots still resolve the live
		// policy, matching their original routing contract.
		policies, ok := l.engine.store.(state.AppWorkPolicyStore)
		if !ok {
			return true, eventWorkRouteError(row.ID, "work policy store unavailable", errors.New("store capability unavailable"), true)
		}
		record, lookupErr := policies.AppWorkPolicyByName(ctx, row.AppID, binding.PolicyName)
		if lookupErr != nil {
			return true, eventWorkRouteError(row.ID, "load work policy", lookupErr, !errors.Is(lookupErr, state.ErrNotFound))
		}
		policy = record.Policy
		invocation.WorkPolicyRevision = record.Revision
	}
	var fairness []string
	if binding.FairnessSelector != "" {
		selector, parseErr := workpolicy.ParseSelector(binding.FairnessSelector)
		if parseErr != nil {
			return true, eventWorkRouteError(row.ID, "parse fairness selector", parseErr, false)
		}
		fairnessKey, resolveErr := selector.Resolve(invocation.Payload)
		if resolveErr != nil {
			return true, eventWorkRouteError(row.ID, "resolve fairness key", resolveErr, false)
		}
		fairness = append(fairness, fairnessKey)
	}
	if _, err := l.engine.store.EnqueueKeyedInvocation(ctx, invocation, policy, key, fairness...); err != nil {
		if errors.Is(err, state.ErrConflict) {
			return true, nil
		}
		return true, eventWorkRouteError(row.ID, "enqueue keyed invocation", err, true)
	}
	if l.pool != nil {
		_ = db.Notify(ctx, l.pool, db.NotifyInvocationDue,
			fmt.Sprintf(`{"invocation_id":"%s","app_id":"%s","source":"%s"}`, invocation.ID, row.AppID, state.InvocationAsyncInvoke))
	}
	return true, nil
}

// runEventFanoutSweep drains durable claims in bounded batches. The outbox is
// populated in the same transaction as each event.published ledger row, so a
// restart or an arbitrarily long LISTEN gap cannot strand accepted events.
func (l *Loop) runEventFanoutSweep(ctx context.Context) {
	if l == nil || l.engine == nil || l.engine.store == nil {
		return
	}
	store, ok := l.engine.store.(state.PublishedEventWorkStore)
	if !ok {
		return
	}
	// ADR-20261027125625: the platform-wide events switch holds all routing
	// (receipts, recipients, recoveries, backfills). Settled receipts still
	// prune and routing health is still observed.
	routing := l.engine.eventsReleased()
	l.observeEventRoutingPause(routing)
	// Set by any part of the sweep that used its whole budget; the work
	// pool then runs the next pass at once (ADR-20261029012000).
	l.eventFanoutBacklog = false
	// Disabling adoption must still drain previously adopted receipts.
	defer l.observeEventRoutingHealth(ctx)
	if routing {
		defer l.runEventRecipientSweep(ctx)
	}
	now := time.Now().UTC()
	if l.now != nil {
		now = l.now().UTC()
	}
	l.runEventHistoryPrune(ctx, now)
	if now.Sub(l.eventFanoutLastPrune) >= 10*time.Second {
		if commands, ok := l.engine.store.(state.EventSubscriptionCapacityCommandRetentionStore); ok {
			if _, err := commands.PruneEventSubscriptionCapacityCommands(ctx, now); err != nil && l.log != nil {
				l.log.Warn("sched: prune capacity command receipts failed", "err", err)
			}
		}
		if retention, ok := l.engine.store.(state.PublishedEventRetentionStore); ok {
			if pruned, err := retention.PruneSettledPublishedEvents(ctx, now, eventReceiptPruneLimit); err != nil {
				if l.log != nil {
					l.log.Warn("sched: prune delivered event identities failed", "error_class", dispatchErrorClass(err))
				}
			} else {
				caughtUp := pruned < eventReceiptPruneLimit
				if backfills, ok := l.engine.store.(state.EventReplayBackfillStore); ok {
					if _, err := backfills.PruneEventReplayBackfills(ctx, now, api.EventReplayBackfillPruneBatch); err != nil && l.log != nil {
						l.log.Warn("sched: prune completed event replay backfills failed", "err", err)
					}
				}
				if recovery, ok := l.engine.store.(state.EventRecoveryStore); ok {
					if _, err := recovery.PruneEventRecoveries(ctx, now, api.EventRecoveryItemsPageMax); err != nil && l.log != nil {
						l.log.Warn("sched: prune event recovery jobs failed", "err", err)
					}
				}
				if caughtUp {
					l.eventFanoutLastPrune = now
				}
			}
		}
	}
	if !routing {
		return
	}
	if recovery, ok := l.engine.store.(state.EventRecoveryStore); ok {
		i := 0
		for ; i < eventFanoutRecoveryBatch; i++ {
			worked, err := recovery.ProcessNextEventRecovery(ctx, now)
			if err != nil && !l.eventJobContinue("event recovery", err) {
				break
			}
			if !worked {
				break
			}
		}
		if i == eventFanoutRecoveryBatch {
			l.eventFanoutBacklog = true
		}
	}
	l.runEventRecoveryExecutionNotifications(ctx, now)
	l.runEventReplayBackfillSweep(ctx, now)
	_, recipientSupported := store.(state.PublishedEventRecipientWorkStore)
	_, workflowSupported := store.(state.EventWorkflowRecipientAdmissionStore)
	adoption, adopting := store.(state.PublishedEventRecipientAdoptionClaimStore)
	adopting = adopting && l.eventRecipientClaims && recipientSupported && workflowSupported
	batches, batched := store.(state.PublishedEventAdoptionBatchClaimStore)
	renewer, renewing := store.(state.PublishedEventClaimRenewalStore)
	for claimed := 0; claimed < eventFanoutRecoveryBatch; {
		var works []*state.PublishedEventWork
		var err error
		if adopting && batched {
			works, err = batches.ClaimDuePublishedEventsForRecipientAdoption(ctx, l.eventFanoutNow(), eventFanoutRecoveryBatch-claimed)
		} else {
			var work *state.PublishedEventWork
			if adopting {
				work, err = adoption.ClaimDuePublishedEventForRecipientAdoption(ctx, l.eventFanoutNow())
			} else {
				work, err = store.ClaimDuePublishedEvent(ctx, l.eventFanoutNow())
			}
			if err == nil {
				works = append(works, work)
			} else if errors.Is(err, state.ErrNotFound) {
				err = nil
			}
		}
		if err != nil {
			l.ops.ObserveEventRoutingOutcome(wire.EventRoutingClaimError)
			if l.log != nil {
				l.log.Warn("sched: claim event fanout failed", "error_class", dispatchErrorClass(err))
			}
			return
		}
		if len(works) == 0 {
			return
		}
		var next atomic.Int64
		stop := func() {}
		if renewing {
			stop = l.keepEventClaims(ctx, func(ctx context.Context, now time.Time) error {
				return renewer.RenewPublishedEventClaims(ctx, works[next.Load():], now)
			})
		}
		for i, work := range works {
			next.Store(int64(i))
			if ctx.Err() != nil {
				stop()
				l.releaseEventAdoptionClaims(ctx, batches, works[i:])
				return
			}
			l.routeClaimedEventReceipt(ctx, store, work, l.eventFanoutNow())
		}
		stop()
		claimed += len(works)
	}
	l.eventFanoutBacklog = true
}

// routeClaimedEventReceipt adopts a claimed receipt's recipients for
// independent routing or, where that is unavailable, routes it whole.
func (l *Loop) routeClaimedEventReceipt(ctx context.Context, store state.PublishedEventWorkStore, work *state.PublishedEventWork, now time.Time) {
	var routeErr error
	if recipients, ok := l.engine.store.(state.PublishedEventRecipientWorkStore); ok && l.eventRecipientClaims && work.SnapshotCaptured && l.eventRecipientAdoptionSupported(work) {
		routeErr = recipients.InitializePublishedEventRecipients(ctx, work, now)
		if routeErr == nil {
			return
		}
	} else if work.SnapshotCaptured {
		routeErr = l.routePublishedEventSnapshot(ctx, work)
	} else if _, ok := l.engine.store.(state.EventSubscriptionMatcherStore); ok {
		// Receipts accepted before the snapshot migration retain their
		// existing current-subscription routing behavior.
		routeErr = l.routePublishedEventAt(ctx, string(work.Payload), work.CreatedAt)
	} else {
		routeErr = errors.New("sched: legacy event receipt requires subscription matcher")
	}
	if routeErr != nil && !eventFanoutCapacityWait(routeErr) && l.log != nil {
		l.log.Warn("sched: event fanout failed", "outbox_id", work.ID, "error_class", dispatchErrorClass(routeErr))
	}
	if work.Delivered {
		return
	}
	if err := store.FinishPublishedEvent(ctx, work.ID, work.ClaimToken, routeErr); err != nil && l.log != nil {
		l.log.Warn("sched: finish event fanout failed", "outbox_id", work.ID, "error_class", dispatchErrorClass(err))
	}
}

// releaseEventAdoptionClaims hands back a batch's unadopted receipts when the
// sweep stops early, so a restart does not leave them waiting out their lease.
func (l *Loop) releaseEventAdoptionClaims(ctx context.Context, store state.PublishedEventAdoptionBatchClaimStore, works []*state.PublishedEventWork) {
	if store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), eventFanoutReleaseTimeout)
	defer cancel()
	for _, work := range works {
		if err := store.ReleasePublishedEventAdoptionClaim(ctx, work); err != nil && l.log != nil {
			l.log.Warn("sched: release event adoption claim failed", "outbox_id", work.ID, "error_class", dispatchErrorClass(err))
		}
	}
}

func (l *Loop) runEventReplayBackfillSweep(ctx context.Context, now time.Time) {
	store, ok := l.engine.store.(state.EventReplayBackfillStore)
	if !ok {
		return
	}
	l.runEventReplayBackfillLifecycle(ctx, now)
	for i := 0; i < eventFanoutRecoveryBatch; i++ {
		worked, err := store.ProcessNextEventReplayBackfill(ctx, now)
		if err != nil && !l.eventJobContinue("event replay backfill page", err) {
			return
		}
		if !worked {
			return
		}
	}
	l.eventFanoutBacklog = true
}

// eventJobContinue logs a failed recovery or backfill pass and reports
// whether the sweep may go on: a job whose own work failed was backed off
// (ADR-20261028095548), so the next job in line goes ahead.
func (l *Loop) eventJobContinue(work string, err error) bool {
	var jobErr *state.EventJobError
	if !errors.As(err, &jobErr) {
		if l.log != nil {
			l.log.Warn("sched: process "+work+" failed", "err", err)
		}
		return false
	}
	if l.log != nil {
		l.log.Warn("sched: "+work+" job failed", "job_id", jobErr.JobID, "failure", jobErr.Code, "ended", jobErr.Ended, "err", jobErr.Err)
	}
	return true
}

// runEventReplayBackfillLifecycle expires idle backfills and finishes
// releasing ended ones (ADR-20261028095548), at most every 10 s. It runs only
// while routing is released, so a paused event bus expires nothing.
func (l *Loop) runEventReplayBackfillLifecycle(ctx context.Context, now time.Time) {
	lifecycle, ok := l.engine.store.(state.EventReplayBackfillLifecycleStore)
	if !ok || now.Sub(l.eventBackfillLifecycleAt) < 10*time.Second {
		return
	}
	l.eventBackfillLifecycleAt = now
	if _, err := lifecycle.ExpireIdleEventReplayBackfills(ctx, now, api.EventReplayBackfillPruneBatch); err != nil && l.log != nil {
		l.log.Warn("sched: expire idle event replay backfills failed", "err", err)
	}
	if _, err := lifecycle.ReleaseEndedEventReplayBackfills(ctx, api.EventReplayBackfillPruneBatch); err != nil && l.log != nil {
		l.log.Warn("sched: release ended event replay backfills failed", "err", err)
	}
}

// WithEventRecipientClaims overrides the default independent recipient adoption.
// Disable adoption during mixed-version upgrades; adopted work always drains.
func (l *Loop) WithEventRecipientClaims(enabled bool) *Loop {
	l.eventRecipientClaims = enabled
	return l
}

func (l *Loop) runEventRecipientSweep(ctx context.Context) {
	store, ok := l.engine.store.(state.PublishedEventRecipientWorkStore)
	if !ok {
		return
	}
	batches, batched := l.engine.store.(state.PublishedEventRecipientBatchClaimStore)
	renewer, renewing := l.engine.store.(state.PublishedEventClaimRenewalStore)
	for routed := 0; routed < eventFanoutRecoveryBatch; {
		var works []*state.PublishedEventRecipientWork
		var err error
		if batched {
			works, err = batches.ClaimDuePublishedEventRecipients(ctx, l.eventFanoutNow(), min(eventFanoutClaimBatch, eventFanoutRecoveryBatch-routed), l.workflowsDispatched)
		} else {
			var work *state.PublishedEventRecipientWork
			if work, err = store.ClaimDuePublishedEventRecipient(ctx, l.eventFanoutNow(), l.workflowsDispatched); err == nil {
				works = append(works, work)
			} else if errors.Is(err, state.ErrNotFound) {
				err = nil
			}
		}
		if err != nil {
			l.ops.ObserveEventRoutingOutcome(wire.EventRoutingClaimError)
			if l.log != nil {
				l.log.Error("sched: claim event recipient failed", "error_class", dispatchErrorClass(err))
			}
			return
		}
		if len(works) == 0 {
			return
		}
		var next atomic.Int64
		stop := func() {}
		if renewing {
			stop = l.keepEventClaims(ctx, func(ctx context.Context, now time.Time) error {
				return renewer.RenewPublishedEventRecipientClaims(ctx, works[next.Load():], now)
			})
		}
		for i, work := range works {
			next.Store(int64(i))
			if ctx.Err() != nil {
				stop()
				l.releaseEventRecipientClaims(ctx, batches, works[i:])
				return
			}
			l.routeEventRecipient(ctx, store, work, l.eventFanoutNow())
		}
		stop()
		routed += len(works)
	}
	l.eventFanoutBacklog = true
}

func (l *Loop) eventFanoutNow() time.Time {
	if l.now != nil {
		return l.now().UTC()
	}
	return time.Now().UTC()
}

// releaseEventRecipientClaims hands back a batch's unprocessed claims when the
// sweep stops early, so a restart does not leave them waiting out their lease.
func (l *Loop) releaseEventRecipientClaims(ctx context.Context, store state.PublishedEventRecipientBatchClaimStore, works []*state.PublishedEventRecipientWork) {
	if store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), eventFanoutReleaseTimeout)
	defer cancel()
	for _, work := range works {
		if err := store.ReleasePublishedEventRecipientClaim(ctx, work); err != nil && l.log != nil {
			l.log.Warn("sched: release event recipient claim failed", "outbox_id", work.OutboxID,
				"subscription_id", work.Recipient.ID, "error_class", dispatchErrorClass(err))
		}
	}
}

func (l *Loop) routeEventRecipient(ctx context.Context, store state.PublishedEventRecipientWorkStore, work *state.PublishedEventRecipientWork, now time.Time) {
	if state.EventSchemaVersionMismatch(work.Recipient, work.Payload) {
		filtered := state.EventSchemaVersionFilteredProgress(work.PreviousProgress, max(0, work.TotalAttempts-1), now)
		if err := store.FinishPublishedEventRecipient(ctx, work, filtered, now); err != nil && l.log != nil {
			l.log.Error("sched: filter event schema version", "err", err)
		}
		return
	}
	if state.EventDeliveryExpired(work.Recipient, work.AcceptedAt, work.PreviousProgress, now) {
		expired := state.EventDeliveryExpiredProgress(work.PreviousProgress, max(0, work.TotalAttempts-1), now)
		if err := store.FinishPublishedEventRecipient(ctx, work, expired, now); err != nil && l.log != nil {
			l.log.Error("sched: expire event delivery", "err", err)
		}
		return
	}
	workflowHeld := l.workflowEventHeld(ctx, work.Recipient)
	if l.eventsHeld(ctx, work.Recipient, work.Payload) || workflowHeld {
		if l.expireHeldEventRecipient(ctx, store, work, now) {
			return
		}
		next := state.EventDeliveryHoldRecheck(work.AcceptedAt, now)
		wait := state.EventCapabilityWaitProgress(work.PreviousProgress, work.TotalAttempts, next)
		if workflowHeld {
			wait = state.EventWorkflowWaitProgress(work.PreviousProgress, work.TotalAttempts, state.EventWorkflowCapabilityWaitReason, next)
		}
		if err := store.FinishPublishedEventRecipient(ctx, work, wait, next); err != nil && l.log != nil {
			l.log.Error("sched: hold event recipient while events is off", "err", err)
		}
		return
	}
	if breaker, ok := l.engine.store.(state.EventCircuitBreakerStore); ok {
		reason, next, err := breaker.AcquireEventCircuitPermit(ctx, work, now)
		if err != nil {
			reason, next = "circuit_probe_wait", now.Add(time.Second)
			if l.log != nil {
				l.log.Error("sched: acquire event circuit permit failed", "err", err)
			}
		}
		if reason != "" {
			wait := state.EventCircuitWaitProgress(work.PreviousProgress, work.TotalAttempts, reason, next)
			if err := store.FinishPublishedEventRecipient(ctx, work, wait, next); err != nil && l.log != nil {
				l.log.Error("sched: defer event circuit delivery", "err", err)
			}
			return
		}
	}
	startedAt := time.Now()
	var envelope events.Envelope
	routeErr := json.Unmarshal(work.Payload, &envelope)
	if routeErr == nil {
		routeErr = envelope.Validate()
	}
	var eventPayload []byte
	if routeErr == nil {
		eventPayload, routeErr = json.Marshal(envelope)
	}
	matched := false
	if routeErr == nil {
		if len(work.Recipient.Workflow) != 0 {
			admission, ok := l.engine.store.(state.EventWorkflowRecipientAdmissionStore)
			if !ok {
				routeErr = &eventFanoutRouteError{code: state.EventFanoutFailureCodeInternal, retryable: true,
					err: errors.New("workflow recipient admission store is unavailable")}
			} else {
				result, err := admission.AdmitEventWorkflowRecipient(ctx, state.PublishedEventRoutingClaim{
					OutboxID: work.OutboxID, SubscriptionID: work.Recipient.ID,
					ClaimToken: work.ClaimToken, Generation: work.Generation,
				})
				if err == nil {
					if result.CapacityDeferred {
						l.ops.ObserveEventDeliveryCapacityDeferral(result.Progress.CapacityScope)
					}
					l.ops.ObserveEventRoutingOutcome(eventRoutingOutcome(result.Progress))
					return
				}
				matched, routeErr = result.Matched, err
			}
		} else if admission, ok := l.engine.store.(state.PublishedEventRecipientAdmissionStore); ok && work.Recipient.ObjectNotification == nil {
			result, err := l.admitEventRecipient(ctx, admission, state.PublishedEventRoutingClaim{
				OutboxID: work.OutboxID, SubscriptionID: work.Recipient.ID,
				ClaimToken: work.ClaimToken, Generation: work.Generation, BackfillJobID: work.BackfillJobID,
			})
			if err == nil {
				l.ops.ObserveEventRoutingOutcome(eventRoutingOutcome(result.Progress))
				return
			}
			matched, routeErr = result.Matched, err
		} else {
			matched, routeErr = l.routeSubscription(ctx, envelope, eventPayload, work.Recipient, now, true, work.OutboxID)
		}
	}
	if errors.Is(routeErr, state.ErrWorkflowEventPlanIneligible) {
		if l.expireHeldEventRecipient(ctx, store, work, now) {
			return
		}
		next := state.EventDeliveryHoldRecheck(work.AcceptedAt, now)
		wait := state.EventWorkflowWaitProgress(work.PreviousProgress, work.TotalAttempts, state.EventWorkflowPlanWaitReason, next)
		if err := store.FinishPublishedEventRecipient(ctx, work, wait, next); err != nil && l.log != nil {
			l.log.Error("sched: hold workflow recipient for plan", "err", err)
		}
		return
	}
	finishedAt := l.eventFanoutNow()
	progress, next := eventRoutingRetryOutcome(work.Recipient, work.PreviousProgress, work.TotalAttempts, work.Attempts-work.GenerationCapacityDeferrals, work.CapacityDeferrals, work.Generation, matched, routeErr, finishedAt, time.Since(startedAt), eventRoutingRetrySeed(work.OutboxID, work.Recipient.ID, work.Generation, work.Attempts-work.GenerationCapacityDeferrals))
	if len(progress.LastError) > 1024 {
		progress.LastError = progress.LastError[:1024]
	}

	l.ops.ObserveEventRoutingOutcome(eventRoutingOutcome(progress))
	if err := store.FinishPublishedEventRecipient(ctx, work, progress, next); err != nil && l.log != nil {
		l.log.Error("sched: finish event recipient failed", "outbox_id", work.OutboxID,
			"subscription_id", work.Recipient.ID, "error_class", dispatchErrorClass(err))
	} else if progress.State == state.PublishedEventRecipientFailed && l.log != nil {
		l.log.Error("sched: event recipient routing failed", "outbox_id", work.OutboxID,
			"subscription_id", work.Recipient.ID, "failure_code", progress.FailureCode,
			"retryable", progress.Retryable, "error_class", dispatchErrorClass(routeErr))
	}
}

// eventRoutingOutcome labels a recipient's routing result for
// schedd_event_routing_outcomes_total: routed when it settled, waiting when it
// holds for delivery capacity, retry when it failed and is due again, failed
// when its routing ended for good.
func eventRoutingOutcome(progress state.PublishedEventRecipientProgress) string {
	switch {
	case progress.State == state.PublishedEventRecipientFailed:
		return wire.EventRoutingFailed
	case progress.State != state.PublishedEventRecipientPending:
		return wire.EventRoutingRouted
	case progress.CapacityScope != "":
		return wire.EventRoutingWaiting
	default:
		return wire.EventRoutingRetry
	}
}

// Advisory wakes follow the commit. The invocation drain also polls, so a
// lost notification or an unknown commit response cannot lose admitted work.
func (l *Loop) admitEventRecipient(ctx context.Context, store state.PublishedEventRecipientAdmissionStore, claim state.PublishedEventRoutingClaim) (state.PublishedEventRoutingResult, error) {
	result, err := store.AdmitPublishedEventRecipient(ctx, claim)
	if err == nil && result.CapacityDeferred {
		l.ops.ObserveEventDeliveryCapacityDeferral(result.Progress.CapacityScope)
	}
	if err == nil && result.InvocationCreated && l.pool != nil {
		_ = db.Notify(ctx, l.pool, db.NotifyInvocationDue,
			fmt.Sprintf(`{"invocation_id":"%s","app_id":"%s","source":"%s"}`, result.DeliveryID, result.AppID, state.InvocationAsyncInvoke))
	}
	return result, err
}

func (l *Loop) observeEventRoutingHealth(ctx context.Context) {
	if l.ops == nil || !l.eventRoutingHealthDue(l.eventFanoutNow()) {
		return
	}
	if store, ok := l.engine.store.(state.EventRoutingHealthStore); ok {
		h, err := store.EventRoutingHealth(ctx)
		if err == nil {
			l.ops.SetEventRoutingHealth(h.CapacityWaiting, h.OldestPendingSeconds)
		}
	}
}

// Inspect every joined error so a real failure alongside a capacity wait still
// produces a failure warning. Single wrappers preserve the same classification.
func eventFanoutCapacityWait(err error) bool {
	if err == nil {
		return false
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		children := joined.Unwrap()
		for _, child := range children {
			if !eventFanoutCapacityWait(child) {
				return false
			}
		}
		return len(children) > 0
	}
	if child := errors.Unwrap(err); child != nil {
		return eventFanoutCapacityWait(child)
	}
	return errors.Is(err, state.ErrEventDeliveryCapacity)
}

// Detail retention is independent of receipt settlement. Parent SKIP LOCKED
// locks make this maintenance yield to active routing and operator replay.
func (l *Loop) runEventHistoryPrune(ctx context.Context, now time.Time) {
	if now.Sub(l.eventFanoutHistoryLastPrune) < 10*time.Second {
		return
	}
	retention, ok := l.engine.store.(state.EventFanoutHistoryRetentionStore)
	if !ok {
		return
	}
	if _, err := retention.PruneEventFanoutHistory(ctx, now, api.EventRoutingHistoryPruneBatch); err != nil {
		if l.log != nil {
			l.log.Warn("sched: compact routing history failed", "error_class", dispatchErrorClass(err))
		}
		return
	}
	l.eventFanoutHistoryLastPrune = now
}

func (l *Loop) eventRecipientAdoptionSupported(work *state.PublishedEventWork) bool {
	for _, recipient := range work.RecipientSnapshot {
		if len(recipient.Workflow) != 0 {
			_, supported := l.engine.store.(state.EventWorkflowRecipientAdmissionStore)
			return supported
		}
	}
	return true
}

// eventsHeld reports a customer event's recipient whose app's account has the
// events capability off (ADR-20261027125625); it waits without spending a
// routing attempt. Platform sources (gregale.*) belong to their own
// capabilities and stop only with the platform-wide switch.
func (l *Loop) eventsHeld(ctx context.Context, recipient state.PublishedEventRecipient, payload []byte) bool {
	if l == nil || l.engine == nil || l.engine.capabilities == nil || recipient.AppID == "" {
		return false
	}
	var event struct {
		Source string `json:"source"`
	}
	if json.Unmarshal(payload, &event) != nil || strings.HasPrefix(event.Source, "gregale.") {
		return false
	}
	return !l.engine.appEventsAllowed(ctx, recipient.AppID)
}

// workflowEventHeld applies the workflows switch only to workflow recipients;
// ordinary event subscriptions remain independently routable.
// expireHeldEventRecipient moves a delivery held past api.EventDeliveryHoldMax
// (events or workflows off for its app, or its plan lost workflows) to the
// dead-letter queue as delivery_held_expired, so its outbox row can settle
// and be pruned (ADR-20261027125625 amendment 2026-11-13). It reports whether
// it did.
func (l *Loop) expireHeldEventRecipient(ctx context.Context, store state.PublishedEventRecipientWorkStore, work *state.PublishedEventRecipientWork, now time.Time) bool {
	if !state.EventDeliveryHoldExpired(work.AcceptedAt, now) {
		return false
	}
	expired := state.EventDeliveryHeldExpiredProgress(work.PreviousProgress, work.TotalAttempts, now)
	if err := store.FinishPublishedEventRecipient(ctx, work, expired, now); err != nil && l.log != nil {
		l.log.Error("sched: dead-letter held event delivery", "err", err)
	}
	return true
}

func (l *Loop) workflowEventHeld(ctx context.Context, recipient state.PublishedEventRecipient) bool {
	if len(recipient.Workflow) == 0 || l == nil || l.engine == nil {
		return false
	}
	if l.engine.capabilities != nil && !l.engine.capabilities.Released("workflows") {
		return true
	}
	return !l.workflowCapabilityAllowed(ctx, recipient.AppID)
}

// observeEventRoutingPause logs when the platform-wide events switch stops or
// resumes routing.
func (l *Loop) observeEventRoutingPause(routing bool) {
	if l.eventRoutingPaused == !routing {
		return
	}
	l.eventRoutingPaused = !routing
	if l.log == nil {
		return
	}
	if routing {
		l.log.Info("sched: event routing resumed: the events capability is back on")
	} else {
		l.log.Warn("sched: event routing paused: the events capability is switched off platform-wide")
	}
}

// eventRoutingHealthInterval bounds how often a node reads routing health
// (ADR-614 amendment 2026-10-27). The read aggregates every unsettled receipt
// on the platform, and sweeps run every few seconds and on every publish.
const eventRoutingHealthInterval = 15 * time.Second

// eventRoutingHealthDue reports whether the routing health gauges are due a
// refresh at now, and records the refresh when they are.
func (l *Loop) eventRoutingHealthDue(now time.Time) bool {
	if !l.eventRoutingHealthAt.IsZero() && now.Sub(l.eventRoutingHealthAt) < eventRoutingHealthInterval {
		return false
	}
	l.eventRoutingHealthAt = now
	return true
}
