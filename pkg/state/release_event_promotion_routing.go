package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ReleaseEventHandlerRoutingDriftError struct {
	Code, Fixture, App, SubscriptionID string
	accountID                          uuid.UUID
}

func (e *ReleaseEventHandlerRoutingDriftError) Error() string {
	var reason string
	switch e.Code {
	case "subscriber_deployment_changed":
		reason = fmt.Sprintf("The tested deployment for %s does not serve production", e.App)
	case "subscriber_route_missing":
		reason = fmt.Sprintf("Fixture %s no longer matches a production subscription on %s", e.Fixture, e.App)
	case "subscriber_route_changed":
		reason = fmt.Sprintf("Fixture %s matches a changed subscription %s on %s", e.Fixture, e.SubscriptionID, e.App)
	case "unexpected_subscription_match":
		if e.App == "" {
			reason = fmt.Sprintf("Fixture %s matches an additional subscription outside this organization", e.Fixture)
		} else {
			reason = fmt.Sprintf("Fixture %s also matches subscription %s on %s", e.Fixture, e.SubscriptionID, e.App)
		}
	default:
		reason = "The one-hop routing evidence is unavailable"
	}
	return reason + " (" + e.Code + ")"
}

func (e *ReleaseEventHandlerRoutingDriftError) Unwrap() error {
	return ErrReleaseEventHandlerCheckRequired
}

func authorizeReleaseEventPromotionRouting(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, id string, fullTraffic bool) (bool, error) {
	deploymentID := mustPgUUID(id)
	accountID, err := q.LockReleaseEventRoutingFence(ctx, tx, deploymentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return evaluateReleaseEventRouting(ctx, tx, q, deploymentID, accountID, fullTraffic)
}

func evaluateReleaseEventRouting(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, deploymentID, accountID pgtype.UUID, fullTraffic bool) (bool, error) {
	target, err := q.ReadReleaseEventRoutingTarget(ctx, tx, sqlc.ReadReleaseEventRoutingTargetParams{
		DeploymentID: deploymentID, FullTraffic: fullTraffic,
	})
	if err != nil {
		return false, err
	}
	drift := func(code string) *ReleaseEventHandlerRoutingDriftError {
		return &ReleaseEventHandlerRoutingDriftError{Code: code, App: target.SubscriberSlug, accountID: uuid.UUID(accountID.Bytes)}
	}
	if !target.PublisherPinned {
		return false, drift("routing_evidence_unavailable")
	}
	if !target.Serving || target.SubscriberID == "" {
		return false, drift("subscriber_deployment_changed")
	}
	release, err := q.ResolvePublicProjectRelease(ctx, tx, sqlc.ResolvePublicProjectReleaseParams{
		AppID: mustPgUUID(target.SubscriberID), Scope: "production",
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	if err == nil && release.DeploymentID != uuidString(target.SourceDeploymentID) {
		return false, drift("subscriber_deployment_changed")
	}
	fixtures, err := q.ReadReleaseEventRoutingFixtures(ctx, tx, deploymentID)
	if err != nil {
		return false, err
	}
	if len(fixtures) == 0 {
		return false, drift("routing_evidence_unavailable")
	}
	for _, fixture := range fixtures {
		var event eventcontract.Envelope
		if fixture.SubscriptionSha256 == "" || json.Unmarshal(fixture.Envelope, &event) != nil ||
			event.Validate() != nil || mustPgUUID(event.AccountID) != accountID {
			return false, drift("routing_evidence_unavailable")
		}
		routes, err := q.ReadReleaseEventRoutingMatches(ctx, tx, sqlc.ReadReleaseEventRoutingMatchesParams{
			PublisherID: target.PublisherID, SkipPublisher: target.SwitchesPublisherRoutes, Source: event.Source, EventType: event.Type,
		})
		if err != nil {
			return false, err
		}
		if block := checkReleaseEventRoutingMatches(event, target.SubscriberID, target.SubscriberSlug, fixture, routes); block != nil {
			block.accountID = uuid.UUID(accountID.Bytes)
			return false, block
		}
	}
	return true, nil
}

func checkReleaseEventRoutingMatches(event eventcontract.Envelope, subscriberID, subscriberSlug string,
	fixture sqlc.ReadReleaseEventRoutingFixturesRow, routes []sqlc.ReadReleaseEventRoutingMatchesRow,
) *ReleaseEventHandlerRoutingDriftError {
	var selected, changed string
	for _, route := range routes {
		id := uuidString(route.ID)
		predicate := eventcontract.Subscription{ID: id, AccountID: event.AccountID, Source: route.Source,
			Type: route.Type, Filter: route.Filter, SchemaVersions: route.SchemaVersions}
		matches, err := predicate.Match(event)
		if err != nil {
			return &ReleaseEventHandlerRoutingDriftError{Code: "routing_evidence_unavailable", Fixture: fixture.Name}
		}
		if !matches {
			continue
		}
		if uuidString(route.AppID) != subscriberID {
			if route.VisibleApp == "" {
				id = ""
			}
			return &ReleaseEventHandlerRoutingDriftError{Code: "unexpected_subscription_match", Fixture: fixture.Name,
				App: route.VisibleApp, SubscriptionID: id}
		}
		var policy *api.EventRoutingRetryPolicy
		if len(route.RoutingRetryPolicy) != 0 && json.Unmarshal(route.RoutingRetryPolicy, &policy) != nil {
			return &ReleaseEventHandlerRoutingDriftError{Code: "routing_evidence_unavailable", Fixture: fixture.Name}
		}
		fingerprint, err := releaseEventSubscriptionFingerprint(api.EventSubscriptionSpec{Source: route.Source, Type: route.Type, Filter: route.Filter,
			SchemaVersions: route.SchemaVersions, RoutingRetryPolicy: policy})
		if err != nil {
			return &ReleaseEventHandlerRoutingDriftError{Code: "routing_evidence_unavailable", Fixture: fixture.Name}
		}
		if !route.WorkBound && fingerprint == fixture.SubscriptionSha256 {
			selected = id
		} else if changed == "" {
			changed = id
		}
	}
	if changed != "" {
		code := "subscriber_route_changed"
		if selected != "" {
			code = "unexpected_subscription_match"
		}
		return &ReleaseEventHandlerRoutingDriftError{Code: code, Fixture: fixture.Name, App: subscriberSlug, SubscriptionID: changed}
	}
	if selected == "" {
		return &ReleaseEventHandlerRoutingDriftError{Code: "subscriber_route_missing", Fixture: fixture.Name, App: subscriberSlug}
	}
	return nil
}
