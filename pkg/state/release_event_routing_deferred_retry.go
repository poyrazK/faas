package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// RoutingRecoveryRetryAuthorization identifies the deploy grant that confirmed a retry.
// OrgKey is set when an organization-owned key confirmed it: a worker that runs
// the retry later restores it, so the key's own row fences the retry as it
// fenced the request (ADR-20261129100000).
type RoutingRecoveryRetryAuthorization struct {
	AppOrgID string
	Actor    OrgAccessFence
	OrgKey   *OrgKeyPrincipal `json:",omitempty"`
}

func (s *PgStore) DeferReleaseEventRoutingRecoveryRetry(ctx context.Context, account, app, deployment, incident string,
	request api.ReleaseEventRoutingRecoveryRetryRequest, authorization RoutingRecoveryRetryAuthorization,
) (api.EventReplayBackfillRetryResponse, error) {
	var out api.EventReplayBackfillRetryResponse
	jobID, retry, err := parseRoutingRecoveryRetry(routingRecoveryScopeParams(account, app, deployment, incident), request)
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, api.EventReplayBackfillRequestTimeout)
	defer cancel()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer rollbackOrgAccess(ctx, tx)
	q := sqlc.New()
	if err := checkRoutingRetryAuthorization(ctx, q, tx, authorization, retry.scope.AccountID); err != nil {
		return out, err
	}
	if _, err := q.EventReplayBackfillLockAnyJob(ctx, tx, sqlc.EventReplayBackfillLockAnyJobParams{ID: jobID, AccountID: retry.scope.AccountID}); err != nil {
		return out, mapErr(err)
	}
	if _, err := retry.readJobScope(ctx, q, tx, jobID); err != nil {
		return out, err
	}
	scope, err := q.ReadReleaseEventRoutingRecoveryScope(ctx, tx, retry.scope)
	if err != nil {
		return out, mapErr(err)
	}
	if scope.PublisherOrgID != mustPgUUID(authorization.AppOrgID) {
		return out, ErrOrgAccessRevoked
	}
	encoded, err := json.Marshal(authorization)
	if err != nil {
		return out, err
	}
	if err := q.RecordReleaseEventRoutingDeferredRetry(ctx, tx, sqlc.RecordReleaseEventRoutingDeferredRetryParams{
		JobID: jobID, OutboxID: retry.outboxID, Generation: retry.generation, AcceptedAt: pgtypeFromTime(retry.acceptedAt), ConfirmedAccess: encoded,
	}); err != nil {
		return out, err
	}
	status, err := q.ReadReleaseEventRoutingDeferredRetry(ctx, tx, sqlc.ReadReleaseEventRoutingDeferredRetryParams{
		JobID: jobID, OutboxID: retry.outboxID, Generation: retry.generation,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrReleaseEventRecoveryChanged
	}
	if err != nil {
		return out, err
	}
	if status == "stopped" {
		return out, ErrReleaseEventRecoveryChanged
	}
	out.Job, err = getEventReplayBackfill(ctx, q, tx, account, uuidString(jobID))
	if err != nil {
		return out, err
	}
	out.RemainingRetryableCount = out.Job.Progress.RetryableFailed
	out.WaitingForCapacity = status == "waiting"
	if status == "queued" {
		out.RetriedCount = 1
	}
	return out, tx.Commit(ctx)
}

// checkRoutingRetryAuthorization share-locks the grant that confirmed a retry.
// Every retry path, request or worker, takes these locks before the replay
// job's row lock and before any retry item's row lock.
func checkRoutingRetryAuthorization(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, authorization RoutingRecoveryRetryAuthorization, account pgtype.UUID) error {
	if key := authorization.OrgKey; key != nil {
		if current, ok := OrgKeyPrincipalFrom(ctx); ok && current.KeyID != key.KeyID {
			return ErrOrgAccessRevoked
		}
		ctx = withOrgKeyPrincipal(ctx, *key)
	}
	actor := authorization.Actor
	if actor.OrgID == "" && mustPgUUID(actor.AccountID) != account || actor.OrgID != "" && !sameMemUUID(actor.OrgID, authorization.AppOrgID) {
		return ErrOrgAccessRevoked
	}
	if _, err := q.LockReleaseEventRoutingRetryActor(ctx, tx, mustPgUUID(actor.AccountID)); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrOrgAccessRevoked
		}
		return err
	}
	if authorization.AppOrgID != "" {
		if _, err := q.LockReleaseEventRoutingRetryOrg(ctx, tx, mustPgUUID(authorization.AppOrgID)); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrOrgAccessRevoked
			}
			return err
		}
	}
	if actor.OrgID != "" {
		return lockOrgAccess(ctx, tx, actor)
	}
	return lockOrgAccessCredential(ctx, tx, actor)
}

