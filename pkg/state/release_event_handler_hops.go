package state

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func pendingReleaseEventHandlerDelivery(subscriber *api.ReleaseEventHandlerSubscriber, expectsOutput bool) *api.ReleaseEventHandlerDeliveryEvidence {
	if subscriber == nil || !expectsOutput {
		return nil
	}
	return &api.ReleaseEventHandlerDeliveryEvidence{Stage: "publish", Status: "pending"}
}

func observeReleaseEventHandlerHops(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, check sqlc.ReleaseEventHandlerCheck, subscriber sqlc.ReadReleaseEventHandlerSubscriberRow, account string, results []api.ReleaseEventHandlerResult) (string, string, error) {
	rows, err := q.ReleaseEventHandlerHopProgress(ctx, tx, check.DeploymentID)
	if err != nil {
		return "", "", err
	}
	if len(rows) > 0 {
		status, code := gradeReleaseEventHandlerHops(results, rows, !time.Now().Before(check.DeadlineAt.Time))
		return status, code, nil
	}
	return startReleaseEventHandlerHops(ctx, tx, q, check, subscriber, account, results)
}

func gradeReleaseEventHandlerHops(results []api.ReleaseEventHandlerResult, rows []sqlc.ReleaseEventHandlerHopProgressRow, expired bool) (string, string) {
	progress := make(map[string]sqlc.ReleaseEventHandlerHopProgressRow, len(rows))
	for _, row := range rows {
		progress[row.Name] = row
	}
	status, code := "passed", ""
	for i := range results {
		result := &results[i]
		if result.Delivery == nil {
			continue
		}
		row, ok := progress[result.Name]
		delivery := &api.ReleaseEventHandlerDeliveryEvidence{
			Stage: "execution", Status: "running", InvocationID: uuidString(row.InvocationID), SubscriptionSHA256: row.SubscriptionSha256,
			Attempts: int(row.Attempts), Acknowledged: row.Acknowledged, Code: row.Code,
		}
		switch {
		case !ok:
			delivery.Status, delivery.Code = "failed", "subscriber_evidence_unavailable"
		case row.Code == "subscriber_timed_out":
			delivery.Status = "timed_out"
		case row.Code != "":
			delivery.Status = "failed"
		case row.InvocationState == "completed":
			delivery.Status = "passed"
		case expired:
			delivery.Status, delivery.Code = "timed_out", "subscriber_timed_out"
		case row.AwaitingAcknowledgment:
			delivery.Status = "awaiting_acknowledgment"
		case row.InvocationState == "pending":
			delivery.Status = "pending"
		}
		result.Delivery = delivery
		result.Status, result.Code = delivery.Status, delivery.Code
		switch delivery.Status {
		case "failed":
			status, code = "failed", delivery.Code
		case "timed_out":
			if status != "failed" {
				status, code = "timed_out", delivery.Code
			}
		case "running", "pending", "awaiting_acknowledgment":
			if status == "passed" {
				status = "running"
			}
		}
	}
	return status, code
}

type releaseEventHandlerHop struct {
	input        sqlc.ReadReleaseEventHandlerHopInputsRow
	payload      []byte
	subscription string
}

func startReleaseEventHandlerHops(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, check sqlc.ReleaseEventHandlerCheck, subscriber sqlc.ReadReleaseEventHandlerSubscriberRow, account string, results []api.ReleaseEventHandlerResult) (string, string, error) {
	var publisherRoutes, subscriberRoutes []api.EventSubscriptionSpec
	if err := json.Unmarshal(subscriber.PublisherSubscriptions, &publisherRoutes); err != nil {
		return "", "", err
	}
	if err := json.Unmarshal(subscriber.SubscriberSubscriptions, &subscriberRoutes); err != nil {
		return "", "", err
	}
	rows, err := q.ReadReleaseEventHandlerHopInputs(ctx, tx, sqlc.ReadReleaseEventHandlerHopInputsParams{
		DeploymentID: check.DeploymentID, AccountID: mustPgUUID(account),
	})
	if err != nil {
		return "", "", err
	}
	inputs := make(map[string]sqlc.ReadReleaseEventHandlerHopInputsRow, len(rows))
	for _, row := range rows {
		inputs[row.Name] = row
	}
	hops := make(map[string]releaseEventHandlerHop, len(inputs))
	code := ""
	for i := range results {
		result := &results[i]
		if result.Delivery == nil {
			continue
		}
		hop, reason := planReleaseEventHandlerHop(inputs[result.Name], account, uuidString(subscriber.SourceDeploymentID), publisherRoutes, subscriberRoutes)
		result.Delivery.Stage = "routing"
		result.Status = "pending"
		if reason != "" {
			result.Delivery.Status, result.Delivery.Code = "failed", reason
			result.Status, result.Code, code = "failed", reason, reason
			continue
		}
		hops[result.Name] = hop
	}
	if code != "" {
		return "failed", code, nil
	}
	now := time.Now().UTC()
	if !now.Before(check.DeadlineAt.Time) {
		for i := range results {
			if d := results[i].Delivery; d != nil {
				d.Status, d.Code = "timed_out", "subscriber_timed_out"
				results[i].Status, results[i].Code = d.Status, d.Code
			}
		}
		return "timed_out", "subscriber_timed_out", nil
	}
	for i := range results {
		if results[i].Delivery == nil {
			continue
		}
		hop := hops[results[i].Name]
		id, err := enqueueReleaseEventHandlerHop(ctx, tx, q, check, subscriber, hop, account, now)
		if err != nil {
			return "", "", err
		}
		results[i].Delivery = &api.ReleaseEventHandlerDeliveryEvidence{Stage: "execution", Status: "pending",
			InvocationID: id, SubscriptionSHA256: hop.subscription}
	}
	return "running", "", nil
}

