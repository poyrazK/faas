package agents

// ADR-20261214085700. Only the two original inbox threads participate. A
// transition replaces the pending notification atomically. A worker can
// coalesce progress updates but cannot acknowledge a later terminal state.
import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

const (
	HandoffPending   = "pending"
	HandoffAccepted  = "accepted"
	HandoffCompleted = "completed"
	HandoffCancelled = "cancelled"
	HandoffExpired   = "expired"
	handoffRetention = api.AgentHandoffRetentionSeconds * time.Second
)

var ErrHandoffConflict = errors.New("handoff state or call ID conflict")

type HandoffParty struct {
	EventOwner
	App, CallID string
	IssuedAt    time.Time
}

type Handoff struct {
	ID, State                                    string
	Sender, Recipient                            HandoffParty
	CreatedAt, ExpiresAt, AcceptedAt, FinishedAt time.Time
	Request, Result                              []byte
}

type HandoffOffer struct {
	Sender   HandoffParty
	Agent    string
	Request  []byte
	Lifetime time.Duration
}

func handoffRow(r sqlc.AgentHandoff) Handoff {
	h := Handoff{
		ID: r.ID.String(), State: r.State,
		CreatedAt: r.CreatedAt.Time.UTC(), ExpiresAt: r.ExpiresAt.Time.UTC(),
		AcceptedAt: r.AcceptedAt.Time.UTC(), FinishedAt: r.FinishedAt.Time.UTC(),
	}
	h.Sender = HandoffParty{App: r.SenderApp, CallID: r.SenderCall, IssuedAt: r.SenderIssuedAt.Time.UTC(),
		EventOwner: EventOwner{AccountID: r.AccountID.String(), EndpointID: r.SenderEndpoint.String(), ThreadID: r.SenderThread,
			IssuerOrg: r.SenderOrg, IssuerAccount: r.SenderAccount, IssuerRevision: r.SenderRevision}}
	h.Recipient = HandoffParty{App: r.RecipientApp, CallID: r.RecipientCall, IssuedAt: r.RecipientIssuedAt.Time.UTC(),
		EventOwner: EventOwner{AccountID: r.AccountID.String(), EndpointID: r.RecipientEndpoint.String(), ThreadID: "handoff-" + h.ID,
			IssuerOrg: r.RecipientOrg, IssuerAccount: r.RecipientAccount, IssuerRevision: r.RecipientRevision}}
	if h.Recipient.CallID == "" {
		h.Recipient.IssuedAt = h.CreatedAt
	}
	return h
}

func (s *Store) openHandoff(ctx context.Context, r sqlc.AgentHandoff, h Handoff) (Handoff, error) {
	o := h.Sender
	request, err := s.payloads.Open(ctx, "handoff-request", r.RequestBody, o.AccountID, o.EndpointID, o.ThreadID, o.CallID)
	if err != nil {
		return Handoff{}, err
	}
	result, err := s.payloads.Open(ctx, "handoff-result", r.ResultBody, o.AccountID, h.ID)
	if err != nil {
		return Handoff{}, err
	}
	h.Request, h.Result = request, result
	return h, nil
}

func (p HandoffParty) matches(o EventOwner) bool {
	if p.AccountID != o.AccountID || p.EndpointID != o.EndpointID || p.ThreadID != o.ThreadID || !p.IssuedAt.After(o.RevokedBefore) {
		return false
	}
	// Before acceptance there is no recipient issuer to pin yet.
	return p.CallID == "" || p.IssuerOrg == o.IssuerOrg && p.IssuerAccount == o.IssuerAccount && p.IssuerRevision == o.IssuerRevision
}

func (s *Store) CreateHandoff(ctx context.Context, in HandoffOffer, now time.Time) (Handoff, error) {
	var out Handoff
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		o := in.Sender
		if err := s.q.LockAgentHandoffs(ctx, tx, o.AccountID); err != nil {
			return err
		}
		r, err := s.q.AgentHandoffByCall(ctx, tx, sqlc.AgentHandoffByCallParams{
			SenderEndpoint: eventID(o.EndpointID), SenderThread: o.ThreadID, SenderCall: o.CallID})
		if err == nil {
			out, err = s.openHandoff(ctx, r, handoffRow(r))
			if err != nil {
				return err
			}
			if !out.Sender.matches(o.EventOwner) || out.Recipient.App != in.Agent ||
				out.ExpiresAt.Sub(out.CreatedAt) != in.Lifetime || !bytes.Equal(out.Request, in.Request) {
				return ErrHandoffConflict
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		out, err = s.insertHandoff(ctx, tx, in, now)
		return err
	})
	if refusal := (*MissionRefusal)(nil); errors.As(err, &refusal) {
		s.recordRefusal(ctx, refusal, now)
	}
	return out, err
}

