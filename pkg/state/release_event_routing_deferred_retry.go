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
type RoutingRecoveryRetryAuthorization struct {
	AppOrgID string
	Actor    OrgAccessFence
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

func checkRoutingRetryAuthorization(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, authorization RoutingRecoveryRetryAuthorization, account pgtype.UUID) error {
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

func (s *PgStore) ProcessNextReleaseEventRoutingDeferredRetry(ctx context.Context, now time.Time) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer rollbackOrgAccess(ctx, tx)
	q := sqlc.New()
	item, err := q.ClaimReleaseEventRoutingDeferredRetry(ctx, tx, pgtypeFromTime(now))
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	next := now.Add(api.PostReleaseWatchCheckIntervalSeconds * time.Second)
	err = s.applyConfirmedRoutingRetry(ctx, q, tx, item.JobID, item.ConfirmedAccess, routingRecoveryRetry{
		scope: sqlc.ReadReleaseEventRoutingRecoveryScopeParams{
			AccountID: item.AccountID, AppID: item.AppID, DeploymentID: item.DeploymentID, IncidentID: item.IncidentID,
		},
		outboxID: item.OutboxID, acceptedAt: timeFromPgtype(item.AcceptedAt), generation: item.Generation,
	})
	status, reason, retryErr := deferredRoutingRetryOutcome(err)
	if finishErr := q.FinishReleaseEventRoutingDeferredRetry(ctx, tx, sqlc.FinishReleaseEventRoutingDeferredRetryParams{
		JobID: item.JobID, OutboxID: item.OutboxID, Generation: item.Generation, State: status, Reason: reason, NextAttemptAt: pgtypeFromTime(next),
	}); finishErr != nil {
		return false, finishErr
	}
	if commitErr := tx.Commit(ctx); commitErr != nil {
		return false, commitErr
	}
	return true, retryErr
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
