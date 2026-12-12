package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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
	// This request only records a waiting retry; a "queued" one was queued
	// by an earlier attempt, so it reports no retry of its own.
	out.WaitingForCapacity = status == "waiting"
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

// errRoutingRetryTaken reports that a claimed retry is not the worker's to
// run: a request changed it (cancelled, re-armed or rescheduled it) between the
// claim and its row lock, or holds that row lock past the worker lock timeout.
// Workers return it as a routingRetryTaken naming the retry's claim key.
var errRoutingRetryTaken = errors.New("routing retry changed after its claim")

// routingRetryTaken is errRoutingRetryTaken for the retry with claim key key.
type routingRetryTaken struct{ key string }

func (e routingRetryTaken) Error() string        { return errRoutingRetryTaken.Error() }
func (e routingRetryTaken) Is(target error) bool { return target == errRoutingRetryTaken }

// processRoutingRetryClaims runs process until it claims a retry that stays
// claimable. Each attempt skips the retries earlier attempts found taken, so
// a retry a request holds does not hold up the ones due after it. It starts
// an attempt only while ctx has api.RoutingRetryAttemptBudget left, so the
// attempt's bounded lock waits end before ctx does and it records its outcome.
// Once an attempt found its retry taken, others may still be due, so it then
// reports work when it stops, and the sweep goes on to claim again.
func processRoutingRetryClaims(ctx context.Context, process func(skip []string) (bool, error)) (bool, error) {
	skip := []string{}
	for range api.RoutingRetryClaimAttempts {
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < api.RoutingRetryAttemptBudget {
			return len(skip) > 0, nil
		}
		worked, err := process(skip)
		var taken routingRetryTaken
		if !errors.As(err, &taken) {
			return worked, err
		}
		skip = append(skip, taken.key)
	}
	return true, nil
}

// Routing retry workers (deferred retries, retry batch items and handler retry
// selection items) share one locking scheme:
//
//  1. setRoutingRetryWorkerLockTimeout bounds every lock wait by
//     api.RoutingRetryWorkerLockTimeout, so an attempt fits its budget.
//  2. The claim takes a transaction advisory lock without waiting, so workers
//     skip each other's items instead of queueing on the earliest one.
//  3. lockBeforeRoutingRetryItem takes the grant (then the replay job) locks.
//  4. The item row is locked last and rechecked; a request that changed it
//     since the claim, or still holds it, makes it errRoutingRetryTaken, and
//     the worker's next claim in the same call skips it.
//
// Requests take the grant before the job and before items too, so a worker and
// a request cannot wait on each other's rows. A lock wait that times out is
// contention, not a failure (routingRetryLockContended): the worker tries the
// item again after the usual interval, without a backoff or a warning, until
// it has contended api.RoutingRetryContentionLimit attempts in a row.
//
// The short timeout covers only the claim, the locks before the item, the
// item lock and the apply step. resetRoutingRetryWorkerLockTimeout restores
// the server's timeout before the worker records the outcome, so the writes
// that follow (and wake reconciles) never fail as contention.
func setRoutingRetryWorkerLockTimeout(ctx context.Context, q *sqlc.Queries, tx pgx.Tx) error {
	return q.SetRoutingRetryWorkerLockTimeout(ctx, tx, strconv.FormatInt(api.RoutingRetryWorkerLockTimeout.Milliseconds(), 10)+"ms")
}

func resetRoutingRetryWorkerLockTimeout(ctx context.Context, q *sqlc.Queries, tx pgx.Tx) error {
	return q.ResetRoutingRetryWorkerLockTimeout(ctx, tx)
}

// routingRetryLockContended reports a lock wait that outlasted the worker lock
// timeout because another worker or a request held the row.
func routingRetryLockContended(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == pgerrcode.LockNotAvailable
}

// lockRoutingRetryItem maps the row lock of the claimed item with claim key
// key: a row a request changed since the claim (no rows) or still holds (lock
// timeout) is taken. The worker cannot record anything on a row a request
// holds; that request is about to change the row itself.
func lockRoutingRetryItem(err error, key string) error {
	if errors.Is(err, pgx.ErrNoRows) || routingRetryLockContended(err) {
		return routingRetryTaken{key}
	}
	return err
}

// lockBeforeRoutingRetryItem runs lock, the locks a worker takes before the
// item row, in a savepoint. A revoked grant or a vanished scope is the
// attempt's outcome. Any other failure, such as a lock wait past the worker
// lock timeout, rolls the savepoint back and also becomes the outcome, so the
// worker still locks the item and records when to try it again instead of
// leaving it due first in line.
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

// errRoutingRetryJobBusy reports that another worker or a request held the
// retry's replay job. Work on one job runs one at a time by design, so this is
// neither a failure nor contention: the worker postpones the retry by its
// current backoff, so it leaves the front of the due order, and counts nothing.
var errRoutingRetryJobBusy = errors.New("routing retry replay job is busy")

