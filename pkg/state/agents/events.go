package agents

// ADR-20261213215500. Hold the endpoint lock only for short database
// operations. A webhook delivery never holds a transaction across inbox I/O.
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

var ErrEventConflict = errors.New("agent event identity already in use")

// EventOwner scopes every management operation to the original callback
// issuer. A reopened thread cannot reuse a previous incarnation's hooks.
type EventOwner struct {
	AccountID, EndpointID, ThreadID string
	IssuerOrg, IssuerAccount        string
	IssuerRevision                  int64
	RevokedBefore                   time.Time
}

type EventWebhook struct {
	Owner                  EventOwner
	ID, Source, ToolCallID string
	IssuedAt, ExpiresAt    time.Time
}

type EventSubscription struct {
	ID         string    `json:"subscription_id"`
	WebhookID  string    `json:"webhook_id,omitempty"`
	Source     string    `json:"source,omitempty"`
	App        string    `json:"app,omitempty"`
	Event      string    `json:"event"`
	WatchID    string    `json:"watch_id,omitempty"`
	ExpiresAt  time.Time `json:"until"`
	ToolCallID string    `json:"-"`
}

type WebhookEvent struct {
	ID         string          `json:"id"`
	Type       string          `json:"type"`
	WatchID    string          `json:"watch_id,omitempty"`
	OccurredAt time.Time       `json:"occurred_at"`
	Data       json.RawMessage `json:"data,omitempty"`
}

type EventReceipt struct {
	Event      json.RawMessage `json:"event"`
	ReceivedAt time.Time       `json:"received_at"`
	Delivered  bool            `json:"delivered"`
}

func eventID(s string) pgtype.UUID {
	var id pgtype.UUID
	_ = id.Scan(s) // An invalid ID is NULL and matches no row.
	return id
}

func eventTime(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t.UTC(), Valid: true} }

func (s *Store) lockEvents(ctx context.Context, endpoint string, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.q.LockAgentEventEndpoint(ctx, tx, endpoint); err != nil {
			return err
		}
		return fn(tx)
	})
}

func eventHook(row sqlc.AgentEventWebhook, err error) (EventWebhook, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return EventWebhook{}, ErrNotFound
	}
	if err != nil {
		return EventWebhook{}, err
	}
	return EventWebhook{Owner: EventOwner{AccountID: row.AccountID.String(), EndpointID: row.EndpointID.String(), ThreadID: row.ThreadID,
		IssuerOrg: row.IssuerOrg, IssuerAccount: row.IssuerAccount, IssuerRevision: row.IssuerRevision},
		ID: row.ID.String(), Source: row.Source, ToolCallID: row.ToolCallID, IssuedAt: row.IssuedAt.Time.UTC(), ExpiresAt: row.ExpiresAt.Time.UTC()}, nil
}

func (owner EventOwner) owns(hook EventWebhook) bool {
	if !hook.IssuedAt.After(owner.RevokedBefore) {
		return false
	}
	owner.RevokedBefore = time.Time{}
	return hook.Owner == owner
}

func (s *Store) EventWebhook(ctx context.Context, id string) (EventWebhook, error) {
	return eventHook(s.q.FindAgentEventWebhook(ctx, s.pool, eventID(id)))
}

func (s *Store) CreateEventWebhook(ctx context.Context, in EventWebhook, now time.Time) (out EventWebhook, err error) {
	o := in.Owner
	err = s.lockEvents(ctx, o.EndpointID, func(tx pgx.Tx) error {
		prior, e := eventHook(s.q.FindAgentEventWebhookCall(ctx, tx, sqlc.FindAgentEventWebhookCallParams{
			EndpointID: eventID(o.EndpointID), ThreadID: o.ThreadID, ToolCallID: in.ToolCallID}))
		if e == nil {
			if !o.owns(prior) || prior.Source != in.Source {
				return ErrEventConflict
			}
			out = prior
			return nil
		}
		if !errors.Is(e, ErrNotFound) {
			return e
		}
		n, e := s.q.CountAgentEventWebhooks(ctx, tx, sqlc.CountAgentEventWebhooksParams{EndpointID: eventID(o.EndpointID), ExpiresAt: eventTime(now)})
		if e != nil {
			return e
		}
		if n >= api.AgentEventWebhooksPerEndpoint {
			return &LimitError{Limit: "AgentEventWebhooksPerEndpoint", Observed: int(n), Max: api.AgentEventWebhooksPerEndpoint}
		}
		out, e = eventHook(s.q.InsertAgentEventWebhook(ctx, tx, sqlc.InsertAgentEventWebhookParams{
			AccountID: eventID(o.AccountID), EndpointID: eventID(o.EndpointID), ThreadID: o.ThreadID, ToolCallID: in.ToolCallID,
			Source: in.Source, IssuedAt: eventTime(in.IssuedAt), ExpiresAt: eventTime(in.ExpiresAt),
			IssuerOrg: o.IssuerOrg, IssuerAccount: o.IssuerAccount, IssuerRevision: o.IssuerRevision}))
		return e
	})
	return out, err
}

