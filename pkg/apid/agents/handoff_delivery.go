package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (h *Handler) liveHandoffParty(ctx context.Context, p agentstore.HandoffParty) (CallbackToken, error) {
	return h.liveToolOwner(ctx, p.EventOwner, p.IssuedAt)
}

// liveToolOwner rechecks the original grant's revocation clock, app owner
// and issuer. This local routing descriptor is never signed or sent.
func (h *Handler) liveToolOwner(ctx context.Context, p agentstore.EventOwner, issuedAt time.Time) (CallbackToken, error) {
	g := CallbackToken{EndpointID: p.EndpointID, ThreadID: p.ThreadID, AccountID: p.AccountID, IssuedAt: issuedAt,
		IssuerOrgID: p.IssuerOrg, IssuerAccountID: p.IssuerAccount, IssuerOrgVersion: p.IssuerRevision, Kinds: []string{api.AgentCallbackKindEvent}}
	ok, err := h.threadReceives(ctx, g)
	if err != nil {
		return g, err
	}
	if !ok {
		return g, agentstore.ErrNotFound
	}
	endpoint, err := h.Inbox.ManagedRealtimeEndpointByID(ctx, g.EndpointID)
	if err != nil {
		return g, err
	}
	if problem := h.admitIssuer(ctx, g, endpoint); problem != nil {
		if problem == errCallbackGone {
			return g, agentstore.ErrNotFound
		}
		return g, errors.New(problem.Title)
	}
	return g, nil
}

// DeliverHandoffs runs on every apid. Tasks to outside A2A agents and push
// webhooks are runA2AOutside's, so a slow outside server delays none of the
// deliveries here. A lost publish acknowledgement
// retries with the same inbox key after the database lease elapses.
func (h *Handler) DeliverHandoffs(ctx context.Context) (int, error) {
	store := h.handoffStore()
	if store == nil || !h.callbacksConfigured() {
		return 0, nil
	}
	// Close missions past their deadline first: their cancelled handoffs
	// are then delivered in this same pass.
	if missions := h.missionStore(); missions != nil {
		if err := missions.SweepMissions(ctx, h.now()); err != nil {
			// Deliveries do not wait for the sweep: it runs again next pass.
			h.warn("sweep missions", "err", err)
		}
		if err := h.CancelMissionWork(ctx); err != nil {
			h.warn("cancel mission work", "err", err)
		}
		if err := h.deliverMissionWakeups(ctx); err != nil {
			h.warn("deliver mission wake-ups", "err", err)
		}
		if err := h.deliverTaskWakeups(ctx); err != nil {
			h.warn("deliver mission task wake-ups", "err", err)
		}
		if err := h.resumeParkedMissionCalls(ctx); err != nil {
			h.warn("resume parked mission calls", "err", err)
		}
		if err := h.queueMissionBudgetNotices(ctx); err != nil {
			h.warn("queue mission budget notices", "err", err)
		}
		if err := h.queueTeamNotices(ctx); err != nil {
			h.warn("queue mission team notices", "err", err)
		}
	}
	batch, err := store.ClaimHandoffs(ctx, h.now(), runCallbackBatch)
	failures := []error{err}
	n := 0
	for _, leased := range batch {
		ok, err := h.deliverClaimedHandoff(ctx, store, leased)
		if ok {
			n++
		}
		if err != nil {
			failures = append(failures, err)
		}
	}
	return n, errors.Join(failures...)
}

// deliverClaimedHandoff rereads one claimed handoff, delivers it and ends
// its lease.
func (h *Handler) deliverClaimedHandoff(ctx context.Context, store handoffStore, leased agentstore.Handoff) (bool, error) {
	owner := leased.Sender.EventOwner
	if leased.State == agentstore.HandoffPending && leased.Remote == "" {
		owner = leased.Recipient.EventOwner
	}
	r, err := store.Handoff(ctx, owner, leased.ID, h.now())
	if a2a, ok := h.Store.(a2aStore); ok && leased.A2AConsumer != "" && leased.State != agentstore.HandoffPending {
		r, err = a2a.A2ATask(ctx, leased.A2AConsumer, leased.ID, h.now())
	}
	// A disabled or paused inbox can come back. Leave the lease for
	// retry. New transitions schedule their own delivery immediately.
	if errors.Is(err, agentstore.ErrNotFound) || err == nil && r.State != leased.State {
		return false, nil
	}
	delivered := false
	if err == nil {
		err = h.deliverHandoff(ctx, r)
		delivered = err == nil
		if err == nil || errors.Is(err, agentstore.ErrNotFound) {
			err = store.MarkHandoffDelivered(ctx, leased)
		}
	}
	if err != nil {
		return delivered, fmt.Errorf("handoff %s: %w", leased.ID, err)
	}
	return delivered, nil
}