// lockRoutingRetryGrantAndJob is the lock step of the deferred and batch
// workers: the saved grant, then the replay job. A revoked grant ends the
// attempt before the job lock, so a busy job cannot hide the revocation. The
// job is taken without waiting; a busy one is errRoutingRetryJobBusy.
func lockRoutingRetryGrantAndJob(ctx context.Context, q *sqlc.Queries, confirmedAccess []byte, account, job pgtype.UUID) func(pgx.Tx) error {
	return func(savepoint pgx.Tx) error {
		if err := lockConfirmedRoutingRetryGrant(ctx, q, savepoint, confirmedAccess, account); err != nil {
			return err
		}
		_, err := q.EventReplayBackfillTryLockAnyJob(ctx, savepoint, sqlc.EventReplayBackfillTryLockAnyJobParams{ID: job, AccountID: account})
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return nil
		case routingRetryLockContended(err):
			return errRoutingRetryJobBusy
		}
		return err
	}
}

func (s *PgStore) ProcessNextReleaseEventRoutingDeferredRetry(ctx context.Context, now time.Time) (bool, error) {
	return processRoutingRetryClaims(ctx, func(skip []string) (bool, error) { return s.processNextDeferredRoutingRetry(ctx, now, skip) })
}

func (s *PgStore) processNextDeferredRoutingRetry(ctx context.Context, now time.Time, skip []string) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer rollbackOrgAccess(ctx, tx)
	q := sqlc.New()
	if err := setRoutingRetryWorkerLockTimeout(ctx, q, tx); err != nil {
		return false, err
	}
	item, err := q.NextReleaseEventRoutingDeferredRetry(ctx, tx, sqlc.NextReleaseEventRoutingDeferredRetryParams{
		NowAt: pgtypeFromTime(now), ClaimWindow: api.RoutingRetryClaimWindow, SkipKeys: skip,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	attemptErr, err := lockBeforeRoutingRetryItem(ctx, tx, lockRoutingRetryGrantAndJob(ctx, q, item.ConfirmedAccess, item.AccountID, item.JobID))
	if err != nil {
		return false, err
	}
	locked, err := q.LockReleaseEventRoutingDeferredRetry(ctx, tx, sqlc.LockReleaseEventRoutingDeferredRetryParams{
		JobID: item.JobID, OutboxID: item.OutboxID, Generation: item.Generation, NowAt: pgtypeFromTime(now),
	})
	if err != nil {
		return false, lockRoutingRetryItem(err, item.ClaimKey)
	}
	// A request that re-armed the retry with a new grant after the claim made
	// the grant locks above the wrong ones: claim it again.
	if !bytes.Equal(locked.ConfirmedAccess, item.ConfirmedAccess) || !locked.AcceptedAt.Time.Equal(item.AcceptedAt.Time) {
		return false, routingRetryTaken{item.ClaimKey}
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
	next, attempts, retryErr := routingRetryNextAttempt(now, routingRetryAttempts{locked.FailedAttempts, locked.ContendedAttempts}, err, retryErr)
	if err := resetRoutingRetryWorkerLockTimeout(ctx, q, tx); err != nil {
		return false, err
	}
	if finishErr := q.FinishReleaseEventRoutingDeferredRetry(ctx, tx, sqlc.FinishReleaseEventRoutingDeferredRetryParams{
		JobID: item.JobID, OutboxID: item.OutboxID, Generation: item.Generation, State: status, Reason: reason,
		NextAttemptAt: pgtypeFromTime(next), FailedAttempts: attempts.failed, ContendedAttempts: attempts.contended,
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

// routingRetryAttempts are a saved retry's counts of unexpected failures and
// of attempts in a row that waited on a lock too long.
type routingRetryAttempts struct {
	failed, contended int32
}

// routingRetryNextAttempt is when a worker tries a saved retry again, its new
// attempt counts, and the error to report, from the attempt's error and its
// unexpected part (retryErr). Each unexpected failure doubles the wait, up to
// api.RoutingRetryBackoffMax, so a retry that cannot succeed stops costing a
// claim and a warning every interval. Lock contention keeps the failure count
// and the backoff it reached, and is not reported, until
// api.RoutingRetryContentionLimit attempts in a row contended: from then on
// each one counts and is reported as a failure. Any other outcome resets both
// counts.
func routingRetryNextAttempt(now time.Time, prior routingRetryAttempts, err, retryErr error) (time.Time, routingRetryAttempts, error) {
	interval := api.PostReleaseWatchCheckIntervalSeconds * time.Second
	next := prior
	switch {
	case errors.Is(err, errRoutingRetryJobBusy):
		return now.Add(routingRetryBackoff(prior.failed)), prior, nil
	case routingRetryLockContended(err):
		next.contended++
		if next.contended < api.RoutingRetryContentionLimit {
			return now.Add(routingRetryBackoff(next.failed)), next, nil
		}
		retryErr = fmt.Errorf("routing retry waited on locks %d attempts in a row: %w", next.contended, err)
	case retryErr == nil:
		return now.Add(interval), routingRetryAttempts{}, nil
	default:
		next.contended = 0
	}
	next.failed++
	return now.Add(routingRetryBackoff(next.failed)), next, retryErr
}

// routingRetryBackoff is the wait after failed unexpected failures in a row:
// the check interval, doubled per failure, at most api.RoutingRetryBackoffMax.
func routingRetryBackoff(failed int32) time.Duration {
	delay := api.PostReleaseWatchCheckIntervalSeconds * time.Second << min(failed, api.RoutingRetryBackoffMaxDoublings)
	return min(delay, api.RoutingRetryBackoffMax)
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
	case errors.Is(err, ErrEventReplayBackfillQuota), routingRetryLockContended(err), errors.Is(err, errRoutingRetryJobBusy):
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