func planReleaseEventHandlerHop(input sqlc.ReadReleaseEventHandlerHopInputsRow, account, source string, publisher, subscriber []api.EventSubscriptionSpec) (releaseEventHandlerHop, string) {
	at, err := time.Parse(time.RFC3339Nano, input.EventTime)
	if err != nil {
		return releaseEventHandlerHop{}, "routing_evidence_unavailable"
	}
	event := eventcontract.Envelope{SpecVersion: eventcontract.CloudEventsSpecVersion, ID: input.EventID, Source: input.Source,
		Type: input.Type, Time: at, DataContentType: eventcontract.JSONDataContentType, AccountID: account,
		SchemaVersion: input.SchemaVersion, Data: input.Data}
	var selected *api.EventSubscriptionSpec
	for _, group := range []struct {
		routes []api.EventSubscriptionSpec
		target bool
	}{{publisher, false}, {subscriber, true}} {
		for _, spec := range group.routes {
			predicate := eventcontract.Subscription{ID: source, AccountID: account, Source: spec.Source,
				Type: spec.Type, Filter: spec.Filter, SchemaVersions: spec.SchemaVersions}
			matches, err := predicate.Match(event)
			if err != nil {
				return releaseEventHandlerHop{}, "routing_evidence_unavailable"
			}
			if !matches {
				continue
			}
			if !group.target || selected != nil {
				return releaseEventHandlerHop{}, "unexpected_subscriber_match"
			}
			selected = &spec
		}
	}
	if selected == nil {
		return releaseEventHandlerHop{}, "subscriber_match_missing"
	}
	if selected.WorkPolicy != "" || selected.Ordered {
		return releaseEventHandlerHop{}, "subscriber_route_unsupported"
	}
	fingerprint, err := releaseEventSubscriptionFingerprint(*selected)
	if err != nil {
		return releaseEventHandlerHop{}, "routing_evidence_unavailable"
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return releaseEventHandlerHop{}, "routing_evidence_unavailable"
	}
	return releaseEventHandlerHop{input: input, payload: payload, subscription: fingerprint}, ""
}

func enqueueReleaseEventHandlerHop(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, check sqlc.ReleaseEventHandlerCheck, subscriber sqlc.ReadReleaseEventHandlerSubscriberRow, hop releaseEventHandlerHop, account string, now time.Time) (string, error) {
	id := uuid.NewString()
	lease := min(api.ReleaseEventHandlerCheckAcknowledgmentSeconds, max(1, int(check.DeadlineAt.Time.Sub(now)/time.Second)))
	subscriptionID := uuid.NewSHA1(uuid.MustParse(uuidString(subscriber.SourceDeploymentID)), []byte(hop.subscription)).String()
	headers, err := json.Marshal(map[string]string{
		"x-gregale-event-id": hop.input.EventID, "x-gregale-event-type": hop.input.Type, "x-gregale-event-source": hop.input.Source,
		"x-gregale-event-subscription-id": subscriptionID, "x-gregale-event-acceptance-id": strconv.Itoa(int(hop.input.Ordinal)),
		eventAcknowledgmentSecondsHeader: strconv.Itoa(lease),
	})
	if err != nil {
		return "", err
	}
	if _, err := enqueueInvocationRow(ctx, tx, Invocation{ID: id, AppID: uuidString(subscriber.AppID), AccountID: account,
		Source: InvocationAsyncInvoke, State: InvocationPending, Method: "POST", Path: "/", Payload: hop.payload,
		Headers: headers, DueAt: now, DeadlineAt: &check.DeadlineAt.Time}); err != nil {
		return "", err
	}
	err = q.InsertReleaseEventHandlerHop(ctx, tx, sqlc.InsertReleaseEventHandlerHopParams{FixtureInvocationID: hop.input.FixtureInvocationID,
		InvocationID: mustPgUUID(id), CapturedEventID: hop.input.CaptureID, SubscriptionSha256: hop.subscription, RoutingEnvelope: hop.payload})
	return id, err
}

// releaseEventSubscriptionFingerprint identifies an exact sealed declaration.
func releaseEventSubscriptionFingerprint(spec api.EventSubscriptionSpec) (string, error) {
	encoded, err := json.Marshal(spec)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(encoded)), nil
}