func (s *Store) insertHandoff(ctx context.Context, tx pgx.Tx, in HandoffOffer, now time.Time) (Handoff, error) {
	o := in.Sender
	route, err := s.q.AgentHandoffRoute(ctx, tx, sqlc.AgentHandoffRouteParams{
		SenderEndpoint: eventID(o.EndpointID), AccountID: eventID(o.AccountID), Agent: in.Agent})
	if errors.Is(err, pgx.ErrNoRows) {
		return Handoff{}, ErrNotFound
	}
	if err != nil {
		return Handoff{}, err
	}
	count, err := s.q.CountAgentHandoffs(ctx, tx, sqlc.CountAgentHandoffsParams{AccountID: eventID(o.AccountID), CreatedAt: eventTime(now.Add(-24 * time.Hour))})
	if err != nil {
		return Handoff{}, err
	}
	if count >= api.AgentHandoffsPerAccountPerDay {
		return Handoff{}, &LimitError{Limit: "AgentHandoffsPerAccountPerDay", Max: api.AgentHandoffsPerAccountPerDay, Observed: int(count)}
	}
	// ADR-20261218143724: a member thread's handoff is checked against its
	// mission, and the receiving thread joins the same mission.
	member, err := s.q.AgentMissionThread(ctx, tx, sqlc.AgentMissionThreadParams{EndpointID: eventID(o.EndpointID), ThreadID: o.ThreadID})
	inMission := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Handoff{}, err
	}
	if inMission {
		if err := s.admitMissionHandoff(ctx, tx, member, route, in.Agent, now); err != nil {
			return Handoff{}, err
		}
	}
	request, err := s.payloads.Seal("handoff-request", in.Request, 1280, o.AccountID, o.EndpointID, o.ThreadID, o.CallID)
	if err != nil {
		return Handoff{}, err
	}
	r, err := s.q.InsertAgentHandoff(ctx, tx, sqlc.InsertAgentHandoffParams{
		AccountID: eventID(o.AccountID), OrgID: route.OrgID, SenderAppID: route.SenderID, SenderApp: route.SenderApp,
		SenderEndpoint: eventID(o.EndpointID), SenderThread: o.ThreadID, SenderCall: o.CallID,
		SenderIssuedAt: eventTime(o.IssuedAt), SenderOrg: o.IssuerOrg, SenderAccount: o.IssuerAccount, SenderRevision: o.IssuerRevision,
		RecipientAppID: route.RecipientID, RecipientApp: in.Agent, RecipientEndpoint: route.RecipientEndpoint, RequestBody: request,
		CreatedAt: eventTime(now), ExpiresAt: eventTime(now.Add(in.Lifetime))})
	if err != nil {
		return Handoff{}, err
	}
	if inMission {
		if err := s.joinMission(ctx, tx, member, r, now); err != nil {
			return Handoff{}, err
		}
	}
	return s.openHandoff(ctx, r, handoffRow(r))
}

// Handoff rechecks the route on reads, writes and delivery. Reusing an app
// name or moving either app to a different org cannot redirect the work.
func (s *Store) Handoff(ctx context.Context, o EventOwner, id string, now time.Time) (Handoff, error) {
	r, err := s.q.FindAgentHandoff(ctx, s.pool, sqlc.FindAgentHandoffParams{ID: eventID(id), AccountID: eventID(o.AccountID),
		EndpointID: eventID(o.EndpointID), Cutoff: eventTime(now.Add(-handoffRetention))})
	if errors.Is(err, pgx.ErrNoRows) {
		return Handoff{}, ErrNotFound
	}
	if err != nil {
		return Handoff{}, err
	}
	h := handoffRow(r)
	if !h.Sender.matches(o) && !h.Recipient.matches(o) {
		return Handoff{}, ErrNotFound
	}
	// Pausing consumption stops offers and claims. The sender can still
	// inspect or cancel work, and receive results already committed.
	route, err := s.q.AgentHandoffRoute(ctx, s.pool, sqlc.AgentHandoffRouteParams{
		SenderEndpoint: r.SenderEndpoint, AccountID: r.AccountID, Agent: r.RecipientApp, AllowPaused: h.Sender.matches(o)})
	if errors.Is(err, pgx.ErrNoRows) {
		return Handoff{}, ErrNotFound
	}
	if err != nil {
		return Handoff{}, err
	}
	if route.SenderID != r.SenderAppID || route.RecipientID != r.RecipientAppID || route.RecipientEndpoint != r.RecipientEndpoint || route.OrgID != r.OrgID {
		return Handoff{}, ErrNotFound
	}
	// Reads at the deadline must agree with writes even before the sweep.
	if h.FinishedAt.IsZero() && !now.Before(h.ExpiresAt) {
		h.State, h.FinishedAt = HandoffExpired, h.ExpiresAt
		if !h.FinishedAt.After(now.Add(-handoffRetention)) {
			return Handoff{}, ErrNotFound
		}
	}
	return s.openHandoff(ctx, r, h)
}

