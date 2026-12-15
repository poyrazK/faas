package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func capturedRoutingRecoverySubscriber(snapshot []PublishedEventRecipient, target PublishedEventRecipient, event eventcontract.Envelope) PublishedEventRecipient {
	var captured PublishedEventRecipient
	for _, candidate := range snapshot {
		if !sameMemUUID(candidate.AppID, target.AppID) {
			continue
		}
		if candidate.ObjectNotification != nil || len(candidate.Workflow) != 0 || candidate.PlatformTenantID != "" {
			return PublishedEventRecipient{}
		}
		matches, err := releaseEventRecoveryMatch(candidate, event)
		if err != nil {
			return PublishedEventRecipient{}
		}
		if !matches {
			continue
		}
		if captured.ID != "" || candidate.ID != target.ID || !sameMemUUID(candidate.AccountID, target.AccountID) ||
			!candidate.WorkSnapshotCaptured || candidate.Work != nil {
			return PublishedEventRecipient{}
		}
		captured = candidate
	}
	return captured
}

func routingRecoveryInvocationIDs(event eventcontract.Envelope, outboxID int64, subscription string) []pgtype.UUID {
	return []pgtype.UUID{
		mustPgUUID(PublishedEventInvocationID(event.AccountID, event.Source, event.ID, subscription)),
		mustPgUUID(PublishedEventReacceptanceID(event.AccountID, event.Source, event.ID, subscription, outboxID)),
	}
}

func previewRoutingRecoveryFailure(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, row sqlc.ReadReleaseEventRoutingRecoveryReceiptsRow,
	target PublishedEventRecipient, event eventcontract.Envelope, evidence routingRecoveryEvidence,
) (sqlc.ReadReleaseEventRoutingFailureProofRow, bool, error) {
	var proof sqlc.ReadReleaseEventRoutingFailureProofRow
	var progress map[string]PublishedEventRecipientProgress
	if json.Unmarshal(row.RecipientProgress, &progress) != nil {
		return proof, true, nil //nolint:nilerr // Malformed progress means the receipt is unverified.
	}
	if progress[target.ID].State != PublishedEventRecipientFailed {
		return proof, false, nil
	}
	var snapshot []PublishedEventRecipient
	if json.Unmarshal(row.RecipientSnapshot, &snapshot) != nil {
		return proof, true, nil //nolint:nilerr // Malformed snapshots cannot prove the original recipient.
	}
	original := capturedRoutingRecoverySubscriber(snapshot, target, event)
	if original.ID == "" {
		return proof, true, nil
	}
	// Adoption marshals the decoded snapshot. Normalize optional fields the
	// same way before comparing it with the original recipient row.
	encoded, err := json.Marshal(original)
	if err != nil {
		return proof, false, err
	}
	proof, err = q.ReadReleaseEventRoutingFailureProof(ctx, tx, sqlc.ReadReleaseEventRoutingFailureProofParams{
		OutboxID: row.ID, AccountID: mustPgUUID(target.AccountID), AppID: mustPgUUID(target.AppID),
		SubscriptionID: mustPgUUID(target.ID), FailedBefore: pgtypeFromTime(evidence.end), CapturedRecipient: encoded,
		InvocationIds: routingRecoveryInvocationIDs(event, row.ID, target.ID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return proof, true, nil
	}
	if EventDeliveryExpired(target, row.CreatedAt.Time, PublishedEventRecipientProgress{}, evidence.now) ||
		EventDeliveryExpired(original, row.CreatedAt.Time, PublishedEventRecipientProgress{}, evidence.now) {
		return sqlc.ReadReleaseEventRoutingFailureProofRow{}, false, err
	}
	return proof, false, err
}

func stageRoutingRecoveryFailure(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, jobID pgtype.UUID, outboxID int64,
	target PublishedEventRecipient, encoded []byte, proof sqlc.ReadReleaseEventRoutingFailureProofRow, now time.Time,
) error {
	inserted, err := q.StageReleaseEventRoutingFailureItem(ctx, tx, sqlc.StageReleaseEventRoutingFailureItemParams{
		JobID: jobID, OutboxID: outboxID, HistoryID: proof.ID,
	})
	if err != nil {
		return err
	}
	if inserted != 1 {
		return ErrReleaseEventRecoveryChanged
	}
	attached, err := q.AttachReleaseEventRoutingFailureRecipient(ctx, tx, sqlc.AttachReleaseEventRoutingFailureRecipientParams{
		JobID: jobID, OutboxID: outboxID, SubscriptionID: mustPgUUID(target.ID), Recipient: encoded, NowAt: pgtypeFromTime(now),
	})
	if err != nil {
		return err
	}
	if attached != 1 {
		return ErrReleaseEventRecoveryChanged
	}
	progress := PublishedEventRecipientProgress{State: PublishedEventRecipientPending, Attempts: int(proof.Attempts),
		CapacityDeferrals: int(proof.CapacityDeferrals), UpdatedAt: now}
	if err := recordEventRecipientOutcome(ctx, q, tx, outboxID, target.AppID, target.ID, EventFanoutAttemptActionReplay, progress); err != nil {
		return err
	}
	return q.EventRecipientSettleReceipt(ctx, tx, outboxID)
}

func verifyRoutingRecoveryFailureAdmission(ctx context.Context, q *sqlc.Queries, tx pgx.Tx,
	row sqlc.EventFanoutOutbox, receipt *PublishedEventWork, plan eventAdmissionPlan,
) error {
	jobID := mustPgUUID(plan.claim.BackfillJobID)
	history, err := q.ReadReleaseEventRoutingFailureEvidence(ctx, tx, sqlc.ReadReleaseEventRoutingFailureEvidenceParams{
		JobID: jobID, OutboxID: row.ID,
	})
	if err != nil || !history.Valid {
		return err
	}
	target := plan.recipient
	changed := admissionError(EventFanoutFailureCodeTargetUnavailable, false, ErrReleaseEventRecoveryChanged)
	event, err := decodeRetainedEvent(retainedEventCandidate{payload: row.Payload, acceptedAt: row.CreatedAt.Time}, target.AccountID)
	if err != nil || plan.prior {
		return changed
	}
	original := capturedRoutingRecoverySubscriber(receipt.RecipientSnapshot, target, event)
	if original.ID == "" {
		return changed
	}
	if EventDeliveryExpired(original, row.CreatedAt.Time, PublishedEventRecipientProgress{}, time.Now().UTC()) {
		return ErrEventDeliveryExpired
	}
	proof, err := q.ReadReleaseEventRoutingFailureProof(ctx, tx, sqlc.ReadReleaseEventRoutingFailureProofParams{
		OutboxID: row.ID, AccountID: row.AccountID, AppID: mustPgUUID(target.AppID), SubscriptionID: mustPgUUID(target.ID),
		JobID: jobID, InvocationIds: routingRecoveryInvocationIDs(event, row.ID, target.ID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return changed
	}
	if err != nil {
		return err
	}
	if proof.ID != history.Int64 {
		return changed
	}
	return q.AuthorizeReleaseEventRoutingFailureAdmission(ctx, tx, sqlc.AuthorizeReleaseEventRoutingFailureAdmissionParams{
		JobID: jobID, OutboxID: row.ID, HistoryID: history.Int64,
	})
}