type ReleaseEventRoutingDeferredRetryStore interface {
	ProcessNextReleaseEventRoutingDeferredRetry(context.Context, time.Time) (bool, error)
}

// errRoutingRetryTaken reports that a request changed a claimed retry (cancelled,
// re-armed or rescheduled it) between the claim and its row lock.
var errRoutingRetryTaken = errors.New("routing retry changed after its claim")

// routingRetryRaceAttempts bounds how often a worker whose claimed retry was
// taken claims the next due one before reporting no work.
const routingRetryRaceAttempts = 3

// processRoutingRetryClaims runs process until it claims a retry that stays
// claimable, so a taken retry does not end a worker's sweep early.
func processRoutingRetryClaims(process func() (bool, error)) (bool, error) {
	for range routingRetryRaceAttempts {
		worked, err := process()
		if !errors.Is(err, errRoutingRetryTaken) {
			return worked, err
		}
	}
	return false, nil
}

// Routing retry workers (deferred retries, retry batch items and handler retry
// selection items) share one locking scheme:
//
//  1. SetRoutingRetryWorkerLockTimeout bounds every lock wait below the
//     attempt's deadline.
//  2. The claim takes a transaction advisory lock without waiting, so workers
//     skip each other's items instead of queueing on the earliest one.
//  3. lockBeforeRoutingRetryItem takes the grant (then the replay job) locks.
//  4. The item row is locked last and rechecked; a request that changed it
//     since the claim makes it errRoutingRetryTaken.
//
// Requests take the grant before the job and before items too, so a worker and
// a request cannot wait on each other's rows.

// lockBeforeRoutingRetryItem runs lock, the locks a worker takes before the
// item row, in a savepoint. A revoked grant or a vanished scope is the
// attempt's outcome. Any other failure, such as a lock wait past the worker
// lock timeout, rolls the savepoint back and also becomes the outcome, so the
// worker still locks the item and records a backoff instead of leaving it due
// first in line.
func lockBeforeRoutingRetryItem(ctx context.Context, tx pgx.Tx, lock func(pgx.Tx) error) (attemptErr error, err error) {
	savepoint, err := tx.Begin(ctx)
	if err != nil {
		return nil, err
	}
	attemptErr = lock(savepoint)
	if attemptErr == nil || errors.Is(attemptErr, ErrOrgAccessRevoked) || errors.Is(attemptErr, ErrNotFound) {
		return attemptErr, savepoint.Commit(ctx)
	}
	if err := savepoint.Rollback(ctx); err != nil {
		return nil, errors.Join(attemptErr, err)
	}
	return attemptErr, nil
}

func (s *PgStore) ProcessNextReleaseEventRoutingDeferredRetry(ctx context.Context, now time.Time) (bool, error) {
	return processRoutingRetryClaims(func() (bool, error) { return s.processNextDeferredRoutingRetry(ctx, now) })
}

func (s *PgStore) processNextDeferredRoutingRetry(ctx context.Context, now time.Time) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer rollbackOrgAccess(ctx, tx)
	q := sqlc.New()
	if err := q.SetRoutingRetryWorkerLockTimeout(ctx, tx); err != nil {
		return false, err
	}
	item, err := q.NextReleaseEventRoutingDeferredRetry(ctx, tx, pgtypeFromTime(now))
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	attemptErr, err := lockBeforeRoutingRetryItem(ctx, tx, func(savepoint pgx.Tx) error {
		authErr := lockConfirmedRoutingRetryGrant(ctx, q, savepoint, item.ConfirmedAccess, item.AccountID)
		if authErr != nil && !errors.Is(authErr, ErrOrgAccessRevoked) {
			return authErr
		}
		_, err := q.EventReplayBackfillLockAnyJob(ctx, savepoint, sqlc.EventReplayBackfillLockAnyJobParams{ID: item.JobID, AccountID: item.AccountID})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		return authErr
	})
	if err != nil {
		return false, err
	}
	failedAttempts, err := q.LockReleaseEventRoutingDeferredRetry(ctx, tx, sqlc.LockReleaseEventRoutingDeferredRetryParams{
		JobID: item.JobID, OutboxID: item.OutboxID, Generation: item.Generation, NowAt: pgtypeFromTime(now),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, errRoutingRetryTaken
	}
	if err != nil {
		return false, err
	}
	err = attemptErr
	if err == nil {
		err = s.applyConfirmedRoutingRetry(ctx, q, tx, item.JobID, item.ConfirmedAccess, routingRecoveryRetry{
			scope: sqlc.ReadReleaseEventRoutingRecoveryScopeParams{
				AccountID: item.AccountID, AppID: item.AppID, DeploymentID: item.DeploymentID, IncidentID: item.IncidentID,
			},
			outboxID: item.OutboxID, acceptedAt: timeFromPgtype(item.AcceptedAt), generation: item.Generation,
		})
	}
	status, reason, retryErr := deferredRoutingRetryOutcome(err)
	next, failedAttempts := routingRetryNextAttempt(now, failedAttempts, retryErr)
	if finishErr := q.FinishReleaseEventRoutingDeferredRetry(ctx, tx, sqlc.FinishReleaseEventRoutingDeferredRetryParams{
		JobID: item.JobID, OutboxID: item.OutboxID, Generation: item.Generation, State: status, Reason: reason,
		NextAttemptAt: pgtypeFromTime(next), FailedAttempts: failedAttempts,
	}); finishErr != nil {
		return false, finishErr
	}
	if commitErr := tx.Commit(ctx); commitErr != nil {
		return false, commitErr
	}
	return true, retryErr
}