func eventSub(row sqlc.AgentEventSubscription) EventSubscription {
	return EventSubscription{ID: row.ID.String(), WebhookID: row.WebhookID.String(), ToolCallID: row.ToolCallID, Event: row.EventType, WatchID: row.WatchID, ExpiresAt: row.ExpiresAt.Time.UTC()}
}

func (s *Store) SubscribeEvent(ctx context.Context, o EventOwner, in EventSubscription, now time.Time) (out EventSubscription, err error) {
	err = s.lockEvents(ctx, o.EndpointID, func(tx pgx.Tx) error {
		id := eventID(in.WebhookID)
		hook, e := eventHook(s.q.FindAgentEventWebhook(ctx, tx, id))
		if e != nil {
			return e
		}
		if !o.owns(hook) || !hook.ExpiresAt.After(now) {
			return ErrNotFound
		}
		if (hook.Source == "web-watch" && (in.Event != "watch.changed" || in.WatchID == "")) || (hook.Source == "external" && (in.WatchID != "" || in.Event == "watch.changed")) {
			return ErrEventFilter
		}
		if in.ExpiresAt.IsZero() {
			in.ExpiresAt = hook.ExpiresAt
		}
		if in.ExpiresAt.After(hook.ExpiresAt) || !in.ExpiresAt.After(now) {
			return ErrEventFilter
		}
		rows, e := s.q.HookAgentEventSubscriptions(ctx, tx, id)
		if e != nil {
			return e
		}
		for _, row := range rows {
			same := row.EventType == in.Event && row.WatchID == in.WatchID
			if row.ToolCallID == in.ToolCallID {
				if !same || !row.ExpiresAt.Time.Equal(in.ExpiresAt) {
					return ErrEventConflict
				}
				out = eventSub(row)
				return nil
			}
			if same && !row.CancelledAt.Valid && row.ExpiresAt.Time.After(now) {
				return ErrEventConflict
			}
		}
		// Cancelled rows retain their call IDs for idempotency until the hook expires.
		if len(rows) >= api.AgentEventSubscriptionsPerWebhook {
			return &LimitError{Limit: "AgentEventSubscriptionsPerWebhook", Observed: len(rows), Max: api.AgentEventSubscriptionsPerWebhook}
		}
		row, e := s.q.InsertAgentEventSubscription(ctx, tx, sqlc.InsertAgentEventSubscriptionParams{WebhookID: id, ToolCallID: in.ToolCallID,
			EventType: in.Event, WatchID: in.WatchID, CreatedAt: eventTime(now), ExpiresAt: eventTime(in.ExpiresAt)})
		out = eventSub(row)
		return e
	})
	return out, err
}

var ErrEventFilter = errors.New("filter or expiry does not match webhook")

func (s *Store) ListEventSubscriptions(ctx context.Context, o EventOwner, after string, now time.Time) ([]EventSubscription, error) {
	if after == "" {
		after = "00000000-0000-0000-0000-000000000000"
	}
	rows, err := s.q.ListAgentEventSubscriptions(ctx, s.pool, sqlc.ListAgentEventSubscriptionsParams{
		AccountID: eventID(o.AccountID), EndpointID: eventID(o.EndpointID), ThreadID: o.ThreadID,
		IssuerOrg: o.IssuerOrg, IssuerAccount: o.IssuerAccount, IssuerRevision: o.IssuerRevision, RevokedBefore: eventTime(o.RevokedBefore),
		AfterID: eventID(after), Now: eventTime(now), MaxRows: api.AgentEventListPageSize + 1})
	out := make([]EventSubscription, 0, len(rows))
	for _, row := range rows {
		sub := EventSubscription{ID: row.ID.String(), Event: row.EventType, WatchID: row.WatchID,
			Source: row.Source, App: row.AppSlug, ExpiresAt: row.ExpiresAt.Time.UTC()}
		if row.WebhookID.Valid {
			sub.WebhookID = row.WebhookID.String()
		}
		out = append(out, sub)
	}
	return out, err
}

func (s *Store) ownsSubscription(ctx context.Context, db sqlc.DBTX, owner EventOwner, id string) error {
	r, err := s.q.FindAgentEventSubscription(ctx, db, eventID(id))
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	hook := EventWebhook{IssuedAt: r.IssuedAt.Time, Owner: EventOwner{AccountID: r.AccountID.String(), EndpointID: r.EndpointID.String(),
		ThreadID: r.ThreadID, IssuerOrg: r.IssuerOrg, IssuerAccount: r.IssuerAccount, IssuerRevision: r.IssuerRevision}}
	if !owner.owns(hook) {
		return ErrNotFound
	}
	return nil
}

func (s *Store) CancelEventSubscription(ctx context.Context, o EventOwner, id string, now time.Time) error {
	return s.lockEvents(ctx, o.EndpointID, func(tx pgx.Tx) error {
		if err := s.ownsSubscription(ctx, tx, o, id); err != nil {
			return err
		}
		return s.q.CancelAgentEventSubscription(ctx, tx, sqlc.CancelAgentEventSubscriptionParams{ID: eventID(id), Now: eventTime(now)})
	})
}

