package state

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type routingRecoveryRetry struct {
	scope      sqlc.ReadReleaseEventRoutingRecoveryScopeParams
	outboxID   int64
	acceptedAt time.Time
	generation int64
	orgID      *pgtype.UUID
}

func (s *PgStore) RetryReleaseEventRoutingRecoveryItem(ctx context.Context, account, app, deployment, incident string,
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
	// Re-check the grant and publisher org inside the transaction. Like every
	// retry path, take the grant locks before the replay job's row lock.
	if err := checkRoutingRetryAuthorization(ctx, sqlc.New(), tx, authorization, retry.scope.AccountID); err != nil {
		return out, err
	}
	orgID := mustPgUUID(authorization.AppOrgID)
	retry.orgID = &orgID
	out, err = s.retryFailedEventReplayBackfillTx(ctx, tx, account, uuidString(jobID), 1, backfillRetryTarget{RoutingRecovery: &retry})
	if err != nil {
		return api.EventReplayBackfillRetryResponse{}, err
	}
	return out, tx.Commit(ctx)
}

func parseRoutingRecoveryRetry(scope sqlc.ReadReleaseEventRoutingRecoveryScopeParams, request api.ReleaseEventRoutingRecoveryRetryRequest) (pgtype.UUID, routingRecoveryRetry, error) {
	jobID := mustPgUUID(request.JobID)
	outboxID, idErr := strconv.ParseInt(request.AcceptanceID, 10, 64)
	generation, generationErr := strconv.ParseInt(request.ExpectedGeneration, 10, 64)
	if !jobID.Valid || request.ExpectedAcceptedAt.IsZero() || idErr != nil || outboxID <= 0 || generationErr != nil || generation < 1 {
		return jobID, routingRecoveryRetry{}, ErrReleaseEventRecoveryQuery
	}
	return jobID, routingRecoveryRetry{
		scope: scope, outboxID: outboxID,
		acceptedAt: request.ExpectedAcceptedAt, generation: generation,
	}, nil
}

func (r *routingRecoveryRetry) readJobScope(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, jobID pgtype.UUID) (sqlc.ReadReleaseEventRoutingRecoveryJobScopeRow, error) {
	linked, err := q.ReadReleaseEventRoutingRecoveryJobScope(ctx, tx, jobID)
	if err != nil {
		return linked, mapErr(err)
	}
	if linked.AccountID != r.scope.AccountID || linked.AppID != r.scope.AppID || linked.DeploymentID != r.scope.DeploymentID || linked.IncidentID != r.scope.IncidentID {
		return linked, ErrNotFound
	}
	return linked, nil
}

// The shared retry transaction holds the job lock before acquiring the same
// routing scope, receipt and recipient locks used by release admission.
func (r *routingRecoveryRetry) verify(ctx context.Context, q *sqlc.Queries, tx pgx.Tx,
	jobID pgtype.UUID, linked sqlc.ReadReleaseEventRoutingRecoveryJobScopeRow,
) (sqlc.EventFanoutOutbox, error) {
	var receipt sqlc.EventFanoutOutbox
	checked, err := lockAndCheckRoutingRecoveryJobScope(ctx, q, tx, linked)
	if err != nil {
		return receipt, err
	}
	if r.orgID != nil && checked.PublisherOrgID != *r.orgID {
		return receipt, ErrOrgAccessRevoked
	}
	receipt, err = q.LockReleaseEventRoutingRetryReceipt(ctx, tx, sqlc.LockReleaseEventRoutingRetryReceiptParams{
		AccountID: checked.AccountID, JobID: jobID, OutboxID: r.outboxID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return receipt, ErrRoutingReceiptReviewExpired
	}
	if err != nil {
		return receipt, err
	}
	if !timeFromPgtype(receipt.CreatedAt).Equal(r.acceptedAt) {
		return receipt, ErrEventReplayAcceptanceChanged
	}
	row, err := q.EventRoutingLockRecipient(ctx, tx, sqlc.EventRoutingLockRecipientParams{
		OutboxID: receipt.ID, SubscriptionID: uuidString(linked.SubscriptionID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return receipt, ErrReleaseEventRecoveryChanged
	}
	if err != nil {
		return receipt, err
	}
	if row.BackfillJobID != jobID || row.AppID != checked.SubscriberAppID {
		return receipt, ErrReleaseEventRecoveryChanged
	}
	if row.Generation != r.generation {
		return receipt, ErrEventReplayGenerationChanged
	}
	if row.State != PublishedEventRecipientFailed {
		return receipt, ErrReleaseEventRecoveryChanged
	}
	var recipient PublishedEventRecipient
	if err := json.Unmarshal(row.Recipient, &recipient); err != nil {
		return receipt, err
	}
	acceptedAt := timeFromPgtype(receipt.CreatedAt)
	if EventDeliveryExpired(recipient, acceptedAt, PublishedEventRecipientProgress{}, time.Now().UTC()) {
		return receipt, ErrEventDeliveryExpired
	}
	err = checkRoutingRecoveryRoute(ctx, q, tx, checked, linked, &PublishedEventWork{
		ID: receipt.ID, CreatedAt: acceptedAt, Payload: receipt.Payload,
	}, recipient)
	return receipt, err
}
