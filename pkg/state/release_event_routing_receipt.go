package state

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var ErrRoutingIncidentReceiptReplaced = errors.New("the retained receipt belongs to a different acceptance")

func routingRecoveryReceiptSummary(row sqlc.ReadReleaseEventRoutingRecoveryReceiptsRow, failure sqlc.ReadReleaseEventRoutingFailureProofRow) api.ReleaseEventRecoveryReceipt {
	return api.ReleaseEventRecoveryReceipt{
		EventSource: row.Source, EventID: row.EventID, AcceptedAt: row.CreatedAt.Time.UTC(), ReceiptURL: api.EventReceiptURL(row.Source, row.EventID),
		RoutingFailureCode: failure.FailureCode, RoutingFailedAt: timestamptzToTimePtr(failure.OccurredAt),
	}
}

func routingRecoveryTargetSummary(target EventSubscription) api.ReleaseEventRecoveryTarget {
	return api.ReleaseEventRecoveryTarget{SubscriptionID: target.ID, Source: target.Source, Type: target.Type}
}

type routingRecoveryReceiptReview struct {
	evidence       api.ReleaseEventRoutingReceiptEvidence
	impact         routingImpactReceipt
	routingPending bool
}

func readRoutingRecoveryReceiptEvidence(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, account pgtype.UUID,
	evidence routingRecoveryEvidence, rows []sqlc.ReadReleaseEventRoutingRecoveryReceiptsRow, unverified map[int64]bool,
) ([]api.ReleaseEventRoutingReceiptEvidence, error) {
	accountID := uuidString(account)
	baseline := evidence.ReadReleaseEventRoutingImpactBaselineRow
	routes, baselineOK := routingImpactBaseline(baseline, accountID)
	batch := sqlc.ReadReleaseEventRoutingImpactDeliveryProofParams{AccountID: account}
	reviews := make([]routingRecoveryReceiptReview, 0, len(rows))
	for _, row := range rows {
		if !row.FromPublisher {
			continue
		}
		review := routingRecoveryReceiptReview{evidence: api.ReleaseEventRoutingReceiptEvidence{
			Receipt: routingRecoveryReceiptSummary(row, sqlc.ReadReleaseEventRoutingFailureProofRow{}),
			Status:  api.ReleaseEventRoutingReceiptIneligible, ObservedAt: evidence.now,
		}}
		if !baselineOK || unverified[row.ID] {
			review.evidence.Reason = api.ReleaseEventRoutingReasonHistoryMissing
		} else {
			review.impact = inspectRoutingImpactReceipt(sqlc.ReadReleaseEventRoutingImpactReceiptsRow{
				ID: row.ID, CreatedAt: row.CreatedAt, FromPublisher: true, Source: row.Source, EventID: row.EventID,
				EventType: row.EventType, Payload: row.Payload, RecipientSnapshot: row.RecipientSnapshot, RecipientProgress: row.RecipientProgress,
			}, baseline, routes, accountID)
			review.routingPending = review.impact.matched && row.State != "delivered" && !row.RecipientExists
			switch {
			case review.impact.unverified:
				review.evidence.Reason = api.ReleaseEventRoutingReasonHistoryMissing
			case len(batch.OutboxIds)+len(review.impact.recipients) > releaseRoutingImpactMaxCandidates:
				review.evidence.Reason = api.ReleaseEventRoutingReasonEvidenceLimit
			default:
				addRoutingImpactDeliveryProofs(&batch, review.impact)
			}
		}
		reviews = append(reviews, review)
	}
	proofs, err := readRoutingImpactDeliveryProofs(ctx, q, tx, batch)
	if err != nil {
		return nil, err
	}
	results := make([]api.ReleaseEventRoutingReceiptEvidence, 0, len(reviews))
	for _, review := range reviews {
		results = append(results, resolveRoutingRecoveryReceiptReview(review, baseline.Code, proofs))
	}
	return results, nil
}

func resolveRoutingRecoveryReceiptReview(review routingRecoveryReceiptReview, incidentCode string,
	proofs map[routingImpactProofKey]sqlc.ReadReleaseEventRoutingImpactDeliveryProofRow,
) api.ReleaseEventRoutingReceiptEvidence {
	result := review.evidence
	if result.Reason == "" {
		verified, reason := routingRecoveryReceiptOutcome(review, incidentCode, proofs)
		result.Reason = reason
		if verified {
			result.Status = api.ReleaseEventRoutingReceiptVerified
		}
	}
	if result.Reason != "" {
		result.Status = api.ReleaseEventRoutingReceiptUnverified
	}
	return result
}

func routingRecoveryReceiptOutcome(review routingRecoveryReceiptReview, incidentCode string,
	proofs map[routingImpactProofKey]sqlc.ReadReleaseEventRoutingImpactDeliveryProofRow,
) (bool, string) {
	var verified, deploymentUnverified, handlerPending bool
	routingPending := review.routingPending
	for _, recipient := range review.impact.recipients {
		proof := proofs[routingImpactProofKey{recipient.outboxID, recipient.subscriptionID}]
		switch {
		case !proof.OriginalRoute:
			return false, api.ReleaseEventRoutingReasonHistoryMissing
		case proof.OriginalSuccess:
			if !recipient.extra {
				verified = true
				deploymentUnverified = incidentCode == "subscriber_deployment_changed"
			}
		case proof.RoutingState == "filtered" || proof.RoutingState == "failed":
		case proof.RoutingState == "pending" || proof.RoutingState == "processing":
			routingPending = true
		case proof.HandlerPending:
			handlerPending = true
		default:
			return false, api.ReleaseEventRoutingReasonHistoryMissing
		}
	}
	switch {
	case deploymentUnverified:
		return false, api.ReleaseEventRoutingReasonDeploymentUnverified
	case routingPending:
		return false, api.ReleaseEventRoutingReasonRoutingPending
	case handlerPending:
		return false, api.ReleaseEventRoutingReasonHandlerPending
	default:
		return verified, ""
	}
}

