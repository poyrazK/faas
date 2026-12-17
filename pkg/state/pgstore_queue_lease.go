package state

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var _ QueueLeaseStore = (*PgStore)(nil)

// LeaseQueueMessages claims up to req.MaxMessages ready production messages
// for the app's enabled pull binding (ADR-1140). The binding row lock
// serializes concurrent leasers so unexpired leases never exceed
// max_concurrency.
func (s *PgStore) LeaseQueueMessages(ctx context.Context, req QueueLeaseRequest) ([]QueueLease, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	leases, err := leaseQueueMessagesTx(ctx, tx, req, false)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("state: lease queue messages: %w", err)
	}
	return leases, nil
}

// A hosted agent also records the requesting thread in this transaction.
func leaseQueueMessagesTx(ctx context.Context, tx pgx.Tx, req QueueLeaseRequest, hosted bool) ([]QueueLease, error) {
	account, err := readEnvironmentQueueDeliveryAccount(ctx, tx, req.AccountID, req.AppID)
	if err != nil {
		return nil, err
	}
	messages, visibility, err := queueLeaseLimits(account, req)
	if err != nil {
		return nil, err
	}
	limits := api.MustLimitsFor(account.Plan)
	q := sqlc.New()
	app := mustPgUUID(req.AppID)
	binding, err := q.QueueLeaseLockBinding(ctx, tx, sqlc.QueueLeaseLockBindingParams{
		AccountID: mustPgUUID(req.AccountID), AppID: app, QueueName: req.QueueName})
	if err != nil {
		return nil, mapErr(err)
	}
	active, err := q.QueueLeaseActiveCount(ctx, tx, sqlc.QueueLeaseActiveCountParams{AppID: app, BindingID: binding.ID, QueueName: binding.QueueName})
	if err != nil {
		return nil, err
	}
	messages = min(messages, int(binding.MaxConcurrency)-int(active))
	if messages <= 0 {
		return []QueueLease{}, nil
	}
	candidateLimit := messages * 4
	if hosted {
		// Limit lock attempts, not the number of oversized payloads skipped.
		candidateLimit = max(candidateLimit, hostedQueueLeaseCandidates)
	}
	page := sqlc.QueueLeaseCandidatesParams{
		Hosted: hosted, HostedPayloadTextBytes: hostedPayloadTextBytes,
		AppID: app, BindingID: binding.ID, QueueName: binding.QueueName, CandidateLimit: int32(candidateLimit)}
	instance := pgtype.Text{String: req.InstanceID, Valid: req.InstanceID != ""}
	leases := make([]QueueLease, 0, messages)
	usedBytes := 0
	for remaining := candidateLimit; remaining > 0; {
		candidates, err := q.QueueLeaseCandidates(ctx, tx, page)
		if err != nil {
			return nil, err
		}
		for _, candidate := range candidates {
			if hosted {
				// JSONB spacing and Go escaping make the SQL size test
				// inexact. Skip these before taking any row or lane locks.
				if _, err := agentQueuePayload(candidate.HostedPayload); err != nil {
					continue
				}
			}
			remaining--
			fits := func(inv Invocation) bool { return queueLeaseFits(len(leases), usedBytes, inv) }
			var lease QueueLease
			var ok bool
			if candidate.WorkPolicyName.Valid {
				lease, ok, err = leaseKeyedQueueCandidateTx(ctx, tx, q, req.AppID, app, candidate, visibility, instance, limits, hosted, fits)
			} else {
				lease, ok, err = leaseQueueCandidateTx(ctx, tx, q, app, candidate.ID, visibility, instance, limits, hosted, fits)
			}
			if errors.Is(err, errQueueLeaseFull) {
				return leases, nil
			}
			if err != nil {
				return nil, err
			}
			if ok {
				leases = append(leases, lease)
				usedBytes += queueLeaseBytes(lease.Invocation)
			}
			if len(leases) == messages || remaining == 0 {
				return leases, nil
			}
		}
		if !hosted || len(candidates) < candidateLimit {
			break
		}
		// Use the last scanned row, even when the entire page was skipped.
		last := candidates[len(candidates)-1]
		page.AfterDue, page.AfterCreated, page.AfterID = last.DueAt, last.CreatedAt, last.ID
	}
	return leases, nil
}