// lockConfirmedRoutingRetryGrant takes the grant locks for a saved retry
// authorization. An unreadable authorization counts as revoked.
func lockConfirmedRoutingRetryGrant(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, confirmedAccess []byte, account pgtype.UUID) error {
	var authorization RoutingRecoveryRetryAuthorization
	if err := json.Unmarshal(confirmedAccess, &authorization); err != nil {
		return ErrOrgAccessRevoked
	}
	return checkRoutingRetryAuthorization(ctx, q, tx, authorization, account)
}

// routingRetryBackoffMax bounds how long a worker waits before trying a retry
// that keeps failing for an unexpected reason again.
const routingRetryBackoffMax = time.Hour

// routingRetryNextAttempt is when a worker tries a saved retry again, and its
// count of unexpected failures. Each unexpected failure doubles the wait, up
// to routingRetryBackoffMax, so a retry that cannot succeed stops costing a
// claim and a warning every interval; any other outcome resets the count.
func routingRetryNextAttempt(now time.Time, failedAttempts int32, retryErr error) (time.Time, int32) {
	interval := api.PostReleaseWatchCheckIntervalSeconds * time.Second
	if retryErr == nil {
		return now.Add(interval), 0
	}
	failedAttempts++
	delay := interval << min(failedAttempts, 8)
	return now.Add(min(delay, routingRetryBackoffMax)), failedAttempts
}

func (s *PgStore) applyConfirmedRoutingRetry(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, jobID pgtype.UUID, confirmedAccess []byte, retry routingRecoveryRetry) error {
	var authorization RoutingRecoveryRetryAuthorization
	if err := json.Unmarshal(confirmedAccess, &authorization); err != nil {
		return ErrOrgAccessRevoked
	}
	// The savepoint rolls back all routing changes on a capacity failure. The
	// outer transaction commits both the requeue and its saved outcome.
	attempt, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollbackOrgAccess(ctx, attempt)
	if err := checkRoutingRetryAuthorization(ctx, q, attempt, authorization, retry.scope.AccountID); err != nil {
		return err
	}
	orgID := mustPgUUID(authorization.AppOrgID)
	retry.orgID = &orgID
	if _, err := s.retryFailedEventReplayBackfillTx(ctx, attempt, uuidString(retry.scope.AccountID), uuidString(jobID), 1, backfillRetryTarget{RoutingRecovery: &retry}); err != nil {
		return err
	}
	return attempt.Commit(ctx)
}

func deferredRoutingRetryOutcome(err error) (state, reason string, retryErr error) {
	switch {
	case err == nil:
		return "queued", "", nil
	case errors.Is(err, ErrEventReplayBackfillQuota):
		return "waiting", "", nil
	case errors.Is(err, ErrRoutingReceiptReviewExpired), errors.Is(err, ErrEventDeliveryExpired):
		return "stopped", "receipt_expired", nil
	case errors.Is(err, ErrRoutingIncidentRecoveryNotRestored):
		return "stopped", "route_changed", nil
	case errors.Is(err, ErrOrgAccessRevoked):
		return "stopped", "authorization_changed", nil
	case errors.Is(err, ErrEventReplayGenerationChanged), errors.Is(err, ErrEventReplayAcceptanceChanged), errors.Is(err, ErrEventReplayBackfillState),
		errors.Is(err, ErrReleaseEventRecoveryChanged), errors.Is(err, ErrNotFound), errors.Is(err, ErrConflict):
		return "stopped", "attempt_changed", nil
	default:
		return "waiting", "", err
	}
}
