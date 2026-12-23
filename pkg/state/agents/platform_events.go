package agents

// ADR-20261214074800. The database captures a receipt at publication,
// before the bus discards events without an HTTP or workflow recipient.
import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// PlatformEventTypes is the exact set of production, app-attributed events
// a thread may request. Discovery and admission share this allowlist.
func PlatformEventTypes() map[string][]string {
	return map[string][]string{
		api.DeploymentEventSource: {api.DeploymentEventLive, api.DeploymentEventFailed, api.DeploymentEventRolloutCompleted, api.DeploymentEventRolloutAborted},
		api.BuildEventSource:      {api.BuildEventSucceeded, api.BuildEventFailed},
		api.AppEventSource:        {api.AppEventParked, api.AppEventWoken},
		api.IssueEventSource:      {"issue.created", "issue.regressed", "issue.resolved", "issue.reopened", "issue.ignored", "issue.assigned"},
		api.AlertEventSource:      {api.AlertEventOpened, api.AlertEventResolved},
		api.ObjectEventSource:     {api.ObjectEventCreated, api.ObjectEventRemoved, api.ObjectEventDeleteMarkerCreated},
	}
}

type PlatformRegistration struct {
	EventSubscription
	Owner    EventOwner
	IssuedAt time.Time
	// Empty selects the originating app. Only an authorized API-key caller
	// may supply a different ID. Never populated from a tool argument.
	AuthorizedAppID string
}

var ErrSelfWake = errors.New("watch parking and waking from a different app to avoid a wake loop")

func (s *Store) SubscribePlatformEvent(ctx context.Context, in PlatformRegistration, now time.Time) (out EventSubscription, err error) {
	if !slices.Contains(PlatformEventTypes()[in.Source], in.Event) || in.WebhookID != "" || in.WatchID != "" {
		return out, ErrEventFilter
	}
	o := in.Owner
	err = s.lockEvents(ctx, o.EndpointID, func(tx pgx.Tx) error {
		target, e := s.q.AgentPlatformTarget(ctx, tx, sqlc.AgentPlatformTargetParams{
			EndpointID: eventID(o.EndpointID), AccountID: eventID(o.AccountID),
			AuthorizedAppID: eventID(in.AuthorizedAppID), Slug: in.App})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if e != nil {
			return e
		}
		if in.Source == api.AppEventSource && target.InboxAppID == target.ID {
			return ErrSelfWake
		}
		rows, e := s.q.AgentPlatformRegistrations(ctx, tx, sqlc.AgentPlatformRegistrationsParams{
			EndpointID: eventID(o.EndpointID), ExpiresAt: eventTime(now.Add(-eventRetention))})
		if e != nil {
			return e
		}
		prior, e := existingPlatformRegistration(rows, in, target, now)
		if e != nil {
			return e
		}
		if prior == nil {
			until := now.Add(api.AgentPlatformSubscriptionMaxSeconds * time.Second)
			if !in.ExpiresAt.IsZero() {
				if !in.ExpiresAt.After(now) || in.ExpiresAt.After(until) {
					return ErrEventFilter
				}
				until = in.ExpiresAt
			}
			row, e := s.q.InsertAgentPlatformSubscription(ctx, tx, sqlc.InsertAgentPlatformSubscriptionParams{
				AccountID: eventID(o.AccountID), EndpointID: eventID(o.EndpointID), ThreadID: o.ThreadID,
				ToolCallID: in.ToolCallID, IssuedAt: eventTime(in.IssuedAt), IssuerOrg: o.IssuerOrg,
				IssuerAccount: o.IssuerAccount, IssuerRevision: o.IssuerRevision, ExpiresAt: eventTime(until),
				InboxAppID: target.InboxAppID, AppID: target.ID, OrgID: target.OrgID, Source: in.Source, EventType: in.Event})
			if e != nil {
				return e
			}
			prior = &row
		}
		out = EventSubscription{ID: prior.ID.String(), Source: prior.Source, Event: prior.EventType,
			App: target.Slug, ToolCallID: prior.ToolCallID, ExpiresAt: prior.ExpiresAt.Time.UTC()}
		return nil
	})
	return out, err
}

func existingPlatformRegistration(rows []sqlc.AgentPlatformSubscription, in PlatformRegistration, target sqlc.AgentPlatformTargetRow, now time.Time) (*sqlc.AgentPlatformSubscription, error) {
	o := in.Owner
	duplicate := false
	for _, row := range rows {
		if row.ThreadID != o.ThreadID {
			continue
		}
		same := row.AccountID == eventID(o.AccountID) && row.InboxAppID == target.InboxAppID &&
			row.AppID == target.ID && row.OrgID == target.OrgID && row.Source == in.Source && row.EventType == in.Event
		if row.ToolCallID == in.ToolCallID {
			if !same || !row.IssuedAt.Time.After(o.RevokedBefore) || row.IssuerOrg != o.IssuerOrg ||
				row.IssuerAccount != o.IssuerAccount || row.IssuerRevision != o.IssuerRevision ||
				!in.ExpiresAt.IsZero() && !in.ExpiresAt.Equal(row.ExpiresAt.Time) {
				return nil, ErrEventConflict
			}
			return &row, nil
		}
		if same && row.IssuedAt.Time.After(o.RevokedBefore) && !row.CancelledAt.Valid && row.ExpiresAt.Time.After(now) {
			duplicate = true
		}
	}
	if duplicate {
		return nil, ErrEventConflict
	}
	if len(rows) >= api.AgentPlatformRegistrationsPerEndpoint {
		return nil, &LimitError{Limit: "AgentPlatformRegistrationsPerEndpoint", Max: api.AgentPlatformRegistrationsPerEndpoint, Observed: len(rows)}
	}
	return nil, nil
}

type PlatformDelivery struct {
	Owner                               EventOwner
	IssuedAt, ExpiresAt                 time.Time
	SubscriptionID, ToolCallID, EventID string
	Body                                []byte
}

func (s *Store) ClaimPlatformEvents(ctx context.Context, now time.Time, limit int32) ([]PlatformDelivery, error) {
	rows, err := s.q.ClaimAgentPlatformReceipts(ctx, s.pool, sqlc.ClaimAgentPlatformReceiptsParams{
		AsOf: eventTime(now), Cutoff: eventTime(now.Add(-eventRetention)), MaxRows: limit})
	if err != nil {
		return nil, err
	}
	out := make([]PlatformDelivery, 0, len(rows))
	for _, r := range rows {
		out = append(out, PlatformDelivery{Owner: EventOwner{AccountID: r.AccountID.String(), EndpointID: r.EndpointID.String(),
			ThreadID: r.ThreadID, IssuerOrg: r.IssuerOrg, IssuerAccount: r.IssuerAccount, IssuerRevision: r.IssuerRevision},
			SubscriptionID: r.ID.String(), ToolCallID: r.ToolCallID, IssuedAt: r.IssuedAt.Time,
			ExpiresAt: r.ExpiresAt.Time, EventID: r.EventID, Body: r.EventBody})
	}
	return out, nil
}

func (s *Store) MarkPlatformDelivered(ctx context.Context, sub, event string, now time.Time) error {
	return s.q.MarkAgentPlatformDelivered(ctx, s.pool, sqlc.MarkAgentPlatformDeliveredParams{
		SubscriptionID: eventID(sub), EventID: event, AsOf: eventTime(now)})
}