// leaseKeyedQueueCandidateTx leases a work-policy row only as its lane's head
// (ADR-20261112193306, the ADR-374 lane rule push consumers already follow):
// one running row per app, policy and key, in admission order, a retrying
// head blocking later rows. The lane and fairness locks come before the row
// lock, the order keyed enqueue and the push claim take them. The claim runs
// in a savepoint because the lane check may commit lane expiries.
func leaseKeyedQueueCandidateTx(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, appID string, app pgtype.UUID, candidate sqlc.QueueLeaseCandidatesRow,
	visibility int, instance pgtype.Text, limits api.Limits, hosted bool, fits func(Invocation) bool) (QueueLease, bool, error) {
	id := uuid.UUID(candidate.ID.Bytes).String()
	lane, err := tx.Begin(ctx)
	if err != nil {
		return QueueLease{}, false, err
	}
	defer func() { _ = lane.Rollback(context.WithoutCancel(ctx)) }()
	err = lockKeyedClaimTx(ctx, lane, id, appID, candidate.WorkPolicyName.String, candidate.WorkKeyDigest)
	if err == nil && candidate.WorkFairnessLimit.Valid {
		err = lockFairnessClaimTx(ctx, lane, appID, candidate.WorkPolicyName.String, candidate.WorkFairnessDigest, int(candidate.WorkFairnessLimit.Int32))
	}
	if errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) {
		// Not the head, its fairness group is full, or it just expired.
		return QueueLease{}, false, nil
	}
	if err != nil {
		return QueueLease{}, false, err
	}
	lease, ok, err := leaseQueueCandidateTx(ctx, lane, q, app, candidate.ID, visibility, instance, limits, hosted, fits)
	if err != nil {
		return QueueLease{}, false, err
	}
	if err := lane.Commit(ctx); err != nil {
		return QueueLease{}, false, err
	}
	return lease, ok, nil
}

// A hosted lease skips payloads larger than one inbox result. The SQL bound
// is twice the limit: PostgreSQL's jsonb text adds at most one space per
// compact byte, so a payload over it can never fit. The exact check runs on
// the locked row.
const (
	hostedPayloadTextBytes     = 2 * api.AgentQueuePayloadBytes
	hostedQueueLeaseCandidates = 32
)

// errQueueLeaseFull stops a lease whose next message would pass the response
// budget; the message stays pending for the next call.
var errQueueLeaseFull = errors.New("state: queue lease response budget reached")

// leaseQueueCandidateTx leases one candidate, or dead-letters it when earlier
// leases already spent its attempt budget. A row another caller changed is
// skipped.
func leaseQueueCandidateTx(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, app, id pgtype.UUID, visibility int, instance pgtype.Text,
	limits api.Limits, hosted bool, fits func(Invocation) bool) (QueueLease, bool, error) {
	row, err := q.LockQueueLeaseInvocation(ctx, tx, id)
	if err != nil {
		return QueueLease{}, false, mapErr(err)
	}
	inv, err := invocationFromSQLC(row)
	if err != nil {
		return QueueLease{}, false, err
	}
	if inv.State != InvocationPending {
		return QueueLease{}, false, nil
	}
	if environmentQueueDeliveryAttemptsExhausted(inv, limits) {
		_, err := q.QueueLeaseExhaustInvocation(ctx, tx, sqlc.QueueLeaseExhaustInvocationParams{ID: id, AppID: app, Attempt: row.Attempts})
		return QueueLease{}, false, err
	}
	if hosted {
		if _, err := agentQueuePayload(inv.Payload); err != nil {
			// Too large for a hosted agent: leave it, attempt unspent,
			// for a native consumer and try the next candidate.
			return QueueLease{}, false, nil
		}
	}
	if !fits(inv) {
		return QueueLease{}, false, errQueueLeaseFull
	}
	row, err = q.QueueLeaseClaimInvocation(ctx, tx, sqlc.QueueLeaseClaimInvocationParams{
		LeaseSeconds: int32(visibility), InstanceID: instance, ID: id, AppID: app})
	if errors.Is(err, pgx.ErrNoRows) {
		return QueueLease{}, false, nil
	}
	if err != nil {
		return QueueLease{}, false, err
	}
	inv, err = invocationFromSQLC(row)
	if err != nil {
		return QueueLease{}, false, err
	}
	receipt, digest, err := newQueueLeaseReceipt(inv.ID)
	if err != nil {
		return QueueLease{}, false, err
	}
	if err := q.UpsertQueueLeaseReceipt(ctx, tx, sqlc.UpsertQueueLeaseReceiptParams{InvocationID: id, Attempt: row.Attempts,
		ReplayGeneration: row.ReplayGeneration, TokenHash: digest, LeaseExpiresAt: row.LeaseExpiresAt}); err != nil {
		return QueueLease{}, false, err
	}
	return QueueLease{Invocation: inv, Receipt: receipt}, true, nil
}

func (s *PgStore) AckQueueLeases(ctx context.Context, accountID, appID, queueName string, receipts []string) (QueueLeaseOutcome, error) {
	return s.settleQueueLeases(ctx, accountID, appID, queueName, receipts, s.ackQueueLeaseTx)
}

