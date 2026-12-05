package state

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const (
	releaseRoutingImpactMaxReceipts   = 200
	releaseRoutingImpactMaxCandidates = 2000
)

type ReleaseEventRoutingImpactStore interface {
	ReadReleaseEventRoutingImpact(ctx context.Context, accountID, appID, deploymentID, incidentID string) (api.ReleaseEventRoutingImpact, error)
}

type routingImpactRecipient struct {
	outboxID       int64
	subscriptionID string
	appID          pgtype.UUID
	invocationID   pgtype.UUID
	extra          bool
}

type routingImpactReceipt struct {
	receipt    api.ReleaseEventRecoveryReceipt
	recipients []routingImpactRecipient
	matched    bool
	unverified bool
}

func (s *PgStore) ReadReleaseEventRoutingImpact(ctx context.Context, accountID, appID, deploymentID, incidentID string) (api.ReleaseEventRoutingImpact, error) {
	ctx, cancel := context.WithTimeout(ctx, api.EventReplayPreviewReadTimeout)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return api.ReleaseEventRoutingImpact{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := sqlc.New()
	account, app := mustPgUUID(accountID), mustPgUUID(appID)
	baseline, err := q.ReadReleaseEventRoutingImpactBaseline(ctx, tx, sqlc.ReadReleaseEventRoutingImpactBaselineParams{
		AccountID: account, AppID: app, DeploymentID: mustPgUUID(deploymentID), IncidentID: mustPgUUID(incidentID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return api.ReleaseEventRoutingImpact{}, ErrNotFound
	}
	if err != nil {
		return api.ReleaseEventRoutingImpact{}, err
	}
	report := api.ReleaseEventRoutingImpact{
		IncidentID: uuidString(baseline.ID), DeploymentID: deploymentID, ObservedAt: baseline.ObservedAt.Time.UTC(),
		WindowEnd: baseline.WindowEnd.Time.UTC(), Coverage: "complete", Findings: []api.ReleaseEventRoutingImpactFinding{},
	}
	if baseline.LastHealthyAt.Valid {
		report.WindowStart = baseline.LastHealthyAt.Time.UTC()
	} else {
		report.WindowStart = baseline.OpenedAt.Time.UTC()
		markRoutingImpactPartial(&report, "incident_start_unverified")
	}
	if report.WindowStart.Before(baseline.ReleaseOpenedAt.Time) {
		report.WindowStart = baseline.ReleaseOpenedAt.Time.UTC()
	}
	if report.WindowEnd.Before(report.WindowStart) {
		report.WindowStart = report.WindowEnd
	}
	routes, ok := routingImpactBaseline(baseline, uuidString(account))
	if !ok {
		report.Coverage = "unavailable"
		report.CoverageReasons = append(report.CoverageReasons, "routing_baseline_unavailable")
		return report, nil
	}
	retention, err := eventSettledRetention(ctx, q, tx, accountID)
	if err != nil {
		return api.ReleaseEventRoutingImpact{}, err
	}
	start := report.WindowStart
	if retainedFrom := report.ObservedAt.Add(-retention); start.Before(retainedFrom) {
		start = retainedFrom
		markRoutingImpactPartial(&report, "receipt_retention")
	}
	if start.After(report.WindowEnd) {
		report.Coverage = "unavailable"
		return report, nil
	}
	report.ScannedFrom, report.ScannedThrough = &start, &report.WindowEnd
	rows, err := q.ReadReleaseEventRoutingImpactReceipts(ctx, tx, sqlc.ReadReleaseEventRoutingImpactReceiptsParams{
		AppID: app, AccountID: account, WindowStart: pgtypeFromTime(start), WindowEnd: pgtypeFromTime(report.WindowEnd),
		ReceiptLimit: releaseRoutingImpactMaxReceipts + 1,
	})
	if err != nil {
		return api.ReleaseEventRoutingImpact{}, err
	}
	if err := collectReleaseEventRoutingImpact(ctx, q, tx, &report, account, baseline, routes, rows); err != nil {
		return api.ReleaseEventRoutingImpact{}, err
	}
	return report, nil
}

func routingImpactBaseline(row sqlc.ReadReleaseEventRoutingImpactBaselineRow, account string) ([]eventcontract.Subscription, bool) {
	var specs []api.EventSubscriptionSpec
	if !row.SubscriberAppID.Valid || len(row.TestedSubscriptions) == 0 || json.Unmarshal(row.SubscriberSubscriptions, &specs) != nil {
		return nil, false
	}
	routes := make([]eventcontract.Subscription, 0, len(row.TestedSubscriptions))
	matched := make(map[string]bool, len(row.TestedSubscriptions))
	for _, spec := range specs {
		fingerprint, err := releaseEventSubscriptionFingerprint(spec)
		if err != nil {
			return nil, false
		}
		if slices.Contains(row.TestedSubscriptions, fingerprint) && !matched[fingerprint] {
			matched[fingerprint] = true
			routes = append(routes, eventcontract.Subscription{ID: fingerprint, AccountID: account, Source: spec.Source,
				Type: spec.Type, Filter: spec.Filter, SchemaVersions: spec.SchemaVersions})
		}
	}
	return routes, len(matched) == len(row.TestedSubscriptions)
}

func collectReleaseEventRoutingImpact(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, report *api.ReleaseEventRoutingImpact,
	account pgtype.UUID, baseline sqlc.ReadReleaseEventRoutingImpactBaselineRow, routes []eventcontract.Subscription,
	rows []sqlc.ReadReleaseEventRoutingImpactReceiptsRow,
) error {
	var receipts []routingImpactReceipt
	par := sqlc.ReadReleaseEventRoutingImpactDeliveryProofParams{AccountID: account}
	var oldest time.Time
	for _, row := range rows[:min(len(rows), releaseRoutingImpactMaxReceipts)] {
		if err := ctx.Err(); err != nil {
			return err
		}
		if row.FromPublisher {
			receipt := inspectRoutingImpactReceipt(row, baseline, routes, uuidString(account))
			if len(par.OutboxIds)+len(receipt.recipients) > releaseRoutingImpactMaxCandidates {
				markRoutingImpactPartial(report, "delivery_scan_limit")
				break
			}
			report.ExaminedCount++
			if receipt.matched || receipt.unverified {
				receipts = append(receipts, receipt)
			}
			addRoutingImpactDeliveryProofs(&par, receipt)
		}
		oldest = row.CreatedAt.Time.UTC()
	}
	if len(rows) > releaseRoutingImpactMaxReceipts {
		markRoutingImpactPartial(report, "receipt_scan_limit")
	}
	if slices.Contains(report.CoverageReasons, "delivery_scan_limit") || slices.Contains(report.CoverageReasons, "receipt_scan_limit") {
		if oldest.IsZero() {
			report.ScannedFrom = nil
			report.ScannedThrough = nil
			report.Coverage = "unavailable"
		} else {
			report.ScannedFrom = &oldest
		}
	}
	proofs, err := readRoutingImpactDeliveryProofs(ctx, q, tx, par)
	if err != nil {
		return err
	}
	for _, receipt := range receipts {
		if receipt.matched {
			report.MatchedCount++
		}
		missed, extra, unverified := routingImpactOutcome(receipt, baseline.Code, proofs)
		if missed {
			addRoutingImpactFinding(report, api.ReleaseEventRoutingImpactMissed, receipt.receipt, &report.MissedSubscriberCount)
		}
		if extra {
			addRoutingImpactFinding(report, api.ReleaseEventRoutingImpactExtra, receipt.receipt, &report.ExtraSubscriberCount)
		}
		if unverified {
			addRoutingImpactFinding(report, api.ReleaseEventRoutingImpactUnverified, receipt.receipt, &report.UnverifiedCount)
		}
	}
	return nil
}

type routingImpactProofKey struct {
	outboxID       int64
	subscriptionID string
}

func addRoutingImpactDeliveryProofs(par *sqlc.ReadReleaseEventRoutingImpactDeliveryProofParams, receipt routingImpactReceipt) {
	for _, recipient := range receipt.recipients {
		par.OutboxIds = append(par.OutboxIds, recipient.outboxID)
		par.SubscriptionIds = append(par.SubscriptionIds, recipient.subscriptionID)
		par.AppIds = append(par.AppIds, recipient.appID)
		par.InvocationIds = append(par.InvocationIds, recipient.invocationID)
	}
}

func readRoutingImpactDeliveryProofs(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, params sqlc.ReadReleaseEventRoutingImpactDeliveryProofParams) (map[routingImpactProofKey]sqlc.ReadReleaseEventRoutingImpactDeliveryProofRow, error) {
	if len(params.OutboxIds) == 0 {
		return nil, nil
	}
	rows, err := q.ReadReleaseEventRoutingImpactDeliveryProof(ctx, tx, params)
	if err != nil {
		return nil, err
	}
	proofs := make(map[routingImpactProofKey]sqlc.ReadReleaseEventRoutingImpactDeliveryProofRow, len(rows))
	for _, row := range rows {
		proofs[routingImpactProofKey{row.OutboxID, row.SubscriptionID}] = row
	}
	return proofs, nil
}

func routingImpactOutcome(receipt routingImpactReceipt, code string, proofs map[routingImpactProofKey]sqlc.ReadReleaseEventRoutingImpactDeliveryProofRow) (missed, extra, unverified bool) {
	unverified = receipt.unverified
	if !receipt.matched {
		return
	}
	missed = !unverified
	for _, recipient := range receipt.recipients {
		proof := proofs[routingImpactProofKey{recipient.outboxID, recipient.subscriptionID}]
		if proof.OriginalRoute && proof.OriginalSuccess {
			extra = extra || recipient.extra
			missed = missed && recipient.extra
			unverified = unverified || (!recipient.extra && code == "subscriber_deployment_changed")
		} else if !proof.OriginalRoute || (proof.RoutingState != "filtered" && proof.RoutingState != "failed") {
			unverified = true
			missed = missed && recipient.extra
		}
	}
	return
}

func inspectRoutingImpactReceipt(row sqlc.ReadReleaseEventRoutingImpactReceiptsRow, baseline sqlc.ReadReleaseEventRoutingImpactBaselineRow,
	routes []eventcontract.Subscription, account string,
) routingImpactReceipt {
	out := routingImpactReceipt{receipt: api.ReleaseEventRecoveryReceipt{EventSource: row.Source, EventID: row.EventID,
		AcceptedAt: row.CreatedAt.Time.UTC(), ReceiptURL: api.EventReceiptURL(row.Source, row.EventID)}}
	event, err := decodeRetainedEvent(retainedEventCandidate{payload: row.Payload, acceptedAt: row.CreatedAt.Time}, account)
	if err != nil || event.ID != row.EventID || event.Source != row.Source || event.Type != row.EventType {
		out.unverified = true
		return out
	}
	if event.PlatformTenantID != "" {
		return out
	}
	for _, route := range routes {
		matched, matchErr := route.Match(event)
		out.unverified = out.unverified || matchErr != nil
		out.matched = out.matched || matched
	}
	if !out.matched {
		return out
	}
	var snapshot []PublishedEventRecipient
	var progress map[string]PublishedEventRecipientProgress
	if json.Unmarshal(row.RecipientSnapshot, &snapshot) != nil || snapshot == nil || json.Unmarshal(row.RecipientProgress, &progress) != nil {
		out.unverified = true
		return out
	}
	for _, recipient := range snapshot {
		if len(recipient.Workflow) != 0 || recipient.ObjectNotification != nil || recipient.PlatformTenantID != "" {
			continue
		}
		appID := mustPgUUID(recipient.AppID)
		extraDrift := baseline.Code == "unexpected_subscription_match"
		extra := extraDrift && baseline.DriftSubscriptionID != "" && sameMemUUID(recipient.ID, baseline.DriftSubscriptionID)
		hiddenExtra := extraDrift && baseline.DriftSubscriptionID == "" && appID != baseline.SubscriberAppID
		if appID != baseline.SubscriberAppID && !extra && !hiddenExtra {
			continue
		}
		matched, err := releaseEventRecoveryMatch(recipient, event)
		out.unverified = out.unverified || err != nil
		if !matched {
			continue
		}
		if hiddenExtra {
			out.unverified = true
			continue
		}
		delivery := PublishedEventDeliveryID(progress[recipient.ID], recipient.AccountID, row.Source, row.EventID, recipient.ID)
		id := mustPgUUID(delivery)
		if !appID.Valid || !id.Valid || !mustPgUUID(recipient.ID).Valid {
			out.unverified = true
			continue
		}
		out.recipients = append(out.recipients, routingImpactRecipient{
			outboxID: row.ID, subscriptionID: recipient.ID, appID: appID, invocationID: id, extra: extra,
		})
	}
	return out
}

func addRoutingImpactFinding(report *api.ReleaseEventRoutingImpact, kind string, receipt api.ReleaseEventRecoveryReceipt, count *int) {
	(*count)++
	report.Findings = append(report.Findings, api.ReleaseEventRoutingImpactFinding{Kind: kind, Receipt: receipt})
}

func markRoutingImpactPartial(report *api.ReleaseEventRoutingImpact, reason string) {
	report.Coverage = "partial"
	report.CoverageReasons = append(report.CoverageReasons, reason)
}