type HandoffAction struct {
	Actor     HandoffParty
	ID, State string
	Result    []byte
}

// ApplyHandoff uses conditional updates. A concurrent cancellation wins
// against a completion or vice versa, never both. No inbox I/O holds a lock.
func (s *Store) ApplyHandoff(ctx context.Context, a HandoffAction, now time.Time) (Handoff, error) {
	o := a.Actor
	h, err := s.Handoff(ctx, o.EventOwner, a.ID, now)
	if err != nil {
		return Handoff{}, err
	}
	switch a.State {
	case HandoffAccepted, HandoffCompleted:
		if !h.Recipient.matches(o.EventOwner) {
			return Handoff{}, ErrNotFound
		}
	case HandoffCancelled:
		if !h.Sender.matches(o.EventOwner) {
			return Handoff{}, ErrNotFound
		}
	default:
		return Handoff{}, ErrHandoffConflict
	}
	if handoffReplay(h, a) {
		return h, nil
	}
	var result []byte
	if a.State != HandoffAccepted {
		if a.State == HandoffCompleted && h.State != HandoffAccepted {
			return Handoff{}, ErrHandoffConflict
		}
		if result, err = s.payloads.Seal("handoff-result", a.Result, 1280, o.AccountID, h.ID); err != nil {
			return Handoff{}, err
		}
	}
	var r sqlc.AgentHandoff
	// The transition and its mission timeline entry commit together.
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var e error
		if a.State == HandoffAccepted {
			r, e = s.q.AcceptAgentHandoff(ctx, tx, sqlc.AcceptAgentHandoffParams{
				ID: eventID(h.ID), AsOf: eventTime(now), CallID: o.CallID, IssuedAt: eventTime(o.IssuedAt),
				IssuerOrg: o.IssuerOrg, IssuerAccount: o.IssuerAccount, Revision: o.IssuerRevision})
		} else {
			r, e = s.q.FinishAgentHandoff(ctx, tx, sqlc.FinishAgentHandoffParams{
				ID: eventID(h.ID), AsOf: eventTime(now), FinalState: a.State, ResultBody: result})
		}
		if e != nil {
			return e
		}
		return s.q.InsertAgentMissionHandoffEvent(ctx, tx, sqlc.InsertAgentMissionHandoffEventParams{
			At: eventTime(now), Kind: "handoff_" + a.State, HandoffID: r.ID})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		h, err = s.Handoff(ctx, o.EventOwner, a.ID, now)
		if err == nil && !handoffReplay(h, a) {
			return Handoff{}, ErrHandoffConflict
		}
		return h, err
	}
	if err != nil {
		return Handoff{}, err
	}
	return s.openHandoff(ctx, r, handoffRow(r))
}

func handoffReplay(h Handoff, a HandoffAction) bool {
	if a.State == HandoffAccepted {
		return h.Recipient.CallID == a.Actor.CallID && h.Recipient.matches(a.Actor.EventOwner)
	}
	return h.State == a.State && bytes.Equal(h.Result, a.Result)
}

func (s *Store) ClaimHandoffs(ctx context.Context, now time.Time, limit int32) ([]Handoff, error) {
	if err := s.q.SweepAgentHandoffs(ctx, s.pool, sqlc.SweepAgentHandoffsParams{
		AsOf: eventTime(now), Cutoff: eventTime(now.Add(-handoffRetention))}); err != nil {
		return nil, err
	}
	rows, err := s.q.ClaimAgentHandoffs(ctx, s.pool, sqlc.ClaimAgentHandoffsParams{AsOf: eventTime(now), MaxRows: limit})
	if err != nil {
		return nil, err
	}
	out := make([]Handoff, 0, len(rows))
	for _, r := range rows {
		h, err := s.openHandoff(ctx, r, handoffRow(r))
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, nil
}

func (s *Store) MarkHandoffDelivered(ctx context.Context, id, state string) error {
	return s.q.MarkAgentHandoffDelivered(ctx, s.pool, sqlc.MarkAgentHandoffDeliveredParams{ID: eventID(id), State: state})
}