func (h *Handler) deliverHandoff(ctx context.Context, r agentstore.Handoff) error {
	if r.A2AConsumer != "" {
		return h.deliverA2A(ctx, r)
	}
	if r.Remote != "" {
		return h.deliverA2AOutbound(ctx, r)
	}
	sender, err := h.liveHandoffParty(ctx, r.Sender)
	if err != nil {
		return err
	}
	if r.State == agentstore.HandoffPending {
		return h.publishHandoffOffer(ctx, r)
	}
	body, err := handoffBody(r, "")
	if err != nil {
		return err
	}
	if err = h.notifyHandoff(ctx, sender, r, r.Sender.CallID, body); err != nil {
		return err
	}
	if r.Recipient.CallID != "" && (r.State == agentstore.HandoffCancelled || r.State == agentstore.HandoffExpired) {
		recipient, err := h.liveHandoffParty(ctx, r.Recipient)
		if errors.Is(err, agentstore.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		return h.notifyHandoff(ctx, recipient, r, r.Recipient.CallID, body)
	}
	return nil
}

func (h *Handler) notifyHandoff(ctx context.Context, g CallbackToken, r agentstore.Handoff, call string, body []byte) error {
	if problem := h.admit(ctx, g); problem != nil {
		return errors.New(problem.Title)
	}
	if problem := h.publishSubscriptionEvent(ctx, g, "handoff-"+r.ID, call, r.State, body); problem != nil {
		return errors.New(problem.Title)
	}
	return nil
}

func (h *Handler) publishHandoffOffer(ctx context.Context, r agentstore.Handoff) error {
	g, err := h.liveHandoffParty(ctx, r.Recipient)
	if err != nil {
		return err
	}
	if problem := h.admit(ctx, g); problem != nil {
		return errors.New(problem.Title)
	}
	// A new thread has no subscription call to answer. Start with an
	// inert inspection request containing only a platform-generated UUID.
	data, err := json.Marshal(map[string]string{"type": "handoff_offer", "handoff_id": r.ID, "text": "gregale_get_handoff " + r.ID})
	if err != nil {
		return err
	}
	post := api.AgentCallbackPost{Kind: "user", MessageID: "offer-" + r.ID, Data: data}
	if _, problem := h.publish(ctx, g, post); problem != nil {
		return errors.New(problem.Title)
	}
	return nil
}

// deliverA2A delivers an inbound A2A task (ADR-20261218143724 slice 5a).
// Its caller reads state with GetTask or a stream, so only the receiving
// thread is told: of the offer, and of a cancellation or expiry.
func (h *Handler) deliverA2A(ctx context.Context, r agentstore.Handoff) error {
	if r.State == agentstore.HandoffPending {
		return h.publishHandoffOffer(ctx, r)
	}
	if r.State == agentstore.HandoffAccepted && r.Answered > r.AnswersDelivered {
		return h.deliverA2AAnswer(ctx, r)
	}
	if r.Recipient.CallID == "" || r.State != agentstore.HandoffCancelled && r.State != agentstore.HandoffExpired {
		return nil
	}
	recipient, err := h.liveHandoffParty(ctx, r.Recipient)
	if errors.Is(err, agentstore.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	body, err := handoffBody(r, "")
	if err != nil {
		return err
	}
	return h.notifyHandoff(ctx, recipient, r, r.Recipient.CallID, body)
}

// deliverA2AAnswer gives the receiving thread the caller's answer on the
// subscription its acceptance opened (input-required, slice 5b).
func (h *Handler) deliverA2AAnswer(ctx context.Context, r agentstore.Handoff) error {
	store, ok := h.Store.(a2aInputStore)
	if !ok {
		return errors.New("a2a input unavailable")
	}
	recipient, err := h.liveHandoffParty(ctx, r.Recipient)
	if errors.Is(err, agentstore.ErrNotFound) {
		return store.MarkA2AAnswerDelivered(ctx, r.ID, r.Answered)
	}
	if err != nil {
		return err
	}
	body, err := handoffBody(r, "")
	if err != nil {
		return err
	}
	if problem := h.admit(ctx, recipient); problem != nil {
		return errors.New(problem.Title)
	}
	if problem := h.publishSubscriptionEvent(ctx, recipient, "handoff-"+r.ID, r.Recipient.CallID, fmt.Sprintf("answer-%d", r.Answered), body); problem != nil {
		return errors.New(problem.Title)
	}
	return store.MarkA2AAnswerDelivered(ctx, r.ID, r.Answered)
}