const eventRetention = api.AgentEventHistorySeconds * time.Second

func (s *Store) EventHistory(ctx context.Context, o EventOwner, id string, now time.Time, limit int) ([]EventReceipt, error) {
	if err := s.ownsSubscription(ctx, s.pool, o, id); err != nil {
		return nil, err
	}
	if limit < 1 || limit > api.AgentEventHistoryPageSize {
		limit = api.AgentEventHistoryPageSize
	}
	rows, err := s.q.AgentEventHistory(ctx, s.pool, sqlc.AgentEventHistoryParams{SubscriptionID: eventID(id), Since: eventTime(now.Add(-eventRetention)), MaxRows: int32(limit)})
	out := make([]EventReceipt, 0, len(rows))
	for _, row := range rows {
		if row.Webhook {
			body, e := s.payloads.Open(ctx, "webhook", row.EventBody, o.AccountID, id, row.EventID)
			if e != nil {
				return nil, e
			}
			row.EventBody = body
		}
		out = append(out, EventReceipt{Event: row.EventBody, ReceivedAt: row.ReceivedAt.Time.UTC(), Delivered: row.DeliveredAt.Valid})
	}
	return out, err
}

// ReserveWebhookEvent fixes a receipt to its original subscription before
// publishing. Concurrent retries share an inbox idempotency key. They never
// move an old event to a replacement subscription.
func (s *Store) ReserveWebhookEvent(ctx context.Context, hook EventWebhook, event WebhookEvent, body []byte, now time.Time) (out EventSubscription, err error) {
	err = s.lockEvents(ctx, hook.Owner.EndpointID, func(tx pgx.Tx) error {
		id := eventID(hook.ID)
		prior, e := s.q.FindAgentWebhookReceipt(ctx, tx, sqlc.FindAgentWebhookReceiptParams{WebhookID: id, EventID: event.ID})
		if e == nil {
			original, err := s.payloads.Open(ctx, "webhook", prior.EventBody, hook.Owner.AccountID, prior.SubscriptionID.String(), event.ID)
			if err != nil {
				return err
			}
			if !bytes.Equal(original, body) {
				return ErrEventConflict
			}
			if prior.DeliveredAt.Valid {
				return nil
			}
		} else if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		rows, e := s.q.HookAgentEventSubscriptions(ctx, tx, id)
		if e != nil {
			return e
		}
		for _, row := range rows {
			if row.EventType != event.Type || row.WatchID != event.WatchID || row.CancelledAt.Valid ||
				!now.Before(row.ExpiresAt.Time) || event.OccurredAt.Before(row.CreatedAt.Time) {
				continue
			}
			if prior.SubscriptionID.Valid {
				if prior.SubscriptionID == row.ID {
					out = eventSub(row)
				}
				return nil
			}
			n, e := s.q.CountAgentWebhookReceipts(ctx, tx, sqlc.CountAgentWebhookReceiptsParams{WebhookID: id, ReceivedAt: eventTime(now.Add(-eventRetention))})
			if e != nil {
				return e
			}
			if n >= api.AgentEventReceiptsPerWebhook {
				return &LimitError{Limit: "AgentEventReceiptsPerWebhook", Observed: int(n), Max: api.AgentEventReceiptsPerWebhook}
			}
			out = eventSub(row)
			sealed, err := s.payloads.Seal("webhook", body, 2048, hook.Owner.AccountID, row.ID.String(), event.ID)
			if err != nil {
				return err
			}
			return s.q.InsertAgentWebhookReceipt(ctx, tx, sqlc.InsertAgentWebhookReceiptParams{WebhookID: id, EventID: event.ID, SubscriptionID: row.ID,
				EventBody: sealed, ReceivedAt: eventTime(now)})
		}
		return nil
	})
	return out, err
}

func (s *Store) MarkWebhookDelivered(ctx context.Context, hookID, event string, now time.Time) error {
	return s.q.MarkAgentWebhookDelivered(ctx, s.pool, sqlc.MarkAgentWebhookDeliveredParams{WebhookID: eventID(hookID), EventID: event, Now: eventTime(now)})
}

func (s *Store) SweepAgentEvents(ctx context.Context, now time.Time) error {
	if err := s.q.SweepAgentPlatformEvents(ctx, s.pool, eventTime(now.Add(-eventRetention))); err != nil {
		return err
	}
	// Keep the idempotency record through the sender's allowed clock skew.
	cutoff := now.Add(-eventRetention - time.Minute)
	if err := s.q.SweepAgentWebhookReceipts(ctx, s.pool, sqlc.SweepAgentWebhookReceiptsParams{ReceivedAt: eventTime(cutoff), Limit: 500}); err != nil {
		return err
	}
	return s.q.SweepAgentWebhooks(ctx, s.pool, sqlc.SweepAgentWebhooksParams{ExpiresAt: eventTime(now.Add(-eventRetention)), Limit: 50})
}