func (s *PgStore) RecheckReleaseEventRoutingReceipt(ctx context.Context, account, app, deployment, incident string,
	query api.ReleaseEventRoutingReceiptQuery,
) (api.ReleaseEventRoutingReceiptEvidence, error) {
	ctx, cancel := context.WithTimeout(ctx, api.EventReplayPreviewReadTimeout)
	defer cancel()
	var out api.ReleaseEventRoutingReceiptEvidence
	source, id, err := routingReceiptIdentity(query.EventSource, query.EventID)
	if err != nil {
		return out, err
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := sqlc.New()
	params := routingRecoveryScopeParams(account, app, deployment, incident)
	scope, err := q.ReadReleaseEventRoutingRecoveryScope(ctx, tx, params)
	if err != nil {
		return out, mapErr(err)
	}
	evidence, err := readRoutingRecoveryEvidence(ctx, q, tx, params)
	if err != nil {
		return out, err
	}
	row, err := findRoutingRecoveryReceipt(ctx, q, tx, scope, evidence, source, id)
	if err != nil {
		return out, err
	}
	if query.ExpectedAcceptedAt != nil && !query.ExpectedAcceptedAt.Equal(row.CreatedAt.Time) {
		return out, ErrRoutingIncidentReceiptReplaced
	}
	return recheckRoutingRecoveryReceipt(ctx, q, tx, params, scope, evidence, row)
}

func routingReceiptIdentity(source, id string) (string, string, error) {
	source, id = strings.TrimSpace(source), strings.TrimSpace(id)
	if source == "" || id == "" || len(source) > eventcontract.EnvelopeStringMax || len(id) > eventcontract.EnvelopeStringMax {
		return "", "", ErrReleaseEventRecoveryQuery
	}
	return source, id, nil
}

func findRoutingRecoveryReceipt(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, scope sqlc.ReadReleaseEventRoutingRecoveryScopeRow,
	evidence routingRecoveryEvidence, source, id string,
) (sqlc.ReadReleaseEventRoutingRecoveryReceiptsRow, error) {
	row, err := q.ReadReleaseEventRoutingRecoveryReceipt(ctx, tx, sqlc.ReadReleaseEventRoutingRecoveryReceiptParams{
		AccountID: scope.AccountID, PublisherAppID: scope.PublisherAppID, SubscriberAppID: scope.SubscriberAppID,
		EventSource: source, EventID: id, WindowStart: pgtypeFromTime(evidence.start), WindowEnd: pgtypeFromTime(evidence.end),
	})
	return sqlc.ReadReleaseEventRoutingRecoveryReceiptsRow(row), mapErr(err)
}

func recheckRoutingRecoveryReceipt(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, params sqlc.ReadReleaseEventRoutingRecoveryScopeParams,
	scope sqlc.ReadReleaseEventRoutingRecoveryScopeRow, evidence routingRecoveryEvidence, row sqlc.ReadReleaseEventRoutingRecoveryReceiptsRow,
) (api.ReleaseEventRoutingReceiptEvidence, error) {
	eligible, err := eligibleRoutingRecoveryReceipt(ctx, q, tx, scope, evidence, row)
	if err != nil {
		return api.ReleaseEventRoutingReceiptEvidence{}, err
	}
	results, err := readRoutingRecoveryReceiptEvidence(ctx, q, tx, scope.AccountID, evidence,
		[]sqlc.ReadReleaseEventRoutingRecoveryReceiptsRow{row}, map[int64]bool{row.ID: eligible.unverified})
	if err != nil {
		return api.ReleaseEventRoutingReceiptEvidence{}, err
	}
	out := results[0] // The exact receipt query returns only stamped publisher receipts.
	if eligible.target.ID == "" || out.Status == api.ReleaseEventRoutingReceiptVerified {
		return out, nil
	}
	if _, err := currentRoutingRecoveryScope(ctx, q, tx, params); err != nil {
		if errors.Is(err, ErrRoutingIncidentRecoveryNotRestored) {
			return out, nil
		}
		return out, err
	}
	target := eligible.target
	selection := routingRecoverySelection{IncidentID: uuidString(scope.IncidentID), SubscriptionID: target.ID,
		Revision: eventReplayPreviewRevision(target), ReceiptIDs: []int64{row.ID}}
	out.Receipt = routingRecoveryReceiptSummary(row, eligible.failure)
	out.Recovery = &api.ReleaseEventRoutingRecoveryGroup{
		Target: routingRecoveryTargetSummary(target), Receipts: []api.ReleaseEventRecoveryReceipt{out.Receipt}, Selection: selection.token(),
	}
	if out.Status != api.ReleaseEventRoutingReceiptUnverified {
		out.Status = api.ReleaseEventRoutingReceiptEligible
	}
	return out, nil
}