func (s *PgStore) ackQueueLeaseTx(ctx context.Context, tx pgx.Tx, inv Invocation, _ time.Time) (bool, error) {
	if _, err := s.completeInvocationTx(ctx, tx, inv.ID, inv.Attempts, nil, true); err != nil {
		if errors.Is(err, ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	return true, sqlc.New().DeleteQueueLeaseReceipt(ctx, tx, mustPgUUID(inv.ID))
}

func (s *PgStore) NackQueueLeases(ctx context.Context, accountID, appID, queueName string, receipts []string, delay time.Duration, lastError string) (QueueLeaseOutcome, error) {
	return s.settleQueueLeases(ctx, accountID, appID, queueName, receipts, func(ctx context.Context, tx pgx.Tx, inv Invocation, now time.Time) (bool, error) {
		account, err := readEnvironmentQueueDeliveryAccount(ctx, tx, accountID, appID)
		if err != nil {
			return false, err
		}
		next, err := queueLeaseRetry(inv, account.Plan, now, delay, lastError)
		if err != nil {
			return false, err
		}
		return retryQueueLeaseTx(ctx, tx, inv, next)
	})
}

func retryQueueLeaseTx(ctx context.Context, tx pgx.Tx, inv, next Invocation) (bool, error) {
	args := sqlc.RetryQueueLeaseInvocationParams{State: string(next.State), LastError: next.LastError,
		DueAt: pgtype.Timestamptz{Time: next.DueAt, Valid: true}, ID: mustPgUUID(inv.ID),
		Attempt: int32(inv.Attempts), ReplayGeneration: inv.ReplayGeneration}
	if next.Outcome != nil {
		args.Outcome = pgtype.Text{String: string(*next.Outcome), Valid: true}
	}
	if next.CompletedAt != nil {
		args.CompletedAt = pgtype.Timestamptz{Time: *next.CompletedAt, Valid: true}
	}
	q := sqlc.New()
	count, err := q.RetryQueueLeaseInvocation(ctx, tx, args)
	if err != nil || count != 1 {
		return false, err
	}
	return true, q.DeleteQueueLeaseReceipt(ctx, tx, mustPgUUID(inv.ID))
}

func (s *PgStore) ExtendQueueLeases(ctx context.Context, accountID, appID, queueName string, receipts []string, visibilitySeconds int) (QueueLeaseOutcome, error) {
	account, err := queuePolicyAccountDB(ctx, s.pool, accountID, appID, false)
	if err != nil {
		return QueueLeaseOutcome{}, err
	}
	if _, _, err := queueLeaseLimits(account, QueueLeaseRequest{QueueName: queueName, MaxMessages: 1, VisibilitySeconds: visibilitySeconds}); err != nil {
		return QueueLeaseOutcome{}, err
	}
	if visibilitySeconds == 0 {
		visibilitySeconds = api.QueueLeaseDefaultVisibilitySeconds
	}
	lifetime := time.Duration(api.MustLimitsFor(account.Plan).MaxAsyncInvocationDeadlineSeconds) * time.Second
	return s.settleQueueLeases(ctx, accountID, appID, queueName, receipts, func(ctx context.Context, tx pgx.Tx, inv Invocation, now time.Time) (bool, error) {
		q := sqlc.New()
		receipt, err := q.ReadQueueLeaseReceipt(ctx, tx, mustPgUUID(inv.ID))
		if err != nil {
			return false, mapErr(err)
		}
		seconds, ok := queueLeaseExtension(receipt.IssuedAt.Time, now, visibilitySeconds, lifetime)
		if !ok {
			return false, nil
		}
		_, err = extendQueueLeaseTx(ctx, tx, inv, seconds)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	})
}

func extendQueueLeaseTx(ctx context.Context, tx pgx.Tx, inv Invocation, seconds int) (time.Time, error) {
	q := sqlc.New()
	until, err := q.ExtendQueueLeaseInvocation(ctx, tx, sqlc.ExtendQueueLeaseInvocationParams{LeaseSeconds: int32(seconds),
		ID: mustPgUUID(inv.ID), Attempt: int32(inv.Attempts), ReplayGeneration: inv.ReplayGeneration})
	if err != nil {
		return time.Time{}, err
	}
	return until.Time.UTC(), q.ExtendQueueLeaseReceipt(ctx, tx, sqlc.ExtendQueueLeaseReceiptParams{LeaseExpiresAt: until, InvocationID: mustPgUUID(inv.ID)})
}

// settleQueueLeases applies one receipt at a time, each in its own
// transaction, so a stale or foreign receipt never blocks the rest.
func (s *PgStore) settleQueueLeases(ctx context.Context, accountID, appID, queueName string, receipts []string,
	apply func(context.Context, pgx.Tx, Invocation, time.Time) (bool, error)) (QueueLeaseOutcome, error) {
	if len(receipts) == 0 || len(receipts) > api.QueueLeaseMaxReceipts {
		return QueueLeaseOutcome{}, ErrInvalidArgument
	}
	out := QueueLeaseOutcome{Succeeded: []string{}, Failed: []QueueLeaseFailure{}}
	for _, receipt := range receipts {
		reason, err := s.settleQueueLease(ctx, accountID, appID, queueName, receipt, apply)
		if err != nil {
			return QueueLeaseOutcome{}, err
		}
		if reason == "" {
			out.Succeeded = append(out.Succeeded, receipt)
		} else {
			out.Failed = append(out.Failed, QueueLeaseFailure{Receipt: receipt, Reason: reason})
		}
	}
	return out, nil
}

func (s *PgStore) settleQueueLease(ctx context.Context, accountID, appID, queueName, receipt string,
	apply func(context.Context, pgx.Tx, Invocation, time.Time) (bool, error)) (string, error) {
	id, digest, ok := parseQueueLeaseReceipt(receipt)
	if !ok {
		return QueueLeaseReasonInvalid, nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := queuePolicyAccountDB(ctx, tx, accountID, appID, true); err != nil {
		return "", err
	}
	q := sqlc.New()
	row, err := q.LockQueueLeaseInvocation(ctx, tx, mustPgUUID(id))
	if errors.Is(err, pgx.ErrNoRows) {
		return QueueLeaseReasonInvalid, nil
	}
	if err != nil {
		return "", err
	}
	inv, err := invocationFromSQLC(row)
	if err != nil {
		return "", err
	}
	if inv.AccountID != accountID || inv.AppID != appID {
		return QueueLeaseReasonInvalid, nil
	}
	r, err := q.ReadQueueLeaseReceipt(ctx, tx, row.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return QueueLeaseReasonExpired, nil
	}
	if err != nil {
		return "", err
	}
	now, err := q.QueueLeaseClock(ctx, tx)
	if err != nil {
		return "", err
	}
	held := queueLeaseReceipt{Attempt: int(r.Attempt), ReplayGeneration: r.ReplayGeneration, TokenHash: r.TokenHash}
	bindingID := ""
	if inv.QueueName != queueName && inv.QueueBindingID != "" {
		id, err := q.QueueLeaseBindingForQueue(ctx, tx, sqlc.QueueLeaseBindingForQueueParams{
			AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), QueueName: queueName})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
		bindingID = uuidString(id)
	}
	if !queueLeaseOwned(inv, accountID, appID, queueName, bindingID, held, digest, now.Time) {
		return QueueLeaseReasonExpired, nil
	}
	applied, err := apply(ctx, tx, inv, now.Time)
	if err != nil {
		return "", err
	}
	if !applied {
		return QueueLeaseReasonExpired, nil
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("state: settle queue lease: %w", err)
	}
	return "", nil
}

func (s *PgStore) QueueLeasesByInstance(ctx context.Context, appID string) (map[string]int, error) {
	rows, err := sqlc.New().QueueLeasesByInstance(ctx, s.pool, mustPgUUID(appID))
	if err != nil {
		return nil, err
	}
	out := make(map[string]int, len(rows))
	for _, row := range rows {
		out[row.InstanceID] = int(row.Leases)
	}
	return out, nil
}

func (s *PgStore) ReleaseQueueLeases(ctx context.Context, appID string, leases []QueueLease) error {
	q := sqlc.New()
	for _, lease := range leases {
		inv := lease.Invocation
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return err
		}
		n, err := q.ReleaseQueueLeaseInvocation(ctx, tx, sqlc.ReleaseQueueLeaseInvocationParams{ID: mustPgUUID(inv.ID), AppID: mustPgUUID(appID),
			Attempt: int32(inv.Attempts), ReplayGeneration: inv.ReplayGeneration})
		if err == nil && n == 1 {
			err = q.DeleteQueueLeaseReceiptForAttempt(ctx, tx, sqlc.DeleteQueueLeaseReceiptForAttemptParams{InvocationID: mustPgUUID(inv.ID), Attempt: int32(inv.Attempts)})
		}
		if err == nil {
			err = tx.Commit(ctx)
		}
		_ = tx.Rollback(context.WithoutCancel(ctx))
		if err != nil {
			return fmt.Errorf("state: release queue lease: %w", err)
		}
	}
	return nil
}
